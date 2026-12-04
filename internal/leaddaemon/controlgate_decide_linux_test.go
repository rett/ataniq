package leaddaemon

import (
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/deskcontrol"
)

// The tests of a start card's commit against the targets of its window.

func init() {
	// A start card rests on the targets its window held when it was
	// raised, not only on the window's epoch: a drop of one of them keeps
	// the epoch, so a drop the service does not withdraw the card for (it
	// lands while the card is being decided, or the service does not hear
	// of it) makes the decision void, and the decider is not called.
	cgCase("StartCardBindsItsTargets", func(t *testing.T) {
		calls := 0
		decider := func(bool, controlcard.Decision, time.Time) error { calls++; return nil }
		// The drop lands after the commit claimed the card and before it
		// reads the window: the service hears of it, but the card is
		// being decided, not waiting.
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
		r.svc.cfg.Desk = &cgDroppingDesk{Desk: r.desk, before: func() {
			r.rows.set("web", "L9")
			r.desk.LaunchChanged("web", "L9")
		}}
		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("a decision whose target was dropped while it was decided: %q", code)
		}
		r.svc.cfg.Desk = r.desk
		if w := r.desk.State(cgOwner).Window; w == nil || w.Epoch != epoch || len(w.Targets) != 1 {
			t.Fatalf("the window after the drop %+v", w)
		}
		if got := r.showState(ref.ID); got != "void" {
			t.Fatalf("the start card is %s", got)
		}
		// The drop the service does not hear of, while the card waits.
		r2 := newCGRig(t)
		r2.seatUp()
		conn2, epoch2 := r2.openWindow(cgOwner, "tools", "web")
		ref2, err := r2.svc.RaiseStart(cgOwner, conn2, epoch2, cgNonce, cgStartBlock(), decider)
		if err != nil {
			t.Fatal(err)
		}
		d2 := r2.digest(ref2.ID)
		ch2, _ := r2.challenge(ref2.ID, d2, "approve")
		r2.mu.Lock()
		r2.fanout = func(deskcontrol.Event) {}
		r2.mu.Unlock()
		r2.desk.OwnershipChanged("web")
		if _, code := r2.decide(ch2.ChallengeID, ref2.ID, d2, "approve", cgSign(t, r2.phone, ch2.Challenge)); code != "approval-void" {
			t.Fatalf("a decision whose target was dropped unheard: %q", code)
		}
		if got := r2.showState(ref2.ID); got != "void" {
			t.Fatalf("the start card is %s", got)
		}
		if calls != 0 {
			t.Fatalf("the decider was called %d times", calls)
		}
		// The window that still holds every target it was raised under:
		// the start is approved, once.
		r3 := newCGRig(t)
		r3.seatUp()
		conn3, epoch3 := r3.openWindow(cgOwner, "tools", "web")
		ref3, err := r3.svc.RaiseStart(cgOwner, conn3, epoch3, cgNonce, cgStartBlock(), decider)
		if err != nil {
			t.Fatal(err)
		}
		if out, code := r3.decideCard(ref3.ID, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		if calls != 1 {
			t.Fatalf("the decider was called %d times", calls)
		}
	})

	// The service's check of the window and the call of the decider are two
	// steps: a renewal that lands between them is not seen by the service,
	// so the decider must recheck the window itself (StartDecider's
	// contract; the start spends its grant through Desk.RecheckStart). A
	// decider that does is called once and its error voids the card. One
	// that does not is approved over a window that is gone, which is the
	// reason for the contract.
	cgCase("StartDeciderRechecks", func(t *testing.T) {
		run := func(t *testing.T, rechecks bool) (calls, recorded int, code, state string) {
			r := newCGRig(t)
			r.seatUp()
			conn, epoch := r.openWindow(cgOwner, "tools", "web")
			decider := func(bool, controlcard.Decision, time.Time) error {
				calls++
				if rechecks {
					if w := r.desk.State(cgOwner).Window; w == nil || w.Epoch != epoch {
						return deskcontrol.ErrNoWindow
					}
				}
				recorded++
				return nil
			}
			ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), decider)
			if err != nil {
				t.Fatal(err)
			}
			d := r.digest(ref.ID)
			ch, c := r.challenge(ref.ID, d, "approve")
			if c != "" {
				t.Fatal(c)
			}
			// The renewal lands after apply's read of the window.
			renew := func() {
				info, err := r.desk.RenewRequest(cgOwner, conn, deskcontrol.RenewRequest{Nonce: cgNonce})
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := r.desk.Decide(info.ID, true); err != nil {
					t.Error(err)
				}
			}
			r.svc.cfg.Desk = &cgRenewingDesk{Desk: r.desk, before: renew}
			_, code = r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge))
			r.svc.cfg.Desk = r.desk
			if w := r.desk.State(cgOwner).Window; w == nil || w.Epoch == epoch {
				t.Fatalf("the window was not renewed: %+v", w)
			}
			return calls, recorded, code, r.showState(ref.ID)
		}
		calls, recorded, code, state := run(t, true)
		if calls != 1 || recorded != 0 || code != "approval-void" || state != "void" {
			t.Fatalf("a decider that rechecks: called %d, recorded %d, %q, card %s", calls, recorded, code, state)
		}
		calls, recorded, code, state = run(t, false)
		if calls != 1 || recorded != 1 || code != "" || state != "approved" {
			t.Fatalf("a decider that does not recheck: called %d, recorded %d, %q, card %s", calls, recorded, code, state)
		}
	})
}

// cgDroppingDesk is the desk with a call of before once, at its first read of
// a state, before the read.
type cgDroppingDesk struct {
	*deskcontrol.Desk
	before func()
}

func (d *cgDroppingDesk) State(p deskcontrol.Principal) deskcontrol.State {
	if f := d.before; f != nil {
		d.before = nil
		f()
	}
	return d.Desk.State(p)
}
