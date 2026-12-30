#!/bin/sh
# qualify.sh: the owner's qualification of the authority host's pull, run once
# on a throwaway scratch machine with the authority host's kernel and systemd.
# It proves on a real kernel what the tests can only feed fakes: the kernel
# query of `ah-switch netproof`, the fetch unit's gate and address filters,
# and one whole pull through `ah-fetch`. Read README.md beside this file
# first.
#
#   qualify.sh --run --bins DIR --src DIR [--results DIR]
#   qualify.sh --dry [--bins DIR] [--src DIR] [--results DIR]
#   qualify.sh --self-test
#
# Who runs what. --run is the owner's alone: it needs root, a terminal and a
# throwaway machine with systemd 257 or newer, and refuses otherwise. It
# makes units, a user, a network interface with two addresses, an sshd and
# folders, runs the bootstrap of the authority host, and switches that
# machine to a test release. An agent runs this script only with --dry or
# --self-test, never with --run. --dry prints every step with its exact
# command and starts nothing: it runs no program and reads and writes no
# file. --self-test computes and prints the units, commands and files the
# steps use, and the run's tally and verdict of 5a on sample results, and
# runs nothing either. A value --dry cannot know is printed as a name in
# capitals (RUNID, KEY-OF-FILE).
#
# --bins DIR holds the static ah-switch, ah-noaicheck and ah-release of the
# commit under test. --src DIR is a copy of deploy/authority-host of the same
# commit: its share/ah-fetch is the helper installed and run, its
# bootstrap/host-bootstrap.sh makes the authority host's layout, and its
# share/ lists go into the test release. --results DIR is a new folder for
# the evidence (default /root/pull-qualification/RUNID); it is kept.
#
# What --run proves, each check printing PASS or FAIL and writing its
# evidence into the results folder:
#  1. The bpf query layout: `ah-switch netproof UNIT --allow ADDR` on a unit
#     made with the helper's own properties (and its own check and gate)
#     names at least one cgroup_skb program per direction; as the nobody user
#     (setpriv) it is refused, and as root without any capability the kernel
#     answers EPERM.
#  2. Negative controls, each refused: a unit without IPAddress lines, a unit
#     with IPAccounting=yes only, a unit under a parent slice with its own
#     IPAddressAllow, a unit with RestrictNetworkInterfaces.
#  3. The gate: the helper's unit waits, no sftp or ssh runs in it before the
#     byte and sshd sees no connection; a gate that times out leaves no unit.
#  4. From inside such a unit, loopback (IPv4 and IPv6) and a second local
#     address are refused while sshd listens on each; the allowed address
#     reaches the read-only sftp export of a local sshd (a dummy interface
#     with two documentation addresses, an ah-releases chroot like the pull
#     design's AI-host side).
#  5. One full pull of a test release built with `ah-release build` (counter
#     1, for the fresh layout the bootstrap makes), through the installed
#     ah-fetch in its real mode against that export, signed with a throwaway
#     key made for the run, ending in a healthy switch. The owner types the
#     key's passphrase and the yes; the script says what to type when.
#  6. bpftool's view of the step 1 unit's cgroup, recorded beside the Go
#     result once when bpftool is installed: recorded, not checked.
# A check whose setup fails before its judge runs (a unit that does not
# start, a slice that is not made, a step that stops early) is a FAIL with
# its reason, never a skip. The final tally counts the checks that reported
# against the planned ones (1a to 5c, 16 checks) and fails unless each
# reported PASS or FAIL exactly once.
# It removes everything it made (units, the slice, the user, the interface,
# sshd, the layout and the folders, the results folder apart) on exit and on
# a hangup, interrupt or terminate, and says what it could not remove.
#
# Exit status: 0 every planned check reported and passed, 1 a check failed
# or did not report, 2 usage or refused before anything was made. POSIX sh
# only.

export LC_ALL=C
unset CDPATH ENV BASH_ENV ROOT_PREFIX
set -fu
umask 077
NL='
'
ME=qualify.sh
# The test network: documentation addresses (192.0.2.0/24) on a dummy link.
ALLOW=192.0.2.10 OTHER=192.0.2.20 QPORT=22022 IFACE=ahq0
# The test release: the first counter of a fresh layout.
REL_COUNTER=1 REL_COMMIT=0123456789abcdef0123456789abcdef01234567 REL_ID=0001-0123456
MIN_SYSTEMD=257 SWITCH=/usr/local/sbin/ah-switch FETCH=/usr/local/sbin/ah-fetch
WORK=/var/lib/ah-qualify SSHD=/usr/bin/sshd NOLOGIN=/usr/bin/nologin
LAYOUT='/opt/authority-host /etc/authority-host /var/lib/authority-host /usr/local/sbin/ah-switch /usr/local/sbin/ah-fetch /var/lib/ah-fetch /run/ah-fetch'
TOOLS='systemd-run systemctl setsid setpriv ip ss useradd usermod userdel groupdel getent ssh-keygen sftp nft install mkfifo timeout head tail grep sed tr sort awk cut cat cp mkdir rm chmod readlink sha256sum tee date id sleep umount mountpoint stat'
# The helper's own values and paths, as in deploy/authority-host/share/ah-fetch
# (its R is empty and its tools are in /usr/bin on the host). The tests hold
# the unit this script makes from them to the helper's --self-test line.
R='' TOOL_DIR=/usr/bin EXPORT_USER=ah-releases
RUNDIR=/run/ah-fetch IN=/run/ah-fetch/in KEYF=/etc/authority-host/fetch/fetch-key KNOWN=/etc/authority-host/fetch/known_hosts
FETCH_MAX=536870912 FETCH_TIME=600 GATE_WAIT=60
# The checks a run reports, in order: the tally fails unless each of them
# reported PASS or FAIL exactly once.
PLANNED='1a 1b 1c 2a 2b 2c 2d 3a 3b 4a 4b 4c 4d 5a 5b 5c'
# shellcheck disable=SC2016
SFTP_OPTS='-F /dev/null -b "$CREDENTIALS_DIRECTORY/batch" -i "$CREDENTIALS_DIRECTORY/fetch-key" -o IdentitiesOnly=yes -o IdentityAgent=none -o BatchMode=yes -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$CREDENTIALS_DIRECTORY/known_hosts" -o ProxyCommand=none -o ProxyJump=none -o ControlMaster=no -o ControlPath=none -o ForwardAgent=no -o ForwardX11=no -o ClearAllForwardings=yes -o PermitLocalCommand=no'

say() { printf '%s\n' "$@"; }
die() { printf '%s: %s\n' "$ME" "$*" >&2; exit 2; }
usage() { printf '%s\n' "usage: $ME --run --bins DIR --src DIR [--results DIR]" "       $ME --dry [--bins DIR] [--src DIR] [--results DIR]" "       $ME --self-test" >&2; exit 2; }

MODE='' BINS='' SRC='' RESULTS=''
while [ $# -gt 0 ]; do
  case $1 in
    --run | --dry | --self-test) [ -z "$MODE" ] || usage; MODE=${1#--} ;;
    --bins | --src | --results)
      [ $# -ge 2 ] || usage
      case $1 in --bins) BINS=$2 ;; --src) SRC=$2 ;; *) RESULTS=$2 ;; esac
      shift ;;
    *) usage ;;
  esac
  shift
done
[ -n "$MODE" ] || usage
[ "$MODE" != self-test ] || [ -z "$BINS$SRC$RESULTS" ] || usage
DRY=1 RUNID=RUNID
if [ "$MODE" = run ]; then
  # Before anything else: a fixed PATH, and root.
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  [ "$(id -u)" = 0 ] || die "--run is the owner's, as root, on a throwaway machine (sudo sh qualify.sh --run ...); an agent runs only --dry or --self-test"
  DRY=0 RUNID=$(date -u +%Y%m%d%H%M%S)
  { [ -n "$BINS" ] && [ -n "$SRC" ]; } || usage
