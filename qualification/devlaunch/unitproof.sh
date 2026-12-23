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
#   pty-relay (N2 §3.5): bytes cross the master and the slave both ways
#   pty-hangup (N7 2.7): the inside gets a hangup when the holder closes the master
# Observations (printed as "observe NAME VALUE", never a failure): the
# system manager, kernel and tool versions, the sysctls that matter, the dev
# probe's hash, the drop-in paths, what the manager does for a failed
# condition and a second start, the modes of the descriptors, and whether
# OpenFile= delivers a file (N7 5.3's fallback).
#
# Output: the first line is "unitproof: run RUNID"; then "step", "observe"
# and "case" lines; the last is "unitproof: ok, N cases", "unitproof: failed, F
# of N cases" or, when nothing failed but the design does not hold, "unitproof:
# design point false, D of N cases". The run fails unless each planned case
# reported exactly once. The report and one evidence file per case go to
# the results folder (--results DIR, a new folder, default
# /root/devlaunch-unitproof/RUNID, kept). Nothing there is secret: the nonces
# and the handoff's 32 bytes are test bytes, and the 32 bytes are written
# nowhere. Everything else (units, folders, sockets) is stopped and removed on
# exit and on a hangup, interrupt or terminate.
#
# Exit status: 0 every planned case reported and passed; 1 a case failed or
# did not report (after the clean-up); 2 usage, or refused before any unit or
# file was made (refused: CODE DETAIL); 3 every planned case reported, none
# failed, and a design point is false. POSIX sh only.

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
PLANNED='condition-accepted condition-failed-no-exec late-job-condition go-file-removed-running second-start-while-loaded bindsto-active-holder bindsto-stopping-holder bindsto-gone-holder bindsto-holder-ends-workload ptrace-floor handoff-socket-stdin pty-workload-stdio gate-connect-opath gate-peer gate-hook-group gate-eof pty-ctty-given-up pty-relay pty-hangup'
# The waits and lives, in seconds. A wait checks first, then polls with
# sleep 1 up to its bound; a timeout is the case's fail.
WAIT_MAX=20 LIFE=60 BLOCK_SECONDS=10 HOLDER_LIFE=8 GATE_WAIT=90 CLOSE_WAIT=60
LATE_MAX=$((BLOCK_SECONDS + WAIT_MAX)) HOLDER_END_MAX=$((HOLDER_LIFE + WAIT_MAX))
SHOWPROPS=LoadState,ActiveState,SubState,Result,ConditionResult,InvocationID,Transient,FragmentPath,SourcePath,DropInPaths,MainPID,ControlGroup
# The values of a run. --dry and --self-test print the names in capitals.
DRY=1 RUNID=RUNID RUN=RUN LOG=/dev/null
HG=HOLDER-GROUP WG=WORKLOAD-GROUP WUID=WORKLOAD-UID WGID=WORKLOAD-GID
KEPT='' KEEP_UNIT='' RSETUP='' HF='' WF='' SF='' AF='' IN='' TR='' MF='' CONNECT_V='' NONCE=NONCE PYTHON3=PYTHON3-PATH PYVERSION=PYTHON-VERSION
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

MODE='' HU='' WU='' RESULTS='' RESULTS_WANT='' TREE=''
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


# --- the helper program ---
# A shell cannot hand a descriptor over a socket, read a peer's credentials,
# open a pseudo-terminal or issue TIOCNOTTY and TIOCSCTTY, so --run writes this
# one constant program to RUN/up.py and runs it with the interpreter in
# isolated mode (-I -S). It imports seven modules, calls only the functions of
# os the DONE lists, never runs a program but through os.execv of an argv it
# was given, and writes only "KEY VALUE" fact lines to the file it is given
# (the read act apart, whose bytes go to its standard output). Its acts:
# version, read (root's one way to read a file of a folder an account can
# write), open (the launcher's part), handoff (the launcher's part), holder
# (the holder's part), starter (the workload's main process) and agent (the
# inside). The wire constants are literal lines the tests compare with Go.
UP_PY='
import os
import sys
import socket
import select
import fcntl
import termios
import signal

READY = b"\x01\x01"
HANDOFF_SIZE = 33
GATE_ADMIT = b"\x06"
SLAVE_MODE = 0o620
SOCK_MODE = 0o660
SO_PEERPIDFD = 77
LIFE = 60
ACCEPT_WAIT = 60
REPORT_WAIT = 30
EOF_WAIT = 10
READ_MAX = 1048576


def slurp(path):
    fd = os.open(path, os.O_RDONLY)
    data = b""
    try:
        while True:
            chunk = os.read(fd, 65536)
            if not chunk:
                break
            data += chunk
    finally:
        os.close(fd)
    return data.decode("latin-1")


def append(path, raw):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o644)
    try:
        os.write(fd, raw)
    finally:
        os.close(fd)


def note(path, text):
    append(path, (text + "\n").encode("latin-1"))


def procstat(pid):
    raw = slurp("/proc/" + pid + "/stat")
    rest = raw[raw.rindex(")") + 2:].split()
    return "session=" + rest[3] + " ttynr=" + rest[4] + " tpgid=" + rest[5]


def flags_of(fd):
    for line in slurp("/proc/self/fdinfo/" + str(fd)).split("\n"):
        if line.startswith("flags:"):
            return line.split()[1]
    return "unknown"


def link_of(fd):
    return os.readlink("/proc/self/fd/" + str(fd))


def pause(seconds):
    select.select([], [], [], seconds)


def act_read(args):
    # read PATH UID: root reads a file of a folder an account can write. PATH is
    # first opened as a path only, without following a link (O_PATH, O_NOFOLLOW):
    # nothing is opened for reading yet, so a pipe cannot hold the run and a
    # device is not armed. It must then be a regular file owned by UID (a hard
    # link of another owner refused). Only that inode is opened for reading,
    # through its descriptor, without blocking and without taking a terminal,
    # and checked once more. Exit 0 with its bytes on standard output; 3 and
    # nothing when PATH does not exist; 1 and nothing for anything else (a
    # link, a pipe, a device, a socket, a folder, another owner, more than
    # READ_MAX bytes, an error).
    want = int(args[1])
    try:
        pfd = os.open(args[0], os.O_PATH | os.O_NOFOLLOW)
    except FileNotFoundError:
        sys.exit(3)
    except OSError:
        sys.exit(1)
    data = b""
    try:
        st = os.fstat(pfd)
        if (st.st_mode & 0o170000) != 0o100000 or st.st_uid != want:
            sys.exit(1)
        fd = os.open("/proc/self/fd/" + str(pfd), os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY)
        try:
            again = os.fstat(fd)
            if (again.st_mode & 0o170000) != 0o100000 or (again.st_dev, again.st_ino) != (st.st_dev, st.st_ino):
                sys.exit(1)
            while len(data) <= READ_MAX:
                chunk = os.read(fd, 65536)
                if not chunk:
                    break
                data += chunk
        finally:
            os.close(fd)
    except OSError:
        sys.exit(1)
    finally:
        os.close(pfd)
    if len(data) > READ_MAX:
        sys.exit(1)
    while data:
        data = data[os.write(1, data):]


def act_version(args):
    sys.stdout.write(".".join(str(n) for n in sys.version_info[:3]) + "\n")
    if sys.version_info < (3, 9):
        sys.exit(2)


def act_open(args):
    # open RUN WUID WGID -- SH COPY ARGS...: the launcher makes the pseudo-terminal
    # and the pair, hands them down as descriptors 3 (the holder end), 4 (the
    # slave), 5 (the launcher end) and 6 (the master), and runs the step.
    wuid = int(args[1])
    wgid = int(args[2])
    cmd = args[4:]
    master, slave = os.openpty()
    os.fchown(slave, wuid, wgid)
    os.fchmod(slave, SLAVE_MODE)
    master_dup = os.dup(master)
    os.set_blocking(master_dup, False)
    slave_dup = os.dup(slave)
    launcher_end, holder_end = socket.socketpair(socket.AF_UNIX, socket.SOCK_SEQPACKET)
    sources = [holder_end.fileno(), slave_dup, launcher_end.fileno(), master_dup]
    high = [fcntl.fcntl(fd, fcntl.F_DUPFD, 100) for fd in sources]
    for i in range(4):
        os.dup2(high[i], 3 + i)
    for name in os.listdir("/proc/self/fd"):
        fd = int(name)
        if fd > 6:
            try:
                os.close(fd)
            except OSError:
                pass
    os.execv(cmd[0], cmd)


def act_handoff(args):
    # handoff FACTS: descriptors 5 (the launcher end) and 6 (the master) are
    # inherited. One ready message in, then the handoff with the master as the
    # one right.
    facts = args[0]
    end = socket.socket(fileno=5)
    end.settimeout(10)
    try:
        data = end.recv(16)
    except OSError:
        data = None
    if data == READY:
        note(facts, "ready ok")
    elif not data:
        note(facts, "ready none")
    else:
        note(facts, "ready wrong")
    if data == READY:
        socket.send_fds(end, [b"\x01" + os.urandom(32)], [6])
        note(facts, "sent yes")
    else:
        note(facts, "sent no")
    end.close()
    os.close(6)


def pump(master, want, rounds, transcript):
    # Reads the master into the transcript, raw, until a line holding WANT or
    # ROUNDS tenths of a second; returns what it read, without carriage returns.
    seen = ""
    for _ in range(rounds):
        ready, _w, _x = select.select([master], [], [], 0.1)
        if not ready:
            continue
        try:
            data = os.read(master, 4096)
        except OSError:
            break
        if not data:
            break
        append(transcript, data)
        seen += data.decode("latin-1").replace("\r", "")
        if want and want in seen:
            for _ in range(5):
                more, _w, _x = select.select([master], [], [], 0.1)
                if not more:
                    break
                try:
                    data = os.read(master, 4096)
                except OSError:
                    break
                append(transcript, data)
            break
    return seen


def gate(run, nonce, facts):
    # The gate, as the holder serves it: bind, listen, accept one connection,
    # read its peer, admit, read the report, release, wait for end of file.
    path = run + "/hook/start.sock"
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(path)
    os.chmod(path, SOCK_MODE)
    srv.listen(1)
    st = os.stat(path)
    note(facts, "listen " + str(st.st_dev) + ":" + str(st.st_ino))
    note(facts, "sock " + format(st.st_mode & 0o7777, "o") + " " + str(st.st_uid) + " " + str(st.st_gid))
    srv.settimeout(ACCEPT_WAIT)
    try:
        conn, _addr = srv.accept()
    except OSError:
        note(facts, "accept none")
        raise
    note(facts, "accept yes")
    conn.settimeout(REPORT_WAIT)
    cred = conn.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12)
    pid = int.from_bytes(cred[0:4], sys.byteorder)
    uid = int.from_bytes(cred[4:8], sys.byteorder)
    gid = int.from_bytes(cred[8:12], sys.byteorder)
    try:
        raw = conn.getsockopt(socket.SOL_SOCKET, SO_PEERPIDFD, 4)
        os.close(int.from_bytes(raw[0:4], sys.byteorder))
        pidfd = "yes"
    except OSError:
        pidfd = "no"
    cgroups = []
    for tid in sorted(os.listdir("/proc/" + str(pid) + "/task")):
        line = slurp("/proc/" + str(pid) + "/task/" + tid + "/cgroup").strip().replace("\n", " ")
        cgroups.append("peer-cgroup " + tid + " " + line)
    for line in cgroups:
        note(facts, line)
    note(facts, "peer-pidfd " + pidfd)
    note(facts, "peer uid=" + str(uid) + " gid=" + str(gid) + " pid=" + str(pid))
    conn.sendall(GATE_ADMIT)
    line = b""
    try:
        while not line.endswith(b"\n") and len(line) < 256:
            chunk = conn.recv(1)
            if not chunk:
                break
            line += chunk
    except OSError:
        pass
    if not line:
        note(facts, "report none")
    elif line == ("report " + nonce + "\n").encode("latin-1"):
        note(facts, "report ok")
    else:
        note(facts, "report wrong")
    conn.sendall(("release " + nonce + "\n").encode("latin-1"))
    conn.shutdown(socket.SHUT_WR)
    conn.settimeout(EOF_WAIT)
    try:
        more = conn.recv(16)
        note(facts, "gate-eof " + ("yes" if more == b"" else "noise"))
    except OSError:
        note(facts, "gate-eof no")
    conn.close()
    srv.close()


