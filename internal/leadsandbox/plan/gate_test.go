package plan

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
)

// sampleIntent is obvious test bytes: 32 lower-case hex digits.
var sampleIntent = strings.Repeat("0a", 16)

// sampleGate is a gate at descriptors 4 and 5 on an invented socket path.
func sampleGate() *Gate {
	return &Gate{Path: "/run/example/hook/stem/start.sock", Dev: 42, Ino: 4242, ReportFD: 4, ReleaseFD: 5, RoleEpoch: 3, Intent: sampleIntent}
}

// gateOptions are the options of the fixture with a gate in place of the
// report channel.
func gateOptions(in profile.Inputs, present map[string]bool, g *Gate) Options {
	o := options(in, present)
	o.ReportPath, o.ReportDir, o.ReportFD = "", "", 0
	o.Gate = g
	return o
}

// refusedField builds and returns the field of the *Refusal, or fails.
func refusedField(t *testing.T, in profile.Inputs, o Options) string {
	t.Helper()
	p, err := Build(in, o)
	var r *Refusal
	if !errors.As(err, &r) || p != nil {
		t.Fatalf("Build gave %v, %v; want a refusal", p != nil, err)
	}
	return r.Field
}

func TestPlanGate(t *testing.T) {
	t.Run("EmitsConnectAndNoReportPath", func(t *testing.T) {
		for _, rt := range profile.Runtimes() {
			for _, sec := range []bool{false, true} {
				in := fixture(rt)
				if sec {
					in = withSeccomp(in)
				}
				g := sampleGate()
				p := mustBuild(t, in, gateOptions(in, allPresent(t, in), g))
				step := p.PassFDs
				at := indexOf(step, PassFDsConnect)
				if at < 0 || at != len(step)-5 || step[len(step)-1] != "--" {
					t.Fatalf("%s seccomp %v: --connect at %d of %d", rt, sec, at, len(step))
				}
				want := []string{"4,5", "42:4242", g.Path}
				if !slices.Equal(step[at+1:at+4], want) {
					t.Errorf("--connect operands %q, want %q", step[at+1:at+4], want)
				}
				// --connect is at len-5, so after every file and walk.
				if indexOf(step, PassFDsWrite) >= 0 || len(p.Files) != map[bool]int{false: 0, true: 1}[sec] || sec && p.Files[0].Purpose != PurposeSeccomp {
					t.Errorf("a --write in the step, or Files %+v is not the seccomp file alone", p.Files)
				}
				if p.Gate == nil || *p.Gate != *g || p.Gate == g {
					t.Errorf("Plan.Gate %+v is not a copy of the option", p.Gate)
				}
				if !slices.Contains(p.Notes, NoteGate) {
					t.Error("no gate note")
				}
			}
		}
		in := fixture(profile.Runtimes()[0])
		for field, mod := range map[string]func(*Options){
			"report path":       func(o *Options) { o.ReportPath = "/opt/ataniq/run/arc-lead/report.fifo" },
			"report folder":     func(o *Options) { o.ReportDir = "/opt/ataniq/run/arc-lead" },
			"report descriptor": func(o *Options) { o.ReportFD = 3 },
		} {
			o := gateOptions(in, allPresent(t, in), sampleGate())
			mod(&o)
			if got := refusedField(t, in, o); got != field {
				t.Errorf("a gate with a %s: refused on %q", field, got)
			}
		}
	})

	t.Run("BothDescriptorsDistinctFromSeccompAndBinds", func(t *testing.T) {
		in := withSeccomp(fixture(profile.Runtimes()[0]))
		present := allPresent(t, in)
		p := mustBuild(t, in, gateOptions(in, present, sampleGate()))
		o := gateOptions(in, present, sampleGate())
		nums := map[int]bool{o.SeccompFD: true}
		for _, n := range []int{p.Gate.ReportFD, p.Gate.ReleaseFD} {
			if nums[n] {
				t.Errorf("descriptor %d is used twice", n)
			}
			nums[n] = true
		}
		for _, w := range p.Walks {
			if nums[w.FD] {
				t.Errorf("the walk of %s has descriptor %d, a gate or seccomp number", w.Inside, w.FD)
			}
		}
		for name, g := range map[string]func(*Gate){
			"equal":           func(g *Gate) { g.ReleaseFD = g.ReportFD },
			"seccomp report":  func(g *Gate) { g.ReportFD = o.SeccompFD },
			"seccomp release": func(g *Gate) { g.ReleaseFD = o.SeccompFD },
			"zero":            func(g *Gate) { g.ReportFD = 0 },
			"two":             func(g *Gate) { g.ReleaseFD = 2 },
			"1024":            func(g *Gate) { g.ReportFD = 1024 },
			"inode":           func(g *Gate) { g.Ino = 0 },
			"epoch":           func(g *Gate) { g.RoleEpoch = 0 },
			"intent":          func(g *Gate) { g.Intent = strings.ToUpper(sampleIntent) },
		} {
			bad := sampleGate()
			g(bad)
			if p, err := Build(in, gateOptions(in, present, bad)); err == nil || p != nil {
				t.Errorf("%s: not refused", name)
			}
		}
		low := sampleGate()
		low.ReportFD, low.ReleaseFD = 10, 11
		lp := mustBuild(t, in, gateOptions(in, present, low))
		for _, w := range lp.Walks {
			if w.FD == 10 || w.FD == 11 || w.FD == o.SeccompFD {
				t.Errorf("the walk of %s took descriptor %d", w.Inside, w.FD)
			}
		}
		if lp.Walks[0].FD != 12 {
			t.Errorf("the first walk has %d, want 12 (past the gate's 10 and 11)", lp.Walks[0].FD)
		}
	})

	t.Run("GatePathUnderABindSourceRefused", func(t *testing.T) {
		in := fixture(profile.Runtimes()[0])
		present := allPresent(t, in)
		binds, err := in.Binds()
		if err != nil {
			t.Fatal(err)
		}
		var writable string
		for _, b := range binds {
			if b.Kind == profile.KindRwBind {
				writable = b.Source
				break
			}
		}
		if writable == "" {
			t.Fatal("the fixture has no read-write row")
		}
		for name, p := range map[string]string{
			"lead writes":   writable + "/start.sock",
			"below source":  in.AgentInstall + "/start.sock",
			"above source":  path.Dir(in.ManagedSettings),
			"equal source":  in.ManagedSettings,
			"never mounted": in.NeverMounted[0] + "/start.sock",
			"state leads":   path.Join(in.StateRoot, "leads", "start.sock"),
			"relative":      "run/example/start.sock",
			"unclean":       "/run/example/../start.sock",
		} {
			g := sampleGate()
			g.Path = p
			if f := refusedField(t, in, gateOptions(in, present, g)); f != "gate path" {
				t.Errorf("%s: refused on %q, want the gate path", name, f)
			}
		}
	})

	t.Run("InsideArgvCarriesTheBinding", func(t *testing.T) {
		for _, rt := range profile.Runtimes() {
			in := fixture(rt)
			o := gateOptions(in, allPresent(t, in), sampleGate())
			p := mustBuild(t, in, o)
			want := []string{profile.ProbeInside, "--spec", profile.SpecFileInside,
				"--report-fd", "4", "--release-fd", "5",
				"--release-expect", "3:" + sampleIntent + ":" + p.Digest, "--"}
			want = append(want, o.AgentArgv...)
			if !slices.Equal(p.Inner, want) {
				t.Fatalf("inner %q\nwant  %q", p.Inner, want)
			}
			b, err := assert.ParseReleaseBinding(p.Inner[indexOf(p.Inner, ProbeReleaseExpect)+1])
			if err != nil {
				t.Fatal(err)
			}
			if b.RoleEpoch != 3 || b.Intent != sampleIntent || b.Digest != p.Digest {
				t.Errorf("binding %+v, want epoch 3, the intent and the digest %s", b, p.Digest)
			}
			if arg, _ := b.Arg(); arg != p.Inner[8] {
				t.Errorf("Arg %q is not the argument %q", arg, p.Inner[8])
			}
		}
	})

	t.Run("BindingIsInTheArgvHash", func(t *testing.T) {
		in := fixture(profile.Runtimes()[0])
		present := allPresent(t, in)
		base := mustBuild(t, in, gateOptions(in, present, sampleGate()))
		for name, mod := range map[string]func(*Gate){
			"epoch":  func(g *Gate) { g.RoleEpoch = 4 },
			"intent": func(g *Gate) { g.Intent = strings.Repeat("0b", 16) },
			"inode":  func(g *Gate) { g.Ino = 4243 },
		} {
			g := sampleGate()
			mod(g)
			p := mustBuild(t, in, gateOptions(in, present, g))
			if p.Digest != base.Digest {
				t.Errorf("%s: the digest moved", name)
			}
			if ArgvSHA256(p.Argv) == ArgvSHA256(base.Argv) {
				t.Errorf("%s: the same argument hash", name)
			}
		}
	})

	t.Run("ScratchPlanUnchanged", func(t *testing.T) {
		rts := profile.Runtimes()
		first, second := rts[0], rts[1]
		// The six cases of TestGolden, built as it builds them.
		plain := func(rt profile.Runtime, mod func(*profile.Inputs), opt func(profile.Inputs, map[string]bool) Options, wd string) func(*testing.T) *Plan {
			return func(t *testing.T) *Plan {
				in := fixture(rt)
				mod(&in)
				o := opt(in, allPresent(t, in))
				o.WorkDir = wd
				return mustBuild(t, in, o)
			}
		}
		keep := func(*profile.Inputs) {}
		absentOpts := func(in profile.Inputs, m map[string]bool) Options { return options(in, without(m, absent...)) }
		noneOpts := func(in profile.Inputs, _ map[string]bool) Options { return options(in, nil) }
		cases := map[string]func(t *testing.T) *Plan{
			string(first) + "-root-plain":             plain(first, keep, options, ""),
			string(first) + "-root-optional-absent":   plain(first, keep, absentOpts, ""),
			string(first) + "-owner-seccomp":          plain(first, func(in *profile.Inputs) { *in = withSeccomp(ownerMode(*in)) }, options, ""),
			string(second) + "-root-plain":            plain(second, keep, options, "/work/demo/internal"),
			string(second) + "-owner-optional-absent": plain(second, func(in *profile.Inputs) { *in = ownerMode(*in) }, noneOpts, "/home/lead"),
			string(second) + "-root-seccomp": plain(second, func(in *profile.Inputs) {
				*in = withSeccomp(*in)
				in.QargiRecordsInside = "/ataniq/records"
				in.ExtraPlaceholders = []profile.Placeholder{{Rel: ".envrc", Source: "/opt/ataniq/placeholders/envrc"}}
			}, options, ""),
		}
		for name, build := range cases {
			p := build(t)
			want, err := os.ReadFile(filepath.Join("testdata", name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			if render(p) != string(want) {
				t.Errorf("%s: the plan is not its golden", name)
			}
			if p.Gate != nil || indexOf(p.Inner, ProbeReleaseFD) >= 0 || indexOf(p.PassFDs, PassFDsConnect) >= 0 {
				t.Errorf("%s: a scratch plan carries a gate", name)
			}
		}
	})

	t.Run("VerifyHoldsTheGate", func(t *testing.T) {
		in := withSeccomp(fixture(profile.Runtimes()[0]))
		present := allPresent(t, in)
		o := gateOptions(in, present, sampleGate())
		p := mustBuild(t, in, o)
		if probs := Verify(p, in, o); len(probs) != 0 {
			t.Fatalf("the gate plan has problems: %v", probs)
		}
		other := func(mod func(*Gate)) Options {
			g := sampleGate()
			mod(g)
			return gateOptions(in, present, g)
		}
		dropConnect := clonePlan(p)
		at := indexOf(dropConnect.PassFDs, PassFDsConnect)
		dropConnect.PassFDs = slices.Delete(dropConnect.PassFDs, at, at+4)
		dropExpect := clonePlan(p)
		at = indexOf(dropExpect.Inner, ProbeReleaseExpect)
		dropExpect.Inner = slices.Delete(dropExpect.Inner, at, at+2)
		addWrite := clonePlan(p)
		addWrite.PassFDs = slices.Insert(addWrite.PassFDs, 2, PassFDsWrite, "6=/opt/ataniq/run/arc-lead/report.fifo")
		addWrite.Files = append(addWrite.Files, File{FD: 6, Path: "/opt/ataniq/run/arc-lead/report.fifo", Mode: FileWrite, Purpose: PurposeReport})
		scratchOpts := options(in, present)
		scratch := mustBuild(t, in, scratchOpts)
		for name, c := range map[string]struct {
			p *Plan
			o Options
		}{
			"options without the gate": {p, scratchOpts},
			"another inode":            {p, other(func(g *Gate) { g.Ino++ })},
			"other numbers":            {p, other(func(g *Gate) { g.ReportFD, g.ReleaseFD = 6, 8 })},
			"another epoch":            {p, other(func(g *Gate) { g.RoleEpoch = 9 })},
			"--connect removed":        {resync(dropConnect), o},
			"--release-expect removed": {resync(dropExpect), o},
			"a report --write added":   {resync(addWrite), o},
			"a scratch plan":           {scratch, o},
		} {
			probs := Verify(c.p, in, c.o)
			if !hasKind(probs, ProbGate) {
				t.Errorf("%s: no problem of kind gate in %v", name, probs)
			}
			for _, pr := range probs {
				if strings.Contains(pr.Detail, sampleGate().Path) || strings.Contains(pr.Detail, sampleIntent) {
					t.Errorf("%s: a problem repeats a value of the gate: %s", name, pr)
				}
			}
		}
	})

	t.Run("ArgvSHA256IsTheNULJoinedArguments", func(t *testing.T) {
		// sha256 of the bytes "a\x00bc\x00".
		if got := ArgvSHA256([]string{"a", "bc"}); got != "aa795aa4bbb6117911ef062e271bcb05ccfd58ea439da7d46a44e3a3fcefa790" {
			t.Errorf("ArgvSHA256(a, bc) = %s", got)
		}
		if got := ArgvSHA256(nil); got != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
			t.Errorf("ArgvSHA256 of nothing = %s", got)
		}
		if ArgvSHA256([]string{"ab", "c"}) == ArgvSHA256([]string{"a", "bc"}) {
			t.Error("[ab c] and [a bc] give one hash")
		}
	})
}
