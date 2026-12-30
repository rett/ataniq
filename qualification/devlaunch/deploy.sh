#!/bin/sh
# deploy.sh: the dev launch deploy kit. It builds the dev launch binaries from
# a commit of this checkout and installs them on the scratch machine HOST,
# through the root helper the owner installed there (deploy-root.sh beside
# this file) and the owner's sudo rule for it. Read README.md beside this file first.
#
#   deploy.sh --run HOST [--rev REV] [--end-leads]
#   deploy.sh --dry [HOST] [--rev REV] [--end-leads]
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
#     seven dev executables, the dev witness, the render broker and the render
#     witness among them (make devlaunch-build), the desk and the probe
#     (make desk-build qualification-leadsandbox-build), the untagged hook,
#     the release ataniq-seat (DEPLOY.md's static recipe: CGO_ENABLED=0,
#     -trimpath, no tag) and the release ataniq-intake (built like the hook);
#  5. judges each executable's build information (a dev one carries exactly
#     the dev tag, a shared one no tag) and writes the manifest. The seat is
#     judged by its Go build information section, read from the ELF section
#     headers, and not by searching its bytes: it must be the seat's command
#     (K_SEAT_PATH), built for K_SEAT_PLATFORM, -buildmode=exe, CGO_ENABLED=0,
#     -trimpath and no tag;
#  6. asks HOST for its loaded managed units (the lead guard, below) and then
#     copies the twelve executables and the manifest into the lead's stage
#     folder on HOST, and with --end-leads the file K_END_LEADS;
#  7. runs the helper's install, which installs them into the dev executable
#     folder, rewrites the launcher's digests and only the builds member of
#     the dev waiver (raising its activation_epoch by one), restarts the dev
#     service units that were already running (the dev seat's, the two render
#     services' and the egress proxy's too; the dev witness has no unit and
#     starts nothing), and checks launcher and daemon startup and what became
#     of the running leads; deploy.sh judges its reply (the smoke check). The
#     seat and the intake are pinned in the launcher's digests with the others
#     and are not in the waiver's builds; the render pair is in both;
#  8. empties the stage, best effort;
#  9. prints the commit, HOST, the twelve hashes and what is now pinned.
#
# The lead guard. The install restarts the running dev daemon. A lead runs on
# over that restart when the two daemons fit together: its program, its sandbox
# and its conversation are kept. The helper judges this on HOST, right before it
# renames anything, and refuses when leads would end (refused: leads-would-end)
# or when it cannot tell which run (refused: leads-unknown). After the restart it
# counts them, and a lead that ended fails the deploy.
# Before anything is copied, deploy.sh also looks itself, once, as the lead's own
# user over the same ssh and without sudo: a read-only listing of the loaded
# managed units (systemctl list-units of L_UNIT_PREFIX*: the holder and the
# workload unit of every managed launch), ended by a fixed line. It prints what
# is loaded. It refuses (refused: leads-unknown) only an answer that cannot be
# read: a failed ssh or systemctl, or a reply without its end line.
# --end-leads takes this refusal and the helper's leads-would-end away, and
# nothing else: it travels to the helper as the stage file K_END_LEADS, with one
# fixed content. The helper's own leads-unknown stays. deploy.sh itself stops no
# lead. A lead that starts after the helper's look is not in its plan. If the look
# found none and the new daemon still closed one, the deploy is good and one
# notice line says so. A daemon restart outside a deploy is not guarded.
#
# The kit configures nothing of the seat (no unit file, account, origin, gate
# entry, pin, decision-guard folder or TLS front) and refuses a legacy daemon while
# the gate holds keys.log or keys.enrolled. Every start still needs the seat decision.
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

