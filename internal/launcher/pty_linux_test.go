package launcher

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// contraryPTY makes the rig's Config.PTY return the two ends of a pipe in the
// modes the launcher must not hand over: a blocking master and a non-blocking
// slave. Both are wrapped by os.NewFile, so no Fd call of the test or of the
// launcher changes their mode by itself.
func contraryPTY() rigOption {
	return func(rg *rig) {
		rg.cfg.PTY = func() (*os.File, *os.File, error) {
			var p [2]int
			if err := unix.Pipe2(p[:], unix.O_CLOEXEC); err != nil {
				return nil, nil, err
			}
			if err := unix.SetNonblock(p[1], true); err != nil {
				unix.Close(p[0])
				unix.Close(p[1])
				return nil, nil, err
			}
			master, slave := os.NewFile(uintptr(p[0]), "test-master"), os.NewFile(uintptr(p[1]), "test-slave")
			rg.mu.Lock()
			rg.ptys = append(rg.ptys, [2]*os.File{master, slave})
			rg.mu.Unlock()
			return master, slave, nil
		}
	}
}

// nonblockOf calls f.Fd, as os/exec does for every file it hands down, and
// reports whether the descriptor's open file description is non-blocking.
func nonblockOf(t testing.TB, f *os.File) bool {
	t.Helper()
	fl, err := unix.FcntlInt(f.Fd(), unix.F_GETFL, 0)
	if err != nil {
		t.Fatalf("F_GETFL of %s: %v", f.Name(), err)
	}
	return fl&unix.O_NONBLOCK != 0
}

func isClosed(f *os.File) bool {
	_, err := f.Stat()
	return errors.Is(err, os.ErrClosed)
}

