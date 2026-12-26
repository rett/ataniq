#!/bin/sh
# deploy-root.sh: the root helper of the dev launch deploy kit. The owner
# installs it once on the scratch machine, as root:root 0755, at
# LIB/HELPER (the names below), and names exactly its two root modes in his
# sudo rule there. deploy.sh, run by the lead, copies the dev launch binaries
# into the lead's stage folder and then runs this helper through sudo. Read
# README.md beside this file first.
#
#   deploy-root.sh check
#   deploy-root.sh install
#   deploy-root.sh --self-test
#   deploy-root.sh --self-test --root DIR --stage DIR [--units FILE] [--journal FILE] check|install
#
# Who runs what. check and install are reached only through the owner's sudo
# rule on the scratch machine, never on the authority host or the AI host.
# An agent runs this file only with --self-test: alone, it runs its built-in
# cases over sample trees it makes under a fresh temporary folder and removes;
# with --root and --stage it runs one mode over a given sample tree, for the
# Go tests. The self-test modes refuse root, run no sudo, chown, setpriv, unit
# manager or journal, take unit states from --units and the journal from
# --journal. A line of the units file is UNIT LOADSTATE ACTIVESTATE, or UNIT
# and one word that simulates a query that went wrong: query-failed (it
# failed), query-partial (it was cut short), query-twice (it said a key twice)
# or query-failed-after (it works before the renames and fails after them);
# the first line of a unit decides, and a unit with no line is one systemd does
# not know (not-found inactive). The simulated query goes through the same
# unit_parse as the real one. For the daemon, simulated journal lines
# carry INVOCATION PID before the message. The old ID is 32 a's and the
# new ID 32 b's, both with PID 123 to exercise PID reuse. The managed units are
# simulated by the lines whose UNIT starts with L_UNIT_PREFIX; a fourth word is
# the unit's ACTIVESTATE after the restarts, or gone. A line "leads WORD" makes
# their listing go wrong: query-failed, query-failed-after, or query-partial (no
# end line); "leads raw TEXT" puts the line TEXT into it.
#
# check refuses a host that shows any production marker of internal/hostlayout
# (the list below is CheckHost's, in its order), a host without the dev
# folders the owner made, and a dev folder or an ancestor that is a symbolic
# link, not the expected owner's or writable by group or others. When a render
# service or the egress proxy's service (the render broker's executable, which
# checks the same waiver at its start) is running, check and install both
# require a waiver inside its signing window, before not_after and the dev
# sunset. check also lists the managed units and prints the number of leads.
#
# install runs check again, then takes the stage (the lead's
# HOME/STAGE folder: the manifest and exactly the twelve executables, and
# K_END_LEADS when the lead gave --end-leads), copies
# each executable into a temporary file in the dev executable folder, checks
# its hash against the manifest and its build information (a dev executable
# carries exactly the dev tag, a shared one no tag; the release seat is judged
# by its Go build information section, read from the ELF section headers of its
# copy and not by searching its bytes: the seat's command, K_SEAT_PATH, built
# for K_SEAT_PLATFORM, -buildmode=exe, CGO_ENABLED=0, -trimpath and no tag), and
# prepares, still before any rename, the
# two pins of the owner's rulings of 2026-12-01: the launcher's digests file
# (the manifest's twelve lines, the seat's and the intake's among them) and, when the owner
# installed a dev waiver, the waiver with only the eight hashes of its builds
# member replaced (the render pair put in after the probe's when the waiver
# has none) and its activation_epoch raised by exactly one. The waiver goes through the
# freshly copied daemon's set-builds command, run as the lead's own user
# (never as root), and its output is checked here, byte for byte, before it is
# used. The seat and the intake are no parties of the waiver: their hashes are
# never arguments of set-builds and never in the waiver. Then it renames everything into place,
# restarts the dev service units that were already running, the dev seat's,
# the render witness's, the render broker's and the egress proxy's among them
# (a stopped unit stays stopped, and a socket unit is never touched; the dev
# witness and the intake are installed like the others but no unit is queried,
# restarted, enabled or started for either), and looks for
# the launcher's start line and the restarted daemon's managed controls
# in their journals. It never installs a first waiver,
# never changes another member of the waiver, never names the production pins
# file, configures nothing of the seat (no unit file, account, origin, gate
# entry, pin, decision-guard folder or TLS front). A legacy candidate is refused if the
# gate holds keys.log or keys.enrolled. A key-add.used marker in control or
# the seat journal requires the corresponding candidate's rollback synopsis.
# Every start still needs the seat decision.
#
# The leads. As the last look before the first rename, install lists the managed
# units (the holder and the workload unit of every lead) and plans what the
# daemon's restart does to them:
#   none  no unit is loaded;
#   keep  the new daemon can take the leads back: the running daemon says in its
#         log, and the candidate by its command lead-handover, which leads each
#         can take back. The formats are equal, the candidate's range holds the
#         whole range of the running daemon, and a dev waiver is installed, whose
#         new epoch makes the restart a planned one;
#   end   everything else, a line that is missing or not understood too.
# With end it refuses (leads-would-end) unless the stage holds K_END_LEADS, a
# file with one fixed content. A listing that is not understood always refuses
# (leads-unknown). After the restart the daemon's own line says how many leads it
# took back and closed. closed counts the launches that were open in the daemon's
# registry and were not taken back, so also a lead that was closing before the
# deploy. With keep the daemon may have closed as many as the look found closing
# (leads closing), and no more. The helper also lists the units again: every
# holder must still run, and both must agree, or the install fails. The helper
# stops no lead. It is one look: a lead that starts after it is not in the plan.
#
# The state of each of the seven services is read before the first rename and
# after the restarts. Each read uses one query (systemctl show of LoadState and
# ActiveState) whose exit status and output are both judged: a query that
# failed, was cut short or said anything outside the known states is never
# taken for a unit that is not there. Before the renames, a failed or
# incomplete query refuses (unit-state), and so does a unit that is changing
# state: the settled states are loaded and active, or any load state with
# inactive or failed. A failed daemon always refuses before replacement.
# An inactive unit systemd reports as not found is not-installed.
#
# Output, one item per line:
#   helper-sha256 HEX           first in every mode
#   check: ok
#   leads before N              the leads that run: the holder units that are
#                               loaded and not closing or ended
#   leads plan keep|end|none    install only, like the leads lines below
#   leads holder-build same|differs   whether the candidate's holder, probe and
#                               hook equal the installed ones
#   leads closing N             the leads that were closing already: the holder
#                               units that are loaded and closing or ended
#   installed NAME HEX          twelve lines, in order
#   pin digests written
#   pin waiver written | pin waiver absent
#   unit UNIT BEFORE AFTER ACTION   home, launcher, daemon, seat, render
#                               witness, render broker, egress proxy;
#                               BEFORE and AFTER are the active states read by
#                               a query that succeeded in full; ACTION is
#                               restarted, would-restart (self-test only),
#                               not-active or not-installed
#   startline UNIT ok|missing|not-restarted
#   controls UNIT ready|not-restarted
#   leads after reattached R closed C | leads after not-restarted
#   leads after no-line         a daemon that writes no such line; never with keep
#   install: ok
#   refused: CODE DETAIL        exit 2, nothing was renamed into place
#   failed: DETAIL              exit 1 after a rename. After failed: controls one
#                               more line says that leads may run without a daemon.
# A signal exits 2 before the first rename and 1 from it on.
# CODE is one of production-host, no-dev-config, no-dev-libdir, unsafe-dir,
# unsafe-file, not-sudo, stage, manifest, build-info, waiver, waiver-stale,
# unit-state, control-store, busy, legacy-rollback, leads-unknown, leads-would-end,
# interrupted, usage, self-test-as-root.
# POSIX sh only.

# shellcheck disable=SC2034  # deploy.sh carries the same names block; not every name is used in both
export LC_ALL=C
unset CDPATH ENV BASH_ENV
set -fu
umask 022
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
L_WITNESS_EXE=ataniq-witness-devlaunch # hostlayout dev WitnessExe
L_RENDER_EXE=ataniq-render-devlaunch # hostlayout dev RenderExe
L_RENDER_WITNESS_EXE=ataniq-render-witness-devlaunch # hostlayout dev RenderWitnessExe
L_DAEMON_UNIT=ataniq-dev-daemon.service # hostlayout dev DaemonUnit
L_DAEMON_USER=ataniqd-dev # hostlayout dev DaemonUser
K_DAEMON_STATE=/var/lib/ataniq-devlaunch-daemon # kit
L_HOME_UNIT=ataniq-dev-home.service # hostlayout dev HomeUnit
L_LAUNCHER_UNIT=ataniq-dev-launcher.service # hostlayout dev LauncherUnit
L_RENDER_UNIT=ataniq-dev-render.service # hostlayout dev RenderUnit
L_RENDER_WITNESS_UNIT=ataniq-dev-render-witness.service # hostlayout dev RenderWitnessUnit
L_RENDER_EGRESS_UNIT=ataniq-dev-render-egress.service # hostlayout dev RenderEgressUnit
L_START_WORDS='DEV LAUNCH MODE' # hostlayout dev StartLine
K_DEV_TAG=ataniq_devlaunch # kit
K_HELPER=ataniq-devlaunch-deploy # kit
K_STAGE=.cache/ataniq-devlaunch/stage # kit
K_SEAT_EXE=ataniq-seat # kit
K_SEAT_UNIT=ataniq-dev-seat.service # kit
K_SEAT_PATH=ataniq/cmd/ataniq-seat # kit
K_SEAT_PLATFORM=linux/amd64 # kit
K_INTAKE_EXE=ataniq-intake # kit
L_UNIT_PREFIX=ataniq-m2- # hostlayout dev UnitPrefix
K_END_LEADS=END-LEADS # kit
K_END_LEADS_TEXT='end the running leads' # kit
K_STATE=/var/lib/ataniq-devlaunch-seat # kit
K_JOURNAL=$K_STATE/journal # kit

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

# The twelve executables, in the order of every list and output line: the four
# dev ones, the three every build shares, the dev witness (a dev build too),
# the render broker and the render witness (dev builds too), then the release
# seat and the release intake (untagged, judged as a shared executable). The
# install addresses them by position (T_1 and H_1 on): a new one goes last.
EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_PROBE_EXE $L_HOOK_EXE $L_DESK_EXE $L_WITNESS_EXE $L_RENDER_EXE $L_RENDER_WITNESS_EXE $K_SEAT_EXE $K_INTAKE_EXE"
DEV_EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_WITNESS_EXE $L_RENDER_EXE $L_RENDER_WITNESS_EXE"
# The units, in the order of the restarts: the render witness before the render
# broker, which reaches it, and the egress proxy's service last. Only these
# services are queried or restarted; their socket units never are. The egress
# proxy's socket unit is not in the order because it holds the host port across
# a deploy, so that no other account can take the port while the service
# restarts.
UNITS_ORDER="$L_HOME_UNIT $L_LAUNCHER_UNIT $L_DAEMON_UNIT $K_SEAT_UNIT $L_RENDER_WITNESS_UNIT $L_RENDER_UNIT $L_RENDER_EGRESS_UNIT"
# The keys of the waiver's builds member, in their canonical order. The two
# shared executables keep their names there; the other six are the release
# names of the dev executables. The render pair (ataniq-render and
# ataniq-render-witness) is both or neither in a waiver: set-builds always
# writes it, and a waiver from before it has none.
BUILD_KEYS="ataniq-holder ataniq-home $L_HOOK_EXE ataniq-launcher $L_PROBE_EXE ataniq-render ataniq-render-witness ataniqd"
BUILD_PAIR="ataniq-render ataniq-render-witness"
# The UTC boundary enforced by internal/hostlayout.CheckSunset.
DEV_SUNSET=2027-01-30T00:00:00Z
# Seconds allowed before signed_at by the dev waiver loader.
DEV_CLOCK_SKEW=300
MAX_EPOCH=18446744073709551615
STAGE_MAX=268435456 MANIFEST_MAX=4096 DIGESTS_MAX=65536 WAIVER_MAX=16384
# The states that systemd defines.
LOAD_STATES='stub loaded not-found bad-setting error merged masked'
ACTIVE_STATES='active reloading inactive failed activating deactivating maintenance refreshing'
# The line that ends a listing of the managed units, printed only if it succeeded.
LEADS_END='leads: listed'
# The fixed forms of the three lines about the leads, after their first words.
# Every number has at most three digits and no leading zero.
HANDOVER_FORM='^format=[1-9][0-9]?[0-9]? auth=[1-9][0-9]?[0-9]?-[1-9][0-9]?[0-9]?$'
LEADS_FORM='^handed=(0|[1-9][0-9]?[0-9]?) reattached=(0|[1-9][0-9]?[0-9]?) closed=(0$|[1-9][0-9]?[0-9]?$)'
# The seconds that a starting daemon may take to take its leads back, before it
# writes its controls line: reattachAllBound of internal/leaddaemon.
LEADS_BACK_SECONDS=5

ME=deploy-root.sh
MODE='' SELFTEST=0 ROOT='' STAGE='' UNITS_FILE='' JOURNAL_FILE='' OWNER='' STAGE_OWNER=''
TMPS='' STDIR=''
# The first temporary executable disappears at the first installation rename.
first_copy=''
# Which read of the units' states is under way, for the self-test's
# query-failed-after: before the renames, or after the restarts.
UNIT_PHASE=before
# Whether the stage holds a valid K_END_LEADS.
END_LEADS=0

say() { printf '%s\n' "$@"; }
# Invoked by the EXIT trap on success, refusal, failure and signal.
# shellcheck disable=SC2329
cleanup() {
  for _f in $TMPS; do rm -f -- "$_f"; done
  TMPS=''
  [ -z "$STDIR" ] || rm -rf -- "$STDIR"
  STDIR=''
}
# Invoked by the signal trap.
# shellcheck disable=SC2329
interrupted() {
  if [ -z "$first_copy" ] || [ -e "$first_copy" ]; then refuse interrupted "before installation"; fi
  failed "interrupted during installation"
}
# refuse CODE DETAIL: nothing was renamed; every temporary file goes.
refuse() { say "refused: $*"; exit 2; }
# failed DETAIL: something was renamed into place already.
failed() { say "failed: $*"; exit 1; }
# failed_controls DETAIL: the daemon did not come up as it must. Its leads do not
# end with it.
failed_controls() {
  say "failed: controls $1" 'leads may run without a daemon, see "Ending a lead without the daemon" in the guide'
  exit 1
}
trap cleanup EXIT
trap 'interrupted' HUP INT TERM
usage() { say "refused: usage $ME check|install, or $ME --self-test [--root DIR --stage DIR [--units FILE] [--journal FILE] check|install]"; exit 2; }
# show PATH: the path as the host names it, without the self-test's root.
show() { _s=${1#"$ROOT"}; printf '%s' "${_s:-/}"; }
addtmp() { TMPS="$TMPS$NL$1"; }
helper_sha() { _h=$(sha256sum < "$0") || return 1; printf '%s' "${_h%% *}"; }

# The arguments.
if [ $# -eq 1 ] && { [ "$1" = check ] || [ "$1" = install ]; }; then
  MODE=$1
elif [ $# -ge 1 ] && [ "$1" = --self-test ]; then
  SELFTEST=1
  shift
  if [ $# -gt 0 ]; then
    while [ $# -gt 1 ]; do
      [ $# -ge 3 ] || usage
      case $1 in
        --root) [ -z "$ROOT" ] || usage; ROOT=$2 ;;
        --stage) [ -z "$STAGE" ] || usage; STAGE=$2 ;;
        --units) [ -z "$UNITS_FILE" ] || usage; UNITS_FILE=$2 ;;
        --journal) [ -z "$JOURNAL_FILE" ] || usage; JOURNAL_FILE=$2 ;;
        *) usage ;;
      esac
      shift 2
    done
    case $1 in check | install) MODE=$1 ;; *) usage ;; esac
    { [ -n "$ROOT" ] && [ -n "$STAGE" ]; } || usage
  fi
