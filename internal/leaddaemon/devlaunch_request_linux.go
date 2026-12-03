//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"encoding/hex"
	"errors"
	"io"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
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
	// the decider's recheck (plan, waiver, host, sunset), once, with the plan
	// the card shows and the decision the seat signed (its CardSHA256 is the
	// digest of that card). It must return once the start is queued, and must
	// not call into [ControlCards]. An error makes the card void.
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
	// Start is the card's start block. The planner returns it with
	// WindowOpened and WindowEpoch zero; the service sets them to the
	// request's (the card's), and the plan the start port gets has them set.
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
// required but Log and Expiry.
type DevRequestsConfig struct {
	// Expiry binds requests and grants to the lifetime of this daemon run.
	Expiry *DevExpiry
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

	// mu guards the fields below. It is never held across a call of the
	// control cards, a port, the log or the inner desk (the lock rule of
	// controlgate_linux.go): ControlCards.RaiseStart reads the root desk's
	// State, which takes it.
	mu    sync.Mutex
	cards *ControlCards
	epoch uint64
	req   *devRequest
}

// devRequest is the one request of the service, from the moment it is
// reserved until it is taken out (decided, withdrawn or failed) or the card's
// end passes. It is the root desk's one "window": the connection, the epoch
// and the one lead the start card is raised under.
type devRequest struct {
	epoch uint64
	conn  deskcontrol.ConnID
	nonce string
	// at is the request's time, which a start card shows as the window's
	// opening and the connection's.
	at time.Time
	// ends is the card's end: at first the request's time plus the gate's
	// start card life, then the card's own.
	ends time.Time
	// plan is the planner's plan with the window fields set to the card's.
	plan   DevStartPlan
	digest string
	card   string
}

// NewDevRequests makes the service. It refuses a config with a required field
// missing.
func NewDevRequests(cfg DevRequestsConfig) (*DevRequests, error) {
	switch {
	case cfg.Issuer == "", cfg.Activation == nil, cfg.Host == nil, cfg.Planner == nil, cfg.Starter == nil, cfg.Now == nil, cfg.Rand == nil:
		return nil, errors.New("dev requests: a required field is missing")
	}
	cfg.Rand = &lockedReader{r: cfg.Rand}
	return &DevRequests{cfg: cfg}, nil
}

