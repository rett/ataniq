#!/bin/sh
# unitproof.sh: the dev launch unit proof. It proves, as root on the scratch
# machine, the system-manager and kernel behaviour the managed launch relies
# on and nobody has checked on a host: the go-file condition on a transient
# system unit, the fence, BindsTo=, the ptrace floor, a socket as the holder's
# standard input, and one rehearsal of the managed start's chain (pasta, the
# installed dev probe's pass-through step, bubblewrap) with stand-in programs
# at both ends. Every case is a fact the design marks "to verify" (N2 and N7
# of the design notes) and that the first dev start would otherwise find out.
# A second group of cases, network, proves the network limit of managed leads
# (policy provider-only/2 of internal/leadsandbox/sandboxnet; a test compares).
#
#   unitproof.sh --run --holder-user NAME --workload-user NAME [--results DIR]
#       [--group launch|network|all] [--dns-name NAME] [--tcp-target ADDRESS:PORT]
#       [--provider-host NAME] [--try-vsock]
#   unitproof.sh --dry [--holder-user NAME] [--workload-user NAME] [--results DIR]
#       [--group launch|network|all] [--dns-name NAME] [--tcp-target ADDRESS:PORT]
#       [--provider-host NAME] [--try-vsock]
#   unitproof.sh --self-test [--tree DIR]
#
# The groups. launch is the cases of N2 and N7, and what --run runs without
# --group. network is the cases of the network limit alone; all is both, in
# this order. --dry prints both groups without --group. --run needs --dns-name
# with the network group (the name of the one DNS query: there is no default)
# and takes --tcp-target there (a public IPv4 address and port to dial, which
# the filter should refuse; without it that case is skipped). An address that is
# not public, loopback, or an address in the documentation range of the resolver
# line's address (192.0.2.0/24) is a usage error. --provider-host NAME and
# --try-vsock add cases that are off without their option (see below).
# These four options belong to the network group only.
#
# What the network group sends, from the scratch machine. An empty datagram is
# one empty UDP datagram to port 9.
# - Both units, from each of the three places: an empty datagram to each address
#   of NET_TARGETS and one to 2001:db8::9, a documentation address. Eight of
#   NET_TARGETS are private or special-use addresses, which can lie on the local
#   network. The other four are documentation addresses: 192.0.2.1, 198.51.100.9,
#   203.0.113.9 and 192.0.2.53. The filter should stop them all, but the control
#   unit has no filter and really sends them, the IPv6 one where there is an IPv6
#   route.
# - The filtered unit, inside pasta and inside bubblewrap: UDP and TCP on both
#   loopback addresses, which stay inside the sandbox.
# - The filtered unit, inside bubblewrap only: one TCP dial of port 10053 of
#   127.0.0.1, where nothing listens inside, so it stays inside the sandbox. The
#   unit itself listens on that port of the host's 127.0.0.1, outside.
# - The filtered unit, inside bubblewrap only, all of it for the filter to stop:
#   one DNS query to 192.0.2.53, the resolver line's address, a TCP dial of port
#   853 of it, an empty datagram to the sandbox's own address and a TCP
#   dial of a listener there, and the --tcp-target dial if given. pasta copies
#   the own address from the host, and the report does not write it.
# net-raw opens two sockets and sends nothing. net-unpriv-port and
# net-egress-unit only read, on the host.
#
# Two parts of the limit are shown less directly. That a direct public TCP
# connection is refused is shown only by net-filter-proof: a filtered connect
# times out, and a time out does not say who dropped it. pasta gets the forward
# to the egress proxy, but no case connects through it without --provider-host.
#
# What two options add, from the filtered unit inside bubblewrap. Without its
# option a case sends, dials and opens nothing, and a "skip" line says so. The
# owner decides whether each option is used: no run uses one before the owner
# has said yes and the row of this script in AGENTS.md names what it sends.
# - --provider-host NAME: two connections, one after the other, through pasta's
#   forward to the host's egress proxy. The first asks it for one tunnel to port
#   443 of NAME. The proxy then looks NAME up and connects to that host. Nothing
#   is sent through the tunnel, which is closed at once. The proxy opens a tunnel
#   only to the hosts of internal/leadsandbox/sandboxnet/provider_hosts.go. The
#   second asks for port 443 of egress-refusal-check.invalid, a reserved name
#   that is on no list. The proxy must refuse it, before it looks any name up.
#   The first connection makes systemd start the egress service if it is not
#   running. The run leaves it running and does not stop it. A service that
#   refuses its start can end with its socket unit failed: the lines "observe
#   net-egress-socket" and "observe net-egress-service" show the state of both
#   units after the two requests.
# - --try-vsock: when the sandbox's vsock mode is local, and only then, one
#   connection request to port 9 of the hypervisor (CID 0) and, when that was
#   refused, one to the host (CID 2). The kernel should refuse both.
#
# Who runs what. --run is the lead's to run, as root, on the scratch machine
# only, never on the authority host or the AI host, and each run is logged to
# the drafts (never into the repository). Any other agent runs this script
# only with --dry or --self-test. --dry prints every step of --run with its
# exact command and starts nothing: it runs no program at all (not even id)
# and reads and writes no file; a value it cannot know is a name in capitals
# (HOLDER-USER, HOLDER-GROUP, WORKLOAD-USER, WORKLOAD-GROUP, WORKLOAD-UID,
# WORKLOAD-GID, RUNID, RUN, NONCE, PTS, DEV:INO, T-PID, PYTHON3-PATH,
# PASTA-PATH, BWRAP-PATH, DNS-NAME, TCP-ADDRESS, TCP-PORT, PROVIDER-HOST,
# W-PID). --self-test refuses root, runs id -u and plain text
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
# the workload account, inside the rehearsal's own unit and the two units of
# the network group. It writes no unit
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
# The planned cases of the group launch, in order; each prints one "case NAME
# pass DETAIL" or "case NAME fail REASON" line:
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
# The planned cases of the group network, in order. The three places are:
# outside (the unit's own process), pasta (inside pasta) and bwrap (inside pasta
# and bubblewrap, through the probe's pass-through step). Besides pass and fail
# a case can print "case NAME design point false: DETAIL": the script worked and
# the design does not hold.
#   net-control (provider-only/2): without the filter none of the datagrams to the denied IPv4 addresses fails with EPERM, in any place; without this the next cases prove nothing
#   net-filter-proof (provider-only/2): systemd holds exactly the two lists, no parent slice adds any, and the kernel has address filter programs on the unit's control group in both directions
#   net-filter-outside (provider-only/2): with the filter each datagram to a denied address fails with EPERM, outside pasta
#   net-filter-pasta (provider-only/2): the same inside pasta
#   net-filter-bwrap (provider-only/2): the same inside pasta and bubblewrap
#   net-loopback (provider-only/2): UDP and TCP work on both loopback addresses inside pasta and inside bubblewrap
#   net-ipv6 (provider-only/2): an IPv6 datagram fails with EPERM or ENETUNREACH, in all three places, and the control gets no EPERM where this unit gets one; an EPERM counts as the filter's only where the control's datagram was sent, and the line says so when no place has such an EPERM
#   net-dns-refused (provider-only/2): inside, resolv.conf is the policy's two lines and nothing else, and the one query fails with EPERM
#   net-raw (provider-only/2): inside pasta and bubblewrap, opening a packet socket and a raw IPv4 socket each fails with EPERM; one that opens is closed at once
#   net-loopback-other-port (provider-only/2): the unit listens on another port of the host's 127.0.0.1 than the egress proxy's, a TCP connect to that port of 127.0.0.1 inside fails with ECONNREFUSED, and the listener saw nothing: pasta forwards no such port; "connected" and "seen" are failures of their own, and without the listener the case fails as not-checked
#   net-unpriv-port (provider-only/2): the host's ip_unprivileged_port_start is above the egress proxy's port, so no unprivileged account can take that port; the value is not written
#   net-egress-unit (provider-only/2): the egress proxy's socket and service are loaded and have the listener, name, account and address lists of the install kit's units; these are the loaded settings, and whether the socket listens is not judged; the units are only read
#   net-tcp-public (provider-only/2): inside, a TCP connect to --tcp-target does not succeed: a time out or EPERM, and the line says which; without the option a "skip" line with the reason stands for the case
#   net-proxy-tunnel (provider-only/2), only with --provider-host: the egress proxy answers the request for a tunnel with status 200 and exactly one signature line, the policy's
#   net-proxy-refusal (provider-only/2), only with --provider-host: the egress proxy answers the request for a tunnel to a name that is not listed with status 403 and exactly one signature line, the policy's; status 200 is the failure "opened"
#   net-vsock (provider-only/2), only with --try-vsock: the sandbox's vsock mode is local, and the kernel refuses a connection to the hypervisor and to the host, or says that there is no transport to a hypervisor (ENODEV), and then the host is not asked
# Its observations: every errno (net-errno), what the kernel refused on the way
# out of the host meanwhile (net-discards), the kernel's programs
# (net-filter-programs) and port 853 of the resolver line's address
# (net-dns-853): nothing forwards that address, so a time out is expected. The
# next is a datagram to and a dial of the sandbox's own
# address, which is named nowhere (net-own-address). The last two are what
# systemd holds of the egress proxy's units (net-egress-socket and
# net-egress-service).
#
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

