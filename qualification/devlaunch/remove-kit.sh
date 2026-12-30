#!/bin/sh
# remove-kit.sh: the dev removal kit of the scratch machine. It removes one
# managed project from a host of the dev layout: root's sandbox inputs of the
# project, the launcher's line of the project, the workspace, the upstream when
# the owner's word names it, the project's recording switches and its recordings
# folder (or, on the word "recordings keep", that folder is given to root and
# stays), and the project's two accounts (the holder and the workload). Searches
# then prove that no file of the two accounts is left. The
# kit prints a plan with its SHA-256 and applies it only when root confirms that
# digest. The upstream is bound to the project: it has at least three
# components, its last one is NAME or NAME.git, and while it exists it has the
# form of a repository; any other upstream is removed by hand.
#
#   remove-kit.sh --dry --project NAME
#   remove-kit.sh --self-test
#   remove-kit.sh --self-test tree ROOT
#   remove-kit.sh --self-test run ROOT --project NAME [--confirm DIGEST]
#                 [--stop-after STEP]
#   remove-kit.sh --self-test apply ROOT
#   remove-kit.sh --run --project NAME [--confirm DIGEST]
#
#   --dry        not as root. It reads no host file and checks only its
#                arguments. It prints the order of a removal, each step with
#                who types it, the commands of the agent kit's steps
#                exchange-off and mail-off, the form of the owner's word and
#                the form of the plan. It runs none of what it prints.
#   --self-test  not as root. It judges the cases of remove-kit-self-test/ in
#                place: the plan goldens, every refusal, and the search's
#                pruning, filtering and cap. Each case's files stand in for
#                what the collectors would read. It writes nothing and runs no
#                stand-in.
#   --self-test tree ROOT
#                not as root. ROOT is an existing empty folder of the
#                caller's. The kit builds a sample host below ROOT and stops.
#   --self-test run ROOT --project NAME ...
#                not as root. It plans and applies below ROOT exactly as --run
#                does on a host, with the sample's stand-ins (SAMPLE STAND-INS
#                below). --stop-after STEP (a step number) ends the apply after
#                that step with exit 1; --run has no such option.
#   --self-test apply ROOT
#                not as root. tree, then run without --confirm, then run with
#                the printed digest, then the checks of what is left.
#   --run        root only. It builds the plan from the host and prints it with
#                its digest. With --confirm of that digest it applies the plan,
#                running only the plan's own run, file and check lines.
#
# Who runs what. --run is root's on the scratch machine only, never on the
# authority host or the AI host: it refuses a host that shows a production
# marker of internal/hostlayout or that lacks the dev configuration folder.
# The lead types it there as root, each run logged, and only with the word file
# for that project; so it types the daemon's admin retire. The owner types the
# word file. The lead types it only for a throwaway project that never held a
# login (README.md, What the lead may type on the scratch machine), and no
# other agent types one. Every folder from /
# down to the project's inputs folder and to the launcher's folder is root's
# and closed to group and others, or the kit reads no file in them
# (inputs-parent), as the agent kit and the dev bring-up make them (root:root
# 0755). The folders from / down to this script's own are judged the same way
# (script-owner). Any other agent runs only --dry and --self-test, never as root,
# as the repository's rule file says.
#
# The kit never runs git, ssh, sudo, su, runuser, an editor, an interpreter, or
# any file of the workspace, the upstream or the managed executable folder;
# never systemctl with a verb but list-units, list-unit-files and show; never
# userdel or groupdel with an option; chown only on the project's recordings
# folder and only on the word "recordings keep", and chmod only in a sample
# (below). Below the daemon's runtime folder it runs nothing but find, and it
# never opens, lists or prints a name below the workspace: rm -rf
# --one-file-system removes it whole, its error output discarded. It opens no
# recording and prints no name, size or time of one: a hit of a search below the
# recordings folder is shown as that project's folder. It looks at no exported
# capture: the plan names the exports folder alone. It asks no daemon and
# restarts nothing.
#
# SAMPLE STAND-INS. A sample has no real account numbers, account database, unit
# manager, process table or mount table, no root and no clock of its own. Each
# of these facts is read through one function with two bodies, the host's and
# the sample's: fact_numbers (the owner of a file and the find predicate of the
# two accounts), fact_target (what a link leads to), fact_accounts, fact_units,
# fact_procs, fact_mounts, fact_clock, fact_chown and fact_root (root's removal
# of a read-only tree). The sample bodies read sample files below ROOT and take
# getent, userdel, groupdel, systemctl and chown from ROOT/tools by their full
# path, never from PATH.
# In a sample a file belongs to UID:GID when its name starts with oUID_GID_,
# else to root, and a name that starts with orphan_ has no owner; the table
# ROOT/facts/files ("PATH UID GID MODE LINKS TIME", - for "as the file is")
# gives the owner, mode, links and time of a named file; ROOT/facts/now is the
# time; and before the sample workspace and upstream are removed fact_root makes
# them writable again (chmod -R u+w), which root does not need on a host.
# Everything else is the same code in both. Under a sample every path must
# lie below ROOT with no link on the way to it, and a start point of find or a
# temporary folder must be no link itself: else "refused: sample".
#
# PATH is fixed to the system folders as the first command of --run only:
# --dry and every --self-test form leave PATH alone. POSIX sh, awk, GNU
# coreutils and findutils and flock of util-linux; Linux only.
#
# One run at a time: --run and --self-test run hold an exclusive lock (flock) on
# the sandbox inputs folder for the whole of a plan or an apply. The lock is on an
# open descriptor of the folder: it writes nothing and ends with the kit. Any
# account that can read the folder can hold it too, and then every run refuses.
#
# Exit status: 0 done; 1 a self-test that failed, or a step that failed or
# stopped during the apply (the steps applied before it are named); 2 refused
# (refused: CODE DETAIL) or usage: nothing changed; 3 --run or --self-test run
# without --confirm: the plan was printed and nothing changed.

set -eu
set -f
LC_ALL=C
export LC_ALL
unset CDPATH ENV BASH_ENV
umask 077

ME=remove-kit.sh

# The layout, each value from its source.
L_CONFIG=/etc/ataniq-devlaunch # hostlayout dev ConfigDir
L_LIB=/usr/lib/ataniq-devlaunch # hostlayout dev LibDir
L_AGENTS=/usr/lib/ataniq-devlaunch-agents # hostlayout dev AgentsDir
L_LAUNCHER_PROJECTS=/etc/ataniq-devlaunch/launcher/projects # hostlayout dev LauncherProjects
L_SANDBOX_INPUTS=/etc/ataniq-devlaunch/sandbox-inputs # hostlayout dev SandboxInputs
L_INSTANCE_RUN=/run/ataniq-devlaunch-instance # hostlayout dev InstanceRun
L_RENDER_GATE_PEERS=/etc/ataniq-devlaunch/render-gate-peers # hostlayout dev RenderGatePeersPath
L_HOLDER_PREFIX=ataniq-dev-h # hostlayout dev HolderUserPrefix
L_WORKLOAD_PREFIX=ataniq-dev-w # hostlayout dev WorkloadUserPrefix
L_UNIT_PREFIX=ataniq-m2- # hostlayout dev UnitPrefix
L_DAEMON_EXE=ataniqd-devlaunch # hostlayout dev DaemonExe
L_RECORDINGS=/var/lib/ataniq-devlaunch-recordings # hostlayout dev RecordingsDir
L_RECORDING_SWITCH=/etc/ataniq-devlaunch/recording # hostlayout dev RecordingSwitchDir
L_DESK_GROUP=ataniq-desk-dev # hostlayout dev DeskGroup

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

# The programs --run runs, every one of them: a missing one is refused. getent,
# userdel, groupdel, systemctl and chown are the host's under --run only; every
# --self-test form takes them from ROOT/tools. TOOLS_SAMPLE are run by the
# self-test forms alone: mkdir and cp build a sample (--self-test tree) and
# chmod makes a sample tree writable (fact_root).
TOOLS='id awk sed tr cat wc find stat date mv rm rmdir ls sha256sum flock getent userdel groupdel systemctl chown'
TOOLS_HOST='getent userdel groupdel systemctl chown'
TOOLS_SAMPLE='mkdir cp chmod'

# The order of a removal, each step with who types it: owner (the owner, with
# no root command on the host), desk (at the desk), collector (the coordinating
# lead, as the collecting account), root, lead (a root step that the lead types
# on the scratch machine, each logged) and root, owner (a root step of the
# owner's: the word file, with the lead's exception above). The word comes before
# every other root step of the removal.
K_WHO='
commit owner
stop desk
end-login owner
collect collector
compare collector
word root, owner
exchange-off root, lead
mail-off root, lead
retire root, lead
plan root, lead
apply root, lead
tell-daemon root, lead
'

K_WORD_HOURS=24 # the word is at most this old, and not in the future
K_WORD_MAX=4096 # the most bytes of the word and of the record
K_PROJECTS_MAX=65536 # the most bytes of the projects file the kit takes
K_HITS=50 # the most hits printed of a list; the rest is counted
K_SAMPLE_MARK=.remove-kit-sample # the file that marks a sample root
K_RECORD_HEAD='remove-kit record 1' # the first line of lead.removing
K_NO_PROJECT='# no project' # the line of a projects file whose last project was removed: the launcher refuses an empty file
K_UNSEEN='Work that was never committed in the workspace is destroyed unseen.'
K_STAYS="The project's registration in the home ledger and its history in the journals stay; see what stays behind."
K_CAPTURE_SWITCH=capture # the holder's captureSwitchFolder below the switch folder, so no project of that name
K_CAPTURE_FOLDER=capture # the holder's captureFolderName below the project's recordings folder
K_KEPT='Kept recordings stay readable by the desk until the age rule deletes them.'
K_AGE_RULE="The age rule of the recordings is for every project and stays: when no project's folder is left below $L_RECORDINGS, the agent kit's step recordings-age-off removes it."
K_EXPORTS=$L_RECORDINGS-exports # agent-kit.sh K_EXPORTS: the owner's exported captures, which this kit does not touch
K_EXPORTS_NOTE="exported captures lie in $K_EXPORTS and are the owner's: exports of the project, if any, stay"
K_EXCHANGE_UNIT=ataniq-dev-exchange- # agent-kit.sh K_EXCHANGE_UNIT
K_MAIL_UNIT=ataniq-dev-mail- # agent-kit.sh K_MAIL_UNIT
K_EXCHANGE_UNITS=/etc/systemd/system # agent-kit.sh K_EXCHANGE_UNITS
K_GATE_NOTE='the render broker reads this file once at its start: after removing the entry, restart the dev render broker by hand'

# The folders the kit reads for references and units, and the temporary
# folders, as host paths.
K_UNIT_DIRS='/etc/systemd/system /run/systemd/system /run/systemd/transient /usr/lib/systemd/system /etc/systemd/user /run/systemd/user /usr/lib/systemd/user'
K_TMPFILES_DIRS='/etc/tmpfiles.d /run/tmpfiles.d /usr/lib/tmpfiles.d'
K_CRON_DIRS='/etc/cron.d /etc/cron.hourly /etc/cron.daily /etc/cron.weekly /etc/cron.monthly /etc/cron.yearly'
K_NAMED_FILES='/etc/sudoers /etc/crontab /etc/anacrontab /etc/cron.allow /etc/cron.deny /etc/at.allow /etc/at.deny'
K_TEMP_DIRS='/tmp /var/tmp /dev/shm'

NL='
'

SAMPLE=0
ROOT=''
ROOTP=''
CASE=''
ST=''
HERE=''
TYPED=''
RUN_MODE=''
A_PROJECT='' A_CONFIRM='' A_STOP=''
ERR=''
F_STATE='' F_mark_ST=absent F_record_ST=absent S_FROM=''
FACT=''
PRED=''
FMT=''

# --- messages -----------------------------------------------------------------

say() { printf '%s\n' "$*"; }

# refuse CODE DETAIL: a refusal before anything changed.
refuse() {
  printf 'refused: %s %s\n' "$1" "$2" >&2
  exit 2
}

# fail CODE DETAIL: a judge's refusal, kept in ERR for its caller.
fail() { ERR="$1 $2"; }

refuse_err() {
  printf 'refused: %s\n' "$ERR" >&2
  exit 2
}

usage() {
  refuse usage "$ME --dry --project NAME | --self-test | --self-test tree ROOT | --self-test run ROOT --project NAME [--confirm DIGEST] [--stop-after STEP] | --self-test apply ROOT | --run --project NAME [--confirm DIGEST]"
}

# --- text ---------------------------------------------------------------------

# words WORD...: the words, one per line.
words() {
  for _wd; do
    printf '%s\n' "$_wd"
  done
}

# read_text FILE: TXT, the bytes of FILE, and TXT_BAD, how many of them are
# outside printable ASCII and LF.
read_text() {
  TXT_BAD=$(tr -d '\012 -~' < "$1" | wc -c) || return 1
  TXT_BAD=$((TXT_BAD + 0))
  TXT=$(cat -- "$1" && printf .) || return 1
  TXT=${TXT%.}
}

# cap_list TEXT: the lines of TEXT, indented, at most K_HITS of them, then how
# many more there are.
cap_list() {
  [ -n "$1" ] || return 0
  printf '%s\n' "$1" | awk -v k="$K_HITS" 'NR <= k { print "  " $0 } END { if (NR > k) print "  and " NR - k " more" }'
}

# count_lines TEXT: the number of lines of TEXT (0 when it is empty).
count_lines() {
  if [ -z "$1" ]; then
    printf '0'
  else
    printf '%s\n' "$1" | awk 'END { printf "%d", NR }'
  fi
}

# related A B: A is B, lies below B or holds B, by path components.
related() {
  [ "$1" != / ] && [ "$2" != / ] || return 0
  case $1/ in "$2"/*) return 0 ;; esac
  case $2/ in "$1"/*) return 0 ;; esac
  return 1
}

# path_form PATH: absolute; every component non-empty and neither . nor ..; no
# trailing slash; only the bytes A-Z a-z 0-9 . _ - and /.
path_form() {
  case $1 in
    /) return 0 ;;
    /*) ;;
    *) return 1 ;;
  esac
  case $1 in
    */ | *//* | */./* | */../* | */. | */.. | *[!A-Za-z0-9._/-]*) return 1 ;;
  esac
}

# --- the arguments ----------------------------------------------------------------

# judge_name NAME: a project name of the launcher's grammar: 1 to 63 bytes of
# a-z, 0-9 and inner hyphens. Shell built-ins only, before NAME is in any path.
judge_name() {
  case $1 in
    '' | -* | *- | *[!a-z0-9-]*)
      fail project-name "--project is not 1 to 63 bytes of a-z, 0-9 and inner hyphens"
      return 1
      ;;
  esac
  if [ "${#1}" -gt 63 ]; then
    fail project-name "--project is longer than 63 bytes"
    return 1
  fi
  # The recording switch of that project would be the folder of the capture
  # switches; the agent kit refuses the name too.
  if [ "$1" = "$K_CAPTURE_SWITCH" ]; then
    fail project-name "--project is $K_CAPTURE_SWITCH, the name of the capture switch folder"
    return 1
  fi
}

# parse_opts ALLOWED ARGS: the closed option list of a mode, each at most once,
# each with a value. ALLOWED holds the option names without their dashes.
parse_opts() {
  _po_allow=" $1 "
  shift
  A_PROJECT='' A_CONFIRM='' A_STOP=''
  _po_seen=' ' _po_has_project=0
  while [ $# -gt 0 ]; do
    case $1 in
      --*) _po_o=${1#--} ;;
      *)
        fail usage "an argument is not an option: $ME --dry shows the forms"
        return 1
        ;;
    esac
    # The option's name reaches the message only through the filter of the
    # hits: no control byte reaches the terminal.
    case $_po_o in
      project | confirm | stop-after) ;;
      *)
        _po_o=$(printf '%s' "$_po_o" | tr -c ' -~' '?')
        fail usage "--$_po_o is not an option of this mode"
        return 1
        ;;
    esac
    case $_po_allow in
      *" $_po_o "*) ;;
      *)
        fail usage "--$_po_o is not an option of this mode"
        return 1
        ;;
    esac
    case $_po_seen in
      *" $_po_o "*)
        fail usage "--$_po_o is given twice"
        return 1
        ;;
    esac
    _po_seen="$_po_seen$_po_o "
    if [ $# -lt 2 ]; then
      fail usage "--$_po_o has no value"
      return 1
    fi
    case $_po_o in
      project) A_PROJECT=$2 _po_has_project=1 ;;
      confirm) A_CONFIRM=$2 ;;
      stop-after) A_STOP=$2 ;;
    esac
    shift 2
  done
  if [ "$_po_has_project" = 0 ]; then
    fail usage '--project NAME is required'
    return 1
  fi
  judge_name "$A_PROJECT" || return 1
  if [ -n "$A_CONFIRM" ] || case $_po_seen in *" confirm "*) true ;; *) false ;; esac then
    case $A_CONFIRM in
      '' | *[!0-9a-f]*)
        fail usage '--confirm is not 64 lower-case hex digits'
        return 1
        ;;
    esac
    if [ "${#A_CONFIRM}" -ne 64 ]; then
      fail usage '--confirm is not 64 lower-case hex digits'
      return 1
    fi
  fi
  if [ -n "$A_STOP" ] || case $_po_seen in *" stop-after "*) true ;; *) false ;; esac then
    case $A_STOP in
      [1-9] | 1[0-4]) ;;
      *)
        fail usage '--stop-after is not a step number from 1 to 14'
        return 1
        ;;
    esac
  fi
}

# judge_user MODE UID: dry and the self-test forms never run as root; run runs
# only as root.
judge_user() {
  case $2 in
    '' | *[!0-9]*)
      fail root "the user id cannot be told"
      return 1
      ;;
  esac
  if [ "$1" = run ]; then
    if [ "$2" != 0 ]; then
      fail not-root "--run is root's to run, on the scratch machine only; an agent runs only --dry and --self-test"
      return 1
    fi
  elif [ "$2" = 0 ]; then
    fail root "this mode never runs as root: run it as an ordinary user"
    return 1
  fi
}

my_uid() {
  _mu=$(id -u) || _mu=''
  UID_NOW=$_mu
}

# judge_root_path ROOT: the sample root: canonical, never /, and a plain path.
judge_root_path() {
  if [ "$1" = / ]; then
    fail sample 'ROOT is the root of the host: a sample is a folder of its own'
    return 1
  fi
  if ! path_form "$1"; then
    fail sample 'ROOT is not an absolute clean path of letters, digits and . _ - /'
    return 1
  fi
}

# judge_path_var PATH: every element of PATH is an absolute folder: find
# -execdir refuses to run with an empty or relative one.
judge_path_var() {
  case $1 in
    '' | :* | *: | *::*)
      fail sample 'PATH holds an empty element, which find -execdir refuses'
      return 1
      ;;
  esac
  _jpv_ifs=$IFS
  IFS=:
  set -- $1
  IFS=$_jpv_ifs
  for _jpv; do
    case $_jpv in
      /*) ;;
      *)
        fail sample "PATH holds the relative element $_jpv, which find -execdir refuses"
        return 1
        ;;
    esac
  done
}

# set_sample ROOTARG: the canonical ROOT of a sample (cd -P and pwd -P), and the
# sample's prefix of every host path.
set_sample() {
  judge_path_var "$PATH" || refuse_err
  _ss=$(cd -P -- "$1" && pwd -P) || refuse sample 'ROOT is not a folder that can be entered'
  judge_root_path "$_ss" || refuse_err
  ROOT=$_ss ROOTP=$_ss SAMPLE=1
}

# place HOSTPATH: P, the path the kit reads, writes or removes for HOSTPATH: the
# host path itself, or under a sample its place below ROOT. Under a sample a
# path that does not begin with ROOT/ is refused, and so is a path with a
# link on the way from ROOT to it: a link there would lead out of ROOT.
place() {
  P=$ROOTP$1
  if [ "$SAMPLE" = 1 ]; then
    case $P in
      "$ROOT"/*) ;;
      *) refuse sample "the path $1 does not lie below ROOT" ;;
    esac
    _pl_rest=${1#/} _pl_p=$ROOT
    while :; do
      case $_pl_rest in
        */*) ;;
        *) break ;;
      esac
      _pl_p=$_pl_p/${_pl_rest%%/*}
      _pl_rest=${_pl_rest#*/}
      if [ -L "$_pl_p" ]; then
        refuse sample "a link lies on the way from ROOT to $(printf '%s' "$1" | tr -c ' -~' '?')"
      fi
      [ -d "$_pl_p" ] || break
    done
  fi
}

