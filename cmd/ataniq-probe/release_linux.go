//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
)

// acceptRelease checks the release descriptor before anything else is done
// with it, and before the agent check, the spec and the report: it must not be
// one of the Go runtime's own, it is then marked close-on-exec (which fails
// when it is not open), and its kind is checked. Without --release-expect it
// must be the reading end of a pipe or a FIFO, opened read-only and not with
// O_PATH (a FIFO opened read-write is refused: a reader that is also a writer
// never sees end-of-file, and a socket is refused). With it, it must be the
// gate connection, see releaseSocket. A refusal is exit 98 with one line, and
// the descriptor is not closed: it was not accepted, and a number the runtime
// holds must not be closed. 0 is returned when it is accepted.
func acceptRelease(a insideArgs, stderr io.Writer) int {
	fd := a.ReleaseFD
	if runtimeOwned(fd) {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: it is one of the Go runtime's own (a standard stream was non-blocking when the program started)", fd)
	}
	// First, so that no later step, and no exec, can leak the descriptor.
	if err := setCloexec(fd); err != nil {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: %v", fd, err)
	}
	kind := releaseKind(fd)
	if a.Expect != nil {
		kind = releaseSocket(fd, a.ReportFD)
		if kind == nil && a.StrictDeliveryV2 {
			// Delivery also reads from the report descriptor. Check its
			// access mode separately before taking ownership of the pair.
			if err := releaseSocket(a.ReportFD, fd); err != nil {
				return fail(stderr, exitSetup, "cannot use the report descriptor %d: %v", a.ReportFD, err)
			}
			_, kind = unix.Getpeername(fd)
		}
	}
	if kind != nil {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: %v", fd, kind)
	}
	return 0
}

// releaseSocket says why fd is not the gate connection, or nil when it is: a
// connection to the holder's start socket, which the pass-through step placed
// at the report descriptor and at the release descriptor, so one socket. In
// order: a socket; not an O_PATH descriptor, and open for reading and
// writing; a unix socket, of the stream type (a datagram or a sequenced-packet
// socket would drop the rest of a record on a one-byte read, and "at most the
// frame's bytes are read" would not hold), and not a listening one; the same
// device and inode as the report descriptor. It shuts nothing down and writes
// nothing.
func releaseSocket(fd, reportFD int) error {
	st, err := fstatRetry(fd)
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return errors.New("it is not a socket")
	}
	fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	if fl&unix.O_PATH != 0 {
		return errors.New("it is an O_PATH descriptor, which cannot be read")
	}
	if fl&unix.O_ACCMODE != unix.O_RDWR {
		return errors.New("it is not open for reading and writing")
	}
	for _, c := range []struct {
		opt  int
		want int
		bad  string
	}{
		{unix.SO_DOMAIN, unix.AF_UNIX, "it is not a unix socket"},
		{unix.SO_TYPE, unix.SOCK_STREAM, "it is not a stream socket"},
		{unix.SO_ACCEPTCONN, 0, "it is a listening socket"},
	} {
		got, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, c.opt)
		if err != nil {
			return err
		}
		if got != c.want {
			return errors.New(c.bad)
		}
	}
	rep, err := fstatRetry(reportFD)
	if err != nil {
		return err
	}
	if rep.Dev != st.Dev || rep.Ino != st.Ino {
		return errors.New("it is not the same socket as the report descriptor")
	}
	return nil
}

// fstatRetry is fstat(2) again after a signal.
func fstatRetry(fd int) (unix.Stat_t, error) {
	var st unix.Stat_t
	for {
		err := unix.Fstat(fd, &st)
		if err != unix.EINTR {
			return st, err
		}
	}
}

// releaseKind says why fd is not the reading end of a pipe or a FIFO, open
// read-only, or nil when it is.
func releaseKind(fd int) error {
	var st unix.Stat_t
	for {
		err := unix.Fstat(fd, &st)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	if st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return errors.New("it is not a pipe or a FIFO")
	}
	fl, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		return err
	}
	// An O_PATH descriptor reports the access mode O_RDONLY and cannot be read.
	if fl&unix.O_PATH != 0 {
		return errors.New("it is an O_PATH descriptor, which cannot be read")
	}
	if fl&unix.O_ACCMODE != unix.O_RDONLY {
		return errors.New("it is not open read-only")
	}
	return nil
}

