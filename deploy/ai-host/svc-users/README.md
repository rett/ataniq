# The service-user layout check on an AI host

The managed path runs the home, the daemon, the launcher, the render broker with
its witness, and each project's holder and workload under accounts of their own, in groups of their own, behind
root-owned files, folders and sockets (N2 section 4). `svc-users.sh` is the
read-only check of that layout. It creates nothing, changes nothing and starts
nothing: it runs no `systemctl`, `busctl`, `systemd-run`, `loginctl`, `sudo`,
`su` or `runuser`, in any mode, and it never starts a managed lead, a unit or
any process of the managed path. Every change is yours, by hand. It prints
plain steps for you, never an edit command.

The layout this check judges is written by its companion, `install.sh`, the
install kit of the same folder: from a names file it plans the accounts,
groups, folders, `tmpfiles.d`, `sysctl.d` and `modules-load.d` files, units, slices, launcher
files and trust root, and applies a plan only as root and only with the digest
you confirm. Its guide is [INSTALL.md](INSTALL.md); run this check after it.

You run it at sitting S5, as root, on each AI host, after the accounts, the
groups, the folders, the trust root, the instance and digest files and the desk
socket unit are in place. Agents never run `--check`; they run only
`--self-test`.

## Before you start

- **Install the script as root's own regular file.** Your checkout is writable
  by the everyday user, so an agent session could change the script before you
  run it, and a link in the checkout could later point anywhere. Never run it
  from the checkout as root, and never copy the checkout's tree. As root, make a
  fresh folder only root can use (`mkdir` fails when it is already there: then
  choose another name), and install the one file:

  ```sh
  mkdir -m 0700 /root/svc-users-new
  install -m 0500 /PATH/TO/CHECKOUT/deploy/ai-host/svc-users/svc-users.sh /root/svc-users-new/svc-users.sh
  sha256sum /root/svc-users-new/svc-users.sh
  ```

  `install` writes a new regular file with the script's bytes, whatever the
  checkout's path is. Compare the hash with the one you took of the reviewed
  commit on a machine agents do not use (for example `git show
  COMMIT:deploy/ai-host/svc-users/svc-users.sh | sha256sum` on the laptop),
  typed by hand: they must be equal. Then read
  `/root/svc-users-new/svc-users.sh`, and run only that copy. The script is one
  self-contained file; it needs nothing beside it to run `--check`.
- **Run it with `/bin/sh`.** The script sets `PATH` to the system folders
  (`/usr/sbin:/usr/bin:/sbin:/bin`) before its first external command, so no
  program of a folder the user may write stands in for one of its tools. It
  needs `awk`, `find`, `grep`, `sort`, `stat`, `sha256sum` and `tr` of GNU
  coreutils and findutils, and runs on Linux only.
