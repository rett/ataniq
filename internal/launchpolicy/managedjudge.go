package launchpolicy

import (
	"slices"

	"ataniq/internal/pack"
)

// ControlState says how a control stands in an admitted managed launch.
type ControlState string

const (
	// StateOffByFile: the installed file holds the entry that turns the feature off.
	StateOffByFile ControlState = "off-by-file"
	// StateOffByForm: the spec carries the option that turns the feature off.
	StateOffByForm ControlState = "off-by-form"
	// StateAbsent: the build has no such feature.
	StateAbsent ControlState = "absent"
	// StateLeftToFence: the build has the feature and nothing turns it off. A lead
	// that reaches it waits; the fence's recognizer sees the dialog.
	StateLeftToFence ControlState = "left-to-fence"
)

// Dialog is the state of one dialog a lead could stop at. Kind is one of
// "mcp", "plan-approval", "question" and "trust".
type Dialog struct {
	Kind  string
	State ControlState
}

// Managed is the admitted managed launch: what Judge returned, the policy's
// identity, the permission mode and the state of every control.
//
// The start card is built from it. Name is Pack, Build is Build,
// PermissionMode is Mode, Class is string(Class), and the card's remote
// control and workspace hooks lines are RemoteControlOff and WorkspaceHooksOff.
// Its hook settings line is a property of the sandbox's bind table, not of the
// launch policy, so the caller takes it from the sandbox profile. The dialogs
// are not on the card; a console shows StateLeftToFence as a lead that waits at a
// dialog nobody can answer there.
type Managed struct {
	Verdict
	Pack  pack.Name
	Build string
	Mode  string

	RemoteControlOff  bool
	WorkspaceHooksOff bool // workspace hooks and workspace permission rules both off

	RemoteControl, WorkspaceHooks, WorkspacePermissionRules ControlState
	// Dialogs always holds four rows, in the order mcp, plan-approval,
	// question, trust.
	Dialogs []Dialog
}

// JudgeManaged judges a managed launch: Judge, then JudgeFiles, then the
// managed stage. A refusal of an earlier stage is returned unchanged, even
// when a later stage would also refuse. It judges values and calls nothing.
func JudgeManaged(p *Policy, l pack.Launch, s Snapshot, spec Spec, intent Intent, inv Inventory, files []FileView) (Managed, *Refusal) {
	v, r := Judge(p, l, s, spec, intent)
	if r != nil {
		return Managed{}, r
	}
	return judgeManaged(p, v, s, inv, files)
}

// RecheckManaged is JudgeManaged for a received spec with no access to the
// template: Recheck, then JudgeFiles, then the managed stage. It refuses what
// JudgeManaged refuses wherever Judge and Recheck agree.
func RecheckManaged(p *Policy, spec Spec, s Snapshot, intent Intent, inv Inventory, files []FileView) (Managed, *Refusal) {
	v, r := Recheck(p, spec, s, intent)
	if r != nil {
		return Managed{}, r
	}
	return judgeManaged(p, v, s, inv, files)
}

func judgeManaged(p *Policy, v Verdict, s Snapshot, inv Inventory, files []FileView) (Managed, *Refusal) {
	if r := JudgeFiles(p, s, inv, files); r != nil {
		return Managed{}, r
	}
	m := p.doc.Managed
	if m == nil {
		return Managed{}, refuse("managed-unrecorded", 4, "policy")
	}
	kind, _ := identity(p, s)
	states := make(map[string]ControlState, 7)
	for _, n := range m.controls() {
		st, code := p.controlState(n, kind, s, inv)
		if code != "" {
			return Managed{}, refuse(code, 4, "managed["+n.name+"]")
		}
		states[n.name] = st
	}
	out := Managed{
		Verdict:                  v,
		Pack:                     p.doc.Pack,
		Build:                    p.doc.Version,
		Mode:                     s.Mode,
		RemoteControl:            states[ctlRemoteControl],
		WorkspaceHooks:           states[ctlWorkHooks],
		WorkspacePermissionRules: states[ctlWorkRules],
		Dialogs: []Dialog{
			{"mcp", states[ctlDialogMCP]},
			{"plan-approval", states[ctlDialogPlan]},
			{"question", states[ctlDialogAsk]},
			{"trust", states[ctlDialogTrust]},
		},
	}
	// An admitted state of these controls is always one that turns the feature
	// off; a state that does not is refused above.
	out.RemoteControlOff = true
	out.WorkspaceHooksOff = out.WorkspaceHooks.off() && out.WorkspacePermissionRules.off()
	return out, nil
}

func (c ControlState) off() bool {
	return c == StateOffByFile || c == StateOffByForm || c == StateAbsent
}

// controlState judges one control of the managed stage. The code is empty when
// the control is admitted.
func (p *Policy) controlState(n namedControl, kind string, s Snapshot, inv Inventory) (ControlState, string) {
	dialog := n.name != ctlRemoteControl && n.name != ctlWorkHooks && n.name != ctlWorkRules
	switch c := n.c; c.By {
	case byAbsent:
		return StateAbsent, ""
	case byFile:
		bound := 0
		for _, f := range inv {
			if f.PathRole == string(c.PathRole) {
				bound++
			}
		}
		if bound != 1 {
			return "", "managed-control-unbound"
		}
		return StateOffByFile, ""
	case byForm:
		i := slices.IndexFunc(p.doc.Forms, func(f form) bool { return f.ID == string(c.Form) })
		if i < 0 || !p.doc.Forms[i].admitted(kind, s.Transport) {
			return "", "managed-control-unplaceable"
		}
		return StateOffByForm, ""
	}
	if dialog {
		return StateLeftToFence, ""
	}
	return "", "managed-control-unavailable"
}