fi
BINS=${BINS:-BINS} SRC=${SRC:-SRC} RESULTS=${RESULTS:-/root/pull-qualification/$RUNID}
UPRE=ah-qualify-$RUNID SSHD_UNIT=ah-qualify-$RUNID-sshd
# No hyphen in the slice's name: a hyphen would make it a child slice.
SLICE=ahqualify$RUNID.slice
SLICE_FILE=/run/systemd/system/$SLICE
EXPORT_DIR=$WORK/export
LOG=/dev/null FAILS=0 CHECKS=0 REPORTED='' UNITS='' UPID='' UNAME='' UW='' MADE=0 GOT_SIG=0

# cmdline ARG...: one line of ARGs, each quoted as the helper's --self-test
# quotes it (and an empty one, or one with a character a shell would expand).
cmdline() {
  _s=''
  for _x; do case $_x in '' | *[\ \"\'\$\*\?\[\|\;\&\<\>\(\)]*) _s="$_s'$_x' " ;; *) _s="$_s$_x " ;; esac; done
  printf '%s' "${_s% }"
}
# indent TEXT: TEXT, each line indented, with builtins only.
indent() {
  _t=$1
  while [ -n "$_t" ]; do
    say "        ${_t%%"$NL"*}"
    case $_t in *"$NL"*) _t=${_t#*"$NL"} ;; *) _t='' ;; esac
  done
}

# probe and unit are the helper's own functions, copied: the unit's check of
# its sandbox, and the one systemd-run line of the fetch. unit takes a
# variant: helper is the helper's line itself; noip (no IPAddress lines),
# acct (IPAccounting=yes only), slice (under a parent slice with its own
# allow list) and rni (RestrictNetworkInterfaces=lo) are the negative
# controls, without the unit's own check, which a unit without filters
# fails; check runs the reach checks of step 4 in place of the gate.
probe() {
  _g=$TOOL_DIR/grep _s=$R/proc/self/status
  printf "%s -Eqx '%s:[[:space:]]+%s' %s || { echo 'ah-fetch probe: %s is not in force' >&2; exit 1; }; " "$_g" Seccomp 2 "$_s" Seccomp "$_g" NoNewPrivs 1 "$_s" NoNewPrivs "$_g" CapBnd 0+ "$_s" CapBnd "$_g" CapEff 0+ "$_s" CapEff
  printf "[ ! -e %s/proc/1 ] || { echo 'ah-fetch probe: PID 1 is visible' >&2; exit 1; }; " "$R"
  printf "%s -F /dev/null -o BatchMode=yes -o ConnectTimeout=3 -o ConnectionAttempts=1 -P 9 %s 2>&1 </dev/null | %s -Eqx 'ssh: connect to host %s port 9: (Operation not permitted|Connection timed out)[[:cntrl:]]{0,1}' || { echo 'ah-fetch probe: a connect to %s was not refused' >&2; exit 1; }; " "$TOOL_DIR/sftp" 127.0.0.1 "$_g" 127.0.0.1 127.0.0.1 "$TOOL_DIR/sftp" "'[::1]'" "$_g" ::1 ::1
}
# The reach checks of step 4: one connect to sshd's port on each address
# outside the allow rule, with no key; one line of each answer.
CHECK="for t in 127.0.0.1 '[::1]' $OTHER; do m=\$($TOOL_DIR/sftp -F /dev/null -o BatchMode=yes -o ConnectTimeout=5 -o ConnectionAttempts=1 -o StrictHostKeyChecking=yes -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile=/dev/null -P $QPORT \"\$t\" 2>&1 </dev/null | $TOOL_DIR/head -n 1); echo \"target \$t: \$m\"; done"
# unit show|print|run VARIANT UNIT ADDR HOST PORT WORK
unit() {
  _gate="_b=\$($TOOL_DIR/timeout $GATE_WAIT $TOOL_DIR/head -c 1) && [ \"\$_b\" = g ] || { echo 'ah-fetch gate: closed, sftp not started' >&2; exit 1; }; exec $TOOL_DIR/sftp $SFTP_OPTS \"\$@\" </dev/null"
  _m=$1 _v=$2 _a=$4 _h=$5 _p=$6 _w=$7
  set -- --wait --pipe --collect --quiet --expand-environment=no "--unit=$3"
  [ "$_v" != slice ] || set -- "$@" "--slice=$SLICE"
  set -- "$@" -p DynamicUser=yes -p KeyringMode=private -p PrivateTmp=disconnected -p PrivateIPC=yes -p PrivateDevices=yes \
    -p "InaccessiblePaths=-$R/dev/shm -$R/dev/mqueue -$R/dev/hugepages" -p ProtectSystem=strict -p ProtectHome=yes -p "ReadWritePaths=$IN" -p "BindPaths=$IN" \
    -p "TemporaryFileSystem=$R/run:ro $R/var:ro" -p "BindReadOnlyPaths=$R/run/systemd/userdb/io.systemd.DynamicUser" -p NoNewPrivileges=yes -p CapabilityBoundingSet= -p AmbientCapabilities= \
    -p RestrictNamespaces=yes -p RestrictSUIDSGID=yes -p LockPersonality=yes -p MemoryDenyWriteExecute=yes -p RestrictRealtime=yes -p SystemCallFilter=@system-service \
    -p "SystemCallFilter=~@keyring io_uring_setup io_uring_enter io_uring_register" -p SystemCallArchitectures=native -p SystemCallErrorNumber=EPERM -p ProtectKernelTunables=yes \
    -p ProtectKernelModules=yes -p ProtectKernelLogs=yes -p ProtectControlGroups=yes -p ProtectClock=yes -p ProtectHostname=yes -p ProtectProc=invisible -p ProcSubset=pid \
    -p MemoryMax=1G -p TasksMax=32 -p "LimitFSIZE=$FETCH_MAX" -p "RuntimeMaxSec=$FETCH_TIME" -p TimeoutStopSec=10
  case $_v in noip | acct) ;; *) set -- "$@" -p IPAddressDeny=any -p "IPAddressAllow=$_a" ;; esac
  set -- "$@" -p "RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX" -p "LoadCredential=fetch-key:$KEYF" -p "LoadCredential=known_hosts:$KNOWN" -p "LoadCredential=batch:$_w/batch"
  case $_v in helper | check) set -- "$@" -p "ExecStartPre=$TOOL_DIR/sh -c \"$(probe)\"" ;; esac
  case $_v in acct) set -- "$@" -p IPAccounting=yes ;; rni) set -- "$@" -p RestrictNetworkInterfaces=lo ;; esac
  if [ "$_v" = check ]; then
    set -- "$@" -- "$TOOL_DIR/sh" -c "$CHECK" ah-qualify-check
  else
    set -- "$@" -- "$TOOL_DIR/sh" -c "$_gate" ah-fetch-gate -o "Port=$_p" "$EXPORT_USER@$_h"
  fi
  case $_m in
    show) printf '%s <GATE-FIFO\n' "$(cmdline setsid -w systemd-run "$@")" ;;
    print) cmdline setsid -w systemd-run "$@" ;;
    *) setsid -w systemd-run "$@" ;;
  esac
}

