package durable

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"ataniq/internal/assignment/wire"
	cp "ataniq/internal/checkpoint"
)

// These are the checkpoint v1 acknowledgement and challenged-read bodies.
// The protocol verifier checks the encoding independently on replay and read.
func protocolState(s cp.State) map[string]any {
	h := s.Head
	decimal := func(n uint64) string { return strconv.FormatUint(n, 10) }
	return map[string]any{
		"slot":   s.Slot,
		"header": s.Header,
		"head": map[string]any{
			"authority":   h.Authority,
			"store":       h.Store,
			"incarnation": h.Incarnation,
			"ledger_id":   h.LedgerID,
			"sequence":    decimal(h.Sequence),
			"digest":      h.Digest,
		},
		"epoch":               decimal(s.Epoch),
		"journal_sequence":    decimal(s.JournalSequence),
		"revision":            decimal(s.Revision),
		"fence":               decimal(s.Fence),
		"home_key_id":         s.HomeKeyID,
		"session_key_id":      s.SessionKeyID,
		"status":              s.Status,
		"last_receipt_digest": s.LastReceiptDigest,
	}
}
func canonical(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return wire.Canonicalize(b)
}
func (w *Witness) ackBody(r record, c change) ([]byte, error) {
	ack := map[string]any{
		"schema":         1,
		"operation":      r.Op,
		"audience":       c.target.slot.Authority,
		"key_id":         w.keyID,
		"id":             hex.EncodeToString(c.target.id[:]),
		"request_digest": cp.RequestDigest(r.Body),
		"result":         protocolState(c.state),
	}
	if c.lease {
		ack["lease_seconds"] = strconv.FormatUint(uint64(cp.SessionLease/time.Second), 10)
	}
	b, err := canonical(ack)
	if len(b) > cp.MaxFrame {
		return nil, &cp.Reason{Kind: cp.InvalidRequest}
	}
	return b, err
}

// controlAckBody is the receipt of an owner control operation. It carries the
// control revision and chain, and no slot state.
func (w *Witness) controlAckBody(r record, c change) ([]byte, error) {
	return cp.EncodeControlAck(cp.ControlAckInput{Operation: r.Op, KeyID: w.keyID, ID: c.target.id, RequestDigest: cp.RequestDigest(r.Body),
		Slot: c.target.slot, Epoch: w.identity.Epoch, JournalSequence: r.Seq, Revision: c.ctl.revision, PredecessorDigest: c.ctl.predecessor,
		AutoReclaim: c.ctl.auto, Hold: c.ctl.hold, SinceAck: c.ctl.sinceAck, Covered: c.ctl.covered})
}

func (a admin) Read(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	if err := a.w.enter(ctx); err != nil {
		return cp.View{}, err
	}
	defer a.w.unlock()
	return a.w.read(q)
}
func (w *Witness) ReadHome(ctx context.Context, q cp.ReadRequest, home ed25519.PublicKey) (cp.View, error) {
	if err := w.enter(ctx); err != nil {
		return cp.View{}, err
	}
	defer w.unlock()
	if err := w.checkGrant(q.Slot, home, false); err != nil {
		return cp.View{}, err
	}
	return w.read(q)
}
func (w *Witness) read(q cp.ReadRequest) (cp.View, error) {
	var v cp.View
	if !w.valid(q.Slot) || q.Challenge == (cp.ID{}) {
		return v, &cp.Reason{Kind: cp.InvalidRequest}
	}
	e := w.slots[q.Slot]
	if e == nil {
		return v, &cp.Reason{Kind: cp.NotEnrolled}
	}
	v.Current = e.state
	var id, prior string
	if q.ReceiptID != (cp.ID{}) {
		id = hex.EncodeToString(q.ReceiptID[:])
		if saved := w.history[item{q.Slot, q.ReceiptID}]; saved.receipt.Body != nil && !saved.control {
			receipt := clone(saved.receipt)
			v.Prior = &receipt
			prior = cp.ReceiptDigest(receipt)
		}
	}
	guard := "ready"
	if w.inhibited || w.recovery != "" {
		guard = "inhibited"
	}
	b, err := canonical(map[string]any{"schema": 1, "operation": "read", "audience": q.Slot.Authority, "key_id": w.keyID,
		"journal_sequence": strconv.FormatUint(w.seq, 10), "previous_digest": hex.EncodeToString(w.previous[:]),
		"challenge": hex.EncodeToString(q.Challenge[:]), "guard": guard, "current": protocolState(v.Current), "receipt_id": id, "prior_digest": prior})
	if err != nil {
		return cp.View{}, err
	}
	sig, err := w.sign(b)
	if err != nil {
		return cp.View{}, err
	}
	v.Fresh = cp.Receipt{Body: b, Signature: sig}
	return v, cp.VerifyView(w.pin, q, v)
}

