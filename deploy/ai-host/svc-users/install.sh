#!/bin/sh
# install.sh: the owner's install of the managed layout of N2 sections 3 and 4,
# on an AI host with the release names, or on the scratch machine with the dev
# names. It reads the layout's names from a names file (deploy/ai-host/names/),
# never from code, and prints a plan: every step with its exact command and the
# whole text of every file it would write. INSTALL.md is the owner's guide.
#
#   install.sh --self-test
#   install.sh --dry|--run --names FILE --phase base
#   install.sh --dry|--run --names FILE --phase project --number NN
#   install.sh --dry|--run --names FILE --phase instance --instance INST16
#   install.sh --dry|--run --names FILE --phase files --instance INST16
#              [--instance-file FILE] [--projects-file FILE]
#   install.sh --dry|--run --names FILE --phase trust --release DIR
#   (--run also takes --confirm SHA256, the digest of the plan it printed)
#
#   --self-test  unprivileged only (it refuses root). For both names files
#                beside the kit, it renders every file of every phase for the
#                sample instance and compares each with its golden copy in
#                install-self-test/golden/, runs the names parser on each case
#                of install-self-test/names-bad/, judges each account case of
#                install-self-test/accounts/ and each folder-chain case of
#                install-self-test/chains/, builds the plan of each phase
#                and compares the render broker's group, account, folder and
#                unit steps of the base plan with
#                install-self-test/render-plan/. It reads only the kit's own
#                files, in place, runs nothing on the host and writes nothing.
#   --dry        any user. Prints the plan of one phase and its SHA-256. It
#                reads only the names file, the files named on its command
#                line and whether the login shells it chooses from exist, and
#                changes nothing.
#   --run        root only: the owner's, or the lead's on the scratch machine
#                with the dev names. Checks that this script, the names
#                file and every other input are root's own files, checks the
#                host, and prints the plan with the state of each step (do or
#                already). Without --confirm it changes nothing. With --confirm
#                equal to the digest of the plan it rebuilds, it applies the do
#                steps in order.
#
# The kit never starts, stops, restarts, enables, disables, masks or reloads a
# unit, and never runs systemctl, busctl, systemd-run, loginctl, sudo, su,
# runuser, ssh, kill, userdel, groupdel, usermod, passwd or any executable of
# the managed path. It prints the owner's next steps, never runs them. It
# deletes nothing but its own temporary folder.
#
# PATH is set to the system folders before the first external command. POSIX
# sh and awk, and GNU coreutils (stat -c, sha256sum, install, mktemp); Linux
# only. Until the arguments are checked it runs no program.
#
# Exit status: 0 done (a plan printed, a plan applied, or a self-test that
# passed); 1 a self-test that found a difference, or a step that failed during
# the apply (the steps applied before it are named); 2 refused, nothing changed
# (bad arguments, the wrong user, an untrusted input, a host rule, a step whose
# target exists in another form, a plan that changed since it was read);
# 3 --run without --confirm: the plan was printed and nothing changed.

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
# The render broker's, its operator socket's and its witness's descriptor names
# and socket file names (a test holds the broker's equal to the Go constants).
FD_RENDER=ataniq-render
FD_RENDER_OPERATOR=ataniq-render-operator
FD_RENDER_WITNESS=ataniq-render-witness
RENDER_SOCK=render.sock
RENDER_OPERATOR_SOCK=operator.sock
RENDER_WITNESS_SOCK=witness.sock
# The egress proxy's descriptor name and its port on the host's loopback (a
# test holds both equal to the Go constants).
FD_EGRESS=ataniq-render-egress
EGRESS_HOST_PORT=841
# The addresses the render broker may never reach: it talks to the generator
# providers on the internet and to nothing local. Literal ranges, never names
# resolved at install time.
RENDER_DENY='localhost link-local multicast 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10 fc00::/7'

# The system's own folders of units, tmpfiles.d, sysctl.d and modules-load.d
# files, and the file that names the sources of its accounts and groups.
UNIT_DIR=/etc/systemd/system
NSSWITCH=/etc/nsswitch.conf
TMPFILES_DIR=/etc/tmpfiles.d
SYSCTL_DIR=/etc/sysctl.d
MODULES_DIR=/etc/modules-load.d
YAMA=/proc/sys/kernel/yama/ptrace_scope
VSOCK_MODE_PROC=/proc/sys/net/vsock/child_ns_mode
# The login shells an account of the kit may have, in the order they are
# chosen; /bin/false when none of the three is there.
SHELLS='/usr/sbin/nologin /usr/bin/nologin /sbin/nologin /bin/false'
# The tools --run needs on the host.
TOOLS='groupadd useradd install systemd-tmpfiles sysctl getent stat sha256sum'
# The instance the self-test renders, and the project number its plan uses.
SAMPLE_INST=0123456789abcdef
SAMPLE_NUMBER=01
# The largest instance or projects file the kit reads.
INPUT_MAX=65536

# The two host rules of --run, as data in the dev deploy kit's relative form.
# L_MARKERS is copied line for line from qualification/devlaunch/deploy-root.sh,
# whose list is hostlayout.CheckHost's; L_DEV_RESIDUE is hostlayout.DevResidue
# without its leading slash. A test holds both equal to their sources.
# markers: hostlayout dev CheckHost, in its order
L_MARKERS='
file etc/authority-host
file opt/authority-host
file var/lib/authority-host
file etc/ataniq/managed-activation.json
file etc/ataniq/managed-activation.json.sig
file etc/ataniq/activation-signers
dir etc/ataniq/launcher/instances
dir usr/lib/ataniq
file etc/ataniq/roster-anchor
'
L_DEV_RESIDUE=etc/ataniq-devlaunch # hostlayout DevResidue

say() { printf '%s\n' "$*"; }
refuse() {
  printf '%s: refused: %s\n' "$ME" "$*" >&2
  exit 2
}
usage() {
  printf '%s\n' "usage: $ME --self-test" \
    "       $ME --dry|--run --names FILE --phase base" \
    "       $ME --dry|--run --names FILE --phase project --number NN" \
    "       $ME --dry|--run --names FILE --phase instance --instance INST16" \
    "       $ME --dry|--run --names FILE --phase files --instance INST16 [--instance-file FILE] [--projects-file FILE]" \
    "       $ME --dry|--run --names FILE --phase trust --release DIR" \
    "       (--run also takes --confirm SHA256, the digest of the plan it printed)" >&2
  exit 2
}

# my_uid prints the effective user number. It is the only place that calls id.
my_uid() { id -u; }

