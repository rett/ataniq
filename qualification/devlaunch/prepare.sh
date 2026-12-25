#!/bin/sh
# prepare.sh: the dev configuration kit of the scratch machine. From the live
# identities (the line `ataniqd identity export` prints and the lines
# `ataniq-home pins` prints, each saved to a file) and an inputs file the lead
# writes, it renders the dev launch files that no other kit writes: the
# daemon's managed configuration, the home's configuration, the launcher's
# instance file and projects file, the seat pins, the desk map, desk.conf and an
# unsigned waiver draft. It prints the bring-up steps in order, each with who
# types it. Read README.md beside this file first (the section The
# configuration kit).
#
#   prepare.sh --dry
#   prepare.sh --self-test
#   prepare.sh --self-test write ROOT OUT early|full|nolog [--waiver-phase 1|2]
#   prepare.sh --write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE] [--waiver-phase 1|2]
#
# The waiver draft says phase 1 unless --waiver-phase 2 is given. Phase 2 lets
# the desk send messages to a running lead when a control window lists send,
# and interrupt one when a window lists interrupt; a message or an interrupt
# approves nothing. The kit says so when it writes such a draft.
#
# Who runs what. --write is the lead's to run, on the scratch machine only,
# never on the authority host or the AI host: it refuses a host that shows a
# production marker of internal/hostlayout or that lacks the dev folders. Any
# other agent runs this script only with --dry or --self-test. The kit never
# runs as root, installs no file, writes no unit file, never starts, enables
# or reloads a unit and runs no executable of the managed path: it writes
# only into a new folder OUT of its caller's, outside the checkout, mode 0700,
# each file mode 0600. OUT holds live identities and stays out of the
# repository. The waiver draft is the owner's to read, change and install.
# Every start still needs the seat decision.
#
# Exit status: 0 done (the self-test: all checks passed); 1 the self-test
# failed, or a write failed after OUT was made (failed: DETAIL, OUT kept);
# 2 refused before anything was made (refused: CODE DETAIL), or usage.
# POSIX sh only.

LC_ALL=C
export LC_ALL
unset CDPATH ENV BASH_ENV
set -fu
umask 077

# The programs the kit may run: id, awk, sed, tr, cat, wc, sha256sum, base64
# and date to render and to self-test; getent, mkdir, stat and ls only in
# --write and the sample write (stat and ls only through marker_hit).
TOOLS='id awk sed tr cat wc sha256sum base64 date getent mkdir stat ls'

# The paths dev.names does not hold, each from its source.
L_SEAT_PINS=/etc/ataniq-devlaunch/seat-pins # hostlayout dev SeatPins
L_DESKS=/etc/ataniq-devlaunch/desks # hostlayout dev Desks
L_WAIVER=/etc/ataniq-devlaunch/waiver.json # hostlayout dev RecordPath
L_PRODUCTION_PINS=/etc/ataniq-devlaunch/production-pins # hostlayout dev ProductionPinsPath
L_DESK_CONF=/etc/ataniq/desk.conf # cmd/ataniq-desk confPath
L_RECORDINGS=/var/lib/ataniq-devlaunch-recordings # hostlayout dev RecordingsDir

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

# The steps in order, each with who types it: lead (the lead's own account),
# root, lead (a root step the lead types on the scratch machine), root, owner
# (the owner's hand), owner (the owner, not as root on this machine), rule (no
# command).
K_WHO='
one-time root, owner
deploy lead
base root, lead
daemon-init root, lead
daemon-export root, lead
instance root, lead
project root, lead
write-home lead
home-config root, lead
home-init root, lead
witness owner
'

ME=prepare.sh
FIXED_CLOCK=2026-01-02T03:04:05Z
NL='
'
SQ="'"
TAB=$(printf '\t')
IFS=" $TAB$NL"
# The names dev.names must hold, each once.
NAMES_WANT='MODE LIB_DIR CONFIG_DIR MANAGED_CONFIG LAUNCHER_DIGESTS LAUNCHER_INSTANCES LAUNCHER_PROJECTS LAUNCHER_SOCK HOME_GATE INSTANCE_RUN RENDER_STATE RENDER_RUN RENDER_OPERATOR_RUN RENDER_WITNESS_STATE RENDER_WITNESS_RUN RENDER_SIGNERS RENDER_PACKS RENDER_GATE_PEERS DAEMON_EXE HOME_EXE LAUNCHER_EXE HOLDER_EXE RENDER_EXE RENDER_WITNESS_EXE PROBE_EXE HOOK_EXE DESK_EXE DAEMON_USER HOME_USER RENDER_USER RENDER_WITNESS_USER HOLDER_PREFIX WORKLOAD_PREFIX DESK_USER HOMEGATE_GROUP LAUNCH_GROUP DESK_GROUP RENDER_GATE_GROUP SLICE_PREFIX DAEMON_UNIT HOME_UNIT LAUNCHER_UNIT LAUNCHER_SOCKET RENDER_UNIT RENDER_SOCKET_UNIT RENDER_OPERATOR_SOCKET_UNIT RENDER_WITNESS_UNIT RENDER_WITNESS_SOCKET_UNIT DESK_SOCKET_UNIT ADMIN_SOCKET_UNIT DAEMON_STATE DAEMON_RUN HOME_CONFIG HOME_ROOT HOME_RECORDS RENDER_ANCHOR_RELAY_RUN RENDER_ANCHOR_PINS RENDER_ANCHOR_RELAY_USER RENDER_ANCHOR_RELAY_UNIT AUTHORITY_IP ANCHOR_LISTEN_PORT RENDER_EGRESS_USER RENDER_EGRESS_UNIT RENDER_EGRESS_SOCKET_UNIT'

ERR=''
ROOT=/
ROOTP=''
LOOKUP=getent
CLOCK=''
OUT=''
INPUTS_FILE=''
EXPORT_FILE=''
PINS_FILE=''
F_PASSWD=''
F_MACHINE_ID=''
F_DIGESTS=''
F_PPINS=''
SAMPLE=0
REPO=''
HERE=''
# The waiver draft's phase: 1 unless --waiver-phase gives 2 (take_phase).
WAIVER_PHASE=1
PHASE_GIVEN=0
# What the kit prints when it writes a draft of phase 2.
PHASE2_TEXT='waiver phase 2: with this waiver the desk may send messages to a running lead when a control window lists send, and may interrupt one when a window lists interrupt. A message or an interrupt approves nothing.'
# The words that only a desk which takes the recordings line of desk.conf
# holds: the error of cmd/ataniq-desk parseConf for a second recordings line.
# An older desk refuses the whole file, and the desk account then cannot open
# the desk.
DESK_RECORDINGS_WORDS='desk configuration: recordings given twice'

# --- messages -----------------------------------------------------------------

say() { printf '%s\n' "$*"; }

# refuse CODE DETAIL: a refusal before anything was made.
refuse() {
  printf 'refused: %s %s\n' "$1" "$2" >&2
  exit 2
}

# refuse_err: the refusal a reader left in ERR.
refuse_err() {
  printf '%s\n' "$ERR" >&2
  exit 2
}

usage() {
  refuse usage "$ME --dry | --self-test | --self-test write ROOT OUT early|full|nolog [--waiver-phase 1|2] | --write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE] [--waiver-phase 1|2]"
}

# take_phase VALUE: the value of --waiver-phase into WAIVER_PHASE: 1 or 2,
# given once; anything else leaves the refusal in ERR.
take_phase() {
  case $PHASE_GIVEN:$1 in
    0:1 | 0:2)
      WAIVER_PHASE=$1 PHASE_GIVEN=1
      return 0
      ;;
  esac
  ERR='refused: usage --waiver-phase is given at most once, as 1 or 2'
  return 1
}

# --- the host's marker judge: byte for byte deploy-root.sh's -----------------------

# marker_hit file|dir REL: whether the marker is present under the root, a
# dangling symbolic link included; any error but "absent" is a hit.
marker_hit() {
  _p=$ROOT/$2
  if [ "$1" = file ]; then
    _e=$(stat -c %F -- "$_p" 2>&1) && return 0
  else
    _e=$(ls -A -- "$_p" 2>&1) && { [ -n "$_e" ]; return; }
  fi
  case $_e in *"No such file or directory"*) return 1 ;; esac
  return 0
}

# --- the names ----------------------------------------------------------------

