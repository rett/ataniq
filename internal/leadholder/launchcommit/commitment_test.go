package launchcommit

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
	"ataniq/internal/pack/packtest"
)

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const (
	exe      = "/ataniq/agent/bin/agent"
	request  = `{"provider":"alpha","version":"1.0","model":"m-x","effort":"high","permission_mode":"m-plan","access_mode":"sample"}`
	trust    = "trust = true\n"
	settings = `{"remote":false}`
	hooks    = `{"hook":"guard"}`
)

func fixture(t *testing.T) (Commitment, Inputs) {
	t.Helper()
	p, err := lp.Decode(bytes.ReplaceAll(packtest.AlphaPolicy(), []byte("alpha-cli"), []byte(exe)), packtest.AlphaHelp())
	if err != nil {
		t.Fatal(err)
	}
	build := pack.Sandbox{
		Binds: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/hooks.json"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.TreeOverlay, Kind: "file", Inside: ".settings", Optional: true},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/sessions"},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/archive", Optional: true},
		},
		Launch: &pack.Launch{
			Argv:            []string{exe, "--mode={permission_mode}", "--model={model}", "--effort={effort}"},
			Env:             map[string]string{"ALPHA_OPT": "1", "ALPHA_HOME": "/h"},
			Grammars:        map[pack.Slot]string{pack.ModelSlot: "^[a-z][a-z0-9.-]{0,31}$", pack.EffortSlot: "^(low|high)$"},
			PermissionModes: []pack.PermissionMode{{Name: "m-plan", Lead: true}},
		},
	}
	files := map[string][]byte{
		pack.ManifestPath: encode(t, struct {
			Schema string `json:"schema"`
			pack.Manifest
		}{pack.DeclarationSchema, packtest.Alpha.Manifest()}),
		pack.SandboxPath: encode(t, map[string]any{"schema": pack.DeclarationSchema, "builds": map[string]pack.Sandbox{"1.0": build}}),
	}
	decl, err := pack.DeclarationDigest(files)
	if err != nil {
		t.Fatal(err)
	}
	profile := sum([]byte("sandbox plan"))
	agent := managedprovision.Agent{Argv: []string{exe, "--mode=m-plan", "--model=m-x", "--effort=high"},
		HostPath: "/usr/lib/sample/agent", SHA256: sum([]byte("agent")), Env: []string{"ALPHA_HOME=/h", "ALPHA_OPT=1"}}
	card := managedprovision.Card{
		Definition: managedprovision.CardDefinition{Revision: "7"},
		Provider: managedprovision.CardProvider{Name: "alpha", Build: "1.0", PermissionMode: "m-plan", Class: "plan",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox: managedprovision.CardSandbox{Profile: "sample-profile", Revision: "4", Egress: "sample-egress", EgressRevision: "2"},
		Budget:  "sample budget",
	}
	def, err := managedprovision.DraftCard("project", "/srv/sample/ws", []byte(`{}`), agent, profile, card)
	if err != nil {
		t.Fatal(err)
	}
	artifact := func(dest, kind string, bind pack.BindRole, role, data, src string) Artifact {
		return Artifact{Measurement: lp.Measurement{Dest: dest, Kind: kind, BindRole: bind, Role: role, ReadOnly: true, SHA256: sum([]byte(data))},
			Source: src, HookSettings: role == "startup-hooks"}
	}
	c := Commitment{
		Schema: Schema, RegistryID: "project/lead", Provider: "alpha", Build: "1.0",
		Pack:        wire.PackIdentity{Name: "alpha@v2.0+abc123", DeclarationDigest: decl},
		HolderBuild: wire.HolderBuild{Module: "ataniq", Version: "v2.0", Revision: "abc123"}, HookFrame: 1,
		RequestedProfile: []byte(request), PolicyDigest: p.Digest(), Recognizer: "plan",
		DefinitionSHA256: sum(def), DefinitionRevision: "7", SandboxProfileDigest: profile,
		Template: Template{
			Argv: agent.Argv, Env: []wire.LaunchEnv{{Name: "ALPHA_HOME", Value: "/h"}, {Name: "ALPHA_OPT", Value: "1"}},
			PolicyFiles: []wire.PolicyFile{
				{Source: "rendered/settings", Inside: "/etc/sample/settings", SHA256: sum([]byte(settings))},
				{Source: "rendered/hooks", Inside: "/config/hooks.json", SHA256: sum([]byte(hooks))},
			},
			HelperTable: "rendered/table", TrustFile: []byte(trust),
			TreeOverlays: []wire.TreeOverlay{{Rel: "local", Source: "rendered/local", Dir: true}, {Rel: ".settings", Source: "rendered/empty"}},
		},
		Layout:   Layout{Config: "/config", Tree: "/tree", Skills: "/config/skills", Instructions: "/config/instructions", Other: []string{"/etc/hosts"}},
		Optional: map[string]bool{"/tree/.settings": true, "/config/archive": false},
		Artifacts: []Artifact{
			artifact("/etc/sample/settings", "file", pack.ProviderPolicy, "settings", settings, "rendered/settings"),
			artifact("/config/hooks.json", "file", pack.ConfigOverlay, "startup-hooks", hooks, "rendered/hooks"),
			artifact("/tree/local", "folder", pack.TreeOverlay, "", "", "rendered/local"),
			artifact("/tree/.settings", "file", pack.TreeOverlay, "", "", "rendered/empty"),
			artifact("/config/trust", "file", "", "trust-entry", trust, ""),
			artifact("/ataniq/hook/table.json", "file", "", "helper-table", `{"rows":[]}`, "rendered/table"),
			artifact("/ataniq/hook/ataniq-hook", "file", "", "helper-binary", "helper", ""),
		},
		Stores: []string{"/config/sessions"},
	}
	in := Inputs{
		Binding: wire.LaunchBinding{Role: "project/lead", Home: strings.Repeat("1", 64), BindingID: "binding-1",
			Holder: wire.LaunchHolder{Authority: strings.Repeat("2", 64), Store: "store-1", Incarnation: strings.Repeat("3", 32)},
			Epoch:  7, Intent: strings.Repeat("4", 32)},
		RequestedDigest: sum([]byte(request)), SandboxProfileDigest: profile, Definition: def, Declaration: files,
		Policy: p, HelperSHA256: sum([]byte("helper")),
	}
	return c, in
}

