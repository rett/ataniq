package sandboxfilter

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

func init() {
	childModes["landlock-files"] = landlockFilesChild
	childModes["landlock-abi"] = landlockABIChild
	n4Case("LandlockNoFiles", func(t *testing.T) {
		got := runChild(t, "landlock-files")
		want := map[string]string{
			"before-open-cwd": "ok", "before-open-root": "ok", "before-create": "ok", "before-mkdir": "ok", "before-open-under-dirfd": "ok",
			"after-open-cwd": "EACCES", "after-open-root": "EACCES", "after-open-file": "EACCES", "after-create": "EACCES",
			"after-mkdir": "EACCES", "after-unlink": "EACCES", "after-open-under-dirfd": "EACCES", "after-execve": "EACCES",
			"after-old-thread-open": "EACCES", "after-new-thread-open": "EACCES", "new-os-threads": "ok", "after-pipe-in-hand": "ok",
		}
		compare(t, got, want)
	})
	n4Case("LandlockRealKernelBelowRequiredABIFailsClosed", func(t *testing.T) {
		got := runChild(t, "landlock-abi")
		compare(t, got, map[string]string{"restrict": "below-abi", "after-open-cwd": "ok", "after-create": "ok"})
	})
}

// fdcwd is AT_FDCWD as a raw syscall argument.
var fdcwd = ^uintptr(99)

func openat(dirfd int, path string, flags int) unix.Errno {
	p, _ := unix.BytePtrFromString(path)
	fd, _, e := unix.RawSyscall6(unix.SYS_OPENAT, uintptr(dirfd), uintptr(unsafe.Pointer(p)), uintptr(flags), 0o600, 0, 0)
	if e == 0 {
		unix.Close(int(fd))
	}
	return e
}

func landlockChildError(err error) {
	if errors.Is(err, ErrLandlockMissing) || errors.Is(err, unix.ENOSYS) {
		fmt.Printf("UNAVAILABLE landlock: %s\n", err)
		os.Exit(77)
	}
	childError("restrict", err, false)
}

func landlockFilesChild() {
	runtime.LockOSThread()
	dir, err := os.Getwd()
	if err != nil {
		childError("getwd", err, false)
	}
	file := filepath.Join(dir, "existing")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		childError("fixture", err, false)
	}
	dirfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		childError("dirfd", err, false)
	}
	var pipe [2]int
	if err := unix.Pipe2(pipe[:], unix.O_CLOEXEC); err != nil {
		childError("pipe", err, false)
	}
	// A thread started before the restriction must be covered, and so must
	// one the runtime starts after it.
	oldReq := make(chan chan unix.Errno)
	ready := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		close(ready)
		for reply := range oldReq {
			reply <- openat(unix.AT_FDCWD, file, unix.O_RDONLY)
		}
	}()
	<-ready
	known := taskIDs()

	report("before-open-cwd", openat(unix.AT_FDCWD, dir, unix.O_RDONLY|unix.O_DIRECTORY))
	report("before-open-root", openat(unix.AT_FDCWD, "/", unix.O_RDONLY|unix.O_DIRECTORY))
	report("before-create", openat(unix.AT_FDCWD, filepath.Join(dir, "created"), unix.O_WRONLY|unix.O_CREAT))
	report("before-mkdir", raw(unix.SYS_MKDIRAT, fdcwd, uintptr(unsafe.Pointer(cstr(filepath.Join(dir, "d")))), 0o700))
	report("before-open-under-dirfd", openat(dirfd, "existing", unix.O_RDONLY))

	if _, err := RestrictFiles(1); err != nil {
		landlockChildError(err)
	}

	report("after-open-cwd", openat(unix.AT_FDCWD, dir, unix.O_RDONLY|unix.O_DIRECTORY))
	report("after-open-root", openat(unix.AT_FDCWD, "/", unix.O_RDONLY|unix.O_DIRECTORY))
	report("after-open-file", openat(unix.AT_FDCWD, file, unix.O_RDONLY))
	report("after-create", openat(unix.AT_FDCWD, filepath.Join(dir, "created2"), unix.O_WRONLY|unix.O_CREAT))
	report("after-mkdir", raw(unix.SYS_MKDIRAT, fdcwd, uintptr(unsafe.Pointer(cstr(filepath.Join(dir, "d2")))), 0o700))
	report("after-unlink", raw(unix.SYS_UNLINKAT, fdcwd, uintptr(unsafe.Pointer(cstr(file))), 0))
	report("after-open-under-dirfd", openat(dirfd, "existing", unix.O_RDONLY))
	report("after-execve", raw(unix.SYS_EXECVE, uintptr(unsafe.Pointer(cstr("/bin/true"))), uintptr(unsafe.Pointer(&[]*byte{cstr("true"), nil}[0])), 0))
	reply := make(chan unix.Errno)
	oldReq <- reply
	report("after-old-thread-open", <-reply)
	// Threads the runtime starts later inherit the domain. Locked goroutines
	// that are alive together each need their own OS thread, more of them
	// than there are threads, so the runtime has to start new ones; the
	// threads that did not exist before the restriction are counted by ID.
	const workers = 24
	type opened struct {
		tid int
		err unix.Errno
	}
	results := make(chan opened)
	release := make(chan struct{})
	for i := 0; i < workers; i++ {
		go func() {
			runtime.LockOSThread()
			results <- opened{unix.Gettid(), openat(unix.AT_FDCWD, file, unix.O_RDONLY)}
			<-release // keep the thread: the next worker needs another one
		}()
	}
	result, started := unix.EACCES, 0 // the first answer that is not EACCES, else EACCES
	for i := 0; i < workers; i++ {
		r := <-results
		if r.err != unix.EACCES && result == unix.EACCES {
			result = r.err
		}
		if !known[r.tid] {
			started++
		}
	}
	close(release)
	report("after-new-thread-open", result)
	if started == 0 {
		childError("new threads", errors.New("no thread was started after the restriction"), false)
	}
	fmt.Println("new-os-threads ok")
	// What was open stays usable.
	n, err := unix.Write(pipe[1], []byte("x"))
	var b [1]byte
	m, err2 := unix.Read(pipe[0], b[:])
	if err != nil || err2 != nil || n != 1 || m != 1 {
		childError("pipe after restriction", errors.Join(err, err2), false)
	}
	report("after-pipe-in-hand", 0)
}

// taskIDs are the IDs of this process's threads now.
func taskIDs() map[int]bool {
	ents, err := os.ReadDir("/proc/self/task")
	if err != nil {
		childError("tasks", err, false)
	}
	ids := map[int]bool{}
	for _, e := range ents {
		var id int
		if _, err := fmt.Sscan(e.Name(), &id); err == nil {
			ids[id] = true
		}
	}
	return ids
}

func cstr(s string) *byte {
	p, _ := unix.BytePtrFromString(s)
	return p
}

// A kernel below the required ABI must leave the process unrestricted and say so.
func landlockABIChild() {
	dir, _ := os.Getwd()
	_, err := RestrictFiles(1 << 20)
	switch {
	case errors.Is(err, ErrLandlockABI):
		fmt.Println("restrict below-abi")
	case errors.Is(err, ErrLandlockMissing):
		fmt.Println("restrict below-abi") // no Landlock is also a refusal
	default:
		childError("restrict", fmt.Errorf("unexpected: %v", err), false)
	}
	report("after-open-cwd", openat(unix.AT_FDCWD, dir, unix.O_RDONLY|unix.O_DIRECTORY))
	report("after-create", openat(unix.AT_FDCWD, filepath.Join(dir, "created"), unix.O_WRONLY|unix.O_CREAT))
}
