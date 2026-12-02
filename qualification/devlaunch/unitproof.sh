#!/bin/sh
# unitproof.sh: the dev launch unit proof. It proves, as root on the scratch
# machine, the system-manager and kernel behaviour the managed launch relies
# on and nobody has checked on a host: the go-file condition on a transient
# system unit, the fence, BindsTo=, the ptrace floor, a socket as the holder's
# standard input, and one rehearsal of the managed start's chain (pasta, the
# installed dev probe's pass-through step, bubblewrap) with stand-in programs
# at both ends. Every case is a fact the design marks "to verify" (N2 and N7
# of the design notes) and that the first dev start would otherwise find out.
#
#   unitproof.sh --run --holder-user NAME --workload-user NAME [--results DIR]
#   unitproof.sh --dry [--holder-user NAME] [--workload-user NAME] [--results DIR]
#   unitproof.sh --self-test [--tree DIR]
#
# Who runs what. --run is the lead's to run, as root, on the scratch machine
# only, never on the authority host or the AI host, and each run is logged to
# the drafts (never into the repository). Any other agent runs this script
# only with --dry or --self-test. --dry prints every step of --run with its
# exact command and starts nothing: it runs no program at all (not even id)
# and reads and writes no file; a value it cannot know is a name in capitals
# (HOLDER-USER, HOLDER-GROUP, WORKLOAD-USER, WORKLOAD-GROUP, WORKLOAD-UID,
# WORKLOAD-GID, RUNID, RUN, NONCE, PTS, DEV:INO, T-PID, PYTHON3-PATH,
# PASTA-PATH, BWRAP-PATH). --self-test refuses root, runs id -u and plain text
# tools only, runs every judgment of this script over samples it builds, and
# prints the planned cases, the unit names and every start call for the sample
# run id RUNID; it writes no file. With --tree DIR it judges only the
# production markers and the dev configuration folder under DIR.
#
# What starts, and where. Nothing outside the lead's --run on the scratch
# machine. There it starts only its own transient units, named
# ataniq-unitproof-RUNID-CASE-PART.service, in system.slice, never a name of
# the managed prefix or a slice of the layout, never through the launcher, and
# never a holder, daemon, home, launcher or desk. The one program of the
# managed path it runs is the installed dev probe in its pass-through mode, as
# the workload account, inside the rehearsal's own unit. It writes no unit
# file. It refuses a host with a production marker, a host without the dev
# configuration folder and a host where a managed unit is loaded: no managed
# lead runs while it runs.
#
# When to run. After the install kit's project phase (so the dev project
# accounts exist) and after the deploy (so the dev probe is installed). Use
# the dev holder and workload accounts of the first dev project (the holder
# and workload prefixes of the dev column of internal/hostlayout, with the
# project's number); else two locked throwaway system accounts the owner makes
# by hand. The two must differ by name, uid and primary group, neither may be
# root or the invoking user, and the holder must not be in the workload's
# primary group.
#
# Owner-only inputs of --run, not installed developer prerequisites: root, the
# scratch machine's systemd and its busctl, a python3 of 3.9 or newer under
# /usr (the helper program the run writes is its only program), pasta,
# bubblewrap, and the dev probe the deploy kit installed.
#
# The planned cases, in order; each prints one "case NAME pass DETAIL" or
# "case NAME fail REASON" line:
#   condition-accepted (N2 §3.5): a go-file that exists lets a transient system service start, once, as a transient unit
#   condition-failed-no-exec (N2 §3.5): a go-file that is missing means ExecStart never runs
#   late-job-condition (N2 §5.3): a start job processed after the fence fails its condition and never runs ExecStart
#   go-file-removed-running (N2 §3.5): removing the go-file does not touch a running unit
#   second-start-while-loaded (N2 §3.5): a second start of a loaded name is refused and runs nothing
#   bindsto-active-holder (N2 §3.5): a bound workload starts with its holder active and the holder never runs twice
#   bindsto-stopping-holder (N2 §3.5): a bound workload started while its holder stops never runs and the holder never runs twice
#   bindsto-gone-holder (N2 §3.5): a bound workload started after its holder is gone never runs and the holder never runs twice
#   bindsto-holder-ends-workload (N7 9): the workload stops with its holder
#   ptrace-floor (N7 5.3): the holder account cannot open a sibling's /proc/PID/mem under the Yama floor of 2 or 3
#   handoff-socket-stdin (N7 5.3): a socket as the holder's standard input carries a ready message one way and a handoff with a descriptor right the other
#   pty-workload-stdio (N7 2.7): the workload's descriptors 0 to 2 are the launcher's slave
#   gate-connect-opath (N7 2.5): the pass-through step connects the gate through an O_PATH pin from inside pasta's namespaces
#   gate-peer (N7 2.5): the holder sees the workload's credentials and cgroup for the gate connection
#   gate-hook-group (N7 2.5): the hook folder's group permission admits the workload to the socket
#   gate-eof (N7 2.5): the holder reads end of file on the gate once the inside closed its descriptors
#   pty-ctty-given-up (N7 2.7): the workload's main process gives up a terminal it had and the inside takes it with TIOCSCTTY
#   pty-relay (N7 2.7): bytes cross the master and the slave both ways
#   pty-hangup (N7 2.7): the inside gets a hangup when the holder closes the master
# Observations (printed as "observe NAME VALUE", never a failure): the
# system manager, kernel and tool versions, the sysctls that matter, the dev
# probe's hash, the drop-in paths, what the manager does for a failed
# condition and a second start, the modes of the descriptors, and whether
# OpenFile= delivers a file (N7 5.3's fallback).
#
# Output: the first line is "unitproof: run RUNID"; then "step", "observe"
# and "case" lines; the last is "unitproof: ok, 19 cases" or "unitproof:
# failed, F of 19 cases". The run fails unless each planned case reported
# pass or fail exactly once. The report and one evidence file per case go to
# the results folder (--results DIR, a new folder, default
# /root/devlaunch-unitproof/RUNID, kept). Nothing there is secret: the nonces
# and the handoff's 32 bytes are test bytes, and the 32 bytes are written
# nowhere. Everything else (units, folders, sockets) is stopped and removed on
# exit and on a hangup, interrupt or terminate.
#
# Exit status: 0 every planned case reported and passed; 1 a case failed or
# did not report (after the clean-up); 2 usage, or refused before any unit or
# file was made (refused: CODE DETAIL). POSIX sh only.

