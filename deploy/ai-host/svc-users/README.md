# The service-user layout check on an AI host

The managed path runs the home, the daemon, the launcher and each project's
holder and workload under accounts of their own, in groups of their own, behind
root-owned files, folders and sockets (N2 section 4). `svc-users.sh` is the
read-only check of that layout. It creates nothing, changes nothing and starts
nothing: it runs no `systemctl`, `busctl`, `systemd-run`, `loginctl`, `sudo`,
`su` or `runuser`, in any mode, and it never starts a managed lead, a unit or
any process of the managed path. Every change is yours, by hand. It prints
plain steps for you, never an edit command.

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
- **Know what it reads.** `/etc/passwd`, `/etc/group`, `/etc/shadow` (only the
  class of each `ataniq*` account's password field, never the field), the
  subuid and subgid files, `/etc/login.defs`, the lingering folder, the stat of
  each checked path and of every folder above it, the files of
  `/usr/lib/ataniq`, the digest and instance files, the system unit folders,
  the polkit rule folders and the Yama setting. It reads no secret, no key and
  no state of the home, the daemon or the launcher.

## Steps

### 1. Self-test (optional)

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

### 2. Check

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

### 3. Fix, then check again

Fix each finding by hand, from its step below, and run the check again until it
is clean. A stop means the check could not see everything: a run with a stop is
never clean (exit 3), whatever else it says.

## The listing

One record a line, with a fixed first word (blank lines and lines that start
with `#` are ignored):

| Record | What it says |
|---|---|
| `instance INST16` | the one `/etc/ataniq/launcher/instances/*.conf`, by its name without `.conf`; `instance none` or `instance many` when there is not exactly one |
| `passwd NAME:UID:GID:SHELL` | every line of `/etc/passwd`, without the comment and the home folder |
| `pwclass NAME CLASS` | the class of an `ataniq*` account's password field: `star` (`*`), `bang` (`!`, `!!` or `!*`), `empty`, `hash` (anything else, a locked hash `!$...` too) or `missing` |
| `group NAME:GID:MEMBERS` | every line of `/etc/group` |
| `subuid NAME:START:COUNT`, `subgid ...` | every line of `/etc/subuid` and `/etc/subgid` |
| `logindefs KEY N` | `SYS_UID_MIN` and `SYS_UID_MAX` of `/etc/login.defs`, when it names them |
| `linger NAME` | each entry of `/var/lib/systemd/linger` |
| `stat KIND UID GID MODE PATH` | KIND `d`, `f`, `l` (link, never followed), `s` (socket) or `o`; MODE octal with the special bits, from `stat -c %a`; `missing - - - PATH` or `unreadable - - - PATH` when the path cannot be read; every folder above a checked path is listed too |
| `digest HEX NAME` | the SHA-256 of each regular file of `/usr/lib/ataniq` |
| `pinned HEX NAME`, `pinbad N` | each line of the digest file, and a line that is not in `sha256sum` form |
| `instkey KEY VALUE` | the `authority` and `incarnation` lines of the instance file |
| `unit KIND PATH [-> TARGET]` | each `ataniq*` entry, and each link to an `ataniq-m2-` name, in the system unit search paths |
| `globaldropin PATH` | each file under a `service.d` folder there |
| `sockunit KEY VALUE` | the `[Socket]` lines of `ataniqd-desk.socket` |
| `polkit SHA256 SYSTEMD1 ATANIQ PATH` | each polkit rule file, with whether it mentions `org.freedesktop.systemd1` and `ataniq` |
| `yama N` | the Yama ptrace scope, or `yama missing` |
| `badname PATH`, `badline WHAT N` | something the check could not list safely or parse |

`sh deploy/ai-host/svc-users/svc-users.sh --self-test --tree DIR` prints the
listing `--check` would make if the folder DIR were `/` (it refuses `/` itself);
the tests use it on trees they make.

## What the check looks at

### Accounts and groups (section 4.1)

The accounts are `ataniq-home` (the home), `ataniqd` (the daemon), and for each
project `ataniq-hNN` (its holder) and `ataniq-wNN` (its workload), the two
digits NN pairing them. The groups are `ataniq-homegate`, `ataniq-launch` and
`ataniq-desk`, and each account's own group. Desk accounts (`ataniq-desk-*`) are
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
- a missing `ataniq-home` or `ataniqd`; a holder without its workload or the
  reverse (no pair at all is only a note: root adds projects later); another
  account that starts with `ataniq`;
- a primary group that is not the account's own;
- the daemon outside `ataniq-homegate` or `ataniq-launch`, or in any other
  group; anyone but the daemon in those two groups; any account but a desk
  account in `ataniq-desk`; the daemon in a holder's or a workload's group; a
  holder in a workload's group or in the daemon's; anyone but the owner in the
  group of `ataniq-home`, the daemon, a holder or a workload; a service or desk
  account in `wheel`, `sudo` or `admin`; any other group a service account is
  in.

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

**9. ServiceAccountMissing.** `ataniq-home` or `ataniqd` does not exist. Create
it as a locked system account of its own, as the install steps say.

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
the group of `ataniq-home`, of the daemon, of a holder or of a workload (a
workload in a holder's group, or a desk account in any of them), or of the own
group of a desk account (`ataniq-desk-NAME`), which only the account of that
name may be in. Take it out of that group.

**22. ServiceAccountExtraGroups.** A service or desk account is a member of a
group the layout does not give it: the daemon has exactly `ataniq-homegate` and
`ataniq-launch` beside its own, the others none (a desk account has
`ataniq-desk`). Take it out of that group.

**46. ListingLineUnparsed (stop).** A line of the listing has a shape this check
does not know, so it could not read the host whole. Read the line it names. If
it is a line of a file of the host, put it right; if the check itself seems
wrong, run it again from a copy of the script that you have compared with the
reviewed hash. While this stop stands, no other judgement runs.

**47. ListingRecordMissing (stop).** The listing lacks a record every host has:
one `instance` record and one `yama` record. Run the check again from a copy of
the script that you have compared with the reviewed hash.

**48. DuplicateName (stop).** A name is twice in `/etc/passwd` or in
`/etc/group`, so what each record says is ambiguous. Make every name appear once.

**49. UnreadableInput (stop).** The check could not read or list a path or a file
it needs, or could not parse a line of `/etc/passwd`, `/etc/group`,
`/etc/subuid` or `/etc/subgid`, the digest file or the instance file. Run it as
root, and fix the path or the line it names.

**50. BadEntryName (stop).** A folder holds an entry whose name has a blank or a
character that cannot be printed, which the check cannot list safely. Look at
the folder as root, and remove or rename the entry.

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
