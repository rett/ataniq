#!/bin/sh
# The whole suite on one machine, as groups that run side by side.
#
#   sh scripts/suite.sh          every group (make suite)
#   sh scripts/suite.sh GROUP    one group (make suite GROUP=NAME)
#   sh scripts/suite.sh --list   each group's name, when it starts and its
#                                command, separated by tabs; runs nothing
#
# The groups hold what make test and the three tagged test targets run, each
# test and each package in exactly one group (tests/suite_test.go holds that):
#
#   code            every package of the module but ./tests/
#   tests-hostkits  the tests of ./tests/ that its -run expression selects
#   tests-devkits   the same, for its expression
#   tests-rest      every other test of ./tests/: its -skip expression is the
#                   two -run expressions joined, so a new test lands here
#   test-patched and the three tagged test targets
#                   the make targets of those names, unchanged
#
# No result comes from Go's test cache. The runs of this script pass -count=1.
# The make targets run with ATANIQ_TEST_SH set, for which scripts/go-tool.sh
# adds -count=1; the value is the caller's, else /bin/sh, the shell the tests
# use anyway. And a group whose output shows a cached result fails.
#
# A group passes only when its command ended with status 0, a package passed
# in it and Go did not report that it had nothing to run. A group that did not
# start or did not end is "not run", which fails the suite like any failure.
# Every group runs even after another has failed, so one run shows them all.
#
# INT, TERM, HUP and an output that nobody reads any more end the run. It then
# stops every process its groups started, prints what each group had come to,
# keeps the folder with their logs and prints its path.
#
# code and the three tests groups start together ("start" in the list). The
# make targets run beside them, one after another ("in-turn"): the first
# starts with the other groups, each next one when the one before it has
# ended. The output of a group is printed when its turn comes: the make
# targets first, then the tests groups, then code. A group that failed gets one
# more line below its output, which names the packages that its log shows as
# failed, or says "(none named)".
#
# Each make target reads the whole repository while the other groups run:
# doctor lists every package, and the tagged ones search the folders for Go
# files with grep. A folder that vanishes under such a reader can fail it. So
# a test must not make, change or remove a file or a folder in the repository:
# it works in a temporary folder, on a copy when it needs a checkout. The one
# exception is in code: the tests of qualification/sqlitesettlement make
# folders in their own folder, with names that start with a dot, which the go
# command and the targets' grep leave out. Tests of some packages of code walk
# the repository too and run beside ./tests/, as they do in make test.
#
# Two numbers limit the load of code and of the make targets. code runs
# SUITE_CODE_P packages at a time (5), and the make targets run with GOMAXPROCS
# at SUITE_TAGGED_PROCS (4), which is also their go test -p. Lower them on a
# smaller or busier machine. They do not reach the three tests groups: what
# limits those is the GOMAXPROCS of the caller, which each of them takes for
# itself, as code does.
# Never loosen a test's time limit for this script.
set -u
CDPATH=
export CDPATH
cd "$(dirname "$0")/.." || exit 1

tests='tests-hostkits tests-devkits tests-rest'
targets='test-patched test-canary test-ownerchannel test-devlaunch'
all="code $tests $targets"

hostkits='^Test(AiHost|AuthorityHost|DeskKit|PullQualif)'
devkits='^TestDevLaunch(AgentKit|Deploy|Kit|SeatKit|UnitProof)'

timeout=${TEST_TIMEOUT:-40m}
code_p=${SUITE_CODE_P:-5}
tagged_procs=${SUITE_TAGGED_PROCS:-4}
uncached_sh=${ATANIQ_TEST_SH:-/bin/sh}

usage() {
  echo 'usage: sh scripts/suite.sh [--list | GROUP]' >&2
  exit 2
}

# run prints the command of a group in list mode and runs it otherwise.
run() {
  if [ "$mode" = list ]; then
    printf '%s\t%s\t%s' "$group" "$when" "$1"
    shift
    printf ' %s' "$@"
    printf '\n'
  else
    "$@"
  fi
}

# command_of NAME is the one command of the group.
command_of() {
  group=$1
  when=start
  case $1 in
    code)
      run sh scripts/go-tool.sh test -count=1 -p "$code_p" -timeout="$timeout" ./cmd/... ./internal/... ./packaging/... ./packs/... ./qualification/...
      ;;
    tests-hostkits)
      run sh scripts/go-tool.sh test -count=1 -timeout="$timeout" ./tests/ -run "$hostkits"
      ;;
    tests-devkits)
      run sh scripts/go-tool.sh test -count=1 -timeout="$timeout" ./tests/ -run "$devkits"
      ;;
    tests-rest)
      run sh scripts/go-tool.sh test -count=1 -timeout="$timeout" ./tests/ -skip "$hostkits|$devkits"
      ;;
    test-*)
      when=in-turn
      run env TEST_TIMEOUT="$timeout" GOMAXPROCS="$tagged_procs" ATANIQ_TEST_SH="$uncached_sh" make "$1"
      ;;
    *)
      return 1
      ;;
  esac
}