export LC_ALL=C
unset CDPATH ENV BASH_ENV
set -fu
umask 077
NL='
'
US=$(printf '\037')

# The names, from internal/hostlayout's dev column and the kit's own.
L_CONFIG=/etc/ataniq-devlaunch # hostlayout DevResidue
L_PROBE=/usr/lib/ataniq-devlaunch/ataniq-probe # hostlayout dev LibDir, ProbeExe
L_UNIT_PREFIX=ataniq-m2- # hostlayout dev UnitPrefix
K_PREFIX=ataniq-unitproof # kit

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

ME=unitproof.sh
TOOLS='busctl systemctl journalctl python3 pasta bwrap stat ls cat grep sed awk tr cut head tail mkdir rm cp chmod chown mktemp date sleep id getent od readlink sha256sum'
VERSIONED='pasta bwrap'
# The cases a run reports, in order: the tally fails unless each of them
# reported pass or fail exactly once.
PLANNED='condition-accepted condition-failed-no-exec late-job-condition go-file-removed-running second-start-while-loaded bindsto-active-holder bindsto-stopping-holder bindsto-gone-holder bindsto-holder-ends-workload ptrace-floor'

say() { printf '%s\n' "$@"; }
usage() {
  printf '%s\n' "usage: $ME --run --holder-user NAME --workload-user NAME [--results DIR]" "       $ME --dry [--holder-user NAME] [--workload-user NAME] [--results DIR]" "       $ME --self-test [--tree DIR]" >&2
  exit 2
}
# valid_user NAME: a lower-case account name of at most 32 characters.
valid_user() {
  case $1 in '' | [!a-z_]* | *[!a-z0-9_-]*) return 1 ;; esac
  [ "${#1}" -le 32 ]
}
# valid_abs PATH: an absolute, clean path of plain characters, not "/".
valid_abs() {
  case $1 in /*) ;; *) return 1 ;; esac
  case $1 in / | *//* | */ | */./* | */../* | */. | */.. | *[!A-Za-z0-9_./-]*) return 1 ;; esac
}