- **Know what it reads.** `/etc/passwd` (and whether the home of each render account is `/`, never
  the home itself), `/etc/group`, `/etc/shadow` (only the
  class of each `ataniq*` account's password field, never the field), the
  subuid and subgid files, `/etc/login.defs`, the lingering folder, the stat of
  each checked path and of every folder above it, the files of
  `/usr/lib/ataniq`, the digest and instance files, the system unit folders,
  the polkit rule folders and the Yama setting. It reads no secret, no key and
  no state of the home, the daemon, the launcher, the render broker or its
  witness.

## Steps

### A. Self-test (optional)

Do, as the everyday user, in the checkout:
`sh deploy/ai-host/svc-users/svc-users.sh --self-test`

You see a `self-test: ok CASE` line for each case, then `self-test: ok, N
checks; it read only the fixtures, in place, ran no collector on the host, and
wrote nothing`.

It proves: the report of each case in `self-test/` is exactly its
`expected.txt`, every finding and every stop included. A case is a saved
listing of a host (`clean/host.txt` is a whole one, which passes) or a patch of
it (`patch.txt`: lines `- LINE` that remove one exact line of the clean
listing, and lines `+ LINE` that add one). The self-test runs unprivileged and
refuses root; it reads the fixtures in place (a fixture file that is a link is
refused), applies a patch in memory and writes nothing.

If it does not work: a `FAIL` line names the case and shows what it expected and
what it got.

### B. Check

Do, as root: `/bin/sh /root/svc-users-new/svc-users.sh --check`

You see, in this order:

- `== listing`: what the check read from the host, one record per line after
  `  | ` (the records are in "The listing" below);
- one section for each judge, with its `finding:`, `stop:`, `note:` and `check:`
  lines;
- `== by hand, for the owner`: one step in plain words for each kind of finding
  or stop, with the step of this README;
- `== summary`: `findings: N; stops: N` and the `result:` line, `clean`,
  `findings remain` or `STOPPED`.

The check reads the host once into the listing, and then judges only the
listing. It never prints the password field of an account, nor the home folder
or the comment of an account, which can hold private names.

### C. Fix, then check again

Fix each finding by hand, from its step below, and run the check again until it
is clean. A stop means the check could not see everything: a run with a stop is
never clean (exit 3), whatever else it says.

### D. Check again once the home and the daemon have started

The gate socket of the home exists only after the home has been enrolled and has
first started, and the daemon makes nothing until it runs. So the first check at
S5 prints a `note:` for each socket that is not there yet. Once the home and the
daemon have first started (after enrollment), do, as root:
`/bin/sh /root/svc-users-new/svc-users.sh --check --require-sockets`

With `--require-sockets` an absent socket is a stop (step 52) instead of a note,
so a clean run says every socket is there with the owner, group and mode of the
layout.

### E. Answer a polkit stop (`--polkit-read`)

When the check stops on a polkit rule file that mentions systemd1 and names no
Ataniq account (step 53), it prints the file's SHA-256. Read the file as root.
If it grants nothing to a service or desk account, answer with that digest, as
root:
`/bin/sh /root/svc-users-new/svc-users.sh --check --polkit-read SHA256`
(once for each file; the option can be repeated). The answer is for that exact
content: a digest that matches no file that needs one is only a note, and the
stop stays for any other file. It never makes the check accept a rule that
mentions an Ataniq account.

## The listing

One record a line, with a fixed first word (blank lines and lines that start
with `#` are ignored):

| Record | What it says |
|---|---|
| `instance INST16` | the one `/etc/ataniq/launcher/instances/*.conf`, by its name without `.conf`; `instance none` or `instance many` when there is not exactly one |
| `passwd NAME:UID:GID:SHELL` | every line of `/etc/passwd`, without the comment and the home folder |
| `pwhome NAME root\|other` | for `ataniq-render`, `ataniq-render-witness`, `ataniq-render-anchor-relay` and `ataniq-render-egress` only: `root` when the account's passwd home is `/`, which the install sets, and `other` when it is anything else (the home itself is never listed) |
| `pwclass NAME CLASS` | the class of an `ataniq*` account's password field: `star` (`*`), `bang` (`!`, `!!` or `!*`), `empty`, `hash` (anything else, a locked hash `!$...` too) or `missing` |
| `group NAME:GID:MEMBERS` | every line of `/etc/group` |
| `subuid NAME:START:COUNT`, `subgid ...` | every line of `/etc/subuid` and `/etc/subgid` |
| `logindefs KEY N` | `SYS_UID_MIN` and `SYS_UID_MAX` of `/etc/login.defs`, when it names them |
| `linger NAME` | each entry of `/var/lib/systemd/linger` |
| `stat KIND UID GID MODE PATH` | KIND `d`, `f`, `l` (link, never followed), `s` (socket) or `o`; MODE octal with the special bits, from `stat -c %a`; `missing - - - PATH` or `unreadable - - - PATH` when the path cannot be read; every folder above a checked path is listed too; the render state folders `/var/lib/ataniq-render` and `/var/lib/ataniq-render-witness` and the render run folders `/run/ataniq-render`, `/run/ataniq-render-witness` and `/run/ataniq-render-operator` are checked paths, and a `stat` record of each is one every host has |
| `digest HEX NAME` | the SHA-256 of each regular file of `/usr/lib/ataniq` |
| `pinned HEX NAME`, `pinbad N` | each line of the digest file, and a line that is not in `sha256sum` form |
| `instkey KEY VALUE` | the `authority` and `incarnation` lines of the instance file |
| `unit KIND PATH [-> TARGET]` | each `ataniq*` entry, each link to an `ataniq-m2-` name, a `socket.d` directly in a search path when it is a link, and each link directly in a search path whose name ends in `.socket` and whose target holds `ataniqd-desk.socket` or `ataniq-launcher.socket` (a second name of the unit, not resolved or opened), in the system unit search paths |
| `globaldropin PATH` | each file under a `service.d` folder there, and each `*.conf` file or link, except a link to `/dev/null`, under a `socket.d` folder directly in a search path |
| `sockunit KEY VALUE` | the `[Socket]` lines of `ataniqd-desk.socket` (none when `/etc/systemd` or `/etc/systemd/system` is a link), read as systemd reads them: blanks at either end of a line are stripped (an indented `ListenStream` or a tab-indented `SocketMode` is listed, and judged), blank lines and lines starting with `#` or `;` are skipped, a key starts with a letter and holds letters, digits, dashes and underscores, and an empty value is `-`; a unit that is a link is not read, and only its `unit l` record shows it; a line of that section that is not `KEY=VALUE` or ends in a backslash, and a section header that is not closed, is a `badline sockunit N` (a stop) |
| `polkit SHA256 SYSTEMD1 ATANIQ PATH` | each polkit rule file, with whether it mentions `org.freedesktop.systemd1` and `ataniq` |
| `yama N` | the Yama ptrace scope, or `yama missing` |
| `badname PATH`, `badline WHAT N` | something the check could not list safely or parse |

`sh deploy/ai-host/svc-users/svc-users.sh --self-test --tree DIR` prints the
listing `--check` would make if the folder DIR were `/` (it refuses `/` itself);
the tests use it on trees they make.

## What the check looks at

### Accounts and groups (section 4.1)

The accounts are `ataniq-home` (the home), `ataniqd` (the daemon),
`ataniq-render` (the render broker), `ataniq-render-witness` (its witness),
`ataniq-render-anchor-relay` (its anchor relay), `ataniq-render-egress` (the
managed leads' egress proxy), and for each project `ataniq-hNN` (its holder) and
`ataniq-wNN` (its workload), the two digits NN pairing them. The groups are `ataniq-homegate`, `ataniq-launch`,
`ataniq-desk` and `ataniq-render-gate`, and each account's own group. Desk accounts (`ataniq-desk-*`) are
checked here only for the groups they are in: their shell, keys and session
rules are the desk kit's.

A group's members are its member list plus every account whose primary group is
that group. The check refuses:

- an account whose number another account has (DuplicateUID), or whose own group
  shares its number with another group (DuplicateGID);
- a number in the range systemd gives to dynamic users, 61184 to 65519, or
  outside the system range that `login.defs` names (101 to 999 when it names
  none), or 0;
- a number inside any `/etc/subuid` range, or a group number inside any
  `/etc/subgid` range;
- a login shell other than `nologin` or `false`; a password field other than `*`
  or `!`; lingering;
- a missing `ataniq-home`, `ataniqd`, `ataniq-render`, `ataniq-render-witness`,
  `ataniq-render-anchor-relay` or `ataniq-render-egress`; a holder without its workload or the
  reverse (no pair at all is only a note: root adds projects later); another
  account that starts with `ataniq`;
- a primary group that is not the account's own;
- a render account whose passwd home is not `/` (the install gives it no home
  folder: the broker and its witness keep their state in folders under
  `/var/lib`, see "The state folders of the render broker and its witness");
- the daemon outside `ataniq-homegate` or `ataniq-launch`, or in any other
  group; anyone but the daemon in those two groups; any account but a desk
  account in `ataniq-desk`; the daemon in a holder's or a workload's group; a
  holder in a workload's group or in the daemon's; anyone but the owner in the
  group of `ataniq-home`, the daemon, `ataniq-render`, `ataniq-render-witness`,
  `ataniq-render-anchor-relay`, `ataniq-render-egress`, a holder or a workload; a service or desk account in `wheel`, `sudo` or `admin`;
  any other group a service account is in. The render accounts have no group
  beside their own;
- a missing `ataniq-render-gate` (RenderGateGroupMissing), and any member of it
  at all, a service account or any other (RenderGateExtraMember): the group
  that may reach the render broker's gate socket has no member, ever: a
  workload gets it per start, not by membership.

### The state folders of the render broker and its witness

`/var/lib/ataniq-render` and `/var/lib/ataniq-render-witness` hold the state of
the render broker and of its witness, each private to its own account. Each must
be a folder owned by that account, with the account's own group and mode 0700.
A missing folder is a finding. A folder whose `stat` record is not in the
listing is a stop, not a finding: the check could not see it. A folder's owner
is judged only when the account and its group exist, so a missing account shows
up as its own finding first (step 9). The passwd home of each render account is
judged too: it must be `/`. All of these are step 33.

### The render broker's gate group and run folders

Phase base of `install.sh` also installs the units of the render broker, of its
witness, of its anchor relay and of the egress proxy, makes the
render gate group and writes the three render run folders into its `tmpfiles.d`
file ([INSTALL.md](INSTALL.md), "The render broker's units"):

- `ataniq-render.socket` and `ataniq-render.service`, the broker: `render.sock`
  in `/run/ataniq-render`, `root:ataniq-render-gate` 0660;
- `ataniq-render-operator.socket`, the broker's operator socket, root's alone:
  `operator.sock` in `/run/ataniq-render-operator`, `root:root` 0600, inherited
  by `ataniq-render.service` (the only way a provider key enters the broker,
  an `enter_key` request, which root sends with `ataniq-render key enter`);
- `ataniq-render-witness.socket` and `ataniq-render-witness.service`, its
  witness: `witness.sock` in `/run/ataniq-render-witness`,
  `ataniq-render-witness:ataniq-render` 0660;
- `ataniq-render-anchor-relay.service`, the broker's anchor relay, which makes
  its own socket and run folder;
- `ataniq-render-egress.socket` and `ataniq-render-egress.service`, the managed
  leads' egress proxy: a TCP port on 127.0.0.1, with no socket file and no run
  folder.

The kit installs them and never starts or enables them; they stay disabled and
stopped until a reviewed release installs `ataniq-render` and
`ataniq-render-witness` in `/usr/lib/ataniq`, and the egress proxy's two until a
release whose managed network policy has an egress proxy.

`ataniq-render-gate` is the group that may connect to the broker's socket. It
has no member, and no one joins it: a workload gets it as one supplementary
group at each start, from the launcher, only when its managed inputs file
names `sources.render_gate_dir`, and the gate peers file still decides who the
broker admits. The check refuses a missing group (step 54) and any member of
it, a service account or any other (step 55).

The run folders come from `tmpfiles.d`, not from the socket units (neither sets
`DirectoryMode=`): `/run/ataniq-render` is `root:ataniq-render-gate` 0750, so
only the gate group's members (and root) reach the broker's socket, and
`/run/ataniq-render-witness` is `root:ataniq-render` 0750, so only the broker's
account (and root) reaches the witness's. `/run/ataniq-render-operator` is
`root:root` 0711: the broker searches it to check the operator socket by its
path, and only root lists or writes it.

The check judges the three run folders: each must be a folder (not a link) of
root with that group and that mode exactly; a missing one, or one with another
owner, group or mode, is step 56. A folder whose `stat` record is not in the
listing is a stop (step 47). A folder's group is judged only when its group
exists, so a missing `ataniq-render-gate` or `ataniq-render` shows up as its own
finding first. The check does not judge the render units or their sockets yet.

### The render packs folder (not judged yet)

`/etc/ataniq/render-packs` holds the render broker's packs: the hosts a job may
reach and the pricing rules. Phase base of `install.sh` makes it `root:root`
0755 and empty ([INSTALL.md](INSTALL.md), "The render broker's units"); it is
root's configuration, outside the broker's state folder, so the broker's
account can read it and never change it. The owner installs each pack there by
hand as root, one folder per pack, every folder and file owned by root, none
writable by its group or others, no link and no file with a second link; the
broker refuses the whole folder otherwise. This check does not judge the folder
or the packs in it yet.

### The render gate peers file (not judged yet)

`/etc/ataniq/render-gate-peers` names the peers the render broker's gate socket
admits: the account, the control group of its unit, and the project and role
of each. It is root's configuration; the owner writes it by hand as root
before the broker first starts, a regular file of root's with one link, mode
0644, no link ([INSTALL.md](INSTALL.md), "The render broker's units"). The
install kit never makes or writes it. This check does not judge it yet.

### The trust root and its files (section 3.2)

`/usr/lib/ataniq` holds the pinned executables (`ataniqd`, `ataniq-home`,
`ataniq-launcher`, `ataniq-holder`, `ataniq-probe`, `ataniq-hook`,
`ataniq-desk`). The launcher takes its executable paths, users and limits from
these files and from `/etc/ataniq/launcher` only. The check refuses:

- a folder or file in `/usr/lib/ataniq` (at any depth), or in `/etc/ataniq`,
  `/etc/ataniq/launcher`, `instances/` and the files of the launcher, that is
  not `root:root`, is writable by its group or by others, or is a file with a
  setuid or setgid bit (the expected modes are 0755 for folders and 0644 or
  stricter for files);
- a link at or under `/usr/lib/ataniq`, or among the files of the launcher;
- a folder above them (`/`, `/usr`, `/usr/lib`, `/etc`) that is not owned by
  root, is writable by its group or by others, or is a link;
- `/var/lib/ataniq-launcher` or `/run/ataniq-launcher`, when present, that is
  not a folder of root with mode 0700 (when absent it is a note: the launcher
  makes them);
- any of the seven pinned executables that is not a regular file there, has no
  line in `/etc/ataniq/launcher/digests`, or has another SHA-256 than the line
  pins; a file there with no pin, a pin with no file, or a digest line that is
  not in `sha256sum` form (64 hex digits, two blanks, a name, no folder in it);
- an instance file that is absent, or whose name is not the first 16 hex digits
  of its authority, or that does not have exactly one `authority` line of 64
  lowercase hex digits and exactly one `incarnation` line of 32. The format is
  one word, one blank and the value on each line, and the launcher reads the
  same; more than one instance file is a stop: the check judges one instance.

### The files only the daemon reads (section 4.3)

`/etc/ataniq/desks`, `roster-anchor`, `ceilings` and `roster-deny`, when they
exist, must be regular files (not links) owned by root with group `ataniqd` and
mode 0640. A file owned by another user is AnchorNotRoot; another mode, group or
kind is DaemonOnlyFileWorldReadable. An absent file is a note: the anchor
appears at the roster join, after S5.

### Runtime folders, sockets and launch folders (sections 3.5 and 4.2)

The folders are mandatory (a missing one is a finding):

- `/run/ataniq`, `/run/ataniq/INST`, `holder/` and `hook/` below it
  (INST is the instance's 16 hex digits): `root:root` 0755, not links;
- `/run/ataniq-home`: owned by `ataniq-home`, group `ataniq-homegate`, mode 2750
  (the setgid bit gives the gate socket the gate group, so the daemon can
  connect);
- `/run/ataniq-launcher-sock`: `root:ataniq-launch` 0750; and
  `/run/ataniq/INST/desk`: `root:ataniq-desk` 0750.

The sockets are checked when present: `gate.sock` mode 0660 with group
`ataniq-homegate`; `broker.sock` `root:ataniq-launch` 0660; `admin.sock`
`root:root` 0600; `desk.sock` `root:ataniq-desk` 0660. An absent socket is a
note, since the home's socket exists only after enrollment; with
`--require-sockets` it is a stop. The desk socket must come from the system
manager, so `/etc/systemd/system/ataniqd-desk.socket` must exist (whether or not
the socket does) and set `ListenStream` to the desk path, `SocketUser=root`,
`SocketGroup=ataniq-desk`, `SocketMode=0660` and
`FileDescriptorName=ataniq-desk`. The unit is read through `/etc/systemd` and
`/etc/systemd/system`; when either is a link, is not owned by root, or can be
written by its group or by others, the check names that folder and judges no
unit, since it reads no unit through a link and the folder's owner could
replace the unit after the check.

Each launch folder is checked when present. `holder/STEM` (STEM is `ataniq-m2-`
and 32 hex digits) is `root:root` 0755. The regular files `launch.record`,
`start.definition` and `peer` are root-owned with mode 0440 and a holder's group.
`ctl/` belongs to a holder, with group `ataniqd` and mode 2750.
`holder/STEM/state/` belongs to a holder, with that holder's own group and mode 0700.
`hook/STEM` belongs to a holder, with that
project's workload group and mode 2750. Any other name under `holder/` or
`hook/`, or in a launch folder, is a finding.

### Units, polkit and Yama (section 3.6 and N4)

The launcher starts managed units as transient units it makes itself, named
`ataniq-m2-` and 32 hex digits, `-holder.service` or `-workload.service`. The
system manager takes such a name from nowhere else: no other writer may be able
to make or pull in one. The check reads the system unit search paths
(`/etc/systemd/system` with its `system.control` and `system.attached`, the same
under `/run`, `/run/systemd/system`, the generator folders, `/usr/local/lib`,
`/usr/lib` and `/lib` `systemd/system`) down to two levels, and
`/run/systemd/transient`, where it leaves out only the launcher's own regular
files. A search path that is itself a link is searched through it, as systemd
does, and its records keep the path of the search path. It refuses:

- a unit file, or a `.service.d` drop-in folder, named `ataniq-m2-...`;
- a prefix drop-in, `ataniq-.service.d` or `ataniq-...-.service.d` (such as
  `ataniq-m2-.service.d`);
- a link named `ataniq-m2-...`, or a link whose target names `ataniq-m2-`
  (in a `.wants` or `.requires` folder too).

A global drop-in (a file under a `service.d` folder) applies to every service;
the allow-list of drop-ins the launcher accepts is the launcher's own check, so
here it is only a note. A global drop-in for sockets is a finding. Systemd
applies the drop-ins of `ataniqd-.socket.d` to `ataniqd-desk.socket`, those of
`ataniq-.socket.d` to `ataniq-launcher.socket` and those of `socket.d` to every
socket unit. The check reports each `*.conf` file or link in a `socket.d`
folder directly in a search path (`/run/systemd/transient` too), an
`ataniqd-.socket.d` or `ataniq-.socket.d` folder even when it is empty, and a
`socket.d` that is a link, which the check reads nothing through. A link to
`/dev/null` in a `socket.d` sets nothing and gives no record; the check does
not work out whether the same name in another folder would replace it.
A `socket.d` lower than the search path is no drop-in folder. This check goes
into a `socket.d` on another filesystem and judges what is in it, while the
desk kit refuses one.

A link whose own name ends in `.socket`, directly in a search path, and whose
target has `ataniqd-desk.socket` or `ataniq-launcher.socket` as one of its
parts is a second name (an alias) of the unit: systemd applies the drop-ins of
that name to the unit too. The alias is the finding, with or without a drop-in
folder and masked or not, since the layout has no second name and the check does
not work out which link wins. A link of that kind in a `.wants`, `.requires` or
`.upholds` folder is no alias.

Polkit: the check reads each file of `/etc/polkit-1/rules.d`,
`/usr/share/polkit-1/rules.d`, `/usr/local/share/polkit-1/rules.d` and
`/etc/polkit-1/localauthority`, and records its SHA-256 and whether it mentions
`org.freedesktop.systemd1` and `ataniq`. A file that mentions `ataniq` is refused
(PolkitManageUnitsGrant), whether or not it mentions systemd1. A file that mentions `org.freedesktop.systemd1` and no
Ataniq account is a stop: the check cannot judge JavaScript. You read it, and
answer with `--polkit-read SHA256` (step E below).

Yama: `kernel.yama.ptrace_scope` must be 2 or more, or the unprivileged user of
a service can read another process's memory; no Yama in the kernel is below 2
too. The home, the daemon and the launcher need no unprivileged ptrace, so level
2 breaks none of them: they signal and inspect their units by cgroup and pidfd,
not by tracing. A debugger on an AI host then needs root. Nothing else of the
host is checked for a need of unprivileged ptrace: that is yours to know.

## What each finding means

Each step is prose: the check never gives a command to paste. Use your
distribution's account and group tools, as root, and check again.

**1. DuplicateUID.** Two accounts share a user number, so each can read the
other's files and signal the other's processes. Give the service account a
number nobody else has, in the system range, then make the files and folders it
owns its own again (their owner is a number, and does not move with the
account).

**2. DuplicateGID.** A group of the managed path shares its group number with
another group, so the two groups' members are one in the eyes of every file.
Give the group of the managed path a number nobody else has, and make its files
and folders its own again.

**3. UIDInDynamicRange.** The number lies in 61184 to 65519, which systemd may
hand to a dynamic user of a unit, so a unit could run as the same number. Move
the account to a number in the system range, and make what it owns its own
again.

**4. UIDOutsideSystemRange.** The account is root (0), or its number lies
outside the system range of `login.defs` (101 to 999 when it names none), so a
tool that sorts accounts by range treats it as a login user. Move the account
into the system range.

**5. SubuidOverlap.** The account's number, or its group number, lies inside a
range of `/etc/subuid` or `/etc/subgid`, which hands that number to another
user's containers. Shrink or move that range (the range, not the account), or
move the account out of it.

**6. ServiceAccountHasShell.** The account has a login shell. Set it to
`/usr/sbin/nologin`, or to `/bin/false` or another of the shells the check
accepts, so nothing can log in as it.

**7. ServiceAccountHasPassword.** The password field is neither `*` nor `!`: it
is a hash (a locked hash `!$...` too), empty, or the account has no shadow entry
at all. Lock the account so no password can ever open it: the field `*` or `!`.

**8. LingerOn.** The account is set to linger, so systemd keeps a user manager
of its own running for it, outside the system units this layout expects. Turn
lingering off for it and remove its entry in the lingering folder.

**9. ServiceAccountMissing.** `ataniq-home`, `ataniqd`, `ataniq-render`,
`ataniq-render-witness`, `ataniq-render-anchor-relay` or `ataniq-render-egress`
does not exist. Create the account, as the install steps say: a locked system account of its own, with a nologin shell and its own group.
The install makes the render accounts with the home `/` and no home folder.

**10. HolderWithoutWorkload.** A project has an `ataniq-hNN` without its
`ataniq-wNN`, or the reverse. Create the missing one, or remove the other: root
adds and removes a project's pair together.

**11. UnknownServiceAccount.** An account whose name starts with `ataniq` is
none of the accounts of this layout. Remove it or rename it, so every account of
the prefix is accounted for.

**12. PrimaryGroupNotOwn.** The account's primary group is not its own group of
the same name (or that group does not exist). Make the account's primary group
its own.

**13. DaemonGroupMissing.** `ataniqd` is not a member of `ataniq-homegate` or of
`ataniq-launch`, or one of those groups does not exist. Create the group, and add
`ataniqd` to it.

**14. DeskGroupMissing.** The group `ataniq-desk` does not exist. Create it; its
members are the desk accounts.

**15. DaemonInDeskGroup.** An account that is not a desk account is in
`ataniq-desk`, the daemon above all: the group gives access to the desk socket's
folder. The same finding names the daemon in the own group of a desk account
(`ataniq-desk-NAME`), which only that account may be in. Take the account out of
that group.

**16. DaemonInHolderGroup.** The daemon is a member of a holder's or a workload's
group. Take it out of that group.

**17. HolderInWorkloadGroup.** A holder account is a member of a workload's group
or of the daemon's group. Take it out of that group.

**18. HomegateExtraMember.** An account other than `ataniqd` is in
`ataniq-homegate`, which gives access to the home's gate socket. Take it out of
that group.

**19. LaunchGroupExtraMember.** An account other than `ataniqd` is in
`ataniq-launch`, which gives access to the launcher's broker socket. Take it out
of that group.

**20. ServiceAccountInSudoGroup.** A service or desk account is in `wheel`,
`sudo` or `admin`. Take it out of that group: no service account has a sudo
route.

**21. ServiceGroupExtraMember.** An account other than the owner is a member of
the group of `ataniq-home`, of the daemon, of `ataniq-render`, of
`ataniq-render-witness`, of `ataniq-render-anchor-relay`, of
`ataniq-render-egress`, of a holder or of a workload (a workload in a holder's
group, a render account in another's group, or a desk account in any of them),
or of the own group of a desk account (`ataniq-desk-NAME`), which only the
account of that name may be in. Take it out of that group.

**22. ServiceAccountExtraGroups.** A service or desk account is a member of a
group the layout does not give it: the daemon has exactly `ataniq-homegate` and
`ataniq-launch` beside its own, the others none (the render accounts too; a desk account has
`ataniq-desk`). Take it out of that group.

**23. WritableTrustRoot.** A folder or file of the trust root is not
`root:root`, can be written by its group or by others, or is a file with a
setuid or setgid bit. Set it right in place (owner and group root, no write
access for group or others, no setuid or setgid bit on a file). A file that does
not belong there at all is removed after you have read it.

**24. SymlinkedTrustRoot.** A link stands at or under `/usr/lib/ataniq`, or among
the files of `/etc/ataniq/launcher`. A link can point anywhere, so the launcher
refuses it. Replace it by the real file or folder, owned by root, and remove the
link.

**25. AncestorWritable.** A folder above the trust root (`/`, `/usr`, `/usr/lib`
or `/etc`) is not owned by root, can be written by its group or by others, or is
a link. These folders hold the whole system: set the owner and the mode right in
place, and never move or replace one.

**26. DigestMismatch.** One of the seven pinned executables is not a regular file
of `/usr/lib/ataniq`, has no line in the digest file, or has another SHA-256 than
the line pins; or a file there has no line, a line has no file, or a line is not
in `sha256sum` form. Install the executables again, as root, from the reviewed
release, and copy the digests from that release's manifest. Do not edit the
digest file to match the files: the pin is what vouches for them.

**27. InstanceFileWithoutIncarnation.** The instance file is absent, is not named
by the first 16 hex digits of its authority, or does not have exactly one
`authority` line of 64 lowercase hex digits and exactly one `incarnation` line of
32. Write the file again, as root, from the pins of the home, with one word, one
blank and the value on each line.

**28. DaemonOnlyFileWorldReadable.** A file that only the daemon reads is a link
or not a regular file, has a group other than `ataniqd`, or has a mode other than
0640 (others can read it, or anyone can write it). Make it a regular file of group
`ataniqd` with mode 0640.

**29. AnchorNotRoot.** A file that only the daemon reads (the roster anchor above
all) is not owned by root. Make root its owner; read what it holds first if you
do not know who wrote it.

**30. LauncherStateNotPrivate.** `/var/lib/ataniq-launcher` or
`/run/ataniq-launcher` is not a folder owned by root with mode 0700. Set it right
in place. The launcher makes both when it first starts, so an absent one is only
a note.

**31. RuntimeParentWritable.** `/run/ataniq`, the folder of the instance under it,
or its `holder` or `hook` folder is missing, is a link, or is not `root:root` with
mode 0755. Make it so, as the `tmpfiles.d` rules of the install say, and do not
let the daemon, the home or a holder own any of them.

**32. GateFolderNotSetgid.** `/run/ataniq-home` is missing or is not owned by
`ataniq-home` with group `ataniq-homegate` and mode 2750. Without the setgid bit
the gate socket gets the home's own group, and the daemon, which is not in it,
cannot connect. Make it so, as the install says.

**33. BrokerFolderMode.** `/run/ataniq-launcher-sock` is missing or is not owned
by root with group `ataniq-launch` and mode 0750; or the state folder of the
render broker or of its witness (`/var/lib/ataniq-render`,
`/var/lib/ataniq-render-witness`) is missing or is not owned by that account and
its own group with mode 0700; or the passwd home of either account is not `/`.
Make it so, as the install says: give a render state folder to its account and
that account's own group with mode 0700, and set the account's home to `/`. A
folder that holds state is never removed to make it so: set its owner and mode
in place.

**34. DeskFolderMode.** The desk folder under `/run/ataniq/INST` is missing or is
not owned by root with group `ataniq-desk` and mode 0750. Make it so.

**35. GateSocketMode.** The gate socket of the home is not a socket with mode 0660
and group `ataniq-homegate`. Check the setgid bit of its folder first (step 32),
then have the home make the socket again.

**36. BrokerSocketMode.** The broker socket of the launcher is not a socket of
root with group `ataniq-launch` and mode 0660. Check its folder (step 33) and the
unit `ataniq-launcher.socket`, and have the system manager make the socket again.

**37. AdminSocketMode.** The root admin socket is not a socket of `root:root` with
mode 0600. Check its unit, and have the system manager make the socket again.

**38. DeskSocketNotFromManager.** The desk socket is not made by the system
manager as this layout says. Either the socket is not owned by root with group
`ataniq-desk` and mode 0660, or the unit `/etc/systemd/system/ataniqd-desk.socket`
is missing, is a link, is not a regular file of root that its group and others
cannot write, or does not set `ListenStream` to the desk path,
`SocketUser` to `root`, `SocketGroup` to `ataniq-desk`, `SocketMode` to `0660`
and `FileDescriptorName` to `ataniq-desk`. The check reads no unit through a
link, so root makes a unit that is a link a regular file. The same finding names
a drop-in folder (`ataniqd-desk.socket.d`, `ataniq-launcher.socket.d`) in a unit
path, a prefix drop-in folder (`ataniqd-.socket.d`, `ataniq-.socket.d`, empty or
not), a drop-in in a `socket.d` folder, which applies to every socket unit, a
`socket.d` that is a link, a second name (an alias) of either socket unit, and a
copy or a link of either socket unit in a path systemd reads before
`/etc/systemd/system` (`system.control`, `transient`, `generator.early`): any of
them can change what the unit sets, and the check reads only the unit in
`/etc/systemd/system`. The same finding names `/etc/systemd` or
`/etc/systemd/system` when it is a link (the check reads no unit through a
link), is not owned by root or can be written by its group or by others; the
folder is set right as root, since a unit in a folder that another account
controls is never clean. Fix the unit as root, and have the system
manager make the socket again. A socket the daemon made itself is refused by the
daemon too: it serves desk only on the descriptor the system manager passes.

**39. LaunchFolderNotRootOwned.** A launch folder is not as the launcher makes it.
The folder is `root:root` 0755. The regular files `launch.record`,
`start.definition` and `peer` are root-owned, mode 0440, with a holder's group.
`ctl/` belongs to a holder, with group `ataniqd` and mode 2750. The `state/`
folder belongs to a holder, with that holder's own group and mode 0700. The hook
folder belongs to a holder, with that project's workload group and mode 2750.
Nothing of a launch is the holder's to replace, so stop the launch
and have root retire its folders.

**40. UnexpectedLaunchEntry.** An entry under `holder/` or `hook/`, or in a launch
folder, is none the launcher makes (a name that is not `ataniq-m2-` and 32 hex
digits, or an entry other than `launch.record`, `start.definition`, `peer`,
`ctl` or `state`). Look at it as root, and remove it.

**41. M2UnitFileOnDisk.** A unit file, or a drop-in folder, named `ataniq-m2-...`
stands in a system unit search path (or among the transient units, and is not one
of the launcher's own). The launcher starts these names only as transient units it
makes itself, so a file on disk is another way to start or change one. Read it as
root, find out who put it there, and remove it.

**42. M2PrefixDropIn.** A prefix drop-in folder (`ataniq-.service.d`, or
`ataniq-...-.service.d` such as `ataniq-m2-.service.d`) stands in a unit search
path. It would add settings to every unit whose name starts so, the managed units
included. Read it as root and remove it.

**43. M2Alias.** A link named `ataniq-m2-...`, or a link whose target names an
`ataniq-m2-` unit, stands in a unit search path (in a `.wants` or `.requires`
folder too). An alias gives a managed unit a second name, or pulls it in. Remove
the link as root.

**44. PolkitManageUnitsGrant.** A polkit rule file names an Ataniq account or
group (`ataniq` anywhere in it), with or without `org.freedesktop.systemd1`, so
it may grant `manage-units` to a service or desk account, which then starts
units without root: a rule that answers yes for every action of `ataniqd`, or a
`.pkla` entry with `Action=*` for an Ataniq group, grants it without ever
naming systemd1. Read the file as root, and remove the grant or the file. The
check refuses every such file, even one that denies: a rule file about `ataniq`
belongs to nobody on this layout.

**45. YamaBelowTwo.** `kernel.yama.ptrace_scope` is below 2, or Yama is not in the
kernel. At 0 or 1 a process can read the memory of another process of its user.
Set it to 2 in a file of `sysctl.d`, as the install says (the home, the daemon and
the launcher need no unprivileged ptrace), and read the file again with the
system's own tools.

**46. ListingLineUnparsed (stop).** A line of the listing has a shape this check
does not know, so it could not read the host whole. Read the line it names. If
it is a line of a file of the host, put it right; if the check itself seems
wrong, run it again from a copy of the script that you have compared with the
reviewed hash. While this stop stands, no other judgement runs.

**47. ListingRecordMissing (stop).** The listing lacks a record every host has
(one `instance` record, one `yama` record, a `stat` record of each render state
and run folder), or is empty. Run the check again from a copy of this script that you
have compared with the reviewed hash.

**48. DuplicateName (stop).** A name is twice in `/etc/passwd` or in
`/etc/group`, so what each record says is ambiguous. Make every name appear once.

**49. UnreadableInput (stop).** The check could not read or list a path or a file
it needs, or could not parse a line of `/etc/passwd`, `/etc/group`,
`/etc/subuid` or `/etc/subgid`, the digest file or the instance file, or a line of
the `[Socket]` section of `ataniqd-desk.socket` that is not `KEY=VALUE` (or ends
in a backslash), or a section header there that is not closed. Run it as root,
and fix the path or the line it names.

**50. BadEntryName (stop).** A folder holds an entry whose name has a blank or a
character that cannot be printed, which the check cannot list safely. Look at
the folder as root, and remove or rename the entry.

**51. SecondInstanceStops (stop).** There is more than one instance file in
`/etc/ataniq/launcher/instances`. This check judges one instance (stage 1), so it
cannot say the host is clean. Judge one instance at a time.

**52. AbsentSocketIsNoteUnlessRequired (stop).** A socket is absent, and you ran
the check with `--require-sockets`, which says the home and the daemon have
started. Start them as the install says, wait until they run, and run the check
again; or run it without `--require-sockets`, when the socket is not due yet.

**53. PolkitUnjudgedRuleStops (stop).** A polkit rule file mentions
`org.freedesktop.systemd1` and names no Ataniq account. The check cannot judge
JavaScript, so it stops and prints the file's SHA-256. Read the file as root. If
it grants nothing to a service or desk account, run the check again with
`--polkit-read SHA256` and that digest (step E); the answer turns only that exact
file content into a note, so a changed file stops again. If it does grant
something, remove the grant.

**54. RenderGateGroupMissing.** The group `ataniq-render-gate` does not exist.
It is the group that may reach the render broker's gate socket, and the install
makes it with no member. Create it as the install says, with no member.

**55. RenderGateExtraMember.** An account is a member of `ataniq-render-gate`,
by the group's member list or as its primary group. The group has no member
until the owner decides who reaches the render broker's gate: whoever is in it
can reach `render.sock`. Take the account out of that group.

**56. RenderRunFolderMode.** A run folder of the render broker is missing, is a
link, or is not as the install's `tmpfiles.d` file makes it:
`/run/ataniq-render` owned by root with group `ataniq-render-gate` and mode
0750, `/run/ataniq-render-witness` owned by root with group `ataniq-render` and
mode 0750, `/run/ataniq-render-operator` `root:root` with mode 0711. The folders
live in `/run`, so the install's `tmpfiles.d` file makes them again at each
boot; set a wrong one right in place, as the install says.

## What the check does not do

- It reads text. It does not run polkit, and it cannot judge a rule written in
  JavaScript: a file that mentions systemd1 and no Ataniq account is a stop that
  waits for your answer (step 53).
- It checks one instance (stage 1). More than one instance file is a stop (step
  51).
- It looks at the files and folders as they are, not at what is running: it
  starts, stops and queries nothing, so it cannot say that a unit loaded in
  memory matches its file, or that a process holds a descriptor.
- The allow-list of global drop-ins that the launcher accepts is the launcher's
  own check; here a global drop-in for services is only a note, and one for
  sockets is a finding.
- Search paths that are one folder (a link) are read once, under the first name
  of the list, so a copy reached through a linked transient or `generator.early`
  folder is recorded under the harmless name. The owner and mode of the other
  search paths, and of a folder that a linked one leads to, are not judged.
- The rules of the desk account itself (its shell, keys, sshd settings, session
  end, `cron` and `at` deny, the persistent Yama setting) are the desk kit's.
- The home, the daemon and the launcher need no unprivileged ptrace, so Yama
  level 2 breaks none of them; whether anything else on the host needs one is
  yours to know.

## Exit status

- `0`: clean. No finding and no stop. Notes may be printed.
- `1`: findings remain, for you to fix by hand.
- `2`: refused before anything was read: bad arguments, root for `--self-test`,
  not root for `--check`, an unusable `--fixtures` or `--tree` folder.
- `3`: stopped. The check could not see everything, so it is not clean. A stop
  with findings is still `3`.

## For agents

An agent runs the script only with `--self-test`, never with `--check`:
`sh deploy/ai-host/svc-users/svc-users.sh --self-test`, optionally with
`--fixtures DIR` (a case folder) or `--tree DIR`. It runs unprivileged (it
refuses root), reads the fixtures in place, runs no collector on the host and
writes nothing. The Go tests of `./tests/` run the self-test, and run `--check`
only where it is refused on its arguments. The targeted check is `sh
scripts/go-tool.sh test ./tests/ -run AiHostSvcUsers` after `make doctor`.