# --- arguments -----------------------------------------------------------------
# Every refusal here comes before anything is read or run.
MODE_ARG=
NAMES=
PHASE=
NUMBER=
INST=
INST_FILE=
PROJ_FILE=
RELEASE=
CONFIRM=
SEEN=' '
# once FLAG refuses a flag given twice.
once() {
  case $SEEN in
    *" $1 "*) usage ;;
  esac
  SEEN="$SEEN$1 "
}
# allow FLAG... refuses any flag given that is not one of FLAG...
allow() {
  for _f in $SEEN; do
    case " $* " in
      *" $_f "*) ;;
      *) usage ;;
    esac
  done
}
# need FLAG... refuses a missing FLAG.
need() {
  for _f in "$@"; do
    case $SEEN in
      *" $_f "*) ;;
      *) usage ;;
    esac
  done
}
# ok_path VALUE: an absolute clean path with no blank and none of the
# characters the names grammar refuses.
ok_path() {
  case $1 in
    / | */ | *//* | */./* | */../* | */. | */..) return 1 ;;
    /*) ;;
    *) return 1 ;;
  esac
  case $1 in
    *[!A-Za-z0-9!%+,./:@^_-]*) return 1 ;;
  esac
  [ ${#1} -le 1024 ]
}
while [ $# -gt 0 ]; do
  case $1 in
    --self-test | --dry | --run)
      once mode
      MODE_ARG=$1
      ;;
    --names | --phase | --number | --instance | --instance-file | --projects-file | --release | --confirm)
      once "$1"
      [ $# -ge 2 ] || usage
      case $1 in
        --names) NAMES=$2 ;;
        --phase) PHASE=$2 ;;
        --number) NUMBER=$2 ;;
        --instance) INST=$2 ;;
        --instance-file) INST_FILE=$2 ;;
        --projects-file) PROJ_FILE=$2 ;;
        --release) RELEASE=$2 ;;
        *) CONFIRM=$2 ;;
      esac
      shift
      ;;
    *) usage ;;
  esac
  shift
done
case $MODE_ARG in
  --self-test) allow mode ;;
  --dry | --run)
    need --names --phase
    case $PHASE in
      base) allow mode --names --phase --confirm ;;
      project) allow mode --names --phase --number --confirm && need --number ;;
      instance) allow mode --names --phase --instance --confirm && need --instance ;;
      files)
        allow mode --names --phase --instance --instance-file --projects-file --confirm
        need --instance
        [ -n "$INST_FILE$PROJ_FILE" ] || usage
        ;;
      trust) allow mode --names --phase --release --confirm && need --release ;;
      *) usage ;;
    esac
    ;;
  *) usage ;;
esac
[ "$MODE_ARG" = --run ] || [ -z "$CONFIRM" ] || usage
case $CONFIRM in
  *[!0-9a-f]*) usage ;;
esac
[ -z "$CONFIRM" ] || [ ${#CONFIRM} -eq 64 ] || usage
case $NUMBER in
  '' | [0-9][0-9]) ;;
  *) usage ;;
esac
[ "$NUMBER" != 00 ] || usage
case $INST in
  *[!0-9a-f]*) usage ;;
esac
[ -z "$INST" ] || [ ${#INST} -eq 16 ] || usage
for _a in "$INST_FILE" "$PROJ_FILE" "$RELEASE"; do
  [ -z "$_a" ] || ok_path "$_a" || refuse "--release, --instance-file and --projects-file take an absolute clean path with no blank and none of the characters the names grammar refuses"
done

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
key RENDER_STATE:RenderStateDir:path
key RENDER_RUN:RenderSocketDir:path
key RENDER_OPERATOR_RUN:RenderOperatorSocketDir:path
key RENDER_WITNESS_STATE:RenderWitnessStateDir:path
key RENDER_WITNESS_RUN:RenderWitnessSocketDir:path
key RENDER_SIGNERS:RenderSignersPath:path
key RENDER_PACKS:RenderPacksDir:path
key RENDER_GATE_PEERS:RenderGatePeersPath:path
key DAEMON_EXE:DaemonExe:exe
key HOME_EXE:HomeExe:exe
key LAUNCHER_EXE:LauncherExe:exe
key HOLDER_EXE:HolderExe:exe
key RENDER_EXE:RenderExe:exe
key RENDER_WITNESS_EXE:RenderWitnessExe:exe
key PROBE_EXE:ProbeExe:exe
key HOOK_EXE:HookExe:exe
key DESK_EXE:DeskExe:exe
key DAEMON_USER:DaemonUser:account
key HOME_USER:HomeUser:account
key RENDER_USER:RenderUser:account
key RENDER_WITNESS_USER:RenderWitnessUser:account
key HOLDER_PREFIX:HolderUserPrefix:prefix
key WORKLOAD_PREFIX:WorkloadUserPrefix:prefix
key DESK_USER:DeskUser:account
key HOMEGATE_GROUP:HomeGateGroup:account
key LAUNCH_GROUP:LaunchGroup:account
key DESK_GROUP:DeskGroup:account
key RENDER_GATE_GROUP:RenderGateGroup:account
key SLICE_PREFIX:SlicePrefix:sliceprefix
key DAEMON_UNIT:DaemonUnit:service
key HOME_UNIT:HomeUnit:service
key LAUNCHER_UNIT:LauncherUnit:service
key LAUNCHER_SOCKET:LauncherSocket:socket
key RENDER_UNIT:RenderUnit:service
key RENDER_SOCKET_UNIT:RenderSocketUnit:socket
key RENDER_OPERATOR_SOCKET_UNIT:RenderOperatorSocketUnit:socket
key RENDER_WITNESS_UNIT:RenderWitnessUnit:service
key RENDER_WITNESS_SOCKET_UNIT:RenderWitnessSocketUnit:socket
key DESK_SOCKET_UNIT:-:socket
key ADMIN_SOCKET_UNIT:-:socket
key DAEMON_STATE:-:path
key DAEMON_RUN:-:path
key HOME_CONFIG:-:path
key HOME_ROOT:-:path
key HOME_RECORDS:-:path
key RENDER_ANCHOR_RELAY_RUN:RenderAnchorRelaySocketDir:path
key RENDER_ANCHOR_PINS:RenderAnchorPinsPath:path
key RENDER_ANCHOR_RELAY_USER:RenderAnchorRelayUser:account
key RENDER_ANCHOR_RELAY_UNIT:RenderAnchorRelayUnit:service
key AUTHORITY_IP:-:ip
key ANCHOR_LISTEN_PORT:-:port
key RENDER_EGRESS_USER:RenderEgressUser:account
key RENDER_EGRESS_UNIT:RenderEgressUnit:service
key RENDER_EGRESS_SOCKET_UNIT:RenderEgressSocketUnit:socket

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
  a 'function ipv4(v, oct,    n,i) {'
  a '  n = split(v, oct, "[.]")'
  a '  if (n != 4) return 0'
  a '  for (i = 1; i <= 4; i++) if (oct[i] !~ /^(0|[1-9][0-9]*)$/ || length(oct[i]) > 3 || oct[i]+0 > 255) return 0'
  a '  return 1'
  a '}'
  a 'function hextets(v, a,    n,i) {'
  a '  if (v == "") return 0'
  a '  n = split(v, a, ":")'
  a '  for (i = 1; i <= n; i++) {'
  a '    if (a[i] !~ /^[0-9a-f]+$/ || length(a[i]) > 4) return -1'
  a '    sub(/^0+/, "", a[i])'
  a '    if (a[i] == "") a[i] = "0"'
  a '  }'
  a '  return n'
  a '}'
  a 'function address(v,    oct,a,b,i,n,m,gap,tail,full) {'
  a '  if (!index(v, ":")) {'
  a '    if (!ipv4(v, oct) || oct[1]+0 == 0 || oct[1]+0 == 127 || oct[1]+0 >= 224) return ""'
  a '    return (v ~ /^(192[.]0[.]2|198[.]51[.]100|203[.]0[.]113)[.]/) ? "documentation" : "host"'
  a '  }'
  a '  v = tolower(v)'
  a '  if (index(v, ".")) {'
  a '    tail = v'
  a '    sub(/^.*:/, "", tail)'
  a '    if (!ipv4(tail, oct)) return ""'
  a '    v = substr(v, 1, length(v)-length(tail)) sprintf("%x:%x", oct[1]*256+oct[2], oct[3]*256+oct[4])'
  a '  }'
  a '  gap = index(v, "::")'
  a '  n = hextets(gap ? substr(v, 1, gap-1) : v, a)'
  a '  m = hextets(gap ? substr(v, gap+2) : "", b)'
  a '  if (n < 0 || m < 0 || (gap ? n+m >= 8 : n != 8)) return ""'
  a '  for (i = 1; i <= 8; i++) full = full (i == 1 ? "" : ":") (i <= n ? a[i] : i <= 8-m ? "0" : b[i-8+m])'
  a '  if (full ~ /^0:0:0:0:0:(0|ffff):/ || full ~ /^ff[0-9a-f][0-9a-f]:/) return ""'
  a '  return (full ~ /^2001:db8:/) ? "documentation" : "host"'
  a '}'
  a 'function check(kd, v) {'
  a '  if (length(v) > 255) return "is longer than 255 bytes"'
  a '  if (v ~ /[^A-Za-z0-9!%+,.\/:@^_-]/) return "holds a refused character"'
  a '  if (kd == "mode") return (v == "release" || v == "devlaunch") ? "" : "is neither release nor devlaunch"'
  a '  if (kd == "ip") return address(v) == "" ? "requires a unicast IP literal" : ""'
  a '  if (kd == "port") return (v ~ /^[1-9][0-9]*$/ && length(v) <= 5 && v+0 <= 65535) ? "" : "requires a TCP port from 1 to 65535"'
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
  a '  if (k == "AUTHORITY_IP" && f[2] == "SET_AUTHORITY_IP" && sample != "") f[2] = sample'
  a '  m = check(kind[k], f[2])'
  a '  if (m != "") fail("line " NR ": " k " " m)'
  # StateDirectory= of the render units takes the folder's name under /var/lib.
  a '  if ((k == "RENDER_STATE" || k == "RENDER_WITNESS_STATE") && f[2] !~ /^\/var\/lib\/[^\/]+$/) fail("line " NR ": " k " is not a folder directly in /var/lib")'
  a '  if (k == "RENDER_ANCHOR_RELAY_RUN" && f[2] !~ /^\/run\/[a-z][a-z0-9-]*$/) fail("line " NR ": " k " requires a directory directly in /run")'
  a '  val[k] = f[2]'
  a '}'
  a 'END {'
  a '  if (bad) exit'
  a '  for (i = 1; i <= nk; i++) if (!(order[i] in val)) { print "ERR no entry for key " order[i]; exit }'
  a '  if (val["MODE"] == "release" && address(val["AUTHORITY_IP"]) == "documentation") { print "ERR AUTHORITY_IP is a documentation address in release"; exit }'
  # MODE may appear anywhere in the file. Check the render names after parsing it.
  a '  for (i = 1; i <= nk; i++) {'
  a '    k = order[i]'
  a '    if (k ~ /^RENDER_/ && (val[k] ~ /-dev(launch)?([-./]|$)/) != (val["MODE"] == "devlaunch")) {'
  a '      print "ERR " k " does not match MODE " val["MODE"]; exit'
  a '    }'
  a '  }'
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
  _out=$(printf '%s' "$RB" | awk -v sample="${2:-}" -v keys="$KEYS" "$PROG") || {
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
  for _l in $_out; do
    _v=${_l#* }
    case ${_l%% *} in
      RENDER_ANCHOR_RELAY_RUN) N_RENDER_ANCHOR_RELAY_RUN=$_v ;;
      RENDER_ANCHOR_PINS) N_RENDER_ANCHOR_PINS=$_v ;;
      RENDER_ANCHOR_RELAY_USER) N_RENDER_ANCHOR_RELAY_USER=$_v ;;
      RENDER_ANCHOR_RELAY_UNIT) N_RENDER_ANCHOR_RELAY_UNIT=$_v ;;
      AUTHORITY_IP) N_AUTHORITY_IP=$_v ;;
      ANCHOR_LISTEN_PORT) N_ANCHOR_LISTEN_PORT=$_v ;;
      RENDER_EGRESS_USER) N_RENDER_EGRESS_USER=$_v ;;
      RENDER_EGRESS_UNIT) N_RENDER_EGRESS_UNIT=$_v ;;
      RENDER_EGRESS_SOCKET_UNIT) N_RENDER_EGRESS_SOCKET_UNIT=$_v ;;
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
      RENDER_STATE) N_RENDER_STATE=$_v ;;
      RENDER_RUN) N_RENDER_RUN=$_v ;;
      RENDER_OPERATOR_RUN) N_RENDER_OPERATOR_RUN=$_v ;;
      RENDER_WITNESS_STATE) N_RENDER_WITNESS_STATE=$_v ;;
      RENDER_WITNESS_RUN) N_RENDER_WITNESS_RUN=$_v ;;
      RENDER_PACKS) N_RENDER_PACKS=$_v ;;
      RENDER_GATE_PEERS) N_RENDER_GATE_PEERS=$_v ;;
      DAEMON_EXE) N_DAEMON_EXE=$_v ;;
      HOME_EXE) N_HOME_EXE=$_v ;;
      LAUNCHER_EXE) N_LAUNCHER_EXE=$_v ;;
      HOLDER_EXE) N_HOLDER_EXE=$_v ;;
      RENDER_EXE) N_RENDER_EXE=$_v ;;
      RENDER_WITNESS_EXE) N_RENDER_WITNESS_EXE=$_v ;;
      PROBE_EXE) N_PROBE_EXE=$_v ;;
      HOOK_EXE) N_HOOK_EXE=$_v ;;
      DESK_EXE) N_DESK_EXE=$_v ;;
      DAEMON_USER) N_DAEMON_USER=$_v ;;
      HOME_USER) N_HOME_USER=$_v ;;
      RENDER_USER) N_RENDER_USER=$_v ;;
      RENDER_WITNESS_USER) N_RENDER_WITNESS_USER=$_v ;;
      HOLDER_PREFIX) N_HOLDER_PREFIX=$_v ;;
      WORKLOAD_PREFIX) N_WORKLOAD_PREFIX=$_v ;;
      DESK_USER) N_DESK_USER=$_v ;;
      HOMEGATE_GROUP) N_HOMEGATE_GROUP=$_v ;;
      LAUNCH_GROUP) N_LAUNCH_GROUP=$_v ;;
      DESK_GROUP) N_DESK_GROUP=$_v ;;
      RENDER_GATE_GROUP) N_RENDER_GATE_GROUP=$_v ;;
      SLICE_PREFIX) N_SLICE_PREFIX=$_v ;;
      DAEMON_UNIT) N_DAEMON_UNIT=$_v ;;
      HOME_UNIT) N_HOME_UNIT=$_v ;;
      LAUNCHER_UNIT) N_LAUNCHER_UNIT=$_v ;;
      LAUNCHER_SOCKET) N_LAUNCHER_SOCKET=$_v ;;
      RENDER_UNIT) N_RENDER_UNIT=$_v ;;
      RENDER_SOCKET_UNIT) N_RENDER_SOCKET_UNIT=$_v ;;
      RENDER_OPERATOR_SOCKET_UNIT) N_RENDER_OPERATOR_SOCKET_UNIT=$_v ;;
      RENDER_WITNESS_UNIT) N_RENDER_WITNESS_UNIT=$_v ;;
      RENDER_WITNESS_SOCKET_UNIT) N_RENDER_WITNESS_SOCKET_UNIT=$_v ;;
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
  DAEMON_CGROUP=/system.slice/$N_DAEMON_UNIT
  BROKER_PATH=$N_LAUNCHER_SOCK/$BROKER_SOCK
  RENDER_PATH=$N_RENDER_RUN/$RENDER_SOCK
  RENDER_OPERATOR_PATH=$N_RENDER_OPERATOR_RUN/$RENDER_OPERATOR_SOCK
  RENDER_WITNESS_PATH=$N_RENDER_WITNESS_RUN/$RENDER_WITNESS_SOCK
  TMPFILES_BASE=$TMPFILES_DIR/$STEM.conf
  SYSCTL_FILE=$SYSCTL_DIR/60-$STEM-yama.conf
  VSOCK_MODULE_FILE=$MODULES_DIR/60-$STEM-vsock.conf
  VSOCK_SYSCTL_FILE=$SYSCTL_DIR/60-$STEM-vsock.conf
  LAUNCHER_CONFIG=$(dir_of "$N_LAUNCHER_DIGESTS")
  HOME_CONFIG_DIR=$(dir_of "$N_HOME_CONFIG")
  PROJECTS_DIR=$(dir_of "$N_LAUNCHER_PROJECTS")
  EXES="$N_DAEMON_EXE $N_HOLDER_EXE $N_LAUNCHER_EXE $N_HOME_EXE $N_PROBE_EXE $N_HOOK_EXE $N_DESK_EXE"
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

# The render broker: one per host, activated by its socket, which only root
# and the render gate group may connect to. It runs as its own account, reaches
# the internet and nothing local, and writes only its state folder. Like the
# other socket units of the kit, its socket sets no DirectoryMode=: the base
# tmpfiles.d file makes its folder (root and the gate group, 0750) before the
# socket can be started, and systemd's own folder would be root's alone.
# The broker's address families are those its transport opens
# (AddressFamilies in internal/renderbroker/transport): AF_NETLINK reads the
# host's own addresses, which the dial-time check refuses.
r_render_socket() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render broker socket'
  tx ''
  tx '[Socket]'
  tx "ListenStream=$RENDER_PATH"
  tx 'SocketUser=root'
  tx "SocketGroup=$N_RENDER_GATE_GROUP"
  tx 'SocketMode=0660'
  tx "FileDescriptorName=$FD_RENDER"
  tx 'Accept=no'
  tx "Service=$N_RENDER_UNIT"
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}

# The render broker's operator socket: root's alone (SocketUser and
# SocketGroup root, mode 0600), in a folder the base tmpfiles.d file makes
# root's with mode 0711. The broker, which is not root, takes the socket from
# the system manager and checks it by its path, so it must be able to search
# the folder, never list or write it; only root can connect. Its service is
# the broker's own, which inherits it with the gate socket.
r_render_operator_socket() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render broker operator socket'
  tx ''
  tx '[Socket]'
  tx "ListenStream=$RENDER_OPERATOR_PATH"
  tx 'SocketUser=root'
  tx 'SocketGroup=root'
  tx 'SocketMode=0600'
  tx "FileDescriptorName=$FD_RENDER_OPERATOR"
  tx 'Accept=no'
  tx "Service=$N_RENDER_UNIT"
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}

r_render() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render broker'
  tx "Requires=$N_RENDER_SOCKET_UNIT $N_RENDER_OPERATOR_SOCKET_UNIT $N_RENDER_WITNESS_SOCKET_UNIT"
  tx "After=$N_RENDER_SOCKET_UNIT $N_RENDER_OPERATOR_SOCKET_UNIT $N_RENDER_WITNESS_SOCKET_UNIT"
  if [ "$N_MODE" = release ]; then
    tx "Wants=$N_RENDER_ANCHOR_RELAY_UNIT"
    tx "After=$N_RENDER_ANCHOR_RELAY_UNIT"
  fi
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_RENDER_USER"
  tx "Group=$N_RENDER_USER"
  tx "Sockets=$N_RENDER_SOCKET_UNIT $N_RENDER_OPERATOR_SOCKET_UNIT"
  tx "ExecStart=$N_LIB_DIR/$N_RENDER_EXE serve"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx 'ProtectSystem=strict'
  tx 'ProtectHome=yes'
  tx 'PrivateTmp=yes'
  tx "StateDirectory=${N_RENDER_STATE##*/}"
  tx 'StateDirectoryMode=0700'
  tx 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK'
  tx "IPAddressDeny=$RENDER_DENY"
}

