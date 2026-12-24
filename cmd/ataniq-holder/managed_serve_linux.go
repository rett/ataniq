//go:build linux

package main

// What the managed holder does after the release seam (N7 2.6, 5.3, 5.4, 6
// and 7). The untagged and canary builds fill neither seam (both are nil), so
// runManaged ends there in managed-not-ready before the handoff. The dev launch
// build fills both in devlaunch_linux.go and gets, after the handoff:
//
//   - the setup (managed-setup): the event log and the state file in state/,
//     the release value (refused managed-not-ready when it is a nil value), the
//     session over the handed terminal, the attach and control service with
//     the launch's binding and secret, start.sock in the hook folder, the
//     canary of assertion 3 and the holder's filter, in that order;
//   - the open rule: start.sock hands off no connection before an agreement
//     (or a proof, when proofOpensStart says so);
//   - the start: RunHolder over the link and the status, then serving until
//     the terminal ends or a stop comes (released; serve-ended when the
//     service ends by itself) or until the refused phase was served
//     (start-refused).
//
// The secret is in the handoff's array and the service's private copy, and
// nowhere else. The holder creates no child and executes nothing.

import (
	"context"
	"errors"
	"net"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/startwire"
)

// managedRelease is the release seam: what a build that can release a
// managed start gives the start sequence. The untagged and canary builds
// assign it nowhere, so it is nil there and runManaged ends in
// managed-not-ready. The dev launch build fills it in devlaunch_linux.go with
// the dev-local release; after G-12 the signed go fills it.
var managedRelease func(releaseContext) sandboxstart.Releaser

// proofOpensStart, when set and true for the installed activation record,
// lets the daemon's verified proof alone open start.sock when no spec is
// expected. Only the dev launch build fills it, for a waiver listing pk4-client.
var proofOpensStart func(activation.Verified) bool

// releaseContext is what the release seam is given to make its value. It
// carries no secret.
type releaseContext struct {
	capture    startRefusal
	Record     launchrec.Verified
	Activation activation.Verified
	// HostRoot is the managed root, "/" in production.
	HostRoot string
	Log      *eventlog.Log
	// JudgedServed returns once an authenticated status answer carrying the
	// phase judged was written in full, or with ctx's error.
	JudgedServed func(context.Context) error
	// Load reads the installed activation record again, through the managed
	// mode's own seam; nil is activation.Load.
	Load func() activation.State
}

// managedServer is what the holder uses of the attach and control service;
// Record is for the optional parts of the session (partServer).
type managedServer interface {
	Serve() error
	Close() error
	SetStart(holderwire.StartStatus) error
	Record(net.Conn) error
}

// The terminal's first size, the role lock's name in state/, and the longest
// the holder serves a refused start.
const (
	managedCols      = 80
	managedRows      = 24
	managedRoleLock  = "role.lock"
	refusedServeWait = 30 * time.Second
)