# place_dir HOSTPATH: place, and under a sample the path itself is no link
# either: it is a start point of find or a temporary folder.
place_dir() {
  place "$1"
  if [ "$SAMPLE" = 1 ] && [ -L "$P" ]; then
    refuse sample "the folder $1 of the sample is a link"
  fi
}

# --- the host facts: one function each, the host's body and the sample's -------

# fact_numbers stat PATH: FACT, "UID GID MODE LINKS SIZE TIME TYPE" of PATH,
# not followed, or "absent".
# fact_numbers pred search|nouser: PRED, the find words of one parenthesised
# group that selects a file of the two accounts or a file without an owner or
# a group, one per line, and FMT, the -printf format of a hit.
fact_numbers() {
  if [ "$SAMPLE" = 1 ]; then
    case $1 in
      stat)
        place "$2"
        if [ ! -e "$P" ] && [ ! -L "$P" ]; then
          FACT=absent
          return 0
        fi
        _fn=$(stat -c '%a %h %s %Y %F' -- "$P") || return 1
        _fo=$(printf '%s\n' "${2##*/}" | awk 'match($0, /^o[0-9]+_[0-9]+_/) { split(substr($0, 2, RLENGTH - 2), a, "_"); print a[1] " " a[2] }') || return 1
        [ -n "$_fo" ] || _fo='0 0'
        _ft=''
        if [ -f "$ROOT/facts/files" ]; then
          _ft=$(awk -v p="$2" '$1 == p && NF == 6 { print $2, $3, $4, $5, $6; exit }' "$ROOT/facts/files") || return 1
        fi
        set -- $_fo $_fn
        if [ -n "$_ft" ]; then
          set -- $_ft "$@"
          _fu=$6 _fg=$7 _fm=$8 _fl=$9 _fz=${10} _fy=${11}
          [ "$1" = - ] || _fu=$1
          [ "$2" = - ] || _fg=$2
          [ "$3" = - ] || _fm=$3
          [ "$4" = - ] || _fl=$4
          [ "$5" = - ] || _fy=$5
          shift 11
          FACT="$_fu $_fg $_fm $_fl $_fz $_fy $*"
        else
          FACT="$*"
        fi
        ;;
      pred)
        case $2 in
          search) PRED=$(words \( -name "o${S_HUID}_*" -o -name "o${S_WUID}_*" -o -name "o*_${S_HGID}_*" -o -name "o*_${S_WGID}_*" \)) ;;
          nouser) PRED=$(words \( -name 'orphan_*' \)) ;;
        esac
        FMT='S %y %p\0'
        ;;
    esac
  else
    case $1 in
      stat)
        if [ ! -e "$2" ] && [ ! -L "$2" ]; then
          FACT=absent
          return 0
        fi
        FACT=$(stat -c '%u %g %a %h %s %Y %F' -- "$2") || return 1
        ;;
      pred)
        case $2 in
          search) PRED=$(words \( -uid "$S_HUID" -o -uid "$S_WUID" -o -gid "$S_HGID" -o -gid "$S_WGID" \)) ;;
          nouser) PRED=$(words \( -nouser -o -nogroup \)) ;;
        esac
        FMT='%U:%G %y %p\0'
        ;;
    esac
  fi
}

# fact_target LINK: FACT, the stat line of what the link LINK (a path that find
# printed) leads to, followed to its end, or "absent". In a sample the link holds
# a clean path below ROOT, and what lies there is not followed again.
fact_target() {
  if [ "$SAMPLE" = 1 ]; then
    _fl=$(find -P "$1" -maxdepth 0 -printf %l) || return 1
    case $_fl in
      "$ROOT"/*) path_form "$_fl" || refuse sample 'a link of the sample leads to no clean path' ;;
      *) refuse sample 'a link of the sample leads out of ROOT' ;;
    esac
    fact_numbers stat "${_fl#"$ROOT"}" || return 1
  else
    FACT=$(stat -L -c '%u %g %a %h %s %Y %F' -- "$1" 2> /dev/null) || FACT=absent
  fi
}

# fact_accounts passwd|group KEY: FACT, the entry of KEY (a name or a number), or
# empty when there is none. fact_accounts list|groups: FACT, every account's or
# every group's entry. fact_accounts userdel|groupdel NAME: deletes the account
# or the group, with no option.
fact_accounts() {
  _fa_rc=0
  if [ "$SAMPLE" = 1 ]; then
    case $1 in
      passwd | group) FACT=$("$ROOT/tools/getent" "$1" "$2") || _fa_rc=$? ;;
      list) FACT=$("$ROOT/tools/getent" passwd) || _fa_rc=$? ;;
      groups) FACT=$("$ROOT/tools/getent" group) || _fa_rc=$? ;;
      userdel) "$ROOT/tools/userdel" "$2" || return 1 ;;
      groupdel) "$ROOT/tools/groupdel" "$2" || return 1 ;;
    esac
  else
    case $1 in
      passwd | group) FACT=$(getent "$1" "$2") || _fa_rc=$? ;;
      list) FACT=$(getent passwd) || _fa_rc=$? ;;
      groups) FACT=$(getent group) || _fa_rc=$? ;;
      userdel) userdel "$2" || return 1 ;;
      groupdel) groupdel "$2" || return 1 ;;
    esac
  fi
  case $_fa_rc in
    0) ;;
    2) FACT='' ;;
    *) return 1 ;;
  esac
}

# fact_units list: FACT, the loaded units whose names start with
# L_UNIT_PREFIX. fact_units project: FACT, the loaded units of the project's
# exchange and of its mailbox: the two sockets and the instances of the two
# services. fact_units user UNIT: FACT, the unit's User property.
fact_units() {
  if [ "$SAMPLE" = 1 ]; then
    case $1 in
      list) FACT=$("$ROOT/tools/systemctl" list-units --all --full --plain --no-legend --no-pager "$L_UNIT_PREFIX*") || return 1 ;;
      project) FACT=$("$ROOT/tools/systemctl" list-units --all --full --plain --no-legend --no-pager "$K_EXCHANGE_UNIT$A_PROJECT.socket" "$K_EXCHANGE_UNIT$A_PROJECT@*" "$K_MAIL_UNIT$A_PROJECT.socket" "$K_MAIL_UNIT$A_PROJECT@*") || return 1 ;;
      user) FACT=$("$ROOT/tools/systemctl" show --property=User --value "$2") || return 1 ;;
    esac
  else
    case $1 in
      list) FACT=$(systemctl list-units --all --full --plain --no-legend --no-pager "$L_UNIT_PREFIX*") || return 1 ;;
      project) FACT=$(systemctl list-units --all --full --plain --no-legend --no-pager "$K_EXCHANGE_UNIT$A_PROJECT.socket" "$K_EXCHANGE_UNIT$A_PROJECT@*" "$K_MAIL_UNIT$A_PROJECT.socket" "$K_MAIL_UNIT$A_PROJECT@*") || return 1 ;;
      user) FACT=$(systemctl show --property=User --value "$2") || return 1 ;;
    esac
  fi
}

# AWK_PROCS reads the status files whose names are its input lines and prints
# the process id of each whose Uid, Gid or Groups line holds a number of nums.
# A process that ended meanwhile is skipped.
AWK_PROCS='
{
  f = $0; pid = f; sub(/\/status$/, "", pid); sub(/.*\//, "", pid); hit = 0
  while ((getline l < f) > 0) {
    if (l ~ /^(Uid|Gid|Groups):/) {
      n = split(l, w, /[ \t]+/)
      for (i = 2; i <= n; i++) if (w[i] != "" && index(nums, " " w[i] " ")) hit = 1
    }
  }
  close(f)
  if (hit) print pid
}
'

# fact_procs: FACT, the process ids that hold a number of the two accounts.
fact_procs() {
  if [ "$SAMPLE" = 1 ]; then
    set +f
    set -- "$ROOT"/proc/[0-9]*/status
    set -f
  else
    set +f
    set -- /proc/[0-9]*/status
    set -f
  fi
  FACT=$(words "$@" | awk -v nums=" $NUMS " "$AWK_PROCS") || return 1
}

# fact_mounts: FACT, the mount table in the form of /proc/self/mountinfo.
fact_mounts() {
  if [ "$SAMPLE" = 1 ]; then
    FACT=$(cat -- "$ROOT/proc/self/mountinfo") || return 1
  else
    FACT=$(cat -- /proc/self/mountinfo) || return 1
  fi
}

# fact_chown OWNER PATH: gives PATH and all below it to OWNER, following no link
# and changing no mode; status chown's. Its messages name files below PATH, so
# they are discarded.
fact_chown() {
  place "$2"
  if [ "$SAMPLE" = 1 ]; then
    _fc=$("$ROOT/tools/chown" -R -h -P "$1" "$P" 2>&1)
  else
    _fc=$(chown -R -h -P "$1" "$P" 2>&1)
  fi
}

# fact_clock: FACT, the time in seconds.
fact_clock() {
  if [ "$SAMPLE" = 1 ]; then
    FACT=$(cat -- "$ROOT/facts/now") || return 1
  else
    FACT=$(date +%s) || return 1
  fi
}

# fact_root PATH: what root needs before rm -rf of PATH: nothing; a sample's
# owner needs its folders writable again.
fact_root() {
  if [ "$SAMPLE" = 1 ]; then
    place "$1"
    chmod -R u+w -- "$P"
  else
    :
  fi
}

# --- the host's marker judge: as the deploy kit's ----------------------------------

# marker_hit file|dir REL: whether the marker is present, a dangling symbolic
# link included; any error but "absent" is a hit.
marker_hit() {
  _mh=$ROOTP/$2
  if [ "$1" = file ]; then
    _e=$(stat -c %F -- "$_mh" 2>&1) && return 0
  else
    _e=$(ls -A -- "$_mh" 2>&1) && {
      [ -n "$_e" ]
      return
    }
  fi
  case $_e in *"No such file or directory"*) return 1 ;; esac
  return 0
}

# --- the case files of the in-place self-test ------------------------------------

# cf NAME: TXT, the case's file NAME, from the case folder or the case it names
# in its file base; status 1 when neither has it.
cf() {
  _cd=$CASE
  _cn=0
  while :; do
    if [ -f "$_cd/$1" ]; then
      read_text "$_cd/$1" || return 1
      return 0
    fi
    [ -f "$_cd/base" ] || return 1
    _cn=$((_cn + 1))
    [ "$_cn" -le 4 ] || return 1
    _cb=$(cat -- "$_cd/base") || return 1
    _cd=$ST/cases/$_cb
  done
}

# cfv NAME DEFAULT: CFV, the case's file NAME without its final LF, or DEFAULT.
cfv() {
  if cf "$1"; then
    CFV=${TXT%"$NL"}
  else
    CFV=$2
  fi
}

# --- gathering: the host's or the sample's state, or the case's files ---------

# gather_env: the markers, the dev folder, the programs and the script.
gather_env() {
  F_MARKER='' F_DEVCONFIG=yes F_MISSING='' F_SCRIPT='' F_TYPED=''
  if [ -n "$CASE" ]; then
    cfv marker ''
    F_MARKER=$CFV
    cfv devconfig yes
    F_DEVCONFIG=$CFV
    cfv missing ''
    F_MISSING=$CFV
    cfv script.stat ''
    F_SCRIPT=$CFV
    cfv script.typed ''
    F_TYPED=$CFV
    return 0
  fi
  for _ge in $(printf '%s' "$L_MARKERS" | awk 'NF == 2 { print $1 ":" $2 }'); do
    if marker_hit "${_ge%%:*}" "${_ge#*:}"; then
      F_MARKER=${_ge#*:}
      break
    fi
  done
  if [ ! -d "$ROOTP$L_CONFIG" ]; then F_DEVCONFIG=no; fi
  _ge_list=$TOOLS
  if [ "$SAMPLE" = 1 ]; then _ge_list="$TOOLS $TOOLS_SAMPLE"; fi
  for _ge in $_ge_list; do
    case " $TOOLS_HOST " in
      *" $_ge "*)
        if [ "$SAMPLE" = 1 ]; then
          if [ -L "$ROOT/tools/$_ge" ] || [ ! -f "$ROOT/tools/$_ge" ] || [ ! -x "$ROOT/tools/$_ge" ]; then
            refuse sample "ROOT/tools/$_ge is not an executable file: --self-test tree writes the stand-ins"
          fi
          continue
        fi
        ;;
    esac
    _gt=$(command -v "$_ge") || _gt=''
    if [ -z "$_gt" ]; then
      F_MISSING=$_ge
      break
    fi
  done
  if [ "$RUN_MODE" = run ]; then
    F_SCRIPT=$(stat -c '%u %g %a %h %s %Y %F' -- "$0") || F_SCRIPT=absent
    if [ "$TYPED" != "$HERE" ]; then F_TYPED=$TYPED; fi
  fi
}

# gather_file NAME PATH: F_NAME_ST (the stat line or absent), F_NAME (the text
# of a regular file) and F_NAME_BAD (its odd bytes).
gather_file() {
  _gf_st='' _gf_t='' _gf_b=0
  if [ -n "$CASE" ]; then
    if cf "$1"; then
      _gf_t=$TXT _gf_b=$TXT_BAD
      cfv "$1.stat" "0 0 644 1 ${#TXT} 0 regular file"
      _gf_st=$CFV
    else
      cfv "$1.stat" absent
      _gf_st=$CFV
    fi
  else
    fact_numbers stat "$2" || {
      fail sample "the state of $2 cannot be read"
      return 1
    }
    _gf_st=$FACT
    case $_gf_st in
      *' regular file' | *' regular empty file')
        place "$2"
        set -- "$1" "$2" $_gf_st
        if [ "$7" -le "$K_PROJECTS_MAX" ]; then
          read_text "$P" || {
            fail sample "$2 cannot be read"
            return 1
          }
          _gf_t=$TXT _gf_b=$TXT_BAD
        fi
        ;;
    esac
  fi
  eval "F_$1_ST=\$_gf_st F_$1=\$_gf_t F_$1_BAD=\$_gf_b"
}

gather_files() {
  D_DIR=$L_SANDBOX_INPUTS/$A_PROJECT
  D_WORD=$D_DIR/lead.remove
  D_RECORD=$D_DIR/lead.removing
  D_MARK=$D_DIR/lead.removed
  D_STAMP=$D_DIR/lead.provisioned
  D_JSON=$D_DIR/lead.json
  D_LOCK=$D_DIR/lead.lock
  D_SRC=$D_DIR/lead.d
  D_REC=$L_RECORDINGS/$A_PROJECT
  D_SWITCH=$L_RECORDING_SWITCH/$A_PROJECT
  D_CAPTURE_SWITCH=$L_RECORDING_SWITCH/$K_CAPTURE_SWITCH/$A_PROJECT
  gather_file projects "$L_LAUNCHER_PROJECTS" || return 1
  gather_file record "$D_RECORD" || return 1
  gather_file word "$D_WORD" || return 1
  gather_file mark "$D_MARK" || return 1
  gather_file stamp "$D_STAMP" || return 1
  if [ -n "$CASE" ]; then
    cfv now 0
    F_NOW=$CFV
    cfv removing ''
    F_REMOVING=$CFV
    return 0
  fi
  fact_clock || {
    fail tools 'the time cannot be told'
    return 1
  }
  F_NOW=$FACT
  place "$L_SANDBOX_INPUTS"
  set +f
  set -- "$P"/*/lead.removing
  set -f
  F_REMOVING=''
  for _gr; do
    if [ -e "$_gr" ] || [ -L "$_gr" ]; then
      _gr=${_gr%/lead.removing}
      _gr=${_gr##*/}
      [ "$_gr" = "$A_PROJECT" ] || F_REMOVING="$F_REMOVING$_gr$NL"
    fi
  done
  F_REMOVING=$(printf '%s' "$F_REMOVING" | tr -c '\012 -~' '?')
}

# gather_accounts: F_ACCT, for each name its entry, for each number the name
# that holds it, and how many groups have each group number.
gather_accounts() {
  if [ -n "$CASE" ]; then
    cfv accounts ''
    F_ACCT=$CFV
    return 0
  fi
  F_ACCT=''
  for _ga in "passwd $S_HU" "passwd $S_WU" "group $S_HU" "group $S_WU"; do
    fact_accounts $_ga || {
      fail tools "getent ${_ga%% *} cannot be read"
      return 1
    }
    F_ACCT="$F_ACCT$_ga ${FACT:--}$NL"
  done
  for _ga in "uid $S_HUID passwd" "uid $S_WUID passwd" "gid $S_HGID group" "gid $S_WGID group"; do
    set -- $_ga
    fact_accounts "$3" "$2" || {
      fail tools "getent $3 cannot be read"
      return 1
    }
    _ga_n=${FACT%%:*}
    [ -n "$_ga_n" ] || _ga_n=-
    F_ACCT="$F_ACCT$1 $2 $_ga_n$NL"
  done
  fact_accounts groups || {
    fail tools 'getent group cannot be read'
    return 1
  }
  for _ga in "$S_HGID" "$S_WGID"; do
    _ga_n=$(printf '%s\n' "$FACT" | awk -F: -v g="$_ga" '$3 == g { n++ } END { print n + 0 }')
    F_ACCT="${F_ACCT}gcount $_ga $_ga_n$NL"
  done
  F_ACCT=${F_ACCT%"$NL"}
}

# gather_chain NAME PATH: F_CHAIN_NAME, a line "dir PATH STAT" for each folder
# from / to the parent of PATH, then "self PATH STAT".
gather_chain() {
  if [ -n "$CASE" ]; then
    cfv "chain-$1" ''
    eval "F_CHAIN_$1=\$CFV"
    return 0
  fi
  _gc_out='' _gc_p=''
  _gc_rest=${2#/}
  fact_numbers stat / || return 1
  _gc_out="dir / $FACT$NL"
  while :; do
    case $_gc_rest in
      */*)
        _gc_p=$_gc_p/${_gc_rest%%/*}
        _gc_rest=${_gc_rest#*/}
        fact_numbers stat "$_gc_p" || return 1
        _gc_out="${_gc_out}dir $_gc_p $FACT$NL"
        ;;
      *) break ;;
    esac
  done
  fact_numbers stat "$2" || return 1
  _gc_out="${_gc_out}self $2 $FACT"
  eval "F_CHAIN_$1=\$_gc_out"
}

# gather_switches: F_SWITCHES, "capture STAT" and "project STAT" of the two
# recording switches of the project, each a stat line or absent.
gather_switches() {
  if [ -n "$CASE" ]; then
    cfv switches ''
    F_SWITCHES=$CFV
    return 0
  fi
  fact_numbers stat "$D_CAPTURE_SWITCH" || return 1
  F_SWITCHES="capture $FACT$NL"
  fact_numbers stat "$D_SWITCH" || return 1
  F_SWITCHES="${F_SWITCHES}project $FACT"
}

# present PATH: whether something is at PATH, a link included.
present() {
  place "$1"
  [ -e "$P" ] || [ -L "$P" ]
}

# gather_state: F_STATE, "NAME present|absent" for each thing the steps remove,
# and for each temporary folder and the capture folder in the project's
# recordings folder whether it is a real folder.
gather_state() {
  if [ -n "$CASE" ]; then
    cfv state ''
    F_STATE=$CFV
    return 0
  fi
  F_STATE=''
  for _gs in "stamp $D_STAMP" "json $D_JSON" "lock $D_LOCK" "lead.d $D_SRC" "workspace $S_WS" "recordings $D_REC"; do
    if present "${_gs#* }"; then _gsv=present; else _gsv=absent; fi
    F_STATE="$F_STATE${_gs%% *} $_gsv$NL"
  done
  for _gs in $K_TEMP_DIRS; do
    place_dir "$_gs"
    if [ -d "$P" ] && [ ! -L "$P" ]; then _gsv=present; else _gsv=absent; fi
    F_STATE="${F_STATE}temp$_gs $_gsv$NL"
  done
  place "$D_REC/$K_CAPTURE_FOLDER"
  if [ -d "$P" ] && [ ! -L "$P" ]; then _gsv=present; else _gsv=absent; fi
  F_STATE="${F_STATE}capture-folder $_gsv$NL"
  _gsv=absent
  if [ -n "$W_UPSTREAM" ] && present "$W_UPSTREAM"; then _gsv=present; fi
  F_STATE="${F_STATE}upstream $_gsv"
}

