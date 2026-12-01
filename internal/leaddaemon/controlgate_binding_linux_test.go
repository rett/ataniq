package leaddaemon

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/deskcontrol"
)

// The tests of a card's binding to what its decision commits: what the card
// shows is what the desk installs, at the window, the lock and the epoch the
// card was raised under, and nothing a caller holds can change it after.

func init() {
	// A raise takes the card's values from the desk's own pending request,
	// never from the copy it is handed: a copy with fewer operations or
	// targets than the request shows on the card what the desk will
	// install.
	cgCase("RaiseTakesTheDesksRequest", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		info, err := r.desk.Request(cgOwner, conn, deskcontrol.WindowRequest{
			Targets: []deskcontrol.TargetRef{{Target: "tools", Launch: "L1"}, {Target: "web", Launch: "L2"}},
			Ops:     []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpStart}, Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		narrow := info
		narrow.Ops = []deskcontrol.Op{deskcontrol.OpStop}
		narrow.Targets = info.Targets[:1]
		ref, err := r.svc.RaiseRequest(narrow)
		if err != nil {
			t.Fatal(err)
		}
		shown, code := r.show(ref.ID)
		if code != "" {
			t.Fatal(code)
		}
		card, err := controlcard.Decode(shown.Card)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(card.Window.Ops, []string{"stop", "start"}) || len(card.Window.Targets) != 2 {
			t.Fatalf("the card shows %q over %d targets; the request asks for %q over %d", card.Window.Ops, len(card.Window.Targets), info.Ops, len(info.Targets))
		}
		if out, code := r.decideCard(ref.ID, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		w := r.desk.State(cgOwner).Window
		if w == nil || !slices.Equal(w.Ops, info.Ops) || len(w.Targets) != 2 {
			t.Fatalf("the window %+v", w)
		}
	})

	// A start card rests on its window's epoch: a renewal that replaces the
	// window, or a drop of a target of the window, withdraws it, and a
	// decision whose commit finds the window at another epoch is void. In
	// none of them is the decider called.
	cgCase("StartCardEndsWithItsEpoch", func(t *testing.T) {
		calls := 0
		decider := func(bool, controlcard.Decision) error { calls++; return nil }
		// The renewal, heard.
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools", "web")
		ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), decider)
		if err != nil {
			t.Fatal(err)
		}
		d := r.digest(ref.ID)
		ch, code := r.challenge(ref.ID, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		renew, err := r.desk.RenewRequest(cgOwner, conn, deskcontrol.RenewRequest{Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.desk.Decide(renew.ID, true); err != nil {
			t.Fatal(err)
		}
		if got := r.showState(ref.ID); got != "withdrawn" {
			t.Fatalf("after the renewal the start card is %s", got)
		}
		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("a decision after the renewal: %s", code)
		}
		// The drop of another target of the window.
		ref, err = r.svc.RaiseStart(cgOwner, conn, r.desk.State(cgOwner).Window.Epoch, cgNonce, cgStartBlock(), decider)
		if err != nil {
			t.Fatal(err)
		}
		r.rows.set("web", "L9")
		r.desk.LaunchChanged("web", "L9")
		if w := r.desk.State(cgOwner).Window; w == nil || len(w.Targets) != 1 {
			t.Fatalf("the window after the drop %+v", w)
		}
		if got := r.showState(ref.ID); got != "withdrawn" {
			t.Fatalf("after the drop the start card is %s", got)
		}
		// The renewal, unheard by the service: the commit finds the window
		// at another epoch.
		r2 := newCGRig(t)
		r2.seatUp()
		conn2, epoch2 := r2.openWindow(cgOwner, "tools")
		ref2, err := r2.svc.RaiseStart(cgOwner, conn2, epoch2, cgNonce, cgStartBlock(), decider)
		if err != nil {
			t.Fatal(err)
		}
		d2 := r2.digest(ref2.ID)
		ch2, _ := r2.challenge(ref2.ID, d2, "approve")
		r2.mu.Lock()
		r2.fanout = func(deskcontrol.Event) {}
		r2.mu.Unlock()
		renew2, err := r2.desk.RenewRequest(cgOwner, conn2, deskcontrol.RenewRequest{Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r2.desk.Decide(renew2.ID, true); err != nil {
			t.Fatal(err)
		}
		if _, code := r2.decide(ch2.ChallengeID, ref2.ID, d2, "approve", cgSign(t, r2.phone, ch2.Challenge)); code != "approval-void" {
			t.Fatalf("a decision whose window was renewed unheard: %s", code)
		}
		if got := r2.showState(ref2.ID); got != "void" {
			t.Fatalf("the start card is %s", got)
		}
		if calls != 0 {
			t.Fatalf("the decider was called %d times", calls)
		}
	})

	// A start card holds its own copy of what it was raised with: a change
	// of the caller's supersedes after the raise changes neither the card
	// shown nor the digest the decider receives, which is the digest the
	// seat signed.
	cgCase("StartCardOwnsItsValues", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools")
		sup := &controlcard.Supersedes{RoleEpoch: "11", Intent: strings.Repeat("a3", 16), Outcome: "stopped"}
		start := cgStartBlock()
		start.Supersedes = sup
		var got []controlcard.Decision
		ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, start, func(_ bool, d controlcard.Decision) error {
			got = append(got, d)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		d := r.digest(ref.ID)
		ch, code := r.challenge(ref.ID, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		*sup = controlcard.Supersedes{RoleEpoch: "10", Intent: strings.Repeat("7c", 16), Outcome: "failed"}
		if again := r.digest(ref.ID); again != d {
			t.Fatalf("the shown digest moved from %s to %s", d, again)
		}
		if out, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		if len(got) != 1 || got[0].CardSHA256 != d {
			t.Fatalf("the decider got %+v; the seat signed %s", got, d)
		}
	})

	// An unlock card lifts the lock it was raised for and no later one: a
	// lock lifted another way and set again before the decision commits
	// (the service not hearing of either in time) makes the approval void,
	// and the desk stays locked.
	cgCase("UnlockCardLiftsItsOwnLock", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		if _, code := r.act(ownerwire.ControlActLock, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatal(code)
		}
		d := r.digest(id)
		ch, code := r.challenge(id, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		r.mu.Lock()
		r.fanout = func(deskcontrol.Event) {}
		r.mu.Unlock()
		if err := r.desk.Unlock(cgOwner); err != nil {
			t.Fatal(err)
		}
		if err := r.desk.LockFromSeat(cgOwner); err != nil {
			t.Fatal(err)
		}
		if _, code := r.decide(ch.ChallengeID, id, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("an approval of an earlier lock: %s", code)
		}
		if st := r.desk.State(cgOwner); !st.Locked {
			t.Fatalf("the later lock was lifted: %+v", st)
		}
		if got := r.showState(id); got != "void" {
			t.Fatalf("the unlock card is %s", got)
		}
	})
}