// The bounds of the end of a released start; managedStreamWait is for a terminal
// that still lives, and the others are for one that has ended. An ordinary stop
// ends the workload first and signals the holder second, so the stop time can
// start to run at any moment of the others. Two limits set the stop time, and
// SIGKILL follows each: the unit's TimeoutStopSec (leadunit.FixedProperties)
// when systemd stops the unit, and leadlifecycle.TermWait when the daemon does.
// Both are 2 s today.
const (
	// serveReturnWait is the longest the holder waits, once the terminal has
	// ended, for the session to be done (its final record is written) and for
	// the service to return, which it does once each viewer has taken the Exit
	// frame, and once the control answers that it owes are given, for at most
	// 250 ms (answerWait of internal/leadholder/serve) beside the viewers' time.
	// The time begins when the session is done, or at a stop signal that
	// comes between the terminal's end and that. So it takes at most 750 ms of
	// the stop time. The two waits of startEndWait take at most 200 ms more. The
	// rest is left for the closes, and for a final record that is still not
	// written.
	serveReturnWait = 750 * time.Millisecond
	// startEndWait is the longest the holder waits, each time, for the line
	// start-end of the event log. Once the terminal has ended it waits before it
	// closes the starter's connection, because that close loses an End that has
	// not been read. In every case it waits after the session is closed, for an
	// End that was read and is not logged yet. A starter may never send its End.
	startEndWait = 100 * time.Millisecond
	// managedFlushWait is the longest the service waits for one viewer to take
	// its last frames before it closes that connection. The viewers' times run
	// together. It is well below serveReturnWait, so a viewer that does not
	// read is closed by the service itself, which can still return in time
	// unless the final record took the rest; the service's default is as long
	// as the whole stop time.
	managedFlushWait = 500 * time.Millisecond
	// managedNoticeWait is the longest the service waits, at any time before
	// the end, for a viewer that it removes, as one that is too slow, to take
	// the notice that says why. A viewer that does not read again in that time
	// sees its connection close without the notice. It takes nothing of the stop
	// time: the end of the service waits for no removed viewer and closes its
	// connection.
	managedNoticeWait = 2 * time.Second
	// managedStreamWait is the longest the session waits for the terminal's
	// stream to end when the holder closes it while the terminal still lives,
	// as after a stop signal. The final record is written only after that wait.
	// The session's default is as long as the whole stop time, so the holder
	// could be killed before it wrote the record. This bound leaves half of the
	// stop time for the record. A terminal that ended by itself has no stream
	// left to wait for.
	//
	// The session's Close also closes the terminal once the record is written.
	// So a lead that is still ending then loses its terminal before the 2 s that
	// its starter gives it (assert.StopTermWait) are over, and the last screen
	// in the record is the one at the end of this wait.
	managedStreamWait = 1 * time.Second
)

// startEndTimer is the timer of the waits of startEndWait. Only tests replace it.
var startEndTimer = time.After

// managedLaunch is what the checks before the seam found.
type managedLaunch struct {
	root     string
	lay      hostlayout.Layout
	place    launchPlace
	act      activation.Verified
	rec      launchrec.Verified
	proj     projectLine
	unit     ownUnit
	in       rootInputs
	hookFD   int
	hookPath string
}

// launchBinding is the binding of the launch, from the verified record: the
// one the daemon's drive builds for its proof.
func launchBinding(rec launchrec.Verified) holderwire.LaunchBinding {
	return holderwire.LaunchBinding{
		Role: rec.Role, Home: rec.Key.Home, BindingID: rec.Holder.BindingID,
		Holder: holderwire.LaunchHolder{Authority: rec.Holder.Authority, Store: rec.Holder.Store, Incarnation: rec.Holder.Incarnation},
		Epoch:  rec.RoleEpoch, Intent: rec.LaunchIntent,
	}
}

// nilRelease reports a release value that is no value: a nil interface, or
// one that holds a nil pointer, map, slice, func or chan.
func nilRelease(r sandboxstart.Releaser) bool {
	if r == nil {
		return true
	}
	switch v := reflect.ValueOf(r); v.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.Interface:
		return v.IsNil()
	}
	return false
}

