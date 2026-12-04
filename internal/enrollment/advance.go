package enrollment

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"

	"ataniq/internal/assignment"
	"ataniq/internal/checkpoint"
)

// The canonical signed intent binds ID, session, exact predecessor and next
// head. Next.Digest commits to the entire assignment record including its LF.
type staged struct {
	Intent, Proof, Record []byte
	Session               ed25519.PublicKey
}

func (p staged) advance() (checkpoint.Advance, error) {
	intent, err := checkpoint.ParseIntent("advance", "", p.Intent)
	if err != nil {
		return checkpoint.Advance{}, err
	}
	q := intent.(checkpoint.Advance)
	key, err := checkpoint.KeyID(p.Session)
	if err != nil || key != q.Expected.SessionKeyID {
		return q, checkpoint.ErrRefused
	}
	err = checkpoint.VerifySignature(checkpoint.SessionNamespace, p.Session, p.Intent, p.Proof)
	return q, err
}

// Submission follows the durable append. Only the exact signed predecessor
// proves that the stage is unappended. Any other unexpected tail is evidence.
func (p staged) appended(q checkpoint.Advance, last []byte, head assignment.Checkpoint) (bool, error) {
	if head == q.Expected.Head && head != q.Next && !bytes.Equal(last, p.Record) {
		return false, nil
	}
	if q.Next != head || !bytes.Equal(last, p.Record) {
		return false, refuse(Interrupted, nil)
	}
	e, err := assignment.DecodeRecord(last)
	if err != nil || e.PreviousHash != q.Expected.Head.Digest || e.Sequence == 0 || e.Sequence-1 != q.Expected.Head.Sequence {
		return false, refuse(Interrupted, err)
	}
	return true, nil
}

// classifyStage returns a pending request only after its exact signed record
// was appended. A torn write has no signed predecessor of its own. The only
// safe local baseline for it is the unchanged, confirmed enrollment head.
func (p *staged) classifyStage(f lockedLedger, raw, last []byte, head assignment.Checkpoint, confirmed checkpoint.State, enrollmentReceipt checkpoint.Receipt, identity Identity) (*checkpoint.Advance, error) {
	if !json.Valid(raw) {
		if head != confirmed.Head || head.Sequence != 0 {
			return nil, refuse(Interrupted, nil)
		}
		retained, err := f.receipt()
		if err != nil || retained == nil {
			return nil, err
		}
		// Finalize retains the enrollment record in the same file later
		// occupied by advance receipts. Only that exact record is benign.
		var genesis completedRecord
		if exactJSON(retained, &genesis) != nil || genesis.Identity != identity {
			return nil, refuse(Interrupted, nil)
		}
		r, err := unpackReceipt(genesis.Receipt)
		if err != nil || checkpoint.ReceiptDigest(r) != checkpoint.ReceiptDigest(enrollmentReceipt) {
			return nil, refuse(Interrupted, err)
		}
		return nil, nil
	}
	if err := exactJSON(raw, p); err != nil {
		return nil, refuse(Interrupted, err)
	}
	q, err := p.advance()
	if err != nil || q.Expected.Header != confirmed.Header || q.Expected.Slot != confirmed.Slot ||
		q.Expected.Epoch != confirmed.Epoch || q.Expected.HomeKeyID != confirmed.HomeKeyID {
		return nil, refuse(Interrupted, err)
	}
	appended, err := p.appended(q, last, head)
	if err != nil || !appended {
		return nil, err
	}
	return &q, nil
}

// inspectStage classifies a stage whose record was appended. It returns the
// receipt of an advance the witness already holds and the view that proves the
// heads equal. A restarting home also submits a stage the witness has not yet
// seen, when the stage's session is still the witness's current one.
func (s *Store) inspectStage(ctx context.Context, raw, last []byte, head assignment.Checkpoint, v checkpoint.View) (*AdvanceReceipt, checkpoint.View, error) {
	var p staged
	q, err := p.classifyStage(s.files, raw, last, head, v.Current, s.b.Receipt, s.b.Identity)
	if err != nil {
		return nil, v, err
	}
	if q == nil {
		// Release can change the session and fence at the same predecessor.
		// Start clears this intent only after confirming its claim.
		if checkpoint.Compare(head, v.Current) != checkpoint.Equal {
			return nil, v, refuse(Interrupted, nil)
		}
		return nil, v, nil
	}
	switch checkpoint.Compare(head, v.Current) {
	case checkpoint.HomeAhead:
		if s.restart != nil {
			if err := s.resume(ctx, p, *q, v); err != nil {
				return nil, v, err
			}
			break
		}
		if v.Current != q.Expected || !bytes.Equal(p.Session, s.session.Public().(ed25519.PublicKey)) {
			return nil, v, refuse(Interrupted, checkpoint.ErrStale)
		}
		// The signed predecessor has an active session. Claim would return
		// SessionConflict, even for the same public key. Release changes the
		// predecessor and fence, so replay cannot transplant this intent.
		return nil, v, refuse(Occupied, checkpoint.ErrStale)
	case checkpoint.Equal:
	default:
		return nil, v, compare(head, v.Current)
	}
	v, err = s.read(ctx, q.ID)
	if err != nil {
		return nil, v, err
	}
	if v.Prior == nil {
		return nil, v, refuse(Interrupted, nil)
	}
	if err := checkpoint.MatchReceipt(s.b.WitnessPin, s.b.Epoch, "advance", p.Intent, *v.Prior); err != nil {
		return nil, v, refuse(Interrupted, err)
	}
	return &AdvanceReceipt{ID: q.ID, Receipt: *v.Prior}, v, compare(head, v.Current)
}

