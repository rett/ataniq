#!/bin/sh
# deploy.sh: the dev launch deploy kit. It builds the dev launch binaries from
# a commit of this checkout and installs them on the scratch machine HOST,
# through the root helper the owner installed there (deploy-root.sh beside
# this file) and his sudo rule for it. Read README.md beside this file first.
#
#   deploy.sh --run HOST [--rev REV]
#   deploy.sh --dry [HOST] [--rev REV]
#   deploy.sh --self-test
#
# Who runs what. --run is the lead's to run, on the scratch machine only,
# never on the authority host or the AI host. HOST is always an argument (an
# ssh name, with an optional user), with no default, and no host name is in
# the repository. Any other agent runs this script only with --dry or
# --self-test. --dry prints every step of --run with its exact command and
# starts nothing: it runs no program but id -u, which every mode runs first
# to refuse root, and reads and writes no file; a value it cannot know is a
# name in capitals (HOST, COMMIT, TMPTREE, HELPER-SHA256). --self-test prints
# the names, the executables, the commands and the owner's sudo rule, and
# runs the script's judgments over samples it builds; it runs no git, make,
# go, ssh, scp, sudo, unit manager or journal and writes no file.
#
# What --run does, each step printing one line:
#  1. checks its arguments, that it is not root, and HOST;
#  2. hashes this checkout's deploy-root.sh;
#  3. asks the helper on HOST for its check (no production marker, the dev
#     folders the owner made) and its own hash, which must be step 2's;
#  4. builds REV (default HEAD) in a temporary tree from git archive: the
#     four dev executables (make devlaunch-build), the desk and the probe
#     (make desk-build qualification-leadsandbox-build), the untagged hook and
#     the release ataniq-seat (DEPLOY.md's static recipe: CGO_ENABLED=0,
#     -trimpath, no tag);
#  5. judges each executable's build information (a dev one carries exactly
#     the dev tag, a shared one no tag, the seat no tag, CGO_ENABLED=0 and
#     -trimpath) and writes the manifest;
#  6. copies the eight executables and the manifest into the lead's stage
#     folder on HOST;
#  7. runs the helper's install, which installs them into the dev executable
#     folder, rewrites the launcher's digests and only the builds member of
#     the dev waiver (raising its activation_epoch by one), restarts the dev
#     service units that were already running (the dev seat's too), and looks
#     for the launcher's start line; deploy.sh judges its reply (the smoke
#     check). The seat is pinned in the launcher's digests with the others
#     and is not in the waiver's builds;
#  8. empties the stage, best effort;
#  9. prints the commit, HOST, the eight hashes and what is now pinned.
# The kit configures nothing of the seat (no unit file, account, origin, gate
# entry, pin, decision-guard folder or TLS front) and runs no executable it
# installs. Every start still needs the seat decision.
#
# Exit status: 0 deployed and the smoke check passed; 1 something was
# installed and a later step or the smoke check failed (smoke: DETAIL); 2
# refused before any install (refused: CODE DETAIL) or usage. A signal exits
# 2 before the install step and 1 from it on. POSIX sh only.

# shellcheck disable=SC2034  # deploy-root.sh carries the same names block; not every name is used in both
export LC_ALL=C
unset CDPATH ENV BASH_ENV
set -fu
umask 077
NL='
'
TAB='	'

