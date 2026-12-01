package leadlifecycle

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// started binds the next launch of the role, starts its holder and writes the
// first observation, as a daemon that saw the unit come up would.
func (d *dRig) started(role leadrole.Role) (*dLaunch, leadunit.State) {
	d.t.Helper()
	l := d.bind(role)
	d.run(l, sendOK)
	return l, d.observe(l, unitid.Holder)
}

// launched records the outcome launched of the launch from its observed
// holder.
func (d *dRig) launched(l *dLaunch) {
	d.t.Helper()
	h := d.entry(l, unitid.Holder)
	_, err := d.reg.RecordOutcomeWith(l.role, l.id.Intent, l.id.Epoch, leadregistry.OutcomeLaunched, leadregistry.UnitEvidence{
		InvocationID: h.InvocationID, ControlGroupPath: h.ControlGroupPath, ControlGroupID: h.ControlGroupID, BootID: dBoot,
	}, leadregistry.OutcomeOptions{})
	noErr(d.t, err)
}

func wantStopped(t *testing.T, e leadregistry.Entry, mentions ...string) {
	t.Helper()
	if e.Shown.State != leadregistry.StateStopped || e.Shown.Proof == "" {
		t.Fatalf("shown %s/%q with proof %q, want stopped with a proof", e.Shown.State, e.Shown.Reason.Code, e.Shown.Proof)
	}
	for _, m := range mentions {
		if !strings.Contains(e.Shown.Proof, m) {
			t.Fatalf("the proof does not mention %q: %s", m, e.Shown.Proof)
		}
	}
}

func wantUnknown(t *testing.T, e leadregistry.Entry, code string) {
	t.Helper()
	if e.Shown.State != leadregistry.StateUnknown || e.Shown.Reason.Code != code {
		t.Fatalf("shown %s/%q (%s), want unknown/%q", e.Shown.State, e.Shown.Reason.Code, e.Shown.Reason.Detail, code)
	}
}

func (d *dRig) wantStage(l *dLaunch, p unitid.Purpose, want leadregistry.DispatchStage) leadregistry.DispatchEntry {
	d.t.Helper()
	e := d.entry(l, p)
	if e.Stage != want {
		d.t.Fatalf("%s of launch %d is %s, want %s", p, l.id.Epoch, e.Stage, want)
	}
	return e
}

func (d *dRig) wantNoSignal() {
	d.t.Helper()
	if c := d.fl.callsOf("signal"); len(c) != 0 {
		d.t.Fatalf("%d signals, want none: %+v", len(c), c)
	}
	if c := d.fake.CallsOf(leadunit.MethodSignal); len(c) != 0 {
		d.t.Fatalf("%d manager signals, want none", len(c))
	}
}

func (d *dRig) wantOutcome(role leadrole.Role, want leadregistry.Outcome, reason leadregistry.OutcomeReason) leadregistry.Intent {
	d.t.Helper()
	in := d.get(role).Intent
	if in == nil || in.Outcome != want || in.OutcomeReason != reason {
		d.t.Fatalf("intent %+v, want outcome %s reason %q", in, want, reason)
	}
	return *in
}

// goneRecords returns the journal's gone records of the unit: a closed entry
// of an older launch leaves the registry's memory, so what closed it is read
// from the journal.
func (d *dRig) goneRecords(name string) []string {
	d.t.Helper()
	b, err := os.ReadFile(filepath.Join(d.dir, leadregistry.FileName))
	noErr(d.t, err)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, `"kind":"dispatch"`) && strings.Contains(l, `"stage":"gone"`) && strings.Contains(l, `"unit":"`+name+`"`) {
			out = append(out, l)
		}
	}
	return out
}

// An unindexed unit of the instance's slice: a name derived for a launch the
// registry never bound, with a description that claims to be the current
// launch's.
func (d *dRig) unindexed(l *dLaunch, claim string) string {
	d.t.Helper()
	tup := l.tup
	tup.Launch = unitid.Launch{Epoch: 1, Intent: strings.Repeat("ab", 16)}
	name, err := tup.UnitName(unitid.Holder)
	noErr(d.t, err)
	noErr(d.t, d.fake.AddForeign(name, claim))
	return name
}

