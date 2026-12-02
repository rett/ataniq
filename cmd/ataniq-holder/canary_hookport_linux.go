//go:build linux && ataniq_canary

package main

// The hook port of canary mode. With a hook build (canaryDeps.hookBuild) the
// step hook-port opens the holder's scratch port in the folder hookport of
// --runtime-dir, a holder path, on the holder's own control group. Once the
// service's listeners exist the holder installs its filter and serves the
// port in a goroutine of its own. A filter failure turns the port off, an
// early end of serving is logged, and the agent goes on. The port is
// invalidated on every path. No production code supplies a hook build yet, so
// a real canary start skips the step, opens no folder, installs no filter and
// serves nothing.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/agentsession"
	"ataniq/internal/agentsession/hookwire"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/pack"
)

// hookFolderName is the hook port's folder in --runtime-dir. The name is
// fixed: the hook helper dials /ataniq/hookport/port inside the sandbox, where
// a later profile binds this folder (this one binds nothing).
const hookFolderName = "hookport"

// hookWait bounds how long finish waits for the serving goroutine once the
// port is invalidated.
const hookWait = 2 * time.Second

// The state events of the hook port and their reasons.
const (
	hookStateOff         = "hook-port-off"
	hookStateEnded       = "hook-port-ended"
	hookReasonNoFilter   = "filter-unavailable"
	hookReasonServeEnded = "serve-ended"
)

// hookBuild is what the selected build gives the hook port: its hook table,
// the form of its session identities and its decoder (hookport.Config).
type hookBuild struct {
	table  hookwire.Table
	form   agentsession.IDForm
	decode func(pack.HookRow, hookwire.Request, []byte) (agentsession.HookReport, string, error)
}

// errHookFilter marks a hookServe error that says the holder filter could not
// be installed.
var errHookFilter = errors.New("the holder filter cannot be installed")

// serveHookPort is hookServe's default: the holder's process-wide filter, then
// the port until ctx ends.
func serveHookPort(ctx context.Context, a *hookport.Attempt) error {
	f, err := hookport.InstallFilter()
	if err != nil {
		return fmt.Errorf("%w: %w", errHookFilter, err)
	}
	return a.Serve(ctx, f)
}

// newHookPorts is the start sequence's opener of the hook port, or nil when
// the build supplies no hook table and decoder.
func (m *canaryMode) newHookPorts() *canaryHookPorts {
	if m.d.canary.hookBuild == nil {
		return nil
	}
	return &canaryHookPorts{
		in: m.in, runtimeDir: m.cfg.runtimeDir, build: m.d.canary.hookBuild,
		peers: m.d.canary.hookPeers, invalidated: m.d.canary.hookInvalidated,
	}
}

// canaryHookPorts opens the hook port of the one attempt of this holder
// (sandboxstart.HookPorts).
type canaryHookPorts struct {
	// in are the vetted inputs; runtimeDir is --runtime-dir.
	in          sandboxstart.Inputs
	runtimeDir  string
	build       *hookBuild
	peers       hookport.PeerReader
	invalidated func(error)

	mu    sync.Mutex
	asked bool
	port  *canaryHookPort
}

// folder is the hook port's folder.
func (h *canaryHookPorts) folder() string { return filepath.Join(h.runtimeDir, hookFolderName) }

// Open opens the port for the request of this holder's launch: the vetted
// inputs' project, layout role and roots, and the holder's own uid and gid. A
// second call is refused. The group is the holder's own, read from the
// kernel; nothing of the request feeds it.
func (h *canaryHookPorts) Open(_ context.Context, req sandboxstart.HookPortRequest) (sandboxstart.HookPort, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.asked {
		return nil, errors.New("the holder opens one hook port: it was asked already")
	}
	h.asked = true
	switch {
	case h.build == nil:
		return nil, errors.New("the build gives no hook table and decoder")
	case req.Project != h.in.Project, req.LayoutRole != h.in.LayoutRole, req.RuntimeRoot != h.in.RuntimeRoot, req.StateRoot != h.in.StateRoot:
		return nil, errors.New("the hook port request is not for this holder's launch")
	case req.UID != uint32(os.Geteuid()) || req.GID != uint32(os.Getegid()):
		return nil, errors.New("the hook port request is not for the holder's own uid and gid, the only ones the scratch rule admits")
	}
	group, err := hookport.SelfGroup(h.peers)
	if err != nil {
		return nil, err
	}
	if err := freshHookFolder(h.runtimeDir); err != nil {
		return nil, err
	}
	a, err := hookport.OpenScratch(h.folder(), hookport.Config{
		Group: group, Table: h.build.table, SessionForm: h.build.form, Decode: h.build.decode, Peers: h.peers,
	})
	if err != nil {
		return nil, errors.Join(err, removeHookFolder(h.runtimeDir))
	}
	h.port = &canaryHookPort{attempt: a, runtimeDir: h.runtimeDir, invalidated: h.invalidated}
	return h.port, nil
}

