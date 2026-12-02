package launcher

import (
	"errors"
	"fmt"
	"os"
	"strconv"

	"golang.org/x/sys/unix"

	"ataniq/internal/buildtags"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/peercred"
	"ataniq/internal/pidfd"
)

// SystemClock is the production [Clock]: the kernel's boot identity and
// CLOCK_BOOTTIME.
type SystemClock struct{}

// BootID returns the identity of the current boot.
func (SystemClock) BootID() (string, error) { return pidfd.BootID() }

// Boottime returns CLOCK_BOOTTIME in nanoseconds.
func (SystemClock) Boottime() (uint64, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return 0, err
	}
	if ts.Sec < 0 || ts.Nsec < 0 {
		return 0, errors.New("launcher: CLOCK_BOOTTIME is negative")
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec), nil
}

// OpenPTY opens a pseudo-terminal pair as root: the master of /dev/ptmx, and
// the slave it names, unlocked. It is the production [Config.PTY].
func OpenPTY() (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("launcher: open /dev/ptmx: %w", err)
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	defer func() {
		if err != nil {
			master.Close()
		}
	}()
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		return nil, nil, fmt.Errorf("launcher: unlock the pty: %w", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		return nil, nil, fmt.Errorf("launcher: pty number: %w", err)
	}
	sfd, err := unix.Open("/dev/pts/"+strconv.Itoa(n), unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("launcher: open the pty slave: %w", err)
	}
	return master, os.NewFile(uintptr(sfd), "pts/"+strconv.Itoa(n)), nil
}

// PeerExecutable opens the executable of a peer: /proc/PID/exe of the process
// its pidfd names, checked before and after the open, so that a process that
// took the number of an exited peer is never read. It is the production
// [Config.PeerExe].
func PeerExecutable(p peercred.Peer) (*os.File, error) {
	fd := p.Pidfd()
	if fd < 0 {
		return nil, errors.New("launcher: the peer has no pidfd")
	}
	pid, err := peercred.PidfdPID(fd)
	if err != nil || pid <= 0 || pid != p.PID() {
		return nil, errors.New("launcher: the peer's pidfd does not name a live process of this namespace")
	}
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return nil, fmt.Errorf("launcher: the peer's executable: %w", err)
	}
	if again, err := peercred.PidfdPID(fd); err != nil || again != pid {
		f.Close()
		return nil, errors.New("launcher: the peer exited while its executable was opened")
	}
	return f, nil
}

// chownFile is the production [Config.Chown].
func chownFile(f *os.File, uid, gid int) error { return f.Chown(uid, gid) }

// CheckExecutable applies the build rule of the launcher's mode to an open
// executable, as the check of every start does: it returns a [Refusal] with
// code tagged-executable when the build is refused. When it is accepted it
// returns the SHA-256 (64 lower hex digits) of the executable, hashed from the
// same descriptor, which the command gives as [Config.SelfSHA256]; a file that
// cannot be hashed (over 512 MiB, unreadable) is refused with build-mismatch.
// The command applies it to its own /proc/self/exe: it exits on a refused
// build, and serves with a launcher it could not hash, every start then
// refused with build-mismatch.
func CheckExecutable(mode string, f *os.File) (sha256Hex string, err error) {
	st, err := f.Stat()
	if err != nil {
		return "", refuse(brokerwire.CodeTaggedExecutable, "own executable: %s", buildtags.DetailUnreadable)
	}
	if r := buildRefusalOf(mode, "own executable", f, st.Size()); r != nil {
		return "", r
	}
	h, err := hashExe(f)
	if err != nil {
		return "", refuse(brokerwire.CodeBuildMismatch, "builds.ataniq-launcher: own executable not hashed")
	}
	return h, nil
}
