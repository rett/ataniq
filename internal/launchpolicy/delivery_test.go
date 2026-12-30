package launchpolicy

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/pack"
)

func deliverySum(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
}

func syntheticDelivery() DeliveryEvidence {
	agent := deliverySum("definition")
	return DeliveryEvidence{
		Identity: DeliveryIdentity{
			Pack: "sample", Builtin: "sample@2.0+build+r1", DeclarationDigest: deliverySum("declaration"),
			Version: "1.0", Transport: pack.Terminal, ProfileDigest: deliverySum("profile"),
			SpecDigest: deliverySum("encoded spec"), Epoch: 7, RegistryID: "sample/lead", IntentID: "launch-1",
			Config: "/config", Tree: "/tree",
		},
		Rows: []Measurement{
			{"/etc/sample/settings", "file", true, pack.ProviderPolicy, "settings", deliverySum("policy")},
			{"/config/agents/example", "file", true, pack.ConfigOverlay, "agent", agent},
			{"/config/agents", "folder", true, pack.ConfigOverlay, "", deliverySum("example " + agent + "\n")},
			{"/config/trust", "file", true, "", "trust-entry", deliverySum("trust")},
			{"/tree/local", "folder", true, pack.TreeOverlay, "", deliverySum("")},
			{"/ataniq/hook/table.json", "file", true, "", "helper-table", deliverySum("table")},
			{"/ataniq/hook/ataniq-hook", "file", true, "", "helper-binary", deliverySum("fixture helper")},
		},
	}
}

func TestDeliveryIdentity(t *testing.T) {
	expected, observed := syntheticDelivery(), syntheticDelivery()
	launch := expected.Identity
	slices.Reverse(observed.Rows)
	if err := VerifyDelivery(launch, expected, observed); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*DeliveryIdentity)
	}{
		{"pack", func(id *DeliveryIdentity) { id.Pack, id.Builtin = "other", "other@2.0+build+r1" }},
		{"revision", func(id *DeliveryIdentity) { id.Builtin = "sample@2.0+build+r2" }},
		{"declaration", func(id *DeliveryIdentity) { id.DeclarationDigest = deliverySum("other declaration") }},
		{"terminal version", func(id *DeliveryIdentity) { id.Version = "1.0.0" }},
		{"transport", func(id *DeliveryIdentity) { id.Transport = pack.Protocol }},
		{"profile", func(id *DeliveryIdentity) { id.ProfileDigest = deliverySum("other profile") }},
		{"spec bytes", func(id *DeliveryIdentity) { id.SpecDigest = deliverySum("encoded spec ") }},
		{"epoch", func(id *DeliveryIdentity) { id.Epoch++ }},
		{"registry", func(id *DeliveryIdentity) { id.RegistryID = "other/lead" }},
		{"intent", func(id *DeliveryIdentity) { id.IntentID = "launch-2" }},
		{"config root", func(id *DeliveryIdentity) { id.Config = "/other" }},
		{"tree root", func(id *DeliveryIdentity) { id.Tree = "/other" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want, got := expected, observed
			tc.change(&want.Identity)
			tc.change(&got.Identity)
			if VerifyDelivery(launch, want, observed) == nil || VerifyDelivery(launch, expected, got) == nil ||
				VerifyDelivery(launch, want, got) == nil {
				t.Fatal("accepted substituted delivery identity")
			}
		})
	}
}

