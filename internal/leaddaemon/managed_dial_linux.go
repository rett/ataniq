package leaddaemon

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/sockpin"
	"ataniq/internal/unitid"
)

// This file is D1 of the managed start (N7 section 7): how the daemon reaches
// a managed holder's control and attach sockets, for the first connection of a launch and
// for every later one.
//
// The daemon has no list of holder users and reads no projects file. It learns
// the holder's user from two facts root made: the launch folder is root's and
// nobody else can write it, so its ctl/ is the folder the launcher made, owned
// by the user the launcher gave it; and the holder unit's control group is the
// one the launcher observed and the registry records. The socket's peer must
// fit both. A sibling holder has the user and not the control group; another
// account has neither.
//
// The walk opens each folder from the instance run folder down to the launch
// folder beneath the one before it, without following a link, and holds every
// one to root's ownership and to no write bit for group or others. ctl/ must
// be a folder of the daemon's group, mode 02750, owned neither by root nor by
// the daemon. Its descriptor is kept for the launch. The socket is pinned in
// it (internal/sockpin) and connected through the pin, so no path of the launch
// folder is ever put into a socket address. Every connection is checked before
// a byte is written: through the kept descriptor, to the first inode, from a
// peer that is not root and not the daemon, whose user owns ctl/ and whose
// control group is the recorded one.
//
// An error names a code and fixed words only: never a path, a user ID or a
// control group, which are the holder's environment and not the daemon's word.

// managedControlSocket is the holder's control socket in its ctl/ folder: the
// holder's own name for it (internal/leadholder/serve.ControlSocket, which a
// test ties it to; the daemon does not import the holder's server).
const managedControlSocket = "control.sock"

// managedAttachSocket is the holder's attach socket in its ctl/ folder.
// A test ties the name to internal/leadholder/serve.AttachSocket.
const managedAttachSocket = "attach.sock"

// launchHolderFolder is the folder of the launch folders below the instance's
// run folder, the launcher's own name (a test ties it to the launcher's
// source); ctl/ in a launch folder is wire.ControlFolderName.
const launchHolderFolder = "holder"

// The defaults of the dial.
const (
	managedDialTimeout = 20 * time.Second
	managedDialRetry   = 100 * time.Millisecond
)

// ctlMode is the mode the launcher gives ctl/: the holder user's, the
// daemon's group, setgid, 02750.
const ctlMode = 0o2750

// singleTry is the key of a context whose dial tries once.
type singleTry struct{}

// withSingleTry marks ctx so that a dial under it tries once: a missing
// control socket fails when the dial opens, and a refused or busy one when it
// connects, without waiting for a retry. The questions whether a lead takes
// messages and whether it takes an interrupt dial this way (see
// sendQuestionBound), and so does the request of an admitted interrupt (see
// interruptCallBound); every other holder call keeps the dial timeout and its
// retries. The mark is the dial's only
// argument beyond the composition's: the daemon passes it through the
// context because the dial function of the view's holders takes no other.
func withSingleTry(ctx context.Context) context.Context {
	return context.WithValue(ctx, singleTry{}, true)
}

// retries reports whether a dial under ctx may try again.
func retries(ctx context.Context) bool {
	once, _ := ctx.Value(singleTry{}).(bool)
	return !once
}

// dialError is a failure of the dial: a code of the drive's list
// (holder-unreachable or holder-peer) and fixed words.
type dialError struct {
	code string
	why  string
}

func (e *dialError) Error() string { return "managed dial: " + e.code + ": " + e.why }

func peerRefused(why string) error { return &dialError{code: codeHolderPeer, why: why} }
func unreachable(why string) error { return &dialError{code: codeDriveHolderUnreachable, why: why} }

// dialCode is the drive's code of a dial's error: holder-peer for a folder or
// peer that is not the launch's, holder-unreachable for anything else.
func dialCode(err error) string {
	var d *dialError
	if errors.As(err, &d) {
		return d.code
	}
	return codeDriveHolderUnreachable
}

// dialConfig is what the dial of a launch is made from. Every member but the
// test seams is the composition's.
type dialConfig struct {
	// Root is the folder the walk starts from: / in production.
	Root string
	// InstanceRun is the layout's run folder of the instances, absolute.
	InstanceRun string
	// Inst16 is the first sixteen hex digits of the instance's authority.
	Inst16 string
	// RootUID is root's user ID (0); DaemonUID and DaemonGID the daemon's own.
	RootUID   uint32
	DaemonUID uint32
	DaemonGID uint32
	// Peers reads a connection's peer.
	Peers peercred.Reader
	// Fstat reads a descriptor's status: unix.Fstat in production.
	Fstat func(fd int, st *unix.Stat_t) error
	// Clock is the time of the retries.
	Clock leadunit.Clock
	// DialTimeout bounds the tries of one connection (20 s), and Retry is the
	// wait between tries while the socket is missing, refused or busy.
	DialTimeout time.Duration
	Retry       time.Duration
}