def act_holder(args):
    # holder RUN NONCE FACTS TRANSCRIPT: the holder account, with the pair as
    # its standard input.
    run, nonce, facts, transcript = args
    step = "start"
    master = -1
    try:
        note(facts, "uid " + str(os.getuid()))
        note(facts, "gid " + str(os.getgid()))
        note(facts, "stdin " + link_of(0))
        note(facts, "stdin-flags " + flags_of(0))
        note(facts, "stat " + procstat("self"))
        pair = socket.socket(fileno=os.dup(0))
        step = "ready"
        pair.send(READY)
        step = "handoff"
        pair.settimeout(10)
        msg, fds, _flags, _addr = socket.recv_fds(pair, 64, 4)
        if fds:
            master = fds[0]
        kind = "no"
        if master >= 0 and link_of(master) in ("/dev/ptmx", "/dev/pts/ptmx"):
            kind = "yes"
        version = str(msg[0]) if msg else "none"
        if len(msg) != HANDOFF_SIZE:
            note(facts, "handoff-size-differs " + str(len(msg)))
        flags = flags_of(master) if master >= 0 else "none"
        note(facts, "handoff bytes=" + str(len(msg)) + " version=" + version + " fds=" + str(len(fds)) + " master=" + kind + " flags=" + flags)
        os.dup2(os.open("/dev/null", os.O_RDONLY), 0)
        pair.close()
        step = "gate"
        gate(run, nonce, facts)
        step = "relay"
        pump(master, "unitproof:w ready", 200, transcript)
        os.write(master, ("unitproof:h in-" + nonce + "\n").encode("latin-1"))
        pump(master, "unitproof:w got ", 200, transcript)
    except Exception as err:
        note(facts, "failed " + step + " " + type(err).__name__)
        if master >= 0:
            pump(master, "", 20, transcript)
    for _ in range(60):
        try:
            os.stat(run + "/signal/close-now")
            break
        except OSError:
            pause(1.0)
    if master >= 0:
        os.close(master)
    note(facts, "master-closed")
    pause(LIFE)


def act_starter(args):
    # starter FACTS -- CHAIN...: the workload account, its descriptors 0 to 2
    # the slave. It gives up a controlling terminal it has, then runs the chain
    # in a new session.
    facts = args[0]
    chain = args[2:]
    note(facts, "uid " + str(os.getuid()))
    note(facts, "gid " + str(os.getgid()))
    note(facts, "groups " + " ".join(str(g) for g in os.getgroups()))
    for fd in (0, 1, 2):
        tty = os.isatty(fd)
        name = os.ttyname(fd) if tty else "none"
        note(facts, "stdio " + str(fd) + " tty=" + ("yes" if tty else "no") + " name=" + name + " flags=" + flags_of(fd))
    note(facts, "stat " + procstat("self"))
    ctty = False
    try:
        fd = os.open("/dev/tty", os.O_RDONLY | os.O_NOCTTY)
        os.close(fd)
        ctty = True
    except OSError:
        pass
    note(facts, "ctty-at-start " + ("yes" if ctty else "no"))
    if ctty:
        old = signal.signal(signal.SIGHUP, signal.SIG_IGN)
        try:
            fcntl.ioctl(0, termios.TIOCNOTTY)
            note(facts, "gave-up yes")
        except OSError:
            note(facts, "gave-up failed")
        signal.signal(signal.SIGHUP, old)
    else:
        note(facts, "gave-up none")
    pid = os.fork()
    if pid == 0:
        os.setsid()
        os.execv(chain[0], chain)
        os._exit(127)
    _pid, status = os.waitpid(pid, 0)
    note(facts, "chain-exit " + str(os.waitstatus_to_exitcode(status)))
    pause(LIFE)


def act_agent(args):
    # agent M NONCE TEXT: inside the sandbox, with the workload ids. It takes the
    # terminal as the probe does (a new session, then TIOCSCTTY with argument 0),
    # records what it sees, and becomes the shell of TEXT.
    folder, _nonce, text = args
    out = folder + "/agent"
    try:
        os.setsid()
    except OSError:
        pid = os.fork()
        if pid != 0:
            _pid, status = os.waitpid(pid, 0)
            os._exit(os.waitstatus_to_exitcode(status))
        os.setsid()
        note(out, "setsid forked")
    try:
        fcntl.ioctl(0, termios.TIOCSCTTY, 0)
        note(out, "sctty ok")
    except OSError as err:
        note(out, "sctty " + str(err.errno))
    note(out, "stat " + procstat("self"))
    os.execv("/bin/sh", ["sh", "-c", text])


ACTS = {
    "version": act_version,
    "read": act_read,
    "open": act_open,
    "handoff": act_handoff,
    "holder": act_holder,
    "starter": act_starter,
    "agent": act_agent,
}
if len(sys.argv) < 2 or sys.argv[1] not in ACTS:
    sys.exit(2)
ACTS[sys.argv[1]](sys.argv[2:])
'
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
  [ -n "$_gl" ] && [ "$(printf '%s\n' "$_gl" | cut -d: -f3)" = "$_wg" ] || { say "$_wn no-group"; return 0; }
  case ",$(printf '%s\n' "$_gl" | cut -d: -f4)," in *",$_hn,"*) say "$_hn in-workload-group"; return 0 ;; esac
  say ok
}

# judge_units RC TEXT: the exit status of systemctl list-units for a prefix and
# the lines it printed: ok when it succeeded and listed none, loaded when it
# listed one, unreachable when it did not succeed (no answer is not "none").
judge_units() {
  case $1 in 0) ;; *) say unreachable; return 0 ;; esac
  case $2 in *[![:space:]]*) say loaded ;; *) say ok ;; esac
}

# judge_tally PLANNED REPORTED: REPORTED is words NAME:VERDICT. Prints the
# run's last line; status 0 only when each planned case passed, reported exactly
# once, and nothing else reported; status 3 when the only cases that did not
# pass reported false, a design point that does not hold; else status 1.
judge_tally() {
  [ -n "$1" ] || { say "unitproof: failed, no planned cases"; return 1; }
  _n=0 _f=0 _d=0
  for _c in $1; do
    _n=$((_n + 1)) _k=0 _v=''
    for _r in $2; do
      if [ "${_r%%:*}" = "$_c" ]; then _k=$((_k + 1)) _v=${_r#*:}; fi
    done
    case $_k:$_v in 1:pass) ;; 1:false) _d=$((_d + 1)) ;; *) _f=$((_f + 1)) ;; esac
  done
  for _r in $2; do
    case " $1 " in *" ${_r%%:*} "*) ;; *) _f=$((_f + 1)) ;; esac
  done
  case $_f:$_d in
    0:0) say "unitproof: ok, $_n cases"; return 0 ;;
    0:*) say "unitproof: design point false, $_d of $_n cases"; return 3 ;;
    *:0) say "unitproof: failed, $_f of $_n cases" ;;
    *) say "unitproof: failed, $_f of $_n cases; design point false, $_d" ;;
  esac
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

# ttynr_of N: the tty_nr field of /proc/PID/stat for /dev/pts/N, as the kernel
# writes it (new_encode_dev): the pts folder's device is 136:N with a minor of
# up to 2^20, written as (minor & 0xff) | (major << 8) | ((minor & ~0xff) << 12).
ttynr_of() { printf '%s' $((136 * 256 + $1 % 256 + $1 / 256 * 1048576)); }
# pts_of_ttynr T: the pts number of a tty_nr (the same encoding), none for 0,
# other for a terminal that is not a pts.
pts_of_ttynr() {
  case $1 in '' | *[!0-9]*) say other; return 0 ;; esac
  [ "$1" -gt 0 ] || { say none; return 0; }
  _mj=$(($1 / 256 % 4096)) _mn=$(($1 % 256 + $1 / 1048576 * 256))
  if [ "$_mj" -eq 136 ]; then say "$_mn"; else say other; fi
}

# --- the readings: pure functions over the text of a show or a jobs list ---