else
  usage
fi

# --- the judgments ------------------------------------------------------------

# judge_build dev|shared: the build information of the file on standard input,
# for the dev and the shared executables. A line is a line as grep -a splits
# the file. A tags line starts with "build", a tab and "-tags=". A dev
# executable needs at least one, and each is exactly the dev tag; a shared one
# has none. Prints ok or bad; any other kind is bad.
judge_build() {
  grep -a -- "^build$TAB" | awk -v tag="build$TAB-tags=" -v want="build$TAB-tags=$K_DEV_TAG" -v kind="$1" '
    index($0, tag) == 1 { n++; if ($0 != want) bad = 1 }
    END {
      if (kind == "dev") ok = (n > 0 && !bad)
      else if (kind == "shared") ok = (n == 0)
      else ok = 0
      print (ok ? "ok" : "bad")
    }'
}

# judge_seat FILE: prints ok or bad, and nothing else: whether FILE is the
# release seat, judged by its Go build information, found by the ELF section
# headers, and never by searching its bytes. FILE is read only with stat -c %s
# and od -A n -v -t u1 (with -j and -N), is never run, and every number read
# from it is checked against its size before it is used as an offset. It is ok
# only for an ELF64 executable of K_SEAT_PLATFORM (linux/amd64) with exactly one
# section .go.buildinfo (named in the section-name table) that holds the build
# information header, the Go version and the module information between the
# sentinels cmd/go writes, whose text has K_SEAT_PATH as its path, the module
# as its mod, one line each of -buildmode=exe, CGO_ENABLED=0, -trimpath=true and
# GOOS and GOARCH of K_SEAT_PLATFORM, and no -tags= line. See the README.
judge_seat() {
  case $1 in '' | -*) printf 'bad\n'; return 0 ;; esac
  _jz=$(stat -c %s -- "$1" 2>/dev/null) || { printf 'bad\n'; return 0; }
  case $_jz in '' | *[!0-9]*) printf 'bad\n'; return 0 ;; esac
  # The program reads the file by its path in JS_FILE, a few bytes at a time,
  # and compares the name of each section with .go.buildinfo, written in bytes.
  _jr=$(JS_FILE=$1 awk -v sz="$_jz" -v spath="$K_SEAT_PATH" -v plat="$K_SEAT_PLATFORM" '
    function fail() { print "bad"; exit }
    function rd(off, n, arr,   cmd, row, m, k, i, a) {
      split("", arr); k = 0
      cmd = "od -A n -v -t u1 -j " off " -N " n " \"$JS_FILE\" 2>/dev/null"
      while ((cmd | getline row) > 0) {
        m = split(row, a, " ")
        for (i = 1; i <= m; i++) {
          if (a[i] !~ /^[0-9]+$/ || a[i] + 0 > 255 || k >= n) { close(cmd); fail() }
          arr[k++] = a[i] + 0
        }
      }
      close(cmd)
      if (k != n) fail()
    }
    function le(arr, off, n,   v) { for (v = 0; n > 0; n--) v = v * 256 + arr[off + n - 1]; return v }
    function uv(arr, p, lim,   v, i) {
      for (v = i = 0; i < 3 && p + i < lim; i++) {
        v += (arr[p + i] % 128) * 128 ^ i
        if (arr[p + i] < 128) { UVN = i + 1; return v }
      }
      return -1
    }
    function same(arr, off, spec,   n, i, w) {
      n = split(spec, w, " ")
      for (i = 1; i <= n; i++) if (arr[off + i - 1] != w[i] + 0) return 0
      return 1
    }
    function text(cur, ln,   k) {
      if (ln == 1) { if (cur != "path\t" spath) fail(); return }
      if (ln == 2) { if (index(cur, "mod\t" modname "\t") != 1) fail(); return }
      if (index(cur, "path\t") == 1 || index(cur, "mod\t") == 1 || index(cur, "build\t-tags=") == 1) fail()
      for (k = 1; k <= 5; k++) if (index(cur, "build\t" key[k]) == 1) { if (cur == "build\t" key[k] val[k]) cnt[k]++; else fail() }
    }
    BEGIN {
      size = sz + 0; cm = index(spath, "/cmd/")
      if (size < 64 || size > 268435456 || plat != "linux/amd64" || cm < 2 || length(spath) <= cm + 4) fail()
      modname = substr(spath, 1, cm - 1)
      split(plat, pp, "/")
      split("-buildmode= CGO_ENABLED= -trimpath= GOOS= GOARCH=", key, " ")
      split("exe 0 true " pp[1] " " pp[2], val, " ")
      rd(0, 64, H)
      if (!same(H, 0, "127 69 76 70 2 1 1") || le(H, 16, 2) != 2 || le(H, 18, 2) != 62 || le(H, 20, 4) != 1 || le(H, 58, 2) != 64) fail()
      shnum = le(H, 60, 2); strndx = le(H, 62, 2); shoff = le(H, 40, 8)
      if (shnum < 1 || shnum > 128 || strndx >= shnum || shoff < 64 || shoff + 64 * shnum > size) fail()
      rd(shoff, 64 * shnum, S)
      nt = strndx * 64; nsz = le(S, nt + 32, 8); noff = le(S, nt + 24, 8)
      if (le(S, nt + 4, 4) != 3 || nsz < 1 || nsz > 65536 || noff + nsz > size) fail()
      rd(noff, nsz, N)
      for (i = 0; i < shnum; i++) {
        nm = le(S, i * 64, 4)
        for (e = nm; e < nsz && e < nm + 4096 && N[e] != 0; e++) ;
        if (e >= nsz || N[e] != 0) fail()
        if (e - nm == 13 && same(N, nm, "46 103 111 46 98 117 105 108 100 105 110 102 111")) { found++; bi = i }
      }
      bo = bi * 64; boff = le(S, bo + 24, 8); bsz = le(S, bo + 32, 8)
      if (found != 1 || le(S, bo + 4, 4) != 1 || bsz < 32 || bsz > 65536 || boff + bsz > size) fail()
      rd(boff, bsz, Z)
      v1 = uv(Z, 32, bsz); p = 32 + UVN
      if (!same(Z, 0, "255 32 71 111 32 98 117 105 108 100 105 110 102 58 8 2") || v1 < 4 || p + v1 > bsz || !same(Z, p, "103 111 49 46")) fail()
      for (i = p; i < p + v1; i++) if (Z[i] < 33 || Z[i] > 126) fail()
      p += v1; v2 = uv(Z, p, bsz); p += UVN
      if (v2 < 33 || p + v2 > bsz || Z[p + v2 - 17] != 10) fail()
      if (!same(Z, p, "48 119 175 12 146 116 8 2 65 225 193 7 230 214 24 230")) fail()
      if (!same(Z, p + v2 - 16, "249 50 67 49 134 24 32 114 0 130 66 16 65 22 216 242")) fail()
      for (i = p + 16; i <= p + v2 - 17; i++) {
        b = Z[i]
        if (b == 10) { text(cur, ++ln); cur = "" }
        else if (b == 9 || (b >= 32 && b <= 126)) cur = cur sprintf("%c", b)
        else fail()
      }
      for (k = 1; k <= 5; k++) if (cnt[k] != 1) fail()
      if (ln < 2) fail()
      print "ok"
    }') || _jr=bad
  case $_jr in ok) ;; *) _jr=bad ;; esac
  printf '%s\n' "$_jr"
}

# The check of the rewritten waiver: one awk program over OLD (standard input,
# the operand "-") and NEW. With mode=epoch it prints OLD's activation_epoch
# alone. With mode=check it builds, only to compare them, the bytes NEW must
# be: OLD with the epoch E replaced by E+1 (a digit string, never an awk
# number: doubles lose precision above 2^53) and the eight hash values of
# builds replaced by the installed ones, in the key order. OLD's builds holds
# the render pair or none of it: without it, the pair's two members are put in
# where the key order places them. It exits 0 only when NEW is exactly those
# bytes. It writes nothing.
WAIVER_AWK='
function count(s, t,   n, p) { n = 0; while ((p = index(s, t)) > 0) { n++; s = substr(s, p + length(t)) } return n }
function ishex(s) { return length(s) == 64 && s !~ /[^0-9a-f]/ }
function inc(s,   i, d, out, carry) {
  carry = 1; out = ""
  for (i = length(s); i >= 1; i--) {
    d = substr(s, i, 1) + carry
    if (d == 10) { d = 0; carry = 1 } else carry = 0
    out = d out
  }
  if (carry) out = "1" out
  return out
}
function epoch_of(s,   p, r, e, i, c) {
  if (count(s, ek) != 1) return ""
  p = index(s, ek); r = substr(s, p + length(ek)); e = ""
  for (i = 1; i <= 21; i++) { c = substr(r, i, 1); if (c !~ /^[0-9]$/) break; e = e c }
  if (length(e) < 1 || length(e) > 20) return ""
  if (length(e) > 1 && substr(e, 1, 1) == "0") return ""
  if (substr(r, length(e) + 1, 1) != "\"") return ""
  epos = p + length(ek)
  return e
}
BEGIN { nk = split(keys, k, " "); np = split(pair, pk, " "); ek = "\"activation_epoch\":\""; bk = "\"builds\":{\"" k[1] "\":\"" }
FNR == 1 { f++ }
f == 1 { oc++; old = $0; next }
f == 2 { nc++; new = $0; next }
END {
  if (mode == "epoch") { e = epoch_of(old); if (oc != 1 || e == "") exit 1; print e; exit 0 }
  if (oc != 1 || nc != 1) exit 1
  if (length(old) + 1 != oldsize || length(new) + 1 != newsize || newsize > maxsize) exit 1
  if (index(old, "\r") || index(new, "\r")) exit 1
  e = epoch_of(old); if (e == "") exit 1
  if (count(old, bk) != 1) exit 1
  bp = index(old, bk); if (bp < epos + length(e)) exit 1
  if (split(hashes, hv, " ") != nk || np != 2) exit 1
  # The pair in OLD: both members once, or neither.
  hp = count(old, "\"" pk[1] "\":\"")
  if (hp > 1 || count(old, "\"" pk[2] "\":\"") != hp) exit 1
  no = 0
  for (i = 1; i <= nk; i++) if (hp || (k[i] != pk[1] && k[i] != pk[2])) ok[++no] = i
  q = bp + length(bk)
  want = substr(old, 1, epos - 1) inc(e) substr(old, epos + length(e), q - epos - length(e))
  # The builds of OLD: its hashes, in its own key order, then release.
  for (j = 1; j <= no; j++) {
    sep = (j < no) ? "\",\"" k[ok[j + 1]] "\":\"" : "\",\"release\":\""
    if (!ishex(substr(old, q, 64))) exit 1
    if (substr(old, q + 64, length(sep)) != sep) exit 1
    q += 64 + length(sep)
  }
  # The builds of NEW: the eight installed hashes, in the key order, then release.
  for (i = 1; i <= nk; i++) {
    if (!ishex(hv[i])) exit 1
    want = want hv[i] ((i < nk) ? "\",\"" k[i + 1] "\":\"" : "\",\"release\":\"")
  }
  want = want substr(old, q)
  if (want != new) exit 1
}'
# waiver_awk MODE OLDSIZE NEWSIZE HASHES OPERAND...: the program above, with
# the keys of builds; OLD is its standard input.
waiver_awk() {
  _m=$1 _os=$2 _ns=$3 _hs=$4
  shift 4
  awk -v mode="$_m" -v maxsize="$WAIVER_MAX" -v keys="$BUILD_KEYS" -v pair="$BUILD_PAIR" -v oldsize="$_os" -v newsize="$_ns" -v hashes="$_hs" "$WAIVER_AWK" "$@" 2>/dev/null
}

# --- check --------------------------------------------------------------------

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

