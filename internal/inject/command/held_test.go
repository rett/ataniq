package command

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/deskcontrol"
)

// nthJournal fails the append numbered failAt (from 1) and keeps the others.
type nthJournal struct {
	*fakeJournal
	n, failAt int
}

func (j *nthJournal) Append(r Record) error {
	j.n++
	if j.n == j.failAt {
		return errDisk
	}
	return j.fakeJournal.Append(r)
}

// newDeskWith is newDesk with other limits and the journal j.
func newDeskWith(t *testing.T, l Limits, j Journal) *deskRig {
	t.Helper()
	r := &deskRig{texts: newTexts(), gate: &fakeGate{verdict: GateVerdict{Pass: true}}}
	switch j := j.(type) {
	case *fakeJournal:
		r.j = j
	case *nthJournal:
		r.j = j.fakeJournal
	}
	m, err := NewDesk(l, j, DeskParts{Gate: r.gate, Texts: r.texts})
	if err != nil {
		t.Fatal(err)
	}
	r.m = m
	return r
}

// holdAll holds the sends of p under epoch for target ("" for all) and
// requires the ids held.
func (r *deskRig) holdAll(t *testing.T, p DeskPrincipal, epoch uint64, target string, reason Reason, now time.Time, want ...string) {
	t.Helper()
	got, err := r.m.HoldSends(p, epoch, target, reason, now)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("HoldSends = %v, %v; want %v", got, err, want)
	}
}

func wantHeldSend(t *testing.T, m *Machine, id string, reason Reason) {
	t.Helper()
	c, _ := m.Command(id)
	if c.State != StateHeld || c.Reason != reason {
		t.Fatalf("%s is %s %s, want held %s", id, c.State, c.Reason, reason)
	}
}

// heldSends are the held sends of a view, by target.
func heldSends(v View) map[string][]HeldSendView {
	out := map[string][]HeldSendView{}
	for _, tv := range v.Targets {
		if len(tv.HeldSends) > 0 {
			out[tv.Target] = tv.HeldSends
		}
	}
	return out
}

