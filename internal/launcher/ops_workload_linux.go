package launcher

import (
	"errors"

	"ataniq/internal/activation"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// startWorkload starts the workload of a launch whose holder is live, with its
// network limit. Only a start that answers OK returns a continuation, which
// proves the limit on the running unit; the answer stands only if it passes.
// By then the result and the first observation are written and the go-file is
// gone, so the unit can be stopped whatever the proof says.
func (rc *reqCtx) startWorkload(req *brokerwire.StartRequest) (*brokerwire.OK, *Refusal, *networkWait) {
	s := rc.s
	v, ref := rc.verifyStop(req.Line)
	if ref != nil {
		return nil, ref, nil
	}
	// The record is read again, and the holder's binding must still be the
	// installed one: a record renewed since the holder started refuses the
	// workload, which never raises the epoch.
	act, ref := rc.gate(v)
	if ref != nil {
		return nil, ref, nil
	}
	proj, ref := rc.policy(v, v.WorkloadUnit, act, exeUse{rc.cfg.Layout.ProbeExe, activation.ExeProbe})
	if ref != nil {
		return nil, ref, nil
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref, nil
	}
	st := s.store.st
	holder, workload := st.names[v.HolderUnit], st.names[v.WorkloadUnit]
	switch {
	case holder == nil || workload == nil:
		return nil, refuse(brokerwire.CodeNotConsumed, "the launch was not consumed"), nil
	case !holder.sent:
		return nil, refuse(brokerwire.CodeNotSent, "the holder was not sent"), nil
	case holder.launch.tupleDigest != v.TupleDigest:
		return nil, refuse(brokerwire.CodeNameCollision, "the names were consumed for another tuple"), nil
	case st.newestLaunch(rc.inst.Inst16, v.Role) != holder.launch:
		return nil, refuse(brokerwire.CodeNotNewest, "a newer launch of the role was consumed"), nil
	case workload.sent:
		return nil, refuse(brokerwire.CodeWorkloadSent, "the workload was sent already"), nil
	}
	// Root's inputs of the role decide the workload's one supplementary
	// group, the render gate group, for this start only, and only from the
	// bytes the holder of this launch judged and pinned.
	gateGID, ref := rc.renderGateGID(v, holder.launch.recordDigest)
	if ref != nil {
		return nil, ref, nil
	}
	holderSpec, ref := rc.specOf(v, proj, unitid.Holder, nil)
	if ref != nil {
		return nil, ref, nil
	}
	notLive := func(why string) *Refusal { return refuse(brokerwire.CodeHolderNotLive, "%s", why) }
	if holder.observed == nil || holder.closed != "" {
		return nil, notLive("the holder is not observed"), nil
	}
	switch present, err := s.cfg.GoFiles.Present(v.HolderUnit); {
	case err != nil:
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be examined"), nil
	case present:
		return nil, notLive("the holder's go-file is still there"), nil
	}
	hs, err := s.cfg.Units.Inspect(rc.ctx, v.HolderUnit)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the holder cannot be inspected"), nil
	}
	if !hs.Live() || hs.Active != leadunit.ActiveActive {
		return nil, notLive("the holder is not loaded and active"), nil
	}
	if err := leadunit.MatchBound(holderSpec, hs, nil); err != nil {
		return nil, refuse(brokerwire.CodeUnbound, "the holder is not shown to be the unit of the launch"), nil
	}
	slave := s.slaves[v.HolderUnit]
	if slave == nil {
		return nil, refuse(brokerwire.CodePtyLost, "the launcher no longer holds the pseudo-terminal"), nil
	}
	if workload.closed != "" {
		// Closed without a send: fenced, or never sent when the launcher last
		// started. Its name can never run.
		return nil, refuse(brokerwire.CodeNameUsed, "the workload's name is closed"), nil
	}
	switch present, err := s.cfg.GoFiles.Present(v.WorkloadUnit); {
	case err != nil:
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be examined"), nil
	case present:
		return nil, refuse(brokerwire.CodeGoFilePresent, "the workload's go-file exists"), nil
	}
	// The last check: the host's addresses of this moment, which the workload
	// is denied beside the policy's prefixes. Without them nothing starts, and
	// the journal says why.
	network, added, ref := rc.hostNetwork()
	if ref != nil {
		return nil, rc.startRefused(v.WorkloadUnit, ref.Detail), nil
	}
	// The workload's terminal is handed blocking, as interactive programs
	// expect of their stdio, through a duplicate whose mode no later Fd call
	// changes. A failure keeps the held slave as it is.
	hand, err := handoff(slave, false)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the pseudo-terminal cannot be handed over"), nil
	}
	spec, ref := rc.workloadStartSpec(v, proj, &leadunit.Stdio{Input: hand, Output: hand, Error: hand}, gateGID, network)
	if ref != nil {
		hand.Close()
		return nil, ref, nil
	}

	if err := s.cfg.GoFiles.Place(v.WorkloadUnit); err != nil {
		hand.Close()
		if errors.Is(err, ErrGoFilePresent) {
			return nil, refuse(brokerwire.CodeGoFilePresent, "the workload's go-file exists"), nil
		}
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be placed"), nil
	}
	if err := s.store.appendRec(&sendRec{Name: v.WorkloadUnit}, true); err != nil {
		hand.Close()
		s.cfg.GoFiles.Remove(v.WorkloadUnit)
		return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written"), nil
	}
	state, startErr := rc.submit(act, spec)
	hand.Close()
	slave.Close()
	delete(s.slaves, v.HolderUnit)
	ok, ref := rc.afterStart(v.WorkloadUnit, spec, state, startErr)
	if ref != nil {
		return nil, ref, nil
	}
	return ok, nil, rc.networkWait(spec, state, added)
}
