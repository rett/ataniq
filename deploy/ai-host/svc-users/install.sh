#!/bin/sh
# install.sh: the owner's install of the managed layout of N2 sections 3 and 4,
# on an AI host with the release names, or on the scratch machine with the dev
# names. It reads the layout's names from a names file (deploy/ai-host/names/),
# never from code. This first part reads and checks the names files.
#
#   install.sh --self-test
#
#   --self-test  unprivileged only (it refuses root). It reads both names
#                files beside the kit and runs the names parser on each case
#                of install-self-test/names-bad/. It reads only the kit's own
#                files, in place, runs nothing on the host and writes nothing.
#
# The kit never starts, stops, restarts, enables, disables, masks or reloads a
# unit, and never runs systemctl, busctl, systemd-run, loginctl, sudo, su,
# runuser, ssh, kill, userdel, groupdel, usermod, passwd or any executable of
# the managed path.
#
# PATH is set to the system folders before the first external command. POSIX
# sh and awk, and GNU coreutils (stat -c); Linux only. Until the arguments are
# checked it runs no program.
#
# Exit status: 0 a self-test that passed; 1 a self-test that found a
# difference; 2 refused (bad arguments, root for --self-test).

# The first commands: from here on every program comes from the system folders.
# shellcheck disable=SC2016  # the awk programs are single-quoted on purpose
PATH=/usr/sbin:/usr/bin:/sbin:/bin
export PATH
set -eu
LC_ALL=C
export LC_ALL
umask 077
# No word of a value is ever a pattern: the names grammar keeps values free of
# blanks and glob characters, and globbing is on only where a folder is listed.
set -f

ME=install.sh
NL=$(printf '\n.')
NL=${NL%.}
CR=$(printf '\r')
TAB=$(printf '\t')

say() { printf '%s\n' "$*"; }
refuse() {
  printf '%s: refused: %s\n' "$ME" "$*" >&2
  exit 2
}
usage() {
  printf '%s\n' "usage: $ME --self-test" >&2
  exit 2
}

# my_uid prints the effective user number. It is the only place that calls id.
my_uid() { id -u; }

# --- arguments -----------------------------------------------------------------
# Every refusal here comes before anything is read or run.
MODE_ARG=
for _a in "$@"; do
  case $_a in
    --self-test) [ -z "$MODE_ARG" ] || usage ;;
    *) usage ;;
  esac
  MODE_ARG=$_a
done
[ -n "$MODE_ARG" ] || usage

# --- the names file --------------------------------------------------------------
# The closed list of keys, in the order of the names files:
# NAME:FIELD:KIND, where FIELD is the hostlayout field the value equals (- for
# a kit value, which the table does not hold) and KIND the grammar of the value.
KEYS=
key() { KEYS="$KEYS $1"; }
key MODE:Mode:mode
key LIB_DIR:LibDir:path
key CONFIG_DIR:ConfigDir:path
key MANAGED_CONFIG:ManagedConfig:path
key LAUNCHER_DIGESTS:LauncherDigests:path
key LAUNCHER_INSTANCES:LauncherInstances:path
key LAUNCHER_PROJECTS:LauncherProjects:path
key LAUNCHER_SOCK:LauncherSock:path
key HOME_GATE:HomeGate:path
key INSTANCE_RUN:InstanceRun:path
key DAEMON_EXE:DaemonExe:exe
key HOME_EXE:HomeExe:exe
key LAUNCHER_EXE:LauncherExe:exe
key HOLDER_EXE:HolderExe:exe
key PROBE_EXE:ProbeExe:exe
key HOOK_EXE:HookExe:exe
key DESK_EXE:DeskExe:exe
key DAEMON_USER:DaemonUser:account
key HOME_USER:HomeUser:account
key HOLDER_PREFIX:HolderUserPrefix:prefix
key WORKLOAD_PREFIX:WorkloadUserPrefix:prefix
key DESK_USER:DeskUser:account
key HOMEGATE_GROUP:HomeGateGroup:account
key LAUNCH_GROUP:LaunchGroup:account
key DESK_GROUP:DeskGroup:account
key SLICE_PREFIX:SlicePrefix:sliceprefix
key DAEMON_UNIT:DaemonUnit:service
key HOME_UNIT:HomeUnit:service
key LAUNCHER_UNIT:LauncherUnit:service
key LAUNCHER_SOCKET:LauncherSocket:socket
key DESK_SOCKET_UNIT:-:socket
key ADMIN_SOCKET_UNIT:-:socket
key DAEMON_STATE:-:path
key DAEMON_RUN:-:path
key HOME_CONFIG:-:path
key HOME_ROOT:-:path
key HOME_RECORDS:-:path

