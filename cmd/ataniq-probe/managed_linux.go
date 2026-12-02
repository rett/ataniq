//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/safefile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/sockpin"
)

// The managed modes of the command (N7 2.4). The start mode is the workload
// unit's starter: it checks its own unit, dials the holder's start.sock
// through the pinned hook folder, checks the listener before the first byte,
// hands the connection and its own facts to sandboxstart.RunWorkload (steps 5
// to 11 and 14 of the sequence) and is the launcher that sequence asks for at
// steps 12 and 13.
//
// This file is the one file of the command that may import sockpin, startwire
// and sandboxstart together. It reads no environment variable and takes no
// path from a layout or from the holder: the hook folder and the path of
// root's file come from the command line alone, which the launcher fixes.

// startSockName is the socket in the hook folder the holder listens on.
const startSockName = "start.sock"

const (
	// soPeerPidfd is SO_PEERPIDFD (Linux 6.5); the number is the same on
	// every architecture, and golang.org/x/sys/unix names it for some only.
	soPeerPidfd = 77
	// maxProcRead bounds what is read from one file of /proc or of the
	// control group file system.
	maxProcRead = 64 << 10
	// cgroupRoot is where the kernel shows the control group hierarchy.
	cgroupRoot = "/sys/fs/cgroup"

	suffixWorkload = "-workload.service"
	suffixHolder   = "-holder.service"

	// stepNoExit is the step named for an "exited" result without a status.
	stepNoExit = "no-exit"
)

// peerFacts is what the kernel says of the listener of a connection: its user
// and its control group (the path of the one line of cgroup version 2).
type peerFacts struct {
	UID    uint32
	Cgroup string
}

// peerFunc reads the facts of the listener behind a connected socket.
type peerFunc func(sock int) (peerFacts, error)

// dialRequest is what the dial asks of the hook folder and of the listener.
type dialRequest struct {
	HookDir string
	// UID and GID are the probe's own: the hook folder is not its user's and
	// has its group.
	UID, GID uint32
	// HolderCgroup is the control group the listener must be in.
	HolderCgroup string
}

// dialed is the connected socket and the identity of the entry it was
// connected through.
type dialed struct {
	Conn   int
	Pinned startwire.FileID
}

// managedDeps is what the managed modes need from the world. The host's are
// in hostManagedDeps; a test replaces what it needs through managedDepsFor.
type managedDeps struct {
	setNotDumpable func() error
	closeAbove2    func() error
	// readCgroup is the text of /proc/self/cgroup; readProcs the text of the
	// cgroup.procs of a control group.
	readCgroup func() (string, error)
	readProcs  func(cgroup string) (string, error)
	pid        func() int
	ids        func() (uid, gid uint32)
	// identities are those of the working folder and of the program itself.
	identities func() (workDir, self assert.FileIdentity, err error)
	dial       func(req dialRequest, peer peerFunc) (dialed, error)
	peer       peerFunc
	// ruleRoot and ruleOwner are root's rule, set into the sequence's
	// configuration member by member: the managed file does not import the
	// package of the rule.
	ruleRoot  string
	ruleOwner uint32
	host      func() sandboxstart.WorkloadHost

	runWorkload func(ctx context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult
}

// managedDepsFor gives the deps of the managed modes, as newSystem gives the
// inside mode its system; a test replaces it.
var managedDepsFor = hostManagedDeps

func hostManagedDeps() managedDeps {
	return managedDeps{
		setNotDumpable: func() error { return unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0) },
		closeAbove2:    func() error { return hostCloseOnExecAbove2(nil) },
		readCgroup:     func() (string, error) { return readSmall("/proc/self/cgroup") },
		readProcs:      func(cg string) (string, error) { return readSmall(cgroupRoot + cg + "/cgroup.procs") },
		pid:            unix.Getpid,
		ids:            func() (uint32, uint32) { return uint32(unix.Geteuid()), uint32(unix.Getegid()) },
		identities:     hostIdentities,
		dial:           dialStart,
		peer:           hostPeer,
		ruleRoot:       "/",
		ruleOwner:      0,
		host:           sandboxstart.NewWorkloadHost,
		runWorkload:    sandboxstart.RunWorkload,
	}
}

// refusal is a refusal of one of the probe's own steps: a code of the end
// list and fixed words.
type refusal struct{ code, reason string }

func (e *refusal) Error() string { return e.code + ": " + e.reason }

func refuse(code, format string, args ...any) *refusal {
	return &refusal{code: code, reason: fmt.Sprintf(format, args...)}
}

