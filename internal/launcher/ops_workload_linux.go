package launcher

import (
	"errors"

	"ataniq/internal/activation"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// startWorkload starts the workload of a launch whose holder is live.
func (rc *reqCtx) startWorkload(req *brokerwire.StartRequest) (*brokerwire.OK, *Refusal) {
	s := rc.s
	v, ref := rc.verifyStop(req.Line)
	if ref != nil {
		return nil, ref
	}
	// The record is read again, and the holder's binding must still be the
	// installed one: a record renewed since the holder started refuses the
	// workload, which never raises the epoch.
	act, ref := rc.gate(v)
	if ref != nil {
		return nil, ref
	}
	proj, ref := rc.policy(v, act, exeUse{rc.cfg.Layout.ProbeExe, activation.ExeProbe})
	if ref != nil {
		return nil, ref
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref
	}
	st := s.store.st
	holder, workload := st.names[v.HolderUnit], st.names[v.WorkloadUnit]
	switch {
	case holder == nil || workload == nil:
		return nil, refuse(brokerwire.CodeNotConsumed, "the launch was not consumed")
	case !holder.sent:
		return nil, refuse(brokerwire.CodeNotSent, "the holder was not sent")
	case holder.launch.tupleDigest != v.TupleDigest:
		return nil, refuse(brokerwire.CodeNameCollision, "the names were consumed for another tuple")
	case st.newestLaunch(rc.inst.Inst16, v.Role) != holder.launch:
		return nil, refuse(brokerwire.CodeNotNewest, "a newer launch of the role was consumed")
	case workload.sent:
		return nil, refuse(brokerwire.CodeWorkloadSent, "the workload was sent already")
	}
	// Root's inputs of the role decide the workload's one supplementary
	// group, the render gate group, for this start only, and only from the
	// bytes the holder of this launch judged and pinned.
	gateGID, ref := rc.renderGateGID(v, holder.launch.recordDigest)
	if ref != nil {
		return nil, ref
	}
	holderSpec, ref := rc.specOf(v, proj, unitid.Holder, nil)
	if ref != nil {
		return nil, ref
	}
	notLive := func(why string) *Refusal { return refuse(brokerwire.CodeHolderNotLive, "%s", why) }
	if holder.observed == nil || holder.closed != "" {
		return nil, notLive("the holder is not observed")
	}
	switch present, err := s.cfg.GoFiles.Present(v.HolderUnit); {
	case err != nil:
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be examined")
	case present:
		return nil, notLive("the holder's go-file is still there")
	}
	hs, err := s.cfg.Units.Inspect(rc.ctx, v.HolderUnit)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the holder cannot be inspected")
	}
	if !hs.Live() || hs.Active != leadunit.ActiveActive {
		return nil, notLive("the holder is not loaded and active")
	}
	if err := leadunit.MatchBound(holderSpec, hs, nil); err != nil {
		return nil, refuse(brokerwire.CodeUnbound, "the holder is not shown to be the unit of the launch")
	}
	slave := s.slaves[v.HolderUnit]
	if slave == nil {
		return nil, refuse(brokerwire.CodePtyLost, "the launcher no longer holds the pseudo-terminal")
	}
	if workload.closed != "" {
		// Closed without a send: fenced, or never sent when the launcher last
		// started. Its name can never run.
		return nil, refuse(brokerwire.CodeNameUsed, "the workload's name is closed")
	}
	switch present, err := s.cfg.GoFiles.Present(v.WorkloadUnit); {
	case err != nil:
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be examined")
	case present:
		return nil, refuse(brokerwire.CodeGoFilePresent, "the workload's go-file exists")
	}
	// The last check: the host's addresses of this moment, which the workload
	// is denied beside the policy's prefixes. Without them nothing starts.
	network, _, ref := rc.hostNetwork()
	if ref != nil {
		return nil, ref
	}
	// The workload's terminal is handed blocking, as interactive programs
	// expect of their stdio, through a duplicate whose mode no later Fd call
	// changes. A failure keeps the held slave as it is.
	hand, err := handoff(slave, false)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the pseudo-terminal cannot be handed over")
	}
	spec, ref := rc.workloadStartSpec(v, proj, &leadunit.Stdio{Input: hand, Output: hand, Error: hand}, gateGID, network)
	if ref != nil {
		hand.Close()
		return nil, ref
	}

	if err := s.cfg.GoFiles.Place(v.WorkloadUnit); err != nil {
		hand.Close()
		if errors.Is(err, ErrGoFilePresent) {
			return nil, refuse(brokerwire.CodeGoFilePresent, "the workload's go-file exists")
		}
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be placed")
	}
	if err := s.store.appendRec(&sendRec{Name: v.WorkloadUnit}, true); err != nil {
		hand.Close()
		s.cfg.GoFiles.Remove(v.WorkloadUnit)
		return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written")
	}
	state, startErr := rc.submit(act, spec)
	hand.Close()
	slave.Close()
	delete(s.slaves, v.HolderUnit)
	return rc.afterStart(v.WorkloadUnit, spec, state, startErr)
}
