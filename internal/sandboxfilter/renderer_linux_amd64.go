package sandboxfilter

import (
	"errors"

	"golang.org/x/sys/unix"
)

// rendererAllowed are the calls the desk renderer may make, besides the two
// with argument rules below. The list is what a Go program needs to read and
// write descriptors it already holds, allocate, schedule goroutines on the
// threads it has, sleep and exit. Nothing opens a file, makes a socket, starts
// a program, sends a signal to another process or inspects another process.
// getrandom is on it because crypto/rand cannot fail gracefully: a renderer
// path that touches it, directly or through a dependency, would otherwise abort.
// A call that is not listed returns EPERM, including every call a later kernel
// adds.
var rendererAllowed = [...]uint32{
	unix.SYS_READ, unix.SYS_WRITE, unix.SYS_CLOSE,
	unix.SYS_FUTEX,
	unix.SYS_MMAP, unix.SYS_MUNMAP, unix.SYS_MADVISE, unix.SYS_MPROTECT,
	unix.SYS_RT_SIGRETURN, unix.SYS_RT_SIGPROCMASK, unix.SYS_RT_SIGACTION, unix.SYS_SIGALTSTACK,
	unix.SYS_RESTART_SYSCALL,
	unix.SYS_CLOCK_GETTIME, unix.SYS_NANOSLEEP, unix.SYS_CLOCK_NANOSLEEP,
	unix.SYS_EPOLL_CREATE1, unix.SYS_EPOLL_CTL, unix.SYS_EPOLL_WAIT, unix.SYS_EPOLL_PWAIT, unix.SYS_EVENTFD2,
	unix.SYS_SCHED_YIELD,
	unix.SYS_GETPID, unix.SYS_GETTID,
	unix.SYS_GETRANDOM,  // crypto/rand.Read aborts the program when it fails; it opens nothing and signals nothing
	unix.SYS_ARCH_PRCTL, // the Go runtime sets the thread pointer of each new thread
	unix.SYS_EXIT, unix.SYS_EXIT_GROUP,
}

// RendererProgram is the renderer's seccomp program: an allow list over the
// native x86-64 ABI. pid is this process's own ID; tgkill is allowed only
// with it as the thread group, which is how the Go runtime preempts its own
// threads. kill, tkill, prctl, keyctl, perf_event_open, userfaultfd, ptrace,
// sockets, files and exec are refused like every call not listed. clone is
// allowed only to start a thread of this process without a new namespace;
// clone3 reports ENOSYS so a C library falls back to clone. The wrong ABI
// (the 32-bit compatibility table or x32) kills the process.
//
// The program depends on pid, so its digest does too.
func RendererProgram(pid int) ([]unix.SockFilter, error) {
	if pid <= 0 || pid > 1<<31-1 {
		return nil, errors.New("sandboxfilter: invalid process ID")
	}
	const (
		load = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		eq   = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		bits = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		ret  = unix.BPF_RET | unix.BPF_K

		deny = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
	)
	p := []unix.SockFilter{
		{Code: load, K: 4}, // seccomp_data.arch
		{Code: eq, K: unix.AUDIT_ARCH_X86_64, Jt: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
		{Code: load, K: 0}, // nr
		{Code: bits, K: 0x40000000, Jf: 1},
		{Code: ret, K: unix.SECCOMP_RET_KILL_PROCESS},
	}
	for _, nr := range rendererAllowed {
		p = append(p, unix.SockFilter{Code: eq, K: nr, Jf: 1}, unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW})
	}
	return append(p,
		// libc falls back from clone3 to clone only on ENOSYS.
		unix.SockFilter{Code: eq, K: unix.SYS_CLONE3, Jf: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)},
		// tgkill(own process, any of its threads, any signal).
		unix.SockFilter{Code: eq, K: unix.SYS_TGKILL, Jf: 4},
		unix.SockFilter{Code: load, K: 16}, // args[0], low word on x86-64
		unix.SockFilter{Code: eq, K: uint32(pid), Jf: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: ret, K: deny},
		// clone(thread of this process, no namespace).
		unix.SockFilter{Code: eq, K: unix.SYS_CLONE, Jf: 5},
		unix.SockFilter{Code: load, K: 16},
		unix.SockFilter{Code: bits, K: cloneNamespaces, Jt: 2},
		unix.SockFilter{Code: bits, K: unix.CLONE_THREAD, Jf: 1},
		unix.SockFilter{Code: ret, K: unix.SECCOMP_RET_ALLOW},
		unix.SockFilter{Code: ret, K: deny},
		unix.SockFilter{Code: ret, K: deny}), nil
}

// CLONE_NEWTIME occupies a bit of legacy clone's exit signal, not a namespace
// flag on that ABI; no clone with CLONE_THREAD carries an exit signal.
const cloneNamespaces = unix.CLONE_NEWNS | unix.CLONE_NEWCGROUP | unix.CLONE_NEWUTS | unix.CLONE_NEWIPC | unix.CLONE_NEWUSER | unix.CLONE_NEWPID | unix.CLONE_NEWNET
