package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// FuzzParse: Parse never panics, and what it accepts is a policy whose digest
// is the bytes', that reads again the same, and that allows no long-lived
// branch as a target and no odd or empty path as ordinary.
func FuzzParse(f *testing.F) {
	good := render(f, sample())
	f.Add(good)
	f.Add([]byte(strings.Replace(string(good), `"version": 1,`, `"version": 1, "version": 1,`, 1)))
	f.Add([]byte(strings.Replace(string(good), `"version": 1,`, `"Version": 1,`, 1)))
	f.Add(append(append([]byte(nil), good...), "{}"...))
	f.Add([]byte(strings.Replace(string(good), `"/docs/*.md"`, `"*.md"`, 1)))
	f.Add([]byte(strings.Replace(string(good), `"feature/*"`, `"release/*"`, 1)))
	f.Add([]byte(`{}`))
	f.Add([]byte(`null`))
	f.Add([]byte(`[[[[[[[[[[]]]]]]]]]]`))
	f.Add([]byte(`{"version": 1, "fetch": {"fetch": {"fetch": {}}}}`))
	f.Add([]byte(""))
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Parse(data)
		if err != nil {
			return
		}
		sum := sha256.Sum256(data)
		if p.Digest() != hex.EncodeToString(sum[:]) {
			t.Fatalf("digest %s", p.Digest())
		}
		again, err := Parse(data)
		if err != nil || again.Digest() != p.Digest() || again.PlanDigest() != p.PlanDigest() {
			t.Fatalf("read again: %v", err)
		}
		for _, ref := range []string{"develop", "master", "main", "release/1", "hotfix/1"} {
			if p.TargetAllowed("refs/heads/" + ref) {
				t.Fatalf("%s is allowed as a target", ref)
			}
		}
		ord := p.Ordinary()
		for _, path := range []string{"", "/", "a//b", "./a", "a/..", "a:b", "a~1"} {
			if ord(path) {
				t.Fatalf("%q is ordinary", path)
			}
		}
		if len(p.Gates()) == 0 || len(p.Gates()) > MaxGates {
			t.Fatalf("%d gates", len(p.Gates()))
		}
	})
}