# read_names reads deploy/ai-host/names/dev.names of this checkout, never
# sources it, and keeps the names the kit uses as N_NAME.
read_names() {
  NAMES_FILE=$REPO/deploy/ai-host/names/dev.names
  if [ ! -f "$NAMES_FILE" ] || [ ! -r "$NAMES_FILE" ]; then
    ERR='refused: names the dev names file is not a readable file'
    return 1
  fi
  _seen=' '
  _ln=0
  while IFS= read -r _l || [ -n "$_l" ]; do
    _ln=$((_ln + 1))
    case $_l in '' | '#'*) continue ;; esac
    set -- $_l
    if [ $# -lt 4 ] || [ "$3" != '#' ]; then
      ERR="refused: names line $_ln: not NAME VALUE # SOURCE with single blanks"
      return 1
    fi
    _n=$1
    _v=$2
    case $_n in
      '' | *[!A-Z0-9_]*)
        ERR="refused: names line $_ln: the name is not capital letters, digits and underscores"
        return 1
        ;;
    esac
    case $_seen in
      *" $_n "*)
        ERR="refused: names line $_ln: a name appears twice"
        return 1
        ;;
    esac
    _seen="$_seen$_n "
    case $_v in
      *'"'* | *\\*)
        ERR="refused: names line $_ln: the value holds a quote or a backslash"
        return 1
        ;;
    esac
    case $_n:$_v in
      RENDER_*:*-dev | RENDER_*:*-devlaunch | RENDER_*:ataniq-dev-* | RENDER_*:*/ataniq-devlaunch[-/]*) ;;
      RENDER_*:*) ERR="refused: names line $_ln: $_n does not match MODE devlaunch"; return 1 ;;
    esac
    case " $NAMES_WANT " in
      *" $_n "*) eval "N_$_n=\$_v" ;;
      *) ERR="refused: names line $_ln: unknown name $_n"; return 1 ;;
    esac
  done < "$NAMES_FILE"
  for _w in $NAMES_WANT; do
    case $_seen in
      *" $_w "*) ;;
      *)
        ERR="refused: names the name $_w is missing"
        return 1
        ;;
    esac
  done
  if [ "$N_MODE" != devlaunch ]; then
    ERR='refused: names MODE is not devlaunch'
    return 1
  fi
  return 0
}

# --- helpers on text ------------------------------------------------------------

# hex2esc HEX: the bytes of a hex string as printf octal escapes.
hex2esc() {
  printf '%s' "$1" | awk '{ n = length($0); for (i = 1; i + 1 <= n; i += 2) printf "\\%03o", (index("0123456789abcdef", substr($0, i, 1)) - 1) * 16 + index("0123456789abcdef", substr($0, i + 1, 1)) - 1 }'
}

# sha_hex_bytes HEX: the SHA-256 of the bytes HEX spells.
sha_hex_bytes() {
  _esc=$(hex2esc "$1")
  printf "$_esc" | sha256sum | awk '{ print $1 }'
}

# ssh_key_b64 HEX: the base64 of the SSH blob of an Ed25519 key of 32 bytes: the
# length 11, ssh-ed25519, the length 32 and the key, lengths big-endian.
ssh_key_b64() {
  _esc=$(hex2esc "0000000b7373682d6564323535313900000020$1")
  printf "$_esc" | base64 | tr -d '\n'
}

# machine_hash FILE: the lower hex SHA-256 of "ataniq.devlaunch.machine", a zero
# byte and the 32 hex digits of the machine id file (one final LF is allowed and
# not hashed), the rule of hostlayout's MachineHashOf.
machine_hash() {
  [ -f "$1" ] && [ -r "$1" ] || return 1
  _sz=$(wc -c < "$1" | tr -d ' ')
  [ "$_sz" -le 33 ] || return 1
  _mid=$(cat "$1")
  case $_mid in '' | *[!0-9a-f]*) return 1 ;; esac
  [ "${#_mid}" -eq 32 ] || return 1
  { printf 'ataniq.devlaunch.machine\000'; printf '%s' "$_mid"; } | sha256sum | awk '{ print $1 }'
}

# add_days TIME DAYS: TIME (YYYY-MM-DDTHH:MM:SSZ) and DAYS days later.
add_days() {
  printf '%s\n' "$1" | awk -v add="$2" '
    function dim(y, m) {
      if (m == 2) return ((y % 4 == 0 && y % 100 != 0) || y % 400 == 0) ? 29 : 28
      if (m == 4 || m == 6 || m == 9 || m == 11) return 30
      return 31
    }
    {
      y = substr($0, 1, 4) + 0; m = substr($0, 6, 2) + 0; d = substr($0, 9, 2) + 0
      while (add > 0) {
        add--
        d++
        if (d > dim(y, m)) { d = 1; m++; if (m > 12) { m = 1; y++ } }
      }
      printf "%04d-%02d-%02d%s\n", y, m, d, substr($0, 11)
    }'
}

# json_list: the lines on standard input as a JSON array of strings on one line.
json_list() {
  awk 'BEGIN { s = "[" } { s = s (NR > 1 ? ", " : "") "\"" $0 "\"" } END { print s "]" }'
}

# idok N: a canonical id the launcher takes (1 to 2147483647, outside 61184 to
# 65519).
idok() {
  case $1 in '' | 0* | *[!0-9]*) return 1 ;; esac
  [ "${#1}" -le 10 ] || return 1
  [ "$1" -le 2147483647 ] || return 1
  [ "$1" -lt 61184 ] || [ "$1" -gt 65519 ]
}

# --- the inputs file -----------------------------------------------------------

# chk_text CODE FILE MAX: the form every input file has: a readable file of at
# most MAX bytes of printable ASCII and LF, every line ending in LF.
chk_text() {
  if [ ! -f "$2" ] || [ ! -r "$2" ]; then
    ERR="refused: $1 file: not a readable file"
    return 1
  fi
  _sz=$(wc -c < "$2" | tr -d ' ')
  if [ "$_sz" -gt "$3" ]; then
    ERR="refused: $1 file: over $3 bytes"
    return 1
  fi
  _bad=$(tr -d '\n -~' < "$2" | wc -c | tr -d ' ')
  if [ "$_bad" -ne 0 ]; then
    _bn=$(awk '/[^ -~]/ { print NR; exit }' "$2")
    if [ -n "$_bn" ]; then
      ERR="refused: $1 line $_bn: a byte that is not printable ASCII (a CR, a tab or another control byte)"
    else
      ERR="refused: $1 file: a NUL or another byte that is not printable ASCII"
    fi
    return 1
  fi
  _nl=$(wc -l < "$2" | tr -d ' ')
  _nr=$(awk 'END { print NR }' "$2")
  if [ "$_nl" != "$_nr" ]; then
    ERR="refused: $1 line $_nr: the last line has no LF"
    return 1
  fi
  return 0
}

