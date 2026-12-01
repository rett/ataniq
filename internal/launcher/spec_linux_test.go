package launcher

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// holderGolden writes out the spec of a holder of the fixture project, as root's
// files determine it.
func holderGolden(tr *tree, holder, parent string, epoch uint64, intent byte) leadunit.Spec {
	stem := strings.TrimSuffix(holder, "-holder.service")
	lf := filepath.Join(tr.root, "run/ataniq", tInst16, "holder", stem)
	return leadunit.Spec{
		Unit: holder, Epoch: epoch, Intent: hexOf(intent, 32),
		Argv:    []string{filepath.Join(tr.root, "usr/lib/ataniq/ataniq-holder"), "--managed", "--launch-dir", lf},
		WorkDir: lf, Env: []string{"LANG=C", "PATH=/usr/bin:/bin"}, Parent: parent,
		Limits: &leadunit.Limits{MemoryMax: 1073741824, SwapMax: 0, TasksMax: 512},
		User:   "ataniq-h01", Group: "ataniq-h01", Slice: "ataniq-" + tInst16 + ".slice",
		GoFile: filepath.Join(tr.root, "run/ataniq-launcher/go", holder),
	}
}

// workloadGolden is the spec of the workload of the launch whose holder is
// holder.
func workloadGolden(tr *tree, holder, workload string, epoch uint64, intent byte) leadunit.Spec {
	stem := strings.TrimSuffix(holder, "-holder.service")
	return leadunit.Spec{
		Unit: workload, Epoch: epoch, Intent: hexOf(intent, 32),
		Argv:    []string{filepath.Join(tr.root, "usr/lib/ataniq/ataniq-probe"), "--managed-start", "--hook-dir", filepath.Join(tr.root, "run/ataniq", tInst16, "hook", stem)},
		WorkDir: filepath.Join(tr.root, "work/p"), Env: []string{"LANG=C", "PATH=/usr/bin:/bin"}, Parent: holder,
		Limits: &leadunit.Limits{MemoryMax: 1073741824, SwapMax: 0, TasksMax: 512},
		User:   "ataniq-w01", Group: "ataniq-w01", Slice: "ataniq-" + tInst16 + ".slice",
		GoFile: filepath.Join(tr.root, "run/ataniq-launcher/go", workload),
	}
}

func TestBuildSpec(t *testing.T) {
	tr := newTree(t)
	trust, err := loadTrust(tr.root, tr.lay)
	if err != nil {
		t.Fatal(err)
	}
	inst, proj := trust.instances[tInst16], trust.projects[tProject]
	lead := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: "p/lead", Launch: unitid.Launch{Epoch: 1, Intent: hexOf('a', 32)}}
	coord := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: "p/coord/f", Launch: unitid.Launch{Epoch: 1, Intent: hexOf('c', 32)},
		Parent: &unitid.Launch{Epoch: 1, Intent: hexOf('a', 32)}}
	name := func(tp unitid.Tuple, p unitid.Purpose) string {
		n, err := tp.UnitName(p)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	build := func(tp unitid.Tuple, p unitid.Purpose) leadunit.Spec {
		t.Helper()
		s, err := buildSpec(specInput{Tuple: tp, Purpose: p, Inst: inst, Proj: proj, Layout: tr.lay, Root: tr.root,
			GoFile: filepath.Join(tr.root, "run/ataniq-launcher/go", name(tp, p))})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	sameSpec := func(what string, got, want leadunit.Spec) {
		t.Helper()
		got.Bound = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %+v\n want %+v", what, got, want)
		}
	}
	sameSpec("lead holder", build(lead, unitid.Holder), holderGolden(tr, name(lead, unitid.Holder), "", 1, 'a'))
	sameSpec("coordinator holder", build(coord, unitid.Holder), holderGolden(tr, name(coord, unitid.Holder), name(lead, unitid.Holder), 1, 'c'))
	sameSpec("workload", build(lead, unitid.Workload), workloadGolden(tr, name(lead, unitid.Holder), name(lead, unitid.Workload), 1, 'a'))

	// A spec without descriptors is valid for the comparison with an inspection;
	// one with them is valid for a start.
	pipe, _, _ := os.Pipe()
	h := build(lead, unitid.Holder)
	h.Stdio = &leadunit.Stdio{Input: pipe}
	if err := h.Validate(); err != nil {
		t.Errorf("the holder's spec does not validate: %v", err)
	}
	w := build(coord, unitid.Workload)
	w.Stdio = &leadunit.Stdio{Input: pipe, Output: pipe, Error: pipe}
	if err := w.Validate(); err != nil {
		t.Errorf("the workload's spec does not validate: %v", err)
	}
	if got := leadunit.ManagedProperties(h); len(got) != 4 {
		t.Errorf("managed properties %v", got)
	}
	// The environment is a copy: a caller that changes it changes no other spec.
	h.Env[0] = "LANG=x"
	if again := build(lead, unitid.Holder); again.Env[0] != "LANG=C" {
		t.Error("the environment is shared")
	}
	if _, err := buildSpec(specInput{Tuple: lead, Purpose: "other", Inst: inst, Proj: proj, Layout: tr.lay, Root: tr.root}); err == nil {
		t.Error("a purpose that is neither holder nor workload")
	}
}

