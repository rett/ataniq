#!/bin/sh
# install.sh: the owner's install of the managed layout of N2 sections 3 and 4,
# on an AI host with the release names, or on the scratch machine with the dev
# names. It reads the layout's names from a names file (deploy/ai-host/names/),
# never from code, and renders the layout's files from them: the units, the
# tmpfiles.d files and the sysctl.d file.
#
#   install.sh --self-test
#
#   --self-test  unprivileged only (it refuses root). For both names files
#                beside the kit, it renders every file for the sample instance
#                and compares each with its golden copy in
#                install-self-test/golden/, and runs the names parser on each
#                case of install-self-test/names-bad/. It reads only the kit's
#                own files, in place, runs nothing on the host and writes
#                nothing.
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

# The descriptor names the binaries take from the system manager, and the
# launcher's socket file name (a test holds them equal to the Go constants).
FD_BROKER=ataniq-broker
FD_DESK=ataniq-desk
FD_ADMIN=ataniq-admin
BROKER_SOCK=broker.sock

# The system's own folders of units, tmpfiles.d and sysctl.d files.
UNIT_DIR=/etc/systemd/system
TMPFILES_DIR=/etc/tmpfiles.d
SYSCTL_DIR=/etc/sysctl.d
# The instance the self-test renders.
SAMPLE_INST=0123456789abcdef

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

# load_names FILE reads and checks a names file and sets the N_ values and the
# names derived from them. On a refusal it sets ERR and returns 1.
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
  # The names derived from the file, never keys of it.
  STEM=${N_SLICE_PREFIX%-}
  TOP_SLICE=$STEM.slice
  BROKER_PATH=$N_LAUNCHER_SOCK/$BROKER_SOCK
  TMPFILES_BASE=$TMPFILES_DIR/$STEM.conf
  SYSCTL_FILE=$SYSCTL_DIR/60-$STEM-yama.conf
  LAUNCHER_CONFIG=$(dir_of "$N_LAUNCHER_DIGESTS")
  HOME_CONFIG_DIR=$(dir_of "$N_HOME_CONFIG")
  PROJECTS_DIR=$(dir_of "$N_LAUNCHER_PROJECTS")
  for _d in "$LAUNCHER_CONFIG" "$HOME_CONFIG_DIR" "$PROJECTS_DIR"; do
    if [ "$_d" = / ]; then
      ERR='names file: a file of the layout lies in the root folder'
      return 1
    fi
  done
  return 0
}

