package renderbroker

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

const revision16Digest = "2e93aaece8fca946b822e9b58b37b7c834a9df938ea85e251573f19add79fed3"

func TestVendor(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate vendor test source")
	}
	tree := os.DirFS(filepath.Join(filepath.Dir(file), "testdata", "render-broker"))
	manifest, err := fs.ReadFile(tree, "MANIFEST.sha256")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(manifest)); got != revision16Digest {
		t.Fatalf("MANIFEST.sha256 digest = %s, want %s", got, revision16Digest)
	}
	pending := parseManifest(t, string(manifest))
	listed := len(pending)
	homePath := regexp.MustCompile(`/home/[A-Za-z]`)
	var vectors int
	err = fs.WalkDir(tree, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s: expected a regular file", name)
		}
		data, err := fs.ReadFile(tree, name)
		if err != nil {
			return err
		}
		if homePath.Match(data) {
			return fmt.Errorf("%s: contains an absolute home-directory path", name)
		}
		if name == "MANIFEST.sha256" {
			return nil
		}
		want, ok := pending[name]
		if !ok {
			return fmt.Errorf("%s: absent from manifest", name)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
			return fmt.Errorf("%s: digest = %s, want %s", name, got, want)
		}
		delete(pending, name)
		if strings.HasPrefix(name, "vectors/") {
			vectors++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name := range pending {
		t.Errorf("%s: listed in manifest but missing from tree", name)
	}
	cases := checkBrokerCases(t, tree)
	t.Logf("%d broker cases, %d vector files, %d files listed in manifest", cases, vectors, listed)
}

func parseManifest(t *testing.T, manifest string) map[string]string {
	t.Helper()
	body, ok := strings.CutSuffix(manifest, "\n")
	if !ok {
		t.Fatal("MANIFEST.sha256 lacks a final newline")
	}
	lineFormat := regexp.MustCompile(`^([0-9a-f]{64})  ([^[:space:]].*)$`)
	entries := make(map[string]string)
	var previous string
	for line := range strings.SplitSeq(body, "\n") {
		fields := lineFormat.FindStringSubmatch(line)
		if fields == nil {
			t.Fatalf("malformed manifest line %q", line)
		}
		name := fields[2]
		if !fs.ValidPath(name) || name == "." || strings.Contains(name, "..") || strings.ContainsAny(name, "\\\r\x00") {
			t.Fatalf("invalid manifest path %q", name)
		}
		if name <= previous {
			t.Fatalf("manifest paths must be unique and sorted: %q follows %q", name, previous)
		}
		entries[name] = fields[1]
		previous = name
	}
	return entries
}

func checkBrokerCases(t *testing.T, tree fs.FS) int {
	t.Helper()
	const dir = "vectors/flux-3-1"
	data, err := fs.ReadFile(tree, dir+"/cases.md")
	if err != nil {
		t.Fatal(err)
	}
	// The first table indexes broker cases. The next section indexes Qargi cases.
	broker, _, ok := strings.Cut(string(data), "\n## qargi side ")
	if !ok {
		t.Fatal("cases.md: missing Qargi section")
	}
	_, rows, ok := strings.Cut(broker, "| File | Case | Expected per event |\n|---|---|---|\n")
	if !ok {
		t.Fatal("cases.md: missing broker case table")
	}
	names := make(map[string]bool)
	caseRow := regexp.MustCompile("^\\| `([^`/]+\\.json)` \\| ")
	for row := range strings.SplitSeq(strings.TrimRight(rows, "\n"), "\n") {
		match := caseRow.FindStringSubmatch(row)
		if match == nil {
			t.Fatalf("cases.md: malformed broker case row %q", row)
		}
		if names[match[1]] {
			t.Fatalf("cases.md: duplicate broker case %q", match[1])
		}
		names[match[1]] = true
	}
	entries, err := fs.ReadDir(tree, dir)
	if err != nil {
		t.Fatal(err)
	}
	var files int
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), ".json") {
			files++
			if !names[entry.Name()] {
				t.Fatalf("%s: missing from broker case table", entry.Name())
			}
		}
	}
	if len(names) != files {
		t.Fatalf("cases.md names %d broker cases, found %d case files", len(names), files)
	}
	return len(names)
}
