//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"errors"
	"slices"

	"ataniq/internal/activation"
	"ataniq/internal/approval/controlcard"
	"ataniq/internal/leadholder/wire"
)

// This file is a logic difference of the dev launch build (the dev launch
// note's list of logic differences, R11). The daemon's D2 step proves a managed
// holder: the offer, the hello check and the proof. With a launch spec it then
// agrees the spec (pk4Launch). This step has no spec: after the proof it sends
// one authenticated status request and no more, and it does so only while the
// dev waiver lists pk4-client among the checks this build does not have. The
// holder opens its start socket on the proof alone in that case.
//
// The hello's build, its packs and the status's free text are compared with
// nothing on this path: they are discarded where pk4Status returns them, and
// never kept, formatted, logged, shown or stored. The step reads no file, draws
// and dials only through pk4Status, writes nothing and retries nothing.
//
// The build rows of pk4-launch-spec remove pk4-client from the dev profile's
// missing checks. After them a waiver that omits it gets errPK4SpecMissing
// here, and they delete both this file and devlaunch_off_pk4_linux.go.
//
// The desk start's stand-in for the launch-policy verdict uses the same
// waiver word. pk4-launch-spec deletes it with the rest of this file.

// pk4WaiverCheck is the word of the dev profile's absent_checks for the PK-4
// client (internal/activation, profile_devlaunch.go). That constant is not
// exported; a test ties the two.
const pk4WaiverCheck = "pk4-client"

type deskJudgeError string

const (
	judgeNotComposed       deskJudgeError = "judge-not-composed"
	judgePlanKey           deskJudgeError = "plan-key"
	judgeControlNotOff     deskJudgeError = "control-not-off"
	judgeWaiverUnavailable deskJudgeError = "waiver-unavailable"
	judgeVerdictRequired   deskJudgeError = "verdict-required"
	judgeDevRecheck        deskJudgeError = "dev-recheck"
)

func (e deskJudgeError) Error() string { return "dev desk judge: " + string(e) }

func (m *managedDaemon) devDeskJudge(read func() activation.State) func(StartPlan) error {
	recheck, home := m.cfg.DeskRecheck, m.cfg.Instance.Authority
	return func(plan StartPlan) error {
		return devRootWordsJudge(read, recheck, home, plan)
	}
}

func devRootWordsJudge(read func() activation.State, recheck func(context.Context, StartGrant) error, home string, plan StartPlan) error {
	if read == nil || recheck == nil || home == "" {
		return judgeNotComposed
	}
	key := controlcard.Key{Home: home, Project: plan.Project, Role: plan.Role}
	if plan.Role != planRoleWord || plan.Start.Key != key {
		return judgePlanKey
	}
	p := plan.Start.Provider
	if !p.RemoteControlOff || !p.WorkspaceHooksOff || !p.HookSettingsReadOnly {
		return judgeControlNotOff
	}
	act := read()
	if act.Status != activation.Valid || act.Verified == nil {
		return judgeWaiverUnavailable
	}
	if !slices.Contains(act.Verified.Record.Waiver.AbsentChecks, pk4WaiverCheck) {
		return judgeVerdictRequired
	}
	g := StartGrant{Project: plan.Project, Role: plan.Role, Target: plan.Target, Launch: plan.Launch, Start: plan.Start}
	if recheck(context.Background(), g) != nil {
		return judgeDevRecheck
	}
	return nil
}

// pk4ProveWaived proves the holder without a launch spec: the offer, the hello
// check, the proof and one authenticated status request. act is the activation
// state the daemon judged this start against; the call reads no file. On
// success the result is the holder's start status with the phase waiting. A
// holder whose start is refused gives its status and errPK4StartRefused. Every
// other answer is an error and a zero status.
func (h *pk4Holder) pk4ProveWaived(ctx context.Context, act activation.State) (wire.StartStatus, error) {
	if act.Status != activation.Valid || act.Verified == nil ||
		!slices.Contains(act.Verified.Record.Waiver.AbsentChecks, pk4WaiverCheck) {
		return wire.StartStatus{}, errPK4SpecMissing
	}
	st, _, _, err := h.pk4Status(ctx)
	if err != nil {
		return wire.StartStatus{}, err
	}
	if st.Start == nil {
		return wire.StartStatus{}, &pk4ProtocolError{Step: "response", Err: errors.New("a status answer without a start")}
	}
	switch st.Start.Phase {
	case wire.StartWaiting:
		return *st.Start, nil
	case wire.StartRefused:
		return *st.Start, errPK4StartRefused
	}
	return wire.StartStatus{}, &pk4ProtocolError{Step: "response", Err: errors.New("a start phase that cannot be before the spec")}
}
