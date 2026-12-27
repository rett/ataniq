# Lead holder and attach path

This guide is for a developer of this repository who wants to run a scratch
agent by hand: start a holder for it, attach a console, watch what the holder
records and stop it. It describes provisional code. Nothing in it is qualified,
and it is not a way to run a real lead. The design it follows is the
[terminal data plane](design/client-protocol.md#terminal-data-plane) amendment
of the client protocol and the
[`ready` amendment](design/runtime.md#lifecycle) of the runtime contract. The
cockpit's own behaviour (layout, keys, selection, flags) is in
[the console guide](terminal-console.md) and is not repeated here.

## What it is, and what it is not

A holder is one process for one hosted agent. It owns the agent's pseudo-terminal
(the only process that holds the master side), a terminal emulator that mirrors
the screen (the patched `x/vt` in `third_party/patched`, wrapped by the same
code as the console's session pane, so that holder and console cannot drift),
two unix sockets, an event log and a final record. The agent runs as the
holder's child with the terminal as its controlling terminal, except in canary
mode, in a build with the `ataniq_canary` tag: there the child is the first
process of the sandbox, which starts with no controlling terminal and takes the
terminal inside. A console attaches to the holder, gets a snapshot of the screen
and then follows the output. The console can go away and come back; the agent
keeps running, and the holder keeps reading its output, answering its terminal
queries and updating its emulator.

Three commands take part:

- `ataniq-holder`, the holder. It refuses to run without `--scratch`, except
  for the one other command line it reads, `--managed --launch-dir DIR`, which
  a release build refuses and the dev launch build goes on with (see
  [Managed mode](#managed-mode)); a build with the
  `ataniq_canary` tag has a second mode, `--canary`, in place of `--scratch`
  (see [the canary slice guide](canary-slice.md)). In that mode only,
  `--record-dir DIR` records the agent's screens, window titles and OSC 7501
  payloads, raw, for the owner who makes fixtures by hand; DIR must be the
  folder `record` in `--runtime-dir` and must not exist, and the holder makes
  it, mode 0700, once the sandbox has started. The daemon passes the flag for
  a scratch lead whose config says `"record_screens": true` (see
  [the scratch leads guide](scratch-leads.md#recording-screens)).
- `ataniq-scratch`, a development launcher that stands in for the daemon. It
  starts a holder, mints attach tickets and asks the holder to stop. The
  daemon skeleton `ataniqd` ([the lead daemon guide](lead-daemon.md)) does none
  of that: it starts no holder and issues no ticket, except in a build with the
  `ataniq_canary` tag, under `--canary`.
- `ataniq-console --attach`, the console's attach client.

Status: provisional and unqualified, for a scratch agent only. A scratch agent
has no project, no lead role and a disposable configuration. Not built, or
built elsewhere in the tree and not used by the holder. Each item has one
exception: a build with the `ataniq_canary` tag, in canary mode (`--canary`),
which [the canary slice guide](canary-slice.md) describes. Canary mode is for
one throwaway lead in an attended session, is not a qualification, and is not
in a release build.

- the sandbox: the agent is an ordinary process of your user. The profile of
  [the lead sandbox guide](lead-sandbox.md) is an unqualified proposal, and the
  holder does not launch it. In canary mode the holder runs the start sequence
  of that profile and the agent is the sandbox's first process;
- prompt injection: the input lock that a later injection will take exists, and
  the control socket answers an `inject` request with `disabled`. The holder
  does not call the library of [the lead injection guide](lead-injection.md).
  In canary mode with `--inject` and a deliverer, the holder delivers one
  message at a time through that library's fence and answers with a result.
  The managed holder of a dev launch build does too, but only for a start
  whose runtime, version, permission mode, settings file and environment the
  send table takes (see [In a dev launch build](#in-a-dev-launch-build)). The
  table has one row, a candidate;
- idle classification: the holder always reports `unknown`, and does not use
  that library's classifier. This holds in canary mode too: the fence reads the
  screen itself, inside a delivery, and the reported fact stays `unknown`;
- a daemon that starts holders, and with it the typed command that issues
  tickets (`ataniq-scratch` issues them instead). In canary mode the daemon
  starts the holder and issues the tickets;
- any part in the exchange mirror and the intake of
  [the lead intake guide](lead-intake.md), and real leads. The intake is run by
  hand in canary mode too.

## The same-user limit

Everything here runs as one OS user. The tickets and the peer check do not tell
your console from another unsandboxed process of the same user: such a process
can ask for a ticket, read the console's memory, or talk to the control
socket by writing its own process ID into the daemon-lock file, as
`ataniq-scratch` does. [The client protocol](design/client-protocol.md#terminal-data-plane) and
[the security notes](design/security.md) state the same limit, and version 1
accepts it. What the holder does about it: one writer and no takeover, and every
writer change is recorded in the event log with the client's process ID and
command line and shown as a notice in every attached pane.

The agent itself is not confined either. A scratch agent can read and write
whatever your user can. The disposable home only changes what `HOME` says. Never
run a real lead this way, and give a provider agent nothing you would not give
any other program that runs as you.

## Try it

Run these from the repository root after `make doctor`. The helper builds
offline with the selected toolchain; each command is built on its own, because
`go build -o` takes one package:

```sh
mkdir -p build
sh scripts/go-tool.sh build -o build/ataniq-holder ./cmd/ataniq-holder
sh scripts/go-tool.sh build -o build/ataniq-scratch ./cmd/ataniq-scratch
sh scripts/go-tool.sh build -o build/ataniq-console ./cmd/ataniq-console
```

`ataniq-scratch` looks for `ataniq-holder` next to itself, so keep both in
`build/`, or name the holder with `--holder /absolute/path`. `build/` is
ignored by git.

Build the two from one checkout, in a git checkout: `start` and `ticket` refuse
a holder that is not the build of `ataniq-scratch` itself, with
`refused: holder-version-skew: ...` and exit status 1; a refusal before the
start changes nothing. `start` reads the build from the holder binary before it takes an epoch, and
again, once the holder has answered, from the `holder.json` the holder wrote
from its own running executable: the binary may have been replaced between
the first check and the start, which looks the path up again. Only a
`holder.json` of this start is its holder's record: one of the epoch and of
the launch intent `start` gave the holder (a start that failed gives its
epoch back, and the next start takes it again with an intent of its own, so
the file an earlier holder left can be of the epoch). A holder that does not
answer within the wait is checked the same way when its `holder.json` of this
start is there: a file that records another build (or none) refuses the start
as below, with "(it did not answer within ...)" in the reason, and a file
that is missing, cannot be read or is of another launch leaves the start to
fail as a holder that did not answer. A holder that answered and started as
another build is refused, and one whose `holder.json` of this start is
missing or cannot be read is not counted started either ("the build it
started as cannot be confirmed"). `start` prints the refusal and why and
exits 1 without saying that anything started. In unit mode the unit is never
stopped by `start`: it is left running, the epoch is kept, and the refusal
ends with the command that stops it (`stop it with: systemctl --user stop
ataniq-scratch-NAME`; `ataniq-scratch stop NAME` stops it too). With
`--direct` the holder is this command's own child, which no unit holds: it is
ended, as after any start that fails, and the epoch is given back.
`ticket` reads the build the
running holder recorded in its `holder.json` before it asks the holder
anything. A `holder.json` of another epoch than the
last one `start` took is refused first, with `refused: stale-epoch: ...`, which
names both epochs: it is not the record of the holder that would be asked. The
same build is the same main module path, module version, VCS revision and
modified flag (the build tags and the Go version are not compared), and a
build without a VCS revision (built with `-buildvcs=false` or outside a git checkout) is never the
same build. A holder that records no build, which is every holder built before
build identities, is refused as an older holder: stop it (`stop` and `status`
are not checked) and start it again with the new build. The message names what
was found and both builds, and both module paths when they differ.

The holder refuses to start, with exit status 2 and a line on its standard
error, in these cases, among others, each checked before the agent starts:

- `/proc/sys/dev/tty/legacy_tiocsti` is not 0, or cannot be read. The sysctl
  does not exist before Linux 6.2, and the `TIOCSTI` ioctl is then always
  available, which the holder takes as a failed check. Where it exists and is 1,
  set it to 0 first (`sysctl dev.tty.legacy_tiocsti=0`, as root). With
  it on, a process on a terminal can push input into that terminal.
- It was started with SIGHUP, SIGINT, SIGQUIT, SIGPIPE or SIGTERM ignored,
  because the agent would inherit that. Start it with the default signal
  handling.
- Its state folder or runtime folder is not a real folder of your user with
  mode 0700 (a link is refused too).
- It cannot read its own build identity from the executable that runs
  (`/proc/<pid>/exe`).

**The build identity.** The holder reads which build it is from the Go build
information of the executable that actually runs, through `/proc/<pid>/exe`,
never from the path it was started by: the main module and its version, the
VCS revision and whether the checkout was modified, and as provenance the Go
version and the build tags. It records it in `holder.json`, as the member
`build`, and in the `start` event of its event log. A holder built before this
records none.

In unit mode `start` then reports only that the holder did not answer, and the
reason is in the journal of the unit (`journalctl --user -u
ataniq-scratch-NAME`); with `--direct` the holder's line is on your terminal.

Once those checks have passed, the holder takes these signals:

- SIGTERM, SIGINT, SIGQUIT, SIGUSR1 and SIGUSR2 stop it. It stops the agent as
  `stop` does (SIGTERM, then SIGKILL after the grace) and follows the usual
  [shutdown and exit rules](#evidence). SIGQUIT and the two user signals do
  not end it at once. SIGKILL cannot be handled and leaves no final record.
- SIGHUP and SIGPIPE are ignored, so that the holder outlives the terminal of
  whoever started it.

A stop signal that comes while the holder is starting, before the agent has
started, ends the holder with exit status 2 and a line on its standard error,
and the agent is never started. The event log records a `refusal` with the
reason `signal-before-start`, `holder.json` is removed, and no final record is
written for that epoch.

Start a scratch agent. NAME is 1 to 31 characters of `a-z`, `0-9` and `-`, and
the program must be an absolute path, because the holder does no `PATH` search
(`start` refuses any other with exit status 2):

```sh
./build/ataniq-scratch start demo -- "$(command -v bash)" --norc --noprofile
```

`start` prints the name, the role (`scratch/NAME`), the epoch, the runtime
folder and the state folder, then returns. Mint a ticket and attach:

```sh
./build/ataniq-scratch ticket demo
./build/ataniq-console --attach "$XDG_RUNTIME_DIR/ataniq/scratch/demo" \
    --ticket-file "$XDG_RUNTIME_DIR/ataniq/scratch/demo/ticket"
```

`ticket` registers a single-use ticket with the holder, writes it to the ticket
file (mode 0600) and prints the file's path. It never prints the ticket. The
ticket is valid for 30 seconds and for one attach. The holder keeps one ticket
for a place at a time: while a ticket for a place has not been used and
has not expired, `ticket` is refused with `busy`, so after a ticket nobody used,
run it again only when the 30 seconds are over. The console polls the ticket
file every half second while it has no ticket, so the order of the two commands
does not matter, but the second must follow within the 30 seconds. The attach
folder is the runtime folder that `start` printed.

A second console can watch. Wait until the first is attached, then mint a viewer
ticket and attach read-only:

```sh
./build/ataniq-scratch ticket demo --viewer
./build/ataniq-console --attach "$XDG_RUNTIME_DIR/ataniq/scratch/demo" \
    --ticket-file "$XDG_RUNTIME_DIR/ataniq/scratch/demo/ticket" --viewer
```

The wait matters: a console reads the ticket file and empties it, so whichever
console is polling first gets the ticket. A console that has to attach again (see
[Attach protocol in brief](#attach-protocol-in-brief)) shows that it is waiting
for a ticket; run `ticket` again for it. `--shift-enter esc-cr|lf|csi-u|backslash-cr`
chooses what Shift+Enter sends; the default is `esc-cr`.

The other commands:

```sh
./build/ataniq-scratch status demo          # facts, size, who is attached, counters
./build/ataniq-scratch release-writer demo  # remove the writer
./build/ataniq-scratch stop demo            # end the agent and the holder
```

`stop` asks the holder to stop, which sends the agent SIGTERM and, after a grace
of 2 seconds, SIGKILL, then waits. If the unit is still active 4 seconds later,
`stop` stops it with `systemctl`. Once the holder has exited its sockets are
gone and `status` cannot reach it: read `final.json` and `events.jsonl` in the
state folder instead.

A program that runs in cooked mode ignores Ctrl+C from the console, because the
holder holds that byte back (see [Input rules](#input-rules)). `cat` is such a
program: end it with Ctrl+D, or with `stop`.

### Unit mode and direct mode

By default the holder runs in a transient systemd user unit, `ataniq-scratch-NAME`
(so systemd refuses a second unit for the same NAME), with `KillMode=control-group`,
`Restart=no`, `TimeoutStopSec=2`, `NoNewPrivileges=yes` and `--collect`, and no
other hardening: the rest is for qualification. Unit mode needs systemd 254 or
newer, because `ataniq-scratch` passes `--expand-environment=no`. Without it
systemd would expand `$VAR` in every argument from the user manager's
environment, which would hand your real `HOME` to the agent and rewrite the
program's arguments.

On a machine with no user systemd, pass `--direct`. The holder is then a child of
`ataniq-scratch start`, which stays in the foreground until the holder exits,
forwards Ctrl+C, SIGTERM and SIGHUP to it, and exits 0 when the holder exits 0.
Run the other commands from a second terminal. What is weaker with `--direct`:
no unit cgroup holds the process tree, so the process-tree proof is the session
proof and not the cgroup proof (see [Evidence](#evidence)). `--direct` also gives
the holder only `PATH` and `LANG`, where in unit mode it has the user manager's
environment; the agent's environment is the same either way.

### What to run

Any terminal program works: a shell, `cat`, `top`, an editor. A provider agent
(`claude`, `codex`) only with a disposable configuration, given through `--env`,
for example a throwaway folder for the variable that names the program's
configuration folder (`CODEX_HOME` for `codex`). Never point it at your real
configuration or home. An agent started this way has to log in on its own.

The agent's environment is exactly `TERM=xterm-256color`, `HOME` (the disposable
home, `home/` in the state folder), `PATH=/usr/local/bin:/usr/bin:/bin`, `LANG`
(yours if it is plain locale text, else `C.UTF-8`) and each `--env KEY=VALUE`.
Nothing else is inherited. `--env` may not set those four names and may not
repeat a key.

`--env` values are visible: they are part of the holder's command line, so they
show in the process list and in the unit. Put no secret in them. The program's
own arguments are visible in the same way.

`--cols` and `--rows` set the first screen size (default 100 by 30, within 20 by
5 and 500 by 200). The writer's console sets the real size when it attaches.

When `start` fails because a unit of that name exists, or because the holder
found the role lock held (its exit status 3), a holder for that NAME is running
already; run `stop` first. Each start takes the next epoch (1 for the first). A
new epoch is a new holder and a new agent; nothing is continued.

## Files and folders

`ataniq-scratch` makes every folder with mode 0700 and refuses one that is a
link or is not yours. The names below are those of NAME `demo`.

The runtime folder, `$XDG_RUNTIME_DIR/ataniq/scratch/demo/`:

| File | Mode | What |
| --- | --- | --- |
| `attach.sock` | 0600 | The consoles' socket. |
| `control.sock` | 0600 | The daemon's socket, here used by `ataniq-scratch`. |
| `ticket` | 0600 | The current attach ticket. It is replaced, not appended to, and a console empties it when it reads it. |

The state folder, `$XDG_STATE_HOME/ataniq/scratch/demo/` (`~/.local/state` when
`XDG_STATE_HOME` is not set):

| File | Mode | What |
| --- | --- | --- |
| `holder.json` | 0600 | What the holder was started with (role, epoch, launch intent, runtime and version, profile digest, tree), written before the agent starts, and which process it is (its pid and start time), the screen size, the agent's program (`ARGV[0]` only, never its arguments or environment), `scratch: true`, and `build`, the holder's own build identity (see below). |
| `events.jsonl` | 0600 | The event log. At 4 MiB it is renamed to `events.jsonl.1` (replacing an older one) and a new file starts, so the two together stay under 8 MiB. |
| `final.json` | 0600 | The final record, written when the session is over. |
| `final.json.previous` | 0600 | The final record of an earlier epoch. At the next start that takes the role lock, a `final.json` that is there is renamed to this name (replacing an older one) before the new `holder.json` is written, so that `final.json` is never the record of an epoch other than the last one that ended. A start that fails or is stopped by a signal leaves no `final.json`, and the last record is then only here. |
| `epoch` | 0600 | The epoch of the last start, a counter. |
| `role.lock` | 0600 | Held by the holder, with an exclusive lock, for as long as it runs. A second holder for the same NAME gets exit status 3. |
| `daemon.lock` | 0600 | The stand-in daemon's lock. `ataniq-scratch` takes it for one conversation and writes its own process ID in it, which is what the holder checks on `control.sock`. |
| `home/` | 0700 | The agent's disposable home, which `start` also names as the tree. |

Nothing removes these folders for you. Delete the state folder by hand when you
are done with a NAME; the runtime folder is under `XDG_RUNTIME_DIR` and goes
with your session. The socket path is limited to 107 bytes, so a long NAME or a
long `XDG_RUNTIME_DIR` is refused.

With its default folders, `ataniqd` uses `$XDG_STATE_HOME/ataniq` and
`$XDG_RUNTIME_DIR/ataniq` (see
[the lead daemon guide](lead-daemon.md#folders-and-files)), so the `scratch`
folders lie inside them. Neither command uses the other's files: `ataniqd`
reads nothing under `scratch`, and the `daemon.lock` and `control.sock` above
are not its lock and not its socket.

## Managed mode

`ataniq-holder --managed --launch-dir DIR` is the command line the root
launcher builds for the holder unit of a managed launch: exactly those three
arguments, in that order, with the launch folder `DIR` as the working
directory. No `--role`, `--epoch` or other flag goes with it, because the
launch it serves comes from the record in `DIR`, never from a flag. Anything
else with `--managed` (a fourth argument, `--` and a command, `--scratch`,
`--canary`, `--record-dir`, `--inject`, `--daemon-lock`, `--managed=true`,
`--launch-dir=DIR`) is refused as `managed-usage`, exit 2, and the refusal names
no argument.

First of all the holder makes itself non-dumpable, so that no process of its
user can read its memory; when it cannot, it refuses as `launch-handoff`.

`DIR` must be below the host layout's run folder of the instances, as
`INSTANCE/holder/STEM`: `INSTANCE` is 16 lower-case hex digits and `STEM` is
`ataniq-m2-` and 32 lower-case hex digits (the holder unit's name without
`-holder.service`). Otherwise the holder refuses as `launch-dir`. Every host
path comes from `internal/hostlayout`; none is written in the holder.

After that place check the holder reads, in this order and with nothing
written, opened for writing or started, the installed managed activation record
(through `internal/activation`), the launcher's instance file for the instance,
the launch record copy in `DIR`, the executables of the sandbox, the
launcher's projects file, its own unit, root's sandbox inputs for its role, the
launch's hook folder and its state folder. Each fault
is one refusal line, `CODE: reason`, exit 2; the reason names the check and the
rule and never a path, a key or a file's content, and a command line with two
faults reports the first.

- `activation-off`, `activation-invalid`: no record is installed, or the
  installed one does not verify. `activation-mismatch`: its phase does not
  allow a start.
- `instance-file`: the launcher's instance file `INSTANCE.conf`, in the host
  layout's folder of the launcher's instances, breaks a rule. It pins the home
  key, the log, the instance authority and its incarnation for the launcher,
  and the holder reads it with the launcher's rules: every folder on the way
  and the file owned by root and not writable by group or others, the file
  regular, with one link, mode 0644 or stricter, within 64 KiB, and written in
  the launcher's form (seven keys, each once). The holder's user must be able
  to read it, so the install makes it mode 0644, not 0600.
- `launch-record`: the launch folder or `launch.record` in it breaks a rule,
  or the record does not pass the launcher's own start check
  (`launchrec.VerifyForStart`), against the home key, log and instance of the
  instance file, this boot (`/proc/sys/kernel/random/boot_id`) and the boot
  clock. The reason word is the check's: `bad-signature`, `foreign-log`,
  `foreign-instance`, `other-boot`, `expired`, `name-mismatch`,
  `decision-missing` or `malformed`. Every folder from the root to the launch
  folder must be owned by root, not writable by group or others and not a
  symbolic link, and the launch folder is reached only through those folders
  (each needs search permission only), never by the path given on the command
  line. The record copy must be a regular file of root, in the holder's own
  group, mode 0440, with one link and at most one record and its line feed.
- `binding-mismatch`: the folder's name is not the verified record's holder
  unit (without `-holder.service`), or its instance folder is not the first 16
  hex digits of the record's authority.
- `activation-mismatch`: the installed record is not for the record's
  instance, does not list its home and project, or is not the record the launch
  record's `activation_digest` names.
- `executable`, `build-mismatch`: the probe or the hook executable, in the host
  layout's library folder, breaks a rule of the trust root (every folder on
  the way and the file owned by root and not writable by group or others, the
  file regular and with no setuid or setgid bit), or does not hash (SHA-256) to
  the activation record's build for it. The probe is read first.
- `sandbox-inputs`: the record's role is not a project's lead. Stage 1 has
  sandbox inputs for leads only, so a coordinator's record is refused here,
  before any inputs file is looked for.
- `projects-file`: the launcher's projects file, in the host layout's folder of
  the launcher, breaks a rule. The holder reads it with the rules of the
  instance file and in the launcher's form (one line of seven members per
  project, each project once; any fault refuses the whole file), and the
  launch's project must have exactly one line whose holder account is the
  holder's own user and group. The line gives the workload's account and the
  workspace.
- `binding-mismatch`: the holder does not run in its own unit: its cgroup, as
  the kernel shows it, is not the record's holder unit in the instance's
  slice, or the record's workload unit beside it is not a peer the hook port
  admits.
- `sandbox-inputs`, `agent-digest`: root's sandbox inputs of the role, the file
  `ROLE.json` in the host layout's folder of sandbox inputs (`ROLE` the
  record's role, never a flag), break the rule of root's files (every folder
  on the way and the file owned by root and not writable by group or others,
  no link), name another project or another workspace than the projects
  file's, are refused by the start sequence's judge for the launch, or name a
  source or an executable that breaks that rule or its digest
  (`sandbox-inputs`); the agent's file does not hash to the file's pin, or the
  installed activation record lists profile digests and not the file's
  (`agent-digest`).
- `hook-folder`: the launch's hook folder, `INSTANCE/hook/STEM` below the run
  folder of the instances, is reached through folders that break the rule of
  root's folders, or is not a folder of the holder's own user, of mode 02750,
  and empty.
- `state-folder`: `state` in `DIR` is not a folder of the holder's own user
  and group, of mode 0700, and empty: anything planted in it is a refusal,
  not an input.

No release build starts a managed lead yet: there is no release path (no
release descriptor, no signed go). So when every check has passed the managed
mode of the untagged build ends in a refusal, `managed-not-ready`, exit 2,
after one line on stderr that names the launch the record serves (its role,
role epoch and the first 6 hex digits of its intent, nothing secret). It takes
no role lock, writes no state file or event log, makes no socket, opens no
session, runs no sandbox start sequence and starts nothing. A build with the
`ataniq_canary` tag refuses `--managed` before it reads anything
(`managed-tag`). Only the dev launch build goes on (below).

What comes after `managed-not-ready` is built, and only the dev launch build
reaches it: the handoff of the per-launch secret and the terminal on the
launcher's carrier (after a ptrace floor of 2 or more is read, `launch-handoff`
otherwise), the state file and event log in `state/`, the session over the
handed terminal, the attach and control service that requires the daemon's
proof under that secret, and `start.sock` in the hook folder, which accepts
nothing before the daemon is proven. After the handoff, just before it opens
its event log, the holder checks again that `state/` is still empty
(`state-folder`). A `start.sock` that fails the holder's check after binding is
removed when it is a socket. A failure there is `managed-setup`, and a start
the sequence refused ends as `start-refused` with its reason, served until its
refused phase was served, 30 seconds passed, a stop signal came, or the service
or the terminal ended. After release, a terminal end or a stop signal leads
to exit 0 if the [final evidence checks](#evidence) pass. A service that ends
with the terminal counts as a terminal end. If the attach and control service
ends by itself, the holder reports `serve-ended` and exits 2. In either case
the holder closes the service, then the starter's connection, then the link,
then the session. This version lacks the release descriptor and the go.
The host's recordings folder of the layout is a holder path that the start
hides from the workload, named by the holder and by the starter's command
line, and a folder that is a symbolic link or lies below one, whether it
exists or not, or that cannot be looked up for any reason but its absence, is
refused as `start-refused` with the reason `not-qualified` before the workload
runs.

When the terminal has ended, the holder first waits up to 750 ms, in all, for
the session to write its final record and then for the service to return by
itself. Once the record is written, the service sends each viewer the Exit
frame, as the last one, and closes its connection. A viewer that does not take
its last frames within 500 ms is cut off, so it cannot use up the whole wait.
A viewer that the holder removed earlier, because it read too slowly, has 2
seconds to take the notice that says why. It gets the reason if it reads again
within 2 s. This time does not make the end longer: the holder does not wait for
a removed viewer and closes its connection.
An ordinary stop ends the workload before it signals the holder, so it takes
this path too, also when the signal comes before the final record is written. A
stop signal during the wait changes nothing. If the wait runs out, the holder
goes on with the closes, and a viewer that has no Exit frame yet gets none.
Before it closes the starter's connection, the holder waits up to 100 ms for the
starter to report how the lead ended. The report is the line `start-end` in the
event log. After it has closed the session, the holder waits up to 100 ms again,
so that a report it has read is in the log.
Two limits end the holder with SIGKILL after a stop signal: the unit's
`TimeoutStopSec` when systemd stops it, and the daemon's own wait after its
SIGTERM (`leadlifecycle.TermWait`). Both are 2 seconds, so more than a second is
left for the closes. When a stop signal comes before the holder has read the end
of the terminal, it closes the service at once and the viewers get no Exit
frame. The holder then waits up to 1 second for the terminal's stream to end,
and writes the final record after that. This leaves about 1 second for the
record. If the lead needs longer than 1 second to end, the record says that the
stream did not end. In this case the event log has the line `start-end` only if
the holder had already read the starter's report. The last screen in the record
is then the one at the end of that second. As soon as the record is written, the
holder closes the terminal. So a lead that is still ending loses its terminal
before the 2 seconds that its starter gives it are over, and the record does not
show what it writes in that time.

A build can add optional parts to the managed session, each in a
build-tagged file of its own (`managed_seam_linux.go` is the seam). The
release and canary builds add none. A part takes four steps for a launch.
It prepares before the session starts, where it may add terminal hooks. It
may fill the service's injection seam before the service is made. It starts
once the start was released. It ends on every path after the session is
closed. No part can refuse or delay a start, change the exit status or keep
the holder past its stop budget. The holder waits at most 100 ms for each of
the first three steps, for all parts together, and at most 250 ms for their
ends. A step that fails, panics or is late is one event line, the state
`part-<name>` with the reason `<step>-failed`, `<step>-panicked` or
`<step>-late`. The lead runs on. A part whose prepare did not succeed takes
no other step at all. A part whose serve or start did not succeed takes only
its end after that. A start step that is late goes on running, so the holder
tells the part when it judged that start not successful. A stop signal that comes during the start
steps is taken once they have returned or their 100 ms are over. So the
longest end of a released start, with a live terminal, is 1.45 s of the 2 s.
A part writes its own lines in one of two ways. A note is an event line of
the state `part-<name>` with a code word of the part as its reason. A journal
line goes to the holder's journal, which outlives the launch folder and its
event log: `ataniq-holder: part-<name>: <code> <key>=<value> ...`, with the
counts in key order. The code and each key are code words (lower-case
letters, digits and hyphens) and each value is decimal, so a journal line
never carries a path or a value that was read. A line whose code or key is
not a code word, or that would be longer than 1024 bytes after the holder's
prefix, is written as `bad-line`, without its counts. The line is one send on
standard error that does not wait. It is dropped when standard error is not a
socket, as the journal's stream is, or has no room, so it never delays the
holder. A line that short is sent whole or not at all, so the journal never
gets a cut line.

A drain on the authenticated control connection fences the named views and
waits for their senders to finish. The holder reports command completion
after writing the full drain receipt. An interrupted receipt leaves the fence
in place, so the daemon can retry.

### In a dev launch build

The dev launch build of the holder (`ataniq-holder-devlaunch`, built by `make
devlaunch-build`, never a release) writes the dev mark line on standard error
at every invocation, before it reads its command line, and refuses, exit 2,
with one more line, a host that carries a production marker or an executable
outside the dev folder or not named as the holder (`--version` is exempt from
the folder rule only). A release build has no such check and writes no such
line.

That build also fills the release seam with a dev-local release, so
`--managed` goes on past the checks to the handoff, the setup and the managed
half of the start sequence. The release needs, in this order: the judgement
(every result required, a not-checked assertion 10 excused and nothing else),
the holder's written `judged` answer, `start.sock` gone, no production marker
on the host, and the dev waiver read again (its digest the launch's, a phase
that allows a start, `g12-go` and, for an excused assertion 10,
`assertion-10` still listed; an expired waiver, the sunset, another machine
or other pins refuse). It then writes the event line `dev-local-release`
(reason `dev-launch-waiver`, the waiver's digest) first and releases only when
it was written. A refusal names the check and never a value. The daemon's
proof alone opens `start.sock` only while the waiver lists `pk4-client`; the
agreement opens it in every build. The release build has none of this.

A holder of this build can outlive its daemon: a lead can
[run on over a planned restart](lead-daemon.md#leads-that-run-on-over-a-planned-restart),
and its holder then serves a daemon of a newer build. The holder is not told and
changes nothing. It takes the next daemon for its own because that one proves
that it knows the launch's secret. The holder refuses a request with a member
that it does not know, so a newer daemon sends a new optional member only to a
holder whose status says that it takes it. The rules are in the section on
versions of `internal/leadholder/wire/doc.go`.

The dev launch build adds four optional parts to the managed session, in a
fixed order: first the capture (`managed_capture_linux.go`), then the inject
part (`managed_inject_linux.go`), which needs the capture's tracker, then the
interrupt part (`managed_interrupt_linux.go`), and last the record part
(`managed_record_linux.go`). The last two need none of the others. The
capture always attaches the OSC 7501
status-report hook and its tracker to the session. So the holder answers the
client's query and knows from its reports whether the client is idle, working
or showing a dialog, and the session's counters count the queries and reports.
It records only when root's capture switch for the project is on. The switch
is a regular file named by the project key in the folder `capture` of the
layout's recording switch folder. It must be owned by root, not a link and not
writable by group or others, in folders that follow the same rule. Its content
is not read. Once the start is released, the holder opens the recordings folder
and the project's folder below it without following a link. The recordings
folder must be root's and the project's folder the holder's own, and neither
may be writable by group or others. If the `capture` folder is absent, the
holder makes it below the project's folder, mode 0700. In every case that
folder must be a folder of the holder's own account, not writable by group or
others. The holder then runs the screen recorder of canary mode into a new
folder named by the launch intent:
`<recordings folder>/<project key>/capture/<launch intent>/`. The holder
keeps the `capture` folder it checked open, and the recorder makes the
launch's folder in that open folder. So a folder put at the same path after
the check is never written in. The recorder refuses a folder that exists. A
wrong folder means no capture, with one line. A start that ran past its wait
records only if it began to open the recorder before the part's end, which
then waits for that open and the recorder until its deadline. The start looks
again right before the recorder makes the launch's folder, so one that had not
begun by the end records nothing. The tracker's counts are
copied into the session's counters every second. The session takes its
counters for the final record and the exit event without a last copy, so the
counts of up to the last second can be missing there.
Each event line of the capture has the state `part-capture` and a code word as
its reason:
`capture-off`, `capture-on`, `capture-folder` (a wrong folder),
`capture-recorder` (the launch's folder could not be made), `capture-stopped`
(the recorder stopped early), `capture-screens-full` (the recorder wrote the
most screens a recording keeps, and the titles and payloads go on) or
`capture-late` (it had not finished at the end's deadline). The capture holds
everything the lead's screen showed, the text of every desk message the lead
was sent while it ran included, so it is
meant only for making test fixtures from a disposable project. No captured byte
and no path below the recordings folder goes into a log line.

The record part records the lead's raw screen stream into segment files
(`internal/leadholder/recorder`, in the format of `internal/leadrecord`) in
the project's folder of the recordings folder, `<recordings folder>/<project
key>/`. It records only while root's switch for the project, the file named
by the project key in the layout's recording switch folder, grants a length,
counted from the first segment of the project's recording period. So
recording is off unless root switches it on. The raw recording holds the text
of every desk message the lead was sent while it recorded, until its files are
deleted. The recorder's rules for the
switch, the folders, the size and space limits and the period are in that
package's documentation. The part starts the recorder once the start is
released, as one more client of the holder's own hub (`serve.Server.Record`):
it takes no ticket and no viewer slot, so the owner can view the lead at the
same time. Everything the recorder is given comes from what the start
verified: the two folders of the layout, the record's project key, role,
epoch and launch intent, the holder's own uid, root's uid and the desk
group's gid, which the part looks up before the session starts. The lookup
reads the group database. If it is late, the part is dropped with the event
line `prepare-late` only, and no journal line of the part follows. A refused
start records nothing, makes no file and writes no line of the part.

The part writes the recorder's state to the holder's journal, not to the
event log, because an ordinary close removes the launch folder: state lines
and one last line after the end, as `ataniq-holder: part-record: ended
attaches=1 bytes=1784 bytes-per-hour=1784 ... final=1 ...`. A state line is
written for the newest state code when it differs from the last one written.
A code that is replaced before the part's writer runs is not written. The
last line alone carries `final=1`, and no state line follows it. A part
without a recorder writes no last line: `desk-group` or `config` is then its
only line, and when the holder judged the start late before the recorder was
started, the recorder never starts and `not-started` is the only line. When
the writer of the state lines has not returned by the end's deadline, the
last line is left out, so that no state line can follow it. The code is the
recorder's state (`snapshot-wait`, `recording`, `no-snapshot`, `switch-off`,
`period-over`, `folder`, `start-file`, `low-space`, `disk-full`, `disk-hung`,
`disk-failed`, `not-attached` or `ended`) or one of the part's own:
`desk-group` (the desk group cannot be looked up),
`config` (the recorder refused its configuration) and `not-started` (the
start was judged late, or the end came, before the recorder was started),
each without a recorder and without counts, and `no-state` for a recorder
that has no state yet. The counts are `attaches`, `segments`, `records`,
`bytes`, `bytes-per-hour` (the bytes written in the last 60 minutes),
`early` (frames dropped before a
connection's first snapshot), `refused`, `failures` and `removed`. No line
holds a path, a recorded byte or a text of the screen. The recorder is
`snapshot-wait` from its attach until the connection's first snapshot record
is written, and `recording` from then on. The hub gives the recorder a
snapshot only at a quiet point of the lead's output, so a connection that has
written no snapshot record 30 seconds after its attach is ended with `no-snapshot`,
which is no failure, and the recorder tries again a minute later, unless the
session ended first. When the recorder fell behind and the hub dropped output,
the recorder stays `recording` and waits for the hub's fresh snapshot under the
same 30 seconds; at the bound the connection is ended with `no-snapshot`, the
segment written so far stays, and the recorder tries again a minute later. A
session
that ends before the hub's first snapshot leaves no segment and is no
failure: its lines are `snapshot-wait` and `ended`. Nothing the recorder meets refuses or
delays a start or changes the exit status. At the end the part stops the
recorder within 200 ms, inside the parts' 250 ms, and a hung disk costs the
segment's tail, never the stop. A recorder that has not stopped in time adds
`stop-late=1` to the last line. After such a late stop the last line's code
is the recorder's state at the end, which may never have been written as a
state line. A panic in the writing of the state lines is recovered and ends
them; the last line is still attempted once, under its own recover. The
recorder's own goroutines recover no panic, so a panic there would end the
holder. That is a known rest.

Exactly one recorder may use a project's folder at a time: the recorder
requires it, and so does the desk's rule that a newer header of another
launch means "not recorded". The holder runs one recorder for its launch,
but nothing stops two launches of one project from recording into the same
folder at once, and no lock is taken. The capture writes only below
`capture/` in the project's folder, where the recorder never writes, so the
two may run for one project.

The inject part gives the holder's `inject` handler a deliverer, so that the
daemon's send reaches the lead, only when the send table
(`internal/inject/sendtable`) takes the start's runtime, version, permission
mode, managed settings SHA-256 and environment SHA-256. Each comes from what
the start itself verified, never from a field a lead could write: the runtime
and the version of root's inputs, the settings digest the start checked
against the file it hashed, the permission mode of the start card, and the
environment of root's inputs file. The environment is every entry of
`agent.env`, name and value, and the terminal's `TERM`, `COLORTERM` and `LANG`,
an empty one included. `TZ` is left out, because it differs by machine and only
moves the text of a clock, and so are the variables that the profile itself
sets. The agent gets these and the profile's own variables, nothing else. The
pinned profile digest covers the names and values of `agent.env` and only the
names of the terminal's variables; the approved SHA-256 of the inputs file
covers their values. The mode counts only when
the agent's arguments are exactly the agent kit's form: after the agent's
path, `--model=`, `--effort=` and `--permission-mode=` with a value that is
not empty and the flags `--strict-mcp-config` and `--continue`, in any order
and each at most once, then a prompt last that is not empty and does not
start with `-`, with `--permission-mode=` there exactly once and naming the
card's mode. A launch without a card or a mode, with arguments not in that
form or naming another mode, or whose capture part was not taken (so the
session has no status-report hook and the part no tracker) is not sendable.
Then the handler answers `disabled` as before. Once the start is released,
the holder writes one journal line for the part: `sendable`, or
`not-sendable-` and the first check that refused it, in this order: `card`,
`argv`, `tracker`, `hooks`, `table`. The word `sendable` says that every
check of the launch passed, not that sending is on: a start that the holder
judged late writes it too, and only the holder's event log, with the line
`start-late` of the state `part-inject`, shows that sending did not stay on
(it never turned on, or it stopped at that judgement). The line says nothing
else, and a
refused start writes none, so it appears for a started lead only. The send
table has one row, a candidate, which counts only in this build: the Claude
lead as the dev agent kit starts it. A lead that differs from it in one of the
five parts takes no messages, a lead started before the kit set the visible
cursor included (see [the send table](lead-injection.md#the-send-table)).

With a match, the part turns sending on once the start was released. The
status says `takes_messages` exactly while sending is on, the start has not
been judged unsuccessful, and the session lives. This includes the time while
the service is closing or finishing, when it refuses a send as `busy`. At any
other time the deliverer writes nothing and answers `not-now`, `not-ready`,
written `nothing`. A start that turns sending on just before the holder's wait
ends, and returns just after, is judged late. Sending stops once the holder
has judged the start not successful. A delivery that began before that
judgement may still be written, through the whole fence. The holder counts
the mode only in the agent kit's own form, so no word of another option can
count as the mode. The fence's comparison with the mode on the screen still
checks the mode the lead runs in. Before the fence the holder checks, in this
order:

1. The message ID was not used before in this launch. A repeated ID writes
   nothing and is answered `refused`, `text`, written `nothing`, with the
   detail `the message id was used before`. Otherwise the ID is recorded as
   used before anything is written. The holder keeps the newest 1024 IDs of
   the launch in memory. A restarted holder is a new launch with a new session,
   and the daemon never sends again by itself.
2. The first line is exactly the daemon's header of a desk send for that ID,
   `[ataniq-msg id=<id> from=ataniq kind=desk]`.
3. The rest of the text passes the injection library's body rule, so no other
   line carries a header's marker.
4. The rest of the text has no character that draws nothing, the Unicode
   properties `Other_Default_Ignorable_Code_Point` and `Variation_Selector`.
   The desk refuses those too.

Each refusal is `refused`, `text`, written `nothing`, with a fixed detail that
repeats none of the text, and none writes a byte. Only then does the fence run.
It first takes the holder's own earlier text out of the composer, when that is
what the composer holds and the version has a removal key; no version has one yet.
Then it writes the header line first, in one bracketed paste, checks a second time
and presses one Enter. The fence compares the
card's permission mode with the mode the lead's screen shows, in the screen's
own short names, so a mode that the screen recognizer does not know writes
nothing.

For the removal the managed holder remembers one text: what its fence pasted last
in this launch, header included. With it go whether the composer showed it as a
marker, with how many lines, and whether a removal of it stopped half way. Each
new paste takes its place, whatever the outcome was. A submitted message is
remembered too, because the client can put it back into the composer after an
interrupt. A refusal of the four checks above changes nothing of it. When a removal
has begun and the composer is then empty, the holder forgets the text. It is held
in memory only and goes with the holder, so a new launch starts with none. It is
never logged, and no answer, detail or error holds it. The conditions of a removal
are in
[the injection guide](lead-injection.md#removing-the-callers-own-text).

A composer that holds text which is not removed is answered `not-now`,
`composer`, written `nothing`, and no byte was written. The text is not the
holder's own, or the version has no removal key. Today every text gets this answer,
the holder's own too. The answer needs a lead that is idle in all else: one that
works, or whose screen cannot be read, is still answered `not-ready`, and one with
a dialog `blocked`.

An answer can carry `keys`, the number of removal keys that were written before it.
Then `nothing` means that nothing of this message was written. When a check refuses
after the keys, the answer is `not-ready` or `blocked` with their number, and the
next send goes on from there. A refusal and the answer `composer` never have keys.

The holder of canary mode does none of this. It remembers no text, removes none,
and answers `not-ready` for a composer that holds text.

### Interrupt in a dev launch build

The interrupt part (`managed_interrupt_linux.go`) gives the holder's
`interrupt` handler an interrupter, so that a request of the daemon can stop
what the lead does now while the lead keeps running. One request writes one key
once, or nothing, and the holder never tries again by itself.

The key is Escape, the one byte 0x1B. Both recognised clients name it on their
screens as the key that interrupts a running turn, and a dialog names it as the
key that cancels, so it approves nothing. Ctrl+C is not used: the holder holds
it back while the terminal would turn it into a signal, and in a client in raw
mode it is a key whose repetition can end the client.

A client can put the interrupted message back into its composer. A message is
then not sent, because the fence pastes only into an empty composer, and the
holder answers `composer` (see [why nothing can be
sent](lead-injection.md#why-nothing-can-be-sent-until-a-person-acts)). No key of
the desk clears a composer. The way out is to stop the lead and start it again.
On a version with a removal key the next send could take the message out, if it
was the holder's last paste; no version has one yet. One recorded screen shows
this, of a turn that was interrupted before any answer. How else an installed
client build reacts to the key, later in a turn, in a dialog and in what its
composer then holds, is still to be shown at a sitting.

The holder checks only that the injection library has recorded screens of the
start's runtime (`internal/inject/versions`), at any version. It does not check
the version, the permission mode, the settings or the send table, so a lead
that takes no messages can be interrupted too. It reads no screen and does not
wait for an idle client, since a busy or unrecognised screen is the reason to
interrupt. Once the start is released, the part writes one journal line,
`interruptible` or `no-interrupt-runtime`.

The status says `takes_interrupt` while the part is on: from the released
start until the start is judged unsuccessful or the session ends. The holder
looks at this again right before it writes. The status also stops saying it
when the lead's input is broken, which never mends. The key takes the input lock, as a
send does, so it never lands inside a paste. The holder waits at most one
second for the lock, and the write must be done within half a second from then.
The lock then stays held for 150 ms more. A terminal reply and a paste start
with the same byte as the key, and the gap keeps the client from reading the
two as one sequence. The key is not input of the owner's, so it does not hold
back a later send.

The holder answers `ok` when the key was written. That says nothing about what
the client did with it. The other answers are:

- `disabled`: this holder writes no interrupt key now. The part is off, or the
  build has none.
- `busy`: nothing was written. The holder is closing, a delivery or another
  interrupt is running, the lock was not free in time, or the lead's input is
  closed or broken.
- `interrupt-unproven`: it is not known whether the key was written.

## Input rules

All bytes to the agent pass through one input lock, from four sources: the
writer, the holder's own terminal replies, and, in the tagged builds that have
them, an injection and the interrupt key. The interrupt key is written beside
the filter that holds back signal keys, not through it.

- One writer and one read-only viewer, nothing else. A writer ticket is issued
  only while there is no writer and no other writer ticket is waiting to be used
  (a ticket waits up to 30 seconds), and there is no takeover. `release-writer`
  removes the writer: it becomes the viewer if there is none, and is otherwise
  closed. The cockpit shows a notice, and the event log records the change.
- Input, paste and resize from the viewer are refused with a notice and counted
  (`viewer_input_refused`). Only the writer sets the size. The viewer draws the
  holder's size, cropped or padded.
- Ctrl+Z (0x1A) is never forwarded. The writer gets the notice
  `Ctrl+Z is not sent to the session`.
- While the terminal has ISIG set (cooked mode), the holder also holds back the
  bytes that the terminal's settings give to its interrupt, quit and suspend
  characters, read at every writer input. Agents run in raw mode, where 0x03 is
  an ordinary byte and is forwarded. A held key is counted
  (`held_keys_suspend`, `held_keys_signal`) and logged by kind and count, never
  as the byte.
- Paste: the console sends the text in one piece; the holder takes the held
  keys out of it as it does for typed input (Ctrl+Z, and in cooked mode the
  signal bytes), removes every paste-end sequence from it and wraps it in paste
  markers when the agent has turned on bracketed paste (mode 2004). When the
  agent has not, the text is written as it is, less what was taken out.
- Terminal replies (device attributes, cursor position, mode queries, colours)
  come from the holder's emulator only. The attach client discards its own
  replies, so a console never types answers into the session. The colour queries
  (OSC 10, 11 and 12) are answered with the colours the writer's console sent when
  it attached, else white on black. Replies that wait for the input lock are
  bounded at 64 KiB; one that does not fit is dropped and counted.
- A fence (the critical section an injection runs in) takes the same lock for
  its whole length. Writer input waits for it, in the order it arrived, and is
  delivered when the fence ends, unless a write inside the fence failed: that
  breaks the input like any failed write, and the held input is refused. The
  emulator's replies wait in their queue.
  While a fence holds the lock the holder keeps reading the terminal but does
  not apply the output to its screen until the fence says so, so that what the
  fence reads and what it writes follow each other with nothing between; it
  holds at most 4 MiB, and when that is full it waits and drops nothing
  (`held_output_full`).
- OSC 52, the clipboard sequence, is dropped and counted
  (`clipboard_requests_blocked`, `clipboard_blocked`). Nothing the agent prints
  reaches the outer terminal's clipboard.
- Input broken: if a write to the agent fails or times out (5 seconds), a prefix
  of it may have been delivered, so the holder writes nothing more from any
  source, and later input is refused (`input_refused`). `input_broken` in the
  counters is then 1. The agent keeps running and the holder keeps reading. The
  only way out is `stop` and a new start.

## Caps

Everything a hosted program prints is untrusted, so the holder bounds what it
keeps. A cap that is hit is counted, not silent.

| What | Cap | Counter when hit |
| --- | --- | --- |
| Screen | 500 columns by 200 rows at most, 20 by 5 at least; a size outside is clamped | none; the size in force is in `status` and in the Size frame |
| Title | 256 bytes | `titles_cut` |
| Grapheme cluster | 64 bytes kept for a cell; the rest of the cluster is dropped | `cluster_bytes_dropped` |
| Recorded modes | a fixed table of 33 mode numbers; setting or resetting another is ignored | `modes_ignored` |
| Hyperlink | URL 2048 bytes, parameters 256 bytes; a longer link is dropped | `links_over_length` |
| Live links | 256 distinct links on each screen; text under a further link is drawn without it | `links_over_limit` |
| OSC, DCS and APC string data | 64 KiB a string; the rest is dropped | `strings_truncated` |
| Repeat (`CSI n b`) | a count over two lines and two characters is done in bulk or cut | `repeats_cut` |
| One PTY read | 64 KiB; a longer burst is several chunks | none |
| Terminal replies waiting for the input lock | 64 KiB | `reply_dropped_chunks`, `reply_dropped_bytes` |
| Output the reader holds while a fence has the input lock | 4 MiB; the reader waits for room and drops nothing | `held_output_full` |
| Connections | one writer and one viewer; at most 4 connections waiting for their Hello; at most 4 tickets waiting for their Hello, and in practice 2, because the holder keeps one ticket for each place; 8 control requests at once | `attach_refused_busy` (the place is taken), `attach_refused_handshake_full`, `control_refused_other` (a control request that is refused, a ticket refused with `busy` and the 8-request cap included, and a request that cannot be read; a wrong epoch and a peer that is not the daemon have counters of their own, and a refused `inject` is logged but not counted, except in a build with the `ataniq_canary` or the `ataniq_devlaunch` tag whose holder has a deliverer (canary mode with `--inject`, and a dev launch managed holder whose start the send table takes): there the `busy` and `bad-request` refusals of `inject` are counted here) |
| Send buffer | 1 MiB of output for each client, plus one queued snapshot outside it | `resyncs`, `too_slow_disconnects`, `stalled_disconnects` |
| Frame payload | 64 KiB from a client, 1 MiB from the holder, 64 KiB on the control socket | `bad_frames`; the connection is closed |
| Snapshot frame | 19 MiB | the snapshot is not taken (`snapshot_errors`) |
| Scrollback | none, on either screen | not applicable |
| Last screen in the final record | 256 KiB | `final_screen_truncated` |
| Event log | 4 MiB a file, one rotation; 16 KiB an event; a queue of 512 events | `events_dropped`, `event_log_errors` |

The snapshot frame is 19 MiB where the design said 16 MiB. The design counted
one screen. A snapshot carries both screens, the main and the alternate, and the
largest the format can hold for the largest pane (a cluster of 64 bytes and a
style of its own in every cell, 256 links of the longest size on each screen) is
18 991 628 bytes (18.11 MiB). That bound is stated in
`internal/terminalconsole/sessionpane/snapenc.go`, and a test in that package
computes it field by field, builds the largest state and checks it. The frame's payload is capped at
the next whole MiB, 19 MiB, which holds the 8-byte position and a snapshot of up
to 19 MiB less 8 bytes; the same test checks that the pane's constant and the
frame's agree.

A hit cap of the pane shows in the `status` answer while the holder runs and
in the wire `Exit` frame an attached client gets when it ends; the final
record and the `exit` event do not hold the pane's cap counters. The
session's own counters are in all four places, always listed, with zeros, and
so are the pane's `alt_screen_on` and `alt_screen_off` below. The attach
service's counters (`attach_refused_*`, `resyncs`, `bad_frames` and the like) are listed
only after their first hit.

Two of the pane's counters are not caps: `alt_screen_on` and `alt_screen_off`
count the times the emulator entered and left the alternate screen (a repeated
set or reset in the same state is not counted). A session that draws a
fullscreen interface enters it once, soon after its start, so `alt_screen_on`
above zero says it did; a session that draws on the main screen leaves both at
zero. The inject fence reads only the alternate screen, so these two numbers
tell why a screen was not read.

### What is still slow

The holder bounds how much it keeps, and not every way an agent's output can
make the emulator spend time. The whole-screen clears, the full reset, the
alternate-screen switches and the scrolls of a whole region cost the lines they
change and not every cell of the screen. Output that scrolls a region with left
and right margins set (mode 69) is still slow: on the largest screen (500 by
200) a line feed at the bottom of such a region takes about 1 ms, so 64 KiB of
line feeds, which is 64 KiB of PTY read, can take about a minute, and a slice
of 4 KiB about 4 s. Other scrolls in a margin region take 7 to 22 s for 64 KiB.
The figures and the cases are in the NOTICE of the patched emulator,
`third_party/patched/x-vt/NOTICE.md` (patch 15). A program that sets those
margins is rare, and nothing bounds this yet.

The holder feeds the output to the emulator in slices of at most 4 KiB and
releases its output lock between two slices. An attach, a snapshot or a resize
therefore waits for one slice, not for the whole chunk of up to 64 KiB. A slice
that holds the lock for longer than 250 ms is counted in `slow_output_slices`,
so that a stall is not silent. The reading of the agent's output, and with it
the position of the Output frames, still advances only as fast as the emulator
takes the slices.

## Evidence

**The event log**, `events.jsonl`: one JSON line for each event, with a time, a
sequence number, a kind and a name. The names are `start`, `exit`, `attach`,
`detach`, `writer-change`, `resize`, `state`, `inject`, `refusal`, `counters`,
`check-mismatch`, `resync` and `key-held`. A line carries codes and identities
only: the role and epoch, the client's name, process ID and command line, sizes,
a reason code, counters, the command ID of a control command, the three facts,
and on the `start` event the holder's build identity as one token, the member
`build`: `module:version:rev=REVISION` (`rev=none` for a build without a VCS
revision), with `:modified` for a modified checkout, in the characters
`A-Z a-z 0-9 . _ : / + = -` (any other becomes `_`). The token is at most 463
bytes (a module path of 256, a version of 128 and a revision of 64), and the
log keeps it whole, so the revision at its end is never cut. It
holds no keystrokes and no output text; the logging API has no field
that could take them. Its sequence number starts at 1 in each holder process, so
a restart shows as the number going back to 1. An event is one write and
survives a crash of the holder, but is not synced to disk each time.

In a build with the `ataniq_canary` or the `ataniq_devlaunch` tag, whose holder
was given a deliverer (canary mode with `--inject` gives one, and so does a dev
launch managed holder whose start the send table takes; a build without a tag
has none), an accepted `inject` request logs up to three `inject` events, each
with the message ID, the command ID and the SHA-256 of the text in hex, never
the text: one with the outcome `started`; one with the answer, its outcome and
reason and the state `written-` and how much of the message was written,
followed by `_keys-` and their number when removal keys were written before it
(`written-nothing_keys-3`); and a third, only when the deliverer returned after
the holder had already answered `uncertain`, whose outcome is `late-` and the
outcome the deliverer reported, with the same state (`late-invalid`, without a
state, for a result the wire cannot carry). Only a dev launch managed holder can
write keys. Before the deliverer is called the holder checks that the first line
of the text starts `[ataniq-msg id=<message id> ` for the same ID, and answers
`bad-request`, with nothing written, when it does not. See [the canary slice
guide](canary-slice.md#the-result-and-its-evidence).

**The final record**, `final.json`, is written once at the end of the session,
after the waits are over. The holder syncs a temporary file, renames it to
`final.json` and syncs the state directory.

- The record gives the three lifetime facts.
- When available, the direct child's status includes how it exited
  (`exit`, `signal` or `unknown`), the code or 128 plus the signal number,
  the signal's name and whether it dumped core.
- The last screen is saved as text, cut at a row boundary at 256 KiB, with
  its size and the output position it stands for.
- The counters reflect the end of the session.

The last screen is output: it can hold anything the agent showed, including a
secret. The file is mode 0600 and is not the event log.

**The three facts** are kept apart, each `yes`, `no` or `unknown`:

- the terminal stream ended (the kernel said so). `no` also covers a stream that
  did not end within 2 seconds of the exit of the child, because a grandchild
  that still holds the terminal keeps it open;
- the TUI exited: the direct child of the holder;
- the agent's process tree is gone. `unknown` when the 5-second wait ran out.

The managed holder adopts a terminal. It has no direct child, so it records
`unknown` for both `tui_exited` and `tree_gone`, omits the child status
and sets `tree_method` to `none`. When it is stopped while the terminal is
open, it waits up to 1 second for the stream to end, not 2.

**Shutdown and exit status.** A visible `final.json` can still have uncertain
durability if the holder failed to open, sync or close the directory after
the rename. The file stays in place. After the session ends, `Session.Final`
returns the record along with any errors writing it or syncing the event log
after the exit event.

The managed holder checks `Session.Final` after closing the session, even
on a setup or start refusal after the session began. Scratch and canary
holders check it when the attach and control service returns and also check
a separate final sync of the event log. If any of these checks fail, the
holder prints `cannot confirm that the final record and event log are durable`
on standard error. It changes a successful exit from 0 to 1 and keeps any
earlier failure status, including 2 for managed `serve-ended`.

The holder exits 0 on clean shutdown, 1 on holder failure, 2 on usage or
start-up refusal and 3 when the role is already held. In canary mode it exits
4 when the sandbox start sequence refuses or fails.

**The two proofs of "process tree gone"**, named in the final record
(`tree_method`, and `tree_proof_is_weaker` for the second):

- `cgroup`, used when the holder starts in a control group that holds only
  itself and has no child group (unit mode). The tree is gone when that group
  and every group below it hold nothing but the child, and no live process is
  left in the child's session.
- `session`, the fallback (`--direct`, or any other case where the holder
  shares its group). The tree is gone when no process is left in the child's
  session. It is weaker: a descendant that starts its own session escapes it.

The limits of both: the walk is not atomic, and a process that is allowed to
write `cgroup.procs` can move between groups during it, or leave the unit (for
example into a transient scope it starts with `systemd-run --user`), so the
cgroup proof is strong only for an agent that cannot migrate. A scratch agent
runs as you and can. Read "tree gone: yes" as "nothing the holder could see is
left", not as proof about a hostile program. The direct child is also not reaped
when it exits, so that its process ID and session ID stay unused until the tree
is proven empty: a `defunct` child in a process listing after the agent exited is
expected.

## Attach protocol in brief

`internal/leadholder/wire/doc.go`, with the package it documents, is the
authority; this is the shape.

A frame is one type byte, a four-byte big-endian length and the payload.
Structured payloads are JSON, decoded strictly; output, input and snapshots are
binary. An unknown type, a payload over its cap or a payload that does not
decode closes the connection; there is no error frame.

| Client to holder | Holder to client |
| --- | --- |
| Hello (version, ticket, name, size, colours) | Welcome (version, role, lead, epoch, runtime, caps) |
| Input | Snapshot, Output (start position and raw bytes) |
| Paste | Modes (the full mode set, on every change) |
| Resize | Size, State (the three facts, idle, title), Role (who writes) |
| Detach | Check (a digest at a position), Notice, Exit (the final record) |

The flow:

1. The console sends a Hello with its ticket within 5 seconds. The ticket is
   used up by the first Hello that presents it, valid or not, and the peer must
   be your user. A refusal is a Notice (`refused-ticket`, `refused-busy`,
   `refused-version`) and a close.
2. The holder sends a Welcome, then a Snapshot of the visible screen and
   everything an emulator needs to go on from it, taken only when the parser is
   between sequences. With synchronized output on, it waits up to 150 ms for the
   frame to end and else takes the last complete one. After 1 second without a
   point the client gets a `snapshot-waiting` notice. A client gets the visible
   screen only; there is no scrollback. After 5 seconds without a point, as when
   the lead hangs in the middle of a sequence, a viewer gets a still picture: a
   Snapshot of what the screen shows now, with its Modes, Size, State and Role
   and no Check. No output follows it. At the next point the viewer gets a
   `resync` notice and a fresh Snapshot. A writer and the holder's recorder get
   no still picture. The holder counts the pictures as `still_pictures`.
3. Output frames follow, each carrying the position (the count of PTY bytes
   before it), so the client can tell that none is missing. Modes decides what
   the console asks of the outer terminal (mouse, paste, focus); the console's
   own emulator does not.
4. After a snapshot, and then every 5 seconds, the holder sends a Check. The
   client compares the digest of its own cells, cursor, modes and title. A
   mismatch, or a gap in the positions, makes the client detach and attach
   again with a new ticket: run `ataniq-scratch ticket` again. The mismatch is
   counted and logged. An Exit frame ends the pane and the client for good.
5. A slow client never stalls the PTY loop. When its buffer is over 1 MiB, its
   queued output is dropped, it gets a `resync` notice and one fresh snapshot. A
   second overflow within 10 seconds, or an overflow before the snapshot was sent,
   disconnects it with `too-slow`. A client that takes no bytes for 30 seconds is
   disconnected as `stalled`. A writer that disconnects leaves the lead without a
   writer, and nothing is typed on its behalf.

## Measuring idle holder wakeups

Run the opt-in measurement from the checkout root on a Linux coordinator with
PTYs and private Unix sockets. Record the checkout revision alongside the output.

```sh
make doctor
git rev-parse HEAD
ATANIQ_MEASURE_WAKES=1 sh scripts/go-tool.sh test -count=1 -v -run '^TestMeasureHolderWakes$' ./internal/leadholder/serve/
```

Each of the four cells runs for 60 seconds. Set `ATANIQ_MEASURE_INTERVAL` to a
positive Go duration to change that window. Allow time for four windows plus
setup when selecting a longer Go test timeout. The one or eight canary holders
share a test process. Each has private sockets and a quiet fake agent on its own
PTY. Each attached holder has one console attach client reading frames as its
writer. Sampling starts two production poll intervals after setup, once every
attached client has restored its initial snapshot.

The table and final JSON line give raw counts and wakes per second for each
holder and the group. A temporary Go build overlay counts the timekeeper's
timer and kick, the sender's wake channel and the canary counter pump's ticker.
The timer column covers the hour timer with no client and the poll or check
deadline with a client. The holder polls lifetime facts at 100 ms while a
console is attached, and only at its recorder's slower wakes while the recorder
is its only client. A facts poll occurs inside a timekeeper wake and is counted separately
from the wake total. Rates cover those holder goroutines only.

## What needs a check before anyone relies on it

The automated tests use a fake agent, fixtures and fake process trees. None of
the following has been qualified, and each needs an attended or qualification
check first:

- real agents (`claude`, `codex`) on the patched emulator: their output, their
  mouse, paste, focus and colour handling, and the check digests under real
  load;
- key encodings: Shift+Enter (the four choices of `--shift-enter`), Ctrl+Enter,
  Ctrl+Tab, Ctrl+Backspace, Alt combinations and a lone Escape, each against
  each agent;
- a long run: the design asks for 72 hours with periodic output, with memory and
  file sizes staying under the caps above;
- unit hardening: the unit sets only the properties listed under
  [Unit mode and direct mode](#unit-mode-and-direct-mode); the rest of the design's
  hardening is untested;
- the cgroup proof on a real delegated unit: the tests use a fake `/proc` and a
  fake cgroup tree;
- the console in the terminals and over the SSH paths that
  [the console guide](terminal-console.md) names, with a live session.

Sandbox qualification still comes before any Ataniq-managed lead. See
[the host manual](qualification-host.md) for the qualification infrastructure.