AWK_INPUTS='
function bad(r) { err = "refused: inputs line " NR ": " r; exit 1 }
function badf(r) { print "ERR refused: inputs file: " r; exit 1 }
function lowhex(s, n) { return length(s) == n && s !~ /[^0-9a-f]/ }
function u64(s) {
  if (s !~ /^[1-9][0-9]*$/ || length(s) > 20) return 0
  if (length(s) == 20 && (s "") > "18446744073709551615") return 0
  return 1
}
function octet(s) { return s ~ /^(0|[1-9][0-9]*)$/ && length(s) <= 3 && s + 0 <= 255 }
function ipv4(s,   p, i) {
  if (split(s, p, ".") != 4) return 0
  for (i = 1; i <= 4; i++) if (!octet(p[i])) return 0
  return 1
}
function port(s) { return s ~ /^[1-9][0-9]*$/ && length(s) <= 5 && s + 0 <= 65535 }
function addrport(s,   p) { if (split(s, p, ":") != 2) return 0; return ipv4(p[1]) && port(p[2]) }
function usable(s,   p, a) {
  split(s, p, ":"); split(p[1], a, ".")
  if (a[1] + 0 == 0 || a[1] + 0 >= 224) return 0
  return 1
}
function cidr(s,   p) {
  if (split(s, p, "/") != 2) return 0
  return ipv4(p[1]) && p[2] ~ /^[1-9][0-9]?$/ && p[2] + 0 <= 32
}
function printable(s, lo, hi) { return length(s) >= lo && length(s) <= hi && s !~ /[^!-~]/ }
function cleanabs(p,   n, a, i) {
  if (substr(p, 1, 1) != "/" || p == "/" || substr(p, length(p), 1) == "/" || index(p, "//")) return 0
  n = split(substr(p, 2), a, "/")
  for (i = 1; i <= n; i++) if (a[i] == "." || a[i] == "..") return 0
  return 1
}
function under(p, d) { return p == d || index(p, d "/") == 1 }
function origin(s,   h, n, a, i, l) {
  if (index(s, "https://") != 1) return 0
  h = substr(s, 9)
  if (length(h) < 1 || length(h) > 253) return 0
  n = split(h, a, ".")
  for (i = 1; i <= n; i++) {
    l = a[i]
    if (length(l) < 1 || length(l) > 63 || l !~ /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/) return 0
  }
  return a[n] ~ /[^0-9]/
}
BEGIN {
  n = split("project slot_witness slot_authority slot_store slot_epoch home_listen trust_source witness_public_key witness_tls_pin seat_gate_address seat_origin seat_pin waiver_days waiver_epoch waiver_release waiver_reason", ks, " ")
  for (i = 1; i <= n; i++) known[ks[i]] = 1
  rep["project"] = 1; rep["trust_source"] = 1; rep["seat_pin"] = 1
  nd = split(dirs, dd, ":")
}
{
  if ($0 == "" || substr($0, 1, 1) == "#") next
  sp = index($0, " ")
  if (sp < 2) bad("not KEY VALUE")
  k = substr($0, 1, sp - 1); v = substr($0, sp + 1)
  if (v == "" || substr(v, 1, 1) == " " || substr(v, length(v), 1) == " ") bad("the value is empty or has a leading or trailing blank")
  if (index(v, "\"") || index(v, "\\")) bad("the value holds a quote or a backslash")
  if (!(k in known)) bad("unknown key")
  if ((k in cnt) && !(k in rep)) bad("key repeated: " k)
  cnt[k]++
  if (k == "project") {
    if (cnt[k] > 9) bad("project: more than 9 projects")
    if (index(v, "  ") || split(v, f, " ") != 6) bad("project: not NAME NN WORKSPACE MEMORY SWAP TASKS, one blank apart")
    if (length(f[1]) > 63 || f[1] !~ /^[a-z]([a-z0-9-]*[a-z0-9])?$/) bad("project: the name is not 1 to 63 bytes of lower-case letters, digits and inner hyphens, starting with a letter")
    if (f[2] !~ /^[0-9][0-9]$/ || f[2] == "00") bad("project: NN is not 01 to 99")
    if (!cleanabs(f[3])) bad("project: the workspace is not an absolute clean path")
    for (i = 1; i <= nd; i++) if (dd[i] != "" && under(f[3], dd[i])) bad("project: the workspace is under a folder of the managed path")
    if (!(f[4] ~ /^[1-9][0-9]*$/ && length(f[4]) <= 11 && f[4] + 0 >= 268435456 && f[4] + 0 <= 68719476736)) bad("project: memory is not a canonical number of bytes from 256 MiB to 64 GiB")
    if (!(f[5] ~ /^(0|[1-9][0-9]*)$/ && length(f[5]) <= 11 && f[5] + 0 <= 68719476736)) bad("project: swap is not a canonical number of bytes from 0 to 64 GiB")
    if (!(f[6] ~ /^[1-9][0-9]*$/ && length(f[6]) <= 5 && f[6] + 0 >= 16 && f[6] + 0 <= 65536)) bad("project: tasks is not a canonical number from 16 to 65536")
    if (f[1] in pname) bad("project: the name appears twice")
    if (f[2] in pnum) bad("project: NN appears twice")
    pname[f[1]] = 1; pnum[f[2]] = 1
  } else if (k == "slot_authority") {
    if (!lowhex(v, 64) || v ~ /^0*$/) bad(k ": not 64 lower-case hex digits, not all zero (the daemon\047s authority)")
  } else if (k == "slot_witness" || k == "slot_store") {
    if (!printable(v, 1, 64)) bad(k ": not 1 to 64 printable bytes without a blank")
  } else if (k == "slot_epoch" || k == "waiver_epoch") {
    if (!u64(v)) bad(k ": not a canonical decimal of at least 1")
  } else if (k == "home_listen") {
    if (!addrport(v)) bad(k ": not a canonical IPv4 address and port")
  } else if (k == "seat_gate_address") {
    if (!addrport(v) || !usable(v)) bad(k ": not a canonical IPv4 address of one host and a port")
  } else if (k == "trust_source") {
    if (cnt[k] > 8) bad("trust_source: more than 8 lines")
    if (!cidr(v)) bad("trust_source: not a canonical IPv4 prefix A.B.C.D/LEN with LEN 1 to 32")
  } else if (k == "witness_public_key" || k == "witness_tls_pin") {
    if (!lowhex(v, 64) || v ~ /^0*$/) bad(k ": not 64 lower-case hex digits, not all zero")
  } else if (k == "seat_origin") {
    if (!origin(v)) bad(k ": not https:// and a lower-case domain name without port, path or address")
  } else if (k == "seat_pin") {
    if (cnt[k] > 4) bad("seat_pin: more than 4 lines")
    if (!lowhex(v, 64)) bad(k ": not 64 lower-case hex digits")
    if (v in pins) bad("seat_pin: the pin appears twice")
    pins[v] = 1
  } else if (k == "waiver_days") {
    if (v !~ /^[1-7]$/) bad(k ": not 1 to 7")
  } else if (k == "waiver_release") {
    if (!printable(v, 1, 64)) bad(k ": not 1 to 64 printable bytes without a blank")
  } else if (k == "waiver_reason") {
    if (length(v) > 200) bad(k ": over 200 bytes")
  }
  out = out $0 "\n"
}
END {
  if (err != "") { print "ERR " err; exit 1 }
  if (cnt["project"] < 1) badf("no project line")
  split("slot_witness slot_authority slot_store slot_epoch home_listen trust_source", req, " ")
  for (i = 1; i <= 6; i++) if (!(req[i] in cnt)) badf("the key " req[i] " is missing")
  if (("witness_public_key" in cnt) != ("witness_tls_pin" in cnt)) badf("witness_public_key and witness_tls_pin go together")
  if ((("seat_gate_address" in cnt) != ("seat_origin" in cnt)) || (("seat_origin" in cnt) != ("seat_pin" in cnt))) badf("seat_gate_address, seat_origin and seat_pin go together")
  w = 0
  split("waiver_days waiver_epoch waiver_release waiver_reason", wk, " ")
  for (i = 1; i <= 4; i++) if (wk[i] in cnt) w++
  if (w != 0 && w != 4) badf("the four waiver keys go together")
  printf "%s", out
}'

