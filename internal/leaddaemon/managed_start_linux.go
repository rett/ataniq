package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/pidfd"
	"ataniq/internal/unitid"
)

// This file is the daemon's half of a managed start after the seat's decision
// (N7 section 7): the preflight, the bound start, and the drive's steps D1 to
// D6, with the close of the launch after any failure. The dial of D1 is
// managed_dial_linux.go, and the restart pass managed_closepass_linux.go.
//
// What it writes: registry entries through the lifecycle package and lines in
// the daemon's log. It writes no control journal record. It never writes text
// a holder chose: only its own step names and codes, a holder's refusal or
// start reason after it was looked up in a closed list (and one fixed code
// when it is not there), the daemon's own launch ID and numbers it counted.
//
// Until released, the drive is the only caller of the launch's holder: nothing
// else of the daemon is given its dial or its secret. After release the view
// source (managed_viewholders_linux.go) also reaches the holder with the launch
// secret for bound viewer tickets and the attach socket only. It never sends
// a launch spec, a status request, a stop or an inject.

// The drive's reason codes (N7 section 7, the ten of its new codes; the
// launcher's codes it passes on; the reason of a released start).
const (
	codeDriveHolderUnreachable = "holder-unreachable"
	codeHolderPeer             = "holder-peer"
	codeSpecMissing            = "spec-missing"
	codeWorkloadSilent         = "workload-silent"
	codeHolderRefused          = "holder-refused"
	codeStartTimeout           = "start-timeout"
	codeReleaseRefused         = "release-refused"
	codeDaemonRestart          = "daemon-restart"
	codeStatusLost             = "status-lost"
	codeRestartClosing         = "restart-closing"
	codePtraceScope            = "ptrace-scope"
	codeVsockMode              = "vsock-mode"
	codePtyLost                = "pty-lost"
	codeHolderNotLive          = "holder-not-live"
	codeNotNewest              = "not-newest"
	codeWorkloadSent           = "workload-sent"
	codeDevLocalRelease        = "dev-local-release"
	codeDriveLaunchRefused     = "launch-refused"
	codeDriveStartFailed       = "start-failed"
	codeDriveLaunchUncertain   = "launch-uncertain"
)

// The results of a drive: the words of the control journal's results
// (controljournal.ResultDone, ResultNotDone and ResultUncertain), so that the
// outcome record of managed-control-ops can carry them as they are.
const (
	resultDone      = "done"
	resultNotDone   = "not-done"
	resultUncertain = "uncertain"
)

// startDeadline bounds a start from D1 to the release (N7 section 7). It is a
// backstop: the holder's own limits end a failed start much sooner. It is the
// sum of
//
//	  60 s  for the starter's connection,
//	 120 s  for ready,
//	  30 s  for the gate connection,
//	3600 s  for the longest report limit of the inputs (MaxTimeLimitSeconds),
//	  10 s  for the gate to end after the release,
//	  30 s  of margin.
const startDeadline = 3850 * time.Second

// pollInterval is the wait between two status requests of D5 and D6.
const pollInterval = time.Second

// closeRetry is the wait between two tries of a close that the launcher did
// not finish.
const closeRetry = 10 * time.Second

// managedControlTimeout bounds each control connection to the holder.
const managedControlTimeout = 30 * time.Second

// DriveResult is what a drive ends with: one result, one reason code of this
// file's or the starter's, the daemon's own launch ID (zero before the bind)
// and the phase of the last status read, or "". Nothing else.
type DriveResult struct {
	Result    string
	Reason    string
	Launch    wire.LaunchID
	LastPhase wire.StartPhase
}

// DriveRefusal is the preflight's refusal: a code of this file.
type DriveRefusal struct{ Code string }

func (e *DriveRefusal) Error() string { return "managed start: refused: " + e.Code }

// driveLifecycle is what the drive needs of the lifecycle controller.
type driveLifecycle interface {
	StartBound(ctx context.Context, req leadlifecycle.BoundStart) (leadregistry.Entry, error)
	StartWorkload(ctx context.Context, role leadrole.Role, launch assignment.LaunchID) (leadregistry.Entry, error)
	CloseLaunch(ctx context.Context, role leadrole.Role, launch assignment.LaunchID, opt leadlifecycle.CloseOptions) (leadlifecycle.CloseResult, error)
}

var _ driveLifecycle = (*leadlifecycle.Controller)(nil)

// driveSecrets is the drive's use of the launch secrets' table.
type driveSecrets interface {
	draw(holder string) ([]byte, error)
	secret(holder string) ([]byte, bool)
	markReleased(holder string) bool
	releasedSecret(holder string) ([]byte, bool)
	forget(holder string)
}

var _ driveSecrets = (*launchSecrets)(nil)

// holderDialer is one launch's dial, as D1 opens it.
type holderDialer interface {
	Dial(ctx context.Context) (net.Conn, error)
	Close() error
}

