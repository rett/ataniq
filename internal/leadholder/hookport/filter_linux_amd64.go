package hookport

import (
	"fmt"

	"ataniq/internal/sandboxfilter"
	"golang.org/x/sys/unix"
)

// Native x86-64 ABI only. Neither the compat ABI nor x32 uses this table.
// Seccomp cannot inspect open pathnames. Access to /proc/<pid>/mem
// remains subject to the kernel's ptrace access checks.
var denied = [...]uint32{
	unix.SYS_EXECVE, unix.SYS_EXECVEAT,
	unix.SYS_SOCKET, unix.SYS_SOCKETPAIR, unix.SYS_CONNECT,
	unix.SYS_PTRACE, unix.SYS_PIDFD_GETFD, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
	unix.SYS_UNSHARE, unix.SYS_SETNS,
	unix.SYS_MOUNT, unix.SYS_UMOUNT2, unix.SYS_PIVOT_ROOT,
	unix.SYS_FSOPEN, unix.SYS_FSCONFIG, unix.SYS_FSMOUNT, unix.SYS_FSPICK,
	unix.SYS_OPEN_TREE, unix.SYS_OPEN_TREE_ATTR, unix.SYS_MOVE_MOUNT, unix.SYS_MOUNT_SETATTR,
	unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER,
	unix.SYS_CLONE3,
}

// CLONE_NEWTIME occupies a bit of legacy clone's exit signal, not a
// namespace flag on that ABI. unshare and clone3 cover time namespaces.
const cloneNamespaces = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET

func holderProgram() []unix.SockFilter {
	const (
		load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		eq   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		bits = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret  = unix.BPF_RET | unix.BPF_K
	)
	p := []unix.SockFilter{
		{Code: load, K: 4}, // seccomp_data.arch
		{Code: eq, K: unix.AUDIT_ARCH_X86_64, Jt: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: load, K: 0}, // nr
		{Code: bits, K: 0x40000000, Jf: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
	}
	for _, nr := range denied {
		errno := unix.EPERM
		if nr == unix.SYS_CLONE3 {
			errno = unix.ENOSYS // libc can fall back to clone
		}
		p = append(p, unix.SockFilter{Code: eq, K: nr, Jf: 1}, unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(errno)})
	}
	return append(p,
		unix.SockFilter{Code: eq, K: unix.SYS_CLONE, Jf: 3},
		unix.SockFilter{Code: load, K: 16}, // args[0], low word on x86-64
		unix.SockFilter{Code: bits, K: cloneNamespaces, Jf: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
}

// InstallFilter irreversibly restricts this process. The holder calls it
// after starting the sandbox and opening its listeners, before serving.
func InstallFilter() (Filtered, error) {
	program := holderProgram()
	sum, err := sandboxfilter.Digest(program)
	if err != nil {
		return Filtered{}, err
	}
	if err := sandboxfilter.Install(program); err != nil {
		return Filtered{}, fmt.Errorf("hookport: holder filter unavailable: %w", err)
	}
	return Filtered{digest: sum}, nil
}