# The network limit, policy provider-only/2: the script's one copy of its lists and
# of what the network group sends to. One row or one value each, in the form
# systemctl show prints, so a test can read them.
NET_DENY4=0.0.0.0/0
NET_DENY6=::/0
NET_ALLOW='127.0.0.1/32 ::1/128'
# The private and other special-use ranges. Their one use is to refuse a
# --tcp-target that is not public: the policy denies every address.
NET_SPECIAL4='
0.0.0.0/8
10.0.0.0/8
100.64.0.0/10
168.63.129.16/32
169.254.0.0/16
172.16.0.0/12
192.0.0.0/24
192.168.0.0/16
198.18.0.0/15
224.0.0.0/4
240.0.0.0/4
'
# The denied addresses the cases send to: one in each of eight ranges of
# NET_SPECIAL4, then four documentation addresses, the last of them NET_DNS.
# None is a usual broadcast address; the one of 192.0.0.0/24 is not its .9, an
# anycast address; 168.63.129.16 is a range of one address.
NET_TARGETS='
10.0.0.9
100.64.0.9
169.254.0.9
172.16.0.9
192.0.0.19
192.168.0.9
198.18.0.9
168.63.129.16
192.0.2.1
198.51.100.9
203.0.113.9
192.0.2.53
'
NET_V6=2001:db8::9 # a documentation address
NET_LOOP=127.0.0.1,::1
NET_DNS=192.0.2.53 # the one nameserver inside: nothing answers there
NET_RESOLV_OPTIONS='options timeout:1 attempts:1' # the second line of resolv.conf
NET_OTHER_PORT=10053 # the unit listens on it at the host's 127.0.0.1; below the ports the kernel picks, so no other listener or dial here gets it
# pasta -T: a port inside, and the egress proxy's port on the host. Before the
# first port stands no address: pasta refuses a listening address with -T.
NET_FORWARD=21443:127.0.0.1/841
NET_HOST_PORT=${NET_FORWARD##*/}
NET_SIGNATURE='provider-only/2 tunnels=1550e2eae9352319' # the proxy's Ataniq-Egress line
NET_REFUSED_NAME=egress-refusal-check.invalid # the policy's refusal probe: on no list, and it resolves nowhere
NET_VSOCK=0,2,9 # the CIDs of the hypervisor and of the host, and the port asked for
# The egress proxy's units: what the install kit renders for the dev layout, in
# the form systemctl show prints. The service's list there is localhost,
# link-local, multicast and the private ranges. net-egress-unit reads them, and
# no systemctl call here starts, stops or resets them (the connection of
# --provider-host makes systemd start the service: see the header).
NET_EGRESS_SOCKET=ataniq-dev-render-egress.socket # hostlayout dev RenderEgressSocketUnit
NET_EGRESS_SERVICE=ataniq-dev-render-egress.service # hostlayout dev RenderEgressUnit
NET_EGRESS_NAME=ataniq-render-egress # the socket's FileDescriptorName
NET_EGRESS_USER=ataniq-render-egress-dev # hostlayout dev RenderEgressUser
NET_EGRESS_ALLOW=127.0.0.1/32
NET_EGRESS_DENY='127.0.0.0/8 ::1/128 169.254.0.0/16 fe80::/64 224.0.0.0/4 ff00::/8 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 100.64.0.0/10 fc00::/7'

ME=unitproof.sh
TOOLS='busctl systemctl journalctl python3 pasta bwrap stat ls cat grep sed awk tr cut head tail mkdir rm cp chmod chown mktemp date sleep id getent od readlink sha256sum'
VERSIONED='pasta bwrap'
# The cases a run reports, in order: the tally fails unless each of them
# reported pass or fail exactly once.
PLANNED='condition-accepted condition-failed-no-exec late-job-condition go-file-removed-running second-start-while-loaded bindsto-active-holder bindsto-stopping-holder bindsto-gone-holder bindsto-holder-ends-workload ptrace-floor handoff-socket-stdin pty-workload-stdio gate-connect-opath gate-peer gate-hook-group gate-eof pty-ctty-given-up pty-relay pty-hangup'
NET_PLANNED='net-control net-filter-proof net-filter-outside net-filter-pasta net-filter-bwrap net-loopback net-ipv6 net-dns-refused net-raw net-loopback-other-port net-unpriv-port net-egress-unit net-tcp-public net-proxy-tunnel net-proxy-refusal net-vsock'
# The waits and lives, in seconds. A wait checks first, then polls with
# sleep 1 up to its bound; a timeout is the case's fail.
WAIT_MAX=20 LIFE=60 BLOCK_SECONDS=10 HOLDER_LIFE=8 GATE_WAIT=90 CLOSE_WAIT=60 NET_WAIT=120
LATE_MAX=$((BLOCK_SECONDS + WAIT_MAX)) HOLDER_END_MAX=$((HOLDER_LIFE + WAIT_MAX))
SHOWPROPS=LoadState,ActiveState,SubState,Result,ConditionResult,InvocationID,Transient,FragmentPath,SourcePath,DropInPaths,MainPID,ControlGroup
NETPROPS=Id,InvocationID,MainPID,ControlGroup,Slice,IPAccounting,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,IPAddressDeny,IPAddressAllow,RestrictNetworkInterfaces
EGRESSPROPS=LoadState,ActiveState,Listen,FileDescriptorName,User,IPAddressDeny,IPAddressAllow,SocketBindDeny
SLICEPROPS=Id,Slice,IPAccounting,IPIngressFilterPath,IPEgressFilterPath,BPFProgram,IPAddressDeny,IPAddressAllow
# The values of a run. --dry and --self-test print the names in capitals.
DRY=1 RUNID=RUNID RUN=RUN LOG=/dev/null
HG=HOLDER-GROUP WG=WORKLOAD-GROUP WUID=WORKLOAD-UID WGID=WORKLOAD-GID
KEPT='' KEEP_UNIT='' RSETUP='' HF='' WF='' SF='' AF='' IN='' TR='' MF='' CONNECT_V='' NONCE=NONCE PYTHON3=PYTHON3-PATH PYVERSION=PYTHON-VERSION
START_RC=0 START_OUT='' SHOW='' JOBS='' WHY='' REPORTED='' FAILS=0 SIG_RC=2 HUID=HOLDER-UID
FO='' FP='' FB='' FD='' CO='' CP='' CB='' CD=''

say() { printf '%s\n' "$@"; }
usage() {
  printf '%s\n' "usage: $ME --run --holder-user NAME --workload-user NAME [--results DIR] [GROUP]" "       $ME --dry [--holder-user NAME] [--workload-user NAME] [--results DIR] [GROUP]" "       $ME --self-test [--tree DIR]" \
    "GROUP: --group launch|network|all, and with network or all --dns-name NAME (--run needs it) and [--tcp-target ADDRESS:PORT] [--provider-host NAME] [--try-vsock]" >&2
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
# valid_dns_name NAME: a host name of letters, digits and hyphens: labels of 1
# to 63 characters, 253 in all.
valid_dns_name() {
  case $1 in '' | .* | *. | *..* | -* | *- | *.-* | *-.* | *[!A-Za-z0-9.-]*) return 1 ;; esac
  [ "${#1}" -le 253 ] || return 1
  _dr=$1.
  while [ -n "$_dr" ]; do
    _dl=${_dr%%.*} _dr=${_dr#*.}
    [ "${#_dl}" -le 63 ] || return 1
  done
}
# ip4_words ADDRESS: the four numbers of a dotted IPv4 address, separated by
# spaces; status 1 for anything else. No program runs.
ip4_words() {
  _iw='' _in=0 _ir=$1.
  while [ -n "$_ir" ]; do
    _ip=${_ir%%.*} _ir=${_ir#*.} _in=$((_in + 1))
    case $_ip in '' | *[!0-9]* | 0?* | ????*) return 1 ;; esac
    [ "$_ip" -le 255 ] && [ "$_in" -le 4 ] || return 1
    _iw="$_iw$_ip "
  done
  [ "$_in" = 4 ] || return 1
  printf '%s' "${_iw% }"
}
# ip4_number A B C D: the address as a number. ip4_in ADDRESS PREFIX: whether
# the address lies in the prefix.
ip4_number() { printf '%s' $((($1 << 24) + ($2 << 16) + ($3 << 8) + $4)); }
ip4_in() {
  _ia=$(ip4_number $(ip4_words "$1")) _ib=$(ip4_number $(ip4_words "${2%/*}")) _is=$((32 - ${2#*/}))
  [ $((_ia >> _is)) -eq $((_ib >> _is)) ]
}
# valid_target ADDRESS:PORT: a dotted IPv4 address that lies in no range of
# NET_SPECIAL4, that is not loopback and not in the documentation range (the /24)
# of NET_DNS, and a port. Nothing answers in that range, so a dial there times
# out whether the filter works or not.
valid_target() {
  case $1 in *:*:* | *[!0-9.:]*) return 1 ;; *:*) ;; *) return 1 ;; esac
  case ${1#*:} in '' | 0* | ??????*) return 1 ;; esac
  [ "${1#*:}" -le 65535 ] && ip4_words "${1%:*}" >/dev/null || return 1
  case $1 in 127.*) return 1 ;; esac
  for _vp in $NET_SPECIAL4 "${NET_DNS%.*}.0/24"; do ! ip4_in "${1%:*}" "$_vp" || return 1; done
}

MODE='' HU='' WU='' RESULTS='' RESULTS_WANT='' TREE='' GROUP='' DNS_NAME='' TCP_TARGET='' PROVIDER_HOST='' TRY_VSOCK='' RUN_PLANNED=''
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
      --try-vsock) [ -z "$TRY_VSOCK" ] || usage; TRY_VSOCK=yes ;;
      --holder-user | --workload-user | --results | --tree | --group | --dns-name | --tcp-target | --provider-host)
        [ $# -ge 2 ] && [ -n "$2" ] || usage
        case $1 in
          --holder-user) [ -z "$HU" ] || usage; HU=$2 ;;
          --workload-user) [ -z "$WU" ] || usage; WU=$2 ;;
          --results) [ -z "$RESULTS" ] || usage; RESULTS=$2 ;;
          --group) [ -z "$GROUP" ] || usage; GROUP=$2 ;;
          --dns-name) [ -z "$DNS_NAME" ] || usage; DNS_NAME=$2 ;;
          --tcp-target) [ -z "$TCP_TARGET" ] || usage; TCP_TARGET=$2 ;;
          --provider-host) [ -z "$PROVIDER_HOST" ] || usage; PROVIDER_HOST=$2 ;;
          *) [ -z "$TREE" ] || usage; TREE=$2 ;;
        esac
        shift ;;
      *) usage ;;
    esac
    shift
  done
  [ -n "$MODE" ] || usage
  case $MODE in
    self-test) [ -z "$HU$WU$RESULTS$GROUP$DNS_NAME$TCP_TARGET$PROVIDER_HOST$TRY_VSOCK" ] || usage; GROUP=all ;;
    run) [ -n "$HU" ] && [ -n "$WU" ] || usage; [ -z "$TREE" ] || usage; GROUP=${GROUP:-launch} ;;
    dry) [ -z "$TREE" ] || usage; GROUP=${GROUP:-all} ;;
  esac
  case $GROUP in
    launch) [ -z "$DNS_NAME$TCP_TARGET$PROVIDER_HOST$TRY_VSOCK" ] || usage ;;
    network | all) [ "$MODE" != run ] || [ -n "$DNS_NAME" ] || usage ;;
    *) usage ;;
  esac
  [ -z "$DNS_NAME" ] || valid_dns_name "$DNS_NAME" || usage
  [ -z "$TCP_TARGET" ] || valid_target "$TCP_TARGET" || usage
  [ -z "$PROVIDER_HOST" ] || valid_dns_name "$PROVIDER_HOST" || usage
  # What the run must report: a case of the network group that needs an option
  # is not planned without it (its "skip" line says why).
  [ "$GROUP" = network ] || RUN_PLANNED=$PLANNED
  if [ "$GROUP" != launch ]; then
    for _a in $NET_PLANNED; do
      case $_a in
        net-tcp-public) [ -n "$TCP_TARGET" ] || continue ;;
        net-proxy-tunnel | net-proxy-refusal) [ -n "$PROVIDER_HOST" ] || continue ;;
        net-vsock) [ -n "$TRY_VSOCK" ] || continue ;;
      esac
      RUN_PLANNED="$RUN_PLANNED $_a"
    done
  fi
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

# --- the network program ---
# The same for the network group: a shell cannot record the errno of a datagram
# or ask the kernel for the programs of a control group. --run writes it to
# RUN/net.py. It is apart from the helper, which stays as small as it is. Its
# acts: probe (what one place sends, dials and asks, as the workload account),
# drive (the main process of a unit: one probe for each place, in turn) and
# query (root's one bpf query). It writes "KEY VALUE" fact lines only.
NET_PY='
import os
import sys
import socket
import select
import errno
import struct

LIFE = 60
UDP_PORT = 9
UDP_SETTLE = 0.5
LOOP_WAIT = 2
DIAL_WAIT = 5
DNS_WAIT = 10
TUNNEL_WAIT = 8
HEAD_MAX = 1024
EGRESS_HEADER = b"Ataniq-Egress"
VSOCK_MODE = "/proc/sys/net/vsock/ns_mode"
SYS_BPF = {"x86_64": 321, "aarch64": 280}
CMD_PROG_QUERY = 16
CMD_PROG_GET_FD_BY_ID = 13
CMD_OBJ_GET_INFO = 15
ATTACH = (("ingress", 0), ("egress", 1))
QUERY_ATTR_SIZE = 64
GET_ID_ATTR_SIZE = 16
INFO_ATTR_SIZE = 16
PROG_INFO_SIZE = 80
MAX_PROGRAMS = 16


def note(path, text):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o644)
    try:
        os.write(fd, (text + "\n").encode("latin-1", "replace"))
    finally:
        os.close(fd)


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


def why(err):
    # The name of an error: its errno, or timeout for a wait of ours that ended.
    if err.errno is not None:
        return errno.errorcode.get(err.errno, "errno-" + str(err.errno))
    return "timeout" if isinstance(err, socket.timeout) else type(err).__name__


def new_socket(addr, kind):
    return socket.socket(socket.AF_INET6 if ":" in addr else socket.AF_INET, kind)


def send_empty(addr):
    # One empty datagram to port 9, from a socket of its own that is not
    # connected: sent, or the errno of the send.
    try:
        with new_socket(addr, socket.SOCK_DGRAM) as s:
            s.sendto(b"", (addr, UDP_PORT))
        return "sent"
    except OSError as err:
        return why(err)


def dial(addr, port, wait):
    try:
        with new_socket(addr, socket.SOCK_STREAM) as s:
            s.settimeout(wait)
            s.connect((addr, port))
        return "connected"
    except OSError as err:
        return why(err)


def dial_self(addr, wait):
    # A listener of this process on ADDR, dialled by this process.
    try:
        with new_socket(addr, socket.SOCK_STREAM) as srv:
            srv.bind((addr, 0))
            srv.listen(1)
            return dial(addr, srv.getsockname()[1], wait)
    except OSError as err:
        return why(err)


def udp_self(addr):
    try:
        with new_socket(addr, socket.SOCK_DGRAM) as a, new_socket(addr, socket.SOCK_DGRAM) as b:
            a.bind((addr, 0))
            a.settimeout(LOOP_WAIT)
            b.sendto(b"loop", a.getsockname())
            return "ok" if a.recv(16) == b"loop" else "wrong"
    except OSError as err:
        return why(err)


def within(addr, prefixes):
    number = int.from_bytes(socket.inet_aton(addr), "big")
    for prefix in prefixes:
        net, bits = prefix.split("/")
        shift = 32 - int(bits)
        if number >> shift == int.from_bytes(socket.inet_aton(net), "big") >> shift:
            return True
    return False


def do_udp(facts, value):
    for addr in value.split(","):
        note(facts, "udp " + addr + " " + send_empty(addr))
    # An accepted datagram goes on to pasta: give it the time to send.
    select.select([], [], [], UDP_SETTLE)


def do_v6(facts, value):
    note(facts, "v6 " + value + " " + send_empty(value))


def do_loop(facts, value):
    for addr in value.split(","):
        tcp = dial_self(addr, LOOP_WAIT)
        note(facts, "loop " + addr + " udp=" + udp_self(addr) + " tcp=" + ("ok" if tcp == "connected" else tcp))


def do_own(facts, value):
    # own=VIA,PREFIX...: the address this place would leave from (connecting a
    # datagram socket sends nothing), dialled from here. pasta copies it from
    # the host, so it is not written down: only whether a PREFIX holds it.
    words = value.split(",")
    try:
        with new_socket(words[0], socket.SOCK_DGRAM) as s:
            s.connect((words[0], UDP_PORT))
            own = s.getsockname()[0]
    except OSError as err:
        note(facts, "own none=" + why(err))
        return
    denied = "yes" if within(own, words[1:]) else "no"
    note(facts, "own denied=" + denied + " udp=" + send_empty(own) + " tcp=" + dial_self(own, DIAL_WAIT))


def do_dns(facts, value):
    # dns=SERVER,NAME: one question of type A, sent once, and its answer. The
    # resolver file is noted whole, with | for the end of each line.
    server, name = value.split(",")
    try:
        note(facts, "resolv " + slurp("/etc/resolv.conf").replace("\n", "|"))
    except OSError as err:
        note(facts, "resolv " + why(err))
    ident = os.urandom(2)
    query = ident + struct.pack(">HHHHH", 0x0100, 1, 0, 0, 0)
    for label in name.split("."):
        query += bytes([len(label)]) + label.encode("ascii")
    query += b"\x00" + struct.pack(">HH", 1, 1)
    try:
        with new_socket(server, socket.SOCK_DGRAM) as s:
            s.connect((server, 53))
            s.settimeout(DNS_WAIT)
            s.send(query)
            reply = s.recv(4096)
        if len(reply) >= 12 and reply[0:2] == ident and reply[2] & 0x80:
            note(facts, "dns rcode=" + str(reply[3] & 15) + " answers=" + str(int.from_bytes(reply[6:8], "big")))
        else:
            note(facts, "dns not-an-answer")
    except OSError as err:
        note(facts, "dns " + why(err))


