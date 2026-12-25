#!/bin/sh
# svc-users.sh: the read-only check of the service-user layout of N2 section 4
# on an AI host: the accounts and groups of the managed path, the root-owned
# trust root and its files, the runtime folders and sockets, the units, the
# polkit rules and Yama. It creates, changes and starts nothing: every change
# is the owner's, by hand, from the steps of README.md.
#
#   svc-users.sh --check [--require-sockets] [--polkit-read SHA256]...
#   svc-users.sh --self-test [--fixtures DIR [--require-sockets] [--polkit-read SHA256]...]
#   svc-users.sh --self-test --tree DIR
#
#   --check      read-only, run as root (it reads /etc/shadow, which only root
#                can). It reads the host once into a listing (host_list), then
#                judges only that listing, and prints the listing, what it
#                found, plain steps for the owner (never a command), and the
#                result.
#   --require-sockets
#                with --check: an absent socket is a stop, not a note. Use it
#                once the home and the daemon have first started.
#   --polkit-read SHA256
#                with --check: the owner's answer for one polkit rule file
#                that mentions systemd1 and names no Ataniq account: the file
#                with that SHA-256 was read and grants nothing to a service or
#                desk account. It turns only that stop into a note.
#   --self-test  unprivileged only (it refuses root). Judges the saved
#                listings of the cases in self-test/ beside the script, read
#                in place, and compares each report with the case's
#                expected.txt. It reads nothing of the host, runs no collector
#                and writes nothing. With --fixtures DIR it prints the report
#                of the one case DIR (its host.txt, a whole listing, or its
#                patch.txt, applied to self-test/clean/host.txt in memory);
#                with --tree DIR it prints the listing --check would make if
#                DIR were / (the tests use both).
#
# The kit runs no systemctl, busctl, systemd-run, loginctl, sudo, su or runuser,
# in any mode, and starts no unit and no process of the managed path.
#
# PATH is set to the system folders before the first external command. POSIX
# sh, awk, and GNU coreutils, findutils and grep (stat -c, find -printf,
# sha256sum); Linux only. Until the arguments are checked it runs no program;
# then only `id -u` (in my_uid, the one place that calls id).
#
# Exit status: 0 clean (no finding, no stop); 1 findings remain, for the owner
# to fix by hand; 2 refused before anything was read (bad arguments, root for
# --self-test, not root for --check, an unusable --fixtures or --tree folder);
# 3 stopped: the check could not see everything (an unreadable or unparsed
# input, a second instance, an unjudged polkit rule, an absent socket under
# --require-sockets), so it is not clean. A stop with findings is still 3.

# The first commands: from here on every program comes from the system folders.
# shellcheck disable=SC2016  # the awk programs are single-quoted on purpose
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
set -eu
LC_ALL=C
export LC_ALL
umask 077

ME=svc-users.sh
NL='
'

say() { printf '%s\n' "$*"; }
refuse() {
  printf '%s: refused: %s\n' "$ME" "$*" >&2
  exit 2
}
usage() {
  printf '%s\n' "usage: $ME --check [--require-sockets] [--polkit-read SHA256]..." \
    "       $ME --self-test [--fixtures DIR [--require-sockets] [--polkit-read SHA256]...]" \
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
REQ=0
PR=
while [ $# -gt 0 ]; do
  case $1 in
    --check | --self-test)
      [ -z "$MODE" ] || [ "$MODE" = "${1#--}" ] || refuse "give one of --check and --self-test"
      MODE=${1#--}
      ;;
    --fixtures | --tree | --polkit-read)
      [ $# -ge 2 ] || refuse "$1 needs a value"
      case $1 in
        --fixtures)
          FIX_ARG=$2
          HAVE_FIX=1
          ;;
        --tree)
          TREE_ARG=$2
          HAVE_TREE=1
          ;;
        *)
          case $2 in
            *[!0-9a-f]*) refuse "--polkit-read needs the SHA-256 of a rule file: 64 lowercase hex digits" ;;
          esac
          [ ${#2} -eq 64 ] || refuse "--polkit-read needs the SHA-256 of a rule file: 64 lowercase hex digits"
          PR="$PR
$2"
          ;;
      esac
      shift
      ;;
    --require-sockets) REQ=1 ;;
    -h | --help) usage ;;
    *) refuse "unknown argument (see --help)" ;;
  esac
  shift
done
[ -n "$MODE" ] || usage
if [ "$MODE" = check ] && { [ "$HAVE_FIX" = 1 ] || [ "$HAVE_TREE" = 1 ]; }; then
  refuse "--fixtures and --tree go with --self-test only"
fi
if [ "$HAVE_TREE" = 1 ] && { [ "$HAVE_FIX" != 0 ] || [ "$REQ" != 0 ] || [ -n "$PR" ]; }; then
  refuse "--tree goes alone with --self-test"
fi
if [ "$MODE" = self-test ] && [ "$HAVE_FIX" = 0 ] && [ "$HAVE_TREE" = 0 ]; then
  [ "$REQ" = 0 ] || refuse "--require-sockets goes with --check, or with --fixtures in a self-test"
  [ -z "$PR" ] || refuse "--polkit-read goes with --check, or with --fixtures in a self-test"
fi
if [ "$MODE" = self-test ]; then
  [ "$(my_uid)" != 0 ] || refuse "--self-test runs unprivileged: run it as an ordinary user, never as root"
else
  [ "$(my_uid)" = 0 ] || refuse "--check runs as root: it reads /etc/shadow, which only root can"
fi

