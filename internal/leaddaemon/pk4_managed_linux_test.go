package leaddaemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
	"ataniq/internal/pack/packtest"
)

// The delivery trial supplies the independent wire example, manifest and
// inside files. Give alpha an absolute executable for managedprovision and
// a full registry profile. No live registry admits the synthetic provider.
func pk4ProducerTrial(t *testing.T, enabled bool) (pk4ManagedProducer, *pk4Delivery) {
	t.Helper()
	return pk4ProducerTrialFor(t, enabled, pk4TestBinding())
}

func pk4ProducerTrialFor(t *testing.T, enabled bool, b wire.LaunchBinding) (pk4ManagedProducer, *pk4Delivery) {
	t.Helper()
	d := pk4NewDelivery(t, enabled)
	e := mpEntryOf("project", 4, mpIntentOf(b.Epoch, leadregistry.OutcomeLaunched))
	e.Assignment.Head.Key.Home, e.Assignment.Head.BindingID = b.Home, b.BindingID
	e.Epoch, e.Intent.ID = b.Epoch, b.Intent
	e.Requested = leadregistry.Requested{Provider: "alpha", Version: "1.0", Model: "m-x",
		PermissionMode: "m-plan", Effort: "high", AccessMode: "sample"}
	e.Intent.ProfileDigest = e.Requested.Digest()
	encode := func(v any) []byte {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	agent := mpAgent()
	exe := agent.Argv[0]
	agent.Argv = []string{exe, "--mode=m-plan", "--model=m-x", "--effort=high"}
	agent.Env = []string{"ALPHA_OPT=1", "ALPHA_HOME=/h"}
	card := mpCard()
	card.Provider = managedprovision.CardProvider{Name: "alpha", Build: "1.0", PermissionMode: "m-plan",
		Class: "plan", RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true}
	inputs, err := managedprovision.DraftCard("project", mpWorkspace, []byte(`{}`), agent, mpProfile, card)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(lp.Canonical(d.in.Policy), &doc); err != nil {
		t.Fatal(err)
	}
	doc["files"] = append(doc["files"].([]any), json.RawMessage(
		`{"path_role":"startup-hooks","required":[{"path":["hook"],"type":"string","text":"guard"}],"allowed":[]}`))
	policy, err := lp.Decode(bytes.ReplaceAll(encode(doc), []byte("alpha-cli"), []byte(exe)), packtest.AlphaHelp())
	if err != nil {
		t.Fatal(err)
	}
	build := pack.Sandbox{
		Binds: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/hooks.json"},
		},
		Launch: &pack.Launch{
			Argv:            []string{exe, "--mode={permission_mode}", "--model={model}", "--effort={effort}"},
			Env:             map[string]string{"ALPHA_OPT": "1", "ALPHA_HOME": "/h"},
			Grammars:        map[pack.Slot]string{pack.ModelSlot: "^[a-z][a-z0-9.-]{0,31}$", pack.EffortSlot: "^(low|high)$"},
			PermissionModes: []pack.PermissionMode{{Name: "m-plan", Lead: true}},
		},
	}
	decl := map[string][]byte{
		pack.ManifestPath: encode(struct {
			Schema string `json:"schema"`
			pack.Manifest
		}{pack.DeclarationSchema, packtest.Alpha.Manifest()}),
		pack.SandboxPath: encode(map[string]any{"schema": pack.DeclarationSchema, "builds": map[string]pack.Sandbox{"1.0": build}}),
	}
	digest, err := pack.DeclarationDigest(decl)
	if err != nil {
		t.Fatal(err)
	}
	// Pin the hook document separately from the remote control policy.
	hooks := lp.Measurement{
		Dest: "/config/hooks.json", Kind: "file", BindRole: pack.ConfigOverlay,
		Role: "startup-hooks", ReadOnly: true, SHA256: pk4Digest([]byte(`{"hook":"guard"}`)),
	}
	d.spec.PolicyFiles = append(d.spec.PolicyFiles, wire.PolicyFile{
		Source: "rendered/hooks", Inside: hooks.Dest, SHA256: hooks.SHA256,
	})
	d.spec.Pack.DeclarationDigest = digest
	d.spec.Epoch, d.spec.IntentID = b.Epoch, b.Intent
	d.spec.RequestedProfile = encode(e.Requested)
	d.spec.ProfileDigest = e.Intent.ProfileDigest
	d.spec.Argv = agent.Argv
	d.spec.Env = []wire.LaunchEnv{{Name: "ALPHA_HOME", Value: "/h"}, {Name: "ALPHA_OPT", Value: "1"}}
	d.encode(t)
	d.in.Want.Pack = d.spec.Pack
	d.peer.binding = b
	d.peer.want = d.in.Want
	d.peer.hello.Packs = []wire.PackIdentity{d.spec.Pack}
	want := d.expected(pk4Agreement{Pack: d.spec.Pack, SpecDigest: d.in.Want.SpecDigest}, d.spec)
	want.Rows = append(want.Rows, hooks)
	p := pk4ManagedProducer{
		Approved: pk4Approved{
			Binding: b, DefinitionRevision: "7", DefinitionSHA256: pk4Digest(inputs),
			ProfileDigest: e.Intent.ProfileDigest, Provider: card.Provider,
			PolicyDigest: policy.Digest(), Recognizer: "plan", Want: d.in.Want, Manifest: want,
			Layout: pk4Layout{
				Config: "/config", Tree: "/tree", Skills: "/config/skills",
				Instructions: "/config/instructions", Other: []string{"/etc/hosts"},
			},
			HookSettings: []lp.Measurement{hooks},
		},
		Registry: e, Inputs: inputs, Declaration: decl, Policy: policy, DecodeFile: pk4ProducerSettings,
	}
	for i, f := range d.artifacts {
		p.Files = append(p.Files, pk4Source{
			Source: []string{"rendered/settings", "rendered/empty", "", "rendered/helpers", ""}[i],
			Dest:   f.dest, Kind: f.kind, Role: f.role, BindRole: f.bind, ReadOnly: f.readOnly, Data: []byte(f.body),
		})
	}
	p.Files = append(p.Files, pk4Source{
		Source: "rendered/hooks", Dest: "/config/hooks.json", Kind: "file", BindRole: pack.ConfigOverlay,
		Role: "startup-hooks", ReadOnly: true, Data: []byte(`{"hook":"guard"}`),
	})
	return p, d
}

