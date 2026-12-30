package leaddaemon

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/homeclient"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/managedprovision"
)

// The planner's tests: every port a fake that counts its calls, the inputs
// files made with managedprovision and read through a rule of a temporary
// tree and the test's own uid. Every value is a made-up sample.

const (
	mpAuthority = "0f0e0d0c0b0a09080706050403020100ffeeddccbbaa99887766554433221100"
	mpIntent    = "7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e7e"
	mpProfile   = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	mpWorkspace = "/srv/sample/ws"
)

// mpManagedPolicy is the network policy of managed starts, whatever
// sandboxnet.ManagedPolicy names.
func mpManagedPolicy() sandboxnet.Policy {
	p, err := sandboxnet.LookupPolicy(sandboxnet.ManagedPolicy)
	if err != nil {
		panic(err)
	}
	return p
}

// mpWords is a network policy without a proxy that states the given card
// words.
type mpWords struct{ text, revision string }

func (w mpWords) CardText() string            { return w.text }
func (w mpWords) CardEgressRevision() string  { return w.revision }
func (mpWords) HasProxy() bool                { return false }
func (mpWords) Ready() bool                   { return true }
func (mpWords) ProxyHostAddr() netip.AddrPort { return netip.AddrPort{} }
func (mpWords) ProxyHostPort() uint16         { return 0 }
func (mpWords) RefusalProbe() string          { return "" }
func (mpWords) EgressSignature() string       { return "" }