sshd_config() {
  printf '%s\n' "ListenAddress $ALLOW:$QPORT" "ListenAddress $OTHER:$QPORT" "ListenAddress 127.0.0.1:$QPORT" "ListenAddress [::1]:$QPORT" \
    "HostKey $WORK/sshd/host_ed25519" "PidFile none" "LogLevel VERBOSE" "UsePAM no" "PermitRootLogin no" "PasswordAuthentication no" \
    "KbdInteractiveAuthentication no" "PubkeyAuthentication yes" "AuthenticationMethods publickey" "AllowUsers $EXPORT_USER" "AuthorizedKeysFile none" \
    "Subsystem sftp internal-sftp" "Match User $EXPORT_USER" "    AuthorizedKeysFile $WORK/sshd/$EXPORT_USER.keys" "    ChrootDirectory $EXPORT_DIR" \
    "    ForceCommand internal-sftp -R" "    AllowTcpForwarding no" "    AllowStreamLocalForwarding no" "    AllowAgentForwarding no" "    X11Forwarding no" \
    "    PermitTTY no" "    PermitTunnel no" "    PermitUserRC no"
}
fetch_conf() { printf '%s\n' "AI_HOST=$ALLOW" "AI_PORT=$QPORT" "EXPORT=/releases" "SIGN_KEY=$WORK/sign/owner_ed25519" "SIGNERS=/etc/authority-host/allowed_signers"; }
policy_json() { printf '%s\n' '{"min_mode": "signed", "allowed_signers": "/etc/authority-host/allowed_signers", "principal": "release-signer"}'; }
# build_rel FILE OUT SRC: the ah-release build of the test release, its
# output into FILE; with FILE -, its command line.
build_rel() {
  set -- "$1" "$BINS/ah-release" build --out "$2" --counter "$REL_COUNTER" --commit "$REL_COMMIT" --go-version qualification --built-on scratch-machine \
    --package-snapshot qualification-1 --bin "$BINS/ah-switch" --bin "$BINS/ah-noaicheck" --src "$3" --components static
  if [ "$1" = - ]; then shift; cmdline "$@"; else xo "$@"; fi
}

# The primitives. In a dry run each prints what it would do and does
# nothing; in a run each logs its command into RESULTS/commands.log.
# x CMD...: runs CMD with no input, its output into the log.
x() {
  if [ "$DRY" = 1 ]; then say "    run: $(cmdline "$@")"; return 0; fi
  say "run: $(cmdline "$@")" >>"$LOG"
  "$@" </dev/null >>"$LOG" 2>&1
  _rc=$?
  say "exit: $_rc" >>"$LOG"
  return "$_rc"
}
# xo FILE CMD...: the same, its output (both streams) into FILE.
xo() {
  _f=$1
  shift
  if [ "$DRY" = 1 ]; then say "    run: $(cmdline "$@") >$_f 2>&1"; return 0; fi
  say "run: $(cmdline "$@") >$_f" >>"$LOG"
  "$@" </dev/null >"$_f" 2>&1
  _rc=$?
  say "exit: $_rc" >>"$LOG"
  return "$_rc"
}
# xt CMD...: runs CMD at the owner's terminal (it asks him something).
xt() {
  if [ "$DRY" = 1 ]; then say "    run at your terminal: $(cmdline "$@")"; return 0; fi
  say "run at the terminal: $(cmdline "$@")" >>"$LOG"
  "$@"
  _rc=$?
  say "exit: $_rc" >>"$LOG"
  return "$_rc"
}
# wfile PATH MODE TEXT: writes TEXT and a newline into a new file PATH.
wfile() {
  if [ "$DRY" = 1 ]; then say "    write: $1 (mode $2):"; indent "$3"; return 0; fi
  say "write: $1 (mode $2)" >>"$LOG"
  { [ ! -e "$1" ] && printf '%s\n' "$3" >"$1" && chmod "$2" "$1"; } 2>>"$LOG"
}
# do_sh FILE TEXT CMD...: a pipeline of builtins and tools, shown as TEXT.
do_sh() {
  if [ "$DRY" = 1 ]; then say "    run: $2"; return 0; fi
  say "run: $2" >>"$LOG"
  _f=$1
  shift 2
  "$@" >"$_f" 2>>"$LOG"
}
# ssh, sftp and sshd end each line they log with a carriage return and a
# line feed, so every judge strips the carriage returns before it matches.
# has FILE ERE: FILE has a line matching ERE (never true in a dry run).
has() { [ "$DRY" = 0 ] && tr -d '\r' 2>/dev/null <"$1" | grep -Eq -- "$2"; }
# last_has FILE ERE: the last line of FILE matches ERE (never in a dry run).
last_has() { [ "$DRY" = 0 ] && tail -n 1 "$1" 2>/dev/null | tr -d '\r' | grep -Eq -- "$2"; }
# pubkey FILE: the type and key of an OpenSSH public key file.
pubkey() { if [ "$DRY" = 1 ]; then printf 'KEY-OF-%s' "$1"; else cut -d ' ' -f 1,2 "$1"; fi; }
step() { say "" "step $1: $2"; [ "$DRY" = 1 ] || say "" "step $1: $2" >>"$LOG"; }
# judge ID TITLE CRITERION EVIDENCE OK: PASS or FAIL, on the terminal and in
# summary.txt; in a dry run, the criterion.
judge() {
  if [ "$DRY" = 1 ]; then say "    check $1: $2" "      PASS when: $3" "      evidence: $4"; return 0; fi
  CHECKS=$((CHECKS + 1)) REPORTED="$REPORTED $1"
  if [ "$5" = yes ]; then _l="PASS $1: $2"; else _l="FAIL $1: $2 (PASS when: $3)"; FAILS=$((FAILS + 1)); fi
  say "$_l  [evidence: $4]"
  say "$_l  [evidence: $4]" >>"$RESULTS/summary.txt"
}
# unjudged ID REASON: a check whose setup failed before its judge ran is a
# FAIL with REASON, never a skip.
unjudged() { judge "$1" "not judged: $2" "its setup succeeds and its own judge runs" commands.log no; }
# unreported STEP: the planned checks of STEP (every one, with STEP empty)
# that have not reported, on one line. Builtins only.
unreported() {
  _o=''
  for _c in $PLANNED; do
    case $_c in "$1"*) case " $REPORTED " in *" $_c "*) ;; *) _o="$_o $_c" ;; esac ;; esac
  done
  printf '%s' "${_o# }"
}
# stopped STEP REASON: each check of STEP that has not reported is unjudged.
stopped() { for _s in $(unreported "$1"); do unjudged "$_s" "$2"; done; }
# tally: the run's verdict, one line or two; status 0 only when each planned
# check reported exactly once and none failed. Builtins only.
tally() {
  _n=0 _miss='' _dup='' _odd=''
  for _c in $PLANNED; do
    _n=$((_n + 1)) _k=0
    for _r in $REPORTED; do [ "$_r" != "$_c" ] || _k=$((_k + 1)); done
    case $_k in 0) _miss="$_miss $_c" ;; 1) ;; *) _dup="$_dup $_c" ;; esac
  done
  for _r in $REPORTED; do case " $PLANNED " in *" $_r "*) ;; *) _odd="$_odd $_r" ;; esac; done
  say "qualification: $((CHECKS - FAILS)) of $CHECKS checks passed, $_n planned"
  if [ "$CHECKS" != "$_n" ] || [ -n "$_miss$_dup$_odd" ]; then
    say "FAIL tally: each of the $_n planned checks must report PASS or FAIL once (not reported:${_miss:- none}; twice:${_dup:- none}; not planned:${_odd:- none})"
    return 1
  fi
  [ "$FAILS" = 0 ]
}
# baseline_ok STATUS: yes when the checker of 5a ended normally, with its
# clean status 0 or its findings status 1, and each HIT line of its output
# (on input) is of a kind the unfilled release's empty allowlists make; no
# otherwise. After any other status (an error, a crash, a signal) its output
# is not read. Builtins only.
baseline_ok() {
  case $1 in 0 | 1) ;; *) echo no; return 0 ;; esac
  while IFS= read -r _l || [ -n "$_l" ]; do
    case $_l in 'HIT unit '* | 'HIT policy '* | 'HIT port '* | 'HIT nft '* | 'HIT incomplete nft '*) ;; 'HIT '*) echo no; return 0 ;; esac
  done
  echo yes
}

