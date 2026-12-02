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
# The waits and lives, in seconds. A wait checks first, then polls with
# sleep 1 up to its bound; a timeout is the case's fail.
WAIT_MAX=20 LIFE=60 BLOCK_SECONDS=10 HOLDER_LIFE=8
LATE_MAX=$((BLOCK_SECONDS + WAIT_MAX)) HOLDER_END_MAX=$((HOLDER_LIFE + WAIT_MAX))
SHOWPROPS=LoadState,ActiveState,SubState,Result,ConditionResult,InvocationID,Transient,FragmentPath,SourcePath,DropInPaths,MainPID,ControlGroup
# The values of a run. --dry and --self-test print the names in capitals.
DRY=1 RUNID=RUNID RUN=RUN LOG=/dev/null
HG=HOLDER-GROUP WG=WORKLOAD-GROUP WUID=WORKLOAD-UID WGID=WORKLOAD-GID
LASTLOADED=''
START_RC=0 START_OUT='' SHOW='' JOBS='' WHY='' REPORTED='' FAILS=0 SIG_RC=2 HUID=HOLDER-UID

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

# --- the readings: pure functions over the text of a show or a jobs list ---

# field KEY: the value of KEY= in the text SHOW.
field() { printf '%s\n' "$SHOW" | sed -n "s/^$1=//p" | head -n 1; }
# count_marks UNIT: the number of lines "ran UNIT PID" on standard input: the
# number of times the unit's text ran.
count_marks() { awk -v u="ran $1" 'index($0, u " ") == 1 { n++ } END { print n + 0 }'; }
# judge_jobs UNIT: the state of UNIT's start job in the text JOBS (lines of
# "ID UNIT TYPE STATE"): none, waiting, running or another state.
judge_jobs() { printf '%s\n' "$JOBS" | awk -v u="$1" '$2 == u && $3 == "start" { s = $4 } END { print (s == "" ? "none" : s) }'; }
# judge_gone: yes when the show in SHOW is of a unit that is not loaded, or
# loaded and not running (inactive or failed).
judge_gone() {
  _gl=$(field LoadState) _ga=$(field ActiveState)
  case $_gl:$_ga in not-found:* | *:inactive | *:failed) say yes ;; *) say no ;; esac
}
# judge_show UNIT: the show of a unit that started: loaded, active,
# transient, with no fragment or source of its own (a transient unit's own
# file is allowed) and its go-file condition met. pass DETAIL or fail REASON.
judge_show() {
  _t=$(field Transient) _fp=$(field FragmentPath) _sp=$(field SourcePath) _cr=$(field ConditionResult) _lo=$(field LoadState) _as=$(field ActiveState)
  [ "$_lo" = loaded ] || { say "fail load-state-$_lo"; return 0; }
  [ "$_as" = active ] || { say "fail not-active-$_as"; return 0; }
  [ "$_t" = yes ] || { say "fail not-transient"; return 0; }
  case $_fp in '' | */transient/"$1") ;; *) say "fail fragment-path"; return 0 ;; esac
  [ -z "$_sp" ] || { say "fail source-path"; return 0; }
  [ "$_cr" = yes ] || { say "fail condition-result-$_cr"; return 0; }
  say "pass transient"
}
# judge_accepted UNIT START_RC MARKS: condition-accepted.
judge_accepted() {
  [ "$2" = 0 ] || { say "fail refused"; return 0; }
  [ "$3" = 1 ] || { say "fail marks-$3"; return 0; }
  judge_show "$1"
}
# judge_not_run START_RC MARKS ACTIVESTATE: a unit whose condition was not met
# ran nothing and is not active.
judge_not_run() {
  [ "$1" = 0 ] || { say "fail refused"; return 0; }
  [ "$2" = 0 ] || { say "fail ran-$2"; return 0; }
  [ "$3" != active ] || { say "fail active"; return 0; }
  say "pass not-run"
}
# judge_survives MARKS: the show in SHOW is of a unit whose go-file went away
# while it ran: still loaded and active, run once.
judge_survives() {
  [ "$(field LoadState)" = loaded ] || { say "fail not-loaded"; return 0; }
  [ "$(field ActiveState)" = active ] || { say "fail not-active"; return 0; }
  [ "$1" = 1 ] || { say "fail marks-$1"; return 0; }
  say "pass survived"
}
# judge_second START_RC MARKS: a second start of a loaded name is refused and
# runs nothing.
judge_second() {
  [ "$1" != 0 ] || { say "fail accepted"; return 0; }
  [ "$2" = 1 ] || { say "fail marks-$2"; return 0; }
  say "pass refused"
}
# judge_bound_active WORKLOAD_STATE HOLDER_MARKS: a workload bound to an
# active holder is active and the holder ran once.
judge_bound_active() {
  [ "$1" = active ] || { say "fail workload-$1"; return 0; }
  [ "$2" = 1 ] || { say "fail holder-marks-$2"; return 0; }
  say "pass bound-active"
}
# judge_bound_not_run HOLDER_MARKS WORKLOAD_MARKS WORKLOAD_STATE HOLDER_STATE:
# a workload bound to a stopping or gone holder never runs, and the holder
# never runs twice.
judge_bound_not_run() {
  [ "$1" = 1 ] || { say "fail holder-marks-$1"; return 0; }
  [ "$2" = 0 ] || { say "fail workload-ran-$2"; return 0; }
  [ "$3" != active ] || { say "fail workload-active"; return 0; }
  [ "$4" != active ] || { say "fail holder-active"; return 0; }
  say "pass bound-not-run"
}
# judge_holder_end WAS_ACTIVE NOW_STATE HOLDER_MARKS WORKLOAD_MARKS: the
# workload was active, stopped with its holder, and each ran once.
judge_holder_end() {
  [ "$1" = yes ] || { say "fail workload-never-active"; return 0; }
  [ "$2" != active ] || { say "fail workload-survived"; return 0; }
  [ "$3" = 1 ] && [ "$4" = 1 ] || { say "fail ran-twice"; return 0; }
  say "pass holder-ended-workload"
}
# judge_ptrace ROOT_VALUE FACTS: root's value of the Yama floor is 2 or 3, the
# holder-account unit read the same, and its open of a sibling's memory was
# refused.
judge_ptrace() {
  case $1 in
    2 | 3) ;;
    '' | *[!0-9]*) say "fail unreadable"; return 0 ;;
    *) say "fail floor-$1"; return 0 ;;
  esac
  _pf=$(printf '%s\n' "$2" | awk '$1 == "floor" { print $2; exit }')
  case $_pf in
    "$1") ;;
    '' | *[!0-9]*) say "fail unreadable"; return 0 ;;
    *) say "fail floor-$_pf"; return 0 ;;
  esac
  case $2 in
    *attach-opened*) say "fail opened" ;;
    *attach-refused*) say "pass floor-$1" ;;
    *) say "fail unreadable" ;;
  esac
}

