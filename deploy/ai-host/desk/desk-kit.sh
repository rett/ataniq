#!/bin/sh
# desk-kit.sh: the read-only check of the desk accounts of N4 section 5 on an
# AI host: the account and its groups, its files, sshd's effective settings for
# it, its key lines, its session-end rules, the desk socket folder and socket,
# the desk map and desk.conf, and Yama. It creates, changes and starts nothing:
# every change is the owner's, by hand, from the steps of README.md.
#
#   desk-kit.sh --check
#   desk-kit.sh --self-test [--fixtures DIR]
#   desk-kit.sh --self-test --tree DIR
#
#   --check      read-only, run as root (it reads /etc/shadow, the desk map, and
#                runs sshd -T). It reads the host once into a listing
#                (host_list), then judges only that listing, and prints the
#                listing, what it found, plain steps for the owner (never a
#                command), and the result.
#   --self-test  unprivileged only (it refuses root). Judges the saved
#                listings of the cases in self-test/ beside the script, read
#                in place, and compares each report with the case's
#                expected.txt. It reads nothing of the host, runs no collector
#                and writes nothing. With --fixtures DIR it prints the report
#                of the one case DIR (its host.txt, a whole listing, or its
#                patch.txt, applied to self-test/clean/host.txt in memory);
#                with --tree DIR it prints the listing --check would make if
#                DIR were / (the tests use both), reading the saved output of
#                sshd -T for each account from DIR/sshd-effective/ACCOUNT.
#
# The kit runs no systemctl, busctl, systemd-run, loginctl, sudo, su, runuser,
# ssh, ssh-keygen, sysctl or crontab, in any mode, and starts no unit and no
# process of the managed path. The one program it runs beyond the listing tools
# is sshd -T -C, sshd's read-only test mode, which binds, starts and writes
# nothing, under --check only.
#
# PATH is set to the system folders before the first external command. POSIX
# sh, POSIX awk, and GNU coreutils, findutils and grep (stat -c, find -printf,
# sha256sum); Linux only. Until the arguments are checked it runs no program;
# then only `id -u` (in my_uid, the one place that calls id).
#
# Exit status: 0 clean (no finding, no stop); 1 findings remain, for the owner
# to fix by hand; 2 refused before anything was read (bad arguments, root for
# --self-test, not root for --check, an unusable --fixtures or --tree folder);
# 3 stopped: the check could not see everything (an unreadable or unparsed
# input, an unknown instance, sshd's settings unavailable), so it is not clean.
# A stop with findings is still 3.

# The first commands: from here on every program comes from the system folders.
# shellcheck disable=SC2016  # the awk programs are single-quoted on purpose
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
set -eu
LC_ALL=C
export LC_ALL
umask 077

ME=desk-kit.sh
NL='
'

# --- the fixed names and paths --------------------------------------------------
# Every fixed host path and account or group name this kit judges is in this
# block, one assignment a line, each with its source. The awk programs read them
# from the environment. A later row makes the block come from a names file.
L_LIB=/usr/lib/ataniq # hostlayout LibDir
L_DESK_EXE=ataniq-desk # hostlayout DeskExe
L_CONFIG=/etc/ataniq # hostlayout ConfigDir
L_DESKS=/etc/ataniq/desks # hostlayout Desks
L_INSTANCES=/etc/ataniq/launcher/instances # hostlayout LauncherInstances
L_INSTANCE_RUN=/run/ataniq # hostlayout InstanceRun
L_DESK_STATE=/var/lib/ataniq-desk # hostlayout DeskState
L_DAEMON=ataniqd # hostlayout DaemonUser
L_DAEMON_UNIT=ataniqd.service # hostlayout DaemonUnit
L_HOME=ataniq-home # hostlayout HomeUser
L_HOLDER_PREFIX=ataniq-h # hostlayout HolderUserPrefix
L_WORKLOAD_PREFIX=ataniq-w # hostlayout WorkloadUserPrefix
L_DESK_OWNER=ataniq-desk-owner # hostlayout DeskUser
L_DESK_GROUP=ataniq-desk # hostlayout DeskGroup
L_HOMEGATE_GROUP=ataniq-homegate # hostlayout HomeGateGroup
L_LAUNCH_GROUP=ataniq-launch # hostlayout LaunchGroup
L_DESK_PREFIX=ataniq-desk- # hostlayout DeskGroup + "-"
L_DESK_CONF=/etc/ataniq/desk.conf # cmd/ataniq-desk confPath
L_DEV_RUN_PREFIX=/run/ataniq-devlaunch- # hostlayout dev run prefix
L_DEV_RECORDINGS=/var/lib/ataniq-devlaunch-recordings # hostlayout dev RecordingsDir
export L_LIB L_DESK_EXE L_CONFIG L_DESKS L_INSTANCES L_INSTANCE_RUN L_DESK_STATE L_DAEMON L_HOME
export L_HOLDER_PREFIX L_WORKLOAD_PREFIX L_DESK_OWNER L_DESK_GROUP L_HOMEGATE_GROUP L_LAUNCH_GROUP
export L_DESK_PREFIX L_DESK_CONF L_DEV_RUN_PREFIX L_DEV_RECORDINGS L_DAEMON_UNIT

say() { printf '%s\n' "$*"; }
refuse() {
  printf '%s: refused: %s\n' "$ME" "$*" >&2
  exit 2
}
usage() {
  printf '%s\n' "usage: $ME --check" \
    "       $ME --self-test [--fixtures DIR]" \
    "       $ME --self-test --tree DIR" >&2
  exit 2
}

# my_uid prints the effective user number. It is the only place that calls id.
my_uid() { id -u; }

# --- arguments -----------------------------------------------------------------
# Every refusal here comes before anything is read or run on the host.
MODE=
FIX_ARG=
HAVE_FIX=0
TREE_ARG=
HAVE_TREE=0
while [ $# -gt 0 ]; do
  case $1 in
    --check | --self-test)
      [ -z "$MODE" ] || [ "$MODE" = "${1#--}" ] || refuse "give one of --check and --self-test"
      MODE=${1#--}
      ;;
    --fixtures | --tree)
      [ $# -ge 2 ] || refuse "$1 needs a value"
      case $1 in
        --fixtures)
          FIX_ARG=$2
          HAVE_FIX=1
          ;;
        *)
          TREE_ARG=$2
          HAVE_TREE=1
          ;;
      esac
      shift
      ;;
    -h | --help) usage ;;
    *) refuse "unknown argument (see --help)" ;;
  esac
  shift
done
[ -n "$MODE" ] || usage
if [ "$MODE" = check ] && { [ "$HAVE_FIX" = 1 ] || [ "$HAVE_TREE" = 1 ]; }; then
  refuse "--fixtures and --tree go with --self-test only"
fi
if [ "$HAVE_TREE" = 1 ] && [ "$HAVE_FIX" != 0 ]; then
  refuse "--tree goes alone with --self-test"
fi
if [ "$MODE" = self-test ]; then
  [ "$(my_uid)" != 0 ] || refuse "--self-test runs unprivileged: run it as an ordinary user, never as root"
else
  [ "$(my_uid)" = 0 ] || refuse "--check runs as root: it reads /etc/shadow and the desk map, and runs sshd -T"
fi

# --- the kinds ------------------------------------------------------------------
# NUMBER|finding or stop|KIND|the owner's step in prose. The number is the
# step of README.md that says the same at length. The steps never hold a
# command to paste.
KIND_TABLE='1|finding|DeskOwnerMissing|the desk owner account does not exist. Create it, as the install steps say.
2|finding|DeskShellIsAShell|a desk account has a login shell that is not the desk binary. Set its login shell to the desk binary, so that no shell starts and no rc file is read.
3|finding|LockedWithoutPam|a desk account has a locked password (a leading !) and sshd'\''s effective settings for it do not use PAM, so that the server may refuse its key. Give it the password field * (no password, not locked), or turn PAM on for it.
4|finding|DeskAccountHasPassword|a desk account has a password field that is neither * nor ! (a hash, an empty field, or no shadow entry). Set it to *, so that no password can ever open it.
5|finding|DeskUIDIsServiceUID|a desk account, or a line of the desk map, has the user number of a service account (the home, the daemon, a holder or a workload) or of root. Give the desk account a number of its own, and make the account'\''s files its own again.
6|finding|SharedAccount|a desk account'\''s user number is held by another account, or another account has the desk account'\''s own group as its primary group or is a member of it. Give each desk account a user number and a group of its own.
7|finding|DeskPrimaryGroup|a desk account'\''s primary group is not its own group of the same name. Make its own group its primary group.
8|finding|DeskNotInDeskGroup|a desk account is not a member of the desk group, or the desk group does not exist, so it cannot reach the desk socket. Create the group and add the account to it.
9|finding|DeskInLaunchGroup|a desk account is in the launch group. Take it out of that group.
10|finding|DeskInHomegateGroup|a desk account is in the home gate group. Take it out of that group.
11|finding|DeskInServiceGroup|a desk account is in the group of the home, the daemon, a holder or a workload. Take it out of that group.
12|finding|DeskInSudoGroup|a desk account is in wheel, sudo or admin. Take it out of that group.
13|finding|DeskInOtherGroup|a desk account is in a group other than its own and the desk group (a lead'\''s group, for one). Take it out of that group.
14|finding|KeyFileWritable|the key file of a desk account is missing, is a link or not a regular file, is not root:root with mode 0644, or stands in a folder that is not root'\''s or that its group or others can write. Make it a regular file of root, mode 0644, in folders only root can write; the desk account must never be able to change its own keys.
15|finding|HomeWritable|the home folder of a desk account is missing, is a link, is not owned by root, or can be written by its group or by others, or a folder above it can. Make the home a folder of root that nobody else can write, and empty.
16|finding|DotfileWritable|something in a desk home is owned by the desk account, can be written by a group the account is in or by others, is a link, or is a folder on another filesystem, which the check does not search (a mount, or a btrfs subvolume). Remove it as root, or make it root'\''s and not writable by the account; for a folder on another filesystem, take the mount away, or the folder. The home should hold nothing.
17|finding|DeskStateFolder|the desk state folder is not root:root with mode 0755, or the folder of a desk account in it is missing, is not owned by that account, or has a mode other than 0700. Make it so.
18|finding|DeskSocketFolderNotRootOwned|the desk folder in the instance'\''s runtime folder is missing, is a link, or is not owned by root, so a desk account could replace the socket. Make it a folder of root.
19|finding|DeskSocketFolderGroup|the desk folder in the instance'\''s runtime folder has a group other than the desk group. Give it the desk group.
20|finding|DeskSocketFolderMode|the desk folder in the instance'\''s runtime folder has a mode other than 0750. Make it 0750.
21|finding|DeskSocketNotFromManager|the desk socket is not made by the system manager as this layout says: the socket is not owned by root with the desk group and mode 0660, or the socket unit is missing, stands below a folder that is a link, is not root'\''s or can be written by others (the check reads no unit through a link), or does not set its listen path, user, group, mode and descriptor name as the layout says (once each), or names a service other than the daemon'\''s or accepts connections one by one, or a drop-in that reaches the unit (in its own folder, in the folder of the units whose names start with ataniqd-, or in the folder of all socket units), a shadowing copy of the unit, a link that gives the unit a second name (an alias), or a folder for the drop-ins of all socket units that is on another filesystem, which the check does not search, stands in a unit path. Fix the unit as root, make the folders above it real folders of root that others cannot write, and have the system manager make the socket again.
22|finding|DesksMapWorldReadable|the desk map can be read by others (the old rule was root:root 0644; the layout is now group ataniqd, mode 0640). Make it 0640 with the daemon'\''s group.
23|finding|DesksMapMode|the desk map is missing, is a link or not a regular file, is not owned by root, has a group other than the daemon'\''s, can be written by its group or others, has a set-id or sticky bit, has a mode other than 0640, or stands below a folder that is not root'\''s or that others can write. Make it a regular file of root, the daemon'\''s group, mode 0640.
24|finding|DesksMapGrammar|the desk map breaks the grammar the daemon reads: printable ASCII only, every line ending in a line feed, at most 16 KiB and 64 entries, each line empty, a comment or exactly a user number, an account, desk: and a name, and owner, with single spaces, and at least one entry, with no user number, account or name twice. The daemon would refuse the whole file. Make the file as the line it names says.
25|finding|DesksMapAccountMismatch|a line of the desk map names an account that is not a desk account of this host, or whose user number is not the account'\''s, or a desk account has no line, or the line of the desk owner is not desk:owner. Make the map and the accounts agree.
26|finding|DeskConfMode|desk.conf is missing, is a link or not a regular file, is not exactly root:root with mode 0644 (the desk binary runs as the desk account and must read it), or stands below a folder that is not root'\''s or that others can write. Make it so.
27|finding|DeskConfGrammar|desk.conf breaks the grammar the desk binary reads, or holds a byte that is not printable ASCII, a tab, a carriage return or a line feed (the check refuses such a byte anywhere in the file, in a comment too): lines of key=value (spaces, tabs and carriage returns around key and value trimmed), blank lines and comments, the keys socket and uid once each, the optional key recordings at most once, with it the optional key playback at most once, whose only value is on, and nothing else, an absolute clean socket path of at most 107 bytes, a recordings path that is absolute and clean (no empty, . or .. element, no trailing slash, not the root alone), a positive uid that fits 32 bits, at most 4 KiB. Make the file as the reason says.
28|finding|DeskConfDevSocket|desk.conf names a socket under the dev launch run folders, or a recordings folder that is the dev launch'\''s or lies below it, which is residue of a dev launch on a production host. Remove what the dev launch left, and write desk.conf again.
29|finding|DeskConfTarget|desk.conf does not name the desk socket of this instance, or the user number of the daemon. Write it again with this instance'\''s desk socket path and the daemon'\''s number.
30|finding|SshdMatchMissing|sshd has no Match block for the desk account of its own (one line, Match User and the account name, in the sshd configuration or a file it includes from sshd_config.d). Add the block, as the install steps say.
31|finding|SshdForceCommand|sshd'\''s effective ForceCommand for a desk account is absent or is not the desk binary. Set it in the account'\''s Match block, so that every login runs the desk binary and nothing else.
32|finding|SshdAuthenticationMethods|sshd'\''s effective AuthenticationMethods for a desk account is not exactly publickey. Set it in the account'\''s Match block.
33|finding|SshdVerifyRequired|sshd'\''s effective PubkeyAuthOptions for a desk account does not hold verify-required, so a key could log in without its PIN. Set it in the account'\''s Match block.
34|finding|SshdAlgorithms|sshd'\''s effective PubkeyAcceptedAlgorithms for a desk account is not exactly one security-key type (the ed25519 one or the ecdsa one, which the listing writes with a plus sign for sshd'\''s at sign), so a plain key, or a certificate, could log in with no touch and no PIN. Set it in the account'\''s Match block.
35|finding|SshdKeysCommand|sshd'\''s effective AuthorizedKeysCommand for a desk account is not none, so a command could supply keys. Set it to none in the account'\''s Match block.
36|finding|SshdPrincipalsFile|sshd'\''s effective AuthorizedPrincipalsFile or AuthorizedPrincipalsCommand for a desk account is not none. Set both to none in the account'\''s Match block.
37|finding|SshdUserCAKeys|sshd'\''s effective TrustedUserCAKeys for a desk account is not none, so a user certificate could log in. Set it to none in the account'\''s Match block.
38|finding|SshdAcceptEnv|sshd'\''s effective AcceptEnv for a desk account is not empty, so the client could set environment variables. Give the account'\''s Match block an empty AcceptEnv, which replaces any global list.
39|finding|SshdUserEnvironment|sshd'\''s PermitUserEnvironment is not no. It is a global setting: set it in the main sshd configuration.
40|finding|SshdStrictModes|sshd'\''s StrictModes is not yes. It is a global setting: set it in the main sshd configuration.
41|finding|SshdMaxSessions|sshd'\''s effective MaxSessions for a desk account is not 1. Set it in the account'\''s Match block.
42|finding|SshdForwarding|sshd'\''s effective DisableForwarding for a desk account is not yes. Set it in the account'\''s Match block.
43|finding|SshdClientAlive|sshd'\''s effective ClientAliveInterval for a desk account is not 15, or its ClientAliveCountMax is not 2, so a dead connection could hold the session. Set both in the account'\''s Match block.
44|finding|SshdKeysFile|sshd'\''s effective AuthorizedKeysFile for a desk account is not exactly the one root-owned file for the account. Set it in the account'\''s Match block.
45|finding|SshdSessionOptions|sshd'\''s effective PermitTunnel or PermitUserRC for a desk account is not no. Set both in the account'\''s Match block.
46|finding|KeyNoTouchRequired|a key line of a desk account has the option no-touch-required, so the key would work with no touch. Remove the line and enroll the key again without it.
47|finding|KeyType|a key line of a desk account has a key type other than the one security-key type sshd accepts for it. Replace the line with a key of that type.
48|finding|KeyOptions|a key line of a desk account does not have exactly the options verify-required, restrict, pty and command naming the desk binary, once each. Write the line again with those options and no others.
49|finding|KeyOnTwoAccounts|the same key is on two desk accounts. The third hardware key never goes on the owner'\''s account: it gets an account of its own. Remove the key from one of them.
50|finding|KillNotCovering|the login manager would not end the processes of a desk account when its session ends: the account is in KillExcludeUsers, or KillOnlyUsers does not list it, or KillOnlyUsers is empty and KillUserProcesses is not yes. Put KillUserProcesses=yes and KillOnlyUsers naming the desk accounts in a logind.conf.d drop-in, and make sure no later drop-in changes it (to verify at the sitting against the installed systemd).
51|finding|RemoveIPCOff|the login manager does not remove the shared memory and semaphores of a desk account when its last session ends (RemoveIPC is not yes). Put RemoveIPC=yes in a logind.conf.d drop-in.
52|finding|LingerOn|a desk account is set to linger, so systemd would keep a user manager of its own running after the session ends. Turn lingering off for it.
53|finding|UserManagerNotMasked|the user service manager of a desk account is not masked: the unit user@ followed by the account'\''s user number is not a link to the null device in /etc/systemd/system. Mask it. If logins then fail, a follow-up row of this kit will define what to do instead.
54|finding|CronDenyMissing|a desk account is not a whole line of /etc/cron.deny, or it is in /etc/cron.allow (cron then reads only that file). Put the account in cron.deny and out of cron.allow.
55|finding|AtDenyMissing|a desk account is not a whole line of /etc/at.deny, or it is in /etc/at.allow. Put the account in at.deny and out of at.allow.
56|finding|YamaBelowTwo|kernel.yama.ptrace_scope is below 2, or Yama is not in the kernel. At 0 or 1 a process can read the memory of another process of its user. Set it to 2 in a sysctl.d file, after checking that nothing of the home, the daemon and the launcher needs an unprivileged ptrace.
57|finding|YamaNotPersistent|no sysctl.d file or /etc/sysctl.conf sets kernel.yama.ptrace_scope to 2 or more as its last word, so the setting would be lost at the next boot. Put it in a sysctl.d file.
58|stop|InstanceUnknown|there is not exactly one instance file, so this check cannot name the desk socket'\''s path. Judge one instance at a time: put exactly one instance file in place, as the install says.
59|stop|UnreadableInput|the check could not read a path it needs, or could not read the password class of a desk account. Run it as root, and fix the path or the file it names.
60|stop|UnparsedLine|a line of the listing, or of a file this check reads, has a shape this check does not know, a name is twice in a file of accounts, or something could not be listed or read safely, so the check could not read the host whole. Read what it names, and run the check again from a copy of this script that you have compared with the reviewed hash.
61|stop|SshdUnavailable|sshd gave no effective settings for a desk account (the test mode failed, or printed nothing), so nothing of its settings can be judged. Run sshd'\''s test mode by hand for the account to see why, fix the sshd configuration, and run the check again.'

