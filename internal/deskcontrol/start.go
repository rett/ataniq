package deskcontrol

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// StartRequest is the part of "lead.start-request" that this package decides
// (N4 2.6, 2.7): the connection is the live control connection of p and is not
// locked, a window is open on it at epoch, the window holds the target at the
// launch ID ref names and the directory shows it, the window allows start,
// and no start request for the target passed in the last
// [Limits].StartRequestSpacing, across every principal of the desk.
//
// A pass spends the spacing and nothing else: it does not move the idle
// deadline, writes no record and reports no event. One outstanding start card
// per home and the start grant belong to the card lifecycle, not to this
// package. A refusal spends nothing and counts toward the close of the window
// by the rule of [Desk.Admit]. If the window expires during the directory
// read, the final check returns an uncounted [ErrNoWindow]. If the prepared
// card has reached cardDeadline, that refusal is also uncounted.
func (d *Desk) StartRequest(p Principal, conn ConnID, epoch uint64, ref TargetRef, cardDeadline time.Time) error {
	return d.checkStartRequest(p, conn, epoch, ref, &cardDeadline)
}

// CheckStartRequest performs the window and spacing checks without spending
// the spacing. A caller that raises a card commits with StartRequest before
// releasing that card to its decider.
func (d *Desk) CheckStartRequest(p Principal, conn ConnID, epoch uint64, ref TargetRef) error {
	return d.checkStartRequest(p, conn, epoch, ref, nil)
}

func (d *Desk) checkStartRequest(p Principal, conn ConnID, epoch uint64, ref TargetRef, cardDeadline *time.Time) error {
	d.lock()
	defer d.unlock()
	ps := d.pr[p]
	if ps != nil {
		d.expire(ps)
	}
	if epoch == 0 || !validTarget(ref.Target) || !validLaunch(ref.Launch, true) {
		return d.refuse(ps, conn, ErrBadRequest)
	}
	switch {
	case ps != nil && ps.locked:
		return ErrLocked
	case ps == nil || ps.conn == nil || ps.conn.id != conn:
		return ErrNoConnection
	}
	w := ps.window
	if w == nil || w.conn != conn || w.epoch != epoch {
		return d.refuse(ps, conn, ErrNoWindow)
	}
	if held := w.holds(ref.Target); held == nil || held.Launch != ref.Launch {
		return d.refuse(ps, conn, ErrTargetNotHeld)
	}
	if cur, ok := d.dir.Launch(p, ref.Target); !ok || cur != ref.Launch {
		return d.refuse(ps, conn, ErrTargetNotHeld)
	}
	if !slices.Contains(w.ops, OpStart) {
		return d.refuse(ps, conn, ErrOpNotAllowed)
	}
	now := d.now()
	d.expireAt(ps, now)
	if ps.window != w {
		return ErrNoWindow
	}
	if cardDeadline != nil && !now.Before(*cardDeadline) {
		return errors.New("deskcontrol: start card expired")
	}
	if now.Before(d.startResume) || d.soon(d.startLast, ref.Target, now, d.lim.StartRequestSpacing) {
		return d.refuse(ps, conn, ErrRate)
	}
	if cardDeadline != nil {
		if d.startSpent != nil && d.startSpent() != nil {
			return ErrJournal
		}
		d.startLast[ref.Target] = now
	}
	return nil
}

// The reasons a start's recheck fails, as the control journal writes them in
// the abandoned launch's outcome.
const (
	// RecheckLocked: the principal's desk is locked.
	RecheckLocked = "desk-locked"
	// RecheckWindowClosed: the window the start was admitted under is no
	// longer open on that connection at that epoch (it closed, expired, was
	// renewed or its connection ended).
	RecheckWindowClosed = "window-closed"
	// RecheckLaunchChanged: the window no longer holds the target at the
	// launch ID the start was admitted at. N4 names the first two reasons; this
	// one is a fail-closed addition, for a launch that changed (or an
	// ownership commit that dropped the target) between the checks.
	RecheckLaunchChanged = "launch-changed"
)

// ErrRecheck matches every [RecheckError] with errors.Is.
var ErrRecheck = errors.New("deskcontrol: the start's recheck failed")

// RecheckError is the failure of [Desk.RecheckStart]; Reason is one of the
// Recheck constants.
type RecheckError struct{ Reason string }

func (e *RecheckError) Error() string {
	return fmt.Sprintf("deskcontrol: the start's recheck failed (%s)", e.Reason)
}

// Is makes errors.Is(err, ErrRecheck) true for a [RecheckError].
func (e *RecheckError) Is(target error) bool { return target == ErrRecheck }

// RecheckStart is recheck (a) and recheck (b) of a start (N4 2.6, N6): the
// caller makes it before the home's bind-launch (a) and again after the reply,
// before the launcher (b), so that a lock or a close that lands in between is
// seen at the second. It runs under the control mutex, after the deadlines,
// and checks, in this order, that the principal is not locked
// ([RecheckLocked]; a lock wins over a close, because a lock closes the
// window), that the window the start was admitted under is still open on its
// connection at its epoch ([RecheckWindowClosed]) and that the window still
// holds the target at the launch ID of the admission, with no newer launch
// reported for it since the start was admitted ([RecheckLaunchChanged]). A
// failure is a [*RecheckError].
//
// It writes nothing, counts nothing and moves nothing. At (a) the caller
// turns a failure into "not done", with no home call and no launch record; at
// (b) into the launch record's begin and an outcome of abandoned with the
// reason. The caller rebinds only a start that completed. The package does not
// refuse the rebind of an admission whose recheck failed: a window keeps the
// target of a start that is still running, also after a launch was reported
// for it, so [Desk.StartRebind] with such an admission finds the target and
// accepts the reported launch or a newer one, as long as the same window still
// holds the target at the launch the admission named. It fails with
// [ErrNoWindow] once that window is gone, and with [ErrTargetNotHeld] when the
// window dropped the target or holds it at another launch (a rebind that
// already succeeded leaves the old authorization with that result).
// Only an admitted start can be rechecked ([ErrBadRequest] otherwise).
func (d *Desk) RecheckStart(adm Admission) error {
	if adm.Op != OpStart || adm.Record.Op != OpStart {
		return ErrBadRequest
	}
	d.lock()
	defer d.unlock()
	ps := d.pr[adm.Principal]
	if ps == nil {
		return &RecheckError{Reason: RecheckWindowClosed}
	}
	d.expire(ps)
	if ps.locked {
		return &RecheckError{Reason: RecheckLocked}
	}
	w := ps.window
	if w == nil || w.epoch != adm.Epoch || w.conn != adm.Conn || ps.conn == nil || ps.conn.id != adm.Conn {
		return &RecheckError{Reason: RecheckWindowClosed}
	}
	if held := w.holds(adm.Ref.Target); held == nil || held.Launch != adm.Record.Launch {
		return &RecheckError{Reason: RecheckLaunchChanged}
	}
	if _, moved := w.moved[adm.Ref.Target]; moved {
		return &RecheckError{Reason: RecheckLaunchChanged}
	}
	return nil
}
