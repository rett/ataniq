package launcher

import (
	"bytes"
	"errors"
	"os"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// asRoot makes the root-only commands believe the test is root, until it ends.
func asRoot(t *testing.T, euid int) {
	t.Helper()
	old := geteuid
	geteuid = func() int { return euid }
	t.Cleanup(func() { geteuid = old })
}

// settleCfg is the rig's configuration with the go-files of the fake manager.
func (rg *rig) settleCfg() Config {
	cfg := rg.cfg
	cfg.GoFiles = &goStore{diskGoFiles: newDiskGoFiles(&cfg), fake: rg.fake}
	return cfg
}

// oldIncarnation is what root writes into the instance file after a restore.
var oldIncarnation = hexOf('c', 32)

func init() {
	addCase("policy", "ForeignOpenNameBlocksUntilSettled", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		// The daemon is restored: root writes the new incarnation.
		rg.tree.writeInstance(rg.tree.instanceWith("incarnation", oldIncarnation))
		// The owner signs the activation record of the new incarnation anew, at
		// a higher epoch.
		rg.useActivation(actFor(2, oldIncarnation))
		next, rec := testRecord(t, recOpts{epoch: 1, intent: 'b', incarn: oldIncarnation, act: rg.actSpec})
		before := rg.snap()
		ok, ref := rg.startHolder(next)
		rg.mustRefuse(ok, ref, brokerwire.CodeOpenPredecessor)
		rg.nothingHappened2(before, rec)

		// Settle is busy while the launcher holds the record.
		asRoot(t, 0)
		var out bytes.Buffer
		if err := Settle(rg.settleCfg(), tInst16, &out); !errors.Is(err, ErrBusy) {
			t.Fatalf("settle while serving: %v", err)
		}
		rg.srv.Close()

		// The old unit still runs: settle reports it and leaves it open.
		out.Reset()
		if err := Settle(rg.settleCfg(), tInst16, &out); !errors.Is(err, ErrLeftOpen) {
			t.Fatalf("settle with a loaded unit: %v", err)
		}
		want := "loaded " + l.holder + ": stop the unit, then settle again\n"
		if out.String() != want {
			t.Errorf("settle printed %q, want %q", out.String(), want)
		}
		rg.start()
		ok, ref = rg.startHolder(next)
		rg.mustRefuse(ok, ref, brokerwire.CodeOpenPredecessor)

		// Root stops the unit, then settles again.
		rg.srv.Close()
		rg.fake.Crash(l.holder)
		out.Reset()
		if err := Settle(rg.settleCfg(), tInst16, &out); err != nil {
			t.Fatalf("settle: %v", err)
		}
		if out.String() != "fenced "+l.holder+"\n" {
			t.Errorf("settle printed %q", out.String())
		}
		rg.start()
		ok, ref = rg.startHolder(next)
		rg.mustOK(ok, ref)
		// The old names are closed as fenced; the new launch is open.
		ok, ref = rg.consumed(l.holder)
		if a := rg.mustOK(ok, ref); a.Consumed.Closed != brokerwire.StageFenced {
			t.Errorf("old holder: %+v", a.Consumed)
		}
		// A second settle has nothing to do and prints nothing.
		rg.srv.Close()
		out.Reset()
		if err := Settle(rg.settleCfg(), tInst16, &out); err != nil || out.Len() != 0 {
			t.Errorf("a second settle: %v %q", err, out.String())
		}
	})

	addCase("policy", "SettleNeverSignals", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a') // the holder runs
		// A coordinator whose start request is still on its way: sent, not loaded.
		cline, crec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true})
		rg.fake.LateNextStart(crec.Unit.Name)
		ok, ref := rg.startHolder(cline)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		rg.tree.writeInstance(rg.tree.instanceWith("incarnation", oldIncarnation))
		rg.srv.Close()
		asRoot(t, 0)
		starts := rg.starts()
		var out bytes.Buffer
		err := Settle(rg.settleCfg(), tInst16, &out)
		if !errors.Is(err, ErrLeftOpen) {
			t.Fatalf("settle: %v", err)
		}
		want := "loaded " + l.holder + ": stop the unit, then settle again\nfenced " + crec.Unit.Name + "\n"
		if out.String() != want {
			t.Errorf("settle printed %q, want %q", out.String(), want)
		}
		if rg.signals() != 0 || rg.starts() != starts {
			t.Errorf("settle signalled or started: %d signals, %d starts", rg.signals(), rg.starts()-starts)
		}
		if got := rg.fake.CallsOf(leadunit.MethodSignal); len(got) != 0 {
			t.Errorf("signals %+v", got)
		}
		// The unloaded name is closed; the loaded one is open.
		k := rg.recordKinds()
		if last := k[len(k)-1]; last != "fenced "+crec.Unit.Name {
			t.Errorf("records %q", k)
		}
		rg.start()
		ok, ref = rg.consumed(l.holder)
		if a := rg.mustOK(ok, ref); a.Consumed.Closed != "" {
			t.Errorf("the loaded name was closed: %+v", a.Consumed)
		}
		// An instance that has no file is refused.
		rg.srv.Close()
		out.Reset()
		other := "11" + tInst16[2:]
		if err := Settle(rg.settleCfg(), other, &out); err == nil {
			t.Error("settle of an instance that has no file")
		}
	})

	addCase("policy", "SettleRootOnly", func(t *testing.T) {
		rg := newRig(t)
		rg.srv.Close()
		// The state folder cannot be read: a settle that is not root's does not
		// touch it, and says so before it reads anything.
		state := rg.tree.abs(rg.tree.lay.LauncherState)
		if err := os.Chmod(state, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(state, 0o700) })
		asRoot(t, 1000)
		var out bytes.Buffer
		if err := Settle(rg.settleCfg(), tInst16, &out); !errors.Is(err, ErrNotRoot) {
			t.Errorf("settle as another user: %v", err)
		}
		// Not even the instance file was read: a bad Config is not what it says.
		if err := Settle(Config{}, "x", &out); !errors.Is(err, ErrNotRoot) {
			t.Errorf("settle with no configuration, as another user: %v", err)
		}
		if out.Len() != 0 {
			t.Errorf("printed %q", out.String())
		}
		os.Chmod(state, 0o700)

		// While a launcher serves, settle is busy.
		rg.start()
		asRoot(t, 0)
		if err := Settle(rg.settleCfg(), tInst16, &out); !errors.Is(err, ErrBusy) {
			t.Errorf("settle while serving: %v", err)
		}
		// And when the record is not trusted it refuses.
		rg.srv.Close()
		os.Remove(rg.tree.anchorPath())
		rg.start()
		rg.startLead(1, 'a')
		rg.srv.Close()
		os.Remove(rg.tree.anchorPath())
		if err := Settle(rg.settleCfg(), tInst16, &out); !errors.Is(err, ErrNotTrusted) {
			t.Errorf("settle of a record that is not trusted: %v", err)
		}
	})
}
