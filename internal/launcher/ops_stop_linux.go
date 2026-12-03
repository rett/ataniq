package launcher

import (
	"errors"
	"syscall"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// The operations on the units of a launch that is already running. Each starts
// with launchrec.VerifyForStop (the signature, the log, the instance, the boot
// and the name derivation: no expiry and no decision rule, because a stop is
// never an effect start) and accepts only the two names of the verified record.
// They never consult the activation gate: a stop must work with no record of an
// activation. Every inspection the launcher acts on is followed by
// leadunit.MatchBound against the spec it rebuilds; a loaded unit that does
// not match is unbound and gets nothing. The drop-in allow-list is empty, so
// any drop-in makes a unit unbound.

// stopTarget is one unit of a verified launch.
type stopTarget struct {
	v       launchrec.Verified
	proj    *projectConf
	name    string
	purpose unitid.Purpose
	spec    leadunit.Spec
}

// launch verifies the line for a stop and checks the unit prefix.
func (rc *reqCtx) launch(line string) (launchrec.Verified, *Refusal) {
	v, ref := rc.verifyStop(line)
	if ref != nil {
		return launchrec.Verified{}, ref
	}
	if ref := rc.unitPrefix(v); ref != nil {
		return launchrec.Verified{}, ref
	}
	return v, nil
}

// target verifies the line and names one of its two units, with the spec the
// launcher rebuilds for it.
func (rc *reqCtx) target(line, name string) (*stopTarget, *Refusal) {
	v, ref := rc.launch(line)
	if ref != nil {
		return nil, ref
	}
	t := &stopTarget{v: v, name: name}
	switch name {
	case v.HolderUnit:
		t.purpose = unitid.Holder
	case v.WorkloadUnit:
		t.purpose = unitid.Workload
	default:
		return nil, refuse(brokerwire.CodeNameMismatch, "the name is not one of the launch's two names")
	}
	if t.proj, ref = rc.project(v.Role); ref != nil {
		return nil, ref
	}
	if t.spec, ref = rc.specOf(v, t.proj, t.purpose, nil); ref != nil {
		return nil, ref
	}
	return t, nil
}

// stop serves inspect, signal, empty, observe, fence and retire.
func (rc *reqCtx) stop(kind byte, req brokerwire.Request) (*brokerwire.OK, *Refusal) {
	switch operationKind(kind) {
	case brokerwire.KindInspect:
		r := req.(*brokerwire.NameRequest)
		return rc.inspect(r.Line, r.Name)
	case brokerwire.KindObserve:
		r := req.(*brokerwire.NameRequest)
		return rc.observe(r.Line, r.Name)
	case brokerwire.KindFence:
		r := req.(*brokerwire.NameRequest)
		return rc.fence(r.Line, r.Name)
	case brokerwire.KindSignal:
		return rc.signal(req.(*brokerwire.SignalRequest), kind)
	case brokerwire.KindEmpty:
		return rc.empty(req.(*brokerwire.EmptyRequest))
	case brokerwire.KindRetire:
		return rc.retire(req.(*brokerwire.StartRequest).Line)
	}
	return nil, refuse(brokerwire.CodeMalformed, "not an operation on a running unit")
}

// matched maps the error of leadunit.MatchBound to a refusal.
func matched(err error) *Refusal {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, leadunit.ErrNotLoaded):
		return refuse(brokerwire.CodeNotLoaded, "the unit is not loaded")
	case errors.Is(err, leadunit.ErrUnbound):
		return refuse(brokerwire.CodeUnbound, "the unit is not shown to be the unit of the launch")
	}
	return refuse(brokerwire.CodeUnavailable, "the unit cannot be compared with the launch")
}

// inspectBound inspects the unit and holds a loaded one to the rebuilt spec.
// The State comes back with a nil refusal only for a unit that is loaded and
// matches.
func (rc *reqCtx) inspectBound(t *stopTarget) (leadunit.State, *Refusal) {
	st, err := rc.cfg.Units.Inspect(rc.ctx, t.name)
	if err != nil {
		return leadunit.State{}, refuse(brokerwire.CodeUnavailable, "the unit cannot be inspected")
	}
	if ref := matched(leadunit.MatchBound(t.spec, st, nil)); ref != nil {
		return leadunit.State{}, ref
	}
	return st, nil
}