// AppendAndAdvance prepares and authenticates the event before writing. The
// caller may publish the result only after success. An uncertain write or CAS
// disables the handle. Close it and start again to inspect the durable state.
//
// A call that learns the slot is retired, in its read before anything is
// staged or in the settlement of its advance, answers Retired and fences the
// store, as WitnessView does: every later bind answers WitnessFenced, and the
// caller closes the store (N1 section 2.4).
func AppendAndAdvance(ctx context.Context, s *Store, event assignment.Event) (*AdvanceReceipt, error) {
	s.lock()
	defer s.unlock()
	rec, err := s.appendAndAdvanceLocked(ctx, event)
	if isReason(err, Retired) {
		// Under the store lock this call holds: latchRetired takes that lock
		// itself and would deadlock.
		s.latchRetiredLocked()
	}
	return rec, err
}

// appendAndAdvanceLocked is AppendAndAdvance with the store lock held.
func (s *Store) appendAndAdvanceLocked(ctx context.Context, event assignment.Event) (*AdvanceReceipt, error) {
	if s.stopped || s.files == nil {
		return nil, refuse(Closed, nil)
	}
	frame, err := event.RecordBytes()
	if err != nil {
		return nil, ledgerError(err)
	}
	// Own the decoded record, including any evidence slices the caller owns.
	event, err = assignment.DecodeRecord(frame)
	if err != nil {
		return nil, ledgerError(err)
	}
	body, err := event.SigningBytes()
	if err != nil {
		return nil, ledgerError(err)
	}
	if err := s.verifier.Verify(s.b.Header, body, event.Signature); err != nil {
		return nil, ledgerError(err)
	}
	next, err := assignment.Apply(s.ledger, event)
	if err != nil {
		return nil, ledgerError(err)
	}
	// The advance holds the lane from here to its settlement, so that no read
	// of the home's own is in flight at the witness while it stages, appends and
	// advances: the link admits one call at a time. A read in flight has a
	// deadline, so the wait is bounded.
	if err := s.enterLane(ctx); err != nil {
		return nil, err
	}
	defer s.leaveLane()
	// Read the slot before anything is staged or appended. Under the advance
	// hold the witness refuses the advance, and a refusal that leaves a record
	// behind would let a later restart commit a command that was refused. The
	// store keeps issuing: the owner's acknowledgement lifts the hold.
	v, held, err := s.advanceView(ctx)
	if err != nil {
		return nil, err
	}
	if v.Current != s.state {
		// The challenged read proves this session has lost its fence.
		s.stopped = true
		return nil, refuse(Occupied, checkpoint.ErrStale)
	}
	if held {
		return nil, refuse(HoldUnacknowledged, errors.New("advance refused before it was staged"))
	}
	q := checkpoint.Advance{Mutation: checkpoint.Mutation{ID: id(), Expected: s.state}, Next: next.Checkpoint()}
	intent, err := checkpoint.AdvanceBody(q)
	if err != nil {
		return nil, refuse(Interrupted, err)
	}
	proof, err := checkpoint.Sign(checkpoint.SessionNamespace, s.session, intent)
	if err != nil {
		return nil, refuse(Interrupted, err)
	}
	raw, err := json.Marshal(staged{intent, proof, frame, s.session.Public().(ed25519.PublicKey)})
	if err != nil {
		return nil, refuse(Interrupted, err)
	}
	if err := s.files.check(); err != nil {
		return nil, err
	}
	if err := s.files.saveStage(raw); err != nil {
		// Exclusive creation may already have made a partial stage visible.
		s.stopped = true
		return nil, refuse(Interrupted, err)
	}
	s.stopped = true
	if err := s.files.append(frame); err != nil {
		return nil, refuse(Interrupted, err)
	}
	if err := s.files.check(); err != nil {
		return nil, err
	}
	// From here the signed record is on disk. The store keeps the exact request
	// so that the same process, which still holds the session key, can repeat it.
	s.pending = &pendingAdvance{q, next}
	r, err := s.client.Advance(ctx, q)
	if err != nil {
		if isHold(err) {
			// The hold arrived between the read and the advance. The witness
			// committed nothing, so no later process may commit this record.
			return nil, s.discardAdvance(frame, err)
		}
		return nil, advanceError(err)
	}
	if err := after(s.fault, "advance.committed"); err != nil {
		return nil, refuse(Interrupted, err)
	}
	return s.settle(ctx, q, next, r)
}

