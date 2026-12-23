//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homegate"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/managedprovision"
)

// sampleInputs is the agent kit's golden inputs file, a stand-in lead's.
func sampleInputs(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../qualification/devlaunch/agent-kit-self-test/golden/lead.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Use the production file and stamp readers with a private ownership root.
func provisionSample(t *testing.T, x *mrRun) []byte {
	t.Helper()
	raw := sampleInputs(t)
	rule := managedprovision.Rule{Root: t.TempDir(), Owner: uint32(os.Getuid())}
	x.cfg.inputsRule = &rule
	x.cfg.SandboxInputs = hostlayout.Current().SandboxInputs
	provisionDefineProject(t, x, "sample", raw)
	return raw
}

func provisionDefineProject(t *testing.T, x *mrRun, project string, raw []byte) {
	t.Helper()
	dir := filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, project)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lead.provisioned"), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func defineSample(t *testing.T, m *managedDaemon, want string) {
	t.Helper()
	var res AdminDefined
	if err := adCall(t, m.admin, AdminDefine, AdminDefineParams{"sample"}, &res); err != nil || res.Outcome != want {
		t.Fatalf("define sample: %q %v, want %q", res.Outcome, err, want)
	}
}

// defineFixture is a composed daemon whose home holds the sample lead and
// whose inputs file is the agent kit's golden, not yet defined.
func defineFixture(t *testing.T) (*mrRun, *managedDaemon) {
	t.Helper()
	r := newMRRig(t)
	x := newMRRun(t, r)
	provisionSample(t, x)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
	w := &mrWitness{}
	w.sess.SessionKeyID, w.sess.Fence = x.home.session()
	x.cfg.Home.Witness = w
	return x, composeDeskFixture(t, x)
}

func refuseDefine(t *testing.T, x *mrRun, m *managedDaemon, project, code string) {
	t.Helper()
	before := x.log.String()
	err := adCall(t, m.admin, AdminDefine, AdminDefineParams{project}, &AdminDefined{})
	log := strings.TrimPrefix(x.log.String(), before)
	if adWord(err) != "define-refused" || strings.Count(log, "\n") != 1 || !strings.HasSuffix(log, "managed define: refused "+code+"\n") {
		t.Fatalf("define: %v, journal %q", err, log)
	}
}

// sampleRuntime is the runtime and version of the golden's inputs object.
const sampleRuntime = `"runtime":"claude","runtime_version":"2.1.325"`

// provisionEdited writes the sample's inputs file with an edit of its members.
func provisionEdited(t *testing.T, x *mrRun, edit func(*managedprovision.Managed)) []byte {
	t.Helper()
	m, err := managedprovision.Decode(sampleInputs(t))
	if err != nil {
		t.Fatal(err)
	}
	edit(&m)
	raw, err := managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	provisionDefineProject(t, x, "sample", raw)
	return raw
}

// provisionWords rewrites the sample's inputs file with the card's class, name,
// build and permission mode and the runtime members of the inputs object. The
// agent's one argument carries the card's mode.
func provisionWords(t *testing.T, x *mrRun, class, name, build, mode, runtime string) []byte {
	t.Helper()
	return provisionEdited(t, x, func(m *managedprovision.Managed) {
		if !bytes.Contains(m.Inputs, []byte(sampleRuntime)) {
			t.Fatal("the golden's runtime members moved")
		}
		p := &m.Card.Provider
		p.Class, p.Name, p.Build, p.PermissionMode = class, name, build, mode
		m.Inputs = bytes.Replace(m.Inputs, []byte(sampleRuntime), []byte(runtime), 1)
		m.Agent.Argv = append(m.Agent.Argv, "--sample-mode="+mode)
	})
}

// provisionArgs is a truthful provider lead's file with the mode plan on its
// card and the arguments args.
func provisionArgs(t *testing.T, x *mrRun, args ...string) []byte {
	t.Helper()
	return provisionEdited(t, x, func(m *managedprovision.Managed) {
		p := &m.Card.Provider
		p.Class, p.Name, p.Build, p.PermissionMode = "plan", "claude", "2.1.325", "plan"
		m.Agent.Argv = append(m.Agent.Argv, args...)
	})
}