# state NAME: whether F_STATE says NAME is present.
state() {
  case "$NL$F_STATE$NL" in
    *"${NL}$1 present$NL"*) return 0 ;;
  esac
  return 1
}

# --- the searches --------------------------------------------------------------

# AWK_HITS reads find's records, each ended by NUL, after tr has turned every
# byte outside printable ASCII into '?' and then each NUL into LF, so that no
# name can start a record. It prints "UID:GID TYPE PATH" with the host path,
# then "rc N", find's status. The sample's records "S TYPE PATH" take their
# owner from the name, as SAMPLE STAND-INS says. A hit at or below a project's
# folder in the recordings folder rec is printed as "recordings folder FOLDER",
# once for a folder: the name of a recording reaches no output.
AWK_HITS='
/^rc [0-9]+$/ { rc = $2; next }
{
  l = $0
  if (sample == 1 && substr(l, 1, 2) == "S ") {
    t = substr(l, 3, 1); p = substr(l, 5); b = p; sub(/.*\//, "", b); o = "0:0"
    if (match(b, /^o[0-9]+_[0-9]+_/)) { split(substr(b, 2, RLENGTH - 2), a, "_"); o = a[1] ":" a[2] }
    else if (substr(b, 1, 7) == "orphan_") o = "-:-"
    l = o " " t " " p
  }
  i = index(l, " "); j = (i > 0) ? index(substr(l, i + 1), " ") : 0
  if (i == 0 || j == 0) { bad = 1; next }
  h = substr(l, 1, i + j); p = substr(l, i + j + 1)
  if (rootp != "") {
    if (p == rootp) p = "/"
    else if (index(p, rootp "/") == 1) p = substr(p, length(rootp) + 1)
    else bad = 1
  }
  if (rec != "" && index(p, rec "/") == 1) {
    p = substr(p, length(rec) + 2); sub(/\/.*/, "", p)
    if (seen[p]++) next
    h = "recordings folder "; p = rec "/" p
  }
  print h p
}
END { if (bad || rc == "") print "rc bad"; else print "rc " rc }
'

# run_find WORDS [POINTS]: runs find with WORDS (one per line) and sets HITS to
# its hit lines; status 1 when find failed. POINTS are user-space mount points
# (one per line) that the search does not enter. Root may be refused the look at
# such a point itself, and find then ends with status 1: when that is its status
# and each line it wrote to stderr is this refusal for one of POINTS, the search
# did finish. After status 1, any other line or none is a failure, and so is every
# status above 1.
run_find() {
  _rf_ifs=$IFS
  _rf_points=${2:-}
  IFS=$NL
  set -- $1
  IFS=$_rf_ifs
  # stderr of find alone, then its status, go to _rf_err, the hits to
  # descriptor 4.
  HITS=$({
    _rf_err=$({
      {
        find "$@" 2>&3 3>&- 4>&- && _rf_r=0 || _rf_r=$?
        printf 'rc %s\n' "$_rf_r" >&3
        printf 'rc %s\000' "$_rf_r"
      } | tr -c '\000 -~' '?' | tr '\000' '\n' | awk -v rootp="$ROOTP" -v sample="$SAMPLE" -v rec="$L_RECORDINGS" "$AWK_HITS" >&4
    } 3>&1) || exit 1
    _rf_r=${_rf_err##*"$NL"}
    case $_rf_err in
      *"$NL"*) _rf_err=${_rf_err%"$NL"*} ;;
      *) _rf_err='' ;;
    esac
    if [ "$_rf_r" = 'rc 1' ] && refused_points "$_rf_err" "$_rf_points"; then
      echo points
    else
      if [ -n "$_rf_err" ]; then printf '%s\n' "$_rf_err" >&2; fi
      echo errors
    fi
  } 4>&1) || return 1
  _rf_say=${HITS##*"$NL"}
  HITS=${HITS%"$NL"*}
  _rf_last=${HITS##*"$NL"}
  case $HITS in
    *"$NL"*) HITS=${HITS%"$NL"*} ;;
    *) HITS='' ;;
  esac
  case "$_rf_last $_rf_say" in
    'rc 0 errors' | 'rc 1 points') return 0 ;;
  esac
  return 1
}

# refused_points ERR POINTS: ERR has a line, and each is find's refusal of one of
# POINTS.
refused_points() {
  if [ -z "$1" ] || [ -z "$2" ]; then return 1; fi
  _rp_l=''
  while IFS= read -r _rp; do
    [ -n "$_rp" ] || continue
    _rp_l="${_rp_l}find: '$ROOTP$_rp': Permission denied$NL"
  done <<EOF
$2
EOF
  while IFS= read -r _rp; do
    case "$NL$_rp_l" in
      *"$NL$_rp$NL"*) ;;
      *) return 1 ;;
    esac
  done <<EOF
$1
EOF
}

# esc_list LINES: ESC, each line with \ * ? [ and ] escaped, for find -path.
esc_list() {
  ESC=''
  [ -n "$1" ] || return 0
  ESC=$(printf '%s\n' "$1" | sed 's/[][*?\\]/\\&/g') || return 1
}

# prune_words NESTS: PW, the find words "( -path P -o ... )" of the prune list
# and of the nested mount points NESTS, each below ROOT under a sample.
prune_words() {
  _pw_l=''
  while IFS= read -r _pw; do
    [ -n "$_pw" ] || continue
    _pw_l="$_pw_l$ROOTP$_pw$NL"
  done <<EOF
$P_LIST
$1
EOF
  esc_list "${_pw_l%"$NL"}" || return 1
  PW="("
  _pw_first=1
  while IFS= read -r _pw; do
    [ -n "$_pw" ] || continue
    if [ "$_pw_first" = 0 ]; then PW="$PW$NL-o"; fi
    PW="$PW$NL-path$NL$_pw"
    _pw_first=0
  done <<EOF
$ESC
EOF
  PW="$PW$NL)"
}

# own_words search|nouser MOUNT NESTS: WORDS, the search of one mount for the
# files of the two accounts (search) or for the files without an owner or a
# group (nouser). A folder that matches outside the temporary folders is
# printed once and not entered.
own_words() {
  place_dir "$2"
  if [ "$2" = / ]; then _ow_start=${ROOTP:-/}; else _ow_start=$ROOTP$2; fi
  prune_words "$3" || return 1
  fact_numbers pred "$1"
  esc_list "$ROOTP" || return 1
  _ow_r=$ESC
  WORDS="-P$NL$_ow_start$NL-xdev$NL$PW$NL-prune$NL-o$NL-type${NL}d$NL$PRED$NL!$NL($NL-path$NL$_ow_r/tmp/*$NL-o$NL-path$NL$_ow_r/var/tmp/*$NL-o$NL-path$NL$_ow_r/dev/shm/*$NL)$NL-printf$NL$FMT$NL-prune$NL-o$NL$PRED$NL-printf$NL$FMT"
}

# search_words MOUNT NESTS: the search of one mount for the two accounts.
search_words() { own_words search "$@"; }

# nouser_words MOUNT NESTS: the count of files without an owner or a group.
nouser_words() { own_words nouser "$@"; }

# AWK_MOUNTS reads three parts, the first two ended by a line "=": the workspace,
# the upstream and the project's recordings folder, the other projects'
# workspaces, then the mount table. Per mount point (the last mount of a point
# counts) it prints "search MP" with a line "nest MP2" for each mount point below
# it, "note btrfs MP" for a searched btrfs mount, "skipped TYPE MP" for a network
# or user-space mount and "skipped below-workspace" for a mount at or below another
# project's workspace; nothing for a kernel view or a mount below one. "own" says a
# mount lies at or below the workspace, the upstream or the recordings folder
# (chown would cross it, rm would stop at it), "bad" a line or a point the search
# cannot take.
AWK_MOUNTS='
function below(a, b) { return b == "/" ? a != "/" : index(a, b "/") == 1 }
function under(a, b) { return a == b || below(a, b) }
BEGIN {
  kernel = " proc sysfs cgroup cgroup2 securityfs debugfs tracefs configfs bpf pstore efivarfs autofs binfmt_misc devpts "
  net = " nfs nfs4 cifs fuse "
}
sec < 2 { if ($0 == "=") sec++; else if ($0 != "") { if (sec == 0) own[++no] = $0; else other[++nt] = $0 }; next }
$0 == "" { next }
{
  sep = 0
  for (i = 7; i <= NF; i++) if ($i == "-") { sep = i; break }
  if (NF < 5 || sep == 0 || sep == NF) { print "bad line"; next }
  mp = $5
  if (index(mp, "\\") || mp !~ /^\//) { print "bad point"; next }
  if (!(mp in type)) order[++n] = mp
  type[mp] = $(sep + 1)
}
END {
  for (i = 1; i <= n; i++) {
    t = type[order[i]]
    cls[order[i]] = index(kernel, " " t " ") ? "kernel" : (index(net, " " t " ") || t ~ /^fuse\./) ? "net" : "search"
  }
  for (i = 1; i <= n; i++) {
    mp = order[i]; c = cls[mp]
    for (k = 1; k <= no; k++) if (under(mp, own[k])) { print "own"; c = "" }
    if (c == "") continue
    for (j = 1; j <= n; j++) {
      o = order[j]
      if (o != mp && below(mp, o)) {
        if (cls[o] == "kernel") c = "kernel"
        else if (cls[o] == "net" && c == "search") c = "net"
      }
    }
    if (c != "kernel") for (k = 1; k <= nt; k++) if (under(mp, other[k])) c = "other"
    if (c == "net") print "skipped " type[mp] " " mp
    else if (c == "other") print "skipped below-workspace"
    else if (c == "search") {
      print "search " mp
      if (type[mp] == "btrfs") print "note btrfs " mp
      for (j = 1; j <= n; j++) if (below(order[j], mp)) print "nest " order[j]
    }
  }
}
'

# mount_plan: M_PLAN from F_MOUNTS and the workspaces; M_SKIPPED, its skipped
# and note lines, odd bytes replaced.
mount_plan() {
  _mp_own=$S_WS
  if [ -n "$W_UPSTREAM" ]; then _mp_own="$_mp_own$NL$W_UPSTREAM"; fi
  if recordings_left; then _mp_own="$_mp_own$NL$D_REC"; fi
  _mp_other=$(printf '%s\n' "$S_OTHERS" | awk '$1 == "OTHER" { print $9 }')
  M_PLAN=$(printf '%s\n=\n%s\n=\n%s\n' "$_mp_own" "$_mp_other" "$F_MOUNTS" | awk "$AWK_MOUNTS") || {
    fail foreign-files 'the mount table cannot be read'
    return 1
  }
  case "$NL$M_PLAN$NL" in
    *"${NL}own$NL"*)
      fail foreign-files "a mount lies at or below the workspace, the upstream or the project's recordings folder: unmount it first"
      return 1
      ;;
    *"${NL}bad "*)
      fail foreign-files 'the mount table holds a line out of form or a mount point with a backslash: nothing was searched'
      return 1
      ;;
  esac
  M_SKIPPED=$(printf '%s\n' "$M_PLAN" | awk '/^skipped / { print } /^note btrfs / { print "note: btrfs " substr($0, 12) ": nested subvolumes and snapshots are not searched" }' | tr -c '\012 -~' '?') || return 1
}

# search_each KIND: S_HITS, the hits of the search (KIND search) or of the count
# of files without an owner (KIND nouser) over every searched mount.
search_each() {
  S_HITS=''
  _se_cur='' _se_nest=''
  while IFS= read -r _se; do
    case $_se in
      'search '*)
        if [ -n "$_se_cur" ]; then search_one "$1" "$_se_cur" "$_se_nest" || return 1; fi
        _se_cur=${_se#search } _se_nest=''
        ;;
      'nest '*) _se_nest="$_se_nest${_se#nest }$NL" ;;
    esac
  done <<EOF
$M_PLAN
EOF
  if [ -n "$_se_cur" ]; then search_one "$1" "$_se_cur" "$_se_nest" || return 1; fi
  S_HITS=${S_HITS%"$NL"}
}