// serveManaged is everything after the handoff. It returns the exit status:
// 0 after a clean stop or terminal end, 1 if final evidence failed, and
// 2 after a refusal even when final evidence also failed.
func serveManaged(l managedLaunch, h *handoff, d deps, out holderOut) (code int) {
	defer h.drop()
	sigc, stopSignals := d.signals()
	defer stopSignals()
	setup := func(step string) int {
		return fault(codeManagedSetup, "%s; nothing was started", step).say(out)
	}
	readBuild := d.build
	if readBuild == nil {
		readBuild = func() (buildid.Identity, error) { return buildid.OfProcess(os.Getpid()) }
	}
	build, err := readBuild()
	if err != nil {
		return setup("the holder's own build identity cannot be read")
	}
	ticks, err := selfStartTicks()
	if err != nil {
		return setup("this process's start time cannot be read")
	}
	rec := l.rec
	launchDir := hostJoin(l.root, l.lay.InstanceRun, l.place.inst16, holderFolder, l.place.stem)
	stateDir := path.Join(launchDir, stateFolderName)
	// N7 6 rule 2, again: the first check of state/ ran before the ready, and
	// the handoff can wait up to its bound, during which a sibling holder of
	// the same user could plant events.jsonl (which the event log would
	// append to) or the role lock (which the session opens without O_EXCL).
	// Nothing is written in state/ yet; this narrows the window to the open.
	if bad := checkStateFolder(l.root, l.lay, l.place); bad != nil {
		return bad.say(out)
	}
	// The two facts of the dev launch build go on the state file and on every
	// line of the log; only that build gives a non-zero stamp (devlaunch_linux.go).
	stamp := devLaunchStamp(l.act)
	log, err := eventlog.Open(stateDir, eventlog.Options{Clock: d.now, Stamp: stamp})
	if err != nil {
		return setup("the event log cannot be opened in the state folder")
	}
	defer log.Close()
	in := l.in.mi.Inputs
	if err := writeStateFile(stateDir, stateFile{
		Version: stateFileVersion, Role: rec.Role, Epoch: rec.RoleEpoch, LaunchIntent: rec.LaunchIntent,
		Runtime: in.Runtime, RuntimeVersion: in.RuntimeVersion, Pid: os.Getpid(), PidStartTicks: ticks,
		Started: d.now().UTC(), Cols: managedCols, Rows: managedRows, Build: build,
		Managed: true, Launch: &stateLaunch{RoleEpoch: rec.RoleEpoch, Intent: rec.LaunchIntent},
		DevLaunchMode: stamp.DevLaunchMode, WaiverSHA256: stamp.WaiverSHA256,
	}); err != nil {
		return setup("the state file cannot be written in the state folder")
	}
	epoch := strconv.FormatUint(rec.RoleEpoch, 10)
	status := newManagedStatus(log, rec.Role, epoch)
	hostRoot := l.root
	if hostRoot == "" {
		hostRoot = "/"
	}
	scfg := session.Config{
		Role: rec.Role, Epoch: epoch, Build: build.Token(), AdoptedMaster: h.master,
		Cols: managedCols, Rows: managedRows, RoleLock: path.Join(stateDir, managedRoleLock), StateDir: stateDir, Log: log,
		StreamWait: managedStreamWait,
	}
	var capture startRefusal
	capture.install(&scfg)
	rel := managedRelease(releaseContext{Record: rec, Activation: l.act, HostRoot: hostRoot, Log: log, JudgedServed: status.JudgedServed,
		Load: d.managed.activation, capture: capture})
	if nilRelease(rel) {
		return notReady(rec).say(out)
	}
	// The optional parts of the session (managed_seam_linux.go): none in the
	// untagged and canary builds. Their end runs on every path from here on,
	// after the session is closed and before the event log is.
	parts := prepareParts(managedParts, &scfg, partLaunch{Record: rec, Activation: l.act, Inputs: l.in.mi, Root: l.root, Layout: l.lay},
		partNote(log, rec.Role, epoch), partJournal(out))
	defer parts.end()

	if d.tweakSession != nil {
		d.tweakSession(&scfg)
	}
	h.master = nil // the session owns it from the call on, a failure included
	sess, err := session.Start(scfg)
	if err != nil {
		return setup("the session over the handed terminal cannot start")
	}
	var refusal holderwire.StartReason
	defer func() {
		// Check Final once on every path, including a setup or start refusal.
		code = closeManagedSession(sess, out, code)
		capture.report(out, refusal)
	}()

	binding, intent := launchBinding(rec), d.managed.intent
	link := newStartLink(l.hookFD, l.unit.peer, d.managed.peers, l.act, binding, intent)
	defer link.Close()
	newServer := d.managed.newServer
	if newServer == nil {
		newServer = func(c serve.Config) (managedServer, error) { return serve.New(c) }
	}
	var inject serve.InjectConfig
	parts.serveConfig(&inject)
	srv, err := newServer(serve.Config{
		Session: sess, Enrolled: &serve.Enrolled{LaunchDir: launchDir}, Lead: rec.Role, Epoch: rec.RoleEpoch,
		Runtime: in.Runtime, RuntimeVersion: in.RuntimeVersion, Log: log, Now: d.now, PackIdentities: registeredIdentities,
		LaunchAuth: &serve.LaunchAuth{Binding: binding, Secret: h.secret[:]},
		Launch:     intent.Want, LaunchPending: link.launch.BeginACK, LaunchAgreed: link.launch.Agreed,
		DaemonProven: link.proven, StatusServed: status.served, FlushWait: managedFlushWait, NoticeWait: managedNoticeWait,
		InjectConfig: inject,
	})
	clear(h.secret[:])
	if err != nil {
		return setup("the attach and control service cannot start")
	}
	defer srv.Close()
	status.srv = srv

	listen := d.managed.listen
	if listen == nil {
		listen = hookport.ListenManaged
	}
	ln, err := listen(l.hookPath, hookport.StartSocket, l.unit.peer)
	if err != nil {
		return setup("start.sock cannot be bound in the launch's hook folder")
	}
	gateStat := d.managed.gateStat
	if gateStat == nil {
		gateStat = func(dirfd int, name string, st *unix.Stat_t) error {
			return unix.Fstatat(dirfd, name, st, unix.AT_SYMLINK_NOFOLLOW)
		}
	}
	var st unix.Stat_t
	if err := gateStat(l.hookFD, hookport.StartSocket, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		// The hook folder is the holder's own, mode 02750, checked empty at
		// step 11, so a socket there is the one it bound; the listener's own
		// descriptor cannot give the identity (a socket descriptor's stat is
		// the socket file system's, not the entry's). Any other entry, or
		// none, is left.
		ln.Close()
		var now unix.Stat_t
		if unix.Fstatat(l.hookFD, hookport.StartSocket, &now, unix.AT_SYMLINK_NOFOLLOW) == nil && now.Mode&unix.S_IFMT == unix.S_IFSOCK {
			_ = unix.Unlinkat(l.hookFD, hookport.StartSocket, 0)
		}
		return setup("start.sock is not the socket the holder bound")
	}
	link.attach(ln, startwire.FileID{Dev: uint64(st.Dev), Ino: st.Ino})
	canary, err := l.in.host.NewCanary()
	if err != nil {
		return setup("the canary of assertion 3 cannot be made")
	}
	host := &givenCanaryHost{HolderHost: l.in.host, canary: canary}
	defer host.closeUnused()
	filter := d.managed.filter
	if filter == nil {
		filter = func() error { _, err := hookport.InstallFilter(); return err }
	}
	if err := filter(); err != nil {
		return setup("the holder's filter cannot be installed")
	}
	// From here the holder makes no socket and starts nothing.
	serveEnded := make(chan struct{})
	go func() { srv.Serve(); close(serveEnded) }()
	if d.managed.openWait != nil {
		d.managed.openWait(serveEnded)
	}
	stop := watchStops(sigc)
	defer stop.end()

	// While waiting for the open rule, a stop or terminal end can be the
	// first sign that the workload exited before connecting.
	refusal = holderwire.StartWorkloadSilent
	select {
	case <-link.opened:
	case <-stop.c:
		return fault(codeStartRefused, "stopped: a stop signal came before the start; nothing was started").say(out)
	case <-sess.Done():
		return fault(codeStartRefused, "stopped: the terminal ended before the start; nothing was started").say(out)
	case <-serveEnded:
		// The service also ends when the session does, after its Done has
		// closed, so both may be ready here: the terminal's end wins.
		select {
		case <-sess.Done():
			return fault(codeStartRefused, "stopped: the terminal ended before the start; nothing was started").say(out)
		default:
		}
		return fault(codeStartRefused, "stopped: the service ended before the start; nothing was started").say(out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop.c:
		case <-sess.Done():
		case <-serveEnded:
		case <-ctx.Done():
		}
		cancel()
	}()
	runHolder := d.managed.runHolder
	if runHolder == nil {
		runHolder = sandboxstart.RunHolder
	}
	// The recordings folder of this build's layout, below the root as the
	// launcher names it on the starter's command line: a holder path that
	// both halves hide by path. A folder that is a link or lies below one,
	// existing or missing, would let a bind reach it under another path, and
	// one that cannot be checked proves nothing, so the start is refused
	// here as RunHolder refuses one at validation, before the workload runs;
	// a missing folder below plain folders hides nothing yet and goes on.
	recordings := hostJoin(l.root, l.lay.RecordingsDir)
	var started sandboxstart.HolderStarted
	recordingsBad := checkRecordingsFolder(recordings) != nil
	if recordingsBad {
		_ = status.Set(holderwire.StartStatus{Phase: holderwire.StartRefused, Reason: holderwire.StartNotQualified})
		link.Close()
		err = &sandboxstart.ManagedError{Reason: holderwire.StartNotQualified, Step: recordingsStep, Err: errRecordingsFolder}
	} else {
		started, err = runHolder(ctx, sandboxstart.HolderConfig{
			Binding: binding, InputsSHA256: l.in.mi.SHA256, Intent: intent, Evidence: link.launch.Evidence(),
			Tuple: rec.Tuple(), InputsRaw: l.in.mi.Raw, Workspace: l.proj.workspace,
			LaunchFolder: launchDir, HookFolder: l.hookPath, Host: host, Link: link, Status: status,
			Unit:    assert.ManagedUnit{OwnCgroup: l.unit.cgroup, HolderUnit: rec.HolderUnit, Slice: l.unit.slice},
			Release: rel,
			// The render broker's gate folder of this build's layout: an inputs
			// file that names sources.render_gate_dir must name exactly it.
			RenderGateDir: l.lay.RenderSocketDir,
			RecordingsDir: recordings,
		})
	}
	if err != nil {
		reason := holderwire.StartNoRelease
		var me *sandboxstart.ManagedError
		if errors.As(err, &me) && knownStartReason(me.Reason) {
			reason = me.Reason
		}
		refusal = reason
		wait := d.managed.refusedWait
		if wait <= 0 {
			wait = refusedServeWait
		}
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-status.refused:
		case <-timer.C:
		case <-stop.c:
		case <-serveEnded:
		case <-sess.Done():
		}
		text := "the managed start was refused; nothing was released"
		if recordingsBad {
			text = recordingsFolderText
		}
		status := fault(codeStartRefused, "%s: %s", reason, text).say(out)
		// The optional dev line follows the ordinary one, so a journal with room for
		// one line still gets the ordinary refusal.
		devRefusedAt(out, err)
		return status
	}
	refusal = ""
	parts.start(sess, srv)
	var startEnd chan struct{} // closed once the start-end line is logged or cannot be; nil without a starter
	if started.Starter != nil {
		waitEnd := d.managed.waitEnd
		if waitEnd == nil {
			waitEnd = (*sandboxstart.StarterConn).WaitEnd
		}
		startEnd = make(chan struct{})
		go func() {
			defer close(startEnd)
			if end, err := waitEnd(started.Starter); err == nil {
				_ = log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{Role: rec.Role, Epoch: epoch, State: "start-end", Reason: end.Code})
			}
		}()
	}
	var end *managedFault
	terminalEnded := false
	select {
	case <-sess.Done():
	case <-stop.c:
		// An ordinary stop signals the holder just after the workload's end, so
		// the session may still be writing its final record: Done closes only
		// after that, but the live stream fact is there already.
		terminalEnded = sess.Facts().StreamEnded == session.Yes
	case <-serveEnded:
		end = fault(codeServeEnded, "the attach and control service ended by itself after the release")
	}
	// The service also ends when the session does, after its Done has closed,
	// and a stop signal can come at the same moment, so more than one may have
	// been ready there: the terminal's end wins.
	select {
	case <-sess.Done():
		terminalEnded, end = true, nil
	default:
	}
	if terminalEnded {
		awaitServe(sess.Done(), serveEnded, d.managed.serveTimer)
	}
	// The order of the serve brief, whatever ended the wait: the service,
	// the starter's connection (when the starter sees it end, it stops the
	// lead), the link, the session. The deferred closes then return at once.
	srv.Close()
	if started.Starter != nil {
		if terminalEnded {
			// The starter sends its End once the lead has exited, which is
			// close to the terminal's end. With a live terminal there is
			// nothing to wait for: this close is what stops the lead.
			awaitStartEnd(startEnd)
		}
		started.Starter.Close()
	}
	link.Close()
	sess.Close()
	if startEnd != nil {
		// Before the event log is closed, and after the final record.
		awaitStartEnd(startEnd)
	}
	if end != nil {
		return end.say(out)
	}
	return exitOK
}

