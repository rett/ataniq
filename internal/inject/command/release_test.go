package command

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// release releases the held send id as newID under b, with the text shown.
func (r *deskRig) release(t *testing.T, id, newID string, b DeskBinding, now time.Time) (Admission, error) {
	t.Helper()
	text, err := r.m.HeldText(id, b.Principal, now)
	if err != nil {
		t.Fatalf("HeldText(%s): %v", id, err)
	}
	return r.m.ReleaseHeld(Release{ID: id, NewID: newID, Operator: "alice", Shown: textDigest(text), Binding: b}, now)
}

func (r *deskRig) mustRelease(t *testing.T, id, newID string, b DeskBinding, now time.Time) Admission {
	t.Helper()
	adm, err := r.release(t, id, newID, b, now)
	if err != nil {
		t.Fatalf("ReleaseHeld(%s): %v", id, err)
	}
	return adm
}

// heldDesk is a rig with the desk send d1 of deskP, epoch 1, held for reason.
func heldDesk(t *testing.T, l Limits, body string, reason Reason) *deskRig {
	t.Helper()
	r := newDeskWith(t, l, &fakeJournal{})
	m := deskMsg("d1", leadA)
	if body != "" {
		m.Body = body
	}
	if _, err := r.m.SubmitDesk(m, bind(deskP, 1, leadA, "d1"), at(0)); err != nil {
		t.Fatal(err)
	}
	r.holdAll(t, deskP, 1, "", reason, at(1), "d1")
	return r
}