# --- the output and the primitives; in a dry run each prints and does nothing ---

# rep LINE: a line of the report: on the terminal and in the results folder.
rep() {
  say "$1"
  if [ "$DRY" = 0 ] && [ -n "$RESULTS" ]; then say "$1" >>"$RESULTS/report.txt"; fi
  return 0
}
# evid CASE TEXT: text into the case's evidence file.
evid() {
  if [ "$DRY" = 0 ] && [ -n "$RESULTS" ]; then printf '%s\n' "$2" >>"$RESULTS/$1.txt"; fi
  return 0
}
step() {
  WHY=''
  [ "$DRY" = 0 ] || say ""
  rep "step $1: $2"
}
# bad REASON: the case fails with the first reason given.
bad() { [ -n "$WHY" ] || WHY=$1; }
# snip TEXT: at most 200 printable bytes of TEXT.
snip() { printf '%s' "$1" | tr -c '[:print:]' '?' | head -c 200; }
# x CMD...: runs CMD with no input and its output into the log.
x() {
  if [ "$DRY" = 1 ]; then say "    run: $(cmdline "$@")"; return 0; fi
  "$@" </dev/null >>"$LOG" 2>&1
}
# await DESC MAX CMD...: checks first, then polls with sleep 1, at most MAX
# times; returns 1 when CMD never held.
await() {
  if [ "$DRY" = 1 ]; then say "    wait: $1; at most $2 s"; return 0; fi
  _wn=$2
  shift 2
  while :; do
    "$@" && return 0
    [ "$_wn" -gt 0 ] || return 1
    _wn=$((_wn - 1))
    sleep 1
  done
}
# expect REASON DESC CMD...: the case fails with REASON unless CMD holds.
expect() {
  if [ "$DRY" = 1 ]; then say "    check: $2"; return 0; fi
  _er=$1
  shift 2
  "$@" || bad "$_er"
}
# obs_val NAME PLACEHOLDER CMD...: observe NAME with the output of CMD.
obs_val() {
  if [ "$DRY" = 1 ]; then say "    observe $1 $2"; return 0; fi
  _on=$1
  shift 2
  _ov=$("$@")
  rep "observe $_on $_ov"
}
# finish CASE CRITERION CMD...: the case's verdict: a reason already given
# fails it; else CMD (a judgment) prints "pass DETAIL" or "fail REASON".
finish() {
  _fc=$1 _fcr=$2
  if [ "$DRY" = 1 ]; then say "    judge $_fc: $_fcr"; WHY=''; return 0; fi
  shift 2
  if [ -n "$WHY" ]; then _fv="fail $WHY"; else _fv=$("$@"); fi
  WHY=''
  case $_fv in
    pass | pass\ *) _fo=pass _fd=${_fv#pass} ;;
    fail\ *) _fo=fail _fd=${_fv#fail} ;;
    *) _fo=fail _fd=" no-verdict" ;;
  esac
  REPORTED="$REPORTED $_fc:$_fo"
  [ "$_fo" = pass ] || FAILS=$((FAILS + 1))
  rep "case $_fc $_fo${_fd:+ ${_fd# }}"
  evid "$_fc" "verdict: $_fo${_fd:+ ${_fd# }} (criterion: $_fcr)"
}