// readSmall reads a small file of /proc or of the control group file system,
// at most maxProcRead bytes.
func readSmall(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxProcRead))
	return string(b), err
}

// hostIdentities are the identities of the working folder and of the
// executable, from stat(2) of "." and of the link the kernel keeps for it.
func hostIdentities() (workDir, self assert.FileIdentity, err error) {
	one := func(p string) (assert.FileIdentity, error) {
		var st unix.Stat_t
		if err := unix.Stat(p, &st); err != nil {
			return assert.FileIdentity{}, err
		}
		return assert.FileIdentity{Device: uint64(st.Dev), Inode: uint64(st.Ino)}, nil
	}
	if workDir, err = one("."); err != nil {
		return workDir, self, err
	}
	self, err = one("/proc/self/exe")
	return workDir, self, err
}

// parseCgroup reads the text of /proc/self/cgroup of a host with cgroup
// version 2 only: exactly one line, "0::" and a clean absolute path, with one
// optional newline at its end. A text of version 1, of several lines, empty or
// of a deleted group is refused.
func parseCgroup(text string) (string, error) {
	text = strings.TrimSuffix(text, "\n")
	p, ok := strings.CutPrefix(text, "0::")
	switch {
	case !ok || strings.Contains(text, "\n"):
		return "", errors.New("the control group text is not the one line of cgroup version 2")
	case !absolute(p) || path.Clean(p) != p || strings.HasSuffix(p, " (deleted)") || strings.ContainsRune(p, 0):
		return "", errors.New("the control group is not a clean path of a live group")
	}
	return p, nil
}

// ownCgroup reads the probe's own control group.
func ownCgroup(d managedDeps) (string, error) {
	text, err := d.readCgroup()
	if err != nil {
		return "", errors.New("its own control group cannot be read")
	}
	cg, err := parseCgroup(text)
	if err != nil {
		return "", err
	}
	return cg, nil
}

// -------------------------------------------------------------------------
// The start mode.

// runManagedStart is the start mode, steps 1 to 4 of N7 2.4, then the
// sequence, then the exit of step 14. Every refusal before the connection is
// exit 98 with one line, sends nothing and starts nothing.
func runManagedStart(args []string, stderr io.Writer, d managedDeps) int {
	a, err := parseManagedStart(args)
	if err == nil {
		_, err = sandboxstart.LaunchFolderOf(a.HookDir)
	}
	if err != nil {
		return fail(stderr, exitSetup, "usage: managed-start: %v", err)
	}
	denied := func(r *refusal) int { return fail(stderr, exitSetup, "managed-start: %s: %s", r.code, r.reason) }
	stem := path.Base(a.HookDir)

	// Step 2: nothing of this process can be read or changed by its peers.
	if err := d.setNotDumpable(); err != nil {
		return denied(refuse(startwire.CodeCheckFailed, "cannot make the process not dumpable: %v", errno(err)))
	}
	if err := d.closeAbove2(); err != nil {
		return denied(refuse(startwire.CodeCheckFailed, "cannot make the descriptors above 2 close-on-exec: %v", errno(err)))
	}
	// Step 3: this is this launch's workload unit, and nothing else runs in it.
	cg, err := ownCgroup(d)
	if err != nil {
		return denied(refuse(startwire.CodeCheckFailed, "%v", err))
	}
	if path.Base(cg) != stem+suffixWorkload {
		return denied(refuse(startwire.CodeStartLaunch, "the unit is not the workload unit of the hook folder's launch"))
	}
	procs, err := d.readProcs(cg)
	if err != nil || strings.TrimSuffix(procs, "\n") != strconv.Itoa(d.pid()) {
		return denied(refuse(startwire.CodeCheckFailed, "the unit's control group does not hold this process and no other"))
	}
	workDir, self, err := d.identities()
	if err != nil {
		return denied(refuse(startwire.CodeCheckFailed, "cannot identify the working folder or the program: %v", errno(err)))
	}
	// Step 4: the dial, and the listener's check before the first byte.
	uid, gid := d.ids()
	dl, err := d.dial(dialRequest{HookDir: a.HookDir, UID: uid, GID: gid, HolderCgroup: path.Join(path.Dir(cg), stem+suffixHolder)}, d.peer)
	if err != nil {
		var r *refusal
		if errors.As(err, &r) {
			return denied(r)
		}
		return denied(refuse(startwire.CodeStartPeer, "cannot dial the start socket"))
	}
	conn, err := newLinkConn(dl.Conn)
	if err != nil {
		unix.Close(dl.Conn)
		return denied(refuse(startwire.CodeStartPeer, "cannot use the connection: %v", errno(err)))
	}
	cfg := sandboxstart.WorkloadConfig{
		HookDir: a.HookDir, InputsPath: a.Inputs,
		Conn: conn, Pinned: dl.Pinned,
		WorkDir: workDir, Self: self, GID: gid,
		Host: d.host(), Launcher: managedLauncher{d: d},
	}
	cfg.Rule.Root, cfg.Rule.Owner = d.ruleRoot, d.ruleOwner
	return startResult(stderr, d.runWorkload(context.Background(), cfg))
}

