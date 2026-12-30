package launchpolicy

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/pack"
)

func deliverySelection() (DeliveryBinds, DeliveryEvidence, []string) {
	d := syntheticDelivery()
	d.Rows = append(d.Rows,
		Measurement{"/config/agents/team/review", "file", true, pack.ConfigOverlay, "review", deliverySum("review")},
		Measurement{"/config/plugins", "folder", true, pack.ConfigOverlay, "", deliverySum("")},
		Measurement{"/config/hooks", "file", true, pack.ConfigOverlay, "hooks", deliverySum("hooks")},
		Measurement{"/tree/.settings", "file", true, pack.TreeOverlay, "", deliverySum("")},
	)
	d.Rows[2].SHA256 = FolderDigest("/config/agents", d.Rows)
	binds := DeliveryBinds{
		Declared: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.ConfigOverlay, Kind: "folder", Inside: "/config/agents"},
			{Role: pack.ConfigOverlay, Kind: "folder", Inside: "/config/plugins"},
			{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/hooks"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.TreeOverlay, Kind: "file", Inside: ".settings", Optional: true},
			{Role: pack.ConfigOverlay, Kind: "folder", Inside: "/config/extra", Optional: true},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/sessions"},
			{Role: pack.SessionStore, Kind: "folder", Inside: "/config/archive", Optional: true},
		},
		Optional: map[string]bool{"/tree/.settings": true, "/config/extra": false, "/config/archive": true},
		Layout:   pack.BindLayout{Config: "/config", Tree: "/tree", CoreRows: []string{"/config/skills", "/etc/hosts"}},
	}
	return binds, d, []string{"/config/archive", "/config/sessions"}
}

func TestBindDeliveryPreview(t *testing.T) {
	b, d, stores := deliverySelection()
	s := Snapshot{Pack: d.Identity.Pack, Version: d.Identity.Version, Transport: pack.Terminal}
	b.Layout.CheckExtraEnv = func(map[string]string) error {
		t.Fatal("preview called the environment checker")
		return nil
	}
	if err := b.CompareArtifacts(s, d.Rows, slices.Clone(d.Rows), stores); err != nil {
		t.Fatal(err)
	}
	if b.CompareArtifacts(s, d.Rows, d.Rows[1:], stores) == nil ||
		b.CompareArtifacts(s, d.Rows, d.Rows, nil) == nil {
		t.Fatal("preview skipped the immutable inventory or mutable stores")
	}
	for _, other := range []Snapshot{
		{Pack: s.Pack, Version: s.Version, Transport: pack.Protocol},
		{Pack: s.Pack, Transport: s.Transport},
		{Version: s.Version, Transport: s.Transport},
	} {
		if b.CompareArtifacts(other, d.Rows, d.Rows, stores) == nil {
			t.Fatal("preview accepted an invalid terminal build")
		}
	}
}

func TestBindDeliveryInventory(t *testing.T) {
	b, want, stores := deliverySelection()
	_, got, _ := deliverySelection()
	slices.Reverse(got.Rows)
	if err := VerifyBindDelivery(want.Identity, b, want, got, stores); err != nil {
		t.Fatal(err)
	}
	// A different selection explicitly omits the optional store and
	// tree file, adds an empty folder and needs no trust entry.
	b.Optional["/config/archive"], b.Optional["/tree/.settings"], b.Optional["/config/extra"] = false, false, true
	want.Rows = slices.DeleteFunc(want.Rows, func(m Measurement) bool {
		return m.Role == "trust-entry" || m.Dest == "/tree/.settings"
	})
	want.Rows = append(want.Rows, Measurement{"/config/extra", "folder", true, pack.ConfigOverlay, "", deliverySum("")})
	if err := VerifyBindDelivery(want.Identity, b, want, want, stores[1:]); err != nil {
		t.Fatal(err)
	}
}

