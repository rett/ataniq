package main

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/peercred"

	"golang.org/x/sys/unix"
)

// n4Cases are the subtests of TestN4; each file registers its own.
var n4Cases []struct {
	name string
	fn   func(*testing.T)
}

func n4Case(name string, fn func(*testing.T)) {
	n4Cases = append(n4Cases, struct {
		name string
		fn   func(*testing.T)
	}{name, fn})
}

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.fn)
	}
}

// childModes are the programs this test binary runs when the broker's tests
// start it with one argument: the process-wide effects (non-dumpable, a
// cleared environment, a seccomp filter) must not touch the test process.
var childModes = map[string]func() int{}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		if f, ok := childModes[os.Args[1]]; ok {
			os.Exit(f())
		}
	}
	// The test process stands in for the broker, so it clears what its own
	// starter left open, as main does.
	if err := closeInheritedOnExec(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(m.Run())
}

// openPty makes a pseudo-terminal pair. Both ends close with the test.
func openPty(t *testing.T) (master, slave *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("no pseudo-terminal on this host: %v", err)
	}
	// Fd would put the master in blocking mode, and a blocked read is not
	// woken by Close; the ioctls go through the raw connection instead.
	rc, err := m.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	var ioerr error
	if err := rc.Control(func(fd uintptr) {
		if ioerr = unix.IoctlSetPointerInt(int(fd), unix.TIOCSPTLCK, 0); ioerr != nil {
			return
		}
		n, ioerr = unix.IoctlGetInt(int(fd), unix.TIOCGPTN)
	}); err != nil || ioerr != nil {
		t.Fatal(err, ioerr)
	}
	s, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); m.Close() })
	return m, s
}

// sink collects what a terminal's master end receives.
type sink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func newSink(master *os.File) *sink {
	s := &sink{}
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := master.Read(b)
			s.mu.Lock()
			s.buf.Write(b[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *sink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// waitFor polls cond for up to five seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// shortDir is a folder with a path short enough for a socket address.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// daemonStub is a unix socket server that greets each connection as the
// daemon does, with this process's credentials, and records what the broker
// sends it.
type daemonStub struct {
	path  string
	mu    sync.Mutex
	got   []byte
	n     int
	ln    net.Listener
	conns []net.Conn
}

func newDaemonStub(t *testing.T) *daemonStub {
	t.Helper()
	d := &daemonStub{path: filepath.Join(shortDir(t), "desk.sock")}
	ln, err := net.Listen("unix", d.path)
	if err != nil {
		t.Fatal(err)
	}
	d.ln = ln
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			d.mu.Lock()
			d.n++
			d.conns = append(d.conns, c)
			d.mu.Unlock()
			go func() {
				defer c.Close()
				if err := peercred.SendCredentials(c, []byte(daemonGreeting)); err != nil {
					return
				}
				b := make([]byte, 512)
				for {
					n, err := c.Read(b)
					d.mu.Lock()
					d.got = append(d.got, b[:n]...)
					d.mu.Unlock()
					if err != nil {
						return
					}
				}
			}()
		}
	}()
	return d
}

func (d *daemonStub) received() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]byte(nil), d.got...)
}

func (d *daemonStub) accepted() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.n
}

// writeConf writes a desk configuration owned by the test's user and returns
// its path.
func writeConf(t *testing.T, socket string, uid uint32) string {
	t.Helper()
	p := filepath.Join(shortDir(t), "desk.conf")
	text := fmt.Sprintf("# test\nsocket=%s\nuid=%d\n", socket, uid)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// rootSocket is the peer reader of a socket that the system manager made: its
// listener's credentials are root's. A test cannot make such a socket, so the
// stub's are reported as root's; the greeting's are real.
func rootSocket() peercred.Reader { return &peercred.Fake{Cred: peercred.Cred{UID: 0, PID: 1}} }

// testDeps is a deps with fakes for the process-wide steps and the socket's
// peer credentials (root's, see rootSocket), and the real terminal, socket
// and greeting, over the given terminal files.
func testDeps(t *testing.T, stdin, stdout *os.File, stub *daemonStub, uid uint32) (*deps, *strings.Builder, *[]string) {
	t.Helper()
	var errs strings.Builder
	var steps []string
	var smu sync.Mutex
	d := &deps{
		stdin: stdin, stdout: stdout, stderr: &errs,
		dumpable:   func() error { return nil },
		environ:    func() []string { return nil },
		setEnv:     func(string) error { return nil },
		isTerminal: isTerminal,
		confOwner:  uint32(os.Getuid()),
		dial:       dialUnix,
		peers:      rootSocket(),
		signals:    watchSignals,
		trace: func(s string) {
			smu.Lock()
			steps = append(steps, s)
			smu.Unlock()
		},
	}
	if stub != nil {
		d.confPath = writeConf(t, stub.path, uid)
	}
	return d, &errs, &steps
}

// closeAll closes every connection the stub accepted.
func (d *daemonStub) closeAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		c.Close()
	}
}

// runChild runs this test binary as the child mode with exactly the given
// environment, and returns its "key=value" output lines by key.
func runChild(t *testing.T, mode string, env []string) map[string][]string {
	t.Helper()
	cmd := exec.Command(os.Args[0], mode)
	cmd.Env = env
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("child %s: %v\n%s%s", mode, err, out, stderr.Bytes())
	}
	lines := map[string][]string{}
	for _, l := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		k, v, _ := strings.Cut(l, "=")
		lines[k] = append(lines[k], v)
	}
	return lines
}

// socketPair makes a connected pair of unix connections: the daemon's end and
// the broker's.
func socketPair(t *testing.T) (daemon, broker *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var conns [2]*net.UnixConn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "desk-pair")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		conns[i] = c.(*net.UnixConn)
		t.Cleanup(func() { conns[i].Close() })
	}
	return conns[0], conns[1]
}
