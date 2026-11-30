package durable

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"math"
	"slices"
	"syscall"
	"time"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
)

type admin struct{ w *Witness }

var _ cp.SlotAdministration = admin{}
var _ cp.SessionReader = (*Witness)(nil)

// Administration is the local owner capability, also served on the owner socket.
type Administration = cp.RecoveryAdministration

func (w *Witness) Administration() Administration { return admin{w} }
func (a admin) AcknowledgeStorageError(ctx context.Context) error {
	if err := a.w.enter(ctx); err != nil {
		return err
	}
	defer a.w.unlock()
	if a.w.stagingPrefix != "" {
		return ErrPublication
	}
	if a.w.recovery == cp.StorageFailure {
		if err := syscall.Unlinkat(int(a.w.dir.Fd()), poisonName); err != nil {
			return err
		}
		if err := a.w.dir.Sync(); err != nil {
			return a.w.poison(err)
		}
	}
	a.w.recovery = ""
	return nil
}
func (a admin) Enroll(ctx context.Context, q cp.Enrollment) (cp.Receipt, error) {
	b, err := q.Body("")
	if err != nil {
		return cp.Receipt{}, err
	}
	w := a.w
	if err := w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer w.unlock()
	if err = w.checkGrant(q.Slot, q.HomePublicKey, false); err != nil {
		return cp.Receipt{}, err
	}
	return w.submit(ctx, record{Op: "enroll", Body: b, HomeProof: q.ProofOfPossession})
}
func (a admin) Release(ctx context.Context, q cp.Mutation) (cp.Receipt, error) {
	return a.end(ctx, "release", q)
}
func (a admin) Retire(ctx context.Context, q cp.Retirement) (cp.Receipt, error) {
	return a.end(ctx, "retire", q)
}
func (a admin) SetPolicy(ctx context.Context, q cp.PolicySet) (cp.Receipt, error) {
	return a.end(ctx, "policy-set", q)
}
func (a admin) AckReclaim(ctx context.Context, q cp.ReclaimAck) (cp.Receipt, error) {
	return a.end(ctx, "reclaim-ack", q)
}
func (a admin) end(ctx context.Context, op string, q cp.Intent) (cp.Receipt, error) {
	b, err := q.Body(a.w.keyID)
	if err != nil {
		return cp.Receipt{}, err
	}
	if err := a.w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer a.w.unlock()
	return a.w.submit(ctx, record{Op: op, Body: b})
}

func (w *Witness) RawSubmit(ctx context.Context, slot cp.Slot, home ed25519.PublicKey, op string, b, hs, ss []byte) (cp.Receipt, error) {
	switch op {
	case "claim", "advance", "yield", "reclaim":
	default:
		return cp.Receipt{}, &cp.Reason{Kind: cp.InvalidRequest}
	}
	if err := w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer w.unlock()
	if err := w.checkGrant(slot, home, true); err != nil {
		return cp.Receipt{}, err
	}
	return w.submit(ctx, record{Op: op, Slot: &slot, Body: b, HomeProof: hs, SessionProof: ss})
}
func (a admin) Settle(ctx context.Context, epoch uint64, slot cp.Slot, id cp.ID) (cp.Receipt, error) {
	if err := a.w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer a.w.unlock()
	return a.w.settle(ctx, epoch, slot, id, true)
}
func (w *Witness) SettleHome(ctx context.Context, epoch uint64, slot cp.Slot, id cp.ID, home ed25519.PublicKey) (cp.Receipt, error) {
	if err := w.enter(ctx); err != nil {
		return cp.Receipt{}, err
	}
	defer w.unlock()
	if err := w.checkGrant(slot, home, true); err != nil {
		return cp.Receipt{}, err
	}
	return w.settle(ctx, epoch, slot, id, false)
}
func (w *Witness) settle(ctx context.Context, epoch uint64, slot cp.Slot, id cp.ID, owner bool) (cp.Receipt, error) {
	if epoch != w.identity.Epoch {
		return cp.Receipt{}, cp.ErrStale
	}
	return w.submit(ctx, record{Op: "settle", Slot: &slot, ID: &id, ReservedSettlement: owner && w.normalHistory() >= w.limit})
}

func (w *Witness) normalHistory() uint64 { return uint64(len(w.history)) - w.reservedSettlements }

type change struct {
	target        item
	state         cp.State
	home, session ed25519.PublicKey
	ack           []byte
	intent        cp.Intent
	lease         bool // the receipt carries L: the new claim form and a reclaim
	// control is set for an owner control operation. Such an operation has its
	// own revision and receipt chain beside the slot's state and leaves the
	// state as it is.
	control bool
	ctl     controlResult
}

