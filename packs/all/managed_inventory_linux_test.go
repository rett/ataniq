//go:build linux && ataniq_canary

package all_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadcanary/provision/hookrender"
	hw "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/profile"
	mi "ataniq/internal/managedinventory"
	"ataniq/internal/pack"
	"ataniq/packs/holder"
)

// These are offline comparisons only. The binding, request, builtin label,
// staging paths, read-only status and inert helper are synthetic. Preview
// supplies files only. Neither historical launch policy admits a launch.
func inventoryBinding() hw.LaunchBinding {
	return hw.LaunchBinding{
		Role: "sample/lead", Home: digest([]byte("home")), BindingID: "binding",
		Epoch: 7, Intent: strings.Repeat("a", 32),
		Holder: hw.LaunchHolder{Authority: digest([]byte("authority")), Store: "store", Incarnation: strings.Repeat("b", 32)},
	}
}

// Build the approval before Preview from the holder-pinned declaration,
// historical files.golden and explicit expectations for the sample workspace.
func inventoryApproval(t *testing.T, b build, agent string, src hookrender.Source) (mi.Approval, []lp.Measurement) {
	t.Helper()
	binds, pin := pinnedBinds(t, b, src)
	binds.Layout.CheckExtraEnv = nil
	a := mi.Approval{
		Launch: mi.Launch{
			Binding: inventoryBinding(), Pack: b.name, Version: b.version,
			Builtin: string(b.name) + "@fixture+offline", DeclarationDigest: pin,
		},
		Binds: binds, HelperSHA256: fixtureHelperPin,
	}
	switch b.name {
	case "claude":
		a.Launch.Argv = []string{"claude", "--permission-mode=manual", "--strict-mcp-config"}
		if agent == "reviewer" {
			a.Launch.Argv = append(a.Launch.Argv, "--agent=reviewer")
		}
		a.Launch.Env = []hw.LaunchEnv{
			{Name: "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", Value: "1"},
			{Name: "DISABLE_TELEMETRY", Value: "1"},
		}
		a.Launch.RequestedProfile = []byte(`{"mode":"manual","agent":"` + agent + `"}`)
		a.Stores = []string{"/home/lead/.claude/projects"}
		a.Trust = mi.Trust{Workspace: "/work/sample", Dest: "/home/lead/.claude/.claude.json", Role: "trust-entry"}
		a.TrustFile = []byte(`{
  "hasCompletedOnboarding": true,
  "projects": {
    "/work/sample": {
      "hasTrustDialogAccepted": true
    }
  }
}
`)
	case "codex":
		a.Launch.Argv = []string{"codex", "--ask-for-approval=on-request", "--no-daemon", "--strict-config"}
		a.Launch.Env = []hw.LaunchEnv{}
		a.Launch.RequestedProfile = []byte(`{"mode":"on-request","agent":""}`)
		a.Stores = []string{"/home/lead/.codex/sessions"}
		a.Trust = mi.Trust{Workspace: "/work/sample", Dest: "/home/lead/.codex/config.toml", Role: "config"}
		a.TrustFile = []byte(`"projects"."/work/sample"."trust_level" = "untrusted"
`)
	default:
		t.Fatal("no historical approval", b.name)
	}
	rows := fixtureDelivery(t, b, "/work/sample", agent).Rows
	slices.SortFunc(rows, func(x, y lp.Measurement) int { return strings.Compare(x.Dest, y.Dest) })
	for _, row := range rows {
		m := mi.Mapping{Dest: row.Dest, Kind: row.Kind, Role: row.Role, BindRole: row.BindRole, ReadOnly: row.ReadOnly}
		if row.Role != "trust-entry" && row.Role != "helper-binary" {
			m.Source = "stage" + row.Dest
		}
		// Codex requirements also enable hooks and restrict them to managed hooks.
		switch row.Dest {
		case "/etc/claude-code/managed-settings.json", "/etc/codex/requirements.toml", "/etc/codex/hooks.json":
			m.HookSettings = true
		}
		a.Artifacts = append(a.Artifacts, mi.Artifact{Mapping: m, SHA256: row.SHA256})
	}
	return a, rows
}

