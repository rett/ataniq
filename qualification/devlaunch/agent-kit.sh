#!/bin/sh
# agent-kit.sh: the dev agent kit of the scratch machine. For one project's
# lead it renders root's managed inputs file (format version 3, with pinned
# skills and root's start card words), the role's sources and a copy of the
# stand-in agent into a new folder of the lead's, and prints the root steps
# that provision that lead: the workspace and the lead's clone, the agent's
# copy, the sandbox inputs file with its sources and lock, a read-back check,
# the prepare mode run as the workload user, and the stamp. It runs none of
# them. Read README.md beside this file first (the section The agent kit).
#
#   agent-kit.sh --dry
#   agent-kit.sh --self-test
#   agent-kit.sh --self-test case DIR
#   agent-kit.sh --self-test write ROOT OUT
#   agent-kit.sh --write OUT --projects FILE --project NAME --upstream PATH
#                --provider-host NAME [--branch NAME] [--revision N]
#                [--pasta PATH] [--bwrap PATH] [--standin PATH]
#
# Who runs what. --write is the lead's to run, on the scratch machine only,
# never on the authority host or the AI host: it refuses a host that shows a
# production marker of internal/hostlayout or that lacks the dev folders. Any
# other agent runs this script only with --dry or --self-test. The kit never
# runs as root, never runs git, runuser, install, chown or the prepare mode,
# never runs the stand-in or any executable of the managed path, and never
# starts, enables or reloads a unit: those words appear only in the text of the
# steps it prints. On the scratch machine the lead types each root step, logged;
# on every other host the steps are the owner's hand, as root. Every start still
# needs the seat decision.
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

# The programs the kit may run: id, awk, sed, tr, cat, wc, find and sha256sum to
# render and to self-test; mkdir, cp, chmod, stat and ls only in --write and the
# sample write (stat and ls only through marker_hit).
TOOLS='id awk sed tr cat wc find sha256sum mkdir cp chmod stat ls'

# The paths dev.names does not hold, each from its source.
L_SANDBOX_INPUTS=/etc/ataniq-devlaunch/sandbox-inputs # hostlayout dev SandboxInputs
L_AGENTS=/usr/lib/ataniq-devlaunch-agents # hostlayout dev AgentsDir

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

# The steps in order, each with who types it: root, lead (a root step the lead
# types on the scratch machine, each logged; on every other host the owner's
# hand, as root), lead (the lead's own account), rule (no command).
K_WHO='
after rule
workspace root, lead
mirror root, lead
clone root, lead
agent root, lead
inputs root, lead
check lead
prepare root, lead
stamp root, lead
start rule
'

# The values the kit fixes for the stand-in. Each says where it comes from.
K_LAYOUT_ROLE=lead # the managed lead's layout role
K_RUNTIME=claude # internal/leadsandbox/profile Claude: the runtime the stand-in poses as
K_RUNTIME_VERSION=2.1.325 # RUNTIME_VERSION of qualification/canary/run/canary-prepare.sh, the canary's tested version
K_NEVER_1=/root # the never-mounted list, first: a person's folder that does not exist inside
K_NEVER_2=/var/lib # the never-mounted list, second: the hosts' state folders, absent inside. a person's home folder cannot be listed: the sandbox has its own home folder below that name, and assertions 1 and 6 refuse a list that names a path that exists or is mounted inside
K_MARKER=guard-hook # managed_marker: the guard hook's name, the text the managed settings hold (canary-prepare.sh GUARD_MARKER)
K_QARGI_INSIDE=/ataniq/qargi # internal/leadsandbox/profile QargiInside
K_AGENT_INSIDE=/ataniq/agent # internal/leadsandbox/profile AgentInside
K_MIRROR_INSIDE=/ataniq/mirror # internal/leadsandbox/profile MirrorRootInside; the mirror is MirrorRootInside/PROJECT.git
K_RECORDS_INSIDE=/ataniq/records # qargi_records_inside, as canary-prepare.sh writes it
K_TERM=xterm-256color # terminal.term of canary pass A
K_TIME_LIMIT=60 # time_limit_seconds of canary pass A
K_AGENT_NAME=ataniq-canary-standin # the stand-in's file name, as make canary-build builds it
K_STANDIN_DIR=standin # the stand-in's folder below the agents folder (N7 4.4)
K_HOOK_DIR=qargi-standin # the guard hook's folder below the agents folder; the inputs' qargi_install
K_PASTA_NAME=pasta # the copy of the file --pasta leads to is named pasta so that passt runs as pasta
K_SANDBOX_PROFILE='ataniq lead sandbox' # the card's sandbox.profile
K_SANDBOX_REVISION=5 # internal/leadsandbox/profile Version, the card's sandbox.revision
K_EGRESS='IPv4 internet open; private, metadata and host addresses denied; checked at start' # the card's sandbox.egress: the card text of drop-local/1, internal/leadsandbox/sandboxnet; the holder refuses another
K_EGRESS_REVISION=2 # the card's sandbox.egress_revision: the card revision of the same policy
K_BUDGET='stand-in: no provider calls' # the card's budget
K_CARD_NAME=standin # the card's provider.name
K_CARD_MODE=none # the card's provider.permission_mode
K_CARD_CLASS=stand-in # the card's provider.class
# The profile digest of the golden inputs: the digest the holder computes from
# them. It holds no host path, role, project or provider host, so one constant
# serves every project on the host; it does hold the render gate row, which
# sources.render_gate_dir (dev.names RENDER_RUN) adds to every file the kit
# renders. It is not computed here: a test of
# internal/leadholder/sandboxstart holds it to ProfileDigest.
K_PROFILE_DIGEST=9edbf5b0baac3cf4883fd2f5da8b118f239cd6f536e010f544ad83bbaf6060fa

ME=agent-kit.sh
NL='
'
TAB=$(printf '\t')
IFS=" $TAB$NL"
# The names dev.names must hold, each once.
NAMES_WANT='MODE LIB_DIR CONFIG_DIR DAEMON_EXE PROBE_EXE WORKLOAD_PREFIX LAUNCHER_PROJECTS RENDER_RUN'

ERR=''
ROOT=/
ROOTP=''
SAMPLE=0
LIVE=1
ST_MODE=0
OUT=''
OUTP=''
REPO=''
HERE=''
ST=''
PROJECTS_FILE=''
STANDIN=''

# --- messages -----------------------------------------------------------------

say() { printf '%s\n' "$*"; }

# refuse CODE DETAIL: a refusal before anything was made.
refuse() {
  printf 'refused: %s %s\n' "$1" "$2" >&2
  exit 2
}

