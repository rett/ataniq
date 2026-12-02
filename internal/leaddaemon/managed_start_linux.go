package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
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
// else of the daemon is given its dial or its secret.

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
	openDial       func(ctx context.Context, holder, cgroup string) (holderDialer, error)
	// spec, when set, produces the launch's spec input: nil in every
	// composition (pk4-launch-spec is its row), set by tests only.
	spec    func(ctx context.Context, b wire.LaunchBinding) (pk4LaunchInput, error)
	nonce   io.Reader
	timeout time.Duration
	closer  *launchCloser

	mu      sync.Mutex
	armed   map[string]bool
	refused map[string]string
}

// newManagedDrive completes the drive d: each nil seam is the production one.
func newManagedDrive(d *managedDrive) *managedDrive {
	if d.ptrace == nil {
		d.ptrace = readPtraceScope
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
	if d.closer == nil {
		d.closer = newLaunchCloser(d.life, d.clock, d.logf)
	}
	d.armed, d.refused = map[string]bool{}, map[string]string{}
	return d
}

// ptraceScopeFile is the kernel's ptrace floor: a kernel interface, not a
// path of the layout.
const ptraceScopeFile = "/proc/sys/kernel/yama/ptrace_scope"

// readPtraceScope reads the kernel's ptrace floor, at most 16 bytes, without
// following a link, as the launcher reads it (launcher.ReadPtraceScope, which
// the daemon does not import).
func readPtraceScope() ([]byte, error) {
	fd, err := unix.Open(ptraceScopeFile, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("leaddaemon: the ptrace floor cannot be opened")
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
			return nil, errors.New("leaddaemon: the ptrace floor cannot be read")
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

// Preflight is the drive's check before a start card is asked for, and again
// before the bind (N7 section 7): the kernel's ptrace floor must be 2 or more
// (ptrace-scope; a value it cannot read is the same), and the role must not be
// one the restart pass has not closed yet (restart-closing). It reads nothing
// else, calls nothing and writes nothing. It is not a trusted check: the
// launcher's read at both starts is; it spares the owner a card that the
// launcher would refuse after the grant was spent.
func (d *managedDrive) Preflight(role leadrole.Role) error {
	if b, err := d.ptrace(); err != nil || !ptraceFloorOK(b) {
		return &DriveRefusal{Code: codePtraceScope}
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
func (d *managedDrive) arm(role string) {
	d.mu.Lock()
	d.armed[role] = true
	d.mu.Unlock()
}

// disarm removes the role's arm, whether or not it was drawn.
func (d *managedDrive) disarm(role string) {
	d.mu.Lock()
	delete(d.armed, role)
	d.mu.Unlock()
}

// takeArm takes the role's arm, once.
func (d *managedDrive) takeArm(role string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.armed[role] {
		return false
	}
	delete(d.armed, role)
	return true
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
	if errors.As(err, &r) && spec.Unit == l.Holder() && isCode(r.Code) {
		l.d.noteRefusal(spec.Unit, r.Code)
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
	if !d.takeArm(rec.Role) {
		return c.Launch(line)
	}
	s, err := d.secrets.draw(rec.Unit.Name)
	if err != nil {
		return nil, err
	}
	var hs brokerwire.HolderSecret
	copy(hs[:], s)
	clear(s)
	return c.LaunchWithSecret(line, hs)
}

// formatResult is the log line of a drive's result: codes and the daemon's
// own launch ID only.
func formatResult(g StartGrant, res DriveResult) string {
	return fmt.Sprintf("managed start of %s/%s, card %s: %s, %s, launch %d/%s, last phase %q",
		SafeText(g.Project), SafeText(g.Role), SafeText(g.Decision.CardID), res.Result, res.Reason,
		res.Launch.Epoch, res.Launch.Intent, res.LastPhase)
}