// managedDrive carries granted starts. Make one with newManagedDrive.
type managedDrive struct {
	// bindLane spans the bind and the registry begin, across all roles.
	bindLane sync.Mutex
	life     driveLifecycle
	reg      *leadregistry.Registry
	snapshot func() *homegate.SnapshotBody
	secrets  driveSecrets
	// readActivation is the daemon's reading of the activation record, once
	// per drive.
	readActivation func() activation.State
	clock          leadunit.Clock
	logf           func(format string, a ...any)
	ptrace         func() ([]byte, error)
	vsock          func() ([]byte, error)
	openDial       func(ctx context.Context, holder, cgroup string) (holderDialer, error)
	// spec, when set, produces the launch's spec input: nil in every
	// composition (pk4-launch-spec is its row), set by tests only.
	spec    func(ctx context.Context, b wire.LaunchBinding) (pk4LaunchInput, error)
	nonce   io.Reader
	timeout time.Duration
	closer  *launchCloser
	// bootID reads the running boot, whose launches alone retireOlder asks
	// to retire (managed_retire_linux.go); finished is its memory.
	bootID   func() (string, error)
	finished retireMemory

	mu      sync.Mutex
	armed   map[string]armedStart
	refused map[string]string
	// drawn is the launch whose handle took a role's arm: the line the bound
	// start handed the launcher with this drive's secret.
	drawn map[string]drawnLaunch
	// running holds the cancel of each running drive; stopping is set by
	// stopDrives, after which no drive begins; drives is joined by it.
	running  map[uint64]context.CancelFunc
	nextRun  uint64
	stopping bool
	drives   sync.WaitGroup
}

// armedStart belongs only to the record that names the approved card.
type armedStart struct {
	cardSHA256 string
	definition []byte
}

// drawnLaunch is the launch and holder of a line whose handle took an arm.
type drawnLaunch struct {
	launch assignment.LaunchID
	holder string
}

// newManagedDrive completes the drive d: each nil seam is the production one.
func newManagedDrive(d *managedDrive) *managedDrive {
	if d.ptrace == nil {
		d.ptrace = readPtraceScope
	}
	if d.vsock == nil {
		d.vsock = readVsockMode
	}
	if d.readActivation == nil {
		d.readActivation = activation.Load
	}
	if d.timeout <= 0 {
		d.timeout = managedControlTimeout
	}
	if d.clock == nil {
		d.clock = leadunit.SystemClock{}
	}
	if d.logf == nil {
		d.logf = func(string, ...any) {}
	}
	if d.bootID == nil {
		d.bootID = pidfd.BootID
	}
	if d.closer == nil {
		d.closer = newLaunchCloser(d.life, d.clock, d.logf)
	}
	if d.closer.current == nil && d.reg != nil {
		d.closer.current = registryLaunch(d.reg)
	}
	if d.closer.onStop == nil {
		d.closer.onStop = d.stopDrives
	}
	d.armed, d.refused, d.drawn = map[string]armedStart{}, map[string]string{}, map[string]drawnLaunch{}
	d.running = map[uint64]context.CancelFunc{}
	return d
}

// enter begins a drive: its context, derived from the caller's, and the call
// that ends it. It reports false once the stop began.
func (d *managedDrive) enter(ctx context.Context) (context.Context, func(), bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopping {
		return ctx, nil, false
	}
	ctx, cancel := context.WithCancel(ctx)
	d.nextRun++
	id := d.nextRun
	d.running[id] = cancel
	d.drives.Add(1)
	return ctx, func() {
		d.mu.Lock()
		delete(d.running, id)
		d.mu.Unlock()
		cancel()
		d.drives.Done()
	}, true
}

// stopDrives is the daemon's stop of the drives, run when the closer's loop
// ends: no drive begins after it, every running drive's context is cancelled,
// and it waits until each has returned, holding no lock. It starts nothing,
// closes nothing and sends nothing to a holder. A drive cut off ends as a
// cancelled context ends it: its close runs under that context and fails, the
// result is uncertain or not-done with its code and its secret is zeroed, and
// the launch is the next restart pass's. A drive must return quickly once its
// context ends: every call of the drive takes the context.
func (d *managedDrive) stopDrives() {
	d.mu.Lock()
	d.stopping = true
	for _, cancel := range d.running {
		cancel()
	}
	d.mu.Unlock()
	d.drives.Wait()
}

// ptraceScopeFile is the kernel's ptrace floor: a kernel interface, not a
// path of the layout.
const ptraceScopeFile = "/proc/sys/kernel/yama/ptrace_scope"

// readPtraceScope reads the kernel's ptrace floor, at most 16 bytes, without
// following a link, as the launcher reads it (launcher.ReadPtraceScope, which
// the daemon does not import).
func readPtraceScope() ([]byte, error) {
	return readKernelValue(ptraceScopeFile, "the ptrace floor")
}

// vsockModeFile is the vsock mode that the kernel gives a network namespace
// made from the reader's own one: a kernel interface, as the ptrace floor is.
const vsockModeFile = "/proc/sys/net/vsock/child_ns_mode"

// readVsockMode reads that mode as the launcher reads it
// (launcher.ReadVsockMode, which the daemon does not import). A kernel without
// the setting, or without the vsock module loaded, has no such file, which is
// an error.
func readVsockMode() ([]byte, error) {
	return readKernelValue(vsockModeFile, "the vsock mode")
}

// readKernelValue reads at most 16 bytes of the kernel file at path, without
// following a link. Its errors are fixed words that name the value by what.
func readKernelValue(path, what string) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("leaddaemon: " + what + " cannot be opened")
	}
	defer unix.Close(fd)
	buf := make([]byte, 16)
	n := 0
	for n < len(buf) {
		m, err := unix.Read(fd, buf[n:])
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return nil, errors.New("leaddaemon: " + what + " cannot be read")
		}
		if m == 0 {
			break
		}
		n += m
	}
	return buf[:n], nil
}

// ptraceFloorOK says whether the floor's bytes are decimal digits, with an
// optional newline, of a value of 2 or more.
func ptraceFloorOK(b []byte) bool {
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" || len(s) > 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	v, err := strconv.Atoi(s)
	return err == nil && v >= 2
}