// canaryHookPort is the attempt's port with the folder the holder made for it.
type canaryHookPort struct {
	attempt     *hookport.Attempt
	runtimeDir  string
	invalidated func(error)

	once sync.Once
}

func (p *canaryHookPort) Folder() string { return p.attempt.Folder() }

// Invalidate ends the attempt's port and removes the folder the holder made;
// a folder that holds an entry that is not the holder's stays, and the error
// says so. A second call does nothing and returns nil.
func (p *canaryHookPort) Invalidate() error {
	var err error
	p.once.Do(func() {
		err = errors.Join(p.attempt.Invalidate(), removeHookFolder(p.runtimeDir))
		if p.invalidated != nil {
			p.invalidated(err)
		}
	})
	return err
}

// freshHookFolder makes the hook folder in the runtime folder, mode 0700 and
// the holder's. A leftover of an earlier holder of the role (the role lock
// keeps any other away) is removed first only when it is a real folder of the
// holder's, mode 0700, that holds nothing or one port that is a socket of the
// holder's; any other leftover is refused and left.
func freshHookFolder(runtimeDir string) error {
	const dirOpen = unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_RDONLY
	rfd, err := unix.Open(runtimeDir, dirOpen, 0)
	if err != nil {
		return fmt.Errorf("the runtime folder, for the hook folder: %w", err)
	}
	defer unix.Close(rfd)
	var st unix.Stat_t
	switch err := unix.Fstatat(rfd, hookFolderName, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, unix.ENOENT):
	case err != nil:
		return fmt.Errorf("the hook folder cannot be examined: %w", err)
	default:
		if err := removeLeftover(rfd, &st); err != nil {
			return err
		}
	}
	if err := unix.Mkdirat(rfd, hookFolderName, 0o700); err != nil {
		return fmt.Errorf("the hook folder cannot be made: %w", err)
	}
	hfd, err := unix.Openat(rfd, hookFolderName, dirOpen, 0)
	if err != nil {
		return fmt.Errorf("the hook folder cannot be opened: %w", err)
	}
	defer unix.Close(hfd)
	// The umask may have taken bits away; the mode is set exactly.
	if err := unix.Fchmod(hfd, 0o700); err != nil {
		return fmt.Errorf("the hook folder's mode cannot be set: %w", err)
	}
	if err := unix.Fstat(hfd, &st); err != nil || int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0o700 {
		return errors.New("the hook folder made is not the holder's with mode 0700")
	}
	return nil
}

// leftoverText is the refusal of a leftover hook folder that is not an earlier
// holder's.
const leftoverText = "a leftover hook folder in the runtime folder is not an empty hook folder of the holder's (mode 0700, nothing in it but the holder's socket port): it is left"

// removeLeftover removes the leftover hook folder st in the runtime folder
// rfd, if it is an earlier holder's.
func removeLeftover(rfd int, st *unix.Stat_t) error {
	if st.Mode&unix.S_IFMT != unix.S_IFDIR || int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0o700 {
		return errors.New(leftoverText)
	}
	hfd, err := unix.Openat(rfd, hookFolderName, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("the leftover hook folder cannot be opened: %w", err)
	}
	dir := os.NewFile(uintptr(hfd), hookFolderName)
	defer dir.Close()
	var again unix.Stat_t
	if err := unix.Fstat(hfd, &again); err != nil || again.Dev != st.Dev || again.Ino != st.Ino {
		return errors.New("the leftover hook folder changed while it was examined: it is left")
	}
	names, err := dir.Readdirnames(2)
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("the leftover hook folder cannot be read: %w", err)
	}
	switch {
	case len(names) == 0:
	case len(names) == 1 && names[0] == "port":
		var port unix.Stat_t
		if err := unix.Fstatat(hfd, "port", &port, unix.AT_SYMLINK_NOFOLLOW); err != nil ||
			port.Mode&unix.S_IFMT != unix.S_IFSOCK || int(port.Uid) != os.Geteuid() {
			return errors.New(leftoverText)
		}
		if err := unix.Unlinkat(hfd, "port", 0); err != nil {
			return fmt.Errorf("the leftover socket cannot be removed: %w", err)
		}
	default:
		return errors.New(leftoverText)
	}
	if err := unix.Unlinkat(rfd, hookFolderName, unix.AT_REMOVEDIR); err != nil {
		return fmt.Errorf("the leftover hook folder cannot be removed: %w", err)
	}
	return nil
}