search_one() {
  "$1_words" "$2" "$3" || return 1
  # The user-space mounts below this one, which the plan lists as skipped.
  _so_points=$(printf '%s\n=\n%s\n' "$3" "$M_PLAN" | awk '
    !s { if ($0 == "=") s = 1; else nest[$0] = 1; next }
    /^skipped fuse(\.[^ ]*)? / { sub(/^skipped [^ ]* /, ""); if ($0 in nest) print }') || return 1
  run_find "$WORDS" "$_so_points" || {
    fail foreign-files "the search of the mount $(printf '%s' "$2" | tr -c ' -~' '?') did not finish: nothing changed; run the plan again"
    return 1
  }
  if [ -n "$HITS" ]; then S_HITS="$S_HITS$HITS$NL"; fi
}

# gather_search: F_SEARCH, the hits of the whole search.
gather_search() {
  if [ -n "$CASE" ]; then
    cfv search ''
    F_SEARCH=$CFV
    return 0
  fi
  search_each search || return 1
  F_SEARCH=$S_HITS
}

# owned_below DIR DEPTH: HITS, the files of the two accounts below DIR (all of
# them, or with DEPTH 1 only the entries of DIR). DIR absent: none.
owned_below() {
  HITS=''
  place_dir "$1"
  [ -d "$P" ] || return 0
  fact_numbers pred search
  _ob="-P$NL$P$NL-xdev$NL-mindepth${NL}1"
  if [ "$2" = 1 ]; then _ob="$_ob$NL-maxdepth${NL}1"; fi
  run_find "$_ob$NL$PRED$NL-printf$NL$FMT"
}

# split_temp HITS: T_HITS, the hits in the temporary folders, and T_OTHER, the
# rest.
split_temp() {
  T_HITS='' T_OTHER=''
  while IFS= read -r _st; do
    [ -n "$_st" ] || continue
    _stp=${_st#* }
    _stp=${_stp#* }
    case $_stp in
      /tmp/* | /var/tmp/* | /dev/shm/*) T_HITS="$T_HITS$_st$NL" ;;
      *) T_OTHER="$T_OTHER$_st$NL" ;;
    esac
  done <<EOF
$1
EOF
  T_HITS=${T_HITS%"$NL"}
  T_OTHER=${T_OTHER%"$NL"}
}

# --- the checks of processes, units, runtime files, references -----------------

gather_procs() {
  if [ -n "$CASE" ]; then
    cfv procs ''
    F_PROCS=$CFV
    return 0
  fi
  fact_procs || {
    fail processes 'the process table cannot be read'
    return 1
  }
  F_PROCS=$FACT
}

# AWK_UNITFILES reads the unit files whose names are its input lines and prints
# the unit of each that names one of the words in a User=, Group=,
# SupplementaryGroups=, SocketUser= or SocketGroup= line.
AWK_UNITFILES='
{
  f = $0; u = f; sub(/.*\//, "", u)
  if (f ~ /\.d\/[^\/]*$/) { u = f; sub(/\/[^\/]*$/, "", u); sub(/.*\//, "", u); sub(/\.d$/, "", u) }
  hit = 0
  while ((r = (getline l < f)) > 0) {
    if (l ~ /^[ \t]*(User|Group|SupplementaryGroups|SocketUser|SocketGroup)[ \t]*=/) {
      v = l; sub(/^[^=]*=/, "", v); n = split(v, w, /[ \t]+/)
      for (i = 1; i <= n; i++) if (w[i] != "" && index(words, " " w[i] " ")) hit = 1
    }
  }
  if (r < 0) { print "unreadable " u; next }
  close(f)
  if (hit && !(u in seen)) { seen[u] = 1; print u }
}
'

# gather_units: F_UNITS, the loaded units of the two accounts, the loaded units
# of the project's exchange and mailbox and the units whose files name an
# account. An exchange or mail unit counts by its name alone, whole up to
# .socket or @, so that the units of a project alpha-2 are not alpha's: a socket whose unit file is gone
# still listens, and no file names its account any more.
gather_units() {
  if [ -n "$CASE" ]; then
    cfv units ''
    F_UNITS=$CFV
    return 0
  fi
  F_UNITS=''
  fact_units list || {
    fail units 'systemctl list-units failed'
    return 1
  }
  _gu_list=$(printf '%s\n' "$FACT" | awk -v p="$L_UNIT_PREFIX" '{ for (i = 1; i <= NF; i++) if (index($i, p) == 1) { print $i; break } }') || return 1
  while IFS= read -r _gu; do
    [ -n "$_gu" ] || continue
    case $_gu in
      *[!A-Za-z0-9:_.@\\-]*)
        fail units 'systemctl named a unit outside the unit name grammar'
        return 1
        ;;
    esac
    fact_units user "$_gu" || {
      fail units "systemctl show $_gu failed"
      return 1
    }
    case " $S_HU $S_WU $S_HUID $S_WUID " in
      *" $FACT "*) F_UNITS="$F_UNITS$_gu$NL" ;;
    esac
  done <<EOF
$_gu_list
EOF
  fact_units project || {
    fail units 'systemctl list-units failed'
    return 1
  }
  _gu_list=$(printf '%s\n' "$FACT" | awk -v u="$K_EXCHANGE_UNIT$A_PROJECT" -v m="$K_MAIL_UNIT$A_PROJECT" '{ for (i = 1; i <= NF; i++) if ($i == u ".socket" || index($i, u "@") == 1 || $i == m ".socket" || index($i, m "@") == 1) { print $i; break } }') || return 1
  if [ -n "$_gu_list" ]; then F_UNITS="$F_UNITS$_gu_list$NL"; fi
  _gu_files=''
  for _gu in $K_UNIT_DIRS; do
    place_dir "$_gu"
    [ -d "$P" ] || continue
    _gu_f=$(find -P "$P" -type f -print) || {
      fail units "the unit folder $_gu cannot be listed"
      return 1
    }
    if [ -n "$_gu_f" ]; then _gu_files="$_gu_files$_gu_f$NL"; fi
  done
  if [ -n "$_gu_files" ]; then
    _gu_hits=$(printf '%s' "$_gu_files" | awk -v words=" $S_HU $S_WU $NUMS " "$AWK_UNITFILES") || return 1
    case "$NL$_gu_hits" in
      *"${NL}unreadable "*)
        fail units 'a unit file cannot be read'
        return 1
        ;;
    esac
    if [ -n "$_gu_hits" ]; then F_UNITS="$F_UNITS$_gu_hits$NL"; fi
  fi
  F_UNITS=$(printf '%s' "$F_UNITS" | tr -c '\012 -~' '?')
}

gather_runtime() {
  if [ -n "$CASE" ]; then
    cfv runtime ''
    F_RUNTIME=$CFV
    return 0
  fi
  owned_below "$L_INSTANCE_RUN" all || {
    fail runtime-files "the search of $L_INSTANCE_RUN did not finish"
    return 1
  }
  F_RUNTIME=$HITS
}

# AWK_TOKENS reads the files whose names are its input lines and prints the
# name of each in which a word of words stands alone (between bytes outside
# letters, digits, _ and -). An unreadable file is printed as "unreadable".
AWK_TOKENS='
{
  f = $0; hit = 0
  while ((r = (getline l < f)) > 0) {
    gsub(/[^A-Za-z0-9_-]+/, " ", l); n = split(l, w, " ")
    for (i = 1; i <= n; i++) if (index(words, " " w[i] " ")) hit = 1
  }
  if (r < 0) { print "unreadable " f; next }
  close(f)
  if (hit) print f
}
'

# AWK_SUBIDS reads /etc/subuid or /etc/subgid and prints its name when a line's
# first field is one of words.
AWK_SUBIDS='
{ split($0, a, ":"); if (index(words, " " a[1] " ")) hit = 1 }
END { if (hit) print FILENAME }
'

# strip_root LINES: STRIPPED, the lines with ROOTP taken off their start.
strip_root() {
  if [ -z "$ROOTP" ]; then
    STRIPPED=$1
    return 0
  fi
  STRIPPED=$(printf '%s\n' "$1" | awk -v r="$ROOTP" '{ if (index($0, r "/") == 1) print substr($0, length(r) + 1); else if (index($0, "unreadable " r "/") == 1) print "unreadable " substr($0, length(r) + 12); else print }') || return 1
}

# gather_refs: F_REFS, the files that name either account (never their text). A
# link in a cron folder is read as cron does, through the link: one that leads to
# no regular file of root's is refused.
gather_refs() {
  if [ -n "$CASE" ]; then
    cfv refs ''
    F_REFS=$CFV
    return 0
  fi
  _gr_files=''
  for _gr in $K_NAMED_FILES "$L_RENDER_GATE_PEERS"; do
    place "$_gr"
    if [ -f "$P" ]; then _gr_files="$_gr_files$P$NL"; fi
  done
  for _gr in /etc/sudoers.d $K_CRON_DIRS $K_TMPFILES_DIRS; do
    place_dir "$_gr"
    [ -d "$P" ] || continue
    _gr_f=$(find -P "$P" -type f -print) || {
      fail references "the folder $_gr cannot be listed"
      return 1
    }
    if [ -n "$_gr_f" ]; then _gr_files="$_gr_files$_gr_f$NL"; fi
  done
  _gr_bad=''
  for _gr in $K_CRON_DIRS; do
    place_dir "$_gr"
    [ -d "$P" ] || continue
    _gr_f=$(find -P "$P" -type l -print) || {
      fail references "the folder $_gr cannot be listed"
      return 1
    }
    while IFS= read -r _gr_l; do
      [ -n "$_gr_l" ] || continue
      fact_target "$_gr_l" || {
        fail references "a link in the folder $_gr cannot be read"
        return 1
      }
      case $FACT in
        '0 '*' regular file' | '0 '*' regular empty file') _gr_files="$_gr_files$_gr_l$NL" ;;
        *) _gr_bad="$_gr_bad$_gr_l$NL" ;;
      esac
    done <<EOF
$_gr_f
EOF
  done
  if [ -n "$_gr_bad" ]; then
    strip_root "${_gr_bad%"$NL"}" || return 1
    fail references "these links of the cron folders lead to no regular file of root's; remove them or repair them by hand:$NL$(cap_list "$(printf '%s\n' "$STRIPPED" | tr -c '\012 -~' '?')")"
    return 1
  fi
  _gr_hits=''
  if [ -n "$_gr_files" ]; then
    _gr_hits=$(printf '%s' "$_gr_files" | awk -v words=" $S_HU $S_WU " "$AWK_TOKENS") || return 1
  fi
  for _gr in /etc/subuid /etc/subgid; do
    place "$_gr"
    [ -f "$P" ] || continue
    _gr_s=$(awk -v words=" $S_HU $S_WU $S_HUID $S_WUID " "$AWK_SUBIDS" "$P") || {
      fail references "$_gr cannot be read"
      return 1
    }
    if [ -n "$_gr_s" ]; then _gr_hits="$_gr_hits$NL$_gr_s"; fi
  done
  for _gr in "$S_HU" "$S_WU"; do
    for _grd in /var/lib/systemd/linger /var/spool/cron /var/spool/cron/crontabs; do
      if present "$_grd/$_gr"; then _gr_hits="$_gr_hits$NL$P"; fi
    done
  done
  strip_root "$_gr_hits" || return 1
  F_REFS=$(printf '%s\n' "$STRIPPED" | awk 'NF { print }' | tr -c '\012 -~' '?') || return 1
}

# AWK_IPC reads /proc/sysvipc/msg, sem and shm (their names are its input lines)
# and prints "KIND ID" for an object whose uid, gid, cuid or cgid is one of nums.
AWK_IPC='
{
  f = $0; k = f; sub(/.*\//, "", k); first = 1
  for (x in col) delete col[x]
  while ((getline l < f) > 0) {
    sub(/^[ \t]+/, "", l); n = split(l, w, /[ \t]+/)
    if (first) { for (i = 1; i <= n; i++) col[w[i]] = i; first = 0; continue }
    hit = 0
    split("uid gid cuid cgid", c, " ")
    for (j = 1; j <= 4; j++) if ((c[j] in col) && index(nums, " " w[col[c[j]]] " ")) hit = 1
    id = (k == "msg") ? "msqid" : (k == "sem") ? "semid" : "shmid"
    if (hit) print k " " ((id in col) ? w[col[id]] : "?")
  }
  close(f)
}
'

gather_ipc() {
  if [ -n "$CASE" ]; then
    cfv pts ''
    F_PTS=$CFV
    cfv ipc ''
    F_IPC=$CFV
    return 0
  fi
  owned_below /dev/pts 1 || {
    fail foreign-files 'the terminals cannot be listed'
    return 1
  }
  F_PTS=$HITS
  _gi=''
  for _gk in msg sem shm; do
    place "/proc/sysvipc/$_gk"
    if [ -f "$P" ]; then _gi="$_gi$P$NL"; fi
  done
  F_IPC=''
  if [ -n "$_gi" ]; then
    F_IPC=$(printf '%s' "$_gi" | awk -v nums=" $NUMS " "$AWK_IPC") || return 1
  fi
}

gather_mounts() {
  if [ -n "$CASE" ]; then
    cfv mounts ''
    F_MOUNTS=$CFV
    return 0
  fi
  fact_mounts || {
    fail foreign-files 'the mount table cannot be read'
    return 1
  }
  F_MOUNTS=$FACT
}

# --- the judges: pure functions of the gathered text ----------------------------

judge_env() {
  if [ -n "$F_MARKER" ]; then
    fail production-host "$F_MARKER: this host shows a production marker"
    return 1
  fi
  if [ "$F_DEVCONFIG" != yes ]; then
    fail no-dev-config "$L_CONFIG is missing: the deploy kit's one-time steps come first"
    return 1
  fi
  if [ -n "$F_MISSING" ]; then
    fail tools "$F_MISSING is not on PATH"
    return 1
  fi
  if [ -n "$F_SCRIPT" ]; then
    set -- $F_SCRIPT
    if [ "$1" != 0 ] || [ "$#" -lt 7 ] || [ $((0$3 & 022)) -ne 0 ]; then
      fail script-owner "this script is not root's, or its group or others may write it"
      return 1
    fi
  fi
  if [ -n "$F_TYPED" ]; then
    fail script-owner "a link lies on the way to this script: type its path without one"
    return 1
  fi
}

# The projects file, in the grammar of internal/launcher parseProjects: one
# project per line, empty lines and lines that start with # skipped, the seven
# members in order, one blank apart. It prints "ERR DETAIL" for the first
# refusal, else "WANT HU HUID HGID WU WUID WGID WS" and "LINE TEXT" for the
# wanted project, and "OTHER NAME HU HUID HGID WU WUID WGID WS" for every other.
AWK_PROJECTS='
function bad(r) { print "ERR line " NR ": " r; done = 1; exit 0 }
function isid(s) { return s ~ /^[1-9][0-9]*$/ && length(s) <= 10 && s + 0 <= 2147483647 && !(s + 0 >= 61184 && s + 0 <= 65519) }
function iscount(s, lo, hi) { return s ~ /^(0|[1-9][0-9]*)$/ && length(s) <= 11 && s + 0 >= lo && s + 0 <= hi }
function account(s, what, prefix,   a, d) {
  if (split(s, a, ":") != 3) bad(what ": not USER:UID:GID")
  d = substr(a[1], length(prefix) + 1)
  if (substr(a[1], 1, length(prefix)) != prefix || length(d) != 2) bad(what ": the user is not the layout prefix and two digits")
  if (d !~ /^[0-9][0-9]$/ || d == "00") bad(what ": the user digits are not 01 to 99")
  if (!isid(a[2])) bad(what ": the uid is not a canonical id")
  if (!isid(a[3])) bad(what ": the gid is not a canonical id")
  AU = a[1]; AUID = a[2]; AGID = a[3]; AN = d
}
BEGIN { n = split("project holder workload workspace memory swap tasks", key, " ") }
{
  if ($0 == "" || substr($0, 1, 1) == "#") next
  if ($0 !~ /^[^ ]+( [^ ]+)*$/ || split($0, f, " ") != 7) bad("the members are not the seven of a project, one blank apart")
  for (i = 1; i <= n; i++) {
    if (index(f[i], key[i] "=") != 1 || length(f[i]) == length(key[i]) + 1) bad("member " i " is not " key[i] "=VALUE in order")
    v[i] = substr(f[i], length(key[i]) + 2)
  }
  nm = v[1]
  if (length(nm) > 63 || nm !~ /^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/) bad("the project name is not a project name")
  if (nm in seen) bad("the project appears twice")
  seen[nm] = 1
  account(v[2], "holder", hp); hu = AU; huid = AUID; hgid = AGID; hn = AN
  account(v[3], "workload", wp); wu = AU; wuid = AUID; wgid = AGID; wn = AN
  if (hn != wn) bad("the holder and workload accounts have different numbers")
  if (huid == wuid || hgid == wgid) bad("the holder and workload share an id")
  ws = v[4]
  if (ws !~ /^\// || ws == "/" || ws ~ /\/\// || ws ~ /\/$/ || ws ~ /\/\.\.?(\/|$)/) bad("the workspace is not an absolute clean path without a blank")
  if (!iscount(v[5], 268435456, 68719476736) || !iscount(v[6], 0, 68719476736) || !iscount(v[7], 16, 65536)) bad("memory, swap and tasks are not canonical numbers within the unit limits")
  r = hu " " huid " " hgid " " wu " " wuid " " wgid " " ws
  if (nm == want) { line = $0; mine = r } else others = others "OTHER " nm " " r "\n"
}
END { if (done) exit 0; if (mine != "") { print "WANT " mine; print "LINE " line }; printf "%s", others }
'

# parse_projects TEXT CODE PREFIX: PJ, the awk program's answer for TEXT;
# status 1 with ERR set when TEXT is refused.
parse_projects() {
  PJ=$(printf '%s' "$1" | awk -v want="$A_PROJECT" -v hp="$L_HOLDER_PREFIX" -v wp="$L_WORKLOAD_PREFIX" "$AWK_PROJECTS") || {
    fail "$2" 'the projects grammar could not be judged'
    return 1
  }
  case $PJ in
    'ERR '*)
      fail "$2" "${3}${PJ#ERR }"
      return 1
      ;;
  esac
}

# set_facts WANT-LINE: S_HU S_HUID S_HGID S_WU S_WUID S_WGID S_WS and NUMS.
set_facts() {
  set -- $1
  S_HU=$2 S_HUID=$3 S_HGID=$4 S_WU=$5 S_WUID=$6 S_WGID=$7 S_WS=$8
  NUMS="$S_HUID $S_HGID $S_WUID $S_WGID"
}

# judge_projects: the projects file and the record; the line of the file and
# the record's copy must be equal when both exist.
judge_projects() {
  S_LINE='' S_FROM='' S_OTHERS='' PJ='' S_PMODE='' S_POWN=''
  case $F_projects_ST in
    absent) ;;
    *)
      set -- $F_projects_ST
      if [ "$#" -lt 7 ] || [ "$7" != regular ]; then
        fail projects "$L_LAUNCHER_PROJECTS is not a regular file"
        return 1
      fi
      if [ "$1" != 0 ] || [ "$2" != 0 ]; then
        fail projects "$L_LAUNCHER_PROJECTS is not root's, root group's file"
        return 1
      fi
      if [ $((0$3 & 07111)) -ne 0 ] || [ "$4" != 1 ]; then
        fail projects "$L_LAUNCHER_PROJECTS has an execute or special bit, or more than one link"
        return 1
      fi
      if [ "$5" -gt "$K_PROJECTS_MAX" ] || [ "$5" -eq 0 ]; then
        fail projects "$L_LAUNCHER_PROJECTS is empty or over $K_PROJECTS_MAX bytes"
        return 1
      fi
      if [ "$F_projects_BAD" -ne 0 ]; then
        fail projects "$L_LAUNCHER_PROJECTS holds a byte outside printable ASCII and LF"
        return 1
      fi
      case $F_projects in
        *"$NL") ;;
        *)
          fail projects "$L_LAUNCHER_PROJECTS: the last line has no LF"
          return 1
          ;;
      esac
      S_PMODE=$3 S_POWN="$1 $2 $3"
      parse_projects "$F_projects" projects "$L_LAUNCHER_PROJECTS " || return 1
      ;;
  esac
  case "$NL$PJ" in
    *"${NL}WANT "*)
      S_FROM='the projects file'
      S_LINE=$(printf '%s\n' "$PJ" | awk '/^LINE / { print substr($0, 6) }')
      set_facts "$(printf '%s\n' "$PJ" | awk '/^WANT / { print }')"
      ;;
  esac
  S_OTHERS=$(printf '%s\n' "$PJ" | awk '/^OTHER / { print }')
  judge_record || return 1
  if [ -z "$S_LINE" ]; then
    fail unknown-project "$A_PROJECT has no line in $L_LAUNCHER_PROJECTS and no record $D_RECORD"
    return 1
  fi
  if ! path_form "$S_WS" || [ "$S_WS" = / ]; then
    fail path-form "the workspace $S_WS is not an absolute path of components of A-Z a-z 0-9 . _ - (no empty, . or .. component, no trailing slash)"
    return 1
  fi
}

# judge_record: the kit's own record, read when it exists: root's plain file
# of mode 0600 with one link, its line in the projects grammar.
judge_record() {
  R_CHOICES=''
  case $F_record_ST in absent) return 0 ;; esac
  set -- $F_record_ST
  if [ "$#" -lt 7 ] || [ "$7" != regular ] || [ "$1" != 0 ] || [ "$3" != 600 ] || [ "$4" != 1 ] || [ "$5" -gt "$K_WORD_MAX" ] || [ "$F_record_BAD" -ne 0 ]; then
    fail record "$D_RECORD is not root's plain file of mode 0600 with one link, at most $K_WORD_MAX bytes of text"
    return 1
  fi
  _jr=$(printf '%s' "$F_record" | awk -v head="$K_RECORD_HEAD" -v want="$A_PROJECT" '
    NR == 1 && $0 != head { bad = 1 }
    NR == 2 && $0 != "project " want { bad = 1 }
    NR == 3 { if (substr($0, 1, 5) != "line ") bad = 1; else line = substr($0, 6) }
    NR == 4 { h = $0 } NR == 5 { w = $0 }
    NR > 5 && $0 !~ /^(commits (collected|given-up)|given-up [A-Za-z0-9._\/-]+|recordings (delete|keep)|upstream \/[A-Za-z0-9._\/-]*)$/ { bad = 1 }
    END { if (bad || NR < 7) print "BAD"; else { print line; print h; print w } }')
  if [ "$_jr" = BAD ] || [ -z "$_jr" ]; then
    fail record "$D_RECORD is not a record of this kit for $A_PROJECT"
    return 1
  fi
  _jr_line=$(printf '%s\n' "$_jr" | awk 'NR == 1')
  _jr_hw=$(printf '%s\n' "$_jr" | awk 'NR > 1')
  _jr_pj=$PJ
  parse_projects "$_jr_line$NL" record "$D_RECORD: its line " || return 1
  case "$NL$PJ" in
    *"${NL}WANT "*) ;;
    *)
      fail record "$D_RECORD: its line is not the line of $A_PROJECT"
      return 1
      ;;
  esac
  _jr_want=$(printf '%s\n' "$PJ" | awk '/^WANT / { print }')
  set -- $_jr_want
  if [ "$_jr_hw" != "holder $2 $3 $4${NL}workload $5 $6 $7" ]; then
    fail record "$D_RECORD: its accounts are not its line's"
    return 1
  fi
  PJ=$_jr_pj
  if [ -n "$S_LINE" ] && [ "$S_LINE" != "$_jr_line" ]; then
    fail record "$D_RECORD holds another line of $A_PROJECT than $L_LAUNCHER_PROJECTS: compare the two by hand"
    return 1
  fi
  R_CHOICES=$(printf '%s' "$F_record" | awk 'NR > 5')
  if [ -z "$S_LINE" ]; then
    S_FROM='the record'
    S_LINE=$_jr_line
    set_facts "$_jr_want"
  fi
}

# The owner's word: the lines of the forms below, each at most once but
# given-up. It prints "ERR CODE DETAIL", or the choices.
AWK_WORD='
function form(r) { print "ERR word-form line " NR ": " r; done = 1; exit 0 }
function clean(p) { return p ~ /^\/[A-Za-z0-9._\/-]*$/ && p !~ /\/\// && (p == "/" || p !~ /\/$/) && p !~ /\/\.\.?(\/|$)/ }
{
  l = $0; k = ""
  if (l ~ /^project [^ ]+$/) { k = "project"; val = substr(l, 9) }
  else if (l == "login ended") { k = "login"; val = "ended" }
  else if (l == "commits collected" || l == "commits given-up") { k = "commits"; val = substr(l, 9) }
  else if (l ~ /^given-up [A-Za-z0-9._\/-]+$/) {
    val = substr(l, 10)
    if (length(val) > 200) form("a given-up ref name is longer than 200 bytes")
    given = given "GIVEN " val "\n"; ng++; next
  }
  else if (l == "recordings delete" || l == "recordings keep") { k = "recordings"; val = substr(l, 12) }
  else if (l ~ /^upstream /) { k = "upstream"; val = substr(l, 10); if (!clean(val)) form("the upstream is not an absolute path of components of A-Z a-z 0-9 . _ - (no empty, . or .. component, no trailing slash)") }
  else form("not a line of the word: project, login ended, commits, given-up, recordings or upstream")
  if (k in has) form("the " k " line appears twice")
  has[k] = val
}
END {
  if (done) exit 0
  split("project login commits recordings", req, " ")
  for (i = 1; i <= 4; i++) if (!(req[i] in has)) { print "ERR word-form the word has no " req[i] " line"; exit 0 }
  if (has["commits"] == "given-up" && ng == 0) { print "ERR word-form commits given-up needs a given-up line for each ref given up"; exit 0 }
  if (has["commits"] != "given-up" && ng > 0) { print "ERR word-form a given-up line needs commits given-up"; exit 0 }
  if (has["project"] != want) { print "ERR word-project the word names the project " has["project"]; exit 0 }
  print "COMMITS " has["commits"]; print "RECORDINGS " has["recordings"]
  if ("upstream" in has) print "UPSTREAM " has["upstream"]
  printf "%s", given
}
'

# judge_mark: the mark, when it is there, is a regular file of root: a link, a
# folder or another account's file says nothing and is not removed.
judge_mark() {
  [ "$F_mark_ST" != absent ] || return 0
  set -- $F_mark_ST
  if [ "$#" -lt 8 ] || [ "$1" != 0 ] || [ "$7" != regular ]; then
    fail mark "$D_MARK is not a regular file of root's"
    return 1
  fi
}

# old_mark: whether the mark is there although the line of the project is still
# in the projects file. A removal writes its mark long after it took the line
# out, so that mark is of an earlier removal and the project was provisioned
# again since. Step 1 removes it before it writes the record.
old_mark() {
  [ "$F_mark_ST" != absent ] && [ "$S_FROM" = 'the projects file' ]
}

# cleanup_only: the mark and the record exist and the line is gone: step 14 was
# reached, since step 1 leaves no older mark beside the record. Only the word
# and the record are left to remove, and no word is needed. The workspace, the
# upstream and the recordings folder are gone or given away by then, and steps 12
# and 13 are over: what lies at one of these paths now, and an account that has
# one of the two names or the four numbers now, was made since, perhaps for a new
# project. Steps 6 to 13 leave it all, and no check asks for it (plan_cleanup).
cleanup_only() {
  [ "$F_mark_ST" != absent ] && [ "$F_record_ST" != absent ] && [ "$S_FROM" = 'the record' ]
}

# judge_word: the owner's word, its file and its time. In cleanup_only the
# record's choices stand. Otherwise a mark that is there is of an earlier
# removal (old_mark), and a word that is not younger was given for that one:
# step 14 wrote the mark and stopped before it removed the word. The times are
# whole seconds, so an equal one is spent. Step 1 removes the old mark only
# after this judgement, so a spent word never outlives the mark by the kit.
# A stamp that is not older than the word says that the project was provisioned
# again after the word: the word was not given for that one. Step 2 removes the
# stamp, so a removal that stopped after it goes on.
judge_word() {
  W_COMMITS='' W_RECORDINGS='' W_UPSTREAM='' W_GIVEN='' W_TIME=''
  if cleanup_only; then
    W_COMMITS=$(printf '%s\n' "$R_CHOICES" | awk '/^commits / { print $2 }')
    W_RECORDINGS=$(printf '%s\n' "$R_CHOICES" | awk '/^recordings / { print $2 }')
    W_UPSTREAM=$(printf '%s\n' "$R_CHOICES" | awk '/^upstream / { print substr($0, 10) }')
    W_GIVEN=$(printf '%s\n' "$R_CHOICES" | awk '/^given-up / { print substr($0, 10) }')
    return 0
  fi
  if [ "$F_word_ST" = absent ]; then
    fail no-word "$D_WORD is missing: a word file is needed (--dry prints its form)"
    return 1
  fi
  set -- $F_word_ST
  if [ "$#" -lt 7 ]; then
    fail word-rule "$D_WORD cannot be judged"
    return 1
  fi
  if [ "$7 ${8-}" = 'symbolic link' ]; then
    fail word-rule "$D_WORD is a symbolic link"
    return 1
  fi
  if [ "$7" != regular ]; then
    fail word-rule "$D_WORD is not a plain file"
    return 1
  fi
  if [ "$1" != 0 ]; then
    fail word-rule "$D_WORD is not root's"
    return 1
  fi
  if [ "$3" != 600 ] && [ "$3" != 644 ]; then
    fail word-rule "$D_WORD has the mode $3, not 0600 or 0644"
    return 1
  fi
  if [ "$4" != 1 ]; then
    fail word-rule "$D_WORD has $4 links, not one"
    return 1
  fi
  if [ "$5" -gt "$K_WORD_MAX" ]; then
    fail word-rule "$D_WORD is over $K_WORD_MAX bytes"
    return 1
  fi
  _jw_time=$6
  if [ "$F_word_BAD" -ne 0 ]; then
    fail word-form "$D_WORD holds a byte outside printable ASCII and LF"
    return 1
  fi
  case $F_word in
    *"$NL") ;;
    *)
      fail word-form "$D_WORD is empty or its last line has no LF"
      return 1
      ;;
  esac
  _jw=$(printf '%s' "$F_word" | awk -v want="$A_PROJECT" "$AWK_WORD") || {
    fail word-form 'the word could not be judged'
    return 1
  }
  case $_jw in
    'ERR '*)
      _jw=${_jw#ERR }
      fail "${_jw%% *}" "$D_WORD: ${_jw#* }"
      return 1
      ;;
  esac
  case $F_NOW in
    '' | *[!0-9]*)
      fail word-old 'the time cannot be told'
      return 1
      ;;
  esac
  if [ "$_jw_time" -gt "$F_NOW" ]; then
    fail word-old "$D_WORD has a time in the future: type it again"
    return 1
  fi
  if [ $((F_NOW - _jw_time)) -gt $((K_WORD_HOURS * 3600)) ]; then
    fail word-old "$D_WORD is more than $K_WORD_HOURS hours old: type it again"
    return 1
  fi
  if [ "$F_mark_ST" != absent ]; then
    set -- $F_mark_ST
    if ! [ "$_jw_time" -gt "$6" ]; then
      fail word-spent "$D_WORD was given for the earlier removal of $A_PROJECT: it is not younger than that removal's mark $D_MARK: a new word file is needed"
      return 1
    fi
  fi
  if [ "$F_stamp_ST" != absent ]; then
    set -- $F_stamp_ST
    if ! [ "$_jw_time" -gt "$6" ]; then
      fail word-spent "$D_WORD is not younger than the stamp $D_STAMP: $A_PROJECT was provisioned again after the word: a new word file is needed"
      return 1
    fi
  fi
  W_TIME=$_jw_time
  W_COMMITS=$(printf '%s\n' "$_jw" | awk '/^COMMITS / { print $2 }')
  W_RECORDINGS=$(printf '%s\n' "$_jw" | awk '/^RECORDINGS / { print $2 }')
  W_UPSTREAM=$(printf '%s\n' "$_jw" | awk '/^UPSTREAM / { print substr($0, 10) }')
  W_GIVEN=$(printf '%s\n' "$_jw" | awk '/^GIVEN / { print substr($0, 7) }')
}

# judge_started: a lead that started after the word spends it. A start with
# recording makes a new file in the project's recordings folder, so a folder that
# changed at the time of the word or later refuses. A start that records nothing
# new directly in the folder shows no such trace. A record of this removal ends
# this check only when the stamp is gone too: no lead starts after step 2, and
# later steps change the folder themselves. Between step 1 and step 2 a lead can
# still start. A record beside an old mark is of the earlier removal (old_mark).
judge_started() {
  if [ "$F_record_ST" != absent ] && [ "$F_stamp_ST" = absent ] && ! old_mark; then return 0; fi
  _jst=$(printf '%s\n' "$F_CHAIN_recordings" | awk '$1 == "self" && $3 != "absent" { print $8 }')
  [ -n "$_jst" ] || return 0
  if ! [ "$W_TIME" -gt "$_jst" ]; then
    fail word-spent "$D_WORD is not younger than the last change of the recordings folder $D_REC: a lead started after the word, or the age rule changed the folder: a new word file is needed"
    return 1
  fi
}

# AWK_SHARED reads the OTHER lines of the projects file and prints how another
# project shares an account, a number or the workspace (by components), or
# keeps its workspace in a temporary folder, which step 10 enters.
AWK_SHARED='
function under(a, b) { return a == b || index(a, b "/") == 1 }
$1 == "OTHER" {
  if ($3 == hu || $3 == wu || $6 == hu || $6 == wu) print $2 ": its line names an account of " want
  split($4 " " $5 " " $7 " " $8, n, " ")
  for (i = 1; i <= 4; i++) if (index(nums, " " n[i] " ")) { print $2 ": its line names the number " n[i]; break }
  if (under($9, ws) || under(ws, $9)) print $2 ": its workspace is, holds or lies in the workspace"
  if (under($9, "/tmp") || under($9, "/var/tmp") || under($9, "/dev/shm")) print $2 ": its workspace lies in a temporary folder, which step 10 enters"
}
'

# components PATH: CN, the number of components of an absolute clean path.
components() {
  _cm=${1#/}
  CN=1
  while :; do
    case $_cm in
      */*)
        _cm=${_cm#*/}
        CN=$((CN + 1))
        ;;
      *) break ;;
    esac
  done
}

# judge_relations: the workspace and the upstream are neither, nor hold, nor lie
# in the folders of the kit's layout, the managed executable folder and the
# installed agents' among them, the script's folder and the temporary folders; the
# workspace has at least three components, so that a wrong line never names a
# folder like /srv or /var/lib; the upstream is not related to the workspace or
# another project's.
judge_relations() {
  _jl_fixed="$L_SANDBOX_INPUTS $L_CONFIG $L_LIB $L_AGENTS $L_INSTANCE_RUN $L_RECORDINGS $L_RECORDING_SWITCH $HERE $K_TEMP_DIRS"
  _js=$(printf '%s\n' "$S_OTHERS" | awk -v hu="$S_HU" -v wu="$S_WU" -v nums=" $NUMS " -v ws="$S_WS" -v want="$A_PROJECT" "$AWK_SHARED")
  if [ -n "$_js" ]; then
    fail shared-account "another line of $L_LAUNCHER_PROJECTS shares with $A_PROJECT:$NL$(cap_list "$_js")"
    return 1
  fi
  for _jl in $_jl_fixed; do
    if related "$S_WS" "$_jl"; then
      fail shared-account "the workspace $S_WS is, holds or lies in $_jl"
      return 1
    fi
  done
  components "$S_WS"
  if [ "$CN" -lt 3 ]; then
    fail path-form "the workspace $S_WS has fewer than three components"
    return 1
  fi
  [ -n "$W_UPSTREAM" ] || return 0
  if ! path_form "$W_UPSTREAM"; then
    fail word-form "the upstream $W_UPSTREAM is not an absolute path of components of A-Z a-z 0-9 . _ -"
    return 1
  fi
  for _jl in $_jl_fixed "$S_WS"; do
    if related "$W_UPSTREAM" "$_jl"; then
      fail upstream-parent "the upstream $W_UPSTREAM is, holds or lies in $_jl"
      return 1
    fi
  done
  _jl=$(printf '%s\n' "$S_OTHERS" | awk -v u="$W_UPSTREAM" 'function under(a, b) { return a == b || index(a, b "/") == 1 } $1 == "OTHER" && (under(u, $9) || under($9, u)) { print $2 }')
  if [ -n "$_jl" ]; then
    fail upstream-parent "the upstream $W_UPSTREAM is, holds or lies in the workspace of $_jl"
    return 1
  fi
}

K_UP_HAND='an upstream of another form is removed by hand, and the word names none'

# judge_upstream_name: the upstream is bound to the project: it has at least
# three components and its last one is NAME or NAME.git.
judge_upstream_name() {
  [ -n "$W_UPSTREAM" ] || return 0
  components "$W_UPSTREAM"
  if [ "$CN" -lt 3 ]; then
    fail upstream-form "the upstream $W_UPSTREAM has fewer than three components: $K_UP_HAND"
    return 1
  fi
  case ${W_UPSTREAM##*/} in
    "$A_PROJECT" | "$A_PROJECT.git") ;;
    *)
      fail upstream-form "the last component of the upstream $W_UPSTREAM is not $A_PROJECT or $A_PROJECT.git: $K_UP_HAND"
      return 1
      ;;
  esac
}

# gather_upstream_repo: F_UPREPO, "gone" for an upstream that no longer
# exists, else "REL TYPE" of HEAD, objects and refs in it, of .git, and of the
# three in .git when .git is a real folder. Links are not followed.
gather_upstream_repo() {
  F_UPREPO=''
  [ -n "$W_UPSTREAM" ] || return 0
  if [ -n "$CASE" ]; then
    cfv upstream-repo ''
    F_UPREPO=$CFV
    return 0
  fi
  fact_numbers stat "$W_UPSTREAM" || return 1
  if [ "$FACT" = absent ]; then
    F_UPREPO=gone
    return 0
  fi
  for _gu in HEAD objects refs .git .git/HEAD .git/objects .git/refs; do
    case $_gu in
      .git/*)
        case "$NL$F_UPREPO" in
          *"${NL}.git directory$NL"*) ;;
          *) continue ;;
        esac
        ;;
    esac
    fact_numbers stat "$W_UPSTREAM/$_gu" || return 1
    if [ "$FACT" = absent ]; then
      _gut=absent
    else
      set -- $FACT
      shift 6
      _gut=$*
    fi
    F_UPREPO="$F_UPREPO$_gu $_gut$NL"
  done
}

# judge_upstream_repo: an upstream that exists has the form of a repository: a
# regular file HEAD and real folders objects and refs directly in it (a bare
# repository), or a real folder .git that holds those three. W_UPFORM says
# which, for the plan. In cleanup_only nothing removes it, so its form is not
# judged.
judge_upstream_repo() {
  W_UPFORM=''
  [ -n "$W_UPSTREAM" ] || return 0
  if [ "$F_UPREPO" = gone ]; then
    W_UPFORM='gone'
    return 0
  fi
  if cleanup_only; then
    W_UPFORM='there again: it stays'
    return 0
  fi
  _ju=$(printf '%s\n' "$F_UPREPO" | awk '
    function file(x) { return x == "regular file" || x == "regular empty file" }
    NF >= 2 { v[$1] = substr($0, length($1) + 2) }
    END {
      if (file(v["HEAD"]) && v["objects"] == "directory" && v["refs"] == "directory") print "bare"
      else if (v[".git"] == "directory" && file(v[".git/HEAD"]) && v[".git/objects"] == "directory" && v[".git/refs"] == "directory") print "dotgit"
      else print "no"
    }')
  case $_ju in
    bare) W_UPFORM='a bare repository' ;;
    dotgit) W_UPFORM='a repository with a .git folder' ;;
    *)
      fail upstream-form "the upstream $W_UPSTREAM has not the form of a repository (a regular file HEAD and real folders objects and refs, in it or in a real folder .git): $K_UP_HAND"
      return 1
      ;;
  esac
}

# AWK_ACCOUNTS reads the gathered account facts and prints "MISMATCH REASON"
# when the database does not hold the line's numbers, and "EXISTS NAME" and
# "GROUP NAME MEMBERS" for the plan.
AWK_ACCOUNTS='
function who(x, kind) { return (x == "-" || x == "") ? "no " kind : "the " kind " " x }
{ rest = substr($0, length($1) + length($2) + 3); v[$1 " " $2] = rest }
$1 == "passwd" && rest != "-" { print "EXISTS " $2 }
$1 == "group" && rest != "-" { split(rest, ge, ":"); print "GROUP " $2 " " ge[4] }
END {
  split(hu " " huid " " hgid " " wu " " wuid " " wgid, a, " ")
  for (k = 0; k <= 3; k += 3) {
    u = a[k + 1]; id = a[k + 2]; g = a[k + 3]
    e = v["passwd " u]
    if (e != "" && e != "-") {
      split(e, f, ":")
      if (f[3] != id || f[4] != g) print "MISMATCH the account " u " has the numbers " f[3] ":" f[4] ", the line " id ":" g
      if (v["uid " id] != u) print "MISMATCH the number " id " is " who(v["uid " id], "account") ", not " u
      if (v["gid " g] != u) print "MISMATCH the group number " g " is " who(v["gid " g], "group") ", not " u
      if (v["gcount " g] != "1") print "MISMATCH " v["gcount " g] " groups have the number " g
    } else {
      if (v["uid " id] != "-") print "MISMATCH the account " u " is gone but the number " id " is the account " v["uid " id]
      if (v["gid " g] != "-" && v["gid " g] != u) print "MISMATCH the group number " g " is the group " v["gid " g]
    }
  }
}
'

# read_accounts: ACCT, the answer of AWK_ACCOUNTS for the gathered facts.
read_accounts() {
  ACCT=$(printf '%s\n' "$F_ACCT" | awk -v hu="$S_HU" -v wu="$S_WU" -v huid="$S_HUID" -v hgid="$S_HGID" -v wuid="$S_WUID" -v wgid="$S_WGID" "$AWK_ACCOUNTS")
}

# judge_accounts: the account database holds the line's numbers, or, once the
# accounts are gone, none of them.
judge_accounts() {
  read_accounts
  _ja=$(printf '%s\n' "$ACCT" | awk '/^MISMATCH / { print substr($0, 10) }')
  if [ -n "$_ja" ]; then
    fail account-mismatch "the account database does not hold the line's numbers for $A_PROJECT:$NL$(cap_list "$_ja")"
    return 1
  fi
}

# judge_chain NAME CODE [strict]: every folder from / to the parent is root's,
# not writable by group or others and not a link; the path itself is a folder
# or absent, and with strict it is held to the parents' rule too.
judge_chain() {
  eval "_jc=\$F_CHAIN_$1"
  _jc_strict=${3-}
  while IFS= read -r _jcl; do
    [ -n "$_jcl" ] || continue
    set -- "$1" "$2" $_jcl
    _jcp=$4
    _jc_kind=$3
    if [ "$_jc_strict" = strict ]; then _jc_kind=dir; fi
    case $_jc_kind in
      dir)
        [ "$5" != absent ] || continue
        if [ "$#" -lt 11 ] || [ "${11}" != directory ]; then
          fail "$2" "$_jcp is not a folder (a link is refused)"
          return 1
        fi
        if [ "$5" != 0 ] || [ $((0$7 & 022)) -ne 0 ]; then
          fail "$2" "$_jcp is not root's, or its group or others may write it"
          return 1
        fi
        ;;
      self)
        [ "$5" != absent ] || continue
        if [ "$#" -lt 11 ] || [ "${11}" != directory ]; then
          fail "$2" "$_jcp is not a folder (a link is refused)"
          return 1
        fi
        ;;
    esac
  done <<EOF
$_jc
EOF
}

# judge_switches: a recording switch is a regular file or absent: a folder, a
# link or another type is refused, so that no step needs more than rm -f.
judge_switches() {
  while IFS= read -r _jw_l; do
    [ -n "$_jw_l" ] || continue
    set -- $_jw_l
    [ "$2" != absent ] || continue
    if [ "$#" -lt 8 ] || [ "$8" != regular ]; then
      case $1 in
        capture) _jw_p=$D_CAPTURE_SWITCH ;;
        *) _jw_p=$D_SWITCH ;;
      esac
      fail recordings-switch "$_jw_p is not a regular file (a folder or a link is refused)"
      return 1
    fi
  done <<EOF
$F_SWITCHES
EOF
}

# switches_left: whether a recording switch of the project is there.
switches_left() {
  case "$NL$F_SWITCHES$NL" in
    *"${NL}capture "[0-9]* | *"${NL}project "[0-9]*) return 0 ;;
  esac
  return 1
}

# workspace_left, upstream_left: whether step 7 still has the workspace to
# remove, and step 8 the upstream the word names.
workspace_left() {
  state workspace && ! cleanup_only
}
upstream_left() {
  [ -n "$W_UPSTREAM" ] && state upstream && ! cleanup_only
}

# recordings_left: whether the project's recordings folder is there and step 9
# still has it to remove or to give away. A kept folder counts again in a run
# that was stopped after step 9: the owner of the folder itself does not prove
# that chown reached every file, and a second chown changes nothing. In
# cleanup_only this removal wrote its own mark, so step 9 is over: a folder
# there now is the kept one or one made since.
recordings_left() {
  state recordings && ! cleanup_only
}

# recordings_links: LINKS, not empty when something other than a folder in the
# project's recordings folder has more than one link: chown would change the
# owner of the same file under its other name, wherever that is. Only whether
# there is one leaves find: no name, and none of its messages, which hold names.
recordings_links() {
  if [ -n "$CASE" ]; then
    cfv recordings-links ''
    LINKS=$CFV
    return 0
  fi
  place_dir "$D_REC"
  LINKS=$(find -P "$P" -xdev ! -type d -links +1 -printf x -quit 2> /dev/null)
}

# judge_links: ERR for "recordings keep": no file of the folder has a second
# link. It runs for the plan and once more right before the chown.
judge_links() {
  recordings_links || {
    fail recordings-links "the search of $D_REC for files with more than one link did not finish"
    return 1
  }
  [ -n "$LINKS" ] || return 0
  fail recordings-links "$D_REC holds a file with more than one link, and recordings keep would change the owner of that file under its other name too"
  return 1
}

# gather_desk_group: F_DESK_GROUP, the desk group's entry, or empty.
gather_desk_group() {
  if [ -n "$CASE" ]; then
    cfv desk-group "$L_DESK_GROUP:x:931:"
    F_DESK_GROUP=$CFV
    return 0
  fi
  fact_accounts group "$L_DESK_GROUP" || return 1
  F_DESK_GROUP=$FACT
}

# judge_keep: what "recordings keep" needs before anything changes.
judge_keep() {
  [ "$W_RECORDINGS" = keep ] && recordings_left || return 0
  gather_desk_group || {
    fail tools 'getent group cannot be read'
    return 1
  }
  if [ -z "$F_DESK_GROUP" ]; then
    fail desk-group "the group $L_DESK_GROUP does not exist: recordings keep gives $D_REC to it"
    return 1
  fi
  judge_links || return 1
}

# judge_removing: no other project's removal is under way, in the cleanup too.
judge_removing() {
  if [ -n "$F_REMOVING" ]; then
    fail other-removal "another removal is under way (its lead.removing is there): $(printf '%s\n' "$F_REMOVING" | awk 'NF { printf "%s%s", s, $0; s = " " }')"
    return 1
  fi
}

judge_hits() {
  judge_removing || return 1
  if [ -n "$F_PROCS" ]; then
    fail processes "processes of the two accounts run: stop them first (the order of --dry):$NL$(cap_list "$F_PROCS")"
    return 1
  fi
  if [ -n "$F_UNITS" ]; then
    fail units "units of the two accounts or of the project's exchange or mailbox are loaded, or a unit file names an account (for a unit $K_EXCHANGE_UNIT$A_PROJECT do the step exchange-off again, for a unit $K_MAIL_UNIT$A_PROJECT the step mail-off):$NL$(cap_list "$F_UNITS")"
    return 1
  fi
}

judge_runtime() {
  if [ -n "$F_RUNTIME" ]; then
    fail runtime-files "$L_INSTANCE_RUN holds files of the two accounts: run $L_DAEMON_EXE admin retire --project $A_PROJECT as root, which removes them; a reboot is the only other way:$NL$(cap_list "$F_RUNTIME")"
    return 1
  fi
}

judge_refs() {
  [ -n "$F_REFS" ] || return 0
  _jrn=''
  case "$NL$F_REFS$NL" in
    *"$NL$L_RENDER_GATE_PEERS$NL"*) _jrn=" ($L_RENDER_GATE_PEERS: $K_GATE_NOTE)" ;;
  esac
  fail references "these files name an account of $A_PROJECT; remove the entries by hand$_jrn:$NL$(cap_list "$F_REFS")"
  return 1
}

judge_foreign() {
  if [ -n "$F_PTS" ]; then
    fail foreign-files "a terminal of the two accounts is open:$NL$(cap_list "$F_PTS")"
    return 1
  fi
  if [ -n "$F_IPC" ]; then
    fail foreign-files "System V objects of the two accounts' numbers exist:$NL$(cap_list "$F_IPC")"
    return 1
  fi
  split_temp "$F_SEARCH"
  if [ -n "$T_OTHER" ]; then
    fail foreign-files "$(count_lines "$T_OTHER") files of the two accounts lie outside /tmp, /var/tmp and /dev/shm (a folder is listed once, nothing below it):$NL$(cap_list "$T_OTHER")"
    return 1
  fi
}

# judge_inputs_mount: no mount lies at or below the project's inputs folder. Step 3
# would stop at one in lead.d after other files are gone, and no search enters the
# folder. The cleanup removes there too, so it is held to this as well. A line with
# fewer than five fields names no mount point that can be judged: it counts as a hit.
judge_inputs_mount() {
  _jm=$(printf '%s\n' "$F_MOUNTS" | awk -v d="$L_SANDBOX_INPUTS/$A_PROJECT" '
    NF < 5 { short = 1 }
    $5 == d || index($5, d "/") == 1 { hit = 1 }
    END { print hit ? "hit" : short ? "short" : "none" }') || _jm=''
  case $_jm in
    none) return 0 ;;
    short)
      fail foreign-files "the mount table holds a line with fewer than five fields, so a mount at or below the project's inputs folder $L_SANDBOX_INPUTS/$A_PROJECT cannot be ruled out: look at /proc/self/mountinfo"
      return 1
      ;;
  esac
  fail foreign-files "a mount lies at or below the project's inputs folder $L_SANDBOX_INPUTS/$A_PROJECT: unmount it first"
  return 1
}

# prune_list [after]: P_LIST, the paths the search never enters. The project's
# recordings folder is one until step 9 (after: the searches after that step).
prune_list() {
  P_LIST=''
  if workspace_left; then P_LIST="$S_WS$NL"; fi
  if upstream_left; then P_LIST="$P_LIST$W_UPSTREAM$NL"; fi
  if [ "${1-}" != after ] && recordings_left; then P_LIST="$P_LIST$D_REC$NL"; fi
  _pl=$(printf '%s\n' "$S_OTHERS" | awk '$1 == "OTHER" { print $9 }')
  if [ -n "$_pl" ]; then P_LIST="$P_LIST$_pl$NL"; fi
  P_LIST="$P_LIST$L_SANDBOX_INPUTS/$A_PROJECT"
}

# --- the plan ----------------------------------------------------------------------
# A plan is a list of steps "step N NAME: do|already", each followed by its
# lines: "  run: COMMAND" (the exact command), "  file: PATH OWNER GROUP MODE"
# with the file's text as "  | LINE" lines, "  check: WHAT" and notes. DO holds
# the run, file and check lines of the do steps, "N run WORDS", "N file KIND"
# or "N check KIND", which alone the apply carries out. In cleanup_only an
# already step shows no run and no check line: its paths, names and numbers may be
# a new project's, and nothing is run or checked there.

PLAN=''
DO=''
p() { PLAN="$PLAN$1$NL"; }

# shown STATE: whether the plan shows the run and check lines of a step.
shown() { [ "$1" = do ] || ! cleanup_only; }

# prun N STATE COMMAND: a run line.
prun() {
  shown "$2" || return 0
  p "  run: $3"
  if [ "$2" = do ]; then DO="$DO$1 run $3$NL"; fi
}

# pfile N STATE KIND PATH MODE TEXT: a file line and its text.
pfile() {
  p "  file: $4 root root $5"
  if [ -n "$6" ]; then
    while IFS= read -r _pf; do
      p "  | $_pf"
    done <<EOF
${6%"$NL"}
EOF
  fi
  if [ "$2" = do ]; then DO="$DO$1 file $3$NL"; fi
}

# pcheck N STATE KIND TEXT: a check line.
pcheck() {
  shown "$2" || return 0
  p "  check: $4"
  if [ "$2" = do ]; then DO="$DO$1 check $3$NL"; fi
}

# record_text: REC_WANT, the text of the record the plan writes.
record_text() {
  REC_WANT="$K_RECORD_HEAD${NL}project $A_PROJECT${NL}line $S_LINE${NL}holder $S_HU $S_HUID $S_HGID${NL}workload $S_WU $S_WUID $S_WGID${NL}commits $W_COMMITS$NL"
  if [ -n "$W_GIVEN" ]; then REC_WANT="$REC_WANT$(printf '%s\n' "$W_GIVEN" | awk '{ print "given-up " $0 }')$NL"; fi
  REC_WANT="${REC_WANT}recordings $W_RECORDINGS$NL"
  if [ -n "$W_UPSTREAM" ]; then REC_WANT="${REC_WANT}upstream $W_UPSTREAM$NL"; fi
}

# projects_text: P_NEW, the projects file without exactly the line of the
# project; one comment line when nothing else would be left.
projects_text() {
  P_NEW=''
  [ "$S_FROM" = 'the projects file' ] || return 0
  P_NEW=$(printf '%s' "$F_projects" | awk -v want="$S_LINE" '$0 != want' && printf .) || return 1
  P_NEW=${P_NEW%.}
  if [ -z "$P_NEW" ]; then P_NEW="$K_NO_PROJECT$NL"; fi
}

# exists NAME: whether ACCT says the account NAME exists.
exists() {
  case "$NL$ACCT$NL" in
    *"${NL}EXISTS $1$NL"*) return 0 ;;
  esac
  return 1
}

# plan_states: ST_N, do or already, for each step N.
plan_states() {
  record_text
  ST_1=do
  if [ "$F_record_ST" != absent ] && [ "$F_record" = "$REC_WANT" ]; then ST_1=already; fi
  if old_mark; then ST_1=do; fi
  ST_2=already
  if state stamp; then ST_2=do; fi
  ST_3=already
  if state json || state lock || state lead.d; then ST_3=do; fi
  ST_4=already ST_5=already
  if [ "$S_FROM" = 'the projects file' ]; then ST_4=do ST_5=do; fi
  ACCOUNTS_LEFT=0
  if exists "$S_HU" || exists "$S_WU"; then ACCOUNTS_LEFT=1; fi
  ST_6=already ST_11=already
  if [ "$ACCOUNTS_LEFT" = 1 ]; then ST_6=do ST_11=do; fi
  ST_7=already
  if workspace_left; then ST_7=do; fi
  ST_8=already
  if upstream_left; then ST_8=do; fi
  ST_9=already
  if recordings_left || switches_left; then ST_9=do; fi
  ST_10=already
  if [ -n "$T_HITS" ]; then ST_10=do; fi
  GROUPS_KEPT=$(printf '%s\n' "$ACCT" | awk '/^GROUP / && $3 != "" { print "group " $2 " has the members " $3 }')
  GROUPS_LEFT=$(printf '%s\n' "$ACCT" | awk '/^GROUP / && $3 == "" { print $2 }')
  ST_12=already
  if [ "$ACCOUNTS_LEFT" = 1 ] || [ -n "$GROUPS_LEFT" ]; then ST_12=do; fi
  ST_13=do ST_14=do
  if cleanup_only; then
    ST_1=already ST_6=already ST_9=already ST_10=already
    ST_11=already ST_12=already ST_13=already
  fi
}

# plan_recordings: step 9: the two switches first, then the project's folder as
# the word says, each choice in a branch of its own.
plan_recordings() {
  p "step 9 recordings: $ST_9"
  prun 9 "$ST_9" "rm -f -- $D_CAPTURE_SWITCH $D_SWITCH"
  p "  note: $K_EXPORTS_NOTE"
  if ! state recordings; then
    p "  note: the project has no recordings folder"
    return 0
  fi
  if state capture-folder; then
    p "  note: the project's recordings folder holds a folder $K_CAPTURE_FOLDER"
  else
    p "  note: the project's recordings folder holds no folder $K_CAPTURE_FOLDER"
  fi
  case $W_RECORDINGS in
    delete) prun 9 "$ST_9" "rm -rf --one-file-system -- $D_REC" ;;
    keep)
      prun 9 "$ST_9" "chown -R -h -P root:$L_DESK_GROUP $D_REC"
      p "  note: $K_KEPT"
      ;;
  esac
}

# build_plan: PLAN, DO and DIGEST from the judged facts.
build_plan() {
  plan_states
  projects_text || return 1
  PLAN='' DO=''
  p "plan: remove the project $A_PROJECT from the dev layout"
  p "line: $S_LINE"
  p "line source: $S_FROM"
  p "holder: $S_HU $S_HUID $S_HGID"
  p "workload: $S_WU $S_WUID $S_WGID"
  p "workspace: $S_WS"
  if cleanup_only; then
    p 'word: none needed: the mark is there, only the cleanup is left'
  else
    while IFS= read -r _bp; do
      p "word: $_bp"
    done <<EOF
${F_word%"$NL"}
EOF
    p "word time: $W_TIME"
  fi
  if [ -n "$W_UPSTREAM" ]; then p "upstream: $W_UPSTREAM, $W_UPFORM"; fi
  while IFS= read -r _bp; do
    [ -z "$_bp" ] || p "search pruned: $_bp"
  done <<EOF
$P_LIST
EOF
  if [ -n "$M_SKIPPED" ]; then p "$M_SKIPPED"; fi
  if cleanup_only; then
    p 'search: none: the two accounts were deleted before the mark was written'
  else
    p "search: $(count_lines "$T_HITS") hits of the two accounts, all in /tmp, /var/tmp and /dev/shm"
    # Step 10 prints at most K_HITS of them: the digest of the whole list binds
    # the plan to every one.
    if [ -n "$T_HITS" ]; then
      _bp_sum=$(printf '%s\n' "$T_HITS" | sha256sum) || {
        fail tools 'sha256sum failed'
        return 1
      }
      p "search sha256: ${_bp_sum%% *}"
    fi
  fi
  p "step 1 record: $ST_1"
  if old_mark; then
    prun 1 "$ST_1" "rm -f -- $D_MARK"
    p "  note: this mark is of an earlier removal of $A_PROJECT: it goes before the record is written"
  fi
  pfile 1 "$ST_1" record "$D_RECORD" 0600 "$REC_WANT"
  p "step 2 stamp: $ST_2"
  prun 2 "$ST_2" "rm -f -- $D_STAMP"
  p "step 3 inputs: $ST_3"
  prun 3 "$ST_3" "rm -f -- $D_JSON $D_LOCK"
  prun 3 "$ST_3" "rm -rf --one-file-system -- $D_SRC"
  p "step 4 recheck: $ST_4"
  pcheck 4 "$ST_4" recheck-line 'no process and no unit of the two accounts, the line still in place'
  p "step 5 line: $ST_5"
  if [ "$ST_5" = do ]; then
    pfile 5 do projects "$L_LAUNCHER_PROJECTS" "0$S_PMODE" "$P_NEW"
  else
    p "  note: $L_LAUNCHER_PROJECTS holds no line of $A_PROJECT"
  fi
  p "step 6 recheck: $ST_6"
  pcheck 6 "$ST_6" recheck-gone 'no process and no unit of the two accounts; on a hit put the line back'
  p "step 7 workspace: $ST_7"
  prun 7 "$ST_7" "rm -rf --one-file-system -- $S_WS"
  if shown "$ST_7"; then p "  note: $K_UNSEEN"; fi
  if [ -n "$W_UPSTREAM" ]; then
    p "step 8 upstream: $ST_8"
    prun 8 "$ST_8" "rm -rf --one-file-system -- $W_UPSTREAM"
  else
    p "step 8 upstream: already"
    p "  note: the word names no upstream"
  fi
  plan_recordings
  p "step 10 temp: $ST_10"
  if [ -n "$T_HITS" ]; then p "$(cap_list "$T_HITS")"; fi
  pcheck 10 "$ST_10" listing 'the search lists in the temporary folders exactly the hits of the whole list'
  fact_numbers pred search
  _bp_pred=$(printf '%s\n' "$PRED" | awk '{ printf "%s%s", s, $0; s = " " }')
  for _bp in $K_TEMP_DIRS; do
    if state "temp$_bp"; then
      prun 10 "$ST_10" "find $_bp -xdev -depth $_bp_pred ! -type d -execdir rm -f -- {} ;"
      prun 10 "$ST_10" "find $_bp -xdev -depth $_bp_pred -type d -execdir rmdir -- {} ;"
    fi
  done
  p "step 11 search: $ST_11"
  pcheck 11 "$ST_11" search 'the whole search finds nothing of the two accounts'
  p "step 12 accounts: $ST_12"
  if exists "$S_HU"; then prun 12 "$ST_12" "userdel $S_HU"; fi
  if exists "$S_WU"; then prun 12 "$ST_12" "userdel $S_WU"; fi
  pcheck 12 "$ST_12" groups "groupdel of $S_HU and $S_WU where the group is left with no member and is no account's primary group"
  if cleanup_only; then
    _bp_again=$(printf '%s\n' "$ACCT" | awk '$1 == "EXISTS" { printf "%sthe account %s", s, $2; s = ", " } $1 == "GROUP" { printf "%sthe group %s", s, $2; s = ", " }')
    if [ -n "$_bp_again" ]; then p "  note: these have an old name and stay, each made since or a group that step 12 kept: $_bp_again"; fi
  elif [ -n "$GROUPS_KEPT" ]; then
    p "$(printf '%s\n' "$GROUPS_KEPT" | awk '{ print "  keep: " $0 }')"
  fi
  pcheck 12 "$ST_12" getent 'getent finds neither name nor number as an account'
  p "step 13 numbers: $ST_13"
  pcheck 13 "$ST_13" numbers "the search by $NUMS finds nothing; files without an owner or a group are noted"
  _bp_oth=$(printf '%s\n' "$S_OTHERS" | awk '$1 == "OTHER" { printf "%s%s", s, $9; s = " " }')
  if ! shown "$ST_13"; then
    :
  elif [ -n "$_bp_oth" ]; then
    p "  note: the number search never enters the other projects' workspaces ($_bp_oth) or the inputs folder $L_SANDBOX_INPUTS/$A_PROJECT: a file of the freed numbers there is not found"
  else
    p "  note: the number search never enters the inputs folder $L_SANDBOX_INPUTS/$A_PROJECT: a file of the freed numbers there is not found"
  fi
  p "step 14 mark: $ST_14"
  if [ "$F_mark_ST" = absent ] || old_mark; then pfile 14 "$ST_14" mark "$D_MARK" 0644 ''; fi
  if [ "$F_word_ST" != absent ]; then prun 14 "$ST_14" "rm -f -- $D_WORD"; fi
  prun 14 "$ST_14" "rm -f -- $D_RECORD"
  DIGEST=$(printf '%s' "$PLAN" | sha256sum) || {
    fail tools 'sha256sum failed'
    return 1
  }
  DIGEST=${DIGEST%% *}
}

print_plan() {
  printf '%s' "$PLAN"
  say "plan sha256 $DIGEST"
}

# plan_cleanup: the plan of cleanup_only. The accounts are read for one note
# alone, and the workspace, the upstream and the recordings folder for what the
# plan says of them. The checks before this one have refused as in any run: the
# host, the script, the tools, the folders, the lock, the projects file, the record
# and the mark. Of the checks of a removal, another project's removal under way and a
# mount in the project's inputs folder still refuse. No other check runs: a folder, a
# file, a process, a unit, an entry or a line of the projects file that has one of
# the old paths, names or numbers now was made since, and it neither stops the
# cleanup nor is touched.
plan_cleanup() {
  judge_removing || return 1
  gather_mounts || return 1
  judge_inputs_mount || return 1
  gather_accounts || return 1
  read_accounts
  gather_upstream_repo || {
    fail upstream-form "the folder $W_UPSTREAM cannot be read"
    return 1
  }
  judge_upstream_repo || return 1
  gather_state || return 1
  F_SWITCHES='' P_LIST='' M_SKIPPED='' T_HITS=''
  build_plan
}

# plan_all: every refusal, then the plan. Status 1 with ERR on a refusal. Its
# three parts are apart because run_body closes the lock's descriptor for the
# programs of the third.
plan_all() {
  plan_front || return 1
  take_lock || return 1
  plan_rest
}

# plan_front: the checks of the host, and of the folders that are locked and read.
plan_front() {
  gather_env || return 1
  judge_env || return 1
  # The folders of this script, under --run and in a case of the self-test: who
  # may write in one of them may put another script in its place.
  if [ "$RUN_MODE" = run ] || [ -n "$CASE" ]; then
    gather_chain script "$HERE" || {
      fail script-owner 'the folders of this script cannot be read'
      return 1
    }
    judge_chain script script-owner strict || return 1
  fi
  # The folders that hold the word, the record, the mark and the projects
  # file, before any file in them is read.
  gather_chain inputs "$L_SANDBOX_INPUTS/$A_PROJECT" || {
    fail inputs-parent "the folders of $L_SANDBOX_INPUTS/$A_PROJECT cannot be read"
    return 1
  }
  judge_chain inputs inputs-parent strict || return 1
  gather_chain launcher "${L_LAUNCHER_PROJECTS%/*}" || {
    fail inputs-parent "the folders of ${L_LAUNCHER_PROJECTS%/*} cannot be read"
    return 1
  }
  judge_chain launcher inputs-parent strict || return 1
}

# take_lock: the exclusive lock on the sandbox inputs folder, on descriptor 9.
# It is one lock for every project, because no two removals may run at once.
take_lock() {
  if [ -n "$CASE" ]; then
    cfv lock free
    F_LOCK=$CFV
  else
    place_dir "$L_SANDBOX_INPUTS"
    if [ ! -d "$P" ] || [ ! -r "$P" ]; then
      fail inputs-parent "$L_SANDBOX_INPUTS is no folder that can be opened: each run locks it"
      return 1
    fi
    exec 9< "$P"
    _tl_rc=0
    flock -n 9 || _tl_rc=$?
    case $_tl_rc in
      0) F_LOCK=free ;;
      1) F_LOCK=taken ;;
      *)
        fail tools "flock of $L_SANDBOX_INPUTS failed (exit $_tl_rc)"
        return 1
        ;;
    esac
  fi
  if [ "$F_LOCK" != free ]; then
    fail busy "another run of this kit or another program holds the lock on $L_SANDBOX_INPUTS: wait until it has ended; root finds the holder with lslocks"
    return 1
  fi
}

# plan_rest: every other check, then the plan.
plan_rest() {
  gather_files || return 1
  judge_projects || return 1
  judge_mark || return 1
  judge_word || return 1
  if cleanup_only; then
    plan_cleanup
    return
  fi
  judge_relations || return 1
  judge_upstream_name || return 1
  gather_accounts || return 1
  judge_accounts || return 1
  gather_chain ws "$S_WS" || {
    fail workspace-parent "the folders of $S_WS cannot be read"
    return 1
  }
  judge_chain ws workspace-parent || return 1
  if [ -n "$W_UPSTREAM" ]; then
    gather_chain up "$W_UPSTREAM" || {
      fail upstream-parent "the folders of $W_UPSTREAM cannot be read"
      return 1
    }
    judge_chain up upstream-parent || return 1
  fi
  gather_upstream_repo || {
    fail upstream-form "the folder $W_UPSTREAM cannot be read"
    return 1
  }
  judge_upstream_repo || return 1
  gather_chain recordings "$D_REC" || {
    fail recordings-parent "the folders of $D_REC cannot be read"
    return 1
  }
  judge_chain recordings recordings-parent || return 1
  judge_started || return 1
  gather_chain switches "${D_CAPTURE_SWITCH%/*}" || {
    fail recordings-switch "the folders of $D_CAPTURE_SWITCH cannot be read"
    return 1
  }
  judge_chain switches recordings-switch strict || return 1
  gather_switches || {
    fail recordings-switch "the recording switches of $A_PROJECT cannot be read"
    return 1
  }
  judge_switches || return 1
  gather_state || return 1
  judge_keep || return 1
  gather_procs || return 1
  gather_units || return 1
  judge_hits || return 1
  gather_runtime || return 1
  judge_runtime || return 1
  gather_refs || return 1
  judge_refs || return 1
  gather_ipc || return 1
  prune_list
  gather_mounts || return 1
  judge_inputs_mount || return 1
  mount_plan || return 1
  gather_search || return 1
  judge_foreign || return 1
  build_plan
}

# --- the apply ---------------------------------------------------------------------

APPLIED=''

apply_failed() {
  say "failed step $1: nothing after it was applied; applied before it:${APPLIED:- nothing}"
  say "The same command plans the rest: run $ME --run --project $A_PROJECT again, read the plan and confirm its digest."
  exit 1
}

# stopped N TEXT: a recheck or a search found something: the run ends.
stopped() {
  say "stopped at step $1: $2"
  say "applied before it:${APPLIED:- nothing}"
  exit 1
}

# write_new FILE UMASK TEXT: a new file beside FILE holds TEXT, made with the
# mode UMASK leaves; then it is renamed over FILE.
write_new() {
  place "$1"
  _wn=$P
  _wt=${_wn%/*}/.${_wn##*/}.remove-kit-new
  rm -f -- "$_wt" || return 1
  (
    umask "$2"
    set -C
    printf '%s' "$3" > "$_wt"
  ) || return 1
  mv -f -T -- "$_wt" "$_wn" || return 1
}

