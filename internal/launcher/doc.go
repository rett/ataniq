// Package launcher is the root launcher of managed leads: the one process that
// creates and signals the system units of a managed launch. It serves the
// daemon over the broker socket (wire: internal/launcher/brokerwire) and has
// one root-only command, settle. The daemon reaches it through
// internal/launcher/client; the command is cmd/ataniq-launcher.
//
// # What it trusts
//
// Only root's files, read under hostlayout's paths below Config.Root (the
// whole file system in production, a test's own folder in a test): the pinned
// executables and their digests, one instance file per daemon instance and
// one projects file. Every one is opened component by component with
// O_NOFOLLOW and must be owned by root and not group- or other-writable
// (Config files: regular, at most 64 KiB, mode 0644 or stricter; executables:
// regular, mode 0755 or stricter, no setuid, setgid or sticky bit). The trust
// root is read when the server is made and again at every connection and every
// request; a failure refuses that request with trust-root and never says what
// the file held. Nothing in a request sets any of it: the executable, the
// arguments, the account, the slice, the limits, the environment, the home
// key, the log ID, the authority and the incarnation all come from there. The
// instance file's authority is also the ledger's (N1 1.1), so the ledger
// authority is not a key of its own, and the slice is not a key either: it is
// hostlayout's Slice of the instance. A digest is checked before every start, and so are the build tags of
// the executable that is about to be named in the unit, of the peer daemon's
// executable and, at serve start, of the launcher's own: a release launcher
// refuses a canary, owner-channel or dev launch build and a binary that
// carries the dev mark or whose build information cannot be read. The check
// reads the same descriptor it hashed. A swap between this check and the
// manager's exec needs root, which is inside the trust boundary.
//
// At the start of a workload, and nowhere else, the launcher also reads
// root's managed inputs file of the role (the one the workload's --inputs
// names) and, when it names the render gate folder, the host's group file
// etc/group below Config.Root, both with the rules above; see "The render gate
// group".
//
// # What it does
//
// The operations are those of N2 section 3.1. A start passes, in this order,
// the peer check (UID and control group against the instance file, before a
// byte is read), launchrec.VerifyForStart against an Expect made from the
// instance file and the clock, the activation record, root's policy (whose
// last checks are the kernel's ptrace floor, where kernel.yama.ptrace_scope
// below 2, or unreadable, refuses the start with ptrace-scope, then the host's
// vsock mode for new network namespaces, where net.vsock.child_ns_mode other
// than local, or unreadable, refuses it with unavailable, and then, under a
// network policy with an egress proxy only, the port floor: a policy that is
// not ready, or a net.ipv4.ip_unprivileged_port_start that is not above the
// proxy's host port, or unreadable, refuses it with unavailable and one
// journal line, so that no unprivileged account can bind that port while the
// proxy's socket unit is down; all three run at start-holder before any name
// is consumed and at start-workload before the start is sent), the
// consumed-name index, the runtime folders, and only then
// the durable consumed record, the go-file and the one start call. A workload's
// start also reads the host's addresses as its last check and, after the start
// call and the records of it, proves the network limit (see "The network
// limit"). A stop runs
// launchrec.VerifyForStop (no expiry, no decision) and acts only on the two
// names of the verified record, and only on a unit that leadunit.MatchBound
// shows is the unit of the launch; any other loaded unit is unbound and gets
// nothing. The drop-in allow-list is empty, so any drop-in makes a unit
// unbound.
//
// The pseudo-terminal of a launch is opened at start-holder: the launcher
// gives the slave to the workload's user and keeps it until start-workload.
// The holder's standard input is one end of a SOCK_SEQPACKET socket pair
// (internal/launchhandoff) that the launcher makes; it keeps the other end.
// The master reaches the holder in the handoff message, non-blocking, only
// after the holder said it is ready (below). The slave is handed blocking.
// Each goes through a duplicate the launcher wraps after setting the mode, so
// that no Fd call, which os/exec makes for every file it hands down, changes
// it. The holder still must not rely on the mode of its standard input, which
// the system manager may change (devlaunch-unit-proof).
//
// The launch folder also holds state/, the holder's own state folder: the
// holder user and group, mode 0700, made beside ctl/ and removed by retire.
//
// # The render gate group
//
// A workload reaches the render broker's gate socket through one supplementary
// group, the layout's RenderGateGroup, which the launcher adds to the
// workload's transient unit for that start only (SupplementaryGroups, by gid),
// so the group file keeps the group memberless and the broker's gate peers
// file still decides admission. start-workload, after root's policy and the
// consumed index and before anything is written, reads sources.render_gate_dir
// from root's inputs file of the role: no file gives no group; a value that is
// not exactly the layout's RenderSocketDir (the folder the holder binds) or a
// file a rule refuses is trust-root, with nothing sent or written. For the
// folder, the gid is that of the one line of the group in etc/group: a
// canonical id outside systemd's dynamic and overflow ids that no account of
// the trust root has, else trust-root. The group, or none for no member or an
// empty one, is given only when the file is byte for byte the one the holder
// judged: its SHA-256 must be the digest of the approved definition the
// launcher copied into the launch folder at start-holder (start.definition),
// verified against the seat decision of the request's record, which must be
// the line the holder was started with (the consumed record's digest). The
// holder takes only inputs of that digest and pins it for its starter
// (start.inputs_sha256), so root's edit between the two starts is trust-root,
// never a group without the gate bind or a bind without the group. A holder, a
// scratch lead and every service unit never get the group, and nothing but
// this start reads the file: the stops' rebuilt spec has no group, which
// leadunit.MatchBound does not compare.
//
// # The network limit
//
// Every workload is started with a network limit on its own transient unit:
// systemd's IPAddressDeny and IPAddressAllow, in the one start call, so no
// process of the unit runs before the manager has them. The launcher alone
// chooses the lists. They are those of the network policy that
// sandboxnet.ManagedPolicy names, and after its denied prefixes each IPv4
// address of the host's own interfaces, as one /32, that the policy does not
// deny already; a loopback address is never added, and IPv6 is denied whole. No
// request, file or configuration key changes the lists or turns them off, and a
// workload's spec without them does not validate (leadunit.Spec.Validate). A
// holder never has a limit, and the spec that the stops compare a unit with has
// none either: no stop reads the host's addresses.
//
// start-workload reads the addresses once (Config.HostAddrs), as its last
// check, before the go-file is placed and anything is written. When they cannot
// be read, one does not parse, there is none, or more than 64 would be added,
// it answers unavailable: nothing was sent, the slave is still held, and the
// same launch can start its workload later.
//
// After the start the launcher proves the limit as root, on the running unit
// (Config.NetProof, internal/authorityhost/netproof). start-workload records
// the result and the first observation and removes the go-file, as for every
// start; then it waits until the unit is active with a main process, and
// proves that systemd shows exactly the two lists that were sent, that neither
// the unit nor a slice above it sets another filter, address list or
// accounting, and that the kernel has address filter programs attached to the
// unit's control group in both directions. The proof must be of the observed
// invocation and control group. Only then is the answer OK. The wait and the
// proof have ten seconds together and run outside the server's mutex, as the
// holder's wait for ready does: only that reply waits, and the launcher serves
// a stop, fence or retire meanwhile, of the same launch too. The daemon's own
// stop of the same role still waits for the reply, up to the ten seconds,
// because the daemon holds the role's lock during the start. A stop that ends
// the unit before the proof's last read of it makes the start fail; after that
// read the start still answers OK, as it does for a stop that follows the
// answer.
//
// The two kinds of failure differ in what the daemon may conclude. Before the
// send it is unavailable: nothing was started. After the send every failure,
// of the wait and of the proof, is start-lost, never unavailable or unbound:
// the unit may run, so the daemon does not adopt it and closes the launch by
// fence, signal and proof of emptiness. The holder releases the agent only
// after the OK. The launcher itself signals nothing after a failed proof, and
// no stop reads the limit, runs the proof or waits for one. Each proof, passed
// or refused, writes one line to the launcher's journal, with the unit, the
// policy, the number of added host addresses and a refusal's reason.
//
// The filter does not see vsock, by which a virtual machine can reach its host
// or the hypervisor. The host's namespace mode closes it for the sandbox: with
// net.vsock.child_ns_mode = local, every network namespace made afterwards from
// the host's, the one pasta makes for the sandbox included, has a vsock of its
// own that reaches neither. Root sets the mode on the host, and the kernel keeps
// the first value written until a reboot. The launcher only reads it
// (Config.VsockMode), at both starts, and refuses the start with unavailable and
// one journal line unless it is local. No mode, request or file turns the check
// off. The read shows that such a namespace would be local, not that the agent
// runs in one. It is of the launcher's own network namespace, so it is right
// only while the launcher's unit shares the network namespace of PID 1. A host
// without the file (an older kernel, or the vsock module not loaded) refuses
// every managed start. No stop depends on the read.
//
// Not covered:
//
//   - an address the host gets after the start;
//   - other machines on the host's own local network, when that network is
//     outside the policy's ranges: only the host's own address is added, as one
//     /32, and not its network;
//   - an address that reaches the host through address translation, such as a
//     router's forwarded port or a cloud's public address: no interface of the
//     host has it;
//   - sockets that are neither IPv4 nor IPv6, which the filter does not see. The
//     host's namespace mode closes vsock for the sandbox only: the holder and
//     the unit's own programs outside it stay in the host's network namespace,
//     where vsock is unchanged;
//   - a change that root makes to the filter after the proof;
//   - what the attached programs filter, which rests on the settings that
//     systemd shows and not on the kernel's answer (see netproof).
//
// The kernel query exists only for amd64 and arm64, so the launcher builds only
// there.
//
// # The launch secret
//
// start-holder carries the launch's secret, which the daemon drew and keeps in
// memory. The launcher copies it, zeroes the request's copy, and hands it to
// the holder in one message on the socket pair, with the master, and only
// after the holder sent a well-formed ready message, which it sends once it
// made itself non-dumpable. Only a start that answered OK hands anything
// over; after a possibly delivered start with a lost observation the launcher
// discards the master and listens only for a refusal. The wait for ready lasts at most
// launchhandoff.ReadyTimeout and runs outside the server's mutex, after the
// locked part of start-holder and before its reply: only that reply waits, and
// a stop, fence or retire of the same launch may be served meanwhile. The
// holder can answer with a preflight refusal on its own carrier, which the
// launcher returns as holder-refused. The launcher holds the secret
// only during that wait and zeroes it after; no answer, refusal detail, file,
// record line, unit spec or formatted value holds it.
//
// # The activation check
//
// A start is opened only by the owner-signed managed activation record (N6
// 3.3), which is the one check of the four a daemon cannot talk past. At every
// start-holder and start-workload, right after the launch record is verified
// and before anything else is read or written, the launcher calls
// Config.Activation, once (the command passes the activation package's loader,
// which verifies the record's signature against the root-owned pin itself), and
// checks, in this order, stopping at the first failure with no unit, no append,
// no folder and no go-file:
//
//   - the layout names the activation package's record, signature and pin (in
//     a dev launch build the waiver's path and no signature or pin), as both
//     the release and the dev layouts do, else activation-off;
//   - the record is installed and valid: activation-off when absent,
//     activation-invalid when untrusted, damaged or signed by another key;
//   - its epoch is not lower than the highest epoch the launcher accepted, and
//     does not reuse it with another digest: activation-invalid, "rollback";
//   - its instance is the one of the connection's instance file and its scope
//     lists the launch's home and project: activation-mismatch;
//   - the launch record binds exactly its digest (activation_digest):
//     activation-mismatch;
//   - the launcher's own executable hashes to builds.ataniq-launcher, else
//     build-mismatch (also when the command could not hash it);
//   - in a dev launch build only: the waiver-uses record (below) is usable
//     (record-rollback or unavailable), the host shows no production marker
//     under Config.Root (trust-root, with the marker in the detail) and the
//     clock is not behind the record's last line (activation-invalid,
//     "clock-back");
//   - then, in root's policy and after every check of the trust root and the
//     build rule, the peer daemon's executable, read through the peer's pidfd,
//     the holder (at start-holder) and the starter (at start-workload), each
//     hashed through the descriptor already opened for its digest and tag
//     checks, against builds.ataniqd, builds.ataniq-holder and
//     builds.ataniq-probe: build-mismatch.
//
// The record's phase is not checked: both phases allow start, and send and
// interrupt never reach the launcher. A swap of a file between its hash and
// the manager's exec needs root, which is inside the trust boundary (N6 3.3,
// N4 section 0). The record is read again at every start, so a record that
// root removes or renews refuses the next start at once, and the workload of a
// launch whose holder started under an older record is refused (its binding is
// no longer the installed one). Stops never consult the record: a stop must
// work with no record, and running leads keep running and can be stopped
// (N6 3.4).
//
// The highest accepted epoch is kept in the consumed-name record (below), as
// one more kind, activation: start-holder appends it, synced, before the
// consumed line of the launch it accepts, when the accepted epoch and digest
// differ from the last one; a refusal before that step appends nothing, and
// start-workload never appends it. A replay whose activation lines do not rise
// strictly is a broken chain.
//
// # The consumed-name record
//
// consumed.v1.jsonl, a hash-chained file of canonical JSON lines under
// Layout.LauncherState, holds root's memory of every name: consumed before it
// is sent, sent, the result of the call, observed, fenced, gone, never sent or
// ended with the boot, and the highest activation epoch accepted. The file and
// its folder are synced at creation and each append is synced before the next
// step, so a name is durably consumed and sent before the start call. After every append the head file under
// Layout.LauncherRun (the run anchor, which lasts one boot) is replaced. A
// record whose chain or anchor does not agree puts the launcher in degraded
// mode: it refuses starts, observations, fences, retires and consumed
// queries with record-rollback and still serves inspect, signal and empty for
// the invocation the daemon recorded, writing nothing. One launcher holds the
// record's lock.
//
// A name that was consumed and not sent stays open until a newer launch of the
// role is consumed (it can then never be sent: only the newest launch starts
// its workload), a fence closes it, or the launcher restarts (never-sent).
// An open name that was sent keeps the role's next start refused until it is
// fenced or gone, or, for a name of another incarnation or log, until root
// runs settle.
//
// # The waiver-uses record (dev launch build)
//
// A dev launch build keeps one more record, waiver-uses.v1.jsonl under
// Layout.LauncherState (root, 0600), with its run anchor waiver-uses.head under
// Layout.LauncherRun and a torn tail moved to waiver-uses.torn. It follows the
// consumed record's chain and anchor rules in its own file and its own hash
// domain, and takes no lock of its own: the consumed record's lock makes the
// launcher its one writer. The launcher writes it because it is the one party
// a daemon cannot talk past. Its lines, canonical JSON of at most 4 KiB, are of
// five kinds: waiver-seen (once per waiver digest: its epoch, not_after and
// absent checks), start (the launch, project, role, both unit names, the
// waiver, its boot_limit_ns in new records, the decision's card, the two
// build hashes the waiver names and release "dev-local" while the waiver
// lists g12-go. A lead's start line
// always carries its decision, a coordinator's may, and a record that holds a
// start line of any other role, or a lead's without its decision, is not
// trusted), stop (a signal the broker
// delivered, at most one line per launch, unit, signal and party that asked,
// so a daemon cannot grow the file by repeating a signal to a unit that
// outlives it, and a file that already holds repeats is still trusted;
// asked_by is "daemon" or "expiry"),
// refused (a refused start-holder or start-workload of a launch the home
// signed: at most one line per operation, launch and code, so a daemon cannot
// grow the file by repeating refusals) and expired (a seen waiver's time
// has passed, with the launches open then, or null while the consumed record is
// not trusted). Times are not required to rise: a refused or stop line is
// written whatever the clock says, and the clock-back rule compares a start
// with the highest time of the file.
//
// The signed launch record carries the decision card's ID, hash and time.
// The hash binds the card the seat signed, and the seat's journal names its
// key. The daemon's control journal identifies ordinary stop callers. For
// expiry, the dev daemon sends its lifecycle signals in a dedicated frame
// carrying the normal signal body. The launcher verifies the launch's own
// deadline before attributing a delivered daemon signal to expiry.
//
// A start line, and the waiver's when it is new, is synced and anchored before
// the activation epoch and the consumed line of the launch are written, so no
// dev unit is sent without its line on disk; a start line may name a launch
// whose later step failed, and the refused line or the consumed record says
// so. A record that is degraded (its chain or anchor does not agree), failed (a
// write did not complete) or full (64 MiB, which a line past it does not
// enter) refuses starts and never anything else: stops, signals, inspections,
// fences, emptiness proofs and retires are served as in a release build, and
// settle never reads or writes the record. A stop line is written before the
// reply, so an accepted signal's answer waits for one file sync and the
// anchor's; the signal is already delivered and the answer does not depend on
// the append. Root archives the file with the launcher stopped, the file and
// its run anchor together.
//
// `ataniq-launcher devlaunch uses` (root only) prints the record through
// PrintWaiverUses with its chain verdict and the run anchor's: it reads only,
// takes no lock and cuts no torn tail. The launcher watches each seen waiver's
// earlier deadline (wall time or CLOCK_BOOTTIME) independently of broker
// traffic while its process runs and its waiver-uses record is trusted.
// Only a start line of this boot can supply a saved boot limit. To stop
// a launch, the watcher takes the names from both records, reads the
// signed launch.record through trusted
// directories, compares its digest with the consumed record, and applies the
// ordinary stop checks before signalling. At the expiry snapshot, stopping
// means each outstanding group received SIGTERM and still belongs to the
// recorded invocation. Any other unproven stop marks the launch unstoppable. An
// untrusted consumed record gives launches null and unstoppable true. Open
// groups are checked again, with SIGKILL after the two-second SIGTERM grace.
//
// # Go-files
//
// Each unit's start is conditional on its go-file under Layout.LauncherRun. The
// launcher places it just before the name's send, removes it as soon as the
// name is observed, after a start whose unit is not loaded (start-lost), at a
// fence and by settle, and never sends a start for a name whose go-file
// existed before it placed it. The system manager would
// otherwise run a stopping holder a second time under its one-use name when a
// bound workload's start pulls it in.
//
// # Settle
//
// Settle is root's ceremony after a daemon restore or a home re-enrollment: for
// each open name of an instance whose incarnation or log ID the instance file
// no longer names it removes the go-file and inspects, appends fenced for a
// name that is not loaded and reports a loaded one, which root stops first.
// It never signals and never starts.
//
// # What is not here
//
// The drop-in allow-list and the transient fragment path, the socket as the standard input of a
// transient system unit, the PTY handoff and the go-file condition of a
// transient system unit on a real manager (the qualification cases of N2
// section 8) are later rows or qualification. No holder reads the handoff
// yet.
package launcher
