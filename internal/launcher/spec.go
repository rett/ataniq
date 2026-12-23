package launcher

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// specInput is everything the launcher builds a unit's spec from: the tuple of
// the launch and the purpose, root's instance and project, the layout and the
// root. Nothing in a request is among them but the record the tuple came from.
type specInput struct {
	Tuple   unitid.Tuple
	Purpose unitid.Purpose
	Inst    *instanceConf
	Proj    *projectConf
	Layout  hostlayout.Layout
	Root    string
	// GoFile is the path of the unit's go-file, from the go-file store.
	GoFile string
	// Stdio is the descriptors of a start; nil for a spec that is only matched.
	Stdio *leadunit.Stdio
	// GateGID is the gid of the layout's render gate group for the start of a
	// workload whose root inputs name the gate folder (renderGateGID), and 0
	// for every other spec. buildSpec refuses it for a holder.
	GateGID uint32
	// Network is the network limit for the start of a workload (hostNetwork),
	// and nil for every other spec: one that is only compared with an
	// inspection has none, so a stop never needs the host's addresses.
	// buildSpec refuses it for a holder.
	Network *leadunit.Network
}

// hostJoin joins the root and layout paths.
func hostJoin(root string, elems ...string) string {
	return path.Join(append([]string{root}, elems...)...)
}

// folderStem returns the name of a launch's folders: the holder name without
// its purpose and suffix, after the name has parsed through unitid.
func folderStem(holderName string) (string, error) {
	if _, p, err := unitid.ParseName(holderName); err != nil || p != unitid.Holder {
		return "", fmt.Errorf("launcher: %q is not a holder unit name", holderName)
	}
	return strings.TrimSuffix(holderName, "-"+string(unitid.Holder)+".service"), nil
}

// launchFolder and hookFolder are a launch's runtime folders, Root joined with
// the layout's instance run folder, the instance and the stem.
func launchFolder(root string, lay hostlayout.Layout, inst16, stem string) string {
	return hostJoin(root, lay.InstanceRun, inst16, holderFolderName, stem)
}

func hookFolder(root string, lay hostlayout.Layout, inst16, stem string) string {
	return hostJoin(root, lay.InstanceRun, inst16, hookFolderName, stem)
}

// inputsPath is the path of root's managed inputs file of a role, the layout's
// sandbox inputs folder below the root joined with <role>.json. The spec names
// it and nothing more. The launcher reads the file at one point only, the start
// of a workload, and takes one member from it: sources.render_gate_dir, which
// decides the workload's supplementary group (renderGateGID) when the file is
// the one the holder pinned. The starter and the holder judge the whole file
// themselves.
func inputsPath(root string, lay hostlayout.Layout, role string) string {
	return hostJoin(root, lay.SandboxInputs, role+".json")
}

// recordingsFolder is the layout's folder of the leads' recordings below the
// root, which the workload's command line names (--recordings). The launcher
// never opens, makes or checks it: the hiding is by path, and the holder
// refuses a start when the folder exists and is not its own real path.
func recordingsFolder(root string, lay hostlayout.Layout) string {
	return hostJoin(root, lay.RecordingsDir)
}

// checkRecordingsFolder refuses a layout whose recordings folder is not an
// absolute, clean path other than the root. The error names the field and not
// its value.
func checkRecordingsFolder(lay hostlayout.Layout) error {
	if p := lay.RecordingsDir; !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
		return fmt.Errorf("launcher: the layout's RecordingsDir is not an absolute, clean folder below the root")
	}
	return nil
}

// checkInputsFolder refuses a layout whose sandbox inputs folder is not an
// absolute, clean path other than the root. The error names the field and not
// its value.
func checkInputsFolder(lay hostlayout.Layout) error {
	if p := lay.SandboxInputs; !path.IsAbs(p) || path.Clean(p) != p || p == "/" {
		return fmt.Errorf("launcher: the layout's SandboxInputs is not an absolute, clean folder below the root")
	}
	return nil
}

// parentHolderName returns the holder name of the lead launch a coordinator's
// tuple names as its parent, or "" for a lead.
func parentHolderName(t unitid.Tuple) (string, error) {
	if t.Parent == nil {
		return "", nil
	}
	project, _, _ := strings.Cut(t.Role, "/")
	lead := unitid.Tuple{Authority: t.Authority, Incarnation: t.Incarnation, Role: project + "/lead", Launch: *t.Parent}
	return lead.UnitName(unitid.Holder)
}

