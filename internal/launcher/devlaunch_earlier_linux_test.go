//go:build linux && ataniq_devlaunch

package launcher

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// A lead may run on while the launcher is replaced by a newer build and the
// activation record by a newer one. These tests hold the launcher to what that
// needs: it can still stop such a launch, and it still ends it itself when the
// launch's own waiver ends.

// earlierLaunch is the folder of the stored launch: what a launcher of an
// earlier release left on the host while a lead ran, written by that release's
// own code over this package's fixture host. Do not write it anew with the
// code of this tree: it would no longer say anything about an earlier build.
//
//   - launch.record is the signed line in the launch folder;
//   - consumed.* and waiver-uses.* are the launcher's two records with their
//     heads;
//   - units.json is the state of the holder's and the workload's unit, as the
//     manager showed them.
const earlierLaunch = "testdata/earlier-launch"

// earlierEnd is the end of the stored launch's waiver.
var earlierEnd = time.Date(2001, 2, 8, 0, 0, 0, 0, time.UTC)

// earlierUnits is a manager that runs the stored units. They are not started:
// a start fails the test. A signal ends the unit it names.
type earlierUnits struct {
	t  *testing.T
	mu sync.Mutex
	// states are the units that still run.
	states  map[string]leadunit.State
	signals []string
}

func (u *earlierUnits) Start(_ context.Context, spec leadunit.Spec) (leadunit.State, error) {
	u.t.Errorf("the launcher started %s", spec.Unit)
	return leadunit.State{}, errors.New("no start here")
}

func (u *earlierUnits) Inspect(_ context.Context, unit string) (leadunit.State, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if st, ok := u.states[unit]; ok {
		return st, nil
	}
	return leadunit.State{Unit: unit, Active: leadunit.ActiveInactive}, nil
}

func (u *earlierUnits) Signal(_ context.Context, st leadunit.State, sig syscall.Signal) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	cur, ok := u.states[st.Unit]
	if !ok {
		return leadunit.ErrNotLoaded
	}
	if cur.InvocationID != st.InvocationID || cur.ControlGroup != st.ControlGroup || cur.ControlGroupID != st.ControlGroupID {
		return leadunit.ErrInvocationChanged
	}
	delete(u.states, st.Unit)
	u.signals = append(u.signals, st.Unit)
	return nil
}

func (u *earlierUnits) Empty(_ context.Context, st leadunit.State) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	_, runs := u.states[st.Unit]
	return !runs, nil
}

func (u *earlierUnits) stopped() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]string(nil), u.signals...)
}

