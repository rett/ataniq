package seccompfilter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"ataniq/internal/sandboxfilter"
	"golang.org/x/sys/unix"
)

// A filter cannot be taken off again, so only a child loads it. The child then
// executes itself, as bubblewrap executes its command, and makes the calls. A
// second child makes the same calls with no filter, to show who refused.
const (
	stageEnv = "ATANIQ_TEST_SECCOMPFILTER_STAGE" // load or calls
	callsEnv = "ATANIQ_TEST_SECCOMPFILTER_CALLS" // table or int80
)

type realCall struct {
	name string
	nr   uintptr
	args [3]uintptr
	// want is the answer under the filter. For an allowed call it is what the
	// kernel itself says to these arguments.
	want    syscall.Errno
	refused bool
	// differs marks a call the kernel alone answers in another way everywhere.
	differs bool
}

// Neither -1 as a descriptor nor a zero flag word can change anything.
const badFD = ^uintptr(0)

var realCalls = []realCall{
	{name: "unix", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_UNIX, unix.SOCK_STREAM}},
	{name: "inet stream", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_INET, unix.SOCK_STREAM | unix.SOCK_CLOEXEC}},
	{name: "inet datagram", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_INET, unix.SOCK_DGRAM}},
	{name: "inet6", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_INET6, unix.SOCK_STREAM}},
	{name: "netlink route", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_ROUTE}},
	{name: "unix pair", nr: unix.SYS_SOCKETPAIR, args: [3]uintptr{unix.AF_UNIX, unix.SOCK_STREAM}},
	{name: "unshare nothing", nr: unix.SYS_UNSHARE},
	{name: "clone3 of no size", nr: unix.SYS_CLONE3, want: unix.EINVAL},
	{name: "setns of no descriptor", nr: unix.SYS_SETNS, args: [3]uintptr{badFD}, want: unix.EBADF},
	{name: "TCGETS", nr: unix.SYS_IOCTL, args: [3]uintptr{badFD, unix.TCGETS}, want: unix.EBADF},

	{name: "netlink uevent", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_NETLINK, unix.SOCK_RAW, unix.NETLINK_KOBJECT_UEVENT}, want: unix.EAFNOSUPPORT, refused: true, differs: true},
	{name: "vsock", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_VSOCK, unix.SOCK_STREAM}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "vsock with high bits", nr: unix.SYS_SOCKET, args: [3]uintptr{1<<32 | unix.AF_VSOCK, unix.SOCK_STREAM}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "vsock pair", nr: unix.SYS_SOCKETPAIR, args: [3]uintptr{unix.AF_VSOCK, unix.SOCK_STREAM}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "packet", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_PACKET, unix.SOCK_RAW}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "inet as packet", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_INET, unix.SOCK_PACKET}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "alg", nr: unix.SYS_SOCKET, args: [3]uintptr{unix.AF_ALG, unix.SOCK_SEQPACKET}, want: unix.EAFNOSUPPORT, refused: true},
	{name: "TIOCSTI", nr: unix.SYS_IOCTL, args: [3]uintptr{badFD, unix.TIOCSTI}, want: unix.EPERM, refused: true, differs: true},
	{name: "TIOCSTI with high bits", nr: unix.SYS_IOCTL, args: [3]uintptr{badFD, 1<<32 | unix.TIOCSTI}, want: unix.EPERM, refused: true, differs: true},
	{name: "TIOCLINUX", nr: unix.SYS_IOCTL, args: [3]uintptr{badFD, unix.TIOCLINUX}, want: unix.EPERM, refused: true, differs: true},
	{name: "io_uring_setup", nr: unix.SYS_IO_URING_SETUP, want: unix.ENOSYS, refused: true},
	{name: "io_uring_enter", nr: unix.SYS_IO_URING_ENTER, args: [3]uintptr{badFD}, want: unix.ENOSYS, refused: true},
	{name: "io_uring_register", nr: unix.SYS_IO_URING_REGISTER, args: [3]uintptr{badFD}, want: unix.ENOSYS, refused: true},
	{name: "add_key", nr: unix.SYS_ADD_KEY, want: unix.ENOSYS, refused: true},
	{name: "request_key", nr: unix.SYS_REQUEST_KEY, want: unix.ENOSYS, refused: true},
	{name: "keyctl", nr: unix.SYS_KEYCTL, args: [3]uintptr{badFD}, want: unix.ENOSYS, refused: true},
	{name: "x32 socket", nr: x32Bit | unix.SYS_SOCKET, args: [3]uintptr{unix.AF_UNIX, unix.SOCK_STREAM}, want: unix.ENOSYS, refused: true},
	{name: "x32 ioctl without the bit", nr: 514, args: [3]uintptr{badFD, unix.TIOCSTI}, want: unix.ENOSYS, refused: true},
}