// inspect returns the unit's state, as the manager reports it: the daemon holds
// it to its own spec.
func (rc *reqCtx) inspect(line, name string) (*brokerwire.OK, *Refusal) {
	if _, ref := rc.target(line, name); ref != nil {
		return nil, ref
	}
	st, err := rc.cfg.Units.Inspect(rc.ctx, name)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the unit cannot be inspected")
	}
	return stateReply(st), nil
}

// observe is the first observation of N2 5.4: the name was sent, the unit is
// loaded and matches. The first sight is written once, with the invocation and
// the control group and its identity, and the go-file is removed after it.
func (rc *reqCtx) observe(line, name string) (*brokerwire.OK, *Refusal) {
	t, ref := rc.target(line, name)
	if ref != nil {
		return nil, ref
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref
	}
	n := rc.s.store.st.names[name]
	switch {
	case n == nil:
		return nil, refuse(brokerwire.CodeNotConsumed, "the name was not consumed")
	case !n.sent:
		return nil, refuse(brokerwire.CodeNotSent, "the name was consumed and never sent")
	}
	st, ref := rc.inspectBound(t)
	if ref != nil {
		return nil, ref
	}
	if n.observed != nil && n.observed.invocationID != st.InvocationID {
		return nil, refuse(brokerwire.CodeInvocationChanged, "the unit's invocation is not the one first observed")
	}
	if ref := rc.record(name, st, false); ref != nil {
		return nil, ref
	}
	return stateReply(st), nil
}

// recorded checks the invocation and control group a request says against what
// the launcher knows: in the normal mode the observation of the record, which
// must exist; in the degraded mode, nothing but the request's own values.
// cur is the unit as the manager shows it now, when the call inspected it.
func (rc *reqCtx) recorded(name, inv, cgPath, cgID string, cur leadunit.State) *Refusal {
	changed := refuse(brokerwire.CodeInvocationChanged, "the invocation is not the recorded one")
	if !rc.s.store.degraded {
		n := rc.s.store.st.names[name]
		switch {
		case n == nil:
			return refuse(brokerwire.CodeNotConsumed, "the name was not consumed")
		case n.observed == nil:
			return refuse(brokerwire.CodeNotObserved, "no first observation is recorded for the name")
		case n.observed.invocationID != inv || n.observed.cgroupID != cgID || n.observed.cgroupPath != cgPath:
			return changed
		}
	}
	if cur.Loaded && (cur.InvocationID != inv || cur.ControlGroupID != cgID || cur.ControlGroup != cgPath) {
		return changed
	}
	return nil
}

// signal sends SIGTERM or SIGKILL to the recorded invocation of a unit that is
// loaded and matches: the manager signals through the control group of the
// State it is given, checked against its identity.
func (rc *reqCtx) signal(req *brokerwire.SignalRequest, kind byte) (*brokerwire.OK, *Refusal) {
	t, ref := rc.target(req.Line, req.Name)
	if ref != nil {
		return nil, ref
	}
	st, ref := rc.inspectBound(t)
	if ref != nil {
		return nil, ref
	}
	if ref := rc.recorded(req.Name, req.InvocationID, req.ControlGroup, req.ControlGroupID, st); ref != nil {
		return nil, ref
	}
	// Only a verified expiry TERM shares delivery state. The identity checks
	// above still run on a repeat request for the same name.
	terms := rc.s.uses.expiryTerms(kind, req.Signal, t.v.ActivationDigest)
	var observation *obs
	if terms != nil && !rc.s.store.degraded {
		observation = rc.s.store.st.names[req.Name].observed
		if terms[observation] {
			return &brokerwire.OK{}, nil
		}
	}
	sig := syscall.SIGTERM
	if req.Signal == brokerwire.SIGKILL {
		sig = syscall.SIGKILL
	}
	switch err := rc.cfg.Units.Signal(rc.ctx, st, sig); {
	case err == nil:
		if observation != nil {
			terms[observation] = true
		}
		return &brokerwire.OK{}, nil
	case errors.Is(err, leadunit.ErrNotLoaded):
		return nil, refuse(brokerwire.CodeNotLoaded, "the unit is not loaded")
	case errors.Is(err, leadunit.ErrInvocationChanged), errors.Is(err, leadunit.ErrControlGroupMismatch), errors.Is(err, leadunit.ErrNoControlGroupID):
		return nil, refuse(brokerwire.CodeInvocationChanged, "the control group is not the recorded one")
	case errors.Is(err, leadunit.ErrPartialSignal):
		return nil, refuse(brokerwire.CodePartialSignal, "the signal reached some processes only")
	}
	return nil, refuse(brokerwire.CodeUnavailable, "the signal was not sent")
}