// vsockModeOK says whether the mode's bytes are exactly local, with at most one
// line feed after it: the values the launcher accepts.
func vsockModeOK(b []byte) bool {
	return string(b) == "local" || string(b) == "local\n"
}

// Preflight is the drive's check before a start card is asked for, and again
// before the bind (N7 section 7): the kernel's ptrace floor must be 2 or more
// (ptrace-scope; a value it cannot read is the same), the host's vsock mode for
// new network namespaces must be local (vsock-mode; the same), and the role
// must not be one the restart pass has not closed yet (restart-closing). It
// reads these two kernel files and nothing else, calls nothing and writes
// nothing, and its refusal holds neither the bytes read nor a reader's error.
// It is not a trusted check: the launcher's reads of both values at both starts
// are; it spares the owner a card that the launcher would refuse after the
// grant was spent.
func (d *managedDrive) Preflight(role leadrole.Role) error {
	if b, err := d.ptrace(); err != nil || !ptraceFloorOK(b) {
		return &DriveRefusal{Code: codePtraceScope}
	}
	if b, err := d.vsock(); err != nil || !vsockModeOK(b) {
		return &DriveRefusal{Code: codeVsockMode}
	}
	if d.closer.holds(role) {
		return &DriveRefusal{Code: codeRestartClosing}
	}
	return nil
}

// requestIDOf is the bind's request ID of a start card: the first 32 hex
// digits of SHA-256 over "ataniq managed start request", a NUL and the card's
// digest. One card is one request.
func requestIDOf(cardSHA256 string) string {
	sum := sha256.Sum256([]byte("ataniq managed start request\x00" + cardSHA256))
	return hex.EncodeToString(sum[:16])
}

// bindingOf is the launch binding of a launch record line: the role, the home,
// the holder's binding ID and identity, and the launch.
func bindingOf(line []byte) (wire.LaunchBinding, error) {
	rec, err := launchrec.Decode(line)
	if err != nil {
		return wire.LaunchBinding{}, err
	}
	b := wire.LaunchBinding{
		Role: rec.Role, Home: rec.Key.Home, BindingID: rec.Holder.BindingID,
		Holder: wire.LaunchHolder{Authority: rec.Holder.Authority, Store: rec.Holder.Store, Incarnation: rec.Holder.Incarnation},
		Epoch:  rec.RoleEpoch, Intent: rec.LaunchIntent,
	}
	return b, b.Validate()
}

// rowHolder is the holder binding of the key's row in the home's last
// verified snapshot, as the home client verified it.
func rowHolder(snap *homegate.SnapshotBody, key assignment.Key) (assignment.Binding, bool) {
	if snap == nil {
		return assignment.Binding{}, false
	}
	var found *assignment.Binding
	for _, r := range snap.Rows {
		var head assignment.Head
		if frame.Unmarshal(r.Head, &head, homeDirectoryMaxField) != nil {
			return assignment.Binding{}, false
		}
		if head.Key != key {
			continue
		}
		var b assignment.Binding
		if found != nil || frame.Unmarshal(r.Holder, &b, homeDirectoryMaxField) != nil || !b.Valid() {
			return assignment.Binding{}, false
		}
		found = &b
	}
	if found == nil {
		return assignment.Binding{}, false
	}
	return *found, true
}

// holderCode maps what a holder said to a code of the drive: a start status
// with the phase refused by its reason (workload-silent as itself, every other
// reason holder- and the reason), a control refusal by its code (holder- and
// the code, a code that starts with holder- as it is), a holder that cannot
// authenticate or a code the daemon does not know to holder-refused, a hello
// that does not verify to holder-peer, a folder or peer that is not the
// launch's to holder-peer, and anything else to holder-unreachable. Every
// input is a value of a closed list; nothing the holder wrote is copied.
func holderCode(st *wire.StartStatus, err error) string {
	if st != nil && st.Phase == wire.StartRefused {
		for _, r := range wire.StartReasons() {
			if st.Reason != r {
				continue
			}
			if r == wire.StartWorkloadSilent {
				return codeWorkloadSilent
			}
			return "holder-" + string(r)
		}
		return codeHolderRefused
	}
	var (
		hello  *pk4HelloError
		unauth *pk4UnauthenticatedError
		neg    wire.NegotiationRefusal
		ref    *pk4RefusalError
		dial   *dialError
	)
	switch {
	case err == nil:
		return codeHolderRefused
	case errors.As(err, &dial):
		return dial.code
	case errors.As(err, &hello):
		return codeHolderPeer
	case errors.As(err, &unauth):
		return codeHolderRefused
	case errors.As(err, &neg) && pk4KnownRefusals[neg]:
		return holderPrefixed(string(neg))
	case errors.As(err, &ref):
		switch ref.Code {
		case wire.CodeDisabled, wire.CodeWrongEpoch, wire.CodeBusy, wire.CodeBadRequest,
			wire.CodeWriterRefused, wire.CodeWrongLaunch, wire.CodeFenced:
			return holderPrefixed(ref.Code)
		}
		return codeHolderRefused
	}
	return codeDriveHolderUnreachable
}

func holderPrefixed(code string) string {
	if strings.HasPrefix(code, "holder-") {
		return code
	}
	return "holder-" + code
}

// pk4RequestWrite is the write of a status call that carries the request:
// the offer and the proof come before it.
const pk4RequestWrite = 3

// statusLost says whether a failed status request's answer was not read in
// full, decided from what the daemon sent: the request frame was or may have
// been written (the connection saw its third write begin), or the client's
// own step says the request or the answer failed. A failure before the
// request (the dial, the offer, the hello, the proof) is not a lost answer.
func statusLost(err error, writes int64) bool {
	if writes >= pk4RequestWrite {
		return true
	}
	var pe *pk4ProtocolError
	if errors.As(err, &pe) {
		return pe.Step == "request" || pe.Step == "response"
	}
	return false
}

