package launcher

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// tGateGID is the render gate group's gid in the test's group file.
const tGateGID = 991

// inputsRel is the layout path of root's managed inputs file of the fixture
// project's lead.
func (tr *tree) inputsRel() string { return path.Join(tr.lay.SandboxInputs, tProject, "lead.json") }

// writeInputs writes root's inputs file of the lead with sources as the inner
// inputs' sources member (nil: no member).
func (tr *tree) writeInputs(sources map[string]any, mode os.FileMode) {
	tr.t.Helper()
	inner := map[string]any{"project": tProject, "layout_role": "lead"}
	if sources != nil {
		inner["sources"] = sources
	}
	b, err := json.Marshal(map[string]any{"version": 1, "project": tProject, "layout_role": "lead", "inputs": inner})
	if err != nil {
		tr.t.Fatal(err)
	}
	tr.write(tr.inputsRel(), string(b)+"\n", mode)
}

// writeGroups writes the group file of the host with the lines.
func (tr *tree) writeGroups(lines ...string) {
	tr.t.Helper()
	tr.dir("/etc", 0o755)
	tr.write("/etc/group", strings.Join(lines, "\n")+"\n", 0o644)
}

// gateLine is the group file's line of the layout's render gate group.
func (tr *tree) gateLine(gid string) string { return tr.lay.RenderGateGroup + ":x:" + gid + ":" }

// lastSpec returns the last started spec.
func (rg *rig) lastSpec() leadunit.Spec {
	rg.t.Helper()
	specs := rg.fake.StartedSpecs()
	if len(specs) == 0 {
		rg.t.Fatal("no spec was started")
	}
	return specs[len(specs)-1]
}

func managedNames(s leadunit.Spec) string {
	var n []string
	for _, p := range leadunit.ManagedProperties(s) {
		n = append(n, p.Name+"="+p.Value)
	}
	return strings.Join(n, " ")
}

// The workload of a lead whose root inputs name the layout's gate folder gets
// the gate group's gid as its one supplementary group, and its unit's
// properties name it; the holder never does.
func TestRenderGateGroupFromInputs(t *testing.T) {
	rg := newRig(t)
	tr := rg.tree
	if tr.lay.RenderSocketDir == "" || tr.lay.RenderGateGroup == "" {
		t.Fatal("the layout names no render gate folder or group")
	}
	tr.writeGroups("root:x:0:", "daemon:x:1:", tr.gateLine(fmt.Sprint(tGateGID)), "users:x:100:")
	tr.writeInputs(map[string]any{"agent_install": "/opt/agent", "render_gate_dir": tr.lay.RenderSocketDir}, 0o644)

	l := rg.startLead(1, 'a')
	rg.mustOK(rg.startWorkload(l.line))
	specs := rg.fake.StartedSpecs()
	if len(specs) != 2 {
		t.Fatalf("%d specs", len(specs))
	}
	h, w := specs[0], specs[1]
	if h.SupplementaryGroups != nil || strings.Contains(managedNames(h), "SupplementaryGroups") {
		t.Errorf("the holder has a group: %v", h.SupplementaryGroups)
	}
	if !reflect.DeepEqual(w.SupplementaryGroups, []uint32{tGateGID}) {
		t.Fatalf("the workload's groups %v", w.SupplementaryGroups)
	}
	props := leadunit.ManagedProperties(w)
	if len(props) != 5 || props[4] != (leadunit.Property{Name: "SupplementaryGroups", Value: "991"}) {
		t.Errorf("the workload's properties %s", managedNames(w))
	}
	// Everything else is the golden workload's.
	got := w
	got.Stdio, got.Bound, got.SupplementaryGroups = nil, nil, nil
	if want := workloadGolden(tr, l.holder, l.workload, 1, 'a'); !reflect.DeepEqual(got, want) {
		t.Errorf("workload:\n got  %+v\n want %+v", got, want)
	}
	if err := w.Validate(); err != nil {
		t.Errorf("the started workload does not validate: %v", err)
	}
	// The group is no part of the unit's identity: the stops' spec, rebuilt
	// without it, matches the unit, and a stop works with the inputs gone.
	os.Remove(tr.abs(tr.inputsRel()))
	rg.mustOK(rg.inspect(l.line, l.workload))
}

