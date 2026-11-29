package sandboxfilter

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

func init() {
	childModes["renderer-kill"] = rendererKillChild
	childModes["renderer-socket"] = rendererSocketChild
	childModes["renderer-go"] = rendererGoChild
	childModes["renderer-rand"] = rendererRandChild
	n4Case("RendererAllowListRefusesKill", func(t *testing.T) {
		got := runChild(t, "renderer-kill")
		want := map[string]string{
			"before-kill-self": "ok", "before-kill-parent": "ok", "before-tkill": "ok", "before-tgkill-parent": "ok", "before-tgkill-self": "ok",
			"after-kill-self": "EPERM", "after-kill-parent": "EPERM", "after-tkill": "EPERM", "after-tgkill-parent": "EPERM",
			"after-tgkill-self": "ok", // the Go runtime preempts its own threads with it
			"after-prctl":       "EPERM", "after-keyctl": "EPERM", "after-perf-event-open": "EPERM", "after-userfaultfd": "EPERM", "after-ptrace": "EPERM",
			"after-clone-namespace": "EPERM", "after-clone3": "ENOSYS",
		}
		compare(t, got, want)
	})
	n4Case("RendererAllowListRefusesSocket", func(t *testing.T) {
		got := runChild(t, "renderer-socket")
		want := map[string]string{
			"before-socket-unix": "ok", "before-socket-inet": "ok", "before-openat": "ok",
			"after-socket-unix": "EPERM", "after-socket-inet": "EPERM", "after-socket-netlink": "EPERM", "after-socketpair": "EPERM",
			"after-connect": "EPERM", "after-bind": "EPERM", "after-openat": "EPERM", "after-execve": "EPERM", "after-pipe-in-hand": "ok",
			"after-socket-unix-old-thread": "EPERM",
		}
		compare(t, got, want)
	})
	n4Case("RendererRunsGoOnItsDescriptors", func(t *testing.T) {
		got := runChild(t, "renderer-go")
		if got["workload"] != "ok" {
			t.Fatalf("workload: %v", got)
		}
	})
	n4Case("RendererAllowsCryptoRand", func(t *testing.T) {
		got := runChild(t, "renderer-rand")
		want := map[string]string{"before-rand": "ok", "after-rand": "ok", "after-getrandom": "ok", "after-open": "EPERM"}
		compare(t, got, want)
	})
	n4Case("RendererProgramShape", func(t *testing.T) {
		p, err := RendererProgram(4242)
		if err != nil {
			t.Fatal(err)
		}
		p2, _ := RendererProgram(4242)
		p3, _ := RendererProgram(4243)
		d, _ := Digest(p)
		d2, _ := Digest(p2)
		d3, _ := Digest(p3)
		if d != d2 || d == d3 {
			t.Fatal("digest must be stable for a pid and depend on it")
		}
		// No listed call may be one the renderer must be refused.
		for _, nr := range []uint32{
			unix.SYS_KILL, unix.SYS_TKILL, unix.SYS_TGKILL, unix.SYS_SOCKET, unix.SYS_SOCKETPAIR, unix.SYS_CONNECT, unix.SYS_BIND,
			unix.SYS_OPEN, unix.SYS_OPENAT, unix.SYS_EXECVE, unix.SYS_EXECVEAT, unix.SYS_PRCTL, unix.SYS_PTRACE, unix.SYS_KEYCTL,
			unix.SYS_PERF_EVENT_OPEN, unix.SYS_USERFAULTFD, unix.SYS_CLONE, unix.SYS_CLONE3, unix.SYS_FORK, unix.SYS_VFORK,
			unix.SYS_PIDFD_OPEN, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_PIDFD_GETFD, unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
			unix.SYS_IO_URING_SETUP, unix.SYS_UNSHARE, unix.SYS_SETNS, unix.SYS_MOUNT, unix.SYS_BPF,
		} {
			if slices.Contains(rendererAllowed[:], nr) {
				t.Fatalf("syscall %d is in the allow list", nr)
			}
		}
		// Every program ends in a return, and the last instruction refuses.
		last := p[len(p)-1]
		if last.Code != unix.BPF_RET|unix.BPF_K || last.K != unix.SECCOMP_RET_ERRNO|uint32(unix.EPERM) {
			t.Fatalf("default is not EPERM: %+v", last)
		}
		if _, err := RendererProgram(0); err == nil {
			t.Fatal("pid 0 accepted")
		}
		t.Run("Decisions", rendererDecisions)
	})
}

