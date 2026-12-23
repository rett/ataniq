//go:build linux

package sandboxstart

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
)

// refusedAt checks a refusal of the starter: its code and step, one end with
// them as the last frame, no ready, no launch, and no prepare of the host.
func (r *wRig) refusedAt(res WorkloadResult, code, step string) {
	t := r.t
	t.Helper()
	if res.Code != code || res.Step != step {
		t.Fatalf("result %+v, want %s at %s", res, code, step)
	}
	// hello and the end: no ready between them.
	end, ok := r.frames[len(r.frames)-1].(startwire.End)
	if len(r.frames) != 2 || !ok || end.Code != code || end.Step != step || end.Detail != refusedDetail ||
		r.lch.launches() != 0 || slices.Contains(r.host.callList(), "PrepareMountPoints") {
		t.Errorf("frames %+v, %d launches, calls %v", r.frames, r.lch.launches(), r.host.callList())
	}
}

// tree lists the paths below a folder with their modes.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		out = append(out, p+" "+info.Mode().String())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// dropGate is a builder that drops the gate of the plan it built.
func dropGate(mp managedPlanInput) (*plan.Plan, plan.Options, error) {
	p, o, err := buildManagedPlan(mp)
	p.Gate, o.Gate = nil, nil
	return p, o, err
}