func TestExactLaunch(t *testing.T) {
	c, in := fixture(t)
	raw := encode(t, c)
	pin := sum(raw)
	got, err := Derive(raw, pin, in)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.LaunchSpec{
		Version: wire.LaunchSpecVersion, Pack: c.Pack, RegistryID: "project/lead", Epoch: 7, IntentID: strings.Repeat("4", 32),
		RequestedProfile: []byte(request), ProfileDigest: sum([]byte(request)),
		Argv:        []string{exe, "--mode=m-plan", "--model=m-x", "--effort=high"},
		Env:         []wire.LaunchEnv{{Name: "ALPHA_HOME", Value: "/h"}, {Name: "ALPHA_OPT", Value: "1"}},
		PolicyFiles: c.Template.PolicyFiles, HelperTable: "rendered/table", TreeOverlays: c.Template.TreeOverlays, TrustFile: []byte(trust),
	}
	expected, err := wire.EncodeLaunchSpec(want)
	if err != nil {
		t.Fatal(err)
	}
	req := wire.LaunchRequirements{Build: c.HolderBuild, Pack: c.Pack, SpecDigest: sum(expected), HookFrame: 1, Session: true}
	// Freeze both byte encodings. In particular a change to an embedded
	// type must not silently change what a schema 1 pin covers.
	if pin != "41fea7de7f78f62bdda182f18baf480a92dd8ec6a7ecdee1affdfe8fff13a52b" ||
		req.SpecDigest != "abf033a21a787fb6f5390744b9b86f39b0b58821df5270d9384320e9b36f5e6f" {
		t.Fatalf("commitment or launch encoding changed: %s %s", pin, req.SpecDigest)
	}
	if !bytes.Equal(expected, got.Payload) || got.Want != req {
		t.Fatal("incorrect launch bytes or requirements")
	}
	if _, err := wire.DecodeLaunchSpec(append(bytes.Clone(expected), ' '), got.Want.SpecDigest); err != wire.RefuseSpecDigest {
		t.Fatal("accepted reserialized payload")
	}
	id := lp.DeliveryIdentity{Pack: "alpha", Builtin: c.Pack.Name, DeclarationDigest: c.Pack.DeclarationDigest,
		Version: "1.0", Transport: pack.Terminal, ProfileDigest: in.RequestedDigest, SpecDigest: req.SpecDigest,
		Epoch: 7, RegistryID: "project/lead", IntentID: in.Binding.Intent, Config: "/config", Tree: "/tree"}
	if got.Manifest.Identity != id || !slices.Equal(got.Stores, c.Stores) || len(got.Manifest.Rows) != len(c.Artifacts) {
		t.Fatal("incorrect delivery identity or inventory")
	}
	if !slices.Equal(got.HookSettings, []lp.Measurement{c.Artifacts[1].Measurement}) {
		t.Fatal("expected only the designated hook file")
	}
	for i, a := range c.Artifacts {
		if got.Manifest.Rows[i] != a.Measurement {
			t.Fatalf("row %d differs", i)
		}
	}
	for _, change := range []func(*wire.LaunchBinding){
		func(b *wire.LaunchBinding) { b.Epoch++ },
		func(b *wire.LaunchBinding) { b.Intent = strings.Repeat("8", 32) },
	} {
		next := in
		change(&next.Binding)
		other, err := Derive(raw, pin, next)
		if err != nil || other.Want.SpecDigest == req.SpecDigest {
			t.Fatal("did not rebind static commitment")
		}
		s, err := wire.DecodeLaunchSpec(other.Payload, other.Want.SpecDigest)
		if err != nil || s.Epoch != next.Binding.Epoch || s.IntentID != next.Binding.Intent {
			t.Fatal("wrong launch")
		}
		s.Epoch, s.IntentID = want.Epoch, want.IntentID
		if !reflect.DeepEqual(s, want) {
			t.Fatal("binding changed static fields")
		}
	}
}

