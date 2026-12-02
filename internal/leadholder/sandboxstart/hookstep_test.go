//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
)

// ---- the fake hook ports ----

// fakeHookPorts is a HookPorts that opens nothing: it hands out fakeHookPorts
// and records the calls in the fake system's list ("HookPort.Open" and
// "HookPort.Invalidate"), so that their order against the other calls shows.
// A call fails with the error set in the fake system's fail map under its name.
type fakeHookPorts struct {
	w *world
	// folder is the folder every port reports.
	folder string
	// nilPort makes Open return no port and no error.
	nilPort bool
	// invErr is what Invalidate returns.
	invErr error
	// onOpen runs in Open, after the call is recorded.
	onOpen func()

	reqs  []HookPortRequest
	ports []*fakeHookPort
}

func newFakeHookPorts(w *world) *fakeHookPorts {
	return &fakeHookPorts{w: w, folder: w.run + "/hook/stem"}
}

func (h *fakeHookPorts) Open(ctx context.Context, req HookPortRequest) (HookPort, error) {
	if err := h.w.sys.hit("HookPort.Open"); err != nil {
		return nil, err
	}
	h.reqs = append(h.reqs, req)
	if h.onOpen != nil {
		h.onOpen()
	}
	if h.nilPort {
		return nil, nil
	}
	p := &fakeHookPort{h: h, folder: h.folder}
	h.ports = append(h.ports, p)
	return p, nil
}

// kidState is what a launched child had had done to it at one moment.
type kidState struct{ stops, closes int }

type fakeHookPort struct {
	h             *fakeHookPorts
	folder        string
	invalidations int
	// kids is the state of every launched child at each call of Invalidate.
	kids [][]kidState
}

func (p *fakeHookPort) Folder() string { return p.folder }

func (p *fakeHookPort) Invalidate() error {
	p.invalidations++
	var snap []kidState
	l := p.h.w.lch
	l.mu.Lock()
	for _, k := range l.kids {
		k.mu.Lock()
		snap = append(snap, kidState{len(k.stops), k.closes})
		k.mu.Unlock()
	}
	l.mu.Unlock()
	p.kids = append(p.kids, snap)
	if err := p.h.w.sys.hit("HookPort.Invalidate"); err != nil {
		return err
	}
	return p.h.invErr
}

var (
	_ HookPorts = (*fakeHookPorts)(nil)
	_ HookPort  = (*fakeHookPort)(nil)
)

// runHook runs the sequence against the fake host with the world's options and
// the fake hook ports.
func (w *world) runHook(h *fakeHookPorts) (Started, error) {
	w.t.Helper()
	return w.runHookCtx(context.Background(), h)
}

func (w *world) runHookCtx(ctx context.Context, h *fakeHookPorts) (Started, error) {
	w.t.Helper()
	opts := w.opts
	opts.HookPorts = h
	return RunWith(ctx, w.in, w.sys, w.lch, opts)
}

func indexOfCall(calls []string, name string) int {
	for i, c := range calls {
		if c == name {
			return i
		}
	}
	return -1
}

func countCalls(calls []string, name string) int {
	n := 0
	for _, c := range calls {
		if c == name {
			n++
		}
	}
	return n
}

// stepErr returns the refusal at a step, or fails.
func stepErr(t *testing.T, err error, step string) *StepError {
	t.Helper()
	var se *StepError
	if !errors.As(err, &se) {
		t.Fatalf("error %v is no step refusal", err)
	}
	if se.Step != step {
		t.Fatalf("refused at %s, want %s: %v", se.Step, step, err)
	}
	return se
}

// rwSources are the host folders the lead can write, from the bind table.
func rwSources(t *testing.T, w *world) []string {
	t.Helper()
	u, g := w.sys.IDs()
	pin, err := w.in.trial(u, g)
	if err != nil {
		t.Fatal(err)
	}
	binds, err := pin.Binds()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range binds {
		if b.Kind == profile.KindRwBind && b.Source != "" {
			out = append(out, b.Source)
		}
	}
	if len(out) == 0 {
		t.Fatal("the bind table has no lead-writable folder")
	}
	return out
}

