package launcher

import (
	"encoding/json"
	"errors"
	"strings"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

// groupFile is the host's group file, below Config.Root, relative. It is the
// one file the launcher reads that is not at a path of the layout: the layout
// names the render gate group (RenderGateGroup), and only this file gives its
// gid. It is read with the rules of every trust-root list (owned by root, not
// group- or other-writable, regular, mode 0644 or stricter, at most 64 KiB), and
// no name service is asked.
const groupFile = "etc/group"

// renderGateGID decides the one supplementary group of the workload of role at
// its start, after root's policy and before the consumed index: the gid of the
// layout's render gate group when root's managed inputs file of the role
// (inputsPath, which the workload's --inputs names) names
// sources.render_gate_dir, and 0, no group, otherwise. It is the launcher's half
// of the opt-in whose other half is the holder's bind of the gate folder; the
// gate peers file still decides who the broker admits, and the group file keeps
// the gate group memberless.
//
//   - No file at that path (any name on the way missing): 0. A coordinator has
//     no inputs file of its own, and a lead without one cannot pass its holder.
//   - A file that fails a trust-root rule, or that is not a JSON object whose
//     inputs member is an object with an optional sources object whose
//     render_gate_dir is a string: trust-root. The holder judges the file
//     strictly (canonical form, exact keys); this read takes only the one
//     member, with the same decoder.
//   - render_gate_dir empty or absent: 0.
//   - render_gate_dir that is not exactly the layout's RenderSocketDir (as the
//     holder pins it), or a layout without one: trust-root, nothing sent.
//   - Otherwise the gid of RenderGateGroup in the group file: exactly one line
//     NAME:PASSWORD:GID:MEMBERS for the name, a canonical id that
//     leadunit.ValidGroupID accepts and that is no account's gid of the trust
//     root (a daemon's, a holder's or a workload's). Anything else is
//     trust-root. Only the gid is taken: the members are not judged here.
//
// No refusal quotes the file: each names the path and the rule.
func (rc *reqCtx) renderGateGID(role string) (uint32, *Refusal) {
	lay := rc.cfg.Layout
	if err := checkInputsFolder(lay); err != nil {
		return 0, refuse(brokerwire.CodeTrustRoot, "%s", err.Error())
	}
	dir, err := relOf(lay.SandboxInputs)
	if err != nil {
		return 0, trustRefusal(err)
	}
	rel := dir + "/" + role + ".json"
	b, err := readTrusted(rc.cfg.Root, rel)
	switch {
	case missingName(err):
		return 0, nil
	case err != nil:
		return 0, trustRefusal(err)
	}
	gateDir, err := renderGateDirOf(b)
	if err != nil {
		return 0, trustRefusal(&trustError{rel, err.Error()})
	}
	switch {
	case gateDir == "":
		return 0, nil
	case lay.RenderSocketDir == "" || gateDir != lay.RenderSocketDir:
		return 0, trustRefusal(&trustError{rel, "names a render gate folder that is not the layout's"})
	case lay.RenderGateGroup == "":
		return 0, trustRefusal(&trustError{rel, "names the render gate folder, and the layout names no render gate group"})
	}
	gb, err := readTrusted(rc.cfg.Root, groupFile)
	if err != nil {
		return 0, trustRefusal(err)
	}
	gid, err := groupGID(gb, lay.RenderGateGroup)
	if err != nil {
		return 0, trustRefusal(&trustError{groupFile, err.Error()})
	}
	if who := rc.accountWithGID(gid); who != "" {
		return 0, trustRefusal(&trustError{groupFile, "the render gate group's gid is the gid of " + who})
	}
	return gid, nil
}

// missingName reports whether a trust-root error says that a name on the way
// does not exist.
func missingName(err error) bool {
	var te *trustError
	return errors.As(err, &te) && te.rule == ruleMissing
}

// renderGateDirOf reads sources.render_gate_dir out of the bytes of a managed
// inputs file: "" when the inputs have no sources member or it has no such
// member. The error never quotes the file.
func renderGateDirOf(b []byte) (string, error) {
	var outer struct {
		Inputs json.RawMessage `json:"inputs"`
	}
	var inner struct {
		Sources *struct {
			RenderGateDir *string `json:"render_gate_dir"`
		} `json:"sources"`
	}
	bad := errors.New("is not a managed inputs file whose sources.render_gate_dir is a string")
	if json.Unmarshal(b, &outer) != nil || len(outer.Inputs) == 0 || json.Unmarshal(outer.Inputs, &inner) != nil {
		return "", bad
	}
	if inner.Sources == nil || inner.Sources.RenderGateDir == nil {
		return "", nil
	}
	return *inner.Sources.RenderGateDir, nil
}

// groupGID returns the gid of the group name in the bytes of a group file:
// exactly one line of four members separated by colons whose first is name,
// with a third that parseID and leadunit.ValidGroupID accept. Other lines are
// not judged. The error never quotes the file.
func groupGID(b []byte, name string) (uint32, error) {
	var gid uint32
	found := false
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Split(l, ":")
		if f[0] != name {
			continue
		}
		if found {
			return 0, errors.New("names the render gate group twice")
		}
		found = true
		if len(f) != 4 {
			return 0, errors.New("the render gate group's line is not NAME:PASSWORD:GID:MEMBERS")
		}
		id, ok := parseID(f[2])
		if !ok || !leadunit.ValidGroupID(id) {
			return 0, errors.New("the render gate group's gid is not a canonical id outside the dynamic and overflow ids")
		}
		gid = id
	}
	if !found {
		return 0, errors.New("does not name the render gate group")
	}
	return gid, nil
}

// accountWithGID names the account of the trust root whose gid is gid, or
// returns "": a daemon of an instance, or a holder or workload of a project.
func (rc *reqCtx) accountWithGID(gid uint32) string {
	for _, i := range sortedKeys(rc.tr.instances) {
		if rc.tr.instances[i].DaemonGID == gid {
			return "the daemon of " + i
		}
	}
	for _, name := range sortedKeys(rc.tr.projects) {
		p := rc.tr.projects[name]
		switch gid {
		case p.HolderGID:
			return "the holder of " + name
		case p.WorkloadGID:
			return "the workload of " + name
		}
	}
	return ""
}
