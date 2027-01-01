package seccompfilter

import (
	"ataniq/internal/sandboxfilter"
	"golang.org/x/sys/unix"
)

// Offsets in struct seccomp_data. An argument's offset is that of its low word.
const (
	offNr   = 0
	offArch = 4
	offArg0 = 16
	offArg1 = 24
	offArg2 = 32
)

const (
	x32Bit = 0x40000000
	// The numbers only x32 uses, which old kernels also run without the bit.
	x32First = 512
	x32Last  = 547

	sockTypeMask = 0xf // the rest of a socket type is flags
)

const (
	load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
	and  = unix.BPF_ALU | unix.BPF_AND | unix.BPF_K
	eq   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
	ge   = unix.BPF_JMP | unix.BPF_JGE | unix.BPF_K
	gt   = unix.BPF_JMP | unix.BPF_JGT | unix.BPF_K
	bits = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
	ret  = unix.BPF_RET | unix.BPF_K

	allow = unix.SECCOMP_RET_ALLOW
	fail  = unix.SECCOMP_RET_ERRNO
)

// Program returns a new copy of the filter program.
func Program() []unix.SockFilter {
	return []unix.SockFilter{
		{Code: load, K: offArch},
		{Code: eq, K: unix.AUDIT_ARCH_X86_64, Jt: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},

		{Code: load, K: offNr},
		{Code: bits, K: x32Bit, Jt: 2},
		{Code: ge, K: x32First, Jf: 2},
		{Code: gt, K: x32Last, Jt: 1},
		{Code: ret, K: fail | uint32(unix.ENOSYS)},

		{Code: eq, K: unix.SYS_IO_URING_SETUP, Jt: 2},
		{Code: eq, K: unix.SYS_IO_URING_ENTER, Jt: 1},
		{Code: eq, K: unix.SYS_IO_URING_REGISTER, Jf: 1},
		{Code: ret, K: fail | uint32(unix.ENOSYS)},

		{Code: eq, K: unix.SYS_ADD_KEY, Jt: 2},
		{Code: eq, K: unix.SYS_REQUEST_KEY, Jt: 1},
		{Code: eq, K: unix.SYS_KEYCTL, Jf: 1},
		{Code: ret, K: fail | uint32(unix.ENOSYS)},

		{Code: eq, K: unix.SYS_IOCTL, Jf: 5},
		{Code: load, K: offArg1},
		{Code: eq, K: unix.TIOCSTI, Jt: 1},
		{Code: eq, K: unix.TIOCLINUX, Jf: 1},
		{Code: ret, K: fail | uint32(unix.EPERM)},
		{Code: ret, K: allow},

		{Code: eq, K: unix.SYS_SOCKET, Jt: 1},
		{Code: eq, K: unix.SYS_SOCKETPAIR, Jf: 10},
		{Code: load, K: offArg0},
		{Code: eq, K: unix.AF_UNIX, Jt: 8},
		{Code: eq, K: unix.AF_INET6, Jt: 7},
		{Code: eq, K: unix.AF_INET, Jf: 3},
		{Code: load, K: offArg1},
		{Code: and, K: sockTypeMask},
		{Code: eq, K: unix.SOCK_PACKET, Jt: 4, Jf: 3},
		{Code: eq, K: unix.AF_NETLINK, Jf: 3},
		{Code: load, K: offArg2},
		{Code: eq, K: unix.NETLINK_ROUTE, Jf: 1},
		{Code: ret, K: allow},
		{Code: ret, K: fail | uint32(unix.EAFNOSUPPORT)},
	}
}

// Bytes returns the program as bubblewrap's --seccomp reads it from its
// descriptor.
func Bytes() ([]byte, error) {
	return sandboxfilter.Encode(Program())
}
