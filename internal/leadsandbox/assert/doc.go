// Package assert holds the start-up assertions of the lead sandbox: the eleven
// of the lead-hosting design (revision 4, section 3.8) and a twelfth for the
// network policy as a table, the spec the holder writes for the probe, the
// checks the probe makes inside the sandbox, the checks the holder makes
// outside, and the report the probe writes. It is a proposal that awaits
// qualification and an owner decision. Nothing here says the sandbox is
// qualified, safe or supported: a report states facts about twelve assertions,
// and a reader decides what to do with them.
//
// # What it holds
//
//   - The table ([Assertions]): the number, a stable ID, the text, where each
//     assertion is checked ([Inside] by the probe, [Outside] by the holder, or
//     [Both]) and the qualification cases of the design (section 7) it maps to.
//   - The [Spec]: JSON, versioned ([SpecVersion]), at most [MaxSpecBytes]
//     (256 KiB), decoded strictly by [DecodeSpec] (an unknown field, a key in
//     another case or written twice, a byte that is not UTF-8, trailing
//     data, an over-long list or a malformed entry is refused with the
//     reason). [NewSpec] builds one from the profile inputs, the expected
//     environment the caller passes (the plan's inside environment, which holds
//     PWD) and the facts of the host. The design lists the eleventh assertion
//     between 7 and 8; the table keeps its number, and it comes after the
//     tenth. The spec and the report have versions of their own, and each
//     reader takes only its own: the holder, the probe and the starter must
//     come from one build.
//   - The inside checks, assertions 1 to 8, 11 and 12, in [RunInside], over a small
//     [System] interface. [HostSystem] is the real one (Linux); tests use a
//     fake. The checks never create a file: writability is asked of the
//     kernel with access(W_OK) and read from the read-only flag of the mount
//     that statx names, and both must say read-only (or, for the two parent
//     folders the lead writes, both must say writable). They issue
//     TIOCSTI on no descriptor that exists and start no process: the package
//     imports no os/exec.
//     Under a policy without an egress proxy, assertion 12 sends one empty
//     datagram to each sentinel of the network policy and asks for two vsock
//     connections that must be refused; under a policy with one it asks more
//     (see below). The only ways a check sends bytes on a connection are
//     [EgressSystem]'s Ask and [SocketSystem]'s AskSocket, under a policy with
//     an egress proxy only, and only to that proxy, on loopback or at its Unix
//     socket.
//   - The outside checks (assertions 9 and 10, and the outside halves of 1, 3,
//     5 and 7): [CheckRoleLockAndLingering] ([CheckAgentUnit] under a
//     policy without a network device), [CheckQualification],
//     [CheckHolderBinds], [CheckCanary], [CheckTIOCSTIOutside] and
//     [CheckStartWalk], and [RunOutside] to run them, behind the interfaces
//     [RoleLock], [Lingering] and [QualificationRecords], which the holder and
//     the daemon implement. The outside half of assertion 7 is the holder's
//     walk of the bind destinations before the start. The walk is not made
//     here: the holder makes it (the mountpoints package has it) and gives
//     what it found as a fact, [StartWalk], which [CheckStartWalk] turns into
//     the result. This package imports no package that walks the file system
//     for it.
//     [QualificationRecord] and [Current] say when a record counts. No store
//     is built here.
//   - The [Report]: [Result]s with a status ([StatusOK], [StatusFailed] or
//     [StatusNotChecked]) and a bounded, escaped detail. [EncodeLine] and
//     [ParseLine] write and read it as one line after [ReportPrefix], with
//     the same strictness about keys;
//     [ParseProbeLine] reads the line of a probe, which holds the inside
//     results 1 to 8, 11 and 12, each once, and no other. [Failed] and
//     [Problems] judge a report against its spec. The report has no field that
//     says the sandbox as a whole passed or is supported.
//   - The [Canary] (Linux): a loopback TCP listener, a second on ::1 when the
//     host has IPv6 loopback (no failure when it has not: [Canary.TCP2] is
//     then empty, and the spec's second address, [Spec.LoopbackTCP2], is
//     left out), and an abstract socket owned by the caller, which count the connections they accept. Assertion
//     3 is checked on both sides: the probe dials the addresses and
//     classifies the failure, and after the probe's report [CheckCanary] says
//     the canary accepted nothing. That count is the evidence independent of
//     the probe's own judgement, and a timeout, which is weaker evidence than
//     a refusal, rests on it. A connection the kernel has completed may
//     still be in the backlog when the count is read, so [CheckCanary] first
//     drains each listener's accept queue to EAGAIN ([Canary.Drain]). A hit
//     fails the check. An incomplete drain, a stopped canary or a previous
//     drain error leaves an empty count not-checked.
//   - The stop rule of the design as constants ([StopTermWait] and the
//     others). The holder implements it.
//
// # The probe and the holder
//
// The contract of the report line, which the probe command and the holder are
// written against:
//
//   - The probe ALWAYS writes its report line to its report descriptor, on
//     success too, before it execs the agent. A probe whose report is
//     [Failed] exits without exec (status 97). The probe marks its own copy of
//     the descriptor close-on-exec, so the exec of the agent closes it there.
//   - The holder owns the other end of that descriptor. It judges a start
//     only by what it reads there and by the probe's exit status: ONE line
//     that [ParseProbeLine] accepts, read with [ReadProbeReport], and no
//     [Problems] for the line with the holder's own results added; or the
//     probe's exit status, which is a start that did not happen. A missing
//     line, end-of-file without a line, or a line that is refused, is not a
//     start.
//   - The holder does not wait for end-of-file. The descriptor is not
//     close-on-exec where the pass-fds step opens it, because bubblewrap must
//     inherit it, and bubblewrap's own processes (its monitor process, which
//     stays for the life of the sandbox) may keep a copy open: no end-of-file
//     comes while the sandbox lives, so waiting for one would never accept a
//     start, or would be dropped in an ad-hoc way. The accepted line is the
//     positive signal. A second line, or any further byte on the channel
//     after the line, is a failure of the start: [CheckNoMore] reports bytes
//     that the caller offers after [ReadProbeReport], and the holder offers
//     the channel before it accepts the start and for as long as it keeps the
//     read end open. [ReadProbeReport] reads one byte at a time and stops at
//     the newline, so nothing after the line is consumed by it.
//   - Two questions about the descriptor are qualification items, and nothing
//     here shows either: whether the descriptor reaches the probe inside the
//     sandbox (bubblewrap's own init may close descriptors it was not told
//     about, so the report descriptor must survive to the probe), and which
//     other processes hold a copy of it (bubblewrap's, and the pass-fds
//     step's).
//   - A line that is seen anywhere else, the terminal in particular, is
//     display only and never input to [Failed] or [FailedAll]. The lead
//     writes to the same terminal after the exec and can print a line with
//     [ReportPrefix]; the report carries the digest of the spec, which the
//     lead can read, so the prefix and the digest authenticate nothing.
//   - The probe makes the results 1 to 8, 11 and 12, the inside half of each
//     assertion that has one, once each. The holder makes the others (the
//     outside half of 1, 3, 5 and 7, then 9 and 10) with [RunOutside], which
//     takes the canary and the fact of the start walk, adds them with
//     [Report.With] and judges the whole with [FailedAll], after the probe's
//     report and before it accepts the start. [ParseLine] reads a full
//     report; the probe's line is read with [ParseProbeLine].
//   - A probe given a release descriptor waits, after a report that passes,
//     for one release frame on it before it starts the agent: the bytes of
//     [ReleaseFrame], [ReleasePrefix], version [ReleaseVersion], the spec
//     digest and the SHA-256 of the exact report line, [ReleaseFrameBytes]
//     long. The frame says which attempt it releases: this spec and this
//     report. The holder makes it from the line it read and accepted, and
//     the probe makes the same bytes from the line it wrote; a holder that
//     kept the parsed report rather than the raw line rebuilds the same line
//     with [EncodeLine]. The frame carries no secret and no signature. What
//     keeps another attempt's frame out is the private descriptor, which the
//     holder makes for one attempt and of which only the holder holds the
//     write end; a signed go is the holder's to verify, never the probe's.
//   - A managed start binds its release to the launch as well: the frame of
//     [BoundReleaseFrame], version [ReleaseVersionBound], at most
//     [MaxBoundReleaseFrameBytes] long, carries the role epoch, the intent and
//     the plan's digest of a [ReleaseBinding] beside the SHA-256 of the report
//     line. The probe takes the first three from its own command line, as
//     [ParseReleaseBinding] reads them, and the fourth from the line it wrote;
//     it takes nothing from the spec, which is a file in the workspace. The
//     frame names one attempt and authenticates nothing. Version 1 keeps its
//     callers.
//
// # Not-checked is not ok
//
// A check that cannot be made (a file that cannot be read, a mount table that
// does not parse, a dial that failed for a reason that does not show the
// address unreachable) is reported as not-checked, with the reason. [Failed]
// treats it as a failure, unless the spec lists the assertion as optional. Only
// assertion 4 (the provider host resolves, [OptionalAssertion]) may be listed,
// and only its own result counts: [Spec.Validate] refuses any other number,
// and the outside half of an assertion is never excused. A failed result is a
// failure whatever the spec says. A result that is missing is a failure.
//
// # Untrusted text
//
// A detail may quote text that a lead or the host controls: a path, an
// environment name, a resolver error. [EscapeDetail] turns invalid UTF-8 and
// every non-printable character into a visible escape and cuts the text to
// [MaxDetailBytes]; [ParseLine] refuses a detail that is not already so.
//
// # Limits stated
//
//   - Assertion 6 looks for host paths at the same place inside. The probe
//     cannot know where a leak would be bound, so assertion 1 also looks in
//     the mount table for the same paths, which a bind mount keeps as its
//     root, and fails a mount whose root, source or mount point is a listed
//     owner or holder path, lies below it, or is one of its ancestors
//     (compared by component). That comparison is by text, and a mount root
//     is relative to its file system: a bind taken from any file system that
//     is not mounted at / (a separate /home, a btrfs subvolume such as @home)
//     has a root that does not start with the host path, and is found by
//     neither check. So assertion 1 also compares by identity: the spec
//     ([Spec.ForbiddenIdentities]) lists the device and inode pairs, as the
//     holder saw them outside, of each owner and holder path that exists and
//     of each of their ancestors up to but not including / (the holder makes
//     the list with [CollectIdentities] and [IdentityPaths], and it goes to
//     the spec in [HostFacts].Identities), and the probe fails the assertion
//     when the identity of any mount point of the table (the first 2048), or
//     of the lead's home, config folder or tree or one of their parents,
//     equals one of them: a bind of an owner folder shows the identity of the
//     folder it was taken from, whatever its path or root. With no identity
//     listed the assertion is not-checked, never ok. The comparison relies on
//     the device and inode numbers of a file being the same outside and
//     inside the sandbox. They are not namespaced, but the device numbers of
//     some file systems are per subvolume (btrfs) and are stable across mount
//     namespaces on one boot only: whether they match between the holder's
//     reading and the probe's on a given host, a subvolume layout in
//     particular, is a qualification item that nothing here shows. The list
//     holds the owner and holder paths and their ancestors, not their
//     descendants, so a bind of a folder BELOW a listed path (say a folder
//     under the owner's .ssh) taken from a file system that is not mounted at
//     / (a separate /home, a btrfs subvolume) is found by neither comparison:
//     its mount root does not start with the host path, and its identity is
//     not in the list. That is a limit of the assertion, and a qualification
//     item: nothing here shows whether a host has such a file system below an
//     owner path. The other
//     runtime's config folder is ok only when it is absent, or an empty
//     folder that is not a mount point and has nothing mounted below it.
//   - Under a policy without a network device the inside half of assertion 1
//     also lists the open descriptors. It fails one above 2 that the spec does
//     not name ([Spec.OpenDescriptors]), but for the Go runtime's own poller,
//     which is close-on-exec and so was not handed over. The check has its place
//     there because such a descriptor shows what assertion 1 hides, and because
//     the numbers and the format of the report stay as they are. It says nothing
//     about what the listed descriptors are.
//   - Assertion 7 is checked on both sides. The outside half is a fact the
//     holder gives ([StartWalk]): it is ok only for a walk that ran to its
//     end, with the previous instance proven stopped, and found no problem;
//     failed, with the first path, when the walk found one; and not-checked
//     for a walk that was not made or was made while a process of the lead
//     may remain, since such a walk says nothing about what the sandbox will
//     find. The package takes the holder's word for both: it cannot see
//     whether the walk was made or the instance stopped. The inside half
//     shows that each of the three paths, and the
//     managed-settings file of assertion 8, is on a read-only mount (found by
//     the mount ID that statx gives, not by the longest mount point above the
//     path, so a later bind that hides an earlier one is seen), that no
//     read-write mount lies at or below it, and that a write is refused by
//     access(W_OK). Where the kernel gives no mount ID (before Linux 5.8) the
//     result is not-checked. That the tree is the lead's own
//     clone, and not below another repository, is the check of the
//     mountpoints package; the probe checks that .git is a folder. For a plain
//     folder ([Spec.Workspace]) the spec claims the three paths or none. With
//     none, a .git of any type fails the assertion. That holds for the start
//     only: the lead can make one in the folder later, which nothing covers.
//   - Assertion 8 shows that the managed-settings file is a regular file on a
//     read-only mount and contains the marker text. It does not parse the
//     file: a file that holds the text where it does not make the hook
//     active passes. That the hook runs is for the qualification case that
//     exercises it. When the spec names the places of a managed instruction
//     file and managed skills ([Spec.ManagedInstructions] and
//     [Spec.ManagedSkills]), it also shows that each is a read-only mount of
//     its own, that every folder above them lies on the root's own mount and
//     that this mount is read-only, that the instruction file holds at least
//     one byte, and that an empty file and an empty folder, read-only mounts
//     too, are at the places in the config folder. It compares no content: the
//     hashes of the two sources are the holder's. The two empty covers lie in a
//     folder the lead can write, so what it shows of them holds for the start
//     only.
//   - In the user mode assertion 2 also looks at the places of that mode
//     (profile.IdentityMode.UserPlaces). It compares /etc/machine-id with the
//     id of the spec ([Spec.MachineID]), which whoever started the sandbox
//     worked out from the host's: the probe cannot tell whether it is the
//     host's own, only that it has the form of one made for a lead. That the
//     two temporary folders are empty holds for the start only. It lists /var
//     and /run and fails on an entry other than the temporary folder and, when
//     the spec places them there ([Spec.QargiRecords]), the Qargi records.
//   - Assertion 5 accepts the sysctl dev.tty.legacy_tiocsti reading 0 and
//     nothing else when the profile names no seccomp filter: a filter that
//     something else loaded is not evidence that TIOCSTI is blocked. When the
//     profile names a filter, the probe requires Seccomp: 2 and reports
//     Seccomp_filters; it does not verify from inside which filter it is. Under
//     a policy without a network device a filter is required, and one harmless
//     call, TIOCSTI on descriptor -1, must give EPERM and not the kernel's own
//     EBADF. That and the socket answers of assertion 12 show what the filter
//     does with these calls, not which filter it is.
//   - Assertion 11 shows that each of the four parent folders (the requests
//     folder, the mailbox, the mail folder and the published folder, at their
//     fixed inside paths) is a folder and a mount of its own, that the mailbox
//     and the published folder are read-only in the way of assertion 7, and
//     that the requests and the mail folder are on a mount that is not
//     read-only and writable by access(W_OK). It says nothing about what is in
//     them. That no coordinator's tree or home is visible is looked for in the
//     ways of assertions 1 and 6, with the same limits: the spec
//     ([Spec.CoordinatorPaths]) lists the two roots of the layout,
//     <state>/coords and <state>/coord-login, which must not exist inside and
//     which no mount may be related to by the text of its root, source or
//     mount point; and it lists identities ([Spec.CoordinatorIdentities]),
//     which no mount point (the first 2048), none of the four folders and no
//     entry of the published folder may have. With no identity listed the
//     assertion is not-checked, never ok. The list holds the paths the holder
//     collected and their ancestors, at most 1024 identities
//     ([MaxCoordinatorIdentities]): the roots ([CoordinatorIdentityPaths])
//     and, when the holder lists them, the folder, tree and home of each
//     coordinator and each shared login ([CoordinatorFolders], which refuses
//     to list more folders than that; a holder of a host with more must
//     choose which it lists). A coordinator that is made after the holder
//     listed them is not in the list, and its tree or home, bound from a file
//     system that is not mounted at /, is found by neither comparison. The probe also lists the published folder
//     (at most 4096 entries, [MaxCoordEntries]; with more the assertion is
//     not-checked) and fails an entry that holds "tree" or "home", which a
//     coordinator's own folder holds and a published one does not. Because
//     the comparison by text includes mount points, a state root that lies
//     below a path that is a mount point inside (/tmp, say) fails the
//     assertion: that is the same rule assertion 1 has for the holder's paths.
//   - Assertion 12 asks nothing for the network policy open. For a policy that
//     limits it has two parts, and both must hold. In the first the probe sends
//     one empty UDP datagram to each denied address of the spec
//     ([Spec.NetworkDenied]) and to the allowed one ([Spec.NetworkAllowed]), on
//     the policy's port. A denied IPv4 address must refuse it with EPERM, the
//     answer of the unit's address filter; the denied IPv6 address with EPERM
//     or ENETUNREACH, because a managed lead has no route for IPv6 (pasta
//     runs with -4); and the allowed address must take it. A denied address that takes it, and an allowed one
//     that gives EPERM, fail the assertion; any other answer (EACCES, no route
//     to an IPv4 address, no socket) is not-checked. In the second part the
//     vsock mode of the network namespace (/proc/sys/net/vsock/ns_mode) must
//     read local: global fails the assertion, and a file that is missing or
//     says anything else leaves it not-checked, in each case before any vsock
//     socket is made. Then a connection to the hypervisor (CID 0) must be
//     refused with ENETUNREACH, and after it one to the host (CID 2). ENODEV
//     from the first says that the machine has no transport to a hypervisor:
//     that is ok, and the host is not asked, since the kernel would send that
//     request to loopback. A connection that is made or in progress fails the
//     assertion; any other answer is not-checked.
//   - Under a policy with an egress proxy there is no allowed address, and
//     assertion 12 has five parts, in this order in its detail: vsock as
//     above; the datagrams to the denied addresses alone; a packet socket and
//     a raw IPv4 socket, which must give EPERM; no DNS (the resolver file is
//     the policy's byte for byte, 127.0.0.1:53 refuses a connection, and the
//     policy's outside loopback address refuses a datagram with EPERM); and
//     the forwarded proxy port, which must open a tunnel to the provider host
//     and refuse each of the policy's refused tunnels, each answer signed for
//     the policy. Through the last four parts any answer that does not prove
//     the limit fails the assertion, and no detail quotes the proxy's answer.
//     The checks need [EgressSystem] for this: a [System] without it fails
//     the assertion. Assertion 4 then requires that the provider host does
//     not resolve: an address or a timeout fails it.
//   - Under a policy without a network device ([sandboxnet.Policy.NoDevice])
//     assertion 12 has five other parts, in this order in its detail. The
//     kernel's tables of the namespace list the device lo and no route, but for
//     the entries that every namespace has. Each denied address, IPv4 and IPv6,
//     refuses the datagram with ENETUNREACH and nothing else. A packet and a
//     vsock socket are refused with EAFNOSUPPORT, the answer of the seccomp
//     filter, and a raw IPv4 socket with EPERM, the kernel's answer to a process
//     without a capability: the filter lets that one through. The resolver file
//     is the policy's, and 127.0.0.1:53 and the policy's outside loopback
//     address refuse a connection. The proxy is asked as above, but over its
//     Unix socket. Any other answer, and a table that cannot be read, fails the
//     assertion. So does a host whose kernel puts a tunnel device (tunl0, sit0)
//     into every new namespace, and one without IPv6. The mode of vsock is not
//     read and no vsock connection is asked for.
//   - What assertion 12 does not show. UDP gives no answer: sent means only
//     that the kernel took the datagram. The check says nothing about the
//     host's own address, which pasta copies inside, so that a send to it
//     stays inside. EPERM can also come from a firewall that root runs on the
//     host: the check shows that the address is refused, not who refuses it.
//     The starter writes the probe's spec file apart from the bytes it sends
//     to the holder, and the report carries only the profile digest, so the
//     holder's comparison of the sentinels with the policy covers the bytes
//     that were sent. The launcher's proof as root (internal/launcher, "The
//     network limit") is the stronger evidence.
//   - The IPv6 datagram of assertion 12 does not exercise the unit's IPv6
//     deny. Under pasta's -4 it fails for want of a route before a filter sees
//     it, so that the sandbox has no IPv6 rests on -4 and on the launcher's
//     comparison of the lists.
//   - Assertion 12 sends real datagrams. The allowed one leaves the host at
//     every managed start, and in a start without the filter the denied ones
//     are sent too, before the start is refused. Under a policy with an egress
//     proxy, the proxy opens one real tunnel to the provider host at every
//     start, and three refused tunnels are asked for.
//   - Assertion 12 needs AF_INET6 and AF_VSOCK sockets inside, and it is strict
//     by decision. A kernel without IPv6 (ipv6.disable=1), or a seccomp filter
//     that refuses either family, leaves it not-checked and so refuses every
//     managed start. So does a namespace without any IPv6 address, not even
//     ::1, where the send gives EADDRNOTAVAIL.
//   - The vsock part of assertion 12 rests on the host's setting
//     net.vsock.child_ns_mode, which gives a new namespace its mode and which
//     root's launcher reads. The mode file is there only on a kernel with
//     vsock namespaces and while its vsock module is loaded. The vsock
//     loopback path (CID 1 and the machine's own CID) and the path to other
//     guests have no sentinel, because a refused connection there looks the
//     same in both modes: they rest on the mode and on root's read. The part
//     shows that the namespace refuses, not that there is no listener.
//   - The checks run once, before the agent starts. They say nothing about
//     what the agent does after it.
package assert