# The names, from internal/hostlayout's dev column and the kit's own.
L_LIB=/usr/lib/ataniq-devlaunch # hostlayout dev LibDir
L_CONFIG=/etc/ataniq-devlaunch # hostlayout dev ConfigDir
L_WAIVER=/etc/ataniq-devlaunch/waiver.json # hostlayout dev RecordPath
L_DIGESTS=/etc/ataniq-devlaunch/launcher/digests # hostlayout dev LauncherDigests
L_DAEMON_EXE=ataniqd-devlaunch # hostlayout dev DaemonExe
L_HOLDER_EXE=ataniq-holder-devlaunch # hostlayout dev HolderExe
L_LAUNCHER_EXE=ataniq-launcher-devlaunch # hostlayout dev LauncherExe
L_HOME_EXE=ataniq-home-devlaunch # hostlayout dev HomeExe
L_PROBE_EXE=ataniq-probe # hostlayout dev ProbeExe
L_HOOK_EXE=ataniq-hook # hostlayout dev HookExe
L_DESK_EXE=ataniq-desk # hostlayout dev DeskExe
L_DAEMON_UNIT=ataniq-dev-daemon.service # hostlayout dev DaemonUnit
L_HOME_UNIT=ataniq-dev-home.service # hostlayout dev HomeUnit
L_LAUNCHER_UNIT=ataniq-dev-launcher.service # hostlayout dev LauncherUnit
L_START_WORDS='DEV LAUNCH MODE' # hostlayout dev StartLine
K_DEV_TAG=ataniq_devlaunch # kit
K_HELPER=ataniq-devlaunch-deploy # kit
K_STAGE=.cache/ataniq-devlaunch/stage # kit
K_SEAT_EXE=ataniq-seat # kit
K_SEAT_UNIT=ataniq-dev-seat.service # kit

ME=deploy.sh
# The eight executables, in the order of every list and output line: the four
# dev ones, the three every build shares, then the release seat.
EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_PROBE_EXE $L_HOOK_EXE $L_DESK_EXE $K_SEAT_EXE"
DEV_EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE"
UNITS_ORDER="$L_HOME_UNIT $L_LAUNCHER_UNIT $L_DAEMON_UNIT $K_SEAT_UNIT"
HELPER_ON_HOST=$L_LIB/$K_HELPER
MAKE_TARGETS='devlaunch-build desk-build qualification-leadsandbox-build'
# The stage commands: fixed strings, HOST is never inside one.
STAGE_CMD="umask 077 && mkdir -p $K_STAGE && cd $K_STAGE && rm -f ./*"
CLEAN_CMD="umask 077 && cd $K_STAGE && rm -f ./*"
SUDO_RULE="LEAD ALL=(root) NOPASSWD: $HELPER_ON_HOST check, $HELPER_ON_HOST install"

say() { printf '%s\n' "$@"; }
usage() {
  printf '%s\n' "usage: $ME --run HOST [--rev REV]" "       $ME --dry [HOST] [--rev REV]" "       $ME --self-test" >&2
  exit 2
}
TMPTREE=''
cleanup() { [ -z "$TMPTREE" ] || rm -rf -- "$TMPTREE"; TMPTREE=''; }
# The exit status of a signal: 2 until the install starts, 1 from it on.
SIG_RC=2
trap cleanup EXIT
trap 'cleanup; exit $SIG_RC' HUP INT TERM
refuse() { say "refused: $*"; exit 2; }

# cmdline ARG...: one line of ARGs, each quoted as qualify.sh quotes it (and
# an empty one, or one with a character a shell would expand).
cmdline() {
  _s=''
  for _x; do case $_x in '' | *[\ \"\'\$\*\?\[\|\;\&\<\>\(\)]*) _s="$_s'$_x' " ;; *) _s="$_s$_x " ;; esac; done
  printf '%s' "${_s% }"
}
# place NAME: where the build puts the executable, in the temporary tree.
place() {
  case $1 in
    "$L_PROBE_EXE") printf 'build/%s' "$1" ;;
    "$L_HOOK_EXE") printf 'build/hook/%s' "$1" ;;
    "$L_DESK_EXE") printf 'build/desk/%s' "$1" ;;
    "$K_SEAT_EXE") printf 'build/seat/%s' "$1" ;;
    *) printf 'build/devlaunch/%s' "$1" ;;
  esac
}
kind() {
  case " $DEV_EXES " in *" $1 "*) printf dev; return ;; esac
  [ "$1" != "$K_SEAT_EXE" ] || { printf seat; return; }
  printf shared
}

