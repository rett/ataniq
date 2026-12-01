# The desk account check on an AI host

The desk is the owner's way in from a phone or a laptop: an SSH login to a
desk account whose forced command is the desk binary, which talks to the daemon
over the desk socket (N4 section 5). That account is a hand-made account with
no shell, no password, a hardware key and a tight set of files around it.
`desk-kit.sh` is the read-only check of it. It creates nothing, changes nothing
and starts nothing: it runs no `systemctl`, `busctl`, `systemd-run`,
`loginctl`, `sudo`, `su`, `runuser`, `ssh`, `ssh-keygen`, `sysctl` or
`crontab`, in any mode, and it never starts a managed lead, a unit or the desk
binary. Every change is yours, by hand. It prints plain steps for you, never an
edit command.

You run it at sitting S5, as root, on each AI host, after the account, its
groups and its files are in place, and again after the hardware-key sitting.
Agents never run `--check`; they run only `--self-test`.

## Before you start

- **Install the script as root's own regular file.** Your checkout is writable
  by the everyday user, so an agent session could change the script before you
  run it, and a link in the checkout could later point anywhere. Never run it
  from the checkout as root, and never copy the checkout's tree. As root, make a
  fresh folder only root can use (`mkdir` fails when it is already there: then
  choose another name), and install the one file:

  ```sh
  mkdir -m 0700 /root/desk-kit-new
  install -m 0500 /PATH/TO/CHECKOUT/deploy/ai-host/desk/desk-kit.sh /root/desk-kit-new/desk-kit.sh
  sha256sum /root/desk-kit-new/desk-kit.sh
  ```

  `install` writes a new regular file with the script's bytes, whatever the
  checkout's path is. Compare the hash with the one you took of the reviewed
  commit on a machine agents do not use (for example `git show
  COMMIT:deploy/ai-host/desk/desk-kit.sh | sha256sum` on the laptop), typed by
  hand: they must be equal. Then read `/root/desk-kit-new/desk-kit.sh`, and run
  only that copy. The script is one self-contained file; it needs nothing
  beside it to run `--check`.
- **Run it with `/bin/sh`.** The script sets `PATH` to the system folders
  (`/usr/sbin:/usr/bin:/sbin:/bin`) before its first external command, so no
  program of a folder the user may write stands in for one of its tools. It
  needs a POSIX `awk` (it was tested with GNU awk), and `find`, `grep`, `sort`,
  `stat`, `sha256sum`, `tail`, `tr` and `wc` of GNU coreutils and findutils,
  and runs on Linux only.