# field KEY: the value of KEY= in the text SHOW.
field() { printf '%s\n' "$SHOW" | sed -n "s/^$1=//p" | head -n 1; }
# Missing evidence never passes: a judgment that compares a reading first
# requires it present and well formed, and fails with facts-missing otherwise
# (an empty reading would pass a "not equal" test).
# is_num V: decimal digits. is_word V: lower-case letters and hyphens.
is_num() { case $1 in '' | *[!0-9]*) return 1 ;; esac; }
is_word() { case $1 in '' | *[!a-z-]*) return 1 ;; esac; }
# is_ns KIND V: V is KIND:[digits], a namespace's name in /proc/PID/ns.
is_ns() {
  case $2 in "$1":\[*\]) ;; *) return 1 ;; esac
  _nd=${2#*\[}
  is_num "${_nd%\]}"
}
# has_key KEY: the text SHOW has a line KEY=, whatever its value.
has_key() { printf '%s\n' "$SHOW" | grep -q "^$1="; }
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
  [ -n "$_gl" ] && [ -n "$_ga" ] || { say no; return 0; }
  case $_gl:$_ga in not-found:* | *:inactive | *:failed) say yes ;; *) say no ;; esac
}
# judge_show UNIT: the show of a unit that started: loaded, active,
# transient, with no fragment or source of its own (a transient unit's own
# file is allowed) and its go-file condition met. pass DETAIL or fail REASON.
judge_show() {
  _t=$(field Transient) _fp=$(field FragmentPath) _sp=$(field SourcePath) _cr=$(field ConditionResult) _lo=$(field LoadState) _as=$(field ActiveState)
  [ -n "$_lo" ] && [ -n "$_as" ] || { say "fail facts-missing"; return 0; }
  [ "$_lo" = loaded ] || { say "fail load-state-$_lo"; return 0; }
  [ "$_as" = active ] || { say "fail not-active-$_as"; return 0; }
  { has_key FragmentPath && has_key SourcePath && [ -n "$_t" ] && [ -n "$_cr" ]; } || { say "fail facts-missing"; return 0; }
  [ "$_t" = yes ] || { say "fail not-transient"; return 0; }
  case $_fp in '' | */transient/"$1") ;; *) say "fail fragment-path"; return 0 ;; esac
  [ -z "$_sp" ] || { say "fail source-path"; return 0; }
  [ "$_cr" = yes ] || { say "fail condition-result-$_cr"; return 0; }
  say "pass transient"
}
# judge_accepted UNIT START_RC MARKS: condition-accepted.
judge_accepted() {
  is_num "$2" && is_num "$3" || { say "fail facts-missing"; return 0; }
  [ "$2" = 0 ] || { say "fail refused"; return 0; }
  [ "$3" = 1 ] || { say "fail marks-$3"; return 0; }
  judge_show "$1"
}
# judge_not_run START_RC MARKS ACTIVESTATE: a unit whose condition was not met
# ran nothing and is not active.
judge_not_run() {
  is_num "$1" && is_num "$2" && is_word "$3" || { say "fail facts-missing"; return 0; }
  [ "$1" = 0 ] || { say "fail refused"; return 0; }
  [ "$2" = 0 ] || { say "fail ran-$2"; return 0; }
  [ "$3" != active ] || { say "fail active"; return 0; }
  say "pass not-run"
}
# judge_survives MARKS: the show in SHOW is of a unit whose go-file went away
# while it ran: still loaded and active, run once.
judge_survives() {
  [ -n "$(field LoadState)" ] && [ -n "$(field ActiveState)" ] && is_num "$1" || { say "fail facts-missing"; return 0; }
  [ "$(field LoadState)" = loaded ] || { say "fail not-loaded"; return 0; }
  [ "$(field ActiveState)" = active ] || { say "fail not-active"; return 0; }
  [ "$1" = 1 ] || { say "fail marks-$1"; return 0; }
  say "pass survived"
}
# judge_second START_RC MARKS: a second start of a loaded name is refused and
# runs nothing.
judge_second() {
  is_num "$1" && is_num "$2" || { say "fail facts-missing"; return 0; }
  [ "$1" != 0 ] || { say "fail accepted"; return 0; }
  [ "$2" = 1 ] || { say "fail marks-$2"; return 0; }
  say "pass refused"
}
# judge_bound_active WORKLOAD_STATE HOLDER_MARKS: a workload bound to an
# active holder is active and the holder ran once.
judge_bound_active() {
  is_word "$1" && is_num "$2" || { say "fail facts-missing"; return 0; }
  [ "$1" = active ] || { say "fail workload-$1"; return 0; }
  [ "$2" = 1 ] || { say "fail holder-marks-$2"; return 0; }
  say "pass bound-active"
}
# judge_bound_not_run HOLDER_MARKS WORKLOAD_MARKS WORKLOAD_STATE HOLDER_STATE:
# a workload bound to a stopping or gone holder never runs, and the holder
# never runs twice.
judge_bound_not_run() {
  is_num "$1" && is_num "$2" && is_word "$3" && is_word "$4" || { say "fail facts-missing"; return 0; }
  [ "$1" = 1 ] || { say "fail holder-marks-$1"; return 0; }
  [ "$2" = 0 ] || { say "fail workload-ran-$2"; return 0; }
  [ "$3" != active ] || { say "fail workload-active"; return 0; }
  [ "$4" != active ] || { say "fail holder-active"; return 0; }
  say "pass bound-not-run"
}
# judge_holder_end WAS_ACTIVE NOW_STATE HOLDER_MARKS WORKLOAD_MARKS: the
# workload was active, stopped with its holder, and each ran once.
judge_holder_end() {
  case $1 in yes | no) ;; *) say "fail facts-missing"; return 0 ;; esac
  is_word "$2" && is_num "$3" && is_num "$4" || { say "fail facts-missing"; return 0; }
  [ "$1" = yes ] || { say "fail workload-never-active"; return 0; }
  [ "$2" != active ] || { say "fail workload-survived"; return 0; }
  [ "$3" = 1 ] && [ "$4" = 1 ] || { say "fail ran-twice"; return 0; }
  say "pass holder-ended-workload"
}
# judge_ptrace ROOT_VALUE FACTS: root's value of the Yama floor is 2 or 3, the
# holder-account unit read the same, and its open of a sibling's memory was
# refused.
judge_ptrace() {
  [ -n "$1" ] || { say "fail facts-missing"; return 0; }
  case $1 in
    2 | 3) ;;
    *[!0-9]*) say "fail unreadable"; return 0 ;;
    *) say "fail floor-$1"; return 0 ;;
  esac
  [ -n "$2" ] || { say "fail facts-missing"; return 0; }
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


# --- the facts of the rehearsal, and what is judged of them ---
# A facts text is lines "KEY VALUE". HF is the holder's, WF the starter's, AF
# the inside's, SF the step's and MF the main run's; TR is the transcript.

# fv TEXT KEY: the value of the first line of KEY.
fv() { printf '%s\n' "$1" | awk -v k="$2" '$1 == k { sub(/^[^ ]+ ?/, ""); print; exit }'; }
# fline TEXT KEY SUB: the rest of the first line "KEY SUB ...".
fline() { printf '%s\n' "$1" | awk -v k="$2" -v s="$3" '$1 == k && $2 == s { sub(/^[^ ]+ [^ ]+ ?/, ""); print; exit }'; }
# tok LINE KEY: the value of the word KEY=VALUE of LINE.
tok() {
  for _tw in $1; do
    case $_tw in "$2="*) printf '%s' "${_tw#*=}"; return 0 ;; esac
  done
}
# swapl TEXT PREFIX LINE: TEXT with each line that starts with PREFIX replaced
# by LINE (dropped when LINE is empty).
swapl() { printf '%s\n' "$1" | awk -v p="$2" -v l="$3" 'index($0, p) == 1 { if (l != "") print l; next } { print }'; }
# fdinfo_flags TEXT: the flags of a /proc/PID/fdinfo text; nonblock_of FLAGS:
# yes when the octal flags have O_NONBLOCK.
fdinfo_flags() { printf '%s\n' "$1" | awk '$1 == "flags:" { print $2; exit }'; }
nonblock_of() {
  case $1 in '' | *[!0-7]*) say unknown; return 0 ;; esac # the holder wrote it: octal digits only (an empty word was never read), never arithmetic on other bytes
  if [ $((0$1 & 04000)) -ne 0 ]; then say yes; else say no; fi
}
# fd_mode_holder, fd_mode_workload: the modes of the descriptors, from HF, WF.
fd_mode_holder() {
  _fs=$(fv "$HF" stdin-flags) _fh=$(tok "$(fv "$HF" handoff)" flags)
  say "holder-stdin=$_fs nonblock=$(nonblock_of "$_fs") master=$_fh nonblock=$(nonblock_of "$_fh")"
}
fd_mode_workload() {
  say "workload 0=$(tok "$(fline "$WF" stdio 0)" flags) 1=$(tok "$(fline "$WF" stdio 1)" flags) 2=$(tok "$(fline "$WF" stdio 2)" flags)"
}

# judge_handoff HOLDER_STATE: the holder's start call was accepted, it is
# active, its standard input is a socket that carried one ready message and a
# handoff of 33 bytes with one descriptor, which is the master.
judge_handoff() {
  { [ -n "$HF" ] && [ -n "$SF" ] && is_num "$(fv "$SF" hp-start)" && is_word "$1"; } || { say "fail facts-missing"; return 0; }
  [ "$(fv "$SF" hp-start)" = 0 ] && [ "$1" = active ] || { say "fail not-started"; return 0; }
  case $(fv "$HF" stdin) in socket:*) ;; *) say "fail stdin-not-socket"; return 0 ;; esac
  [ "$(fv "$SF" ready)" = ok ] && [ "$(fv "$SF" sent)" = yes ] || { say "fail no-ready"; return 0; }
  _hh=$(fv "$HF" handoff)
  [ "$(tok "$_hh" bytes)" = 33 ] && [ "$(tok "$_hh" version)" = 1 ] || { say "fail short"; return 0; }
  [ "$(tok "$_hh" fds)" = 1 ] || { say "fail rights"; return 0; }
  [ "$(tok "$_hh" master)" = yes ] || { say "fail not-master"; return 0; }
  say "pass handoff"
}
# judge_wstdio WUID SLAVE: the workload's start call was accepted, it runs as
# the workload account, and its descriptors 0 to 2 are terminals, the slave.
judge_wstdio() {
  { [ -n "$WF" ] && [ -n "$SF" ] && is_num "$(fv "$SF" wp-start)" && is_num "$1" && [ -n "$2" ] && is_num "$(fv "$WF" uid)"; } || { say "fail facts-missing"; return 0; }
  [ "$(fv "$SF" wp-start)" = 0 ] || { say "fail not-started"; return 0; }
  [ "$(fv "$WF" uid)" = "$1" ] || { say "fail wrong-uid"; return 0; }
  for _n in 0 1 2; do
    _sl=$(fline "$WF" stdio "$_n")
    [ "$(tok "$_sl" tty)" = yes ] || { say "fail not-terminal"; return 0; }
    [ "$(tok "$_sl" name)" = "$2" ] || { say "fail other-slave"; return 0; }
  done
  say "pass terminal"
}

# gate_note TEXT: the first line of TEXT that starts "ataniq-probe:" (the
# probe's one-line refusal), else none.
gate_note() { printf '%s\n' "$1" | tr -d '\015' | awk '/^ataniq-probe:/ { print; found = 1; exit } END { if (!found) print "none" }'; }

# The verdicts of the rehearsal's gate and terminal cases. They read the facts
# HF, WF, AF (the agent's), IN (the inside's), SF, MF and the transcript TR.

