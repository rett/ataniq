package leaddaemon

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/pack"
	"ataniq/internal/pack/packtest"
)

// The trial policy has no managed section. Give the synthetic build one
// file control tied to its existing required boolean, so RecheckManaged
// must judge the delivered settings as well as argv, env and profile.
func pk4DeliveryPolicy(t *testing.T) *lp.Policy {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(packtest.AlphaPolicy(), &doc); err != nil {
		t.Fatal(err)
	}
	evidence := map[string]string{"source": "doc", "ref": "manual/1"}
	absent := map[string]any{"by": "absent", "evidence": evidence}
	doc["managed"] = map[string]any{
		"remote_control": map[string]any{
			"by": "file", "path_role": "settings", "path": []string{"items", "0"}, "evidence": evidence,
		},
		"workspace_hooks": absent, "workspace_permission_rules": absent,
		"dialogs": map[string]any{"mcp": absent, "plan_approval": absent, "question": absent, "trust": absent},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	p, err := lp.Decode(raw, packtest.AlphaHelp())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

type pk4Artifact struct {
	dest, kind string
	readOnly   bool
	bind       pack.BindRole
	role, body string
}

type pk4Delivery struct {
	*pk4Trial
	peer      *pk4Fake
	record    lp.DeliveryIdentity
	observed  lp.DeliveryIdentity
	artifacts []pk4Artifact
}

func pk4NewDelivery(t *testing.T, enabled bool) *pk4Delivery {
	t.Helper()
	x := pk4NewTrial(t)
	x.in.Policy = pk4DeliveryPolicy(t)
	rendered, err := json.Marshal(map[string]map[string]bool{"items": {"0": enabled}})
	if err != nil {
		t.Fatal(err)
	}
	x.spec.PolicyFiles = []wire.PolicyFile{{
		Source: "rendered/settings", Inside: "/etc/sample/settings", SHA256: pk4Digest(rendered),
	}}
	x.spec.TreeOverlays = []wire.TreeOverlay{{Rel: "local", Source: "rendered/empty", Dir: true}}
	x.encode(t)
	// Valid whitespace makes a decode/re-encode distinguishable even on success.
	x.in.Spec = append(x.in.Spec, '\n')
	x.in.Want.SpecDigest = pk4Digest(x.in.Spec)

	// Freeze the launch record before either peer or the measurements change.
	b, s := pk4TestBinding(), x.in.Snapshot
	settings := `{"items":{"0":true}}`
	if !enabled {
		settings = `{"items":{"0":false}}`
	}
	return &pk4Delivery{
		pk4Trial: x, peer: x.fake(t),
		record: lp.DeliveryIdentity{
			Pack: s.Pack, Builtin: x.in.Want.Pack.Name, DeclarationDigest: x.in.Want.Pack.DeclarationDigest,
			Version: s.Version, Transport: s.Transport, ProfileDigest: s.ProfileDigest, SpecDigest: x.in.Want.SpecDigest,
			Epoch: b.Epoch, RegistryID: b.Role, IntentID: b.Intent, Config: "/config", Tree: "/tree",
		},
		observed: lp.DeliveryIdentity{
			Pack: packtest.Alpha.Name(), Version: packtest.Alpha.Manifest().Builds[0].Version, Transport: pack.Terminal,
			Builtin: pk4AlphaPack.Name, DeclarationDigest: pk4AlphaPack.DeclarationDigest,
			Epoch: b.Epoch, RegistryID: b.Role, IntentID: b.Intent, Config: "/config", Tree: "/tree",
		},
		// Synthetic inside view, specified separately from the wire rows and
		// pins. Keep every mount, even one shadowing a previous destination.
		artifacts: []pk4Artifact{
			{"/etc/sample/settings", "file", true, pack.ProviderPolicy, "settings", settings},
			{"/tree/local", "folder", true, pack.TreeOverlay, "", ""},
			{"/config/trust", "file", true, "", "trust-entry", "{}"},
			{"/ataniq/hook/table.json", "file", true, "", "helper-table", "test table"},
			{"/ataniq/hook/ataniq-hook", "file", true, "", "helper-binary", "inert helper"},
		},
	}
}

// pk4Fake runs wire.VerifyLaunchAuthProof and wire.NegotiateLaunchAuth on
// net.Pipe, then checks epoch and intent as serve/prestart_linux.go does.
// The real server acknowledges the agreement without forwarding LaunchSpec
// to sandboxstart. Its probe spec and plan digest are different objects.
// This test supplies the missing handoff, typed file view and measurements.
// The pack identity is a fixture pin. No installed declaration, bind source,
// effective mount or provider consumption is attested. The callback records
// ordering only. Neither agreement nor VerifyDelivery supplies a signed go.
func (d *pk4Delivery) check(t *testing.T, release func(lp.DeliveryIdentity)) (string, error) {
	t.Helper()
	n := pk4NewNet(d.peer.peer)
	h := pk4MustHolder(t, pk4Config0(n.dial))
	a, err := h.pk4Launch(t.Context(), d.in)
	seen := n.wait(t)
	if err != nil {
		if a != (pk4Agreement{}) {
			t.Fatal("agreement despite refusal")
		}
		var se *pk4SpecError
		switch {
		case errors.As(err, &se):
			pk4NoDial(t, n)
			if se.Member == "spec" && !errors.Is(err, wire.RefuseSpecDigest) {
				t.Fatalf("want spec digest mismatch, got %v", err)
			}
			return se.Member, err
		case errors.Is(err, wire.RefuseBuild) && len(seen) == 1:
			if !seen[0].proved {
				pk4OnlyOffer(t, seen[0])
				return "hello build", err
			}
			if len(seen[0].frames) == 3 && bytes.Equal(seen[0].frames[2], d.in.Spec) {
				return "holder build", err
			}
		}
		t.Fatalf("unexpected agreement failure: %v", err)
	}
	if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 || seen[0].end != io.EOF {
		t.Fatal("want one authenticated offer, proof and spec, then EOF")
	}
	raw := seen[0].frames[2]
	if !bytes.Equal(raw, d.in.Spec) || a.Build != pk4Build || a.Version != wire.LaunchAuthVersion {
		t.Fatal("unexpected agreed bytes, holder build or protocol")
	}
	spec, err := wire.DecodeLaunchSpec(raw, a.SpecDigest)
	if err != nil {
		t.Fatal(err)
	}
	if len(spec.PolicyFiles) != 1 || len(spec.TreeOverlays) != 1 || spec.HelperTable != "rendered/helpers" {
		t.Fatal("unexpected fixture inventory")
	}
	want := d.expected(a, spec)
	got, installed := d.measure(raw, spec)
	if err := lp.VerifyDelivery(d.record, want, got); err != nil {
		return "delivery", err
	}
	if r := d.recheck(t, a, spec, installed); r != nil {
		return r.Code, r
	}
	release(d.record)
	return "", nil
}

func (d *pk4Delivery) expected(a pk4Agreement, spec wire.LaunchSpec) lp.DeliveryEvidence {
	file, overlay := spec.PolicyFiles[0], spec.TreeOverlays[0]
	kind := "file"
	if overlay.Dir {
		kind = "folder"
	}
	s := d.in.Snapshot
	return lp.DeliveryEvidence{
		Identity: lp.DeliveryIdentity{
			Pack: s.Pack, Builtin: a.Pack.Name, DeclarationDigest: a.Pack.DeclarationDigest,
			Version: s.Version, Transport: s.Transport, ProfileDigest: spec.ProfileDigest, SpecDigest: a.SpecDigest,
			Epoch: spec.Epoch, RegistryID: spec.RegistryID, IntentID: spec.IntentID, Config: "/config", Tree: "/tree",
		},
		// The spec names the table source only. Pin its contents and the
		// helper independently of the measured files.
		Rows: []lp.Measurement{
			{Dest: file.Inside, Kind: "file", ReadOnly: true, BindRole: pack.ProviderPolicy, Role: "settings", SHA256: file.SHA256},
			{Dest: "/tree/" + overlay.Rel, Kind: kind, ReadOnly: true, BindRole: pack.TreeOverlay, SHA256: pk4Digest(nil)},
			{Dest: "/config/trust", Kind: "file", ReadOnly: true, Role: "trust-entry", SHA256: pk4Digest(spec.TrustFile)},
			{Dest: "/ataniq/hook/table.json", Kind: "file", ReadOnly: true, Role: "helper-table", SHA256: pk4Digest([]byte("test table"))},
			{Dest: "/ataniq/hook/ataniq-hook", Kind: "file", ReadOnly: true, Role: "helper-binary", SHA256: pk4Digest([]byte("inert helper"))},
		},
	}
}

func (d *pk4Delivery) measure(raw []byte, spec wire.LaunchSpec) (lp.DeliveryEvidence, string) {
	got := lp.DeliveryEvidence{Identity: d.observed}
	got.Identity.ProfileDigest = pk4Digest(spec.RequestedProfile)
	got.Identity.SpecDigest = pk4Digest(raw)
	var installed string
	for _, f := range d.artifacts {
		got.Rows = append(got.Rows, lp.Measurement{
			Dest: f.dest, Kind: f.kind, ReadOnly: f.readOnly, BindRole: f.bind, Role: f.role, SHA256: pk4Digest([]byte(f.body)),
		})
		if f.dest == spec.PolicyFiles[0].Inside {
			installed = f.body
		}
	}
	return got, installed
}

func pk4Settings(role string, raw []byte) ([]lp.Entry, error) {
	if role != "settings" {
		return nil, errors.New("unknown fixture document")
	}
	var settings struct {
		Items map[string]bool `json:"items"`
	}
	if err := json.Unmarshal(raw, &settings, json.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	var entries []lp.Entry
	for key, value := range settings.Items {
		entries = append(entries, lp.Entry{Path: []lp.Comp{"items", key}, Type: "bool", Text: strconv.FormatBool(value)})
	}
	return entries, nil
}

func (d *pk4Delivery) recheck(t *testing.T, a pk4Agreement, spec wire.LaunchSpec, installed string) *lp.Refusal {
	t.Helper()
	file := spec.PolicyFiles[0]
	entries, err := pk4Settings("settings", []byte(installed))
	if err != nil {
		t.Fatal(err)
	}
	view := lp.FileView{PathRole: "settings", Dest: file.Inside, BytesSHA256: file.SHA256, InstalledSHA256: pk4Digest([]byte(installed)), Entries: entries}
	env := make(map[string]string)
	for _, e := range spec.Env {
		env[e.Name] = e.Value
	}
	s := d.in.Snapshot
	s.Requested = spec.RequestedProfile
	m, r := lp.RecheckManaged(pk4DeliveryPolicy(t), lp.Spec{
		Role: spec.RegistryID, Transport: pack.Terminal, Argv: spec.Argv, Env: env, ProfileDigest: spec.ProfileDigest,
	}, s, pk4Intent, lp.Inventory{{PathRole: "settings", Dest: file.Inside}}, []lp.FileView{view})
	if r != nil {
		return r
	}
	if m.PolicyDigest != a.PolicyDigest || m.Class != a.Class || m.Recognizer != a.FenceRecognizer || m.RemoteControl != lp.StateOffByFile {
		t.Fatal("managed verdict differs from agreement or lacks the file control")
	}
	return nil
}

func TestPK4Delivery(t *testing.T) {
	check := func(t *testing.T, d *pk4Delivery, refusal string) {
		t.Helper()
		var releases []lp.DeliveryIdentity
		stage, err := d.check(t, func(id lp.DeliveryIdentity) { releases = append(releases, id) })
		if stage != refusal || (err != nil) != (refusal != "") {
			t.Fatalf("refusal %q with %v, want %q", stage, err, refusal)
		}
		if err == nil {
			if len(releases) != 1 || releases[0] != d.record {
				t.Fatalf("want one release for the recorded launch, got %v", releases)
			}
		} else if len(releases) != 0 {
			t.Fatalf("released despite %v", err)
		}
	}
	t.Run("agreed and measured", func(t *testing.T) {
		check(t, pk4NewDelivery(t, true), "")
	})
	t.Run("matching hashes but forbidden setting", func(t *testing.T) {
		check(t, pk4NewDelivery(t, false), "file-refused")
	})
	t.Run("spec epoch", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		d.spec.Epoch++
		d.encode(t)
		check(t, d, "epoch")
	})
	t.Run("spec intent", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		d.spec.IntentID = strings.Repeat("5", 32)
		d.encode(t)
		check(t, d, "intent_id")
	})
	t.Run("spec bytes", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		d.in.Spec = bytes.TrimSpace(d.in.Spec)
		check(t, d, "spec")
	})
	t.Run("new agreement on re-encoded spec", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		// Both peers agree on the same JSON without the newline. Both
		// inventories will carry that digest. The original record must win.
		d.encode(t)
		d.peer.want = d.in.Want
		check(t, d, "delivery")
	})
	t.Run("daemon refuses build before proof", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		d.peer.hello.Build.Revision = "def456"
		check(t, d, "hello build")
	})
	t.Run("holder refuses build after proof", func(t *testing.T) {
		d := pk4NewDelivery(t, true)
		d.peer.want.Build.Revision = "def456"
		check(t, d, "holder build")
	})

	// These substitutions leave the authenticated exchange untouched.
	for _, tc := range []struct {
		name   string
		change func(*pk4Delivery)
	}{
		{"measured epoch", func(d *pk4Delivery) { d.observed.Epoch++ }},
		{"measured registry", func(d *pk4Delivery) { d.observed.RegistryID = "other/lead" }},
		{"measured intent", func(d *pk4Delivery) { d.observed.IntentID = strings.Repeat("5", 32) }},
		{"terminal build", func(d *pk4Delivery) { d.observed.Version += ".0" }},
		{"declaration hash", func(d *pk4Delivery) { d.observed.DeclarationDigest = pk4Digest([]byte("other")) }},
		{"policy hash", func(d *pk4Delivery) { d.artifacts[0].body += "\n" }},
		{"overlay moved", func(d *pk4Delivery) { d.artifacts[1].dest += "-other" }},
		{"overlay replaced with file", func(d *pk4Delivery) { d.artifacts[1].kind = "file" }},
		{"overlay omitted", func(d *pk4Delivery) { d.artifacts = append(d.artifacts[:1], d.artifacts[2:]...) }},
		{"overlay writable", func(d *pk4Delivery) { d.artifacts[1].readOnly = false }},
		{"overlay shadowed", func(d *pk4Delivery) { d.artifacts = append(d.artifacts, d.artifacts[1]) }},
		{"trust bytes", func(d *pk4Delivery) { d.artifacts[2].body += "\n" }},
		{"table bytes", func(d *pk4Delivery) { d.artifacts[3].body += "\n" }},
		{"helper bytes", func(d *pk4Delivery) { d.artifacts[4].body += "\n" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := pk4NewDelivery(t, true)
			tc.change(d)
			check(t, d, "delivery")
		})
	}
}