// holderDial is one launch's way to a pinned socket of its holder.
type holderDial struct {
	cfg    dialConfig
	cgroup string
	socket string

	mu    sync.Mutex
	ctl   int // -1 once closed
	pin   *sockpin.Pin
	id    sockpin.ID
	owner uint32
}

// launchStem is the name of a launch's folders: the holder unit's name without
// its purpose and suffix, after the name parsed as a holder's.
func launchStem(holder string) (string, bool) {
	if _, p, err := unitid.ParseName(holder); err != nil || p != unitid.Holder {
		return "", false
	}
	return strings.TrimSuffix(holder, "-"+string(unitid.Holder)+".service"), true
}

// openHolderDial walks to the launch folder of the holder unit, checks it and
// its ctl/ folder, and pins the control socket, trying again while it is
// missing for at most the dial timeout. cgroup is the control group the
// registry recorded for the holder's observed entry.
func openHolderDial(ctx context.Context, cfg dialConfig, holder, cgroup string) (*holderDial, error) {
	return openHolderSocket(ctx, cfg, holder, cgroup, managedControlSocket)
}

func openHolderSocket(ctx context.Context, cfg dialConfig, holder, cgroup, socket string) (*holderDial, error) {
	if socket != managedControlSocket && socket != managedAttachSocket {
		return nil, unreachable("unknown holder socket")
	}
	stem, ok := launchStem(holder)
	switch {
	case !ok:
		return nil, peerRefused("the holder's name is not a holder unit name")
	case cgroup == "":
		return nil, peerRefused("no control group is recorded for the holder")
	case !cleanAbs(cfg.InstanceRun) || cfg.InstanceRun == "/" || !lowerHex16(cfg.Inst16):
		return nil, unreachable("the dial has no instance run folder")
	case cfg.Peers == nil || cfg.Fstat == nil || cfg.Clock == nil || cfg.DialTimeout <= 0 || cfg.Retry <= 0:
		return nil, unreachable("the dial is not configured")
	}
	parts := append(strings.Split(strings.TrimPrefix(cfg.InstanceRun, "/"), "/"), cfg.Inst16, launchHolderFolder, stem)
	dir, err := unix.Open(cfg.Root, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, unreachable("the walk's root cannot be opened")
	}
	for _, name := range parts {
		next, err := openFolder(dir, name)
		unix.Close(dir)
		if err != nil {
			return nil, err
		}
		if err := cfg.rootsFolder(next); err != nil {
			unix.Close(next)
			return nil, err
		}
		dir = next
	}
	ctl, err := openFolder(dir, wire.ControlFolderName)
	unix.Close(dir)
	if err != nil {
		return nil, err
	}
	h := &holderDial{cfg: cfg, cgroup: cgroup, socket: socket, ctl: ctl}
	if h.owner, err = cfg.ctlOwner(ctl); err != nil {
		unix.Close(ctl)
		return nil, err
	}
	deadline := cfg.Clock.Now().Add(cfg.DialTimeout)
	for {
		p, err := sockpin.Open(ctl, socket)
		switch {
		case err == nil:
			h.pin, h.id = p, p.ID()
			return h, nil
		case errors.Is(err, sockpin.ErrLink), errors.Is(err, sockpin.ErrNotSocket):
			unix.Close(ctl)
			return nil, peerRefused("the control socket is not a socket of ctl/")
		case !errors.Is(err, sockpin.ErrNotExist):
			unix.Close(ctl)
			return nil, unreachable("the control socket cannot be pinned")
		case !retries(ctx):
			unix.Close(ctl)
			return nil, unreachable("no control socket")
		}
		if err := h.wait(ctx, deadline); err != nil {
			unix.Close(ctl)
			return nil, unreachable("no control socket within the dial timeout")
		}
	}
}