# safe_dir PATH: a real folder, the expected owner's, not writable by group or
# others, and so every ancestor up to the root.
safe_dir() {
  _p=$1
  while :; do
    if [ -L "$_p" ] || [ ! -d "$_p" ]; then refuse unsafe-dir "$(show "$_p")"; fi
    _st=$(stat -c '%u %a' -- "$_p") || refuse unsafe-dir "$(show "$_p")"
    _u=${_st% *} _m=${_st#* }
    if [ "$_u" != "$OWNER" ] || [ $((0$_m & 022)) -ne 0 ]; then refuse unsafe-dir "$(show "$_p")"; fi
    [ "$_p" != "${ROOT:-/}" ] || break
    _p=${_p%/*}
    [ -n "$_p" ] || _p=/
  done
}

# Use the same settled-state snapshot for the preflight and the restart list.
read_unit_states() {
  render_active=0
  UNIT_PHASE=before
  units=$UNITS_ORDER
  if [ "$MODE" = check ]; then units="$L_DAEMON_UNIT $K_SEAT_UNIT $L_RENDER_WITNESS_UNIT $L_RENDER_UNIT $L_RENDER_EGRESS_UNIT"; fi
  for _u in $units; do
    _s=$(unit_state "$_u")
    _r=$?
    [ "$_r" != 1 ] || refuse unit-state "$_u the state query failed"
    [ "$_r" = 0 ] || refuse unit-state "$_u the state query was incomplete"
    case $_s in
      'loaded active' | *' inactive' | *' failed') ;;
      *) refuse unit-state "$_u is $_s; deploy again when it has settled" ;;
    esac
    if [ "$_u" = "$L_DAEMON_UNIT" ]; then daemon_before=${_s#* }; fi
    if [ "$_u" = "$K_SEAT_UNIT" ] && [ "$_s" = 'loaded active' ] && [ "$daemon_before" = inactive ]; then
      refuse unit-state 'a running seat requires a running daemon'
    fi
    # The egress proxy is the render broker's executable and checks the same
    # waiver at its start, so its service counts as a render service here.
    if [ "$_s" = 'loaded active' ] && { [ "$_u" = "$L_RENDER_UNIT" ] || [ "$_u" = "$L_RENDER_WITNESS_UNIT" ] || [ "$_u" = "$L_RENDER_EGRESS_UNIT" ]; }; then
      render_active=1
    fi
    eval "B_$(printf '%s' "$_u" | tr -c 'a-z0-9\n' '_')=\$_s"
  done
}

# Compare the signing window, expiry and sunset to a single UTC clock read.
# The final install check reads the verified copy that is about to be renamed.
check_render_waiver() {
  [ "$W_STATE" = present ] || refuse waiver-stale "waiver absent"
  now=$(date -u +%Y-%m-%dT%H:%M:%SZ) || refuse waiver "cannot read the clock"
  reason=$(WAIVER_NOW="$now" awk -v sunset="$DEV_SUNSET" -v skew="$DEV_CLOCK_SKEW" '
    BEGIN { split("31 28 31 30 31 30 31 31 30 31 30 31", month_days) }
    # Seconds since the start of year zero, or -1 for an invalid timestamp.
    function seconds(s,    shape,y,m,d,h,min,sec,leap,days,i) {
      shape = s
      gsub(/[0-9]/, "0", shape)
      if (shape != "0000-00-00T00:00:00Z") return -1
      y = substr(s,1,4)+0; m = substr(s,6,2)+0; d = substr(s,9,2)+0
      h = substr(s,12,2)+0; min = substr(s,15,2)+0; sec = substr(s,18,2)+0
      if (m < 1 || m > 12 || h > 23 || min > 59 || sec > 59) return -1
      leap = y%4 == 0 && (y%100 != 0 || y%400 == 0)
      if (d < 1 || d > month_days[m] + (m == 2 && leap)) return -1
      days = 365*y + int((y+3)/4) - int((y+99)/100) + int((y+399)/400)
      for (i = 1; i < m; i++) days += month_days[i]
      if (m > 2) days += leap
      return ((days+d-1)*24+h)*3600 + min*60 + sec
    }
    function member(key,    a) {
      if (split($0, a, "\"" key "\"[[:space:]]*:") != 2 ||
          substr(a[2],1,1) != "\"" || substr(a[2],22,1) != "\"") return -1
      return seconds(substr(a[2],2,20))
    }
    {
      if (NR > 1) bad = "expected a single waiver line"
      else if ((end = member("not_after")) < 0) bad = "cannot read not_after"
      else if ((signed = member("signed_at")) < 0) bad = "cannot read signed_at"
      if (bad) exit
    }
    END {
      if (bad || NR != 1) { print (bad ? bad : "expected a single waiver line"); exit 1 }
      now = seconds(ENVIRON["WAIVER_NOW"])
      if (now < 0) { print "cannot read the clock"; exit 1 }
      if (now < signed-skew) print "waiver not yet valid"
      else if (now >= end) print "not_after reached"
      else if (now >= seconds(sunset)) print "dev sunset reached"
    }' < "${1:-$L_WAIVER}") || refuse waiver "${reason:-cannot read the waiver}"
  [ -z "$reason" ] || refuse waiver-stale "$reason"
}

do_check() {
  for _m in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    # Escape newlines in ls output so command substitution preserves evidence of an entry.
    if QUOTING_STYLE=escape marker_hit "${_m%%:*}" "${_m#*:}"; then refuse production-host "${_m#*:}"; fi
  done
  if [ ! -e "$L_CONFIG" ] && [ ! -L "$L_CONFIG" ]; then refuse no-dev-config "$(show "$L_CONFIG")"; fi
  if [ ! -e "${L_DIGESTS%/*}" ] && [ ! -L "${L_DIGESTS%/*}" ]; then refuse no-dev-config "$(show "${L_DIGESTS%/*}")"; fi
  if [ ! -e "$L_LIB" ] && [ ! -L "$L_LIB" ]; then refuse no-dev-libdir "$(show "$L_LIB")"; fi
  for _d in "$L_CONFIG" "${L_DIGESTS%/*}" "$L_LIB"; do safe_dir "$_d"; done
  read_unit_states
  if [ "$MODE" = install ] || [ "$render_active" = 1 ]; then
    W_STATE=absent
    if [ -e "$L_WAIVER" ] || [ -L "$L_WAIVER" ]; then
      W_STATE=present
      _s=$(stat -c '%u %h %a %s' -- "$L_WAIVER") || _s=bad
      { [ -f "$L_WAIVER" ] && [ ! -L "$L_WAIVER" ] && pin_ok "$_s" "$WAIVER_MAX"; } || refuse unsafe-file "$(show "$L_WAIVER")"
      W_MODE=$(stat -c %a -- "$L_WAIVER") || refuse unsafe-file "$(show "$L_WAIVER")"
    fi
    [ "$render_active" = 0 ] || check_render_waiver
  fi
  # Install checks again after the candidate-specific rollback refusals.
  if [ "$MODE" = check ]; then
    check_control_store
    leads_look || refuse leads-unknown "$LEADS_UNREAD"
  fi
  say 'check: ok'
  [ "$MODE" != check ] || say "leads before $LEADS_N"
}

# --- install ------------------------------------------------------------------

# stat_ok STAT CAP: STAT is "OWNER LINKS SIZE" of a staged file.
staged_ok() {
  set -- $1 "$2"
  [ "$#" = 4 ] && [ "$1" = "$STAGE_OWNER" ] && [ "$2" = 1 ] && [ "$3" -le "$4" ]
}
# pin_ok STAT CAP: STAT is "OWNER LINKS MODE SIZE" of a pin file.
pin_ok() {
  set -- $1 "$2"
  [ "$#" = 5 ] && [ "$1" = "$OWNER" ] && [ "$2" = 1 ] && [ $((0$3 & 07133)) -eq 0 ] && [ "$4" -le "$5" ]
}

# unit_parse RC OUTPUT: the judgment of one state query. It prints "LOADSTATE
# ACTIVESTATE" and returns 0 only when RC is 0 and OUTPUT is exactly two lines,
# one LoadState=V and one ActiveState=W, in either order, V and W each one of
# the states systemd defines. It returns 1 (the query failed) when RC is not 0,
# and 2 (the query was incomplete) for any other OUTPUT: a missing, repeated or
# unknown key, a value outside the lists, an extra line. It prints nothing then.
unit_parse() {
  [ "$1" = 0 ] || return 1
  _up=$(printf '%s\n' "$2" | awk -v loads="$LOAD_STATES" -v actives="$ACTIVE_STATES" '
    BEGIN {
      nl = split(loads, lv, " ")
      na = split(actives, av, " ")
      for (i = 1; i <= nl; i++) okl[lv[i]] = 1
      for (i = 1; i <= na; i++) oka[av[i]] = 1
    }
    { n++
      if (index($0, "LoadState=") == 1) { l++; lval = substr($0, 11); if (!(lval in okl)) bad = 1 }
      else if (index($0, "ActiveState=") == 1) { a++; aval = substr($0, 13); if (!(aval in oka)) bad = 1 }
      else bad = 1
    }
    END { if (n != 2 || l != 1 || a != 1 || bad) exit 1; print lval, aval }') || return 2
  say "$_up"
}

# unit_sim UNIT: the self-test's simulation of one query, from the first line of
# the units file whose first field is UNIT. It sets SIM_RC (the exit status the
# query would have) and SIM_OUT (what it would print). No line is a unit systemd
# does not know; a units file that cannot be read fails every query.
unit_sim() {
  SIM_RC=0 SIM_OUT="LoadState=not-found${NL}ActiveState=inactive"
  [ -n "$UNITS_FILE" ] || return 0
  if [ ! -f "$UNITS_FILE" ] || [ ! -r "$UNITS_FILE" ]; then SIM_RC=1 SIM_OUT=''; return 0; fi
  _uv=$(awk -v u="$1" -v ph="$UNIT_PHASE" '
    { c1 = $1; c2 = $2; c3 = $3 }
    c1 == u { f = 1
      if (NF == 3) print "ok", c2, c3
      else if (NF == 2 && c2 == "query-partial") print "partial"
      else if (NF == 2 && c2 == "query-twice") print "twice"
      else if (NF == 2 && c2 == "query-failed-after" && ph == "before") print "ok loaded active"
      else print "fail"
      exit
    }
    END { if (!f) print "none" }' "$UNITS_FILE") || _uv=fail
  case $_uv in
    none) ;;
    partial) SIM_OUT='LoadState=loaded' ;;
    twice) SIM_OUT="LoadState=loaded${NL}ActiveState=active${NL}ActiveState=active" ;;
    'ok '*)
      set -- $_uv
      SIM_OUT="LoadState=$2${NL}ActiveState=$3" ;;
    *) SIM_RC=1 SIM_OUT='' ;;
  esac
  return 0
}

# Only a loaded, active main process can supply startup evidence.
invocation_parse() {
  awk '
    /^LoadState=loaded$/ { l++ }
    /^ActiveState=active$/ { a++ }
    /^MainPID=[1-9][0-9]*$/ { p++; pid=substr($0,9) }
    /^InvocationID=[0-9a-f]+$/ { i++; id=substr($0,14) }
    END {
      if (NR!=4 || l!=1 || a!=1 || p!=1 || i!=1 || length(id)!=32 || id ~ /^0+$/) exit 1
      print id, pid
    }'
}

# unit_state UNIT [invocation]: prints "LOADSTATE ACTIVESTATE" (or the
# daemon invocation ID and main PID for a separate identity check).
# The ordinary query returns 0 on success or returns 1
# (the query failed) or 2 (it was incomplete), as unit_parse does, for the one
# query: systemctl's, or the self-test's simulation of it. A query that went
# wrong is never taken for a unit that is not there.
unit_state() {
  _identity=${2-}
  if [ "$SELFTEST" = 1 ]; then
    unit_sim "$1"
    _uo=$SIM_OUT _ur=$SIM_RC
    if [ "$_identity" = invocation ]; then
      _id=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
      if [ "$UNIT_PHASE" = after ]; then _id=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb; fi
      _uo="$_uo${NL}InvocationID=$_id${NL}MainPID=123"
    fi
  else
    if [ "$_identity" = invocation ]; then set -- -p InvocationID -p MainPID "$1"; fi
    _uo=$(timeout --kill-after=1 5 systemctl show -p LoadState -p ActiveState "$@" 2>/dev/null)
    _ur=$?
  fi
  if [ "$_identity" = invocation ]; then
    [ "$_ur" = 0 ] && printf '%s\n' "$_uo" | invocation_parse
    return
  fi
  unit_parse "$_ur" "$_uo"
}

# The set-builds runs: the freshly copied daemon, the eight hashes in the
# order of its usage line. In root mode it runs as the lead's own user, never as
# root, with no new privileges, an empty environment and a time limit; its
# standard input and output are the files root opened for it.
set_builds_root() (
  cd / && env -i PATH=/usr/bin:/bin LC_ALL=C timeout 30 setpriv --reuid="$SUDO_UID" --regid="$SUDO_GID" --clear-groups --no-new-privs -- "$1" activation set-builds --ataniqd "$2" --ataniq-holder "$3" --ataniq-launcher "$4" --ataniq-probe "$5" --ataniq-hook "$6" --ataniq-home "$7" --ataniq-render "$8" --ataniq-render-witness "$9"
)
set_builds_self() (
  timeout 30 "$1" activation set-builds --ataniqd "$2" --ataniq-holder "$3" --ataniq-launcher "$4" --ataniq-probe "$5" --ataniq-hook "$6" --ataniq-home "$7" --ataniq-render "$8" --ataniq-render-witness "$9"
)

# candidate_run FILE ARG: probe only a verified candidate copy, with the lead's
# privileges.
candidate_run() (
  if [ "$SELFTEST" = 1 ]; then
    timeout --kill-after=5 30 "$1" "$2"
  else
    cd / && env -i PATH=/usr/bin:/bin LC_ALL=C timeout --kill-after=5 30 setpriv --reuid="$SUDO_UID" --regid="$SUDO_GID" --clear-groups --no-new-privs -- "$1" "$2"
  fi
)

# The scratch kit fixes state_dir in dev.names. Its ancestors are system
# directories. Check them in order before looking into the daemon's state.
check_legacy_gate() {
  for dir in var var/lib "${K_DAEMON_STATE#/}"; do
    marker_hit file "$dir" || return 0
    if [ -L "$ROOT/$dir" ] || [ ! -d "$ROOT/$dir" ]; then
      refuse legacy-rollback "cannot check the gate state folder"
    fi
  done
  marker_hit file "${K_DAEMON_STATE#/}/gate" || return 0
  # The daemon owns the gate entry. find -P checks it and its immediate
  # children without following links, including a dangling enrollment marker.
  entry=$(cd "$ROOT$K_DAEMON_STATE" && find -P gate -maxdepth 1 \
    \( -path gate ! -type d -o -name keys.log -o -name keys.enrolled \) -print -quit) ||
    refuse legacy-rollback "cannot check the gate state folder"
  case $entry in
    '') ;;
    gate) refuse legacy-rollback "cannot check the gate state folder" ;;
    *) refuse legacy-rollback "the seat gate holds ${entry##*/}" ;;
  esac
}

# A missing journal has no marker. Refuse an uncheckable path, including a
# link in place of a folder. As for gate, never follow a service-owned link.
has_key_add() {
  _ka_parent=${1%/*}
  _ka_journal=${1##*/}
  for _ka_dir in var var/lib "${_ka_parent#/}"; do
    marker_hit file "$_ka_dir" || return 1
    if [ -L "$ROOT/$_ka_dir" ] || [ ! -d "$ROOT/$_ka_dir" ] || [ ! -x "$ROOT/$_ka_dir" ]; then
      refuse legacy-rollback "$2"
    fi
  done
  marker_hit file "${1#/}" || return 1
  _ka_entry=$(cd "$ROOT$_ka_parent" && find -P "$_ka_journal" -maxdepth 1 \
    \( -path "$_ka_journal" \( ! -type d -o ! -executable \) -o -name key-add.used \) -print -quit 2>/dev/null) ||
    refuse legacy-rollback "$2"
  [ "$_ka_entry" != "$_ka_journal" ] || refuse legacy-rollback "$2"
  [ -n "$_ka_entry" ]
}

# Keep root out of the journal and pin contents. Check only fixed metadata,
# without following service-owned links. A live v2 pin is one line, 200
# bytes plus the decimal inode. A clean seal adds the clock and a digest.
control_store_ok() (
  for part in var var/lib "${K_DAEMON_STATE#/}"; do
    if ! marker_hit file "$part"; then [ "$daemon_before" = inactive ]; exit; fi
    [ ! -L "$ROOT/$part" ] && [ -d "$ROOT/$part" ] || exit 1
    if [ "$part" != "${K_DAEMON_STATE#/}" ]; then safe_dir "$ROOT/$part"; fi
  done
  cd "$ROOT$K_DAEMON_STATE" || exit 1
  entry=$(timeout --kill-after=1 5 find -P . -mindepth 1 -maxdepth 1 -printf x -quit) || exit 1
  if [ -z "$entry" ]; then [ "$daemon_before" = inactive ]; exit; fi
  # Resolve the kit account independently of the tree. First deploy can
  # precede account creation. Self-tests use only the sample owner's UID.
  if [ "$SELFTEST" = 1 ]; then
    uid=$OWNER
  else
    uid=$(timeout --kill-after=1 5 id -u "$L_DAEMON_USER") || exit 1
  fi
  case $uid in '' | 0* | *[!0-9]*) exit 1 ;; esac
  # Traverse only control, and emit no variable names or file data.
  meta=$(timeout --kill-after=1 5 find -P . -maxdepth 2 \
    \( -path . -o -path ./control -o -path ./gate -o -path ./control.pin \
       -o -path ./control.pin.tmp -o -path ./control/control.v1.jsonl \
       -o -path ./control/control.v1.jsonl.tmp \) -printf '%p %y %U %m %n %s %i\n' , \
    ! -path . ! -path ./control -prune) || exit 1
  printf '%s\n' "$meta" | awk -v active="$daemon_before" -v uid="$uid" '
    { path=$1; kind=$2; owner=$3; mode=$4; links=$5; size=$6; inode=$7 }
    NF!=7 || owner!=uid { exit 1 }
    path=="." || path=="./control" || path=="./gate" {
      if (kind!="d" || mode!="700") exit 1
      dirs++; next
    }
    kind!="f" || mode!="600" || links!=1 { exit 1 }
    path=="./control.pin" && size<=524288 { pin++; bytes=size; next }
    path=="./control/control.v1.jsonl" && size>0 && size<=268435456 && inode~/^[0-9]+$/ {
      journal++; live=200+length(inode); next
    }
    { exit 1 }
    END {
      if (dirs!=3 || pin!=1 || journal!=1) exit 1
      # cleanValue adds a clock with at least one band (>=61 bytes),
      # a 64-byte digest and two newlines. Only value fits a live run.
      if (active=="active" ? bytes!=live : bytes<live+127) exit 1
    }'
)

