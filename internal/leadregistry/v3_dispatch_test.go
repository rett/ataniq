package leadregistry

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

func lid(in Intent) assignment.LaunchID { return assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID} }

var (
	obsOf = func(n string) DispatchChange {
		return DispatchChange{Stage: StageObserved, InvocationID: "inv-" + n, ControlGroupPath: "/ataniq.slice/unit-" + n, ControlGroupID: "cg-" + n}
	}
	goneOf = func(n string) DispatchChange { return DispatchChange{Stage: StageGone, InvocationID: "inv-" + n} }
	to     = func(s DispatchStage) DispatchChange { return DispatchChange{Stage: s} }
)

// move records one move of the entry of role's launch in, and fails the test
// if it is refused.
func (g *v3Rig) move(role leadrole.Role, in Intent, p unitid.Purpose, c DispatchChange) DispatchEntry {
	g.t.Helper()
	e, err := g.r.RecordDispatch(role, lid(in), p, c)
	if err != nil {
		g.t.Fatalf("RecordDispatch(%s, %s, %s): %v", role, p, c.Stage, err)
	}
	if e.Stage != c.Stage {
		g.t.Fatalf("the entry is in stage %s after a move to %s", e.Stage, c.Stage)
	}
	return e
}

// refuse checks that a move is refused with want and writes nothing.
func (g *v3Rig) refuse(what string, role leadrole.Role, in Intent, p unitid.Purpose, c DispatchChange, want error) {
	g.t.Helper()
	before := g.journal()
	if _, err := g.r.RecordDispatch(role, lid(in), p, c); !errors.Is(err, want) {
		g.t.Fatalf("%s: %v, want %v", what, err, want)
	}
	if !bytes.Equal(g.journal(), before) {
		g.t.Fatalf("%s: a refused move wrote", what)
	}
}

// stageOf is the stage of the entry in memory, and whether memory holds it.
func (g *v3Rig) stageOf(role leadrole.Role, in Intent, p unitid.Purpose) (DispatchStage, bool) {
	g.t.Helper()
	es, err := g.r.Dispatches(role)
	if err != nil {
		g.t.Fatal(err)
	}
	for _, e := range es {
		if e.Launch == lid(in) && e.Purpose == p {
			return e.Stage, true
		}
	}
	return "", false
}

func (g *v3Rig) wantStage(role leadrole.Role, in Intent, p unitid.Purpose, want DispatchStage) {
	g.t.Helper()
	if got, ok := g.stageOf(role, in, p); !ok || got != want {
		g.t.Fatalf("the %s entry is %q (held %v), want %q", p, got, ok, want)
	}
}

func (g *v3Rig) openNames() []string {
	g.t.Helper()
	open, err := g.r.OpenDispatches()
	if err != nil {
		g.t.Fatal(err)
	}
	var names []string
	for _, e := range open {
		names = append(names, e.Name)
	}
	return names
}

// crashImage opens a copy of the journal as it is on disk, in a registry
// folder of its own under the same state root, which is what a crash leaves.
func (g *v3Rig) crashImage() *Registry {
	g.t.Helper()
	dir := filepath.Join(g.root, "crash-"+strings.ReplaceAll(g.t.Name(), "/", "-"))
	if err := os.RemoveAll(dir); err != nil {
		g.t.Fatal(err)
	}
	putJournal(g.t, dir, g.journal())
	r, err := OpenManaged(dir, g.opts(), g.pins)
	if err != nil {
		g.t.Fatalf("a crash image does not open: %v", err)
	}
	g.t.Cleanup(func() { r.Close() })
	return r
}