# write_projects: the projects file of the plan, P_NEW, after checking that the
# file is still the one planned and that old minus new is exactly the line (or
# the line with the comment of an empty file in its place).
write_projects() {
  place "$L_LAUNCHER_PROJECTS"
  _wp=$P
  read_text "$_wp" || return 1
  if [ "$TXT" != "$F_projects" ]; then
    say "$L_LAUNCHER_PROJECTS changed since the plan was made"
    return 1
  fi
  _wp_ok=$(printf '%s' "$P_NEW" | awk -v want="$S_LINE" -v none="$K_NO_PROJECT" 'NR == FNR { o[++n] = $0; next } { m[++k] = $0 }
    END {
      j = 1; d = 0; ok = 1
      for (i = 1; i <= n; i++) { if (o[i] == want && !d) { d = 1; continue }; if (j > k || m[j] != o[i]) { ok = 0; break }; j++ }
      if (!d || j != k + 1) ok = 0
      if (!ok && n == 1 && o[1] == want && k == 1 && m[1] == none) ok = 1
      print ok ? "ok" : "differs"
    }' "$_wp" -) || return 1
  if [ "$_wp_ok" != ok ]; then
    say "the new projects file would not be the old one without exactly the line of $A_PROJECT"
    return 1
  fi
  _wp_um=$(printf '%04o' $((0777 & ~0$S_PMODE)))
  _wp_t=${_wp%/*}/.${_wp##*/}.remove-kit-new
  rm -f -- "$_wp_t" || return 1
  (
    umask "$_wp_um"
    set -C
    printf '%s' "$P_NEW" > "$_wp_t"
  ) || return 1
  fact_numbers stat "${L_LAUNCHER_PROJECTS%/*}/.${L_LAUNCHER_PROJECTS##*/}.remove-kit-new" || return 1
  set -- $FACT
  if [ "$1 $2 $3" != "$S_POWN" ]; then
    say "the new projects file does not have the old one's owner and mode"
    rm -f -- "$_wp_t"
    return 1
  fi
  mv -f -T -- "$_wp_t" "$_wp"
}

recheck() {
  gather_procs || return 1
  gather_units || return 1
  RECHECK=''
  if [ -n "$F_PROCS" ]; then RECHECK="processes:$NL$(cap_list "$F_PROCS")"; fi
  if [ -n "$F_UNITS" ]; then RECHECK="${RECHECK}${RECHECK:+$NL}units:$NL$(cap_list "$F_UNITS")"; fi
}

# rm_tree PATH: rm -rf --one-file-system of PATH as root, its error output
# discarded: no name from below PATH reaches the output.
rm_tree() {
  case $1 in
    "$S_WS") _rt='the workspace' ;;
    "$W_UPSTREAM") _rt='the upstream' ;;
    "$D_REC") _rt='the recordings folder' ;;
    *) _rt=$1 ;;
  esac
  if [ "$1" = "$S_WS" ] || [ "$1" = "$W_UPSTREAM" ]; then
    _rt_o=$(fact_root "$1" 2>&1) || :
  fi
  place "$1"
  _rt_rc=0
  _rt_o=$(rm -rf --one-file-system -- "$P" 2>&1) || _rt_rc=$?
  if [ "$_rt_rc" != 0 ]; then
    say "$_rt could not be removed whole (rm exit $_rt_rc)"
    return 1
  fi
}

