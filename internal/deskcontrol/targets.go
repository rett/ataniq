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
	// A launch reported while the start ran that is newer than the one it
	// would rebind to leaves the target stale: it is dropped, not rebound.
	if moved, ok := w.moved[a.Ref.Target]; ok {
		delete(w.moved, a.Ref.Target)
		if d.replaces(launch, moved) {
			d.dropTarget(ps, a.Ref.Target, "launch-changed", HoldLaunchChanged)
			return ErrTargetNotHeld
		}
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
	delete(w.moved, t)
	d.hold(ps.p, w.epoch, t, held)
	d.emit(Event{Kind: EventTargetDropped, Principal: ps.p, Conn: w.conn, Epoch: w.epoch, Target: t, Launch: old.Launch, Reason: why})
	if len(w.targets) == 0 {
		d.closeWindow(ps, CloseNoTargets)
	}
}

// LaunchChanged tells the package that target t is now at launch. Every
// window that holds t at a launch that this one replaces drops it and holds
// its queued sends (launch-changed), and closes when no target is left.
//
// The comparison is made under the package's lock, the one a window opens
// under, so a notice that was read before a newer launch cannot revoke a
// window that opened on it ([Config].LaunchSupersedes).
//
// A window with a start admitted for t that has not ended ([Desk.EndStart])
// keeps the target for now: the start reports its launch through
// [Desk.StartRebind] first, because the home's record names the launch before
// it exists, and the window must still hold the target then, whoever else
// announced that launch before. The launch is remembered, and the start's
// recheck fails with [RecheckLaunchChanged] from then on; when the start ends
// or rebinds to an older launch than the one reported, the target is dropped
// as above.
func (d *Desk) LaunchChanged(t Target, launch LaunchID) {
	d.launchChanged(func(x Target) bool { return x == t }, launch)
}

// LeadLaunchChanged is [Desk.LaunchChanged] for every target a window holds
// that names the lead role (the directory ID of a target carries it), so a
// launch reaches the windows that hold the lead even when the directory no
// longer shows a row for it.
func (d *Desk) LeadLaunchChanged(role string, launch LaunchID) {
	d.launchChanged(func(x Target) bool {
		_, lead, ok := x.DirectoryLead()
		return ok && lead == role
	}, launch)
}

func (d *Desk) launchChanged(match func(Target) bool, launch LaunchID) {
	d.lock()
	defer d.unlock()
	for _, ps := range d.pr {
		d.expire(ps)
		w := ps.window
		if w == nil {
			continue
		}
		for _, held := range slices.Clone(w.targets) {
			if ps.window != w {
				break
			}
			if !match(held.Target) || !d.replaces(held.Launch, launch) {
				continue
			}
			if !w.starting(held.Target) {
				d.dropTarget(ps, held.Target, "launch-changed", HoldLaunchChanged)
				continue
			}
			if old, ok := w.moved[held.Target]; !ok || d.replaces(old, launch) {
				if w.moved == nil {
					w.moved = map[Target]LaunchID{}
				}
				w.moved[held.Target] = launch
			}
		}
	}
}

// replaces says whether the reported launch replaces the held one.
func (d *Desk) replaces(held, reported LaunchID) bool {
	if held == reported {
		return false
	}
	return d.supersedes == nil || d.supersedes(held, reported)
}

// starting says whether a start admitted under the window for t has not
// ended.
func (w *window) starting(t Target) bool {
	for _, x := range w.starts {
		if x == t {
			return true
		}
	}
	return false
}

// EndStart ends the start adm admitted, once its rebind is done or will not
// happen. The window then drops the target if a launch reported meanwhile
// replaces the one it holds. It does nothing for another window or one that
// closed.
func (d *Desk) EndStart(adm Admission) {
	d.lock()
	defer d.unlock()
	ps, w := d.live(adm.Authorization, d.now())
	if w == nil {
		return
	}
	delete(w.starts, adm.Record.AdmissionID)
	t := adm.Ref.Target
	if w.starting(t) {
		return
	}
	if moved, ok := w.moved[t]; ok {
		delete(w.moved, t)
		if held := w.holds(t); held != nil && d.replaces(held.Launch, moved) {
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