# kind_steps OUTPUT prints the owner's step for each kind of the "#kind KIND"
# lines of OUTPUT (the judges' output), in the order of KIND_TABLE.
kind_steps() {
  printf '%s\n' "$KIND_TABLE" | R_KINDS=$1 awk -F'|' '
    BEGIN { n = split(ENVIRON["R_KINDS"], k, "\n"); for (i = 1; i <= n; i++) if (substr(k[i], 1, 6) == "#kind ") want[substr(k[i], 7)] = 1 }
    ($3 in want) { print "- " $3 ": " $4 " (README, step " $1 ")" }
  '
}

# --- the listing: what --check reads --------------------------------------------
#
# A listing has one record per line, with a fixed first word, and names every
# value as it is. It never holds the password field of an account, the comment
# or the home folder of a passwd entry (but a desk account's home), a key's
# comment or blob, or the name of an account that is not an Ataniq account
# outside the passwd and group records. RT is the folder that stands for /
# (empty on the host, which is --check's).
#
#   instance INST16|none|many     the one instance file of the launcher
#   passwd NAME:UID:GID:SHELL     every line of /etc/passwd
#   deskhome ACCOUNT PATH         the home folder of each desk account
#   pwclass ACCOUNT CLASS         of each desk account: star, bang, empty, hash,
#                                 missing or unreadable (never the field)
#   group NAME:GID:MEMBERS        every line of /etc/group
#   badname PATH, badline WHAT N  something the collector could not list safely
#                                 or parse
#   (and the records of the files, sshd, the key lines, the session end and
#   the kernel, below, in README.md)
#
# No record holds an at sign: in a value of sshd's settings, in a key line's
# options and type and in the path of a user manager's unit it is written as a
# plus sign (a name such as the ed25519 security-key type, with its suffix, is
# then not taken for a mail address).
#
# Blank lines and lines that start with # are ignored.
RT=
# SSHD_RUN is 1 only under --check, the one mode that asks sshd for its settings.
SSHD_RUN=0
# SSHD_KEYS are the keys of the effective settings that the kit keeps.
SSHD_KEYS='forcecommand authenticationmethods pubkeyauthoptions pubkeyacceptedalgorithms authorizedkeyscommand authorizedkeyscommanduser authorizedprincipalsfile authorizedprincipalscommand trustedusercakeys acceptenv permituserenvironment strictmodes maxsessions disableforwarding clientaliveinterval clientalivecountmax usepam authorizedkeysfile permittunnel permituserrc'
export SSHD_KEYS

# bad_name NAME: succeeds when NAME is empty or holds a blank or a character
# that cannot be printed.
bad_name() {
  case $1 in
    '' | *[![:graph:]]*) return 0 ;;
  esac
  return 1
}

# shown TEXT prints TEXT with every character that cannot be printed, and every
# blank, as ?.
shown() { printf '%s' "$1" | tr -c '[:graph:]' '?'; }

# ent_names DIR prints the entry names of DIR (below RT), one a line; an entry
# whose name cannot be listed is printed as "badname DIR/NAME" (NAME shown).
ent_names() {
  for en_e in "$RT$1"/* "$RT$1"/.[!.]* "$RT$1"/..?*; do
    [ -e "$en_e" ] || [ -L "$en_e" ] || continue
    en_n=${en_e##*/}
    if bad_name "$en_n"; then
      printf 'badname %s/%s\n' "$1" "$(shown "$en_n")"
    else
      printf '%s\n' "$en_n"
    fi
  done
}

# hex16 TEXT: succeeds when TEXT is 16 lowercase hex digits.
hex16() {
  case $1 in
    *[!0-9a-f]*) return 1 ;;
  esac
  [ ${#1} -eq 16 ]
}

# inst_stem prints the name, without .conf, of the one instance file, or none or
# many.
inst_stem() {
  is_n=0
  is_s=
  for is_f in "$RT$L_INSTANCES"/*.conf; do
    [ -e "$is_f" ] || [ -L "$is_f" ] || continue
    is_n=$((is_n + 1))
    is_s=${is_f##*/}
    is_s=${is_s%.conf}
  done
  case $is_n in
    0) say none ;;
    1) printf '%s\n' "$is_s" ;;
    *) say many ;;
  esac
}

rec_instance() {
  ri_s=$(inst_stem)
  if bad_name "$ri_s"; then ri_s=$(shown "$ri_s"); fi
  [ -n "$ri_s" ] || ri_s='?'
  printf 'instance %s\n' "$ri_s"
}

# rec_passwd prints the passwd records of /etc/passwd without the comment and
# the home folder, and the badline of a line it cannot take.
rec_passwd() {
  if ! [ -r "$RT/etc/passwd" ]; then
    say "badline passwd -"
    return 0
  fi
  awk -F: '
    /^[ \t]*$/ || /^#/ { next }
    NF == 7 && $1 ~ /^[!-~]+$/ && $3 ~ /^[0-9]+$/ && $4 ~ /^[0-9]+$/ && $7 ~ /^[!-~]*$/ { print "passwd " $1 ":" $3 ":" $4 ":" $7; next }
    { print "badline passwd " NR }
  ' "$RT/etc/passwd"
}

# desk_accounts prints "ok NAME UID HOME" for each desk account of /etc/passwd (a
# name that starts with the desk prefix and is longer than it) and for each
# other account that a line of the desk map names, and "bad NAME" for one whose
# name, or a desk account's home, cannot be used as a path. The HOME of an
# account that is not a desk account is -: its home is never listed.
desk_accounts() {
  da_p=$RT/etc/passwd
  [ -r "$da_p" ] || return 0
  da_m=
  da_f=$RT$L_DESKS
  if [ -f "$da_f" ] && ! [ -L "$da_f" ] && [ -r "$da_f" ]; then
    da_m=$(tr -c '\n[:print:]' '?' <"$da_f" 2>/dev/null || true)
  fi
  DA_M=$da_m awk -F: '
    BEGIN {
      prefix = ENVIRON["L_DESK_PREFIX"]
      n = split(ENVIRON["DA_M"], ln, "\n")
      for (i = 1; i <= n; i++) {
        if (ln[i] ~ /^#/) continue
        if (split(ln[i], w, " ") >= 2) named[w[2]] = 1
      }
    }
    NF == 7 && $1 ~ /^[!-~]+$/ {
      desk = index($1, prefix) == 1 && length($1) > length(prefix)
      if (!desk && !($1 in named)) next
      home = desk ? $6 : "-"
      if ($1 ~ /^[a-z_][a-z0-9_-]*$/ && length($1) <= 32 && $3 ~ /^[0-9]+$/ && (!desk || (home ~ /^(\/[A-Za-z0-9_.-]+)+$/ && ("/" home "/") !~ /\/\.\.?\//))) print "ok " $1 " " $3 " " home
      else { s = $1; gsub(/[^!-~]/, "?", s); print "bad " s }
    }
  ' "$da_p"
}

# rec_deskhome prints the home folder of each desk account, and nothing for an
# account that only the map names.
rec_deskhome() {
  desk_accounts | while IFS=' ' read -r dh_k dh_n _ dh_h; do
    case $dh_k in
      ok) [ "$dh_h" = - ] || printf 'deskhome %s %s\n' "$dh_n" "$dh_h" ;;
      *) printf 'badname account/%s\n' "$dh_n" ;;
    esac
  done
}

# rec_pwclass prints the class of the password field of each desk account: star,
# bang (!, !! or !*), empty, hash (anything else, a locked hash too), missing (no
# shadow entry), or unreadable (no readable shadow file). The field itself is
# never printed. This is the one place that reads /etc/shadow.
rec_pwclass() {
  rp_sh=$RT/etc/shadow
  rp_names=$(desk_accounts | while IFS=' ' read -r rp_k rp_a _; do [ "$rp_k" != ok ] || printf '%s\n' "$rp_a"; done)
  [ -n "$rp_names" ] || return 0
  printf '%s\n' "$rp_names" | while IFS= read -r rp_n; do
    if [ -f "$rp_sh" ] && [ -r "$rp_sh" ]; then
      PW_N=$rp_n awk -F: '
        BEGIN { n = ENVIRON["PW_N"]; c = "missing" }
        $1 == n && !seen { seen = 1; p = $2; if (p == "*") c = "star"; else if (p == "!" || p == "!!" || p == "!*") c = "bang"; else if (p == "") c = "empty"; else c = "hash" }
        END { print "pwclass " n " " c }
      ' "$rp_sh"
    else
      printf 'pwclass %s unreadable\n' "$rp_n"
    fi
  done
}

# rec_group prints the group records of /etc/group.
rec_group() {
  if ! [ -r "$RT/etc/group" ]; then
    say "badline group -"
    return 0
  fi
  awk -F: '
    /^[ \t]*$/ || /^#/ { next }
    NF == 4 && $1 ~ /^[!-~]+$/ && $3 ~ /^[0-9]+$/ && $4 ~ /^[!-~]*$/ { print "group " $1 ":" $3 ":" $4; next }
    { print "badline group " NR }
  ' "$RT/etc/group"
}

# tf_find DIR DEPTH [TEST...] prints "TYPE<tab>PATH<tab>TARGET<tab>DEVICE" for
# the entries of DIR (below RT), at any depth when DEPTH is 0, else down to
# DEPTH, on one filesystem, that match the find tests (PATH is relative to DIR,
# TARGET the target of a link, DEVICE the device number, which for a mount
# point is that of what is mounted, so that a caller can tell a folder that
# find did not go into; a link is never followed). When an entry has a name or a
# link target that cannot be printed it prints "badname DIR" instead, and
# nothing else; when find fails it prints "badline find DIR" after what it
# listed.
tf_find() {
  tf_d=$1
  tf_n=$2
  shift 2
  [ -d "$RT$tf_d" ] || return 0
  if [ "$tf_n" -gt 0 ]; then tf_depth="-maxdepth $tf_n"; else tf_depth=; fi
  # shellcheck disable=SC2086  # tf_depth is two words, or none
  tf_bad=$(find "$RT$tf_d" -xdev -mindepth 1 $tf_depth \( -name '*[![:graph:]]*' -o -lname '*[![:print:]]*' \) -print -quit 2>/dev/null || true)
  if [ -n "$tf_bad" ]; then
    printf 'badname %s\n' "$tf_d"
    return 0
  fi
  # shellcheck disable=SC2086
  find "$RT$tf_d" -xdev -mindepth 1 $tf_depth "$@" -printf '%y\t%P\t%l\t%D\n' 2>/dev/null || printf 'badline find %s\n' "$tf_d"
}

# folder_dev PATH prints the device number of PATH (below RT), as stat -c %d, and
# fails when it cannot. It is one line so that a test can replace it: a test
# cannot make a mount.
folder_dev() { stat -c '%d' -- "$RT$1" 2>/dev/null; }

# stat_one PATH [target] prints the stat record of PATH (below RT), from one
# stat of it; a link is not followed, and with the word target its record ends
# with the link's target.
stat_one() {
  if so_s=$(stat -c '%u %g %a %F' -- "$RT$1" 2>/dev/null); then
    so_u=${so_s%% *}
    so_s=${so_s#* }
    so_g=${so_s%% *}
    so_s=${so_s#* }
    so_m=${so_s%% *}
    case ${so_s#* } in
      directory) so_k=d ;;
      'regular file' | 'regular empty file') so_k=f ;;
      'symbolic link') so_k=l ;;
      socket) so_k=s ;;
      *) so_k=o ;;
    esac
    so_p=$(printf '%s' "$1" | tr '@' '+')
    if [ "$so_k" = l ] && [ "${2-}" = target ]; then
      so_t=$(find "$RT$1" -maxdepth 0 -printf '%l' 2>/dev/null) || so_t=
      so_t=$(shown "$so_t")
      printf 'stat l %s %s %s %s -> %s\n' "$so_u" "$so_g" "$so_m" "$so_p" "${so_t:-?}"
    else
      printf 'stat %s %s %s %s %s\n' "$so_k" "$so_u" "$so_g" "$so_m" "$so_p"
    fi
  elif [ -e "$RT$1" ] || [ -L "$RT$1" ]; then
    printf 'stat unreadable - - - %s\n' "$(printf '%s' "$1" | tr '@' '+')"
  else
    printf 'stat missing - - - %s\n' "$(printf '%s' "$1" | tr '@' '+')"
  fi
}