# do_run WORDS: one run line of the plan, through the closed list of its forms.
do_run() {
  set -- $1
  case $1 in
    rm)
      shift
      if [ "$1" = -f ] && [ "$2" = -- ]; then
        shift 2
        _dr=''
        for _drp; do
          place "$_drp"
          _dr="$_dr$P$NL"
        done
        _dr_ifs=$IFS
        IFS=$NL
        set -- ${_dr%"$NL"}
        IFS=$_dr_ifs
        rm -f -- "$@"
      elif [ "$#" = 4 ] && [ "$1" = -rf ] && [ "$2" = --one-file-system ] && [ "$3" = -- ]; then
        rm_tree "$4"
      else
        return 1
      fi
      ;;
    find)
      shift
      place_dir "$1"
      shift
      find "$P" "$@"
      ;;
    chown)
      # Step 9 on the word "recordings keep": this one form, on the project's
      # recordings folder alone.
      [ "$*" = "chown -R -h -P root:$L_DESK_GROUP $D_REC" ] || return 1
      judge_links || {
        say "${ERR#* }"
        return 1
      }
      _dr_rc=0
      fact_chown "$5" "$6" || _dr_rc=$?
      if [ "$_dr_rc" != 0 ]; then
        say "the recordings folder could not be given to root whole (chown exit $_dr_rc)"
        return 1
      fi
      ;;
    userdel)
      [ "$#" = 2 ] || return 1
      fact_accounts userdel "$2"
      ;;
    *) return 1 ;;
  esac
}