// countConn counts the writes begun on a control connection.
type countConn struct {
	net.Conn
	writes *atomic.Int64
}

func (c countConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(b)
}

// launchCodeOf is the launcher's refusal code of an error, when it is one of
// the codes the drive passes on.
func launchCodeOf(err error) (string, bool) {
	var r *client.Refusal
	if !errors.As(err, &r) {
		return "", false
	}
	switch r.Code {
	case brokerwire.CodePtraceScope, brokerwire.CodePtyLost, brokerwire.CodeHolderNotLive, brokerwire.CodeNotNewest, brokerwire.CodeWorkloadSent:
		return r.Code, true
	}
	return "", false
}

// arm marks the role for one secret draw by the launcher closure.
func (d *managedDrive) arm(role string, start armedStart) {
	d.mu.Lock()
	d.armed[role] = start
	d.mu.Unlock()
}

// disarm removes the role's arm, whether or not it was drawn.
func (d *managedDrive) disarm(role string) {
	d.mu.Lock()
	delete(d.armed, role)
	d.mu.Unlock()
}

// takeArm takes the role's arm, once.
func (d *managedDrive) takeArm(rec launchrec.Record) (armedStart, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	start, ok := d.armed[rec.Role]
	if !ok || rec.Decision == nil || rec.Decision.CardSHA256 != start.cardSHA256 {
		return armedStart{}, false
	}
	delete(d.armed, rec.Role)
	return start, true
}

// noteDrawn keeps the launch of the line whose handle took the role's arm.
func (d *managedDrive) noteDrawn(role string, l drawnLaunch) {
	d.mu.Lock()
	d.drawn[role] = l
	d.mu.Unlock()
}

// takeDrawn is the launch whose handle took the role's arm, once.
func (d *managedDrive) takeDrawn(role string) (drawnLaunch, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l, ok := d.drawn[role]
	delete(d.drawn, role)
	return l, ok
}

// noteRefusal keeps the launcher's refusal code of a holder's start.
func (d *managedDrive) noteRefusal(holder, code string) {
	d.mu.Lock()
	d.refused[holder] = code
	d.mu.Unlock()
}

func (d *managedDrive) takeRefusal(holder string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	c := d.refused[holder]
	delete(d.refused, holder)
	return c
}

// driveLaunch is the composer's handle of a launch: the client's handle, with
// the launcher's refusal code of the holder's start kept for the drive and a
// retire whose refusal the lifecycle reads by its code.
type driveLaunch struct {
	*client.Launch
	d *managedDrive
}

// Start is the client's start; a refusal of the holder's names its code.
func (l *driveLaunch) Start(ctx context.Context, spec leadunit.Spec) (leadunit.State, error) {
	st, err := l.Launch.Start(ctx, spec)
	var r *client.Refusal
	if errors.As(err, &r) && spec.Unit == l.Holder() {
		switch r.Code {
		case brokerwire.CodePtraceScope:
			l.d.noteRefusal(spec.Unit, codePtraceScope)
		case brokerwire.CodeHolderRefused:
			reason := wire.PreflightRefused
			if code := wire.PreflightCode(r.Detail); code != wire.PreflightRefused {
				reason += "-" + code
			}
			l.d.noteRefusal(spec.Unit, reason)
			return st, leadlifecycle.ErrHolderPreflight
		}
	}
	return st, err
}

// Retire is the client's retire, its refusal named by its code.
func (l *driveLaunch) Retire(ctx context.Context) error {
	err := l.Launch.Retire(ctx)
	var r *client.Refusal
	if errors.As(err, &r) && isCode(r.Code) {
		return &launcherCodeError{code: r.Code, err: err}
	}
	return err
}

// launcherCodeError is a launcher's refusal read by its code
// (leadlifecycle.LauncherCoder).
type launcherCodeError struct {
	code string
	err  error
}

func (e *launcherCodeError) Error() string        { return "launcher refused: " + e.code }
func (e *launcherCodeError) LauncherCode() string { return e.code }
func (e *launcherCodeError) Unwrap() error        { return e.err }

// isCode says whether s is one of the launcher's codes.
func isCode(s string) bool {
	for _, c := range brokerwire.Codes() {
		if c == s {
			return true
		}
	}
	return false
}

// launcherFuncs is the controller's launcher seam with the drive's secret
// draw: the handle of a line whose role the drive armed carries a secret
// drawn for its holder, once; every other handle carries none and draws
// nothing. A draw that fails refuses the handle, so the holder's start is
// refused before any launcher call.
func (d *managedDrive) launcherFuncs(c *client.Client) leadlifecycle.LauncherFuncs {
	return leadlifecycle.LauncherFuncs{
		LaunchFunc: func(line []byte) (leadlifecycle.LaunchUnits, error) {
			l, err := d.launchHandle(c, line)
			if err != nil {
				return nil, err
			}
			return &driveLaunch{Launch: l, d: d}, nil
		},
		ConsumedFunc: func(ctx context.Context, name string) (bool, bool, string, error) {
			got, err := c.Consumed(ctx, name)
			return got.Consumed, got.Sent, got.Closed, err
		},
	}
}