MODE='' HU='' WU='' RESULTS='' TREE=''
S_RUN='' S_RUNID='' S_HU='' S_WU='' S_NONCE=''
if [ "${1:-}" = --rehearse-step ]; then
  # The internal step: five positional words and no option.
  [ $# -eq 6 ] || usage
  shift
  for _a in "$@"; do case $_a in -* | '') usage ;; esac; done
  MODE=rehearse-step S_RUN=$1 S_RUNID=$2 S_HU=$3 S_WU=$4 S_NONCE=$5
else
  while [ $# -gt 0 ]; do
    case $1 in
      --run | --dry | --self-test) [ -z "$MODE" ] || usage; MODE=${1#--} ;;
      --holder-user | --workload-user | --results | --tree)
        [ $# -ge 2 ] && [ -n "$2" ] || usage
        case $1 in
          --holder-user) [ -z "$HU" ] || usage; HU=$2 ;;
          --workload-user) [ -z "$WU" ] || usage; WU=$2 ;;
          --results) [ -z "$RESULTS" ] || usage; RESULTS=$2 ;;
          *) [ -z "$TREE" ] || usage; TREE=$2 ;;
        esac
        shift ;;
      *) usage ;;
    esac
    shift
  done
  [ -n "$MODE" ] || usage
  case $MODE in
    self-test) [ -z "$HU$WU$RESULTS" ] || usage ;;
    run) [ -n "$HU" ] && [ -n "$WU" ] || usage; [ -z "$TREE" ] || usage ;;
    dry) [ -z "$TREE" ] || usage ;;
  esac
  [ -z "$HU" ] || valid_user "$HU" || usage
  [ -z "$WU" ] || valid_user "$WU" || usage
  [ -z "$HU" ] || [ "$HU" != "$WU" ] || usage
  [ -z "$RESULTS" ] || valid_abs "$RESULTS" || usage
fi
# --- the arguments are parsed; nothing has run ---

# refuse CODE DETAIL...: nothing was made yet.
refuse() { say "refused: $*"; exit 2; }

# cmdline ARG...: one line of ARGs, each quoted as qualify.sh quotes it (and
# an empty one, or one with a character a shell would expand).
cmdline() {
  _s=''
  for _x; do case $_x in '' | *[\ \"\'\$\*\?\[\|\;\&\<\>\(\)]*) _s="$_s'$_x' " ;; *) _s="$_s$_x " ;; esac; done
  printf '%s' "${_s% }"
}

# --- the production markers, as deploy-root.sh judges them ---

ROOT=''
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

# check_host: refuses (exit 2) a root with any production marker, or without
# the dev configuration folder.
check_host() {
  for _m in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    if marker_hit "${_m%%:*}" "${_m#*:}"; then refuse production-host "${_m#*:}"; fi
  done
  [ -d "$ROOT$L_CONFIG" ] || refuse no-dev-config "$L_CONFIG"
}

# --- the judgments: pure functions over text, run by --run and --self-test ---

# judge_accounts HNAME WNAME HPW WPW GRP INVOKER: HPW and WPW are the getent
# passwd lines of the accounts (empty when one is missing), GRP the getent group
# line of the workload's primary group, INVOKER the invoking user's uid or
# empty. Prints ok, or the first offending "NAME DETAIL".
judge_accounts() {
  _hn=$1 _wn=$2 _hl=$3 _wl=$4 _gl=$5 _iv=$6
  [ -n "$_hl" ] || { say "$_hn missing"; return 0; }
  [ -n "$_wl" ] || { say "$_wn missing"; return 0; }
  _hu=$(printf '%s\n' "$_hl" | cut -d: -f3) _hg=$(printf '%s\n' "$_hl" | cut -d: -f4)
  _wu=$(printf '%s\n' "$_wl" | cut -d: -f3) _wg=$(printf '%s\n' "$_wl" | cut -d: -f4)
  case $_hu:$_hg:$_wu:$_wg in *[!0-9:]* | :* | *::* | *:) say "$_hn malformed"; return 0 ;; esac
  [ "$_hu" != 0 ] || { say "$_hn uid-0"; return 0; }
  [ "$_wu" != 0 ] || { say "$_wn uid-0"; return 0; }
  [ "$_hn" != "$_wn" ] || { say "$_wn same-name"; return 0; }
  [ "$_hu" != "$_wu" ] || { say "$_wn same-uid"; return 0; }
  [ -z "$_iv" ] || [ "$_hu" != "$_iv" ] || { say "$_hn invoker"; return 0; }
  [ -z "$_iv" ] || [ "$_wu" != "$_iv" ] || { say "$_wn invoker"; return 0; }
  [ "$_hg" != "$_wg" ] || { say "$_wn same-group"; return 0; }
  case ",$(printf '%s\n' "$_gl" | cut -d: -f4)," in *",$_hn,"*) say "$_hn in-workload-group"; return 0 ;; esac
  say ok
}