# valid_host VALUE: an ssh name, [user@]name, with builtins only:
# ^([a-z_][a-z0-9_-]{0,31}@)?[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$,
# no "..", at most 253 bytes.
valid_host() {
  _h=$1
  [ -n "$_h" ] && [ "${#_h}" -le 253 ] || return 1
  case $_h in *..*) return 1 ;; esac
  _n=${_h#*@}
  if [ "$_n" != "$_h" ]; then
    _u=${_h%%@*}
    [ -n "$_u" ] && [ "${#_u}" -le 32 ] || return 1
    case $_u in [a-z_]*) ;; *) return 1 ;; esac
    case $_u in *[!a-z0-9_-]*) return 1 ;; esac
  fi
  [ -n "$_n" ] || return 1
  case $_n in *[!A-Za-z0-9.-]*) return 1 ;; esac
  case $_n in [A-Za-z0-9]*) ;; *) return 1 ;; esac
  case $_n in *[A-Za-z0-9]) ;; *) return 1 ;; esac
  return 0
}
# valid_rev VALUE: ^[A-Za-z0-9._/@^~-]+$, not starting with -.
valid_rev() {
  case $1 in '' | -* | *[!A-Za-z0-9._/@^~-]*) return 1 ;; esac
  return 0
}

# --- the judgments ------------------------------------------------------------

# judge_build dev|shared|seat: the build information of the file on standard
# input. A line is a line as grep -a splits the file. A tags line starts with
# "build", a tab and "-tags=". A dev executable needs at least one, and each is
# exactly the dev tag; a shared one has none. The seat has none and is built as
# DEPLOY.md's release recipe says: at least one line is exactly "build", a tab
# and "CGO_ENABLED=0", no other line starts "build", a tab and "CGO_ENABLED=",
# and at least one line is exactly "build", a tab and "-trimpath=true". Prints
# ok or bad.
judge_build() {
  grep -a -- "^build$TAB" | awk -v tag="build$TAB-tags=" -v want="build$TAB-tags=$K_DEV_TAG" -v cg="build${TAB}CGO_ENABLED=" -v tp="build$TAB-trimpath=true" -v kind="$1" '
    index($0, tag) == 1 { n++; if ($0 != want) bad = 1; next }
    index($0, cg) == 1 { if ($0 == cg "0") cgo0 = 1; else cgobad = 1; next }
    $0 == tp { trim = 1 }
    END {
      if (kind == "dev") ok = (n > 0 && !bad)
      else if (kind == "seat") ok = (n == 0 && cgo0 && !cgobad && trim)
      else ok = (n == 0)
      print (ok ? "ok" : "bad")
    }'
}

# judge_preflight RC HASH REPLY: prints ok, the helper's refusal line, or
# refused: not-prepared or refused: helper-mismatch.
judge_preflight() {
  printf '%s\n' "$3" | awk -v rc="$1" -v want="$2" '
    { n++; line[n] = $0; if (ref == "" && index($0, "refused: ") == 1) ref = $0 }
    END {
      if (ref != "") { print ref; exit }
      if (rc != 0 || n != 2 || line[2] != "check: ok" || line[1] !~ /^helper-sha256 [0-9a-f]+$/ || length(line[1]) != 78) { print "refused: not-prepared"; exit }
      print (substr(line[1], 15) == want ? "ok" : "refused: helper-mismatch")
    }'
}