# do_file KIND: one file line of the plan.
do_file() {
  case $1 in
    record) write_new "$D_RECORD" 077 "$REC_WANT" ;;
    projects) write_projects ;;
    mark) write_new "$D_MARK" 022 '' ;;
    *) return 1 ;;
  esac
}

# do_check KIND: one check line of the plan.
do_check() {
  case $1 in
    recheck-line)
      recheck || return 1
      if [ -n "$RECHECK" ]; then
        stopped 4 "the line of $A_PROJECT is still in $L_LAUNCHER_PROJECTS; stop these first:$NL$RECHECK"
      fi
      ;;
    recheck-gone)
      recheck || return 1
      if [ -n "$RECHECK" ]; then
        stopped 6 "the line of $A_PROJECT is gone from $L_LAUNCHER_PROJECTS: put it back as it was before you stop these:$NL  $S_LINE$NL$RECHECK"
      fi
      ;;
    listing)
      _dc_t=$T_HITS
      search_each search || return 1
      split_temp "$S_HITS"
      if [ "$T_HITS" != "$_dc_t" ]; then
        stopped 10 "the temporary folders no longer hold exactly the hits of the plan: nothing was removed there; plan again"
      fi
      ;;
    search)
      prune_list after
      search_each search || return 1
      if [ -n "$S_HITS" ]; then
        stopped 11 "the search still finds $(count_lines "$S_HITS") files of the two accounts:$NL$(cap_list "$S_HITS")"
      fi
      ;;
    groups)
      for _dc in "$S_HU" "$S_WU"; do
        fact_accounts group "$_dc" || return 1
        [ -n "$FACT" ] || continue
        _dc_g=$FACT
        _dc_m=${_dc_g##*:}
        if [ -n "$_dc_m" ]; then
          say "kept: the group $_dc has the members $_dc_m"
          continue
        fi
        _dc_gid=${_dc_g#*:}
        _dc_gid=${_dc_gid#*:}
        _dc_gid=${_dc_gid%%:*}
        fact_accounts list || return 1
        _dc_p=$(printf '%s\n' "$FACT" | awk -F: -v g="$_dc_gid" '$4 == g { print $1; exit }')
        if [ -n "$_dc_p" ]; then
          say "kept: the group $_dc is the primary group of the account $_dc_p"
          continue
        fi
        fact_accounts groupdel "$_dc" || return 1
      done
      ;;
    getent)
      for _dc in "$S_HU" "$S_WU" "$S_HUID" "$S_WUID"; do
        fact_accounts passwd "$_dc" || return 1
        if [ -n "$FACT" ]; then
          say "getent still finds $_dc as an account"
          return 1
        fi
      done
      ;;
    numbers)
      prune_list after
      search_each search || return 1
      if [ -n "$S_HITS" ]; then
        stopped 13 "the search by the numbers $NUMS finds $(count_lines "$S_HITS") files:$NL$(cap_list "$S_HITS")"
      fi
      search_each nouser || return 1
      say "note: $(count_lines "$S_HITS") files without an owner or a group"
      if [ -n "$S_HITS" ]; then cap_list "$S_HITS"; fi
      ;;
    *) return 1 ;;
  esac
}

# apply_plan: the lines of DO, step by step.
apply_plan() {
  for _ap in 1 2 3 4 5 6 7 8 9 10 11 12 13 14; do
    _ap_lines=$(printf '%s' "$DO" | awk -v n="$_ap" '$1 == n { print substr($0, length($1) + 2) }')
    if [ -n "$_ap_lines" ]; then
      _ap_ifs=$IFS
      IFS=$NL
      set -- $_ap_lines
      IFS=$_ap_ifs
      for _ap_l; do
        case $_ap_l in
          'run '*) do_run "${_ap_l#run }" || apply_failed "$_ap" ;;
          'file '*) do_file "${_ap_l#file }" || apply_failed "$_ap" ;;
          'check '*) do_check "${_ap_l#check }" || apply_failed "$_ap" ;;
          *) apply_failed "$_ap" ;;
        esac
      done
      APPLIED="$APPLIED $_ap"
      say "applied step $_ap"
    fi
    if [ "$A_STOP" = "$_ap" ]; then
      say "stopped after step $_ap (--stop-after): the same command plans the rest"
      exit 1
    fi
  done
  say "removed: $A_PROJECT"
  say "$K_STAYS"
  say "$K_AGE_RULE"
}

# run_body: the plan of the host (or of the sample) and its apply, under the lock.
# "9<&-" closes the lock's descriptor for every program that run_locked starts, so
# that no program holds the lock longer than the kit. The shell itself keeps the
# descriptor until the group ends: it saves it to restore it, under a number that
# no program inherits.
run_body() {
  plan_front || refuse_err
  take_lock || refuse_err
  { run_locked; } 9<&-
}

run_locked() {
  plan_rest || refuse_err
  print_plan
  if [ -z "$A_CONFIRM" ]; then
    say "nothing changed: to apply this plan, run again with --confirm $DIGEST"
    exit 3
  fi
  if [ "$A_CONFIRM" != "$DIGEST" ]; then
    refuse plan-changed 'the plan changed since you read it: nothing changed; read the plan above and confirm its digest'
  fi
  apply_plan
}

# --- --dry -------------------------------------------------------------------------

who_of() {
  WHO=''
  while read -r _wo_a _wo_b; do
    if [ "$_wo_a" = "$1" ]; then WHO=$_wo_b; fi
  done <<EOF
$K_WHO
EOF
}

dry_step() {
  who_of "$1"
  say "step $1 ($WHO): $2"
}

# dry_cmd COMMAND: prints one command of a step. Nothing here runs it.
dry_cmd() { say "    $1"; }

# dry_off UNIT: the six commands that take a socket unit, its service and their
# files away. exchange-off and mail-off differ in the unit's name alone.
dry_off() {
  dry_cmd "systemctl stop $1.socket"
  dry_cmd "systemctl disable $1.socket"
  dry_cmd "systemctl stop '$1@*.service'"
  dry_cmd "rm -f -- $K_EXCHANGE_UNITS/$1.socket $K_EXCHANGE_UNITS/$1@.service"
  dry_cmd "systemctl daemon-reload"
  dry_cmd "systemctl is-active $1.socket"
}

do_dry() {
  _n=$A_PROJECT
  _d=$L_SANDBOX_INPUTS/$_n
  say "$ME --dry: the removal of the project $_n, in this order. Each step names who types it. A root, lead step is a root step that the lead types on the scratch machine only, each logged. No agent types a step of the owner's, but the lead may type the word file of a throwaway project that never held a login (qualification/devlaunch/README.md, What the lead may type on the scratch machine)."
  dry_step commit "before the last stop, the owner sends the lead of the project a message from the desk: commit your work. Only the owner sends it, and only once the desk takes messages. What is not committed after that is given up, and nobody looks at the workspace."
  dry_step stop 'stop the lead and every coordinator of the project.'
  dry_step end-login "the agent kit's end-login and remove-login, for a lead that holds a login of the owner's account."
  dry_step collect 'with the lead stopped, one last ataniq-intake fetch --remote through the exchange.'
  dry_step compare "ataniq-intake branches: compare the lead's ref in the exchange mirror with the hash the lead last showed, and show the owner."
  dry_step word "type the word file $_d/lead.remove, root's, mode 0600, one link, at most $K_WORD_HOURS hours before the apply, and before any root step below, in exactly this form:"
  say "    project $_n"
  say '    login ended'
  say '    commits collected'
  say '    recordings delete'
  say "  or commits given-up with one line given-up REFNAME for each ref given up, recordings keep to keep the recordings, and a line upstream /ABSOLUTE/PATH to remove the upstream too."
  dry_step exchange-off "the agent kit's step exchange-off, after the last fetch and the word, and before every other root step: a socket that is still on starts a process as the workload account at each connection. Type every command, also when an earlier one says that the unit is not loaded or that its file does not exist. The last must not print active. The commands:"
  dry_off "$K_EXCHANGE_UNIT$_n"
  dry_step mail-off "the agent kit's step mail-off, right after exchange-off and for the same reason: a mail socket that is still on starts a process as the workload account at each connection. Type every command, also for a project that never had the mail units. The last must not print active. The commands:"
  dry_off "$K_MAIL_UNIT$_n"
  dry_step retire "$L_LIB/$L_DAEMON_EXE admin retire --project $_n"
  say "  It must print $_n: retired N, then $_n: removed no, and exit 0. On a line $_n: left M (CODES) between them, type it again."
  dry_step plan "$ME --run --project $_n"
  dry_step apply 'the same with --confirm DIGEST'
  dry_step tell-daemon "$L_LIB/$L_DAEMON_EXE admin retire --project $_n"
  say "  The same command once more, after the apply: the daemon reads the mark of the removal, and the last line must be $_n: removed yes."
  say "The plan of --run, in this order; each step is do or already from what the host holds:"
  say "  1 record: write $_d/lead.removing (root, 0600): the line, the four numbers, the two names, the word's choices; an old $_d/lead.removed of an earlier removal is removed first"
  say "  2 stamp: remove $_d/lead.provisioned"
  say "  3 inputs: remove $_d/lead.json, lead.lock and lead.d"
  say "  4 recheck: no process and no unit of the two accounts, the line still in place"
  say "  5 line: $L_LAUNCHER_PROJECTS without the line of $_n"
  say "  6 recheck: again; on a hit put the line back"
  say "  7 workspace: rm -rf --one-file-system -- WORKSPACE"
  say "  8 upstream: the same, when the word names it"
  say "  9 recordings: remove the switches $L_RECORDING_SWITCH/$K_CAPTURE_SWITCH/$_n and $L_RECORDING_SWITCH/$_n, then $L_RECORDINGS/$_n whole; on the word recordings keep, that folder is given to root and the group $L_DESK_GROUP instead. $K_KEPT Exports of the project's captures in $K_EXPORTS stay"
  say "  10 temp: the files of the two accounts in /tmp, /var/tmp and /dev/shm"
  say "  11 search: the whole search again"
  say "  12 accounts: userdel of each account, groupdel of a group left with no member"
  say "  13 numbers: the search by the four numbers again"
  say "  14 mark: $_d/lead.removed (root, 0644); then the word and the record are removed"
  say "$K_UNSEEN"
  say "$K_STAYS"
  say "$K_AGE_RULE"
  say 'dry: nothing was read, written or started'
}

# --- --self-test -------------------------------------------------------------------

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

# st_case_body ARGS: the answer of one case: its refusal line, or its plan.
st_case_body() {
  if ! parse_opts 'project confirm' "$@"; then
    printf 'refused: %s\n' "$ERR"
    return 0
  fi
  cfv uid ''
  _scb_u=$CFV
  if [ -n "$_scb_u" ]; then
    cfv mode selftest
    if ! judge_user "$CFV" "$_scb_u"; then
      printf 'refused: %s\n' "$ERR"
      return 0
    fi
  fi
  cfv sample-root ''
  if [ -n "$CFV" ] && ! judge_root_path "$CFV"; then
    printf 'refused: %s\n' "$ERR"
    return 0
  fi
  cfv path-var ''
  if [ -n "$CFV" ] && ! judge_path_var "$CFV"; then
    printf 'refused: %s\n' "$ERR"
    return 0
  fi
  if ! plan_all; then
    printf 'refused: %s\n' "$ERR"
    return 0
  fi
  if [ -n "$A_CONFIRM" ] && [ "$A_CONFIRM" != "$DIGEST" ]; then
    printf 'refused: plan-changed the plan changed since you read it\n'
    return 0
  fi
  print_plan
}

# st_case DIR: one case: its plan is its golden plan, or its refusal is its
# expected, byte for byte.
st_case() {
  CASE=${1%/}
  _sc=${CASE##*/}
  cfv args "--project${NL}alpha"
  _ifs=$IFS
  IFS=$NL
  set -- $CFV
  IFS=$_ifs
  # A line '' of the args file is an empty argument.
  _sc_n=$#
  while [ "$_sc_n" -gt 0 ]; do
    _sc_a=$1
    shift
    [ "$_sc_a" != "''" ] || _sc_a=''
    set -- "$@" "$_sc_a"
    _sc_n=$((_sc_n - 1))
  done
  _sc_got=$(st_case_body "$@")
  if [ -f "$CASE/plan" ]; then
    read_text "$CASE/plan"
    if [ "$_sc_got$NL" = "$TXT" ]; then
      st_ok "case $_sc: the plan is the golden"
    else
      st_bad "case $_sc: the plan differs from cases/$_sc/plan; it is:"
      printf '%s\n' "$_sc_got" | awk '{ print "| " $0 }'
    fi
    if [ -f "$CASE/find" ]; then st_find "$_sc"; fi
  elif [ -f "$CASE/expected" ]; then
    read_text "$CASE/expected"
    _sc_first=${_sc_got%%"$NL"*}
    if [ "$_sc_got$NL" = "$TXT" ]; then
      st_ok "case $_sc: $_sc_first"
    else
      st_bad "case $_sc: the answer differs from cases/$_sc/expected; it is:"
      printf '%s\n' "$_sc_got" | awk '{ print "| " $0 }'
    fi
  else
    st_bad "case $_sc: no plan and no expected"
  fi
  CASE=''
}

# st_find CASE: the find words of each searched mount of the case are its
# golden find, one word a line, a line "--" between two mounts.
st_find() {
  _sf=$(
    parse_opts 'project confirm' --project alpha
    plan_all
    _sf_cur='' _sf_nest=''
    while IFS= read -r _sf_l; do
      case $_sf_l in
        'search '*)
          if [ -n "$_sf_cur" ]; then
            search_words "$_sf_cur" "$_sf_nest"
            printf '%s\n--\n' "$WORDS"
          fi
          _sf_cur=${_sf_l#search } _sf_nest=''
          ;;
        'nest '*) _sf_nest="$_sf_nest${_sf_l#nest }$NL" ;;
      esac
    done <<EOF
$M_PLAN
EOF
    if [ -n "$_sf_cur" ]; then
      search_words "$_sf_cur" "$_sf_nest"
      printf '%s\n' "$WORDS"
    fi
  )
  read_text "$CASE/find"
  if [ "$_sf$NL" = "$TXT" ]; then
    st_ok "case $1: the find words are the golden"
  else
    st_bad "case $1: the find words differ from cases/$1/find; they are:"
    printf '%s\n' "$_sf" | awk '{ print "| " $0 }'
  fi
}