// advanceView reads the slot for an advance: the witness's view, and whether
// the slot is under the advance hold. A client that cannot make a session read
// has no hold to see, and the witness's own refusal is then the only check.
func (s *Store) advanceView(ctx context.Context) (checkpoint.View, bool, error) {
	if _, ok := s.client.(checkpoint.SessionClient); !ok {
		v, err := s.read(ctx, checkpoint.ID{})
		return v, false, err
	}
	info, v, err := s.sessionInfo(ctx)
	return v, info.Hold, err
}

func isHold(err error) bool {
	var r *checkpoint.Reason
	return errors.As(err, &r) && r.Kind == checkpoint.HoldUnacknowledged
}

// advanceError classifies a witness failure of an appended advance whose
// outcome is open. The stage and the store's pending request stay, so the same
// process can repeat the advance, byte for byte, once the cause is gone.
func advanceError(err error) error {
	if isHold(err) {
		return refuse(HoldUnacknowledged, err)
	}
	return refuse(Interrupted, err)
}

// discardAdvance undoes an advance the witness refused under the hold before
// it committed anything: it takes the record back out of the ledger, removes
// the stage and drops the pending request, then lets the store issue again.
// The record goes first. A crash between the two leaves a stage whose record
// is not appended, which a restart already treats as unsubmitted. If the undo
// fails, the store stays stopped with the evidence on disk.
func (s *Store) discardAdvance(frame []byte, cause error) error {
	s.pending = nil
	if err := s.files.discardTail(frame); err != nil {
		return refuse(Interrupted, err)
	}
	if err := s.files.clearStage(); err != nil {
		return refuse(Interrupted, err)
	}
	if err := s.files.check(); err != nil {
		return err
	}
	s.stopped = false
	return refuse(HoldUnacknowledged, cause)
}

// pendingAdvance is an advance whose record is appended and whose witness
// outcome the process has not yet confirmed.
type pendingAdvance struct {
	q    checkpoint.Advance
	next assignment.Ledger
}

// RetryAdvance repeats the advance that the last AppendAndAdvance left
// interrupted, byte for byte, under its original mutation ID and with the
// session key this process still holds. The witness returns the original
// receipt if it had committed, and commits now if it had not. A refusal leaves
// the store as it was: still stopped, the stage still on disk for the next
// process to resume. It applies only to an advance whose record was appended.
// A retirement the settlement finds fences the store, as in AppendAndAdvance.
func (s *Store) RetryAdvance(ctx context.Context) (*AdvanceReceipt, error) {
	s.lock()
	defer s.unlock()
	rec, err := s.retryAdvanceLocked(ctx)
	if isReason(err, Retired) {
		s.latchRetiredLocked()
	}
	return rec, err
}

// retryAdvanceLocked is RetryAdvance with the store lock held.
func (s *Store) retryAdvanceLocked(ctx context.Context) (*AdvanceReceipt, error) {
	if s.files == nil {
		return nil, refuse(Closed, nil)
	}
	if err := s.enterLane(ctx); err != nil {
		return nil, err
	}
	defer s.leaveLane()
	return s.retryLocked(ctx)
}

// retryLocked runs with the store lock and the lane held.
func (s *Store) retryLocked(ctx context.Context) (*AdvanceReceipt, error) {
	if s.files == nil {
		return nil, refuse(Closed, nil)
	}
	if err := s.needLane(); err != nil {
		return nil, err
	}
	p := s.pending
	if p == nil {
		return nil, refuse(Unknown, errors.New("no interrupted advance to repeat"))
	}
	if err := s.files.check(); err != nil {
		return nil, err
	}
	r, err := s.client.Advance(ctx, p.q)
	if err != nil {
		return nil, advanceError(err)
	}
	return s.settle(ctx, p.q, p.next, r)
}

// settle confirms a witness receipt for an appended advance, retains it and
// clears the stage. Only then does the store issue again.
func (s *Store) settle(ctx context.Context, q checkpoint.Advance, next assignment.Ledger, r checkpoint.Receipt) (*AdvanceReceipt, error) {
	state, err := s.confirm(ctx, "advance", q, r)
	if err != nil {
		return nil, err
	}
	if err := compare(next.Checkpoint(), state); err != nil {
		return nil, err
	}
	if err := s.files.check(); err != nil {
		return nil, err
	}
	evidence := AdvanceReceipt{ID: q.ID, Receipt: r}
	if err := s.saveReceipt(evidence); err != nil {
		return nil, err
	}
	if err := s.files.clearStage(); err != nil {
		return nil, refuse(Interrupted, err)
	}
	if err := s.files.check(); err != nil {
		return nil, err
	}
	s.ledger, s.state, s.stopped, s.pending = next, state, false, nil
	return evidence.clone(), nil
}
