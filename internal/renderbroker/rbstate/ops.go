package rbstate

// The operations of formats.md section 14, each in its own file: Qualify
// (qualify.go), Operator (operator.go), Register (register.go), Launch
// (admit.go), Execute (execute.go), Complete (revision.go), Status
// (status.go), Receipts and Output (read.go), Stop (stop.go), Reconcile
// (reconcile.go), JobLookup (lookup.go), Import (import.go), Release
// (release.go) and Restart (broker.go). Each one answers BROKER_DOWN while
// the broker is down. What a later row builds (parts of Register, the
// per-envelope startup checks and recovery of Restart) answers
// NotImplemented, so its cases keep failing until that row lands.