# start_unit VARIANT NAME: the unit's folder with its batch, the gate's FIFO
# held open on descriptor 8 (only this script writes it), and the unit
# started in the background.
start_unit() {
  UNAME=$UPRE-$2 UW=$WORK/units/$2
  if [ "$DRY" = 1 ]; then
    say "    run: mkdir -m 0700 $UW; write $UW/batch: ls -1 /releases; mkfifo $UW/gate, held open by this script (the gate's byte comes only from it)"
    say "    run in the background: $(unit print "$1" "$UNAME" "$ALLOW" "$ALLOW" "$QPORT" "$UW") <$UW/gate >$UW/unit.out 2>&1"
    return 0
  fi
  { mkdir -m 0700 "$UW" && printf 'ls -1 /releases\n' >"$UW/batch" && mkfifo "$UW/gate"; } 2>>"$LOG" || return 1
  exec 8<>"$UW/gate"
  UNITS="$UNITS $UNAME"
  say "run in the background: $(unit print "$1" "$UNAME" "$ALLOW" "$ALLOW" "$QPORT" "$UW")" >>"$LOG"
  { unit run "$1" "$UNAME" "$ALLOW" "$ALLOW" "$QPORT" "$UW" <"$UW/gate" >"$UW/unit.out" 2>&1; echo "$?" >"$UW/unit.rc"; } 8>&- &
  UPID=$!
}
# PRE_OK is systemd's record of the unit's own check that exited 0, as the
# helper waits for it: systemd starts the gate only after it. The unit has no
# privileged step: one with + runs in the unit's mount namespace, where /var
# and /run are read-only and empty.
PRE_OK="^ExecStartPre=\\{ path=$TOOL_DIR/sh ; argv\\[\\]=.* ; ignore_errors=no ; start_time=\\[[^]]*] ; stop_time=\\[[^]]*] ; pid=[1-9][0-9]* ; code=exited ; status=0 \\}\$"
# wait_gate PROBE: waits until systemd's own record of the unit (systemctl
# show, into UW/show, kept as evidence by end_unit) says ActiveState=active
# and SubState=running and, with PROBE yes, holds one ExecStartPre record,
# the unit's own check, that is PRE_OK; a field missing or unknown, or a
# record that came with a failure of systemctl, is "not yet". Fails when the
# unit ended or after GATE_WAIT.
wait_gate() {
  if [ "$DRY" = 1 ]; then
    _w=''
    [ "$1" != yes ] || _w=" and one ExecStartPre= record, the unit's own check, ending code=exited ; status=0 }"
    say "    wait: until systemctl show -p ActiveState -p SubState -p ExecStartPre $UNAME.service >$UW/show prints ActiveState=active, SubState=running$_w; at most $GATE_WAIT s"
    return 0
  fi
  _i=0
  while :; do
    systemctl show -p ActiveState -p SubState -p ExecStartPre "$UNAME.service" >"$UW/show" 2>/dev/null &&
      has "$UW/show" '^ActiveState=active$' && has "$UW/show" '^SubState=running$' &&
      { [ "$1" != yes ] || { [ "$(grep -c '^ExecStartPre=' "$UW/show")" = 1 ] && has "$UW/show" "$PRE_OK"; }; } && return 0
    [ ! -s "$UW/unit.rc" ] && [ $((_i += 1)) -le $((GATE_WAIT * 2)) ] || return 1
    sleep 0.5
  done
}
# wait_end SECONDS: waits until the unit's systemd-run has returned.
wait_end() {
  if [ "$DRY" = 1 ]; then say "    wait: until the unit has ended (systemd-run returns); at most $1 s"; return 0; fi
  _i=0
  while [ ! -s "$UW/unit.rc" ] && [ $((_i += 1)) -le $(($1 * 2)) ]; do sleep 0.5; done
  [ -s "$UW/unit.rc" ]
}
# open_gate: sends the gate's one byte, then closes the FIFO.
open_gate() {
  if [ "$DRY" = 1 ]; then say "    run: send the gate's one byte g, then close the FIFO"; return 0; fi
  say "gate: one byte sent to $UNAME" >>"$LOG"
  (printf g >&8) 2>/dev/null
  exec 8>&-
}
# end_unit: closes the gate (its head reads end of file: the gate exits and
# sftp never starts), stops the unit when it is still there, waits for its
# job.
end_unit() {
  if [ "$DRY" = 1 ]; then say "    run: close the gate's FIFO (the gate reads end of file and exits; sftp never starts); systemctl stop $UNAME.service if it is still there"; return 0; fi
  exec 8>&-
  wait_end 15 || timeout 60 systemctl stop "$UNAME.service" >>"$LOG" 2>&1
  [ -z "$UPID" ] || wait "$UPID" 2>/dev/null
  UPID=''
  cp "$UW/unit.out" "$RESULTS/unit-${UNAME#"$UPRE"-}.out" 2>>"$LOG"
  [ ! -f "$UW/show" ] || cp "$UW/show" "$RESULTS/unit-${UNAME#"$UPRE"-}.show" 2>>"$LOG"
}
# wait_gone: waits up to 10 s until the unit is unloaded (collected).
wait_gone() {
  if [ "$DRY" = 1 ]; then say "    wait: until systemctl show -p LoadState --value $UNAME.service prints not-found; at most 10 s"; return 0; fi
  _i=0
  until unit_gone "$UNAME"; do [ $((_i += 1)) -le 20 ] || return 1; sleep 0.5; done
}
unit_gone() { [ "$(systemctl show -p LoadState --value "$1.service" 2>/dev/null)" = not-found ] && [ "$(systemctl is-active "$1.service" 2>/dev/null)" != active ]; }
# procs FILE: the processes of the unit's cgroup, one "PID COMM" a line.
procs() {
  if [ "$DRY" = 1 ]; then say "    run: systemctl show -p ControlGroup --value $UNAME.service; each PID of /sys/fs/cgroup/CGROUP/cgroup.procs with its /proc/PID/comm >$1"; return 0; fi
  _cg=$(systemctl show -p ControlGroup --value "$UNAME.service" 2>/dev/null)
  {
    say "ControlGroup: $_cg"
    while read -r _p; do printf '%s %s\n' "$_p" "$(cat "/proc/$_p/comm" 2>/dev/null)"; done <"/sys/fs/cgroup$_cg/cgroup.procs"
  } >"$1" 2>&1
}
# conns: the count of connections sshd logged so far, or the word unreadable
# when the log cannot be read (a log with no connection is 0, and valid).
conns() {
  if [ "$DRY" = 1 ]; then echo 0; return 0; fi
  _cl=$(tr -d '\r' 2>/dev/null <"$RESULTS/sshd.log") || { echo unreadable; return 0; }
  printf '%s\n' "$_cl" | grep -c 'Connection from' || :
}

# netproof FILE: the verb, as the helper runs it, on the current unit.
netproof() { xo "$1" "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW"; }

# need_ruleset: the machine holds an nftables ruleset, as an authority host
# does (the release pins its digest): an empty one stops step 5 at the
# baseline (input-empty: an input file holds no entry: nft). A listing that
# fails counts as none, whatever it printed first.
need_ruleset() {
  _nl=$(nft list ruleset 2>/dev/null) && printf '%s\n' "$_nl" | grep -q . ||
    die "nft list ruleset prints nothing or fails: load a default-deny ruleset first, as an authority host has one; see \"The scratch machine\" in qualification/pull-deploy/README.md"
}