func dropLocalPolicy(t *testing.T) sandboxnet.Policy {
	t.Helper()
	p, err := sandboxnet.LookupPolicy(sandboxnet.PolicyDropLocal)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func problemAt(kind error, p string) []mountpoints.Report {
	return []mountpoints.Report{{Problems: []*mountpoints.Problem{{Kind: kind, Path: p}}}}
}

func TestManagedWorkload(t *testing.T) {
	chmod := func(t *testing.T, p string, m os.FileMode) {
		if err := os.Chmod(p, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, code, step string
		edit             func(r *wRig, m *managedprovision.Managed)
		setup            func(t *testing.T, r *wRig)
	}{
		{"TupleNotThisUnitRefused", startwire.CodeStartLaunch, stepStart, nil, func(t *testing.T, r *wRig) {
			r.editStart = func(s *startwire.Start) { s.Launch.Intent = strings.Repeat("e5", 16) }
		}},
		{"InputsDigestMismatchRefused", startwire.CodeInputsRefused, StepValidate, nil, func(t *testing.T, r *wRig) {
			r.editStart = func(s *startwire.Start) { s.InputsSHA256 = strings.Repeat("0", 64) }
		}},
		{"WorkspaceNotOwnFolderRefused", startwire.CodeInputsRefused, StepValidate, nil, func(t *testing.T, r *wRig) { r.cfg.WorkDir = identityOf(t, r.base) }},
		{"NoStampRefused", startwire.CodeInputsRefused, StepValidate, nil, func(t *testing.T, r *wRig) {
			if err := os.Remove(r.root + "/sbx/sample/lead.provisioned"); err != nil {
				t.Fatal(err)
			}
		}},
		{"ToolNotRootOwnedRefused", startwire.CodeToolRefused, StepVersions, nil, func(t *testing.T, r *wRig) { chmod(t, r.root+"/bin/bwrap", 0o775) }},
		{"ProbeNotSelfRefused", startwire.CodeToolRefused, StepVersions, nil, func(t *testing.T, r *wRig) { r.cfg.Self = identityOf(t, r.root+"/bin/pasta") }},
		{"LockHeldRefused", startwire.CodeWorkspaceBusy, stepLock, nil, func(t *testing.T, r *wRig) {
			other, err := managedprovision.OpenLock(r.cfg.Rule, "/sbx/sample/lead.lock", r.cfg.GID)
			if err != nil || other.Take() != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { other.Close() })
		}},
		{"LockNotRootsFileRefused", startwire.CodeInputsRefused, stepLock, nil, func(t *testing.T, r *wRig) { chmod(t, r.root+"/sbx/sample/lead.lock", 0o644) }},
		{"PlanWithoutGateRefused", startwire.CodePlanNoRelease, StepBuild, nil, func(t *testing.T, r *wRig) {
			r.cfg.build = dropGate
		}},
		{"PlanMismatchRefused", startwire.CodePlanMismatch, StepVerify, nil, func(t *testing.T, r *wRig) {
			r.editStart = func(s *startwire.Start) { s.Plan.ArgvSHA256 = strings.Repeat("1", 64) }
		}},
		{"GateInodeNotThePinnedOneRefused", startwire.CodeStartPeer, stepStart, nil, func(t *testing.T, r *wRig) {
			r.editStart = func(s *startwire.Start) { s.Gate.Ino++ }
		}},
		{"WalkProblemRefused", startwire.CodeCheckFailed, StepOutside, nil, func(t *testing.T, r *wRig) {
			r.host.checks = problemAt(mountpoints.ErrSymlink, r.ws+"/state/x")
		}},
		{"TIOCSTINotBlockedRefused", startwire.CodeCheckFailed, StepOutside, nil, func(t *testing.T, r *wRig) { r.host.sysctl = "1\n" }},
		{"HolderPathBoundRefused", startwire.CodeCheckFailed, StepOutside, func(r *wRig, m *managedprovision.Managed) {
			*m = editInner(r.t, *m, func(o map[string]any) { sub(o, "sources")["lead_skills"] = r.hook + "/skills" })
		}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newWRig(t, c.edit)
			if c.setup != nil {
				c.setup(t, r)
			}
			r.refusedAt(r.run(), c.code, c.step)
		})
	}
	t.Run("MissingMountPointRefusedAndNothingMade", func(t *testing.T) {
		r := newWRig(t, nil)
		r.host.checks = problemAt(mountpoints.ErrMissing, r.ws+"/state/x")
		before := tree(t, r.ws)
		r.refusedAt(r.run(), startwire.CodeWorkspaceRefused, StepCheck)
		if after := tree(t, r.ws); !slices.Equal(before, after) || slices.Contains(r.host.callList(), "MakeBound") {
			t.Errorf("the workspace changed:\n%v\n%v", before, after)
		}
	})
	t.Run("PtraceScopeBelowTwoRefused", func(t *testing.T) {
		for _, v := range []string{"1\n", "0", "", "22\n", "x"} {
			r := newWRig(t, nil)
			r.host.ptrace = v
			r.refusedAt(r.run(), startwire.CodeCheckFailed, StepOutside)
		}
	})
	t.Run("PtraceScopeOutsideTheKernelRangeRefused", func(t *testing.T) {
		for _, v := range []string{"4\n", "9", "7\n"} {
			r := newWRig(t, nil)
			r.host.ptrace = v
			// A starter that wrongly takes the floor sends ready; the holder
			// is then gone, so that the case fails instead of waiting.
			r.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
			r.refusedAt(r.run(), startwire.CodeCheckFailed, StepOutside)
		}
	})
	t.Run("HolderGoneStopsTheChild", func(t *testing.T) {
		r := newWRig(t, nil)
		r.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
		if res := r.run(); res.Code != startwire.CodeHolderGone || res.Step != stepReady || r.lch.launches() != 0 {
			t.Errorf("gone before launch: %+v, %d launches", res, r.lch.launches())
		}
		r = newWRig(t, nil)
		r.afterLaunch = func(c net.Conn) bool { <-r.lch.launched; c.Close(); return true }
		res, k := r.run(), r.lch.kid
		if res.Code != startwire.CodeHolderGone || res.Step != stepWait || k.stops != 1 || k.closes != 1 {
			t.Errorf("gone after launch: %+v, stops %d closes %d", res, k.stops, k.closes)
		}
	})
	t.Run("RunsOnlyItsOwnVector", func(t *testing.T) {
		r := newWRig(t, nil)
		r.afterLaunch = func(net.Conn) bool { <-r.lch.launched; close(r.lch.kid.exited); return false }
		res := r.run()
		if res.Code != startwire.CodeExited || res.Exit == nil || *res.Exit != r.lch.kid.status || r.lch.kid.closes != 1 {
			t.Fatalf("result %+v", res)
		}
		if len(r.lch.argv) != 1 || !slices.Equal(r.lch.argv[0], r.expected().Argv) {
			t.Errorf("launched %q", r.lch.argv)
		}
		if last, ok := r.frames[len(r.frames)-1].(startwire.End); !ok || last.Code != startwire.CodeExited || *last.Exit != r.lch.kid.status {
			t.Errorf("last frame %+v", r.frames[len(r.frames)-1])
		}
	})
	t.Run("WritesThePolicysResolverLine", func(t *testing.T) {
		r := newWRig(t, nil)
		var steps []startwire.Step
		r.onReady = func(c net.Conn, got startwire.Ready) bool { steps = got.Steps; c.Close(); return true }
		r.run()
		want := dropLocalPolicy(t).ResolvConf()
		if want == derivedResolv {
			t.Fatal("the fake host derives the policy's own line: this case proves nothing")
		}
		if len(r.host.bounds) != 1 || string(r.host.bounds[0].resolv) != want {
			t.Fatalf("the starter did not write the resolver line %q", want)
		}
		if calls := r.host.callList(); slices.Contains(calls, "DeriveResolv") {
			t.Errorf("a managed start asked for the host's resolver: %v", calls)
		}
		if !slices.ContainsFunc(steps, func(s startwire.Step) bool { return s.Name == StepResolv }) {
			t.Errorf("no step %s in %v", StepResolv, steps)
		}
	})
	t.Run("PolicyWithoutAResolverLineRefused", func(t *testing.T) {
		r := newWRig(t, nil)
		for _, name := range []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen, "drop-local/2"} {
			w := &workload{host: r.host, pin: profile.Inputs{Network: name}}
			if err := w.resolv(); err == nil || w.bound != nil {
				t.Errorf("%q: the step gives %v", name, err)
			}
		}
		if calls := r.host.callList(); len(calls) != 0 {
			t.Errorf("the host was asked %v", calls)
		}
	})
	t.Run("BothHalvesBuildThePolicysPlan", func(t *testing.T) {
		h := newHRig(t)
		var plans []*plan.Plan
		record := func(mp managedPlanInput) (*plan.Plan, plan.Options, error) {
			p, o, err := buildManagedPlan(mp)
			plans = append(plans, p)
			return p, o, err
		}
		h.hcfg.build, h.cfg.build = record, record
		h.released(h.run())
		h.onReady = func(c net.Conn, _ startwire.Ready) bool { c.Close(); return true }
		h.wRig.run()
		if len(plans) != 2 || plans[0] == nil || plans[1] == nil {
			t.Fatalf("%d plans, want the holder's and the starter's", len(plans))
		}
		want := dropLocalPolicy(t).PastaArgs()
		for i, p := range plans {
			if !slices.Equal(p.Pasta[1:], want) {
				t.Errorf("plan %d: pasta arguments %q, want %q", i, p.Pasta[1:], want)
			}
		}
		if planRef(plans[0]) != planRef(plans[1]) {
			t.Error("the two halves build different plans")
		}
	})
	t.Run("PinForTheOpenPolicyRefused", func(t *testing.T) {
		h := newHRig(t)
		mi, err := JudgeManaged(h.m, h.raw, h.tup)
		if err != nil {
			t.Fatal(err)
		}
		in := mi.Inputs
		in.Network = ""
		open, err := ProfileDigest(in, 0, 0)
		if err != nil || open == h.m.ProfileDigest {
			t.Fatalf("the digest for open is %q, %v; the pinned one %q", open, err, h.m.ProfileDigest)
		}
		h.m.ProfileDigest = open
		h.raw = encodeManaged(t, h.m)
		h.hcfg.InputsRaw = h.raw
		h.installLaunch(t)
		writeFile(t, h.root+rigInputs, h.raw, 0o644)
		h.refusedAt(h.wRig.run(), startwire.CodePlanMismatch, StepVerify)
		_, err = h.run()
		h.refusedWith(err, wire.StartPlanMismatch, false)
	})
	t.Run("ReadyCarriesTheSpecItWrote", func(t *testing.T) {
		r := newWRig(t, nil)
		var rdy startwire.Ready
		r.onReady = func(c net.Conn, got startwire.Ready) bool { rdy = got; c.Close(); return true }
		r.run()
		if len(r.host.bounds) != 1 || len(rdy.Spec) == 0 || string(r.host.bounds[0].spec) != string(rdy.Spec) {
			t.Fatal("the spec of ready is not the one written to the bound folder")
		}
		spec, err := assert.DecodeSpecBytes(rdy.Spec)
		if err != nil {
			t.Fatal(err)
		}
		launchDir, _ := LaunchFolderOf(r.hook)
		if len(spec.HolderPaths) < 2 || spec.HolderPaths[0] != launchDir || spec.HolderPaths[1] != r.hook ||
			!slices.Contains(spec.ForbiddenIdentities, assert.FileIdentity{Device: 7, Inode: 70}) {
			t.Errorf("holder paths %q, identities %v", spec.HolderPaths, spec.ForbiddenIdentities)
		}
		// Every sentinel of the policy, and no assertion that may go unchecked.
		policy := dropLocalPolicy(t)
		var denied []string
		for _, a := range append(policy.DeniedSentinels(), policy.DeniedIPv6Sentinel()) {
			denied = append(denied, a.String())
		}
		if spec.NetworkPolicy != sandboxnet.PolicyDropLocal || len(denied) != 9 || !slices.Equal(spec.NetworkDenied, denied) ||
			spec.NetworkAllowed != policy.AllowedSentinel().String() || len(spec.Optional) != 0 {
			t.Errorf("network policy %q, denied %q, allowed %q, optional %v", spec.NetworkPolicy, spec.NetworkDenied, spec.NetworkAllowed, spec.Optional)
		}
		if !rdy.LockHeld || !rdy.Walk.Made || rdy.Walk.Problems != 0 || rdy.Plan != planRef(r.expected()) || spec.Digest != rdy.Plan.Digest {
			t.Errorf("ready %+v", rdy)
		}
	})
}