# judge_install RC HELPER-HASH HASHES REPLY: the install reply against the
# helper's grammar; prints "ok written", "ok absent", the helper's refusal
# line (exit 2 of the helper) or "smoke: DETAIL". The action of a unit line
# must follow from its state before: a unit that was active was restarted, and
# one that was inactive or failed was left as it was (not-active or
# not-installed); any other state before, and any other action, is a smoke
# failure.
judge_install() {
  printf '%s\n' "$4" | awk -v rc="$1" -v hsha="$2" -v hashes="$3" -v names="$EXES" -v units="$UNITS_ORDER" -v lunit="$L_LAUNCHER_UNIT" '
    BEGIN {
      nn = split(names, nm, " "); split(hashes, hs, " ")
      for (i = 1; i <= nn; i++) want[nm[i]] = hs[i]
      nu = split(units, un, " "); for (i = 1; i <= nu; i++) isunit[un[i]] = 1
    }
    { n++; last = $0
      if (ref == "" && index($0, "refused: ") == 1) ref = $0
      if ($1 == "helper-sha256") { if (NF != 2 || $2 != hsha) err = err "; the helper is not the one of the preflight" }
      else if ($0 == "check: ok" || $0 == "install: ok") { }
      else if ($1 == "installed" && NF == 3 && ($2 in want)) { got[$2]++; if ($3 != want[$2]) err = err "; " $2 " was installed with another hash" }
      else if ($0 == "pin digests written") pd++
      else if ($0 == "pin waiver written") pw++
      else if ($0 == "pin waiver absent") pa++
      else if ($1 == "unit" && NF == 5 && ($2 in isunit)) {
        uc[$2]++
        if ($3 == "active" && $4 != "active") err = err "; " $2 " was active and is " $4
        if (!(($3 == "active" && $5 == "restarted") || (($3 == "inactive" || $3 == "failed") && ($5 == "not-active" || $5 == "not-installed")))) err = err "; the action of " $2 " does not follow from its state"
      }
      else if ($1 == "startline" && NF == 3 && $2 == lunit) { sc++; sl = $3 }
      else err = err "; an unexpected line: " $0
    }
    END {
      if (rc == 2 && ref != "") { print ref; exit }
      if (rc != 0) err = err "; the helper exited " rc
      for (i = 1; i <= nn; i++) if (got[nm[i]] != 1) err = err "; not exactly one installed line for " nm[i]
      if (pd != 1) err = err "; not exactly one pin digests written"
      if (pw + pa != 1) err = err "; not exactly one of pin waiver written and pin waiver absent"
      for (i = 1; i <= nu; i++) if (uc[un[i]] != 1) err = err "; not exactly one unit line for " un[i]
      if (sc != 1) err = err "; not exactly one startline line"
      else if (sl == "missing") err = err "; the launcher wrote no start line after its restart"
      else if (sl != "ok" && sl != "not-restarted") err = err "; an unknown startline state " sl
      if (last != "install: ok") err = err "; the last line is not install: ok"
      if (err != "") { print "smoke: " substr(err, 3); exit }
      print (pw ? "ok written" : "ok absent")
    }'
}

# notice written|absent: the summary's notice of what is now pinned.
notice() {
  if [ "$1" = written ]; then
    say "the launcher's digests ($L_DIGESTS) and the dev waiver's builds ($L_WAIVER) now pin these hashes; no other member of the waiver and not the production pins changed; every start still needs the seat decision"
  else
    say "the launcher's digests ($L_DIGESTS) now pin these hashes; there is no dev waiver ($L_WAIVER): installing it is the owner's act, and its builds are these hashes; every start still needs the seat decision"
  fi
}

# --- the steps ----------------------------------------------------------------

# steps H REV COMMIT TMP SHA: every step of --run with its exact command.
steps() {
  _H=$1 _R=$2 _C=$3 _T=$4 _S=$5
  _files=''
  for _n in $EXES; do _files="$_files $_T/$(place "$_n")"; done
  say "step 1: the arguments, the user (not root) and HOST"
  say "step 2: the sha256 of this checkout's helper"
  say "  $(cmdline sha256sum "$HELPER_SRC")"
  say "step 3: the preflight; the helper answers helper-sha256 $_S and check: ok"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" sudo -n "$HELPER_ON_HOST" check)"
  say "step 4: the build of $_R, in a temporary tree from git archive"
  say "  $(cmdline git -C "$ROOT" rev-parse --verify --quiet "$_R^{commit}")"
  say "  $(cmdline mktemp -d)"
  say "  $(cmdline git -C "$ROOT" archive --format=tar "$_C") | $(cmdline tar -x -f - -C "$_T")"
  say "  $(cmdline cp -- "$ROOT/build/go-toolchain" "$_T/build/go-toolchain") (when it exists)"
  # shellcheck disable=SC2086
  say "  $(cmdline make -C "$_T" $MAKE_TARGETS)"
  say "  $(cmdline mkdir -p "$_T/build/hook" "$_T/build/seat")"
  say "  cd $(cmdline "$_T") && $(cmdline CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$L_HOOK_EXE")" "./cmd/$L_HOOK_EXE")"
  say "  cd $(cmdline "$_T") && $(cmdline CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_SEAT_EXE")" "./cmd/$K_SEAT_EXE")"
  say "step 5: the build information of each executable, and the manifest $_T/MANIFEST (sha256sum of each, in order)"
  say "step 6: the stage"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" "$STAGE_CMD")"
  # shellcheck disable=SC2086
  say "  $(cmdline scp -q -B -- $_files "$_T/MANIFEST" "$_H:$K_STAGE/")"
  say "step 7: the install, and its smoke check"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" sudo -n "$HELPER_ON_HOST" install)"
  say "step 8: the stage's clean-up, best effort"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" "$CLEAN_CMD")"
  say "step 9: the summary: the commit, HOST, the eight hashes and what is now pinned"
}