# paths_list prints the paths whose stat the judges read, one a line (and a
# badname or badline line for a folder it cannot list, and, after the path of a
# folder below a desk home that is on another filesystem than the home and so
# was not searched, a line "homemount PATH", an at sign written as a plus sign;
# a home whose device number cannot be read is a "badline find HOME").
paths_list() {
  printf '%s\n' "$L_DESKS" "$L_DESK_CONF" /etc/systemd/system/ataniqd-desk.socket "$L_DESK_STATE"
  pl_i=$(inst_stem)
  if hex16 "$pl_i"; then
    printf '%s\n' "$L_INSTANCE_RUN/$pl_i/desk" "$L_INSTANCE_RUN/$pl_i/desk/desk.sock"
  fi
  desk_accounts | while IFS=' ' read -r pl_k pl_n pl_u pl_h; do
    [ "$pl_k" = ok ] || continue
    printf '%s\n' "$L_DESK_STATE/$pl_n" "/etc/ssh/authorized_keys/$pl_n" "/etc/systemd/system/user@$pl_u.service"
    # An account that only the map names has no home here.
    [ "$pl_h" != - ] || continue
    printf '%s\n' "$pl_h"
    if [ "$pl_h" = / ]; then
      say "badline home -"
      continue
    fi
    # find lists a folder that is a mount point (or a subvolume) with the device
    # number of what is mounted and does not go into it, so a folder whose
    # number is not the home's is on another filesystem and was not searched.
    pl_dev=
    if [ -d "$RT$pl_h" ]; then
      if ! pl_dev=$(folder_dev "$pl_h") || [ -z "$pl_dev" ]; then
        say "badline find $pl_h"
        continue
      fi
    fi
    tf_find "$pl_h" 0 | PL_H=$pl_h PL_D=$pl_dev awk -F'\t' '
      NR > 10000 { print "badline home -"; exit }
      /^badname / || /^badline / { print; next }
      {
        p = ENVIRON["PL_H"] "/" $2
        print p
        if ($1 == "d" && ($4 "") != (ENVIRON["PL_D"] "")) { gsub(/@/, "+", p); print "homemount " p }
      }
    '
  done
}

# rec_stat prints the stat records of paths_list and of every ancestor.
rec_stat() {
  paths_list | awk '
    /^badname / || /^badline / || /^homemount / { print; next }
    { n = split($0, a, "/"); acc = ""; print "/"; for (i = 2; i <= n; i++) { acc = acc "/" a[i]; print acc } }
  ' | sort -u | while IFS= read -r rs_p; do
    case $rs_p in
      'badname '* | 'badline '* | 'homemount '*) printf '%s\n' "$rs_p" ;;
      /etc/systemd/system/user@*.service) stat_one "$rs_p" target ;;
      *) stat_one "$rs_p" ;;
    esac
  done
}

# rec_deskmap prints the desk map as records: its size, whether it ends in a
# line feed, how many of its bytes are neither a line feed nor printable ASCII,
# and its lines, a comment line as # alone. A link, or a file that is not a
# regular file, is not read: its stat record says so.
rec_deskmap() {
  rm_f=$RT$L_DESKS
  [ -f "$rm_f" ] && ! [ -L "$rm_f" ] || return 0
  if ! [ -r "$rm_f" ] || ! rm_z=$(stat -c %s -- "$rm_f" 2>/dev/null); then
    say "badline deskmap -"
    return 0
  fi
  printf 'deskmapsize %s\n' "$rm_z"
  if [ "$rm_z" -eq 0 ]; then
    say "deskmapeof empty"
  elif [ "$(tail -c 1 -- "$rm_f" | wc -l)" -ge 1 ]; then
    say "deskmapeof lf"
  else
    say "deskmapeof nolf"
  fi
  printf 'deskmapbad %s\n' "$(($(tr -d '\n[:print:]' <"$rm_f" | wc -c) + 0))"
  tr -c '\n[:print:]' '?' <"$rm_f" | awk '
    NR > 2000 { print "badline deskmap -"; exit }
    /^#/ { print "deskmap " NR " #"; next }
    { print "deskmap " NR " " $0 }
  '
}

# rec_deskconf prints desk.conf as records: its size, how many of its bytes are
# neither printable ASCII nor a tab, a carriage return or a line feed, and its
# lines (a comment line as # alone, a blank line as nothing), keeping tabs and
# carriage returns, which the desk binary trims. A counted byte shows as ? in a
# line, so only the count tells it from a question mark.
rec_deskconf() {
  rc_f=$RT$L_DESK_CONF
  [ -f "$rc_f" ] && ! [ -L "$rc_f" ] || return 0
  if ! [ -r "$rc_f" ] || ! rc_z=$(stat -c %s -- "$rc_f" 2>/dev/null); then
    say "badline deskconf -"
    return 0
  fi
  printf 'deskconfsize %s\n' "$rc_z"
  printf 'deskconfbad %s\n' "$(($(tr -d '\n\t\r[:print:]' <"$rc_f" | wc -c) + 0))"
  tr -c '\n\t\r[:print:]' '?' <"$rc_f" | awk '
    NR > 4200 { print "badline deskconf -"; exit }
    { t = $0; gsub(/^[ \t\r]+|[ \t\r]+$/, "", t) }
    t == "" { print "deskconf " NR; next }
    substr(t, 1, 1) == "#" { print "deskconf " NR " #"; next }
    { print "deskconf " NR " " $0 }
  '
}