// awaitServe runs when the terminal has ended. It waits for the session to be
// done, which it may not be yet at a stop signal, and then for the service,
// which ends by itself once the session is done: a Close now would cut the
// viewers off before the Exit frame, and would also cut off a control answer
// that is still owed. Both waits share one timer of
// serveReturnWait (nil is time.After), and at its end the holder goes on. A stop
// signal changes nothing: an ordinary stop signals the holder at just this
// moment.
func awaitServe(done, serveEnded <-chan struct{}, timer func(time.Duration) <-chan time.Time) {
	if timer == nil {
		timer = time.After
	}
	bound := timer(serveReturnWait)
	for _, ended := range []<-chan struct{}{done, serveEnded} {
		select {
		case <-ended:
		case <-bound:
			return
		}
	}
}

// awaitStartEnd waits for logged, for at most startEndWait.
func awaitStartEnd(logged <-chan struct{}) {
	select {
	case <-logged:
	case <-startEndTimer(startEndWait):
	}
}

type managedSession interface {
	Close() error
	Final() (session.FinalRecord, error)
}

// Close waits for the session's final writes. On the released path the
// ordered shutdown has already closed the session, so Close returns at once.
func closeManagedSession(sess managedSession, out holderOut, code int) int {
	sess.Close()
	_, err := sess.Final()
	return evidenceOutcome(out, code, err, nil)
}