func init() {
	v3("RequestedBeforeSend", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		g.wantStage(a, in, unitid.Holder, StageBound)
		g.wantStage(a, in, unitid.Workload, StageBound)

		e, err := g.r.RecordDispatch(a, lid(in), unitid.Holder, to(StageRequested))
		if err != nil || e.Stage != StageRequested || !e.Open() || e.Name != in.UnitName || !bytes.Equal(e.Binding, in.Binding) {
			t.Fatalf("requested: %+v %v", e, err)
		}
		// The record is on disk when the call returns: what a crash leaves
		// holds the entry open in requested.
		image := g.crashImage()
		open, err := image.OpenDispatches()
		if err != nil || len(open) != 1 || open[0].Stage != StageRequested || open[0].Name != in.UnitName {
			t.Fatalf("after a crash: %+v %v", open, err)
		}

		// Refused: an unknown launch, an entry that is not bound, and a
		// binding of another boot.
		unknown := in
		unknown.ID = intentOf(a, 77)
		g.refuse("unknown launch", a, unknown, unitid.Holder, to(StageRequested), ErrDispatchStage)
		g.refuse("not bound", a, in, unitid.Holder, to(StageRequested), ErrDispatchStage)
		g.refuse("an undefined role", lead(t, "ghost"), in, unitid.Holder, to(StageRequested), ErrNoRole)
		g.outcome(a, in, OutcomeAbandoned, OutcomeReasonNeverSent)
		other := g.launch(a, func(r *launchrec.Record) { r.BootID = v3BootB })
		g.refuse("another boot", a, other, unitid.Workload, to(StageRequested), ErrOtherBoot)
		g.wantStage(a, other, unitid.Workload, StageBound)

		// A sync that fails: the call errors, the registry is broken, and the
		// entry did not move in memory.
		g.outcome(a, other, OutcomeAbandoned, OutcomeReasonNeverSent)
		third := g.launch(a)
		null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		real := g.r.f
		g.r.f = null // a write that succeeds and a sync that does not
		_, err = g.r.RecordDispatch(a, lid(third), unitid.Holder, to(StageRequested))
		g.r.f = real
		null.Close()
		if err == nil || !strings.Contains(err.Error(), "may or may not be on disk") {
			t.Fatalf("a failing sync: %v", err)
		}
		if _, err := g.r.RecordDispatch(a, lid(third), unitid.Holder, to(StageRequested)); !errors.Is(err, ErrBroken) {
			t.Fatalf("after a failing sync: %v", err)
		}
		g.wantStage(a, third, unitid.Holder, StageBound)
	})

	v3("DispatchKeptAcrossOutcome", func(t *testing.T) {
		g := newV3Rig(t)
		for _, c := range []struct {
			project string
			outcome Outcome
			reason  OutcomeReason
		}{{"alpha", OutcomeLaunched, ""}, {"beta", OutcomeFailed, ""}, {"gamma", OutcomeAbandoned, OutcomeReasonNeverSent}} {
			role := lead(t, c.project)
			g.define(role)
			in := g.launch(role)
			g.move(role, in, unitid.Holder, to(StageRequested))
			g.move(role, in, unitid.Workload, to(StageRequested))
			g.move(role, in, unitid.Workload, obsOf(c.project))
			g.outcome(role, in, c.outcome, c.reason)
			g.wantStage(role, in, unitid.Holder, StageRequested)
			g.wantStage(role, in, unitid.Workload, StageObserved)
		}
		if got := len(g.openNames()); got != 6 {
			t.Fatalf("%d open entries after the outcomes, want 6", got)
		}
		want, _ := g.r.OpenDispatches()
		g.reopen()
		if got, _ := g.r.OpenDispatches(); !equalEntries(got, want) {
			t.Fatalf("a reopen gives %+v, want %+v", got, want)
		}
	})

	v3("DispatchKeptAcrossRelaunch", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in1 := g.launch(a)
		g.move(a, in1, unitid.Holder, to(StageRequested))
		g.outcome(a, in1, OutcomeAbandoned, OutcomeReasonNeverSent)
		in2 := g.launch(a)
		g.wantStage(a, in1, unitid.Holder, StageRequested)
		if got := g.openNames(); len(got) != 1 || got[0] != in1.UnitName {
			t.Fatalf("open after the relaunch: %v", got)
		}
		g.wantStage(a, in2, unitid.Holder, StageBound)
		g.wantStage(a, in2, unitid.Workload, StageBound)
		// The first launch's workload entry was never requested and is gone
		// from memory; the order is launch order, holder first.
		es, _ := g.r.Dispatches(a)
		if len(es) != 3 || es[0].Launch != lid(in1) || es[1].Purpose != unitid.Holder || es[2].Purpose != unitid.Workload || es[1].Launch != lid(in2) {
			t.Fatalf("entries %+v", es)
		}
		g.move(a, in2, unitid.Holder, to(StageRequested))
		g.move(a, in2, unitid.Holder, obsOf("2"))
		g.move(a, in2, unitid.Workload, to(StageRequested))
		g.wantStage(a, in1, unitid.Holder, StageRequested)
		g.reopen()
		g.wantStage(a, in1, unitid.Holder, StageRequested)
		if got := g.openNames(); len(got) != 3 {
			t.Fatalf("open after a reopen: %v", got)
		}
		// The closing of the old launch's entry is its own: the new launch's
		// stay as they are.
		g.move(a, in1, unitid.Holder, to(StageFenced))
		g.wantStage(a, in2, unitid.Holder, StageObserved)
		if _, ok := g.stageOf(a, in1, unitid.Holder); ok {
			t.Fatal("a closed entry of an older launch is still held in memory")
		}
		if got := len(g.openNames()); got != 2 {
			t.Fatalf("open: %d", got)
		}
	})

	v3("ObservedWriteOnce", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		g.move(a, in, unitid.Holder, to(StageRequested))
		// Without the invocation or the control-group identity it is not an
		// observation.
		g.refuse("no invocation", a, in, unitid.Holder, DispatchChange{Stage: StageObserved, ControlGroupID: "cg"}, ErrInvalid)
		g.refuse("no control group", a, in, unitid.Holder, DispatchChange{Stage: StageObserved, InvocationID: "inv"}, ErrInvalid)
		e := g.move(a, in, unitid.Holder, obsOf("1"))
		if e.InvocationID != "inv-1" || e.ControlGroupPath != "/ataniq.slice/unit-1" || e.ControlGroupID != "cg-1" || !e.Open() {
			t.Fatalf("entry %+v", e)
		}
		g.refuse("the same observation again", a, in, unitid.Holder, obsOf("1"), ErrDispatchStage)
		g.refuse("another invocation", a, in, unitid.Holder, obsOf("2"), ErrDispatchStage)
		// A crafted second observation is damage.
		n := len(journalLines(g.journal()))
		p := &dispatchPayload{Launch: lid(in), Purpose: unitid.Holder, Stage: StageObserved, Unit: in.UnitName,
			InvocationID: "inv-2", ControlGroupPath: "/x", ControlGroupID: "cg-2"}
		wantCorrupt(t, g.tryOpen(g.journalPlus(g.craft(kindDispatch, a, p))), n+1, "a second observation")
		// What is observed is what a reopen has.
		g.reopen()
		if e, _ := g.r.OpenDispatches(); len(e) != 1 || e[0].InvocationID != "inv-1" || e[0].ControlGroupID != "cg-1" {
			t.Fatalf("after a reopen: %+v", e)
		}
	})

	v3("FencedCloses", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		// From bound, and from observed, fenced is refused.
		g.refuse("fenced from bound", a, in, unitid.Holder, to(StageFenced), ErrDispatchStage)
		g.move(a, in, unitid.Workload, to(StageRequested))
		g.move(a, in, unitid.Workload, obsOf("w"))
		g.refuse("fenced from observed", a, in, unitid.Workload, to(StageFenced), ErrDispatchStage)
		g.move(a, in, unitid.Holder, to(StageRequested))
		e := g.move(a, in, unitid.Holder, to(StageFenced))
		if e.Open() {
			t.Fatal("a fenced entry is open")
		}
		for name, c := range map[string]DispatchChange{
			"requested": to(StageRequested), "refused": to(StageRefused), "never-sent": to(StageNeverSent),
			"observed": obsOf("h"), "fenced": to(StageFenced), "gone": goneOf("h"),
		} {
			g.refuse("after fenced, "+name, a, in, unitid.Holder, c, ErrDispatchStage)
		}
		g.wantStage(a, in, unitid.Holder, StageFenced)
		g.reopen()
		g.wantStage(a, in, unitid.Holder, StageFenced)
		if got := g.openNames(); len(got) != 1 {
			t.Fatalf("open: %v", got)
		}
	})

	v3("GoneCloses", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		g.refuse("gone from bound", a, in, unitid.Holder, goneOf("h"), ErrDispatchStage)
		g.move(a, in, unitid.Holder, to(StageRequested))
		g.refuse("gone from requested", a, in, unitid.Holder, goneOf("h"), ErrDispatchStage)
		g.move(a, in, unitid.Holder, obsOf("h"))
		g.refuse("gone with another invocation", a, in, unitid.Holder, goneOf("other"), ErrDispatchStage)
		g.refuse("gone without an invocation", a, in, unitid.Holder, to(StageGone), ErrInvalid)
		e := g.move(a, in, unitid.Holder, goneOf("h"))
		if e.Open() || e.InvocationID != "inv-h" {
			t.Fatalf("entry %+v", e)
		}
		if got := g.openNames(); len(got) != 0 {
			t.Fatalf("open: %v", got)
		}
		g.refuse("gone twice", a, in, unitid.Holder, goneOf("h"), ErrDispatchStage)
		g.reopen()
		g.wantStage(a, in, unitid.Holder, StageGone)
	})

	v3("NeverSentCloses", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		// An entry that was never requested is not open, so there is nothing
		// to close.
		g.refuse("never-sent from bound", a, in, unitid.Holder, to(StageNeverSent), ErrDispatchStage)
		g.refuse("refused from bound", a, in, unitid.Holder, to(StageRefused), ErrDispatchStage)
		g.move(a, in, unitid.Holder, to(StageRequested))
		g.move(a, in, unitid.Workload, to(StageRequested))
		if e := g.move(a, in, unitid.Holder, to(StageNeverSent)); e.Open() {
			t.Fatal("never-sent is open")
		}
		if e := g.move(a, in, unitid.Workload, to(StageRefused)); e.Open() {
			t.Fatal("refused is open")
		}
		if got := g.openNames(); len(got) != 0 {
			t.Fatalf("open: %v", got)
		}
		g.reopen()
		g.wantStage(a, in, unitid.Holder, StageNeverSent)
		g.wantStage(a, in, unitid.Workload, StageRefused)
	})

	v3("BootEndsOpen", func(t *testing.T) {
		g := newV3Rig(t)
		a, b := lead(t, "alpha"), lead(t, "beta")
		g.define(a)
		g.define(b)
		ina := g.launch(a)
		g.move(a, ina, unitid.Holder, to(StageRequested))
		g.move(a, ina, unitid.Workload, to(StageRequested))
		g.move(a, ina, unitid.Workload, obsOf("w"))
		inb := g.launch(b) // bound only: nothing requested
		before := g.journal()

		// A reopen in the same boot writes nothing.
		g.reopen()
		if !bytes.Equal(g.journal(), before) {
			t.Fatal("a reopen in the same boot wrote")
		}

		// Boot B: the open entries of boot A are boot-ended, one line each,
		// on disk when OpenManaged returns; the bound entries are untouched.
		g.r.Close()
		g.pins.BootID = v3BootB
		g.open()
		after := g.journal()
		added := journalLines(after[len(before):])
		if len(added) != 2 {
			t.Fatalf("%d lines were added, want 2", len(added))
		}
		for _, l := range added {
			if !bytes.Contains(l, []byte(`"kind":"dispatch"`)) || !bytes.Contains(l, []byte(`"stage":"boot-ended"`)) {
				t.Fatalf("line %s", l)
			}
		}
		g.wantStage(a, ina, unitid.Holder, StageBootEnded)
		g.wantStage(a, ina, unitid.Workload, StageBootEnded)
		g.wantStage(b, inb, unitid.Holder, StageBound)
		g.wantStage(b, inb, unitid.Workload, StageBound)
		if got := g.openNames(); len(got) != 0 {
			t.Fatalf("open after the boot ended: %v", got)
		}
		// The crash image of the newly written lines has them too.
		if open, _ := g.crashImage().OpenDispatches(); len(open) != 0 {
			t.Fatalf("a crash image has open entries: %+v", open)
		}

		// A second reopen in boot B writes nothing; boot-ended is not a stage
		// a caller writes; a reopen in boot A does not reopen the entries.
		g.reopen()
		if !bytes.Equal(g.journal(), after) {
			t.Fatal("a second reopen in the same boot wrote")
		}
		g.refuse("boot-ended by a caller", a, ina, unitid.Holder, to(StageBootEnded), ErrDispatchStage)
		g.r.Close()
		g.pins.BootID = v3BootA
		g.open()
		if !bytes.Equal(g.journal(), after) {
			t.Fatal("a reopen in boot A wrote")
		}
		g.wantStage(a, ina, unitid.Holder, StageBootEnded)
		if got := g.openNames(); len(got) != 0 {
			t.Fatalf("open after a reopen in boot A: %v", got)
		}
	})

	v3("AbsentInspectionKeepsOpen", func(t *testing.T) {
		g := newV3Rig(t)
		a := lead(t, "alpha")
		g.define(a)
		in := g.launch(a)
		g.move(a, in, unitid.Holder, to(StageRequested))
		// A stage word for "an inspection found nothing" does not exist.
		for _, word := range []DispatchStage{"absent", "not-loaded", "missing", ""} {
			g.refuse("the stage "+string(word), a, in, unitid.Holder, DispatchChange{Stage: word}, ErrInvalid)
		}
		check := func(when string) {
			t.Helper()
			g.wantStage(a, in, unitid.Holder, StageRequested)
			if got := g.openNames(); len(got) != 1 || got[0] != in.UnitName {
				t.Fatalf("%s: open %v", when, got)
			}
		}
		// Days pass, the launch is abandoned, the role is launched again, and
		// the registry is opened three times: the entry stays open.
		g.clock.n += 3 * 24 * 3600 * 1000
		g.outcome(a, in, OutcomeAbandoned, OutcomeReasonNeverSent)
		check("after days and an abandoned outcome")
		g.launch(a)
		check("after a relaunch")
		for i := 0; i < 3; i++ {
			g.reopen()
			check("after a reopen")
		}
	})

	v3("DispatchStageTable", func(t *testing.T) {
		stages := []DispatchStage{StageBound, StageRequested, StageRefused, StageNeverSent, StageObserved, StageFenced, StageGone, StageBootEnded}
		change := func(s DispatchStage) DispatchChange {
			switch s {
			case StageObserved:
				return obsOf("t")
			case StageGone:
				return goneOf("t")
			}
			return to(s)
		}
		// How a fresh entry gets to each stage but boot-ended, which only a
		// reopen in another boot writes.
		path := map[DispatchStage][]DispatchStage{
			StageBound: nil, StageRequested: {StageRequested}, StageRefused: {StageRequested, StageRefused},
			StageNeverSent: {StageRequested, StageNeverSent}, StageObserved: {StageRequested, StageObserved},
			StageFenced: {StageRequested, StageFenced}, StageGone: {StageRequested, StageObserved, StageGone},
		}
		admitted := map[[2]DispatchStage]bool{
			{StageBound, StageRequested}:   true,
			{StageRequested, StageRefused}: true, {StageRequested, StageNeverSent}: true,
			{StageRequested, StageFenced}: true, {StageRequested, StageObserved}: true,
			{StageObserved, StageGone}: true,
		}
		g := newV3Rig(t)
		n := 0
		for _, from := range stages[:len(stages)-1] {
			for _, purpose := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
				for _, next := range stages {
					n++
					role := lead(t, "p"+string(rune('a'+n/26))+string(rune('a'+n%26)))
					g.define(role)
					in := g.launch(role)
					for _, s := range path[from] {
						g.move(role, in, purpose, change(s))
					}
					g.wantStage(role, in, purpose, from)
					if admitted[[2]DispatchStage{from, next}] {
						e := g.move(role, in, purpose, change(next))
						if e.Open() != (next == StageRequested || next == StageObserved) {
							t.Fatalf("%s to %s: open is %v", from, next, e.Open())
						}
						continue
					}
					g.refuse(string(from)+" to "+string(next), role, in, purpose, change(next), ErrDispatchStage)
					g.wantStage(role, in, purpose, from)
				}
			}
		}

		// boot-ended is a source of no move.
		role := lead(t, "zz")
		g.define(role)
		in := g.launch(role)
		g.move(role, in, unitid.Holder, to(StageRequested))
		g.r.Close()
		g.pins.BootID = v3BootB
		g.open()
		g.wantStage(role, in, unitid.Holder, StageBootEnded)
		for _, next := range stages {
			g.refuse("boot-ended to "+string(next), role, in, unitid.Holder, change(next), ErrDispatchStage)
		}
		g.pins.BootID = v3BootA
		g.reopen()

		// The index is a version 3 thing: a dispatch line in a journal of
		// version 2 is damage, and a registry of version 2 has no index.
		dir, _ := instanceRegistry(t)
		r := openReg(t, dir)
		if _, err := r.RecordDispatch(role, lid(in), unitid.Holder, to(StageRequested)); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("RecordDispatch on version 2: %v", err)
		}
		if _, err := r.Dispatches(role); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("Dispatches on version 2: %v", err)
		}
		if _, err := r.OpenDispatches(); !errors.Is(err, ErrCrossMode) {
			t.Fatalf("OpenDispatches on version 2: %v", err)
		}
		r.Close()
		lines := journalLines(mustReadJournal(t, dir))
		p := &dispatchPayload{Launch: lid(in), Purpose: unitid.Holder, Stage: StageRequested, Unit: in.UnitName}
		line := craftIn(t, false, lines, len(lines), uint64(len(lines)), kindDispatch, role, p)
		putJournal(t, dir, append(bytes.Join(lines, nil), line...))
		_, err := Open(dir, testOpts(1))
		wantCorrupt(t, err, len(lines)+1, "a dispatch line in version 2")
	})
}

func equalEntries(a, b []DispatchEntry) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return len(a) == len(b) && func() bool {
		for i := range a {
			x, y := a[i], b[i]
			if !bytes.Equal(x.Binding, y.Binding) || x.Role != y.Role || x.Launch != y.Launch || x.Purpose != y.Purpose ||
				x.Name != y.Name || x.Stage != y.Stage || x.InvocationID != y.InvocationID || x.ControlGroupPath != y.ControlGroupPath ||
				x.ControlGroupID != y.ControlGroupID || x.BootID != y.BootID || x.LaunchSeq != y.LaunchSeq {
				return false
			}
			if (x.Parent == nil) != (y.Parent == nil) || x.Parent != nil && *x.Parent != *y.Parent {
				return false
			}
		}
		return true
	}()
}