- **Know what it reads.** `/etc/passwd`, `/etc/group`, `/etc/shadow` (only the
  class of each desk account's password field, never the field), the instance
  file of the launcher, and the home folder of each desk account.

## Steps

### A. Self-test (optional)

Do, as the everyday user, in the checkout:
`sh deploy/ai-host/desk/desk-kit.sh --self-test`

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

Do, as root: `/bin/sh /root/desk-kit-new/desk-kit.sh --check`

You see, in this order:

- `== listing`: what the check read from the host, one record per line after
  `  | ` (the records are in "The listing" below);
- one section for each judge, with its `finding:`, `stop:`, `note:` and `check:`
  lines;
- `== by hand, for the owner`: one step in plain words for each kind of finding
  or stop, with the step of this README;
- `== summary`: `findings: N; stops: N` and the `result:` line, `clean`,
  `findings remain` or `STOPPED`, which ends with the judges that ran
  (`judged: ...`).

The check reads the host once into the listing, and then judges only the
listing. It never prints the password field of an account, nor the comment of
an account or the home of an account that is not a desk account.

### C. Fix, then check again

Fix each finding by hand, from its step below, and run the check again until it
is clean. A stop means the check could not see everything: a run with a stop is
never clean (exit 3), whatever else it says.

## What the kit checks

- **The account and its groups (N4 section 5.1, N2 section 4.1).** The desk
  owner account exists. Each desk account (every account whose name starts
  with the desk prefix) has the desk binary as its login shell, the password
  field `*` (or a locked `!` when sshd uses PAM for it), a user number of its
  own (no service account's, no other account's), its own group as its
  primary group, membership of the desk group, and no other group: not the
  launch or home gate group, not a service account's group, not `wheel`, `sudo`
  or `admin`, not a lead's.

## The listing

One record a line, with a fixed first word (blank lines and lines that start
with `#` are ignored):

| Record | What it says |
|---|---|
| `instance INST16` | the one instance file of the launcher, by its name without `.conf`; `instance none` or `instance many` when there is not exactly one |
| `passwd NAME:UID:GID:SHELL` | every line of `/etc/passwd`, without the comment and the home folder |
| `deskhome ACCOUNT PATH` | the home folder of each desk account |
| `pwclass ACCOUNT CLASS` | the class of a desk account's password field: `star` (`*`), `bang` (`!`, `!!` or `!*`), `empty`, `hash` (anything else, a locked hash `!$...` too), `missing` (no entry) or `unreadable` (no readable shadow file) |
| `group NAME:GID:MEMBERS` | every line of `/etc/group` |
| `badname PATH`, `badline WHAT N` | something the collector could not list safely or parse: a stop |

## What the kit refuses

One line for each refusal, with its source (N4 section 5.4 and the others
named), the case of `self-test/` that trips it, and the kind it prints:

1. [N4 5.4] a locked `!` password with sshd's effective `usepam` not `yes` (case `locked-without-pam`: `LockedWithoutPam`)
2. [N4 5.4] a desk account whose login shell is a shell (case `desk-shell-is-a-shell`: `DeskShellIsAShell`)
3. [N4 5.4] the desk in the group of a holder (case `desk-in-holder-group`: `DeskInServiceGroup`)
4. [N4 5.4] the desk in the group of a workload (case `desk-in-workload-group`: `DeskInServiceGroup`)
5. [N4 5.4] the desk in the daemon's group (case `desk-in-daemon-group`: `DeskInServiceGroup`)
6. [N4 5.4] the desk in the home's group (case `desk-in-home-group`: `DeskInServiceGroup`)
7. [N4 5.4] the desk in the group `wheel`, `sudo` or `admin` (case `desk-in-sudo-group`: `DeskInSudoGroup`)
8. [N4 5.4] the desk in a group of any other kind, a lead's for one (case `desk-in-other-group`: `DeskInOtherGroup`)
9. [N4 5.4] a shared account: its user number is another account's (case `shared-account`: `SharedAccount`)
10. [N4 5.4] a shared account: another account is in the desk account's own group (case `shared-account-group`: `SharedAccount`)
11. [N2 4.1] the desk in the launch group (case `desk-in-launch-group`: `DeskInLaunchGroup`)
12. [N2 4.1] the desk in the home gate group (case `desk-in-homegate-group`: `DeskInHomegateGroup`)
13. [N2 4.1] a desk account with a service account's user number, in passwd and in the map (case `desk-uid-is-service-uid`: `DeskUIDIsServiceUID`)
14. [N2 4.1] a desk account whose primary group is not its own (case `desk-primary-group-not-own`: `DeskPrimaryGroup`)
15. [N2 4.1] a desk account that is not in the desk group (case `desk-not-in-desk-group`: `DeskNotInDeskGroup`)
16. [N4 5.1] no desk owner account (case `desk-owner-missing`: `DeskOwnerMissing`)
17. [N4 5.1] a desk account with a password field of a hash (case `desk-account-has-password`: `DeskAccountHasPassword`)
18. [N4 5.1] a desk account with no shadow entry (case `desk-account-has-password-missing`: `DeskAccountHasPassword`)

## When the kit stops

One line for each stop. A stop is never clean; the check says what it could not
see:

1. [kit] no instance file (case `instance-none`: `InstanceUnknown`)
2. [kit] more than one instance file (case `instance-many`: `InstanceUnknown`)
3. [kit] the shadow file cannot be read (case `shadow-unreadable`: `UnreadableInput`)
4. [kit] a listing line of a shape the check does not know (case `unparsed-line`: `UnparsedLine`)
5. [kit] an account name twice in the account file (case `duplicate-name`: `UnparsedLine`)

## What each finding means

Each step below says what the finding names and what to do about it, by hand.
The number is the number the report prints with it.

**1. DeskOwnerMissing.** The desk owner account does not exist. Create it, as
the install steps of N4 section 5.1 say: a system account with a login shell
that is the desk binary, the password field `*`, a home folder that root owns
and nobody can write, and a group of its own.

**2. DeskShellIsAShell.** A desk account's login shell is not the desk binary.
sshd runs the forced command as the user's shell with `-c`; with the desk binary
as the shell, no shell starts and no rc file is read. Set the account's login
shell to the desk binary.

**3. LockedWithoutPam.** A desk account has a locked password (`!`) and sshd's
effective settings for it do not say `usepam yes`. Without PAM, OpenSSH on
Linux may refuse a key login to a locked account (to verify at the sitting).
Give the account the password field `*`, which no password can match and which
needs no PAM.

**4. DeskAccountHasPassword.** A desk account has a password field that is a
hash, empty, or has no shadow entry. Set it to `*`, so that no password can
ever open it.

**5. DeskUIDIsServiceUID.** A desk account has the user number of a service
account (the home, the daemon, a holder or a workload) or of root. Give the
desk account a number of its own, and make the account's files and folders its
own again.

**6. SharedAccount.** A desk account's user number is held by another account,
or another account has the desk account's own group as its primary group or is
a member of it. Give each desk account a user number and a group of its own.

**7. DeskPrimaryGroup.** A desk account's primary group is not its own group of
the same name. Make its own group its primary group.

**8. DeskNotInDeskGroup.** A desk account is not a member of the desk group, or
the group does not exist. The desk socket is reachable only through that group.
Create the group and add the account.

**9. DeskInLaunchGroup.** A desk account is in the launch group. Take it out.

**10. DeskInHomegateGroup.** A desk account is in the home gate group. Take it
out.

**11. DeskInServiceGroup.** A desk account is in the group of the home, the
daemon, a holder or a workload. Take it out.

**12. DeskInSudoGroup.** A desk account is in `wheel`, `sudo` or `admin`. Take it
out. (The sudo rules of the desk account are AP14's check, not this kit's.)

**13. DeskInOtherGroup.** A desk account is in a group other than its own and
the desk group (a lead's group, for one). Take it out.

**58. InstanceUnknown (stop).** There is not exactly one instance file, so the
check cannot name the desk socket's path. Put exactly one instance file in
place, as the install steps say, and run the check again.

**59. UnreadableInput (stop).** The check could not read or list something it
needs, or could not read the password class of a desk account. Run it as root,
and fix the path or file it names.

**60. UnparsedLine (stop).** A line of the listing has a shape the check does not
know, or an account or group name is twice in its file. Read what the stop
names, and run the check again from a copy of the script that you have compared
with the reviewed hash.

## Limits

- The kit judges what the host's files and tools say, in one run. It cannot
  tell which hardware key a public key is, and it does not read keys' comments.

## Exit status

- `0`: clean, no finding and no stop.
- `1`: findings remain, for you to fix by hand.
- `2`: refused before anything was read (bad arguments, root for
  `--self-test`, not root for `--check`, an unusable `--fixtures` or `--tree`
  folder).
- `3`: stopped; the check could not see everything. A stop with findings is
  still 3.

## For agents

An agent runs only `sh deploy/ai-host/desk/desk-kit.sh --self-test`
(optionally with `--fixtures DIR` or `--tree DIR`), which runs unprivileged,
reads the fixture cases in place, runs no collector on the host and writes
nothing, and the Go tests of `./tests/` (`sh scripts/go-tool.sh test ./tests/
-run DeskKit`), which run `--check` only where it is refused on its arguments.
