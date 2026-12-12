package witnessd

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
	"ataniq/internal/renderbroker/rbstate"
)

// CheckPrepare authenticates owner effects against the witness's last
// document. It runs before the proposed summaries or a journal mark are saved.
func CheckPrepare(cur, next *rbstate.WitnessDoc, key ed25519.PublicKey, ev rbstate.Evidence) error {
	code := checkRegistration(cur, next, ev.Registration)
	if code != "" {
		return fmt.Errorf("%w: %w", ErrHistory, rbstate.WitnessRefusal(code))
	}
	for _, id := range slices.Sorted(maps.Keys(next.Envelopes)) {
		entry := next.Envelopes[id]
		previous := cur.Envelopes[id]
		if previous == nil {
			continue
		}
		if code := checkOwnerEntry(id, previous, entry, key, ev); code != "" {
			return fmt.Errorf("%w: %w", ErrHistory, rbstate.WitnessRefusal(code))
		}
	}
	return checkChange(cur, next, newProof(key, ev))
}

func verifySignature(pin rbsig.OwnerPin, namespace string, raw []byte, sig rbsig.SSHSignature) rbrecord.Code {
	message, err := rbjson.RecordBytes(raw)
	if err != nil {
		return rbrecord.OwnerSignature
	}
	if err = rbsig.VerifySSHSIG(pin, namespace, message, sig); err != nil {
		return rbrecord.Code(err.Error())
	}
	return ""
}

func checkRegistration(cur, next *rbstate.WitnessDoc, reg *rbstate.RegistrationEvidence) rbrecord.Code {
	var id string
	for name, entry := range next.Envelopes {
		if cur.Envelopes[name] == nil && entry.Current != nil {
			if id != "" {
				return rbrecord.StoreStale
			}
			id = name
		}
	}
	if id == "" {
		if reg != nil {
			return rbrecord.StoreStale
		}
		return ""
	}
	if reg == nil {
		return rbrecord.OwnerSignature
	}
	policy, err := rbstate.PolicyOf(&rbstate.StoreDoc{Config: reg.Config})
	if err != nil || cur.Policy.Config != policy.Config || next.Policy.Config != cur.Policy.Config {
		return rbrecord.StoreStale
	}
	entry := next.Envelopes[id]
	if entry.OwnerPin == nil || *entry.OwnerPin != reg.Config.OwnerPin {
		return rbrecord.StoreStale
	}
	env, wire, err := rbstate.ParseEnvelope(reg.Envelope)
	if err != nil {
		return rbrecord.StoreStale
	}
	if code := verifySignature(reg.Config.OwnerPin, "render-envelope", wire, env.Signature); code != "" {
		return code
	}
	sum := entry.Current
	digest, err := rbjson.RecordDigest(wire)
	if err != nil || digest != sum.Digest || string(env.ID) != id || sum.Head != nil || len(sum.Stops) != 0 || sum.Counters != (rbrecord.Counters{}) {
		return rbrecord.StoreStale
	}
	var pid, replaced string
	if p := env.Predecessor; p != nil {
		pid = string(p.ID)
		prev := cur.Envelopes[pid]
		switch {
		case prev == nil || prev.Current == nil:
			return rbrecord.SuccessorUnverifiable
		case prev.Retired != nil && !stranded(cur, *prev.Retired):
			return rbrecord.SuccessorConflict
		case prev.PendingRelease != nil:
			return rbrecord.ReleasePending
		case prev.Quarantine == nil:
			return rbrecord.SuccessorNotFrozen
		case string(p.SHA256) != prev.Current.Digest:
			return rbrecord.SuccessorMismatch
		case lastCommitted(prev) == nil:
			return rbrecord.SuccessorUnverifiable
		case p.Spent != lastCommitted(prev).Counters:
			return rbrecord.SuccessorMismatch
		}
		if prev.Retired != nil {
			replaced = *prev.Retired
		}
	}
	for name, old := range cur.Envelopes {
		now := next.Envelopes[name]
		if now == nil {
			return rbrecord.StoreStale
		}
		changed := !sameJSON(old.Retired, now.Retired)
		if name == pid || name == replaced {
			if !changed || now.Retired == nil || *now.Retired != id {
				return rbrecord.StoreStale
			}
		} else if changed {
			return rbrecord.StoreStale
		}
	}
	return ""
}

