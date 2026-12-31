package sandboxforward

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Run takes its process over, so the tests run it in a copy of the test
// binary. helperEnv says what a copy is instead of the tests.
const helperEnv = "SANDBOXFORWARD_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "forward":
		helperForward()
	case "signals":
		helperSignals()
	case "connect":
		helperConnect()
	case "orphan":
		helperOrphan()
	}
	os.Exit(99)
}

func fail(a ...any) {
	fmt.Fprintln(os.Stderr, a...)
	os.Exit(98)
}

// helperForward is Run as a program: PORT SOCKET then the command, whose
// helper mode is in _NEXT.
func helperForward() {
	port, err := strconv.Atoi(os.Args[1])
	if err != nil {
		fail(err)
	}
	if os.Getenv("_SUBREAPER") != "" {
		if err := unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
			fail(err)
		}
	}
	os.Setenv(helperEnv, os.Getenv("_NEXT"))
	status, err := Run(port, os.Args[2], os.Args[3:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(97)
	}
	os.Exit(status)
}

// helperSignals says each signal it gets, and exits on SIGTERM.
func helperSignals() {
	got := make(chan os.Signal, 16)
	signal.Notify(got, passedOn...)
	// Ready, with this process's group and the forwarder's.
	mine, _ := unix.Getpgid(0)
	parents, _ := unix.Getpgid(os.Getppid())
	fmt.Println("ready", mine, parents)
	for s := range got {
		fmt.Println(int(s.(syscall.Signal)))
		if s == syscall.SIGTERM {
			os.Exit(42)
		}
	}
}

// helperConnect connects to the port in its argument at once, without a
// retry, sends its input and prints what comes back.
func helperConnect() {
	c, err := net.Dial("tcp4", "127.0.0.1:"+os.Args[1])
	if err != nil {
		fail(err)
	}
	if _, err := io.Copy(c, os.Stdin); err != nil {
		fail(err)
	}
	c.(*net.TCPConn).CloseWrite()
	if _, err := io.Copy(os.Stdout, c); err != nil {
		fail(err)
	}
	fmt.Fprint(os.Stderr, "to stderr")
	os.Exit(0)
}

// helperOrphan leaves a process without its parent, sees that the forwarder
// took it over, ends it and waits until it is reaped.
func helperOrphan() {
	r, w, err := os.Pipe()
	if err != nil {
		fail(err)
	}
	// cat ends when the pipe does; its shell ends at once and leaves it.
	sh := exec.Command("/bin/sh", "-c", `cat <&3 >/dev/null 2>&1 & echo $!`)
	sh.ExtraFiles = []*os.File{r}
	out, err := sh.Output()
	if err != nil {
		fail(err)
	}
	r.Close()
	stat := "/proc/" + strings.TrimSpace(string(out)) + "/stat"
	data, err := os.ReadFile(stat)
	if err != nil {
		fail(err)
	}
	// The state and the parent follow the name in parentheses.
	fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
	if fields[1] != strconv.Itoa(os.Getppid()) {
		fail("the orphan's parent is", fields[1], "not the forwarder", os.Getppid())
	}
	w.Close()
	// A zombie keeps its entry until it is reaped.
	for deadline := time.Now().Add(patience); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(stat); os.IsNotExist(err) {
			os.Exit(0)
		}
	}
	fail("the orphan was not reaped")
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// forward is the forwarder program on port, running command, whose helper
// mode is next.
func forward(t *testing.T, port int, path, next string, command ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*patience)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, os.Args[0], append([]string{strconv.Itoa(port), path}, command...)...)
	cmd.Env = append(os.Environ(), helperEnv+"=forward", "_NEXT="+next)
	cmd.WaitDelay = time.Second
	return cmd
}

func status(t *testing.T, err error) int {
	t.Helper()
	if err == nil {
		return 0
	}
	exit, ok := err.(*exec.ExitError)
	if !ok || !exit.Exited() {
		t.Fatalf("the forwarder: %v", err)
	}
	return exit.ExitCode()
}

func TestRunPassesStatus(t *testing.T) {
	for _, c := range []struct {
		script string
		want   int
	}{
		{"exit 0", 0},
		{"exit 7", 7},
		{"kill -TERM $$", 128 + int(syscall.SIGTERM)},
		{"kill -KILL $$", 128 + int(syscall.SIGKILL)},
	} {
		out, err := forward(t, freePort(t), "/nowhere", "", "sh", "-c", c.script).CombinedOutput()
		if got := status(t, err); got != c.want {
			t.Errorf("%q: status %d, want %d: %s", c.script, got, c.want, out)
		}
	}
}

