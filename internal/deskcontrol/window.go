package deskcontrol

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"time"

	"ataniq/internal/approval/controlcard"
)

// opOrder is the one order in which a window lists its operations.
var opOrder = []Op{OpStop, OpStart, OpSend, OpInterrupt}

// WindowRequest is what the console asks for with "window.request".
type WindowRequest struct {
	// Targets are the leads, each at the launch ID the console read from the
	// directory: 1 to [controlcard.MaxTargets], none twice.
	Targets []TargetRef
	// Ops are the operations to allow, within the built phase.
	Ops []Op
	// Nonce is the request's nonce: 16 to 64 lower-case hexadecimal digits.
	Nonce string
}

// Outcome is the result of a decision that took effect.
type Outcome struct {
	Kind RequestKind
	// Approved is false for a denial.
	Approved bool
	// Window is the window that opened or replaced the old one, when Approved.
	Window *Window
}

// Authorization is the proof that an operation passed the window checks at one
// epoch. It is a value; holding it grants nothing once the epoch has passed:
// [Desk.Effected] and [Desk.StartRebind] check the epoch again.
type Authorization struct {
	Principal Principal
	Conn      ConnID
	Epoch     uint64
	Ref       TargetRef
	Op        Op
}

func validNonce(s string) bool {
	if len(s) < 16 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func (d *Desk) validTargets(refs []TargetRef) bool {
	if len(refs) == 0 || len(refs) > controlcard.MaxTargets {
		return false
	}
	for i, r := range refs {
		if !validTarget(r.Target) || !validLaunch(r.Launch, true) {
			return false
		}
		for _, o := range refs[:i] {
			if o.Target == r.Target {
				return false
			}
		}
	}
	return true
}

// normOps checks ops against the built phase and returns them in the one
// order, or false.
func (d *Desk) normOps(ops []Op) ([]Op, bool) {
	if len(ops) == 0 {
		return nil, false
	}
	var out []Op
	for _, o := range opOrder {
		n := 0
		for _, got := range ops {
			if got == o {
				n++
			}
		}
		switch {
		case n > 1:
			return nil, false
		case n == 1:
			if !slices.Contains(d.ops, o) {
				return nil, false
			}
			out = append(out, o)
		}
	}
	return out, len(out) == len(ops)
}

// current reports whether every target is a current row of the principal's
// directory at the launch the reference names.
func (d *Desk) current(p Principal, refs []TargetRef) bool {
	for _, r := range refs {
		if got, ok := d.dir.Launch(p, r.Target); !ok || got != r.Launch {
			return false
		}
	}
	return true
}

func (d *Desk) newRequest(kind RequestKind, ps *principal, conn ConnID, nonce string, refs []TargetRef, ops []Op, epoch uint64) (*request, error) {
	code, err := d.coder.Next()
	if err != nil {
		return nil, err
	}
	id, err := d.random(16)
	if err != nil {
		return nil, err
	}
	now := d.now()
	absolute := now.Add(d.lim.AbsoluteTimeout)
	// Add keeps the monotonic reading while rounding down to the card's second.
	absolute = absolute.Add(-time.Duration(absolute.Nanosecond()))
	return &request{
		id: RequestID(id), kind: kind, conn: conn, nonce: nonce, code: code,
		targets: slices.Clone(refs), ops: slices.Clone(ops), epoch: epoch,
		requested: now, expires: now.Add(d.lim.RequestTTL),
		absolute: absolute, closesBy: absolute.Round(0),
	}, nil
}

func digestText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// raise replaces the pending request and records its immutable scope.
func (d *Desk) raise(ps *principal, r *request, prepare func(RequestInfo) string) {
	d.withdraw(ps, "replaced")
	ps.pending = r
	ps.requests = append(ps.requests, r.requested)
	audit := &RequestAudit{
		Targets: slices.Clone(r.targets), Ops: slices.Clone(r.ops), NonceDigest: digestText(r.nonce), ShortCodeDigest: digestText(r.code),
		IdleLimit: d.lim.IdleTimeout, AbsoluteLimit: d.lim.AbsoluteTimeout, RequestTTL: d.lim.RequestTTL,
	}
	if prepare != nil {
		info := d.info(ps, r)
		d.post(func() { audit.CardDigest = prepare(*info) })
	}
	d.emit(Event{Kind: EventRequested, WindowRequest: audit, Principal: ps.p, Conn: r.conn, Request: r.id, Epoch: r.epoch, Reason: string(r.kind)})
}

// Request takes "window.request" from the live control connection conn of p.
// It refuses, changing nothing, when the connection is not the live one, the
// principal is locked, a window is open, the principal already made
// [Limits].RequestsPerHour requests (a renewal counts as one) in the last
// hour, the request is
// malformed or asks for an operation outside the built phase, or a target is
// not a current directory row at the launch named. It draws a fresh short
// code and replaces the connection's earlier pending request, which is
// withdrawn: one request is outstanding per principal. The returned
// [RequestInfo] holds the request ID, the code and when it expires.
func (d *Desk) Request(p Principal, conn ConnID, req WindowRequest) (RequestInfo, error) {
	return d.RequestWithCard(p, conn, req, nil)
}

// RequestWithCard prepares the managed card outside the mutex, before the
// request reaches the journal. prepare returns the canonical card digest or
// an empty string if preparation failed. It must not publish the card.
func (d *Desk) RequestWithCard(p Principal, conn ConnID, req WindowRequest, prepare func(RequestInfo) string) (RequestInfo, error) {
	ops, ok := d.normOps(req.Ops)
	if !ok || !validNonce(req.Nonce) || !d.validTargets(req.Targets) {
		return RequestInfo{}, ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return RequestInfo{}, ErrNoConnection
	}
	d.expire(ps)
	switch {
	case ps.locked:
		return RequestInfo{}, ErrLocked
	case ps.window != nil:
		return RequestInfo{}, ErrWindowOpen
	}
	if d.windowRateLimited(ps) {
		return RequestInfo{}, ErrRate
	}
	if !d.current(p, req.Targets) {
		return RequestInfo{}, ErrNoTarget
	}
	r, err := d.newRequest(KindWindow, ps, conn, req.Nonce, req.Targets, ops, 0)
	if err != nil {
		return RequestInfo{}, err
	}
	d.raise(ps, r, prepare)
	return *d.info(ps, r), nil
}

func (w *window) holds(t Target) *TargetRef {
	for i := range w.targets {
		if w.targets[i].Target == t {
			return &w.targets[i]
		}
	}
	return nil
}

// pruneBefore drops the leading times that are at or before cut: an event an
// hour old no longer counts against an hourly cap.
func pruneBefore(ts []time.Time, cut time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cut) {
		i++
	}
	return ts[i:]
}