// checkRefusedAtHook checks a start refused at the step hook-port by the check of
// the port: one port opened, invalidated once, nothing after the step ran,
// nothing left open.
func checkRefusedAtHook(t *testing.T, w *world, h *fakeHookPorts, st Started, err error, wantSub string) {
	t.Helper()
	se := stepErr(t, err, StepHookPort)
	if !strings.Contains(err.Error(), wantSub) {
		t.Errorf("the refusal does not say %q: %v", wantSub, err)
	}
	if st.HookPort != nil || st.Child != nil {
		t.Errorf("a refused start returned %+v", st)
	}
	if len(h.ports) != 1 || h.ports[0].invalidations != 1 {
		t.Fatalf("%d ports opened, invalidations %v: want one port, invalidated once", len(h.ports), h.ports)
	}
	calls := w.sys.callList()
	for _, later := range []string{"ResolveSources", "OpenReport", "NewCanary", "WriteSpec"} {
		if countCalls(calls, later) != 0 {
			t.Errorf("%s was called after the refusal at hook-port: %v", later, calls)
		}
	}
	if i, ok := stepIndex(se.Steps, StepHookPort); !ok || se.Steps[i].Status != StepFailed {
		t.Errorf("the step hook-port is not recorded failed: %v", se.Steps)
	}
	assertNothingOpen(t, w)
}

// refuseFolder runs a start whose port reports the folder and checks the refusal.
func refuseFolder(t *testing.T, folder func(w *world) string, wantSub string) {
	t.Helper()
	w := newWorld(t)
	h := newFakeHookPorts(w)
	h.folder = folder(w)
	st, err := w.runHook(h)
	checkRefusedAtHook(t, w, h, st, err, wantSub)
}

// fixed is a folder that does not depend on the world.
func fixed(f string) func(*world) string { return func(*world) string { return f } }

// ---- the tests ----

