package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff/definition"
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
	tr.write(tr.inputsRel(), string(tr.inputsBytes(sources)), mode)
}

// inputsBytes is the content writeInputs writes for sources.
func (tr *tree) inputsBytes(sources map[string]any) []byte {
	tr.t.Helper()
	inner := map[string]any{"project": tProject, "layout_role": "lead"}
	if sources != nil {
		inner["sources"] = sources
	}
	b, err := json.Marshal(map[string]any{"version": 1, "project": tProject, "layout_role": "lead", "inputs": inner})
	if err != nil {
		tr.t.Fatal(err)
	}
	return append(b, '\n')
}

// inputsNow is the content of root's inputs file of the lead, nil when there
// is none (a link is followed: the bytes a holder would have read).
func (tr *tree) inputsNow() []byte {
	tr.t.Helper()
	b, err := os.ReadFile(tr.abs(tr.inputsRel()))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		tr.t.Fatal(err)
	}
	return b
}

// pinnedDefinition is the approved definition envelope whose digest is the
// SHA-256 of inputs, and the SHA-256 of its card: what a seat decision for a
// holder that judged exactly those bytes carries.
func pinnedDefinition(t testing.TB, inputs []byte) (approval []byte, cardSHA256 string) {
	t.Helper()
	sum := sha256.Sum256(inputs)
	digest := hex.EncodeToString(sum[:])
	card := `{"kind":"start","schema":"ataniq.control-card/1","start":{"definition":{"sha256":"` + digest + `"}}}`
	approval, err := definition.Encode(digest, card)
	if err != nil {
		t.Fatal(err)
	}
	cs := sha256.Sum256([]byte(card))
	return approval, hex.EncodeToString(cs[:])
}

// pinnedRecord is the lead's record of the epoch and intent whose seat
// decision approves the inputs, with mutate applied after.
func (rg *rig) pinnedRecord(epoch uint64, intent byte, inputs []byte, mutate func(*launchrec.Record)) (string, launchrec.Record, []byte) {
	rg.t.Helper()
	approval, card := pinnedDefinition(rg.t, inputs)
	line, rec := testRecord(rg.t, recOpts{epoch: epoch, intent: intent, act: rg.actSpec, mutate: func(r *launchrec.Record) {
		r.Decision.CardSHA256 = card
		if mutate != nil {
			mutate(r)
		}
	}})
	return line, rec, approval
}

// startLeadPinned is startLead for a holder that judged exactly inputs: the
// line's seat decision and the start-holder's definition pin their SHA-256,
// as the holder's start.inputs_sha256.
func (rg *rig) startLeadPinned(epoch uint64, intent byte, inputs []byte) started {
	rg.t.Helper()
	line, rec, approval := rg.pinnedRecord(epoch, intent, inputs, nil)
	ok, ref := rg.call(brokerwire.KindStartHolder, &brokerwire.StartHolderRequest{Seq: rg.next(), Line: line, HolderSecret: rigSecret, Definition: approval})
	ok = rg.mustOK(ok, ref)
	w, err := rec.WorkloadName()
	if err != nil {
		rg.t.Fatal(err)
	}
	return started{line: line, rec: rec, holder: rec.Unit.Name, workload: w, state: ok.State}
}