# --- the kinds ------------------------------------------------------------------
# NUMBER|finding or stop|KIND|the owner's step in prose. The number is the
# step of README.md that says the same at length. The steps never hold a
# command to paste.
KIND_TABLE='1|finding|DuplicateUID|a service account has the same user number as another account, so the two can read each other'\''s files and signal each other'\''s processes. Give the service account a number nobody else has, in the system range, and make its files and folders its own again.
2|finding|DuplicateGID|a group of the managed path has the same group number as another group, so the two groups'\'' members are one in the eyes of every file. Give the group a number nobody else has.
3|finding|UIDInDynamicRange|a service account has a number in the range systemd hands out to dynamic users (61184 to 65519), where a unit with DynamicUser may be given the same number. Move the account to a number in the system range.
4|finding|UIDOutsideSystemRange|a service account is root (number 0) or has a number outside the system range that login.defs names (101 to 999 when it names none), so a tool that sorts accounts by range treats it as a login user. Move it into the system range.
5|finding|SubuidOverlap|a service account'\''s number or its group number lies inside a range of /etc/subuid or /etc/subgid, which hands that number to another user'\''s containers. Shrink or move the range, or move the account.
6|finding|ServiceAccountHasShell|a service account has a login shell. Set its shell to nologin, so nothing can log in as it.
7|finding|ServiceAccountHasPassword|a service account has a password field that is neither * nor ! (a hash, an empty field, or no shadow entry at all). Lock it, so no password can ever open it.
8|finding|LingerOn|a service account is set to linger, so systemd keeps a user manager of its own running. Turn lingering off for it.
9|finding|ServiceAccountMissing|ataniq-home, ataniqd, ataniq-render, ataniq-render-witness, ataniq-render-anchor-relay or ataniq-render-egress does not exist. Create the account, as the install steps say.
10|finding|HolderWithoutWorkload|a project has a holder account without its workload account, or the reverse (the two numbers NN pair them). Create the missing one, or remove the other.
11|finding|UnknownServiceAccount|an account has a name that starts with ataniq and is none of the accounts of this layout. Remove it, or rename it, so every account of the prefix is accounted for.
12|finding|PrimaryGroupNotOwn|a service account'\''s primary group is not its own group of the same name. Make the account'\''s primary group its own.
13|finding|DaemonGroupMissing|ataniqd is not a member of ataniq-homegate or of ataniq-launch, or one of those groups does not exist. Create the group and add ataniqd to it.
14|finding|DeskGroupMissing|the group ataniq-desk does not exist. Create it.
15|finding|DaemonInDeskGroup|an account that is not a desk account (the daemon above all) is in ataniq-desk, or the daemon is in the own group of a desk account. Take it out of that group.
16|finding|DaemonInHolderGroup|the daemon is in the group of a holder or a workload. Take it out of that group.
17|finding|HolderInWorkloadGroup|a holder account is in the group of a workload, or in the daemon'\''s group. Take it out of that group.
18|finding|HomegateExtraMember|an account other than ataniqd is in ataniq-homegate. Take it out of that group.
19|finding|LaunchGroupExtraMember|an account other than ataniqd is in ataniq-launch. Take it out of that group.
20|finding|ServiceAccountInSudoGroup|a service or desk account is in wheel, sudo or admin. Take it out of that group.
21|finding|ServiceGroupExtraMember|an account other than the owner is a member of the group of ataniq-home, of the daemon, of ataniq-render, of ataniq-render-witness, of ataniq-render-anchor-relay, of ataniq-render-egress, of a holder or of a workload, or of the own group of a desk account. Take it out of that group.
22|finding|ServiceAccountExtraGroups|a service or desk account is a member of a group that the layout does not give it. Take it out of that group: the daemon has exactly ataniq-homegate and ataniq-launch, the others none.
23|finding|WritableTrustRoot|a folder or file of the trust root (/usr/lib/ataniq, and /etc/ataniq with the files of the launcher below it) is not root:root, or can be written by its group or by others, or is a file with a setuid or setgid bit. Make it root:root again with no write access for group or others; a file the check names that does not belong there goes.
24|finding|SymlinkedTrustRoot|a link stands in the trust root. Replace it by the real file or folder, owned by root, and remove the link.
25|finding|AncestorWritable|a folder above the trust root (/, /usr, /usr/lib or /etc) is not owned by root, can be written by its group or by others, or is a link. Set it right in place; never move or replace it.
26|finding|DigestMismatch|one of the seven pinned executables is missing from /usr/lib/ataniq, has no pin in the digest file, or has another SHA-256 than its pin; or a file there has no pin, a pin has no file, or a line of the digest file is not in sha256sum form. Install the executables again from the reviewed release, and copy the digests from its manifest, as root.
27|finding|InstanceFileWithoutIncarnation|the instance file is absent, is not named by the first 16 hex digits of its authority, or does not have exactly one authority of 64 lowercase hex digits and exactly one incarnation of 32. Write it again, as root, from the pins of the home.
28|finding|DaemonOnlyFileWorldReadable|a file that only the daemon reads (desks, roster-anchor, ceilings or roster-deny, in /etc/ataniq) is a link or not a regular file, has the wrong group, or has a mode other than 0640. Make it a regular file of group ataniqd with mode 0640.
29|finding|AnchorNotRoot|a file that only the daemon reads is not owned by root. Make root its owner.
30|finding|LauncherStateNotPrivate|/var/lib/ataniq-launcher or /run/ataniq-launcher is not a folder owned by root with mode 0700. Set it right in place; the launcher makes both when it first starts.
31|finding|RuntimeParentWritable|/run/ataniq, the folder of the instance under it, or its holder or hook folder is missing, is a link, or is not root:root with mode 0755. Make it so, as the tmpfiles.d rules of the install say.
32|finding|GateFolderNotSetgid|/run/ataniq-home is missing or is not owned by ataniq-home with group ataniq-homegate and mode 2750. The setgid bit is what gives the gate socket the gate group, so that the daemon can connect. Make it so, as the install says.
33|finding|BrokerFolderMode|/run/ataniq-launcher-sock is missing or is not owned by root with group ataniq-launch and mode 0750; or the state folder of the render broker or of its witness (/var/lib/ataniq-render, /var/lib/ataniq-render-witness) is missing or is not owned by that account and its own group with mode 0700; or the passwd home of a render account is not /. Make it so, as the install says.
34|finding|DeskFolderMode|the desk folder under /run/ataniq is missing or is not owned by root with group ataniq-desk and mode 0750. Make it so.
35|finding|GateSocketMode|the gate socket of the home is not a socket with mode 0660 and group ataniq-homegate. Check the setgid bit of its folder first, then have the home make the socket again.
36|finding|BrokerSocketMode|the broker socket of the launcher is not a socket of root with group ataniq-launch and mode 0660. Check its folder and the unit ataniq-launcher.socket, and have the system manager make the socket again.
37|finding|AdminSocketMode|the root admin socket is not a socket of root:root with mode 0600. Check its unit, and have the system manager make the socket again.
38|finding|DeskSocketNotFromManager|the desk socket is not made by the system manager as this layout says: the socket is not owned by root with group ataniq-desk and mode 0660, or a drop-in or a drop-in folder that reaches ataniqd-desk.socket or ataniq-launcher.socket (in its own folder, in the folder of the units whose names start with ataniqd- or ataniq-, or in the folder of all socket units), a link that gives either a second name (an alias) or a shadowing copy of either stands in a unit path, or /etc/systemd or /etc/systemd/system is a link, is not owned by root or can be written by its group or by others (the unit is not judged then), or the unit ataniqd-desk.socket is missing, is a link (the check reads no unit through a link) or does not set ListenStream to the desk path, SocketUser to root, SocketGroup to ataniq-desk, SocketMode to 0660 and FileDescriptorName to ataniq-desk. Fix the unit as root, as a regular file where it is a link, and have the system manager make the socket again.
39|finding|LaunchFolderNotRootOwned|a launch folder is not as the launcher makes it: the folder is root:root 0755, launch.record, start.definition and peer are regular files, root-owned 0440 with a holder group, ctl belongs to a holder with group ataniqd and mode 2750, state belongs to a holder with its own group and mode 0700, and the hook folder belongs to a holder with its workload group and mode 2750. Nothing of a launch is the holder to replace: stop the launch, and have root retire its folders.
40|finding|UnexpectedLaunchEntry|an entry under holder or hook, or in a launch folder, is none the launcher makes. Look at it as root, and remove it.
41|finding|M2UnitFileOnDisk|a unit file, or a drop-in folder, named ataniq-m2-... stands in a system unit search path (or among the transient units, and is not one the launcher made). The launcher starts these names only as transient units it makes itself, so a file on disk gives another way to start one. Read it as root, and remove it.
42|finding|M2PrefixDropIn|a prefix drop-in folder (ataniq-.service.d, or ataniq-...-.service.d such as ataniq-m2-.service.d) stands in a unit search path. It would add settings to every unit whose name starts so. Read it as root, and remove it.
43|finding|M2Alias|a link named ataniq-m2-..., or a link whose target names an ataniq-m2- unit, stands in a unit search path (a wants or requires folder included). An alias gives a managed unit a second name, or pulls it in. Remove the link as root.
44|finding|PolkitManageUnitsGrant|a polkit rule file names an Ataniq account or group, whether or not it mentions org.freedesktop.systemd1 (a rule or an Action=* entry for the account grants every action, manage-units included). A rule that grants manage-units to a service or desk account lets it start units without root. Read the file as root, and remove the grant or the file.
45|finding|YamaBelowTwo|kernel.yama.ptrace_scope is below 2, or Yama is not in the kernel. At 0 or 1 a process can read the memory of another process of its user. Set it to 2 in a sysctl.d file, as the install says, after checking that nothing of the home, the daemon and the launcher needs an unprivileged ptrace.
46|stop|ListingLineUnparsed|a line of the listing has a shape this check does not know, so it could not read the host whole. Read the line it names, and run the check again from a copy of this script that you have compared with the reviewed hash.
47|stop|ListingRecordMissing|the listing lacks a record every host has (one instance record, one yama record, a stat record of each render state and run folder), or is empty. Run the check again from a copy of this script that you have compared with the reviewed hash.
48|stop|DuplicateName|a name is twice in /etc/passwd or in /etc/group, so what each record says is ambiguous. Make every name appear once.
49|stop|UnreadableInput|the check could not read or list a path or a file it needs, or could not parse a line of /etc/passwd, /etc/group, /etc/subuid or /etc/subgid. Run it as root, and fix the path or the line it names.
50|stop|BadEntryName|a folder holds an entry whose name has a blank or a character that cannot be printed, which this check cannot list safely. Look at the folder as root, and remove or rename the entry.
51|stop|SecondInstanceStops|there is more than one instance file, and this check judges one instance (stage 1). Judge one instance at a time: this check does not read two.
52|stop|AbsentSocketIsNoteUnlessRequired|a socket is absent, and --require-sockets said the home and the daemon had started. Start them as the install says, wait until they run, and run the check again; or run it without --require-sockets.
53|stop|PolkitUnjudgedRuleStops|a polkit rule file mentions org.freedesktop.systemd1 and names no Ataniq account, and this check cannot judge JavaScript. Read the file as root. If it grants nothing to a service or desk account, run the check again with --polkit-read and the SHA-256 the stop prints, which answers for that exact file content only.
54|finding|RenderGateGroupMissing|the group ataniq-render-gate does not exist. Create it, with no member, as the install says.
55|finding|RenderGateExtraMember|an account is in ataniq-render-gate, the group that may reach the gate socket of the render broker. The group has no member until the owner decides who reaches the gate. Take the account out of that group.
56|finding|RenderRunFolderMode|a run folder of the render broker is missing or is not as the tmpfiles.d file of the install makes it: /run/ataniq-render root with group ataniq-render-gate and mode 0750, /run/ataniq-render-witness root with group ataniq-render and mode 0750, /run/ataniq-render-operator root:root with mode 0711. Make it so, as the install says.'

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
# value as it is: it never holds the password field of an account, nor the
# home folder or the comment of a passwd entry. RT is the folder that stands
# for / (empty on the host, which is --check's).
#
#   instance INST16|none|many     the one etc/ataniq/launcher/instances/*.conf
#   passwd NAME:UID:GID:SHELL     every line of /etc/passwd
#   pwclass NAME CLASS            of each ataniq* account: star, bang, empty,
#                                 hash or missing (never the field itself)
#   pwhome NAME root|other        of each render account:
#                                 root when the passwd home is /, which the
#                                 install sets (never the home itself)
#   group NAME:GID:MEMBERS        every line of /etc/group
#   subuid NAME:START:COUNT       every line of /etc/subuid (and subgid)
#   logindefs KEY N               SYS_UID_MIN and SYS_UID_MAX of login.defs
#   linger NAME                   each entry of /var/lib/systemd/linger
#   stat KIND UID GID MODE PATH   KIND d, f, l, s (socket) or o; MODE octal
#                                 with the special bits; missing - - - PATH or
#                                 unreadable - - - PATH when it cannot be read;
#                                 every ancestor of every checked path too; a
#                                 link is never followed
#   digest HEX NAME               sha256 of each file of /usr/lib/ataniq
#   pinned HEX NAME, pinbad N     each line of etc/ataniq/launcher/digests
#   instkey KEY VALUE             the lines authority and incarnation of the
#                                 instance file
#   unit KIND PATH [-> TARGET]    ataniq* entries, links to ataniq-m2- names, a
#                                 socket.d directly in a search path when it is
#                                 a link, and a link directly in a search path
#                                 named *.socket with ataniqd-desk.socket or
#                                 ataniq-launcher.socket in its target (a second
#                                 name of the unit), in the system unit search
#                                 paths
#   globaldropin PATH             a file under a service.d folder there, and a
#                                 *.conf file or link (not one to /dev/null)
#                                 under a socket.d folder directly in a search
#                                 path
#   sockunit KEY VALUE            the [Socket] lines of ataniqd-desk.socket
#   polkit SHA256 SYSTEMD1 ATANIQ PATH
#                                 each polkit rule file
#   yama N|missing                kernel.yama.ptrace_scope
#   badname PATH, badline WHAT N  something the check could not list safely or
#                                 parse
#
# Blank lines and lines that start with # are ignored.
RT=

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

