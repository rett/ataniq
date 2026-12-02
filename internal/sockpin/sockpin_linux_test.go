//go:build linux

package sockpin

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/sys/unix"
)

// pollMS bounds every wait of these tests: an accept or a read that may not
// come uses unix.Poll with this limit and fails the test on a timeout.
const pollMS = 3000

// openDir opens dir the way a caller opens a folder it has judged, and closes
// it when the test ends.
func openDir(t *testing.T, dir string) int {
	t.Helper()
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return fd
}

// bindAt binds a socket of the given type to name beneath the folder dirfd, the
// holder's way (/proc/self/fd/N/NAME), so no test depends on the length of
// TMPDIR. It returns the socket, which stays open until the test ends unless
// the test closes it.
func bindAt(t *testing.T, dirfd int, name string, typ int) int {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, typ|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "/proc/self/fd/" + strconv.Itoa(dirfd) + "/" + name}); err != nil {
		t.Fatal(err)
	}
	return fd
}

// listenAt binds and listens; the listener never blocks.
func listenAt(t *testing.T, dirfd int, name string, backlog int) int {
	t.Helper()
	fd := bindAt(t, dirfd, name, unix.SOCK_STREAM)
	if err := unix.Listen(fd, backlog); err != nil {
		t.Fatal(err)
	}
	return fd
}

// waitIn waits at most pollMS for fd to be readable and fails on a timeout.
func waitIn(t *testing.T, fd int) {
	t.Helper()
	for {
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, pollMS)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatal("timed out waiting for the socket")
		}
		return
	}
}

// accept takes one connection from the listener within the bound.
func accept(t *testing.T, l int) int {
	t.Helper()
	waitIn(t, l)
	c, _, err := unix.Accept4(l, unix.SOCK_CLOEXEC)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(c) })
	return c
}

// noAccept fails when the listener has a connection waiting.
func noAccept(t *testing.T, l int) {
	t.Helper()
	c, _, err := unix.Accept4(l, unix.SOCK_CLOEXEC)
	if err == nil {
		unix.Close(c)
		t.Fatal("the listener accepted a connection that must not have been made")
	}
	if err != unix.EAGAIN {
		t.Fatal(err)
	}
}

// oneByte sends b from one end and reads it at the other, within the bound.
func oneByte(t *testing.T, from, to int, b byte) {
	t.Helper()
	if _, err := unix.Write(from, []byte{b}); err != nil {
		t.Fatal(err)
	}
	waitIn(t, to)
	got := make([]byte, 1)
	if n, err := unix.Read(to, got); err != nil || n != 1 || got[0] != b {
		t.Fatalf("read %d byte(s) %v, err %v, want the byte %v", n, got, err, b)
	}
}

// stat is the device and inode of the entry, read by name without following a
// link, as the test's own reference.
func stat(t *testing.T, dirfd int, name string) ID {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		t.Fatal(err)
	}
	return ID{Dev: uint64(st.Dev), Ino: uint64(st.Ino)}
}

func openFDs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: error %v, want %v", what, err, want)
	}
}