// standInEdits each take one part of the kit's stand-in shape away.
var standInEdits = map[string]func(*managedprovision.Managed){
	"another name": func(m *managedprovision.Managed) { m.Card.Provider.Name = "claude" },
	"another mode": func(m *managedprovision.Managed) { m.Card.Provider.PermissionMode = "plan" },
	"an argument": func(m *managedprovision.Managed) {
		m.Agent.Argv = append(m.Agent.Argv, "--permission-mode=bypassPermissions")
	},
	"an environment":          func(m *managedprovision.Managed) { m.Agent.Env = []string{"SAMPLE_MODE=1"} },
	"another agent's hash":    func(m *managedprovision.Managed) { m.Agent.SHA256 = strings.Repeat("ab", 32) },
	"another agent's file":    func(m *managedprovision.Managed) { m.Agent.Argv[0] = "/ataniq/agent/claude" },
	"a build without a hash":  func(m *managedprovision.Managed) { m.Card.Provider.Build = "ataniq-canary-standin" },
	"a build without a file":  func(m *managedprovision.Managed) { m.Card.Provider.Build = "sha256:" + m.Agent.SHA256 },
	"a build with more words": func(m *managedprovision.Managed) { m.Card.Provider.Build += " " },
}

func sampleRequested(t *testing.T, m *managedDaemon) leadregistry.Requested {
	t.Helper()
	e, err := m.reg.Get(mrRole(t, "sample"))
	if err != nil {
		t.Fatal(err)
	}
	return e.Requested
}

// standInDigest is the profile digest of the stand-in leads that are already
// registered.
const standInDigest = "061942f7f88e9e6d6f5ebc84625345f962ac9541daa8e61016794f6ff6f24463"

