package launchpolicy

import (
	"errors"
	"slices"

	"ataniq/internal/pack"
)

// managedRules is the optional statement a managed launch is held to: for each
// control, how the build turns the feature off. A scratch or canary launch
// never reads it. It is covered by the canonical bytes and the digest.
type managedRules struct {
	Dialogs struct {
		MCP      control `json:"mcp"`
		Plan     control `json:"plan_approval"`
		Question control `json:"question"`
		Trust    control `json:"trust"`
	} `json:"dialogs"`
	RemoteControl control `json:"remote_control"`
	// WorkspaceHooks and WorkspacePermissionRules mean every layer below the
	// managed one: the workspace, the user and the local layer.
	WorkspaceHooks           control `json:"workspace_hooks"`
	WorkspacePermissionRules control `json:"workspace_permission_rules"`
}

// control records how one feature is turned off. By is one of:
//
//   - file: the setting that turns the feature off is one required entry of a
//     files row, named by PathRole and Path, so JudgeFiles already holds the
//     installed file to that entry's exact type and text;
//   - form: an exact launch option, named by Form and required for both kinds,
//     turns it off;
//   - absent: the build has no such feature;
//   - none: the build has the feature and nothing turns it off.
//
// Spellings, when present, are refused options that turn the feature on. Each
// is the text of one refused entry, so none can also be an admitted form.
type control struct {
	By        string       `json:"by"`
	PathRole  optionalText `json:"path_role,omitzero"`
	Path      []Comp       `json:"path,omitzero"`
	Form      optionalText `json:"form,omitzero"`
	Spellings []string     `json:"spellings,omitzero"`
	Evidence  evidence     `json:"evidence"`
}

const (
	byFile   = "file"
	byForm   = "form"
	byAbsent = "absent"
	byNone   = "none"
)

// The fixed names of the controls, in the order a managed launch is judged and
// reported. They are written here, never built from input.
const (
	ctlRemoteControl = "remote-control"
	ctlWorkHooks     = "workspace-hooks"
	ctlWorkRules     = "workspace-permission-rules"
	ctlDialogMCP     = "dialog:mcp"
	ctlDialogPlan    = "dialog:plan-approval"
	ctlDialogAsk     = "dialog:question"
	ctlDialogTrust   = "dialog:trust"
)

type namedControl struct {
	name string
	c    *control
}

// controls lists the controls in the fixed order.
func (m *managedRules) controls() [7]namedControl {
	return [7]namedControl{
		{ctlRemoteControl, &m.RemoteControl},
		{ctlWorkHooks, &m.WorkspaceHooks},
		{ctlWorkRules, &m.WorkspacePermissionRules},
		{ctlDialogMCP, &m.Dialogs.MCP},
		{ctlDialogPlan, &m.Dialogs.Plan},
		{ctlDialogAsk, &m.Dialogs.Question},
		{ctlDialogTrust, &m.Dialogs.Trust},
	}
}

func (p *Policy) validateManaged(check evidenceCheck) error {
	m := p.doc.Managed
	if m == nil {
		return nil
	}
	for _, n := range m.controls() {
		if err := p.validateControl(n.c, check); err != nil {
			return errors.New("invalid managed control " + n.name + ": " + err.Error())
		}
	}
	return nil
}

func (p *Policy) validateControl(c *control, check evidenceCheck) error {
	switch c.By {
	case byFile:
		row := p.files[string(c.PathRole)]
		if row == nil || c.Path == nil || c.Form != "" {
			return errors.New("file control needs a files row and a path, and no form")
		}
		if !slices.ContainsFunc(row.Required, func(k requirement) bool { return comparePath(k.Path, c.Path) == 0 }) {
			return errors.New("path is not a required entry of the row")
		}
	case byForm:
		if c.PathRole != "" || c.Path != nil {
			return errors.New("form control carries a file")
		}
		if err := p.checkControlForm(string(c.Form)); err != nil {
			return err
		}
	case byAbsent, byNone:
		if c.PathRole != "" || c.Path != nil || c.Form != "" {
			return errors.New("control carries a file or a form")
		}
	default:
		return errors.New("unknown by")
	}
	if c.Spellings != nil {
		if len(c.Spellings) == 0 || !sorted(c.Spellings) {
			return errors.New("invalid spellings")
		}
		for _, s := range c.Spellings {
			if !slices.ContainsFunc(p.doc.Refused, func(r refused) bool { return r.text() == s }) {
				return errors.New("spelling is not a refused option")
			}
		}
	}
	// A control is a launch-time fact of one build, never read from help text.
	if c.Evidence.Source == "help" || !check(c.Evidence, "") {
		return errors.New("invalid evidence")
	}
	return nil
}

// checkControlForm requires an exact option, required for both kinds, that is
// neither the separator nor the executable and that every transport the
// executable admits also admits.
func (p *Policy) checkControlForm(id string) error {
	i := slices.IndexFunc(p.doc.Forms, func(f form) bool { return f.ID == id })
	if i < 0 {
		return errors.New("unknown form")
	}
	f := &p.doc.Forms[i]
	if f.Shape != "exact" || f.Separator || f == p.executable || !bothRequired(f) {
		return errors.New("form is not a required exact option")
	}
	for _, t := range []pack.Transport{pack.Terminal, pack.Protocol} {
		if p.executable.transports(t) && !f.transports(t) {
			return errors.New("form is narrower than the executable")
		}
	}
	return nil
}