# judge_gate_connect: the holder accepted the connection the pass-through step
# made, read the inside's report on it, and the peer's user and network
# namespaces are not the starter's (the step ran inside pasta's namespaces).
# No accept line at all is missing evidence, not a refused connection.
judge_gate_connect() {
  _ac=$(fv "$HF" accept)
  [ -n "$_ac" ] || { say "fail facts-missing"; return 0; }
  [ "$_ac" = yes ] || { say "fail no-accept"; return 0; }
  [ "$(fv "$HF" report)" = ok ] || { say "fail no-report"; return 0; }
  _pn=$(fv "$MF" peer-ns) _sn=$(fv "$MF" starter-ns)
  { is_ns net "$(tok "$_pn" net)" && is_ns user "$(tok "$_pn" user)" && is_ns net "$(tok "$_sn" net)" && is_ns user "$(tok "$_sn" user)"; } || { say "fail facts-missing"; return 0; }
  [ "$(tok "$_pn" net)" != "$(tok "$_sn" net)" ] && [ "$(tok "$_pn" user)" != "$(tok "$_sn" user)" ] || { say "fail same-netns"; return 0; }
  say "pass connect"
}
# judge_gate_peer WUID WGID: the peer is the workload's ids, there is a pidfd,
# and every task of the peer is in the cgroup of the workload unit exactly
# (the rule of AdmitManaged).
judge_gate_peer() {
  _pl=$(fv "$HF" peer) _wc=$(fv "$MF" wp-cgroup)
  { is_num "$1" && is_num "$2" && is_num "$(tok "$_pl" uid)" && is_num "$(tok "$_pl" gid)"; } || { say "fail facts-missing"; return 0; }
  case $_wc in /?*) ;; *) say "fail facts-missing"; return 0 ;; esac
  [ "$(tok "$_pl" uid)" = "$1" ] || { say "fail uid"; return 0; }
  [ "$(tok "$_pl" gid)" = "$2" ] || { say "fail gid"; return 0; }
  [ "$(fv "$HF" peer-pidfd)" = yes ] || { say "fail no-pidfd"; return 0; }
  [ "$(printf '%s\n' "$HF" | awk '$1 == "peer-cgroup" { n++ } END { print n + 0 }')" != 0 ] || { say "fail no-tasks"; return 0; }
  _bt=$(printf '%s\n' "$HF" | awk -v w="0::$_wc" '$1 == "peer-cgroup" { l = $0; sub(/^[^ ]+ [^ ]+ /, "", l); if (l != w) { print $2; exit } }')
  [ -z "$_bt" ] || { say "fail cgroup $_bt"; return 0; }
  say "pass peer"
}
# judge_hook_group HUID WUID WGID: the connect passed; the folder is the
# holder's, in the workload's group, mode 2750; the socket is the holder's,
# 0660, in that group; the workload account is not the folder's owner. A
# connect that was never judged, or judged facts-missing, is missing evidence.
judge_hook_group() {
  case $CONNECT_V in pass*) ;; '' | "fail facts-missing") say "fail facts-missing"; return 0 ;; *) say "fail no-connect"; return 0 ;; esac
  _fm=$(fv "$MF" hook-stat)
  _fmode=$(printf '%s\n' "$_fm" | cut -d' ' -f1) _fu=$(printf '%s\n' "$_fm" | cut -d' ' -f2) _fg=$(printf '%s\n' "$_fm" | cut -d' ' -f3)
  _sk=$(fv "$HF" sock)
  _smode=$(printf '%s\n' "$_sk" | cut -d' ' -f1) _su=$(printf '%s\n' "$_sk" | cut -d' ' -f2) _sg=$(printf '%s\n' "$_sk" | cut -d' ' -f3)
  { is_num "$1" && is_num "$2" && is_num "$3" && is_num "$_fmode" && is_num "$_fu" && is_num "$_fg" && is_num "$_smode" && is_num "$_su" && is_num "$_sg"; } || { say "fail facts-missing"; return 0; }
  [ "$_fu" != "$2" ] || { say "fail owner"; return 0; }
  [ "$_fmode" = 2750 ] && [ "$_fu" = "$1" ] && [ "$_fg" = "$3" ] || { say "fail folder $_fmode"; return 0; }
  [ "$_smode" = 660 ] && [ "$_su" = "$1" ] && [ "$_sg" = "$3" ] || { say "fail socket $_smode"; return 0; }
  say "pass group"
}
# judge_gate_eof: the holder read end of file on the gate after the release,
# and the inside read the release.
judge_gate_eof() {
  { [ -n "$HF" ] && [ -n "$IN" ] && [ -n "$NONCE" ]; } || { say "fail facts-missing"; return 0; }
  case $(fv "$HF" gate-eof) in
    yes) ;;
    no) say "fail gate-unclosed"; return 0 ;;
    noise) say "fail gate-noise"; return 0 ;;
    *) say "fail no-gate-eof"; return 0 ;;
  esac
  printf '%s\n' "$IN" | grep -qxF "inside release=release $NONCE" || { say "fail no-release"; return 0; }
  say "pass eof"
}
# judge_ctty SLAVE: the agent took the slave as its controlling terminal; the
# workload's main process gave up one it had; the holder has none.
judge_ctty() {
  _sc=$(fv "$AF" sctty) _as=$(fv "$AF" stat) _ca=$(fv "$WF" ctty-at-start) _ga=$(fv "$WF" gave-up) _hs=$(fv "$HF" stat)
  [ -n "$_sc" ] && [ -n "$_as" ] && [ -n "$_ca" ] && [ -n "$_ga" ] && [ -n "$_hs" ] || { say "fail facts-missing"; return 0; }
  { is_num "${1##*/}" && is_num "$(tok "$_as" ttynr)" && is_num "$(tok "$_hs" ttynr)"; } || { say "fail facts-missing"; return 0; }
  [ "$_sc" = ok ] || { say "fail sctty $_sc"; return 0; }
  [ "$(tok "$_as" ttynr)" = "$(ttynr_of "${1##*/}")" ] || { say "fail inside-not-slave"; return 0; }
  case $_ca:$_ga in yes:yes | no:none) ;; *) say "fail not-given-up"; return 0 ;; esac
  [ "$(tok "$_hs" ttynr)" = 0 ] || { say "fail holder-owns-terminal"; return 0; }
  say "pass ctty ctty-at-start=$_ca gave-up=$_ga"
}
# judge_relay: the transcript, without carriage returns, has the agent's ready
# line and, later, its line with what the holder wrote.
judge_relay() {
  { [ -n "$TR" ] && [ -n "$NONCE" ]; } || { say "fail facts-missing"; return 0; }
  printf '%s\n' "$TR" | tr -d '\015' | awk -v g="unitproof:w got unitproof:h in-$NONCE" '$0 == "unitproof:w ready" { r = NR } $0 == g && r && NR > r { ok = 1 } END { exit !ok }' || { say "fail no-relay"; return 0; }
  say "pass relay"
}
# judge_hangup: the holder closed the master and the agent got a hangup.
judge_hangup() {
  { [ -n "$AF" ] && [ -n "$HF" ]; } || { say "fail facts-missing"; return 0; }
  printf '%s\n' "$AF" | grep -qx hup || { say "fail no-hup"; return 0; }
  printf '%s\n' "$HF" | grep -qx master-closed || { say "fail hup-before-close"; return 0; }
  say "pass hangup"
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
  _ov=$("$@" | tr -c "[:print:]\n" "?")
  rep "observe $_on $_ov"
}
# finish CASE CRITERION CMD...: the case's verdict: a reason already given
# fails it; else CMD (a judgment) prints "pass DETAIL", "fail REASON" or "false
# DETAIL" (the case did its work and showed that a design point does not hold:
# a result of its own, never printed as a failure of the script). While
# RSETUP holds a setup failure ("setup STEP", the rehearsal's), every case its
# facts cannot judge (its judgment says facts-missing, or gives no verdict)
# fails with that reason: the facts it lacks are missing because the setup
# stopped, and the report says so for each such case. A case judged on facts
# it has keeps its own verdict.
finish() {
  _fc=$1 _fcr=$2
  if [ "$DRY" = 1 ]; then say "    judge $_fc: $_fcr"; WHY=''; return 0; fi
  shift 2
  if [ -n "$WHY" ]; then _fv="fail $WHY"; else _fv=$("$@"); fi
  _fv=$(printf "%s" "$_fv" | tr -c "[:print:]\n" "?")
  WHY=''
  case $_fv in pass | pass\ * | fail\ ?* | false\ ?*) ;; *) _fv=no-verdict ;; esac
  case $_fv in "fail facts-missing" | no-verdict) [ -z "$RSETUP" ] || _fv="fail $RSETUP" ;; esac
  case $_fv in
    pass | pass\ *) _fo=pass _fd=${_fv#pass} ;;
    fail\ *) _fo=fail _fd=${_fv#fail} ;;
    false\ *) _fo=false _fd=${_fv#false} ;;
    *) _fo=fail _fd=" no-verdict" ;;
  esac
  REPORTED="$REPORTED $_fc:$_fo"
  [ "$_fo" = pass ] || FAILS=$((FAILS + 1))
  if [ "$_fo" = false ]; then rep "case $_fc design point false:$_fd"; else rep "case $_fc $_fo${_fd:+ ${_fd# }}"; fi
  evid "$_fc" "verdict: $_fo${_fd:+ ${_fd# }} (criterion: $_fcr)"
}

