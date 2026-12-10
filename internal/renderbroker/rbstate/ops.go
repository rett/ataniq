package rbstate

// The operations of formats.md section 14. Each one answers BROKER_DOWN while
// the broker is down. Every operation except Qualify (qualify.go), Operator
// (operator.go), Register (register.go, but for its successor checks),
// Launch (admit.go), Execute (execute.go), Complete (revision.go), Status
// (status.go), Receipts and Output (read.go), Stop (stop.go), Reconcile
// (reconcile.go), JobLookup (lookup.go) and Import (import.go) belongs to a
// later row and answers NotImplemented, so its cases keep failing until that
// row lands.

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