func TestFilterChild(t *testing.T) {
	switch os.Getenv(stageEnv) {
	case "":
		return
	case "load":
		if err := sandboxfilter.Install(Program()); err != nil {
			t.Fatalf("the kernel did not load the filter: %v", err)
		}
		if err := os.Setenv(stageEnv, "calls"); err != nil {
			t.Fatal(err)
		}
		t.Fatal(syscall.Exec("/proc/self/exe", os.Args, os.Environ()))
	case "calls":
	default:
		t.Fatal("unknown stage")
	}
	if os.Getenv(callsEnv) == "int80" {
		int80(t)
		return
	}
	answers := map[string]syscall.Errno{}
	for _, c := range realCalls {
		var pair [2]int32
		var fourth uintptr
		if c.nr == unix.SYS_SOCKETPAIR {
			fourth = uintptr(unsafe.Pointer(&pair))
		}
		fd, _, errno := unix.RawSyscall6(c.nr, c.args[0], c.args[1], c.args[2], fourth, 0, 0)
		answers[c.name] = errno
		if errno == 0 && c.nr == unix.SYS_SOCKET {
			unix.Close(int(fd))
		}
		if errno == 0 && c.nr == unix.SYS_SOCKETPAIR {
			unix.Close(int(pair[0]))
			unix.Close(int(pair[1]))
		}
	}
	// A nested bubblewrap may load a filter of its own.
	var errno syscall.Errno
	if err := sandboxfilter.Install([]unix.SockFilter{{Code: ret, K: allow}}); err != nil && !errors.As(err, &errno) {
		t.Fatal(err)
	}
	answers["second filter"] = errno
	if err := json.NewEncoder(os.Stdout).Encode(answers); err != nil {
		t.Fatal(err)
	}
}

// int80 makes the 32-bit call getpid from this 64-bit process.
func int80(t *testing.T) {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil { // no core file
		t.Fatal(err)
	}
	mem, err := unix.Mmap(-1, 0, os.Getpagesize(), unix.PROT_READ|unix.PROT_WRITE, unix.MAP_PRIVATE|unix.MAP_ANON)
	if err != nil {
		t.Fatal(err)
	}
	copy(mem, []byte{0xb8, 20, 0, 0, 0, 0xcd, 0x80, 0xc3}) // mov $20,%eax; int $0x80; ret
	if err := unix.Mprotect(mem, unix.PROT_READ|unix.PROT_EXEC); err != nil {
		t.Fatal(err)
	}
	code := &mem[0]
	entry := &code // a Go func value points to a word that holds the code address
	os.Stdout.WriteString("ready\n")
	(*(*func())(unsafe.Pointer(&entry)))()
	os.Stdout.WriteString("returned\n")
}

func child(t *testing.T, stage, calls string) (string, *os.ProcessState) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFilterChild$", "-test.count=1")
	cmd.Env = append(os.Environ(), stageEnv+"="+stage, callsEnv+"="+calls)
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState
}

func childAnswers(t *testing.T, stage string) map[string]syscall.Errno {
	t.Helper()
	out, state := child(t, stage, "table")
	var answers map[string]syscall.Errno
	line, _, _ := strings.Cut(out, "\n")
	if err := json.Unmarshal([]byte(line), &answers); err != nil || !state.Success() {
		t.Fatalf("%s: %v, %v\n%s", stage, state, err, out)
	}
	return answers
}

func TestKernelRunsFilter(t *testing.T) {
	without, with := childAnswers(t, "calls"), childAnswers(t, "load")
	for _, c := range realCalls {
		got, ok := with[c.name]
		alone := without[c.name]
		switch {
		case !ok || got != c.want:
			t.Errorf("%s: answer %d (%v), want %d (%v); without the filter %d", c.name, got, got, c.want, c.want, alone)
		case !c.refused && alone != got:
			t.Errorf("%s: allowed, but answers %v, and %v without the filter", c.name, got, alone)
		case c.differs && alone == got:
			t.Errorf("%s: answers %v without the filter too", c.name, got)
		case c.refused && alone == got:
			t.Logf("%s: this kernel answers %v without the filter too", c.name, got)
		}
	}
	if errno, ok := with["second filter"]; !ok || errno != 0 {
		t.Errorf("a second filter did not load: %v", errno)
	}
}

func TestKernelEndsProcessOn32BitCall(t *testing.T) {
	out, state := child(t, "calls", "int80")
	if !strings.HasPrefix(out, "ready\n") {
		t.Fatalf("without the filter: %v\n%s", state, out)
	}
	has32 := strings.Contains(out, "returned\n")
	if !has32 {
		t.Logf("this kernel makes no 32-bit calls at all: %v", state)
	}
	out, state = child(t, "load", "int80")
	status := state.Sys().(syscall.WaitStatus)
	bySeccomp := status.Signaled() && status.Signal() == unix.SIGSYS
	if !strings.HasPrefix(out, "ready\n") || strings.Contains(out, "returned\n") || has32 && !bySeccomp {
		t.Fatalf("under the filter: %v\n%s", state, out)
	}
}