// Without the key, with an empty one, or without an inputs file, the workload
// gets no group, and no group file is read.
func TestRenderGateGroupAbsent(t *testing.T) {
	cases := map[string]func(tr *tree){
		"no inputs file":    func(tr *tree) {},
		"no sources member": func(tr *tree) { tr.writeInputs(nil, 0o644) },
		"no key":            func(tr *tree) { tr.writeInputs(map[string]any{"agent_install": "/opt/agent"}, 0o644) },
		"an empty key":      func(tr *tree) { tr.writeInputs(map[string]any{"render_gate_dir": ""}, 0o600) },
		"a null key":        func(tr *tree) { tr.writeInputs(map[string]any{"render_gate_dir": nil}, 0o644) },
		"no inputs folder":  func(tr *tree) { os.RemoveAll(tr.abs(tr.lay.SandboxInputs)) },
		"another lead's file": func(tr *tree) {
			tr.write(path.Join(tr.lay.SandboxInputs, "q", "lead.json"), `{"inputs":{"sources":{"render_gate_dir":"`+tr.lay.RenderSocketDir+`"}}}`, 0o644)
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			rg := newRig(t)
			set(rg.tree)
			l := rg.startLead(1, 'a')
			rg.mustOK(rg.startWorkload(l.line))
			w := rg.lastSpec()
			if w.Unit != l.workload || w.SupplementaryGroups != nil || strings.Contains(managedNames(w), "SupplementaryGroups") {
				t.Errorf("the workload %s has groups %v (%s)", w.Unit, w.SupplementaryGroups, managedNames(w))
			}
		})
	}
}

