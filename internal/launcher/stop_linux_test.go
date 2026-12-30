package launcher

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// stops are the operations of a launch that is running, as one table: each is
// called with the launch's line and unit.
func (rg *rig) allStops(l started, st *brokerwire.StateBody) map[string]func() (*brokerwire.OK, *brokerwire.Refused) {
	return map[string]func() (*brokerwire.OK, *brokerwire.Refused){
		"inspect": func() (*brokerwire.OK, *brokerwire.Refused) { return rg.inspect(l.line, l.holder) },
		"observe": func() (*brokerwire.OK, *brokerwire.Refused) { return rg.observe(l.line, l.holder) },
		"fence":   func() (*brokerwire.OK, *brokerwire.Refused) { return rg.fence(l.line, l.holder) },
		"signal":  func() (*brokerwire.OK, *brokerwire.Refused) { return rg.signal(l.line, l.holder, "SIGTERM", st) },
		"empty":   func() (*brokerwire.OK, *brokerwire.Refused) { return rg.empty(l.line, l.holder, st) },
		"retire":  func() (*brokerwire.OK, *brokerwire.Refused) { return rg.retire(l.line) },
	}
}

func recordedOf(st *brokerwire.StateBody) *brokerwire.StateBody { s := *st; return &s }

func init() {
	addCase("bound", "StopIgnoresExpiry", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.clock.set(bootA, 2_000_000_000_000) // long past not_after
		// Each stop of a record that is no longer startable is served.
		ok, ref := rg.inspect(l.line, l.holder)
		if a := rg.mustOK(ok, ref); a.State == nil || !a.State.Loaded || a.State.InvocationID != l.state.InvocationID {
			t.Fatalf("inspect: %+v", a.State)
		}
		ok, ref = rg.observe(l.line, l.holder)
		rg.mustOK(ok, ref)
		ok, ref = rg.fence(l.line, l.holder)
		if a := rg.mustOK(ok, ref); a.State == nil || !a.State.Loaded {
			t.Fatalf("fence: %+v", a)
		}
		ok, ref = rg.empty(l.line, l.holder, l.state)
		if a := rg.mustOK(ok, ref); a.Empty == nil || *a.Empty {
			t.Fatalf("empty while populated: %+v", a)
		}
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		if got := rg.fake.CallsOf(leadunit.MethodSignal); len(got) != 1 || got[0].Unit != l.holder {
			t.Errorf("signals %+v", got)
		}
		ok, ref = rg.empty(l.line, l.holder, l.state)
		if a := rg.mustOK(ok, ref); a.Empty == nil || !*a.Empty {
			t.Fatalf("empty after SIGTERM: %+v", a)
		}
		kinds := rg.recordKinds()
		if last := kinds[len(kinds)-1]; last != "gone "+l.holder {
			t.Errorf("records %q", kinds)
		}
		// A start of the same old record is still refused.
		ok, ref = rg.startHolder(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeExpired)
	})

	addCase("bound", "StopRefusesOtherBoot", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.clock.set(bootB, 5_000_000_000)
		size := len(readFile(t, rg.tree.recordPath()))
		for name, op := range rg.allStops(l, l.state) {
			ok, ref := op()
			if ref == nil || ref.Code != brokerwire.CodeOtherBoot {
				t.Errorf("%s: %+v %+v", name, ok, ref)
			}
		}
		if rg.signals() != 0 {
			t.Error("a signal was sent")
		}
		if got := len(readFile(t, rg.tree.recordPath())); got != size {
			t.Errorf("%d bytes were written", got-size)
		}
	})

	addCase("bound", "ConsumedNameQuery", func(t *testing.T) {
		rg := newRig(t)
		unknown := "ataniq-m2-" + strings.Repeat("0", 32) + "-holder.service"
		query := func(name string) brokerwire.ConsumedBody {
			t.Helper()
			ok, ref := rg.consumed(name)
			a := rg.mustOK(ok, ref)
			if a.Consumed == nil {
				t.Fatalf("%s: %+v", name, a)
			}
			return *a.Consumed
		}
		if got := query(unknown); got != (brokerwire.ConsumedBody{}) {
			t.Errorf("unknown name: %+v", got)
		}
		l := rg.startLead(1, 'a')
		// The workload name was consumed and not sent; the holder name was sent
		// and is open.
		if got := query(l.workload); got != (brokerwire.ConsumedBody{Consumed: true}) {
			t.Errorf("consumed, not sent: %+v", got)
		}
		if got := query(l.holder); got != (brokerwire.ConsumedBody{Consumed: true, Sent: true}) {
			t.Errorf("sent and open: %+v", got)
		}
		// Closed, with the stage.
		ok, ref := rg.fence(l.line, l.workload)
		rg.mustOK(ok, ref)
		if got := query(l.workload); got != (brokerwire.ConsumedBody{Consumed: true, Closed: brokerwire.StageFenced}) {
			t.Errorf("fenced: %+v", got)
		}
		ok, ref = rg.signal(l.line, l.holder, "SIGKILL", l.state)
		rg.mustOK(ok, ref)
		ok, ref = rg.empty(l.line, l.holder, l.state)
		rg.mustOK(ok, ref)
		if got := query(l.holder); got != (brokerwire.ConsumedBody{Consumed: true, Sent: true, Closed: brokerwire.StageGone}) {
			t.Errorf("gone: %+v", got)
		}
		// A peer of the wrong user gets nothing.
		rg.peers.Cred.UID = tHolderUID
		if ok, ref, err := rg.callErr(brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: 99, Name: l.holder}); err == nil {
			t.Errorf("the wrong user got %+v %+v", ok, ref)
		}
	})

	addCase("policy", "OpenPredecessorRefused", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		// The start request is held on its way: the reply is lost and the unit
		// is not loaded.
		rg.fake.LateNextStart(rec.Unit.Name)
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		second, rec2 := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		before := rg.snap()
		ok, ref = rg.startHolder(second)
		rg.mustRefuse(ok, ref, brokerwire.CodeOpenPredecessor)
		rg.nothingHappened2(before, rec2)
		// The fence of the first, which is not loaded, closes it.
		ok, ref = rg.fence(line, rec.Unit.Name)
		if a := rg.mustOK(ok, ref); a.State == nil || a.State.Loaded {
			t.Fatalf("fence: %+v", a.State)
		}
		ok, ref = rg.startHolder(second)
		rg.mustOK(ok, ref)
		// The late start of the first lands and runs nothing: its go-file is gone.
		if _, err := rg.fake.LandLateStart(rec.Unit.Name); err != nil {
			t.Fatal(err)
		}
		if rg.fake.Loaded(rec.Unit.Name) {
			t.Error("the fenced unit ran")
		}
	})

	addCase("policy", "ForeignIncarnationStopRefused", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.tree.writeInstance(rg.tree.instanceWith("incarnation", hexOf('c', 32)))
		size := len(readFile(t, rg.tree.recordPath()))
		for name, op := range rg.allStops(l, l.state) {
			ok, ref := op()
			if ref == nil || ref.Code != brokerwire.CodeForeignInstance {
				t.Errorf("%s: %+v %+v", name, ok, ref)
			}
		}
		if rg.signals() != 0 {
			t.Error("a signal was sent")
		}
		if got := len(readFile(t, rg.tree.recordPath())); got != size {
			t.Errorf("%d bytes were written", got-size)
		}
	})

	addCase("policy", "UnboundNeverSignalled", func(t *testing.T) {
		changes := map[string]func(st *leadunit.State){
			"an alias":        func(st *leadunit.State) { st.Names = append(st.Names, "ataniq-alias.service") },
			"a fragment path": func(st *leadunit.State) { st.FragmentPath = "/etc/systemd/system/" + st.Unit },
			"a drop-in":       func(st *leadunit.State) { st.DropInPaths = []string{"/etc/systemd/system/service.d/10.conf"} },
			"another slice":   func(st *leadunit.State) { st.Slice = "other.slice" },
			"another user":    func(st *leadunit.State) { st.User = "root" },
			"not transient":   func(st *leadunit.State) { st.Transient = false },
			"a source path":   func(st *leadunit.State) { st.SourcePath = "/etc/x" },
			"another parent":  func(st *leadunit.State) { st.Parent = "other.service" },
			"another unit":    func(st *leadunit.State) { st.Unit = "other.service" },
			"no names at all": func(st *leadunit.State) { st.Names = nil },
		}
		for what, change := range changes {
			t.Run(what, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.units.tweak = func(st *leadunit.State) {
					if st.Loaded {
						change(st)
					}
				}
				size := len(readFile(t, rg.tree.recordPath()))
				ok, ref := rg.signal(l.line, l.holder, "SIGKILL", l.state)
				rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
				ok, ref = rg.observe(l.line, l.holder)
				rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
				ok, ref = rg.fence(l.line, l.holder)
				rg.mustRefuse(ok, ref, brokerwire.CodeUnbound)
				if rg.signals() != 0 {
					t.Error("a signal was sent to a unit that is not the launch's")
				}
				if got := len(readFile(t, rg.tree.recordPath())); got != size {
					t.Errorf("%d bytes were written", got-size)
				}
				// The same unit, as it is, is served.
				rg.units.tweak = nil
				ok, ref = rg.signal(l.line, l.holder, "SIGKILL", l.state)
				rg.mustOK(ok, ref)
			})
		}
	})

	addCase("consumed", "ObservedWriteOnce", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		before := rg.records()
		ok, ref := rg.observe(l.line, l.holder)
		if a := rg.mustOK(ok, ref); a.State == nil || a.State.InvocationID != l.state.InvocationID {
			t.Fatalf("%+v", a.State)
		}
		if got := rg.records(); got != before {
			t.Errorf("a second observation appended %d records", got-before)
		}
		// Another invocation of the name is refused and writes nothing.
		rg.units.tweak = func(st *leadunit.State) {
			if st.Loaded {
				st.InvocationID = strings.Repeat("e", 32)
			}
		}
		ok, ref = rg.observe(l.line, l.holder)
		rg.mustRefuse(ok, ref, brokerwire.CodeInvocationChanged)
		if got := rg.records(); got != before {
			t.Errorf("a changed invocation appended %d records", got-before)
		}
		// And a signal for it is refused too.
		rg.units.tweak = nil
		other := recordedOf(l.state)
		other.InvocationID = strings.Repeat("e", 32)
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", other)
		rg.mustRefuse(ok, ref, brokerwire.CodeInvocationChanged)
		if rg.signals() != 0 {
			t.Error("a signal was sent")
		}
	})

	addCase("consumed", "FenceRemovesGoFileFirst", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		name := rec.Unit.Name
		rg.fake.LateNextStart(name)
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		goPath := rg.srv.cfg.GoFiles.Path(name)
		if _, err := os.Lstat(goPath); err != nil || !rg.fake.GoFilePresent(goPath) {
			t.Fatalf("the go-file is not there before the fence: %v", err)
		}
		var sawAtInspect []bool
		rg.units.onInspect = func(unit string) {
			_, err := os.Lstat(goPath)
			sawAtInspect = append(sawAtInspect, err == nil || rg.fake.GoFilePresent(goPath))
		}
		ok, ref = rg.fence(line, name)
		rg.mustOK(ok, ref)
		if len(sawAtInspect) != 1 || sawAtInspect[0] {
			t.Errorf("the go-file was still there at the inspection: %v", sawAtInspect)
		}
		if k := rg.recordKinds(); k[len(k)-1] != "fenced "+name {
			t.Errorf("records %q", k)
		}
		// A fence of a closed name answers its stage and inspects nothing.
		sawAtInspect = nil
		ok, ref = rg.fence(line, name)
		if a := rg.mustOK(ok, ref); a.Consumed == nil || a.Consumed.Closed != brokerwire.StageFenced || len(sawAtInspect) != 0 {
			t.Errorf("%+v %v", a.Consumed, sawAtInspect)
		}
	})

	addCase("consumed", "CrashAfterSend", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		w := mustWorkload(t, rec)
		name := rec.Unit.Name
		// The launcher died after the send, before the result.
		rg.seed(func(c *consumedStore) {
			r := consumedFor(t, "p/lead", 1, hexOf('a', 32), nil, bootA)
			r.Names = []string{name, w}
			r.TupleDigest = rec.Unit.TupleDigest
			for _, x := range []record{r, &sendRec{Name: name}} {
				if err := c.appendRec(x, true); err != nil {
					t.Fatal(err)
				}
			}
		})
		ok, ref := rg.consumed(name)
		if a := rg.mustOK(ok, ref); *a.Consumed != (brokerwire.ConsumedBody{Consumed: true, Sent: true}) {
			t.Errorf("sent and open: %+v", a.Consumed)
		}
		// The workload name was never sent and was closed.
		ok, ref = rg.consumed(w)
		if a := rg.mustOK(ok, ref); a.Consumed.Closed != brokerwire.StageNeverSent {
			t.Errorf("workload: %+v", a.Consumed)
		}
		second, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		ok, ref = rg.startHolder(second)
		rg.mustRefuse(ok, ref, brokerwire.CodeOpenPredecessor)
		// The request was held on its way. The fence finds nothing loaded,
		// closes the name, and the late request, when it lands, runs nothing.
		// Its go-file survived the crash, as a file of /run does.
		if err := rg.srv.cfg.GoFiles.Place(name); err != nil {
			t.Fatal(err)
		}
		rg.fake.LateNextStart(name)
		spec := rg.holderSpecOf(t, rec)
		if _, err := rg.fake.Start(context.Background(), spec); err == nil {
			t.Fatal("the held start answered")
		}
		ok, ref = rg.fence(line, name)
		if a := rg.mustOK(ok, ref); a.State == nil || a.State.Loaded {
			t.Fatalf("fence: %+v", a.State)
		}
		if _, err := rg.fake.LandLateStart(name); err != nil {
			t.Fatal(err)
		}
		if rg.fake.Loaded(name) || len(rg.fake.StartedSpecs()) != 0 {
			t.Error("a late start ran after the fence")
		}
		var landed bool
		for _, c := range rg.fake.CallsOf(leadunit.MethodStart) {
			landed = landed || (c.Late && c.ConditionFailed)
		}
		if !landed {
			t.Error("the late start did not fail its condition")
		}
		// With the name closed the role starts again.
		ok, ref = rg.startHolder(second)
		rg.mustOK(ok, ref)
	})

	addCase("consumed", "GoFileRemovedAtObserved", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		holder := rec.Unit.Name
		// The holder has a second process that stays a second after SIGTERM.
		rg.fake.SetProcs(holder, leadunit.ProcScript{}, leadunit.ProcScript{Behavior: leadunit.ExitOnTermAfter, Delay: time.Second})
		ok, ref := rg.startHolder(line)
		st := rg.mustOK(ok, ref).State
		goPath := rg.srv.cfg.GoFiles.Path(holder)
		if _, err := os.Lstat(goPath); err == nil || rg.fake.GoFilePresent(goPath) {
			t.Fatal("the holder's go-file survived its first observation")
		}
		ok, ref = rg.signal(line, holder, "SIGTERM", st)
		rg.mustOK(ok, ref)
		// The workload's start is on its way and the holder is stopping: the
		// manager holds it and pulls the holder in when it unloads.
		spec := rg.workloadSpecOf(t, rec)
		if got, err := rg.fake.Start(context.Background(), spec); err != nil || got.Loaded {
			t.Fatalf("the held workload start: %+v %v", got, err)
		}
		rg.fclk.Advance(2 * time.Second)
		rg.fake.Inspect(context.Background(), holder) // the call that observes the unload
		var pulled *leadunit.Call
		for _, c := range rg.fake.CallsOf(leadunit.MethodStart) {
			if c.Unit == holder && c.PulledIn {
				c := c
				pulled = &c
			}
		}
		if pulled == nil || !pulled.ConditionFailed || pulled.Invocation != "" {
			t.Fatalf("the pulled-in start of the holder: %+v", pulled)
		}
		if rg.fake.Loaded(holder) || len(rg.fake.StartedSpecs()) != 1 {
			t.Errorf("the holder ran a second time: %d launches", len(rg.fake.StartedSpecs()))
		}
	})

	addCase("consumed", "HeadBehindRunAnchorStops", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		// The record is cut back one record below the run anchor, within the boot.
		rg.srv.Close()
		ls := rg.tree.recordLines()
		cut := strings.Join(ls[:len(ls)-1], "\n") + "\n"
		if err := os.WriteFile(rg.tree.recordPath(), []byte(cut), 0o600); err != nil {
			t.Fatal(err)
		}
		rg.start()
		if deg, why := rg.srv.Degraded(); !deg || !strings.Contains(why, "anchor") {
			t.Fatalf("degraded %v: %q", deg, why)
		}
		size := len(readFile(t, rg.tree.recordPath()))
		next, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		for name, op := range map[string]func() (*brokerwire.OK, *brokerwire.Refused){
			"start-holder":   func() (*brokerwire.OK, *brokerwire.Refused) { return rg.startHolder(next) },
			"start-workload": func() (*brokerwire.OK, *brokerwire.Refused) { return rg.startWorkload(l.line) },
			"observe":        func() (*brokerwire.OK, *brokerwire.Refused) { return rg.observe(l.line, l.holder) },
			"fence":          func() (*brokerwire.OK, *brokerwire.Refused) { return rg.fence(l.line, l.holder) },
			"retire":         func() (*brokerwire.OK, *brokerwire.Refused) { return rg.retire(l.line) },
			"consumed":       func() (*brokerwire.OK, *brokerwire.Refused) { return rg.consumed(l.holder) },
		} {
			ok, ref := op()
			if ref == nil || ref.Code != brokerwire.CodeRecordRollback {
				t.Errorf("%s: %+v %+v", name, ok, ref)
			}
		}
		if rg.starts() != 1 {
			t.Errorf("starts %d", rg.starts())
		}
		// The stops of the running unit, for the invocation the daemon recorded,
		// are served.
		ok, ref := rg.inspect(l.line, l.holder)
		if a := rg.mustOK(ok, ref); !a.State.Loaded {
			t.Errorf("inspect: %+v", a.State)
		}
		wrong := recordedOf(l.state)
		wrong.InvocationID = strings.Repeat("e", 32)
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", wrong)
		rg.mustRefuse(ok, ref, brokerwire.CodeInvocationChanged)
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		ok, ref = rg.empty(l.line, l.holder, l.state)
		if a := rg.mustOK(ok, ref); a.Empty == nil || !*a.Empty {
			t.Errorf("empty: %+v", a)
		}
		if got := len(readFile(t, rg.tree.recordPath())); got != size {
			t.Errorf("%d bytes were written by a launcher that does not trust its record", got-size)
		}
		if rg.signals() != 1 {
			t.Errorf("signals %d", rg.signals())
		}
	})
}