func pk4ProducerSettings(role string, data []byte) ([]lp.Entry, error) {
	if role != "startup-hooks" {
		return pk4Settings(role, data)
	}
	// The synthetic hook format has exactly one valid rendering.
	if string(data) != `{"hook":"guard"}` {
		return nil, errPK4Managed
	}
	return []lp.Entry{{Path: []lp.Comp{"hook"}, Type: "string", Text: "guard"}}, nil
}

func pk4RepinDeclaration(t *testing.T, p *pk4ManagedProducer, d *pk4Delivery, raw []byte) {
	t.Helper()
	p.Declaration[pack.SandboxPath] = raw
	digest, err := pack.DeclarationDigest(p.Declaration)
	if err != nil || digest == d.spec.Pack.DeclarationDigest {
		t.Fatal("fixture did not change the declaration")
	}
	d.spec.Pack.DeclarationDigest = digest
	d.encode(t)
	p.Approved.Want.Pack = d.spec.Pack
	p.Approved.Want.SpecDigest = d.in.Want.SpecDigest
	p.Approved.Manifest.Identity.DeclarationDigest = digest
	p.Approved.Manifest.Identity.SpecDigest = d.in.Want.SpecDigest
}

func TestPK4ManagedProducerReservedDelivery(t *testing.T) {
	t.Run("other profile reservations", func(t *testing.T) {
		p, _ := pk4ProducerTrial(t, true)
		p.Approved.Layout.Other = []string{"/config/trust/child"}
		if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
			t.Fatal("accepted a trust entry above an occupied profile path")
		}
	})
	t.Run("recheck", func(t *testing.T) {
		p, d := pk4ProducerTrial(t, true)
		b := pk4TestBinding()
		in, err := p.produce(t.Context(), b)
		if err != nil {
			t.Fatal(err)
		}
		// Changing the caller's slice cannot change the approved layout.
		p.Approved.Layout.Other[0] = "/config/trust"
		spec := pk4DecodedSpec(d.spec, pack.Terminal)
		if _, err := in.managed.recheck(b, in, d.spec, spec); err != nil {
			t.Fatal(err)
		}
		// The trust destination is absent from the wire. Even matching
		// inventories cannot move it onto the pinned instruction file.
		p.Files[2].Dest = "/config/instructions"
		in.managed.approved.Manifest.Rows[2].Dest = p.Files[2].Dest
		if _, err := in.managed.recheck(b, in, d.spec, spec); !errors.Is(err, errPK4Managed) {
			t.Fatal("accepted a reserved trust destination at recheck")
		}
	})
	t.Run("store recheck", func(t *testing.T) {
		p, d := pk4ProducerTrial(t, true)
		b := pk4TestBinding()
		in, err := p.produce(t.Context(), b)
		if err != nil {
			t.Fatal(err)
		}
		// Exercise verification independently of declaration decoding.
		// A store has no wire row, even when the observation matches.
		store := pack.Bind{Role: pack.SessionStore, Kind: "folder", Inside: "/config/skills/state"}
		in.managed.binds = append(in.managed.binds, store)
		in.managed.stores = []string{store.Inside}
		if _, err := in.managed.recheck(b, in, d.spec, pk4DecodedSpec(d.spec, pack.Terminal)); !errors.Is(err, errPK4Managed) {
			t.Fatal("accepted a store under skills at recheck")
		}
	})
	for _, dest := range []string{"/config/skills", "/config/instructions"} {
		t.Run("trust"+dest, func(t *testing.T) {
			p, _ := pk4ProducerTrial(t, true)
			p.Files[2].Dest, p.Approved.Manifest.Rows[2].Dest = dest, dest
			if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
				t.Fatal("accepted trust entry on a reserved path")
			}
		})
		for _, optional := range []bool{false, true} {
			name := "selected"
			if optional {
				name = "omitted"
			}
			t.Run(name+dest, func(t *testing.T) {
				p, d := pk4ProducerTrial(t, true)
				store := pack.Bind{Role: pack.SessionStore, Kind: "folder", Inside: dest, Optional: optional}
				if optional {
					p.Approved.OptionalBinds = map[string]bool{dest: false}
				} else {
					p.SessionStores = []string{dest}
				}
				row, err := json.Marshal(store)
				if err != nil {
					t.Fatal(err)
				}
				raw := bytes.Replace(p.Declaration[pack.SandboxPath], []byte(`"binds":[`),
					[]byte(`"binds":[`+string(row)+","), 1)
				pk4RepinDeclaration(t, &p, d, raw)
				if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
					t.Fatal("accepted a declared store on a reserved path")
				}
			})
		}
	}
}