// controlResult is what a control operation leaves, signed into its receipt.
type controlResult struct {
	revision    uint64
	predecessor string
	auto, hold  bool
	sinceAck    uint64
	covered     *cp.ReclaimsSeen // a reclaim-ack's reclaims the owner saw
}

func (w *Witness) submit(ctx context.Context, r record) (cp.Receipt, error) {
	r.Seq = w.seq + 1
	c, retry, err := w.prepare(r, false)
	if err != nil || retry.Body != nil {
		return retry, err
	}
	if ctx.Err() != nil {
		return cp.Receipt{}, cp.ErrUnavailable
	}
	receipt, err := w.commit(r, c)
	if err == nil {
		switch r.Op {
		case "claim", "reclaim", "advance":
			w.slots[c.target.slot].ctl.Touch(w.now()) // a session-signed operation renews the lease
		}
	}
	return receipt, err
}

// prepare is shared by replay and live submissions. Only live submissions
// consult today's inhibition and budget. Grants were checked by the entry
// point under this lock. Historical proofs are checked against the enrolled
// home and session at this position in the journal.
func (w *Witness) prepare(r record, replay bool) (change, cp.Receipt, error) {
	var c change
	var empty cp.Receipt
	var q cp.Intent
	var m cp.Mutation
	var err error
	if r.Op == "settle" {
		if r.Slot == nil || r.ID == nil || *r.ID == (cp.ID{}) || !w.valid(*r.Slot) || r.Body != nil || r.HomeProof != nil || r.SessionProof != nil {
			return c, empty, &cp.Reason{Kind: cp.InvalidRequest}
		}
		c.target = item{*r.Slot, *r.ID}
	} else {
		if r.ID != nil || r.ReservedSettlement {
			return c, empty, ErrCorrupt
		}
		q, err = cp.ParseIntent(r.Op, w.keyID, r.Body)
		if err != nil {
			return c, empty, err
		}
		switch v := q.(type) {
		case cp.Enrollment:
			c.target = item{v.Slot, v.ID}
			c.home = v.HomePublicKey
		case cp.Claim:
			m = v.Mutation
			c.session = v.NewSessionPublicKey
			c.lease = v.Launch != nil
		case cp.Reclaim:
			m = v.Mutation
			c.session = v.NewSessionPublicKey
			c.lease = true
		case cp.Yield:
			m = v.Mutation
		case cp.Advance:
			m = v.Mutation
		case cp.Mutation:
			m = v
		case cp.Retirement:
			m = v.Mutation
		case cp.PolicySet:
			c.control, c.target = true, item{v.Expected.Slot, v.ID}
		case cp.ReclaimAck:
			c.control, c.target = true, item{v.Expected.Slot, v.ID}
		}
		c.intent = q
		if r.Op != "enroll" && !c.control {
			c.target = item{m.Expected.Slot, m.ID}
		}
		if !w.valid(c.target.slot) {
			return c, empty, &cp.Reason{Kind: cp.InvalidRequest}
		}
	}
	e := w.slots[c.target.slot]
	if err := w.checkProofs(r, &c, e); err != nil {
		return c, empty, err
	}
	if prior, ok := w.history[c.target]; ok {
		if replay {
			return c, empty, ErrCorrupt
		}
		if prior.receipt.Body == nil {
			return c, empty, cp.ErrNotApplied
		}
		if r.Op != "settle" {
			if prior.digest != cp.RequestDigest(r.Body) {
				return c, empty, &cp.Reason{Kind: cp.MutationConflict}
			}
			// A receipt is the latest of its own chain: the slot's State chain, or
			// the owner's control chain.
			latest := e.state.LastReceiptDigest
			if c.control {
				latest = e.ctl.Digest
			}
			if cp.ReceiptDigest(prior.receipt) != latest {
				return c, empty, &cp.Reason{Kind: cp.Superseded}
			}
		}
		return c, clone(prior.receipt), nil
	}
	limit := w.limit
	if replay {
		limit = maxReceipts
	} else if w.inhibited || w.recovery != "" {
		return c, empty, cp.ErrUnavailable
	}
	switch {
	case r.ReservedSettlement:
		if w.reservedSettlements >= limit {
			return c, empty, &CapacityError{limit}
		}
	case r.Op != "release" && r.Op != "retire":
		if w.normalHistory() >= limit {
			return c, empty, &CapacityError{limit}
		}
	}
	// At most one release per claim and one retirement per enrollment can
	// spend reserved capacity. Apply the same absolute bound during replay.
	if !r.ReservedSettlement && w.normalHistory() >= 2*maxReceipts {
		return c, empty, &CapacityError{2 * maxReceipts}
	}
	switch v := q.(type) {
	case nil:
		return c, empty, nil // new settlement fence
	case cp.Enrollment:
		c.state, err = w.genesis(v)
	case cp.PolicySet, cp.ReclaimAck:
		err = w.controlStep(&c, q, e, replay)
	default:
		c.state, err = w.successor(q, m, e, c.session, replay)
	}
	if err != nil {
		return c, empty, err
	}
	if c.control {
		c.ack, err = w.controlAckBody(r, c)
		return c, empty, err
	}
	c.state.JournalSequence = r.Seq
	c.ack, err = w.ackBody(r, c)
	return c, empty, err
}

