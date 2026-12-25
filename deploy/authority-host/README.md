# Authority host deployment

The authority host is a separate host that holds the owner's deciding seat and must never
carry an AI agent tool or credential. This folder describes how a release of it is laid
out and activated and holds what a release ships besides its binaries: `share/` becomes
the release's `share/` (`/opt/authority-host/releases/<id>/share/`). No owner-local value
(a host name, an address, a user name, a key, a secret) belongs here or in a release: those
live only in `/etc/authority-host/` on the host.

## The switch: ah-switch

`ah-switch` (command `cmd/ah-switch`, package `internal/authorityhost/switcher`)
is the one way a release becomes live. It is run by hand, as root, on the
host. It needs only the Go standard library and opens no network
connection.

What this tree ships is the switch and the no-AI check program with its
lists, and in `seat/` the seat app's part of a release: its service unit,
its Caddy configuration and its command lists (see "The seat app" below).
It also ships the pull helper, `share/ah-fetch`, which the owner runs on the
host to fetch a release and stage it (see "Putting a release on the host"
below). It ships no timer: the recurring run of the no-AI check (with what
happens when it fails) is a separate planned item, not part of this feature.
Until it exists, the check runs only when a switch runs it. The release the
switch imports is made by the release builder, `ah-release` (see "The release
builder" below), and reaches the host by pull, never by push.

### Layout

```
/opt/authority-host/
  releases/<id>/          id = <counter>-<short commit>, e.g. 0007-ab12cd3;
                          imported by ah-switch --from, read-only
    MANIFEST              key: value lines
    SHA256SUMS            every other file of the folder
    SHA256SUMS.sig        checked in signed mode (see the switch policy)
    bin/  etc/  share/
  current  -> releases/<id>
  previous -> releases/<id>
/etc/authority-host/
  switch-policy.json      the switch policy (optional; see below)
  stop.list               the host's own emergency stop list (required)
/var/lib/authority-host/
  deploy.json             the outcome of the last switch
  owed.json               the outcomes owed until acknowledged (see "The journal and recover")
  highest-counter         the highest counter a switch ever attempted
  counters.log            every counter a switch attempted, appended
  decisions.inhibit       while it is there, every decision service refuses every decision
  txn.json                the journal of the transaction under way; never there without decisions.inhibit
  switch.lock             the lock of a running switch
  imported/<id>           the record of the import that made releases/<id>
```

- The switch trusts `/var/lib/authority-host`, `/opt/authority-host` and
  `/opt/authority-host/releases` only when each of them, and every folder
  above it up to the root, is a real folder (not a symbolic link), owned by
  root and not writable by its group or by others; otherwise it stops
  before it changes or records anything. (When `ah-switch` does not run as
  root, as in tests, the folders of the user running it are accepted too.)
  It creates the state folder, mode 0755, when it is missing, holds each
  folder open while it works, and opens the lock, `highest-counter`,
  `counters.log`, `deploy.json`, `owed.json` and `txn.json` relative to that folder
  without following a link. Each of them must be a regular file with one link, owned by root (or
  that user) and not writable by its group or by others, and of a bounded
  size: a folder made safe after the fact can still hold a file another
  account can write or hold the lock of, so the files are checked as the
  folder is. The lock must moreover be owner-only (mode 0600) and empty, as
  the switch creates it: `flock` needs only a descriptor open for reading,
  so a lock file others can read (a migrated 0644 one) is a lock another
  account can hold. A file that fails this stops the switch before it
  changes anything, and an untrusted `deploy.json` is not even recorded
  over; for the lock the switch says what it must be: while no `ah-switch`
  runs, remove it, and the next command creates it again.
- The id is the counter, zero-padded to at least four digits, a hyphen and the
  short commit in lowercase hex (7 to 40 characters).
- `current` and `previous` hold exactly `releases/<id>`, as the switch writes
  them. Any other target (an absolute path, `./`, `..`, a doubled slash),
  even one that would clean to a release, is refused as `state-invalid`
  before anything is done; a target is only ever shown escaped.
- `MANIFEST` holds the keys `id`, `counter`, `commit`, `built_on` (the class of
  the build host, never its name), `go_version` and `package_snapshot` (1 to
  128 bytes of letters, digits and `._:-`, so that the journal and
  `deploy.json` that carry it always fit their readers), one
  `key: value` per line, and optionally `components: static` (no other
  value is accepted). `id` must be the folder's name, `counter` its counter
  and `commit` must start with its short commit. Blank lines and `#` lines are
  skipped; other keys are ignored.
- `SHA256SUMS` is in the format of `sha256sum`: lowercase hex, two spaces (or a
  space and `*`) and the path relative to the release folder, without `./`,
  `.` or `..`. It lists every file but the two top-level metadata files,
  `SHA256SUMS` itself and `SHA256SUMS.sig` (a file of that name anywhere
  else is listed like any other). Build it from inside the folder, for
  example
  `find . -type f ! -path ./SHA256SUMS ! -path ./SHA256SUMS.sig -printf '%P\0' | LC_ALL=C sort -z | xargs -0 sha256sum -- > SHA256SUMS`
  (`--` so that no file name is taken as an option).
- A release holds only folders and regular files with one link each. A
  symbolic link, device, fifo, socket or hard-linked file anywhere in it is
  refused, so hashing never follows one out of the folder.
- A release in `releases/` is made by the switch's import (see below), never
  by copying into `releases/` directly. Without `--from` the switch accepts
  a release folder (to switch to, to roll back to, or as the release to go
  back to) only when the import's record of it,
  `/var/lib/authority-host/imported/<id>`, is there (root-owned, checked as
  the state files are) and names the digest the tree has now: every path,
  its kind, its inode number and size, and every file's SHA-256. A folder
  copied in by hand has no record (`provenance-missing`), and one whose
  files changed or were replaced, even by the same bytes in a new file, no
  longer matches it (`provenance-mismatch`): a file that existed before the
  import could still be held open for writing by whoever made it, which no
  owner or mode check can see. Move such a folder out of `releases/` and
  import it again with `--from`, which makes a fresh copy (restoring
  `releases/` from a backup changes the inodes too). The folder must also
  have nothing writable by its group or by others, no set-user-id,
  set-group-id or sticky bit, and everything owned by root (or by the user
  running the switch when that is not root), as the import leaves it.
- In signed mode `SHA256SUMS.sig` is an SSH signature in the namespace
  `authority-host-release`:
  `ssh-keygen -Y sign -f KEY -n authority-host-release SHA256SUMS`.
- `share/` holds the command lists the switch runs. All four are required,
  and each must hold at least one command, unless the release's `MANIFEST`
  says `components: static` (a release with no decision services), when a
  list may hold comment lines only:
  - `validators.list`: one validator per line, such as
    `systemd-analyze verify {release}/etc/systemd/app.service`,
    `caddy validate --config {release}/etc/caddy/Caddyfile` or
    `nft -c -f {release}/etc/nftables/rules.nft`. `{release}` becomes the
    absolute path of the release folder, so a validator checks the new
    release, not the live one.
  - `reload.list`: one reload command per line, such as
    `systemctl daemon-reload` or `systemctl reload caddy`. These act on what
    `current` points at, and their arguments may not use `{release}` (a
    program of the release itself may: `{release}/bin/...`, see below).
    They must (re)start
    every decision service the release runs (`systemctl restart`, not only
    `reload`): going back to a release first stops the failed release's
    services, then runs the reload list of the release gone back to.
  - `health.cmd`: one or more health commands, one per line, each of which
    exits 0 when its part is healthy: usually the front end (`/healthz` on
    Caddy) and the application's readiness (`/readyz`). Every line must
    pass. Its arguments may not use `{release}` either.
  - `stop.list`: the commands that stop the decision services, such as
    `systemctl stop ataniq-seat`, run when no healthy release is left, and
    for the release a switch goes back from, before the earlier release is
    reloaded (see the failure cases); the static status page stays. No
    `{release}` in its arguments.

  In each list, blank lines and `#` lines are skipped. A list holds at most 64
  commands and a command at most 32 words. A command is its words
  separated by spaces; no shell runs it, so quotes, pipes, redirections, globs
  and variables are refused. The program is one of:

  - `{release}/PATH`, in any of the four lists: a file of the release
    itself, with an execute bit (`PATH` clean, inside the release), which
    was verified with it and is read-only since its import. It runs as
    `/opt/authority-host/releases/<id>/PATH`, that release's own folder.
  - An absolute path of a protected host program, such as
    `/usr/bin/systemctl`: a regular file with one link and an execute bit,
    owned by root and not writable by its group or by others, in folders
    that are all real folders (not symbolic links: `/usr/bin/systemctl`,
    not `/bin/systemctl` where `/bin` is a link), owned by root and not
    writable by group or others, from the root down; it is checked below
    `--root` and runs as that path below `--root` (the same path on the
    host).
  - A bare name looked up in `/usr/sbin:/usr/bin:/sbin:/bin` (never in the
    caller's `PATH`).

  Any other absolute path (a deployment workspace, a home folder, `/tmp`,
  a symbolic link, a file another account owns or can write) is refused
  when the release is verified (`list-invalid`), before anything runs: its
  bytes are not what was verified, and whoever can write them would choose
  what runs as root. Every program the switch runs gets the
  environment `PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C` and nothing else,
  the working folder `/`, no standard input, and its own process group, killed
  whole at its time limit.

  A signed release contains code that runs as root (its no-AI check, its
  package step, its units), so these lists are consistency checks of an
  honest release, not a privilege boundary: the signature is what decides
  what may run. For the same reason the switch does not check that the lists
  cover what the release ships (that `health.cmd` checks the application's
  readiness and not only the front end, that a release declared static has
  no decision service, that the validators check every changed rule file):
  that coverage is the release builder's job, and a health command that
  passes against a service still running from the old release is a
  packaging error the switch cannot see.
- `bin/ah-noaicheck` is the release's no-AI check, required. `bin/ah-pkgstep`
  is its package step, required when the release's package snapshot differs
  from the host's, and idempotent (see step 3).

### Putting a release on the host

A release is pulled, never pushed. The release builder writes the release
archive `<id>.tar` (see "The release archive") on the build host, which exports
it from a read-only folder. The owner, in his own session on the authority
host, runs `sudo ah-fetch --second-builder-digest <hex> <id>`, `<hex>` the
archive's SHA-256 that a second builder's independent rebuild of the tag
printed (see [DEPLOY.md](DEPLOY.md), step 4: without it the stage accepts
only the fixed changes). The helper
fetches the archive in a sandboxed unit whose network is proven first (see
"The fetch proof: netproof"), has the installed switch make a root-owned copy
of it and check that copy (see "The stage verb"), asks for the owner's
passphrase to sign `SHA256SUMS` with the key that lives on the authority host,
and runs the switch with the stage as the incoming folder:

```
ah-fetch --second-builder-digest <hex> <id>     # as the owner, on the host, in tmux
  ah-switch stage <id> --from <id>.tar ...      # a checked, root-owned copy in stage/
  ssh-keygen -Y sign ... STAGE/SHA256SUMS       # the owner's passphrase
  ah-switch --from STAGE <id>                   # imports the stage into releases/
```

The helper is a thin POSIX `sh` script: every check of the fetched bytes is the
installed switch's. It is installed by hand, once, as `/usr/local/sbin/ah-fetch`,
and later only from a verified live release, like the switch itself (see
[DEPLOY.md](DEPLOY.md), step 2). It reads `/etc/authority-host/fetch.conf`
(`AI_HOST`, `AI_PORT`, `EXPORT`, `SIGN_KEY` and `SIGNERS`), keeps a stage that
was not switched to for `ah-fetch --resume ID`, and fails closed: a step that
cannot be finished stops the run before the passphrase prompt. The first
install is the one step no earlier release vouches for: The bootstrap is trust on first use: the files it installs come from the AI host, and nothing independent of the AI host has vouched for them yet.

The incoming folder must lie outside `releases/`: one that is, contains
or lies beneath `releases/` or anything in it (a release, a staging folder
of an import), compared by the real path with every symbolic link resolved
and by device and inode from the folder up to the root (which a bind mount
keeps), is refused (`incoming-overlaps`) before anything is created or
removed, so an import can never read what it writes or remove its own
input.

The incoming folder may belong to any account. With a pull it is the stage, a
folder only root can write, so nothing swaps it; a folder another account can
write could be swapped for something else while the switch holds its lock, so
it is opened once, with
`O_DIRECTORY`, `O_NOFOLLOW` and `O_NONBLOCK`: a FIFO (even one nobody
writes to), a device or a link put in its place is refused at once
(`release-not-folder`), never waited on, and a different folder is refused
(`file-changed`). The opened descriptor must be a folder and the one the
switch first looked at, and the copy reads through that descriptor, never
through the name again. This needs `/proc`, as the switch's check of its
own and the package step's processes does; without it the incoming folder
is refused (`read-failed`).

`--from` copies the incoming folder into a fresh folder of `releases/`, the
import's staging folder, as new files. The staging folder is
`releases/.import-<id>-<16 random hex digits>`, made new for this import
(`mkdir`, which fails on a name that is there), and it is the only folder
the import ever removes: a folder another import left (a switch that died
while it imported) is neither used nor removed, and every `--from` names
it (`warning: releases/.import-... was left by an earlier import`) for the
owner to look at and remove by hand. The copy holds folders and
regular files only (a symbolic link, device, fifo, socket or hard-linked
file is refused), each file opened without following a link and without
blocking, checked to be the regular file with one link that was listed (the
same inode, of the size the walk saw), and read to that size (one that
changes while it is copied is refused). Modes are
set, not copied: folders 0755 and files 0644, or 0755 when the incoming file
had any execute bit; no set-user-id, set-group-id or sticky bit, extended
attribute or ACL is carried over, and when the switch runs as root the copy
is owned by root:root. Only that copy is then verified, signature-checked,
run and linked; the incoming folder can change afterwards without touching
it. Once the copy is verified it is made read-only (every write bit
removed), its record is written to
`/var/lib/authority-host/imported/<id>`, and it is renamed to
`releases/<id>`. A copy that fails to import or to
verify is removed; `releases/<id>` must not exist already, or `--from` is
refused. A release that was imported stays when a later step fails: switch
to it again without `--from`.

The work of reading a release is bounded, for the import and for the
verification of any release: at most 20000 entries (folders and files),
2 GiB in all and 512 MiB per file, and 10 minutes for the import and the
hashing together. The import charges the bytes it actually writes to the
2 GiB, as it writes them, so an incoming folder that changes during the copy
cannot make it write more: the copy stops at the limit. Going over a limit
fails with its own code (`too-many-entries`, `too-large`, `file-too-large`,
`time-budget`), removes the import's copy and releases the lock. Folders
are read in batches with one folder open at a time, every file is opened without blocking, and a
file that changes size or time, or stops being a regular file, while it is
read is a failure (`file-changed`).

### The stage verb

```
ah-switch [--root DIR] stage ID --from INCOMING_DIR|ARCHIVE.tar [--counter-jump N] [--second-builder-digest HEX]
```

`stage` is the first step of a pull: it makes a root-owned, checked copy of a
release, shows it to the owner, and runs, signs and switches nothing. `--from`
is an absolute path of an incoming folder, copied with the switch's own
import, or of a release archive, a regular file in the canonical form of "The
release archive", which is read in Go and extracted with the same rules for
new files. ID is the release's id and is typed by the owner. `stage` takes only
`--root`, `--from`, `--counter-jump` and `--second-builder-digest`; `--dry`,
`--mode`, `--noaicheck` and `--allow-exec` are usage errors (exit 2).

- **The stage folder.** The copy is a new folder `<id>.<16 hex digits>` of
  `/var/lib/authority-host/stage/` (below `--root`): root-owned, outside
  `releases/` and outside the folder a release is fetched into, and the input
  must lie apart from both. `stage/` itself is made mode 0700 the first time
  and must be a real folder of that mode, trusted as the state folder is. The
  state folder must exist: `stage` never makes it, nor a lock file, a journal,
  `deploy.json` or an import record; it takes the switch lock shared, opens
  `releases/` to read it only, writes nothing in it, and runs no file of the
  release. A stage that passed stays, to be signed and switched from; the
  switch's own `--from` imports it into `releases/<id>` as new files. Only the
  owner's `ah-fetch --drop ID` and `ah-fetch --clean` remove a kept stage; a
  stage that fails removes its own copy. `ah-switch status` names each
  release that has a stage there.
- **The checks, on the copy only.** Folders and regular files with one link
  each (a link, device, fifo, socket or hard link is `bad-entry`); the path
  rules (`bad-name`); every name and sum of `SHA256SUMS`; no
  `SHA256SUMS.sig` brought with the release (`signature-brought`: the owner
  signs on this host, after the stage); `MANIFEST` and `SHA256SUMS` in
  printable ASCII and newlines (`not-printable`: they are shown to the
  owner); `MANIFEST` against the typed ID; the command lists, their programs
  and the units' environment; no execute bit outside `bin/` (`bad-mode`) and no
  empty folder outside `bin`, `etc` and `share` (`empty-folder`); and the
  counter rule of a switch.
- **The counter.** The release's counter must be above the highest counter
  ever attempted and above every counter this host shows (`counter-not-above`),
  a host that never switched counting as 0 only when it has no `current`. A
  counter more than 8 above the highest is refused (`counter-jump`) unless
  `--counter-jump N` names exactly that counter: a counter is used for good,
  and a jump is the owner's choice. `--counter-jump` naming another counter is a
  usage error. The switch applies the same rule to a forward switch, so a
  hand-run switch cannot skip it.
- **The comparison with the live release**, before the summary: every path
  added, removed or changed (an execute bit alone included) is listed in one of
  two classes, and the content of no file is shown. *Expected* by the fixed
  rules: a `MANIFEST` whose `id`, `counter` and `commit` lines alone differ,
  each naming its release (the `commit` value starts with the short commit of
  the release ID), and a plain service unit
  `etc/systemd/system/NAME.service` that is byte for byte the live one once
  the live release ID is replaced by the new one, `NAME` a valid plain
  systemd unit name (letters, digits and `:_.-` only, not starting with `.`
  or `-`, the whole name at most 255 bytes); no other file of
  `etc/systemd/` has a fixed rule: not a drop-in of any unit, a template or
  an instance (`@`), a unit of any other type, nor the systemd manager's own
  configuration (`etc/systemd/system.conf.d/`, say). Without a matching
  second build the stage's `SHA256SUMS`, the bytes you sign, must also be
  byte for byte the form the release builder writes of its own lines (one
  line `<sha256>  <path>` per file, sorted by path, nothing else: no blank
  line, no binary marker, a final newline), or the stage fails with
  `compare-failed` naming `SHA256SUMS`. *Expected* by a
  matching second build: with a matching `--second-builder-digest HEX`, every
  change. *Unexpected*: every other change, in any folder (`bin/`, `etc/`,
  `share/` or another), added, changed or removed, a mode-only change and a
  meaningful change of `MANIFEST` or of a unit included. An unexpected change
  fails the stage with `compare-failed`, naming it (the first one, and how
  many there are) and saying that a matching second build is needed, before
  anything is signed: in practice every pull carries the digest of an
  independent rebuild of the tag. With no live release (no `current`) no
  fixed rule explains any path: the stage refuses the release with
  `first-release-needs-builder` unless a matching `--second-builder-digest
  HEX` is given, so a first release is checked only by a matching second
  build. Every path is printed whole, escaped, never cut. The head line says
  how many were expected and unexpected, and the last says
  `every change is explained by the fixed rules`,
  `every change is explained by a matching second build`, or which change
  needs a matching second build. A comparison that cannot be made whole (a
  read, a bound, a file that no longer matches its sums, a live release that
  does not verify, a line that cannot be written) fails the stage with
  `compare-failed` the same way.
  `--second-builder-digest HEX` is for a stage from a release archive only
  (any other `--from` is a usage error): `HEX` is the archive's SHA-256 as a
  second builder printed it, 64 lowercase hex digits, and the stage compares
  it with the digest of the archive it read. An archive whose digest is not
  `HEX` is refused with `builder-digest-mismatch`, before anything is signed.
  An equal one means the archive is what the tagged source builds, so every
  change is expected.
  The stage looks at `--from` again before it opens it: when it finds no
  regular file there any more, it fails with `file-changed`. A swap between
  that look and the opening fails it too, with `file-changed`,
  `release-not-folder` (a link) or `read-failed`.
- **The summary and the digests.** One screen, every value quoted: the id, the
  counter, the commit, the build host's class, the Go version, the package
  snapshot, the components, the number of files, the services and the number
  of commands, then `digest:` and `sums digest:`. For an archive `digest:` is
  the SHA-256 of the archive, the one a second build is compared with, and
  `sums digest:` that of `SHA256SUMS`, the bytes a signature covers; for a
  folder `digest:` is that of `SHA256SUMS`. A line that cannot be written is an
  incomplete stage.
- **Exit codes.** 0 staged, 1 failed (the line `stage: FAILED: CODE: ...` and
  `result: not staged; nothing is kept`; no copy is left, nothing recorded), 2
  usage, 3 locked.

The failure codes of a stage and of the archive:

| Code | Meaning |
| --- | --- |
| `counter-not-above` | The counter is not above the highest ever attempted, or the counter another release shows: build a higher counter |
| `counter-jump` | The counter is more than 8 above the highest ever attempted and `--counter-jump` does not name it: if the jump is meant, run again with `--counter-jump N` |
| `signature-brought` | The incoming folder or archive holds a `SHA256SUMS.sig`: a release is signed on this host, after its stage |
| `not-printable` | `MANIFEST` or `SHA256SUMS` holds a byte that is not printable ASCII or a newline; the message names the file, the line and the byte |
| `compare-failed` | A change that is neither one of the fixed changes nor explained by a matching `--second-builder-digest`, a `SHA256SUMS` that is not in the release builder's form with no matching `--second-builder-digest`, or a comparison with the live release that could not be made whole; nothing may be signed |
| `first-release-needs-builder` | The host has no live release, so no fixed rule explains any change, and no matching `--second-builder-digest` was given: a first release is checked only by a matching second build |
| `bad-mode` | A file outside `bin/` has an execute bit |
| `empty-folder` | A folder other than `bin`, `etc` and `share` holds nothing |
| `archive-invalid` | The release archive is not in the canonical form `ah-release build` writes (a header, type, field, order, padding or end that differs), or what was parsed, written again, does not have the archive's length and SHA-256 |
| `bad-name` | A name or path breaks the path rules (see "The release archive") |
| `bad-entry` | A link, device, fifo or socket, a hard-linked file, or an archive entry that is not a folder or a regular file |

Any other code of "Failure cases" applies to the copy too (`sums-mismatch`,
`file-not-listed`, `file-missing`, `manifest-mismatch`, `list-invalid`,
`unit-env-missing`, `too-many-entries`, `too-large`, `file-too-large`,
`file-changed`).

### The release archive

`ah-release build` writes, beside the release folder, the release archive
`<id>.tar` and prints `archive <id>.tar (N bytes) sha256 HEX`: the one file
that carries a release from the host that builds it to the authority host. Its
form is canonical, so two builders of the same inputs write the same bytes and
one SHA-256 covers the content, the modes and the folders. `ah-switch stage`
reads it back and refuses anything else:

- **Format.** Uncompressed USTAR: 512-byte headers (magic `ustar`, version
  `00`), each file's content padded with zero bytes to a whole block, and two
  zero blocks at the end, nothing after them. Entries are sorted by the bytes of
  their paths, every folder is an entry of its own before what it holds, and no
  path comes twice. Only folders and regular files appear: no link, device,
  FIFO, PAX or GNU record and no extended attribute. Owner and group 0 with no
  names, time 0, folders mode 0755, files below `bin/` 0755 and every other
  file 0644.
- **Limits.** A path inside a release is at most 255 bytes (the USTAR limit: a
  header names it in a 100-byte name field, or split at a slash into a 155-byte
  prefix and a name of at most 100), one name of it at most 100 bytes of letters,
  digits and `._@+-`, and a folder at most 16 names deep (a file one more). At
  most 20000 entries, 2 GiB in all and 512 MiB a file, the switch's own limits.
- **Modes and folders.** No execute bit outside `bin/` (`bad-mode`) and no empty
  folder other than `bin`, `etc` and `share` (`empty-folder`): the builder and the
  switch hold the same rules, in the archive and in an incoming folder.
- **The digest.** `stage` re-encodes what it parsed and requires the same length
  and SHA-256; that SHA-256 is the `digest:` the summary prints and the one a
  second builder's must equal. `SHA256SUMS` stays the signed object.

### The fetch proof: netproof

```
ah-switch netproof UNIT --allow ADDR
```

`netproof` proves, before the fetch client of a pull starts, that the transient
fetch unit `UNIT` may reach only `ADDR`. From `systemctl show`, each output
parsed as a whole: `IPAddressDeny` is `any`, `IPAddressAllow` is exactly
`ADDR`, `IPAccounting` is `no`, the unit's own filter paths and
`RestrictNetworkInterfaces` are empty, and no parent slice, from the unit's
`Slice` up to `-.slice`, sets an address list, a filter path or accounting; the
slices must be the folders of the unit's `ControlGroup`. From the kernel:
cgroup_skb programs are attached to the unit's own cgroup for ingress and for
egress, and the unit, its main process, its cgroup and its slices are the same
after the query. It prints the escaped report and exits 0 only on a full proof,
1 on any refusal (`netproof: REFUSED:`), and 2 on a usage error, which includes
not running as root and any `--root`. `ah-fetch` opens the unit's gate, the one
byte its first process waits for, only when `netproof` exits 0.

### The switch policy

`/etc/authority-host/switch-policy.json` (below `--root`) says how strict
every switch must be: a forward switch, `--rollback-to previous`, the
automatic return to the old release after a failed health check, and the
resume of an interrupted transaction (which also keeps the trust the
transaction began with; see "The journal and recover").

```
{"min_mode": "signed",
 "allowed_signers": "/etc/authority-host/allowed_signers",
 "principal": "release-signer"}
```

- `min_mode` is `manual` or `signed`, the weakest mode a switch may use.
  `--mode` may only be as strict or stricter.
- `allowed_signers` is the ssh allowed signers file and `principal` the
  identity a release must be signed by; both are required for signed mode.
  The signature namespace is fixed: `authority-host-release`.
- No other key is accepted. The file must be exactly one JSON object with
  each key given once and spelled exactly as above: a second object or any
  other text after it, a key given twice (which a plain JSON reader would
  settle by keeping one of them), or a key in other letter case
  (`MIN_MODE`, `Min_Mode`), alone or beside the key itself (which a plain
  JSON reader would take for that key), is refused as `policy-invalid`.
  The state files (`deploy.json`, `txn.json`, the import records) are read
  with the same checks. The policy file, the signers file
  and every folder above them must be owned by root and not writable by
  group or others (the same check as the state folder); otherwise, or when
  the policy does not parse, the switch does nothing but the stops a
  transaction still owes: under the lock, a journal in `stopping` (see
  "The journal and recover") is resumed first, with the trust it began
  with, since stopping needs no signers file (the host's stop list runs,
  and each release's list when the release still verifies); then the
  error is reported, and nothing else is resumed or started. `recover`
  does the same, and `recover --services-stopped`, which runs nothing,
  needs no policy.
  Each file is read from the descriptor that was checked, never opened
  again by its name, and `ssh-keygen` is given a private copy of the
  signers file made from that descriptor (mode 0600, in a new folder of
  mode 0700, removed afterwards), so what is verified against is what was
  checked.
- Without the file the policy is manual: unsigned releases are accepted.
  `deploy.json` then records `trust: manual`, and `status` says
  `trust: manual: no switch policy, unsigned releases are accepted`.

### Commands

```
ah-switch [--root DIR [--allow-exec]] [--dry] [--mode manual|signed] [--noaicheck PATH] [--from INCOMING_DIR] [--counter-jump N] ID
ah-switch [--root DIR [--allow-exec]] [--dry] [--mode manual|signed] [--noaicheck PATH] --rollback-to previous
ah-switch [--root DIR] stage ID --from INCOMING_DIR|ARCHIVE.tar [--counter-jump N] [--second-builder-digest HEX]
ah-switch netproof UNIT --allow ADDR
ah-switch [--root DIR] status
ah-switch [--root DIR [--allow-exec]] boot
ah-switch [--root DIR [--allow-exec]] [--dry] recover --counter N
ah-switch [--root DIR [--allow-exec]] [--dry] recover --package-state SNAPSHOT
ah-switch [--root DIR [--allow-exec]] [--dry] recover --services-stopped
ah-switch [--root DIR [--allow-exec]] [--dry] recover --discard-journal TXN
ah-switch [--root DIR] [--dry] inhibit-clear --asked WORDS
ah-switch [--root DIR] [--dry] ack --txn ID[,ID...] --asked WORDS
```

- `--root DIR` is the folder that holds `opt/authority-host`,
  `var/lib/authority-host` and `etc/authority-host`; it is `/` on the host
  and a scratch folder in tests. It is also passed to the no-AI check, which
  then scans that folder. The programs a switch runs (validators, the
  package step, reloads, the stop list and health commands) act on the host
  itself whatever the root, so with a root other than `/` a switch or
  rollback is refused (exit 2) unless `--allow-exec` is given too, which is
  meant only for an isolated test runner whose commands touch nothing live.
  Without it only `--dry` and `status` work there; they run no program.
- `--mode manual` checks `SHA256SUMS` only; `--mode signed` also checks
  `SHA256SUMS.sig`. Without `--mode` the switch policy's minimum applies; a
  mode weaker than the policy is refused (exit 2), and `--mode signed`
  needs the policy's `allowed_signers` and `principal`.
- `--from INCOMING_DIR` imports the release from that folder first (see
  above). With `--dry` nothing is imported: the incoming folder is checked
  in place, apart from the owner and the modes, which the import would set.
- `--counter-jump N` names the release's own counter, for a switch or a stage
  whose counter is more than 8 above the highest ever attempted; without it
  that jump is refused (`counter-jump`). A counter is used for good, so a jump
  is always the owner's choice. Naming another counter, or giving it to
  `--rollback-to`, `status`, `boot`, `recover`, `inhibit-clear` or `ack`, is a
  usage error.
- `stage ID --from INCOMING_DIR|ARCHIVE.tar` makes a checked, root-owned copy
  of a release in the stage folder and shows it, and `--second-builder-digest
  HEX` gives it a second builder's digest of the archive, which it compares
  with the archive's own (see "The stage verb"). `netproof UNIT --allow ADDR` proves a fetch unit's network (see "The
  fetch proof: netproof"). Neither runs, signs or switches anything of a
  release.
- `--noaicheck PATH` runs another no-AI check program instead of the
  release's `bin/ah-noaicheck`. `PATH` is an absolute path on the host
  (below `--root`), and the program must be protected code: a regular
  file with one link, owned by root and not writable by its group or by
  others, in folders that are all real folders, owned by root and not
  writable by group or others, from the root down; otherwise the switch
  is refused at noaicheck before anything runs. Its SHA-256 is taken
  through the descriptor that was checked and journaled with the
  transaction, and before every run of it (each phase, a resumed one
  included) it is checked again and copied from the descriptor that was
  checked into a private copy (mode 0700, in a new folder of mode 0700 in
  the state folder, removed after the run), hashed as it is copied and
  hashed again from the copy; that copy is what runs, so an override
  replaced meanwhile (while the switch lists the firewall, for example)
  never runs. A program or copy that no longer matches is not run
  (`noaicheck-changed`), which fails the check. The default, the imported
  release's own checker, is a file of the verified, read-only release and
  runs where it is. The flag is refused, exit 2 before anything is looked
  at, when `SUDO_UID` or `SUDO_USER` is set in the switch's environment:
  sudo always sets them and a sudo rule cannot unset them, so a caller with
  a rule for the switch could otherwise replace the check with a program
  that always passes. The override is for the owner's own root session; a
  root shell started with `sudo` is not one, it needs a real root login.
- `--rollback-to previous` goes back to the release `previous` points at. It
  accepts that release's id too, and refuses any other.
- `--dry` prints every step and what it would do, runs no program and changes
  nothing: no link, no state file, no lock file. It still reads and checks
  the release (sums, manifest, lists, the record of its import, the
  counter, the package state, a `--noaicheck` program) and the host's
  stop list, and it is refused while a switch holds the lock or a
  transaction is still to resume (a journal that does not match the host
  included). A dry run of a request whose outcome is owed (see "The
  journal and recover") shows that outcome and changes nothing either:
  the outcome stays owed to the real request; a dry run of another
  request while one is owed is refused as the request would be.
- `status` prints `current`, `previous`, the highest counter, the trust of
  the switch policy, a transaction still to resume and its phase (with the
  stop commands that failed, when it is stopping), the host's stop list,
  whether decisions are inhibited, every outcome owed
  (`outcome owed (request ..., transaction ...)`, with the `ack` command
  that acknowledges it, its `--txn` filled in; while a transaction is
  still to resume, `outcome owed, not final (...)` and no `ack` command,
  since settling it may still change the outcome owed under the same
  transaction and `ack` is refused until then), the owner's last
  acknowledgement, the kept stages, and the last outcome from
  `deploy.json`. It takes the lock shared, so what it prints is
  one state between two switches: while a switch runs it exits 3, and
  while it reads, a switch is refused with exit 3. It changes nothing, and
  it prints all of it or nothing, but for two parts that cost only their own
  line: a host stop list that cannot be used (`host stop list: CODE: ...; a
  switch is refused until it is usable`) and a stage folder that cannot be
  opened, trusted or read (`kept stages: cannot be read: CODE: ...`).

  Each release with a stage in `/var/lib/authority-host/stage/` has one line,
  however many stages it has: `kept stage: ID: ah-fetch --resume ID goes on
  with a kept one, ah-fetch --drop ID removes it`. A name there that is not of
  the form `<id>.<16 hex digits>` is no stage and is not shown. The line says
  that a stage is there, not that it passed: a stage takes the lock shared
  too, so one that is still being made is listed. The status that `ah-fetch`
  prints after its switch comes when it has removed the stage it switched to,
  and lists that stage only when the removal failed.
- `boot` qualifies `current` again after a reboot, with decisions
  inhibited meanwhile, and lifts only the inhibit it wrote itself; it takes
  only `--root` and `--allow-exec`. See "Boot requalification" under "The
  decision inhibit".
- `recover --counter N` writes a missing or broken `highest-counter`,
  `recover --package-state SNAPSHOT` settles an unknown package state,
  `recover --services-stopped` settles a transaction whose stop commands
  failed, and `recover --discard-journal TXN` sets aside a journal that
  does not match the host; see "The journal and recover".
- `inhibit-clear --asked WORDS` removes the decision inhibit on the
  owner's word; see "The decision inhibit".
- `ack --txn ID[,ID...] --asked WORDS` acknowledges the outcomes owed,
  named by their transactions, on the owner's word; see "The journal and
  recover".

The switch does not check who calls it, and no account is made to call it: there
is no deploying account and no sudo rule for the switch. A release is pulled by
the owner, in his own session (`sudo ah-fetch`, see [DEPLOY.md](DEPLOY.md)), and
`inhibit-clear`, `ack` and `recover` run only from the owner's own root session;
a blanket `NOPASSWD: ALL` for some account would hand every verb to it, so no
account that is not the owner's has one. `boot` is root's alone in the same way:
its unit runs it as root at every boot, the owner may run it from the same root
session, and no sudo rule names it.

Flags may come before or after the id.

### Steps

`ah-switch ID` prints each step and stops at the first failure. Up to the
renames in step 6, a failure leaves `current` as it was (a package step
that already ran stays applied, and `deploy.json` says so, or says that
the package state is unknown; after a package step the decision services
are stopped and decisions stay inhibited, see step 4).

0. **import** (only with `--from`): the incoming folder is copied into a
   staging folder of its own, `releases/.import-ID-RANDOM`, as described
   above.
1. **verify**: `releases/ID` (or the import's copy) must be a folder, not a
   symbolic link, and pass the check of an imported release above (without
   `--from`, the record of its import included). Every
   file in it must be listed in `SHA256SUMS` and match it; a file not
   listed, a listed file missing or changed, a listed path that escapes the
   folder or is not clean, or a link or special file in the folder is a
   failure. In signed mode the signature must verify:
   `ssh-keygen -Y verify -f ALLOWED_SIGNERS -I PRINCIPAL -n authority-host-release`
   checks the sums, with the signers file and the principal of the switch
   policy (the principal is never discovered from the signature, so another
   identity of a shared signers file cannot authorize a release). Then
   `MANIFEST` must match the id and the command lists must parse.
   Last, in a switch forward, comes the unit environment check: for each
   service unit of the release, the switch reads the variables its
   `ExecStart=` (and `ExecStartPre=`, `ExecStartPost=`, `ExecReload=`,
   `ExecStop=`, `ExecStopPost=` and `ExecCondition=`) lines refer to
   (see the rules below for what systemd expands), and the `Environment=`
   lines, `PassEnvironment=` names and `EnvironmentFile=` files the unit and
   its drop-ins (those of the host, see the rules below) name, read as the
   switch will leave them on the host, below `--root`. systemd expands a variable
   nothing sets to nothing and starts the program all the same, so a host
   whose `seat.env` predates its unit (it still holds `SEAT_GATE` where the
   unit takes `SEAT_GATE_ARGS`) would fail only when the program exits
   with a usage error, after the switch has stopped the services. A unit
   that requires an environment file which does not exist would not start at
   all. The check refuses both before anything is stopped or moved:
   `step 1/9 verify: FAILED: unit-env-missing: unit ataniq-seat.service:
   ExecStart refers to $SEAT_GATE_ARGS, which nothing sets: ...`, naming the unit, the variable
   and what to correct: a file of the host, a drop-in or link of the host to
   change or remove, or that it takes a release that sets the variable. With
   `--from` the refused release is not imported, so the same command runs
   again once the host is corrected, and a dry run refuses the same way. The
   check runs a second time in step 3, after a package step. The rules:
   - A variable is set when an `Environment=` line, a `PassEnvironment=`
     name or a line of an environment file gives it a value; the files are
     read in the order listed, a later one overriding an earlier one and
     all of them overriding `Environment=`, which overrides the
     `PassEnvironment=` names, as systemd does. An empty `Environment=`,
     `PassEnvironment=` or `EnvironmentFile=` line drops what came before it
     in its own list only: an empty `Environment=` keeps the
     `PassEnvironment=` names, and an empty `PassEnvironment=` keeps what
     `Environment=` gave. A refusal names the file whose empty line dropped
     the variable or the environment files.
     The check reads names and whether a value is empty, never a value, and
     prints no value.
   - The drop-ins are those systemd applies to the unit: the host's `*.conf`
     files of `UNIT.d`, of the prefix folders (`ataniq-.service.d` for
     `ataniq-seat.service`) and of the type's `service.d`, each in
     `/etc/systemd/system`, `/run/systemd/system`,
     `/usr/local/lib/systemd/system`, `/usr/lib/systemd/system` and
     `/lib/systemd/system`. A file of the same name in an earlier folder
     (the unit's own before the prefix and the type, `/etc` before `/run`
     before `/usr`) hides the later one; the files are applied in the order of
     their names. A folder that does not exist, a link to nothing and a path
     that is no folder hold no drop-in. A folder that cannot be read (a loop
     of links, a link that climbs above the root, a permission, a listing that
     breaks off) is refused, naming the unit, the folder and the reason, since
     it may hold a drop-in that changes the unit: correct or remove it.
   - A drop-in that the release ships
     (`etc/systemd/system/UNIT.d/NAME.conf`) counts only when a link of the
     host leads to it. systemd looks for drop-ins in the folders above, not
     beside the target of a unit's link. Link the file, or the whole folder
     `UNIT.d`, once:
     `ln -s /opt/authority-host/current/etc/systemd/system/UNIT.d/NAME.conf
     /etc/systemd/system/UNIT.d/NAME.conf`. For a link of the file, make the
     folder `/etc/systemd/system/UNIT.d` first when it is missing. The link can
     be made before the switch, while it still leads to nothing: the check reads
     `current` as the switch will leave it, and the no-AI check passes over a
     drop-in link that dangles until then. A drop-in to which no link leads
     sets, drops, requires and hides nothing, and is not refused by itself. When
     it would set a missing variable, the message names it and, when that link
     alone would set the variable, the link to make. It does the same for a
     variable that the unit or a drop-in sets empty, when the link would give it
     a value.
   - The check does not read the environment of the manager itself:
     `DefaultEnvironment=` of `system.conf` and its drop-ins and what
     `systemctl set-environment` set are state of the running manager. A
     variable that only they give is refused, and the refusal says in its
     "where looked" part that the environment of the manager is not read: give
     the variable in an environment file or an `Environment=` line of a drop-in
     instead.
   - A symbolic link on the way to an environment file or a drop-in is
     followed as systemd follows it, one component at a time inside `--root`:
     an absolute target starts again at the root, and `..` stops at it. A
     drop-in linked to `/dev/null` is masked: it sets nothing and hides a
     drop-in of the same name in a later folder, and an `EnvironmentFile=`
     that ends at `/dev/null` is an empty file. A link whose target climbs
     above the root, on the host's own root `/` too, or a loop of links, is
     refused as unreadable, naming the path.
   - `/opt/authority-host` is read as the switch will leave it: `current`
     leads to the new release, `previous` to the release that is live now (on a
     first switch it stays as it is), and `releases/ID` holds the new release,
     also when `--from` has not imported it yet. So a drop-in, a folder of
     drop-ins or an environment file that the host links through `current` is
     that of the new release, never that of the live one, and the check says
     the same of a release before the switch and after it. A message names such
     a path of the host with the place it leads to, `/etc/x.env (after the
     switch /opt/authority-host/releases/ID/etc/x.env)`: the live release may
     hold another file there. A file of a release is never the owner's to edit
     or create. The message says to remove the link, to set the variable in a
     drop-in of the host, or to take a release that sets it. When a folder is
     linked, the link to remove is that of the folder: the paths behind it are
     files of the live release today, so nothing is removed or added there.
   - A drop-in of the host that is a link to a target that does not exist is
     passed over when no other drop-in of the host with the same name says
     anything: there is none, or it is empty or masked. Beside a drop-in of the
     same name with text, in a later folder of the host, the check
     cannot say which of the two systemd uses. It refuses and names both
     files: remove the link or restore its target. A link into
     `/opt/authority-host` follows the same rule when its target does not exist
     after the switch. The remedy is then to remove the link.
   - A variable that is defined but empty (`NAME=` or `NAME=""`) is refused,
     as one that is missing is: the program gets nothing either way. A unit
     declares a variable it takes optionally with a comment line of its
     own, which systemd ignores: `# ah-switch-optional-env: NAME [NAME ...]`.
     An optional variable may be empty and may be absent, since systemd
     expands both to nothing. The seat's unit declares `SEAT_NOTIFY_ARGS`
     so, which is why the owner leaves it empty or absent with named gate
     entries.
   - An `EnvironmentFile=` whose path begins with `-` is optional: when it
     is missing, or cannot be resolved or read for any reason (a folder, a
     relative path, a link that leaves the root, a permission), it sets
     nothing and is not refused by itself, as systemd ignores it. The path of
     a required one must be absolute, or it is refused. A required one that
     cannot be read is refused as unreadable, and the variables of that unit
     are judged once it can be read. A required one that does not exist, or a
     required glob that matches no file, is refused by itself, also in a unit
     whose command lines refer to no variable, because systemd would not start
     the unit: `unit UNIT: /etc/x.env, which EnvironmentFile= of FILE
     requires, does not exist, so systemd would not start the unit: create
     it`. When no variable is missing, an empty file is enough to start the
     unit. For a path that leads into `/opt/authority-host`, with no wildcard
     before the link that leads there, the message names a link or a drop-in
     line of the host to correct or says which release it takes. It never says
     to create that file. A glob may stand in any component of the path
     (`/etc/app*/x.env`) and is matched on the host; a wildcard does not match
     a name that begins with a dot, nor a folder. A path with a specifier other
     than `%%` cannot be resolved, nor can a glob that the switch does not read
     as systemd does: a negated bracket (`[!a]`, `[^a]`), a character class
     (`[[:digit:]]`) or an unclosed `[`. The check says so. It refuses no
     variable of that unit that is missing or empty before that path is read,
     since the file may set it, but it still refuses one that an environment
     file read later sets empty. It says so of a required path in a unit without
     a variable too, since it cannot tell whether the file exists. A stage then
     fails, and a switch goes on, unless it refuses something else.
   - An environment file is read as systemd reads it: blank lines and lines
     starting with `#` or `;` are skipped, a line is `NAME=VALUE`, and a
     value may be quoted (across lines) with `'` or `"` when the quote
     stands at its start or right after a closing quote. A quote further in
     (`NOTE=owner's host`) is an ordinary byte and hides no line below it.
   - Only what systemd expands is counted. The line is split into words
     first: `$NAME` counts when it is the whole word (quotes removed), and
     `${NAME}` anywhere in a word. `--opt=$NAME` is not expanded by systemd,
     and a command run through a shell (`/bin/sh -c 'exec app $NAME'`) is one
     word the shell expands itself, so neither is counted. A line whose
     executable has the prefix `:` is not expanded at all and is skipped.
   - The variables systemd sets for a service itself (`$MAINPID`, `$HOME`,
     `$USER`, `$INVOCATION_ID`, `$RUNTIME_DIRECTORY` and the like) need no
     source, and `$$` is a literal dollar sign.
   - A rollback is never refused for it: the old release goes back to a host
     that may have moved on, so what the check finds is printed as
     `unit environment: WARNING: ...` and the rollback goes on, in step 3 too.
     `current` is then read as the release that is gone back to, and `previous`
     as the one that is live now.
2. **counter**: the counter must be above the highest ever attempted
   (`highest-counter`) and above every counter the host shows besides it:
   the releases `current` and `previous` point at, the counter of the last
   forward switch `deploy.json` records as having used its counter
   (`counter_used`), the highest counter of `counters.log`, and every
   other release folder in `releases/` (the counter of its name, and of
   its `MANIFEST` when that can be read), so a `highest-counter` restored
   from an older state cannot admit an old release again. A rollback skips
   this rule but accepts only the release `previous` points at, and only
   when that release folder is there.

   `counters.log` holds one line `COUNTER ID TIME` per forward switch that
   used its counter, appended and synced (with its folder) before
   `highest-counter` is written, and checked like the other state files.
   It is only ever appended to, so it keeps the evidence of an attempted
   counter that nothing else shows any more: `deploy.json` recording a
   later rollback or failure, the release folder removed, or
   `highest-counter` restored from an older copy. A line cut short by a
   crash (the end of the file after its last newline) is not an attempt
   and is cut off before the next line is appended; any other line that
   does not parse stops the switch, as unreadable evidence does.

   Before any of the steps, and before anything is recorded, a switch or
   rollback checks `highest-counter` itself against the counters the host
   used (the links, `deploy.json` and `counters.log`): one that cannot be read
   (`counter-invalid`), one missing on a host that used counters
   (`counter-missing`; none means 0 only on a host that has no `current`
   yet), or one below a counter used (`counter-invalid`) stops it, with
   nothing recorded, so that `deploy.json` stays as evidence for `recover`.
   What the evidence needs and cannot read (a link, `deploy.json`,
   `counters.log`, the folder of releases) stops it the same way; it is
   never taken as no evidence.
3. **packages**: when the manifest's `package_snapshot` differs from the one
   recorded in `deploy.json`, the release's
   `bin/ah-pkgstep --release DIR --from OLD --to NEW` runs, within 30 minutes
   (taking a filesystem snapshot first is that program's job). The no-AI
   check of step 4 runs once before it, on the release's own inputs, while
   nothing has changed or begun, and once more after it, with the
   validators, on the host as the step left it. The transaction begins
   (`decisions.inhibit`, then the journal) just before the step runs. A
   changed snapshot and no `bin/ah-pkgstep` is a failure
   (`package-step-missing`). A static release (`components: static`)
   changes no package, so one whose snapshot is not the one `deploy.json`
   records (built with the wrong `--package-snapshot`) is refused here,
   before the transaction begins and before its step or any check runs
   (`package-step-failed`, `build it with the host's --package-snapshot
   ... and a higher counter`): current, the services, the inhibit and the
   host's known snapshot stay as they are, and the release rebuilt with
   that snapshot and a higher counter switches (the same id again is
   refused at import as `release-exists`). On a first switch, with no
   `current` and no snapshot recorded, its step runs as any other. While
   the package state is unknown a static release is refused at this step
   too (`package-state-unknown`), before anything begins: its step changes
   no package and exits 0 for an empty `--from`, so it could only certify
   a state nothing established. And on a host with a `current` and no
   recorded snapshot (`deploy.json` missing, or written since without
   one) it is refused (`package-step-failed`, `a static release cannot
   establish one`): that is no first switch, and only a release with a
   package step of its own can establish the snapshot. The step's
   progress is journaled in
   `txn.json` (`started`, with its process id and start time once it runs,
   then `done`), and on success the new snapshot is what `deploy.json`
   records from then on, even when a later step fails.

   After the step the unit environment check of step 1 runs again, before
   anything else: the packages may have installed a drop-in, an environment
   file or the target of a dangling link, and nothing says before the step what
   it will write. A refusal is `step 3/9 packages: FAILED: unit-env-missing:
   ...`. `current` was not moved and no counter was used, but the new packages
   are installed, so it ends as every failure after a package step does (step
   4): the decision services are stopped and decisions stay inhibited. Correct
   what the message names, acknowledge the outcome owed and switch to the same
   release again without `--from`; the package step does not run again. A dry
   run cannot see what the packages change, and says so.

   A step that exits with a failure, or is interrupted, may have changed
   some packages: the host's package state is then **unknown**.
   `deploy.json` says `package_state: unknown` with the two ends of the step
   (`package_from`, `package_to`), and records neither as the host's
   snapshot. Every later switch and rollback is refused
   (`package-state-unknown`, nothing run) until either the owner states
   which end the host is at, with
   `ah-switch recover --package-state SNAPSHOT` (recorded with the time in
   `package_stated_at`), or a switch to a release of the snapshot the step
   went to, with a package step of its own (not a static release), runs
   the step again, from the same `--from`, to the end. So
   `bin/ah-pkgstep` must be idempotent: run twice with the same `--from`
   and `--to` it must end in the same state.

   The step never overlaps another: it runs in its own process group, is
   killed when the switch dies (where the system has a parent-death signal),
   and is given the switch's lock file as its descriptor 3, so the lock
   stays held as long as the step or anything it started keeps that
   descriptor open. The journal records the step's process id and start
   time, and the process id and start time of the switch driving the
   transaction; a command refused by the lock says which holds it: `an
   active ah-switch (process N) holds the lock`, or `surviving helper pid
   N (start time matches): stop it or reboot` when the switch is gone and
   its package step still runs (exit 3 either way, nothing killed or
   changed). Stop that step by hand, or reboot, then run the command
   again, which settles the transaction. Before an interrupted step is settled, the switch makes
   sure it has ended: a process of the journaled id and start time still
   running has its process group killed; a process of that id with another
   start time is another process; processes left in its group with no
   such process are refused (`package-state-unknown`), and are the owner's
   to stop.
4. **noaicheck**: the new release's no-AI check runs in its first phase,
   `bin/ah-noaicheck --phase pre --root ROOT --release DIR --require-policy`,
   and must exit 0 within 5 minutes: before the package step when there is
   one (a failure then changes nothing), and before the validators on the
   host as it now is. A failure of the second, of a validator, or of the unit
   environment check of step 3, after a package step ran is a failure of a host
   that changed and that nothing qualified since: the transaction stops the
   decision services (the stopping phase, below), decisions stay inhibited, and
   it exits 1. This
   phase scans the release's own files (the units under its `etc/systemd`
   and the environment names they set) and the host's AI binaries and
   credentials, but not the listening ports and the firewall digest: those
   are still the old release's until the reload, and are checked in step
   8. Any other exit status is a
   failure, including the check's own report that it could not finish
   (`HIT incomplete`): it is never a warning.
   The switch prints none of the check's `HIT` lines, here or in step 8: a
   failure shows only `noaicheck-failed`, the exit status and `run it by hand
   to see its hits`. The owner reads the lines by running the same
   command by hand, from a real root login, on the imported release
   (`/opt/authority-host/releases/ID/bin/ah-noaicheck`, with `--nft-listing`
   for phase `post`).
5. **validate**: each command of `share/validators.list` must exit 0, within
   30 seconds each.
6. **switch**: first the journal `txn.json` says `links` (and, on a forward
   switch, that the counter is used) and is synced with its folder; on a
   forward switch the counter is then appended to `counters.log` and
   `highest-counter` is set to the new counter: it
   holds the highest counter ever attempted, so a release whose switch got
   this far cannot be switched to again, even after it failed or was put
   back; build the next counter. Then `previous` is pointed at the old
   target of `current`, and a new link `current.new` is made and renamed
   over `current`, so there is never a moment without `current`; each
   rename is followed by a sync of the folder. Then the journal says
   `activating`. When replacing a release in either direction, the host stop
   list runs first, then the departing release's stop list if it verifies.
   The inventory includes shipped service files and the owner of each shipped
   `NAME.service.d/*.conf`, even when the host supplies `NAME.service`.
   The switch asks systemd about each of these services, including units
   shared with the target and instances of shipped templates. A unit must be
   inactive or absent before the target's `share/reload.list` runs.
   Each reload has a 30-second deadline.
   Before decisions resume, services unique to the departed release are
   checked again. A failure names the unit and leaves the journal retryable.
   Correct the host stop list or manager failure and repeat the request.
   A missing service inventory in legacy `deploy.json` also holds the
   inhibit, even if unit links survive. Stop the decision services by hand,
   make the original imported release available and run
   `ah-switch recover --services-stopped` before retrying.
7. **health**: the commands of `share/health.cmd` run in order until one
   round in which every one of them exits 0, a new round every 2 seconds.
   The 60 seconds are one deadline for the whole check: each command gets at
   most 10 seconds and never more than what is left of the 60, no command
   starts once they are over, and a round that ends after them does not
   count. A static release with no health command is healthy at once.
8. **postcheck**: the no-AI check runs again, in its last phase, on the host
   as the reload left it: the switch runs `nft list ruleset` (within 30
   seconds; its output at most 4 MiB), writes what it printed to a file of
   mode 0600 in a new temporary folder of mode 0700, and runs
   `bin/ah-noaicheck --phase post --root ROOT --release DIR --require-policy --nft-listing FILE`,
   which checks everything, the live listeners and the loaded firewall
   against the release's pinned digest included, and must exit 0 within 5
   minutes; the folder is removed afterwards. A failure, or a failing `nft`
   (`nft-listing-failed`, and the check does not run), goes back as a
   failed health check does, so a release whose units open a new listener
   or set a provider variable is never recorded as `ok`. The check program
   is journaled, so a resumed activation runs the same one. Going back to
   the old release runs the check again, its own (or the journaled
   override), on the host as it then is: the package step may have changed
   it since that release passed.
9. **record**: the journal says `done` with the outcome; the link folder is
   synced once more, `deploy.json` is written (a temporary file renamed over
   the old one), the outcome is added to `owed.json` (see "The journal and
   recover"), and the transaction ends: when it ended healthy the journal
   is renamed over the decision inhibit and that file is then removed;
   otherwise the inhibit is rewritten with the outcome as its reason and
   the journal is removed (see "The decision inhibit"). Only then does the
   switch print `result: ok` and exit 0. When any of that fails it prints
   `result: unresolved`, exits 1 and leaves the journal (in the inhibit,
   once renamed), and the next command records the outcome.

A link is taken as moved only once its folder is synced. A rename that is
visible but whose folder could not be synced is not trusted to survive a
power loss: the switch then puts both links back and goes back (as the
resume of the `links` phase does, below); if that cannot be synced
either, it stops with
`result: unresolved` and the journal still in `links`, and the next
command syncs and settles it. No outcome is recorded, and the journal is
never removed, before the link folder is synced.

`--noaicheck PATH` replaces the release's check in both phases, checked
again against the SHA-256 its transaction journaled before each run and
run from a private copy made before the run (in phase post, before the
firewall listing).

Before the switch, in step 1, the release `current` points at (the
fallback) is opened and verified as the switch policy says, and its own
reload and health lists are read. A fallback that is missing or no longer
verifies is not used, and the switch says so (`fallback: none: ...`).

If the reload, the health check or the post-activation check fails, the
journal says `restoring` before anything is put back. First the failed
release's services are stopped, so that nothing only it runs survives
going back. The host stop list runs first, followed by the failed release's
list if it verifies. The manager must report each shipped service inactive
or absent before the fallback can reload. A failure leaves the journal
retryable and decisions inhibited. Then `current` is renamed back to the
fallback, `previous` is put back as it was, both synced, and the
fallback's own `reload.list` and `health.cmd` run (never the failed
release's), then the no-AI check of its phase post (the fallback's own
`bin/ah-noaicheck`, or the journaled `--noaicheck` program, with a new
firewall listing), on the host as it now is. The result is `rolled-back`
with `restored_health: ok` only when all of that succeeded, putting
`previous` back included. Otherwise (or with no
fallback: the very first switch, or one that cannot be used, when
`current` stays at the new release) the decision services are stopped
(the static status page stays): first the host's own
`/etc/authority-host/stop.list`, which runs before the journal is saved
as `stopping`, so that a journal that cannot be written does not keep the
services running (the command then prints `result: unresolved`, and the
next command runs the stops again); then, once the journal says
`stopping`, the stop list of the new release and of the fallback, each
one that verifies (a release that does not verify runs no code; the
host's list does not depend on any release).
The result is `failed` on a first switch and `failed-recovery` otherwise,
with `restored_health: failed` when going back was tried, and
`services_stopped: true`; the console is needed, and decisions stay
inhibited. A stop command that fails
does not stop the others, but the switch then never says the services are
stopped: the journal stays in `stopping` with the commands that failed,
the command prints `result: unresolved` and exits 1, and every later
command runs the stops again first (see below).

The host's stop list is the owner's, never part of a release: one command
per line, in the format of the release lists, at least one command, and
owned and checked like the switch policy. Include every service shipped by
releases on this host (for example `systemctl stop ataniq-seat.service`).
A switch or rollback is refused while it is missing, empty, not
trusted or refused (see below), and `status` says so.

The programs of the host's list are checked as those of the release lists
are, except that a file of a release is not possible there: a bare name
(the fixed search path) or an absolute path of a protected host program
(root-owned, not writable by group or others, one link, an execute bit,
in folders the switch trusts), which then runs as that path below the root.
Any other absolute path (a deployment workspace, a home folder, `/tmp`,
a link) is refused when the list is loaded, with the code
`stop-list-refused` and a fixed reason, and the whole list is refused: the
list runs as root whenever the decision services must be stopped, so
whoever can write a helper it names would choose what runs. An older list
that names such a helper must be changed to name a protected program.

A refused list would otherwise block the recovery it exists for, so it is
reported loudly and does not stop the rest: the command prints
`reconcile: FAILED: the host's stop list cannot be used`, a journal in any
phase (not only `stopping`) is resumed, and the steps that need the host's
list (departure or the stopping phase) remain retryable with decisions
inhibited while the stop lists of the releases that verify run. Only new work is refused,
with exit 1, once that resume has run.

While a journal says `stopping`, every switch, rollback and `recover`
(but `recover --services-stopped`, which runs nothing) runs the host's
stop list first, under the lock, right after taking it and before
anything that could fail on the way to the resume: `releases/` missing or
not trusted, `highest-counter`, `counters.log` or `deploy.json` that
cannot be read, a journal that cannot be checked against the host, a
switch policy that cannot be used. The command then goes on as it would
(the resume runs the release lists that verify, and records the outcome
when every stop passed), or stops where it fails, with the journal still
in `stopping`; one command never runs the host's list twice.

### The decision inhibit

`/var/lib/authority-host/decisions.inhibit` is the switch's own file
(root-owned, written whole and synced with its folder): while it is
there, every decision-capable service refuses every decision. It is the
one file the services look at: the journal `txn.json` is never there
without it. The contract for those services is:

- A decision-capable service **may start** while the file is there: its
  unit carries no start condition on it. It must, since the switch's
  health check probes its readiness while decisions are still inhibited.
  An earlier version of this guide told the release builder to add
  `ConditionPathExists=!/var/lib/authority-host/decisions.inhibit` to every
  such unit; that condition kept the service from starting, so its
  readiness probe could never pass. Do not add it, and remove it where it
  was added.
- The application **must refuse every decision unless the file does not
  exist**: one check before each decision (not once at start). The
  package `internal/authorityhost/decisionguard` is that check as code
  (`Check("/var/lib/authority-host")`); a service in Go calls it, and one
  in another language does what it does. It refuses when it finds the
  file in any form and when it gets any answer other than "no such file"
  (only existence is checked, so the file's mode and content do not
  matter), and also while `/var/lib/authority-host` itself is missing, is
  not a real folder (a link, a file) or cannot be looked up: a bare
  `lstat` of the file answers "no such file" there too, and would allow.
  The folder is pinned first: opened (it must be readable by the service,
  as the bootstrap's mode 0755 makes it; one it may not open refuses), and
  checked to be the real folder its path names. The file is then looked
  up relative to that open folder, never by the path again, so the answer
  comes from the folder found, even when it is moved away and put back
  meanwhile. "No such file" allows only when the folder at the path,
  looked up again after the file, is still the pinned folder (same device
  and inode), so that a folder removed or replaced between the lookups
  refuses. In another language: open the folder with `O_DIRECTORY` and
  `O_NOFOLLOW`, `fstat` it, look the file up with `fstatat` (not
  following a link) relative to that descriptor, then `lstat` the folder
  path and compare. There is no second file and no order of files to get
  wrong. Readiness and the
  static status page do not depend on it.

The release builder makes every decision-capable service follow this
contract (the switch does not check the services for it). The file holds
the id of the transaction that set it and why (`txn`, `reason`, `time`,
mode 0644), or, for the moment between the two steps of a healthy end
(below), the journal of that transaction (mode 0600); only its existence
matters to the services.

- The switch writes it at the start of every transaction: before the
  package step, or, without one, before the journal says `links`. Every
  switch, rollback, `recover`, `boot`, `ack` and `inhibit-clear` that
  finds a journal whose file is gone (removed by hand) writes it again
  first, under the lock, before anything else: before the host's stop
  list a journal in its stopping phase owes, before the journal is
  checked against the host or anything of it runs, and before the
  command refuses anything, whether the journal is then resumed, found
  stale, refused for a discard or left open (`--dry` writes nothing).
  Beside a journal it can read, it writes that transaction's record.
  Beside a `txn.json` it cannot read (one that does not parse or is not
  trusted) it writes a plain record (`reason`: `a transaction journal is
  open and cannot be read; ...`, with a run id of its own in `txn`). No
  boot takes that record over, so decisions stay inhibited after the
  journal is set aside or removed by hand, until a transaction ends
  healthy or `inhibit-clear` removes it. The file is written only when it
  is not there. One that is there stays as found, whatever it holds,
  including one that cannot be read (a note that does not parse, a record
  that is not trusted, a folder): it is evidence, and every command that
  refuses keeps it. It is rewritten only by the rules of the commands
  that own it: `recover --discard-journal` writes its own record whatever
  was there, a resumed transaction rewrites or removes it at its end, and
  `boot` follows its own rules (below). One record is rewritten by every
  command: `boot`'s own record found beside a `txn.json` that cannot be
  read becomes that plain record, its run id kept, since a later boot
  would otherwise take it over and lift it once the journal is set aside.
- It is removed only when the transaction ends healthy: a switch or
  rollback whose release passed its health check and its post-activation
  no-AI check (`ok`), or a going back whose release passed its reload, its
  health check and its no-AI check of phase post (`rolled-back` with
  `restored_health: ok`). That end has two steps: the journal is renamed
  over the inhibit (one atomic step: the journal is gone and the inhibit,
  now holding it, is there) and the folder synced, then the inhibit is
  removed and the folder synced. That removal is the one step of a switch
  that lets decisions through. A crash (a power loss) between the two
  leaves the inhibit holding a journal in phase `done`: decisions are
  still refused, `status` says so (`decisions: inhibited
  (decisions.inhibit) by transaction ..., which holds its journal`), and
  the next switch, rollback or `recover` writes `txn.json` back from it,
  the inhibit staying, and qualifies `current` again (below) before it
  settles. `inhibit-clear` and `ack` refuse such an inhibit: it is a
  transaction still to settle, not an outcome, and the host must be
  qualified again first.
- A healthy transaction found in phase `done` by a later command (a
  reboot, or a crash, came between its health check and its settling)
  is not taken as healthy on its word: the release `current` points at,
  verified again, runs its `reload.list`, its `health.cmd` and its
  post-activation no-AI check (`--phase post`, with a new firewall listing,
  so the firewall and listeners as they are now) again, decisions still
  inhibited, before the inhibit is removed. The verdict of the no-AI check
  before the interruption is not reused. When any of it fails, the outcome
  is recorded as it was decided (a failed no-AI check also as the record's
  check verdict), with `after an interruption in phase done, ... did not
  pass its reload, health check and no-AI check again` in `detail`,
  decisions stay inhibited, and the command exits 1 whatever it was asked:
  it never reports the decided `ok`. Whatever failed, the release not
  verifying again included, a service may be running (from the activation
  before the interruption, from the boot or from the reload), so the
  host's stop list runs (a failing stop command is added to `detail`).
  The failure is journaled (`requalify_failed` in `txn.json`) before the
  outcome is recorded: a settling interrupted after that records the
  failure again, without qualifying `current` a second time, so a later
  check that passes never turns it into a success.
  The failure is kept apart from the decided outcome: the outcome in
  `owed.json` carries `requalify_failed: true`, and while it is owed the
  same request run again fails again (exit 1, `decisions stay inhibited`)
  and leaves it owed, instead of reporting the old `ok`; `ah-switch ack
  --txn ID --asked WORDS` takes it back, and the inhibit stays
  until a healthy switch or `inhibit-clear`. `status` says so while the
  journal is there (`requalify: ...`) and afterwards on the owed outcome.
- Any other end keeps it, with the outcome as its reason: a failure after
  the package step changed the host, a failed recovery, a first switch
  that failed (with its release still `current`), an interrupted package
  step. It survives a reboot (it is a file), so a failed release's
  decision services refuse decisions after a reboot too. `recover
  --services-stopped` keeps it too: that the services are stopped is not
  that the host is qualified.
- Besides a later transaction that ends healthy, only the owner removes
  it: `ah-switch inhibit-clear --asked WORDS`, after looking at the host,
  with in `WORDS` what was asked or seen (1 to 512 bytes). The time and
  the words are recorded in `deploy.json` (`inhibit_cleared_at`,
  `inhibit_cleared_asked`) and kept by later records. It runs no program,
  is refused while a transaction is open (run any command to settle it
  first), the journal held by the inhibit after an interrupted healthy end
  included, or when there is nothing to clear, and with `--dry` changes
  nothing. Removing the file does not start anything: the services take
  decisions again only where they run; start them by hand, or switch.
- A failure before any transaction begins (verify, counter, the no-AI
  check before the package step, or any step when there is no package
  step) changes nothing on the host, and neither sets nor removes it.
- `status` says `decisions: inhibited (...)` with the transaction and the
  reason (or that it holds the journal of a transaction still to settle),
  or `decisions: not inhibited`; with `txn.json` there and the file
  removed by hand, `decisions: not inhibited, although txn.json is there`,
  since a service following the contract then takes decisions: the next
  switch, rollback or `recover` writes it back first.

Why a service following the contract never takes a decision while the
host is not qualified: its lookup sees the state folder at one instant,
and these are every change of the file (each under the switch's lock,
each write an atomic rename, synced):

| Who | What it does to the file |
| --- | --- |
| A transaction's start | Writes it, before the journal is first written |
| Any command but `status` that finds a journal | Writes it back when it was removed by hand, before anything else: the transaction's record, or a plain record that no boot takes over when `txn.json` cannot be read. One that is there stays as found, also when it cannot be read, except `boot`'s own record beside a `txn.json` that cannot be read, which becomes that plain record (a switch, rollback or `recover` also writes the journal back from it when it holds one, keeping it) |
| An end that is not healthy | Rewrites it with the outcome, then removes the journal |
| A healthy end | Renames the journal over it, then removes it |
| `recover --discard-journal` | Rewrites it as a plain record of the discard, whatever was there, then sets the journal aside |
| `inhibit-clear` | Removes it on the owner's word; refused while a journal is there or it holds one |
| `boot` | With no journal pending, writes its own record when it is not there (or is the record of a boot that did not finish), then removes that record once `current` qualified again; leaves any other as found. With a journal pending, never writes its own record: the transaction's is written back first, or the plain record beside a journal that cannot be read, as in any command |
| A failed `boot` | Rewrites its own record with the failure, then runs the host's stop list and owes the failure |

Only the second step of a healthy end, `boot`'s removal of its own
record and `inhibit-clear` make it absent: the first after the release
passed its checks (again, when it was found in phase `done`) with no
journal left, the second after `current` passed its reload, health check
and no-AI check since the boot with no journal open, the third on the
owner's word. Nothing makes it absent while a journal is there, and
every transaction writes it before anything else, so a lookup that finds
no file sees a host that ended healthy or was qualified again since its
boot, or that the owner cleared, with no transaction open.

#### Boot requalification

After a reboot decisions stay refused until the host has been qualified
since that boot: `ah-switch boot` does that, run as root at every boot.
Before it, a requalification ran only while a journal was open.

- Under the switch's lock, before it runs anything, it writes
  `decisions.inhibit` with its own record (`txn`: the id of this run,
  `reason`: starting `boot:`, `time`) when the file is not there and no
  journal is pending. While a journal is pending (`txn.json`, or one the
  inhibit holds) it never writes its own record: a journal whose inhibit
  was removed by hand gets the transaction's back first, as in every
  command, and one that cannot be read gets the plain record of every
  command (`reason`: `a transaction journal is open and cannot be
  read; ...`), which no boot takes over, so that after the journal is
  settled, set aside or removed decisions stay inhibited until a
  transaction ends healthy or `inhibit-clear`. Then it
  qualifies the release `current` points at as a settling transaction
  does: verified again with the switch policy's trust (its sums, its
  signature in signed mode, the record of its import), then its
  `reload.list`, its `health.cmd` and its post-activation no-AI check
  (`--phase post`, with a new firewall listing; the release's own
  `bin/ah-noaicheck`, never a `--noaicheck` program an earlier switch was
  given). Only when all of it passed does it remove the inhibit, and only
  its own record, which it reads back first: `result: ok; current -> ID,
  qualified since the boot`, exit 0. Every boot does all of it again; a
  qualification is never carried over from an earlier boot.
- Any finding stops decisions at boot. The no-AI check is the last step of
  the qualification, and it must exit 0 (see "The classification" under "The
  no-AI check"). A finding is what the check found (an agent binary,
  installer or runtime, credential path, provider-key variable in a profile,
  a unit or an environment file, running agent process, forbidden package,
  or an enabled unit, listening port, firewall difference or outbound proxy
  target that the release's lists do not allow) and **every incomplete
  result**: a check that did not finish or could not see a place (the budget
  of entries, bytes, time, memory or nesting spent, a walk stopped by its
  depth, an input that is not a regular file, a process list it cannot use,
  a file or folder it could not read, parse or resolve, a profile that
  sources a file by a path it cannot resolve, in a function body too, a
  policy of the release left unset, a pinned digest without a listing),
  wherever the place lies. A hit of a kind or name the check does not know
  is a finding too. **There are no waivers**: the owner fixes the cause of a
  finding, and the check is a tripwire (see "The classification"). The one
  thing that is no finding is an installed package that is not in a filled
  `packages.allow` (a note; the list is empty by rule, so this only arises
  when it is filled all the same): the check exits 0 and boot qualifies
  `current` as it does for a clean host. A forward switch, a rollback and a
  settling fail on a finding exactly as boot does, and pass a note.
- When any of it fails (a release that no longer verifies and a switch
  policy that cannot be used included, and a no-AI check that exits with a
  finding or with any status but 0), the inhibit is first rewritten
  with the failure (`reason` starting `boot: after the boot,`), before
  anything else of it is done; then the host's stop list runs, since the
  reload may have started a service; then the failure is added to
  `owed.json` as an outcome of its own (`direction: boot`,
  `requested: boot`, `result: failed`, `requalify_failed: true`, the
  release in `id` and `current_id`, the words in `detail`, starting `after
  the boot`), and `boot` exits 1 with `result: decisions stay inhibited`.
  When the inhibit cannot be rewritten, `boot`'s own record stays and
  the failure is still owed under its run, which keeps a later boot from
  taking that record over; the `ack` of that outcome first rewrites the
  record with the failure, and refuses, the outcome still owed, when it
  cannot (see "The journal and recover"). `status` shows `outcome
  owed (boot requalification of ID, transaction RUN)` with the `ack` that
  takes it back. Every switch and rollback is refused while it is owed,
  and the inhibit stays after the `ack` until a switch ends healthy or the
  owner runs `inhibit-clear`. `boot`'s own qualification writes nothing
  to `deploy.json`; only when it settles a transaction left open (below)
  does that settlement record the transaction's outcome there, as it does
  in any command.
- An inhibit that is there when `boot` starts stays exactly as found,
  whoever wrote it: a transaction (its outcome, a failed requalification,
  a journal it holds), an earlier failed `boot`, one left for the owner's
  `inhibit-clear`, and one `boot` cannot read strictly (a file that does
  not parse or is not trusted, a folder). `boot` then runs nothing of its
  own and removes nothing: it settles a journal still open as every
  command does (the transaction is resumed, and removes the inhibit only
  by its own rules, which qualify its release in that command), prints
  every outcome owed, and exits 1 unless decisions are no longer
  inhibited at the end. While a transaction may still be open (its
  journal in `txn.json`, held by the inhibit, or one that cannot be read,
  and a `decisions.inhibit` it cannot read, which may hold a journal) it
  prints an outcome owed as `status` does then, `outcome owed, not
  final`, without the `ack` command: settling the transaction may still
  change that outcome. It never acknowledges an outcome.
- The one inhibit `boot` takes over is the record of a `boot` that did
  not finish: exactly the record `boot` writes (its `reason`, a run id in
  `txn` and a `time` in UTC to the second, each as `boot` writes it; a
  record lacking any of them stays as found), with no journal open and no
  outcome owed under its run. Beside a `txn.json` that cannot be read such
  a record is not kept: every command rewrites it as the plain record of
  that journal first (above), so a boot after the journal was set aside by
  hand does not lift it. That boot died (a power loss, a time limit)
  after it inhibited decisions and before it recorded a failure or removed
  its record; nothing else changed since it found no inhibit, so this boot
  writes the record again as its own and qualifies `current` from the
  start. A failure is written into the record before the stop list runs
  and before it is owed, so a boot that died after that leaves a failure
  record, which no later boot takes over, also once its outcome is
  acknowledged; a crash or a kill at the unit's time limit after that
  never loses the inhibit, but it loses more than the outcome owed
  (which `status` then only shows in the inhibit). When it comes before
  or during the host's stop list (a `systemctl stop` that hangs until the
  time limit, for example), that stop list did not run to its end, and
  no later command runs it again: the stop list is not resumed. The
  services the reload started are units of their own and outlive the boot
  unit, so they may still be running; while the inhibit is there they
  refuse every decision. Look at them by hand from the root session:
  `ah-switch status` shows the failure record, `systemctl status UNIT`
  (or `systemctl list-units`) shows each decision service the stop
  commands of `/etc/authority-host/stop.list` name, and running those
  stop commands by hand (`systemctl stop UNIT`) stops them. A later
  switch that ends healthy lifts the inhibit, as does `inhibit-clear`
  after you looked at the host.
- A host where nothing was ever deployed is refused with exit 4: no
  `current`, no `deploy.json`, no journal (open in `txn.json` or held by
  the inhibit) and nothing in `/opt/authority-host/releases` (a release
  imported and never switched to, or the folder of an import, counts as
  deployed). A `decisions.inhibit` that cannot be read (one that does not
  parse or is not trusted) may hold a journal, so it is never taken for a
  host where nothing was deployed: `boot` leaves it as found and exits 1. Nothing is run, created or changed there,
  `decisions.inhibit` and the lock file included. The decision guard
  answers there by the state folder alone: it refuses while
  `/var/lib/authority-host` is missing (before the bootstrap) or holds
  `decisions.inhibit`, and allows on the empty folder the bootstrap makes.
  No decision is taken there all the same: every decision-capable service
  comes with a release, which brings its unit and the reload list that
  starts it, and none was ever switched to. The first switch writes the
  inhibit before anything else, as every transaction does.
- A host that shows a deployment but whose `current` is missing is not
  refused with exit 4: `boot` writes its record and fails as a failed
  qualification does (`current is missing although ...`: the inhibit
  holds the failure, the host's stop list runs, the failure is owed),
  exit 1, with `result: decisions stay inhibited: current is missing or
  cannot be read, so nothing was qualified after the boot; ...` (`status`
  says the same of the outcome owed), and the owner acknowledges the
  failure before the next switch.
  A journal there is settled as every command settles it, and a missing
  lock file is made first. The same holds, in a state folder that is
  there and trusted, when `current` or what would show a deployment
  cannot be read (a `current` that is a file, not a link, for example):
  what cannot be read proves nothing, so `boot` makes a missing lock
  file, writes its record and fails with the error, exit 1, the failure
  owed; it never stops before the inhibit is written.
- A crash anywhere in `boot` leaves decisions refused: the inhibit is
  there from before the first command it runs to its removal, which is
  its last step. The next `boot` takes its record over (above) unless it
  holds a failure, and a switch that ends healthy removes it as it
  removes any.

The unit that runs it at every boot is shipped as
`deploy/authority-host/share/ah-switch-boot.service`, so every release
carries it as `share/ah-switch-boot.service`, listed in its `SHA256SUMS`
and covered by the owner's signature: a oneshot that
stays active (`RemainAfterExit=yes`) and runs
`/usr/local/sbin/ah-switch boot` as root, ordered after
`local-fs.target`, `network.target`, `nftables.service` and
`caddy.service` (what the health check and the no-AI check need), with a
time limit of 15 minutes. It fails closed: no condition skips it, no exit
status but 0 counts as success, nothing restarts it, and a failure (exit
1, or killed at its time limit) after `boot` wrote the inhibit leaves it.
Not every exit other than 0 leaves an inhibit: exit 4, on a host where
nothing was ever deployed, writes nothing (the guard then answers by the
state folder alone, above); exit 3, the lock held by another command (a
switch, whose transaction writes its own inhibit, or `status`), exit 2,
and exit 1 with the state folder missing (`nothing is run or changed`)
write nothing; and a kill or a crash before `boot`'s first write (while
it reads the policy or takes the lock) leaves none it wrote. In each of
those cases `boot` ran nothing, so it started no decision-capable
service: those start only through the release's reload list, which `boot`
runs after the inhibit is written (below); whatever inhibit was there
before stays. No
script installs or enables it (`host-bootstrap.sh` and `ah-fetch` do
not touch it), and it changes nothing on a host until the owner does,
after a first switch ended healthy (on a host where nothing was ever
deployed it fails with exit 4; enabled after an import and before the
first switch, it fails with exit 1 and owes a failure, `current is
missing`, which the owner acknowledges before that switch):

1. Install it from the verified live release, never from the AI host: no
   step fetches the unit by hand. In your root session, verify the
   signature of `current`, check the unit's line in its `SHA256SUMS`, read
   the unit through `cat -v` (so that no raw byte of it reaches your root
   terminal) and install that copy:

   ```
   ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s /opt/authority-host/current/SHA256SUMS.sig < /opt/authority-host/current/SHA256SUMS
   cd /opt/authority-host/current
   grep -F '  share/ah-switch-boot.service' SHA256SUMS
   sha256sum share/ah-switch-boot.service
   cat -v share/ah-switch-boot.service | less
   install -o root -g root -m 0644 share/ah-switch-boot.service /etc/systemd/system/ah-switch-boot.service
   ```

   The verify must say `Good "authority-host-release" signature for
   release-signer`, and the hash must equal its line: then the unit is the
   file you signed for. A live release with no such line was built before
   the unit was shipped in `share/`: pull a newer release first. A later
   release that changes the unit shows the change in its stage's comparison
   before you sign it; install the new copy the same way, then `systemctl
   daemon-reload`.

2. Before enabling it, add the line `ah-switch-boot.service` to
   `units.allow` in the release source and switch to a release built with
   it: the no-AI check finds every enabled unit its list does not name.
3. `systemctl daemon-reload`, then `systemctl enable
   ah-switch-boot.service`. It runs at the next boot; `systemctl start
   ah-switch-boot.service` runs it now, as a boot would, but only when it
   has not run in this boot yet: the unit stays active after it ran
   (`RemainAfterExit=yes`), and `start` then does nothing. A later manual
   rerun is `systemctl restart ah-switch-boot.service`, or `ah-switch
   boot` from the root session.
4. After a reboot, `systemctl status ah-switch-boot.service` and
   `ah-switch status` say how it ended; a failed unit leaves decisions
   refused, with the failure owed or the inhibit it found named.

The decision-capable services of a release follow two rules for it:
nothing starts a decision-capable service but the release's reload list,
so no decision-capable service is enabled to start on its own (no link
in a `.wants` or `.requires` folder, no socket, timer, path or bus
activation, and no dependency from another enabled unit, caddy for
example, that pulls it in), and none is ordered against
`ah-switch-boot.service` (`After=`, `Before=`, `Requires=` and the like,
on either side). `ah-switch boot` starts them through the release's
reload list once the inhibit is written, as a switch does. One started
by any other path could start and take a decision before the inhibit is
written; an ordering would deadlock the reload, whose `systemctl
restart` waits for a start job that waits for the boot unit to finish.
The static release runs no decision service.

### The journal and recover

Everything a switch or rollback changes on the host is one transaction,
journaled in `txn.json`: written whole and synced with its folder before
every change of its phase. It holds the transaction's id, its direction
(`forward` or `rollback`), what was asked (`previous` or an id), the
release, its counter, the old targets of `current` and `previous`, the
trust the transaction began with (the mode and, when signed, the signers
file and principal: the stricter of the policy and `--mode`), the package
step's snapshots and progress, and once known the outcome. Its phases, in
order:

| Phase | What it means | How the next command resumes it |
| --- | --- | --- |
| `packages` | The package step runs or ran; no link was touched | Makes sure the step has ended, then stops the decision services (the host changed, and nothing checked it) and records the switch as `failed`: `interrupted` when the step was done, or `package-step-interrupted` with the package state unknown when it was not |
| `links` | The counter is used and the links are being moved; nothing was reloaded | Puts `current` and `previous` back exactly as they were, then goes back as a failed health check does (restoring), so that the old release is qualified again: `rolled-back` with the code `interrupted`; on a first switch the decision services are stopped and it records `failed` |
| `activating` | The links point at the new release; its reload, health and post-activation check run | Verifies the release again, makes and syncs both links again, runs its reload list, health check and post-activation check again: `ok` (`completed after an interruption`), or goes back as a failed health check does |
| `restoring` | Going back to the old release | Does all of going back again, from stopping the failed release's services |
| `stopping` | The decision services are being stopped | Runs every stop list again |
| `done` | The outcome is decided | Syncs the link folder, appends to `counters.log` (when it lacks the counter) and writes `highest-counter` when the counter was used; when the transaction ended healthy, runs the reload list, health check and post-activation no-AI check of the release `current` points at again (a reboot may have come; see "The decision inhibit"); records the outcome; then, only when that passed, renames the journal over the inhibit and removes it, and otherwise rewrites the inhibit with the outcome and removes the journal. A journal held by the inhibit (a crash between those two steps) is written back to `txn.json` first and resumed in this phase |

A transaction that dies (a crash, a power loss, a kill) leaves `txn.json`.
Every switch, rollback and `recover` takes the lock and resumes it from its
phase before anything else: each phase is redone from its start, which is
safe to do twice, and where the links point never decides what happens.
`status` shows it (`interrupted: ... in phase ... (transaction TXN)`) and
changes nothing, and `--dry` refuses to go on while it is there. A resume
verifies releases with the trust the transaction began with as well as the
policy of the time, so a signed transaction is never finished, or gone
back from, as a manual one. A journal that does not parse, names an
unknown phase or is not trusted is never guessed at: the command fails and
names it.

Before anything of a journal is resumed, it must match the host: in its
`packages` phase `current` and `previous` must be the journal's old
targets, in any later phase each must be its old target or its new one,
and a forward journal's counter must not be below the counters the host
attempted (`highest-counter`, `counters.log`, the last forward switch of
`deploy.json`, the releases the links name). A journal that does not
match (one restored from a backup, or written by hand) is stale: resuming
it would move the links to its releases. It stays unresolved: the command
prints `reconcile: unresolved: ...`, runs and moves nothing, and exits 1,
and so does every later command until the owner, having looked at the
host, runs `ah-switch recover --discard-journal TXN` with the id `status`
shows. That renames the journal to `txn-TXN.discarded` in the state
folder (kept as evidence), resumes nothing of it and prints the time; it
refuses a journal that matches the host (any command resumes that) or
another id. Setting a journal aside qualifies nothing, so decisions stay
inhibited: it writes `decisions.inhibit` first when it is not there, and
only a transaction that ends healthy or `inhibit-clear` removes it.

Only a journal proven stale is discarded: one whose links or counter the
host's evidence contradicts. When that evidence cannot be read (a link,
`highest-counter`, `counters.log`, `deploy.json` or `releases/` that
cannot be read), nothing is proven: the journal is unresolved, neither
resumed (`reconcile: unresolved: ...; the journal cannot be checked
against the host`) nor discarded (`recover --discard-journal` refuses
it), until the evidence is readable again.

When the resume ends with the decision services stopped, the command that
resumed it does nothing else: a new switch never starts on its own after a
failed recovery. Run it again once the host is looked at.

Every settled transaction owes its outcome to whoever asked for it, and
that outcome is kept in its own file, `/var/lib/authority-host/owed.json`
(written whole and synced, mode 0644, read with the checks of the other
state files), never in `deploy.json`: a later record, a refusal's
included, cannot lose it. Each outcome there holds the transaction's id
(`txn`), its request id (`request_id`: its direction and the release it
went to, `forward:ID` or `rollback:ID`), its `direction`, what was asked
(`requested`), the releases (`id`, `from_id`, `current_id`), its `result`,
`failed_step`, `restored_health`, `services_stopped`, `detail` and
`time`. It is written before the journal is removed, by whichever command
settles the transaction, and it stays owed after the switch printed its
result line: a line written to the switch's output is no proof that it
reached the one who asked (a remote session can drop it). Two things
concern it, and only the second takes it back:

- **The same request, run again**, reports the outcome and does nothing
  else (`settled: this ... has been settled already; it is not done
  again`), and the outcome stays owed: any caller allowed the switch form
  can send the request again, so a retry is a report and never an
  acknowledgement. A rollback is bound to its request id: retried as `--rollback-to previous` (or by the id it went
  to), it reports the rollback whose outcome is owed and never resolves
  `previous` anew, which would go back to the release the first rollback
  left. A forward switch is retried by the same id. To do it again, the
  owner first takes the owed outcome back with `ack` (below); a request
  made after that is new work, and until then a retry only reports. When the report cannot be written or flushed (a
  full filesystem, a dropped session) the outcome has not been delivered:
  it stays owed, the command exits 1 and says so on its error output, and
  the next retry reports it. An outcome whose requalification failed (see
  "The decision inhibit") is reported with exit 1, as before.
- **`ah-switch ack --txn ID[,ID...] --asked WORDS`**, the owner's
  acknowledgement that the outcomes were seen, with in `WORDS` what was
  asked or seen (1 to 512 bytes), and in `--txn` the transactions of every
  outcome owed, comma-separated, in any order: `status`, the switch's own
  result, a retry and a refused request print the whole command with them
  filled in (`ah-switch ack --txn ... --asked WORDS`), to be copied
  (`status` only once no transaction is still to resume: until it is
  settled, the outcome owed is not final). The
  transactions bind the words to the outcomes seen: an `ack` whose `--txn`
  is not exactly the transactions owed now is refused (`ack: refused`,
  exit 1) and records and removes nothing, so an `ack` whose answer was
  lost and that is repeated after another outcome became owed never
  acknowledges that newer outcome with words given before it was seen.
  An `ack` of the transactions `deploy.json` already records as
  acknowledged keeps that receipt (its first words and time), exits 0 and
  leaves any outcome owed since as it is, saying so with the command that
  acknowledges it. It prints every outcome owed, records the time, the words and
  the transactions in `deploy.json` (`outcome_acked_at`,
  `outcome_acked_asked`, `outcome_acked_txn`, kept by later records), and
  removes `owed.json`. It runs no program, is refused while a transaction
  is open (run any command to settle it first), a journal held by the
  decision inhibit included, or when nothing is owed,
  and with `--dry` changes nothing. As with a retry, an outcome that
  cannot be written or flushed has not been seen: when printing the
  outcomes fails, `ack` records nothing, keeps `owed.json`, says so on its
  error output and exits 1, and the same `ack` run again shows and
  acknowledges them. An `ack` killed after it recorded the receipt and
  before it removed `owed.json` leaves both files: the next `ack` finds the
  recorded transactions to be exactly those owed, so it only finishes
  removing `owed.json` and says so, and keeps the owner's first words and
  time in `deploy.json` (the `WORDS` of the retry are not recorded).
  Before it records or removes anything, an `ack` (that finishing one
  included) looks at the decision inhibit: when it is still the own record
  of a `boot` whose failure is owed under its run (that `boot` could not
  rewrite it with the failure), the record is rewritten with that failure
  first (`reason` starting `boot: after the boot,`), as `boot` would have
  written it, so that no later boot takes it over. When that write fails
  it says so, acknowledges nothing, keeps `owed.json` and exits 1.

After every switch or rollback, then, the owner's `ack` is needed before
the next different switch or rollback: a retry of the request does not
free it.

Any other switch or rollback while an outcome is owed (another release,
or one that is not there) first reports the outcomes owed (`owed: the ...
ended ...`), leaves them owed and is refused, exit 1, with nothing
recorded or run. A dry run only shows the outcome (see `--dry`);
`recover`, `status` and `inhibit-clear` are not refused, and
`recover --package-state` keeps it owed. An `owed.json` that does not
parse, is not trusted or does not describe a transaction refuses every
switch, rollback and `ack` (`state: FAILED`): it is never taken as
nothing owed.

`ah-switch recover --counter N` writes `highest-counter` as `N` when it is
missing, does not hold a number, or holds less than the counters the host
shows (see step 2). The switch never guesses it: on a host with a
`current` link a missing counter could let an old release be replayed.
`N` must be at least every counter the host shows, the release folders
included; take it from the newest release ever deployed. It refuses to
overwrite a counter that is at least all of that.

`ah-switch recover --package-state SNAPSHOT` settles an unknown package
state: `SNAPSHOT` must be one of the two ends of the step that did not
finish, the one the host is at. It is recorded as the host's snapshot with
the time in `package_stated_at`, and switches go on from there.

`ah-switch recover --services-stopped` settles a transaction that stays in
`stopping` because a stop command keeps failing: it is the owner's
statement that the decision services are stopped (by hand, or the failing
command was not needed). It runs nothing, and records that statement with
the time in `detail`, with `services_stopped: true`. Use it only once every
decision service is really stopped. It leaves the decision inhibit (see
"The decision inhibit"); `inhibit-clear` removes that.

When a departure is waiting for a missing inventory, the same owner command
checks the original tree against its hashes and import record and writes
the service names into the open journal. The import record binds the file
paths, contents and inodes. If that tree cannot be verified, recovery
fails with the inhibit held. After recording the names, repeat the switch
or rollback. It must observe the recorded services inactive or absent
before reloading the target.

### deploy.json

`deploy.json` (mode 0644) holds `id` (the release asked for), `previous_id`
(what `current` pointed at before), `current_id` (what it points at after),
`counter`, `mode` (how the release was verified), `trust` (the policy's
minimum, `manual` without a policy), `rollback`, `time` (UTC), `result`
(`ok`, `failed`, `rolled-back` or `failed-recovery`), `check` (the no-AI
check: `passed`, `failed` or `not run`), `failed_step` (`import`,
`verify`, `counter`, `packages`, `noaicheck`, `validate`, `switch`,
`reload`, `health`, `postcheck`, `record` or `interrupted`; empty when ok),
`error`, `detail`, `package_snapshot` (the snapshot the host's packages are
known to be at), `package_state` (`unknown` after a package step that did
not finish, with `package_from` and `package_to`; empty when known),
`package_stated_at` (when the owner last stated it), `counter_used` (a
forward switch that got as far as using its counter: evidence of that
counter for step 2), `restored_health` (`ok`, `failed` or empty),
`services_stopped` (the decision services were stopped), and `txn`,
`requested` and `request_id` (the transaction this record ends, what was
asked, and its direction and release as `forward:ID` or `rollback:ID`;
whether its outcome is still owed is in `owed.json`, not here),
`inhibit_cleared_at` and `inhibit_cleared_asked` (when the owner last
removed the decision inhibit by hand, and the words given), and
`outcome_acked_at`, `outcome_acked_asked` and `outcome_acked_txn` (when
the owner last acknowledged the outcomes owed, the words given and the
transactions). An earlier `deploy.json` with `pending_report` still
parses; the key is no longer written or used. A dry run writes nothing.

`error` is a stable failure code, such as `release-exists`, `bad-entry`,
`file-changed`, `too-many-entries`, `time-budget`, `untrusted`,
`sums-mismatch`, `file-not-listed`, `manifest-mismatch`,
`signature-missing`, `signature-bad`, `list-missing`, `counter-not-above`,
`counter-missing`, `counter-invalid`, `package-step-missing`,
`package-step-failed`, `package-step-interrupted`, `package-state-unknown`,
`nft-listing-failed`, `noaicheck-failed`, `validator-failed`, `link-failed`,
`reload-failed`, `health-failed`, `record-failed`, `stop-list-missing`,
`stop-list-refused`, `stop-failed`, `provenance-missing`, `provenance-mismatch`,
`unit-env-missing` or `interrupted`
(the full list is in `internal/authorityhost/switcher/failure.go`). `detail`
adds fixed words and identifiers: a name that holds anything but printable
ASCII, or a space, is quoted with Go's escapes and every identifier is cut
at 160 bytes, so a planted file name cannot forge a line. The diagnostics of
the command line (an unknown flag, a bad value, a path that cannot be
resolved) escape what was typed in the same way. What a program the switch
runs writes (the no-AI check, a validator, a reload or health command) is
never printed or recorded, since a diagnostic can hold a secret: only how it
ended (`exit status N`, killed, time limit) is. Run the program by hand to
see its messages. The text of a broken state file is not repeated either.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Switched and healthy (recorded, journal removed), a dry run whose checks passed, a `stage` that staged, a `netproof` that proved, `status`, `recover`, `inhibit-clear` or `ack` done (or an `ack` of transactions acknowledged already), a retried request whose settled outcome was `ok`, or a `boot` after which decisions are no longer inhibited (`current` qualified since the boot) |
| 1 | Failed; a `stage` that failed records nothing and keeps no copy, a `netproof` that refused proved nothing; outside a dry run the outcome is in `deploy.json`, except when the state folder, the switch policy or the host's stop list is not trusted, or `releases/`, `current` or `previous` cannot be read (`state: FAILED`), which records nothing, or when the result is `unresolved`, which leaves the journal for the next command; a `boot` after which decisions stay inhibited (its qualification failed and is owed, it found an inhibit it did not write, or the transaction it settled did not end healthy) |
| 2 | Bad arguments (a `--counter-jump` that names another counter, a `stage` with an option it does not take, a `netproof` not run as root or with `--root` included), `--mode` weaker than the switch policy, or a root other than `/` without `--allow-exec`; nothing was done |
| 3 | Another switch holds the lock, or `status` holds it while a switch is asked for (`flock`, not waited for), or a package step that outlived its switch holds it (said as `surviving helper pid N`); nothing was done |
| 4 | `boot` found nothing ever deployed (no current release, no release folder, no `deploy.json`, no journal open or held, and no `decisions.inhibit` it cannot read, which may hold one); nothing was run, created or changed, `decisions.inhibit` left as found. A deployed host whose `current` is missing exits 1 |

### Failure cases

| Case | What happens |
| --- | --- |
| Incoming folder holds a link, special or hard-linked file, or `releases/ID` exists | Refused at import (`release-exists` for the second: an earlier `--from` of that id was imported and stopped later, and the import is kept); nothing is left in `releases/`, and the release that is there is untouched, but the record of the last switch now shows this refusal (an outcome still owed is reported instead, as for any retry). Switch to it without `--from` when the earlier attempt was refused before its counter was used, or build a new release with a higher counter |
| Incoming folder swapped for a FIFO, a link or another folder while the switch opens it | Refused at import (`release-not-folder`, `file-changed`) at once; nothing waits, nothing is created, the lock is released |
| Incoming folder is, contains or lies beneath `releases/` or anything in it | Refused at import (`incoming-overlaps`) before anything is created or removed; the incoming folder stays as it is |
| A staging folder an earlier import left in `releases/` | Left as it is and named by every `--from`; remove it by hand |
| Wrong sum, file missing or not listed, path escape, link in the release, release folder a link | Refused at verify; `current` unchanged; an import's copy is removed |
| A list's program is an absolute path outside the release that is not a protected host program, or `{release}/PATH` that is not an executable file of the release | Refused at verify (`list-invalid`); nothing runs |
| A release folder or file writable by group or others, set-id, or not root's | Refused at verify |
| A release folder without the record of its import, or not the tree its import made | Refused at verify (`provenance-missing`, `provenance-mismatch`); as the old release, it is no fallback |
| Signature missing or bad in signed mode, on a switch or a rollback | Refused at verify |
| Switch policy or signers file not root's, writable by others, missing, or not parsing | Refused; nothing recorded; only a journal in `stopping` is resumed first, under the lock, so its stops still run |
| `releases/` missing or not trusted, `current` or `previous` not a link to `releases/<id>` | `state: FAILED`, exit 1; nothing recorded: `deploy.json`, with the package state, the counter evidence and an outcome still to report, stays as it is (`recover` too) |
| The host's `stop.list` missing, empty or not trusted | Refused; nothing recorded; a journal in `stopping` still runs the release stop lists that verify first, and stays |
| The host's `stop.list` names an absolute program that is not a protected host program | `stop-list-refused`, reported loudly; new work is refused; a journal in any phase is still resumed, with the release stop lists that verify, and one that needs the host's list stays in `stopping` |
| `--mode` weaker than the switch policy | Exit 2; nothing done |
| Counter not above the highest ever attempted | Refused at counter (`counter-not-above`) |
| Counter more than 8 above the highest ever attempted, without `--counter-jump N` naming it | Refused at counter (`counter-jump`) with nothing run, for a switch and for a stage; a counter is used for good, so a jump is the owner's choice |
| A stage whose input brings a `SHA256SUMS.sig`, or a `MANIFEST` or `SHA256SUMS` with a byte that is not printable ASCII | Refused by the stage (`signature-brought`, `not-printable`); no copy is kept, nothing was signed |
| A file outside `bin/` with an execute bit, or an empty folder other than `bin`, `etc` and `share`, in an incoming folder or an archive | Refused at import and at stage (`bad-mode`, `empty-folder`); nothing is left |
| A release archive that is not in the canonical form `ah-release build` writes, or whose re-encoding has another length or SHA-256 | Refused by the stage (`archive-invalid`; `bad-entry` and `bad-name` for an entry that is not a folder or regular file and for a path that breaks the path rules); no copy is kept |
| A stage with a change that is not one of the fixed changes, without a matching second build, or whose comparison with the live release cannot be made whole | Refused by the stage (`compare-failed`) before anything is signed; no copy is kept |
| `--rollback-to` anything but previous | Refused at counter |
| The snapshot changes and there is no package step | Refused at packages; `current` unchanged |
| A static release while the package state is unknown, or on a host with a `current` and no recorded snapshot (`deploy.json` lost) | Refused at packages before anything begins (`package-state-unknown`, `package-step-failed`); nothing runs, the state stays as it was |
| Package step fails | Failed at packages; `current` unchanged; the decision services are stopped and decisions stay inhibited; the package state is unknown, and every switch is refused until `recover --package-state` or a switch to the same new snapshot runs the step to the end (a release with a package step of its own; a static release is refused) |
| A unit's environment lacks a variable or a required file after the package step (`unit-env-missing`) | Failed at packages; `current` unchanged and no counter used; the new packages are installed and their snapshot is recorded; the decision services are stopped and decisions stay inhibited |
| No-AI check fails before the package step (phase pre) | Refused at noaicheck (`noaicheck-failed`, `run it by hand to see its hits`: the switch never prints the checker's `HIT` lines); nothing ran, nothing began |
| No-AI check (phase pre) or a validator fails after the package step | Failed at noaicheck or validate; `current` unchanged; the decision services are stopped and decisions stay inhibited |
| No-AI check fails before activation, with no package step | Refused at noaicheck; no validator runs |
| No-AI check fails after the reload and health (phase post), or `nft` fails | Back to the old release, as for a failed health check; `failed_step: postcheck` |
| A validator fails | Refused at validate; nothing reloaded |
| Crash during the package step | The next command makes sure the step has ended, stops the decision services and records `package-step-interrupted` with the package state unknown; decisions stay inhibited |
| Reload or health fails after the switch | The host stop list, the verified new release's stops and a manager check of its shipped services, then back to the old release, with its own reload and health lists and its no-AI check; `rolled-back`, and decisions are no longer inhibited |
| Going back fails (putting `previous` back included), or the old release is not healthy or fails its no-AI check | The host's `stop.list` and the stop lists of both releases run; `failed-recovery` with `restored_health: failed`; decisions stay inhibited; the console is needed |
| First switch, or the old release missing or no longer verifying, and the new one fails | `current` stays; the host's and the release's stop lists run; `failed` or `failed-recovery`; decisions stay inhibited, across a reboot |
| `decisions.inhibit` there after a failure | Decision-capable services may run but refuse every decision; a later healthy switch or `inhibit-clear --asked WORDS` removes it |
| Crash or power loss between the two steps of a healthy end (the journal renamed over `decisions.inhibit`, the inhibit not removed yet) | Decisions are still refused; `inhibit-clear` and `ack` refuse it; the next command writes `txn.json` back from it and settles it as a journal in `done` (next row) |
| Reboot or crash after a healthy release was decided (`done`) and before it was settled | The next command runs the reload list, health check and post-activation no-AI check of `current` again before removing the inhibit; when any fails, the host's stop list runs, decisions stay inhibited, the outcome stays owed with `requalify_failed`, and that command and every retry of the same request exit 1 until `ack --txn ID --asked WORDS` |
| A stop command fails during the terminal stopping phase | `result: unresolved`, exit 1; the journal stays in `stopping`; every later command runs the stops again and does nothing else until they pass, or `recover --services-stopped` |
| A link folder cannot be synced | `result: unresolved`, exit 1; the journal stays; nothing is recorded as done until the next command syncs it |
| `--rollback-to` when `previous` points at a missing release | Refused at counter (`no-previous`) |
| Crash or power loss during the switch | `current` points at a whole release, the old or the new one, and the journal is there; the next command resumes its phase (see "The journal and recover") |
| The same request run again while its outcome is owed (settled by its own command or by another one, its result line printed or not) | Reports that outcome and does nothing else, and the outcome stays owed until `ack`; a rollback retried as `previous` goes to no other release; `--dry` only shows it |
| The same request run again, and its report cannot be written or flushed | The outcome stays owed; exit 1; the next retry reports it |
| An `ack` killed after it recorded the receipt and before it removed `owed.json` | Both files stay; the next `ack` removes `owed.json` only and keeps the first words and time |
| `ack` run when the outcomes it acknowledges cannot be written or flushed | Nothing is recorded and `owed.json` stays; exit 1; run `ack` again |
| `ack` whose `--txn` is not the transactions owed now | `ack: refused`, exit 1; nothing recorded or removed; it prints the `ack` command for what is owed |
| An `ack` whose answer was lost, repeated after another outcome became owed | The first receipt stays; the newer outcome stays owed; exit 0, and it prints the `ack` command for the newer outcome |
| Another switch or rollback while an outcome is owed | Reports the outcomes owed, leaves them owed and is refused, exit 1, nothing recorded or run, until the owner's `ack --txn ID --asked WORDS` (the same request run again only reports the outcome) |
| `highest-counter` missing or broken while `current` exists, or below a counter the links, `deploy.json` or `counters.log` show was used | Refused before anything, nothing recorded (`counter-missing`, `counter-invalid`); run `recover --counter N` |
| A journal whose links or counter do not match the host (restored from a backup) | `reconcile: unresolved`, exit 1; nothing resumed, run or moved until `recover --discard-journal TXN` |
| A journal that cannot be checked against the host (its evidence cannot be read) | `reconcile: unresolved`, exit 1; neither resumed nor discarded until the evidence is readable; a journal in `stopping` still gets the host's stop list first |
| A journal in `stopping` while `releases/`, the counter or `deploy.json` cannot be used | The host's stop list runs first, under the lock; the journal stays in `stopping` until the rest can run |
| The journal cannot be saved as `restoring` after the new release failed its reload, health check or no-AI check | The host's stop list and the new release's (when it verifies) run first, under the lock, so that its services do not keep running; then `result: unresolved`, the journal stays in `activating`, and the next command resumes it and goes back |
| The journal cannot be saved as `stopping` | The host's stop list has run already; `result: unresolved`, and the next command runs the stops again |
| A release folder of a higher counter is in `releases/` | Refused at counter (`counter-not-above`); build a higher counter |
| A second switch while one runs | Exit 3; nothing done |

The switch never deletes a release (it removes only the staging folder
of an import that it made itself and that failed). Removing old releases is not part of this feature: do it by
hand, never the targets of `current` or `previous`, and keep in mind that a
release folder is evidence of its counter (step 2).

### Limits

What the switch does not do, so that nobody relies on it:

- A signed release is code that runs as root (its no-AI check, its
  package step, its units): the signature decides what may run, and the
  switch's checks of an honest release are not a privilege boundary.
- It does not check that a release's lists cover what the release ships
  (see the lists above), which is the release builder's job, nor that its
  decision-capable services refuse decisions while the inhibit is there:
  no program of this tree can see the application. The builder checks only
  that no unit gates its start on the file; the service's own code must
  make the one lookup before each decision (the package
  `internal/authorityhost/decisionguard`, `Check`, refuses on the file in
  any form and on a missing or linked state folder; see "Checking a built
  release"), and its own tests must show that it does.
- The decision inhibit keeps decisions from being taken by a service
  that follows the contract; it neither stops a service nor keeps one
  from starting. Stopping is the stop lists' job, and a service that does
  not check the file (before every decision, not once at start) is not held
  back by it.
- The journal makes a switch safe against crashes, power loss and kills,
  and the trust checks keep other accounts out; neither protects against
  someone who is root on the host, who can rewrite any of it.
- An old journal put back can replay a transaction that was settled
  already. The condition: someone who can write the root-owned state
  folder (root) restores an earlier `txn.json` from a backup, while the
  links and the counters still allow it. For example, a switch to release
  3 that reached `activating`, failed its health check and went back to
  release 2 leaves both links and the counter floor (3) where that
  journal permits them; restoring that journal alone makes the next
  command run release 3 again, without a new request. A rollback journal
  restored after later rollbacks put the links back to the same pair is
  accepted the same way. The switch compares the journal with the links
  and the counters (see "The journal and recover"), but keeps no record of
  which transactions were settled to compare it with. This is accepted:
  restoring state files is a root action, and a backup of the state folder
  must never be restored over a host that switched since (restore the
  whole host, or none of it).
- The package step is killed when the switch dies only on Linux (the
  parent-death signal), and only the step itself: a process it starts in
  another process group, or one that closes its descriptor 3, is outside
  what the switch tracks. A step that does that must end its own children.
- A descendant of the package step that keeps its descriptor 3 (the
  switch lock) open can keep every command out indefinitely. The
  condition: the switch dies during the package step, Linux signals only
  the step itself, and a process the step started (in its process group
  or not) survives and still holds the inherited descriptor. Every later
  switch, rollback, `recover`, `ack` and `inhibit-clear` then exits 3 with
  the generic lock message once the journaled step and switch are gone
  (the descendant is not named), and the journal and the decision inhibit
  stay. Find the process that holds the lock (for example
  `fuser -v /var/lib/authority-host/switch.lock`), stop it, or reboot; the
  next command then settles the transaction. This is accepted: a package
  step must end its own children before it exits.
- The staging folder of an import that was interrupted (a crash while it
  copied) is not removed by any later command: no journal names it, and a
  folder the switch cannot prove it made is never removed. Every `--from`
  names it; remove it by hand.
- A release whose stop list cannot be verified when the services must be
  stopped does not run it: the host's own stop list is what must cover
  every decision service.
- A release folder restored from a backup has new inodes, and needs to be
  imported again with `--from`.

## The no-AI check

`ah-noaicheck` (source in `cmd/ah-noaicheck` and
`internal/authorityhost/noaicheck`) is a small static program, standard
library only, shipped in every release. The switch runs the new release's
copy (see "The switch"). This tree ships no timer and no service unit for
it: a recurring run is a separate planned item, so today the check runs
when the switch runs it or when someone runs it by hand. It reads processes and listening sockets from `/proc`. On a live systemd
witness host, it also queries the system manager for effective witness address
grants with `systemctl show`. Checks under a fixture root read files only. It is meant to run
as root, which can read every folder it looks into.

```
ah-noaicheck [--phase pre|post|full] [--root DIR] [--release DIR] [--require-policy] [--nft-listing FILE] [--json]
ah-noaicheck ports [--root DIR] [--release DIR] [--require-policy] [--json]
ah-noaicheck nft-digest FILE
```

It prints one line per hit, `HIT <kind> <path-or-name> [detail]`, a
`NOTE` line for what is not a hit (a policy that is not enforced, a
masked unit), `RUN complete` or
`RUN incomplete`, and a final `ok` with no finding or `FAILED n hit(s)` (n
findings); `--json` writes the same as one JSON object (with `"complete"` and
`"phase"`, a `class` for each hit, and a `result` of `ok` or `failed`). A field
that holds anything but printable ASCII is quoted with Go's escapes, so a
planted file name cannot forge a line. An error message writes every
path or word that came from the caller (a `--root`, `--release` or
`--nft-listing` path, a flag as typed) the same way, cut to 512 bytes. It
never prints a file's content or a variable's value. Every hit is marked:
`HIT` for a finding, `NOTE` for an unlisted package. Exit status: 0 clean
(notes allowed); 1 any finding, every incomplete result included (see "The
classification"); 2 a usage error or a read error it cannot continue past (a
missing or invalid list, a root, listing or release folder it cannot open).
There is no other status. A switch, a rollback, `ah-switch boot` and
`ah-release check` fail on anything but 0 (see "Boot requalification"). The
program that runs it never shows these lines:
`ah-switch` prints only that the check failed (`noaicheck-failed`, with `run
it by hand to see its hits`) and `ah-release check` only a code
(`noaicheck-hit`, `noaicheck-exit`), so the hits of a refused release are
read by running the check by hand with the arguments the failing step used
(see "Steps", step 4, and "Checking a built release").

Every file it opens by name (the lists in `share/`, the `--nft-listing`
FILE and the `nft-digest` FILE) must be a regular file. Its type is
looked at without following a final link, it is opened without blocking
and without following a final link, and the opened descriptor must be a
regular file and the one looked at before a byte is read. A FIFO (one
without a writer included), a device, a socket, a folder or a link there
is never read and never waited on: the run prints
`HIT incomplete input <name>` (the name written like every field) and
exits 1 at once. `-` (stdin) stays the streaming interface of a listing.
The root and release folders are opened as folders only, so a FIFO in
their place is a read error, not a wait.

### The classification

Every hit is a finding, and the exit status is 1, unless it is a **note**:
an installed package that is not in a filled `packages.allow` (`NOTE package
NAME not-allowed`). There is nothing else: no waiver, no notice, no other
exit status. The owner fixes the cause of a finding.

A finding is what the check found (`binary`, `tool`, `credential`, `env`,
`process`, `unit`, `port`, `nft`, `proxy` and a forbidden `package`) and
**every incomplete result**: `HIT incomplete budget` (entries, bytes, time,
memory, nesting), a walk's `depth`, `HIT incomplete input NAME`, `HIT
incomplete proc ...`, `proc-access` and `proc-identity`; `HIT unreadable`,
`HIT unit-link`, `HIT policy`; `HIT incomplete env-source`, `env-syntax`,
`env-file`, `env-xdg`, `path`, `release-syntax`, `caddy-import`, `caddy-import-depth`
(an import chain stopped at 8 levels), `packages`, `nft listing-missing`,
and an entry whose `type`, `no-name` or `header` cannot be found. A source in a function body in a startup file that the
check cannot resolve is `HIT incomplete env-source FILE` too. A hit of a kind
or a name the check does not know is a finding: unknown inhibits. Where a
file lies, and who owns it, makes no incomplete result a lesser one: a shell
startup file is read in some user's context and can route around any rule that
depends on where it lives.

The check is a **tripwire** for the owner's own mistakes and for drift. It does
not stop a local account that wants to hide a tool. What it guarantees is that
a direct AI finding always stops decisions at boot and fails a switch, and
that anything the check does not know is a finding.

### After a package update, before a reboot

A package update can add or change a profile snippet or a unit that the check
cannot read (a `source` of a path built at run time, say), and the boot check
fails closed: the next boot would stop decisions. So run the boot check dry
after the update and before the reboot. It is the check the boot unit runs (the
last step of `ah-switch boot`, see "Boot requalification": the release's own
`bin/ah-noaicheck`, phase `post`, with a new listing of the firewall), run by
hand, as root, and it changes nothing:

```
rel=$(readlink -f /opt/authority-host/current)
d=$(mktemp -d /root/boot-check.XXXXXX)
nft list ruleset > "$d/nft-ruleset"
"$rel/bin/ah-noaicheck" --phase post --root / --release "$rel" --require-policy --nft-listing "$d/nft-ruleset"; echo "exit status $?"
rm -r "$d"
```

It prints one line per hit and the exit status:

- `0`: reboot. A `NOTE` line (an unlisted package) is no finding.
- `1`: a `HIT` stops the boot's decisions. Read each `HIT` line, and do not
  reboot until the check exits 0. **Fix the cause of every finding**; nothing
  accepts one. What to do with a line:
  - a real finding (an agent binary, a credential path, a provider-key variable,
    a package from the forbidden list): remove it, then find out how it got
    there.
  - `HIT incomplete env-source`, `env-syntax`, `path` or `release-syntax`, or
    `HIT unreadable ...`: the check could not read or resolve what the file
    names. Change the file (a plain `PATH` or a literal path in place of a
    built one, an `eval` or a glob option taken out, a file made readable), or
    remove it, and run the check again. A name the check reports in a word
    that sets nothing (`echo NAME=value`) is a finding as well: take the line
    out. The check does not read these forms as the shell may, so write the
    literal name in their place, or take the line out:
    - a glob with a negated bracket (`[!a]`, `[^a]`) or a class in a bracket
      (`[[:alpha:]]`): `env-source` for a profile, `env-syntax` for a unit,
      `release-syntax` for a Caddyfile;
    - a brace list (`{a,b}`, `x{1..3}`) in a sourced path: `env-source`;
    - a source of what a command prints or a descriptor holds (`. <(cmd)`,
      `cmd | . /dev/stdin`: `env-source`; fish's `cmd | source`:
      `env-syntax`);
    - an option that is an expansion or holds one (`set -o $opt`, `set $x`,
      `set -$x`, and in a function `declare $x`): `env-syntax`; write
      `set -- $x` for a parameter;
    - a variable whose name is an expansion or holds one, or a brace list
      (`export "$n"`, `declare "$n=v"`, `export A{B,C}=v`, `env "$n=v" cmd`,
      csh's `setenv $n v`, fish's `set $n v` and `set (cmd) v`):
      `env-syntax`;
    - an assigning expansion that sets the variable another one names
      (`${!n:=v}`), or that has any of zsh's flags (`${(P)n::=v}`,
      `${(U)n::=v}`): `env-syntax`; write the assignment plainly (`n=v`);
    - a `'` in a `${...}` inside double quotes that shells read differently
      (`"${X:-it's}"`): `env-syntax`; put the text in a variable of its own;
    - a word behind `>!`, `>>!`, `>&!`, `&>!`, `&>>!` or `<>!` (`cmd >! file`),
      which shells read differently: `env-syntax`; write `>|`, which writes over
      the file under `noclobber` too in bash, dash and zsh, or a plain `>`;
    - zsh's `>>|`, `>&|`, `&>|`, `>>&|` and `>>&!` (csh has the last too):
      `env-syntax`; write `>|` or `>>`, and `2>&1` behind the file for both
      outputs;
    - digits or a `{NAME}` before a redirection where a source has its path
      (`. 10>file`, `. {fd}>file`), which is the path for dash: `env-syntax`; put
      the redirection behind the path;
    - a command that starts with `<(...)` or `>(...)` (`<( ) . file`):
      `env-syntax`; take it out;
    - a word of the command behind the file of `&>` or `&>>` (`cmd &>file arg`,
      `&>file cmd`), which starts another command in dash: `env-syntax`; put the
      redirection last (`cmd arg &>file`), or write `>file 2>&1`;
    - a `<(...)` or `>(...)` in a `[[ ... ]]` that is not closed before the `]]`,
      or that holds a `]]` itself: `env-syntax`; run the command before the
      conditional;
    - a here-document inside `<(...)` or `>(...)`: `env-syntax`. One inside
      `$(...)` or an array can make a clean file `env-syntax` when it holds an
      apostrophe (`it's`): take the apostrophe out, or move the text to a file
      of its own.

    A file that sets `ZDOTDIR`, an assigning expansion such as
    `${ZDOTDIR:=...}` included, is `env-syntax` too: take the setting out and
    keep zsh's startup files in the home. So is one that sets `GLOBIGNORE`:
    take it out.

    A package whose profile needs such a form, or cannot be read by the check
    for another reason, is not installed on this host: remove it.
  - `HIT incomplete budget`, `depth`, `input`, `proc`, `env-file`, `env-xdg`,
    `caddy-import`, `caddy-import-depth`, `packages`, `nft`, a `HIT policy`:
    fix what it names (a tree too wide or deep, a missing file or listing) and
    run the check again.
- `2`: a usage error or an unreadable root, listing or release; fix the command.

This run covers the check only, not the reload list and the health check that
`ah-switch boot` runs before it.

### Phases

`--phase` says which moment of a deployment the run checks:

- `pre`, before a switch: the candidate release's own files and the
  host's binaries, tools, credentials, environment files, processes,
  enabled units and forbidden packages. It does not check the listening
  ports or the firewall digest, which describe services the switch has
  not started yet, and `--nft-listing` is a usage error in it. Nor does
  it check the installed packages against the candidate's
  `packages.allow`: it runs on the old host, before the switch's package
  step moves the host to the candidate's package set, so a package the
  old host has and the candidate drops is not a hit there. A package of
  `forbidden-packages.list` is, and a package database the check cannot
  use is still incomplete; `post` and `full` check the allowlist when it
  is filled. An empty `packages.allow` is the rule: it is only `NOTE
  packages not enforced`, in every phase and also with `--require-policy`.
  The release's own files are those of the folder `--release`
  names:
  - a symlink anywhere in the candidate tree is `HIT incomplete PATH release-symlink`.
  - every regular file beneath its `bin/` is read whole, within the run's
    byte budget, and is a `HIT tagged-binary PATH DETAIL` when it was built
    with the canary, owner-channel or dev launch build tag (the detail is
    the tag's name), holds the dev build's mark (`mark`), or is an
    executable whose Go build information cannot be read (`unreadable`).
    A script or a data file has no build information and is read only for
    the mark.
  - every file beneath its `etc/systemd` is read as a unit or drop-in,
    for its `Environment=`, `PassEnvironment=` and `EnvironmentFile=` names.
    Each service or socket execution directive must invoke a shipped binary
    by a canonical absolute executable path. Every file an
    `EnvironmentFile=` names is read on the host (a required one that is
    missing is `HIT incomplete env-file`). A unit file and the drop-ins
    of its drop-in folder beside it (`app.service` and
    `app.service.d/*`) are merged as systemd merges them, the unit file
    and then the drop-ins by file name, before any file their
    `EnvironmentFile=` lines name is opened: an empty `EnvironmentFile=`
    drops every one before it, so a required file a later drop-in drops
    is not reported missing. The units are merged one at a time; what a
    unit file keeps for the merge is charged to the run's memory budget
    before it is kept and released once that unit is checked, so a
    release with very many unit files ends `HIT incomplete budget
    memory` rather than holding them all. The release checks and switch import
    report `user-service` for a service, service template or service drop-in
    under `etc/systemd/user/`, including a type-wide `service.d/*.conf`.
    Departure checks use the system manager. For other units in a folder
    named `user`, the check resolves `EnvironmentFile=` for every user.
  - every file beneath its `etc/caddy` is read, by its format, for the
    variables it refers to through a placeholder Caddy itself replaces,
    and only those. A file whose name ends in `.json` is Caddy's native
    JSON, read as JSON: only `{env.NAME}` in a string (a key or a value,
    as decoded) counts, a brace escaped for Caddy (`\{`) is literal, and
    every other text, a literal `$` and `{$NAME}` included, is a private
    value, never matched. Any other file is a Caddyfile: `{env.NAME}` and
    `{$NAME}` (`{$NAME:default}` too) count; a comment (a `#` that starts
    a word outside quotes) and every literal operand are passed over. In
    either, shell-style `$NAME` and `${NAME}` are literal text, since
    Caddy does not read them (a systemd unit's are read by the unit rules
    above). Each reference named like a provider key is a `HIT env`; a
    word that only looks like a variable's name is not reported, so no
    configuration text reaches the report. A `{env.` (or, in a
    Caddyfile, `{$`) the check cannot read (no valid name and closing
    brace after it; for `{$NAME:default}`, no closing brace after the
    default, which then names nothing and publishes no part of its text),
    and JSON that does not parse or nests more than 256
    levels, is `HIT incomplete release-syntax <file>`, which names the
    file and a fixed reason, nothing of its content. The files beneath
    `etc/nftables` refer to no environment variable and are not read for
    names.

    A Caddyfile's `import` is followed (the first operand of an `import`
    line, not a comment or a quoted text): an absolute path, with a glob
    in its last component matched within the root, names a file of the
    host, which the check reads where the host holds it as it reads an
    owner-local `EnvironmentFile=` (the shipped Caddyfile imports the
    owner's `/etc/authority-host/seat/site.caddy`); a bare name with a dot
    or a glob character, in an imported file, is a file beside it; a bare
    name without them, in an imported file, is a file of that name beside
    it when there is one (Caddy reads it when there is no snippet of that
    name; the check does not find out whether there is one, so a file a
    snippet hides is read too), and a snippet's name, passed over, when
    there is none; in the release's own Caddyfile it is a snippet's name
    and is passed over. The imported
    file gets the same scan as the release's own (a `{env.NAME}` or
    `{$NAME}` named like a provider key is a `HIT env` naming that file),
    and a second one: a `reverse_proxy` upstream (its operands, and the
    `to` lines of its block) that is not a Unix socket (`unix//PATH`),
    `localhost`, a loopback IP literal or a bare port, or that a
    placeholder stands for or a `dynamic` line finds at run time, is
    `HIT proxy <file> outbound-target`, never the target's text. Its own
    imports are followed in turn, down to 8 levels. An imported file that
    is not there is `HIT incomplete caddy-import <path>`, a placeholder,
    a relative path with a separator, or a glob with a negated bracket or a
    class in a bracket in an `import` is incomplete too
    (`release-syntax <file>`), a file past 8 levels is `HIT incomplete
    caddy-import-depth <file>`, and one that cannot be read is `HIT unreadable`: the
    import is a pass only when the file was read. The release's own files
    are not given the upstream scan.

  A hit in the release names the file by its path within `--root` when
  the release is beneath it (`/opt/authority-host/releases/<id>/...`),
  by its own path otherwise.
- `post`, after a switch: everything `pre` checks, and the listening
  ports and the firewall digest against `--nft-listing`.
- `full`, the default: the host as it is, every check, without a separate
  read of the release's files (its units are read where the host loads
  them).

### Policies and completeness

`--require-policy` turns each policy the release leaves unset into a hit,
`HIT policy <list> empty` or `HIT policy nft.digest missing`: an empty
`units.allow` or `ports.allow`, and a release without `share/nft.digest`
(an empty `packages.allow` is not one: it stays empty by rule). It applies
in every phase, `pre` included, though `pre` does not check the ports or
the digest: the release must carry them. Without it (a check by hand) a
missing `nft.digest` is a `NOTE` line instead, and the run is
`RUN incomplete`: it exits 0 when nothing else is found, but it did not
enforce that policy. An empty `packages.allow` is a `NOTE` in every case
and does not make the run incomplete.

What is complete and what is not, plainly:

- Complete: `RUN complete` means the run covered every place its phase
  covers, listed below, to the end, with every policy of the release
  enforced, and no hit says otherwise.
- Incomplete, and a failure: anything the check had to cover but could
  not is a hit, so the run says `RUN incomplete`, and exits 1: every such
  hit is a finding (see "The classification"). These are `HIT incomplete ...`,
  `HIT unreadable ...`, `HIT unit-link ...` and `HIT policy ...`. A run
  never prints one of them together with `RUN complete`. Nothing is
  skipped silently.
- Incomplete, not a failure: only a check by hand without
  `--require-policy`, where an unenforced policy is a `NOTE` and the run
  is `RUN incomplete` but exits 0. An empty `packages.allow` is not an
  unenforced policy.

The `HIT incomplete` lines:

| Line | Meaning |
|---|---|
| `HIT incomplete <folder> depth` | a walk stopped at its depth limit (40 levels) above a folder it had to enter |
| `HIT incomplete <path> type` | a folder entry whose type the listing did not give and a stat could not find: the walk cannot tell whether to enter it |
| `HIT incomplete budget <limit>` | the run's budget is spent (4 million folder entries and queued files, 1 GiB read, 4 minutes, 256 MiB held, or shell expansions or brace groups nested more than 64 deep); memory is charged before the work is done: specifier expansions, queued files, the unit scan's keys of each manager, each source reference and loop word a profile's parse keeps (a loop's words once for every source of its variable), and, for a candidate release's units, what each unit file keeps (its `EnvironmentFile=` lines) and the merged references of one unit at a time, both released once that unit's files are queued. Each path a source, a PATH element or an `XDG_CONFIG_HOME` value stands for (in each home, and below each configured `XDG_CONFIG_HOME` folder) is charged as an entry before it is built, one at a time, never as a list of every combination. Every later read and parse stops, and so does every loop of the startup scan |
| `HIT incomplete env-syntax <file>` | a file whose syntax the check cannot parse, or an `EnvironmentFile=` it cannot resolve |
| `HIT incomplete env-source <file>` | a profile sources a file by a path the check cannot resolve |
| `HIT incomplete release-syntax <file>` | a front-end configuration file of the candidate release (`pre`, `post`) or a file it imports holds a placeholder the check cannot read, is Caddy JSON that does not parse, or has an `import` whose path the check cannot follow (a placeholder, a relative path with a separator) |
| `HIT incomplete caddy-import <path>` | a file a Caddyfile of the candidate release imports (`pre`, `post`) that is not there |
| `HIT incomplete caddy-import-depth <file>` | an import nested deeper than 8 levels (the file at the bound is named; the files beyond it are never read) |
| `HIT incomplete env-xdg <file>` | a startup file sets `XDG_CONFIG_HOME` to a value the check cannot use: one it cannot resolve, or one given by a file reached only by sourcing, after the sources were resolved; whether the folders below it were scanned depends on other files, not on the bytes of this one; a value with `*`, `?`, `[`, a space, a tab or a newline in it is one the check cannot resolve a source below, and the file that gives it gets the hit, never a root file that sources below it |
| `HIT incomplete env-file <path>` | a required `EnvironmentFile=` (no leading `-`) that is not there, or a required glob that matches nothing |
| `HIT incomplete path <file>` | a PATH setting whose folder the check cannot resolve |
| `HIT incomplete proc <why>` | no usable `/proc`: missing, unreadable, without processes, or listing processes of which not one name or executable could be read (`no-identity`) |
| `HIT incomplete proc-access <n>` | run as another user than root, `n` processes refused their name or executable |
| `HIT incomplete proc-identity <n>` | `n` processes whose `/proc` folder stays but which give no name: `comm` missing or empty and no executable (a process whose folder is gone has ended and is passed over) |
| `HIT incomplete packages missing` | there is no pacman database (`/var/lib/pacman/local`), so not even the forbidden packages can be checked |
| `HIT incomplete packages db` | the pacman database lists no package at all |
| `HIT incomplete <entry> no-name` | a pacman database entry whose `desc` names no package |
| `HIT incomplete input <name>` | a file the program opens by name (a list, the `--nft-listing` or `nft-digest` FILE) that is not a regular file: a FIFO, a device, a socket, a folder or a link; it is not read and the run stops there |
| `HIT incomplete nft listing-missing` | the release pins `nft.digest` and no `--nft-listing` was given (`post` and `full`) |
| `HIT incomplete /proc/net/tcp header` | a socket table that is empty or does not start with its own protocol's header line: `sl local_address rem_address st` for `/proc/net/tcp`, `sl local_address remote_address st` for `/proc/net/tcp6` (checked too when it is there) |

`--root` (default `/`) checks the tree beneath another folder, for tests;
links inside it are resolved within it. `--release` names the release
folder whose `share/` holds the lists (and, in `pre` and `post`, whose
`etc/` is read); by default it is the folder above the program's own
`bin/`, so the new release's copy checks against the new release's lists.
Give the release folder itself, `/opt/authority-host/releases/ID`, never a
link to it such as `current`: the check takes the release's path on the
host from the last component of `--release` and expects the units to name
it, so a link would be judged as a release called `current`. A `--release`
that is a link (`current`, `current/` and `current/.` too), in the check
and in `ports`, is a usage error, exit status 2 and one line on standard
error, never a finding or a clean run; it is not resolved for you, since
the release must not change between two reads. Type
`--release "$(readlink -f /opt/authority-host/current)"` in its place. A
link above the last component does not change the ID and is not refused.

### What it detects

- `binary`: a file, link or folder named exactly like an executable name
  of `ai-names.list`:
  - in a folder of the PATH inventory: `/usr/bin`, `/usr/sbin`, `/bin`,
    `/sbin`, `/usr/local/bin`, `/usr/local/sbin` (a fixed list, not the
    PATH of whoever runs it), and every folder a PATH setting adds in a
    startup file, read by the same scan as the environment (see `env`):
    the system's and every home's profiles and environment files
    (`.profile`, `.bash_profile`, `.bash_login`, `.bashrc`, `.zshenv`,
    `.zprofile`, `.zshrc`, `.zlogin` ...) and every file they source,
    transitively, so a folder a sourced file adds, wherever it is, is in
    it (`PATH=`, `PATH+=`, `export PATH=`, csh's `setenv PATH`,
    and the argument of a function that adds its argument to PATH, such
    as `/etc/profile`'s `append_path`; `~/`, `$HOME` and
    `$XDG_CONFIG_HOME` are resolved in the file's home, or in every home
    for a system file; an element that only refers to PATH itself adds
    nothing; anything else is `HIT incomplete path <file>`);
  - in every immediate subfolder of `/usr/bin`, `/usr/local/bin` and
    `/usr/local/sbin` (such as `/usr/bin/core_perl`);
  - anywhere in `/usr/local` and `/opt`, at every depth;
  - in any `node_modules/.bin` there, in `/usr/lib/node_modules` or in a
    home;
  - in every home (the homes of `/etc/passwd`, `/root` and every folder in
    `/home`, each spelling of a folder once; a home in `/proc`, `/sys` or `/dev` is not walked): in any
    folder named `bin` at most three levels below it (`bin`, `.local/bin`,
    `.cargo/bin`, `go/bin`, `src/tool/bin` ...), also when `bin`,
    `.local/bin`, `.cargo/bin` or `go/bin` is a link to elsewhere, anywhere
    in the mise, npm, pnpm, volta, nvm, uv and pipx install folders, and,
    as a regular executable file, anywhere in it.

  Every home, `/usr/local` and `/opt` are walked completely, down to 40
  levels; a deeper folder is not entered and the run is
  `HIT incomplete <folder> depth`.
- `tool`: `mise`, `npm`, `npx`, `node`, `nodejs`, `uv`, `uvx`, `pipx`,
  `pnpm`, `yarn`, `bun` or `deno` in the same places, except as a plain
  executable file elsewhere in a home.
- `credential`: a credential or config path of `ai-names.list` (the
  entries starting with `.`, such as `.claude` or `.config/opencode`) in
  any home, in `/root` or in `/`.
- `proxy`: a `reverse_proxy` upstream of a file a Caddyfile of the candidate
  release imports (`pre`, `post`) that leaves the host (see the `etc/caddy`
  item of the phases): `HIT proxy <file> outbound-target`.
- `env`: a variable named like a provider key (`*_API_KEY`,
  `*_AUTH_TOKEN`, `ANTHROPIC_*`, `OPENAI_*`, `GEMINI_*`, `CLAUDE_*`,
  `CODEX_*`) set or passed in `/etc/environment`, `/etc/profile` and the
  shells' system profiles, `/etc/profile.d`, the `environment.d` folders,
  the systemd manager configuration and its drop-ins, a unit file or
  drop-in a systemd manager loads, a home's profiles, a file a profile
  sources, or a file an `EnvironmentFile=` line names. The detail is the
  variable's name, and only ever a valid identifier
  (`[A-Za-z_][A-Za-z0-9_]*`, at most 128 bytes): no part of a value is
  printed.

  The units are read through each manager's effective unit view: the
  system manager's, and one user manager's for every home with its user
  id (from `/etc/passwd`, 0 for `/root`, the folder's owner for a folder
  of `/home` that `/etc/passwd` does not name). A view holds the
  manager's unit folders in systemd's order of precedence: for the
  system manager `/etc/systemd/system.control`,
  `/run/systemd/system.control`, `/run/systemd/transient`, the early
  generator folder, `/etc/systemd/system`, `/etc/systemd/system.attached`,
  `/run/systemd/system`, `/run/systemd/system.attached`, the generator
  folder, `/usr/local/lib/systemd/system`, `/usr/lib/systemd/system` and
  the late generator folder; for a user manager the same order of the
  user folders (the home's `.config/systemd/user.control`,
  `.config/systemd/user` and `.config/systemd/user.attached`,
  `/run/user/UID/systemd/...` with its `user` and `user.attached`,
  `/etc/xdg/systemd/user`, `/etc/systemd/user`, `/run/systemd/user`, the
  home's `.local/share/systemd/user`, `/usr/local/share/systemd/user`,
  `/usr/share/systemd/user`, `/usr/local/lib/systemd/user` and
  `/usr/lib/systemd/user`). The unit read for a name is the first of it
  in that order, not every one (an instance without its own falls back to
  its template); a mask (a link to `/dev/null`, or an empty unit file, as
  `systemd.unit(5)` defines it) hides the unit and its drop-ins in every
  lower folder, while a mask in a lower folder hides nothing. A drop-in
  file name in a higher folder hides the same name in a lower one. An
  entry of a dependency folder (`*.wants`, `*.requires`, `*.upholds`)
  stands for the unit systemd loads by its name: the unit of that name in
  the view (an `/etc` override, say), not the file the link leads to;
  only a name the view does not hold is read where its link leads. A
  unit, dependency folder or drop-in folder that is a link (into
  `current/etc/systemd`, say) is read where it leads within the root.
  Each file is read once; a unit keeps the manager that loads it wherever
  its file is, so its `EnvironmentFile=` specifiers are that manager's:
  `%h` the user's home (`/root` for the system manager), `%t`
  `/run/user/UID` (`/run`), `%%` a percent sign, each replaced once. The
  `EnvironmentFile=` lines of a unit and its drop-ins (in file-name
  order) are evaluated in systemd's order before any file they name is
  opened: an empty `EnvironmentFile=` drops every one before it.

  Each file is read in its own syntax. A shell profile is read as shell
  words: an assignment at the start of a command, the names `export`,
  `declare`, `typeset`, `readonly` and `env` set, `setenv` (csh) and, in
  a `.fish` file, `set` (a query, `set -q`, and an erasure, `set -e`, set
  nothing; a command after `and`, `or`, `not` or `begin` is read), and the
  name an assigning expansion sets (`${NAME=...}`, `${NAME:=...}`, zsh's `${NAME::=...}`), also in double
  quotes, with a subscript (`${NAME[0]:=...}`) and behind zsh's `=`, `^` and
  `~` (`${=NAME:=...}`), in backquotes and in a here-document whose delimiter
  is not quoted; comments, other values, and the commands
  in a substitution or a here-document are never read for names (but for the
  command in fish's `(cmd)`, which is read as one), and single-quoted text is
  not searched for expansions (but a quoted word `'NAME=value'` among the
  arguments of a command counts, see below). In a `${...}`
  inside double quotes shells differ on a `'`: one whose text up to the next
  `'` holds a `}`, `"`, `$` or a backquote, or ends in a backslash, is
  `HIT incomplete env-syntax <file>`, and a `[[ ... ]]` conditional
  is one expression up to its `]]` (a parenthesis of a regular
  expression in it starts no command), and a command right after the `]]` is
  read. Behind a redirection, an assignment or a word such as `command`, a `[[`
  is a word like any other (`2>file [[ x || . ~/x` sources `~/x`). A `<(` or
  `>(` in a conditional that is not closed before the `]]`, or that holds a
  `]]` itself, is `HIT incomplete env-syntax <file>`, and the lines after it are
  read. A word `NAME=value` among the
  arguments of any other command counts too, whatever the command is
  (`nohup env NAME=value cmd`, `$cmd NAME=value`, and so `echo NAME=value`);
  only the words of `alias`, of sh's `set` and of a `for` list, and those after
  a sourced path, do not. A command behind `builtin`, `command`, `exec`,
  `time` or zsh's `noglob`, `nocorrect` and `-` (`command -p` and `--`
  included) is read as if it stood alone;
  `command -v` and `command -V` only look one up and set nothing. A
  redirection before or between the words of a command (`2>/dev/null export
  NAME=value`, `{fd}>file`) is passed over with its descriptor and its target.
  dash knows descriptors of one digit only: for it `10` and `{fd}` are words, so
  a source with one where its path stands (`. 10>file`) is `HIT incomplete
  env-syntax <file>`, and behind `<<` they are the here-document's delimiter. A
  process substitution (`<(cmd)`) is one word, whose commands are not read; one
  that a command starts with makes the file incomplete too, since an empty one
  is no word for bash and the next word is the command. Shells differ on some
  redirections. A word behind `>!`, `>>!` or `>&!` is the file for zsh and csh.
  For bash the file is named `!` and the word belongs to the command (`. >! ~/x`
  sources `~/x`), and so it is for dash, which refuses only `>&!`. The same goes
  for `&>!` and `&>>!`, and `<>!` is treated alike. `>>|`, `>&|`, `&>|`,
  `>>&|` and `>>&!` are zsh's, the last csh's too, and dash reads
  `&>|` as a `&` and a `>|`. A `&>` or `&>>` ends the command in dash, so a word
  behind its file starts another one (`cmd &>file . ~/x` sources `~/x`); with no
  such word, as in `cmd &>/dev/null`, nothing differs. A file with one of these
  is read as bash, dash and zsh each do and is `HIT incomplete env-syntax <file>`
  as well. A function
  body (`NAME() { ... }`, `function NAME { ... }`) is followed by its braces:
  a plain `local`, `declare` or `typeset` in it is the function's own
  variable and is passed over, but one with a global or export flag
  (`declare -g`, `declare -x`, `declare -gx`, `typeset -x`, `local -x`)
  sets the login's variable or one every program the function starts
  sees, so each name it assigns counts, and so does each name a
  `readonly` in a function assigns (it is global). An `export` keeps
  counting everywhere. Where a written name would be a finding, a name the
  check cannot know (one that holds an expansion or a brace list, or is longer
  than 128 bytes) is `HIT incomplete env-syntax <file>`: of `export`,
  `setenv`, fish's `set` and `env NAME=value`, of a `declare`, `typeset` or
  `readonly` outside a function, with `-x` or without, and of a global or
  exported declaration in one. So is an option of `set`, or of a `declare`,
  `typeset` or `readonly` in a function, that starts with an expansion or
  holds one. A word with no `=` after `declare -f`, `-F` or `-p` sets nothing
  and is passed over, and so is a `local` outside a function.

  Still not found: what `read` and `printf -v` set, a name reference
  (`declare -n`), the variable of a `for`, an option of `local` built from an
  expansion, a built name in an argument of another command
  (`nohup env "$n=v" cmd`), what a command named by an expansion does with
  words other than `NAME=value`, and what stands between an apostrophe in a
  here-document inside `$(...)` or an array and the next `'` of the file.

  The startup files are read as one scan: the system's
  (`/etc/environment`, `/etc/profile`, `/etc/bash.bashrc`, the zsh system
  files, `/etc/profile.d`, the `environment.d` folders), each home's
  (`.profile`, `.bash_profile`, `.bash_login`, `.bashrc`, `.zshenv`,
  `.zprofile`, `.zshrc`, `.zlogin`, `.pam_environment`, its fish and
  `environment.d` files) and every file one of them sources, transitively.
  A file a startup file sources (`.` or `source`) is read too when its
  path is a literal absolute path, starts with `~/`, `$HOME`, `${HOME}` or
  `$XDG_CONFIG_HOME` (in its usual forms), resolved in the home of the
  sourcing file or in every home for a system file, or is the variable of
  an earlier `for NAME in WORDS` loop (`/etc/profile`'s loop over
  `/etc/profile.d/*.sh`); a glob in its last component is matched as the
  shell matches it with no glob option set: a name that begins with a dot is
  matched only by a pattern that begins with an explicit dot (`.*.conf`), never
  by `*`, `?` or a bracket (a profile that sets an option, `GLOBIGNORE` or a
  qualifier that changes that is `HIT incomplete env-syntax`, see below).
  Two forms of a path are not resolved, because the check and the shell may
  read them differently: a glob with a negated bracket (`[!a]`, `[^a]`) or
  with a class in a bracket (`[[:alpha:]]`, `[[.a.]]`, `[[=a=]]`), and a brace
  list (`{a,b}`, `x{1..3}`), a quoted one, which the shell reads literally,
  included. Each is `HIT incomplete env-source <file>`. So is a path below
  `/dev`, `/proc` or `/sys` (`/dev/stdin`, `/proc/self/fd/0`): what it holds
  depends on who runs the file.
  `$XDG_CONFIG_HOME` stands for the home's `.config` and for every folder
  a startup file gives `XDG_CONFIG_HOME` (`export XDG_CONFIG_HOME=...`,
  `XDG_CONFIG_HOME=...` in an environment file), resolved like a source's
  path; the home's fish and `environment.d` files are read below that
  folder too. A value the check cannot resolve, or one a sourced file
  gives (too late: the sources are resolved first), or one with `*`, `?`, `[`, a space, a tab or a newline
  in it (a source below it cannot be matched), is
  `HIT incomplete env-xdg <file>` for the file that gives it: whether the
  folders below that variable were scanned depends on other files, not on the
  bytes of the one that sets it. A root file that sources below such a folder
  is not blamed for it. Any other
  source at the top level or in a top-level loop (a relative path,
  another variable, a command or process substitution, an array) is
  `HIT incomplete env-source <file>`. A source in a function body runs
  only when the function is called, not at login: one the check can
  resolve is read, and one it cannot is `HIT incomplete env-source
  <file>` too. A `source` in a `.fish` file that names no file, or names it by
  a command substitution (`cmd | source`, `source (cmd | psub)`), is
  `HIT incomplete env-syntax <file>`.

  A unit or manager file is read by its `Environment=`,
  `DefaultEnvironment=`, `ManagerEnvironment=` and `PassEnvironment=`
  keys (systemd's quoting) and `EnvironmentFile=` (quoted or not, a
  leading `-` for an optional file, the specifiers above, a glob in the
  last component matched within the root, a name that begins with a dot only
  by a pattern that begins with an explicit dot; a glob with a negated bracket
  or a class in a bracket is `HIT incomplete env-syntax <unit>`). A required
  file that is not there, or a required glob that matches nothing, is
  `HIT incomplete env-file <path>`: systemd would not start the unit,
  and the check cannot know what the file would set once it is there.
  `/etc/environment`, `environment.d` and the files `EnvironmentFile=`
  names are `KEY=VALUE` lines; `~/.pam_environment` is read by its first
  word. What the check cannot parse (an unclosed quote or substitution, a
  here-document that never ends, a name or an option the check cannot know
  (see above), another specifier, a line that is not `KEY=VALUE`) is
  `HIT incomplete env-syntax <file>`; so is a profile that changes what a
  glob matches or runs a command the check does not read: `shopt`, `setopt`,
  `unsetopt` or `set -o` naming an option with `glob` in its name (`dotglob`,
  `globdots`, `extglob`, `extendedglob`, `nocaseglob`; not `nullglob` or
  `failglob`) or an expansion (for `set`, only where an option or the name
  after `-o`, `+o` or a group such as `-eo` stands), a `(` right
  after a sourced path (zsh's glob qualifier `*(D)`, bash's `!(x)`), and
  `eval` with an argument. The check matches a glob as the shell does with
  none of these set, so a profile that sets one is not read as it would run.
  A file that sets or passes on `ZDOTDIR` is `HIT incomplete env-syntax
  <file>` too: zsh then reads its startup files from another folder, where the
  check does not look. That is an environment file, `.pam_environment` or a
  unit that names it, and a profile that sets it by an assignment, `export` or
  a declaration, `env`, `setenv`, fish's `set` or an assigning expansion
  (`${ZDOTDIR=...}`, `${ZDOTDIR:=...}`, zsh's `${ZDOTDIR::=...}`). A `read
  ZDOTDIR` and a `printf -v ZDOTDIR` are not found. An `unset ZDOTDIR` and a
  plain use (`$ZDOTDIR`, `${ZDOTDIR:-...}`) are no hit. All of this goes for
  `GLOBIGNORE` too: bash then matches other files than the check does.
- `process`: a running process whose name or executable is named like an
  executable of `ai-names.list`. A process that ends while it is read (its
  `/proc` folder is gone) and a kernel thread are passed over. Only a
  name that is not empty counts. A missing or empty `/proc`, or one in
  which not one process's name or executable could be read, is
  `HIT incomplete proc <why>`; a process whose folder stays but which
  gives no name (its `comm` missing or empty, and no executable) is
  counted into one `HIT incomplete proc-identity <n>`, so one readable
  process cannot hide others the check cannot see. A process whose name or executable is
  refused for lack of permission is a `HIT unreadable` of its own when the
  check runs as root, and otherwise counted into one
  `HIT incomplete proc-access <n>`, `n` the number of such processes: run
  by hand as another user, the check cannot see other users' processes
  and says so.
- `unit`: an enabled unit not in `units.allow`: an entry of a `*.wants`,
  `*.requires` or `*.upholds` folder (one that is a link within the root
  included) of a folder of enablement: `/etc/systemd/system`,
  `/etc/systemd/system.attached`, `/run/systemd/system` and
  `/run/systemd/system.attached` for the system manager; a home's
  `.config/systemd/user` and `.config/systemd/user.attached`,
  `/etc/xdg/systemd/user`, `/etc/systemd/user`,
  `/run/user/UID/systemd/user`, `/run/user/UID/systemd/user.attached` and
  `/run/systemd/user` for a user's. An instance is allowed by its own name
  or by its template's. An enabled unit that is masked (its entry links to
  `/dev/null` or to an empty file, or the unit the manager's view loads
  for its name, or its template's, is a mask, in a folder of higher
  precedence, `/etc` over `/run` over `/usr/lib`) is not enabled: it is
  the line `NOTE unit masked <path>`, which is not a hit.
- `unit-link`: a unit link, or a linked dependency or drop-in folder,
  that loops (`loop`) or whose target climbs above the root (`escape`).
- `package`: an installed package (the pacman database) named in
  `forbidden-packages.list`. The allowlist `packages.allow` stays empty
  by rule, so the check prints `NOTE packages not enforced` and any other
  package is only that note. If it is filled all the same, a package not
  in it is printed as `NOTE package NAME not-allowed` in `post` and `full`,
  a note that is no finding (exit 0); a forbidden
  package is always a hit and a finding. The database is the evidence for both, and forbidden packages
  are checked either way, so a database the
  check cannot use is incomplete, never a pass and never a finding: no
  database is `HIT incomplete packages missing`, one that lists no
  package `HIT incomplete packages db`, and an entry without a name
  `HIT incomplete <entry> no-name`.
- `nft` (`post` and `full`): when the release has `share/nft.digest`, the
  SHA-256 of the normalised listing passed with `--nft-listing` (the
  caller runs `nft list ruleset`; the check never does) differs. No
  listing at all is not a finding but missing evidence,
  `HIT incomplete nft listing-missing`. `ah-noaicheck nft-digest FILE` prints the digest to
  pin. Normalising drops blank lines and trailing spaces and, by their
  place among the line's unquoted tokens only, the values that change
  while the rules stay the same: `packets N bytes N` of a counter,
  `expires T` of a set element, `used N bytes` of a quota and a final
  `# handle N`. A quoted operand (an interface name, a comment) is never
  changed, so rules that differ only there have different digests. The
  listing is read token by token, never a whole line of tokens at once;
  past a million tokens the rest of a line is kept as it is.
- `port` (`post` and `full`): a listening TCP socket, in `/proc/net/tcp`
  or `/proc/net/tcp6`, on a port not in `ports.allow`. Each table must
  start with its own protocol's header line, as the kernel writes it (the
  IPv4 table's third column is `rem_address`, the IPv6 table's
  `remote_address`); a table with a header and no listening socket is
  fine, and a row whose address is not of the table's family is a
  `HIT unreadable` malformed line. The `ports` subcommand checks only
  this.
- `policy` (with `--require-policy`): a policy list of the release is
  empty, or `nft.digest` is missing.
- `unreadable`: a place the check must look into but cannot read, a link
  loop, a file too large to read, or a file replaced between its check and
  its opening. The check fails closed.
- `incomplete`: a check could not cover all it must, so the run proves
  nothing there (see the table above). Never a pass.

The order is part of the check. The direct AI tests run first, each to
completion and on a budget of its own, before any open-ended walk: the
release's own units (phases `pre` and `post`), the running processes, the
installed packages (the forbidden ones), the startup files, the credential
paths of each home, the agent and installer names in every folder of the PATH
inventory (the system's bin folders among them) and in each home's bin
folders, the environment files and the enabled units. The test for a binary is
a lookup: in each of those folders the check asks for each name by name and
never lists the folder, so a folder with millions of entries costs a few
lookups. Only then the open-ended walks (`/usr/local`, `/opt`, the
`node_modules` folders, the subfolders of the system's bin folders, each
home's tool manager folders and every home as a whole), the listening ports
and the firewall digest. A tree that is nested or wide enough to spend the
run's budget cannot make the check skip a running agent, a forbidden package
or a planted binary: it adds `HIT incomplete budget LIMIT` to the hits, and
the report still lists what the direct tests found.

The lists in `share/`, one entry per line, `#` comments and blank lines
ignored; a line with a path separator (except between the components of a
home path in `ai-names.list`), a control byte or an inner space is refused:

- `ai-names.list`: executable names and home credential paths of known
  agent tools.
- `forbidden-packages.list`: packages the host never needs.
- `units.allow`, `ports.allow`: the allowlists, empty in the repository; the
  owner fills them from the host's baseline at deploy time. An empty one
  allows nothing; with `--require-policy` either empty is a hit.
- `packages.allow`: empty on purpose, and never filled from a baseline: the
  owner's rule is that the authority host has no package allowlist, so an
  unlisted package is a note, and `forbidden-packages.list` is the package
  control. An empty list never makes a check fail, `--require-policy`
  included.
- `nft.digest`: the pinned firewall digest; optional for a check by hand,
  required with `--require-policy`.

### Limits

- It is detection, not prevention. The prevention is that nobody logs in and
  the egress filter; the package allowlist is empty by rule and is no
  control.
- A renamed binary is not caught by name. Names are matched exactly, and the
  lists need upkeep as tools appear. What remains for it is
  `forbidden-packages.list` (a package that installs it) and the egress
  filter.
- A tool outside the places above (say in `/srv`, outside every PATH folder
  and every home) is not caught by name; what remains is
  `forbidden-packages.list` and the egress filter.
- The PATH inventory is read from the startup files and the files they
  source, by their PATH settings: a folder a program puts on PATH at run
  time is not in it.
- A process that renames itself is not caught by name.
- Ports are those of the network namespace the check runs in; UDP is not
  checked.
- Enabled units are those linked in the folders of enablement above; the
  dependencies vendor units in `/usr/lib/systemd` declare, and those a
  generator writes, are not listed (their unit files are still read for
  variables); what remains for them is `forbidden-packages.list` and the
  egress filter.
- A specifier in `EnvironmentFile=` other than `%h`, `%t` and `%%` is
  `HIT incomplete env-syntax`, and so is one in a user unit for a home
  without a known user id.
- A profile that sources files by a run-time variable, at its top level or
  in a function body, is `HIT incomplete env-source` on every run. The
  packaged bash-completion library is one, so the host does not install it.
  This is accepted: the library is outside the host's package baseline, and a
  host that has it fails the check, never passes it.
- The enabled-unit check (`unit`) takes an entry of a dependency folder
  as masked when the file its link leads to is a mask (a link to
  `/dev/null` or an empty file), even when a folder of higher
  precedence holds a unit of the same name that is not one; systemd
  would load that unit, so such an entry is a `NOTE unit masked` line
  where it could be a `HIT unit`. This is accepted: the host's
  enablement links lead to the unit systemd loads for their name, and
  the environment check reads the unit of the view, not the link's
  target.
- Run by hand as an ordinary user it cannot read other users' processes
  or folders; it says so (`HIT incomplete proc-access`, `HIT unreadable`)
  rather than pass.
- An incomplete result is a finding wherever it is, and nothing accepts one.
- The check is a **tripwire** for the owner's own mistakes and for drift. It
  does not stop a local account that wants to hide a tool. What it guarantees
  is that a direct AI finding always stops decisions at boot and fails a
  switch, and that anything the check does not know is a finding. A local
  account that makes the check fail is accepted: the check fails closed.

## The release builder

`ah-release` (command `cmd/ah-release`, package
`internal/authorityhost/release`) makes the release folder `ah-switch`
imports (see "Layout" and "The switch" above) from the binaries and this
folder's `etc/` and `share/`. It needs only the Go standard library and
opens no network connection. It is run on the build host, as the building
user; it needs no root.

```
ah-release build --out DIR --counter N --commit SHA --go-version V --built-on CLASS --package-snapshot S --bin FILE... --src deploy/authority-host [--components static]
```

- `--out DIR` is the folder the release folder `DIR/<id>` is made in (it is
  created when it is missing). The id is the counter zero-padded to four
  digits, a hyphen and the first 7 digits of the commit, in lowercase.
  A release that exists already (any entry of that name) is refused and
  left as it is, and so is a counter below 1.
- `--commit` is the full commit, 7 to 64 lowercase hex digits (as the
  switch's `MANIFEST` check reads it). `--go-version` and `--built-on`
  (the class of the build host, never its name) are 1 to 128 bytes of
  letters, digits and `._:+-`, stricter than the switch, which takes any
  text, so that a value can never hold a line break, a comment mark or
  padding. `--package-snapshot` is as the switch reads it: 1 to 128 bytes
  of letters, digits and `._:-`. `--components static` writes the
  `components: static` line.
- `--bin FILE` (given once per file) is copied to `bin/<name of the file>`,
  mode 0755; the name is letters, digits and `._@+-`. A file built with the
  canary, owner-channel or dev launch build tag, one that holds the dev
  build's mark, and an executable whose Go build information cannot be read
  are refused before anything is written (`tagged-binary`, exit 1, nothing
  made; the detail names the tag, or says `mark` or `unreadable`).
  `ah-noaicheck` and
  `ah-switch` are required; add `ah-pkgstep` when the release's package
  snapshot may differ from the host's (a first switch always moves the host
  to the snapshot, so it needs it). With `--components static` the builder
  writes `bin/ah-pkgstep` itself, and refuses a `--bin` named `ah-pkgstep`
  (`static-package-step`, a usage error, exit 2, nothing made): a static
  release is this generated no-op and changes no package, so a release that
  must move the package snapshot is not static (build it without
  `--components static` and with its own step). The generated step is a
  POSIX `sh` script that checks the arguments the switch gives it
  (`--release DIR --from OLD --to NEW`, anything else exits 2 with a usage
  line), changes nothing and exits 0 only when `--from` is empty (a first
  switch) or equal to `--to` (it then prints `ah-pkgstep: static release,
  no package change`), so it is idempotent; any other `--from` is refused
  with exit 1 and one fixed line on its error output (a static release
  changes no package, so it cannot move the host to another snapshot).
  It is mode 0755 and listed in `SHA256SUMS`, with the same bytes in every
  build. A static release must therefore be built with the
  `--package-snapshot` the host has recorded (`package_snapshot` in
  `deploy.json`; any value on a first switch, when the host has no
  `current`): a fresh snapshot value for every build is refused. The switch
  refuses a static release at step 3 (see "Steps"), before the transaction
  begins and before the step runs, in three cases: the host's snapshot is
  known and not empty and is not the release's (`package-step-failed`,
  `build it with the host's --package-snapshot S and a higher counter`: the
  same id again is refused at import, `release-exists`, because the refused
  release stays imported, so the rebuilt release needs a higher counter
  too); the host's package state is unknown (a step of an earlier release
  did not finish: `package-state-unknown`); and the host has a `current` and
  no recorded snapshot (`deploy.json` missing, or written without one:
  `package-step-failed`, `a static release cannot establish one`). In none
  of them do `current`, the services, the inhibit or the host's snapshot
  change. A static release, whose generated step changes no package, never
  settles an unknown package state and never establishes a lost snapshot:
  that takes `ah-switch recover --package-state SNAPSHOT` (see "The journal
  and recover") or a switch to a release of the right snapshot that has a
  package step of its own. The generated step's own refusal of another
  `--from` is a second line: the switch never gives a static release's
  step any `--from` but an empty one (a first switch). In a release that
  is not static a `--bin` named `ah-pkgstep` is shipped as given, and one
  given none has none, so a switch that changes the snapshot refuses it
  (`package-step-missing`) as before.
- `--src` is the deployment source folder: its `etc/` is copied to
  `etc/` and its `share/` to `share/`, which must hold the four command
  lists and the lists of the no-AI check. Nothing else of it is copied (not
  `bootstrap/` or this file; `share/ah-fetch` and
  `share/ah-switch-boot.service` are in `share/`, so every release carries
  the pull helper and the boot unit). The files are copied as they
  are, but for one change: in every file under `etc/systemd` (units and
  drop-ins), each `{release}` becomes the release's own folder on the host,
  `/opt/authority-host/releases/<id>`, as `{release}` in the command lists
  becomes it when the switch runs them. A unit so runs the binary of its own
  release (`ExecStart={release}/bin/NAME`). It must: the switch runs the
  validators, `systemd-analyze verify` of each unit included, before it
  moves `current`, and `systemd-analyze verify` refuses a unit whose
  `ExecStart=` program is not there, which
  `/opt/authority-host/current/bin/NAME` is not on the first switch to a
  release that ships `NAME` (`current` is still the release before it).
  Such a file is read whole; one over 4 MiB is refused (`too-large`). The
  id is in the file, so the bytes are still the same for the same input. In
  those two folders every
  entry must be a folder or a regular file with a plain name (letters,
  digits and `._@+-`): a symbolic link, device, fifo or socket, or a name
  with a space, newline or backslash, refuses the build before anything is
  written.
- The folder holds `bin/`, `etc/`, `share/`, `MANIFEST` (the keys `id`,
  `counter` (no padding), `commit`, `built_on`, `go_version`,
  `package_snapshot` and, with `--components static`, `components: static`,
  in that order) and `SHA256SUMS`: lowercase hex, two spaces and the path,
  sorted by path as `LC_ALL=C sort` sorts (by byte), listing every file but
  `SHA256SUMS` itself and `SHA256SUMS.sig`, as "Layout" describes it.
  Folders are 0755 and files 0644, 0755 for `bin/*`, whatever the source's
  modes (no set-user-id, set-group-id or sticky bit carries over); there is
  no link, and no time, user or host name in any content, so two builds of
  the same input are byte-identical.
- It is made beside its place, as `DIR/.<id>.partial`, and renamed to
  `DIR/<id>` when whole; a failed build removes the partial folder, and a
  leftover one (a build killed half way) is refused by name until it is
  removed by hand. At most 20000 entries, 512 MiB a file and 2 GiB in all,
  the switch's own limits.
- It also writes the release archive `DIR/<id>.tar` beside the folder (made
  beside its place and renamed, as the folder is) and prints `archive <id>.tar
  (N bytes) sha256 HEX` (see "The release archive"). The archive is the one
  file a release travels in: a second builder of the same inputs must print the
  same digest. An existing `<id>.tar` is refused (`exists`) like an existing
  folder. The builder refuses a path of more than 255 bytes, a name of more than
  100 bytes, a folder deeper than 16 names and a folder of the source other than
  `bin`, `etc` and `share` that is empty (`bad-name`, `empty-folder`), so that
  what it writes is what `ah-switch stage` accepts.

Exit status: 0 ok, 1 refused, 2 usage (an argument that is wrong, with a
message that does not repeat it). A refusal prints
`FAIL: <code> <fixed reason>`, with, after a colon, the name of the file it
is about when that name is plain; it prints nothing from any file. The
signature (`SHA256SUMS.sig`) is made afterwards, by the owner, on the authority
host, with `ssh-keygen -Y sign` (`ah-fetch` runs it, see "Putting a release on
the host"); the builder never signs, and a release is never exported with a
signature.

### Checking a built release

```
ah-release check [--no-noaicheck] [--root DIR] [--require-policy] DIR/<id>
```

`check` reads a built folder back, and is the "coverage" the switch's lists
leave to the builder (see the lists under "Layout"): the switch checks that
the lists parse and that their programs are where they must be, never that
they cover what the release ships. Exit status: 0 ok (`ok: release <id>`),
1 a check failed, 2 usage. Each failure is one line,
`FAIL: <code> <fixed reason>`, with, after a colon, the one name it is
about when that name is plain; at most 50 lines are printed (the last says
how many more there are), and no line holds the content of a file. It
reads, never writes, and needs no root.

It checks, in this order, all of them (a pass is no finding):

1. **The folder.** Its name is `<counter>-<short commit>` and it is a real
   folder; it holds only folders and regular files with one link each and
   plain names, nested at most 16 deep and at most 20000 in all; nothing at
   its top but `MANIFEST`, `SHA256SUMS`, `SHA256SUMS.sig`, `bin`, `etc` and
   `share`; nothing writable by group or others and no set-user-id,
   set-group-id or sticky bit. Every file of `bin/` has an execute bit, and
   `bin/ah-noaicheck` and `bin/ah-switch` are there. No file of `bin/` was
   built with the canary, owner-channel or dev launch build tag, holds the
   dev build's mark, or is an executable whose Go build information cannot
   be read (`tagged-binary`; a finding here also keeps the shipped no-AI
   check from running).
2. **`SHA256SUMS`.** The switch's own parser reads it; every file but
   itself and `SHA256SUMS.sig` is listed and matches, none listed is
   missing, and the text is exactly what the builder writes (one line per
   file, sorted by path, two spaces, no `*`).
3. **`MANIFEST`.** The switch's own parser reads it, it describes the
   folder (id, counter, commit) and its `built_on` and `go_version` are
   what the builder writes.
4. **Component coverage** (the lists, the switch's parser reading them with
   `{release}` as the folder's path on the host):
   - `health.cmd` holds a command. `validators.list`, `reload.list` and
     `stop.list` do too, unless `MANIFEST` says `components: static`: then
     `stop.list` may be comments only, and the other two hold what the
     rules below ask for of what is shipped (nothing is asked of a
     release that ships no file in the family).
   - `validators.list` has, for every file shipped under `etc/caddy`,
     `etc/nftables` and `etc/systemd`, one validator that names it by its
     path, exactly once: `caddy validate --config {release}/PATH`,
     `nft -c -f {release}/PATH`, `systemd-analyze verify {release}/PATH`
     (options such as `--adapter caddyfile` may follow; a command that is
     none of these is allowed, and covers nothing). A file under a `*.d`
     folder of `etc/systemd` (a drop-in) is covered by the validator of its
     unit and needs none; a validator that names a path the release does
     not ship in that family is a finding too.
   - `reload.list` restarts or reloads what the release ships: for caddy
     (`etc/caddy`), `systemctl restart caddy` or `reload caddy`; for
     `etc/systemd`, `systemctl daemon-reload` and a `systemctl restart` of
     every service unit; for `etc/nftables`, `nft -f
     /opt/authority-host/current/etc/nftables/PATH` of a shipped rule
     file or `systemctl restart nftables`.
   - Every `{release}/PROGRAM` a list names is a file of the release with
     an execute bit.
   - No file under `etc/systemd` still holds `{release}` (`unit-placeholder`):
     the builder replaces it, so one left is a folder made or changed by
     hand, whose unit systemd would run with the words as they are.
   - Save units and drop-ins as UTF-8 without an initial byte-order mark.
     Write each release directive on one line. Both release checks report
     `unit-syntax` for a trailing backslash. The host environment scan reads
     continued directives in installed units, drop-ins and manager configuration.
     The witness egress check requires single-line settings.
     All these checks report `unit-syntax` for invalid UTF-8, a lone
     carriage return, or any control character except tab and line endings
     (LF or CRLF). They also refuse non-ASCII whitespace and the format
     characters U+200B–U+200F, U+2060 and U+FEFF anywhere, including in
     comments. Non-ASCII letters are allowed.
   - In every service and socket command, including pre-start, post-start,
     reload and stop commands, the executable word must literally name an
     executable file of this release’s `bin/` under the release path or
     `/opt/authority-host/current`. Use an unprefixed executable path, as in the seat, notifier and
     witness units. Both release checks report `decision-exec` for a systemd
     execution prefix (including `+`, `!`, `:`, `@` and `-`), a relative path,
     a path alias, or `$` or `%` expansion in the executable word.
   - A static release has no unit that starts a program: no file under
     `etc/systemd`, a drop-in included, with a `[Service]` section and an
     `ExecStart=` line. Any other release has at least one (a *decision
     service*), and for each: every `ExecStart=` runs a binary of the
     release, the release's own `/opt/authority-host/releases/<id>/bin/NAME`
     (what `{release}/bin/NAME` in the source becomes; see `--src` above for
     why) or `/opt/authority-host/current/bin/NAME`, with `bin/NAME` shipped
     and executable; `stop.list` has a `systemctl stop` of it; `reload.list`
     has a `systemctl restart` of it (a template unit `x@.service` is
     matched by any instance, `x@1`). No unit gates its start on
     `decisions.inhibit` (`ConditionPathExists=` and the like naming it): the
     contract under "The decision inhibit" is that a service starts while
     it is there and refuses every decision unless the file does not exist,
     by one lookup of that one file before each decision. The builder
     cannot see the application, so that is for the service's own tests;
     the package `internal/authorityhost/decisionguard` is that lookup as
     code: `Check(stateDir)` returns nil only when the state folder is a
     real folder (a link to one, a file or a missing folder is refused) and
     `decisions.inhibit` in it does not exist in any form, and otherwise an
     error whose code is `decision-guard-inhibited` (the file exists),
     `decision-guard-state-folder` (the folder is missing, a file or a
     link, or cannot be looked up) or `decision-guard-unreadable` (the
     lookup of the file failed for any other reason than "does not
     exist"). A service calls it before every decision, never caches the
     answer and refuses on any error. What the builder does check is that
     no unit file breaks the contract by a condition on `decisions.inhibit`.
5. **The no-AI check.** The release's own
   `bin/ah-noaicheck --phase pre --release DIR/<id>` runs as a child of its
   own process group (killed whole at the time limit) with the switch's
   environment (`PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C`), the
   folder `/` and no standard input, and must exit 0 within 60 seconds
   and print no line starting `HIT `; nothing it prints is shown, only
   `noaicheck-exit`, `noaicheck-hit`, `noaicheck-timeout` or
   `noaicheck-not-started`. It runs only when steps 1 to 4 found nothing:
   a checker whose hash does not match `SHA256SUMS`, with an unsafe mode or
   with a second link, or in a folder with any other finding, is not run.
   What runs is a private copy of the checker steps 1 and 2 verified: it is
   read through the folder `check` opened, not through its path again,
   hashed as it is copied and once more from the copy, into a new folder of
   mode 0700 in the temporary folder (`TMPDIR`, which must allow programs
   to run: on a mount with `noexec` the result is `noaicheck-not-started`;
   a relative `TMPDIR` is made absolute first), and
   removed afterwards. The copy is made, read again and removed through the
   descriptor of its folder and is started as the open file that was
   hashed (`/proc/self/fd/N`, so `/proc` must be mounted), not as a path:
   an account that can rename entries of the temporary folder or above it
   cannot make another program run in its place, and a copy that is not a
   regular file of the caller's that group and others cannot write is not
   run (`noaicheck-not-started`); the most it can do is leave the private
   folder behind, which `check` then cannot remove. A checker that
   changed since it was verified is not run (`noaicheck-changed`).
   `DIR/<id>` and `--root DIR` may be relative, and so may `TMPDIR`: all
   three are made absolute before the checker is started, which runs from
   the folder `/` and would otherwise read another tree (so a relative
   `--root` can never make the check pass over the wrong folder), and
   `/proc` must be mounted for the start. The checker itself reads the
   release's `etc/` and `share/` by that path while it runs, so a folder renamed or
   changed between the verification and that read is read as it is then:
   doing that takes write access to the release folder or to the folder
   that holds it, which `check` does not look at (keep both writable by
   you alone).
   `--root DIR` is given on to it (default: the
   host it runs on, so on a build host that has agent tools of its own it
   reports them: run `check` where the no-AI check is meant to pass, or
   give a `--root`); `--require-policy` is given on to it too, which
   turns an empty `units.allow` or `ports.allow` or a missing
   `share/nft.digest` into a hit (an empty `packages.allow` is not one):
   `units.allow`, `ports.allow` and `nft.digest` are filled from the host's
   baseline at deploy time, so it is for a release that has been filled
   (see "Filling the allowlists"). `--no-noaicheck` skips this step
   (for tests).

### Filling the allowlists

`share/units.allow`, `ports.allow` and `nft.digest` ship empty (or missing)
from this tree, so a release built from it fails its own no-AI check under
`--require-policy` until they hold the host's baseline.
`share/packages.allow` ships empty and stays so: it is not a policy the
check needs filled.
The owner collects the baseline **on the host**, from a host that is known to
be as it should be (everything listed becomes allowed, so read each list
before it is used), and `ah-release baseline` makes a filled copy of this
tree from the three files:

```
ah-release baseline --src deploy/authority-host --units FILE --ports FILE [--packages FILE] --nft FILE [--out DIR] [--stamp TEXT] [--require-default-deny]
```

`--packages` is optional: the package allowlist is empty by rule, and left
out the source's own, empty, `share/packages.allow` is kept. A `--packages`
file (the output of `pacman -Qq`) with no entry is accepted too and writes an
empty list; with entries it fills the list, for an owner who chooses to.

The collection, as root where the command needs it (the files are plain text,
copied to the build host by any way the owner trusts):

- **Units.** The source is the no-AI check's own view, not
  `systemctl list-unit-files --state=enabled` (that lists unit files, not the
  links of the `*.wants`, `*.requires` and `*.upholds` folders of every manager,
  home and runtime folder the check reads, so it can miss a unit the check
  reports and name one it never sees). Run the check once, with the
  allowlists still empty, from the release built from the unfilled tree, and
  take the `HIT unit` names. No switch has imported and verified that
  release yet, so RELEASE is a root-owned copy you verify first, never a
  folder an AI host or another account wrote: after the bootstrap (DEPLOY.md
  step 2, which comes first because `ah-switch stage` needs the installed
  switch and its state folder), fetch the unfilled release's archive with
  the helper, never with your own `sftp`:

  ```
  sudo ah-fetch --fetch-only ID
  ```

  It is the same fetch as a pull's (the fetch unit, its own check of its
  sandbox, and the gate opened only after `ah-switch netproof` proves the
  address filters), and it stops there: it keeps root's copy as
  `/var/lib/ah-fetch/ID.tar`, root's alone, prints `fetched:
  /var/lib/ah-fetch/ID.tar (root's alone) sha256 FETCHED_HEX`, and stages,
  signs and switches nothing. As root, run `ah-switch stage ID --from
  /var/lib/ah-fetch/ID.tar --second-builder-digest HEX`, `HEX` typed from
  the second builder's own output: the archive's SHA-256 that an independent
  rebuild of the tag printed, never a digest the AI host sent, and never
  copied from `FETCHED_HEX`, the digest of the archive the helper fetched.
  The two are compared, never copied one into the other: the stage
  compares `HEX` with the archive it read and refuses a different one
  (`builder-digest-mismatch`); on a host with no live release, as before the
  first pull, it refuses a release without it
  (`first-release-needs-builder`), and on a host with one it refuses every
  change but the fixed ones without it (`compare-failed`).
  RELEASE is the stage folder it names, a copy
  made and checked by the switch's own import (the stage records nothing, so
  the unfilled release's counter is not spent, but it must pass the stage's
  counter rule). Compare `sha256sum RELEASE/SHA256SUMS` with the
  hash of `SHA256SUMS` you took from the build host by hand, and then, in
  RELEASE, `sha256sum -c SHA256SUMS` must pass, `find . ! -type d ! -type f`
  must print nothing, and `find . -type f ! -name SHA256SUMS ! -name
  SHA256SUMS.sig | wc -l` must equal `wc -l < SHA256SUMS`. The checker
  runs as root, so it runs only after your signature verifies, as for a
  pull: sign the stage's `SHA256SUMS` with your release key (the passphrase
  is your consent to running this copy's programs) and verify that
  signature against the installed signers file, as `release-signer` in the
  namespace `authority-host-release`:

  ```
  ssh-keygen -Y sign -f /root/ataniq-signing/owner_ed25519 -n authority-host-release RELEASE/SHA256SUMS
  ssh-keygen -Y verify -f /etc/authority-host/allowed_signers -I release-signer -n authority-host-release -s RELEASE/SHA256SUMS.sig < RELEASE/SHA256SUMS
  ```

  The verify must say `Good "authority-host-release" signature for
  release-signer`. If it does not, stop: run nothing of RELEASE, and remove
  the stage with `ah-fetch --drop ID`. Only then run the checker from that
  same root-owned stage, RELEASE, never from another copy:

  ```
  sudo RELEASE/bin/ah-noaicheck --phase pre --require-policy \
    | sed -n 's/^HIT unit //p' | sed 's|.*/||' | sort -u > units.txt
  ```

  Each `HIT unit` line ends in the path of the enabled link
  (`/etc/systemd/system/multi-user.target.wants/sshd.service`); the name is
  the last part. Every other line it prints (a `HIT` of another kind, such as
  an agent tool, or `HIT incomplete`) is a finding to fix, never to put in a
  list. A template (`getty@.service`) may be written in place of an instance.
  Once `units.txt` is written, drop the signed stage and its archive, `sudo
  ah-fetch --drop ID`: the stage is not a release, nothing is to switch to
  it, and a signed copy of the unfilled release should not stay on the host.
- **Ports.** `ss -H -ltn | awk '{n=split($4,a,":"); print a[n]}' | sort -un > ports.txt`:
  the local port of each listening TCP socket, one decimal number per line.
  When the baseline is taken with Caddy stopped (as on a fresh host, before
  the first switch), that file lacks the front end's port: add the intended
  listener, port 80 for the shipped Caddyfile (or the ports your own
  Caddyfile serves), before `baseline` runs, or the switch's check after the
  reload reports it.
- **Packages.** Not collected: the list stays empty. (`--packages FILE`, the
  output of `pacman -Qq`, still fills it for an owner who chooses to.)
- **Firewall.** `sudo nft list ruleset > nft.txt`.

`baseline` reads each file whole, refusing one that is not a regular file (a
link, fifo, device or folder), that is over 2 MiB, or whose line is not a
valid entry of its list: a unit name is letters, digits and `:_.@-` with a
unit type as its suffix, a port is 1 to 65535 without leading zeros, a
package name is letters, digits and `@._+-` (a line with a version, a
repository or a second word is refused), and no line is over 4 KiB or holds
a control byte, a tab or a non-ASCII byte. Blank lines and lines starting
with `#` are left out; a duplicate is dropped without a word; an input that
leaves nothing is refused (`input-empty`), except the package list, which
may be empty, and the listing of `nft` too when nothing but blank lines is
in it. The entries are written sorted (ports by
number). `nft.digest` is the digest `ah-noaicheck nft-digest nft.txt`
prints: the same function, so the counters and expiries of a listing do not
change it.

The digest pins the ruleset as it is: it proves later that the rules did not
change, not that they were right. The firewall is the owner's, so `baseline`
enrolls any listing, but it reads the one it hashes for a default deny: for
each of the hooks `input`, `output` and `forward`, a base chain of type
`filter` of that hook (a chain whose `type filter hook HOOK ...; policy
drop;` line stands in it) with `policy drop`, in a table that is not
`dormant` (its `flags` line, comma-separated, does not name `dormant`), of
family `inet` or of both `ip` and `ip6`, so that IPv4 and IPv6 are both
covered. A chain of another type does not count: a `nat` chain sees only the
first packet of a connection, and a `route` chain (hook `output`) is not
counted either, so a ruleset that drops by default only in one is reported.
An unquoted `#` starts a comment, which is not read. Of the rules it reads
only the first rule of such a chain: one that accepts every packet (`accept`
alone, with at most a counter, plain or named (`counter name "x"`), and a
comment) makes the chain not count. No
other rule is read, so a chain whose rules accept everything in another way
(a later unconditional `accept`, a `jump` or `goto` to a chain that accepts
everything, an accept behind a match every packet meets) still counts: the
check says that each hook has a base chain whose policy is drop, not that
its rules drop anything. For each hook without one it prints, before its
result line,

```
WARNING: no-default-deny HOOK: the enrolled nft ruleset has no base chain of hook HOOK with policy drop for IPv4 and IPv6; nft.digest pins it as it is
```

and writes the same words, as a `# ` comment, into the header of
`share/nft.digest`, so that whoever reads the release later sees that its
digest was enrolled over a ruleset without that policy. A listing it cannot
read in that shape, or that ends inside a block (a listing cut short), counts
as having no default deny, so of the policies the
warning may be one too many, never one too few; of the rules, as above, it
can say nothing, so read them yourself before the baseline is enrolled.
`--require-default-deny` turns any of these into a refusal (`FAIL:
no-default-deny ...`, exit 1, after the warnings) and writes nothing; use it
once the host's rules are final.

The result is a new folder, `--out` (it must not exist, and may not be or lie
in `--src`; it is made beside its place and renamed into it) or, without
`--out`, a new folder of the temporary folder; it holds the `etc/` and
`share/` of `--src` with the three files replaced (four when `--packages` is
given), and is given to
`ah-release build --src`. Nothing is written into `--src`. Each file starts
with a header that says what it was taken from (the check's `HIT unit` lines,
`ss -H -ltn`, `nft list ruleset`, and `pacman -Qq` when `--packages` is given) and, with `--stamp TEXT` (1 to
128 bytes of letters, digits, spaces and `._:+-`, a date for instance), when;
the headers hold no host name and no time of the builder's own, so the same
inputs make the same bytes. Exit status: 0 ok (`filled baseline in <folder>`,
after any `WARNING` line), 1 refused (`FAIL: <code> <fixed reason>` with the input's name, and for a bad
line its number, never its text), 2 usage. A built release is then checked
with `ah-release check --require-policy` where the no-AI check is meant to
pass.

### The source tree of the first release

The first release is static (`--components static`): it runs no decision
service, only the static status page, so its source tree is the front end
and its lists.

- `etc/caddy/Caddyfile`: Caddy with `admin off` and `auto_https off`
  (no certificate handling, and no admin endpoint to reach), server timeouts of 10 s for the header and
  for the body, 30 s for a write and 60 s idle; one site, `:80`, that sends
  `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
  `X-Frame-Options: DENY`, a `Content-Security-Policy` that allows
  nothing but styles from the site itself (`default-src 'none'; style-src
  'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`) and
  `Cache-Control: no-store`, drops the `Server` header, answers `/healthz`
  with `ok` and serves everything else from `/srv/authority/public`.
- `share/validators.list`: `caddy validate --config
  {release}/etc/caddy/Caddyfile --adapter caddyfile`.
- `share/reload.list`: `systemctl restart caddy`. With the admin endpoint
  off Caddy cannot be reloaded (`systemctl reload caddy` asks that endpoint),
  so it is restarted; the comment in the file says so.
- `share/health.cmd`: `curl -fsS --max-time 5 http://127.0.0.1/healthz`.
- `share/stop.list`: comments only, which is what `components: static`
  allows.
- `share/ai-names.list`, `forbidden-packages.list`, `packages.allow`,
  `ports.allow` and `units.allow` are the no-AI check's lists, as before;
  `units.allow` and `ports.allow` are filled from the host's baseline at
  deploy time, with `ah-release baseline` (see "Filling the allowlists");
  `packages.allow` stays empty by rule.

`ah-release build --src deploy/authority-host --components static ...`
followed by `ah-release check` passes on this tree; a test builds it with
stand-in binaries and checks it, and the switch's own dry run accepts the
result. The validators (`caddy validate`) are not run by the tests: they
need Caddy, which is not a developer prerequisite; the switch runs them
on the host.

The seat app's release is made from this tree with the seat's part laid
over it; see "The seat app".

## The seat app

`ataniq-seat` (command `cmd/ataniq-seat`) is the page the owner's phone
uses: pairing, login, the cards and the decisions, relayed to the daemon
on each AI host through its seat gate. On the authority host the seat runs
as its own user, `seat`, behind Caddy on a Unix socket. Its only network
destinations are the configured gates. Seat notices are off while the
seat serves more than one gate. With the single `--gate` form, the seat
can send a count of waiting cards to a separate notifier over a local
Unix socket. See [The notifier](#the-notifier).

### What it ships

The seat's part of the release source is `seat/`, laid over this folder:
it holds only `etc/` and `share/`, and replaces the four command lists and
the Caddyfile of this folder and adds the unit. The no-AI check's lists
(`ai-names.list`, `forbidden-packages.list` and the allowlists) are this
folder's alone.

- `etc/systemd/system/ataniq-seat.service`: the service. It runs
  `{release}/bin/ataniq-seat` (the release's own binary; see "The release
  builder", `--src`) as user and group `seat`, with
  `--origin-file /etc/authority-host/seat/origin`,
  `--socket /run/seat/http.sock --socket-mode 0660`,
  `--client-addr-header X-Seat-Client-Addr`,
  `--identity /var/lib/seat/identity` and
  `--decision-guard /var/lib/authority-host`. systemd expands
  `$SEAT_GATE_ARGS` from the owner's `/etc/authority-host/seat/seat.env`
  into separate arguments, one `--gate-entry NAME,ADDR:PORT,PIN_FILE`
  pair per gate. Leave `SEAT_NOTIFY_ARGS` empty or absent with entries.
  `RuntimeDirectory=seat`
  makes `/run/seat` (`seat:seat`, 0750) for the socket, and
  `StateDirectory=seat` makes `/var/lib/seat` (0700) for the seat's gate
  key. The network: `IPAddressDeny=any` (the owner's drop-in allows the
  gates' addresses, below), `SocketBindDeny=any` (no listener on any
  address) and `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`. The
  hardening is that of the design: `NoNewPrivileges`, an empty capability
  set, `ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`,
  `PrivateDevices`, `ProtectProc=invisible`, `ProcSubset=pid`, the
  kernel, clock, host name and control group protections,
  `RestrictNamespaces`, `RestrictRealtime`, `RestrictSUIDSGID`,
  `LockPersonality`, `MemoryDenyWriteExecute`, `RemoveIPC`, a private
  keyring, `SystemCallArchitectures=native`,
  `SystemCallFilter=@system-service ~@privileged @resources` (a filtered
  call fails with `EPERM`), `UMask=0077`, `MemoryMax=256M` and
  `TasksMax=64`. It has no `[Install]` section and is never enabled: only
  the release's `reload.list` starts it, after the switch, or `ah-switch
  boot`, wrote the decision inhibit (see "Boot requalification": no
  `.wants` link, socket, timer or path starts a decision-capable service,
  and none is ordered after the boot unit). It carries no condition on
  `decisions.inhibit`: it starts while the inhibit is there.
- `etc/caddy/Caddyfile`: this folder's Caddyfile, its `:80` status site
  unchanged, with the snippet `(seat)` and, at its end,
  `import /etc/authority-host/seat/site.caddy`, the owner's site file
  (below). The snippet is the design's proxy rules:
  - `reverse_proxy unix//run/seat/http.sock`, with
    `header_up Host {hostport}`: the app gets the Host the phone asked for,
    and checks it against its origin;
  - `Origin` and `Sec-Fetch-Site` go on as they came: nothing sets or
    removes them, and the app checks both on every POST;
  - `header_up X-Seat-Client-Addr {client_ip}`: the client's address, set
    on every request, so a value the client sent is never passed on
    (`--client-addr-header` names it for the app's per-source limits; this
    holds only while port 80 is reachable from the front proxy alone, see
    setup step 6). The
    global options trust the proxies of the private ranges
    (`trusted_proxies static private_ranges`) and take the rightmost
    address of `X-Forwarded-For` that is not one of them
    (`trusted_proxies_strict`), or the peer's address;
  - nothing is cached: the app sends `Cache-Control: no-store`, the
    snippet sets it again on the way out (`header_down`) and drops
    `Server`, and Caddy has no cache;
  - `request_body` at most 64 KB (the app's own bound is 8 KiB).
- `share/validators.list`: `caddy validate` of the Caddyfile,
  `systemd-analyze verify {release}/etc/systemd/system/ataniq-seat.service`
  and `test -L /etc/systemd/system/ataniq-seat.service`, which refuses the
  switch before anything changes when the owner's link of the unit (setup
  step 5, below) is missing; a link that dangles passes, as it must before
  the first switch. (`systemd-analyze verify` reads the release's own path,
  so it passes without the link and the reload would fail to restart the seat
  after `current` moved.)
- `share/reload.list`: `systemctl daemon-reload`,
  `systemctl restart ataniq-seat.service`, `systemctl restart caddy`.
- `share/health.cmd`: the front end's `/healthz`, and the seat's own over
  its socket,
  `curl -fsS --max-time 5 --unix-socket /run/seat/http.sock http://localhost/healthz`.
- `share/stop.list`: `systemctl stop ataniq-seat.service`.

`ataniq-seat` listens on no TCP port, so `ports.allow` does not change,
and since its unit is never enabled `units.allow` does not either.

### The decision guard

The seat follows the contract of "The decision inhibit": before it relays
a decision's challenge or a decision to the gate, every time, it asks
`decisionguard.Check("/var/lib/authority-host")`. While
`decisions.inhibit` is there in any form, or the folder or the file
cannot be looked up (the folder missing, a link, not open to `seat`),
nothing is relayed and the phone shows "Decisions are paused on this
host. Nothing was sent." under the code `decisions_inhibited`; the card
stays as it was, and the owner taps again once decisions are taken again.
The card page asks the guard too, read-only and without a log line: while
decisions are refused a pending card shows "Decisions are paused on this
host." and no Approve or Deny form, so no tap is invited; the card stays
readable. Each refusal is logged with the guard's code (`ataniq-seat: a decision was
refused, decisions are paused on this host: decision-guard-inhibited`).
Pairing, login and the reading of cards decide nothing and go on. The
unit's `ProtectSystem=strict` leaves `/var/lib/authority-host` readable,
which is all the guard needs (the bootstrap makes it 0755).

### Making the seat's release

From the repository root on the development host (a folder of your own
in place of `SRC`):

```
mkdir SRC
cp -R deploy/authority-host/etc deploy/authority-host/share SRC/
cp -R deploy/authority-host/seat/. SRC/
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat ./cmd/ataniq-seat
ldd build/authority-host/ataniq-seat      # "not a dynamic executable"
```

Fill the allowlists of `SRC` as "Filling the allowlists" says
(`ah-release baseline --src SRC ... --out FILLED`), then build it
without `--components static` (a release with a decision service is not
static) and check it:

```
ah-release build --out DIR --counter N --commit SHA --go-version V --built-on CLASS --package-snapshot S \
  --bin build/authority-host/ah-switch --bin build/authority-host/ah-noaicheck --bin build/authority-host/ataniq-seat \
  --src FILLED
ah-release check --no-noaicheck DIR/ID
```

`S` is the snapshot the host records (`package_snapshot` in `deploy.json`,
shown by `ah-switch status`): the release then changes no package and
needs no `bin/ah-pkgstep`. A release that is not static gets no
generated step, so a snapshot other than the host's is refused by the
switch at step 3 (`package-step-missing`) unless the release carries a
package step of its own. A test builds this release from the two trees
with stand-in binaries, checks it, and has the switch's dry run accept it;
another reads the unit and the Caddyfile as the no-AI check reads a
release. Neither runs `caddy validate`, `systemd-analyze verify` or
`systemd-analyze security`: the switch runs the validators on the host.

### Setting the host up for it, once, by hand

The owner does these on the host, as root, before the first switch to the
seat's release, with the real values in place of the placeholders
(`seat.example`, `203.0.113.20`, `GATEPORT`). None of them is in the
release or in this repository.

1. The user, and Caddy's way to the socket: `useradd --system --no-create-home --shell /usr/bin/nologin seat`,
   then `usermod -aG seat caddy` (Caddy reaches `/run/seat/http.sock`,
   `seat:seat` 0660 in a 0750 folder, as a member of the group; the group
   gives it nothing else, as the seat's files are 0600 and its state
   folder 0700). Caddy reads its groups when it starts: the switch's
   reload restarts it. Also make the notifier's group now,
   `groupadd --system seat-notify`: the seat's unit names it as a
   supplementary group (how the seat reaches the notifier's socket, see "The
   notifier"), and a unit that names a group the host does not know does not
   start, so the group must exist before the first switch to a seat release,
   with or without the notifier.
2. The owner's files, in a new folder `/etc/authority-host/seat`
   (root-owned, 0755), each root-owned, mode 0644 and not writable by
   group or others:
   - `origin`: `https://seat.example`, the seat's origin (the name the
     phone uses, served on 443 by the proxy in front);
   - `gate.pin` holds the gate key's fingerprint, carried from the AI host.
     Give each additional gate its own pin file.
   - For `seat.env` (mode 0600), start from [seat.env.example](seat.env.example).
     On upgrade, put the address from the old `SEAT_GATE` and the existing
     pin file in one named entry before switching releases:
     ```ini
     SEAT_GATE_ARGS="--gate-entry first,203.0.113.20:GATEPORT,/etc/authority-host/seat/gate.pin"
     ```
     To serve another gate, append a space and another
     `--gate-entry NAME,ADDR:PORT,PIN_FILE` inside the same quotes. Use a
     unique gate name, a literal IP address (the seat reaches no resolver)
     and the absolute path of that gate's pin file. Clear any existing
     `SEAT_NOTIFY_ARGS` when using entries, even with just one entry.
     Keep the old `SEAT_GATE` value if you need to roll back to an older unit.
   - `site.caddy`: the seat's site,
     ```
     http://seat.example {
     	import seat
     }
     ```
3. The gate's address for the unit, in a drop-in of its own,
   `/etc/systemd/system/ataniq-seat.service.d/gate.conf`:
   ```
   [Service]
   IPAddressAllow=203.0.113.20
   ```
   Add one `IPAddressAllow=` line per gate address. In the host firewall
   allow the `seat` user to reach only the gate port on each address,
   for example with nftables output rules on `meta skuid`.
4. The seat's gate key, before the first switch: as root,
   `install -d -o seat -g seat -m 0700 /var/lib/seat`, then run the
   release's `ataniq-seat gate-init --identity /var/lib/seat/identity` from
   a root-owned copy of the release you verified, as "Filling the
   allowlists" verifies one (`RELEASE/bin/ataniq-seat`, never a file of an
   archive or of the fetch folder), then `chown -R seat:seat /var/lib/seat/identity`. It
   prints the key's fingerprint, which you carry to each gate's pin list on
   its AI host. Without the key the seat does not start, and the switch's
   health check fails.
5. The unit's link, which `daemon-reload` follows into `current`:
   `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat.service /etc/systemd/system/ataniq-seat.service`.
   It dangles until `current` is the seat's release, and systemd passes
   over it meanwhile.
6. The host firewall admits TCP port 80 from the front proxy's address
   and from nothing else (the owner's own rule, for example an input rule
   on `ip saddr` and `tcp dport 80`; the firewall is the owner's, and
   the baseline pins what it is). The Caddyfile trusts every private
   address as a proxy (`trusted_proxies static private_ranges`), so a
   client in a private range that reaches port 80 itself sends its own
   `X-Forwarded-For`, and Caddy takes it as the client's address: the
   client picks the address the seat's per-source limits count (5 pairing
   tries and 10 login challenges in 15 minutes) and escapes them. The
   limits for all sources together (6 pairings in 11 minutes, 8 login
   challenges a minute) still hold. "A value the client sent is never
   passed on" above is true only while port 80 is reachable from the front
   proxy alone. The shipped Caddyfile cannot be told that address from the
   owner's `site.caddy`: the trusted proxies are a global option, which
   must be in the options block at the top of the Caddyfile, before the
   import.

7. The proxy in front of this host must let `/api/watch` through. The
   phone's pages hold a request to it open for up to 25 seconds (the seat
   answers when something changes, or when the 25 seconds are up), so the
   front proxy's read timeout must be longer than 30 seconds, and its
   buffering must be off for that path: a proxy that buffers the answer,
   or that gives up on a request after 30 seconds, turns every poll into an
   error and the page into "Not live". For example, with nginx in front,
   in the location that serves the seat's name:
   ```
   location /api/watch {
   	proxy_pass http://AUTHORITY_HOST;
   	proxy_read_timeout 60s;
   	proxy_buffering off;
   }
   ```
   (`AUTHORITY_HOST` stands for this host's address; another proxy has its
   own settings for the same two things, and a CDN or a cloud proxy in front
   of that has a limit of its own, which must also be above 30 seconds.)
   This host's Caddy needs nothing: its write timeout is 30 seconds, above
   the hold, and so is the seat's own server's.

Without `seat.env` a stage fails, and the switch stops at step 1 before
anything changes: the unit environment check names the file
(`unit-env-missing`). Without `site.caddy` the validator `caddy validate`
fails at step 5, before anything changes, and so does `test -L` without the
unit's link of step 5. The no-AI check reads
`seat.env` as any environment file of a unit: a variable named like a
provider key in it is a hit. It reads `site.caddy` too, as the file the
release's Caddyfile imports (see "What it detects"): a provider-key
placeholder in it, or a `reverse_proxy` to anything but this host, is a hit,
and without it the check says `HIT incomplete caddy-import
/etc/authority-host/seat/site.caddy` at step 4, before the validator runs.
Keep `site.caddy` to the site address and `import seat`: the check reads it
at every switch, but Caddy reads it again at every restart, a boot
included, so a change made after the switch is not checked until the next
one.

### Upgrading from `SEAT_GATE`

The seat's unit took `$SEAT_GATE` before 0.0.14 and takes `$SEAT_GATE_ARGS`
since. On a host whose `seat.env` has only the old line, add this one, with the
address and port of the old `SEAT_GATE` and the pin file the seat already
uses, before the switch (keep the old line for a rollback to an older unit):

```ini
SEAT_GATE_ARGS="--gate ADDR:PORT --gate-pin-file /etc/authority-host/seat/gate.pin"
```

The single `--gate` form keeps the notices a notifier sends (keep the
`SEAT_NOTIFY_ARGS` line). For named gates, which turn the notices off,
use `SEAT_GATE_ARGS="--gate-entry NAME,ADDR:PORT,PIN_FILE"` and leave
`SEAT_NOTIFY_ARGS` empty or absent. Without the line the new seat starts
with no gate and exits at once; a switch with the unit environment check
(step 1 of "Steps") refuses before it stops anything, and a switch without
it stops the services first and then fails its health check. The order and
the failure row are in [DEPLOY.md](DEPLOY.md#upgrading-a-seat-that-has-seat_gate-releases-built-from-0014-on).

### Enabling it

There is nothing to enable: a switch to the seat's release (a pull,
`ah-fetch --second-builder-digest HEX ID`, as in [DEPLOY.md](DEPLOY.md)) verifies
it, runs its validators, moves `current`, and its reload list restarts the
seat and Caddy while decisions are inhibited; the health check needs both
the front end and the seat on its socket, and the inhibit goes only when
the release passed its checks. At every boot, `ah-switch boot` runs the
same reload list. Check it with `ah-switch status`,
`systemctl status ataniq-seat.service` and
`curl -fsS --unix-socket /run/seat/http.sock http://localhost/healthz`.

### How the switch stops it

The release's own `stop.list` stops it (`systemctl stop
ataniq-seat.service`): for the release a switch goes back from, and when
no healthy release is left. The host's own `/etc/authority-host/stop.list`
must stop every decision service of any release, so once the first switch
to the seat's release ended `ok`, replace its line `/usr/bin/true` with
`systemctl stop ataniq-seat.service`. Use a separate stop command for each unit. After a stop reports exit 5,
the switch still checks the canonical service names with systemd. While the seat is stopped, decisions are not made at all;
the static status page stays.

### Rollback

`ah-switch --rollback-to previous` goes back as for any release: the seat
release's `stop.list` stops the seat, `current` goes back, and the earlier
release's reload list runs. Back to another seat release, that restarts
the seat from that release's binary. Back to the first (static) release,
the seat stays stopped and the unit's link dangles. Its stop command can stay
in the host list across rollbacks and retries. The seat's state is
its key, in `/var/lib/seat`, which no switch touches; sessions are in
memory and end with the process.

## The notifier

`ataniq-seat-notify` (command `cmd/ataniq-seat-notify`) is the unit that
sends the owner's phone the notice "cards are waiting". The seat app tells
it one integer over a local Unix socket, how many cards wait, and it sends
a Web Push message to the phone's subscription, through Apple's push
service. It holds the push key and the subscriptions and is the only unit
of the host that talks to a push service. It is a separate unit so that the
seat, which holds the session of the phone and relays the decisions, keeps
no way out to the network but the gate: a notice never decides, and what
the notifier reaches does not widen what the seat reaches.

The owner approved outbound access to Apple's push service for this unit,
and for nothing else. In the seat-and-notifier release this adds one
outbound path alongside the gate's. The unit's `IPAddressDeny=any` stays, and the owner's drop-in
(setup step 4) allows the resolver and the push service's range and no
other address. The host's firewall keeps it to TCP port 443 there (the
owner's rule, below).

It runs on the authority host, never on an AI host, and it is not an AI
tool or a credential of a provider: it is a Go program of the standard
library that posts an encrypted `{"n":N}` to a URL. Its key is a signing
key for the push service; it is no key of any model's provider.

### What it ships

The notifier's part of the release source is `notify/`, laid over this
folder and then over the seat's part (`seat/`): it holds only `etc/` and
`share/`, and adds the unit and replaces three of the seat's lists. It is
not usable without the seat's part, since its lists are the seat's with
the notifier's lines added (a test holds them to that). The Caddyfile, the
health commands and the no-AI check's lists are the seat's
and this folder's.

- `etc/systemd/system/ataniq-seat-notify.service`: the service. It runs
  `{release}/bin/ataniq-seat-notify run` (the release's own binary) as user
  `seat-notify` and group `seat-notify` (a group of its own: the notifier is
  in no group of the seat's, so it cannot reach the seat's socket in
  `/run/seat`), with
  `--socket /run/seat-notify/notify.sock`, `--seat-user seat`,
  `--vapid-key /var/lib/seat-notify/vapid.pem`,
  `--subscriptions /var/lib/seat-notify/subscriptions.json`,
  `--vapid-subject ${NOTIFY_SUBJECT}`, from the owner's
  `EnvironmentFile=/etc/authority-host/seat-notify/seat-notify.env`, and
  `--witness-notices on` (the witness's account is the command's constant,
  so no `Exec` line of the unit names it; below). The
  push host is the command's default, exactly `web.push.apple.com`, and the
  TTL its default, one hour. `RuntimeDirectory=seat-notify` makes
  `/run/seat-notify` (`seat-notify:seat-notify`, 0750), where the unit makes
  its socket with mode 0660 and group `seat-notify` (the unit's group), so
  that the seat's user reaches it as a member of that group: the seat's unit
  names `SupplementaryGroups=seat-notify`; `StateDirectory=seat-notify` makes
  `/var/lib/seat-notify` (0700) for the key and the subscriptions. The
  network: `IPAddressDeny=any` and no `IPAddressAllow=` in the file (the
  owner's drop-in allows the resolver and the push range, below),
  `SocketBindDeny=any` (no listener on any address) and
  `RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6`. The hardening and the
  `SystemCallFilter=@system-service ~@privileged @resources` are the seat's
  (a test holds every key the two units share to the same value, but the
  user, the groups, the folders, the sizes and the network, which differ on
  purpose; another holds that the notifier names no group `seat` and the
  seat's unit names `seat-notify` as its one supplementary group), with
  `MemoryMax=128M` and `TasksMax=32`. It has no `[Install]` section and is
  never enabled: only the release's `reload.list` starts it.
- `share/validators.list`: the seat's list with
  `systemd-analyze verify {release}/etc/systemd/system/ataniq-seat-notify.service`
  and `test -L /etc/systemd/system/ataniq-seat-notify.service` added (the
  owner's link of the unit, setup step 5, as for the seat's).
- `share/reload.list`: the seat's list with
  `systemctl restart ataniq-seat-notify.service` added before the seat's own
  restart, so the notifier's socket is there when the seat starts.

- `share/stop.list` stops both the seat and the notifier. The release
  checker requires a stop for each shipped service. The notifier alone
  still cannot satisfy a release's requirement for a decision service.

`units.allow` and `ports.allow` are not changed either: the unit is never
enabled, and it listens on no TCP port. The seat accepts `--notify-socket`
only with the single `--gate` form. A gate directory, including a directory
with one entry, has no notices. For single-gate notices use setup step 6.

The no-AI check reads the notifier's unit and its environment file as it
reads the seat's, and the binary's name is looked up with the others: a
variable like a provider key in `seat-notify.env` is a hit, a missing file is
`HIT incomplete env-file /etc/authority-host/seat-notify/seat-notify.env`.
The VAPID subject and the key are the owner's, on the host: no release holds
either.

### What it does

- Only the user `--seat-user` (the seat's) is served the seat's operations
  on the socket: the command looks the name up once at its start (it
  refuses to start when the host does not know it) and the kernel's peer
  credentials decide for each connection, not the socket's mode. A
  connection of any other user but the witness's (below) is closed unread.
  One request and one answer per connection, 2 seconds at most, except
  `notify` and `witness`, which send their pushes before they answer and
  have 15 seconds (the request is still read within the 2).
- `info` answers the VAPID public key (what the phone subscribes with) and
  how many subscriptions it holds. `subscribe` keeps a subscription (at
  most 4; the same endpoint again replaces its keys; an endpoint that is not
  https on port 443 of a host `--push-hosts` allows is refused, and so is a
  fifth subscription). `unsubscribe` drops one by the hash of its endpoint.
  They are kept in `/var/lib/seat-notify/subscriptions.json`, mode 0600,
  read strictly (a file that is not exactly what the command writes stops
  its start; nothing is repaired) and written atomically (a new file, synced
  and renamed, then the folder synced).
- `notify N` sends, to each subscription in turn, the message `{"n":N}` and
  nothing else, encrypted for that subscription, with the topic `waiting`
  (a notice not yet delivered is replaced by the next), urgency `normal` and
  a TTL of one hour. A subscription the push service says is gone (404 or
  410) is dropped; one that failed otherwise is kept. One push is
  given 5 seconds and the whole notify 12, inside the connection's 15 (the
  seat's own bound on the call is 20), so up to four subscriptions fit when the
  push service answers in the usual time; a slow push service may leave later
  subscriptions for the seat's next try. At most 30 pushes are made in any
  hour, all subscriptions together, whatever the seat asks: past that the
  answer is `rate_limited` and nothing is sent.
- The only host it posts to is `web.push.apple.com`: no other name, no
  wildcard, no subdomain, no IP address, no redirect followed, no proxy from
  the environment. The command takes another list in `--push-hosts`; the
  unit does not pass it.
- It logs fixed lines with counts (`notify: 2 of 2 pushes accepted, ...`)
  to the journal, and never an endpoint, a key or the subject.
- With `--witness-notices on` (the default is `off`) the witness's account,
  `ataniq-witness`, is served too, for the witness operation only: the
  account's name is a constant of the command, never a flag value (no unit
  but the witness's may name it in an `Exec` line), looked up once at the
  start. The operations are split by peer: the seat's user may make `info`,
  `notify`, `subscribe` and `unsubscribe` and never a witness notice; the
  witness's user may make only `witness`, and so cannot read the key,
  change a subscription or send a card count; any other user is closed
  unread. A host without that account (a release without the witness's
  part) serves the seat alone and logs
  `witness notices off: the witness user is not a user of this host`; an
  account whose id is the seat user's stops the start. A witness notice of
  a kind (`test`, `reclaim`, `reclaim-resumed`, `claim-after-yield` or
  `hold`) sends `{"w":"KIND"}` and nothing else to each subscription, with
  the topic `witness-KIND`, urgency `high` (`normal` for `test`) and a TTL
  of 24 hours, in the same turn as a `notify` (one sending at a time) and
  within its own bound of 12 pushes in any hour, apart from the seat's 30,
  so that neither can spend the other's. Its log line is
  `witness notice KIND: S of N pushes accepted, ...`. `send-test` is still
  the seat user's test, of a card count.

### Making the release with it

From the repository root on the development host:

```
mkdir SRC
cp -R deploy/authority-host/etc deploy/authority-host/share SRC/
cp -R deploy/authority-host/seat/. SRC/
cp -R deploy/authority-host/notify/. SRC/
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat ./cmd/ataniq-seat
CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o build/authority-host/ataniq-seat-notify ./cmd/ataniq-seat-notify
ldd build/authority-host/ataniq-seat-notify      # "not a dynamic executable"
```

Then fill the allowlists and build as for the seat's release ("Making the
seat's release"), with `--bin build/authority-host/ataniq-seat-notify`
added to the other `--bin` arguments, and check it. A test builds this
release from the three trees with stand-in binaries, checks it, and has the
switch's dry run accept it; another reads the unit and its environment file
as the no-AI check reads a release.

### Setting the host up for it, once, by hand

The owner does these on the host, as root, before the first switch to a
release that has the notifier, with the real values in place of the
placeholders (`seat.example`, `203.0.113.53`, `198.51.100.0/24`,
`owner@example.org`). The seat's own setup ("Setting the host up for it,
once, by hand") is done first. None of this is in the release or in this
repository.

1. The group and the user: `groupadd --system seat-notify` (already made by
   the seat's step 1, which the seat's unit needs), then
   `useradd --system --no-create-home --shell /usr/bin/nologin --gid seat-notify seat-notify`,
   and the seat's user into the group, `usermod -aG seat-notify seat` (the
   unit's `SupplementaryGroups=seat-notify` gives the running seat the
   group; the membership makes it true for a shell too, for `send-test`
   below). The notifier is in the group `seat-notify` and no other: it must
   not be in the group `seat` (nor `usermod -aG seat seat-notify`), because
   the seat's socket, `/run/seat/http.sock`, is open to that group and the
   notifier, the one unit with egress, would then speak to the seat in
   Caddy's place. Caddy is not a member of `seat-notify`: only the seat's
   user and the notifier reach the notifier's socket, and the kernel's peer
   check lets only the seat user's id in.
2. The key, before the first switch: as root,
   `install -d -o seat-notify -g seat-notify -m 0700 /var/lib/seat-notify`, then,
   from a root-owned copy of the release you verified (as the seat's step 4
   does), `sudo -u seat-notify RELEASE/bin/ataniq-seat-notify vapid-init --key /var/lib/seat-notify/vapid.pem`.
   It makes the key (mode 0600, never overwriting) and prints the public key
   only. Without the key the notifier exits at its start and systemd
   restarts it every 5 seconds without end (see "A notifier that cannot
   start", below): the switch does not notice, so check the notifier after
   the switch.
3. The owner's file, in a new folder `/etc/authority-host/seat-notify`
   (root-owned, 0755): `seat-notify.env` (root-owned, mode 0600 is enough,
   systemd reads it):
   ```
   NOTIFY_SUBJECT=mailto:owner@example.org
   ```
   The subject is the contact by which a push service may reach the
   operator, a `mailto:` or `https:` value of the owner's own; the example
   address is a placeholder. Without the file a stage fails, and the switch
   stops at step 1 before anything changes: the unit environment check names
   the file (`unit-env-missing`).
4. The notifier's egress, in a drop-in of its own,
   `/etc/systemd/system/ataniq-seat-notify.service.d/egress.conf`:
   ```
   [Service]
   # The owner fills the real values. The first is the resolver this host
   # uses (the address in /etc/resolv.conf; a resolver on this host's own
   # loopback needs its 127.x address here too, since IPAddressDeny=any
   # covers loopback), the second the push service's address range.
   IPAddressAllow=203.0.113.53
   IPAddressAllow=198.51.100.0/24
   ```
   `IPAddressAllow=` allows addresses, not ports: the host firewall keeps the
   user `seat-notify` to the resolver and to TCP port 443 of the push range.
   Without the drop-in the notifier reaches no address at all and sends
   nothing (the seat's notices fail, and the pages and decisions go on).
5. The unit's link, which `daemon-reload` follows into `current`:
   `ln -s /opt/authority-host/current/etc/systemd/system/ataniq-seat-notify.service /etc/systemd/system/ataniq-seat-notify.service`.
   It dangles until `current` is a release that has the notifier, and
   systemd passes over it meanwhile. Without it the validator
   `test -L /etc/systemd/system/ataniq-seat-notify.service` stops the
   switch before anything changes. Add `systemctl stop ataniq-seat-notify.service`
   to `/etc/authority-host/stop.list` before activation. On an existing
   deployment add it before the next switch or rollback, so the notifier can
   be stopped even if the departing release omitted it.
6. For notices on one gate, set both lines in
   `/etc/authority-host/seat/seat.env` using the gate's address and pin file:
   ```ini
   SEAT_GATE_ARGS="--gate 203.0.113.20:GATEPORT --gate-pin-file /etc/authority-host/seat/gate.pin"
   SEAT_NOTIFY_ARGS="--notify-socket /run/seat-notify/notify.sock"
   ```
   The seat reads them when it starts at the switch. With any
   `--gate-entry`, leave `SEAT_NOTIFY_ARGS` empty or absent.
7. The host firewall (the owner's own rule, like the seat's): the user
   `seat-notify` may open outbound TCP connections to port 443 of the push
   range and to the resolver, and nothing else; the seat's rule is not
   changed (the seat now also dials a local Unix socket, which the firewall
   never sees). For example, an output rule on `meta skuid` for
   `seat-notify`, `ip daddr 198.51.100.0/24`, `tcp dport 443`, and one for
   the resolver, then a drop for the rest of that user's output. The
   baseline pins what the firewall is (`nft.digest`).

### Enabling it

There is nothing to enable: a switch to a release that has the notifier (a pull,
`ah-fetch --second-builder-digest HEX ID`, as in [DEPLOY.md](DEPLOY.md)) verifies
it, runs its validators, moves `current`, and its reload list restarts the
notifier, then the seat and Caddy, while decisions are inhibited. The
health check does not look at the notifier: it decides nothing, so a notifier
that cannot start does not fail the switch (see "A notifier that cannot
start", below): check it yourself. At every
boot, `ah-switch boot` runs the same reload list. Check it with
`systemctl status ataniq-seat-notify.service` and `ls -l /run/seat-notify`
(the socket, `seat-notify:seat-notify`, mode 0660).

To test it, once the switch is done, tell the notifier a count by hand, as
the seat user, the only user it serves:

```
sudo -u seat RELEASE/bin/ataniq-seat-notify send-test --socket /run/seat-notify/notify.sock 3
```

It prints `sent K`, the number of pushes the push service accepted, which is
0 until a phone has subscribed (the phone's side of the notices, the
subscribe page, is the seat app's own and comes after this unit): the test
then shows only that the socket, the user check and the answer work. With a
subscription the phone shows a notice that 3 cards wait. The line in the
journal (`journalctl -u ataniq-seat-notify.service`) has the counts.

### What breaks if the notifier is down

Nothing but notices. After a failed call the seat tries again a minute
later, then 2, 4, 8, 16 and 30 minutes apart (a call the notifier took ends
that), and logs it at most once a minute, with no endpoint or key in the
line; calls the notifier did not answer do not use up the seat's 30 notices a
day (at most 200 calls of any end are made a day);
the pages, the cards, the decisions and the phone's polls do not depend on
the notifier.

The witness's notices are the exception that matters: while the notifier is
down, a witness notice is not delivered, so the witness's notice path turns
not ready (`notice=not-ready` in its `slot-status`), and with automatic
reclaim on, the witness refuses reclaims with `notice-not-ready` until a
notice is delivered again. It tries again every 5 minutes.

### A notifier that cannot start

The switch does not catch it. The unit is `Type=simple`, so
`systemctl restart ataniq-seat-notify.service` in the reload list succeeds as
soon as the process is forked, and the notifier then exits at its start when
it cannot go on: a missing or unsafe key (`--vapid-key`), a subscriptions file
that is not as the command writes it (`--subscriptions`), among them one that
holds a host `--push-hosts` no longer allows, a user `--seat-user` the host
does not know, or a subject that is not a `mailto:` or `https:` value. The
reload list reports success, the health check is the seat's and looks at
nothing of the notifier, and the switch ends `ok`. Meanwhile
`Restart=on-failure` with `RestartSec=5s` starts it again every 5 seconds
without end (two starts in 10 seconds stay under systemd's start limit, so
it is never given up on) while the switch reports success. The seat's own
step is different: its health check needs the seat on its socket, so a seat
that cannot start fails the switch.

How the owner sees it, after a switch that has the notifier, and at any time:

- `systemctl status ataniq-seat-notify.service` says `activating
  (auto-restart)` with the exit status of the last try, where a running
  notifier says `active (running)`;
- `journalctl -u ataniq-seat-notify.service` has a fixed line saying what was
  refused (`--vapid-key: ...`, `--subscriptions: ...`, `--seat-user is not a
  user of this host`, `--vapid-subject is not a valid contact`) repeated every
  5 seconds, and no `serving the seat user on the socket`;
- `ls -l /run/seat-notify` has no `notify.sock`, and `send-test` (above) fails
  with `the notifier is not reachable`;
- the phone shows nothing wrong at first: the Notices section reads what the
  phone holds ("Notices are on.") and does not ask the notifier, so the first
  sign there is that **Enable notices** ends in "Could not turn on notices. Try
  again later.", and a card that waits brings no notice. The seat's journal
  has its line about a notifier that did not take the count, at most one a
  minute.

Fix the file, restart the unit by hand (`systemctl restart
ataniq-seat-notify.service`) or switch again, and check as above. Nothing
else is affected meanwhile, and the switch is not rolled back on its account:
the notices are an extra, and the host's decision path does not depend on
them.

### Rollback

`ah-switch --rollback-to previous` goes back as for any release. Back to a
seat release without the notifier, the switch confirms the notifier is inactive
or absent before releasing the decision inhibit. To stop notices
without a rollback, stop the notifier, or remove the `SEAT_NOTIFY_ARGS` line
from `seat.env` and restart the seat. The notifier's state, the key and the
subscriptions in `/var/lib/seat-notify`, is not touched by any switch. A new
key makes every subscription useless, since a push service accepts messages
to a subscription only from the key it was made for: to replace the key,
stop the notifier, move `vapid.pem` and `subscriptions.json` aside, run
`vapid-init` again on the same path, start the notifier and subscribe
again.

## The witness

The optional `ataniq-witness.service` records the enrolled home's checkpoint
and current writer fence. It polls one home over pinned TLS. The only listener
is a private Unix socket for local root with the owner's separate TLS key.
The seat, notifier and deploy accounts need no access to it.

The render-broker anchor lives inside this same witness service. It polls the
AI host's relay and records the broker's advances. After setup and enrollment
it needs no routine owner action. [Render-broker anchor sitting](../../docs/authority-host-witness.md#render-broker-anchor)

The witness pushes a notice to the owner's phone on every reclaim, every
claim after a yield and the first advance held for the owner, through the
notifier: its unit names `SupplementaryGroups=seat-notify`, its only
supplementary group, to reach the notifier's socket as the seat does, and the
notifier, which the release runs with `--witness-notices on`, serves the
witness's account for the witness operation only. The witness's configuration
names the socket in `notice_socket`; without it the witness sends no notice
and automatic reclaim stays off. The witness gains no listener and no address
for it.

On the development host, add `witness/.` to the composed seat-and-notifier
source **before** filling the baseline, and include the Linux witness binary
in the signed release. The overlay adds validation, restart, signed status
and stop commands. The owner links the unit through `current`. Only the
switch starts it at activation and boot. The persistent directory belongs to
the witness account and survives a software rollback.

Installation is the owner's step. The procedure covers provisioning both
peers, the firewall, first activation, loss of service, storage recovery,
backup limitations and retiring a home. [Witness operator procedure](../../docs/authority-host-witness.md)