# refuse_err: the refusal a judge left in ERR.
refuse_err() {
  printf '%s\n' "$ERR" >&2
  exit 2
}

usage() {
  refuse usage "$ME --dry | --self-test | --self-test case DIR | --self-test write ROOT OUT | --write OUT --projects FILE --project NAME --upstream PATH --provider-host NAME [--branch NAME] [--revision N] [--pasta PATH] [--bwrap PATH] [--standin PATH]"
}

# --- the host's marker judge: byte for byte deploy-root.sh's -----------------------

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
  # N7 4.1: the agents folder is not the trust root. It is not the dev
  # executable folder and lies neither below nor above it.
  case $L_AGENTS/ in
    "$N_LIB_DIR"/* | "$N_LIB_DIR/")
      ERR='refused: names agents folder is the executable folder or lies below it'
      return 1
      ;;
  esac
  case $N_LIB_DIR/ in
    "$L_AGENTS"/*)
      ERR='refused: names agents folder lies above the executable folder'
      return 1
      ;;
  esac
  return 0
}

# --- judging text -----------------------------------------------------------------

# bad_bytes ALLOWED VALUE: the number of bytes of VALUE outside the tr set
# ALLOWED (a tr -d set). A value that ends in LF counts it.
bad_bytes() {
  _bb=$(printf '%s' "$2" | tr -d "$1" | wc -c)
  printf '%s' $((_bb + 0))
}

# plain_path VALUE: an absolute clean path of letters, digits and . _ + - /,
# which is the form every path in a printed command and in the inputs has.
plain_path() {
  case $1 in
    /*) ;;
    *) return 1 ;;
  esac
  case $1 in
    / | */ | *//* | */./* | */../* | */. | */..) return 1 ;;
  esac
  [ "$(bad_bytes 'A-Za-z0-9._+/-' "$1")" -eq 0 ]
}

