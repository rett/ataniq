//go:build linux

package session

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/ptyhost"
)

// adoptPair opens a pseudo-terminal pair of the test's own, from /dev/ptmx. The
// master is non-blocking; the slave is non-blocking too (so that a read of it
// has a deadline) and raw: no echo, no newline translation. Both are closed by
// the cleanup, if the test has not closed them.
func adoptPair(t *testing.T) (master, slave *os.File) {
	t.Helper()
	mfd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v", err)
	}
	if err := unix.IoctlSetPointerInt(mfd, unix.TIOCSPTLCK, 0); err != nil {
		unix.Close(mfd)
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(mfd, unix.TIOCGPTN)
	if err != nil {
		unix.Close(mfd)
		t.Fatal(err)
	}
	sfd, err := unix.Open(fmt.Sprintf("/dev/pts/%d", n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		unix.Close(mfd)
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

// warmPoller opens and closes a pair once, so that the runtime's poller exists
// before a test counts descriptors and goroutines.
func warmPoller(t *testing.T) {
	t.Helper()
	m, s := adoptPair(t)
	s.Close()
	m.Close()
}

func slaveSize(t *testing.T, slave *os.File) (cols, rows int) {
	t.Helper()
	rc, err := slave.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	var ws *unix.Winsize
	var ierr error
	if err := rc.Control(func(fd uintptr) { ws, ierr = unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ) }); err != nil || ierr != nil {
		t.Fatalf("size of the slave: %v, %v", err, ierr)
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

// slaveHungUp reports whether the slave reads end of file or EIO: the master
// side is closed.
func slaveHungUp(t *testing.T, slave *os.File) bool {
	t.Helper()
	if err := slave.SetReadDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	_, err := slave.Read(make([]byte, 1))
	return errors.Is(err, syscall.EIO) || errors.Is(err, io.EOF)
}

func slaveWrite(t *testing.T, slave *os.File, s string) {
	t.Helper()
	if _, err := slave.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

// adoptConfig is a session config over a master and no program.
func (e *testEnv) adoptConfig(master *os.File) Config {
	return Config{
		Role: "proj/lead", Epoch: "e1", Cols: 100, Rows: 30,
		AdoptedMaster: master,
		RoleLock:      e.lock, StateDir: e.stateDir, Log: e.log,
		StreamWait: 200 * time.Millisecond,
		PTY:        ptyhost.Config{NoCgroup: true},
	}
}

// startAdopted opens a pair and starts a session over its master. The cleanup
// closes the slave first and then the session.
func (e *testEnv) startAdopted(mod ...func(*Config)) (*Session, *os.File) {
	e.t.Helper()
	master, slave := adoptPair(e.t)
	cfg := e.adoptConfig(master)
	for _, m := range mod {
		m(&cfg)
	}
	s, err := Start(cfg)
	if err != nil {
		e.t.Fatalf("Start: %v", err)
	}
	e.t.Cleanup(func() { s.Close() })
	e.t.Cleanup(func() { slave.Close() })
	return s, slave
}

// signals takes SIGTERM and SIGHUP, so that a session that signalled its own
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

// lockIsFree takes the role lock at path and gives it back.
func lockIsFree(t *testing.T, path string) {
	t.Helper()
	f, err := TakeRoleLock(path)
	if err != nil {
		t.Errorf("the role lock is not free: %v", err)
		return
	}
	f.Close()
}

func stateEvents(evs []eventlog.Event, state string) int {
	n := 0
	for _, ev := range eventsNamed(evs, eventlog.EventState) {
		if ev.State == state {
			n++
		}
	}
	return n
}

func TestAdopt(t *testing.T) {
	t.Run("ReadsAndWritesTheGivenMaster", func(t *testing.T) {
		e := newEnv(t)
		s, slave := e.startAdopted()
		slaveWrite(t, slave, "hello from the terminal")
		waitScreen(t, s, "hello from the terminal")
		if h := s.Input([]byte("typed")); h.Err != nil || h.Written != 5 {
			t.Fatalf("Input: %+v", h)
		}
		if got := slaveRead(t, slave, 5); got != "typed" {
			t.Errorf("the slave read %q", got)
		}
		if c, r, err := s.Resize(120, 40); err != nil || c != 120 || r != 40 {
			t.Fatalf("Resize: %d %d %v", c, r, err)
		}
		if c, r := slaveSize(t, slave); c != 120 || r != 40 {
			t.Errorf("the slave's size is %dx%d, want 120x40", c, r)
		}
		if pid := s.Pid(); pid != 0 {
			t.Errorf("Pid %d", pid)
		}
		if n := len(eventsNamed(e.events(), eventlog.EventStart)); n != 1 {
			t.Errorf("%d start events", n)
		}
		f := s.Facts()
		if f.StreamEnded != No || f.TUIExited != Unknown || f.TreeGone != Unknown || f.Status != nil {
			t.Errorf("live facts %+v", f)
		}
		if _, err := s.Final(); !errors.Is(err, ErrNotOver) {
			t.Errorf("Final: %v", err)
		}
		select {
		case <-s.Done():
			t.Error("Done is closed while the terminal is up")
		default:
		}
	})

	t.Run("NotAMasterRefused", func(t *testing.T) {
		e := newEnv(t)
		warmPoller(t)
		fds0, gos0 := countFDs(t), runtime.NumGoroutine()
		for _, c := range []string{"regular file", "slave of a pair"} {
			var given *os.File
			var cleanup func()
			if c == "regular file" {
				f, err := os.Create(filepath.Join(t.TempDir(), "plain"))
				if err != nil {
					t.Fatal(err)
				}
				given, cleanup = f, func() {}
			} else {
				m, sl := adoptPair(t)
				given, cleanup = sl, func() { m.Close() }
			}
			held, err := TakeRoleLock(e.lock)
			if err != nil {
				t.Fatal(err)
			}
			cfg := e.adoptConfig(given)
			cfg.RoleLock, cfg.HeldRoleLock = "", held
			s, err := Start(cfg)
			if err == nil {
				s.Close()
				t.Errorf("%s: Start accepted the file", c)
				cleanup()
				continue
			}
			if cerr := given.Close(); !errors.Is(cerr, os.ErrClosed) {
				t.Errorf("%s: the given file was not closed (Close: %v)", c, cerr)
			}
			if cerr := held.Close(); !errors.Is(cerr, os.ErrClosed) {
				t.Errorf("%s: the held role lock was not closed (Close: %v)", c, cerr)
			}
			lockIsFree(t, e.lock)
			cleanup()
		}
		if n := len(eventsNamed(e.events(), eventlog.EventStart)); n != 0 {
			t.Errorf("%d start events", n)
		}
		settled(t, fds0, gos0)
	})

	t.Run("StopSignalsNothing", func(t *testing.T) {
		e := newEnv(t)
		got := signals(t)
		s, slave := e.startAdopted(func(c *Config) { c.StopGrace = time.Hour })
		slaveWrite(t, slave, "before")
		waitScreen(t, s, "before")
		returned := make(chan struct{})
		go func() { s.Stop(); close(returned) }()
		select {
		case <-returned:
		case <-time.After(patience):
			t.Fatal("Stop waited for its grace")
		}
		noSignal(t, got, "after Stop")
		waitDone(t, s) // the test still holds the slave: the short StreamWait runs out
		f := s.Facts()
		if f.StreamEnded != No || f.TUIExited != Unknown || f.TreeGone != Unknown || f.Status != nil {
			t.Errorf("final facts %+v", f)
		}
		// Stop did not hang the terminal up: the slave still writes and the
		// session's host is still readable until Close.
		slaveWrite(t, slave, "after")
		s.Close()
		noSignal(t, got, "after Close")
		if !slaveHungUp(t, slave) {
			t.Error("Close did not hang the terminal up")
		}
		evs := e.events()
		if n := stateEvents(evs, "stopping"); n != 1 {
			t.Errorf("%d stopping events", n)
		}
		if n := len(eventsNamed(evs, eventlog.EventExit)); n != 1 {
			t.Errorf("%d exit events", n)
		}
	})

	t.Run("HangupEndsTheSession", func(t *testing.T) {
		e := newEnv(t)
		warmPoller(t)
		fds0, gos0 := countFDs(t), runtime.NumGoroutine()
		s, slave := e.startAdopted(func(c *Config) { c.TreeWait = time.Hour; c.StreamWait = patience })
		slaveWrite(t, slave, "last words")
		waitScreen(t, s, "last words")
		slave.Close() // the hangup; no Stop
		waitDone(t, s)
		rec, err := s.Final()
		if err != nil {
			t.Fatal(err)
		}
		f := rec.Facts
		if f.StreamEnded != Yes || f.TUIExited != Unknown || f.TreeGone != Unknown || f.Status != nil {
			t.Errorf("final facts %+v", f)
		}
		if !strings.Contains(rec.Screen.Text, "last words") {
			t.Errorf("the last screen is %q", rec.Screen.Text)
		}
		st, err := os.Stat(filepath.Join(e.stateDir, FinalName))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Errorf("final.json: %v, %v", st, err)
		}
		exits := eventsNamed(e.events(), eventlog.EventExit)
		if len(exits) != 1 {
			t.Fatalf("%d exit events", len(exits))
		}
		ev := exits[0]
		if ev.StreamEnded == nil || !*ev.StreamEnded || ev.TUIExited != nil || ev.TreeGone != nil || ev.ExitStatus != nil {
			t.Errorf("the exit event: %+v", ev.Fields)
		}
		if h := s.Input([]byte("x")); !errors.Is(h.Err, ErrClosed) {
			t.Errorf("Input after the end: %+v", h)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
		settled(t, fds0, gos0)
	})

	t.Run("TreeProofIsNotClaimed", func(t *testing.T) {
		e := newEnv(t)
		s, slave := e.startAdopted()
		live := s.Facts()
		if live.TreeMethod != ptyhost.TreeMethodNone || live.TreeWeak || live.TreeProof != ptyhost.AdoptedTreeProof {
			t.Errorf("live facts %+v", live)
		}
		slave.Close()
		waitDone(t, s)
		rec, err := s.Final()
		if err != nil {
			t.Fatal(err)
		}
		for what, f := range map[string]Facts{"Final": rec.Facts, "Facts": s.Facts()} {
			if f.TreeMethod != ptyhost.TreeMethodNone || f.TreeWeak || f.TreeProof != ptyhost.AdoptedTreeProof {
				t.Errorf("%s: %+v", what, f)
			}
		}
		b, err := os.ReadFile(filepath.Join(e.stateDir, FinalName))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), `"tree_method": "none"`) || strings.Contains(string(b), "tree_proof_is_weaker") {
			t.Errorf("final.json: %s", b)
		}
		for _, name := range []string{"pty_scan_errors", "pty_cgroup_errors", "pty_pidfd_failures"} {
			if v, ok := rec.Counters[name]; !ok || v != 0 {
				t.Errorf("counter %s is %d (present %v) in the record", name, v, ok)
			}
			if v := s.Counters()[name]; v != 0 {
				t.Errorf("counter %s is %d", name, v)
			}
		}
	})

	t.Run("ArgvWithAdoptRefused", func(t *testing.T) {
		e := newEnv(t)
		warmPoller(t)
		kept, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		defer kept.Close()
		marker := filepath.Join(t.TempDir(), "started")
		argv, env := fakeagent.Command("report " + marker + "; exit 0")
		fds0, gos0 := countFDs(t), runtime.NumGoroutine()
		for _, c := range []struct {
			name  string
			early bool // refused by Start itself, before any lock
			mod   func(*Config)
		}{
			{"Argv", true, func(c *Config) { c.Argv, c.Env = argv, env }},
			{"Env", true, func(c *Config) { c.Env = []string{"A=b"} }},
			{"Dir", true, func(c *Config) { c.Dir = t.TempDir() }},
			{"Inherit", false, func(c *Config) { c.PTY.Inherit = []*os.File{kept} }},
			{"NoControllingTerminal", false, func(c *Config) { c.PTY.NoControllingTerminal = true }},
		} {
			master, slave := adoptPair(t)
			lock := filepath.Join(t.TempDir(), "lock")
			cfg := e.adoptConfig(master)
			cfg.RoleLock = lock
			c.mod(&cfg)
			s, err := Start(cfg)
			if err == nil {
				s.Close()
				t.Errorf("%s: Start accepted the config", c.name)
				slave.Close()
				continue
			}
			if c.early {
				if !strings.Contains(err.Error(), "Config.AdoptedMaster excludes Argv, Env and Dir") {
					t.Errorf("%s: %v", c.name, err)
				}
				if _, serr := os.Stat(lock); !errors.Is(serr, os.ErrNotExist) {
					t.Errorf("%s: a role lock was taken before the refusal (%v)", c.name, serr)
				}
			} else {
				lockIsFree(t, lock)
			}
			if !slaveHungUp(t, slave) {
				t.Errorf("%s: the master was not closed", c.name)
			}
			slave.Close()
			if _, err := kept.Stat(); err != nil {
				t.Errorf("%s: the declared file was closed: %v", c.name, err)
			}
			time.Sleep(20 * time.Millisecond)
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: a program ran (%v)", c.name, err)
			}
		}
		if n := len(eventsNamed(e.events(), eventlog.EventStart)); n != 0 {
			t.Errorf("%d start events", n)
		}
		settled(t, fds0, gos0)
	})
}