# start NAME runs the group in the background. Its output goes to NAME.log,
# and its exit status and its seconds go to NAME.status when it has ended.
# $started names the groups that were started.
start() {
  started="$started $1"
  (
    began=$(date +%s)
    command_of "$1" > "$tmp/$1.log" 2>&1 < /dev/null
    status=$?
    ended=$(date +%s)
    printf '%s %s\n' "$status" "$((ended - began))" > "$tmp/$1.status"
  ) &
  printf '%s\n' "$!" > "$tmp/$1.pid"
  printf '== suite: %s started\n' "$1"
}

# await NAME waits for the group. What it left is read by judge, so the
# status of the wait itself is not used.
await() {
  wait "$(cat "$tmp/$1.pid")"
}

# judge NAME sets $verdict and $seconds from what the group left.
judge() {
  verdict='FAIL (not run)'
  seconds=-
  [ -f "$tmp/$1.status" ] || return 0
  read -r status seconds < "$tmp/$1.status" || {
    seconds=-
    return 0
  }
  log=$tmp/$1.log
  if [ "$status" != 0 ]; then
    verdict="FAIL (exit status $status)"
  elif grep -q '^ok[[:space:]].*(cached)' "$log"; then
    verdict='FAIL (a result came from the test cache)'
  elif grep -q -e 'matched no packages' -e 'no packages to test' "$log"; then
    verdict='FAIL (a pattern matched no package)'
  elif ! grep -q '^ok[[:space:]]' "$log"; then
    verdict='FAIL (no package passed)'
  else
    verdict=ok
    case $1 in
      tests-*) ! grep -q 'no tests to run' "$log" || verdict='FAIL (no test ran)' ;;
    esac
  fi
}

# failed_packages NAME prints, on one line, the second field of each line of
# the group's log that starts with FAIL and a tab, in the order they come and
# each once. Go writes such a line for a package whose tests failed and for
# one that did not build. A line "FAIL" alone, "--- FAIL: ..." and an indented
# line are none. It prints nothing when there is no such line or no log.
failed_packages() {
  tab=$(printf '\t')
  grep "^FAIL$tab" "$tmp/$1.log" 2>/dev/null | {
    pkgs=
    while IFS= read -r line || [ -n "$line" ]; do
      set -f
      # shellcheck disable=SC2086 # split on purpose, without globbing
      set -- ${line#FAIL"$tab"}
      set +f
      case ${1-} in '') continue ;; esac
      case " $pkgs " in *" $1 "*) ;; *) pkgs="$pkgs $1" ;; esac
    done
    printf '%s\n' "${pkgs# }"
  }
}

# report NAME prints the group's output and its result line. A group that
# failed also gets one line between them that names the failed packages.
report() {
  judge "$1"
  printf '== suite: output of %s\n' "$1"
  cat "$tmp/$1.log" 2>/dev/null
  case $verdict in
    FAIL*)
      named=$(failed_packages "$1")
      printf '== suite: failed packages of %s: %s\n' "$1" "${named:-(none named)}"
      ;;
  esac
  printf '== suite: %s: %s, %s s\n' "$1" "$verdict" "$seconds"
}

# The functions from here to interrupted stop the groups of an interrupted run.
# They hold a process as a word PID:START, where START is the time it started,
# so that a later look can tell it from another process with its number.

# below WORDS prints the processes under the given ones, which are words or
# process IDs, as /proc has them now (Linux). It leaves out the given ones, the
# subshell that runs it, and a process that has ended.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
below() {
  { read -r self line < /proc/self/stat; } 2>/dev/null || return 0
  known=' '
  for word in $1; do known="$known${word%%:*} "; done
  table=
  for f in /proc/[0-9]*/stat; do
    { read -r line < "$f"; } 2>/dev/null || continue
    # shellcheck disable=SC2086 # the fields after the name: state, parent, ...
    set -- ${line##*) }
    case ${1-Z} in Z | X) continue ;; esac
    [ "${line%% *}" = "$self" ] || table="$table${line%% *}:${2-}:${20-} "
  done
  grown=1
  while [ "$grown" = 1 ]; do
    grown=0
    for row in $table; do
      pid=${row%%:*}
      parent=${row#*:}
      case $known in *" $pid "*) continue ;; esac
      case $known in
        *" ${parent%:*} "*)
          known="$known$pid "
          grown=1
          printf '%s:%s ' "$pid" "${row##*:}"
          ;;
      esac
    done
  done
}

# left WORDS prints those of the processes that have not ended.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
left() {
  for word in $1; do
    { read -r line < "/proc/${word%%:*}/stat"; } 2>/dev/null || continue
    # shellcheck disable=SC2086 # the fields after the name
    set -- ${line##*) }
    case ${1-Z} in Z | X) continue ;; esac
    [ "${20-}" != "${word#*:}" ] || printf '%s ' "$word"
  done
}

# signal NAME WORDS sends the signal to each of the processes.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
signal() {
  for word in $2; do kill "-$1" "${word%%:*}" 2>/dev/null; done
}

