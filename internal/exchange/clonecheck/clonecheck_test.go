package clonecheck

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/exchange/safefs"
)

// newClone makes the folders of a clone, without git: the check reads names
// only. It returns the clone's folder.
func newClone(t *testing.T, parent string) string {
	t.Helper()
	clone := filepath.Join(parent, "clone")
	for _, d := range []string{"objects/info", "objects/pack", "refs/heads", "hooks", "info"} {
		if err := os.MkdirAll(filepath.Join(clone, ".git", d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(clone, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return clone
}

func open(t *testing.T, dir string) *safefs.Root {
	t.Helper()
	r, err := safefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

// plant is a change below a clone's .git folder.
type plant func(t *testing.T, gitDir string)

func writeAt(rel, text string) plant {
	return func(t *testing.T, gitDir string) {
		p := filepath.Join(gitDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func linkAt(rel string) plant {
	return func(t *testing.T, gitDir string) {
		p := filepath.Join(gitDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nonexistent/x", p); err != nil {
			t.Fatal(err)
		}
	}
}

func folderAt(rel string) plant {
	return func(t *testing.T, gitDir string) {
		if err := os.MkdirAll(filepath.Join(gitDir, rel), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

// swapAt moves rel elsewhere and leaves a symlink to it in its place.
func swapAt(rel string) plant {
	return func(t *testing.T, gitDir string) {
		p := filepath.Join(gitDir, rel)
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Rename(p, elsewhere); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, p); err != nil {
			t.Fatal(err)
		}
	}
}

func removeAt(rel string) plant {
	return func(t *testing.T, gitDir string) {
		if err := os.RemoveAll(filepath.Join(gitDir, rel)); err != nil {
			t.Fatal(err)
		}
	}
}

// fileAt puts a file in the place of the folder rel.
func fileAt(rel, text string) plant {
	return func(t *testing.T, gitDir string) {
		removeAt(rel)(t, gitDir)
		writeAt(rel, text)(t, gitDir)
	}
}

var cases = []struct {
	name   string
	plant  plant
	reason string
}{
	{".git a symlink", swapAt("."), "the .git folder of the clone is not a real folder"},
	{".git a file with a gitdir line", fileAt(".", "gitdir: /elsewhere/.git\n"), "the .git folder of the clone is not a real folder"},
	{".git missing", removeAt("."), "the .git folder of the clone is missing or cannot be checked"},
	{".git/objects a symlink", swapAt("objects"), "the object folder of the clone is not a real folder"},
	{".git/objects a file", fileAt("objects", ""), "the object folder of the clone is not a real folder"},
	{".git/objects missing", removeAt("objects"), "the object folder of the clone is missing or cannot be checked"},
	{"alternates", writeAt("objects/info/alternates", "/elsewhere/objects\n"), "the clone has an alternates file"},
	{"alternates empty", writeAt("objects/info/alternates", ""), "the clone has an alternates file"},
	{"alternates a symlink", linkAt("objects/info/alternates"), "the clone has an alternates file"},
	{"alternates a folder", folderAt("objects/info/alternates"), "the clone has an alternates file"},
	{"http alternates", writeAt("objects/info/http-alternates", "http://example.invalid/\n"), "the clone has an http-alternates file"},
	{"http alternates a symlink", linkAt("objects/info/http-alternates"), "the clone has an http-alternates file"},
	{"objects/info a symlink", swapAt("objects/info"), "the clone cannot be checked for an alternates file"},
	{"objects/info a file", fileAt("objects/info", ""), "the clone cannot be checked for an alternates file"},
	{"commondir", writeAt("commondir", "../elsewhere\n"), "the clone has a commondir file"},
	{"commondir a symlink", linkAt("commondir"), "the clone has a commondir file"},
	{"gitdir", writeAt("gitdir", "/elsewhere/.git\n"), "the clone has a gitdir file"},
	{"gitdir a folder", folderAt("gitdir"), "the clone has a gitdir file"},
	{"shallow", writeAt("shallow", ""), "the clone is shallow"},
	{"shallow with content", writeAt("shallow", strings.Repeat("0", 40)+"\n"), "the clone is shallow"},
	{"shallow a symlink", linkAt("shallow"), "the clone is shallow"},
	{"shallow a folder", folderAt("shallow"), "the clone is shallow"},
}

// TestCloneCheckList holds each planted case, through a root on the clone and
// through a root above it, and a clean clone.
func TestCloneCheckList(t *testing.T) {
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			clone := newClone(t, parent)
			tc.plant(t, filepath.Join(clone, ".git"))
			for _, way := range []struct {
				root *safefs.Root
				rel  string
			}{{open(t, clone), "."}, {open(t, parent), "clone"}} {
				err := Check(way.root, way.rel)
				if !errors.Is(err, ErrHostile) {
					t.Fatalf("Check(%q) = %v, want ErrHostile", way.rel, err)
				}
				if err.Error() != tc.reason {
					t.Errorf("Check(%q) says %q, want %q", way.rel, err, tc.reason)
				}
			}
		})
	}

	t.Run("a folder that cannot be read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a folder of mode 0")
		}
		clone := newClone(t, t.TempDir())
		info := filepath.Join(clone, ".git", "objects", "info")
		if err := os.Chmod(info, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(info, 0o700) })
		if err := Check(open(t, clone), "."); !errors.Is(err, ErrHostile) || err.Error() != "the clone cannot be checked for an alternates file" {
			t.Errorf("Check = %v", err)
		}
	})

	t.Run("a clean clone passes", func(t *testing.T) {
		parent := t.TempDir()
		clone := newClone(t, parent)
		// What the check leaves alone: hooks, config and other files.
		writeAt("hooks/pre-commit", "#!/bin/sh\n")(t, filepath.Join(clone, ".git"))
		writeAt("objects/info/packs", "\n")(t, filepath.Join(clone, ".git"))
		writeAt("config", "[core]\n")(t, filepath.Join(clone, ".git"))
		if err := Check(open(t, clone), "."); err != nil {
			t.Errorf("Check(.) = %v", err)
		}
		if err := Check(open(t, parent), "clone"); err != nil {
			t.Errorf("Check(clone) = %v", err)
		}
	})

	t.Run("the clone a symlink below the root", func(t *testing.T) {
		parent := t.TempDir()
		clone := newClone(t, t.TempDir())
		if err := os.Symlink(clone, filepath.Join(parent, "clone")); err != nil {
			t.Fatal(err)
		}
		if err := Check(open(t, parent), "clone"); !errors.Is(err, ErrHostile) {
			t.Errorf("Check through a symlink = %v", err)
		}
	})

	t.Run("the text holds no name from the clone", func(t *testing.T) {
		parent := t.TempDir()
		clone := newClone(t, parent)
		writeAt("objects/info/alternates", "exchange-sample-marker\n")(t, filepath.Join(clone, ".git"))
		err := Check(open(t, clone), ".")
		if err == nil || strings.Contains(err.Error(), "exchange-sample-marker") || strings.Contains(err.Error(), parent) {
			t.Errorf("Check = %v", err)
		}
	})
}