// The command finds the listener there, and has the forwarder's three
// descriptors.
func TestRunListensFirst(t *testing.T) {
	path := socketPath(t)
	serveSocket(t, path, echo)
	port := freePort(t)
	cmd := forward(t, port, path, "connect", os.Args[0], strconv.Itoa(port))
	cmd.Stdin = strings.NewReader("from stdin")
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if got := status(t, cmd.Run()); got != 0 || out.String() != "from stdin" || errs.String() != "to stderr" {
		t.Fatalf("status %d, stdout %q, stderr %q", got, out.String(), errs.String())
	}
}

func TestRunRefusesBeforeTheCommand(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	taken := ln.Addr().(*net.TCPAddr).Port
	for name, cmd := range map[string]*exec.Cmd{
		"port taken":    forward(t, taken, "/nowhere", "", "sh", "-c", "echo ran"),
		"no such file":  forward(t, freePort(t), "/nowhere", "", "/no/such/command"),
		"no command":    forward(t, freePort(t), "/nowhere", ""),
		"relative path": forward(t, freePort(t), "s", "", "sh", "-c", "echo ran"),
		"port zero":     forward(t, 0, "/nowhere", "", "sh", "-c", "echo ran"),
	} {
		var out, errs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errs
		if got := status(t, cmd.Run()); got != 97 || out.Len() != 0 {
			t.Errorf("%s: status %d, stdout %q, stderr %q", name, got, out.String(), errs.String())
		}
	}
}

func TestRunPassesSignals(t *testing.T) {
	cmd := forward(t, freePort(t), "/nowhere", "signals", os.Args[0])
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(out)
	next := func() string {
		if !lines.Scan() {
			t.Fatalf("the command said nothing more: %v", lines.Err())
		}
		return lines.Text()
	}
	ready := strings.Fields(next())
	if len(ready) != 3 || ready[0] != "ready" {
		t.Fatalf("the command said %q", ready)
	}
	leftGroup(t, cmd.Process.Pid)
	if own := strconv.Itoa(unix.Getpgrp()); ready[1] != own {
		t.Errorf("the command is in group %s, want to stay in %s", ready[1], own)
	}
	// SIGTERM last: it ends the command.
	for _, s := range []syscall.Signal{
		syscall.SIGHUP, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGUSR1,
		syscall.SIGUSR2, syscall.SIGWINCH, syscall.SIGCONT, syscall.SIGTERM,
	} {
		if signal.Ignored(s) {
			continue
		}
		if err := cmd.Process.Signal(s); err != nil {
			t.Fatal(err)
		}
		if got := next(); got != strconv.Itoa(int(s)) {
			t.Fatalf("sent %d (%v), the command got %s", s, s, got)
		}
	}
	if got := status(t, cmd.Wait()); got != 42 {
		t.Fatalf("status %d", got)
	}
}

// The terminal of a forwarder signals its whole group: each such signal must
// reach the command once, so none may reach it through the forwarder too.
func TestRunTerminalSignalsArriveOnce(t *testing.T) {
	master, slave := terminal(t)
	inner := forward(t, freePort(t), "/nowhere", "signals", os.Args[0])
	// The shell leads the session, so the forwarder is no group leader.
	cmd := exec.Command("sh", append([]string{"-c", `trap : INT; "$@"; exit $?`, "sh"}, inner.Args...)...)
	cmd.Env = inner.Env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	slave.Close()
	if err := master.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(master)
	next := func() string {
		if !lines.Scan() {
			t.Fatalf("the command said nothing more: %v", lines.Err())
		}
		return lines.Text()
	}
	ready := strings.Fields(next())
	if len(ready) != 3 || ready[1] != strconv.Itoa(cmd.Process.Pid) {
		t.Fatalf("the command said %q", ready)
	}
	forwarder := childOf(t, cmd.Process.Pid)
	leftGroup(t, forwarder)
	// The shell goes too if this fails, the forwarder's group apart from it.
	t.Cleanup(func() { _ = syscall.Kill(-forwarder, syscall.SIGKILL) })
	expect := func(after string, want syscall.Signal) {
		t.Helper()
		if got := next(); got != strconv.Itoa(int(want)) {
			t.Fatalf("after %s the command got %s, want %d", after, got, want)
		}
	}
	if _, err := master.Write([]byte{3}); err != nil { // the interrupt key
		t.Fatal(err)
	}
	expect("the interrupt key", syscall.SIGINT)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Fatal(err)
	}
	expect("a resize", syscall.SIGWINCH)
	// Time for a second delivery, which would come before the next signal.
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(forwarder, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	expect("SIGTERM to the forwarder", syscall.SIGTERM)
	if got := status(t, cmd.Wait()); got != 42 {
		t.Fatalf("status %d", got)
	}
}