// TestReadPtraceScope reads the floor through the rig's host, the table's
// value as the file: only the kernel's four values pass, and no error names
// the value it read.
func TestReadPtraceScope(t *testing.T) {
	for _, c := range []struct {
		in   string
		want int
		ok   bool
	}{
		{"0", 0, true}, {"1", 1, true}, {"2", 2, true}, {"3", 3, true},
		{"0\n", 0, true}, {"1\n", 1, true}, {"2\n", 2, true}, {"3\n", 3, true},
		{"4", 0, false}, {"4\n", 0, false}, {"9", 0, false}, {"22\n", 0, false}, {"x", 0, false},
		{"2\r\n", 0, false}, {" 2", 0, false}, {"\n", 0, false}, {"2\n\n", 0, false},
	} {
		h := &wHost{fakeSystem: newFakeSystem(&world{t: t}), ptrace: c.in}
		n, err := readPtraceScope(h.Assert())
		switch {
		case c.ok && (err != nil || n != c.want):
			t.Errorf("%q: %d, %v; want %d", c.in, n, err, c.want)
		case !c.ok && err == nil:
			t.Errorf("%q: taken as %d", c.in, n)
		case !c.ok:
			for _, v := range []string{c.in, strings.TrimSpace(c.in)} {
				if v != "" && strings.Contains(err.Error(), v) {
					t.Errorf("%q: the error names the value: %v", c.in, err)
				}
			}
		}
	}
}