r_anchor_relay() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render anchor relay'
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_RENDER_ANCHOR_RELAY_USER"
  tx "Group=$N_RENDER_ANCHOR_RELAY_USER"
  tx "ExecStart=$N_LIB_DIR/$N_RENDER_EXE anchor-relay"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx 'ProtectSystem=strict'
  tx 'ProtectHome=yes'
  tx 'PrivateTmp=yes'
  tx "RuntimeDirectory=${N_RENDER_ANCHOR_RELAY_RUN##*/}"
  tx 'RuntimeDirectoryMode=2750'
  tx "StateDirectory=${N_RENDER_ANCHOR_RELAY_RUN##*/}"
  tx 'StateDirectoryMode=0700'
  # systemd assigns the service group to RuntimeDirectory for each command.
  # After exec, drop to the relay UID and broker GID just for the handoff.
  # Change the directory first so any socket racing the scan inherits its GID.
  tx "ExecStartPost=!/usr/bin/setpriv --reuid=$N_RENDER_ANCHOR_RELAY_USER --regid=$N_RENDER_USER --clear-groups /bin/sh -ec 'cd $N_RENDER_ANCHOR_RELAY_RUN; chgrp $N_RENDER_USER .; chmod 2750 .; exec find . -maxdepth 1 -type s -exec chgrp -h $N_RENDER_USER {} +'"
  tx 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6'
  tx 'IPAddressDeny=any'
  tx "IPAddressAllow=$N_AUTHORITY_IP"
  tx 'SocketBindDeny=any'
  tx "SocketBindAllow=ipv4:tcp:$N_ANCHOR_LISTEN_PORT"
  tx "SocketBindAllow=ipv6:tcp:$N_ANCHOR_LISTEN_PORT"
}

# The egress proxy of the managed leads: one per host, activated by its socket,
# a TCP socket on the host's loopback (so it has no owner, group or mode, which
# are for socket files). The IP lists are split between the two units, as
# systemd.resource-control(5) says: the socket unit's list "applies to all
# sockets associated with it directly", and "the IP access list configured for
# the service is not applied to any sockets passed into the service via socket
# activation". So the socket unit admits 127.0.0.1 alone, and the service, for
# the connections it dials outward, denies the local and private addresses. The
# service binds nothing and writes nothing. Its address families are those of
# the render broker's transport, whose dialer it uses.
# With Accept=no and Restart=no systemd holds the port while the service is
# down, and starts the service again for a waiting connection until the
# service's start limit, when the socket unit fails.
r_render_egress_socket() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq egress proxy socket'
  tx ''
  tx '[Socket]'
  tx "ListenStream=127.0.0.1:$EGRESS_HOST_PORT"
  tx "FileDescriptorName=$FD_EGRESS"
  tx 'Accept=no'
  tx "Service=$N_RENDER_EGRESS_UNIT"
  tx 'IPAddressDeny=any'
  tx 'IPAddressAllow=127.0.0.1'
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}

r_render_egress() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq egress proxy'
  tx "Requires=$N_RENDER_EGRESS_SOCKET_UNIT"
  tx "After=$N_RENDER_EGRESS_SOCKET_UNIT"
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_RENDER_EGRESS_USER"
  tx "Group=$N_RENDER_EGRESS_USER"
  tx "Sockets=$N_RENDER_EGRESS_SOCKET_UNIT"
  tx "ExecStart=$N_LIB_DIR/$N_RENDER_EXE egress"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx 'ProtectSystem=strict'
  tx 'ProtectHome=yes'
  tx 'PrivateTmp=yes'
  tx 'PrivateDevices=yes'
  tx 'CapabilityBoundingSet='
  tx 'AmbientCapabilities='
  tx 'RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6 AF_NETLINK'
  tx "IPAddressDeny=$RENDER_DENY"
  tx 'SocketBindDeny=any'
}

# The render witness: it holds the broker's generation counter, and only the
# broker's account (by its own group) may connect to its socket, whose folder
# the base tmpfiles.d file makes (root and the broker's own group, 0750). It
# has no network at all.
r_render_witness_socket() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render witness socket'
  tx ''
  tx '[Socket]'
  tx "ListenStream=$RENDER_WITNESS_PATH"
  tx "SocketUser=$N_RENDER_WITNESS_USER"
  tx "SocketGroup=$N_RENDER_USER"
  tx 'SocketMode=0660'
  tx "FileDescriptorName=$FD_RENDER_WITNESS"
  tx 'Accept=no'
  tx "Service=$N_RENDER_WITNESS_UNIT"
  tx ''
  tx '[Install]'
  tx 'WantedBy=sockets.target'
}

r_render_witness() {
  T=
  tx '[Unit]'
  tx 'Description=Ataniq render witness'
  tx "Requires=$N_RENDER_WITNESS_SOCKET_UNIT"
  tx "After=$N_RENDER_WITNESS_SOCKET_UNIT"
  tx ''
  tx '[Service]'
  tx 'Type=exec'
  tx "User=$N_RENDER_WITNESS_USER"
  tx "Group=$N_RENDER_WITNESS_USER"
  tx "ExecStart=$N_LIB_DIR/$N_RENDER_WITNESS_EXE serve"
  tx 'NoNewPrivileges=yes'
  tx 'Restart=no'
  tx 'ProtectSystem=strict'
  tx 'ProtectHome=yes'
  tx 'PrivateTmp=yes'
  tx 'PrivateNetwork=yes'
  tx 'RestrictAddressFamilies=AF_UNIX'
  tx "StateDirectory=${N_RENDER_WITNESS_STATE##*/}"
  tx 'StateDirectoryMode=0700'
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
  tx "d $N_RENDER_RUN 0750 root $N_RENDER_GATE_GROUP -"
  tx "d $N_RENDER_OPERATOR_RUN 0711 root root -"
  tx "d $N_RENDER_WITNESS_RUN 0750 root $N_RENDER_USER -"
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

r_vsock_module() {
  T=
  tx '# Ataniq managed layout: load the vsock module at boot (install.sh, phase base)'
  tx 'vsock'
}

r_vsock_sysctl() {
  T=
  tx '# Ataniq managed layout: vsock mode local, which a managed start needs (install.sh, phase base)'
  tx 'net.vsock.child_ns_mode = local'
}

# text_for ID sets T to the text of the file step ID: the one place that maps a
# step to its text, for the plan and for the apply.
text_for() {
  case $1 in
    base.file.tmpfiles) r_tmpfiles_base ;;
    base.file.sysctl) r_sysctl ;;
    base.file.vsock-module) r_vsock_module ;;
    base.file.vsock-sysctl) r_vsock_sysctl ;;
    base.unit.top-slice) r_top_slice ;;
    base.unit.home) r_home ;;
    base.unit.launcher-socket) r_launcher_socket ;;
    base.unit.launcher) r_launcher ;;
    base.unit.render-socket) r_render_socket ;;
    base.unit.render-operator-socket) r_render_operator_socket ;;
    base.unit.render) r_render ;;
    base.unit.render-witness-socket) r_render_witness_socket ;;
    base.unit.render-witness) r_render_witness ;;
    base.unit.render-anchor-relay) r_anchor_relay ;;
    base.unit.render-egress-socket) r_render_egress_socket ;;
    base.unit.render-egress) r_render_egress ;;
    instance.file.tmpfiles) r_tmpfiles_inst ;;
    instance.unit.slice) r_inst_slice ;;
    instance.unit.desk-socket) r_desk_socket ;;
    instance.unit.admin-socket) r_admin_socket ;;
    instance.unit.daemon) r_daemon ;;
    files.instance) T=$INST_TEXT ;;
    files.projects) T=$PROJ_TEXT ;;
    trust.file.digests) T=$MANIFEST_TEXT ;;
    *) refuse "no text for the step $1" ;;
  esac
}

# --- the inputs of the files and trust phases ----------------------------------------
# prog_instance: the instance file, as far as the text of a file can be checked
# against the launcher's grammar: printable ASCII; lines KEY VALUE (split at the
# first blank), the seven keys of the launcher each once, a value never empty
# and never blank at either end; the authority 64 lower-case hex digits
# starting with the instance; the incarnation and the log id 32 lower-case hex
# digits; the home key "ssh-ed25519 " and the 68 base64 characters of the
# 51-byte blob of an ssh-ed25519 public key (a form check: the kit cannot tell
# a public key from 32 other bytes framed as one), no comment; the daemon's ids
# canonical decimal from 1 to 2147483647 outside 61184 to 65519; and the
# daemon's control group. A refusal names a line number, a key of the closed
# list, the instance or the cgroup of the names, never a byte of the file.
# Output: "ERR WHY", or the daemon's ids as "UID V" and "GID V".
prog_instance() {
  PROG=
  a 'BEGIN { nk = split("authority incarnation log-id home-key daemon-uid daemon-gid daemon-cgroup", ks, " "); for (i = 1; i <= nk; i++) known[ks[i]] = 1 }'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a 'function hex(v, n) { return length(v) == n && v !~ /[^0-9a-f]/ }'
  a 'function ident(v) { return v ~ /^[1-9][0-9]*$/ && length(v) <= 10 && v + 0 <= 2147483647 && (v + 0 < 61184 || v + 0 > 65519) }'
  a 'function goodkey(v,   b) {'
  a '  if (substr(v, 1, 12) != "ssh-ed25519 ") return 0'
  a '  b = substr(v, 13)'
  a '  if (length(b) != 68 || substr(b, 1, 25) != "AAAAC3NzaC1lZDI1NTE5AAAAI") return 0'
  a '  if (index("ABCDEFGHIJKLMNOP", substr(b, 26, 1)) == 0) return 0'
  a '  return substr(b, 27) !~ /[^A-Za-z0-9+\/]/'
  a '}'
  a '{'
  a '  if ($0 ~ /[^ -~]/) fail("line " NR ": a byte that is not printable ASCII")'
  a '  sp = index($0, " ")'
  a '  if (sp < 2) fail("line " NR " is not KEY VALUE")'
  a '  k = substr($0, 1, sp - 1)'
  a '  if (!(k in known)) fail("line " NR ": unknown key")'
  a '  if (k in val) fail("line " NR ": key " k " appears twice")'
  a '  v = substr($0, sp + 1)'
  a '  if (v == "" || substr(v, 1, 1) == " " || substr(v, length(v), 1) == " ") fail("line " NR ": the value of " k " is empty or has a blank at either end")'
  a '  val[k] = v; ln[k] = NR'
  a '}'
  a 'END {'
  a '  if (bad) exit'
  a '  for (i = 1; i <= nk; i++) if (!(ks[i] in val)) { print "ERR no line " ks[i]; exit }'
  a '  au = val["authority"]'
  a '  if (!hex(au, 64) || substr(au, 1, 16) != inst) fail("line " ln["authority"] ": the authority is not 64 lower-case hex digits starting with the instance " inst)'
  a '  if (!hex(val["incarnation"], 32)) fail("line " ln["incarnation"] ": incarnation is not 32 lower-case hex digits")'
  a '  if (!hex(val["log-id"], 32)) fail("line " ln["log-id"] ": log-id is not 32 lower-case hex digits")'
  a '  if (!goodkey(val["home-key"])) fail("line " ln["home-key"] ": home-key is not ssh-ed25519, one blank and the 68 base64 characters of a public key, with no comment")'
  a '  if (!ident(val["daemon-uid"])) fail("line " ln["daemon-uid"] ": daemon-uid is not a canonical id from 1 to 2147483647 outside 61184 to 65519")'
  a '  if (!ident(val["daemon-gid"])) fail("line " ln["daemon-gid"] ": daemon-gid is not a canonical id from 1 to 2147483647 outside 61184 to 65519")'
  a '  if (val["daemon-cgroup"] != cgroup) fail("line " ln["daemon-cgroup"] ": daemon-cgroup is not " cgroup)'
  a '  print "UID " val["daemon-uid"]'
  a '  print "GID " val["daemon-gid"]'
  a '}'
}

# prog_projects: the projects file: each line that is not empty or a comment
# holds the seven members of a project in order, one blank apart, the holder
# HOLDER_PREFIX NN:UID:GID and the workload WORKLOAD_PREFIX NN:UID:GID with one
# NN. Output: "ERR WHY", or "ACCOUNT USER UID GID" for each holder and workload.
prog_projects() {
  PROG=
  a 'BEGIN { split("project holder workload workspace memory swap tasks", mk, " ") }'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a 'function acct(v, prefix, what,   f, n) {'
  a '  if (split(v, f, ":") != 3) fail("line " NR ": the " what " is not USER:UID:GID")'
  a '  n = substr(f[1], length(prefix) + 1)'
  a '  if (substr(f[1], 1, length(prefix)) != prefix || n !~ /^[0-9][0-9]$/ || n == "00") fail("line " NR ": the " what " is not " prefix "NN")'
  a '  if (f[2] !~ /^[0-9]+$/ || f[3] !~ /^[0-9]+$/) fail("line " NR ": the " what "'"'"'s ids are not numbers")'
  a '  out[++no] = "ACCOUNT " f[1] " " f[2] " " f[3]'
  a '  return n'
  a '}'
  a '$0 == "" || substr($0, 1, 1) == "#" { next }'
  a '{'
  a '  if (split($0, f, "[ ]") != 7) fail("line " NR ": not the seven members of a project, one blank apart")'
  a '  for (i = 1; i <= 7; i++) if (index(f[i], mk[i] "=") != 1 || length(f[i]) == length(mk[i]) + 1) fail("line " NR ": member " i " is not " mk[i] "=VALUE in order")'
  a '  h = acct(substr(f[2], 8), hp, "holder")'
  a '  w = acct(substr(f[3], 10), wp, "workload")'
  a '  if (h != w) fail("line " NR ": the holder and the workload have different numbers")'
  a '}'
  a 'END { if (bad) exit; for (i = 1; i <= no; i++) print out[i] }'
}

