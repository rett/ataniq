package deskcontrol

// maxEndedEpochs bounds what the package remembers, per principal, of why its
// windows ended. The epoch of an older window answers window-closed.
const maxEndedEpochs = 256

// endedEpochs maps the epochs of ended windows to the reason their sends were
// held, the oldest forgotten first.
type endedEpochs struct {
	why   map[uint64]HoldReason
	order []uint64
}

func (e *endedEpochs) put(epoch uint64, why HoldReason) {
	if e.why == nil {
		e.why = map[uint64]HoldReason{}
	}
	if _, ok := e.why[epoch]; !ok {
		for len(e.order) >= maxEndedEpochs {
			delete(e.why, e.order[0])
			e.order = e.order[1:]
		}
		e.order = append(e.order, epoch)
	}
	e.why[epoch] = why
}

func (e *endedEpochs) get(epoch uint64) (HoldReason, bool) {
	why, ok := e.why[epoch]
	return why, ok
}

// DispatchInput is what the dispatch of a desk send asks the gate about.
type DispatchInput struct {
	Principal Principal
	// Epoch is the window epoch the command was admitted under.
	Epoch uint64
	// Target and Launch are what the command's admitted record names.
	Target Target
	Launch LaunchID
	// BoundSession is the home session of the admitted record.
	BoundSession Session
	// TurnHolds is the verdict of the turn rule of inject/command (N4 3.3,
	// F2.4 and F2.5): true while no foreign turn has completed since the
	// admission. This package does not count turns.
	TurnHolds bool
}

// DispatchVerdict is the gate's answer. Pass says the paste may go; otherwise
// Hold names one of the reasons of N4 3.3, and the send is held with it.
type DispatchVerdict struct {
	Pass bool
	Hold HoldReason
}

// DispatchGate is what inject/command asks before it pastes a desk send. The
// gate holds nothing and pastes nothing: it only answers.
type DispatchGate interface {
	GateDispatch(DispatchInput) DispatchVerdict
}

var _ DispatchGate = (*Desk)(nil)

// GateDispatch answers the dispatch of a desk send (N4 3.3). It takes the
// control mutex, so that a close or a lock either comes before it (and the
// send is held) or after it (and a dispatch that passed finishes under its
// control admission: the paste runs after the mutex is released). After the
// deadlines it asks, in this order, and the first that fails names the hold:
//
//  1. the epoch is the open window's. If not, the reason that ended that
//     window as [Sends].Hold was told: window-closed (a close, a deadline, a
//     lock, the refusals, no target left), window-renewed or
//     connection-ended; an epoch that this process never opened, as it has
//     after a restart, is daemon-restart; the epoch of an older window than
//     the package remembers is window-closed;
//  2. the target is still in the window: launch-changed or target-changed, as
//     it was dropped (a target that was never in the window is
//     target-changed);
//  3. the window holds the target at the launch the command names and the
//     directory shows that launch: launch-changed;
//  4. the home session is the bound session: session-changed, with no session
//     too;
//  5. the view is fresh: witness-stale;
//  6. the turn rule holds: turn-moved.
//
// [Home].Current is called, with the mutex held, only when the first three
// pass. Epochs count from 1 in each process: a command of an earlier process
// must be held daemon-restart by the one that restores it, not asked about.
func (d *Desk) GateDispatch(in DispatchInput) DispatchVerdict {
	d.lock()
	defer d.unlock()
	held := func(why HoldReason) DispatchVerdict { return DispatchVerdict{Hold: why} }
	ps := d.pr[in.Principal]
	if ps != nil {
		d.expire(ps)
	}
	if ps == nil || in.Epoch == 0 || in.Epoch > ps.epoch {
		return held(HoldDaemonRestart)
	}
	w := ps.window
	if w == nil || w.epoch != in.Epoch {
		if why, ok := ps.ended.get(in.Epoch); ok {
			return held(why)
		}
		return held(HoldWindowClosed)
	}
	cur := w.holds(in.Target)
	if cur == nil {
		if why, ok := w.dropped[in.Target]; ok {
			return held(why)
		}
		return held(HoldTargetChanged)
	}
	if now, ok := d.dir.Launch(in.Principal, in.Target); cur.Launch != in.Launch || !ok || now != in.Launch {
		return held(HoldLaunchChanged)
	}
	view := d.home.Current()
	switch {
	case view.Session == "" || view.Session != in.BoundSession:
		return held(HoldSessionChanged)
	case !view.ViewFresh:
		return held(HoldWitnessStale)
	case !in.TurnHolds:
		return held(HoldTurnMoved)
	}
	return DispatchVerdict{Pass: true}
}