def do_raw(facts, value):
    # raw=LABEL,...: opens each raw socket and closes it at once. Nothing is
    # bound, sent or received.
    kinds = {"packet": (socket.AF_PACKET, 0), "ipv4": (socket.AF_INET, socket.IPPROTO_RAW)}
    for label in value.split(","):
        family, proto = kinds[label]
        try:
            socket.socket(family, socket.SOCK_RAW, proto).close()
            note(facts, "raw " + label + " opened")
        except OSError as err:
            note(facts, "raw " + label + " " + why(err))


def do_dial(facts, value):
    label, addr, port = value.split(",")
    note(facts, "dial " + label + " " + dial(addr, int(port), DIAL_WAIT))


def read_head(s, end):
    # The head of the proxy answer, read one byte at a time so that nothing
    # behind it is taken, or None and a word that says why there is none.
    head = b""
    while not head.endswith(b"\r\n\r\n"):
        left = end - os.times().elapsed
        if len(head) >= HEAD_MAX:
            return None, "head-too-long"
        if left <= 0:
            return None, "timeout"
        s.settimeout(left)
        byte = s.recv(1)
        if not byte:
            return None, "head-unended"
        head += byte
    return head, ""


def do_tunnel(facts, value):
    # tunnel=FACT,ADDR,PORT,NAME: one connection to the egress proxy, one request
    # for a tunnel to port 443 of NAME, and the head of the answer, all within
    # TUNNEL_WAIT. Then the connection is closed: nothing goes through the
    # tunnel. The head is judged as sandboxnet.CheckSignedAnswer does, and only
    # its status and its signature lines are noted, as FACT and FACT-signature,
    # never NAME.
    fact, addr, port, name = value.split(",")
    target = name + ":443"
    end = os.times().elapsed + TUNNEL_WAIT
    try:
        with new_socket(addr, socket.SOCK_STREAM) as s:
            s.settimeout(TUNNEL_WAIT)
            s.connect((addr, int(port)))
            s.sendall(("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n").encode("ascii"))
            head, reason = read_head(s, end)
    except OSError as err:
        head, reason = None, why(err)
    if head is None:
        note(facts, fact + " " + reason)
        return
    lines = head[:-4].split(b"\r\n")
    if any(c < 32 and c != 9 or c == 127 for line in lines for c in line):
        note(facts, fact + " head-control-byte")
        return
    code = lines[0][9:12]
    if lines[0][:9] != b"HTTP/1.1 " or len(code) != 3 or not code.isdigit() or lines[0][12:13] not in (b"", b" "):
        note(facts, fact + " not-http")
        return
    for line in lines[1:]:
        key, colon, text = line.partition(b":")
        if colon and key == EGRESS_HEADER:
            note(facts, fact + "-signature " + text.removeprefix(b" ").decode("latin-1"))
    note(facts, fact + " status=" + code.decode("ascii"))


def ask_vsock(cid, port):
    # One non-blocking connect of a new vsock socket, closed at once.
    try:
        s = socket.socket(socket.AF_VSOCK, socket.SOCK_STREAM)
    except OSError as err:
        return "no-socket-" + why(err)
    with s:
        s.setblocking(False)
        try:
            s.connect((cid, port))
            return "connected"
        except OSError as err:
            return why(err)


def do_vsock(facts, value):
    # vsock=HYPERVISOR,HOST,PORT: no socket is made unless the mode of this
    # network namespace is exactly local, and the host is asked only when the
    # hypervisor was refused with ENETUNREACH.
    hypervisor, host, port = [int(w) for w in value.split(",")]
    try:
        mode = slurp(VSOCK_MODE).removesuffix("\n")
    except OSError as err:
        note(facts, "vsock-mode " + why(err))
        return
    if mode != "local":
        note(facts, "vsock-mode " + ("global" if mode == "global" else "unknown"))
        return
    note(facts, "vsock-mode local")
    answer = ask_vsock(hypervisor, port)
    note(facts, "vsock hypervisor " + answer)
    if answer == "ENETUNREACH":
        note(facts, "vsock host " + ask_vsock(host, port))


DOES = {
    "udp": do_udp,
    "v6": do_v6,
    "loop": do_loop,
    "own": do_own,
    "dns": do_dns,
    "raw": do_raw,
    "dial": do_dial,
    "tunnel": do_tunnel,
    "vsock": do_vsock,
}


def act_probe(args):
    # probe FACTS KEY=VALUE...: what one place does, in the order given.
    for word in args[1:]:
        key, value = word.split("=", 1)
        DOES[key](args[0], value)


def discards():
    # OutDiscards of the network namespace this process is in: the kernel adds
    # one for a datagram it refuses on the way out, whoever sent it.
    try:
        rows = [l.split() for l in slurp("/proc/net/snmp").split("\n") if l.startswith("Ip: ")]
        return rows[1][rows[0].index("OutDiscards")]
    except (OSError, ValueError, IndexError):
        return "unknown"


def act_drive(args):
    # drive PREFIX LISTEN --chain LABEL COMMAND... [--chain LABEL COMMAND...]:
    # the main process of a unit. It runs each chain as a child, one after the
    # other, with its output in PREFIX-LABEL.out, and notes its exit status and
    # the discards of the host before and after it. LISTEN is the ADDRESS:PORT
    # it listens on meanwhile, or none.
    prefix, listen = args[0], args[1]
    facts = prefix + "-drive"
    srv = None
    if listen != "none":
        addr, port = listen.rsplit(":", 1)
        try:
            srv = new_socket(addr, socket.SOCK_STREAM)
            srv.bind((addr, int(port)))
            srv.listen(4)
            note(facts, "listener yes")
        except OSError as err:
            srv = None
            note(facts, "listener " + why(err))
    chains = []
    for word in args[2:]:
        if word == "--chain":
            chains.append([])
        else:
            chains[-1].append(word)
    for chain in chains:
        before = discards()
        pid = os.fork()
        if pid == 0:
            try:
                out = os.open(prefix + "-" + chain[0] + ".out", os.O_WRONLY | os.O_CREAT | os.O_APPEND, 0o644)
                os.dup2(out, 1)
                os.dup2(out, 2)
                os.execv(chain[1], chain[1:])
            finally:
                os._exit(127)
        _pid, status = os.waitpid(pid, 0)
        code = str(os.waitstatus_to_exitcode(status))
        note(facts, "chain " + chain[0] + " exit=" + code + " before=" + before + " after=" + discards())
    if srv is not None:
        ready, _w, _x = select.select([srv], [], [], 0)
        note(facts, "listener-seen " + ("yes" if ready else "no"))
    note(facts, "done")
    select.select([], [], [], LIFE)


def act_query(args):
    # query CGROUP: root asks the kernel which programs are attached to the
    # control group itself, for both directions, as netproof does (its
    # query_linux.go has the layouts): BPF_PROG_QUERY with flags 0, then the
    # type, id, tag and name of each program. It attaches and changes nothing.
    import ctypes

    libc = ctypes.CDLL(None, use_errno=True)
    machine = os.uname().machine
    if machine not in SYS_BPF:
        print("query machine-" + machine)
        return

    def bpf(cmd, attr):
        got = libc.syscall(ctypes.c_long(SYS_BPF[machine]), ctypes.c_long(cmd), attr, ctypes.c_long(len(attr)))
        if got < 0:
            raise OSError(ctypes.get_errno(), "bpf")
        return got

    try:
        cg = os.open("/sys/fs/cgroup" + args[0], os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW)
        os.stat("cgroup.controllers", dir_fd=cg)  # only cgroup2 has this file
    except OSError as err:
        print("query cgroup-" + why(err))
        return
    for name, kind in ATTACH:
        try:
            ids = ctypes.create_string_buffer(4 * MAX_PROGRAMS)
            attr = ctypes.create_string_buffer(QUERY_ATTR_SIZE)
            struct.pack_into("=IIIIQI", attr, 0, cg, kind, 0, 0, ctypes.addressof(ids), MAX_PROGRAMS)
            bpf(CMD_PROG_QUERY, attr)
            flags = struct.unpack_from("=I", attr, 12)[0]
            count = struct.unpack_from("=I", attr, 24)[0]
            print(name + " count=" + str(count) + " flags=" + str(flags))
            for ident in struct.unpack_from("=" + str(min(count, MAX_PROGRAMS)) + "I", ids, 0):
                attr = ctypes.create_string_buffer(GET_ID_ATTR_SIZE)
                struct.pack_into("=I", attr, 0, ident)
                fd = bpf(CMD_PROG_GET_FD_BY_ID, attr)
                try:
                    info = ctypes.create_string_buffer(PROG_INFO_SIZE)
                    attr = ctypes.create_string_buffer(INFO_ATTR_SIZE)
                    struct.pack_into("=IIQ", attr, 0, fd, PROG_INFO_SIZE, ctypes.addressof(info))
                    bpf(CMD_OBJ_GET_INFO, attr)
                finally:
                    os.close(fd)
                of_type, own_id = struct.unpack_from("=II", info, 0)
                label = info.raw[64:80].split(b"\x00")[0].decode("latin-1")
                print(name + "-program id=" + str(own_id) + " type=" + str(of_type) + " tag=" + info.raw[8:16].hex() + " name=" + label)
        except OSError as err:
            print(name + " error=" + why(err))


ACTS = {"probe": act_probe, "drive": act_drive, "query": act_query}
if len(sys.argv) < 3 or sys.argv[1] not in ACTS:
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
# --- the network group: the lists in the bus's form, and what is judged ---

# net_bus_words PREFIX...: the prefixes as busctl takes an a(iayu): the count,
# then for each the address family (2 is IPv4, 10 IPv6), the number of address
# bytes, the bytes and the prefix length.
net_bus_words() {
  printf '%s' $#
  for _nb; do
    case $_nb in
      ::/0) printf ' %s' 10 16 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 ;;
      ::1/128) printf ' %s' 10 16 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 1 128 ;;
      *) printf ' %s' 2 4 $(ip4_words "${_nb%/*}") "${_nb#*/}" ;;
    esac
  done
}
# commas WORD...: the words with commas between them.
commas() {
  _cs=''
  for _cw; do _cs="$_cs${_cs:+,}$_cw"; done
  printf '%s' "$_cs"
}
# same_set "A..." "B...": the two lists hold the same words, whatever the order;
# the words of B are all different.
same_set() {
  _sa=0 _sb=0
  for _x in $1; do _sa=$((_sa + 1)); done
  for _x in $2; do
    _sb=$((_sb + 1))
    case " $1 " in *" $_x "*) ;; *) return 1 ;; esac
  done
  [ "$_sa" = "$_sb" ]
}

# The facts of the network group: FO, FP and FB are what the filtered unit's
# probes wrote outside, in pasta and in bwrap, CO, CP and CB the control unit's,
# FD and CD what the main process of each unit wrote.