# read_files reads the instance and projects files named on the command line,
# once: their bytes are the plan's text and the apply's.
INST_TEXT=
PROJ_TEXT=
INST_IDS=
PROJ_ACCOUNTS=
read_files() {
  if [ -n "$INST_FILE" ]; then
    read_text 'the instance file' "$INST_FILE" "$INPUT_MAX" || refuse "$ERR"
    INST_TEXT=$RB
    prog_instance
    INST_IDS=$(printf '%s' "$INST_TEXT" | awk -v inst="$INST" -v cgroup="$DAEMON_CGROUP" "$PROG") || refuse 'the instance file: the check failed'
    case $INST_IDS in
      "ERR "*) refuse "the instance file: ${INST_IDS#ERR }" ;;
    esac
  fi
  if [ -n "$PROJ_FILE" ]; then
    read_text 'the projects file' "$PROJ_FILE" "$INPUT_MAX" || refuse "$ERR"
    PROJ_TEXT=$RB
    prog_projects
    PROJ_ACCOUNTS=$(printf '%s' "$PROJ_TEXT" | awk -v hp="$N_HOLDER_PREFIX" -v wp="$N_WORKLOAD_PREFIX" "$PROG") || refuse 'the projects file: the check failed'
    case $PROJ_ACCOUNTS in
      "ERR "*) refuse "the projects file: ${PROJ_ACCOUNTS#ERR }" ;;
    esac
  fi
}

# trust_gate refuses the trust phase with the dev names, before DIR is read:
# on the scratch machine the dev deploy kit is the one writer of the dev
# executables and their digests.
trust_gate() {
  ERR=
  if [ "$N_MODE" != release ]; then
    ERR="the dev trust root is the deploy kit's, qualification/devlaunch: phase trust takes the release names only"
    return 1
  fi
}

# prog_manifest: MANIFEST is exactly seven lines "HEX  NAME", HEX 64 lower-case
# hex digits, in the order of the names (passed as exes). Output: "ERR WHY", or
# "NAME HEX" per line.
prog_manifest() {
  PROG=
  a 'BEGIN { ne = split(exes, ex, " ") }'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a '{'
  a '  if (NR > ne) fail("more than " ne " lines")'
  a '  if (index($0, "  ") != 65 || substr($0, 1, 64) ~ /[^0-9a-f]/) fail("line " NR " is not 64 lower-case hex digits, two blanks and a name")'
  a '  if (substr($0, 67) != ex[NR]) fail("line " NR " names " substr($0, 67) ", not " ex[NR])'
  a '  out[NR] = ex[NR] " " substr($0, 1, 64)'
  a '}'
  a 'END { if (bad) exit; if (NR != ne) { print "ERR " NR " lines, not " ne; exit }; for (i = 1; i <= ne; i++) print out[i] }'
}

# read_release checks the release folder: MANIFEST (its bytes are the digests
# file's text), exactly the seven files and MANIFEST in the folder, each a
# regular file whose SHA-256 is its line's. It sets SUMS to "NAME HEX" lines.
MANIFEST_TEXT=
SUMS=
read_release() {
  if [ -L "$RELEASE" ] || [ ! -d "$RELEASE" ]; then
    refuse "the release folder $RELEASE is not a folder"
  fi
  read_text 'the release manifest' "$RELEASE/MANIFEST" 4096 || refuse "$ERR"
  MANIFEST_TEXT=$RB
  prog_manifest
  SUMS=$(printf '%s' "$MANIFEST_TEXT" | awk -v exes="$EXES" "$PROG") || refuse 'the release manifest: the check failed'
  case $SUMS in
    "ERR "*) refuse "the release manifest: ${SUMS#ERR }" ;;
  esac
  set +f
  for _e in "$RELEASE"/* "$RELEASE"/.[!.]* "$RELEASE"/..?*; do
    set -f
    [ -e "$_e" ] || [ -L "$_e" ] || continue
    case " MANIFEST $EXES " in
      *" ${_e##*/} "*) ;;
      *) refuse "the release folder holds ${_e##*/}, which is neither MANIFEST nor one of the seven executables" ;;
    esac
  done
  set -f
  _ifs=$IFS
  IFS=$NL
  for _l in $SUMS; do
    _n=${_l%% *}
    if [ -L "$RELEASE/$_n" ] || [ ! -f "$RELEASE/$_n" ]; then
      refuse "the release folder has no regular file $_n"
    fi
    _h=$(sha256sum -- "$RELEASE/$_n") || refuse "the release file $_n: unreadable"
    [ "${_h%% *}" = "${_l#* }" ] || refuse "the release file $_n: its SHA-256 is not its manifest line's"
  done
  IFS=$_ifs
}

# --- the trust of --run's inputs ------------------------------------------------------
# An everyday user, an agent session above all, must not be able to change an
# input between the plan the owner read and the apply: every input of --run is
# a regular file of root's with one link and no group or other write, and every
# folder from / down to it is root's, not a link, and not writable by its group
# or others.

# abs_of PATH sets ABS to PATH as an absolute path: an absolute one as it is,
# a relative one (after any leading ./, with no empty, . or .. component) joined
# to the physical current folder. It is not a command substitution, so its
# refusal ends the script.
abs_of() {
  case $1 in
    /*)
      ABS=$1
      return 0
      ;;
  esac
  _r=$1
  while [ "${_r#./}" != "$_r" ]; do
    _r=${_r#./}
  done
  case $_r in
    '' | /* | */ | *//* | . | .. | ./* | ../* | */. | */.. | */./* | */../*)
      refuse "$1 is not an absolute path or a clean relative one: give it as an absolute path"
      ;;
  esac
  _r_cwd=$(pwd -P) || refuse "$1: the current folder is unreadable"
  ABS=${_r_cwd%/}/$_r
}

# chain_facts PATH (absolute) prints one line COMPONENT KIND UID MODE for each
# component from / down to PATH, in order: KIND is dir, file, link, other or
# missing, and UID and MODE are those of stat for a dir or a file, else - -. It
# refuses nothing; judge_chain judges what it prints.
chain_facts() {
  _w=
  _rest=${1#/}
  while :; do
    _here=${_w:-/}
    _k='other'
    _u=-
    _m=-
    if [ -L "$_here" ]; then
      _k='link'
    elif [ ! -e "$_here" ]; then
      _k='missing'
    elif [ -d "$_here" ]; then
      _k='dir'
    elif [ -f "$_here" ]; then
      _k='file'
    fi
    if [ "$_k" = dir ] || [ "$_k" = file ]; then
      if _st=$(stat -c '%u %a' -- "$_here" 2>/dev/null); then
        _u=${_st%% *}
        _m=${_st#* }
      else
        _k='other'
      fi
    fi
    printf '%s %s %s %s\n' "$_here" "$_k" "$_u" "$_m"
    [ -n "$_rest" ] || return 0
    case $_rest in
      */*)
        _w=$_w/${_rest%%/*}
        _rest=${_rest#*/}
        ;;
      *)
        _w=$_w/$_rest
        _rest=
        ;;
    esac
  done
}

# prog_chain: the judge of a chain of folders. Input: the planned folders, one
# per line, a line "=", then the facts of chain_facts. who is source or dest,
# path the folder judged. Output: "ok" or "ERR WHY".
prog_chain() {
  PROG=
  a 'BEGIN { sect = 1 }'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a 'function writable(m,   s, g, o) {'
  a '  s = m'
  a '  while (length(s) < 3) s = "0" s'
  a '  g = substr(s, length(s) - 1, 1) + 0'
  a '  o = substr(s, length(s), 1) + 0'
  a '  return (g % 4 >= 2 || o % 4 >= 2)'
  a '}'
  a '$0 == "=" { sect = 2; next }'
  a 'sect == 1 { if ($0 != "") planned[$0] = 1; next }'
  a '{'
  a '  nf++'
  a '  if (split($0, f, "[ ]") != 4 || f[1] == "" || f[2] == "" || f[3] == "" || f[4] == "") fail("a line of the facts is not PATH KIND UID MODE")'
  a '  if (f[2] !~ /^(dir|file|link|other|missing)$/) fail("a line of the facts has a kind that is not dir, file, link, other or missing")'
  a '  if ((f[2] == "dir" || f[2] == "file") && (f[3] !~ /^[0-9]+$/ || f[4] !~ /^[0-7]+$/ || length(f[4]) > 4)) fail("a line of the facts has no owner or mode")'
  a '  fp[nf] = f[1]; fk[nf] = f[2]; fu[nf] = f[3]; fm[nf] = f[4]'
  a '}'
  a 'END {'
  a '  if (bad) exit'
  a '  if (who != "source" && who != "dest") fail("the judge is neither source nor dest")'
  a '  if (substr(path, 1, 1) != "/" || (path != "/" && (path ~ /\/$/ || path ~ /\/\// || path ~ /\/\.\.?(\/|$)/))) fail("the path " path " is not a clean absolute path")'
  a '  nc = 1; comp[1] = "/"'
  a '  if (path != "/") {'
  a '    n = split(substr(path, 2), parts, "/"); cur = ""'
  a '    for (i = 1; i <= n; i++) { cur = cur "/" parts[i]; comp[++nc] = cur }'
  a '  }'
  a '  if (nf != nc) fail("the facts do not follow the path " path)'
  a '  for (i = 1; i <= nc; i++) if (fp[i] != comp[i]) fail("the facts do not follow the path " path)'
  a '  miss = 0'
  a '  for (i = 1; i <= nc; i++) {'
  a '    c = comp[i]; k = fk[i]'
  a '    if (k == "link") fail(c " is a link")'
  a '    if (k == "file" || k == "other") fail(c " is not a folder")'
  a '    if (k == "missing") {'
  a '      if (who != "dest") fail(c " is missing")'
  a '      miss = 1'
  a '    }'
  a '    if (miss) {'
  a '      if (!(c in planned)) fail(c " is missing: run phase base first")'
  a '      continue'
  a '    }'
  a '    if (who == "dest" && (c in planned)) continue'
  a '    if (fu[i] + 0 != 0) fail(c " is owned by " fu[i] ", not by root")'
  a '    if (writable(fm[i])) fail(c " can be written by its group or others (mode " fm[i] ")")'
  a '  }'
  a '  print "ok"'
  a '}'
}

# judge_chain WHO PATH FACTS: WHO is source (every component a folder of root's
# that neither its group nor others can write) or dest (the same, but a folder
# of PLANNED passes as it is, and a missing one only when it is planned too).
# PATH is the folder judged and FACTS what chain_facts printed for it. Returns
# 0, or sets ERR and returns 1. It reads nothing of the host.
judge_chain() {
  prog_chain
  _o=$({
    printf '%s' "$PLANNED"
    printf '=\n%s\n' "$3"
  } | awk -v who="$1" -v path="$2" "$PROG") || {
    ERR="the check of the folders of $2 failed"
    return 1
  }
  case $_o in
    ok) return 0 ;;
    "ERR "*) ERR=${_o#ERR } ;;
    *) ERR="the check of the folders of $2 gave no answer" ;;
  esac
  return 1
}

# trust_dir WHAT DIR: DIR (absolute) and every folder above it are root's, not
# links, and not writable by their group or others.
trust_dir() {
  case $2 in
    /*) ;;
    *) refuse "$1 $2 is not an absolute path: install it as INSTALL.md says" ;;
  esac
  _tf=$(chain_facts "$2")
  judge_chain source "$2" "$_tf" || refuse "$1 $2: $ERR: install it as INSTALL.md says"
}

# trust_file WHAT FILE: the file only; trust_input adds its folder.
trust_file() {
  if [ -L "$2" ] || [ ! -f "$2" ]; then
    refuse "$1 $2 is not a regular file of root's: install it as INSTALL.md says"
  fi
  _st=$(stat -c '%u %h %a' -- "$2") || refuse "$1 $2: unreadable"
  # shellcheck disable=SC2086  # three words: owner, links and mode
  set -- "$1" "$2" $_st
  if [ "$3" != 0 ] || [ "$4" != 1 ] || [ $((0$5 & 022)) -ne 0 ]; then
    refuse "$1 $2 is not root's own file with one link and no group or other write: install it as INSTALL.md says"
  fi
}
trust_input() {
  trust_file "$1" "$2"
  abs_of "$2"
  trust_dir "the folder of $1" "$(dir_of "$ABS")"
}

# trust_other_inputs: the instance and projects files, and the release folder
# with its manifest and the seven files.
trust_other_inputs() {
  [ -z "$INST_FILE" ] || trust_input 'the instance file' "$INST_FILE"
  [ -z "$PROJ_FILE" ] || trust_input 'the projects file' "$PROJ_FILE"
  if [ -n "$RELEASE" ]; then
    trust_dir 'the release folder' "$RELEASE"
    for _n in MANIFEST $EXES; do
      trust_file 'the release file' "$RELEASE/$_n"
    done
  fi
}

# --- the host rules of --run ------------------------------------------------------------
# mode_of PATH prints the permission bits of PATH in octal (stat -c %a).
mode_of() { stat -c %a -- "$1"; }

# has_entry DIR: the folder holds any entry.
has_entry() {
  set +f
  for _e in "$1"/* "$1"/.[!.]* "$1"/..?*; do
    set -f
    if [ -e "$_e" ] || [ -L "$_e" ]; then
      return 0
    fi
  done
  set -f
  return 1
}

# searchable WHAT PATH BITS refuses an existing folder on the way to PATH (from
# / down, PATH itself excluded) that others cannot search, and PATH itself
# when it is a folder without the BITS for others (1 search, 5 read and search).
searchable() {
  _w=/
  _rest=${2#/}
  while [ -d "$_w" ]; do
    _m=$(mode_of "$_w") || refuse "$1: $_w is unreadable"
    if [ "$_w" = "$2" ]; then
      [ $((0$_m & $3)) -eq "$3" ] || refuse "$1: others cannot read or search $_w (the dev executables run CheckHost as their own accounts)"
      return 0
    fi
    [ $((0$_m & 1)) -eq 1 ] || refuse "$1: others cannot search $_w (the dev executables run CheckHost as their own accounts)"
    [ -n "$_rest" ] || return 0
    _w=${_w%/}/${_rest%%/*}
    case $_rest in
      */*) _rest=${_rest#*/} ;;
      *) _rest= ;;
    esac
  done
}

