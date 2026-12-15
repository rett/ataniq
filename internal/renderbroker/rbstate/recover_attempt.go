package rbstate

import (
	"encoding/json"
	"errors"
	"fmt"

	"ataniq/internal/renderbroker/rbrecord"
)

// Attempt recovery at startup (formats.md section 7.3, finding 2 and finding
// 8). A healthy envelope (steps 1 to 5 of section 7.4 passed) owes a
// recovery receipt for every obligation a release would capture
// (obligations, release.go), and the same code appends them (recoverAll,
// recovery.attempt):
//   - an admitted attempt with no receipt, a deferred admission never sent
//     included, becomes uncertain RESTART_OUTCOME_UNKNOWN (finding 4). It is
//     never submitted again and closes only by reconcile. The receipt is
//     built from the store alone, so a crash before the send and a crash
//     after it give identical receipt fields: provider job_ref and
//     http_status null, usage source derived (vectors 25, 26);
//   - an accepted attempt with no receipt becomes uncertain
//     RESTART_AFTER_ACCEPT with its job (vector 27);
//   - a ready attempt is settled from the store, its ready-evidence findings
//     recomputed from the durable result addresses, FETCH_INTERRUPTED only
//     when there is none and delivery is incomplete (vectors 28, 36b);
//   - a settled attempt with stored bytes no receipt has published publishes
//     them exactly once, units settled 0 (vector 37b).
//
// Recovery plans on a private copy of the entry, timed at the startup's
// clock, and the startup adopts the copy only once every receipt of the
// envelope is appended and the planned entry passes full verification.
//
// The write. A startup that recovered nothing writes as before: the witness
// and then the store, in one pass. A startup that appended recovery receipts
// writes in the three steps of section 1 (commitStartup), because the
// receipts change the store entry the witness summarizes: the witness takes
// the new summary of every recovered envelope as prepared, with the summary
// before it as previous, and raises the clock floor to the startup's clock;
// then the store commits; then the witness marks those summaries committed.
// A crash after the prepare finds the store equal to the previous summary
// and rolls back (vector 60b's rule), and the next startup recovers again;
// a crash after the store finds the store equal to the prepared summary and
// marks it committed (vector 69q's rule), with nothing left owed. Either way
// each attempt is published once. The other startup decisions (quarantines,
// rollbacks, committed marks, the copies) ride in the prepared witness: they
// are the witness's own and need no store step.
//
// The clock floor. Each recovery receipt is timed at the startup's clock,
// which the startup has found at or past the floor; the startup raises the
// witnessed floor and the store's clock to it in the prepared witness, as
// every append does. A startup that appends nothing leaves both as they
// were.
//
// A recovery that cannot append (RECEIPT_LIMIT: an obligation the attempt's
// reserved slots cannot hold and no general slot is free) leaves the entry
// as it was found and freezes the envelope with quarantine RECEIPT_LIMIT,
// as a release in the same state stays frozen (vector 59g). Any other
// failure (a pack that no longer loads, a receipt that cannot be signed)
// fails the startup, which writes nothing beyond its generation and serves
// nothing, so a later startup with the fault fixed recovers.

// recoverAll appends the recovery receipts of the obligations owed, in
// order, to the private entry e at now, and answers them. lifetime is the
// result lifetime its capacity checks judge expired publication
// reservations by. An obligation whose attempt no longer has its captured
// revision and phase fails; a receipt without a slot fails with the refusal
// RECEIPT_LIMIT. On a failure e is left part-way and the caller discards it.
func (b *Broker) recoverAll(config Config, now string, e *Entry, lifetime *int64, owed []Obligation) ([]json.RawMessage, error) {
	r := &recovery{b: b, config: config, now: now, e: e, lifetime: lifetime}
	var receipts []json.RawMessage
	for _, ob := range owed {
		a, _, err := e.Attempt(ob.AttemptID)
		if err != nil || a == nil || a.Rev != ob.Rev || a.Phase != ob.Phase {
			return nil, fmt.Errorf("rbstate: recovery: attempt %s is not as captured", ob.AttemptID)
		}
		recovered, err := r.attempt(a)
		if err != nil {
			return nil, err
		}
		receipts = append(receipts, recovered...)
	}
	return receipts, nil
}

