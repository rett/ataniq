package controljournal

import (
	"bytes"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// lines splits a file into its lines, newline kept.
func lines(b []byte) [][]byte {
	var out [][]byte
	for _, l := range bytes.SplitAfter(b, []byte("\n")) {
		if len(l) > 0 {
			out = append(out, l)
		}
	}
	return out
}

func join(ls ...[]byte) []byte { return bytes.Join(ls, nil) }

func init() {
	n4("TornTail", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		for i := uint64(1); i <= 2; i++ {
			if err := j.Event(event(KindClosed, i)); err != nil {
				t.Fatal(err)
			}
		}
		_ = j.Close()
		full := fileBytes(t, dir)
		ls := lines(full)
		keep := int64(len(full) - len(ls[len(ls)-1]))
		tail := len(ls[len(ls)-1])
		// Every strict prefix of the last line, newline included, is a torn
		// append: the records before it replay, the fragment is cut and the
		// cut is reported.
		for cut := 0; cut < tail; cut++ {
			writeFile(t, dir, full[:keep+int64(cut)])
			r, err := Open(dir, o)
			if err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
			if got := r.Info().RecoveredBytes; got != int64(cut) {
				t.Fatalf("cut %d: recovered %d", cut, got)
			}
			after := fileBytes(t, dir)
			if !bytes.HasPrefix(after, full[:keep]) {
				t.Fatalf("cut %d: the records before the fragment changed", cut)
			}
			// The open's own run record is the next line, and the next
			// append lands after it.
			if err := r.Event(event(KindClosed, 9)); err != nil {
				t.Fatalf("cut %d: %v", cut, err)
			}
			_ = r.Close()
			rs := records(t, dir)
			n := len(ls) // header, run, two events; the second is the cut one
			if len(rs) != n-1+2 || rs[n-1].Kind != KindRun || rs[n-1].N != uint64(n) || rs[n].Kind != KindClosed || rs[n].N != uint64(n+1) {
				t.Fatalf("cut %d: %d records, tail %+v", cut, len(rs), rs[n-1:])
			}
			// A second open finds nothing torn.
			r2 := mustOpen(t, dir, o)
			if r2.Info().RecoveredBytes != 0 {
				t.Fatalf("cut %d: second open recovered %d", cut, r2.Info().RecoveredBytes)
			}
			_ = r2.Close()
		}
		// The whole file keeps both events.
		writeFile(t, dir, full)
		r := mustOpen(t, dir, o)
		if r.Info().RecoveredBytes != 0 || len(records(t, dir)) != len(ls)+1 {
			t.Fatalf("whole file: %+v", r.Info())
		}
		_ = r.Close()

		// A torn header is corrupt, at every offset, and so is an empty file.
		header := lines(full)[0]
		for cut := 0; cut < len(header); cut++ {
			writeFile(t, dir, header[:cut])
			if _, err := Open(dir, o); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("header cut at %d: %v", cut, err)
			}
			if got := fileBytes(t, dir); len(got) != cut {
				t.Fatalf("header cut at %d: the file was changed", cut)
			}
		}
	})

	n4("CorruptLineRefused", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j := mustCreate(t, dir, o)
		if err := j.Event(event(KindClosed, 1)); err != nil {
			t.Fatal(err)
		}
		mustAdmit(t, j, "cmd-1", 2)
		mustSettle(t, j, "cmd-1", ResultDone, "", "")
		mustAdmit(t, j, "cmd-2", 3)
		_ = j.Close()
		ls := lines(fileBytes(t, dir))
		hd, run, ev, ad1, out1, ad2 := ls[0], ls[1], ls[2], ls[3], ls[4], ls[5]
		good := join(ls...)
		edit := func(line []byte, old, new string) []byte {
			t.Helper()
			if strings.Count(string(line), old) != 1 {
				t.Fatalf("%q in %q", old, line)
			}
			return []byte(strings.Replace(string(line), old, new, 1))
		}
		renum := func(line []byte, n int) []byte {
			t.Helper()
			r, err := Decode(line)
			if err != nil {
				t.Fatal(err)
			}
			r.N = uint64(n)
			b, err := Encode(r)
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		outcome := func(n int, id string, res Result) []byte {
			t.Helper()
			b, err := Encode(Record{N: uint64(n), Kind: KindOutcome, At: testAt, Issuer: testIssuer, ClientID: testClient, CommandID: id, Result: res})
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		run2 := func(n int) []byte {
			t.Helper()
			b, err := Encode(Record{N: uint64(n), Kind: KindRun, At: testAt, RunID: hex32a})
			if err != nil {
				t.Fatal(err)
			}
			return b
		}
		smallLine, smallSize := o, o
		smallLine.MaxLine = 200
		smallSize.MaxSize = int64(len(good)) - 1
		cases := []struct {
			name string
			file []byte
			o    Options
		}{
			{"unknown key", join(hd, run, edit(ev, `"desk_seq"`, `"extra":1,"desk_seq"`), ad1), o},
			{"unknown kind", join(hd, run, edit(ev, `"closed"`, `"mystery"`), ad1), o},
			{"field not allowed for the kind", join(hd, edit(run, `"run_id"`, `"desk_seq":1,"run_id"`), ev), o},
			{"missing required field", join(hd, run, edit(ev, `"desk_seq":1,`, "")), o},
			{"re-encoding not identical", join(hd, run, edit(ev, `"n":3,`, `"n": 3,`)), o},
			{"duplicate key", join(hd, run, edit(ev, `"desk_seq":1,`, `"desk_seq":1,"desk_seq":1,`)), o},
			{"gap in n", join(hd, run, ad1), o},
			{"repeat of n", join(hd, run, ev, ev), o},
			{"a record before the first run", join(hd, ev, run), o},
			{"an empty line", join(hd, run, []byte("\n"), ev), o},
			{"an empty line at the end", join(hd, run, ev, []byte("\n")), o},
			{"text that is no record", join(hd, run, ev, []byte("not a record\n")), o},
			{"a missing header", join(run, ev), o},
			{"a second header", join(hd, hd, run), o},
			{"no header, only a run", join(run), o},
			{"a header that is not the first line", join(run, hd), o},
			{"an outcome for an unknown command", join(hd, run, ev, ad1, out1, ad2, outcome(7, "nobody", ResultDone)), o},
			{"an outcome before its admission", join(hd, run, outcome(3, "cmd-1", ResultDone), renum(ad1, 4)), o},
			{"an illegal transition: a second terminal outcome", join(hd, run, ev, ad1, out1, outcome(6, "cmd-1", ResultNotDone)), o},
			{"an illegal transition: uncertain after uncertain", join(hd, run, ad1, outcome(4, "cmd-1", ResultUncertain), outcome(5, "cmd-1", ResultUncertain)), o},
			{"an illegal transition: uncertain after a restart made it so", join(hd, run, renum(ad1, 3), run2(4), outcome(5, "cmd-1", ResultUncertain)), o},
			{"a duplicate command_id", join(hd, run, ev, ad1, renum(ad1, 5)), o},
			{"a duplicate command_id in a later run", join(hd, run, renum(ad1, 3), run2(4), renum(ad1, 5)), o},
			{"a complete over-long line", good, smallLine},
			{"a file above MaxSize", good, smallSize},
		}
		for _, c := range cases {
			writeFile(t, dir, c.file)
			j, err := Open(dir, c.o)
			if !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s: %v", c.name, err)
			}
			if j != nil {
				_ = j.Close()
			}
			if got := fileBytes(t, dir); !bytes.Equal(got, c.file) {
				t.Errorf("%s: the file was changed", c.name)
			}
		}
		// The file the cases were made from is good, and so are the allowed
		// neighbours of the transition cases: uncertain, then done, across a
		// restart.
		writeFile(t, dir, good)
		_ = mustOpen(t, dir, o).Close()
		writeFile(t, dir, join(hd, run, renum(ad1, 3), run2(4), outcome(5, "cmd-1", ResultDone)))
		j = mustOpen(t, dir, o)
		if c, _ := j.Lookup(testPrincipal, "cmd-1"); c.State != StateDone {
			t.Fatalf("%+v", c)
		}
	})

	n4("CreateExistingRefused", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		_ = mustCreate(t, dir, o).Close()
		before := fileBytes(t, dir)
		if _, err := Create(dir, o); !errors.Is(err, ErrExists) || !errors.Is(err, os.ErrExist) {
			t.Fatalf("second Create: %v", err)
		}
		if !bytes.Equal(fileBytes(t, dir), before) {
			t.Fatal("the existing journal was changed")
		}
		// A symlink at the name is an existing file, and is not followed.
		dir = newDir(t)
		target := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Symlink(target, filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := Create(dir, o); !errors.Is(err, ErrExists) {
			t.Fatalf("Create over a symlink: %v", err)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatal("the symlink was followed")
		}
	})

	n4("OpenMissingRefused", func(t *testing.T) {
		dir := newDir(t)
		if _, err := Open(dir, testOpts()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Open without a file: %v", err)
		}
		if ents, _ := os.ReadDir(dir); len(ents) != 0 {
			t.Fatalf("Open created %v", ents)
		}
		// Storage that vanished is not replaced by an empty journal.
		o := testOpts()
		_ = mustCreate(t, dir, o).Close()
		if err := os.Remove(filepath.Join(dir, FileName)); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir, o); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Open after the file vanished: %v", err)
		}
		if ents, _ := os.ReadDir(dir); len(ents) != 0 {
			t.Fatalf("Open created %v", ents)
		}
	})

	n4("UnsafeFileRefused", func(t *testing.T) {
		o := testOpts()
		fresh := func() (string, string) {
			dir := newDir(t)
			_ = mustCreate(t, dir, o).Close()
			return dir, filepath.Join(dir, FileName)
		}
		refused := func(name, dir string, want error) {
			t.Helper()
			if _, err := Open(dir, o); !errors.Is(err, want) {
				t.Errorf("%s: Open: %v, want %v", name, err, want)
			}
		}
		dir, path := fresh()
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		refused("mode 0644", dir, ErrUnsafe)
		if err := os.Chmod(path, 0640); err != nil {
			t.Fatal(err)
		}
		refused("mode 0640", dir, ErrUnsafe)
		if err := os.Chmod(path, 0400); err != nil {
			t.Fatal(err)
		}
		refused("mode 0400", dir, ErrUnsafe)

		dir, path = fresh()
		real := filepath.Join(t.TempDir(), "real")
		if err := os.Rename(path, real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, path); err != nil {
			t.Fatal(err)
		}
		refused("a symlink at the file name", dir, ErrUnsafe)

		dir, path = fresh()
		if err := os.Link(path, filepath.Join(dir, "other")); err != nil {
			t.Fatal(err)
		}
		refused("a second hard link", dir, ErrUnsafe)

		dir, path = fresh()
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if j, err := Open(dir, o); err == nil {
			t.Error("a directory at the file name was opened")
			_ = j.Close()
		}

		for _, mode := range []os.FileMode{0750, 0770, 0707, 0755, 0701} {
			dir, _ = fresh()
			if err := os.Chmod(dir, mode); err != nil {
				t.Fatal(err)
			}
			refused("directory "+mode.String(), dir, ErrUnsafe)
			if _, err := Create(filepath.Join(dir), o); !errors.Is(err, ErrUnsafe) {
				t.Errorf("directory %v: Create: %v", mode, err)
			}
			_ = os.Chmod(dir, 0700)
		}
		dir, _ = fresh()
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(dir, link); err != nil {
			t.Fatal(err)
		}
		refused("a symlinked directory", link, ErrUnsafe)

		// A relative or unclean path, or one with a NUL.
		dir, _ = fresh()
		for _, p := range []string{"state", ".", "", dir + "/", dir + "/.", dir + "/x/..", dir + "//x", dir + "\x00"} {
			if _, err := Open(p, o); !errors.Is(err, ErrInvalid) {
				t.Errorf("Open(%q): %v", p, err)
			}
			if _, err := Create(p, o); !errors.Is(err, ErrInvalid) {
				t.Errorf("Create(%q): %v", p, err)
			}
		}
		if _, err := Open(filepath.Join(dir, "missing"), o); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a missing directory: %v", err)
		}
	})

	n4("SecondOpenOwned", func(t *testing.T) {
		dir := newDir(t)
		o := testOpts()
		j1 := mustCreate(t, dir, o)
		before := fileBytes(t, dir)
		if _, err := Open(dir, o); !errors.Is(err, ErrOwned) {
			t.Fatalf("second Open: %v", err)
		}
		if _, err := Create(dir, o); !errors.Is(err, ErrOwned) || !errors.Is(err, ErrExists) {
			t.Fatalf("second Create: %v", err)
		}
		if !bytes.Equal(fileBytes(t, dir), before) {
			t.Fatal("a refused open wrote")
		}
		// The directory is not locked: another file there is free to use, so
		// the daemon's other stores in the state root are not blocked.
		other, err := os.OpenFile(filepath.Join(dir, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if err := syscall.Flock(int(other.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("another file of the directory: %v", err)
		}
		d, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if err := syscall.Flock(int(d.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("the directory is locked: %v", err)
		}
		_ = syscall.Flock(int(d.Fd()), syscall.LOCK_UN)
		if err := j1.Close(); err != nil {
			t.Fatal(err)
		}
		if err := j1.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
		if err := j1.Event(event(KindClosed, 1)); !errors.Is(err, ErrClosed) {
			t.Fatalf("Event after Close: %v", err)
		}
		_ = mustOpen(t, dir, o)
	})

	n4("CreateCrashCutsLeaveNothingAdopted", func(t *testing.T) {
		// A crash at any cut of Create leaves no file or the whole header,
		// never a torn one, and the next Create or Open copes.
		for _, op := range []string{"create.created", "create.written", "create.file-synced", "create.linked", "create.dir-synced"} {
			dir := newDir(t)
			o := testOpts()
			if _, err := open(dir, o, true, crashAt(op)); err == nil {
				t.Fatalf("%s: Create survived its fault", op)
			}
			b, err := os.ReadFile(filepath.Join(dir, FileName))
			switch {
			case os.IsNotExist(err):
				// Nothing was adopted: a Create works, over the temporary file.
				_ = mustCreate(t, dir, o).Close()
			case err != nil:
				t.Fatal(err)
			default:
				rec, err := Decode(b)
				if err != nil || rec.Kind != KindHeader || rec.N != 1 {
					t.Fatalf("%s: the file is not a whole header: %q %v", op, b, err)
				}
				// The next Open takes it, and drops a temporary name that a
				// crash after the link left beside it.
				_ = mustOpen(t, dir, o).Close()
				if _, err := os.Lstat(filepath.Join(dir, tempName)); !os.IsNotExist(err) {
					t.Fatalf("%s: the temporary name is left: %v", op, err)
				}
			}
		}
	})

	n4("JournalIsLeaf", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checked++
			src, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			for _, imp := range src.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatalf("%s: %v", f, err)
				}
				if strings.HasPrefix(path, "ataniq/") {
					t.Errorf("%s imports %s", f, path)
				}
				// Beyond the standard library, only x/sys/unix.
				if first, _, _ := strings.Cut(path, "/"); strings.Contains(first, ".") && path != "golang.org/x/sys/unix" {
					t.Errorf("%s imports %s", f, path)
				}
			}
		}
		if checked < 4 {
			t.Fatalf("only %d files checked", checked)
		}
	})
}
