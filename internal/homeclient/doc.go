// Package homeclient is the daemon's side of the home gate: it checks what the
// version 3 registry holds against the pins, talks to the home through
// internal/homegate, catches the registry up with the home's launch log, and
// decides whether a managed start may go on. It starts nothing: the package has
// no start call, no systemd call and no launcher call but the consumed-name
// query, and any launch path stays behind the signed go.
//
// Two checks, kept apart (N1 section 2.8).
//
// The serve check ([Client.ServeCheck]) needs no home and no witness. It
// verifies every launch binding the registry holds against the pinned home
// key, the log, the daemon's instance and the chain of sequences. It is the
// only start-up refusal: a registry that fails it ([ErrServeCheck]) cannot be
// served. When it passes, [Client.View] and [Client.StopRecord] work for every
// launch the registry holds, whatever the home or the witness is doing. Every
// later read of the registry verifies it again: a line that fails then stops
// serving, and every start is refused serve-check with the failure, while
// stops and the view keep the launches that verify before it.
//
// The launch check ([Client.LaunchCheck], once; the retry loop is the
// composition's) is per effect. It dials the home socket, checks the home's
// user id before it writes a byte, runs the homegate handshake, takes a
// snapshot with a fresh nonce, judges the witness view's age and receipt
// through the [Witness] port, catches the registry up and compares the
// activation digest. Until it passes, starts are refused with the reason
// ([Client.StartAllowed]); nothing else is.
//
// Catch-up runs whenever the home answers, whatever the age of the view or
// the activation: every record the home signed above the registry's last is
// fetched, verified and written as a launch-begin, so the brake has a record
// to stop by. A record whose units were never made is closed as abandoned
// (never-sent); a record whose unit exists or whose name was consumed is
// recorded and its key inhibited. Evidence of a rolled-back home or registry
// (the registry ahead of the log, two or more records behind, a unit without a
// record) inhibits starts and raises an owner disposition through [Notices];
// it never stops serving. That evidence is written before the launch-begin it
// judges, so a write that fails part way loses none of it. A launch whose
// supersedes names an outcome the registry lacks gets that outcome, marked as
// recovered from the log.
//
// A stop needs only the registry's record of the exact launch and the
// launcher's VerifyForStop: [Client.StopRecord] never dials and never needs a
// snapshot or a fresh view.
//
// The home allocates every launch identity (role epoch, intent and unit);
// the client only checks and records. [Client.Bind] sends bind-launch through
// the one lane, retries a lost request with the same request id, checks that
// the signed record is the one that was asked for and that it names the home
// session the launch check judged, and returns it. It never
// writes the launch-begin of a valid record: that is the caller's, after its
// second recheck. It writes one only for a record that came back after its
// start window, as expired-unsent.
//
// The live source ([Client.LiveSource]) is the admission boundary's read of
// the live facts at a start: it reads the client's latest verified snapshot
// and writes nothing to the registry itself. A fork that it finds is recorded
// in the client and reported to the owner, as the catch-up does. The row of
// the target's key comes from the snapshot; the
// launch, its key, generation and binding ID come from the registry's
// verified copy of the home's launch log (the latest launch of the target's
// role, whatever its outcome); the session is the one whose ready the witness
// view was judged against, written by [SessionText]; the one route is
// [RouteHome]. The caller names the key, the role and the log sequence the
// read must reach with [WithTarget]; a read without one is refused. When the
// snapshot is behind that sequence or the registry's last, the source takes
// one [Client.Refresh] on the open connection, never a dial and never a
// second, and a snapshot still behind is [ErrSnapshotBehind]. A stale witness
// view is not a reason to refresh: the refusals of [Client.StartAllowed]
// apply in its order, for a send as for a start. The source never sets the
// bound members of the live facts: the caller takes BoundLaunch and
// BoundSession from the request, and the boundary overwrites them. A stop is
// not an effect start and never calls it.
//
// The case left to root: a registry behind the log while the home is down.
// The daemon has no record for the newer units, so their stop is root's.
//
// Everything the package needs from the rest of the daemon (the registry, the
// unit inspector, the launcher's consumed-name record, the witness receipt,
// the clock and the owner notices) comes through the small interfaces of
// ports.go, which the managed composition implements. No path of the host is
// named here: the socket folder comes from internal/hostlayout. The package
// has no build constraint.
package homeclient
