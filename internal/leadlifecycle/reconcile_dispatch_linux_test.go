package leadlifecycle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/leadregistry"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// Reconcile of a managed registry reports; it signals, fences, observes and
// starts nothing, asks no consumed question and writes nothing.
func TestReconcileDispatch(t *testing.T) {
	// wantNoEffect fails the test when, since the marks, the launcher or the
	// manager was asked to do anything but look: the marks are the lengths of
	// the call logs before the Reconcile.
	wantNoEffect := func(t *testing.T, d *dRig, flMark, fakeMark int) {
		t.Helper()
		for _, c := range d.fl.calls[flMark:] {
			if c.op != "inspect" && c.op != "launch" {
				t.Fatalf("Reconcile made a launcher %s call: %+v", c.op, c)
			}
		}
		for _, c := range d.fake.Calls()[fakeMark:] {
			if c.Method != leadunit.MethodInspect {
				t.Fatalf("Reconcile made a manager %s call", c.Method)
			}
		}
	}

	t.Run("ReportOnly", func(t *testing.T) {
		d := newDRig(t)
		role := func(project string) {
			d.define(dRole(t, project, ""))
		}
		for _, p := range []string{"alpha", "beta", "gamma", "delta", "eps"} {
			role(p)
		}
		// alpha: requested, the unit is loaded and nothing is observed.
		la := d.bind(dRole(t, "alpha", ""))
		d.run(la, sendLostReply)
		// beta: observed, the unit runs.
		lb, stB := d.started(dRole(t, "beta", ""))
		// gamma: observed, the unit is gone.
		lg, _ := d.started(dRole(t, "gamma", ""))
		d.fake.Crash(lg.name(unitid.Holder))
		// delta: observed, and the name runs under another invocation.
		ld, _ := d.started(dRole(t, "delta", ""))
		nd := ld.name(unitid.Holder)
		d.fake.Crash(nd)
		noErr(t, d.fake.PlaceGoFile(dGoDir+nd))
		_, err := d.fake.Start(t.Context(), d.fl.name(nd).spec)
		noErr(t, err)
		// eps: bound, never asked.
		le := d.bind(dRole(t, "eps", ""))

		rev, calls, fakeCalls := d.revision(), d.fl.count(), len(d.fake.Calls())
		rep, err := d.reconcile()
		noErr(t, err)
		wantNoEffect(t, d, calls, fakeCalls)
		if got := d.revision(); got != rev {
			t.Fatalf("the registry changed: revision %d, was %d", got, rev)
		}
		if rep.Recovered || rep.Acknowledged {
			t.Fatalf("a report that acted on a cut: %+v", rep)
		}
		if len(rep.Roles) != 5 {
			t.Fatalf("%d lines, want one per role: %+v", len(rep.Roles), rep.Roles)
		}
		line := func(project string) RoleReport {
			rr, ok := rep.Find(dRole(t, project, ""))
			if !ok {
				t.Fatalf("no line for %s", project)
			}
			if rr.Action != ActionUnchanged || rr.Before != rr.After {
				t.Fatalf("%s: %+v", project, rr)
			}
			return rr
		}
		want := func(project string, l *dLaunch, reason string, mentions ...string) {
			t.Helper()
			rr := line(project)
			if rr.Reason != reason {
				t.Fatalf("%s: reason %q, want %q (%s)", project, rr.Reason, reason, rr.Detail)
			}
			for _, m := range append([]string{l.name(unitid.Holder)}, mentions...) {
				if !strings.Contains(rr.Detail, m) {
					t.Fatalf("%s: the detail does not mention %q: %s", project, m, rr.Detail)
				}
			}
		}
		want("alpha", la, reasonOpenDispatch, "requested", "loaded")
		want("beta", lb, reasonOpenDispatch, "observed", "matches the recorded invocation "+stB.InvocationID)
		want("gamma", lg, reasonOpenDispatch, "observed", "not loaded")
		want("delta", ld, codeUnbound, "observed", "unbound")
		if rr := line("eps"); rr.Reason != reasonNoOpenDispatch || strings.Contains(rr.Detail, le.name(unitid.Holder)) {
			t.Fatalf("eps: %+v", rr)
		}
		// A launcher that does not answer gives unavailable for the roles that
		// have an open entry, and still changes nothing.
		d.fl.setUnavailable("inspect", -1)
		calls, fakeCalls = d.fl.count(), len(d.fake.Calls())
		rep, err = d.reconcile()
		noErr(t, err)
		wantNoEffect(t, d, calls, fakeCalls)
		for _, project := range []string{"alpha", "beta", "gamma", "delta"} {
			rr, _ := rep.Find(dRole(t, project, ""))
			if rr.Action != ActionUnavailable || rr.Reason != reasonLauncherAway {
				t.Fatalf("%s with an unavailable launcher: %+v", project, rr)
			}
		}
		if rr, _ := rep.Find(dRole(t, "eps", "")); rr.Action != ActionUnchanged || rr.Reason != reasonNoOpenDispatch {
			t.Fatalf("eps with an unavailable launcher: %+v", rr)
		}
		if got := d.revision(); got != rev {
			t.Fatalf("the registry changed: revision %d, was %d", got, rev)
		}
	})

	t.Run("CutNotAcknowledged", func(t *testing.T) {
		d := newDRig(t)
		role := dRole(t, "alpha", "")
		d.define(role)
		d.started(role)
		noErr(t, d.reg.Close())
		f, err := os.OpenFile(filepath.Join(d.dir, leadregistry.FileName), os.O_WRONLY|os.O_APPEND, 0)
		noErr(t, err)
		_, err = f.WriteString(`{"seq":99,"time":`)
		noErr(t, err)
		noErr(t, f.Close())
		d.open()
		if !d.reg.Recovery().Cut() {
			t.Fatal("the registry reports no cut")
		}
		rev, calls, fakeCalls := d.revision(), d.fl.count(), len(d.fake.Calls())
		rep, err := d.reconcile()
		noErr(t, err)
		if rep.Recovered || rep.Acknowledged || !d.reg.Recovery().Cut() {
			t.Fatalf("Reconcile acted on the cut: %+v, recovery %+v", rep, d.reg.Recovery())
		}
		if got := d.revision(); got != rev {
			t.Fatalf("the registry changed: revision %d, was %d", got, rev)
		}
		wantNoEffect(t, d, calls, fakeCalls)
	})
}
