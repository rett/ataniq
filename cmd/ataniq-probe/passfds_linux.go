//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/safefile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/sockpin"
)

// passDeps is what the pass-through mode needs from the world.
type passDeps struct {
	exec        execFunc
	environ     func() []string
	closeAbove2 func(keep []int) error
	// admitWait is how long --connect waits for the holder's admission byte.
	admitWait time.Duration
}

func hostPassDeps() passDeps {
	return passDeps{exec: unix.Exec, environ: os.Environ, closeAbove2: hostCloseOnExecAbove2, admitWait: 10 * time.Second}
}

// runPassFDs is the pass-through mode. It walks to each bind source by
// handle (see walkSources), opens each file and checks its type, places every
// descriptor at exactly its number without close-on-exec, makes every other
// descriptor above 2 close-on-exec (so the execve closes it) and executes the
// command with the environment as Go reads it (os.Environ). A bind source that
// its walk refuses is exit 96 with one line; any other error is exit 98 with
// one line; and in both cases nothing is executed. The walks come first: they
// open with O_PATH, which touches nothing, so a refused source ends the step
// before the report channel has been opened for writing. The gate connection
// (--connect, see connectGate) is made after every walk and file, so a refused
// source or file ends the step before any connection exists.
func runPassFDs(args []string, stderr io.Writer, d passDeps) int {
	a, err := parsePassFDs(args)
	if err != nil {
		return fail(stderr, exitSetup, "usage: pass-fds: %v", err)
	}
	// Before anything is opened or moved: see runtimeOwned.
	for _, fd := range a.targets() {
		if runtimeOwned(fd) {
			return fail(stderr, exitSetup, "pass-fds: descriptor %d is one of the Go runtime's own (a standard stream was non-blocking when the program started); choose another number", fd)
		}
	}
	placed, err := walkSources(a.Walks)
	if err != nil {
		code := exitSetup
		var refused *walkError
		if errors.As(err, &refused) {
			code = exitWalk
		}
		return fail(stderr, code, "pass-fds: %v", err)
	}
	files, err := openFiles(a.Files)
	if err != nil {
		for _, p := range placed {
			unix.Close(p.fd)
		}
		return fail(stderr, exitSetup, "pass-fds: %v", err)
	}
	placed = append(placed, files...)
	if a.Connect != nil {
		gate, err := connectGate(*a.Connect, d.admitWait)
		if err != nil {
			for _, p := range placed {
				unix.Close(p.fd)
			}
			return fail(stderr, exitSetup, "pass-fds: %v", err)
		}
		placed = append(placed, gate...)
	}
	if err := placeFiles(placed); err != nil {
		return fail(stderr, exitSetup, "pass-fds: %v", err)
	}
	keep := make([]int, len(placed))
	for i, f := range placed {
		keep[i] = f.target
	}
	return execProgram("command", a.Command, d.environ(), stderr, d.exec, func() error { return d.closeAbove2(keep) })
}

// connectGate makes the gate connection of --connect: it opens the folder of
// the socket without following a link (safefile.OpenRootNoLinks, as a walk's
// root is), pins the entry beneath it without following a link and requires a
// socket with exactly the device and inode on the command line
// (sockpin.OpenExpect, compared on the pinned descriptor), and connects through
// the pin, never by name. The folder and the pin are closed before it returns.
//
// It then waits up to wait for the holder's one admission byte
// (startwire.GateAdmit) and reads that byte and nothing more: what follows
// belongs to the program that is executed. End of file, a read error, another
// byte and the deadline are each a refusal and close the connection; the error
// is one line that holds no byte the peer sent. On success it returns two
// descriptors on the connection, close-on-exec, for placeFiles to put at FD
// and at FD2.
func connectGate(c fdConnect, wait time.Duration) ([]openedFile, error) {
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%s %d,%d: %s (path %s)", optConnect, c.FD, c.FD2, fmt.Sprintf(format, args...), quoteN(c.Path, maxWalkPath))
	}
	conn, err := dialPinned(c)
	if err != nil {
		return nil, refuse("%s", pinReason(err))
	}
	if reason := waitAdmit(conn, wait); reason != "" {
		unix.Close(conn)
		return nil, refuse("%s", reason)
	}
	again, err := unix.FcntlInt(uintptr(conn), unix.F_DUPFD_CLOEXEC, minFD)
	if err != nil {
		unix.Close(conn)
		return nil, refuse("cannot duplicate the connection: %v", errno(err))
	}
	desc := fmt.Sprintf("%s %d,%d", optConnect, c.FD, c.FD2)
	return []openedFile{{fd: conn, target: c.FD, desc: desc}, {fd: again, target: c.FD2, desc: desc}}, nil
}