# judge_units TEXT: the lines systemctl list-units printed for a prefix: ok
# when there are none, else loaded.
judge_units() {
  case $1 in *[![:space:]]*) say loaded ;; *) say ok ;; esac
}

# judge_tally PLANNED REPORTED: REPORTED is words NAME:VERDICT. Prints the
# run's last line; status 0 only when each planned case reported pass or fail
# exactly once, none failed and nothing else reported.
judge_tally() {
  _n=0 _f=0
  for _c in $1; do
    _n=$((_n + 1)) _k=0 _v=''
    for _r in $2; do
      if [ "${_r%%:*}" = "$_c" ]; then _k=$((_k + 1)) _v=${_r#*:}; fi
    done
    case $_k:$_v in 1:pass) ;; *) _f=$((_f + 1)) ;; esac
  done
  for _r in $2; do
    case " $1 " in *" ${_r%%:*} "*) ;; *) _f=$((_f + 1)) ;; esac
  done
  if [ "$_f" = 0 ]; then say "unitproof: ok, $_n cases"; return 0; fi
  say "unitproof: failed, $_f of $_n cases"
  return 1
}

# unit_name RUNID CASE PART: the name of one proof unit.
unit_name() { printf '%s-%s-%s-%s.service' "$K_PREFIX" "$1" "$2" "$3"; }
# valid_unit_name NAME RUNID: a proof unit's name, never of the managed
# prefix.
valid_unit_name() {
  case $1 in "$K_PREFIX-$2-"?*.service) ;; *) return 1 ;; esac
  case $1 in "$L_UNIT_PREFIX"* | *[!A-Za-z0-9.-]*) return 1 ;; esac
}

# ttynr_of N: the tty_nr field of /proc/PID/stat for /dev/pts/N: the major
# 136 plus N/256, the minor N mod 256, as major * 256 + minor.
ttynr_of() { printf '%s' $(((136 + $1 / 256) * 256 + $1 % 256)); }
# pts_of_ttynr T: the pts number of a tty_nr, none for 0, other for a
# terminal that is not a pts.
pts_of_ttynr() {
  case $1 in '' | *[!0-9]*) say other; return 0 ;; esac
  [ "$1" -gt 0 ] || { say none; return 0; }
  _mj=$(($1 / 256)) _mn=$(($1 % 256))
  if [ "$_mj" -ge 136 ] && [ "$_mj" -le 143 ]; then say "$(((_mj - 136) * 256 + _mn))"; else say other; fi
}

# --- the self-test ---

ST_N=0 ST_FAIL=0
# st NAME WANT GOT: ok NAME when GOT starts with WANT, else FAIL NAME.
st() {
  ST_N=$((ST_N + 1))
  case $3 in
    "$2"*) say "ok $1" ;;
    *) say "FAIL $1 (want: $2; got: $3)"; ST_FAIL=$((ST_FAIL + 1)) ;;
  esac
}