func TestOwnedDeliveryPins(t *testing.T) {
	c, in := fixture(t)
	// Exercise both hook file roles and an extra reserved path. Neither is
	// recoverable from wire policy files alone.
	c.Artifacts[0].HookSettings = true
	c.Layout.Other = append(c.Layout.Other, "/reserved")
	raw := encode(t, c)
	pin := sum(raw)
	got, err := Derive(raw, pin, in)
	if err != nil {
		t.Fatal(err)
	}
	other, err := Derive(raw, pin, in)
	if err != nil {
		t.Fatal(err)
	}
	clear(raw)
	clear(in.Definition)
	for _, data := range in.Declaration {
		clear(data)
	}
	other.Binds.Layout.CoreRows[0] = "/other"
	other.Binds.Declared[0].Inside = "/etc/other"
	other.Binds.Optional["/config/archive"] = true
	other.HookSettings[0].Role = "other"
	other.Manifest.Rows[1].Role = "other"
	other.Stores[0] = "/other"

	want := lp.DeliveryBinds{
		Layout: pack.BindLayout{Config: "/config", Tree: "/tree", CoreRows: []string{
			"/config", "/tree", "/ataniq/hook", "/config/skills", "/config/instructions", "/etc/hosts", "/reserved",
		}},
		Declared: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/hooks.json"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.TreeOverlay, Kind: "file", Inside: ".settings", Optional: true},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/sessions"},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/archive", Optional: true},
		},
		Optional: c.Optional,
	}
	if !reflect.DeepEqual(got.Binds, want) || !slices.Equal(got.Stores, c.Stores) ||
		!slices.Equal(got.HookSettings, []lp.Measurement{c.Artifacts[0].Measurement, c.Artifacts[1].Measurement}) {
		t.Fatal("lost or shared delivery pins")
	}
	id := got.Manifest.Identity
	measured := lp.DeliveryEvidence{Identity: id}
	for _, a := range c.Artifacts {
		measured.Rows = append(measured.Rows, a.Measurement)
	}
	if err := lp.VerifyBindDelivery(id, got.Binds, got.Manifest, measured, c.Stores); err != nil {
		t.Fatal(err)
	}
	if lp.VerifyBindDelivery(id, got.Binds, got.Manifest, measured, []string{"/config/sessions", "/config/archive"}) == nil {
		t.Fatal("accepted unselected archive")
	}
	got.HookSettings[0].SHA256 = sum([]byte("other"))
	if got.Manifest.Rows[0] != measured.Rows[0] {
		t.Fatal("hook pins alias manifest rows")
	}
}

