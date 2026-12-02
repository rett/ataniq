package activation

import (
	"bytes"
	"crypto/ed25519"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/hostlayout"
)

// ownerIsMe is the trust rule of the tests: the files of a temporary tree are
// the test user's own, and not writable by group or others.
func ownerIsMe(st unix.Stat_t) error {
	if int(st.Uid) != os.Geteuid() || st.Mode&0o022 != 0 {
		return errUntrusted
	}
	return nil
}

// The files of the tree, below base, and their golden sources.
var installed = []struct{ rel, fixture string }{
	{"etc/ataniq/managed-activation.json", "record.json"},
	{"etc/ataniq/managed-activation.json.sig", "record.json.sig"},
	{"etc/ataniq/activation-signers", "activation-signers"},
}

const (
	recordRel = "etc/ataniq/managed-activation.json"
	sigRel    = "etc/ataniq/managed-activation.json.sig"
	pinRel    = "etc/ataniq/activation-signers"
)

// installTree makes a temporary tree with the three good files, mode 0644 in
// directories of mode 0755.
func installTree(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "etc/ataniq"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", "etc", "etc/ataniq"} {
		if err := os.Chmod(filepath.Join(base, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range installed {
		put(t, base, f.rel, readFixture(t, f.fixture))
	}
	return base
}

func put(t *testing.T, base, rel string, content []byte) {
	t.Helper()
	p := filepath.Join(base, rel)
	os.Remove(p)
	if err := os.WriteFile(p, content, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
}

// listing is every path of the tree with its mode and size.
func listing(t *testing.T, base string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out = append(out, p+" "+info.Mode().String()+" "+strconv.FormatInt(info.Size(), 10))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func wantState(t *testing.T, st State, status Status, reason Reason) {
	t.Helper()
	if st.Status != status {
		t.Fatalf("status %v (%v), want %v", st.Status, st.Reason, status)
	}
	if status == Valid {
		if st.Reason != nil || st.Verified == nil {
			t.Fatalf("a valid state has a reason or no record: %+v", st)
		}
		return
	}
	if st.Verified != nil || st.Reason == nil || st.Reason.Reason != reason {
		t.Fatalf("state %+v, want reason %s and no record", st, reason)
	}
}

func init() {
	register("AbsentIsOff", func(t *testing.T) {
		empty := t.TempDir()
		onlyEtc := t.TempDir()
		if err := os.Mkdir(filepath.Join(onlyEtc, "etc"), 0o755); err != nil {
			t.Fatal(err)
		}
		noRecord := installTree(t)
		if err := os.Remove(filepath.Join(noRecord, recordRel)); err != nil {
			t.Fatal(err)
		}
		// Root removing the record is deactivation, whatever else is left,
		// even a signature that is not a signature.
		put(t, noRecord, sigRel, []byte("not a signature"))
		for name, base := range map[string]string{"empty tree": empty, "no etc/ataniq": onlyEtc, "signature and pin only": noRecord} {
			before := listing(t, base)
			st := load(base, ownerIsMe)
			wantState(t, st, Off, ReasonAbsent)
			if !reflect.DeepEqual(before, listing(t, base)) {
				t.Fatalf("%s: the tree changed", name)
			}
		}
	})

	register("PartialInstallInvalid", func(t *testing.T) {
		for _, rel := range []string{sigRel, pinRel} {
			base := installTree(t)
			if err := os.Remove(filepath.Join(base, rel)); err != nil {
				t.Fatal(err)
			}
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		base := installTree(t)
		st := load(base, ownerIsMe)
		wantState(t, st, Valid, "")
		if st.Verified.Digest != goldenDigest || !reflect.DeepEqual(st.Verified.Record, fixtureRecord()) {
			t.Fatalf("verified %+v", st.Verified)
		}
		// Damage in any one of the three files is invalid.
		for _, c := range []struct {
			rel     string
			content []byte
		}{
			{recordRel, append(readFixture(t, "record.json"), '\n')},
			{recordRel, bytes.Replace(readFixture(t, "record.json"), []byte("alpha"), []byte("omega"), 1)},
			{recordRel, nil},
			{sigRel, nil},
			{sigRel, bytes.ReplaceAll(readFixture(t, "record.json.sig"), []byte("\n"), []byte("\r\n"))},
			{pinRel, nil},
			{pinRel, []byte("# no key\n")},
		} {
			base := installTree(t)
			put(t, base, c.rel, c.content)
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		// A pin for another key does not verify the record.
		base = installTree(t)
		put(t, base, pinRel, pinFor(seedKey(t, "witness-key.seed").Public().(ed25519.PublicKey)))
		wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		// Files over their limits are refused.
		for rel, size := range map[string]int{recordRel: MaxRecordBytes + 1, sigRel: maxSignatureBytes + 1, pinRel: maxPinBytes + 1} {
			base := installTree(t)
			put(t, base, rel, bytes.Repeat([]byte("#"), size))
			st := load(base, ownerIsMe)
			wantState(t, st, Invalid, ReasonInvalid)
			if !strings.Contains(st.Reason.Detail, "over") {
				t.Fatalf("%s: reason %q", rel, st.Reason.Detail)
			}
		}
	})

	register("WritableFileRefused", func(t *testing.T) {
		for _, rel := range []string{recordRel, sigRel, pinRel, "etc/ataniq", "etc", "."} {
			for _, bits := range []os.FileMode{0o020, 0o002} {
				base := installTree(t)
				p := filepath.Join(base, rel)
				info, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(p, info.Mode().Perm()|bits); err != nil {
					t.Fatal(err)
				}
				wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
			}
		}
		// A second hard link.
		for _, rel := range []string{recordRel, sigRel, pinRel} {
			base := installTree(t)
			if err := os.Link(filepath.Join(base, rel), filepath.Join(base, "second-name")); err != nil {
				t.Fatal(err)
			}
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		// A FIFO and a directory at the names do not block and are invalid.
		for _, rel := range []string{recordRel, sigRel, pinRel} {
			base := installTree(t)
			p := filepath.Join(base, rel)
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(p, 0o644); err != nil {
				t.Fatal(err)
			}
			done := make(chan State, 1)
			go func() { done <- load(base, ownerIsMe) }()
			select {
			case st := <-done:
				wantState(t, st, Invalid, ReasonInvalid)
			case <-time.After(10 * time.Second):
				t.Fatalf("%s: the reader blocked on a FIFO", rel)
			}
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		// A file where a directory belongs.
		base := installTree(t)
		if err := os.RemoveAll(filepath.Join(base, "etc")); err != nil {
			t.Fatal(err)
		}
		put(t, base, "etc", []byte("x"))
		wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		// The trust rule is the caller's: the rule that refuses everything
		// refuses a good tree too.
		wantState(t, load(installTree(t), func(unix.Stat_t) error { return errUntrusted }), Invalid, ReasonInvalid)
	})

	register("SymlinkRefused", func(t *testing.T) {
		for _, rel := range []string{recordRel, sigRel, pinRel} {
			base := installTree(t)
			target := filepath.Join(base, "good-copy")
			if err := os.Rename(filepath.Join(base, rel), target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(base, rel)); err != nil {
				t.Fatal(err)
			}
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		for _, dir := range []string{"etc/ataniq", "etc"} {
			base := installTree(t)
			real := filepath.Join(base, "real-dir")
			if err := os.Rename(filepath.Join(base, dir), real); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(real, filepath.Join(base, dir)); err != nil {
				t.Fatal(err)
			}
			wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
		}
		// A dangling link at the record name is not an absent record.
		base := installTree(t)
		if err := os.Remove(filepath.Join(base, recordRel)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(base, "nowhere"), filepath.Join(base, recordRel)); err != nil {
			t.Fatal(err)
		}
		wantState(t, load(base, ownerIsMe), Invalid, ReasonInvalid)
	})

	register("RootOwnerRequired", func(t *testing.T) {
		stat := func(uid, gid uint32, mode uint32) unix.Stat_t {
			return unix.Stat_t{Uid: uid, Gid: gid, Mode: mode}
		}
		for _, c := range []struct {
			name string
			st   unix.Stat_t
			ok   bool
		}{
			{"file 0644", stat(0, 0, unix.S_IFREG|0o644), true},
			{"file 0600", stat(0, 0, unix.S_IFREG|0o600), true},
			{"dir 0755", stat(0, 0, unix.S_IFDIR|0o755), true},
			{"uid 1000", stat(1000, 0, unix.S_IFREG|0o644), false},
			{"gid 1000", stat(0, 1000, unix.S_IFREG|0o644), false},
			{"dir uid 1000", stat(1000, 0, unix.S_IFDIR|0o755), false},
			{"dir gid 1000", stat(0, 1000, unix.S_IFDIR|0o755), false},
			{"file 0664", stat(0, 0, unix.S_IFREG|0o664), false},
			{"file 0646", stat(0, 0, unix.S_IFREG|0o646), false},
			{"dir 0775", stat(0, 0, unix.S_IFDIR|0o775), false},
			{"dir 0757", stat(0, 0, unix.S_IFDIR|0o757), false},
			{"dir 0777", stat(0, 0, unix.S_IFDIR|0o777), false},
		} {
			if err := rootOnly(c.st); (err == nil) != c.ok {
				t.Errorf("%s: %v", c.name, err)
			}
		}
		// This host's tree of the test user is not root's: on an unprivileged
		// run the real rule refuses the temporary tree.
		if os.Geteuid() != 0 {
			wantState(t, load(installTree(t), rootOnly), Invalid, ReasonInvalid)
		}
	})

	register("PathsFixed", func(t *testing.T) {
		l := hostlayout.Current()
		if RecordPath != l.RecordPath || SignaturePath != l.RecordSigPath || SignersPath != l.RecordSignersPath {
			t.Fatalf("the paths %q %q %q are not the layout's %q %q %q", RecordPath, SignaturePath, SignersPath, l.RecordPath, l.RecordSigPath, l.RecordSignersPath)
		}
		if hostlayout.Mode == "release" {
			for got, want := range map[string]string{
				RecordPath:    "/etc/ataniq/managed-activation.json",
				SignaturePath: "/etc/ataniq/managed-activation.json.sig",
				SignersPath:   "/etc/ataniq/activation-signers",
			} {
				if got != want {
					t.Fatalf("path %q, want %q", got, want)
				}
			}
			for rel, got := range map[string]string{recordRel: RecordPath, sigRel: SignaturePath, pinRel: SignersPath} {
				if "/"+rel != got {
					t.Fatalf("the test tree names %s differently from the code", rel)
				}
			}
		}
		if reflect.TypeOf(Load) != reflect.TypeOf(func() State { return State{} }) {
			t.Fatalf("Load has type %T", Load)
		}
		hostPrefixes := []string{"/etc/ataniq", "/usr/lib/ataniq", "/var/lib/ataniq", "/run/ataniq"}
		pathVars := map[string]bool{"RecordPath": true, "SignaturePath": true, "SignersPath": true}
		for _, name := range nonTestFiles(t) {
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			// No file holds a host path literal: the layout is the one place.
			ast.Inspect(f, func(n ast.Node) bool {
				if l, ok := n.(*ast.BasicLit); ok && l.Kind == token.STRING {
					if s, err := strconv.Unquote(l.Value); err == nil {
						for _, p := range hostPrefixes {
							if strings.HasPrefix(s, p) {
								t.Errorf("%s: the literal %s starts with a host path", name, l.Value)
							}
						}
					}
				}
				return true
			})
			// The only exported variables are the sentinels and the three paths.
			for _, d := range f.Decls {
				if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.VAR {
					for _, spec := range g.Specs {
						for _, n := range spec.(*ast.ValueSpec).Names {
							if n.IsExported() && !strings.HasPrefix(n.Name, "Err") && !pathVars[n.Name] {
								t.Errorf("%s: exported variable %s", name, n.Name)
							}
						}
					}
				}
			}
			// The reader takes its paths from the layout, never from the variables.
			if name == "load_linux.go" {
				ast.Inspect(f, func(n ast.Node) bool {
					switch n := n.(type) {
					case *ast.SelectorExpr:
						ast.Inspect(n.X, func(m ast.Node) bool {
							if id, ok := m.(*ast.Ident); ok && pathVars[id.Name] {
								t.Errorf("%s: the reader names %s", name, id.Name)
							}
							return true
						})
						return false
					case *ast.Ident:
						if pathVars[n.Name] {
							t.Errorf("%s: the reader names %s", name, n.Name)
						}
					}
					return true
				})
			}
		}
		// Assigning a variable cannot redirect the reader.
		saved := [3]string{RecordPath, SignaturePath, SignersPath}
		t.Cleanup(func() { RecordPath, SignaturePath, SignersPath = saved[0], saved[1], saved[2] })
		RecordPath, SignaturePath, SignersPath = "/elsewhere/record", "/elsewhere/record.sig", "/elsewhere/signers"
		if hostlayout.Mode == "release" {
			wantState(t, load(installTree(t), ownerIsMe), Valid, "")
		}
	})
}
