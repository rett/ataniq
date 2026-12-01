package hookport

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// privateFolder is an empty folder of the test's own, mode 0700.
func privateFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// onBind sets afterBind for one case and counts its calls.
func onBind(t *testing.T, fn func(d int, name string)) *int {
	t.Helper()
	calls := new(int)
	afterBind = func(d int, name string) {
		*calls++
		if fn != nil {
			fn(d, name)
		}
	}
	t.Cleanup(func() { afterBind = nil })
	return calls
}

// staleSocket leaves a bound socket entry named name in the folder of d, with
// no listener behind it.
func staleSocket(t *testing.T, d int, name string) {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		t.Fatal(err)
	}
}

// foreignListener binds and listens on name in the folder of d, as another
// party would, and returns its descriptor.
func foreignListener(t *testing.T, d int, name string) int {
	t.Helper()
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: procPath(d, name)}); err != nil {
		t.Fatal(err)
	}
	if err := unix.Listen(fd, 4); err != nil {
		t.Fatal(err)
	}
	return fd
}

// folderFD opens dir for a case that works in it by descriptor.
func folderFD(t *testing.T, dir string) int {
	t.Helper()
	d, err := unix.Open(dir, unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { unix.Close(d) })
	return d
}

// swapAside moves the bound entry aside and binds a listener of the test's own
// in its place.
func swapAside(t *testing.T) func(d int, name string) {
	return func(d int, name string) {
		if err := unix.Renameat(d, name, d, name+".aside"); err != nil {
			t.Fatal(err)
		}
		foreignListener(t, d, name)
	}
}

func sameIno(t *testing.T, path string, want uint64) bool {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Ino) == want
}

func inoOf(t *testing.T, path string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	return uint64(st.Ino)
}

func TestHookWire(t *testing.T) {
	t.Run("ListenFolderMustBeEmpty", func(t *testing.T) {
		for _, kind := range []string{"file", "folder", "link", "stale socket", "port file", "port folder"} {
			t.Run(kind, func(t *testing.T) {
				dir := privateFolder(t)
				var err error
				switch kind {
				case "file":
					err = os.WriteFile(filepath.Join(dir, "x"), []byte("mine"), 0o600)
				case "folder":
					err = os.Mkdir(filepath.Join(dir, "x"), 0o700)
				case "link":
					err = os.Symlink("/nonexistent", filepath.Join(dir, "x"))
				case "stale socket":
					staleSocket(t, folderFD(t, dir), "port")
				case "port file":
					err = os.WriteFile(filepath.Join(dir, "port"), []byte("mine"), 0o600)
				case "port folder":
					err = os.Mkdir(filepath.Join(dir, "port"), 0o700)
				}
				if err != nil {
					t.Fatal(err)
				}
				before := entries(t, dir)
				calls := onBind(t, nil)
				if l, err := Listen(dir); err == nil {
					l.Close()
					t.Fatal("Listen accepted a folder holding an entry")
				}
				if *calls != 0 {
					t.Fatal("Listen bound in a folder that was not empty")
				}
				if got := entries(t, dir); !slices.Equal(got, before) {
					t.Fatalf("the folder changed: %v, was %v", got, before)
				}
			})
		}
	})

	t.Run("ListenFolderHoldsOnlyTheSocket", func(t *testing.T) {
		dir := privateFolder(t)
		l, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := entries(t, dir); !slices.Equal(got, []string{"port"}) {
			t.Fatal(got)
		}
		l.Close()
		if err := os.Remove(filepath.Join(dir, "port")); err != nil {
			t.Fatal(err)
		}

		calls := onBind(t, func(d int, _ string) {
			fd, err := unix.Openat(d, "extra", unix.O_CREAT|unix.O_EXCL|unix.O_WRONLY|unix.O_CLOEXEC, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			unix.Close(fd)
		})
		if l, err := Listen(dir); err == nil {
			l.Close()
			t.Fatal("Listen accepted a folder that gained an entry")
		} else if !strings.Contains(err.Error(), "left") {
			t.Fatalf("the error does not say the other entry is left: %v", err)
		}
		if *calls != 1 {
			t.Fatal("afterBind ran", *calls, "times")
		}
		// The holder's own socket is gone, the added entry is left.
		if got := entries(t, dir); !slices.Equal(got, []string{"extra"}) {
			t.Fatal(got)
		}
	})

	t.Run("ListenSwappedSocketRefused", func(t *testing.T) {
		dir := privateFolder(t)
		var foreignIno uint64
		onBind(t, func(d int, name string) {
			swapAside(t)(d, name)
			foreignIno = inoOf(t, filepath.Join(dir, name))
		})
		l, err := Listen(dir)
		if err == nil {
			l.Close()
			t.Fatal("Listen accepted a swapped socket")
		}
		if !strings.Contains(err.Error(), "not proven") {
			t.Fatalf("the error does not say the entry is left: %v", err)
		}
		// The foreign entry is where it was, and still the same entry.
		if !sameIno(t, filepath.Join(dir, "port"), foreignIno) {
			t.Fatal("the foreign entry at port was replaced or removed")
		}
	})

	t.Run("ListenProbeNotQueued", func(t *testing.T) {
		dir := privateFolder(t)
		l, err := Listen(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		if err := l.(*net.UnixListener).SetDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		c, err := l.Accept()
		if err == nil {
			c.Close()
			t.Fatal("the identity probe was left queued")
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
		// The listener still serves a real connection.
		client := dial(t, dir, "port")
		defer client.Close()
		l.(*net.UnixListener).SetDeadline(time.Now().Add(time.Second))
		a, err := l.Accept()
		if err != nil {
			t.Fatal(err)
		}
		a.Close()
	})

	t.Run("ManagedSwappedSocketRefused", func(t *testing.T) {
		launcherIsMe(t)
		m := managedFixture()
		_, folder := hookFolder(t, m)
		var foreignIno uint64
		onBind(t, func(d int, name string) {
			swapAside(t)(d, name)
			foreignIno = inoOf(t, filepath.Join(folder, name))
		})
		if l, err := ListenManaged(folder, HookSocket, m); err == nil {
			l.Close()
			t.Fatal("ListenManaged accepted a swapped socket")
		}
		if !sameIno(t, filepath.Join(folder, HookSocket), foreignIno) {
			t.Fatal("the foreign entry was replaced or removed")
		}
	})
}
