//go:build linux

package sandboxstart

import (
	"errors"
	"net"
	"path"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// withGate is an edit of the rig's managed file that names dir as the render
// gate folder.
func withGate(dir string) func(r *wRig, m *managedprovision.Managed) {
	return func(r *wRig, m *managedprovision.Managed) {
		*m = editInner(r.t, *m, func(o map[string]any) { sub(o, "sources")["render_gate_dir"] = dir })
	}
}

// gateRowsOf are the rows of the render gate role.
func gateRowsOf(t []profile.Bind) []profile.Bind {
	var out []profile.Bind
	for _, b := range t {
		if b.SourceRole == profile.RoleRenderGate {
			out = append(out, b)
		}
	}
	return out
}

// proxyRefusesGate shows what a managed policy with an egress proxy makes of
// the render gate: the judge refuses a file that names the folder dir and takes
// the same file without it, and the refusal that keeps a table from being built
// is the gate's own.
func proxyRefusesGate(t *testing.T, gm managedprovision.Managed, dir string) {
	t.Helper()
	m := editInner(t, gm, func(o map[string]any) { sub(o, "sources")["render_gate_dir"] = dir })
	if _, err := JudgeManaged(m, encodeManaged(t, m), sampleTuple(m.Project)); !errors.Is(err, ErrManagedInputs) {
		t.Errorf("a file with a render gate folder: %v, want a refusal", err)
	}
	mi, err := JudgeManaged(gm, encodeManaged(t, gm), sampleTuple(gm.Project))
	if err != nil {
		t.Fatalf("the same file without the folder: %v", err)
	}
	in := mi.Inputs
	in.Sources.RenderGateDir = dir
	binds, err := BindTable(in, 0, 0)
	var r *profile.Refusal
	if binds != nil || !errors.As(err, &r) || r.Field != "render gate folder" {
		t.Errorf("a table of %d rows, %v; want none and the refusal of the render gate folder", len(binds), err)
	}
}

// relatedPath says a is b, lies below it or contains it, comparing whole
// components.
func relatedPath(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// The managed table with the render gate binds the layout's gate folder, and
// only it, read-only at the fixed place, and names no other folder of the
// render broker: not the witness's socket folder, not a state folder, not
// the packs or the signers, and no socket file (the operator socket among
// them: its folder is root's and group 0, so it can never be the gate's,
// which is the gate group's).
//
// A managed policy with an egress proxy refuses the folder, so there is no such
// table: the gate is a way out that neither the filter nor the proxy holds.
func TestRenderGateManagedTable(t *testing.T) {
	lay := hostlayout.Current()
	if lay.RenderSocketDir == "" || relatedPath(lay.RenderSocketDir, lay.RenderWitnessSocketDir) {
		t.Fatalf("the layout's gate folder %q is not apart from the witness's %q", lay.RenderSocketDir, lay.RenderWitnessSocketDir)
	}
	gm, _ := goldenManaged(t)
	if managedPolicyOf(t).HasProxy() {
		proxyRefusesGate(t, gm, lay.RenderSocketDir)
		return
	}
	m := editInner(t, gm, func(o map[string]any) { sub(o, "sources")["render_gate_dir"] = lay.RenderSocketDir })
	raw := encodeManaged(t, m)
	mi, err := JudgeManaged(m, raw, sampleTuple(m.Project))
	if err != nil {
		t.Fatal(err)
	}
	binds, err := BindTable(mi.Inputs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	want := profile.Bind{Kind: profile.KindRoBind, Inside: profile.RenderGateInside, Source: lay.RenderSocketDir, SourceRole: profile.RoleRenderGate, IsDir: true}
	if got := gateRowsOf(binds); len(got) != 1 || got[0] != want {
		t.Fatalf("the render gate rows are %+v, want exactly %+v", got, want)
	}
	forbidden := map[string]string{
		"RenderWitnessSocketDir": lay.RenderWitnessSocketDir, "RenderWitnessStateDir": lay.RenderWitnessStateDir,
		"RenderStateDir": lay.RenderStateDir, "RenderPacksDir": lay.RenderPacksDir, "RenderSignersPath": lay.RenderSignersPath,
	}
	for _, b := range binds {
		if b.Source == "" {
			continue
		}
		for name, p := range forbidden {
			if p != "" && relatedPath(b.Source, p) {
				t.Errorf("the row at %s binds %s, which is, lies in or contains the layout's %s", b.Inside, b.Source, name)
			}
		}
		if strings.HasSuffix(b.Source, ".sock") || strings.Contains(b.Source, "operator") {
			t.Errorf("the row at %s binds a socket path %s", b.Inside, b.Source)
		}
		if b.Kind == profile.KindRwBind && relatedPath(b.Source, lay.RenderSocketDir) {
			t.Errorf("the gate folder is writable through the row at %s", b.Inside)
		}
	}
	if path.Join(profile.RenderGateInside, profile.RenderGateSocketName) != profile.RenderGateSocketInside {
		t.Errorf("the socket inside is %s", profile.RenderGateSocketInside)
	}

	// The row is in the digest; a file without the key keeps the golden's.
	with, err := ProfileDigest(mi.Inputs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := JudgeManaged(gm, encodeManaged(t, gm), sampleTuple(gm.Project))
	if err != nil {
		t.Fatal(err)
	}
	without, err := ProfileDigest(plain.Inputs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if with == without {
		t.Error("the render gate row does not change the profile digest")
	}
	pb, err := BindTable(plain.Inputs, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := gateRowsOf(pb); len(got) != 0 || len(pb) != len(binds)-1 {
		t.Errorf("a file without the key has render gate rows %+v", got)
	}
}

// A changed row is refused before any table is built: a relative or unclean
// folder, a folder in the state root, and a folder in canary mode.
func TestRenderGateFieldRefusals(t *testing.T) {
	base := realpath(t, t.TempDir())
	for _, c := range []struct {
		name, dir string
		canary    bool
		field     string
	}{
		{"relative", "run/gate", false, "sources.render_gate_dir"},
		{"not clean", "/run/gate/", false, "sources.render_gate_dir"},
		{"canary", "/run/gate", true, "sources.render_gate_dir"},
	} {
		t.Run(c.name, func(t *testing.T) {
			in := sampleInputs(base)
			in.Canary, in.Sources.RenderGateDir = c.canary, c.dir
			err := in.checkFields()
			if err == nil || !strings.Contains(err.Error(), c.field) {
				t.Fatalf("checkFields gave %v, want a refusal of %s", err, c.field)
			}
		})
	}
	in := sampleInputs(base)
	in.Sources.RenderGateDir = in.StateRoot + "/gate"
	if _, err := BindTable(in, 1000, 1000); err == nil {
		t.Error("a render gate folder in the state root is accepted")
	}
}

// A scratch start, canary or not, never binds the render gate: the key is
// refused at the first step, before anything is made or launched.
func TestRenderGateScratchStartRefused(t *testing.T) {
	w := newWorld(t)
	w.in.Sources.RenderGateDir = w.base + "/gate"
	mkdir(t, w.in.Sources.RenderGateDir, 0o750)
	_, err := w.run_()
	var ie *InputsError
	if !errors.As(err, &ie) || ie.Field != "sources.render_gate_dir" {
		t.Fatalf("the scratch start gave %v, want the refusal of sources.render_gate_dir", err)
	}
	if n := w.lch.launches(); n != 0 {
		t.Errorf("%d launches", n)
	}
	if calls := w.sys.callList(); len(calls) != 0 {
		t.Errorf("the host was asked %v", calls)
	}
}

// The holder pins the folder to the layout's: the file's folder must be
// exactly HolderConfig.RenderGateDir. Another folder, or any folder when the
// holder was given none, is refused at validate, before any connection.
//
// Under a managed policy with an egress proxy these cases do not reach that
// comparison: JudgeManaged, which runs first, refuses every file that names a
// folder, the layout's own too. They then show only that no such file starts a
// lead. The comparison is held only under a policy without a proxy.
func TestRenderGateHolderPinsTheLayoutsFolder(t *testing.T) {
	for _, c := range []struct {
		name, cfg string
	}{
		{"NoLayoutFolder", ""},
		{"AnotherFolder", "/run/another-gate"},
		{"AParentOfIt", "/"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var gate string
			r := newHRigWith(t, func(r *wRig, m *managedprovision.Managed) {
				gate = r.base + "/gate"
				withGate(gate)(r, m)
			})
			mkdir(t, gate, 0o750)
			r.hcfg.RenderGateDir = c.cfg
			_, err := r.run()
			r.refusedWith(err, wire.StartNotQualified, false)
			if !errors.Is(err, ErrSandboxInputs) {
				t.Errorf("the refusal %v is not of the inputs", err)
			}
			if p := r.phases(); len(p) != 1 {
				t.Errorf("phases %v: a connection was served", p)
			}
		})
	}
	t.Run("TheLayoutsFolder", func(t *testing.T) {
		var gate string
		r := newHRigWith(t, func(r *wRig, m *managedprovision.Managed) {
			gate = r.base + "/gate"
			withGate(gate)(r, m)
		})
		mkdir(t, gate, 0o750)
		r.hcfg.RenderGateDir = gate
		st, err := r.run()
		if managedPolicyOf(t).HasProxy() {
			r.refusedWith(err, wire.StartNotQualified, false)
			if p := r.phases(); !errors.Is(err, ErrSandboxInputs) || len(p) != 1 {
				t.Errorf("the refusal %v is not of the inputs, or a connection was served: phases %v", err, p)
			}
			return
		}
		r.released(st, err)
		if st.Plan == nil || !slices.Contains(st.Plan.Argv, profile.RenderGateInside) {
			t.Errorf("the released plan does not bind %s", profile.RenderGateInside)
		}
	})
	t.Run("NoKeyNoRow", func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.RenderGateDir = "/run/sample-gate"
		st, err := r.run()
		r.released(st, err)
		if st.Plan == nil || slices.Contains(st.Plan.Argv, profile.RenderGateInside) {
			t.Errorf("a plan without the key binds %s", profile.RenderGateInside)
		}
	})
}

// The starter builds the same plan with the row as the holder, and launches
// exactly it: the row is read-only and bound from a descriptor whose walk
// leads to the gate folder. Under a managed policy with an egress proxy the
// starter refuses root's file with the folder at validate and launches nothing.
func TestRenderGateStarterPlan(t *testing.T) {
	if managedPolicyOf(t).HasProxy() {
		r := newWRig(t, nil)
		m := r.m
		withGate(r.base+"/gate")(r, &m)
		raw := encodeManaged(t, m)
		writeFile(t, r.root+rigInputs, raw, 0o644)
		// The holder's start names this file, so its hash is not what is refused.
		r.editStart = func(s *startwire.Start) { s.InputsSHA256 = managedprovision.Digest(raw) }
		r.refusedAt(r.run(), startwire.CodeInputsRefused, StepValidate)
		return
	}
	var gate string
	r := newWRig(t, func(r *wRig, m *managedprovision.Managed) {
		gate = r.base + "/gate"
		withGate(gate)(r, m)
	})
	mkdir(t, gate, 0o750)
	r.afterLaunch = func(net.Conn) bool { <-r.lch.launched; close(r.lch.kid.exited); return false }
	res := r.run()
	if res.Code != startwire.CodeExited || res.Exit == nil {
		t.Fatalf("result %+v", res)
	}
	want := r.expected()
	if len(r.lch.argv) != 1 || !slices.Equal(r.lch.argv[0], want.Argv) {
		t.Fatalf("launched %q, want the holder's plan", r.lch.argv)
	}
	argv := want.Argv
	i := slices.Index(argv, profile.RenderGateInside)
	if i < 2 || argv[i-2] != "--ro-bind-fd" {
		t.Fatalf("the plan does not bind %s read-only from a descriptor: %q", profile.RenderGateInside, argv)
	}
	fd := argv[i-1]
	walked := false
	for j := 0; j+3 < len(argv); j++ {
		if argv[j] == "--walk-dir" && argv[j+1] == fd {
			walked = path.Join(argv[j+2], argv[j+3]) == gate
		}
	}
	if !walked {
		t.Errorf("descriptor %s is not the walk of the folder %s: %q", fd, gate, argv)
	}
	for j := 0; j+1 < len(argv); j++ {
		if argv[j] == "--bind-fd" && argv[j+1] == fd {
			t.Errorf("descriptor %s is bound writable", fd)
		}
	}
}