// Even unanimous agreement cannot supply missing or unsupported evidence.
func TestDeliveryInvalidEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*DeliveryEvidence)
	}{
		{"empty identity", func(d *DeliveryEvidence) { d.Identity = DeliveryIdentity{} }},
		{"other builtin", func(d *DeliveryEvidence) { d.Identity.Builtin = "other@2.0+r1" }},
		{"no revision", func(d *DeliveryEvidence) { d.Identity.Builtin = "sample@2.0" }},
		{"no declaration", func(d *DeliveryEvidence) { d.Identity.DeclarationDigest = "" }},
		{"no version", func(d *DeliveryEvidence) { d.Identity.Version = "" }},
		{"protocol", func(d *DeliveryEvidence) { d.Identity.Transport = pack.Protocol }},
		{"zero profile", func(d *DeliveryEvidence) { d.Identity.ProfileDigest = strings.Repeat("0", 64) }},
		{"empty spec", func(d *DeliveryEvidence) { d.Identity.SpecDigest = deliverySum("") }},
		{"bad spec digest", func(d *DeliveryEvidence) { d.Identity.SpecDigest = strings.ToUpper(d.Identity.SpecDigest) }},
		{"no epoch", func(d *DeliveryEvidence) { d.Identity.Epoch = 0 }},
		{"no registry", func(d *DeliveryEvidence) { d.Identity.RegistryID = "" }},
		{"no intent", func(d *DeliveryEvidence) { d.Identity.IntentID = "" }},
		{"empty", func(d *DeliveryEvidence) { d.Rows = nil }},
		{"no policy", func(d *DeliveryEvidence) { d.Rows = d.Rows[1:] }},
		{"only policy", func(d *DeliveryEvidence) { d.Rows = d.Rows[:1] }},
		{"unlisted definition", func(d *DeliveryEvidence) { d.Rows = slices.Delete(d.Rows, 1, 2) }},
		{"incomplete folder", func(d *DeliveryEvidence) { d.Rows[2].SHA256 = deliverySum("") }},
		{"no helper table", func(d *DeliveryEvidence) { d.Rows = slices.Delete(d.Rows, 5, 6) }},
		{"no helper binary", func(d *DeliveryEvidence) { d.Rows = d.Rows[:6] }},
		{"empty helper", func(d *DeliveryEvidence) { d.Rows[6].SHA256 = deliverySum("") }},
		{"moved helper", func(d *DeliveryEvidence) { d.Rows[6].Dest = "/other" }},
		{"duplicate", func(d *DeliveryEvidence) { d.Rows = append(d.Rows, d.Rows[0]) }},
		{"writable", func(d *DeliveryEvidence) { d.Rows[1].ReadOnly = false }},
		{"unclean destination", func(d *DeliveryEvidence) { d.Rows[1].Dest = "/config/../other" }},
		{"no role", func(d *DeliveryEvidence) { d.Rows[1].Role = "" }},
		{"session", func(d *DeliveryEvidence) { d.Rows[2].BindRole = pack.SessionStore }},
		{"unknown kind", func(d *DeliveryEvidence) { d.Rows[0].Kind = "link" }},
		{"missing digest", func(d *DeliveryEvidence) { d.Rows[0].SHA256 = "" }},
		{"nonempty tree", func(d *DeliveryEvidence) { d.Rows[4].SHA256 = deliverySum("extra") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := syntheticDelivery()
			tc.change(&d)
			if VerifyDelivery(d.Identity, d, d) == nil {
				t.Fatal("accepted invalid evidence")
			}
		})
	}
}

func TestDeliveryArtifacts(t *testing.T) {
	want := syntheticDelivery()
	refuse := func(t *testing.T, label string, changed []Measurement) {
		t.Helper()
		other := DeliveryEvidence{Identity: want.Identity, Rows: changed}
		if VerifyDelivery(want.Identity, want, other) == nil || VerifyDelivery(want.Identity, other, want) == nil {
			t.Errorf("accepted %s", label)
		}
	}
	for i, row := range want.Rows {
		t.Run(row.Dest, func(t *testing.T) {
			refuse(t, "omission", slices.Delete(slices.Clone(want.Rows), i, i+1))
			refuse(t, "duplicate", append(slices.Clone(want.Rows), row))
			shadow := row
			shadow.ReadOnly = false
			refuse(t, "writable shadow", append(slices.Clone(want.Rows), shadow))
			change := func(label string, edit func(*Measurement)) {
				rows := slices.Clone(want.Rows)
				edit(&rows[i])
				refuse(t, label, rows)
			}
			change("writable", func(m *Measurement) { m.ReadOnly = false })
			change("destination", func(m *Measurement) { m.Dest += ".other" })
			change("role", func(m *Measurement) { m.Role = "other" })
			change("bind role", func(m *Measurement) { m.BindRole = pack.SessionStore })
			change("digest", func(m *Measurement) { m.SHA256 = deliverySum("other") })
			change("kind", func(m *Measurement) {
				if m.Kind == "file" {
					m.Kind = "folder"
				} else {
					m.Kind = "file"
				}
			})
		})
	}
}