// holderSpecOf and workloadSpecOf are the specs the launcher builds for the
// units of a record, with descriptors, for a test that talks to the fake
// manager as a second caller.
func (rg *rig) holderSpecOf(t *testing.T, rec interface{ Tuple() unitid.Tuple }) leadunit.Spec {
	return rg.specOfPurpose(t, rec.Tuple(), unitid.Holder)
}

func (rg *rig) workloadSpecOf(t *testing.T, rec interface{ Tuple() unitid.Tuple }) leadunit.Spec {
	return rg.specOfPurpose(t, rec.Tuple(), unitid.Workload)
}

func (rg *rig) specOfPurpose(t *testing.T, tp unitid.Tuple, p unitid.Purpose) leadunit.Spec {
	t.Helper()
	trust, err := loadTrust(rg.tree.root, rg.tree.lay)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := tp.UnitName(p)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	stdio := &leadunit.Stdio{Input: r}
	if p == unitid.Workload {
		stdio = &leadunit.Stdio{Input: r, Output: w, Error: w}
	}
	in := specInput{Tuple: tp, Purpose: p, Inst: trust.instances[tInst16], Proj: trust.projects[tProject],
		Layout: rg.tree.lay, Root: rg.tree.root, GoFile: rg.srv.cfg.GoFiles.Path(name), Stdio: stdio}
	if p == unitid.Workload {
		in.Network = networkGolden()
	}
	spec, err := buildSpec(in)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}
