// Package leadlifecycle is the lead daemon's logic for starting, stopping and
// reconciling lead roles and the coordinators of their features. It sits on
// three other packages: leadregistry, the durable record; leadunit, the
// manager of one transient unit per role; and leadrole, the role names.
//
// # Two modes
//
// The registry's header version picks the mode of a [Controller], and no
// option does. A scratch registry (version 1 or 2) is run through a user-scope
// [leadunit.Manager] ([Options].Manager) with the legacy unit names, as
// described below. A managed registry (version 3) is run through the root
// launcher ([Options].Launcher, the seam of [Launcher] and [LaunchUnits]) with
// the derived unit names of its dispatch index; it takes no Manager, and a
// scratch registry takes no Launcher, so [New] refuses either mix with an error
// that wraps [ErrCrossMode]. This package never imports the launcher client:
// the composer adapts it with [LauncherFuncs]. In managed mode Stop and
// Reconcile act on the dispatch index (see below), and Start, StartAt,
// SettleLaunch, MarkStalled and ClearStalled refuse with [ErrManagedNotBuilt]
// before anything is read or written: a managed role is started by
// [Controller.StartBound] from the home's signed launch record, through the
// home client ([Options].Home, the seam of [Home]), and stopped by Stop or by
// [Controller.StopLaunch], which names it at its full launch ID. A scratch
// registry takes no Home, and refuses StartBound and StopLaunch with
// [ErrCrossMode].
//
// # The managed start
//
// StartBound starts a managed role from the home's signed record, in an order
// that nothing reorders. Its pre-checks (the role, its state, no open entry of
// the dispatch index, the parent rules, the holder binding and the preflight)
// cost nothing when they refuse. The caller's recheck (a) runs, then the home
// binds the launch (the request is built from the registry: the define's key,
// head and public digest, the role, a coordinator's lead launch, the profile
// digest; the caller adds only its request ID and the seat decision), then the
// caller's recheck (b). The record's launch-begin is written in both branches
// of recheck (b), so the registry never falls behind the home's launch log: a
// failed recheck closes the launch abandoned with its reason. The record is
// then checked against the caller's holder and by the home client just before
// the launcher (its window and its session): a record past its window is
// closed expired-unsent, one of a replaced session abandoned, and the next
// start, with a new request ID, binds under the new session and supersedes it.
// The start then crosses the admission boundary, built once over the home
// client's live source: assignment.Admit compares the row and the live facts
// with the record's head, session, launch and route, so a source that has not
// seen the launch-begin refuses the start. Only an admitted start reaches the
// inner boundary, which writes the holder's dispatch entry requested, synced,
// and asks the launcher once to start the holder unit. Every refusal after the
// bind closes the launch, with both of its entries bound, and shows the role
// stopped with that proof; nothing was requested.
//
// The registry's launch-begin (with the home's request ID inside the signed
// record), the dispatch index's requested stage and the launcher's record of
// the names it consumed are the executor journal of a launch: a durable claim
// keyed by the launch before the irreversible call, an uncertain outcome
// (a lost reply, a failed observation) kept pending with the holder requested
// and the role unknown before any reply, and no second start after a restart,
// because a pending launch refuses the next start and the launcher refuses a
// name it consumed. The stop resolves an uncertain launch through the dispatch
// index, by fence. The workload unit is not started here.
//
// StopLaunch is Stop for a role named at its full launch ID: the launch is
// compared with the registry's record only, and a launch that is not the
// role's current one is refused with [ErrLaunchMismatch], writing nothing and
// asking nothing. Neither stop ever asks the home, the live source or the
// admission boundary.
//
// # The managed stop
//
// Stop of a managed role acts only on the names the registry's dispatch index
// holds: every open entry of the role (requested or observed) and both entries
// of its current launch, oldest launch first, a launch's workload before its
// holder, and for a lead the coordinators with an open entry under one of its
// launches (a coordinator shown stopped may still hold one). Every unit call
// goes through the handle bound to that entry's own signed record, so a name
// the index does not hold cannot be addressed: an ataniq-m2- unit that no entry
// names, and a unit of a legacy name, get no call and no signal, and the stop
// never reads a unit's description, epoch, intent or ownership. It never asks
// the home or the witness and never calls Admit.
//
// A name that was never asked of the launcher (bound) needs no call. A name
// requested with nothing observed is first asked of the launcher: never
// consumed or never sent is closed never-sent with no fence and no inspection;
// consumed and sent is fenced, and closed fenced when nothing is loaded (its
// go-file is gone, so a request still on its way can never run it), or, when
// the unit is loaded, written observed before any signal. An observed name is
// inspected: not loaded, its recorded control group is proven empty and the
// entry written gone; loaded, it must be that name, alone, under the recorded
// invocation, and then gets SIGTERM, a wait of TermWait, SIGKILL if needed, and
// the proof (not loaded and the recorded control group empty) before gone is
// written. A signal always names the recorded invocation. A loaded unit that is
// not the recorded one (another invocation, a name that is not alone, a refusal
// of the launcher as unbound) gets no further signal and one more inspection; its
// entry stays open, so that the launcher keeps refusing a start while a
// predecessor is open, and the role is shown unknown with the reason
// unbound-unit. A launcher that stays unavailable for the proof bound leaves the
// role unknown (stop-unproven). A pending launch intent is settled before the
// role is stopped: adopted with the observed holder's evidence, or abandoned
// when its holder closed without a unit. The role is stopped only when every
// target is closed: the proof of an old launch's name never marks a role
// stopped while a successor's name is open.
//
// # The managed reconcile
//
// Reconcile of a managed registry reports and does nothing else. Each role has
// one line; a role that holds an open entry of the dispatch index lists each
// name, its stage and what an inspection through its own handle shows (not
// loaded, loaded and matching what the entry recorded, or unbound). It never
// signals, fences, observes or starts, asks no consumed question, writes
// nothing to the registry, acknowledges no cut of the journal and reads no unit
// description; a launcher that does not answer gives ActionUnavailable for the
// role. What is open is for an explicit Stop to close, and the launcher keeps
// refusing a start of the role while it is. A unit that no entry names is not
// looked for, since the launcher has no operation that lists units, and gets no
// signal.
//
// # What it does
//
// A [Controller] has three operations.
//
// Start launches a role. It refuses unless the role is defined, run by
// ataniq and admitted by the registry (shown state desired, stopped or ended,
// no pending launch intent), and unless the [Preflight] passes. Before
// anything is journaled it applies the replacement rule: the unit name must
// not be loaded, and the control group of the previous epoch must be proven
// empty (the boot identity having changed is proof in itself). Only then does
// it journal the launch intent, build the command with a [HolderCommand], and
// call the manager's Start once. It never retries a Start and never waits for
// readiness. A start that succeeds records the outcome launched; the shown
// state stays starting. The shown state ready is never set by this package: it
// needs observations of the holder that this package does not have (the one
// exception is ClearStalled, below, which gives back a ready that an observer
// had set).
//
// Stop sets the desired state to stopped, asks the delivery side to quiesce
// through [Quiesce], settles a pending launch intent as far as it can, sends
// SIGTERM to the control group of the invocation it recorded, waits 2 s for
// the group to empty, sends SIGKILL if it did not, and then waits up to a
// bound for the proof: the unit not loaded (or loaded with another
// invocation) and the control group of the stopped invocation proven empty.
// With the proof the role is stopped, with a proof text naming the invocation
// and the control group; without it by the bound the role is unknown. Stop
// never signals a unit that is not ours, and never types into a session. A
// unit of ours that the record does not name is signalled only when its epoch
// is older than the registry's and its epoch and intent are a launch the
// registry recorded and left pending or abandoned: that is a start request that
// landed late, after its reply was lost. A unit of an older epoch with an intent
// the registry never recorded is never signalled.
//
// Reconcile compares the registry with the manager for every role the daemon
// runs. It starts nothing and signals nothing, ever. It adopts a running unit
// of ours that the journal says is ours, resolves a role whose unit is gone
// when it can prove it (stopped after a reboot, ended after the holder went
// away) and shows unknown where it cannot. It returns a [Report] with one line
// per role: what it was, what it is, and why.
//
// SettleLaunch runs the same settle rules for one role that holds a pending
// launch intent, under the role's lock, at any time: a daemon calls it when the
// late-start window of an intent that Reconcile left pending has passed
// ([Controller.LaunchDeadline]). It is the Reconcile's code and adds no rule: a
// role with a loaded unit, a control group not proven empty or a window still
// open is not settled to stopped, and it starts nothing and signals nothing.
//
// # Coordinators
//
// A coordinator is a role of its own, one per feature of a project, with its
// own unit, epoch (the instance number) and evidence. Start launches it only
// under a live parent lead, which the registry enforces and Start checks first
// so that a refusal changes nothing (ErrParentNotLive wraps the registry's
// refusal), and passes the lead's unit name as [leadunit.Spec].Parent, so that
// the unit is bound to the lead's. The replacement rule applies to the
// coordinator's own unit and evidence exactly as to a lead's, and every reply
// lost, unit exists and failure path of a lead is the coordinator's too. The
// [HolderCommand] is the same interface; the role tells the kinds apart. A
// start that the manager takes without a unit ever being loaded because the
// parent unit is no longer live ends without a unit: the outcome failed is
// recorded and the coordinator is stopped with the proof of the absent unit, or
// unknown without it. A start that the manager refuses with a lost reply naming
// the missing parent is a lost reply like any other: the real manager cannot
// tell a refusal from a request that may still land, so nothing is assumed, the
// intent stays pending and the coordinator is unknown (ErrLaunchUncertain),
// until Reconcile or Stop proves the absence after the late-start window. A
// lead is not started while a coordinator recorded under an earlier epoch of it
// is not proven stopped (ErrCoordinatorNotStopped). Stop of a lead first stops
// each of its coordinators that is not proven stopped, one after the other, by
// the same sequence as for a lead (SIGTERM, 2 s, SIGKILL, the proof), each
// recorded in the registry, and then the lead itself. A coordinator that cannot
// be proven stopped is shown unknown, or left as recorded when the manager or
// the registry did not answer its stop, and is named in the error (a
// *[CoordinatorsError]); the lead is stopped all the same, and a later Start of
// the lead is refused until the coordinator is stopped with proof or the owner
// decides. The coordinators are listed once more after the lead's own stop,
// because one may have been started in between (the lock of the lead does not
// serialise a Start of its coordinator, which takes only its own); once the
// lead has left its live states the registry admits no new one, so the second
// listing is complete, and a coordinator found in it is stopped, or named, like
// the others (a coordinator instance the first pass named is not stopped again,
// and is no longer named when it was proven stopped in between; a later
// instance of the same role is stopped). Stop of a lead returns nil only
// when it did the second listing: after the lead's proven stop the listing runs
// on a context of its own, which the caller's cannot end, so a caller that gave
// up in the meantime still has a coordinator of that gap named. When the lead's
// own stop failed (so that it may still be live and a coordinator may still be
// admitted under it) the result is an error in any case, and the listing is
// done on the caller's context if that still runs. A listing that fails partway
// (the caller's context ended, or the registry failed) still returns, in the
// error, the coordinators it had named. Stop of a coordinator stops only that
// coordinator. Because the units are bound, a coordinator may be stopping
// already when it is signalled; the manager's not-loaded and invocation-changed
// answers lead to the proof as for a lead. MarkStalled records that a
// coordinator has stopped making progress, an observation that a detector
// outside this package supplies; the method is the whole interface.
// ClearStalled returns the coordinator to its live state when the same instance
// is still running (the unit inspected has the recorded epoch, intent and
// invocation, and is running), and shows it unknown otherwise. The live state
// is the one it was stalled from (ready or degraded; starting, which only a
// launch can show, comes back as degraded), as MarkStalled recorded it in the
// reason; this package shows ready only by giving back what an observer had
// set. A stalled coordinator is never replaced by Reconcile or by Start: it is
// stopped (Stop, with proof, which is what
// [leadregistry.Registry.CoordinatorStopped] asks for the instance) and then
// started again as instance n+1. After a daemon restart Reconcile keeps a
// stalled coordinator stalled while its unit is live and ours.
//
// Reconcile treats a coordinator as it treats a lead, and also against its
// parent, which it settles first in the same call. A coordinator whose parent's
// epoch is no longer the one it recorded, or whose parent is not live (a parent
// shown starting whose own launch failed or was given up is not live, as for a
// start), has ended with its parent: with its unit proven absent it is ended
// (reason parent-epoch-ended, with the proof); with the unit still loaded it is
// reported orphan-coordinator and shown unknown, because Reconcile never
// signals, and an explicit Stop ends it. A parent that cannot be read from the
// registry (an error, not a parent that is not defined) is "cannot tell", not
// "live": the coordinator is reported unchanged (reason parent-unreadable),
// neither adopted nor ended, and Reconcile returns the registry's error. After
// a reboot it is stopped, as a lead is, and nothing is started. The lines of
// the report carry the kind of the role and, for a coordinator, its feature and
// parent.
//
// A coordinator has no seat, no approval and is no handoff target: nothing here
// gives it authority.
//
// # What it keeps in memory
//
// Nothing that would be lost in a crash. The only state besides the registry
// is a lock per role, so that two operations on one role do not interleave
// (operations on different roles run in parallel), and two flags: one says
// the registry's recovery report was already acted on in this process, and
// the other that the acknowledgement of it is still due, because the pass
// acted on every role but the acknowledgement was not written, so that a
// later pass in the same process writes it again without acting on the cut
// again. Every state change goes through the registry before the next unit
// call that depends on it, and the launch intent is journaled before the first
// unit call.
//
// The flags are a convenience of one process. What outlives a crash is the
// registry's own record: once Reconcile has acted on a cut of the journal for
// every role it journals the acknowledgement of the cut
// ([leadregistry.Registry.AcknowledgeRecovery], with a note saying what was
// done), so that a later daemon does not show healthy roles unknown again. A
// daemon that dies between acting and acknowledging, or that could not act on
// every role because the manager did not answer, leaves the cut
// unacknowledged, and the next daemon treats it again, conservatively. The
// registry reports an unacknowledged cut also after it is reopened: the report
// goes away only with the acknowledgement.
//
// # Where the registry's rules win
//
// The registry's transition table is stricter than the lifecycle text in a few
// places. Where it is, the package does what the table allows and stays
// conservative:
//
//   - A role shown unknown cannot return to starting, ready, degraded or
//     stopping. A reply-lost launch that is adopted later (by Reconcile, or by
//     Stop) is therefore recorded as adopted, but the role stays shown unknown
//     until it is stopped with proof or the owner decides. Stop does not show
//     stopping for an unknown role; it goes from unknown straight to stopped
//     or stays unknown.
//   - While a launch intent is pending, the registry refuses stopped, ended and
//     an owner decision. The pending intent of a lost reply (the unit is not
//     loaded) is therefore left pending, with the role shown unknown and the
//     reason launch-reply-lost. Reconcile (or a later Stop) closes it as
//     abandoned only once the late-start window and its margin have passed
//     with the unit still not loaded and its control group empty, or at once
//     when the boot changed (the next bullet); a unit that lands afterwards is
//     stale, is reported by Reconcile, and Reconcile never signals it. An
//     explicit Stop does: it ends a stale unit of ours that has the
//     record's epoch and intent, or an older epoch whose launch the registry
//     recorded and left pending or abandoned, which is the owner's way out when
//     the window did not hold. A unit of an older epoch with an intent the
//     registry never recorded gets no signal.
//   - A launch intent carries the boot identity. Every launch journals the boot
//     identity the manager reported before the intent
//     ([leadregistry.Registry.BeginLaunchWith]), and the intent uses it for
//     this: to tell whether the machine booted again since the intent. A pending
//     intent (a lost reply, or a daemon that died between the intent and the
//     outcome) whose unit is not loaded on another boot than that one is
//     closed as abandoned and the role stopped at once, without waiting for
//     the window: the boot changed, which is the proof. (For a role shown
//     unknown for a cut of the journal only the intent is closed, and the role
//     stays unknown.) An intent with no boot identity (one journaled by a
//     registry caller that gave none) or with no boot identity from the
//     manager is settled by the window only. The boot identity is read by the
//     replacement-rule Inspect, before the intent is journaled and before the
//     unit call; that is sound because one daemon process cannot outlive a
//     reboot, so the boot cannot change between the read and the call within
//     one process.
//
// # What it does not prove
//
// The package proves nothing about systemd, processes or control groups: it
// acts on what the [leadunit.Manager] answers, and the tests run against
// [leadunit.Fake], which is a model written from the contract. It does not
// read the lock files, does not look at the holder, and has no view of
// readiness or of a turn in progress. The late-start window is a heuristic, not
// a bound. The manager's call timeout limits how long the caller waits for a
// reply, not when systemd executes a request that is already on the bus, so a
// request can land after the window, even after a newer epoch has run. The
// window only decides when Reconcile stops waiting for a start that may still
// land; the stale-unit path (Reconcile reports it, Stop ends it) is what
// handles a request that lands later.
//
// The window is counted from the time the registry stamped on the launch
// intent and compared with the controller's clock, so the registry's Now and
// [Options].Clock must be one time source; the package cannot check it, and
// two sources that differ make the window shorter or longer than configured.
// The registry stamps the intent before the holder command is built and the
// request is sent, so the window counted from the send is shorter than
// configured; [Options].LateStartMargin (default 10 s) is added to cover that
// and a step of the wall clock. Across a restart only the wall clock exists,
// so a step of it (a time adjustment, a suspend and resume) can still close
// the window early or hold it open; the margin covers a small step only.
// A margin of zero means the default; [Options].NoLateStartMargin asks for none.
// The window and the margin are added to the intent's time one after the other
// and the end of the window is cut at 100 years, so that a large option cannot
// wrap around into the past and close the window at once.
//
// A unit is taken as the role's own from its description alone: the epoch and
// the intent that [leadunit.State] reads back from it. Any process of the same
// user can create a unit with such a description, so the description is not
// proof of origin, and this package has no other. Unit names are derived from
// the project (and feature) only, not from the Ataniq state folder, so two
// state folders of one user would share unit names and each would see the
// other's units as its own, with epochs that mean nothing to it. The daemon is
// one per user by assumption; nothing in this package enforces that (the
// daemon's own lock is another package's). An explicit Stop of a unit of ours
// with an older epoch than the registry's, which is how a start request that
// landed late is ended, signals it only when its epoch and intent are a launch
// this registry recorded as pending or abandoned. A second installation
// therefore looks like a stale unit only if its epoch and intent happen to be
// ones this registry recorded, which random intents make negligible; the
// description is still not proof of origin, so the behaviour is a limit, not a
// guard.
//
// # Status
//
// The package is provisional and unqualified: its names and behaviour may
// change until a qualification run on the real manager and the real holder
// has covered it.
package leadlifecycle