func (w *Witness) checkProofs(r record, c *change, e *enrollment) error {
	denied := &cp.Reason{Kind: cp.Unauthorized}
	switch r.Op {
	case "enroll":
		if !bytes.Equal(c.home, w.homePin) {
			return &cp.Reason{Kind: cp.HomeMismatch}
		}
		if r.Slot != nil || r.SessionProof != nil || bytes.Equal(c.home, w.pin) || cp.VerifySignature(cp.HomeNamespace, c.home, r.Body, r.HomeProof) != nil {
			return denied
		}
	case "claim", "advance", "reclaim", "yield":
		if r.Slot == nil || *r.Slot != c.target.slot {
			return denied
		}
		if e == nil {
			return &cp.Reason{Kind: cp.NotEnrolled}
		}
		if e.state.Status == cp.Retired {
			return cp.ErrRetired
		}
		if r.Op == "advance" || r.Op == "yield" {
			c.session = e.session
		}
		if saved, ok := w.history[c.target]; ok && r.Op == "yield" {
			c.session = saved.session // an exact retry after the session ended
		}
		if bytes.Equal(c.session, w.pin) || bytes.Equal(c.session, e.home) {
			return &cp.Reason{Kind: cp.KeyRoleConflict}
		}
		if cp.VerifySignature(cp.HomeNamespace, e.home, r.Body, r.HomeProof) != nil || cp.VerifySignature(cp.SessionNamespace, c.session, r.Body, r.SessionProof) != nil {
			return denied
		}
	case "release", "retire", "policy-set", "reclaim-ack":
		if r.Slot != nil || r.HomeProof != nil || r.SessionProof != nil {
			return denied
		}
		if e == nil {
			return &cp.Reason{Kind: cp.NotEnrolled}
		}
	}
	return nil
}

func (w *Witness) genesis(q cp.Enrollment) (cp.State, error) {
	var s cp.State
	if e := w.slots[q.Slot]; e != nil {
		if e.state.Status == cp.Retired {
			return s, cp.ErrRetired
		}
		return s, &cp.Reason{Kind: cp.EnrollmentConflict}
	}
	var frame struct{ Header assignment.Header }
	ledger, err := assignment.NewLedgerFromHeader(q.HeaderBytes)
	homeID, _ := cp.KeyID(q.HomePublicKey) // checked by ParseIntent
	if err != nil || json.Unmarshal(q.HeaderBytes, &frame) != nil || frame.Header.Authority != q.Slot.Authority || frame.Header.Store != q.Slot.Store || frame.Header.KeyID != homeID {
		return s, &cp.Reason{Kind: cp.InvalidRequest}
	}
	for slot, e := range w.slots {
		h := e.state.Header
		if slot.Authority == q.Slot.Authority && (e.state.Status == cp.Active || h.LedgerID == frame.Header.LedgerID || h.Incarnation == frame.Header.Incarnation || h.KeyID == homeID) {
			return s, &cp.Reason{Kind: cp.EnrollmentConflict}
		}
	}
	return cp.State{Slot: q.Slot, Header: frame.Header, Head: ledger.Checkpoint(), Epoch: w.identity.Epoch, Revision: 1, HomeKeyID: homeID, Status: cp.Active}, nil
}