func (d *managedDrive) launchHandle(c *client.Client, line []byte) (*client.Launch, error) {
	rec, err := launchrec.Decode(line)
	if err != nil {
		return nil, err
	}
	start, armed := d.takeArm(rec)
	if !armed {
		return c.Launch(line)
	}
	d.noteDrawn(rec.Role, drawnLaunch{launch: assignment.LaunchID{Epoch: rec.RoleEpoch, Intent: rec.LaunchIntent}, holder: rec.Unit.Name})
	s, err := d.secrets.draw(rec.Unit.Name)
	if err != nil {
		return nil, err
	}
	var hs brokerwire.HolderSecret
	copy(hs[:], s)
	clear(s)
	return c.LaunchWithSecret(line, hs, start.definition)
}

// driveRun is one drive's state.
type driveRun struct {
	d      *managedDrive
	g      StartGrant
	role   leadrole.Role
	launch assignment.LaunchID
	holder string
	dial   holderDialer
	res    DriveResult
	judged bool
	// A final refusal from this launch's private carrier, pending close proof.
	preflightRefusal string
	// writes counts the writes begun on the status call's connection.
	writes *atomic.Int64
}

func (r *driveRun) logf(format string, a ...any) {
	r.d.logf("managed start of %s, card %s, launch %d/%s: "+format,
		append([]any{r.role, SafeText(r.g.Decision.CardID), r.launch.Epoch, r.launch.Intent}, a...)...)
}

// end sets the result, unless it was set already.
func (r *driveRun) end(result, reason string) {
	if r.res.Result == "" {
		r.res.Result, r.res.Reason = result, reason
	}
}

// fail ends a step after the judgement was read as uncertain, before it as
// not-done.
func (r *driveRun) fail(reason string) {
	if r.judged {
		r.end(resultUncertain, reason)
		return
	}
	r.end(resultNotDone, reason)
}

// Drive carries a granted start: the grant, the preflight again, the bound
// start, then D1 to D6 and, after any failure once the launch is bound, the
// close of the launch (N7 section 7). It returns the result; it writes no
// journal record and no text a holder chose.
func (d *managedDrive) Drive(ctx context.Context, g StartGrant, rechecks StartRechecks) DriveResult {
	return d.driveGranted(ctx, g, rechecks, nil)
}

// driveGranted accepts a non-root grant only with its durable desk admission.
func (d *managedDrive) driveGranted(ctx context.Context, g StartGrant, rechecks StartRechecks, adm *deskcontrol.Admission) DriveResult {
	ctx, leave, ok := d.enter(ctx)
	if !ok {
		d.logf("managed start of %s/%s, card %s: the daemon is stopping", SafeText(g.Project), SafeText(g.Role), SafeText(g.Decision.CardID))
		return DriveResult{Result: resultNotDone, Reason: codeDriveLaunchRefused}
	}
	defer leave()
	r := &driveRun{d: d, g: g}
	if !g.Approve || g.Decision.Kind != controlcard.DecisionKindSeatStart {
		return DriveResult{Result: resultNotDone, Reason: startNotApproval}
	}
	if !g.Root && (adm == nil || adm.Op != deskcontrol.OpStart || adm.Principal != g.Principal || adm.Conn != g.Conn || adm.Epoch != g.Epoch ||
		adm.Ref != (deskcontrol.TargetRef{Target: g.Target, Launch: g.Launch}) || adm.Record.CommandID == "") {
		return DriveResult{Result: resultNotDone, Reason: startNotBuilt}
	}
	role, err := leadrole.Parse(g.Project + "/" + g.Role)
	if err != nil {
		return DriveResult{Result: resultNotDone, Reason: startTargetMoved}
	}
	r.role = role
	if err := d.Preflight(role); err != nil {
		var dr *DriveRefusal
		errors.As(err, &dr)
		return DriveResult{Result: resultNotDone, Reason: dr.Code}
	}
	rctx, cancel := context.WithTimeout(ctx, startRetireTimeout)
	d.retireOlder(rctx, role, startRetireLimit, "next-start")
	cancel()
	d.bindLane.Lock()
	bound := r.bind(ctx, rechecks, adm)
	d.bindLane.Unlock()
	if !bound {
		return r.res
	}
	r.res.Launch = wire.LaunchID{Epoch: r.launch.Epoch, Intent: r.launch.Intent}
	if r.res.Result == "" && r.steps(ctx) {
		if r.dial != nil {
			r.dial.Close()
		}
		return r.res
	}
	r.closeAfter(ctx)
	return r.res
}

