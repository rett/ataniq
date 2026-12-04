#!/bin/sh
# Render the scratch machine's seat and its port front. Only the lead uses
# --write, unprivileged on that machine. Everyone may preview the hand steps
# or check the fixtures. All three modes leave the running system alone.
# See README.md, "The seat kit".
#
#   seat-kit.sh --dry
#   seat-kit.sh --write OUT --gate-address 127.0.0.1:PORT [--front-port PORT]
#   seat-kit.sh --self-test [write ROOT OUT]
#
# Exit 2 for usage or a refusal before creating OUT. Exit 1 for a failed
# self-test or a failed write after creating OUT (keep it for inspection).
LC_ALL=C
export LC_ALL
unset CDPATH ENV BASH_ENV
set -fu
umask 077

L_LIB=/usr/lib/ataniq-devlaunch # hostlayout dev LibDir
L_CONFIG=/etc/ataniq-devlaunch # hostlayout dev ConfigDir
L_MANAGED=/etc/ataniq-devlaunch/managed.json # hostlayout dev ManagedConfig
L_SEAT_PINS=/etc/ataniq-devlaunch/seat-pins # hostlayout dev SeatPins
L_DAEMON_EXE=ataniqd-devlaunch # hostlayout dev DaemonExe
L_DAEMON_UNIT=ataniq-dev-daemon.service # hostlayout dev DaemonUnit
K_DESK_SOCKET=ataniq-dev-desk.socket # kit
K_ADMIN_SOCKET=ataniq-dev-admin.socket # kit
K_SEAT_EXE=ataniq-seat # kit
K_SEAT_UNIT=ataniq-dev-seat.service # kit
K_FRONT_SOCKET=ataniq-dev-seat-front.socket # kit
K_FRONT_SERVICE=ataniq-dev-seat-front.service # kit
K_SEAT_USER=ataniq-seat-dev # kit
K_CONFIG=/etc/ataniq-devlaunch-seat # kit
K_STATE=/var/lib/ataniq-devlaunch-seat # kit
K_RUNTIME=/run/ataniq-devlaunch-seat # kit
K_GUARD=/var/lib/ataniq-devlaunch-seat-guard # kit
K_ORIGIN=$K_CONFIG/origin # kit
K_PIN=$K_CONFIG/gate.pin # kit
K_IDENTITY=$K_STATE/identity # kit
K_JOURNAL=$K_STATE/journal # kit
K_SOCKET=$K_RUNTIME/http.sock # kit
K_UNITS=/etc/systemd/system # kit
K_PROXYD=/usr/lib/systemd/systemd-socket-proxyd # kit
K_FRONT_PORT=80 # kit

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

refuse() {
  printf 'refused: %s %s\n' "$1" "$2" >&2
  exit 2
}

failed() {
  printf 'failed: %s\n' "$1" >&2
  exit 1
}

usage() {
  refuse usage 'seat-kit.sh --dry | --write OUT --gate-address 127.0.0.1:PORT [--front-port PORT] | --self-test [write ROOT OUT]'
}

# The same marker judge as deploy-root.sh. Anything but absence, including a
# permission error, counts as a hit. Directory markers count when nonempty.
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