// empty asks the manager for the emptiness proof of the recorded invocation. A
// true answer closes the name, as gone, in the normal mode.
func (rc *reqCtx) empty(req *brokerwire.EmptyRequest) (*brokerwire.OK, *Refusal) {
	if _, ref := rc.target(req.Line, req.Name); ref != nil {
		return nil, ref
	}
	if ref := rc.recorded(req.Name, req.InvocationID, req.ControlGroup, req.ControlGroupID, leadunit.State{}); ref != nil {
		return nil, ref
	}
	rec := leadunit.State{Unit: req.Name, InvocationID: req.InvocationID, ControlGroup: req.ControlGroup, ControlGroupID: req.ControlGroupID}
	empty, err := rc.cfg.Units.Empty(rc.ctx, rec)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the emptiness of the control group is not proven")
	}
	if empty && !rc.s.store.degraded {
		if n := rc.s.store.st.names[req.Name]; n != nil && n.closed == "" {
			rc.s.uses.checkpointDue()
			if err := rc.s.store.appendRec(&goneRec{Name: req.Name, InvocationID: req.InvocationID}, true); err != nil {
				return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written")
			}
		}
	}
	return &brokerwire.OK{Empty: &empty}, nil
}

// fence is N2 5.3: a name that is closed answers its stage; otherwise the
// go-file is removed first and the unit inspected. Not loaded, the name can
// never run and is closed fenced. Loaded and matching, the unit ran: its first
// observation is written if there is none and the state answered. Loaded and
// not matching is unbound, with the go-file removed all the same.
func (rc *reqCtx) fence(line, name string) (*brokerwire.OK, *Refusal) {
	t, ref := rc.target(line, name)
	if ref != nil {
		return nil, ref
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref
	}
	s := rc.s
	n := s.store.st.names[name]
	if n == nil {
		return nil, refuse(brokerwire.CodeNotConsumed, "the name was not consumed")
	}
	if err := s.cfg.GoFiles.Remove(name); err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be removed")
	}
	if n.closed != "" {
		return &brokerwire.OK{Consumed: &brokerwire.ConsumedBody{Consumed: true, Sent: n.sent, Closed: n.closed}}, nil
	}
	st, err := s.cfg.Units.Inspect(rc.ctx, name)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the unit cannot be inspected")
	}
	if !st.Loaded {
		s.uses.checkpointDue()
		if err := s.store.appendRec(&fencedRec{Name: name}, true); err != nil {
			return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written")
		}
		return stateReply(st), nil
	}
	if ref := matched(leadunit.MatchBound(t.spec, st, nil)); ref != nil {
		return nil, ref
	}
	if !n.sent {
		return nil, refuse(brokerwire.CodeUnbound, "a unit of a name that was never sent is loaded")
	}
	if n.observed == nil {
		if ref := rc.record(name, st, false); ref != nil {
			return nil, ref
		}
	}
	return stateReply(st), nil
}

// retire removes the runtime folders of a launch whose two names are closed, and
// gives up the PTY slave if it still holds one.
func (rc *reqCtx) retire(line string) (*brokerwire.OK, *Refusal) {
	v, ref := rc.launch(line)
	if ref != nil {
		return nil, ref
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref
	}
	s := rc.s
	for _, name := range []string{v.HolderUnit, v.WorkloadUnit} {
		switch n := s.store.st.names[name]; {
		case n == nil:
			return nil, refuse(brokerwire.CodeNotConsumed, "the launch was not consumed")
		case n.closed == "":
			return nil, refuse(brokerwire.CodeStillOpen, "a name of the launch is still open")
		}
	}
	proj := rc.tr.projects[projectOf(v.Role)]
	if proj == nil {
		proj = &projectConf{}
	}
	lf, err := newLaunchFolders(rc.cfg, rc.inst, proj, v.HolderUnit)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the launch folders cannot be named")
	}
	if err := lf.remove(); err != nil {
		if errors.Is(err, errRemoveBudget) {
			return nil, refuse(brokerwire.CodeUnavailable, "the launch folders are not all removed yet; retire again")
		}
		return nil, refuse(brokerwire.CodeUnavailable, "the launch folders cannot be removed")
	}
	if f := s.slaves[v.HolderUnit]; f != nil {
		f.Close()
		delete(s.slaves, v.HolderUnit)
	}
	return &brokerwire.OK{}, nil
}