// startResult is step 14: the child's status when the sequence says the child
// exited, and exit 98 with one line for every other result.
func startResult(stderr io.Writer, res sandboxstart.WorkloadResult) int {
	if res.Code == startwire.CodeExited {
		if res.Exit == nil {
			return fail(stderr, exitSetup, "managed-start: %s (step %s)", res.Code, stepNoExit)
		}
		switch x := *res.Exit; {
		case x.How == startwire.HowExited && x.Code >= 0 && x.Code <= 255:
			return x.Code
		case x.How == startwire.HowSignaled && x.Signal >= 1 && x.Signal <= 127:
			return 128 + x.Signal
		}
		return fail(stderr, exitSetup, "managed-start: a code outside the list")
	}
	if !startwire.ValidCode(res.Code) || !validStep(res.Step) {
		return fail(stderr, exitSetup, "managed-start: a code outside the list")
	}
	return fail(stderr, exitSetup, "managed-start: %s (step %s)", res.Code, res.Step)
}

// validStep says a step name is one to 40 bytes of lower-case letters, digits
// and hyphens.
func validStep(s string) bool {
	if len(s) < 1 || len(s) > 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

// dialStart is step 4: it opens the hook folder without following a link in
// any component and checks it (a folder of another user than the probe's, in
// the probe's group, mode 2750), pins start.sock beneath it, connects through
// the pin, closes the pin and the folder, and asks the kernel who listens. The
// connection is closed unless the listener is the folder's owner, in the
// holder unit of this launch. Nothing is written to it. Every refusal is
// start-peer.
func dialStart(req dialRequest, peer peerFunc) (dialed, error) {
	deny := func(format string, args ...any) error { return refuse(startwire.CodeStartPeer, format, args...) }
	root, err := safefile.OpenRootNoLinks(req.HookDir)
	if err != nil {
		return dialed{}, deny("the hook folder %s %s", quote(req.HookDir), rootReason(err))
	}
	defer root.Close()
	dir, err := root.OpenDirHandle(".")
	if err != nil {
		return dialed{}, deny("the hook folder cannot be opened by handle: %v", errno(err))
	}
	defer dir.Close()
	dirfd, err := dir.Fd()
	if err != nil {
		return dialed{}, deny("the hook folder cannot be opened by handle: %v", errno(err))
	}
	var st unix.Stat_t
	if err := unix.Fstat(dirfd, &st); err != nil {
		return dialed{}, deny("the hook folder cannot be inspected: %v", errno(err))
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return dialed{}, deny("the hook folder is not a folder")
	case st.Uid == req.UID:
		return dialed{}, deny("the hook folder belongs to the probe's own user")
	case st.Gid != req.GID:
		return dialed{}, deny("the hook folder is not of the probe's group")
	case st.Mode&0o7777 != 0o2750:
		return dialed{}, deny("the hook folder's mode is not 2750")
	}
	pin, err := sockpin.Open(dirfd, startSockName)
	if err != nil {
		return dialed{}, deny("%s", pinWords(err))
	}
	defer pin.Close()
	sock, err := pin.Connect()
	if err != nil {
		return dialed{}, deny("%s", pinWords(err))
	}
	id := pin.ID()
	pin.Close()
	dir.Close()
	root.Close()
	facts, err := peer(sock)
	switch {
	case err != nil:
		unix.Close(sock)
		return dialed{}, deny("the listener's user and control group cannot be read")
	case facts.UID != st.Uid:
		unix.Close(sock)
		return dialed{}, deny("the listener is not the hook folder's owner")
	case facts.Cgroup != req.HolderCgroup:
		unix.Close(sock)
		return dialed{}, deny("the listener is not in the holder unit of this launch")
	}
	return dialed{Conn: sock, Pinned: startwire.FileID{Dev: id.Dev, Ino: id.Ino}}, nil
}

// pinWords says why the start socket was not pinned or connected, in words of
// this file.
func pinWords(err error) string {
	for _, r := range []struct {
		err  error
		text string
	}{
		{sockpin.ErrNotExist, "there is no start socket in the hook folder"},
		{sockpin.ErrLink, "the start socket is a symbolic link (not followed)"},
		{sockpin.ErrNotSocket, "the start socket is not a socket"},
		{sockpin.ErrRefused, "nothing listens on the start socket"},
		{sockpin.ErrBusy, "the start socket's queue is full"},
	} {
		if errors.Is(err, r.err) {
			return r.text
		}
	}
	return fmt.Sprintf("cannot pin or connect the start socket: %v", errno(err))
}

// hostPeer asks the kernel who listens behind a connected socket: SO_PEERCRED
// for the user and SO_PEERPIDFD for a handle on the process, whose pid is read
// from the descriptor's own information, and so its control group, with the
// pid read again and the process polled for its end after the read, so that
// the group is the listener's and not that of a process that took its pid.
func hostPeer(sock int) (peerFacts, error) {
	cred, err := unix.GetsockoptUcred(sock, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return peerFacts{}, fmt.Errorf("SO_PEERCRED: %w", err)
	}
	pidfd, err := unix.GetsockoptInt(sock, unix.SOL_SOCKET, soPeerPidfd)
	if err != nil {
		return peerFacts{}, fmt.Errorf("SO_PEERPIDFD: %w", err)
	}
	defer unix.Close(pidfd)
	pid, err := pidfdPID(pidfd)
	if err != nil {
		return peerFacts{}, err
	}
	if pid != int(cred.Pid) {
		return peerFacts{}, errors.New("the pidfd and the credentials name different processes")
	}
	if pidfdExited(pidfd) {
		return peerFacts{}, errors.New("the listener has exited")
	}
	text, err := readSmall("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return peerFacts{}, err
	}
	if again, err := pidfdPID(pidfd); err != nil || again != pid || pidfdExited(pidfd) {
		return peerFacts{}, errors.New("the listener has exited or changed")
	}
	cg, err := parseCgroup(text)
	if err != nil {
		return peerFacts{}, err
	}
	return peerFacts{UID: cred.Uid, Cgroup: cg}, nil
}

// pidfdPID is the pid, in this pid namespace, that a pidfd names: the "Pid:"
// line of its information file. A process that is gone shows a negative
// number, and one outside this namespace 0; both are refused.
func pidfdPID(fd int) (int, error) {
	text, err := readSmall("/proc/self/fdinfo/" + strconv.Itoa(fd))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(text, "\n") {
		rest, ok := strings.CutPrefix(line, "Pid:")
		if !ok {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSpace(rest))
		if err != nil || n <= 0 {
			return 0, errors.New("the pidfd names no process visible here")
		}
		return n, nil
	}
	return 0, errors.New("the pidfd's information has no Pid line")
}

// pidfdExited says the process of a pidfd has ended: the descriptor is then
// readable.
func pidfdExited(fd int) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 0)
		if err == unix.EINTR {
			continue
		}
		return err != nil || n > 0
	}
}