check_host() {
  while read -r kind path; do
    [ -n "$kind" ] || continue
    # Escape newlines in ls output so command substitution preserves evidence of an entry.
    if QUOTING_STYLE=escape marker_hit "$kind" "$path"; then refuse production-host "$path"; fi
    # A marker can be absent even when its parent is reached through a link.
    marker_path=$(realpath -m -- "$ROOT/$path") || refuse out "cannot resolve $path"
    case $OUT in
      "$marker_path"|"$marker_path"/*) refuse out "OUT overlaps production marker $path" ;;
    esac
  done <<MARKERS
$L_MARKERS
MARKERS
  [ -d "$ROOT$L_CONFIG" ] || refuse no-dev-config "$L_CONFIG is missing"
  [ -d "$ROOT$L_LIB" ] || refuse no-dev-libdir "$L_LIB is missing"
}

# Canonical decimal, with the length checked before the shell integer test.
port() {
  case $1 in ''|0*|*[!0-9]*|??????*) return 1 ;; esac
  [ "$1" -le 65535 ]
}

options() {
  GATE='' FRONT=''
  while [ "$#" -ge 2 ]; do
    case $1 in
      --gate-address)
        [ -z "$GATE" ] || usage
        case $2 in
          127.0.0.1:*) port "${2#*:}" || refuse gate-address 'expected 127.0.0.1:PORT' ;;
          *) refuse gate-address 'expected 127.0.0.1:PORT' ;;
        esac
        GATE=$2 ;;
      --front-port)
        [ -z "$FRONT" ] || usage
        port "$2" || refuse front-port 'expected a decimal port from 1 to 65535'
        FRONT=$2 ;;
      *) usage ;;
    esac
    shift 2
  done
  [ "$#" -eq 0 ] && [ -n "$GATE" ] || usage
  FRONT=${FRONT:-$K_FRONT_PORT}
  [ "$FRONT" != "${GATE#*:}" ] || refuse front-port 'the front and the gate need different ports'
}

# One argument per line, never evaluated by the shell.
fixture_options() {
  [ -f "$1" ] || failed 'missing fixture arguments'
  args_file=$1
  set --
  while IFS= read -r arg || [ -n "$arg" ]; do set -- "$@" "$arg"; done < "$args_file"
  options "$@"
}

# Enforce the checkout and sample boundaries on the physical parent, even
# when a component is a link. Only clean paths are printed in root steps.
check_out() {
  case $OUT in /*) ;; *) refuse out 'OUT must be absolute' ;; esac
  case $OUT in
    *[!A-Za-z0-9_./+-]*|*/|*//*|*/./*|*/../*|*/.|*/..) refuse out 'OUT must be a clean path' ;;
  esac
  if [ -e "$OUT" ] || [ -L "$OUT" ]; then refuse out 'OUT exists'; fi
  parent=${OUT%/*}
  # Keep trailing newlines of the physical path until after the byte check.
  physical=$(cd "${parent:-/}" 2>/dev/null && pwd -P && printf .) ||
    refuse out 'the parent of OUT must be an existing folder'
  physical=${physical%.}
  physical=${physical%?}
  case $physical in *[!A-Za-z0-9_./+-]*) refuse out 'unsafe physical path of OUT' ;; esac
  OUT=${physical%/}/${OUT##*/}
  case $OUT in "$REPO"|"$REPO"/*) refuse out 'OUT lies in the checkout' ;; esac
  if [ -n "$ROOT" ]; then
    case $OUT in "$ROOT"/*) ;; *) refuse sample 'OUT lies outside ROOT' ;; esac
  fi
}

sample_root() {
  ROOT=$1
  [ -n "$ROOT" ] && [ "$ROOT" != / ] && [ -d "$ROOT" ] &&
    [ "$(cd "$ROOT" && pwd -P && printf .)" = "$ROOT
." ] || refuse sample 'ROOT must be a physical sample folder'
  marker=$ROOT/.devlaunch-seat-kit-sample
  [ -f "$marker" ] && [ ! -L "$marker" ] || refuse sample 'missing regular .devlaunch-seat-kit-sample'
}

# Common restrictions from the production seat service. The port front gets
# its network listener from its socket unit and only opens Unix sockets.
hardening() {
  cat <<'HARDENING'
NoNewPrivileges=yes
CapabilityBoundingSet=
AmbientCapabilities=
ProtectSystem=strict
ProtectHome=yes
PrivateTmp=yes
PrivateDevices=yes
ProtectProc=invisible
ProcSubset=pid
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectKernelLogs=yes
ProtectControlGroups=yes
ProtectClock=yes
ProtectHostname=yes
RestrictNamespaces=yes
RestrictRealtime=yes
RestrictSUIDSGID=yes
LockPersonality=yes
MemoryDenyWriteExecute=yes
RemoveIPC=yes
KeyringMode=private
SystemCallArchitectures=native
SystemCallFilter=@system-service
SystemCallFilter=~@privileged @resources
SystemCallErrorNumber=EPERM
MemoryMax=256M
TasksMax=64
HARDENING
}

seat_service() {
  cat <<UNIT || return 1
[Unit]
Description=Dev seat
After=network.target

[Service]
Type=simple
User=$K_SEAT_USER
Group=$K_SEAT_USER
ExecStart=$L_LIB/$K_SEAT_EXE --origin-file $K_ORIGIN --socket $K_SOCKET --socket-mode 0660 --client-addr-header X-Forwarded-For --identity $K_IDENTITY --seat-journal $K_JOURNAL --decision-guard $K_GUARD --gate $GATE --gate-pin-file $K_PIN
Restart=on-failure
RestartSec=5s
RuntimeDirectory=${K_RUNTIME##*/}
RuntimeDirectoryMode=0750
StateDirectory=${K_STATE##*/}
StateDirectoryMode=0700
UMask=0077
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
IPAddressDeny=any
IPAddressAllow=127.0.0.1
SocketBindDeny=any
UNIT
  hardening
}

front_socket() {
  cat <<UNIT
[Unit]
Description=Port for the dev seat's reverse proxy

[Socket]
ListenStream=$FRONT
Accept=no
Service=$K_FRONT_SERVICE
UNIT
}