# unit_show UNIT, unit_jobs UNIT: the manager's answer into SHOW, JOBS.
unit_show() {
  SHOW=$(systemctl show --property="$SHOWPROPS" -- "$1" 2>&1)
  case $SHOW in *LoadState=loaded*) LASTLOADED=$SHOW ;; esac
}
unit_jobs() { JOBS=$(systemctl list-jobs --no-legend --plain -- "$1" 2>&1); }
# snap CASE UNIT: SHOW and the evidence.
snap() {
  if [ "$DRY" = 1 ]; then say "    run: $(cmdline systemctl show --property="$SHOWPROPS" -- "$2")"; return 0; fi
  unit_show "$2"
  evid "$1" "$SHOW"
}
# The predicates of the waits.
is_state() { unit_show "$1"; [ "$(field ActiveState)" = "$2" ]; }
is_off() { unit_show "$1"; [ "$(judge_gone)" = yes ]; }
# pair_off UNIT OTHER: UNIT is off; OTHER's show is read first, so its last
# loaded answer is kept (result_of_last).
pair_off() { unit_show "$2"; is_off "$1"; }
result_of_last() {
  SHOW=$LASTLOADED
  _rl=$(field Result)
  say "${_rl:-none}"
}
job_is() { unit_jobs "$1"; [ "$(judge_jobs "$1")" = "$2" ]; }
job_over() { unit_jobs "$1"; [ "$(judge_jobs "$1")" = none ] && is_off "$1"; }
has_line() { grep -Eq -- "$2" "$1" 2>/dev/null; }
# active_of UNIT, marks_of UNIT ACCT: the unit's state and run count; the
# placeholders in a dry run.
active_of() {
  if [ "$DRY" = 1 ]; then say STATE; return 0; fi
  unit_show "$1"
  field ActiveState
}
marks_of() {
  if [ "$DRY" = 1 ]; then say MARKS; return 0; fi
  if [ -f "$RUN/marks-$2/$1" ]; then count_marks "$1" <"$RUN/marks-$2/$1"; else say 0; fi
}
show_triple() { unit_show "$1"; say "$(field LoadState)/$(field ActiveState)/$(field ConditionResult)"; }
journal_has() { if journalctl -q -o cat -u "$1" 2>/dev/null | grep -qi condition; then say yes; else say no; fi; }
# put_go UNIT, drop_go UNIT: the unit's go-file, empty, and its removal.
put_go() {
  if [ "$DRY" = 1 ]; then say "    write: $RUN/go/$1 (empty, root 0644)"; return 0; fi
  { : >"$RUN/go/$1" && chmod 0644 "$RUN/go/$1"; } 2>>"$LOG" || bad go-file
}
drop_go() {
  if [ "$DRY" = 1 ]; then say "    remove: $RUN/go/$1"; return 0; fi
  rm -f -- "$RUN/go/$1" 2>>"$LOG" || bad go-file
}

# unit_text KIND UNIT MARKS [ARG...]: the shell text of a proof unit: constant
# text with only the marks file, a pid and the nonce substituted. It first
# appends one line "ran UNIT PID" to its marks file, so a count of those lines
# is the number of times ExecStart ran. No single quote, no percent sign.
unit_text() {
  _ran="echo \"ran $2 \$\$\" >> $3"
  case $1 in
    sleepy) printf '%s; exec sleep %s' "$_ran" "$LIFE" ;;
    stubborn) printf 'trap "" TERM; %s; while :; do sleep 1; done' "$_ran" ;;
    crash) printf '%s; sleep %s; exit 3' "$_ran" "$HOLDER_LIFE" ;;
    attach) printf '%s; read -r f 2>/dev/null </proc/sys/kernel/yama/ptrace_scope || f=unreadable; echo "floor $f" >> %s; if (: </proc/%s/mem) 2>/dev/null; then echo attach-opened >> %s; else echo attach-refused >> %s; fi' "$_ran" "$4" "$5" "$4" "$4" ;;
  esac
}