# tf_find DIR DEPTH [TEST...] prints "TYPE<tab>PATH<tab>TARGET" for the entries
# of DIR (below RT) down to DEPTH that match the find tests (PATH is relative to
# DIR, TARGET the target of a link). When an entry has a name or a link target
# that cannot be printed it prints "badname DIR" instead, and nothing else; when
# find fails it prints "badline find DIR" after what it listed. It stays on no
# one filesystem (no -xdev), so a socket.d that is a mount point is searched too.
tf_find() {
  tf_d=$1
  tf_n=$2
  shift 2
  [ -d "$RT$tf_d" ] || return 0
  tf_bad=$(find "$RT$tf_d" -mindepth 1 -maxdepth "$tf_n" \( -name '*[![:graph:]]*' -o -lname '*[![:print:]]*' \) -print -quit 2>/dev/null || true)
  if [ -n "$tf_bad" ]; then
    printf 'badname %s\n' "$tf_d"
    return 0
  fi
  find "$RT$tf_d" -mindepth 1 -maxdepth "$tf_n" "$@" -printf '%y\t%P\t%l\n' 2>/dev/null || printf 'badline find %s\n' "$tf_d"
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
  for is_f in "$RT"/etc/ataniq/launcher/instances/*.conf; do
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

# rec_pwhome prints whether the passwd home of each render account is / (root)
# or another folder (other). The home itself is never printed.
rec_pwhome() {
  [ -r "$RT/etc/passwd" ] || return 0
  awk -F: '
    NF == 7 && ($1 == "ataniq-render" || $1 == "ataniq-render-witness" || $1 == "ataniq-render-anchor-relay" || $1 == "ataniq-render-egress") { print "pwhome " $1 " " ($6 == "/" ? "root" : "other") }
  ' "$RT/etc/passwd"
}

# rec_pwclass prints the class of the password field of each ataniq* account:
# star, bang (!, !! or !*), empty, hash (anything else, a locked hash too), or
# missing (no shadow entry or no readable shadow). The field itself is never
# printed. This is the one place that reads /etc/shadow.
rec_pwclass() {
  [ -r "$RT/etc/passwd" ] || return 0
  rp_sh=$RT/etc/shadow
  rp_names=$(awk -F: 'NF == 7 && $1 ~ /^ataniq[!-~]*$/ { print $1 }' "$RT/etc/passwd")
  [ -n "$rp_names" ] || return 0
  printf '%s\n' "$rp_names" | while IFS= read -r rp_n; do
    if [ -r "$rp_sh" ]; then
      PW_N=$rp_n awk -F: '
        BEGIN { n = ENVIRON["PW_N"]; c = "missing" }
        $1 == n && !seen { seen = 1; p = $2; if (p == "*") c = "star"; else if (p == "!" || p == "!!" || p == "!*") c = "bang"; else if (p == "") c = "empty"; else c = "hash" }
        END { print "pwclass " n " " c }
      ' "$rp_sh"
    else
      printf 'pwclass %s missing\n' "$rp_n"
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

# rec_sub FILE WORD prints the records of /etc/subuid or /etc/subgid; an absent
# file has no range.
rec_sub() {
  [ -e "$RT$1" ] || return 0
  if ! [ -r "$RT$1" ]; then
    printf 'badline %s -\n' "$2"
    return 0
  fi
  W=$2 awk -F: '
    /^[ \t]*$/ || /^#/ { next }
    NF == 3 && $1 ~ /^[!-~]+$/ && $2 ~ /^[0-9]+$/ && $3 ~ /^[0-9]+$/ { print ENVIRON["W"] " " $1 ":" $2 ":" $3; next }
    { print "badline " ENVIRON["W"] " " NR }
  ' "$RT$1"
}

# rec_logindefs prints the first SYS_UID_MIN and SYS_UID_MAX of login.defs.
rec_logindefs() {
  [ -r "$RT/etc/login.defs" ] || return 0
  awk '
    $1 == "SYS_UID_MIN" && !a { a = 1; v = $2; gsub(/[^!-~]/, "?", v); print "logindefs SYS_UID_MIN " (v == "" ? "-" : v) }
    $1 == "SYS_UID_MAX" && !b { b = 1; v = $2; gsub(/[^!-~]/, "?", v); print "logindefs SYS_UID_MAX " (v == "" ? "-" : v) }
  ' "$RT/etc/login.defs"
}

rec_linger() {
  ent_names /var/lib/systemd/linger | while IFS= read -r rl_n; do
    case $rl_n in
      'badname '*) printf '%s\n' "$rl_n" ;;
      *) printf 'linger %s\n' "$rl_n" ;;
    esac
  done
}

# stat_one PATH prints the stat record of PATH (below RT), from one stat of it;
# a link is not followed.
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
    printf 'stat %s %s %s %s %s\n' "$so_k" "$so_u" "$so_g" "$so_m" "$1"
  elif [ -e "$RT$1" ] || [ -L "$RT$1" ]; then
    printf 'stat unreadable - - - %s\n' "$1"
  else
    printf 'stat missing - - - %s\n' "$1"
  fi
}

# paths_list prints the paths whose stat the judge reads, one a line (and a
# badname line for a folder it cannot list).
paths_list() {
  printf '%s\n' /usr/lib/ataniq /etc/ataniq /etc/ataniq/launcher /etc/ataniq/launcher/instances \
    /etc/ataniq/launcher/digests /etc/ataniq/desks /etc/ataniq/roster-anchor /etc/ataniq/ceilings \
    /etc/ataniq/roster-deny /var/lib/ataniq-launcher /run/ataniq-launcher \
    /var/lib/ataniq-render /var/lib/ataniq-render-witness \
    /run/ataniq-render /run/ataniq-render-witness /run/ataniq-render-operator \
    /etc/systemd/system/ataniqd-desk.socket /run/ataniq-home /run/ataniq-home/gate.sock \
    /run/ataniq-launcher-sock /run/ataniq-launcher-sock/broker.sock /run/ataniq
  tf_find /usr/lib/ataniq 8 | awk -F'\t' '/^badname / || /^badline / { print; next } { print "/usr/lib/ataniq/" $2 }'
  for pl_d in /etc/ataniq/launcher /etc/ataniq/launcher/instances; do
    ent_names "$pl_d" | awk -v d="$pl_d" '/^badname / { print; next } { print d "/" $0 }'
  done
  pl_i=$(inst_stem)
  if hex16 "$pl_i"; then
    pl_r=/run/ataniq/$pl_i
    printf '%s\n' "$pl_r" "$pl_r/holder" "$pl_r/hook" "$pl_r/desk" "$pl_r/desk/desk.sock" "$pl_r/admin.sock"
    ent_names "$pl_r/holder" | while IFS= read -r pl_e; do
      case $pl_e in
        'badname '*)
          printf '%s\n' "$pl_e"
          continue
          ;;
      esac
      printf '%s\n' "$pl_r/holder/$pl_e"
      if [ -d "$RT$pl_r/holder/$pl_e" ] && ! [ -L "$RT$pl_r/holder/$pl_e" ]; then
        ent_names "$pl_r/holder/$pl_e" | awk -v d="$pl_r/holder/$pl_e" '/^badname / { print; next } { print d "/" $0 }'
      fi
    done
    ent_names "$pl_r/hook" | awk -v d="$pl_r/hook" '/^badname / { print; next } { print d "/" $0 }'
  fi
}

# rec_stat prints the stat records of paths_list and of every ancestor.
rec_stat() {
  paths_list | awk '
    /^badname / || /^badline / { print; next }
    { n = split($0, a, "/"); acc = ""; print "/"; for (i = 2; i <= n; i++) { acc = acc "/" a[i]; print acc } }
  ' | sort -u | while IFS= read -r rs_p; do
    case $rs_p in
      'badname '* | 'badline '*) printf '%s\n' "$rs_p" ;;
      *) stat_one "$rs_p" ;;
    esac
  done
}

# rec_digests prints the SHA-256 of each regular file of /usr/lib/ataniq, at
# any depth.
rec_digests() {
  tf_find /usr/lib/ataniq 8 -type f | while IFS=$(printf '\t') read -r rd_t rd_p _; do
    case $rd_t in
      'badname '* | 'badline '*)
        printf '%s\n' "$rd_t"
        continue
        ;;
    esac
    if rd_h=$(sha256sum -- "$RT/usr/lib/ataniq/$rd_p" 2>/dev/null); then
      printf 'digest %s %s\n' "${rd_h%% *}" "$rd_p"
    else
      printf 'digest unreadable %s\n' "$rd_p"
    fi
  done
}

# rec_pinned prints each line of etc/ataniq/launcher/digests, which is in
# sha256sum form (64 hex digits, two blanks, a name), as a pinned record, and
# a pinbad record for a line that is not.
rec_pinned() {
  pn_f=$RT/etc/ataniq/launcher/digests
  [ -f "$pn_f" ] || return 0
  if ! [ -r "$pn_f" ]; then
    say "badline digests -"
    return 0
  fi
  awk '
    /^[ \t]*$/ { next }
    length($0) > 66 && substr($0, 65, 2) == "  " && substr($0, 1, 64) ~ /^[0-9a-f]+$/ && substr($0, 67) ~ /^[!-~]+$/ { print "pinned " substr($0, 1, 64) " " substr($0, 67); next }
    { print "pinbad " NR }
  ' "$pn_f"
}

# rec_instkey prints the authority and incarnation lines of the one instance
# file as they are (a value with a blank or a character that cannot be printed
# shows it as ?, an absent one as -).
rec_instkey() {
  ik_s=$(inst_stem)
  case $ik_s in
    none | many) return 0 ;;
  esac
  ik_f=$RT/etc/ataniq/launcher/instances/$ik_s.conf
  [ -f "$ik_f" ] || return 0
  if ! [ -r "$ik_f" ]; then
    say "badline instance -"
    return 0
  fi
  while IFS= read -r ik_l || [ -n "$ik_l" ]; do
    case $ik_l in
      authority | authority\ *) ik_k=authority ;;
      incarnation | incarnation\ *) ik_k=incarnation ;;
      *) continue ;;
    esac
    case $ik_l in
      *\ *) ik_v=$(shown "${ik_l#* }") ;;
      *) ik_v=- ;;
    esac
    [ -n "$ik_v" ] || ik_v=-
    printf 'instkey %s %s\n' "$ik_k" "$ik_v"
  done <"$ik_f"
}

# rec_units prints the unit records and the global drop-in records of the system
# unit search paths (see the listing's description). The unit records are the
# entries named ataniq* and the links to ataniq-m2- names, to two levels;
# socket.d directly in a search path when it is a link, which find does not
# follow; and each link directly in a search path whose name ends in .socket and
# whose target has ataniqd-desk.socket or ataniq-launcher.socket in it: that can
# be a second name (an alias) of the unit. The target is neither resolved nor
# opened. A link of that kind lower down (in a wants folder) is no alias and
# gives no record unless its name starts with ataniq or its target names
# ataniq-m2-, as before. The global drop-in records are the files and links under service.d
# (not in /run/systemd/transient), and the *.conf files and links, except a link
# to /dev/null, under the folder socket.d directly in a search path (also in
# /run/systemd/transient): systemd applies that folder to every socket unit,
# the desk socket and the launcher's included. A socket.d lower down is no
# drop-in folder and gives no record. A search path that is itself a link is
# searched through it, as systemd does: that is what the /. after it is for, and
# no record holds it. Two search paths that are one folder (a link) are read once.
# In /run/systemd/transient it leaves out the launcher's own units, regular files
# named exactly ataniq-m2-<32 hex>-holder.service or -workload.service.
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
    ru_t=0
    [ "$ru_d" != /run/systemd/transient ] || ru_t=1
    tf_find "$ru_d/." 2 \( -name 'ataniq*' -o \( -type l -lname '*ataniq-m2-*' \) -o \( -name socket.d -type l \) \
      -o \( -path '*/socket.d/*.conf' \( -type f -o -type l \) \) \
      -o \( -name '*.socket' -type l \( -lname '*ataniqd-desk.socket*' -o -lname '*ataniq-launcher.socket*' \) \) \) | RU_D=$ru_d RU_T=$ru_t awk -F'\t' '
      function own(r,   h) {
        if (substr(r, 1, 10) != "ataniq-m2-") return 0
        h = substr(r, 11, 32)
        if (length(h) != 32 || h !~ /^[0-9a-f]+$/) return 0
        return substr(r, 43) == "-holder.service" || substr(r, 43) == "-workload.service"
      }
      /^badname / || /^badline / { sub(/\/\.$/, ""); print; next }
      {
        k = $1
        if (k != "d" && k != "f" && k != "l" && k != "s") k = "o"
        # A *.conf file or link directly in the folder socket.d (not one to the null
        # device, which sets nothing) is a drop-in of every socket unit.
        if ($2 ~ /^socket\.d\/[^\/]*\.conf$/ && (k == "f" || k == "l") && !(k == "l" && $3 == "/dev/null")) print "globaldropin " ENVIRON["RU_D"] "/" $2
        b = $2; sub(/^.*\//, "", b)
        # What the search lists as before: an ataniq* name, or a link to an ataniq-m2- name.
        old = substr(b, 1, 6) == "ataniq" || (k == "l" && index($3, "ataniq-m2-") > 0)
        # A link of the search path whose name ends in .socket and whose target holds
        # one of the two unit names can be a second name of the unit; lower down
        # (a wants folder) it is none.
        alias = k == "l" && index($2, "/") == 0 && b ~ /\.socket$/ && (index($3, "ataniqd-desk.socket") > 0 || index($3, "ataniq-launcher.socket") > 0)
        if (!old && !alias && !($2 == "socket.d" && k == "l")) next
        if (ENVIRON["RU_T"] == "1" && k == "f" && index($2, "/") == 0 && own($2)) next
        if (k == "l") print "unit l " ENVIRON["RU_D"] "/" $2 " -> " $3
        else print "unit " k " " ENVIRON["RU_D"] "/" $2
      }
    '
    if [ "$ru_t" = 0 ]; then
      tf_find "$ru_d/." 2 -path '*/service.d/*' \( -type f -o -type l \) | RU_D=$ru_d awk -F'\t' '
        /^badname / || /^badline / { next }
        { print "globaldropin " ENVIRON["RU_D"] "/" $2 }
      '
    fi
  done
}

# rec_sockunit prints the [Socket] lines of the desk socket unit, read as systemd
# reads them: blanks at either end stripped, blank and # or ; lines skipped, a key
# a letter and then letters, digits, dashes and underscores. A line of that section
# that is not KEY=VALUE or ends in a backslash, and a section header that is not
# closed, is a badline. A unit that is a link is not read: rec_units lists the
# link. Nor is a unit below /etc/systemd or /etc/systemd/system when either is a
# link: the judge reports the folder. Nor is it when one of the two folders or the
# unit itself is not root's or can be written by its group or by others: the judge
# reports that and leaves the unit unjudged. Under --tree the files belong to the
# user of the test, so the owner is tested on a real host alone, the write bits in both.
rec_sockunit() {
  su_f=$RT/etc/systemd/system/ataniqd-desk.socket
  [ -f "$su_f" ] && ! [ -L "$su_f" ] || return 0
  ! [ -L "$RT/etc/systemd" ] && ! [ -L "$RT/etc/systemd/system" ] || return 0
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

# mentions FILE PATTERN prints 1 when the file holds PATTERN and 0 when it does
# not; it fails when grep cannot read the file.
mentions() {
  mn_rc=0
  grep -aq -e "$2" -- "$1" 2>/dev/null || mn_rc=$?
  case $mn_rc in
    0) say 1 ;;
    1) say 0 ;;
    *) return 1 ;;
  esac
}

# rec_polkit prints, for each polkit rule file, its SHA-256 and whether it
# mentions org.freedesktop.systemd1 and whether it mentions ataniq.
rec_polkit() {
  for rk_d in /etc/polkit-1/rules.d /usr/share/polkit-1/rules.d /usr/local/share/polkit-1/rules.d /etc/polkit-1/localauthority; do
    tf_find "$rk_d" 8 \( -type f -o -type l \) | while IFS=$(printf '\t') read -r rk_t rk_p _; do
      case $rk_t in
        'badname '* | 'badline '*)
          printf '%s\n' "$rk_t"
          continue
          ;;
      esac
      rk_f=$RT$rk_d/$rk_p
      if rk_h=$(sha256sum -- "$rk_f" 2>/dev/null) && rk_a=$(mentions "$rk_f" 'org\.freedesktop\.systemd1') && rk_b=$(mentions "$rk_f" ataniq); then
        printf 'polkit %s %s %s %s\n' "${rk_h%% *}" "$rk_a" "$rk_b" "$rk_d/$rk_p"
      else
        printf 'polkit unreadable 0 0 %s\n' "$rk_d/$rk_p"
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

# host_list prints the listing of the host below RT.
host_list() {
  rec_instance
  rec_passwd
  rec_pwclass
  rec_pwhome
  rec_group
  rec_sub /etc/subuid subuid
  rec_sub /etc/subgid subgid
  rec_logindefs
  rec_linger
  rec_stat
  rec_digests
  rec_pinned
  rec_instkey
  rec_units
  rec_sockunit
  rec_polkit
  rec_yama
}

# --- the judges -----------------------------------------------
#
# Each judge reads a listing and prints lines that start with finding: KIND:,
# stop: KIND:, note: or check:, then a record "#kind KIND" for each kind and
# "#tally FINDINGS STOPS".

# judge_syntax LISTING: every line is a record of a shape this check knows,
# the listing is not empty, and it has one instance and one yama record.
judge_syntax() {
  printf '%s\n' "$1" | awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function isnum(s) { return s ~ /^[0-9]+$/ }
    function hexn(s, n) { return length(s) == n && s ~ /^[0-9a-f]+$/ }
    function triple(s, f) { return split(s, f, ":") == 3 && f[1] != "" && isnum(f[2]) && isnum(f[3]) }
    /^[ \t]*$/ || /^# / || /^#$/ { next }
    {
      lines++
      w = $1
      ok = 0
      if (w == "instance") { ok = NF == 2 && $2 ~ /^[!-~]+$/; ninst++ }
      else if (w == "passwd") {
        ok = NF == 2 && split($2, f, ":") == 4 && f[1] != "" && isnum(f[2]) && isnum(f[3])
        if (ok && (f[1] in seenp)) { stop("DuplicateName", f[1] " is twice in /etc/passwd"); ok = 1 }
        if (ok) seenp[f[1]] = 1
      }
      else if (w == "pwclass") ok = NF == 3 && $3 ~ /^(star|bang|empty|hash|missing)$/
      else if (w == "pwhome") ok = NF == 3 && ($2 == "ataniq-render" || $2 == "ataniq-render-witness" || $2 == "ataniq-render-anchor-relay" || $2 == "ataniq-render-egress") && $3 ~ /^(root|other)$/
      else if (w == "group") {
        ok = NF == 2 && split($2, f, ":") == 3 && f[1] != "" && isnum(f[2])
        if (ok && (f[1] in seeng)) stop("DuplicateName", f[1] " is twice in /etc/group")
        if (ok) seeng[f[1]] = 1
      }
      else if (w == "subuid" || w == "subgid") ok = NF == 2 && triple($2, f)
      else if (w == "logindefs") ok = NF == 3 && ($2 == "SYS_UID_MIN" || $2 == "SYS_UID_MAX") && isnum($3)
      else if (w == "linger") ok = NF == 2
      else if (w == "stat") {
        if ($2 ~ /^(d|f|l|s|o)$/) ok = NF == 6 && isnum($3) && isnum($4) && $5 ~ /^[0-7]+$/ && length($5) <= 4 && $6 ~ /^\//
        else if ($2 == "missing" || $2 == "unreadable") ok = NF == 6 && $3 == "-" && $4 == "-" && $5 == "-" && $6 ~ /^\//
      }
      else if (w == "digest" || w == "pinned") ok = NF == 3 && (hexn($2, 64) || (w == "digest" && $2 == "unreadable"))
      else if (w == "pinbad") ok = NF == 2 && isnum($2)
      else if (w == "instkey") ok = NF == 3 && ($2 == "authority" || $2 == "incarnation")
      else if (w == "unit") {
        if ($2 == "l") ok = NF >= 5 && $4 == "->" && $3 ~ /^\//
        else ok = NF == 3 && $2 ~ /^(d|f|s|o)$/ && $3 ~ /^\//
      }
      else if (w == "globaldropin") ok = NF == 2 && $2 ~ /^\//
      else if (w == "sockunit") ok = NF >= 3
      else if (w == "polkit") ok = NF == 5 && (hexn($2, 64) || $2 == "unreadable") && $3 ~ /^[01]$/ && $4 ~ /^[01]$/ && $5 ~ /^\//
      else if (w == "yama") { ok = NF == 2 && ($2 == "missing" || isnum($2)); nyama++ }
      else if (w == "badname") ok = NF >= 2
      else if (w == "badline") ok = NF == 3
      if (!ok) stop("ListingLineUnparsed", "a listing line this check cannot read: " $0)
    }
    END {
      if (ninst != 1) stop("ListingRecordMissing", "the listing has " ninst + 0 " instance records, not one")
      if (nyama != 1) stop("ListingRecordMissing", "the listing has " nyama + 0 " yama records, not one")
      if (!nstop) print "check: " lines " records, every one of a shape this check knows"
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally 0 " nstop + 0
    }
  '
}

# judge_unseen LISTING: what the check could not read, list or parse.
judge_unseen() {
  printf '%s\n' "$1" | awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function src(w) {
      if (w == "digests") return "/etc/ataniq/launcher/digests"
      if (w == "instance") return "the instance file"
      if (w == "sockunit") return "/etc/systemd/system/ataniqd-desk.socket"
      return "/etc/" w
    }
    $1 == "badline" && $2 == "find" { stop("UnreadableInput", "the check could not list " $3) }
    $1 == "badline" && $2 != "find" { stop("UnreadableInput", "the check could not read or parse " src($2) ($3 == "-" ? "" : " (line " $3 ")")) }
    $1 == "badname" { p = $0; sub(/^badname /, "", p); stop("BadEntryName", "an entry whose name cannot be listed safely: " p) }
    $1 == "stat" && $2 == "unreadable" { stop("UnreadableInput", "the check could not read " $6) }
    $1 == "digest" && $2 == "unreadable" { stop("UnreadableInput", "the check could not read /usr/lib/ataniq/" $3) }
    $1 == "polkit" && $2 == "unreadable" { stop("UnreadableInput", "the check could not read the polkit file " $5) }
    END {
      if (!nstop) print "check: every path and file this check needs could be read and listed"
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally 0 " nstop + 0
    }
  '
}

# judge_accounts LISTING: the accounts and groups of N2 section 4.1.
judge_accounts() {
  printf '%s\n' "$1" | awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function finding(kind, msg) { print "finding: " kind ": " clean(msg); nfind++; kinds[kind] = 1 }
    function acclass(n) {
      if (n == "ataniq-home") return "home"
      if (n == "ataniqd") return "daemon"
      if (n == "ataniq-render" || n == "ataniq-render-witness" || n == "ataniq-render-anchor-relay" || n == "ataniq-render-egress") return "render"
      if (n ~ /^ataniq-h[0-9][0-9]$/) return "holder"
      if (n ~ /^ataniq-w[0-9][0-9]$/) return "workload"
      if (n ~ /^ataniq-desk-./) return "desk"
      if (n ~ /^ataniq/) return "unknown"
      return ""
    }
    function service(c) { return c == "home" || c == "daemon" || c == "render" || c == "holder" || c == "workload" }
    function gclass(g) {
      if (g == "ataniq-homegate") return "homegate"
      if (g == "ataniq-launch") return "launch"
      if (g == "ataniq-desk") return "desk"
      if (g == "wheel" || g == "sudo" || g == "admin") return "sudo"
      if (g == "ataniqd") return "daemon"
      if (g == "ataniq-home") return "home"
      if (g == "ataniq-render" || g == "ataniq-render-witness" || g == "ataniq-render-anchor-relay" || g == "ataniq-render-egress") return "render"
      if (g == "ataniq-render-gate") return "rendergate"
      if (g ~ /^ataniq-h[0-9][0-9]$/) return "holder"
      if (g ~ /^ataniq-w[0-9][0-9]$/) return "workload"
      if (g ~ /^ataniq-desk-./) return "deskown"
      if (g ~ /^ataniq/) return "other"
      return ""
    }
    # members G fills MM[1..NM] with the members of group G: its member list,
    # then every account whose primary group number is the group number.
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
    function allowed_shell(s) { return s == "/usr/sbin/nologin" || s == "/sbin/nologin" || s == "/usr/bin/nologin" || s == "/bin/false" || s == "/usr/bin/false" }
    BEGIN { smin = 101; smax = 999 }
    /^[ \t]*$/ || /^#/ { next }
    $1 == "passwd" { split($2, f, ":"); npw++; pname[npw] = f[1]; puid[f[1]] = f[2] + 0; pgid[f[1]] = f[3] + 0; pshell[f[1]] = f[4]; next }
    $1 == "pwclass" { pwc[$2] = $3; next }
    $1 == "pwhome" { phome[$2] = $3; next }
    $1 == "group" { split($2, f, ":"); ngr++; gname[ngr] = f[1]; ggid[f[1]] = f[2] + 0; gmem[f[1]] = f[3]; next }
    $1 == "subuid" { split($2, f, ":"); nsu++; su_lo[nsu] = f[2] + 0; su_hi[nsu] = f[2] + f[3] - 1; next }
    $1 == "subgid" { split($2, f, ":"); nsg++; sg_lo[nsg] = f[2] + 0; sg_hi[nsg] = f[2] + f[3] - 1; next }
    $1 == "logindefs" { if ($2 == "SYS_UID_MIN") smin = $3 + 0; else smax = $3 + 0; next }
    $1 == "linger" { lingered[$2] = 1; next }
    END {
      for (i = 1; i <= npw; i++) {
        n = pname[i]
        c = acclass(n)
        if (c == "unknown") finding("UnknownServiceAccount", n " is an account of the ataniq prefix that this layout does not have")
        if (c == "render" && phome[n] != "root") finding("BrokerFolderMode", n "\047s passwd home is not /, which the install sets")
        if (c == "holder") { nh++; holder[substr(n, 9, 2)] = n }
        if (c == "workload") { nw++; workload[substr(n, 9, 2)] = n }
        if (!service(c)) continue
        uid = puid[n]
        gid = pgid[n]
        for (j = 1; j <= npw; j++) {
          o = pname[j]
          if (j == i || puid[o] != uid) continue
          if (service(acclass(o)) && j < i) continue
          finding("DuplicateUID", n " has user number " uid ", which " o " has too")
        }
        if (uid >= 61184 && uid <= 65519) finding("UIDInDynamicRange", n " has user number " uid ", in the range of systemd dynamic users (61184 to 65519)")
        else if (uid == 0 || uid < smin || uid > smax) finding("UIDOutsideSystemRange", n " has user number " uid ", not in the system range " smin " to " smax)
        for (j = 1; j <= nsu; j++) if (uid >= su_lo[j] && uid <= su_hi[j]) finding("SubuidOverlap", n " has user number " uid ", inside the /etc/subuid range " su_lo[j] " to " su_hi[j])
        for (j = 1; j <= nsg; j++) if (gid >= sg_lo[j] && gid <= sg_hi[j]) finding("SubuidOverlap", n " has group number " gid ", inside the /etc/subgid range " sg_lo[j] " to " sg_hi[j])
        if (!allowed_shell(pshell[n])) finding("ServiceAccountHasShell", n " has the login shell " (pshell[n] == "" ? "(none set)" : pshell[n]))
        pc = (n in pwc) ? pwc[n] : "missing"
        if (pc != "star" && pc != "bang") finding("ServiceAccountHasPassword", n " has a password field of class " pc ", not * or !")
        if (n in lingered) finding("LingerOn", n " is set to linger")
        if (!(n in ggid) || ggid[n] != gid) finding("PrimaryGroupNotOwn", n "\047s primary group number " gid " is not the number of its own group " n)
      }
      nfixed = split("ataniq-home ataniqd ataniq-render ataniq-render-witness ataniq-render-anchor-relay ataniq-render-egress", fixed, " ")
      for (i = 1; i <= nfixed; i++) if (!(fixed[i] in puid)) finding("ServiceAccountMissing", "the account " fixed[i] " does not exist")
      for (i = 1; i <= npw; i++) {
        n = pname[i]
        c = acclass(n)
        nn = substr(n, 9, 2)
        if (c == "holder" && !(nn in workload)) finding("HolderWithoutWorkload", n " has no workload account ataniq-w" nn)
        if (c == "workload" && !(nn in holder)) finding("HolderWithoutWorkload", n " has no holder account ataniq-h" nn)
      }
      if (!nh && !nw) print "note: no project pair (an ataniq-hNN and an ataniq-wNN) yet: root adds one when a project is added"
      # Groups, by the group: who is in it.
      for (i = 1; i <= ngr; i++) {
        g = gname[i]
        gc = gclass(g)
        for (j = 1; j <= ngr; j++) {
          if (j == i || ggid[gname[j]] != ggid[g]) continue
          if (gc == "" || gc == "sudo") continue
          if (gclass(gname[j]) != "" && gclass(gname[j]) != "sudo" && gname[j] < g) continue
          finding("DuplicateGID", "the group " g " has group number " ggid[g] ", which the group " gname[j] " has too")
        }
        members(g)
        nm = NM
        for (j = 1; j <= nm; j++) mem[j] = MM[j]
        for (j = 1; j <= nm; j++) {
          m = mem[j]
          mc = acclass(m)
          if (gc == "homegate") { if (m != "ataniqd") finding("HomegateExtraMember", m " is in ataniq-homegate; only ataniqd may be") }
          else if (gc == "launch") { if (m != "ataniqd") finding("LaunchGroupExtraMember", m " is in ataniq-launch; only ataniqd may be") }
          else if (gc == "rendergate") finding("RenderGateExtraMember", m " is in ataniq-render-gate, which has no member until the owner decides who reaches the render broker\047s gate")
          else if (gc == "desk") { if (mc != "desk") finding("DaemonInDeskGroup", m " is in ataniq-desk, which only desk accounts may be in") }
          else if (gc == "deskown") {
            if (m == g) continue
            if (m == "ataniqd") finding("DaemonInDeskGroup", "ataniqd is in the group " g ", which belongs to the desk account of that name")
            else finding("ServiceGroupExtraMember", m " is in the group " g ", which belongs to the account of that name")
          }
          else if (gc == "sudo") { if (service(mc) || mc == "desk") finding("ServiceAccountInSudoGroup", m " is in the group " g) }
          else if (service(gc)) {
            if (m == g) continue
            if (m == "ataniqd" && (gc == "holder" || gc == "workload")) finding("DaemonInHolderGroup", "ataniqd is in the group " g)
            else if (mc == "holder" && (gc == "workload" || gc == "daemon")) finding("HolderInWorkloadGroup", m " is in the group " g)
            else finding("ServiceGroupExtraMember", m " is in the group " g ", which belongs to the account of that name")
          }
        }
        if (gc == "" || gc == "other") {
          n2 = split(gmem[g], a, ",")
          for (j = 1; j <= n2; j++) {
            mc = acclass(a[j])
            if (service(mc) || mc == "desk") finding("ServiceAccountExtraGroups", a[j] " is also in the group " g)
          }
        }
      }
      if ("ataniqd" in puid) {
        for (k = 1; k <= 2; k++) {
          g = (k == 1) ? "ataniq-homegate" : "ataniq-launch"
          if (!(g in ggid)) finding("DaemonGroupMissing", "the group " g " does not exist")
          else if (!ismember(g, "ataniqd")) finding("DaemonGroupMissing", "ataniqd is not in the group " g)
        }
      }
      if (!("ataniq-desk" in ggid)) finding("DeskGroupMissing", "the group ataniq-desk does not exist")
      if (!("ataniq-render-gate" in ggid)) finding("RenderGateGroupMissing", "the group ataniq-render-gate does not exist")
      if (!nfind) print "check: " nfixed " fixed service accounts and " nh " holder and " nw " workload accounts: unique numbers in the system range, outside the dynamic and subuid ranges, locked, no shell, not lingering; the shared groups hold only their members, and ataniq-render-gate none"
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally " nfind + 0 " 0"
    }
  '
}

# judge_paths LISTING: the trust root, the digests, the instance file, the
# daemon-only files, the runtime folders, the sockets and the launch folders
# (N2 sections 3.2, 3.5, 4.2 and 4.3).
judge_paths() {
  printf '%s\n' "$1" | J_REQ=$REQ awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function finding(kind, msg) { print "finding: " kind ": " clean(msg); nfind++; kinds[kind] = 1 }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function note(msg) { print "note: " clean(msg) }
    function section(msg) { sec_n = nfind + nstop; sec_msg = msg }
    function endsection() { if (nfind + nstop == sec_n) print "check: " sec_msg }
    function pad(m) { while (length(m) < 4) m = "0" m; return m }
    function dig(m, i) { return substr(pad(m), i, 1) + 0 }
    function wbit(d) { return d == 2 || d == 3 || d == 6 || d == 7 }
    function rbit(d) { return d == 4 || d == 5 || d == 6 || d == 7 }
    function gw(m) { return wbit(dig(m, 3)) }
    function ow(m) { return wbit(dig(m, 4)) }
    function orr(m) { return rbit(dig(m, 4)) }
    function suid(m) { return dig(m, 1) == 4 || dig(m, 1) == 5 || dig(m, 1) == 6 || dig(m, 1) == 7 }
    function sgid(m) { return dig(m, 1) == 2 || dig(m, 1) == 3 || dig(m, 1) == 6 || dig(m, 1) == 7 }
    function here(p) { return (p in sk) && sk[p] != "missing" && sk[p] != "unreadable" }
    function gone(p) { return (p in sk) && sk[p] == "missing" }
    function hexn(s, n) { return length(s) == n && s ~ /^[0-9a-f]+$/ }
    function kindname(k) { return k == "d" ? "a folder" : k == "f" ? "a regular file" : k == "l" ? "a link" : k == "s" ? "a socket" : "another kind of file" }
    function who(g) { return ((g + 0) in gnm) ? gnm[g + 0] " (" g ")" : "gid " g }
    function gidname(n) { return (n in ggid) ? ggid[n] : "" }
    # trustcheck P: the rules of the trust root for one path.
    function trustcheck(p,   k) {
      k = sk[p]
      if (k == "l") { finding("SymlinkedTrustRoot", p " is a link"); return }
      if (k != "d" && k != "f") { finding("WritableTrustRoot", p " is " kindname(k) ", not a regular file or a folder"); return }
      if ((p == "/usr/lib/ataniq" || p == "/etc/ataniq" || p == "/etc/ataniq/launcher" || p == "/etc/ataniq/launcher/instances") && k != "d") finding("WritableTrustRoot", p " is " kindname(k) ", not a folder")
      if (su[p] != 0 || sg[p] != 0) finding("WritableTrustRoot", p " is owned by uid " su[p] " and gid " sg[p] ", not by root:root")
      if (gw(sm[p]) || ow(sm[p])) finding("WritableTrustRoot", p " is writable by its group or by others (mode " sm[p] ")")
      if (k == "f" && (suid(sm[p]) || sgid(sm[p]))) finding("WritableTrustRoot", p " has a setuid or setgid bit (mode " sm[p] ")")
    }
    # exact P KIND UID GID MODE WHAT returns a reason, or nothing, why P is not
    # that kind, owner, group and mode; a gid of "" is not checked.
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
    # folder P KIND OWNER GROUP MODE WHAT: a mandatory folder.
    function folder(p, kind, u, g, m,   r) {
      if (gone(p)) { finding(kind, p " is missing"); return }
      if (!here(p)) return
      r = exact(p, "d", u, g, m)
      if (r != "") finding(kind, p " " r)
    }
    # socket P KIND OWNER GROUP MODE: a socket, checked when present.
    function socket(p, kind, u, g, m,   r) {
      if (gone(p)) {
        if (ENVIRON["J_REQ"] == "1") stop("AbsentSocketIsNoteUnlessRequired", p " is absent, and --require-sockets says the home and the daemon have started")
        else note(p " is not there yet: it appears when its server first starts")
        return
      }
      if (!here(p)) return
      r = exact(p, "s", u, g, m)
      if (r != "") finding(kind, p " " r)
    }
    # unitkey KEY WANT: every [Socket] line of the unit for KEY holds WANT, and there is one.
    function unitkey(key, want,   i, v, w) {
      if (!(key in nkv)) { finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket does not set " key "=" want); return }
      w = want
      if (key == "SocketMode") sub(/^0+/, "", w)
      for (i = 1; i <= nkv[key]; i++) {
        v = kv[key, i]
        if (key == "SocketMode") sub(/^0+/, "", v)
        if (v != w) finding("DeskSocketNotFromManager", "the unit ataniqd-desk.socket sets " key "=" kv[key, i] ", not " key "=" want)
      }
    }
    function stem(n) { return substr(n, 1, 10) == "ataniq-m2-" && hexn(substr(n, 11), 32) }
    /^[ \t]*$/ || /^#/ { next }
    $1 == "passwd" { split($2, f, ":"); puid[f[1]] = f[2] + 0; if (f[1] ~ /^ataniq-h[0-9][0-9]$/) { holderuid[f[2] + 0] = f[1] }; next }
    $1 == "group" { split($2, f, ":"); ggid[f[1]] = f[2] + 0; if (!((f[2] + 0) in gnm)) gnm[f[2] + 0] = f[1]; if (f[1] ~ /^ataniq-h[0-9][0-9]$/) holdergid[f[2] + 0] = f[1]; next }
    $1 == "stat" { np++; spath[np] = $6; sk[$6] = $2; if ($2 != "missing" && $2 != "unreadable") { su[$6] = $3 + 0; sg[$6] = $4 + 0; sm[$6] = $5 }; next }
    $1 == "digest" && $2 != "unreadable" { dg[$3] = $2; dn[++ndg] = $3; next }
    $1 == "pinned" { if (($3 in pin) && pin[$3] != $2 && !($3 in twice)) { twice[$3] = 1; tw[++ntw] = $3 }; if (!($3 in pin)) pn[++npn] = $3; pin[$3] = $2; next }
    $1 == "pinbad" { pinbad[++nbad] = $2; next }
    $1 == "instance" { inst = $2; next }
    $1 == "instkey" { if ($2 == "authority") { nauth++; authv = $3 } else { ninc++; incv = $3 }; next }
    $1 == "sockunit" { v = $0; sub(/^sockunit [^ ]+ /, "", v); nkv[$2]++; kv[$2, nkv[$2]] = v; next }
    END {
      # The trust root: /usr/lib/ataniq, and every folder above it.
      section("/usr/lib/ataniq, /etc/ataniq/launcher, their files and every folder above them are root\047s, not links, and not writable by group or others")
      for (i = 1; i <= 4; i++) {
        a = (i == 1) ? "/" : (i == 2) ? "/usr" : (i == 3) ? "/usr/lib" : "/etc"
        if (!here(a)) continue
        if (sk[a] == "l") finding("AncestorWritable", a " is a link")
        else if (sk[a] != "d") finding("AncestorWritable", a " is " kindname(sk[a]) ", not a folder")
        else {
          if (su[a] != 0) finding("AncestorWritable", a " is owned by uid " su[a] ", not by root")
          if (gw(sm[a]) || ow(sm[a])) finding("AncestorWritable", a " is writable by its group or by others (mode " sm[a] ")")
        }
      }
      for (i = 1; i <= np; i++) {
        p = spath[i]
        if (!here(p)) continue
        if (p == "/usr/lib/ataniq" || index(p, "/usr/lib/ataniq/") == 1 || p == "/etc/ataniq" || p == "/etc/ataniq/launcher" || index(p, "/etc/ataniq/launcher/") == 1) trustcheck(p)
      }
      for (i = 1; i <= 2; i++) {
        p = (i == 1) ? "/var/lib/ataniq-launcher" : "/run/ataniq-launcher"
        if (gone(p)) note(p " is absent: the launcher makes it when it first starts")
        else if (here(p)) {
          r = exact(p, "d", 0, "", "0700")
          if (r != "") finding("LauncherStateNotPrivate", p " " r)
        }
      }
      endsection()
      section("the render broker and witness each own their state folder with their own group and mode 0700")
      nr = split("ataniq-render ataniq-render-witness", render, " ")
      for (i = 1; i <= nr; i++) {
        n = render[i]
        p = "/var/lib/" n
        if (!(p in sk)) stop("ListingRecordMissing", "the listing has no stat record for " p)
        else folder(p, "BrokerFolderMode", ((n in puid) ? puid[n] : ""), gidname(n), "0700")
        # Without the account or its group the owner was not judged: no check line.
        if (here(p) && (n in puid) && (n in ggid)) nrok++
      }
      if (nrok == nr) endsection()
      # The render run folders, from the base tmpfiles.d file of the install.
      section("the render broker\047s run folders are root\047s: /run/ataniq-render with group ataniq-render-gate and /run/ataniq-render-witness with group ataniq-render, mode 0750, and /run/ataniq-render-operator root:root 0711")
      nrr = 0
      nrrok = 0
      for (i = 1; i <= 3; i++) {
        nrr++
        p = (i == 1) ? "/run/ataniq-render" : (i == 2) ? "/run/ataniq-render-witness" : "/run/ataniq-render-operator"
        rrg = (i == 1) ? "ataniq-render-gate" : (i == 2) ? "ataniq-render" : ""
        rrm = (i == 3) ? "0711" : "0750"
        rrgid = (rrg == "") ? 0 : gidname(rrg)
        if (!(p in sk)) stop("ListingRecordMissing", "the listing has no stat record for " p)
        else folder(p, "RenderRunFolderMode", 0, rrgid, rrm)
        # Without its group the folder\047s group was not judged: no check line.
        if (here(p) && rrgid != "") nrrok++
      }
      if (nrrok == nrr) endsection()
      # The digests of section 3.2.
      section("the seven pinned executables of /usr/lib/ataniq have the digests the digest file pins, and nothing else is there or pinned")
      nreq = split("ataniqd ataniq-home ataniq-launcher ataniq-holder ataniq-probe ataniq-hook ataniq-desk", req, " ")
      for (i = 1; i <= nreq; i++) {
        n = req[i]
        isreq[n] = 1
        if (!(n in dg)) finding("DigestMismatch", n " is not a regular file in /usr/lib/ataniq")
        else if (!(n in pin)) finding("DigestMismatch", n " has no pinned digest in /etc/ataniq/launcher/digests")
        else if (dg[n] != pin[n]) finding("DigestMismatch", n " has the digest " substr(dg[n], 1, 16) "..., the digest file pins " substr(pin[n], 1, 16) "...")
      }
      for (i = 1; i <= ndg; i++) { n = dn[i]; if (!(n in isreq) && !(n in pin)) finding("DigestMismatch", n " is a file in /usr/lib/ataniq with no pinned digest") }
      for (i = 1; i <= npn; i++) { n = pn[i]; if (!(n in isreq) && !(n in dg)) finding("DigestMismatch", "the digest file pins " n ", and there is no such file in /usr/lib/ataniq") }
      for (i = 1; i <= ntw; i++) finding("DigestMismatch", "the digest file pins " tw[i] " twice, with different digests")
      for (i = 1; i <= nbad; i++) finding("DigestMismatch", "line " pinbad[i] " of the digest file is not in sha256sum form (64 hex digits, two blanks, a name)")
      endsection()
      # The instance file of section 3.2.
      section("one instance file, named by its authority, with one authority and one incarnation")
      instok = 0
      if (inst == "many") stop("SecondInstanceStops", "there is more than one instance file in /etc/ataniq/launcher/instances: this check judges one instance (stage 1)")
      else if (inst == "none") finding("InstanceFileWithoutIncarnation", "there is no instance file in /etc/ataniq/launcher/instances")
      else {
        okauth = (nauth == 1 && hexn(authv, 64))
        if (nauth != 1) finding("InstanceFileWithoutIncarnation", "the instance file has " nauth + 0 " authority lines, not one")
        else if (!okauth) finding("InstanceFileWithoutIncarnation", "the authority of the instance file is not 64 lowercase hex digits")
        if (ninc != 1) finding("InstanceFileWithoutIncarnation", "the instance file has " ninc + 0 " incarnation lines, not one")
        else if (!hexn(incv, 32)) finding("InstanceFileWithoutIncarnation", "the incarnation of the instance file is not 32 lowercase hex digits")
        if (okauth && substr(authv, 1, 16) != inst) finding("InstanceFileWithoutIncarnation", "the instance file is named " inst ".conf, not by the first 16 hex digits of its authority, " substr(authv, 1, 16))
        else if (!okauth && !hexn(inst, 16)) finding("InstanceFileWithoutIncarnation", "the instance file is named " inst ".conf, which is not 16 lowercase hex digits")
        instok = hexn(inst, 16)
      }
      endsection()
      # The files only the daemon reads, section 4.3.
      section("the daemon-only files that exist are regular files of root, group ataniqd, mode 0640")
      dgid = gidname("ataniqd")
      for (i = 1; i <= 4; i++) {
        p = "/etc/ataniq/" ((i == 1) ? "desks" : (i == 2) ? "roster-anchor" : (i == 3) ? "ceilings" : "roster-deny")
        if (gone(p)) { note(p " is absent" ((i == 2) ? ": the anchor appears at the roster join, after S5" : "")); continue }
        if (!here(p)) continue
        if (sk[p] == "l") { finding("DaemonOnlyFileWorldReadable", p " is a link"); continue }
        if (sk[p] != "f") { finding("DaemonOnlyFileWorldReadable", p " is " kindname(sk[p]) ", not a regular file"); continue }
        if (su[p] != 0) finding("AnchorNotRoot", p " is owned by uid " su[p] ", not by root")
        if (dgid != "" && sg[p] != dgid) finding("DaemonOnlyFileWorldReadable", p " has the group " who(sg[p]) ", not ataniqd (" dgid ")")
        if (pad(sm[p]) != "0640") {
          xs = ""
          if (orr(sm[p])) xs = xs ", which others can read"
          if (gw(sm[p]) || ow(sm[p])) xs = xs ", which group or others can write"
          finding("DaemonOnlyFileWorldReadable", p " has mode " sm[p] xs ", not 0640")
        }
      }
      endsection()
      # The runtime folders and sockets, section 4.2.
      section("the runtime folders have the owners, groups and modes of section 4.2, and the sockets that exist have theirs")
      hu = ("ataniq-home" in puid) ? puid["ataniq-home"] : ""
      folder("/run/ataniq-home", "GateFolderNotSetgid", hu, gidname("ataniq-homegate"), "2750")
      folder("/run/ataniq-launcher-sock", "BrokerFolderMode", 0, gidname("ataniq-launch"), "0750")
      if (instok) {
        rd = "/run/ataniq/" inst
        folder("/run/ataniq", "RuntimeParentWritable", 0, 0, "0755")
        folder(rd, "RuntimeParentWritable", 0, 0, "0755")
        folder(rd "/holder", "RuntimeParentWritable", 0, 0, "0755")
        folder(rd "/hook", "RuntimeParentWritable", 0, 0, "0755")
        folder(rd "/desk", "DeskFolderMode", 0, gidname("ataniq-desk"), "0750")
      }
      socket("/run/ataniq-home/gate.sock", "GateSocketMode", "", gidname("ataniq-homegate"), "0660")
      socket("/run/ataniq-launcher-sock/broker.sock", "BrokerSocketMode", 0, gidname("ataniq-launch"), "0660")
      if (instok) {
        socket(rd "/admin.sock", "AdminSocketMode", 0, 0, "0600")
        socket(rd "/desk/desk.sock", "DeskSocketNotFromManager", 0, gidname("ataniq-desk"), "0660")
      }
      endsection()
      # The desk socket comes from the system manager, whether or not it exists yet.
      section("the unit ataniqd-desk.socket makes the desk socket: root, group ataniq-desk, mode 0660, the descriptor name ataniq-desk")
      u = "/etc/systemd/system/ataniqd-desk.socket"
      # The unit is read through /etc/systemd and /etc/systemd/system. When either is
      # a link, or belongs to another account or can be written by others, the unit
      # was read through a link or can be replaced after the check: it is not judged.
      fbad = nfind + nstop
      for (fd = 1; fd <= 2; fd++) {
        fq = (fd == 1) ? "/etc/systemd" : "/etc/systemd/system"
        if (!here(fq)) continue
        if (sk[fq] == "l") finding("DeskSocketNotFromManager", fq " is a link, and the check reads no unit through a link")
        else if (sk[fq] != "d") finding("DeskSocketNotFromManager", fq " is " kindname(sk[fq]) ", not a folder")
        else {
          if (su[fq] != 0) finding("DeskSocketNotFromManager", fq " is owned by uid " su[fq] ", not by root")
          if (gw(sm[fq]) || ow(sm[fq])) finding("DeskSocketNotFromManager", fq " is writable by its group or by others (mode " sm[fq] ")")
        }
      }
      if (nfind + nstop == fbad) {
        if (gone(u)) finding("DeskSocketNotFromManager", u " is missing")
        else if (here(u) && sk[u] == "l") finding("DeskSocketNotFromManager", u " is a link, and the check reads no unit through a link")
        else if (here(u) && sk[u] != "f") finding("DeskSocketNotFromManager", u " is " kindname(sk[u]) ", not a regular file")
        else if (here(u) && (su[u] != 0 || gw(sm[u]) || ow(sm[u]))) finding("DeskSocketNotFromManager", u " is not root-owned, or can be written by its group or by others (uid " su[u] ", mode " sm[u] ")")
        else if (here(u)) {
          if (instok) unitkey("ListenStream", "/run/ataniq/" inst "/desk/desk.sock")
          unitkey("SocketUser", "root")
          unitkey("SocketGroup", "ataniq-desk")
          unitkey("SocketMode", "0660")
          unitkey("FileDescriptorName", "ataniq-desk")
        }
      }
      endsection()
      # The launch folders, section 3.5.
      section("each launch folder is root\047s, its record, definition and peer files are root\047s and group-readable by a holder, and its socket and state folders are the holder\047s")
      if (instok) {
        hp = rd "/holder/"
        kp = rd "/hook/"
        for (i = 1; i <= np; i++) {
          p = spath[i]
          if (!here(p)) continue
          if (index(p, hp) == 1) {
            rest = substr(p, length(hp) + 1)
            if (index(rest, "/") == 0) {
              if (!stem(rest)) { finding("UnexpectedLaunchEntry", p " is not a launch folder (ataniq-m2- and 32 hex digits)"); continue }
              q = exact(p, "d", 0, 0, "0755")
              if (q != "") finding("LaunchFolderNotRootOwned", p " " q)
              if (!((p "/launch.record") in sk)) note(p " has no launch.record yet: the launch is not finished")
              if (!((p "/peer") in sk)) note(p " has no peer file yet: the launch is not finished")
            } else {
              n = substr(rest, index(rest, "/") + 1)
              if (index(n, "/") > 0) continue
              if (!stem(substr(rest, 1, index(rest, "/") - 1))) continue
              if (n == "launch.record" || n == "start.definition" || n == "peer") {
                q = exact(p, "f", 0, "", "0440")
                if (q == "" && !(sg[p] in holdergid)) q = "has the group " who(sg[p]) ", which is not a holder\047s group"
                if (q != "") finding("LaunchFolderNotRootOwned", p " " q)
              } else if (n == "ctl") {
                if (!here(p)) continue
                q = exact(p, "d", "", dgid, "2750")
                if (q == "" && !(su[p] in holderuid)) q = "is owned by uid " su[p] ", which is not a holder account"
                if (q != "") finding("LaunchFolderNotRootOwned", p " " q)
              } else if (n == "state") {
                hn = (su[p] in holderuid) ? holderuid[su[p]] : ""
                if (hn == "") q = "is owned by uid " su[p] ", which is not a holder account"
                else if (!(hn in ggid)) q = "belongs to " hn ", whose group does not exist"
                else q = exact(p, "d", "", ggid[hn], "0700")
                if (q != "") finding("LaunchFolderNotRootOwned", p " " q)
              } else finding("UnexpectedLaunchEntry", p " is not an entry of a launch folder (launch.record, start.definition, peer, ctl, state)")
            }
          } else if (index(p, kp) == 1) {
            rest = substr(p, length(kp) + 1)
            if (index(rest, "/") > 0) continue
            if (!stem(rest)) { finding("UnexpectedLaunchEntry", p " is not a launch folder (ataniq-m2- and 32 hex digits)"); continue }
            hn = (su[p] in holderuid) ? holderuid[su[p]] : ""
            wg = (hn != "") ? gidname("ataniq-w" substr(hn, 9, 2)) : ""
            if (hn == "") finding("LaunchFolderNotRootOwned", p " is owned by uid " su[p] ", which is not a holder account")
            else if (wg == "") finding("LaunchFolderNotRootOwned", p " belongs to " hn ", whose workload group ataniq-w" substr(hn, 9, 2) " does not exist")
            else {
              q = exact(p, "d", "", wg, "2750")
              if (q != "") finding("LaunchFolderNotRootOwned", p " " q)
            }
          }
        }
      }
      endsection()
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally " nfind + 0 " " nstop + 0
    }
  '
}

# judge_units LISTING: the unit files, drop-ins and aliases of the managed names,
# the polkit rules and Yama (N2 section 3.6 and N4 section 1.3).
judge_units() {
  printf '%s\n' "$1" | J_PR=$PR awk '
    function clean(s) { gsub(/[[:cntrl:]]/, "?", s); return s }
    function finding(kind, msg) { print "finding: " kind ": " clean(msg); nfind++; kinds[kind] = 1 }
    function stop(kind, msg) { print "stop: " kind ": " clean(msg); nstop++; kinds[kind] = 1 }
    function note(msg) { print "note: " clean(msg) }
    function section(msg) { sec_n = nfind + nstop; sec_msg = msg }
    function endsection() { if (nfind + nstop == sec_n) print "check: " sec_msg }
    function base(p) { sub(/^.*\//, "", p); return p }
    function ends(s, t) { return length(s) >= length(t) && substr(s, length(s) - length(t) + 1) == t }
    BEGIN { nans = split(ENVIRON["J_PR"], ans, "\n") }
    /^[ \t]*$/ || /^#/ { next }
    $1 == "unit" { nu++; ukind[nu] = $2; upath[nu] = $3; utarget[nu] = ""; if ($2 == "l") { t = $0; sub(/^unit l [^ ]+ -> /, "", t); utarget[nu] = t }; next }
    $1 == "globaldropin" { ndrop++; drop[ndrop] = $2; next }
    $1 == "polkit" { npk++; pk_sha[npk] = $2; pk_sys[npk] = $3; pk_at[npk] = $4; pk_path[npk] = $5; next }
    $1 == "yama" { yama = $2; next }
    END {
      section("no unit file, drop-in or alias named ataniq-m2- stands in a system unit search path, and no prefix drop-in")
      for (i = 1; i <= nu; i++) {
        b = base(upath[i])
        # The two socket units of the layout are read from /etc/systemd/system alone;
        # a drop-in folder, a link there, or a copy in a path systemd reads first
        # could change what they set, and nothing here reads it. systemd also reads
        # the drop-ins of the folder named for a prefix of a unit name (ataniqd-.socket.d
        # for the desk socket, ataniq-.socket.d for the launcher socket), and those of
        # socket.d, for every socket unit: a prefix folder is a finding even when it
        # is empty, and a socket.d that is a link holds what cannot be judged.
        if (b == "ataniqd-.socket.d" || b == "ataniq-.socket.d") { finding("DeskSocketNotFromManager", upath[i] " is a drop-in folder of every socket unit whose name starts with " substr(b, 1, length(b) - 9) ", which could change what the " (b == "ataniqd-.socket.d" ? "desk" : "launcher") " socket sets"); continue }
        if (b == "socket.d" && ukind[i] == "l") finding("DeskSocketNotFromManager", upath[i] " is a link, and the check reads nothing through a link: the drop-ins of every socket unit in it cannot be judged")
        # A link named *.socket directly in a search path (not in a wants folder)
        # whose target has one of the two unit names as one of its parts can be a
        # second name of the unit: systemd applies the drop-ins of that name to
        # the unit too. The alias is the finding, masked or not, with or without
        # a drop-in folder: the layout has no second name, and which link wins is
        # not worked out. The rules below still run.
        dir = upath[i]; sub(/\/[^\/]*$/, "", dir)
        if (ukind[i] == "l" && ends(b, ".socket") && !ends(dir, ".wants") && !ends(dir, ".requires") && !ends(dir, ".upholds")) {
          nm[1] = "ataniqd-desk.socket"; nm[2] = "ataniq-launcher.socket"
          for (j = 1; j <= 2; j++) if (b != nm[j] && index("/" utarget[i] "/", "/" nm[j] "/") > 0) finding("DeskSocketNotFromManager", upath[i] " is a second name (an alias) of " nm[j] ": systemd applies the drop-ins of that name to the unit too")
        }
        sb =ends(b, ".socket.d") ? substr(b, 1, length(b) - 2) : b
        if (sb == "ataniqd-desk.socket" || sb == "ataniq-launcher.socket") {
          dir = upath[i]; sub(/\/[^\/]*$/, "", dir)
          if (sb != b) finding("DeskSocketNotFromManager", upath[i] " is a drop-in folder of " sb ", which could change what the unit sets")
          else if (dir == "/etc/systemd/system.control" || dir == "/run/systemd/system.control" || dir == "/run/systemd/transient" || dir == "/run/systemd/generator.early" || (dir == "/etc/systemd/system" && ukind[i] == "l")) finding("DeskSocketNotFromManager", upath[i] " is a copy or a link of " sb " that systemd reads before /etc/systemd/system/" sb)
          continue
        }
        if (substr(b, 1, 7) == "ataniq-" && ends(b, "-.service.d")) finding("M2PrefixDropIn", upath[i] " is a prefix drop-in: it would add settings to every unit whose name starts with " substr(b, 1, length(b) - 10))
        else if (ukind[i] == "l") {
          if (substr(b, 1, 10) == "ataniq-m2-") finding("M2Alias", upath[i] " is a link named like a managed unit (to " utarget[i] ")")
          else if (index(utarget[i], "ataniq-m2-") > 0) finding("M2Alias", upath[i] " is a link to a managed unit name (" utarget[i] ")")
        }
        else if (substr(b, 1, 10) == "ataniq-m2-") finding("M2UnitFileOnDisk", upath[i] " is " (ukind[i] == "d" ? "a folder" : ukind[i] == "f" ? "a file" : "an entry") " named like a managed unit, in a unit search path")
      }
      # A drop-in of the folder socket.d applies to every socket unit, the desk
      # socket and the launcher socket among them; one of service.d is a note below.
      for (i = 1; i <= ndrop; i++) {
        dir = drop[i]; sub(/\/[^\/]*$/, "", dir)
        if (base(dir) == "socket.d") finding("DeskSocketNotFromManager", drop[i] " is a drop-in of every socket unit of the host, which could change what the desk and launcher sockets set")
      }
      endsection()
      for (i = 1; i <= ndrop; i++) {
        dir = drop[i]; sub(/\/[^\/]*$/, "", dir)
        if (base(dir) != "socket.d") note("a global drop-in applies to every service: " drop[i] " (the launcher\047s allow-list of drop-ins, N2 section 3.3, is for the launcher\047s own check)")
      }
      section("no polkit rule file grants manage-units to an Ataniq account, and every rule that mentions systemd1 was read")
      for (i = 1; i <= npk; i++) {
        if (pk_at[i] == "1") {
          if (pk_sys[i] == "1") finding("PolkitManageUnitsGrant", pk_path[i] " mentions org.freedesktop.systemd1 and ataniq: it may grant manage-units to a service or desk account")
          else finding("PolkitManageUnitsGrant", pk_path[i] " names an Ataniq account or group: a rule for it that grants any action grants manage-units too, without mentioning org.freedesktop.systemd1")
          continue
        }
        if (pk_sys[i] != "1") continue
        answered = 0
        for (j = 1; j <= nans; j++) if (ans[j] == pk_sha[i]) { answered = 1; used[ans[j]] = 1 }
        if (answered) note(pk_path[i] " (SHA-256 " pk_sha[i] ") mentions org.freedesktop.systemd1, names no Ataniq account, and you read it with --polkit-read")
        else stop("PolkitUnjudgedRuleStops", pk_path[i] " mentions org.freedesktop.systemd1 and names no Ataniq account: this check cannot judge JavaScript. Read the file (SHA-256 " pk_sha[i] "); if it grants nothing to a service or desk account, run --check again with --polkit-read " pk_sha[i])
      }
      for (j = 1; j <= nans; j++) if (ans[j] != "" && !(ans[j] in used)) note("--polkit-read " ans[j] " matches no polkit rule file that needs an answer")
      endsection()
      section("Yama ptrace_scope is " yama ", which is 2 or more: no unprivileged ptrace")
      if (yama == "missing") finding("YamaBelowTwo", "Yama is not in the kernel (no kernel.yama.ptrace_scope)")
      else if (yama + 0 < 2) finding("YamaBelowTwo", "kernel.yama.ptrace_scope is " yama ", below 2")
      endsection()
      print "#meta"
      for (k in kinds) print "#kind " k
      print "#tally " nfind + 0 " " nstop + 0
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
  # A build that lacks a judge says so before any verdict, so that a clean
  # result is never read as more than the judges it holds.
  rp_gap=
  for rp_j in accounts paths units; do
    command -v "judge_$rp_j" >/dev/null 2>&1 || rp_gap="$rp_gap $rp_j"
  done
  [ -z "$rp_gap" ] || say "unjudged: this build has no judge of:$rp_gap, so its clean result covers only what it judges"
  run_judge "shape of the listing" judge_syntax "$1"
  if [ "$rp_s" -eq 0 ]; then
    run_judge "what the check could not see" judge_unseen "$1"
    run_judge "accounts and groups (N2 section 4.1)" judge_accounts "$1"
    run_judge "files, folders and sockets (N2 sections 3.2, 3.5, 4.2 and 4.3)" judge_paths "$1"
    run_judge "units, polkit and Yama (N2 section 3.6, N4 section 1.3)" judge_units "$1"
  fi
  if [ "$rp_f" -gt 0 ] || [ "$rp_s" -gt 0 ]; then
    say "== by hand, for the owner"
    kind_steps "$rp_kinds"
  fi
  say "== summary"
  say "findings: $rp_f; stops: $rp_s"
  if [ "$rp_s" -gt 0 ]; then
    say "result: STOPPED: the check could not see everything, so it is not clean; fix what each stop says and run the check again"
    return 3
  elif [ "$rp_f" -gt 0 ]; then
    say "result: findings remain: fix them by hand, then run --check again"
    return 1
  fi
  say "result: clean: the service-user layout holds on this host, as far as this check looks"
  return 0
}

# --- --check ------------------------------------------------------------------------

check_main() {
  say "$ME --check: reads only; creates, changes and starts nothing"
  cm_l=$(host_list)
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

# fx_args TEXT sets REQ and PR from the words of a case's args.txt: only
# --require-sockets and --polkit-read HEX. It returns 1 on another word.
fx_args() {
  REQ=0
  PR=
  fa_prev=
  for fa_w in $1; do
    if [ "$fa_prev" = --polkit-read ]; then
      case $fa_w in
        *[!0-9a-f]*) return 1 ;;
      esac
      [ ${#fa_w} -eq 64 ] || return 1
      PR="$PR
$fa_w"
      fa_prev=
      continue
    fi
    case $fa_w in
      --require-sockets) REQ=1 ;;
      --polkit-read) fa_prev=$fa_w ;;
      *) return 1 ;;
    esac
  done
  [ -z "$fa_prev" ]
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
    if ! st_args=$(fx_file "$st_case" args.txt optional 2>&1); then
      say "self-test: FAIL $st_c: $st_args"
      st_fail=1
      continue
    fi
    if ! st_want=$(fx_file "$st_case" expected.txt 2>&1); then
      say "self-test: FAIL $st_c: $st_want"
      st_fail=1
      continue
    fi
    if ! st_got=$(
      fx_args "$st_args" || {
        printf '%s\n' "args.txt may hold only --require-sockets and --polkit-read SHA256"
        exit 1
      }
      fx_report "$st_case" 2>&1
    ); then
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