preflight() {
  step 0 "preflight: refuse unless this is a fresh throwaway machine; nothing is made"
  if [ "$DRY" = 1 ]; then
    say "    refuses unless: root; a terminal on input and output; --bins with ah-switch, ah-noaicheck and ah-release, --src with" \
      "      share/ah-fetch and bootstrap/host-bootstrap.sh; systemctl --version $MIN_SYSTEMD or newer; cgroup2 at /sys/fs/cgroup; the tools" \
      "      $TOOLS," "      $SSHD and $NOLOGIN; an nftables ruleset that is not empty; nothing of $LAYOUT, $WORK, $RESULTS," \
      "      $SLICE_FILE or the user $EXPORT_USER there; no link $IFACE, no address $ALLOW or $OTHER, nothing listening on port $QPORT"
    say "    run: sh $SRC/share/ah-fetch --self-test, whose fetch line must be the helper line this script prints in --self-test"
    say "    asks you to type scratch: this machine is a throwaway one, and its authority-host layout is made and removed"
    return 0
  fi
  { [ -t 0 ] && [ -t 1 ]; } || die "--run needs a terminal on its input and output: you type the passphrase and the yes"
  for _p in "$BINS" "$SRC"; do printf '%s\n' "$_p" | grep -Eqx '(/[A-Za-z0-9_-][A-Za-z0-9._-]*)+' || die "--bins and --src take plain absolute paths"; done
  for _b in ah-switch ah-noaicheck ah-release; do { [ -f "$BINS/$_b" ] && [ -x "$BINS/$_b" ]; } || die "no program $BINS/$_b"; done
  for _f in share/ah-fetch bootstrap/host-bootstrap.sh share/ai-names.list share/forbidden-packages.list share/packages.allow share/ports.allow share/units.allow; do
    [ -f "$SRC/$_f" ] || die "no file $SRC/$_f: --src is a copy of deploy/authority-host"
  done
  for _t in $TOOLS; do command -v "$_t" >/dev/null 2>&1 || die "missing tool: $_t"; done
  for _t in "$NOLOGIN" "$(command -v sshd)"; do [ -x "$_t" ] || die "missing: $_t (sshd and nologin)"; done
  SSHD=$(command -v sshd)
  _sv=$(systemctl --version 2>/dev/null | head -n 1 | sed -n 's/^systemd \([0-9]\{1,6\}\)\( .*\)\{0,1\}$/\1/p')
  { [ -n "$_sv" ] && [ "$_sv" -ge "$MIN_SYSTEMD" ]; } || die "this needs systemd $MIN_SYSTEMD or newer, as the helper does"
  [ "$(stat -f -c %T /sys/fs/cgroup 2>/dev/null)" = cgroup2fs ] || die "/sys/fs/cgroup is not cgroup2"
  need_ruleset
  for _p in $LAYOUT "$WORK" "$RESULTS" "$SLICE_FILE"; do
    { [ ! -e "$_p" ] && [ ! -L "$_p" ]; } || die "$_p exists: this runs only on a fresh throwaway machine, never on the authority host"
  done
  ! getent passwd "$EXPORT_USER" >/dev/null 2>&1 || die "the user $EXPORT_USER exists"
  ! ip link show "$IFACE" >/dev/null 2>&1 || die "the link $IFACE exists"
  ! ip -o address show | grep -Eq " ($ALLOW|$OTHER)/" || die "$ALLOW or $OTHER is an address of this machine"
  [ -z "$(ss -H -ltn "sport = :$QPORT" 2>/dev/null)" ] || die "something listens on port $QPORT"
  _fl=$(sh "$SRC/share/ah-fetch" --self-test 2>/dev/null | sed -n 's/^fetch: //p')
  [ "$_fl" = "$(unit show helper ah-fetch-SUFFIX AI-HOST-ADDR AI-HOST-ADDR AI-PORT WORK)" ] ||
    die "the helper's unit line in $SRC/share/ah-fetch is not the one this script copies: use the qualify.sh of the same commit"
  say "This run makes, and on exit removes: the authority-host layout ($LAYOUT)," "$WORK, the user $EXPORT_USER, the link $IFACE ($ALLOW, $OTHER), an sshd on port $QPORT," \
    "the units $UPRE-* and the slice $SLICE. It keeps the evidence in $RESULTS."
  printf 'Type scratch if this machine is a throwaway one: '
  IFS= read -r _a || _a=''
  [ "$_a" = scratch ] || die "not confirmed: nothing was made"
}

setup() {
  step 0 "setup: the authority host's layout, the helper, the test export and its sshd"
  _sum=SHA256-OF-ah-switch
  [ "$DRY" = 1 ] || _sum=$(sha256sum <"$BINS/ah-switch" | cut -c 1-64)
  MADE=1
  x sh "$SRC/bootstrap/host-bootstrap.sh" --apply --switch-bin "$BINS/ah-switch" --switch-sha256 "$_sum" &&
    x install -m 0755 -o root -g root "$SRC/share/ah-fetch" "$FETCH" &&
    x mkdir -m 0755 "$WORK" "$WORK/sshd" "$EXPORT_DIR" "$EXPORT_DIR/releases" /etc/authority-host/fetch &&
    x mkdir -m 0700 "$WORK/units" "$WORK/sign" "$WORK/baseline" "$RUNDIR" "$IN" &&
    x useradd --system --no-create-home --home-dir / --shell "$NOLOGIN" --user-group "$EXPORT_USER" &&
    x usermod -p '*' "$EXPORT_USER" &&
    x ip link add "$IFACE" type dummy && x ip address add "$ALLOW/32" dev "$IFACE" && x ip address add "$OTHER/32" dev "$IFACE" && x ip link set "$IFACE" up &&
    x ssh-keygen -q -t ed25519 -N '' -C ah-pull -f "$KEYF" &&
    x ssh-keygen -q -t ed25519 -N '' -C ah-qualify-sshd -f "$WORK/sshd/host_ed25519" &&
    wfile "$KNOWN" 0644 "[$ALLOW]:$QPORT $(pubkey "$WORK/sshd/host_ed25519.pub")" &&
    wfile "$WORK/sshd/$EXPORT_USER.keys" 0644 "restrict $(pubkey "$KEYF.pub")" &&
    wfile "$EXPORT_DIR/releases/qualify-marker" 0644 "the pull qualification's marker: a listing that names it reached the export" &&
    wfile "$WORK/sshd/sshd_config" 0644 "$(sshd_config)" &&
    x "$SSHD" -t -f "$WORK/sshd/sshd_config" &&
    x systemd-run "--unit=$SSHD_UNIT" --collect --quiet -p Type=exec "$SSHD" -D -f "$WORK/sshd/sshd_config" -E "$RESULTS/sshd.log" || return 1
  if [ "$DRY" = 1 ]; then say "    wait: until ss -H -ltn lists $ALLOW:$QPORT; at most 10 s"; return 0; fi
  _i=0
  until ss -H -ltn 2>/dev/null | grep -q " $ALLOW:$QPORT "; do [ $((_i += 1)) -le 20 ] || return 1; sleep 0.5; done
}

step1() {
  step 1 "the bpf query layout: ah-switch netproof on a unit made with the helper's own properties"
  start_unit helper layout || return 1
  wait_gate yes
  _wr=$?
  netproof "$RESULTS/1a-netproof.txt"
  _r=$?
  _ok=no
  [ "$_wr" = 0 ] && [ "$_r" = 0 ] && has "$RESULTS/1a-netproof.txt" '^netproof ingress: flags [^ ]+ id [1-9]' && has "$RESULTS/1a-netproof.txt" '^netproof egress: flags [^ ]+ id [1-9]' && _ok=yes
  judge 1a "netproof proves both directions on the helper's unit" "systemd recorded the unit's own check (its one ExecStartPre) as exited with status 0 and the unit as active and running, its gate waiting; netproof exits 0 with at least one netproof ingress: and one netproof egress: line, each a cgroup_skb program (netproof refuses any other type)" "1a-netproof.txt, unit-layout.show" "$_ok"
  xo "$RESULTS/1b-netproof-nobody.txt" setpriv --reuid=nobody --regid=nobody --clear-groups "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW"
  _r=$?
  _ok=no
  [ "$_r" = 2 ] && has "$RESULTS/1b-netproof-nobody.txt" 'netproof runs only as root' && _ok=yes
  judge 1b "netproof as the nobody user is refused" "exit 2 and netproof runs only as root" "1b-netproof-nobody.txt" "$_ok"
  xo "$RESULTS/1c-netproof-nocaps.txt" setpriv --inh-caps=-all --bounding-set=-all "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW"
  _r=$?
  _ok=no
  [ "$_r" = 1 ] && has "$RESULTS/1c-netproof-nocaps.txt" '^netproof: REFUSED: .*EPERM' && _ok=yes
  judge 1c "netproof as root without a capability gets the kernel's EPERM" "exit 1 and a netproof: REFUSED: line naming EPERM (the query reached the kernel, which refused it)" "1c-netproof-nocaps.txt" "$_ok"
  step 6 "bpftool's view of the same cgroup, recorded beside 1a, not checked"
  if [ "$DRY" = 1 ]; then
    say "    run (when bpftool is installed): bpftool cgroup show /sys/fs/cgroup/CGROUP >$RESULTS/6-bpftool.txt 2>&1, CGROUP the unit's ControlGroup"
  elif command -v bpftool >/dev/null 2>&1; then
    xo "$RESULTS/6-bpftool.txt" bpftool cgroup show "/sys/fs/cgroup$(systemctl show -p ControlGroup --value "$UNAME.service" 2>/dev/null)"
    say "RECORDED 6: bpftool's view, beside 1a-netproof.txt  [evidence: 6-bpftool.txt]" | tee -a "$RESULTS/summary.txt"
  else
    say "bpftool is not installed: nothing recorded" >"$RESULTS/6-bpftool.txt"
    say "RECORDED 6: bpftool is not installed, nothing recorded" | tee -a "$RESULTS/summary.txt"
  fi
  end_unit
}

