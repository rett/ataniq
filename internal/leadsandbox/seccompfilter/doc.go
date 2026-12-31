// Package seccompfilter builds the seccomp program for the sandbox of an agent
// that runs as the user on one machine. Bubblewrap loads the bytes through
// --seccomp. The package installs nothing itself.
//
// The program is for linux/amd64 and allows every call except these:
//
//   - A call of another architecture ends the process, and this is checked
//     before anything else. A 64-bit process can make 32-bit calls, and those
//     have other numbers and have socketcall, whose arguments a filter cannot
//     read.
//   - A call in the x32 range answers ENOSYS, as a kernel without x32 does. The
//     range is every number with the x32 bit, and 512 to 547 without it, which
//     kernels before 5.4 also run (514 is ioctl).
//   - socket and socketpair answer EAFNOSUPPORT, except for AF_UNIX, AF_INET,
//     AF_INET6, and AF_NETLINK with NETLINK_ROUTE. A network namespace does not
//     hold every other family: AF_VSOCK reaches the host of a virtual machine.
//     AF_INET with the type SOCK_PACKET is refused too, because the kernel
//     turns it into AF_PACKET.
//   - ioctl with TIOCSTI or TIOCLINUX answers EPERM. Both can type into the
//     terminal the sandbox shares with the user.
//   - io_uring_setup, io_uring_enter and io_uring_register answer ENOSYS. A
//     ring opens sockets without the socket call.
//   - add_key, request_key and keyctl answer ENOSYS. No namespace holds the
//     kernel's keyrings: whoever runs under a user's own id can link that user's
//     keyring by its number and read its keys.
//
// The kernel reads the family, type, protocol and ioctl request as 32-bit
// values, so the program compares the low 32 bits and ignores the rest.
//
// The program cannot stop the use of a descriptor that is already open or that
// comes in over a Unix socket: a vsock socket made outside and passed in works
// inside. Whoever starts the sandbox or holds the other end of such a socket
// must not pass one.
//
// Namespace and mount calls are allowed, so user namespaces and a nested
// bubblewrap are not refused here. A filter loaded inside can only refuse more.
package seccompfilter