ME=deploy.sh
# The twelve executables, in the order of every list and output line: the four
# dev ones, the three every build shares, the dev witness (a dev build too,
# which no unit runs yet), the render broker and the render witness (dev builds
# too, each run by its own dev unit), then the release seat and the release
# intake (untagged, judged as a shared executable). The helper addresses them
# by position: a new one goes last.
EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_PROBE_EXE $L_HOOK_EXE $L_DESK_EXE $L_WITNESS_EXE $L_RENDER_EXE $L_RENDER_WITNESS_EXE $K_SEAT_EXE $K_INTAKE_EXE"
DEV_EXES="$L_DAEMON_EXE $L_HOLDER_EXE $L_LAUNCHER_EXE $L_HOME_EXE $L_WITNESS_EXE $L_RENDER_EXE $L_RENDER_WITNESS_EXE"
UNITS_ORDER="$L_HOME_UNIT $L_LAUNCHER_UNIT $L_DAEMON_UNIT $K_SEAT_UNIT $L_RENDER_WITNESS_UNIT $L_RENDER_UNIT $L_RENDER_EGRESS_UNIT"
HELPER_ON_HOST=$L_LIB/$K_HELPER
MAKE_TARGETS='devlaunch-build desk-build qualification-leadsandbox-build'
# The stage commands: fixed strings, HOST is never inside one.
STAGE_CMD="umask 077 && mkdir -p $K_STAGE && cd $K_STAGE && rm -f ./*"
CLEAN_CMD="umask 077 && cd $K_STAGE && rm -f ./*"
# The lead guard's listing: every loaded unit of the managed prefix, whatever
# its state, and then the end line, which only a listing that succeeded prints.
LEADS_END='leads: listed'
LEADS_CMD="systemctl list-units --all --plain --no-legend \"$L_UNIT_PREFIX*\" && echo $LEADS_END"
SUDO_RULE="LEAD ALL=(root) NOPASSWD: $HELPER_ON_HOST check, $HELPER_ON_HOST install"

say() { printf '%s\n' "$@"; }
usage() {
  printf '%s\n' "usage: $ME --run HOST [--rev REV] [--end-leads]" "       $ME --dry [HOST] [--rev REV] [--end-leads]" "       $ME --self-test" >&2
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
    "$K_INTAKE_EXE") printf 'build/intake/%s' "$1" ;;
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

# judge_preflight RC HASH REPLY: prints ok, the helper's refusal line, or
# refused: not-prepared or refused: helper-mismatch. The hash is judged first: a
# helper of another commit may answer with other lines.
judge_preflight() {
  printf '%s\n' "$3" | awk -v rc="$1" -v want="$2" '
    { n++; line[n] = $0; if (ref == "" && index($0, "refused: ") == 1) ref = $0 }
    END {
      if (ref != "") { print ref; exit }
      if (rc != 0 || n < 2 || line[2] != "check: ok" || line[1] !~ /^helper-sha256 [0-9a-f]+$/ || length(line[1]) != 78) { print "refused: not-prepared"; exit }
      if (substr(line[1], 15) != want) { print "refused: helper-mismatch"; exit }
      print (n == 3 && line[3] ~ /^leads before (0|[1-9][0-9]?[0-9]?)$/ ? "ok" : "refused: not-prepared")
    }'
}

# judge_leads RC REPLY: the lead guard's judgment of the listing's reply and
# ssh's exit status. Prints none when ssh exited 0, the last line is the end
# line and no line before it lists a unit (a blank line lists none); "loaded N
# NAMES" when N lines before the end line list a unit, each name the first word
# of its line that starts with the unit prefix, or ? when none does or that
# word holds a character outside [A-Za-z0-9@._-]; unknown for any other reply
# (a failed ssh or systemctl, no end line, text after it, the end line twice),
# which cannot be read and so does not say that no lead runs.
judge_leads() {
  printf '%s\n' "$2" | awk -v rc="$1" -v endl="$LEADS_END" -v pre="$L_UNIT_PREFIX" '
    { n++; line[n] = $0 }
    END {
      if (rc != 0 || n == 0 || line[n] != endl) { print "unknown"; exit }
      k = 0; names = ""
      for (i = 1; i < n; i++) {
        if (line[i] == endl) { print "unknown"; exit }
        if (line[i] !~ /[^ \t]/) continue
        nm = "?"; m = split(line[i], w, " ")
        for (j = 1; j <= m; j++) if (index(w[j], pre) == 1) { if (w[j] ~ /^[A-Za-z0-9@._-]+$/) nm = w[j]; break }
        k++; names = names " " nm
      }
      print (k == 0 ? "none" : "loaded " k names)
    }'
}