func init() {
	n4("WindowCloseHoldsQueued", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadA, Turn{}, at(1))
		r.send(t, "d3", deskP, 1, leadB, Turn{}, at(2))
		r.send(t, "d4", deskP, 2, leadB, Turn{}, at(3))
		r.send(t, "e1", otherP, 1, leadA, Turn{}, at(4))
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(5))
		mustBegin(t, r.m, leadA, at(6))
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(7), "d2", "d3")
		wantHeldSend(t, r.m, "d2", ReasonWindowClosed)
		wantHeldSend(t, r.m, "d3", ReasonWindowClosed)
		for _, id := range []string{"d4", "e1", "m1"} {
			wantState(t, r.m, id, StateQueued)
		}
		wantState(t, r.m, "d1", StateDispatching)
		if !reflect.DeepEqual(ids(r.m, leadA), []string{"d1", "e1", "m1"}) {
			t.Fatalf("queue of lead a: %v", ids(r.m, leadA))
		}
		mustFence(t, r.m, "d1", WrittenPasteAndEnter, OutcomeSubmitted, at(8))
		if err := r.m.ConfirmDelivery("d1", "file:1", at(9)); err != nil {
			t.Fatal(err)
		}
	})

	n4("HeldSendExpires", func(t *testing.T) {
		l := testLimits()
		l.QueueTimeLimit = 24 * time.Hour
		r := newDeskWith(t, l, &fakeJournal{})
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 2, leadB, Turn{}, at(0))
		h := at(time.Minute)
		r.holdAll(t, deskP, 1, "", ReasonConnectionEnded, h, "d1")
		if recs, err := r.m.Tick(h.Add(l.HeldTTL - time.Nanosecond)); err != nil || len(recs) != 0 {
			t.Fatalf("Tick before HeldTTL: %v, %v", recs, err)
		}
		wantHeldSend(t, r.m, "d1", ReasonConnectionEnded)
		recs, err := r.m.Tick(h.Add(l.HeldTTL))
		if err != nil || len(recs) != 1 || recs[0].ID != "d1" || recs[0].Reason != ReasonHeldExpired || recs[0].To != StateResolved {
			t.Fatalf("Tick at HeldTTL: %+v, %v", recs, err)
		}
		if _, ok := r.texts.m["d1"]; ok {
			t.Fatal("the text of an expired send is kept")
		}
		if recs, err := r.m.Tick(h.Add(l.HeldTTL + time.Second)); err != nil || len(recs) != 0 {
			t.Fatalf("Tick after the expiry: %v, %v", recs, err)
		}
		wantState(t, r.m, "d2", StateQueued)
	})

	n4("RestoreKeepsHeld", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadB, Turn{}, at(1))
		h1, h2 := at(time.Minute), at(2*time.Minute)
		r.holdAll(t, deskP, 1, v2(leadA), ReasonWindowClosed, h1, "d1")
		r.holdAll(t, deskP, 1, v2(leadB), ReasonLaunchChanged, h2, "d2")
		n := r.restore(t, at(2*time.Hour))
		if len(n.j.recs) != 0 {
			t.Fatalf("the restore wrote %+v", n.j.recs)
		}
		if got, want := heldSends(n.m.View()), heldSends(r.m.View()); !reflect.DeepEqual(got, want) || len(got) != 2 {
			t.Fatalf("held after the restore %+v, before %+v", got, want)
		}
		ttl := testLimits().HeldTTL
		if recs, _ := n.m.Tick(h1.Add(ttl - time.Nanosecond)); len(recs) != 0 {
			t.Fatalf("expired early: %+v", recs)
		}
		if recs, _ := n.m.Tick(h1.Add(ttl)); len(recs) != 1 || recs[0].ID != "d1" {
			t.Fatalf("expiry of d1: %+v", recs)
		}
		if recs, _ := n.m.Tick(h2.Add(ttl)); len(recs) != 1 || recs[0].ID != "d2" {
			t.Fatalf("expiry of d2: %+v", recs)
		}
	})

	n4("TextLostOnRestore", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadA, Turn{}, at(1))
		r.send(t, "d3", deskP, 1, leadB, Turn{}, at(2))
		r.holdAll(t, deskP, 1, v2(leadA), ReasonWindowRenewed, at(3), "d1", "d2")
		delete(r.texts.m, "d1")
		r.texts.m["d2"] += " and more"
		delete(r.texts.m, "d3")
		n := r.restore(t, at(time.Hour))
		var got []string
		for _, rec := range n.j.recs {
			got = append(got, rec.ID+" "+string(rec.From)+">"+string(rec.To)+" "+string(rec.Reason))
		}
		want := []string{"d3 queued>held daemon-restart", "d1 held>resolved text-lost", "d2 held>resolved text-lost", "d3 held>resolved text-lost"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("restore wrote %q", got)
		}
		for _, id := range []string{"d1", "d2", "d3"} {
			if c, _ := n.m.Command(id); c.State != StateResolved || c.Reason != ReasonTextLost || c.Detail == "" {
				t.Errorf("%s is shown as %+v", id, c)
			}
		}
		if len(n.texts.m) != 0 || len(heldSends(n.m.View())) != 0 {
			t.Fatal("a lost send is kept")
		}
	})

	n4("RestoreHoldsQueuedAsDaemonRestart", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(1))
		r.send(t, "d3", deskP, 1, LeadTarget("c"), Turn{}, at(2))
		mustBegin(t, r.m, LeadTarget("c"), at(3))
		recs := append([]Record(nil), r.j.recs...)
		adm, err := r.m.SubmitDesk(deskMsg("d2", leadB), bind(deskP, 1, leadB, "d2"), at(4))
		if err != nil || adm.ID != "d2" {
			t.Fatal(err)
		}
		recs = append(recs, r.j.recs[len(recs)]) // only its accepted record
		n := &deskRig{j: &fakeJournal{}, texts: r.texts, gate: r.gate}
		m, err := RestoreDesk(testLimits(), n.j, recs, DeskParts{Gate: r.gate, Texts: r.texts}, at(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		wantHeldSend(t, m, "d1", ReasonDaemonRestart)
		wantHeldSend(t, m, "d2", ReasonDaemonRestart)
		if c, _ := m.Command("d3"); c.State != StateUncertain || c.Reason != ReasonHolderDied {
			t.Fatalf("d3 is %s %s", c.State, c.Reason)
		}
		wantState(t, m, "m1", StateQueued)
		if !reflect.DeepEqual(ids(m, leadA), []string{"m1"}) {
			t.Fatalf("queue of lead a: %v", ids(m, leadA))
		}
	})

	n4("DropHeldResolves", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 2, leadA, Turn{}, at(1))
		r.holdAll(t, deskP, 1, "", ReasonWitnessStale, at(2), "d1")
		before, n := snap(r.m), len(r.j.recs)
		for _, c := range []struct {
			id       string
			p        DeskPrincipal
			operator string
			want     Reason
		}{
			{"nope", deskP, "alice", ReasonNoCommand},
			{"d2", deskP, "alice", ReasonWrongState},
			{"d1", otherP, "alice", ReasonNotYours},
			{"d1", deskP, " ", ReasonBadOperator},
		} {
			wantRefusal(t, r.m.DropHeld(c.id, c.p, c.operator, at(3)), c.want)
		}
		sameSnap(t, "refused drops", before, snap(r.m))
		if len(r.j.recs) != n {
			t.Fatal("a refused drop was journaled")
		}
		if err := r.m.DropHeld("d1", deskP, "alice", at(4)); err != nil {
			t.Fatal(err)
		}
		c, _ := r.m.Command("d1")
		if c.State != StateResolved || c.Reason != ReasonOperatorDrop || c.Operator != "alice" || c.EvidenceKind != EvidenceOwnerDecision {
			t.Fatalf("d1 is %+v", c)
		}
		if _, ok := r.texts.m["d1"]; ok {
			t.Fatal("the text of a dropped send is kept")
		}
	})

	n4("HeldTextOnlyToItsPrincipal", func(t *testing.T) {
		r := newDesk(t)
		adm := r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 2, leadA, Turn{}, at(1))
		r.holdAll(t, deskP, 1, "", ReasonTurnMoved, at(2), "d1")
		n := len(r.j.recs)
		if text, err := r.m.HeldText("d1", deskP, at(3)); err != nil || text != adm.Text {
			t.Fatalf("HeldText = %q, %v", text, err)
		}
		_, err := r.m.HeldText("d1", otherP, at(3))
		wantRefusal(t, err, ReasonNotYours)
		_, err = r.m.HeldText("d2", deskP, at(3))
		wantRefusal(t, err, ReasonWrongState)
		r.texts.m["d1"] = "changed"
		_, err = r.m.HeldText("d1", deskP, at(3))
		wantRefusal(t, err, ReasonTextLost)
		if len(r.j.recs) != n {
			t.Fatal("HeldText wrote a record")
		}
		wantHeldSend(t, r.m, "d1", ReasonTurnMoved)
	})

	n4("HeldListHasNoText", func(t *testing.T) {
		r := newDesk(t)
		var texts []string
		for _, id := range []string{"d1", "d2", "d3"} {
			texts = append(texts, r.send(t, id, deskP, 1, leadA, Turn{}, at(0)).Text)
		}
		r.holdAll(t, deskP, 1, "", ReasonConnectionEnded, at(1), "d1", "d2", "d3")
		found := 0
		var walk func(path string, v reflect.Value)
		walk = func(path string, v reflect.Value) {
			switch v.Kind() {
			case reflect.String:
				found++
				for _, text := range texts {
					body := text[strings.Index(text, "\n")+1:]
					if strings.Contains(v.String(), body) {
						t.Errorf("%s holds the text: %q", path, v.String())
					}
				}
			case reflect.Struct:
				for i := 0; i < v.NumField(); i++ {
					walk(path+"."+v.Type().Field(i).Name, v.Field(i))
				}
			case reflect.Pointer, reflect.Interface:
				if !v.IsNil() {
					walk(path, v.Elem())
				}
			case reflect.Slice, reflect.Array:
				for i := 0; i < v.Len(); i++ {
					walk(path, v.Index(i))
				}
			}
		}
		walk("View", reflect.ValueOf(r.m.View()))
		for _, id := range []string{"d1", "d2", "d3"} {
			c, _ := r.m.Command(id)
			walk("Command", reflect.ValueOf(c))
		}
		if hs := heldSends(r.m.View())["lead:a"]; len(hs) != 3 || hs[0].ID != "d1" || hs[2].Size != len(texts[2]) {
			t.Fatalf("held list %+v", hs)
		}
		if found < 30 {
			t.Fatalf("the walk saw %d strings", found)
		}
	})

	n4("HoldSendsMatchesPrincipalEpochTarget", func(t *testing.T) {
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadB, Turn{}, at(1))
		r.holdAll(t, deskP, 1, v2(leadB), ReasonTargetChanged, at(2), "d2")
		wantState(t, r.m, "d1", StateQueued)
		n := len(r.j.recs)
		for _, bad := range []Reason{"nope", ReasonNotIdle, ""} {
			if held, err := r.m.HoldSends(deskP, 1, "", bad, at(3)); err == nil || len(held) != 0 {
				t.Fatalf("HoldSends with %q: %v, %v", bad, held, err)
			}
		}
		if len(r.j.recs) != n {
			t.Fatal("a bad reason was journaled")
		}
		r.holdAll(t, deskP, 1, v2(leadB), ReasonWindowClosed, at(4))
		wantHeldSend(t, r.m, "d2", ReasonTargetChanged)

		nj := &nthJournal{fakeJournal: &fakeJournal{}}
		r = newDeskWith(t, testLimits(), nj)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.send(t, "d2", deskP, 1, leadB, Turn{}, at(1))
		r.send(t, "d3", deskP, 1, leadA, Turn{}, at(2))
		nj.failAt = nj.n + 2
		held, err := r.m.HoldSends(deskP, 1, "", ReasonWindowClosed, at(3))
		wantJournalError(t, err)
		if !reflect.DeepEqual(held, []string{"d1"}) {
			t.Fatalf("held so far %v", held)
		}
		wantState(t, r.m, "d2", StateQueued)
	})

	n4("HoldWordsMatchDeskControl", func(t *testing.T) {
		pairs := map[Reason]deskcontrol.HoldReason{
			ReasonWindowClosed: deskcontrol.HoldWindowClosed, ReasonWindowRenewed: deskcontrol.HoldWindowRenewed,
			ReasonConnectionEnded: deskcontrol.HoldConnectionEnded, ReasonDaemonRestart: deskcontrol.HoldDaemonRestart,
			ReasonTurnMoved: deskcontrol.HoldTurnMoved, ReasonSessionChanged: deskcontrol.HoldSessionChanged,
			ReasonWitnessStale: deskcontrol.HoldWitnessStale, ReasonLaunchChanged: deskcontrol.HoldLaunchChanged,
			ReasonTargetChanged: deskcontrol.HoldTargetChanged,
		}
		if len(pairs) != 9 || len(holdReasons) != 9 {
			t.Fatalf("%d pairs, %d hold reasons", len(pairs), len(holdReasons))
		}
		for ours, theirs := range pairs {
			if string(ours) != string(theirs) || !holdReasons[ours] {
				t.Errorf("%q is not %q", ours, theirs)
			}
		}
		// The composition's adapter is a copy, field for field.
		for _, pair := range [][2]reflect.Type{
			{reflect.TypeOf(GateInput{}), reflect.TypeOf(deskcontrol.DispatchInput{})},
			{reflect.TypeOf(GateVerdict{}), reflect.TypeOf(deskcontrol.DispatchVerdict{})},
		} {
			var a, b []string
			for i := 0; i < pair[0].NumField(); i++ {
				a = append(a, pair[0].Field(i).Name)
			}
			for i := 0; i < pair[1].NumField(); i++ {
				b = append(b, pair[1].Field(i).Name)
			}
			if !reflect.DeepEqual(a, b) {
				t.Errorf("%s has %v, %s has %v", pair[0], a, pair[1], b)
			}
		}
	})
}
