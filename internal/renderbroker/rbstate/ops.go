package rbstate

import "ataniq/internal/renderbroker/rbrecord"

// The operations of formats.md section 14. Each one answers BROKER_DOWN while
// the broker is down. The state core implements the prefix of the deferred
// paths it owns (the handle, the slot-key lookup, the attempt's generation
// and the witness gate); everything past that, and every other operation
// except Qualify (qualify.go), Operator (operator.go), Register
// (register.go, but for its successor checks), Launch admission (admit.go,
// up to execution) and Execute (execute.go, up to the send), belongs to a
// later row and answers NotImplemented, so its cases keep failing until that
// row lands.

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
