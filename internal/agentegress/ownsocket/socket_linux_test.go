package ownsocket

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

const name = "s.sock"

func privateFolder(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "f")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func listen(t *testing.T, folder string) *Socket {
	t.Helper()
	s, err := Listen(folder, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestBothEndsKnowTheUser(t *testing.T) {
	folder := privateFolder(t)
	s := listen(t, folder)
	if info, err := os.Lstat(filepath.Join(folder, name)); err != nil || info.Mode() != os.ModeSocket|0o600 {
		t.Errorf("the socket: %v, %v", info, err)
	}
	c, err := Dial(t.Context(), folder, name)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p, err := s.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for side, conn := range map[string]net.Conn{"the listener's": c, "the client's": p} {
		if uid, err := PeerUID(conn); err != nil || int(uid) != os.Geteuid() {
			t.Errorf("%s user: %d, %v", side, uid, err)
		}
	}
}

func TestDialWithoutAListener(t *testing.T) {
	folder := privateFolder(t)
	if _, err := Dial(t.Context(), folder, name); !errors.Is(err, unix.ENOENT) {
		t.Errorf("no socket: %v", err)
	}
	if _, err := Dial(t.Context(), filepath.Join(folder, "none"), name); !errors.Is(err, unix.ENOENT) {
		t.Errorf("no folder: %v", err)
	}
	l, err := net.Listen("unix", filepath.Join(folder, name))
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(filepath.Join(folder, name), 0o600); err != nil {
		t.Fatal(err)
	}
	l.Close()
	if _, err := Dial(t.Context(), folder, name); !errors.Is(err, unix.ECONNREFUSED) {
		t.Errorf("a stale socket: %v", err)
	}
}

// TestUnsafePlacesAreRefused: neither side uses a folder or a socket that
// another user could have a hand in.
func TestUnsafePlacesAreRefused(t *testing.T) {
	good := privateFolder(t)
	listen(t, good)
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	above := filepath.Join(t.TempDir(), "above")
	if err := os.Symlink(filepath.Dir(good), above); err != nil {
		t.Fatal(err)
	}
	open := privateFolder(t)
	listen(t, open)
	if err := os.Chmod(open, 0o750); err != nil {
		t.Fatal(err)
	}
	for what, folder := range map[string]string{"a link": link, "a link above": filepath.Join(above, "f"), "an open folder": open} {
		if c, err := Dial(t.Context(), folder, name); err == nil {
			c.Close()
			t.Errorf("%s: connected", what)
		}
		if s, err := Listen(folder, name); err == nil || errors.Is(err, unix.EWOULDBLOCK) {
			t.Errorf("%s: listening: %v, %v", what, s, err)
		}
	}
	for what, change := range map[string]func(path string) error{
		"an open socket": func(p string) error { return os.Chmod(p, 0o660) },
		"a file":         func(p string) error { return errors.Join(os.Remove(p), os.WriteFile(p, nil, 0o600)) },
		"a linked socket": func(p string) error {
			return errors.Join(os.Remove(p), os.Symlink(filepath.Join(good, name), p))
		},
	} {
		folder := privateFolder(t)
		listen(t, folder)
		if err := change(filepath.Join(folder, name)); err != nil {
			t.Fatal(err)
		}
		if c, err := Dial(t.Context(), folder, name); err == nil {
			c.Close()
			t.Errorf("%s: connected", what)
		}
	}
}