// rendererDecisions runs the program over chosen calls, with no kernel in
// between: the ABI prologue, tgkill's process rule and clone's namespace rule.
func rendererDecisions(t *testing.T) {
	{
		const pid = 4242
		p, err := RendererProgram(pid)
		if err != nil {
			t.Fatal(err)
		}
		const (
			kill  = unix.SECCOMP_RET_KILL_PROCESS
			allow = unix.SECCOMP_RET_ALLOW
			eperm = unix.SECCOMP_RET_ERRNO | uint32(unix.EPERM)
			nosys = unix.SECCOMP_RET_ERRNO | uint32(unix.ENOSYS)

			thread = unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_THREAD | unix.CLONE_SYSVSEM
		)
		x86 := uint32(unix.AUDIT_ARCH_X86_64)
		decide := func(name string, arch, nr uint32, arg0 uint64, want uint32) {
			t.Helper()
			if got := runBPF(t, p, arch, nr, [6]uint64{arg0}); got != want {
				t.Errorf("%s: %#x, want %#x", name, got, want)
			}
		}
		// The ABI prologue: the 32-bit table and the x32 bit are not this
		// program's calls, whatever the number, and kill the process.
		for _, arch := range []uint32{unix.AUDIT_ARCH_I386, unix.AUDIT_ARCH_ARM, unix.AUDIT_ARCH_AARCH64, 0} {
			decide(fmt.Sprintf("arch %#x getpid", arch), arch, unix.SYS_GETPID, 0, kill)
			decide(fmt.Sprintf("arch %#x write", arch), arch, unix.SYS_WRITE, 0, kill)
			decide(fmt.Sprintf("arch %#x kill", arch), arch, unix.SYS_KILL, 0, kill)
		}
		for _, nr := range []uint32{unix.SYS_GETPID, unix.SYS_WRITE, unix.SYS_KILL, unix.SYS_SOCKET, unix.SYS_CLONE} {
			decide(fmt.Sprintf("x32 bit on %d", nr), x86, nr|0x40000000, 0, kill)
		}
		decide("x86-64 getpid", x86, unix.SYS_GETPID, 0, allow)
		decide("x86-64 kill", x86, unix.SYS_KILL, 0, eperm)
		decide("x86-64 socket", x86, unix.SYS_SOCKET, 0, eperm)
		decide("x86-64 call a later kernel adds", x86, 1000, 0, eperm)
		decide("x86-64 clone3", x86, unix.SYS_CLONE3, 0, nosys)
		// tgkill only within this process.
		decide("tgkill own pid", x86, unix.SYS_TGKILL, pid, allow)
		decide("tgkill another pid", x86, unix.SYS_TGKILL, pid+1, eperm)
		// clone: a thread of this process, and no namespace flag with it. The
		// namespace rule is tried alone: CLONE_THREAD is set in every case, and
		// the kernel is not asked, so its own refusals do not hide the filter's.
		decide("clone thread", x86, unix.SYS_CLONE, thread, allow)
		decide("clone without CLONE_THREAD", x86, unix.SYS_CLONE, thread&^unix.CLONE_THREAD, eperm)
		decide("clone plain fork", x86, unix.SYS_CLONE, uint64(unix.SIGCHLD), eperm)
		var all uint64
		for _, ns := range []uint64{
			unix.CLONE_NEWNS, unix.CLONE_NEWCGROUP, unix.CLONE_NEWUTS, unix.CLONE_NEWIPC,
			unix.CLONE_NEWUSER, unix.CLONE_NEWPID, unix.CLONE_NEWNET,
		} {
			all |= ns
			decide(fmt.Sprintf("clone thread with namespace flag %#x", ns), x86, unix.SYS_CLONE, thread|ns, eperm)
			decide(fmt.Sprintf("clone thread without CLONE_THREAD, flag %#x", ns), x86, unix.SYS_CLONE, (thread|ns)&^unix.CLONE_THREAD, eperm)
		}
		if all != cloneNamespaces {
			t.Errorf("namespace flags tried %#x differ from the ones the program refuses %#x", all, cloneNamespaces)
		}
	}
}

