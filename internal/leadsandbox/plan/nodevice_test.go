package plan

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const sampleEgressDir = "/run/user/1000/ataniq/egress/notes"

// noDevice is the inputs under the policy without a network device, with
// Ataniq's own filter.
func noDevice(in profile.Inputs) profile.Inputs {
	in = withSeccomp(in)
	in.SeccompSHA256 = FilterSHA256
	in.Network = sandboxnet.PolicyProviderSocket
	in.EgressSocketDir = sampleEgressDir
	return in
}

// plainFolder makes the workspace an ordinary folder of the user without a .git.
func plainFolder(in profile.Inputs) profile.Inputs {
	in.Workspace, in.GitMeta = profile.WorkspacePlain, ""
	in.Folder = profile.PlainFolder{
		Dir: "/home/owner/notes", Home: "/home/owner",
		RuntimeDir: "/run/user/1000/ataniq", SettingsDir: "/home/owner/.config/ataniq",
	}
	return in
}

// noDeviceOptions are the options such inputs need: a gate and no pasta.
func noDeviceOptions(t *testing.T, in profile.Inputs) Options {
	t.Helper()
	o := gateOptions(in, allPresent(t, in), sampleGate())
	o.PastaPath = ""
	return o
}

func noDevicePlan(t *testing.T) (*Plan, profile.Inputs, Options) {
	t.Helper()
	in := noDevice(plainFolder(userMode(defaultFixture())))
	o := noDeviceOptions(t, in)
	return mustBuild(t, in, o), in, o
}

func TestNoDevicePlan(t *testing.T) {
	p, in, _ := noDevicePlan(t)
	if len(p.Pasta) != 0 || p.Argv[0] != in.ProbeBinary || p.Argv[1] != PassFDsMode {
		t.Errorf("the command starts %q, with the pasta part %q", p.Argv[:2], p.Pasta)
	}
	if !slices.Contains(p.Bwrap, "--unshare-all") || slices.Contains(p.Argv, "--share-net") {
		t.Errorf("the namespaces of the plan: %q", p.Bwrap)
	}
	i := slices.IndexFunc(p.Mounts, func(m Mount) bool { return m.Inside == sandboxnet.EgressSocketDirInside })
	if i < 0 || p.Mounts[i].Kind != profile.KindRoBind || p.Mounts[i].Source != sampleEgressDir || p.Mounts[i].FD == 0 {
		t.Errorf("the socket's folder is not bound read-only from a descriptor: %+v", p.Mounts)
	}
	for _, n := range []string{NoteShareNet, NoteNoSeccomp, "pasta made", "after pasta", "pasta gives", "generates a filter"} {
		if containsNote(p.Notes, n) {
			t.Errorf("a note says %q", n)
		}
	}
	for _, n := range []string{NoteNoDevice, FilterSHA256, "network: policy provider-socket/1", "/ataniq/egress", "127.0.0.1:21443"} {
		if !containsNote(p.Notes, n) {
			t.Errorf("no note says %q", n)
		}
	}
}

// Build makes no plan, and Verify accepts none, when a part of what the policy
// needs is missing.
func TestNoDeviceOptionsRefused(t *testing.T) {
	good, goodIn, goodOpt := noDevicePlan(t)
	for _, c := range []struct {
		name, field, reason string
		change              func(*profile.Inputs, *Options)
	}{
		{"a pasta path", "pasta executable", "runs no pasta", func(_ *profile.Inputs, o *Options) { o.PastaPath = "/usr/bin/pasta" }},
		{"no filter", "seccomp filter", "missing", func(in *profile.Inputs, o *Options) {
			in.SeccompFile, in.SeccompSHA256, o.SeccompFD = "", "", 0
		}},
		{"another filter", "seccomp filter", FilterSHA256, func(in *profile.Inputs, _ *Options) { in.SeccompSHA256 = strings.Repeat("5e", 32) }},
		{"no descriptor for the filter", "seccomp descriptor", "missing", func(_ *profile.Inputs, o *Options) { o.SeccompFD = 0 }},
		{"no gate", "gate", "missing", func(_ *profile.Inputs, o *Options) {
			o.Gate, o.ReportPath, o.ReportDir, o.ReportFD = nil, "/opt/ataniq/run/arc-lead/report.fifo", "/opt/ataniq/run/arc-lead", 3
		}},
	} {
		in, o := goodIn, goodOpt
		c.change(&in, &o)
		_, err := Build(in, o)
		if refusedField(t, in, o) != c.field || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%s: %v, want a refusal of the %s that says %q", c.name, err, c.field, c.reason)
		}
		if !hasKind(Verify(good, in, o), ProbOptions) {
			t.Errorf("%s: Verify accepts the options", c.name)
		}
	}
}