// successor derives the next state and applies the witness's acceptance rules
// for the operation. A replay skips the two rules that need this run: the one
// that needs the lease clock, which is gone with the process that made the
// journal, and the notice path of a reclaim; every other rule is a function of
// the journal alone.
func (w *Witness) successor(q cp.Intent, m cp.Mutation, e *enrollment, session ed25519.PublicKey, replay bool) (cp.State, error) {
	s := e.state
	if s.Status == cp.Retired {
		return s, cp.ErrRetired
	}
	if m.Expected != s {
		return s, &cp.Reason{Kind: cp.PredecessorMismatch}
	}
	if s.Revision == math.MaxUint64 {
		return s, &cp.Reason{Kind: cp.CounterExhausted}
	}
	s.Revision++
	switch v := q.(type) {
	case cp.Advance:
		if err := e.ctl.CheckAdvance(); err != nil {
			return s, err
		}
		next := s.Head
		next.Sequence++
		next.Digest = v.Next.Digest
		if next.Sequence == 0 || next != v.Next {
			return s, &cp.Reason{Kind: cp.InvalidSuccessor}
		}
		s.Head = next
		return s, nil
	}
	if s.Fence == math.MaxUint64 {
		return s, &cp.Reason{Kind: cp.CounterExhausted}
	}
	s.Fence++
	switch v := q.(type) {
	case cp.Claim:
		id, err := cp.KeyID(session)
		if err != nil {
			return s, err
		}
		if s.SessionKeyID != "" || e.claimed[id] {
			return s, &cp.Reason{Kind: cp.SessionConflict}
		}
		if err := e.ctl.CheckClaim(v); err != nil {
			return s, err
		}
		s.SessionKeyID = id
	case cp.Reclaim:
		id, err := cp.KeyID(session)
		if err != nil {
			return s, err
		}
		if s.SessionKeyID == "" {
			return s, &cp.Reason{Kind: cp.SessionConflict} // an ordinary claim applies
		}
		var remaining *time.Duration
		if !replay {
			// The owner relies on the pushed notice to learn of a reclaim, and the
			// notice path describes this run, not the journal: replay skips this.
			if e.ctl.AutoReclaim && !w.noticeReady {
				return s, &cp.Reason{Kind: cp.NoticeNotReady}
			}
			left := e.ctl.Remaining(w.now(), w.started)
			remaining = &left
		}
		if err := e.ctl.CheckReclaim(v, remaining, e.claimed[id]); err != nil {
			return s, err
		}
		s.SessionKeyID = id
	case cp.Yield:
		if s.SessionKeyID == "" {
			return s, &cp.Reason{Kind: cp.SessionConflict}
		}
		if err := e.ctl.CheckYield(v); err != nil {
			return s, err
		}
		s.SessionKeyID = ""
	case cp.Mutation:
		if s.SessionKeyID == "" {
			return s, &cp.Reason{Kind: cp.SessionConflict}
		}
		s.SessionKeyID = ""
	case cp.Retirement:
		s.Status = cp.Retired
		s.SessionKeyID = ""
	}
	return s, nil
}

// controlStep checks an owner control operation against the slot's own control
// position and works out what it leaves. The slot's state is not touched.
func (w *Witness) controlStep(c *change, q cp.Intent, e *enrollment, replay bool) error {
	m, _ := cp.ControlOf(q)
	if e.state.Status == cp.Retired {
		return cp.ErrRetired
	}
	if err := e.ctl.CheckControl(m.Expected); err != nil {
		return err
	}
	if v, ok := q.(cp.ReclaimAck); ok {
		// A function of the journal alone, so replay applies it too.
		if err := e.ctl.CheckAck(v); err != nil {
			return err
		}
		c.ctl.covered = &v.Seen
	}
	if v, ok := q.(cp.PolicySet); ok && v.AutoReclaim && !w.noticeReady && !replay {
		return &cp.Reason{Kind: cp.NoticeNotReady}
	}
	c.state = e.state
	c.ctl.revision, c.ctl.predecessor = e.ctl.Rev+1, e.ctl.Digest
	c.ctl.auto, c.ctl.hold, c.ctl.sinceAck = e.ctl.Outcome(q)
	return nil
}

func (w *Witness) apply(r record, c change, sig []byte) cp.Receipt {
	w.closingRecords += w.closingDelta(r, c)
	if r.Op == "create" {
		return cp.Receipt{}
	}
	if r.Op == "settle" {
		if r.ReservedSettlement {
			w.reservedSettlements++
		}
		w.history[c.target] = accepted{}
		return cp.Receipt{}
	}
	receipt := cp.Receipt{Body: c.ack, Signature: sig}
	if c.control {
		w.slots[c.target.slot].ctl.AfterControl(c.intent, cp.ReceiptDigest(receipt))
		w.history[c.target] = accepted{digest: cp.RequestDigest(r.Body), receipt: receipt, control: true}
		return clone(receipt)
	}
	e := w.slots[c.target.slot]
	if e == nil {
		e = &enrollment{home: slices.Clone(c.home), claimed: make(map[string]bool), ctl: &cp.Control{}}
		w.slots[c.target.slot] = e
	}
	ended := e.session
	e.state = c.state
	e.state.LastReceiptDigest = cp.ReceiptDigest(receipt)
	e.session = slices.Clone(c.session)
	if r.Op == "claim" || r.Op == "reclaim" {
		e.claimed[c.state.SessionKeyID] = true
	}
	saved := accepted{digest: cp.RequestDigest(r.Body), receipt: receipt}
	switch v := c.intent.(type) {
	case cp.Claim:
		e.ctl.AfterClaim(v, e.state.LastReceiptDigest)
	case cp.Reclaim:
		e.ctl.AfterReclaim(v, e.state.LastReceiptDigest)
	case cp.Yield:
		e.ctl.AfterYield(v)
		saved.session, e.session = slices.Clone(ended), nil
	}
	w.history[c.target] = saved
	return clone(receipt)
}
