//go:build linux

package ptyhost

import (
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/fakeagent"
)

// warmPoller opens and closes a non-blocking pair once, so that the runtime's
// poller (its epoll descriptor) exists before a test counts descriptors.
func warmPoller(t *testing.T) {
	t.Helper()
	m, s := adoptPair(t, false)
	s.Close()
	m.Close()
}

// adoptPair opens a pseudo-terminal pair of the test's own. The master is
// blocking when blockingMaster is set. The slave is non-blocking (so that a
// read of it has a deadline) and raw: no echo, no newline translation.
func adoptPair(t *testing.T, blockingMaster bool) (master, slave *os.File) {
	t.Helper()
	mfd, sfd, err := openPair()
	if err != nil {
		t.Fatal(err)
	}
	if blockingMaster {
		if err := unix.SetNonblock(mfd, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.SetNonblock(sfd, true); err != nil {
		t.Fatal(err)
	}
	tio, err := unix.IoctlGetTermios(sfd, unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	tio.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	tio.Oflag &^= unix.OPOST
	tio.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	tio.Cflag &^= unix.CSIZE | unix.PARENB
	tio.Cflag |= unix.CS8
	tio.Cc[unix.VMIN], tio.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(sfd, unix.TCSETS, tio); err != nil {
		t.Fatal(err)
	}
	master, slave = os.NewFile(uintptr(mfd), "master"), os.NewFile(uintptr(sfd), "slave")
	t.Cleanup(func() { master.Close(); slave.Close() })
	return master, slave
}

// fileFd runs f with the file's descriptor kept valid, without Fd (which would
// put the file in blocking mode).
func fileFd(t *testing.T, f *os.File, fn func(fd int) error) error {
	t.Helper()
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var ferr error
	if err := rc.Control(func(fd uintptr) { ferr = fn(int(fd)) }); err != nil {
		return err
	}
	return ferr
}

func slaveSize(t *testing.T, slave *os.File) (cols, rows int) {
	t.Helper()
	var ws *unix.Winsize
	if err := fileFd(t, slave, func(fd int) (e error) {
		ws, e = unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		return e
	}); err != nil {
		t.Fatal(err)
	}
	return int(ws.Col), int(ws.Row)
}

// slaveRead reads exactly n bytes from the slave, within the patience.
func slaveRead(t *testing.T, slave *os.File, n int) string {
	t.Helper()
	buf := make([]byte, n)
	if err := slave.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(slave, buf); err != nil {
		t.Fatalf("read %d bytes of the slave: %v", n, err)
	}
	return string(buf)
}

// slaveHungUp reports whether the slave reads end of file or EIO at once: the
// master side is closed.
func slaveHungUp(t *testing.T, slave *os.File) bool {
	t.Helper()
	if err := slave.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	_, err := slave.Read(make([]byte, 1))
	return errors.Is(err, syscall.EIO) || errors.Is(err, io.EOF)
}

// slaveWrite writes to the slave.
func slaveWrite(t *testing.T, slave *os.File, s string) {
	t.Helper()
	if _, err := slave.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

// waitFDs waits for the descriptor count to fall back to want.
func waitFDs(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		n := countFDs(t)
		if n <= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("descriptors: %d, want %d", n, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitGoroutines(t *testing.T, want int) {
	t.Helper()
	deadline := time.Now().Add(patience)
	for {
		n := runtime.NumGoroutine()
		if n <= want {
			return
		}
		if time.Now().After(deadline) {
			buf := make([]byte, 1<<16)
			t.Fatalf("goroutines: %d, want %d\n%s", n, want, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// signals takes SIGTERM and SIGHUP, so that a host that signalled its own
// process group would be seen and not end the test run.
func signals(t *testing.T) chan os.Signal {
	t.Helper()
	ch := make(chan os.Signal, 8)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(ch) })
	return ch
}

func noSignal(t *testing.T, ch chan os.Signal, when string) {
	t.Helper()
	select {
	case s := <-ch:
		t.Fatalf("%s: the process was sent %v", when, s)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestAdopt(t *testing.T) {
	t.Run("ReadsAndWritesTheGivenMaster", func(t *testing.T) {
		warmPoller(t)
		fds0, gos0 := countFDs(t), runtime.NumGoroutine()
		master, slave := adoptPair(t, true) // the caller's file is blocking
		h, err := Adopt(master, Config{Cols: 100, Rows: 30})
		if err != nil {
			t.Fatal(err)
		}
		if !h.Adopted() || h.Pid() != 0 {
			t.Errorf("Adopted %v, Pid %d", h.Adopted(), h.Pid())
		}
		// The caller's file is the host's now, and closed.
		if _, err := master.Write([]byte("x")); !errors.Is(err, os.ErrClosed) {
			t.Errorf("a use of the caller's file: %v, want os.ErrClosed", err)
		}
		if c, r := slaveSize(t, slave); c != 100 || r != 30 {
			t.Errorf("the slave's size is %dx%d, want 100x30", c, r)
		}
		var cloexec bool
		if err := h.ctl(func(fd int) error {
			fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
			cloexec = fl&unix.FD_CLOEXEC != 0
			return err
		}); err != nil || !cloexec {
			t.Errorf("close-on-exec: %v, error %v", cloexec, err)
		}

		// Bytes of the slave arrive at Queued and then at Read.
		slaveWrite(t, slave, "from the agent")
		deadline := time.Now().Add(patience)
		for {
			n, err := h.Queued()
			if err != nil {
				t.Fatal(err)
			}
			if n == len("from the agent") {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("Queued is %d", n)
			}
			time.Sleep(5 * time.Millisecond)
		}
		buf := make([]byte, 64)
		n, err := h.Read(buf)
		if err != nil || string(buf[:n]) != "from the agent" {
			t.Fatalf("Read: %q, %v", buf[:n], err)
		}

		// Bytes of Write arrive at the slave.
		if n, err := h.Write([]byte("typed\r")); err != nil || n != 6 {
			t.Fatalf("Write: %d, %v", n, err)
		}
		if got := slaveRead(t, slave, 6); got != "typed\r" {
			t.Errorf("the slave read %q", got)
		}
		if n, err := h.WriteBy([]byte("by"), time.Now().Add(time.Minute)); err != nil || n != 2 {
			t.Fatalf("WriteBy: %d, %v", n, err)
		}
		if got := slaveRead(t, slave, 2); got != "by" {
			t.Errorf("the slave read %q", got)
		}

		if err := h.Resize(120, 40); err != nil {
			t.Fatal(err)
		}
		if c, r := slaveSize(t, slave); c != 120 || r != 40 {
			t.Errorf("after Resize the slave's size is %dx%d, want 120x40", c, r)
		}
		tm, err := h.Termios()
		if err != nil || tm.ISIG || tm.ICANON || tm.ECHO {
			t.Errorf("Termios %+v, %v: want the slave's raw mode", tm, err)
		}

		// A Read blocked on an idle terminal ends with os.ErrClosed after Close.
		res := make(chan error, 1)
		go func() {
			_, err := h.Read(make([]byte, 16))
			res <- err
		}()
		time.Sleep(100 * time.Millisecond)
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-res:
			if !errors.Is(err, os.ErrClosed) {
				t.Errorf("the blocked Read returned %v, want os.ErrClosed", err)
			}
		case <-time.After(patience):
			t.Fatal("the blocked Read did not return after Close")
		}
		if !slaveHungUp(t, slave) {
			t.Error("the slave was not hung up by Close")
		}
		slave.Close()
		waitFDs(t, fds0)
		waitGoroutines(t, gos0)
	})

	t.Run("NotAMasterRefused", func(t *testing.T) {
		warmPoller(t)
		cases := []struct {
			name string
			make func(t *testing.T) (f *os.File, cleanup func())
		}{
			{"nil", func(*testing.T) (*os.File, func()) { return nil, func() {} }},
			{"closed", func(t *testing.T) (*os.File, func()) {
				f, err := os.Open("/dev/null")
				if err != nil {
					t.Fatal(err)
				}
				f.Close()
				return f, func() {}
			}},
			{"regular file", func(t *testing.T) (*os.File, func()) {
				f, err := os.Create(filepath.Join(t.TempDir(), "plain"))
				if err != nil {
					t.Fatal(err)
				}
				return f, func() {}
			}},
			{"null device", func(t *testing.T) (*os.File, func()) {
				f, err := os.OpenFile("/dev/null", os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				return f, func() {}
			}},
			{"pipe end", func(t *testing.T) (*os.File, func()) {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				return r, func() { w.Close() }
			}},
			{"slave of a pair", func(t *testing.T) (*os.File, func()) {
				m, s := adoptPair(t, false)
				return s, func() { m.Close() }
			}},
		}
		for _, c := range cases {
			before := countFDs(t)
			f, cleanup := c.make(t)
			h, err := Adopt(f, Config{Cols: 80, Rows: 24})
			if err == nil {
				h.Close()
				t.Errorf("%s: Adopt accepted it", c.name)
				cleanup()
				continue
			}
			if h != nil {
				t.Errorf("%s: a host came back with the error", c.name)
			}
			if f != nil {
				if cerr := f.Close(); !errors.Is(cerr, os.ErrClosed) {
					t.Errorf("%s: the given file was not closed (Close: %v)", c.name, cerr)
				}
			}
			cleanup()
			waitFDs(t, before)
		}

		// A size outside the limits is refused, and the master is closed.
		before := countFDs(t)
		master, slave := adoptPair(t, false)
		if h, err := Adopt(master, Config{Cols: 1, Rows: 1}); err == nil || h != nil {
			t.Errorf("a 1x1 size: %v, %v", h, err)
		}
		if !slaveHungUp(t, slave) {
			t.Error("the master of the refused size was not closed")
		}
		slave.Close()
		waitFDs(t, before)
	})

	t.Run("StopSignalsNothing", func(t *testing.T) {
		warmPoller(t)
		got := signals(t)
		master, slave := adoptPair(t, false)
		h, err := Adopt(master, Config{Cols: 80, Rows: 24, ProcRoot: "/nonexistent/proc", CgroupRoot: "/nonexistent/cgroup"})
		if err != nil {
			t.Fatal(err)
		}
		tl := newTail(h)
		t.Cleanup(func() { h.Close(); <-tl.exited })
		returned := make(chan struct{})
		go func() { h.Stop(time.Hour); close(returned) }() // the grace is ignored
		select {
		case <-returned:
		case <-time.After(patience):
			t.Fatal("Stop waited for its grace")
		}
		noSignal(t, got, "after Stop")
		select {
		case <-h.Exited():
		default:
			t.Fatal("Exited is not closed after Stop")
		}
		e := h.Wait()
		if e.Pid != 0 || e.How != "unknown" || !errors.Is(e.Err, ErrEndedByCaller) {
			t.Errorf("Wait: %+v", e)
		}
		if c := h.Counters(); c != (Counters{}) {
			t.Errorf("Counters: %+v", c)
		}
		// Stop does not hang the terminal up: the slave still writes and Read gets it.
		slaveWrite(t, slave, "still here")
		tl.waitFor(t, "still here")
		if !h.hasExited() {
			t.Error("the host is not ended")
		}
		h.Stop(0)
		if err := h.Close(); err != nil {
			t.Fatal(err)
		}
		if err := h.Close(); err != nil {
			t.Fatal(err) // a second Close is safe
		}
		noSignal(t, got, "after Close")
		if h.Wait() != e {
			t.Errorf("the Exit changed: %+v then %+v", e, h.Wait())
		}
		if !slaveHungUp(t, slave) {
			t.Error("Close did not hang the terminal up")
		}
	})

	t.Run("HangupEndsTheSession", func(t *testing.T) {
		warmPoller(t)
		master, slave := adoptPair(t, false)
		h, err := Adopt(master, Config{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatal(err)
		}
		tl := newTail(h)
		t.Cleanup(func() { h.Close(); <-tl.exited })
		var slaveNo int
		if err := h.ctl(func(fd int) (e error) { slaveNo, e = unix.IoctlGetInt(fd, unix.TIOCGPTN); return e }); err != nil {
			t.Fatal(err)
		}
		select {
		case <-h.Exited():
			t.Fatal("Exited is closed before any hangup")
		default:
		}
		slaveWrite(t, slave, "bye")
		slave.Close()
		tl.waitEOF(t)
		if got := string(tl.bytes()); got != "bye" {
			t.Errorf("Read returned %q before the end", got)
		}
		select {
		case <-h.Exited():
		case <-time.After(patience):
			t.Fatal("the host did not end on hangup")
		}
		e := h.Wait()
		if e.Pid != 0 || e.How != "unknown" || !errors.Is(e.Err, ErrHungUp) {
			t.Errorf("Wait: %+v", e)
		}
		h.Stop(time.Hour)
		if got := h.Wait(); got != e {
			t.Errorf("Stop changed the Exit: %+v then %+v", e, got)
		}
		// A slave opened again does not revive the host.
		again, err := os.OpenFile("/dev/pts/"+strconv.Itoa(slaveNo), os.O_RDWR|syscall.O_NOCTTY, 0)
		if err != nil {
			t.Fatalf("open the slave again: %v", err)
		}
		defer again.Close()
		time.Sleep(100 * time.Millisecond)
		select {
		case <-h.Exited():
		default:
			t.Error("a slave opened again reopened Exited")
		}
		if got := h.Wait(); got != e {
			t.Errorf("the Exit changed: %+v then %+v", e, got)
		}
	})

	t.Run("TreeProofIsNotClaimed", func(t *testing.T) {
		warmPoller(t)
		check := func(when string, h *Host) {
			t.Helper()
			if m := h.TreeMethod(); m != TreeMethodNone {
				t.Errorf("%s: TreeMethod %q", when, m)
			}
			gone, proof := h.TreeGone()
			if gone || proof != AdoptedTreeProof {
				t.Errorf("%s: TreeGone = %v, %q", when, gone, proof)
			}
			if strings.HasPrefix(proof, "cgroup") || strings.HasPrefix(proof, "session") {
				t.Errorf("%s: the proof claims a method: %q", when, proof)
			}
		}
		// A fake control group in which this process is alone does not change it.
		procRoot, cgroupRoot, _ := fakeCgroup(t, strconv.Itoa(os.Getpid())+"\n")
		master, slave := adoptPair(t, false)
		h, err := Adopt(master, Config{Cols: 80, Rows: 24, ProcRoot: procRoot, CgroupRoot: cgroupRoot})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close() })
		check("running", h)
		h.Stop(0)
		check("after Stop", h)

		master2, slave2 := adoptPair(t, false)
		h2, err := Adopt(master2, Config{Cols: 80, Rows: 24})
		if err != nil {
			t.Fatal(err)
		}
		tl := newTail(h2)
		t.Cleanup(func() { h2.Close(); <-tl.exited })
		slave2.Close()
		tl.waitEOF(t)
		<-h2.Exited()
		check("after a hangup", h2)
		slave.Close()

		if !h.Adopted() || !h2.Adopted() {
			t.Error("Adopted is false for an adopted host")
		}
		started, _ := start(t, "exit 0")
		if started.Adopted() {
			t.Error("Adopted is true for a host made by Start")
		}
	})

	t.Run("ArgvWithAdoptRefused", func(t *testing.T) {
		warmPoller(t)
		kept, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		defer kept.Close()
		marker := filepath.Join(t.TempDir(), "started")
		argv, env := fakeagent.Command("report " + marker + "; exit 0")
		for _, c := range []struct {
			name string
			mod  func(*Config)
		}{
			{"Argv", func(c *Config) { c.Argv, c.Env = argv, env }},
			{"Env", func(c *Config) { c.Env = []string{"A=b"} }},
			{"Dir", func(c *Config) { c.Dir = t.TempDir() }},
			{"Inherit", func(c *Config) { c.Inherit = []*os.File{kept} }},
			{"NoControllingTerminal", func(c *Config) { c.NoControllingTerminal = true }},
		} {
			before := countFDs(t)
			master, slave := adoptPair(t, false)
			cfg := Config{Cols: 80, Rows: 24}
			c.mod(&cfg)
			h, err := Adopt(master, cfg)
			if err == nil || h != nil {
				if h != nil {
					h.Close()
				}
				t.Errorf("%s: Adopt accepted the config (%v)", c.name, err)
				slave.Close()
				continue
			}
			if !strings.Contains(err.Error(), c.name) {
				t.Errorf("%s: the error does not say which rule: %v", c.name, err)
			}
			if !slaveHungUp(t, slave) {
				t.Errorf("%s: the master was not closed", c.name)
			}
			slave.Close()
			if _, err := kept.Stat(); err != nil {
				t.Errorf("%s: the declared file was closed: %v", c.name, err)
			}
			waitFDs(t, before)
			time.Sleep(20 * time.Millisecond)
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: a program ran (%v)", c.name, err)
			}
		}
	})
}
