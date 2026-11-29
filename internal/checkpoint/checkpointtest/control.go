package checkpointtest

import (
	"testing"

	cp "ataniq/internal/checkpoint"
)

// RunOwnerControl qualifies that the owner's reclaim controls, policy-set and
// reclaim-ack, keep their own revision and receipt chain and never move the
// slot's State. A running home proves its place with State.Revision and
// State.LastReceiptDigest, and an owner operation that changed either would
// stop the home's next advance (a lost fence). Every case here has the home
// advance from the state it read before the owner acted.
func RunOwnerControl(t *testing.T, factory Factory) {
	t.Run("PolicyThenAdvance", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		s.setNotice(true)
		on := s.policy(h, "on", true)
		if on.Position.Revision != 1 || on.PredecessorDigest != "" || on.AutoReclaim != true {
			t.Fatalf("first control receipt: %+v", on)
		}
		if got := s.current(h, "after policy"); got != st {
			t.Fatalf("policy-set changed the slot state: %+v -> %+v", st, got)
		}
		r, err := h.c.Advance(s.ctx, advanceFrom(st, "after policy on"))
		check(t, err)
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if a.State.Head.Sequence != st.Head.Sequence+1 || a.State.Revision != st.Revision+1 || a.PredecessorDigest != st.LastReceiptDigest {
			t.Fatalf("advance after policy-set: %+v from %+v", a, st)
		}
		// Turning it off leaves the state the home now holds as it is too.
		s.policy(h, "off", false)
		if got := s.current(h, "after off"); got != a.State {
			t.Fatal("policy off changed the slot state")
		}
		_, err = h.c.Advance(s.ctx, advanceFrom(a.State, "after policy off"))
		check(t, err)
	})
	t.Run("AckThenAdvance", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		if info := s.status(h, "held"); !info.Hold || info.SinceAck != 1 {
			t.Fatalf("after reclaim: %+v", info)
		}
		ack := s.ack(h, "ack")
		if ack.Hold || ack.SinceAck != 0 {
			t.Fatalf("acknowledgement receipt: %+v", ack)
		}
		if got := s.current(h, "after ack"); got != b.State {
			t.Fatalf("reclaim-ack changed the slot state: %+v -> %+v", b.State, got)
		}
		// The home that holds b.State advances from it; nothing moved under it.
		r, err := second.c.Advance(s.ctx, advanceFrom(b.State, "after ack"))
		check(t, err)
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		if a.State.Head.Sequence != b.State.Head.Sequence+1 || a.PredecessorDigest != b.State.LastReceiptDigest {
			t.Fatalf("advance after reclaim-ack: %+v", a)
		}
		// An acknowledgement with nothing to acknowledge also leaves it alone.
		s.ack(h, "second ack")
		_, err = second.c.Advance(s.ctx, advanceFrom(a.State, "after second ack"))
		check(t, err)
	})
	t.Run("OlderHomePolicyThenAdvance", func(t *testing.T) {
		s := startSessions(t, factory)
		h := s.home(t, "west", "s", "one", true)
		st := s.fixture.claim(t, h, s.enroll(t, h), "claim")
		// The stand-in for a home built before the reclaim operations: it holds
		// nothing but the older client capabilities and claims in the older form.
		h.c = struct{ cp.Client }{h.c}
		s.setNotice(true)
		s.policy(h, "on", true)
		r, err := h.c.Advance(s.ctx, advanceFrom(st, "old home after policy"))
		check(t, err)
		a, err := cp.VerifyReceipt(s.pin, r)
		check(t, err)
		s.ack(h, "ack")
		if got := s.current(h, "after ack"); got != a.State {
			t.Fatal("the owner's controls changed an older home's state")
		}
		_, err = h.c.Advance(s.ctx, advanceFrom(a.State, "old home after ack"))
		check(t, err)
		// The read an older home uses does not mention the controls.
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("old read")}
		v, err := h.c.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
	})
	t.Run("ChainAndRetry", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		s.setNotice(true)
		if p := s.status(h, "start").Position(h.slot); p.Revision != 0 || p.LastReceiptDigest != "" {
			t.Fatalf("a fresh slot's control position: %+v", p)
		}
		q := cp.PolicySet{ControlMutation: s.control(h, "on"), AutoReclaim: true}
		r0, err := s.Slots.SetPolicy(s.ctx, q)
		check(t, err)
		first := s.ownerControl(h, q, r0, "policy-set")
		// An exact retry returns the original receipt.
		again, err := s.Slots.SetPolicy(s.ctx, q)
		check(t, err)
		if cp.ReceiptDigest(again) != cp.ReceiptDigest(r0) {
			t.Fatal("retry returned another receipt")
		}
		// The same ID with other content is a conflict.
		_, err = s.Slots.SetPolicy(s.ctx, cp.PolicySet{ControlMutation: q.ControlMutation, AutoReclaim: false})
		wantReason(t, err, cp.ErrStale, cp.MutationConflict)
		// The next operation names the receipt of the first.
		second := s.ack(h, "ack")
		if second.Position.Revision != 2 || second.PredecessorDigest != first.Position.LastReceiptDigest {
			t.Fatalf("the chain broke: %+v after %+v", second, first)
		}
		// The first can no longer return success, and a position that is not
		// the current one is refused.
		_, err = s.Slots.SetPolicy(s.ctx, q)
		wantReason(t, err, cp.ErrStale, cp.Superseded)
		old := cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: id("late"), Expected: first.Position}, Seen: s.status(h, "late").Seen()}
		_, err = s.Slots.AckReclaim(s.ctx, old)
		wantReason(t, err, cp.ErrStale, cp.PredecessorMismatch)
		// None of it touched the slot's State chain.
		if got := s.current(h, "end"); got != st {
			t.Fatalf("the control chain moved the slot state: %+v -> %+v", st, got)
		}
	})
	// A reclaim does not move the control position, so the acknowledgement is
	// bound to the reclaims the owner saw: their count since the last
	// acknowledgement and the digest of the latest one. The next cases hold the
	// witness to it and the receipt to recording it.
	t.Run("AckRefusedWhenReclaimLands", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		seen := s.ackOf(h, "ack of one")
		// Another reclaim lands between the owner's read and the acknowledgement.
		s.lapse()
		third := s.next(h, "third")
		c, _ := s.reclaimOK(third, b.State, "reclaim again", reclaimOpts{counter: 2, boot: "boot-A", class: cp.ClassRestart, head: launch(6)})
		if now := s.status(h, "after second reclaim"); now.Position(h.slot) != seen.Expected || now.SinceAck != 2 || now.LastDigest == seen.Seen.Digest {
			t.Fatalf("a reclaim moved the control position or kept the digest: %+v", now)
		}
		_, err := s.Slots.AckReclaim(s.ctx, seen)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		// The refusal changed nothing: the hold stays, and so does the chain.
		if info := s.status(h, "after refusal"); !info.Hold || info.SinceAck != 2 || info.Position(h.slot) != seen.Expected {
			t.Fatalf("a refused acknowledgement changed the slot: %+v", info)
		}
		_, err = third.c.Advance(s.ctx, advanceFrom(c.State, "still held"))
		wantReason(t, err, cp.ErrRefused, cp.HoldUnacknowledged)
		// Only a count with the right digest is accepted too: both must match.
		wrong := s.ackOf(h, "ack wrong digest")
		wrong.Seen.Digest = seen.Seen.Digest
		_, err = s.Slots.AckReclaim(s.ctx, wrong)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		wrong = s.ackOf(h, "ack wrong count")
		wrong.Seen.Count = 1
		_, err = s.Slots.AckReclaim(s.ctx, wrong)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		// Read again, the owner's acknowledgement covers both reclaims.
		q := s.ackOf(h, "ack of two")
		if q.Seen.Count != 2 {
			t.Fatalf("status after both reclaims: %+v", q.Seen)
		}
		r, err := s.Slots.AckReclaim(s.ctx, q)
		check(t, err)
		s.ownerControl(h, q, r, "reclaim-ack")
		_, err = third.c.Advance(s.ctx, advanceFrom(c.State, "released"))
		check(t, err)
	})
	t.Run("AckRefusedWhenClaimAfterYieldLands", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		seen := s.ackOf(h, "ack of one")
		// A yield and a claim after it keep the count and change the digest.
		y, err := sc(t, second).Yield(s.ctx, cp.Yield{Mutation: mutation(b.State, "yield"), Launch: launch(5)})
		check(t, err)
		ya, err := cp.VerifyReceipt(s.pin, y)
		check(t, err)
		third := s.next(h, "third")
		s.claim(third, ya.State, "claim third", "boot-B", launch(5))
		if now := s.status(h, "after claim"); now.SinceAck != seen.Seen.Count || now.LastDigest == seen.Seen.Digest {
			t.Fatalf("a claim after a yield left the digest: %+v", now)
		}
		_, err = s.Slots.AckReclaim(s.ctx, seen)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		if info := s.status(h, "after refusal"); !info.Hold {
			t.Fatal("a refused acknowledgement lifted the hold")
		}
	})
	t.Run("AckAcceptedWhenUnchanged", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		// Nothing to acknowledge: the empty reading is accepted as it stands.
		empty := s.ack(h, "ack of none")
		if empty.Covered != (cp.ReclaimsSeen{}) {
			t.Fatalf("an empty acknowledgement covered %+v", empty.Covered)
		}
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		// Other control operations in between move the position, not the reclaims.
		s.policy(h, "policy", false)
		q := s.ackOf(h, "ack")
		r, err := s.Slots.AckReclaim(s.ctx, q)
		check(t, err)
		s.ownerControl(h, q, r, "reclaim-ack")
		if info := s.status(h, "after"); info.Hold || info.SinceAck != 0 || info.LastDigest != q.Seen.Digest {
			t.Fatalf("after an acknowledgement of unchanged reclaims: %+v", info)
		}
		_, err = second.c.Advance(s.ctx, advanceFrom(b.State, "released"))
		check(t, err)
	})
	t.Run("ReceiptCarriesCovered", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		_, rc := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		recorded := cp.ReceiptDigest(rc)
		q := s.ackOf(h, "ack")
		if q.Seen.Count != 1 || q.Seen.Digest != recorded {
			t.Fatalf("status shows %+v, the reclaim receipt is %s", q.Seen, recorded)
		}
		r, err := s.Slots.AckReclaim(s.ctx, q)
		check(t, err)
		got := s.ownerControl(h, q, r, "reclaim-ack")
		if got.Covered != q.Seen || got.Covered.Count != 1 || got.Covered.Digest != recorded {
			t.Fatalf("the receipt covers %+v, the owner saw %+v", got.Covered, q.Seen)
		}
		// The signed receipt names the reclaims it covered: it matches no
		// acknowledgement that names others.
		wid, err := cp.KeyID(s.pin)
		check(t, err)
		other := q
		other.Seen.Count = 2
		body, err := other.Body(wid)
		check(t, err)
		if cp.MatchReceipt(s.pin, s.current(h, "epoch").Epoch, "reclaim-ack", body, r) == nil {
			t.Fatal("the receipt matched an acknowledgement of other reclaims")
		}
		// A policy-set receipt covers nothing.
		if p := s.policy(h, "policy", false); p.Covered != (cp.ReclaimsSeen{}) {
			t.Fatalf("a policy-set receipt covers %+v", p.Covered)
		}
	})
	t.Run("ReplayOfOldAckRefused", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(true)
		s.lapse()
		second := s.next(h, "second")
		b, _ := s.reclaimOK(second, st, "reclaim", reclaimOpts{counter: 1, boot: "boot-A", class: cp.ClassRestart, head: launch(5)})
		old := s.ackOf(h, "ack")
		r0, err := s.Slots.AckReclaim(s.ctx, old)
		check(t, err)
		s.ownerControl(h, old, r0, "reclaim-ack")
		// The same acknowledgement made again: the count is spent.
		again := old
		again.ID, again.Expected = id("ack again"), s.status(h, "now").Position(h.slot)
		_, err = s.Slots.AckReclaim(s.ctx, again)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		// A later reclaim lands. A replay of the old acknowledgement, with the
		// current position under a new ID, must not lift its hold.
		s.lapse()
		third := s.next(h, "third")
		c, _ := s.reclaimOK(third, b.State, "reclaim again", reclaimOpts{counter: 2, boot: "boot-A", class: cp.ClassRestart, head: launch(6)})
		replay := old
		replay.ID, replay.Expected = id("ack replay"), s.status(h, "after").Position(h.slot)
		_, err = s.Slots.AckReclaim(s.ctx, replay)
		wantReason(t, err, cp.ErrStale, cp.ReclaimsChanged)
		// The exact old request returns its own receipt and changes nothing.
		r1, err := s.Slots.AckReclaim(s.ctx, old)
		check(t, err)
		if cp.ReceiptDigest(r1) != cp.ReceiptDigest(r0) {
			t.Fatal("a retry returned another receipt")
		}
		if info := s.status(h, "after replay"); !info.Hold || info.SinceAck != 1 {
			t.Fatalf("a replayed acknowledgement lifted the hold of a later reclaim: %+v", info)
		}
		_, err = third.c.Advance(s.ctx, advanceFrom(c.State, "held"))
		wantReason(t, err, cp.ErrRefused, cp.HoldUnacknowledged)
		// Once another control operation follows, it cannot return success at all.
		s.policy(h, "policy", false)
		_, err = s.Slots.AckReclaim(s.ctx, old)
		wantReason(t, err, cp.ErrStale, cp.Superseded)
	})
	t.Run("OwnReceiptsOnly", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		s.setNotice(true)
		a := s.policy(h, "on", true)
		// A control receipt is not a receipt of the slot's State chain: a read
		// that asks for it has no prior to show, and a State operation cannot
		// reuse its ID.
		q := cp.ReadRequest{Slot: h.slot, Challenge: id("read control receipt"), ReceiptID: a.ID}
		v, err := s.Admin.Read(s.ctx, q)
		check(t, err)
		check(t, cp.VerifyView(s.pin, q, v))
		if v.Prior != nil || v.Current != st {
			t.Fatalf("a read of a control receipt: %+v", v)
		}
		_, err = h.c.Advance(s.ctx, cp.Advance{Mutation: cp.Mutation{ID: a.ID, Expected: st}, Next: advanceFrom(st, "reuse").Next})
		wantReason(t, err, cp.ErrStale, cp.MutationConflict)
		if s.current(h, "unchanged") != st {
			t.Fatal("a refused advance changed the slot")
		}
		// A control operation cannot reuse the ID of a State operation either.
		_, err = h.c.Advance(s.ctx, advanceFrom(st, "work"))
		check(t, err)
		info := s.status(h, "pos")
		_, err = s.Slots.AckReclaim(s.ctx, cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: id("work"), Expected: info.Position(h.slot)}, Seen: info.Seen()})
		wantReason(t, err, cp.ErrStale, cp.MutationConflict)
	})
}

// RunOwnerControlRestart qualifies that the control chain survives a witness
// restart: an adapter that can restart its witness runs it.
func RunOwnerControlRestart(t *testing.T, factory Factory) {
	t.Run("SurvivesWitnessRestart", func(t *testing.T) {
		s := startSessions(t, factory)
		h, st := s.ready(false)
		s.setNotice(true)
		a := s.policy(h, "on", true)
		s.restart()
		h = s.reconnect(t, h, h.session)
		info := s.status(h, "after restart")
		if info.Position(h.slot) != a.Position || !info.AutoReclaim {
			t.Fatalf("the controls after a restart: %+v, want %+v", info, a.Position)
		}
		if got := s.current(h, "state after restart"); got != st {
			t.Fatal("a restart changed the slot state")
		}
		b := s.ack(h, "ack after restart")
		if b.PredecessorDigest != a.Position.LastReceiptDigest || b.Position.Revision != 2 {
			t.Fatalf("the chain after a restart: %+v", b)
		}
		_, err := h.c.Advance(s.ctx, advanceFrom(st, "after restart"))
		check(t, err)
	})
}