# host_rules: the host rule of the mode, /tmp, and the tools.
host_rules() {
  if [ -L /tmp ] || [ ! -d /tmp ]; then
    refuse 'host: /tmp is not a folder'
  fi
  _st=$(stat -c '%u %a' /tmp) || refuse 'host: /tmp is unreadable'
  if [ "${_st%% *}" != 0 ] || [ $((0${_st#* } & 01000)) -eq 0 ]; then refuse "host: /tmp is not a folder of root's with the sticky bit"; fi
  for _t in $TOOLS; do
    command -v "$_t" >/dev/null 2>&1 || refuse "host: the tool $_t is not there"
  done
  _ifs=$IFS
  IFS=$NL
  if [ "$N_MODE" = release ]; then
    if [ -e "/$L_DEV_RESIDUE" ] || [ -L "/$L_DEV_RESIDUE" ]; then
      refuse "host: /$L_DEV_RESIDUE exists: the host was set up for a dev launch, and the release layout does not go there"
    fi
    _i=0
    for _l in $L_MARKERS; do
      _i=$((_i + 1))
      [ "$_i" -le 3 ] || break
      if [ -e "/${_l#* }" ] || [ -L "/${_l#* }" ]; then
        refuse "host: /${_l#* } exists: this is the authority host, and the managed layout never goes there"
      fi
    done
  else
    for _l in $L_MARKERS; do
      _k=${_l%% *}
      _m=/${_l#* }
      if [ "$_k" = dir ]; then
        searchable 'host' "$_m" 5
        if [ -d "$_m" ] && has_entry "$_m"; then
          refuse "host: $_m holds an entry: a production marker"
        fi
        if [ -L "$_m" ] || { [ -e "$_m" ] && [ ! -d "$_m" ]; }; then
          refuse "host: $_m is not a folder: a production marker"
        fi
      else
        searchable 'host' "$_m" 0
        if [ -e "$_m" ] || [ -L "$_m" ]; then
          refuse "host: $_m exists: a production marker"
        fi
      fi
    done
    for _d in "$N_LIB_DIR" "$N_CONFIG_DIR"; do
      if [ -L "$_d" ] || [ ! -d "$_d" ]; then
        refuse "host: $_d is missing: the dev deploy kit makes the dev folders once, and this is not the scratch machine until it has"
      fi
    done
  fi
  IFS=$_ifs
}

# traverse WHAT PATH MUST: every folder from / down to PATH is root's, not
# group- or other-writable, not a link, and searchable by others. A folder not
# there yet is made by the plan (MUST 0), or refused (MUST 1).
traverse() {
  _w=
  _rest=${2#/}
  while :; do
    _here=${_w:-/}
    if [ -L "$_here" ]; then
      refuse "step $SID: $_here is a link: $1"
    fi
    if [ ! -e "$_here" ]; then
      [ "$3" = 0 ] || refuse "step $SID: $_here is missing: run phase base first"
      return 0
    fi
    [ -d "$_here" ] || refuse "step $SID: $_here is not a folder: $1"
    _st=$(stat -c '%u %a' -- "$_here") || refuse "step $SID: $_here is unreadable"
    if [ "${_st%% *}" != 0 ] || [ $((0${_st#* } & 022)) -ne 0 ] || [ $((0${_st#* } & 1)) -ne 1 ]; then
      refuse "step $SID: $_here is not root's, can be written by its group or others, or cannot be searched by others: $1 (the kit never changes it: set it right by hand)"
    fi
    [ -n "$_rest" ] || return 0
    case $_rest in
      */*)
        _w=$_w/${_rest%%/*}
        _rest=${_rest#*/}
        ;;
      *)
        _w=$_w/$_rest
        _rest=
        ;;
    esac
  done
}

# --- the states of --run's steps --------------------------------------------------------
# Each state_ function sets STATE to do (the step changes the host) or already
# (the target is there in the form the step makes). A target there in any other
# form is different: the whole run is refused, and nothing changes. The kit
# never repairs, moves or deletes what it finds.
RUN=0
STATE=
SID=
PLANNED=
different() { refuse "step $SID is different: $*; nothing changed (an upgrade or a repair is not this kit's)"; }

# dest_chain PATH: every folder from / down to the folder of PATH is root's and
# not writable by its group or others, or is a folder an earlier step of this
# plan makes or found in its own form (PLANNED), or is missing and planned.
dest_chain() {
  _cd=$(dir_of "$1")
  _cf=$(chain_facts "$_cd")
  judge_chain dest "$_cd" "$_cf" || different "$ERR"
}

# --- the host's accounts and groups ----------------------------------------------------
# The one read of the host's accounts: the whole passwd and group databases,
# once, before the plan of --run is built. The judges below read only these two
# values, so --dry and --self-test never read the host. The kit judges
# accounts and groups from what the two listings give, so the host's name
# service file is read and judged first: a source that does not list its
# entries (a directory service) could hide an account that shares a number.
PW_DB=
GR_DB=
host_db() {
  rd "$NSSWITCH" 2>/dev/null || refuse 'host: /etc/nsswitch.conf cannot be read: nothing changed'
  judge_nss "$RB" || refuse "$ERR"
  PW_DB=$(getent passwd) || refuse 'host: getent passwd failed: nothing changed'
  GR_DB=$(getent group) || refuse 'host: getent group failed: nothing changed'
  if [ -z "$PW_DB" ] || [ -z "$GR_DB" ]; then
    refuse 'host: the account or the group database is empty: nothing changed'
  fi
}

# prog_nss: the awk program of judge_nss. Input: the bytes of nsswitch.conf.
# Output: "ok", or "ERR TEXT" for the first problem in file order. A word is
# printed only when it passed the word rule.
prog_nss() {
  PROG=
  a 'function fail(m) { print "ERR host: nsswitch.conf " m "; nothing changed"; bad = 1; exit }'
  a '{'
  a '  line = $0'
  a '  i = index(line, "#")'
  a '  if (i > 0) line = substr(line, 1, i - 1)'
  a '  c = index(line, ":")'
  a '  if (c == 0) next'
  a '  db = substr(line, 1, c - 1)'
  a '  gsub(/^[ \t]+/, "", db); gsub(/[ \t]+$/, "", db)'
  a '  if (db != "passwd" && db != "group" && db != "initgroups") next'
  a '  seen[db] = 1'
  a '  n = split(substr(line, c + 1), w, /[ \t]+/)'
  a '  ns = 0; open = 0'
  a '  for (k = 1; k <= n; k++) {'
  a '    x = w[k]'
  a '    if (x == "") continue'
  a '    if (open) { if (x ~ /\]$/) open = 0; continue }'
  a '    if (x ~ /^\[/) { if (x !~ /\]$/) open = 1; continue }'
  a '    if (x !~ /^[a-z][a-z0-9_]*$/) fail("names something for " db " that is not a source word")'
  a '    if (x != "files" && x != "systemd") fail("names the source " x " for " db ": the kit judges accounts and groups from files and systemd only")'
  a '    ns++'
  a '  }'
  a '  if (open) fail("names something for " db " that is not a source word")'
  a '  if (ns == 0) fail("names no source for " db)'
  a '}'
  a 'END {'
  a '  if (bad) exit'
  a '  if (!seen["passwd"]) fail("has no passwd line")'
  a '  if (!seen["group"]) fail("has no group line")'
  a '  print "ok"'
  a '}'
}

# judge_nss TEXT: TEXT is the bytes of nsswitch.conf. Returns 0 when passwd,
# group and any initgroups line name only the sources files and systemd (the
# actions in square brackets are skipped), or sets ERR and returns 1. It reads
# its argument only.
judge_nss() {
  prog_nss
  _o=$(printf '%s\n' "$1" | awk "$PROG") || {
    ERR='host: nsswitch.conf could not be judged; nothing changed'
    return 1
  }
  case $_o in
    "ERR "*)
      ERR=${_o#ERR }
      return 1
      ;;
    ok) return 0 ;;
  esac
  ERR='host: nsswitch.conf could not be judged; nothing changed'
  return 1
}

# prog_db: the first half of the judges' awk programs. Input: the passwd
# database, a line "=", then the group database. It collects the accounts (pn,
# pu, pg, ps by number, pc and px by name) and the groups (gn, gi, gm by number,
# gc and gx by name) and refuses a line that is not an entry.
prog_db() {
  PROG=
  a 'BEGIN { sect = 1; ns = split(shells, sh, " "); nw = split(gl, gw, ","); for (i = 1; i <= nw; i++) if (gw[i] != "") want[gw[i]] = 1 }'
  a 'function fail(m) { print "ERR " m; bad = 1; exit }'
  a '$0 == "=" { sect = 2; next }'
  a '$0 == "" { next }'
  a 'sect == 1 {'
  a '  if (split($0, f, ":") < 7 || f[1] == "" || f[3] !~ /^[0-9]+$/ || f[4] !~ /^[0-9]+$/) fail("the account database holds a line that is not a passwd entry")'
  a '  np++; pn[np] = f[1]; pu[np] = f[3] + 0; pg[np] = f[4] + 0; ps[np] = f[7]; pc[f[1]]++; px[f[1]] = np'
  a '  next'
  a '}'
  a '{'
  a '  if (split($0, f, ":") < 4 || f[1] == "" || f[3] !~ /^[0-9]+$/) fail("the group database holds a line that is not a group entry")'
  a '  ng++; gn[ng] = f[1]; gi[ng] = f[3] + 0; gm[ng] = f[4]; gc[f[1]]++; gx[f[1]] = ng'
  a '}'
}

# prog_account: the judge of one account n with the extra groups gl (a comma
# list) and the login shells shells. Output: "do", "already", or "ERR WHY".
prog_account() {
  prog_db
  a 'END {'
  a '  if (bad) exit'
  a '  if (np == 0 || ng == 0) fail("the account or the group database is empty")'
  a '  if (!(n in pc)) {'
  a '    if (n in gc) fail("a group " n " exists without its account")'
  a '    print "do"; exit'
  a '  }'
  a '  if (pc[n] != 1) fail("the account " n " is listed more than once")'
  a '  if (!(n in gc)) fail("the account " n " has no own group")'
  a '  if (gc[n] != 1) fail("the group " n " is listed more than once")'
  a '  i = px[n]; j = gx[n]'
  a '  if (gi[j] != pg[i]) fail("the primary group of " n " is not its own group")'
  a '  ok = 0'
  a '  for (k = 1; k <= ns; k++) if (sh[k] == ps[i]) ok = 1'
  a '  if (!ok) fail("the account " n " has the login shell " (ps[i] == "" ? "none" : ps[i]))'
  a '  if (pu[i] == 0) fail(n " has user number 0")'
  a '  if (pu[i] >= 61184 && pu[i] <= 65519) fail(n " has user number " pu[i] ", in the range of systemd dynamic users (61184 to 65519)")'
  a '  for (k = 1; k <= np; k++) if (k != i && pu[k] == pu[i]) fail(n " has user number " pu[i] ", which " pn[k] " has too")'
  a '  if (gi[j] == 0) fail("the group " n " has group number 0")'
  a '  for (k = 1; k <= ng; k++) if (k != j && gi[k] == gi[j]) fail("the group " n " has group number " gi[j] ", which the group " gn[k] " has too")'
  a '  for (k = 1; k <= np; k++) if (k != i && pg[k] == gi[j]) fail(pn[k] " has the group " n " as its primary group")'
  a '  nm = split(gm[j], m, ",")'
  a '  for (k = 1; k <= nm; k++) if (m[k] != "" && m[k] != n) fail("the group " n " lists " m[k] " as a member")'
  a '  for (k = 1; k <= ng; k++) {'
  a '    if (k == j) continue'
  a '    nm = split(gm[k], m, ",")'
  a '    for (l = 1; l <= nm; l++) if (m[l] == n) have[gn[k]] = 1'
  a '  }'
  a '  nh = 0; list = ""'
  a '  for (k = 1; k <= ng; k++) if (k != j && (gn[k] in have) && !(gn[k] in seen)) { seen[gn[k]] = 1; nh++; list = list (list == "" ? "" : ",") gn[k] }'
  a '  nwant = 0'
  a '  for (w in want) nwant++'
  a '  same = (nh == nwant)'
  a '  for (w in want) if (!(w in have)) same = 0'
  a '  if (!same) fail("the account " n " is in the groups " (list == "" ? "none" : list) ", not " (gl == "" ? "none" : gl))'
  a '  print "already"'
  a '}'
}

# prog_group: the judge of one group n whose members may be the accounts of gl
# (a comma list; "-" for none; "*" for members not judged). A member is a name
# in the group's list or an account with the group as its primary group.
prog_group() {
  prog_db
  a 'END {'
  a '  if (bad) exit'
  a '  if (np == 0 || ng == 0) fail("the account or the group database is empty")'
  a '  if (!(n in gc)) { print "do"; exit }'
  a '  if (gc[n] != 1) fail("the group " n " is listed more than once")'
  a '  j = gx[n]'
  a '  if (gi[j] == 0) fail("the group " n " has group number 0")'
  a '  for (k = 1; k <= ng; k++) if (k != j && gi[k] == gi[j]) fail("the group " n " has group number " gi[j] ", which the group " gn[k] " has too")'
  a '  if (gl != "*") {'
  a '    nm = split(gm[j], m, ",")'
  a '    for (k = 1; k <= np; k++) if (pg[k] == gi[j]) m[++nm] = pn[k]'
  a '    for (k = 1; k <= nm; k++) {'
  a '      if (m[k] == "") continue'
  a '      if (!(m[k] in want)) fail("the group " n " lists " m[k] " as a member")'
  a '    }'
  a '  }'
  a '  print "already"'
  a '}'
}

# judge_answer OUTPUT sets STATE (do or already) from an awk judge's output and
# returns 0, or sets ERR and returns 1.
judge_answer() {
  case $1 in
    "ERR "*)
      ERR=${1#ERR }
      return 1
      ;;
    do | already)
      STATE=$1
      return 0
      ;;
  esac
  ERR='the check gave no answer'
  return 1
}

# db_text prints the two databases for a judge, a line "=" between them.
db_text() { printf '%s\n=\n%s\n' "$PW_DB" "$GR_DB"; }

# judge_account NAME GROUPS: GROUPS is the comma list of the account's extra
# groups, or empty. Sets STATE to do or already and returns 0, or sets ERR and
# returns 1. It reads PW_DB and GR_DB only.
judge_account() {
  prog_account
  _o=$(db_text | awk -v n="$1" -v gl="${2:-}" -v shells="$SHELLS" "$PROG") || {
    ERR="the check of the account $1 failed"
    return 1
  }
  judge_answer "$_o"
}

# judge_group NAME MEMBERS: MEMBERS is the comma list of the accounts that may
# be members, - for none, * for members not judged.
judge_group() {
  prog_group
  _o=$(db_text | awk -v n="$1" -v gl="${2:--}" "$PROG") || {
    ERR="the check of the group $1 failed"
    return 1
  }
  judge_answer "$_o"
}

state_group() {
  judge_group "$@" || different "$ERR"
}

state_account() {
  judge_account "$@" || different "$ERR"
}

# pw_ids NAME sets IDS to UID:GID of the one account NAME of PW_DB, or returns
# 1 when it is not listed exactly once.
pw_ids() {
  IDS=
  _pn=0
  _pifs=$IFS
  IFS=$NL
  for _pl in $PW_DB; do
    case $_pl in
      "$1":*)
        _pn=$((_pn + 1))
        IDS=${_pl#*:*:}
        IDS=${IDS%:*:*:*}
        ;;
    esac
  done
  IFS=$_pifs
  [ "$_pn" -eq 1 ]
}

# folder_is PATH OWNER GROUP MODE: 0 there in that form, 1 absent, 2 other
# (WHY says how).
folder_is() {
  if [ -L "$1" ]; then
    WHY="$1 is a link"
    return 2
  fi
  [ -e "$1" ] || return 1
  if [ ! -d "$1" ]; then
    WHY="$1 is not a folder"
    return 2
  fi
  _st=$(stat -c '%U %G %a' -- "$1") || {
    WHY="$1 is unreadable"
    return 2
  }
  _m=$4
  while [ "${_m#0}" != "$_m" ]; do _m=${_m#0}; done
  if [ "$_st" != "$2 $3 $_m" ]; then
    WHY="$1 is $_st, not $2 $3 $_m"
    return 2
  fi
  return 0
}

state_folder() {
  dest_chain "$1"
  if folder_is "$@"; then
    STATE=already
  elif [ $? = 1 ]; then
    STATE='do'
  else
    different "$WHY"
  fi
  PLANNED=$PLANNED$1$NL
}

# state_file PATH OWNER GROUP MODE: the text is T.
state_file() {
  dest_chain "$1"
  if [ -L "$1" ]; then
    different "$1 is a link"
  fi
  if [ ! -e "$1" ]; then
    STATE='do'
    return 0
  fi
  [ -f "$1" ] || different "$1 is not a regular file"
  _st=$(stat -c '%U %G %a %s' -- "$1") || different "$1 is unreadable"
  _m=${4#0}
  [ "${_st% *}" = "$2 $3 $_m" ] || different "$1 is ${_st% *}, not $2 $3 $_m"
  rd "$1" 2>/dev/null || different "$1 is unreadable"
  if [ "${#RB}" -ne "${_st##* }" ] || [ "$RB" != "$T" ]; then
    different "$1 holds other bytes than the plan's"
  fi
  STATE=already
}

# state_tmpfiles: the folders of the tmpfiles text T. A folder of an earlier d
# line of the same text counts as planned for the check of the next one.
state_tmpfiles() {
  STATE=already
  _saved=$PLANNED
  _ifs=$IFS
  IFS=$NL
  for _l in $T; do
    case $_l in
      'd '*) ;;
      *) continue ;;
    esac
    IFS=' '
    # shellcheck disable=SC2086  # d PATH MODE USER GROUP -
    set -- $_l
    IFS=$NL
    dest_chain "$2"
    PLANNED=$PLANNED$2$NL
    if folder_is "$2" "$4" "$5" "$3"; then
      :
    elif [ $? = 1 ]; then
      STATE='do'
    else
      different "$WHY"
    fi
  done
  IFS=$_ifs
  PLANNED=$_saved
}

state_sysctl() {
  _y=$(cat -- "$YAMA" 2>/dev/null) || different 'Yama is not in this kernel'
  case $_y in
    '' | *[!0-9]*) different "Yama reads $_y" ;;
  esac
  if [ "$_y" -ge 2 ]; then STATE=already; else STATE='do'; fi
}

# state_exe PATH HEX
state_exe() {
  dest_chain "$1"
  if [ -L "$1" ]; then
    different "$1 is a link"
  fi
  if [ ! -e "$1" ]; then
    STATE='do'
    return 0
  fi
  [ -f "$1" ] || different "$1 is not a regular file"
  _st=$(stat -c '%U %G %a' -- "$1") || different "$1 is unreadable"
  [ "$_st" = 'root root 755' ] || different "$1 is $_st, not root root 755"
  _h=$(sha256sum -- "$1") || different "$1 is unreadable"
  [ "${_h%% *}" = "$2" ] || different "$1 has another SHA-256 than the release's"
  STATE=already
}

# need_accounts: the accounts and groups of phase base are there as it made
# them (instance.preflight).
need_accounts() {
  for _g in "$N_HOMEGATE_GROUP:$N_DAEMON_USER" "$N_LAUNCH_GROUP:$N_DAEMON_USER" "$N_DESK_GROUP:*"; do
    state_group "${_g%%:*}" "${_g#*:}"
    [ "$STATE" = already ] || refuse "step $SID: the group ${_g%%:*} is missing: run phase base first"
  done
  state_account "$N_HOME_USER" ''
  [ "$STATE" = already ] || refuse "step $SID: the account $N_HOME_USER is missing: run phase base first"
  state_account "$N_DAEMON_USER" "$N_HOMEGATE_GROUP,$N_LAUNCH_GROUP"
  [ "$STATE" = already ] || refuse "step $SID: the account $N_DAEMON_USER is missing: run phase base first"
}

# need_ids: the daemon ids of the instance file and the holder and workload ids
# of the projects file are the host's (files.instance and files.projects).
need_ids() {
  if [ -n "$INST_FILE" ]; then
    pw_ids "$N_DAEMON_USER" || refuse "step $SID: the account $N_DAEMON_USER is missing or listed twice"
    [ "UID ${IDS%%:*}${NL}GID ${IDS#*:}" = "$INST_IDS" ] || refuse "step $SID: daemon-uid and daemon-gid of the instance file are not the ids of $N_DAEMON_USER ($IDS)"
  fi
  if [ -n "$PROJ_FILE" ]; then
    _ifs=$IFS
    IFS=$NL
    for _l in $PROJ_ACCOUNTS; do
      IFS=' '
      # shellcheck disable=SC2086  # ACCOUNT USER UID GID
      set -- $_l
      IFS=$NL
      pw_ids "$2" || refuse "step $SID: the account $2 of the projects file is missing or listed twice: run phase project first"
      [ "$IDS" = "$3:$4" ] || refuse "step $SID: the projects file gives $2 the ids $3:$4, the host $IDS"
    done
    IFS=$_ifs
  fi
}

# --- the plan --------------------------------------------------------------------
# A plan is a list of steps. Each step is "step ID TARGET" (with ": do" or
# ": already" under --run), then indented lines: "  run: COMMAND" (the exact
# command), "  file: PATH OWNER GROUP MODE" with the file's text as "  | LINE"
# lines, or "  check: WHAT". DO lists the do steps for the apply.
PLAN=
DO=
p() { PLAN=$PLAN$1$NL; }
step() {
  if [ "$RUN" = 1 ]; then
    p "step $1 $2: $STATE"
  else
    p "step $1 $2"
  fi
}

# rstep ID TARGET COMMAND...: a step that runs one command.
rstep() {
  _id=$1 _tg=$2
  shift 2
  step "$_id" "$_tg"
  p "  run: $*"
  [ "$STATE" != 'do' ] || DO="${DO}r $_id $*$NL"
}

# fstep ID PATH OWNER GROUP MODE: a step that writes the text of ID.
fstep() {
  SID=$1
  text_for "$1"
  [ "$RUN" = 0 ] || state_file "$2" "$3" "$4" "$5"
  step "$1" "$2"
  p "  file: $2 $3 $4 $5"
  _rest=$T
  while [ -n "$_rest" ]; do
    p "  | ${_rest%%"$NL"*}"
    _rest=${_rest#*"$NL"}
  done
  [ "$STATE" != 'do' ] || DO="${DO}f $1 $2 $3 $4 $5$NL"
}

# cstep ID TARGET WHAT...: a step that checks the host, one check line each.
# Under --run the caller has made the checks: a check that fails refuses the
# run, so a check step that is printed holds (already).
cstep() {
  STATE=already
  step "$1" "$2"
  shift 2
  for _c in "$@"; do
    p "  check: $_c"
  done
}

# pick_shell sets SHELL_LOGIN to the first nologin that is a regular executable
# file, or /bin/false.
pick_shell() {
  for SHELL_LOGIN in $SHELLS; do
    if [ -f "$SHELL_LOGIN" ] && [ -x "$SHELL_LOGIN" ]; then
      return 0
    fi
  done
}

# group_step ID NAME MEMBERS: MEMBERS as for judge_group.
group_step() {
  SID=$1
  [ "$RUN" = 0 ] || state_group "$2" "$3"
  rstep "$1" "$2" groupadd --system "$2"
}

# account_step ID NAME [GROUPS]: the one form of every account the kit makes.
account_step() {
  SID=$1
  [ "$RUN" = 0 ] || state_account "$2" "${3:-}"
  if [ -n "${3:-}" ]; then
    rstep "$1" "$2" useradd --system --user-group --no-create-home --home-dir / --shell "$SHELL_LOGIN" --groups "$3" "$2"
  else
    rstep "$1" "$2" useradd --system --user-group --no-create-home --home-dir / --shell "$SHELL_LOGIN" "$2"
  fi
}

# folder_step ID PATH OWNER GROUP MODE
folder_step() {
  SID=$1
  [ "$RUN" = 0 ] || state_folder "$2" "$3" "$4" "$5"
  rstep "$1" "$2" install -d -o "$3" -g "$4" -m "$5" "$2"
}

# tmpfiles_step ID FILE-STEP PATH: systemd-tmpfiles makes the folders of a file.
tmpfiles_step() {
  SID=$1
  if [ "$RUN" = 1 ]; then
    text_for "$2"
    state_tmpfiles
  fi
  rstep "$1" "$3" systemd-tmpfiles --create "$3"
}

plan_base() {
  SID=base.preflight
  if [ "$N_MODE" = release ]; then
    cstep base.preflight host \
      "absent: /$L_DEV_RESIDUE (the dev residue: a host set up for a dev launch)" \
      "absent: the authority host's markers (the managed layout never goes there): $(markers 3)" \
      "/tmp is a folder of root's with the sticky bit" \
      "the tools are there: $TOOLS"
  else
    cstep base.preflight host \
      "no production marker: $(markers 9)" \
      "every folder on the way to a marker can be searched by others, and a dir marker read" \
      "present: $N_LIB_DIR and $N_CONFIG_DIR (the dev deploy kit's one-time folders)" \
      "/tmp is a folder of root's with the sticky bit" \
      "the tools are there: $TOOLS"
  fi
  p "  owner: write $N_RENDER_ANCHOR_PINS as root and allow inbound TCP port $N_ANCHOR_LISTEN_PORT from $N_AUTHORITY_IP only."
  group_step base.group.homegate "$N_HOMEGATE_GROUP" "$N_DAEMON_USER"
  group_step base.group.launch "$N_LAUNCH_GROUP" "$N_DAEMON_USER"
  group_step base.group.desk "$N_DESK_GROUP" '*'
  group_step base.group.render-gate "$N_RENDER_GATE_GROUP" -
  account_step base.account.home "$N_HOME_USER"
  account_step base.account.daemon "$N_DAEMON_USER" "$N_HOMEGATE_GROUP,$N_LAUNCH_GROUP"
  account_step base.account.render "$N_RENDER_USER"
  account_step base.account.render-witness "$N_RENDER_WITNESS_USER"
  account_step base.account.render-anchor-relay "$N_RENDER_ANCHOR_RELAY_USER"
  account_step base.account.render-egress "$N_RENDER_EGRESS_USER"
  folder_step base.folder.lib "$N_LIB_DIR" root root 0755
  folder_step base.folder.config "$N_CONFIG_DIR" root root 0755
  folder_step base.folder.launcher-config "$LAUNCHER_CONFIG" root root 0755
  folder_step base.folder.instances "$N_LAUNCHER_INSTANCES" root root 0755
  folder_step base.folder.home-config "$HOME_CONFIG_DIR" root root 0755
  # The render packs are root's: the broker reads them and never writes them.
  # The folder is made empty; the owner installs every pack by hand.
  folder_step base.folder.render-packs "$N_RENDER_PACKS" root root 0755
  folder_step base.folder.home-root "$N_HOME_ROOT" "$N_HOME_USER" "$N_HOME_USER" 0700
  folder_step base.folder.home-state "$N_HOME_ROOT/state" "$N_HOME_USER" "$N_HOME_USER" 0700
  folder_step base.folder.home-records "$N_HOME_RECORDS" "$N_HOME_USER" "$N_HOME_USER" 0700
  folder_step base.folder.daemon-state "$N_DAEMON_STATE" "$N_DAEMON_USER" "$N_DAEMON_USER" 0700
  folder_step base.folder.render-state "$N_RENDER_STATE" "$N_RENDER_USER" "$N_RENDER_USER" 0700
  folder_step base.folder.render-witness-state "$N_RENDER_WITNESS_STATE" "$N_RENDER_WITNESS_USER" "$N_RENDER_WITNESS_USER" 0700
  SID=base.traverse
  if [ "$RUN" = 1 ]; then
    traverse 'the launcher and the holder walk it' "$N_LIB_DIR" 0
    traverse 'the launcher and the holder walk it' "$N_LAUNCHER_INSTANCES" 0
  fi
  cstep base.traverse folders \
    "every folder from / down to $N_LIB_DIR is root's, not group- or other-writable, not a link, and searchable by others" \
    "the same for every folder from / down to $N_LAUNCHER_INSTANCES"
  fstep base.file.tmpfiles "$TMPFILES_BASE" root root 0644
  tmpfiles_step base.tmpfiles base.file.tmpfiles "$TMPFILES_BASE"
  fstep base.file.sysctl "$SYSCTL_FILE" root root 0644
  SID=base.sysctl
  [ "$RUN" = 0 ] || state_sysctl
  rstep base.sysctl "$SYSCTL_FILE" sysctl -p "$SYSCTL_FILE"
  fstep base.file.vsock-module "$VSOCK_MODULE_FILE" root root 0644
  fstep base.file.vsock-sysctl "$VSOCK_SYSCTL_FILE" root root 0644
  fstep base.unit.top-slice "$UNIT_DIR/$TOP_SLICE" root root 0644
  fstep base.unit.home "$UNIT_DIR/$N_HOME_UNIT" root root 0644
  fstep base.unit.launcher-socket "$UNIT_DIR/$N_LAUNCHER_SOCKET" root root 0644
  fstep base.unit.launcher "$UNIT_DIR/$N_LAUNCHER_UNIT" root root 0644
  fstep base.unit.render-socket "$UNIT_DIR/$N_RENDER_SOCKET_UNIT" root root 0644
  fstep base.unit.render-operator-socket "$UNIT_DIR/$N_RENDER_OPERATOR_SOCKET_UNIT" root root 0644
  fstep base.unit.render "$UNIT_DIR/$N_RENDER_UNIT" root root 0644
  fstep base.unit.render-witness-socket "$UNIT_DIR/$N_RENDER_WITNESS_SOCKET_UNIT" root root 0644
  fstep base.unit.render-witness "$UNIT_DIR/$N_RENDER_WITNESS_UNIT" root root 0644
  fstep base.unit.render-anchor-relay "$UNIT_DIR/$N_RENDER_ANCHOR_RELAY_UNIT" root root 0644
  fstep base.unit.render-egress-socket "$UNIT_DIR/$N_RENDER_EGRESS_SOCKET_UNIT" root root 0644
  fstep base.unit.render-egress "$UNIT_DIR/$N_RENDER_EGRESS_UNIT" root root 0644
}

# markers N prints the first N markers of L_MARKERS as absolute paths.
markers() {
  _ifs=$IFS
  IFS=$NL
  _i=0
  _o=
  for _l in $L_MARKERS; do
    _i=$((_i + 1))
    [ "$_i" -le "$1" ] || break
    _o="$_o${_o:+, }${_l%% *} /${_l#* }"
  done
  IFS=$_ifs
  printf '%s\n' "$_o"
}

plan_project() {
  account_step project.account.holder "$N_HOLDER_PREFIX$NUMBER"
  account_step project.account.workload "$N_WORKLOAD_PREFIX$NUMBER"
}

plan_instance() {
  SID=instance.preflight
  [ "$RUN" = 0 ] || need_accounts
  cstep instance.preflight accounts \
    "the accounts $N_DAEMON_USER and $N_HOME_USER and the groups $N_HOMEGATE_GROUP, $N_LAUNCH_GROUP and $N_DESK_GROUP exist as phase base made them"
  fstep instance.file.tmpfiles "$TMPFILES_INST" root root 0644
  tmpfiles_step instance.tmpfiles instance.file.tmpfiles "$TMPFILES_INST"
  fstep instance.unit.slice "$UNIT_DIR/$INST_SLICE" root root 0644
  fstep instance.unit.desk-socket "$UNIT_DIR/$N_DESK_SOCKET_UNIT" root root 0644
  fstep instance.unit.admin-socket "$UNIT_DIR/$N_ADMIN_SOCKET_UNIT" root root 0644
  fstep instance.unit.daemon "$UNIT_DIR/$N_DAEMON_UNIT" root root 0644
}

plan_files() {
  SID=files.instance
  [ "$RUN" = 0 ] || need_ids
  [ -z "$INST_FILE" ] || fstep files.instance "$N_LAUNCHER_INSTANCES/$INST.conf" root root 0644
  [ -z "$PROJ_FILE" ] || fstep files.projects "$N_LAUNCHER_PROJECTS" root root 0644
  SID=files.traverse
  if [ "$RUN" = 1 ]; then
    traverse 'the holder reads the instance file as its own account' "$N_LAUNCHER_INSTANCES" 1
    traverse 'the launcher reads the projects file' "$PROJECTS_DIR" 1
  fi
  cstep files.traverse folders \
    "every folder from / down to $N_LAUNCHER_INSTANCES and to $PROJECTS_DIR is root's, not group- or other-writable, not a link, and searchable by others"
}

plan_trust() {
  cstep trust.manifest "$RELEASE/MANIFEST" \
    "MANIFEST is seven lines HEX  NAME, in the order $EXES" \
    "$RELEASE holds exactly those seven regular files and MANIFEST" \
    "each file's SHA-256 is its line's"
  SID=trust.traverse
  if [ "$RUN" = 1 ]; then
    traverse 'the launcher and the holder walk it' "$N_LIB_DIR" 1
  fi
  cstep trust.traverse folders \
    "every folder from / down to $N_LIB_DIR is root's, not group- or other-writable, not a link, and searchable by others"
  _ifs=$IFS
  IFS=$NL
  for _l in $SUMS; do
    IFS=$_ifs
    _n=${_l%% *}
    SID=trust.exe.$_n
    [ "$RUN" = 0 ] || state_exe "$N_LIB_DIR/$_n" "${_l#* }"
    step "trust.exe.$_n" "$N_LIB_DIR/$_n"
    p "  run: install -o root -g root -m 0755 $RELEASE/$_n $N_LIB_DIR/$_n"
    p "  sha256 ${_l#* }"
    [ "$STATE" != 'do' ] || DO="${DO}e trust.exe.$_n ${_l#* } install -o root -g root -m 0755 $RELEASE/$_n $N_LIB_DIR/$_n$NL"
    IFS=$NL
  done
  IFS=$_ifs
  fstep trust.file.digests "$N_LAUNCHER_DIGESTS" root root 0644
}

# build_plan sets PLAN to the plan of PHASE, DO to its do steps and DIGEST to
# the SHA-256 of the plan's bytes.
build_plan() {
  PLAN=
  DO=
  PLANNED=
  STATE=
  [ "$RUN" = 0 ] || host_db
  pick_shell
  case $PHASE in
    base) plan_base ;;
    project) plan_project ;;
    instance) plan_instance ;;
    files) plan_files ;;
    trust) plan_trust ;;
  esac
  DIGEST=$(printf '%s' "$PLAN" | sha256sum)
  DIGEST=${DIGEST%% *}
}

# --- the apply ----------------------------------------------------------------------
# dispatch COMMAND ARG...: the closed list of the programs the apply runs. The
# arguments come from the names file, whose grammar keeps them free of blanks
# and glob characters, and globbing is off.
dispatch() {
  _c=$1
  shift
  case $_c in
    groupadd) groupadd "$@" ;;
    useradd) useradd "$@" ;;
    install) install "$@" ;;
    systemd-tmpfiles) systemd-tmpfiles "$@" ;;
    sysctl) sysctl "$@" ;;
    *) return 1 ;;
  esac
}

