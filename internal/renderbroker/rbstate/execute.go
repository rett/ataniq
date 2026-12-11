package rbstate

import (
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// Deferred execution and the send-time recheck (formats.md section 6, P4,
// under owner ruling (e), "refuse at send"). Execute runs an admission that
// a deferred launch committed, in this order, every failure up to the
// recheck an unsigned error that changes nothing:
//   - the slot-key lookup: an unknown id is ENVELOPE_UNKNOWN; a fenced id
//     (witnessed, with no store entry) or a misfiled slot STORE_STALE. A
//     fenced id answers STORE_STALE here, as every deferred operation on it
//     does at run time (section 7.4, vector 68), and ENVELOPE_UNKNOWN only
//     at launch, where formats.md says no launch can name it;
//   - the attempt: unknown, ATTEMPT_UNKNOWN; left untyped by damage,
//     STORE_STALE; not a pending admission of this process (admitted by an
//     earlier one, vector 24g, refused before admission, or already
//     executed), STALE_OPERATION. An execution that went as far as the
//     Transport took the launch's wall clock, so an attempt whose wall clock
//     this process no longer holds is STALE_OPERATION here, before the
//     recheck, even while the store still shows it admitted with no receipt:
//     its request may have reached the provider, and a refusal at send
//     would release the units of a call the provider received;
//   - the witness gate of P4 (RETIRED, CLOCK_ROLLBACK, QUARANTINED,
//     STORE_STALE; vector 67b);
//   - the send-time recheck, just before anything is sent, in this order:
//     unresolved stops (A4, ENVELOPE_STOPPED), the validity window (A7,
//     ENVELOPE_EXPIRED), the key on file (A8: label, kind, auto_top_up,
//     prepaid, and a key the Transport holds under the label;
//     CREDENTIAL_POLICY), the installed and loaded pack
//     (PACK_NOT_INSTALLED, as at admission, before the qualification;
//     vector 70f), the attributed terms (the key entry's current terms,
//     without source, equal the terms the admission attributed), and for an
//     ordinary envelope the attempt's own qualification: the record the
//     admission recorded is still stored under that digest, verifies under
//     the current configuration and pin, and covers the pack, model, hosts
//     and the current terms. A newer qualification never rescues it
//     (QUALIFICATION_MISSING for either; vector 70f-d).
//
// On the first recheck failure nothing is sent. In one write the
// reservation is released, the attempt is refused with a signed attempt
// receipt in its own reserved slot (never a general or the owner slot, so a
// terminal ledger still takes it; vector 63c), and its remaining slots are
// freed: the attempt is discharged for good, across restarts too. The call
// stays consumed, so the receipt keeps the possibly-sent shape: a provider
// with null job and status, usage derived (vectors 70f, 70f-b, 70f-c). The
// recheck takes no decision: operator limits apply at admission only.
//
// Once every recheck passes, the attempt is sent (section 7, provider.go)
// with the wall clock its launch named, which this process kept since the
// admission. An immediate launch goes through the same recheck and send.

// Execute runs a deferred admission.
func (b *Broker) Execute(envelopeID, attemptID string) (result Answer) {
	end, refused := b.begin()
	if refused != nil {
		return *refused
	}
	defer end(&result)
	defer b.Serialize(envelopeID)()
	now, unlock := b.clocked()
	defer unlock()
	wallClock, held := b.heldWallClock(envelopeID, attemptID)
	if held {
		wallClock.charge(now, b.deps.Monotonic(), wallClock.limit)
	}
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	e, slot := LookupSlot(v.Store, v.Witness, envelopeID)
	if slot != SlotFound {
		return Refuse(slot.Code())
	}
	a, ok, err := e.Attempt(attemptID)
	switch {
	case !ok:
		return Refuse(rbrecord.AttemptUnknown)
	case err != nil:
		return Refuse(rbrecord.StoreStale)
	case !b.pendingAdmission(a):
		return Refuse(rbrecord.StaleOperation)
	}
	if !held {
		return Refuse(rbrecord.StaleOperation)
	}
	if code := b.verifiedGate(v.Store, v.Witness, envelopeID, now); code != "" {
		return Refuse(code)
	}
	env, _, err := ParseEnvelope(e.Envelope)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	before, err := Summarize(envelopeID, e)
	if err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	return b.sendAttempt(v.Store, envelopeID, e, before, env, a, wallClock)
}

// pendingAdmission tells whether an attempt is an admission of this process
// that nothing has executed yet: admitted, with no receipt.
func (b *Broker) pendingAdmission(a *Attempt) bool {
	return b.Current(a) && a.Phase == PhaseAdmitted && len(a.Receipts) == 0
}

// sendRecheck runs the send-time recheck on the attempt a of entry e at
// now. It answers the first failure, or nil when the attempt may be sent.
func (b *Broker) sendRecheck(s *StoreDoc, e *Entry, env *rbrecord.Envelope, a *Attempt, now string) *verdict {
	d := a.Derived
	if len(e.Stopped) > 0 {
		return refusedWith(rbrecord.EnvelopeStopped).having(d)
	}
	if !inWindow(env, now) {
		return refusedWith(rbrecord.EnvelopeExpired).having(d)
	}
	key, ok := b.keyOnFile(s.Config, env)
	if !ok {
		return unsupportedWith(rbrecord.CredentialPolicy, d)
	}
	if !packInstalled(s.Config, env) {
		return unsupportedWith(rbrecord.PackNotInstalled, d)
	}
	if _, code := b.LoadedPack(string(env.Generator.PackSHA256)); code != "" {
		return unsupportedWith(rbrecord.PackNotInstalled, d)
	}
	if !sameTerms(key.Terms, a.Snapshot.Terms) {
		return unsupportedWith(rbrecord.QualificationMissing, d)
	}
	if env.Purpose != "qualification-trial" && !b.ownQualification(s, env, key, a.Qualification) {
		return unsupportedWith(rbrecord.QualificationMissing, d)
	}
	return nil
}

// sameTerms tells whether the key entry's current terms equal the terms an
// admission attributed, source aside.
func sameTerms(current Terms, attributed rbrecord.ReceiptTerms) bool {
	return current.URL == attributed.URL && current.PlanTier == attributed.PlanTier &&
		current.DeclaredOn == string(attributed.DeclaredOn)
}

// ownQualification tells whether the qualification an admission recorded
// under digest still qualifies the attempt: it is stored under that digest,
// is that record, verifies under the store's configuration and pin, and
// covers the envelope under the key entry's current terms (covers). No other
// stored record counts.
func (b *Broker) ownQualification(s *StoreDoc, env *rbrecord.Envelope, key KeyEntry, digest *string) bool {
	if digest == nil {
		return false
	}
	stored, ok := s.Qualifications[*digest]
	if !ok {
		return false
	}
	q, wire, err := ParseQualification(stored)
	if err != nil {
		return false
	}
	d, err := rbjson.RecordDigest(wire)
	return err == nil && d == *digest && b.VerifyQualification(s.Config, q, wire) == "" && covers(q, env, key)
}

// refuseAtSend closes an admission the send-time recheck refused, in one
// write through the three-step write: the reservation is released, the
// attempt is refused with a signed attempt receipt appended in its own
// reserved slot, and its remaining slots are freed. It answers that
// receipt.
func (b *Broker) refuseAtSend(config Config, id, now string, e *Entry, before Summary, env *rbrecord.Envelope,
	a *Attempt, v *verdict) Answer {
	answered, err := b.writeSendRefusal(config, id, now, e, before, env, a, v)
	if err != nil {
		return refusedBy(err)
	}
	return answered
}

// writeSendRefusal is the write of refuseAtSend. It answers the error of a
// write that failed, for the caller to answer as its own failures are
// answered: refusedBy before anything was given to the Transport, and the
// operation's failed path (a halt) once a request was.
func (b *Broker) writeSendRefusal(config Config, id, now string, e *Entry, before Summary, env *rbrecord.Envelope,
	a *Attempt, v *verdict) (Answer, error) {
	if a.SlotsLeft < 1 || int64(e.Counters.ReservedOpen) < a.Reserved {
		// Unreachable on an entry the witness agrees with: an admission
		// holds its slots and its reservation until it is discharged.
		return Answer{}, refusal(rbrecord.StoreStale)
	}
	e.Counters.ReservedOpen -= rbrecord.Count(a.Reserved)
	a.Reserved, a.Phase = 0, PhaseRefused
	receipt, err := b.appendReceipt(config, now, e, sendRefusalReceipt(env, a, v))
	if err != nil {
		return Answer{}, err
	}
	a.Receipts = append(a.Receipts, int64(len(e.Receipts)))
	a.Rev++
	a.SlotsLeft = 0
	e.Attempts[a.AttemptID] = Valid(*a)
	if err := b.commitEntry(id, now, before, e); err != nil {
		return Answer{}, err
	}
	b.takeWallClock(id, a.AttemptID)
	answered := answer("receipt")
	answered.Code = &v.code
	answered.EnvelopeState = ptrTo(envelopeState(e))
	answered.Receipts = append(answered.Receipts, receipt)
	return answered, nil
}

// sendRefusalReceipt is the attempt receipt of a refusal at send. The call
// stays consumed, so it keeps the possibly-sent shape: a provider with null
// job and status and usage derived, with the units derived at admission,
// none reserved or settled, and the key label and terms the admission
// attributed.
func sendRefusalReceipt(env *rbrecord.Envelope, a *Attempt, v *verdict) rbrecord.Receipt {
	r := attemptReceipt(env, a, "")
	r.Status, r.Code = &v.status, &v.code
	return r
}

// commitEntry writes the private entry e of envelope id through the
// three-step write at now, refusing a store entry that changed since the
// operation read it as before (STORE_STALE).
func (b *Broker) commitEntry(id, now string, before Summary, e *Entry) error {
	after, err := b.writeEnvelope(id, now, func(s *StoreDoc, _ *WitnessDoc) error {
		current, err := Summarize(id, s.Envelopes[id])
		if err != nil || !SameSummary(current, before) {
			return refusal(rbrecord.StoreStale)
		}
		s.Envelopes[id] = e
		return nil
	})
	if err == nil {
		b.rememberChain(id, after.Entry, e.Stopped)
	}
	return err
}

// inWindow checks A7: not_before <= now < expires_at.
func inWindow(env *rbrecord.Envelope, now string) bool {
	notBefore, err1 := ParseTime(string(env.NotBefore))
	expires, err2 := ParseTime(string(env.ExpiresAt))
	at, err3 := ParseTime(now)
	return err1 == nil && err2 == nil && err3 == nil && !at.Before(notBefore) && at.Before(expires)
}

// keyOnFile checks the key part of A8: the configuration holds a key entry
// under the envelope's label that is an api-key, prepaid, with automatic
// top-up off, and the Transport holds a key under that label (KeyHolder).
// It answers that entry.
func (b *Broker) keyOnFile(c Config, env *rbrecord.Envelope) (KeyEntry, bool) {
	label := string(env.Credential.Label)
	key, ok := c.KeyEntries[label]
	return key, ok && key.Kind == "api-key" && key.Prepaid && !key.AutoTopUp && b.holdsKey(label)
}

// holdsKey tells whether the Transport holds a key under label; one that is
// no KeyHolder holds every key.
func (b *Broker) holdsKey(label string) bool {
	h, ok := b.deps.Transport.(KeyHolder)
	return !ok || h.HoldsKey(label)
}

// packInstalled checks the pack part of A8: the configuration installs the
// envelope's pack under its name with its digest.
func packInstalled(c Config, env *rbrecord.Envelope) bool {
	installed, ok := c.InstalledPacks[string(env.Generator.Pack)]
	return ok && installed == string(env.Generator.PackSHA256)
}
