package launcher

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/managedprovision"
)

// below reports whether p is a path element by element below dir.
func below(p, dir string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator))
}

func init() {
	addCase("policy", "PropertiesFromPolicyOnly", func(t *testing.T) {
		rg := newRig(t)
		lead := rg.startLead(1, 'a')
		cl, crec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true})
		ok, ref := rg.startHolder(cl)
		rg.mustOK(ok, ref)
		wl, wref := rg.startWorkload(lead.line)
		rg.mustOK(wl, wref)

		specs := rg.fake.StartedSpecs()
		if len(specs) != 3 {
			t.Fatalf("%d specs", len(specs))
		}
		check := func(name string, got, want leadunit.Spec) {
			t.Helper()
			got.Stdio, got.Bound = nil, nil
			want.Stdio, want.Bound = nil, nil
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s:\n got  %+v\n want %+v", name, got, want)
			}
		}
		leadGolden := holderGolden(rg.tree, lead.holder, "", 1, 'a')
		check("lead holder", specs[0], leadGolden)
		coordHolder := crec.Unit.Name
		check("coordinator holder", specs[1], holderGolden(rg.tree, coordHolder, lead.holder, 1, 'c'))
		check("workload", specs[2], workloadGolden(rg.tree, lead.holder, lead.workload, 1, 'a'))
		for i, s := range specs {
			if s.Bound == nil || len(s.Hardening) != 0 {
				t.Errorf("spec %d: bound %v hardening %v", i, s.Bound, s.Hardening)
			}
			props := leadunit.ManagedProperties(s)
			var names, values []string
			for _, p := range props {
				names = append(names, p.Name)
				values = append(values, p.Value)
			}
			if strings.Join(names, ",") != "User,Group,Slice,ConditionPathExists" || values[3] != s.GoFile ||
				values[0] != s.User || values[1] != s.Group || values[2] != s.Slice {
				t.Errorf("spec %d: managed properties %v", i, props)
			}
		}
		// The descriptors per purpose.
		for i, want := range []struct{ in, out, errf bool }{{true, false, false}, {true, false, false}, {true, true, true}} {
			s := specs[i].Stdio
			if s == nil || (s.Input != nil) != want.in || (s.Output != nil) != want.out || (s.Error != nil) != want.errf {
				t.Errorf("spec %d stdio %+v", i, s)
			}
		}
		if s := specs[2].Stdio; s.Input == nil || s.Input != s.Output || s.Input != s.Error {
			t.Error("the workload's three descriptors are not one slave")
		}

		// A changed projects file changes the spec; nothing else does.
		rg.tree.writeProjects(strings.Replace(rg.tree.projectsText(), "memory=1073741824", "memory=2147483648", 1))
		l2 := rg.startLeadAfter(lead, 2, 'd')
		if got := rg.fake.StartedSpecs(); got[len(got)-1].Limits.MemoryMax != 2147483648 || got[len(got)-1].Unit != l2.holder {
			t.Errorf("the changed limit did not reach the spec: %+v", got[len(got)-1].Limits)
		}
	})

	addCase("policy", "WorkloadCommandLineNamesRootsInputs", func(t *testing.T) {
		rg := newRig(t)
		lay := rg.tree.lay
		if _, err := os.Lstat(rg.tree.abs(lay.SandboxInputs)); !os.IsNotExist(err) {
			t.Fatalf("the tree has a sandbox inputs folder: %v", err)
		}
		l := rg.startLead(1, 'a')
		ok, ref := rg.startWorkload(l.line)
		rg.mustOK(ok, ref)
		specs := rg.fake.StartedSpecs()
		if len(specs) != 2 {
			t.Fatalf("%d specs", len(specs))
		}
		h, w := specs[0], specs[1]
		launch, hook := rg.folders(l.rec)

		want := filepath.Join(rg.tree.root, lay.SandboxInputs, "p", "lead.json")
		n := len(w.Argv)
		count := 0
		for _, a := range w.Argv {
			if a == managedprovision.InputsFlag {
				count++
			}
		}
		if count != 1 || n < 2 || w.Argv[n-2] != managedprovision.InputsFlag || w.Argv[n-1] != want {
			t.Fatalf("the workload's argv %q", w.Argv)
		}
		role, err := leadrole.Lead("p")
		if err != nil {
			t.Fatal(err)
		}
		if p, err := managedprovision.PathFor(filepath.Join(rg.tree.root, lay.SandboxInputs), role); err != nil || p != want {
			t.Errorf("PathFor %q %v, want %q", p, err, want)
		}
		if !below(want, filepath.Join(rg.tree.root, lay.ConfigDir)) {
			t.Errorf("%s is not below the configuration folder", want)
		}
		for what, dir := range map[string]string{"the workspace": w.WorkDir, "the instance run folder": rg.tree.abs(lay.InstanceRun),
			"the hook folder": hook, "the launch folder": launch} {
			if below(want, dir) || want == dir {
				t.Errorf("the inputs path is below %s", what)
			}
		}
		if got := []string{h.Argv[0], h.Argv[1], h.Argv[2], h.Argv[3]}; len(h.Argv) != 4 ||
			!reflect.DeepEqual(got, []string{filepath.Join(rg.tree.root, lay.LibDir, lay.HolderExe), "--managed", "--launch-dir", launch}) {
			t.Errorf("the holder's argv %q", h.Argv)
		}
		for _, a := range h.Argv {
			if a == managedprovision.InputsFlag {
				t.Error("the holder's command line holds --inputs")
			}
		}
		var names []string
		for _, p := range leadunit.ManagedProperties(w) {
			names = append(names, p.Name)
		}
		if strings.Join(names, ",") != "User,Group,Slice,ConditionPathExists" {
			t.Errorf("managed properties %v", names)
		}

		// The match of an inspection reads no argument: a workload started by a
		// build without the flag is still the launch's, and stops as before.
		st := leadunit.State{Unit: w.Unit, Loaded: true, Active: leadunit.ActiveActive, InvocationID: invA, ControlGroup: "/ataniq-x.slice/" + w.Unit,
			ControlGroupID: "1:2:0", MainPID: 7, BootID: bootA, Names: []string{w.Unit}, Transient: true,
			FragmentPath: leadunit.TransientFragmentPath(w.Unit), Slice: w.Slice, User: w.User, Parent: w.Parent}
		older := w
		older.Argv = append([]string(nil), w.Argv[:n-2]...)
		for what, spec := range map[string]leadunit.Spec{"with --inputs": w, "without it": older} {
			if err := leadunit.MatchBound(spec, st, nil); err != nil {
				t.Errorf("%s: %v", what, err)
			}
		}
	})

	addCase("policy", "InputsPathIsNotFromTheRequest", func(t *testing.T) {
		rg := newRig(t)
		lay := rg.tree.lay
		want := filepath.Join(rg.tree.root, lay.SandboxInputs, "p", "lead.json")
		l := rg.startLead(1, 'a')
		extras := map[string]any{
			"inputs": "/x/inputs/q/lead.json", "--inputs": "/x/inputs/q/lead.json", "sandbox_inputs": "/x/inputs",
			"inputs_path": "/x/inputs/q/lead.json", "argv": []string{"--inputs", "/x/inputs/q/lead.json"}, "role": "q/lead",
			"workspace": "/x/work/q",
		}
		for name, v := range extras {
			body, err := frame.Marshal(map[string]any{"seq": "1", "line": l.line, name: v}, frame.MaxFrame)
			if err != nil {
				t.Fatal(err)
			}
			before := rg.snap()
			ok, ref, err := rg.rawCall(brokerwire.KindStartWorkload, body)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			rg.mustRefuse(ok, ref, brokerwire.CodeMalformed)
			if got := rg.snap(); got != before {
				t.Errorf("%s: starts and records %+v, were %+v", name, got, before)
			}
		}
		ok, ref := rg.startWorkload(l.line)
		rg.mustOK(ok, ref)
		inputsOf := func(s leadunit.Spec) string {
			t.Helper()
			n := len(s.Argv)
			if n < 2 || s.Argv[n-2] != managedprovision.InputsFlag {
				t.Fatalf("argv %q", s.Argv)
			}
			return s.Argv[n-1]
		}
		specs := rg.fake.StartedSpecs()
		first := specs[len(specs)-1]
		if got := inputsOf(first); got != want {
			t.Errorf("the inputs path %q, want %q", got, want)
		}

		// A second launch of the role: the same path, another hook folder.
		l2 := rg.startLeadAfter(l, 2, 'd')
		ok, ref = rg.startWorkload(l2.line)
		rg.mustOK(ok, ref)
		specs = rg.fake.StartedSpecs()
		second := specs[len(specs)-1]
		if second.Unit != l2.workload || inputsOf(second) != want || second.Argv[3] == first.Argv[3] {
			t.Errorf("the second launch's argv %q, the first's %q", second.Argv, first.Argv)
		}

		// Another workspace in the projects file moves the working directory
		// and not the path.
		rg.tree.writeProjects(strings.Replace(rg.tree.projectsText(), "workspace="+tWorkspace, "workspace=/work/q", 1))
		l3 := rg.startLeadAfter(l2, 3, 'e')
		ok, ref = rg.startWorkload(l3.line)
		rg.mustOK(ok, ref)
		specs = rg.fake.StartedSpecs()
		third := specs[len(specs)-1]
		if third.Unit != l3.workload || third.WorkDir == first.WorkDir || inputsOf(third) != want {
			t.Errorf("the third launch: workdir %q (was %q), argv %q", third.WorkDir, first.WorkDir, third.Argv)
		}
		for _, s := range specs {
			for _, a := range s.Argv {
				if strings.Contains(a, "/x/") || strings.Contains(a, "q/lead") {
					t.Errorf("a value of the request is in the argv %q", s.Argv)
				}
			}
		}
	})

	addCase("policy", "WorkloadOnlyForNewestLaunch", func(t *testing.T) {
		rg := newRig(t)
		l1 := rg.startLead(1, 'a')
		// A newer launch of the role is consumed (seeded: the first is open).
		rg.seed(func(c *consumedStore) {
			r := consumedFor(t, "p/lead", 2, hexOf('b', 32), nil, bootA)
			if err := c.appendRec(r, true); err != nil {
				t.Fatal(err)
			}
		})
		before := rg.snap()
		ok, ref := rg.startWorkload(l1.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeNotNewest)
		if got := rg.snap(); got != before {
			t.Errorf("%+v, was %+v", got, before)
		}
		// A launch that was never consumed.
		line, _ := testRecord(t, recOpts{epoch: 3, intent: 'c'})
		ok, ref = rg.startWorkload(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeNotConsumed)
	})

	addCase("policy", "WorkloadOnce", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		ok, ref := rg.startWorkload(l.line)
		w := rg.mustOK(ok, ref)
		if w.State == nil || w.State.Unit != l.workload || !w.State.Loaded {
			t.Fatalf("workload state %+v", w.State)
		}
		if rg.starts() != 2 {
			t.Fatalf("starts %d", rg.starts())
		}
		before := rg.snap()
		ok, ref = rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeWorkloadSent)
		if got := rg.snap(); got != before {
			t.Errorf("%+v, was %+v", got, before)
		}
		want := []string{"activation 1", "consumed", "send " + l.holder, "result " + l.holder + " ok", "observed " + l.holder,
			"send " + l.workload, "result " + l.workload + " ok", "observed " + l.workload}
		if got := rg.recordKinds(); strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("records %q", got)
		}
		// The slave was given up after the start.
		if len(rg.srv.slaves) != 0 {
			t.Error("a slave is still held")
		}
	})

	addCase("policy", "PtyLostRefused", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		rg.start() // a new Server over the same state: the slave is lost
		before := rg.snap()
		ok, ref := rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodePtyLost)
		if got := rg.snap(); got != before {
			t.Errorf("%+v, was %+v", got, before)
		}
		if rg.starts() != 1 {
			t.Errorf("starts %d", rg.starts())
		}
	})

	addCase("policy", "WorkloadGoFileOnlyAtStartWorkload", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		holder := rec.Unit.Name
		workload := mustWorkload(t, rec)
		goPath := func(n string) string { return filepath.Join(rg.tree.root, "run/ataniq-launcher/go", n) }
		type snapState struct{ holderGo, workloadGo, holderFake, workloadFake bool }
		state := func() snapState {
			_, h := os.Lstat(goPath(holder))
			_, w := os.Lstat(goPath(workload))
			return snapState{h == nil, w == nil, rg.fake.GoFilePresent(goPath(holder)), rg.fake.GoFilePresent(goPath(workload))}
		}
		var atStart []snapState
		rg.units.onStart = func(leadunit.Spec) { atStart = append(atStart, state()) }
		ok, ref := rg.startHolder(line)
		rg.mustOK(ok, ref)
		if got := state(); got != (snapState{}) {
			t.Errorf("after start-holder: %+v", got)
		}
		ok, ref = rg.startWorkload(line)
		rg.mustOK(ok, ref)
		if got := state(); got != (snapState{}) {
			t.Errorf("after start-workload: %+v", got)
		}
		want := []snapState{{holderGo: true, holderFake: true}, {workloadGo: true, workloadFake: true}}
		if !reflect.DeepEqual(atStart, want) {
			t.Errorf("go-files at the starts: %+v, want %+v", atStart, want)
		}
	})

	addCase("policy", "NoBoundStartWhileGoFileExists", func(t *testing.T) {
		// A go-file that was there before.
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		if err := os.WriteFile(filepath.Join(rg.tree.root, "run/ataniq-launcher/go", rec.Unit.Name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeGoFilePresent)
		if got := rg.snap(); got != before || rg.starts() != 0 {
			t.Errorf("%+v", got)
		}

		// A start whose reply was lost leaves the go-file: the workload is
		// not started.
		rg2 := newRig(t)
		line, rec = testRecord(t, recOpts{})
		rg2.fake.LoseNextStartReply(rec.Unit.Name)
		ok, ref = rg2.startHolder(line)
		rg2.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		if g := rg2.goFiles(); len(g) != 1 || g[0] != rec.Unit.Name {
			t.Fatalf("go-files %v", g)
		}
		ok, ref = rg2.startWorkload(line)
		rg2.mustRefuse(ok, ref, brokerwire.CodeHolderNotLive)
		if rg2.starts() != 1 {
			t.Errorf("starts %d", rg2.starts())
		}
	})
}
