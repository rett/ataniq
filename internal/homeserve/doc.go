// Package homeserve is the home's side of the gate: the implementation of
// homegate.Backend over the home's admitted store (enrollment.Store). It
// opens no socket, no file and no process; the command that serves the gate
// gives it the store, the pins and the ports below and runs it.
//
// The witness view is fresh while its age, measured on CLOCK_BOOTTIME from the
// instant the challenge was sent, is at most F (5 minutes), the real-time
// clock moved with the boot clock to within ClockSkewLimit (5 s), its status
// is active and it equals the ledger's checkpoint. Run refreshes it every
// RefreshEvery (60 s). A view that shows another session or a higher fence
// stops the store; the backend then refuses every request with witness-fenced
// and closes Fenced, and the command closes the store and exits.
//
// The witness reads the daemon causes (the one of ready and the one of a
// snapshot with a nonce) draw on one token bucket for the whole backend: 6
// reads, one more every 10 s of CLOCK_BOOTTIME. With the bucket empty the
// installed view is served with nonce_bound false. The refresh never draws on
// it.
//
// The activation record is read only through the injected reader, whose
// default is the activation package's Load, once per snapshot. The backend
// checks the members that are the home's (instance, home, witness, phase,
// epoch and, for a bind, scope) and keeps the highest epoch it accepted
// through the EpochStore port.
package homeserve
