package managedinventory_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	mi "ataniq/internal/managedinventory"
	"ataniq/internal/pack"
)

func sum(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

const (
	binary = iota
	table
	folder
	child
	nested
	empty
	config
	policy
	overlay
	other
)

func launch() mi.Launch {
	return mi.Launch{
		Binding: wire.LaunchBinding{
			Role: "sample/lead", Home: sum([]byte("home")), BindingID: "binding", Epoch: 7, Intent: strings.Repeat("a", 32),
			Holder: wire.LaunchHolder{Authority: sum([]byte("authority")), Store: "store", Incarnation: strings.Repeat("b", 32)},
		},
		Pack: "sample", Builtin: "sample@fixture+offline", DeclarationDigest: sum([]byte("declaration")), Version: "1.2.3",
		RequestedProfile: []byte("original request including access mode"), Argv: []string{"run", "--option"},
		Env: []wire.LaunchEnv{{Name: "A", Value: "one"}, {Name: "B", Value: "two"}},
	}
}

func fixture(standalone bool) (mi.Approval, mi.Rendered) {
	a := mi.Approval{
		Launch: launch(), HelperSHA256: sum([]byte("executable")),
		Trust:     mi.Trust{Workspace: "/work/sample", Dest: "/config/settings", Role: "settings"},
		TrustFile: []byte("approved /work/sample complete document"),
		Stores:    []string{"/config/state"},
		Binds: lp.DeliveryBinds{
			Layout: pack.BindLayout{Config: "/config", Tree: "/work/sample", CoreRows: []string{"/config", "/work/sample", "/config/skills"},
				CheckExtraEnv: func(map[string]string) error { panic("called layout callback") }},
			Declared: []pack.Bind{
				{Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/policy"},
				{Role: pack.ConfigOverlay, Kind: "folder", Inside: "/config/docs"},
				{Role: pack.ConfigOverlay, Kind: "folder", Inside: "/config/empty"},
				{Role: pack.ConfigOverlay, Kind: "file", Inside: "/config/settings"},
				{Role: pack.TreeOverlay, Kind: "file", Inside: "first"},
				{Role: pack.TreeOverlay, Kind: "folder", Inside: "second"},
				{Role: pack.SessionStore, Kind: "folder", Inside: "/config/state", Optional: true},
			},
			Optional: map[string]bool{"/config/state": true},
		},
	}
	r := mi.Rendered{Launch: launch(), Stores: []string{"/config/state"}}
	add := func(src, dest, kind, role string, bind pack.BindRole, data string) {
		m := mi.Mapping{Source: src, Dest: dest, Kind: kind, Role: role, BindRole: bind, ReadOnly: true, HookSettings: role == "policy"}
		r.Sources = append(r.Sources, mi.Source{Mapping: m, Data: []byte(data)})
		a.Artifacts = append(a.Artifacts, mi.Artifact{Mapping: m, SHA256: sum([]byte(data))})
	}
	add("", "/ataniq/hook/ataniq-hook", "file", "helper-binary", "", "executable")
	add("table", "/ataniq/hook/table.json", "file", "helper-table", "", "table bytes")
	add("docs", "/config/docs", "folder", "", pack.ConfigOverlay, "")
	add("docs/a", "/config/docs/a", "file", "first", pack.ConfigOverlay, "one")
	add("docs/sub/b", "/config/docs/sub/b", "file", "second", pack.ConfigOverlay, "two")
	// Pin the sorted folder format independently of the implementation.
	a.Artifacts[folder].SHA256 = sum([]byte("a " + sum([]byte("one")) + "\nsub/b " + sum([]byte("two")) + "\n"))
	add("empty", "/config/empty", "folder", "", pack.ConfigOverlay, "")
	if standalone {
		a.Trust.Dest, a.Trust.Role = "/config/trust", "trust-entry"
		add("settings", "/config/settings", "file", "settings", pack.ConfigOverlay, "settings")
		add("", "/config/trust", "file", "trust-entry", "", string(a.TrustFile))
	} else {
		add("settings", "/config/settings", "file", "settings", pack.ConfigOverlay, string(a.TrustFile))
	}
	add("policy", "/etc/policy", "file", "policy", pack.ProviderPolicy, "policy")
	add("tree/a", "/work/sample/first", "file", "", pack.TreeOverlay, "")
	add("tree/b", "/work/sample/second", "folder", "", pack.TreeOverlay, "")
	r.Trust = a.Trust
	return a, r
}

func project(t *testing.T, a mi.Approval, r mi.Rendered) mi.Result {
	t.Helper()
	p, err := mi.Project(a, r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func refused(t *testing.T, p mi.Result, err error) {
	t.Helper()
	if err != mi.ErrInvalid || !reflect.DeepEqual(p, mi.Result{}) {
		t.Fatal("expected refusal with zero result")
	}
}

func TestProjection(t *testing.T) {
	// Freeze both encodings independently of round-trip agreement.
	want := map[bool]string{
		false: "2d5f4826df9b94aad994e44c59c922b36761362d10f1ac6c53e88cd2af97c1bf",
		true:  "77cc256a8eaadc9ab149d1376b6cef055fc9b01706a85d313ba12273990c902a",
	}
	for _, standalone := range []bool{false, true} {
		a, r := fixture(standalone)
		p := project(t, a, r)
		if p.Identity.SpecDigest != want[standalone] {
			t.Fatalf("changed encoding for standalone=%t: %s", standalone, p.Identity.SpecDigest)
		}
		if !reflect.DeepEqual(p, project(t, a, r)) || !bytes.Contains(p.Payload, []byte(mi.Schema)) ||
			p.Identity.SpecDigest != sum(p.Payload) || p.Identity.ProfileDigest != sum(r.Launch.RequestedProfile) ||
			p.Identity != p.Evidence.Identity || len(p.Evidence.Rows) != len(r.Sources) || p.Binds.Layout.CheckExtraEnv != nil {
			t.Fatal("inexact or unstable projection")
		}
		if _, err := wire.DecodeLaunchSpec(p.Payload, p.Identity.SpecDigest); err == nil {
			t.Fatal("accepted as v1")
		}
		pins, err := deliverywire.PinsDigest(p.Identity, p.Binds, p.Evidence)
		if err != nil || pins != p.PinsSHA256 {
			t.Fatal("wrong delivery pins")
		}
		observed := lp.DeliveryEvidence{Identity: p.Identity}
		for _, f := range a.Artifacts {
			observed.Rows = append(observed.Rows, lp.Measurement{
				Dest: f.Dest, Kind: f.Kind, ReadOnly: true, BindRole: f.BindRole, Role: f.Role, SHA256: f.SHA256,
			})
		}
		if !slices.Equal(p.Evidence.Rows, observed.Rows) {
			t.Fatal("projected inventory differs from approval")
		}
		slices.Reverse(observed.Rows) // Independent measurement order is immaterial.
		got, err := mi.Verify(a, p.Identity, p.Payload, observed, r.Stores)
		if err != nil || !reflect.DeepEqual(p, got) {
			t.Fatal("holder disagreement", err)
		}

		a.Binds.Declared[0].Inside = "/etc/other"
		a.Binds.Layout.CoreRows[0] = "/changed"
		delete(a.Binds.Optional, "/config/state")
		a.Artifacts[child].SHA256 = ""
		r.Sources[config].Data[0]++
		observed.Rows[0].Dest = ""
		if !reflect.DeepEqual(p, got) || !got.Binds.Optional["/config/state"] ||
			got.Binds.Declared[0].Inside != "/etc/policy" || got.Binds.Layout.CoreRows[0] != "/config" {
			t.Fatal("retained input aliases")
		}
		p.Payload[0]++
		p.Evidence.Rows[0].Dest = ""
		if sum(got.Payload) != got.Identity.SpecDigest || got.Evidence.Rows[0].Dest == "" {
			t.Fatal("aliased result")
		}
	}
}

func TestProjectionSources(t *testing.T) {
	cases := map[string]func(*mi.Rendered){
		"missing":   func(r *mi.Rendered) { r.Sources = slices.Delete(r.Sources, child, child+1) },
		"extra":     func(r *mi.Rendered) { r.Sources = append(r.Sources, r.Sources[0]) },
		"duplicate": func(r *mi.Rendered) { r.Sources[child] = r.Sources[nested] },
		"reorder":   func(r *mi.Rendered) { s := r.Sources; s[child], s[nested] = s[nested], s[child] },
		"swap empty sources": func(r *mi.Rendered) {
			s := r.Sources
			s[overlay].Source, s[other].Source = s[other].Source, s[overlay].Source
		},
		"moved":           func(r *mi.Rendered) { r.Sources[config].Dest += "-other" },
		"nil":             func(r *mi.Rendered) { r.Sources[empty].Data = nil },
		"folder data":     func(r *mi.Rendered) { r.Sources[folder].Data = []byte("unexpected") },
		"child bytes":     func(r *mi.Rendered) { r.Sources[nested].Data[0]++ },
		"not whole trust": func(r *mi.Rendered) { r.Sources[config].Data = append(r.Sources[config].Data, '!') },
		"trust path":      func(r *mi.Rendered) { r.Trust.Dest += "-other" },
		"helper":          func(r *mi.Rendered) { r.Sources[binary].Data[0]++ },
		"table":           func(r *mi.Rendered) { r.Sources[table].Data[0]++ },
		"hook flag":       func(r *mi.Rendered) { r.Sources[policy].HookSettings = false },
		"store":           func(r *mi.Rendered) { r.Stores[0] += "-other" },
		"binding":         func(r *mi.Rendered) { r.Launch.Binding.Holder.Store = "other" },
		"profile":         func(r *mi.Rendered) { r.Launch.RequestedProfile = append(r.Launch.RequestedProfile, ' ') },
		"argument":        func(r *mi.Rendered) { r.Launch.Argv[1] += "-other" },
		"env":             func(r *mi.Rendered) { r.Launch.Env[1].Value = "other" },
		"build":           func(r *mi.Rendered) { r.Launch.Version = "1.2.4" },
		"file limit":      func(r *mi.Rendered) { r.Sources[policy].Data = make([]byte, delivery.MaxFileBytes+1) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			a, r := fixture(false)
			change(&r)
			p, err := mi.Project(a, r)
			refused(t, p, err)
		})
	}
}

func TestProjectionInvalidPins(t *testing.T) {
	// Keep mapping and launch inputs in agreement. Structural failures
	// must survive an equally malformed rendering and approval.
	cases := map[string]func(*mi.Approval){
		"folder hash":   func(a *mi.Approval) { a.Artifacts[folder].SHA256 = sum(nil) },
		"helper pin":    func(a *mi.Approval) { a.HelperSHA256 = sum([]byte("other")) },
		"missing trust": func(a *mi.Approval) { a.Trust = mi.Trust{} },
		"workspace":     func(a *mi.Approval) { a.Trust.Workspace += "-other" },
		"trust role":    func(a *mi.Approval) { a.Trust.Role = "other" },
		"trust bytes":   func(a *mi.Approval) { a.TrustFile = []byte("/work/sample") },
		"unbound trust": func(a *mi.Approval) {
			a.Trust.Dest, a.Trust.Role, a.TrustFile = "/config/docs/a", "first", []byte("one")
		},
		"missing hook":        func(a *mi.Approval) { a.Artifacts[policy].HookSettings = false },
		"optional hook":       func(a *mi.Approval) { a.Binds.Declared[0].Optional = true; a.Binds.Optional["/etc/policy"] = true },
		"extra hook":          func(a *mi.Approval) { a.Artifacts[child].HookSettings = true },
		"writable":            func(a *mi.Approval) { a.Artifacts[policy].ReadOnly = false },
		"duplicate source":    func(a *mi.Approval) { a.Artifacts[table].Source = "settings" },
		"nested source":       func(a *mi.Approval) { a.Artifacts[table].Source = "docs/other" },
		"wrong relative path": func(a *mi.Approval) { a.Artifacts[nested].Source = "docs/sub/c" },
		"escape":              func(a *mi.Approval) { a.Artifacts[child].Source = "docs/../a" },
		"hidden":              func(a *mi.Approval) { a.Artifacts[table].Source = "a\x00b" },
		"backslash":           func(a *mi.Approval) { a.Artifacts[child].Source = "docs/a\\b" },
		"missing store":       func(a *mi.Approval) { a.Stores = []string{} },
		"duplicate store":     func(a *mi.Approval) { a.Stores = append(a.Stores, a.Stores[0]) },
		"optional":            func(a *mi.Approval) { a.Binds.Optional["/config/state"] = false },
		"profile limit":       func(a *mi.Approval) { a.Launch.RequestedProfile = make([]byte, wire.MaxControlPayload+1) },
		"source limit":        func(a *mi.Approval) { a.Artifacts[table].Source = strings.Repeat("a", delivery.MaxPathBytes+1) },
		"env order":           func(a *mi.Approval) { slices.Reverse(a.Launch.Env) },
		"payload limit":       func(a *mi.Approval) { a.Launch.Argv = slices.Repeat([]string{strings.Repeat("a", 4096)}, 129) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			a, r := fixture(false)
			change(&a)
			r.Trust, r.Launch, r.Stores = a.Trust, a.Launch, a.Stores
			for i, f := range a.Artifacts {
				r.Sources[i].Mapping = f.Mapping
			}
			p, err := mi.Project(a, r)
			refused(t, p, err)
		})
	}
	t.Run("both trust forms", func(t *testing.T) {
		a, r := fixture(true)
		a.Trust.Dest, a.Trust.Role, a.TrustFile = "/config/settings", "settings", []byte("settings")
		r.Trust = a.Trust
		p, err := mi.Project(a, r)
		refused(t, p, err)
	})
	t.Run("repinned trust document", func(t *testing.T) {
		for _, standalone := range []bool{false, true} {
			a, r := fixture(standalone)
			for i, s := range r.Sources {
				if s.Dest == a.Trust.Dest {
					r.Sources[i].Data = append(s.Data, '!')
					a.Artifacts[i].SHA256 = sum(r.Sources[i].Data)
				}
			}
			p, err := mi.Project(a, r)
			refused(t, p, err)
		}
	})
	t.Run("both omit child with stale folder pin", func(t *testing.T) {
		a, r := fixture(false)
		a.Artifacts = slices.Delete(a.Artifacts, child, child+1)
		r.Sources = slices.Delete(r.Sources, child, child+1)
		p, err := mi.Project(a, r)
		refused(t, p, err)
	})
	t.Run("both reorder children", func(t *testing.T) {
		a, r := fixture(false)
		a.Artifacts[child], a.Artifacts[nested] = a.Artifacts[nested], a.Artifacts[child]
		r.Sources[child], r.Sources[nested] = r.Sources[nested], r.Sources[child]
		p, err := mi.Project(a, r)
		refused(t, p, err)
	})
	t.Run("row limit", func(t *testing.T) {
		a, r := fixture(false)
		a.Artifacts = make([]mi.Artifact, mi.MaxRows+1)
		r.Sources = make([]mi.Source, mi.MaxRows+1)
		p, err := mi.Project(a, r)
		refused(t, p, err)
	})
}

func TestProjectionHolder(t *testing.T) {
	a, r := fixture(false)
	p := project(t, a, r)
	reject := func(payload []byte, id lp.DeliveryIdentity, m lp.DeliveryEvidence, stores []string) {
		t.Helper()
		got, err := mi.Verify(a, id, payload, m, stores)
		refused(t, got, err)
	}
	for name, raw := range map[string][]byte{
		"version":   bytes.Replace(p.Payload, []byte(mi.Schema), []byte("ataniq.managed-inventory/1"), 1),
		"alternate": append(bytes.Clone(p.Payload), '\n'),
		"duplicate": bytes.Replace(p.Payload, []byte("{"), []byte(`{"Schema":"`+mi.Schema+`",`), 1),
		"source":    bytes.Replace(p.Payload, []byte("tree/a"), []byte("tree/c"), 1),
		"limit":     make([]byte, mi.MaxBytes+1),
	} {
		t.Run(name, func(t *testing.T) {
			id, m := p.Identity, p.Evidence
			id.SpecDigest = sum(raw)
			m.Identity = id
			reject(raw, id, m, r.Stores)
		})
	}
	id, m := p.Identity, p.Evidence
	id.Epoch++
	m.Identity = id
	reject(p.Payload, id, m, r.Stores)
	reject(p.Payload, p.Identity, m, r.Stores)
	reject(p.Payload, p.Identity, p.Evidence, []string{})
	for i := range p.Evidence.Rows {
		m = p.Evidence
		m.Rows = slices.Clone(m.Rows)
		m.Rows[i].SHA256 = sum([]byte("changed"))
		reject(p.Payload, p.Identity, m, r.Stores)
	}
	// A valid different projection with identical delivery rows cannot
	// replace the original, even given its own matching spec digest.
	for name, change := range map[string]func(*mi.Approval){
		"source links": func(b *mi.Approval) {
			s := b.Artifacts
			s[overlay].Source, s[other].Source = s[other].Source, s[overlay].Source
		},
		"binding":     func(b *mi.Approval) { b.Launch.Binding.Holder.Incarnation = strings.Repeat("c", 32) },
		"argv":        func(b *mi.Approval) { b.Launch.Argv[1] = "--other" },
		"reservation": func(b *mi.Approval) { b.Binds.Layout.CoreRows = append(b.Binds.Layout.CoreRows, "/etc/other") },
		"hooks":       func(b *mi.Approval) { b.Artifacts[config].HookSettings = true },
	} {
		t.Run(name, func(t *testing.T) {
			b, c := fixture(false)
			change(&b)
			c.Launch = b.Launch
			for i, f := range b.Artifacts {
				c.Sources[i].Mapping = f.Mapping
			}
			q := project(t, b, c)
			if q.Identity.SpecDigest == p.Identity.SpecDigest || q.PinsSHA256 == p.PinsSHA256 {
				t.Fatal("unchanged digest")
			}
			reject(q.Payload, q.Identity, q.Evidence, c.Stores)
		})
	}
}

func TestProjectionTotalBytes(t *testing.T) {
	a, r := fixture(false)
	// Reuse one backing array. Every destination still counts in full.
	data := make([]byte, delivery.MaxFileBytes)
	full := sum(data)
	for _, i := range []int{binary, table, policy} {
		r.Sources[i].Data = data
		a.Artifacts[i].SHA256 = full
	}
	a.HelperSHA256 = full
	left := delivery.MaxTotalBytes - 3*len(data) - len(r.Sources[child].Data) - len(r.Sources[nested].Data)
	setTrust := func(n int) {
		a.TrustFile = data[:n]
		r.Sources[config].Data = data[:n]
		a.Artifacts[config].SHA256 = sum(data[:n])
	}
	setTrust(left)
	project(t, a, r)
	setTrust(left + 1)
	p, err := mi.Project(a, r)
	refused(t, p, err)
}

func TestProjectionEntryLimits(t *testing.T) {
	// Add sorted children before "a". All share the implied directory "0".
	// Each numbered subtree contributes its own distinct implied parents.
	expand := func(count, parents int) (mi.Approval, mi.Rendered) {
		a, r := fixture(false)
		var files []mi.Source
		var pins []mi.Artifact
		var listing strings.Builder
		for i := range count {
			depth := parents / count
			if i < parents%count {
				depth++
			}
			rel := fmt.Sprintf("0/%03d/", i) + strings.Repeat("d/", depth-1) + "file"
			m := mi.Mapping{
				Source: "docs/" + rel, Dest: "/config/docs/" + rel, Kind: "file",
				Role: fmt.Sprintf("file-%d", i), BindRole: pack.ConfigOverlay, ReadOnly: true,
			}
			files = append(files, mi.Source{Mapping: m, Data: []byte("x")})
			pins = append(pins, mi.Artifact{Mapping: m, SHA256: sum([]byte("x"))})
			fmt.Fprintln(&listing, rel, sum([]byte("x")))
		}
		fmt.Fprintln(&listing, "a", a.Artifacts[child].SHA256)
		fmt.Fprintln(&listing, "sub/b", a.Artifacts[nested].SHA256)
		a.Artifacts[folder].SHA256 = sum([]byte(listing.String()))
		a.Artifacts = slices.Insert(a.Artifacts, child, pins...)
		r.Sources = slices.Insert(r.Sources, child, files...)
		return a, r
	}
	base, _ := fixture(false)
	rows := mi.MaxRows - len(base.Artifacts)
	// The store and the shared "0" and existing "sub" directories count
	// even though they have no immutable rows.
	parents := delivery.MaxEntries - mi.MaxRows - len(base.Stores) - 2
	a, r := expand(rows, parents)
	project(t, a, r)
	for _, tc := range []struct{ rows, parents int }{
		{rows, parents + 1},     // one extra implied directory
		{rows + 1, parents - 1}, // one extra row at the same entry count
	} {
		a, r := expand(tc.rows, tc.parents)
		p, err := mi.Project(a, r)
		refused(t, p, err)
	}
}

func TestProjectionOptionalTrust(t *testing.T) {
	a, r := fixture(false)
	p := project(t, a, r)
	for i, d := range a.Binds.Declared {
		if d.Inside == a.Trust.Dest {
			a.Binds.Declared[i].Optional = true
			a.Binds.Optional[d.Inside] = true
		}
	}
	// Even a selected optional file with complete delivery evidence
	// cannot carry the embedded trust decision.
	if err := lp.VerifyBindDelivery(p.Identity, a.Binds, p.Evidence, p.Evidence, r.Stores); err != nil {
		t.Fatal(err)
	}
	got, err := mi.Project(a, r)
	refused(t, got, err)
}