# judge_install RC HELPER-HASH HASHES REPLY END-LEADS: the install reply against
# the helper's grammar; prints "ok written", "ok absent", the helper's refusal
# line (exit 2 of the helper) or "smoke: DETAIL". An ok ends with " ended" when
# the plan was none and the daemon closed a lead all the same. The action of a unit line
# must follow from its state before: a unit that was active was restarted, and
# one that was inactive or failed was left as it was (not-active or
# not-installed); any other state before, and any other action, is a smoke
# failure. A unit that was not running before the install must not be running,
# starting, reloading or stopping after it: it may have been started on the
# old executable between the helper's read and its renames.
# The five leads lines must each be there once, in their places: before, plan,
# holder-build and closing between check: ok and the first installed line, and
# after between the controls line and install: ok. The plan none goes with no
# lead. The plan end needs END-LEADS, 1 when --end-leads is given. With the plan
# keep the daemon took back at least the leads of before and closed at most those
# that the line closing counts, which were closing already. after is not-restarted
# exactly when the daemon was not.
judge_install() {
  printf '%s\n' "$4" | awk -v rc="$1" -v hsha="$2" -v hashes="$3" -v given="${5-0}" -v names="$EXES" -v units="$UNITS_ORDER" -v lunit="$L_LAUNCHER_UNIT" -v daemon="$L_DAEMON_UNIT" -v seat="$K_SEAT_UNIT" '
    BEGIN {
      nn = split(names, nm, " "); split(hashes, hs, " ")
      for (i = 1; i <= nn; i++) want[nm[i]] = hs[i]
      nu = split(units, un, " "); for (i = 1; i <= nu; i++) isunit[un[i]] = 1
      num = "(0|[1-9][0-9]?[0-9]?)"
    }
    { n++; last = $0
      if (ref == "" && index($0, "refused: ") == 1) ref = $0
      if ($1 == "helper-sha256") { if (NR != 1 || NF != 2 || $2 != hsha) err = err "; the helper is not the one of the preflight"; helper++ }
      else if ($0 == "check: ok") { checks++; at["check"] = NR }
      else if ($0 == "install: ok") installs++
      else if ($0 ~ ("^leads before " num "$")) { lc["before"]++; at["before"] = NR; before = $3 + 0 }
      else if ($0 ~ /^leads plan (keep|end|none)$/) { lc["plan"]++; at["plan"] = NR; plan = $3 }
      else if ($0 ~ /^leads holder-build (same|differs)$/) { lc["build"]++; at["build"] = NR }
      else if ($0 ~ ("^leads closing " num "$")) { lc["closing"]++; at["closing"] = NR; closing = $3 + 0 }
      else if ($0 ~ ("^leads after reattached " num " closed " num "$")) { lc["after"]++; at["after"] = NR; after = "counted"; back = $4 + 0; closed = $6 + 0 }
      else if ($0 ~ /^leads after (not-restarted|no-line)$/) { lc["after"]++; at["after"] = NR; after = $3 }
      else if ($1 == "installed" && NF == 3 && ($2 in want)) { if (!first) first = NR; got[$2]++; if ($3 != want[$2]) err = err "; " $2 " was installed with another hash" }
      else if ($0 == "pin digests written") pd++
      else if ($0 == "pin waiver written") pw++
      else if ($0 == "pin waiver absent") pa++
      else if ($1 == "unit" && NF == 5 && ($2 in isunit)) {
        uc[$2]++
        if ($2 == daemon) {
          if ($3 == "active" && $4 == "active") expected = "ready"
          else if ($3 == "inactive" && $4 == "inactive") expected = "not-restarted"
          else err = err "; failed or changing daemon state"
        }
        if ($2 == seat && $3 == "active") seatActive=1
        if ($3 == "active" && $4 != "active") err = err "; " $2 " was active and is " $4
        if ($3 != "active" && $4 != "inactive" && $4 != "failed") err = err "; " $2 " was " $3 " and is " $4 " after the install: it may run the old executable"
        if (!(($3 == "active" && $5 == "restarted") || (($3 == "inactive" || $3 == "failed") && ($5 == "not-active" || $5 == "not-installed")))) err = err "; the action of " $2 " does not follow from its state"
      }
      else if ($1 == "startline" && NF == 3 && $2 == lunit) { sc++; sl = $3 }
      else if ($1 == "controls" && NF == 3 && $2 == daemon && $0 == "controls " daemon " " $3) { cc++; controls = $3; at["controls"] = NR }
      else if (index($0, "failed: ") == 1 || index($0, "leads may run without a daemon") == 1) err = err "; " $0
      else err = err "; an unexpected line: " $0
    }
    END {
      # Before a refusal the helper may have come as far as the plan.
      said = lc["before"] + lc["plan"] + lc["build"] + lc["closing"]
      if (said == 0 || (said == 4 && at["before"] == 3 && at["plan"] == 4 && at["build"] == 5 && at["closing"] == 6)) ordered = 1
      if (rc == 2 && ref != "" && last == ref && helper == 1 && checks <= 1 && ordered && n == 2 + checks + said) { print ref; exit }
      if (rc != 0) err = err "; the helper exited " rc
      if (helper != 1 || checks != 1 || installs != 1) err = err "; incomplete or repeated helper response"
      if (cc != 1 || controls != expected || (seatActive && controls != "ready")) err = err "; missing or inconsistent daemon controls"
      for (i = 1; i <= nn; i++) if (got[nm[i]] != 1) err = err "; not exactly one installed line for " nm[i]
      if (pd != 1) err = err "; not exactly one pin digests written"
      if (pw + pa != 1) err = err "; not exactly one of pin waiver written and pin waiver absent"
      for (i = 1; i <= nu; i++) if (uc[un[i]] != 1) err = err "; not exactly one unit line for " un[i]
      if (sc != 1) err = err "; not exactly one startline line"
      else if (sl == "missing") err = err "; the launcher wrote no start line after its restart"
      else if (sl != "ok" && sl != "not-restarted") err = err "; an unknown startline state " sl
      if (lc["before"] != 1 || lc["plan"] != 1 || lc["build"] != 1 || lc["closing"] != 1 || lc["after"] != 1) err = err "; not exactly one of each leads line"
      else {
        if (!(at["check"] < at["before"] && at["before"] < at["plan"] && at["plan"] < at["build"] && at["build"] < at["closing"] && at["closing"] < first && at["controls"] < at["after"] && at["after"] == n - 1)) err = err "; the leads lines are not in their places"
        if (plan == "none" && before != 0) err = err "; the plan none does not fit " before " lead(s)"
        if (plan == "end" && given != 1) err = err "; the helper let leads end without --end-leads"
        if ((controls == "not-restarted") != (after == "not-restarted")) err = err "; the leads after the install do not fit the daemon"
        if (plan == "keep") {
          if (after != "counted") err = err "; leads were to be kept and are not counted"
          else {
            if (closed > closing) err = err "; leads were to be kept and " closed " ended"
            if (back < before) err = err "; the daemon took back " back " of " before " lead(s)"
          }
        }
      }
      if (last != "install: ok") err = err "; the last line is not install: ok"
      if (err != "") { print "smoke: " substr(err, 3); exit }
      print (pw ? "ok written" : "ok absent") (plan == "none" && closed > 0 ? " ended" : "")
    }'
}

