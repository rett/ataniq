package launcher

import (
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/buildtags"
	"ataniq/internal/buildtags/buildtagstest"
	"ataniq/internal/launcher/brokerwire"
)

func TestCheckExecutable(t *testing.T) {
	fx := buildtagstest.Fixtures(t)
	read := func(name string) []byte {
		b, err := os.ReadFile(fx[name])
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, name := range buildtagstest.Variants() {
		t.Run(name, func(t *testing.T) {
			tr := newTree(t)
			tr.install(tr.lay.HolderExe, read(name))
			trust, err := loadTrust(tr.root, tr.lay)
			if err != nil {
				t.Fatal(err)
			}
			cfg := &Config{Root: tr.root, Layout: tr.lay, Mode: modeRelease}
			_, r := checkExecutable(cfg, trust, tr.lay.HolderExe)
			if name == buildtagstest.Untagged {
				if r != nil {
					t.Fatalf("untagged: %v", r)
				}
				return
			}
			want := name
			if name == buildtagstest.Unreadable {
				want = buildtags.DetailUnreadable
			}
			if name == buildtagstest.DevLaunch {
				want = buildtags.TagDevLaunch
			}
			if r == nil || r.Code != brokerwire.CodeTaggedExecutable || !strings.Contains(r.Detail, want) {
				t.Fatalf("%s: %v", name, r)
			}
		})
	}

	t.Run("digest and rules", func(t *testing.T) {
		tr := newTree(t)
		trust, err := loadTrust(tr.root, tr.lay)
		if err != nil {
			t.Fatal(err)
		}
		cfg := &Config{Root: tr.root, Layout: tr.lay, Mode: modeRelease}
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r != nil {
			t.Fatal(r)
		}
		// Bytes that differ from the pinned ones.
		tr.write(path.Join(tr.lay.LibDir, tr.lay.HolderExe), "changed", 0o755)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeDigestMismatch {
			t.Errorf("changed bytes: %v", r)
		}
		// A group-writable executable, a symlink in its place.
		tr.install(tr.lay.HolderExe, []byte("holder bytes"))
		os.Chmod(tr.abs(path.Join(tr.lay.LibDir, tr.lay.HolderExe)), 0o775)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeTrustRoot {
			t.Errorf("group-writable: %v", r)
		}
		full := tr.abs(path.Join(tr.lay.LibDir, tr.lay.HolderExe))
		os.Remove(full)
		os.Symlink(filepath.Join(tr.root, tr.lay.LibDir, tr.lay.ProbeExe), full)
		if _, r := checkExecutable(cfg, trust, tr.lay.HolderExe); r == nil || r.Code != brokerwire.CodeTrustRoot {
			t.Errorf("symlink: %v", r)
		}
	})
}
