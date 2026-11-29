// Package deskcontrol holds the daemon's memory of what each desk principal
// may control. It starts with the control connection of the principal and the
// view streams that hang from it.
//
// It is the state behind the managed desk. All of it lives in memory and
// dies with the process. The package decides; it neither speaks to the seat
// nor writes a journal. What happens is reported to the [Config].Sink as
// [Event]s, after the package's lock is released, so a journal or a seat
// notice can follow without a call back into the package. Each event carries
// a sequence number that the package assigns under its lock, so that a
// journal can order events that the sink receives after the lock is
// released.
//
// # Connections
//
// A [Desk] is the [clientapi.ControlGate] of a managed server and supplies
// its OnClose. A principal has at most one control connection: a second one
// is refused and the seat is told, so a competing process of the desk's UID
// cannot sit behind the owner's console. A view stream carries a token that
// the control connection obtained with [Desk.IssueView]; the token is single
// use and names one target.
//
// # Targets and launch IDs
//
// A [Target] and a [LaunchID] are opaque, comparable values. The package
// compares them for equality and nothing more; it does not parse them and it
// does not import the assignment package that makes them.
package deskcontrol
