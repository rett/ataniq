# The desk binary

`ataniq-desk` is the one program of the desk account on the AI host: its login
shell and forced command. Its provisional managed view lists the leads visible
to the authenticated desk and shows which controls the daemon can serve. The fixed header shows the
connection's tier and control window. The seat comparison code and action
confirmations have reserved rows outside the lead pane.

On Linux, `make desk-build` runs doctor and builds the static Linux/amd64
binary `build/desk/ataniq-desk`. Building starts nothing. `make doctor` lists
the binary among what it checks. The renderer's seccomp program is for the
x86-64 syscall table, so the binary refuses to run a renderer on any other
architecture.

## Two parts, one binary

The **broker** (no argument) holds the parent connection and its child view
streams on the daemon's desk socket, reads the keyboard and draws the screen. A **renderer** (the argument
`render`, given only by the broker to a copy of itself) turns the output of one
lead into a grid of cells. Lead output is hostile text, so the broker never
parses it: it hands the bytes to the lead's own renderer, one process per viewed
lead, and accepts only a grid back.

### What the broker does

1. Makes itself non-dumpable, first.
2. Clears its environment and keeps a `TERM` from a short list (any other value
   becomes `xterm-256color`). Its arguments and `SSH_ORIGINAL_COMMAND` are never
   read.
3. Refuses to run unless stdin and stdout are terminals, so `su`, a subsystem
   request or a request with no pty runs nothing.
4. Reads `/etc/ataniq/desk.conf`: lines `socket=ABSOLUTE_PATH` and `uid=NUMBER`,
   each once, `#` comments allowed. The file must be a regular file, opened
   without following a link, owned by root and writable by no one else.
5. Connects to the socket and reads the socket's own credentials from the kernel
   through `internal/peercred`. The socket must be root's: the system manager
   makes it and the daemon only inherits it, so the kernel names root, not the
   daemon. The daemon proves itself by its first frame, a fixed greeting line
   sent with its credentials (SCM_CREDENTIALS), which the kernel checks. The
   broker sends nothing until that greeting has come, with exactly those bytes,
   from the user `desk.conf` names. A socket that is not root's, a greeting
   without credentials, from another user, or after any other byte, or no
   greeting within five seconds, ends the run with nothing sent.
6. Runs the screen until the terminal hangs up or fails (SIGHUP, a read error),
   or it is told to end (SIGTERM, a lone `q`, Ctrl-C or Ctrl-D). If an open
   parent stream drops, the broker closes the pane and reconnects to the
   configured socket as a viewer. Every dial repeats both credential checks.
   A new parent starts with an empty selection of controls, cards and
   confirmations. No command is replayed.

It starts no process but its own renderers (from `/proc/self/exe`, with an empty
environment) and imports no approval, owner-channel or scratch-writer package;
`tests/desk_binary_test.go` checks the whole import closure and that no file in
it has a build tag.

### What a renderer does

It is started with exactly three pipes: lead bytes in, grid out, log out
(stderr). It refuses to run with any other descriptor open, so the binary turns
off the Go runtime's cgroup-aware default for GOMAXPROCS
(`//go:debug containermaxprocs=0`): with it on, a runtime in a cgroup that
exposes the CPU-limit files would keep one open as descriptor 3 and every view
would fail. A `GODEBUG` setting in the environment overrides that line; the
broker starts the renderer with none. Before it reads a
byte it makes itself non-dumpable, applies Landlock (every file right the kernel
knows, none granted) and installs a seccomp allow list. If any of those cannot
be done it exits with code 3 and the pane shows "view unavailable: confinement
missing"; there is no fallback to seccomp alone. A renderer that is taken over
can lie about its own lead's picture or die; it has no socket, no file, no exec
and no signal.

The grid (`internal/terminalconsole/deskgrid`) is rows of cells: one printable
rune, two colours and a set of attributes. It has no width and no escape
sequence. The broker checks every rune (no control, format, separator,
private-use or unassigned character), measures it with its own width table,
clips the picture to the pane it gave the renderer, and moves the cursor
explicitly before every row; the fixed header and footer are drawn last. Text
the daemon sends that a lead may have written passes through one printable-text
filter before it is drawn.

A lead's renderer is restarted at most three times in ten minutes. Its log is
kept to 4 KiB and never drawn.

## Using the managed view

Select a directory row with `j` or `k`. The footer lists actions for that
row. Press `v` to open or close its live output. The pane starts at the
position of the holder's snapshot and shows subsequent terminal output.
A new snapshot clears the pane. The broker never gives the renderer the
keyboard, a card code or the desk socket.

Press `w` to request stop and start for the selected target and its recorded
launch. Compare the code in the fixed row with the code on the phone before
approving there. Each request has its own code. When the daemon reports
that this connection's request opened a window, the header shows its epoch.

| Key | Action |
| --- | --- |
| `x` | Review a window stop for the recorded launch and its reported coordinator count. |
| `b` | Review a brake-stop from the view tier, with the same launch and count checks. |
| `s` | Request a start card. After seat approval, press `s` again to review the start. |
| `y` | Submit the displayed confirmation. Another key cancels it. |
| `q` | Leave the desk. |

A confirmation must fit completely. The desk re-reads the selection, count,
epoch and capabilities before submitting. A changed selection cancels it.
A provider waiting on a dialog stays waiting. Phase 1 offers no keyboard
input to a lead and no interrupt. If a reply is lost, the broker shows
the command ID for the unresolved outcome across a reconnect.

