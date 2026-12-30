//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/inject/command"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/sendtable"
	"ataniq/internal/inject/versions"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/injectbridge"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
)

// The tests of the dev launch build's inject part (managed_inject_linux.go):
// when the launch is sendable, the rules the part applies before the fence,
// the bounded set of consumed ids, and the status. The fence's own deliverer
// (newInner) is replaced by injFake, so that "delivers" means one call to it
// with the message id and the whole text; the bridge needs a real session,
// which the full runs of the serve rig give. The runtime and the version
// come from the tested table, as the send table's tests take them.

// injFake is the fence's deliverer of a test: it records its calls and what
// newInner was given, and answers submitted.
type injFake struct {
	mu     sync.Mutex
	ids    []string
	texts  []string
	made   int
	cfg    injectbridge.Config
	mode   string
	gotSes bool
}

func (f *injFake) Deliver(_ context.Context, id, text string) wire.InjectResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids, f.texts = append(f.ids, id), append(f.texts, text)
	return wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole}
}

func (f *injFake) calls() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ids), slices.Clone(f.texts)
}

// injWithInner makes f the fence's deliverer for the test.
func injWithInner(t *testing.T, f *injFake) {
	old := newInner
	newInner = func(s *session.Session, cfg injectbridge.Config, mode string) serve.Deliverer {
		f.mu.Lock()
		f.made++
		f.cfg, f.mode, f.gotSes = cfg, mode, s != nil
		f.mu.Unlock()
		return f
	}
	t.Cleanup(func() { newInner = old })
}

// injWithSendable makes the send table take exactly key for the test.
func injWithSendable(t *testing.T, key sendtable.SendKey) {
	old := sendableFn
	sendableFn = func(k sendtable.SendKey) error {
		if k == key {
			return nil
		}
		return sendtable.Sendable(k)
	}
	t.Cleanup(func() { sendableFn = old })
}

// injModeOption is the option of the agent kit's form that carries the mode.
const injModeOption = "--permission-mode="

// injPrompt is the prompt of the tests' kit form: plain ASCII that the
// managed file takes, not starting with "-".
const injPrompt = "Do the task in your instructions now."

// injKitArgv is the agent's command line in the agent kit's form: the agent's
// path, the model, the effort, the mode, the flag, and the prompt last.
func injKitArgv(path, mode string) []string {
	return []string{path, "--model=m", "--effort=e", injModeOption + mode, "--strict-mcp-config", injPrompt}
}

// injTested is the first runtime and version of the tested table.
func injTested() versions.Entry { return versions.Tested()[0] }

// injManaged is a managed file of the golden with a start card, its agent's
// command line in the kit's form with the card's mode.
func injManaged(t *testing.T) managedprovision.Managed {
	t.Helper()
	m := goldenInputs(t)
	m.Agent.Argv = injKitArgv(m.Agent.Argv[0], m.Card.Provider.PermissionMode)
	return m
}

// injCodes records the code words of the inject part's journal lines.
type injCodes struct {
	mu    sync.Mutex
	codes []string
}

func (c *injCodes) journal(code string, _ map[string]uint64) {
	c.mu.Lock()
	c.codes = append(c.codes, code)
	c.mu.Unlock()
}

func (c *injCodes) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.codes)
}

// injEnvironment is the terminal of the inner inputs of m, and the SHA-256 of
// the environment that a key of m names: the agent's own entries as the file
// writes them, and the three variables of the terminal.
func injEnvironment(m managedprovision.Managed) (sandboxstart.Terminal, string) {
	var in struct {
		Terminal sandboxstart.Terminal `json:"terminal"`
	}
	if err := json.Unmarshal(m.Inputs, &in); err != nil {
		panic(fmt.Sprintf("the inner inputs of a test do not decode: %v", err))
	}
	env := append([]string{"LANG=" + in.Terminal.Lang, "COLORTERM=" + in.Terminal.ColorTerm, "TERM=" + in.Terminal.Term}, m.Agent.Env...)
	return in.Terminal, sendtable.EnvSHA256(env)
}

// injLaunch is the launch facts of m, with the tested runtime and version and
// the fixture's settings digest, and the send key they make.
func injLaunch(t *testing.T, m managedprovision.Managed) (partLaunch, sendtable.SendKey) {
	t.Helper()
	raw, err := managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	l, key, _ := injLaunchRaw(m, raw)
	return l, key
}

// injLaunchRaw is injLaunch of the managed file raw, whose agent and card are
// m's, with a journal that records the part's code words.
func injLaunchRaw(m managedprovision.Managed, raw []byte) (partLaunch, sendtable.SendKey, *injCodes) {
	tested := injTested()
	in := sandboxstart.Inputs{Runtime: tested.Runtime, RuntimeVersion: tested.Version, AgentArgv: slices.Clone(m.Agent.Argv)}
	in.Sources.ManagedSettingsSHA256 = sha256Hex(testSettingsBytes)
	terminal, env := injEnvironment(m)
	in.Terminal, in.AgentEnv = terminal, sandboxstart.AgentEnvOf(m.Agent.Env)
	mode := ""
	if m.Card != nil {
		mode = m.Card.Provider.PermissionMode
	}
	key := sendtable.SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: mode, SettingsSHA256: in.Sources.ManagedSettingsSHA256, AgentEnvSHA256: env}
	codes := &injCodes{}
	return partLaunch{Inputs: sandboxstart.ManagedInputs{Inputs: in, Raw: raw}, Note: func(string) {}, Journal: codes.journal}, key, codes
}

// injPrepared runs the inject part's prepare and serve steps on l, with a
// handed-over tracker and the configuration hooks, and returns the injection
// seam the serve step filled and the start step.
func injPrepared(t *testing.T, l partLaunch, tracker *osc7501.Tracker, hooks []session.OSCHook) (serve.InjectConfig, func(partStart) error) {
	t.Helper()
	captureTracker.Store(tracker)
	cfg := session.Config{OSC: hooks}
	steps, err := prepareInject(&cfg, l)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if len(cfg.OSC) != len(hooks) {
		t.Errorf("the inject part changed the hooks: %d, want %d", len(cfg.OSC), len(hooks))
	}
	var ic serve.InjectConfig
	if steps.serve != nil {
		if err := steps.serve(&ic); err != nil {
			t.Fatalf("serve: %v", err)
		}
	}
	if steps.start == nil || steps.end != nil {
		t.Error("the inject part has no start step, which writes its journal line, or has an end step")
	}
	return ic, steps.start
}