func TestBindDeliveryTrustUnderNestedConfig(t *testing.T) {
	const home = "/home/lead"
	const config = home + "/.config"
	d := syntheticDelivery()
	d.Identity.Config = config
	for i, row := range d.Rows {
		if rel, ok := strings.CutPrefix(row.Dest, "/config/"); ok {
			d.Rows[i].Dest = config + "/" + rel
		}
	}
	b := DeliveryBinds{
		Layout: pack.BindLayout{
			Config: config, Tree: d.Identity.Tree,
			CoreRows: []string{home, config, config + "/skills", config + "/instructions", d.Identity.Tree, helperDir},
		},
		Declared: []pack.Bind{
			{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/sample/settings"},
			{Role: pack.ConfigOverlay, Kind: "folder", Inside: config + "/agents"},
			{Role: pack.TreeOverlay, Kind: "folder", Inside: "local"},
			{Role: pack.SessionStore, Kind: "folder", Inside: config + "/sessions"},
		},
	}
	stores := []string{config + "/sessions"}
	s := Snapshot{Pack: d.Identity.Pack, Version: d.Identity.Version, Transport: pack.Terminal}
	if err := b.CompareArtifacts(s, d.Rows, d.Rows, stores); err != nil {
		t.Errorf("preview: %v", err)
	}
	if err := VerifyBindDelivery(d.Identity, b, d, d, stores); err != nil {
		t.Errorf("launch: %v", err)
	}
}

func TestBindDeliveryReservedArtifacts(t *testing.T) {
	for _, tc := range []struct {
		name, trust, reserved string
		valid                 bool
	}{
		{"expected parents", "/config/trust", "/config/instructions", true},
		{"component boundary", "/config/skills-old", helperDir + "/table.json-old", true},
		{"trust at skills", "/config/skills", "/config/instructions", false},
		{"trust at instructions", "/config/instructions", "/config/instructions", false},
		{"trust over mount", "/config/trust", "/config/trust/nested", false},
		{"trust under skills", "/config/skills/trust", "/config/instructions", false},
		{"table at mount", "/config/trust", helperDir + "/table.json", false},
		{"binary over mount", "/config/trust", helperDir + "/ataniq-hook/nested", false},
		{"helpers under mount", "/config/trust", "/ataniq", false},
		{"root mount", "/config/trust", "/", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, d, stores := deliverySelection()
			b.Layout.CoreRows = append(b.Layout.CoreRows, b.Layout.Config, b.Layout.Tree, helperDir, tc.reserved)
			d.Rows[3].Dest = tc.trust
			s := Snapshot{Pack: d.Identity.Pack, Version: d.Identity.Version, Transport: pack.Terminal}
			if err := b.CompareArtifacts(s, d.Rows, d.Rows, stores); (err == nil) != tc.valid {
				t.Errorf("preview: %v", err)
			}
			if err := VerifyBindDelivery(d.Identity, b, d, d, stores); (err == nil) != tc.valid {
				t.Errorf("launch: %v", err)
			}
		})
	}
}

func TestBindDeliveryTreeOverHelpers(t *testing.T) {
	b, d, stores := deliverySelection()
	d.Identity.Tree, b.Layout.Tree = "/ataniq", "/ataniq"
	for i, row := range d.Rows {
		if row.BindRole == pack.TreeOverlay {
			d.Rows[i].Dest = b.Layout.Tree + strings.TrimPrefix(row.Dest, "/tree")
		}
	}
	delete(b.Optional, "/tree/.settings")
	b.Optional["/ataniq/.settings"] = true
	if VerifyBindDelivery(d.Identity, b, d, d, stores) == nil {
		t.Fatal("accepted a tree mount above the helper directory")
	}
}