# rec_sockunit prints the [Socket] lines of the desk socket unit. It reads
# nothing, and prints no record, when the unit is a link or when /etc/systemd or
# /etc/systemd/system is a link: the check does not read a file as root through
# a link. Nor does it when one of the two folders or the unit is not root's or
# can be written by its group or by others: the file is then somebody else's to
# choose. The judge refuses such a unit by its stat records and does not judge
# its lines. Under --tree the files belong to the user of the test, so the owner
# is tested on a real host alone, the write bits in both.
rec_sockunit() {
  su_f=$RT/etc/systemd/system/ataniqd-desk.socket
  [ -f "$su_f" ] && ! [ -L "$su_f" ] || return 0
  ! [ -L "$RT/etc/systemd/system" ] && ! [ -L "$RT/etc/systemd" ] || return 0
  for su_p in "$RT/etc/systemd" "$RT/etc/systemd/system" "$su_f"; do
    su_s=$(stat -c '%u %a' -- "$su_p" 2>/dev/null) || return 0
    [ -n "$RT" ] || [ "${su_s%% *}" = 0 ] || return 0
    [ $((0${su_s#* } & 022)) -eq 0 ] || return 0
  done
  if ! [ -r "$su_f" ]; then
    say "badline sockunit -"
    return 0
  fi
  awk '
    {
      line = $0
      sub(/^[ \t]+/, "", line)
      sub(/[ \t]+$/, "", line)
      if (line == "" || line ~ /^[#;]/) next
      if (line ~ /^\[/) {
        if (line !~ /^\[[^]]*\]$/) { print "badline sockunit " NR; sec = "?"; next }
        gsub(/[ \t]/, "", line)
        sec = line
        next
      }
      if (sec != "[Socket]") next
      if (line ~ /\\$/ || line !~ /^[A-Za-z][A-Za-z0-9_-]*[ \t]*=/) { print "badline sockunit " NR; next }
      k = line; sub(/[ \t]*=.*/, "", k)
      v = line; sub(/^[^=]*=/, "", v); sub(/^[ \t]+/, "", v)
      gsub(/[^ -~]/, "?", v)
      print "sockunit " k " " (v == "" ? "-" : v)
    }
  ' "$su_f"
}

# rec_units prints the entries of the system unit search paths that make or
# change the desk socket unit: those named ataniqd-desk.socket,
# ataniqd-desk.socket.d or ataniqd-.socket.d (the drop-in folder of every socket
# unit whose name starts with ataniqd-), down to two levels (a folder of links to
# units, such as a wants folder, included); of the folder socket.d directly
# in a search path (the drop-in folder of every socket unit), each *.conf file or
# link, or socket.d itself when it is a link, which find does not follow; and
# each link directly in a search path whose name ends in .socket and whose
# target has ataniqd-desk.socket in it: that can be a second name (an alias) of
# the unit. The target is neither resolved nor opened, and the drop-in folders
# of the second name are not searched. A link of that kind lower down (in a
# wants folder) is no alias and gives no record. A socket.d that is a folder on
# another filesystem than its search path, which find does not go into, is a
# record of kind d. A search path that is itself a link is searched through it,
# as systemd does: that is what the /. after it is for, and no record holds it.
# Two search paths that are one folder (a link) are read once, under the first
# of them.
rec_units() {
  ru_seen=
  for ru_d in /etc/systemd/system /etc/systemd/system.control /etc/systemd/system.attached \
    /run/systemd/system.control /run/systemd/system.attached /run/systemd/system \
    /run/systemd/generator /run/systemd/generator.early /run/systemd/generator.late \
    /usr/local/lib/systemd/system /usr/lib/systemd/system /lib/systemd/system /run/systemd/transient; do
    [ -d "$RT$ru_d" ] || continue
    ru_id=$(stat -L -c '%d:%i' -- "$RT$ru_d" 2>/dev/null) || continue
    case " $ru_seen " in
      *" $ru_id "*) continue ;;
    esac
    ru_seen="$ru_seen $ru_id"
    tf_find "$ru_d/." 2 \( -name ataniqd-desk.socket -o -name ataniqd-desk.socket.d -o -name ataniqd-.socket.d \
      -o -name socket.d -type l -o -path '*/socket.d/*.conf' \( -type f -o -type l \) \
      -o -name '*.socket' -lname '*ataniqd-desk.socket*' \) | RU_D=$ru_d awk -F'\t' '
      /^badname / || /^badline / { sub(/\/\.$/, ""); print; next }
      # A socket.d that is not directly in the search path is no drop-in folder.
      $2 ~ /\/socket\.d$/ { next }
      $2 ~ /\.conf$/ && $2 !~ /^socket\.d\// { next }
      # A link to a unit below the search path (a wants folder) is no second name.
      $2 ~ /\// && $2 ~ /\.socket$/ && $2 !~ /(^|\/)ataniqd-desk\.socket$/ { next }
      {
        k = $1
        if (k != "d" && k != "f" && k != "l" && k != "s") k = "o"
        if (k == "l") print "unit l " ENVIRON["RU_D"] "/" $2 " -> " $3
        else print "unit " k " " ENVIRON["RU_D"] "/" $2
      }
    '
    # find does not go into a mount point, so a socket.d that is a folder on
    # another filesystem than its search path was not searched: it is a record.
    if [ -d "$RT$ru_d/socket.d" ] && ! [ -L "$RT$ru_d/socket.d" ]; then
      if ru_sd=$(folder_dev "$ru_d/socket.d"); then
        [ "$ru_sd" = "${ru_id%%:*}" ] || printf 'unit d %s/socket.d\n' "$ru_d"
      else
        printf 'badline find %s/socket.d\n' "$ru_d"
      fi
    fi
  done
}

# rec_sshdmatch prints, for each line of /etc/ssh/sshd_config and of its
# sshd_config.d/*.conf files whose first word is Match (in any case), the file,
# the line number and the line with its blanks folded.
rec_sshdmatch() {
  { say /etc/ssh/sshd_config; ent_names /etc/ssh/sshd_config.d | awk '/^badname / { print; next } /\.conf$/ { print "/etc/ssh/sshd_config.d/" $0 }'; } | while IFS= read -r rm_p; do
    case $rm_p in
      'badname '*)
        printf '%s\n' "$rm_p"
        continue
        ;;
    esac
    [ -f "$RT$rm_p" ] || continue
    if ! [ -r "$RT$rm_p" ]; then
      say "badline sshdconfig -"
      continue
    fi
    SM_P=$rm_p awk '
      tolower($1) == "match" {
        t = $0
        gsub(/[ \t]+/, " ", t)
        gsub(/[^ -~]/, "?", t)
        sub(/^ /, "", t)
        sub(/ $/, "", t)
        print "sshdmatch " ENVIRON["SM_P"] " " NR " " t
      }
    ' "$RT$rm_p"
  done
}

# sshd_effective ACCOUNT prints sshd's effective settings for the account, for
# one probe address (a documentation address; the desk's Match block names only
# the user). It is sshd's read-only test mode: it binds, starts and writes
# nothing. This is the only place that names sshd, and it is called only when
# SSHD_RUN is 1, which only --check sets.
sshd_effective() { /usr/sbin/sshd -T -C "user=$1,host=desk-check,addr=192.0.2.1" 2>/dev/null; }

# rec_sshd prints, for each desk account, the allow-listed keys of sshd's
# effective settings for it (under --check: from sshd; under --tree: from the
# saved output in sshd-effective/ACCOUNT of the tree), or "unavailable".
rec_sshd() {
  desk_accounts | while IFS=' ' read -r rs_k rs_a _; do
    [ "$rs_k" = ok ] || continue
    rs_o=
    if [ "$SSHD_RUN" = 1 ]; then
      rs_o=$(sshd_effective "$rs_a") || rs_o=
    elif [ -f "$RT/sshd-effective/$rs_a" ] && ! [ -L "$RT/sshd-effective/$rs_a" ] && [ -r "$RT/sshd-effective/$rs_a" ]; then
      rs_o=$(cat -- "$RT/sshd-effective/$rs_a") || rs_o=
    fi
    if [ -z "$rs_o" ]; then
      printf 'sshd %s unavailable\n' "$rs_a"
      continue
    fi
    printf '%s\n' "$rs_o" | RS_A=$rs_a awk '
      BEGIN { n = split(ENVIRON["SSHD_KEYS"], ks, " "); for (i = 1; i <= n; i++) keep[ks[i]] = 1 }
      {
        k = tolower($1)
        if (!(k in keep)) next
        v = $0
        sub(/^[ \t]*[^ \t]+[ \t]*/, "", v)
        gsub(/[ \t]+/, " ", v)
        sub(/ $/, "", v)
        gsub(/[^ -~]/, "?", v)
        gsub(/@/, "+", v)
        print "sshd " ENVIRON["RS_A"] " " k " " (v == "" ? "-" : v)
      }
    '
  done
}

# rec_keys prints, for each non-blank, non-comment line of each desk account's
# key file, the line number, the options field as written (a blank inside a
# quoted value as ?), the key type and the SHA-256 of the key's base64 text;
# never the key and never its comment. A line it cannot split is keybad.
rec_keys() {
  desk_accounts | while IFS=' ' read -r rk_k rk_a _; do
    [ "$rk_k" = ok ] || continue
    rk_f=$RT/etc/ssh/authorized_keys/$rk_a
    [ -f "$rk_f" ] || continue
    ! [ -L "$rk_f" ] || continue
    if ! [ -r "$rk_f" ]; then
      say "badline keyfile -"
      continue
    fi
    awk '
      { line = $0; sub(/^[ \t]+/, "", line) }
      line == "" || substr(line, 1, 1) == "#" { next }
      {
        n = length(line)
        j = 1
        while (j <= n && substr(line, j, 1) !~ /[ \t]/) j++
        opts = ""
        if (substr(line, 1, j - 1) ~ /^(ssh-|ecdsa-|sk-)[A-Za-z0-9@.-]*$/) rest = substr(line, 1)
        else {
          q = 0
          j = 1
          while (j <= n) {
            c = substr(line, j, 1)
            if (c == "\\" && q) { j += 2; continue }
            if (c == "\"") q = !q
            else if (!q && (c == " " || c == "\t")) break
            j++
          }
          if (q) { print "bad\t" NR "\t-\t-"; next }
          opts = substr(line, 1, j - 1)
          rest = substr(line, j)
        }
        sub(/^[ \t]+/, "", rest)
        m = split(rest, w, /[ \t]+/)
        if (m < 2 || w[1] !~ /^[a-z0-9@.-]+$/ || w[2] !~ /^[A-Za-z0-9+\/=]+$/) { print "bad\t" NR "\t-\t-"; next }
        gsub(/[ \t]/, "?", opts)
        gsub(/[^!-~]/, "?", opts)
        gsub(/@/, "+", opts)
        gsub(/@/, "+", w[1])
        print NR "\t" (opts == "" ? "-" : opts) "\t" w[1] "\t" w[2]
      }
    ' "$rk_f" | while IFS=$(printf '\t') read -r rk_n rk_o rk_t rk_b; do
      if [ "$rk_n" = bad ]; then
        printf 'keybad %s %s\n' "$rk_a" "$rk_o"
        continue
      fi
      rk_s=$(printf '%s' "$rk_b" | sha256sum)
      printf 'keyline %s %s %s %s %s\n' "$rk_a" "$rk_n" "$rk_o" "$rk_t" "${rk_s%% *}"
    done
  done
}

# ordered_dropins DIR... prints the *.conf files of the folders (below RT) in
# the order a tool that reads drop-ins applies them: by file name across all the
# folders, a name in an earlier folder hiding the same name in a later one (and
# a name that cannot be listed as badname).
ordered_dropins() {
  od_i=0
  for od_d in "$@"; do
    od_i=$((od_i + 1))
    ent_names "$od_d" | OD_I=$od_i OD_D=$od_d awk '
      /^badname / { print "B\t" $0; next }
      /\.conf$/ { print $0 "\t" ENVIRON["OD_I"] "\t" ENVIRON["OD_D"] "/" $0 }
    '
  done | sort -t "$(printf '\t')" -k1,1 -k2,2n | awk -F'\t' '/^B\t/ { print $2; next } !seen[$1]++ { print $3 }'
}

# keep_names prints the names of the desk and service accounts, one a line.
keep_names() {
  desk_accounts | while IFS=' ' read -r kn_k kn_a _; do
    [ "$kn_k" != ok ] || printf '%s\n' "$kn_a"
  done
  [ -r "$RT/etc/passwd" ] || return 0
  awk -F: '
    NF == 7 && ($1 == ENVIRON["L_DAEMON"] || $1 == ENVIRON["L_HOME"] || $1 ~ ("^" ENVIRON["L_HOLDER_PREFIX"] "[0-9][0-9]$") || $1 ~ ("^" ENVIRON["L_WORKLOAD_PREFIX"] "[0-9][0-9]$")) && $1 ~ /^[!-~]+$/ { print $1 }
  ' "$RT/etc/passwd"
}

# rec_logind prints, in the order systemd applies them, the assignments of
# KillUserProcesses, KillOnlyUsers, KillExcludeUsers and RemoveIPC in the
# [Login] section of the main file and of the drop-ins of logind.conf.d (the
# folders of /etc/systemd, /run/systemd, /usr/local/lib/systemd and
# /usr/lib/systemd). The main file is the first logind.conf of those four
# places, and the others are not read: an entry of any type counts, so an empty
# file or a link to the null device hides them. A user name in a list that is
# not a desk or service account is printed as -, an empty list as (empty).
rec_logind() {
  rl_keep=$(keep_names)
  {
    for rl_d in /etc/systemd /run/systemd /usr/local/lib/systemd /usr/lib/systemd; do
      if [ -e "$RT$rl_d/logind.conf" ] || [ -L "$RT$rl_d/logind.conf" ]; then
        printf '%s\n' "$rl_d/logind.conf"
        break
      fi
    done
    ordered_dropins /etc/systemd/logind.conf.d /run/systemd/logind.conf.d /usr/local/lib/systemd/logind.conf.d /usr/lib/systemd/logind.conf.d
  } | while IFS= read -r rl_p; do
    case $rl_p in
      'badname '*)
        printf '%s\n' "$rl_p"
        continue
        ;;
    esac
    [ -f "$RT$rl_p" ] || continue
    if ! [ -r "$RT$rl_p" ]; then
      say "badline logind -"
      continue
    fi
    KEEP=$rl_keep P=$rl_p awk '
      BEGIN { n = split(ENVIRON["KEEP"], kk, "\n"); for (i = 1; i <= n; i++) if (kk[i] != "") keep[kk[i]] = 1 }
      { t = $0; sub(/^[ \t]+/, "", t); sub(/[ \t\r]+$/, "", t) }
      t == "" || substr(t, 1, 1) == "#" || substr(t, 1, 1) == ";" { next }
      substr(t, 1, 1) == "[" { sec = t; next }
      sec != "[Login]" { next }
      {
        p = index(t, "=")
        if (p == 0) next
        k = substr(t, 1, p - 1)
        v = substr(t, p + 1)
        sub(/[ \t]+$/, "", k)
        sub(/^[ \t]+/, "", v)
        if (k != "KillUserProcesses" && k != "KillOnlyUsers" && k != "KillExcludeUsers" && k != "RemoveIPC") next
        if (substr(v, length(v), 1) == "\\") { print "badline logind " NR; next }
        gsub(/[^ -~]/, "?", v)
        if (k == "KillOnlyUsers" || k == "KillExcludeUsers") {
          n = split(v, w, /[ \t]+/)
          o = ""
          for (i = 1; i <= n; i++) if (w[i] != "") o = o (o == "" ? "" : " ") ((w[i] in keep) ? w[i] : "-")
          v = (o == "" ? "(empty)" : o)
        } else {
          gsub(/[ \t]+/, " ", v)
          if (v == "") v = "-"
        }
        print "logind @ " ENVIRON["P"] " " k " " v
      }
    ' "$RT$rl_p"
  done | awk '$1 == "logind" && $2 == "@" { $2 = ++n } { print }'
}

# rec_linger prints each desk account that has a file in the lingering folder.
rec_linger() {
  desk_accounts | while IFS=' ' read -r rg_k rg_a _; do
    [ "$rg_k" = ok ] || continue
    if [ -e "$RT/var/lib/systemd/linger/$rg_a" ] || [ -L "$RT/var/lib/systemd/linger/$rg_a" ]; then
      printf 'linger %s\n' "$rg_a"
    fi
  done
}

# rec_cron prints, for each desk account, whether it is a whole line of
# /etc/cron.deny, /etc/cron.allow, /etc/at.deny and /etc/at.allow (and for an
# allow file, whether there is none), and no other name of those files.
rec_cron() {
  desk_accounts | while IFS=' ' read -r rn_k rn_a _; do
    [ "$rn_k" = ok ] || continue
    for rn_w in crondeny:/etc/cron.deny cronallow:/etc/cron.allow atdeny:/etc/at.deny atallow:/etc/at.allow; do
      rn_f=$RT${rn_w#*:}
      if [ -e "$rn_f" ] || [ -L "$rn_f" ]; then
        if [ -f "$rn_f" ] && [ -r "$rn_f" ]; then
          RN_A=$rn_a RN_W=${rn_w%%:*} awk '
            { t = $0; gsub(/^[ \t\r]+|[ \t\r]+$/, "", t); if (t == ENVIRON["RN_A"]) f = 1 }
            END { print ENVIRON["RN_W"] " " ENVIRON["RN_A"] " " (f ? "yes" : "no") }
          ' "$rn_f"
        else
          printf '%s %s unreadable\n' "${rn_w%%:*}" "$rn_a"
        fi
      else
        case ${rn_w%%:*} in
          *allow) printf '%s %s nofile\n' "${rn_w%%:*}" "$rn_a" ;;
          *) printf '%s %s no\n' "${rn_w%%:*}" "$rn_a" ;;
        esac
      fi
    done
  done
}

# rec_yama prints the Yama ptrace scope, or missing.
rec_yama() {
  ry_f=$RT/proc/sys/kernel/yama/ptrace_scope
  if [ -r "$ry_f" ] && ry_v=$(cat -- "$ry_f" 2>/dev/null); then
    case $ry_v in
      '' | *[!0-9]*)
        ry_v=$(shown "$ry_v")
        [ -n "$ry_v" ] || ry_v='?'
        ;;
    esac
    printf 'yama %s\n' "$ry_v"
  else
    say "yama missing"
  fi
}

# rec_sysctl prints, in the order the settings are applied, each assignment of
# kernel.yama.ptrace_scope in the sysctl.d folders (by file name across them,
# an earlier folder hiding a file of the same name in a later one) and then in
# /etc/sysctl.conf.
rec_sysctl() {
  {
    ordered_dropins /etc/sysctl.d /run/sysctl.d /usr/local/lib/sysctl.d /usr/lib/sysctl.d
    say /etc/sysctl.conf
  } | while IFS= read -r rc_p; do
    case $rc_p in
      'badname '*)
        printf '%s\n' "$rc_p"
        continue
        ;;
    esac
    [ -f "$RT$rc_p" ] || continue
    if ! [ -r "$RT$rc_p" ]; then
      say "badline sysctl -"
      continue
    fi
    P=$rc_p awk '
      { t = $0; sub(/^[ \t]+/, "", t); sub(/[ \t\r]+$/, "", t) }
      t == "" || substr(t, 1, 1) == "#" || substr(t, 1, 1) == ";" { next }
      {
        p = index(t, "=")
        if (p == 0) next
        k = substr(t, 1, p - 1)
        v = substr(t, p + 1)
        sub(/[ \t]+$/, "", k)
        sub(/^-/, "", k)
        gsub(/\//, ".", k)
        sub(/^[ \t]+/, "", v)
        if (k != "kernel.yama.ptrace_scope") next
        gsub(/[^!-~]/, "?", v)
        print "sysctl @ " ENVIRON["P"] " " (v == "" ? "-" : v)
      }
    ' "$RT$rc_p"
  done | awk '$1 == "sysctl" && $2 == "@" { $2 = ++n } { print }'
}

# host_list prints the listing of the host below RT. A collector that fails
# says so in the listing, so that the check stops instead of judging less.
host_list() {
  for hl_f in rec_instance rec_passwd rec_deskhome rec_pwclass rec_group rec_stat rec_deskmap rec_deskconf rec_sockunit rec_units rec_sshdmatch rec_sshd rec_keys rec_logind rec_linger rec_cron rec_yama rec_sysctl; do
    "$hl_f" || printf 'badline %s -\n' "${hl_f#rec_}"
  done
}

# --- the judges -----------------------------------------------
#
# Each judge reads a listing and prints lines that start with finding: KIND:,
# stop: KIND:, note: or check:, then a record "#kind KIND" for each kind and
# "#tally FINDINGS STOPS". AWK_LIB is the start of every judge's program: the
# printing functions, the constants (from the names block) and the records of
# the accounts and groups.
AWK_LIB='
function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
function finding(kind, msg) { print "finding: " kind ": " clean(msg); nfind++; kinds[kind] = 1 }
function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
function note(msg) { print "note: " clean(msg) }
function section(msg) { sec_n = nfind + nstop; sec_msg = msg }
function endsection() { if (nfind + nstop == sec_n) print "check: " sec_msg }
function finish(   k) { print "#meta"; for (k in kinds) print "#kind " k; print "#tally " nfind + 0 " " nstop + 0 }
function isnum(s) { return s ~ /^[0-9]+$/ }
function hexn(s, n) { return length(s) == n && s ~ /^[0-9a-f]+$/ }
function acclass(n) {
  if (n == HOMEU) return "home"
  if (n == DAEMON) return "daemon"
  if (n ~ ("^" HPFX "[0-9][0-9]$")) return "holder"
  if (n ~ ("^" WPFX "[0-9][0-9]$")) return "workload"
  if (index(n, DPFX) == 1 && length(n) > length(DPFX)) return "desk"
  return ""
}
function service(c) { return c == "home" || c == "daemon" || c == "holder" || c == "workload" }
function gclass(g) {
  if (g == LAUNCHG) return "launch"
  if (g == HOMEGATEG) return "homegate"
  if (g == DESKG) return "desk"
  if (g == "wheel" || g == "sudo" || g == "admin") return "sudo"
  if (service(acclass(g))) return "service"
  return ""
}
# members G fills MM[1..NM] with the members of group G: its member list, then
# every account whose primary group number is the group number.
function members(g,   n, i, a, p, ms) {
  NM = 0
  split("", MM)
  n = split(gmem[g], a, ",")
  for (i = 1; i <= n; i++) if (a[i] != "" && !(a[i] in ms)) { ms[a[i]] = 1; MM[++NM] = a[i] }
  for (i = 1; i <= npw; i++) { p = pname[i]; if (pgid[p] == ggid[g] && !(p in ms)) { ms[p] = 1; MM[++NM] = p } }
}
function ismember(g, m,   i) {
  if (!(g in ggid)) return 0
  members(g)
  for (i = 1; i <= NM; i++) if (MM[i] == m) return 1
  return 0
}
function pad(m) { while (length(m) < 4) m = "0" m; return m }
function dig(m, i) { return substr(pad(m), i, 1) + 0 }
function wbit(d) { return d == 2 || d == 3 || d == 6 || d == 7 }
function rbit(d) { return d == 4 || d == 5 || d == 6 || d == 7 }
function gw(m) { return wbit(dig(m, 3)) }
function ow(m) { return wbit(dig(m, 4)) }
function orr(m) { return rbit(dig(m, 4)) }
function special(m) { return dig(m, 1) != 0 }
function here(p) { return (p in sk) && sk[p] != "missing" && sk[p] != "unreadable" }
function gone(p) { return (p in sk) && sk[p] == "missing" }
# unlisted P: the listing has no stat record of P at all (an unreadable one is a stop of its own).
function unlisted(p) { return !(p in sk) }
function kindname(k) { return k == "d" ? "a folder" : k == "f" ? "a regular file" : k == "l" ? "a link" : k == "s" ? "a socket" : "another kind of file" }
function who(g) { return ((g + 0) in gnm) ? gnm[g + 0] " (" g ")" : "gid " g }
function gidname(n) { return (n in ggid) ? ggid[n] : "" }
# chk Q: "" when Q is a root-owned folder that group and others cannot write,
# else the reason.
function chk(q) {
  if (!here(q)) return q " is not in the listing"
  if (sk[q] != "d") return q " is " kindname(sk[q]) ", not a folder"
  if (su[q] != 0) return q " is owned by uid " su[q] ", not by root"
  if (gw(sm[q]) || ow(sm[q])) return q " is writable by its group or by others (mode " sm[q] ")"
  return ""
}
# upper P: "" when every folder above P is such a folder, else the reason.
function upper(p,   a, n, i, acc, r) {
  n = split(p, a, "/")
  r = chk("/")
  if (r != "") return r
  acc = ""
  for (i = 2; i < n; i++) { acc = acc "/" a[i]; r = chk(acc); if (r != "") return r }
  return ""
}
# exact P KIND UID GID MODE: "" when P is that kind with that owner, group and
# mode (a UID or GID of "" is not checked), else the reason.
function exact(p, kd, u, g, m,   r) {
  if (sk[p] != kd) return "is " kindname(sk[p]) ", not " kindname(kd)
  r = ""
  if (u != "" && su[p] != u) r = r "owner uid " su[p] ", not " u "; "
  if (g != "" && sg[p] != g) r = r "group " who(sg[p]) ", not " who(g) "; "
  if (pad(sm[p]) != pad(m)) r = r "mode " sm[p] ", not " m "; "
  if (r == "") return ""
  sub(/; $/, "", r)
  return "has " r
}
function canon(s) { return s ~ /^[1-9][0-9]*$/ && length(s) <= 10 && s + 0 <= 4294967294 }
function acctname(s) { return length(s) >= 1 && length(s) <= 32 && s ~ /^[a-z_][a-z0-9_-]*$/ }
function deskname(s) { return length(s) >= 1 && length(s) <= 32 && s ~ /^[a-z0-9-]+$/ && substr(s, 1, 1) != "-" && substr(s, length(s), 1) != "-" }
# mapparse fills maperr (the first reason the desk map breaks the grammar of the
# daemon, or ""), the entries ment_uid, ment_acct, ment_name (those lines that
# are whole entries) and mapnamed (every name a line puts second).
function mapparse(   i, t, f, nf, line) {
  maperr = ""
  nent = 0
  if (!havemap) return
  if (mapsize > 16384) maperr = "the file is over 16384 bytes"
  else if (mapbad > 0) maperr = "the file holds a byte that is not printable ASCII or LF"
  else if (mapsize > 0 && mapeof != "lf") maperr = "the last line does not end in LF"
  for (i = 1; i <= maxline; i++) {
    t = mtext[i]
    if (t == "" || substr(t, 1, 1) == "#") continue
    nf = split(t, f, / /)
    if (nf >= 2) mapnamed[f[2]] = 1
    line = "line " i ": "
    if (nf != 4) { if (maperr == "") maperr = line "an entry has exactly four fields separated by single spaces"; continue }
    if (!canon(f[1])) { if (maperr == "") maperr = line "the user ID is not a canonical decimal from 1 to 4294967294"; continue }
    if (!acctname(f[2])) { if (maperr == "") maperr = line "the account is not 1 to 32 bytes of a Unix account name"; continue }
    if (substr(f[3], 1, 5) != "desk:" || !deskname(substr(f[3], 6))) { if (maperr == "") maperr = line "the principal is not desk: and 1 to 32 lower-case letters, digits and inner dashes"; continue }
    if (f[4] != "owner") { if (maperr == "") maperr = line "the role is not owner"; continue }
    if (nent >= 64) { if (maperr == "") maperr = line "more than 64 entries"; continue }
    if ((f[1] + 0) in useen) { if (maperr == "") maperr = line "the user ID repeats"; continue }
    if (f[2] in aseen) { if (maperr == "") maperr = line "the account repeats"; continue }
    if (f[3] in nseen) { if (maperr == "") maperr = line "the desk name repeats"; continue }
    useen[f[1] + 0] = 1; aseen[f[2]] = 1; nseen[f[3]] = 1
    nent++
    ment_uid[nent] = f[1] + 0; ment_acct[nent] = f[2]; ment_name[nent] = substr(f[3], 6); ment_line[nent] = i
  }
  if (nent == 0 && maperr == "") maperr = "the desk map has no entry"
}
# confparse fills conferr (the first reason desk.conf breaks the grammar of the
# desk binary, or holds a byte the listing cannot show, or ""), confsock and
# confuid. The desk refuses a NUL in a path and accepts any other such byte
# there. It accepts each of them in a comment, and trims those that it takes
# for a blank (a form feed, a vertical tab, some blanks that are not ASCII) at
# the ends of a line, a key and a value. The check refuses all of them
# everywhere. The optional recordings and playback lines are
# judged by the rule of the desk binary. The value of recordings is not kept, only the mark
# confdevrec: it is the dev launch recordings folder, or lies below it.
function confparse(   i, t, p, k, v, n, e, j, z, haverec, haveplay) {
  conferr = ""
  confsock = ""
  confuid = ""
  confdevrec = 0
  if (!haveconf) return
  if (confsize > 4096) { conferr = "the file is over 4096 bytes"; return }
  if (confbad > 0) { conferr = "the file holds a byte that is not printable ASCII, a tab, a carriage return or a line feed"; return }
  for (i = 1; i <= confmax; i++) {
    t = ctext[i]
    gsub(/^[ \t\r]+|[ \t\r]+$/, "", t)
    if (t == "" || substr(t, 1, 1) == "#") continue
    p = index(t, "=")
    if (p == 0) { conferr = "line " i " is not key=value"; return }
    k = substr(t, 1, p - 1); v = substr(t, p + 1)
    gsub(/^[ \t\r]+|[ \t\r]+$/, "", k); gsub(/^[ \t\r]+|[ \t\r]+$/, "", v)
    if (k == "socket") {
      if (havesock) { conferr = "socket is given twice"; return }
      n = split(v, e, "/")
      if (length(v) == 0 || length(v) > 107 || substr(v, 1, 1) != "/") { conferr = "socket is not a usable absolute path"; return }
      for (j = 2; j <= n; j++) if (e[j] == "" || e[j] == "." || e[j] == "..") { conferr = "socket is not a clean path"; return }
      havesock = 1; confsock = v
    } else if (k == "uid") {
      if (haveuid) { conferr = "uid is given twice"; return }
      z = v; sub(/^0+/, "", z)
      if (v !~ /^[0-9]+$/ || z == "" || length(z) > 10 || z + 0 > 4294967295) { conferr = "uid is not a positive number that fits 32 bits"; return }
      haveuid = 1; confuid = z + 0
    } else if (k == "recordings") {
      if (haverec) { conferr = "recordings is given twice"; return }
      n = split(v, e, "/")
      if (length(v) < 2 || substr(v, 1, 1) != "/") { conferr = "recordings is not a clean absolute path"; return }
      for (j = 2; j <= n; j++) if (e[j] == "" || e[j] == "." || e[j] == "..") { conferr = "recordings is not a clean absolute path"; return }
      haverec = 1; confdevrec = v == DEVREC || index(v, DEVREC "/") == 1
    } else if (k == "playback") {
      if (haveplay) { conferr = "playback is given twice"; return }
      if (v != "on") { conferr = "playback has a value that is not allowed"; return }
      haveplay = 1
    } else { conferr = "unknown key " k; return }
  }
  if (!havesock || !haveuid) conferr = "socket and uid are both required"
  else if (haveplay && !haverec) conferr = "playback is given without recordings"
}
# build is the first thing every judge does at the end of its input: it parses
# the map and desk.conf and finds the desk accounts (those that start with the
# desk prefix, or that a line of the map names) and the map lines that carry the
# user number of a service account.
function build(   i, j, o, n) {
  mapparse()
  confparse()
  nd = 0
  for (i = 1; i <= npw; i++) {
    n = pname[i]
    if (acclass(n) == "desk" || (n in mapnamed)) dk[++nd] = n
  }
  for (i = 1; i <= nent; i++)
    for (j = 1; j <= npw; j++) {
      o = pname[j]
      if (service(acclass(o)) && puid[o] == ment_uid[i]) { mapsvc[i] = o; break }
    }
}
BEGIN {
  LIBD = ENVIRON["L_LIB"]; DESKBIN = ENVIRON["L_LIB"] "/" ENVIRON["L_DESK_EXE"]
  DAEMON = ENVIRON["L_DAEMON"]; DAEMONUNIT = ENVIRON["L_DAEMON_UNIT"]; HOMEU = ENVIRON["L_HOME"]; HPFX = ENVIRON["L_HOLDER_PREFIX"]; WPFX = ENVIRON["L_WORKLOAD_PREFIX"]
  OWNER = ENVIRON["L_DESK_OWNER"]; DESKG = ENVIRON["L_DESK_GROUP"]; HOMEGATEG = ENVIRON["L_HOMEGATE_GROUP"]; LAUNCHG = ENVIRON["L_LAUNCH_GROUP"]
  DPFX = ENVIRON["L_DESK_PREFIX"]; INSTRUN = ENVIRON["L_INSTANCE_RUN"]; DESKS = ENVIRON["L_DESKS"]; DESKCONF = ENVIRON["L_DESK_CONF"]
  DESKSTATE = ENVIRON["L_DESK_STATE"]; DEVRUN = ENVIRON["L_DEV_RUN_PREFIX"]; DEVREC = ENVIRON["L_DEV_RECORDINGS"]
  SOCKUNIT = "/etc/systemd/system/ataniqd-desk.socket"
}
/^[ \t]*$/ || /^#/ { next }
$1 == "instance" { inst = $2 }
$1 == "passwd" { split($2, f, ":"); npw++; pname[npw] = f[1]; puid[f[1]] = f[2] + 0; pgid[f[1]] = f[3] + 0; pshell[f[1]] = f[4] }
$1 == "deskhome" { dhome[$2] = $3 }
$1 == "pwclass" { pwc[$2] = $3 }
$1 == "sshd" { if ($3 == "unavailable") sshdun[$2] = 1; else { v = $0; sub(/^sshd [^ ]+ [^ ]+ ?/, "", v); sn[$2, $3]++; sv[$2, $3, sn[$2, $3]] = v; if ($3 == "usepam") usepam[$2] = v } }
$1 == "sshdmatch" { t = $0; sub(/^sshdmatch [^ ]+ [0-9]+ ?/, "", t); matches[t] = 1 }
$1 == "keyline" { nk++; kacct[nk] = $2; kline[nk] = $3; kopts[nk] = $4; ktype[nk] = $5; ksha[nk] = $6 }
$1 == "group" { split($2, f, ":"); ngr++; gname[ngr] = f[1]; ggid[f[1]] = f[2] + 0; gmem[f[1]] = f[3]; if (!((f[2] + 0) in gnm)) gnm[f[2] + 0] = f[1] }
$1 == "stat" { sk[$6] = $2; if ($2 != "missing" && $2 != "unreadable") { su[$6] = $3 + 0; sg[$6] = $4 + 0; sm[$6] = $5 }; if (NF == 8) starget[$6] = $8 }
$1 == "homemount" { nhm++; hmount[nhm] = $2 }
$1 == "deskmap" { t = $0; sub(/^deskmap [0-9]+ ?/, "", t); mtext[$2 + 0] = t; if ($2 + 0 > maxline) maxline = $2 + 0 }
$1 == "deskmapsize" { mapsize = $2 + 0; havemap = 1 }
$1 == "deskmapeof" { mapeof = $2 }
$1 == "deskmapbad" { mapbad = $2 + 0 }
$1 == "deskconf" { t = $0; sub(/^deskconf [0-9]+ ?/, "", t); ctext[$2 + 0] = t; if ($2 + 0 > confmax) confmax = $2 + 0 }
$1 == "deskconfsize" { confsize = $2 + 0; haveconf = 1 }
$1 == "deskconfbad" { confbad = $2 + 0 }
$1 == "sockunit" { v = $0; sub(/^sockunit [^ ]+ /, "", v); nkv[$2]++; kv[$2, nkv[$2]] = v }
$1 == "unit" { nu++; ukind[nu] = $2; upath[nu] = $3; utarget[nu] = ""; if ($2 == "l") { t = $0; sub(/^unit l [^ ]+ -> /, "", t); utarget[nu] = t } }
'

# judge_syntax LISTING: every line is a record of a shape this check knows, no
# account or group name is twice, and the listing has one instance record.
judge_syntax() {
  printf '%s\n' "$1" | awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function isnum(s) { return s ~ /^[0-9]+$/ }
    function hexn(s, n) { return length(s) == n && s ~ /^[0-9a-f]+$/ }
    BEGIN {
      n = split(ENVIRON["SSHD_KEYS"], ks, " ")
      for (i = 1; i <= n; i++) sshdkey[ks[i]] = 1
    }
    /^[ \t]*$/ || /^# / || /^#$/ { next }
    {
      lines++
      w = $1
      ok = 0
      if (w == "instance") { ok = NF == 2 && $2 ~ /^[!-~]+$/; ninst++ }
      else if (w == "passwd") {
        ok = NF == 2 && split($2, f, ":") == 4 && f[1] != "" && isnum(f[2]) && isnum(f[3])
        if (ok && (f[1] in seenp)) stop("UnparsedLine", f[1] " is twice in /etc/passwd")
        if (ok) seenp[f[1]] = 1
      }
      else if (w == "deskhome") ok = NF == 3 && $3 ~ /^\// && $3 !~ /[@+]/
      else if (w == "pwclass") ok = NF == 3 && $3 ~ /^(star|bang|empty|hash|missing|unreadable)$/
      else if (w == "group") {
        ok = NF == 2 && split($2, f, ":") == 3 && f[1] != "" && isnum(f[2])
        if (ok && (f[1] in seeng)) stop("UnparsedLine", f[1] " is twice in /etc/group")
        if (ok) seeng[f[1]] = 1
      }
      else if (w == "stat") {
        if ($2 ~ /^(d|f|l|s|o)$/) ok = (NF == 6 || ($2 == "l" && NF == 8 && $7 == "->")) && isnum($3) && isnum($4) && $5 ~ /^[0-7]+$/ && length($5) <= 4 && $6 ~ /^\//
        else if ($2 == "missing" || $2 == "unreadable") ok = NF == 6 && $3 == "-" && $4 == "-" && $5 == "-" && $6 ~ /^\//
      }
      else if (w == "homemount") ok = NF == 2 && $2 ~ /^\//
      else if (w == "deskmap" || w == "deskconf") ok = NF >= 2 && isnum($2)
      else if (w == "deskmapsize" || w == "deskmapbad" || w == "deskconfsize" || w == "deskconfbad") ok = NF == 2 && isnum($2)
      else if (w == "deskmapeof") ok = NF == 2 && $2 ~ /^(lf|nolf|empty)$/
      else if (w == "sockunit") ok = NF >= 3
      else if (w == "unit") {
        if ($2 == "l") ok = NF >= 5 && $4 == "->" && $3 ~ /^\//
        else ok = NF == 3 && $2 ~ /^(d|f|s|o)$/ && $3 ~ /^\//
      }
      else if (w == "logind") ok = NF >= 5 && isnum($2) && $3 ~ /^\// && ($4 == "KillUserProcesses" || $4 == "KillOnlyUsers" || $4 == "KillExcludeUsers" || $4 == "RemoveIPC")
      else if (w == "linger") ok = NF == 2
      else if (w == "crondeny" || w == "atdeny") ok = NF == 3 && $3 ~ /^(yes|no|unreadable)$/
      else if (w == "cronallow" || w == "atallow") ok = NF == 3 && $3 ~ /^(yes|no|nofile|unreadable)$/
      else if (w == "yama") { ok = NF == 2 && ($2 == "missing" || isnum($2)); nyama++ }
      else if (w == "sysctl") ok = NF >= 4 && isnum($2) && $3 ~ /^\//
      else if (w == "sshdmatch") ok = NF >= 4 && $2 ~ /^\// && isnum($3)
      else if (w == "keyline") ok = NF == 6 && isnum($3) && hexn($6, 64)
      else if (w == "keybad") ok = NF == 3 && isnum($3)
      else if (w == "sshd") ok = ($3 == "unavailable" && NF == 3) || (NF >= 4 && ($3 in sshdkey))
      else if (w == "badname") ok = NF >= 2
      else if (w == "badline") ok = NF == 3
      if (!ok) stop("UnparsedLine", "a listing line this check cannot read: " $0)
    }
    END {
      if (ninst != 1) stop("UnparsedLine", "the listing has " ninst + 0 " instance records, not one")
      if (nyama != 1) stop("UnparsedLine", "the listing has " nyama + 0 " yama records, not one")
      if (!nstop) print "check: " lines " records, every one of a shape this check knows"
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally 0 " nstop + 0
    }
  '
}

# judge_unseen LISTING: what the check could not read, list or parse, and the
# instance it could not name.
judge_unseen() {
  printf '%s\n' "$1" | awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function hexn(s, n) { return length(s) == n && s ~ /^[0-9a-f]+$/ }
    $1 == "instance" { if (!hexn($2, 16)) stop("InstanceUnknown", "the instance is " $2 ", not one instance file named by 16 hex digits: the desk socket path cannot be named") }
    $1 == "badline" && $2 == "find" { stop("UnparsedLine", "the check could not list " $3) }
    $1 == "badline" && $2 != "find" { stop("UnparsedLine", "the check could not read or parse " $2 ($3 == "-" ? "" : " (line " $3 ")")) }
    $1 == "stat" && $2 == "unreadable" { stop("UnreadableInput", "the check could not read " $6) }
    $1 == "badname" { p = $0; sub(/^badname /, "", p); stop("UnparsedLine", "an entry whose name cannot be listed safely: " p) }
    ($1 == "crondeny" || $1 == "cronallow" || $1 == "atdeny" || $1 == "atallow") && $3 == "unreadable" { stop("UnreadableInput", "the check could not read the cron or at file that " $1 " says: " $2) }
    $1 == "keybad" { stop("UnparsedLine", "line " $3 " of the key file of " $2 " could not be split into options, a key type and a key") }
    $1 == "sshd" && $3 == "unavailable" { stop("SshdUnavailable", "sshd gave no effective settings for " $2 ": nothing of its settings can be judged") }
    $1 == "pwclass" && $3 == "unreadable" { stop("UnreadableInput", "the check could not read the password class of " $2) }
    END {
      if (!nstop) print "check: every path and file this check needs could be read and listed, and the instance is named"
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally 0 " nstop + 0
    }
  '
}

# judge_account LISTING: the desk accounts and their groups (N4 section 5.1,
# N2 section 4.1).
judge_account() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    END {
      build()
      section("the desk owner account exists")
      if (!(OWNER in puid)) finding("DeskOwnerMissing", "the account " OWNER " does not exist")
      endsection()
      section("each desk account: shell " DESKBIN ", no password, a user number of its own, its own group, the desk group and no other")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        uid = puid[a]
        if (pshell[a] != DESKBIN) finding("DeskShellIsAShell", a " has the login shell " (pshell[a] == "" ? "(none set)" : pshell[a]) ", not " DESKBIN)
        pc = (a in pwc) ? pwc[a] : "missing"
        if (pc == "bang" && usepam[a] != "yes") finding("LockedWithoutPam", a " has a locked password (!) and its effective usepam is " (usepam[a] == "" ? "unknown" : usepam[a]) ", not yes")
        else if (pc == "empty" || pc == "hash" || pc == "missing") finding("DeskAccountHasPassword", a " has a password field of class " pc ", not * or !")
        bad = 0
        for (j = 1; j <= npw; j++) {
          o = pname[j]
          if (o == a || puid[o] != uid) continue
          if (service(acclass(o))) { finding("DeskUIDIsServiceUID", a " has user number " uid ", which the service account " o " has"); bad = 1 }
        }
        if (uid == 0) { finding("DeskUIDIsServiceUID", a " has user number 0, which is root\047s"); bad = 1 }
        if (!bad) for (j = 1; j <= npw; j++) {
          o = pname[j]
          if (o != a && puid[o] == uid) finding("SharedAccount", a " has user number " uid ", which " o " has too")
        }
        if (a in ggid) {
          members(a)
          for (j = 1; j <= NM; j++) if (MM[j] != a) finding("SharedAccount", MM[j] " is in the group " a ", which belongs to the desk account of that name")
        }
        if (!((a in ggid) && ggid[a] == pgid[a])) finding("DeskPrimaryGroup", a "\047s primary group number " pgid[a] " is not the number of its own group " a)
        if (!(DESKG in ggid)) finding("DeskNotInDeskGroup", "the group " DESKG " does not exist")
        else if (!ismember(DESKG, a)) finding("DeskNotInDeskGroup", a " is not in the group " DESKG)
        for (g = 1; g <= ngr; g++) {
          gn = gname[g]
          if (gn == a || gn == DESKG || !ismember(gn, a)) continue
          gc = gclass(gn)
          if (gc == "launch") finding("DeskInLaunchGroup", a " is in the group " gn)
          else if (gc == "homegate") finding("DeskInHomegateGroup", a " is in the group " gn)
          else if (gc == "service") finding("DeskInServiceGroup", a " is in the group " gn ", which belongs to a service account")
          else if (gc == "sudo") finding("DeskInSudoGroup", a " is in the group " gn)
          else finding("DeskInOtherGroup", a " is in the group " gn ", which is not its own or " DESKG)
        }
      }
      endsection()
      section("no line of the desk map has the user number of a service account")
      for (i = 1; i <= nent; i++) if (i in mapsvc) finding("DeskUIDIsServiceUID", "line " ment_line[i] " of the desk map has user number " ment_uid[i] ", which the service account " mapsvc[i] " has")
      endsection()
      finish()
    }
  '
}