func TestManagedDefineProfile(t *testing.T) {
	setup := func(t *testing.T) (*mrRun, *managedDaemon) {
		t.Helper()
		x, m := defineFixture(t)
		if err := m.home.LaunchCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
		return x, m
	}
	t.Run("StandInDigest", func(t *testing.T) {
		if got := devStandInRequested().Digest(); got != standInDigest {
			t.Fatalf("stand-in digest %s, want %s", got, standInDigest)
		}
	})
	t.Run("FromTheFile", func(t *testing.T) {
		provider := func(p leadregistry.Provider, version, mode string) leadregistry.Requested {
			return leadregistry.Requested{Provider: p, Version: version, Model: "in-definition", Effort: "in-definition",
				PermissionMode: mode, AccessMode: "workspace"}
		}
		for _, c := range []struct {
			name, class, card, build, mode, runtime string
			want                                    leadregistry.Requested
		}{
			{"ask", "ask", "claude", "2.1.325", "manual", sampleRuntime, provider("claude", "2.1.325", "manual")},
			{"plan", "plan", "claude", "2.1.325", "plan", sampleRuntime, provider("claude", "2.1.325", "plan")},
			{"accept-edits", "accept-edits", "claude", "2.1.325", "acceptEdits", sampleRuntime, provider("claude", "2.1.325", "acceptEdits")},
			{"codex", "ask", "codex", "0.99.1", "default", `"runtime":"codex","runtime_version":"0.99.1"`, provider("codex", "0.99.1", "default")},
		} {
			t.Run(c.name, func(t *testing.T) {
				x, m := setup(t)
				provisionWords(t, x, c.class, c.card, c.build, c.mode, c.runtime)
				defineSample(t, m, "defined")
				if got := sampleRequested(t, m); got != c.want {
					t.Fatalf("recorded %+v, want %+v", got, c.want)
				}
				defineSample(t, m, "unchanged")
			})
		}
	})
	t.Run("ModeInTheArguments", func(t *testing.T) {
		x, m := setup(t)
		for _, args := range [][]string{
			nil,
			{"--permission-mode=bypassPermissions"},
			{"--permission-mode", "bypassPermissions"},
			{"--permission-mode=Plan"},
			{"--permission-mode=planned"},
			{"--permission-mode=myplan"},
			{"--plan"},
			{"--permission-mode=", "--model=sample"},
		} {
			provisionArgs(t, x, args...)
			refuseDefine(t, x, m, "sample", "card-mode")
		}
		// The agent's own path is not an argument.
		provisionEdited(t, x, func(m *managedprovision.Managed) {
			p := &m.Card.Provider
			p.Class, p.Name, p.Build, p.PermissionMode = "plan", "claude", "2.1.325", "plan"
			m.Agent.Argv = []string{"/ataniq/agent/x=plan"}
		})
		refuseDefine(t, x, m, "sample", "card-mode")
		outcome := "defined"
		for _, args := range [][]string{
			{"--permission-mode=plan"},
			{"--permission-mode", "plan"},
			{"--model=sample", "--permission-mode=plan", "--verbose"},
		} {
			provisionArgs(t, x, args...)
			defineSample(t, m, outcome)
			outcome = "unchanged"
		}
	})
	// The kit's own golden is the stand-in's one shape.
	t.Run("StandInOfTheKit", func(t *testing.T) {
		x, m := setup(t)
		provisionDefineProject(t, x, "sample", sampleInputs(t))
		defineSample(t, m, "defined")
		if got := sampleRequested(t, m); got != devStandInRequested() || got.Digest() != standInDigest {
			t.Fatalf("recorded %+v", got)
		}
	})
	// The kit's golden of a provider lead, as the kit writes it.
	t.Run("ProviderOfTheKit", func(t *testing.T) {
		x, m := setup(t)
		raw, err := os.ReadFile("../../qualification/devlaunch/agent-kit-self-test/golden-claude/lead.json")
		if err != nil {
			t.Fatal(err)
		}
		provisionDefineProject(t, x, "sample", raw)
		defineSample(t, m, "defined")
		want := leadregistry.Requested{Provider: "claude", Version: "2.1.351", Model: "in-definition", Effort: "in-definition",
			PermissionMode: "acceptEdits", AccessMode: "workspace"}
		if got := sampleRequested(t, m); got != want {
			t.Fatalf("recorded %+v, want %+v", got, want)
		}
	})
	t.Run("StandInOfAnotherShape", func(t *testing.T) {
		x, m := setup(t)
		for name, edit := range standInEdits {
			t.Run(name, func(t *testing.T) {
				provisionEdited(t, x, edit)
				refuseDefine(t, x, m, "sample", "card-provider")
			})
		}
		t.Run("provider words", func(t *testing.T) {
			provisionWords(t, x, "stand-in", "claude", "2.1.325", "plan", sampleRuntime)
			refuseDefine(t, x, m, "sample", "card-provider")
		})
	})
	t.Run("ChangedFileUpdates", func(t *testing.T) {
		x, m := setup(t)
		defineSample(t, m, "defined")
		provisionWords(t, x, "plan", "claude", "2.1.325", "plan", sampleRuntime)
		defineSample(t, m, "updated")
		if got := sampleRequested(t, m); got.Version != "2.1.325" || got.PermissionMode != "plan" {
			t.Fatalf("recorded %+v", got)
		}
		provisionDefineProject(t, x, "sample", sampleInputs(t))
		defineSample(t, m, "updated")
		if got := sampleRequested(t, m).Digest(); got != standInDigest {
			t.Fatalf("back to the stand-in: digest %s", got)
		}
	})
	t.Run("Refusals", func(t *testing.T) {
		x, m := setup(t)
		const v1 = `"runtime":"claude","runtime_version":"1"`
		for _, c := range []struct{ class, name, build, runtime, code string }{
			// Each of these but its class is a truthful provider lead.
			{"no-prompt", "claude", "2.1.325", sampleRuntime, "card-class"},
			{"bypass", "claude", "2.1.325", sampleRuntime, "card-class"},
			{"provider", "claude", "2.1.325", sampleRuntime, "card-class"},
			{"standin", "claude", "2.1.325", sampleRuntime, "card-class"},
			{"acceptedits", "claude", "2.1.325", sampleRuntime, "card-class"},
			{"plan", "other", "1", `"runtime":"other","runtime_version":"1"`, "provider-refused"},
			{"plan", "claude", "1", `"runtime":"","runtime_version":"1"`, "provider-refused"},
			{"plan", "claude", "1", `"runtime":"claude"`, "inputs-runtime"},
			{"plan", "claude", "1", `"Runtime":"claude","runtime_version":"1"`, "inputs-runtime"},
			{"plan", "claude", "1", `"runtime":null,"runtime_version":"1"`, "inputs-runtime"},
			{"plan", "claude", "1", `"runtime":"claude","runtime_version":1`, "inputs-runtime"},
			// The card names another provider or build than the inputs start.
			{"plan", "claude", "1", `"runtime":"codex","runtime_version":"1"`, "card-provider"},
			{"plan", "codex", "1", v1, "card-provider"},
			{"plan", "standin", "1", v1, "card-provider"},
			{"ask", "codex", "1", v1, "card-provider"},
			{"accept-edits", "codex", "1", v1, "card-provider"},
			{"plan", "claude", "2", v1, "card-provider"},
			{"plan", "claude", "1.0", v1, "card-provider"},
			{"plan", "claude", "1 ", v1, "card-provider"},
			{"plan", "claude", "claude 1", v1, "card-provider"},
			{"plan", "claude", "1", `"runtime":"claude","runtime_version":""`, "card-provider"},
			{"plan", "claude", "1", `"runtime":"claude","runtime_version":"1\n"`, "card-provider"},
		} {
			provisionWords(t, x, c.class, c.name, c.build, "plan", c.runtime)
			refuseDefine(t, x, m, "sample", c.code)
		}
		if _, err := m.reg.Get(mrRole(t, "sample")); !errors.Is(err, leadregistry.ErrNoRole) {
			t.Fatalf("a refused define left a role: %v", err)
		}
	})
	t.Run("BadModeWords", func(t *testing.T) {
		x, m := setup(t)
		good := provisionWords(t, x, "plan", "claude", "2.1.325", "plan", sampleRuntime)
		// The file's grammar refuses these before define reads the mode.
		for _, mode := range []string{"", "accept_edits", "a b", strings.Repeat("a", 33)} {
			raw := bytes.Replace(good, []byte(`"permission_mode":"plan"`), []byte(`"permission_mode":"`+mode+`"`), 1)
			if bytes.Equal(raw, good) {
				t.Fatal("the mode was not replaced")
			}
			provisionDefineProject(t, x, "sample", raw)
			refuseDefine(t, x, m, "sample", "inputs-invalid")
		}
		// The registry's rules judge whatever the file's reader lets through.
		bad := devStandInRequested()
		bad.PermissionMode = ""
		a := leadregistry.Assignment{Head: x.r.head("sample"), PublicDigest: mrHex("1d2c3b4a"),
			Ledger: leadregistry.LedgerRef{Digest: mrHex("9a8b7c6d"), LedgerID: mrLedger, Sequence: 5}}
		if _, err := m.publishDefinition(mrRole(t, "sample"), bad, a); err == nil || err.Error() != "profile-refused" {
			t.Fatalf("an empty mode at the registry: %v", err)
		}
	})
	t.Run("NoCard", func(t *testing.T) {
		x, m := setup(t)
		in, err := managedprovision.Decode(sampleInputs(t))
		if err != nil {
			t.Fatal(err)
		}
		in.Card, in.Skills = nil, nil
		raw, err := managedprovision.Encode(in)
		if err != nil {
			t.Fatal(err)
		}
		provisionDefineProject(t, x, "sample", raw)
		refuseDefine(t, x, m, "sample", "start-facts-absent")
	})
}