func refused(t *testing.T, raw []byte, pin string, in Inputs) {
	t.Helper()
	if got, err := Derive(raw, pin, in); err != ErrInvalid || !reflect.DeepEqual(got, Result{}) {
		t.Fatal("expected closed refusal without partial results")
	}
}

func TestExternalPin(t *testing.T) {
	c, in := fixture(t)
	raw := encode(t, c)
	pin := sum(raw)
	for _, wrong := range []string{"", strings.ToUpper(pin), in.RequestedDigest, c.DefinitionSHA256, c.PolicyDigest} {
		refused(t, raw, wrong, in)
	}
	// These are internally consistent alternatives, including facts with
	// no wire representation. Only the independent static pin rules them out.
	for name, change := range map[string]func(*Commitment){
		"pack release": func(c *Commitment) {
			c.HolderBuild.Version = "v2.1"
			c.Pack.Name = "alpha@v2.1+abc123"
		},
		"holder":            func(c *Commitment) { c.HolderBuild.Modified = true },
		"hook selection":    func(c *Commitment) { c.Artifacts[0].HookSettings = true },
		"reservation":       func(c *Commitment) { c.Layout.Other[0] = "/reserved" },
		"locator":           func(c *Commitment) { c.Template.PolicyFiles[0].Source = "other"; c.Artifacts[0].Source = "other" },
		"table hash":        func(c *Commitment) { c.Artifacts[5].SHA256 = sum([]byte("other")) },
		"trust destination": func(c *Commitment) { c.Artifacts[4].Dest = "/config/other" },
		"store": func(c *Commitment) {
			c.Optional["/config/archive"] = true
			c.Stores = append(c.Stores, "/config/archive")
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, in := fixture(t)
			change(&c)
			other := encode(t, c)
			if _, err := Derive(other, sum(other), in); err != nil {
				t.Fatal("invalid alternative fixture")
			}
			refused(t, other, pin, in)
		})
	}
}

func TestStrictEncoding(t *testing.T) {
	c, in := fixture(t)
	raw := encode(t, c)
	for _, extra := range []string{`"Schema":"ataniq.launch-commitment/1",`, `"Epoch":7,`, `"IntentID":"launch",`, `"SpecDigest":"digest",`, `"unknown":null,`} {
		b := append([]byte("{"+extra), raw[1:]...)
		refused(t, b, sum(b), in)
	}
	for _, b := range [][]byte{
		append(bytes.Clone(raw), '\n'), raw[:len(raw)-1], bytes.Repeat([]byte(" "), MaxBytes+1),
		bytes.Replace(raw, []byte("RegistryID"), []byte("registryid"), 1),
		bytes.Replace(raw, []byte(`,"modified":false`), nil, 1),
	} {
		refused(t, b, sum(b), in)
	}
}