# Deviations from systemdmgr's bound start:
#   (i) no limits block;
#   (ii) every unit outside the rehearsal carries no stdio block, so the
#        manager's defaults apply;
#   (iii) the late-job target adds one After on the blocker where a workload's
#        bound block goes;
#   (iv) the blocker is a root helper outside the bound form: Type oneshot,
#        no User, Group or condition, and /bin/sleep of a constant;
#   (v) the observation unit of the OpenFile case adds one OpenFile property
#        right after the go-file condition;
#   (vi) the command is the proof's own (/bin/sh -c TEXT, or the helper in
#        the rehearsal), never a managed executable, and the working folder is
#        /;
#   (vii) the rehearsal's sandbox is the plan's shape, not the plan: its
#        bubblewrap mounts are the profile's host rows with the links as the
#        host has them, plus two rows of the proof's own; its descriptor
#        numbers are 3 and 4; its report and release are one line each, not
#        the probe's frames.
# start_argv MODE KIND CASE PART ACCT PARENT EXTRA CMD...: the start call of a
# proof unit, as systemdmgr's startArgv builds one at system scope (same call
# words, properties in the same order, same forms), printed (MODE print) or
# run. KIND: plain, bound (BindsTo, PartOf and After on PARENT), late (one
# After on EXTRA), blocker (a root unit, no condition). ACCT: h (the holder
# account), w (the workload account), r (root). The properties are built from
# the last to the first, each put in front of the rest.
start_argv() {
  _am=$1 _ak=$2 _ac=$3 _ap=$4 _aa=$5 _apar=$6 _aext=$7
  shift 7
  _au=$(unit_name "$RUNID" "$_ac" "$_ap")
  case $_aa in h) _auser=$HU _agrp=$HG ;; w) _auser=$WU _agrp=$WG ;; *) _auser='' _agrp='' ;; esac
  set -- ExecStartEx 'a(sasas)' 1 "$1" "$#" "$@" 1 no-env-expand
  set -- Description s "ataniq unit proof $RUNID $_ac $_ap" WorkingDirectory s / Environment as 2 LANG=C PATH=/usr/bin:/bin "$@"
  _an=4 _atype=exec
  case $_ak in
    blocker) _atype=oneshot ;;
    *)
      set -- User s "$_auser" Group s "$_agrp" Slice s system.slice Conditions 'a(sbbs)' 1 ConditionPathExists false false "$RUN/go/$_au" "$@"
      _an=$((_an + 4)) ;;
  esac
  case $_ak in
    bound) set -- BindsTo as 1 "$_apar" PartOf as 1 "$_apar" After as 1 "$_apar" "$@"; _an=$((_an + 3)) ;;
    late) set -- After as 1 "$_aext" "$@"; _an=$((_an + 1)) ;;
  esac
  set -- Type s "$_atype" CollectMode s inactive-or-failed KillMode s control-group Restart s no TimeoutStopUSec t 2000000 "$@"
  _an=$((_an + 5))
  set -- busctl --system --timeout=5s -- call org.freedesktop.systemd1 /org/freedesktop/systemd1 org.freedesktop.systemd1.Manager StartTransientUnit 'ssa(sv)a(sa(sv))' "$_au" fail "$_an" "$@" 0
  case $_am in print) cmdline "$@" ;; *) "$@" ;; esac
}
# start_unit KIND CASE PART ACCT PARENT EXTRA CMD...: the unit's name goes into
# RUN/units, then the start call; START_RC and START_OUT are its answer.
start_unit() {
  _su=$(unit_name "$RUNID" "$2" "$3")
  if [ "$DRY" = 1 ]; then
    say "    record: $_su in $RUN/units"
    say "    run: $(start_argv print "$@")"
    return 0
  fi
  SIG_RC=1
  printf '%s\n' "$_su" >>"$RUN/units"
  START_OUT=$(start_argv run "$@" 2>&1)
  START_RC=$?
  printf 'start %s rc=%s\n%s\n' "$_su" "$START_RC" "$START_OUT" >>"$LOG"
}
# started: the start call must have been accepted.
started() { [ "$DRY" = 1 ] || [ "$START_RC" = 0 ] || bad "refused $(snip "$START_OUT")"; }
# stop_unit NAME [--no-block]: stops a unit this run started; a name that is
# not a whole line of RUN/units is refused.
stop_unit() {
  if [ "$DRY" = 1 ]; then
    say "    check: $1 is a whole line of $RUN/units"
    say "    run: $(cmdline systemctl stop ${2:+"$2"} -- "$1")"
    return 0
  fi
  grep -qxF -- "$1" "$RUN/units" || { bad "stop-refused"; return 1; }
  systemctl stop ${2:+"$2"} -- "$1" </dev/null >>"$LOG" 2>&1
}
# launch KIND CASE PART ACCT PARENT EXTRA TEXTKIND [ARG...]: starts a unit that
# runs the shell text of TEXTKIND, its marks in RUN/marks-ACCT/UNIT.
launch() {
  _lk=$1 _lc=$2 _lp=$3 _la=$4 _lpar=$5 _lext=$6 _lt=$7
  shift 7
  _ln=$(unit_name "$RUNID" "$_lc" "$_lp")
  start_unit "$_lk" "$_lc" "$_lp" "$_la" "$_lpar" "$_lext" /bin/sh -c "$(unit_text "$_lt" "$_ln" "$RUN/marks-$_la/$_ln" "$@")"
}

# --- the cases of N2 and N7 9, 5.3 ---

case_condition_accepted() {
  _c=condition-accepted
  _u=$(unit_name "$RUNID" "$_c" main)
  step "$_c" "a holder-account unit whose go-file exists starts, once, as a transient unit"
  put_go "$_u"
  launch plain "$_c" main h '' '' sleepy
  started
  await "$_u is active" "$WAIT_MAX" is_state "$_u" active || bad not-active
  snap "$_c" "$_u"
  obs_val dropins DROPINS field DropInPaths
  finish "$_c" "the call exited 0, the unit is active, ran once, is transient with no fragment or source of its own, ConditionResult=yes" \
    judge_accepted "$_u" "$START_RC" "$(marks_of "$_u" h)"
  stop_unit "$_u"
}

case_condition_failed_no_exec() {
  _c=condition-failed-no-exec
  _u=$(unit_name "$RUNID" "$_c" main)
  step "$_c" "a holder-account unit with no go-file never runs ExecStart"
  launch plain "$_c" main h '' '' sleepy
  started
  obs_val condition-skip LOADSTATE/ACTIVESTATE/CONDITIONRESULT show_triple "$_u"
  await "no job of $_u is listed and the unit is inactive or not loaded" "$WAIT_MAX" job_over "$_u" || bad job-stuck
  x sleep 1
  obs_val condition-journal YES-OR-NO journal_has "$_u"
  finish "$_c" "the call exited 0, ExecStart ran 0 times and the unit is not active" \
    judge_not_run "$START_RC" "$(marks_of "$_u" h)" "$(active_of "$_u")"
}

late_still() { is_state "$1" activating && job_is "$2" waiting; }
case_late_job_condition() {
  _c=late-job-condition
  _b=$(unit_name "$RUNID" "$_c" blocker) _u=$(unit_name "$RUNID" "$_c" target)
  step "$_c" "a start job processed after the fence fails its condition and never runs ExecStart"
  start_unit blocker "$_c" blocker r '' '' /bin/sleep "$BLOCK_SECONDS"
  started
  await "$_b is activating" "$WAIT_MAX" is_state "$_b" activating || bad blocker-not-activating
  put_go "$_u"
  launch late "$_c" target h '' "$_b" sleepy
  started
  await "the start job of $_u is waiting" "$WAIT_MAX" job_is "$_u" waiting || bad not-waiting
  drop_go "$_u"
  expect raced "the blocker is still activating and the job still waiting" late_still "$_b" "$_u"
  await "the blocker has ended and no job of $_u is listed" "$LATE_MAX" job_over "$_u" || bad job-stuck
  finish "$_c" "ExecStart ran 0 times and the unit is not active" \
    judge_not_run "$START_RC" "$(marks_of "$_u" h)" "$(active_of "$_u")"
}

