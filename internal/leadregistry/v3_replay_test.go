package leadregistry

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/cryptotest"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/instanceid"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// The update flag rewrites testdata/v3-base/registry.jsonl from the scenario
// below. The file is the format of version 3 as the build that added it wrote
// it: a later build must read it as it is and write the same bytes, so a
// rewrite is a change of the format and a reviewed one.
var updateV3 = flag.Bool("update-v3", false, "rewrite testdata/v3-base/registry.jsonl")

const v3BaseFile = "testdata/v3-base/registry.jsonl"

// v3Scenario drives a managed registry through every kind of record and every
// stage of the dispatch index: two leads and a coordinator, relaunches,
// outcomes with their reasons, states, and a reboot in the middle.
func v3Scenario(g *v3Rig) {
	t := g.t
	a, b := lead(t, "alpha"), lead(t, "beta")
	c := coord(t, "alpha", "feat")
	g.define(a)
	g.define(b)
	g.define(c)

	// Alpha, launch 1: the holder is observed and gone, the workload was
	// never sent.
	a1 := g.launch(a)
	g.move(a, a1, unitid.Holder, to(StageRequested))
	g.move(a, a1, unitid.Holder, obsOf("a1h"))
	g.move(a, a1, unitid.Holder, goneOf("a1h"))
	g.move(a, a1, unitid.Workload, to(StageRequested))
	g.move(a, a1, unitid.Workload, to(StageNeverSent))
	g.outcome(a, a1, OutcomeLaunched, "")
	// Launch 2: the holder stays observed, the workload was fenced.
	a2 := g.launch(a)
	g.move(a, a2, unitid.Holder, to(StageRequested))
	g.move(a, a2, unitid.Holder, obsOf("a2h"))
	g.move(a, a2, unitid.Workload, to(StageRequested))
	g.move(a, a2, unitid.Workload, to(StageFenced))
	g.outcome(a, a2, OutcomeAbandoned, OutcomeReasonNeverSent)
	// Launch 3: the holder is only requested, the workload was refused.
	a3 := g.launch(a)
	g.move(a, a3, unitid.Holder, to(StageRequested))
	g.move(a, a3, unitid.Workload, to(StageRequested))
	g.move(a, a3, unitid.Workload, to(StageRefused))
	g.outcome(a, a3, OutcomeExpiredUnsent, OutcomeReasonNeverSent)
	if _, err := g.r.SetDesired(a, DesiredRunning); err != nil {
		t.Fatal(err)
	}

	// Beta: a failed launch with its holder requested, and a coordinator of
	// alpha under alpha's third launch, bound only.
	b1 := g.launch(b)
	g.move(b, b1, unitid.Holder, to(StageRequested))
	g.outcome(b, b1, OutcomeFailed, "")
	c1 := g.launch(c)

	// A reboot: the open entries of boot A are closed when the registry is
	// opened in boot B.
	g.r.Close()
	g.pins.BootID = v3BootB
	g.open()

	// Boot B: beta relaunches, its outcome written from the home's log; the
	// coordinator's next launch is bound to this boot and its holder observed.
	inBootB := func(r *launchrec.Record) { r.BootID = v3BootB }
	b2 := g.launch(b, inBootB)
	g.move(b, b2, unitid.Holder, to(StageRequested))
	g.move(b, b2, unitid.Holder, obsOf("b2h"))
	g.outcome(b, b2, OutcomeLaunched, OutcomeReasonRecoveredFromLog)
	g.outcome(c, c1, OutcomeAbandoned, OutcomeReasonNeverSent)
	c2 := g.launch(c, inBootB)
	g.move(c, c2, unitid.Holder, to(StageRequested))
	g.move(c, c2, unitid.Holder, obsOf("c2h"))
	g.move(c, c2, unitid.Workload, to(StageRequested))
	if _, err := g.r.SetState(b, StateChange{Epoch: b2.Epoch, Expected: NoExpectation(), State: StateReady,
		Evidence: EvidenceObservation, Reason: Reason{Code: "scenario"}}); err != nil {
		t.Fatal(err)
	}
}

// v3View is everything a registry answers for a journal.
type v3View struct {
	Entries  []Entry
	Open     []DispatchEntry
	ByRole   map[string][]DispatchEntry
	Head     uint64
	Revision uint64
}