func TestTrustedInputs(t *testing.T) {
	for name, change := range map[string]func(*Inputs){
		"wrong role":       func(i *Inputs) { i.Binding.Role = "other/lead" },
		"missing home":     func(i *Inputs) { i.Binding.Home = "" },
		"bad holder":       func(i *Inputs) { i.Binding.Holder.Store = "../invalid" },
		"zero epoch":       func(i *Inputs) { i.Binding.Epoch = 0 },
		"bad intent":       func(i *Inputs) { i.Binding.Intent = "launch" },
		"requested digest": func(i *Inputs) { i.RequestedDigest = i.SandboxProfileDigest },
		"sandbox digest":   func(i *Inputs) { i.SandboxProfileDigest = i.RequestedDigest },
		"definition": func(i *Inputs) {
			i.Definition = bytes.Replace(i.Definition, []byte("sample budget"), []byte("another budget"), 1)
		},
		"declaration bytes": func(i *Inputs) { i.Declaration[pack.ManifestPath] = append(i.Declaration[pack.ManifestPath], ' ') },
		"missing policy":    func(i *Inputs) { i.Policy = nil },
		"helper":            func(i *Inputs) { i.HelperSHA256 = i.RequestedDigest },
	} {
		t.Run(name, func(t *testing.T) {
			c, in := fixture(t)
			raw := encode(t, c)
			change(&in)
			refused(t, raw, sum(raw), in)
		})
	}
}

func TestRequestedBytes(t *testing.T) {
	c, in := fixture(t)
	c.RequestedProfile = bytes.Replace([]byte(request), []byte("sample"), []byte("other"), 1)
	raw := encode(t, c)
	refused(t, raw, sum(raw), in)
	for _, s := range []string{
		request + " ", `{"pack":{},` + request[1:], `{"effort":"low",` + request[1:],
		strings.Replace(request, "sample", "", 1), strings.Replace(request, "alpha", "beta", 1),
		strings.Replace(request, "1.0", "1.1", 1), strings.Replace(request, "m-x", "m-y", 1),
		strings.Replace(request, "high", "low", 1), strings.Replace(request, "m-plan", "m-auto", 1),
	} {
		c.RequestedProfile = []byte(s)
		in.RequestedDigest = sum(c.RequestedProfile)
		raw := encode(t, c)
		refused(t, raw, sum(raw), in)
	}
}

func TestDefinitionEnvironmentOrder(t *testing.T) {
	c, in := fixture(t)
	m, err := managedprovision.Decode(in.Definition)
	if err != nil {
		t.Fatal(err)
	}
	slices.Reverse(m.Agent.Env)
	in.Definition, err = managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	c.DefinitionSHA256 = sum(in.Definition)
	// The same map in another order fails the sandbox's positional check.
	raw := encode(t, c)
	refused(t, raw, sum(raw), in)
	// Even matching lists must use the producer's canonical name order.
	slices.Reverse(c.Template.Env)
	raw = encode(t, c)
	refused(t, raw, sum(raw), in)
}