func TestHookStep(t *testing.T) {
	boom := errors.New("injected failure")

	t.Run("OpenErrorRefuses", func(t *testing.T) {
		w := newWorld(t)
		h := newFakeHookPorts(w)
		w.sys.fail["HookPort.Open"] = boom
		st, err := w.runHook(h)
		stepErr(t, err, StepHookPort)
		if !errors.Is(err, boom) {
			t.Errorf("the refusal does not carry the error of Open: %v", err)
		}
		if st.HookPort != nil || len(h.ports) != 0 {
			t.Errorf("a port was kept: %+v / %d", st.HookPort, len(h.ports))
		}
		if n := countCalls(w.sys.callList(), "HookPort.Invalidate"); n != 0 {
			t.Errorf("%d invalidations of a port that was never given", n)
		}
		assertNothingOpen(t, w)
	})

	t.Run("NilPortRefuses", func(t *testing.T) {
		w := newWorld(t)
		h := newFakeHookPorts(w)
		h.nilPort = true
		st, err := w.runHook(h)
		stepErr(t, err, StepHookPort)
		if !strings.Contains(err.Error(), "no port") {
			t.Errorf("the refusal does not say there was no port: %v", err)
		}
		if st.HookPort != nil || w.lch.launches() != 0 {
			t.Errorf("start %+v, launches %d", st, w.lch.launches())
		}
		if n := countCalls(w.sys.callList(), "HookPort.Invalidate"); n != 0 {
			t.Errorf("%d invalidations of a port that was never given", n)
		}
		assertNothingOpen(t, w)
	})

	t.Run("RelativeFolderRefused", func(t *testing.T) {
		refuseFolder(t, fixed("hook/stem"), "not an absolute path")
		refuseFolder(t, fixed(""), "not an absolute path")
	})

	t.Run("UncleanFolderRefused", func(t *testing.T) {
		for _, f := range []string{"/hook/stem/", "/hook//stem", "/hook/./stem", "/hook/x/../stem"} {
			refuseFolder(t, fixed(f), "not a clean path")
		}
	})

	t.Run("RootFolderRefused", func(t *testing.T) {
		refuseFolder(t, fixed("/"), "is /")
	})

	// rwFolder is the n-th lead-writable folder of a world.
	rwN := func(t *testing.T) int { return len(rwSources(t, newWorld(t))) }
	rw := func(n int, f func(src string) string) func(*world) string {
		return func(w *world) string { return f(rwSources(t, w)[n]) }
	}
	same := func(src string) string { return src }

	t.Run("FolderInLeadWritableRefused", func(t *testing.T) {
		for n := 0; n < rwN(t); n++ {
			refuseFolder(t, rw(n, same), "a folder the lead can write")
			refuseFolder(t, rw(n, func(src string) string { return src + "/hook" }), "a folder the lead can write")
		}
	})

	t.Run("FolderAboveLeadWritableRefused", func(t *testing.T) {
		for n := 0; n < rwN(t); n++ {
			refuseFolder(t, rw(n, path.Dir), "a folder the lead can write")
		}
		refuseFolder(t, func(w *world) string { return w.state }, "a folder the lead can write")
	})

	t.Run("FolderInSequenceFoldersRefused", func(t *testing.T) {
		for _, kind := range []func(root, role string) string{ReportFolder, boundFolder} {
			own := func(w *world) string { return kind(w.run, sampleRole) }
			refuseFolder(t, own, "a folder of the start sequence")
			refuseFolder(t, func(w *world) string { return own(w) + "/x" }, "a folder of the start sequence")
			refuseFolder(t, func(w *world) string { return path.Dir(own(w)) }, "a folder of the start sequence")
		}
		refuseFolder(t, func(w *world) string { return w.run }, "a folder of the start sequence")
	})

	// The failures from the step validate-config to the step resolv-conf, the
	// ones before hook-port.
	earlier := []struct {
		step string
		set  func(w *world)
	}{
		{StepValidate, func(w *world) { w.sys.fail["CheckHost"] = boom }},
		{StepValidate, func(w *world) { w.in.TimeLimitSeconds = 0 }},
		{StepVersions, func(w *world) { w.sys.versions.Errors = []string{"bwrap --version: boom"} }},
		{StepOwnClone, func(w *world) { w.sys.fail["CheckOwnClone"] = boom }},
		{StepPrepare, func(w *world) { w.sys.fail["PrepareMountPoints"] = boom }},
		{StepCheck, func(w *world) { w.sys.fail["CheckMountPoints"] = boom }},
		{StepResolv, func(w *world) { w.sys.fail["DeriveResolv"] = boom }},
		{StepResolv, func(w *world) { w.sys.fail["MakeBound"] = boom }},
		{StepResolv, func(w *world) { w.sys.fail["WriteResolv"] = boom }},
	}
	t.Run("EarlierFailureOpensNoPort", func(t *testing.T) {
		for i, c := range earlier {
			t.Run(strconv.Itoa(i)+"-"+c.step, func(t *testing.T) {
				w := newWorld(t)
				c.set(w)
				h := newFakeHookPorts(w)
				_, err := w.runHook(h)
				stepErr(t, err, c.step)
				calls := w.sys.callList()
				if countCalls(calls, "HookPort.Open") != 0 || countCalls(calls, "HookPort.Invalidate") != 0 || len(h.ports) != 0 {
					t.Errorf("a port was opened or invalidated: %v", calls)
				}
				assertNothingOpen(t, w)
			})
		}
	})

	t.Run("RefusalBeforeAnyStepOpensNoPort", func(t *testing.T) {
		// Canary inputs are refused before any step in both builds: without
		// the tag by modeGate, which takes no canary inputs, and with it by
		// the root check, which a plain world does not pass. The canary
		// refusals of a canary world are TestCanaryRefusalBeforeAnyStepOpensNoPort.
		for name, set := range map[string]func(w *world){
			"canary inputs": func(w *world) { w.in.Canary = true },
		} {
			t.Run(name, func(t *testing.T) {
				w := newWorld(t)
				set(w)
				h := newFakeHookPorts(w)
				_, err := w.runHook(h)
				var se *StepError
				if err == nil || errors.As(err, &se) {
					t.Fatalf("error %v, want a refusal before any step", err)
				}
				if !strings.Contains(err.Error(), "before any step") {
					t.Errorf("the refusal does not say it was before any step: %v", err)
				}
				if calls := w.sys.callList(); len(calls) != 0 || len(h.ports) != 0 {
					t.Errorf("calls %v, ports %d", calls, len(h.ports))
				}
				if n := w.lch.launches(); n != 0 {
					t.Errorf("%d launches", n)
				}
			})
		}
	})

	// The failures of the steps after hook-port, with the injections of
	// TestEachFailedStepRefusesTheStartWithItsName.
	later := []struct {
		step     string
		launched bool
		set      func(w *world)
	}{
		{StepResolve, false, func(w *world) { w.sys.fail["ResolveSources"] = boom }},
		{StepChannel, false, func(w *world) { w.sys.fail["OpenReport"] = boom }},
		{StepCanary, false, func(w *world) { w.sys.fail["NewCanary"] = boom }},
		{StepBuild, false, func(w *world) { w.in.AgentArgv = []string{"relative/agent"} }},
		{StepVerify, false, func(w *world) { w.in.ExpectedDigest = strings.Repeat("f", 64) }},
		{StepSpec, false, func(w *world) { w.sys.fail["WriteSpec"] = boom }},
		{StepRecheck, false, func(w *world) { w.sys.failN["CheckMountPoints#2"] = boom }},
		{StepRecheck, false, func(w *world) { w.sys.failN["ResolveSources#2"] = boom }},
		{StepRecheck, false, func(w *world) { w.sys.resolveShift = true }},
		{StepBindSources, false, func(w *world) { w.sys.bindRep = problemReport("/ataniq/agent") }},
		{StepLaunch, false, func(w *world) { w.lch.err = boom }},
		{StepReadReport, true, func(w *world) { w.sys.fail["ReadLine"] = boom }},
		{StepOutside, true, func(w *world) { w.sys.lock.held = false }},
		{StepTrailing, true, func(w *world) { w.sys.fail["Trailing"] = boom }},
		{StepCleanup, true, func(w *world) { w.sys.fail["Bound.Close"] = boom }},
	}
	t.Run("EveryLaterFailureInvalidatesOnce", func(t *testing.T) {
		for i, c := range later {
			t.Run(strconv.Itoa(i)+"-"+c.step, func(t *testing.T) {
				w := newWorld(t)
				c.set(w)
				h := newFakeHookPorts(w)
				st, err := w.runHook(h)
				se := stepErr(t, err, c.step)
				if st.HookPort != nil {
					t.Errorf("a refused start returned the port")
				}
				if i, ok := stepIndex(se.Steps, StepHookPort); !ok || se.Steps[i].Status != StepOK {
					t.Errorf("the step hook-port is not recorded ok: %v", se.Steps)
				}
				calls := w.sys.callList()
				if countCalls(calls, "HookPort.Open") != 1 || countCalls(calls, "HookPort.Invalidate") != 1 {
					t.Fatalf("opens and invalidations in %v, want one of each", calls)
				}
				if len(h.ports) != 1 || h.ports[0].invalidations != 1 {
					t.Fatalf("ports %d, invalidations %v", len(h.ports), h.ports)
				}
				inv := indexOfCall(calls, "HookPort.Invalidate")
				if c.step != StepCleanup {
					// The failure of the clean-up is the closing itself: the
					// port can only be invalidated after it (see the doc of
					// invalidateHook's caller, abort).
					for _, closing := range []string{"Channel.Close", "Bound.Close"} {
						if at := indexOfCall(calls, closing); at >= 0 && at < inv {
							t.Errorf("%s (call %d) came before the invalidation (call %d): %v", closing, at, inv, calls)
						}
					}
				}
				// The child, if there is one, had not been stopped.
				if c.launched != (len(w.lch.kids) == 1) {
					t.Fatalf("%d children, launched=%v", len(w.lch.kids), c.launched)
				}
				for _, snap := range h.ports[0].kids {
					for _, k := range snap {
						if k.stops != 0 || k.closes != 0 {
							t.Errorf("the child had been stopped %d / closed %d times when the port was invalidated", k.stops, k.closes)
						}
					}
				}
				if c.launched {
					if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
						t.Errorf("child stops %v closes %d", k.stops, k.closes)
					}
				}
				if c.step != StepCleanup {
					assertNothingOpen(t, w)
				}
			})
		}
	})

	t.Run("InvalidatedBeforeChildStop", func(t *testing.T) {
		w := newWorld(t)
		w.sys.fail["ReadLine"] = boom
		h := newFakeHookPorts(w)
		_, err := w.runHook(h)
		stepErr(t, err, StepReadReport)
		if len(w.lch.kids) != 1 || len(h.ports) != 1 || len(h.ports[0].kids) != 1 {
			t.Fatalf("children %d, ports %d", len(w.lch.kids), len(h.ports))
		}
		if snap := h.ports[0].kids[0]; len(snap) != 1 || snap[0] != (kidState{}) {
			t.Errorf("the child had %+v done to it when the port was invalidated, want nothing", snap)
		}
		if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
			t.Errorf("the child was not stopped and reaped afterwards: stops %v closes %d", k.stops, k.closes)
		}
	})

	t.Run("InterruptedAfterOpenInvalidates", func(t *testing.T) {
		w := newWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h := newFakeHookPorts(w)
		h.onOpen = cancel
		_, err := w.runHookCtx(ctx, h)
		stepErr(t, err, StepResolve)
		if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "interrupted") {
			t.Errorf("the refusal does not say the start was interrupted: %v", err)
		}
		if len(h.ports) != 1 || h.ports[0].invalidations != 1 {
			t.Fatalf("ports %d, invalidations %v", len(h.ports), h.ports)
		}
		calls := w.sys.callList()
		inv := indexOfCall(calls, "HookPort.Invalidate")
		if at := indexOfCall(calls, "Bound.Close"); at < inv {
			t.Errorf("the bound folder was closed (call %d) before the invalidation (call %d): %v", at, inv, calls)
		}
		assertNothingOpen(t, w)
	})

	t.Run("CleanupFailureInvalidates", func(t *testing.T) {
		w := newWorld(t)
		w.sys.fail["Bound.Close"] = boom
		h := newFakeHookPorts(w)
		st, err := w.runHook(h)
		stepErr(t, err, StepCleanup)
		if st.HookPort != nil {
			t.Errorf("a refused start returned the port")
		}
		if len(h.ports) != 1 || h.ports[0].invalidations != 1 {
			t.Fatalf("ports %d, invalidations %v: want the port invalidated once", len(h.ports), h.ports)
		}
		if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
			t.Errorf("child stops %v closes %d", k.stops, k.closes)
		}
		// The child was still there when the port was invalidated.
		if snap := h.ports[0].kids[0]; len(snap) != 1 || snap[0] != (kidState{}) {
			t.Errorf("the child had %+v done to it when the port was invalidated", snap)
		}
	})

	t.Run("InvalidateErrorJoinsTheReason", func(t *testing.T) {
		w := newWorld(t)
		w.sys.fail["ReadLine"] = boom
		h := newFakeHookPorts(w)
		h.invErr = errors.New("the port would not end")
		st, err := w.runHook(h)
		stepErr(t, err, StepReadReport)
		if !errors.Is(err, boom) {
			t.Errorf("the cause was replaced: %v", err)
		}
		if !strings.Contains(err.Error(), "hook port: the port would not end") {
			t.Errorf("the reason does not hold the failure of Invalidate: %v", err)
		}
		if st.HookPort != nil || st.Child != nil {
			t.Errorf("the start is not refused: %+v", st)
		}
		if len(h.ports) != 1 || h.ports[0].invalidations != 1 {
			t.Fatalf("ports %d, invalidations %v", len(h.ports), h.ports)
		}
		// The rest of the clean-up still ran.
		if k := w.lch.kids[0]; len(k.stops) != 1 || k.closes != 1 {
			t.Errorf("child stops %v closes %d", k.stops, k.closes)
		}
		assertNothingOpen(t, w)

		// A failure of Invalidate at the step's own refusal joins the reason too.
		w2 := newWorld(t)
		h2 := newFakeHookPorts(w2)
		h2.folder = "relative"
		h2.invErr = errors.New("the port would not end")
		_, err = w2.runHook(h2)
		stepErr(t, err, StepHookPort)
		if !strings.Contains(err.Error(), "not an absolute path") || !strings.Contains(err.Error(), "hook port: the port would not end") {
			t.Errorf("the reason is %v", err)
		}
	})

	t.Run("SuccessHandsThePortOver", func(t *testing.T) {
		w := newWorld(t)
		h := newFakeHookPorts(w)
		st, err := w.runHook(h)
		if err != nil {
			t.Fatal(err)
		}
		if len(h.ports) != 1 || st.HookPort != HookPort(h.ports[0]) {
			t.Fatalf("Started.HookPort %v, ports %d", st.HookPort, len(h.ports))
		}
		if p := h.ports[0]; p.invalidations != 0 {
			t.Errorf("the port the holder now owns was invalidated %d times", p.invalidations)
		}
		if i, ok := stepIndex(st.Steps, StepHookPort); !ok || st.Steps[i].Status != StepOK {
			t.Errorf("the step hook-port is not recorded ok: %v", st.Steps)
		}
		if i, ok := stepIndex(st.Steps, StepCleanup); !ok || st.Steps[i].Status != StepOK {
			t.Errorf("the step cleanup is not recorded ok: %v", st.Steps)
		}
		if len(h.reqs) != 1 {
			t.Fatalf("%d opens", len(h.reqs))
		}
		u, g := w.sys.IDs()
		wantID, err := profile.QualifiedLeadIdentity(w.in.Project, w.in.AuthorityTag)
		if err != nil {
			t.Fatal(err)
		}
		want := HookPortRequest{
			Project: w.in.Project, LayoutRole: w.in.LayoutRole, RuntimeRoot: w.in.RuntimeRoot,
			StateRoot: w.in.StateRoot, LeadIdentity: wantID, UID: u, GID: g,
		}
		if h.reqs[0] != want {
			t.Errorf("the request is %+v, want %+v", h.reqs[0], want)
		}
	})

	t.Run("DigestAndArgvUnchanged", func(t *testing.T) {
		w1 := newWorld(t)
		without, err := w1.run_()
		if err != nil {
			t.Fatal(err)
		}
		w2 := newWorld(t)
		with, err := w2.runHook(newFakeHookPorts(w2))
		if err != nil {
			t.Fatal(err)
		}
		if with.ProfileDigest != without.ProfileDigest || with.Plan.Digest != without.Plan.Digest {
			t.Errorf("digest %s with a port, %s without", with.ProfileDigest, without.ProfileDigest)
		}
		// The two worlds have their own temporary folders: compare the argument
		// vectors with the world's base path taken out.
		norm := func(w *world, argv []string) string {
			return strings.ReplaceAll(strings.Join(argv, "\x00"), w.base, "BASE")
		}
		if a, b := norm(w1, without.Plan.Argv), norm(w2, with.Plan.Argv); a != b {
			t.Errorf("argv differs with a hook port:\n%s\n%s", a, b)
		}
	})

	t.Run("SkipReasonNamesNoPort", func(t *testing.T) {
		w := newWorld(t)
		st, err := w.run_()
		if err != nil {
			t.Fatal(err)
		}
		i, ok := stepIndex(st.Steps, StepHookPort)
		if !ok {
			t.Fatalf("no step hook-port in %v", st.Steps)
		}
		rec := st.Steps[i]
		if rec.Status != StepSkipped || rec.Error != assert.EscapeDetail(SkipNoHookPorts) {
			t.Errorf("the step is %+v, want skipped with %q", rec, SkipNoHookPorts)
		}
		if !strings.Contains(SkipNoHookPorts, "gave no hook port") {
			t.Errorf("the reason does not say the holder gave no hook port: %q", SkipNoHookPorts)
		}
		if st.HookPort != nil {
			t.Errorf("Started.HookPort is %v", st.HookPort)
		}
		if n := countCalls(w.sys.callList(), "HookPort.Open"); n != 0 {
			t.Errorf("%d opens without hook ports", n)
		}
		// Options with no ports is the start of Run, here with the world's
		// record store and nothing else.
		w2 := newWorld(t)
		st2, err := RunWith(context.Background(), w2.in, w2.sys, w2.lch, Options{Records: w2.opts.Records})
		if err != nil {
			t.Fatal(err)
		}
		if st2.HookPort != nil || strings.Join(stepNames(st2.Steps), " ") != strings.Join(stepNames(st.Steps), " ") {
			t.Errorf("RunWith with zero options: %+v", st2.Steps)
		}
	})

	t.Run("NoHookportImport", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("files %v, error %v", files, err)
		}
		fset := token.NewFileSet()
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			if _, err := os.Stat(f); err != nil {
				t.Fatal(err)
			}
			af, err := parser.ParseFile(fset, f, nil, parser.ImportsOnly|parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			for _, imp := range af.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if p == "net" || strings.HasPrefix(p, "net/") || p == "ataniq/internal/leadholder/hookport" || strings.HasPrefix(p, "ataniq/internal/leadholder/hookport/") {
					t.Errorf("%s imports %s: the real port is the holder's, not this package's", f, p)
				}
			}
		}
		if checked < 10 {
			t.Errorf("only %d non-test files were read", checked)
		}
	})
}
