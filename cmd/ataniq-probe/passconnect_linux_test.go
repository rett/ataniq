//go:build linux

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/startwire"
)

// The tests of --connect run the test binary again as the probe. Every socket
// is a unix stream socket the test makes with golang.org/x/sys/unix under
// t.TempDir(), bound through a descriptor of its folder, so the length of the
// temporary folder never matters. The test is the holder's end. "Nothing was
// connected" is a non-blocking accept that finds nothing after the probe
// exited, and "nothing was executed" is noAgent.

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ownedFD is a descriptor the test closes once: by hand or with the test.
type ownedFD struct{ fd int }

func (o *ownedFD) close() {
	if o.fd >= 0 {
		unix.Close(o.fd)
		o.fd = -1
	}
}

func own(t *testing.T, fd int) *ownedFD {
	o := &ownedFD{fd: fd}
	t.Cleanup(o.close)
	return o
}

// gateDir is a real folder under t.TempDir() held open by descriptor.
type gateDir struct {
	path string
	fd   int
}

func newGateDir(t *testing.T, dir string) gateDir {
	t.Helper()
	real, err := filepath.EvalSymlinks(dir) // a link above it would be refused
	must(t, err)
	fd, err := unix.Open(real, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	must(t, err)
	own(t, fd)
	return gateDir{path: real, fd: fd}
}

func (d gateDir) join(name string) string { return filepath.Join(d.path, name) }

// listen binds a non-blocking stream socket at name through the folder's
// descriptor, and listens on it.
func (d gateDir) listen(t *testing.T, name string) *ownedFD {
	t.Helper()
	s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	must(t, err)
	l := own(t, s)
	must(t, unix.Bind(s, &unix.SockaddrUnix{Name: fmt.Sprintf("/proc/self/fd/%d/%s", d.fd, name)}))
	must(t, unix.Listen(s, 4))
	return l
}

// idParts is the device and inode of the entry, as numbers.
func (d gateDir) idParts(t *testing.T, name string) (dev, ino uint64) {
	t.Helper()
	var st unix.Stat_t
	must(t, unix.Fstatat(d.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW))
	return uint64(st.Dev), uint64(st.Ino)
}

// id is the same, as the probe is told it.
func (d gateDir) id(t *testing.T, name string) string {
	t.Helper()
	dev, ino := d.idParts(t, name)
	return strconv.FormatUint(dev, 10) + ":" + strconv.FormatUint(ino, 10)
}

// pollReadable waits up to wait for the descriptor to be readable. It touches
// no test, so a goroutine may call it.
func pollReadable(fd int, wait time.Duration) (bool, error) {
	for deadline := time.Now().Add(wait); ; {
		left := time.Until(deadline)
		if left <= 0 {
			return false, nil
		}
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int((left+time.Millisecond-1)/time.Millisecond))
		if err != unix.EINTR {
			return n > 0, err
		}
	}
}

func waitReadable(t *testing.T, fd int) bool {
	t.Helper()
	ok, err := pollReadable(fd, guard)
	must(t, err)
	return ok
}

// accept takes the one connection the probe made, or fails.
func accept(t *testing.T, l *ownedFD) *ownedFD {
	t.Helper()
	if !waitReadable(t, l.fd) {
		t.Fatal("the probe did not connect")
	}
	c, _, err := unix.Accept4(l.fd, unix.SOCK_CLOEXEC)
	must(t, err)
	return own(t, c)
}

// nothingConnected says the listener's queue is empty.
func nothingConnected(t *testing.T, l *ownedFD, what string) {
	t.Helper()
	c, _, err := unix.Accept4(l.fd, unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK)
	if err == nil {
		unix.Close(c)
		t.Errorf("%s: a connection was made", what)
	} else if err != unix.EAGAIN {
		t.Errorf("%s: accept: %v, want EAGAIN", what, err)
	}
}

func connectOpt(fd, fd2 int, id, path string) []string {
	return []string{optConnect, fmt.Sprintf("%d,%d", fd, fd2), id, path}
}

// gateOpt is --connect at the numbers 5 and 6.
func gateOpt(id, path string) []string { return connectOpt(5, 6, id, path) }