WD=
cleanup() {
  if [ -n "$WD" ]; then
    rm -rf -- "$WD"
    WD=
  fi
}

# apply_failed ID: the run stops at once and names what it applied.
apply_failed() {
  say "failed $1: nothing after it was applied; applied before it:${APPLIED:- nothing}"
  say 'A new run sees the applied steps as already. Read the error above, set the host right by hand, and run the phase again.'
  exit 1
}

# apply_plan applies the do steps of DO in order. File texts go to a private
# folder under umask 077 and are put in place by install.
apply_plan() {
  trap cleanup EXIT
  trap 'exit 1' HUP INT TERM
  WD=$(mktemp -d /tmp/ataniq-install.XXXXXXXX) || refuse 'mktemp failed: nothing changed'
  APPLIED=
  _n=0
  _ifs=$IFS
  IFS=$NL
  for _l in $DO; do
    IFS=' '
    # shellcheck disable=SC2086  # KIND ID ARGS: words free of blanks and globs
    set -- $_l
    IFS=$NL
    _k=$1 _id=$2
    shift 2
    case $_k in
      f)
        _n=$((_n + 1))
        text_for "$_id"
        printf '%s' "$T" >"$WD/$_n" || apply_failed "$_id"
        dispatch install -o "$2" -g "$3" -m "$4" "$WD/$_n" "$1" || apply_failed "$_id"
        ;;
      e)
        _x=$1
        shift
        dispatch "$@" || apply_failed "$_id"
        _h=$(sha256sum -- "$9") || apply_failed "$_id"
        [ "${_h%% *}" = "$_x" ] || apply_failed "$_id"
        ;;
      *) dispatch "$@" || apply_failed "$_id" ;;
    esac
    APPLIED="$APPLIED $_id"
    say "done $_id"
  done
  IFS=$_ifs
  cleanup
}