// Decide commits the owner's decision on a request. The caller has verified
// the seat's assertion and credential; this is the daemon's recheck at
// commit. A decision is void, with no effect at all, when this process does
// not know the request (it never did, it was withdrawn or replaced, or the
// process restarted since), the request expired, its connection is not the
// live control connection, the principal is
// locked, a target is gone or at another launch, or (for a renewal) the
// window it was bound to is not the current one or no longer holds every
// requested target at its named launch. Before approving a renewal, Decide
// rechecks the predecessor's deadlines after the directory read, at commit.
// A denial drops the request. An approval opens the window or replaces it with a
// new window epoch and fresh deadlines, on the same connection; at a renewal
// the sends queued under the old epoch become held (window-renewed).
func (d *Desk) Decide(id RequestID, approve bool) (Outcome, error) {
	return d.decide(id, approve, DecisionEvidence{})
}

// DecideVerified commits a seat decision with its verified evidence.
func (d *Desk) DecideVerified(id RequestID, approve bool, ev DecisionEvidence) (Outcome, error) {
	if !validDigest(ev.DecisionDigest) || !validDigest(ev.AssertionDigest) || len(ev.SeatKeyID) != 16 ||
		!validNonce(ev.SeatKeyID) {
		return Outcome{}, ErrBadRequest
	}
	return d.decide(id, approve, ev)
}