// stepError is a failure of a step of dialPinned, named by the step.
type stepError struct {
	step string
	err  error
}

// folderStep names the steps that open the folder of the socket.
const folderStep = "open the folder"

func (e stepError) Error() string { return e.step + ": " + e.err.Error() }
func (e stepError) Unwrap() error { return e.err }

// dialPinned opens the folder of the socket, pins the entry and connects
// through the pin. Every descriptor but the returned connection is closed.
func dialPinned(c fdConnect) (int, error) {
	root, err := safefile.OpenRootNoLinks(path.Dir(c.Path))
	if err != nil {
		return -1, stepError{folderStep, err}
	}
	defer root.Close()
	dir, err := root.OpenDirHandle(".")
	if err != nil {
		return -1, stepError{folderStep, err}
	}
	defer dir.Close()
	dirfd, err := dir.Fd()
	if err != nil {
		return -1, stepError{folderStep, err}
	}
	pin, err := sockpin.OpenExpect(dirfd, path.Base(c.Path), sockpin.ID{Dev: c.Dev, Ino: c.Ino})
	if err != nil {
		return -1, stepError{"pin the entry", err}
	}
	defer pin.Close()
	conn, err := pin.Connect()
	if err != nil {
		return -1, stepError{"connect", err}
	}
	return conn, nil
}

// pinReason says why the connection was not made, in the closed set of words
// of the command's line.
func pinReason(err error) string {
	var st stepError
	if errors.As(err, &st) && st.step == folderStep {
		return "the folder of the socket " + rootReason(st.err)
	}
	for _, r := range []struct {
		err  error
		text string
	}{
		{sockpin.ErrNotExist, "there is no entry at the path"},
		{sockpin.ErrLink, "the entry is a symbolic link (not followed)"},
		{sockpin.ErrNotSocket, "the entry is not a socket"},
		{sockpin.ErrOtherInode, "the entry is not the socket named by DEV:INO"},
		{sockpin.ErrRefused, "nothing listens on the socket"},
		{sockpin.ErrBusy, "the listener's queue is full"},
	} {
		if errors.Is(err, r.err) {
			return r.text
		}
	}
	if errors.As(err, &st) {
		return fmt.Sprintf("cannot %s: %v", st.step, errno(st.err))
	}
	return fmt.Sprintf("cannot connect: %v", errno(err))
}

// waitAdmit waits up to wait for one byte on the connection with poll(2), then
// reads exactly one byte with read(2). It returns "" when that byte is
// startwire.GateAdmit, and else the reason it is not. It reads no byte beyond
// the first, and it never shows the byte it read.
func waitAdmit(fd int, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Sprintf("no admission byte within %s", words(wait))
		}
		ms := min((left+time.Millisecond-1)/time.Millisecond, math.MaxInt32)
		n, err := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, int(ms))
		if err != nil && err != unix.EINTR {
			return fmt.Sprintf("cannot wait for the admission byte: %v", errno(err))
		}
		if n > 0 {
			break
		}
	}
	var b [1]byte
	for {
		n, err := unix.Read(fd, b[:])
		if err == unix.EINTR {
			continue
		}
		switch {
		case err != nil:
			return fmt.Sprintf("cannot read the admission byte: %v", errno(err))
		case n == 0:
			return "the holder closed the connection before its admission byte"
		case b[0] != startwire.GateAdmit:
			return "the admission byte is not the one expected"
		}
		return ""
	}
}

// words says a wait in whole seconds when it is one.
func words(d time.Duration) string {
	if d%time.Second == 0 {
		return fmt.Sprintf("%d seconds", d/time.Second)
	}
	return d.String()
}

// openedFile is a file, or the source a walk reached, opened at fd that is to
// be placed at target.
type openedFile struct {
	fd, target int
	desc       string
}

// openFiles opens the files, in order, all close-on-exec, and checks what each
// is. A --read file is opened read-only, without following a link at the last
// component, without blocking (a FIFO would otherwise block the open) and
// without becoming a controlling terminal; it must be a regular file; the
// non-blocking flag is cleared afterwards. A --write file is opened
// write-only, without creating or truncating it, appending, without following
// a link and without becoming a controlling terminal; it must be a regular
// file or a FIFO. Both are opened non-blocking, and the flag is cleared
// afterwards. A write-only open of a FIFO that no process has open for reading
// is refused at once (ENXIO) and does not wait: the holder opens its end
// first. On an error every file opened so far is closed.
func openFiles(files []fdFile) ([]openedFile, error) {
	var out []openedFile
	for _, f := range files {
		o, err := openOne(f)
		if err != nil {
			for _, p := range out {
				unix.Close(p.fd)
			}
			return nil, err
		}
		out = append(out, o)
	}
	return out, nil
}

