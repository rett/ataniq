//go:build linux

package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"ataniq/internal/peercred"
)

// The desk's local socket is made by the system manager, not by the daemon:
// the daemon takes the descriptor that systemd passes in under the name
// "ataniq-desk", checks the descriptor and the socket's folder, and only then
// serves it. It never looks up the socket's path, in a folder it cannot
// search.
// Nothing here binds, listens, creates, changes the mode or owner of, or
// removes a file.

const (
	// deskFDName is the name of the inherited descriptor
	// (FileDescriptorName= of the socket unit).
	deskFDName = "ataniq-desk"
	// listenFDsStart is SD_LISTEN_FDS_START, the first inherited descriptor.
	listenFDsStart = 3
	// maxListenFDs bounds LISTEN_FDS.
	maxListenFDs = 16

	// deskFolderMode is the exact permission bits of the socket's folder.
	// The socket's own mode (0660) is the system manager's and is not read
	// here: see [checkDeskSocket].
	deskFolderMode = 0o750
)

// inheritedFD finds the descriptor of the given name in the socket-activation
// environment of the process: LISTEN_PID must be the process's own, LISTEN_FDS
// a canonical decimal from 1 to 16, and LISTEN_FDNAMES must hold exactly that
// many colon-separated names, the wanted name once. The descriptor is 3 and
// the name's index. It changes nothing: the environment stays as it was, for
// the caller that takes more than one descriptor and then unsets the
// variables. The name is a parameter so that the admin socket can reuse it.
func inheritedFD(sys deskSys, name string) (int, error) {
	pidText, ok := sys.LookupEnv("LISTEN_PID")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_PID is not set")
	}
	if pid, ok := parseCanonicalUint(pidText, 1, 1<<31-1); !ok || int(pid) != sys.Getpid() {
		return 0, errors.New("clientapi: LISTEN_PID is not this process's ID")
	}
	fdsText, ok := sys.LookupEnv("LISTEN_FDS")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_FDS is not set")
	}
	n, ok := parseCanonicalUint(fdsText, 1, maxListenFDs)
	if !ok {
		return 0, fmt.Errorf("clientapi: LISTEN_FDS is not a canonical decimal from 1 to %d", maxListenFDs)
	}
	namesText, ok := sys.LookupEnv("LISTEN_FDNAMES")
	if !ok {
		return 0, errors.New("clientapi: LISTEN_FDNAMES is not set")
	}
	names := strings.Split(namesText, ":")
	if uint64(len(names)) != n {
		return 0, errors.New("clientapi: LISTEN_FDNAMES does not hold one name per descriptor")
	}
	index := -1
	for i, got := range names {
		if got != name {
			continue
		}
		if index >= 0 {
			return 0, fmt.Errorf("clientapi: the descriptor name %q appears twice", name)
		}
		index = i
	}
	if index < 0 {
		return 0, fmt.Errorf("clientapi: no inherited descriptor is named %q", name)
	}
	return listenFDsStart + index, nil
}

