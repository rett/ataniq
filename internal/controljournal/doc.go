// Package controljournal is the daemon's control journal: the append-only,
// synced file control.v1.jsonl that records the desk's control events, every
// control admission and the outcome of each. It writes one file and calls
// nothing else: no launcher, no holder, no home and no seat. Nothing in it
// starts a lead or a unit.
//
// # The rule the admission relies on
//
// An `admitted` record is appended and synced before the effect it admits
// runs. [Journal.Admitted] returns nil only after the file's own sync. Any
// failed write, sync or name check makes the journal broken: that call and
// every later one return [ErrBroken], so once a record may have been lost no
// further `admitted` is written and no further control effect is admitted. A
// record that the journal refuses (outside the format, or past the bounds)
// writes nothing and leaves the journal usable; a caller that depends on that
// record, as the desk's event sink does, calls [Journal.Break]. A
// reopen replays what the file proves.
//
// # Records
//
// One JSON object per line, newline-terminated, encoded from one struct with a
// fixed field order. Every line has n (1, 2, 3, ... with no gap: the line's
// position), kind and at (UTC, nanoseconds; display only, never used for
// ordering). The kinds:
//
//   - header (line 1 only): format and journal_id.
//   - run (written by every [Create] and [Open] before any other append):
//     run_id.
//   - the 14 desk events of the control desk (requested, withdrawn, denied,
//     void, opened, renewed, closed, target-dropped, second-connection,
//     rebound, locked, unlocked, brake-off, brake): desk_seq (the desk's event
//     counter; readers order desk events by run and desk_seq, because the desk
//     reports an event after it released its lock) and, when they apply,
//     issuer, client_id, conn_hash, request_id, window_epoch, target,
//     launch_id and reason. In v2 a request names its targets and operations,
//     idle and absolute limits and request TTL in nanoseconds, the SHA-256
//     digests of nonce and short code, and the canonical card digest when a
//     card could be prepared. The opening, renewal and denial carry the
//     verified control challenge digest, assertion digest and seat key ID.
//     Close and lock carry the actor and reason.
//   - break-glass: issuer, client_id, conn_hash, window_epoch, targets and
//     ops, and optionally root_reason, root's own words for opening it: 1 to
//     256 bytes of printable ASCII, spaces inside included, without a quote,
//     a backslash, "<", ">" or "&" and without a space at either end
//     ([ValidRootReason]). It is the one field of free text, its name says
//     whose, and no other kind takes it. A new record holds exactly the
//     operation stop, because a break-glass window holds stop only; the journal
//     refuses any other list and writes nothing. An older line that names send
//     or interrupt is still read, so every journal opens as before.
//   - admitted: command_id, admission_id, desk_seq, issuer, client_id,
//     conn_hash, window_epoch, target, launch_id (empty only for a start of a
//     target never launched), op, payload_digest, and optionally
//     expected_turn and bound_session.
//   - outcome: issuer, client_id, command_id, outcome (done, not-done or
//     uncertain) and optionally reason and launch_id. The principal is that
//     of the `admitted` record it settles.
//
// There is no field for instruction text, tool input, a secret, a nonce or a
// short code. Identifiers are 1 to 256 printable ASCII bytes without quotes,
// spaces or backslashes. Directory targets can be up to 512 bytes. A target
// outside the printable identifier grammar is carried as canonical raw URL
// base64 following the literal prefix "base64 ". A reason is 1 to 64 bytes of
// [a-z0-9-], every digest and identity is exact-length lower-case
// hexadecimal, and the one free text, root_reason, is root's own words on a
// break-glass record only. The short code is never journaled at all.
//
// A line is decoded strictly: an unknown key or kind, a field the kind does not
// allow, a missing required field, a value outside its rule, bytes after the
// object, or a line whose re-encoding is not byte-identical is corrupt.
//
// # Commands
//
// A command is known by its principal (issuer and client_id) and its command
// ID together: the admission check, the outcome and the lookup all use that
// pair, so two principals may admit the same command ID and each holds its
// own command. A command is pending (admitted in this run, no outcome), uncertain (an
// explicit outcome uncertain, or admitted in an earlier run with no outcome,
// whose reason is daemon-restart), done or not-done. A pending command may
// become done, not-done or uncertain; an uncertain one done or not-done (it is
// recovered by ID, for a start through the caller's lookup of the launch).
// Every other transition is [ErrBadTransition] and writes nothing. A restart
// writes nothing for an uncertain command and replays nothing: the journal
// stores and answers, and the caller decides.
//
// # File, replay and recovery
//
// The file is in an existing private directory (0700, owned by the caller:
// the daemon's state root), opened without following a symlink. [Create]
// publishes it atomically (temporary file, fsync, link into place, directory
// sync), so the header is never torn; [Open] refuses a missing file, so
// storage that vanished is never replaced by an empty journal. An exclusive
// lock on the file itself admits one journal at a time ([ErrOwned]); the
// directory is not locked because the daemon's other stores live in it.
//
// New files begin with a v2 header. Opening a v1 file validates its prefix
// under the old rules, then appends one v2 format marker on the new run.
// Subsequent runs inherit v2. A second marker or a downgrade is corrupt.
// Open replays the whole file before it appends its run record. Anything that
// does not replay is [ErrCorrupt] and the file is left untouched: a missing
// record is never proof of absence. The one recovery is a final fragment
// without its newline: a torn append whose call never returned, so its effect
// never ran. Open truncates it, syncs, and reports the count in
// [Info].RecoveredBytes.
//
// # Bounds
//
// An explicit [Options].MaxLine bounds every line, newline included. The
// default is 20 KiB for a v2 requested record and 4096 bytes otherwise.
// The file is at most [Options].MaxSize bytes (default 256 MiB); the append
// that would pass it is refused with [ErrFull] and writes nothing, which stops
// control admission, the fail-closed end. There is no rotation yet. [Open]
// appends its run record through the same check, so a file within one run line
// of the bound cannot be opened ([ErrFull]) and desk control stays off until
// retention exists.
package controljournal