// recordingsStep is the step of the holder's own refusal of the recordings
// folder, before RunHolder; recordingsFolderText is its fault text, after the
// reason not-qualified, which names no path.
const (
	recordingsStep       = "recordings-folder"
	recordingsFolderText = "the host's recordings folder is a symbolic link, lies below one or cannot be checked; nothing was released"
)

// errRecordingsFolder is the cause of that refusal.
var errRecordingsFolder = errors.New("the recordings folder is not its own real path")

// checkRecordingsFolder refuses a recordings folder whose path as written is
// not its real path. It looks up the folder, or, when the folder is missing,
// the deepest of its ancestors that exists, and refuses when that path is a
// symbolic link, is reached through a link of an ancestor, or cannot be looked
// up for any reason but its absence (a regular file on the way, a denied
// search). The sandbox start compares the holder paths as written and never
// resolves them, while a bind's source is judged by its real path: a missing
// folder below a linked ancestor would let a lead definition bind the link's
// target, in which the folder appears once root makes it during the run. A
// missing folder below ancestors that are their own real paths hides nothing
// yet and is not refused. Nothing here makes a folder, and nothing is opened.
func checkRecordingsFolder(dir string) error {
	if !path.IsAbs(dir) || path.Clean(dir) != dir {
		return errRecordingsFolder
	}
	p := dir
	for {
		var st unix.Stat_t
		err := unix.Lstat(p, &st)
		if err == nil {
			if st.Mode&unix.S_IFMT == unix.S_IFLNK {
				return errRecordingsFolder
			}
			break
		}
		if !errors.Is(err, unix.ENOENT) || p == "/" {
			return errRecordingsFolder
		}
		p = path.Dir(p)
	}
	if resolved, err := filepath.EvalSymlinks(p); err != nil || resolved != p {
		return errRecordingsFolder
	}
	return nil
}