func init() {
	n4("TurnMovedReleaseSameWindow", func(t *testing.T) {
		r := newDesk(t)
		r.gate.answer = likeDeskControl
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.observe(t, TurnStarted, TurnEnded)
		r.wantHeadHeld(t, leadA, "d1", ReasonTurnMoved, at(1))
		mustSubmit(t, r.m, "m1", Supervisor(), leadA, at(2))
		b := bind(deskP, 1, leadA, "d1r")
		b.ExpectedTurn, _ = r.m.Turn(leadA, launchA)
		adm := r.mustRelease(t, "d1", "d1r", b, at(3))
		if c, _ := r.m.Command("d1r"); c.State != StateQueued || c.Of != "d1" || !reflect.DeepEqual(ids(r.m, leadA), []string{"m1", "d1r"}) {
			t.Fatalf("d1r is %+v in %v", c, ids(r.m, leadA))
		}
		submitted(t, r.m, leadA, at(4))
		if err := r.m.ConfirmDelivery("m1", "file:1", at(5)); err != nil {
			t.Fatal(err)
		}
		if d := mustBegin(t, r.m, leadA, at(6)); d.ID != "d1r" || d.Text != adm.Text {
			t.Fatalf("dispatched %+v", d)
		}
	})

	n4("ReleaseLinksNewID", func(t *testing.T) {
		r := heldDesk(t, testLimits(), "", ReasonWindowClosed)
		n := len(r.j.recs)
		b := bind(deskP, 2, leadA, "d1r")
		b.BoundSession = "9:key-3"
		adm := r.mustRelease(t, "d1", "d1r", b, at(2))
		if len(r.j.recs) != n+1 {
			t.Fatalf("a release wrote %d records", len(r.j.recs)-n)
		}
		rec := r.j.recs[n]
		if rec.Type != RecordHeldRelease || rec.V != 2 || rec.ID != "d1" || rec.Replacement != "d1r" || rec.Desk == nil ||
			rec.Desk.binding() != b || rec.Desk.Digest != textDigest(adm.Text) || rec.Desk.Size != len(adm.Text) || rec.Text != "" {
			t.Fatalf("release record %+v", rec)
		}
		old, _ := r.m.Command("d1")
		nw, _ := r.m.Command("d1r")
		if old.State != StateResolved || old.Reason != ReasonOperatorResend || old.Replacement != "d1r" || old.Operator != "alice" {
			t.Fatalf("held send %+v", old)
		}
		if nw.State != StateQueued || nw.Of != "d1" || nw.Desk == nil || nw.Desk.Binding != b {
			t.Fatalf("new send %+v", nw)
		}
		if adm.Header != HeaderLine("d1r", Daemon(), "send") || adm.Text != RenderText("d1r", Daemon(), "send", "desk body d1") {
			t.Fatalf("admission %+v", adm)
		}
		if _, ok := r.texts.m["d1"]; ok || r.texts.m["d1r"] != adm.Text {
			t.Fatalf("texts %v", r.texts.m)
		}
	})

	n4("WindowEndReleaseNeedsLaterEpoch", func(t *testing.T) {
		for _, reason := range []Reason{ReasonWindowClosed, ReasonWindowRenewed, ReasonConnectionEnded, ReasonDaemonRestart} {
			r := heldDesk(t, testLimits(), "", reason)
			_, err := r.release(t, "d1", "d1r", bind(deskP, 1, leadA, "d1r"), at(2))
			wantRefusal(t, err, ReasonEpochNotLater)
			r.mustRelease(t, "d1", "d1r", bind(deskP, 2, leadA, "d1r"), at(3))
		}
		// Within a window the same window is enough, an earlier one is not.
		r := newDesk(t)
		r.send(t, "d1", deskP, 2, leadA, Turn{}, at(0))
		r.holdAll(t, deskP, 2, "", ReasonWitnessStale, at(1), "d1")
		_, err := r.release(t, "d1", "d1r", bind(deskP, 1, leadA, "d1r"), at(2))
		wantRefusal(t, err, ReasonEpochNotLater)
		r.mustRelease(t, "d1", "d1r", bind(deskP, 2, leadA, "d1r"), at(3))
	})

	n4("LaunchChangedReleaseNeedsNewLaunch", func(t *testing.T) {
		for _, c := range []struct {
			reason    Reason
			bad, good func(*DeskBinding)
		}{
			{ReasonLaunchChanged, func(*DeskBinding) {}, func(b *DeskBinding) { b.Launch = "launch-a-2" }},
			{ReasonSessionChanged, func(b *DeskBinding) { b.Launch = "launch-a-2" }, func(b *DeskBinding) { b.BoundSession = "8:key-2" }},
			{ReasonSessionChanged, func(b *DeskBinding) { b.Target = "t2:other" }, func(*DeskBinding) {}},
		} {
			r := heldDesk(t, testLimits(), "", c.reason)
			b := bind(deskP, 1, leadA, "d1r")
			c.bad(&b)
			_, err := r.release(t, "d1", "d1r", b, at(2))
			wantRefusal(t, err, ReasonBadRelease)
			b = bind(deskP, 1, leadA, "d1r")
			c.good(&b)
			r.mustRelease(t, "d1", "d1r", b, at(3))
		}
	})

	// A desk send is queued in the queue of its Target and the gate is asked
	// about the target of its binding (N4 2.6, 3.3): admission and replay take
	// only a binding whose target v2 names the lead of that queue.
	n4("DeskSendBoundToItsQueuesLead", func(t *testing.T) {
		leadC := LeadTarget("c")
		for name, c := range map[string]struct {
			to     Target
			target string
		}{
			"another project":   {leadA, lead2("b", 1, "b1")},
			"a longer project":  {leadA, lead2("pa", 1, "b1")},
			"the supervisor":    {SupervisorTarget(), lead2("supervisor", 1, "b1")},
			"an opaque target":  {leadA, "t2:lead:a"},
			"bytes after it":    {leadA, lead2("a", 1, "b1") + "x"},
			"the lead of a, to": {leadC, lead2("a", 1, "b1")},
			"generation x":      {leadA, lead2Gen("a", "x", "b1")},
			"generation 01":     {leadA, lead2Gen("a", "01", "b1")},
		} {
			r := newDesk(t)
			b := bind(deskP, 1, leadA, "d1")
			b.Target = c.target
			_, err := r.m.SubmitDesk(deskMsg("d1", c.to), b, at(0))
			ref := wantRefusal(t, err, ReasonBadBinding)
			if len(r.j.recs) != 1 || r.j.recs[0].To != StateRefused || r.j.recs[0].V != formDesk || len(r.texts.m) != 0 {
				t.Errorf("%s: wrote %+v, texts %v", name, r.j.recs, r.texts.m)
			}
			if strings.Contains(ref.Detail, c.target) || !strings.Contains(ref.Detail, "target") {
				t.Errorf("%s: detail %q", name, ref.Detail)
			}
		}
		// Replay refuses a creation record bound to another lead.
		r := newDesk(t)
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		recs := copyRecords(r.j.recs)
		recs[0].Desk.Target = lead2("b", 1, "b1")
		wantDeskRestoreError(t, "a creation bound to another lead", recs, 1)
	})

	// A release keeps the logical lead of the held send (N4 2.6, 3.3): the
	// replacement stays in the queue of the held send's target, so the binding
	// the gate is asked about must name that lead, and the replacement is
	// dispatched to that queue.
	n4("ReleaseKeepsTheLogicalLead", func(t *testing.T) {
		heldAs := func(t *testing.T, reason Reason, target string) *deskRig {
			t.Helper()
			r := newDesk(t)
			b := bind(deskP, 1, leadA, "d1")
			b.Target = target
			if _, err := r.m.SubmitDesk(deskMsg("d1", leadA), b, at(0)); err != nil {
				t.Fatal(err)
			}
			r.holdAll(t, deskP, 1, "", reason, at(1), "d1")
			return r
		}
		release := func(r *deskRig, target, launch string) (Admission, error) {
			b := bind(deskP, 1, leadA, "d1r")
			b.Target, b.Launch = target, launch
			return r.release(t, "d1", "d1r", b, at(2))
		}
		// dispatched begins the dispatch of the replacement and checks that the
		// gate was asked about target and launch and the text goes to leadA.
		dispatched := func(t *testing.T, r *deskRig, target, launch string) {
			t.Helper()
			n := len(r.gate.inputs)
			d := mustBegin(t, r.m, leadA, at(3))
			if d.ID != "d1r" || d.Target != leadA {
				t.Fatalf("dispatched %s to %s", d.ID, d.Target)
			}
			if len(r.gate.inputs) != n+1 || r.gate.inputs[n].Target != target || r.gate.inputs[n].Launch != launch {
				t.Fatalf("the gate was asked %+v, want target %s at %s", r.gate.inputs[n:], target, launch)
			}
			if !leadsQueue(r.gate.inputs[n].Target, d.Target.String()) {
				t.Fatalf("the gate's target %s is not the lead of %s", r.gate.inputs[n].Target, d.Target)
			}
		}
		// Held launch-changed: only the launch may change, never the lead.
		held := lead2("a", 1, "b1")
		r := heldAs(t, ReasonLaunchChanged, held)
		_, err := release(r, lead2("b", 1, "b1"), "launch-b-1")
		wantRefusal(t, err, ReasonBadRelease)
		_, err = release(r, lead2("a", 2, "b2"), "launch-a-2")
		wantRefusal(t, err, ReasonBadRelease)
		wantHeldSend(t, r.m, "d1", ReasonLaunchChanged)
		if _, err := release(r, held, "launch-a-2"); err != nil {
			t.Fatalf("the same lead at another launch: %v", err)
		}
		dispatched(t, r, held, "launch-a-2")
		// Held target-changed: the generation and the binding move, the
		// authority, project and role stay.
		for name, target := range map[string]string{
			"same target":       held,
			"other project":     lead2("b", 2, "b2"),
			"longer project":    lead2("pa", 2, "b2"),
			"other role":        strings.Replace(lead2("a", 2, "b2"), "4:lead", "4:ldr2", 1),
			"opaque target":     "t2:other",
			"empty target":      "",
			"truncated":         lead2("a", 2, "b2")[:len(lead2("a", 2, "b2"))-1],
			"trailing bytes":    lead2("a", 2, "b2") + "x",
			"huge length":       "lead2/99999999999999999999:x",
			"authority changed": strings.Replace(lead2("a", 2, "b2"), "4:auth", "4:oth!", 1),
			// The generation is a decimal uint64 without leading zeroes, as
			// clientapi.DirectoryTarget.ID writes it.
			"generation x":         lead2Gen("a", "x", "b2"),
			"generation empty":     lead2Gen("a", "", "b2"),
			"generation 02":        lead2Gen("a", "02", "b2"),
			"generation +2":        lead2Gen("a", "+2", "b2"),
			"generation -2":        lead2Gen("a", "-2", "b2"),
			"generation 2.0":       lead2Gen("a", "2.0", "b2"),
			"generation over 2^64": lead2Gen("a", "18446744073709551616", "b2"),
		} {
			r := heldAs(t, ReasonTargetChanged, held)
			if _, err := release(r, target, "launch-a-1"); err == nil {
				t.Errorf("%s: the release was taken", name)
			} else if ref := asRefusal(t, err); ref.Reason != ReasonBadRelease && ref.Reason != ReasonBadBinding {
				t.Errorf("%s: refused %s", name, ref.Reason)
			}
			wantHeldSend(t, r.m, "d1", ReasonTargetChanged)
		}
		r = heldAs(t, ReasonTargetChanged, held)
		moved := lead2("a", 2, "b2")
		if _, err := release(r, moved, "launch-a-1"); err != nil {
			t.Fatalf("the same lead under a new ownership: %v", err)
		}
		for _, gen := range []string{"0", "18446744073709551615"} {
			r := heldAs(t, ReasonTargetChanged, held)
			if _, err := release(r, lead2Gen("a", gen, "b2"), "launch-a-1"); err != nil {
				t.Fatalf("generation %s: %v", gen, err)
			}
		}
		dispatched(t, r, moved, "launch-a-1")
		// The replayed replacement is in the same queue under the same binding.
		n := r.restore(t, at(3))
		if c, _ := n.m.Command("d1r"); c.Desk == nil || c.Desk.Binding.Target != moved || !reflect.DeepEqual(ids(n.m, leadA), []string{"d1r"}) {
			t.Fatalf("replayed replacement %+v in %v", c, ids(n.m, leadA))
		}
	})

	// A hold ends HeldTTL after it began (Q6), whether or not a Tick has
	// resolved it yet: a release at or after that time is refused.
	n4("ReleaseRefusedAfterHeldTTL", func(t *testing.T) {
		l := testLimits()
		l.QueueTimeLimit = 24 * time.Hour
		h := at(time.Minute)
		for name, restore := range map[string]bool{"tick not yet run": false, "after a restore": true} {
			r := newDeskWith(t, l, &fakeJournal{})
			r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
			r.holdAll(t, deskP, 1, "", ReasonWindowClosed, h, "d1")
			if restore {
				r = r.restore(t, h.Add(l.HeldTTL+time.Hour))
				wantHeldSend(t, r.m, "d1", ReasonWindowClosed)
			}
			text := r.texts.m["d1"]
			rel := Release{ID: "d1", NewID: "d1r", Operator: "alice", Shown: textDigest(text), Binding: bind(deskP, 2, leadA, "d1r")}
			n := len(r.j.recs)
			for _, at := range []time.Time{h.Add(l.HeldTTL), h.Add(l.HeldTTL + 8*time.Hour)} {
				_, err := r.m.ReleaseHeld(rel, at)
				wantRefusal(t, err, ReasonWrongState)
				if len(r.j.recs) != n || r.texts.m["d1"] != text {
					t.Fatalf("%s: a refused release changed something", name)
				}
				if _, ok := r.m.Command("d1r"); ok {
					t.Fatalf("%s: the replacement exists", name)
				}
			}
			recs, err := r.m.Tick(h.Add(l.HeldTTL + 8*time.Hour))
			if err != nil || len(recs) != 1 || recs[0].Reason != ReasonHeldExpired {
				t.Fatalf("%s: Tick: %v, %v", name, recs, err)
			}
		}
		// One nanosecond before the TTL it still releases.
		r := newDeskWith(t, l, &fakeJournal{})
		r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
		r.holdAll(t, deskP, 1, "", ReasonWindowClosed, h, "d1")
		r.mustRelease(t, "d1", "d1r", bind(deskP, 2, leadA, "d1r"), h.Add(l.HeldTTL-time.Nanosecond))
	})

	n4("ReleaseRefusalsChangeNothing", func(t *testing.T) {
		long := strings.Repeat("x", 4096-len(HeaderLine("d1", Daemon(), "send"))-1)
		full, small := testLimits(), testLimits()
		full.MaxQueueMessages, small.MaxQueueBytes = 1, 100
		for _, c := range []struct {
			name   string
			l      Limits
			body   string
			fill   bool
			mod    func(*Release)
			reason Reason
		}{
			{"no command", testLimits(), "", false, func(rel *Release) { rel.ID = "nope" }, ReasonNoCommand},
			{"queued", testLimits(), "", false, func(rel *Release) { rel.ID = "d2" }, ReasonWrongState},
			{"other principal", testLimits(), "", false, func(rel *Release) { rel.Binding.Principal = otherP }, ReasonNotYours},
			{"no operator", testLimits(), "", false, func(rel *Release) { rel.Operator = "" }, ReasonBadOperator},
			{"bad binding", testLimits(), "", false, func(rel *Release) { rel.Binding.AdmissionID = "x" }, ReasonBadBinding},
			{"text not shown", testLimits(), "", false, func(rel *Release) { rel.Shown = textDigest("other") }, ReasonTextNotShown},
			{"same epoch", testLimits(), "", false, func(rel *Release) { rel.Binding.Epoch = 1 }, ReasonEpochNotLater},
			{"other launch", testLimits(), "", false, func(rel *Release) { rel.Binding.Launch = "launch-a-9" }, ReasonBadRelease},
			{"turn changed", testLimits(), "", false, func(rel *Release) { rel.Binding.ExpectedTurn = Turn{Completed: 3} }, ReasonTurnChanged},
			{"bad new id", testLimits(), "", false, func(rel *Release) { rel.NewID = "Bad id" }, ReasonBadID},
			{"used new id", testLimits(), "", false, func(rel *Release) { rel.NewID = "d2" }, ReasonDuplicateID},
			{"too long", testLimits(), long, false, func(*Release) {}, ReasonTooLong},
			{"queue full", full, "", true, func(*Release) {}, ReasonQueueFull},
			{"queue bytes", small, "", true, func(*Release) {}, ReasonQueueBytes},
		} {
			r := heldDesk(t, c.l, c.body, ReasonWindowClosed)
			if c.fill {
				mustSubmit(t, r.m, "s1", Supervisor(), leadA, at(2))
			} else {
				r.send(t, "d2", deskP, 3, leadB, Turn{}, at(2))
			}
			rel := Release{ID: "d1", NewID: "d1r", Operator: "alice", Shown: textDigest(r.texts.m["d1"]), Binding: bind(deskP, 2, leadA, "d1r")}
			c.mod(&rel)
			before, n, texts := snap(r.m), len(r.j.recs), r.texts.copy().m
			_, err := r.m.ReleaseHeld(rel, at(3))
			if ref := asRefusal(t, err); ref.Reason != c.reason {
				t.Errorf("%s: refused %s (%s)", c.name, ref.Reason, ref.Detail)
			}
			sameSnap(t, c.name, before, snap(r.m))
			if len(r.j.recs) != n || !reflect.DeepEqual(texts, r.texts.m) {
				t.Errorf("%s: the journal or the store changed", c.name)
			}
		}
		// A held text that is missing is lost: one record, and the refusal.
		r := heldDesk(t, testLimits(), "", ReasonWindowClosed)
		delete(r.texts.m, "d1")
		n := len(r.j.recs)
		_, err := r.m.ReleaseHeld(Release{ID: "d1", NewID: "d1r", Operator: "alice", Shown: r.m.cmds["d1"].desk.digest, Binding: bind(deskP, 2, leadA, "d1r")}, at(3))
		wantRefusal(t, err, ReasonTextLost)
		if c, _ := r.m.Command("d1"); len(r.j.recs) != n+1 || c.Reason != ReasonTextLost {
			t.Fatalf("d1 is %+v after %d records", c, len(r.j.recs)-n)
		}
	})

	n4("TextFileRemovedOnResolve", func(t *testing.T) {
		// Each end returns the desk send it ended.
		ends := map[string]func(*testing.T, *deskRig) string{
			"delivered": func(t *testing.T, r *deskRig) string {
				mustBegin(t, r.m, leadA, at(1))
				r.deliver(t, "d1", at(2))
				return "d1"
			},
			"refused not idle": func(t *testing.T, r *deskRig) string {
				if recs, err := r.m.Tick(at(time.Hour)); err != nil || len(recs) != 1 {
					t.Fatalf("Tick: %v, %v", recs, err)
				}
				return "d1"
			},
			"refused text": func(t *testing.T, r *deskRig) string {
				mustBegin(t, r.m, leadA, at(1))
				mustFence(t, r.m, "d1", WrittenNothing, OutcomeRefusedText, at(2))
				return "d1"
			},
			"operator delivered": func(t *testing.T, r *deskRig) string { return r.uncertain(t, DecisionDelivered) },
			"operator drop":      func(t *testing.T, r *deskRig) string { return r.uncertain(t, DecisionDrop) },
			"withdrawn": func(t *testing.T, r *deskRig) string {
				mustSubmit(t, r.m, "m1", Supervisor(), leadB, at(1))
				mustBegin(t, r.m, leadB, at(2))
				mustFence(t, r.m, "m1", WrittenPaste, OutcomeNotSubmitted, at(3))
				if _, err := r.m.Resolve(Resolution{ID: "m1", Decision: DecisionDrop, Operator: "alice"}, at(4)); err != nil {
					t.Fatal(err)
				}
				r.send(t, "d9", deskP, 1, leadB, Turn{}, at(5))
				if err := r.m.ConfirmDelivery("m1", "file:late", at(6)); err != nil {
					t.Fatal(err)
				}
				if err := r.m.Withdraw("d9", "alice", at(7)); err != nil {
					t.Fatal(err)
				}
				return "d9"
			},
			"held drop": func(t *testing.T, r *deskRig) string {
				r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(1), "d1")
				if err := r.m.DropHeld("d1", deskP, "alice", at(2)); err != nil {
					t.Fatal(err)
				}
				return "d1"
			},
			"held expired": func(t *testing.T, r *deskRig) string {
				r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(1), "d1")
				if recs, err := r.m.Tick(at(time.Second + testLimits().HeldTTL)); err != nil || len(recs) != 1 {
					t.Fatalf("Tick: %v, %v", recs, err)
				}
				return "d1"
			},
			"text lost": func(t *testing.T, r *deskRig) string {
				r.texts.m["d1"] += "!"
				_, err := r.m.BeginDispatch(leadA, at(1))
				wantRefusal(t, err, ReasonTextLost)
				return "d1"
			},
			"released": func(t *testing.T, r *deskRig) string {
				r.holdAll(t, deskP, 1, "", ReasonWindowClosed, at(1), "d1")
				r.mustRelease(t, "d1", "d1r", bind(deskP, 2, leadA, "d1r"), at(2))
				if _, ok := r.texts.m["d1r"]; !ok {
					t.Fatal("the new text is not stored")
				}
				return "d1"
			},
		}
		for name, end := range ends {
			r := newDesk(t)
			r.send(t, "d1", deskP, 1, leadA, Turn{}, at(0))
			id := end(t, r)
			if c := r.m.cmds[id]; c.live() {
				t.Errorf("%s: %s is still %s", name, id, c.state)
			}
			if _, ok := r.texts.m[id]; ok {
				t.Errorf("%s: the text of %s is kept", name, id)
			}
		}
	})
}

// uncertain makes d1 uncertain and resolves it with the decision.
func (r *deskRig) uncertain(t *testing.T, d Decision) string {
	t.Helper()
	mustBegin(t, r.m, leadA, at(1))
	mustFence(t, r.m, "d1", WrittenPaste, OutcomeNotSubmitted, at(2))
	if _, err := r.m.Resolve(Resolution{ID: "d1", Decision: d, Operator: "alice"}, at(3)); err != nil {
		t.Fatal(err)
	}
	return "d1"
}