case_go_file_removed_running() {
  _c=go-file-removed-running
  _u=$(unit_name "$RUNID" "$_c" main)
  step "$_c" "removing the go-file does not touch a running unit"
  put_go "$_u"
  launch plain "$_c" main h '' '' sleepy
  started
  await "$_u is active" "$WAIT_MAX" is_state "$_u" active || bad not-active
  drop_go "$_u"
  x sleep 2
  snap "$_c" "$_u"
  finish "$_c" "the unit is still loaded and active and ran once" judge_survives "$(marks_of "$_u" h)"
  stop_unit "$_u"
}

case_second_start_while_loaded() {
  _c=second-start-while-loaded
  _u=$(unit_name "$RUNID" "$_c" main)
  step "$_c" "a second start of a loaded name is refused and runs nothing"
  put_go "$_u"
  launch plain "$_c" main h '' '' sleepy
  started
  await "$_u is active" "$WAIT_MAX" is_state "$_u" active || bad not-active
  drop_go "$_u"
  launch plain "$_c" main h '' '' sleepy
  obs_val second-start TEXT snip "$START_OUT"
  finish "$_c" "the second call exited non-zero and ExecStart ran once" judge_second "$START_RC" "$(marks_of "$_u" h)"
  stop_unit "$_u"
}

# bindsto_over HOLDER WORKLOAD: the holder is gone or inactive and no job of
# either is listed.
bindsto_over() { is_off "$1" && job_over "$1" && job_over "$2"; }
BS_OK=0
case_bindsto_active_holder() {
  _c=bindsto-active-holder
  _h=$(unit_name "$RUNID" "$_c" holder) _w=$(unit_name "$RUNID" "$_c" workload)
  step "$_c" "a workload bound to an active holder starts and the holder runs once"
  put_go "$_h"
  launch plain "$_c" holder h '' '' stubborn
  started
  await "$_h is active" "$WAIT_MAX" is_state "$_h" active || bad setup-holder
  [ -n "$WHY" ] || BS_OK=1
  drop_go "$_h"
  put_go "$_w"
  launch bound "$_c" workload w "$_h" '' sleepy
  started
  await "$_w is active" "$WAIT_MAX" is_state "$_w" active || bad workload-not-active
  finish "$_c" "the workload is active and the holder ran once" judge_bound_active "$(active_of "$_w")" "$(marks_of "$_h" h)"
}

case_bindsto_stopping_holder() {
  _c=bindsto-stopping-holder
  _h=$(unit_name "$RUNID" bindsto-active-holder holder) _w=$(unit_name "$RUNID" "$_c" workload)
  step "$_c" "a workload started while its holder stops never runs and the holder runs once"
  if [ "$DRY" = 1 ] || [ "$BS_OK" = 1 ]; then
    stop_unit "$_h" --no-block
    await "$_h is deactivating" "$WAIT_MAX" is_state "$_h" deactivating || bad not-deactivating
    put_go "$_w"
    launch bound "$_c" workload w "$_h" '' sleepy
    _bs=$START_RC
    await "$_h is gone or inactive and no job of $_h or $_w is listed" "$WAIT_MAX" bindsto_over "$_h" "$_w" || bad job-stuck
    obs_val bindsto-stopping "call=N w2-ran=N" say "call=$_bs w2-ran=$(marks_of "$_w" w)"
  else
    bad "setup holder"
  fi
  finish "$_c" "the holder ran once and neither the holder nor the workload is active" \
    judge_bound_not_run "$(marks_of "$_h" h)" "$(marks_of "$_w" w)" "$(active_of "$_w")" "$(active_of "$_h")"
}

case_bindsto_gone_holder() {
  _c=bindsto-gone-holder
  _h=$(unit_name "$RUNID" bindsto-active-holder holder) _w=$(unit_name "$RUNID" "$_c" workload)
  step "$_c" "a workload started after its holder is gone never runs and the holder runs once"
  if [ "$DRY" = 1 ] || [ "$BS_OK" = 1 ]; then
    await "$_h is gone" "$WAIT_MAX" is_off "$_h" || bad holder-not-gone
    put_go "$_w"
    launch bound "$_c" workload w "$_h" '' sleepy
    _bs=$START_RC
    await "no job of $_w is listed" "$WAIT_MAX" job_over "$_w" || bad job-stuck
    obs_val bindsto-gone "call=N w3-ran=N" say "call=$_bs w3-ran=$(marks_of "$_w" w)"
  else
    bad "setup holder"
  fi
  finish "$_c" "the holder ran once and the workload never ran and is not active" \
    judge_bound_not_run "$(marks_of "$_h" h)" "$(marks_of "$_w" w)" "$(active_of "$_w")" "$(active_of "$_h")"
}