# unit_show UNIT, unit_jobs UNIT: the manager's answer into SHOW, JOBS. The
# last loaded answer for the one unit named in KEEP_UNIT is also kept, in KEPT
# (a unit that is collected at once shows loaded only while it ends).
unit_show() {
  SHOW=$(systemctl show --property="$SHOWPROPS" -- "$1" 2>&1)
  case $SHOW in *LoadState=loaded*) [ "$1" != "$KEEP_UNIT" ] || KEPT=$SHOW ;; esac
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
gate_peer_or_end() { has_line "$1" '^peer ' || has_line "$2" '^chain-exit '; }
hup_or_end() { has_line "$1" '^hup$' || has_line "$2" '^chain-exit '; }
is_off() { unit_show "$1"; [ "$(judge_gone)" = yes ]; }
# pair_off UNIT OTHER: UNIT is off; OTHER is shown first on every poll, so its
# last loaded answer is kept when it is the KEEP_UNIT (result_of_last).
pair_off() { unit_show "$2"; is_off "$1"; }
# result_of_last: the Result of the last loaded show of the KEEP_UNIT, never
# another unit's.
result_of_last() {
  SHOW=$KEPT
  _rl=$(field Result)
  say "${_rl:-none}"
}
job_is() { unit_jobs "$1"; [ "$(judge_jobs "$1")" = "$2" ]; }
job_over() { unit_jobs "$1"; [ "$(judge_jobs "$1")" = none ] && is_off "$1"; }
# Root never writes to, or opens by its name, an entry of a folder an account
# can write (RUN/marks-h, RUN/marks-w, RUN/hook): the account can swap the
# entry at any time, between any test and any open, for a link (root would
# open what it names: a device is armed by an open, a terminal can be
# acquired), a pipe (root would wait on it without end) or a hard link of
# another owner's file. The close signal lives in RUN/signal (root's), and
# every read of a file of those folders goes through safe_cat, which leaves
# the open to the helper's read act: the shell never opens such a path.
# safe_cat PATH: PATH's bytes, read by the helper's read act (a path-only open
# without following a link, then the opened inode, never a name, read without
# blocking): status 0 and the bytes when PATH is a regular file of its
# account (RUN/marks-h the holder's, RUN/marks-w the workload's, any other
# path root's); status 3 and nothing when there is no such file; else status 1
# and nothing (a link, a pipe, a device, a socket, a folder, another owner).
safe_cat() {
  case $1 in *"$US"*) return 1 ;; esac # the helper's words are split at the separator: a name holding it moves the owner word
  case $1 in
    "$RUN"/marks-h/*) _so=$HUID ;;
    "$RUN"/marks-w/*) _so=$WUID ;;
    *) _so=0 ;;
  esac
  IFS=$US
  set -- $(py_words read "$1" "$_so")
  unset IFS
  "$@" </dev/null 2>/dev/null
}
has_line() { safe_cat "$1" | grep -Eq -- "$2"; }
# active_of UNIT, marks_of UNIT ACCT: the unit's state and run count; the
# placeholders in a dry run.
active_of() {
  if [ "$DRY" = 1 ]; then say STATE; return 0; fi
  unit_show "$1"
  field ActiveState
}
marks_of() {
  if [ "$DRY" = 1 ]; then say MARKS; return 0; fi
  _mt=$(safe_cat "$RUN/marks-$2/$1")
  case $? in
    0) printf '%s\n' "$_mt" | count_marks "$1" ;;
    3) say 0 ;;
    *) say unreadable ;;
  esac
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
    openfile) printf '%s; { echo "listen-fds=$LISTEN_FDS"; echo "listen-fdnames=$LISTEN_FDNAMES"; if read -r l 2>/dev/null <&3 && [ "$l" = %s ]; then echo fd3=nonce; else echo fd3=other; fi; if (: <%s) 2>/dev/null; then echo path-open=yes; else echo path-open=no; fi; } >> %s; exec sleep %s' "$_ran" "$4" "$6" "$5" "$LIFE" ;;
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
    hp) set -- StandardInputFileDescriptor h 3 StandardOutput s journal StandardError s journal "$@"; _an=$((_an + 3)) ;;
    wp) set -- StandardInputFileDescriptor h 3 StandardOutputFileDescriptor h 4 StandardErrorFileDescriptor h 5 "$@"; _an=$((_an + 3)) ;;
    obs) set -- OpenFile 'a(sst)' 1 "$_aext" ataniq-secret 1 "$@"; _an=$((_an + 1)) ;;
  esac
  case $_ak in
    blocker) _atype=oneshot ;;
    *)
      set -- User s "$_auser" Group s "$_agrp" Slice s system.slice Conditions 'a(sbbs)' 1 ConditionPathExists false false "$RUN/go/$_au" "$@"
      _an=$((_an + 4)) ;;
  esac
  case $_ak in
    bound | wp) set -- BindsTo as 1 "$_apar" PartOf as 1 "$_apar" After as 1 "$_apar" "$@"; _an=$((_an + 3)) ;;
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
  KEEP_UNIT=$_w KEPT=''
  await "$_w is active" "$WAIT_MAX" is_state "$_w" active && _was=yes
  await "$_h has ended" "$HOLDER_END_MAX" pair_off "$_h" "$_w" || bad holder-did-not-end
  await "$_w has ended" "$WAIT_MAX" is_off "$_w"
  evid "$_c" "$KEPT"
  obs_val bindsto-ends WORKLOAD-RESULT result_of_last
  KEEP_UNIT=''
  finish "$_c" "the workload was active, is not active now, and each unit ran once" \
    judge_holder_end "$_was" "$(active_of "$_w")" "$(marks_of "$_h" h)" "$(marks_of "$_w" w)"
}

floor_of_root() {
  if [ "$DRY" = 1 ]; then say FLOOR; return 0; fi
  _fv=unreadable
  read -r _fv 2>/dev/null </proc/sys/kernel/yama/ptrace_scope || _fv=unreadable
  say "$_fv"
}
slurp() { if [ "$DRY" = 1 ]; then say FACTS; else safe_cat "$1"; fi; }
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


# --- the rehearsal: one launch, in the launcher's and the holder's order ---

# py_words ACT ARG...: the words of one run of the helper, separated by the
# unit separator: the interpreter, its isolated mode, the helper, then ACT.
# listen_ok VALUE: VALUE is DIGITS:DIGITS (the holder wrote it; it becomes a word of the workload's command).
listen_ok() { case $1 in '' | :* | *: | *:*:* | *[!0-9:]*) return 1 ;; *:*) return 0 ;; *) return 1 ;; esac; }
py_words() { printf '%s\037' "$PYTHON3" -I -S "$RUN/up.py" "$@"; }
# resolve_python: the interpreter's path (the one place that names it).
resolve_python() { PYTHON3=$(command -v python3); }
# agent_text, inside_text: the two texts of the inside, each one line with
# double quotes only. The agent reports its terminal, says it is ready, reads
# a line the holder writes on the terminal, says it got it, and records a
# hangup. The inside reports on the gate, reads the release, closes the gate's
# descriptors and becomes the agent through the helper.
agent_text() { printf '%s' 'h() { echo hup >> /ataniq/m/agent; exit 0; }; trap h HUP; echo unitproof:w ready; read -r l; echo unitproof:w got \$l; while :; do sleep 1; done'; }
inside_text() {
  printf '%s' "if [ -t 0 ]; then t=yes; else t=no; fi; echo inside tty=\$t >> /ataniq/m/inside; echo report $NONCE >&3; read -r rel <&4; echo inside release=\$rel >> /ataniq/m/inside; exec 3>&- 4>&-; AGENT=\"$(agent_text)\"; exec $PYTHON3 -I -S /ataniq/up.py agent /ataniq/m $NONCE \"\$AGENT\""
}
# pasta_words [OPTION...], bwrap_words: the two programs of the chain with their
# arguments (the words separated by the unit separator): pasta with today's
# arguments, then OPTION; bubblewrap with the profile's flag set and host rows.
# pasta and bubblewrap are named here and nowhere else.
pasta_words() {
  if [ "$DRY" = 1 ]; then _pasta=PASTA-PATH; else _pasta=$(command -v pasta); fi
  printf '%s\037' "$_pasta" -f -q --config-net -t none -u none -T none -U none --no-map-gw "$@" --
}
bwrap_words() {
  if [ "$DRY" = 1 ]; then _bwrap=BWRAP-PATH; else _bwrap=$(command -v bwrap); fi
  printf '%s\037' "$_bwrap" --die-with-parent --unshare-all --share-net --unshare-user --uid "$WUID" --gid "$WGID" --cap-drop ALL --clearenv --ro-bind /usr /usr
  if [ "$DRY" = 1 ]; then
    printf '%s\037' --symlink usr/bin /bin --symlink usr/lib /lib --symlink usr/lib64 /lib64 --symlink usr/sbin /sbin
  else
    for _l in /bin /lib /lib64 /sbin; do
      if [ -L "$_l" ]; then printf '%s\037' --symlink "$(readlink "$_l")" "$_l"; elif [ -d "$_l" ]; then printf '%s\037' --ro-bind "$_l" "$_l"; fi
    done
  fi
  printf '%s\037' --dev /dev --proc /proc --tmpfs /tmp
}
# chain_argv DEV:INO: the sandbox's chain as one command (the words separated
# by the unit separator), in the order of the plan: pasta, the pass-through step
# of the installed probe with the gate connection, bubblewrap, and the inside.
chain_argv() {
  pasta_words
  printf '%s\037' "$L_PROBE" pass-fds --connect 3,4 "$1" "$RUN/hook/start.sock" --
  bwrap_words
  printf '%s\037' --ro-bind "$RUN/up.py" /ataniq/up.py --bind "$RUN/marks-w" /ataniq/m --chdir / --remount-ro / -- /bin/sh -c "$(inside_text)"
}

# sfact LINE: a fact of the step, into RUN/facts-step; sfail NAME: the step
# stops there.
sfact() {
  if [ "$DRY" = 1 ]; then say "    note: $1"; return 0; fi
  printf '%s\n' "$1" >>"$RUN/facts-step"
}
sfail() { sfact "failed $1"; exit 1; }
# close_fd N: closes the step's descriptor N (3, 4 or 5 and 6).
close_fd() {
  if [ "$DRY" = 1 ]; then say "    close: descriptor $1"; return 0; fi
  case $1 in
    3) exec 3<&- ;;
    4) exec 4<&- ;;
    *) exec 5<&- 6<&- ;;
  esac
}

# rehearse_steps: the step, which --run runs as root in its own process with
# the launcher's descriptors: 3 the holder's end of the pair, 4 the slave, 5
# the launcher's end, 6 the master. After it exits nothing of the proof holds
# a copy of the master, the slave or either end of the pair.
rehearse_steps() {
  _hp=$(unit_name "$RUNID" rehearsal holder) _wp=$(unit_name "$RUNID" rehearsal starter)
  _hf=$RUN/marks-h/facts-hp _wf=$RUN/marks-w/facts-wp
  step rehearsal-step "the step, as root, with the launcher's descriptors: the holder, the handoff, the starter"
  if [ "$DRY" = 1 ]; then _pts=/dev/pts/PTS; else _pts=$(readlink /proc/self/fd/4); fi
  sfact "slave $_pts"
  put_go "$_hp"
  IFS=$US
  set -- $(py_words holder "$RUN" "$NONCE" "$_hf" "$RUN/marks-h/transcript")
  unset IFS
  start_unit hp rehearsal holder h '' '' "$@" 4<&- 5<&- 6<&-
  sfact "hp-start $START_RC"
  [ "$DRY" = 1 ] || [ "$START_RC" = 0 ] || sfail hp-start
  close_fd 3
  IFS=$US
  set -- $(py_words handoff "$RUN/facts-step")
  unset IFS
  x "$@" 3<&- 4<&-
  close_fd 56
  await "the holder recorded its listening socket" "$WAIT_MAX" has_line "$_hf" '^listen ' || sfail hp-listen
  drop_go "$_hp"
  if [ "$DRY" = 1 ]; then _di=DEV:INO; else _di=$(safe_cat "$_hf" | awk '$1 == "listen" { print $2; exit }'); fi
  # The holder wrote this value and it becomes a word of the workload's command: only DIGITS:DIGITS may pass.
  if [ "$DRY" = 0 ]; then
    listen_ok "$_di" || sfail hp-listen
  fi
  IFS=$US
  set -- $(chain_argv "$_di")
  unset IFS
  IFS=$US
  set -- $(py_words starter "$_wf" -- "$@")
  unset IFS
  put_go "$_wp"
  if [ "$DRY" = 1 ]; then
    start_unit wp rehearsal starter w "$_hp" '' "$@"
  else
    start_unit wp rehearsal starter w "$_hp" '' "$@" 3<&4 5<&4 6<&-
  fi
  sfact "wp-start $START_RC"
  [ "$DRY" = 1 ] || [ "$START_RC" = 0 ] || sfail wp-start
  close_fd 4
}

case_rehearsal() {
  _hp=$(unit_name "$RUNID" rehearsal holder) _wp=$(unit_name "$RUNID" rehearsal starter)
  _hf=$RUN/marks-h/facts-hp _wf=$RUN/marks-w/facts-wp
  step rehearsal "one launch as the managed units will run it: a holder and a workload account, the pair, the master, the slave, the gate, the chain"
  x mkdir "$RUN/hook"
  x chown "$HU:$WG" "$RUN/hook"
  x chmod 2750 "$RUN/hook"
  _hs=HOOK-MODE-UID-GID
  [ "$DRY" = 1 ] || _hs=$(stat -c '%a %u %g' -- "$RUN/hook")
  MF="hook-stat $_hs"
  IFS=$US
  set -- $(py_words open "$RUN" "$WUID" "$WGID" -- /bin/sh "$RUN/unitproof.sh" --rehearse-step "$RUN" "$RUNID" "$HU" "$WU" "$NONCE")
  unset IFS
  x "$@"
  _sr=$?
  [ "$DRY" = 0 ] || rehearse_steps
  if [ "$_sr" != 0 ]; then
    _fs=$(awk '$1 == "failed" { print $2; exit }' "$RUN/facts-step" 2>/dev/null)
    RSETUP="setup ${_fs:-step}"
  elif [ "$DRY" = 0 ]; then
    await "the holder recorded the gate's peer, or the chain ended" "$GATE_WAIT" gate_peer_or_end "$_hf" "$_wf"
    _pp=$(tok "$(fv "$(slurp "$_hf")" peer)" pid)
    case $_pp in *[!0-9]*) _pp='' ;; esac # the holder wrote it: digits only, else no /proc walk
    if [ -n "$_pp" ]; then
      MF="$MF${NL}peer-ns net=$(readlink "/proc/$_pp/ns/net" 2>/dev/null) user=$(readlink "/proc/$_pp/ns/user" 2>/dev/null)"
      unit_show "$_wp"
      _sp=$(field MainPID)
      MF="$MF${NL}starter-ns net=$(readlink "/proc/$_sp/ns/net" 2>/dev/null) user=$(readlink "/proc/$_sp/ns/user" 2>/dev/null)${NL}wp-cgroup $(field ControlGroup)"
    fi
  fi
  if [ "$DRY" = 1 ]; then
    say "    run: readlink /proc/PEER-PID/ns/net and /proc/PEER-PID/ns/user, and the same of the starter's MainPID (root reads them), and the starter's ControlGroup"
  fi
  drop_go "$_wp"
  x cp /dev/null "$RUN/signal/close-now"
  await "the holder closed the master" "$CLOSE_WAIT" has_line "$_hf" '^master-closed$'
  await "the inside recorded its hangup, or the chain ended" "$WAIT_MAX" hup_or_end "$RUN/marks-w/agent" "$_wf"
  HF=$(slurp "$_hf") WF=$(slurp "$_wf") SF=$(slurp "$RUN/facts-step") AF=$(slurp "$RUN/marks-w/agent") IN=$(slurp "$RUN/marks-w/inside") TR=$(slurp "$RUN/marks-h/transcript")
  _pts=/dev/pts/PTS
  [ "$DRY" = 1 ] || _pts=$(fv "$SF" slave)
  finish handoff-socket-stdin "the holder's start call was accepted, its standard input is a socket, one ready message and a handoff of 33 bytes with one descriptor, the master" \
    judge_handoff "$(active_of "$_hp")"
  obs_val fd-mode "holder-stdin=OCTAL nonblock=yes|no master=OCTAL nonblock=yes|no" fd_mode_holder
  finish pty-workload-stdio "the workload's start call was accepted, it runs as the workload account and its descriptors 0 to 2 are the slave" \
    judge_wstdio "$WUID" "$_pts"
  obs_val fd-mode "workload 0=OCTAL 1=OCTAL 2=OCTAL" fd_mode_workload
  obs_val slave PTS say "$_pts"
  finish gate-connect-opath "the holder accepted the connection the pass-through step made through its pin and read the inside's report on it, from namespaces that are not the starter's" judge_gate_connect
  CONNECT_V=pass
  [ "$DRY" = 1 ] || CONNECT_V=$(judge_gate_connect)
  obs_val gate-transcript LINE gate_note "$TR"
  finish gate-peer "the peer is the workload's uid and gid, has a pidfd, and every task of it is in the workload unit's cgroup exactly" judge_gate_peer "$WUID" "$WGID"
  finish gate-hook-group "the connect passed, the hook folder is the holder's in the workload's group with mode 2750, the socket is the holder's 0660 in that group, and the workload is not the folder's owner" \
    judge_hook_group "$HUID" "$WUID" "$WGID"
  finish gate-eof "the holder read end of file on the gate after the release, and the inside read the release" judge_gate_eof
  finish pty-ctty-given-up "the agent took the slave as its controlling terminal with TIOCSCTTY, the starter gave up one it had, the holder has none" judge_ctty "$_pts"
  obs_val ctty-workload-at-start YES-OR-NO fv "$WF" ctty-at-start
  obs_val ctty-agent "session=N ttynr=N tpgid=N" fv "$AF" stat
  finish pty-relay "the agent's ready line and, later, the line with what the holder wrote came back through the master" judge_relay
  finish pty-hangup "the holder closed the master and the inside got a hangup" judge_hangup
  RSETUP=''
}
# openfile_result: what the manager did for the OpenFile start of the
# observation, from START_RC, START_OUT and the unit's facts.
openfile_result() {
  if [ "$START_RC" != 0 ]; then say "refused $(snip "$START_OUT")"; return 0; fi
  _of=$(slurp "$RUN/marks-h/openfile")
  if printf '%s\n' "$_of" | grep -qx 'fd3=nonce'; then
    say "delivered $(printf '%s\n' "$_of" | tr '\n' ' ')"
  else
    say "wrong $(printf '%s\n' "$_of" | tr '\n' ' ')"
  fi
}
# observe_openfile: N7 5.3's fallback: does OpenFile= hand a holder-account
# unit a file it cannot open by its path. An observation, never a failure.
observe_openfile() {
  _u=$(unit_name "$RUNID" openfile main) _sn=NONCE
  step openfile "observation: OpenFile= hands a holder-account unit a root-only file at descriptor 3 (N7 5.3's fallback)"
  if [ "$DRY" = 1 ]; then
    say "    write: RUN/secret (a random nonce, root 0600)"
  else
    _sn=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
    { printf '%s\n' "$_sn" >"$RUN/secret" && chmod 0600 "$RUN/secret"; } 2>>"$LOG" || bad secret
  fi
  put_go "$_u"
  start_unit obs openfile main h '' "$RUN/secret" /bin/sh -c "$(unit_text openfile "$_u" "$RUN/marks-h/$_u" "$_sn" "$RUN/marks-h/openfile" "$RUN/secret")"
  await "the unit recorded what it was given" "$WAIT_MAX" has_line "$RUN/marks-h/openfile" '^path-open='
  obs_val openfile "delivered|refused|wrong" openfile_result
  stop_unit "$_u"
  WHY=''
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
  case_rehearsal
  observe_openfile
}

# sample_names: the capital names a dry run and the self-test print.
sample_names() {
  DRY=1 RUNID=RUNID RUN=RUN HU=HOLDER-USER WU=WORKLOAD-USER NONCE=NONCE PYTHON3=PYTHON3-PATH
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
  # Results ancestors, as reported by stat without following links.
  st results-parent-ok 0 "$(trusted_results_dir '0 drwxr-xr-x'; echo $?)"
  st results-parent-other-owner-refused 1 "$(trusted_results_dir '991 drwxr-xr-x'; echo $?)"
  st results-parent-group-write-refused 1 "$(trusted_results_dir '0 drwxrwxr-x'; echo $?)"
  st results-parent-other-write-refused 1 "$(trusted_results_dir '0 drwxr-xrwx'; echo $?)"
  st results-parent-link-refused 1 "$(trusted_results_dir '0 lrwxr-xr-x'; echo $?)"
  # The tally.
  _p='aa bb cc'
  st tally-all-pass 'unitproof: ok, 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass cc:pass')"
  st listen-digits ok "$(listen_ok 12:345 && echo ok || echo no)"
  st tally-missing-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass')"
  st tally-duplicate-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass bb:pass cc:pass')"
  st tally-skip-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:skip cc:pass')"
  st tally-unknown-fails 'unitproof: failed, 1 of 3 cases' "$(judge_tally "$_p" 'aa:pass bb:pass cc:pass dd:pass')"
  # A design point that is false is a result of its own, in the case's line, in
  # the last line and in the status.
  st tally-false-is-its-own 'unitproof: design point false, 1 of 3 cases 3' "$(judge_tally "$_p" 'aa:pass bb:false cc:pass' | tr '\n' ' '; judge_tally "$_p" 'aa:pass bb:false cc:pass' >/dev/null; echo $?)"
  st tally-false-and-fail 'unitproof: failed, 1 of 3 cases; design point false, 1 1' "$(judge_tally "$_p" 'aa:fail bb:false cc:pass' | tr '\n' ' '; judge_tally "$_p" 'aa:fail bb:false cc:pass' >/dev/null; echo $?)"
  st finish-false-is-its-own 'case aa design point false: accepted X' "$(DRY=0 RESULTS='' WHY='' RSETUP='' finish aa crit say 'false accepted X')"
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
  st managed-units-loaded-refused loaded "$(judge_units 0 "${L_UNIT_PREFIX}sample.service loaded active running sample")"
  st managed-units-none-ok ok "$(judge_units 0 '')"
  # The terminal numbers.
  st ttynr-decodes-pts 'ok 34823 7 1083436 300' "ok $(ttynr_of 7) $(pts_of_ttynr 34823) $(ttynr_of 300) $(pts_of_ttynr 1083436)"
  st ttynr-zero-none 'none other' "$(pts_of_ttynr 0) $(pts_of_ttynr 1088)"
  # The kernel's own encoding (new_encode_dev) of 136:N, for the pts numbers a
  # busy host reaches (256 and above put the minor's high bits above bit 19).
  st ttynr-pts-round-trips '0 255 256 1000 65535 1048575' "$(for _n in 0 255 256 1000 65535 1048575; do printf '%s ' "$(pts_of_ttynr "$(ttynr_of "$_n")")"; done | sed 's/ $//')"
  st ttynr-pts-256-encodes 1083392 "$(ttynr_of 256)"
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
  # The modes of descriptors.
  st fdinfo-nonblock-read 'yes no' "$(nonblock_of "$(fdinfo_flags "pos:	0${NL}flags:	0104002${NL}mnt_id:	12")") $(nonblock_of "$(fdinfo_flags "flags:	0100002")")"
  # The handoff and the workload's descriptors.
  sample_rehearsal
  st handoff-ok-passes pass "$(judge_handoff active)"
  HF=$(swapl "$_hf0" 'stdin ' 'stdin /dev/null')
  st handoff-stdin-not-socket-fails 'fail stdin-not-socket' "$(judge_handoff active)"
  HF=$_hf0 SF=$(swapl "$_sf0" 'ready ' 'ready none')
  st handoff-no-ready-fails 'fail no-ready' "$(judge_handoff active)"
  SF=$_sf0 HF=$(swapl "$_hf0" 'handoff ' 'handoff bytes=2 version=1 fds=1 master=yes flags=0104002')
  st handoff-short-fails 'fail short' "$(judge_handoff active)"
  HF=$(swapl "$_hf0" 'handoff ' 'handoff bytes=33 version=1 fds=2 master=yes flags=0104002')
  st handoff-two-fds-fails 'fail rights' "$(judge_handoff active)"
  HF=$(swapl "$_hf0" 'handoff ' 'handoff bytes=33 version=1 fds=1 master=no flags=0104002')
  st handoff-not-master-fails 'fail not-master' "$(judge_handoff active)"
  HF=$_hf0
  st wstdio-passes pass "$(judge_wstdio 991 /dev/pts/3)"
  WF=$(swapl "$_wf0" 'stdio 1 ' 'stdio 1 tty=no name=none flags=0100002')
  st wstdio-not-terminal-fails 'fail not-terminal' "$(judge_wstdio 991 /dev/pts/3)"
  WF=$(swapl "$_wf0" 'stdio 2 ' 'stdio 2 tty=yes name=/dev/pts/9 flags=0100002')
  st wstdio-other-slave-fails 'fail other-slave' "$(judge_wstdio 991 /dev/pts/3)"
  WF=$_wf0
  st wstdio-wrong-uid-fails 'fail wrong-uid' "$(judge_wstdio 5 /dev/pts/3)"
  # The gate.
  sample_rehearsal
  st gate-connect-passes pass "$(judge_gate_connect)"
  HF=$(swapl "$_hf0" 'accept ' 'accept none')
  st gate-connect-no-accept-fails 'fail no-accept' "$(judge_gate_connect)"
  HF=$_hf0 MF=$(swapl "$_mf0" 'peer-ns ' 'peer-ns net=net:[1] user=user:[2]')
  st gate-connect-same-netns-fails 'fail same-netns' "$(judge_gate_connect)"
  st gate-connect-probe-line-recorded 'ataniq-probe: pass-fds: refused' "$(gate_note "unitproof:w ready$(printf '\r')${NL}ataniq-probe: pass-fds: refused$(printf '\r')")"
  MF=$_mf0
  st gate-peer-passes pass "$(judge_gate_peer 991 991)"
  HF=$(swapl "$_hf0" 'peer ' 'peer uid=5 gid=991 pid=100')
  st gate-peer-wrong-uid-fails 'fail uid' "$(judge_gate_peer 991 991)"
  HF=$(swapl "$_hf0" 'peer ' 'peer uid=991 gid=5 pid=100')
  st gate-peer-wrong-gid-fails 'fail gid' "$(judge_gate_peer 991 991)"
  HF=$(swapl "$_hf0" 'peer-cgroup ' 'peer-cgroup 100 0::/other.service')
  st gate-peer-other-cgroup-fails 'fail cgroup 100' "$(judge_gate_peer 991 991)"
  HF="$_hf0${NL}peer-cgroup 101 0::/other.service"
  st gate-peer-one-task-elsewhere-fails 'fail cgroup 101' "$(judge_gate_peer 991 991)"
  HF=$(swapl "$_hf0" 'peer-cgroup ' '')
  st gate-peer-no-tasks-fails 'fail no-tasks' "$(judge_gate_peer 991 991)"
  HF=$(swapl "$_hf0" 'peer-pidfd ' 'peer-pidfd no')
  st gate-peer-no-pidfd-fails 'fail no-pidfd' "$(judge_gate_peer 991 991)"
  HF=$_hf0 CONNECT_V=pass
  st hook-group-passes pass "$(judge_hook_group 990 991 991)"
  MF=$(swapl "$_mf0" 'hook-stat ' 'hook-stat 2755 990 991')
  st hook-group-other-bits-fails 'fail folder 2755' "$(judge_hook_group 990 991 991)"
  MF=$(swapl "$_mf0" 'hook-stat ' 'hook-stat 2750 991 991')
  st hook-group-owner-workload-fails 'fail owner' "$(judge_hook_group 990 991 991)"
  MF=$(swapl "$_mf0" 'hook-stat ' 'hook-stat 2750 990 5')
  st hook-group-wrong-group-fails 'fail folder 2750' "$(judge_hook_group 990 991 991)"
  MF=$_mf0 CONNECT_V=fail
  st hook-group-without-connect-fails 'fail no-connect' "$(judge_hook_group 990 991 991)"
  st gate-eof-passes pass "$(judge_gate_eof)"
  HF=$(swapl "$_hf0" 'gate-eof ' 'gate-eof no')
  st gate-unclosed-fails 'fail gate-unclosed' "$(judge_gate_eof)"
  HF=$(swapl "$_hf0" 'gate-eof ' 'gate-eof noise')
  st gate-noise-fails 'fail gate-noise' "$(judge_gate_eof)"
  # The terminal.
  HF=$_hf0
  st ctty-never-had-passes pass "$(judge_ctty /dev/pts/3)"
  WF=$(swapl "$_wf0" 'ctty-at-start ' 'ctty-at-start yes')
  WF=$(swapl "$WF" 'gave-up ' 'gave-up yes')
  st ctty-given-up-passes pass "$(judge_ctty /dev/pts/3)"
  WF=$(swapl "$WF" 'gave-up ' 'gave-up failed')
  st ctty-had-not-given-up-fails 'fail not-given-up' "$(judge_ctty /dev/pts/3)"
  WF=$_wf0 AF=$(swapl "$_af0" 'sctty ' 'sctty 1')
  st ctty-sctty-refused-fails 'fail sctty 1' "$(judge_ctty /dev/pts/3)"
  AF=$(swapl "$_af0" 'stat ' 'stat session=7 ttynr=0 tpgid=7')
  st ctty-inside-not-slave-fails 'fail inside-not-slave' "$(judge_ctty /dev/pts/3)"
  AF=$_af0 HF=$(swapl "$_hf0" 'stat ' 'stat session=1 ttynr=34819 tpgid=1')
  st ctty-holder-owns-fails 'fail holder-owns-terminal' "$(judge_ctty /dev/pts/3)"
  HF=$_hf0 AF=''
  st ctty-facts-missing-fails 'fail facts-missing' "$(judge_ctty /dev/pts/3)"
  AF=$_af0
  st relay-cr-stripped pass "$(judge_relay)"
  TR="unitproof:w got unitproof:h in-$NONCE${NL}unitproof:w ready${NL}"
  st relay-got-before-ready-fails 'fail no-relay' "$(judge_relay)"
  TR=$(printf '%s\n' "$_tr0" | sed 's/in-0a1b/in-ffff/')
  st relay-wrong-nonce-fails 'fail no-relay' "$(judge_relay)"
  st hangup-passes pass "$(judge_hangup)"
  AF=$(swapl "$_af0" 'hup' '')
  st hangup-missing-fails 'fail no-hup' "$(judge_hangup)"
  AF=$_af0 HF=$(swapl "$_hf0" 'master-closed' '')
  st hangup-before-close-fails 'fail hup-before-close' "$(judge_hangup)"
  selftest_missing
  HF='' WF='' SF='' AF='' IN='' TR='' MF='' CONNECT_V=''
}

# selftest_missing: every judgment fed an empty or malformed reading fails,
# with facts-missing where the reading is a fact it compares (missing evidence
# never passes: an empty reading would satisfy a "not equal" test).
selftest_missing() {
  _fmiss=facts-missing
  _p='aa bb cc'
  st tally-no-planned-fails 'unitproof: failed' "$(judge_tally '' '')"
  st tally-nothing-reported-fails 'unitproof: failed, 3 of 3 cases' "$(judge_tally "$_p" '')"
  _hp='holder-user:x:990:990::/:/usr/sbin/nologin' _wp='workload-user:x:991:991::/:/usr/sbin/nologin'
  st accounts-no-group-refused 'workload-user no-group' "$(judge_accounts holder-user workload-user "$_hp" "$_wp" '' 1000)"
  st accounts-other-group-refused 'workload-user no-group' "$(judge_accounts holder-user workload-user "$_hp" "$_wp" 'other-group:x:5:' 1000)"
  st managed-units-unreachable-refused unreachable "$(judge_units 1 '')"
  st managed-units-no-status-refused unreachable "$(judge_units '' '')"
  SHOW=''
  st show-empty-fails "fail $_fmiss" "$(judge_show x.service)"
  st gone-empty-is-not-gone no "$(judge_gone)"
  st survives-empty-fails "fail $_fmiss" "$(judge_survives 1)"
  SHOW="LoadState=loaded${NL}ActiveState=active${NL}Transient=yes${NL}FragmentPath=${NL}SourcePath="
  st show-no-condition-result-fails "fail $_fmiss" "$(judge_show x.service)"
  SHOW="LoadState=loaded${NL}ActiveState=active${NL}Transient=yes${NL}ConditionResult=yes${NL}FragmentPath="
  st show-no-source-path-fails "fail $_fmiss" "$(judge_show x.service)"
  SHOW=''
  st accepted-empty-fails "fail $_fmiss" "$(judge_accepted x.service '' '')"
  st not-run-empty-state-fails "fail $_fmiss" "$(judge_not_run 0 0 '')"
  st not-run-empty-marks-fails "fail $_fmiss" "$(judge_not_run 0 '' inactive)"
  st not-run-empty-status-fails "fail $_fmiss" "$(judge_not_run '' 0 inactive)"
  st second-empty-status-fails "fail $_fmiss" "$(judge_second '' 1)"
  st second-empty-marks-fails "fail $_fmiss" "$(judge_second 1 '')"
  st bound-active-empty-fails "fail $_fmiss" "$(judge_bound_active '' '')"
  st bound-not-run-empty-workload-state-fails "fail $_fmiss" "$(judge_bound_not_run 1 0 '' inactive)"
  st bound-not-run-empty-holder-state-fails "fail $_fmiss" "$(judge_bound_not_run 1 0 inactive '')"
  st bound-not-run-empty-marks-fails "fail $_fmiss" "$(judge_bound_not_run '' '' inactive inactive)"
  st holder-end-empty-state-fails "fail $_fmiss" "$(judge_holder_end yes '' 1 1)"
  st holder-end-empty-marks-fails "fail $_fmiss" "$(judge_holder_end yes inactive '' '')"
  st holder-end-empty-was-fails "fail $_fmiss" "$(judge_holder_end '' inactive 1 1)"
  st ptrace-empty-root-fails "fail $_fmiss" "$(judge_ptrace '' "floor 2${NL}attach-refused")"
  st ptrace-empty-facts-fails "fail $_fmiss" "$(judge_ptrace 2 '')"
  # The rehearsal's facts.
  HF='' WF='' SF='' AF='' IN='' TR='' MF='' CONNECT_V=''
  st handoff-empty-fails "fail $_fmiss" "$(judge_handoff active)"
  sample_rehearsal
  st handoff-empty-state-fails "fail $_fmiss" "$(judge_handoff '')"
  SF=$(swapl "$_sf0" 'hp-start ' '')
  st handoff-no-start-fact-fails "fail $_fmiss" "$(judge_handoff active)"
  WF='' SF=''
  st wstdio-empty-fails "fail $_fmiss" "$(judge_wstdio 991 /dev/pts/3)"
  sample_rehearsal
  st wstdio-empty-uid-fails "fail $_fmiss" "$(judge_wstdio '' /dev/pts/3)"
  st wstdio-empty-slave-fails "fail $_fmiss" "$(judge_wstdio 991 '')"
  WF=$(swapl "$_wf0" 'uid ' '')
  st wstdio-no-uid-fact-fails "fail $_fmiss" "$(judge_wstdio 991 /dev/pts/3)"
  WF=$_wf0
  # An empty peer or starter namespace never counts as "not the same".
  MF=$(swapl "$_mf0" 'peer-ns ' 'peer-ns net= user=')
  st gate-connect-empty-peer-ns-fails "fail $_fmiss" "$(judge_gate_connect)"
  MF=$(swapl "$_mf0" 'starter-ns ' 'starter-ns net= user=')
  st gate-connect-empty-starter-ns-fails "fail $_fmiss" "$(judge_gate_connect)"
  MF=$(swapl "$_mf0" 'starter-ns ' 'starter-ns net=net:[1] user=')
  st gate-connect-empty-starter-user-ns-fails "fail $_fmiss" "$(judge_gate_connect)"
  MF=$(swapl "$_mf0" 'peer-ns ' 'peer-ns net=net:[] user=user:[5]')
  st gate-connect-malformed-ns-fails "fail $_fmiss" "$(judge_gate_connect)"
  MF=$(swapl "$(swapl "$_mf0" 'peer-ns ' '')" 'starter-ns ' '')
  st gate-connect-no-ns-facts-fails "fail $_fmiss" "$(judge_gate_connect)"
  MF=$_mf0 HF=$(swapl "$_hf0" 'accept ' '')
  st gate-connect-no-accept-fact-fails "fail $_fmiss" "$(judge_gate_connect)"
  HF=$_hf0
  MF=''
  st gate-connect-empty-main-facts-fails "fail $_fmiss" "$(judge_gate_connect)"
  st gate-peer-empty-main-facts-fails "fail $_fmiss" "$(judge_gate_peer 991 991)"
  MF=$_mf0
  st gate-peer-empty-ids-fails "fail $_fmiss" "$(judge_gate_peer '' '')"
  MF=$(swapl "$_mf0" 'wp-cgroup ' '')
  st gate-peer-no-cgroup-reading-fails "fail $_fmiss" "$(judge_gate_peer 991 991)"
  MF=$_mf0 HF=''
  st gate-peer-empty-holder-facts-fails "fail $_fmiss" "$(judge_gate_peer 991 991)"
  st gate-eof-empty-fails "fail $_fmiss" "$(judge_gate_eof)"
  sample_rehearsal
  CONNECT_V=pass
  MF=''
  st hook-group-empty-fails "fail $_fmiss" "$(judge_hook_group 990 991 991)"
  MF=$_mf0 HF=$(swapl "$_hf0" 'sock ' '')
  st hook-group-no-socket-fact-fails "fail $_fmiss" "$(judge_hook_group 990 991 991)"
  HF=$_hf0
  st hook-group-empty-ids-fails "fail $_fmiss" "$(judge_hook_group '' '' '')"
  CONNECT_V='fail facts-missing'
  st hook-group-connect-unjudged-fails "fail $_fmiss" "$(judge_hook_group 990 991 991)"
  CONNECT_V=''
  AF=$(swapl "$_af0" 'stat ' 'stat session=7 tpgid=7')
  st ctty-empty-inside-ttynr-fails "fail $_fmiss" "$(judge_ctty /dev/pts/3)"
  AF=$_af0 HF=$(swapl "$_hf0" 'stat ' 'stat session=1 tpgid=1')
  st ctty-empty-holder-ttynr-fails "fail $_fmiss" "$(judge_ctty /dev/pts/3)"
  HF=$_hf0
  st ctty-empty-slave-fails "fail $_fmiss" "$(judge_ctty '')"
  TR=''
  st relay-empty-fails "fail $_fmiss" "$(judge_relay)"
  st listen-letters no "$(listen_ok 12:3x && echo ok || echo no)"
  st listen-unit-separator no "$(listen_ok "1:2${US}x" && echo ok || echo no)"
  st listen-no-colon no "$(listen_ok 12 && echo ok || echo no)"
  st safe-cat-separator-name 1 "$(PYTHON3=/bin/true safe_cat "$RUN/marks-h/x${US}0" >/dev/null 2>&1; echo $?)"
  st nonblock-not-octal unknown "$(nonblock_of '+PPID[0]')"
  st nonblock-empty unknown "$(nonblock_of '')"
  AF='' HF=''
  st hangup-empty-fails "fail $_fmiss" "$(judge_hangup)"
  sample_rehearsal
}

# sample_rehearsal: a good set of facts of the rehearsal in HF, WF, SF, AF, IN,
# TR and MF, and in _hf0 and the like to go back to. A carriage return is made
# here, never written in this file.
sample_rehearsal() {
  _cr=$(printf '\r')
  NONCE=0a1b
  SF="slave /dev/pts/3${NL}hp-start 0${NL}wp-start 0${NL}ready ok${NL}sent yes"
  HF="uid 990${NL}gid 990${NL}stdin socket:[1234]${NL}stdin-flags 02${NL}stat session=1 ttynr=0 tpgid=0${NL}handoff bytes=33 version=1 fds=1 master=yes flags=0104002${NL}listen 1:2${NL}sock 660 990 991${NL}accept yes${NL}peer-cgroup 100 0::/system.slice/x.service${NL}peer-pidfd yes${NL}peer uid=991 gid=991 pid=100${NL}report ok${NL}gate-eof yes${NL}master-closed"
  WF="uid 991${NL}gid 991${NL}groups 991${NL}stdio 0 tty=yes name=/dev/pts/3 flags=0100002${NL}stdio 1 tty=yes name=/dev/pts/3 flags=0100002${NL}stdio 2 tty=yes name=/dev/pts/3 flags=0100002${NL}stat session=2 ttynr=0 tpgid=0${NL}ctty-at-start no${NL}gave-up none"
  AF="sctty ok${NL}stat session=7 ttynr=$(ttynr_of 3) tpgid=7${NL}hup"
  IN="inside tty=yes${NL}inside release=release $NONCE"
  MF="hook-stat 2750 990 991${NL}peer-ns net=net:[4] user=user:[5]${NL}starter-ns net=net:[1] user=user:[2]${NL}wp-cgroup /system.slice/x.service"
  TR="unitproof:w ready$_cr${NL}unitproof:h in-$NONCE$_cr${NL}unitproof:w got unitproof:h in-$NONCE$_cr"
  _sf0=$SF _hf0=$HF _wf0=$WF _af0=$AF _mf0=$MF _tr0=$TR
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
# check_python: the interpreter lies under /usr or /bin (the inside sees only
# /usr and its links) and is 3.9 or newer: the helper's version act says.
check_python() {
  resolve_python
  case $PYTHON3 in /usr/* | /bin/*) ;; *) refuse py-path "the interpreter is at ${PYTHON3:-nowhere}: the inside sees only /usr and its links" ;; esac
  PYVERSION=$(printf '%s\n' "$UP_PY" | "$PYTHON3" -I -S - version 2>&1) || refuse py-version "need 3.9 or newer (${PYVERSION})"
}
# derive_ids: the ids and the primary group names of the two accounts, for the
# step.
derive_ids() {
  WUID=$(id -u "$WU") WGID=$(id -g "$WU") WG=$(id -gn "$WU")
  HUID=$(id -u "$HU") HG=$(id -gn "$HU")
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
  _rc=$?
  case $(judge_units "$_rc" "$_l") in
    ok) ;;
    unreachable) refuse manager "systemctl list-units failed (status $_rc): the unit manager cannot be asked" ;;
    *) refuse busy "a unit named $K_PREFIX-* is loaded" ;;
  esac
  _l=$(systemctl list-units --all --plain --no-legend "$L_UNIT_PREFIX*" 2>/dev/null)
  _rc=$?
  case $(judge_units "$_rc" "$_l") in
    ok) ;;
    unreachable) refuse manager "systemctl list-units failed (status $_rc): the unit manager cannot be asked" ;;
    *) refuse managed-units-loaded "a managed unit is loaded: the proof runs where no managed launch is open" ;;
  esac
}

# trusted_results_dir "UID MODE": a directory owned by root, with neither
# the group nor the other write bit. %A includes the file type.
trusted_results_dir() {
  case $1 in '0 d'????-??-?) return 0 ;; *) return 1 ;; esac
}

# Check from / down to the parent of the clean absolute results path. Only
# preflight allows missing components, which mkdir -p will create.
results_parents_safe() {
  _dir=/ _rest=${1#/}
  while :; do
    if [ "$2" = preflight ] && [ ! -e "$_dir" ] && [ ! -L "$_dir" ]; then return 0; fi
    _meta=$(stat -c '%u %A' -- "$_dir") && trusted_results_dir "$_meta" || return 1
    case $_rest in
      */*) _dir=${_dir%/}/${_rest%%/*}; _rest=${_rest#*/} ;;
      *) return 0 ;;
    esac
  done
}