// A file that names another folder, a file root's rules refuse, and a group
// file that does not give one good gid refuse the workload's start with
// trust-root: nothing is sent and nothing is written. The same launch starts
// once root's files are right.
func TestRenderGateGroupRefused(t *testing.T) {
	gate := func(tr *tree) map[string]any { return map[string]any{"render_gate_dir": tr.lay.RenderSocketDir} }
	good := func(tr *tree) { tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID))) }
	cases := map[string]func(tr *tree){
		"another folder": func(tr *tree) {
			good(tr)
			tr.writeInputs(map[string]any{"render_gate_dir": "/run/other-render"}, 0o644)
		},
		"a folder below it": func(tr *tree) {
			good(tr)
			tr.writeInputs(map[string]any{"render_gate_dir": tr.lay.RenderSocketDir + "/x"}, 0o644)
		},
		"the folder with a slash": func(tr *tree) {
			good(tr)
			tr.writeInputs(map[string]any{"render_gate_dir": tr.lay.RenderSocketDir + "/"}, 0o644)
		},
		"the folder below the root": func(tr *tree) {
			good(tr)
			tr.writeInputs(map[string]any{"render_gate_dir": tr.abs(tr.lay.RenderSocketDir)}, 0o644)
		},
		"a key that is not a string": func(tr *tree) {
			good(tr)
			tr.writeInputs(map[string]any{"render_gate_dir": 1}, 0o644)
		},
		"sources that are not an object": func(tr *tree) {
			good(tr)
			tr.write(tr.inputsRel(), `{"inputs":{"sources":"`+tr.lay.RenderSocketDir+`"}}`, 0o644)
		},
		"not JSON": func(tr *tree) {
			good(tr)
			tr.write(tr.inputsRel(), "render_gate_dir="+tr.lay.RenderSocketDir+"\n", 0o644)
		},
		"no inputs member": func(tr *tree) {
			good(tr)
			tr.write(tr.inputsRel(), `{"sources":{"render_gate_dir":"`+tr.lay.RenderSocketDir+`"}}`, 0o644)
		},
		"a group-writable inputs file": func(tr *tree) { good(tr); tr.writeInputs(gate(tr), 0o664) },
		"a group-writable inputs folder": func(tr *tree) {
			good(tr)
			tr.writeInputs(gate(tr), 0o644)
			os.Chmod(tr.abs(path.Join(tr.lay.SandboxInputs, tProject)), 0o775)
		},
		"a symbolic link": func(tr *tree) {
			good(tr)
			tr.write(path.Join(tr.lay.SandboxInputs, tProject, "real.json"), `{"inputs":{"sources":{"render_gate_dir":"`+tr.lay.RenderSocketDir+`"}}}`, 0o644)
			if err := os.Symlink("real.json", tr.abs(tr.inputsRel())); err != nil {
				tr.t.Fatal(err)
			}
		},
		"no group file": func(tr *tree) { tr.writeInputs(gate(tr), 0o644) },
		"a group-writable group file": func(tr *tree) {
			good(tr)
			tr.writeInputs(gate(tr), 0o644)
			os.Chmod(tr.abs("/etc/group"), 0o664)
		},
		"no gate group line": func(tr *tree) { tr.writeGroups("root:x:0:", "users:x:100:"); tr.writeInputs(gate(tr), 0o644) },
		"the gate group twice": func(tr *tree) {
			tr.writeGroups(tr.gateLine("991"), tr.gateLine("992"))
			tr.writeInputs(gate(tr), 0o644)
		},
		"a short line":       func(tr *tree) { tr.writeGroups(tr.lay.RenderGateGroup + ":x:991"); tr.writeInputs(gate(tr), 0o644) },
		"a long line":        func(tr *tree) { tr.writeGroups(tr.gateLine("991") + ":"); tr.writeInputs(gate(tr), 0o644) },
		"root's gid":         func(tr *tree) { tr.writeGroups(tr.gateLine("0")); tr.writeInputs(gate(tr), 0o644) },
		"the overflow gid":   func(tr *tree) { tr.writeGroups(tr.gateLine("65534")); tr.writeInputs(gate(tr), 0o644) },
		"a dynamic gid":      func(tr *tree) { tr.writeGroups(tr.gateLine("61184")); tr.writeInputs(gate(tr), 0o644) },
		"a gid with a zero":  func(tr *tree) { tr.writeGroups(tr.gateLine("0991")); tr.writeInputs(gate(tr), 0o644) },
		"a gid that is text": func(tr *tree) { tr.writeGroups(tr.gateLine("gate")); tr.writeInputs(gate(tr), 0o644) },
		"the workload's gid": func(tr *tree) { tr.writeGroups(tr.gateLine(fmt.Sprint(tWorkloadUID))); tr.writeInputs(gate(tr), 0o644) },
		"the holder's gid":   func(tr *tree) { tr.writeGroups(tr.gateLine(fmt.Sprint(tHolderUID))); tr.writeInputs(gate(tr), 0o644) },
		"the daemon's gid":   func(tr *tree) { tr.writeGroups(tr.gateLine(fmt.Sprint(tDaemonGID))); tr.writeInputs(gate(tr), 0o644) },
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			set(rg.tree)
			before := rg.snap()
			ok, ref := rg.startWorkload(l.line)
			rg.mustRefuse(ok, ref, brokerwire.CodeTrustRoot)
			if want := refusedWhy(name); !strings.Contains(ref.Detail, want) {
				t.Errorf("detail %q, want %q", ref.Detail, want)
			}
			if strings.Contains(ref.Detail, rg.tree.root) {
				t.Errorf("the detail names the root: %s", ref.Detail)
			}
			if got := rg.snap(); got != before {
				t.Errorf("starts and records %+v, were %+v", got, before)
			}
			// Root's files made right, the same launch's workload starts with the
			// group.
			tr := rg.tree
			os.Remove(tr.abs(tr.inputsRel()))
			tr.dir(path.Join(tr.lay.SandboxInputs, tProject), 0o755)
			tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID)))
			tr.writeInputs(gate(tr), 0o644)
			rg.mustOK(rg.startWorkload(l.line))
			if w := rg.lastSpec(); w.Unit != l.workload || !reflect.DeepEqual(w.SupplementaryGroups, []uint32{tGateGID}) {
				t.Errorf("after the repair: %s %v", w.Unit, w.SupplementaryGroups)
			}
		})
	}
}