// checkDeskSocket checks the inherited descriptor and the folder of the path
// it is bound to, all through the seam and before any accept: the descriptor
// is a socket that root made (the system manager's), a listening Unix stream
// socket whose address is the pathname socketPath; its folder is a real folder
// owned by root, in group deskGID, with mode exactly 0750; and every folder
// above that is a real folder owned by root that group and others cannot
// write.
//
// The socket's path itself is never looked up. The layout keeps the daemon out
// of the desk group, so it cannot search the folder (root, the desk group,
// 0750) and a lookup of the path would fail on a correctly made host. The
// descriptor stands for the path instead: its own answers come from the
// kernel's socket, not from a name. The owner, group and mode of the path are
// the system manager's (SocketUser=, SocketGroup=, SocketMode= of the socket
// unit) and are checked as root by the host's account kits.
func checkDeskSocket(sys deskSys, fd int, socketPath string, deskGID uint32) error {
	if deskGID == 0 {
		return errors.New("clientapi: the desk group is 0")
	}
	if err := checkInheritedSocket(sys, fd, socketPath, "desk"); err != nil {
		return err
	}
	dir := filepath.Dir(socketPath)
	folder, err := sys.Lstat(dir)
	switch {
	case err != nil:
		return err
	case !folder.isType(unix.S_IFDIR):
		return fmt.Errorf("clientapi: %s is not a real folder", dir)
	case folder.UID != 0:
		return fmt.Errorf("clientapi: %s is not owned by root", dir)
	case folder.GID != deskGID:
		return fmt.Errorf("clientapi: %s is not in the desk group", dir)
	case folder.perm() != deskFolderMode:
		return fmt.Errorf("clientapi: %s has mode %04o, not %04o", dir, folder.perm(), deskFolderMode)
	}
	if dir == "/" {
		return nil
	}
	return checkRootAncestors(sys, filepath.Dir(dir))
}

// takeDeskSocket takes the descriptor named name from the environment,
// checks it as [checkDeskSocket] does, and only then builds the listener on a
// duplicate of it and closes the original. A refusal leaves the descriptor as
// it was and makes no listener. The returned listener never unlinks the
// root-made path.
func takeDeskSocket(sys deskSys, name, socketPath string, deskGID uint32) (net.Listener, error) {
	return takeInherited(sys, name, func(fd int) error { return checkDeskSocket(sys, fd, socketPath, deskGID) })
}

// takeInherited takes the descriptor named name from the environment, runs
// check on it, and only then builds the listener on a duplicate of it and
// closes the original. A refusal leaves the descriptor as it was and makes no
// listener. The returned listener never unlinks the root-made path. The desk
// socket and the admin socket share it.
func takeInherited(sys deskSys, name string, check func(fd int) error) (net.Listener, error) {
	fd, err := inheritedFD(sys, name)
	if err != nil {
		return nil, err
	}
	if err := check(fd); err != nil {
		return nil, err
	}
	f := sys.NewFile(fd, name)
	if f == nil {
		return nil, errors.New("clientapi: the inherited descriptor cannot be taken")
	}
	l, err := sys.FileListener(f)
	f.Close()
	if err != nil {
		return nil, fmt.Errorf("clientapi: the inherited descriptor is not a usable listener: %w", err)
	}
	return l, nil
}

// checkInheritedSocket is the part of the checks of an inherited descriptor
// that the desk socket and the admin socket share, all through the seam: the
// expected path is clean, absolute and fits a Unix socket address; the
// descriptor is a socket whose own inode root owns (the system manager made
// it: a socket the daemon made itself is not root's); it is a listening Unix
// stream socket; and its address is exactly that pathname. The descriptor's
// own mode is never judged: the kernel reports its own bits for a socket
// descriptor, not the mode of the path. role ("desk" or "admin") names the
// socket in the errors.
func checkInheritedSocket(sys deskSys, fd int, socketPath, role string) error {
	if !filepath.IsAbs(socketPath) || filepath.Clean(socketPath) != socketPath || socketPath == "/" {
		return fmt.Errorf("clientapi: the %s socket path %q is not a clean absolute path", role, socketPath)
	}
	if err := checkPathLen(socketPath); err != nil {
		return err
	}
	st, err := sys.FstatFD(fd)
	switch {
	case err != nil:
		return err
	case !st.isType(unix.S_IFSOCK):
		return errors.New("clientapi: the inherited descriptor is not a socket")
	case st.UID != 0:
		// The socket's own inode belongs to the process that made it: the
		// system manager is root, a socket the daemon made itself is not.
		return errors.New("clientapi: the inherited socket was not made by root")
	}
	for _, want := range []struct {
		opt  int
		val  int
		what string
	}{
		{unix.SO_DOMAIN, unix.AF_UNIX, "a Unix-domain socket"},
		{unix.SO_TYPE, unix.SOCK_STREAM, "a stream socket"},
		{unix.SO_ACCEPTCONN, 1, "a listening socket"},
	} {
		got, err := sys.SockInt(fd, want.opt)
		if err != nil {
			return err
		}
		if got != want.val {
			return fmt.Errorf("clientapi: the inherited descriptor is not %s", want.what)
		}
	}
	name, err := sys.SockName(fd)
	switch {
	case err != nil:
		return err
	case name == "":
		return errors.New("clientapi: the inherited socket has no address")
	case !strings.HasPrefix(name, "/"):
		return errors.New("clientapi: the inherited socket has an abstract address")
	case len(name) > maxSocketPath:
		return errors.New("clientapi: the inherited socket's address is too long")
	case name != socketPath:
		return fmt.Errorf("clientapi: the inherited socket is not bound to the %s socket path", role)
	}
	return nil
}