check_control_store() {
  # In install mode give the candidate-specific rollback checks precedence.
  [ "$daemon_before" != failed ] || refuse unit-state "$L_DAEMON_UNIT has failed"
  control_store_ok >/dev/null 2>&1 || refuse control-store 'missing or unsafe managed control store; preserve state for owner review'
}

# daemon_lines ID PID WORD: the daemon's log lines that start with WORD, one of
# managed-controls, managed-handover and managed-leads. Restrict journal evidence
# to this boot and to the main process PID of the invocation ID. Two matching
# records suffice to reject duplicates or an observed server exit.
daemon_lines() {
  if [ "$SELFTEST" = 1 ]; then
    [ -n "$JOURNAL_FILE" ] && awk -v key="$1 $2 " -v word="ataniqd: $3" '
      index($0,key word)==1 { print substr($0,length(key)+1); if (++n==2) exit }
    ' "$JOURNAL_FILE"
  else
    timeout --kill-after=1 3 journalctl -q -b --no-pager -o cat -n 2 \
      "_SYSTEMD_UNIT=$L_DAEMON_UNIT" "_SYSTEMD_INVOCATION_ID=$1" "_PID=$2" _TRANSPORT=stdout \
      --grep="^ataniqd: $3" 2>/dev/null
  fi
}

controls_ready() {
  current=$(unit_state "$L_DAEMON_UNIT" invocation) || return 1
  [ "${current% *}" != "${previous% *}" ] || return 1
  attempt=0
  while [ "$attempt" -lt $((10 + LEADS_BACK_SECONDS)) ]; do
    evidence=$(daemon_lines "${current% *}" "${current#* }" managed-controls)
    result=$?
    if [ -n "$evidence" ]; then
      [ "$result" = 0 ] &&
        [ "$evidence" = 'ataniqd: managed-controls journal=ready desk=ready admin=ready seat_gate=ready' ] &&
        confirmed=$(unit_state "$L_DAEMON_UNIT" invocation) && [ "$confirmed" = "$current" ]
      return
    fi
    [ "$SELFTEST" = 0 ] && [ "$result" -le 1 ] || return 1
    attempt=$((attempt + 1))
    sleep 1
  done
  return 1
}

# --- the leads ----------------------------------------------------------------

LEADS_UNREAD='the managed units cannot be listed, or the answer is not understood; so a lead may be running'

# leads_sim: the self-test's simulation of the listing, from the units file.
leads_sim() {
  if [ -n "$UNITS_FILE" ]; then
    [ -f "$UNITS_FILE" ] && [ -r "$UNITS_FILE" ] || return 1
    awk -v pre="$L_UNIT_PREFIX" -v ph="$UNIT_PHASE" -v endl="$LEADS_END" '
      { c1 = $1; c2 = $2; state = $3 }
      c1 == "leads" && (c2 == "query-failed" || (c2 == "query-failed-after" && ph == "after")) { rc = 1 }
      c1 == "leads" && c2 == "query-partial" { cut = 1 }
      c1 == "leads" && c2 == "raw" { print substr($0, 11) }
      index(c1, pre) == 1 {
        if (ph == "after" && NF == 4) state = $4
        if (state != "gone") print c1, c2, state, "sample", "a sample unit"
      }
      END { if (!rc && !cut) print endl; exit rc }' "$UNITS_FILE"
  else
    say "$LEADS_END"
  fi
}

# leads_query: every managed unit that systemd has loaded, whatever its state,
# and then the end line, which only a listing that succeeded prints.
leads_query() {
  if [ "$SELFTEST" = 1 ]; then
    leads_sim
  else
    timeout --kill-after=1 5 systemctl list-units --all --full --plain --no-legend --no-pager "$L_UNIT_PREFIX*" 2>/dev/null &&
      say "$LEADS_END"
  fi
}

# leads_parse: the judgment of a listing on standard input. It prints the number
# of loaded units, the number of leads, the number of the other loaded holder
# units, whose leads are closing, and the name of each lead's holder unit.
# A lead is a holder unit that is not closing or ended (deactivating, inactive,
# failed). It fails for any line that is not NAME LOAD ACTIVE SUB with the name
# of a managed unit and states that systemd defines, for a name that is there
# twice, and unless the end line is there once and last. A name that systemd only
# remembers (not-found inactive) is not loaded.
leads_parse() {
  awk -v pre="$L_UNIT_PREFIX" -v endl="$LEADS_END" -v loads="$LOAD_STATES" -v actives="$ACTIVE_STATES" '
    BEGIN {
      nl = split(loads, lv, " "); for (i = 1; i <= nl; i++) okl[lv[i]] = 1
      na = split(actives, av, " "); for (i = 1; i <= na; i++) oka[av[i]] = 1
    }
    ended { bad = 1 }
    $0 == endl { ended = 1; next }
    {
      unit = $1; loaded = $2; active = $3
      stem = substr(unit, length(pre) + 1, 32); kind = substr(unit, length(pre) + 33)
      if (NF < 4 || index(unit, pre) != 1 || length(stem) != 32 || stem ~ /[^0-9a-f]/ ||
          (kind != "-holder.service" && kind != "-workload.service") || !(loaded in okl) || !(active in oka) || seen[unit]++) { bad = 1; next }
      if (loaded == "not-found" && active == "inactive") next
      units++
      if (kind != "-holder.service") next
      if (active == "deactivating" || active == "inactive" || active == "failed") closing++
      else { n++; names = names " " unit }
    }
    END { if (bad || !ended) exit 1; print (units + 0) " " (n + 0) " " (closing + 0) names }'
}

# leads_look: one look at the managed units. It sets LEADS_UNITS, LEADS_N,
# LEADS_CLOSING and LEADS_NAMES, or fails when the answer is not understood.
LEADS_UNITS=0 LEADS_N=0 LEADS_CLOSING=0 LEADS_NAMES=''
leads_look() {
  _ll=$(leads_query) || return 1
  _ll=$(printf '%s\n' "$_ll" | leads_parse) || return 1
  # shellcheck disable=SC2086
  set -- $_ll
  LEADS_UNITS=$1 LEADS_N=$2 LEADS_CLOSING=$3
  shift 3
  LEADS_NAMES="$*"
}

# handover_parse WORDS: one line WORDS and HANDOVER_FORM on standard input, or
# the same line more than once. It prints the format, the first and the last
# number of the range. Two different lines and every other text fail.
handover_parse() {
  awk -v words="$1 " -v form="$HANDOVER_FORM" '
    NR == 1 { line = $0 }
    ($0 "") != (line "") { bad = 1 }
    END {
      rest = substr(line, length(words) + 1)
      if (NR < 1 || bad || index(line, words) != 1 || rest !~ form) exit 1
      split(rest, v, /[^0-9]+/)
      if (v[3] + 0 > v[4] + 0) exit 1
      print v[2], v[3], v[4]
    }'
}

# candidate_handover: sets LEADS_NEW to what the verified candidate says of
# itself, exactly one line, or fails.
candidate_handover() {
  LEADS_NEW=''
  line=$(mktemp "$L_LIB/.help.XXXXXX") || refuse stage "cannot capture the candidate's lead-handover line"
  addtmp "$line"
  (ulimit -f 128 && candidate_run "$T_1" lead-handover) </dev/null > "$line" 2>/dev/null 9<&-
  line_rc=$?
  { line_text=$(head -c 129 < "$line"); } 2>/dev/null
  line_size=$(stat -c %s -- "$line") || line_size=0
  line_len=${#line_text}
  rm -f -- "$line" || refuse stage "cannot remove the candidate's lead-handover line"
  [ "$line_rc" = 0 ] && [ "$line_size" = $((line_len + 1)) ] || return 1
  case $line_text in *"$NL"*) return 1 ;; esac
  LEADS_NEW=$(printf '%s\n' "$line_text" | handover_parse lead-handover)
}

# leads_plan: sets LEADS_PLAN, and with end LEADS_WHY, from the look. The plan is
# end until everything that keep needs is shown.
LEADS_PLAN=none LEADS_WHY=''
leads_plan() {
  LEADS_PLAN=none
  [ "$LEADS_UNITS" != 0 ] || return 0
  LEADS_PLAN=end
  LEADS_WHY='the daemon does not run'
  [ "$daemon_before" = active ] || return 0
  LEADS_WHY='no dev waiver is installed, so the restart is not a planned one'
  [ -n "$NEW_W" ] || return 0
  LEADS_WHY='the running daemon has no managed-handover line that can be used'
  LEADS_OLD=$(daemon_lines "${previous% *}" "${previous#* }" managed-handover) || return 0
  LEADS_OLD=$(printf '%s\n' "$LEADS_OLD" | handover_parse 'ataniqd: managed-handover') || return 0
  LEADS_WHY='the candidate prints no lead-handover line that can be used'
  candidate_handover || return 0
  LEADS_WHY='the candidate cannot take back every lead of the running daemon'
  # shellcheck disable=SC2086
  set -- $LEADS_OLD $LEADS_NEW
  if [ "$#" = 6 ] && [ "$1" = "$4" ] && [ "$5" -le "$2" ] && [ "$6" -ge "$3" ]; then LEADS_PLAN=keep; fi
}

# leads_build: prints same only if the candidate's holder, probe and hook are the
# installed ones, byte for byte.
leads_build() {
  for _x in "$H_2 $L_HOLDER_EXE" "$H_5 $L_PROBE_EXE" "$H_6 $L_HOOK_EXE"; do
    _f=$L_LIB/${_x#* }
    if [ -L "$_f" ] || [ ! -f "$_f" ]; then say differs; return; fi
    _c=$(sha256sum < "$_f" 2>/dev/null) || _c=''
    if [ "${_c%% *}" != "${_x%% *}" ]; then say differs; return; fi
  done
  say same
}

# leads_count: the numbers of one managed-leads line on standard input: handed,
# reattached, closed.
leads_count() {
  awk -v words='ataniqd: managed-leads ' -v form="$LEADS_FORM" '
    { line = $0 }
    END {
      rest = substr(line, length(words) + 1)
      if (NR != 1 || index(line, words) != 1 || rest !~ form) exit 1
      split(rest, v, /[^0-9]+/)
      if (v[3] + 0 > v[2] + 0) exit 1
      print v[2], v[3], v[4]
    }'
}

leads_failed() { failed "leads ended, or are not shown to run on: $1; the programs stay installed"; }

# leads_after: what became of the leads, once the new daemon's controls line is
# there. The daemon writes its managed-leads line before that one.
leads_after() {
  attempt=0
  while :; do
    evidence=$(daemon_lines "${current% *}" "${current#* }" managed-leads)
    result=$?
    if [ -n "$evidence" ] || [ "$SELFTEST" = 1 ] || [ "$attempt" -ge 2 ]; then break; fi
    attempt=$((attempt + 1))
    sleep 1
  done
  [ "$result" -le 1 ] || leads_failed "the daemon's log cannot be read"
  if [ -z "$evidence" ]; then
    [ "$LEADS_PLAN" != keep ] || leads_failed 'the daemon wrote no managed-leads line'
    say 'leads after no-line'
    return 0
  fi
  counts=$(printf '%s\n' "$evidence" | leads_count) || leads_failed "the daemon's managed-leads line is not understood"
  # shellcheck disable=SC2086
  set -- $counts
  say "leads after reattached $2 closed $3"
  [ "$LEADS_PLAN" = keep ] || return 0
  [ "$3" -le "$LEADS_CLOSING" ] || leads_failed "the daemon closed $3"
  held=$LEADS_NAMES
  [ "$2" -ge "$LEADS_N" ] || leads_failed "the daemon took back $2 of $LEADS_N"
  leads_look || leads_failed 'the managed units cannot be listed after the restart'
  gone=0
  for _u in $held; do
    case " $LEADS_NAMES " in *" $_u "*) ;; *) gone=$((gone + 1)) ;; esac
  done
  [ "$gone" = 0 ] || leads_failed "$gone holder unit(s) are gone or closing"
  confirmed=$(unit_state "$L_DAEMON_UNIT" invocation) && [ "$confirmed" = "$current" ] ||
    leads_failed 'the daemon changed while the leads were counted'
}

# --- install, the steps -------------------------------------------------------