func inventoryJSON(t *testing.T, v any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func inventoryPreview(t *testing.T, src hookrender.Source, s lp.Snapshot) mi.Rendered {
	t.Helper()
	files, err := src.Preview(s)
	if err != nil {
		t.Fatal(err)
	}
	pin, ok := holder.DeclarationDigest(s.Pack)
	if !ok {
		t.Fatal("missing holder pin")
	}
	build := src.Declaration.Sandbox[s.Version]
	// Synthetic terminal arguments for these two templates only. Exercise
	// the declaration's slots without recording help or changing policy.
	l := mi.Launch{
		Binding: inventoryBinding(), Pack: src.Declaration.Manifest.Name, Version: s.Version,
		DeclarationDigest: pin, Builtin: string(s.Pack) + "@fixture+offline", Env: []hw.LaunchEnv{},
		RequestedProfile: inventoryJSON(t, struct {
			Mode  string `json:"mode"`
			Agent string `json:"agent"`
		}{s.Mode, s.Agent}),
	}
	for _, arg := range build.Launch.Argv {
		prefix, slot, found := strings.Cut(arg, "=")
		if found {
			switch slot {
			case "{permission_mode}":
				arg = prefix + "=" + s.Mode
			case "{agent}":
				if s.Agent == "" {
					continue
				}
				arg = prefix + "=" + s.Agent
			case "{effort}", "{resume}", "{model}":
				continue
			default:
				t.Fatal("unexpected template argument", arg)
			}
		}
		l.Argv = append(l.Argv, arg)
	}
	for _, name := range slices.Sorted(maps.Keys(build.Launch.Env)) {
		l.Env = append(l.Env, hw.LaunchEnv{Name: name, Value: build.Launch.Env[name]})
	}
	r := mi.Rendered{Launch: l}
	add := func(dest, kind, role string, bind pack.BindRole, content string) {
		m := mi.Mapping{Dest: dest, Kind: kind, Role: role, BindRole: bind, ReadOnly: true,
			HookSettings: role == "provider-policy" || role == "managed-hooks"}
		if role != "helper-binary" && role != "trust-entry" {
			m.Source = path.Join("stage", dest)
		}
		r.Sources = append(r.Sources, mi.Source{Mapping: m, Data: []byte(content)})
	}
	for _, doc := range files.Documents {
		var bind pack.BindRole
		for _, d := range build.Binds {
			if d.Inside == doc.Dest || d.Kind == "folder" && strings.HasPrefix(doc.Dest, d.Inside+"/") {
				bind = d.Role
			}
		}
		if doc.Role == "trust-entry" || doc.Role == "config" {
			r.Trust = mi.Trust{Workspace: src.Layout.Tree, Dest: doc.Dest, Role: doc.Role}
		}
		add(doc.Dest, "file", doc.Role, bind, doc.Content)
	}
	for _, d := range build.Binds {
		switch d.Role {
		case pack.ConfigOverlay:
			if d.Kind == "folder" {
				add(d.Inside, d.Kind, "", d.Role, "")
			}
		case pack.SessionStore:
			r.Stores = append(r.Stores, d.Inside)
		}
	}
	for _, d := range files.TreeOverlays {
		add(path.Join(src.Layout.Tree, d.Inside), d.Kind, "", d.Role, "")
	}
	add("/ataniq/hook/table.json", "file", "helper-table", "", files.HelperTable)
	add("/ataniq/hook/ataniq-hook", "file", "helper-binary", "", "synthetic hook helper\n")
	slices.SortFunc(r.Sources, func(x, y mi.Source) int { return strings.Compare(x.Dest, y.Dest) })
	return r
}

// Construct the expected v2 bytes and delivery pins independently of Project.
// The holder must be able to use these with fresh measurements in preview
// order, even though the request carries the approved destination order.
func inventoryPins(t *testing.T, a mi.Approval, rows []lp.Measurement) mi.Result {
	t.Helper()
	l, b := a.Launch, a.Binds
	raw := inventoryJSON(t, struct {
		Schema       string
		Launch       mi.Launch
		Config, Tree string
		CoreRows     []string
		Declared     []pack.Bind
		Optional     map[string]bool
		Artifacts    []mi.Artifact
		Stores       []string
		Trust        mi.Trust
	}{"ataniq.managed-inventory/2", l, b.Layout.Config, b.Layout.Tree, b.Layout.CoreRows,
		b.Declared, b.Optional, a.Artifacts, a.Stores, a.Trust})
	id := lp.DeliveryIdentity{
		Pack: l.Pack, Builtin: l.Builtin, DeclarationDigest: l.DeclarationDigest, Version: l.Version,
		Transport: pack.Terminal, ProfileDigest: digest(l.RequestedProfile), SpecDigest: digest(raw),
		Epoch: l.Binding.Epoch, RegistryID: l.Binding.Role, IntentID: l.Binding.Intent,
		Config: b.Layout.Config, Tree: b.Layout.Tree,
	}
	e := lp.DeliveryEvidence{Identity: id, Rows: rows}
	return mi.Result{Payload: raw, Identity: id, Binds: b, Evidence: e, PinsSHA256: deliveryPin(t, b, e)}
}

func TestManagedInventoryPreview(t *testing.T) {
	for _, b := range builds {
		agents := []string{""}
		if b.name == "claude" {
			agents = append(agents, "reviewer")
		}
		for _, agent := range agents {
			t.Run(path.Join(string(b.name), b.version, agent), func(t *testing.T) {
				src := source(t, profile.Runtime(b.name), "sample")
				a, rows := inventoryApproval(t, b, agent, src)
				want := inventoryPins(t, a, rows)
				s := lp.Snapshot{Pack: b.name, Version: b.version, Transport: pack.Terminal, Role: "sample/lead", Agent: agent, Mode: "on-request"}
				if b.name == "claude" {
					s.Mode = "manual"
				}
				r := inventoryPreview(t, src, s)
				p, err := mi.Project(a, r)
				if err != nil || !reflect.DeepEqual(p, want) {
					t.Fatal("preview differs from historical pins", err)
				}
				measured := lp.DeliveryEvidence{Identity: want.Identity, Rows: previewRows(t, src, s)}
				got, err := mi.Verify(a, want.Identity, p.Payload, measured, r.Stores)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatal("holder differs from historical pins", err)
				}
				c := checkInventoryRequest(t, a, want, got)
				checkInventoryRefusals(t, a, r, want, measured, c)
			})
		}
	}
}