// knownStartReason reports a reason of the closed list.
func knownStartReason(r holderwire.StartReason) bool {
	for _, k := range holderwire.StartReasons() {
		if k == r {
			return true
		}
	}
	return false
}

// stopWatch closes c at the first stop signal of sigc. end ends its watch.
type stopWatch struct {
	c, done chan struct{}
}

func watchStops(sigc <-chan os.Signal) *stopWatch {
	w := &stopWatch{c: make(chan struct{}), done: make(chan struct{})}
	go func() {
		for {
			select {
			case s := <-sigc:
				if isStopSignal(s) {
					close(w.c)
					return
				}
			case <-w.done:
				return
			}
		}
	}()
	return w
}

func (w *stopWatch) end() { close(w.done) }

// givenCanaryHost is the host RunHolder is given: the holder's own, with the
// canary made before the filter as its first and only NewCanary.
type givenCanaryHost struct {
	sandboxstart.HolderHost
	mu     sync.Mutex
	canary *assert.Canary
	given  bool
}

func (h *givenCanaryHost) NewCanary() (*assert.Canary, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.given {
		return nil, errors.New("the holder made its one canary before its filter")
	}
	h.given = true
	return h.canary, nil
}

// closeUnused closes the canary when the start never took it.
func (h *givenCanaryHost) closeUnused() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.given && h.canary != nil {
		h.canary.Close()
	}
}