// refusedWhy is the rule a case of TestRenderGateGroupRefused is refused for.
func refusedWhy(name string) string {
	switch name {
	case "another folder", "a folder below it", "the folder with a slash", "the folder below the root":
		return "lead.json: names a render gate folder that is not the layout's"
	case "a key that is not a string", "sources that are not an object", "not JSON", "no inputs member":
		return "lead.json: is not a managed inputs file whose sources.render_gate_dir is a string"
	case "a group-writable inputs file":
		return "lead.json: is group- or other-writable"
	case "a group-writable inputs folder":
		return "/p: is group- or other-writable"
	case "a symbolic link":
		return "lead.json: is a symbolic link"
	case "no group file":
		return "etc/group: does not exist"
	case "a group-writable group file":
		return "etc/group: is group- or other-writable"
	case "no gate group line":
		return "etc/group: does not name the render gate group"
	case "the gate group twice":
		return "etc/group: names the render gate group twice"
	case "a short line", "a long line":
		return "etc/group: the render gate group's line is not NAME:PASSWORD:GID:MEMBERS"
	case "root's gid", "the overflow gid", "a dynamic gid", "a gid with a zero", "a gid that is text":
		return "etc/group: the render gate group's gid is not a canonical id"
	case "the workload's gid":
		return "etc/group: the render gate group's gid is the gid of the workload of p"
	case "the holder's gid":
		return "etc/group: the render gate group's gid is the gid of the holder of p"
	case "the daemon's gid":
		return "etc/group: the render gate group's gid is the gid of the daemon of " + tInst16
	}
	return "(a case without a rule)"
}

// buildSpec gives the group to a workload only, and never to a holder;
// without a gid no spec has one.
func TestBuildSpecGateGroup(t *testing.T) {
	tr := newTree(t)
	trust, err := loadTrust(tr.root, tr.lay)
	if err != nil {
		t.Fatal(err)
	}
	inst, proj := trust.instances[tInst16], trust.projects[tProject]
	lead := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: "p/lead", Launch: unitid.Launch{Epoch: 1, Intent: hexOf('a', 32)}}
	coord := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: "p/coord/f", Launch: unitid.Launch{Epoch: 1, Intent: hexOf('c', 32)},
		Parent: &unitid.Launch{Epoch: 1, Intent: hexOf('a', 32)}}
	build := func(tp unitid.Tuple, p unitid.Purpose, gid uint32) (leadunit.Spec, error) {
		n, err := tp.UnitName(p)
		if err != nil {
			t.Fatal(err)
		}
		return buildSpec(specInput{Tuple: tp, Purpose: p, Inst: inst, Proj: proj, Layout: tr.lay, Root: tr.root, GoFile: tr.goFile(n), GateGID: gid})
	}
	for _, tp := range []unitid.Tuple{lead, coord} {
		if _, err := build(tp, unitid.Holder, tGateGID); err == nil {
			t.Errorf("%s: a holder's spec with the gate group", tp.Role)
		}
		for _, p := range []unitid.Purpose{unitid.Holder, unitid.Workload} {
			s, err := build(tp, p, 0)
			if err != nil || s.SupplementaryGroups != nil {
				t.Errorf("%s %s without a gid: %v %v", tp.Role, p, s.SupplementaryGroups, err)
			}
		}
		w, err := build(tp, unitid.Workload, tGateGID)
		if err != nil || !reflect.DeepEqual(w.SupplementaryGroups, []uint32{tGateGID}) {
			t.Errorf("%s workload: %v %v", tp.Role, w.SupplementaryGroups, err)
		}
		without, _ := build(tp, unitid.Workload, 0)
		w.SupplementaryGroups = nil
		if !reflect.DeepEqual(w, without) {
			t.Errorf("%s: the gid changed more than the group", tp.Role)
		}
	}
}

// groupGID reads exactly one line of the name.
func TestGroupGID(t *testing.T) {
	gid, err := groupGID([]byte("root:x:0:\nataniq-render-gate:x:991:\nother:x:992:a,b\n"), "ataniq-render-gate")
	if err != nil || gid != 991 {
		t.Fatalf("%d %v", gid, err)
	}
	if gid, err := groupGID([]byte("g:x:993:someone"), "g"); err != nil || gid != 993 {
		t.Fatalf("no final newline, a member: %d %v", gid, err)
	}
	for _, text := range []string{"", "\n", "gate:x:991:\n", "g:x:991:\ng:x:991:\n", "g:x::\n", "g\n", "g:x:991\n", "g:x:991::\n",
		"g:x:-1:\n", "g:x:4294967296:\n", "g:x: 991:\n"} {
		if gid, err := groupGID([]byte(text), "g"); err == nil {
			t.Errorf("%q gives %d", text, gid)
		}
	}
}