func TestStopDispatch(t *testing.T) {
	lead := func(t *testing.T) (*dRig, leadrole.Role) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		return d, role
	}

	// D1: the reply of a start was lost and the unit came up before any fence.
	t.Run("RecordedLostReplyStopped", func(t *testing.T) {
		d, role := lead(t)
		l := d.bind(role)
		d.run(l, sendLostReply)
		name := l.name(unitid.Holder)
		var atSignal leadregistry.DispatchStage
		first := true
		d.fl.beforeSignal = func(string, syscall.Signal) {
			if !first {
				return
			}
			first = false
			if all, err := d.reg.Dispatches(role); err == nil {
				for _, e := range all {
					if e.Launch == l.id && e.Purpose == unitid.Holder {
						atSignal = e.Stage
					}
				}
			}
		}
		e, err := d.stop(role)
		noErr(t, err)
		if atSignal != leadregistry.StageObserved {
			t.Fatalf("the entry was %q when the first signal was sent, want observed", atSignal)
		}
		h := d.wantStage(l, unitid.Holder, leadregistry.StageGone)
		if h.InvocationID == "" {
			t.Fatal("the gone entry names no invocation")
		}
		wantStopped(t, e, name, h.InvocationID)
		in := d.wantOutcome(role, leadregistry.OutcomeAdopted, "")
		if in.OutcomeAt.IsZero() || e.Unit.InvocationID != h.InvocationID {
			t.Fatalf("the adopted outcome carries no evidence: %+v / %+v", in, e.Unit)
		}
		sig := d.fl.callsOf("signal")
		if len(sig) == 0 || sig[0].sig != syscall.SIGTERM {
			t.Fatalf("signals %+v", sig)
		}
		for _, c := range sig {
			if c.inv != h.InvocationID {
				t.Fatalf("a signal named invocation %q, not the observed %q", c.inv, h.InvocationID)
			}
		}
		if d.fake.Loaded(name) {
			t.Fatal("the unit is still loaded")
		}
		// The workload was never asked of the launcher.
		d.wantStage(l, unitid.Workload, leadregistry.StageBound)
		if got := d.namedBy(eq(l.name(unitid.Workload))); len(got) != 0 {
			t.Fatalf("calls name the workload that was never asked: %v", got)
		}
	})

	// D2: the unit never appears; a start request still on its way finds no
	// go-file.
	t.Run("FencedEntryClosed", func(t *testing.T) {
		d, role := lead(t)
		l := d.bind(role)
		d.run(l, sendLate)
		name := l.name(unitid.Holder)
		e, err := d.stop(role)
		noErr(t, err)
		d.wantStage(l, unitid.Holder, leadregistry.StageFenced)
		wantStopped(t, e, name)
		d.wantNoSignal()
		d.wantOutcome(role, leadregistry.OutcomeAbandoned, "")
		if d.fake.GoFilePresent(dGoDir + name) {
			t.Fatal("the go-file is still there")
		}
		// The late start lands now and does not run.
		st, err := d.fake.LandLateStart(name)
		noErr(t, err)
		if st.Loaded || d.fake.Loaded(name) {
			t.Fatalf("the late start ran: %+v", st)
		}
		late := false
		for _, c := range d.fake.Calls() {
			late = late || (c.Late && c.Unit == name && c.ConditionFailed)
		}
		if !late {
			t.Fatal("the late start did not fail its condition")
		}
	})

	// D3: an ataniq-m2- unit the index does not name.
	t.Run("UnrecordedOlderIntentZeroSignals", func(t *testing.T) {
		d, role := lead(t)
		l, st := d.started(role)
		stray := d.unindexed(l, fmt.Sprintf("ataniq lead epoch=%d intent=%s", l.id.Epoch, l.id.Intent))
		e, err := d.stop(role)
		noErr(t, err)
		wantStopped(t, e, l.name(unitid.Holder), st.InvocationID)
		if got := d.namedBy(eq(stray)); len(got) != 0 {
			t.Fatalf("calls name the unit the index does not hold: %v", got)
		}
		if !d.fake.Loaded(stray) {
			t.Fatal("the unindexed unit was stopped")
		}
		d.wantStage(l, unitid.Holder, leadregistry.StageGone)
	})

	t.Run("BoundEntryNeverAsked", func(t *testing.T) {
		d, role := lead(t)
		l := d.bind(role)
		e, err := d.stop(role)
		noErr(t, err)
		wantStopped(t, e, l.name(unitid.Holder))
		d.wantOutcome(role, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
		d.wantStage(l, unitid.Holder, leadregistry.StageBound)
		if n := d.fl.count(); n != 0 {
			t.Fatalf("the launcher was called %d times: %+v", n, d.fl.calls)
		}
		if c := d.fake.Calls(); len(c) != 0 {
			t.Fatalf("the manager was called: %+v", c)
		}
	})

	t.Run("ObservedNotLoadedProvenGone", func(t *testing.T) {
		d, role := lead(t)
		l, st := d.started(role)
		d.launched(l)
		name := l.name(unitid.Holder)
		d.fake.Crash(name)
		e, err := d.stop(role)
		noErr(t, err)
		h := d.wantStage(l, unitid.Holder, leadregistry.StageGone)
		if h.InvocationID != st.InvocationID {
			t.Fatalf("gone for %q, want %q", h.InvocationID, st.InvocationID)
		}
		wantStopped(t, e, name, st.InvocationID)
		d.wantNoSignal()
		if len(d.fl.callsOf("empty")) == 0 {
			t.Fatal("the emptiness of the recorded control group was not asked")
		}
	})
}