func init() {
	// The State the system manager returns carries the system fields of its
	// inspection (systemdmgr copies them in; see its TestWithSystemFields), and
	// leadunit.MatchBound judges the launcher's spec against them.
	addCase("policy", "SystemStateMatchesSpec", func(t *testing.T) {
		tr := newTree(t)
		trust, _ := loadTrust(tr.root, tr.lay)
		inst, proj := trust.instances[tInst16], trust.projects[tProject]
		tp := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: "p/lead", Launch: unitid.Launch{Epoch: 1, Intent: hexOf('a', 32)}}
		spec, err := buildSpec(specInput{Tuple: tp, Purpose: unitid.Holder, Inst: inst, Proj: proj, Layout: tr.lay, Root: tr.root, GoFile: "/x/y/" + mustName(t, tp)})
		if err != nil {
			t.Fatal(err)
		}
		// What the system manager answered for a matching unit.
		st := leadunit.State{Unit: spec.Unit, Loaded: true, Active: leadunit.ActiveActive, InvocationID: invA, ControlGroup: "/ataniq-x.slice/" + spec.Unit, ControlGroupID: "1:2:0", MainPID: 7, BootID: bootA,
			Names: []string{spec.Unit}, Transient: true, FragmentPath: leadunit.TransientFragmentPath(spec.Unit), Slice: spec.Slice, User: spec.User}
		if err := leadunit.MatchBound(spec, st, nil); err != nil {
			t.Fatalf("a state of a matching answer: %v", err)
		}
		// One change each, and the state no longer matches.
		for what, change := range map[string]func(st *leadunit.State){
			"alias":         func(st *leadunit.State) { st.Names = append(st.Names, "ataniq-alias.service") },
			"no names":      func(st *leadunit.State) { st.Names = nil },
			"not transient": func(st *leadunit.State) { st.Transient = false },
			"fragment":      func(st *leadunit.State) { st.FragmentPath = "/etc/systemd/system/x.service" },
			"source":        func(st *leadunit.State) { st.SourcePath = "/etc/x" },
			"drop-in":       func(st *leadunit.State) { st.DropInPaths = []string{"/etc/systemd/system/x.service.d/a.conf"} },
			"slice":         func(st *leadunit.State) { st.Slice = "other.slice" },
			"user":          func(st *leadunit.State) { st.User = "root" },
		} {
			g := st
			g.Names = append([]string(nil), st.Names...)
			change(&g)
			if err := leadunit.MatchBound(spec, g, nil); err == nil {
				t.Errorf("%s: the state still matches", what)
			}
		}
	})
}

func mustName(t testing.TB, tp unitid.Tuple) string {
	t.Helper()
	n, err := tp.UnitName(unitid.Holder)
	if err != nil {
		t.Fatal(err)
	}
	return n
}