func TestDeliveryFolderDigest(t *testing.T) {
	d := syntheticDelivery()
	d.Rows = append(d.Rows,
		Measurement{"/config/agents/a/file", "file", true, pack.ConfigOverlay, "config", deliverySum("config")},
		Measurement{"/config/agents-extra", "file", true, pack.ConfigOverlay, "extra", deliverySum("extra")},
	)
	d.Rows[2].SHA256 = deliverySum("a/file " + deliverySum("config") + "\nexample " + deliverySum("definition") + "\n")
	if err := VerifyDelivery(d.Identity, d, d); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryImpossibleLayout(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*DeliveryEvidence)
	}{
		{"missing config root", func(d *DeliveryEvidence) { d.Identity.Config = "" }},
		{"overlapping roots", func(d *DeliveryEvidence) {
			d.Identity.Tree = "/config/tree"
			d.Rows[4].Dest = "/config/tree/local"
		}},
		{"tree over helper", func(d *DeliveryEvidence) {
			d.Identity.Tree = "/ataniq/hook"
			d.Rows[4].Dest = "/ataniq/hook/local"
		}},
		{"policy at root", func(d *DeliveryEvidence) { d.Rows[0].Dest = "/etc" }},
		{"policy outside etc", func(d *DeliveryEvidence) { d.Rows[0].Dest = "/etc-old/settings" }},
		{"policy over helper", func(d *DeliveryEvidence) { d.Rows[0].Dest = "/ataniq/hook" }},
		{"policy under config", func(d *DeliveryEvidence) { d.Rows[0].Dest = "/config/settings" }},
		{"config prefix", func(d *DeliveryEvidence) { d.Rows[1].Dest = "/config-old/doc" }},
		{"config mount", func(d *DeliveryEvidence) { d.Rows[2].Dest = "/config" }},
		{"config in tree", func(d *DeliveryEvidence) { d.Rows[2].Dest = "/tree/agents" }},
		{"policy in folder", func(d *DeliveryEvidence) { d.Rows[1].BindRole = pack.ProviderPolicy }},
		{"tree mount", func(d *DeliveryEvidence) { d.Rows[4].Dest = "/tree" }},
		{"tree prefix", func(d *DeliveryEvidence) { d.Rows[4].Dest = "/tree-old/local" }},
		{"tree in config", func(d *DeliveryEvidence) { d.Rows[4].Dest = "/config/local" }},
		{"tree metadata", func(d *DeliveryEvidence) { d.Rows[4].Dest = "/tree/.git/config" }},
		{"tree pattern", func(d *DeliveryEvidence) { d.Rows[4].Dest = "/tree/rules[1]" }},
		{"nested trust", func(d *DeliveryEvidence) { d.Rows[3].Dest = "/config/local/trust" }},
		{"trust outside config", func(d *DeliveryEvidence) { d.Rows[3].Dest = "/etc/trust" }},
		{"duplicate document role", func(d *DeliveryEvidence) { d.Rows[1].Role = d.Rows[0].Role }},
		{"policy file ancestor", func(d *DeliveryEvidence) {
			d.Rows = append(d.Rows, Measurement{"/etc/sample/settings/sub/file", "file", true, pack.ProviderPolicy, "hooks", deliverySum("hooks")})
		}},
		{"file ancestor inside folder", func(d *DeliveryEvidence) {
			d.Rows = append(d.Rows, Measurement{"/config/agents/example/sub/file", "file", true, pack.ConfigOverlay, "extra", deliverySum("extra")})
		}},
		{"trust file ancestor", func(d *DeliveryEvidence) { d.Rows[2].Dest = "/config/trust/more" }},
		{"helper file ancestor", func(d *DeliveryEvidence) {
			d.Rows[1].Dest = "/ataniq/hook/table.json/sub/file"
		}},
		{"nested config folders", func(d *DeliveryEvidence) {
			d.Rows = append(d.Rows, Measurement{"/config/agents/nested", "folder", true, pack.ConfigOverlay, "", deliverySum("")})
		}},
		{"nested empty tree overlays", func(d *DeliveryEvidence) {
			d.Rows = append(d.Rows, Measurement{"/tree/local/nested", "folder", true, pack.TreeOverlay, "", deliverySum("")})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := syntheticDelivery()
			tc.change(&want)
			// Keep hashes consistent so they cannot mask a layout error.
			for i, row := range want.Rows {
				if row.Kind == "folder" {
					want.Rows[i].SHA256 = FolderDigest(row.Dest, want.Rows)
				}
			}
			got := DeliveryEvidence{Identity: want.Identity, Rows: slices.Clone(want.Rows)}
			slices.Reverse(got.Rows)
			if err := VerifyDelivery(want.Identity, want, got); err == nil {
				t.Fatal("accepted matching impossible inventories")
			}
		})
	}
}

