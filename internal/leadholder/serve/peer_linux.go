//go:build linux

package serve

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/wire"
)

// soPeerPidfd is SO_PEERPIDFD (Linux 6.5), which golang.org/x/sys/unix does
// not name. The number is the same on the architectures this feature targets.
const soPeerPidfd = 77

// peerCred reads SO_PEERCRED of a unix connection.
func peerCred(c *net.UnixConn) (PeerCred, error) {
	var cred *unix.Ucred
	var gerr error
	rc, err := c.SyscallConn()
	if err != nil {
		return PeerCred{}, err
	}
	if err := rc.Control(func(fd uintptr) {
		cred, gerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
	}); err != nil {
		return PeerCred{}, err
	}
	if gerr != nil {
		return PeerCred{}, gerr
	}
	return PeerCred{UID: cred.Uid, PID: int(cred.Pid)}, nil
}

// peerPID returns the pid of the process at the other end, from the pidfd of
// SO_PEERPIDFD (the descriptor is closed again). A kernel without the option
// is an error, and the peer is refused.
func (s *Server) peerPID(c *net.UnixConn) (int, error) {
	var pidfd int
	var gerr error
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	if err := rc.Control(func(fd uintptr) {
		pidfd, gerr = unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, soPeerPidfd)
	}); err != nil {
		return 0, err
	}
	if gerr != nil {
		return 0, fmt.Errorf("SO_PEERPIDFD: %w", gerr)
	}
	defer unix.Close(pidfd)
	return s.cfg.PidfdPID(pidfd)
}

// pidfdPID reads the pid a pidfd names from /proc/self/fdinfo, where it is
// the line "Pid:". A process that is gone shows -1.
func pidfdPID(fd int) (int, error) {
	f, err := os.Open("/proc/self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return 0, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return 0, err
	}
	for _, line := range bytes.Split(b, []byte("\n")) {
		if rest, ok := bytes.CutPrefix(line, []byte("Pid:")); ok {
			n, err := strconv.Atoi(string(bytes.TrimSpace(rest)))
			if err != nil || n <= 0 {
				return 0, errors.New("the peer process is gone")
			}
			return n, nil
		}
	}
	return 0, errors.New("no Pid line in the pidfd's fdinfo")
}

// daemonPID reads the pid written in the daemon's lock file and, when it is
// the peer's pid, reports whether the file is locked now: a non-blocking
// exclusive flock on a fresh open of it must fail with "would block", so
// somebody holds it. The probe takes no lock when the file is held. When it is
// not held, the probe's lock is let go at once and the peer is refused.
//
// The probe is made only for the peer the file names: for any other pid the
// file is not locked at all and locked is false. So a same-user process that
// is not the daemon cannot make the probe take the lock of a daemon that is
// starting (the daemon takes its lock without waiting, and it would take the
// probe's brief lock for a second daemon's).
func (s *Server) daemonPID(peer int) (pid int, locked bool, err error) {
	fd, err := unix.Open(s.cfg.DaemonLock, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, false, err
	}
	f := os.NewFile(uintptr(fd), s.cfg.DaemonLock)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return 0, false, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || int(st.Uid) != os.Geteuid() {
		return 0, false, errors.New("the daemon lock is not a regular file of this user")
	}
	b, err := io.ReadAll(io.LimitReader(f, 64))
	if err != nil {
		return 0, false, err
	}
	pid, err = strconv.Atoi(string(bytes.TrimSpace(b)))
	if err != nil || pid <= 0 {
		return 0, false, errors.New("the daemon lock holds no pid")
	}
	if pid != peer {
		return pid, false, nil // not the daemon: no probe
	}
	probe, err := unix.Open(s.cfg.DaemonLock, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, false, err
	}
	defer unix.Close(probe)
	switch err := unix.Flock(probe, unix.LOCK_EX|unix.LOCK_NB); {
	case err == nil:
		_ = unix.Flock(probe, unix.LOCK_UN)
		return pid, false, nil
	case errors.Is(err, unix.EWOULDBLOCK):
		return pid, true, nil
	default:
		return 0, false, err
	}
}

// checkControlPeer decides whether a control connection comes from the
// daemon: the peer's UID is the holder's own (checked by the caller), and its
// process is the one whose pid the daemon lock file holds while it is locked.
// It returns a short code for the log when the peer is refused.
//
// A process of the same user that writes its own pid into the lock file and
// holds a lock on it passes. That is the limit that the lead-hosting design
// states (section 2.1): this check keeps out processes that did not set that
// up, nothing more.
func (s *Server) checkControlPeer(c *net.UnixConn) (string, bool) {
	pid, err := s.peerPID(c)
	if err != nil {
		return "peer-pid", false
	}
	want, locked, err := s.daemonPID(pid)
	switch {
	case err != nil:
		return "daemon-lock", false
	case pid != want:
		return "not-the-daemon", false
	case !locked:
		return "daemon-lock-not-held", false
	}
	return "", true
}

// ---- managed mode ----

