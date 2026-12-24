//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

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
// The prepare mode is root's provisioning step run as the workload user: it
// checks who it is and hands its facts to sandboxstart.PrepareWorkspace
// (steps P4 to P8).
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
	// hupWait bounds the wait for the hangup that follows a session leader's
	// release of its controlling terminal.
	hupWait = 2 * time.Second
	// cgroupRoot is where the kernel shows the control group hierarchy.
	cgroupRoot = "/sys/fs/cgroup"

	suffixWorkload = "-workload.service"
	suffixHolder   = "-holder.service"

	// stepNoExit is the step named for an "exited" result without a status.
	stepNoExit = "no-exit"

	prepareDone = "managed-prepare: done: the folders and mount points are made and checked; the stamp is root's"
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

// childProc is a started process of its own session.
type childProc interface {
	// Wait waits for the process and returns how it ended.
	Wait() (startwire.Exit, error)
	// Signal sends sig to the process; SignalGroup to its process group.
	Signal(sig os.Signal) error
	SignalGroup(sig syscall.Signal) error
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
	prepare     func(cfg sandboxstart.PrepareConfig) (string, error)

	startProcess    func(path string, argv []string, attr *os.ProcAttr) (childProc, error)
	releaseTerminal func() error
	childEnv        func() []string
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
		host:           func() sandboxstart.WorkloadHost { return sandboxstart.NewWorkloadHost() },
		runWorkload: func(ctx context.Context, cfg sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
			return sandboxstart.RunWorkload(ctx, cfg)
		},
		prepare: func(cfg sandboxstart.PrepareConfig) (string, error) {
			return sandboxstart.PrepareWorkspace(cfg)
		},
		startProcess:    hostStartProcess,
		releaseTerminal: hostReleaseTerminal,
		childEnv:        func() []string { return []string{} },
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
		// A holder path of the start, from the command line only; "" without
		// the option, which the holder's comparison of the holder paths then
		// refuses unless the holder names none either.
		RecordingsDir: a.Recordings,
		Conn:          conn, Pinned: dl.Pinned,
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
// The launcher and the child (steps 12 and 13, N7 2.7).

// managedLauncher starts the vector the sequence hands it.
type managedLauncher struct{ d managedDeps }

// Launch starts argv in a new session with the three standard streams and
// nothing else, an empty environment and "/" as its folder. It starts only a
// first element that is a regular file of the rule's owner that group and
// others cannot write, and it gives up a controlling terminal first, so the
// new session does not take it.
func (l managedLauncher) Launch(argv []string) (sandboxstart.WorkloadChild, error) {
	if len(argv) == 0 || !absolute(argv[0]) || path.Clean(argv[0]) != argv[0] {
		return nil, errors.New("the first element of the vector is not an absolute, clean path")
	}
	var st unix.Stat_t
	if err := unix.Lstat(argv[0], &st); err != nil {
		return nil, fmt.Errorf("the first element of the vector cannot be inspected: %w", errno(err))
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != l.d.ruleOwner || st.Mode&0o022 != 0 {
		return nil, errors.New("the first element of the vector is not a regular file of the trusted owner that only it can write")
	}
	if err := l.d.releaseTerminal(); err != nil {
		return nil, fmt.Errorf("cannot give up the controlling terminal: %w", err)
	}
	// Before the start, so that a signal that comes early is held.
	sigs := make(chan os.Signal, 8)
	signal.Notify(sigs, forwarded...)
	env := l.d.childEnv()
	if env == nil {
		env = []string{}
	}
	p, err := l.d.startProcess(argv[0], argv, &os.ProcAttr{
		Dir:   "/",
		Env:   env,
		Files: []*os.File{os.Stdin, os.Stdout, os.Stderr},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		signal.Stop(sigs)
		return nil, fmt.Errorf("cannot start the vector: %w", errno(err))
	}
	return newChild(p, sigs), nil
}

// hostStartProcess starts the process. It is the one place the file starts
// one.
func hostStartProcess(name string, argv []string, attr *os.ProcAttr) (childProc, error) {
	p, err := os.StartProcess(name, argv, attr)
	if err != nil {
		return nil, err
	}
	return osProc{p}, nil
}

// osProc is a process started by the host.
type osProc struct{ p *os.Process }

func (o osProc) Wait() (startwire.Exit, error) {
	st, err := o.p.Wait()
	if err != nil {
		return startwire.Exit{}, err
	}
	if ws, ok := st.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return startwire.Exit{How: startwire.HowSignaled, Signal: int(ws.Signal())}, nil
	}
	return startwire.Exit{How: startwire.HowExited, Code: st.ExitCode()}, nil
}

func (o osProc) Signal(sig os.Signal) error { return o.p.Signal(sig) }

// SignalGroup signals the process group the process leads: it leads its own
// session, so its group is its pid.
func (o osProc) SignalGroup(sig syscall.Signal) error { return unix.Kill(-o.p.Pid, sig) }

// hostReleaseTerminal gives up the controlling terminal when the probe has one
// (/dev/tty opens): TIOCNOTTY. A session leader's release makes the kernel
// send SIGHUP to the terminal's foreground group, which includes the probe, so
// the hangup is caught first and awaited, and does not end the probe or reach
// the child.
func hostReleaseTerminal() error {
	fd, err := unix.Open("/dev/tty", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	switch {
	case err == nil:
	case errors.Is(err, unix.ENXIO), errors.Is(err, unix.ENOENT), errors.Is(err, unix.ENODEV):
		return nil
	default:
		return fmt.Errorf("cannot tell whether there is a controlling terminal: %w", errno(err))
	}
	defer unix.Close(fd)
	sid, _ := unix.Getsid(0)
	leader := sid == unix.Getpid()
	hup := make(chan os.Signal, 4)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	if err := unix.IoctlSetInt(fd, unix.TIOCNOTTY, 0); err != nil {
		return errno(err)
	}
	if leader {
		t := time.NewTimer(hupWait)
		defer t.Stop()
		select {
		case <-hup:
		case <-t.C:
		}
	}
	return nil
}

// managedChild is the started vector's first process.
type managedChild struct {
	p      childProc
	sigs   chan os.Signal
	exited chan struct{}
	done   chan struct{}
	status startwire.Exit
	once   sync.Once
}

func newChild(p childProc, sigs chan os.Signal) *managedChild {
	c := &managedChild{p: p, sigs: sigs, exited: make(chan struct{}), done: make(chan struct{})}
	go func() {
		st, err := p.Wait()
		if err != nil {
			st = startwire.Exit{How: startwire.HowExited, Code: exitSetup}
		}
		c.status = st
		close(c.exited)
	}()
	go func() {
		for {
			select {
			case s := <-sigs:
				p.Signal(s)
			case <-c.done:
				return
			case <-c.exited:
				return
			}
		}
	}()
	return c
}

func (c *managedChild) Exited() <-chan struct{} { return c.exited }

// Status is how the child ended, once Exited is closed.
func (c *managedChild) Status() startwire.Exit { return c.status }

// Stop ends the child's group: SIGTERM, then SIGKILL when it has not exited
// within grace, then it waits for the end.
func (c *managedChild) Stop(grace time.Duration) {
	c.p.SignalGroup(syscall.SIGTERM)
	t := time.NewTimer(grace)
	defer t.Stop()
	select {
	case <-c.exited:
		return
	case <-t.C:
	}
	c.p.SignalGroup(syscall.SIGKILL)
	<-c.exited
}

// Close stops catching the signals.
func (c *managedChild) Close() error {
	c.once.Do(func() {
		signal.Stop(c.sigs)
		close(c.done)
	})
	return nil
}

// -------------------------------------------------------------------------
// The prepare mode.

// runManagedPrepare is the prepare mode, steps P1 to P3 and P9 of N7 2.4:
// root's provisioning step run once as the workload user. It checks its
// arguments, makes itself not dumpable, refuses root and a one-use unit of a
// launch, and hands its facts to sandboxstart.PrepareWorkspace (steps P4 to
// P8). It writes no stamp, runs no git, starts no process and writes nothing
// to standard output. Success is exit 0 with one line; every refusal is exit
// 98 with one line that starts with a code of the end list.
func runManagedPrepare(args []string, stderr io.Writer, d managedDeps) int {
	a, err := parseManagedPrepare(args)
	if err != nil {
		return fail(stderr, exitSetup, "usage: managed-prepare: %v", err)
	}
	denied := func(code, format string, args ...any) int {
		return fail(stderr, exitSetup, "managed-prepare: %s: %s", code, fmt.Sprintf(format, args...))
	}
	if err := d.setNotDumpable(); err != nil {
		return denied(startwire.CodeCheckFailed, "cannot make the process not dumpable: %v", errno(err))
	}
	if err := d.closeAbove2(); err != nil {
		return denied(startwire.CodeCheckFailed, "cannot make the descriptors above 2 close-on-exec: %v", errno(err))
	}
	uid, gid := d.ids()
	if uid == 0 {
		return denied(startwire.CodeCheckFailed, "it runs as root: the step is the workload user's")
	}
	cg, err := ownCgroup(d)
	if err != nil {
		return denied(startwire.CodeCheckFailed, "%v", err)
	}
	if oneUseUnit(path.Base(cg)) {
		return denied(startwire.CodeCheckFailed, "it runs in a one-use unit of a launch")
	}
	workDir, self, err := d.identities()
	if err != nil {
		return denied(startwire.CodeCheckFailed, "cannot identify the working folder or the program: %v", errno(err))
	}
	cfg := sandboxstart.PrepareConfig{InputsPath: a.Inputs, WorkDir: workDir, Self: self, UID: uid, GID: gid, Host: d.host()}
	cfg.Rule.Root, cfg.Rule.Owner = d.ruleRoot, d.ruleOwner
	code, err := d.prepare(cfg)
	if code == "" && err == nil {
		say(stderr, "%s", prepareDone)
		return 0
	}
	detail := "the step refused"
	if err != nil {
		detail = strings.TrimPrefix(err.Error(), "sandboxstart: prepare refused: "+code+": ")
	}
	if code == "" || code == startwire.CodeExited || !startwire.ValidCode(code) {
		code = startwire.CodeCheckFailed
	}
	return denied(code, "%s", detail)
}

// oneUseUnit says the leaf of a control group is the name of a one-use unit of
// a launch: STEM-workload.service or STEM-holder.service, with the STEM that
// the start mode accepts in a hook folder's name.
func oneUseUnit(leaf string) bool {
	for _, suffix := range []string{suffixWorkload, suffixHolder} {
		if stem, ok := strings.CutSuffix(leaf, suffix); ok {
			_, err := sandboxstart.LaunchFolderOf("/r/hook/" + stem)
			return err == nil
		}
	}
	return false
}