// openFolder opens one folder beneath dir without following a link. A link
// or an entry that is not a folder is holder-peer; a missing one is
// holder-unreachable.
func openFolder(dir int, name string) (int, error) {
	for {
		fd, err := unix.Openat(dir, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		switch err {
		case nil:
			return fd, nil
		case unix.EINTR:
			continue
		case unix.ENOENT:
			return -1, unreachable("a folder of the launch is missing")
		case unix.ELOOP, unix.ENOTDIR:
			return -1, peerRefused("a folder on the way to the launch is a link or not a folder")
		}
		return -1, unreachable("a folder of the launch cannot be opened")
	}
}

// rootsFolder holds a folder of the walk to root's ownership and to no write
// bit for group or others.
func (c dialConfig) rootsFolder(fd int) error {
	var st unix.Stat_t
	if err := c.Fstat(fd, &st); err != nil {
		return unreachable("a folder of the launch cannot be read")
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Uid != c.RootUID || st.Mode&0o022 != 0 {
		return peerRefused("a folder on the way to the launch is not root's alone")
	}
	return nil
}

// ctlOwner checks ctl/ and returns its owner: the holder user the launcher
// gave it.
func (c dialConfig) ctlOwner(fd int) (uint32, error) {
	var st unix.Stat_t
	if err := c.Fstat(fd, &st); err != nil {
		return 0, unreachable("ctl/ cannot be read")
	}
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR, st.Mode&0o7777 != ctlMode, st.Gid != c.DaemonGID:
		return 0, peerRefused("ctl/ is not a folder of the daemon's group with mode 02750")
	case st.Uid == c.RootUID, st.Uid == c.DaemonUID:
		return 0, peerRefused("ctl/ is owned by root or by the daemon")
	}
	return st.Uid, nil
}

// wait sleeps one retry on the clock, or fails when the deadline has passed or
// ctx ended.
func (h *holderDial) wait(ctx context.Context, deadline time.Time) error {
	left := deadline.Sub(h.cfg.Clock.Now())
	if left <= 0 {
		return context.DeadlineExceeded
	}
	return h.cfg.Clock.Sleep(ctx, min(h.cfg.Retry, left))
}

// Dial opens one connection to the holder's pinned socket: through the kept
// ctl/ descriptor, to the inode pinned first, and returns it only after the
// peer check, before any byte is written. A refused or busy socket is tried
// again for at most the dial timeout, and not at all under withSingleTry.
func (h *holderDial) Dial(ctx context.Context) (net.Conn, error) {
	deadline := h.cfg.Clock.Now().Add(h.cfg.DialTimeout)
	for {
		conn, retry, err := h.dialOnce()
		if err == nil || !retry || !retries(ctx) {
			return conn, err
		}
		if werr := h.wait(ctx, deadline); werr != nil {
			return nil, err
		}
	}
}

// dialOnce is one try. retry says a later try may succeed.
func (h *holderDial) dialOnce() (conn net.Conn, retry bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctl < 0 {
		return nil, false, unreachable("the launch's dial is closed")
	}
	p, err := sockpin.OpenExpect(h.ctl, h.socket, h.id)
	switch {
	case errors.Is(err, sockpin.ErrNotExist):
		return nil, true, unreachable("the control socket is gone")
	case errors.Is(err, sockpin.ErrOtherInode), errors.Is(err, sockpin.ErrLink), errors.Is(err, sockpin.ErrNotSocket):
		return nil, false, peerRefused("the control socket is not the one pinned first")
	case err != nil:
		return nil, false, unreachable("the control socket cannot be pinned")
	}
	fd, err := p.Connect()
	p.Close()
	switch {
	case errors.Is(err, sockpin.ErrRefused), errors.Is(err, sockpin.ErrBusy):
		return nil, true, unreachable("the control socket refused the connection")
	case err != nil:
		return nil, false, unreachable("the control socket cannot be connected")
	}
	f := os.NewFile(uintptr(fd), "holder-control")
	conn, err = net.FileConn(f)
	f.Close()
	if err != nil {
		return nil, false, unreachable("the connection cannot be used")
	}
	if err := h.checkPeer(conn); err != nil {
		conn.Close()
		return nil, false, err
	}
	return conn, false, nil
}

// checkPeer is the peer check of a connection: not root, not the daemon, the
// owner of ctl/, in the recorded control group.
func (h *holderDial) checkPeer(conn net.Conn) error {
	peer, err := h.cfg.Peers.Read(conn)
	if err != nil {
		return peerRefused("the connection's peer cannot be read")
	}
	defer peer.Close()
	switch uid := peer.UID(); {
	case uid == h.cfg.RootUID, uid == h.cfg.DaemonUID:
		return peerRefused("the peer is root or the daemon")
	case uid != h.owner:
		return peerRefused("the peer is not the owner of ctl/")
	}
	cg, err := peer.Cgroup()
	if err != nil || cg != h.cgroup {
		return peerRefused("the peer is not in the holder's recorded control group")
	}
	return nil
}

// Close closes the kept descriptor and the pin. A second Close does nothing.
func (h *holderDial) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctl < 0 {
		return nil
	}
	if h.pin != nil {
		h.pin.Close()
	}
	err := unix.Close(h.ctl)
	h.ctl = -1
	return err
}

func lowerHex16(s string) bool {
	if len(s) != 16 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}