# --- the self-test ------------------------------------------------------------

ST_N=0
st_case() {
  if [ "$1" = "$2" ]; then
    ST_N=$((ST_N + 1))
    say "case $ST_N ok: $3"
  else
    say "case $((ST_N + 1)) FAILED: $3: got $1, want $2"
    exit 1
  fi
}
st_hex() { printf '%064d' 0 | tr 0 "$1"; }

self_test() {
  say 'names:'
  for _v in L_LIB L_CONFIG L_WAIVER L_DIGESTS L_DAEMON_EXE L_HOLDER_EXE L_LAUNCHER_EXE L_HOME_EXE L_PROBE_EXE L_HOOK_EXE L_DESK_EXE \
    L_DAEMON_UNIT L_HOME_UNIT L_LAUNCHER_UNIT L_START_WORDS K_DEV_TAG K_HELPER K_STAGE K_SEAT_EXE K_SEAT_UNIT; do
    eval "say \"  $_v=\$$_v\""
  done
  say 'executables, in order, and where the build puts them:'
  for _n in $EXES; do say "  $_n $(kind "$_n") $(place "$_n")"; done
  say 'the steps of --run, for the placeholder HOST:'
  steps HOST HEAD COMMIT TMPTREE HELPER-SHA256 | sed 's/^/  /'
  say "the owner's sudoers line, in /etc/sudoers.d/$K_HELPER:" "  $SUDO_RULE"
  _h=$(sha256sum < "$HELPER_SRC") || { say "self-test: cannot hash $HELPER_SRC"; exit 1; }
  say "the checkout helper's sha256: ${_h%% *}"

  # The build information.
  st_case "$(printf 'x\nbuild\t-tags=%s\ny\n' "$K_DEV_TAG" | judge_build dev)" ok 'a dev file with the dev tag'
  st_case "$(printf 'x\nbuild\t-trimpath=true\n' | judge_build dev)" bad 'an untagged dev file'
  st_case "$(printf 'build\t-tags=%s,ataniq_canary\n' "$K_DEV_TAG" | judge_build dev)" bad 'a dev file with a paired tag'
  st_case "$(printf 'build\t-tags=%s\n' "$K_DEV_TAG" | judge_build shared)" bad 'a shared file with a tag'
  st_case "$(printf 'build\t-trimpath=true\n' | judge_build shared)" ok 'a shared file with no tag'
  st_case "$(printf 'x\nbuild\tCGO_ENABLED=0\nbuild\t-trimpath=true\n' | judge_build seat)" ok 'a static untagged trimpath seat'
  st_case "$(printf 'build\t-trimpath=true\n' | judge_build seat)" bad 'a seat without CGO_ENABLED=0'
  st_case "$(printf 'build\tCGO_ENABLED=0\nbuild\tCGO_ENABLED=1\nbuild\t-trimpath=true\n' | judge_build seat)" bad 'a seat with CGO_ENABLED=1 beside CGO_ENABLED=0'
  st_case "$(printf 'build\tCGO_ENABLED=1\nbuild\t-trimpath=true\n' | judge_build seat)" bad 'a seat with only CGO_ENABLED=1'
  st_case "$(printf 'build\t-tags=%s\nbuild\tCGO_ENABLED=0\nbuild\t-trimpath=true\n' "$K_DEV_TAG" | judge_build seat)" bad 'a tagged seat'
  st_case "$(printf 'build\tCGO_ENABLED=0\n' | judge_build seat)" bad 'a seat without -trimpath'
  st_case "$(printf 'build\tCGO_ENABLED=0\nbuild\t-trimpath=true\n' | judge_build shared)" ok 'a static trimpath file judged as shared'

  # HOST.
  _long=$(printf '%0254d' 0 | tr 0 a)
  for _v in '-oProxyCommand=x' 'a;b' 'a b' '$(x)' '`x`' 'a/b' 'a|b' 'a..b' '-' '@h' 'u@' "a${NL}b" "$_long" ''; do
    _r=accepted
    valid_host "$_v" || _r=refused
    _l=$(cmdline "$_v" | tr '\n' '?')
    [ "${#_v}" -le 40 ] || _l="of ${#_v} bytes"
    st_case "$_r" refused "the host $_l"
  done
  for _v in scratch lead@scratch-vm; do
    _r=accepted
    valid_host "$_v" || _r=refused
    st_case "$_r" accepted "the host $_v"
  done

  # The preflight.
  _s=$(st_hex 5)
  st_case "$(judge_preflight 0 "$_s" "helper-sha256 $_s${NL}check: ok")" ok 'a preflight that passes'
  st_case "$(judge_preflight 2 "$_s" "helper-sha256 $_s${NL}refused: production-host etc/authority-host")" 'refused: production-host etc/authority-host' 'a preflight the helper refuses'
  st_case "$(judge_preflight 0 "$_s" "helper-sha256 $(st_hex 6)${NL}check: ok")" 'refused: helper-mismatch' 'a preflight with another helper'

  # The install.
  _hs='' _inst=''
  _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    _x=$(st_hex "$_i")
    _hs="$_hs $_x" _inst="$_inst${NL}installed $_n $_x"
  done
  _head="helper-sha256 $_s${NL}check: ok$_inst${NL}pin digests written"
  _units="unit $L_HOME_UNIT inactive inactive not-active${NL}unit $L_LAUNCHER_UNIT active active restarted${NL}unit $L_DAEMON_UNIT active active restarted${NL}unit $K_SEAT_UNIT active active restarted"
  _tail="startline $L_LAUNCHER_UNIT ok${NL}install: ok"
  st_case "$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$_units${NL}$_tail")" 'ok written' 'an install with pin waiver written'
  st_case "$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver absent${NL}$_units${NL}$_tail")" 'ok absent' 'an install with pin waiver absent'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^installed $L_HOOK_EXE .*/installed $L_HOOK_EXE $(st_hex 9)/")")
  st_case "${_r%%:*}" smoke 'an install with another hash'
  _r=$(judge_install 0 "$_s" "$_hs" "helper-sha256 $_s${NL}check: ok$_inst${NL}pin waiver written${NL}$_units${NL}$_tail")
  st_case "${_r%%:*}" smoke 'an install without pin digests written'
  _r=$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$(printf '%s' "$_units" | sed "s/^unit $L_DAEMON_UNIT active active restarted/unit $L_DAEMON_UNIT active failed restarted/")${NL}$_tail")
  st_case "${_r%%:*}" smoke 'an active unit left inactive'
  _r=$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$_units${NL}startline $L_LAUNCHER_UNIT missing${NL}install: ok")
  st_case "${_r%%:*}" smoke 'a missing start line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^installed $K_SEAT_EXE ")")
  st_case "${_r%%:*}" smoke 'an install reply without the seat installed line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^unit $K_SEAT_UNIT ")")
  st_case "${_r%%:*}" smoke 'an install reply without the seat unit line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT active failed restarted/")")
  st_case "${_r%%:*}" smoke 'an active seat unit left inactive'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT inactive inactive not-installed/")")
  st_case "$_r" 'ok written' 'a seat unit that is not installed'
  for _v in 'inactive inactive restarted' 'active active not-active' 'active active would-restart' 'activating active restarted'; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT $_v/")")
    st_case "${_r%%:*}" smoke "a unit line whose action does not follow from its state: $_v"
  done
  _r="refused: unit-state $K_SEAT_UNIT the state query failed"
  st_case "$(judge_install 2 "$_s" "$_hs" "helper-sha256 $_s${NL}check: ok${NL}$_r")" "$_r" 'a unit-state refusal of the helper, printed as it is'

  say "self-test: ok, $ST_N cases"
}

