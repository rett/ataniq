// Package homeserve is the home's side of the gate: the implementation of
// homegate.Backend over the home's admitted store (enrollment.Store). It
// opens no socket, no file and no process; the command that serves the gate
// gives it the store, the pins and the ports below and runs it.
//
// It judges the conditions of a launch (N1 section 1.3) inside the store's
// IssueFunc, under the store lock, after the store has answered a known request
// ID from its log: the form of the request (the unit is always null, the home
// derives it), the row and its holder (conditions 1 to 3), the managed
// activation record (condition 5), the freshness of the installed witness view
// (condition 6), the predecessor and the registry's sequence (condition 7) and
// the decision rule (condition 9). The store fills, seals and syncs the record
// (condition 8). The first condition that fails decides the refusal, and a
// refusal writes nothing.
//
// The witness view is fresh while its age, measured on CLOCK_BOOTTIME from the
// instant the challenge was sent, is at most F (5 minutes), the real-time
// clock moved with the boot clock to within ClockSkewLimit (5 s), its status
// is active and it equals the ledger's checkpoint. Run refreshes it every
// RefreshEvery (60 s). A view that shows another session or a higher fence
// stops the store, and a read that finds the slot retired stops it as well,
// under the store lock, so a bind already issuing commits before the
// retirement is decided and none after it; the backend then refuses every
// request, and every bind still waiting on the store, with witness-fenced and
// closes Fenced, and the command closes the store and exits.
//
// The witness reads the daemon causes (the one of ready and the one of a
// snapshot with a nonce) draw on one token bucket for the whole backend: 6
// reads, one more every 10 s of CLOCK_BOOTTIME. With the bucket empty the
// installed view is served with nonce_bound false. The refresh never draws on
// it.
//
// The activation record is read only through the injected reader, whose
// default is the activation package's Load, once per snapshot and once per
// new bind-launch request, under the store lock. The backend checks the members that are the home's (instance,
// home, witness, phase, epoch and, for a bind, scope) and keeps the highest
// epoch it accepted through the EpochStore port.
package homeserve