// startLeadAsJudged starts the lead with the holder's pin of root's inputs
// file as it is now; without a file it is startLead, whose definition pins no
// file of the tree.
func (rg *rig) startLeadAsJudged(epoch uint64, intent byte) started {
	rg.t.Helper()
	if b := rg.tree.inputsNow(); b != nil {
		return rg.startLeadPinned(epoch, intent, b)
	}
	return rg.startLead(epoch, intent)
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

	l := rg.startLeadAsJudged(1, 'a')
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
	want := workloadGolden(tr, l.holder, l.workload, 1, 'a')
	want.Network = networkGolden()
	if !reflect.DeepEqual(got, want) {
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
			l := rg.startLeadAsJudged(1, 'a')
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
// once root's files are right: the holder judged the right inputs file, so
// only that file, restored byte for byte, starts it.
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
			l := rg.startLeadPinned(1, 'a', rg.tree.inputsBytes(gate(rg.tree)))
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

// refusedGate asserts a trust-root refusal of the workload's start of l whose
// detail holds want and never the root, and that nothing was sent or written.
func (rg *rig) refusedGate(line, want string) {
	rg.t.Helper()
	before := rg.snap()
	ok, ref := rg.startWorkload(line)
	rg.mustRefuse(ok, ref, brokerwire.CodeTrustRoot)
	if !strings.Contains(ref.Detail, want) {
		rg.t.Errorf("detail %q, want %q", ref.Detail, want)
	}
	if strings.Contains(ref.Detail, rg.tree.root) {
		rg.t.Errorf("the detail names the root: %s", ref.Detail)
	}
	rg.unchanged(before)
}

// Root's inputs file edited between the holder's start and the workload's
// refuses the workload's start with trust-root, whichever way the edit goes:
// the holder judged and pinned other bytes, so the gate decision would not be
// the bind's. Nothing is sent or written. The judged file restored byte for
// byte starts the same launch with the judged decision.
func TestRenderGateEditedInputsRefused(t *testing.T) {
	gate := func(tr *tree) []byte {
		return tr.inputsBytes(map[string]any{"render_gate_dir": tr.lay.RenderSocketDir})
	}
	noGate := func(tr *tree) []byte { return tr.inputsBytes(map[string]any{"agent_install": "/opt/agent"}) }
	cases := []struct {
		name           string
		judged, edited func(tr *tree) []byte
		groups         []uint32
	}{
		{"the gate named after the holder's start", noGate, gate, nil},
		{"the gate dropped after the holder's start", gate, noGate, []uint32{tGateGID}},
		{"the sources removed after the holder's start", gate, func(tr *tree) []byte { return tr.inputsBytes(nil) }, []uint32{tGateGID}},
		{"a member added beside the gate", gate, func(tr *tree) []byte {
			return tr.inputsBytes(map[string]any{"agent_install": "/opt/agent", "render_gate_dir": tr.lay.RenderSocketDir})
		}, []uint32{tGateGID}},
		{"one byte added to the gate file", gate, func(tr *tree) []byte { return append(gate(tr), ' ') }, []uint32{tGateGID}},
		{"one byte added to a file without the gate", noGate, func(tr *tree) []byte { return append(noGate(tr), '\n') }, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rg := newRig(t)
			tr := rg.tree
			tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID)))
			tr.write(tr.inputsRel(), string(c.judged(tr)), 0o644)
			l := rg.startLeadAsJudged(1, 'a')
			tr.write(tr.inputsRel(), string(c.edited(tr)), 0o644)
			rg.refusedGate(l.line, "lead.json: is not the file the holder judged")
			tr.write(tr.inputsRel(), string(c.judged(tr)), 0o644)
			rg.mustOK(rg.startWorkload(l.line))
			if w := rg.lastSpec(); w.Unit != l.workload || !reflect.DeepEqual(w.SupplementaryGroups, c.groups) {
				t.Errorf("after the restore: %s %v, want %v", w.Unit, w.SupplementaryGroups, c.groups)
			}
		})
	}
}

