// Package launchrec holds the home-signed launch record (LaunchBound) of the
// launch log launches.v1.jsonl: the log's header, the record, their strict
// canonical codec, the SSHSIG signature in the namespace
// "ataniq.assignment.launch.v1", the chain hash, the request digest, the
// replay that rebuilds the per-role epoch counters and the request-ID index,
// the recomputation of the U1 unit name through [unitid], and the two checks
// the launcher makes before it acts on a record, [VerifyForStart] and
// [VerifyForStop].
//
// The package is pure. It computes over bytes and values the caller passes
// in: it opens no file, reads no clock, no /proc and no socket, starts no
// process and talks to no systemd. It has no build constraint, and its
// non-test files import only the standard library and the packages
// assignment, assignment/wire and unitid, so the launcher, the home, the
// registry and the holder can all import it.
//
// A record proves a launch only after [VerifyForStart] or [VerifyForStop]
// with the pinned home key: a well-formed line, a plausible unit name or a
// signature that verifies under some other key proves nothing. A unit name
// proves nothing by itself either: only recomputation of the name from a
// verified record binds it to a launch. Every refusal is an [*Error] with a
// closed [Reason]; its detail names members and checks and never a key, a
// signature or record bytes.
//
// The home allocates role_epoch and launch_intent in its launch log, and
// nobody else draws them. The pair, never the epoch alone, names a launch,
// because a re-enrolled home restarts its role epochs at 1.
//
// Lines. A line is a record or a header with its one closing LF; Encode and
// EncodeHeader return it so, Decode and DecodeHeader take it so, and the Log
// stores and returns it so. The chain hash and the header hash cover the line
// without that LF.
//
// What is not here. Writing, syncing, locking and the torn-tail move of the
// log and of its head file are the launch log store's; this package only
// reports a torn tail ([ReasonTorn], [SplitTorn]) and never truncates or
// writes. The home's nine issue conditions are the home's. The consumed-name
// record, which refuses a unit name that was already used, and the go-file
// fence are the launcher's: [VerifyForStart] checks that a record is genuine,
// fresh and bound to its unit name, not that the name is still unused.
package launchrec
