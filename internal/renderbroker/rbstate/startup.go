package rbstate

import (
	"fmt"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// The startup of formats.md sections 7.3 and 7.4: the per-envelope checks a
// process runs before it serves anything, on domains whose policy agrees
// with the witness. Restart runs them after it took its new generation and
// found the clock at or past the floor; a policy step that restores
// agreement runs them when a startup deferred them (resume).
//
// The startup examines the union of the envelope ids in the witness and in
// the store:
//   - a witnessed id with no store entry is fenced (the store's fenced cache
//     is recomputed from the witness, RewriteCopies): registration answers
//     QUARANTINED and no launch can name it (vector 60c);
//   - a store entry whose witness entry holds a pending release is resolved
//     first (resolvePending, a later row);
//   - a witnessed quarantine stays in force, whatever store copy was
//     restored (vector 59c), and a witnessed retirement keeps the envelope
//     frozen;
//   - every other store entry goes through steps 1 to 5 in order (check).
//     A failing step writes its quarantine to the witness and, through the
//     copies, to the store. A store entry the witness does not hold gets a
//     witness entry that holds only its quarantine.
//
// The store's quarantine and retirement copies decide nothing: the checks
// read the witness alone and compare the store with the witness without
// them (Summarize), and the copies are then rewritten from the witness, so a
// damaged copy alone never freezes an envelope (vector 69g). Damaged
// durable evidence never panics: every such failure is a quarantine.
//
// A healthy envelope then runs the recovery of section 7.3 (recoverAttempts,
// a later row). Nothing is written until every envelope is decided, so a
// startup that cannot finish writes nothing beyond its generation.

// The quarantine reasons a startup writes (section 7.4). They are witness
// values, not answer codes: every later operation that would append answers
// QUARANTINED.
const (
	// BindingInvalid: the envelope record does not verify under the pin that
	// accepted it, or its digest is not the bound one (step 1).
	BindingInvalid = "BINDING_INVALID"
	// StoreUnwitnessed: the witness holds no summary of the entry (step 3,
	// vector 60d).
	StoreUnwitnessed = "STORE_UNWITNESSED"
	// StoreInconsistent: the store is not consistent with its own records,
	// or fails full verification (step 5).
	StoreInconsistent = "STORE_INCONSISTENT"
)

// startup is one run of the per-envelope checks on the domains s and w,
// which it changes in place.
type startup struct {
	b *Broker
	s *StoreDoc
	w *WitnessDoc
	// frozen tells whether an envelope is fenced or frozen after the run.
	frozen bool
}

// startupChecks runs the per-envelope checks of section 7.4 and the recovery
// of section 7.3 on domains whose policy agrees with the witness, changing
// s and w in place: the quarantines it writes, the prepared entries it marks
// committed, the prepared entries it rolls back, and then the store's copies
// and fenced cache rewritten from the witness. It answers whether any
// envelope is left fenced or frozen. The caller holds the domains lock and
// writes the domains; on an error it writes nothing.
func (b *Broker) startupChecks(s *StoreDoc, w *WitnessDoc) (frozen bool, err error) {
	x := &startup{b: b, s: s, w: w}
	for _, id := range envelopeIDs(s, w) {
		if err := x.envelope(id); err != nil {
			return false, err
		}
	}
	RewriteCopies(s, w)
	return x.frozen, nil
}

// envelope decides one id of the union.
func (x *startup) envelope(id string) error {
	e, we := x.s.Envelopes[id], x.w.Envelopes[id]
	if e == nil {
		// Fenced: RewriteCopies files it. Whatever the witness holds for
		// it stays as it is.
		x.frozen = true
		return nil
	}
	if we != nil && we.PendingRelease != nil {
		// It is resolved before the copies are rewritten: a release state
		// commits the store's quarantine copy.
		if err := x.b.resolvePending(id, e, we); err != nil {
			return err
		}
		we = x.w.Envelopes[id]
	}
	if code := x.held(we); code != "" {
		x.quarantine(id, code)
		return nil
	}
	l, code := x.check(id, e, we)
	if code != "" {
		x.quarantine(id, code)
		return nil
	}
	owed, err := obligations(e, l)
	if err != nil {
		// Unreachable: full verification read every attempt.
		x.quarantine(id, StoreInconsistent)
		return nil
	}
	return x.b.recoverAttempts(id, e, owed)
}

// held is the quarantine the witness keeps in force before any check: its
// own quarantine (vector 59c), RELEASE_PENDING while a release is still
// pending, and RETIRED for a retired envelope. It answers "" for none.
func (x *startup) held(we *WitnessEntry) string {
	switch {
	case we == nil:
		return ""
	case we.Quarantine != nil:
		return *we.Quarantine
	case we.PendingRelease != nil:
		return string(rbrecord.ReleasePending)
	case we.Retired != nil:
		return string(rbrecord.Retired)
	}
	return ""
}

// quarantine freezes id with code: in the witness, and in the store's copy
// once RewriteCopies runs. A store entry the witness does not hold gets a
// witness entry that holds only its quarantine.
func (x *startup) quarantine(id, code string) {
	x.frozen = true
	we := x.w.Envelopes[id]
	if we == nil {
		we = &WitnessEntry{}
		x.w.Envelopes[id] = we
	}
	we.Quarantine = ptrTo(code)
}

// check runs steps 1 to 5 of section 7.4 on the store entry e of id, whose
// witness entry is we, in order:
//  1. the stored envelope record is well-formed and names id, its digest is
//     the bound one, and its owner SSHSIG verifies under the pin that
//     accepted it, the entry's owner_pin, never the current pin (vector 70).
//     Otherwise BINDING_INVALID. The store's owner_pin is only a copy the
//     witness commits through entry: when the record does not verify under
//     it and the entry is not the witnessed one, the pin copy is a
//     disagreement, STORE_STALE, and the witness decides (D8, finding 8);
//  2. the receipt chain verifies against the binding. Otherwise
//     LEDGER_BINDING_MISMATCH;
//  3. the witness holds a summary of it. Otherwise STORE_UNWITNESSED
//     (vector 60d);
//  4. the store's full summary, copies aside, equals the witness's current
//     summary, which a prepared one is then marked committed (vector 69q).
//     A prepared summary whose previous one the store equals is rolled back
//     to it: the store commit never happened (vector 60b). Any other
//     mismatch is STORE_STALE, a store missing a committed admission
//     included (vector 60f);
//  5. the store is consistent with its own records and passes full
//     verification against the witnessed summary. Otherwise
//     STORE_INCONSISTENT.
//
// Point 5 needs no recomputation beyond full verification: step 4 found the
// stored counters and stops equal to the witnessed ones, and full
// verification holds the meter recomputed from the durable records to the
// witnessed counters (point 10), the stops rebuilt from the signed records
// to the witnessed stops (point 7) and each reservation to its latest
// receipt (point 5).
//
// It answers the verified chain of a healthy entry, or the quarantine code.
func (x *startup) check(id string, e *Entry, we *WitnessEntry) (ledger, string) {
	// 1.
	if code := x.binding(id, e, we); code != "" {
		return ledger{}, code
	}
	// 2.
	l, err := verifyChain(x.b.deps.Signer, id, *e.Digest, e.Receipts)
	if err != nil {
		return ledger{}, string(rbrecord.LedgerBindingMismatch)
	}
	// 3.
	if we == nil || we.Current == nil {
		return ledger{}, StoreUnwitnessed
	}
	// 4.
	summary, err := Summarize(id, e)
	if err != nil {
		return ledger{}, string(rbrecord.StoreStale)
	}
	switch {
	case SameSummary(summary, *we.Current):
		we.Current.Committed = true
	case !we.Current.Committed && we.Previous != nil && SameSummary(summary, *we.Previous):
		previous := *we.Previous
		we.Current, we.Previous = &previous, nil
	default:
		return ledger{}, string(rbrecord.StoreStale)
	}
	// 5.
	if FullVerify(x.b.deps.Signer, id, e, we.Current) != nil {
		return ledger{}, StoreInconsistent
	}
	return l, ""
}

// binding is step 1. It answers "" when the stored envelope record binds the
// entry, and the quarantine code otherwise.
func (x *startup) binding(id string, e *Entry, we *WitnessEntry) string {
	env, wire, err := ParseEnvelope(e.Envelope)
	if err != nil || string(env.ID) != id || e.Digest == nil {
		return BindingInvalid
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil || digest != *e.Digest {
		return BindingInvalid
	}
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return BindingInvalid
	}
	if rbsig.VerifySSHSIG(e.OwnerPin, envelopeNamespace, message, env.Signature) != nil {
		if pinDisagrees(id, e, we) {
			return string(rbrecord.StoreStale)
		}
		return BindingInvalid
	}
	return ""
}

// pinDisagrees tells whether the store's owner_pin copy of entry e, filed
// under id, is not shown to be the witnessed one: the witness holds a
// summary of the envelope, and the entry, which commits the pin, is not the
// witnessed entry.
func pinDisagrees(id string, e *Entry, we *WitnessEntry) bool {
	if we == nil || we.Current == nil {
		return false
	}
	entry, err := EntryDigest(id, e)
	return err != nil || entry != we.Current.Entry
}

// resolvePending resolves the pending release of the store entry e of id,
// whose witness entry is we, at startup (section 7.4, "Startup with a
// pending release"): completed, dropped or kept, changing we in place. A
// kept release leaves its quarantine in force, which the startup then holds.
// A later row builds it; until then a startup that finds one serves nothing
// rather than skip it.
func (b *Broker) resolvePending(id string, _ *Entry, _ *WitnessEntry) error {
	return fmt.Errorf("rbstate: startup: the pending release of %s: %w", id, ErrNotImplemented)
}

// recoverAttempts runs the recovery of section 7.3 on the healthy store
// entry e of id: every obligation it owes (obligations, the same capture a
// release makes) gets its recovery receipt. An entry that owes none is left
// as it is. A later row builds the receipts; until then a startup that
// finds an obligation serves nothing rather than skip it.
func (b *Broker) recoverAttempts(id string, _ *Entry, owed []Obligation) error {
	if len(owed) > 0 {
		return fmt.Errorf("rbstate: startup: the recovery of %d attempts of %s: %w", len(owed), id, ErrNotImplemented)
	}
	return nil
}
