//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/leadrole"
)

// This file is the dev launch build's one request on the root admin socket
// (dev launch note R10, R11): root asks the daemon to raise the seat's start
// card for one lead, `ataniqd devlaunch request-start PROJECT ROLE`. It is in
// no other build: devlaunch_off_request_linux.go is its counterpart and holds
// only the stubs that the seam in admin_linux.go and admin_wire_linux.go calls.
//
// The operation is not one of the eight of [AdminOps]. The release admin
// socket keeps no start, and no word of the eight names one (N4 1.4, 4.2);
// this build adds a ninth request of its own, with its own frame kind (0x40)
// and its own refusal words, and the seam accepts those words only in the
// reply to this request. The seat decides: the request only asks, and an
// approval of the start card is handed to a start port ([DevStarter]) and to
// nothing else. The operation starts nothing, listens on nothing and opens no
// file; managed-control-ops deletes it once the desk can ask for a window.

// AdminDevRequestStart is the dev launch build's request to raise the start
// card of one lead. It is not in [AdminOps].
const AdminDevRequestStart AdminOp = "devlaunch.request-start"

// adminDevKind is the frame kind of [AdminDevRequestStart]: none of the
// kinds of the eight operations, the hello or the replies.
const adminDevKind byte = 0x40

// AdminDevRequestParams is the params of [AdminDevRequestStart]. Both members
// are required and follow the grammar of a project name (leadrole.ValidProject).
type AdminDevRequestParams struct {
	Project string `json:"project"`
	Role    string `json:"role"`
}