# judge_files LISTING: the files, folders and sockets around the desk accounts
# (N4 section 5.4 "files", N2 sections 4.1, 4.2, 4.3 and 6 change 3).
judge_files() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    function sockcount(key, want,   i, w, v) {
      if (!(key in nkv)) { finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket does not set " key "=" want); return }
      if (nkv[key] != 1) finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket sets " key " " nkv[key] " times, not once")
      w = want
      if (key == "SocketMode") sub(/^0+/, "", w)
      for (i = 1; i <= nkv[key]; i++) {
        v = kv[key, i]
        if (key == "SocketMode") sub(/^0+/, "", v)
        if (v != w) finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket sets " key "=" kv[key, i] ", not " key "=" want)
      }
    }
    # sockgiven KEY WANT: the unit may leave the key out; each value it gives is WANT.
    function sockgiven(key, want,   i) {
      for (i = 1; i <= nkv[key] + 0; i++) if (kv[key, i] != want) finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket sets " key "=" kv[key, i] ", not " key "=" want)
    }
    function base(p) { sub(/^.*\//, "", p); return p }
    function ends(s, t) { return length(s) >= length(t) && substr(s, length(s) - length(t) + 1) == t }
    # ingroups ACCOUNT G: the account is in the group with the number G (as its primary group, or listed).
    function ingroups(a, g,   i) {
      if (pgid[a] == g) return 1
      for (i = 1; i <= ngr; i++) if (ggid[gname[i]] == g && ismember(gname[i], a)) return 1
      return 0
    }
    END {
      build()
      instok = hexn(inst, 16)
      # --- the key file of each desk account
      section("each desk account has its key file: a regular file of root, mode 0644, in folders only root can write")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        k = "/etc/ssh/authorized_keys/" a
        if (gone(k)) finding("KeyFileWritable", k " is missing")
        else if (here(k)) {
          r = exact(k, "f", 0, 0, "0644")
          if (r != "") finding("KeyFileWritable", k " " r)
          r = upper(k)
          if (r != "") finding("KeyFileWritable", k ": " r)
        }
        else if (unlisted(k)) finding("KeyFileWritable", k " is not in the listing, so it cannot be judged")
      }
      endsection()
      # --- the home and the files below it
      section("each desk home is a root-owned folder nobody else can write, and holds nothing the desk account can write")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        h = dhome[a]
        if (h == "") continue
        if (gone(h)) finding("HomeWritable", h " is missing")
        else if (here(h)) {
          if (sk[h] != "d") finding("HomeWritable", h " is " kindname(sk[h]) ", not a folder")
          else if (su[h] != 0) finding("HomeWritable", h " is owned by uid " su[h] ", not by root")
          else if (gw(sm[h]) || ow(sm[h])) finding("HomeWritable", h " is writable by its group or by others (mode " sm[h] ")")
          r = upper(h)
          if (r != "") finding("HomeWritable", h ": " r)
        }
        else if (unlisted(h)) finding("HomeWritable", h " is not in the listing, so it cannot be judged")
        for (p in sk) if (index(p, h "/") == 1 && here(p)) {
          if (sk[p] == "l") finding("DotfileWritable", p " is a link, and the check does not follow links")
          else if (su[p] == puid[a]) finding("DotfileWritable", p " is owned by " a)
          else if (ow(sm[p])) finding("DotfileWritable", p " is writable by others (mode " sm[p] ")")
          else if (gw(sm[p]) && ingroups(a, sg[p])) finding("DotfileWritable", p " is writable by its group " who(sg[p]) ", which " a " is in")
        }
        # A folder that find did not go into: what is below it is in no record.
        for (hm = 1; hm <= nhm; hm++) if (index(hmount[hm], h "/") == 1) finding("DotfileWritable", hmount[hm] " is on another filesystem than the home " h ", and the check does not look into it: what is below it cannot be judged")
      }
      endsection()
      # --- the state folder
      section("the desk state folder is root:root 0755, and each desk account has its own folder in it, mode 0700")
      if (here(DESKSTATE)) { r = exact(DESKSTATE, "d", 0, 0, "0755"); if (r != "") finding("DeskStateFolder", DESKSTATE " " r) }
      else finding("DeskStateFolder", DESKSTATE " is missing")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        s = DESKSTATE "/" a
        if (here(s)) { r = exact(s, "d", puid[a], "", "0700"); if (r != "") finding("DeskStateFolder", s " " r) }
        else finding("DeskStateFolder", s " is missing")
      }
      endsection()
      # --- the desk socket folder and the socket
      section("the desk socket folder is root:" DESKG " 0750, and the desk socket is made by the system manager")
      if (instok) {
        fd = INSTRUN "/" inst "/desk"
        if (!here(fd)) finding("DeskSocketFolderNotRootOwned", fd " is missing")
        else if (sk[fd] != "d") finding("DeskSocketFolderNotRootOwned", fd " is " kindname(sk[fd]) ", not a folder")
        else {
          if (su[fd] != 0) finding("DeskSocketFolderNotRootOwned", fd " is owned by uid " su[fd] ", not by root")
          if (!(DESKG in ggid)) finding("DeskSocketFolderGroup", "the group " DESKG " does not exist")
          else if (sg[fd] != ggid[DESKG]) finding("DeskSocketFolderGroup", fd " has the group " who(sg[fd]) ", not " DESKG " (" ggid[DESKG] ")")
          if (pad(sm[fd]) != "0750") finding("DeskSocketFolderMode", fd " has mode " sm[fd] ", not 0750")
        }
        ds = fd "/desk.sock"
        if (gone(ds)) note(ds " is not there yet: it appears when the socket unit first listens")
        else if (here(ds)) {
          r = exact(ds, "s", 0, (DESKG in ggid) ? ggid[DESKG] : "none", "0660")
          if (r != "") finding("DeskSocketNotFromManager", ds " " r)
        }
      }
      if (gone(SOCKUNIT)) finding("DeskSocketNotFromManager", SOCKUNIT " is missing")
      else if (here(SOCKUNIT)) {
        # A unit below a folder that is a link, or that is not owned by root or
        # that others can write, is one that somebody else can replace after
        # the check; the collector did not read it through a link.
        r = upper(SOCKUNIT)
        if (r != "") finding("DeskSocketNotFromManager", SOCKUNIT ": " r)
        if (sk[SOCKUNIT] != "f") finding("DeskSocketNotFromManager", SOCKUNIT " is " kindname(sk[SOCKUNIT]) ", not a regular file")
        else if (su[SOCKUNIT] != 0 || gw(sm[SOCKUNIT]) || ow(sm[SOCKUNIT])) finding("DeskSocketNotFromManager", SOCKUNIT " is not root-owned, or can be written by its group or by others (uid " su[SOCKUNIT] ", mode " sm[SOCKUNIT] ")")
        else if (r == "") {
          if (instok) sockcount("ListenStream", INSTRUN "/" inst "/desk/desk.sock")
          sockcount("SocketUser", "root")
          sockcount("SocketGroup", DESKG)
          sockcount("SocketMode", "0660")
          sockcount("FileDescriptorName", "ataniq-desk")
          sockgiven("Service", DAEMONUNIT)
          sockgiven("Accept", "no")
          for (k in nkv) if (substr(k, 1, 6) == "Listen" && k != "ListenStream") finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket sets " k ", another way to listen")
        }
      }
      else if (unlisted(SOCKUNIT)) finding("DeskSocketNotFromManager", SOCKUNIT " is not in the listing, so it cannot be judged")
      for (i = 1; i <= nu; i++) {
        b = base(upath[i])
        dir = upath[i]; sub(/\/[^\/]*$/, "", dir)
        if (b == "ataniqd-.socket.d") { finding("DeskSocketNotFromManager", upath[i] " is a drop-in folder of every socket unit whose name starts with ataniqd-, which could change what ataniqd-desk.socket sets"); continue }
        if (b == "socket.d" && ukind[i] == "l") { finding("DeskSocketNotFromManager", upath[i] " is a link, and the check does not follow links: the drop-ins of every socket unit in it cannot be judged"); continue }
        if (b == "socket.d" && ukind[i] == "d") { finding("DeskSocketNotFromManager", upath[i] " is on another filesystem than its unit path, and the check does not look into it: the drop-ins of every socket unit in it cannot be judged"); continue }
        # Systemd tidies a link target first, so a target that has the unit as
        # one of its parts may name it (ataniqd-desk.socket/. does too).
        if (ukind[i] == "l" && ends(b, ".socket") && b != "ataniqd-desk.socket" && index("/" utarget[i] "/", "/ataniqd-desk.socket/")) { finding("DeskSocketNotFromManager", upath[i] " is a second name (an alias) of ataniqd-desk.socket: systemd applies the drop-ins of that name to the unit too"); continue }
        if (base(dir) == "socket.d" && ends(b, ".conf")) {
          # A link to the null device sets nothing.
          if (ukind[i] != "l" || utarget[i] != "/dev/null") finding("DeskSocketNotFromManager", upath[i] " is a drop-in of every socket unit of the host, which could change what ataniqd-desk.socket sets")
          continue
        }
        sb = ends(b, ".socket.d") ? substr(b, 1, length(b) - 2) : b
        if (sb != "ataniqd-desk.socket") continue
        if (sb != b) finding("DeskSocketNotFromManager", upath[i] " is a drop-in folder of " sb ", which could change what the unit sets")
        else if (dir == "/etc/systemd/system.control" || dir == "/run/systemd/system.control" || dir == "/run/systemd/transient" || dir == "/run/systemd/generator.early" || (dir == "/etc/systemd/system" && ukind[i] != "f")) finding("DeskSocketNotFromManager", upath[i] " is a copy or a link of " sb " that systemd reads before " SOCKUNIT)
      }
      endsection()
      # --- the desk map
      section("the desk map is a regular file of root, group " DAEMON ", mode 0640, in folders only root can write, and its text is what the daemon reads")
      if (gone(DESKS)) finding("DesksMapMode", DESKS " is missing")
      else if (here(DESKS)) {
        if (sk[DESKS] == "f" && orr(sm[DESKS])) finding("DesksMapWorldReadable", DESKS " can be read by others (mode " sm[DESKS] ")")
        else {
          if (sk[DESKS] == "l") finding("DesksMapMode", DESKS " is a link")
          else if (sk[DESKS] != "f") finding("DesksMapMode", DESKS " is " kindname(sk[DESKS]) ", not a regular file")
          else {
            if (su[DESKS] != 0) finding("DesksMapMode", DESKS " is owned by uid " su[DESKS] ", not by root")
            if (!(DAEMON in ggid)) finding("DesksMapMode", "the group " DAEMON " does not exist")
            else if (sg[DESKS] != ggid[DAEMON]) finding("DesksMapMode", DESKS " has the group " who(sg[DESKS]) ", not " DAEMON " (" ggid[DAEMON] ")")
            if (gw(sm[DESKS]) || ow(sm[DESKS])) finding("DesksMapMode", DESKS " can be written by its group or by others (mode " sm[DESKS] ")")
            else if (special(sm[DESKS])) finding("DesksMapMode", DESKS " has a set-id or sticky bit (mode " sm[DESKS] ")")
            else if (pad(sm[DESKS]) != "0640") finding("DesksMapMode", DESKS " has mode " sm[DESKS] ", not 0640")
          }
          r = upper(DESKS)
          if (r != "") finding("DesksMapMode", DESKS ": " r)
        }
      }
      else if (unlisted(DESKS)) finding("DesksMapMode", DESKS " is not in the listing, so it cannot be judged")
      endsection()
      section("the desk map holds only lines of the grammar of the daemon, and each names a desk account")
      if (havemap) {
        if (maperr != "") finding("DesksMapGrammar", "the desk map is not acceptable: " maperr)
        else {
          for (i = 1; i <= nent; i++) {
            a = ment_acct[i]
            if (!(a in puid)) finding("DesksMapAccountMismatch", "line " ment_line[i] " of the desk map names the account " a ", which is not in /etc/passwd")
            else if (a == DPFX) finding("DesksMapAccountMismatch", "line " ment_line[i] " of the desk map names the account " a ", which is the desk prefix with no name after it")
            else if (index(a, DPFX) != 1) finding("DesksMapAccountMismatch", "line " ment_line[i] " of the desk map names the account " a ", which does not start with " DPFX)
            else if (!(i in mapsvc) && puid[a] != ment_uid[i]) finding("DesksMapAccountMismatch", "line " ment_line[i] " of the desk map gives " a " the user number " ment_uid[i] ", and its number is " puid[a])
            if (a == OWNER && ment_name[i] != "owner") finding("DesksMapAccountMismatch", "line " ment_line[i] " of the desk map names " a " as desk:" ment_name[i] ", not desk:owner")
            inmap[a] = 1
          }
          for (d = 1; d <= nd; d++) if (!(dk[d] in inmap)) finding("DesksMapAccountMismatch", dk[d] " has no line in the desk map")
        }
      }
      endsection()
      # --- desk.conf
      section("desk.conf is a regular file root:root 0644 in folders only root can write, its text is what the desk binary reads, and it names this instance")
      if (gone(DESKCONF)) finding("DeskConfMode", DESKCONF " is missing")
      else if (here(DESKCONF)) {
        r = exact(DESKCONF, "f", 0, 0, "0644")
        if (r != "") finding("DeskConfMode", DESKCONF " " r)
        r = upper(DESKCONF)
        if (r != "") finding("DeskConfMode", DESKCONF ": " r)
      }
      else if (unlisted(DESKCONF)) finding("DeskConfMode", DESKCONF " is not in the listing, so it cannot be judged")
      if (haveconf) {
        if (conferr != "") finding("DeskConfGrammar", "desk.conf is not acceptable: " conferr)
        else if (index(confsock, DEVRUN) == 1) finding("DeskConfDevSocket", "desk.conf names the socket " confsock ", under " DEVRUN ", which is a dev launch folder: remove what the dev launch left")
        else {
          if (instok && confsock != INSTRUN "/" inst "/desk/desk.sock") finding("DeskConfTarget", "desk.conf names the socket " confsock ", not " INSTRUN "/" inst "/desk/desk.sock")
          if (!(DAEMON in puid)) finding("DeskConfTarget", "the account " DAEMON " does not exist, so desk.conf\047s uid cannot be checked")
          else if (confuid + 0 != puid[DAEMON]) finding("DeskConfTarget", "desk.conf names the uid " confuid ", and " DAEMON " has " puid[DAEMON])
        }
        if (conferr == "" && confdevrec) finding("DeskConfDevSocket", "desk.conf names a recordings folder that is " DEVREC " or lies below it, which is a dev launch folder: remove what the dev launch left")
      }
      endsection()
      finish()
    }
  '
}

