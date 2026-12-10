package packfs

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"

	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbstate"
)

const vectorRoot = "../testdata/render-broker/vectors"

// testOpts is the walk of the tests: the packs they make in temporary
// folders are the test's own uid's, where the service requires root's.
var testOpts = Options{Owner: uint32(os.Getuid())}

// put writes a regular file at mode, making its parents at 0755.
func put(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
}

// goodPack makes a small valid pack in a new temp folder and answers its
// root.
func goodPack(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "pack")
	put(t, filepath.Join(root, "generator.json"), []byte(`{"rules":"generator-rules/1"}`+"\n"), 0o644)
	put(t, filepath.Join(root, "checks", "size.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
	mkdir(t, filepath.Join(root, "empty"))
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if got := CodeOf(err); got != code {
		t.Fatalf("got %v (code %q), want code %q", err, got, code)
	}
}

// The vector cases of section 2.4, made on disk. The digest of every
// accepted case and the code of every refusal are the vector's. Four cases
// cannot be made by an unprivileged process on a file system: "device"
// (mknod of a device needs CAP_MKNOD), "dot-dot" and "double-slash" (a name
// holds no slash) and "file-directory-clash" (a and a/b cannot both exist).
// rbpack's tests cover them on the entry list.
func TestLoadSkillManifestVectors(t *testing.T) {
	raw, err := os.ReadFile(vectorRoot + "/common/skill-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []struct {
			Name    string
			SHA256  string
			Refused string
			Entries []struct {
				Path, Type string
				ContentB64 string `json:"content_b64"`
				Mode       uint32
			}
		}
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	unmakeable := map[string]bool{"device": true, "dot-dot": true, "double-slash": true, "file-directory-clash": true}
	ran := 0
	for _, c := range doc.Cases {
		if unmakeable[c.Name] {
			continue
		}
		ran++
		t.Run(c.Name, func(t *testing.T) {
			base := t.TempDir()
			real := filepath.Join(base, "real")
			mkdir(t, real)
			root := real
			for _, e := range c.Entries {
				p := filepath.Join(real, filepath.FromSlash(e.Path))
				switch e.Type {
				case "file":
					data, err := base64.StdEncoding.DecodeString(e.ContentB64)
					if err != nil {
						t.Fatal(err)
					}
					put(t, p, data, os.FileMode(e.Mode))
				case "dir":
					mkdir(t, p)
					if err := os.Chmod(p, os.FileMode(e.Mode)); err != nil {
						t.Fatal(err)
					}
				case "symlink":
					if e.Path == "." {
						root = filepath.Join(base, "link")
						if err := os.Symlink(real, root); err != nil {
							t.Fatal(err)
						}
						continue
					}
					mkdir(t, filepath.Dir(p))
					if err := os.Symlink("generator.json", p); err != nil {
						t.Fatal(err)
					}
				case "fifo":
					mkdir(t, filepath.Dir(p))
					if err := syscall.Mkfifo(p, e.Mode); err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatalf("entry type %q", e.Type)
				}
			}
			if err := os.Chmod(real, 0o755); err != nil {
				t.Fatal(err)
			}
			p, err := testOpts.Load(root)
			if c.Refused != "" {
				wantCode(t, err, c.Refused)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.Digest != c.SHA256 {
				t.Fatalf("digest %s, want %s", p.Digest, c.SHA256)
			}
		})
	}
	if ran != len(doc.Cases)-len(unmakeable) || ran < 18 {
		t.Fatalf("ran %d vector cases", ran)
	}
}

// copyPack copies a pack directory of the vectors into dst at modes 0644 and
// 0755 (0755 for a file whose owner execute bit is set), whatever the
// checkout's umask made them.
func copyPack(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			mkdir(t, target)
			return os.Chmod(target, 0o755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if info.Mode()&0o100 != 0 {
			mode = 0o755
		}
		put(t, target, data, mode)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func fixtureDigests(t *testing.T) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(vectorRoot + "/common/skill-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Fixtures map[string]string }
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for k, v := range doc.Fixtures {
		out[filepath.Base(k)] = v
	}
	if len(out) == 0 {
		t.Fatal("no fixtures")
	}
	return out
}

// The registry of the fixture packs answers the vector digests, and the
// core computes the same digests over the loaded forms.
func TestRegistryFixturePacks(t *testing.T) {
	want := fixtureDigests(t)
	folder := filepath.Join(t.TempDir(), DirName)
	mkdir(t, folder)
	for name := range want {
		copyPack(t, filepath.Join(vectorRoot, "flux-3-1", name), filepath.Join(folder, name))
	}
	r, err := testOpts.LoadRegistry(folder)
	if err != nil {
		t.Fatal(err)
	}
	packs := r.FS()
	if !slices.Equal(slices.Sorted(maps.Keys(packs)), slices.Sorted(maps.Keys(want))) {
		t.Fatalf("packs %v", slices.Sorted(maps.Keys(packs)))
	}
	if got := r.Digests(); !slices.Equal(got, slices.Sorted(maps.Values(want))) {
		t.Fatalf("digests %v", got)
	}
	for name, digest := range want {
		p, ok := r.Lookup(digest)
		if !ok || p.Name != name || p.Digest != digest {
			t.Fatalf("%s: lookup %v %v", name, p, ok)
		}
		core, err := rbstate.ManifestDigest(name, packs[name])
		if err != nil || core != digest {
			t.Fatalf("%s: core digest %s %v, want %s", name, core, err, digest)
		}
		if err := rbpack.CheckManifestText(p.Manifest); err != nil {
			t.Fatalf("%s: manifest: %v", name, err)
		}
	}
	if _, ok := r.Lookup("sha256:" + strings.Repeat("0", 64)); ok {
		t.Fatal("an unknown digest is found")
	}
	p, _ := r.Lookup(want["pack-fixture"])
	if _, err := rbpack.LoadRules(p.FS); err != nil {
		t.Fatalf("rules of the loaded fixture pack: %v", err)
	}
}

func TestLoadGoodPack(t *testing.T) {
	root := goodPack(t)
	p, err := testOpts.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := fstest.TestFS(p.FS, "generator.json", "checks/size.sh", "empty"); err != nil {
		t.Fatal(err)
	}
	core, err := rbstate.ManifestDigest("pack", p.FS)
	if err != nil || core != p.Digest {
		t.Fatalf("core digest %s %v, loaded %s", core, err, p.Digest)
	}
	disk, err := rbstate.ManifestDigest("pack", os.DirFS(root))
	if err != nil || disk != p.Digest {
		t.Fatalf("disk digest %s %v, loaded %s", disk, err, p.Digest)
	}
	info, err := fs.Stat(p.FS, "checks/size.sh")
	if err != nil || info.Mode() != 0o755 {
		t.Fatalf("size.sh %v %v", info, err)
	}
	// The loaded form is a copy: neither a change on disk nor a change to
	// bytes it answered changes it.
	data, _ := p.FS.ReadFile("generator.json")
	data[0] = 'X'
	put(t, filepath.Join(root, "generator.json"), []byte("changed\n"), 0o644)
	again, _ := p.FS.ReadFile("generator.json")
	if !bytes.HasPrefix(again, []byte(`{"rules"`)) {
		t.Fatalf("loaded bytes changed: %q", again)
	}
}

// A root spelled relative to the working directory, with ignored empty and
// "." components, loads the same pack; a ".." component is refused.
func TestLoadRootSpelling(t *testing.T) {
	root := goodPack(t)
	want, err := testOpts.Load(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Dir(root))
	for _, spelling := range []string{"pack", "./pack/", "pack//", ".//pack"} {
		p, err := testOpts.Load(spelling)
		if err != nil || p.Digest != want.Digest {
			t.Fatalf("%q: %v %v", spelling, p, err)
		}
	}
	t.Chdir(root)
	if p, err := testOpts.Load("."); err != nil || p.Digest != want.Digest {
		t.Fatalf(".: %v %v", p, err)
	}
	for _, spelling := range []string{"", "../pack", "x/../pack"} {
		_, err := testOpts.Load(spelling)
		wantCode(t, err, CodeRootInvalid)
	}
}

func TestLoadRefusals(t *testing.T) {
	cases := map[string]struct {
		code string
		make func(t *testing.T, root string) string // answers the root to load
	}{
		"file link": {CodeLink, func(t *testing.T, root string) string {
			must(t, os.Symlink("generator.json", filepath.Join(root, "alias.json")))
			return root
		}},
		"directory link": {CodeLink, func(t *testing.T, root string) string {
			must(t, os.Symlink("checks", filepath.Join(root, "more")))
			return root
		}},
		"link out of the root": {CodeLink, func(t *testing.T, root string) string {
			outside := filepath.Join(filepath.Dir(root), "outside")
			put(t, filepath.Join(outside, "secret"), []byte("outside\n"), 0o644)
			must(t, os.Symlink("../../outside", filepath.Join(root, "checks", "escape")))
			return root
		}},
		"dangling link": {CodeLink, func(t *testing.T, root string) string {
			must(t, os.Symlink("/nonexistent", filepath.Join(root, "gone")))
			return root
		}},
		"link at the root": {CodeLink, func(t *testing.T, root string) string {
			link := filepath.Join(filepath.Dir(root), "linked")
			must(t, os.Symlink(root, link))
			return link
		}},
		"link above the root": {CodeLink, func(t *testing.T, root string) string {
			link := filepath.Join(filepath.Dir(root), "up")
			must(t, os.Symlink(filepath.Dir(root), link))
			return filepath.Join(link, "pack")
		}},
		"FIFO": {CodeSpecialFile, func(t *testing.T, root string) string {
			must(t, syscall.Mkfifo(filepath.Join(root, "checks", "pipe"), 0o644))
			return root
		}},
		"socket": {CodeSpecialFile, func(t *testing.T, root string) string {
			must(t, syscall.Mknod(filepath.Join(root, "sock"), syscall.S_IFSOCK|0o644, 0))
			return root
		}},
		"case collision of files": {CodeCaseCollision, func(t *testing.T, root string) string {
			put(t, filepath.Join(root, "Generator.json"), []byte("{}\n"), 0o644)
			return root
		}},
		"case collision of a directory and a file": {CodeCaseCollision, func(t *testing.T, root string) string {
			mkdir(t, filepath.Join(root, "GENERATOR.JSON"))
			return root
		}},
		"case collision of directories": {CodeCaseCollision, func(t *testing.T, root string) string {
			put(t, filepath.Join(root, "Checks", "other.sh"), []byte("x\n"), 0o644)
			return root
		}},
		"group-writable file": {CodeMode, func(t *testing.T, root string) string {
			must(t, os.Chmod(filepath.Join(root, "generator.json"), 0o664))
			return root
		}},
		"world-writable directory": {CodeMode, func(t *testing.T, root string) string {
			must(t, os.Chmod(filepath.Join(root, "checks"), 0o757))
			return root
		}},
		"group-writable root": {CodeMode, func(t *testing.T, root string) string {
			must(t, os.Chmod(root, 0o775))
			return root
		}},
		"hard link in the pack": {CodeHardLink, func(t *testing.T, root string) string {
			must(t, os.Link(filepath.Join(root, "generator.json"), filepath.Join(root, "checks", "again.json")))
			return root
		}},
		"hard link out of the pack": {CodeHardLink, func(t *testing.T, root string) string {
			must(t, os.Link(filepath.Join(root, "checks", "size.sh"), filepath.Join(filepath.Dir(root), "outside.sh")))
			return root
		}},
		"setuid file": {CodeMode, func(t *testing.T, root string) string {
			must(t, os.Chmod(filepath.Join(root, "checks", "size.sh"), 0o755|os.ModeSetuid))
			return root
		}},
		"root is a file": {CodeNotADirectory, func(t *testing.T, root string) string {
			return filepath.Join(root, "generator.json")
		}},
		"missing root": {CodeUnreadable, func(t *testing.T, root string) string {
			return filepath.Join(root, "absent")
		}},
		"no file": {"EMPTY_PACK", func(t *testing.T, root string) string {
			empty := filepath.Join(filepath.Dir(root), "bare")
			mkdir(t, filepath.Join(empty, "only"))
			return empty
		}},
		"name with LF": {"PATH_INVALID", func(t *testing.T, root string) string {
			put(t, filepath.Join(root, "bad\nname"), []byte("x\n"), 0o644)
			return root
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := c.make(t, goodPack(t))
			p, err := testOpts.Load(root)
			if p != nil {
				t.Fatalf("loaded %v", p)
			}
			wantCode(t, err, c.code)
		})
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The walk's limits: a file over MaxFileBytes and a pack deeper than
// section 2.4 allows.
func TestLoadLimits(t *testing.T) {
	root := goodPack(t)
	f, err := os.Create(filepath.Join(root, "big"))
	must(t, err)
	must(t, f.Truncate(MaxFileBytes+1))
	must(t, f.Close())
	_, err = testOpts.Load(root)
	wantCode(t, err, CodeTooLarge)

	root = goodPack(t)
	deep := root
	for range maxSegments {
		deep = filepath.Join(deep, "d")
	}
	put(t, filepath.Join(deep, "leaf"), []byte("x\n"), 0o644)
	_, err = testOpts.Load(root)
	wantCode(t, err, CodePathTooDeep)
}

func TestRegistryRefusals(t *testing.T) {
	folder := func(t *testing.T) string {
		dir := filepath.Join(t.TempDir(), DirName)
		copyPack(t, goodPack(t), filepath.Join(dir, "one"))
		must(t, os.Chmod(dir, 0o755))
		return dir
	}
	cases := map[string]struct {
		code string
		make func(t *testing.T, dir string) string
	}{
		"duplicate digest": {CodeDuplicatePack, func(t *testing.T, dir string) string {
			copyPack(t, filepath.Join(dir, "one"), filepath.Join(dir, "two"))
			return dir
		}},
		"a file in the folder": {CodeNotADirectory, func(t *testing.T, dir string) string {
			put(t, filepath.Join(dir, "stray"), []byte("x\n"), 0o644)
			return dir
		}},
		"a pack link": {CodeLink, func(t *testing.T, dir string) string {
			must(t, os.Symlink("one", filepath.Join(dir, "alias")))
			return dir
		}},
		"the folder a link": {CodeLink, func(t *testing.T, dir string) string {
			link := filepath.Join(filepath.Dir(dir), "linked")
			must(t, os.Symlink(dir, link))
			return link
		}},
		"a hard link between packs": {CodeHardLink, func(t *testing.T, dir string) string {
			copyPack(t, goodPack(t), filepath.Join(dir, "two"))
			must(t, os.Remove(filepath.Join(dir, "two", "generator.json")))
			must(t, os.Link(filepath.Join(dir, "one", "generator.json"), filepath.Join(dir, "two", "generator.json")))
			return dir
		}},
		"group-writable folder": {CodeMode, func(t *testing.T, dir string) string {
			must(t, os.Chmod(dir, 0o775))
			return dir
		}},
		"a refused pack": {CodeSpecialFile, func(t *testing.T, dir string) string {
			must(t, syscall.Mkfifo(filepath.Join(dir, "one", "pipe"), 0o644))
			return dir
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r, err := testOpts.LoadRegistry(c.make(t, folder(t)))
			if r != nil {
				t.Fatalf("loaded %v", r)
			}
			wantCode(t, err, c.code)
		})
	}
	t.Run("the refused pack is named", func(t *testing.T) {
		dir := folder(t)
		must(t, syscall.Mkfifo(filepath.Join(dir, "one", "pipe"), 0o644))
		_, err := testOpts.LoadRegistry(dir)
		var e *Error
		if !errors.As(err, &e) || e.Path != "one/pipe" {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("missing folder", func(t *testing.T) {
		_, err := testOpts.LoadRegistry(filepath.Join(t.TempDir(), "absent"))
		if !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("empty folder", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), DirName)
		mkdir(t, dir)
		r, err := testOpts.LoadRegistry(dir)
		if err != nil || len(r.Digests()) != 0 || len(r.FS()) != 0 {
			t.Fatalf("%v %v", r, err)
		}
	})
}

func TestDir(t *testing.T) {
	if d := Dir(); filepath.Base(d) != DirName || !filepath.IsAbs(d) {
		t.Fatalf("Dir %q", d)
	}
}

// An open handle whose status differs from the listing in device, inode or
// mode is refused: the name was swapped between the listing and the open.
func TestReopenChanged(t *testing.T) {
	root := goodPack(t)
	dirfd, err := syscall.Open(root, dirFlags, 0)
	must(t, err)
	defer syscall.Close(dirfd)
	listed, err := listing(dirfd, "generator.json")
	must(t, err)
	fd, _, err := reopen(dirfd, "generator.json", "generator.json", fileFlags, listed)
	must(t, err)
	syscall.Close(fd)
	for name, change := range map[string]func(*syscall.Stat_t){
		"inode":  func(st *syscall.Stat_t) { st.Ino++ },
		"device": func(st *syscall.Stat_t) { st.Dev++ },
		"mode":   func(st *syscall.Stat_t) { st.Mode ^= 0o100 },
		"owner":  func(st *syscall.Stat_t) { st.Uid++ },
	} {
		other := listed
		change(&other)
		_, _, err := reopen(dirfd, "generator.json", "generator.json", fileFlags, other)
		if CodeOf(err) != CodeChanged {
			t.Fatalf("%s: got %v", name, err)
		}
	}
}

// The service's loaders require root: a folder, pack or entry of any other uid
// is refused, the folder or root first, and the code names the owner rule.
// The tests make their trees as their own uid, which is never root here.
func TestOwner(t *testing.T) {
	uid := uint32(os.Getuid())
	if uid == 0 {
		t.Skip("the test needs a tree owned by a uid other than root")
	}
	root := goodPack(t)
	for name, load := range map[string]func() error{
		"Load":                 func() error { _, err := Load(root); return err },
		"Options{}.Load":       func() error { _, err := Options{}.Load(root); return err },
		"another owner's Load": func() error { _, err := Options{Owner: uid + 1}.Load(root); return err },
	} {
		err := load()
		wantCode(t, err, CodeOwner)
		var e *Error
		if !errors.As(err, &e) || e.Path != "." {
			t.Fatalf("%s: got %v, want the refusal at the root", name, err)
		}
	}

	dir := filepath.Join(t.TempDir(), "packs")
	copyPack(t, root, filepath.Join(dir, "one"))
	must(t, os.Chmod(dir, 0o755))
	r, err := LoadRegistry(dir)
	if r != nil {
		t.Fatalf("loaded %v", r)
	}
	wantCode(t, err, CodeOwner)
	var e *Error
	if !errors.As(err, &e) || e.Path != dir {
		t.Fatalf("got %v, want the refusal at the folder", err)
	}
	if _, err := testOpts.LoadRegistry(dir); err != nil {
		t.Fatalf("the test's own uid: %v", err)
	}
}

// An entry below a root of the right owner is judged on its own: another
// owner refuses it, named by its path, before its mode.
func TestCheckEntryOwner(t *testing.T) {
	o := Options{Owner: 0}
	var st syscall.Stat_t
	st.Mode = syscall.S_IFREG | 0o666
	st.Nlink = 1
	st.Uid = 1000
	err := o.check(st, "checks/size.sh")
	wantCode(t, err, CodeOwner)
	var e *Error
	if !errors.As(err, &e) || e.Path != "checks/size.sh" {
		t.Fatalf("got %v", err)
	}
	st.Uid = 0
	wantCode(t, o.check(st, "x"), CodeMode)
	st.Mode = syscall.S_IFREG | 0o644
	st.Nlink = 2
	wantCode(t, o.check(st, "x"), CodeHardLink)
	st.Nlink = 1
	if err := o.check(st, "x"); err != nil {
		t.Fatal(err)
	}
	// A directory has a link per subdirectory: only a file's count counts.
	st.Mode = syscall.S_IFDIR | 0o755
	st.Nlink = 5
	if err := o.check(st, "d"); err != nil {
		t.Fatal(err)
	}
}
