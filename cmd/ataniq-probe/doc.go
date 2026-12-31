// Command ataniq-probe is the static helper of the lead sandbox proposal. It
// has four modes (the inside mode, the pass-through mode and the two managed
// modes), and it is a proposal that awaits qualification and an owner
// decision: nothing here says the sandbox is qualified, safe or supported, and
// nothing starts a managed lead yet. It states what it does and what it
// checks. Only Linux is supported; on another system the command builds, says
// so on standard error and exits 98. It is built without cgo (CGO_ENABLED=0)
// as a static program, and imports only the standard library,
// golang.org/x/sys/unix and, of this module, the lead sandbox packages assert,
// profile and safefile in every mode (it uses assert, and safefile for the
// walks of the pass-through mode and the dial of the managed modes),
// sandboxforward in the inside mode for a policy without a network device
// only, the leaves sockpin and startwire in the pass-through mode and the
// managed modes (for the gate connection and the start connection), deliverywire in the
// inside mode for strict delivery only, and sandboxstart in the managed modes
// only. The design is the lead-hosting design, sections 1.1, 3.6
// and 3.8, and for the managed modes the managed launch note.
//
// # Inside mode
//
//	ataniq-probe --spec PATH --report-fd N [--release-fd M [--release-expect EPOCH:INTENT:DIGEST [--strict-delivery-v2]]] -- AGENT ARGV...
//
// The probe runs inside the sandbox, as the program the launch plan starts
// last. PATH and AGENT are absolute paths and N and M are descriptors from 3
// to 1023, in decimal digits with no leading zero, and M is not N; the options
// come in any order, --spec and --report-fd once each, --release-fd at most
// once, and --release-expect at most once and only with --release-fd. The
// value of --release-expect is read by assert.ParseReleaseBinding: a role
// epoch of 1 or more in decimal with no leading zero, an intent of 32 and a
// digest of 64 lower-case hex digits. In order, the probe:
//
//  1. Marks descriptor N close-on-exec, before anything else, so that no later
//     step and no exec can leak it. A descriptor that is not open, or that is
//     one of the Go runtime's own (see below), is exit 98.
//  2. With --release-fd only: refuses M when it is one of the Go runtime's
//     own, marks it close-on-exec (it must be open), and checks its kind, which
//     the form decides. Without --release-expect it is a pipe or a FIFO
//     (fstat), open read-only and not with O_PATH (F_GETFL): a regular file, a
//     socket, a terminal, a write-only end and a FIFO open for reading and
//     writing are refused. With --release-expect it is the gate connection: a
//     socket (fstat), not an O_PATH descriptor and open for reading and
//     writing (F_GETFL), a unix socket of the stream type that is not
//     listening (SO_DOMAIN, SO_TYPE and SO_ACCEPTCONN), and the same socket as
//     N (the same device and inode, as the pass-through step placed one
//     connection at both numbers); a pipe, a FIFO, a regular file, a terminal,
//     a datagram or sequenced-packet socket, a socket of another family, a
//     listening socket and a second socket are refused. A refusal is exit 98
//     with one line, before the agent check and the spec, so no report is
//     written. Strict delivery also checks N for read and write access and
//     checks that the socket has a peer. The probe leaves refused descriptors
//     open. From acceptance on, it closes M (and in strict mode N) exactly
//     once on every path. When steps 3 to 6 end the run, any bytes already
//     queued for the probe stay unread.
//  3. Checks that AGENT is an executable regular file (stat, following a
//     link, and faccessat with X_OK for the effective ids), before the checks
//     run. Otherwise it is exit 98 and no report is written: the holder sees
//     the exit status alone.
//  4. Reads the spec: opened without following a link at the last component,
//     it must be a regular file, and assert.DecodeSpec reads at most
//     assert.MaxSpecBytes and refuses anything else. A spec that is refused is
//     exit 98 and no report is written: the holder sees the exit status. With
//     --release-expect, a spec whose digest is not DIGEST is exit 98 as well
//     ("the spec's digest is not the one --release-expect names; no report is
//     written"); the digest is compared and nothing more is taken from the
//     spec. A spec whose network policy has no network device
//     (provider-socket/1) is exit 98 without --release-fd ("the network policy
//     POLICY needs --release-fd; no report is written").
//  5. Runs assert.RunInside against the real system (assert.HostSystem) and
//     writes the one report line (assert.EncodeLine) to descriptor N, in full,
//     on success and on failure: exactly one line, once, and no other byte,
//     here or later (see "The report channel"). Under a policy without a
//     network device assertion 1 also fails for every open descriptor above 2
//     that the spec does not list. So the probe closes and marks none but N
//     and M before the checks: a leaked one must still be seen. A write that
//     fails, or that makes no progress, is exit 98; a partial write is
//     continued until the line is whole.
//  6. Judges the report with assert.Failed. When it says the report does not
//     allow a start the probe exits 97 and executes nothing, after listing the
//     problems on standard error (display only: the holder reads the
//     descriptor and the exit status).
//  7. With --release-fd only: computes the frame this attempt expects,
//     assert.ReleaseFrame of the spec's digest and the report line it wrote,
//     or with --release-expect assert.BoundReleaseFrame of the binding and the
//     report line it wrote (a failure is exit 98), serves strict delivery
//     when selected (see below), closes descriptor N,
//     waits for that frame on M (see "The release channel") and closes M.
//     Without a complete matching frame it is exit 95 with one line, "not
//     released: REASON; the agent is not started", and nothing is executed.
//     Without --release-fd the probe goes on at once, as it always has.
//  8. When descriptor 0 is a terminal, gives the agent a new session with that
//     terminal as its controlling terminal (variant B of the design): setsid,
//     then TIOCSCTTY. When setsid is refused (the probe leads a process
//     group) the agent is started as a child in a new session that has the
//     terminal as its controlling terminal, and the probe waits, forwards
//     SIGTERM, SIGINT, SIGHUP and SIGQUIT to the child and exits with the
//     child's status, or 128 plus the signal number when a signal ended it; it
//     closes its copy of the report descriptor after the child has started
//     (the child has none), unless step 7 closed it already. When descriptor
//     0 is not a terminal it says so on standard error and skips this step.
//     A failure to get the terminal when there is one is exit 98.
//  9. Makes every descriptor above 2 close-on-exec, so that the execve closes
//     it (the agent keeps none), and executes AGENT with the process's
//     environment as Go reads it (see below). The agent starts as the probe's
//     own process, and the exec closes the probe's copy of the report
//     descriptor when step 7 has not closed it. A failure to execute is
//     exit 98. The check of step 3 finds the usual causes (a missing,
//     non-executable or non-regular file), but not all: a file that the
//     kernel does not accept as a program, or one replaced since the check,
//     fails here, after a good report. A holder cannot tell that exit 98 from
//     an agent that started and exited 98. Under a policy without a network
//     device the agent runs under the forwarder instead (see "The forwarder").
//
// The probe issues TIOCSTI only in assertion 5 of a policy without a network
// device, and only on descriptor -1, which is no terminal: the seccomp filter
// must refuse the call. It never creates or writes a file, never adds, removes
// or changes an environment variable, and starts no program but the agent. The
// environment it passes on is what Go reads from the process (os.Environ), and
// that is not always the block it was given: a name that appears twice is
// passed on once, with its first value, and an entry without "=" is passed on
// as it is. Both modes do the same.
//
// # The forwarder
//
// Under a policy without a network device the probe does not become the agent.
// After the release, and never before it, it runs sandboxforward.Run: that
// listens on 127.0.0.1 at the policy's port, then starts AGENT as its child and
// carries each connection to the socket of the egress proxy. The port and the
// socket's path are the values of the policy that the spec names. No option and
// no environment variable changes them.
//
// The agent has descriptors 0 to 2 and nothing else, the same environment, and
// the rights of the probe, as when it is executed in place. The session of
// step 8 is the probe's own, and the agent runs in the probe's process group:
// what the terminal sends reaches it directly, and the probe passes on the
// signals that only the probe gets (see sandboxforward.Run). It passes on no
// SIGINT, SIGQUIT or SIGWINCH while its group is the terminal's foreground
// group, because it cannot tell one that another process sent to the probe
// alone from the terminal's, which the agent has already. The probe exits
// with the agent's status, or 128 plus the signal number when a signal ended
// it. When the forwarder cannot listen, or AGENT cannot be started, it is exit
// 98 with one line and there is no agent. So it is when setsid is refused at
// step 8: there is no waiting parent under this policy.
//
// # The report channel
//
// The contract is the one of the package assert ("The probe and the holder"):
// the holder takes one accepted line as the signal that the probe has reported,
// does not wait for end-of-file, and fails the start on any further byte on the
// channel. So the probe writes exactly one line, the report, to descriptor N in
// every path that writes a report, and nothing else, ever: it writes no second
// line, no marker and no status to it, whether the checks pass or fail, and
// after the write only strict delivery reads on N before closure. The
// descriptor is close-on-exec from the first step, in the process that is
// executed and in the child of the waiting parent, so the agent has no copy;
// copies that other processes of the sandbox hold (bubblewrap's) are not the
// probe's. Standard error is another channel: it holds display-only lines and
// is never part of the report. A refusal before the report (a usage error, a
// report descriptor that is not open or that is one of the Go runtime's own, a
// release descriptor that is refused, an agent that cannot be executed, a spec
// that is refused) writes nothing to the channel, and the holder sees the exit
// status alone. Tests read the channel with the holder's own functions,
// assert.ReadProbeReport and assert.CheckNoMore.
//
// # The release channel
//
// The release descriptor is opt-in: without --release-fd the agent is started
// at once after a report that passes. With --release-fd alone,
// M must be the reading end of a pipe or a FIFO, open read-only, and the
// probe starts the agent only after one complete release frame on it: the
// bytes of assert.ReleaseFrame, "ATANIQ-PROBE-RELEASE v1 spec=SPEC
// report=REPORT" and a newline, assert.ReleaseFrameBytes (166) long, where
// SPEC is the spec's digest and REPORT the SHA-256 of the exact report line
// the probe wrote. The probe reads M one byte at a time with plain read(2) and
// compares each byte at once with the frame it expects; the first byte that
// differs ends the wait ("the frame differs from this attempt's at byte N",
// counted from 0), and so do end-of-file before the last byte ("end of file
// after N of 166 bytes") and a read error other than EINTR, which is retried
// ("reading the release descriptor: ERR"). A non-blocking M is waited on with
// poll(2), without a timeout. It reads at most 166 bytes, so a second frame,
// or any byte after the newline, is never consumed, and it never writes to M.
// There is no timer: the holder ends the wait by closing its end, or by
// stopping the sandbox, and a signal that ends the probe while it waits ends
// it with nothing executed. M is closed before either launch path (direct
// exec or waiting parent), so the agent never has it.
//
// The frame names the attempt and authenticates nothing: what keeps another
// attempt's frame out is the private descriptor, of which only the holder
// holds the write end. A FIFO whose writer is not open yet reads as
// end-of-file, so the holder opens its write end before it starts the sandbox.
// Who else holds a copy of the write end decides whether end-of-file comes
// when the holder closes its own: a qualification item, as for the report
// channel.
//
// The bound form. With --release-expect the frame is the version 2 frame,
// assert.BoundReleaseFrame, "ATANIQ-PROBE-RELEASE v2 epoch=EPOCH intent=INTENT
// spec=DIGEST report=REPORT" and a newline, at most
// assert.MaxBoundReleaseFrameBytes (233) long, and M is the gate connection, a
// connected unix stream socket that is also the report descriptor. It binds
// four things: the role epoch, the intent and the plan's digest, which come
// from the probe's own command line (the launch plan's gate writes them, and
// the plan's argument hash covers them), and the SHA-256 of the report line,
// which the probe computes from the line it wrote. Nothing is taken from the
// spec, which is a file in the workspace: its digest is only compared with
// DIGEST at step 4. The wait is the same: one byte at a time, each compared at
// once, at most the frame's length, no timer, nothing written to M and neither
// direction of the socket shut down; end of file, a partial frame, a frame of
// another version (a version 1 frame differs at the version byte) or of
// another binding is exit 95 and the agent is not started. Both descriptors
// are closed before either launch path. The frame names one attempt and
// authenticates nothing; what keeps another attempt's frame out is the
// connection itself, which the pass-through step made to the pinned start
// socket and the holder admitted by user and control group. Whether the holder
// sees end of file once the probe closed N and M depends on the other copies
// of the connection in the chain: a qualification item [qualify].
//
// # Internal strict delivery
//
// --strict-delivery-v2 is allowed once before -- and requires --release-expect
// and --release-fd. Both sides must select it independently before the attempt.
// It assumes a separately pinned final probe and a trusted holder on a private,
// authenticated gate. The option establishes none of these facts. Current
// managed and waiver paths leave it off. No peer bytes select the mode.
//
// After a passing report the probe lends N to deliverywire.ServeStrictGateV2
// once with DIGEST from the binding and the original line including its LF.
// Delivery requires every check to be OK. The probe receives a rendezvous
// on N and uses a private socket pair for measurement. Failure or expiry
// closes both accepted descriptors and exits 98 without retry or fallback.
// Success still requires the separate bound release on M. The delivery
// deadline never applies to that wait. This adds no launch authorization.
//
// # Pass-through mode
//
//	ataniq-probe pass-fds [--read FD=PATH]... [--write FD=PATH]... [--walk-dir FD ROOT REL]... [--walk-file FD ROOT REL]... [--connect FD,FD2 DEV:INO PATH] -- COMMAND ARGV...
//
// The launch plan puts this step on the host between pasta and bubblewrap,
// because pasta closes every descriptor it inherits before it starts its
// command: it is the last host-side code before bubblewrap, and the only place
// whose descriptors bubblewrap inherits. The options come in any order. FD is
// 3 to 1023 (decimal digits, no leading zero), each at most once whatever the
// option, PATH and COMMAND are absolute paths, and at most 128 descriptors are
// given in all (the two of --connect count): a hard cap. (The plan asks for one per bind row Ataniq
// supplies, 23 in the bind table today, one per extra placeholder of the
// tree, at most 64, the seccomp file and the report channel, 89 at most; 128
// leaves room for rows the table gains.)
//
// A --read file is opened read-only and must be a regular file. A --write file is
// opened write-only, appending, never created and never truncated, and must be
// a regular file or a FIFO. All are opened with O_NOFOLLOW (a link at the last
// component is refused), O_CLOEXEC and O_NOCTTY, and non-blocking while the
// open and the type check last; the flag is cleared afterwards. A --write FIFO
// that no process has open for reading is therefore refused at once (ENXIO,
// exit 98, one line) and does not hold the launch: the holder opens its reading
// end first.
//
// A walk is a bind source of the plan, reached by handle (rule B1 of the
// design, revision 4, section 3.6): --walk-dir for a source that must be a
// folder, --walk-file for one that must be a regular file. ROOT is the folder
// the walk starts from, an absolute clean path, and REL the path of the source
// beneath it, relative and clean, without "..", and "." only with --walk-dir
// (the folder itself). For each walk, in the order given, the probe:
//
//  1. Opens ROOT, once for all the walks that name the same ROOT, without
//     following a symbolic link in any component of it: one openat2 lookup
//     from the root of the file system with RESOLVE_NO_SYMLINKS and
//     RESOLVE_NO_MAGICLINKS (safefile.OpenRootNoLinks). Mount points above
//     ROOT are crossed.
//  2. Opens REL beneath that handle in one openat2 lookup with
//     RESOLVE_BENEATH, RESOLVE_NO_SYMLINKS, RESOLVE_NO_MAGICLINKS and
//     RESOLVE_NO_XDEV, with O_PATH (safefile.Root.OpenDirHandle or
//     OpenFileHandle): no link is followed on any component, the last
//     included, and no mount point below ROOT is crossed. O_PATH opens
//     nothing: a FIFO does not block it and a device's own open does not run.
//  3. Reads the type from the descriptor that lookup returned, not from the
//     name, and refuses anything but a folder (--walk-dir) or a regular file
//     (--walk-file). A file's content is not read, so neither a size nor a
//     link count is looked at.
//  4. Keeps a descriptor of its own on that object (an O_PATH descriptor,
//     close-on-exec until it is placed).
//
// The walks are made before any --read or --write file is opened, so a refused
// source ends the step before the report channel has been opened for writing.
// The first walk that is refused ends the step with exit 96 and one line that
// names the option, the descriptor, the reason, ROOT and REL (the launch plan
// lists which inside path each descriptor is bound at); every descriptor
// opened so far is closed and nothing is executed. There is no fallback to a
// path-based open: where openat2 is not available the walk is refused. The
// descriptor that reaches the command is the one the walk checked, so it
// names the object that was there at the walk, whatever is done to the name
// afterwards (a rename, a link put in its place): a check made earlier, by
// the holder or by anyone, decides nothing here, and this walk is the one
// that counts. Whether the command then binds the object behind the
// descriptor (bubblewrap's --bind-fd and --ro-bind-fd), and closes it before
// it starts what runs inside, is a question about that command which the
// probe does not answer: a qualification item.
//
// Each descriptor is then placed at exactly its number without close-on-exec,
// every other descriptor above 2 is made close-on-exec (the folders the walks
// started from are closed before that), and COMMAND is executed, with ARGV
// (whose first element is COMMAND's own) and the environment as Go reads it
// (see above). Any error other than a refused walk is exit 98 with one line,
// and nothing is executed; so is a number that the Go runtime holds (see
// below).
//
// The checks on a --read or --write path are not atomic with the open, and
// the probe does not try to make them so. A --write path is looked at (lstat)
// before it is opened
// and checked again on the descriptor it opened; a --read path is checked only
// on the descriptor, after the open, so a device node at a --read path is
// opened (without becoming a controlling terminal, and not blocking) before it
// is refused. O_NOFOLLOW covers the last component only. Whoever can rename or
// replace an entry in a folder on the path can change what the probe opens
// between the look and the open. So every path given with --read or --write
// must lie in a folder that only the holder can write, and nobody else may be
// able to change a folder above it; the launch plan requires the report path
// to lie directly in a folder the holder owns. The probe does not reopen the
// descriptor through /proc to compare it with the first look. A walk has no
// such gap below ROOT: the lookup and the check are on one descriptor. Above
// ROOT a walk refuses a link and nothing else, so ROOT and the folders above
// it must be ones no sandbox can write (the plan and the holder choose ROOT:
// the state root for a source below it, else the folder that holds the
// source).
//
// # The gate connection
//
// --connect FD,FD2 DEV:INO PATH, given at most once, makes the one channel to
// the holder that the workload user cannot replace, and places it for the
// program that is executed. FD and FD2 are two different descriptor numbers
// (3 to 1023, none that another option gives), DEV:INO is the device and inode
// of the socket in decimal (no sign, no leading zero, the inode not 0, at most
// 20 digits and 64 bits each), and PATH is the socket's path, absolute and
// clean, not "/", at most 4095 bytes. The values are checked as text when the
// command line is read; what PATH names is looked at when the connection is
// made, after every walk and every --read and --write file, so a refused
// source or file (exit 96 or 98) ends the step before any connection exists.
// In order, the step:
//
//  1. Opens the folder of PATH without following a symbolic link in any
//     component of it, as the root of a walk is opened
//     (safefile.OpenRootNoLinks).
//  2. Pins the entry beneath that folder (sockpin.OpenExpect), opened with
//     O_PATH and no link followed, and refuses it unless it is a socket with
//     exactly the device and inode of DEV:INO, read from the pinned
//     descriptor: a replaced entry, a link and a file of another type are
//     refused, and nothing is connected.
//  3. Connects a stream socket through the pin, never by name, so no name is
//     looked up between the check and the connect and the address is short at
//     any length of PATH. Nothing listening, and a listener whose queue is
//     full, are refused at once.
//  4. Waits up to 10 seconds, with poll(2) and a deadline, for the holder's one
//     admission byte (startwire.GateAdmit), and executes nothing without it.
//     It reads that one byte and nothing more: what follows on the
//     connection belongs to the program that is executed. End of file before
//     the byte, a read error, another byte and the deadline are each a
//     refusal, and the line shows no byte the peer sent.
//  5. Places the connection at FD and a second descriptor of it at FD2,
//     without close-on-exec, both counted toward the cap of 128. No
//     descriptor of the folder or the pin is open then, and the connection is
//     blocking and not shut down in either direction.
//
// Any failure is exit 98 with one line and nothing is executed: a failed
// connect or wait closes every descriptor opened so far, and a connection
// reaches the program at both numbers or at neither. --read and --write are
// not changed by this option. Nothing passes --connect yet.
//
// # Managed modes
//
//	ataniq-probe --managed-start --hook-dir HOOKDIR [--recordings DIR] --inputs INPUTS
//
// The start mode is the starter of a managed lead's workload unit. The
// launcher fixes its command line, and the path of root's inputs file comes
// from that command line and from nowhere else: the probe reads no
// environment variable and takes no path from a layout or from the holder. The
// options come in any order, each once, with nothing else; HOOKDIR, DIR and
// INPUTS are absolute and clean paths other than "/", a value never starts
// with "--", and INPUTS ends in PROJECT/NAME.json below a folder (the text
// only: the project and the lead role are judged by the sequence). DIR is the
// host's recordings folder, which the start lists as a holder path that no
// bind may reach. The option is optional for the parser: the holder names the
// folder from its own layout and refuses a starter whose holder paths are not
// its own, so a start in which only one half names it is refused before the
// workload runs. The launcher always names it. Every
// refusal before the connection is exit 98 with one line, sends nothing and
// starts nothing. In order, the probe:
//
//  1. Reads the command line, then asks sandboxstart.LaunchFolderOf of
//     HOOKDIR: its last element must be a stem under a folder named hook; the
//     probe holds no stem grammar of its own. A refusal is a usage error and
//     nothing has been asked of anything else.
//  2. Makes itself not dumpable (prctl PR_SET_DUMPABLE), the first call that
//     touches the process, then makes every descriptor above 2 close-on-exec,
//     so nothing the unit inherited reaches a tool or the child.
//  3. Reads its own control group from /proc/self/cgroup (the one line of
//     cgroup version 2; anything else is refused). The group's leaf must be
//     exactly STEM-workload.service, STEM being the last element of HOOKDIR
//     (otherwise start-launch), and its cgroup.procs must hold this process
//     and no other (otherwise check-failed). That says nothing ran in the
//     unit before the probe; it proves nothing about an earlier launch.
//  4. Dials start.sock, and every refusal of this step is start-peer. It opens
//     HOOKDIR without following a link in any component
//     (safefile.OpenRootNoLinks) and requires a folder of another user than
//     its own, in its own group, of mode 2750. It pins the entry start.sock
//     beneath the open folder (sockpin.Open: a socket, no link followed),
//     connects through the pin, never by a path, and closes the pin and the
//     folder. Before the first byte it asks the kernel who listens
//     (SO_PEERCRED for the user, SO_PEERPIDFD for the process, its pid from
//     the descriptor's own information, then its control group, the pid read
//     again and the process polled for its end): the listener must be the hook
//     folder's owner, in the control group of this probe's own with the leaf
//     replaced by STEM-holder.service. A sibling holder that replaced the
//     socket is refused here. Nothing is sent to a listener that is refused.
//  5. Hands the connection and its own facts to sandboxstart.RunWorkload:
//     HOOKDIR and INPUTS as they are, the identity the pin read, the
//     identities of its working folder and of its own executable, its group,
//     and root's read rule, set member by member (root "/", owner 0). Steps 5
//     to 11 and 14 of the sequence are RunWorkload's, with the end it writes.
//     The connection is close-on-exec and never reaches the child.
//  6. Is the launcher and the child that RunWorkload asks for (steps 12 and 13
//     of the sequence). It starts only a vector whose first element is an
//     absolute, clean path of a regular file owned by root that group and
//     others cannot write (no link followed). When it has a controlling
//     terminal it gives it up first (TIOCNOTTY, with the hangup that follows a
//     session leader's release caught and awaited, so it ends neither the probe
//     nor the child). It catches SIGTERM, SIGINT, SIGHUP and SIGQUIT, then
//     starts the vector in a new session, with the three standard streams and
//     no other descriptor, an empty environment, "/" as its folder and no
//     controlling terminal (the inside mode takes it). It forwards the four
//     signals to the child, stops the child's process group on request
//     (SIGTERM, then SIGKILL after the grace) and reports how it ended.
//
// The probe exits with the child's status, or 128 plus the signal number when
// a signal ended it, with no line on standard error, when the sequence says
// the child exited. Every other result is exit 98 with one line.
//
// Nothing starts a managed lead yet: the holder's release seam is empty in
// every build, and no build runs this mode outside its tests.
//
//	ataniq-probe --managed-prepare --inputs INPUTS
//
// The prepare mode is root's provisioning step, run once as the workload user
// before root writes the stamp: it makes the lead's folders and mount points
// in the workspace and checks them. Root's printed kit step is the only
// caller; no other code runs it. Its command line is --inputs INPUTS alone,
// with the rules of the start mode's INPUTS, and --hook-dir and --recordings
// are refused. In order, the probe:
//
//  1. Reads the command line. A refusal is exit 98 with "ataniq-probe: usage:
//     managed-prepare: REASON", and nothing has been asked of anything else.
//  2. Makes itself not dumpable and every descriptor above 2 close-on-exec, as
//     step 2 of the start mode does.
//  3. Refuses to go on when its user is root, and when the leaf of its own
//     control group is the name of a one-use unit of a launch,
//     STEM-workload.service or STEM-holder.service with a STEM that the start
//     mode accepts in a hook folder's name (the same stem check). A control
//     group that cannot be read is refused too. The code is check-failed.
//  4. Hands its facts to sandboxstart.PrepareWorkspace, steps P4 to P8 of the
//     sequence (root's file by the read rule, the tools, the workspace lock,
//     the lead's folders and mount points, then the checks), with INPUTS as it
//     is, the identities of its working folder and of its own executable, its
//     user and group, and root's read rule set member by member.
//  5. On success exits 0 with exactly one line on standard error,
//     "ataniq-probe: managed-prepare: done: the folders and mount points are
//     made and checked; the stamp is root's". A refusal is exit 98 with one
//     line, "ataniq-probe: managed-prepare: CODE: DETAIL", CODE a code of the
//     end list other than exited (check-failed for the probe's own refusals,
//     and for a code outside the list) and DETAIL fixed words or the escaped
//     text of an error that holds no value.
//
// The mode writes no stamp, runs no git, starts no process, writes nothing to
// standard output and nothing outside the workspace. Nothing starts a managed
// lead yet.
//
// # Descriptors are closed by the exec
//
// Both modes close descriptors by close_range(2) with CLOSE_RANGE_CLOEXEC (and
// by listing /proc/self/fd where the kernel does not have it): the descriptor
// stays open in the probe until the execve, which closes it. Closing it at once
// could pull a descriptor out from under the Go runtime, which may hold one of
// its own, and the program that is executed sees the same descriptors either
// way.
//
// The runtime holds descriptors of its own (its poller's eventpoll and
// eventfd, at the lowest free numbers, 3 and 4 when everything else is closed)
// when any of descriptors 0 to 2 is non-blocking as the program starts: the os
// package registers a non-blocking standard stream with the poller before main
// runs. A file placed over one of them would be used by the runtime before the
// execve (an epoll wait on a regular file makes the runtime throw, and its
// wake-up writes eight bytes to whatever file it finds), and a report written
// to one would not reach the holder. So the pass-through mode refuses, before
// it opens anything, a number that is an eventpoll or an eventfd descriptor
// (exit 98, one line), and the inside mode refuses such a number as the report
// descriptor in the same way. The probe cannot tell the runtime's eventpoll or
// eventfd from one that the caller passed, so it refuses both; any other
// descriptor inherited at a target number is still replaced, as before.
//
// The runtime's cgroup-aware default for GOMAXPROCS would add one more: in a
// process whose cgroup has the cpu controller (a service of the system
// manager has it, a login session often does not) it opens the cgroup's cpu.max
// and keeps it open, close-on-exec, at the lowest free number, which is 3 when
// the caller closed everything else. The probe could not tell that file from
// one the caller passed, and with a file placed over it the runtime would
// read that file as its CPU limit. So the probe turns the feature off in the
// program itself, with a go:debug directive (containermaxprocs=0), and holds no
// such descriptor: its descriptors above 2 are the caller's, and the poller's
// described above. A GODEBUG setting in the probe's environment overrides the
// directive, so a caller must not start it with containermaxprocs=1.
//
// # Exit statuses and standard error
//
//   - 0 is never returned by the inside and pass-through modes: a successful
//     execve replaces them. A probe that is the agent's parent, as a waiting
//     parent or as the forwarder, returns the agent's status, and the start
//     mode the child's, 0 included.
//   - 95: the inside mode was given a release descriptor, and it reached
//     end-of-file, broke off or did not match before a complete release
//     frame (the bound one, with --release-expect), or could not be read. Standard error holds one line,
//     "ataniq-probe: not released: REASON; the agent is not started". Nothing
//     was executed.
//   - 96: the pass-through mode refused a bind source in its walk. Standard
//     error holds one line, "ataniq-probe: pass-fds: OPTION FD: REASON (folder
//     ROOT, path REL)", with ROOT and REL quoted and each cut to 150 bytes.
//     Nothing was executed.
//   - 97: the inside checks did not pass. Standard error holds a first line
//     "ataniq-probe: the inside checks did not pass: N problems; the agent is
//     not started" and then one line per problem, "ataniq-probe:   assertion
//     K (ID): failed: DETAIL" (or "not checked", or "no result"), at most 40
//     of them. Every line is escaped (assert.EscapeDetail) and at most 512
//     bytes.
//   - 98: a usage error, "ataniq-probe: usage: REASON" (inside mode),
//     "ataniq-probe: usage: pass-fds: REASON", "ataniq-probe: usage:
//     managed-start: REASON" or "ataniq-probe: usage: managed-prepare:
//     REASON", or any other failure to do what
//     the command is for, "ataniq-probe: MESSAGE", always one line. With
//     --release-expect, a release descriptor that is not the report
//     descriptor's own connected unix stream socket ("cannot use the release
//     descriptor M: REASON") and a spec whose digest is not DIGEST ("the
//     spec's digest is not the one --release-expect names; no report is
//     written") are 98 too. A refused
//     --connect, and a missing or wrong admission byte, are 98 too, with
//     "ataniq-probe: pass-fds: --connect FD,FD2: REASON (path PATH)", PATH
//     quoted and cut to 150 bytes. Nothing was executed.
//
// The start mode's status is the child's own when the sequence says it exited
// (its code, or 128 plus the signal that ended it); it is 98 otherwise, with
// one line and no byte a peer sent: "ataniq-probe: managed-start: CODE:
// REASON" for a refusal before the connection, CODE being check-failed,
// start-launch or start-peer and REASON fixed words, and "ataniq-probe:
// managed-start: CODE (step STEP)" for the sequence's result, CODE a code of
// the end list and STEP one to 40 bytes of a-z, 0-9 and hyphen ("ataniq-probe:
// managed-start: a code outside the list" when it is not, and the child's
// status is never guessed).
//
// The prepare mode's status is 0 with the one line of its success, and 98 with
// the one line of its refusal, as above.
//
// A parent that waited for the agent returns the agent's own status, which can
// be 95 to 98 too.
//
//go:debug containermaxprocs=0
package main