func checkOwnerEntry(id string, old, next *rbstate.WitnessEntry, key ed25519.PublicKey, ev rbstate.Evidence) rbrecord.Code {
	base := old.Current
	// Startup may replace an unsaved prepare with a different recovery
	// from the same committed state. None of the abandoned suffix is
	// evidence for the replacement. A release planned over an unchanged
	// prepared summary, however, still needs to extend that prepared head.
	if base != nil && !base.Committed && next.Current != nil && !next.Current.Committed &&
		!sameJSON(base, next.Current) && old.Previous != nil && old.Previous.Committed &&
		sameJSON(old.Previous, next.Previous) {
		base = old.Previous
	}
	raws := ev.Receipts[id]
	// A pending plan may carry the suffix from an earlier committed head.
	// The owner authorizes only the part after the current witnessed head.
	var receipts []*rbrecord.Receipt
	var owner *rbrecord.Receipt
	prefix, linked := false, false
	for _, raw := range raws {
		var r rbrecord.Receipt
		if err := json.Unmarshal(raw, &r); err != nil {
			return rbrecord.StoreStale
		}
		if seq := int64(r.Sequence); seq <= headSequence(base) {
			prefix = true
			if base != nil && base.Head != nil && seq == base.Head.Sequence {
				digest, err := rbjson.RecordDigest(raw)
				linked = err == nil && digest == base.Head.SHA256
			}
			continue
		}
		receipts = append(receipts, &r)
		if r.Kind == "reconcile" || r.Kind == "release" {
			if owner != nil {
				return rbrecord.OwnerSignature
			}
			owner = &r
		}
	}
	// Earlier receipts can be supplied from the last committed head when
	// planning over a prepared summary. Only a prefix linked to that already
	// witnessed head can reuse its authorization.
	pending := next.PendingRelease != nil && !sameJSON(old.PendingRelease, next.PendingRelease)
	if owner == nil {
		if prefix && !linked {
			return rbrecord.StoreStale
		}
		completed := old.PendingRelease != nil && next.PendingRelease == nil && next.Current != nil && releaseFinal(old.PendingRelease, next.Current)
		rollback := base != nil && !base.Committed && sameJSON(next.Current, old.Previous)
		if pending || (!completed && old.Quarantine != nil && next.Quarantine == nil) {
			return rbrecord.OwnerSignature
		}
		if base != nil && !completed && !rollback {
			for _, s := range base.Stops {
				if next.Current == nil || !slices.Contains(next.Current.Stops, s) {
					return rbrecord.OwnerSignature
				}
			}
		}
		if old.PendingRelease != nil && next.PendingRelease != nil && !sameJSON(base, next.Current) {
			return rbrecord.ReleasePending
		}
		return ""
	}
	if owner.OwnerRecordSHA256 == nil {
		return rbrecord.OwnerSignature
	}
	name := string(*owner.OwnerRecordSHA256)
	raw := ev.OwnerRecords[name]
	if len(raw) == 0 {
		return rbrecord.OwnerSignature
	}
	rec, err := rbrecord.Decode(raw)
	if err != nil {
		return rbrecord.OwnerSignature
	}
	var ref rbrecord.EnvelopeRef
	var sig rbsig.SSHSignature
	switch r := rec.(type) {
	case *rbrecord.Reconcile:
		if owner.Kind != "reconcile" {
			return rbrecord.OwnerSignature
		}
		ref, sig = r.Envelope, r.Signature
	case *rbrecord.Release:
		if owner.Kind != "release" {
			return rbrecord.OwnerSignature
		}
		ref, sig = r.Envelope, r.Signature
	default:
		return rbrecord.OwnerSignature
	}
	if old.OwnerPin == nil {
		if owner.Kind == "release" {
			return rbrecord.ReleaseStale
		}
		return rbrecord.Quarantined
	}
	if code := verifySignature(*old.OwnerPin, "render-"+owner.Kind, raw, sig); code != "" {
		return code
	}
	// The signed owner record authorizes its effect under the recorded pin.
	// It cannot authorize replacing that pin in the same prepare.
	if !sameJSON(old.OwnerPin, next.OwnerPin) {
		return rbrecord.StoreStale
	}
	if old.Retired != nil {
		return rbrecord.Retired
	}
	if base == nil || string(ref.ID) != id || string(ref.SHA256) != base.Digest {
		return rbrecord.EnvelopeDigestMismatch
	}
	digest, err := rbjson.RecordDigest(raw)
	if err != nil || digest != name {
		return rbrecord.OwnerSignature
	}
	if prefix && !linked {
		return rbrecord.StoreStale
	}
	start := 0
	stops := slices.Clone(base.Stops)
	if len(receipts) > 1 && receipts[0].Kind == "stop" && receipts[0].Code != nil && *receipts[0].Code == rbrecord.ReceiptCapReached && receipts[0].StopDetail != nil && receipts[0].StopDetail.By == "broker" {
		start = 1
		stops = append(stops, rbstate.Pair{Sequence: int64(receipts[0].Sequence), Value: string(rbrecord.ReceiptCapReached)})
	}
	change := ownerChange{base: base, owner: owner, receipts: receipts, start: start, stops: stops}
	switch r := rec.(type) {
	case *rbrecord.Reconcile:
		return change.checkReconcile(r, old, next.Current, key, ev.Prior[id])
	case *rbrecord.Release:
		return change.checkRelease(r, old, next.PendingRelease, name)
	}
	return rbrecord.OwnerSignature
}