func viewOf(t testing.TB, r *Registry) v3View {
	t.Helper()
	v := v3View{Entries: snapshot(t, r), ByRole: map[string][]DispatchEntry{}}
	var err error
	if v.Open, err = r.OpenDispatches(); err != nil {
		t.Fatal(err)
	}
	for _, e := range v.Entries {
		if v.ByRole[e.Role.String()], err = r.Dispatches(e.Role); err != nil {
			t.Fatal(err)
		}
	}
	if v.Head, err = r.LaunchHead(); err != nil {
		t.Fatal(err)
	}
	if v.Revision, err = r.Revision(); err != nil {
		t.Fatal(err)
	}
	return v
}

func sameView(a, b v3View) bool {
	if !sameEntries(a.Entries, b.Entries) || !equalEntries(a.Open, b.Open) || a.Head != b.Head || a.Revision != b.Revision || len(a.ByRole) != len(b.ByRole) {
		return false
	}
	for role, es := range a.ByRole {
		if !equalEntries(es, b.ByRole[role]) {
			return false
		}
	}
	return true
}

func init() {
	v3("ReplayRoundTrip", func(t *testing.T) {
		g := newV3Rig(t)
		v3Scenario(g)
		want := viewOf(t, g.r)
		// Every stage the table writes was written, and the open entries are
		// the ones the scenario left open.
		journal := string(g.journal())
		for _, stage := range []DispatchStage{StageRequested, StageRefused, StageNeverSent, StageObserved, StageFenced, StageGone, StageBootEnded} {
			if !strings.Contains(journal, `"stage":"`+string(stage)+`"`) {
				t.Errorf("the scenario never wrote %s", stage)
			}
		}
		for _, outcome := range []Outcome{OutcomeExpiredUnsent, OutcomeAbandoned} {
			if !strings.Contains(journal, `"outcome":"`+string(outcome)+`"`) {
				t.Errorf("the scenario never wrote %s", outcome)
			}
		}
		if len(want.Open) != 3 || want.Head != 7 {
			t.Fatalf("%d open entries, launch head %d", len(want.Open), want.Head)
		}
		g.reopen()
		if got := viewOf(t, g.r); !sameView(got, want) {
			t.Fatalf("a reopen gives another view:\n%+v\nwant\n%+v", got, want)
		}
		if image := viewOf(t, g.crashImage()); !sameView(image, want) {
			t.Fatal("a copy of the journal gives another view")
		}
	})

	v3("GoldenJournal", func(t *testing.T) {
		// The instance and the keys are fixed, so that the bytes are: the
		// state root's authority and incarnation come from a fixed random
		// stream.
		cryptotest.SetGlobalRandom(t, 20261201)
		g := newV3Rig(t)
		v3Scenario(g)
		got := g.journal()
		if *updateV3 {
			if err := os.MkdirAll(filepath.Dir(v3BaseFile), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(v3BaseFile, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(v3BaseFile)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("the scenario writes %d bytes that are not testdata/v3-base/registry.jsonl (%d bytes); the format changed", len(got), len(want))
		}

		// The fixture replays, with nothing but its own header and the pins:
		// to the registry that wrote it.
		first, _, _ := bytes.Cut(want, []byte("\n"))
		var env envelope
		var h headerPayload
		if err := json.Unmarshal(first, &env); err != nil || json.Unmarshal(env.Payload, &h) != nil {
			t.Fatalf("the fixture's header: %v", err)
		}
		pins := v3Pins()
		pins.BootID = v3BootB
		r := &Registry{binding: instanceid.Binding{Authority: h.Authority, Incarnation: h.Incarnation}, pins: &pins,
			homes: map[string]ProjectAssignment{}, roles: map[leadrole.Role]Entry{}}
		if _, tail, lines, err := r.readRecords(bytes.NewReader(want)); err != nil || tail != 0 || lines != len(journalLines(want)) {
			t.Fatalf("the fixture does not replay: %v (%d lines, tail %d)", err, lines, tail)
		}
		if sameView(viewOf(t, r), v3View{}) || !sameView(viewOf(t, r), viewOf(t, g.r)) {
			t.Fatal("the fixture replays to another registry than the one that wrote it")
		}
	})
}