func TestDeliveryCandidateLayouts(t *testing.T) {
	d := syntheticDelivery()
	d.Identity.Config, d.Identity.Tree = "/sandbox/settings", "/work/sample"
	d.Rows[1].Dest = "/sandbox/settings/agents/example"
	d.Rows[2].Dest = "/sandbox/settings/agents"
	d.Rows[3].Dest = "/sandbox/settings/trust"
	d.Rows[4].Dest = "/work/sample/.local"
	d.Rows = append(d.Rows,
		Measurement{"/sandbox/settings/plugins", "folder", true, pack.ConfigOverlay, "", deliverySum("")},
		Measurement{"/sandbox/settings/config", "file", true, pack.ConfigOverlay, "config", deliverySum("config")},
		Measurement{"/work/sample/.local-file", "file", true, pack.TreeOverlay, "", deliverySum("")},
	)
	if err := VerifyDelivery(d.Identity, d, d); err != nil {
		t.Fatal(err)
	}
	// Another candidate has two distinct policy documents, no trust entry,
	// no selected definition and no tree overlays.
	d.Rows = slices.DeleteFunc(d.Rows, func(row Measurement) bool {
		return row.BindRole == pack.TreeOverlay || row.Role == "trust-entry" ||
			row.Role == "agent" || row.Dest == "/sandbox/settings/agents"
	})
	d.Rows = append(d.Rows, Measurement{"/etc/sample/hooks", "file", true, pack.ProviderPolicy, "hooks", deliverySum("hooks")})
	if err := VerifyDelivery(d.Identity, d, d); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryBindLimitCountsRoots(t *testing.T) {
	d := syntheticDelivery()
	// The policy, config folder and tree folder consume three binds. The
	// document inside the folder, trust entry and helpers consume none.
	for i := range 9 {
		d.Rows = append(d.Rows, Measurement{fmt.Sprintf("/tree/extra%d", i), "file", true, pack.TreeOverlay, "", deliverySum("")})
	}
	if err := VerifyDelivery(d.Identity, d, d); err != nil {
		t.Fatal(err)
	}
	d.Rows = append(d.Rows, Measurement{"/tree/overflow", "file", true, pack.TreeOverlay, "", deliverySum("")})
	if err := VerifyDelivery(d.Identity, d, d); err == nil {
		t.Fatal("accepted 13 binds")
	}
}