func (d *DevRequests) logf(format string, a ...any) {
	if d.cfg.Log != nil {
		d.cfg.Log(format, a...)
	}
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

func (d *DevRequests) cardsRef() *ControlCards {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cards
}

// isDevRoot reports whether p is the reserved desk's principal, whatever its
// issuer: nothing with that client id ever reaches the real desk.
func isDevRoot(p deskcontrol.Principal) bool { return p.ClientID == devRootClientID }

// devRootDesk is the [ControlDesk] the control cards are given in place of the
// real desk. It implements every method itself and embeds none: for every
// principal but the reserved desk's it calls the inner desk unchanged, and for
// the reserved desk's it answers from the request and never calls the inner
// one, so the real desk never sees the principal (its BrakeOffFromSeat and
// LockFromSeat would keep state for any principal of a valid form, and journal
// an event). A method added to [ControlDesk] fails the dev build here until
// it is decided for the reserved desk.
type devRootDesk struct {
	inner ControlDesk
	d     *DevRequests
}

var _ ControlDesk = (*devRootDesk)(nil)

// Desk returns the wrapper of inner for the control cards. It is given to
// [NewControlCards] and to nothing else: the admin service, the managed
// server, the journal and the directory keep the real desk, so the root desk's
// window exists only in the gate's view.
func (d *DevRequests) Desk(inner ControlDesk) ControlDesk { return &devRootDesk{inner: inner, d: d} }

// State of the reserved desk is the request, as one window that allows start
// on one target at the launch the plan follows, open from the moment the
// request is reserved until it is taken out or its card's end passes; for any
// other principal it is the inner desk's. The window's epoch and opening are
// the card's: for the root desk, the "window" of a dev request is the request.
func (w *devRootDesk) State(p deskcontrol.Principal) deskcontrol.State {
	if !isDevRoot(p) {
		return w.inner.State(p)
	}
	now := w.d.cfg.Now()
	w.d.mu.Lock()
	defer w.d.mu.Unlock()
	r := w.d.req
	if r == nil || !now.Before(r.ends) {
		return deskcontrol.State{}
	}
	return deskcontrol.State{
		Conn: r.conn, HasConn: true, ConnOpened: r.at,
		Window: &deskcontrol.Window{
			Principal: w.d.root(), Conn: r.conn, Epoch: r.epoch,
			Targets:  []deskcontrol.TargetRef{{Target: r.plan.Target, Launch: r.plan.Launch}},
			Ops:      []deskcontrol.Op{deskcontrol.OpStart},
			OpenedAt: r.at, IdleDeadline: r.ends, AbsoluteDeadline: r.ends,
		},
	}
}

func (w *devRootDesk) Decide(id deskcontrol.RequestID, approve bool) (deskcontrol.Outcome, error) {
	return w.inner.Decide(id, approve)
}

// CloseFromSeatAt of the reserved desk withdraws the waiting request, and the
// card ends withdrawn: the owner closes the "window" the seat shows. Another
// epoch is [deskcontrol.ErrWindowChanged] and none waiting
// [deskcontrol.ErrNoWindow].
func (w *devRootDesk) CloseFromSeatAt(p deskcontrol.Principal, epoch uint64) error {
	if !isDevRoot(p) {
		return w.inner.CloseFromSeatAt(p, epoch)
	}
	now := w.d.cfg.Now()
	w.d.mu.Lock()
	r, cards := w.d.req, w.d.cards
	switch {
	case r == nil || !now.Before(r.ends):
		w.d.mu.Unlock()
		return deskcontrol.ErrNoWindow
	case r.epoch != epoch:
		w.d.mu.Unlock()
		return deskcontrol.ErrWindowChanged
	}
	w.d.req = nil
	w.d.mu.Unlock()
	cards.Observe(deskcontrol.Event{Kind: deskcontrol.EventClosed, Principal: p, Epoch: epoch, At: now})
	w.d.logf("devlaunch: the seat closed the dev start request, epoch %d", epoch)
	return nil
}

// LockFromSeat, BrakeOffFromSeat and UnlockAt of the reserved desk are refused
// as a bad request and call nothing: it has no lock and no brake, and the owner
// denies the card instead.
func (w *devRootDesk) LockFromSeat(p deskcontrol.Principal) error {
	if isDevRoot(p) {
		return deskcontrol.ErrBadRequest
	}
	return w.inner.LockFromSeat(p)
}

func (w *devRootDesk) BrakeOffFromSeat(p deskcontrol.Principal) error {
	if isDevRoot(p) {
		return deskcontrol.ErrBadRequest
	}
	return w.inner.BrakeOffFromSeat(p)
}

func (w *devRootDesk) UnlockAt(p deskcontrol.Principal, gen uint64) error {
	if isDevRoot(p) {
		return deskcontrol.ErrBadRequest
	}
	return w.inner.UnlockAt(p, gen)
}

func (d *DevRequests) waiver(now time.Time) (*activation.Verified, string) {
	if d.cfg.Expiry.expired() {
		return nil, AdminDevWaiverExpired
	}
	return devWaiver(d.cfg.Activation(), now)
}

// devWaiver reads a waiver state as a request needs it: the verified waiver,
// or the word of the refusal. A waiver that is valid but whose end has passed
// is refused as expired whatever the reader said.
func devWaiver(st activation.State, now time.Time) (*activation.Verified, string) {
	switch st.Status {
	case activation.Off:
		return nil, AdminDevWaiverOff
	case activation.Invalid:
		if st.Reason != nil {
			switch st.Reason.Reason {
			case activation.ReasonWaiverExpired:
				return nil, AdminDevWaiverExpired
			case activation.ReasonWaiverNotYetValid:
				return nil, AdminDevWaiverNotYetValid
			case activation.ReasonMachineMismatch:
				return nil, AdminDevMachineMismatch
			case activation.ReasonProductionPinsMissing:
				return nil, AdminDevProductionPins
			case activation.ReasonSunset:
				return nil, AdminDevSunset
			}
		}
		return nil, AdminDevWaiverInvalid
	case activation.Valid:
		v := st.Verified
		if v == nil {
			return nil, AdminDevWaiverInvalid
		}
		end, err := time.Parse("2006-01-02T15:04:05Z", v.Record.Waiver.NotAfter)
		switch {
		case err != nil:
			return nil, AdminDevWaiverInvalid
		case !now.Before(end):
			return nil, AdminDevWaiverExpired
		case v.Record.CheckPhase(activation.OpStart) != nil:
			return nil, AdminDevPhase
		}
		return v, ""
	}
	return nil, AdminDevWaiverInvalid
}

// devPlanOK reports whether a plan is the plan of the request: the lead it
// names is the one asked for, its target and launch are of the journal's
// grammar, and its window fields are zero.
func devPlanOK(plan DevStartPlan, project, role string) bool {
	s := plan.Start
	return plan.Project == project && plan.Role == role && s.Key.Project == project && s.Key.Role == role && s.Role == project+"/"+role &&
		adminTargetOK(string(plan.Target)) && (plan.Launch == "" || adminTargetOK(string(plan.Launch))) &&
		s.WindowOpened == "" && s.WindowEpoch == 0
}

// devSupersedes is how a reply and the command show the launch a start follows.
func devSupersedes(s *controlcard.Supersedes) string {
	if s == nil {
		return ""
	}
	return controlcard.Launch{RoleEpoch: s.RoleEpoch, Intent: s.Intent}.Short() + " (" + s.Outcome + ")"
}

// refused logs the refusal of a request, with a detail that is no secret, and
// returns it.
func (d *DevRequests) refused(project, role, word string, detail string) error {
	if detail != "" {
		d.logf("devlaunch: request-start for %s/%s refused: %s (%s)", project, role, word, detail)
	} else {
		d.logf("devlaunch: request-start for %s/%s refused: %s", project, role, word)
	}
	return refuse(word)
}

// busyLocked reports whether a request waits whose card has not run out, and
// forgets one whose end has passed; d.mu is held.
func (d *DevRequests) busyLocked(now time.Time) bool {
	if d.req != nil && !now.Before(d.req.ends) {
		d.req = nil
	}
	return d.req != nil
}

// request is the operation (see the file's doc comment and the brief's step
// list): the checks in their order, the first failure answers and nothing after
// it runs, then the request is reserved and the start card raised.
func (d *DevRequests) request(p AdminDevRequestParams) (AdminDevRequested, error) {
	project, role := p.Project, p.Role
	now := d.cfg.Now()
	if err := hostlayout.CheckSunset(now); err != nil {
		return AdminDevRequested{}, d.refused(project, role, AdminDevSunset, "")
	}
	if err := d.cfg.Host(); err != nil {
		return AdminDevRequested{}, d.refused(project, role, AdminDevProductionHost, SafeText(err.Error()))
	}
	v, word := d.waiver(now)
	if word != "" {
		return AdminDevRequested{}, d.refused(project, role, word, "")
	}
	d.mu.Lock()
	busy, cards := d.busyLocked(now), d.cards
	d.mu.Unlock()
	if busy {
		return AdminDevRequested{}, d.refused(project, role, AdminDevRequestWaiting, "")
	}
	if !cards.Reachable() {
		return AdminDevRequested{}, d.refused(project, role, AdminDevSeatUnreachable, "")
	}
	plan, err := d.cfg.Planner.PlanStart(project, role)
	switch {
	case errors.Is(err, ErrDevLeadUnknown):
		return AdminDevRequested{}, d.refused(project, role, AdminDevLeadUnknown, "")
	case errors.Is(err, ErrDevLeadRunning):
		return AdminDevRequested{}, d.refused(project, role, AdminDevLeadRunning, "")
	case errors.Is(err, ErrDevLaunchGate):
		return AdminDevRequested{}, d.refused(project, role, AdminDevLaunchGate, "")
	case err != nil:
		return AdminDevRequested{}, d.refused(project, role, AdminDevPlanInvalid, SafeText(err.Error()))
	case !devPlanOK(plan, project, role):
		return AdminDevRequested{}, d.refused(project, role, AdminDevPlanInvalid, "the plan is not the request's")
	}
	if err := v.Record.CheckScope(plan.Start.Key.Home, project); err != nil {
		return AdminDevRequested{}, d.refused(project, role, AdminDevOutOfScope, "")
	}
	if plan.Start.Supersedes != nil {
		prior := *plan.Start.Supersedes
		plan.Start.Supersedes = &prior
	}
	var id [16]byte
	var nb [16]byte
	if _, err := io.ReadFull(d.cfg.Rand, id[:]); err != nil {
		return AdminDevRequested{}, d.fail(project, role, "no random bytes")
	}
	if _, err := io.ReadFull(d.cfg.Rand, nb[:]); err != nil {
		return AdminDevRequested{}, d.fail(project, role, "no random bytes")
	}
	nonce := hex.EncodeToString(nb[:])

	// Reserve: two connections can be here at once; the loser is not raised.
	d.mu.Lock()
	if d.busyLocked(now) {
		d.mu.Unlock()
		return AdminDevRequested{}, d.refused(project, role, AdminDevRequestWaiting, "")
	}
	d.epoch++
	plan.Start.WindowOpened, plan.Start.WindowEpoch = record.FormatTime(now), int(d.epoch)
	r := &devRequest{epoch: d.epoch, conn: deskcontrol.ConnID(id), nonce: nonce, at: now, ends: now.Add(cgStartLife), plan: plan, digest: v.Digest}
	d.req = r
	d.mu.Unlock()

	ref, err := cards.RaiseStart(d.root(), r.conn, r.epoch, nonce, plan.Start, d.decider(r.epoch))
	if err != nil {
		d.mu.Lock()
		if d.req == r {
			d.req = nil
		}
		d.mu.Unlock()
		switch {
		case errors.Is(err, ErrSeatUnreachable):
			return AdminDevRequested{}, d.refused(project, role, AdminDevSeatUnreachable, "")
		case errors.Is(err, ErrStartCardOutstanding):
			return AdminDevRequested{}, d.refused(project, role, AdminDevRequestWaiting, "")
		case errors.Is(err, ErrCardsFull):
			return AdminDevRequested{}, d.refused(project, role, AdminDevCardsFull, "")
		case errors.Is(err, ErrCardInvalid):
			return AdminDevRequested{}, d.refused(project, role, AdminDevPlanInvalid, "the card does not encode")
		}
		return AdminDevRequested{}, d.fail(project, role, SafeText(err.Error()))
	}
	d.mu.Lock()
	still := d.req == r
	if still {
		r.card, r.ends = ref.ID, ref.ExpiresAt
	}
	d.mu.Unlock()
	if !still {
		// The seat closed the request between its reservation and the card:
		// the card is withdrawn, and nothing is promised.
		cards.Observe(deskcontrol.Event{Kind: deskcontrol.EventClosed, Principal: d.root(), Epoch: r.epoch, At: now})
		return AdminDevRequested{}, d.fail(project, role, "the request ended before its card was raised")
	}
	d.logf("devlaunch: start card %s raised for %s/%s, waiver %s, ends %s", ref.ID, project, role, v.Digest, record.FormatTime(ref.ExpiresAt))
	return AdminDevRequested{
		Card: ref.ID, Code: ref.Code, ExpiresAt: record.FormatTime(ref.ExpiresAt),
		Project: project, Role: role, Target: string(plan.Target), Supersedes: devSupersedes(plan.Start.Supersedes),
		WaiverSHA256: v.Digest, WaiverNotAfter: v.Record.Waiver.NotAfter,
	}, nil
}

// fail logs an error of the operation, which answers failed, and returns it.
func (d *DevRequests) fail(project, role, detail string) error {
	d.logf("devlaunch: request-start for %s/%s failed: %s", project, role, detail)
	return refuse(AdminFailed)
}

// decider is the start card's decider of the request at epoch (the contract
// of [StartDecider]: it binds and starts nothing itself).
//
// It is called once, without the service's mutex, with the owner's decision.
// Unless the request still waits at that epoch it returns an error, so the card
// is void; otherwise it takes the request out, whatever happens next, so the
// root desk's window is gone and nothing can use the card again. A denial calls
// nothing. An approval rechecks the sunset, the host, the waiver (the same one
// as at the request, in scope and in phase) and the plan, and only then hands
// the decision to the start port; any failure returns an error, the card is
// void and the start port is not called. A card that runs out, is withdrawn or
// is denied never reaches the start port.
func (d *DevRequests) decider(epoch uint64) StartDecider {
	return func(approve bool, dec controlcard.Decision) error {
		now := d.cfg.Now()
		d.mu.Lock()
		r := d.req
		waits := r != nil && r.epoch == epoch && now.Before(r.ends)
		if waits {
			d.req = nil
		}
		d.mu.Unlock()
		if !waits {
			d.logf("devlaunch: the decision of a start card that is not the waiting request (epoch %d) is void", epoch)
			return errors.New("dev requests: the request is not the one waiting")
		}
		lead := r.plan.Project + "/" + r.plan.Role
		if !approve {
			d.logf("devlaunch: the start card %s for %s was denied", dec.CardID, lead)
			return nil
		}
		if word := d.recheck(r); word != "" {
			d.logf("devlaunch: the approval of the start card %s for %s is void: %s", dec.CardID, lead, word)
			return errors.New("dev requests: the approval is void: " + word)
		}
		if err := d.cfg.Starter.BeginStart(devClonePlan(r.plan), dec); err != nil {
			d.logf("devlaunch: the start card %s for %s was approved and the start port refused it: %s", dec.CardID, lead, SafeText(err.Error()))
			return err
		}
		d.logf("devlaunch: the start card %s for %s was approved and handed to the start port, waiver %s", dec.CardID, lead, r.digest)
		return nil
	}
}

// recheck is what an approval is held to again: the checks of the request that
// can have changed since it was raised. It returns the word of the first that
// fails, or "".
func (d *DevRequests) recheck(r *devRequest) string {
	return d.recheckPlan(r.plan, r.digest)
}

// RecheckPlan is the request's recheck of a plan that does not need the
// request, for the managed start's drive (its recheck (a) and (b) of a root
// desk's grant): the sunset, the host, a valid waiver in phase and in scope for
// the plan's home and project, and the plan again. It returns the word of the
// first that fails, or "". The waiver's digest is the decider's own check, made
// once before the grant.
func (d *DevRequests) RecheckPlan(plan DevStartPlan) string {
	return d.recheckPlan(plan, "")
}

// recheckPlan is recheck with the waiver's digest compared when digest is set.
func (d *DevRequests) recheckPlan(want DevStartPlan, digest string) string {
	now := d.cfg.Now()
	if hostlayout.CheckSunset(now) != nil {
		return AdminDevSunset
	}
	if d.cfg.Host() != nil {
		return AdminDevProductionHost
	}
	v, word := d.waiver(now)
	switch {
	case word != "":
		return word
	case digest != "" && v.Digest != digest:
		return "waiver-changed"
	case v.Record.CheckScope(want.Start.Key.Home, want.Project) != nil:
		return AdminDevOutOfScope
	}
	plan, err := d.cfg.Planner.PlanStart(want.Project, want.Role)
	if err != nil {
		return AdminDevPlanChanged
	}
	// The window fields are the card's, not the planner's.
	plan.Start.WindowOpened, plan.Start.WindowEpoch = want.Start.WindowOpened, want.Start.WindowEpoch
	if !reflect.DeepEqual(plan, want) {
		return AdminDevPlanChanged
	}
	return ""
}

// devClonePlan copies a plan, so the start port holds nothing the service does.
func devClonePlan(p DevStartPlan) DevStartPlan {
	if p.Start.Supersedes != nil {
		prior := *p.Start.Supersedes
		p.Start.Supersedes = &prior
	}
	return p
}
