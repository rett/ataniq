package command

import (
	"reflect"
	"testing"
	"time"
)

// deskSnapJournal keeps, at each append, the machine's snapshot and a copy of
// its text store as they were after the records before it.
type deskSnapJournal struct {
	fakeJournal
	r      *deskRig
	snaps  map[int]snapshot
	stores map[int]*fakeTexts
}

func (s *deskSnapJournal) Append(r Record) error {
	s.snaps[len(s.recs)] = snap(s.r.m)
	s.stores[len(s.recs)] = s.r.texts.copy()
	return s.fakeJournal.Append(r)
}

// completionDue reports whether a restore of the snapshot's journal writes a
// record: a command accepted or dispatching, or a queued desk send.
func completionDue(s snapshot) bool {
	for _, c := range s.Cmds {
		if c.State == StateAccepted || c.State == StateDispatching || c.State == StateQueued && c.Desk != nil {
			return true
		}
	}
	return false
}

func init() {
	n4("RestoreEveryPrefixMatchesLive", func(t *testing.T) {
		sj := &deskSnapJournal{snaps: map[int]snapshot{}, stores: map[int]*fakeTexts{}}
		r := &deskRig{j: &sj.fakeJournal, texts: newTexts(), gate: &fakeGate{verdict: GateVerdict{Pass: true}}}
		sj.r = r
		m, err := NewDesk(testLimits(), sj, DeskParts{Gate: r.gate, Texts: r.texts})
		if err != nil {
			t.Fatal(err)
		}
		r.m = m
		clock := at(0)
		now := func() time.Time { clock = clock.Add(time.Second); return clock }

		mustSubmit(t, m, "m1", Supervisor(), leadA, now())
		r.send(t, "d1", deskP, 1, leadA, Turn{}, now())
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, now(), "d1")
		mustBegin(t, m, leadA, now())
		r.deliver(t, "m1", now())
		r.mustRelease(t, "d1", "d1r", bind(deskP, 2, leadA, "d1r"), now())
		r.gate.verdict = GateVerdict{Hold: ReasonSessionChanged}
		r.wantHeadHeld(t, leadA, "d1r", ReasonSessionChanged, now())
		r.gate.verdict = GateVerdict{Pass: true}
		if err := m.DropHeld("d1r", deskP, "alice", now()); err != nil {
			t.Fatal(err)
		}
		r.send(t, "d2", deskP, 2, leadB, Turn{}, now())
		r.holdAll(t, deskP, 2, v2(leadB), ReasonLaunchChanged, now(), "d2")
		clock = clock.Add(testLimits().HeldTTL)
		if recs, err := m.Tick(now()); err != nil || len(recs) != 1 {
			t.Fatalf("Tick: %v, %v", recs, err)
		}
		r.send(t, "d3", deskP, 2, leadA, Turn{}, now())
		mustBegin(t, m, leadA, now())
		r.deliver(t, "d3", now())
		r.send(t, "d4", deskP, 2, leadA, Turn{}, now())
		r.texts.m["d4"] = "changed"
		_, err = m.BeginDispatch(leadA, now())
		wantRefusal(t, err, ReasonTextLost)
		r.send(t, "d5", deskP, 2, leadB, Turn{}, now())
		mustBegin(t, m, leadB, now())
		mustFence(t, m, "d5", WrittenUnknown, OutcomeDied, now())
		if _, err := m.Resolve(Resolution{ID: "d5", Decision: DecisionDrop, Operator: "alice"}, now()); err != nil {
			t.Fatal(err)
		}
		sj.snaps[len(sj.recs)] = snap(m)
		sj.stores[len(sj.recs)] = r.texts.copy()

		compared := 0
		for k := 0; k <= len(sj.recs); k++ {
			live, ok := sj.snaps[k]
			if !ok || completionDue(live) {
				continue
			}
			rj := &fakeJournal{}
			got, err := RestoreDesk(testLimits(), rj, sj.recs[:k], DeskParts{Gate: r.gate, Texts: sj.stores[k]}, clock)
			if err != nil {
				t.Fatalf("prefix of %d records: %v", k, err)
			}
			compared++
			if s := snap(got); !reflect.DeepEqual(s, live) || len(rj.recs) != 0 {
				t.Errorf("prefix of %d records:\nrestored %+v\nlive     %+v\nwrote %+v", k, s.View, live.View, rj.recs)
			}
		}
		if compared < 10 {
			t.Fatalf("compared %d prefixes of %d records", compared, len(sj.recs))
		}
	})
}