# judge_inputs reads and judges $INPUTS_FILE; INPUTS_TXT holds its lines.
INPUTS_TXT=''
judge_inputs() {
  chk_text inputs "$INPUTS_FILE" 8192 || return 1
  _plib=$(printf '%s\n' "$L_MARKERS" | awk '$1 == "dir" && $2 ~ /^usr\/lib\// { print "/" $2 }')
  _pcfg=${L_DESK_CONF%/*}
  _r=$(awk -v dirs="$N_LIB_DIR:$N_CONFIG_DIR:$_plib:$_pcfg" "$AWK_INPUTS" "$INPUTS_FILE")
  case $_r in
    '')
      ERR='refused: inputs file: the check did not finish'
      return 1
      ;;
    'ERR '*)
      ERR=${_r#ERR }
      return 1
      ;;
  esac
  INPUTS_TXT=$_r
  return 0
}

# iv KEY: the value of the first line of KEY; ivs KEY: the values of every
# line of KEY; has KEY: whether a line of KEY exists.
iv() { printf '%s\n' "$INPUTS_TXT" | awk -v k="$1" '$1 == k { print substr($0, length(k) + 2); exit }'; }
ivs() { printf '%s\n' "$INPUTS_TXT" | awk -v k="$1" '$1 == k { print substr($0, length(k) + 2) }'; }
has() { printf '%s\n' "$INPUTS_TXT" | awk -v k="$1" '$1 == k { f = 1 } END { exit !f }'; }

# --- the saved outputs ---------------------------------------------------------

X_AUTH=''
X_INC=''
X_PUB=''
X_INST16=''
AWK_EXPORT='
function bad(r) { print "ERR refused: daemon-export line 1: " r; failed = 1; exit 1 }
function lowhex(s, n) { return length(s) == n && s !~ /[^0-9a-f]/ }
{
  seen++
  n = split($0, q, "\"")
  if (n != 19 || q[1] != "{" || q[2] != "version" || q[3] != ":1," || q[4] != "authority" || q[5] != ":" || q[7] != "," || q[8] != "incarnation" || q[9] != ":" || q[11] != "," || q[12] != "store" || q[13] != ":" || q[15] != "," || q[16] != "public_key" || q[17] != ":" || q[19] != "}") bad("not the line ataniqd identity export prints")
  if (!lowhex(q[6], 64)) bad("the authority is not 64 lower-case hex digits")
  if (!lowhex(q[10], 32)) bad("the incarnation is not 32 lower-case hex digits")
  if (q[14] != "ataniqd") bad("the store is not ataniqd")
  if (!lowhex(q[18], 64)) bad("the public key is not 64 lower-case hex digits")
  a = q[6]; i = q[10]; p = q[18]
}
END {
  if (failed) exit 1
  if (seen != 1) { print "ERR refused: daemon-export file: not exactly one line"; exit 1 }
  print a; print i; print p
}'

# judge_export reads and judges $EXPORT_FILE into X_AUTH, X_INC, X_PUB, X_INST16.
judge_export() {
  chk_text daemon-export "$EXPORT_FILE" 512 || return 1
  _r=$(awk "$AWK_EXPORT" "$EXPORT_FILE")
  case $_r in
    '')
      ERR='refused: daemon-export file: the check did not finish'
      return 1
      ;;
    'ERR '*)
      ERR=${_r#ERR }
      return 1
      ;;
  esac
  X_AUTH=${_r%%"$NL"*}
  _r=${_r#*"$NL"}
  X_INC=${_r%%"$NL"*}
  X_PUB=${_r#*"$NL"}
  _t=${X_AUTH#????????????????}
  X_INST16=${X_AUTH%"$_t"}
  return 0
}

P_TLS=''
P_HKEY=''
P_KEYID=''
P_LAUTH=''
P_LSTORE=''
P_LINC=''
P_LID=''
P_LOG=''
AWK_PINS='
function bad(r) { print "ERR refused: home-pins line " NR ": " r; failed = 1; exit 1 }
function lowhex(s, n) { return length(s) == n && s !~ /[^0-9a-f]/ }
BEGIN { split("home_tls_pin home_public_key home_key_id ledger_authority ledger_store ledger_incarnation ledger_id log_id", ks, " ") }
{
  if (NR > 8) bad("more than eight lines")
  eq = index($0, "=")
  if (eq < 2 || substr($0, 1, eq - 1) != ks[NR]) bad("not the key " ks[NR] " in its place")
  v = substr($0, eq + 1)
  if (NR == 1 || NR == 2 || NR == 4) { if (!lowhex(v, 64)) bad(ks[NR] " is not 64 lower-case hex digits") }
  else if (NR == 3) { if (length(v) != 50 || substr(v, 1, 7) != "SHA256:" || substr(v, 8) !~ /^[A-Za-z0-9+\/]*$/) bad("home_key_id is not SHA256: and 43 base64 characters") }
  else if (NR == 5) { if (length(v) < 1 || length(v) > 128 || v ~ /[^!-~]/) bad("ledger_store is not 1 to 128 printable bytes without a blank") }
  else if (NR == 6 || NR == 7) { if (!lowhex(v, 32)) bad(ks[NR] " is not 32 lower-case hex digits") }
  else if (NR == 8) { if (v != "absent" && !lowhex(v, 32)) bad("log_id is not 32 lower-case hex digits or absent") }
  val[NR] = v
}
END {
  if (failed) exit 1
  if (NR != 8) { print "ERR refused: home-pins file: not eight lines"; exit 1 }
  for (i = 1; i <= 8; i++) print val[i]
}'

# judge_pins reads and judges $PINS_FILE into P_*.
judge_pins() {
  chk_text home-pins "$PINS_FILE" 1024 || return 1
  _r=$(awk "$AWK_PINS" "$PINS_FILE")
  case $_r in
    '')
      ERR='refused: home-pins file: the check did not finish'
      return 1
      ;;
    'ERR '*)
      ERR=${_r#ERR }
      return 1
      ;;
  esac
  _i=0
  while [ $_i -lt 8 ]; do
    _i=$((_i + 1))
    case $_r in *"$NL"*) _v=${_r%%"$NL"*} _r=${_r#*"$NL"} ;; *) _v=$_r _r='' ;; esac
    case $_i in
      1) P_TLS=$_v ;;
      2) P_HKEY=$_v ;;
      3) P_KEYID=$_v ;;
      4) P_LAUTH=$_v ;;
      5) P_LSTORE=$_v ;;
      6) P_LINC=$_v ;;
      7) P_LID=$_v ;;
      8) P_LOG=$_v ;;
    esac
  done
  return 0
}

# judge_all reads and judges every file the call names, that the export and the
# pins are one instance's, and that the slot is the daemon's: the ledger's header
# takes its authority and its store from the slot, and a home enrolls only against
# the authority of its ledger. Nothing is written before it passes.
judge_all() {
  ERR=''
  X_AUTH='' X_INC='' X_PUB='' X_INST16=''
  P_TLS='' P_HKEY='' P_KEYID='' P_LAUTH='' P_LSTORE='' P_LINC='' P_LID='' P_LOG=''
  judge_inputs || return 1
  if [ -n "$EXPORT_FILE" ]; then judge_export || return 1; fi
  if [ -n "$PINS_FILE" ]; then judge_pins || return 1; fi
  if [ -n "$EXPORT_FILE" ] && [ -n "$PINS_FILE" ] && [ "$X_AUTH" != "$P_LAUTH" ]; then
    ERR="refused: mismatch the export and the pins are not one instance's"
    return 1
  fi
  _sa=$(iv slot_authority)
  if [ -n "$EXPORT_FILE" ] && [ "$_sa" != "$X_AUTH" ]; then
    ERR="refused: mismatch the slot's authority is not the export's authority"
    return 1
  fi
  if [ -n "$PINS_FILE" ] && { [ "$_sa" != "$P_LAUTH" ] || [ "$(iv slot_store)" != "$P_LSTORE" ]; }; then
    ERR="refused: mismatch the pins' ledger is not the slot's authority and store"
    return 1
  fi
  return 0
}

# --- the accounts --------------------------------------------------------------

# passwd_line NAME: the passwd line of NAME: from getent on the host, from the
# sample's file in the self-test.
passwd_line() {
  if [ "$LOOKUP" = getent ]; then
    getent passwd "$1"
  else
    awk -F: -v n="$1" '$1 == n { print; exit }' "$F_PASSWD"
  fi
}

A_UID=''
A_GID=''
WHY=''
# need_acct NAME PHASE: A_UID and A_GID of the account, or WHY.
need_acct() {
  A_UID='' A_GID=''
  _l=$(passwd_line "$1") || _l=''
  _ids=$(printf '%s\n' "$_l" | awk -F: -v n="$1" 'NF >= 4 && $1 == n { print $3 " " $4; exit }')
  if [ -z "$_ids" ]; then
    WHY="no account $1: install.sh phase $2 first"
    return 1
  fi
  A_UID=${_ids% *}
  A_GID=${_ids#* }
  if ! idok "$A_UID" || ! idok "$A_GID"; then
    WHY="the account $1 has an id the launcher refuses"
    return 1
  fi
  return 0
}

# --- the eight files -----------------------------------------------------------
# Each f_ function sets NM (the file's name) and either CT (the content, with no
# final LF) or WHY (why it cannot be rendered) and returns 1.

CT=''
NM=''

f_home_config() {
  NM=home-config.json
  _trust=$(ivs trust_source | json_list)
  _wit=$(iv slot_witness)
  _aut=$(iv slot_authority)
  _sto=$(iv slot_store)
  _tail=''
  if has witness_public_key; then
    _tail=$(printf ',\n  "witness_cert": "%s/witness.pem",\n  "witness_tls_pin": "%s",\n  "witness_public_key": "%s"' "$N_HOME_ROOT" "$(iv witness_tls_pin)" "$(iv witness_public_key)")
  fi
  CT=$(printf '{\n  "state": "%s/state",\n  "home_key": "%s/seed",\n  "tls_dir": "%s/tls",\n  "binding": "%s/binding.json",\n  "listen": "%s",\n  "epoch": "%s",\n  "slot": {\n    "witness": "%s",\n    "authority": "%s",\n    "store": "%s"\n  },\n  "trust_sources": %s%s\n}' \
    "$N_HOME_ROOT" "$N_HOME_ROOT" "$N_HOME_ROOT" "$N_HOME_RECORDS" "$(iv home_listen)" "$(iv slot_epoch)" "$_wit" "$_aut" "$_sto" "$_trust" "$_tail")
  return 0
}

f_projects() {
  NM=projects
  _out=''
  _rest=$(ivs project)
  while [ -n "$_rest" ]; do
    case $_rest in
      *"$NL"*)
        _line=${_rest%%"$NL"*}
        _rest=${_rest#*"$NL"}
        ;;
      *)
        _line=$_rest
        _rest=''
        ;;
    esac
    set -- $_line
    _pn=$1 _nn=$2 _ws=$3 _mem=$4 _swap=$5 _tasks=$6
    need_acct "$N_HOLDER_PREFIX$_nn" project || return 1
    _hu=$A_UID _hg=$A_GID
    need_acct "$N_WORKLOAD_PREFIX$_nn" project || return 1
    _l=$(printf 'project=%s holder=%s%s:%s:%s workload=%s%s:%s:%s workspace=%s memory=%s swap=%s tasks=%s' \
      "$_pn" "$N_HOLDER_PREFIX" "$_nn" "$_hu" "$_hg" "$N_WORKLOAD_PREFIX" "$_nn" "$A_UID" "$A_GID" "$_ws" "$_mem" "$_swap" "$_tasks")
    _out=${_out:+$_out$NL}$_l
  done
  CT=$_out
  return 0
}

# need_identity: the export, the pins and (with $1 = log) a log_id.
need_identity() {
  if [ -z "$X_AUTH" ]; then
    WHY='no --daemon-export'
    return 1
  fi
  if [ -z "$P_LAUTH" ]; then
    WHY='no --home-pins'
    return 1
  fi
  return 0
}

f_instance() {
  NM=${X_INST16:-INST16}.conf
  need_identity || return 1
  if [ "$P_LOG" = absent ]; then
    WHY='log_id absent: run the project steps first'
    return 1
  fi
  need_acct "$N_DAEMON_USER" base || return 1
  CT=$(printf 'authority %s\nincarnation %s\nlog-id %s\nhome-key ssh-ed25519 %s\ndaemon-uid %s\ndaemon-gid %s\ndaemon-cgroup /system.slice/%s' \
    "$X_AUTH" "$X_INC" "$P_LOG" "$(ssh_key_b64 "$P_HKEY")" "$A_UID" "$A_GID" "$N_DAEMON_UNIT")
  return 0
}

f_managed() {
  NM=managed.json
  need_identity || return 1
  if ! has witness_public_key; then
    WHY='no witness inputs'
    return 1
  fi
  need_acct "$N_DAEMON_USER" base || return 1
  _duid=$A_UID
  need_acct "$N_HOME_USER" base || return 1
  _huid=$A_UID
  _log=''
  if [ "$P_LOG" != absent ]; then
    _log=$(printf ',\n    "log_id": "%s"' "$P_LOG")
  fi
  _seat=''
  if has seat_origin; then
    _seat=$(printf ',\n  "seat_gate": {\n    "address": "%s",\n    "origin": "%s"\n  }' "$(iv seat_gate_address)" "$(iv seat_origin)")
  fi
  CT=$(printf '{\n  "version": 1,\n  "state_dir": "%s",\n  "runtime_dir": "%s",\n  "daemon_uid": %s,\n  "home_uid": %s,\n  "instance": {\n    "authority": "%s",\n    "incarnation": "%s"\n  },\n  "home": {\n    "public_key": "%s",\n    "ledger": {\n      "authority": "%s",\n      "store": "%s",\n      "incarnation": "%s",\n      "ledger_id": "%s"\n    }%s\n  },\n  "witness": {\n    "public_key": "%s",\n    "slot": {\n      "witness": "%s",\n      "authority": "%s",\n      "store": "%s"\n    },\n    "slot_epoch": "%s"\n  }%s\n}' \
    "$N_DAEMON_STATE" "$N_DAEMON_RUN" "$_duid" "$_huid" "$X_AUTH" "$X_INC" "$P_HKEY" "$P_LAUTH" "$P_LSTORE" "$P_LINC" "$P_LID" "$_log" \
    "$(iv witness_public_key)" "$(iv slot_witness)" "$(iv slot_authority)" "$(iv slot_store)" "$(iv slot_epoch)" "$_seat")
  return 0
}

f_seat_pins() {
  NM=seat-pins
  if ! has seat_pin; then
    WHY='no seat inputs'
    return 1
  fi
  CT=$(ivs seat_pin)
  return 0
}

f_desks() {
  NM=desks
  if ! need_acct "$N_DESK_USER" desk; then
    WHY='no desk account'
    return 1
  fi
  CT="$A_UID $N_DESK_USER desk:owner owner"
  return 0
}

f_desk_conf() {
  NM=desk.conf
  if [ -z "$X_AUTH" ]; then
    WHY='no --daemon-export'
    return 1
  fi
  need_acct "$N_DAEMON_USER" base || return 1
  _duid=$A_UID
  if ! need_acct "$N_DESK_USER" desk; then
    WHY='no desk account'
    return 1
  fi
  CT=$(printf 'socket=%s/%s/desk/desk.sock\nuid=%s\nrecordings=%s' "$N_INSTANCE_RUN" "$X_INST16" "$_duid" "$L_RECORDINGS")
  return 0
}

# desk_check: the read-only check of the installed desk before desk.conf with
# its recordings line goes in. It reads the desk as data and runs it not.
desk_check() {
  say "check desk.conf: before desk.conf goes in, grep -c -a -F '$DESK_RECORDINGS_WORDS' -- $N_LIB_DIR/$N_DESK_EXE must print a number above 0. At 0 the installed desk is older than the recordings line, refuses the file and leaves the desk account without a desk: deploy the new desk first. Beside it, getent passwd $N_DESK_USER | cut -d: -f7 should print $N_LIB_DIR/$N_DESK_EXE. If it prints another file, the grep is of that file, and the lead is told."
}

# The release names of the six executables the waiver's builds member pins.
BUILDS_NAMES='DAEMON_EXE:ataniqd HOLDER_EXE:ataniq-holder LAUNCHER_EXE:ataniq-launcher PROBE_EXE:ataniq-probe HOOK_EXE:ataniq-hook HOME_EXE:ataniq-home'

# The render pair, which builds holds both or neither (the record rule of
# internal/activation): the draft pins both when the digests file pins both, and
# neither when it pins neither. In the order of builds' sorted members.
RENDER_NAMES='RENDER_EXE:ataniq-render RENDER_WITNESS_EXE:ataniq-render-witness'

f_waiver() {
  NM=waiver.draft.json
  need_identity || return 1
  if ! has witness_public_key; then
    WHY='no witness inputs'
    return 1
  fi
  if ! has waiver_days; then
    WHY='no waiver inputs'
    return 1
  fi
  if ! _mach=$(machine_hash "$F_MACHINE_ID"); then
    WHY='the machine id file is not readable or not 32 lower-case hex digits'
    return 1
  fi
  if [ ! -f "$F_DIGESTS" ] || [ ! -r "$F_DIGESTS" ]; then
    WHY='no launcher digests file: run the deploy kit first'
    return 1
  fi
  _b=''
  for _pair in $BUILDS_NAMES; do
    eval "_exe=\$N_${_pair%%:*}"
    _h=$(awk -v n="$_exe" '$2 == n && length($1) == 64 && $1 !~ /[^0-9a-f]/ { print $1; c++ } END { exit c != 1 }' "$F_DIGESTS") || _h=''
    if [ -z "$_h" ]; then
      WHY="the launcher digests file does not pin $_exe exactly once"
      return 1
    fi
    _b="$_b${_pair#*:}=$_h "
  done
  _bv() { printf '%s\n' "$_b" | tr ' ' '\n' | awk -F= -v n="$1" '$1 == n { print $2 }'; }
  _rp=''
  _rhave=''
  _rmiss=''
  for _pair in $RENDER_NAMES; do
    eval "_exe=\$N_${_pair%%:*}"
    _r=$(awk -v n="$_exe" '$2 == n { c++; if (length($1) == 64 && $1 !~ /[^0-9a-f]/) h = $1; else h = "-" } END { print c + 0, h }' "$F_DIGESTS")
    _h=${_r#* }
    case ${_r%% *} in
      0) _rmiss=$_exe ;;
      1)
        if [ "$_h" = - ]; then
          WHY="the launcher digests file pins $_exe with a digest that is not 64 lower-case hex digits"
          return 1
        fi
        _rhave=$_exe
        _rp="$_rp,\"${_pair#*:}\":\"$_h\""
        ;;
      *)
        WHY="the launcher digests file pins $_exe more than once"
        return 1
        ;;
    esac
  done
  if [ -n "$_rhave" ] && [ -n "$_rmiss" ]; then
    WHY="the launcher digests file pins $_rhave but not $_rmiss: the render pair is pinned both or neither"
    return 1
  fi
  if [ ! -f "$F_PPINS" ] || [ ! -r "$F_PPINS" ]; then
    WHY='no production pins file: the owner writes it first'
    return 1
  fi
  _np=$(awk '/^$/ || /^#/ { next } { if (length($0) == 50 && substr($0, 1, 7) == "SHA256:" && substr($0, 8) ~ /^[A-Za-z0-9+\/]*$/) good++; else bad++ } END { print bad + 0, good + 0 }' "$F_PPINS")
  if [ "${_np% *}" != 0 ]; then
    WHY='the production pins file holds a line that is not a fingerprint'
    return 1
  fi
  if [ "${_np#* }" = 0 ]; then
    WHY='the production pins file holds no pin'
    return 1
  fi
  _pph=$(sha256sum < "$F_PPINS" | awk '{ print $1 }')
  _wsha=$(sha_hex_bytes "$(iv witness_public_key)")
  _scope=$(ivs project | awk -v h="$P_LAUTH" '{ n++; nm[n] = $1 } END { for (i = 2; i <= n; i++) { t = nm[i]; for (j = i - 1; j >= 1 && nm[j] > t; j--) nm[j + 1] = nm[j]; nm[j + 1] = t } for (i = 1; i <= n; i++) printf "%s{\"home\":\"%s\",\"project\":\"%s\"}", (i > 1 ? "," : ""), h, nm[i] }')
  _notafter=$(add_days "$CLOCK" "$(iv waiver_days)")
  CT=$(printf '{"absent_checks":["assertion-10","g12-go","pk4-client","s3-provider-facts","s6-qualification","sb2-holder"],"activation_epoch":"%s","builds":{"ataniq-holder":"%s","ataniq-home":"%s","ataniq-hook":"%s","ataniq-launcher":"%s","ataniq-probe":"%s"%s,"ataniqd":"%s","release":"%s"},"format":"ataniq-devlaunch-waiver","home":{"incarnation":"%s","key_id":"%s","ledger_id":"%s","store":"%s"},"instance":{"authority":"%s","incarnation":"%s"},"machine":"%s","not_after":"%s","phase":%s,"production_pins_sha256":"%s","profile_digests":[],"providers":[],"reason":"%s","schema":1,"scope":[%s],"signed_at":"%s","witness":{"public_key_sha256":"%s","slot":{"authority":"%s","store":"%s","witness":"%s"},"slot_epoch":"%s"}}' \
    "$(iv waiver_epoch)" "$(_bv ataniq-holder)" "$(_bv ataniq-home)" "$(_bv ataniq-hook)" "$(_bv ataniq-launcher)" "$(_bv ataniq-probe)" "$_rp" "$(_bv ataniqd)" "$(iv waiver_release)" \
    "$P_LINC" "$P_KEYID" "$P_LID" "$P_LSTORE" "$X_AUTH" "$X_INC" "$_mach" "$_notafter" "$WAIVER_PHASE" "$_pph" "$(iv waiver_reason)" "$_scope" "$CLOCK" \
    "$_wsha" "$(iv slot_authority)" "$(iv slot_store)" "$(iv slot_witness)" "$(iv slot_epoch)")
  return 0
}

FNS='f_home_config f_projects f_instance f_managed f_seat_pins f_desks f_desk_conf f_waiver'

# build renders every file it can into R_NM1..8 (the name), R_WHY1..8 (why not)
# and R_CT1..8 (the content). It writes nothing.
build() {
  _i=0
  for _f in $FNS; do
    _i=$((_i + 1))
    WHY='' CT='' NM=''
    $_f || :
    eval "R_NM$_i=\$NM R_WHY$_i=\$WHY R_CT$_i=\$CT"
    if [ -n "$WHY" ]; then eval "R_CT$_i="; fi
  done
}

# --- the steps -----------------------------------------------------------------

# The values the steps print. Each goes through shq into a step; S_NNS, the
# project numbers (two digits each, by the inputs judge), is printed as it is.
S_INST16=INST16
S_NNS=NN
S_OUT=OUT
S_INPUTS=INPUTS
S_EXPORT=EXPORT

# shq VALUE: VALUE as one single-quoted word of a POSIX shell: a quote, the value
# with each quote in it written as quote, backslash, quote, quote, then a quote.
# Parameter expansion and the printf builtin only: --dry runs no program.
shq() {
  _sq=$1
  _so=''
  while :; do
    case $_sq in
      *"$SQ"*)
        _so=$_so${_sq%%"$SQ"*}$SQ\\$SQ$SQ
        _sq=${_sq#*"$SQ"}
        ;;
      *) break ;;
    esac
  done
  printf "'%s'" "$_so$_sq"
}

# step ID TEXT [COMMAND...]: the line `step ID (WHO): TEXT` and, each on its own
# line after it, four blanks and one COMMAND, typed as it stands into a POSIX
# shell (root's for a root step, the lead's own for a lead step). In a command a
# word in capitals that is not quoted is the typist's placeholder.
step() {
  _who=$(printf '%s\n' "$K_WHO" | while read -r _a _b; do
    if [ "$_a" = "$1" ]; then printf '%s\n' "$_b"; fi
  done)
  printf 'step %s (%s): %s\n' "$1" "$_who" "$2"
  shift 2
  for _c in "$@"; do
    printf '    %s\n' "$_c"
  done
}

steps() {
step one-time "the owner's, once, as root on the scratch machine: the dev folders, the root helper and the sudo rule for its two modes, which the owner installs (qualification/devlaunch/README.md, The owner's one-time steps); and the root shell in which the lead types every root, lead step below, on this machine only, each logged. The helper's rule gives the lead nothing else."
step deploy "from the lead's checkout on the dev host, HOST being the scratch machine's ssh name: it installs the dev executables in $(shq "$N_LIB_DIR") and pins them in $(shq "$N_LAUNCHER_DIGESTS")." \
  "sh qualification/devlaunch/deploy.sh --run HOST"
step base "INSTALL and NAMES are root's own copies of install.sh and dev.names of the deployed commit (deploy/ai-host/svc-users/INSTALL.md, its rules before a run); read the plan, then run it again with its digest as HEX; then reload the unit files." \
  "/bin/sh INSTALL --run --names NAMES --phase base" \
  "/bin/sh INSTALL --run --names NAMES --phase base --confirm HEX" \
  "systemctl daemon-reload"
step daemon-init "as the daemon account: the daemon makes its state." \
  "runuser -u $(shq "$N_DAEMON_USER") -- $(shq "$N_LIB_DIR/$N_DAEMON_EXE") init --managed --state-dir $(shq "$N_DAEMON_STATE")"
step daemon-export "as the daemon account: the lead saves the one line it prints, with its LF, as $(shq "$S_EXPORT"), a new file of the lead's own, outside the checkout; INST16 is the first 16 hex digits of its authority." \
  "runuser -u $(shq "$N_DAEMON_USER") -- $(shq "$N_LIB_DIR/$N_DAEMON_EXE") identity export --state-dir $(shq "$N_DAEMON_STATE")"
step instance "as base: the plan, its digest, then the unit files." \
  "/bin/sh INSTALL --run --names NAMES --phase instance --instance $(shq "$S_INST16")" \
  "/bin/sh INSTALL --run --names NAMES --phase instance --instance $(shq "$S_INST16") --confirm HEX" \
  "systemctl daemon-reload"
step project "once per project number, NN each of: $S_NNS; the plan, then its digest. The accounts it makes are what the projects file of the next step needs." \
  "/bin/sh INSTALL --run --names NAMES --phase project --number NN" \
  "/bin/sh INSTALL --run --names NAMES --phase project --number NN --confirm HEX"
step write-home "NEW_OUT is a new folder outside the checkout (every write needs a new one); it renders the home's first configuration, in its identity form, and the projects file." \
  "sh qualification/devlaunch/prepare.sh --write NEW_OUT --inputs $(shq "$S_INPUTS") --daemon-export $(shq "$S_EXPORT")"
step home-config "the home's first configuration, at its path." \
  "install -o root -g root -m 0644 $(shq "$S_OUT/home-config.json") $(shq "$N_HOME_CONFIG")"
step home-init "as the home account; the second command prints two lines, the home's TLS pin and public key, which go to the owner for the dev witness." \
  "runuser -u $(shq "$N_HOME_USER") -- $(shq "$N_LIB_DIR/$N_HOME_EXE") identity-init --config $(shq "$N_HOME_CONFIG")" \
  "runuser -u $(shq "$N_HOME_USER") -- $(shq "$N_LIB_DIR/$N_HOME_EXE") pins --config $(shq "$N_HOME_CONFIG")"
step witness "make devlaunch-build builds the dev witness and the deploy kit installs it. Its keys and slot are the owner's. The slot uses the inputs' slot_witness, slot_authority (the daemon's authority), slot_store and slot_epoch. The owner uses the home's two pins for enrollment and supplies witness_public_key, witness_tls_pin and the witness certificate."
}

# all_steps: the steps, the line where they stop and the note that closes them.
all_steps() {
  steps
  say "stop: the printed steps end at the owner's witness enrollment. For the later steps see qualification/devlaunch/README.md, After the dev witness."
  say "note: the workspace, the managed inputs, the agent copy, the prepare mode and the stamp are not steps of this kit: they are the agent kit's (devlaunch-agent-kit)."
}

# set_placeholders: the names of --dry, in capitals.
set_placeholders() {
  S_INST16=INST16 S_NNS=NN S_OUT=OUT S_INPUTS=INPUTS S_EXPORT=EXPORT
}

# --- --dry ---------------------------------------------------------------------

do_dry() {
  set_placeholders
  all_steps
  say "file home-config.json: $N_HOME_CONFIG, root:root 0644, needs INPUTS"
  say "file projects: $N_LAUNCHER_PROJECTS (installed by the files phase of install.sh), root:root 0644, needs INPUTS and the holder and workload accounts of each project"
  say "file INST16.conf: $N_LAUNCHER_INSTANCES/INST16.conf (installed by the files phase of install.sh), root:root 0644, needs EXPORT, PINS with a log_id and the daemon account"
  say "file managed.json: $N_MANAGED_CONFIG, root:root 0644, needs EXPORT, PINS, the witness inputs, the daemon account and the home account"
  say "file seat-pins: $L_SEAT_PINS, root:root 0644, needs the seat inputs"
  say "file desks: $L_DESKS, root:DAEMON_GROUP 0640, needs the desk account"
  say "file desk.conf: $L_DESK_CONF, root:root 0644, needs EXPORT, the daemon account and the desk account"
  desk_check
  say "file waiver.draft.json: $L_WAIVER, root:root 0644 (the owner installs it; the kit never does), needs EXPORT, PINS, the witness inputs, the waiver inputs, etc/machine-id, $N_LAUNCHER_DIGESTS and $L_PRODUCTION_PINS"
  say 'dry: nothing was written, installed or started'
}

# --- the write path ------------------------------------------------------------

# host_checks: a production marker, then the dev folders, as deploy-root.sh does.
host_checks() {
  for _m in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    if marker_hit "${_m%%:*}" "${_m#*:}"; then
      ERR="refused: production-host ${_m#*:}"
      return 1
    fi
  done
  if [ ! -d "$ROOTP$N_CONFIG_DIR" ]; then
    ERR="refused: no-dev-config the dev configuration folder is missing: the deploy kit's one-time steps come first"
    return 1
  fi
  if [ ! -d "$ROOTP$N_LIB_DIR" ]; then
    ERR="refused: no-dev-libdir the dev executable folder is missing: the deploy kit's one-time steps come first"
    return 1
  fi
  return 0
}

OUTP=''
# check_out: OUT is an absolute clean path that does not exist, in an existing
# folder, outside the checkout (live identities are never written where they
# could be committed), and neither it nor the physical path of its parent holds
# a blank or a control byte.
check_out() {
  case $OUT in
    /*) ;;
    *)
      ERR='refused: out OUT is not an absolute path'
      return 1
      ;;
  esac
  case $OUT in
    / | */ | *//* | */./* | */../* | */. | */..)
      ERR='refused: out OUT is not a clean path'
      return 1
      ;;
  esac
  if [ "$(printf '%s' "$OUT" | tr -d '!-~' | wc -c | tr -d ' ')" != 0 ]; then
    ERR='refused: out OUT holds a blank or a control byte'
    return 1
  fi
  if [ -e "$OUT" ] || [ -L "$OUT" ]; then
    ERR='refused: out OUT exists'
    return 1
  fi
  _par=${OUT%/*}
  [ -n "$_par" ] || _par=/
  if [ ! -d "$_par" ]; then
    ERR='refused: out the parent of OUT is not an existing folder'
    return 1
  fi
  # The marker keeps a trailing newline of the physical path ($(...) drops
  # them); the one pwd adds is cut. The path, which a link on the way may lead
  # anywhere, is judged like OUT's text before OUTP is built from it.
  _pp=$(cd "$_par" && pwd -P && printf .) || {
    ERR='refused: out the parent of OUT cannot be entered'
    return 1
  }
  _pp=${_pp%.}
  _pp=${_pp%?}
  if [ "$(printf '%s' "$_pp" | tr -d '!-~' | wc -c | tr -d ' ')" != 0 ]; then
    ERR='refused: out the physical path of OUT holds a blank or a control byte'
    return 1
  fi
  case $_pp in
    /) OUTP=/${OUT##*/} ;;
    *) OUTP=$_pp/${OUT##*/} ;;
  esac
  case $OUTP/ in
    "$REPO"/*)
      ERR='refused: out OUT lies in the checkout: live identities stay out of the repository'
      return 1
      ;;
  esac
  return 0
}

# seat_origin_real: in --write only, a seat origin of a reserved name is refused.
seat_origin_real() {
  has seat_origin || return 0
  _host=${1#https://}
  for _tld in invalid test example localhost; do
    case $_host in
      "$_tld" | *."$_tld")
        ERR='refused: inputs seat_origin is a reserved name'
        return 1
        ;;
    esac
  done
  return 0
}

# set_steps_values: what the written steps know.
set_steps_values() {
  set_placeholders
  S_OUT=$OUTP S_INPUTS=$INPUTS_FILE
  [ -z "$EXPORT_FILE" ] || S_EXPORT=$EXPORT_FILE
  [ -z "$X_INST16" ] || S_INST16=$X_INST16
  S_NNS=$(ivs project | awk '{ s = s (NR > 1 ? " " : "") $2 } END { print s }')
}

# do_write: the common code of --write and the sample write.
do_write() {
  [ -n "$INPUTS_FILE" ] || refuse usage '--inputs is required'
  judge_all || refuse_err
  host_checks || refuse_err
  check_out || refuse_err
  if [ "$SAMPLE" = 1 ]; then
    case $OUTP/ in
      "$ROOT"/*) ;;
      *) refuse sample 'the physical path of OUT is not below ROOT' ;;
    esac
  else
    seat_origin_real "$(iv seat_origin)" || refuse_err
  fi
  build
  set_steps_values
  _steps=$(all_steps)
  mkdir "$OUTP" || refuse out 'OUT could not be made'
  _sums=''
  _i=0
  while [ $_i -lt 8 ]; do
    _i=$((_i + 1))
    eval "_nm=\$R_NM$_i _why=\$R_WHY$_i _ct=\$R_CT$_i"
    if [ -n "$_why" ]; then
      say "skipped $_nm: $_why"
      continue
    fi
    if ! printf '%s\n' "$_ct" > "$OUTP/$_nm"; then
      printf 'failed: %s\n' "the file $_nm could not be written" >&2
      exit 1
    fi
    _h=$(printf '%s\n' "$_ct" | sha256sum | awk '{ print $1 }')
    _sums="$_sums$_h  $_nm$NL"
    say "wrote $_nm sha256 $_h"
    if [ "$_nm" = waiver.draft.json ] && [ "$WAIVER_PHASE" = 2 ]; then
      say "$PHASE2_TEXT"
    fi
    if [ "$_nm" = desk.conf ]; then
      desk_check
    fi
  done
  if ! printf '%s' "$_sums" > "$OUTP/SHA256SUMS" || ! printf '%s\n' "$_steps" > "$OUTP/STEPS"; then
    printf 'failed: %s\n' 'SHA256SUMS or STEPS could not be written' >&2
    exit 1
  fi
  say "$_steps"
  say 'write: ok'
}

# --- the sample write ----------------------------------------------------------

# sample_write ROOT OUT SET [PHASE]: the write path over a sample tree, with the
# value of --waiver-phase when one was given.
sample_write() {
  ROOT=$1 OUT=$2
  sample_set "$3"
  if [ $# -ge 4 ]; then
    take_phase "$4" || refuse_err
  fi
  case $ROOT in
    /) refuse sample 'ROOT is the root of the host' ;;
  esac
  if [ ! -d "$ROOT" ] || [ "$(cd "$ROOT" 2>/dev/null && pwd -P)" != "$ROOT" ]; then
    refuse sample 'ROOT is not a folder at its physical path'
  fi
  if [ -L "$ROOT/.devlaunch-kit-sample" ] || [ ! -f "$ROOT/.devlaunch-kit-sample" ]; then
    refuse sample 'ROOT holds no regular file .devlaunch-kit-sample'
  fi
  ROOTP=$ROOT SAMPLE=1 LOOKUP=files CLOCK=$FIXED_CLOCK
  F_PASSWD=$ROOT/etc/passwd F_MACHINE_ID=$ROOT/etc/machine-id
  F_DIGESTS=$ROOT$N_LAUNCHER_DIGESTS F_PPINS=$ROOT$L_PRODUCTION_PINS
  case $OUT in
    "$ROOT"/*) ;;
    *) refuse sample 'OUT is not below ROOT' ;;
  esac
  do_write
}

# --- --write -------------------------------------------------------------------

# chk_path CODE PATH: a path the steps print is made of printable ASCII and
# blanks (a blank prints quoted), so that no control byte, newline or byte over
# 127 reaches a step line; checked before the file is opened. An empty PATH (an
# argument not given) passes.
chk_path() {
  [ -n "$2" ] || return 0
  if [ "$(printf '%s' "$2" | tr -d ' -~' | wc -c | tr -d ' ')" != 0 ]; then
    ERR="refused: $1 path: a byte that is not printable ASCII"
    return 1
  fi
  return 0
}

real_write() {
  OUT=${1-}
  [ -n "$OUT" ] || usage
  shift
  while [ $# -gt 0 ]; do
    [ $# -ge 2 ] || usage
    case $1 in
      --inputs) [ -z "$INPUTS_FILE" ] || usage; INPUTS_FILE=$2 ;;
      --daemon-export) [ -z "$EXPORT_FILE" ] || usage; EXPORT_FILE=$2 ;;
      --home-pins) [ -z "$PINS_FILE" ] || usage; PINS_FILE=$2 ;;
      --waiver-phase) take_phase "$2" || refuse_err ;;
      *) usage ;;
    esac
    shift 2
  done
  chk_path inputs "$INPUTS_FILE" || refuse_err
  chk_path daemon-export "$EXPORT_FILE" || refuse_err
  chk_path home-pins "$PINS_FILE" || refuse_err
  ROOT=/ ROOTP='' SAMPLE=0 LOOKUP=getent
  CLOCK=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  F_MACHINE_ID=/etc/machine-id F_DIGESTS=$N_LAUNCHER_DIGESTS F_PPINS=$L_PRODUCTION_PINS
  do_write
}

# --- --self-test ---------------------------------------------------------------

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

# sample_set SET: the inputs, the export and the pins of a sample set.
sample_set() {
  case $1 in
    early) INPUTS_FILE=$ST/early/inputs EXPORT_FILE='' PINS_FILE='' ;;
    full) INPUTS_FILE=$ST/full/inputs EXPORT_FILE=$ST/full/daemon-export PINS_FILE=$ST/full/home-pins ;;
    nolog) INPUTS_FILE=$ST/full/inputs EXPORT_FILE=$ST/full/daemon-export PINS_FILE=$ST/full/home-pins-absent ;;
    *) usage ;;
  esac
}

# st_golden SET: renders a sample set and compares every file with its golden,
# byte for byte.
st_golden() {
  _set=$1
  _gd=$ST/golden/$_set
  case $_set in nolog) _gd=$ST/golden/full ;; esac
  sample_set "$_set"
  case $_set in
    early) _pd=$ST/early ;;
    *) _pd=$ST/full ;;
  esac
  F_PASSWD=$_pd/passwd F_MACHINE_ID=$ST/full/machine-id
  F_DIGESTS=$ST/full/digests F_PPINS=$ST/full/production-pins
  if ! judge_all; then
    st_bad "$_set: the sample is refused: ${ERR#refused: }"
    return 0
  fi
  build
  _i=0
  _names=' '
  while [ $_i -lt 8 ]; do
    _i=$((_i + 1))
    eval "_nm=\$R_NM$_i _why=\$R_WHY$_i _ct=\$R_CT$_i"
    if [ -n "$_why" ]; then
      case $_set in
        early)
          if [ -e "$_gd/$_nm" ]; then st_bad "$_set: $_nm is skipped but has a golden"; else st_ok "$_set skips $_nm"; fi
          ;;
        nolog)
          if [ "$_nm" = 0123456789abcdef.conf ]; then st_ok "$_set skips $_nm"; else st_bad "$_set: $_nm is skipped: $_why"; fi
          ;;
        *) st_bad "$_set: $_nm is skipped: $_why" ;;
      esac
      continue
    fi
    _names="$_names$_nm "
    _g=$_gd/$_nm
    if [ "$_set" = nolog ]; then continue; fi
    if [ -L "$_g" ] || [ ! -f "$_g" ]; then
      st_bad "$_set: no golden $_nm"
      continue
    fi
    _gsz=$(wc -c < "$_g" | tr -d ' ')
    if [ "$(cat "$_g")" != "$_ct" ] || [ "$_gsz" -ne $((${#_ct} + 1)) ]; then
      st_bad "$_set: $_nm differs from its golden"
    else
      st_ok "golden $_set/$_nm"
    fi
  done
  if [ "$_set" != nolog ]; then
    for _g in "$_gd"/*; do
      [ -e "$_g" ] || continue
      case $_names in
        *" ${_g##*/} "*) ;;
        *) st_bad "$_set: the golden ${_g##*/} is no file the kit renders" ;;
      esac
    done
  fi
}