// injStarted runs the start step of a launch whose prepare gave start, as
// the seam runs it once the start was released: with l's journal and, when
// the launch is sendable, a session of its own (the fence's deliverer is the
// test's, injWithInner).
func injStarted(t *testing.T, l partLaunch, start func(partStart) error, sendable bool) {
	t.Helper()
	st := partStart{Launch: l, Stopped: make(chan struct{})}
	if sendable {
		sess, slave := partSession(t)
		defer endSession(t, sess, slave)
		st.Session = sess
	}
	if err := start(st); err != nil {
		t.Fatalf("start: %v", err)
	}
}

// injJournalLines are the inject part's lines in a journal's text.
func injJournalLines(text string) []string {
	var out []string
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "ataniq-holder: "+partStatePrefix+"inject: ") {
			out = append(out, strings.TrimSuffix(line, "\n"))
		}
	}
	return out
}

// injOn is the inject part of a sendable launch, sending on through fake with
// the channels the test holds: done for the session's Done and stopped for
// the start's Stopped.
func injOn(t *testing.T, fake *injFake) (p *injectPart, done, stopped chan struct{}) {
	t.Helper()
	l, key := injLaunch(t, injManaged(t))
	injWithSendable(t, key)
	tracker := &osc7501.Tracker{}
	ic, _ := injPrepared(t, l, tracker, []session.OSCHook{injectbridge.Hook(tracker, nil)})
	p, ok := ic.Deliverer.(*injectPart)
	if !ok || ic.TakesMessages == nil {
		t.Fatalf("a sendable launch gave the deliverer %T and the status %v", ic.Deliverer, ic.TakesMessages != nil)
	}
	done, stopped = make(chan struct{}), make(chan struct{})
	p.on(fake, done, stopped)
	return p, done, stopped
}

// injText is the whole text of a desk send of id with body.
func injText(id, body string) string {
	return command.HeaderLine(id, command.Daemon(), injectKind) + "\n" + body
}

// injRefusedWith requires the answer refused, text, nothing with detail.
func injRefusedWith(t *testing.T, got wire.InjectResult, detail string) {
	t.Helper()
	if got != injectRefused(detail) {
		t.Errorf("the answer is %+v, want refused, text, nothing: %q", got, detail)
	}
	if got.Validate() != nil || wire.CheckInjectDetail(got.Detail) != nil {
		t.Errorf("the answer %+v is not one the wire carries", got)
	}
}

// injNotNow says the answer is not-now, not-ready, nothing.
func injNotNow(r wire.InjectResult) bool {
	return r.Outcome == wire.InjectOutcomeNotNow && r.Reason == wire.InjectReasonNotReady && r.Written == wire.InjectWrittenNothing && r.Validate() == nil
}

// injRig is the capture rig of a launch whose send key the table takes in the
// test: the tested runtime and version in the inputs, and the agent's command
// line in the kit's form with the card's mode. fake is the fence's deliverer.
func injRig(t *testing.T, fake *injFake) *srig {
	t.Helper()
	r := captureRig(t, nil)
	tested := injTested()
	var key sendtable.SendKey
	r.writeInputs(func(inner map[string]any, m *managedprovision.Managed) {
		inner["runtime"], inner["runtime_version"] = tested.Runtime, tested.Version
		m.Agent.Argv = injKitArgv(m.Agent.Argv[0], m.Card.Provider.PermissionMode)
		// The rig encodes inner into the file after this function.
		written := *m
		var err error
		if written.Inputs, err = json.Marshal(inner); err != nil {
			t.Fatal(err)
		}
		_, env := injEnvironment(written)
		key = sendtable.SendKey{Runtime: tested.Runtime, Version: tested.Version, PermissionMode: m.Card.Provider.PermissionMode, SettingsSHA256: sha256Hex(testSettingsBytes), AgentEnvSHA256: env}
	})
	r.approveInputs()
	injWithSendable(t, key)
	injWithInner(t, fake)
	return r
}

// injServed is the injection seam the rig's holder gave its service.
func injServed(t *testing.T, r *srig) serve.InjectConfig {
	t.Helper()
	return r.config().InjectConfig
}