// The roles of the accounts that the daemon refuses at the desk, besides root:
// the daemon's own account, the home account, the holder, a project's workload
// account, and any other account that runs lead processes.
const (
	ServiceDaemon   = "daemon"
	ServiceHome     = "home"
	ServiceHolder   = "holder"
	ServiceWorkload = "workload"
	ServiceLead     = "lead"
)

func validServiceRole(role string) bool {
	switch role {
	case ServiceDaemon, ServiceHome, ServiceHolder, ServiceWorkload, ServiceLead:
		return true
	}
	return false
}

// DeskOptions configure [ListenDesk]. There is no bind path: the desk socket
// is made by the system manager and only inherited.
type DeskOptions struct {
	// Authority is the instance authority, exactly 64 lower-case hex digits.
	// It is the Issuer of every desk principal, and the only source of an
	// issuer: the map file carries none.
	Authority string
	// MapPath is the root-owned desk principal map, such as the host's
	// /etc/ataniq/desks, and DaemonGID the group it must have.
	MapPath   string
	DaemonGID uint32
	// SocketPath is the path of the desk socket that the system manager
	// made, folder plus "desk.sock", and DeskGID the group that owns it and
	// its folder. The inherited descriptor must be bound to exactly this
	// path; the path itself is never looked up (see the package
	// documentation).
	SocketPath string
	DeskGID    uint32
	// ServiceUIDs maps the UID of every account of the managed layout that
	// must never be admitted as a desk to its role, one of [ServiceDaemon],
	// [ServiceHome], [ServiceHolder], [ServiceWorkload] and [ServiceLead]
	// (any account that runs lead processes besides the workload accounts).
	// The process's own effective UID is always a daemon, listed or not. A
	// map entry that names any of these UIDs, or UID 0, refuses the listener.
	ServiceUIDs map[uint32]string
	// Peer reads each peer's credentials; nil means [peercred.New], which
	// refuses a kernel without a pidfd.
	Peer peercred.Reader
	// OnRefused, when set, is called for each refused connection with the
	// peer's UID (0 when it could not be read) and the reason: "peer-error",
	// "root", "service:" and the role, or "unmapped". It runs in the accept
	// loop; a panic in it is dropped.
	OnRefused func(uid uint32, reason string)
}

