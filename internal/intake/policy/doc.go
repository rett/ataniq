// Package policy reads a project's intake policy and gives the verdict
// whether a lead's change is ordinary or the owner's.
//
// # Why
//
// The coordinating lead may take a managed lead's small ordinary change into
// a feature by itself; a change to the files that affect what gets run comes
// to the owner first. Which files those are is decided by a machine, from a
// policy file per project that root owns on the dev server: an explicit list
// of ordinary paths, and every changed path that is not on it is the
// owner's.
//
// # The file
//
// The file is JSON, at most [MaxFileBytes], read strictly ([Parse]): every
// key below is required, and an unknown key, a key that differs from the
// documented one only in letter case, a key twice, a null and bytes after
// the value are errors. The key check is this package's own.
//
//	{ "version": 1, "project": NAME, "role": NAME, "template_sha256": 64 hex,
//	  "fetch": {"max_source": N, "max_staged": N, "max_mirror": N, "timeout_seconds": N},
//	  "screen": {"max_commits": N, "max_blob_bytes": N, "login_names": [..], "markers_hex": [..]},
//	  "ordinary": [patterns], "owner_first": [patterns], "targets": [patterns],
//	  "small": {"max_commits": N, "max_paths": N, "max_patch_bytes": N, "max_file_bytes": N},
//	  "gates": [{"name": NAME, "command": TEXT}] }
//
// The rules: version 1; project and role are names ([a-z0-9][a-z0-9-]{0,62});
// template_sha256 is 64 lower-case hex digits; every number is from 1 to its
// ceiling (MaxFetchSource and the constants beside it); login_names holds at
// most [MaxLoginNames] names, none empty, longer than [MaxLoginNameBytes] or
// holding a slash or a NUL; markers_hex holds at most [MaxMarkers] markers,
// each hex of [MinMarkerBytes] to [MaxMarkerBytes] bytes; ordinary and
// owner_first hold at most [MaxPatterns] patterns each, in the syntax of
// package execconfig; targets holds 1 to [MaxTargets] branch patterns; gates
// holds 1 to [MaxGates] gates with distinct names, each a name and a shell
// command as [verify.ShellGate] takes them.
//
// [Load] reads the file without following a link and only when the file and
// its folder are owned by root and not writable by group or others, judged on
// the handles it opened. The owner check is what the kernel reports: in a
// user namespace that maps an account to 0, that account's files read as
// root's, and a file system mounted by that account (FUSE) can report any owner
// too, so the check is not a wall by itself. What the policy decided is bound
// by its digest ([Policy.Digest], the SHA-256 of the bytes read), which the
// command puts into the review's digest and the intake record.
//
// The folders above the policy's folder are resolved the ordinary way, links
// followed, and their owner and mode are not judged. Whoever can write one of
// them can make the path lead to another folder of root's, as whoever types the
// path can. Load still refuses a file or a folder whose reported owner is not
// root, or that its group or others may write; what a reported owner is worth
// is said above.
//
// # The ordinary list
//
// [Policy.Ordinary] is a whole-path matcher of this package's own; it does
// not use execconfig's Set.Match, whose patterns match any run of path
// elements at any depth, which errs to the owner's side for a list of flags
// and would fail open for a list of what is allowed. A pattern of the list is
// split at "/" as in execconfig, with "*" and "?" inside one element, and is
// validated by execconfig's own rules. On top of them every pattern must be
// anchored with a leading "/" (an unanchored one would hold in folders nobody
// named) and must not end in "/" (a folder rule). A path is ordinary only
// when one pattern has exactly as many elements as the path and each matches
// its own. Bytes are compared as they are: no case is folded, no dot or blank
// trimmed, and "git~1" is not ".git". A path that intake.OddPath has a reason
// for, or with an empty, "." or ".." element, is never ordinary.
//
// The owner_first patterns are added to the built-in execution-config set
// ([Policy.OwnerFirst]); a path they match is flagged by the review whatever
// the ordinary list says.
//
// # Targets
//
// A target pattern is NAME or NAME/*, NAME being one or more elements of
// lower-case letters, digits and dashes; NAME/* matches exactly one more
// element. No pattern may match develop, master, main or a branch below
// release/ or hotfix/. [Policy.TargetAllowed] takes the full ref, under
// refs/heads/, and refuses those branches again by name.
//
// # The verdict
//
// [Policy.Verdict] takes plain values the command reads from the review, the
// summary and the newest verification record, and gives the reasons a change
// is not ordinary, in the order flagged, binary, too-large, target, gates,
// no-pass. A change is ordinary only when there is none. The numbers of the
// policy are the most a command may use: [Lower] lets a flag lower one, never
// raise it.
package policy