func openOne(f fdFile) (openedFile, error) {
	opt, flags := optRead, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY|unix.O_NONBLOCK
	if f.Write {
		// Non-blocking, so that a FIFO without a reader is refused (ENXIO) and
		// does not hold the launch; the flag is cleared below, as for --read.
		opt, flags = optWrite, unix.O_WRONLY|unix.O_APPEND|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NOCTTY|unix.O_NONBLOCK
		// Look before opening: opening a device or a socket for writing is
		// not a check. The type of the opened file is checked again below.
		var st unix.Stat_t
		if err := unix.Lstat(f.Path, &st); err != nil {
			return openedFile{}, fmt.Errorf("%s %d=%s: %w", opt, f.FD, quote(f.Path), describeOpenError(err))
		}
		if err := writeType(st.Mode); err != nil {
			return openedFile{}, fmt.Errorf("%s %d=%s: %v", opt, f.FD, quote(f.Path), err)
		}
	}
	fd, err := openRetry(f.Path, flags)
	if err != nil {
		return openedFile{}, fmt.Errorf("%s %d=%s: %w", opt, f.FD, quote(f.Path), describeOpenError(err))
	}
	o := openedFile{fd: fd, target: f.FD, desc: fmt.Sprintf("%s %d=%s", opt, f.FD, quote(f.Path))}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return openedFile{}, fmt.Errorf("%s: %w", o.desc, err)
	}
	if f.Write {
		err = writeType(st.Mode)
	} else if st.Mode&unix.S_IFMT != unix.S_IFREG {
		err = errors.New("it is not a regular file")
	}
	if err != nil {
		unix.Close(fd)
		return openedFile{}, fmt.Errorf("%s: %v", o.desc, err)
	}
	fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err == nil {
		_, err = unix.FcntlInt(uintptr(fd), unix.F_SETFL, fl&^unix.O_NONBLOCK)
	}
	if err != nil {
		unix.Close(fd)
		return openedFile{}, fmt.Errorf("%s: cannot clear O_NONBLOCK: %w", o.desc, err)
	}
	return o, nil
}

// writeType says a --write target may be a regular file or a FIFO.
func writeType(mode uint32) error {
	switch mode & unix.S_IFMT {
	case unix.S_IFREG, unix.S_IFIFO:
		return nil
	}
	return errors.New("it is neither a regular file nor a FIFO")
}

// describeOpenError names two refusals that read as a mystery in a log: a link
// (with O_NOFOLLOW the kernel says ELOOP) and a FIFO that no process has open
// for reading (a non-blocking write-only open says ENXIO).
func describeOpenError(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP):
		return errors.New("it is a symbolic link (not followed)")
	case errors.Is(err, unix.ENXIO):
		return errors.New("no process has it open for reading (the holder opens its end first)")
	}
	return err
}

// placeFiles puts each opened file at exactly its target number, without
// close-on-exec. An opened file that sits at the target of another is first
// moved to a number above every target (a number nothing else can want), so
// that no placement overwrites a file that is still to be placed; a file that
// is already at its target only loses close-on-exec. An inherited descriptor
// at a target is replaced. Every moved or duplicated number is closed.
func placeFiles(files []openedFile) error {
	targets := map[int]bool{}
	highest := 0
	for _, f := range files {
		targets[f.target] = true
		highest = max(highest, f.target)
	}
	for i := range files {
		f := &files[i]
		if f.fd == f.target || !targets[f.fd] {
			continue
		}
		moved, err := unix.FcntlInt(uintptr(f.fd), unix.F_DUPFD_CLOEXEC, highest+1)
		if err != nil {
			return fmt.Errorf("cannot move descriptor %d out of the way: %w", f.fd, err)
		}
		unix.Close(f.fd)
		f.fd = moved
	}
	for _, f := range files {
		if f.fd == f.target {
			if _, err := unix.FcntlInt(uintptr(f.fd), unix.F_SETFD, 0); err != nil {
				return fmt.Errorf("%s: cannot clear close-on-exec on descriptor %d: %w", f.desc, f.target, err)
			}
			continue
		}
		if err := unix.Dup3(f.fd, f.target, 0); err != nil {
			return fmt.Errorf("%s: cannot place it at descriptor %d: %w", f.desc, f.target, err)
		}
		unix.Close(f.fd)
	}
	return nil
}
