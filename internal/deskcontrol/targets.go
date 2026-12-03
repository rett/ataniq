package deskcontrol

import "slices"

// StartRebind is the one way a target changes its launch ID inside a window:
// a start admitted under a created the launch the home's record names, and the
// window now holds the target at that launch. The start is an effect and
// moves the idle deadline. a must be a start authorization of the current
// epoch, and the window must still hold its target at the launch a named.
func (d *Desk) StartRebind(a Authorization, launch LaunchID) error {
	if a.Op != OpStart || !validLaunch(launch, false) {
		return ErrStartRebind
	}
	d.lock()
	defer d.unlock()
	now := d.now()
	ps, w := d.live(a, now)
	if w == nil {
		return ErrNoWindow
	}
	held := w.holds(a.Ref.Target)
	if held == nil || held.Launch != a.Ref.Launch {
		return ErrTargetNotHeld
	}
	held.Launch = launch
	w.idle = now.Add(d.lim.IdleTimeout)
	w.effects++
	d.emit(Event{Kind: EventRebound, Principal: ps.p, Conn: w.conn, Epoch: w.epoch, Target: a.Ref.Target, Launch: launch})
	return nil
}

// dropTarget removes t from the window of ps and holds its queued sends.
// why is the Reason word of the event; held is the reason the target's sends
// are held.
func (d *Desk) dropTarget(ps *principal, t Target, why string, held HoldReason) {
	w := ps.window
	i := slices.IndexFunc(w.targets, func(r TargetRef) bool { return r.Target == t })
	if i < 0 {
		return
	}
	old := w.targets[i]
	w.targets = slices.Delete(w.targets, i, i+1)
	if w.dropped == nil {
		w.dropped = map[Target]HoldReason{}
	}
	w.dropped[t] = held
	d.hold(ps.p, w.epoch, t, held)
	d.emit(Event{Kind: EventTargetDropped, Principal: ps.p, Conn: w.conn, Epoch: w.epoch, Target: t, Launch: old.Launch, Reason: why})
	if len(w.targets) == 0 {
		d.closeWindow(ps, CloseNoTargets)
	}
}

// LaunchChanged tells the package that target t is now at launch. Every
// window that holds t at another launch drops it and holds its queued sends
// (launch-changed), and closes when no target is left. A start under the
// window reports its launch through [Desk.StartRebind] first, because the
// home's record names the launch before it exists, so the window already
// holds it when the directory shows it.
func (d *Desk) LaunchChanged(t Target, launch LaunchID) {
	d.lock()
	defer d.unlock()
	for _, ps := range d.pr {
		d.expire(ps)
		if ps.window == nil {
			continue
		}
		if held := ps.window.holds(t); held != nil && held.Launch != launch {
			d.dropTarget(ps, t, "launch-changed", HoldLaunchChanged)
		}
	}
}

// OwnershipChanged tells the package that an ownership commit changed target
// t (its target of version 2 is another): every window that holds the old one
// drops it, whatever its launch, and holds its queued sends (target-changed).
func (d *Desk) OwnershipChanged(t Target) {
	d.lock()
	defer d.unlock()
	for _, ps := range d.pr {
		d.expire(ps)
		if ps.window != nil && ps.window.holds(t) != nil {
			d.dropTarget(ps, t, "ownership-changed", HoldTargetChanged)
		}
	}
}
