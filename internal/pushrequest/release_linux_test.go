package pushrequest

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestReleaseWithACopy: a lock is free after release even while a copy of the
// open file lives on, as in a child that has not started its program yet.
func TestReleaseWithACopy(t *testing.T) {
	path := t.TempDir() + "/lock"
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := flock(fd); err != nil {
		t.Fatal(err)
	}
	child, err := unix.FcntlInt(uintptr(fd), unix.F_DUPFD_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(child)
	release(fd)
	free, err := lockFile(path)
	if err != nil {
		t.Fatalf("the lock after release: %v", err)
	}
	free()
}