func (d *Desk) decide(id RequestID, approve bool, evidence DecisionEvidence) (Outcome, error) {
	d.lock()
	defer d.unlock()
	var ps *principal
	for _, cand := range d.pr {
		if cand.pending != nil && cand.pending.id == id {
			ps = cand
			break
		}
	}
	if ps == nil {
		return Outcome{}, d.void(nil, id, nil, VoidUnknown)
	}
	r := ps.pending
	if !d.now().Before(r.expires) {
		d.withdraw(ps, string(VoidExpired))
		return Outcome{}, d.void(ps, id, r, VoidExpired)
	}
	d.expire(ps)
	if ps.pending != r {
		return Outcome{}, d.void(ps, id, r, VoidWindow)
	}
	if !approve {
		ps.pending = nil
		if err := d.commitDecision(Event{Kind: EventDenied, Principal: ps.p, Conn: r.conn, Request: r.id, Epoch: r.epoch, Decision: evidence}); err != nil {
			return Outcome{}, err
		}
		return Outcome{Kind: r.kind}, nil
	}
	fail := func(why VoidReason) (Outcome, error) {
		d.withdraw(ps, string(why))
		return Outcome{}, d.void(ps, id, r, why)
	}
	switch {
	case ps.conn == nil || ps.conn.id != r.conn:
		return fail(VoidConnection)
	case ps.locked:
		return fail(VoidLocked)
	case !d.current(ps.p, r.targets):
		return fail(VoidTarget)
	}
	now := d.now()
	if !now.Before(r.absolute) || !now.Before(r.closesBy) || !now.Before(r.expires) {
		return fail(VoidExpired)
	}
	w := &window{
		request: r.id, conn: r.conn, targets: slices.Clone(r.targets), ops: slices.Clone(r.ops), opened: now,
		idle: now.Add(d.lim.IdleTimeout), absolute: r.absolute, closesBy: r.closesBy,
	}
	ev := Event{Kind: EventOpened, Principal: ps.p, Conn: w.conn, Request: r.id, Epoch: ps.epoch + 1, Decision: evidence}
	switch r.kind {
	case KindWindow:
		if ps.window != nil {
			return fail(VoidWindow)
		}
	case KindRenew:
		// The predecessor must still be live after the directory read.
		d.expireAt(ps, now)
		old := ps.window
		if old == nil || old.epoch != r.epoch || old.conn != r.conn {
			return fail(VoidWindow)
		}
		w.refusals = old.refusals
		// A target the window holds stays at the launch the window holds it
		// at; the directory alone is not enough.
		for _, t := range r.targets {
			if held := old.holds(t.Target); held == nil || held.Launch != t.Launch {
				return fail(VoidTarget)
			}
		}
		ev.Kind, ev.Reason = EventRenewed, strconv.FormatUint(old.epoch, 10)
	}
	ps.pending = nil
	if err := d.commitDecision(ev); err != nil {
		return Outcome{}, err
	}
	if old := ps.window; old != nil {
		ps.ended.put(old.epoch, HoldWindowRenewed)
		d.hold(ps.p, old.epoch, "", HoldWindowRenewed)
	}
	ps.epoch, w.epoch = ev.Epoch, ev.Epoch
	ps.window = w
	return Outcome{Kind: r.kind, Approved: true, Window: d.snapshot(ps)}, nil
}

// void reports a decision with no effect and returns its error.
func (d *Desk) void(ps *principal, id RequestID, r *request, why VoidReason) error {
	ev := Event{Kind: EventVoid, Request: id, Reason: string(why)}
	if ps != nil {
		ev.Principal = ps.p
	}
	if r != nil {
		ev.Conn, ev.Epoch = r.conn, r.epoch
	}
	d.emit(ev)
	return &VoidError{Reason: why}
}