// earlierHost is a host on which the stored launch runs, with the launcher of
// this tree started over it under a newer activation record and with newer
// executables installed.
func earlierHost(t *testing.T, now time.Time) (*rig, *leadunit.FakeClock, *earlierUnits, started) {
	t.Helper()
	stored := func(name string) string { return readFile(t, filepath.Join(earlierLaunch, name)) }

	units := &earlierUnits{t: t, states: map[string]leadunit.State{}}
	var states []leadunit.State
	dec := json.NewDecoder(strings.NewReader(stored("units.json")))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&states); err != nil {
		t.Fatal(err)
	}
	for _, st := range states {
		units.states[st.Unit] = st
	}

	line := strings.TrimSuffix(stored(recordFileName), "\n")
	rec, err := launchrec.Decode([]byte(line + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	workload, err := rec.WorkloadName()
	if err != nil {
		t.Fatal(err)
	}
	l := started{line: line, rec: rec, holder: rec.Unit.Name, workload: workload}
	if len(states) != 2 || !units.states[l.holder].Loaded || !units.states[l.workload].Loaded {
		t.Fatal("the stored units are not the two units of the stored launch")
	}

	clk := leadunit.NewFakeClock(now)
	rg := newRig(t, func(r *rig) {
		r.cfg.Clock = expiryClock{r.clock, clk}
		r.cfg.Units = units
	})
	for name, file := range map[string]string{
		consumedFileName: rg.tree.recordPath(), consumedHeadName: rg.tree.anchorPath(),
		usesFileName: rg.tree.usesPath(), usesHeadName: rg.tree.usesAnchorPath(),
	} {
		// Each file is there from the rig's first start, with its owner and mode.
		f, err := os.OpenFile(file, os.O_WRONLY|os.O_TRUNC, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(stored(name)); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	stem, err := folderStem(l.holder)
	if err != nil {
		t.Fatal(err)
	}
	folder := rg.tree.instRun(tInst16, holderFolderName, stem)
	rg.tree.dir(folder, 0o755)
	rg.tree.write(path.Join(folder, recordFileName), stored(recordFileName), 0o644)

	newer := []byte("newer holder bytes")
	rg.tree.install(rg.tree.lay.HolderExe, newer)
	act := rg.useActivation(actSpec{epoch: 8, holder: newer, mutate: func(r *activation.Record) {
		r.SignedAt = earlierEnd.Add(-24 * time.Hour).Format(fixtureTimeLayout)
		r.Waiver.NotAfter = earlierEnd.Add(24 * time.Hour).Format(fixtureTimeLayout)
	}})
	if act.Verified == nil || act.Verified.Digest == rec.ActivationDigest {
		t.Fatalf("no newer activation record: %+v", act)
	}
	rg.start()
	if rg.srv.store.degraded {
		t.Fatal("the launcher does not take the earlier launcher's record")
	}
	return rg, clk, units, l
}

// wantGone checks that both names of the launch are closed as gone.
func (rg *rig) wantGone(l started) {
	rg.t.Helper()
	for _, name := range []string{l.holder, l.workload} {
		if c := rg.mustOK(rg.consumed(name)).Consumed; c == nil || !c.Consumed || !c.Sent || c.Closed != stageGone {
			rg.t.Errorf("%s: %+v, want it closed as gone", name, c)
		}
	}
}

// wantExpired checks the launcher's own account of the last waiver that ended:
// it ended exactly this launch, and proved that nothing of it runs. The names
// stay open in the consumed record, because closing them is the daemon's part.
func (rg *rig) wantExpired(rec launchrec.Record) {
	rg.t.Helper()
	ex, ok := rg.tree.lastUses().(*usesExpired)
	if !ok || ex.WaiverSHA256 != rec.ActivationDigest || len(ex.Launches) != 1 {
		rg.t.Fatalf("the last line of the waiver's record is not the end of the launch's waiver: %+v", ex)
	}
	if l := ex.Launches[0]; l.Intent != rec.LaunchIntent || l.Role != rec.Role || l.Stopping || l.Unstoppable {
		rg.t.Errorf("the launch at its waiver's end: %+v", l)
	}
}

func TestDevLaunchStopOfAnEarlierBuildsLaunch(t *testing.T) {
	t.Run("ForTheDaemon", func(t *testing.T) {
		rg, _, units, l := earlierHost(t, earlierEnd.Add(-time.Hour))
		for _, name := range []string{l.holder, l.workload} {
			st := rg.mustOK(rg.inspect(l.line, name)).State
			if st == nil || !st.Loaded {
				t.Fatalf("%s is not shown loaded: %+v", name, st)
			}
			if e := rg.mustOK(rg.empty(l.line, name, st)).Empty; e == nil || *e {
				t.Fatalf("%s is shown empty while it runs", name)
			}
			rg.mustOK(rg.signal(l.line, name, brokerwire.SIGTERM, st))
			if e := rg.mustOK(rg.empty(l.line, name, st)).Empty; e == nil || !*e {
				t.Fatalf("%s is not shown empty after its stop", name)
			}
		}
		if got := units.stopped(); len(got) != 2 {
			t.Fatalf("signals %q, want one for each unit", got)
		}
		rg.wantGone(l)
		// Its folders can be removed too.
		launch, _ := rg.folders(l.rec)
		if _, err := os.Stat(launch); err != nil {
			t.Fatal(err)
		}
		rg.mustOK(rg.retire(l.line))
		if _, err := os.Stat(launch); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the launch folder is still there: %v", err)
		}
	})

	t.Run("AtItsWaiversEnd", func(t *testing.T) {
		rg, clk, units, l := earlierHost(t, earlierEnd.Add(-time.Second))
		serveExpiry(t, rg, clk)
		if got := units.stopped(); len(got) != 0 {
			t.Fatalf("signals %q before the end", got)
		}
		clk.Advance(time.Second)
		waitExpiryTick(t, clk)
		if got := units.stopped(); len(got) != 2 {
			t.Fatalf("signals %q, want one for each unit", got)
		}
		rg.wantExpired(l.rec)
	})
}

// The launcher ends a launch when the waiver it was started under ends, also
// when the host has a newer waiver by then and the launcher was started again.
func TestDevLaunchExpiryOfAnEarlierWaiversLaunch(t *testing.T) {
	clk := leadunit.NewFakeClock(fixtureNotAfter.Add(-time.Second))
	rg := newRig(t, func(r *rig) { r.cfg.Clock = expiryClock{r.clock, clk} })
	old := rg.startLead(1, 'a')
	rg.mustOK(rg.startWorkload(old.line))

	// The newer waiver covers a second project, and a lead of it is started
	// under it.
	const second = "q"
	rg.tree.writeProjects(rg.tree.projectsText() + rg.tree.names(
		"project="+second+" holder=ataniq-h02:2102:2102 workload=ataniq-w02:2202:2202 workspace=/work/q memory=1073741824 swap=0 tasks=512\n"))
	newerEnd := fixtureNotAfter.Add(12 * time.Hour)
	rg.useActivation(actSpec{epoch: 2, mutate: func(r *activation.Record) {
		r.Waiver.NotAfter = newerEnd.Format(fixtureTimeLayout)
		r.Scope = append(r.Scope, activation.Scope{Home: tAuthority, Project: second})
	}})
	rg.start()
	line, rec := testRecord(t, recOpts{role: second + "/lead", intent: 'b', act: rg.actSpec, mutate: func(r *launchrec.Record) {
		r.Key.Project, r.Head.Key.Project = second, second
		r.Decision = old.rec.Decision
	}})
	if rec.ActivationDigest == old.rec.ActivationDigest {
		t.Fatal("the two launches have one waiver")
	}
	rg.mustOK(rg.startHolder(line))
	starts := rg.starts()

	rg.start() // nothing that only the process knew is left
	serveExpiry(t, rg, clk)
	if n := rg.signals(); n != 0 {
		t.Fatalf("%d signals before the end of the earlier waiver", n)
	}
	loaded := func(name string) bool {
		t.Helper()
		st, err := rg.fake.Inspect(context.Background(), name)
		if err != nil {
			t.Fatal(err)
		}
		return st.Loaded
	}
	clk.Advance(time.Second)
	waitExpiryTick(t, clk)
	if loaded(old.holder) || loaded(old.workload) {
		t.Error("the launch still runs after the end of its own waiver")
	}
	rg.wantExpired(old.rec)
	newer, err := rec.Tuple().UnitName(unitid.Holder)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded(newer) {
		t.Error("the lead of the newer waiver was ended with the earlier one")
	}
	if rg.starts() != starts {
		t.Error("the expiry started a unit")
	}

	clk.Advance(12 * time.Hour)
	waitExpiryTick(t, clk)
	if loaded(newer) {
		t.Error("the lead of the newer waiver still runs after its end")
	}
	rg.wantExpired(rec)
}