# ENDED_NOTICE: the summary's line about a lead that no plan could name. The
# daemon does not say when the lead that it closed had started.
ENDED_NOTICE="notice: a lead started during the deploy and ended with the daemon's restart, or the daemon closed one that had ended before"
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
  _H=$1 _R=$2 _C=$3 _T=$4 _S=$5 _end=''
  _files=''
  for _n in $EXES; do _files="$_files $_T/$(place "$_n")"; done
  say "step 1: the arguments, the user (not root) and HOST"
  say "step 2: the sha256 of this checkout's helper"
  say "  $(cmdline sha256sum "$HELPER_SRC")"
  say "step 3: the preflight; the helper answers helper-sha256 $_S, check: ok and leads before N"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" sudo -n "$HELPER_ON_HOST" check)"
  say "step 4: the build of $_R, in a temporary tree from git archive"
  say "  $(cmdline git -C "$ROOT" rev-parse --verify --quiet "$_R^{commit}")"
  say "  $(cmdline mktemp -d)"
  say "  $(cmdline git -C "$ROOT" archive --format=tar "$_C") | $(cmdline tar -x -f - -C "$_T")"
  say "  $(cmdline cp -- "$ROOT/build/go-toolchain" "$_T/build/go-toolchain") (when it exists)"
  # shellcheck disable=SC2086
  say "  $(cmdline make -C "$_T" $MAKE_TARGETS)"
  say "  $(cmdline mkdir -p "$_T/build/hook" "$_T/build/seat" "$_T/build/intake")"
  say "  cd $(cmdline "$_T") && $(cmdline CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$L_HOOK_EXE")" "./cmd/$L_HOOK_EXE")"
  say "  cd $(cmdline "$_T") && $(cmdline CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_SEAT_EXE")" "./cmd/$K_SEAT_EXE")"
  say "  cd $(cmdline "$_T") && $(cmdline CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_INTAKE_EXE")" "./cmd/$K_INTAKE_EXE")"
  say "step 5: the build information of each executable, and the manifest $_T/MANIFEST (sha256sum of each, in order)"
  say "step 6: the lead guard, then the stage; loaded $L_UNIT_PREFIX* units are printed, and an answer without the end line '$LEADS_END' refuses (leads-unknown) unless --end-leads; $ME stops no lead"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" "$LEADS_CMD")"
  if [ "$END_LEADS" = 1 ]; then
    say "  --end-leads is given: an answer that cannot be read is printed and does not refuse, and the stage gets $K_END_LEADS, so that the helper does not refuse when leads would end"
    say "  printf '%s\\n' $(cmdline "$K_END_LEADS_TEXT") > $(cmdline "$_T/$K_END_LEADS")"
    _end=$_T/$K_END_LEADS
  fi
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" "$STAGE_CMD")"
  # shellcheck disable=SC2086
  say "  $(cmdline scp -q -B -- $_files $_end "$_T/MANIFEST" "$_H:$K_STAGE/")"
  say "step 7: the install, and its smoke check; before it renames anything the helper refuses when the daemon's restart would end running leads (leads-would-end) unless --end-leads, and after the restart it counts the leads"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" sudo -n "$HELPER_ON_HOST" install)"
  say "step 8: the stage's clean-up, best effort"
  say "  $(cmdline ssh -T -o BatchMode=yes "$_H" "$CLEAN_CMD")"
  say "step 9: the summary: the commit, HOST, the twelve hashes and what is now pinned"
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
  for _v in L_LIB L_CONFIG L_WAIVER L_DIGESTS L_DAEMON_EXE L_HOLDER_EXE L_LAUNCHER_EXE L_HOME_EXE L_PROBE_EXE L_HOOK_EXE L_DESK_EXE L_WITNESS_EXE \
    L_RENDER_EXE L_RENDER_WITNESS_EXE L_DAEMON_UNIT L_HOME_UNIT L_LAUNCHER_UNIT L_RENDER_UNIT L_RENDER_WITNESS_UNIT L_RENDER_EGRESS_UNIT L_START_WORDS K_DEV_TAG K_HELPER K_STAGE \
    K_SEAT_EXE K_SEAT_UNIT K_SEAT_PATH K_SEAT_PLATFORM K_INTAKE_EXE L_UNIT_PREFIX K_END_LEADS K_END_LEADS_TEXT; do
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
  st_case "$(printf 'build\tCGO_ENABLED=0\nbuild\t-trimpath=true\n' | judge_build shared)" ok 'a static trimpath file judged as shared'
  st_case "$(printf 'build\t-trimpath=true\n' | judge_build other)" bad 'a kind that is neither dev nor shared'
  st_case "$(kind "$L_WITNESS_EXE")" dev 'the dev witness is judged as a dev executable'
  st_case "$(place "$L_WITNESS_EXE")" "build/devlaunch/$L_WITNESS_EXE" 'the dev witness is built into the dev build folder'
  for _n in "$L_RENDER_EXE" "$L_RENDER_WITNESS_EXE"; do
    st_case "$(kind "$_n")" dev "$_n is judged as a dev executable"
    st_case "$(place "$_n")" "build/devlaunch/$_n" "$_n is built into the dev build folder"
  done
  st_case "$(kind "$K_INTAKE_EXE")" shared 'the intake is judged as a shared executable, so a tag refuses it'
  st_case "$(place "$K_INTAKE_EXE")" "build/intake/$K_INTAKE_EXE" 'the intake is built into its own folder'

  # The seat is judged by its Go build information, here over files that exist
  # (the self-test writes none): a shell script, this script, an empty file and
  # a path that is nothing.
  st_case "$(judge_seat "$HELPER_SRC")" bad 'a shell script as the seat'
  st_case "$(judge_seat "$ROOT/qualification/devlaunch/$ME")" bad 'this script as the seat'
  st_case "$(judge_seat /dev/null)" bad 'an empty file as the seat'
  st_case "$(judge_seat "$ROOT/qualification/devlaunch/no-such-file")" bad 'a missing path as the seat'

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
  st_case "$(judge_preflight 0 "$_s" "helper-sha256 $_s${NL}check: ok${NL}leads before 2")" ok 'a preflight that passes'
  st_case "$(judge_preflight 0 "$_s" "helper-sha256 $_s${NL}check: ok")" 'refused: not-prepared' 'a preflight without the number of leads'
  st_case "$(judge_preflight 2 "$_s" "helper-sha256 $_s${NL}refused: production-host etc/authority-host")" 'refused: production-host etc/authority-host' 'a preflight the helper refuses'
  st_case "$(judge_preflight 0 "$_s" "helper-sha256 $(st_hex 6)${NL}check: ok")" 'refused: helper-mismatch' 'a preflight with another helper'

  # The lead guard.
  _u1=${L_UNIT_PREFIX}$(printf '%032d' 1)-holder.service _u2=${L_UNIT_PREFIX}$(printf '%032d' 1)-workload.service
  st_case "$(judge_leads 0 "$LEADS_END")" none 'the lead guard: a listing of no unit'
  st_case "$(judge_leads 0 " ${NL}$LEADS_END")" none 'the lead guard: a blank line lists no unit'
  st_case "$(judge_leads 0 "$_u1 loaded active running x${NL}$LEADS_END")" "loaded 1 $_u1" 'the lead guard: a loaded holder unit'
  st_case "$(judge_leads 0 "$_u1 loaded active running x${NL}$_u2 loaded failed failed y${NL}$LEADS_END")" "loaded 2 $_u1 $_u2" 'the lead guard: two units, one of them failed'
  st_case "$(judge_leads 0 "other.service loaded active running${NL}$LEADS_END")" 'loaded 1 ?' 'the lead guard: a line without the prefix still counts'
  st_case "$(judge_leads 0 "${L_UNIT_PREFIX}a\$b loaded active running${NL}$LEADS_END")" 'loaded 1 ?' 'the lead guard: a name with another character is not printed'
  _cr=$(printf '\r')
  for _v in "255:" "0:" "1:$LEADS_END" ":$LEADS_END" "0:$_u1 loaded active running x" "0:$LEADS_END${NL}x" "0:$LEADS_END${NL}$LEADS_END" "0:leads: listed." \
    "0:$LEADS_END$_cr" "0:$LEADS_END "; do
    st_case "$(judge_leads "${_v%%:*}" "${_v#*:}")" unknown "the lead guard: an answer that cannot be read, status and reply $(printf '%s' "$_v" | tr '\n\r' '/~')"
  done

  # The install.
  _hs='' _inst=''
  _i=0
  for _n in $EXES; do
    _i=$((_i + 1))
    _x=$(st_hex "$_i")
    _hs="$_hs $_x" _inst="$_inst${NL}installed $_n $_x"
  done
  _leads="leads before 2${NL}leads plan keep${NL}leads holder-build same${NL}leads closing 0"
  _head="helper-sha256 $_s${NL}check: ok${NL}$_leads$_inst${NL}pin digests written"
  _units="unit $L_HOME_UNIT inactive inactive not-active${NL}unit $L_LAUNCHER_UNIT active active restarted${NL}unit $L_DAEMON_UNIT active active restarted${NL}unit $K_SEAT_UNIT active active restarted"
  _units="$_units${NL}unit $L_RENDER_WITNESS_UNIT active active restarted${NL}unit $L_RENDER_UNIT inactive inactive not-active${NL}unit $L_RENDER_EGRESS_UNIT active active restarted"
  _tail="startline $L_LAUNCHER_UNIT ok${NL}controls $L_DAEMON_UNIT ready${NL}leads after reattached 2 closed 0${NL}install: ok"
  st_case "$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$_units${NL}$_tail")" 'ok written' 'an install with pin waiver written'
  st_case "$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver absent${NL}$_units${NL}$_tail")" 'ok absent' 'an install with pin waiver absent'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^installed $L_HOOK_EXE .*/installed $L_HOOK_EXE $(st_hex 9)/")")
  st_case "${_r%%:*}" smoke 'an install with another hash'
  _r=$(judge_install 0 "$_s" "$_hs" "helper-sha256 $_s${NL}check: ok${NL}$_leads$_inst${NL}pin waiver written${NL}$_units${NL}$_tail")
  st_case "${_r%%:*}" smoke 'an install without pin digests written'
  _r=$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$(printf '%s' "$_units" | sed "s/^unit $L_DAEMON_UNIT active active restarted/unit $L_DAEMON_UNIT active failed restarted/")${NL}$_tail")
  st_case "${_r%%:*}" smoke 'an active unit left inactive'
  _r=$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$(printf '%s' "$_units" | sed "s/^unit $L_DAEMON_UNIT active active restarted/unit $L_DAEMON_UNIT inactive active not-active/")${NL}$_tail")
  st_case "${_r%%:*}" smoke 'a unit that started during the install'
  _r=$(judge_install 0 "$_s" "$_hs" "$_head${NL}pin waiver written${NL}$_units${NL}startline $L_LAUNCHER_UNIT missing${NL}controls $L_DAEMON_UNIT ready${NL}leads after reattached 2 closed 0${NL}install: ok")
  st_case "${_r%%:*}" smoke 'a missing start line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^installed $K_SEAT_EXE ")")
  st_case "${_r%%:*}" smoke 'an install reply without the seat installed line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^installed $L_WITNESS_EXE ")")
  st_case "${_r%%:*}" smoke 'an install reply without the dev witness installed line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^installed $K_INTAKE_EXE ")")
  st_case "${_r%%:*}" smoke 'an install reply without the intake installed line'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^unit $K_SEAT_UNIT ")")
  st_case "${_r%%:*}" smoke 'an install reply without the seat unit line'
  for _n in "$L_RENDER_EXE" "$L_RENDER_WITNESS_EXE"; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^installed $_n ")")
    st_case "${_r%%:*}" smoke "an install reply without the installed line of $_n"
  done
  for _u in "$L_RENDER_UNIT" "$L_RENDER_WITNESS_UNIT" "$L_RENDER_EGRESS_UNIT"; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | grep -v "^unit $_u ")")
    st_case "${_r%%:*}" smoke "an install reply without the unit line of $_u"
  done
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $L_RENDER_UNIT inactive inactive not-active/unit $L_RENDER_UNIT inactive active not-active/")")
  st_case "${_r%%:*}" smoke 'a render unit that started during the install'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT active failed restarted/")")
  st_case "${_r%%:*}" smoke 'an active seat unit left inactive'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT inactive inactive not-installed/")")
  st_case "$_r" 'ok written' 'a seat unit that is not installed'
  for _v in 'inactive inactive restarted' 'active active not-active' 'active active would-restart' 'activating active restarted'; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_head${NL}pin waiver written${NL}$_units${NL}$_tail" | sed "s/^unit $K_SEAT_UNIT active active restarted/unit $K_SEAT_UNIT $_v/")")
    st_case "${_r%%:*}" smoke "a unit line whose action does not follow from its state: $_v"
  done
  # The leads in the install's reply: an edit of the good reply, and whether
  # --end-leads was given.
  _good="$_head${NL}pin waiver written${NL}$_units${NL}$_tail"
  for _v in '0|/^leads before/d' '0|/^leads plan/d' '0|/^leads holder-build/d' '0|/^leads closing/d' '0|/^leads after/d' '0|s/reattached 2 closed 0/reattached 2 closed 1/' \
    '0|s/leads closing 0/leads closing 1/; s/reattached 2 closed 0/reattached 2 closed 2/' '0|s/reattached 2/reattached 1/' '0|s/plan keep/plan none/' '0|s/plan keep/plan end/' '0|s/^leads after.*/leads after no-line/' '0|s/^leads after.*/leads after not-restarted/' \
    '0|s/before 2/before 02/' '0|s/before 2/before 1000/'; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_good" | sed "${_v#*|}")" "${_v%%|*}")
    st_case "${_r%%:*}" smoke "the leads in an install reply: ${_v#*|}"
  done
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_good" | sed 's/leads closing 0/leads closing 1/; s/reattached 2 closed 0/reattached 2 closed 1/')")
  st_case "$_r" 'ok written' 'the leads in an install reply: a lead that was closing before'
  _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_good" | sed 's/plan keep/plan end/; s/reattached 2 closed 0/reattached 0 closed 2/')" 1)
  st_case "$_r" 'ok written' 'the leads in an install reply: leads that end with --end-leads'
  for _v in '0 ok written' '1 ok written ended'; do
    _r=$(judge_install 0 "$_s" "$_hs" "$(printf '%s' "$_good" | sed "s/before 2/before 0/; s/plan keep/plan none/; s/reattached 2 closed 0/reattached 0 closed ${_v%% *}/")")
    st_case "$_r" "${_v#* }" "the leads in an install reply: the plan none, and the daemon closed ${_v%% *}"
  done
  _r='refused: leads-would-end DETAIL'
  st_case "$(judge_install 2 "$_s" "$_hs" "helper-sha256 $_s${NL}check: ok${NL}$_leads${NL}$_r" 0)" "$_r" 'the leads in an install reply: a refusal after the plan is still a refusal'
  _r='refused: waiver-stale not_after reached'
  st_case "$(judge_preflight 2 "$_s" "helper-sha256 $_s${NL}$_r")" "$_r" 'a stale waiver refuses before staging'
  st_case "$(judge_install 2 "$_s" "$_hs" "helper-sha256 $_s${NL}$_r")" "$_r" 'a stale waiver at install is still a refusal'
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
    'refused: helper-mismatch') refuse helper-mismatch "the deploy helper on $HOST is not this checkout's qualification/devlaunch/deploy-root.sh: it must be reinstalled from this checkout's file, also with --rev (qualification/devlaunch/README.md, the one-time steps, step 2)" ;;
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
  mkdir -p -- "$TMPTREE/build/hook" "$TMPTREE/build/seat" "$TMPTREE/build/intake" || refuse build 'cannot make the hook, seat and intake folders'
  (cd "$TMPTREE" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$L_HOOK_EXE")" "./cmd/$L_HOOK_EXE") >&2 || refuse build 'the hook did not build'
  (cd "$TMPTREE" && CGO_ENABLED=0 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_SEAT_EXE")" "./cmd/$K_SEAT_EXE") >&2 || refuse build 'the seat did not build'
  (cd "$TMPTREE" && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o "$(place "$K_INTAKE_EXE")" "./cmd/$K_INTAKE_EXE") >&2 || refuse build 'the intake did not build'

  say "step 5: the build information of each executable, and the manifest"
  MAN='' HASHES='' FILES=''
  for _n in $EXES; do
    _f=$TMPTREE/$(place "$_n")
    if [ -L "$_f" ] || [ ! -f "$_f" ] || [ ! -x "$_f" ]; then refuse build "$_n is not a built executable"; fi
    if [ "$_n" = "$K_SEAT_EXE" ]; then
      [ "$(judge_seat "$_f")" = ok ] || refuse build-info "$_n"
    else
      [ "$(judge_build "$(kind "$_n")" < "$_f")" = ok ] || refuse build-info "$_n"
    fi
    _h=$(sha256sum < "$_f") || refuse build "cannot hash $_n"
    MAN="$MAN${_h%% *}  $_n$NL" HASHES="$HASHES ${_h%% *}" FILES="$FILES$NL$_f"
  done
  printf '%s' "$MAN" > "$TMPTREE/MANIFEST" || refuse build 'cannot write the manifest'

  say "step 6: the lead guard, then the stage on $HOST"
  # The listing's standard error is dropped, so nothing the host writes there
  # reaches the terminal uncleaned; a refusal gives ssh's exit status instead.
  _reply=$(ssh -T -o BatchMode=yes "$HOST" "$LEADS_CMD" < /dev/null 2>/dev/null)
  _rc=$?
  _j=$(judge_leads "$_rc" "$_reply")
  case $_j in
    none) say "  no managed unit is loaded on $HOST" ;;
    'loaded '*)
      _n=${_j#loaded } _names=${_j#loaded * }
      _n=${_n%% *}
      if [ "$END_LEADS" = 1 ]; then
        say "  --end-leads: on $HOST, $_n loaded managed unit(s): $_names; the helper installs also when the daemon's restart ends the running leads; $ME stops no lead"
      else
        say "  on $HOST, $_n loaded managed unit(s): $_names; the helper refuses when the daemon's restart would end a running lead"
      fi
      ;;
    *)
      _why="the managed units on $HOST could not be listed (ssh exited $_rc, or the reply has not the end line), so a lead may be running"
      [ "$END_LEADS" = 1 ] || refuse leads-unknown "$_why; give --end-leads to deploy anyway"
      say "  --end-leads: $_why; $ME stops no lead"
      ;;
  esac
  if [ "$END_LEADS" = 1 ]; then
    printf '%s\n' "$K_END_LEADS_TEXT" > "$TMPTREE/$K_END_LEADS" || refuse stage "cannot write $K_END_LEADS"
    FILES="$FILES$NL$TMPTREE/$K_END_LEADS"
  fi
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
  _j=$(judge_install "$_rc" "$HSHA" "$HASHES" "$_reply" "$END_LEADS")

  say "step 8: the stage's clean-up"
  ssh -T -o BatchMode=yes "$HOST" "$CLEAN_CMD" < /dev/null || say "  the stage on $HOST was not emptied"

  case $_j in
    'ok written' | 'ok absent' | 'ok written ended' | 'ok absent ended') ;;
    'refused: '*) say "$_j"; exit 2 ;;
    *) say "$_j"; exit 1 ;;
  esac
  say "step 9: the summary"
  say "commit $COMMIT" "host $HOST"
  printf '%s' "$MAN" | sed 's/^/  /'
  _ok=${_j#ok }
  notice "${_ok% ended}"
  case $_ok in *' ended') say "$ENDED_NOTICE" ;; esac
  exit 0
}

# --- the modes ----------------------------------------------------------------

[ "$(id -u)" != 0 ] || refuse root "$ME runs as the lead's own user, never as root"

MODE='' HOST='' HOST_SET=0 REV=HEAD REV_SET=0 END_LEADS=0
while [ $# -gt 0 ]; do
  case $1 in
    --run | --dry | --self-test) [ -z "$MODE" ] || usage; MODE=${1#--} ;;
    --end-leads) [ "$END_LEADS" = 0 ] || usage; END_LEADS=1 ;;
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
[ "$MODE" != self-test ] || { [ "$HOST_SET" = 0 ] && [ "$REV_SET" = 0 ] && [ "$END_LEADS" = 0 ]; } || usage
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
