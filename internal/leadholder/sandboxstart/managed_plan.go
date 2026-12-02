//go:build linux

package sandboxstart

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/unitid"
)

// The descriptor numbers both halves of a managed start give the plan's gate,
// beside SeccompFD: the pass-through step places the one connection to
// start.sock at both. The bind numbers start at plan.MinBindFD.
const (
	GateReportFD  = 4
	GateReleaseFD = 5
)

// startSockName is the holder's socket in the hook folder.
const startSockName = "start.sock"

// errNoGate refuses a managed plan that carries no gate: a plan without one
// would start the agent right after the report, before any release, so it is
// refused on both sides (the starter's plan-no-release).
var errNoGate = errors.New("sandboxstart: a managed plan without a gate is refused")

// managedPlanInput is what both halves build the managed plan from: the judged
// inputs, the profile inputs, the rows of the host (their real paths, and which
// optional rows the host has), the walks of the sources Ataniq supplies, and
// the gate.
type managedPlanInput struct {
	in          Inputs
	pin         profile.Inputs
	hostSources map[string]string
	present     map[string]bool
	walks       []plan.SourceWalk
	gate        *plan.Gate
}

// managedPlanFunc builds the managed plan. Each half keeps one as a field of
// its attempt, defaulting to buildManagedPlan, so that a test can give one that
// drops the gate.
type managedPlanFunc func(managedPlanInput) (*plan.Plan, plan.Options, error)

// buildManagedPlan is the one builder of the managed plan: the same inputs
// give the same Argv on both sides.
func buildManagedPlan(mp managedPlanInput) (*plan.Plan, plan.Options, error) {
	opt := plan.Options{
		PastaPath: mp.in.Executables.Pasta, BwrapPath: mp.in.Executables.Bwrap,
		AgentArgv:   append([]string(nil), mp.in.AgentArgv...),
		HostPresent: mp.present, HostSources: mp.hostSources, SourceWalks: mp.walks,
		Gate: mp.gate,
	}
	if mp.pin.SeccompEnabled() {
		opt.SeccompFD = SeccompFD
	}
	p, err := plan.Build(mp.pin, opt)
	if err != nil {
		return nil, opt, err
	}
	return p, opt, nil
}

// requireGate refuses a plan without a gate.
func requireGate(p *plan.Plan, opt plan.Options) error {
	if p == nil || p.Gate == nil || opt.Gate == nil {
		return errNoGate
	}
	return nil
}

// gateFor is the gate of the launch t on the socket of the hook folder, pinned
// at id.
func gateFor(hookDir string, id startwire.FileID, t unitid.Tuple) *plan.Gate {
	return &plan.Gate{
		Path: path.Join(hookDir, startSockName), Dev: id.Dev, Ino: id.Ino,
		ReportFD: GateReportFD, ReleaseFD: GateReleaseFD,
		RoleEpoch: t.Launch.Epoch, Intent: t.Launch.Intent,
	}
}

// planRef names a plan as the frames do: its digest and the SHA-256 of its
// argument vector.
func planRef(p *plan.Plan) startwire.PlanRef {
	return startwire.PlanRef{Digest: p.Digest, ArgvSHA256: plan.ArgvSHA256(p.Argv)}
}

// managedHolderPaths are the paths of a managed start that must not be visible
// inside: the launch folder and the hook folder (N7 3, row 1), then the
// layout's holder folder, as a scratch start lists it.
func managedHolderPaths(launchFolder, hookFolder string, pin profile.Inputs) []string {
	return []string{launchFolder, hookFolder, pin.Layout().Holder()}
}

// LaunchFolderOf is the launch folder of a hook folder: <r>/holder/<stem> for
// <r>/hook/<stem>. Both halves derive it so; any other form is refused.
func LaunchFolderOf(hookDir string) (string, error) {
	if !path.IsAbs(hookDir) || path.Clean(hookDir) != hookDir {
		return "", errors.New("sandboxstart: the hook folder is not an absolute, clean path")
	}
	parent, stem := path.Split(hookDir)
	parent = strings.TrimSuffix(parent, "/")
	if path.Base(parent) != "hook" || parent == "/hook" || !isStem(stem) {
		return "", errors.New("sandboxstart: the hook folder is not <run>/hook/<stem>")
	}
	return path.Join(path.Dir(parent), "holder", stem), nil
}

// isStem says s is a launch's stem: "ataniq-m2-" and 32 lower-case hex digits.
func isStem(s string) bool {
	h, ok := strings.CutPrefix(s, "ataniq-m2-")
	if !ok || len(h) != unitid.StemLen {
		return false
	}
	for i := 0; i < len(h); i++ {
		if c := h[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// managedPin is the profile inputs of judged inputs, as both halves compute
// them: the checks of trial, then the lead identity of the authority tag.
func managedPin(in Inputs) (profile.Inputs, error) {
	pin, err := in.trial(0, 0)
	if err != nil {
		return profile.Inputs{}, err
	}
	pin.LeadIdentity, err = profile.QualifiedLeadIdentity(pin.Project, in.AuthorityTag)
	if err != nil {
		return profile.Inputs{}, err
	}
	return pin, nil
}

// presentOf says which optional rows of the bind table the host has, as a
// scratch start's build step says it: a bind is present when its source
// resolved, a symbolic link when the host has a path of the same name. The
// optional rows are rows of the host or symbolic links only, so the holder can
// say the same without seeing the workspace.
func presentOf(pin profile.Inputs, res mountpoints.Resolution, hostHas func(string) bool) (map[string]bool, error) {
	binds, err := pin.Binds()
	if err != nil {
		return nil, err
	}
	skipped := map[string]bool{}
	for _, s := range res.Sources {
		if s.Skipped {
			skipped[s.Inside] = true
		}
	}
	present := map[string]bool{}
	for _, b := range binds {
		switch {
		case !b.Optional:
		case b.Kind == profile.KindSymlink:
			present[b.Inside] = hostHas(b.Inside)
		default:
			present[b.Inside] = !skipped[b.Inside]
		}
	}
	return present, nil
}

// verifyManaged is the verify-plan step of a managed plan: plan.Verify, no
// source from the runtime folder but its bound folder, no bind of a holder path
// and the pinned digest.
func verifyManaged(p *plan.Plan, opt plan.Options, in Inputs, pin profile.Inputs, holderPaths []string) error {
	var errs []error
	if probs := plan.Verify(p, pin, opt); len(probs) > 0 {
		errs = append(errs, fmt.Errorf("the plan fails its check (%d problems, first of kind %s)", len(probs), probs[0].Kind))
	}
	runtimeDir, boundDir := RuntimeFolder(in.RuntimeRoot, in.LayoutRole), boundFolder(in.RuntimeRoot, in.LayoutRole)
	for _, m := range p.Mounts {
		if m.Source != "" && related(m.Source, runtimeDir) && !below(m.Source, boundDir) {
			errs = append(errs, errors.New("the plan binds a source in or above the runtime folder and not in the bound folder"))
			break
		}
	}
	if binds, err := pin.Binds(); err != nil {
		errs = append(errs, err)
	} else if r := assert.CheckHolderBinds(binds, holderPaths); r.Status != assert.StatusOK {
		errs = append(errs, errors.New("the plan binds a path the holder owns"))
	}
	if in.ExpectedDigest == "" || p.Digest != in.ExpectedDigest {
		errs = append(errs, errors.New("the profile digest of the plan is not the pinned one"))
	}
	return errors.Join(errs...)
}