// Only the wrapper, manifest and sandbox profile use placeholder digests.
// Bind the exact launch, helper, payload and inventory.
func checkInventoryRequest(t *testing.T, a mi.Approval, want, got mi.Result) deliverywire.Context {
	t.Helper()
	c := deliverywire.Context{
		BindingSHA256: digest(inventoryJSON(t, a.Launch.Binding)),
		WrapperSHA256: digest([]byte("fixture wrapper")), ManifestSHA256: digest([]byte("fixture manifest")),
		SandboxProfileSHA256: digest([]byte("fixture sandbox")), SpecSHA256: want.Identity.SpecDigest,
		HelperSHA256: fixtureHelperPin, PinsSHA256: want.PinsSHA256,
	}
	h, frame, key, err := deliverywire.NewRequest(c, got.Identity, got.Binds, got.Evidence)
	// v1 length, challenge, context digest, canonical pins and MAC.
	const contextStart, pinsStart, mac = 4 + 32, 4 + 32 + 32, 32
	contextHash := sha256.Sum256(inventoryJSON(t, c))
	if err != nil || h == (deliverywire.Holder{}) || key == (deliverywire.Key{}) ||
		len(frame) <= pinsStart+mac || len(frame) > deliverywire.MaxRequestBytes ||
		!bytes.Equal(frame[contextStart:pinsStart], contextHash[:]) ||
		digest(frame[pinsStart:len(frame)-mac]) != want.PinsSHA256 {
		t.Fatal("wrong delivery request", err)
	}
	return c
}

func refuseInventory(t *testing.T, got mi.Result, err error) {
	t.Helper()
	if err != mi.ErrInvalid || !reflect.DeepEqual(got, mi.Result{}) {
		t.Fatal("expected inventory refusal with zero result")
	}
}

func checkInventoryRefusals(t *testing.T, a mi.Approval, r mi.Rendered, want mi.Result, measured lp.DeliveryEvidence, c deliverywire.Context) {
	t.Helper()
	t.Run("launch", func(t *testing.T) {
		other := r
		other.Launch.Argv = slices.Clone(r.Launch.Argv)
		other.Launch.Argv[1] += "-other"
		got, err := mi.Project(a, other)
		refuseInventory(t, got, err)
	})
	for i, src := range r.Sources {
		if src.Dest != a.Trust.Dest && src.Role != "agent" {
			continue
		}
		t.Run(src.Role, func(t *testing.T) {
			other := r
			other.Sources = slices.Clone(r.Sources)
			bad := measured
			bad.Rows = slices.Clone(measured.Rows)
			j := slices.IndexFunc(bad.Rows, func(row lp.Measurement) bool { return row.Dest == src.Dest })
			if src.Role == "agent" {
				other.Sources = slices.Delete(other.Sources, i, i+1)
				bad.Rows = slices.Delete(bad.Rows, j, j+1)
				// Give the empty agents folder a consistent new digest.
				for k, row := range bad.Rows {
					if row.Dest == path.Dir(src.Dest) {
						bad.Rows[k].SHA256 = digest(nil)
					}
				}
			} else {
				data := bytes.Replace(src.Data, []byte(`"untrusted"`), []byte(`"trusted"`), 1)
				if src.Role == "trust-entry" {
					data = bytes.Replace(src.Data, []byte(`"hasTrustDialogAccepted": true`), []byte(`"hasTrustDialogAccepted": false`), 1)
				}
				other.Sources[i].Data = data
				bad.Rows[j].SHA256 = digest(data)
			}
			got, err := mi.Project(a, other)
			refuseInventory(t, got, err)
			got, err = mi.Verify(a, want.Identity, want.Payload, bad, r.Stores)
			refuseInventory(t, got, err)
			slices.SortFunc(bad.Rows, func(x, y lp.Measurement) int { return strings.Compare(x.Dest, y.Dest) })
			if deliveryPin(t, a.Binds, bad) == c.PinsSHA256 {
				t.Fatal("altered inventory kept the approved pin")
			}
			refuseDeliveryRequest(t, src.Role, c, a.Binds, bad)
		})
	}
}