# preflight_plan: what --run refuses, in its order, for --dry.
preflight_plan() {
  say "step preflight: refuse, before any unit or file is made, unless:" \
    "    the user is root (PATH is fixed to /usr/sbin:/usr/bin:/sbin:/bin)" \
    "    every tool is present: $TOOLS" \
    "    the interpreter lies under /usr/ or /bin/ (the inside sees only /usr and its links) and is 3.9 or newer" \
    "    the installed probe $L_PROBE is a regular file of root's, not writable by group or others" \
    "    no production marker is found (the list of CheckHost) and $L_CONFIG exists" \
    "    the two accounts are judged: they exist, are not root or the invoking user, differ by name, uid and primary group, and the holder is not in the workload's group" \
    "    $(cmdline systemctl list-units --all --plain --no-legend "$K_PREFIX-*") and $(cmdline systemctl list-units --all --plain --no-legend "$L_UNIT_PREFIX*") answer and list no unit (else refused: manager, when either call fails; refused: busy; refused: managed-units-loaded)" \
    "    the results folder does not exist yet and every existing ancestor is a directory owned by root with no group or other write bit (links are refused)"
}

# prepare_run: the run folder and the results folder.
prepare_run() {
  if [ "$DRY" = 1 ]; then
    say "" "step folders: make the run folder and the results folder" \
      "    run: $(cmdline mktemp -d /run/ataniq-unitproof.XXXXXX)    (RUN)" \
      "    run: chmod 0711 RUN" \
      "    run: mkdir RUN/go RUN/marks-h RUN/marks-w RUN/signal    (go: root 0700, the go-files; marks-h: the holder account; marks-w: the workload account; signal: root 0755, where root puts the close signal the holder reads)" \
      "    write: RUN/units (empty): the names this run starts, one per line" \
      "    write RUN/up.py (UP_PY, root 0644)    (the helper program, never printed)" \
      "    run: cp -- $ME RUN/unitproof.sh    (root 0500: the copy the step runs)" \
      "    run: mkdir -p -- PARENT-OF-RESULTS, recheck every ancestor, then mkdir -m 0700 -- RESULTS    (a new folder, default /root/devlaunch-unitproof/RUNID, kept; an existing one fails the run)"
    return 0
  fi
  RUN=$(mktemp -d /run/ataniq-unitproof.XXXXXX) || refuse run-folder "cannot make the run folder"
  trap on_exit EXIT
  trap 'trap - EXIT; cleanup; exit "$SIG_RC"' HUP INT TERM
  { chmod 0711 "$RUN" && mkdir "$RUN/go" "$RUN/marks-h" "$RUN/marks-w" "$RUN/signal" && chmod 0700 "$RUN/go" && chmod 0755 "$RUN/signal" &&
    chown "$HU:$HG" "$RUN/marks-h" && chown "$WU:$WG" "$RUN/marks-w" && : >"$RUN/units" &&
    printf '%s\n' "$UP_PY" >"$RUN/up.py" && chmod 0644 "$RUN/up.py" &&
    cp -- "$0" "$RUN/unitproof.sh" && chmod 0500 "$RUN/unitproof.sh"; } || failed "cannot make the run folder"
  # RESULTS stays empty until the mkdir below has made the folder: cleanup, on
  # a failure or a signal before that point, writes nothing into a folder this
  # run did not make (one another account made after the preflight looked).
  _rp=${RESULTS_WANT%/*}
  [ -z "$_rp" ] || mkdir -p -- "$_rp" || failed "cannot make the results parent"
  results_parents_safe "$RESULTS_WANT" created || failed "unsafe results parent: ${_rp:-/}"
  mkdir -m 0700 -- "$RESULTS_WANT" && [ ! -L "$RESULTS_WANT" ] || failed "cannot make a new results folder"
  RESULTS=$RESULTS_WANT
  LOG=$RESULTS/commands.log
}
failed() { say "failed: $*"; exit 1; }
on_exit() { _x=$?; trap - EXIT; cleanup; exit "$_x"; }

# save_marks: the marks and facts of the run, into the results folder.
save_marks() {
  [ -n "$RESULTS" ] || return 0 # the results folder was not made by this run: nothing is written there
  for _d in marks-h marks-w; do
    ls -A -- "$RUN/$_d" 2>/dev/null | while IFS= read -r _f; do
      case $_f in '' | *[!A-Za-z0-9._-]*) continue ;; esac # the run's own names only
      save_file "$RUN/$_d/$_f" "$RESULTS/$_d.$_f"
    done
  done
  for _f in facts-step step.log; do
    save_file "$RUN/$_f" "$RESULTS/$_f"
  done
}
# save_file SRC DST: SRC's bytes into DST when SRC is a regular file of its
# account (safe_cat: the shell never opens SRC), else nothing is left at DST.
save_file() {
  safe_cat "$1" >"$2" || rm -f -- "$2"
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
  case $RUN in /run/ataniq-unitproof.*) ;; *) return 0 ;; esac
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
      "    observe version interpreter LINE: the helper's version act" \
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
  rep "observe version interpreter $PYVERSION"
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
  RESULTS_WANT=${RESULTS:-/root/devlaunch-unitproof/$RUNID} RESULTS='' # prepare_run sets RESULTS once it has made the folder
  for _t in $TOOLS; do command -v "$_t" >/dev/null 2>&1 || refuse missing "$_t"; done
  check_python
  check_probe
  ROOT=''
  check_host
  check_accounts
  check_units
  results_parents_safe "$RESULTS_WANT" preflight || refuse results-parent "$RESULTS_WANT"
  [ ! -e "$RESULTS_WANT" ] && [ ! -L "$RESULTS_WANT" ] || refuse results-exists "$RESULTS_WANT"
  NONCE=$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')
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

# do_step: the internal step --run execs back into this script through the
# helper's open act, with the launcher's descriptors. It refuses unless every
# check there holds.
do_step() {
  PATH=/usr/sbin:/usr/bin:/sbin:/bin
  export PATH
  [ "$(id -u)" = 0 ] || refuse rehearse-step "not root: the step belongs to a run"
  case $S_RUN in /run/ataniq-unitproof.*) ;; *) refuse rehearse-step "RUN is not a proof run folder" ;; esac
  valid_abs "$S_RUN" && [ -d "$S_RUN" ] && [ ! -L "$S_RUN" ] && [ -f "$S_RUN/units" ] && [ "$(stat -c %u -- "$S_RUN")" = 0 ] || refuse rehearse-step "RUN is not this run's folder"
  case $S_RUNID in '' | *[!0-9]*) refuse rehearse-step "RUNID" ;; esac
  valid_user "$S_HU" && valid_user "$S_WU" && [ "$S_HU" != "$S_WU" ] || refuse rehearse-step "the accounts"
  case $S_NONCE in '' | *[!0-9a-f]*) refuse rehearse-step "NONCE" ;; esac
  for _d in 3 5; do
    case $(readlink "/proc/self/fd/$_d" 2>/dev/null) in socket:\[*) ;; *) refuse rehearse-step "descriptor $_d is not a socket" ;; esac
  done
  case $(readlink /proc/self/fd/4 2>/dev/null) in /dev/pts/[0-9]*) ;; *) refuse rehearse-step "descriptor 4 is not a slave" ;; esac
  case $(readlink /proc/self/fd/6 2>/dev/null) in /dev/ptmx | /dev/pts/ptmx) ;; *) refuse rehearse-step "descriptor 6 is not a master" ;; esac
  DRY=0 RUN=$S_RUN RUNID=$S_RUNID HU=$S_HU WU=$S_WU NONCE=$S_NONCE RESULTS=''
  LOG=$RUN/step.log
  derive_ids
  resolve_python
  rehearse_steps
}

case $MODE in
  dry) do_dry ;;
  self-test) do_selftest ;;
  run) do_run ;;
  rehearse-step) do_step ;;
esac