func init() {
	addCase("policy", "PtyMasterHandedNonBlocking", func(t *testing.T) {
		rg := newRig(t, contraryPTY())
		var input *os.File
		var master unix.Stat_t
		var seen bool
		rg.units.onStart = func(spec leadunit.Spec) {
			if seen {
				return
			}
			seen = true
			if spec.Stdio == nil || spec.Stdio.Input == nil {
				t.Error("the holder's spec has no standard input")
				return
			}
			input = spec.Stdio.Input
			if err := unix.Fstat(int(rg.ptys[0][0].Fd()), &master); err != nil {
				t.Error(err)
			}
			var in unix.Stat_t
			if err := unix.Fstat(int(input.Fd()), &in); err != nil || (in.Dev == master.Dev && in.Ino == master.Ino) {
				t.Errorf("the holder's standard input is the master (%v)", err)
			}
		}
		l := rg.startLead(1, 'a')
		if len(rg.ptys) != 1 {
			t.Fatalf("%d pseudo-terminals", len(rg.ptys))
		}
		orig, slave := rg.ptys[0][0], rg.ptys[0][1]
		if input == nil {
			t.Fatal("no start saw a standard input")
		}
		// The master reached the holder in the handoff, non-blocking after Fd.
		msgs := rg.holder(0).wait(t)
		if len(msgs) != 1 || msgs[0].fds != 1 {
			t.Fatalf("the holder received %d messages, want the handoff with the master", len(msgs))
		}
		if msgs[0].dev != master.Dev || msgs[0].ino != master.Ino {
			t.Error("the descriptor of the handoff is not the master")
		}
		if !msgs[0].nonblock {
			t.Error("the handed master is blocking after Fd")
		}
		if !isClosed(input) {
			t.Error("the holder's end is still open after the start")
		}
		if !isClosed(orig) {
			t.Error("the master is still open after the start")
		}
		// The launcher's duplicate is closed too: no copy of the master is left.
		noMaster(t, slave)
		if rg.srv.slaves[l.holder] != slave {
			t.Error("the slave the rig made is not held")
		}
	})

	addCase("policy", "PtySlaveHandedBlocking", func(t *testing.T) {
		rg := newRig(t, contraryPTY())
		l := rg.startLead(1, 'a')
		slave := rg.ptys[0][1]
		var slots *leadunit.Stdio
		var nonblock bool
		rg.units.onStart = func(spec leadunit.Spec) {
			if spec.Stdio == nil {
				t.Error("the workload's spec has no stdio")
				return
			}
			c := *spec.Stdio
			slots = &c
			if c.Input != nil {
				nonblock = nonblockOf(t, c.Input)
			}
		}
		ok, ref := rg.startWorkload(l.line)
		rg.mustOK(ok, ref)
		if slots == nil || slots.Input == nil {
			t.Fatal("the workload's start had no stdio")
		}
		if slots.Output != slots.Input || slots.Error != slots.Input {
			t.Error("the workload's three slots are not one file")
		}
		if slots.Input == slave {
			t.Error("the workload got the held slave, not a duplicate")
		}
		if nonblock {
			t.Error("the handed slave is non-blocking after Fd")
		}
		if !isClosed(slots.Input) || !isClosed(slave) {
			t.Error("the handed slave or the held one is still open after the start")
		}
		if len(rg.srv.slaves) != 0 {
			t.Error("a slave is still held")
		}
	})

	addCase("policy", "PtyHandoffFailureStartsNothing", func(t *testing.T) {
		// A master that is already closed cannot be duplicated.
		calls := 0
		rg := newRig(t, func(rg *rig) {
			open := rg.cfg.PTY
			rg.cfg.PTY = func() (*os.File, *os.File, error) {
				master, slave, err := open()
				calls++
				if err == nil && calls == 1 {
					master.Close()
				}
				return master, slave, err
			}
		})
		line, rec := testRecord(t, recOpts{})
		w := mustWorkload(t, rec)
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
		if rg.starts() != 0 {
			t.Errorf("starts %d", rg.starts())
		}
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		if rg.launchFolderExists(rec) {
			t.Error("a launch folder exists")
		}
		for _, n := range []string{rec.Unit.Name, w} {
			ni := rg.srv.store.st.names[n]
			if ni == nil || ni.sent || ni.closed != stageNeverSent {
				t.Errorf("%s: %+v, want closed never-sent", n, ni)
			}
		}
		if len(rg.srv.slaves) != 0 {
			t.Error("a slave is held")
		}
		// The role can start again.
		rg.startLead(2, 'b')
		if rg.starts() != 1 {
			t.Errorf("starts %d after the second launch", rg.starts())
		}

		// A held slave that was closed cannot be duplicated: the workload is
		// refused with nothing placed and nothing sent, and the slave is kept.
		rg2 := newRig(t)
		l := rg2.startLead(1, 'a')
		held := rg2.srv.slaves[l.holder]
		held.Close()
		ok, ref = rg2.startWorkload(l.line)
		rg2.mustRefuse(ok, ref, brokerwire.CodeUnavailable)
		if rg2.starts() != 1 {
			t.Errorf("starts %d", rg2.starts())
		}
		if g := rg2.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		if ni := rg2.srv.store.st.names[l.workload]; ni == nil || ni.sent || ni.closed != "" {
			t.Errorf("workload %+v, want open and not sent", ni)
		}
		if rg2.srv.slaves[l.holder] != held {
			t.Error("the held slave was given up")
		}
	})
}

func TestPtyHandoff(t *testing.T) {
	t.Run("RealPairSurvivesExec", func(t *testing.T) {
		master, slave, err := OpenPTY()
		if err != nil {
			t.Fatalf("a pseudo-terminal pair: %v", err)
		}
		defer master.Close()
		defer slave.Close()
		hm, err := handoff(master, true)
		if err != nil {
			t.Fatal(err)
		}
		defer hm.Close()
		hs, err := handoff(slave, false)
		if err != nil {
			t.Fatal(err)
		}
		defer hs.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^$")
		cmd.ExtraFiles = []*os.File{hm, hs}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("exec: %v: %s", err, out)
		}
		if !nonblockOf(t, hm) {
			t.Error("the handed master is blocking after the exec")
		}
		if nonblockOf(t, hs) {
			t.Error("the handed slave is non-blocking after the exec")
		}
		// The mode is the description's: the originals see it too.
		if !nonblockOf(t, master) || nonblockOf(t, slave) {
			t.Error("the originals do not share the handed modes")
		}
	})
}
