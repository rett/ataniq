package wire

import "encoding/json"

// StartPhase is where a managed holder says its start is. The list is closed:
// a decoder refuses a phase that is not one of the seven, and a holder never
// writes another. A scratch holder has no start and says none.
type StartPhase string

// The phases, in the order a start passes them. refused ends a start from any
// phase before released.
const (
	// StartWaiting: the daemon is not yet proven on the control socket.
	StartWaiting StartPhase = "waiting"
	// StartPreparing: the starter is connected.
	StartPreparing StartPhase = "preparing"
	// StartLaunched: the launch frame was sent.
	StartLaunched StartPhase = "launched"
	// StartReported: the report line was read.
	StartReported StartPhase = "reported"
	// StartJudged: the judgement passed. Nothing was released yet.
	StartJudged StartPhase = "judged"
	// StartReleased: the release was written and the gate connection ended.
	StartReleased StartPhase = "released"
	// StartRefused: the start ended without a release the holder stands by; the
	// reason says why.
	StartRefused StartPhase = "refused"
)

// StartPhases returns the seven phases in the order of their declaration. The
// slice is a fresh one on every call.
func StartPhases() []StartPhase {
	return []StartPhase{
		StartWaiting, StartPreparing, StartLaunched, StartReported,
		StartJudged, StartReleased, StartRefused,
	}
}

// StartReason says why a start was refused. The list is closed, and a reason
// comes only with the phase refused.
type StartReason string

// The reasons. Each says when the holder gives it.
const (
	// StartWorkloadSilent: no starter connected within its time after the
	// daemon was proven, or the starter sent no ready within its time.
	StartWorkloadSilent StartReason = "workload-silent"
	// StartStarterRefused: the starter's first frames were refused or out of order.
	StartStarterRefused StartReason = "starter-refused"
	// StartPlanMismatch: the starter's plan is not the holder's own.
	StartPlanMismatch StartReason = "plan-mismatch"
	// StartSpecRefused: the spec the starter carried does not match what the holder sent.
	StartSpecRefused StartReason = "spec-refused"
	// StartGateSilent: no gate connection came within its time after launch.
	StartGateSilent StartReason = "gate-silent"
	// StartGateNoise: the gate connection carried a byte or frame it should not have.
	// A release may have been written.
	StartGateNoise StartReason = "gate-noise"
	// StartGateUnclosed: the gate connection did not end within its time after the
	// release was written. A release may have been written.
	StartGateUnclosed StartReason = "gate-unclosed"
	// StartReportTimeout: no report line came within the time limit of the inputs.
	StartReportTimeout StartReason = "report-timeout"
	// StartInsideFailed: the report of the inside probe holds a failed check.
	StartInsideFailed StartReason = "inside-failed"
	// StartOutsideFailed: a check the holder makes from outside failed.
	StartOutsideFailed StartReason = "outside-failed"
	// StartNotQualified: the build or its qualification does not allow this start.
	StartNotQualified StartReason = "not-qualified"
	// StartDaemonSilent: no authenticated status request came after the judgement
	// within its time. No release was written.
	StartDaemonSilent StartReason = "daemon-silent"
	// StartNoRelease: the build's release seam gave no release. No release was written.
	StartNoRelease StartReason = "no-release"
)

// StartReasons returns the thirteen reasons in the order of their
// declaration. The slice is a fresh one on every call.
func StartReasons() []StartReason {
	return []StartReason{
		StartWorkloadSilent, StartStarterRefused, StartPlanMismatch, StartSpecRefused,
		StartGateSilent, StartGateNoise, StartGateUnclosed, StartReportTimeout,
		StartInsideFailed, StartOutsideFailed, StartNotQualified, StartDaemonSilent,
		StartNoRelease,
	}
}

// StartStatus is the start of a managed launch as the holder sees it, the
// optional "start" member of [Status]. Reason is set with the phase refused
// and with no other.
type StartStatus struct {
	Phase  StartPhase  `json:"phase" wire:"required"`
	Reason StartReason `json:"reason,omitempty"`
}

// Validate reports whether the status is one the wire carries: a phase of the
// list; with refused a reason of the list, and with any other phase none. A
// refusal names the member and never the value, which a peer chose.
func (s StartStatus) Validate() error {
	if !knownPhase(s.Phase) {
		return invalidf("start phase is not one of the phases")
	}
	if s.Phase != StartRefused {
		if s.Reason != "" {
			return invalidf("start reason is set with a phase that is not refused")
		}
		return nil
	}
	if s.Reason == "" {
		return invalidf("start reason is missing with the phase refused")
	}
	if !knownReason(s.Reason) {
		return invalidf("start reason is not one of the reasons")
	}
	return nil
}

// Released reports whether the start is released: true for the phase released
// only. judged and refused are not released.
func (s StartStatus) Released() bool { return s.Phase == StartReleased }

// startOrder is the straight path of a start, from its first phase to its last.
var startOrder = []StartPhase{StartWaiting, StartPreparing, StartLaunched, StartReported, StartJudged, StartReleased}

// StartStepAllowed reports whether a start may go from one phase to another:
// to the phase right after it in the order waiting, preparing, launched,
// reported, judged, released, or to refused from any of waiting to judged.
// Nothing follows released or refused, and no phase is skipped, repeated or
// left backwards. An unknown phase on either side is false.
func StartStepAllowed(from, to StartPhase) bool {
	i := orderIndex(from)
	if i < 0 {
		return false
	}
	if to == StartRefused {
		return i < len(startOrder)-1
	}
	return i+1 < len(startOrder) && startOrder[i+1] == to
}

func orderIndex(p StartPhase) int {
	for i, q := range startOrder {
		if q == p {
			return i
		}
	}
	return -1
}

func knownPhase(p StartPhase) bool {
	for _, q := range StartPhases() {
		if q == p {
			return true
		}
	}
	return false
}

func knownReason(r StartReason) bool {
	for _, q := range StartReasons() {
		if q == r {
			return true
		}
	}
	return false
}

// checkStartMembers refuses what the decoded struct cannot show of the start
// member of a response's status: a present "start": null, and a present
// "reason": null or "reason": "" inside it (each decodes as no value).
func checkStartMembers(payload []byte) error {
	var top map[string]json.RawMessage
	if json.Unmarshal(payload, &top) != nil {
		return nil
	}
	var status map[string]json.RawMessage
	if json.Unmarshal(top["status"], &status) != nil {
		return nil
	}
	raw, ok := status["start"]
	if !ok {
		return nil
	}
	var start map[string]json.RawMessage
	if json.Unmarshal(raw, &start) != nil || start == nil {
		return invalidf("start is null or not an object")
	}
	if reason, ok := start["reason"]; ok {
		var v *string
		if json.Unmarshal(reason, &v) != nil || v == nil || *v == "" {
			return invalidf("start reason is null or empty")
		}
	}
	return nil
}