# judge_sshd LISTING: sshd's effective settings for each desk account (N4
# sections 5.2 and 5.4 "sshd"), and its Match block.
judge_sshd() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    function hasword(s, w,   a, n, i) { n = split(s, a, " "); for (i = 1; i <= n; i++) if (a[i] == w) return 1; return 0 }
    # want A KEY VALUE KIND: every value of the key is VALUE, and there is one.
    function want(a, k, v, kind,   i) {
      if (!((a, k) in sn)) { finding(kind, a ": sshd\047s effective settings have no " k ", which must be " v); return }
      for (i = 1; i <= sn[a, k]; i++) if (sv[a, k, i] != v) finding(kind, a ": sshd\047s effective " k " is " sv[a, k, i] ", not " v)
    }
    END {
      build()
      section("each desk account has a Match block of its own, and sshd\047s effective settings for it are the desk\047s")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        if (!(("Match User " a) in matches)) finding("SshdMatchMissing", "no line of the sshd configuration is exactly: Match User " a)
        if (a in sshdun) continue
        want(a, "forcecommand", DESKBIN, "SshdForceCommand")
        want(a, "authenticationmethods", "publickey", "SshdAuthenticationMethods")
        if (!((a, "pubkeyauthoptions") in sn)) finding("SshdVerifyRequired", a ": sshd\047s effective settings have no pubkeyauthoptions, which must hold verify-required")
        else for (i = 1; i <= sn[a, "pubkeyauthoptions"]; i++) if (!hasword(sv[a, "pubkeyauthoptions", i], "verify-required")) finding("SshdVerifyRequired", a ": sshd\047s effective pubkeyauthoptions is " sv[a, "pubkeyauthoptions", i] ", which does not hold verify-required")
        if (!((a, "pubkeyacceptedalgorithms") in sn)) finding("SshdAlgorithms", a ": sshd\047s effective settings have no pubkeyacceptedalgorithms")
        else for (i = 1; i <= sn[a, "pubkeyacceptedalgorithms"]; i++) { v = sv[a, "pubkeyacceptedalgorithms", i]; if (v != "sk-ssh-ed25519+openssh.com" && v != "sk-ecdsa-sha2-nistp256+openssh.com") finding("SshdAlgorithms", a ": sshd\047s effective pubkeyacceptedalgorithms is " v ", not one security-key type") }
        want(a, "authorizedkeyscommand", "none", "SshdKeysCommand")
        want(a, "authorizedprincipalsfile", "none", "SshdPrincipalsFile")
        want(a, "authorizedprincipalscommand", "none", "SshdPrincipalsFile")
        want(a, "trustedusercakeys", "none", "SshdUserCAKeys")
        for (i = 1; i <= sn[a, "acceptenv"]; i++) if (sv[a, "acceptenv", i] != "-") finding("SshdAcceptEnv", a ": sshd\047s effective acceptenv lists " sv[a, "acceptenv", i])
        want(a, "permituserenvironment", "no", "SshdUserEnvironment")
        want(a, "strictmodes", "yes", "SshdStrictModes")
        want(a, "maxsessions", "1", "SshdMaxSessions")
        want(a, "disableforwarding", "yes", "SshdForwarding")
        want(a, "clientaliveinterval", "15", "SshdClientAlive")
        want(a, "clientalivecountmax", "2", "SshdClientAlive")
        want(a, "authorizedkeysfile", "/etc/ssh/authorized_keys/%u", "SshdKeysFile")
        want(a, "permittunnel", "no", "SshdSessionOptions")
        want(a, "permituserrc", "no", "SshdSessionOptions")
      }
      endsection()
      finish()
    }
  '
}

