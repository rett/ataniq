//go:build linux

package main

import (
	"errors"
	"fmt"
	"io"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
)

// acceptRelease checks the release descriptor before anything else is done
// with it, and before the agent check, the spec and the report: it must not be
// one of the Go runtime's own, it is then marked close-on-exec (which fails
// when it is not open), and it must be the reading end of a pipe or a FIFO,
// opened read-only and not with O_PATH. A FIFO opened read-write is refused:
// a reader that is also a writer never sees end-of-file. A refusal is exit 98
// with one line, and the descriptor is not closed: it was not accepted, and a
// number the runtime holds must not be closed. 0 is returned when it is
// accepted.
func acceptRelease(fd int, stderr io.Writer) int {
	if runtimeOwned(fd) {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: it is one of the Go runtime's own (a standard stream was non-blocking when the program started)", fd)
	}
	// First, so that no later step, and no exec, can leak the descriptor.
	if err := setCloexec(fd); err != nil {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: %v", fd, err)
	}
	if err := releaseKind(fd); err != nil {
		return fail(stderr, exitSetup, "cannot use the release descriptor %d: %v", fd, err)
	}
	return 0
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
// after a report that passes: compute the frame of this attempt, close the
// report descriptor (the one line is written), wait for the frame, close the
// release descriptor, and only then launch the agent, with -1 for the report
// descriptor, which is already closed. The release descriptor is closed
// exactly once on every path, before anything else is done.
func releaseThenLaunch(a insideArgs, spec assert.Spec, line []byte, stderr io.Writer, d insideDeps) int {
	frame, err := assert.ReleaseFrame(spec.Digest, line)
	if err != nil {
		unix.Close(a.ReleaseFD)
		return fail(stderr, exitSetup, "cannot compute the release frame: %v", err)
	}
	unix.Close(a.ReportFD)
	err = waitRelease(a.ReleaseFD, frame)
	unix.Close(a.ReleaseFD)
	if err != nil {
		return fail(stderr, exitNotReleased, "not released: %v; the agent is not started", err)
	}
	return d.launch(a.Agent, d.environ(), -1, stderr)
}
