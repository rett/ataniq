package command

import (
	"testing"
	"time"
)

func init() {
	// held.show refuses a held send past HeldTTL, as held.release does: the
	// text of a send the Tick is about to resolve is not shown to decide on
	// (N4 section 3.3, Q6).
	n4("HeldTextRefusedAfterHeldTTL", func(t *testing.T) {
		l := testLimits()
		l.QueueTimeLimit = 24 * time.Hour
		h := at(time.Minute)
		for name, restore := range map[string]bool{"tick not yet run": false, "after a restore": true} {
			r := newDeskWith(t, l, &fakeJournal{})
			adm := r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
			r.holdAll(t, deskP, 1, "", ReasonWindowClosed, h, "d1")
			if restore {
				r = r.restore(t, h.Add(l.HeldTTL+time.Hour))
				wantHeldSend(t, r.m, "d1", ReasonWindowClosed)
			}
			text := r.texts.m["d1"]
			rel := Release{ID: "d1", NewID: "d1r", Operator: "alice", Shown: textDigest(text), Binding: bind(deskP, 2, leadA, "d1r")}
			n := len(r.j.recs)

			// One nanosecond before the TTL it still shows.
			if got, err := r.m.HeldText("d1", deskP, h.Add(l.HeldTTL-time.Nanosecond)); err != nil || got != adm.Text {
				t.Fatalf("%s: HeldText before the TTL = %q, %v", name, got, err)
			}
			for _, now := range []time.Time{h.Add(l.HeldTTL), h.Add(l.HeldTTL + 8*time.Hour)} {
				_, err := r.m.HeldText("d1", deskP, now)
				show := wantRefusal(t, err, ReasonWrongState)
				_, err = r.m.ReleaseHeld(rel, now)
				release := wantRefusal(t, err, ReasonWrongState)
				if show.Detail != release.Detail || show.CommandID != release.CommandID {
					t.Fatalf("%s: show says %q, release says %q", name, show.Detail, release.Detail)
				}
				if len(r.j.recs) != n || r.texts.m["d1"] != text {
					t.Fatalf("%s: a refused show changed something", name)
				}
				wantHeldSend(t, r.m, "d1", ReasonWindowClosed)
			}

			// The Tick resolves it and removes the text.
			recs, err := r.m.Tick(h.Add(l.HeldTTL + 8*time.Hour))
			if err != nil || len(recs) != 1 || recs[0].Reason != ReasonHeldExpired {
				t.Fatalf("%s: Tick: %v, %v", name, recs, err)
			}
			if _, ok := r.texts.m["d1"]; ok {
				t.Fatalf("%s: the text of an expired send is kept", name)
			}
		}

		// A drop past the TTL is still allowed: it resolves the send sooner
		// than the Tick would, and delivers nothing.
		r := newDeskWith(t, l, &fakeJournal{})
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, h, "d1")
		if err := r.m.DropHeld("d1", deskP, "alice", h.Add(l.HeldTTL)); err != nil {
			t.Fatal(err)
		}
		if c, _ := r.m.Command("d1"); c.State != StateResolved || c.Reason != ReasonOperatorDrop {
			t.Fatalf("d1 is %s %s", c.State, c.Reason)
		}
		if _, ok := r.texts.m["d1"]; ok {
			t.Fatal("the text of a dropped send is kept")
		}
	})
}