# below_or_equal PATH DIR: PATH is DIR or lies below it.
below_or_equal() {
  case $1 in
    "$2" | "$2"/*) return 0 ;;
  esac
  return 1
}

# --- the arguments ------------------------------------------------------------------

reset_args() {
  A_PROJECT='' A_UPSTREAM='' A_BRANCH='' A_PROVIDER='' A_REVISION='' A_PASTA='' A_BWRAP=''
  A_PROJECTS_SET='' A_STANDIN_SET=''
  S_PROJECT='' S_WS='' S_WU='' S_WUID='' S_WGID=''
}

# parse_opts: the closed option list, each at most once, each with a value.
parse_opts() {
  while [ $# -gt 0 ]; do
    _o=$1
    case $_o in
      --projects | --standin)
        if [ "$ST_MODE" = 1 ]; then
          ERR="refused: usage $_o is the self-test's own: the sample files stand in for it"
          return 1
        fi
        ;;
      --project | --upstream | --branch | --provider-host | --revision | --pasta | --bwrap) ;;
      *)
        ERR='refused: usage an option is not one of the closed list'
        return 1
        ;;
    esac
    if [ $# -lt 2 ]; then
      ERR="refused: usage $_o has no value"
      return 1
    fi
    _v=$2
    if [ -z "$_v" ]; then
      ERR="refused: usage $_o has an empty value"
      return 1
    fi
    case $_o in
      --projects) [ -z "$A_PROJECTS_SET" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_PROJECTS_SET=$_v ;;
      --standin) [ -z "$A_STANDIN_SET" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_STANDIN_SET=$_v ;;
      --project) [ -z "$A_PROJECT" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_PROJECT=$_v ;;
      --upstream) [ -z "$A_UPSTREAM" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_UPSTREAM=$_v ;;
      --branch) [ -z "$A_BRANCH" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_BRANCH=$_v ;;
      --provider-host) [ -z "$A_PROVIDER" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_PROVIDER=$_v ;;
      --revision) [ -z "$A_REVISION" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_REVISION=$_v ;;
      --pasta) [ -z "$A_PASTA" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_PASTA=$_v ;;
      --bwrap) [ -z "$A_BWRAP" ] || { ERR="refused: usage $_o is given twice"; return 1; }; A_BWRAP=$_v ;;
    esac
    shift 2
  done
  return 0
}

# The projects file: one line per project, the seven members in order, single
# blanks (the grammar of internal/launcher parseProjects). It prints
# "ERR refused: ..." for the first refusal, else "OK COUNT USER UID GID
# WORKSPACE" of the line of the wanted project (the last one when it appears
# twice: the count says so).
AWK_PROJECTS='
function bad(r) { print "ERR refused: projects LINE " NR ": " r; done = 1; exit 0 }
function id(s) { return s ~ /^[1-9][0-9]*$/ && length(s) <= 5 && s + 0 <= 60999 }
function count(s, zero) { return length(s) <= 11 && (zero ? s ~ /^(0|[1-9][0-9]*)$/ : s ~ /^[1-9][0-9]*$/) }
function account(s, what,   a) {
  if (split(s, a, ":") != 3) bad(what ": not USER:UID:GID")
  if (a[1] !~ /^[a-z0-9-]+$/) bad(what ": the user is not lower-case letters, digits and hyphens")
  if (!id(a[2])) bad(what ": the uid is not a canonical decimal from 1 to 60999")
  if (!id(a[3])) bad(what ": the gid is not a canonical decimal from 1 to 60999")
  return a[1] " " a[2] " " a[3]
}
BEGIN { n = split("project holder workload workspace memory swap tasks", key, " ") }
{
  if ($0 == "" || substr($0, 1, 1) == "#") next
  if ($0 !~ /^[^ ]+( [^ ]+)+$/ || split($0, f, " ") != 7) bad("the members are not the seven of a project, one blank apart")
  for (i = 1; i <= n; i++) {
    if (index(f[i], key[i] "=") != 1 || length(f[i]) == length(key[i]) + 1) bad("member " i " is not " key[i] "=VALUE in order")
    v[i] = substr(f[i], length(key[i]) + 2)
  }
  if (length(v[1]) > 63 || v[1] !~ /^[a-z][a-z0-9-]*[a-z0-9]$|^[a-z]$/) bad("the project name is not 1 to 63 bytes of lower-case letters, digits and inner hyphens, starting with a letter")
  holder = account(v[2], "holder")
  work = account(v[3], "workload")
  if (!count(v[5], 0) || !count(v[6], 1) || !count(v[7], 0)) bad("memory, swap and tasks are not canonical numbers")
  if (v[1] == want) {
    seen++
    split(work, w, " ")
    u = w[1]
    if (substr(u, 1, length(wprefix)) != wprefix || length(u) != length(wprefix) + 2 || substr(u, length(wprefix) + 1) !~ /^[0-9][0-9]$/ || substr(u, length(wprefix) + 1) == "00") bad("workload: the user is not the layout prefix and two digits, 01 to 99")
    out = seen " " work " " v[4]
  }
}
END { if (!done) print "OK " out }
'

# judge_projects: the projects file, and the wanted project's line.
judge_projects() {
  _f=$PROJECTS_FILE
  if [ ! -f "$_f" ] || [ ! -r "$_f" ]; then
    ERR='refused: projects the file is not a readable regular file'
    return 1
  fi
  _sz=$(wc -c < "$_f")
  if [ $((_sz + 0)) -gt 8192 ]; then
    ERR='refused: projects the file is over 8 KiB'
    return 1
  fi
  _bad=$(tr -d '\012 -~' < "$_f" | wc -c)
  if [ $((_bad + 0)) -ne 0 ]; then
    ERR='refused: projects the file holds a byte that is not printable ASCII or LF (a CR or a tab, say)'
    return 1
  fi
  _nl=$(tr -cd '\012' < "$_f" | wc -c)
  _nr=$(awk 'END { print NR }' "$_f")
  if [ $((_nl + 0)) -ne $((_nr + 0)) ]; then
    ERR='refused: projects the last line has no LF'
    return 1
  fi
  _res=$(awk -v want="$A_PROJECT" -v wprefix="$N_WORKLOAD_PREFIX" "$AWK_PROJECTS" "$_f")
  case $_res in
    'ERR '*)
      ERR=${_res#ERR }
      return 1
      ;;
    'OK ') ERR='refused: project not in the projects file'; return 1 ;;
  esac
  set -- ${_res#OK }
  if [ "$1" != 1 ]; then
    ERR='refused: projects project twice'
    return 1
  fi
  S_WU=$2 S_WUID=$3 S_WGID=$4 S_WS=$5
  return 0
}

# judge_workspace: the wanted project's workspace, as the start card and the
# never-mounted list take it.
judge_workspace() {
  _w=$S_WS
  if ! plain_path "$_w"; then
    ERR='refused: workspace is not an absolute clean path of letters, digits and . _ + - /'
    return 1
  fi
  if [ "${#_w}" -gt 96 ]; then
    ERR='refused: workspace is longer than 96 bytes (the start card limit)'
    return 1
  fi
  for _d in home root usr etc proc sys dev run tmp boot var/tmp; do
    case $_w in
      "/$_d" | "/$_d/"*)
        ERR='refused: workspace is a folder of the system or a person (never mounted, or the system'"'"'s)'
        return 1
        ;;
    esac
  done
  return 0
}

# judge_all ARGS: step 1 of --write. Everything that needs no read of the host
# but the projects file: the arguments and that file.
judge_all() {
  reset_args
  parse_opts "$@" || return 1
  S_PROJECT=$A_PROJECT
  if [ "$ST_MODE" = 0 ]; then
    [ -n "$A_PROJECTS_SET" ] || { ERR='refused: usage --projects is required'; return 1; }
    PROJECTS_FILE=$A_PROJECTS_SET
  fi
  [ -n "$A_PROJECT" ] || { ERR='refused: usage --project is required'; return 1; }
  [ -n "$A_UPSTREAM" ] || { ERR='refused: usage --upstream is required'; return 1; }
  [ -n "$A_PROVIDER" ] || { ERR='refused: usage --provider-host is required'; return 1; }
  [ -n "$A_BRANCH" ] || A_BRANCH=develop
  [ -n "$A_REVISION" ] || A_REVISION=1
  [ -n "$A_PASTA" ] || A_PASTA=/usr/bin/pasta
  [ -n "$A_BWRAP" ] || A_BWRAP=/usr/bin/bwrap
  if [ "$ST_MODE" = 0 ]; then
    STANDIN=${A_STANDIN_SET:-$REPO/build/canary/$K_AGENT_NAME}
  fi
  judge_project || return 1
  judge_projects || return 1
  judge_workspace || return 1
  judge_upstream || return 1
  judge_branch || return 1
  judge_provider || return 1
  judge_revision || return 1
  judge_tools || return 1
  return 0
}

# judge_project: the --project value, the grammar of leadrole.ValidProject
# with a letter first.
judge_project() {
  _p=$A_PROJECT
  case $_p in
    [a-z]*) ;;
    *)
      ERR='refused: project --project does not start with a lower-case letter'
      return 1
      ;;
  esac
  case $_p in
    *- )
      ERR='refused: project --project ends with a hyphen'
      return 1
      ;;
  esac
  if [ "${#_p}" -gt 63 ] || [ "$(bad_bytes 'a-z0-9-' "$_p")" -ne 0 ]; then
    ERR='refused: project --project is not 1 to 63 bytes of lower-case letters, digits and hyphens'
    return 1
  fi
  return 0
}

# judge_upstream: the disposable mirror project the mirror is cloned from.
judge_upstream() {
  if ! plain_path "$A_UPSTREAM"; then
    ERR='refused: upstream --upstream is not an absolute clean path of letters, digits and . _ + - /'
    return 1
  fi
  if below_or_equal "$A_UPSTREAM" "$S_WS"; then
    ERR='refused: upstream --upstream is the workspace or lies below it'
    return 1
  fi
  return 0
}

# judge_branch: the branch the lead's clone is made on.
judge_branch() {
  _b=$A_BRANCH
  if [ "${#_b}" -gt 64 ] || [ "$(bad_bytes 'A-Za-z0-9._/-' "$_b")" -ne 0 ]; then
    ERR='refused: branch --branch is not 1 to 64 bytes of letters, digits and . _ / -'
    return 1
  fi
  case $_b in
    -* | /* | .*)
      ERR='refused: branch --branch starts with a hyphen, a slash or a dot'
      return 1
      ;;
    *..* | *//*)
      ERR='refused: branch --branch holds two dots or two slashes in a row'
      return 1
      ;;
    */ | *.lock)
      ERR='refused: branch --branch ends with a slash or .lock'
      return 1
      ;;
  esac
  return 0
}

