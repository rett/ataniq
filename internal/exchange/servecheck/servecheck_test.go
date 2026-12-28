//go:build linux

package servecheck

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The refusals of the socket test and of the network check are held by the
// tests of the packages that serve a connection.

func TestOwns(t *testing.T) {
	dir := t.TempDir()
	file, link := filepath.Join(dir, "file"), filepath.Join(dir, "link")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	euid := os.Geteuid()
	if euid != 0 && !Owns(euid, dir) {
		t.Error("the owner of the folder was refused")
	}
	for name, got := range map[string]bool{
		"root": Owns(0, dir), "no account": Owns(-1, dir), "another account": Owns(euid+1, dir),
		"a file": Owns(euid, file), "a link": Owns(euid, link), "nothing": Owns(euid, dir+"/none"),
	} {
		if got {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestHoldsExactly(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"b", "a"} {
		if err := os.Mkdir(filepath.Join(dir, n), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if !HoldsExactly(dir, []string{"a", "b"}) {
		t.Error("exactly the entries were refused")
	}
	for _, names := range [][]string{{"a"}, {"a", "b", "c"}, {"a", "c"}, nil} {
		if HoldsExactly(dir, names) {
			t.Errorf("%q was accepted", names)
		}
	}
}

// TestReaderDeadline: the reader ends at its deadline on a descriptor in
// blocking mode, and gives the bytes and the end that came before it.
func TestReaderDeadline(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, cli := os.NewFile(uintptr(fds[0]), "srv"), os.NewFile(uintptr(fds[1]), "cli")
	defer srv.Close()
	defer cli.Close()
	cli.Write([]byte("ab"))
	r := NewReader(srv, time.Now().Add(200*time.Millisecond))
	buf := make([]byte, 1)
	for _, want := range "ab" {
		if n, err := r.Read(buf); n != 1 || err != nil || buf[0] != byte(want) {
			t.Fatalf("Read = %d, %v, %q", n, err, buf)
		}
	}
	start := time.Now()
	if _, err := r.Read(buf); !errors.Is(err, ErrTimeout) || time.Since(start) > 5*time.Second {
		t.Errorf("silence: %v after %v", err, time.Since(start))
	}
	cli.Write([]byte("c"))
	if _, err := r.Read(buf); !errors.Is(err, ErrTimeout) {
		t.Errorf("a byte after the deadline: %v", err)
	}
	r = NewReader(srv, time.Now().Add(5*time.Second))
	if _, err := r.Read(buf); err != nil {
		t.Fatal(err)
	}
	cli.Close()
	if _, err := r.Read(buf); err != io.EOF {
		t.Errorf("the end: %v", err)
	}
}