front_service() {
  cat <<UNIT || return 1
[Unit]
Description=Forward the reverse proxy's HTTP connection to the dev seat
After=$K_SEAT_UNIT

[Service]
ExecStart=$K_PROXYD $K_SOCKET
DynamicUser=yes
SupplementaryGroups=$K_SEAT_USER
RestrictAddressFamilies=AF_UNIX
SocketBindDeny=any
UNIT
  hardening
}

unit_text() {
  case $1 in
    "$K_SEAT_UNIT") seat_service ;;
    "$K_FRONT_SOCKET") front_socket ;;
    "$K_FRONT_SERVICE") front_service ;;
    *) return 1 ;;
  esac
}

unit_sums() {
  sha256sum -- "$K_SEAT_UNIT" "$K_FRONT_SOCKET" "$K_FRONT_SERVICE"
}

step() { printf 'step %s (%s): %s\n' "$1" "$2" "$3"; }
cmd() { printf '    $ %s\n' "$1"; }

steps() {
  step account 'root, lead' 'On the scratch machine, create the seat group and account once. Log each root step except pairing.'
  cmd "groupadd --system $K_SEAT_USER"
  cmd "useradd --system --gid $K_SEAT_USER --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin $K_SEAT_USER"
  step folders 'root, lead' 'Make the configuration and state folders and an empty root-owned decision guard. A decisions.inhibit entry pauses decisions.'
  cmd "install -d -o root -g root -m 0755 $K_CONFIG $K_GUARD"
  cmd "install -d -o $K_SEAT_USER -g $K_SEAT_USER -m 0700 $K_STATE"
  step gate-init 'root, lead' "Make the seat identity once. Save the single printed fingerprint outside the checkout for seat_pin."
  cmd "runuser -u $K_SEAT_USER -- $L_LIB/$K_SEAT_EXE gate-init --identity $K_IDENTITY"
  step origin 'root, lead' "Use the owner's note to replace NAME with the seat's private origin name. Write one line, with no port or trailing slash."
  cmd "printf '%s\\n' 'https://NAME' | install -o root -g root -m 0644 /dev/stdin $K_ORIGIN"
  step inputs lead "Choose a free gate port at or above the scratch host's net.ipv4.ip_unprivileged_port_start. The daemon account binds the gate. Systemd binds the front port. Add 'seat_gate_address $GATE', 'seat_origin https://NAME' and 'seat_pin HEX' to the configuration inputs, using the origin file's value and the fingerprint from gate-init. Use the saved daemon export and home pins."
  cmd "sh qualification/devlaunch/prepare.sh --write 'NEW_OUT' --inputs 'INPUTS' --daemon-export 'EXPORT' --home-pins 'PINS'"
  step managed-config 'root, lead' "Install the new managed.json and seat-pins before starting or restarting the daemon (configuration steps 12 and 13)."
  cmd "install -o root -g root -m 0644 'NEW_OUT/managed.json' $L_MANAGED"
  cmd "install -o root -g root -m 0644 'NEW_OUT/seat-pins' $L_SEAT_PINS"
  step units 'root, lead' 'Install the three reviewed units and reload the unit files.'
  for unit in $UNITS; do
    cmd "install -o root -g root -m 0644 '$OUT/$unit' $K_UNITS/$unit"
  done
  cmd 'systemctl daemon-reload'
  step daemon-units 'root, lead' "With the witness and home running and configuration steps through 16 complete, start the desk and admin sockets (step 17)."
  cmd "systemctl start $K_DESK_SOCKET $K_ADMIN_SOCKET"
  step daemon-process 'root, lead' "Choose the applicable command. Use start for the first run. Use restart if the daemon is already running with the old configuration."
  cmd "systemctl start $L_DAEMON_UNIT"
  cmd "systemctl restart $L_DAEMON_UNIT"
  step gate-listener 'root, lead' "Read the current daemon invocation's journal. Continue only if it reports 'seat gate: listening on $GATE, key fingerprint HEX' for the configured address."
  cmd "journalctl -b \"_SYSTEMD_INVOCATION_ID=\$(systemctl show --property=InvocationID --value $L_DAEMON_UNIT)\""
  step gate-pin 'root, lead' "Use HEX from that listening line. Compare the installed pin with its fingerprint."
  cmd "printf '%s\\n' 'HEX' | install -o root -g root -m 0644 /dev/stdin $K_PIN"
  cmd "cat $K_PIN"
  step front-start 'root, lead' "Confirm the seat is stopped and restrict the front port to the owner's proxy. Start the front socket alone. Continue only if it is listening on port $FRONT."
  cmd "systemctl start $K_FRONT_SOCKET"
  cmd "systemctl status $K_FRONT_SOCKET"
  step front-access owner "With the seat still stopped, check TCP connections to the scratch machine's port $FRONT from two hosts. The proxy must connect and a host outside the proxy must be unable to connect. Stop here if either check fails."
  step seat-start 'root, lead' "After both checks pass, start the seat. Look for 'linking to the seat gate', 'decisions follow the guard' and 'serving on'. Expect ok from /healthz. Check the daemon's journal for 'serving pairing, login and the control cards'."
  cmd "systemctl start $K_SEAT_UNIT"
  cmd "journalctl -b -u $K_SEAT_UNIT -u $L_DAEMON_UNIT"
  cmd "curl --fail --unix-socket $K_SOCKET 'http://127.0.0.1/healthz'"
  step front-check owner "Open 'https://NAME' on the phone through the proxy."
  step pair 'root, lead' "Use an unrecorded terminal. The lead runs admin pair as root. The owner scans the QR and makes the passkey on the phone. Compare all eight words in order. Type yes only when the single credential shown is the one the owner's phone just made. Log only the outcome. Keep the code and QR out of every log."
  cmd "$L_LIB/$L_DAEMON_EXE admin pair --config $L_MANAGED"
}