# st_nolog: the sample without a launch log renders the full set but the instance
# file and a managed.json without log_id.
st_nolog() {
  st_golden nolog
  eval "_ct=\$R_CT4"
  case $_ct in
    *'"log_id"'*) st_bad 'nolog: managed.json has a log_id' ;;
    *) st_ok 'nolog managed.json has no log_id' ;;
  esac
}

# st_waiver_pair: the full sample with the render pair in its digests file renders
# a waiver draft that pins both, byte for byte its golden; the pair in one member
# only, twice or with a digest of the wrong length draws the reason of its
# expected.txt and no draft. (The full sample, with no pair, is the pair-absent
# case of st_golden.)
st_waiver_pair() {
  sample_set full
  F_PASSWD=$ST/full/passwd F_MACHINE_ID=$ST/full/machine-id F_PPINS=$ST/full/production-pins
  F_DIGESTS=$ST/waiver/pair/digests
  if ! judge_all; then
    st_bad "waiver pair: the sample is refused: ${ERR#refused: }"
    return 0
  fi
  build
  eval "_nm=\$R_NM8 _why=\$R_WHY8 _ct=\$R_CT8"
  _g=$ST/waiver/pair/$_nm
  if [ -n "$_why" ]; then
    st_bad "waiver pair: $_nm is skipped: $_why"
  elif [ -L "$_g" ] || [ ! -f "$_g" ]; then
    st_bad "waiver pair: no golden $_nm"
  elif [ "$(cat "$_g")" != "$_ct" ] || [ "$(wc -c < "$_g" | tr -d ' ')" -ne $((${#_ct} + 1)) ]; then
    st_bad "waiver pair: $_nm differs from its golden"
  else
    case $_ct in
      *'"ataniq-render":"'*'"ataniq-render-witness":"'*) st_ok "golden waiver pair/$_nm" ;;
      *) st_bad "waiver pair: $_nm does not pin the pair" ;;
    esac
  fi
  set +f
  set -- "$ST"/waiver/bad/*/
  set -f
  for _d in "$@"; do
    [ -d "$_d" ] || continue
    _d=${_d%/}
    _c=${_d##*/}
    F_DIGESTS=$_d/digests
    build
    eval "_why=\$R_WHY8 _ct=\$R_CT8"
    if [ ! -f "$_d/digests" ] || [ ! -f "$_d/expected.txt" ]; then
      st_bad "waiver bad $_c: no digests and expected.txt"
    elif [ -n "$_ct" ] || [ "$_why" != "$(cat "$_d/expected.txt")" ]; then
      st_bad "waiver bad $_c: drawn as '$_why'"
    else
      st_ok "waiver bad $_c"
    fi
  done
  F_DIGESTS=$ST/full/digests
}

# st_waiver_phase: the full sample with phase 2 renders the full golden's waiver
# draft with "phase":2 in place of "phase":1 and nothing else changed (phase 1,
# the default, is the golden itself, st_golden); --waiver-phase takes 1 or 2,
# once, and nothing else.
st_waiver_phase() {
  sample_set full
  F_PASSWD=$ST/full/passwd F_MACHINE_ID=$ST/full/machine-id F_PPINS=$ST/full/production-pins
  F_DIGESTS=$ST/full/digests
  if ! judge_all; then
    st_bad "waiver phase 2: the sample is refused: ${ERR#refused: }"
    return 0
  fi
  WAIVER_PHASE=2
  build
  WAIVER_PHASE=1
  eval "_nm=\$R_NM8 _why=\$R_WHY8 _ct=\$R_CT8"
  _g=$ST/golden/full/$_nm
  if [ -n "$_why" ]; then
    st_bad "waiver phase 2: $_nm is skipped: $_why"
  elif [ -L "$_g" ] || [ ! -f "$_g" ]; then
    st_bad "waiver phase 2: no golden $_nm"
  elif [ "$(sed 's/"phase":1,"production_pins_sha256"/"phase":2,"production_pins_sha256"/' "$_g")" != "$_ct" ] ||
    [ "$(cat "$_g")" = "$_ct" ]; then
    st_bad "waiver phase 2: $_nm is not the full golden with phase 2"
  else
    st_ok "waiver phase 2/$_nm"
  fi
  _pbad=''
  for _p in 1 2; do
    (take_phase "$_p") || _pbad="$_pbad $_p"
  done
  for _p in 0 3 '' 01 ' 2' '2 ' 1x 12; do
    if (take_phase "$_p"); then _pbad="$_pbad '$_p'"; fi
  done
  if (PHASE_GIVEN=0 && take_phase 2 && take_phase 2); then _pbad="$_pbad twice"; fi
  if [ -z "$_pbad" ]; then
    st_ok 'waiver phase: 1 or 2, once'
  else
    st_bad "waiver phase: misjudged:$_pbad"
  fi
}

# st_bad_cases: every folder of bad/ holds one of the three inputs and the
# refusal it must draw.
st_bad_cases() {
  set +f
  set -- "$ST"/bad/*/
  set -f
  for _d in "$@"; do
    [ -d "$_d" ] || continue
    _d=${_d%/}
    _c=${_d##*/}
    sample_set full
    _n=0
    for _kind in inputs daemon-export home-pins; do
      [ -f "$_d/$_kind" ] || continue
      _n=$((_n + 1))
      case $_kind in
        inputs) INPUTS_FILE=$_d/inputs ;;
        daemon-export) EXPORT_FILE=$_d/daemon-export ;;
        home-pins) PINS_FILE=$_d/home-pins ;;
      esac
    done
    if [ "$_n" != 1 ] || [ ! -f "$_d/expected.txt" ]; then
      st_bad "bad $_c: not one input file and an expected.txt"
      continue
    fi
    _want=$(cat "$_d/expected.txt")
    if judge_all; then
      st_bad "bad $_c: not refused"
    elif [ "$ERR" = "$_want" ]; then
      st_ok "bad $_c"
    else
      st_bad "bad $_c: refused as ${ERR#refused: }"
    fi
  done
}

