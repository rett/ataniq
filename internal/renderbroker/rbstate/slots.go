package rbstate

import (
	"encoding/json"
	"fmt"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// The receipt ledger's capacity (formats.md section 9) and the append that
// fills it. One invariant holds for every envelope:
//
//	receipts + reserved completion slots + tail <= cap
//
// Each admitted attempt reserves three slots (its first outcome, its T-ready
// outcome and a final owner reconciliation); a slot is consumed when that
// receipt is appended and the unused ones are freed when the attempt is
// discharged. A publication slot that a refetch reserved counts for nothing
// once its result has expired. The tail is the terminal stop and one owner
// slot, until each is used.
//
// A general receipt (a stop, a refusal, an intermediate outcome) needs a free
// slot beyond the invariant. Without one, the next appending operation gets
// the terminal stop RECEIPT_CAP_REACHED instead. After the terminal stop only
// obligation receipts in their reserved slots and one owner record, in the
// owner slot, can be appended; anything else answers RECEIPT_LIMIT. An owner
// record that finds no general slot gets the terminal stop first and then the
// owner slot, so it never bypasses the terminal stop.

// admissionSlots are the receipt slots an admission reserves for the
// attempt's completion obligations.
const admissionSlots = 3

// tail is the number of slots kept back at the end of the ledger: the
// terminal stop and the owner slot, until each is used.
func tail(e *Entry) int64 {
	switch {
	case !e.Terminal:
		return 2
	case e.OwnerSlotUsed:
		return 0
	}
	return 1
}

// expiredPublication tells whether an attempt's pending publication slot,
// reserved by a refetch, counts for nothing: its result expired lifetime
// seconds after its ready time. Without a lifetime (the pack is not loaded)
// the reservation counts in full.
func expiredPublication(a *Attempt, lifetime *int64, now string) bool {
	return a.PubPending != nil && *a.PubPending && lifetime != nil && resultExpired(a, *lifetime, now)
}

// resultExpired tells whether the attempt's result has expired at now:
// lifetime seconds or more after its ready time. An attempt with no ready
// time has no result to expire.
func resultExpired(a *Attempt, lifetime int64, now string) bool {
	if a.ReadyAt == nil {
		return false
	}
	ready, err1 := ParseTime(*a.ReadyAt)
	at, err2 := ParseTime(now)
	return err1 == nil && err2 == nil && int64(at.Sub(ready)/time.Second) >= lifetime
}

// reservedSlots sums the completion slots the entry's attempts still hold
// at now. An expired publication reservation holds none, whichever
// operation comes first. An attempt that damage left untyped has no
// reservation the broker can count: it is an error.
func reservedSlots(e *Entry, lifetime *int64, now string) (int64, error) {
	var reserved int64
	for id, c := range e.Attempts {
		if !c.OK() {
			return 0, fmt.Errorf("attempt %s: %w", id, c.Err)
		}
		if !expiredPublication(&c.Value, lifetime, now) {
			reserved += c.Value.SlotsLeft
		}
	}
	return reserved, nil
}

// generalFree tells whether the ledger has a free general slot beyond the
// invariant.
func generalFree(e *Entry, limits Limits, reserved int64) bool {
	return !e.Terminal && int64(len(e.Receipts))+1+reserved+tail(e) <= limits.MaxReceiptsPerEnvelope
}

// admissionFits tells whether the ledger can hold a new attempt's three
// slots beside every other attempt's remaining slots and the tail.
func admissionFits(e *Entry, limits Limits, reserved int64) bool {
	return int64(len(e.Receipts))+reserved+admissionSlots+tail(e) <= limits.MaxReceiptsPerEnvelope
}

// roomFor finds room for one general receipt, or for an owner record when
// owner is set, on the private entry e whose attempts hold reserved slots.
// It answers one of:
//   - nil and "": there is room. For an owner record that found no general
//     slot, the owner slot is now taken (OwnerSlotUsed).
//   - the terminal stop RECEIPT_CAP_REACHED, appended to e, and "": no
//     general slot was left. Anything but an owner record ends there; an
//     owner record goes on in the owner slot, which is now taken.
//   - nil and RECEIPT_LIMIT: no room; e is unchanged.
func (b *Broker) roomFor(config Config, now string, e *Entry, reserved int64, owner bool) (json.RawMessage, rbrecord.Code, error) {
	if generalFree(e, config.Limits, reserved) {
		return nil, "", nil
	}
	var terminal json.RawMessage
	if !e.Terminal {
		stop, err := b.stopReceipt(config, now, e, rbrecord.ReceiptCapReached, rbrecord.StopDetail{By: "broker"})
		if err != nil {
			return nil, "", err
		}
		if !owner {
			return stop, "", nil
		}
		terminal = stop
	}
	if owner && !e.OwnerSlotUsed {
		e.OwnerSlotUsed = true
		return terminal, "", nil
	}
	return nil, rbrecord.ReceiptLimit, nil
}

// receiptCodeAllowed checks the §10 outcome for new and stored receipts. The
// §4.7 checks in NewReceipt enforce the corresponding reservation: uncertain
// keeps the derived units and settled, refused and unsupported hold none.
func receiptCodeAllowed(r rbrecord.Receipt, wasStopped bool) bool {
	stopped := r.EnvelopeState == stateStopped
	switch {
	case r.Kind == "stop" || (r.Code != nil && stopsEnvelope(*r.Code)):
		if !stopped {
			return false
		}
	case r.Kind == "reconcile" && wasStopped:
		// An owner decision can lift the last unresolved stop.
	default:
		if stopped != wasStopped {
			return false
		}
	}
	attempt := r.Kind == "attempt" && r.Status != nil
	status := ""
	if attempt {
		status = *r.Status
	}
	if r.Code == nil {
		return status == "settled"
	}
	code := *r.Code
	if contradictions[code] {
		return status == "refused"
	}
	switch code {
	case rbrecord.RegistrationConflict, rbrecord.EnvelopeDigestMismatch, rbrecord.AttemptConflict,
		rbrecord.ReceiptFork, rbrecord.LedgerBindingMismatch, rbrecord.QargiStop, rbrecord.ReceiptCapReached:
		return r.Kind == "stop"
	case rbrecord.EnvelopeStopped, rbrecord.StaleRequest, rbrecord.EnvelopeExpired, rbrecord.IntentOpen,
		rbrecord.IntentClosed, rbrecord.CapCalls, rbrecord.CapAggregate, rbrecord.OutputBudget,
		rbrecord.ProviderNoCredit, rbrecord.ProviderRejected:
		return status == "refused"
	case rbrecord.CredentialPolicy, rbrecord.PackNotInstalled, rbrecord.QualificationMissing:
		return status == "unsupported" // includes the §6 A8 pack recheck
	case rbrecord.ProviderNoAnswer, rbrecord.ProviderRejectedBillingUnknown, rbrecord.ProviderTimeout,
		rbrecord.PollFailed, rbrecord.ProviderFailedBillingUnknown, rbrecord.RestartOutcomeUnknown,
		rbrecord.RestartAfterAccept, rbrecord.PollURLMismatch, rbrecord.JobMismatch,
		rbrecord.ProviderMalformed, rbrecord.UsageUnreadable:
		return status == "uncertain"
	case rbrecord.RedirectRefused:
		return status == "uncertain" || status == "settled"
	case rbrecord.DownloadHostNotAllowed, rbrecord.OutputCountMismatch, rbrecord.OutputTypeMismatch,
		rbrecord.OutputTooLarge, rbrecord.UsageDisagreement, rbrecord.FetchFailed,
		rbrecord.ResultExpired, rbrecord.FetchInterrupted:
		return status == "settled"
	case rbrecord.OwnerReconciled, rbrecord.OwnerReopened:
		return r.Kind == "reconcile"
	case rbrecord.OwnerReleased:
		return r.Kind == "release"
	}
	return false
}

// appendReceipt signs r as the next receipt of the private entry e at now
// and appends it. It fills in the members the ledger decides: the envelope
// binding, the sequence and its link, the meter after the receipt, the
// envelope state and the time. When stopBy is set, the receipt's code is an
// unresolved stop by that party from this sequence on, so the receipt
// already says stopped. The terminal stop marks the ledger terminal.
func (b *Broker) appendReceipt(config Config, now string, e *Entry, r rbrecord.Receipt, stopBy string) (json.RawMessage, error) {
	wasStopped := len(e.Stopped) > 0
	r.EnvelopeState = rbrecord.EnvelopeState(envelopeState(e))
	if stopBy != "" {
		r.EnvelopeState = stateStopped
	}
	addsStop := r.Kind == "stop" || (r.Code != nil && stopsEnvelope(*r.Code))
	if (stopBy != "") != addsStop || !receiptCodeAllowed(r, wasStopped) {
		return nil, fmt.Errorf("rbstate: append: receipt outcome violates section 10")
	}
	if e.Digest == nil {
		return nil, fmt.Errorf("rbstate: append: the entry has no digest")
	}
	head, err := ReceiptHead(e.Receipts)
	if err != nil {
		return nil, err
	}
	sequence := nextSequence(head)
	if sequence > config.Limits.MaxReceiptsPerEnvelope {
		// Unreachable: every appending path reserves its slot first.
		return nil, refusal(rbrecord.ReceiptLimit)
	}
	if stopBy != "" {
		if r.Code == nil {
			return nil, fmt.Errorf("rbstate: append: a stop without a code")
		}
		e.Stopped = append(e.Stopped, Stop{Code: string(*r.Code), Sequence: sequence, By: stopBy})
	}
	r.Envelope = rbrecord.EnvelopeRef{ID: rbrecord.Identifier(e.EnvelopeID()), SHA256: rbrecord.Digest(*e.Digest)}
	r.Sequence = rbrecord.Positive(sequence)
	r.PreviousSHA256 = nil
	if head != nil {
		r.PreviousSHA256 = ptrTo(rbrecord.Digest(head.SHA256))
	}
	r.Cumulative = e.Counters
	r.Time = rbrecord.Timestamp(now)
	if r.OutputSlots == nil {
		r.OutputSlots = []rbrecord.Identifier{}
	}
	if r.Outputs == nil {
		r.Outputs = []rbrecord.PublishedOutput{}
	}
	if r.Usage.Readings == nil {
		r.Usage.Readings = []rbrecord.Reading{}
	}
	wire, err := rbrecord.NewReceipt(b.deps.Signer, config.Version, r)
	if err != nil {
		return nil, fmt.Errorf("rbstate: sign receipt %d: %w", sequence, err)
	}
	e.Receipts = append(e.Receipts, json.RawMessage(wire))
	if r.Kind == "stop" && *r.Code == rbrecord.ReceiptCapReached {
		e.Terminal = true
	}
	return wire, nil
}

// stopReceipt appends the stop receipt code with detail to the private
// entry e: an unresolved stop by detail.By.
func (b *Broker) stopReceipt(config Config, now string, e *Entry, code rbrecord.Code, detail rbrecord.StopDetail) (json.RawMessage, error) {
	detail.Code = code
	r := rbrecord.Receipt{Kind: "stop", Code: &code, StopDetail: &detail, Usage: rbrecord.Usage{Source: "none"}}
	return b.appendReceipt(config, now, e, r, detail.By)
}