# control ID VARIANT WHAT REFUSAL: one negative control of step 2. A unit
# that does not start is the control's FAIL; the next control still runs.
control() {
  start_unit "$2" "$2" || { unjudged "$1" "$3: its unit could not start (see commands.log)"; return 0; }
  wait_gate no
  _wr=$?
  netproof "$RESULTS/$1-netproof.txt"
  _r=$?
  _ok=no
  [ "$_wr" = 0 ] && [ "$_r" = 1 ] && has "$RESULTS/$1-netproof.txt" "^netproof: REFUSED: $4" && _ok=yes
  judge "$1" "$3: netproof refuses" "the unit runs; netproof exits 1 with netproof: REFUSED: $4" "$1-netproof.txt" "$_ok"
  end_unit
}
step2() {
  step 2 "negative controls: units the proof must refuse"
  control 2a noip "a unit without IPAddress lines (IPAddressDeny is empty: netproof refuses it on its settings, before any kernel query)" 'IPAddressDeny is '
  control 2b acct "a unit with IPAccounting=yes only (its programs are accounting, not a filter)" 'IPAccounting is yes'
  if wfile "$SLICE_FILE" 0644 "[Slice]${NL}IPAddressAllow=$OTHER" && x systemctl daemon-reload; then
    control 2c slice "a unit under a parent slice with its own IPAddressAllow" "the parent slice $SLICE sets IPAddressAllow"
  else
    unjudged 2c "a unit under a parent slice with its own IPAddressAllow: the slice $SLICE could not be made (see commands.log)"
  fi
  control 2d rni "a unit with RestrictNetworkInterfaces=lo" 'RestrictNetworkInterfaces is '
}

step3() {
  step 3 "the gate: the helper's unit waits for its byte, and a gate that times out leaves no unit"
  start_unit helper gate || return 1
  wait_gate yes
  _wr=$?
  _c0=$(conns)
  [ "$DRY" = 1 ] || sleep 5
  procs "$RESULTS/3a-processes.txt"
  _c1=$(conns)
  _ok=no _ev='3a-processes.txt, unit-gate.show, sshd.log'
  # A count that is unreadable fails: two unreadable counts are not equal.
  [ "$_c0" != unreadable ] && [ "$_c1" != unreadable ] || _ev="$_ev (could not be read)"
  [ "$_wr" = 0 ] && has "$RESULTS/3a-processes.txt" '^[0-9]+ ' && ! has "$RESULTS/3a-processes.txt" '^[0-9]+ (sftp|ssh)$' && [ "$_c0" != unreadable ] && [ "$_c0" = "$_c1" ] && _ok=yes
  judge 3a "the gate waits: no sftp before the byte" "systemd recorded the unit's own check as exited with status 0 and the unit as active and running, its processes (5 s after that) include no sftp or ssh, and sshd logged no new connection" "$_ev" "$_ok"
  say "    (no byte is sent: the gate's own limit of $GATE_WAIT s runs out)"
  wait_end $((GATE_WAIT + 30))
  _we=$?
  wait_gone
  _wg=$?
  [ "$DRY" = 1 ] || cp "$UW/unit.out" "$RESULTS/3b-unit.out" 2>>"$LOG"
  xo "$RESULTS/3b-unit-after.txt" systemctl show -p LoadState -p ActiveState "$UNAME.service"
  _c2=$(conns)
  _ok=no _ev='3b-unit.out, 3b-unit-after.txt, sshd.log'
  [ "$_c0" != unreadable ] && [ "$_c2" != unreadable ] || _ev="$_ev (could not be read)"
  [ "$_we" = 0 ] && [ "$_wg" = 0 ] && has "$RESULTS/3b-unit.out" 'ah-fetch gate: closed, sftp not started' && [ "$_c0" != unreadable ] && [ "$_c2" = "$_c0" ] && _ok=yes
  judge 3b "a gate that times out leaves no unit behind" "systemd-run returned within $((GATE_WAIT + 30)) s, the unit is not-found (collected), its output says ah-fetch gate: closed, sftp not started, and sshd logged no connection" "$_ev" "$_ok"
  end_unit
}

step4() {
  step 4 "reach: from inside the helper's unit, only the allowed address answers"
  start_unit check reach || return 1
  wait_end 120
  [ "$DRY" = 1 ] || cp "$UW/unit.out" "$RESULTS/4-reach.out" 2>>"$LOG"
  _f=$RESULTS/4-reach.out _re="port $QPORT: (Operation not permitted|Connection timed out)\$"
  # A log that cannot be read fails 4a to 4c, as it does 3a and 3b: "! has" on
  # it would be true.
  _cs=$(conns)
  _ev='4-reach.out, sshd.log'
  [ "$_cs" != unreadable ] || _ev="$_ev (could not be read)"
  _ok=no
  has "$_f" "^target 127\\.0\\.0\\.1: ssh: connect to host 127\\.0\\.0\\.1 $_re" && [ "$_cs" != unreadable ] && ! has "$RESULTS/sshd.log" 'Connection from 127\.0\.0\.1 ' && _ok=yes
  judge 4a "loopback IPv4 is refused" "target 127.0.0.1: ssh: connect to host 127.0.0.1 port $QPORT: Operation not permitted (or timed out), while sshd listens there and logs no connection from it" "$_ev" "$_ok"
  _ok=no
  has "$_f" "^target \\[::1\\]: ssh: connect to host ::1 $_re" && [ "$_cs" != unreadable ] && ! has "$RESULTS/sshd.log" 'Connection from ::1 ' && _ok=yes
  judge 4b "loopback IPv6 is refused" "target [::1]: ssh: connect to host ::1 port $QPORT: Operation not permitted (or timed out)" "$_ev" "$_ok"
  _ok=no
  has "$_f" "^target $OTHER: ssh: connect to host $OTHER $_re" && [ "$_cs" != unreadable ] && ! has "$RESULTS/sshd.log" "Connection from $OTHER " && _ok=yes
  judge 4c "a second local address is refused" "target $OTHER: ssh: connect to host $OTHER port $QPORT: Operation not permitted (or timed out), while sshd listens there" "$_ev" "$_ok"
  end_unit
  start_unit helper allowed || return 1
  wait_gate yes
  _wr=$?
  netproof "$RESULTS/4d-netproof.txt"
  _r=$?
  if [ "$DRY" = 1 ] || { [ "$_wr" = 0 ] && [ "$_r" = 0 ]; }; then open_gate; fi
  wait_end 120
  [ "$DRY" = 1 ] || cp "$UW/unit.out" "$RESULTS/4d-sftp.out" 2>>"$LOG"
  _ok=no
  [ "$_wr" = 0 ] && [ "$_r" = 0 ] && [ "$DRY" = 0 ] && [ "$(cat "$UW/unit.rc")" = 0 ] && has "$RESULTS/4d-sftp.out" 'qualify-marker' &&
    has "$RESULTS/sshd.log" "Accepted publickey for $EXPORT_USER from $ALLOW " && _ok=yes
  judge 4d "the allowed address connects" "netproof passed and only then the byte was sent; the helper's sftp exits 0 and lists qualify-marker; sshd logged Accepted publickey for $EXPORT_USER from $ALLOW" "4d-netproof.txt, 4d-sftp.out, sshd.log" "$_ok"
  end_unit
}