# dir_of PATH prints the folder of a path ("." for a bare name).
dir_of() {
  case $1 in
    */*)
      _p=${1%/*}
      printf '%s\n' "${_p:-/}"
      ;;
    *) printf '.\n' ;;
  esac
}

# set_instance INST16 sets the names that depend on the instance.
set_instance() {
  INST=$1
  INST_SLICE=$N_SLICE_PREFIX$INST.slice
  INST_RUN=$N_INSTANCE_RUN/$INST
  DESK_PATH=$INST_RUN/desk/desk.sock
  ADMIN_PATH=$INST_RUN/admin.sock
  TMPFILES_INST=$TMPFILES_DIR/$N_SLICE_PREFIX$INST.conf
}

# --- the rendered files --------------------------------------------------------
# Each r_ function sets T to the text of one file. The text is built one line
# at a time (tx), so that no string of the script spans lines.
T=
tx() { T=$T$1$NL; }

r_top_slice() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq managed leads'
  tx ''
  tx '[Slice]'
}

r_inst_slice() {
  T=
  tx '[Unit]'
  tx "Description=Ataniq managed leads of instance $INST"
  tx ''
  tx '[Slice]'
}

r_home() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq home, managed serving'
  tx 'Wants=network-online.target'
  tx 'After=network-online.target'
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_HOME_USER"
  tx "Group=$N_HOME_USER"
  tx "ExecStart=$N_LIB_DIR/$N_HOME_EXE serve --managed --config $N_HOME_CONFIG"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx 'TimeoutStopSec=30'
  tx ''
  tx '[Install]'
  tx 'WantedBy=multi-user.target'
}

r_launcher_socket() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq root launcher, broker socket'
  tx ''
  tx '[Socket]'
  tx "ListenStream=$BROKER_PATH"
  tx 'SocketUser=root'
  tx "SocketGroup=$N_LAUNCH_GROUP"
  tx 'SocketMode=0660'
  tx "FileDescriptorName=$FD_BROKER"
  tx 'Accept=no'
  tx "Service=$N_LAUNCHER_UNIT"
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}

r_launcher() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq root launcher'
  tx "Requires=$N_LAUNCHER_SOCKET"
  tx "After=$N_LAUNCHER_SOCKET"
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "ExecStart=$N_LIB_DIR/$N_LAUNCHER_EXE serve"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
}

# r_inst_socket WHAT PATH GROUP MODE NAME: a socket unit of the instance that
# activates the daemon.
r_inst_socket() {
  T=
  tx '[Unit]'
  tx "Description=Ataniq $1 of instance $INST"
  tx ''
  tx '[Socket]'
  tx "ListenStream=$2"
  tx 'SocketUser=root'
  tx "SocketGroup=$3"
  tx "SocketMode=$4"
  tx "FileDescriptorName=$5"
  tx 'Accept=no'
  tx "Service=$N_DAEMON_UNIT"
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}
r_desk_socket() { r_inst_socket 'desk socket' "$DESK_PATH" "$N_DESK_GROUP" 0660 "$FD_DESK"; }
r_admin_socket() { r_inst_socket 'root admin socket' "$ADMIN_PATH" root 0600 "$FD_ADMIN"; }

r_daemon() {
  T=
  tx '[Unit]'
  tx "Description=Ataniq daemon, managed run of instance $INST"
  tx "Requires=$N_DESK_SOCKET_UNIT $N_ADMIN_SOCKET_UNIT"
  tx "After=$N_DESK_SOCKET_UNIT $N_ADMIN_SOCKET_UNIT $N_LAUNCHER_SOCKET $N_HOME_UNIT network-online.target"
  tx 'Wants=network-online.target'
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_DAEMON_USER"
  tx "Group=$N_DAEMON_USER"
  tx "Sockets=$N_DESK_SOCKET_UNIT $N_ADMIN_SOCKET_UNIT"
  tx "ExecStart=$N_LIB_DIR/$N_DAEMON_EXE run --managed $N_MANAGED_CONFIG"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx ''
  tx '[Install]'
  tx 'WantedBy=multi-user.target'
}

r_tmpfiles_base() {
  T=
  tx '# Ataniq managed layout: run folders (install.sh, phase base)'
  tx "d $N_HOME_GATE 2750 $N_HOME_USER $N_HOMEGATE_GROUP -"
  tx "d $N_LAUNCHER_SOCK 0750 root $N_LAUNCH_GROUP -"
  tx "d $N_INSTANCE_RUN 0755 root root -"
  tx "d $N_DAEMON_RUN 0700 $N_DAEMON_USER $N_DAEMON_USER -"
}

r_tmpfiles_inst() {
  T=
  tx "# Ataniq managed layout: run folders of instance $INST (install.sh, phase instance)"
  tx "d $INST_RUN 0755 root root -"
  tx "d $INST_RUN/holder 0755 root root -"
  tx "d $INST_RUN/hook 0755 root root -"
  tx "d $INST_RUN/desk 0750 root $N_DESK_GROUP -"
}

r_sysctl() {
  T=
  tx '# Ataniq managed layout: Yama ptrace scope 2 (N4 1.3)'
  tx 'kernel.yama.ptrace_scope = 2'
}

# text_for ID sets T to the text of the file step ID: the one place that maps a
# step to its text, for the plan and for the apply.
text_for() {
  case $1 in
    base.file.tmpfiles) r_tmpfiles_base ;;
    base.file.sysctl) r_sysctl ;;
    base.unit.top-slice) r_top_slice ;;
    base.unit.home) r_home ;;
    base.unit.launcher-socket) r_launcher_socket ;;
    base.unit.launcher) r_launcher ;;
    instance.file.tmpfiles) r_tmpfiles_inst ;;
    instance.unit.slice) r_inst_slice ;;
    instance.unit.desk-socket) r_desk_socket ;;
    instance.unit.admin-socket) r_admin_socket ;;
    instance.unit.daemon) r_daemon ;;
    *) refuse "no text for the step $1" ;;
  esac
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

# st_cmp MODE ID PATH compares the text of the file step ID with the golden
# file of the mode.
st_cmp() {
  text_for "$2"
  EXPECT=$EXPECT$1$3$NL
  _g=$GOLDEN/$1$3
  if [ -L "$_g" ] || [ ! -f "$_g" ]; then
    st_bad "$_g: missing, a link, or not a regular file"
    return 0
  fi
  _sz=$(stat -c %s -- "$_g")
  rd "$_g" 2>/dev/null || RB=
  if [ "${#RB}" -ne "$_sz" ] || [ "$RB" != "$T" ]; then
    st_bad "$_g: differs from the file the kit renders"
  else
    st_ok "golden $1$3"
  fi
}

# st_walk DIR REL fails each entry of the golden folder that the kit does not
# render, and each link.
st_walk() {
  set +f
  for _e in "$1"/* "$1"/.[!.]* "$1"/..?*; do
    set -f
    [ -e "$_e" ] || [ -L "$_e" ] || continue
    _r=${2:+$2/}${_e##*/}
    if [ -L "$_e" ]; then
      st_bad "$_e: a link in the golden folder"
    elif [ -d "$_e" ]; then
      st_walk "$_e" "$_r"
    else
      case $NL$EXPECT in
        *"$NL$_r$NL"*) ;;
        *) st_bad "$_e: a file the kit does not render" ;;
      esac
    fi
  done
  set -f
}

