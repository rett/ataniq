package launcher

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/homegate/frame"
)

// storeOf opens the record of the tree.
func (tr *tree) storeOf(clock Clock) *consumedStore {
	tr.t.Helper()
	c, err := openConsumed(tr.config(clock))
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.t.Cleanup(c.Close)
	return c
}

func (tr *tree) recordPath() string {
	return tr.abs(filepath.Join(tr.lay.LauncherState, consumedFileName))
}
func (tr *tree) anchorPath() string {
	return tr.abs(filepath.Join(tr.lay.LauncherRun, consumedHeadName))
}

func (tr *tree) readAnchorFile() anchorFile {
	tr.t.Helper()
	var a anchorFile
	b := readFile(tr.t, tr.anchorPath())
	if err := frame.Unmarshal([]byte(strings.TrimSuffix(b, "\n")), &a, 1024); err != nil {
		tr.t.Fatalf("anchor %q: %v", b, err)
	}
	return a
}

// recordLines returns the lines of the record file, header first.
func (tr *tree) recordLines() []string {
	tr.t.Helper()
	return strings.Split(strings.TrimSuffix(readFile(tr.t, tr.recordPath()), "\n"), "\n")
}

// leadLaunch consumes, sends and observes the lead launch of the fixture
// project with the epoch.
func leadLaunch(t testing.TB, c *consumedStore, epoch uint64, intent string, boot string) *consumedRec {
	t.Helper()
	r := consumedFor(t, "p/lead", epoch, intent, nil, boot)
	for _, step := range []func() error{
		func() error { return c.appendRec(r, true) },
		func() error { return c.appendRec(&sendRec{Name: r.Names[0]}, true) },
		func() error { return c.appendRec(&resultRec{Name: r.Names[0], Outcome: outcomeOK}, true) },
		func() error {
			return c.appendRec(&observedRec{Name: r.Names[0], InvocationID: invA, CgroupPath: "/ataniq.slice/x", CgroupID: "1:2:0"}, true)
		},
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func init() {
	addCase("consumed", "OneWriter", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		c := tr.storeOf(clock)
		if _, err := openConsumed(tr.config(clock)); !errors.Is(err, ErrBusy) {
			t.Fatalf("a second writer: %v", err)
		}
		c.Close()
		c2, err := openConsumed(tr.config(clock))
		if err != nil {
			t.Fatalf("after the first closed: %v", err)
		}
		c2.Close()
	})

	addCase("consumed", "OneAheadRepaired", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		c := tr.storeOf(clock)
		r := consumedFor(t, "p/lead", 1, intentOf('a'), nil, bootA)
		if err := c.appendRec(r, true); err != nil {
			t.Fatal(err)
		}
		// The send is durable and the anchor was not written: one record ahead.
		if err := c.appendRec(&sendRec{Name: r.Names[0]}, false); err != nil {
			t.Fatal(err)
		}
		if a := tr.readAnchorFile(); a.Seq != 1 {
			t.Fatalf("anchor seq %d", a.Seq)
		}
		c.Close()

		c2 := tr.storeOf(clock)
		if c2.degraded {
			t.Fatalf("degraded: %s", c2.why)
		}
		a := tr.readAnchorFile()
		if a.Seq != c2.st.headSeq || a.Hash != c2.st.headHash || a.BootID != bootA {
			t.Errorf("anchor %+v, head %d %s", a, c2.st.headSeq, c2.st.headHash)
		}
		// The workload name was consumed and never sent: closed at the start.
		if n := c2.st.names[r.Names[1]]; n == nil || n.closed != stageNeverSent {
			t.Errorf("workload name: %+v", n)
		}
		if n := c2.st.names[r.Names[0]]; n == nil || !n.sent || n.closed != "" {
			t.Errorf("holder name: %+v", n)
		}

		// Two records ahead is not the one repair.
		if err := c2.appendRec(&resultRec{Name: r.Names[0], Outcome: outcomeLost}, false); err != nil {
			t.Fatal(err)
		}
		if err := c2.appendRec(&fencedRec{Name: r.Names[0]}, false); err != nil {
			t.Fatal(err)
		}
		c2.Close()
		c3 := tr.storeOf(clock)
		if !c3.degraded {
			t.Fatal("two records ahead of the anchor were accepted")
		}
	})

	addCase("consumed", "NewBootClosesOldNames", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		c := tr.storeOf(clock)
		// Launch 1: observed, then gone (closed). Launch 2: sent, result lost
		// (open). Launch 3: sent and observed (open). A coordinator whose
		// workload was fenced (closed) and whose holder is open.
		r1 := leadLaunch(t, c, 1, intentOf('a'), bootA)
		if err := c.appendRec(&goneRec{Name: r1.Names[0], InvocationID: invA}, true); err != nil {
			t.Fatal(err)
		}
		if err := c.appendRec(&fencedRec{Name: r1.Names[1]}, true); err != nil {
			t.Fatal(err)
		}
		r2 := consumedFor(t, "p/lead", 2, intentOf('b'), nil, bootA)
		for _, r := range []record{r2, &sendRec{Name: r2.Names[0]}, &resultRec{Name: r2.Names[0], Outcome: outcomeLost}} {
			if err := c.appendRec(r, true); err != nil {
				t.Fatal(err)
			}
		}
		r3 := leadLaunch(t, c, 3, intentOf('c'), bootA)
		before := len(tr.recordLines())
		c.Close()

		// A reboot: /run is gone, the anchor with it.
		if err := os.Remove(tr.anchorPath()); err != nil {
			t.Fatal(err)
		}
		clock.set(bootB, 5_000_000_000)
		c2 := tr.storeOf(clock)
		if c2.degraded {
			t.Fatalf("a new boot is degraded: %s", c2.why)
		}
		want := map[string]string{
			r1.Names[0]: stageGone, r1.Names[1]: stageFenced,
			r2.Names[0]: stageBootEnded, r2.Names[1]: stageBootEnded,
			r3.Names[0]: stageBootEnded, r3.Names[1]: stageBootEnded,
		}
		for name, stage := range want {
			if n := c2.st.names[name]; n == nil || n.closed != stage {
				t.Errorf("%s: %+v, want %s", name, n, stage)
			}
		}
		if got := len(tr.recordLines()) - before; got != 4 {
			t.Errorf("%d records were appended, want 4 boot-ended", got)
		}
		if a := tr.readAnchorFile(); a.BootID != bootB || a.Seq != c2.st.headSeq {
			t.Errorf("anchor %+v", a)
		}
		if len(c2.st.openNames()) != 0 {
			t.Error("a name is open after the boot ended")
		}
	})

	addCase("consumed", "AnchorMissingSameBootStops", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		c := tr.storeOf(clock)
		leadLaunch(t, c, 1, intentOf('a'), bootA)
		c.Close()
		if err := os.Remove(tr.anchorPath()); err != nil {
			t.Fatal(err)
		}
		size := len(readFile(t, tr.recordPath()))
		c2 := tr.storeOf(clock)
		if !c2.degraded || !strings.Contains(c2.why, "anchor") {
			t.Fatalf("degraded %v: %q", c2.degraded, c2.why)
		}
		if err := c2.appendRec(&fencedRec{Name: "x"}, true); err == nil {
			t.Error("a degraded store appended")
		}
		if got := len(readFile(t, tr.recordPath())); got != size {
			t.Errorf("a degraded start wrote %d bytes", got-size)
		}
		if _, err := os.Stat(tr.anchorPath()); err == nil {
			t.Error("a degraded start wrote the anchor")
		}
	})

	addCase("consumed", "ChainBrokenStops", func(t *testing.T) {
		build := func(t *testing.T) *tree {
			tr := newTree(t)
			c := tr.storeOf(newClock())
			leadLaunch(t, c, 1, intentOf('a'), bootA)
			c.Close()
			return tr
		}
		rewrite := func(tr *tree, f func(lines []string) []string) {
			ls := f(tr.recordLines())
			if err := os.WriteFile(tr.recordPath(), []byte(strings.Join(ls, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		cases := map[string]func(ls []string) []string{
			"wrong prev_hash": func(ls []string) []string {
				var m map[string]any
				json.Unmarshal([]byte(ls[2]), &m)
				m["prev_hash"] = strings.Repeat("0", 64)
				b, _ := frame.Marshal(m, 4096)
				ls[2] = string(b)
				return ls
			},
			"gap in seq": func(ls []string) []string { return append(ls[:2:2], ls[3:]...) },
			"not canonical": func(ls []string) []string {
				ls[2] = strings.Replace(ls[2], `{"`, `{ "`, 1)
				return ls
			},
			"unknown kind": func(ls []string) []string {
				ls[2] = strings.Replace(ls[2], `"kind":"send"`, `"kind":"sent"`, 1)
				return ls
			},
			"a second consumed of the same name": func(ls []string) []string { return append(ls, ls[1]) },
			"header with another format": func(ls []string) []string {
				ls[0] = strings.Replace(ls[0], headerFormat, "x", 1)
				return ls
			},
		}
		for name, f := range cases {
			t.Run(name, func(t *testing.T) {
				tr := build(t)
				rewrite(tr, f)
				size := len(readFile(t, tr.recordPath()))
				c := tr.storeOf(newClock())
				if !c.degraded {
					t.Fatal("a broken chain was accepted")
				}
				if got := len(readFile(t, tr.recordPath())); got != size {
					t.Errorf("%d bytes were written to a record that is not trusted", got-size)
				}
			})
		}
	})

	addCase("consumed", "TornTailTruncated", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		c := tr.storeOf(clock)
		r := leadLaunch(t, c, 1, intentOf('a'), bootA)
		c.Close()
		whole := readFile(t, tr.recordPath())
		fragment := `{"kind":"send","name":"` + r.Names[1] + `","pr`
		f, err := os.OpenFile(tr.recordPath(), os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(fragment)
		f.Close()

		c2 := tr.storeOf(clock)
		if c2.degraded {
			t.Fatalf("degraded: %s", c2.why)
		}
		torn := filepath.Join(filepath.Dir(tr.recordPath()), tornFileName)
		if got := readFile(t, torn); got != fragment {
			t.Errorf("torn file %q", got)
		}
		st, err := os.Stat(torn)
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("torn file mode: %v %v", st, err)
		}
		// The file ends at the last LF, then the restart's own appends follow:
		// the workload name was never sent.
		got := readFile(t, tr.recordPath())
		if !strings.HasPrefix(got, whole) || strings.Contains(got, "pr{") || !strings.HasSuffix(got, "\n") {
			t.Errorf("the record after the cut: %q", got)
		}
		if n := c2.st.names[r.Names[1]]; n == nil || n.closed != stageNeverSent {
			t.Errorf("workload name: %+v", n)
		}
		// An older torn file is replaced.
		c2.Close()
		f, _ = os.OpenFile(tr.recordPath(), os.O_WRONLY|os.O_APPEND, 0)
		f.WriteString("{")
		f.Close()
		tr.storeOf(clock)
		if got := readFile(t, torn); got != "{" {
			t.Errorf("replaced torn file %q", got)
		}
	})

	addCase("consumed", "GoFilesOnDisk", func(t *testing.T) {
		tr := newTree(t)
		clock := newClock()
		tr.storeOf(clock) // makes the run folder and the go folder
		cfg := tr.config(clock)
		g := newDiskGoFiles(cfg)
		name, _, _ := launchNames(t, "p/lead", 1, intentOf('a'), nil)

		if p, err := g.Present(name); err != nil || p {
			t.Fatalf("present before: %v %v", p, err)
		}
		if err := g.Place(name); err != nil {
			t.Fatal(err)
		}
		want := tr.abs(filepath.Join(tr.lay.LauncherRun, goFolderName, name))
		if g.Path(name) != want {
			t.Errorf("path %q, want %q", g.Path(name), want)
		}
		var st unix.Stat_t
		if err := unix.Lstat(want, &st); err != nil {
			t.Fatal(err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0o7777 != 0o644 || int(st.Uid) != rootUID {
			t.Errorf("go-file mode %o uid %d", st.Mode, st.Uid)
		}
		if p, _ := g.Present(name); !p {
			t.Error("not present after place")
		}
		if err := g.Place(name); !errors.Is(err, ErrGoFilePresent) {
			t.Errorf("second place: %v", err)
		}
		if err := g.Remove(name); err != nil {
			t.Fatal(err)
		}
		if err := g.Remove(name); err != nil {
			t.Errorf("a second remove: %v", err)
		}
		if p, _ := g.Present(name); p {
			t.Error("present after remove")
		}
		if err := g.Place("ataniq-lead-p.service"); err == nil {
			t.Error("a legacy name was placed")
		}
		if err := g.Place("../" + name); err == nil {
			t.Error("a path was placed")
		}
		// A link where the file is wanted is a present file, and is not followed.
		os.Symlink("/nonexistent", want)
		if p, _ := g.Present(name); !p {
			t.Error("a dangling link is not present")
		}
		if err := g.Place(name); !errors.Is(err, ErrGoFilePresent) {
			t.Errorf("place over a link: %v", err)
		}
		g.Remove(name)

		// A link in place of the go folder refuses everything.
		dir := tr.abs(filepath.Join(tr.lay.LauncherRun, goFolderName))
		if err := os.Rename(dir, dir+".moved"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dir+".moved", dir); err != nil {
			t.Fatal(err)
		}
		if err := g.Place(name); err == nil {
			t.Error("place through a linked folder")
		}
		if _, err := g.Present(name); err == nil {
			t.Error("present through a linked folder")
		}
		if err := g.Remove(name); err == nil {
			t.Error("remove through a linked folder")
		}
	})
}
