package checkpoint

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"math"
	"slices"
)

var (
	_ SessionClient      = (*client)(nil)
	_ SessionReader      = (*Memory)(nil)
	_ SlotAdministration = admin{}
)

func (c *client) Yield(ctx context.Context, q Yield) (Receipt, error) {
	return c.mutateOp(ctx, "yield", q.Mutation, q)
}
func (c *client) Reclaim(ctx context.Context, q Reclaim) (Receipt, error) {
	if !bytes.Equal(q.NewSessionPublicKey, c.session.public) {
		return Receipt{}, &Reason{Kind: InvalidRequest}
	}
	return c.mutateOp(ctx, "reclaim", q.Mutation, q)
}
func (c *client) mutateOp(ctx context.Context, op string, m Mutation, q Intent) (Receipt, error) {
	b, err := q.Body("")
	if err != nil {
		return Receipt{}, err
	}
	return c.mutate(ctx, op, m, b)
}

// SessionRead signs the request with this handle's session key. It renews the
// lease only if that key is the slot's current session.
func (c *client) SessionRead(ctx context.Context, q ReadRequest) (View, error) {
	if q.Slot != c.slot {
		return View{}, &Reason{Kind: Unauthorized}
	}
	v, err := c.w.SessionReadHome(ctx, q, c.home.public, c.session.public)
	if err != nil && err != ErrUnavailable {
		return View{}, err
	}
	if _, verifyErr := VerifySlotView(c.witnessPin, OpSessionRead, q, v); verifyErr != nil && verifyErr != ErrUnavailable {
		return View{}, verifyErr
	}
	return v, err
}

// SessionReadHome answers a session-read for an already authenticated home
// and session key.
func (w *Memory) SessionReadHome(ctx context.Context, q ReadRequest, home, session ed25519.PublicKey) (View, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil {
		return View{}, ErrUnavailable
	}
	e, err := w.authorized(q.Slot, home, false)
	if err != nil {
		return View{}, err
	}
	id, err := KeyID(session)
	if err != nil {
		return View{}, err
	}
	// A session-signed read renews the lease, and only the current session's.
	renewed := !w.inhibited && e.state.Status == Active && len(e.session) != 0 && bytes.Equal(e.session, session)
	if renewed {
		e.ctl.Touch(w.now())
	}
	return w.slotView(OpSessionRead, q, e, id, renewed)
}

func (w *Memory) slotView(op string, q ReadRequest, e *enrollment, session string, renewed bool) (View, error) {
	guard := "ready"
	if w.inhibited {
		guard = "inhibited"
	}
	v := View{Current: e.state}
	b, err := EncodeSlotView(SlotViewInput{Operation: op, KeyID: w.keyID, Challenge: q.Challenge, Guard: guard, Current: e.state,
		Session: session, Renewed: renewed, Remaining: e.ctl.Remaining(w.now(), w.started), NoticeReady: w.noticeReady, Control: e.ctl})
	if err != nil {
		return View{}, err
	}
	sig, err := w.key.sign(b)
	if err != nil {
		return View{}, err
	}
	v.Fresh = Receipt{b, sig}
	if _, err := VerifySlotView(w.key.public, op, q, v); err == ErrUnavailable {
		return v, err
	} else if err != nil {
		return View{}, err
	}
	return v, nil
}

func (a admin) SlotStatus(ctx context.Context, q ReadRequest) (View, error) {
	w := a.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if ctx.Err() != nil {
		return View{}, ErrUnavailable
	}
	if !q.Slot.valid() || q.Slot.Witness != w.witness || q.Challenge == (ID{}) {
		return View{}, &Reason{Kind: InvalidRequest}
	}
	e := w.slots[q.Slot]
	if e == nil {
		return View{}, &Reason{Kind: NotEnrolled}
	}
	return w.slotView(OpSlotStatus, q, e, "", false)
}

func (a admin) SetPolicy(ctx context.Context, q PolicySet) (Receipt, error) {
	return a.control(ctx, "policy-set", q.ControlMutation, q, func() error {
		if q.AutoReclaim && !a.w.noticeReady {
			return &Reason{Kind: NoticeNotReady}
		}
		return nil
	})
}
func (a admin) AckReclaim(ctx context.Context, q ReclaimAck) (Receipt, error) {
	return a.control(ctx, "reclaim-ack", q.ControlMutation, q, nil)
}

// control commits an owner control operation on the slot's own control chain.
// It changes nothing in the slot's State, so a running home's compare-and-swap
// proof stays valid.
func (a admin) control(ctx context.Context, op string, m ControlMutation, q Intent, check func() error) (Receipt, error) {
	w := a.w
	w.mu.Lock()
	defer w.mu.Unlock()
	e := w.slots[m.Expected.Slot]
	if e == nil {
		return Receipt{}, &Reason{Kind: NotEnrolled}
	}
	b, err := q.Body(w.keyID)
	if err != nil {
		return Receipt{}, err
	}
	if saved, ok := e.history[m.ID]; ok {
		if !saved.control || !bytes.Equal(saved.request, b) {
			return Receipt{}, &Reason{Kind: MutationConflict}
		}
		if ReceiptDigest(saved.receipt) != e.ctl.Digest {
			return Receipt{}, &Reason{Kind: Superseded}
		}
		return cloneReceipt(saved.receipt), nil
	}
	if err := w.available(ctx); err != nil {
		return Receipt{}, err
	}
	if e.state.Status == Retired {
		return Receipt{}, ErrRetired
	}
	if err := e.ctl.CheckControl(m.Expected); err != nil {
		return Receipt{}, err
	}
	if v, ok := q.(ReclaimAck); ok {
		if err := e.ctl.CheckAck(v); err != nil {
			return Receipt{}, err
		}
	}
	if check != nil {
		if err := check(); err != nil {
			return Receipt{}, err
		}
	}
	if w.fenced[m.Expected.Slot][m.ID] {
		return Receipt{}, ErrNotApplied
	}
	if w.receiptLimit != 0 && w.receiptCount >= w.receiptLimit {
		return Receipt{}, ErrCapacity
	}
	if w.receiptCount >= math.MaxUint64-1 {
		return Receipt{}, &Reason{Kind: CounterExhausted}
	}
	auto, hold, since := e.ctl.Outcome(q)
	in := ControlAckInput{Operation: op, KeyID: w.keyID, ID: m.ID, RequestDigest: RequestDigest(b), Slot: m.Expected.Slot,
		Epoch: e.state.Epoch, JournalSequence: w.receiptCount + 2, Revision: e.ctl.Rev + 1, PredecessorDigest: e.ctl.Digest,
		AutoReclaim: auto, Hold: hold, SinceAck: since}
	if v, ok := q.(ReclaimAck); ok {
		in.Covered = &v.Seen
	}
	ack, err := EncodeControlAck(in)
	if err != nil {
		return Receipt{}, err
	}
	sig, err := w.key.sign(ack)
	if err != nil {
		return Receipt{}, err
	}
	r := Receipt{ack, sig}
	w.receiptCount++
	e.history[m.ID] = accepted{request: slices.Clone(b), receipt: r, control: true}
	e.ctl.AfterControl(q, ReceiptDigest(r))
	if w.loseReply {
		w.loseReply = false
		return Receipt{}, ErrUnknownOutcome
	}
	return cloneReceipt(r), nil
}