// injAwait waits, for at most 10 s, until cond holds.
func injAwait(t *testing.T, what string, cond func() bool) {
	t.Helper()
	end := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(end) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// injPartLines are the reasons of the inject part's event lines.
func injPartLines(r *srig) []string {
	var out []string
	for _, e := range r.events() {
		if e.Event == eventlog.EventState && e.State == partStatePrefix+"inject" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// TestManagedInjectPartOrder: the dev launch build has four parts, the
// capture first, then the inject part, then the interrupt part, then the
// record part, from the one init of managed_inject_linux.go; the untagged and
// the canary build hold neither that file nor a TakesMessages of the canary
// holder.
func TestManagedInjectPartOrder(t *testing.T) {
	var names []string
	for _, p := range managedParts {
		names = append(names, p.name)
	}
	if want := []string{"capture", "inject", "interrupt", "record"}; !slices.Equal(names, want) {
		t.Errorf("the dev launch build's parts are %v, want %v", names, want)
	}
	if adders := partAdders(t); !slices.Equal(adders, []string{"managed_inject_linux.go"}) {
		t.Errorf("the files that add parts are %v", adders)
	}
	for _, tags := range [][]string{nil, {"-tags", canaryTagName}} {
		if slices.Contains(goFilesOf(t, tags), "managed_inject_linux.go") {
			t.Errorf("the build with the flags %q holds the inject part", tags)
		}
	}
	b, err := os.ReadFile("canary_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("TakesMessages")) {
		t.Error("the canary holder sets TakesMessages: its status would change")
	}
}

// TestManagedInjectNotSendable: with a table that takes one key, each of the
// five parts of the key changed alone in what the start verified (the
// inputs' runtime, version, settings digest and environment, the card's mode)
// is not sendable; and so is a launch without a card, with an empty mode, with
// arguments that are not in the agent kit's form or name another mode than
// the card (the mode missing, in another word, only in the first argument,
// the two-word form), without the one status-report hook (none or two),
// without a handed-over tracker, and one under the real send table, whose one
// row names another version and another mode than the fixture's key
// (TestManagedInjectKitKeySendable has the launch it takes). TZ is no part of
// the key: another one stays sendable. The part then gives no deliverer and no status answer, so the
// handler answers disabled and the status says no. A launch that matches, its
// arguments in the kit's form, is the control. The prepare writes no journal
// line; the start step of each case writes exactly one, the word of the
// first check that refused it, or sendable. A full run with the real table
// gives its service no deliverer either.
func TestManagedInjectNotSendable(t *testing.T) {
	tracker := &osc7501.Tracker{}
	hook := injectbridge.Hook(tracker, nil)
	other := session.OSCHook{Cmd: fakePartOSC, Fn: func([]byte) ([]byte, bool) { return nil, false }}
	tested := injTested()
	var otherRuntime string
	for _, e := range versions.Tested() {
		if e.Runtime != tested.Runtime {
			otherRuntime = e.Runtime
			break
		}
	}
	if otherRuntime == "" {
		t.Fatal("the tested table has one runtime: the case of another runtime proves nothing")
	}
	for _, c := range []struct {
		name     string
		edit     func(m *managedprovision.Managed)
		raw      func(raw []byte) []byte
		inputs   func(in *sandboxstart.Inputs)
		hooks    []session.OSCHook
		noTrack  bool
		realOnly bool
		sendable bool
		reason   string
	}{
		{name: "matching", hooks: []session.OSCHook{other, hook}, sendable: true, reason: injectSendable},
		// The old rule counted a word equal to the mode after an option
		// word; that word may be the value of another option.
		{name: "the two-word form", edit: func(m *managedprovision.Managed) {
			m.Agent.Argv = []string{m.Agent.Argv[0], "--permission-mode", m.Card.Provider.PermissionMode}
		}, reason: injectBadArgv},
		// Each of the five parts of the key changed alone, in what the start
		// verified, while the table takes the unchanged key.
		{name: "another runtime", inputs: func(in *sandboxstart.Inputs) { in.Runtime = otherRuntime }, reason: injectNotInTable},
		{name: "another version", inputs: func(in *sandboxstart.Inputs) { in.RuntimeVersion = tested.Version + ".1" }, reason: injectNotInTable},
		{name: "another settings digest", inputs: func(in *sandboxstart.Inputs) { in.Sources.ManagedSettingsSHA256 = hexOf('e', 64) }, reason: injectNotInTable},
		{name: "another environment value", inputs: func(in *sandboxstart.Inputs) { in.AgentEnv[0].Value += "0" }, reason: injectNotInTable},
		{name: "an entry missing", inputs: func(in *sandboxstart.Inputs) { in.AgentEnv = in.AgentEnv[1:] }, reason: injectNotInTable},
		{name: "an entry more", inputs: func(in *sandboxstart.Inputs) {
			in.AgentEnv = append(in.AgentEnv, sandboxstart.AgentEnvOf([]string{"SAMPLE_MORE=1"})...)
		}, reason: injectNotInTable},
		{name: "another TERM", inputs: func(in *sandboxstart.Inputs) { in.Terminal.Term += "-256color" }, reason: injectNotInTable},
		{name: "another COLORTERM", inputs: func(in *sandboxstart.Inputs) { in.Terminal.ColorTerm += "x" }, reason: injectNotInTable},
		{name: "another LANG", inputs: func(in *sandboxstart.Inputs) { in.Terminal.Lang += "x" }, reason: injectNotInTable},
		{name: "another TZ", inputs: func(in *sandboxstart.Inputs) { in.Terminal.TZ += "UTC" }, sendable: true, reason: injectSendable},
		{name: "another mode on the card, also in the arguments", edit: func(m *managedprovision.Managed) {
			// The card and the kit's form agree on plan, so the grammar
			// takes the arguments, and it is the table, which takes the
			// key of the unchanged mode, that refuses the key.
			m.Card.Provider.PermissionMode = "plan"
			m.Agent.Argv = injKitArgv(m.Agent.Argv[0], "plan")
		}, reason: injectNotInTable},
		{name: "the arguments name another mode than the card", edit: func(m *managedprovision.Managed) {
			m.Agent.Argv = injKitArgv(m.Agent.Argv[0], "plan")
		}, reason: injectBadArgv},
		{name: "no card", edit: func(m *managedprovision.Managed) { m.Card = nil }, reason: injectNoCard},
		// The decode of the managed file refuses an empty mode (the card's
		// mode grammar), so the file of this case is not sendable before
		// its mode is looked at.
		{name: "an empty mode, which the managed file's decode refuses", raw: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"permission_mode":"default"`), []byte(`"permission_mode":""`), 1)
		}, reason: injectNoCard},
		{name: "a mode missing from the arguments", edit: func(m *managedprovision.Managed) { m.Agent.Argv = m.Agent.Argv[:1] }, reason: injectBadArgv},
		{name: "a mode in another word", edit: func(m *managedprovision.Managed) {
			m.Agent.Argv = []string{m.Agent.Argv[0], "--mode=" + m.Card.Provider.PermissionMode + "x"}
		}, reason: injectBadArgv},
		{name: "a mode only as the first argument", edit: func(m *managedprovision.Managed) {
			m.Agent.Argv = []string{"/agent=" + m.Card.Provider.PermissionMode}
		}, reason: injectBadArgv},
		{name: "no status-report hook", hooks: []session.OSCHook{other}, reason: injectBadHooks},
		{name: "two status-report hooks", hooks: []session.OSCHook{hook, hook}, reason: injectBadHooks},
		{name: "no tracker", noTrack: true, reason: injectNoTracker},
		{name: "the real send table", realOnly: true, reason: injectNotInTable},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := injManaged(t)
			if c.edit != nil {
				c.edit(&m)
			}
			raw, err := managedprovision.Encode(m)
			if err != nil {
				t.Fatal(err)
			}
			if c.raw != nil {
				raw = c.raw(raw)
			}
			l, key, codes := injLaunchRaw(m, raw)
			if c.inputs != nil {
				c.inputs(&l.Inputs.Inputs)
			}
			if !c.realOnly {
				// The table takes the key of the unchanged launch.
				_, want := injLaunch(t, injManaged(t))
				injWithSendable(t, want)
				if c.sendable && key != want {
					t.Fatalf("the matching launch's key %+v is not the table's %+v", key, want)
				}
			}
			hooks := c.hooks
			if hooks == nil {
				hooks = []session.OSCHook{hook}
			}
			tr := tracker
			if c.noTrack {
				tr = nil
			}
			ic, start := injPrepared(t, l, tr, hooks)
			if got := ic.Deliverer != nil; got != c.sendable {
				t.Errorf("a deliverer is given %v, want %v", got, c.sendable)
			}
			if got := ic.TakesMessages != nil; got != c.sendable {
				t.Errorf("a status answer is given %v, want %v", got, c.sendable)
			}
			if captureTracker.Load() != nil {
				t.Error("the handed-over tracker is still there for a later launch")
			}
			// The prepare writes no line; the start step, which the seam
			// runs once the start was released, writes the one line.
			if got := codes.got(); len(got) != 0 {
				t.Errorf("the prepare wrote the journal lines %q", got)
			}
			if start == nil {
				return
			}
			if c.sendable {
				injWithInner(t, &injFake{})
			}
			injStarted(t, l, start, c.sendable)
			if got := codes.got(); !slices.Equal(got, []string{c.reason}) {
				t.Errorf("the part's journal lines are %q, want the one line %q", got, c.reason)
			}
		})
	}
	t.Run("a full run with the real table", func(t *testing.T) {
		r := captureRig(t, nil)
		tested := injTested()
		r.writeInputs(func(inner map[string]any, m *managedprovision.Managed) {
			inner["runtime"], inner["runtime_version"] = tested.Runtime, tested.Version
			m.Agent.Argv = injKitArgv(m.Agent.Argv[0], m.Card.Provider.PermissionMode)
		})
		r.approveInputs()
		releasedRun(t, r)
		if ic := injServed(t, r); ic.Deliverer != nil || ic.TakesMessages != nil {
			t.Error("the real send table, which has no row for the fixture's key, gave the service a deliverer")
		}
		if got := injPartLines(r); len(got) != 0 {
			t.Errorf("the inject part's lines are %v", got)
		}
	})
}

// injKitLaunch is the launch facts of the agent kit's golden in dir: the inner
// inputs of its managed file, with the agent's arguments and environment set as
// the managed start sets them (sandboxstart.JudgeManaged). Nothing in it comes
// from the test but edit, which changes the file before it is encoded again; a
// nil edit takes the golden's own bytes.
func injKitLaunch(t *testing.T, dir string, edit func(m *managedprovision.Managed)) (partLaunch, *injCodes) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "qualification", "devlaunch", "agent-kit-self-test", dir, "lead.json"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if edit != nil {
		edit(&m)
		if raw, err = managedprovision.Encode(m); err != nil {
			t.Fatal(err)
		}
	}
	var in sandboxstart.Inputs
	if err := json.Unmarshal(m.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	in.AgentArgv, in.AgentEnv = slices.Clone(m.Agent.Argv), sandboxstart.AgentEnvOf(m.Agent.Env)
	codes := &injCodes{}
	return partLaunch{Inputs: sandboxstart.ManagedInputs{Inputs: in, Raw: raw}, Note: func(string) {}, Journal: codes.journal}, codes
}

// TestManagedInjectKitKeySendable: under the real send table the agent kit's
// provider lead is sendable, in its first start and in both forms of an update:
// the part gives a deliverer and a status answer, and its start writes the one
// word sendable. The same launch without the setting that keeps the cursor
// visible, of an older version, in the mode default on the card and in the
// arguments, or with another settings file gives none and writes
// not-sendable-table. The kit's stand-in lead, whose arguments are not a
// provider lead's, is refused before the table.
func TestManagedInjectKitKeySendable(t *testing.T) {
	provider := "golden-" + injTested().Runtime
	withoutCursor := func(m *managedprovision.Managed) {
		n := len(m.Agent.Env)
		m.Agent.Env = slices.DeleteFunc(slices.Clone(m.Agent.Env), func(kv string) bool {
			return strings.HasSuffix(kv, "_ACCESSIBILITY=1")
		})
		if len(m.Agent.Env) != n-1 {
			t.Errorf("%d entries of %d are left, want one less", len(m.Agent.Env), n)
		}
	}
	defaultMode := func(m *managedprovision.Managed) {
		old := injModeOption + m.Card.Provider.PermissionMode
		m.Card.Provider.PermissionMode = "default"
		m.Agent.Argv = slices.Clone(m.Agent.Argv)
		i := slices.Index(m.Agent.Argv, old)
		if i < 0 {
			t.Fatalf("the golden's arguments %q lack %q", m.Agent.Argv, old)
		}
		m.Agent.Argv[i] = injModeOption + "default"
	}
	for _, c := range []struct {
		name, dir string
		edit      func(m *managedprovision.Managed)
		inputs    func(in *sandboxstart.Inputs)
		want      string
	}{
		{name: "the first start", dir: provider, want: injectSendable},
		{name: "an update with a fresh start", dir: "golden-update-fresh", want: injectSendable},
		{name: "an update that continues", dir: "golden-update-continue", want: injectSendable},
		{name: "without the visible cursor", dir: provider, edit: withoutCursor, want: injectNotInTable},
		{name: "an older version", dir: provider, inputs: func(in *sandboxstart.Inputs) { in.RuntimeVersion = "2.1.325" }, want: injectNotInTable},
		{name: "the mode default", dir: provider, edit: defaultMode, want: injectNotInTable},
		{name: "another settings file", dir: provider, inputs: func(in *sandboxstart.Inputs) { in.Sources.ManagedSettingsSHA256 = hexOf('e', 64) }, want: injectNotInTable},
		{name: "the stand-in", dir: "golden", want: injectBadArgv},
	} {
		t.Run(c.name, func(t *testing.T) {
			l, codes := injKitLaunch(t, c.dir, c.edit)
			if c.inputs != nil {
				c.inputs(&l.Inputs.Inputs)
			}
			tracker := &osc7501.Tracker{}
			ic, start := injPrepared(t, l, tracker, []session.OSCHook{injectbridge.Hook(tracker, nil)})
			sendable := c.want == injectSendable
			if (ic.Deliverer != nil) != sendable || (ic.TakesMessages != nil) != sendable {
				t.Errorf("a deliverer %v and a status answer %v are given, want both %v", ic.Deliverer != nil, ic.TakesMessages != nil, sendable)
			}
			if start == nil {
				t.Fatal("the part has no start step, which writes its journal line")
			}
			injWithInner(t, &injFake{})
			injStarted(t, l, start, sendable)
			if got := codes.got(); !slices.Equal(got, []string{c.want}) {
				t.Errorf("the part's journal lines are %q, want the one line %q", got, c.want)
			}
		})
	}
}

// TestManagedInjectCheckOrder: the part's checks run in one order, card,
// arguments, tracker, status-report hook, send table, and the one journal
// line is the word of the first that refused. Each case fails two
// neighbouring checks at once, so that only the order tells which word the
// line carries, and the table takes the key of the unchanged launch in every
// case but the last two, where the real table, which has no row for the
// fixture's version and mode, refuses it. A swap of two checks fails the case of
// that pair. The words are compared with the code's constants, and each case
// writes exactly one line.
func TestManagedInjectCheckOrder(t *testing.T) {
	tracker := &osc7501.Tracker{}
	hook := injectbridge.Hook(tracker, nil)
	other := session.OSCHook{Cmd: fakePartOSC, Fn: func([]byte) ([]byte, bool) { return nil, false }}
	for _, c := range []struct {
		name    string
		edit    func(m *managedprovision.Managed)
		hooks   []session.OSCHook
		noTrack bool
		real    bool // the real send table, which refuses the key
		want    string
	}{
		{name: "no card and bad arguments: card", edit: func(m *managedprovision.Managed) {
			m.Card = nil
			m.Agent.Argv = m.Agent.Argv[:1]
		}, hooks: []session.OSCHook{hook}, want: injectNoCard},
		{name: "bad arguments and no tracker: arguments", edit: func(m *managedprovision.Managed) {
			m.Agent.Argv = m.Agent.Argv[:1]
		}, hooks: []session.OSCHook{hook}, noTrack: true, want: injectBadArgv},
		{name: "no tracker and no status-report hook: tracker", hooks: []session.OSCHook{other}, noTrack: true, want: injectNoTracker},
		{name: "two hooks and a table that refuses the key: hooks", hooks: []session.OSCHook{hook, hook}, real: true, want: injectBadHooks},
		{name: "the table alone: table", hooks: []session.OSCHook{hook}, real: true, want: injectNotInTable},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := injManaged(t)
			if c.edit != nil {
				c.edit(&m)
			}
			raw, err := managedprovision.Encode(m)
			if err != nil {
				t.Fatal(err)
			}
			l, _, codes := injLaunchRaw(m, raw)
			if !c.real {
				_, want := injLaunch(t, injManaged(t))
				injWithSendable(t, want)
			}
			tr := tracker
			if c.noTrack {
				tr = nil
			}
			ic, start := injPrepared(t, l, tr, c.hooks)
			if ic.Deliverer != nil || ic.TakesMessages != nil {
				t.Error("a refused launch gave the service a deliverer or a status answer")
			}
			if start == nil {
				t.Fatal("the part has no start step, which writes its journal line")
			}
			injStarted(t, l, start, false)
			if got := codes.got(); !slices.Equal(got, []string{c.want}) {
				t.Errorf("the part's journal lines are %q, want the one line %q", got, c.want)
			}
		})
	}
}

// TestManagedInjectJournalLine: in a full run whose holder's standard error is
// a journal socket, a refused start writes no line of the inject part, so the
// line never takes the room of the refusal line, and a started one writes
// exactly one, after the release and not before it: not-sendable-argv for the
// fixture's arguments, which are the agent's path only, and sendable for a
// matching launch.
func TestManagedInjectJournalLine(t *testing.T) {
	t.Run("a refused start", func(t *testing.T) {
		r := captureRig(t, nil)
		journal := rigJournal(t, r)
		r.start = nil // the rig's RunHolder refuses gate-silent
		r.serving()
		r.open(serve.ProvenAgreement)
		if code := r.ended(); code != exitRefuse {
			t.Errorf("exit %d, want %d", code, exitRefuse)
		}
		out := journal.text(t)
		if got := injJournalLines(out); len(got) != 0 {
			t.Errorf("a refused start wrote the inject part's lines %q; the journal holds %q", got, out)
		}
		if !strings.Contains(out, "ataniq-holder: refused: ") {
			t.Errorf("the journal holds %q, without the refusal", out)
		}
	})
	for _, c := range []struct {
		name string
		rig  func(t *testing.T) *srig
		want string
	}{
		{"a started launch that is not sendable", func(t *testing.T) *srig { return captureRig(t, nil) }, "ataniq-holder: part-inject: " + injectBadArgv},
		{"a started launch that is sendable", func(t *testing.T) *srig { return injRig(t, &injFake{}) }, "ataniq-holder: part-inject: " + injectSendable},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := c.rig(t)
			journal := rigJournal(t, r)
			r.serving()
			if got := injJournalLines(journal.text(t)); len(got) != 0 {
				t.Errorf("before the release the inject part wrote %q", got)
			}
			r.open(serve.ProvenAgreement)
			starterOf(t, r)
			injAwait(t, "the inject part's line", func() bool { return len(injJournalLines(journal.text(t))) > 0 })
			r.stillServing()
			r.slave.Close()
			if code := r.ended(); code != exitOK {
				t.Errorf("exit %d, want %d", code, exitOK)
			}
			if got := injJournalLines(journal.text(t)); !slices.Equal(got, []string{c.want}) {
				t.Errorf("the inject part's lines are %q, want the one line %q", got, c.want)
			}
		})
	}
}

// TestManagedInjectModeGrammar: the holder counts the card's mode only in the
// agent kit's own form. The argv of the kit's two goldens of a provider lead,
// the first start and the continue form, is accepted with their card's mode,
// and gives a send key with that mode; the options in another order are
// accepted too. Each change of one thing of the kit's form that the grammar
// does not allow is refused, and a launch with such arguments gives no
// deliverer, and its start writes not-sendable-argv.
func TestManagedInjectModeGrammar(t *testing.T) {
	kitGolden := func(t *testing.T, dir string) {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join("..", "..", "qualification", "devlaunch", "agent-kit-self-test", dir, "lead.json"))
		if err != nil {
			t.Fatal(err)
		}
		m, err := managedprovision.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		if m.Card == nil {
			t.Fatal("the golden has no card")
		}
		mode := m.Card.Provider.PermissionMode
		if !modeInArgv(mode, m.Agent.Argv) {
			t.Errorf("the kit's argv %q with the mode %q is refused", m.Agent.Argv, mode)
		}
		l, _, _ := injLaunchRaw(m, raw)
		key, code := injectKey(l.Inputs)
		if code != "" || key.PermissionMode != mode {
			t.Errorf("the kit's launch gives the key %+v and the word %q, want the mode %q", key, code, mode)
		}
	}
	t.Run("kit first form", func(t *testing.T) { kitGolden(t, "golden-"+injTested().Runtime) })
	t.Run("kit continue form", func(t *testing.T) { kitGolden(t, "golden-update-continue") })

	const mode = "default"
	kit := injKitArgv("/ataniq/agent/bin/agent", mode)
	if !modeInArgv(mode, kit) {
		t.Fatalf("the tests' kit form %q is refused", kit)
	}
	t.Run("the options in another order", func(t *testing.T) {
		argv := []string{kit[0], "--strict-mcp-config", "--continue", injModeOption + mode, "--effort=e", "--model=m", injPrompt}
		if !modeInArgv(mode, argv) {
			t.Errorf("%q is refused", argv)
		}
	})
	// replace is the kit's form with the argument at i replaced by with.
	replace := func(i int, with ...string) []string {
		return slices.Concat(kit[:i], with, kit[i+1:])
	}
	const modeAt, flagAt, promptAt = 3, 4, 5
	if kit[modeAt] != injModeOption+mode || kit[flagAt] != "--strict-mcp-config" || kit[promptAt] != injPrompt {
		t.Fatalf("the tests' kit form %q has moved", kit)
	}
	for _, c := range []struct {
		name string
		argv []string
	}{
		{"a bare mode word", replace(modeAt, mode)},
		{"the two-word form", replace(modeAt, "--permission-mode", mode)},
		{"the mode option twice", replace(modeAt, injModeOption+mode, injModeOption+mode)},
		{"a flag twice", replace(flagAt, "--strict-mcp-config", "--strict-mcp-config")},
		{"no mode option", replace(modeAt)},
		{"another mode in the arguments", replace(modeAt, injModeOption+"plan")},
		{"an empty mode value", replace(modeAt, injModeOption)},
		{"an empty model value", replace(1, "--model=")},
		{"an unknown option", replace(flagAt, "--strict-mcp-config", "--other=x")},
		{"an unknown flag", replace(flagAt, "--strict-mcp-config", "--other")},
		{"a second positional", replace(promptAt, "more", injPrompt)},
		{"no prompt", replace(promptAt)},
		{"only the agent path", kit[:1]},
		{"a prompt that starts with a dash", replace(promptAt, "-"+injPrompt)},
		// The managed file refuses an empty argument, so the rule is
		// called on the arguments directly.
		{"an empty prompt", replace(promptAt, "")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if modeInArgv(mode, c.argv) {
				t.Errorf("%q is accepted", c.argv)
			}
		})
	}
	t.Run("the start writes not-sendable-argv", func(t *testing.T) {
		m := injManaged(t)
		m.Agent.Argv = []string{m.Agent.Argv[0], "--permission-mode", m.Card.Provider.PermissionMode, injPrompt}
		raw, err := managedprovision.Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		l, _, codes := injLaunchRaw(m, raw)
		_, want := injLaunch(t, injManaged(t))
		injWithSendable(t, want)
		tracker := &osc7501.Tracker{}
		ic, start := injPrepared(t, l, tracker, []session.OSCHook{injectbridge.Hook(tracker, nil)})
		if ic.Deliverer != nil || ic.TakesMessages != nil {
			t.Error("arguments not in the kit's form gave a deliverer or a status answer")
		}
		if start == nil {
			t.Fatal("no start step")
		}
		injStarted(t, l, start, false)
		if got := codes.got(); !slices.Equal(got, []string{injectBadArgv}) {
			t.Errorf("the part's journal lines are %q, want the one line %q", got, injectBadArgv)
		}
	})
}

// TestManagedInjectDelivers: in a full run of a matching launch, the part's
// start makes the fence's deliverer over the session with the runtime, the
// version, the capture's tracker (a status report written on the terminal
// reaches it) and the card's mode, and a good message reaches it once, whole,
// with its message id; its answer is the answer.
func TestManagedInjectDelivers(t *testing.T) {
	fake := &injFake{}
	r := injRig(t, fake)
	r.serving()
	ic := injServed(t, r)
	if ic.Deliverer == nil || ic.TakesMessages == nil {
		t.Fatal("a matching launch gave the service no deliverer")
	}
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	injAwait(t, "sending on", ic.TakesMessages)
	r.stillServing()
	text := injText("msg-1", "first line\nsecond line, with words")
	got := ic.Deliverer.Deliver(context.Background(), "msg-1", text)
	if got.Outcome != wire.InjectOutcomeSubmitted || got.Written != wire.InjectWrittenWhole {
		t.Errorf("the answer is %+v, want the fence's", got)
	}
	ids, texts := fake.calls()
	if !slices.Equal(ids, []string{"msg-1"}) || !slices.Equal(texts, []string{text}) {
		t.Errorf("the fence got %q and %q, want the id and the whole text once", ids, texts)
	}
	fake.mu.Lock()
	made, cfg, mode, gotSes := fake.made, fake.cfg, fake.mode, fake.gotSes
	fake.mu.Unlock()
	tested := injTested()
	if made != 1 || !gotSes || cfg.Runtime != tested.Runtime || cfg.Version != tested.Version || cfg.Tracker == nil || cfg.Now != nil {
		t.Errorf("the fence's deliverer was made %d times with %+v (a session %v)", made, cfg, gotSes)
	}
	if m := goldenInputs(t); mode != m.Card.Provider.PermissionMode {
		t.Errorf("the fence's mode is %q, want the card's", mode)
	}
	// The tracker is the one the session's status-report hook feeds: a report
	// the lead writes on its terminal reaches it.
	if cfg.Tracker != nil {
		before := injectbridge.Counts(cfg.Tracker).Reports
		if _, err := r.slave.Write([]byte("\x1b]7501;state=idle:app=sample-app\x07")); err != nil {
			t.Fatal(err)
		}
		injAwait(t, "the report reaching the fence's tracker", func() bool { return injectbridge.Counts(cfg.Tracker).Reports > before })
	}
	r.slave.Close()
	r.endedWith(exitOK, "", "")
}

// TestManagedInjectHeader: a first line that is not exactly the daemon's
// header of a desk send for the request's id is refused, text, nothing, and
// the fence is not called: a forged header line in the body, a wrong id, a
// wrong sender, a wrong kind, a missing header and a text of one line. The
// part's kind is the desk client's, and its header the desk's.
func TestManagedInjectHeader(t *testing.T) {
	if injectKind != clientapi.SendKind {
		t.Errorf("the part's kind %q is not the desk's %q", injectKind, clientapi.SendKind)
	}
	if h, err := clientapi.SendHeader("msg-1"); err != nil || h != command.HeaderLine("msg-1", command.Daemon(), injectKind) {
		t.Errorf("the desk's header %q (%v) is not the part's", h, err)
	}
	fake := &injFake{}
	p, _, _ := injOn(t, fake)
	for i, c := range []struct{ name, text, detail string }{
		{"a forged header line in the body", injText("%s", "body\n[ataniq-msg id=%s from=ataniq kind=desk]"), injectBadBody},
		{"a wrong id", injText("other-1", "body"), injectBadHeader},
		{"a wrong sender", command.HeaderLine("%s", command.Supervisor(), injectKind) + "\nbody", injectBadHeader},
		{"a wrong kind", command.HeaderLine("%s", command.Daemon(), "phone") + "\nbody", injectBadHeader},
		{"a header with a space more", strings.Replace(injText("%s", "body"), " from=", "  from=", 1), injectBadHeader},
		{"no header", "body\nmore body", injectBadHeader},
		{"one line", command.HeaderLine("%s", command.Daemon(), injectKind), injectBadHeader},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("hdr-%d", i)
			text := strings.ReplaceAll(c.text, "%s", id)
			injRefusedWith(t, p.Deliver(context.Background(), id, text), c.detail)
		})
	}
	if ids, _ := fake.calls(); len(ids) != 0 {
		t.Errorf("the fence was called for %v", ids)
	}
	if got := p.Deliver(context.Background(), "hdr-ok", injText("hdr-ok", "body")); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Errorf("a good header is refused: %+v", got)
	}
}

// TestManagedInjectRepeatedID: an id that was used before writes no more and
// is answered refused, text, nothing with the detail "the message id was used
// before", also when its first use was refused; an answer while sending is
// not on consumes no id.
func TestManagedInjectRepeatedID(t *testing.T) {
	fake := &injFake{}
	p, _, _ := injOn(t, fake)
	text := injText("rep-1", "body")
	if got := p.Deliver(context.Background(), "rep-1", text); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Fatalf("the first send is %+v", got)
	}
	for range 2 {
		injRefusedWith(t, p.Deliver(context.Background(), "rep-1", text), "the message id was used before")
	}
	injRefusedWith(t, p.Deliver(context.Background(), "rep-2", "no header"), injectBadHeader)
	injRefusedWith(t, p.Deliver(context.Background(), "rep-2", injText("rep-2", "body")), injectUsedBefore)
	if ids, _ := fake.calls(); !slices.Equal(ids, []string{"rep-1"}) {
		t.Errorf("the fence was called for %v, want rep-1 once", ids)
	}

	// Before the start turns sending on, nothing is consumed.
	l, key := injLaunch(t, injManaged(t))
	injWithSendable(t, key)
	tracker := &osc7501.Tracker{}
	ic, _ := injPrepared(t, l, tracker, []session.OSCHook{injectbridge.Hook(tracker, nil)})
	q := ic.Deliverer.(*injectPart)
	if got := q.Deliver(context.Background(), "rep-3", injText("rep-3", "body")); !injNotNow(got) {
		t.Errorf("a send before the start is %+v, want not-now, not-ready, nothing", got)
	}
	other := &injFake{}
	q.on(other, make(chan struct{}), make(chan struct{}))
	if got := q.Deliver(context.Background(), "rep-3", injText("rep-3", "body")); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Errorf("the id of a send before the start was consumed: %+v", got)
	}
}

// TestManagedInjectEviction: the part keeps the newest injectIDsKept ids of
// its launch; the next id evicts the oldest, and nothing else.
func TestManagedInjectEviction(t *testing.T) {
	if injectIDsKept != 1024 {
		t.Errorf("the part keeps %d ids, want 1024", injectIDsKept)
	}
	fake := &injFake{}
	p, _, _ := injOn(t, fake)
	id := func(i int) string { return fmt.Sprintf("ev-%d", i) }
	for i := range injectIDsKept + 1 {
		if got := p.Deliver(context.Background(), id(i), injText(id(i), "body")); got.Outcome != wire.InjectOutcomeSubmitted {
			t.Fatalf("send %d is %+v", i, got)
		}
	}
	for i := 1; i <= injectIDsKept; i++ {
		if got := p.Deliver(context.Background(), id(i), injText(id(i), "body")); got != injectRefused(injectUsedBefore) {
			t.Fatalf("the kept id %d is answered %+v", i, got)
		}
	}
	if got := p.Deliver(context.Background(), id(0), injText(id(0), "body")); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Errorf("the oldest id was not evicted: %+v", got)
	}
	if ids, _ := fake.calls(); len(ids) != injectIDsKept+2 {
		t.Errorf("the fence was called %d times, want %d", len(ids), injectIDsKept+2)
	}
	if got := p.Deliver(context.Background(), id(1), injText(id(1), "body")); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Errorf("the oldest's second send did not evict the next oldest: %+v", got)
	}
}

// TestManagedInjectText: a body with a character that draws nothing (a
// variation selector, a Hangul filler, the combining grapheme joiner, a
// Khmer inherent vowel), which the wire's own check of a text accepts, is
// refused, text, nothing, with a detail that names none of it; so is a body
// the library's body rule refuses. A plain body of several lines is the
// control.
func TestManagedInjectText(t *testing.T) {
	fake := &injFake{}
	p, _, _ := injOn(t, fake)
	for i, c := range []struct{ name, body, detail string }{
		{"an emoji presentation selector", "go \u2764\ufe0f", injectBlankChar},
		{"a variation selector supplement", "go \U000E0100", injectBlankChar},
		{"a Hangul filler", "go \u3164 on", injectBlankChar},
		{"a Hangul choseong filler", "\u115f", injectBlankChar},
		{"the combining grapheme joiner", "go\u034f on", injectBlankChar},
		{"a Khmer inherent vowel", "go\u17b4", injectBlankChar},
		{"a tab", "go\ton", injectBadBody},
		{"an empty body", " \n", injectBadBody},
		{"a forged marker", "see ATANIQ MSG", injectBadBody},
	} {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("txt-%d", i)
			text := injText(id, c.body)
			if c.detail == injectBlankChar && wire.CheckInjectText(text) != nil {
				t.Fatalf("the wire refuses the text already: the case proves nothing")
			}
			got := p.Deliver(context.Background(), id, text)
			injRefusedWith(t, got, c.detail)
			if strings.Contains(got.Detail, "U+") {
				t.Errorf("the detail names a code point: %q", got.Detail)
			}
		})
	}
	if ids, _ := fake.calls(); len(ids) != 0 {
		t.Errorf("the fence was called for %v", ids)
	}
	body := "first line\n  second line: with signs ?!/@#\nthird"
	if got := p.Deliver(context.Background(), "txt-ok", injText("txt-ok", body)); got.Outcome != wire.InjectOutcomeSubmitted {
		t.Errorf("a plain body is refused: %+v", got)
	}
}

// TestManagedInjectStatus: the status says yes only while the key matched,
// the start turned sending on, the start was not judged unsuccessful and the
// session is not done; while it says no, the deliverer writes nothing and
// answers not-now, not-ready, nothing. A full run shows it before the start,
// while the lead runs and after the session's end.
func TestManagedInjectStatus(t *testing.T) {
	t.Run("the part", func(t *testing.T) {
		fake := &injFake{}
		l, key := injLaunch(t, injManaged(t))
		injWithSendable(t, key)
		tracker := &osc7501.Tracker{}
		ic, _ := injPrepared(t, l, tracker, []session.OSCHook{injectbridge.Hook(tracker, nil)})
		p := ic.Deliverer.(*injectPart)
		if ic.TakesMessages() {
			t.Error("the status says yes before the start")
		}
		done, stopped := make(chan struct{}), make(chan struct{})
		p.on(fake, done, stopped)
		if !ic.TakesMessages() {
			t.Error("the status says no while sending is on")
		}
		close(done)
		if ic.TakesMessages() || !injNotNow(p.Deliver(context.Background(), "st-1", injText("st-1", "body"))) {
			t.Error("the part takes messages after the session is done")
		}
		p.on(fake, make(chan struct{}), stopped)
		close(stopped)
		if ic.TakesMessages() || !injNotNow(p.Deliver(context.Background(), "st-2", injText("st-2", "body"))) {
			t.Error("the part takes messages after its start was judged unsuccessful")
		}
		if ids, _ := fake.calls(); len(ids) != 0 {
			t.Errorf("the fence was called for %v", ids)
		}
	})
	t.Run("a full run", func(t *testing.T) {
		fake := &injFake{}
		r := injRig(t, fake)
		r.serving()
		ic := injServed(t, r)
		if ic.TakesMessages == nil || ic.TakesMessages() {
			t.Fatal("the status says yes before the start, or has no answer")
		}
		r.open(serve.ProvenAgreement)
		starterOf(t, r)
		injAwait(t, "sending on", ic.TakesMessages)
		r.slave.Close()
		r.endedWith(exitOK, "", "")
		if ic.TakesMessages() {
			t.Error("the status says yes after the session's end")
		}
		if got := ic.Deliverer.Deliver(context.Background(), "st-3", injText("st-3", "body")); !injNotNow(got) {
			t.Errorf("a send after the end is %+v", got)
		}
		if ids, _ := fake.calls(); len(ids) != 0 {
			t.Errorf("the fence was called for %v", ids)
		}
	})
}

// TestManagedInjectLateStart: a start step that outlasts the seam's wait and
// then finishes, turning sending on, takes no message: the seam closed its
// Stopped, so the deliverer writes nothing and answers not-now, not-ready,
// nothing, and the status says no, while the lead still runs.
func TestManagedInjectLateStart(t *testing.T) {
	fake := &injFake{}
	r := injRig(t, fake)
	startStepWait(r, 20*time.Millisecond)
	finished := make(chan struct{})
	withParts(t, managedParts[0], managedPart{name: "inject", prepare: func(cfg *session.Config, l partLaunch) (partSteps, error) {
		steps, err := prepareInject(cfg, l)
		if steps.start == nil {
			return steps, err
		}
		start := steps.start
		steps.start = func(st partStart) error {
			defer close(finished)
			// The step outlasts the wait: it goes on once the seam has
			// judged it late.
			select {
			case <-st.Stopped:
			case <-time.After(10 * time.Second):
			}
			return start(st)
		}
		return steps, err
	}})
	r.serving()
	ic := injServed(t, r)
	if ic.Deliverer == nil {
		t.Fatal("a matching launch gave the service no deliverer")
	}
	r.open(serve.ProvenAgreement)
	starterOf(t, r)
	select {
	case <-finished:
	case <-time.After(20 * time.Second):
		t.Fatal("the late start did not finish")
	}
	r.stillServing()
	fake.mu.Lock()
	made := fake.made
	fake.mu.Unlock()
	if made != 1 {
		t.Fatalf("the late start made the fence's deliverer %d times, want once", made)
	}
	if ic.TakesMessages() {
		t.Error("the status says yes after a late start")
	}
	if got := ic.Deliverer.Deliver(context.Background(), "late-1", injText("late-1", "body")); !injNotNow(got) {
		t.Errorf("a send after a late start is %+v", got)
	}
	if ids, _ := fake.calls(); len(ids) != 0 {
		t.Errorf("the fence was called for %v", ids)
	}
	r.slave.Close()
	r.endedWith(exitOK, "", "")
	if got, want := injPartLines(r), []string{"start-" + partLate}; !slices.Equal(got, want) {
		t.Errorf("the inject part's lines are %v, want %q", got, want)
	}
}