# An awk program is built one line at a time (a), so that no string of the
# script spans lines.
PROG=
a() { PROG=$PROG$1$NL; }

# prog_names: the names parser. Input: the file's bytes, already checked for a
# NUL, a CR, a tab and a missing last LF. Output: "ERR WHY" for the first break
# of the grammar, or one "NAME VALUE" line per key in the order of KEYS.
prog_names() {
  PROG=
  a 'BEGIN {'
  a '  nk = split(keys, kk, " ")'
  a '  for (i = 1; i <= nk; i++) {'
  a '    split(kk[i], p, ":")'
  a '    order[i] = p[1]'
  a '    want[p[1]] = (p[2] == "-") ? "kit" : "hostlayout " p[2]'
  a '    kind[p[1]] = p[3]'
  a '  }'
  a '}'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a 'function check(kd, v) {'
  a '  if (length(v) > 255) return "is longer than 255 bytes"'
  a '  if (v ~ /[^A-Za-z0-9!%+,.\/:@^_-]/) return "holds a refused character"'
  a '  if (kd == "mode") return (v == "release" || v == "devlaunch") ? "" : "is neither release nor devlaunch"'
  a '  if (kd == "path") {'
  a '    if (substr(v, 1, 1) != "/") return "is not an absolute path"'
  a '    if (v == "/") return "is the root folder"'
  a '    if (v ~ /\/\// || v ~ /\/\.\.?\// || v ~ /\/\.\.?$/ || v ~ /\/$/) return "is not a clean path"'
  a '    return ""'
  a '  }'
  a '  if (kd == "service" || kd == "socket") return (v ~ ("^[a-z][a-z0-9-]*\\." kd "$")) ? "" : "is not a unit name ending in ." kd'
  a '  if (v !~ /^[a-z][a-z0-9-]*$/) return "is not a name of lower-case letters, digits and -, starting with a letter"'
  a '  if (kd == "account" && length(v) > 32) return "is longer than 32 bytes"'
  a '  if ((kd == "prefix" || kd == "sliceprefix") && length(v) > 30) return "is longer than 30 bytes"'
  a '  if (kd == "sliceprefix" && v !~ /-$/) return "does not end in -"'
  a '  return ""'
  a '}'
  a '{'
  a '  if ($0 ~ /[^ -~]/) fail("line " NR ": a byte that is not printable ASCII")'
  a '  if ($0 == "" || substr($0, 1, 1) == "#") next'
  a '  nf = split($0, f, "[ ]")'
  a '  for (i = 1; i <= nf; i++) if (f[i] == "") fail("line " NR ": not NAME VALUE # SOURCE with single blanks")'
  a '  k = f[1]'
  a '  if (k !~ /^[A-Z][A-Z0-9_]*$/) fail("line " NR ": not NAME VALUE # SOURCE")'
  a '  if (!(k in want)) fail("line " NR ": unknown key " k)'
  a '  if (k in val) fail("line " NR ": key " k " appears twice")'
  a '  h = 0'
  a '  for (i = 2; i <= nf && h == 0; i++) if (f[i] == "#") h = i'
  a '  if (h == 0) fail("line " NR ": " k " has no # SOURCE")'
  a '  if (h == 2) fail("line " NR ": " k " has no value")'
  a '  if (h > 3) fail("line " NR ": the value of " k " holds a blank")'
  a '  src = ""'
  a '  for (i = h + 1; i <= nf; i++) src = src (i > h + 1 ? " " : "") f[i]'
  a '  if (src != "kit" && src !~ /^hostlayout [A-Za-z]+$/) fail("line " NR ": the source of " k " is neither kit nor hostlayout FIELD")'
  a '  if (src != want[k]) fail("line " NR ": the source of " k " is not " want[k])'
  a '  m = check(kind[k], f[2])'
  a '  if (m != "") fail("line " NR ": " k " " m)'
  a '  val[k] = f[2]'
  a '}'
  a 'END {'
  a '  if (bad) exit'
  a '  for (i = 1; i <= nk; i++) if (!(order[i] in val)) { print "ERR no entry for key " order[i]; exit }'
  a '  for (i = 1; i <= nk; i++) print order[i] " " val[order[i]]'
  a '}'
}