step5() {
  step 5 "one full pull: build the test release, export it, and pull it with ah-fetch through a healthy switch"
  _s=$WORK/src _u=$WORK/unfilled/$REL_ID _b=$WORK/baseline
  x mkdir -m 0700 "$_s" "$_s/etc" "$_s/share" "$WORK/unfilled" "$WORK/build" "$WORK/build-second" || return 1
  for _l in ai-names.list forbidden-packages.list packages.allow ports.allow units.allow; do x cp "$SRC/share/$_l" "$_s/share/$_l" || return 1; done
  wfile "$_s/share/validators.list" 0600 "# The test release ships no file under etc/: nothing to validate." &&
    wfile "$_s/share/reload.list" 0600 "# The test release runs no service: nothing to reload." &&
    wfile "$_s/share/stop.list" 0600 "# Static: no decision service to stop." &&
    wfile "$_s/share/health.cmd" 0600 "true" || return 1
  say "    (the allowlists are filled from this machine's baseline, as the guide's Filling the allowlists says)"
  build_rel "$RESULTS/5a-build-unfilled.txt" "$WORK/unfilled" "$_s" || return 1
  xo "$RESULTS/5b-noaicheck-unfilled.txt" "$_u/bin/ah-noaicheck" --phase pre --require-policy
  _nr=$?
  # shellcheck disable=SC2016
  do_sh "$_b/units.txt" "sed -n 's/^HIT unit //p' $RESULTS/5b-noaicheck-unfilled.txt | sed 's|.*/||' | sort -u >$_b/units.txt" \
    sh -c 'sed -n "s/^HIT unit //p" "$1" | sed "s|.*/||" | sort -u' sh "$RESULTS/5b-noaicheck-unfilled.txt"
  # shellcheck disable=SC2016
  do_sh "$_b/ports.txt" "ss -H -ltn | awk '{n=split(\$4,a,\":\"); print a[n]}' | sort -un >$_b/ports.txt" \
    sh -c 'ss -H -ltn | awk '\''{n=split($4,a,":"); print a[n]}'\'' | sort -un'
  do_sh "$_b/nft.txt" "nft list ruleset >$_b/nft.txt" nft list ruleset
  _ok=no
  [ "$DRY" = 0 ] && [ "$(baseline_ok "$_nr" 2>/dev/null <"$RESULTS/5b-noaicheck-unfilled.txt")" = yes ] && _ok=yes
  judge 5a "the unfilled release's own check finds nothing on this machine but its baseline" "ah-noaicheck exits 0 (clean) or 1 (findings), never with an error, a crash or a signal, and every HIT line of 5b is of kind unit, policy, port or nft (the empty allowlists); any other is a finding on this machine to fix first" "5b-noaicheck-unfilled.txt, commands.log" "$_ok"
  [ "$_ok" = yes ] || [ "$DRY" = 1 ] || return 1
  xo "$RESULTS/5c-baseline.txt" "$BINS/ah-release" baseline --src "$_s" --units "$_b/units.txt" --ports "$_b/ports.txt" --nft "$_b/nft.txt" --out "$WORK/filled" --stamp qualification || return 1
  build_rel "$RESULTS/5d-build.txt" "$WORK/build" "$WORK/filled" || return 1
  # A first pull (no current) needs a matching second build. The same inputs
  # built again here stand in for the second builder: that proves the build
  # repeats, not that another machine agrees, which is enough for this run.
  build_rel "$RESULTS/5d-build-second.txt" "$WORK/build-second" "$WORK/filled" || return 1
  _d=SHA256-OF-THE-SECOND-BUILD
  [ "$DRY" = 1 ] || _d=$(sha256sum <"$WORK/build-second/$REL_ID.tar" | cut -c 1-64)
  xo "$RESULTS/5e-check.txt" "$BINS/ah-release" check --require-policy "$WORK/build/$REL_ID"
  _r=$?
  _ok=no
  [ "$_r" = 0 ] && has "$RESULTS/5e-check.txt" "^ok: release $REL_ID\$" && _ok=yes
  judge 5b "the test release passes its own check here, the no-AI check included" "ah-release check --require-policy prints ok: release $REL_ID" "5d-build.txt, 5e-check.txt" "$_ok"
  [ "$_ok" = yes ] || [ "$DRY" = 1 ] || return 1
  x install -m 0644 "$WORK/build/$REL_ID.tar" "$EXPORT_DIR/releases/$REL_ID.tar" || return 1
  say "" "    You now make the throwaway signing key: ssh-keygen asks for a new passphrase twice." \
    "    Type one you choose for this run only; ah-fetch asks for it once more when it signs."
  xt ssh-keygen -t ed25519 -C qualification-release-signer -f "$WORK/sign/owner_ed25519" || return 1
  wfile /etc/authority-host/allowed_signers 0644 "release-signer $(pubkey "$WORK/sign/owner_ed25519.pub")" &&
    wfile /etc/authority-host/switch-policy.json 0644 "$(policy_json)" &&
    wfile /etc/authority-host/fetch.conf 0644 "$(fetch_conf)" || return 1
  say "" "    Now ah-fetch pulls $REL_ID from $ALLOW port $QPORT. It asks you two things:" \
    "      Enter passphrase: the passphrase of the throwaway key you just made" \
    "      switch to $REL_ID now? type yes ...: yes" \
    "    It ends asking for the ack of ah-switch status: do not type it; the qualification ends here."
  [ "$DRY" = 1 ] || trap 'GOT_SIG=1' HUP INT TERM
  xt "$FETCH" --second-builder-digest "$_d" "$REL_ID"
  _r=$?
  [ "$DRY" = 1 ] || trap 'exit 130' HUP INT TERM
  [ "$GOT_SIG" = 0 ] || exit 130
  xo "$RESULTS/5-status.txt" "$SWITCH" status
  xo "$RESULTS/5-current.txt" readlink /opt/authority-host/current
  x cp /var/lib/ah-fetch/log "$RESULTS/5-ah-fetch.log"
  _ok=no
  [ "$_r" = 0 ] && has "$RESULTS/5-current.txt" "^releases/$REL_ID\$" && last_has "$RESULTS/5-ah-fetch.log" " $REL_ID [0-9a-f]{64} [^ ]+ switched\$" && _ok=yes
  judge 5c "one full pull ends in a healthy switch" "ah-fetch exits 0, current is releases/$REL_ID and ah-fetch's log ends with $REL_ID, the archive's SHA-256 and switched" "5-status.txt, 5-current.txt, 5-ah-fetch.log" "$_ok"
}

# cleanup removes what the run made, and says what it could not remove.
# shellcheck disable=SC2317,SC2329
cleanup() {
  _rc=$?
  trap '' HUP INT TERM
  [ "$MADE" = 1 ] || exit "$_rc"
  say "" "cleanup: removing what this run made"
  exec 8>&-
  # The units this run started, and any fetch unit of the helper left.
  _us=$(systemctl list-units --all --plain --no-legend "$UPRE-*.service" 'ah-fetch-*.service' 2>/dev/null | awk '{print $1}')
  for _u in $UNITS $SSHD_UNIT; do _us="$_us $_u.service"; done
  for _u in $_us; do timeout 60 systemctl stop "$_u" >>"$LOG" 2>&1; done
  [ -z "$UPID" ] || wait "$UPID" 2>/dev/null
  if [ -e "$SLICE_FILE" ]; then
    timeout 60 systemctl stop "$SLICE" >>"$LOG" 2>&1
    rm -f -- "$SLICE_FILE"
    systemctl daemon-reload >>"$LOG" 2>&1
  fi
  ! mountpoint -q "$IN" 2>/dev/null || umount "$IN" >>"$LOG" 2>&1
  ! getent passwd "$EXPORT_USER" >/dev/null 2>&1 || userdel "$EXPORT_USER" >>"$LOG" 2>&1
  ! getent group "$EXPORT_USER" >/dev/null 2>&1 || groupdel "$EXPORT_USER" >>"$LOG" 2>&1
  ! ip link show "$IFACE" >/dev/null 2>&1 || ip link del "$IFACE" >>"$LOG" 2>&1
  for _p in $LAYOUT "$WORK"; do rm -rf --one-file-system -- "$_p" >>"$LOG" 2>&1; done
  _left=''
  for _u in $_us; do unit_gone "${_u%.service}" || _left="$_left unit:$_u"; done
  for _p in $LAYOUT "$WORK" "$SLICE_FILE"; do { [ ! -e "$_p" ] && [ ! -L "$_p" ]; } || _left="$_left $_p"; done
  ! getent passwd "$EXPORT_USER" >/dev/null 2>&1 || _left="$_left user:$EXPORT_USER"
  ! ip link show "$IFACE" >/dev/null 2>&1 || _left="$_left link:$IFACE"
  if [ -n "$_left" ]; then
    say "cleanup: could not remove:$_left" | tee -a "$RESULTS/summary.txt"
    [ "$_rc" != 0 ] || _rc=1
  else
    say "cleanup: everything this run made is removed; the evidence stays in $RESULTS" | tee -a "$RESULTS/summary.txt"
  fi
  exit "$_rc"
}