func TestInconsistentCommitment(t *testing.T) {
	for name, change := range map[string]func(*Commitment){
		"schema":        func(c *Commitment) { c.Schema = "ataniq.launch-commitment/2" },
		"unstamped":     func(c *Commitment) { c.HolderBuild.Revision = "" },
		"hook frame":    func(c *Commitment) { c.HookFrame = 0 },
		"pack":          func(c *Commitment) { c.Pack.Name = "beta@v2.0+abc123" },
		"pack version":  func(c *Commitment) { c.Pack.Name = "alpha@v2.1+abc123" },
		"pack revision": func(c *Commitment) { c.Pack.Name = "alpha@v2.0+def456" },
		"ambiguous revision": func(c *Commitment) {
			c.HolderBuild.Revision = "abc+123"
			c.Pack.Name = "alpha@v2.0+abc+123"
		},
		"policy":              func(c *Commitment) { c.PolicyDigest = c.DefinitionSHA256 },
		"recognizer":          func(c *Commitment) { c.Recognizer = "other" },
		"definition revision": func(c *Commitment) { c.DefinitionRevision = "8" },
		"argv":                func(c *Commitment) { c.Template.Argv[1] = "--mode=m-auto" },
		"environment":         func(c *Commitment) { c.Template.Env[0].Value = "/other" },
		"environment order":   func(c *Commitment) { slices.Reverse(c.Template.Env) },
		"duplicate env name":  func(c *Commitment) { c.Template.Env[1].Name = c.Template.Env[0].Name },
		"missing layout":      func(c *Commitment) { c.Layout.Other = nil },
		"missing choices":     func(c *Commitment) { c.Optional = nil },
		"oversized spec": func(c *Commitment) {
			c.Template.TrustFile = bytes.Repeat([]byte("x"), wire.MaxControlPayload)
			c.Artifacts[4].SHA256 = sum(c.Template.TrustFile)
		},
		"missing overlay":  func(c *Commitment) { c.Template.TreeOverlays = c.Template.TreeOverlays[:1] },
		"inline locator":   func(c *Commitment) { c.Artifacts[4].Source = "other" },
		"helper as hooks":  func(c *Commitment) { c.Artifacts[5].HookSettings = true },
		"unknown role":     func(c *Commitment) { c.Artifacts[4].Role = "other" },
		"mutable artifact": func(c *Commitment) { c.Artifacts[1].BindRole = pack.SessionStore },
		"missing policy":   func(c *Commitment) { c.Template.PolicyFiles = c.Template.PolicyFiles[1:] },
		"extra policy": func(c *Commitment) {
			c.Template.PolicyFiles = append(c.Template.PolicyFiles, c.Template.PolicyFiles[0])
		},
		"policy bytes":       func(c *Commitment) { c.Template.PolicyFiles[0].SHA256 = c.PolicyDigest },
		"policy destination": func(c *Commitment) { c.Template.PolicyFiles[0].Inside = "/etc/other" },
		"policy locator":     func(c *Commitment) { c.Template.PolicyFiles[0].Source = "rendered/other" },
		"unclean source":     func(c *Commitment) { c.Template.HelperTable = "../other"; c.Artifacts[5].Source = "../other" },
		"duplicate source": func(c *Commitment) {
			c.Template.HelperTable = c.Artifacts[0].Source
			c.Artifacts[5].Source = c.Template.HelperTable
		},
		"config folder": func(c *Commitment) { c.Artifacts[1].Kind = "folder" },
		"overlay kind":  func(c *Commitment) { c.Template.TreeOverlays[0].Dir = false },
		"overlay links": func(c *Commitment) {
			slices.Reverse(c.Template.TreeOverlays)
			c.Template.TreeOverlays[0].Source, c.Template.TreeOverlays[1].Source = c.Artifacts[2].Source, c.Artifacts[3].Source
		},
		"overlay contents":      func(c *Commitment) { c.Artifacts[3].SHA256 = c.PolicyDigest },
		"undeclared overlay":    func(c *Commitment) { c.Artifacts[3].Dest = "/tree/other"; c.Template.TreeOverlays[1].Rel = "other" },
		"trust":                 func(c *Commitment) { c.Template.TrustFile = []byte("different") },
		"reserved trust":        func(c *Commitment) { c.Artifacts[4].Dest = c.Layout.Instructions },
		"helper locator":        func(c *Commitment) { c.Template.HelperTable = "other" },
		"helper binary":         func(c *Commitment) { c.Artifacts = c.Artifacts[:6] },
		"duplicate artifact":    func(c *Commitment) { c.Artifacts = append(c.Artifacts, c.Artifacts[4]) },
		"hook settings":         func(c *Commitment) { c.Artifacts[1].HookSettings = false },
		"writable":              func(c *Commitment) { c.Artifacts[1].ReadOnly = false },
		"missing choice":        func(c *Commitment) { delete(c.Optional, "/config/archive") },
		"absent selected store": func(c *Commitment) { c.Optional["/config/archive"] = true },
		"missing store":         func(c *Commitment) { c.Stores = []string{} },
		"duplicate store":       func(c *Commitment) { c.Stores = append(c.Stores, c.Stores[0]) },
		"reserved store":        func(c *Commitment) { c.Layout.Other = []string{c.Stores[0] + "/child"} },
		"store as file":         func(c *Commitment) { c.Artifacts[1].Dest = c.Stores[0]; c.Template.PolicyFiles[1].Inside = c.Stores[0] },
	} {
		t.Run(name, func(t *testing.T) {
			c, in := fixture(t)
			change(&c)
			raw := encode(t, c)
			refused(t, raw, sum(raw), in)
		})
	}
}