// bind is the bound start. It reports false when nothing was bound (the
// result is set) and true when a launch was bound: then the result is set
// when the bound start failed after the bind, and the drive closes it.
func (r *driveRun) bind(ctx context.Context, rechecks StartRechecks, adm *deskcontrol.Admission) bool {
	d, g := r.d, r.g
	e, err := d.reg.Get(r.role)
	if err != nil || e.Assignment == nil {
		r.end(resultNotDone, codeDriveLaunchRefused)
		return false
	}
	// older is the launch the role had before the bind: not this start's.
	var older *assignment.LaunchID
	if in := e.Intent; in != nil {
		older = &assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
	}
	holder, ok := rowHolder(d.snapshot(), e.Assignment.Head.Key)
	if !ok {
		r.end(resultNotDone, codeDriveLaunchRefused)
		return false
	}
	decision, err := json.Marshal(g.Decision)
	if err != nil {
		r.end(resultNotDone, codeDriveLaunchRefused)
		return false
	}
	id := requestIDOf(g.Decision.CardSHA256)
	if adm != nil {
		id = commandRequestID(adm.Principal, adm.Record.CommandID)
	}
	before, after := rechecks.For(adm)
	key := e.Assignment.Head.Key
	var checkBind func(homeclient.BindRequest) bool
	if adm != nil {
		checkBind = func(b homeclient.BindRequest) bool {
			s := g.Start
			return b.Parent == nil && b.Role == s.Role && b.ProfileDigest == s.ProfileDigest &&
				b.Key.Home == s.Key.Home && b.Key.Project == s.Key.Project && b.Key.Role == s.Key.Role &&
				b.Head.Key == b.Key && strconv.FormatUint(b.Head.Generation, 10) == s.Head.Generation && b.Head.BindingID == s.Head.BindingID
		}
	}
	bindAttempted := false
	beforeBind := func(ctx context.Context) error {
		if !d.supersedesHolds(r.role, key, g.Start.Supersedes) {
			return leadlifecycle.RecheckFailure{Reason: leadregistry.OutcomeReasonLaunchChanged}
		}
		if before != nil {
			if err := before(ctx); err != nil {
				return err
			}
		}
		bindAttempted = true
		return nil
	}
	approval, err := definition.Encode(g.Start.Definition.SHA256, g.ApprovedCard)
	if err != nil {
		r.end(resultNotDone, codeDriveLaunchRefused)
		return false
	}
	if _, err := definition.Verify(approval, g.Decision.CardSHA256); err != nil {
		r.end(resultNotDone, codeDriveLaunchRefused)
		return false
	}
	d.arm(r.role.String(), armedStart{cardSHA256: g.Decision.CardSHA256, definition: approval})
	e, err = d.life.StartBound(ctx, leadlifecycle.BoundStart{
		Role: r.role, RequestID: id, Decision: decision,
		Holder: holder, CheckBind: checkBind, BeforeBind: beforeBind, AfterBind: after,
	})
	d.disarm(r.role.String())
	drawn, wasDrawn := d.takeDrawn(r.role.String())
	bound := errors.Is(err, leadlifecycle.ErrStartFailed) || errors.Is(err, leadlifecycle.ErrLaunchUncertain) || err == nil
	named := true
	if bound {
		in, read := e.Intent, false
		if cur, gerr := d.reg.Get(r.role); gerr == nil {
			in, read = cur.Intent, true
		}
		switch {
		case in != nil && (older == nil || older.Epoch != in.Epoch || older.Intent != in.ID):
			r.launch = assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}
		case wasDrawn:
			// The registry cannot name the launch it bound; the line the
			// bound start handed the launcher with this drive's secret
			// does, so the launch is closed and the secret zeroed.
			r.launch = drawn.launch
			r.end(resultUncertain, codeDriveLaunchUncertain)
		case read:
			// The registry shows no launch newer than the one from before
			// the bind, and the launch-begin writes the intent and both
			// entries in one record: this start began none. Nothing of it
			// is closed, and the role's older launch is not this start's.
			named = false
			if err == nil {
				r.end(resultUncertain, codeDriveLaunchUncertain)
			}
		default:
			// Nothing names the launch: no intent, no handle of this drive,
			// and a registry that cannot be read. The role is held in the
			// closing set until a try reads the registry (its entries of an
			// unnamed launch are not left for the next restart pass, and a
			// later start of the role does not rely on ErrPredecessorOpen
			// alone), and the launch it names is closed then.
			r.end(resultUncertain, codeDriveLaunchUncertain)
			d.closer.pendUnnamed(r.role, older, r.res.Reason)
			d.closer.try(ctx, r.role)
			return false
		}
		if rec, ok := r.recordOf(); ok {
			r.holder = rec.Unit.Name
		} else if wasDrawn && drawn.launch == r.launch {
			r.holder = drawn.holder
		}
	}
	refusal := ""
	if r.holder != "" {
		refusal = d.takeRefusal(r.holder)
	}
	switch {
	case err == nil && named:
		r.d.logf("managed start of %s, card %s, launch %d/%s: bound", r.role, SafeText(g.Decision.CardID), r.launch.Epoch, r.launch.Intent)
		return true
	case errors.Is(err, leadlifecycle.ErrRecheck):
		r.end(resultNotDone, startTargetMoved)
		var failure leadlifecycle.RecheckFailure
		if adm != nil && errors.As(err, &failure) && failure.Reason != "" {
			r.res.Reason = string(failure.Reason)
		}
		if adm != nil && bindAttempted {
			// At (b) both entries of a proved abandonment are still bound.
			// No launcher call or retirement is necessary for this start.
			rec, ok := r.recordOf()
			in := e.Intent
			if ok && e.Shown.State == leadregistry.StateStopped && in != nil && in.ID == r.launch.Intent && in.Epoch == r.launch.Epoch &&
				in.Outcome == leadregistry.OutcomeAbandoned && in.OutcomeReason == failure.Reason &&
				rec.RequestID == id && rec.Decision != nil && rec.Decision.CardSHA256 == g.Decision.CardSHA256 {
				r.res.Launch = wire.LaunchID{Epoch: in.Epoch, Intent: in.ID}
			} else {
				r.res.Result, r.res.Reason = resultUncertain, codeDriveLaunchUncertain
			}
			return false
		}
	case errors.Is(err, leadlifecycle.ErrLaunchUncertain):
		if errors.Is(err, leadlifecycle.ErrHolderPreflight) && wasDrawn && r.launch == drawn.launch && r.holder == drawn.holder {
			r.preflightRefusal = refusal
		}
		r.end(resultUncertain, codeDriveLaunchUncertain)
	case errors.Is(err, homeclient.ErrBindDeadline):
		r.end(resultNotDone, string(leadregistry.OutcomeReasonLaunchChanged))
	case errors.Is(err, leadlifecycle.ErrStartFailed) && refusal == codePtraceScope:
		r.end(resultNotDone, codePtraceScope)
	case errors.Is(err, leadlifecycle.ErrStartFailed):
		r.end(resultNotDone, codeDriveStartFailed)
	case adm != nil && bindAttempted && !errors.Is(err, homeclient.ErrRefused):
		r.end(resultUncertain, codeDriveLaunchUncertain)
	default:
		r.end(resultNotDone, codeDriveLaunchRefused)
	}
	return bound && named
}