# judge_provider: the host name assertion 4 looks up. In a live --write a
# reserved name is refused (N7 4.4); the self-test keeps one under .invalid.
judge_provider() {
  _h=$A_PROVIDER
  if [ "$LIVE" = 1 ]; then
    for _tld in invalid test example localhost; do
      case $_h in
        "$_tld" | *."$_tld")
          ERR='refused: provider-host reserved: --provider-host names a reserved top-level name, which a live file must not hold'
          return 1
          ;;
      esac
    done
  fi
  _r=$(printf '%s\n' "$_h" | awk '
    { if (length($0) > 253) { print "is longer than 253 bytes"; exit }
      n = split($0, l, ".")
      if (n < 2) { print "has fewer than two labels"; exit }
      for (i = 1; i <= n; i++) {
        if (length(l[i]) < 1 || length(l[i]) > 63) { print "has an empty label, a trailing dot or a label over 63 bytes"; exit }
        if (l[i] !~ /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/) { print "has a label that is not lower-case letters, digits and inner hyphens"; exit }
      }
      if (l[n] !~ /[^0-9]/) { print "has a last label of digits only"; exit }
    }')
  if [ -n "$_r" ] || [ "$(bad_bytes 'a-z0-9.-' "$_h")" -ne 0 ]; then
    ERR="refused: provider-host --provider-host ${_r:-is not a lower-case host name}"
    return 1
  fi
  return 0
}

# judge_revision: the card's definition.revision, a canonical unsigned decimal
# that fits 64 bits.
judge_revision() {
  _rv=$A_REVISION
  case $_rv in
    0) return 0 ;;
    [1-9]*) ;;
    *)
      ERR='refused: revision --revision is not a canonical unsigned decimal'
      return 1
      ;;
  esac
  if [ "$(bad_bytes '0-9' "$_rv")" -ne 0 ] || [ "${#_rv}" -gt 20 ]; then
    ERR='refused: revision --revision is not a canonical unsigned decimal that fits 64 bits'
    return 1
  fi
  if [ "${#_rv}" -eq 20 ] && awk -v a="$_rv" 'BEGIN { exit !((a "") > "18446744073709551615") }'; then
    ERR='refused: revision --revision does not fit 64 bits'
    return 1
  fi
  return 0
}

# judge_tools: the paths of pasta and bubblewrap, and the stand-in's.
judge_tools() {
  if ! plain_path "$A_PASTA"; then
    ERR='refused: tool --pasta is not an absolute clean path of letters, digits and . _ + - /'
    return 1
  fi
  if ! plain_path "$A_BWRAP"; then
    ERR='refused: tool --bwrap is not an absolute clean path of letters, digits and . _ + - /'
    return 1
  fi
  case $STANDIN in
    /*) ;;
    *)
      ERR='refused: standin --standin is not an absolute path'
      return 1
      ;;
  esac
  case $STANDIN in
    / | */ | *//* | */./* | */../* | */. | */.. | *' '* | *"'"* | *'"'*)
      ERR='refused: standin --standin is not a clean path without a blank or a quote'
      return 1
      ;;
  esac
  return 0
}

# judge_file ARGSFILE: the sample's way: the arguments are the lines of a file.
judge_file() {
  _af=$1
  if [ ! -f "$_af" ] || [ ! -r "$_af" ]; then
    ERR='refused: usage the args file is not a readable file'
    return 1
  fi
  set --
  while IFS= read -r _l || [ -n "$_l" ]; do
    set -- "$@" "$_l"
  done < "$_af"
  judge_all "$@"
}

# --- the rendered files ----------------------------------------------------------

# sha_stdin: propagate a failed hash before using the digest in a path or pin.
sha_stdin() {
  _sum=$(sha256sum) || return 1
  _hex=${_sum%% *}
  case $_hex in *[!0-9a-f]*) return 1 ;; esac
  [ "${#_hex}" -eq 64 ] && printf '%s\n' "$_hex"
}

# sha_text TEXT: the SHA-256 of TEXT and one LF, as the file holds it.
sha_text() { printf '%s\n' "$1" | sha_stdin; }

# set_dests: every destination, from the layout and the project.
set_dests() {
  D_PROBE=$N_LIB_DIR/$N_PROBE_EXE
  D_DIR=$L_SANDBOX_INPUTS/$S_PROJECT
  D_JSON=$D_DIR/lead.json
  D_LOCK=$D_DIR/lead.lock
  D_STAMP=$D_DIR/lead.provisioned
  D_SRC=$D_DIR/lead.d
  D_MS=$D_SRC/managed-settings.json
  D_GIDIR=$D_SRC/git-identity
  D_GI=$D_GIDIR/config
  D_SETS=$D_SRC/skills/$S_INS_SHA/sets
  D_GEN=$D_SETS/$S_MANIFEST_SHA
  D_INS=$D_GEN/instructions.md
  D_MANIFEST=$D_GEN/lead.skills.json
  SET_REL=skills/sets/$S_MANIFEST_SHA
  SKILL_REL=$SET_REL/standin/SKILL.md
  D_SKILLS=$D_GEN/packs
  D_ASSIGN=$D_SRC/assignment
  D_PROJ=$D_SRC/projection
  D_AGENT_DIR=$L_AGENTS/$K_STANDIN_DIR
  D_AGENT=$D_AGENT_DIR/$K_AGENT_NAME
  D_HOOK_DIR=$L_AGENTS/$K_HOOK_DIR
  D_HOOK=$D_HOOK_DIR/guard-hook
  D_TOOLS=$L_AGENTS/tools
  D_PASTA=$D_TOOLS/$K_PASTA_NAME
}