// managedStatus is the start sequence's status: the server's start member,
// one event per phase, and the latches of what was served.
type managedStatus struct {
	srv                     managedServer
	log                     *eventlog.Log
	role, epoch             string
	judged, refused         chan struct{}
	judgedOnce, refusedOnce sync.Once
}

// newManagedStatus is the status of the launch of role and epoch, logged in
// log. Its server is set once the service exists.
func newManagedStatus(log *eventlog.Log, role, epoch string) *managedStatus {
	return &managedStatus{log: log, role: role, epoch: epoch, judged: make(chan struct{}), refused: make(chan struct{})}
}

// Set sets the phase in the server's status and, when the server took it,
// logs it with closed-list words only.
func (s *managedStatus) Set(st holderwire.StartStatus) error {
	if err := s.srv.SetStart(st); err != nil {
		return err
	}
	_ = s.log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{Role: s.role, Epoch: s.epoch, State: "start-" + string(st.Phase), Reason: string(st.Reason)})
	return nil
}

// JudgedServed returns nil once the phase judged was served, or ctx's error.
func (s *managedStatus) JudgedServed(ctx context.Context) error {
	select {
	case <-s.judged:
		return nil
	default:
	}
	select {
	case <-s.judged:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// served is the service's StatusServed: it feeds the two latches and never
// blocks.
func (s *managedStatus) served(p holderwire.StartPhase) {
	switch p {
	case holderwire.StartJudged:
		s.judgedOnce.Do(func() { close(s.judged) })
	case holderwire.StartRefused:
		s.refusedOnce.Do(func() { close(s.refused) })
	}
}

var (
	errLinkClosed  = errors.New("start.sock is closed")
	errNotAdmitted = errors.New("the connection was not admitted")
)

// startLink is start.sock as the start sequence sees it: one acceptor for the
// listener's life. During the first authenticated ACK it holds a dial without
// reading or writing. Otherwise it closes early dials immediately.
type startLink struct {
	dirfd      int
	managed    hookport.Managed
	peers      hookport.PeerReader
	proofOpens func(activation.Verified) bool
	act        activation.Verified

	mu       sync.Mutex
	launch   *sandboxstart.LaunchGate
	opened   <-chan struct{}
	ln       net.Listener
	gate     startwire.FileID
	incoming chan net.Conn
	done     chan struct{}
	once     sync.Once
}

// newStartLink is the link of the hook folder open at dirfd, for the
// workload peer m, under the open rule of the build and the installed
// activation record act. attach gives it its listener.
func newStartLink(dirfd int, m hookport.Managed, peers hookport.PeerReader, act activation.Verified, binding holderwire.LaunchBinding, intent sandboxstart.LaunchIntent) *startLink {
	launch := sandboxstart.NewLaunchGate(binding, intent)
	return &startLink{dirfd: dirfd, managed: m, peers: peers, proofOpens: proofOpensStart, act: act,
		launch: launch, opened: launch.Opened(), incoming: make(chan net.Conn), done: make(chan struct{})}
}

// Only the dev waiver can act on a proof. The agreement notification alone
// carries no bytes and can never open the link.
func (l *startLink) proven(kind serve.ProvenKind) {
	if kind == serve.ProvenProof && l.proofOpens != nil && l.proofOpens(l.act) {
		l.launch.WaivedProof()
	}
}

// attach gives the link its listener and the socket's identity, and starts
// the acceptor.
func (l *startLink) attach(ln net.Listener, gate startwire.FileID) {
	l.mu.Lock()
	l.ln, l.gate = ln, gate
	l.mu.Unlock()
	go l.acceptLoop(ln)
}

func (l *startLink) acceptLoop(ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		if !l.launch.WaitOpen(l.done) {
			c.Close()
			continue
		}
		select {
		case l.incoming <- c:
		case <-l.done:
			c.Close()
			return
		}
	}
}

func (l *startLink) Accept(ctx context.Context) (sandboxstart.LinkConn, error) {
	select {
	case <-l.done:
		return nil, errLinkClosed
	default:
	}
	select {
	case c := <-l.incoming:
		return &linkConn{Conn: c, link: l}, nil
	case <-l.done:
		return nil, errLinkClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *startLink) Gate() startwire.FileID {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.gate
}

// Close closes the listener and unlinks start.sock through the hook folder's
// descriptor when the entry is still the socket the holder bound; a replaced
// entry is left. A second Close is nil.
func (l *startLink) Close() error {
	var err error
	l.once.Do(func() {
		l.launch.Close()
		close(l.done)
		l.mu.Lock()
		ln, gate := l.ln, l.gate
		l.mu.Unlock()
		if ln == nil {
			return
		}
		err = ln.Close()
		var st unix.Stat_t
		if unix.Fstatat(l.dirfd, hookport.StartSocket, &st, unix.AT_SYMLINK_NOFOLLOW) == nil &&
			st.Mode&unix.S_IFMT == unix.S_IFSOCK && uint64(st.Dev) == gate.Dev && st.Ino == gate.Ino {
			if e := unix.Unlinkat(l.dirfd, hookport.StartSocket, 0); e != nil && err == nil {
				err = e
			}
		}
	})
	return err
}

// Gone says start.sock is not in the hook folder: true when the name is
// absent, false when any entry has it.
func (l *startLink) Gone() (bool, error) {
	var st unix.Stat_t
	err := unix.Fstatat(l.dirfd, hookport.StartSocket, &st, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return true, nil
	}
	return false, err
}

// linkConn is one accepted connection of start.sock: nothing is read or
// written on it before Admit returned nil.
type linkConn struct {
	net.Conn
	link     *startLink
	admitted atomic.Bool
}

func (c *linkConn) Admit() error {
	if err := hookport.AdmitManaged(c.Conn, c.link.peers, c.link.managed); err != nil {
		return err
	}
	c.admitted.Store(true)
	return nil
}

// SyscallConn borrows the admitted Unix socket for delivery's sendmsg.
// Keep the same connection (and its gate-noise reader) throughout.
func (c *linkConn) SyscallConn() (syscall.RawConn, error) {
	if c == nil || !c.admitted.Load() {
		return nil, errNotAdmitted
	}
	u, ok := c.Conn.(*net.UnixConn)
	if !ok || u == nil {
		return nil, errors.New("start.sock's connection is not a unix connection")
	}
	return u.SyscallConn()
}

func (c *linkConn) Read(p []byte) (int, error) {
	if !c.admitted.Load() {
		return 0, errNotAdmitted
	}
	return c.Conn.Read(p)
}

func (c *linkConn) Write(p []byte) (int, error) {
	if !c.admitted.Load() {
		return 0, errNotAdmitted
	}
	return c.Conn.Write(p)
}

func (c *linkConn) CloseWrite() error {
	u, ok := c.Conn.(*net.UnixConn)
	if !ok {
		return errors.New("start.sock's connection is not a unix connection")
	}
	return u.CloseWrite()
}
