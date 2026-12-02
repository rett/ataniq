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
#   prepare.sh --self-test write ROOT OUT early|full|nolog
#   prepare.sh --write OUT --inputs FILE [--daemon-export FILE] [--home-pins FILE]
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

ME=prepare.sh
FIXED_CLOCK=2026-01-02T03:04:05Z
NL='
'
TAB=$(printf '\t')
IFS=" $TAB$NL"
# The names dev.names must hold, each once.
NAMES_WANT='MODE LIB_DIR CONFIG_DIR MANAGED_CONFIG LAUNCHER_DIGESTS LAUNCHER_INSTANCES LAUNCHER_PROJECTS INSTANCE_RUN DAEMON_EXE HOME_EXE LAUNCHER_EXE HOLDER_EXE PROBE_EXE HOOK_EXE DESK_EXE DAEMON_USER HOME_USER HOLDER_PREFIX WORKLOAD_PREFIX DESK_USER DAEMON_UNIT HOME_UNIT LAUNCHER_SOCKET DESK_SOCKET_UNIT ADMIN_SOCKET_UNIT DAEMON_STATE DAEMON_RUN HOME_CONFIG HOME_ROOT HOME_RECORDS'

ERR=''
LOOKUP=getent
CLOCK=''
INPUTS_FILE=''
EXPORT_FILE=''
PINS_FILE=''
F_PASSWD=''
F_GROUP=''
F_MACHINE_ID=''
F_DIGESTS=''
F_PPINS=''
REPO=''
HERE=''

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
  refuse usage "$ME --self-test"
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
    case " $NAMES_WANT " in *" $_n "*) eval "N_$_n=\$_v" ;; esac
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
  } else if (k == "slot_witness" || k == "slot_authority" || k == "slot_store") {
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

# judge_all reads and judges every file the call names, and that the export and
# the pins are one instance's. Nothing is written before it passes.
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
  CT=$(printf 'socket=%s/%s/desk/desk.sock\nuid=%s' "$N_INSTANCE_RUN" "$X_INST16" "$_duid")
  return 0
}

# The release names of the six executables the waiver's builds member pins.
BUILDS_NAMES='DAEMON_EXE:ataniqd HOLDER_EXE:ataniq-holder LAUNCHER_EXE:ataniq-launcher PROBE_EXE:ataniq-probe HOOK_EXE:ataniq-hook HOME_EXE:ataniq-home'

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
  CT=$(printf '{"absent_checks":["assertion-10","g12-go","pk4-client","s3-provider-facts","s6-qualification","sb2-holder"],"activation_epoch":"%s","builds":{"ataniq-holder":"%s","ataniq-home":"%s","ataniq-hook":"%s","ataniq-launcher":"%s","ataniq-probe":"%s","ataniqd":"%s","release":"%s"},"format":"ataniq-devlaunch-waiver","home":{"incarnation":"%s","key_id":"%s","ledger_id":"%s","store":"%s"},"instance":{"authority":"%s","incarnation":"%s"},"machine":"%s","not_after":"%s","phase":1,"production_pins_sha256":"%s","profile_digests":[],"providers":[],"reason":"%s","schema":1,"scope":[%s],"signed_at":"%s","witness":{"public_key_sha256":"%s","slot":{"authority":"%s","store":"%s","witness":"%s"},"slot_epoch":"%s"}}' \
    "$(iv waiver_epoch)" "$(_bv ataniq-holder)" "$(_bv ataniq-home)" "$(_bv ataniq-hook)" "$(_bv ataniq-launcher)" "$(_bv ataniq-probe)" "$(_bv ataniqd)" "$(iv waiver_release)" \
    "$P_LINC" "$P_KEYID" "$P_LID" "$P_LSTORE" "$X_AUTH" "$X_INC" "$_mach" "$_notafter" "$_pph" "$(iv waiver_reason)" "$_scope" "$CLOCK" \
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
  F_PASSWD=$_pd/passwd F_GROUP=$_pd/group F_MACHINE_ID=$ST/full/machine-id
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

# st_markers: the marker list holds the nine rows of CheckHost.
st_markers() {
  _nm=$(printf '%s\n' "$L_MARKERS" | awk 'NF == 2 { n++ } END { print n + 0 }')
  if [ "$_nm" = 9 ]; then st_ok 'markers: nine rows'; else st_bad "markers: $_nm rows, want 9"; fi
}

self_test() {
  LOOKUP=files CLOCK=$FIXED_CLOCK
  st_ok "names: dev.names read, MODE $N_MODE"
  st_markers
  st_golden early
  st_golden full
  st_nolog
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
  --self-test)
    [ $# -eq 1 ] || usage
    self_test
    ;;
  *) usage ;;
esac