# render STANDIN_FILE: the rendered files, from the judged values, with the
# agent's hash taken from STANDIN_FILE (the copy in OUT when it is written).
render() {
  R_SKILL='This sample skill belongs to the dev stand-in.'
  S_FILE_SHA=$(sha_text "$R_SKILL") || return 1
  # managedprovision.PackDigest hashes path TAB file hash TAB exec bit LF.
  _pack_sha=$(sha_text "SKILL.md${TAB}${S_FILE_SHA}${TAB}0") || return 1
  R_MANIFEST=$(printf '{"packs":[{"name":"standin","files":[{"path":"SKILL.md","sha256":"%s","exec":false,"size":%d}]}]}' "$S_FILE_SHA" "$((${#R_SKILL} + 1))")
  S_MANIFEST_SHA=$(sha_text "$R_MANIFEST") || return 1
  R_AHASH=$(sha_stdin < "$1") || return 1
  R_MS=$(printf '{"permissions":{"defaultMode":"default"},"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"%s/%s"}]}]}}' "$K_QARGI_INSIDE" "$K_MARKER")
  R_INS='This lead is the dev stand-in. It follows no instruction.'
  R_GI="[user]${NL}${TAB}name = Dev Stand-in${NL}${TAB}email = standin@invalid"
  R_GH="#!/bin/sh${NL}exit 0"
  _msh=$(sha_text "$R_MS") || return 1
  S_INS_SHA=$(sha_text "$R_INS") || return 1
  set_dests
  R_INNER=$(printf '{"version":1,"canary":false,"project":"%s","layout_role":"%s","state_root":"%s/state","runtime_root":"%s/run","runtime":"%s","runtime_version":"%s",' \
    "$S_PROJECT" "$K_LAYOUT_ROLE" "$S_WS" "$S_WS" "$K_RUNTIME" "$K_RUNTIME_VERSION")
  R_INNER=$R_INNER$(printf '"executables":{"pasta":"%s","bwrap":"%s","probe":"%s"},' "$D_PASTA" "$A_BWRAP" "$D_PROBE")
  R_INNER=$R_INNER$(printf '"sources":{"agent_install":"%s","managed_settings":"%s","managed_settings_sha256":"%s","managed_marker":"%s","lead_skills":"%s","instruction_file":"%s","git_identity_dir":"%s","qargi_install":"%s","qargi_records_inside":"%s","assignment_dir":"%s","projection_dir":"%s","render_gate_dir":"%s"},' \
    "$D_AGENT_DIR" "$D_MS" "$_msh" "$K_MARKER" "$D_SKILLS" "$D_INS" "$D_GIDIR" "$D_HOOK_DIR" "$K_RECORDS_INSIDE" "$D_ASSIGN" "$D_PROJ" "$N_RENDER_RUN")
  R_INNER=$R_INNER$(printf '"never_mounted":["%s","%s"],"provider_host":"%s","terminal":{"term":"%s"},"time_limit_seconds":%s}' \
    "$K_NEVER_1" "$K_NEVER_2" "$A_PROVIDER" "$K_TERM" "$K_TIME_LIMIT")
  R_LEAD=$(printf '{"version":3,"project":"%s","layout_role":"%s","workspace":"%s","inputs":%s,' "$S_PROJECT" "$K_LAYOUT_ROLE" "$S_WS" "$R_INNER")
  R_LEAD=$R_LEAD$(printf '"agent":{"argv":["%s/%s"],"host_path":"%s","sha256":"%s","env":[]},"profile_digest":"%s",' \
    "$K_AGENT_INSIDE" "$K_AGENT_NAME" "$D_AGENT" "$R_AHASH" "$K_PROFILE_DIGEST")
  R_LEAD=$R_LEAD$(printf '"card":{"definition":{"revision":"%s"},"provider":{"name":"%s","build":"%s sha256:%s","permission_mode":"%s","class":"%s","remote_control_off":true,"workspace_hooks_off":true,"hook_settings_read_only":true},' \
    "$A_REVISION" "$K_CARD_NAME" "$K_AGENT_NAME" "$R_AHASH" "$K_CARD_MODE" "$K_CARD_CLASS")
  R_LEAD=$R_LEAD$(printf '"sandbox":{"profile":"%s","revision":"%s","egress":"%s","egress_revision":"%s"},"budget":"%s"},' \
    "$K_SANDBOX_PROFILE" "$K_SANDBOX_REVISION" "$K_EGRESS" "$K_EGRESS_REVISION" "$K_BUDGET")
  R_LEAD=$R_LEAD$(printf '"skills":{"manifest_path":"%s","manifest_sha256":"%s","instruction_sha256":"%s","packs":[{"name":"standin","sha256":"%s","files":1,"exec":0}]}}' \
    "$D_MANIFEST" "$S_MANIFEST_SHA" "$S_INS_SHA" "$_pack_sha")
  R_FILES="lead.json:R_LEAD managed-settings.json:R_MS instructions.md:R_INS lead.skills.json:R_MANIFEST $SKILL_REL:R_SKILL git-identity.config:R_GI guard-hook:R_GH"
  R_SUMS=''
  for _f in $R_FILES; do
    eval "_ct=\$${_f#*:}"
    _sha=$(sha_text "$_ct") || return 1
    R_SUMS="$R_SUMS$_sha  ${_f%%:*}$NL"
  done
  R_SUMS="$R_SUMS$R_AHASH  $K_AGENT_NAME"
}

# --- the steps ----------------------------------------------------------------------

# step ID TEXT: one line of the steps, the who from K_WHO.
step() {
  _who=$(printf '%s\n' "$K_WHO" | while read -r _a _b; do
    if [ "$_a" = "$1" ]; then printf '%s\n' "$_b"; fi
  done)
  printf 'step %s (%s): %s\n' "$1" "$_who" "$2"
}

# cmd COMMAND: a command of the step above, exactly as typed.
cmd() { printf '    $ %s\n' "$1"; }

# set_values: what the steps print. The placeholders of --dry are in capitals.
set_placeholders() {
  S_PROJECT=PROJECT S_WS=WORKSPACE S_WU=WORKLOAD S_WUID=WORKLOAD_UID S_WGID=WORKLOAD_GID
  S_MANIFEST_SHA=MANIFEST_SHA256 S_INS_SHA=INSTRUCTION_SHA256 S_FILE_SHA=SKILL_SHA256
  S_UPSTREAM=UPSTREAM S_BRANCH=BRANCH S_PASTA=PASTA S_OUT=OUT S_HEX=HEX
}

set_step_values() {
  S_UPSTREAM=$A_UPSTREAM S_BRANCH=$A_BRANCH S_PASTA=$A_PASTA S_HEX=HEX
}

# set_w: W, the prefix that runs a command as the workload user, in the
# workspace, with umask 077 and a clean environment.
set_w() {
  S_W="runuser -u $S_WU -- env -i PATH=/usr/bin:/bin HOME=/nonexistent GIT_CONFIG_NOSYSTEM=1 GIT_CONFIG_GLOBAL=/dev/null sh -c 'umask 077 && cd -- \"\$0\" && exec \"\$@\"' $S_WS"
}

# all_steps: the destinations and W from the values, then the steps.
all_steps() {
  set_dests
  set_w
  steps
}