// Unchanged inputs give the decision the file gives, with or without the gate,
// and the pin is the one read: the same start of a holder that judged other
// bytes is refused.
func TestRenderGatePinnedInputsUnchanged(t *testing.T) {
	for _, withGate := range []bool{false, true} {
		t.Run(fmt.Sprint("gate ", withGate), func(t *testing.T) {
			rg := newRig(t)
			tr := rg.tree
			tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID)))
			sources := map[string]any{"agent_install": "/opt/agent"}
			var want []uint32
			if withGate {
				sources["render_gate_dir"] = tr.lay.RenderSocketDir
				want = []uint32{tGateGID}
			}
			tr.writeInputs(sources, 0o644)
			other := rg.startLeadPinned(1, 'a', append(tr.inputsNow(), ' '))
			rg.refusedGate(other.line, "lead.json: is not the file the holder judged")
			rg.closeLead(other)
			l := rg.startLeadPinned(2, 'b', tr.inputsNow())
			rg.mustOK(rg.startWorkload(l.line))
			if w := rg.lastSpec(); w.Unit != l.workload || !reflect.DeepEqual(w.SupplementaryGroups, want) {
				t.Errorf("the workload %s has groups %v, want %v", w.Unit, w.SupplementaryGroups, want)
			}
		})
	}
}

// Without a pin the launcher can trust, an inputs file decides nothing: a
// definition the record's seat decision does not approve, a definition file
// that is gone or loose, a request line other than the holder's, and a record
// without a seat decision each refuse the workload's start with trust-root,
// with nothing sent or written.
func TestRenderGatePinRefused(t *testing.T) {
	good := func(tr *tree) {
		tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID)))
		tr.writeInputs(map[string]any{"render_gate_dir": tr.lay.RenderSocketDir}, 0o644)
	}
	defPath := func(rg *rig, l started) string {
		launch, _ := rg.folders(l.rec)
		return path.Join(launch, definition.FileName)
	}
	t.Run("a definition the decision does not approve", func(t *testing.T) {
		rg := newRig(t)
		good(rg.tree)
		l := rg.startLead(1, 'a')
		rg.refusedGate(l.line, "start.definition: does not verify against the seat decision of the launch record")
	})
	t.Run("a definition of other inputs", func(t *testing.T) {
		rg := newRig(t)
		good(rg.tree)
		l := rg.startLeadPinned(1, 'a', []byte("{}\n"))
		rg.refusedGate(l.line, "lead.json: is not the file the holder judged")
	})
	t.Run("no definition file", func(t *testing.T) {
		rg := newRig(t)
		good(rg.tree)
		l := rg.startLeadAsJudged(1, 'a')
		if err := os.Remove(defPath(rg, l)); err != nil {
			t.Fatal(err)
		}
		rg.refusedGate(l.line, "start.definition: does not exist")
	})
	t.Run("a group-writable definition file", func(t *testing.T) {
		rg := newRig(t)
		good(rg.tree)
		l := rg.startLeadAsJudged(1, 'a')
		if err := os.Chmod(defPath(rg, l), 0o460); err != nil {
			t.Fatal(err)
		}
		rg.refusedGate(l.line, "start.definition: is group- or other-writable")
	})
	t.Run("another line of the launch", func(t *testing.T) {
		rg := newRig(t)
		good(rg.tree)
		l := rg.startLeadAsJudged(1, 'a')
		other, rec, _ := rg.pinnedRecord(1, 'a', rg.tree.inputsNow(), func(r *launchrec.Record) { r.RequestDigest = hexOf('d', 64) })
		if other == l.line || rec.Unit != l.rec.Unit {
			t.Fatal("the other line is not another line of the same launch")
		}
		rg.refusedGate(other, "the request's launch record is not the line the holder was started with")
		rg.mustOK(rg.startWorkload(l.line))
	})
	t.Run("a record without a seat decision", func(t *testing.T) {
		rg := newRig(t)
		tr := rg.tree
		rg.startLead(1, 'a')
		cl, crec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true, act: rg.actSpec})
		rg.mustOK(rg.startHolder(cl))
		tr.writeGroups(tr.gateLine(fmt.Sprint(tGateGID)))
		tr.write(path.Join(tr.lay.SandboxInputs, crec.Role+".json"), string(tr.inputsBytes(map[string]any{"render_gate_dir": tr.lay.RenderSocketDir})), 0o644)
		rg.refusedGate(cl, "the launch record has no seat decision, so no inputs digest is pinned")
	})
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
