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
  file of the launcher, the stat of each checked path and of every folder above
  it, the whole tree of each desk home, the desk map and `desk.conf` (their
  lines, with comments left out), the socket unit and the system unit folders,
  `/etc/ssh/sshd_config` and its `sshd_config.d` (only the `Match` lines), the key
  file of each desk account (only options, type and a digest of each key), and
  sshd's effective settings for each desk account, from `sshd -T -C`, the
  login manager's configuration and drop-ins (only the four settings it
  judges), the lingering folder, `/etc/cron.deny`, `/etc/cron.allow`,
  `/etc/at.deny` and `/etc/at.allow` (only whether each desk account is a line
  of them), Yama's setting and the `sysctl.d` files and `sysctl.conf` (only the
  Yama lines).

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

### D. Check again after the hardware-key sitting

At sitting S5 the hardware keys may not have arrived: a desk account with a key
file and no key line is then only a note (`NoKeyLine`). Once the key lines are
in place (the sitting of N4 section 5.3), do, as root, the same as in step B:
`/bin/sh /root/desk-kit-new/desk-kit.sh --check`

This time no `NoKeyLine` note may remain, and the key lines are judged: the
options, the type, no `no-touch-required`, and no key on two accounts.

## What the kit checks

- **The account and its groups (N4 section 5.1, N2 section 4.1).** The desk
  owner account exists. Each desk account (every account whose name starts
  with the desk prefix and is longer than it) has the desk binary as its login shell, the password
  field `*` (or a locked `!` when sshd uses PAM for it), a user number of its
  own (no service account's, no other account's), its own group as its
  primary group, membership of the desk group, and no other group: not the
  launch or home gate group, not a service account's group, not `wheel`, `sudo`
  or `admin`, not a lead's.
- **The files (N4 section 5.4, N2 sections 4.1, 4.2, 4.3 and 6).** Each desk
  account's key file in `/etc/ssh/authorized_keys` is a regular file of root,
  mode 0644, in folders only root can write. Each desk home is a root-owned
  folder that group and others cannot write, and nothing below it (found at any
  depth, links not followed) is owned by the desk account, writable by a group
  it is in or by others, a link, or a folder on another filesystem than the
  home (the check does not search it). The state folder is `root:root` 0755 and
  each desk account has its own folder in it, owned by it, mode 0700. The desk
  folder in the instance's runtime folder is root's, has the desk group and
  mode 0750; the desk socket, when it is there, is root's with the desk group
  and mode 0660, and it is made by the system manager: the socket unit is
  there, root's, in folders only root can write (`/etc/systemd` and
  `/etc/systemd/system` are not links), and sets its listen path, user, group,
  mode and descriptor name once each as the layout says; it hands its connections to the daemon (a
  `Service=` it gives is `ataniqd.service`, an `Accept=` it gives is `no`; with no
  `Service=` systemd pairs `ataniqd-desk.socket` with `ataniqd-desk.service`, not
  with `ataniqd.service`, and the kit does not judge that, see Limits); and
  no unit path has a drop-in for it in one of the three folders the kit looks
  for (its own `ataniqd-desk.socket.d`; `ataniqd-.socket.d`, which systemd
  applies to every socket unit whose name starts with `ataniqd-`; and
  `socket.d`, which it applies to every socket unit, and which must be on the
  filesystem of its unit path, as the kit does not search a mount), nor a copy
  in a folder systemd reads first, nor a link that gives the unit a second name
  (an alias), whose drop-ins systemd would apply to it too. The desk map is a
  regular file `root:ataniqd` 0640 (N4's
  older `root:root` 0644 is refused, as readable by others), in folders only
  root can write, and its text is what the daemon reads; each of its lines
  names a desk account with that account's user number, and the desk owner is
  `desk:owner`. `desk.conf` is a regular file `root:root` 0644, in folders only
  root can write, its text is what the desk binary reads, with no byte that is
  not printable ASCII, a tab, a carriage return or a line feed, and it names
  this instance's desk socket and the daemon's user number, never a socket under
  the dev launch run folders and never the dev launch's recordings folder or one
  below it.