# rd FILE sets RB to the bytes of FILE. The shell drops a NUL byte, so the
# caller compares ${#RB} with the file's size. Call it with 2>/dev/null.
rd() {
  RB=$(cat -- "$1" && printf .) || return 1
  RB=${RB%.}
}

# read_text WHAT FILE MAX sets RB to the bytes of a text file of at most MAX
# bytes, or sets ERR and returns 1: a link, a file that is not regular, an
# empty file, a NUL, a CR and a last line without its LF are refused (the
# launcher refuses the same).
read_text() {
  ERR=
  if [ -L "$2" ]; then
    ERR="$1: is a link"
    return 1
  fi
  if [ ! -f "$2" ] || [ ! -r "$2" ]; then
    ERR="$1: missing, unreadable or not a regular file"
    return 1
  fi
  _sz=$(stat -c %s -- "$2" 2>/dev/null) || {
    ERR="$1: unreadable"
    return 1
  }
  if [ "$_sz" -gt "$3" ]; then
    ERR="$1: larger than $3 bytes"
    return 1
  fi
  rd "$2" 2>/dev/null || {
    ERR="$1: unreadable"
    return 1
  }
  _err=
  case $RB in
    *"$CR"*) _err='holds a CR' ;;
    "") _err='is empty' ;;
    *"$NL") ;;
    *) _err='the last line has no LF' ;;
  esac
  [ "${#RB}" -eq "$_sz" ] || _err='holds a NUL byte'
  if [ -n "$_err" ]; then
    ERR="$1: $_err"
    return 1
  fi
}