// linkConn is the dialed connection as the sequence uses it. It is made
// non-blocking and served by the runtime's poller, so that Close makes a read
// that another goroutine is blocked in return. It is close-on-exec and never
// reaches the child.
type linkConn struct{ f *os.File }

func newLinkConn(fd int) (*linkConn, error) {
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), startSockName)
	if f == nil {
		return nil, errors.New("not a descriptor")
	}
	return &linkConn{f: f}, nil
}

func (c *linkConn) Read(p []byte) (int, error)  { return c.f.Read(p) }
func (c *linkConn) Write(p []byte) (int, error) { return c.f.Write(p) }

// Admit does nothing: the listener was checked before the first byte.
func (c *linkConn) Admit() error { return nil }

func (c *linkConn) CloseWrite() error {
	sc, err := c.f.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := sc.Control(func(fd uintptr) { serr = unix.Shutdown(int(fd), unix.SHUT_WR) }); err != nil {
		return err
	}
	return serr
}

func (c *linkConn) Close() error { return c.f.Close() }

// -------------------------------------------------------------------------
// The launcher (steps 12 and 13, N7 2.7).

// managedLauncher starts the vector the sequence hands it.
type managedLauncher struct{ d managedDeps }

// Launch refuses every start: the launcher itself is the next change's.
func (l managedLauncher) Launch([]string) (sandboxstart.WorkloadChild, error) {
	return nil, errors.New("this build has no launcher yet")
}