case_bindsto_holder_ends_workload() {
  _c=bindsto-holder-ends-workload
  _h=$(unit_name "$RUNID" "$_c" holder) _w=$(unit_name "$RUNID" "$_c" workload) _was=no
  step "$_c" "the workload stops with its holder"
  put_go "$_h"
  launch plain "$_c" holder h '' '' crash
  started
  await "$_h is active" "$WAIT_MAX" is_state "$_h" active || bad setup-holder
  put_go "$_w"
  launch bound "$_c" workload w "$_h" '' sleepy
  started
  await "$_w is active" "$WAIT_MAX" is_state "$_w" active && _was=yes
  LASTLOADED=''
  await "$_h has ended" "$HOLDER_END_MAX" pair_off "$_h" "$_w" || bad holder-did-not-end
  await "$_w has ended" "$WAIT_MAX" is_off "$_w"
  evid "$_c" "$LASTLOADED"
  obs_val bindsto-ends WORKLOAD-RESULT result_of_last
  finish "$_c" "the workload was active, is not active now, and each unit ran once" \
    judge_holder_end "$_was" "$(active_of "$_w")" "$(marks_of "$_h" h)" "$(marks_of "$_w" w)"
}

floor_of_root() {
  if [ "$DRY" = 1 ]; then say FLOOR; return 0; fi
  _fv=unreadable
  read -r _fv 2>/dev/null </proc/sys/kernel/yama/ptrace_scope || _fv=unreadable
  say "$_fv"
}
slurp() { if [ "$DRY" = 1 ]; then say FACTS; else cat -- "$1" 2>/dev/null; fi; }
case_ptrace_floor() {
  _c=ptrace-floor
  _t=$(unit_name "$RUNID" "$_c" target) _a=$(unit_name "$RUNID" "$_c" attacher)
  _f=$RUN/marks-h/ptrace-floor _tp=T-PID
  step "$_c" "the holder account cannot open a sibling's memory under the Yama floor"
  put_go "$_t"
  launch plain "$_c" target h '' '' sleepy
  started
  await "$_t is active" "$WAIT_MAX" is_state "$_t" active || bad setup-target
  if [ "$DRY" = 0 ]; then unit_show "$_t"; _tp=$(field MainPID); fi
  put_go "$_a"
  launch plain "$_c" attacher h '' '' attach "$_f" "$_tp"
  started
  await "the attacher's answer is in $_f" "$WAIT_MAX" has_line "$_f" '^attach-' || bad no-answer
  obs_val ptrace-floor FLOOR floor_of_root
  finish "$_c" "root's floor is 2 or 3, the holder account read the same and its open of /proc/PID/mem was refused" \
    judge_ptrace "$(floor_of_root)" "$(slurp "$_f")"
  stop_unit "$_t"
}

# run_cases: every case, in the order of PLANNED.
run_cases() {
  case_condition_accepted
  case_condition_failed_no_exec
  case_late_job_condition
  case_go_file_removed_running
  case_second_start_while_loaded
  case_bindsto_active_holder
  case_bindsto_stopping_holder
  case_bindsto_gone_holder
  case_bindsto_holder_ends_workload
  case_ptrace_floor
}

# sample_names: the capital names a dry run and the self-test print.
sample_names() {
  DRY=1 RUNID=RUNID RUN=RUN HU=HOLDER-USER WU=WORKLOAD-USER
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
  st managed-units-loaded-refused loaded "$(judge_units "${L_UNIT_PREFIX}sample.service loaded active running sample")"
  st managed-units-none-ok ok "$(judge_units '')"
  # The terminal numbers.
  st ttynr-decodes-pts 'ok 34823 7 35116 300' "ok $(ttynr_of 7) $(pts_of_ttynr 34823) $(ttynr_of 300) $(pts_of_ttynr 35116)"
  st ttynr-zero-none 'none other' "$(pts_of_ttynr 0) $(pts_of_ttynr 1088)"
  # The unit names.
  _n=$(unit_name RUNID some-case main)
  st unit-name-form 'ataniq-unitproof-RUNID-some-case-main.service yes' "$_n $(valid_unit_name "$_n" RUNID && echo yes || echo no)"
  st unit-name-not-managed-prefix 'no no' "$(valid_unit_name "${L_UNIT_PREFIX}x.service" RUNID && echo yes || echo no) $(valid_unit_name "$K_PREFIX-RUNID-x.service" OTHER && echo yes || echo no)"
  # The shows and the jobs.
  _u=ataniq-unitproof-RUNID-x-main.service
  _pre="LoadState=loaded${NL}ActiveState=active${NL}SubState=running${NL}ConditionResult=yes${NL}Transient=yes" _post="SourcePath=${NL}MainPID=100"
  SHOW="$_pre${NL}FragmentPath=${NL}$_post"
  st show-transient-ok pass "$(judge_show "$_u")"
  SHOW="$_pre${NL}FragmentPath=/other/place/$_u${NL}$_post"
  st show-fragment-fails 'fail fragment-path' "$(judge_show "$_u")"
  SHOW="LoadState=not-found${NL}ActiveState=inactive${NL}ConditionResult=no"
  st show-not-found-read 'not-found yes' "$(field LoadState) $(judge_gone)"
  JOBS="7 $_u start waiting"
  st jobs-waiting-read waiting "$(judge_jobs "$_u")"
  JOBS="7 $_u start running${NL}8 other.service start waiting"
  st jobs-running-not-waiting running "$(judge_jobs "$_u")"
  SHOW='' JOBS=''
  st marks-zero 0 "$(printf 'ran other 1\n' | count_marks U)"
  st marks-two 2 "$(printf 'ran U 1\nran UX 2\nran U 3\n' | count_marks U)"
  # The ptrace floor and the holder's end.
  st ptrace-two-refused-passes pass "$(judge_ptrace 2 "floor 2${NL}attach-refused")"
  st ptrace-three-passes pass "$(judge_ptrace 3 "floor 3${NL}attach-refused")"
  st ptrace-one-fails 'fail floor-1' "$(judge_ptrace 1 "floor 1${NL}attach-refused")"
  st ptrace-opened-fails 'fail opened' "$(judge_ptrace 2 "floor 2${NL}attach-opened")"
  st ptrace-unreadable-fails 'fail unreadable' "$(judge_ptrace unreadable '')"
  st holder-end-stops-workload-passes pass "$(judge_holder_end yes inactive 1 1)"
  st holder-end-workload-still-active-fails 'fail workload-survived' "$(judge_holder_end yes active 1 1)"
  st holder-end-second-run-fails 'fail ran-twice' "$(judge_holder_end yes inactive 1 2)"
}