# load_names FILE reads and checks a names file and sets the N_ values. On a refusal it sets ERR and returns 1.
load_names() {
  read_text 'names file' "$1" 8192 || return 1
  case $RB in
    *"$TAB"*)
      ERR='names file: holds a tab'
      return 1
      ;;
  esac
  prog_names
  _out=$(printf '%s' "$RB" | awk -v keys="$KEYS" "$PROG") || {
    ERR='names file: the parser failed'
    return 1
  }
  case $_out in
    "ERR "*)
      ERR="names file: ${_out#ERR }"
      return 1
      ;;
  esac
  _ifs=$IFS
  IFS=$NL
  # shellcheck disable=SC2034  # a value no file of this part renders stays unread
  for _l in $_out; do
    _v=${_l#* }
    case ${_l%% *} in
      MODE) N_MODE=$_v ;;
      LIB_DIR) N_LIB_DIR=$_v ;;
      CONFIG_DIR) N_CONFIG_DIR=$_v ;;
      MANAGED_CONFIG) N_MANAGED_CONFIG=$_v ;;
      LAUNCHER_DIGESTS) N_LAUNCHER_DIGESTS=$_v ;;
      LAUNCHER_INSTANCES) N_LAUNCHER_INSTANCES=$_v ;;
      LAUNCHER_PROJECTS) N_LAUNCHER_PROJECTS=$_v ;;
      LAUNCHER_SOCK) N_LAUNCHER_SOCK=$_v ;;
      HOME_GATE) N_HOME_GATE=$_v ;;
      INSTANCE_RUN) N_INSTANCE_RUN=$_v ;;
      DAEMON_EXE) N_DAEMON_EXE=$_v ;;
      HOME_EXE) N_HOME_EXE=$_v ;;
      LAUNCHER_EXE) N_LAUNCHER_EXE=$_v ;;
      HOLDER_EXE) N_HOLDER_EXE=$_v ;;
      PROBE_EXE) N_PROBE_EXE=$_v ;;
      HOOK_EXE) N_HOOK_EXE=$_v ;;
      DESK_EXE) N_DESK_EXE=$_v ;;
      DAEMON_USER) N_DAEMON_USER=$_v ;;
      HOME_USER) N_HOME_USER=$_v ;;
      HOLDER_PREFIX) N_HOLDER_PREFIX=$_v ;;
      WORKLOAD_PREFIX) N_WORKLOAD_PREFIX=$_v ;;
      DESK_USER) N_DESK_USER=$_v ;;
      HOMEGATE_GROUP) N_HOMEGATE_GROUP=$_v ;;
      LAUNCH_GROUP) N_LAUNCH_GROUP=$_v ;;
      DESK_GROUP) N_DESK_GROUP=$_v ;;
      SLICE_PREFIX) N_SLICE_PREFIX=$_v ;;
      DAEMON_UNIT) N_DAEMON_UNIT=$_v ;;
      HOME_UNIT) N_HOME_UNIT=$_v ;;
      LAUNCHER_UNIT) N_LAUNCHER_UNIT=$_v ;;
      LAUNCHER_SOCKET) N_LAUNCHER_SOCKET=$_v ;;
      DESK_SOCKET_UNIT) N_DESK_SOCKET_UNIT=$_v ;;
      ADMIN_SOCKET_UNIT) N_ADMIN_SOCKET_UNIT=$_v ;;
      DAEMON_STATE) N_DAEMON_STATE=$_v ;;
      DAEMON_RUN) N_DAEMON_RUN=$_v ;;
      HOME_CONFIG) N_HOME_CONFIG=$_v ;;
      HOME_ROOT) N_HOME_ROOT=$_v ;;
      HOME_RECORDS) N_HOME_RECORDS=$_v ;;
    esac
  done
  IFS=$_ifs
  return 0
}

# --- the self-test -----------------------------------------------------------------
ST_N=0
ST_FAIL=0
st_ok() {
  ST_N=$((ST_N + 1))
  say "self-test: ok $*"
}
st_bad() {
  ST_N=$((ST_N + 1))
  ST_FAIL=$((ST_FAIL + 1))
  say "FAIL $*"
}

self_test() {
  case $0 in
    */*) KIT=${0%/*} ;;
    *) KIT=. ;;
  esac
  for _m in release dev; do
    if ! load_names "$KIT/../names/$_m.names"; then
      st_bad "$KIT/../names/$_m.names: $ERR"
      continue
    fi
    case $_m:$N_MODE in
      release:release | dev:devlaunch) st_ok "names $_m (MODE $N_MODE)" ;;
      *) st_bad "$KIT/../names/$_m.names: MODE is $N_MODE" ;;
    esac
  done
  set +f
  for _c in "$KIT"/install-self-test/names-bad/*; do
    set -f
    _x=$_c/expected.txt
    if [ -L "$_x" ] || [ ! -f "$_x" ]; then
      st_bad "$_x: missing, a link, or not a regular file"
      continue
    fi
    rd "$_x" 2>/dev/null || RB=
    _want=$RB
    if load_names "$_c/names"; then
      st_bad "$_c/names: the parser accepted it"
    elif [ "$_want" != "$ME: refused: $ERR$NL" ]; then
      st_bad "$_x: the refusal is: $ME: refused: $ERR"
    else
      st_ok "names-bad ${_c##*/}"
    fi
  done
  set -f
  if [ "$ST_FAIL" -ne 0 ]; then
    say "self-test: $ST_FAIL of $ST_N checks failed"
    exit 1
  fi
  say "self-test: ok, $ST_N checks; it read only the kit's own files, in place, ran nothing on the host and wrote nothing"
}

# --- the modes ---------------------------------------------------------------------

case $MODE_ARG in
  --self-test)
    [ "$(my_uid)" != 0 ] || refuse "--self-test runs unprivileged: run it as an ordinary user, never as root"
    self_test
    ;;
esac