# st_steps: K_WHO and steps() name the same steps in the same order: the eleven
# of the bring-up, the last one the dev witness's.
st_steps() {
  set_placeholders
  _want=$(printf '%s\n' "$K_WHO" | awk 'NF { print $1 }')
  _got=$(steps | sed -n 's/^step \([a-z-]*\) (.*/\1/p')
  _last=$(printf '%s\n' "$_want" | awk 'END { print $1 }')
  if [ "$_want" = "$_got" ] && [ "$(printf '%s\n' "$_want" | wc -l | tr -d ' ')" = 11 ] && [ "$_last" = witness ]; then
    st_ok 'steps: the 11 ids of K_WHO, in order, witness last'
  else
    st_bad 'steps: steps() and K_WHO differ'
  fi
}

# st_q VALUE WANT: shq of VALUE is the word WANT, written out here.
st_q() {
  _g=$(shq "$1")
  if [ "$_g" != "$2" ]; then _qbad=$((_qbad + 1)); fi
}

# st_quote: shq on eight fixed values against their words.
st_quote() {
  _qbad=0
  st_q "a'b" "'a'\\''b'"
  st_q "''" "''\\'''\\'''"
  st_q 'run[1]' "'run[1]'"
  st_q '$(id)' "'\$(id)'"
  st_q '`id`' "'\`id\`'"
  st_q 'x;y' "'x;y'"
  st_q '~u' "'~u'"
  st_q 'a b' "'a b'"
  if [ "$_qbad" = 0 ]; then
    st_ok 'quote: 8 values'
  else
    st_bad "quote: $_qbad of 8 values are not quoted as written"
  fi
}

