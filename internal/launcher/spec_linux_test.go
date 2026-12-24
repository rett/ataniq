package launcher

import (
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadunit"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// holderGolden writes out the spec of a holder of the fixture project, as root's
// files determine it.
func holderGolden(tr *tree, holder, parent string, epoch uint64, intent byte) leadunit.Spec {
	stem := strings.TrimSuffix(holder, "-holder.service")
	g := profileNames()
	lf := filepath.Join(tr.root, g.instRun, tInst16, "holder", stem)
	return leadunit.Spec{
		Unit: holder, Epoch: epoch, Intent: hexOf(intent, 32),
		Argv:    []string{filepath.Join(tr.root, g.libDir, g.holderExe), "--managed", "--launch-dir", lf},
		WorkDir: lf, Env: []string{"LANG=C", "PATH=/usr/bin:/bin"}, Parent: parent,
		Limits: &leadunit.Limits{MemoryMax: 1073741824, SwapMax: 0, TasksMax: 512},
		User:   g.holderUser, Group: g.holderUser, Slice: g.slicePrefix + tInst16 + ".slice",
		GoFile: filepath.Join(tr.root, g.launcherRun, "go", holder),
	}
}

// workloadGolden is the spec of the workload of the launch whose holder is
// holder.
func workloadGolden(tr *tree, holder, workload string, epoch uint64, intent byte) leadunit.Spec {
	stem := strings.TrimSuffix(holder, "-holder.service")
	g := profileNames()
	return leadunit.Spec{
		Unit: workload, Epoch: epoch, Intent: hexOf(intent, 32),
		Argv: []string{filepath.Join(tr.root, g.libDir, "ataniq-probe"), "--managed-start", "--hook-dir", filepath.Join(tr.root, g.instRun, tInst16, "hook", stem),
			"--recordings", filepath.Join(tr.root, g.recordings),
			"--inputs", filepath.Join(tr.root, g.cfg, "sandbox-inputs/p/lead.json")},
		WorkDir: filepath.Join(tr.root, "work/p"), Env: []string{"LANG=C", "PATH=/usr/bin:/bin"}, Parent: holder,
		Limits: &leadunit.Limits{MemoryMax: 1073741824, SwapMax: 0, TasksMax: 512},
		User:   g.workloadUser, Group: g.workloadUser, Slice: g.slicePrefix + tInst16 + ".slice",
		GoFile: filepath.Join(tr.root, g.launcherRun, "go", workload),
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
			GoFile: tr.goFile(name(tp, p))})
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

	t.Run("InputsPath", func(t *testing.T) { testBuildSpecInputs(t, tr, inst, proj, lead, coord) })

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
	// A workload's spec without a network limit is for a comparison only.
	if err := w.Validate(); !errors.Is(err, leadunit.ErrInvalidSpec) {
		t.Errorf("the workload's spec without a network limit: %v", err)
	}
	w.Network = networkGolden()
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
	// The network limit goes into a workload's spec as a copy, and a holder's
	// never has one.
	for _, tp := range []unitid.Tuple{lead, coord} {
		n := networkGolden("203.0.113.7/32")
		in := specInput{Tuple: tp, Purpose: unitid.Workload, Inst: inst, Proj: proj, Layout: tr.lay, Root: tr.root,
			GoFile: tr.goFile(name(tp, unitid.Workload)), Network: n}
		s, err := buildSpec(in)
		if err != nil {
			t.Fatal(err)
		}
		n.Deny[0], n.Allow[0] = n.Deny[1], n.Deny[1]
		if !reflect.DeepEqual(s.Network, networkGolden("203.0.113.7/32")) {
			t.Errorf("the workload of %s has the limit %+v", tp.Role, s.Network)
		}
		in.Purpose, in.GoFile = unitid.Holder, tr.goFile(name(tp, unitid.Holder))
		if _, err := buildSpec(in); err == nil {
			t.Errorf("the holder of %s was given a network limit", tp.Role)
		}
	}
}

// launcherPolicy is the network policy of the launcher, whatever it names. The
// tests take every prefix from it: sandboxnet holds the values of each policy.
func launcherPolicy() sandboxnet.Policy {
	p, err := sandboxnet.LookupPolicy(networkPolicy)
	if err != nil {
		panic(err)
	}
	return p
}