func TestPK4ManagedProducerDelivery(t *testing.T) {
	for _, change := range []string{"match", "missing store", "extra store", "changed store", "optional undecided", "optional absent", "optional injected"} {
		t.Run(change, func(t *testing.T) {
			p, d := pk4ProducerTrial(t, true)
			raw := bytes.Replace(p.Declaration[pack.SandboxPath], []byte(`"inside":"local"}`), []byte(
				`"inside":"local","optional":true},`+
					`{"role":"config-overlay","kind":"folder","inside":"/config/plugins","optional":true},`+
					`{"role":"session-store","kind":"folder","inside":"/config/sessions"}`), 1)
			pk4RepinDeclaration(t, &p, d, raw)
			p.Approved.OptionalBinds = map[string]bool{"/tree/local": true, "/config/plugins": false}
			p.SessionStores = []string{"/config/sessions"}
			switch change {
			case "missing store":
				p.SessionStores = nil
			case "extra store":
				p.SessionStores = append(p.SessionStores, "/config/other")
			case "changed store":
				p.SessionStores[0] = "/config/trust"
			case "optional undecided":
				delete(p.Approved.OptionalBinds, "/config/plugins")
			case "optional absent":
				p.Approved.OptionalBinds["/config/plugins"] = true
			case "optional injected":
				p.Approved.OptionalBinds["/tree/local"] = false
			}
			decoded := 0
			p.DecodeFile = func(role string, data []byte) ([]lp.Entry, error) {
				decoded++
				return pk4ProducerSettings(role, data)
			}
			b := pk4TestBinding()
			in, err := p.produce(t.Context(), b)
			if change != "match" {
				if !errors.Is(err, errPK4Managed) || decoded != 0 || !reflect.DeepEqual(in, pk4LaunchInput{}) {
					t.Fatal("expected refusal before policy decoding")
				}
				return
			}
			if err != nil || !bytes.Equal(in.Spec, d.in.Spec) || decoded != 2 {
				t.Fatalf("want exact wire bytes and just two policy documents, got %d decodes, %v", decoded, err)
			}
			// Approval is frozen. Candidate store observations, like the file
			// observations, must still agree before dial.
			p.Approved.OptionalBinds["/tree/local"] = false
			spec := pk4DecodedSpec(d.spec, pack.Terminal)
			if _, err := in.managed.recheck(b, in, d.spec, spec); err != nil {
				t.Fatal(err)
			}
			p.SessionStores[0] = "/config/other"
			if _, err := in.managed.recheck(b, in, d.spec, spec); !errors.Is(err, errPK4Managed) {
				t.Fatal("accepted a substituted session store at recheck")
			}
		})
	}

	t.Run("no config folder wire member", func(t *testing.T) {
		p, d := pk4ProducerTrial(t, true)
		raw := bytes.Replace(p.Declaration[pack.SandboxPath], []byte(`"binds":[`),
			[]byte(`"binds":[{"role":"config-overlay","kind":"folder","inside":"/config/plugins"},`), 1)
		pk4RepinDeclaration(t, &p, d, raw)
		p.Files = append(p.Files, pk4Source{
			Source: "rendered/plugins", Dest: "/config/plugins", Kind: "folder",
			BindRole: pack.ConfigOverlay, ReadOnly: true, Data: []byte{},
		})
		p.Approved.Manifest.Rows = append(p.Approved.Manifest.Rows, lp.Measurement{
			Dest: "/config/plugins", Kind: "folder", BindRole: pack.ConfigOverlay, ReadOnly: true, SHA256: pk4Digest(nil),
		})
		check := pk4ManagedCheck{approved: p.Approved, files: p.Files}
		var spec wire.LaunchSpec
		if _, err := check.render(&spec); !errors.Is(err, errPK4Managed) || len(spec.PolicyFiles) != len(d.spec.PolicyFiles) {
			t.Fatal("config folder rendered as a wire policy file")
		}
		if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
			t.Fatal("accepted unsupported config folder")
		}
	})
}