func TestVerifyNoDeviceMutations(t *testing.T) {
	good, in, o := noDevicePlan(t)
	if probs := Verify(good, in, o); len(probs) != 0 {
		t.Fatalf("the plan does not verify: %v", probs)
	}
	pasta := append([]string{"/usr/bin/pasta"}, sandboxnet.PastaArgs()...)
	for _, c := range []struct {
		name string
		kind ProblemKind
		do   func(p *Plan)
	}{
		{"a pasta part", ProbPasta, func(p *Plan) { p.Pasta = pasta }},
		{"one pasta word", ProbPasta, func(p *Plan) { p.Pasta = []string{"--"} }},
		{"pasta before the pass-through step", ProbPassFDs, func(p *Plan) { p.PassFDs = append(slices.Clone(pasta), p.PassFDs...) }},
		{"--share-net", ProbFlags, func(p *Plan) { insert(p, find(t, p, "--unshare-all", "")+1, "--share-net") }},
		{"--share-net at the end", ProbFlags, func(p *Plan) { beforeEnd(p, "--share-net") }},
		{"no --unshare-all", ProbFlags, func(p *Plan) { cut(p, find(t, p, "--unshare-all", "")) }},
		{"no --seccomp", ProbSeccomp, func(p *Plan) { cut(p, find(t, p, "--seccomp", "")) }},
		{"no filter in Files", ProbSeccomp, func(p *Plan) { p.Files = nil }},
		{"another filter in Files", ProbSeccomp, func(p *Plan) { p.Files[0].SHA256 = strings.Repeat("5e", 32) }},
		{"no --connect", ProbGate, func(p *Plan) {
			i := indexOf(p.PassFDs, PassFDsConnect)
			p.PassFDs = slices.Delete(p.PassFDs, i, i+4)
		}},
		{"no gate", ProbGate, func(p *Plan) { p.Gate = nil }},
		{"no socket folder", ProbMountMissing, func(p *Plan) { cut(p, findBind(t, p, sampleEgressDir)) }},
		{"a writable socket folder", ProbMountDiffers, func(p *Plan) { p.Bwrap[findBind(t, p, sampleEgressDir)] = "--bind-fd" }},
		{"another socket folder", ProbMountDiffers, func(p *Plan) { resource(t, p, sampleEgressDir, "/run/user/1000/ataniq/egress/other") }},
		{"another proxy", ProbEnv, func(p *Plan) { p.Bwrap[find(t, p, "--setenv", "HTTPS_PROXY")+2] = "http://192.0.2.1:21443" }},
		{"the note about --share-net", ProbNotes, func(p *Plan) { p.Notes[0] = NoteShareNet }},
	} {
		p := clonePlan(good)
		c.do(p)
		if probs := Verify(resync(p), in, o); !hasKind(probs, c.kind) {
			t.Errorf("%s: %v, want a problem of kind %s", c.name, probs, c.kind)
		}
	}
}

// Verify does not take the profile's word for the flags: a flag set with
// --share-net is a problem even when the plan agrees with it.
func TestVerifyHoldsShareNetApartFromTheProfile(t *testing.T) {
	p, in, o := noDevicePlan(t)
	f, err := derive(in)
	if err != nil {
		t.Fatal(err)
	}
	workDir, err := o.check(in, f)
	if err != nil {
		t.Fatal(err)
	}
	i := find(t, p, "--unshare-all", "") + 1
	insert(p, i, "--share-net")
	f.flags = slices.Insert(slices.Clone(f.flags), i-1, "--share-net")
	v := &verifier{}
	v.bwrap(p, in, o, f, workDir)
	if len(v.out) != 1 || v.out[0].Kind != ProbFlags || !strings.Contains(v.out[0].Detail, "--share-net") {
		t.Errorf("problems %v, want the one about --share-net", v.out)
	}
}

// Every other policy still needs pasta: its path in the options and its part in
// the plan.
func TestPastaIsRequiredUnderEveryOtherPolicy(t *testing.T) {
	for _, name := range []sandboxnet.PolicyName{"", sandboxnet.PolicyOpen, sandboxnet.PolicyDropLocal, sandboxnet.PolicyProviderOnly1, sandboxnet.PolicyProviderOnly} {
		in := withSeccomp(defaultFixture())
		in.Network, in.SeccompSHA256 = name, FilterSHA256
		o := gateOptions(in, allPresent(t, in), sampleGate())
		p := clonePlan(mustBuild(t, in, o))
		p.Pasta = nil
		if probs := Verify(resync(p), in, o); !hasKind(probs, ProbShape) {
			t.Errorf("%q: a plan without pasta gives %v", name, probs)
		}
		o.PastaPath = ""
		if got := refusedField(t, in, o); got != "pasta executable" {
			t.Errorf("%q: no pasta path: refused on %q", name, got)
		}
	}
}