# judge_keys LISTING: the key lines of each desk account (N4 sections 5.2 and
# 5.4 "key lines").
judge_keys() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    # options O: splits the options field at the commas outside quotes into
    # OI[1..NO].
    function options(o,   i, c, q, cur) {
      NO = 0
      cur = ""
      q = 0
      for (i = 1; i <= length(o); i++) {
        c = substr(o, i, 1)
        if (c == "\\" && q) { cur = cur c substr(o, i + 1, 1); i++; continue }
        if (c == "\"") q = !q
        if (c == "," && !q) { OI[++NO] = cur; cur = ""; continue }
        cur = cur c
      }
      if (o != "-") OI[++NO] = cur
    }
    END {
      build()
      section("each key line is a security key that needs touch and PIN, with the desk\047s options and no others, on one desk account")
      for (i = 1; i <= nk; i++) {
        a = kacct[i]
        ln = a " line " kline[i]
        options(kopts[i])
        notouch = 0
        for (j = 1; j <= NO; j++) if (OI[j] == "no-touch-required") notouch = 1
        if (notouch) { finding("KeyNoTouchRequired", ln " has the option no-touch-required"); continue }
        alg = "sk-ssh-ed25519+openssh.com"
        if ((a, "pubkeyacceptedalgorithms") in sn && sn[a, "pubkeyacceptedalgorithms"] == 1) {
          v = sv[a, "pubkeyacceptedalgorithms", 1]
          if (v == "sk-ssh-ed25519+openssh.com" || v == "sk-ecdsa-sha2-nistp256+openssh.com") alg = v
        }
        if (ktype[i] != alg) finding("KeyType", ln " has the key type " ktype[i] ", not " alg)
        have["verify-required"] = 0; have["restrict"] = 0; have["pty"] = 0; have["command"] = 0
        extra = 0
        for (j = 1; j <= NO; j++) {
          o = OI[j]
          if (o == "verify-required" || o == "restrict" || o == "pty") have[o]++
          else if (o == "command=\"" DESKBIN "\"") have["command"]++
          else extra = 1
        }
        if (extra || have["verify-required"] != 1 || have["restrict"] != 1 || have["pty"] != 1 || have["command"] != 1) finding("KeyOptions", ln " has the options " kopts[i] ", not exactly verify-required, restrict, pty and command=\"" DESKBIN "\"")
        if (ksha[i] in owner && owner[ksha[i]] != a && !(ksha[i] in said)) { finding("KeyOnTwoAccounts", "the same key is on " owner[ksha[i]] " and on " a); said[ksha[i]] = 1 }
        if (!(ksha[i] in owner)) owner[ksha[i]] = a
        haskey[a] = 1
      }
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        k = "/etc/ssh/authorized_keys/" a
        if (here(k) && sk[k] == "f" && !(a in haskey)) note("NoKeyLine: " a " has a key file and no key line yet: run the check again after the hardware-key sitting, when no such note may remain")
      }
      endsection()
      finish()
    }
  '
}