func TestPK4ManagedProducer(t *testing.T) {
	t.Run("agreement on independently encoded bytes", func(t *testing.T) {
		p, d := pk4ProducerTrial(t, true)
		drive := newManagedDrive(&managedDrive{})
		if drive.spec != nil {
			t.Fatal("production supplied a spec")
		}
		drive.spec = p.produce
		in, err := drive.spec(t.Context(), pk4TestBinding())
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(in.Spec, d.in.Spec) || in.Want != d.in.Want || in.managed.judged.RemoteControl != lp.StateOffByFile {
			t.Fatal("wrong spec, requirements or control")
		}
		n := pk4NewNet(d.peer.peer)
		h := pk4MustHolder(t, pk4Config0(n.dial))
		a, err := h.pk4Launch(t.Context(), in)
		seen := n.wait(t)
		if err != nil || a.SpecDigest != d.in.Want.SpecDigest || a.Pack != d.spec.Pack || a.Build != pk4Build ||
			a.Version != wire.LaunchAuthVersion || a.Class != pack.Plan || a.PolicyDigest != p.Policy.Digest() || a.FenceRecognizer != "plan" {
			t.Fatalf("agreement %+v, error %v", a, err)
		}
		if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 ||
			!bytes.Equal(seen[0].frames[2], d.in.Spec) || seen[0].end != io.EOF {
			t.Fatal("want proof, exact spec and close")
		}
	})

	for _, tc := range []struct {
		name   string
		change func(*pk4ManagedProducer)
	}{
		{"approved holder", func(p *pk4ManagedProducer) { p.Approved.Binding.Holder.Store += "2" }},
		{"registry assignment", func(p *pk4ManagedProducer) { p.Registry.Assignment.Head.BindingID += "2" }},
		{"registry home", func(p *pk4ManagedProducer) { p.Registry.Assignment.Head.Key.Home = mpAuthority }},
		{"registry role", func(p *pk4ManagedProducer) { p.Registry.Role = mrRole(t, "other") }},
		{"failed launch", func(p *pk4ManagedProducer) { p.Registry.Intent.Outcome = leadregistry.OutcomeFailed }},
		{"registry epoch", func(p *pk4ManagedProducer) { p.Registry.Epoch++ }},
		{"registry intent", func(p *pk4ManagedProducer) { p.Registry.Intent.ID = strings.Repeat("5", 32) }},
		{"no intent", func(p *pk4ManagedProducer) { p.Registry.Intent = nil }},
		{"intent digest", func(p *pk4ManagedProducer) { p.Registry.Intent.ProfileDigest = mpProfile }},
		{"profile outside matcher", func(p *pk4ManagedProducer) { p.Registry.Requested.AccessMode += "2" }},
		{"different approved profile", func(p *pk4ManagedProducer) { p.Approved.ProfileDigest = mpProfile }},
		{"changed canonical inputs", func(p *pk4ManagedProducer) {
			p.Inputs = bytes.Replace(p.Inputs, []byte(mpWorkspace), []byte("/srv/other"), 1)
		}},
		{"missing policy", func(p *pk4ManagedProducer) { p.Policy = nil }},
		{"missing build", func(p *pk4ManagedProducer) { p.Approved.Want.Build.Revision = "" }},
		{"missing hook", func(p *pk4ManagedProducer) { p.Approved.Want.HookFrame = 0 }},
		{"no hook settings pins", func(p *pk4ManagedProducer) { p.Approved.HookSettings = nil }},
		{"missing skills path", func(p *pk4ManagedProducer) { p.Approved.Layout.Skills = "" }},
		{"missing instruction path", func(p *pk4ManagedProducer) { p.Approved.Layout.Instructions = "" }},
		{"same core path", func(p *pk4ManagedProducer) { p.Approved.Layout.Instructions = p.Approved.Layout.Skills }},
		{"different tree pin", func(p *pk4ManagedProducer) { p.Approved.Layout.Tree = "/other" }},
		{"wrong hook document", func(p *pk4ManagedProducer) { p.Approved.HookSettings[0].Role = "other" }},
		{"wrong hook settings bytes", func(p *pk4ManagedProducer) { p.Approved.HookSettings[0].SHA256 = mpProfile }},
		{"helper as hook settings", func(p *pk4ManagedProducer) { p.Approved.HookSettings[0] = p.Approved.Manifest.Rows[3] }},
		{"duplicate hook settings", func(p *pk4ManagedProducer) {
			p.Approved.HookSettings = append(p.Approved.HookSettings, p.Approved.HookSettings[0])
		}},
		{"partial hook settings", func(p *pk4ManagedProducer) {
			missing := p.Approved.HookSettings[0]
			missing.Dest, missing.Role = "/etc/sample/hooks", "hooks"
			p.Approved.HookSettings = append(p.Approved.HookSettings, missing)
		}},
		{"missing session", func(p *pk4ManagedProducer) { p.Approved.Want.Session = false }},
		{"wrong policy", func(p *pk4ManagedProducer) { p.Approved.PolicyDigest = mpProfile }},
		{"declaration bytes", func(p *pk4ManagedProducer) {
			p.Declaration[pack.ManifestPath] = append([]byte(" "), p.Declaration[pack.ManifestPath]...)
		}},
		{"recognizer", func(p *pk4ManagedProducer) { p.Approved.Recognizer = "manual" }},
		{"no spec pin", func(p *pk4ManagedProducer) { p.Approved.Want.SpecDigest = "" }},
		{"manifest from other intent", func(p *pk4ManagedProducer) { p.Approved.Manifest.Identity.IntentID = strings.Repeat("6", 32) }},
		{"missing artifact", func(p *pk4ManagedProducer) { p.Files = p.Files[:4] }},
		{"duplicate", func(p *pk4ManagedProducer) { p.Files[1] = p.Files[0] }},
		{"duplicate source", func(p *pk4ManagedProducer) { p.Files[1].Source = p.Files[0].Source }},
		{"writable", func(p *pk4ManagedProducer) { p.Files[0].ReadOnly = false }},
		{"writable hooks", func(p *pk4ManagedProducer) { p.Files[5].ReadOnly = false }},
		{"changed settings", func(p *pk4ManagedProducer) { p.Files[0].Data = append(p.Files[0].Data, ' ') }},
		{"changed overlay", func(p *pk4ManagedProducer) { p.Files[1].Data = []byte("x") }},
		{"changed trust", func(p *pk4ManagedProducer) { p.Files[2].Data = []byte("[]") }},
		{"changed helper table", func(p *pk4ManagedProducer) { p.Files[3].Data = []byte("x") }},
		{"changed helper", func(p *pk4ManagedProducer) { p.Files[4].Data = []byte("x") }},
		{"no file parser", func(p *pk4ManagedProducer) { p.DecodeFile = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := pk4ProducerTrial(t, true)
			tc.change(&p)
			in, err := p.produce(t.Context(), pk4TestBinding())
			if err == nil || !reflect.DeepEqual(in, pk4LaunchInput{}) {
				t.Fatal("returned launch material despite mismatch")
			}
		})
	}

	for _, name := range []string{"missing", "optional"} {
		t.Run(name+" hook settings bind", func(t *testing.T) {
			p, d := pk4ProducerTrial(t, true)
			// Re-pin the declaration, spec and delivery manifest together.
			// The remaining policy and helpers are all measured read-only.
			// Keep the independent hook expectation and the card unchanged.
			raw := p.Declaration[pack.SandboxPath]
			if name == "missing" {
				raw = bytes.Replace(raw, []byte(`,{"role":"config-overlay","kind":"file","inside":"/config/hooks.json"}`), nil, 1)
				p.Files = p.Files[:5]
				p.Approved.Manifest.Rows = p.Approved.Manifest.Rows[:5]
				d.spec.PolicyFiles = d.spec.PolicyFiles[:1]
			} else {
				raw = bytes.Replace(raw, []byte(`"inside":"/config/hooks.json"`), []byte(`"inside":"/config/hooks.json","optional":true`), 1)
				p.Approved.OptionalBinds = map[string]bool{"/config/hooks.json": true}
			}
			pk4RepinDeclaration(t, &p, d, raw)
			if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
				t.Fatalf("want refusal without a required settings bind, got %v", err)
			}
		})
	}

	for _, name := range []string{"project", "argv", "env", "revision", "card class", "class", "no card"} {
		t.Run("pinned inputs/"+name, func(t *testing.T) {
			p, _ := pk4ProducerTrial(t, true)
			m, err := managedprovision.Decode(p.Inputs)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "project":
				m.Project = "other"
			case "argv":
				m.Agent.Argv[2] = "--model=m1"
			case "env":
				m.Agent.Env[1] = "ALPHA_HOME=/h2"
			case "revision":
				m.Card.Definition.Revision = "8"
			case "card class":
				m.Card.Provider.Class = "ask"
			case "class":
				m.Card.Provider.Class = "ask"
				p.Approved.Provider.Class = "ask"
			case "no card":
				m.Card = nil
			}
			p.Inputs, err = managedprovision.Encode(m)
			if err != nil {
				t.Fatal(err)
			}
			p.Approved.DefinitionSHA256 = pk4Digest(p.Inputs)
			if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, errPK4Managed) {
				t.Fatalf("want refusal even with matching definition digest, got %v", err)
			}
		})
	}

	t.Run("matching pins but wrong spec bytes", func(t *testing.T) {
		p, d := pk4ProducerTrial(t, true)
		sum := pk4Digest(append(d.in.Spec, '\n'))
		p.Approved.Want.SpecDigest, p.Approved.Manifest.Identity.SpecDigest = sum, sum
		if _, err := p.produce(t.Context(), pk4TestBinding()); !errors.Is(err, wire.RefuseSpecDigest) {
			t.Fatalf("want refusal against original bytes, got %v", err)
		}
	})

	t.Run("pinned forbidden setting", func(t *testing.T) {
		p, _ := pk4ProducerTrial(t, false)
		_, err := p.produce(t.Context(), pk4TestBinding())
		var r *lp.Refusal
		if !errors.As(err, &r) || r.Code != "file-refused" {
			t.Fatalf("want managed file refusal, got %v", err)
		}
	})

	for _, control := range []string{"managed", "remote_control", "workspace_hooks", "workspace_permission_rules"} {
		t.Run(control+" unavailable", func(t *testing.T) {
			p, _ := pk4ProducerTrial(t, true)
			var doc map[string]any
			if err := json.Unmarshal(lp.Canonical(p.Policy), &doc); err != nil {
				t.Fatal(err)
			}
			want := "managed-control-unavailable"
			if control == "managed" {
				delete(doc, "managed")
				want = "managed-unrecorded"
			} else {
				doc["managed"].(map[string]any)[control] = map[string]any{"by": "none", "evidence": map[string]string{"source": "doc", "ref": "manual/1"}}
			}
			raw, err := json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			p.Policy, err = lp.Decode(raw, packtest.AlphaHelp())
			if err != nil {
				t.Fatal(err)
			}
			p.Approved.PolicyDigest = p.Policy.Digest()
			_, err = p.produce(t.Context(), pk4TestBinding())
			var r *lp.Refusal
			if !errors.As(err, &r) || r.Code != want {
				t.Fatalf("want %s, got %v", want, err)
			}
		})
	}

	for _, name := range []string{"settings", "changed hooks", "writable hooks", "helper", "locator", "new digest", "file recheck", "holder", "policy"} {
		t.Run("before dial/"+name, func(t *testing.T) {
			p, d := pk4ProducerTrial(t, true)
			calls := 0
			p.DecodeFile = func(role string, data []byte) ([]lp.Entry, error) {
				if role == "settings" {
					calls++
					if name == "file recheck" && calls == 2 {
						return nil, nil
					}
				}
				return pk4ProducerSettings(role, data)
			}
			in, err := p.produce(t.Context(), pk4TestBinding())
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "settings":
				p.Files[0].Data[0] = ' '
			case "changed hooks":
				p.Files[5].Data[0] = ' '
			case "writable hooks":
				p.Files[5].ReadOnly = false
			case "helper":
				p.Files[4].Data[0] = ' '
				p.Approved.Manifest.Rows[4].SHA256 = pk4Digest(p.Files[4].Data)
			case "locator":
				p.Files[3].Source += "2"
			case "new digest":
				in.Spec = append(in.Spec, '\n')
				in.Want.SpecDigest = pk4Digest(in.Spec)
			case "policy":
				in.Policy = d.in.Policy
			}
			n := pk4NewNet(d.peer.peer)
			cfg := pk4Config0(n.dial)
			if name == "holder" {
				cfg.Binding.Holder.Store += "2"
			}
			h := pk4MustHolder(t, cfg)
			a, err := h.pk4Launch(t.Context(), in)
			n.wait(t)
			pk4NoDial(t, n)
			if err == nil || a != (pk4Agreement{}) {
				t.Fatal("expected refusal before dial")
			}
			var r *lp.Refusal
			if name == "file recheck" && (!errors.As(err, &r) || r.Code != "file-refused") {
				t.Fatalf("want independent managed recheck, got %v", err)
			}
		})
	}
}