- **sshd's effective settings (N4 sections 5.2 and 5.4).** For each desk account
  the check asks sshd for its effective settings (`sshd -T -C`, its read-only
  test mode, with the account as the user and a documentation address, which the
  account's `Match User` block does not look at) and keeps only the keys it
  judges: the forced command is the desk binary; the only authentication method
  is `publickey`; `verify-required` is among the public key options; the only
  accepted algorithm is one security-key type; the keys command, the
  principals file and command and the user CA keys are all `none`; `AcceptEnv`
  is empty; `PermitUserEnvironment` is `no` and `StrictModes` is `yes` (global
  settings); one session; forwarding disabled; the client alive interval is 15
  and its count 2; the only keys file is the account's file in
  `/etc/ssh/authorized_keys`; tunnels and the user rc file are off. A key that
  the output lacks is the finding of that key. The sshd configuration has a
  line `Match User` and the account's name, alone, in `sshd_config` or a
  `sshd_config.d` file.
- **The key lines (N4 sections 5.2 and 5.4).** Each line of a desk account's key
  file has exactly the options `verify-required`, `restrict`, `pty` and
  `command` naming the desk binary, a type that is the one security-key type
  sshd accepts for the account, and never `no-touch-required`; no key is on two
  desk accounts (the third hardware key gets an account of its own, so a key put
  on the owner's account is found once it is on both). An account with a key file
  and no key line yet is a note, `NoKeyLine`: at the first sitting the hardware
  keys may not have arrived. Run the check again after the hardware-key sitting,
  when no such note may remain.
- **The end of the session (N4 section 5.1 step 6 and section 5.4).** From the
  settings of the login manager (the main file `logind.conf`, which is the first
  that exists in `/etc/systemd`, `/run/systemd`, `/usr/local/lib/systemd` and
  `/usr/lib/systemd`, and its drop-ins, in the order systemd applies them) each desk account's processes are killed at the end of
  its session: the account is not in `KillExcludeUsers`, and either
  `KillOnlyUsers` lists it, or it is empty and `KillUserProcesses` is `yes`;
  and `RemoveIPC` is `yes` (it is by default). No desk account lingers. The
  user service manager of each desk account is masked: the unit of that
  manager (the name `user`, an at sign, the account's user number and
  `.service`) in `/etc/systemd/system` is a link to the null device. Each desk
  account is a whole line of `/etc/cron.deny` and `/etc/at.deny` and of no allow
  file (when an allow file exists, cron or at reads only it).
- **The kernel (N4 section 1.3 and section 5.1 step 5).** Yama's ptrace scope is
  2 or more, and a `sysctl.d` file (or `sysctl.conf`) keeps it so at the next
  boot. The home, the daemon and the launcher need no unprivileged ptrace (joint
  review, Q11): that is why 2 is safe for them; debuggers on the host would need
  root. Check that nothing else on the AI host needs it.

## The listing

One record a line, with a fixed first word (blank lines and lines that start
with `#` are ignored):

| Record | What it says |
|---|---|
| `instance INST16` | the one instance file of the launcher, by its name without `.conf`; `instance none` or `instance many` when there is not exactly one |
| `passwd NAME:UID:GID:SHELL` | every line of `/etc/passwd`, without the comment and the home folder |
| `deskhome ACCOUNT PATH` | the home folder of each desk account, never that of an account that only a line of the desk map names: that account has its other records, but no record of its home or of what is below it (a home with an at sign or a plus sign in it is a `badname`, a stop: the listing writes an at sign as a plus sign, so the two could not be told apart) |
| `pwclass ACCOUNT CLASS` | the class of a desk account's password field: `star` (`*`), `bang` (`!`, `!!` or `!*`), `empty`, `hash` (anything else, a locked hash `!$...` too), `missing` (no entry) or `unreadable` (no readable shadow file) |
| `group NAME:GID:MEMBERS` | every line of `/etc/group` |
| `stat KIND UID GID MODE PATH` | KIND `d`, `f`, `l` (link, never followed), `s` (socket) or `o`; MODE octal with the special bits, from `stat -c %a`; `missing - - - PATH` or `unreadable - - - PATH` when the path cannot be read; for the desk map, `desk.conf`, the desk socket folder and socket, the state folders, each key file, the socket unit, each desk home and every entry below it (at any depth, on one filesystem), the unit of each desk account's user service manager (its record ends with `-> TARGET` when it is a link), and every folder above each of them. An at sign in a path is written as a plus sign |
| `homemount PATH` | a folder below a desk home whose device number is not the home's, so it is on another filesystem (a mount point, a btrfs subvolume) and the collector did not go into it: nothing below it is in any record. It follows the folder's `stat` record. An at sign in the path is written as a plus sign. A bind mount of the same filesystem has the home's number and is searched like a folder |
| `deskmapsize BYTES`, `deskmapeof lf`, `nolf` or `empty`, `deskmapbad COUNT` | the size of the desk map, whether its last byte is a line feed, and how many of its bytes are neither a line feed nor printable ASCII |
| `deskmap N TEXT` | line N of the desk map, a comment line as `#` alone (a link, or a file that is not regular, is not read) |
| `deskconfsize BYTES`, `deskconfbad COUNT`, `deskconf N TEXT` | the size of `desk.conf`, how many of its bytes are neither printable ASCII nor a tab, a carriage return or a line feed, and its lines the same way as the desk map's (tabs and carriage returns kept, as the desk binary trims them) |
| `sshdmatch PATH N TEXT` | line N of `/etc/ssh/sshd_config` or of a `sshd_config.d/*.conf` file whose first word is `Match` (in any case), with its blanks folded |
| `sshd ACCOUNT KEY VALUE` | (no record holds an at sign: in these values, and in a key line's options and type, it is written as a plus sign) each key of sshd's effective settings for the account that the check keeps (all others are dropped: host keys, ciphers, listen addresses): `forcecommand`, `authenticationmethods`, `pubkeyauthoptions`, `pubkeyacceptedalgorithms`, `authorizedkeyscommand`, `authorizedkeyscommanduser`, `authorizedprincipalsfile`, `authorizedprincipalscommand`, `trustedusercakeys`, `acceptenv`, `permituserenvironment`, `strictmodes`, `maxsessions`, `disableforwarding`, `clientaliveinterval`, `clientalivecountmax`, `usepam`, `authorizedkeysfile`, `permittunnel`, `permituserrc`; `sshd ACCOUNT unavailable` when sshd failed or printed nothing |
| `keyline ACCOUNT N OPTIONS TYPE BLOBSHA` | each key line of the account's key file: the options as written (`-` for none, a blank inside a quoted value shown as `?`), the key type, and the SHA-256 of the key's text; never the key and never its comment. `keybad ACCOUNT N` for a line that cannot be split |
| `logind ORDER PATH KEY VALUE` | each assignment of `KillUserProcesses`, `KillOnlyUsers`, `KillExcludeUsers` and `RemoveIPC` in the `[Login]` section of the main file and of the `logind.conf.d/*.conf` drop-ins of `/etc/systemd`, `/run/systemd`, `/usr/local/lib/systemd` and `/usr/lib/systemd` (the main file is the first `logind.conf` of those four places; an entry of any type counts, so an empty file, or a link to the null device, hides the later ones), numbered in the order systemd applies them (the main file first; drop-ins by file name across the folders, a name in an earlier folder hiding the same name in a later one). In a list, every user name that is not a desk or service account is `-`, and an empty value is `(empty)` |
| `linger ACCOUNT` | each desk account that has a file in `/var/lib/systemd/linger` |
| `crondeny`, `cronallow`, `atdeny`, `atallow ACCOUNT yes`, `no`, `nofile` or `unreadable` | whether the desk account is a whole line of that file (`nofile`: an allow file that is not there); no other name of those files is printed |
| `yama N` or `yama missing` | `/proc/sys/kernel/yama/ptrace_scope` |
| `sysctl ORDER PATH VALUE` | each assignment of `kernel.yama.ptrace_scope` in `/etc/sysctl.d`, `/run/sysctl.d`, `/usr/local/lib/sysctl.d` and `/usr/lib/sysctl.d` (by file name across them, an earlier folder hiding a file of the same name) and then in `/etc/sysctl.conf` |
| `sockunit KEY VALUE` | the `[Socket]` lines of the socket unit, read as systemd reads them (leading blanks stripped; blank and comment lines skipped; an empty value as `-`); a line of that section the check cannot read as `KEY=VALUE`, or that ends in a backslash, is a `badline sockunit N`, a stop. The unit is not read, and has no `sockunit` record, when it is a link or when `/etc/systemd` or `/etc/systemd/system` is, nor when it or one of the two folders is not root's or can be written by its group or by others |
| `unit KIND PATH` or `unit l PATH -> TARGET` | each entry named like the socket unit, like its drop-in folder or like the prefix folder `ataniqd-.socket.d`, in the system unit search paths, two levels down; and, of a folder `socket.d` that lies directly in a search path, each `*.conf` file or link, or `socket.d` itself when it is a link (never followed) or on another filesystem than its search path (kind `d`, not entered); and each link directly in a search path whose name ends in `.socket` (not the unit's own) and whose target contains `ataniqd-desk.socket` (it is a finding only when that is one of the target's parts; the target is not resolved or opened). Any other `socket.d` with no `*.conf` gives no record |
| `badname PATH`, `badline WHAT N` | something the collector could not list safely or parse: a stop |

## What the kit refuses

One line for each refusal, with its source (N4 section 5.4 and the others
named), the case of `self-test/` that trips it, and the kind it prints:

1. [N4 5.4] a key file, home or dotfile the desk user can write: the key file is not a regular file of root, mode 0644 (case `key-file-writable`: `KeyFileWritable`)
2. [N4 5.4] the key file is a link (case `key-file-link`: `KeyFileWritable`)
3. [N4 5.4] the key file is missing (case `key-file-missing`: `KeyFileWritable`)
4. [N4 5.4] a folder above the key file that its group or others can write (case `key-file-folder-writable`: `KeyFileWritable`)
5. [N4 5.4] the home of a desk account owned by the desk account, or not root's (case `home-writable`: `HomeWritable`)
6. [N4 5.4] a folder above the home that others can write (case `home-folder-writable`: `HomeWritable`)
7. [N4 5.4] a dotfile in the home owned by the desk account (case `dotfile-writable`: `DotfileWritable`)
8. [N4 5.4] a link in the home (case `dotfile-link`: `DotfileWritable`)
9. [N4 5.4] a file in the home that a group of the desk account can write (case `dotfile-group-writable`: `DotfileWritable`)
10. [N4 5.4] the desk socket folder not owned by root (case `desk-socket-folder-not-root-owned`: `DeskSocketFolderNotRootOwned`)
11. [N4 5.4] the desk socket folder is a link (case `desk-socket-folder-link`: `DeskSocketFolderNotRootOwned`)
12. [N4 5.4] the desk socket folder with a group other than the desk group (case `desk-socket-folder-group`: `DeskSocketFolderGroup`)
13. [N4 5.4] the desk socket folder with a mode other than 0750 (case `desk-socket-folder-mode`: `DeskSocketFolderMode`)
14. [N4 5.4] the desk map with the group root, not the daemon's (root:root 0640) (case `desks-map-root-group`: `DesksMapMode`)
15. [N4 5.4] the desk map is a link (case `desks-map-link`: `DesksMapMode`)
16. [N4 5.4] the desk map that its group can write (case `desks-map-group-writable`: `DesksMapMode`)
17. [N4 5.4] desk.conf not exactly root:root 0644, here root:ataniqd 0640, which the desk binary could not read (case `desk-conf-mode`: `DeskConfMode`)
18. [N4 5.4] a locked `!` password with sshd's effective `usepam` not `yes` (case `locked-without-pam`: `LockedWithoutPam`)
19. [N4 5.4] a desk account whose login shell is a shell (case `desk-shell-is-a-shell`: `DeskShellIsAShell`)
20. [N4 5.4] the desk in the group of a holder (case `desk-in-holder-group`: `DeskInServiceGroup`)
21. [N4 5.4] the desk in the group of a workload (case `desk-in-workload-group`: `DeskInServiceGroup`)
22. [N4 5.4] the desk in the daemon's group (case `desk-in-daemon-group`: `DeskInServiceGroup`)
23. [N4 5.4] the desk in the home's group (case `desk-in-home-group`: `DeskInServiceGroup`)
24. [N4 5.4] the desk in the group `wheel`, `sudo` or `admin` (case `desk-in-sudo-group`: `DeskInSudoGroup`)
25. [N4 5.4] the desk in a group of any other kind, a lead's for one (case `desk-in-other-group`: `DeskInOtherGroup`)
26. [N4 5.4] a shared account: its user number is another account's (case `shared-account`: `SharedAccount`)
27. [N4 5.4] a shared account: another account is in the desk account's own group (case `shared-account-group`: `SharedAccount`)
28. [N2 6.3] the desk map that others can read, here root:ataniqd 0644 (case `desks-map-world-readable`: `DesksMapWorldReadable`)
29. [N2 6.3] the desk map of N4's older rule, root:root 0644, which others can read (case `desks-map-n4-mode`: `DesksMapWorldReadable`)
30. [N2 6.3] desk.conf that its group can write, here root:root 0664 (case `desk-conf-writable`: `DeskConfMode`)
31. [N2 4.1] the desk in the launch group (case `desk-in-launch-group`: `DeskInLaunchGroup`)
32. [N2 4.1] the desk in the home gate group (case `desk-in-homegate-group`: `DeskInHomegateGroup`)
33. [N2 4.1] a desk account with a service account's user number, in passwd and in the map (case `desk-uid-is-service-uid`: `DeskUIDIsServiceUID`)
34. [N2 4.1] a line of the desk map with the daemon's user number (case `desk-map-names-daemon-uid`: `DeskUIDIsServiceUID`)
35. [N2 4.1] a desk account whose primary group is not its own (case `desk-primary-group-not-own`: `DeskPrimaryGroup`)
36. [N2 4.1] a desk account that is not in the desk group (case `desk-not-in-desk-group`: `DeskNotInDeskGroup`)
37. [N2 4.2] the desk socket with the mode 0666 (case `desk-socket-mode`: `DeskSocketNotFromManager`)
38. [N2 4.2] the socket unit missing (case `desk-socket-unit-missing`: `DeskSocketNotFromManager`)
39. [N2 4.2] the socket unit with another mode than 0660 (case `desk-socket-unit-options`: `DeskSocketNotFromManager`)
40. [N2 4.2] the socket unit that sets a key twice (case `desk-socket-unit-twice`: `DeskSocketNotFromManager`)
41. [N2 4.2] a drop-in folder of the socket unit (case `desk-socket-dropin`: `DeskSocketNotFromManager`)
42. [N2 4.2] a copy of the socket unit in a folder systemd reads first (case `desk-socket-shadow-copy`: `DeskSocketNotFromManager`)
43. [N4 1.4] the desk map with a leading-zero user number (case `desks-map-grammar`: `DesksMapGrammar`)
44. [N4 1.4] the desk map with no entry (case `desks-map-no-entry`: `DesksMapGrammar`)
45. [N4 1.4] the desk map whose last line has no line feed (case `desks-map-no-final-lf`: `DesksMapGrammar`)
46. [N4 1.4] a map line whose user number is not the account's (case `desks-map-uid-mismatch`: `DesksMapAccountMismatch`)
47. [N4 1.4] a desk account with no line in the map (case `desk-not-in-map`: `DesksMapAccountMismatch`)
48. [N4 1.4] the desk owner's line that is not desk:owner (case `desks-map-owner-name`: `DesksMapAccountMismatch`)
49. [N4 1.4] desk.conf with a uid of 0 (case `desk-conf-grammar`: `DeskConfGrammar`)
50. [N4 1.4] desk.conf that names another instance's socket (case `desk-conf-wrong-socket`: `DeskConfTarget`)
51. [N4 1.4] desk.conf that names another uid than the daemon's (case `desk-conf-wrong-uid`: `DeskConfTarget`)
52. [dev 4.3] desk.conf that names a socket under the dev launch run folders (case `desk-conf-dev-socket`: `DeskConfDevSocket`)
53. [N4 5.1] no desk owner account (case `desk-owner-missing`: `DeskOwnerMissing`)
54. [N4 5.1] a desk account with a password field of a hash (case `desk-account-has-password`: `DeskAccountHasPassword`)
55. [N4 5.1] a desk account with no shadow entry (case `desk-account-has-password-missing`: `DeskAccountHasPassword`)
56. [N4 5.1] a state folder of a desk account with a mode other than 0700 (case `desk-state-folder`: `DeskStateFolder`)
57. [N4 5.1] the state folder that others can write (case `desk-state-parent-mode`: `DeskStateFolder`)
58. [N4 5.4] no Match block for the desk account in the sshd configuration (case `sshd-match-missing`: `SshdMatchMissing`)
59. [N4 5.4] sshd's effective ForceCommand not the desk binary (case `sshd-force-command`: `SshdForceCommand`)
60. [N4 5.4] sshd's effective AuthenticationMethods not exactly publickey (case `sshd-authentication-methods`: `SshdAuthenticationMethods`)
61. [N4 5.4] sshd's effective PubkeyAuthOptions without verify-required (case `sshd-verify-required`: `SshdVerifyRequired`)
62. [N4 5.4] sshd's effective PubkeyAcceptedAlgorithms with more than one security-key type (case `sshd-algorithms`: `SshdAlgorithms`)
63. [N4 5.4] sshd's effective AuthorizedKeysCommand not none (case `sshd-keys-command`: `SshdKeysCommand`)
64. [N4 5.4] sshd's effective AuthorizedPrincipalsFile not none (case `sshd-principals-file`: `SshdPrincipalsFile`)
65. [N4 5.4] sshd's effective TrustedUserCAKeys not none (case `sshd-user-ca-keys`: `SshdUserCAKeys`)
66. [N4 5.4] a non-empty effective AcceptEnv (case `sshd-accept-env`: `SshdAcceptEnv`)
67. [N4 5.4] PermitUserEnvironment not no (case `sshd-user-environment`: `SshdUserEnvironment`)
68. [N4 5.4] StrictModes not yes (case `sshd-strict-modes`: `SshdStrictModes`)
69. [N4 5.4] MaxSessions not 1 (case `sshd-max-sessions`: `SshdMaxSessions`)
70. [N4 5.4] DisableForwarding not yes (case `sshd-forwarding`: `SshdForwarding`)
71. [N4 5.4] ClientAliveInterval not 15 (or ClientAliveCountMax not 2) (case `sshd-client-alive`: `SshdClientAlive`)
72. [N4 5.2] AuthorizedKeysFile not the one root-owned file of the account (case `sshd-keys-file`: `SshdKeysFile`)
73. [N4 5.2] PermitTunnel not no (case `sshd-tunnel`: `SshdSessionOptions`)
74. [N4 5.2] PermitUserRC not no (case `sshd-user-rc`: `SshdSessionOptions`)
75. [N4 5.2] a key the effective settings do not list at all (fail closed) (case `sshd-missing-key`: `SshdMaxSessions`)
76. [N4 5.4] a key line with no-touch-required (case `key-no-touch-required`: `KeyNoTouchRequired`)
77. [N4 5.4] a key line of a type other than the security-key type sshd accepts (case `key-type`: `KeyType`)
78. [N4 5.2] a key line without the options verify-required, restrict, pty and command exactly (case `key-options`: `KeyOptions`)
79. [N4 5.4] the same key on two desk accounts (the third key never goes on the owner's account) (case `key-on-two-accounts`: `KeyOnTwoAccounts`)
80. [N4 5.4] a desk account whose processes the login manager would not kill: KillOnlyUsers does not list it (case `kill-not-covering`: `KillNotCovering`)
81. [N4 5.4] a desk account in KillExcludeUsers (case `kill-excludes-account`: `KillNotCovering`)
82. [N4 5.4] KillOnlyUsers emptied and KillUserProcesses not yes (case `kill-user-processes-off`: `KillNotCovering`)
83. [N4 5.1] RemoveIPC not yes (case `remove-ipc-off`: `RemoveIPCOff`)
84. [N4 5.4] lingering on for a desk account (case `linger-on`: `LingerOn`)
85. [N4 5.4] the user service manager of a desk account not masked (case `user-manager-not-masked`: `UserManagerNotMasked`)
86. [N4 5.4] the user service manager of a desk account masked to something other than the null device (case `user-manager-masked-elsewhere`: `UserManagerNotMasked`)
87. [N4 5.4] a desk account missing from the cron deny file (case `cron-deny-missing`: `CronDenyMissing`)
88. [N4 5.4] a desk account in the cron allow file (case `cron-allow-lists-account`: `CronDenyMissing`)
89. [N4 5.4] a desk account missing from the at deny file (case `at-deny-missing`: `AtDenyMissing`)
90. [N4 5.4] a desk account in the at allow file (case `at-allow-lists-account`: `AtDenyMissing`)
91. [N4 5.4] Yama's ptrace scope below 2 (case `yama-below-two`: `YamaBelowTwo`)
92. [N4 5.4] Yama not in the kernel (case `yama-missing`: `YamaBelowTwo`)
93. [N4 5.1] no sysctl.d file keeps Yama at 2 or more (case `yama-not-persistent`: `YamaNotPersistent`)
94. [N4 5.1] the last setting of Yama's scope below 2 (case `yama-sysctl-below-two`: `YamaNotPersistent`)
95. [N4 5.4] a desk home that the listing has no stat record of (case `home-not-listed`: `HomeWritable`)
96. [N4 5.4] a key file that the listing has no stat record of (case `key-file-not-listed`: `KeyFileWritable`)
97. [N2 4.2] a drop-in folder of every socket unit whose name starts with ataniqd- (case `desk-socket-prefix-dropin`: `DeskSocketNotFromManager`)
98. [N2 4.2] a drop-in of every socket unit of the host (case `desk-socket-type-dropin`: `DeskSocketNotFromManager`)
99. [N2 4.2] the socket unit that names a service other than the daemon's (case `desk-socket-unit-service`: `DeskSocketNotFromManager`)
100. [N2 4.2] the socket unit that accepts connections one by one (case `desk-socket-unit-accept`: `DeskSocketNotFromManager`)
101. [N4 1.4] desk.conf with a byte that is not printable ASCII, a tab, a carriage return or a line feed (case `desk-conf-non-ascii`: `DeskConfGrammar`)
102. [dev 4.3] desk.conf that names the recordings folder of the dev launch (case `desk-conf-dev-recordings`: `DeskConfDevSocket`)
103. [N2 4.2] a link that gives the socket unit a second name (case `desk-socket-alias`: `DeskSocketNotFromManager`)
104. [N2 4.2] a folder for the drop-ins of all socket units on another filesystem than its unit path (case `desk-socket-type-folder-mount`: `DeskSocketNotFromManager`)
105. [N4 5.4] a folder in a desk home that is on another filesystem than the home, which the check does not search (case `desk-home-mount`: `DotfileWritable`)
106. [N2 4.2] the socket unit below a folder that is a link (case `desk-socket-unit-folder-link`: `DeskSocketNotFromManager`)
107. [N2 4.2] the socket unit below a folder that others can write (case `desk-socket-unit-folder-writable`: `DeskSocketNotFromManager`)

## When the kit stops

One line for each stop. A stop is never clean; the check says what it could not
see:

1. [kit] no instance file (case `instance-none`: `InstanceUnknown`)
2. [kit] more than one instance file (case `instance-many`: `InstanceUnknown`)
3. [kit] the shadow file cannot be read (case `shadow-unreadable`: `UnreadableInput`)
4. [kit] a listing line of a shape the check does not know (case `unparsed-line`: `UnparsedLine`)
5. [kit] an account name twice in the account file (case `duplicate-name`: `UnparsedLine`)
6. [kit] sshd gave no effective settings for a desk account (case `sshd-unavailable`: `SshdUnavailable`)
7. [kit] a key line that cannot be split into options, a type and a key (case `key-line-unparsed`: `UnparsedLine`)
8. [kit] the desk map cannot be read (case `desks-map-unreadable`: `UnreadableInput`)
9. [kit] a cron or at file cannot be read (case `cron-deny-unreadable`: `UnreadableInput`)
10. [kit] the listing has no Yama record (case `record-missing`: `UnparsedLine`)
11. [kit] a desk home with an at sign in it (case `desk-home-at-sign`: `UnparsedLine`)
12. [kit] a desk home with a plus sign in it (case `desk-home-plus-sign`: `UnparsedLine`)
13. [kit] a line of the socket unit's `[Socket]` section that the check cannot read (case `desk-socket-unit-unreadable-line`: `UnparsedLine`)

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

**14. KeyFileWritable.** A desk account's key file in `/etc/ssh/authorized_keys`
is missing, is a link or not a regular file, is not `root:root` with mode 0644,
or stands below a folder that is not root's or that its group or others can
write. The desk account must never be able to change its own keys: make the
file a regular file of root, mode 0644, in folders only root can write.

**15. HomeWritable.** The home folder of a desk account is missing, is a link, is
not owned by root, or can be written by its group or by others, or a folder
above it can. Make the home a folder of root that nobody else can write.

**16. DotfileWritable.** Something in a desk home is owned by the desk account,
can be written by a group the account is in or by others, is a link, or is a
folder on another filesystem than the home (a mount point, or a btrfs
subvolume, which has a device number of its own). The check does not go into
such a folder, so what is below it cannot be judged, and it is refused even
when it is empty. The home should hold nothing the account can change, so that
no rc file or startup file can be planted: remove it as root, or make it
root's and not writable by the account; for a folder on another filesystem,
take the mount away, or the folder. A bind mount of the same filesystem has the
device number of the home and is searched like a folder.

**17. DeskStateFolder.** The desk state folder is not `root:root` with mode 0755,
or the folder of a desk account in it is missing, is not owned by that account,
or has a mode other than 0700. Make it so.

**18. DeskSocketFolderNotRootOwned.** The desk folder in the instance's runtime
folder is missing, is a link, is not a folder, or is not owned by root, so a
desk account could replace the socket in it. Make it a folder of root.

**19. DeskSocketFolderGroup.** The desk folder has a group other than the desk
group. Give it the desk group.

**20. DeskSocketFolderMode.** The desk folder has a mode other than 0750. Make it
0750.

**21. DeskSocketNotFromManager.** The desk socket is not made by the system
manager as the layout says: the socket is not owned by root with the desk group
and mode 0660; or the socket unit is missing, is not a regular file of root that
others cannot write, stands below a folder that is a link, is not root's or can
be written by others (`/etc/systemd` and `/etc/systemd/system`, and any other
folder above it; the kit does not read the unit through a link there, nor when
it or one of those two folders is not root's or can be written by others, and a
unit that someone else can replace after the check is never clean), or does not set `ListenStream` to the desk socket's path,
`SocketUser` to root, `SocketGroup` to the desk group, `SocketMode` to 0660 and
`FileDescriptorName` to the descriptor name, once each (and no other way to
listen); or it gives a `Service` other than the daemon's unit, or an `Accept`
other than no, so that another service, or one of its own for each connection,
would get the desk (either may be left out, and an empty value is refused; with
no `Service`, systemd pairs the socket with `ataniqd-desk.service`, not with the
daemon, which the kit does not judge, see Limits); or a
drop-in for the unit, or a copy or a link of it in a folder systemd reads before
`/etc/systemd/system`, stands in a unit path. The kit looks for three drop-in
folders: the unit's own (`ataniqd-desk.socket.d`) and the one of every socket
unit whose name starts with `ataniqd-` (`ataniqd-.socket.d`), both refused even
when empty, and the one of all socket units (`socket.d`), refused for each
`.conf` in it that is not a link to the null device, when it is itself a link,
and when it is on another filesystem than its unit path (the check does not go
into a mount, so its files cannot be judged; an empty one is refused too, and a
bind mount of the same filesystem is searched like a folder). The owner removes
the mount or puts the folder on the filesystem of its unit path. A link in a
unit path whose name ends in `.socket` and whose target has
`ataniqd-desk.socket` as one of its parts (a second name, or alias, of the
unit, which gets the drop-ins of that name too) is refused with or without a
folder for them: the layout has no second name, and the kit does not work out
which link wins or follow the target. Remove the link that gives the second
name. A link in a wants folder, such as `sockets.target.wants/ataniqd-desk.socket`,
is no alias and stays. Make `/etc/systemd` and `/etc/systemd/system` real
folders of root that others cannot write (the distribution makes both so, mode
0755). Any other unit path that is a link is searched through it, as systemd
does, and is not refused for it. Fix the unit as root, and have the system manager make
the socket again. An absent socket is only a note: it appears when the unit first listens.

**22. DesksMapWorldReadable.** The desk map can be read by others. N4's older
rule (`root:root`, mode 0644) is refused: the layout is group of the daemon, mode
0640. Make it so.

**23. DesksMapMode.** The desk map is missing, is a link or not a regular file,
is not owned by root, has a group other than the daemon's, can be written by its
group or by others, has a set-id or sticky bit, has a mode other than 0640, or
stands below a folder that is not root's or that others can write. Make it a
regular file of root, the daemon's group, mode 0640.

**24. DesksMapGrammar.** The desk map breaks the grammar the daemon reads, and
the daemon would refuse the whole file: printable ASCII only, every line ending
in a line feed (the last too), at most 16 KiB and 64 entries, each line empty, a
comment, or exactly a user number (1 to 4294967294, no leading zero), an account
name, `desk:` and a name, and `owner`, with single spaces, at least one entry,
and no user number, account or name twice. The finding names the first line that
breaks it. Correct that line.

**25. DesksMapAccountMismatch.** A line of the desk map names an account that is
not in `/etc/passwd`, does not start with the desk prefix or is that prefix
alone, or gives an account a user number other than its own; or a desk account
has no line; or the line of the desk owner is not `desk:owner`. Make the map and
the accounts agree. The kit judges an account that a line names as a desk
account, but does not list or judge its home when its name is not a desk
account's. (When the map breaks the grammar, only that is reported, until it is
fixed.)

**26. DeskConfMode.** `desk.conf` is missing, is a link or not a regular file, is
not exactly `root:root` with mode 0644 (the desk binary runs as the desk account
and must read it, and nobody may write it), or stands below a folder that is not
root's or that others can write. Make it so.

**27. DeskConfGrammar.** `desk.conf` breaks the grammar the desk binary reads:
lines of `key=value` (spaces, tabs and carriage returns around key and value
trimmed), blank lines and comments, the keys `socket` and `uid` once each, the
optional key `recordings` at most once, with it the optional key `playback` at
most once, whose only value is `on`, and nothing else, a socket that is an absolute path of at most 107 bytes with no
empty, `.` or `..` element and no trailing slash, a `recordings` path that is
absolute and clean (no empty, `.` or `..` element, no trailing slash, not the
root alone), a `uid` that is a positive number that fits 32 bits, at most 4 KiB.
The kit also refuses a byte that is not printable ASCII, a tab, a carriage
return or a line feed, anywhere in the file, in a comment too, where the desk
accepts it. The finding names the reason, never the byte. Correct the file.

**28. DeskConfDevSocket.** `desk.conf` names a socket under the dev launch run
folders, or its `recordings` line names the dev launch's recordings folder or one
below it: residue of a dev launch on a production host. The finding on the
`recordings` line names the dev launch's folder, not the line's value. Remove
what the dev launch left, and write `desk.conf` again with this instance's
socket, and with this layout's recordings folder or no `recordings` line.

**29. DeskConfTarget.** `desk.conf` does not name this instance's desk socket, or
a user number other than the daemon's. Write it again with the socket path the
socket unit listens on and the daemon's user number.

**30. SshdMatchMissing.** No line of the sshd configuration (`sshd_config`, or a
`sshd_config.d` file) is exactly `Match User` and the account's name. Add the
block for the account, as the install steps of N4 section 5.2 say. The check
reads the text of the files; sshd's real answer is in the findings that follow.

**31. SshdForceCommand.** sshd's effective `ForceCommand` for a desk account is
absent or is not the desk binary. Set it in the account's `Match` block, so that
every login runs the desk binary and nothing else.

**32. SshdAuthenticationMethods.** sshd's effective `AuthenticationMethods` for a
desk account is not exactly `publickey`. Set it in the account's `Match` block.

**33. SshdVerifyRequired.** sshd's effective `PubkeyAuthOptions` for a desk
account does not hold `verify-required`, so that a security key could log in
without its PIN. Set it in the account's `Match` block.

**34. SshdAlgorithms.** sshd's effective `PubkeyAcceptedAlgorithms` for a desk
account is not exactly one security-key type (`sk-ssh-ed25519`, or
`sk-ecdsa-sha2-nistp256` when the keys are ecdsa-sk, each with the suffix of the
OpenSSH name, which the listing writes with a plus sign). Anything more
lets a plain key, or a certificate, log in with no touch and no PIN. Set it in
the account's `Match` block.

**35. SshdKeysCommand.** sshd's effective `AuthorizedKeysCommand` for a desk
account is not `none`, so a command could supply keys. Set it to `none` in the
account's `Match` block.

**36. SshdPrincipalsFile.** sshd's effective `AuthorizedPrincipalsFile` or
`AuthorizedPrincipalsCommand` for a desk account is not `none`. Set both to `none`
in the account's `Match` block.

**37. SshdUserCAKeys.** sshd's effective `TrustedUserCAKeys` for a desk account is
not `none`, so a user certificate could log in. Set it to `none` in the account's
`Match` block (to verify at the sitting that the installed sshd accepts that
inside a `Match` block).

**38. SshdAcceptEnv.** sshd's effective `AcceptEnv` for a desk account is not
empty, so the client could set environment variables. Give the account's `Match`
block an empty `AcceptEnv`, which replaces any global list.

**39. SshdUserEnvironment.** sshd's `PermitUserEnvironment` is not `no`. It is a
global setting: set it in the main sshd configuration.

**40. SshdStrictModes.** sshd's `StrictModes` is not `yes`. It is a global setting:
set it in the main sshd configuration.

**41. SshdMaxSessions.** sshd's effective `MaxSessions` for a desk account is not
1. Set it in the account's `Match` block. (It stops multiplexing on one
connection; it does not stop a second connection.)

**42. SshdForwarding.** sshd's effective `DisableForwarding` for a desk account is
not `yes`. Set it in the account's `Match` block.

**43. SshdClientAlive.** sshd's effective `ClientAliveInterval` for a desk account
is not 15, or its `ClientAliveCountMax` is not 2, so that a dead connection could
hold the session. Set both in the account's `Match` block. (A stricter pair is a
reviewed change of the kit.)

**44. SshdKeysFile.** sshd's effective `AuthorizedKeysFile` for a desk account is
not exactly `/etc/ssh/authorized_keys/%u`, the one file of root for the account.
Set it in the account's `Match` block.

**45. SshdSessionOptions.** sshd's effective `PermitTunnel` or `PermitUserRC` for a
desk account is not `no`. Set both in the account's `Match` block.

**46. KeyNoTouchRequired.** A key line of a desk account has the option
`no-touch-required`, so that the key would work with no touch. Remove the line,
and enroll the key again without the option.

**47. KeyType.** A key line of a desk account has a key type other than the one
security-key type sshd accepts for it. Replace the line with a key of that type.

**48. KeyOptions.** A key line of a desk account does not have exactly the options
`verify-required`, `restrict`, `pty` and `command` naming the desk binary, once
each and nothing else. Write the line again with those options.

**49. KeyOnTwoAccounts.** The same key is on two desk accounts. The third hardware
key never goes on the owner's account: it gets an account of its own. Remove the
key from one of the two.

**50. KillNotCovering.** The login manager would not kill the processes of a desk
account when its session ends: the account is in `KillExcludeUsers`, or
`KillOnlyUsers` is set and does not list it, or `KillOnlyUsers` is empty and
`KillUserProcesses` is not `yes`. Put `KillUserProcesses=yes` and `KillOnlyUsers`
naming the desk accounts in a `logind.conf.d` drop-in, and make sure no later
drop-in changes it. To verify at the sitting: read the whole effective
configuration (`systemd-analyze cat-config systemd/logind.conf`) and check the
rule against logind's source for the installed version; this kit applies the
rule as the list above says.

**51. RemoveIPCOff.** The login manager does not remove the shared memory and
semaphores of a desk account when its last session ends (`RemoveIPC` is not
`yes`). Put `RemoveIPC=yes` in a `logind.conf.d` drop-in. (It is `yes` unless
something sets it otherwise.)

**52. LingerOn.** A desk account is set to linger, so that systemd would keep a
user manager of its own running after its session ends. Turn lingering off for
it.

**53. UserManagerNotMasked.** The user service manager of a desk account is not
masked: its unit in `/etc/systemd/system` is not a link to the null device. Mask
it. To verify at the sitting that logins still work with it masked; if they do
not, a follow-up row of this kit will define what to do instead, and the kit
accepts only the mask until then.

**54. CronDenyMissing.** A desk account is not a whole line of `/etc/cron.deny`, or
it is in `/etc/cron.allow` (and cron then reads only that file). Put the account
in `cron.deny` and out of `cron.allow`.

**55. AtDenyMissing.** A desk account is not a whole line of `/etc/at.deny`, or it
is in `/etc/at.allow`. Put the account in `at.deny` and out of `at.allow`.

**56. YamaBelowTwo.** `kernel.yama.ptrace_scope` is below 2, or Yama is not in the
kernel. At 0 or 1 a process can read the memory of another process of its user.
Set it to 2 in a `sysctl.d` file, after checking that nothing of the home, the
daemon and the launcher needs an unprivileged ptrace (it does not: joint review,
Q11) and that nothing else on the host does.

**57. YamaNotPersistent.** No `sysctl.d` file, and not `sysctl.conf`, sets
`kernel.yama.ptrace_scope` to 2 or more as its last word, so the setting would be
lost at the next boot. Put it in a `sysctl.d` file.

**58. InstanceUnknown (stop).** There is not exactly one instance file, so the
check cannot name the desk socket's path. Put exactly one instance file in
place, as the install steps say, and run the check again.

**59. UnreadableInput (stop).** The check could not read a path it needs, or could
not read the password class of a desk account. Run it as root, and fix the path
or file it names.

**60. UnparsedLine (stop).** A line of the listing has a shape the check does not
know, an account or group name is twice in its file, a key line cannot be split
into options, a type and a key, or something could not be listed or read safely
(an entry whose name has a blank or a character that cannot be printed, a
desk home with an at sign or a plus sign in it, a line of the socket unit's
`[Socket]` section that cannot be read as `KEY=VALUE`, a file that could not be
read). Read what the stop names, and run the check again from
a copy of the script that you have compared with the reviewed hash.

**61. SshdUnavailable (stop).** sshd gave no effective settings for a desk account:
its test mode failed or printed nothing, so nothing of its settings can be
judged. Run sshd's test mode by hand for the account to see why, fix the sshd
configuration, and run the check again.

## Limits

- The kit judges what the host's files and tools say, in one run. It cannot
  tell which hardware key a public key is, and it does not read keys' comments:
  key 3 is recognized only by its key appearing on two desk accounts.
- The `Match` check reads the text of `sshd_config` and its `sshd_config.d`
  files, not what sshd includes from elsewhere, and a `Match` line written in
  any other form than one criterion and one name is not found. sshd's effective
  settings are for one probe address; the desk's `Match` block names only the
  user, so the address does not change them.

- The kit's rule for the login manager is to verify against the installed
  systemd (`systemd-analyze cat-config systemd/logind.conf`, and logind's source
  for that version). As the main file the kit reads the first `logind.conf` of
  `/etc/systemd`, `/run/systemd`, `/usr/local/lib/systemd` and
  `/usr/lib/systemd`; the installed systemd may read only the one of
  `/etc/systemd`, so always make that comparison. Beside the main file the kit
  reads the four `logind.conf.d` folders, only.
- The kit does not work out that a link to the null device in the `socket.d` of
  one unit path hides the file of the same name in the `socket.d` of a later
  one: it reports that file, which can only make it refuse more.
- The kit refuses a link that gives the desk socket's unit a second name (an
  alias), and does not search for the drop-in folders of that name: the refusal
  covers them. It refuses such a link whether or not another unit path masks it
  or its target lies outside the unit paths (systemd then takes it as a unit of
  its own): it does not work out which link wins.