// mpCard is a card whose egress words are those of the managed policy.
func mpCard() managedprovision.Card {
	policy := mpManagedPolicy()
	return managedprovision.Card{
		Definition: managedprovision.CardDefinition{Revision: "7"},
		Provider: managedprovision.CardProvider{Name: "example", Build: "sample 1.2.3", PermissionMode: "default", Class: "ask",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox: managedprovision.CardSandbox{Profile: "sample-profile", Revision: "4", Egress: policy.CardText(), EgressRevision: policy.CardEgressRevision()},
		Budget:  "sample budget",
	}
}

func mpAgent() managedprovision.Agent {
	return managedprovision.Agent{Argv: []string{"/ataniq/agent/bin/agent"}, HostPath: "/usr/lib/sample/agent",
		SHA256: strings.Repeat("0123456789abcdef", 4), Env: []string{"SAMPLE_MODE=1"}}
}

func mpFile(t *testing.T, project, workspace string, card managedprovision.Card) []byte {
	t.Helper()
	raw, err := managedprovision.DraftCard(project, workspace, []byte(`{}`), mpAgent(), mpProfile, card)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func mpIntentOf(epoch uint64, outcome leadregistry.Outcome) *leadregistry.Intent {
	return &leadregistry.Intent{ID: mpIntent, Epoch: epoch, Outcome: outcome, Binding: []byte("record")}
}

func mpEntryOf(project string, gen uint64, in *leadregistry.Intent) leadregistry.Entry {
	role, err := leadrole.Lead(project)
	if err != nil {
		panic(err)
	}
	return leadregistry.Entry{Role: role, Requested: mrProfile(), Intent: in, Assignment: &leadregistry.Assignment{Head: assignment.Head{
		BindingID: "bd-" + project, Generation: gen, Phase: assignment.PhaseConfirmed, Revision: 1,
		Key: assignment.Key{Home: mpAuthority, Project: project, Role: "lead"}}}}
}

// mpRowOf is the directory row of the entry at the ledger's generation.
func mpRowOf(e leadregistry.Entry, gen uint64) clientapi.DirectoryRow {
	id := clientapi.DirectoryTarget{Authority: mpAuthority, ProjectID: e.Role.Project(), LeadRole: e.Role.String(),
		Generation: gen, BindingID: e.Assignment.Head.BindingID}
	l, _ := directoryLaunchOf(e.Intent)
	return clientapi.DirectoryRow{DirectoryTarget: id, Target: id.ID(), Launch: l}
}

// mpWorld is the planner's sources, every port counted.
type mpWorld struct {
	t    *testing.T
	root string
	rule managedprovision.Rule

	entry    *leadregistry.Entry
	getErr   error
	disp     []leadregistry.DispatchEntry
	rows     []clientapi.DirectoryRow
	snap     directoryView
	allowErr error

	gets, disps, allowed, snaps, readRows, reads int
	allowedKeys                                  []assignment.Key
	scopes                                       []DirectoryScope
	lastRaw                                      []byte
	log                                          []string
	p                                            *startPlanner
}

func (w *mpWorld) Get(leadrole.Role) (leadregistry.Entry, error) {
	w.gets++
	if w.getErr != nil {
		return leadregistry.Entry{}, w.getErr
	}
	if w.entry == nil {
		return leadregistry.Entry{}, fmt.Errorf("%w: tools", leadregistry.ErrNoRole)
	}
	return *w.entry, nil
}

func (w *mpWorld) Dispatches(leadrole.Role) ([]leadregistry.DispatchEntry, error) {
	w.disps++
	return w.disp, nil
}

func (w *mpWorld) snapshot() directoryView { w.snaps++; return w.snap }

func (w *mpWorld) readRowsOf(scope DirectoryScope, _ directoryView) ([]clientapi.DirectoryRow, error) {
	w.readRows++
	w.scopes = append(w.scopes, scope)
	return w.rows, nil
}

func (w *mpWorld) startAllowed(k assignment.Key) error {
	w.allowed++
	w.allowedKeys = append(w.allowedKeys, k)
	return w.allowErr
}

func (w *mpWorld) read(role leadrole.Role) (managedprovision.Managed, []byte, error) {
	w.reads++
	path, err := managedprovision.PathFor("/inputs", role)
	if err != nil {
		return managedprovision.Managed{}, nil, err
	}
	m, raw, err := managedprovision.Read(w.rule, path)
	w.lastRaw = raw
	return m, raw, err
}

// mpDir is the directory port of a world: planDirectory wants a method named
// readRows, which a field of the world's counters cannot have.
type mpDir struct{ w *mpWorld }

func (d mpDir) snapshot() directoryView { return d.w.snapshot() }
func (d mpDir) readRows(s DirectoryScope, v directoryView) ([]clientapi.DirectoryRow, error) {
	return d.w.readRowsOf(s, v)
}

// newMPWorld is a lead of project tools at ledger generation 4 that never
// launched, a fresh snapshot, the home allowing, and a version 2 file.
func newMPWorld(t *testing.T) *mpWorld {
	t.Helper()
	root := t.TempDir()
	w := &mpWorld{t: t, root: root, rule: managedprovision.Rule{Root: root, Owner: uint32(os.Geteuid())}}
	for _, d := range []string{root, filepath.Join(root, "inputs")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e := mpEntryOf("tools", 4, nil)
	w.setEntry(e, 4)
	w.snap = directoryView{present: true}
	w.put("tools", mpFile(t, "tools", mpWorkspace, mpCard()), 0o644)
	w.p = &startPlanner{reg: w, startAllowed: w.startAllowed, dir: mpDir{w}, readInputs: w.read, authority: mpAuthority,
		logf: func(f string, a ...any) { w.log = append(w.log, fmt.Sprintf(f, a...)) }, rootWords: true, network: mpManagedPolicy()}
	return w
}

func (w *mpWorld) setEntry(e leadregistry.Entry, ledgerGen uint64) {
	w.entry = &e
	w.rows = []clientapi.DirectoryRow{mpRowOf(e, ledgerGen)}
}

func (w *mpWorld) put(project string, data []byte, mode os.FileMode) {
	w.t.Helper()
	dir := filepath.Join(w.root, "inputs", project)
	path := filepath.Join(dir, "lead.json")
	for _, err := range []error{os.MkdirAll(dir, 0o755), os.Chmod(dir, 0o755), os.RemoveAll(path), os.WriteFile(path, data, mode), os.Chmod(path, mode)} {
		if err != nil {
			w.t.Fatal(err)
		}
	}
}

func (w *mpWorld) plan() (StartPlan, error) { return w.p.plan("tools", "lead") }

func (w *mpWorld) counts() [6]int {
	return [6]int{w.gets, w.disps, w.allowed, w.snaps, w.readRows, w.reads}
}

// refusedAs checks that the plan is refused with want and logs the code, and
// that neither the error nor the log holds a value: the world's folder or a
// marker.
func (w *mpWorld) refusedAs(what string, err, want error, code string) {
	w.t.Helper()
	if err != want {
		w.t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
	all := strings.Join(w.log, "\n")
	if !strings.Contains(all, code) {
		w.t.Errorf("%s: the log %q lacks the code %q", what, all, code)
	}
	for _, s := range []string{w.root, "zzmark", "sample", mpProfile, mpWorkspace} {
		if strings.Contains(all, s) || strings.Contains(err.Error(), s) {
			w.t.Errorf("%s: the log or the error holds %q", what, s)
		}
	}
}

func mpCardLiteral(s controlcard.Start) controlcard.Card {
	s.WindowOpened, s.WindowEpoch = "2026-11-28T10:43:00Z", 3
	return controlcard.Card{Schema: controlcard.Schema, Kind: controlcard.KindStart, ID: "cc-20261128-0003", Code: "R2D-9XK",
		Home: controlcard.Home{Name: "tools home", Gate: strings.Repeat("3f", 32)},
		Desk: controlcard.Desk{Account: "ataniq-desk-owner", Principal: "desk:owner",
			Conn: &controlcard.Conn{Hash: strings.Repeat("ab", 32), Nonce: strings.Repeat("5c", 16), Opened: "2026-11-28T10:41:55Z", Count: 1}},
		Requested: "2026-11-28T10:44:30Z", SeatKeys: 1, Start: &s}
}

func TestManagedPlan(t *testing.T) {
	t.Run("BoundFactsWhileNewBindIsRefused", func(t *testing.T) {
		w := newMPWorld(t)
		want, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		w.allowErr = ErrPlanLaunchGate
		if _, err := w.plan(); err != ErrPlanLaunchGate {
			t.Fatalf("new bind gate: %v", err)
		}
		got, err := w.p.boundFacts("tools", "lead")
		if err != nil || !reflect.DeepEqual(got, want) || w.reads != 2 {
			t.Fatalf("bound facts: %+v, %v, reads %d", got, err, w.reads)
		}
	})
	t.Run("ReleaseRefusesRootsWords", func(t *testing.T) {
		w := newMPWorld(t)
		w.p.rootWords = false
		_, err := w.plan()
		w.refusedAs("a build without root's words", err, ErrStartFactsUnchecked, "start-facts-unchecked")
		if w.counts() != [6]int{} || len(w.log) != 1 {
			t.Errorf("port calls %v, log %q", w.counts(), w.log)
		}
	})

	t.Run("RootWordsOnlyInTheDevBuild", func(t *testing.T) {
		w := newMPWorld(t)
		w.entry = nil
		p := newManagedPlanner(w, w.startAllowed, mpDir{w}, w.read, mpAuthority, nil)
		if want := hostlayout.Mode == "devlaunch"; p.rootWords != want {
			t.Fatalf("rootWords = %v in the %q build", p.rootWords, hostlayout.Mode)
		} else if (p.checkRecord != nil) != want {
			t.Fatalf("a record check is set: %v in the %q build", p.checkRecord != nil, hostlayout.Mode)
		}
		if w.counts() != [6]int{} {
			t.Fatalf("making the planner called a port: %v", w.counts())
		}
		_, err := p.plan("tools", "lead")
		if p.rootWords {
			if !errors.Is(err, ErrPlanLeadUnknown) || w.gets != 1 {
				t.Errorf("the dev launch build: err = %v, registry calls %d", err, w.gets)
			}
			return
		}
		if !errors.Is(err, ErrStartFactsUnchecked) || w.counts() != [6]int{} {
			t.Errorf("this build: err = %v, calls %v", err, w.counts())
		}
	})

	t.Run("FullPlanFromItsSources", func(t *testing.T) {
		w := newMPWorld(t)
		for _, c := range []struct {
			name string
			in   *leadregistry.Intent
			sup  *controlcard.Supersedes
			l    deskcontrol.LaunchID
		}{
			{"never launched", nil, nil, ""},
			{"launched", mpIntentOf(11, leadregistry.OutcomeLaunched), &controlcard.Supersedes{RoleEpoch: "11", Intent: mpIntent, Outcome: "launched"}, deskLaunchOf(11, mpIntent)},
		} {
			e := mpEntryOf("tools", 3, c.in) // the registry's define is older than the ledger's row
			w.setEntry(e, 4)
			got, err := w.plan()
			if err != nil {
				t.Fatalf("%s: %v", c.name, err)
			}
			row := w.rows[0]
			want := StartPlan{Project: "tools", Role: "lead", Target: deskcontrol.Target(row.Target), Launch: c.l, Start: controlcard.Start{
				Key:           controlcard.Key{Home: mpAuthority, Project: "tools", Role: "lead"},
				Head:          controlcard.Head{Generation: "4", BindingID: "bd-tools"},
				Role:          "tools/lead",
				Supersedes:    c.sup,
				ProfileDigest: e.Requested.Digest(),
				Definition:    controlcard.Definition{Revision: "7", SHA256: managedprovision.Digest(w.lastRaw)},
				Provider: controlcard.Provider{Name: "example", Build: "sample 1.2.3", PermissionMode: "default", Class: "ask",
					RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
				Sandbox: controlcard.Sandbox{Profile: "sample-profile", Revision: "4",
					Egress: mpManagedPolicy().CardText(), EgressRevision: mpManagedPolicy().CardEgressRevision()},
				Workspace: mpWorkspace,
				Budget:    "sample budget",
			}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: plan\n%+v\nwant\n%+v", c.name, got, want)
			}
			if got.Start.WindowOpened != "" || got.Start.WindowEpoch != 0 {
				t.Errorf("%s: the window fields are set", c.name)
			}
			if len(w.scopes) == 0 || len(w.scopes[len(w.scopes)-1]) != 1 {
				t.Errorf("%s: the directory was read with scope %v, not the one project", c.name, w.scopes)
			}
		}
	})

	t.Run("PlanEncodesAsAStartCard", func(t *testing.T) {
		w := newMPWorld(t)
		w.setEntry(mpEntryOf("tools", 4, mpIntentOf(11, leadregistry.OutcomeAbandoned)), 4)
		plan, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		card := mpCardLiteral(plan.Start)
		if _, err := controlcard.Encode(card); err != nil {
			t.Fatalf("the card is refused: %v", err)
		}
		v, err := card.StartValues()
		want := controlcard.RequestValues{Key: plan.Start.Key, Head: plan.Start.Head, Role: plan.Start.Role,
			Supersedes: plan.Start.Supersedes, ProfileDigest: w.entry.Requested.Digest()}
		if err != nil || !v.Equal(want) || v.Role != "tools/lead" || v.Key.Role != "lead" || v.Head.Generation != "4" || v.Supersedes == nil {
			t.Errorf("StartValues = %+v, %v", v, err)
		}
	})

	t.Run("CardGrammarsAgree", func(t *testing.T) {
		w := newMPWorld(t)
		word, label := strings.Repeat("a", 32), strings.Repeat("x y", 32)
		max := "18446744073709551615"
		// What the file takes at its bounds, the planner copies and the card accepts.
		for name, c := range map[string]managedprovision.Card{
			"words at 32 bytes": func() managedprovision.Card {
				c := mpCard()
				c.Provider.Name, c.Provider.PermissionMode, c.Provider.Class = word, word, word
				return c
			}(),
			"every capital in the mode": func() managedprovision.Card {
				c := mpCard()
				c.Provider.PermissionMode = "ABCDEFGHIJKLMNOPQRSTUVWXYZ-a0z9b"
				return c
			}(),
			"labels at 96 bytes": func() managedprovision.Card {
				c := mpCard()
				c.Provider.Build, c.Sandbox.Profile, c.Sandbox.Egress, c.Budget = label, label, label, label
				return c
			}(),
			"revisions 0 and the largest": func() managedprovision.Card {
				c := mpCard()
				c.Definition.Revision, c.Sandbox.Revision, c.Sandbox.EgressRevision = "0", max, "0"
				return c
			}(),
		} {
			w.put("tools", mpFile(t, "tools", mpWorkspace, c), 0o644)
			// The network policy states the file's egress words, so that the
			// words at their bounds are the grammars' alone.
			w.p.network = mpWords{c.Sandbox.Egress, c.Sandbox.EgressRevision}
			plan, err := w.plan()
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if _, err := controlcard.Encode(mpCardLiteral(plan.Start)); err != nil {
				t.Errorf("%s: the card refuses what the file takes: %v", name, err)
			}
			if plan.Start.Provider.PermissionMode != c.Provider.PermissionMode {
				t.Errorf("%s: the card shows the mode %q", name, plan.Start.Provider.PermissionMode)
			}
		}
		// What the card's check refuses, the file refuses too.
		w.p.network = mpManagedPolicy()
		w.put("tools", mpFile(t, "tools", mpWorkspace, mpCard()), 0o644)
		good, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("a", 97)
		for _, c := range []struct {
			name string
			file func(*managedprovision.Card)
			card func(*controlcard.Start)
		}{
			{"a 97-byte budget", func(c *managedprovision.Card) { c.Budget = long }, func(s *controlcard.Start) { s.Budget = long }},
			{"a 97-byte build", func(c *managedprovision.Card) { c.Provider.Build = long }, func(s *controlcard.Start) { s.Provider.Build = long }},
			{"a 97-byte profile", func(c *managedprovision.Card) { c.Sandbox.Profile = long }, func(s *controlcard.Start) { s.Sandbox.Profile = long }},
			{"a 97-byte egress", func(c *managedprovision.Card) { c.Sandbox.Egress = long }, func(s *controlcard.Start) { s.Sandbox.Egress = long }},
			{"an empty budget", func(c *managedprovision.Card) { c.Budget = "" }, func(s *controlcard.Start) { s.Budget = "" }},
			{"a control byte", func(c *managedprovision.Card) { c.Budget = "a\x01b" }, func(s *controlcard.Start) { s.Budget = "a\x01b" }},
			{"an upper-case name", func(c *managedprovision.Card) { c.Provider.Name = "Example" }, func(s *controlcard.Start) { s.Provider.Name = "Example" }},
			{"an upper-case class", func(c *managedprovision.Card) { c.Provider.Class = "Ask" }, func(s *controlcard.Start) { s.Provider.Class = "Ask" }},
			{"a 33-byte mode", func(c *managedprovision.Card) { c.Provider.PermissionMode = word + "A" }, func(s *controlcard.Start) { s.Provider.PermissionMode = word + "A" }},
			{"an empty mode", func(c *managedprovision.Card) { c.Provider.PermissionMode = "" }, func(s *controlcard.Start) { s.Provider.PermissionMode = "" }},
			{"a mode outside ASCII", func(c *managedprovision.Card) { c.Provider.PermissionMode = "a\u212ab" }, func(s *controlcard.Start) { s.Provider.PermissionMode = "a\u212ab" }},
			{"a 33-byte class", func(c *managedprovision.Card) { c.Provider.Class = word + "a" }, func(s *controlcard.Start) { s.Provider.Class = word + "a" }},
			{"a spaced mode", func(c *managedprovision.Card) { c.Provider.PermissionMode = "a b" }, func(s *controlcard.Start) { s.Provider.PermissionMode = "a b" }},
			{"revision 01", func(c *managedprovision.Card) { c.Definition.Revision = "01" }, func(s *controlcard.Start) { s.Definition.Revision = "01" }},
			{"sandbox revision 01", func(c *managedprovision.Card) { c.Sandbox.Revision = "01" }, func(s *controlcard.Start) { s.Sandbox.Revision = "01" }},
			{"egress revision over 64 bits", func(c *managedprovision.Card) { c.Sandbox.EgressRevision = "18446744073709551616" }, func(s *controlcard.Start) { s.Sandbox.EgressRevision = "18446744073709551616" }},
			{"remote control on", func(c *managedprovision.Card) { c.Provider.RemoteControlOff = false }, func(s *controlcard.Start) { s.Provider.RemoteControlOff = false }},
			{"workspace hooks on", func(c *managedprovision.Card) { c.Provider.WorkspaceHooksOff = false }, func(s *controlcard.Start) { s.Provider.WorkspaceHooksOff = false }},
			{"hook settings writable", func(c *managedprovision.Card) { c.Provider.HookSettingsReadOnly = false }, func(s *controlcard.Start) { s.Provider.HookSettingsReadOnly = false }},
		} {
			c2, s := mpCard(), good.Start
			c.file(&c2)
			c.card(&s)
			if _, err := managedprovision.DraftCard("tools", mpWorkspace, []byte(`{}`), mpAgent(), mpProfile, c2); !errors.Is(err, managedprovision.ErrInvalid) {
				t.Errorf("%s: the file takes it: %v", c.name, err)
			}
			if _, err := controlcard.Encode(mpCardLiteral(s)); err == nil {
				t.Errorf("%s: the card takes it", c.name)
			}
		}
	})

	// The two word grammars agree on every byte, for each of the three words,
	// and a capital is for the mode alone.
	t.Run("CardGrammarsAgreeOnEveryByte", func(t *testing.T) {
		w := newMPWorld(t)
		good, err := w.plan()
		if err != nil {
			t.Fatal(err)
		}
		for b := 0; b < 256; b++ {
			v := "a" + string([]byte{byte(b)}) + "z"
			lower := b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-'
			for name, m := range map[string]struct {
				want bool
				file func(*managedprovision.CardProvider)
				card func(*controlcard.Provider)
			}{
				"name":  {lower, func(p *managedprovision.CardProvider) { p.Name = v }, func(p *controlcard.Provider) { p.Name = v }},
				"class": {lower, func(p *managedprovision.CardProvider) { p.Class = v }, func(p *controlcard.Provider) { p.Class = v }},
				"mode": {lower || b >= 'A' && b <= 'Z', func(p *managedprovision.CardProvider) { p.PermissionMode = v },
					func(p *controlcard.Provider) { p.PermissionMode = v }},
			} {
				c, s := mpCard(), good.Start
				m.file(&c.Provider)
				m.card(&s.Provider)
				if _, err := managedprovision.DraftCard("tools", mpWorkspace, []byte(`{}`), mpAgent(), mpProfile, c); (err == nil) != m.want {
					t.Errorf("byte %#02x in the %s: the file says %v, want taken %v", b, name, err, m.want)
				}
				if _, err := controlcard.Encode(mpCardLiteral(s)); (err == nil) != m.want {
					t.Errorf("byte %#02x in the %s: the card says %v, want taken %v", b, name, err, m.want)
				}
			}
		}
	})

	t.Run("ProfileDigestIsRequested", func(t *testing.T) {
		w := newMPWorld(t)
		plan, err := w.plan()
		if err != nil || plan.Start.ProfileDigest != w.entry.Requested.Digest() || plan.Start.ProfileDigest == mpProfile {
			t.Fatalf("card profile digest %q, requested %q, sandbox %q: %v", plan.Start.ProfileDigest, w.entry.Requested.Digest(), mpProfile, err)
		}
	})
	t.Run("ForeignProfileRefused", func(t *testing.T) {
		w := newMPWorld(t)
		w.entry.Requested.Pack = leadregistry.PackRef{Name: "other", ManifestDigest: mpProfile}
		_, err := w.plan()
		w.refusedAs("pack-backed profile", err, ErrPlanInvalid, "profile-foreign")
	})
	t.Run("CardShowsTheFilesDigest", func(t *testing.T) {
		w := newMPWorld(t)
		first, err := w.plan()
		if err != nil || first.Start.Definition.SHA256 != managedprovision.Digest(w.lastRaw) || len(w.lastRaw) == 0 {
			t.Fatalf("plan = %+v, %v", first.Start.Definition, err)
		}
		c := mpCard()
		c.Budget = "another budget"
		w.put("tools", mpFile(t, "tools", mpWorkspace, c), 0o644)
		second, err := w.plan()
		if err != nil || second.Start.Definition.SHA256 != managedprovision.Digest(w.lastRaw) ||
			second.Start.Definition.SHA256 == first.Start.Definition.SHA256 || reflect.DeepEqual(first, second) || second.Start.Budget != "another budget" {
			t.Errorf("a changed word: %+v, %v", second.Start, err)
		}
	})

	t.Run("HeadIsTheLedgersNotTheDefines", func(t *testing.T) {
		w := newMPWorld(t)
		w.setEntry(mpEntryOf("tools", 3, nil), 4)
		plan, err := w.plan()
		if err != nil || plan.Start.Head.Generation != "4" {
			t.Fatalf("plan head = %+v, %v", plan.Start.Head, err)
		}
		for name, snap := range map[string]directoryView{
			"stale":  {present: true, stale: true, reason: "witness-stale"},
			"absent": {stale: true, reason: "no-snapshot"},
		} {
			w2 := newMPWorld(t)
			w2.snap = snap
			_, err := w2.plan()
			w2.refusedAs(name+" snapshot", err, ErrPlanLaunchGate, "launch-gate")
			if w2.reads != 0 || w2.readRows != 0 {
				t.Errorf("%s snapshot: the file or the rows were read", name)
			}
		}
	})

	t.Run("SupersedesIsTheCurrentLaunch", func(t *testing.T) {
		w := newMPWorld(t)
		plan, err := w.plan()
		if err != nil || plan.Start.Supersedes != nil || plan.Launch != "" {
			t.Fatalf("no intent: %+v, %v", plan.Start.Supersedes, err)
		}
		// The role's launches as the fake's list holds them; the last is the current one.
		launches := []*leadregistry.Intent{mpIntentOf(2, leadregistry.OutcomeFailed), mpIntentOf(11, leadregistry.OutcomeAbandoned)}
		last := launches[len(launches)-1]
		w.setEntry(mpEntryOf("tools", 4, last), 4)
		plan, err = w.plan()
		want := &controlcard.Supersedes{RoleEpoch: "11", Intent: last.ID, Outcome: string(last.Outcome)}
		if err != nil || !reflect.DeepEqual(plan.Start.Supersedes, want) || plan.Launch != deskLaunchOf(11, mpIntent) {
			t.Errorf("an intent: %+v, launch %q, %v", plan.Start.Supersedes, plan.Launch, err)
		}
	})

	t.Run("RunningIsLeadRunning", func(t *testing.T) {
		for name, f := range map[string]func(*mpWorld){
			"a pending intent": func(w *mpWorld) { w.setEntry(mpEntryOf("tools", 4, mpIntentOf(3, leadregistry.OutcomePending)), 4) },
			"an open dispatch": func(w *mpWorld) { w.disp = []leadregistry.DispatchEntry{{Stage: leadregistry.StageObserved}} },
		} {
			w := newMPWorld(t)
			f(w)
			_, err := w.plan()
			w.refusedAs(name, err, ErrPlanLeadRunning, "lead-running")
			if w.allowed != 0 || w.reads != 0 {
				t.Errorf("%s: home calls %d, file reads %d", name, w.allowed, w.reads)
			}
		}
		w := newMPWorld(t)
		w.disp = []leadregistry.DispatchEntry{{Stage: leadregistry.StageGone}}
		if _, err := w.plan(); err != nil {
			t.Errorf("a gone dispatch entry blocks the plan: %v", err)
		}
	})

	t.Run("UnknownLeadRefused", func(t *testing.T) {
		for name, f := range map[string]func(*mpWorld){
			"no entry":              func(w *mpWorld) { w.entry = nil },
			"no assignment":         func(w *mpWorld) { e := mpEntryOf("tools", 4, nil); e.Assignment = nil; w.entry = &e },
			"a row held by another": func(w *mpWorld) { w.rows = nil },
			"a key of another home": func(w *mpWorld) {
				e := mpEntryOf("tools", 4, nil)
				e.Assignment.Head.Key.Home = strings.Repeat("ab", 32)
				w.setEntry(e, 4)
			},
		} {
			w := newMPWorld(t)
			f(w)
			_, err := w.plan()
			w.refusedAs(name, err, ErrPlanLeadUnknown, "lead-unknown")
			if w.reads != 0 {
				t.Errorf("%s: the file was read", name)
			}
		}
		for _, c := range [][2]string{{"tools", "coord"}, {"tools", "supervisor"}, {"tools", "lead2"}, {"tools", ""}, {"Bad Project", "lead"}} {
			w := newMPWorld(t)
			_, err := w.p.plan(c[0], c[1])
			w.refusedAs(fmt.Sprint(c), err, ErrPlanLeadUnknown, "lead-unknown")
			if w.counts() != [6]int{} {
				t.Errorf("%v: port calls %v", c, w.counts())
			}
		}
	})

	t.Run("LaunchGateBeforeTheInputs", func(t *testing.T) {
		w := newMPWorld(t)
		w.allowErr = &homeclient.Error{Reason: homeclient.ReasonWitnessStale, Detail: "zzmark detail of the refusal"}
		_, err := w.plan()
		w.refusedAs("a refused start", err, ErrPlanLaunchGate, "witness-stale")
		if w.reads != 0 || w.snaps != 0 || w.allowed != 1 || w.allowedKeys[0] != w.entry.Assignment.Head.Key {
			t.Errorf("calls %v, keys %v", w.counts(), w.allowedKeys)
		}
		w.allowErr = errors.New("zzmark another error")
		w.log = nil
		_, err = w.plan()
		w.refusedAs("an error of another kind", err, ErrPlanLaunchGate, "launch-gate")
	})

	t.Run("InputsRefusalsArePlanInvalid", func(t *testing.T) {
		good := mpFile(t, "tools", mpWorkspace, mpCard())
		for _, c := range []struct {
			name string
			f    func(*mpWorld)
			code string
		}{
			{"another owner", func(w *mpWorld) { w.rule.Owner++ }, "inputs-rule"},
			{"mode 0664", func(w *mpWorld) { w.put("tools", good, 0o664) }, "inputs-rule"},
			{"a link as the file", func(w *mpWorld) {
				w.put("tools", good, 0o644)
				path := filepath.Join(w.root, "inputs", "tools", "lead.json")
				if err := os.Rename(path, path+".real"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("lead.json.real", path); err != nil {
					t.Fatal(err)
				}
			}, "inputs-rule"},
			{"the file of another project", func(w *mpWorld) { w.put("tools", mpFile(t, "other", mpWorkspace, mpCard()), 0o644) }, "inputs-key"},
			{"a malformed file", func(w *mpWorld) { w.put("tools", []byte("zzmark{"), 0o644) }, "inputs-invalid"},
			{"no file", func(w *mpWorld) {
				if err := os.RemoveAll(filepath.Join(w.root, "inputs", "tools")); err != nil {
					t.Fatal(err)
				}
			}, "inputs-rule"},
		} {
			w := newMPWorld(t)
			c.f(w)
			_, err := w.plan()
			w.refusedAs(c.name, err, ErrPlanInvalid, c.code)
		}
		// The codes of the other errors, through a reader that answers them.
		for want, rerr := range map[string]error{
			"inputs-role":       managedprovision.ErrRole,
			"inputs-unreadable": errors.New("zzmark: /srv/zzmark"),
		} {
			w := newMPWorld(t)
			w.p.readInputs = func(leadrole.Role) (managedprovision.Managed, []byte, error) {
				return managedprovision.Managed{}, nil, rerr
			}
			_, err := w.plan()
			w.refusedAs(want, err, ErrPlanInvalid, want)
		}
		// A file that says another project than the one asked, whatever the reader checked.
		w := newMPWorld(t)
		w.p.readInputs = func(leadrole.Role) (managedprovision.Managed, []byte, error) {
			m, err := managedprovision.Decode(mpFile(t, "other", mpWorkspace, mpCard()))
			return m, nil, err
		}
		_, err := w.plan()
		w.refusedAs("a decoded file of another project", err, ErrPlanInvalid, "inputs-key")
	})

	t.Run("VersionOneFileIsPlanInvalid", func(t *testing.T) {
		w := newMPWorld(t)
		v1, err := managedprovision.Draft("tools", mpWorkspace, []byte(`{}`), mpAgent(), mpProfile)
		if err != nil {
			t.Fatal(err)
		}
		w.put("tools", v1, 0o644)
		plan, err := w.plan()
		w.refusedAs("a version 1 file", err, ErrPlanInvalid, "start-facts-absent")
		if !reflect.DeepEqual(plan, StartPlan{}) {
			t.Errorf("a plan was made: %+v", plan)
		}
	})

	t.Run("RegistryMovedIsPlanInvalid", func(t *testing.T) {
		w := newMPWorld(t)
		// The directory row says a launch the entry does not have.
		w.rows = []clientapi.DirectoryRow{mpRowOf(mpEntryOf("tools", 4, mpIntentOf(5, leadregistry.OutcomeLaunched)), 4)}
		_, err := w.plan()
		w.refusedAs("a row with a launch", err, ErrPlanInvalid, "registry-moved")
		if w.reads != 0 {
			t.Error("the file was read")
		}
		w = newMPWorld(t)
		w.setEntry(mpEntryOf("tools", 4, mpIntentOf(5, leadregistry.OutcomeLaunched)), 4)
		w.rows = []clientapi.DirectoryRow{mpRowOf(mpEntryOf("tools", 4, mpIntentOf(6, leadregistry.OutcomeLaunched)), 4)}
		_, err = w.plan()
		w.refusedAs("another epoch", err, ErrPlanInvalid, "registry-moved")
	})

	t.Run("RecordCheck", func(t *testing.T) {
		w := newMPWorld(t)
		var answer error
		calls := 0
		w.p.checkRecord = func(r leadregistry.Requested, m managedprovision.Managed) error {
			calls++
			if r != w.entry.Requested || m.Project != "tools" || m.Card == nil {
				t.Errorf("compared %+v with the file of %q", r, m.Project)
			}
			return answer
		}
		if _, err := w.plan(); err != nil || calls != 1 {
			t.Fatalf("an equal record: %v, %d calls", err, calls)
		}
		answer = ErrPlanRecord
		_, err := w.plan()
		w.refusedAs("another record", err, ErrPlanRecord, "record-differs, run define again")
		if !errors.Is(err, ErrPlanInvalid) || !strings.Contains(err.Error(), "run define again") {
			t.Errorf("the refusal is %v", err)
		}
		w.log, answer = nil, errors.New("sent-code")
		_, err = w.plan()
		w.refusedAs("a file without a record", err, ErrPlanInvalid, "sent-code")
	})

	t.Run("RootWordsUnchanged", func(t *testing.T) {
		w := newMPWorld(t)
		c := mpCard()
		c.Budget = strings.Repeat("a b ", 24)
		c.Provider.Build = "zzmark build end"
		c.Sandbox.Egress = " leading and trailing "
		w.p.network = mpWords{c.Sandbox.Egress, c.Sandbox.EgressRevision}
		w.put("tools", mpFile(t, "tools", mpWorkspace, c), 0o644)
		plan, err := w.plan()
		if err != nil || len(c.Budget) != 96 || plan.Start.Budget != c.Budget || plan.Start.Provider.Build != c.Provider.Build ||
			plan.Start.Sandbox.Egress != c.Sandbox.Egress {
			t.Errorf("the words changed: %q %q %q, %v", plan.Start.Budget, plan.Start.Provider.Build, plan.Start.Sandbox.Egress, err)
		}
	})

	t.Run("WorkspaceUnchanged", func(t *testing.T) {
		w := newMPWorld(t)
		long := "/srv/" + strings.Repeat("w", 92) // 97 bytes
		w.put("tools", mpFile(t, "tools", long, mpCard()), 0o644)
		plan, err := w.plan()
		if err != nil || plan.Start.Workspace != long || len(long) != 97 {
			t.Fatalf("workspace %q, %v", plan.Start.Workspace, err)
		}
		if _, err := controlcard.Encode(mpCardLiteral(plan.Start)); err == nil {
			t.Error("a card with a 97-byte workspace is accepted")
		}
		ok := "/srv/" + strings.Repeat("w", 91)
		w.put("tools", mpFile(t, "tools", ok, mpCard()), 0o644)
		plan, err = w.plan()
		if err != nil || plan.Start.Workspace != ok {
			t.Fatalf("workspace %q, %v", plan.Start.Workspace, err)
		}
		if _, err := controlcard.Encode(mpCardLiteral(plan.Start)); err != nil {
			t.Errorf("a card with a 96-byte workspace: %v", err)
		}
	})

	t.Run("ReplanIsEqual", func(t *testing.T) {
		w := newMPWorld(t)
		a, err := w.plan()
		b, err2 := w.plan()
		if err != nil || err2 != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("two plans differ: %v %v", err, err2)
		}
		c := mpCard()
		c.Budget = "another budget"
		w.put("tools", mpFile(t, "tools", mpWorkspace, c), 0o644)
		if b, err := w.plan(); err != nil || reflect.DeepEqual(a, b) {
			t.Errorf("a changed word keeps the plan: %v", err)
		}
		w.put("tools", mpFile(t, "tools", mpWorkspace, mpCard()), 0o644)
		w.setEntry(mpEntryOf("tools", 5, nil), 5)
		if b, err := w.plan(); err != nil || reflect.DeepEqual(a, b) {
			t.Errorf("a new generation keeps the plan: %v", err)
		}
		w.setEntry(mpEntryOf("tools", 4, mpIntentOf(2, leadregistry.OutcomeLaunched)), 4)
		if b, err := w.plan(); err != nil || reflect.DeepEqual(a, b) {
			t.Errorf("a new launch keeps the plan: %v", err)
		}
	})

	t.Run("CallsNothingElse", func(t *testing.T) {
		w := newMPWorld(t)
		if _, err := w.plan(); err != nil {
			t.Fatal(err)
		}
		// Each port once; the planner's ports are reads, and no port of a write exists.
		if w.counts() != [6]int{1, 1, 1, 1, 1, 1} {
			t.Errorf("calls (registry get, dispatches, home, snapshot, rows, file) = %v", w.counts())
		}
		if len(w.log) != 0 {
			t.Errorf("a plan that succeeds logged %q", w.log)
		}
	})

	t.Run("ComposedPlannerFollowsTheBuild", mpComposedFollowsTheBuild)
	t.Run("ComposedWithoutFolderHasNoPlanner", mpComposedWithoutFolder)

	t.Run("RealDirectoryAndRegistry", func(t *testing.T) {
		r := newMRRig(t)
		head := r.head("tools") // the registry's define is at generation 1, the ledger's row at 4
		r.define("tools")
		_, in := r.launch("tools")
		r.outcome("tools", in, leadregistry.OutcomeFailed, "")
		ledger := head
		ledger.Generation = 4
		snaps := mpSnapshots{DirectorySnapshot{Present: true, Rows: []DirectoryLedgerRow{{Head: ledger, Holder: launchrec.Holder{
			Authority: r.id.Authority, BindingID: head.BindingID, Incarnation: r.id.Incarnation, Store: launchrec.DaemonStore}}}}}
		dir := NewDirectoryHandler(r.reg, snaps, r.id, nil)
		w := newMPWorld(t)
		w.p.reg, w.p.dir, w.p.authority = r.reg, dir, r.id.Authority
		w.p.startAllowed = func(assignment.Key) error { return nil }
		w.put("tools", mpFile(t, "tools", mpWorkspace, mpCard()), 0o644)
		plan, err := w.plan()
		if err != nil || plan.Start.Head.Generation != "4" || plan.Start.Head.BindingID != head.BindingID ||
			plan.Start.Supersedes == nil || plan.Start.Supersedes.Intent != in.ID || plan.Start.Supersedes.Outcome != "failed" ||
			plan.Launch != deskLaunchOf(in.Epoch, in.ID) || plan.Start.Role != "tools/lead" {
			t.Fatalf("plan = %+v, %v", plan, err)
		}
		again, err := w.plan()
		if err != nil || !reflect.DeepEqual(plan, again) {
			t.Errorf("a second plan differs: %v", err)
		}
		// A snapshot whose row is held by another binding hides the lead.
		snaps.s.Rows[0].Holder.BindingID = "bd-other"
		if _, err := w.plan(); !errors.Is(err, ErrPlanLeadUnknown) {
			t.Errorf("a row held by another binding: %v", err)
		}
	})
}

// mpSnapshots is a directory snapshot port with one value.
type mpSnapshots struct{ s DirectorySnapshot }

func (m mpSnapshots) DirectorySnapshot() DirectorySnapshot { return m.s }

// mpCompose runs the composed daemon over the rig's registry with one lead,
// alpha, and returns the starts port its planner is reached through.
func mpCompose(t *testing.T, inputs string, plan func(string, string) (StartPlan, error)) (*mrRun, *StartPort) {
	t.Helper()
	r := newMRRig(t)
	r.define("alpha")
	x := newMRRun(t, r)
	x.cfg.SandboxInputs, x.cfg.Plan = inputs, plan
	port := &StartPort{}
	x.cfg.Starts = port
	x.start()
	x.firstSleep() // the launch check loop is waiting: nothing else dials the home
	return x, port
}

func mpComposedFollowsTheBuild(t *testing.T) {
	inputs := t.TempDir()
	x, port := mpCompose(t, inputs, nil)
	dials := x.home.dials()
	_, err := port.PlanStart("ghost", "lead")
	if hostlayout.Mode != "devlaunch" {
		if !errors.Is(err, ErrStartFactsUnchecked) || errors.Is(err, ErrStartPlanNotBuilt) {
			t.Fatalf("a plan in this build: %v", err)
		}
	} else {
		// A lead the registry lacks: unknown before the home, the reader and the folder.
		if !errors.Is(err, ErrPlanLeadUnknown) {
			t.Fatalf("a plan of a lead the registry lacks: %v", err)
		}
		if _, err := port.PlanStart("alpha", "lead"); !errors.Is(err, ErrPlanLaunchGate) {
			t.Fatalf("a plan of a known lead whose home does not allow: %v", err)
		}
	}
	if got := x.home.dials(); got != dials {
		t.Errorf("the home was dialled %d times by a plan", got-dials)
	}
	if names, err := os.ReadDir(inputs); err != nil || len(names) != 0 {
		t.Errorf("the inputs folder holds %v, %v", names, err)
	}
	if log := x.log.String(); strings.Contains(log, inputs) {
		t.Errorf("the log names the folder:\n%s", log)
	}
	// A planner of the configuration is the one asked, in every build.
	asked := 0
	_, port = mpCompose(t, inputs, func(project, role string) (StartPlan, error) {
		asked++
		return StartPlan{Project: project, Role: role}, nil
	})
	if plan, err := port.PlanStart("alpha", "lead"); err != nil || plan.Project != "alpha" || asked != 1 {
		t.Errorf("the configured planner: %+v, %v, asked %d", plan, err, asked)
	}
}

func mpComposedWithoutFolder(t *testing.T) {
	_, port := mpCompose(t, "", nil)
	if _, err := port.PlanStart("alpha", "lead"); !errors.Is(err, ErrStartPlanNotBuilt) {
		t.Fatalf("a plan with no folder and no planner: %v", err)
	}
}

func TestSkillBindingPlanner(t *testing.T) {
	w := newMPWorld(t)
	unpinned, err := w.plan()
	if err != nil || unpinned.Start.Skills != nil {
		t.Fatalf("unpinned: %v", err)
	}
	w.p.rootWords = false
	if _, err := w.plan(); !errors.Is(err, ErrStartFactsUnchecked) {
		t.Fatalf("release: %v", err)
	}
	w.p.rootWords = true
	m, err := managedprovision.Decode(mpFile(t, "tools", mpWorkspace, mpCard()))
	if err != nil {
		t.Fatal(err)
	}
	m.Skills = &managedprovision.Skills{ManifestSHA256: strings.Repeat("a", 64), InstructionSHA256: strings.Repeat("b", 64), Packs: []managedprovision.SkillPack{{Name: "sample", SHA256: strings.Repeat("c", 64)}}}
	write := func() {
		m.Skills.ManifestPath = "/inputs/tools/lead.d/skills/" + m.Skills.InstructionSHA256 + "/sets/" + m.Skills.ManifestSHA256 + "/lead.skills.json"
		raw, err := managedprovision.Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		w.put("tools", raw, 0644)
	}
	for i := 0; i < controlcard.MaxSkillRows; i++ {
		m.Skills.Packs = append(m.Skills.Packs, managedprovision.SkillPack{Name: fmt.Sprintf("skill-%02d", i), SHA256: strings.Repeat("e", 64)})
	}
	write()
	first, err := w.plan()
	if err != nil {
		t.Fatal(err)
	}
	a, err := controlcard.Digest(mpCardLiteral(first.Start))
	if err != nil {
		t.Fatal(err)
	}
	m.Skills.Packs[controlcard.MaxSkillRows].SHA256 = strings.Repeat("d", 64)
	write()
	second, err := w.plan()
	if err != nil {
		t.Fatal(err)
	}
	b, err := controlcard.Digest(mpCardLiteral(second.Start))
	if err != nil {
		t.Fatal(err)
	}
	if first.Start.Skills.More != 1 || len(first.Start.Skills.Packs) != controlcard.MaxSkillRows ||
		!reflect.DeepEqual(first.Start.Skills, second.Start.Skills) {
		t.Fatal("expected the same 16 visible rows and one omitted pack")
	}
	if a == b || first.Start.Definition.SHA256 == second.Start.Definition.SHA256 {
		t.Fatal("changing only the omitted pack must change the definition and card digests")
	}
	raw, err := controlcard.Encode(mpCardLiteral(second.Start))
	if err != nil || len(raw) > controlcard.MaxCardBytes {
		t.Fatalf("card: %d %v", len(raw), err)
	}
}