// buildSpec is the one place a unit's spec is made. Every start and every
// comparison with an inspection uses it, so a spec is never taken from a
// request. The properties are root's: the executable and its fixed flags, the
// account (each account has its own primary group, so the group is the user),
// the slice of the instance, the limits of the project, the environment, the
// working directory and the go-file. No other field is set, and Hardening stays
// empty. The workload's fixed flags name the hook folder, the recordings folder
// and root's inputs file, all from the layout and the verified tuple: no
// request, holder or projects-file line sets any of them. A workload's one supplementary group is GateGID when it is
// not 0, which only the start of a workload passes; a holder's spec never has
// one, and a GateGID given for a holder is an error. The network limit follows
// the same rule: Network is copied into a workload's spec when it is given and
// refused for a holder. A workload's spec without one is for a comparison only:
// it does not validate, so no start can use it.
func buildSpec(in specInput) (leadunit.Spec, error) {
	name, err := in.Tuple.UnitName(in.Purpose)
	if err != nil {
		return leadunit.Spec{}, err
	}
	holder, err := in.Tuple.UnitName(unitid.Holder)
	if err != nil {
		return leadunit.Spec{}, err
	}
	stem, err := folderStem(holder)
	if err != nil {
		return leadunit.Spec{}, err
	}
	tuple := in.Tuple
	if tuple.Parent != nil {
		p := *tuple.Parent
		tuple.Parent = &p
	}
	limits := in.Proj.Limits
	spec := leadunit.Spec{
		Unit:   name,
		Epoch:  tuple.Launch.Epoch,
		Intent: tuple.Launch.Intent,
		Env:    append([]string(nil), unitEnv...),
		Limits: &limits,
		Bound:  &leadunit.Bound{Tuple: tuple, Purpose: in.Purpose},
		Slice:  in.Inst.Slice,
		GoFile: in.GoFile,
		Stdio:  in.Stdio,
	}
	switch in.Purpose {
	case unitid.Holder:
		lf := launchFolder(in.Root, in.Layout, in.Inst.Inst16, stem)
		spec.Argv = []string{hostJoin(in.Root, in.Layout.LibDir, in.Layout.HolderExe), "--managed", "--launch-dir", lf}
		spec.WorkDir = lf
		spec.User, spec.Group = in.Proj.HolderUser, in.Proj.HolderUser
		if spec.Parent, err = parentHolderName(tuple); err != nil {
			return leadunit.Spec{}, err
		}
		if in.GateGID != 0 {
			return leadunit.Spec{}, fmt.Errorf("launcher: a holder never gets the render gate group")
		}
		if in.Network != nil {
			return leadunit.Spec{}, fmt.Errorf("launcher: a holder never gets a network limit")
		}
	case unitid.Workload:
		hf := hookFolder(in.Root, in.Layout, in.Inst.Inst16, stem)
		if err := checkInputsFolder(in.Layout); err != nil {
			return leadunit.Spec{}, err
		}
		if err := checkRecordingsFolder(in.Layout); err != nil {
			return leadunit.Spec{}, err
		}
		// The starter takes the inputs path from this argument and from nowhere
		// else; buildSpec reads nothing there (the starter and the holder each
		// read the file themselves, and only a workload's start reads its
		// render gate member, from the bytes the holder pinned, before
		// buildSpec, see renderGateGID).
		// The recordings folder is the layout's, below the root like every
		// other path here: the starter lists it as a holder path, and the
		// holder names the same folder from its own layout, so a start in
		// which only one half names it is refused by their comparison.
		spec.Argv = []string{hostJoin(in.Root, in.Layout.LibDir, in.Layout.ProbeExe), "--managed-start", "--hook-dir", hf,
			"--recordings", recordingsFolder(in.Root, in.Layout), "--inputs", inputsPath(in.Root, in.Layout, tuple.Role)}
		spec.WorkDir = hostJoin(in.Root, in.Proj.Workspace)
		spec.User, spec.Group = in.Proj.WorkloadUser, in.Proj.WorkloadUser
		spec.Parent = holder
		if in.GateGID != 0 {
			spec.SupplementaryGroups = []uint32{in.GateGID}
		}
		if n := in.Network; n != nil {
			spec.Network = &leadunit.Network{Deny: slices.Clone(n.Deny), Allow: slices.Clone(n.Allow)}
		}
	default:
		return leadunit.Spec{}, fmt.Errorf("launcher: purpose %q is not holder or workload", in.Purpose)
	}
	return spec, nil
}

// projectOf returns the project part of a role: the text before the first
// slash.
func projectOf(role string) string {
	p, _, _ := strings.Cut(role, "/")
	return p
}
