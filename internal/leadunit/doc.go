// Package leadunit is the interface through which the daemon manages one
// transient systemd user unit per lead role, and a scriptable fake of it.
//
// # What it is
//
// A [Manager] starts, inspects, signals and proves empty one unit. A [Spec]
// says what to start: the unit name, the epoch and intent id that the unit's
// description carries (see [Spec.Description] and [ParseDescription]), the
// command, the working directory, an explicit environment and a closed set of
// extra hardening properties. [FixedProperties] lists the properties every
// unit gets, in one place for the real manager and for the documentation. A
// [State] is what an inspection or a start returns, with the invocation id and
// the control group identity that tie a later signal or proof to one run of
// the unit. A [Spec] may name a Parent, the unit this one is bound to (the
// coordinator of a lead is bound to the lead's unit): [BoundProperties] lists
// the three properties that binding sets, and [State] reads the parent back
// where the manager can. A [Spec] may also carry [Limits]: a memory, a swap and
// a task limit with the bounds [Spec.Validate] holds them to, which
// [LimitProperties] lists as the properties they set; a [Spec] with none sets
// no such property. [Fake.UnitLimits] shows a test the limits a unit was
// started with.
//
// The package holds no systemd call and no process, opens no file and no
// socket, and a bound spec carries descriptors its caller opened. The real
// manager lives elsewhere and implements [Manager]; [Fake] is an
// in-memory implementation for tests, together with [Clock] and [FakeClock],
// which a lifecycle that waits on the manager needs in order to be tested
// without real time.
//
// # Bound units
//
// The managed launch of a role runs two one-use units, a holder and a
// workload, that carry a [Bound]: the U1 tuple of the launch and the purpose.
// Their names derive from the tuple through internal/unitid, and
// [Spec.Validate] refuses any other name, so a name is valid because of the
// tuple and no function here computes one. A bound spec also carries User,
// Group, Slice, GoFile (the ConditionPathExists of the one-use unit) and the
// descriptors of its [Stdio], and a workload may carry one supplementary group
// ([Spec.SupplementaryGroups], the launcher's render gate group);
// [ManagedProperties] lists all but the descriptors as properties. A workload
// also must carry its network limit ([Network]), the address prefixes its control
// group is denied and allowed, which [NetworkProperties] lists as the two
// properties it sets; a holder never has one. Neither the supplementary group
// nor the network limit is part of what [MatchBound] compares: both are set at
// the start and are no part of the unit's identity. A spec without Bound is a
// scratch lead's: it keeps its legacy name and its v1 description, and a unit
// of a legacy name is never taken for a managed one.
//
// The description of a bound spec is display text for people: it is never
// parsed, [ParseDescription] gives ok false for it, and it proves nothing. What
// shows a loaded unit to be the unit of a launch is [MatchBound], the check
// before any signal: the name, the single name of the unit, a transient unit
// without unit file or unallowed drop-in, the slice, the user and the parent,
// each read from the [State] fields an inspection gives. A mismatch, or a
// field the manager did not read, is [ErrUnbound]. The check of the invocation
// and of the control group against a recorded identity stays with the caller.
//
// A [Fencer] removes the go-file of a one-use unit and inspects it: after it no
// start job of that name that runs later can run the unit, and the inspection
// says whether one already did. [Fake] implements it, models the go-file as a
// condition of every start of a bound unit, and models the start that
// BindsTo= pulls in for a parent that is being stopped (see [Fake]). That
// model is written from the systemd documentation and from the design of the
// launch; it proves that a caller follows the contract of the fence, and
// nothing about what systemd does.
//
// # What it does not prove
//
// The package proves nothing about systemd. [Fake] enforces the rules the
// contract names (one unit per name, collection of inactive or failed units,
// refusal of a signal for a stale invocation), but it is a model written from
// the contract, not from systemd: it does not stop the other processes of a
// control group when the main process exits, it has no unit that is only
// activating, and it knows no signal but SIGTERM and SIGKILL. Its model of a
// unit bound to a parent is written from the documentation of BindsTo=,
// PartOf= and TimeoutStopSec=, not from a run: it stops a bound unit when its
// parent turns deactivating (or the other timing, when the parent unloads,
// which [Fake.SetBoundStop] chooses) and gives it the stop timeout of
// [FixedProperties], and as systemd's answer to a start whose parent is not
// active is not known, it offers both outcomes that could be
// ([Fake.SetMissingParentOutcome]). A passing test against the fake says that
// the caller follows the contract, not that the real manager keeps it.
//
// # Status
//
// The package is provisional and unqualified: its names and behaviour may
// change until a qualification run on the real manager has covered it.
package leadunit