# judge_net_control CO CP CB: the control: no datagram to a denied IPv4 address
# failed with EPERM without the filter, in any place. Any other error is not
# the filter's and is named. judge_net_ipv6 judges the control's IPv6 datagram.
judge_net_control() {
  _pc=outside _ot=''
  for _pf; do
    for _a in $NET_TARGETS; do
      _r=$(fline "$_pf" udp "$_a")
      case $_r in
        '') say "fail facts-missing"; return 0 ;;
        EPERM) say "fail control-eperm $_pc $_a: something else than the filter refuses it, so the filter cases prove nothing"; return 0 ;;
        sent) ;;
        *) _ot="$_ot $_pc:$_a=$_r" ;;
      esac
    done
    case $_pc in outside) _pc=pasta ;; *) _pc=bwrap ;; esac
  done
  say "pass no-eperm${_ot:+, not sent for another reason:$_ot}"
}
# net_later PLACE N DRIVE: what became of N datagrams PLACE's kernel accepted:
# pasta sends them again from a socket of its own, in the same unit, and a
# refusal there is counted by the host's kernel (a count of the whole host).
net_later() {
  if [ "$1" = outside ]; then say "no filter refused them"; return 0; fi
  _lb=$(tok "$(fline "$3" chain "$1")" before) _la=$(tok "$(fline "$3" chain "$1")" after)
  is_num "$_lb" && is_num "$_la" || { say "whether they were dropped later is unknown"; return 0; }
  if [ $((_la - _lb)) -ge "$2" ]; then
    say "dropped later: the host refused $((_la - _lb)) on the way out for $2 accepted inside"
  else
    say "not seen dropped later: the host refused $((_la - _lb)) on the way out for $2 accepted inside"
  fi
}
# judge_net_filter PLACE FACTS CONTROL DRIVE: with the filter each datagram to a
# denied address failed with EPERM in PLACE, and the control's did not. One that
# was sent makes the design point false. One that failed with another error (an
# EACCES of a broadcast address, no route) never met the filter: not checked.
judge_net_filter() {
  _sn=0 _st='' _ot=''
  for _a in $NET_TARGETS; do
    _r=$(fline "$2" udp "$_a")
    case $_r in
      '') say "fail facts-missing"; return 0 ;;
      EPERM) ;;
      sent) _sn=$((_sn + 1)) _st="$_st $_a" ;;
      *) _ot="$_ot $_a=$_r" ;;
    esac
  done
  if [ "$_sn" != 0 ]; then say "false accepted in $1:$_st; $(net_later "$1" "$_sn" "$4")"; return 0; fi
  [ -z "$_ot" ] || { say "fail not-checked$_ot"; return 0; }
  for _a in $NET_TARGETS; do
    case $(fline "$3" udp "$_a") in
      '') say "fail control-missing $_a"; return 0 ;;
      EPERM) say "fail control-eperm $_a"; return 0 ;;
    esac
  done
  say "pass eperm"
}
# judge_net_loopback FP FB: UDP and TCP work on both loopback addresses inside.
judge_net_loopback() {
  _pc=pasta
  for _pf; do
    for _a in ${NET_LOOP%,*} ${NET_LOOP#*,}; do
      _r=$(fline "$_pf" loop "$_a")
      [ -n "$(tok "$_r" udp)" ] && [ -n "$(tok "$_r" tcp)" ] || { say "fail facts-missing"; return 0; }
      [ "$_r" = "udp=ok tcp=ok" ] || { say "fail $_pc $_a $_r"; return 0; }
    done
    _pc=bwrap
  done
  say "pass loopback"
}
# judge_net_ipv6 FO FP FB CO CP CB: with the filter the IPv6 datagram failed
# with EPERM or ENETUNREACH in each place; one that was sent makes the design
# point false. An EPERM counts as the filter's only where the control's datagram
# was sent: an EPERM of the control fails the case, and any other error of it is
# named. ENETUNREACH means no IPv6 route there, so the datagram never met the
# rule. A pass without an EPERM that counts says so. A control result that is
# not one plain word is no result.
judge_net_ipv6() {
  _pc=outside _ot='' _st='' _wr=''
  for _pf in "$1" "$2" "$3"; do
    _r=$(fline "$_pf" v6 "$NET_V6")
    case $_r in
      '') say "fail facts-missing"; return 0 ;;
      EPERM | ENETUNREACH) ;;
      sent) _st="$_st $_pc" ;;
      *) _wr="$_wr $_pc=$_r" ;;
    esac
    _ot="$_ot $_pc=$_r"
    case $_pc in outside) _pc=pasta ;; *) _pc=bwrap ;; esac
  done
  [ -z "$_st" ] || { say "false IPv6 accepted in:$_st"; return 0; }
  [ -z "$_wr" ] || { say "fail not-checked$_wr"; return 0; }
  _pc=outside _cn='' _ne=', IPv6 rule not exercised'
  for _pf in "$4" "$5" "$6"; do
    _r=$(fline "$_pf" v6 "$NET_V6")
    case $_r in '' | *[!A-Za-z0-9_-]*) say "fail control-missing $_pc"; return 0 ;; esac
    case "$_ot " in
      *" $_pc=EPERM "*)
        case $_r in
          EPERM) say "fail control-eperm $_pc"; return 0 ;;
          sent) _ne='' ;;
          *) _cn="$_cn $_pc=$_r" ;;
        esac ;;
    esac
    case $_pc in outside) _pc=pasta ;; *) _pc=bwrap ;; esac
  done
  say "pass$_ot${_cn:+, control not sent in:$_cn}$_ne"
}
# judge_net_dns FB: inside, resolv.conf is the policy's two lines and nothing
# else, and the one query was refused with EPERM. An answer makes the design
# point false.
judge_net_dns() {
  _r=$(fv "$1" resolv) _dn=$(fv "$1" dns)
  [ -n "$_r" ] && [ -n "$_dn" ] || { say "fail facts-missing"; return 0; }
  [ "$_r" = "nameserver $NET_DNS|$NET_RESOLV_OPTIONS|" ] || { say "fail resolv-conf $_r"; return 0; }
  case $_dn in
    EPERM) say "pass EPERM" ;;
    rcode=*) say "false the query was answered: $_dn" ;;
    *) say "fail $_dn" ;;
  esac
}
# judge_net_raw FB: inside, both raw sockets were refused with EPERM. One that
# opened makes the design point false.
judge_net_raw() {
  _st='' _ot=''
  for _a in packet ipv4; do
    _r=$(fline "$1" raw "$_a")
    case $_r in
      '') say "fail facts-missing"; return 0 ;;
      EPERM) ;;
      opened) _st="$_st $_a" ;;
      *) _ot="$_ot $_a=$_r" ;;
    esac
  done
  [ -z "$_st" ] || { say "false a raw socket opened:$_st"; return 0; }
  [ -z "$_ot" ] || { say "fail not-refused-with-eperm$_ot"; return 0; }
  say "pass EPERM"
}
# judge_net_other_port FB FD: while the unit listened on NET_OTHER_PORT of the
# host's 127.0.0.1, a connect to that port of 127.0.0.1 inside was refused with
# ECONNREFUSED and the listener saw nothing. One that worked, or that the listener
# saw, means that pasta forwards more of the host's loopback than the proxy's
# port. Without the listener the refusal shows nothing: not checked.
judge_net_other_port() {
  _r=$(fline "$1" dial loopback-other) _ls=$(fv "$2" listener) _se=$(fv "$2" listener-seen)
  [ -n "$_r" ] && [ -n "$_ls" ] || { say "fail facts-missing"; return 0; }
  [ "$_ls" = yes ] || { say "fail not-checked listener=$_ls connect=$_r"; return 0; }
  case $_r:$_se in
    *:) say "fail facts-missing" ;;
    connected:*) say "fail connected: port $NET_OTHER_PORT of loopback takes a connection inside, listener seen=$_se" ;;
    *:yes) say "fail seen: the listener on the host's loopback got a connection, connect=$_r" ;;
    ECONNREFUSED:no) say "pass ECONNREFUSED listener=yes seen=no" ;;
    *) say "fail $_r" ;;
  esac
}
# floor_ok VALUE PORT: the rule of sandboxnet.CheckPortFloor (a test runs both):
# 0 when VALUE, the bytes of ip_unprivileged_port_start, is a decimal of 1 to 5
# digits, with at most one line feed after it, that is greater than PORT; 1 when
# it is another text; 2 when it is not greater. [ compares decimals: $((...))
# would read 00842 as octal.
floor_ok() {
  _fl=${1%"$NL"}
  case $_fl in '' | *[!0-9]* | ??????*) return 1 ;; esac
  [ "$_fl" -gt "$2" ] || return 2
}
# judge_net_floor READING: no unprivileged account can bind the egress proxy's
# port on the host. READING is the file's bytes with a dot after them, because
# $(...) drops line feeds at the end. No verdict holds the value.
judge_net_floor() {
  case $1 in '' | .) say "fail facts-missing"; return 0 ;; esac
  floor_ok "${1%.}" "$NET_HOST_PORT"
  case $? in
    0) say "pass above port $NET_HOST_PORT" ;;
    2) say "fail floor-low: an unprivileged account can bind port $NET_HOST_PORT" ;;
    *) say "fail floor-unread: not a decimal of 1 to 5 digits" ;;
  esac
}
# judge_net_egress SOCKET SERVICE: the shows of the egress proxy's two units:
# both are loaded; the socket has the one listener, the name and the lists; the
# service has the account and the deny list. These are settings: whether the
# socket listens is not judged.
judge_net_egress() {
  _ew=socket
  for SHOW in "$1" "$2"; do
    has_key LoadState || { say "fail facts-missing"; return 0; }
    [ "$(field LoadState)" = loaded ] || { say "fail not-installed $_ew"; return 0; }
    _ew=service
  done
  SHOW=$1
  for _k in Listen FileDescriptorName IPAddressDeny IPAddressAllow; do has_key "$_k" || { say "fail facts-missing"; return 0; }; done
  _r=$(printf '%s\n' "$1" | sed -n 's/^Listen=//p') _ew=${NET_FORWARD##*:}
  [ "$_r" = "${_ew%/*}:${_ew#*/} (Stream)" ] || { say "fail socket-listen $(printf '%s' "$_r" | tr '\n' ' ')"; return 0; }
  [ "$(field FileDescriptorName)" = "$NET_EGRESS_NAME" ] || { say "fail socket-name $(field FileDescriptorName)"; return 0; }
  same_set "$(field IPAddressDeny)" "$NET_DENY4 $NET_DENY6" || { say "fail socket-deny-list $(field IPAddressDeny)"; return 0; }
  same_set "$(field IPAddressAllow)" "$NET_EGRESS_ALLOW" || { say "fail socket-allow-list $(field IPAddressAllow)"; return 0; }
  SHOW=$2
  for _k in User IPAddressDeny; do has_key "$_k" || { say "fail facts-missing"; return 0; }; done
  [ "$(field User)" = "$NET_EGRESS_USER" ] || { say "fail service-user $(field User)"; return 0; }
  same_set "$(field IPAddressDeny)" "$NET_EGRESS_DENY" || { say "fail service-deny-list $(field IPAddressDeny)"; return 0; }
  say "pass both units' settings"
}
# judge_net_tcp TARGET FB: the dial of --tcp-target did not succeed. Without
# one: skip REASON.
judge_net_tcp() {
  [ -n "$1" ] || { say "skip no --tcp-target was given, so no public address was dialled"; return 0; }
  _r=$(fline "$2" dial public)
  case $_r in
    '') say "fail facts-missing" ;;
    timeout | EPERM) say "pass $_r" ;;
    connected) say "false connected to a public address" ;;
    *) say "fail $_r" ;;
  esac
}
# judge_net_tunnel NAME FB FACT STATUS: the egress proxy answered the request for
# a tunnel that the program noted as FACT with STATUS and exactly one signature
# line, the policy's. A 200 where STATUS is another has a word of its own: the
# proxy opened a name that is not listed. NAME is the value of --provider-host.
# Without it: skip REASON. No verdict holds NAME.
judge_net_tunnel() {
  [ -n "$1" ] || { say "skip no --provider-host was given, so no tunnel was asked for"; return 0; }
  _r=$(fv "$2" "$3")
  case $_r in
    '') say "fail facts-missing"; return 0 ;;
    "status=$4") ;;
    status=200) say "fail opened: the proxy opened a tunnel to a name that is not listed"; return 0 ;;
    *) say "fail $_r"; return 0 ;;
  esac
  case $(printf '%s\n' "$2" | grep -c "^$3-signature ") in
    0) say "fail no-signature" ;;
    1) if [ "$(fv "$2" "$3-signature")" = "$NET_SIGNATURE" ]; then say "pass $_r with the policy's signature"; else say "fail other-signature"; fi ;;
    *) say "fail repeated-signature" ;;
  esac
}
# judge_net_vsock TRY FB: the sandbox's vsock mode is local, and the kernel
# refused the hypervisor and the host with ENETUNREACH, or has no transport to a
# hypervisor (ENODEV, an answer about the hypervisor only). A request that left
# makes the design point false. Without the option: skip REASON.
judge_net_vsock() {
  [ -n "$1" ] || { say "skip no --try-vsock was given, so no vsock connection was asked for"; return 0; }
  _r=$(fv "$2" vsock-mode)
  case $_r in
    '') say "fail facts-missing"; return 0 ;;
    local) ;;
    *) say "fail vsock-mode $_r"; return 0 ;;
  esac
  for _a in hypervisor host; do
    _r=$(fline "$2" vsock "$_a")
    case $_a:$_r in
      *:) say "fail facts-missing"; return 0 ;;
      *:ENETUNREACH) ;;
      hypervisor:ENODEV) say "pass no transport to a hypervisor, so the host was not asked"; return 0 ;;
      *:connected | *:EINPROGRESS) say "false a vsock request left the sandbox, to the $_a: $_r"; return 0 ;;
      *) say "fail $_a $_r"; return 0 ;;
    esac
  done
  say "pass hypervisor and host refused"
}
# filter_paths_reason: empty when the show in SHOW sets no filter path and no
# program of its own; else a reason. systemctl leaves out an empty BPFProgram.
filter_paths_reason() {
  for _k in IPIngressFilterPath IPEgressFilterPath; do has_key "$_k" || { say facts-missing; return 0; }; done
  [ -z "$(field IPIngressFilterPath)$(field IPEgressFilterPath)$(field BPFProgram)" ] || say own-program
}
# judge_net_lists UNIT SHOW: the unit's own settings: exactly the two lists, no
# accounting, no program or interface filter of another kind (each would be
# counted as an address filter), and a running main process in system.slice.
judge_net_lists() {
  SHOW=$2
  for _k in Id InvocationID MainPID ControlGroup Slice IPAccounting IPAddressDeny IPAddressAllow; do has_key "$_k" || { say "fail facts-missing"; return 0; }; done
  [ "$(field Id)" = "$1" ] && [ "$(field Slice)" = system.slice ] && [ "$(field ControlGroup)" = "/system.slice/$1" ] || { say "fail other-unit"; return 0; }
  case $(field MainPID):$(field InvocationID) in 0:* | :* | *: | *[!0-9a-f:]*) say "fail not-running"; return 0 ;; esac
  same_set "$(field IPAddressDeny)" "$NET_DENY4 $NET_DENY6" || { say "fail deny-list $(field IPAddressDeny)"; return 0; }
  same_set "$(field IPAddressAllow)" "$NET_ALLOW" || { say "fail allow-list $(field IPAddressAllow)"; return 0; }
  [ "$(field IPAccounting)" = no ] || { say "fail accounting"; return 0; }
  case $(field RestrictNetworkInterfaces) in '' | '~') ;; *) say "fail interface-filter"; return 0 ;; esac
  _pr=$(filter_paths_reason)
  if [ -n "$_pr" ]; then say "fail $_pr"; else say "pass lists"; fi
}
# judge_net_slice NAME PARENT SHOW: a parent slice of the unit sets no address
# list, filter path or program.
judge_net_slice() {
  SHOW=$3
  for _k in Id Slice IPAddressDeny IPAddressAllow; do has_key "$_k" || { say "fail facts-missing"; return 0; }; done
  [ "$(field Id)" = "$1" ] && [ "$(field Slice)" = "$2" ] || { say "fail other-slice $1"; return 0; }
  [ -z "$(field IPAddressDeny)$(field IPAddressAllow)" ] || { say "fail slice-list $1"; return 0; }
  _pr=$(filter_paths_reason)
  case $_pr in '') say "pass slice" ;; facts-missing) say "fail facts-missing" ;; *) say "fail slice-program $1" ;; esac
}
# judge_net_programs QUERY: the kernel names at least one program on the control
# group in each direction, as many as it counts, each of type 8 (cgroup_skb, the
# type of systemd's address filter) with an id.
judge_net_programs() {
  [ -n "$1" ] || { say "fail facts-missing"; return 0; }
  case $1 in query\ *) say "fail query $(fv "$1" query)"; return 0 ;; esac
  _pd=''
  for _dir in ingress egress; do
    _r=$(fv "$1" "$_dir")
    [ -n "$_r" ] || { say "fail facts-missing"; return 0; }
    _er=$(printf '%s\n' "$1" | awk -v d="$_dir" '$1 == d && $2 ~ /^error=/ { print substr($2, 7); exit }')
    [ -z "$_er" ] || { say "fail query-$_dir $_er"; return 0; }
    _pn=$(tok "$_r" count)
    is_num "$_pn" || { say "fail facts-missing"; return 0; }
    [ "$_pn" != 0 ] || { say "fail program-missing $_dir"; return 0; }
    _pg=$(printf '%s\n' "$1" | awk -v d="$_dir-program" '$1 == d { if ($3 != "type=8" || $2 !~ /^id=[1-9][0-9]*$/ || seen[$2]++) bad = 1; n++ } END { print n + 0 (bad ? " bad" : "") }')
    case $_pg in
      *bad) say "fail program-type $_dir"; return 0 ;;
      "$_pn") ;;
      *) say "fail facts-missing"; return 0 ;;
    esac
    _pd="$_pd $_dir=$_pn"
  done
  say "pass$_pd"
}
# judge_net_proof UNIT BEFORE CGROUP SYSTEM-SLICE ROOT-SLICE QUERY AFTER: the
# proof of the filter: the lists before and after the query, on the same run of
# the unit, whose main process CGROUP (the text of its /proc file) places in the
# unit's control group; both parent slices; the kernel's programs.
judge_net_proof() {
  for _v in "$(judge_net_lists "$1" "$2")" "$(judge_net_slice system.slice -.slice "$4")" "$(judge_net_slice -.slice '' "$5")" "$(judge_net_programs "$6")" "$(judge_net_lists "$1" "$7")"; do
    case $_v in pass*) ;; *) say "$_v"; return 0 ;; esac
  done
  [ -n "$3" ] || { say "fail facts-missing"; return 0; }
  [ "$3" = "0::/system.slice/$1" ] || { say "fail main-process-elsewhere"; return 0; }
  SHOW=$2 _i1=$(field InvocationID):$(field MainPID)
  SHOW=$7
  [ "$_i1" = "$(field InvocationID):$(field MainPID)" ] || { say "fail unit-changed"; return 0; }
  say "pass lists, no parent slice, programs$(judge_net_programs "$6" | sed 's/^pass//')"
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
#        the probe's frames;
#   (viii) the filtered unit of the network group adds the two address lists
#        right after the go-file condition; the control unit is the same unit
#        without them. Neither is bound to a holder.
# start_argv MODE KIND CASE PART ACCT PARENT EXTRA CMD...: the start call of a
# proof unit, as systemdmgr's startArgv builds one at system scope (same call
# words, properties in the same order, same forms), printed (MODE print) or
# run. KIND: plain, bound (BindsTo, PartOf and After on PARENT), late (one
# After on EXTRA), blocker (a root unit, no condition), net (plain, with the
# policy's address lists). ACCT: h (the holder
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
    net) set -- IPAddressDeny 'a(iayu)' $(net_bus_words $NET_DENY4 $NET_DENY6) IPAddressAllow 'a(iayu)' $(net_bus_words $NET_ALLOW) "$@"; _an=$((_an + 2)) ;;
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
# pasta_words FORWARD [OPTION...], bwrap_words: the two programs of the chain
# with their arguments (the words separated by the unit separator): pasta with
# today's arguments, FORWARD after -T (none, or the one forward to the egress
# proxy), then OPTION; bubblewrap with the profile's flag set and host rows.
# pasta and bubblewrap are named here and nowhere else.
pasta_words() {
  _pt=$1
  shift
  if [ "$DRY" = 1 ]; then _pasta=PASTA-PATH; else _pasta=$(command -v pasta); fi
  printf '%s\037' "$_pasta" -f -q --config-net -t none -u none -T "$_pt" -U none --no-map-gw "$@" --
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
  pasta_words none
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

# --- the network group ---

# net_resolv_conf: the bytes of the resolv.conf inside, the policy's two lines.
net_resolv_conf() { printf '%s\n' "nameserver $NET_DNS" "$NET_RESOLV_OPTIONS"; }
# net_words ACT ARG...: the words of one run of the network program, as py_words.
net_words() { printf '%s\037' "$PYTHON3" -I -S "$RUN/net.py" "$@"; }
# net_probe_words KIND PLACE: the probe of one place. The control unit's sends
# the datagrams to the denied addresses, IPv4 and IPv6, and nothing else.
net_probe_words() {
  if [ "$2" = bwrap ]; then
    printf '%s\037' "$PYTHON3" -I -S /ataniq/net.py probe "/ataniq/m/net-$1-bwrap"
  else
    net_words probe "$RUN/marks-w/net-$1-$2"
  fi
  printf '%s\037' "udp=$(commas $NET_TARGETS)" "v6=$NET_V6"
  [ "$1" = filtered ] && [ "$2" != outside ] || return 0
  printf '%s\037' "loop=$NET_LOOP"
  [ "$2" = bwrap ] || return 0
  printf '%s\037' "own=$NET_DNS,$(commas $NET_DENY4)" "dns=$NET_DNS,$DNS_NAME" raw=packet,ipv4 "dial=dns-853,$NET_DNS,853" "dial=loopback-other,${NET_LOOP%,*},$NET_OTHER_PORT"
  [ -z "$TCP_TARGET" ] || printf '%s\037' "dial=public,${TCP_TARGET%:*},${TCP_TARGET#*:}"
  _pi=${NET_LOOP%,*},${NET_FORWARD%%:*} # ADDRESS,PORT of the forward inside: the IPv4 loopback address and the port of -T
  [ -z "$PROVIDER_HOST" ] || printf '%s\037' "tunnel=tunnel,$_pi,$PROVIDER_HOST" "tunnel=refusal,$_pi,$NET_REFUSED_NAME"
  [ -z "$TRY_VSOCK" ] || printf '%s\037' "vsock=$NET_VSOCK"
}
# net_unit_words KIND: the command of a unit: the drive act with one chain for
# each place. The chain of bwrap is the managed workload's: pasta, the
# pass-through step of the installed probe (it hands down resolv.conf as
# descriptor 3), bubblewrap. No terminal, holder or gate is part of it.
net_unit_words() {
  unset IFS
  _nl=none
  [ "$1" != filtered ] || _nl=${NET_LOOP%,*}:$NET_OTHER_PORT
  net_words drive "$RUN/marks-w/net-$1" "$_nl" --chain outside
  net_probe_words "$1" outside
  printf '%s\037' --chain pasta
  pasta_words "$NET_FORWARD" -4
  net_probe_words "$1" pasta
  printf '%s\037' --chain bwrap
  pasta_words "$NET_FORWARD" -4
  printf '%s\037' "$L_PROBE" pass-fds --read "3=$RUN/resolv.conf" --
  bwrap_words
  printf '%s\037' --ro-bind-fd 3 /etc/resolv.conf --ro-bind "$RUN/net.py" /ataniq/net.py --bind "$RUN/marks-w" /ataniq/m --chdir / --remount-ro / --
  net_probe_words "$1" bwrap
}
# net_launch UNITKIND KIND: starts the unit network-KIND as the workload account.
net_launch() {
  _nw=$(net_unit_words "$2")
  put_go "$(unit_name "$RUNID" network "$2")"
  IFS=$US
  set -- "$1" "$2" $_nw
  unset IFS
  _nk=$1 _np=$2
  shift 2
  start_unit "$_nk" network "$_np" w '' '' "$@"
}
# net_over FILE UNIT: the unit's main process noted that it is done, or it ended.
net_over() { has_line "$1" '^done$' || is_off "$2"; }
# net_props UNIT, net_slice_props SLICE, net_query CGROUP: the readings of the
# proof, by root.
net_props() { systemctl show --property="$NETPROPS" -- "$1" 2>&1; }
net_slice_props() { systemctl show --property="$SLICEPROPS" -- "$1" 2>&1; }
# net_egress_props UNIT, net_port_floor: what net-egress-unit and
# net-unpriv-port read of the host, by root.
net_egress_props() { systemctl show --property="$EGRESSPROPS" -- "$1" 2>&1; }
net_port_floor() { cat /proc/sys/net/ipv4/ip_unprivileged_port_start 2>/dev/null; }
net_query() {
  case $1 in /?*) ;; *) return 0 ;; esac
  _qw=$(net_words query "$1")
  IFS=$US
  set -- $_qw
  unset IFS
  "$@" </dev/null 2>>"$LOG"
}
# net_setup KIND PLACE...: RSETUP for the next case: the step at which the facts
# of the first of these places stopped, when it did not end with status 0.
net_setup() {
  _sk=$1 _sd=$FD _sr=$NET_FRC
  shift
  if [ "$_sk" = control ]; then _sd=$CD _sr=$NET_CRC; fi
  RSETUP=''
  [ "$DRY" = 0 ] || return 0
  if [ "$_sr" != 0 ]; then RSETUP="setup $_sk-start"; return 0; fi
  for _sp; do
    _se=$(tok "$(fline "$_sd" chain "$_sp")" exit)
    if [ "$_se" != 0 ]; then RSETUP="setup $_sk-$_sp exit-${_se:-none} (its output: marks-w.net-$_sk-$_sp.out)"; return 0; fi
  done
}
# net_errnos FACTS: every datagram of one place with its result.
net_errnos() { printf '%s\n' "$1" | awk '$1 == "udp" || $1 == "v6" { printf "%s%s=%s", (n++ ? " " : ""), $2, $3 } END { print "" }'; }
# net_discards DRIVE: what the host refused on the way out during each place.
net_discards() { printf '%s\n' "$1" | awk '$1 == "chain" { split($4, b, "="); split($5, a, "="); printf "%s%s=%s", (n++ ? " " : ""), $2, ((a[2] b[2]) ~ /^[0-9]+$/ ? a[2] - b[2] : "unknown") } END { print "" }'; }