# steps: every line is a call of step or cmd, or its continuation.
steps() {
  step after "run after the configuration kit's project and files steps (the workload account and the projects file $N_LAUNCHER_PROJECTS exist) and after a deploy that installed $D_PROBE; build the stand-in with make canary-build before --write. Each step below names who types it: root, lead is a root step that the lead types on the scratch machine, each logged to the drafts, and that is the owner's hand, as root, on every other host."
  step workspace "make the workspace folder of the workload user, mode 0700, and in it state, run, the mirror folder, the lead's folder and mailbox, and the project's published folder."
  cmd "mkdir -m 0700 -- $S_WS"
  cmd "chown -- $S_WUID:$S_WGID $S_WS"
  cmd "$S_W mkdir state run state/mirrors state/leads state/leads/$K_LAYOUT_ROLE state/mailbox state/mailbox/$K_LAYOUT_ROLE state/pub state/pub/$S_PROJECT"
  step mirror "clone the disposable mirror project into the exchange mirror as the workload user, then drop its remote, so that the mirror names no host path. $S_UPSTREAM must be readable by the workload user."
  cmd "$S_W git clone --mirror --no-hardlinks --template= -- $S_UPSTREAM state/mirrors/$S_PROJECT.git"
  cmd "$S_W git -C state/mirrors/$S_PROJECT.git remote remove origin"
  step clone "clone the lead's own tree from the mirror as the workload user, on the branch $S_BRANCH, and point its remote at the mirror's place inside the sandbox ($K_MIRROR_INSIDE/$S_PROJECT.git). Create the empty .git/info/exclude file that prepare needs."
  cmd "$S_W git clone --no-hardlinks --template= --branch $S_BRANCH -- state/mirrors/$S_PROJECT.git state/leads/$K_LAYOUT_ROLE/tree"
  cmd "$S_W git -C state/leads/$K_LAYOUT_ROLE/tree remote set-url origin $K_MIRROR_INSIDE/$S_PROJECT.git"
  cmd "$S_W mkdir state/leads/$K_LAYOUT_ROLE/tree/.git/info"
  cmd "$S_W touch state/leads/$K_LAYOUT_ROLE/tree/.git/info/exclude"
  step agent "install the agent's copy: the stand-in, the guard hook and a copy of the file the pasta path leads to, named pasta, root-owned and read-only, below $L_AGENTS and outside $N_LIB_DIR."
  cmd "install -d -o root -g root -m 0755 $L_AGENTS $D_AGENT_DIR $D_HOOK_DIR $D_TOOLS"
  cmd "install -o root -g root -m 0555 $S_OUT/$K_AGENT_NAME $D_AGENT"
  cmd "install -o root -g root -m 0555 $S_OUT/guard-hook $D_HOOK"
  cmd "install -o root -g root -m 0555 $S_PASTA $D_PASTA"
  step inputs "install the role's sources, the lock and, last, root's managed inputs file in $L_SANDBOX_INPUTS. Stop on any failed command. The lock is root's with the workload group, mode 0640, and empty."
  cmd "install -d -o root -g root -m 0755 $L_SANDBOX_INPUTS $D_DIR $D_SRC $D_GIDIR $D_ASSIGN $D_PROJ"
  cmd "install -o root -g root -m 0644 $S_OUT/managed-settings.json $D_MS"
  cmd "test ! -L $D_SRC/skills && test ! -L $D_SRC/skills/$S_INS_SHA && test ! -L $D_SETS && install -d -o root -g root -m 0555 $D_SRC/skills $D_SRC/skills/$S_INS_SHA $D_SETS"
  cmd "stage=\$(mktemp -d -- $D_SETS/.new.XXXXXXXX)"
  cmd 'install -d -o root -g root -m 0555 "$stage/packs" "$stage/packs/standin"'
  cmd "install -T -o root -g root -m 0444 $S_OUT/$SKILL_REL \"\$stage/packs/standin/SKILL.md\""
  cmd "install -T -o root -g root -m 0444 $S_OUT/instructions.md \"\$stage/instructions.md\""
  cmd "install -T -o root -g root -m 0444 $S_OUT/lead.skills.json \"\$stage/lead.skills.json\""
  cmd "(cd -- \"\$stage\" && printf '%s\n' '$S_FILE_SHA  packs/standin/SKILL.md' '$S_MANIFEST_SHA  lead.skills.json' '$S_INS_SHA  instructions.md' | sha256sum --check --status)"
  cmd "chmod 0555 -- \"\$stage\" && mv -nT -- \"\$stage\" $D_GEN"
  cmd 'if test -d "$stage"; then rm -r -- "$stage"; fi'
  cmd "test ! -L $D_GEN && cmp -s -- $S_OUT/instructions.md $D_INS && cmp -s -- $S_OUT/lead.skills.json $D_MANIFEST && diff -qr --no-dereference -- $S_OUT/$SET_REL $D_SKILLS >/dev/null 2>&1 || { echo 'skill generation differs' >&2; false; }"
  cmd "install -o root -g root -m 0644 $S_OUT/git-identity.config $D_GI"
  cmd "install -o root -g $S_WGID -m 0640 /dev/null $D_LOCK"
  cmd "install -o root -g root -m 0644 $S_OUT/lead.json $D_JSON"
  step check "read back what was installed, as the lead's own account: each file's hash is the HEX of its line in $S_OUT/SHA256SUMS, and the owners and modes are the table's of the README."
  cmd "sha256sum -- $D_JSON $D_MS $D_INS $D_MANIFEST $D_SKILLS/standin/SKILL.md $D_GI $D_HOOK $D_AGENT"
  cmd "stat -c '%U:%G %a %n' -- $D_JSON $D_MS $D_INS $D_MANIFEST $D_SKILLS/standin/SKILL.md $D_GI $D_HOOK $D_AGENT $D_LOCK"
  step prepare "run the prepare mode as the workload user, in the workspace; it takes the lock, makes the lead's folders and mount points, runs no git and writes no stamp. It must print one line and exit 0; on anything else stop, change nothing and report. It may be run again after a fix while no stamp exists."
  cmd "$S_W $D_PROBE --managed-prepare --inputs $D_JSON"
  step stamp "write the stamp, only after prepare exited 0; it is the last write, and a later re-provision starts by root removing it."
  cmd "install -o root -g root -m 0644 /dev/null $D_STAMP"
  step start "no step here starts a unit, a holder or a lead; every start needs the seat decision. On every host but the scratch machine each root, lead step above is the owner's hand, as root."
}

# --- --dry ---------------------------------------------------------------------

file_table() {
  set_dests
  say "file lead.json -> $D_JSON root:root 0644"
  say "file managed-settings.json -> $D_MS root:root 0644"
  say "file instructions.md -> $D_INS root:root 0444"
  say "file lead.skills.json -> $D_MANIFEST root:root 0444"
  say "file $SKILL_REL -> $D_SKILLS/standin/SKILL.md root:root 0444"
  say "file git-identity.config -> $D_GI root:root 0644"
  say "file guard-hook -> $D_HOOK root:root 0555"
  say "file $K_AGENT_NAME -> $D_AGENT root:root 0555"
  say "made lead.lock -> $D_LOCK root:$S_WGID 0640"
  say "made lead.provisioned -> $D_STAMP root:root 0644"
}

after_provisioning() {
  say "After enrollment and the stamp, root runs: $N_LIB_DIR/$N_DAEMON_EXE admin define --project $S_PROJECT"
  say "Select the lead at the desk, press w for its window, then s for its start card."
}

