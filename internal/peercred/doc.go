// Package peercred reads who is at the other end of a Unix-domain socket: the
// user id, the process id and a pidfd of the peer, and from the pidfd the path
// of the peer's control group. Callers use it behind one interface, [Reader],
// so a server can take the peer's credentials before it reads a byte, and so a
// test can inject credentials without a socket ([Fake]).
//
// What the answers are. The kernel records the credentials of the process
// that made the connection (or called socketpair) at that moment, and they
// stay what they were then: a peer that later changes its user id, or hands
// the descriptor to another process, is still reported as it was. The pidfd
// refers to that process alone and keeps the kernel's record of it, but not
// its process id number: once the process has exited and been reaped, the
// number can go to another process. So the number names the peer only while
// the pidfd shows the process alive, and the control group is read through the
// pidfd (the pid is taken from the pidfd and checked again after the read),
// not through the number taken at connection time. A peer that has exited
// leaves a pidfd that still exists: the control group of an exited process is
// reported as an error, not as the group it had. A peer that is alive but not
// visible in the reader's pid namespace is refused with [ErrOtherNamespace].
//
// What they do not prove. The peer is the process that opened the connection,
// not necessarily the one that now reads it: a descriptor can be passed on or
// inherited. The control group says where the kernel put the process, and a
// process of the same user can sometimes move itself or be started in the
// same group; so the group narrows who can pass, and does not make the peer
// trustworthy by itself. The path is relative to the control group namespace
// of the reader, which is the host's unless the reader runs in a container.
//
// The sender of a message. The peer of a connection is not always the process
// that serves it: a client's peer is whoever called listen(2), and when the
// system manager made the listening socket and passed it to a service, that is
// root, not the service. [SendCredentials] and [ReadCredentialed] name the
// process that wrote instead: the writer attaches its own credentials to a
// message (SCM_CREDENTIALS), the kernel refuses any that are not the
// writer's own (unless it is privileged), and the reader, which turns
// SO_PASSCRED on ([PassCredentials], or [PassCredControl] before it connects),
// gets them with the data as a [Sender]. Data written before the reader turned
// the option on carries none, and is refused with [ErrNoSenderCredentials];
// so is a message that passes descriptors, whose copies are closed.
//
// A kernel without SO_PEERPIDFD (before Linux 6.5) gives an error that
// matches [ErrNoPidfd], and the peer is refused: the package never falls back
// to a process id alone.
//
// The package imports the standard library and golang.org/x/sys only. It
// builds the interface and the fake on every platform, and the reader on
// Linux only.
package peercred