# --- run ----------------------------------------------------------------------

run() {
  say "step 1: the arguments, the user and HOST are checked: $HOST"
  say "step 2: the sha256 of this checkout's helper"
  _h=$(sha256sum < "$HELPER_SRC") || refuse not-prepared "cannot hash $HELPER_SRC"
  HSHA=${_h%% *}
  say "step 3: the preflight on $HOST"
  _reply=$(ssh -T -o BatchMode=yes "$HOST" sudo -n "$HELPER_ON_HOST" check < /dev/null)
  _rc=$?
  _j=$(judge_preflight "$_rc" "$HSHA" "$_reply")
  case $_j in
    ok) ;;
    'refused: not-prepared') refuse not-prepared "$HOST did not run the dev deploy helper: it is not a prepared scratch machine" ;;
    'refused: helper-mismatch') refuse helper-mismatch "the helper on $HOST is not this commit's qualification/devlaunch/deploy-root.sh: the owner reinstalls it from this commit (README, one-time step 2)" ;;
    *) say "$_j"; exit 2 ;;
  esac

  say "step 4: the build of $REV, in a temporary tree from git archive"
  COMMIT=$(git -C "$ROOT" rev-parse --verify --quiet "$REV^{commit}") || refuse rev "$REV is not a commit of this checkout"
  case $COMMIT in *[!0-9a-f]*) refuse rev "$REV resolved to $COMMIT" ;; esac
  [ "${#COMMIT}" = 40 ] || refuse rev "$REV resolved to $COMMIT"
  TMPTREE=$(mktemp -d) || refuse build 'cannot make a temporary folder'
  _st=$({ { git -C "$ROOT" archive --format=tar "$COMMIT"; printf 'g%s ' "$?" >&3; } | { tar -x -f - -C "$TMPTREE"; printf 't%s' "$?" >&3; }; } 3>&1 >&2)
  case $_st in *g0*) ;; *) refuse build "git archive of $COMMIT failed" ;; esac
  case $_st in *t0*) ;; *) refuse build "the archive did not extract" ;; esac
  if [ -f "$ROOT/build/go-toolchain" ]; then
    mkdir -p -- "$TMPTREE/build" && cp -- "$ROOT/build/go-toolchain" "$TMPTREE/build/go-toolchain" || refuse build 'cannot copy the toolchain record'
  fi
  # shellcheck disable=SC2086
  make -C "$TMPTREE" $MAKE_TARGETS >&2 || refuse build "make $MAKE_TARGETS failed"
  mkdir -p -- "$TMPTREE/build/hook" "$TMPTREE/build/seat" || refuse build 'cannot make the hook and seat folders'
  (cd "$TMPTREE" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$L_HOOK_EXE")" "./cmd/$L_HOOK_EXE") >&2 || refuse build 'the hook did not build'
  (cd "$TMPTREE" && CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_SEAT_EXE")" "./cmd/$K_SEAT_EXE") >&2 || refuse build 'the seat did not build'

  say "step 5: the build information of each executable, and the manifest"
  MAN='' HASHES='' FILES=''
  for _n in $EXES; do
    _f=$TMPTREE/$(place "$_n")
    if [ -L "$_f" ] || [ ! -f "$_f" ] || [ ! -x "$_f" ]; then refuse build "$_n is not a built executable"; fi
    [ "$(judge_build "$(kind "$_n")" < "$_f")" = ok ] || refuse build-info "$_n"
    _h=$(sha256sum < "$_f") || refuse build "cannot hash $_n"
    MAN="$MAN${_h%% *}  $_n$NL" HASHES="$HASHES ${_h%% *}" FILES="$FILES$NL$_f"
  done
  printf '%s' "$MAN" > "$TMPTREE/MANIFEST" || refuse build 'cannot write the manifest'

  say "step 6: the stage on $HOST"
  ssh -T -o BatchMode=yes "$HOST" "$STAGE_CMD" < /dev/null || refuse stage "cannot prepare the stage on $HOST"
  _ifs=$IFS
  IFS=$NL
  # shellcheck disable=SC2086
  scp -q -B -- $FILES "$TMPTREE/MANIFEST" "$HOST:$K_STAGE/" < /dev/null || { IFS=$_ifs; refuse stage "cannot copy into the stage on $HOST"; }
  IFS=$_ifs

  say "step 7: the install on $HOST"
  SIG_RC=1
  _reply=$(ssh -T -o BatchMode=yes "$HOST" sudo -n "$HELPER_ON_HOST" install < /dev/null)
  _rc=$?
  [ -z "$_reply" ] || printf '%s\n' "$_reply" | sed 's/^/  /'
  _j=$(judge_install "$_rc" "$HSHA" "$HASHES" "$_reply")

  say "step 8: the stage's clean-up"
  ssh -T -o BatchMode=yes "$HOST" "$CLEAN_CMD" < /dev/null || say "  the stage on $HOST was not emptied"

  case $_j in
    'ok written' | 'ok absent') ;;
    'refused: '*) say "$_j"; exit 2 ;;
    *) say "$_j"; exit 1 ;;
  esac
  say "step 9: the summary"
  say "commit $COMMIT" "host $HOST"
  printf '%s' "$MAN" | sed 's/^/  /'
  notice "${_j#ok }"
  exit 0
}