// Authorize is the check a control operation passes before anything else:
// the connection is the live control connection of p and holds an open window
// that has not passed a deadline; the target is one of the window's targets
// at exactly the launch ID the operation names; the operation is one the
// window allows. It changes nothing: a refusal spends nothing, and a pass does
// not move the idle deadline ([Desk.Effected] does).
func (d *Desk) Authorize(p Principal, conn ConnID, ref TargetRef, op Op) (Authorization, error) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return Authorization{}, ErrNoWindow
	}
	d.expire(ps)
	w := ps.window
	if w == nil || ps.conn == nil || ps.conn.id != conn || w.conn != conn {
		return Authorization{}, ErrNoWindow
	}
	held := w.holds(ref.Target)
	if held == nil || held.Launch != ref.Launch {
		return Authorization{}, ErrTargetNotHeld
	}
	if !slices.Contains(w.ops, op) {
		return Authorization{}, ErrOpNotAllowed
	}
	return Authorization{Principal: p, Conn: conn, Epoch: w.epoch, Ref: ref, Op: op}, nil
}

// live returns the window an authorization still stands under, or nil.
func (d *Desk) live(a Authorization, now time.Time) (*principal, *window) {
	ps := d.pr[a.Principal]
	if ps == nil {
		return nil, nil
	}
	d.expireAt(ps, now)
	if w := ps.window; w != nil && w.epoch == a.Epoch && w.conn == a.Conn {
		return ps, w
	}
	return nil, nil
}

// Effected records that an operation admitted under a had an effect on a
// lead (a stop that stopped, a start that launched, a send that was
// delivered, an interrupt that was confirmed): the idle deadline moves to now
// plus the idle timeout. It is the only call that does. A refused or no-op
// operation, a start or renewal request, a view read, a liveness echo and a
// keystroke do not call it. When the window is gone or past a deadline by
// then, it does nothing and returns [ErrNoWindow].
func (d *Desk) Effected(a Authorization) error {
	d.lock()
	defer d.unlock()
	now := d.now()
	_, w := d.live(a, now)
	if w == nil {
		return ErrNoWindow
	}
	w.idle = now.Add(d.lim.IdleTimeout)
	w.effects++
	return nil
}

// CloseFromConsole is "window.close" from the live control connection conn: it
// closes the window and withdraws the pending request, if any. It is not an
// error that there was neither.
func (d *Desk) CloseFromConsole(p Principal, conn ConnID) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil || ps.conn == nil || ps.conn.id != conn {
		return ErrNoConnection
	}
	d.expire(ps)
	d.closeWindow(ps, CloseConsole)
	d.withdraw(ps, string(CloseConsole))
	return nil
}

// CloseFromSeat is "close window" from the seat: as [Desk.CloseFromConsole],
// without a connection.
func (d *Desk) CloseFromSeat(p Principal) {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return
	}
	d.expire(ps)
	d.closeWindow(ps, CloseSeat)
	d.withdraw(ps, string(CloseSeat))
}

// CloseFromSeatAt is "close window" from the seat for the window the seat
// read at epoch: as [Desk.CloseFromSeat] when the window open now is at that
// epoch, compared and closed in one step under the mutex. When no window is
// open, or the one open is at another epoch (a renewal replaced it, or it
// closed and another opened), it changes nothing and returns
// [ErrWindowChanged].
func (d *Desk) CloseFromSeatAt(p Principal, epoch uint64) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps == nil {
		return ErrWindowChanged
	}
	d.expire(ps)
	if ps.window == nil || epoch == 0 || ps.window.epoch != epoch {
		return ErrWindowChanged
	}
	d.closeWindow(ps, CloseSeat)
	d.withdraw(ps, string(CloseSeat))
	return nil
}