// supersedesHolds says whether the card's supersedes is the one the bind
// will send: the role's latest launch of the key in the registry's launches,
// with the registry's outcome word, which is the list and the word
// homeclient.Bind takes (managedRegistry.Launches); nil when the role has
// none. The planner took the card's from the role's current intent, so a
// difference is a registry that moved, or two readings that disagree: the
// bind would carry a supersedes the seat did not see.
func (d *managedDrive) supersedesHolds(role leadrole.Role, key assignment.Key, card *controlcard.Supersedes) bool {
	ls, err := d.reg.BoundLaunches()
	if err != nil {
		return false
	}
	for i := len(ls) - 1; i >= 0; i-- {
		if ls[i].Role != role {
			continue
		}
		rec, err := launchrec.Decode(ls[i].Line)
		if err != nil {
			return false
		}
		if rec.Key != key || rec.Role != role.String() {
			continue
		}
		return card != nil && card.RoleEpoch == strconv.FormatUint(rec.RoleEpoch, 10) &&
			card.Intent == rec.LaunchIntent && card.Outcome == string(ls[i].Outcome)
	}
	return card == nil
}

// recordOf is the launch's record, from the registry's holder entry.
func (r *driveRun) recordOf() (launchrec.Record, bool) {
	ent, ok := r.entry(unitid.Holder)
	if !ok {
		return launchrec.Record{}, false
	}
	rec, err := launchrec.Decode(ent.Binding)
	return rec, err == nil
}

// entry is one dispatch entry of the launch.
func (r *driveRun) entry(p unitid.Purpose) (leadregistry.DispatchEntry, bool) {
	all, err := r.d.reg.Dispatches(r.role)
	if err != nil {
		return leadregistry.DispatchEntry{}, false
	}
	for _, e := range all {
		if e.Launch == r.launch && e.Purpose == p {
			return e, true
		}
	}
	return leadregistry.DispatchEntry{}, false
}

// steps runs D1 to D6. It reports true only for a start released.
func (r *driveRun) steps(ctx context.Context) bool {
	d := r.d
	deadline := d.clock.Now().Add(startDeadline)
	ent, ok := r.entry(unitid.Holder)
	if !ok || ent.Stage != leadregistry.StageObserved {
		r.end(resultUncertain, codeDriveLaunchUncertain)
		return false
	}
	// D1.
	dial, err := d.openDial(ctx, ent.Name, ent.ControlGroupPath)
	if err != nil {
		r.end(resultNotDone, dialCode(err))
		r.logf("D1: %s", dialCode(err))
		return false
	}
	r.dial = dial
	r.logf("holder-observed")
	// D2.
	h, ok := r.prove(ctx, ent)
	if !ok {
		return false
	}
	// D3 and D4.
	if _, err := d.life.StartWorkload(ctx, r.role, r.launch); err != nil {
		switch code, known := launchCodeOf(err); {
		case errors.Is(err, leadlifecycle.ErrLaunchUncertain):
			r.end(resultUncertain, codeDriveLaunchUncertain)
		case known:
			r.end(resultNotDone, code)
		default:
			r.end(resultNotDone, codeDriveStartFailed)
		}
		r.logf("D3: %s", r.res.Reason)
		return false
	}
	r.logf("workload-observed")
	// D5 and D6.
	if !r.poll(ctx, h, deadline) {
		return false
	}
	d.secrets.markReleased(ent.Name)
	return true
}

// prove is D2: the client of the launch, the proof and, with a producer, the
// spec agreement; without one the dev build's waived proof.
func (r *driveRun) prove(ctx context.Context, ent leadregistry.DispatchEntry) (*pk4Holder, bool) {
	d := r.d
	secret, ok := d.secrets.secret(ent.Name)
	if !ok {
		r.logf("D2: the daemon holds no secret for the launch (the daemon's own fault)")
		r.end(resultNotDone, codeDriveHolderUnreachable)
		return nil, false
	}
	defer clear(secret)
	b, err := bindingOf(ent.Binding)
	if err != nil {
		r.end(resultNotDone, codeDriveHolderUnreachable)
		return nil, false
	}
	writes := &atomic.Int64{}
	dial := r.dial
	h, err := pk4NewHolder(pk4Config{
		Dial: func(ctx context.Context) (net.Conn, error) {
			c, err := dial.Dial(ctx)
			if err != nil {
				return nil, err
			}
			return countConn{Conn: c, writes: writes}, nil
		},
		Binding: b, Secret: secret, Nonce: d.nonce,
		Local: wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, Timeout: d.timeout,
	})
	if err != nil {
		r.end(resultNotDone, codeDriveHolderUnreachable)
		return nil, false
	}
	r.writes = writes
	if d.spec != nil {
		in, err := d.spec(ctx, b)
		// The generic PK4 recheck omits the managed file and control
		// checks. A configured producer must supply their evidence.
		if err != nil || in.managed == nil {
			r.end(resultNotDone, codeSpecMissing)
			r.logf("D2: %s", codeSpecMissing)
			return nil, false
		}
		ag, err := h.pk4Launch(ctx, in)
		if err != nil {
			r.end(resultNotDone, holderCode(nil, err))
			r.logf("D2: %s", r.res.Reason)
			return nil, false
		}
		r.logf("agreed, spec digest %s", SafeText(ag.SpecDigest))
		return h, true
	}
	st, err := h.pk4ProveWaived(ctx, d.readActivation())
	switch {
	case errors.Is(err, errPK4SpecMissing):
		r.end(resultNotDone, codeSpecMissing)
	case errors.Is(err, errPK4StartRefused):
		r.res.LastPhase = st.Phase
		r.end(resultNotDone, holderCode(&st, nil))
	case err != nil:
		r.end(resultNotDone, holderCode(nil, err))
	default:
		r.res.LastPhase = st.Phase
		r.logf("holder-proven")
		return h, true
	}
	r.logf("D2: %s", r.res.Reason)
	return nil, false
}

