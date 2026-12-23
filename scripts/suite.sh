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
# code and the three tests groups start together ("start" in the list). The
# make targets run beside them, one after another ("in-turn"): the first
# starts with the other groups, each next one when the one before it has
# ended. The output of a group is printed when its turn comes: the make
# targets first, then the tests groups, then code.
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
# The load is held by two numbers. code runs SUITE_CODE_P packages at a time
# (5), and the make targets run with GOMAXPROCS at SUITE_TAGGED_PROCS (4),
# which is also their go test -p. Lower them on a smaller or busier machine.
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
      run sh scripts/go-tool.sh test -count=1 -p "$code_p" -timeout="$timeout" ./cmd/... ./internal/... ./packs/... ./qualification/...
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
start() {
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

# report NAME prints the group's output and its result line.
report() {
  judge "$1"
  printf '== suite: output of %s\n' "$1"
  cat "$tmp/$1.log" 2>/dev/null
  printf '== suite: %s: %s, %s s\n' "$1" "$verdict" "$seconds"
}

# below prints the process IDs under this script, read from /proc (Linux). It
# prints nothing where /proc is not there.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
below() {
  (
    known=" $$ "
    pairs=
    for f in /proc/[0-9]*/stat; do
      { read -r line < "$f"; } 2>/dev/null || continue
      rest=${line##*) }
      # shellcheck disable=SC2086 # the fields of the line
      set -- $rest
      pairs="$pairs${line%% *}:${2-} "
    done
    grown=1
    while [ "$grown" = 1 ]; do
      grown=0
      for pair in $pairs; do
        case $known in *" ${pair%:*} "*) continue ;; esac
        case $known in
          *" ${pair#*:} "*)
            known="$known${pair%:*} "
            grown=1
            ;;
        esac
      done
    done
    for pid in $known; do
      [ "$pid" = "$$" ] || printf '%s\n' "$pid"
    done
  )
}

# stop ends what the groups started: every process under this script is asked
# to end, and what is left after two seconds is killed. Where /proc is not
# there it can ask only the first process of each group. A process that has
# left the tree (its parent ended first) is out of its reach.
# shellcheck disable=SC2317,SC2329 # reached from the signal traps
stop() {
  victims=$(below)
  if [ -z "$victims" ]; then
    for f in "$tmp"/*.pid; do
      [ -f "$f" ] && victims="$victims $(cat "$f")"
    done
  fi
  [ -n "$victims" ] || return 0
  # shellcheck disable=SC2086 # a list of process IDs
  kill $victims 2>/dev/null
  sleep 2
  victims=$(below)
  # shellcheck disable=SC2086 # a list of process IDs
  [ -z "$victims" ] || kill -9 $victims 2>/dev/null
  wait
}

# shellcheck disable=SC2317,SC2329 # the action of the signal traps
interrupted() {
  trap '' INT TERM HUP
  echo 'suite: interrupted, stopping the groups; nothing passed' >&2
  stop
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
trap 'rm -rf "$tmp"' EXIT
trap 'interrupted 130' INT
trap 'interrupted 143' TERM
trap 'interrupted 129' HUP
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
printf '== suite: results\n'
for g in $list; do
  judge "$g"
  printf '%-18s %s, %s s\n' "$g" "$verdict" "$seconds"
  [ "$verdict" = ok ] || failed=1
done
ended_all=$(date +%s)
if [ "$failed" = 0 ]; then
  printf '== suite: passed in %s s\n' "$((ended_all - began_all))"
else
  printf '== suite: FAILED in %s s\n' "$((ended_all - began_all))"
fi
exit "$failed"