// A forwarder that leads its group stays in it: what the terminal sends then
// reaches it too, and it must not send it again.
func TestRunLeaderSendsNoTerminalSignalAgain(t *testing.T) {
	master, slave := terminal(t)
	cmd := forward(t, freePort(t), "/nowhere", "signals", os.Args[0])
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	slave.Close()
	if err := master.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	lines := bufio.NewScanner(master)
	next := func() string {
		if !lines.Scan() {
			t.Fatalf("the command said nothing more: %v", lines.Err())
		}
		return lines.Text()
	}
	group := strconv.Itoa(cmd.Process.Pid)
	if got := next(); got != "ready "+group+" "+group {
		t.Fatalf("the command said %q", got)
	}
	if _, err := master.Write([]byte{3}); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != strconv.Itoa(int(syscall.SIGINT)) {
		t.Fatalf("after the interrupt key the command got %s", got)
	}
	// Time for a second delivery, which would come before the next signal.
	time.Sleep(100 * time.Millisecond)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if got := next(); got != strconv.Itoa(int(syscall.SIGTERM)) {
		t.Fatalf("after SIGTERM to the forwarder the command got %s", got)
	}
	if got := status(t, cmd.Wait()); got != 42 {
		t.Fatalf("status %d", got)
	}
}

// terminal opens a pseudo terminal without echo.
func terminal(t *testing.T) (master, slave *os.File) {
	t.Helper()
	// Nonblocking before NewFile, so that reads take a deadline.
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	t.Cleanup(func() { master.Close() })
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { slave.Close() })
	mode, err := unix.IoctlGetTermios(int(slave.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	mode.Lflag &^= unix.ECHO
	if err := unix.IoctlSetTermios(int(slave.Fd()), unix.TCSETS, mode); err != nil {
		t.Fatal(err)
	}
	return master, slave
}

// childOf is the one child of the process pid.
func childOf(t *testing.T, pid int) int {
	t.Helper()
	p := strconv.Itoa(pid)
	data, err := os.ReadFile("/proc/" + p + "/task/" + p + "/children")
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("children of %d: %q", pid, data)
	}
	return child
}

// leftGroup waits until the forwarder pid leads a group of its own, which it
// does just after the start of the command.
func leftGroup(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(patience); ; time.Sleep(time.Millisecond) {
		group, err := unix.Getpgid(pid)
		if err != nil {
			t.Fatal(err)
		}
		if group == pid {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the forwarder stayed in group %d", group)
		}
	}
}

// A signal ignored for the forwarder stays ignored for the command.
func TestRunKeepsIgnoredSignals(t *testing.T) {
	inner := forward(t, freePort(t), "/nowhere", "", "sh", "-c", `kill -HUP $$; kill -INT $$; echo alive`)
	cmd := exec.Command("sh", append([]string{"-c", `trap '' HUP INT; exec "$@"`, "sh"}, inner.Args...)...)
	cmd.Env = inner.Env
	out, err := cmd.CombinedOutput()
	if got := status(t, err); got != 0 || string(out) != "alive\n" {
		t.Fatalf("status %d: %q", got, out)
	}
}

func TestRunReapsOrphans(t *testing.T) {
	cmd := forward(t, freePort(t), "/nowhere", "orphan", os.Args[0])
	// It takes over orphans as the first process of a pid namespace does.
	cmd.Env = append(cmd.Env, "_SUBREAPER=1")
	out, err := cmd.CombinedOutput()
	if got := status(t, err); got != 0 {
		t.Fatalf("status %d: %s", got, out)
	}
}

func TestRunGivesNoOtherDescriptor(t *testing.T) {
	// Only a test by name: nothing is opened that would be listed itself.
	const list = `n=3; while [ $n -lt 256 ]; do if [ -e /proc/$$/fd/$n ]; then echo $n; fi; n=$((n+1)); done`
	file, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	control := exec.Command("sh", "-c", list)
	control.ExtraFiles = []*os.File{file, file}
	out, err := control.Output()
	if err != nil || !strings.HasPrefix(string(out), "3\n4\n") {
		t.Fatalf("the listing does not see inherited descriptors: %q, %v", out, err)
	}

	cmd := forward(t, freePort(t), "/nowhere", "", "sh", "-c", list)
	cmd.ExtraFiles = []*os.File{file, file}
	out, err = cmd.CombinedOutput()
	if got := status(t, err); got != 0 || len(out) != 0 {
		t.Fatalf("status %d, the command also has descriptors %q", got, out)
	}
}