// ownerChange is the receipt extension after the witnessed head. An optional
// terminal stop precedes the first receipt authorized by the owner.
type ownerChange struct {
	base     *rbstate.Summary
	owner    *rbrecord.Receipt
	receipts []*rbrecord.Receipt
	start    int
	stops    []rbstate.Pair
}

func (c ownerChange) checkReconcile(r *rbrecord.Reconcile, old *rbstate.WitnessEntry, next *rbstate.Summary, key ed25519.PublicKey, prior []json.RawMessage) rbrecord.Code {
	base := c.base
	if old.Quarantine != nil {
		return rbrecord.Quarantined
	}
	if !matchesHead(&r.Head, base.Head) {
		return rbrecord.ReconcileStale
	}
	if lift := r.Decision.ReopenStop; lift != nil {
		i := slices.Index(base.Stops, rbstate.Pair{Sequence: int64(lift.Sequence), Value: string(lift.Code)})
		if i < 0 {
			return rbrecord.ReconcileStale
		}
		c.stops = slices.Delete(c.stops, i, i+1)
	}
	if len(c.receipts) != c.start+1 || c.receipts[c.start] != c.owner || next == nil || !slices.Equal(c.stops, next.Stops) {
		return rbrecord.OwnerSignature
	}
	counts := base.Counters
	if r.Attempt == nil {
		if r.Decision.ReopenStop == nil || r.Decision.ChargedUnits != nil || r.Decision.RepeatIntent || c.owner.Code == nil || *c.owner.Code != rbrecord.OwnerReopened || c.owner.AttemptID != nil {
			return rbrecord.OwnerSignature
		}
	} else {
		if c.start != 0 || c.owner.Code == nil || *c.owner.Code != rbrecord.OwnerReconciled || c.owner.AttemptID == nil || *c.owner.AttemptID != r.Attempt.AttemptID || r.Decision.ChargedUnits == nil || c.owner.Units == nil || c.owner.Units.Settled != *r.Decision.ChargedUnits {
			return rbrecord.OwnerSignature
		}
		reserved, code := priorReservation(key, r.Envelope, base.Head, r.Attempt, prior)
		if code != "" {
			return code
		}
		counts.Settled += *r.Decision.ChargedUnits
		counts.ReservedOpen -= reserved
	}
	if counts != next.Counters {
		return rbrecord.OwnerSignature
	}
	return ""
}