// AdminDevRequested is the result of [AdminDevRequestStart]: the card that was
// raised. The code is in this reply and nowhere else.
type AdminDevRequested struct {
	// Card is the card's id, Code its short code (the seat shows the same
	// one) and ExpiresAt when it ends undecided, a record time.
	Card      string `json:"card"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
	// Project, Role and Target name the lead.
	Project string `json:"project"`
	Role    string `json:"role"`
	Target  string `json:"target"`
	// Supersedes is the launch the start follows and how it ended, as the
	// card shows it, or "" for the role's first launch.
	Supersedes string `json:"supersedes"`
	// WaiverSHA256 and WaiverNotAfter name the dev waiver the request was
	// checked against and when it ends.
	WaiverSHA256   string `json:"waiver_sha256"`
	WaiverNotAfter string `json:"waiver_not_after"`
}

// The refusal words of [AdminDevRequestStart], beyond the base words
// malformed, failed and unknown-op. None is a word of [AdminWords].
const (
	AdminDevWaiverOff         = "waiver-off"
	AdminDevWaiverInvalid     = "waiver-invalid"
	AdminDevWaiverExpired     = "waiver-expired"
	AdminDevWaiverNotYetValid = "waiver-not-yet-valid"
	AdminDevMachineMismatch   = "machine-mismatch"
	AdminDevProductionPins    = "production-pins-missing"
	AdminDevSunset            = "devlaunch-sunset"
	AdminDevProductionHost    = "production-host"
	AdminDevOutOfScope        = "out-of-scope"
	AdminDevPhase             = "phase"
	AdminDevLeadUnknown       = "lead-unknown"
	AdminDevLeadRunning       = "lead-running"
	AdminDevLaunchGate        = "launch-gate"
	AdminDevPlanInvalid       = "plan-invalid"
	AdminDevPlanChanged       = "plan-changed"
	AdminDevRequestWaiting    = "request-waiting"
	AdminDevSeatUnreachable   = "seat-unreachable"
	AdminDevCardsFull         = "cards-full"
)

// AdminDevWords returns the dev refusal words, in a fixed order.
func AdminDevWords() []string {
	return []string{
		AdminDevWaiverOff, AdminDevWaiverInvalid, AdminDevWaiverExpired, AdminDevWaiverNotYetValid,
		AdminDevMachineMismatch, AdminDevProductionPins,
		AdminDevSunset, AdminDevProductionHost, AdminDevOutOfScope, AdminDevPhase,
		AdminDevLeadUnknown, AdminDevLeadRunning, AdminDevLaunchGate, AdminDevPlanInvalid, AdminDevPlanChanged,
		AdminDevRequestWaiting, AdminDevSeatUnreachable, AdminDevCardsFull,
	}
}

// devAdminKind is the seam of [AdminOpKind]: the one kind this build adds.
func devAdminKind(op AdminOp) (byte, bool) {
	if op == AdminDevRequestStart {
		return adminDevKind, true
	}
	return 0, false
}

// devAdminWord is the seam of [AdminCall]: whether w is a dev refusal word of
// a call of the dev request. A dev word in the reply to any other operation is
// not one.
func devAdminWord(op AdminOp, w string) bool {
	return op == AdminDevRequestStart && slices.Contains(AdminDevWords(), w)
}

// adminDev is the dev request's attachment of an [Admin].
type adminDev struct {
	svc atomic.Pointer[DevRequests]
}

// AttachDevRequests attaches the dev request's service once, before
// [Admin.Serve]. It refuses a nil, a service whose cards are not attached yet
// ([DevRequests.AttachCards]) and a second call. An Admin with nothing
// attached answers the request's kind with unknown-op.
func (s *Admin) AttachDevRequests(d *DevRequests) error {
	switch {
	case d == nil:
		return errors.New("admin: no dev request service")
	case !d.attached():
		return errors.New("admin: the dev request service has no cards attached")
	case !s.dev.svc.CompareAndSwap(nil, d):
		return errors.New("admin: a dev request service is attached already")
	}
	return nil
}

// runDev is the seam of [Admin.run]: the dev request's kind, decoded strictly,
// or unknown-op for every other kind and when nothing is attached.
func (s *Admin) runDev(f frame.Frame) (any, error) {
	d := s.dev.svc.Load()
	if f.Kind != adminDevKind || d == nil {
		return nil, refuse(AdminUnknownOp)
	}
	var p AdminDevRequestParams
	if err := frame.Unmarshal(f.Body, &p, adminBodyMax); err != nil || !leadrole.ValidProject(p.Project) || !leadrole.ValidProject(p.Role) {
		return nil, refuse(AdminMalformed)
	}
	out, err := d.request(p)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DevStartPlanner is the port that says what a start of one lead would be: the
// lead's target, the launch it follows and the values of the start block. It
// reads and starts nothing. The composition implements it (m06-run-core); this
// package has no implementation.
type DevStartPlanner interface {
	// PlanStart returns the plan of the start of the role of the project, or
	// ErrDevLeadUnknown, ErrDevLeadRunning, ErrDevLaunchGate or another error.
	PlanStart(project, role string) (DevStartPlan, error)
}

// DevStarter is the port an approval of the start card is handed to, and
// nothing else is: the decision the seat signed. Its implementation is
// managed-start-drive's.
type DevStarter interface {
	// BeginStart is called only from the card's decider, on an approval, after
	// the decider's recheck (plan, waiver, host, sunset). It must return once
	// the start is queued, and must not call into [ControlCards]. An error
	// makes the card void.
	BeginStart(plan DevStartPlan, d controlcard.Decision) error
}

// DevStartPlan is a start of one lead as the planner sees it.
type DevStartPlan struct {
	Project string
	Role    string
	// Target is the lead as the desk's directory names it, and Launch the
	// launch it follows, or "" for the role's first launch.
	Target deskcontrol.Target
	Launch deskcontrol.LaunchID
	// Start is the card's start block, with WindowOpened and WindowEpoch
	// zero: the service sets them to the request's.
	Start controlcard.Start
}

// The refusals of [DevStartPlanner.PlanStart] that have a word of their own;
// any other error is plan-invalid.
var (
	ErrDevLeadUnknown = errors.New("devlaunch: the lead is not known")
	ErrDevLeadRunning = errors.New("devlaunch: the lead is running")
	ErrDevLaunchGate  = errors.New("devlaunch: the launch gate refuses the start")
)

// devRootClientID is the client id of the one reserved desk of the dev
// request, and devRootAccount its account.
const (
	devRootClientID = "devlaunch-root"
	devRootAccount  = "root"
)

// DevRequestsConfig is what a [DevRequests] is made of. Every field is
// required but Log.
type DevRequestsConfig struct {
	// Issuer is the instance authority, the Issuer of every desk principal.
	Issuer string
	// Activation reads the dev waiver; the composition passes activation.Load.
	Activation func() activation.State
	// Host says whether this host is the scratch machine: nil when it is, an
	// error when it shows a production marker. The composition passes
	// hostlayout.CheckHost over the real root and the daemon's path.
	Host func() error
	// Planner and Starter are the ports.
	Planner DevStartPlanner
	Starter DevStarter
	// Now is the clock the control cards use; Rand the source of the
	// request's connection id and nonce.
	Now  func() time.Time
	Rand io.Reader
	// Log receives one line for what the service did; nil discards it. No
	// line holds a code, a nonce or a connection id.
	Log func(format string, a ...any)
}

// DevRequests is the service of [AdminDevRequestStart]. Make one with
// [NewDevRequests]. It is safe for concurrent use.
//
// The composition is: NewDevRequests; then NewControlCards with
// [DevRequests.Desk] of the real desk as its Desk and [DevRequests.DeskName]
// added to its Desks (never to the admin service's); then
// [DevRequests.AttachCards]; then [Admin.AttachDevRequests]. The wrapper is
// given to NewControlCards only, and nothing else (the admin service, the
// managed server, the journal, the directory) gets it, so the root desk's
// window exists only in the gate's view.
type DevRequests struct {
	cfg DevRequestsConfig

	mu    sync.Mutex
	cards *ControlCards
}

// NewDevRequests makes the service. It refuses a config with a required field
// missing.
func NewDevRequests(cfg DevRequestsConfig) (*DevRequests, error) {
	switch {
	case cfg.Issuer == "", cfg.Activation == nil, cfg.Host == nil, cfg.Planner == nil, cfg.Starter == nil, cfg.Now == nil, cfg.Rand == nil:
		return nil, errors.New("dev requests: a required field is missing")
	}
	return &DevRequests{cfg: cfg}, nil
}

// DeskName is the reserved desk of the dev request: the account root and the
// principal devlaunch-root.
func (d *DevRequests) DeskName() ControlDeskName {
	return ControlDeskName{Principal: d.root(), Account: devRootAccount}
}

func (d *DevRequests) root() clientapi.Principal {
	return clientapi.Principal{Issuer: d.cfg.Issuer, ClientID: devRootClientID}
}

// AttachCards attaches the control cards the service raises the start card
// on, once, after [NewControlCards] was given [DevRequests.Desk] and
// [DevRequests.DeskName]. It refuses a nil, a service that does not list the
// reserved desk, and a second call.
func (d *DevRequests) AttachCards(c *ControlCards) error {
	if c == nil {
		return errors.New("dev requests: no control cards")
	}
	if _, ok := c.deskOf(d.root()); !ok {
		return errors.New("dev requests: the control cards do not list the dev request's desk")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cards != nil {
		return errors.New("dev requests: the control cards are attached already")
	}
	d.cards = c
	return nil
}

func (d *DevRequests) attached() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cards != nil
}

// request is the operation. The checks come in the next commit.
func (d *DevRequests) request(AdminDevRequestParams) (AdminDevRequested, error) {
	return AdminDevRequested{}, refuse(AdminFailed)
}