- Two search paths with the same device and inode are read once, under the
  first. If one is a bind mount of the other and a `socket.d` is mounted below
  the second alone, the kit does not see it. That layout needs root.
- The sudo rules of a desk account are AP14's check (`deploy/ai-host/ap14-level1.sh`),
  not this kit's. The trust root and the digest of the desk binary are the
  service-user kit's (`deploy/ai-host/svc-users`). Whether sshd needs the desk
  binary in `/etc/shells` (if `pam_shells` is on) is for the sitting to verify,
  as N4 section 5.1 says.
- The kit neither lists nor judges a unit named `ataniqd-desk.service`, which
  systemd pairs with the desk socket's unit when that has no `Service=`. So an
  absent `Service=` is accepted and not judged, though the socket would then not
  hand its connections to the daemon. `deploy/ai-host/svc-users/install.sh`
  always writes `Service=` with the daemon's unit of its names file, which is
  `ataniqd.service` with the release names.
- The kit needs a POSIX `awk`; it was tested with GNU awk only.
- A control character, or a byte that is not ASCII, in a file the kit reads shows
  as `?` in the listing. In `desk.conf` the kit counts every byte that is not
  printable ASCII, a tab, a carriage return or a line feed, and refuses the file
  when there is one. The desk refuses a NUL in the path of the socket or of the
  recordings and accepts any other such byte there. It accepts each of them in
  a comment, and trims those that it takes for a blank (a form feed, a vertical
  tab, some blanks that are not ASCII) at the ends of a line, a key and a
  value. So the kit may refuse a file that the desk accepts, never accept a file
  whose text the desk refuses.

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
