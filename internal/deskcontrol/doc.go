// Package deskcontrol holds the daemon's memory of what each desk principal
// may control: the control connection of the principal, its control window,
// and the request for a window that waits for the owner's decision on the
// seat.
//
// The managed desk recovers locks, brake restrictions and quota spending
// through [Config.Recover]. Authority dies with the process. A decision for a request that
// this process does not know is void with no effect, which is how a daemon
// restart ends every window and request. The package decides; it neither
// speaks to the seat nor writes a journal. What happens is reported to the
// [Config].Sink as [Event]s, after the package's lock is released, so a
// journal or a seat notice can follow without a call back into the package.
// Each event carries a sequence number that the package assigns under its
// lock, so that a journal can order events that the sink receives after the
// lock is released.
//
// # Connections
//
// A [Desk] is the [clientapi.ControlGate] of a managed server and supplies
// its OnClose. A principal has at most one control connection: a second one
// is refused, and when the first holds a window or a request, that window is
// closed and the request withdrawn, so a competing process of the desk's UID
// cannot sit behind the owner's console. A view stream carries a token that
// the control connection obtained with [Desk.IssueView]; the token is single
// use and names one target at the exact launch checked at issuance.
//
// # Targets and launch IDs
//
// A [Target] and a [LaunchID] are opaque, comparable values. The package
// compares them for equality and nothing more; it does not parse them and it
// does not import the assignment package that makes them. A window names each
// of its targets at one full launch ID.
//
// # Windows
//
// A request ([Desk.Request]) draws a fresh short code and waits for
// [Desk.Decide]. Approval opens a window with a window epoch, an idle
// deadline of 30 minutes and an absolute deadline of 8 hours. The epoch only
// rises: it advances when a window opens or closes, so that nothing is
// authorized under an epoch that has passed. A window closes at a deadline,
// when its connection ends, from the console or the seat, or when a second
// control connection tries to open. Every call checks the deadlines first,
// and [Desk.Sweep] and [Desk.NextWake] let the daemon close a window on time
// when no call comes.
//
// A control operation passes [Desk.Authorize] before it may run; it changes
// nothing. A target the window does not hold, or holds at another launch ID,
// and an operation the window does not allow, are refused. The idle deadline
// only moves when [Desk.Effected] says that an admitted operation changed a
// lead.
//
// A start that launches a lead rebinds that one target to the launch the
// home's record names ([Desk.StartRebind]); a launch ID that changes by any
// other cause, or an ownership commit that changes the target, drops that one
// target ([Desk.LaunchChanged], [Desk.OwnershipChanged]) and holds its queued
// sends, and the window closes when no target is left. Nothing outside this
// package calls [Desk.LaunchChanged] yet: the daemon wires it in a later
// release. Until then a changed launch is caught by [Desk.Admit], which
// refuses a target the window holds at another launch ID, and by the start's
// recheck. A renewal
// ([Desk.RenewRequest]) replaces the window with a new epoch on the same
// connection, and every send queued under the old epoch is held. A renewal
// counts against the hourly cap of requests like any request, and it can only
// keep or drop targets: one the window does not hold is refused. A kept
// target must be at the launch the window holds it at, for the request and
// again at the decision.
//
// # Admission
//
// A control operation passes [Desk.Admit], under the same mutex that closes
// a window, locks the desk and (later) answers the dispatch gate, so an
// operation is either admitted under the open window or refused: there is no
// third case. The checks run in one order (a well-formed request; a command ID
// already admitted; not locked; the live control connection; the window at
// the epoch the console named; the target held at the exact launch ID, which
// is also the directory's; an operation the window allows; a home session for
// start, send and interrupt; the rate) and the first that fails refuses, with
// nothing written or spent. A pass appends one record to the
// [Config].Admissions log, durably, before the mutex is released; a log that
// fails admits nothing. The record holds the full launch ID the console
// named and the home session at admission ([Session], opaque), so that what
// runs later is bound to what the owner saw. The package keeps a bounded
// memory of command IDs: the same ID with the same binding answers its
// earlier [Admission] and [ErrAlreadyAdmitted] with no second record, a
// changed binding is [ErrCommandConflict]. An admitted operation stays
// admitted when its window then expires, closes or is locked: [Desk.Effected]
// finds no window and moves nothing, and the reply is a receipt
// ([Admission.Receipt]), never a refusal.
//
// # Refusals
//
// A refusal spends nothing: no rate, no command ID, no record, no idle move,
// no event. It is counted, as a separate signal: the principal's own refusals
// (a malformed request, a changed binding, a window, target or operation that
// does not fit, the rate, and the daemon's own through [Desk.NoteRefusal]) of
// the live control connection, while a window is open on it. Five of them
// within ten minutes close the window ([CloseRefusals]), in the call of the
// fifth, which still returns its own error. A refusal about the host (no home
// session, a failing log, a lock, another connection) does not count. The
// count belongs to the window: it starts at zero with a window, passes to a
// renewal and ends with the window. [Desk.StartRequest] is the part of a
// start request that this package decides: the window, the target at its
// launch ID, the operation and one request per target per two minutes.
//
// # Start rechecks
//
// A start is admitted, then the daemon asks the home to bind the launch, and a
// lock or a close can land in between. [Desk.RecheckStart] is the one check
// the caller makes twice, before the bind (a) and after its reply, before the
// launcher (b): not locked, the window of the admission still open on its
// connection at its epoch, the target still held at the admitted launch. It
// writes nothing; the caller turns a failure at (a) into "not done" with no
// home call, and at (b) into an abandoned launch with the reason.
//
// # Dispatch gate
//
// A send is admitted under a window and pasted later, when the fence finds
// the lead idle. Before the paste inject/command asks [Desk.GateDispatch]
// (the [DispatchGate] interface), under the same mutex, whether the epoch of
// the command is still the open window's, the target still in it at the
// launch the command names, the home session still the bound one, the view
// fresh and the turn rule satisfied (its verdict is an input: this package
// does not count turns). The first check that fails names the hold, one of the
// reasons of N4 3.3, and a pass is only an answer: the gate holds and pastes
// nothing, and a close after a pass lets that dispatch finish under its
// admission. The package remembers, per principal and bounded, why each of its
// windows ended, and per window why each target left it.
//
// # Break-glass
//
// Root may open a window without a card, from the daemon's root admin socket
// ([Desk.BreakGlass]), on a principal's live control connection named by its
// hash ([Desk.Connections] lists them, with hashes and never IDs). A
// break-glass window allows stop only, when the built phase holds it, and
// never start, send or interrupt, whatever the built phase holds. It lasts 1
// to 30 whole minutes: its idle and absolute deadlines are both that far from
// its opening. It is refused while the desk is locked or while a window is
// open or a request waits on the connection, and each target is held at the
// launch the directory gives at the opening. The caller's log writes its
// record under the mutex before the window is installed; a log that fails
// opens nothing, and the opening reports no [Event]. After that it is an
// ordinary window ([Window].BreakGlass says what opened it): it is
// authorized, admitted, held and closed as any other, but it is never
// renewed.
//
// # Lock and brake
//
// A lock ([Desk.LockFromConsole], [Desk.LockFromSeat]) closes the window,
// withdraws the request, ends every connection of the principal (control and
// view streams, through [Config].EndConn, which is required) and refuses new
// requests until [Desk.Unlock]. The brake ([Desk.Brake]) is the view tier's
// one stop: it needs no window, works while the desk is locked, and has an
// hourly budget and a spacing per target. [Desk.BrakeOff] (root's) and
// [Desk.BrakeOffFromSeat] (the seat's, which names itself) switch it off for
// the desk, which only reduces what the desk can do. A lock instance
// ([State].LockGen, [State].LockedAt) begins when a desk that is not locked is
// locked, brake off or not, or loses its brake; [Desk.UnlockAt] lifts only
// the instance a card was raised for.
package deskcontrol