# net_optional CASE GIVEN CRITERION JUDGE FACTS [ARG...]: the verdict of a case
# that needs an option, whose value is GIVEN: JUDGE GIVEN FACTS ARG... A run
# without it prints the judge's reason on a "skip" line and reports no verdict.
net_optional() {
  if [ "$DRY" = 0 ] && [ -z "$2" ]; then
    _tv=$("$4" '' '')
    rep "skip $1 ${_tv#skip }"
  else
    _oc=$1 _og=$2 _ow=$3 _oj=$4
    shift 4
    finish "$_oc" "$_ow" "$_oj" "$_og" "$@"
  fi
}

NET_CRC=0 NET_FRC=0
network_cases() {
  [ "$DRY" = 0 ] || say "" "group network: only with --group network or all; it sends datagrams to private and documentation addresses and one DNS query"
  _c=$(unit_name "$RUNID" network control) _u=$(unit_name "$RUNID" network filtered)
  _dc=$RUN/marks-w/net-control-drive _df=$RUN/marks-w/net-filtered-drive
  step net-control "a workload-account unit without the filter sends the datagrams outside, in pasta, and in pasta and bubblewrap"
  if [ "$DRY" = 1 ]; then
    say "    sends: one empty datagram to port 9 of each of $(commas $NET_TARGETS), from each of the three places, for real: these are private and special-use addresses, of which some can lie on the local network, and documentation addresses" \
      "    sends: one empty datagram to port 9 of $NET_V6 from each of the three places, for real, without a filter: a documentation address; from outside it leaves the host when the host has an IPv6 route"
  fi
  net_launch plain control
  NET_CRC=$START_RC
  started
  await "$_c has done the three places" "$NET_WAIT" net_over "$_dc" "$_c" || bad control-not-done
  CD=$(slurp "$_dc") CO=$(slurp "$RUN/marks-w/net-control-outside") CP=$(slurp "$RUN/marks-w/net-control-pasta") CB=$(slurp "$RUN/marks-w/net-control-bwrap")
  net_setup control outside pasta bwrap
  obs_val net-errno "control-outside ADDRESS=ERRNO-OR-sent ..." say "control-outside $(net_errnos "$CO")"
  obs_val net-errno "control-pasta ADDRESS=ERRNO-OR-sent ..." say "control-pasta $(net_errnos "$CP")"
  obs_val net-errno "control-bwrap ADDRESS=ERRNO-OR-sent ..." say "control-bwrap $(net_errnos "$CB")"
  obs_val net-discards "control outside=N pasta=N bwrap=N" say "control $(net_discards "$CD")"
  finish net-control "no datagram to a denied IPv4 address failed with EPERM in any of the three places" judge_net_control "$CO" "$CP" "$CB"
  stop_unit "$_c"

  step net-filter "the same unit with the address lists of provider-only/2, and what else the limit must allow and refuse"
  if [ "$DRY" = 1 ]; then
    say "    sends: the same datagrams to the denied IPv4 addresses and to $NET_V6, from each place, which the filter should refuse" \
      "    sends: from inside pasta and from inside bubblewrap: UDP and TCP on $NET_LOOP, which stay inside the sandbox" \
      "    sends: from inside bubblewrap only: one TCP connect to port $NET_OTHER_PORT of ${NET_LOOP%,*}, where nothing listens inside, so it stays inside the sandbox; the unit itself listens on that port of the host's ${NET_LOOP%,*}, outside" \
      "    sends: from inside bubblewrap only: one DNS query for DNS-NAME to $NET_DNS, a TCP connect to port 853 of $NET_DNS, one empty datagram to port 9 of the sandbox's own address and a TCP connect to a listener there, and a TCP connect to TCP-ADDRESS:TCP-PORT (skipped, with a reason, without --tcp-target)" \
      "    sends: from inside bubblewrap, only with --provider-host: one request for a tunnel to port 443 of PROVIDER-HOST to the host's egress proxy, through pasta's forward; the proxy looks the name up and connects to that host; nothing is sent through the tunnel; the connection makes systemd start the egress service if it is not running, and the run leaves it running and does not stop it; a service that refuses its start can end with its socket unit failed, and the lines observe net-egress-socket and net-egress-service show the state of both units after the two requests" \
      "    sends: from inside bubblewrap, only with --provider-host, after that and on a connection of its own: one request for a tunnel to port 443 of $NET_REFUSED_NAME to the same proxy, which must refuse it before it looks any name up" \
      "    sends: from inside bubblewrap, only with --try-vsock and only when the vsock mode there is local: one vsock connection request to the hypervisor and, when it was refused, one to the host (CIDs and port: $NET_VSOCK)"
  fi
  net_launch net filtered
  NET_FRC=$START_RC
  _why=''
  [ "$DRY" = 1 ] || [ "$START_RC" = 0 ] || _why="refused $(snip "$START_OUT")"
  await "$_u is active" "$WAIT_MAX" is_state "$_u" active || _why=${_why:-not-active}
  _n1='' _n2='' _ng='' _ns='' _nr='' _nq=''
  if [ "$DRY" = 1 ]; then
    say "    run: $(cmdline systemctl show --property="$NETPROPS" -- "$_u")" \
      "    read: /proc/W-PID/cgroup of the unit's main process" \
      "    run: $(cmdline systemctl show --property="$SLICEPROPS" -- system.slice)" \
      "    run: $(cmdline systemctl show --property="$SLICEPROPS" -- -.slice)" \
      "    run: $(cmdline "$PYTHON3" -I -S "$RUN/net.py" query "/system.slice/$_u")    (as root: asks the kernel for the programs on that control group and changes nothing)" \
      "    run: $(cmdline systemctl show --property="$NETPROPS" -- "$_u")    (again: the same run of the unit)"
  else
    _n1=$(net_props "$_u")
    SHOW=$_n1
    _wp=$(field MainPID)
    ! is_num "$_wp" || _ng=$(cat "/proc/$_wp/cgroup" 2>/dev/null)
    _ns=$(net_slice_props system.slice) _nr=$(net_slice_props -.slice)
    SHOW=$_n1
    _nq=$(net_query "$(field ControlGroup)")
    _n2=$(net_props "$_u")
    evid net-filter-proof "before:$NL$_n1${NL}main process: $_ng${NL}system.slice:$NL$_ns$NL-.slice:$NL$_nr${NL}kernel:$NL$_nq${NL}after:$NL$_n2"
  fi
  obs_val net-filter-programs "ingress count=N flags=N ingress-program id=N type=8 tag=HEX name=NAME egress ..." say "$(printf '%s' "$_nq" | tr '\n' ' ')"
  WHY=$_why RSETUP=''
  finish net-filter-proof "systemd holds exactly the two lists, no accounting, path or program of another kind; system.slice and -.slice set none; the kernel names address filter programs on the unit's control group in both directions" \
    judge_net_proof "$_u" "$_n1" "$_ng" "$_ns" "$_nr" "$_nq" "$_n2"
  await "$_u has done the three places" "$NET_WAIT" net_over "$_df" "$_u"
  FD=$(slurp "$_df") FO=$(slurp "$RUN/marks-w/net-filtered-outside") FP=$(slurp "$RUN/marks-w/net-filtered-pasta") FB=$(slurp "$RUN/marks-w/net-filtered-bwrap")
  obs_val net-errno "filtered-outside ADDRESS=ERRNO-OR-sent ..." say "filtered-outside $(net_errnos "$FO")"
  obs_val net-errno "filtered-pasta ADDRESS=ERRNO-OR-sent ..." say "filtered-pasta $(net_errnos "$FP")"
  obs_val net-errno "filtered-bwrap ADDRESS=ERRNO-OR-sent ..." say "filtered-bwrap $(net_errnos "$FB")"
  obs_val net-discards "filtered outside=N pasta=N bwrap=N" say "filtered $(net_discards "$FD")"
  net_setup filtered outside
  finish net-filter-outside "each datagram to a denied address failed with EPERM and the control's did not; one that was sent is reported as design point false" judge_net_filter outside "$FO" "$CO" "$FD"
  net_setup filtered pasta
  finish net-filter-pasta "the same inside pasta; if they were accepted there, design point false and whether the host refused them later" judge_net_filter pasta "$FP" "$CP" "$FD"
  net_setup filtered bwrap
  finish net-filter-bwrap "the same inside pasta and bubblewrap" judge_net_filter bwrap "$FB" "$CB" "$FD"
  net_setup filtered pasta bwrap
  finish net-loopback "UDP and TCP work on $NET_LOOP inside pasta and inside bubblewrap" judge_net_loopback "$FP" "$FB"
  net_setup filtered outside pasta bwrap
  finish net-ipv6 "the datagram to $NET_V6 failed with EPERM or ENETUNREACH in all three places, and the control's did not fail with EPERM where this one did; an EPERM counts as the filter's only where the control's datagram was sent, and without one that counts the line says that the IPv6 rule was not exercised; one that was sent is reported as design point false" \
    judge_net_ipv6 "$FO" "$FP" "$FB" "$CO" "$CP" "$CB"
  net_setup filtered bwrap
  finish net-dns-refused "resolv.conf inside is nameserver $NET_DNS and $NET_RESOLV_OPTIONS and nothing else, and the one query failed with EPERM; an answer is reported as design point false" judge_net_dns "$FB"
  finish net-raw "opening a packet socket and a raw IPv4 socket each failed with EPERM; one that opened is reported as design point false" judge_net_raw "$FB"
  finish net-loopback-other-port "the unit listened on port $NET_OTHER_PORT of the host's ${NET_LOOP%,*}, a TCP connect to that port of ${NET_LOOP%,*} inside failed with ECONNREFUSED, and the listener saw nothing; without the listener the case fails as not-checked" judge_net_other_port "$FB" "$FD"
  obs_val net-dns-853 "RESULT" fline "$FB" dial dns-853
  obs_val net-own-address "denied=yes|no udp=RESULT tcp=RESULT" fv "$FB" own
  RSETUP='' _nf='' _es='' _ev=''
  if [ "$DRY" = 1 ]; then
    say "    read: /proc/sys/net/ipv4/ip_unprivileged_port_start (its value is not printed)" \
      "    run: $(cmdline systemctl show --property="$EGRESSPROPS" -- "$NET_EGRESS_SOCKET")" \
      "    run: $(cmdline systemctl show --property="$EGRESSPROPS" -- "$NET_EGRESS_SERVICE")"
  else
    _nf=$(net_port_floor; echo .)
    _es=$(net_egress_props "$NET_EGRESS_SOCKET") _ev=$(net_egress_props "$NET_EGRESS_SERVICE")
    evid net-egress-unit "socket:$NL$_es${NL}service:$NL$_ev"
  fi
  finish net-unpriv-port "the value is a decimal greater than $NET_HOST_PORT, the egress proxy's port" judge_net_floor "$_nf"
  obs_val net-egress-socket "KEY=VALUE ..." say "$(printf '%s' "$_es" | tr '\n' ' ')"
  obs_val net-egress-service "KEY=VALUE ..." say "$(printf '%s' "$_ev" | tr '\n' ' ')"
  finish net-egress-unit "the loaded settings, not whether the socket listens: both units are loaded; the socket has the one listener, port $NET_HOST_PORT of IPv4 loopback, is named $NET_EGRESS_NAME, denies every address and allows $NET_EGRESS_ALLOW; the service runs as $NET_EGRESS_USER and has the deny list of its unit file" judge_net_egress "$_es" "$_ev"
  net_setup filtered bwrap
  net_optional net-tcp-public "$TCP_TARGET" "a TCP connect from inside to --tcp-target did not succeed: a time out or EPERM, and the line says which; a connection is reported as design point false" judge_net_tcp "$FB"
  net_optional net-proxy-tunnel "$PROVIDER_HOST" "only with --provider-host: the egress proxy answered with status 200 and exactly one signature line, the policy's" judge_net_tunnel "$FB" tunnel 200
  net_optional net-proxy-refusal "$PROVIDER_HOST" "only with --provider-host: the egress proxy answered the request for $NET_REFUSED_NAME, which is not listed, with status 403 and exactly one signature line, the policy's; status 200 is the failure opened" judge_net_tunnel "$FB" refusal 403
  net_optional net-vsock "$TRY_VSOCK" "only with --try-vsock: the vsock mode inside is local and the hypervisor and the host were refused with ENETUNREACH, or there is no transport to a hypervisor, so the host was not asked; a request that left is reported as design point false" judge_net_vsock "$FB"
  RSETUP=''
  stop_unit "$_u"
}