func (a admin) Status(ctx context.Context, challenge cp.ID) (cp.Receipt, error) {
	w := a.w
	if err := w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer w.unlock()
	reason := w.recovery
	if reason == "" {
		reason = cp.Ready
		if w.inhibited {
			reason = cp.ServiceInhibited
		}
	}
	s := cp.DirectoryStatus{Epoch: w.identity.Epoch, Sequence: w.seq, Digest: hex.EncodeToString(w.previous[:]), Inhibition: reason, Slots: uint64(len(w.slots))}
	for _, entry := range w.history {
		if entry.receipt.Body == nil {
			s.Fences++
		} else {
			s.Receipts++
		}
	}
	body, err := s.Body(challenge)
	if err != nil {
		return cp.Receipt{}, err
	}
	sig, err := w.sign(body)
	if err != nil {
		return cp.Receipt{}, err
	}
	return cp.Receipt{Body: body, Signature: sig}, nil
}

// SessionReadHome answers a session-read for a home whose transport proved its
// key and the session key named in the request.
func (w *Witness) SessionReadHome(ctx context.Context, q cp.ReadRequest, home, session ed25519.PublicKey) (cp.View, error) {
	if err := w.enter(ctx); err != nil {
		return cp.View{}, err
	}
	defer w.unlock()
	if err := w.checkGrant(q.Slot, home, false); err != nil {
		return cp.View{}, err
	}
	return w.slotView(cp.OpSessionRead, q, session)
}

func (a admin) SlotStatus(ctx context.Context, q cp.ReadRequest) (cp.View, error) {
	if err := a.w.enter(ctx); err != nil {
		return cp.View{}, err
	}
	defer a.w.unlock()
	return a.w.slotView(cp.OpSlotStatus, q, nil)
}

// slotView signs the slot's bookkeeping. A session-read renews the lease only
// when the proven key is the slot's current session and the witness is serving.
func (w *Witness) slotView(op string, q cp.ReadRequest, session ed25519.PublicKey) (cp.View, error) {
	var v cp.View
	if !w.valid(q.Slot) || q.Challenge == (cp.ID{}) {
		return v, &cp.Reason{Kind: cp.InvalidRequest}
	}
	e := w.slots[q.Slot]
	if e == nil {
		return v, &cp.Reason{Kind: cp.NotEnrolled}
	}
	guard := "ready"
	if w.inhibited || w.recovery != "" {
		guard = "inhibited"
	}
	var proven string
	renewed := false
	if op == cp.OpSessionRead {
		var err error
		if proven, err = cp.KeyID(session); err != nil {
			return v, err
		}
		if renewed = guard == "ready" && e.state.Status == cp.Active && len(e.session) != 0 && bytes.Equal(e.session, session); renewed {
			e.ctl.Touch(w.now())
		}
	}
	v.Current = e.state
	b, err := cp.EncodeSlotView(cp.SlotViewInput{Operation: op, KeyID: w.keyID, Challenge: q.Challenge, Guard: guard,
		JournalSequence: w.seq, PreviousDigest: hex.EncodeToString(w.previous[:]), Current: e.state,
		Session: proven, Renewed: renewed, Remaining: e.ctl.Remaining(w.now(), w.started), NoticeReady: w.noticeReady, Control: e.ctl})
	if err != nil {
		return cp.View{}, err
	}
	sig, err := w.sign(b)
	if err != nil {
		return cp.View{}, err
	}
	v.Fresh = cp.Receipt{Body: b, Signature: sig}
	if _, err := cp.VerifySlotView(w.pin, op, q, v); err != nil {
		return v, err
	}
	return v, nil
}