func (c ownerChange) checkRelease(r *rbrecord.Release, old *rbstate.WitnessEntry, plan *rbstate.PendingRelease, name string) rbrecord.Code {
	base := c.base
	if old.Quarantine == nil {
		return rbrecord.ReleaseNotQuarantined
	}
	if old.PendingRelease != nil {
		return rbrecord.ReleasePending
	}
	if !matchesHead(r.Head, base.Head) {
		return rbrecord.ReleaseStale
	}
	if r.Counters != base.Counters {
		return rbrecord.ReleaseCountersMismatch
	}
	if plan == nil || plan.OwnerRecord != name || c.owner.Code == nil || *c.owner.Code != rbrecord.OwnerReleased || c.receipts[c.start] != c.owner {
		return rbrecord.OwnerSignature
	}
	for _, after := range c.receipts[c.start+1:] {
		if after.Kind != "attempt" {
			return rbrecord.OwnerSignature
		}
		if after.Code != nil && rbstate.StopsEnvelope(*after.Code) {
			c.stops = append(c.stops, rbstate.Pair{Sequence: int64(after.Sequence), Value: string(*after.Code)})
		}
	}
	final, err := pendingFinal(plan)
	if err != nil || !slices.Equal(c.stops, final.Summary.Stops) {
		return rbrecord.OwnerSignature
	}
	return ""
}

func matchesHead(record *rbrecord.Head, head *rbstate.Head) bool {
	if record == nil || head == nil {
		return record == nil && head == nil
	}
	return int64(record.Sequence) == head.Sequence && string(record.SHA256) == head.SHA256
}

// Authenticate the suffix backwards from the witnessed head. A later
// receipt for this attempt invalidates the claimed reservation.
func priorReservation(key ed25519.PublicKey, ref rbrecord.EnvelopeRef, head *rbstate.Head, a *rbrecord.AttemptRef, raws []json.RawMessage) (rbrecord.Count, rbrecord.Code) {
	if head == nil || len(raws) == 0 || int64(len(raws)) != head.Sequence-int64(a.PriorReceipt.Sequence)+1 {
		return 0, rbrecord.StoreStale
	}
	digest := head.SHA256
	for i := len(raws) - 1; i >= 0; i-- {
		raw := raws[i]
		var r rbrecord.Receipt
		got, err := rbjson.RecordDigest(raw)
		if err != nil || got != digest || json.Unmarshal(raw, &r) != nil || r.Envelope != ref || int64(r.Sequence) != int64(a.PriorReceipt.Sequence)+int64(i) || r.VerifySignature(key, raw) != nil {
			return 0, rbrecord.StoreStale
		}
		same := r.AttemptID != nil && *r.AttemptID == a.AttemptID
		if i == 0 {
			if !same || r.Kind != "attempt" || r.Status == nil || *r.Status != "uncertain" || r.Units == nil || got != string(a.PriorReceipt.SHA256) {
				return 0, rbrecord.OwnerSignature
			}
			return r.Units.Reserved, ""
		}
		if same {
			return 0, rbrecord.OwnerSignature
		}
		if r.PreviousSHA256 == nil {
			return 0, rbrecord.StoreStale
		}
		digest = string(*r.PreviousSHA256)
	}
	return 0, rbrecord.StoreStale
}
