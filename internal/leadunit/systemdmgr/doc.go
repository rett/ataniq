// Package systemdmgr is the [leadunit.Manager] for the systemd user manager,
// and, for the root launcher alone, for the system manager (see "Scopes").
// It has no D-Bus library: it runs "busctl --user" for the one call that
// starts a unit and "systemctl --user" for everything else, through a small
// [Runner]. The default runner ([ExecRunner]) runs the two tools by absolute
// path, resolved once from a fixed list of directories and never from PATH,
// with the user-manager environment of internal/systemd, no shell, a bounded
// output and a deadline. Tests use a fake runner and run nothing.
//
// # What it does
//
// Start sends one StartTransientUnit call (mode "fail") that carries exactly
// [leadunit.FixedProperties] (TimeoutStopSec as the TimeoutStopUSec the bus
// knows), the description of [leadunit.Spec.Description], the working
// directory, the explicit environment and the command as ExecStartEx with the
// "no-env-expand" flag, so that systemd does not expand "$VAR" in the
// arguments. A spec with a Parent adds BindsTo, PartOf and After for it
// ([leadunit.BoundProperties]), each as a list of that one unit name ("as"),
// right after the fixed ones; a unit with no Parent gets none of them. A spec
// with Limits adds MemoryMax, MemorySwapMax and TasksMax
// ([leadunit.LimitProperties]), each an unsigned 64-bit number ("t"), after
// those; a spec without them gets none, and its call is exactly the call
// without limits. A reply
// that names a job is success, and Start then inspects the unit once; the job
// completes later, so that state can be partial (see [Manager.Start]). Inspect
// is one "systemctl --user show --all" with a fixed property list, which
// includes BindsTo: State.Parent is that unit when the list names exactly one
// service unit, and empty in any other case. Signal checks the invocation
// and the recorded control group identity, then signals the control group
// itself, pinned by an open directory (SIGKILL through its cgroup.kill, SIGTERM
// through pidfds of the processes it lists); it runs no "systemctl kill". Empty
// proves a control group empty from the control group file system and the
// manager, in the cases listed at [Manager.Empty].
//
// A bound start (system scope, see "Scopes") also carries the properties and
// the descriptors of its bound spec, which are handed to busctl alone.
//
// # Failure classes of Start
//
// A manager that cannot be reached before the request is sent
// ([leadunit.ErrUnavailable]), a bus refusal because the unit name is taken
// ([leadunit.ErrUnitExists]) and a context that is done before the call mean
// nothing was started. Everything else that goes wrong once the request may
// have been sent (a runner error, a timeout, a cancelled context, output that
// does not parse as a job, an inspection that fails after an accepted job)
// wraps [leadunit.ErrReplyLost], and the caller inspects and never starts
// again. The two refusals are recognised from the tool's text (busctl prints
// the bus error message, not its name), so a changed message degrades to
// [leadunit.ErrReplyLost], which is the safe direction. Start never retries.
//
// Start returns only after its tool has ended, even when the caller's context
// ends first (the wait is bounded by the per-call deadline plus one second),
// so busctl never sends the request after ErrReplyLost was returned. A message
// that busctl had already written to the bus can still be processed by the
// manager after that, a window of broker latency that this package cannot
// close: after a lost reply the caller inspects, and treats "not loaded" as
// final only after a short settle time and a second inspection.
//
// # What it does not prove
//
// The parts that need systemd (the argument rendering, the busctl and
// systemctl output formats, the error texts above, ExecStartEx and its flag,
// which need systemd 243 or newer, the cgroup placement of a unit) are written
// from the documentation and from the existing qualification host code, not
// from a run (that includes the "--" that ends busctl's options before the
// verb, so that no argument of the command is read as an option: whether
// busctl accepts it as written is for the qualification run to show; and what
// the three bound properties do, in particular what a start does when the
// parent is not active, and that BindsTo is printed as one space-separated
// list; and, for the system scope, the bound start's properties and
// descriptors listed under "Scopes"); tests check them against canned output. The process of the unit
// gets, besides the explicit environment, what systemd adds (the environment
// block of the user manager, HOME, LOGNAME, USER, SHELL, INVOCATION_ID and
// the like); the explicit entries win on the same name. Signal checks the
// invocation and then signals the control group the State recorded, by
// identity, so a unit that restarts in between is not hit (see
// [Manager.Signal]); its SIGKILL needs cgroup.kill (Linux 5.14), which was not
// checked on a live host. An Empty answer is a fact about the instant it was
// read. The control group file system is read at the fixed mount
// "/sys/fs/cgroup" through internal/systemd; nothing proves that the mount is
// the manager's own beyond the identity checks those helpers make.
//
// Limit of Empty. Empty proves that the control group of the unit, the one
// the State names by path and identity, has no process. It does not prove that
// every process the unit ever ran is gone: a process of the unit can move
// itself into another control group of the user's delegated subtree (the
// subtree the user manager owns and the user may write to) before its own
// group is removed, and an empty unit group says nothing of it. No check here
// sees such a process and none is attempted; it is a limit of what the user
// manager can prove for processes of the same user, to be known by whoever
// relies on "ended".
//
// # Scopes
//
// A [Scope] says which manager a [Manager] and an [ExecRunner] talk to. The
// zero Scope is the user manager and is everything described above: every
// caller that passes no scope gets today's argv, environment and name rules,
// byte for byte. [SystemScope] is the system manager and is for the root
// launcher alone: a test of this package fails when a package other than
// internal/launcher and cmd/ataniq-launcher (not their subfolders, such as the
// daemon's launcher client) and this package refers to SystemScope.
//
// At system scope:
//
//   - [New] needs the effective user id 0 and fails with [ErrScope] otherwise,
//     before it resolves a tool. A runner of the other scope is refused with
//     [ErrScope] at either scope.
//   - The calls are "busctl --system" and "systemctl --system". A start is of a
//     bound spec ([leadunit.Bound]) only, and a bound spec is started at this
//     scope only: an unbound spec at system scope, and a bound one at user
//     scope, are refused with an error wrapping [ErrScope] and
//     [leadunit.ErrInvalidSpec], and nothing is run. A bound start carries, in
//     this order, [leadunit.FixedProperties]; BindsTo, PartOf and After for a
//     Parent; MemoryMax, MemorySwapMax and TasksMax for Limits; then the bound
//     spec's own, [leadunit.ManagedProperties] (User, Group and Slice as
//     strings, and the go-file as the bus property Conditions, signature
//     a(sbbs), with one entry: ConditionPathExists, trigger false, negate
//     false, the go-file as its parameter, and, only for a workload whose spec
//     has one, SupplementaryGroups, signature as, with exactly one entry, the
//     decimal id of the launcher's render gate group); for a workload
//     [leadunit.NetworkProperties], IPAddressDeny and IPAddressAllow, signature
//     a(iayu), one entry per prefix: the address family, the address bytes and
//     the prefix length; and the stdio descriptors; then the description (display text), the working
//     directory, the environment and the command, as at user scope. The descriptors are the numbered "h"
//     arguments of busctl: a holder has StandardInputFileDescriptor h 3 and, so
//     that its input descriptor does not also become its output (systemd
//     would copy a unit's input onto its output), StandardOutput and
//     StandardError "journal"; a workload has StandardInputFileDescriptor h 3,
//     StandardOutputFileDescriptor h 4 and StandardErrorFileDescriptor h 5. The
//     files are handed to busctl alone, as its descriptors 3 and up in the
//     same order ([FileRunner], through internal/systemd's RunFiles), one
//     number per slot even when one file fills several; a runner that is not a
//     [FileRunner] makes Start fail with [leadunit.ErrUnavailable] and
//     [ErrNotLaunched] before it runs anything. No argv word is a terminal
//     path, and no TTYPath, Wants, Requires, Upholds, WantedBy, RequiredBy,
//     Sockets, Listen* or PAMName is ever rendered. The inspection also asks
//     for Names, FragmentPath, SourcePath, DropInPaths, Slice and User. The
//     runner's environment is
//     "LANG=C" and "LC_ALL=C" and nothing else: no HOME and no bus address of
//     the caller. Every runner refuses, with [ErrNotLaunched] and before it
//     starts anything, an argv whose second word is not its own scope flag.
//   - Every entry point refuses, with [leadunit.ErrInvalidSpec] and before any
//     tool is run, a unit name that is not a syntactically well-formed
//     "ataniq-m2-" name as internal/unitid parses it (a legacy name, upper-case
//     hex, a wrong length and an unknown purpose included). The parse proves
//     syntax only: it does not say that any launch has the name. The user
//     scope's rule neither requires nor refuses such a name.
//   - [Manager.InspectSystem] returns the State and the parsed [SystemFields].
//     Every State of the system scope, the one [Manager.Start] returns after
//     an accepted job and that of [Manager.Inspect] included, carries those
//     fields too, so a caller can judge it with leadunit.MatchBound as it is.
//     A loaded unit whose BindsTo is not empty and not exactly one service
//     unit name is an error and no State, so an empty Parent there means a
//     unit bound to nothing (the user scope reads such a list as no parent).
//     An alias (a loaded unit whose Names are not exactly its own name) is
//     [ErrAlias], and [Manager.Signal] and [Manager.Empty] inherit that refusal
//     through their inspection. Values are parsed by shape and judged by the
//     caller.
//   - The description is never parsed: State.Description is the text as the
//     manager reports it, and Epoch, Intent and Ours stay zero, empty and
//     false, for a transient unit too.
//   - Empty has no search: its case 3, a State that records no invocation and
//     no control group, is [ErrScope], never true, because a managed name that
//     was never observed is fenced by the launcher, not searched for.
//     Signal is as at user scope, pinned to the control group the State
//     recorded.
//
// At neither scope does this package build an argv that kills, stops,
// restarts or resets a unit ("systemctl kill", "KillUnit" and the like); a
// test refuses such a word, as a string literal of a non-test file and in
// every recorded argv.
//
// What of the system scope is unverified, as for the user scope (see "What it
// does not prove"): it has had no run against a real system manager. The
// property list of the inspection, the format of Names and DropInPaths as
// systemctl prints them (single spaces between entries), that a unit with no
// slice or user prints them empty, that "busctl --system" starts a transient
// unit with the properties above, and the environment that suffices for the
// tools to find the system bus, are written from the documentation and checked
// against canned output only. So are these, read from documentation and from
// the strings of a local busctl and libsystemd-shared (systemd 262) and not
// from a run: busctl's numbered descriptor arguments (the oldest version that
// has them is not known); Conditions a(sbbs) and the Standard*FileDescriptor
// properties on a transient system service; that systemd takes the two address
// lists a(iayu) as written here and filters by them (the unit proof of
// qualification/devlaunch sets them in the same form, in a call of its own, and
// the launcher proves them after each start); that a failed condition leaves the
// unit inactive without running ExecStart; and that the holder's explicit
// journal outputs keep the terminal's master off its standard output. Each is a
// case for the qualification run on a disposable host (N2 section 8).
//
// # Status
//
// The package is provisional and unqualified: it has had no run against a real
// systemd user manager. The qualification harness in
// qualification/leadunit/cmd/leadunit-qualify is the explicit, opt-in way to
// make one; no test starts a unit.
package systemdmgr
