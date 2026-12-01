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
export L_LIB L_DESK_EXE L_CONFIG L_DESKS L_INSTANCES L_INSTANCE_RUN L_DESK_STATE L_DAEMON L_HOME
export L_HOLDER_PREFIX L_WORKLOAD_PREFIX L_DESK_OWNER L_DESK_GROUP L_HOMEGATE_GROUP L_LAUNCH_GROUP
export L_DESK_PREFIX L_DESK_CONF L_DEV_RUN_PREFIX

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
58|stop|InstanceUnknown|there is not exactly one instance file, so this check cannot name the desk socket'\''s path. Judge one instance at a time: put exactly one instance file in place, as the install says.
59|stop|UnreadableInput|the check could not read or list a path or a file it needs, or could not read the password class of a desk account. Run it as root, and fix the path or the file it names.
60|stop|UnparsedLine|a line of the listing, or of a file this check reads, has a shape this check does not know, or a name is twice in a file of accounts, so it could not read the host whole. Read what it names, and run the check again from a copy of this script that you have compared with the reviewed hash.'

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

# desk_accounts prints "ok NAME UID HOME" for each desk account of /etc/passwd
# (a name that starts with the desk prefix, or that a line of the desk map
# names), and "bad NAME" for one whose name or home cannot be used as a path.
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
    NF == 7 && $1 ~ /^[!-~]+$/ && ($1 in named || index($1, prefix) == 1) {
      if ($1 ~ /^[a-z_][a-z0-9_-]*$/ && length($1) <= 32 && $3 ~ /^[0-9]+$/ && $6 ~ /^(\/[A-Za-z0-9_@+.-]+)+$/ && ("/" $6 "/") !~ /\/\.\.?\//) print "ok " $1 " " $3 " " $6
      else { s = $1; gsub(/[^!-~]/, "?", s); print "bad " s }
    }
  ' "$da_p"
}

# rec_deskhome prints the home folder of each desk account.
rec_deskhome() {
  desk_accounts | while IFS=' ' read -r dh_k dh_n _ dh_h; do
    case $dh_k in
      ok) printf 'deskhome %s %s\n' "$dh_n" "$dh_h" ;;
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

# host_list prints the listing of the host below RT. A collector that fails
# says so in the listing, so that the check stops instead of judging less.
host_list() {
  for hl_f in rec_instance rec_passwd rec_deskhome rec_pwclass rec_group; do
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
BEGIN {
  LIBD = ENVIRON["L_LIB"]; DESKBIN = ENVIRON["L_LIB"] "/" ENVIRON["L_DESK_EXE"]
  DAEMON = ENVIRON["L_DAEMON"]; HOMEU = ENVIRON["L_HOME"]; HPFX = ENVIRON["L_HOLDER_PREFIX"]; WPFX = ENVIRON["L_WORKLOAD_PREFIX"]
  OWNER = ENVIRON["L_DESK_OWNER"]; DESKG = ENVIRON["L_DESK_GROUP"]; HOMEGATEG = ENVIRON["L_HOMEGATE_GROUP"]; LAUNCHG = ENVIRON["L_LAUNCH_GROUP"]
  DPFX = ENVIRON["L_DESK_PREFIX"]
}
/^[ \t]*$/ || /^#/ { next }
$1 == "instance" { inst = $2 }
$1 == "passwd" { split($2, f, ":"); npw++; pname[npw] = f[1]; puid[f[1]] = f[2] + 0; pgid[f[1]] = f[3] + 0; pshell[f[1]] = f[4] }
$1 == "deskhome" { dhome[$2] = $3 }
$1 == "pwclass" { pwc[$2] = $3 }
$1 == "sshd" && $3 == "usepam" { usepam[$2] = $4 }
$1 == "group" { split($2, f, ":"); ngr++; gname[ngr] = f[1]; ggid[f[1]] = f[2] + 0; gmem[f[1]] = f[3] }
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
      n = split("forcecommand authenticationmethods pubkeyauthoptions pubkeyacceptedalgorithms authorizedkeyscommand authorizedkeyscommanduser authorizedprincipalsfile authorizedprincipalscommand trustedusercakeys acceptenv permituserenvironment strictmodes maxsessions disableforwarding clientaliveinterval clientalivecountmax usepam authorizedkeysfile permittunnel permituserrc", ks, " ")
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
      else if (w == "deskhome") ok = NF == 3 && $3 ~ /^\//
      else if (w == "pwclass") ok = NF == 3 && $3 ~ /^(star|bang|empty|hash|missing|unreadable)$/
      else if (w == "group") {
        ok = NF == 2 && split($2, f, ":") == 3 && f[1] != "" && isnum(f[2])
        if (ok && (f[1] in seeng)) stop("UnparsedLine", f[1] " is twice in /etc/group")
        if (ok) seeng[f[1]] = 1
      }
      else if (w == "sshd") ok = ($3 == "unavailable" && NF == 3) || (NF >= 4 && ($3 in sshdkey))
      else if (w == "badname") ok = NF >= 2
      else if (w == "badline") ok = NF == 3
      if (!ok) stop("UnparsedLine", "a listing line this check cannot read: " $0)
    }
    END {
      if (ninst != 1) stop("UnparsedLine", "the listing has " ninst + 0 " instance records, not one")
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
    $1 == "badline" { stop("UnreadableInput", "the check could not read or parse " $2 ($3 == "-" ? "" : " (line " $3 ")")) }
    $1 == "badname" { p = $0; sub(/^badname /, "", p); stop("UnreadableInput", "an entry whose name cannot be listed safely: " p) }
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
      nd = 0
      for (i = 1; i <= npw; i++) if (acclass(pname[i]) == "desk") dk[++nd] = pname[i]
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