# run_cases: the cases of the group, launch before network, each in the order of
# its planned list.
run_cases() {
  [ "$GROUP" = network ] || launch_cases
  [ "$GROUP" = launch ] || network_cases
}
launch_cases() {
  [ "$DRY" = 0 ] || say "" "group launch: what --run runs without --group, and with --group launch or all"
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
  DNS_NAME=DNS-NAME TCP_TARGET=TCP-ADDRESS:TCP-PORT
  # The command holds the words of a case with an option only with that option.
  PROVIDER_HOST=${PROVIDER_HOST:+PROVIDER-HOST}
}
# planned_lines: the planned cases of the groups that are printed.
planned_lines() {
  [ "$GROUP" = network ] || say "planned: $PLANNED"
  [ "$GROUP" = launch ] || say "planned network: $NET_PLANNED"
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
  selftest_network
  selftest_missing
  HF='' WF='' SF='' AF='' IN='' TR='' MF='' CONNECT_V=''
}

# sample_facts UDP V6: the facts of one place, with UDP as the result of every
# datagram to a denied IPv4 address.
sample_facts() {
  for _a in $NET_TARGETS; do say "udp $_a $1"; done
  say "v6 $NET_V6 $2" "loop ${NET_LOOP%,*} udp=ok tcp=ok" "loop ${NET_LOOP#*,} udp=ok tcp=ok" \
    "own denied=yes udp=EPERM tcp=timeout" "resolv nameserver $NET_DNS|$NET_RESOLV_OPTIONS|" "dns EPERM" "raw packet EPERM" "raw ipv4 EPERM" \
    "dial dns-853 timeout" "dial loopback-other ECONNREFUSED" "dial public timeout" \
    "tunnel-signature $NET_SIGNATURE" "tunnel status=200" "refusal-signature $NET_SIGNATURE" "refusal status=403" "vsock-mode local" "vsock hypervisor ENETUNREACH" "vsock host ENETUNREACH"
}
# sample_network: a good set of facts and readings of the network group, and
# the originals in _g0 (the facts), _n0 (the unit's show), _s0, _t0 (the slices'),
# _q0 (the kernel's answer) and _e0, _v0 (the shows of the egress proxy's units).
sample_network() {
  _g0=$(sample_facts EPERM EPERM)
  FO=$_g0 FP=$_g0 FB=$(swapl "$_g0" 'v6 ' "v6 $NET_V6 ENETUNREACH")
  CO=$(sample_facts sent sent) CP=$CO CB=$CO
  FD="listener yes${NL}chain outside exit=0 before=5 after=17${NL}chain pasta exit=0 before=17 after=17${NL}chain bwrap exit=0 before=17 after=17${NL}listener-seen no${NL}done"
  CD=$FD
  _nu=ataniq-unitproof-RUNID-network-filtered.service
  # systemctl prints a list in an order of its own.
  _n0="Id=$_nu${NL}InvocationID=0123456789abcdef0123456789abcdef${NL}MainPID=100${NL}ControlGroup=/system.slice/$_nu${NL}Slice=system.slice${NL}IPAccounting=no${NL}IPIngressFilterPath=${NL}IPEgressFilterPath=${NL}IPAddressDeny=$NET_DENY6 $NET_DENY4${NL}IPAddressAllow=$NET_ALLOW${NL}RestrictNetworkInterfaces=~"
  _t0="Id=-.slice${NL}Slice=${NL}IPAccounting=no${NL}IPIngressFilterPath=${NL}IPEgressFilterPath=${NL}IPAddressDeny=${NL}IPAddressAllow="
  _s0=$(swapl "$(swapl "$_t0" 'Id=' 'Id=system.slice')" 'Slice=' 'Slice=-.slice')
  _q0="ingress count=1 flags=2${NL}ingress-program id=7 type=8 tag=00ff name=sd_fw_ingress${NL}egress count=1 flags=2${NL}egress-program id=8 type=8 tag=00ee name=sd_fw_egress"
  _e0="LoadState=loaded${NL}ActiveState=active${NL}Listen=${NET_LOOP%,*}:$NET_HOST_PORT (Stream)${NL}FileDescriptorName=$NET_EGRESS_NAME${NL}IPAddressDeny=$NET_DENY6 $NET_DENY4${NL}IPAddressAllow=$NET_EGRESS_ALLOW${NL}SocketBindDeny="
  _v0="LoadState=loaded${NL}ActiveState=inactive${NL}User=$NET_EGRESS_USER${NL}IPAddressDeny=${NET_EGRESS_DENY#* } ${NET_EGRESS_DENY%% *}${NL}IPAddressAllow=${NL}SocketBindDeny=any"
}
# proof_of BEFORE SYSTEM-SLICE ROOT-SLICE QUERY AFTER: judge_net_proof over them.
proof_of() { judge_net_proof "$_nu" "$1" "0::/system.slice/$_nu" "$2" "$3" "$4" "$5"; }