# collect adds to $victims every process under this script and under those that
# are in it already. Each one found is stopped, so that it starts no other and
# does not end and leave its children without a parent, and the tree is walked
# again for what was started in the meantime, until a walk finds nothing new.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
collect() {
  walks=0
  while [ "$walks" -lt 5 ]; do
    new=$(below "$$ $victims")
    [ -n "$new" ] || return 0
    signal STOP "$new"
    victims="$victims$new"
    walks=$((walks + 1))
  done
}

# settle waits up to two seconds for the processes of $victims to end and
# leaves in it those that have not. Linux, which has /proc, has a sleep that
# takes a fraction.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
settle() {
  tries=0
  victims=$(left "$victims")
  while [ -n "$victims" ] && [ "$tries" -lt 20 ]; do
    sleep 0.1
    tries=$((tries + 1))
    victims=$(left "$victims")
  done
}

# stop ends what the groups started. Every process under this script is
# collected and stopped, then asked to end, and let run again to do so. What is
# left after two seconds is killed, with what it has started since. Only
# processes found under this script are signalled, never one found by a name.
# Out of reach is a process whose parent had ended before the first walk, and
# one whose parent starts it in answer to TERM and then ends. Where /proc is
# not there, only the first process of each group that has not ended is asked
# to end.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
stop() {
  if ! [ -r /proc/self/stat ]; then
    for f in "$tmp"/*.pid; do
      [ ! -f "$f" ] || [ -f "${f%.pid}.status" ] || kill "$(cat "$f")" 2>/dev/null
    done
    wait
    return 0
  fi
  victims=
  collect
  signal TERM "$victims"
  signal CONT "$victims"
  settle
  [ -n "$victims" ] || return 0
  signal STOP "$victims"
  collect
  signal KILL "$victims"
  settle
}

# interrupted STATUS ends a run that a signal cut short, or whose output has no
# reader any more. The groups are stopped before anything is written, and PIPE
# is ignored, so that a write that fails cannot leave them running. The folder
# with the logs stays, and its path is the last line on standard error.
# shellcheck disable=SC2317,SC2329 # the action of the signal traps
interrupted() {
  trap '' INT TERM HUP PIPE
  trap - EXIT
  stop
  {
    printf '== suite: interrupted; the groups that had started:\n'
    for g in $started; do
      if [ -f "$tmp/$g.status" ]; then
        judge "$g"
        printf '%-18s %s, %s s\n' "$g" "$verdict" "$seconds"
      else
        printf '%-18s had not ended\n' "$g"
      fi
    done
  } 2>/dev/null
  echo 'suite: interrupted; the groups are stopped and the suite did not pass' >&2
  printf 'suite: the logs of the groups are in %s\n' "$tmp" >&2
  exit "$1"
}

mode=run
case $# in
  0) list=$all ;;
  1)
    case $1 in
      --list)
        mode=list
        for g in $all; do command_of "$g"; done
        exit 0
        ;;
      '' | *[!a-z-]*) usage ;;
    esac
    case " $all " in
      *" $1 "*) list=$1 ;;
      *)
        echo "suite: no group $1; the groups are: $all" >&2
        exit 2
        ;;
    esac
    ;;
  *) usage ;;
esac
for n in "$code_p" "$tagged_procs"; do
  case $n in
    '' | *[!0-9]* | 0*)
      echo 'suite: SUITE_CODE_P and SUITE_TAGGED_PROCS are whole numbers from 1' >&2
      exit 2
      ;;
  esac
done

# The groups run make as a person types it, not as a part of the make that
# runs this script: its flags and its job server stay out of the tests.
unset MAKEFLAGS MFLAGS MAKELEVEL
tmp=$(mktemp -d "${TMPDIR:-/tmp}/suite.XXXXXX") || {
  echo 'suite: cannot make the folder for the logs' >&2
  exit 1
}
started=
trap 'rm -rf "$tmp"' EXIT
trap 'interrupted 130' INT
trap 'interrupted 143' TERM
trap 'interrupted 129' HUP
trap 'interrupted 141' PIPE
began_all=$(date +%s)

if [ "$list" = "$all" ]; then
  start code
  for g in $tests; do start "$g"; done
  for g in $targets; do
    start "$g"
    await "$g"
    report "$g"
  done
  for g in $tests; do
    await "$g"
    report "$g"
  done
  await code
  report code
else
  start "$list"
  await "$list"
  report "$list"
fi

failed=0
passed=0
printf '== suite: results\n'
for g in $list; do
  judge "$g"
  printf '%-18s %s, %s s\n' "$g" "$verdict" "$seconds"
  if [ "$verdict" = ok ]; then
    passed=$((passed + 1))
  else
    failed=1
  fi
done
ended_all=$(date +%s)
# Every group has ended. A signal from here on changes nothing, so that a run
# never says that it passed and then that it was interrupted.
trap '' INT TERM HUP
took=$((ended_all - began_all))
# The words "suite: passed" stand only at the end of a whole run that passed.
if [ "$failed" != 0 ]; then
  printf '== suite: FAILED in %s s\n' "$took"
elif [ "$list" = "$all" ]; then
  printf '== suite: passed in %s s (all %s groups)\n' "$took" "$passed"
else
  printf '== suite: one group passed in %s s: %s; the other groups did not run\n' "$took" "$list"
fi
exit "$failed"