// receiptLimit tells whether err is the refusal RECEIPT_LIMIT.
func receiptLimit(err error) bool {
	var refused refusal
	return errors.As(err, &refused) && rbrecord.Code(refused) == rbrecord.ReceiptLimit
}

// recoverAttempts runs the recovery of section 7.3 on the healthy store
// entry e of id, which owes owed (obligations, the same capture a release
// makes). An entry that owes nothing is left as it is. Otherwise the
// recovered copy replaces the store entry, its summary becomes the witness's
// prepared current one with the summary before it as previous, and the
// receipts join the startup's answer. RECEIPT_LIMIT freezes the envelope;
// any other failure is the startup's.
func (x *startup) recoverAttempts(id string, e *Entry, owed []Obligation, prior *Summary) error {
	if len(owed) == 0 {
		return nil
	}
	we := x.w.Envelopes[id]
	if we == nil || we.Current == nil {
		// Unreachable: step 3 found the summary.
		x.quarantine(id, StoreUnwitnessed)
		return nil
	}
	cand, err := cloneEntry(e)
	if err != nil {
		return fmt.Errorf("rbstate: startup: the recovery of %s: %w", id, err)
	}
	receipts, err := x.b.recoverAll(x.s.Config, x.now, cand, x.b.resultLifetime(cand), owed)
	switch {
	case receiptLimit(err):
		x.quarantine(id, string(rbrecord.ReceiptLimit))
		return nil
	case err != nil:
		return fmt.Errorf("rbstate: startup: the recovery of %s: %w", id, err)
	}
	summary, err := Summarize(id, cand)
	if err != nil {
		return fmt.Errorf("rbstate: startup: the recovered entry of %s: %w", id, err)
	}
	if f := x.b.verifyAndRemember(id, cand, &summary); f != nil {
		return fmt.Errorf("rbstate: startup: the recovered entry of %s: %w", id, f)
	}
	// After a lost prepare answer (or a failed store save), rolling back
	// and recovering at the same clock can recreate the exact summary the
	// witness already prepared. Only a newly proposed summary needs proof.
	if prior == nil || !SameSummary(*prior, summary) {
		if err := x.evidence.add(id, we.Current, &summary, cand); err != nil {
			return err
		}
	}
	x.s.Envelopes[id] = cand
	previous := *we.Current
	summary.Committed = false
	we.Previous, we.Current = &previous, &summary
	x.receipts = append(x.receipts, receipts...)
	x.recovered = append(x.recovered, id)
	return nil
}

// commitStartup writes the decisions of a completed startup at now, the
// domains s and w as startupChecks left them. Without recovery receipts it
// writes the witness and then the store. With them it raises the clock floor
// and writes in three steps, each a crash boundary: the witness with the
// recovered summaries prepared, the store, and the witness with them marked
// committed. Every document is encoded before either domain changes. The
// caller holds the domains lock.
func (b *Broker) commitStartup(s *StoreDoc, w *WitnessDoc, now string, r startupResult) error {
	if len(r.recovered) == 0 {
		return b.saveDomains(s, w)
	}
	if err := raiseFloor(s, w, now); err != nil {
		return err
	}
	prepared, err := w.Encode()
	if err != nil {
		return err
	}
	store, err := s.Encode()
	if err != nil {
		return err
	}
	for _, id := range r.recovered {
		w.Envelopes[id].Current.Committed = true
	}
	committed, err := w.Encode()
	if err != nil {
		return err
	}
	return b.threeSteps(w.LastTime, prepared, store, committed, r.evidence)
}