// removeHookFolder removes the hook folder, which the port has emptied. One
// that holds an entry is left, and the error says so; one that is gone is not
// an error.
func removeHookFolder(runtimeDir string) error {
	rfd, err := unix.Open(runtimeDir, unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_RDONLY, 0)
	if err != nil {
		return fmt.Errorf("the runtime folder, to remove the hook folder: %w", err)
	}
	defer unix.Close(rfd)
	switch err := unix.Unlinkat(rfd, hookFolderName, unix.AT_REMOVEDIR); {
	case err == nil, errors.Is(err, unix.ENOENT):
		return nil
	case errors.Is(err, unix.ENOTEMPTY), errors.Is(err, unix.EEXIST):
		return errors.New("the hook folder holds an entry that is not the holder's socket: it is left")
	default:
		return fmt.Errorf("the hook folder cannot be removed: %w", err)
	}
}

// takeHookPort keeps the port the start handed over. A port that is not the
// one this holder's opener made is invalidated and refused.
func (m *canaryMode) takeHookPort(p sandboxstart.HookPort) error {
	if p == nil {
		return nil
	}
	mine, ok := p.(*canaryHookPort)
	if !ok || m.hookPorts == nil || mine != m.hookPorts.port {
		_ = p.Invalidate()
		return errors.New("the start of the sandbox returned a hook port that is not the holder's")
	}
	m.hookPort = mine
	return nil
}

// dropHookPort invalidates the port a refused start had handed over.
func (m *canaryMode) dropHookPort(out holderOut) {
	if m.hookPort == nil {
		return
	}
	if err := m.hookPort.Invalidate(); err != nil {
		out.line("the hook port: %s", diagnostic(err.Error()))
	}
}

// listenersReady serves the hook port, once the service has made its attach
// and control listeners: the filter that hookServe installs comes after every
// listener of the holder. Without a port it does nothing.
func (m *canaryMode) listenersReady() {
	if m.hookPort == nil {
		return
	}
	serveFn := m.d.canary.hookServe
	if serveFn == nil {
		serveFn = serveHookPort
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.hookCancel = cancel
	m.hookDone = make(chan struct{})
	go func() {
		defer close(m.hookDone)
		m.hookEnded(serveFn(ctx, m.hookPort.attempt))
	}()
}

// hookEnded handles the end of serving while the holder is not finishing:
// the port is invalidated, the event says why, one line says so, and the
// agent goes on.
func (m *canaryMode) hookEnded(err error) {
	m.hookMu.Lock()
	finishing := m.hookFinishing
	m.hookMu.Unlock()
	if finishing {
		return
	}
	out := holderOut{m.d.stderr}
	ierr := m.hookPort.Invalidate()
	note := ""
	if ierr != nil {
		note = "; " + diagnostic(ierr.Error())
	}
	fields := eventlog.Fields{Role: m.cfg.role, Epoch: m.epoch}
	if errors.Is(err, errHookFilter) {
		fields.State, fields.Reason = hookStateOff, hookReasonNoFilter
		_ = m.log.Append(eventlog.KindHolder, eventlog.EventState, fields)
		out.line("the hook port is off: %s; the agent goes on without it%s", diagnostic(err.Error()), note)
		return
	}
	reason := m.hookPort.attempt.Snapshot().End.Reason
	if reason == "" {
		reason = hookReasonServeEnded
	}
	fields.State, fields.Reason = hookStateEnded, reason
	_ = m.log.Append(eventlog.KindHolder, eventlog.EventState, fields)
	what := "it returned"
	if err != nil {
		what = diagnostic(err.Error())
	}
	out.line("the hook port stopped serving (%s: %s): hook observations after it are lost; the agent goes on%s", reason, what, note)
}

// finishHook ends the serving goroutine and invalidates the port once, folder
// included, whatever happened before.
func (m *canaryMode) finishHook() {
	if m.hookPort == nil {
		return
	}
	m.hookMu.Lock()
	m.hookFinishing = true
	m.hookMu.Unlock()
	if m.hookCancel != nil {
		m.hookCancel()
	}
	out := holderOut{m.d.stderr}
	if err := m.hookPort.Invalidate(); err != nil {
		out.line("the hook port: %s", diagnostic(err.Error()))
	}
	if m.hookDone == nil {
		return
	}
	t := time.NewTimer(hookWait)
	defer t.Stop()
	select {
	case <-m.hookDone:
	case <-t.C:
		out.line("the hook port: its serving did not end in %s", hookWait)
	}
}