// waitRelease reads the release descriptor until it has read the whole of
// want, or until the wait ends without a release, which is an error that says
// why. It reads one byte at a time with plain read(2) (no os.File, so no
// poller) and compares each byte at once: the first byte that differs ends the
// wait, so does end-of-file before the last byte, and so does a read error
// other than EINTR, which is retried. When the descriptor is non-blocking
// (EAGAIN) it waits with poll(2) for POLLIN, without a timeout, and reads
// again; a hang-up with no data then reads as end-of-file. It reads at most
// len(want) bytes, so nothing after the frame (a second frame, say) is
// consumed. It has no timer: the holder ends the wait by closing its end of the
// descriptor, or by stopping the sandbox. It never writes to the descriptor.
func waitRelease(fd int, want []byte) error {
	var one [1]byte
	for n := 0; n < len(want); {
		got, err := unix.Read(fd, one[:])
		switch {
		case err == unix.EINTR:
			continue
		case err == unix.EAGAIN:
			if err := pollIn(fd); err != nil {
				return fmt.Errorf("reading the release descriptor: %v", err)
			}
			continue
		case err != nil:
			return fmt.Errorf("reading the release descriptor: %v", err)
		case got == 0:
			return fmt.Errorf("end of file after %d of %d bytes", n, len(want))
		}
		if one[0] != want[n] {
			return fmt.Errorf("the frame differs from this attempt's at byte %d", n)
		}
		n++
	}
	return nil
}

// pollIn waits, without a timeout, until fd can be read or has hung up.
// POLLNVAL and POLLERR are errors.
func pollIn(fd int) error {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		_, err := unix.Poll(fds, -1)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return err
		}
		switch re := fds[0].Revents; {
		case re&unix.POLLNVAL != 0:
			return errors.New("poll: the descriptor is not open (POLLNVAL)")
		case re&unix.POLLERR != 0:
			return errors.New("poll: an error condition on the descriptor (POLLERR)")
		}
		return nil
	}
}

// releaseThenLaunch is the end of the inside mode with a release descriptor,
// after a report that passes: compute the frame of this attempt, serve strict
// delivery if selected, close the report descriptor, wait for the frame, close the
// release descriptor, and only then launch the agent, with -1 for the report
// descriptor, which is already closed. Under a policy without a network device
// the agent is launched under the forwarder. The release descriptor is closed
// exactly once on every path, before anything else is done.
func releaseThenLaunch(a insideArgs, spec assert.Spec, line []byte, stderr io.Writer, d insideDeps) int {
	// With --release-expect the frame is bound to the command line's binding
	// and the line just written, and nothing of it comes from the spec;
	// without, it is the version 1 frame of the spec's digest.
	var frame []byte
	var err error
	if a.Expect != nil {
		frame, err = assert.BoundReleaseFrame(*a.Expect, line)
	} else {
		frame, err = assert.ReleaseFrame(spec.Digest, line)
	}
	if err != nil {
		if a.StrictDeliveryV2 {
			unix.Close(a.ReportFD)
		}
		unix.Close(a.ReleaseFD)
		return fail(stderr, exitSetup, "cannot compute the release frame: %v", err)
	}
	if a.StrictDeliveryV2 {
		// Transfer the accepted report number to a single owner. The
		// exchange borrows it under its own deadline. Never wrap, change
		// flags on or set a deadline on the separate release number.
		report := os.NewFile(uintptr(a.ReportFD), "strict-report")
		err = d.serveStrict(context.Background(), report, a.Expect.Digest, line)
		if closeErr := report.Close(); err != nil || closeErr != nil {
			unix.Close(a.ReleaseFD)
			return fail(stderr, exitSetup, "strict delivery failed; the agent is not started")
		}
	} else {
		unix.Close(a.ReportFD)
	}
	err = waitRelease(a.ReleaseFD, frame)
	closeErr := unix.Close(a.ReleaseFD)
	if err != nil {
		return fail(stderr, exitNotReleased, "not released: %v; the agent is not started", err)
	}
	if a.StrictDeliveryV2 && closeErr != nil {
		return fail(stderr, exitSetup, "cannot close the release descriptor: %v", closeErr)
	}
	if port, socket, ok := forwardPlace(spec); ok {
		return d.forward(port, socket, a.Agent, stderr)
	}
	return d.launch(a.Agent, d.environ(), -1, stderr)
}