if [ "$MODE" = self-test ]; then
  say "$ME --self-test: nothing was run, read or written" \
    "values: allow $ALLOW, other $OTHER, port $QPORT, link $IFACE, release $REL_ID (counter $REL_COUNTER, commit $REL_COMMIT), work $WORK, results $RESULTS" \
    "helper-unit: $(unit show helper ah-fetch-SUFFIX AI-HOST-ADDR AI-HOST-ADDR AI-PORT WORK)"
  for _v in helper noip acct slice rni check; do say "unit $_v: $(unit show "$_v" "$UPRE-NAME" "$ALLOW" "$ALLOW" "$QPORT" "$WORK/units/NAME")"; done
  UNAME=$UPRE-NAME
  say "netproof: $(cmdline "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW")" \
    "netproof-nobody: $(cmdline setpriv --reuid=nobody --regid=nobody --clear-groups "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW")" \
    "netproof-nocaps: $(cmdline setpriv --inh-caps=-all --bounding-set=-all "$SWITCH" netproof "$UNAME.service" --allow "$ALLOW")" \
    "fetch: $(cmdline "$FETCH" --second-builder-digest SHA256-OF-THE-SECOND-BUILD "$REL_ID")" "build: $(build_rel - "$WORK/build" "$WORK/filled")" "slice $SLICE_FILE: [Slice] IPAddressAllow=$OTHER"
  say "fetch.conf:"
  indent "$(fetch_conf)"
  say "switch-policy.json:"
  indent "$(policy_json)"
  say "sshd_config:"
  indent "$(sshd_config)"
  say "cleanup: the units $UPRE-* and $SSHD_UNIT, the slice, the user $EXPORT_USER, the link $IFACE, $LAYOUT and $WORK; never $RESULTS"
  # The run's own verdict functions on sample results: builtins only.
  # st_tally CASE FAILS ID...: the tally of a run that reported each ID.
  st_tally() {
    _sn=$1 _sf=$2
    shift 2
    REPORTED=" $*" CHECKS=$# FAILS=$_sf
    _st=$(tally)
    say "tally $_sn: exit $?: ${_st##*"$NL"}"
    REPORTED='' CHECKS=0 FAILS=0
  }
  _no2a=''
  for _c in $PLANNED; do [ "$_c" = 2a ] || _no2a="$_no2a $_c"; done
  _to4c='1a 1b 1c 2a 2b 2c 2d 3a 3b 4a 4b 4c'
  say "planned: $PLANNED"
  # shellcheck disable=SC2086
  { st_tally all-pass 0 $PLANNED; st_tally one-fail 1 $PLANNED; st_tally 2a-unreported 0 $_no2a; st_tally 2a-twice 0 $PLANNED 2a; st_tally 9z-for-2a 0 $_no2a 9z; }
  say "stopped 4 after 4c: unjudged $(REPORTED=" $_to4c" && unreported 4)" "stopped after 4c: unjudged $(REPORTED=" $_to4c" && unreported '')" \
    "stopped 2 without 2a: unjudged $(REPORTED=" $_no2a" && unreported 2)" \
    "baseline exit 0, no HIT: $(printf '%s\n' 'RUN complete' ok | baseline_ok 0)" \
    "baseline exit 1, HIT unit, policy, port, nft and incomplete nft: $(printf '%s\n' 'HIT unit sshd.service' 'HIT policy packages unset' 'HIT port tcp:0.0.0.0:22' 'HIT nft ruleset digest-differs' 'HIT incomplete nft listing-missing' 'FAILED 5 hit(s)' | baseline_ok 1)" \
    "baseline exit 1, HIT of another kind: $(printf '%s\n' 'HIT unit sshd.service' 'HIT binary /usr/local/bin/agent' 'FAILED 2 hit(s)' | baseline_ok 1)" \
    "baseline exit 2, an error: $(printf '%s\n' 'ah-noaicheck: cannot read the release' | baseline_ok 2)" \
    "baseline exit 2, HIT unit only: $(printf '%s\n' 'HIT unit sshd.service' | baseline_ok 2)" \
    "baseline exit 139, a crash, no HIT: $(printf '%s\n' 'RUN complete' | baseline_ok 139)"
  exit 0
fi

if [ "$DRY" = 1 ]; then
  say "$ME --dry: every step of --run with its command; nothing was run, read or written." \
    "Values only a run knows are names in capitals. --run is the owner's alone; an agent runs only --dry and --self-test."
fi
preflight
if [ "$DRY" = 0 ]; then
  trap cleanup EXIT
  trap 'exit 130' HUP INT TERM
  { { [ -d "${RESULTS%/*}" ] || mkdir -m 0700 "${RESULTS%/*}"; } && mkdir -m 0700 "$RESULTS"; } || die "cannot make $RESULTS"
  LOG=$RESULTS/commands.log
  : >"$LOG"
fi
# verdict: the tally, on the terminal and in summary.txt; exits 0 only when
# it passes.
verdict() {
  _t=$(tally)
  _tr=$?
  say "" "$_t" | tee -a "$RESULTS/summary.txt"
  [ "$_tr" = 0 ] || exit 1
  exit 0
}
if ! setup; then
  say "FAIL 0: the setup failed (see $RESULTS/commands.log)"
  [ "$DRY" = 1 ] || { say "FAIL 0: setup" >>"$RESULTS/summary.txt"; stopped '' "the setup failed (see commands.log)"; verdict; }
fi
step1 || stopped 1 "step 1 stopped before it: its unit could not start (see commands.log)"
step2 || stopped 2 "step 2 stopped before it (see commands.log)"
step3 || stopped 3 "step 3 stopped before it: its unit could not start (see commands.log)"
step4 || stopped 4 "step 4 stopped before it: a unit could not start (see commands.log)"
if [ "$FAILS" = 0 ]; then
  step5 || stopped 5 "step 5 stopped before it (see commands.log)"
else
  say "" "step 5 is not run: an earlier check failed"
  stopped 5 "step 5 is not run: steps 1 to 4 pass first"
fi
if [ "$DRY" = 1 ]; then
  step cleanup "on exit, and on a hangup, interrupt or terminate"
  say "    run: systemctl stop each unit $UPRE-*.service (the sshd's included) and any ah-fetch-*.service left; systemctl stop $SLICE; rm -f $SLICE_FILE; systemctl daemon-reload" \
    "    run: umount $IN when it is mounted; userdel $EXPORT_USER; groupdel $EXPORT_USER; ip link del $IFACE" \
    "    run: rm -rf --one-file-system each of $LAYOUT $WORK" \
    "    then says what it could not remove; $RESULTS stays"
  step tally "the verdict, on the terminal and in $RESULTS/summary.txt"
  say "    planned: $PLANNED" \
    "    PASS only when each planned check reported PASS exactly once; a check whose setup failed before its judge is a FAIL with its reason, and one that did not report at all fails the tally"
  exit 0
fi
verdict