// The desk's start request makes the card, through the composed planner.
func TestStartCardComparesTheRecord(t *testing.T) {
	setup := func(t *testing.T, define func(r *mrRig)) (*mrRun, *startFixture) {
		t.Helper()
		r := newControlRig(t)
		if define != nil {
			define(r)
		}
		x := newMRRun(t, r)
		provisionSample(t, x)
		f := newStartHarness(t, x)
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
		f.compose(t)
		return x, f
	}
	refused := func(t *testing.T, x *mrRun, f *startFixture, code string) {
		t.Helper()
		before := x.log.String()
		if r := f.request(); r.OK {
			t.Fatalf("a card was made: %+v", r)
		}
		if log := strings.TrimPrefix(x.log.String(), before); !strings.Contains(log, "start plan of sample/lead: refused "+code+"\n") {
			t.Fatalf("journal %q, want %q", log, code)
		}
	}
	const again = "record-differs, run define again"
	t.Run("ChangedFileNeedsANewDefine", func(t *testing.T) {
		x, f := setup(t, nil)
		provisionWords(t, x, "plan", "claude", "2.1.325", "plan", sampleRuntime)
		defineSample(t, f.m, "defined")
		f.openWindow(t, "sample")
		for _, w := range [][4]string{
			{"claude", "2.1.325", "default", sampleRuntime},
			{"claude", "2.1.326", "plan", `"runtime":"claude","runtime_version":"2.1.326"`},
			{"codex", "2.1.325", "plan", `"runtime":"codex","runtime_version":"2.1.325"`},
		} {
			provisionWords(t, x, "plan", w[0], w[1], w[2], w[3])
			refused(t, x, f, again)
		}
		provisionWords(t, x, "no-prompt", "claude", "2.1.325", "plan", sampleRuntime)
		refused(t, x, f, "card-class")
		provisionDefineProject(t, x, "sample", sampleInputs(t))
		refused(t, x, f, again)

		raw := provisionWords(t, x, "ask", "claude", "2.1.325", "default", sampleRuntime)
		refused(t, x, f, again)
		defineSample(t, f.m, "updated")
		card, _ := f.pendingStartCard(f.card())
		if card.Start.ProfileDigest != sampleRequested(t, f.m).Digest() || card.Start.Definition.SHA256 != managedprovision.Digest(raw) {
			t.Fatalf("card %+v", card.Start)
		}
	})
	// The record a define would make of the changed file is the lead's own in
	// every case below, so the journal's code shows that a rule on the card's
	// words refused, and not the comparison of the records.
	provider := func(t *testing.T, x *mrRun) {
		t.Helper()
		provisionWords(t, x, "accept-edits", "claude", "2.1.325", "acceptEdits", sampleRuntime)
	}
	standIn := func(t *testing.T, x *mrRun) {
		t.Helper()
		provisionDefineProject(t, x, "sample", sampleInputs(t))
	}
	type untrueCard struct {
		name, code       string
		truthful, change func(*testing.T, *mrRun)
		shown            [4]string // the truthful card's name, build, mode and class
	}
	providerShown := [4]string{"claude", "2.1.325", "acceptEdits", "accept-edits"}
	cases := []untrueCard{
		{"name", "card-provider", provider, func(t *testing.T, x *mrRun) {
			provisionWords(t, x, "accept-edits", "codex", "2.1.325", "acceptEdits", sampleRuntime)
		}, providerShown},
		{"build", "card-provider", provider, func(t *testing.T, x *mrRun) {
			provisionWords(t, x, "accept-edits", "claude", "2.1.326", "acceptEdits", sampleRuntime)
		}, providerShown},
	}
	plan := func(t *testing.T, x *mrRun) { provisionArgs(t, x, "--permission-mode=plan") }
	planShown := [4]string{"claude", "2.1.325", "plan", "plan"}
	cases = append(cases,
		untrueCard{"another mode in the arguments", "card-mode", plan,
			func(t *testing.T, x *mrRun) { provisionArgs(t, x, "--permission-mode=bypassPermissions") }, planShown},
		untrueCard{"no mode in the arguments", "card-mode", plan,
			func(t *testing.T, x *mrRun) { provisionArgs(t, x) }, planShown})
	for name, edit := range standInEdits {
		cases = append(cases, untrueCard{"stand-in with " + name, "card-provider", standIn,
			func(t *testing.T, x *mrRun) { provisionEdited(t, x, edit) },
			[4]string{"standin", "ataniq-canary-standin sha256:bd2566bb70eeb7b525c14247b83f80e8457f1a344dc71dbd9dd67ae81e83a39c", "none", "stand-in"}})
	}
	for _, c := range cases {
		cardLine := "start plan of sample/lead: refused " + c.code + "\n"
		t.Run("UntrueCardAfterDefine/"+c.name, func(t *testing.T) {
			x, f := setup(t, nil)
			c.truthful(t, x)
			defineSample(t, f.m, "defined")
			f.openWindow(t, "sample")
			c.change(t, x)
			refused(t, x, f, c.code)

			c.truthful(t, x)
			id := f.card()
			card, _ := f.pendingStartCard(id)
			if p := card.Start.Provider; [4]string{p.Name, p.Build, p.PermissionMode, p.Class} != c.shown {
				t.Fatalf("the card's provider is %+v", p)
			}
			f.approve(id)
			c.change(t, x)
			before := x.log.String()
			if r := f.start(id, "changed-file"); r.OK || len(f.home.calls) != 0 {
				t.Fatalf("a start of a changed file: %+v, binds %d", r, len(f.home.calls))
			}
			if log := strings.TrimPrefix(x.log.String(), before); !strings.Contains(log, cardLine) {
				t.Fatalf("journal %q", log)
			}
		})
		t.Run("UntrueCardAtTheRechecks/"+c.name, func(t *testing.T) {
			x, f := setup(t, nil)
			c.truthful(t, x)
			defineSample(t, f.m, "defined")
			f.openWindow(t, "sample")
			id := f.card()
			f.approve(id)
			driven := false
			f.driveWith(func(ctx context.Context, _ StartGrant, rc StartRechecks, adm *deskcontrol.Admission) DriveResult {
				driven = true
				if err := rc.recheck(ctx, adm, true); err != nil {
					t.Errorf("the recheck of an unchanged file: %v", err)
				}
				c.change(t, x)
				for _, beforeBind := range []bool{true, false} {
					before := x.log.String()
					err := rc.recheck(ctx, adm, beforeBind)
					if log := strings.TrimPrefix(x.log.String(), before); err == nil || !strings.Contains(log, cardLine) {
						t.Errorf("recheck before the bind %v: %v, journal %q", beforeBind, err, log)
					}
				}
				return DriveResult{Result: resultNotDone, Reason: startTargetMoved}
			})
			f.start(id, "rechecked")
			f.m.startWorkers.Wait()
			if !driven {
				t.Fatal("the start did not reach the drive")
			}
		})
	}
	// A lead registered before define read the file: its journal holds the
	// constant, and no new define is needed.
	present := func(r *mrRig) {
		a := leadregistry.Assignment{Head: r.head("sample"), PublicDigest: mrHex("1d2c3b4a"),
			Ledger: leadregistry.LedgerRef{Digest: mrHex("9a8b7c6d"), LedgerID: mrLedger, Sequence: 5}}
		if _, err := r.reg.DefineBound(mrRole(r.t, "sample"), leadregistry.ManagerAtaniq, leadregistry.Requested{
			Provider: "claude", Version: "standin", Model: "standin", Effort: "none", PermissionMode: "none", AccessMode: "workspace",
		}, a); err != nil {
			r.t.Fatal(err)
		}
	}
	t.Run("StandInOfThePresentRelease", func(t *testing.T) {
		_, f := setup(t, present)
		f.openWindow(t, "sample")
		card, _ := f.pendingStartCard(f.card())
		if card.Start.ProfileDigest != standInDigest {
			t.Fatalf("card profile digest %s", card.Start.ProfileDigest)
		}
	})
	t.Run("ProviderOfThePresentRelease", func(t *testing.T) {
		x, f := setup(t, present)
		provisionWords(t, x, "plan", "claude", "2.1.325", "plan", sampleRuntime)
		f.openWindow(t, "sample")
		refused(t, x, f, again)
	})
}