do_install() {
  do_check

  # The stage.
  if [ "$SELFTEST" = 1 ]; then
    STG=$STAGE
    if [ -L "$STG" ] || [ ! -d "$STG" ]; then refuse stage "the stage is not a folder"; fi
  else
    _pw=$(getent passwd "$SUDO_USER") || refuse not-sudo "no account $SUDO_USER"
    _home=$(printf '%s\n' "$_pw" | cut -d: -f6)
    [ "$(printf '%s\n' "$_pw" | cut -d: -f3)" = "$SUDO_UID" ] || refuse not-sudo "the account's uid is not SUDO_UID"
    case $_home in /*) ;; *) refuse stage "the home folder is not absolute" ;; esac
    STG=$_home/$K_STAGE
    _p=$_home
    for _c in $(printf '%s' "$K_STAGE" | tr / ' '); do
      _p=$_p/$_c
      if [ -L "$_p" ] || [ ! -d "$_p" ]; then refuse stage "$_p is not a folder"; fi
    done
  fi
  cd -P -- "$STG" 2>/dev/null || refuse stage "cannot enter the stage"
  _st=$(stat -c '%u %a' .) || refuse stage "cannot read the stage"
  if [ "${_st% *}" != "$STAGE_OWNER" ] || [ $((0${_st#* } & 022)) -ne 0 ]; then
    refuse stage "the stage is not the lead's alone"
  fi
  _end=''
  if [ -e "./$K_END_LEADS" ] || [ -L "./$K_END_LEADS" ]; then _end=$K_END_LEADS; fi
  _want=$(printf '%s\n' MANIFEST $EXES $_end | sort)
  _got=$(ls -A -q . | sort)
  [ "$_got" = "$_want" ] || refuse stage "the stage holds other entries than the manifest and the twelve executables"
  for _n in MANIFEST $EXES $_end; do
    _cap=$STAGE_MAX
    if [ "$_n" = MANIFEST ] || [ "$_n" = "$K_END_LEADS" ]; then _cap=$MANIFEST_MAX; fi
    if [ -L "./$_n" ] || [ ! -f "./$_n" ]; then refuse stage "$_n is not a regular file"; fi
    _s=$(stat -c '%u %h %s' -- "./$_n") || refuse stage "cannot read $_n"
    staged_ok "$_s" "$_cap" || refuse stage "$_n is not the lead's, has another link or is too large"
  done
  # The stage is the lead's, who can change a file after its check. So the reads
  # below end after a time and a number of bytes.
  # The last file's size counts the bytes that a shell variable cannot hold.
  if [ -n "$_end" ]; then
    _len=${#K_END_LEADS_TEXT}
    _c=$(timeout 5 head -c 64 -- "./$_end" 2>/dev/null && echo .) && [ "$_c" = "$K_END_LEADS_TEXT$NL." ] &&
      [ "${_s##* }" = $((_len + 1)) ] || refuse stage "$_end does not hold its one fixed content"
    END_LEADS=1
  fi

  # The manifest: read once, then held.
  MAN=$(timeout 5 head -c "$MANIFEST_MAX" -- ./MANIFEST && echo .) || refuse manifest "cannot read it"
  MAN=${MAN%.}
  HASHES=$(printf '%s' "$MAN" | awk -v names="$EXES" '
    BEGIN { n = split(names, want, " ") }
    { h = substr($0, 1, 64)
      if (NR > n || length($0) != 66 + length(want[NR]) || h ~ /[^0-9a-f]/ || substr($0, 65, 2) != "  " || substr($0, 67) != want[NR]) bad = 1
      out = out (NR > 1 ? " " : "") h }
    END { if (NR != n || bad) print "bad"; else print out }')
  [ "$HASHES" != bad ] || refuse manifest "not the twelve lines HEX  NAME of the executables, in order"
  _rebuilt='' _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    _h=$(printf '%s\n' "$HASHES" | cut -d' ' -f"$_i")
    _rebuilt="$_rebuilt$_h  $_n$NL"
  done
  [ "$_rebuilt" = "$MAN" ] || refuse manifest "not exactly the twelve lines"

  # The executables, each into a temporary file of the dev folder.
  _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    _h=$(printf '%s\n' "$HASHES" | cut -d' ' -f"$_i")
    _t=$(mktemp "$L_LIB/.$_n.XXXXXX") || refuse stage "cannot make a temporary file for $_n"
    addtmp "$_t"
    cp -P -- "./$_n" "$_t" 2>/dev/null || refuse stage "cannot copy $_n"
    if [ -L "$_t" ] || [ ! -f "$_t" ]; then refuse stage "the copy of $_n is not a regular file"; fi
    _c=$(sha256sum < "$_t") || refuse stage "cannot hash $_n"
    [ "${_c%% *}" = "$_h" ] || refuse stage "$_n does not have the manifest's hash"
    # The build information, of the copy and never of the staged file. The
    # seat is judged by its Go build information section; the others, which a
    # test may stand in for with a script, by the lines of their build
    # information.
    if [ "$_n" = "$K_SEAT_EXE" ]; then
      [ "$(judge_seat "$_t")" = ok ] || refuse build-info "$_n"
    else
      _k=shared
      case " $DEV_EXES " in *" $_n "*) _k=dev ;; esac
      [ "$(judge_build "$_k" < "$_t")" = ok ] || refuse build-info "$_n"
    fi
    chmod 0755 "$_t" || refuse stage "cannot set the mode of $_n"
    if [ "$SELFTEST" = 0 ]; then chown root:root -- "$_t" || refuse stage "cannot set the owner of $_n"; fi
    eval "T_$_i=\$_t H_$_i=\$_h"
  done

  # The pins (the owner's rulings of 2026-12-01), still before any rename.
  D_MODE=644
  if [ -e "$L_DIGESTS" ] || [ -L "$L_DIGESTS" ]; then
    _s=$(stat -c '%u %h %a %s' -- "$L_DIGESTS") || _s=bad
    { [ -f "$L_DIGESTS" ] && [ ! -L "$L_DIGESTS" ] && pin_ok "$_s" "$DIGESTS_MAX"; } || refuse unsafe-file "$(show "$L_DIGESTS")"
    D_MODE=$(stat -c %a -- "$L_DIGESTS") || refuse unsafe-file "$(show "$L_DIGESTS")"
  fi
  NEW_D=$(mktemp "${L_DIGESTS%/*}/.digests.XXXXXX") || refuse unsafe-dir "cannot make a temporary file beside the digests"
  addtmp "$NEW_D"
  printf '%s' "$MAN" > "$NEW_D" || refuse unsafe-file "cannot write the new digests"
  chmod "$D_MODE" "$NEW_D" || refuse unsafe-file "cannot set the mode of the new digests"
  if [ "$SELFTEST" = 0 ]; then chown root:root -- "$NEW_D" || refuse unsafe-file "cannot set the owner of the new digests"; fi
  NEW_W=''
  if [ "$W_STATE" = present ]; then
    _e=$(waiver_awk epoch 0 0 '' - < "$L_WAIVER") || refuse waiver "epoch: the waiver has no single activation_epoch"
    [ "$_e" != "$MAX_EPOCH" ] || refuse waiver "epoch-max: the waiver's activation_epoch is the largest; the owner installs a new waiver"
    NEW_W=$(mktemp "${L_WAIVER%/*}/.waiver.XXXXXX") || refuse unsafe-dir "cannot make a temporary file beside the waiver"
    addtmp "$NEW_W"
    # The eight hashes in the order of set-builds' usage line: daemon, holder,
    # launcher, probe, hook, home, render broker, render witness.
    # The command gets no descriptor of the lock.
    if [ "$SELFTEST" = 1 ]; then
      set_builds_self "$T_1" "$H_1" "$H_2" "$H_3" "$H_5" "$H_6" "$H_4" "$H_9" "$H_10" < "$L_WAIVER" > "$NEW_W" 2>/dev/null 9<&-
    else
      set_builds_root "$T_1" "$H_1" "$H_2" "$H_3" "$H_5" "$H_6" "$H_4" "$H_9" "$H_10" < "$L_WAIVER" > "$NEW_W" 2>/dev/null 9<&-
    fi
    _rc=$?
    [ "$_rc" = 0 ] && [ -s "$NEW_W" ] || refuse waiver "set-builds: it failed, timed out or printed nothing (exit $_rc)"
    # The command's output file may still be open in a process it left
    # running, which could write it after the check. So copy at most one byte
    # over the cap into a second fresh file that no other process holds, drop
    # the first, and check, set and rename only the copy.
    _w=$NEW_W
    NEW_W=$(mktemp "${L_WAIVER%/*}/.waiver.XXXXXX") || refuse unsafe-dir "cannot make a temporary file beside the waiver"
    addtmp "$NEW_W"
    head -c "$((WAIVER_MAX + 1))" < "$_w" > "$NEW_W" || refuse waiver "cannot copy the output of set-builds"
    rm -f -- "$_w" || refuse waiver "cannot remove the output of set-builds"
    _os=$(stat -c %s -- "$L_WAIVER") || refuse waiver changed
    _ns=$(stat -c %s -- "$NEW_W") || refuse waiver changed
    [ "$_ns" -le "$WAIVER_MAX" ] || refuse waiver "changed: the new waiver is over $WAIVER_MAX bytes"
    # The eight hashes in the key order of builds: holder, home, hook,
    # launcher, probe, render broker, render witness, daemon.
    waiver_awk check "$_os" "$_ns" "$H_2 $H_4 $H_6 $H_3 $H_5 $H_9 $H_10 $H_1" - "$NEW_W" < "$L_WAIVER" ||
      refuse waiver "changed: the new waiver is not the old one with only the epoch raised by one and the eight installed hashes"
    chmod "$W_MODE" "$NEW_W" || refuse waiver "cannot set the mode of the new waiver"
    if [ "$SELFTEST" = 0 ]; then chown root:root -- "$NEW_W" || refuse waiver "cannot set the owner of the new waiver"; fi
  fi

  help=$(mktemp "$L_LIB/.help.XXXXXX") || refuse stage "cannot capture the candidate usage"
  addtmp "$help"
  (ulimit -f 128 && candidate_run "$T_1" --help) </dev/null > "$help" 2>/dev/null 9<&-
  daemon_rc=$?
  if [ "$daemon_rc" != 0 ] ||
     ! grep -Eq '^[[:space:]]*ataniqd check-legacy-rollback --managed CONFIG$' "$help"; then
    check_legacy_gate
  fi
  control_detail='the control journal holds key-add records'
  if has_key_add "$K_DAEMON_STATE/control" "$control_detail"; then
    if [ "$daemon_rc" != 0 ] ||
       ! grep -Eq '^[[:space:]]*ataniqd check-key-add-rollback --managed CONFIG$' "$help"; then
      refuse legacy-rollback "$control_detail"
    fi
  fi
  rm -f -- "$help" || refuse stage "cannot remove the candidate usage"

  # Only a marked seat needs a probe. Its flag parser prints usage on
  # stderr and exits 2 for --help, before opening the journal or listening.
  seat_detail='the seat journal holds key-add words'
  if has_key_add "$K_JOURNAL" "$seat_detail"; then
    help=$(mktemp "$L_LIB/.help.XXXXXX") || refuse stage "cannot capture the seat usage"
    addtmp "$help"
    (ulimit -f 128 && candidate_run "$T_11" --help) </dev/null > "$help" 2>&1 9<&-
    seat_rc=$?
    if { [ "$seat_rc" != 2 ] && [ "$seat_rc" != 0 ]; } ||
       ! grep -Eq "^[[:space:]]*$K_SEAT_EXE check-journal-rollback --seat-journal DIR$" "$help"; then
      refuse legacy-rollback "$seat_detail"
    fi
    rm -f -- "$help" || refuse stage "cannot remove the seat usage"
  fi

  check_control_store
  if [ "$daemon_before" = active ]; then
    previous=$(unit_state "$L_DAEMON_UNIT" invocation) || refuse unit-state "$L_DAEMON_UNIT cannot identify running daemon"
  else
    state=$(unit_state "$L_DAEMON_UNIT") && [ "${state#* }" = inactive ] ||
      refuse unit-state "$L_DAEMON_UNIT cannot confirm inactive daemon"
  fi
  # The leads: the look, the plan, and the refusal of a restart that ends them.
  leads_look || refuse leads-unknown "$LEADS_UNREAD"
  leads_plan
  say "leads before $LEADS_N" "leads plan $LEADS_PLAN" "leads holder-build $(leads_build)" "leads closing $LEADS_CLOSING"
  if [ "$LEADS_PLAN" = end ] && [ "$END_LEADS" = 0 ]; then
    refuse leads-would-end "the daemon's restart would end the running leads: $LEADS_WHY; stop the leads at the desk first, or give deploy.sh --end-leads"
  fi
  [ "$render_active" = 0 ] || check_render_waiver "$NEW_W"

  # Renames, in order: same file system, so a running process keeps its inode.
  first_copy=$T_1
  _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    eval "_t=\$T_$_i"
    mv -f -- "$_t" "$L_LIB/$_n" || failed "rename of $_n"
  done
  mv -f -- "$NEW_D" "$L_DIGESTS" || failed "rename of the digests"
  if [ -n "$NEW_W" ]; then
    mv -f -- "$NEW_W" "$L_WAIVER" || failed "rename of the waiver"
  fi
  TMPS=''
  _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    eval "say \"installed \$_n \$H_$_i\""
  done
  say 'pin digests written'
  if [ -n "$NEW_W" ]; then say 'pin waiver written'; else say 'pin waiver absent'; fi

  # Restarts, of the units that were running only. T0 is taken just before
  # the launcher's restart, to the microsecond, so that a start line written
  # before it does not count.
  T0=''
  LAUNCHER_DONE=0
  for _u in $UNITS_ORDER; do
    _b=''
    eval "_b=\$B_$(printf '%s' "$_u" | tr -c 'a-z0-9\n' '_')"
    _act=not-active
    case $_b in
      'loaded active')
        if [ "$_u" = "$L_DAEMON_UNIT" ]; then
          running=$(unit_state "$_u" invocation) && [ "$running" = "$previous" ] ||
            failed_controls 'daemon invocation changed before restart'
        fi
        if [ "$SELFTEST" = 1 ]; then
          _act=would-restart
        else
          if [ "$_u" = "$L_LAUNCHER_UNIT" ]; then
            T0=$(date +%s.%N) || failed "cannot read the clock"
            T0=${T0%???}
          fi
          if ! systemctl try-restart "$_u"; then
            [ "$_u" != "$L_DAEMON_UNIT" ] || failed_controls "restart of $_u"
            failed "restart of $_u"
          fi
          _act=restarted
        fi
        [ "$_u" != "$L_LAUNCHER_UNIT" ] || LAUNCHER_DONE=1 ;;
      'not-found '*) _act=not-installed ;;
    esac
    eval "A_$(printf '%s' "$_u" | tr -c 'a-z0-9\n' '_')=\$_act"
  done
  # The units, after: a state that cannot be read is a failure now, since
  # something is in place; one that is not settled is printed as read, and
  # deploy.sh judges it.
  UNIT_PHASE=after
  for _u in $UNITS_ORDER; do
    _k=$(printf '%s' "$_u" | tr -c 'a-z0-9\n' '_')
    eval "_b=\$B_$_k _act=\$A_$_k"
    _a=$(unit_state "$_u")
    _r=$?
    [ "$_r" != 1 ] || failed unit-state "$_u the state query failed after the restarts"
    [ "$_r" = 0 ] || failed unit-state "$_u the state query was incomplete after the restarts"
    say "unit $_u ${_b#* } ${_a#* } $_act"
    if [ "$_u" = "$L_DAEMON_UNIT" ]; then
      case "$daemon_before $_a" in
        'active loaded active' | 'inactive '*' inactive') ;;
        *) failed_controls 'daemon state changed during installation' ;;
      esac
    fi
  done

  # The launcher's start line.
  _sl=not-restarted
  if [ "$LAUNCHER_DONE" = 1 ]; then
    _sl=missing _i=0
    while [ "$_i" -lt 10 ]; do
      _i=$((_i + 1))
      if [ "$SELFTEST" = 1 ]; then
        if [ -n "$JOURNAL_FILE" ] && grep -q -- "^$L_START_WORDS " "$JOURNAL_FILE"; then _sl=ok; fi
        break
      fi
      if journalctl -u "$L_LAUNCHER_UNIT" --since "@$T0" -o cat --no-pager 2>/dev/null | grep -q -- "^$L_START_WORDS "; then
        _sl=ok
        break
      fi
      sleep 1
    done
  fi
  say "startline $L_LAUNCHER_UNIT $_sl"
  if [ "$daemon_before" = active ]; then
    controls_ready || failed_controls 'managed control startup missing, degraded or uncertain'
    say "controls $L_DAEMON_UNIT ready"
    leads_after
  else
    say "controls $L_DAEMON_UNIT not-restarted" 'leads after not-restarted'
  fi
  say 'install: ok'
}

# --- the built-in self-test ---------------------------------------------------

ST_N=0
st_ok() { ST_N=$((ST_N + 1)); say "case $ST_N ok: $*"; }
st_fail() { say "case $((ST_N + 1)) FAILED: $*"; exit 1; }
st_hex() { printf '%064d' 0 | tr 0 "$1"; }

# st_tree NAME [noconf]: a clean sample tree NAME/root with the dev folders
# (with noconf, the executable folder alone), and a stage NAME/stage with the
# twelve executables and their manifest. The daemon is a script that prints
# NAME/out, and for lead-handover NAME/handover; its tags line comes after its exit. The seat is a minimal ELF file
# with the Go build information of the seat (st_elf), made at run time.
st_tree() {
  _r=$STDIR/$1/root _s=$STDIR/$1/stage
  _dd=$_r${L_DIGESTS%/*}
  [ "${2-}" != noconf ] || _dd=$_r$L_LIB
  mkdir -p -- "$_r$L_LIB" "$_dd" "$_s" || st_fail "cannot make $1"
  # Metadata only, as for an already provisioned store.
  _state=$_r$K_DAEMON_STATE
  mkdir -p "$_state/control" "$_state/gate" || st_fail "cannot make sample store"
  chmod 0700 "$_state" "$_state/control" "$_state/gate"
  printf 'sample\n' > "$_state/control/control.v1.jsonl"
  _ino=$(stat -c %i -- "$_state/control/control.v1.jsonl") || st_fail "cannot read sample inode"
  printf '%0200d%s' 0 "$_ino" > "$_state/control.pin"
  chmod 0600 "$_state/control.pin" "$_state/control/control.v1.jsonl"
  for _n in $EXES; do
    if [ "$_n" = "$K_SEAT_EXE" ]; then
      st_elf "$_s/$_n" "$(st_text)"
      continue
    fi
    case " $DEV_EXES " in
      *" $_n "*) _tags="build$TAB-tags=$K_DEV_TAG" ;;
      *) _tags="build$TAB-trimpath=true" ;;
    esac
    if [ "$_n" = "$L_DAEMON_EXE" ]; then
      printf '#!/bin/sh\nif [ "$1" = --help ]; then echo "ataniqd check-legacy-rollback --managed CONFIG"; exit 0; fi\nif [ "$1" = lead-handover ]; then exec cat -- %s; fi\ncat -- %s\nexit 0\n%s\n' "$STDIR/$1/handover" "$STDIR/$1/out" "$_tags" > "$_s/$_n"
    else
      printf 'sample %s\n%s\n' "$_n" "$_tags" > "$_s/$_n"
    fi
  done
  st_manifest "$1"
}
# st_byte N...: the bytes N (decimal) on standard output, by printf's octal
# escapes. st_zero N: N zero bytes. st_le VALUE COUNT: VALUE as COUNT
# little-endian bytes. st_uvarint VALUE: VALUE below 16384 as a uvarint.
st_byte() {
  [ $# -gt 0 ] || return 0
  printf "$(printf '\\%03o' "$@")"
}
st_zero() {
  _z=$1
  while [ "$_z" -gt 0 ]; do printf '\000'; _z=$((_z - 1)); done
}
st_le() {
  _v=$1 _c=$2 _l=''
  while [ "$_c" -gt 0 ]; do _l="$_l $((_v % 256))"; _v=$((_v / 256)); _c=$((_c - 1)); done
  st_byte $_l
}
st_uvarint() {
  _u=$1
  if [ "$_u" -lt 128 ]; then st_byte "$_u"; else st_byte $((_u % 128 + 128)) $((_u / 128)); fi
}
# st_shdr NAME TYPE OFFSET SIZE: one 64-byte ELF64 section header.
st_shdr() {
  st_le "$1" 4; st_le "$2" 4; st_le 0 8; st_le 0 8; st_le "$3" 8; st_le "$4" 8; st_le 0 4; st_le 0 4; st_le 1 8; st_le 0 8
}
# st_text [PATH [GOOS GOARCH]]: the module information text of the seat as the
# Go toolchain writes it (path, mod, the build settings), for K_SEAT_PATH and
# K_SEAT_PLATFORM unless told otherwise.
st_text() {
  _tp=${1-$K_SEAT_PATH} _to=${2-${K_SEAT_PLATFORM%/*}} _ta=${3-${K_SEAT_PLATFORM#*/}}
  printf 'path\t%s\nmod\t%s\t(devel)\t\nbuild\t-buildmode=exe\nbuild\t-compiler=gc\nbuild\t-trimpath=true\nbuild\tCGO_ENABLED=0\nbuild\tGOARCH=%s\nbuild\tGOOS=%s\nbuild\tGOAMD64=v1\n' \
    "$_tp" "${K_SEAT_PATH%%/cmd/*}" "$_ta" "$_to"
}
# st_elf FILE TEXT: a minimal ELF64 file (linux/amd64, ET_EXEC) of three
# sections, the null one, the section-name table (.shstrtab and .go.buildinfo)
# and a .go.buildinfo section with the magic, pointer size 8, flags 2, sixteen
# zero bytes, the uvarint-prefixed version go1.0-sample and the uvarint-prefixed
# module information: the two sentinels around TEXT and a newline. It is a
# sample for the judgment, never run.
st_elf() {
  _txt="$2$NL"
  _ml=$((32 + ${#_txt}))
  _mv=1
  [ "$_ml" -lt 128 ] || _mv=2
  _ver=go1.0-sample
  _bl=$((32 + 1 + ${#_ver} + _mv + _ml))
  _so=$((96 + _bl))
  {
    st_byte 127 69 76 70 2 1 1 0 0 0 0 0 0 0 0 0
    st_le 2 2; st_le 62 2; st_le 1 4; st_le 0 8; st_le 0 8; st_le "$_so" 8; st_le 0 4
    st_le 64 2; st_le 0 2; st_le 0 2; st_le 64 2; st_le 3 2; st_le 1 2
    st_zero 1; printf '.shstrtab'; st_zero 1; printf '.go.buildinfo'; st_zero 1; st_zero 7
    st_byte 255 32 71 111 32 98 117 105 108 100 105 110 102 58 8 2; st_zero 16
    st_uvarint "${#_ver}"; printf '%s' "$_ver"; st_uvarint "$_ml"
    st_byte 48 119 175 12 146 116 8 2 65 225 193 7 230 214 24 230
    printf '%s' "$_txt"
    st_byte 249 50 67 49 134 24 32 114 0 130 66 16 65 22 216 242
    st_zero 64
    st_shdr 1 3 64 25
    st_shdr 11 1 96 "$_bl"
  } > "$1"
}
st_manifest() {
  : > "$STDIR/$1/stage/MANIFEST"
  for _n in $EXES; do
    _h=$(sha256sum < "$STDIR/$1/stage/$_n")
    printf '%s  %s\n' "${_h%% *}" "$_n" >> "$STDIR/$1/stage/MANIFEST"
  done
}
# st_hash NAME EXE: the staged hash of EXE.
st_hash() { _h=$(sha256sum < "$STDIR/$1/stage/$2"); printf '%s' "${_h%% *}"; }
# st_waiver EPOCH H...: a sample waiver line with this epoch and these hashes
# of builds, in the key order: eight, with the render pair, or six, the keys of
# BUILD_KEYS but the pair's, for a waiver from before it.
st_waiver() {
  _e=$1
  shift
  _wn=$#
  _wb=''
  for _k in $BUILD_KEYS; do
    case " $BUILD_PAIR " in *" $_k "*) [ "$_wn" = 8 ] || continue ;; esac
    _wb=$_wb,$(printf '"%s":"%s"' "$_k" "$1")
    shift
  done
  printf '{"activation_epoch":"%s","builds":{%s,"release":"0.1.0-test"},"not_after":"2026-01-09T03:04:05Z","reason":"a sample","schema":1,"signed_at":"2026-01-02T03:04:05Z"}\n' "$_e" "${_wb#,}"
}
# st_new NAME EPOCH: the waiver set-builds is to print for the tree NAME: the
# eight installed hashes, the render pair's among them.
st_new() {
  st_waiver "$2" "$(st_hash "$1" "$L_HOLDER_EXE")" "$(st_hash "$1" "$L_HOME_EXE")" "$(st_hash "$1" "$L_HOOK_EXE")" \
    "$(st_hash "$1" "$L_LAUNCHER_EXE")" "$(st_hash "$1" "$L_PROBE_EXE")" "$(st_hash "$1" "$L_RENDER_EXE")" \
    "$(st_hash "$1" "$L_RENDER_WITNESS_EXE")" "$(st_hash "$1" "$L_DAEMON_EXE")"
}
# st_old EPOCH: an installed waiver from before the render pair. st_old8 EPOCH:
# one with it.
st_old() { st_waiver "$1" "$(st_hex a)" "$(st_hex b)" "$(st_hex c)" "$(st_hex d)" "$(st_hex e)" "$(st_hex f)"; }
st_old8() { st_waiver "$1" "$(st_hex a)" "$(st_hex b)" "$(st_hex c)" "$(st_hex d)" "$(st_hex e)" "$(st_hex 1)" "$(st_hex 2)" "$(st_hex f)"; }
# st_run NAME MODE [UNITS]: runs one self-test mode over the tree, with the
# units file UNITS (the common one by default); sets OUT and RC.
st_run() {
  OUT=$(sh "$0" --self-test --root "$STDIR/$1/root" --stage "$STDIR/$1/stage" --units "${3-$STDIR/units}" --journal "$STDIR/journal" "$2" 2>&1)
  RC=$?
}
st_has() { case "$NL$OUT$NL" in *"$NL$1$NL"*) return 0 ;; esac; return 1; }
# st_untouched NAME: nothing was renamed: the dev folder holds nothing and the
# waiver is the old one.
st_untouched() {
  [ -z "$(ls -A -- "$STDIR/$1/root$L_LIB")" ] && [ -z "$(ls -A -- "$STDIR/$1/root${L_DIGESTS%/*}")" ] &&
    [ "$(sha256sum < "$STDIR/$1/root$L_WAIVER")" = "$(sha256sum < "$STDIR/$1/old")" ]
}

# st_units NAME UNIT STATE: the units file of the case NAME: UNIT with STATE
# (the rest of a line of the units file), the other units loaded and active.
st_units() {
  : > "$STDIR/units-$1"
  for _n in $UNITS_ORDER; do
    if [ "$_n" = "$2" ]; then printf '%s %s\n' "$_n" "$3"; else printf '%s loaded active\n' "$_n"; fi >> "$STDIR/units-$1"
  done
}
# st_unitcase NAME UNIT STATE WANT: an install with UNIT in STATE refuses with
# the line "refused: unit-state WANT", exit 2, nothing renamed.
st_unitcase() {
  st_tree "$1"
  st_old 3 > "$STDIR/$1/root$L_WAIVER"
  st_old 3 > "$STDIR/$1/old"
  st_new "$1" 4 > "$STDIR/$1/out"
  st_units "$1" "$2" "$3"
  st_run "$1" install "$STDIR/units-$1"
  { [ "$RC" = 2 ] && st_has "refused: unit-state $4" && st_untouched "$1"; } || st_fail "the unit $2 $3: $OUT"
}

# st_badseat NAME DESC: the stage of NAME holds a seat to refuse: the install
# refuses it, build-info, with nothing renamed.
st_badseat() {
  st_manifest "$1"
  st_old 3 > "$STDIR/$1/root$L_WAIVER"
  st_old 3 > "$STDIR/$1/old"
  st_run "$1" install
  { [ "$RC" = 2 ] && st_has "refused: build-info $K_SEAT_EXE" && st_untouched "$1"; } || st_fail "$2: $OUT"
  st_ok "$2"
}
# st_seatcase NAME DESC TEXT: a tree whose seat is the sample with the module
# information TEXT, which the install refuses.
st_seatcase() {
  st_tree "$1"
  st_elf "$STDIR/$1/stage/$K_SEAT_EXE" "$3"
  st_badseat "$1" "$2"
}

# st_leadcase NAME LINE HANDOVER [UNITS [AFTER [END]]]: runs one install over a
# tree with a waiver and one lead, whose holder and workload unit are loaded, or
# the lines UNITS of the units file. The running daemon's log holds LINE, the
# candidate prints HANDOVER and the new daemon logs AFTER (it takes the lead
# back, by default). With END the stage holds K_END_LEADS.
st_leadcase() {
  st_tree "$1"
  st_old 3 > "$STDIR/$1/root$L_WAIVER"
  st_old 3 > "$STDIR/$1/old"
  st_new "$1" 4 > "$STDIR/$1/out"
  printf '%s\n' "$3" > "$STDIR/$1/handover"
  _lh=$L_UNIT_PREFIX$(printf '%032d' 7)
  {
    cat "$STDIR/units"
    if [ -n "${4-}" ]; then printf '%s\n' "$4"; else printf '%s loaded active\n' "$_lh-holder.service" "$_lh-workload.service"; fi
  } > "$STDIR/units-$1"
  cat "$STDIR/journal" > "$STDIR/journal-$1"
  printf 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 123 ataniqd: %s\n' "$2" >> "$STDIR/journal-$1"
  printf 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 123 ataniqd: %s\n' "${5:-managed-leads handed=1 reattached=1 closed=0}" >> "$STDIR/journal-$1"
  [ -z "${6-}" ] || printf '%s\n' "$K_END_LEADS_TEXT" > "$STDIR/$1/stage/$K_END_LEADS"
  OUT=$(sh "$0" --self-test --root "$STDIR/$1/root" --stage "$STDIR/$1/stage" --units "$STDIR/units-$1" --journal "$STDIR/journal-$1" install 2>&1)
  RC=$?
}
st_leads() {
  _run='managed-handover format=1 auth=3-3' _can='lead-handover format=1 auth=3-3'
  st_leadcase leadkeep "$_run" "$_can"
  { [ "$RC" = 0 ] && st_has 'leads before 1' && st_has 'leads plan keep' && st_has 'leads holder-build differs' &&
    st_has 'leads after reattached 1 closed 0' && st_has 'install: ok'; } || st_fail "a lead that is kept: $OUT"
  st_ok 'the leads: two daemons that fit together keep a lead'

  for _lv in 'other line|lead-handover format=1 auth=3-3' "$_run|other" "$_run|lead-handover format=2 auth=3-3" \
    'managed-handover format=1 auth=3-4|lead-handover format=1 auth=4-5' 'managed-handover format=1 auth=3-1000|lead-handover format=1 auth=3-1000'; do
    st_leadcase leadend "${_lv%%|*}" "${_lv#*|}"
    { [ "$RC" = 2 ] && st_has 'leads before 1' && st_has 'leads plan end' && st_untouched leadend; } || st_fail "a lead that would end, $_lv: $OUT"
    case ${OUT##*"$NL"} in 'refused: leads-would-end '*) ;; *) st_fail "a lead that would end, $_lv: $OUT" ;; esac
    st_ok "the leads: a restart that would end one refuses, nothing renamed: $_lv"
    rm -rf -- "$STDIR/leadend"
  done

  st_leadcase leadgiven 'other line' other '' '' end
  { [ "$RC" = 0 ] && st_has 'leads plan end' && st_has 'install: ok'; } || st_fail "$K_END_LEADS in the stage: $OUT"
  st_ok "the leads: $K_END_LEADS in the stage lets them end"

  st_leadcase leadlist "$_run" "$_can" 'leads query-partial' '' end
  { [ "$RC" = 2 ] && st_has "refused: leads-unknown $LEADS_UNREAD" && st_untouched leadlist; } || st_fail "a listing cut short: $OUT"
  st_ok 'the leads: a listing without its end line refuses, nothing renamed'

  st_leadcase leadclosed "$_run" "$_can" '' 'managed-leads handed=1 reattached=0 closed=1'
  { [ "$RC" = 1 ] && st_has 'leads after reattached 0 closed 1' && ! st_has 'install: ok' &&
    st_has 'failed: leads ended, or are not shown to run on: the daemon closed 1; the programs stay installed'; } || st_fail "a lead that was closed: $OUT"
  st_ok 'the leads: a lead that the new daemon closed is a failure'

  _lo="${L_UNIT_PREFIX}$(printf '%032d' 7)-holder.service loaded active${NL}${L_UNIT_PREFIX}$(printf '%032d' 8)-holder.service loaded deactivating gone"
  st_leadcase leadclosing "$_run" "$_can" "$_lo" 'managed-leads handed=1 reattached=1 closed=1'
  { [ "$RC" = 0 ] && st_has 'leads before 1' && st_has 'leads closing 1' && st_has 'leads after reattached 1 closed 1' && st_has 'install: ok'; } ||
    st_fail "a lead that was closing before: $OUT"
  st_ok 'the leads: a lead that was closing before is no lead that ended'

  st_leadcase leadgone "$_run" "$_can" "${L_UNIT_PREFIX}$(printf '%032d' 7)-holder.service loaded active gone"
  { [ "$RC" = 1 ] && st_has 'failed: leads ended, or are not shown to run on: 1 holder unit(s) are gone or closing; the programs stay installed'; } || st_fail "a holder that is gone: $OUT"
  st_ok 'the leads: a holder that is gone is a failure, whatever the daemon says'
}

self_test_all() {
  STDIR=$(mktemp -d) || { say 'refused: self-test cannot make a temporary folder'; exit 2; }
  # Keep the sample waiver and the sample clock in the same time window.
  mkdir "$STDIR/bin" || st_fail 'cannot make the sample clock folder'
  printf '#!/bin/sh\necho 2026-01-08T00:00:00Z\n' > "$STDIR/bin/date" || st_fail 'cannot write the sample clock'
  chmod 0755 "$STDIR/bin/date" || st_fail 'cannot set the mode of the sample clock'
  PATH="$STDIR/bin:$PATH"
  : > "$STDIR/no-units"
  for _u in $UNITS_ORDER; do printf '%s loaded active\n' "$_u"; done > "$STDIR/units"
  printf '%s %s\n' "$L_START_WORDS" 'sample start line' > "$STDIR/journal"
  printf '%s\n' 'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb 123 ataniqd: managed-controls journal=ready desk=ready admin=ready seat_gate=ready' >> "$STDIR/journal"

  st_tree clean
  printf '%0160d' 0 >> "$STDIR/clean/root$K_DAEMON_STATE/control.pin"
  st_run clean check "$STDIR/no-units"
  [ "$RC" = 0 ] && st_has 'check: ok' || st_fail "a clean tree: $OUT"
  st_ok 'a clean tree passes check'

  st_tree stale
  st_old 3 | sed 's/2026-01-09T03:04:05Z/2026-01-08T00:00:00Z/' > "$STDIR/stale/root$L_WAIVER"
  cat < "$STDIR/stale/root$L_WAIVER" > "$STDIR/stale/old"
  st_run stale install
  { [ "$RC" = 2 ] && st_has 'refused: waiver-stale not_after reached' && st_untouched stale; } || st_fail "expired render waiver: $OUT"
  st_ok 'an expired waiver with a running render service refuses before install'

  for _m in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    _rel=${_m#*:}
    st_tree marker
    if [ "${_m%%:*}" = file ]; then
      mkdir -p -- "$STDIR/marker/root/${_rel%/*}" && ln -s -- "$STDIR/nowhere" "$STDIR/marker/root/$_rel"
    else
      mkdir -p -- "$STDIR/marker/root/$_rel" && : > "$STDIR/marker/root/$_rel/x"
    fi
    st_run marker check
    [ "$RC" = 2 ] && st_has "refused: production-host $_rel" || st_fail "the marker $_rel: $OUT"
    st_ok "the marker $_rel refuses"
    rm -rf -- "$STDIR/marker"
  done

  st_tree noconf noconf
  st_run noconf check
  [ "$RC" = 2 ] && st_has "refused: no-dev-config $L_CONFIG" || st_fail "no dev config: $OUT"
  st_ok 'a missing dev configuration folder refuses'

  st_tree ok
  st_old 3 > "$STDIR/ok/root$L_WAIVER"
  st_new ok 4 > "$STDIR/ok/out"
  st_run ok install
  _sh=$(st_hash ok "$K_SEAT_EXE") _ih=$(st_hash ok "$K_INTAKE_EXE")
  { [ "$RC" = 0 ] && st_has 'pin digests written' && st_has 'pin waiver written' && st_has 'install: ok' &&
    [ "$(sha256sum < "$STDIR/ok/root$L_WAIVER")" = "$(sha256sum < "$STDIR/ok/out")" ] &&
    [ "$(sha256sum < "$STDIR/ok/root$L_DIGESTS")" = "$(sha256sum < "$STDIR/ok/stage/MANIFEST")" ] &&
    [ "$(wc -l < "$STDIR/ok/root$L_DIGESTS")" -eq 12 ] &&
    [ "$(grep -c -- "  $L_WITNESS_EXE$" "$STDIR/ok/root$L_DIGESTS")" -eq 1 ] &&
    [ "$(stat -c %a -- "$STDIR/ok/root$L_LIB/$L_WITNESS_EXE")" = 755 ] &&
    st_has "installed $L_WITNESS_EXE $(st_hash ok "$L_WITNESS_EXE")" &&
    [ "$(printf '%s\n' "$OUT" | awk '$1 == "unit" { printf "%s ", $2 }')" = "$UNITS_ORDER " ] &&
    [ "$(tail -n 2 -- "$STDIR/ok/root$L_DIGESTS")" = "$_sh  $K_SEAT_EXE$NL$_ih  $K_INTAKE_EXE" ] &&
    [ "$(stat -c %a -- "$STDIR/ok/root$L_LIB/$K_INTAKE_EXE")" = 755 ] &&
    [ "$(printf '%s\n' "$OUT" | grep '^installed ' | tail -n 1)" = "installed $K_INTAKE_EXE $_ih" ] &&
    ! grep -q -- "$_sh" "$STDIR/ok/root$L_WAIVER" &&
    ! grep -q -- "$_ih" "$STDIR/ok/root$L_WAIVER" &&
    ! grep -q -- "$(st_hash ok "$L_WITNESS_EXE")" "$STDIR/ok/root$L_WAIVER" &&
    st_has "unit $K_SEAT_UNIT active active would-restart"; } || st_fail "an install: $OUT"
  st_ok 'an install passes, installs the dev witness without a unit line, and pins the digests (twelve lines, the seat the eleventh, the intake last) and the waiver (no seat, no intake)'
  for _n in "$L_RENDER_EXE" "$L_RENDER_WITNESS_EXE"; do
    _h=$(st_hash ok "$_n")
    { [ "$(stat -c %a -- "$STDIR/ok/root$L_LIB/$_n")" = 755 ] && st_has "installed $_n $_h" &&
      [ "$(grep -c -- "^$_h  $_n$" "$STDIR/ok/root$L_DIGESTS")" -eq 1 ] && grep -q -- "\"$_h\"" "$STDIR/ok/root$L_WAIVER"; } ||
      st_fail "the install of $_n: $OUT"
    st_ok "$_n is installed and pinned in the digests and the waiver"
  done
  for _u in "$L_RENDER_WITNESS_UNIT" "$L_RENDER_UNIT" "$L_RENDER_EGRESS_UNIT"; do
    st_has "unit $_u active active would-restart" || st_fail "the unit $_u: $OUT"
    st_ok "a running $_u would be restarted"
  done

  # An installed waiver that has the render pair: its pair is replaced like
  # the other six, and nothing else but the epoch changes.
  st_tree pair
  st_old8 7 > "$STDIR/pair/root$L_WAIVER"
  st_new pair 8 > "$STDIR/pair/out"
  st_run pair install
  { [ "$RC" = 0 ] && st_has 'pin waiver written' && [ "$(sha256sum < "$STDIR/pair/root$L_WAIVER")" = "$(sha256sum < "$STDIR/pair/out")" ]; } ||
    st_fail "a waiver with the render pair: $OUT"
  st_ok 'a waiver with the render pair has the pair replaced'

  # A set-builds output that leaves out the pair, keeps the old pair, or has
  # only one of it refuses, nothing renamed.
  for _pc in drop keep half; do
    st_tree "pair$_pc"
    st_old8 7 > "$STDIR/pair$_pc/root$L_WAIVER"
    st_old8 7 > "$STDIR/pair$_pc/old"
    _rh=$(st_hash "pair$_pc" "$L_RENDER_EXE") _wh=$(st_hash "pair$_pc" "$L_RENDER_WITNESS_EXE")
    case $_pc in
      drop) st_new "pair$_pc" 8 | sed "s/,\"ataniq-render\":\"$_rh\",\"ataniq-render-witness\":\"$_wh\"//" ;;
      keep) st_new "pair$_pc" 8 | sed "s/$_rh/$(st_hex 1)/; s/$_wh/$(st_hex 2)/" ;;
      half) st_new "pair$_pc" 8 | sed "s/,\"ataniq-render-witness\":\"$_wh\"//" ;;
    esac > "$STDIR/pair$_pc/out"
    st_run "pair$_pc" install
    { [ "$RC" = 2 ] && st_has 'refused: waiver changed: the new waiver is not the old one with only the epoch raised by one and the eight installed hashes' && st_untouched "pair$_pc"; } ||
      st_fail "a set-builds output that does not pin the render pair, $_pc: $OUT"
    st_ok "a set-builds output that does not pin the render pair refuses, $_pc, nothing renamed"
  done

  for trial in keys marker dangling gate-link pristine aware help-error help-timeout; do
    st_tree "$trial"
    base=$STDIR/$trial
    gate=$base/root$K_DAEMON_STATE/gate
    mkdir -p "$gate"
    case $trial in
      pristine) ;;
      marker) : > "$gate/keys.enrolled" ;;
      dangling) ln -s missing "$gate/keys.log" ;;
      gate-link) mv "$gate" "$base/other"; ln -s "$base/other" "$gate" ;;
      *) : > "$gate/keys.log" ;;
    esac
    candidate=$base/stage/$L_DAEMON_EXE
    case $trial in
      aware) ;;
      help-error) sed '/--help/s/exit 0/exit 1/' "$candidate" > "$base/candidate" ;;
      help-timeout)
        sed "/--help/s/exit 0/trap '' TERM; exec sleep 60/" "$candidate" > "$base/candidate"
        # Shorten the real deadlines only for the expected probe invocation.
        mkdir "$base/bin"
        real_timeout=$(command -v timeout)
        cat > "$base/bin/timeout" <<EOF
#!/bin/sh
[ "\$1 \$2" = "--kill-after=5 30" ] || exec "$real_timeout" "\$@"
shift 2
command "$real_timeout" --kill-after=1 1 "\$@"
rc=\$?
echo "\$rc" > "$base/timeout-status"
exit "\$rc"
EOF
        chmod 0755 "$base/bin/timeout" ;;
      *) sed '/--help/d' "$candidate" > "$base/candidate" ;;
    esac
    if [ "$trial" != aware ]; then
      mv "$base/candidate" "$candidate"
      st_manifest "$trial"
    fi
    st_old 3 > "$base/old"
    cat "$base/old" > "$STDIR/$trial/root$L_WAIVER"
    st_new "$trial" 4 > "$base/out"
    PATH="$base/bin:$PATH" st_run "$trial" install
    case $trial in
      pristine | aware)
        { [ "$RC" = 0 ] && st_has 'install: ok' &&
          [ "$(sha256sum < "$base/root$L_LIB/$L_DAEMON_EXE")" = "$(sha256sum < "$candidate")" ]; } ||
          st_fail "$trial install (exit $RC): $OUT" ;;
      *)
        case $trial in
          marker) detail='the seat gate holds keys.enrolled' ;;
          gate-link) detail='cannot check the gate state folder' ;;
          *) detail='the seat gate holds keys.log' ;;
        esac
        { [ "$RC" = 2 ] && st_has "refused: legacy-rollback $detail" && st_untouched "$trial"; } ||
          st_fail "$trial rollback (exit $RC): $OUT"
        if [ "$trial" = help-timeout ]; then
          [ "$(cat "$base/timeout-status")" = 137 ] || st_fail "probe did not require KILL"
        fi ;;
    esac
    st_ok "legacy rollback: $trial"
  done

  for side in control seat; do
    for trial in old aware pristine unreadable folder-link marker-dir help-error; do
      sample=$side-$trial
      st_tree "$sample"
      base=$STDIR/$sample
      case $side in
        control)
          folder=$base/root$K_DAEMON_STATE/control
          detail='the control journal holds key-add records'
          if [ "$trial" = aware ] || [ "$trial" = help-error ]; then
            candidate=$base/stage/$L_DAEMON_EXE
            help_status=0
            if [ "$trial" = help-error ]; then help_status=3; fi
            sed '/--help/s/exit 0/echo "       ataniqd check-key-add-rollback --managed CONFIG"; exit '"$help_status"'/' "$candidate" > "$base/candidate"
            mv "$base/candidate" "$candidate"
            st_manifest "$sample"
          fi ;;
        seat)
          folder=$base/root$K_JOURNAL
          detail='the seat journal holds key-add words'
          # The sample ELF has no program. Stand in for its help only,
          # checking the verified temporary copy and the probe arguments.
          mkdir "$base/bin"
          real_timeout=$(command -v timeout)
          cat > "$base/bin/timeout" <<EOF
#!/bin/sh
if [ "\${3%.*}" = "$base/root$L_LIB/.$K_SEAT_EXE" ]; then
  [ "\$1 \$2 \$4 \$#" = "--kill-after=5 30 --help 4" ] || exit 1
  echo "Usage: $K_SEAT_EXE" >&2
  if [ "$trial" = aware ] || [ "$trial" = help-error ]; then echo "       $K_SEAT_EXE check-journal-rollback --seat-journal DIR" >&2; fi
  if [ "$trial" = help-error ]; then exit 3; fi
  exit 2
fi
exec "$real_timeout" "\$@"
EOF
          chmod 0755 "$base/bin/timeout" ;;
      esac
      mkdir -p "$folder" || st_fail "$sample folder"
      case $trial in
        pristine) ;;
        unreadable) chmod 000 "$folder" || st_fail "$sample permissions" ;;
        folder-link) mv "$folder" "$base/other" && ln -s "$base/other" "$folder" || st_fail "$sample link" ;;
        marker-dir) mkdir "$folder/key-add.used" || st_fail "$sample marker" ;;
        *) : > "$folder/key-add.used" ;;
      esac
      st_old 3 > "$base/old"
      cat "$base/old" > "$STDIR/$sample/root$L_WAIVER"
      st_new "$sample" 4 > "$base/out"
      PATH="$base/bin:$PATH" st_run "$sample" install
      if [ "$trial" = unreadable ]; then chmod 0700 "$folder"; fi
      case $trial in
        pristine | aware)
          { [ "$RC" = 0 ] && st_has 'install: ok'; } || st_fail "$sample install (exit $RC): $OUT" ;;
        *)
          { [ "$RC" = 2 ] && st_has "refused: legacy-rollback $detail" && st_untouched "$sample"; } ||
            st_fail "$sample rollback (exit $RC): $OUT" ;;
      esac
      st_ok "key-add rollback: $sample"
    done
  done

  st_tree nowaiver
  printf '%0160d' 0 >> "$STDIR/nowaiver/root$K_DAEMON_STATE/control.pin"
  st_run nowaiver install "$STDIR/no-units"
  { [ "$RC" = 0 ] && st_has 'pin waiver absent' && [ ! -e "$STDIR/nowaiver/root$L_WAIVER" ]; } || st_fail "an install with no waiver: $OUT"
  st_ok 'an install with no waiver passes and makes none'

  st_tree outside
  st_old 3 > "$STDIR/outside/root$L_WAIVER"
  st_old 3 > "$STDIR/outside/old"
  st_new outside 4 | sed 's/a sample/a sampLe/' > "$STDIR/outside/out"
  st_run outside install
  { [ "$RC" = 2 ] && st_has 'refused: waiver changed: the new waiver is not the old one with only the epoch raised by one and the eight installed hashes' && st_untouched outside; } || st_fail "a change outside builds: $OUT"
  st_ok 'a change outside builds and the epoch refuses, nothing renamed'

  st_tree sameepoch
  st_old 3 > "$STDIR/sameepoch/root$L_WAIVER"
  st_old 3 > "$STDIR/sameepoch/old"
  st_new sameepoch 3 > "$STDIR/sameepoch/out"
  st_run sameepoch install
  { [ "$RC" = 2 ] && st_has 'refused: waiver changed: the new waiver is not the old one with only the epoch raised by one and the eight installed hashes' && st_untouched sameepoch; } || st_fail "the same epoch: $OUT"
  st_ok 'an epoch left as it was refuses'

  st_tree nines
  st_old 99 > "$STDIR/nines/root$L_WAIVER"
  st_new nines 100 > "$STDIR/nines/out"
  st_run nines install
  { [ "$RC" = 0 ] && st_has 'pin waiver written' && [ "$(sha256sum < "$STDIR/nines/root$L_WAIVER")" = "$(sha256sum < "$STDIR/nines/out")" ]; } || st_fail "an all-nines epoch: $OUT"
  st_ok 'an all-nines epoch is accepted one digit longer'

  # A daemon that leaves a process behind, which writes its output file once
  # the waiver is renamed into place: the waiver must stay the checked bytes.
  st_tree linger
  st_old 3 > "$STDIR/linger/root$L_WAIVER"
  _w=$STDIR/linger/root$L_WAIVER _o=$STDIR/linger/out
  printf '#!/bin/sh\nif [ "$1" = --help ]; then echo "ataniqd check-legacy-rollback --managed CONFIG"; exit 0; fi\ncat -- %s\n(_i=0; while [ "$_i" -lt 15 ] && [ "$(cat -- %s)" != "$(cat -- %s)" ]; do sleep 1; _i=$((_i + 1)); done; printf "LINGERED\\n"; : >%s) &\nexit 0\nbuild\t-tags=%s\n' \
    "$_o" "$_w" "$_o" "$STDIR/linger/done" "$K_DEV_TAG" > "$STDIR/linger/stage/$L_DAEMON_EXE"
  st_manifest linger
  st_new linger 4 > "$STDIR/linger/out"
  st_run linger install
  _i=0
  while [ ! -e "$STDIR/linger/done" ] && [ "$_i" -lt 20 ]; do sleep 1; _i=$((_i + 1)); done
  { [ "$RC" = 0 ] && st_has 'pin waiver written' && [ -e "$STDIR/linger/done" ] &&
    [ "$(sha256sum < "$_w")" = "$(sha256sum < "$_o")" ]; } || st_fail "a process the daemon left behind: $OUT"
  st_ok 'a process set-builds leaves behind cannot change the waiver after the check'

  st_tree untagged
  printf 'sample\n' > "$STDIR/untagged/stage/$L_HOLDER_EXE"
  st_manifest untagged
  st_old 3 > "$STDIR/untagged/root$L_WAIVER"
  st_old 3 > "$STDIR/untagged/old"
  st_run untagged install
  { [ "$RC" = 2 ] && st_has "refused: build-info $L_HOLDER_EXE" && st_untouched untagged; } || st_fail "an untagged dev file: $OUT"
  st_ok 'an untagged dev file refuses'

  st_tree untaggedw
  printf 'sample\n' > "$STDIR/untaggedw/stage/$L_WITNESS_EXE"
  st_manifest untaggedw
  st_old 3 > "$STDIR/untaggedw/root$L_WAIVER"
  st_old 3 > "$STDIR/untaggedw/old"
  st_run untaggedw install
  { [ "$RC" = 2 ] && st_has "refused: build-info $L_WITNESS_EXE" && st_untouched untaggedw; } || st_fail "an untagged dev witness: $OUT"
  st_ok 'an untagged dev witness refuses, nothing renamed'

  for _rn in "$L_RENDER_EXE" "$L_RENDER_WITNESS_EXE"; do
    st_tree untaggedr
    printf 'sample\nbuild\t-trimpath=true\n' > "$STDIR/untaggedr/stage/$_rn"
    st_manifest untaggedr
    st_old 3 > "$STDIR/untaggedr/root$L_WAIVER"
    st_old 3 > "$STDIR/untaggedr/old"
    st_run untaggedr install
    { [ "$RC" = 2 ] && st_has "refused: build-info $_rn" && st_untouched untaggedr; } || st_fail "an untagged $_rn: $OUT"
    st_ok "an untagged $_rn refuses, nothing renamed"
    rm -rf -- "$STDIR/untaggedr"
  done

  st_tree taggedi
  printf 'sample\nbuild\t-tags=%s\n' "$K_DEV_TAG" > "$STDIR/taggedi/stage/$K_INTAKE_EXE"
  st_manifest taggedi
  st_old 3 > "$STDIR/taggedi/root$L_WAIVER"
  st_old 3 > "$STDIR/taggedi/old"
  st_run taggedi install
  { [ "$RC" = 2 ] && st_has "refused: build-info $K_INTAKE_EXE" && st_untouched taggedi; } || st_fail "a tagged intake: $OUT"
  st_ok 'a tagged intake refuses, nothing renamed'

  st_seatcase dynseat 'a dynamic seat refuses, nothing renamed' "$(st_text | sed 's/CGO_ENABLED=0/CGO_ENABLED=1/')"
  st_seatcase tagseat 'a tagged seat refuses, nothing renamed' "$(st_text; printf 'build\t-tags=%s' "$K_DEV_TAG")"
  st_seatcase notrimseat 'a seat built without -trimpath refuses, nothing renamed' "$(st_text | sed '/-trimpath=true/d')"
  st_seatcase otherseat 'another command of the module refuses, nothing renamed' "$(st_text "${K_SEAT_PATH%/*}/other")"
  st_seatcase armseat 'a seat built for GOARCH=arm64 refuses, nothing renamed' "$(st_text "$K_SEAT_PATH" "${K_SEAT_PLATFORM%/*}" arm64)"
  st_seatcase bsdseat 'a seat built for GOOS=freebsd refuses, nothing renamed' "$(st_text "$K_SEAT_PATH" freebsd "${K_SEAT_PLATFORM#*/}")"

  st_tree textseat
  printf 'sample %s\nbuild\tCGO_ENABLED=0\nbuild\t-trimpath=true\n' "$K_SEAT_EXE" > "$STDIR/textseat/stage/$K_SEAT_EXE"
  st_badseat textseat 'a text file with the build lines of a seat refuses, nothing renamed'
  st_tree pathseat
  { printf 'sample\n'; st_text; } > "$STDIR/pathseat/stage/$K_SEAT_EXE"
  st_badseat pathseat 'a text file with the whole build information text refuses, nothing renamed'

  st_tree noseat
  rm -f -- "$STDIR/noseat/stage/$K_SEAT_EXE"
  : > "$STDIR/noseat/stage/MANIFEST"
  for _n in $EXES; do
    [ "$_n" != "$K_SEAT_EXE" ] || continue
    _h=$(sha256sum < "$STDIR/noseat/stage/$_n")
    printf '%s  %s\n' "${_h%% *}" "$_n" >> "$STDIR/noseat/stage/MANIFEST"
  done
  st_old 3 > "$STDIR/noseat/root$L_WAIVER"
  st_old 3 > "$STDIR/noseat/old"
  st_run noseat install
  { [ "$RC" = 2 ] && st_has 'refused: stage the stage holds other entries than the manifest and the twelve executables' && st_untouched noseat; } || st_fail "a stage without the seat: $OUT"
  st_ok 'a stage of the eleven executables without the seat refuses, nothing renamed'

  st_tree nowitness
  rm -f -- "$STDIR/nowitness/stage/$L_WITNESS_EXE"
  : > "$STDIR/nowitness/stage/MANIFEST"
  for _n in $EXES; do
    [ "$_n" != "$L_WITNESS_EXE" ] || continue
    _h=$(sha256sum < "$STDIR/nowitness/stage/$_n")
    printf '%s  %s\n' "${_h%% *}" "$_n" >> "$STDIR/nowitness/stage/MANIFEST"
  done
  st_old 3 > "$STDIR/nowitness/root$L_WAIVER"
  st_old 3 > "$STDIR/nowitness/old"
  st_run nowitness install
  { [ "$RC" = 2 ] && st_has 'refused: stage the stage holds other entries than the manifest and the twelve executables' && st_untouched nowitness; } || st_fail "a stage without the dev witness: $OUT"
  st_ok 'a stage of the eleven executables without the dev witness refuses, nothing renamed'

  st_tree link
  mv -- "$STDIR/link/stage/$L_HOOK_EXE" "$STDIR/link/hook"
  ln -s -- "$STDIR/link/hook" "$STDIR/link/stage/$L_HOOK_EXE"
  st_old 3 > "$STDIR/link/root$L_WAIVER"
  st_old 3 > "$STDIR/link/old"
  st_run link install
  { [ "$RC" = 2 ] && st_has "refused: stage $L_HOOK_EXE is not a regular file" && st_untouched link; } || st_fail "a link in the stage: $OUT"
  st_ok 'a symbolic link in the stage refuses'

  st_unitcase seatfail "$K_SEAT_UNIT" query-failed "$K_SEAT_UNIT the state query failed"
  st_ok 'a failed state query of the seat refuses, nothing renamed'

  st_unitcase homefail "$L_HOME_UNIT" query-failed "$L_HOME_UNIT the state query failed"
  st_ok 'a failed state query of the first unit refuses, nothing renamed'

  st_unitcase seatpartial "$K_SEAT_UNIT" query-partial "$K_SEAT_UNIT the state query was incomplete"
  st_ok 'a state query cut short refuses, nothing renamed'

  st_unitcase seattwice "$K_SEAT_UNIT" query-twice "$K_SEAT_UNIT the state query was incomplete"
  st_ok 'a state query with a repeated key refuses, nothing renamed'

  st_unitcase seatodd "$K_SEAT_UNIT" 'loaded running' "$K_SEAT_UNIT the state query was incomplete"
  st_ok 'a state outside the known states refuses, nothing renamed'

  st_unitcase daemonbusy "$L_DAEMON_UNIT" 'loaded activating' "$L_DAEMON_UNIT is loaded activating; deploy again when it has settled"
  st_ok 'a unit that is activating refuses, nothing renamed'

  st_unitcase seatgone "$K_SEAT_UNIT" 'not-found active' "$K_SEAT_UNIT is not-found active; deploy again when it has settled"
  st_ok 'an active unit that is not loaded refuses, nothing renamed'

  st_tree nounits
  st_old 3 > "$STDIR/nounits/root$L_WAIVER"
  st_old 3 > "$STDIR/nounits/old"
  st_new nounits 4 > "$STDIR/nounits/out"
  st_run nounits install "$STDIR/no-such-units"
  { [ "$RC" = 2 ] && st_has "refused: unit-state $L_HOME_UNIT the state query failed" && st_untouched nounits; } || st_fail "a units file that does not exist: $OUT"
  st_ok 'a units file that cannot be read fails every query, nothing renamed'

  st_tree stopped
  st_old 3 > "$STDIR/stopped/root$L_WAIVER"
  st_new stopped 4 > "$STDIR/stopped/out"
  st_units stopped "$K_SEAT_UNIT" 'not-found inactive'
  st_run stopped install "$STDIR/units-stopped"
  { [ "$RC" = 0 ] && st_has "unit $K_SEAT_UNIT inactive inactive not-installed" && st_has 'install: ok'; } || st_fail "a seat unit that is not found: $OUT"
  st_ok 'a unit that is not found is not-installed and the install passes'

  st_tree egressoff
  st_old 3 > "$STDIR/egressoff/root$L_WAIVER"
  st_new egressoff 4 > "$STDIR/egressoff/out"
  st_units egressoff "$L_RENDER_EGRESS_UNIT" 'loaded inactive'
  st_run egressoff install "$STDIR/units-egressoff"
  { [ "$RC" = 0 ] && st_has "unit $L_RENDER_EGRESS_UNIT inactive inactive not-active" && st_has 'install: ok'; } || st_fail "a stopped egress proxy service: $OUT"
  st_ok 'a stopped egress proxy service stays stopped and the install passes'

  st_tree lateq
  st_old 3 > "$STDIR/lateq/root$L_WAIVER"
  st_new lateq 4 > "$STDIR/lateq/out"
  st_units lateq "$K_SEAT_UNIT" query-failed-after
  st_run lateq install "$STDIR/units-lateq"
  { [ "$RC" = 1 ] && [ "$(printf '%s\n' "$OUT" | grep -c '^installed ')" = 12 ] && ! st_has 'install: ok' &&
    [ "${OUT##*"$NL"}" = "failed: unit-state $K_SEAT_UNIT the state query failed after the restarts" ]; } || st_fail "a state query that fails after the restarts: $OUT"
  st_ok 'a state query that fails after the restarts is a failure after the twelve installs'

  st_leads

  say "self-test: ok, $ST_N cases"
}

# --- the modes ----------------------------------------------------------------

if [ "$SELFTEST" = 1 ]; then
  if [ "$(id -u)" = 0 ]; then
    if [ -z "$MODE" ]; then say 'skip: key-add rollback: unreadable (root can read the sample folder)'; fi
    say 'refused: self-test-as-root the self-test runs as an unprivileged user'
    exit 2
  fi
  _sha=$(helper_sha) || { say 'refused: usage cannot read the helper'; exit 2; }
  say "helper-sha256 $_sha"
  if [ -z "$MODE" ]; then
    self_test_all
    exit 0
  fi
  case $ROOT in /*) ;; *) ROOT=$PWD/$ROOT ;; esac
  case $STAGE in /*) ;; *) STAGE=$PWD/$STAGE ;; esac
  ROOT=$(cd -P -- "$ROOT" 2>/dev/null && pwd -P) || refuse usage "the root is not a folder"
  [ "$ROOT" != / ] || refuse usage "the self-test's root is a sample tree, never /"
  OWNER=$(id -u) STAGE_OWNER=$OWNER
  # Every fixed path, under the sample root.
  L_LIB=$ROOT$L_LIB L_CONFIG=$ROOT$L_CONFIG L_WAIVER=$ROOT$L_WAIVER L_DIGESTS=$ROOT$L_DIGESTS
else
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  _sha=$(helper_sha) || { say 'refused: usage cannot read the helper'; exit 2; }
  say "helper-sha256 $_sha"
  _ok=1
  [ "$(id -u)" = 0 ] || _ok=0
  case ${SUDO_UID-} in '' | 0* | *[!0-9]*) _ok=0 ;; esac
  case ${SUDO_GID-} in '' | 0* | *[!0-9]*) _ok=0 ;; esac
  _su=${SUDO_USER-}
  case $_su in '' | [!a-z_]* | *[!a-z0-9_-]*) _ok=0 ;; esac
  [ "${#_su}" -le 32 ] || _ok=0
  [ "$_ok" = 1 ] || refuse not-sudo "the helper runs as root through the owner's sudo rule, from the lead's account"
  ROOT='' OWNER=0 STAGE_OWNER=$SUDO_UID
fi

# One at a time: a lock on the helper's own file, through a read descriptor.
if [ "$MODE" = install ] || [ "$SELFTEST" = 0 ]; then
  exec 9< "$0" || refuse busy "cannot open the helper"
  flock -n 9 || refuse busy "another deploy holds the lock"
fi
case $MODE in
  check) do_check ;;
  install) do_install ;;
esac
exit 0