// validAuthority reports whether s is exactly 64 lower-case hex digits.
func validAuthority(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// ListenDesk serves the desk's local ingress: the socket that the system
// manager made and passed in under the name "ataniq-desk" (see the Desk
// ingress section of the package documentation). It reads the desk principal
// map once, takes and checks the inherited descriptor, and returns a listener
// that has not accepted anything yet; [DeskListener.Serve] does. It never
// binds, creates, changes or removes a file, never starts a managed lead, and
// leaves the activation variables in the environment.
//
// It refuses a nil handler, a gate that is nil (desk streams always have
// kinds), a ResolvePrincipal in mopts (the listener supplies it), an
// authority that is not 64 lower-case hex digits, a role of ServiceUIDs that
// is not in the closed set, and a map entry whose UID is 0, the process's
// effective UID or a key of ServiceUIDs. A map with no entry is
// [ErrNoDesks]. Nothing is made when it refuses.
func ListenDesk(h ManagedHandler, mopts ManagedOptions, opts DeskOptions) (*DeskListener, error) {
	return listenDesk(realSys{}, h, mopts, opts)
}

func listenDesk(sys deskSys, h ManagedHandler, mopts ManagedOptions, opts DeskOptions) (*DeskListener, error) {
	switch {
	case h == nil:
		return nil, errors.New("clientapi: the desk listener needs a handler")
	case mopts.ResolvePrincipal != nil:
		return nil, errors.New("clientapi: the desk listener supplies ResolvePrincipal itself")
	case mopts.Gate == nil:
		return nil, errors.New("clientapi: the desk listener needs a control gate")
	case !validAuthority(opts.Authority):
		return nil, errors.New("clientapi: the authority is not 64 lower-case hex digits")
	}
	service := map[uint32]string{}
	for uid, role := range opts.ServiceUIDs {
		if !validServiceRole(role) {
			return nil, fmt.Errorf("clientapi: the service role %q of UID %d is not known", role, uid)
		}
		service[uid] = role
	}
	euid := sys.Geteuid()
	service[euid] = ServiceDaemon
	dm, err := readDeskMap(sys, opts.MapPath, opts.DaemonGID)
	if err != nil {
		return nil, err
	}
	for _, e := range dm.entries {
		if e.UID == 0 {
			return nil, errors.New("clientapi: the desk map names UID 0")
		}
		if role, ok := service[e.UID]; ok {
			return nil, fmt.Errorf("clientapi: the desk map names UID %d, which is a %s account", e.UID, role)
		}
	}
	l, err := takeDeskSocket(sys, deskFDName, opts.SocketPath, opts.DeskGID)
	if err != nil {
		return nil, err
	}
	peer := opts.Peer
	if peer == nil {
		peer = peercred.New()
	}
	d := &DeskListener{l: l, dm: dm, authority: opts.Authority, service: service, peer: peer, onRefused: opts.OnRefused, greet: sys.SendGreeting}
	mopts.ResolvePrincipal = d.resolve
	d.m = NewManagedServer(deskHandler{h}, mopts)
	return d, nil
}

// The root pairing ceremony and the owner's scratch extension have no
// operations on the desk socket, even if an inner handler offers them.
type deskHandler struct{ ManagedHandler }

func (h deskHandler) Capabilities(ctx context.Context) (TargetCapabilities, error) {
	caps, err := h.ManagedHandler.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	out := make(TargetCapabilities, len(caps))
	for target, ops := range caps {
		allowed := make([]string, 0, len(ops))
		for _, op := range ops {
			if !strings.HasPrefix(op, "owner.") {
				allowed = append(allowed, op)
			}
		}
		out[target] = allowed
	}
	return out, nil
}

func (h deskHandler) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *ErrorBody) {
	if strings.HasPrefix(op, "owner.") {
		return nil, &ErrorBody{Code: CodeForbidden, Message: msgForbidden}
	}
	return h.ManagedHandler.HandleManaged(ctx, target, op, params)
}

func (h deskHandler) RecoverReceipt(ctx context.Context, target, op string, params json.RawMessage) *Admitted {
	if strings.HasPrefix(op, "owner.") {
		return nil
	}
	if r, ok := h.ManagedHandler.(ReceiptReader); ok {
		return r.RecoverReceipt(ctx, target, op, params)
	}
	return nil
}

func (h deskHandler) RefuseSend(ctx context.Context, target string, params json.RawMessage) *ErrorBody {
	if r, ok := h.ManagedHandler.(SendRefuser); ok {
		return r.RefuseSend(ctx, target, params)
	}
	return nil
}
