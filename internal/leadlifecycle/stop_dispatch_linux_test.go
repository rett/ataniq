package leadlifecycle

import (
	"context"
	"errors"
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

	// D4: the invocation changes between the SIGTERM and the proof.
	t.Run("ChangedInvocationBeforeKillRefused", func(t *testing.T) {
		d, role := lead(t)
		l, st := d.started(role)
		name := l.name(unitid.Holder)
		done := false
		d.fl.afterSignal = func(n string, sig syscall.Signal) {
			if done {
				return
			}
			done = true
			// The name runs again under another invocation.
			noErr(t, d.fake.PlaceGoFile(dGoDir+name))
			_, err := d.fake.Start(context.Background(), d.fl.name(name).spec)
			noErr(t, err)
		}
		e, err := d.stop(role)
		isErr(t, err, ErrStopUnproven)
		if !errors.Is(err, leadunit.ErrInvocationChanged) && !errors.Is(err, leadunit.ErrUnbound) {
			t.Fatalf("error %v wraps neither ErrInvocationChanged nor ErrUnbound", err)
		}
		wantUnknown(t, e, "unbound-unit")
		d.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		cur, err := d.fake.Inspect(context.Background(), name)
		noErr(t, err)
		if !cur.Loaded || cur.InvocationID == st.InvocationID {
			t.Fatalf("the new invocation is not there: %+v", cur)
		}
		lastSignal, laterInspect := -1, false
		for i, c := range d.fl.calls {
			if c.name != name {
				continue
			}
			if c.op == "signal" {
				lastSignal = i
				if c.inv != st.InvocationID {
					t.Fatalf("a signal named invocation %q, not the recorded %q", c.inv, st.InvocationID)
				}
			}
			if c.op == "inspect" && lastSignal >= 0 && i > lastSignal {
				laterInspect = true
			}
		}
		if lastSignal < 0 || !laterInspect {
			t.Fatalf("no inspection followed the refusal (last signal at %d)", lastSignal)
		}
		for _, c := range d.fake.CallsOf(leadunit.MethodSignal) {
			if c.Invocation == cur.InvocationID {
				t.Fatal("a signal reached the new invocation")
			}
		}
	})

	// D5: the old launch is cleaned up while the successor runs.
	t.Run("OldCleanupLeavesSuccessor", func(t *testing.T) {
		d, role := lead(t)
		l1, st1 := d.started(role)
		d.launched(l1)
		l2, st2 := d.started(role)
		d.launched(l2)
		n1, n2 := l1.name(unitid.Holder), l2.name(unitid.Holder)
		d.fake.LeaveControlGroup(n2, true)
		e, err := d.stop(role)
		isErr(t, err, ErrStopUnproven)
		wantUnknown(t, e, "stop-unproven")
		if e.Shown.State == leadregistry.StateStopped {
			t.Fatal("the old launch's proof marked the role stopped")
		}
		old := d.goneRecords(n1)
		if len(old) != 1 || !strings.Contains(old[0], `"invocation_id":"`+st1.InvocationID+`"`) {
			t.Fatalf("the old name's gone records: %v", old)
		}
		if got := d.goneRecords(n2); len(got) != 0 {
			t.Fatalf("the successor was closed as gone: %v", got)
		}
		cur := d.wantStage(l2, unitid.Holder, leadregistry.StageObserved)
		if cur.InvocationID != st2.InvocationID {
			t.Fatalf("the successor's entry names %q", cur.InvocationID)
		}
		d.wantStage(l2, unitid.Workload, leadregistry.StageBound)
		for _, c := range d.fl.callsNaming(n1) {
			if c.op == "signal" && c.inv != st1.InvocationID {
				t.Fatalf("a signal for the old name named invocation %q", c.inv)
			}
		}
		for _, c := range d.fl.callsOf("signal") {
			if c.name == n2 && c.inv != st2.InvocationID {
				t.Fatalf("a signal for the successor named invocation %q", c.inv)
			}
		}
	})

	// D6: the daemon died after it wrote requested, before the reply.
	t.Run("CrashAfterRequestedAsksLauncher", func(t *testing.T) {
		quiet := func(t *testing.T, d *dRig) {
			t.Helper()
			for _, op := range []string{"fence", "inspect", "signal", "observe", "empty"} {
				if c := d.fl.callsOf(op); len(c) != 0 {
					t.Fatalf("%s was called: %+v", op, c)
				}
			}
			if c := d.fake.Calls(); len(c) != 0 {
				t.Fatalf("the manager was called: %+v", c)
			}
		}
		t.Run("not consumed", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.request(l, unitid.Holder)
			d.restart()
			d.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			e, err := d.stop(role)
			noErr(t, err)
			d.wantStage(l, unitid.Holder, leadregistry.StageNeverSent)
			wantStopped(t, e)
			d.wantOutcome(role, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
			quiet(t, d)
		})
		t.Run("consumed and never sent", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.request(l, unitid.Holder)
			d.consume(l)
			d.restart()
			e, err := d.stop(role)
			noErr(t, err)
			d.wantStage(l, unitid.Holder, leadregistry.StageNeverSent)
			wantStopped(t, e)
			d.wantOutcome(role, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
			quiet(t, d)
		})
		t.Run("a record that is sent and never-sent proves nothing", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.request(l, unitid.Holder)
			d.fl.consumedAs = func(string) (bool, bool, string) { return true, true, "never-sent" }
			d.restart()
			e, err := d.stop(role)
			isErr(t, err, ErrStopUnproven)
			d.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			wantUnknown(t, e, "stop-unproven")
			d.wantOutcome(role, leadregistry.OutcomePending, "")
		})
		t.Run("sent and loaded", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.run(l, sendLostReply)
			d.restart()
			e, err := d.stop(role)
			noErr(t, err)
			d.wantStage(l, unitid.Holder, leadregistry.StageGone)
			wantStopped(t, e)
			d.wantOutcome(role, leadregistry.OutcomeAdopted, "")
		})
		t.Run("sent and never appeared", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.run(l, sendLate)
			d.restart()
			e, err := d.stop(role)
			noErr(t, err)
			d.wantStage(l, unitid.Holder, leadregistry.StageFenced)
			wantStopped(t, e)
			d.wantNoSignal()
		})
		t.Run("closed by the launcher", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.request(l, unitid.Holder)
			d.consume(l)
			d.fl.close(l.name(unitid.Holder), "refused")
			d.restart()
			_, err := d.stop(role)
			noErr(t, err)
			d.wantStage(l, unitid.Holder, leadregistry.StageRefused)
			quiet(t, d)
		})
		t.Run("closed as gone while requested fails closed", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.request(l, unitid.Holder)
			d.consume(l)
			d.fl.close(l.name(unitid.Holder), "gone")
			e, err := d.stop(role)
			isErr(t, err, ErrStopUnproven)
			wantUnknown(t, e, "stop-unproven")
			d.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			quiet(t, d)
		})
	})

	// D12: the coordinators of an old lead launch are stopped with it.
	t.Run("CoordinatorsOfOldLaunchStopped", func(t *testing.T) {
		d, role := lead(t)
		coA, coB := dRole(t, "alpha", "feat-a"), dRole(t, "alpha", "feat-b")
		d.define(coA)
		d.define(coB)
		l1, _ := d.started(role)
		d.launched(l1)
		a1, stA := d.started(coA)
		d.launched(a1)
		b1, stB := d.started(coB)
		d.launched(b1)
		// The lead moves on; its coordinators keep the old launch as parent.
		l2 := d.bind(role)
		if p := d.entry(a1, unitid.Holder).Parent; p == nil || *p != l1.id {
			t.Fatalf("the coordinator's entry is not under the old lead launch: %+v", p)
		}
		// One coordinator is shown stopped while its entry is open.
		_, err := d.reg.SetState(coB, leadregistry.StateChange{
			Epoch: 1, Expected: leadregistry.NoExpectation(), State: leadregistry.StateStopped,
			Evidence: leadregistry.EvidenceObservation, Reason: leadregistry.Reason{Code: "test"}, Proof: "shown stopped by mistake",
		})
		noErr(t, err)
		e, err := d.stop(role)
		noErr(t, err)
		wantStopped(t, e, l1.name(unitid.Holder))
		d.wantOutcome(role, leadregistry.OutcomeAbandoned, leadregistry.OutcomeReasonNeverSent)
		d.wantStage(l2, unitid.Holder, leadregistry.StageBound)
		for _, c := range []struct {
			role leadrole.Role
			l    *dLaunch
			inv  string
		}{{coA, a1, stA.InvocationID}, {coB, b1, stB.InvocationID}} {
			h := d.wantStage(c.l, unitid.Holder, leadregistry.StageGone)
			if h.InvocationID != c.inv {
				t.Fatalf("%s: gone for %q, want %q", c.role, h.InvocationID, c.inv)
			}
			wantStopped(t, d.get(c.role), c.l.name(unitid.Holder), c.inv)
		}
		if got := d.goneRecords(l1.name(unitid.Holder)); len(got) != 1 {
			t.Fatalf("the old lead launch's gone records: %v", got)
		}
		for _, n := range []string{l1.name(unitid.Holder), a1.name(unitid.Holder), b1.name(unitid.Holder)} {
			if d.fake.Loaded(n) {
				t.Fatalf("%s is still loaded", n)
			}
		}
	})

	t.Run("ManagedNeverReadsDescription", func(t *testing.T) {
		d, role := lead(t)
		l, st := d.started(role)
		// Every state the handles return says it is foreign, whatever the unit
		// is; an unindexed unit says it is ours.
		d.fl.scramble = func(s leadunit.State) leadunit.State {
			s.SetDescription("not ours at all")
			s.Ours, s.Epoch, s.Intent = false, 999, "zzz"
			return s
		}
		stray := d.unindexed(l, fmt.Sprintf("ataniq lead epoch=%d intent=%s", l.id.Epoch, l.id.Intent))
		e, err := d.stop(role)
		noErr(t, err)
		wantStopped(t, e, l.name(unitid.Holder), st.InvocationID)
		d.wantStage(l, unitid.Holder, leadregistry.StageGone)
		if got := d.namedBy(eq(stray)); len(got) != 0 {
			t.Fatalf("calls name the unindexed unit: %v", got)
		}
	})

	t.Run("LegacyNameZeroSignalsInManaged", func(t *testing.T) {
		d, role := lead(t)
		l, _ := d.started(role)
		legacy := role.UnitName()
		noErr(t, d.fake.AddForeign(legacy, fmt.Sprintf("ataniq lead epoch=%d intent=%s", l.id.Epoch, l.id.Intent)))
		_, err := d.stop(role)
		noErr(t, err)
		d.reconcile()
		if got := d.namedBy(func(s string) bool { return strings.HasPrefix(s, "ataniq-lead-") }); len(got) != 0 {
			t.Fatalf("calls name a legacy unit: %v", got)
		}
		if !d.fake.Loaded(legacy) {
			t.Fatal("the legacy unit was stopped")
		}
	})

	t.Run("UnboundInspectionZeroSignals", func(t *testing.T) {
		t.Run("fence", func(t *testing.T) {
			d, role := lead(t)
			l := d.bind(role)
			d.run(l, sendLostReply)
			name := l.name(unitid.Holder)
			d.fl.refuseUnbound("fence", name)
			e, err := d.stop(role)
			isErr(t, err, leadunit.ErrUnbound)
			isErr(t, err, ErrStopUnproven)
			wantUnknown(t, e, "unbound-unit")
			d.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			d.wantNoSignal()
		})
		t.Run("signal", func(t *testing.T) {
			d, role := lead(t)
			l, _ := d.started(role)
			name := l.name(unitid.Holder)
			d.fl.refuseUnbound("signal", name)
			e, err := d.stop(role)
			isErr(t, err, leadunit.ErrUnbound)
			isErr(t, err, ErrStopUnproven)
			wantUnknown(t, e, "unbound-unit")
			d.wantStage(l, unitid.Holder, leadregistry.StageObserved)
			if c := d.fl.callsOf("signal"); len(c) != 1 {
				t.Fatalf("%d signal attempts, want the one that was refused: %+v", len(c), c)
			}
			if c := d.fake.CallsOf(leadunit.MethodSignal); len(c) != 0 {
				t.Fatalf("%d signals reached the manager", len(c))
			}
			if !d.fake.Loaded(name) {
				t.Fatal("the unit was stopped")
			}
		})
	})

	t.Run("LauncherUnavailableUnproven", func(t *testing.T) {
		d, role := lead(t)
		l, _ := d.started(role)
		d.fl.setUnavailable("inspect", -1)
		e, err := d.stop(role)
		isErr(t, err, ErrStopUnproven)
		isErr(t, err, leadunit.ErrUnavailable)
		wantUnknown(t, e, "stop-unproven")
		d.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		d.wantNoSignal()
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

// TestStopAfterUnboundUnitEnded holds what the owner's runbook for a unit that
// does not match its launch relies on (see "Ending a unit that does not match
// its launch" in docs/lead-daemon.md). Each stop is a StopLaunch with the
// launch's full ID, as the desk makes it. A drop-in makes the loaded unit
// unbound: the launcher sends it no signal and fences nothing, and the role
// stays unknown. When the unit has ended, which is what the owner's stop of
// the unit does, one more stop of the same launch proves it and ends stopped,
// again without a signal.
func TestStopAfterUnboundUnitEnded(t *testing.T) {
	const dropIn = "/etc/systemd/system/service.d/10-example.conf"

	t.Run("observed", func(t *testing.T) {
		m := newMRig(t)
		role := dRole(t, "alpha", "")
		m.define(role)
		withWorkload(m)
		l, _ := m.mustLaunch(role)
		_, err := m.workloadStart(role, l.id)
		noErr(t, err)
		holder, workload := l.name(unitid.Holder), l.name(unitid.Workload)
		m.wantStage(l, unitid.Holder, leadregistry.StageObserved)
		m.wantStage(l, unitid.Workload, leadregistry.StageObserved)
		// A drop-in comes only now: with one from the start, the first
		// observation fails.
		m.fl.addDropIn(holder, dropIn)
		m.fl.addDropIn(workload, dropIn)

		for i := 1; i <= 2; i++ {
			e, err := m.stopLaunch(role, l.id)
			isErr(t, err, ErrStopUnproven)
			isErr(t, err, leadunit.ErrUnbound)
			wantUnknown(t, e, "unbound-unit")
			for _, n := range []string{holder, workload} {
				if !strings.Contains(e.Shown.Reason.Detail, n) {
					t.Fatalf("stop %d: the detail does not name %s: %s", i, n, e.Shown.Reason.Detail)
				}
				if !m.fake.Loaded(n) {
					t.Fatalf("stop %d: %s is not loaded", i, n)
				}
			}
			m.wantStage(l, unitid.Holder, leadregistry.StageObserved)
			m.wantStage(l, unitid.Workload, leadregistry.StageObserved)
		}

		// The owner's systemctl stop of each unit: the workload, then the
		// holder. Neither gets a signal from the launcher.
		if !m.fake.Crash(workload) || !m.fake.Crash(holder) {
			t.Fatal("a unit was not loaded when the owner stopped it")
		}
		before := len(m.fl.callsOf("signal"))
		e, err := m.stopLaunch(role, l.id)
		noErr(t, err)
		wantStopped(t, e, holder, workload)
		m.wantStage(l, unitid.Holder, leadregistry.StageGone)
		m.wantStage(l, unitid.Workload, leadregistry.StageGone)
		if got := len(m.fl.callsOf("signal")); got != before {
			t.Fatalf("the stop after the units ended made %d signal calls to the launcher", got-before)
		}
		if c := m.fake.CallsOf(leadunit.MethodSignal); len(c) != 0 {
			t.Fatalf("%d signals reached the manager, want none: %+v", len(c), c)
		}
	})

	t.Run("requested", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		l := d.bind(role)
		d.run(l, sendLostReply)
		holder := l.name(unitid.Holder)
		d.fl.addDropIn(holder, dropIn)
		stop := func() (leadregistry.Entry, error) {
			d.t.Helper()
			var e leadregistry.Entry
			var err error
			d.drive(func() { e, err = d.ctl.StopLaunch(context.Background(), role, l.id) })
			return e, err
		}

		for i := 1; i <= 2; i++ {
			e, err := stop()
			isErr(t, err, ErrStopUnproven)
			isErr(t, err, leadunit.ErrUnbound)
			wantUnknown(t, e, "unbound-unit")
			if !strings.Contains(e.Shown.Reason.Detail, holder) {
				t.Fatalf("stop %d: the detail does not name %s: %s", i, holder, e.Shown.Reason.Detail)
			}
			d.wantStage(l, unitid.Holder, leadregistry.StageRequested)
			if !d.fake.Loaded(holder) {
				t.Fatalf("stop %d: %s is not loaded", i, holder)
			}
		}

		if !d.fake.Crash(holder) {
			t.Fatal("the holder was not loaded when the owner stopped it")
		}
		e, err := stop()
		noErr(t, err)
		wantStopped(t, e, holder)
		d.wantStage(l, unitid.Holder, leadregistry.StageFenced)
		d.wantOutcome(role, leadregistry.OutcomeAbandoned, "")
		d.wantNoSignal()
	})
}