# --- the modes ----------------------------------------------------------------

[ "$(id -u)" != 0 ] || refuse root "$ME runs as the lead's own user, never as root"

MODE='' HOST='' HOST_SET=0 REV=HEAD REV_SET=0
while [ $# -gt 0 ]; do
  case $1 in
    --run | --dry | --self-test) [ -z "$MODE" ] || usage; MODE=${1#--} ;;
    --rev)
      [ $# -ge 2 ] && [ "$REV_SET" = 0 ] || usage
      REV=$2 REV_SET=1
      shift ;;
    *)
      { [ "$MODE" = run ] || [ "$MODE" = dry ]; } && [ "$HOST_SET" = 0 ] || usage
      HOST=$1 HOST_SET=1 ;;
  esac
  shift
done
[ -n "$MODE" ] || usage
[ "$MODE" != self-test ] || { [ "$HOST_SET" = 0 ] && [ "$REV_SET" = 0 ]; } || usage
[ "$MODE" != run ] || [ "$HOST_SET" = 1 ] || usage
if [ "$HOST_SET" = 1 ]; then valid_host "$HOST" || refuse host "HOST is not an ssh name ([user@]name)"; fi
valid_rev "$REV" || refuse rev "REV holds a character outside [A-Za-z0-9._/@^~-] or starts with -"

case $0 in */*) _dir=${0%/*} ;; *) _dir=. ;; esac
ROOT=$(cd -P -- "$_dir/../.." && pwd -P) || refuse usage 'cannot find the checkout'
HELPER_SRC=$ROOT/qualification/devlaunch/deploy-root.sh

case $MODE in
  dry)
    say "$ME --dry: every step of --run, with its command, in order; nothing runs"
    if [ "$HOST_SET" = 1 ]; then
      steps "$HOST" "$REV" COMMIT TMPTREE HELPER-SHA256
    else
      steps HOST "$REV" COMMIT TMPTREE HELPER-SHA256
    fi
    ;;
  self-test) self_test ;;
  run) run ;;
esac
exit 0