# --- the owner's next steps --------------------------------------------------------
# Printed after the plan, outside its digest. The kit never runs them.
next_steps() {
  say '== by hand, for the owner'
  say 'The kit never runs these. Each is yours, in this order, when its time comes.'
  case $PHASE in
    base) next_base ;;
    project) next_project ;;
    instance) next_instance ;;
    files) next_files ;;
    trust) next_trust ;;
  esac
  say "- After any step that writes a unit file, reload the system manager: systemctl daemon-reload"
  say "- Never enable or start $N_DESK_SOCKET_UNIT, $N_ADMIN_SOCKET_UNIT or $N_DAEMON_UNIT before the daemon's managed run exists (today run --managed ends in managed-not-ready): a connection to either socket starts the daemon."
}

next_base() {
  if [ "$N_MODE" = release ]; then
    say "- Install the trust root next, from a verified root-owned copy of the reviewed release ($N_LIB_DIR is empty until then; its seven executables, in the order of the manifest: $EXES): $ME --run --names FILE --phase trust --release DIR"
  else
    say "- The dev deploy kit (qualification/devlaunch/) installs the dev executables in $N_LIB_DIR and their digests; this kit does not."
  fi
  say "- The two vsock files ($VSOCK_MODULE_FILE, $VSOCK_SYSCTL_FILE) take effect at the next boot: the kit loads no module and sets no value. Reboot before the first managed lead, then $VSOCK_MODE_PROC must read local. The kernel keeps the first value written until a reboot."
  next_init
  say "- Then the home: docs/home.md, Managed serving, with --config $N_HOME_CONFIG (state root $N_HOME_ROOT/state, binding folder $N_HOME_RECORDS); the home's config file and $N_MANAGED_CONFIG are yours to write."
  say "- Then phase project once per project: $ME --run --names FILE --phase project --number NN"
  say "- Then phase files: $ME --run --names FILE --phase files --instance INST16 --instance-file FILE --projects-file FILE"
  say "- Enable and start the launcher's socket and the home once the home is configured: systemctl enable --now $N_LAUNCHER_SOCKET $N_HOME_UNIT"
  say "- Leave the render broker's units disabled and stopped ($N_RENDER_SOCKET_UNIT, $N_RENDER_OPERATOR_SOCKET_UNIT, $N_RENDER_UNIT, $N_RENDER_WITNESS_SOCKET_UNIT, $N_RENDER_WITNESS_UNIT, $N_RENDER_ANCHOR_RELAY_UNIT): $N_LIB_DIR holds no $N_RENDER_EXE or $N_RENDER_WITNESS_EXE yet, and the group $N_RENDER_GATE_GROUP has no member."
  say "- Leave the egress proxy's units disabled and stopped ($N_RENDER_EGRESS_SOCKET_UNIT, $N_RENDER_EGRESS_UNIT) until $N_LIB_DIR holds a $N_RENDER_EXE whose managed network policy has an egress proxy."
  say "- A provider key enters the broker only through its operator socket $RENDER_OPERATOR_PATH, root's alone, as an enter_key request. Run systemd-ask-password 'Key:' | $N_LIB_DIR/$N_RENDER_EXE key enter LABEL. The command reads one line from a pipe or regular file and refuses a terminal before reading. Never pass the key as an argument. Restart the broker after the first key enters. The kit never writes a key."
  say "- The render packs are yours: install each pack by hand as root as a folder in $N_RENDER_PACKS, every folder and file root's, none writable by its group or others, no link and no file with a second link. The kit makes the folder empty and never installs a pack."
  say "- The render gate peers file is yours: before the broker first starts, write $N_RENDER_GATE_PEERS by hand as root, a regular file of root's with one link and mode 0644, naming the peers the gate admits (an empty peers list admits no one). The kit never makes or writes it."
  say "- The desk account ($N_DESK_USER), its sshd block, its key, desk.conf and its desk map line are the desk kit's: deploy/ai-host/desk/README.md, never this kit."
  if [ "$N_MODE" = release ]; then
    say '- At the end of sitting S5, run the read-only checks svc-users.sh --check and desk-kit.sh --check as their READMEs say.'
  fi
}