// refusedRun starts the probe with the options and checks the status, one line
// that holds the words, and no agent. With whole (a path), the line is exactly
// the refusal of --connect 5,6 with the words as its reason and that path.
func refusedRun(t *testing.T, code int, want, whole string, opts ...string) *probeRun {
	t.Helper()
	r := startPass(t, runOpts{mode: modeFake}, opts...)
	if got := r.wait(); got != code {
		t.Errorf("exit %d, want %d (stderr: %s)", got, code, r.stderr)
	}
	oneLine(t, r.stderr.String())
	if !strings.Contains(r.stderr.String(), want) {
		t.Errorf("stderr %q does not contain %q", r.stderr, want)
	}
	if line := fmt.Sprintf("ataniq-probe: pass-fds: --connect 5,6: %s (path %q)\n", want, whole); whole != "" && r.stderr.String() != line {
		t.Errorf("stderr %q, want %q", r.stderr, line)
	}
	r.noAgent()
	return r
}

func TestPassConnect(t *testing.T) {
	t.Run("PlacedAtBothNumbers", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		pf, wf := newPassFixture(t), newWalkFixture(t)
		opts := append([]string{"--read", "7=" + pf.a}, walkOpt(false, 8, wf.owned, "settings.json")...)
		r := startPass(t, runOpts{mode: modeFake}, append(opts, gateOpt(d.id(t, "s"), d.join("s"))...)...)
		c := accept(t, l)
		cred, err := unix.GetsockoptUcred(c.fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
		must(t, err)
		if int(cred.Pid) != r.cmd.Process.Pid {
			t.Errorf("the peer is process %d, want the probe, %d", cred.Pid, r.cmd.Process.Pid)
		}
		_, err = unix.Write(c.fd, []byte{startwire.GateAdmit})
		must(t, err)
		if code := r.wait(); code != 0 {
			t.Fatalf("exit %d: %s", code, r.stderr)
		}
		a := r.agent()
		if len(a.FDs) != 4 {
			t.Errorf("descriptors %+v, want 5, 6, 7 and 8 only", a.FDs)
		}
		five, _ := fdByNumber(a, 5)
		for _, n := range []int{5, 6} {
			got, ok := fdByNumber(a, n)
			switch {
			case !ok:
				t.Errorf("descriptor %d is missing", n)
			case got.Mode&unix.S_IFMT != unix.S_IFSOCK || got.Dev != five.Dev || got.Ino != five.Ino:
				t.Errorf("descriptor %d: mode %#o, %d:%d; want a socket, the same as 5 (%d:%d)", n, got.Mode, got.Dev, got.Ino, five.Dev, five.Ino)
			case got.Flags&unix.O_ACCMODE != unix.O_RDWR || got.Flags&unix.O_NONBLOCK != 0 || got.Cloexec:
				t.Errorf("descriptor %d: flags %#o, close-on-exec %v; want read-write, blocking, inherited", n, got.Flags, got.Cloexec)
			}
		}
		if got, ok := fdByNumber(a, 7); !ok || got.Link != pf.a || got.Head != "alpha" {
			t.Errorf("the --read file is %+v", got)
		}
		wantWalked(t, a, 8, wf.settings, false)
		// No process keeps a copy of the connection.
		if !waitReadable(t, c.fd) {
			t.Fatal("the connection is still open after the agent exited")
		}
		if n, err := unix.Read(c.fd, make([]byte, 1)); n != 0 || err != nil {
			t.Errorf("read %d, %v, want end of file", n, err)
		}
	})

	t.Run("ReplacedEntryRefused", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		a := d.listen(t, "s")
		id := d.id(t, "s")
		must(t, unix.Renameat(d.fd, "s", d.fd, "old"))
		b := d.listen(t, "s")
		const want = "the entry is not the socket named by DEV:INO"
		refusedRun(t, exitSetup, want, d.join("s"), gateOpt(id, d.join("s"))...)
		nothingConnected(t, a, "the socket that was named")
		nothingConnected(t, b, "the socket that replaced it")
		// A wrong identity on an entry nobody replaced.
		dev, ino := d.idParts(t, "s")
		refusedRun(t, exitSetup, want, "", gateOpt(fmt.Sprintf("%d:%d", dev, ino+1), d.join("s"))...)
		nothingConnected(t, b, "a wrong inode")
	})

	t.Run("NotASocketRefused", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		must(t, os.WriteFile(d.join("file"), []byte("x"), 0o600))
		must(t, unix.Mkfifo(d.join("fifo"), 0o600))
		must(t, os.Mkdir(d.join("folder"), 0o700))
		for _, name := range []string{"file", "fifo", "folder"} {
			t.Run(name, func(t *testing.T) {
				refusedRun(t, exitSetup, "the entry is not a socket", d.join(name), gateOpt(d.id(t, name), d.join(name))...)
			})
		}
		nothingConnected(t, l, "the real socket")
	})

	t.Run("LinkRefused", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		id := d.id(t, "s")
		must(t, os.Symlink(d.join("s"), d.join("lnk")))
		must(t, os.Symlink(d.path, d.path+"-link"))
		refusedRun(t, exitSetup, "the entry is a symbolic link (not followed)", "", gateOpt(id, d.join("lnk"))...)
		refusedRun(t, exitSetup, "the folder of the socket is reached through a symbolic link", "", gateOpt(id, d.path+"-link/s")...)
		nothingConnected(t, l, "the socket behind the links")
	})

	t.Run("NoAdmissionByteExecutesNothing", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		r := startPass(t, runOpts{mode: modeFake}, gateOpt(d.id(t, "s"), d.join("s"))...)
		accept(t, l).close() // its end closed without a byte
		if code := r.wait(); code != exitSetup {
			t.Errorf("exit %d, want %d", code, exitSetup)
		}
		want := "the holder closed the connection before its admission byte"
		if r.stderr.String() != fmt.Sprintf("ataniq-probe: pass-fds: --connect 5,6: %s (path %q)\n", want, d.join("s")) {
			t.Errorf("stderr %q", r.stderr)
		}
		r.noAgent()

		// The listener is gone and the entry remains.
		g := newGateDir(t, t.TempDir())
		g.listen(t, "s").close()
		refusedRun(t, exitSetup, "nothing listens on the socket", "", gateOpt(g.id(t, "s"), g.join("s"))...)

		// The deadline, in the process, with a short wait.
		h := newGateDir(t, t.TempDir())
		hl := h.listen(t, "s")
		dev, ino := h.idParts(t, "s")
		count := func() int {
			fds, err := hostListFDs()
			must(t, err)
			return len(fds)
		}
		before := count()
		accepted := make(chan int, 1)
		go func() { // accepts and stays silent
			c := -1
			if ok, _ := pollReadable(hl.fd, guard); ok {
				c, _, _ = unix.Accept4(hl.fd, unix.SOCK_CLOEXEC)
			}
			accepted <- c
		}()
		files, err := connectGate(fdConnect{FD: 5, FD2: 6, Dev: dev, Ino: ino, Path: h.join("s")}, 100*time.Millisecond)
		if peer := <-accepted; peer < 0 {
			t.Error("the silent listener did not accept")
		} else {
			unix.Close(peer)
		}
		if err == nil || files != nil {
			t.Fatalf("connectGate gave %+v, %v, want the deadline", files, err)
		}
		if want := "--connect 5,6: no admission byte within 100ms (path "; !strings.HasPrefix(err.Error(), want) {
			t.Errorf("error %q does not start with %q", err, want)
		}
		if after := count(); after != before {
			t.Errorf("%d descriptors before, %d after", before, after)
		}
		if got := hostPassDeps().admitWait; got != 10*time.Second {
			t.Errorf("the host waits %v for the admission byte, want 10s", got)
		}
	})

	t.Run("WrongAdmissionByteExecutesNothing", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		id := d.id(t, "s")
		for _, b := range []byte{0x00, 0x05, 0x07, 'Q'} {
			t.Run(fmt.Sprintf("byte %02x", b), func(t *testing.T) {
				r := startPass(t, runOpts{mode: modeFake}, gateOpt(id, d.join("s"))...)
				_, err := unix.Write(accept(t, l).fd, []byte{b})
				must(t, err)
				if code := r.wait(); code != exitSetup {
					t.Errorf("exit %d, want %d", code, exitSetup)
				}
				want := fmt.Sprintf("ataniq-probe: pass-fds: --connect 5,6: the admission byte is not the one expected (path %q)\n", d.join("s"))
				if r.stderr.String() != want {
					t.Errorf("stderr %q, want %q", r.stderr, want)
				}
				r.noAgent()
			})
		}
	})

	t.Run("TwiceRefused", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		id := d.id(t, "s")
		opts := append(gateOpt(id, d.join("s")), connectOpt(7, 8, id, d.join("s"))...)
		var ue *usageError
		if _, err := parsePassFDs(append(append([]string{}, opts...), "--", "/bin/true")); !errors.As(err, &ue) || !strings.Contains(err.Error(), "--connect is given twice") {
			t.Errorf("parse: %v, want a usage error, given twice", err)
		}
		r := refusedRun(t, exitSetup, "--connect is given twice", "", opts...)
		if !strings.HasPrefix(r.stderr.String(), "ataniq-probe: usage: pass-fds: ") {
			t.Errorf("stderr %q", r.stderr)
		}
		nothingConnected(t, l, "a second --connect")
	})

	t.Run("ConnectsAfterTheWalks", func(t *testing.T) {
		d := newGateDir(t, t.TempDir())
		l := d.listen(t, "s")
		good := gateOpt(d.id(t, "s"), d.join("s"))
		pf, wf := newPassFixture(t), newWalkFixture(t)
		must(t, os.Symlink(wf.settings, filepath.Join(wf.owned, "planted")))
		for _, c := range []struct {
			name string
			code int
			want string
			opts []string
		}{
			{"a walk through a link", exitWalk, "symbolic link", walkOpt(false, 8, wf.owned, "planted")},
			{"a --read FIFO", exitSetup, "not a regular file", []string{"--read", "7=" + pf.fifo}},
			{"a --write FIFO with no reader", exitSetup, "no process has it open for reading", []string{"--write", "7=" + pf.fifo}},
		} {
			t.Run(c.name, func(t *testing.T) {
				refusedRun(t, c.code, c.want, "", append(append([]string{}, good...), c.opts...)...)
				refusedRun(t, c.code, c.want, "", append(append([]string{}, c.opts...), good...)...)
				nothingConnected(t, l, c.name)
			})
		}
	})

	t.Run("CountsTowardTheCap", func(t *testing.T) {
		const id, sock = "1:2", "/a/b/s"
		others := func(n int) []string {
			var out []string
			for fd := 300; fd < 300+n; fd++ {
				out = append(out, "--read", strconv.Itoa(fd)+"=/f")
			}
			return out
		}
		parse := func(opts ...string) (passArgs, error) {
			return parsePassFDs(append(append([]string{}, opts...), "--", "/bin/true"))
		}
		conn := gateOpt(id, sock)
		for name, opts := range map[string][]string{
			"connect last":  append(others(maxPassFDs-2), conn...),
			"connect first": append(append([]string{}, conn...), others(maxPassFDs-2)...),
		} {
			a, err := parse(opts...)
			if err != nil {
				t.Errorf("%s, 126 others: %v", name, err)
				continue
			}
			got := a.targets()
			if len(got) != maxPassFDs || got[maxPassFDs-2] != 5 || got[maxPassFDs-1] != 6 || a.Connect == nil || *a.Connect != (fdConnect{FD: 5, FD2: 6, Dev: 1, Ino: 2, Path: sock}) {
				t.Errorf("%s: targets %v, connect %+v", name, got, a.Connect)
			}
		}
		for name, opts := range map[string][]string{
			"connect last":  append(others(maxPassFDs-1), conn...),
			"connect first": append(append([]string{}, conn...), others(maxPassFDs-1)...),
		} {
			if _, err := parse(opts...); err == nil || !strings.Contains(err.Error(), "more than 128 descriptors") {
				t.Errorf("%s, 127 others: %v, want the cap", name, err)
			}
		}
		for _, other := range [][]string{{"--read", "5=/f"}, {"--write", "6=/f"}, walkOpt(true, 5, "/a", "b"), walkOpt(false, 6, "/a", "b")} {
			for name, opts := range map[string][]string{"before": append(append([]string{}, other...), conn...), "after": append(append([]string{}, conn...), other...)} {
				if _, err := parse(opts...); err == nil || !strings.Contains(err.Error(), "is given twice") {
					t.Errorf("%v %s the connect: %v, want given twice", other, name, err)
				}
			}
		}
		if _, err := parse(connectOpt(5, 5, id, sock)...); err == nil || !strings.Contains(err.Error(), "must differ") {
			t.Errorf("FD equal to FD2: %v", err)
		}
	})

	t.Run("LongPathConnects", func(t *testing.T) {
		dir := t.TempDir()
		for range 4 {
			dir = filepath.Join(dir, strings.Repeat("d", 40))
		}
		must(t, os.MkdirAll(dir, 0o700))
		d := newGateDir(t, dir)
		l := d.listen(t, "s")
		if len(d.join("s")) <= 108 {
			t.Fatalf("the path is %d bytes, want more than the 108 of a socket address", len(d.join("s")))
		}
		r := startPass(t, runOpts{mode: modeFake}, gateOpt(d.id(t, "s"), d.join("s"))...)
		_, err := unix.Write(accept(t, l).fd, []byte{startwire.GateAdmit})
		must(t, err)
		if code := r.wait(); code != 0 {
			t.Fatalf("exit %d: %s", code, r.stderr)
		}
		a := r.agent()
		for _, n := range []int{5, 6} {
			if got, ok := fdByNumber(a, n); !ok || got.Mode&unix.S_IFMT != unix.S_IFSOCK {
				t.Errorf("descriptor %d is %+v, want the connection", n, got)
			}
		}
	})

	t.Run("MalformedRefused", func(t *testing.T) {
		const id, sock = "1:2", "/a/b/s"
		nums := func(n string) []string { return []string{optConnect, n, id, sock} }
		ident := func(i string) []string { return gateOpt(i, sock) }
		at := func(p string) []string { return gateOpt(id, p) }
		const (
			form    = "the form FD,FD2"
			first   = "the first descriptor is not a descriptor number"
			second  = "the second descriptor is not a descriptor number"
			idform  = "the form DEV:INO"
			device  = "the device is not"
			inode   = "the inode is not"
			badpath = "absolute and clean"
		)
		for _, c := range []struct {
			name string
			opts []string
			want string
		}{
			{"no value", []string{optConnect}, "needs three values"},
			{"one value", []string{optConnect, "5,6"}, "needs three values"},
			{"two values", []string{optConnect, "5,6", id}, "needs three values"},
			{"a value that is --", []string{optConnect, "5,6", optEnd, sock}, "needs three values"},
			{"fds: 5", nums("5"), form}, {"fds: 5,", nums("5,"), second}, {"fds: ,6", nums(",6"), first},
			{"fds: 5,6,7", nums("5,6,7"), form}, {"fds: 05,6", nums("05,6"), first}, {"fds: 2,6", nums("2,6"), first},
			{"fds: 5,1024", nums("5,1024"), second}, {"fds: x,6", nums("x,6"), first},
			{"id: 1", ident("1"), idform}, {"id: 1:", ident("1:"), inode}, {"id: :2", ident(":2"), device},
			{"id: 1:2:3", ident("1:2:3"), idform}, {"id: 01:2", ident("01:2"), device}, {"id: 1:02", ident("1:02"), inode},
			{"id: 1:0", ident("1:0"), inode}, {"id: -1:2", ident("-1:2"), device}, {"id: 1:2^64", ident("1:18446744073709551616"), inode},
			{"path: relative", at("a/b"), badpath}, {"path: /", at("/"), badpath}, {"path: /a/../b", at("/a/../b"), badpath},
			{"path: /a/b/", at("/a/b/"), badpath}, {"path: /a//b", at("/a//b"), badpath},
			{"path: 4096 bytes", at("/" + strings.Repeat("a", maxConnectPath)), badpath},
		} {
			t.Run(c.name, func(t *testing.T) {
				var ue *usageError
				if _, err := parsePassFDs(append(append([]string{}, c.opts...), "--", "/bin/true")); !errors.As(err, &ue) || !strings.Contains(err.Error(), c.want) {
					t.Errorf("parse: %v, want a usage error with %q", err, c.want)
				}
				r := refusedRun(t, exitSetup, c.want, "", c.opts...)
				if !strings.HasPrefix(r.stderr.String(), "ataniq-probe: usage: pass-fds: ") {
					t.Errorf("stderr %q", r.stderr)
				}
			})
		}
		// The edges that are accepted.
		for _, v := range []string{"0:5", "18446744073709551615:18446744073709551615"} {
			if a, err := parsePassFDs([]string{optConnect, "5,6", v, sock, "--", "/bin/true"}); err != nil || a.Connect == nil {
				t.Errorf("%s: %v", v, err)
			}
		}
	})
}