dry() {
  OUT=OUT GATE=127.0.0.1:PORT FRONT=$K_FRONT_PORT
  for unit in $UNITS; do
    printf "file 'OUT/%s' -> %s/%s root:root 0644\n" "$unit" "$K_UNITS" "$unit"
  done
  printf '%s\n' "file 'OUT/SHA256SUMS' and 'OUT/STEPS' stay in OUT"
  steps
  printf '%s\n' 'dry: nothing was written, installed or started'
}

write_out() {
  check_out
  check_host
  mkdir -m 0700 -- "$OUT" || refuse out 'could not create OUT'
  for unit in $UNITS; do
    unit_text "$unit" > "$OUT/$unit" || failed "could not write $unit"
    chmod 0600 -- "$OUT/$unit" || failed "could not set permissions on $unit"
  done
  (cd "$OUT" && unit_sums) > "$OUT/SHA256SUMS" || failed 'could not write SHA256SUMS'
  steps > "$OUT/STEPS" || failed 'could not write STEPS'
  chmod 0600 -- "$OUT/SHA256SUMS" "$OUT/STEPS" || failed 'could not set file permissions'
  cat "$OUT/STEPS" || failed 'could not print STEPS'
  printf '%s\n' 'write: ok'
}

# Read-only self-test. Compare all rendered bytes including the final LF.
self_test() {
  fixture_options "$ST/sample/args"
  OUT=OUT
  for unit in $UNITS; do
    unit_text "$unit" | cmp -s - "$ST/golden/$unit" || failed "golden $unit differs"
  done
  steps | cmp -s - "$ST/golden/STEPS" || failed 'golden STEPS differs'
  (cd "$ST/golden" && unit_sums) | cmp -s - "$ST/golden/SHA256SUMS" || failed 'golden SHA256SUMS differs'
  set +f
  for dir in "$ST"/bad/*; do
    rc=0
    got=$(fixture_options "$dir/args" 2>&1) || rc=$?
    want=$(cat "$dir/expected.txt") || failed 'missing refusal fixture'
    [ "$rc" -eq 2 ] && [ "$got" = "$want" ] || failed "bad fixture ${dir##*/}"
  done
  set -f
  printf '%s\n' 'seat-kit.sh self-test: all checks passed'
}

uid=$(id -u) || refuse root 'cannot determine the user id'
case $uid in ''|0|*[!0-9]*) refuse root 'this kit never runs as root' ;; esac
case $0 in */*) dir=${0%/*} ;; *) dir=. ;; esac
HERE=$(cd "$dir" && pwd -P) || refuse usage 'cannot locate the kit'
REPO=$(cd "$HERE/../.." && pwd -P) || refuse usage 'cannot locate the checkout'
ST=$HERE/seat-kit-self-test
UNITS="$K_SEAT_UNIT $K_FRONT_SOCKET $K_FRONT_SERVICE"
ROOT=''

case ${1-} in
  --dry) [ "$#" -eq 1 ] || usage; dry ;;
  --write)
    [ "$#" -ge 4 ] || usage
    OUT=$2
    shift 2
    options "$@"
    write_out ;;
  --self-test)
    if [ "$#" -eq 1 ]; then
      # A refusal of the positive fixture is a test failure, not CLI usage.
      (self_test) || exit 1
    elif [ "$#" -eq 4 ] && [ "$2" = write ]; then
      sample_root "$3"
      OUT=$4
      fixture_options "$ST/sample/args"
      write_out
    else
      usage
    fi ;;
  *) usage ;;
esac