func TestSockpin(t *testing.T) {
	t.Run("ConnectsToThePinnedInode", func(t *testing.T) {
		dirfd := openDir(t, t.TempDir())
		l := listenAt(t, dirfd, "s.sock", 4)
		p, err := Open(dirfd, "s.sock")
		if err != nil {
			t.Fatal(err)
		}
		if got, want := p.ID(), stat(t, dirfd, "s.sock"); got != want {
			t.Fatalf("ID %v, want %v", got, want)
		}
		c1, err := p.Connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(c1) })
		if fl, err := unix.FcntlInt(uintptr(c1), unix.F_GETFD, 0); err != nil || fl&unix.FD_CLOEXEC == 0 {
			t.Fatalf("F_GETFD %d, %v: not close-on-exec", fl, err)
		}
		if fl, err := unix.FcntlInt(uintptr(c1), unix.F_GETFL, 0); err != nil || fl&unix.O_NONBLOCK != 0 {
			t.Fatalf("F_GETFL %d, %v: not blocking", fl, err)
		}
		a1 := accept(t, l)
		oneByte(t, c1, a1, 'x')
		oneByte(t, a1, c1, 'y')
		c2, err := p.Connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(c2) })
		a2 := accept(t, l)
		oneByte(t, c2, a2, 'z')
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
		fd, err := p.Connect()
		wantErr(t, "Connect after Close", err, ErrClosed)
		if fd != -1 {
			t.Fatalf("Connect after Close returned descriptor %d", fd)
		}
		if err := p.Close(); err != nil {
			t.Fatalf("second Close: %v", err)
		}
	})

	t.Run("PathLongerThanAnAddressDials", func(t *testing.T) {
		// The dev layout's control socket path is 114 bytes; a pathname socket
		// address holds 107.
		const devLength, addressLimit = 114, 107
		dir := t.TempDir()
		for len(dir+"/ctl.sock") < devLength {
			dir = filepath.Join(dir, "launch-folder-part")
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		path := dir + "/ctl.sock"
		if len(path) <= addressLimit {
			t.Fatalf("the path is %d bytes, want more than %d", len(path), addressLimit)
		}
		dirfd := openDir(t, dir)
		l := listenAt(t, dirfd, "ctl.sock", 4)
		// The contrast: the full path does not fit an address.
		s, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(s)
		if err := unix.Connect(s, &unix.SockaddrUnix{Name: path}); err == nil {
			t.Fatalf("a connect to the %d-byte path succeeded", len(path))
		}
		p, err := Open(dirfd, "ctl.sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		c, err := p.Connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(c) })
		a := accept(t, l)
		oneByte(t, c, a, 'x')
	})

	t.Run("LinkAtTheEntryRefused", func(t *testing.T) {
		dir := t.TempDir()
		other := t.TempDir()
		dirfd := openDir(t, dir)
		otherfd := openDir(t, other)
		l := listenAt(t, dirfd, "real.sock", 4)
		lo := listenAt(t, otherfd, "real.sock", 4)
		for name, target := range map[string]string{
			"same.sock":     "real.sock",
			"other.sock":    filepath.Join(other, "real.sock"),
			"dangling.sock": "gone.sock",
		} {
			if err := unix.Symlinkat(target, dirfd, name); err != nil {
				t.Fatal(err)
			}
			p, err := Open(dirfd, name)
			wantErr(t, "Open of a link to "+target, err, ErrLink)
			if p != nil {
				t.Fatalf("a pin came with the refusal of %s", name)
			}
		}
		noAccept(t, l)
		noAccept(t, lo)
	})

	t.Run("NotASocketRefused", func(t *testing.T) {
		dir := t.TempDir()
		dirfd := openDir(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(dir, "folder"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := unix.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"file", "folder", "fifo"} {
			_, err := Open(dirfd, name)
			wantErr(t, "Open of "+name, err, ErrNotSocket)
		}
		_, err := Open(dirfd, "missing")
		wantErr(t, "Open of a missing entry", err, ErrNotExist)

		// A real socket named b below a folder a: no name with a slash reaches it.
		if err := os.Mkdir(filepath.Join(dir, "a"), 0o700); err != nil {
			t.Fatal(err)
		}
		afd := openDir(t, filepath.Join(dir, "a"))
		lb := listenAt(t, afd, "b", 4)
		for _, name := range []string{"", ".", "..", "a/b", "a\x00b"} {
			p, err := Open(dirfd, name)
			wantErr(t, "Open of the name "+strconv.Quote(name), err, ErrName)
			if p != nil {
				t.Fatalf("a pin came with the refusal of %q", name)
			}
		}
		noAccept(t, lb)

		// A datagram socket entry is a socket, so it pins; a stream connect fails.
		bindAt(t, dirfd, "dgram.sock", unix.SOCK_DGRAM)
		p, err := Open(dirfd, "dgram.sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		if fd, err := p.Connect(); err == nil || fd != -1 {
			t.Fatalf("Connect to a datagram entry gave %d, %v", fd, err)
		}

		// A socket entry whose listener was closed pins; nothing listens.
		lc := listenAt(t, dirfd, "dead.sock", 4)
		unix.Close(lc)
		d, err := Open(dirfd, "dead.sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.Close() })
		fd, err := d.Connect()
		wantErr(t, "Connect to a closed listener", err, ErrRefused)
		if fd != -1 {
			t.Fatalf("Connect returned descriptor %d with its error", fd)
		}
	})

	t.Run("ReplacedEntryIsAnotherInode", func(t *testing.T) {
		dirfd := openDir(t, t.TempDir())
		a := listenAt(t, dirfd, "s.sock", 4)
		old, err := Open(dirfd, "s.sock")
		if err != nil {
			t.Fatal(err)
		}
		// The old pin stays open to the end, so the two inode numbers cannot be equal.
		t.Cleanup(func() { old.Close() })
		if err := unix.Unlinkat(dirfd, "s.sock", 0); err != nil {
			t.Fatal(err)
		}
		b := listenAt(t, dirfd, "s.sock", 4)
		c, err := old.Connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(c) })
		oneByte(t, c, accept(t, a), 'x')
		noAccept(t, b)
		fresh, err := Open(dirfd, "s.sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { fresh.Close() })
		if fresh.ID() == old.ID() {
			t.Fatalf("the replaced entry has the old ID %v", old.ID())
		}
		q, err := OpenExpect(dirfd, "s.sock", old.ID())
		wantErr(t, "OpenExpect with the old ID", err, ErrOtherInode)
		if q != nil {
			t.Fatal("a pin came with the refusal")
		}
	})

	t.Run("WrongInodeRefused", func(t *testing.T) {
		dirfd := openDir(t, t.TempDir())
		l := listenAt(t, dirfd, "s.sock", 4)
		id := stat(t, dirfd, "s.sock")
		p, err := OpenExpect(dirfd, "s.sock", id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		c, err := p.Connect()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(c) })
		accept(t, l)
		for what, want := range map[string]ID{
			"inode off by one":  {Dev: id.Dev, Ino: id.Ino + 1},
			"device off by one": {Dev: id.Dev + 1, Ino: id.Ino},
		} {
			q, err := OpenExpect(dirfd, "s.sock", want)
			wantErr(t, what, err, ErrOtherInode)
			if q != nil {
				t.Fatalf("%s: a pin came with the refusal", what)
			}
		}
		noAccept(t, l)
	})

	t.Run("ImportsAreTheTwo", checkImports)

	t.Run("FullBacklogIsBusyAtOnce", func(t *testing.T) {
		dirfd := openDir(t, t.TempDir())
		listenAt(t, dirfd, "s.sock", 0) // never accepts
		p, err := Open(dirfd, "s.sock")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Close() })
		busy := false
		for i := 0; i < 8 && !busy; i++ {
			c, err := p.Connect()
			if err == nil {
				unix.Close(c)
				continue
			}
			wantErr(t, "Connect "+strconv.Itoa(i), err, ErrBusy)
			if c != -1 {
				t.Fatalf("Connect returned descriptor %d with its error", c)
			}
			busy = true
		}
		if !busy {
			t.Fatal("eight connects to a full queue never gave ErrBusy")
		}
	})

	t.Run("NoDescriptorLeft", func(t *testing.T) {
		dir := t.TempDir()
		dirfd := openDir(t, dir)
		if err := os.WriteFile(filepath.Join(dir, "file"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := unix.Symlinkat("good.sock", dirfd, "link.sock"); err != nil {
			t.Fatal(err)
		}
		listenAt(t, dirfd, "good.sock", 8)
		unix.Close(listenAt(t, dirfd, "dead.sock", 4))
		listenAt(t, dirfd, "full.sock", 0)
		// Fill the full listener's queue before the count, with a held connection.
		fp, err := Open(dirfd, "full.sock")
		if err != nil {
			t.Fatal(err)
		}
		held, err := fp.Connect()
		if err != nil {
			t.Fatal(err)
		}
		fp.Close()

		before := openFDs(t)
		for _, name := range []string{"", "a/b"} {
			_, err := Open(dirfd, name)
			wantErr(t, "ErrName", err, ErrName)
		}
		_, err = Open(dirfd, "missing")
		wantErr(t, "ErrNotExist", err, ErrNotExist)
		_, err = Open(dirfd, "link.sock")
		wantErr(t, "ErrLink", err, ErrLink)
		_, err = Open(dirfd, "file")
		wantErr(t, "ErrNotSocket", err, ErrNotSocket)
		good, err := Open(dirfd, "good.sock")
		if err != nil {
			t.Fatal(err)
		}
		_, err = OpenExpect(dirfd, "good.sock", ID{Dev: good.ID().Dev, Ino: good.ID().Ino + 1})
		wantErr(t, "ErrOtherInode", err, ErrOtherInode)
		dp, err := Open(dirfd, "dead.sock")
		if err != nil {
			t.Fatal(err)
		}
		_, err = dp.Connect()
		wantErr(t, "ErrRefused", err, ErrRefused)
		dp.Close()
		bp, err := Open(dirfd, "full.sock")
		if err != nil {
			t.Fatal(err)
		}
		_, err = bp.Connect()
		wantErr(t, "ErrBusy", err, ErrBusy)
		bp.Close()
		c, err := good.Connect()
		if err != nil {
			t.Fatal(err)
		}
		unix.Close(c)
		good.Close()
		if after := openFDs(t); after != before {
			t.Fatalf("%d descriptors open after the refusals, %d before", after, before)
		}
		unix.Close(held)
	})
}