do_selftest() {
  [ "$(id -u)" != 0 ] || refuse self-test-as-root "--self-test runs unprivileged: run it as an ordinary user, never as root"
  if [ -n "$TREE" ]; then
    ROOT=$TREE
    check_host
    say "tree: ok"
    return 0
  fi
  sample_names
  say "planned: $PLANNED"
  plan_all
  selftest_judgments
  if [ "$ST_FAIL" != 0 ]; then say "self-test: FAILED $ST_FAIL of $ST_N cases"; return 1; fi
  say "self-test: ok, $ST_N cases"
}

do_dry() {
  sample_names
  say "unitproof: dry run RUNID: nothing is started, no program runs and no file is read or written"
  plan_all
  say "" "planned: $PLANNED"
}


# --- the run: the refusals, the folders, the observations, the clean-up ---

# check_probe: the installed dev probe is a regular file, root's, and not
# writable by group or others.
check_probe() {
  _ps=$(stat -c '%F %u %a' -- "$L_PROBE" 2>&1) || refuse probe "cannot stat $L_PROBE"
  case $_ps in "regular file 0 "*) ;; *) refuse probe "$L_PROBE is not a regular file of root's ($_ps)" ;; esac
  [ $((0${_ps##* } & 022)) -eq 0 ] || refuse probe "$L_PROBE is writable by group or others"
}
# check_accounts: the two accounts, judged by judge_accounts; sets the ids and
# the primary group names.
check_accounts() {
  _hl=$(getent passwd "$HU" 2>/dev/null) || _hl=''
  _wl=$(getent passwd "$WU" 2>/dev/null) || _wl=''
  HUID=$(printf '%s\n' "$_hl" | cut -d: -f3) _hgid=$(printf '%s\n' "$_hl" | cut -d: -f4)
  WUID=$(printf '%s\n' "$_wl" | cut -d: -f3) WGID=$(printf '%s\n' "$_wl" | cut -d: -f4)
  _gl=$(getent group "$WGID" 2>/dev/null) || _gl=''
  _hgl=$(getent group "$_hgid" 2>/dev/null) || _hgl=''
  _v=$(judge_accounts "$HU" "$WU" "$_hl" "$_wl" "$_gl" "${SUDO_UID:-}")
  [ "$_v" = ok ] || refuse account "$_v"
  [ -n "$_gl" ] || refuse account "$WU no-group"
  [ -n "$_hgl" ] || refuse account "$HU no-group"
  WG=$(printf '%s\n' "$_gl" | cut -d: -f1) HG=$(printf '%s\n' "$_hgl" | cut -d: -f1)
}
# check_units: no proof unit and no managed unit is loaded.
check_units() {
  _l=$(systemctl list-units --all --plain --no-legend "$K_PREFIX-*" 2>/dev/null)
  [ "$(judge_units "$_l")" = ok ] || refuse busy "a unit named $K_PREFIX-* is loaded"
  _l=$(systemctl list-units --all --plain --no-legend "$L_UNIT_PREFIX*" 2>/dev/null)
  [ "$(judge_units "$_l")" = ok ] || refuse managed-units-loaded "a managed unit is loaded: the proof runs where no managed launch is open"
}

# preflight_plan: what --run refuses, in its order, for --dry.
preflight_plan() {
  say "step preflight: refuse, before any unit or file is made, unless:" \
    "    the user is root (PATH is fixed to /usr/sbin:/usr/bin:/sbin:/bin)" \
    "    every tool is present: $TOOLS" \
    "    the installed probe $L_PROBE is a regular file of root's, not writable by group or others" \
    "    no production marker is found (the list of CheckHost) and $L_CONFIG exists" \
    "    the two accounts are judged: they exist, are not root or the invoking user, differ by name, uid and primary group, and the holder is not in the workload's group" \
    "    $(cmdline systemctl list-units --all --plain --no-legend "$K_PREFIX-*") and $(cmdline systemctl list-units --all --plain --no-legend "$L_UNIT_PREFIX*") list no unit" \
    "    the results folder does not exist yet"
}

# prepare_run: the run folder and the results folder.
prepare_run() {
  if [ "$DRY" = 1 ]; then
    say "" "step folders: make the run folder and the results folder" \
      "    run: $(cmdline mktemp -d /run/ataniq-unitproof.XXXXXX)    (RUN)" \
      "    run: chmod 0711 RUN" \
      "    run: mkdir RUN/go RUN/marks-h RUN/marks-w    (go: root 0700, the go-files; marks-h: the holder account; marks-w: the workload account)" \
      "    write: RUN/units (empty): the names this run starts, one per line" \
      "    run: mkdir -p RESULTS    (default /root/devlaunch-unitproof/RUNID, root 0700, kept)"
    return 0
  fi
  RUN=$(mktemp -d /run/ataniq-unitproof.XXXXXX) || refuse run-folder "cannot make the run folder"
  trap on_exit EXIT
  trap 'trap - EXIT; cleanup; exit "$SIG_RC"' HUP INT TERM
  { chmod 0711 "$RUN" && mkdir "$RUN/go" "$RUN/marks-h" "$RUN/marks-w" && chmod 0700 "$RUN/go" &&
    chown "$HU:$HG" "$RUN/marks-h" && chown "$WU:$WG" "$RUN/marks-w" && : >"$RUN/units"; } || failed "cannot make the run folder"
  mkdir -p -- "$RESULTS" || failed "cannot make the results folder"
  LOG=$RESULTS/commands.log
}
failed() { say "failed: $*"; exit 1; }
on_exit() { _x=$?; trap - EXIT; cleanup; exit "$_x"; }

# save_marks: the marks and facts of the run, into the results folder.
save_marks() {
  for _d in marks-h marks-w; do
    for _f in $(ls -A -- "$RUN/$_d" 2>/dev/null); do cp -- "$RUN/$_d/$_f" "$RESULTS/$_d.$_f" 2>/dev/null; done
  done
}
# cleanup: stops each name of RUN/units that is still loaded, resets it, and
# removes the run folder; the results folder is kept.
cleanup() {
  if [ "$DRY" = 1 ]; then
    say "" "step cleanup: stop and remove what this run made, on exit and on a hangup, interrupt or terminate" \
      "    run: $(cmdline systemctl stop -- NAME)    (each name of $RUN/units that is still loaded)" \
      "    run: $(cmdline systemctl reset-failed -- NAME)    (the same names)" \
      "    run: rm -rf -- $RUN    (the run folder, its hook folder and socket included; the results folder is kept)"
    return 0
  fi
  [ -n "$RUN" ] && [ -d "$RUN" ] || return 0
  _bad='' _loaded=''
  if [ -f "$RUN/units" ]; then
    while IFS= read -r _n; do
      [ -n "$_n" ] || continue
      case " $_loaded " in *" $_n "*) continue ;; esac
      case $(systemctl show --property=LoadState --value -- "$_n" 2>/dev/null) in not-found | '') ;; *) _loaded="$_loaded $_n" ;; esac
    done <"$RUN/units"
    for _n in $_loaded; do systemctl stop -- "$_n" </dev/null >>"$LOG" 2>&1 || _bad="$_bad stop:$_n"; done
    for _n in $_loaded; do systemctl reset-failed -- "$_n" </dev/null >>"$LOG" 2>&1; done
  fi
  save_marks
  rm -rf -- "$RUN" 2>>"$LOG"
  [ ! -e "$RUN" ] || _bad="$_bad $RUN"
  if [ -z "$_bad" ]; then rep "cleanup: ok"; else rep "cleanup: could not remove:$_bad"; fi
  RUN=''
}