self_test() {
  case $0 in
    */*) KIT=${0%/*} ;;
    *) KIT=. ;;
  esac
  GOLDEN=$KIT/install-self-test/golden
  EXPECT=
  for _m in release dev; do
    if ! load_names "$KIT/../names/$_m.names"; then
      st_bad "$KIT/../names/$_m.names: $ERR"
      continue
    fi
    case $_m:$N_MODE in
      release:release | dev:devlaunch) st_ok "names $_m (MODE $N_MODE)" ;;
      *) st_bad "$KIT/../names/$_m.names: MODE is $N_MODE" ;;
    esac
    set_instance "$SAMPLE_INST"
    st_cmp "$_m" base.unit.top-slice "$UNIT_DIR/$TOP_SLICE"
    st_cmp "$_m" base.unit.home "$UNIT_DIR/$N_HOME_UNIT"
    st_cmp "$_m" base.unit.launcher-socket "$UNIT_DIR/$N_LAUNCHER_SOCKET"
    st_cmp "$_m" base.unit.launcher "$UNIT_DIR/$N_LAUNCHER_UNIT"
    st_cmp "$_m" instance.unit.slice "$UNIT_DIR/$INST_SLICE"
    st_cmp "$_m" instance.unit.desk-socket "$UNIT_DIR/$N_DESK_SOCKET_UNIT"
    st_cmp "$_m" instance.unit.admin-socket "$UNIT_DIR/$N_ADMIN_SOCKET_UNIT"
    st_cmp "$_m" instance.unit.daemon "$UNIT_DIR/$N_DAEMON_UNIT"
    st_cmp "$_m" base.file.tmpfiles "$TMPFILES_BASE"
    st_cmp "$_m" instance.file.tmpfiles "$TMPFILES_INST"
    st_cmp "$_m" base.file.sysctl "$SYSCTL_FILE"
  done
  st_walk "$GOLDEN" ''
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