# st_markers: the marker list holds the nine rows of CheckHost.
st_markers() {
  _nm=$(printf '%s\n' "$L_MARKERS" | awk 'NF == 2 { n++ } END { print n + 0 }')
  if [ "$_nm" = 9 ]; then st_ok 'markers: nine rows'; else st_bad "markers: $_nm rows, want 9"; fi
}

self_test() {
  LOOKUP=files CLOCK=$FIXED_CLOCK SAMPLE=1
  st_ok "names: dev.names read, MODE $N_MODE"
  st_markers
  st_steps
  st_quote
  st_golden early
  st_golden full
  st_nolog
  st_waiver_pair
  st_waiver_phase
  st_bad_cases
  if [ "$ST_FAIL" -ne 0 ]; then
    say "$ME self-test: $ST_FAIL of $ST_N checks failed"
    exit 1
  fi
  say "$ME self-test: $ST_N checks passed"
}

# --- main ----------------------------------------------------------------------

_uid=$(id -u 2>/dev/null) || _uid=''
case $_uid in
  '' | *[!0-9]* | 0) refuse root "this kit never runs as root (user id '$_uid')" ;;
esac
case $0 in
  */*) _dir=${0%/*} ;;
  *) _dir=. ;;
esac
HERE=$(cd "$_dir" 2>/dev/null && pwd -P) || refuse usage 'cannot find the folder of this script'
REPO=$(cd "$HERE/../.." 2>/dev/null && pwd -P) || refuse usage 'cannot find the checkout'
ST=$HERE/prepare-self-test
read_names || refuse_err

case ${1-} in
  --dry)
    [ $# -eq 1 ] || usage
    do_dry
    ;;
  --self-test)
    if [ $# -eq 1 ]; then
      self_test
    elif [ $# -eq 5 ] && [ "$2" = write ]; then
      sample_write "$3" "$4" "$5"
    elif [ $# -eq 7 ] && [ "$2" = write ] && [ "$6" = --waiver-phase ]; then
      sample_write "$3" "$4" "$5" "$7"
    else
      usage
    fi
    ;;
  --write)
    shift
    real_write "$@"
    ;;
  *) usage ;;
esac
