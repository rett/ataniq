package peercred

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

// pair makes a connected pair of Unix connections in this process. This is
// the one package whose tests use a real socketpair.
func pair(t *testing.T) (a, b *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	var conns [2]*net.UnixConn
	for i, fd := range fds {
		f := os.NewFile(uintptr(fd), "peercred-pair")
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

func TestPeerCred(t *testing.T) {
	t.Run("SocketpairOwnUID", func(t *testing.T) {
		a, _ := pair(t)
		p, err := New().Read(a)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		if p.UID() != uint32(os.Geteuid()) || p.GID() != uint32(os.Getegid()) {
			t.Fatalf("peer is %d:%d, this process is %d:%d", p.UID(), p.GID(), os.Geteuid(), os.Getegid())
		}
		if p.PID() != os.Getpid() {
			t.Fatalf("peer pid %d, this process %d", p.PID(), os.Getpid())
		}
	})

	t.Run("PidfdMatchesPID", func(t *testing.T) {
		a, _ := pair(t)
		p, err := New().Read(a)
		if err != nil {
			t.Fatal(err)
		}
		if p.Pidfd() < 0 {
			t.Fatal("no pidfd")
		}
		got, err := PidfdPID(p.Pidfd())
		if err != nil {
			t.Fatal(err)
		}
		if got != p.PID() || got != os.Getpid() {
			t.Fatalf("pidfd names %d, credentials %d, this process %d", got, p.PID(), os.Getpid())
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		if p.Pidfd() >= 0 || p.Close() != nil {
			t.Fatal("a closed peer keeps its pidfd, or its second Close fails")
		}
		if _, err := p.Cgroup(); err == nil {
			t.Fatal("the cgroup of a closed peer was read")
		}
	})

	t.Run("CgroupFromPidfd", func(t *testing.T) {
		a, _ := pair(t)
		p, err := New().Read(a)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		want, err := os.ReadFile("/proc/self/cgroup")
		if err != nil {
			t.Skipf("no /proc/self/cgroup: %v", err)
		}
		wantPath, err := ParseCgroup(string(want))
		if err != nil {
			t.Skipf("no unified cgroup here: %v", err)
		}
		got, err := p.Cgroup()
		if err != nil {
			t.Fatal(err)
		}
		if got != wantPath {
			t.Fatalf("cgroup %q, want %q", got, wantPath)
		}
		for _, c := range []struct {
			text, path string
			err        error
		}{
			{"0::/a/b.service\n", "/a/b.service", nil},
			{"12:cpu:/x\n0::/y\n", "/y", nil},
			{"12:cpu:/x\n", "", ErrNoCgroup},
			{"0::/gone (deleted)\n", "", ErrNoCgroup},
			{"0::relative\n", "", ErrNoCgroup},
			{"", "", ErrNoCgroup},
		} {
			if path, err := ParseCgroup(c.text); path != c.path || !errors.Is(err, c.err) && err != c.err {
				t.Errorf("ParseCgroup(%q) = %q, %v; want %q, %v", c.text, path, err, c.path, c.err)
			}
		}
	})

	t.Run("CgroupOfAnExitedPeer", func(t *testing.T) {
		// A pidfd of a child: its cgroup reads while it runs and is refused
		// as gone once it has exited and been reaped, though the pidfd stays.
		sleep, err := exec.LookPath("sleep")
		if err != nil {
			t.Skip("no sleep")
		}
		cmd := exec.Command(sleep, "60")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		fd, err := unix.PidfdOpen(cmd.Process.Pid, 0)
		if err != nil {
			cmd.Process.Kill()
			cmd.Wait()
			t.Skipf("no pidfd_open: %v", err)
		}
		p := &peer{pid: cmd.Process.Pid, pidfd: fd}
		defer p.Close()
		if _, err := p.Cgroup(); err != nil {
			cmd.Process.Kill()
			cmd.Wait()
			t.Fatalf("running child: %v", err)
		}
		cmd.Process.Kill()
		cmd.Wait()
		if cg, err := p.Cgroup(); !errors.Is(err, ErrGone) {
			t.Fatalf("exited child: cgroup %q, error %v; want ErrGone", cg, err)
		}
	})

	t.Run("PidfdOfAnotherNamespaceRefused", func(t *testing.T) {
		for _, c := range []struct {
			text string
			pid  int
			err  error
		}{
			{"pos:\t0\nPid:\t4242\nNSpid:\t4242\n", 4242, nil},
			{"Pid:\t0\n", 0, ErrOtherNamespace},
			{"Pid:\t-1\n", 0, ErrGone},
		} {
			if pid, err := parseFdinfoPid(c.text); pid != c.pid || !errors.Is(err, c.err) && err != c.err {
				t.Errorf("parseFdinfoPid(%q) = %d, %v; want %d, %v", c.text, pid, err, c.pid, c.err)
			}
		}
		if errors.Is(ErrOtherNamespace, ErrGone) || errors.Is(ErrGone, ErrOtherNamespace) {
			t.Fatal("the two errors must be distinct")
		}
		// Read and Cgroup refuse a pidfd that shows pid 0, as ErrOtherNamespace
		// and not as ErrGone.
		saved := pidfdPID
		defer func() { pidfdPID = saved }()
		pidfdPID = func(int) (int, error) { return 0, ErrOtherNamespace }
		a, _ := pair(t)
		if p, err := New().Read(a); p != nil || !errors.Is(err, ErrOtherNamespace) || errors.Is(err, ErrGone) {
			t.Fatalf("Read: peer %v, error %v; want ErrOtherNamespace", p, err)
		}
		pidfdPID = saved
		p, err := New().Read(a)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		pidfdPID = func(int) (int, error) { return 0, ErrOtherNamespace }
		if cg, err := p.Cgroup(); !errors.Is(err, ErrOtherNamespace) {
			t.Fatalf("Cgroup %q, error %v; want ErrOtherNamespace", cg, err)
		}
	})

	t.Run("CgroupAndCloseRace", func(t *testing.T) {
		// Cgroup holds the lock while it uses the descriptor, so a Close at
		// the same time either waits or finds it closed: the only errors are
		// os.ErrClosed, and nothing reads another descriptor. Run with -race
		// to check the lock.
		a, _ := pair(t)
		p, err := New().Read(a)
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, 64)
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 20; j++ {
					if _, err := p.Cgroup(); err != nil && !errors.Is(err, os.ErrClosed) && !errors.Is(err, ErrNoCgroup) {
						errs <- err
					}
				}
			}()
		}
		p.Close()
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Errorf("Cgroup during Close: %v", err)
		}
		if _, err := p.Cgroup(); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("Cgroup after Close: %v; want os.ErrClosed", err)
		}
	})

	t.Run("FakeReturnsInjected", func(t *testing.T) {
		x, y := net.Pipe()
		defer x.Close()
		defer y.Close()
		injected := errors.New("injected")
		f := &Fake{
			Cred:   Cred{UID: 1234, GID: 55, PID: 4321, Cgroup: "/system.slice/a.service"},
			ByConn: map[net.Conn]Cred{y: {UID: 7, PID: 8, CgroupErr: injected}},
		}
		var r Reader = f
		p, err := r.Read(x)
		if err != nil {
			t.Fatal(err)
		}
		cg, err := p.Cgroup()
		if p.UID() != 1234 || p.GID() != 55 || p.PID() != 4321 || p.Pidfd() != -1 || cg != "/system.slice/a.service" || err != nil || p.Close() != nil {
			t.Fatalf("fake peer %d:%d pid %d fd %d cgroup %q %v", p.UID(), p.GID(), p.PID(), p.Pidfd(), cg, err)
		}
		q, err := r.Read(y)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Cgroup(); q.UID() != 7 || q.PID() != 8 || err != injected {
			t.Fatalf("per-connection fake: uid %d pid %d err %v", q.UID(), q.PID(), err)
		}
		f.Err = injected
		if p, err := r.Read(x); p != nil || err != injected {
			t.Fatalf("Read = %v, %v; want the injected error", p, err)
		}
	})

	t.Run("ClosedConnRefused", func(t *testing.T) {
		a, _ := pair(t)
		a.Close()
		if p, err := New().Read(a); err == nil || p != nil || !errors.Is(err, net.ErrClosed) {
			t.Fatalf("closed connection: peer %v, error %v", p, err)
		}
		x, y := net.Pipe()
		defer x.Close()
		defer y.Close()
		if p, err := New().Read(x); p != nil || !errors.Is(err, ErrNotUnix) {
			t.Fatalf("net.Pipe: peer %v, error %v", p, err)
		}
		if p, err := New().Read(nil); p != nil || !errors.Is(err, ErrNotUnix) {
			t.Fatalf("nil connection: peer %v, error %v", p, err)
		}
	})
}