next_init() {
  say "- As the account $N_DAEMON_USER, make the daemon's state: $N_LIB_DIR/$N_DAEMON_EXE init --managed --state-dir $N_DAEMON_STATE"
  say "- As the account $N_DAEMON_USER, read its identity: $N_LIB_DIR/$N_DAEMON_EXE identity export --state-dir $N_DAEMON_STATE (the first 16 hex digits of its authority are the instance, INST16)."
  say "- Then phase instance: $ME --run --names FILE --phase instance --instance INST16"
}

next_project() {
  say "- Write the project's line in $N_LAUNCHER_PROJECTS with phase files: holder=$N_HOLDER_PREFIX$NUMBER:UID:GID workload=$N_WORKLOAD_PREFIX$NUMBER:UID:GID, the numbers getent passwd gives."
}

next_instance() {
  say "daemon_cgroup $DAEMON_CGROUP"
  say "- That is the daemon's control group: the home's client enroll --cgroup and the instance file's daemon-cgroup take it."
  say "- The desk socket is $DESK_PATH, the root admin socket $ADMIN_PATH, and the instance's slice $INST_SLICE."
  say "- Bounds of CPU and memory for the leads go in a drop-in of $INST_SLICE, as INSTALL.md says."
  say "- When the managed run exists: systemctl enable --now $N_DESK_SOCKET_UNIT $N_ADMIN_SOCKET_UNIT, and the daemon starts at the first connection."
}

next_files() {
  say "- The holder reads $N_LAUNCHER_INSTANCES/$INST.conf as its own account: the kit made it 0644 in folders others can search. A later change of either file is yours, by hand (this kit refuses a file that is there in another form)."
}

next_trust() {
  next_init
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

# st_read FILE sets RB to the bytes of a regular file of the kit's own, or
# returns 1 (a link, a missing file, or one that is not a regular file).
st_read() {
  if [ -L "$1" ] || [ ! -f "$1" ]; then
    return 1
  fi
  rd "$1" 2>/dev/null
}

# st_accounts judges each case of install-self-test/accounts/: the files
# passwd, group, check (one line: account NAME GROUPS, - for no extra group, or
# group NAME MEMBERS) and expected.txt, which holds the outcome and one LF:
# state do, state already, or refused: and the judge's text.
st_accounts() {
  set +f
  for _c in "$KIT"/install-self-test/accounts/*; do
    set -f
    _x=$_c/expected.txt
    st_read "$_c/passwd" || {
      st_bad "$_x: $_c/passwd is missing, a link, or not a regular file"
      continue
    }
    PW_DB=${RB%"$NL"}
    st_read "$_c/group" || {
      st_bad "$_x: $_c/group is missing, a link, or not a regular file"
      continue
    }
    GR_DB=${RB%"$NL"}
    st_read "$_c/check" || {
      st_bad "$_x: $_c/check is missing, a link, or not a regular file"
      continue
    }
    _chk=${RB%"$NL"}
    st_read "$_x" || {
      st_bad "$_x: missing, a link, or not a regular file"
      continue
    }
    _want=$RB
    # shellcheck disable=SC2086  # KIND NAME LIST: words free of blanks and globs
    set -- $_chk
    if [ $# -ne 3 ]; then
      st_bad "$_x: the check line is not KIND NAME LIST"
      continue
    fi
    case $1 in
      account)
        _l=$3
        [ "$_l" != - ] || _l=
        if judge_account "$2" "$_l"; then _got="state $STATE"; else _got="refused: $ERR"; fi
        ;;
      group)
        if judge_group "$2" "$3"; then _got="state $STATE"; else _got="refused: $ERR"; fi
        ;;
      *)
        st_bad "$_x: the check line is neither account nor group"
        continue
        ;;
    esac
    if [ "$_want" = "$_got$NL" ]; then
      st_ok "account ${_c##*/}"
    else
      st_bad "$_x: the outcome is: $_got"
    fi
  done
  set -f
  PW_DB=
  GR_DB=
}

# st_nss judges each case of install-self-test/nss/: the files nsswitch.conf
# and expected.txt, which holds ok, or refused: and the judge's text, and one
# LF.
st_nss() {
  set +f
  for _c in "$KIT"/install-self-test/nss/*; do
    set -f
    _x=$_c/expected.txt
    st_read "$_c/nsswitch.conf" || {
      st_bad "$_x: $_c/nsswitch.conf is missing, a link, or not a regular file"
      continue
    }
    _txt=$RB
    st_read "$_x" || {
      st_bad "$_x: missing, a link, or not a regular file"
      continue
    }
    _want=$RB
    if judge_nss "$_txt"; then _got=ok; else _got="refused: $ERR"; fi
    if [ "$_want" = "$_got$NL" ]; then
      st_ok "nss ${_c##*/}"
    else
      st_bad "$_x: the outcome is: $_got"
    fi
  done
  set -f
}

# st_chains judges each case of install-self-test/chains/: the files facts
# (what chain_facts would print, PATH KIND UID MODE one blank apart), check (one
# line: source DIR, or dest PATH and the planned folders; the folder judged is
# the one of PATH) and expected.txt: ok, or refused: and the judge's text, and
# one LF.
st_chains() {
  set +f
  for _c in "$KIT"/install-self-test/chains/*; do
    set -f
    _x=$_c/expected.txt
    st_read "$_c/facts" || {
      st_bad "$_x: $_c/facts is missing, a link, or not a regular file"
      continue
    }
    _fx=${RB%"$NL"}
    st_read "$_c/check" || {
      st_bad "$_x: $_c/check is missing, a link, or not a regular file"
      continue
    }
    _chk=${RB%"$NL"}
    st_read "$_x" || {
      st_bad "$_x: missing, a link, or not a regular file"
      continue
    }
    _want=$RB
    # shellcheck disable=SC2086  # KIND PATH [FOLDER...]: words free of blanks and globs
    set -- $_chk
    PLANNED=
    case ${1:-}:$# in
      source:2) _dir=$2 ;;
      dest:[2-9] | dest:[1-9][0-9])
        _dir=$(dir_of "$2")
        _kind=$1
        shift 2
        for _p in "$@"; do
          PLANNED=$PLANNED$_p$NL
        done
        set -- "$_kind"
        ;;
      *)
        st_bad "$_x: the check line is not source DIR or dest PATH [FOLDER...]"
        continue
        ;;
    esac
    if judge_chain "$1" "$_dir" "$_fx"; then _got=ok; else _got="refused: $ERR"; fi
    PLANNED=
    if [ "$_want" = "$_got$NL" ]; then
      st_ok "chain ${_c##*/}"
    else
      st_bad "$_x: the outcome is: $_got"
    fi
  done
  set -f
}

# st_render_plan MODE compares the render broker's steps of the base plan just
# built (each step whose ID starts base.group.render, base.account.render,
# base.folder.render or base.unit.render, with its lines) with
# install-self-test/render-plan/MODE.txt. The login shell
# the host offers is written @nologin@, so the golden holds on any host.
st_render_plan() {
  _g=$KIT/install-self-test/render-plan/$1.txt
  PROG=
  a '/^step / { keep = ($2 ~ /^base\.(group|account|folder|unit)\.render/) }'
  a '!keep { next }'
  a '{ i = index($0, " --shell " shell " ") }'
  a 'i > 0 { $0 = substr($0, 1, i - 1) " --shell @nologin@ " substr($0, i + length(shell) + 10) }'
  a '{ print }'
  _steps=$(printf '%s' "$PLAN" | awk -v shell="$SHELL_LOGIN" "$PROG")
  if st_read "$_g" && [ "$RB" = "$_steps$NL" ]; then
    st_ok "render plan $1"
  else
    st_bad "$_g: missing, a link, or differs from the render group, account, folder and unit steps of the plan"
  fi
}

self_test() {
  case $0 in
    */*) KIT=${0%/*} ;;
    *) KIT=. ;;
  esac
  GOLDEN=$KIT/install-self-test/golden
  EXPECT=
  for _m in release dev; do
    _sample=
    [ "$_m" != release ] || _sample=2001:2::1
    if ! load_names "$KIT/../names/$_m.names" "$_sample"; then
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
    st_cmp "$_m" base.unit.render-socket "$UNIT_DIR/$N_RENDER_SOCKET_UNIT"
    st_cmp "$_m" base.unit.render-operator-socket "$UNIT_DIR/$N_RENDER_OPERATOR_SOCKET_UNIT"
    st_cmp "$_m" base.unit.render "$UNIT_DIR/$N_RENDER_UNIT"
    st_cmp "$_m" base.unit.render-witness-socket "$UNIT_DIR/$N_RENDER_WITNESS_SOCKET_UNIT"
    st_cmp "$_m" base.unit.render-witness "$UNIT_DIR/$N_RENDER_WITNESS_UNIT"
    st_cmp "$_m" base.unit.render-anchor-relay "$UNIT_DIR/$N_RENDER_ANCHOR_RELAY_UNIT"
    st_cmp "$_m" base.unit.render-egress-socket "$UNIT_DIR/$N_RENDER_EGRESS_SOCKET_UNIT"
    st_cmp "$_m" base.unit.render-egress "$UNIT_DIR/$N_RENDER_EGRESS_UNIT"
    st_cmp "$_m" instance.unit.slice "$UNIT_DIR/$INST_SLICE"
    st_cmp "$_m" instance.unit.desk-socket "$UNIT_DIR/$N_DESK_SOCKET_UNIT"
    st_cmp "$_m" instance.unit.admin-socket "$UNIT_DIR/$N_ADMIN_SOCKET_UNIT"
    st_cmp "$_m" instance.unit.daemon "$UNIT_DIR/$N_DAEMON_UNIT"
    st_cmp "$_m" base.file.tmpfiles "$TMPFILES_BASE"
    st_cmp "$_m" instance.file.tmpfiles "$TMPFILES_INST"
    st_cmp "$_m" base.file.sysctl "$SYSCTL_FILE"
    st_cmp "$_m" base.file.vsock-module "$VSOCK_MODULE_FILE"
    st_cmp "$_m" base.file.vsock-sysctl "$VSOCK_SYSCTL_FILE"
    NUMBER=$SAMPLE_NUMBER
    for PHASE in base project instance; do
      build_plan
      [ "$PHASE" != base ] || st_render_plan "$_m"
      st_ok "plan $_m $PHASE"
    done
    if trust_gate; then
      _t=allowed
    else
      _t=$ERR
    fi
    case $_m:$_t in
      release:allowed) st_ok "trust $_m: allowed" ;;
      dev:*'deploy kit'*) st_ok "trust $_m: refused, the deploy kit's" ;;
      *) st_bad "trust $_m: $_t" ;;
    esac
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
  st_accounts
  st_chains
  st_nss
  if [ "$ST_FAIL" -ne 0 ]; then
    say "self-test: $ST_FAIL of $ST_N checks failed"
    exit 1
  fi
  say "self-test: ok, $ST_N checks; it read only the kit's own files, in place, ran nothing on the host and wrote nothing"
}

# --- the modes ---------------------------------------------------------------------
# inputs reads the inputs of the phase, after the names file.
inputs() {
  [ -z "$INST" ] || set_instance "$INST"
  case $PHASE in
    files) read_files ;;
    trust) read_release ;;
  esac
}

print_plan() {
  say "$ME $MODE_ARG: the plan of phase $PHASE of the $N_MODE layout, from $NAMES"
  printf '%s' "$PLAN"
  say "plan sha256 $DIGEST"
}

dry_main() {
  load_names "$NAMES" || refuse "$ERR"
  if [ "$PHASE" = trust ]; then
    trust_gate || refuse "$ERR"
  fi
  inputs
  build_plan
  print_plan
  next_steps
}

# run_main: the inputs' trust first, then the names, the host rules, the plan
# with the state of each step, and the apply of exactly that plan.
run_main() {
  trust_input "the script's own file" "$0"
  trust_input 'the names file' "$NAMES"
  load_names "$NAMES" || refuse "$ERR"
  if [ "$PHASE" = trust ]; then
    trust_gate || refuse "$ERR"
  fi
  trust_other_inputs
  inputs
  host_rules
  RUN=1
  build_plan
  print_plan
  if [ -z "$DO" ]; then
    say 'nothing to do: every step is already in place'
    next_steps
    return 0
  fi
  if [ -z "$CONFIRM" ]; then
    say "nothing changed: to apply this plan, run again with --confirm $DIGEST"
    exit 3
  fi
  [ "$CONFIRM" = "$DIGEST" ] || refuse 'the plan changed since you read it: nothing changed; read the plan above and confirm its digest'
  apply_plan
  next_steps
}

case $MODE_ARG in
  --self-test)
    [ "$(my_uid)" != 0 ] || refuse "--self-test runs unprivileged: run it as an ordinary user, never as root"
    self_test
    ;;
  --dry) dry_main ;;
  --run)
    [ "$(my_uid)" = 0 ] || refuse "--run runs as root: the owner's, or the lead's on the scratch machine with the dev names file; any other agent runs only --dry and --self-test"
    run_main
    ;;
esac