// Enrolled is the managed mode of a service (Config.Enrolled).
type Enrolled struct {
	// LaunchDir is the launch folder the launcher made (N2 section 3.5):
	// absolute, clean, owned by the launcher (root), no group or other write
	// bit. It holds the peer file and the ctl/ folder.
	LaunchDir string
}

// launcherUID is the user that owns the launch folder and the peer file: the
// launcher runs as root, in a development build too. It is a variable only for
// tests, which replace it and put it back, never in parallel.
var launcherUID uint32 = 0

// holderGID is the group of the peer file (root:<holder group>): the holder's
// own. It is a variable only for the test that needs a group the test user is
// not in.
var holderGID = os.Getegid

const (
	// peerFileMode is the exact mode of the peer file: read-only for root and
	// the holder's group, nothing for others.
	peerFileMode = 0o440
	// controlDirMode is the exact mode of ctl/: the holder user, the daemon's
	// group, and the setgid bit that gives the sockets the folder's group.
	controlDirMode = 0o2750
)

// judgeLaunchDir checks the fstat of the launch folder: a directory of the
// launcher that neither its group nor others can write into, so the peer file
// and ctl/ in it cannot be replaced by the holder or by anyone but root.
func judgeLaunchDir(st *unix.Stat_t, launcher uint32) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return errors.New("the launch folder is not a directory")
	case st.Uid != launcher:
		return errors.New("the launch folder is not owned by the launcher")
	case st.Mode&0o022 != 0:
		return fmt.Errorf("the launch folder has mode %04o: its group or others can write", st.Mode&0o7777)
	}
	return nil
}

// judgePeerFile checks the fstat of the peer file: a regular file of the
// launcher, in the group group, mode exactly 0440, one link, at most
// [wire.MaxPeerFile] bytes.
func judgePeerFile(st *unix.Stat_t, launcher, group uint32) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return errors.New("the peer file is not a regular file")
	case st.Uid != launcher:
		return errors.New("the peer file is not owned by the launcher")
	case st.Gid != group:
		return errors.New("the peer file is not in the holder's group")
	case st.Mode&0o7777 != peerFileMode:
		return fmt.Errorf("the peer file has mode %04o, want %04o", st.Mode&0o7777, peerFileMode)
	case st.Nlink != 1:
		return fmt.Errorf("the peer file has %d links, want 1", st.Nlink)
	case st.Size < 0 || st.Size > wire.MaxPeerFile:
		return fmt.Errorf("the peer file is over %d bytes", wire.MaxPeerFile)
	}
	return nil
}

// judgeControlDir checks the fstat of ctl/: a directory of owner (the holder
// user) in the group group (the daemon's, from the peer file), mode exactly
// 02750.
func judgeControlDir(st *unix.Stat_t, owner, group uint32) error {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return errors.New("the control folder is not a directory")
	case st.Uid != owner:
		return errors.New("the control folder is not owned by the holder")
	case st.Gid != group:
		return errors.New("the control folder is not in the daemon's group")
	case st.Mode&0o7777 != controlDirMode:
		return fmt.Errorf("the control folder has mode %04o, want %04o", st.Mode&0o7777, controlDirMode)
	}
	return nil
}