### Window requests and status

On the authenticated parent stream, `window.request` takes `targets`
(each with the directory's `target` and full `launch_id`), `ops` (stop,
start or both) and a hexadecimal `nonce`. The selected target must appear in
the list. The current seat window card needs a recorded launch for every
target, so a row awaiting its first launch cannot request one. The reply
carries `request_id`, `short_code` and `expires_at`. Compare that code
with the seat card before approving. Only a verified decision can open the
requested window, and a start still needs its own card.

A new request on the same connection withdraws its predecessor. The desk
allows six requests per principal in a rolling hour. An unreachable seat
returns `seat-unreachable`. Closing the parent ends its window and
withdraws its pending request.

Read `window.status` on the selected target with `v: 1` and the full
`launch` (empty for a first launch). Its version 1 reply echoes both row
identifiers. An open seat-approved window carries `window_epoch`, its
opening `window_request_id` and `expires_at`, the earlier of its idle and
absolute deadlines. A closed window has epoch zero and an empty opening
request ID. A locked desk reports `locked: true`. A pending card for the
row has a `pending_id`, `short_code` and `pending_expires_at`. The ID is
empty after the decision. A root break-glass window has no seat request
ID, so this broker's status operation is unavailable for that window.

The directory row and its status report `coordinator_count` when the
registry can identify the managed coordinators its stop would visit.
The count excludes never-launched coordinators and proven stops with no
open dispatch. An omitted count leaves both stop confirmations unavailable.
The daemon omits `dialog_waiting` while it has no provider dialog evidence.

Send `window.close` or `desk.lock` with empty parameters on a row or on
the directory target. Close withdraws a pending request and returns the
connection to viewing. Lock ends the streams and prevents another window
request until the desk is unlocked. The control stream can reach EOF as
the lock takes effect.

## Locking a desk

A lock closes the window and invalidates its epoch before connection cleanup
begins. A desk start requires a journaled admission for that connection and
epoch. Without a matching admission the drive returns `start-not-built`
before requesting a home binding. With one, the drive rechecks the
admission before and after binding.

The lifecycle test exercises a lock during binding directly. When the binding
returns, the recheck sees the locked desk. The lifecycle records the launch as
abandoned with reason `desk-locked` and requests neither unit.

The daemon ends the locked connection's views together. Each live relay sends
a final `closing` line before EOF. A stream that cannot finish within the
server's write timeout is disconnected. The control connection closes after
its views.

## Host requirements

The account kit sets up the desk account, `/etc/ataniq/desk.conf` and the login
shell. The renderer needs a kernel with Landlock enabled; the broker needs
Linux 6.5 or newer to read the socket's credentials (`SO_PEERPIDFD`). The desk
socket must be made by the system manager (root) and served by the daemon's
user. The daemon sends the greeting only to a desk it admits; a peer it does
not admit gets one version 2 `unauthorized`
line and the connection closes, with no greeting.

## Checks

After `make doctor`:

```sh
sh scripts/go-tool.sh test ./cmd/ataniq-desk/... ./internal/terminalconsole/deskgrid/ ./tests/ -run 'TestN4|DeskImport|DeskBuild'
```

The tests start only copies of their own test binary and use pseudo-terminals, a
unix-socket stub and `net.Pipe`; they never connect to a real daemon.

### Managed lead stops

On the managed desk's control connection, call `lead.stop` on the directory
target with `v: 1`, a stable `command_id`, the full directory `launch` ID
and the current `window_epoch`. The window must allow stop on that launch.
`lead.brake-stop` takes the same fields except for the epoch. It works from
the registry while the home is down and spends the desk's brake budget.
A stale launch ID cannot redirect either operation to a replacement lead.
Pass the full directory target, including when it exceeds 256 bytes. The
control journal stores printable targets directly. For a binding that needs
escaping, its target field holds `base64 ` followed by the unpadded URL-base64
encoding of the complete target. Desk requests always use the directory ID.

An admitted reply carries the command and admission IDs and a receipt with
`result` (`done`, `not-done` or `uncertain`) and the launch ID. Use the
same command ID and payload to recover a receipt.
Reusing an ID with different parameters on an authorized operation returns
`command-conflict`.

### Managed start requests

On a control connection with a start window, `lead.start-request` takes
`v: 1`, `window_epoch`, the directory row's `launch` (empty for a first
launch), and a fresh hexadecimal `nonce`. The reply names the seat card,
its short code and expiry. One start card may wait per home.

After seat approval, `lead.start` takes the same version, launch and epoch,
the approved `card_id` and a stable `command_id`. The grant belongs to
that connection and target, expires after five minutes, and is single use.
The daemon checks the full card against the current plan before binding.
A receipt still pending at 40 seconds reports `uncertain`. Repeat the
identical command to read its receipt and any verified launch ID.

The dev daemon refuses a start request with `policy-unavailable` while its
planner cannot supply the verified launch-policy judgment for the card.
At the boot waiver's deadline, a new request or start is refused with
`waiver-expired`, and a pending card's approval is void. The daemon requests
stops for running leads. The launcher independently watches the deadline
while it is running with a trusted waiver-uses record.
Release daemons continue to refuse `run --managed`.
The desk operations replace the former dev-only root request command.