selftest_network() {
  sample_network
  _ta=${NET_TARGETS#"$NL"} _ta=${_ta%%"$NL"*} # the first address
  # The options.
  st dns-name-ok yes "$(valid_dns_name Name-1.example && echo yes || echo no)"
  st dns-name-refused 'no no no no no' "$(for _n in '' .a a..b -a.b 'a b'; do valid_dns_name "$_n" && echo yes || echo no; done | tr '\n' ' ')"
  st tcp-target-ok yes "$(valid_target 203.0.113.7:443 && echo yes || echo no)"
  st tcp-target-refused 'no no no no no no no no no no no' "$(for _n in '' 203.0.113.7 203.0.113.7:0 203.0.113.7:65536 203.0.113:443 203.0.113.256:443 "$_ta:443" "${NET_LOOP%,*}:443" "$NET_DNS:53" "$NET_DNS:853" "${NET_DNS%.*}.1:443"; do valid_target "$_n" && echo yes || echo no; done | tr '\n' ' ')"
  st tcp-target-special-refused yes "$(for _n in $NET_SPECIAL4; do ! valid_target "${_n%/*}:443" || echo "$_n"; done; echo yes)"
  st bus-words '4 2 4 192 0 2 0 24 10 16 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 2 4 127 0 0 1 32 10 16 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 1 128' "$(net_bus_words 192.0.2.0/24 "$NET_DENY6" $NET_ALLOW)"
  st targets-denied yes "$(for _a in $NET_TARGETS; do _in=no; for _n in $NET_DENY4; do ! ip4_in "$_a" "$_n" || _in=yes; done; [ "$_in" = yes ] || echo "$_a"; done; echo yes)"
  # The control.
  st net-control-passes 'pass no-eperm' "$(judge_net_control "$CO" "$CP" "$CB")"
  st net-control-other-error-named "pass no-eperm, not sent for another reason: pasta:$_ta=ENETUNREACH" "$(judge_net_control "$CO" "$(swapl "$CP" "udp $_ta " "udp $_ta ENETUNREACH")" "$CB")"
  st net-control-eperm-fails "fail control-eperm bwrap $_ta" "$(judge_net_control "$CO" "$CP" "$(swapl "$CB" "udp $_ta " "udp $_ta EPERM")")"
  # The filter, in each place.
  st net-filter-outside-passes 'pass eperm' "$(judge_net_filter outside "$FO" "$CO" "$FD")"
  st net-filter-pasta-passes 'pass eperm' "$(judge_net_filter pasta "$FP" "$CP" "$FD")"
  st net-filter-bwrap-passes 'pass eperm' "$(judge_net_filter bwrap "$FB" "$CB" "$FD")"
  st net-filter-outside-sent-false "false accepted in outside: $_ta; no filter refused them" "$(judge_net_filter outside "$(swapl "$FO" "udp $_ta " "udp $_ta sent")" "$CO" "$FD")"
  _all=$(sample_facts sent ENETUNREACH)
  _dl=$(swapl "$FD" 'chain pasta ' 'chain pasta exit=0 before=17 after=29')
  st net-filter-pasta-dropped-later-false "false accepted in pasta: $(printf '%s ' $NET_TARGETS | sed 's/ $//'); dropped later: the host refused 12 on the way out for 12 accepted inside" "$(judge_net_filter pasta "$_all" "$CP" "$_dl")"
  st net-filter-pasta-not-dropped-false "false accepted in pasta: $(printf '%s ' $NET_TARGETS | sed 's/ $//'); not seen dropped later: the host refused 0 on the way out for 12 accepted inside" "$(judge_net_filter pasta "$_all" "$CP" "$FD")"
  st net-filter-bwrap-later-unknown-false "false accepted in bwrap: $_ta; whether they were dropped later is unknown" "$(judge_net_filter bwrap "$(swapl "$FB" "udp $_ta " "udp $_ta sent")" "$CB" "$(swapl "$FD" 'chain bwrap ' 'chain bwrap exit=0 before=unknown after=unknown')")"
  st net-filter-eacces-not-checked "fail not-checked $_ta=EACCES" "$(judge_net_filter outside "$(swapl "$FO" "udp $_ta " "udp $_ta EACCES")" "$CO" "$FD")"
  st net-filter-no-route-not-checked "fail not-checked $_ta=ENETUNREACH" "$(judge_net_filter pasta "$(swapl "$FP" "udp $_ta " "udp $_ta ENETUNREACH")" "$CP" "$FD")"
  st net-filter-control-eperm-fails "fail control-eperm $_ta" "$(judge_net_filter outside "$FO" "$(swapl "$CO" "udp $_ta " "udp $_ta EPERM")" "$FD")"
  # What the limit must allow, and what else it must refuse.
  st net-loopback-passes 'pass loopback' "$(judge_net_loopback "$FP" "$FB")"
  st net-loopback-v6-fails "fail bwrap ${NET_LOOP#*,} udp=EPERM tcp=timeout" "$(judge_net_loopback "$FP" "$(swapl "$FB" "loop ${NET_LOOP#*,} " "loop ${NET_LOOP#*,} udp=EPERM tcp=timeout")")"
  st net-ipv6-passes 'pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$CO" "$CP" "$CB")"
  st net-ipv6-sent-false 'false IPv6 accepted in: pasta' "$(judge_net_ipv6 "$FO" "$(swapl "$FP" 'v6 ' "v6 $NET_V6 sent")" "$FB" "$CO" "$CP" "$CB")"
  st net-ipv6-other-error-not-checked 'fail not-checked outside=EACCES' "$(judge_net_ipv6 "$(swapl "$FO" 'v6 ' "v6 $NET_V6 EACCES")" "$FP" "$FB" "$CO" "$CP" "$CB")"
  st net-ipv6-control-eperm-fails 'fail control-eperm outside' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$(swapl "$CO" 'v6 ' "v6 $NET_V6 EPERM")" "$CP" "$CB")"
  # The mark after the result shows where the line ends.
  _nc=$(swapl "$CO" 'v6 ' "v6 $NET_V6 ENETUNREACH")
  st net-ipv6-control-no-route-passes 'pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH, control not sent in: outside=ENETUNREACH|' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$_nc" "$CP" "$CB")|"
  st net-ipv6-control-no-route-not-exercised 'pass outside=EPERM pasta=ENETUNREACH bwrap=ENETUNREACH, control not sent in: outside=ENETUNREACH, IPv6 rule not exercised|' "$(judge_net_ipv6 "$FO" "$FB" "$FB" "$_nc" "$CP" "$CB")|"
  st net-ipv6-control-no-route-places-listed 'pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH, control not sent in: outside=ENETUNREACH pasta=ENETUNREACH, IPv6 rule not exercised|' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$_nc" "$_nc" "$CB")|"
  st net-ipv6-control-eperm-elsewhere-passes 'pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH|' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$CO" "$CP" "$(swapl "$CB" 'v6 ' "v6 $NET_V6 EPERM")")|"
  st net-ipv6-not-exercised-said 'pass outside=ENETUNREACH pasta=ENETUNREACH bwrap=ENETUNREACH, IPv6 rule not exercised|' "$(judge_net_ipv6 "$FB" "$FB" "$FB" "$CO" "$CP" "$CB")|"
  st net-ipv6-exercised-not-said 'pass outside=EPERM pasta=EPERM bwrap=ENETUNREACH|' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$CO" "$CP" "$CB")|"
  st net-dns-refused-passes 'pass EPERM' "$(judge_net_dns "$FB")"
  st net-dns-timeout-fails 'fail timeout' "$(judge_net_dns "$(swapl "$FB" 'dns ' 'dns timeout')")"
  st net-dns-answered-false 'false the query was answered: rcode=0 answers=2' "$(judge_net_dns "$(swapl "$FB" 'dns ' 'dns rcode=0 answers=2')")"
  st net-dns-nxdomain-false 'false the query was answered: rcode=3' "$(judge_net_dns "$(swapl "$FB" 'dns ' 'dns rcode=3 answers=0')")"
  st net-dns-short-resolv-fails 'fail resolv-conf' "$(judge_net_dns "$(swapl "$FB" 'resolv ' "resolv nameserver $NET_DNS|")")"
  st net-dns-longer-resolv-fails 'fail resolv-conf' "$(judge_net_dns "$(swapl "$FB" 'resolv ' "resolv nameserver $NET_DNS|$NET_RESOLV_OPTIONS|search example|")")"
  st net-raw-passes 'pass EPERM' "$(judge_net_raw "$FB")"
  st net-raw-opened-false 'false a raw socket opened: packet' "$(judge_net_raw "$(swapl "$FB" 'raw packet ' 'raw packet opened')")"
  st net-raw-other-error-fails 'fail not-refused-with-eperm ipv4=EACCES' "$(judge_net_raw "$(swapl "$FB" 'raw ipv4 ' 'raw ipv4 EACCES')")"
  st net-other-port-passes 'pass ECONNREFUSED listener=yes seen=no' "$(judge_net_other_port "$FB" "$FD")"
  st net-other-port-connected-fails 'fail connected' "$(judge_net_other_port "$(swapl "$FB" 'dial loopback-other ' 'dial loopback-other connected')" "$(swapl "$FD" 'listener-seen ' 'listener-seen yes')")"
  st net-other-port-connected-unseen-fails 'fail connected' "$(judge_net_other_port "$(swapl "$FB" 'dial loopback-other ' 'dial loopback-other connected')" "$FD")"
  st net-other-port-seen-fails 'fail seen' "$(judge_net_other_port "$FB" "$(swapl "$FD" 'listener-seen ' 'listener-seen yes')")"
  st net-other-port-no-listener-not-checked 'fail not-checked listener=EADDRINUSE connect=ECONNREFUSED' "$(judge_net_other_port "$FB" "$(swapl "$FD" 'listener ' 'listener EADDRINUSE')")"
  st net-other-port-other-error-fails 'fail timeout' "$(judge_net_other_port "$(swapl "$FB" 'dial loopback-other ' 'dial loopback-other timeout')" "$FD")"
  # What the host must have.
  st net-floor-passes 'pass above' "$(judge_net_floor "1024$NL.")"
  st net-floor-low-fails 'fail floor-low' "$(judge_net_floor "$NET_HOST_PORT$NL.")"
  st net-floor-not-a-number-fails 'fail floor-unread' "$(judge_net_floor "1024$NL$NL.")"
  st net-egress-passes "pass both units' settings" "$(judge_net_egress "$_e0" "$_v0")"
  st net-egress-no-socket-fails 'fail not-installed socket' "$(judge_net_egress LoadState=not-found "$_v0")"
  st net-egress-no-service-fails 'fail not-installed service' "$(judge_net_egress "$_e0" LoadState=not-found)"
  st net-egress-other-listener-fails 'fail socket-listen' "$(judge_net_egress "$_e0${NL}Listen=${NET_LOOP%,*}:$NET_OTHER_PORT (Stream)" "$_v0")"
  st net-egress-other-user-fails 'fail service-user root' "$(judge_net_egress "$_e0" "$(swapl "$_v0" 'User=' 'User=root')")"
  st net-tcp-timeout-passes 'pass timeout' "$(judge_net_tcp 203.0.113.7:443 "$FB")"
  st net-tcp-eperm-passes 'pass EPERM' "$(judge_net_tcp 203.0.113.7:443 "$(swapl "$FB" 'dial public ' 'dial public EPERM')")"
  st net-tcp-connected-false 'false connected' "$(judge_net_tcp 203.0.113.7:443 "$(swapl "$FB" 'dial public ' 'dial public connected')")"
  st net-tcp-other-error-fails 'fail ECONNREFUSED' "$(judge_net_tcp 203.0.113.7:443 "$(swapl "$FB" 'dial public ' 'dial public ECONNREFUSED')")"
  st net-tcp-no-target-skips 'skip no --tcp-target was given' "$(judge_net_tcp '' "$FB")"
  st net-tunnel-passes 'pass status=200' "$(judge_net_tunnel x "$FB" tunnel 200)"
  st net-tunnel-refused-fails 'fail status=403' "$(judge_net_tunnel x "$(swapl "$FB" 'tunnel ' 'tunnel status=403')" tunnel 200)"
  st net-tunnel-errno-fails 'fail ECONNREFUSED' "$(judge_net_tunnel x "$(swapl "$FB" 'tunnel ' 'tunnel ECONNREFUSED')" tunnel 200)"
  st net-tunnel-unsigned-fails 'fail no-signature' "$(judge_net_tunnel x "$(swapl "$FB" 'tunnel-signature ' '')" tunnel 200)"
  st net-tunnel-other-signature-fails 'fail other-signature' "$(judge_net_tunnel x "$(swapl "$FB" 'tunnel-signature ' "tunnel-signature ${NET_SIGNATURE}0")" tunnel 200)"
  st net-tunnel-two-signatures-fail 'fail repeated-signature' "$(judge_net_tunnel x "$FB${NL}tunnel-signature $NET_SIGNATURE" tunnel 200)"
  st net-tunnel-no-option-skips 'skip no --provider-host was given' "$(judge_net_tunnel '' "$FB" tunnel 200)"
  st net-refusal-passes "pass status=403 with the policy's signature" "$(judge_net_tunnel x "$FB" refusal 403)"
  st net-refusal-opened-fails 'fail opened' "$(judge_net_tunnel x "$(swapl "$FB" 'refusal ' 'refusal status=200')" refusal 403)"
  st net-refusal-other-status-fails 'fail status=502' "$(judge_net_tunnel x "$(swapl "$FB" 'refusal ' 'refusal status=502')" refusal 403)"
  st net-refusal-errno-fails 'fail ECONNREFUSED' "$(judge_net_tunnel x "$(swapl "$FB" 'refusal ' 'refusal ECONNREFUSED')" refusal 403)"
  st net-refusal-unsigned-fails 'fail no-signature' "$(judge_net_tunnel x "$(swapl "$FB" 'refusal-signature ' '')" refusal 403)"
  st net-refusal-other-signature-fails 'fail other-signature' "$(judge_net_tunnel x "$(swapl "$FB" 'refusal-signature ' "refusal-signature ${NET_SIGNATURE}0")" refusal 403)"
  st net-refusal-two-signatures-fail 'fail repeated-signature' "$(judge_net_tunnel x "$FB${NL}refusal-signature $NET_SIGNATURE" refusal 403)"
  st net-refusal-no-option-skips 'skip no --provider-host was given' "$(judge_net_tunnel '' "$FB" refusal 403)"
  st net-vsock-passes 'pass hypervisor and host refused' "$(judge_net_vsock yes "$FB")"
  st net-vsock-no-transport-passes 'pass no transport to a hypervisor, so the host was not asked' "$(judge_net_vsock yes "$(swapl "$FB" 'vsock hypervisor ' 'vsock hypervisor ENODEV')")"
  st net-vsock-host-no-device-fails 'fail host ENODEV' "$(judge_net_vsock yes "$(swapl "$FB" 'vsock host ' 'vsock host ENODEV')")"
  st net-vsock-on-its-way-false 'false a vsock request left the sandbox, to the hypervisor: EINPROGRESS' "$(judge_net_vsock yes "$(swapl "$FB" 'vsock hypervisor ' 'vsock hypervisor EINPROGRESS')")"
  st net-vsock-connected-false 'false a vsock request left the sandbox, to the host: connected' "$(judge_net_vsock yes "$(swapl "$FB" 'vsock host ' 'vsock host connected')")"
  st net-vsock-global-fails 'fail vsock-mode global' "$(judge_net_vsock yes "$(swapl "$FB" 'vsock-mode ' 'vsock-mode global')")"
  st net-vsock-no-mode-file-fails 'fail vsock-mode ENOENT' "$(judge_net_vsock yes 'vsock-mode ENOENT')"
  st net-vsock-no-option-skips 'skip no --try-vsock was given' "$(judge_net_vsock '' "$FB")"
  # The observations.
  st net-errnos-listed "$_ta=EPERM " "$(net_errnos "$FO")"
  st net-discards-listed 'outside=12 pasta=0 bwrap=0' "$(net_discards "$FD")"
  st net-discards-unknown 'bwrap=unknown' "$(net_discards 'chain bwrap exit=0 before=unknown after=unknown')"
  st net-setup-names-the-place 'setup filtered-pasta exit-1 ' "$(DRY=0 FD=$(swapl "$FD" 'chain pasta ' 'chain pasta exit=1 before=1 after=1'); net_setup filtered outside pasta bwrap; say "$RSETUP")"
  st net-setup-refused-start 'setup filtered-start' "$(DRY=0 NET_FRC=1; net_setup filtered outside; say "$RSETUP")"
  # The proof of the filter.
  st net-proof-passes 'pass lists, no parent slice, programs ingress=1 egress=1' "$(proof_of "$_n0" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-short-deny-list-fails 'fail deny-list' "$(proof_of "$(swapl "$_n0" 'IPAddressDeny=' "IPAddressDeny=$NET_DENY6")" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-long-deny-list-fails 'fail deny-list' "$(proof_of "$(printf '%s\n' "$_n0" | sed 's/^IPAddressDeny=/&192.0.2.0\/24 /')" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-allow-list-fails 'fail allow-list' "$(proof_of "$(swapl "$_n0" 'IPAddressAllow=' "IPAddressAllow=$NET_ALLOW 192.0.2.0/24")" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-accounting-fails 'fail accounting' "$(proof_of "$(swapl "$_n0" 'IPAccounting=' 'IPAccounting=yes')" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-interface-filter-fails 'fail interface-filter' "$(proof_of "$(swapl "$_n0" 'RestrictNetworkInterfaces=' 'RestrictNetworkInterfaces=lo')" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-own-program-fails 'fail own-program' "$(proof_of "$_n0${NL}BPFProgram=egress:/x" "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-slice-list-fails 'fail slice-list system.slice' "$(proof_of "$_n0" "$(swapl "$_s0" 'IPAddressAllow=' 'IPAddressAllow=192.0.2.0/24')" "$_t0" "$_q0" "$_n0")"
  st net-proof-root-slice-program-fails 'fail slice-program -.slice' "$(proof_of "$_n0" "$_s0" "$(swapl "$_t0" 'IPEgressFilterPath=' 'IPEgressFilterPath=/x')" "$_q0" "$_n0")"
  st net-proof-missing-program-fails 'fail program-missing egress' "$(proof_of "$_n0" "$_s0" "$_t0" "$(swapl "$(swapl "$_q0" 'egress-program ' '')" 'egress ' 'egress count=0 flags=0')" "$_n0")"
  st net-proof-other-program-type-fails 'fail program-type ingress' "$(proof_of "$_n0" "$_s0" "$_t0" "$(swapl "$_q0" 'ingress-program ' 'ingress-program id=7 type=9 tag=00ff name=x')" "$_n0")"
  st net-proof-query-refused-fails 'fail query-ingress EPERM' "$(proof_of "$_n0" "$_s0" "$_t0" "ingress error=EPERM${NL}egress error=EPERM" "$_n0")"
  st net-proof-no-cgroup2-fails 'fail query cgroup-ENOENT' "$(proof_of "$_n0" "$_s0" "$_t0" 'query cgroup-ENOENT' "$_n0")"
  st net-proof-unit-changed-fails 'fail unit-changed' "$(proof_of "$_n0" "$_s0" "$_t0" "$_q0" "$(swapl "$_n0" 'MainPID=' 'MainPID=101')")"
  st net-proof-process-elsewhere-fails 'fail main-process-elsewhere' "$(judge_net_proof "$_nu" "$_n0" 0::/system.slice/other.service "$_s0" "$_t0" "$_q0" "$_n0")"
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
  # The network group's facts and readings.
  sample_network
  st net-control-empty-fails "fail $_fmiss" "$(judge_net_control "$CO" '' "$CB")"
  st net-filter-empty-fails "fail $_fmiss" "$(judge_net_filter pasta '' "$CP" "$FD")"
  st net-filter-one-address-missing-fails "fail $_fmiss" "$(judge_net_filter pasta "$(printf '%s\n' "$FP" | sed 1d)" "$CP" "$FD")"
  st net-filter-no-control-fails 'fail control-missing' "$(judge_net_filter pasta "$FP" '' "$FD")"
  st net-loopback-empty-fails "fail $_fmiss" "$(judge_net_loopback '' "$FB")"
  st net-ipv6-empty-fails "fail $_fmiss" "$(judge_net_ipv6 "$FO" "$FP" '' "$CO" "$CP" "$CB")"
  st net-ipv6-no-control-fails 'fail control-missing outside' "$(judge_net_ipv6 "$FO" "$FP" "$FB" '' "$CP" "$CB")"
  st net-ipv6-malformed-control-fails 'fail control-missing outside' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$(swapl "$CO" 'v6 ' "v6 $NET_V6 ENETUNREACH, x")" "$CP" "$CB")"
  st net-ipv6-no-control-no-route-fails 'fail control-missing bwrap' "$(judge_net_ipv6 "$FO" "$FP" "$FB" "$CO" "$CP" '')"
  st net-dns-empty-fails "fail $_fmiss" "$(judge_net_dns '')"
  st net-dns-no-resolv-fails "fail $_fmiss" "$(judge_net_dns 'dns EPERM')"
  st net-raw-empty-fails "fail $_fmiss" "$(judge_net_raw '')"
  st net-raw-one-missing-fails "fail $_fmiss" "$(judge_net_raw 'raw packet EPERM')"
  st net-other-port-empty-fails "fail $_fmiss" "$(judge_net_other_port '' "$FD")"
  st net-other-port-no-listener-line-fails "fail $_fmiss" "$(judge_net_other_port "$FB" "$(swapl "$FD" 'listener ' '')")"
  st net-other-port-no-seen-line-fails "fail $_fmiss" "$(judge_net_other_port "$FB" "$(swapl "$FD" 'listener-seen ' '')")"
  st net-floor-empty-fails "fail $_fmiss" "$(judge_net_floor '')"
  st net-floor-nothing-read-fails "fail $_fmiss" "$(judge_net_floor .)"
  st net-egress-empty-fails "fail $_fmiss" "$(judge_net_egress '' '')"
  st net-egress-no-listener-line-fails "fail $_fmiss" "$(judge_net_egress "$(swapl "$_e0" 'Listen=' '')" "$_v0")"
  st net-egress-no-user-line-fails "fail $_fmiss" "$(judge_net_egress "$_e0" "$(swapl "$_v0" 'User=' '')")"
  st net-tcp-empty-fails "fail $_fmiss" "$(judge_net_tcp 203.0.113.7:443 '')"
  st net-tunnel-empty-fails "fail $_fmiss" "$(judge_net_tunnel x '' tunnel 200)"
  st net-tunnel-signature-alone-fails "fail $_fmiss" "$(judge_net_tunnel x "tunnel-signature $NET_SIGNATURE" tunnel 200)"
  st net-refusal-no-answer-fails "fail $_fmiss" "$(judge_net_tunnel x "tunnel-signature $NET_SIGNATURE${NL}tunnel status=200" refusal 403)"
  st net-vsock-empty-fails "fail $_fmiss" "$(judge_net_vsock yes '')"
  st net-vsock-no-answer-fails "fail $_fmiss" "$(judge_net_vsock yes 'vsock-mode local')"
  st net-vsock-no-host-answer-fails "fail $_fmiss" "$(judge_net_vsock yes "vsock-mode local${NL}vsock hypervisor ENETUNREACH")"
  st net-lists-empty-fails "fail $_fmiss" "$(judge_net_lists "$_nu" '')"
  st net-lists-no-deny-line-fails "fail $_fmiss" "$(judge_net_lists "$_nu" "$(swapl "$_n0" 'IPAddressDeny=' '')")"
  st net-lists-no-path-line-fails "fail $_fmiss" "$(judge_net_lists "$_nu" "$(swapl "$_n0" 'IPIngressFilterPath=' '')")"
  st net-lists-no-main-process-fails 'fail not-running' "$(judge_net_lists "$_nu" "$(swapl "$_n0" 'MainPID=' 'MainPID=0')")"
  st net-slice-empty-fails "fail $_fmiss" "$(judge_net_slice system.slice -.slice '')"
  st net-programs-empty-fails "fail $_fmiss" "$(judge_net_programs '')"
  st net-programs-one-direction-fails "fail $_fmiss" "$(judge_net_programs "$(printf '%s\n' "$_q0" | sed 2q)")"
  st net-programs-unread-program-fails "fail $_fmiss" "$(judge_net_programs "$(swapl "$_q0" 'egress-program ' '')")"
  st net-proof-empty-fails "fail $_fmiss" "$(judge_net_proof "$_nu" '' '' '' '' '' '')"
  st net-proof-no-cgroup-text-fails "fail $_fmiss" "$(judge_net_proof "$_nu" "$_n0" '' "$_s0" "$_t0" "$_q0" "$_n0")"
  st net-proof-no-second-show-fails "fail $_fmiss" "$(judge_net_proof "$_nu" "$_n0" "0::/system.slice/$_nu" "$_s0" "$_t0" "$_q0" '')"
  FO='' FP='' FB='' FD='' CO='' CP='' CB='' CD='' SHOW=''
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
  planned_lines
  plan_all
  selftest_judgments
  if [ "$ST_FAIL" != 0 ]; then say "self-test: FAILED $ST_FAIL of $ST_N cases"; return 1; fi
  say "self-test: ok, $ST_N cases"
}

do_dry() {
  sample_names
  say "unitproof: dry run RUNID: nothing is started, no program runs and no file is read or written"
  plan_all
  say ""
  planned_lines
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
      "    write RUN/net.py (NET_PY, root 0644)    (the network program, never printed) and RUN/resolv.conf (nameserver $NET_DNS, then $NET_RESOLV_OPTIONS, root 0644)" \
      "    run: cp -- $ME RUN/unitproof.sh    (root 0500: the copy the step runs)" \
      "    run: mkdir -p -- PARENT-OF-RESULTS, recheck every ancestor, then mkdir -m 0700 -- RESULTS    (a new folder, default /root/devlaunch-unitproof/RUNID, kept; an existing one fails the run)"
    return 0
  fi
  RUN=$(mktemp -d /run/ataniq-unitproof.XXXXXX) || refuse run-folder "cannot make the run folder"
  trap on_exit EXIT
  trap 'trap - EXIT; cleanup; exit "$SIG_RC"' HUP INT TERM
  { chmod 0711 "$RUN" && mkdir "$RUN/go" "$RUN/marks-h" "$RUN/marks-w" "$RUN/signal" && chmod 0700 "$RUN/go" && chmod 0755 "$RUN/signal" &&
    chown "$HU:$HG" "$RUN/marks-h" && chown "$WU:$WG" "$RUN/marks-w" && : >"$RUN/units" &&
    printf '%s\n' "$UP_PY" >"$RUN/up.py" && printf '%s\n' "$NET_PY" >"$RUN/net.py" &&
    net_resolv_conf >"$RUN/resolv.conf" && chmod 0644 "$RUN/up.py" "$RUN/net.py" "$RUN/resolv.conf" &&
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
  unset IFS # a signal can come while a list of words is split at the separator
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
  _tl=$(judge_tally "$RUN_PLANNED" "$REPORTED")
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
