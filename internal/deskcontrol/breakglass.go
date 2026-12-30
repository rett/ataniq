package deskcontrol

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"time"

	"ataniq/internal/approval/controlcard"
)

// MaxBreakGlass is the longest break-glass window.
const MaxBreakGlass = 30 * time.Minute

// ErrBreakGlassStopOnly: a break-glass window opens without a card, so it
// never allows an operation that writes to a lead, in any phase.
var ErrBreakGlassStopOnly = errors.New("deskcontrol: break-glass allows only stop")

// ConnInfo is one live control connection, as root's break-glass list shows
// it. It holds the hash of the connection, never its ID.
type ConnInfo struct {
	Principal Principal
	// ConnHash is [HashConn] of the connection.
	ConnHash string
	// Opened is when the connection opened.
	Opened time.Time
	// Window is a copy of the window open on it, or nil. Its Conn is left
	// zero.
	Window *Window
	// Pending says a request waits for the owner's decision.
	Pending bool
	// Locked and BrakeOff are the desk's lock and brake.
	Locked   bool
	BrakeOff bool
}

// Connections lists every principal that has a live control connection,
// sorted by issuer and then client id. It closes what has passed its deadline
// first, as [Desk.State] does.
func (d *Desk) Connections() []ConnInfo {
	d.lock()
	defer d.unlock()
	var out []ConnInfo
	for _, ps := range d.pr {
		d.expire(ps)
		if ps.conn == nil {
			continue
		}
		c := ConnInfo{
			Principal: ps.p, ConnHash: HashConn(ps.conn.id), Opened: ps.conn.opened, Window: d.snapshot(ps),
			Pending: ps.pending != nil, Locked: ps.locked, BrakeOff: ps.brakeOff,
		}
		if c.Window != nil {
			c.Window.Conn = ConnID{}
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b ConnInfo) int {
		return cmp.Or(cmp.Compare(a.Principal.Issuer, b.Principal.Issuer), cmp.Compare(a.Principal.ClientID, b.Principal.ClientID))
	})
	return out
}

// BreakGlassRequest is root's request for a break-glass window on one live
// control connection.
type BreakGlassRequest struct {
	Principal Principal
	// ConnHash is the full [HashConn] of the connection the window is for.
	ConnHash string
	// Targets are the leads, 1 to [controlcard.MaxTargets], none twice. Root
	// names no launch: the window holds each at the launch the directory
	// gives now.
	Targets []Target
	// Ops are the operations to allow: stop, once. Every other operation is
	// refused, whatever the built phase holds.
	Ops []Op
	// Duration is a whole number of minutes from 1 to 30. The window's idle
	// and absolute deadlines are both this far from its opening.
	Duration time.Duration
}

// BreakGlass opens a window that root asked for, on the principal's live
// control connection, without a card. It checks, in this order, and the
// first that fails refuses with nothing changed and nothing emitted: a
// well-formed request ([ErrBadRequest]); no start among the operations
// ([ErrStartNever], whatever the built phase holds); no operation but stop
// ([ErrBreakGlassStopOnly], whatever the built phase holds); stop within the
// built phase and not twice ([ErrOpNotAllowed]); a duration of 1 to 30
// whole minutes ([ErrBreakGlassDuration]); the connection is the live control
// connection of the principal, named by its hash ([ErrNoConnection]); the desk
// is not locked ([ErrLocked]); no window is open and no request waits on it
// ([ErrWindowOpen]); every target is a current directory row of the principal
// with a launch ([ErrNoTarget]).
//
// It then builds the window, at the next epoch and with the targets at the
// directory's launches, and calls log with it while the mutex is still held:
// the record is written before the window can be used. log must not call back
// into the Desk. An error of log refuses with [ErrBreakGlassLog], wrapping it,
// and nothing is installed. Only after log returns nil does the window open.
// The opening reports no [Event]: its record is the one log wrote. From then
// on it is an ordinary window, but that a renewal is refused
// ([ErrBreakGlassRenew]): it closes at its deadline, on the connection's end,
// a lock, the seat's or the console's close, refusals or a second connection,
// with [EventClosed].
func (d *Desk) BreakGlass(req BreakGlassRequest, log func(Window) error) (Window, error) {
	if log == nil || !validPrincipal(req.Principal) || !validDigest(req.ConnHash) ||
		len(req.Targets) == 0 || len(req.Targets) > controlcard.MaxTargets {
		return Window{}, ErrBadRequest
	}
	for i, t := range req.Targets {
		if !validTarget(t) || slices.Contains(req.Targets[:i], t) {
			return Window{}, ErrBadRequest
		}
	}
	if len(req.Ops) == 0 {
		return Window{}, ErrBadRequest
	}
	for _, o := range req.Ops {
		if !slices.Contains(opOrder, o) {
			return Window{}, ErrBadRequest
		}
	}
	if slices.Contains(req.Ops, OpStart) {
		return Window{}, ErrStartNever
	}
	if slices.ContainsFunc(req.Ops, func(o Op) bool { return o != OpStop }) {
		return Window{}, ErrBreakGlassStopOnly
	}
	ops, ok := d.normOps(req.Ops)
	if !ok {
		return Window{}, ErrOpNotAllowed
	}
	if req.Duration < time.Minute || req.Duration > MaxBreakGlass || req.Duration%time.Minute != 0 {
		return Window{}, ErrBreakGlassDuration
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[req.Principal]
	if ps != nil {
		d.expire(ps)
	}
	switch {
	case ps == nil || ps.conn == nil || HashConn(ps.conn.id) != req.ConnHash:
		return Window{}, ErrNoConnection
	case ps.locked:
		return Window{}, ErrLocked
	case ps.window != nil || ps.pending != nil:
		return Window{}, ErrWindowOpen
	}
	refs := make([]TargetRef, 0, len(req.Targets))
	for _, t := range req.Targets {
		launch, ok := d.dir.Launch(req.Principal, t)
		if !ok || !validLaunch(launch, false) {
			return Window{}, ErrNoTarget
		}
		refs = append(refs, TargetRef{Target: t, Launch: launch})
	}
	now := d.now()
	w := &window{
		conn: ps.conn.id, epoch: ps.epoch + 1, targets: refs, ops: ops, opened: now,
		idle: now.Add(req.Duration), absolute: now.Add(req.Duration), breakGlass: true,
	}
	if err := log(*copyWindow(ps.p, w)); err != nil {
		return Window{}, fmt.Errorf("%w: %w", ErrBreakGlassLog, err)
	}
	ps.epoch = w.epoch
	ps.window = w
	return *copyWindow(ps.p, w), nil
}
