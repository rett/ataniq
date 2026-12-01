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
// Every hit is marked as a finding or a note (see [Hit.Class], the one rule,
// and [Report.ExitStatus]). A hit is a finding, which stops a boot's
// decisions and fails a switch, unless it is a note. What the check found (an
// agent binary, installer, credential path, provider-key variable, running
// agent process, forbidden package, a binary of a candidate release built with
// a test or development build tag, and the host's unit, port, firewall and
// proxy findings) is a finding. So is every incomplete result, a check that
// could not see or cover a place (kind "incomplete", "unreadable",
// "unit-link" or "policy"): the budget spent, a depth limit reached, an
// input that is not a regular file, a process list it cannot use, a file it
// could not read, parse or resolve, a profile that sources a file by a path
// it cannot resolve (in a function body too) or sets an XDG_CONFIG_HOME it
// cannot use, a release policy left unset. Where the place lies makes no
// such result a lesser one (a shell startup file can route around any rule
// that depends on where a file lives). A kind or a name of hit nobody
// classified is a finding too. There are no waivers: the owner fixes the
// cause of a finding.
//
// Only one thing is not a finding: a note, an installed package that is not
// in a filled package allowlist (the list is empty by rule). The exit status
// of ah-noaicheck is 0 for a report with no finding (notes allowed), 1 for
// any finding, and 2 for a usage error; there is no other status.
//
// The check is a tripwire for the owner's own mistakes and for drift. It does
// not stop a local account that wants to hide a tool. What it guarantees is
// that a direct AI finding always stops decisions at boot and fails a
// switch, and that anything unknown is a finding. A local account that makes
// the check fail is accepted: it fails closed.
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
