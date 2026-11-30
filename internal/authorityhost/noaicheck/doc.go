// Package noaicheck is the authority host's no-AI check: it looks, read-only,
// through a file tree for the signs of an AI agent tool or its credentials
// and reports each one as a hit. The host must never carry such a tool; the
// check is detection, not prevention (the prevention is that nobody logs in
// and the egress filter; the package allowlist is empty by rule).
//
// Every path is read beneath one root folder ("/" on the host, a temporary
// folder in tests) through an [os.Root], so a link in the tree never leads
// outside it; links are resolved component by component within the root, at
// most 40 of them per path. A walk opens each folder relative to its
// parent's descriptor without following a link and lists it in bounded
// batches, so a link loop cannot hang it and a wide folder cannot exhaust
// memory. A file is opened without blocking and without following a final
// link, and the open descriptor must be the regular file that was checked
// before a byte is read. The running processes and listening sockets are read
// from the root’s proc/ folder. On the live systemd host, a bounded systemctl
// show query also reads the witness unit’s effective address grants.
//
// A hit names a kind and a path or name, never a file's content or an
// environment variable's value. A place the check must look into but cannot
// read is itself a hit (kind "unreadable"), and so is a check that could
// not cover all it must (kind "incomplete": a walk stopped by its depth
// limit, a file it cannot parse or resolve, an input that is not a regular
// file, or the run's budget of entries, bytes, time, memory and nesting
// spent), so the check fails closed.
//
// Every hit is marked as a finding, a notice or a note (see [Hit.Class],
// the one rule, and [Report.ExitStatus]). A hit is a finding, which stops a
// boot's decisions and fails a switch, unless it is a note or a notice. What
// the check found (an agent binary, installer, credential path,
// provider-key variable, running agent process, forbidden package, and the
// host's unit, port, firewall and proxy findings) is a finding. So is every
// incomplete result, a check that could not see or cover a place (kind
// "incomplete", "unreadable", "unit-link" or "policy"): the budget spent, a
// depth limit reached, an input that is not a regular file, a process list
// it cannot use, a file it could not read, parse or resolve, a profile that
// sources a file by a path it cannot resolve (in a function body too) or
// sets an XDG_CONFIG_HOME it cannot use, a release policy left unset. Where
// the place lies makes no such result a lesser one (a shell startup file can
// route around any rule that depends on where a file lives); only a waiver
// of a root-owned file under /etc or /usr, below, accepts one. A kind or a
// name of hit nobody classified is a finding too.
//
// Only two things are not findings. A note is an installed package that is
// not in a filled package allowlist (the list is empty by rule). A notice is
// an incomplete result the owner waived, and only a file can be waived: a
// line of the root-owned waiver file /etc/authority-host/noaicheck-waivers
// names the reason of the hit (the word that says why the check is not
// complete: "unreadable" for "HIT unreadable /path ...", and the name of "HIT
// incomplete NAME /path": path, env-syntax, env-source or release-syntax),
// the exact path of the file the hit is
// about (the path of "HIT unreadable /path ..." and the last word of "HIT
// incomplete env-source /path") and the sha256 of that file's content:
//
//	env-source /etc/profile.d/x.sh 0123...cdef
//
// The hash is checked against the bytes the check itself read from that
// file (the readLog of the run), once or several times alike, and never
// against a read made to report: a file changed or swapped after the check
// parsed it, or read with other bytes in two places of the run, is not
// waived. A line waives only the hit that logged read gave: the log keeps,
// with each read, the hit it gave (the reason and the detail), and a hit at
// the same path from anything else (a walk, a folder's open, the release
// tree's failure, a hit about a file not read; the source of a hit is told by
// its error, never by its words, which another error can share) is not
// waived and marks the path as conflicting, so that no line waives anything
// at it. For "HIT unreadable ... file too large" the check hashes the whole
// file from the descriptor it read, up to 8 MiB; no other unreadable hit has
// a hash.
//
// A waiver applies only by one narrow rule (see [Checker.waived]). The path
// of the hit is the exact spelling the check followed to read the file, never
// a cleaned or resolved one: it is absolute, has no '.', '..' or empty part,
// and is under /etc or /usr; an lstat walk of exactly that spelling shows no
// link in any part. Every path the check builds from another (a source name,
// a home's startup files, a relative Caddy import, a glob or a walk below a
// folder) is built from the spelling of its parent, so a link or an unclean
// part of the parent stays in the child's name (two homes that reach one
// folder by different spellings are two homes, whichever comes first in
// etc/passwd); the file was reached by one name;
// every folder from the root down, and the file, are owned by root and not
// writable by group or others (as the waiver file's own folders must be);
// and the hash matches. Nothing is followed, aliased or judged name by name:
// a file reached through a link or by two names, a file outside /etc and
// /usr (a profile in a home, a release folder) and a file in a folder that
// is not root's stay findings, and a note says which of these it is ("NOTE
// waiver not applied, REASON: PATH"). The fix is the file's: not to keep it
// there, or to name it by its own path. The owner writes a line after he
// reads the file himself, from a copy he made in a place only root can
// write, hashing that copy: sha256sum COPY gives the hash in its first
// field. The waiver file and every folder above it must be owned by root and
// not writable by group or others, and it is read from the descriptor that
// was checked; the grammar is strict (see [ParseWaivers]). A hit that matches
// a line is reported as a notice, in the text ("NOTICE kind path") and in the
// JSON ("class": "notice"), and the run exits 3 when nothing else is a
// finding. A changed or unread file or a waiver file that is not trusted or
// does not parse makes the hit a finding again, and a waiver file that
// cannot be used is a finding of its own ("HIT incomplete waivers
// untrusted|malformed|unreadable"). A waiver for env-source or path accepts
// whatever the unresolved source or PATH folder reaches when the file runs,
// which nothing pins. The budget, time, entries, bytes, memory or nesting
// spent, a walk's depth, an import chain stopped at its depth bound ("HIT
// incomplete caddy-import-depth": the files beyond it are never read), a
// required file that is not there ("HIT incomplete env-file" and "HIT
// incomplete caddy-import": no file was read, so no hash pins it), an
// XDG_CONFIG_HOME the check could not use ("HIT incomplete env-xdg": whether
// the folders below it were scanned depends on other files, not on the bytes
// of the one that sets it; a value with a glob character or white space in it is the file's
// that gives it, never the file's that sources below it), an input, the process list, the package
// database, the firewall listing, a unit link, a policy of the release and
// the waiver file itself are never waivable.
//
// The check is a tripwire for the owner's own mistakes and for drift. It does
// not stop a local account that wants to hide a tool. What it guarantees is
// that a direct AI finding always stops decisions at boot and fails a
// switch, that such an account cannot turn its own file into a notice (a
// waiver applies only to a root-owned, link-free file under /etc or /usr, by
// the hash of the bytes parsed), and that anything unknown is a finding. A
// local account that makes the check fail is accepted: it fails closed.
//
// The shell dialect of a profile (fish, or the POSIX family) is the
// invoking shell's: the startup entry gives it and every file it sources is
// read in it, whatever the file is called. It is part of the key of a parse.
//
// The order of a run is part of that: the direct AI tests run first, each to
// completion on a budget of its own, before any open-ended walk (see
// [Checker.RunPhase]), so a tree nested or wide enough to spend the budget
// cannot hide a running agent, a forbidden package or a planted binary. The
// direct test for a binary is a lookup, not a walk: in each PATH folder and
// each home's bin folders the check asks for each agent and installer name
// by name and never lists the folder.
//
// A run has a phase (see [Checker.RunPhase]): "pre", before a switch, also
// reads the candidate release's own units and configuration and leaves out
// the listening ports and the firewall digest; "post", after it, runs every
// check; "full", the default, checks the host as it is.
//
// The lists come from the release (its share/ folder, see [LoadLists]).
// Stated limits: a renamed binary is not caught by name, nor a tool outside
// the places that are walked, nor one a unit pulls in as a dependency: what
// remains for those is the list of forbidden packages (forbidden-packages.list)
// and the egress filter, and the lists need upkeep.
package noaicheck
