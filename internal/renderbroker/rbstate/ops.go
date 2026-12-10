package rbstate

import "ataniq/internal/renderbroker/rbrecord"

// The operations of formats.md section 14. Each one answers BROKER_DOWN while
// the broker is down. The state core implements the prefix of the deferred
// paths it owns (the handle, the slot-key lookup, the attempt's generation
// and the witness gate); everything past that, and every other operation,
// belongs to a later row and answers NotImplemented, so its cases keep
// failing until that row lands.

// Qualify stores an owner qualification record (section 5).
func (b *Broker) Qualify(record []byte) Answer { return b.unimplemented("qualify") }

// Register registers an envelope (section 5).
func (b *Broker) Register(record []byte) Answer { return b.unimplemented("register") }

// Launch admits and runs, or with deferred only admits, a launch (section 6).
func (b *Broker) Launch(record []byte, deferred bool) Answer { return b.unimplemented("launch") }

// Status answers render-status/1; with deferred it starts a poll and returns
// its handle (section 9).
func (b *Broker) Status(record []byte, deferred bool) Answer { return b.unimplemented("status") }

// Receipts answers render-receipts/1 (section 9).
func (b *Broker) Receipts(record []byte) Answer { return b.unimplemented("receipts") }

// Output answers render-output/1 (section 9).
func (b *Broker) Output(record []byte) Answer { return b.unimplemented("output") }

// Stop answers render-stop/1 (section 9).
func (b *Broker) Stop(record []byte) Answer { return b.unimplemented("stop") }

// Reconcile applies render-reconcile/1 (section 9).
func (b *Broker) Reconcile(record []byte) Answer { return b.unimplemented("reconcile") }

// JobLookup answers render-job-lookup/1 (section 9).
func (b *Broker) JobLookup(record []byte) Answer { return b.unimplemented("lookup") }

// Import checks a ledger presented for an envelope (section 7.4).
func (b *Broker) Import(envelopeID string, receipts [][]byte) Answer {
	return b.unimplemented("import")
}

// Operator applies an operator change: key entries or a whole configuration
// (section 1).
func (b *Broker) Operator(change []byte) Answer { return b.unimplemented("operator") }

// Release applies render-release/1 (section 7.4).
func (b *Broker) Release(record []byte) Answer { return b.unimplemented("release") }

func (b *Broker) unimplemented(op string) Answer {
	end, refused := b.begin()
	if refused != nil {
		return *refused
	}
	defer end()
	return notImplemented(op)
}

// Execute runs a deferred admission. Through the state core: the slot-key
// lookup, the attempt, its generation (an admission of an earlier process is
// STALE_OPERATION, vector 24g) and the witness gate, all before any provider
// call and changing nothing.
func (b *Broker) Execute(envelopeID, attemptID string) Answer {
	end, refused := b.begin()
	if refused != nil {
		return *refused
	}
	defer end()
	defer b.Serialize(envelopeID)()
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
	case !b.Current(a):
		return Refuse(rbrecord.StaleOperation)
	}
	if code := Gate(v.Store, v.Witness, envelopeID, b.now()); code != "" {
		return Refuse(code)
	}
	return notImplemented("execute")
}

// Complete finishes a deferred operation by its handle. Through the state
// core: the handle (another process's is STALE_OPERATION before any lookup,
// vector 24h), the slot-key lookup, the attempt and the witness gate, all
// before any provider call and changing nothing.
func (b *Broker) Complete(handle string) Answer {
	end, refused := b.begin()
	if refused != nil {
		return *refused
	}
	defer end()
	d, code := b.Handle(handle)
	if code != "" {
		return Refuse(code)
	}
	defer b.Serialize(d.Envelope)()
	v, err := b.load()
	if err != nil {
		return failed(err)
	}
	e, slot := LookupSlot(v.Store, v.Witness, d.Envelope)
	if slot != SlotFound {
		return Refuse(slot.Code())
	}
	if _, ok, err := e.Attempt(d.Attempt); !ok || err != nil {
		return Refuse(rbrecord.StoreStale)
	}
	if code := Gate(v.Store, v.Witness, d.Envelope, b.now()); code != "" {
		return Refuse(code)
	}
	return notImplemented("complete")
}