# judge_session LISTING: what ends with the session of a desk account (N4
# section 5.1 step 6 and section 5.4 "session end").
judge_session() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    function isyes(v) { return v == "yes" || v == "y" || v == "true" || v == "t" || v == "on" || v == "1" }
    $1 == "logind" { v = $0; sub(/^logind [0-9]+ [^ ]+ [^ ]+ ?/, "", v); lo[$2 + 0] = 1; lkey[$2 + 0] = $4; lval[$2 + 0] = v; if ($2 + 0 > lmax) lmax = $2 + 0 }
    $1 == "linger" { lingered[$2] = 1 }
    $1 ~ /^(crondeny|cronallow|atdeny|atallow)$/ { cr[$1, $2] = $3 }
    END {
      build()
      kup = "no"
      rip = "yes"
      onlyany = 0
      split("", only)
      split("", excl)
      for (o = 1; o <= lmax; o++) {
        if (!(o in lo)) continue
        k = lkey[o]
        v = lval[o]
        if (k == "KillUserProcesses") kup = isyes(v) ? "yes" : "no"
        else if (k == "RemoveIPC") rip = isyes(v) ? "yes" : "no"
        else {
          if (v == "(empty)") { if (k == "KillOnlyUsers") { split("", only); onlyany = 0 } else split("", excl) }
          else {
            n = split(v, w, " ")
            if (k == "KillOnlyUsers") onlyany = 1
            for (i = 1; i <= n; i++) if (w[i] != "-") { if (k == "KillOnlyUsers") only[w[i]] = 1; else excl[w[i]] = 1 }
          }
        }
      }
      section("each desk account is ended with its session: its processes killed, its IPC removed, no lingering, no user manager, no cron and no at")
      for (d = 1; d <= nd; d++) {
        a = dk[d]
        if (a in excl) finding("KillNotCovering", a " is in KillExcludeUsers, so its processes are not killed at the end of its session")
        else if (onlyany && !(a in only)) finding("KillNotCovering", "KillOnlyUsers is set and does not list " a)
        else if (!onlyany && kup != "yes") finding("KillNotCovering", "KillOnlyUsers is empty and KillUserProcesses is " kup ", not yes, so the processes of " a " are not killed")
        if (a in lingered) finding("LingerOn", a " is set to linger")
        um = "/etc/systemd/system/user+" puid[a] ".service"
        if (!(here(um) && sk[um] == "l" && starget[um] == "/dev/null")) finding("UserManagerNotMasked", um " is not a link to /dev/null" (here(um) ? " (it is " kindname(sk[um]) (um in starget ? " to " starget[um] : "") ")" : " (it is missing)"))
        if (cr["crondeny", a] == "unreadable") { }
        else if (cr["crondeny", a] != "yes") finding("CronDenyMissing", a " is not a whole line of /etc/cron.deny")
        else if (cr["cronallow", a] == "yes") finding("CronDenyMissing", a " is in /etc/cron.allow, and then cron reads only that file")
        if (cr["atdeny", a] == "unreadable") { }
        else if (cr["atdeny", a] != "yes") finding("AtDenyMissing", a " is not a whole line of /etc/at.deny")
        else if (cr["atallow", a] == "yes") finding("AtDenyMissing", a " is in /etc/at.allow, and then at reads only that file")
      }
      if (rip != "yes") finding("RemoveIPCOff", "the effective RemoveIPC is not yes")
      endsection()
      finish()
    }
  '
}

# judge_kernel LISTING: Yama (N4 sections 1.3 and 5.1 step 5).
judge_kernel() {
  printf '%s\n' "$1" | awk "$AWK_LIB"'
    $1 == "yama" { yama = $2 }
    $1 == "sysctl" { nsy++; syv[nsy] = $0; sub(/^sysctl [0-9]+ [^ ]+ ?/, "", syv[nsy]); syp[nsy] = $3 }
    END {
      section("Yama ptrace_scope is " yama ", which is 2 or more, and a sysctl.d file keeps it so")
      if (yama == "missing") finding("YamaBelowTwo", "Yama is not in the kernel (no kernel.yama.ptrace_scope)")
      else if (yama + 0 < 2) finding("YamaBelowTwo", "kernel.yama.ptrace_scope is " yama ", below 2")
      if (nsy == 0) finding("YamaNotPersistent", "no sysctl.d file or sysctl.conf sets kernel.yama.ptrace_scope")
      else if (!(syv[nsy] ~ /^[0-9]+$/ && syv[nsy] + 0 >= 2)) finding("YamaNotPersistent", "the last setting of kernel.yama.ptrace_scope is " syv[nsy] " (in " syp[nsy] "), below 2")
      endsection()
      finish()
    }
  '
}

# --- the report ---------------------------------------------------------------------

# quoted TEXT PREFIX prints each line of TEXT after PREFIX, a control
# character shown as ?.
quoted() {
  [ -z "$1" ] || printf '%s\n' "$1" | Q_P=$2 awk '{ gsub(/[[:cntrl:]]/, "?"); print ENVIRON["Q_P"] $0 }'
}

# run_judge TITLE FUNCTION LISTING prints the title and the judgement of one
# judge, and adds its tally and its kinds to rp_f, rp_s and rp_kinds.
run_judge() {
  say "== $1"
  rj_o=$NL$("$2" "$3")
  rj_t=${rj_o##*"#tally "}
  rp_f=$((rp_f + ${rj_t%% *}))
  rp_s=$((rp_s + ${rj_t#* }))
  rj_v=${rj_o%"$NL#meta"*}
  rj_v=${rj_v#"$NL"}
  # A check: line holds for what the check read whole: none once it stopped.
  if [ "$rp_s" -gt 0 ] && [ -n "$rj_v" ]; then rj_v=$(printf '%s\n' "$rj_v" | awk '!/^check: /'); fi
  [ -z "$rj_v" ] || printf '%s\n' "$rj_v"
  rp_kinds="$rp_kinds$rj_o"
}

# report LISTING prints the whole report and returns 0 (clean), 1 (findings)
# or 3 (stopped).
report() {
  rp_f=0
  rp_s=0
  rp_kinds=
  say "== listing"
  quoted "$1" "  | "
  # A build that lacks a judge says so before any verdict, and a clean result
  # names the judges that ran, so that it is never read as more than they judge.
  rp_gap=
  rp_have=
  for rp_j in account files sshd keys session kernel; do
    if command -v "judge_$rp_j" >/dev/null 2>&1; then
      rp_have="$rp_have, $rp_j"
    else
      rp_gap="$rp_gap $rp_j"
    fi
  done
  rp_have=${rp_have#, }
  [ -z "$rp_gap" ] || say "unjudged: this build has no judge of:$rp_gap, so its clean result covers only what it judges"
  run_judge "shape of the listing" judge_syntax "$1"
  if [ "$rp_s" -eq 0 ]; then
    run_judge "what the check could not see" judge_unseen "$1"
    run_judge "accounts and groups (N4 section 5.1, N2 section 4.1)" judge_account "$1"
    run_judge "files, folders, sockets, the desk map and desk.conf (N4 section 5.4, N2 sections 4.1 to 4.3 and 6)" judge_files "$1"
    run_judge "the effective settings of sshd and the Match block (N4 sections 5.2 and 5.4)" judge_sshd "$1"
    run_judge "key lines (N4 sections 5.2 and 5.4)" judge_keys "$1"
    run_judge "the end of the session (N4 section 5.1 step 6 and section 5.4)" judge_session "$1"
    run_judge "the kernel: Yama (N4 sections 1.3 and 5.1)" judge_kernel "$1"
  fi
  if [ "$rp_f" -gt 0 ] || [ "$rp_s" -gt 0 ]; then
    say "== by hand, for the owner"
    kind_steps "$rp_kinds"
  fi
  say "== summary"
  say "findings: $rp_f; stops: $rp_s"
  if [ "$rp_s" -gt 0 ]; then
    say "result: STOPPED: the check could not see everything, so it is not clean; fix what each stop says and run the check again (judged: $rp_have)"
    return 3
  elif [ "$rp_f" -gt 0 ]; then
    say "result: findings remain: fix them by hand, then run --check again (judged: $rp_have)"
    return 1
  fi
  say "result: clean: the desk accounts hold on this host, as far as this check looks (judged: $rp_have)"
  return 0
}

# --- --check ------------------------------------------------------------------------

check_main() {
  say "$ME --check: reads only; creates, changes and starts nothing"
  SSHD_RUN=1
  cm_l=$(host_list) || cm_l="$cm_l${NL}badline collector -"
  if report "$cm_l"; then exit 0; else exit $?; fi
}

# --- self-test ----------------------------------------------------------------------

# fx_file DIR NAME [optional] prints the fixture file DIR/NAME, which must be
# a regular file, not a link; an optional one may be absent (then it prints
# nothing). Otherwise it returns 1 with the reason on standard error.
fx_file() {
  if [ -L "$1/$2" ]; then
    printf '%s\n' "$2 is a link; a fixture file must be a regular file of its case" >&2
    return 1
  fi
  if ! [ -e "$1/$2" ] && [ "${3-}" = optional ]; then return 0; fi
  if ! [ -f "$1/$2" ] || ! [ -r "$1/$2" ]; then
    printf '%s\n' "$2 is missing or not a readable regular file" >&2
    return 1
  fi
  cat -- "$1/$2"
}

# apply_patch CLEAN PATCH prints the listing CLEAN with the lines of PATCH
# applied, in memory: "- LINE" removes that exact line of CLEAN, which must
# match exactly once; "+ LINE" adds a line; blank lines and # lines are
# ignored. A line that cannot be applied makes it print PATCHERR and a reason.
apply_patch() {
  printf '%s\n' "$1" | A_PATCH=$2 awk '
    BEGIN {
      n = split(ENVIRON["A_PATCH"], p, "\n")
      for (i = 1; i <= n; i++) {
        l = p[i]
        if (l ~ /^[ \t]*$/ || l ~ /^#/) continue
        if (substr(l, 1, 2) == "- ") { nrm++; rm[nrm] = substr(l, 3); cnt[nrm] = 0 }
        else if (substr(l, 1, 2) == "+ ") add[++nadd] = substr(l, 3)
        else { print "PATCHERR a patch line is neither - LINE nor + LINE: " l; bad = 1 }
      }
    }
    {
      for (i = 1; i <= nrm; i++) if ($0 == rm[i]) { cnt[i]++; drop = 1 }
      if (drop) { drop = 0; next }
      print
    }
    END {
      for (i = 1; i <= nrm; i++) if (cnt[i] != 1) { print "PATCHERR the line to remove matches clean/host.txt " cnt[i] " times, not once: " rm[i]; bad = 1 }
      for (i = 1; i <= nadd; i++) print add[i]
    }
  '
}

# fx_listing DIR prints the listing of the case DIR: its host.txt, or its
# patch.txt applied to the listing of the clean case. It returns 1, with the reason
# on standard error, when the case is not usable.
fx_listing() {
  fl_h=$(fx_file "$1" host.txt optional) || return 1
  fl_p=$(fx_file "$1" patch.txt optional) || return 1
  if [ -e "$1/host.txt" ] && [ -e "$1/patch.txt" ]; then
    printf '%s\n' "give host.txt or patch.txt, never both" >&2
    return 1
  fi
  if [ -e "$1/host.txt" ]; then
    printf '%s\n' "$fl_h"
    return 0
  fi
  if ! [ -e "$1/patch.txt" ]; then
    printf '%s\n' "the case has neither host.txt nor patch.txt" >&2
    return 1
  fi
  if [ -n "${ST_CLEAN_HOST-}" ]; then
    fl_c=$ST_CLEAN_HOST
  else
    fl_c=$(fx_file "$ST_BASE/clean" host.txt) || return 1
  fi
  fl_o=$(apply_patch "$fl_c" "$fl_p")
  case $fl_o in
    PATCHERR* | *'
PATCHERR'*)
      printf '%s\n' "$fl_o" | awk '/^PATCHERR / { print substr($0, 10) }' >&2
      return 1
      ;;
  esac
  printf '%s\n' "$fl_o"
}

# fx_report DIR prints the report of the case DIR, read in place, with its
# exit status as the last line. It returns 1, with the reason on standard
# error, when the case is not usable.
fx_report() {
  fr_l=$(fx_listing "$1") || return 1
  if fr_r=$(report "$fr_l"); then fr_c=0; else fr_c=$?; fi
  printf '%s\nexit: %s\n' "$fr_r" "$fr_c"
}

# fx_root OPTION DIR refuses a folder of --fixtures or --tree that is the
# filesystem root, by its device and inode, whatever its spelling (//, /., a
# link to /).
fx_root() {
  if ! fr_id=$(stat -L -c '%d:%i' -- "$2" 2>/dev/null) || [ ! -d "$2" ]; then
    refuse "$1 must name a folder"
  fi
  fr_root=$(stat -L -c '%d:%i' -- /) || refuse "cannot stat /"
  [ "$fr_id" != "$fr_root" ] || refuse "$1 must not be the filesystem root (by any spelling or link): that is the configuration of this very host"
}

# reduce CLEAN prints, from a report with its exit line on standard input, the
# lines the expected.txt of a case holds: the finding, stop and note lines that the
# CLEAN report does not have, the summary, the result and the exit line.
reduce() {
  R_CLEAN=$1 awk '
    BEGIN { n = split(ENVIRON["R_CLEAN"], c, "\n"); for (i = 1; i <= n; i++) base[c[i]] = 1 }
    /^(finding|stop|note): / { if (!($0 in base)) print; next }
    /^findings: [0-9]+; stops: [0-9]+$/ || /^result: / || /^exit: [0-9]+$/ { print }
  '
}

self_test() {
  case $0 in
    */*) st_dir=${0%/*} ;;
    *) st_dir=. ;;
  esac
  ST_BASE=$st_dir/self-test
  if [ "$HAVE_TREE" = 1 ]; then
    fx_root --tree "$TREE_ARG"
    RT=$TREE_ARG
    host_list
    exit 0
  fi
  if [ "$HAVE_FIX" = 1 ]; then
    fx_root --fixtures "$FIX_ARG"
    st_o=$(fx_report "$FIX_ARG" 2>&1) || refuse "--fixtures: $st_o"
    printf '%s\n' "$st_o"
    case $st_o in
      *"
exit: 0") exit 0 ;;
      *"
exit: 1") exit 1 ;;
    esac
    exit 3
  fi
  [ -d "$ST_BASE/clean" ] || {
    say "self-test: no case $ST_BASE/clean: run the self-test from the checkout, with self-test/ beside the script"
    exit 1
  }
  st_fail=0
  st_n=0
  st_clean=$(fx_report "$ST_BASE/clean" 2>&1) || {
    say "self-test: FAIL clean: $st_clean"
    exit 1
  }
  ST_CLEAN_HOST=$(fx_file "$ST_BASE/clean" host.txt)
  st_base=$(printf '%s\n' "$st_clean" | awk '/^exit: [0-9]+$/ { next } { print }')
  for st_case in "$ST_BASE"/*/; do
    st_case=${st_case%/}
    st_c=${st_case##*/}
    st_n=$((st_n + 1))
    if ! st_want=$(fx_file "$st_case" expected.txt 2>&1); then
      say "self-test: FAIL $st_c: $st_want"
      st_fail=1
      continue
    fi
    if ! st_got=$(fx_report "$st_case" 2>&1); then
      say "self-test: FAIL $st_c: $st_got"
      st_fail=1
      continue
    fi
    if [ "$st_c" != clean ]; then
      st_got=$(printf '%s\n' "$st_got" | reduce "$st_base")
    fi
    if [ "$st_got" = "$st_want" ]; then
      say "self-test: ok $st_c"
    else
      say "self-test: FAIL $st_c: the report differs from expected.txt"
      say "--- expected.txt"
      printf '%s\n' "$st_want"
      say "--- the report"
      printf '%s\n' "$st_got"
      st_fail=1
    fi
  done
  if [ "$st_fail" = 0 ]; then
    say "self-test: ok, $st_n checks; it read only the fixtures, in place, ran no collector on the host, and wrote nothing"
    exit 0
  fi
  exit 1
}

# --- main ---------------------------------------------------------------------------

case $MODE in
  self-test) self_test ;;
  check) check_main ;;
esac