// networkGolden is the network limit of a started workload: the denied IPv4 and
// then IPv6 prefixes of the launcher's policy, then the given prefixes of the
// host's own addresses, and the policy's allowed prefixes.
func networkGolden(host ...string) *leadunit.Network {
	p := launcherPolicy()
	n := &leadunit.Network{Deny: append(p.DenyIPv4(), p.DenyIPv6()...), Allow: p.Allow()}
	for _, h := range host {
		n.Deny = append(n.Deny, netip.MustParsePrefix(h))
	}
	return n
}

// addedPrefixes are the prefixes of the list, each a host's own address, that
// the launcher adds to the policy's: those that no denied prefix holds already.
// Under a policy that denies all of IPv4 there is none.
func addedPrefixes(list ...string) []string {
	p := launcherPolicy()
	var out []string
	for _, h := range list {
		a := netip.MustParsePrefix(h).Addr()
		if !slices.ContainsFunc(append(p.DenyIPv4(), p.DenyIPv6()...), func(d netip.Prefix) bool { return d.Contains(a) }) {
			out = append(out, h)
		}
	}
	return out
}

// testBuildSpecInputs checks the workload's last two arguments: the flag, and
// the path of root's inputs file, which only the layout and the verified role
// set.
func testBuildSpecInputs(t *testing.T, tr *tree, inst *instanceConf, proj *projectConf, lead, coord unitid.Tuple) {
	buildWith := func(lay hostlayout.Layout, tp unitid.Tuple, p unitid.Purpose) (leadunit.Spec, error) {
		n, err := tp.UnitName(p)
		if err != nil {
			t.Fatal(err)
		}
		return buildSpec(specInput{Tuple: tp, Purpose: p, Inst: inst, Proj: proj, Layout: lay, Root: tr.root,
			GoFile: tr.goFile(n)})
	}
	must := func(lay hostlayout.Layout, tp unitid.Tuple, p unitid.Purpose) leadunit.Spec {
		t.Helper()
		s, err := buildWith(lay, tp, p)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	holderName, err := lead.UnitName(unitid.Holder)
	if err != nil {
		t.Fatal(err)
	}
	stem := strings.TrimSuffix(holderName, "-holder.service")
	hook := filepath.Join(tr.root, tr.lay.InstanceRun, tInst16, "hook", stem)
	folder := filepath.Join(tr.root, tr.lay.SandboxInputs)
	w := must(tr.lay, lead, unitid.Workload)

	// The golden: the starter's whole flag set, one argument per line.
	raw, err := os.ReadFile(filepath.Join("testdata", "workload-argv.golden"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, "\r") || !strings.HasSuffix(text, "\n") || strings.Contains(text, "\n\n") {
		t.Fatalf("the golden is not LF-terminated lines without an empty line: %q", text)
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) != 8 {
		t.Fatalf("the golden has %d lines", len(lines))
	}
	for _, ph := range []string{"@PROBE@", "@HOOKDIR@", "@RECORDINGS@", "@SANDBOX_INPUTS@", "@ROLE@"} {
		if n := strings.Count(text, ph); n != 1 {
			t.Errorf("%s occurs %d times in the golden", ph, n)
		}
	}
	if lines[1] != "--managed-start" || lines[2] != "--hook-dir" || lines[4] != "--recordings" || lines[6] != managedprovision.InputsFlag {
		t.Errorf("the golden's flags %q", lines)
	}
	// The recordings folder is the layout's below the root, as every other
	// path of the vector.
	recordings := filepath.Join(tr.root, tr.lay.RecordingsDir)
	repl := strings.NewReplacer("@PROBE@", filepath.Join(tr.root, tr.lay.LibDir, tr.lay.ProbeExe), "@HOOKDIR@", hook,
		"@RECORDINGS@", recordings, "@SANDBOX_INPUTS@", folder, "@ROLE@", "p/lead")
	var want []string
	for _, l := range lines {
		want = append(want, repl.Replace(l))
	}
	if !reflect.DeepEqual(w.Argv, want) {
		t.Errorf("the workload's argv:\n got  %q\n want %q", w.Argv, want)
	}

	// The path is the provisioning kit's own for the lead.
	leadRole, err := leadrole.Lead("p")
	if err != nil {
		t.Fatal(err)
	}
	wantPath, err := managedprovision.PathFor(folder, leadRole)
	if err != nil {
		t.Fatal(err)
	}
	if got := w.Argv[len(w.Argv)-1]; got != wantPath || w.Argv[len(w.Argv)-2] != managedprovision.InputsFlag {
		t.Errorf("the inputs argument %q, want %q after %s", w.Argv[len(w.Argv)-2:], wantPath, managedprovision.InputsFlag)
	}
	if dir, project, err := managedprovision.ParsePath(wantPath); err != nil || dir != folder || project != "p" {
		t.Errorf("ParsePath: %q %q %v", dir, project, err)
	}

	// A coordinator's path is formed by the same rule; no file there is valid.
	cw := must(tr.lay, coord, unitid.Workload)
	cp := filepath.Join(folder, "p", "coord", "f.json")
	if n := len(cw.Argv); cw.Argv[n-2] != managedprovision.InputsFlag || cw.Argv[n-1] != cp {
		t.Errorf("the coordinator's workload argv %q", cw.Argv)
	}
	if _, _, err := managedprovision.ParsePath(cp); !errors.Is(err, managedprovision.ErrRole) {
		t.Errorf("ParsePath of a coordinator's path: %v", err)
	}

	// The layout follows: only the last argument moves, and the holder does not.
	other := tr.lay
	other.SandboxInputs = "/opt/other-inputs"
	w2 := must(other, lead, unitid.Workload)
	if got := w2.Argv[len(w2.Argv)-1]; got != filepath.Join(tr.root, "opt/other-inputs/p/lead.json") {
		t.Errorf("the path under another folder %q", got)
	}
	w2.Argv[len(w2.Argv)-1], w2.Bound = w.Argv[len(w.Argv)-1], w.Bound
	if !reflect.DeepEqual(w2, w) {
		t.Errorf("more than the inputs path changed:\n got  %+v\n want %+v", w2, w)
	}
	if h1, h2 := must(tr.lay, lead, unitid.Holder), must(other, lead, unitid.Holder); !reflect.DeepEqual(h1, h2) {
		t.Errorf("the holder's spec follows the field:\n %+v\n %+v", h1, h2)
	}

	// The recordings folder follows the layout too: only its argument moves,
	// and the holder's spec does not.
	other = tr.lay
	other.RecordingsDir = "/srv/other-recordings"
	w3 := must(other, lead, unitid.Workload)
	if got := w3.Argv[5]; w3.Argv[4] != "--recordings" || got != filepath.Join(tr.root, "srv/other-recordings") {
		t.Errorf("the recordings argument under another folder %q", w3.Argv[4:6])
	}
	w3.Argv[5], w3.Bound = w.Argv[5], w.Bound
	if !reflect.DeepEqual(w3, w) {
		t.Errorf("more than the recordings folder changed:\n got  %+v\n want %+v", w3, w)
	}
	if h1, h2 := must(tr.lay, lead, unitid.Holder), must(other, lead, unitid.Holder); !reflect.DeepEqual(h1, h2) {
		t.Errorf("the holder's spec follows the recordings field:\n %+v\n %+v", h1, h2)
	}

	// Fail closed: a broken field refuses the workload, names no value, and the
	// holder still builds.
	for _, field := range []struct {
		name string
		set  func(*hostlayout.Layout, string)
	}{
		{"SandboxInputs", func(l *hostlayout.Layout, v string) { l.SandboxInputs = v }},
		{"RecordingsDir", func(l *hostlayout.Layout, v string) { l.RecordingsDir = v }},
	} {
		for _, bad := range []string{"", "etc/x", "/etc/../x", "/etc/x/", "/"} {
			lay := tr.lay
			field.set(&lay, bad)
			_, err := buildWith(lay, lead, unitid.Workload)
			if err == nil {
				t.Errorf("%s %q: the workload's spec was built", field.name, bad)
				continue
			}
			if !strings.Contains(err.Error(), field.name) {
				t.Errorf("%s %q: the error does not name the field: %v", field.name, bad, err)
			}
			for _, v := range []string{"etc/x", "/etc/../x", "/etc/x/"} {
				if strings.Contains(err.Error(), v) {
					t.Errorf("%s %q: the error holds %q: %v", field.name, bad, v, err)
				}
			}
			h, err := buildWith(lay, lead, unitid.Holder)
			if err != nil {
				t.Errorf("%s %q: the holder's spec: %v", field.name, bad, err)
				continue
			}
			h.Bound = nil
			if want := holderGolden(tr, holderName, "", 1, 'a'); !reflect.DeepEqual(h, want) {
				t.Errorf("%s %q: the holder's spec %+v", field.name, bad, h)
			}
		}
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