# st_filter: the raw records of filter/raw, through the filter of the search,
# are filter/expected.
st_filter() {
  _sfr=$({
    cat -- "$ST/filter/raw"
    printf 'rc 0\000'
  } | tr -c '\000 -~' '?' | tr '\000' '\n' | awk -v rootp='' -v sample=0 -v rec="$L_RECORDINGS" "$AWK_HITS")
  read_text "$ST/filter/expected"
  if [ "$_sfr$NL" = "$TXT" ]; then
    st_ok 'filter: odd bytes are ?, a newline in a name starts no record, a recording is its folder'
  else
    st_bad 'filter: the lines differ from filter/expected; they are:'
    printf '%s\n' "$_sfr" | awk '{ print "| " $0 }'
  fi
}

# st_cap: the cap of cap/hits is cap/expected.
st_cap() {
  read_text "$ST/cap/hits"
  _scp=$(cap_list "${TXT%"$NL"}")
  read_text "$ST/cap/expected"
  if [ "$_scp$NL" = "$TXT" ]; then st_ok "cap: $K_HITS lines and the count"; else st_bad 'cap: the list differs from cap/expected'; fi
}

st_tables() {
  _stm=$(printf '%s\n' "$L_MARKERS" | awk 'NF == 2 { n++ } END { print n + 0 }')
  if [ "$_stm" = 9 ]; then st_ok 'markers: nine rows'; else st_bad "markers: $_stm rows, want 9"; fi
  _stw=$(printf '%s\n' "$K_WHO" | awk 'NF { printf "%s ", $1 }')
  if [ "$_stw" = 'commit stop end-login collect compare word exchange-off mail-off retire plan apply tell-daemon ' ]; then
    st_ok 'the order of a removal: twelve steps'
  else
    st_bad "the order of a removal is $_stw"
  fi
}

self_test() {
  st_tables
  st_filter
  st_cap
  set +f
  set -- "$ST"/cases/*/
  set -f
  for _std; do
    [ -d "$_std" ] || continue
    st_case "$_std"
  done
  if [ "$ST_FAIL" -ne 0 ]; then
    say "$ME self-test: $ST_FAIL of $ST_N checks failed"
    exit 1
  fi
  say "self-test: $ST_N checks passed"
}

# --- --self-test tree ----------------------------------------------------------------

# mkd MODE PATH...: each folder below ROOT, made with MODE.
mkd() {
  _mkm=$1
  shift
  for _mk; do
    place "$_mk"
    mkdir -m "$_mkm" -- "$P" || refuse sample "cannot make $_mk"
  done
}

# put MODE PATH TEXT: a file below ROOT with TEXT, made with MODE (0644, 0600 or
# 0444) by the umask, never by chmod.
put() {
  place "$2"
  case $1 in
    0644) _pu=022 ;;
    0600) _pu=077 ;;
    0444) _pu=0333 ;;
  esac
  (
    umask "$_pu"
    set -C
    printf '%s' "$3" > "$P"
  ) || refuse sample "cannot write $2"
}

tree_main() {
  set_sample "$1"
  my_uid
  _tr=$(stat -c %u -- "$ROOT") || refuse sample 'ROOT cannot be read'
  if [ "$_tr" != "$UID_NOW" ]; then refuse sample "ROOT is not a folder of the caller's"; fi
  _tr=$(ls -A -- "$ROOT") || refuse sample 'ROOT cannot be listed'
  [ -z "$_tr" ] || refuse sample 'ROOT is not empty'
  read_text "$ST/sample/projects" || refuse sample 'the sample projects file cannot be read'
  _tr_projects=$TXT
  _tr_ws=/srv/devlaunch-sample/alpha
  _tr_tree=$_tr_ws/state/leads/lead/tree
  put 0644 "/$K_SAMPLE_MARK" "a sample of $ME --self-test tree$NL"
  mkd 0755 /etc /etc/ataniq-devlaunch /etc/ataniq-devlaunch/launcher "$L_SANDBOX_INPUTS" "$L_SANDBOX_INPUTS/alpha" "$L_SANDBOX_INPUTS/alpha/lead.d" "$L_SANDBOX_INPUTS/beta"
  put 0644 "$L_LAUNCHER_PROJECTS" "$_tr_projects"
  put 0644 "$L_SANDBOX_INPUTS/alpha/lead.json" "{}$NL"
  put 0644 "$L_SANDBOX_INPUTS/alpha/lead.lock" ''
  put 0644 "$L_SANDBOX_INPUTS/alpha/lead.provisioned" ''
  put 0644 "$L_SANDBOX_INPUTS/alpha/lead.d/managed-settings.json" "{}$NL"
  put 0600 "$L_SANDBOX_INPUTS/alpha/lead.remove" "project alpha${NL}login ended${NL}commits collected${NL}recordings delete${NL}upstream /srv/devlaunch-sample/upstream/alpha.git$NL"
  put 0644 "$L_SANDBOX_INPUTS/beta/lead.json" "{}$NL"
  put 0644 "$L_SANDBOX_INPUTS/beta/lead.provisioned" ''
  put 0644 "$L_RENDER_GATE_PEERS" "unit=ataniq-m2-*-workload.service user=ataniq-dev-w02$NL"
  put 0644 /etc/passwd "root:x:0:0::/root:/bin/sh${NL}ataniq-dev-h01:x:911:911::/:/usr/sbin/nologin${NL}ataniq-dev-w01:x:921:921::/:/usr/sbin/nologin${NL}ataniq-dev-h02:x:912:912::/:/usr/sbin/nologin${NL}ataniq-dev-w02:x:922:922::/:/usr/sbin/nologin$NL"
  put 0644 /etc/group "root:x:0:${NL}ataniq-dev-h01:x:911:${NL}ataniq-dev-w01:x:921:${NL}ataniq-dev-h02:x:912:${NL}ataniq-dev-w02:x:922:${NL}$L_DESK_GROUP:x:931:$NL"
  mkd 0755 /srv /srv/devlaunch-sample
  mkd 0700 "$_tr_ws" "$_tr_ws/state" "$_tr_ws/state/mirrors" "$_tr_ws/state/leads" "$_tr_ws/state/leads/lead"
  mkd 0755 "$_tr_tree" "$_tr_tree/.git" "$_tr_tree/.git/objects" "$_tr_tree/.git/objects/pack" "$_tr_tree/.git/objects/pack/sealed" "$_tr_tree/.git/objects/info"
  put 0644 "$_tr_ws/state/o921_921_work" "uncommitted work$NL"
  put 0444 "$_tr_tree/o921_921_readme" "read-only$NL"
  put 0444 "$_tr_tree/.git/objects/pack/o921_921_object" "an object$NL"
  put 0444 "$_tr_tree/.git/objects/pack/o921_921_index" "an index$NL"
  put 0444 "$_tr_tree/.git/objects/pack/sealed/o921_921_sealed" "sealed$NL"
  put 0444 "$_tr_tree/.git/objects/info/o921_921_packs" "packs$NL"
  # The read-only subtree: its folders lose their write bits once they hold
  # their files, as a checkout's object store does. Root removes it on a host;
  # in a sample fact_root makes it writable again first.
  for _tr_ro in "$_tr_tree/.git/objects/pack/sealed" "$_tr_tree/.git/objects/info" "$_tr_tree/.git/objects/pack" "$_tr_tree/.git/objects" "$_tr_tree/.git" "$_tr_tree"; do
    place "$_tr_ro"
    chmod 0555 -- "$P" || refuse sample "cannot make $_tr_ro read-only"
  done
  mkd 0700 /srv/devlaunch-sample/beta
  put 0644 /srv/devlaunch-sample/beta/o922_922_own "beta's$NL"
  put 0644 /srv/devlaunch-sample/beta/o921_921_stray "a number of alpha's in beta's workspace$NL"
  # The upstream is a bare repository: HEAD, objects and refs in it, and one
  # file of the accounts below it.
  mkd 0755 /srv/devlaunch-sample/upstream /srv/devlaunch-sample/upstream/alpha.git /srv/devlaunch-sample/upstream/alpha.git/objects /srv/devlaunch-sample/upstream/alpha.git/refs
  put 0644 /srv/devlaunch-sample/upstream/alpha.git/HEAD "ref: refs/heads/main$NL"
  put 0644 /srv/devlaunch-sample/upstream/alpha.git/objects/o921_921_pack "a pack$NL"
  mkd 0755 /tmp /tmp/o911_911_dir /var /var/tmp /var/lib /dev /dev/shm /dev/pts
  put 0644 /tmp/o921_921_note "a note$NL"
  put 0644 /tmp/o911_911_dir/o911_911_inner "inner$NL"
  put 0644 /tmp/root-file "root's$NL"
  put 0644 "/tmp/o921_921_split${NL}root-file" "a name with a newline$NL"
  put 0644 /var/tmp/o921_921_cache "cache$NL"
  put 0644 /var/lib/orphan_old "an old file of no account$NL"
  put 0644 /dev/shm/o911_911_shm "shm$NL"
  # The recordings of both projects, with made-up bytes, their switches and the
  # age rule they share.
  mkd 0755 "$L_RECORDINGS" "$L_RECORDING_SWITCH" "$L_RECORDING_SWITCH/$K_CAPTURE_SWITCH" /etc/tmpfiles.d
  put 0644 /etc/tmpfiles.d/ataniq-devlaunch-recordings.conf "e $L_RECORDINGS/* - - - m:30d$NL"
  for _tr_rec in alpha:911 beta:912; do
    _tr_rn=${_tr_rec#*:}
    _tr_rec=${_tr_rec%:*}
    mkd 2750 "$L_RECORDINGS/$_tr_rec"
    put 0644 "$L_RECORDINGS/$_tr_rec/o${_tr_rn}_931_period-start" "sample$NL"
    put 0600 "$L_RECORDINGS/$_tr_rec/o${_tr_rn}_931_20000101T000000.000Z.seg" "sample bytes of $_tr_rec$NL"
    mkd 0700 "$L_RECORDINGS/$_tr_rec/$K_CAPTURE_FOLDER" "$L_RECORDINGS/$_tr_rec/$K_CAPTURE_FOLDER/0123456789abcdef0123456789abcdef"
    put 0600 "$L_RECORDINGS/$_tr_rec/$K_CAPTURE_FOLDER/0123456789abcdef0123456789abcdef/o${_tr_rn}_${_tr_rn}_0001.txt" "sample screen of $_tr_rec$NL"
    put 0644 "$L_RECORDING_SWITCH/$_tr_rec" "7d$NL"
    put 0644 "$L_RECORDING_SWITCH/$K_CAPTURE_SWITCH/$_tr_rec" ''
  done
  put 0644 /dev/pts/0 ''
  mkd 0755 /run "$L_INSTANCE_RUN" "$L_INSTANCE_RUN/0123456789abcdef" /run/systemd /run/systemd/system
  put 0644 "$L_INSTANCE_RUN/0123456789abcdef/state" "the daemon's$NL"
  put 0644 /run/systemd/system/ataniq-dev-daemon.service "[Service]${NL}User=ataniqd-dev$NL"
  mkd 0755 /proc /proc/self /proc/1 /proc/4242 /proc/sysvipc
  put 0644 /proc/self/mountinfo "21 1 0:21 / / rw,relatime shared:1 - ext4 /dev/sample-root rw${NL}22 21 0:22 / /proc rw,nosuid shared:2 - proc proc rw${NL}23 21 0:23 / /sys rw,nosuid shared:3 - sysfs sysfs rw${NL}24 21 0:24 / /dev/shm rw,nosuid shared:4 - tmpfs tmpfs rw${NL}25 21 0:25 / /dev/pts rw,nosuid shared:5 - devpts devpts rw,mode=620${NL}26 21 0:26 / /run rw,nosuid shared:6 - tmpfs tmpfs rw${NL}27 21 0:27 / /tmp rw,nosuid shared:7 - tmpfs tmpfs rw${NL}28 21 0:28 / /mnt/share rw,relatime shared:8 - nfs4 sample-server:/share rw$NL"
  put 0644 /proc/1/status "Name:	init${NL}Uid:	0	0	0	0${NL}Gid:	0	0	0	0${NL}Groups:	$NL"
  put 0644 /proc/4242/status "Name:	lead${NL}Uid:	922	922	922	922${NL}Gid:	922	922	922	922${NL}Groups:	922 $NL"
  put 0644 /proc/sysvipc/msg "       key      msqid perms      cbytes       qnum lspid lrpid   uid   gid  cuid  cgid      stime      rtime      ctime$NL"
  put 0644 /proc/sysvipc/sem "       key      semid perms      nsems   uid   gid  cuid  cgid      otime      ctime$NL"
  put 0644 /proc/sysvipc/shm "       key      shmid perms                  size  cpid  lpid nattch   uid   gid  cuid  cgid      atime      dtime      ctime                   rss                  swap$NL"
  mkd 0755 /sys /mnt /mnt/share
  put 0644 /mnt/share/o921_921_remote "on a network mount$NL"
  mkd 0755 /facts /tools
  put 0644 /facts/units "ataniq-m2-0123456789abcdef0123456789abcdef-workload.service ataniq-dev-w02$NL"
  put 0644 /facts/now "1700000000$NL"
  put 0644 /facts/files "$L_SANDBOX_INPUTS/alpha/lead.remove 0 0 600 1 1699999940$NL$L_SANDBOX_INPUTS/alpha/lead.provisioned - - - - 1699980000$NL$L_RECORDINGS/alpha - - - - 1699990000$NL"
  for _tt in $TOOLS_HOST; do
    place "/tools/$_tt"
    cp -- "$ST/tools/$_tt" "$P" || refuse sample "cannot copy the stand-in $_tt"
  done
  put 0644 /tools/calls ''
  say "tree: the sample is below $ROOT"
}

# --- --self-test run and apply --------------------------------------------------------

st_run_main() {
  [ $# -ge 1 ] || usage
  set_sample "$1"
  shift
  if [ -L "$ROOT/$K_SAMPLE_MARK" ] || [ ! -f "$ROOT/$K_SAMPLE_MARK" ]; then
    refuse sample "ROOT holds no file $K_SAMPLE_MARK: --self-test tree makes a sample"
  fi
  if [ ! -d "$ROOT/tools" ] || [ -L "$ROOT/tools" ]; then
    refuse sample 'ROOT has no tools folder: --self-test tree writes the stand-ins'
  fi
  parse_opts 'project confirm stop-after' "$@" || refuse_err
  run_body
}

# st_left: the checks of --self-test apply on what is left.
st_left() {
  read_text "$ST/golden/projects.after"
  _sl_want=$TXT
  read_text "$ROOT$L_LAUNCHER_PROJECTS"
  if [ "$TXT" = "$_sl_want" ]; then st_ok "apply: the projects file is beta's line alone"; else st_bad 'apply: the projects file is not golden/projects.after'; fi
  _sl=$(awk -F: '$1 ~ /^ataniq-dev-[hw]01$/ || $3 == 911 || $3 == 921 { print $1 }' "$ROOT/etc/passwd" "$ROOT/etc/group")
  if [ -z "$_sl" ]; then st_ok 'apply: the sample accounts and groups are gone'; else st_bad "apply: left in the database: $_sl"; fi
  S_HUID=911 S_HGID=911 S_WUID=921 S_WGID=921 S_WS=/srv/devlaunch-sample/alpha W_UPSTREAM=''
  S_OTHERS='OTHER beta ataniq-dev-h02 912 912 ataniq-dev-w02 922 922 /srv/devlaunch-sample/beta'
  NUMS='911 911 921 921'
  P_LIST="$L_SANDBOX_INPUTS/alpha$NL/srv/devlaunch-sample/beta"
  F_MOUNTS=$(cat -- "$ROOT/proc/self/mountinfo")
  if mount_plan && search_each search; then :; else S_HITS='the search failed'; fi
  if [ -z "$S_HITS" ]; then st_ok 'apply: no file of the sample accounts is left'; else st_bad "apply: left: $S_HITS"; fi
  _sl=$(stat -c '%s %F' -- "$ROOT$L_SANDBOX_INPUTS/alpha/lead.removed") || _sl=''
  if [ "$_sl" = '0 regular empty file' ]; then st_ok 'apply: the mark is an empty file'; else st_bad "apply: the mark is $_sl"; fi
  if [ ! -e "$ROOT$L_SANDBOX_INPUTS/alpha/lead.removing" ] && [ ! -e "$ROOT$L_SANDBOX_INPUTS/alpha/lead.remove" ]; then
    st_ok 'apply: the record and the word are gone'
  else
    st_bad 'apply: the record or the word is left'
  fi
  _sl=''
  for _slp in "$L_RECORDINGS/alpha" "$L_RECORDING_SWITCH/alpha" "$L_RECORDING_SWITCH/$K_CAPTURE_SWITCH/alpha"; do
    if present "$_slp"; then _sl="$_sl $_slp"; fi
  done
  for _slp in "$L_RECORDINGS/beta" "$L_RECORDING_SWITCH/beta" "$L_RECORDING_SWITCH/$K_CAPTURE_SWITCH/beta"; do
    if ! present "$_slp"; then _sl="$_sl no:$_slp"; fi
  done
  if [ -z "$_sl" ]; then st_ok "apply: alpha's recordings and switches are gone, beta's stay"; else st_bad "apply: the recordings:$_sl"; fi
}

st_apply_main() {
  tree_main "$1"
  _sa_r=$ROOT
  _sa_rc=0
  _sa_out=$( (st_run_main "$_sa_r" --project alpha) 2>&1) || _sa_rc=$?
  printf '%s\n' "$_sa_out"
  if [ "$_sa_rc" = 3 ]; then st_ok 'apply: run without --confirm exits 3'; else st_bad "apply: run without --confirm exited $_sa_rc"; fi
  _sa_d=$(printf '%s\n' "$_sa_out" | awk '/^plan sha256 [0-9a-f]+$/ { print $3 }')
  _sa_rc=0
  _sa_out=$( (st_run_main "$_sa_r" --project alpha --confirm "$_sa_d") 2>&1) || _sa_rc=$?
  printf '%s\n' "$_sa_out"
  if [ "$_sa_rc" = 0 ]; then st_ok 'apply: run with the digest exits 0'; else st_bad "apply: run with the digest exited $_sa_rc"; fi
  A_PROJECT=alpha
  st_left
  if [ "$ST_FAIL" -ne 0 ]; then
    say "$ME self-test apply: $ST_FAIL of $ST_N checks failed"
    exit 1
  fi
  say "self-test apply: $ST_N checks passed"
}

# --- main --------------------------------------------------------------------------

case $0 in
  */*) _dir=${0%/*} ;;
  *) _dir=. ;;
esac

case ${1-} in
  --run)
    PATH=/usr/sbin:/usr/bin:/sbin:/bin
    export PATH
    RUN_MODE=run
    my_uid
    judge_user run "$UID_NOW" || refuse_err
    shift
    parse_opts 'project confirm' "$@" || refuse_err
    HERE=$(cd -P -- "$_dir" && pwd -P) || refuse usage 'cannot find the folder of this script'
    # TYPED is the folder as it was typed: another text than HERE has a link in it.
    TYPED=$(cd -L -- "$_dir" && pwd -L) || refuse usage 'cannot find the folder of this script'
    run_body
    ;;
  --dry)
    my_uid
    judge_user dry "$UID_NOW" || refuse_err
    shift
    parse_opts project "$@" || refuse_err
    do_dry
    ;;
  --self-test)
    my_uid
    judge_user selftest "$UID_NOW" || refuse_err
    shift
    HERE=$(cd -P -- "$_dir" && pwd -P) || refuse usage 'cannot find the folder of this script'
    ST=$HERE/remove-kit-self-test
    case $# in
      0) self_test ;;
      *)
        case $1 in
          tree)
            [ $# -eq 2 ] || usage
            tree_main "$2"
            ;;
          run)
            shift
            st_run_main "$@"
            ;;
          apply)
            [ $# -eq 2 ] || usage
            st_apply_main "$2"
            ;;
          *) usage ;;
        esac
        ;;
    esac
    ;;
  *) usage ;;
esac