// phaseOrder is a phase's place in the order of a start, -1 for refused.
func phaseOrder(p wire.StartPhase) int {
	for i, q := range []wire.StartPhase{wire.StartWaiting, wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased} {
		if p == q {
			return i
		}
	}
	return -1
}

// poll is D5 and D6: the holder's authenticated status every pollInterval
// until it is released (done) or the start ends otherwise.
//
// The drive checks the phases' order and not their adjacency: a phase may be
// read twice (the holder did not move) or skipped (the holder moved faster
// than the poll). A phase earlier than the last one read ends the start with
// holder-refused: the holder is out of order. released read before any judged
// is holder-refused and uncertain: the holder releases only after it wrote
// judged in answer to this daemon's request, and every such answer is either
// read or ends the drive with status-lost, so a holder that says released
// without it is out of order, and may have released.
func (r *driveRun) poll(ctx context.Context, h *pk4Holder, deadline time.Time) bool {
	d := r.d
	last := r.res.LastPhase
	for {
		if !d.clock.Now().Before(deadline) {
			r.fail(codeStartTimeout)
			r.logf("%s", codeStartTimeout)
			return false
		}
		r.writes.Store(0)
		st, _, _, err := h.pk4Status(ctx)
		if err != nil {
			if statusLost(err, r.writes.Load()) {
				// No further status request is sent for this launch.
				r.end(resultUncertain, codeStatusLost)
			} else {
				r.fail(holderCode(nil, err))
			}
			r.logf("%s", r.res.Reason)
			return false
		}
		if st.Start == nil || st.Start.Validate() != nil {
			// An answer read in full and decoded with no start member did
			// not say judged: not a lost answer but a holder out of order
			// (holder-refused, not-done before judged and uncertain after,
			// through fail), and the launch is closed. A malformed start
			// member never reaches this check: the wire's decoder refuses
			// the answer (wire.DecodeResponse), pk4Status returns a
			// response-step protocol error after the request was written,
			// and that is a lost answer (status-lost, uncertain, no further
			// request). The Validate half is a second line of defence, not
			// reached through pk4Status.
			r.fail(codeHolderRefused)
			r.logf("a status without a start")
			return false
		}
		phase := st.Start.Phase
		r.res.LastPhase = phase
		if phase != last {
			r.logf("%s", phase)
		}
		switch {
		case phase == wire.StartRefused:
			r.fail(holderCode(st.Start, nil))
			return false
		case phase == wire.StartReleased && !r.judged:
			r.end(resultUncertain, codeHolderRefused)
			return false
		case phase == wire.StartReleased:
			r.end(resultDone, codeDevLocalRelease)
			return true
		case last != "" && phaseOrder(phase) < phaseOrder(last):
			r.fail(codeHolderRefused)
			return false
		case phase == wire.StartJudged:
			r.judged = true
		}
		last = phase
		if err := d.clock.Sleep(ctx, pollInterval); err != nil {
			r.fail(codeDriveLaunchUncertain)
			return false
		}
	}
}

// closeAfter closes a bound launch after a failure (N7 section 7): it logs the
// last start status read, closes the launch through the lifecycle once (a
// close the launcher did not finish stays in the closing set, which tries it
// again every closeRetry and refuses a new start of the role meanwhile),
// turns the result uncertain when the close is not done, a name stayed open
// or a reply was lost, zeroes the launch's secret and closes the dial.
func (r *driveRun) closeAfter(ctx context.Context) {
	d := r.d
	if r.res.LastPhase != "" {
		r.logf("the last start status read was %s", r.res.LastPhase)
	}
	if r.launch.Intent != "" {
		why := r.res.Reason
		if r.preflightRefusal != "" {
			why = r.preflightRefusal
		}
		res, err := d.closer.closeNow(ctx, r.role, r.launch, leadlifecycle.RetireWhenClosed, why)
		if closeCode(res, err) != "" {
			if res.StillOpen {
				r.logf("still-open")
			}
			r.res.Result = resultUncertain
		} else if r.preflightRefusal != "" && res.Holder.Consumed && res.Holder.Sent &&
			res.Workload.Consumed && !res.Workload.Sent {
			r.res.Result, r.res.Reason = resultNotDone, r.preflightRefusal
		}
	}
	if r.holder != "" {
		d.secrets.forget(r.holder)
	}
	if r.dial != nil {
		r.dial.Close()
	}
}

// formatResult is the log line of a drive's result: codes and the daemon's
// own launch ID only.
func formatResult(g StartGrant, res DriveResult) string {
	return fmt.Sprintf("managed start of %s/%s, card %s: %s, %s, launch %d/%s, last phase %q",
		SafeText(g.Project), SafeText(g.Role), SafeText(g.Decision.CardID), res.Result, res.Reason,
		res.Launch.Epoch, res.Launch.Intent, res.LastPhase)
}
