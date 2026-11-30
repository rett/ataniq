// Package deskcontrol holds the daemon's memory of what each desk principal
// may control: the control connection of the principal, its control window,
// and the request for a window that waits for the owner's decision on the
// seat.
//
// It is the state behind the control windows of the managed desk. All of it
// lives in memory and dies with the process: a decision for a request that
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
// use and names one target.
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
// sends, and the window closes when no target is left. A renewal
// ([Desk.RenewRequest]) replaces the window with a new epoch on the same
// connection, and every send queued under the old epoch is held. A renewal
// counts against the hourly cap of requests like any request, and it can only
// keep or drop targets: one the window does not hold is refused. A kept
// target must be at the launch the window holds it at, for the request and
// again at the decision.
//
// # Lock and brake
//
// A lock ([Desk.LockFromConsole], [Desk.LockFromSeat]) closes the window,
// withdraws the request, ends every connection of the principal (control and
// view streams, through [Config].EndConn, which is required) and refuses new
// requests until [Desk.Unlock]. The brake ([Desk.Brake]) is the view tier's
// one stop: it needs no window, works while the desk is locked, and has an
// hourly budget and a spacing per target. [Desk.BrakeOff] switches it off for
// the desk, which only reduces what the desk can do.
package deskcontrol
