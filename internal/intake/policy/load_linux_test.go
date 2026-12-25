//go:build linux

package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// policyFolder makes a folder of mode 0755 with a policy file of mode 0644
// holding data, and returns the folder and the file's path.
func policyFolder(t *testing.T, data []byte) (dir, file string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), "policies")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	chmod(t, dir, 0o755)
	file = filepath.Join(dir, "ataniq.json")
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Fatal(err)
	}
	chmod(t, file, 0o644)
	return dir, file
}

func chmod(t *testing.T, p string, m os.FileMode) {
	t.Helper()
	if err := os.Chmod(p, m); err != nil {
		t.Fatal(err)
	}
}

// refusedWith checks that Load refuses path with an error that holds want.
func refusedWith(t *testing.T, name, path, want string) {
	t.Helper()
	p, err := Load(path)
	if err == nil {
		t.Errorf("%s: loaded %+v", name, p)
		return
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("%s: %v, want an error about %q", name, err, want)
	}
}

// TestPolicyLoadChecks: Load reads a policy only from a regular file reached
// without a link, owned by the wanted owner and not writable by group or
// others, in a folder of the same kind, and only up to 64 KiB. The wanted
// owners are root's unless a test of this package sets them, and the file's
// and the folder's are set apart so that each refusal is its own.
func TestPolicyLoadChecks(t *testing.T) {
	if f, d := wantedOwners(); f != 0 || d != 0 {
		t.Fatalf("Load wants the owners %d and %d, not root", f, d)
	}
	me := uint32(os.Getuid())
	data := render(t, sample())
	_, file := policyFolder(t, data)
	if me != 0 {
		refusedWith(t, "a file of this account, wanted owner root", file, "owned by uid")
	}

	setWantedOwners(t, me, me)
	p, err := Load(file)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	sum := sha256.Sum256(data)
	if p.Digest() != hex.EncodeToString(sum[:]) || p.Project() != "ataniq" {
		t.Errorf("loaded %s %s", p.Digest(), p.Project())
	}

	t.Run("another owner of the file", func(t *testing.T) {
		setWantedOwners(t, me+1, me)
		refusedWith(t, "another owner of the file", file, "file is owned by uid")
	})
	t.Run("a folder owned by another", func(t *testing.T) {
		setWantedOwners(t, me, me+1)
		refusedWith(t, "a folder owned by another", file, "folder is owned by uid")
	})
	for _, c := range []struct {
		name         string
		file, folder os.FileMode
		want         string
	}{
		{"a group-writable file", 0o664, 0o755, "file is writable"},
		{"a world-writable file", 0o646, 0o755, "file is writable"},
		{"a group-writable folder", 0o644, 0o775, "folder is writable"},
		{"a world-writable folder", 0o644, 0o757, "folder is writable"},
	} {
		dir, f := policyFolder(t, data)
		chmod(t, f, c.file)
		chmod(t, dir, c.folder)
		refusedWith(t, c.name, f, c.want)
	}

	// A link as the file, and a link as the folder.
	dir, real := policyFolder(t, data)
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, "a link as the file", link, "open the file")
	dirLink := filepath.Join(t.TempDir(), "policies-link")
	if err := os.Symlink(dir, dirLink); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, "a link as the folder", filepath.Join(dirLink, "ataniq.json"), "open the folder")
	// A link in a folder above the policy's folder is followed, and the owner
	// and the mode of the real folder still decide.
	t.Run("a link in a folder above", func(t *testing.T) {
		dir, _ := policyFolder(t, data)
		via := filepath.Join(t.TempDir(), "via")
		if err := os.Symlink(filepath.Dir(dir), via); err != nil {
			t.Fatal(err)
		}
		through := filepath.Join(via, filepath.Base(dir), "ataniq.json")
		p, err := Load(through)
		if err != nil {
			t.Fatalf("Load through a link in a folder above: %v", err)
		}
		if p.Digest() != hex.EncodeToString(sum[:]) {
			t.Errorf("loaded %s through the link", p.Digest())
		}
		setWantedOwners(t, me, me+1)
		refusedWith(t, "through the link, a folder owned by another", through, "folder is owned by uid")
		setWantedOwners(t, me, me)
		chmod(t, dir, 0o775)
		refusedWith(t, "through the link, a group-writable folder", through, "folder is writable")
	})
	// A folder in the place of the file.
	if err := os.Mkdir(filepath.Join(dir, "sub.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	refusedWith(t, "a folder as the file", filepath.Join(dir, "sub.json"), "open the file")

	// 64 KiB loads, one byte more does not.
	pad := func(n int) []byte { return append(append([]byte(nil), data...), strings.Repeat(" ", n-len(data))...) }
	_, at := policyFolder(t, pad(MaxFileBytes))
	if _, err := Load(at); err != nil {
		t.Errorf("a file of 64 KiB: %v", err)
	}
	_, over := policyFolder(t, pad(MaxFileBytes+1))
	refusedWith(t, "a file of 64 KiB plus one", over, "more than 65536 bytes")

	// The path must be absolute and clean.
	refusedWith(t, "a relative path", "policies/ataniq.json", "absolute and clean")
	refusedWith(t, "a path that is not clean", filepath.Dir(file)+"/./ataniq.json", "absolute and clean")
	refusedWith(t, "a path that names a folder", filepath.Dir(file)+"/", "absolute and clean")
	refusedWith(t, "a missing file", filepath.Join(filepath.Dir(file), "none.json"), "open the file")
}

// sysInfo is a FileInfo whose Sys gives the value sys.
type sysInfo struct {
	fs.FileInfo
	sys any
}

func (fi sysInfo) Sys() any { return fi.sys }

// TestPolicyOwnerCannotBeRead: a file or a folder whose FileInfo does not say
// who owns it is refused, also when root is the wanted owner, whose uid is the
// zero value.
func TestPolicyOwnerCannotBeRead(t *testing.T) {
	_, file := policyFolder(t, render(t, sample()))
	real, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	// The same FileInfo with its own Sys is accepted, so what is refused below
	// is the value of Sys alone.
	if err := checkOwned("file", sysInfo{real, real.Sys()}, uint32(os.Getuid())); err != nil {
		t.Fatalf("the real value: %v", err)
	}
	for name, sys := range map[string]any{
		"nil":                          nil,
		"a number":                     7,
		"a struct without Uid":         struct{ Mode uint32 }{0o644},
		"a pointer to one without Uid": &struct{ Mode uint32 }{0o644},
		"a nil pointer":                (*struct{ Uid uint32 })(nil),
		"a Uid that is no number":      struct{ Uid string }{"0"},
	} {
		for _, what := range []string{"file", "folder"} {
			err := checkOwned(what, sysInfo{real, sys}, 0)
			if err == nil || !strings.Contains(err.Error(), "the owner of the "+what+" cannot be read") {
				t.Errorf("%s, Sys gives %s: %v", what, name, err)
			}
		}
	}
}