# observe_host: what the host is.
observe_host() {
  if [ "$DRY" = 1 ]; then
    say "" "step observe: the host, as observed lines" \
      "    observe systemd: the first line of systemctl --version" \
      "    observe kernel: /proc/sys/kernel/osrelease" \
      "    observe sysctl NAME VALUE: kernel.yama.ptrace_scope, kernel.unprivileged_userns_clone, kernel.apparmor_restrict_unprivileged_userns, user.max_user_namespaces (absent when not there)" \
      "    observe version TOOL LINE: $VERSIONED, each with --version, first line" \
      "    observe probe SHA256: sha256sum of $L_PROBE"
    return 0
  fi
  _o=$(systemctl --version 2>&1 | head -n 1)
  rep "observe systemd $_o"
  read -r _o </proc/sys/kernel/osrelease
  rep "observe kernel $_o"
  for _k in kernel.yama.ptrace_scope kernel.unprivileged_userns_clone kernel.apparmor_restrict_unprivileged_userns user.max_user_namespaces; do
    _p=/proc/sys/$(printf '%s' "$_k" | tr . /)
    _v=absent
    [ ! -r "$_p" ] || read -r _v <"$_p"
    rep "observe sysctl $_k $_v"
  done
  for _t in $VERSIONED; do
    _o=$("$_t" --version 2>&1 | head -n 1)
    rep "observe version $_t $_o"
  done
  _o=$(sha256sum -- "$L_PROBE")
  rep "observe probe ${_o%% *}"
}

# plan_all: every step of a run, in order: what --dry prints, and what --run
# does (with DRY=0).
plan_all() {
  preflight_plan
  prepare_run
  observe_host
  run_cases
  cleanup
}

do_run() {
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  [ "$(id -u)" = 0 ] || refuse not-root "--run is the lead's to run, as root, on the scratch machine only; any other agent runs only --dry or --self-test"
  RUNID=$(date -u +%Y%m%d%H%M%S) DRY=0
  RESULTS=${RESULTS:-/root/devlaunch-unitproof/$RUNID}
  for _t in $TOOLS; do command -v "$_t" >/dev/null 2>&1 || refuse missing "$_t"; done
  check_probe
  ROOT=''
  check_host
  check_accounts
  check_units
  [ ! -e "$RESULTS" ] && [ ! -L "$RESULTS" ] || refuse results-exists "$RESULTS"
  prepare_run
  rep "unitproof: run $RUNID"
  observe_host
  run_cases
  cleanup
  _tl=$(judge_tally "$PLANNED" "$REPORTED")
  _rc=$?
  rep "$_tl"
  return "$_rc"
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