do_dry() {
  set_placeholders
  all_steps
  file_table
  after_provisioning
  say 'dry: nothing was written, installed or started'
}

# --- the write path ------------------------------------------------------------

# check_out: OUT is an absolute clean path that does not exist, in an existing
# folder, outside the checkout (the stand-in's copy and the rendered files never
# land where they could be committed), and the physical path of its parent holds
# no blank or control byte.
check_out() {
  case $OUT in
    /*) ;;
    *)
      ERR='refused: out OUT is not an absolute path'
      return 1
      ;;
  esac
  if ! plain_path "$OUT"; then
    ERR='refused: out OUT is not a clean path of letters, digits and . _ + - /'
    return 1
  fi
  if [ -e "$OUT" ] || [ -L "$OUT" ]; then
    ERR='refused: out OUT exists'
    return 1
  fi
  _par=${OUT%/*}
  [ -n "$_par" ] || _par=/
  if [ ! -d "$_par" ]; then
    ERR='refused: out the parent of OUT is not an existing folder'
    return 1
  fi
  # The marker keeps a trailing newline of the physical path ($(...) drops
  # them); the one pwd adds is cut. The path, which a link on the way may lead
  # anywhere, is judged before OUTP is built from it for the two rules below.
  _pp=$(cd "$_par" && pwd -P && printf .) || {
    ERR='refused: out the parent of OUT cannot be entered'
    return 1
  }
  _pp=${_pp%.}
  _pp=${_pp%?}
  if [ "$(printf '%s' "$_pp" | tr -d '!-~' | wc -c | tr -d ' ')" != 0 ]; then
    ERR='refused: out the physical path of OUT holds a blank or a control byte'
    return 1
  fi
  case $_pp in
    /) OUTP=/${OUT##*/} ;;
    *) OUTP=$_pp/${OUT##*/} ;;
  esac
  if [ "$SAMPLE" = 1 ]; then
    case $OUTP/ in
      "$ROOT"/*) ;;
      *)
        ERR='refused: sample OUT is not below ROOT'
        return 1
        ;;
    esac
  fi
  case $OUTP/ in
    "$REPO"/*)
      ERR='refused: out OUT lies in the checkout: the stand-in copy and the rendered files stay out of the repository'
      return 1
      ;;
  esac
  return 0
}

# host_checks: a production marker, then the dev folders, the probe, the stamp,
# the tools, the stand-in and the upstream.
host_checks() {
  for _m in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    if marker_hit "${_m%%:*}" "${_m#*:}"; then
      ERR="refused: production-host ${_m#*:}"
      return 1
    fi
  done
  if [ ! -d "$ROOTP$N_CONFIG_DIR" ]; then
    ERR='refused: no-dev-config the dev configuration folder is missing: the deploy kit'"'"'s one-time steps come first'
    return 1
  fi
  if [ ! -d "$ROOTP$N_LIB_DIR" ]; then
    ERR='refused: no-dev-libdir the dev executable folder is missing: the deploy kit'"'"'s one-time steps come first'
    return 1
  fi
  if [ -L "$ROOTP$N_LIB_DIR/$N_PROBE_EXE" ] || [ ! -f "$ROOTP$N_LIB_DIR/$N_PROBE_EXE" ]; then
    ERR='refused: no-probe the probe is not a regular file in the dev executable folder: the deploy kit comes first'
    return 1
  fi
  if [ -e "$ROOTP$L_SANDBOX_INPUTS/$S_PROJECT/lead.provisioned" ] || [ -L "$ROOTP$L_SANDBOX_INPUTS/$S_PROJECT/lead.provisioned" ]; then
    ERR='refused: provisioned the lead has its stamp: removing it is root'"'"'s deliberate act'
    return 1
  fi
  if [ -L "$ROOTP$A_BWRAP" ] || [ ! -f "$ROOTP$A_BWRAP" ]; then
    ERR='refused: tool --bwrap is not a regular file (a link is refused)'
    return 1
  fi
  if [ ! -f "$ROOTP$A_PASTA" ]; then
    ERR='refused: tool --pasta does not lead to a file'
    return 1
  fi
  if [ -L "$STANDIN" ] || [ ! -f "$STANDIN" ] || [ ! -s "$STANDIN" ]; then
    ERR='refused: standin --standin is not a regular, non-empty file (a link is refused; make canary-build builds it)'
    return 1
  fi
  if [ ! -d "$ROOTP$A_UPSTREAM" ]; then
    ERR='refused: upstream --upstream is not a folder'
    return 1
  fi
  return 0
}

failed() {
  printf 'failed: %s\n' "$1" >&2
  exit 1
}

# do_write: the common code of --write and the sample write, after step 1.
do_write() {
  check_out || refuse_err
  host_checks || refuse_err
  mkdir -m 0700 -- "$OUT" || refuse out 'OUT could not be made'
  cp -- "$STANDIN" "$OUT/$K_AGENT_NAME" && chmod 0600 -- "$OUT/$K_AGENT_NAME" || failed 'the copy of the stand-in could not be made'
  render "$OUT/$K_AGENT_NAME" || failed 'could not hash the managed inputs or sources'
  mkdir -p -- "$OUT/$SET_REL/standin" || failed 'the skill set directory could not be made'
  S_OUT=$OUT
  set_step_values
  S_STEPS=$(all_steps)
  for _f in $R_FILES; do
    _nm=${_f%%:*}
    eval "_ct=\$${_f#*:}"
    if ! printf '%s\n' "$_ct" > "$OUT/$_nm" || ! chmod 0600 -- "$OUT/$_nm"; then
      failed "the file $_nm could not be written"
    fi
    _sha=$(sha_text "$_ct") || failed "the file $_nm could not be hashed"
    say "wrote $_nm sha256 $_sha"
  done
  say "wrote $K_AGENT_NAME sha256 $R_AHASH"
  if ! printf '%s\n' "$R_SUMS" > "$OUT/SHA256SUMS" || ! chmod 0600 -- "$OUT/SHA256SUMS" ||
    ! printf '%s\n' "$S_STEPS" > "$OUT/STEPS" || ! chmod 0600 -- "$OUT/STEPS"; then
    failed 'SHA256SUMS or STEPS could not be written'
  fi
  say "$S_STEPS"
  after_provisioning
  say 'write: ok'
}

# --- the sample write ----------------------------------------------------------

# sample_write ROOT OUT: the write path over a sample tree.
sample_write() {
  ROOT=$1 OUT=$2
  case $ROOT in
    /) refuse sample 'ROOT is the root of the host' ;;
  esac
  if [ ! -d "$ROOT" ] || [ "$(cd "$ROOT" 2>/dev/null && pwd -P)" != "$ROOT" ]; then
    refuse sample 'ROOT is not a folder at its physical path'
  fi
  if [ -L "$ROOT/.devlaunch-agent-kit-sample" ] || [ ! -f "$ROOT/.devlaunch-agent-kit-sample" ]; then
    refuse sample 'ROOT holds no regular file .devlaunch-agent-kit-sample'
  fi
  ROOTP=$ROOT SAMPLE=1 LIVE=0 ST_MODE=1
  PROJECTS_FILE=$ST/sample/projects STANDIN=$ST/sample/standin
  judge_file "$ST/sample/args" || refuse_err
  do_write
}

# --- --write -------------------------------------------------------------------

real_write() {
  OUT=${1-}
  [ -n "$OUT" ] || usage
  shift
  ROOT=/ ROOTP='' SAMPLE=0 LIVE=1 ST_MODE=0
  judge_all "$@" || refuse_err
  do_write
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

# st_cmp NAME TEXT: TEXT and one LF are the golden NAME, byte for byte.
st_cmp() {
  _g=$ST/golden/$1
  if [ -L "$_g" ] || [ ! -f "$_g" ]; then
    st_bad "golden $1: there is no golden"
    return 0
  fi
  _gsz=$(wc -c < "$_g")
  if [ "$(cat "$_g")" != "$2" ] || [ $((_gsz + 0)) -ne $((${#2} + 1)) ]; then
    st_bad "golden $1: differs from its golden"
  else
    st_ok "golden $1"
  fi
}

# st_golden: renders the sample and compares every file with its golden.
st_golden() {
  ROOT=/ SAMPLE=1 LIVE=0 ST_MODE=1
  PROJECTS_FILE=$ST/sample/projects STANDIN=$ST/sample/standin
  if [ -L "$STANDIN" ] || [ ! -s "$STANDIN" ]; then
    st_bad 'sample: the stand-in sample is missing or empty'
    return 0
  fi
  if ! judge_file "$ST/sample/args"; then
    st_bad "sample: the sample is refused: ${ERR#refused: }"
    return 0
  fi
  render "$STANDIN" || { st_bad 'could not hash the sample'; return; }
  S_OUT=OUT
  set_step_values
  _steps=$(all_steps)
  _names=' '
  for _f in $R_FILES; do
    _nm=${_f%%:*}
    eval "_ct=\$${_f#*:}"
    _names="$_names$_nm "
    st_cmp "$_nm" "$_ct"
  done
  _names="$_names""SHA256SUMS STEPS "
  st_cmp SHA256SUMS "$R_SUMS"
  st_cmp STEPS "$_steps"
  case $_steps in
    *"diff -qr --no-dereference -- "*" >/dev/null 2>&1 || { echo 'skill generation differs'"*) st_ok 'skill comparison has a fixed diagnostic' ;;
    *) st_bad 'skill comparison could disclose file contents' ;;
  esac
  _entries=$(find "$ST/golden" ! -type d -print) || { st_bad 'could not list the goldens'; return; }
  while IFS= read -r _g; do
    _rel=${_g#"$ST/golden/"}
    case $_names in
      *" $_rel "*) ;;
      *) st_bad "the golden $_rel is no file the kit renders" ;;
    esac
  done <<EOF
$_entries
EOF
}

# st_bad_one DIR: one case folder: args, optionally projects, and expected.txt,
# the one refusal line.
st_bad_one() {
  _d=${1%/}
  _c=${_d##*/}
  ROOT=/ SAMPLE=1 LIVE=0 ST_MODE=1
  PROJECTS_FILE=$ST/sample/projects STANDIN=$ST/sample/standin
  [ ! -f "$_d/projects" ] || PROJECTS_FILE=$_d/projects
  if [ ! -f "$_d/args" ] || [ ! -f "$_d/expected.txt" ]; then
    st_bad "bad $_c: no args or no expected.txt"
    return 0
  fi
  _want=$(cat "$_d/expected.txt")
  if judge_file "$_d/args"; then
    st_bad "bad $_c: not refused"
  elif [ "$ERR" = "$_want" ]; then
    st_ok "bad $_c"
  else
    st_bad "bad $_c: refused as ${ERR#refused: }"
  fi
}

