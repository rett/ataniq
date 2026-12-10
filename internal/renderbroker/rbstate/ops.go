package rbstate

// The operations of formats.md section 14. Each one answers BROKER_DOWN while
// the broker is down. Every operation except Qualify (qualify.go), Operator
// (operator.go), Register (register.go, but for its successor checks),
// Launch (admit.go), Execute (execute.go) and Complete (revision.go) belongs
// to a later row and answers NotImplemented, so its cases keep failing until
// that row lands.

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