func TestManagedDefine(t *testing.T) {
	setup := defineFixture
	checkHome := func(t *testing.T, m *managedDaemon) {
		t.Helper()
		if err := m.home.LaunchCheck(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	refuse := refuseDefine
	journal := func(t *testing.T, r *mrRig) []byte {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(r.regDir(), leadregistry.FileName))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	t.Run("DefinesHeldRow", func(t *testing.T) {
		x, m := setup(t)
		refuse(t, x, m, "sample", "registry-behind")
		checkHome(t, m)
		var results [2]AdminDefined
		var errs [2]error
		done := make(chan int, 2)
		for i := range results {
			go func() { errs[i] = adCall(t, m.admin, AdminDefine, AdminDefineParams{"sample"}, &results[i]); done <- i }()
		}
		<-done
		<-done
		if errs[0] != nil || errs[1] != nil || results[0] == results[1] {
			t.Fatalf("concurrent defines: %v %v", results, errs)
		}
		rows := m.rowsOf(x.r.owner())
		if len(rows) != 1 || rows[0].Launch != nil || rows[0].Target != string(x.r.target("sample")) || rows[0].Stale {
			t.Fatalf("directory: %+v", rows)
		}
		entry, err := m.reg.Get(mrRole(t, "sample"))
		if err != nil || entry.Assignment == nil || entry.Assignment.Head != x.r.head("sample") || entry.Assignment.Ledger.LedgerID != mrLedger || entry.Assignment.Ledger.Sequence != 5 || entry.Assignment.Ledger.Digest != mrHex("9a8b7c6d") || entry.Assignment.PublicDigest != x.home.rows[0].PublicDigest {
			t.Fatalf("defined entry: %+v %v", entry, err)
		}
		wantProfile := leadregistry.Requested{
			Provider: leadregistry.ProviderClaude, Version: "standin", Model: "standin",
			Effort: "none", PermissionMode: "none", AccessMode: "workspace",
		}
		if entry.Requested != wantProfile {
			t.Fatalf("registered profile = %+v, want %+v", entry.Requested, wantProfile)
		}
		before := journal(t, x.r)
		if bytes.Count(before, []byte(`"kind":"define"`)) != 1 {
			t.Fatal("expected exactly one define in journal")
		}
		defineSample(t, m, "unchanged")
		if !bytes.Equal(before, journal(t, x.r)) {
			t.Fatal("an identical definition wrote to the journal")
		}
		x.home.mu.Lock()
		x.home.ledger = &homegate.LedgerHead{Sequence: 6, Digest: mrHex("ba")}
		x.home.mu.Unlock()
		defineSample(t, m, "unchanged")
		advance := bytes.TrimPrefix(journal(t, x.r), before)
		if bytes.Count(advance, []byte{'\n'}) != 1 || !bytes.Contains(advance, []byte(`"kind":"ledger-checkpoint"`)) {
			t.Fatalf("ledger-only movement: %s", advance)
		}
		head := x.r.head("sample")
		head.Revision++
		x.home.rows[0].Head, _ = frame.Marshal(head, frame.MaxFrame)
		x.home.rows[0].PublicDigest = mrHex("c1")
		refuse(t, x, m, "sample", "stale-ledger")
		x.home.ledger = &homegate.LedgerHead{Sequence: 7, Digest: mrHex("cd")}
		defineSample(t, m, "updated")
		if bytes.Count(journal(t, x.r), []byte(`"kind":"define"`)) != 2 {
			t.Fatal("expected one update")
		}
	})
	t.Run("CheckpointAcrossRolesAndRestart", func(t *testing.T) {
		x, m := setup(t)
		raw, err := os.ReadFile(filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample", "lead.json"))
		if err != nil {
			t.Fatal(err)
		}
		provisionDefineProject(t, x, "other", bytes.ReplaceAll(raw, []byte("sample"), []byte("other")))
		other := mrRow(t, x.r, "other")
		x.home.rows = append(x.home.rows, other)
		checkHome(t, m)
		defineSample(t, m, "defined")
		next := homegate.LedgerHead{Sequence: 6, Digest: mrHex("ba")}
		x.home.ledger = &next
		defineSample(t, m, "unchanged")
		before := journal(t, x.r)
		m.home.Close()
		m.reg.Close()
		m.closeStores()
		m = composeDeskFixture(t, x)
		checkHome(t, m)

		x.home.ledger = nil // fixture checkpoint 5
		refuse(t, x, m, "sample", "stale-ledger")
		refuse(t, x, m, "other", "stale-ledger")
		x.home.ledger = &homegate.LedgerHead{Sequence: 6, Digest: mrHex("cf")}
		refuse(t, x, m, "other", "stale-ledger")
		x.home.ledger = &next
		otherHead := x.r.head("other")
		otherHead.Revision++
		x.home.rows[1].Head, _ = frame.Marshal(otherHead, frame.MaxFrame)
		refuse(t, x, m, "other", "stale-ledger")
		if !bytes.Equal(before, journal(t, x.r)) {
			t.Fatal("refused checkpoint changed the journal")
		}
		// At the identical checkpoint a different project may still be
		// defined for the first time, even if the home reorders the rows.
		x.home.rows[1], x.home.rows[0] = x.home.rows[0], other
		var res AdminDefined
		if err := adCall(t, m.admin, AdminDefine, AdminDefineParams{"other"}, &res); err != nil || res.Outcome != "defined" {
			t.Fatalf("first definition of other: %q %v", res.Outcome, err)
		}
	})
	t.Run("ReassignedAfterLaunchCheck", func(t *testing.T) {
		x, m := setup(t)
		checkHome(t, m)
		x.home.mu.Lock()
		x.home.rows = nil
		x.home.mu.Unlock()
		refuse(t, x, m, "sample", "key-refused")
		if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
			t.Fatal("reassigned row was defined")
		}
	})
	for name, mutate := range map[string]func(*assignment.Head, *assignment.Binding){
		"WrongProject":      func(h *assignment.Head, b *assignment.Binding) { h.Key.Project = "other" },
		"Coordinator":       func(h *assignment.Head, b *assignment.Binding) { h.Key.Role = "coordinator" },
		"OtherHome":         func(h *assignment.Head, b *assignment.Binding) { h.Key.Home = "other" },
		"WrongConversation": func(h *assignment.Head, b *assignment.Binding) { b.Conversation = "managed/other" },
		"WrongIncarnation":  func(h *assignment.Head, b *assignment.Binding) { b.Incarnation = "other" },
		"WrongStore":        func(h *assignment.Head, b *assignment.Binding) { b.Store = "other" },
		"WrongAuthority":    func(h *assignment.Head, b *assignment.Binding) { b.Authority = "other" },
		"WrongKind":         func(h *assignment.Head, b *assignment.Binding) { b.Kind = "legacy" },
		"LaunchMembers":     func(h *assignment.Head, b *assignment.Binding) { b.RoleEpoch = 1; b.LaunchIntent = "launch" },
		"BindingMismatch":   func(h *assignment.Head, b *assignment.Binding) { b.ID = "other" },
		"NoRevision":        func(h *assignment.Head, b *assignment.Binding) { h.Revision = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			x, m := setup(t)
			row := &x.home.rows[0]
			var h assignment.Head
			var b assignment.Binding
			if err := json.Unmarshal(row.Head, &h); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(row.Holder, &b); err != nil {
				t.Fatal(err)
			}
			mutate(&h, &b)
			row.Head, _ = frame.Marshal(h, frame.MaxFrame)
			row.Holder, _ = frame.Marshal(b, frame.MaxFrame)
			checkHome(t, m)
			code := "holder-refused"
			if h.Key != x.r.key("sample") {
				code = "key-refused"
			} else if h.Revision == 0 {
				code = "head-refused"
			}
			refuse(t, x, m, "sample", code)
			if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
				t.Fatal("refusal wrote a define")
			}
		})
	}
	t.Run("Provisioning", func(t *testing.T) {
		x, m := setup(t)
		checkHome(t, m)
		refuse(t, x, m, "/secret/name", "key-refused")
		path := filepath.Join(x.cfg.inputsRule.Root, x.cfg.SandboxInputs, "sample")
		if err := os.Remove(filepath.Join(path, "lead.provisioned")); err != nil {
			t.Fatal(err)
		}
		refuse(t, x, m, "sample", "stamp-absent")
		if err := os.Remove(filepath.Join(path, "lead.json")); err != nil {
			t.Fatal(err)
		}
		refuse(t, x, m, "sample", "inputs-rule")
		if bytes.Contains(journal(t, x.r), []byte(`"kind":"define"`)) {
			t.Fatal("missing provisioning wrote a define")
		}
	})
	t.Run("StaleWitness", func(t *testing.T) {
		r := newMRRig(t)
		x := newMRRun(t, r)
		provisionSample(t, x)
		x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
		m := composeDeskFixture(t, x)
		_ = m.home.LaunchCheck(context.Background())
		refuse(t, x, m, "sample", "witness-stale")
	})
	for _, member := range []string{`"future":true,`, `"pack":{"name":"other","manifest_digest":"` + mrHex("af") + `"},`} {
		t.Run("PreserveProfile", func(t *testing.T) {
			r := newMRRig(t)
			r.define("sample")
			r.reg.Close()
			path := filepath.Join(r.regDir(), leadregistry.FileName)
			data := journal(t, r)
			lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
			if len(lines) != 2 {
				t.Fatal("expected header and define")
			}
			var header struct{ Hash string }
			if err := json.Unmarshal(lines[0], &header); err != nil {
				t.Fatal(err)
			}
			prev, err := hex.DecodeString(header.Hash)
			if err != nil {
				t.Fatal(err)
			}
			body, _, ok := bytes.Cut(lines[1], []byte(`,"hash":"`))
			if !ok {
				t.Fatal("no hash")
			}
			body = bytes.Replace(body, []byte(`"requested":{`), []byte(`"requested":{`+member), 1)
			sum := sha256.Sum256(append(prev, append(bytes.Clone(body), '}')...))
			modified := fmt.Sprintf("%s\n%s,\"hash\":\"%x\"}\n", lines[0], body, sum)
			if err := os.WriteFile(path, []byte(modified), 0600); err != nil {
				t.Fatal(err)
			}
			r.open()
			x := newMRRun(t, r)
			provisionSample(t, x)
			x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "sample")}
			w := &mrWitness{}
			w.sess.SessionKeyID, w.sess.Fence = x.home.session()
			x.cfg.Home.Witness = w
			m := composeDeskFixture(t, x)
			checkHome(t, m)
			refuse(t, x, m, "sample", "profile-foreign")
			planner := newManagedPlanner(m.reg, m.home.StartAllowed, m.dir, m.cfg.readInputs, r.id.Authority, m.logf)
			if _, err := planner.plan("sample", "lead"); err != ErrPlanInvalid || !strings.Contains(x.log.String(), "start plan of sample/lead: refused profile-foreign") {
				t.Fatalf("planner over replayed profile: %v", err)
			}
			if string(journal(t, r)) != modified {
				t.Fatal("foreign profile overwritten")
			}
		})
	}
}