selftest_judgments() {
  # The tally.
  _p='aa bb cc'
  st tally-all-pass 'unitproof: ok, 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass cc:pass')"
  st tally-missing-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass')"
  st tally-duplicate-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass bb:pass cc:pass')"
  st tally-skip-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:skip cc:pass')"
  st tally-unknown-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass cc:pass dd:pass')"
  # The accounts.
  _hp='holder-user:x:990:990::/:/usr/sbin/nologin' _wp='workload-user:x:991:991::/:/usr/sbin/nologin' _wgr='workload-group:x:991:'
  st accounts-ok ok "$(judge_accounts holder-user workload-user "$_hp" "$_wp" "$_wgr" 1000)"
  st accounts-root-refused 'holder-user uid-0' "$(judge_accounts holder-user workload-user 'holder-user:x:0:990::/:/bin/sh' "$_wp" "$_wgr" 1000)"
  st accounts-same-name-refused 'workload-user same-name' "$(judge_accounts workload-user workload-user "$_hp" "$_wp" "$_wgr" 1000)"
  st accounts-same-uid-refused 'workload-user same-uid' "$(judge_accounts holder-user workload-user "$_hp" 'workload-user:x:990:991::/:/bin/sh' "$_wgr" 1000)"
  st accounts-missing-refused 'workload-user missing' "$(judge_accounts holder-user workload-user "$_hp" '' "$_wgr" 1000)"
  st accounts-invoker-refused 'workload-user invoker' "$(judge_accounts holder-user workload-user "$_hp" "$_wp" "$_wgr" 991)"
  st accounts-holder-in-workload-group-refused 'holder-user in-workload-group' "$(judge_accounts holder-user workload-user "$_hp" "$_wp" 'workload-group:x:991:holder-user,other' 1000)"
  st accounts-same-primary-group-refused 'workload-user same-group' "$(judge_accounts holder-user workload-user "$_hp" 'workload-user:x:991:990::/:/bin/sh' "$_wgr" 1000)"
  # The units a managed prefix names.
  st managed-units-loaded-refused loaded "$(judge_units 'ataniq-m2-sample.service loaded active running sample')"
  st managed-units-none-ok ok "$(judge_units '')"
  # The terminal numbers.
  st ttynr-decodes-pts 'ok 34823 7 35116 300' "ok $(ttynr_of 7) $(pts_of_ttynr 34823) $(ttynr_of 300) $(pts_of_ttynr 35116)"
  st ttynr-zero-none 'none other' "$(pts_of_ttynr 0) $(pts_of_ttynr 1088)"
  # The unit names.
  _n=$(unit_name RUNID some-case main)
  st unit-name-form 'ataniq-unitproof-RUNID-some-case-main.service yes' "$_n $(valid_unit_name "$_n" RUNID && echo yes || echo no)"
  st unit-name-not-managed-prefix 'no no' "$(valid_unit_name "${L_UNIT_PREFIX}x.service" RUNID && echo yes || echo no) $(valid_unit_name "$K_PREFIX-RUNID-x.service" OTHER && echo yes || echo no)"
}

do_selftest() {
  [ "$(id -u)" != 0 ] || refuse self-test-as-root "--self-test runs unprivileged: run it as an ordinary user, never as root"
  if [ -n "$TREE" ]; then
    ROOT=$TREE
    check_host
    say "tree: ok"
    return 0
  fi
  say "planned: $PLANNED"
  selftest_judgments
  if [ "$ST_FAIL" != 0 ]; then say "self-test: FAILED $ST_FAIL of $ST_N cases"; return 1; fi
  say "self-test: ok, $ST_N cases"
}

do_dry() {
  say "unitproof: dry run RUNID: nothing is started, no program runs and no file is read or written"
  say "planned: $PLANNED"
}

do_run() {
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  [ "$(id -u)" = 0 ] || refuse not-root "--run is the lead's to run, as root, on the scratch machine only; any other agent runs only --dry or --self-test"
  refuse not-ready "this run has no steps yet"
}

do_step() {
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  [ "$(id -u)" = 0 ] || refuse rehearse-step "not root"
  refuse rehearse-step "no steps yet"
}

case $MODE in
  dry) do_dry ;;
  self-test) do_selftest ;;
  run) do_run ;;
  rehearse-step) do_step ;;
esac