// runBPF runs a classic BPF seccomp program over one system call and returns
// its verdict. It knows the few instructions the programs here use.
func runBPF(t *testing.T, prog []unix.SockFilter, arch, nr uint32, args [6]uint64) uint32 {
	t.Helper()
	data := make([]uint32, 16) // seccomp_data: nr, arch, ip (2 words), args (12 words)
	data[0], data[1] = nr, arch
	for i, a := range args {
		data[4+2*i], data[5+2*i] = uint32(a), uint32(a>>32)
	}
	var acc uint32
	for pc := 0; pc < len(prog); pc++ {
		in := prog[pc]
		switch in.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			if in.K%4 != 0 || int(in.K/4) >= len(data) {
				t.Fatalf("pc %d: load at %d", pc, in.K)
			}
			acc = data[in.K/4]
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			pc += int(in.Jf)
			if acc == in.K {
				pc += int(in.Jt) - int(in.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			pc += int(in.Jf)
			if acc&in.K != 0 {
				pc += int(in.Jt) - int(in.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return in.K
		default:
			t.Fatalf("pc %d: instruction %#x is not interpreted", pc, in.Code)
		}
	}
	t.Fatal("program ends without a return")
	return 0
}

func compare(t *testing.T, got, want map[string]string) {
	t.Helper()
	for k, w := range want {
		if got[k] != w {
			t.Errorf("%s: got %q, want %q", k, got[k], w)
		}
	}
	for k := range got {
		if _, ok := want[k]; !ok {
			t.Errorf("unexpected line %s %s", k, got[k])
		}
	}
}

func report(name string, e unix.Errno) { fmt.Printf("%s %s\n", name, errName(e)) }

func raw(nr uintptr, a ...uintptr) unix.Errno {
	var v [6]uintptr
	copy(v[:], a)
	_, _, e := unix.RawSyscall6(nr, v[0], v[1], v[2], v[3], v[4], v[5])
	return e
}

func installRenderer() {
	p, err := RendererProgram(os.Getpid())
	if err != nil {
		childError("program", err, false)
	}
	if err := Install(p); err != nil {
		childError("install renderer", err, true)
	}
}

func rendererKillChild() {
	runtime.LockOSThread()
	pid, ppid, tid := uintptr(os.Getpid()), uintptr(os.Getppid()), uintptr(unix.Gettid())
	phase := func(prefix string) {
		report(prefix+"-kill-self", raw(unix.SYS_KILL, pid, 0))
		report(prefix+"-kill-parent", raw(unix.SYS_KILL, ppid, 0))
		report(prefix+"-tkill", raw(unix.SYS_TKILL, tid, 0))
		report(prefix+"-tgkill-parent", raw(unix.SYS_TGKILL, ppid, ppid, 0))
		report(prefix+"-tgkill-self", raw(unix.SYS_TGKILL, pid, tid, 0))
	}
	phase("before")
	installRenderer()
	phase("after")
	report("after-prctl", raw(unix.SYS_PRCTL, unix.PR_GET_DUMPABLE))
	report("after-keyctl", raw(unix.SYS_KEYCTL, 0, 0))
	report("after-perf-event-open", raw(unix.SYS_PERF_EVENT_OPEN, 0, 0, ^uintptr(0), ^uintptr(0), 0))
	report("after-userfaultfd", raw(unix.SYS_USERFAULTFD, 0))
	report("after-ptrace", raw(unix.SYS_PTRACE, unix.PTRACE_ATTACH, ppid))
	// A clone with a namespace flag, and the clone3 a C library tries first.
	report("after-clone-namespace", raw(unix.SYS_CLONE, unix.CLONE_NEWUTS))
	report("after-clone3", raw(unix.SYS_CLONE3, 0, 0))
}

func rendererSocketChild() {
	runtime.LockOSThread()
	// A thread that exists before installation must be covered too (TSYNC).
	old := make(chan chan unix.Errno)
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		close(ready)
		for reply := range old {
			fd, _, e := unix.RawSyscall(unix.SYS_SOCKET, unix.AF_UNIX, unix.SOCK_STREAM, 0)
			if e == 0 {
				unix.Close(int(fd))
			}
			reply <- e
		}
	}()
	<-ready
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC); err != nil {
		childError("pipe", err, false)
	}
	sock := func(domain, typ int) unix.Errno {
		fd, _, e := unix.RawSyscall(unix.SYS_SOCKET, uintptr(domain), uintptr(typ), 0)
		if e == 0 {
			unix.Close(int(fd))
		}
		return e
	}
	open := func() unix.Errno {
		path, _ := unix.BytePtrFromString("/")
		fd, _, e := unix.RawSyscall6(unix.SYS_OPENAT, ^uintptr(99), uintptr(unsafe.Pointer(path)), unix.O_RDONLY, 0, 0, 0) // AT_FDCWD
		if e == 0 {
			unix.Close(int(fd))
		}
		return e
	}
	report("before-socket-unix", sock(unix.AF_UNIX, unix.SOCK_STREAM))
	report("before-socket-inet", sock(unix.AF_INET, unix.SOCK_DGRAM))
	report("before-openat", open())
	installRenderer()
	report("after-socket-unix", sock(unix.AF_UNIX, unix.SOCK_STREAM))
	report("after-socket-inet", sock(unix.AF_INET, unix.SOCK_STREAM))
	report("after-socket-netlink", sock(unix.AF_NETLINK, unix.SOCK_RAW))
	var sv [2]int32
	report("after-socketpair", raw(unix.SYS_SOCKETPAIR, unix.AF_UNIX, unix.SOCK_STREAM, 0, uintptr(unsafe.Pointer(&sv))))
	report("after-connect", raw(unix.SYS_CONNECT, ^uintptr(0), 0, 0))
	report("after-bind", raw(unix.SYS_BIND, ^uintptr(0), 0, 0))
	report("after-openat", open())
	report("after-execve", raw(unix.SYS_EXECVE, 0, 0, 0))
	// Descriptors already held keep working.
	n, err := unix.Write(pipe[1], []byte("x"))
	var b [1]byte
	m, err2 := unix.Read(pipe[0], b[:])
	if err != nil || err2 != nil || n != 1 || m != 1 {
		childError("pipe after install", errors.Join(err, err2), false)
	}
	report("after-pipe-in-hand", 0)
	reply := make(chan unix.Errno)
	old <- reply
	report("after-socket-unix-old-thread", <-reply)
}

// The renderer's workload is a Go program that reads framed bytes from one
// descriptor and writes a grid to another: goroutines, timers, the collector
// and growing the heap, and nothing else.
func rendererGoChild() {
	in, out := mustPipe(), mustPipe()
	installRenderer()
	done := make(chan struct{})
	var wg sync.WaitGroup
	results := make(chan int, 64)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([][]byte, 0, 64)
			for j := 0; j < 200; j++ {
				buf = append(buf, make([]byte, 1<<14))
				if j%50 == 0 {
					runtime.GC()
					time.Sleep(time.Millisecond)
				}
			}
			results <- len(buf)
		}()
	}
	go func() {
		defer close(done)
		in[1].Write([]byte(strings.Repeat("frame", 100)))
		in[1].Close()
		b := make([]byte, 1000)
		n, _ := in[0].Read(b)
		out[1].Write(b[:n])
	}()
	wg.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		childError("workload", errors.New("pipe goroutine timed out"), false)
	}
	timer := time.NewTimer(5 * time.Millisecond)
	<-timer.C
	b := make([]byte, 1000)
	if n, err := out[0].Read(b); err != nil || n != 500 {
		childError("workload", fmt.Errorf("read %d: %v", n, err), false)
	}
	fmt.Println("workload ok")
}

// crypto/rand.Read aborts the whole program when the system call fails, so a
// renderer that touches it must be allowed getrandom.
func rendererRandChild() {
	read := func() string {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil || slices.Equal(b, make([]byte, 32)) {
			return "bad"
		}
		return "ok"
	}
	fmt.Println("before-rand", read())
	installRenderer()
	fmt.Println("after-rand", read())
	var b [16]byte
	_, _, e := unix.RawSyscall(unix.SYS_GETRANDOM, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0)
	report("after-getrandom", e)
	path, _ := unix.BytePtrFromString("/")
	_, _, e = unix.RawSyscall6(unix.SYS_OPENAT, ^uintptr(99), uintptr(unsafe.Pointer(path)), unix.O_RDONLY, 0, 0, 0) // AT_FDCWD
	report("after-open", e)
}

func mustPipe() [2]*os.File {
	r, w, err := os.Pipe()
	if err != nil {
		childError("pipe", err, false)
	}
	return [2]*os.File{r, w}
}
