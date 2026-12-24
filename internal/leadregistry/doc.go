// Package leadregistry is the lead daemon's durable record of every lead
// role (a project lead, the supervisor, or the coordinator of one feature of a
// project): which manager runs it, the launch profile that was requested and the
// profile that was observed, the epoch, the desired and shown states, the
// current launch intent and the unit evidence of the current epoch.
//
// The record is one append-only journal file, registry.jsonl, in a folder the
// caller names. Every mutation appends exactly one line and returns only after
// the file is fsynced. The in-memory state is rebuilt only by replaying the
// file when it is opened. Open takes an exclusive, non-blocking flock on the
// file, so one process writes at a time. A final line without its newline is
// an append that never returned: Open cuts it off and journals the cut in a
// recovered record, which Recovery reports until AcknowledgeRecovery journals
// a recovery-acknowledged record after it, also across a reopen. Any other
// damage makes Open fail with ErrCorrupt and nothing is repaired. An instance
// journal must have a complete header matching the parent state's authority
// and incarnation before Open may replay or recover it.
//
// The shown state changes by these rules only; a record that breaks them is
// refused when written and makes Open fail with ErrCorrupt when it is found in
// a journal. SetState takes one state of the first column to one of the
// others. Y is admitted. P is admitted with a non-empty proof text, evidence
// other than owner-decision, and while the launch intent is not pending; with
// a pending intent it is refused with ErrOutcomePending, so the caller records
// the outcome first (failed, abandoned, launched or adopted) and a stopped or
// ended with proof after launched or adopted is fine. N, and P with
// owner-decision evidence, are refused with ErrStateTransition.
//
//	from \ to   desired ready degraded stalled stopping stopped ended unknown
//	desired        Y      Y      Y        N       Y        P       P     Y
//	starting       N      Y      Y        C       Y        P       P     Y
//	ready          N      Y      Y        C       Y        P       P     Y
//	degraded       N      Y      Y        C       Y        P       P     Y
//	stalled        N      Y      Y        N       Y        P       P     Y
//	stopping       N      Y      Y        N       Y        P       P     Y
//	stopped        Y      Y      Y        N       Y        P       P     Y
//	ended          Y      Y      Y        N       Y        P       P     Y
//	unknown        N      N      N        N       N        P       P     Y
//
// C is Y for a coordinator and N for every other role. The stalled row exists
// for coordinators only: stalled is the state of a coordinator that was
// starting, ready or degraded and has stopped making progress. It is entered
// only from those three states, and left to ready, degraded, stopping,
// unknown, or stopped or ended with proof; no launch is admitted from it, so a
// stalled coordinator is proven stopped before its next instance starts.
//
// Coordinators. A coordinator is a role of its own, "<project>/coord/<feature>",
// with the epoch of a role counting its instances: instance n is epoch n, it
// grows by one for every launch and is never reused, whether the launch failed
// or not, and not after a reopen. Define requires its runtime and model, and
// core names no default for either; its other profile fields are optional.
// BeginLaunch admits a coordinator only when, in addition to the gate of every
// role, the parent lead (the lead of its project) is defined, run by ataniq and
// shown starting, ready or degraded, and its own launch did not fail and was
// not abandoned; the intent then records the parent's epoch and the identity
// "<project>-lead@e<parent epoch>:coord:<feature>:<n>". The other direction:
// BeginLaunch of a lead is refused with ErrLaunchCoordinator while a
// coordinator of it, recorded under an earlier epoch of the lead, is not
// stopped, ended or desired (never launched). CoordinatorStopped says whether
// an instance is proven stopped, and Coordinators lists those of a lead. The
// registry gives a coordinator no authority and does not stop one when its
// parent's epoch ends; it only keeps the record and refuses the launches
// above.
//
// A launch intent may also carry the boot identity the caller passed to
// BeginLaunchWith (bounded text, stored as given and compared with nothing);
// BeginLaunch records none.
//
// starting is never set by SetState; BeginLaunch sets it. So desired is
// accepted only from desired, stopped or ended and cannot make a live or
// unknown role launchable, and from unknown the only ways out are stopped or
// ended with proof. An owner decision that resolves unknown is a separate
// operation, ResolveUnknown, journaled as its own record kind and shown with
// the evidence kind owner-decision and a non-empty decision text; it moves to
// stopped or ended only, from unknown only, with the same pending-intent rule.
// SetState refuses owner-decision evidence for stopped and ended from every
// state with ErrStateTransition, so a decision of the owner enters the journal
// only as an owner-decision record, and only as the resolution of unknown.
//
// What this package does not prove. It never calls systemd and never looks at
// a process, a control group or a lock: the caller supplies the unit evidence
// and the proof texts and they are stored as given. The SHA-256 chain finds
// accidental damage and a line that was changed, deleted or inserted before
// further lines; it has no key, so it does not stop someone who can write the
// file from rewriting it. A cut anywhere is read as an unfinished append:
// committed records after it are lost and their epochs may be reused, and a
// cut exactly at a line boundary is not even reported. Recovery, available
// after Open, says when a cut was made and has not been acknowledged; the
// daemon should then show the roles as unknown. The cut and its recovered
// record are written before a single sync, so a crash between them can lose
// the record and then the cut is not reported. After a failed write or sync
// the failed record may or may not be on disk (ErrBroken). The registry does
// not decide when a launch is safe beyond the checks documented on
// BeginLaunch; the caller must still prove that the previous unit is gone.
//
// Builds of other versions. A journal outlives the build that wrote it, so
// replay reads a record by what it says and tolerates what it does not know:
// a member of a line or of a payload that this build has no field for is
// ignored (the hash chain still covers the line's bytes as they are), and a
// member this build added is written only when it is set (omitempty or
// omitzero), so a record that does not use it is encoded as an older build
// encoded it. The identity of a requested profile is its stored bytes: the
// profile digest a launch intent carries, and the one replay checks it
// against, is the digest of the define record's requested member as stored,
// compacted and escaped as json.Marshal escapes (see Requested.Digest), which
// for a profile this build wrote is Requested.Digest. So a launch-begin line
// keeps matching its profile whatever members later builds add, and a line of
// a newer build whose profile has a member this build lacks still replays.
// What this build cannot read whole it does not act on: BeginLaunch refuses a
// role whose stored profile is not what this build would write for it, with
// ErrLaunchProfile, until the role is defined again. A define record that
// repeats a member anywhere in the record, its payload and the envelope that
// holds it (two payload members of which only the last would be read) and the
// line's final hash member (an earlier "hash" member is a repeat) included,
// exactly or as a name encoding/json
// folds to the same field, is such a profile too: no build writes one, and the
// typed decoding merges the occurrences while the stored bytes keep the last,
// so it replays and is not launched (see repeatsMember). testdata/v1-base holds a
// journal an older build wrote, with the digests it recorded; the tests read
// it back byte for byte.
//
// The tolerance is of members, not of values. A value this build does not
// know in a member it knows is damage, as before: a provider, a manager, a
// desired or shown state, an evidence kind or an outcome outside this build's
// sets, a text over its bound, a required member left empty, or a member of
// another JSON type fails the record's check, and the journal does not open
// (ErrCorrupt; the daemon exits 14). So are an unknown record kind and a
// header of another format version. A journal a newer build wrote opens only
// when that build added members and nothing else.
//
// The rule for a later build follows from that. Replay ignores an unknown
// member in every record kind, and only the requested profile of a define
// record is checked for one (ErrLaunchProfile): a member added to any other
// kind is dropped by an older build without a word, which replays the record
// as the record it knows and may act on it (resolve an intent, launch, stop).
// A member may therefore be added to an existing record kind only when an
// older build that ignores it does nothing the newer build would not: a note,
// a piece of evidence, provenance. A member that restricts what a reader may
// do (a hold, a fence, a guard, a precondition) must not be added to an
// existing kind. It needs a new record kind or a new format version, both of
// which an older build refuses as damage, or a value of a known member that
// an older build refuses, which has the same effect for that record.
//
// The managed journal (version 3). A daemon that runs managed leads opens the
// registry with OpenManaged, and the journal has header version 3: the header
// names, beside the instance's authority and incarnation, the home's key
// (home_key_id, the key's OpenSSH fingerprint), the home's ledger (ledger_id)
// and its launch log (launch_log_id). The caller passes those as HomePins,
// with the boot's identity; the registry reads no file for them, reads no
// /proc, starts no process and calls no systemd, and it holds no fixed host
// path. A journal that names other pins is ErrForeignHome: a re-enrolled home
// has a new launch log, so it needs a new registry, and the old one stays as
// evidence.
//
// The two modes refuse each other, before anything is written (no header, no
// cut of an unfinished tail, no record of one, no change of mode): Open
// refuses a journal of version 3, and OpenManaged one of version 1 or 2, with
// ErrCrossMode, as do the calls that exist for one mode only on a registry of
// the other (Define, DefineAt, BeginLaunch and BeginLaunchWith in a managed
// registry; DefineBound, BeginLaunchBound, RecordDispatch and the queries of the
// dispatch index in a scratch one). An older daemon refuses version 3 as it
// refuses any version it does not know, "unsupported format version 3".
//
// The registry never leads. In a managed registry it allocates nothing: the
// intent and the role epoch of a launch are the home's, drawn in its launch
// log and signed in its record (LaunchBound, the binding). BeginLaunchBound
// embeds the binding in the launch-begin record, verifies it against the pinned
// key and takes every member of the launch from it, the unit names included
// (the holder unit is the intent's UnitName, the workload unit its
// WorkloadUnit; the role's legacy name is never recorded), and checks that it
// is this daemon's, this log's, this role's and the next of the role (see
// there). It decides nothing the home's launch log decides: the shown state,
// the manager and the profile do not gate it, so that a binding the home
// signed can always be recorded and its units stopped. DefineBound records the
// head and ledger checkpoint the daemon read, which may move only forward. The
// project-home records are not written in version 3 and are damage in it: the
// home's ledger holds the project's home. A launch whose binding came back too
// late, or was never sent, is recorded as such by its outcome (expired-unsent,
// and the reasons never-sent and recovered-from-log of RecordOutcomeWith),
// and a desk start abandoned because its recheck failed after the home bound
// it by the outcome abandoned with the reason desk-locked, window-closed or
// launch-changed (N4 2.6); only version 3 has these.
//
// The dispatch index (version 3 only) says, for each launch and each of its
// two units (holder and workload), how far the daemon's start of the unit got,
// so that a stop acts on what was sent and on nothing else. The launch-begin
// opens both entries in stage bound; a dispatch record moves one entry, and
// only as this table says (anything else is ErrDispatchStage, written never
// and damage when found):
//
//	from                 to                              open after
//	bound                requested                       yes
//	requested            refused, never-sent, fenced     no
//	requested            observed (written once)         yes
//	observed             gone (the observed invocation)  no
//	requested, observed  boot-ended (OpenManaged only)   no
//
// RecordDispatch returns only when the record is synced, so a caller sends its
// start after requested is durable, and requested is refused for a binding of
// another boot (ErrOtherBoot). Nothing else closes an entry: not an outcome
// (an abandoned launch can still have its unit), not a later launch of the
// role, not the passing of time, not a reopen in the same boot, and not an
// inspection that finds nothing (there is no stage for it). OpenManaged ends
// the boot: after replay and the cut of an unfinished tail it appends one
// boot-ended record for each open entry whose binding was issued on another
// boot than the one it was given, and syncs them before it returns; entries
// still in bound are left as they are. Memory holds every open entry and both
// entries of each role's current launch; a closed entry of an older launch
// stays in the journal only. Dispatches and OpenDispatches answer from it, with
// each entry's binding. A registry of version 1 or 2 never builds or reads the
// index, and a dispatch record in its journal is damage.
//
// A managed registry also keeps, for the daemon's home client, the list of
// every launch-begin in journal order with the outcome and reason of each
// (BoundLaunches: the role's current intent alone is not enough to replay the
// home's chain), and the inhibitions (version 3 only): an inhibit record, of
// no role, says that the starts of one assignment key are refused, with its
// reason (unit-without-record or registry-behind, the home client's words), a
// printable detail of at most 256 bytes and optionally the launch it was
// written for. Inhibit validates first, refuses a registry of version 1 or 2
// with ErrCrossMode and a key of another home, and writes nothing for an
// inhibition of a key, reason and launch already recorded. An inhibit record
// in a journal of version 1 or 2 is damage. Nothing in this package lifts an
// inhibition: only the owner's disposition will, and no command of it exists
// yet.
//
// This package is provisional and unqualified. Standalone journals use v1.
// InitInstance migrates a daemon's v1 journal to the instance-bound v2
// format, and never touches one of version 3. The formats may change before
// release.
package leadregistry