func TestBindDeliveryArtifacts(t *testing.T) {
	b, want, stores := deliverySelection()
	for _, change := range []string{"identity", "root", "descendant", "extra", "changed", "writable", "digest", "store as artifact"} {
		t.Run(change, func(t *testing.T) {
			_, got, _ := deliverySelection()
			switch change {
			case "identity":
				got.Identity.Epoch++
			case "root":
				got.Rows = slices.Delete(got.Rows, 2, 3)
			case "descendant":
				got.Rows = slices.Delete(got.Rows, 1, 2)
			case "extra":
				got.Rows = append(got.Rows, Measurement{"/config/agents/extra", "file", true, pack.ConfigOverlay, "extra", deliverySum("extra")})
			case "changed":
				got.Rows[1].SHA256 = deliverySum("changed")
			case "writable":
				got.Rows[1].ReadOnly = false
			case "digest":
				got.Rows[2].SHA256 = deliverySum("unrelated")
			case "store as artifact":
				got.Rows = append(got.Rows, Measurement{stores[0], "folder", true, pack.SessionStore, "", deliverySum("")})
			}
			// An internally consistent replacement folder is still a substitution.
			if change == "descendant" || change == "extra" || change == "changed" {
				for i, row := range got.Rows {
					if row.Dest == "/config/agents" {
						got.Rows[i].SHA256 = FolderDigest(row.Dest, got.Rows)
					}
				}
			}
			if VerifyBindDelivery(want.Identity, b, want, got, stores) == nil {
				t.Fatal("accepted altered observation")
			}
			switch change {
			case "root", "writable", "digest", "store as artifact":
				if VerifyBindDelivery(want.Identity, b, got, got, stores) == nil {
					t.Fatal("accepted invalid matching evidence")
				}
			}
		})
	}
}

func TestBindDeliveryCoverage(t *testing.T) {
	// Even identical pins and measurements cannot change the declaration.
	for _, change := range []string{
		"missing bind", "extra bind", "wrong kind", "wrong role", "wrong location", "wrong layout",
		"missing decision", "extra decision", "absent selected", "present unselected",
		"duplicate declaration", "shadow descendant", "invalid absent", "shadow core",
		"missing store", "duplicate store", "injected store", "unselected store", "store as policy",
		"store under trust", "store over trust", "store in folder", "store at core", "store outside config",
		"too many binds",
	} {
		t.Run(change, func(t *testing.T) {
			b, d, stores := deliverySelection()
			decl := b.Declared
			switch change {
			case "missing bind":
				b.Declared = slices.Delete(decl, 1, 2)
			case "extra bind":
				b.Declared = append(decl, pack.Bind{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/more"})
			case "wrong kind":
				decl[4].Kind = "file"
			case "wrong role":
				decl[2].Role = pack.SessionStore
			case "wrong location":
				decl[4].Inside = "other"
			case "wrong layout":
				b.Layout.Config = "/other"
			case "missing decision":
				delete(b.Optional, "/config/extra")
			case "extra decision":
				b.Optional["/config/hooks"] = true
			case "absent selected":
				b.Optional["/config/extra"] = true
			case "present unselected":
				b.Optional["/tree/.settings"] = false
			case "duplicate declaration":
				b.Declared = append(decl, decl[0])
			case "shadow descendant":
				b.Declared = append(decl, pack.Bind{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/agents/example"})
			case "invalid absent", "shadow core":
				delete(b.Optional, decl[6].Inside)
				decl[6].Inside = map[string]string{"invalid absent": "/config/../extra", "shadow core": "/config/skills/more"}[change]
				b.Optional[decl[6].Inside] = false
			case "missing store":
				stores = stores[:1]
			case "duplicate store":
				stores = append(stores, stores[0])
			case "injected store":
				stores = append(stores, "/config/unlisted")
			case "unselected store":
				b.Optional["/config/archive"] = false
			case "store as policy":
				d.Rows = d.Rows[1:]
				b.Declared = decl[1:]
			case "store under trust", "store over trust", "store in folder", "store at core", "store outside config":
				dest := map[string]string{
					"store under trust": "/config/trust/child", "store over trust": "/config/trust",
					"store in folder": "/config/agents/state", "store at core": "/config/skills",
					"store outside config": "/config-old/sessions",
				}[change]
				decl[7].Inside, stores[1] = dest, dest
			case "too many binds":
				for _, dest := range []string{"/config/a", "/config/b", "/config/c", "/config/d"} {
					b.Declared = append(b.Declared, pack.Bind{Role: pack.ConfigOverlay, Kind: "file", Inside: dest, Optional: true})
					b.Optional[dest] = false
				}
			}
			if VerifyBindDelivery(d.Identity, b, d, d, stores) == nil {
				t.Fatal("accepted invalid selection")
			}
		})
	}
}