// openAt opens name below dirfd without following a symlink, for reading.
func openAt(dirfd int, name string, flags int) (int, error) {
	return unix.Openat(dirfd, name, flags|unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// openEnrolled reads the launch folder and the peer file once, and opens and
// checks the ctl/ folder, in this order (the folders above the launch folder
// are the host layout's checks, not this function's):
//
//  1. The launch folder: a directory of the launcher that only the launcher
//     can write, not a symlink.
//  2. The peer file: a regular file of the launcher in the holder's group,
//     mode 0440, one link, small; read and decoded; its UID is not the
//     holder's own, which is never its own daemon.
//  3. ctl/: a directory of the holder user in the daemon's group, mode 02750,
//     not a symlink, and empty: an existing entry, a stale socket included,
//     is refused and never removed.
//
// It returns the descriptor of ctl/ (the caller closes it) and the peer file's
// content. Every error names the step and the reason, never the file's
// content, and no descriptor is left open on one.
func openEnrolled(launchDir string) (ctlfd int, peer wire.EnrolledPeer, err error) {
	if !filepath.IsAbs(launchDir) || filepath.Clean(launchDir) != launchDir {
		return -1, peer, fmt.Errorf("serve: Config.Enrolled.LaunchDir %q is not an absolute clean path", launchDir)
	}
	fail := func(step string, err error) (int, wire.EnrolledPeer, error) {
		return -1, wire.EnrolledPeer{}, fmt.Errorf("serve: managed mode, %s: %w", step, err)
	}
	dirfd, err := openAt(unix.AT_FDCWD, launchDir, unix.O_DIRECTORY)
	if err != nil {
		return fail("launch folder", openErr(err))
	}
	defer unix.Close(dirfd)
	var st unix.Stat_t
	if err := unix.Fstat(dirfd, &st); err != nil {
		return fail("launch folder", err)
	}
	if err := judgeLaunchDir(&st, launcherUID); err != nil {
		return fail("launch folder", err)
	}

	peer, err = readPeerFile(dirfd)
	if err != nil {
		return fail("peer file", err)
	}
	if peer.UID == uint32(os.Geteuid()) {
		return fail("peer file", errors.New("it names the holder's own user as the daemon"))
	}

	ctlfd, err = openAt(dirfd, wire.ControlFolderName, unix.O_DIRECTORY)
	if err != nil {
		return fail("control folder", openErr(err))
	}
	if err := checkControlDir(ctlfd, peer.GID); err != nil {
		unix.Close(ctlfd)
		return fail("control folder", err)
	}
	return ctlfd, peer, nil
}

// openErr says what an open that was refused for a symlink, a wrong type or a
// missing name means, without the path.
func openErr(err error) error {
	switch {
	case errors.Is(err, unix.ELOOP) || errors.Is(err, unix.ENOTDIR):
		return errors.New("it is a symlink or of the wrong type")
	case errors.Is(err, unix.ENOENT):
		return errors.New("it does not exist")
	}
	return err
}

// readPeerFile opens the peer file in the launch folder, checks it on the
// descriptor, reads it (at most one byte over the cap) and decodes it. The
// open does not block, so a FIFO is refused by its type and not waited for.
func readPeerFile(dirfd int) (wire.EnrolledPeer, error) {
	fd, err := openAt(dirfd, wire.PeerFileName, unix.O_NONBLOCK)
	if err != nil {
		return wire.EnrolledPeer{}, openErr(err)
	}
	f := os.NewFile(uintptr(fd), wire.PeerFileName)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return wire.EnrolledPeer{}, err
	}
	if err := judgePeerFile(&st, launcherUID, uint32(holderGID())); err != nil {
		return wire.EnrolledPeer{}, err
	}
	b, err := io.ReadAll(io.LimitReader(f, wire.MaxPeerFile+1))
	if err != nil {
		return wire.EnrolledPeer{}, err
	}
	p, err := wire.DecodeEnrolledPeer(b)
	if err != nil {
		return wire.EnrolledPeer{}, errors.New("it is not a valid peer file")
	}
	return p, nil
}

// checkControlDir checks ctl/ on its descriptor and that nothing is in it.
func checkControlDir(fd int, daemonGID uint32) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if err := judgeControlDir(&st, uint32(os.Geteuid()), daemonGID); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	for {
		n, err := unix.ReadDirent(fd, buf)
		if err != nil {
			return fmt.Errorf("list: %w", err)
		}
		if n <= 0 {
			return nil
		}
		// ParseDirent leaves out "." and "..".
		if _, _, names := unix.ParseDirent(buf[:n], -1, nil); len(names) > 0 {
			return errors.New("it is not empty")
		}
	}
}

// admitEnrolled reads the peer through cfg.Peers and decides whether it is the
// enrolled daemon. It reads and writes nothing on conn, never closes it, and
// closes the Peer on every path. It returns the peer's pid, and when it
// refuses, a short code for the log, in this order:
//
//   - cred: the peer could not be read;
//   - holder-uid: the peer's UID is the holder's own (the lock-holder
//     impostor, and every sibling holder of the project, which share the
//     holder's UID and own ctl/);
//   - uid: the peer's UID is not the daemon's;
//   - cgroup: the peer's cgroup could not be read (the process is gone, in
//     another pid namespace, or has no unified path), or is not exactly the
//     daemon unit's. A sub-cgroup, the slice, a sibling unit and the empty
//     string are all refused.
//
// The daemon's threads are not walked, unlike the hook port's: the daemon's
// account runs only the daemon unit, and the system cgroup tree is root's, so
// a process of that UID cannot move into the unit's cgroup.
func (s *Server) admitEnrolled(conn net.Conn) (pid int, code string, ok bool) {
	peer, err := s.cfg.Peers.Read(conn)
	if err != nil {
		return 0, "cred", false
	}
	defer peer.Close()
	pid = peer.PID()
	switch uid := peer.UID(); {
	case uid == s.uid:
		return pid, "holder-uid", false
	case uid != s.enrolled.UID:
		return pid, "uid", false
	}
	cgroup, err := peer.Cgroup()
	if err != nil || cgroup != s.enrolled.Cgroup {
		return pid, "cgroup", false
	}
	return pid, "", true
}

// sameTicket compares a presented ticket with a registered one in constant
// time.
func sameTicket(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// readCmdline reads /proc/PID/cmdline: the arguments with the NULs made
// spaces, made fit for a frame and the event log, at most [maxCmdline] bytes.
// Anything that goes wrong gives "": the peer may be gone.
func readCmdline(pid int) string {
	if pid <= 0 {
		return ""
	}
	f, err := os.Open("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 4*maxCmdline))
	b = bytes.TrimRight(b, "\x00")
	b = bytes.ReplaceAll(b, []byte{0}, []byte{' '})
	return wire.Sanitize(string(b), maxCmdline, false)
}