st_bad_cases() {
  set +f
  set -- "$ST"/bad/*/
  set -f
  for _d in "$@"; do
    [ -d "$_d" ] || continue
    st_bad_one "$_d"
  done
}

# st_steps: K_WHO and steps() name the same steps in the same order.
st_steps() {
  set_placeholders
  _want=$(printf '%s\n' "$K_WHO" | awk 'NF { print $1 }')
  _got=$(all_steps | sed -n 's/^step \([a-z-]*\) (.*/\1/p')
  if [ "$_want" = "$_got" ] && [ "$(printf '%s\n' "$_want" | wc -l | tr -d ' ')" = 10 ]; then
    st_ok 'steps: the 10 ids of K_WHO, in order'
  else
    st_bad 'steps: steps() and K_WHO differ'
  fi
}

# st_markers: the marker list holds the nine rows of CheckHost.
st_markers() {
  _nm=$(printf '%s\n' "$L_MARKERS" | awk 'NF == 2 { n++ } END { print n + 0 }')
  if [ "$_nm" = 9 ]; then st_ok 'markers: nine rows'; else st_bad "markers: $_nm rows, want 9"; fi
}

# st_digest: the constant is 64 lower-case hex digits and equals the golden's.
st_digest() {
  case $K_PROFILE_DIGEST in
    *[!0-9a-f]*) st_bad 'K_PROFILE_DIGEST is not lower-case hex' ;;
    *)
      if [ "${#K_PROFILE_DIGEST}" -eq 64 ]; then st_ok 'K_PROFILE_DIGEST: 64 lower-case hex digits'; else st_bad 'K_PROFILE_DIGEST is not 64 digits'; fi
      ;;
  esac
}

self_test() {
  st_ok "names: dev.names read, MODE $N_MODE"
  st_markers
  st_steps
  st_digest
  st_golden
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
ST=$HERE/agent-kit-self-test
read_names || refuse_err

case ${1-} in
  --dry)
    [ $# -eq 1 ] || usage
    do_dry
    ;;
  --self-test)
    if [ $# -eq 1 ]; then
      self_test
    elif [ $# -eq 3 ] && [ "$2" = case ]; then
      st_bad_one "$3"
      [ "$ST_FAIL" -eq 0 ] || exit 1
    elif [ $# -eq 4 ] && [ "$2" = write ]; then
      sample_write "$3" "$4"
    else
      usage
    fi
    ;;
  --write)
    shift
    real_write "$@"
    ;;
  *) usage ;;
esac
