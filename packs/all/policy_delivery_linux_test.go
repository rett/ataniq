//go:build linux && ataniq_canary

package all_test

import (
	"bytes"
	"errors"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadcanary"
	"ataniq/internal/leadcanary/provision"
	"ataniq/internal/leadcanary/provision/hookrender"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/pack"
	"ataniq/packs/holder"
)

// All paths are synthetic. Leads and BuildInputs derive the scratch layout in
// memory without creating a repository, writing settings or starting a holder.
func policyScratch(t *testing.T, rt profile.Runtime, version string) (leadcanary.Config, leadcanary.ScratchSandbox) {
	t.Helper()
	s := leadcanary.ScratchConfig{
		Version: leadcanary.ConfigVersion, StateRoot: "/sample/state", RuntimeRoot: "/sample/run", MaxRunning: 1,
		Holder: leadcanary.ScratchHolder{Executable: "/sample/holder", Cols: 120, Rows: 40},
		Sandbox: leadcanary.ScratchSandbox{
			AgentInstall: "/sample/install", Pasta: "/sample/pasta", Bwrap: "/sample/bwrap", Probe: "/sample/probe",
			NeverMounted: []string{"/sample/private"}, ProviderHost: "provider.example.invalid",
			Terminal: leadcanary.ScratchTerminal{Term: "xterm"}, TimeLimitSeconds: 60,
		},
		Provision: leadcanary.ScratchProvision{
			GitName: "Sample", GitEmail: "sample@example.invalid",
			ManagedSettings: "/sample/requirements.toml", GuardHook: "/sample/guard", ReplayScreens: "/sample/screens",
		},
		Entries: []leadcanary.ScratchLead{{
			Key: "sample", Source: "/sample/source", UpstreamBranch: "main",
			Agent: leadcanary.AgentConfig{
				Kind: leadcanary.AgentStandIn, Runtime: string(rt), RuntimeVersion: version,
				FooterMode: "on-request", Argv: []string{"/sample/standin"},
			},
			Limits: leadcanary.Limits{MemoryMaxBytes: 4 << 30, TasksMax: 512, MemoryFloorBytes: 1 << 30, MemorySharePercent: 50},
		}},
	}
	if rt == profile.Claude {
		s.Entries[0].Agent.FooterMode = "manual"
		s.Provision.ManagedSettings = "/sample/managed-settings.json"
		s.Sandbox.ManagedMarker = "allowManagedHooksOnly"
	}
	leads, err := s.Leads()
	if err != nil {
		t.Fatal(err)
	}
	return leads[0], s.Sandbox
}

// Both requirements and hooks have the provider-policy bind role. Only the
// requirements document has that rendered role. Match each by role and path.
func declaredDocument(t *testing.T, files hookrender.Files, binds []pack.Bind, role string, want pack.Bind) hookrender.Document {
	t.Helper()
	if !slices.Contains(binds, want) {
		t.Fatalf("missing declared bind %+v", want)
	}
	var found hookrender.Document
	for _, doc := range files.Documents {
		if doc.Role != role && doc.Dest != want.Inside {
			continue
		}
		if found.Role != "" || doc.Role != role || doc.Dest != want.Inside {
			t.Fatalf("want unique %s at %s, found %s at %s", role, want.Inside, doc.Role, doc.Dest)
		}
		found = doc
	}
	if found.Content == "" {
		t.Fatalf("missing or empty %s at %s", role, want.Inside)
	}
	return found
}

// TestCodexPolicyDelivery proves only the correspondence between Preview bytes
// and a proposed profile row. Preview grants no launch approval. No file is
// installed, mounted or read back, and no provider behavior is qualified.
func TestCodexPolicyDelivery(t *testing.T) {
	const version = "0.172.0"
	cfg, sb := policyScratch(t, profile.Codex, version)
	src := source(t, profile.Codex, cfg.Role.Project())
	snap := lp.Snapshot{Pack: "codex", Version: version, Transport: pack.Terminal, Role: cfg.Role.String()}
	files, err := src.Preview(snap)
	if err != nil {
		t.Fatal(err)
	}
	binds := src.Declaration.Sandbox[version].Binds
	policy := declaredDocument(t, files, binds, "provider-policy", pack.Bind{
		Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/codex/requirements.toml",
	})
	hooks := declaredDocument(t, files, binds, "managed-hooks", pack.Bind{
		Role: pack.ProviderPolicy, Kind: "file", Inside: "/etc/codex/hooks.json",
	})
	config := declaredDocument(t, files, binds, "config", pack.Bind{
		Role: pack.ConfigOverlay, Kind: "file", Inside: profile.ConfigInside(profile.Codex) + "/config.toml",
	})

	t.Run("unknown build", func(t *testing.T) {
		unknown := snap
		unknown.Version = version + "-unknown"
		got, err := src.Preview(unknown)
		if err == nil || !reflect.DeepEqual(got, hookrender.Files{}) {
			t.Fatalf("unknown build returned candidate files or no error: %v", err)
		}
	})

	// Hash the exact rendered bytes independently of the renderer's file view.
	sum := digest([]byte(policy.Content))
	shipped, err := provision.BuildInputs(cfg, sb, sum)
	if err != nil {
		t.Fatal(err)
	}
	paths, err := provision.PathsOf(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !shipped.Canary || shipped.Runtime != string(snap.Pack) || shipped.RuntimeVersion != snap.Version ||
		shipped.Sources.ManagedSettings != paths.ManagedSettings || shipped.Sources.ManagedSettingsSHA256 != sum ||
		shipped.Sources.ManagedSettingsInside != "" {
		t.Fatal("unexpected scratch build, managed settings source, digest or destination")
	}
	const uid, gid = 1000, 1000
	refused := func(t *testing.T, candidate sandboxstart.Inputs, field string) {
		t.Helper()
		var refusal *profile.Refusal
		if rows, err := sandboxstart.BindTable(candidate, uid, gid); len(rows) != 0 || !errors.As(err, &refusal) || refusal.Field != field {
			t.Fatalf("want no binds and refusal of %s, got %d rows and %v", field, len(rows), err)
		}
		if pin, err := sandboxstart.ProfileDigest(candidate, uid, gid); pin != "" || !errors.As(err, &refusal) || refusal.Field != field {
			t.Fatalf("want no profile digest and refusal of %s, got %q and %v", field, pin, err)
		}
	}
	t.Run("as shipped", func(t *testing.T) {
		refused(t, shipped, "managed-settings path")
	})

	// Supply only the missing destination on a test copy. The generic profile
	// accepts other /etc files and well-formed hashes. It has no pack data.
	in := shipped
	in.Sources.ManagedSettingsInside = policy.Dest
	t.Run("malformed digest", func(t *testing.T) {
		other := in
		other.Sources.ManagedSettingsSHA256 = sum[1:]
		refused(t, other, "managed-settings digest")
	})
	t.Run("outside etc", func(t *testing.T) {
		other := in
		other.Sources.ManagedSettingsInside = "/tmp/requirements.toml"
		refused(t, other, "managed-settings path")
	})

	want := profile.Bind{SourceRole: profile.RoleManagedSettings, Source: paths.ManagedSettings, Kind: profile.KindRoBind, Inside: policy.Dest}
	check := func(t *testing.T, candidate sandboxstart.Inputs, match bool) ([]profile.Bind, string) {
		t.Helper()
		rows, err := sandboxstart.BindTable(candidate, uid, gid)
		if err != nil {
			t.Fatal(err)
		}
		var managed []profile.Bind
		for _, row := range rows {
			if row.SourceRole == profile.RoleManagedSettings || row.Inside == policy.Dest || row.Source == paths.ManagedSettings {
				managed = append(managed, row)
			}
		}
		matches := slices.Equal(managed, []profile.Bind{want}) && candidate.Sources.ManagedSettingsSHA256 == sum
		if matches != match {
			t.Fatalf("policy match = %t, want %t, rows %+v, hash %s", matches, match, managed, candidate.Sources.ManagedSettingsSHA256)
		}
		pin, err := sandboxstart.ProfileDigest(candidate, uid, gid)
		if err != nil {
			t.Fatal(err)
		}
		return rows, pin
	}
	rows, pin := check(t, in, true)
	for _, tc := range []struct{ name, dest, hash string }{
		{"wrong digest", policy.Dest, digest([]byte(policy.Content + "\n"))},
		{"wrong path", "/etc/codex/other.toml", sum},
		{"hooks path", hooks.Dest, sum},
		{"hooks bytes", policy.Dest, digest([]byte(hooks.Content))},
		{"hooks instead of policy", hooks.Dest, digest([]byte(hooks.Content))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := in
			other.Sources.ManagedSettingsInside = tc.dest
			other.Sources.ManagedSettingsSHA256 = tc.hash
			if _, changed := check(t, other, false); changed == pin {
				t.Fatal("substitution left the profile digest unchanged")
			}
		})
	}

	t.Run("incomplete companions", func(t *testing.T) {
		// The writable config directory does not establish delivery of the
		// rendered config file. Hooks and the helper table also lack binds.
		if files.HelperTable == "" {
			t.Fatal("preview omitted the helper table")
		}
		if !slices.Contains(rows, profile.Bind{
			SourceRole: profile.RoleConfig, Source: paths.ConfigDir, Kind: profile.KindRwBind,
			Inside: profile.ConfigInside(profile.Codex), IsDir: true, LeadWritable: true, Within: profile.HomeInside,
		}) {
			t.Fatal("expected scratch's writable config directory")
		}
		for _, row := range rows {
			if row.Inside == hooks.Dest || row.Inside == config.Dest || row.Inside == "/ataniq/hook" ||
				strings.HasPrefix(row.Inside, "/ataniq/hook/") {
				t.Errorf("unexpected companion bind %+v", row)
			}
		}
	})
}

// Even granting the scratch profile the right policy digest (and supplying
// the missing destination on a Codex test copy), its one managed file cannot
// establish delivery of the complete set. No host file is read back.
func TestScratchDelivery(t *testing.T) {
	for _, b := range builds {
		t.Run(string(b.name), func(t *testing.T) {
			rt := profile.Runtime(b.name)
			cfg, sb := policyScratch(t, rt, b.version)
			src := source(t, rt, cfg.Role.Project())
			s := lp.Snapshot{Pack: b.name, Version: b.version, Transport: pack.Terminal, Role: cfg.Role.String()}
			if rt == profile.Claude {
				s.Agent = "reviewer"
			}
			fixture := fixtureDelivery(t, b, src.Layout.Tree, s.Agent)
			policy := fixture.Rows[0]
			in, err := provision.BuildInputs(cfg, sb, policy.SHA256)
			if err != nil {
				t.Fatal(err)
			}
			if rt == profile.Codex {
				in.Sources.ManagedSettingsInside = policy.Dest
			}
			rows, err := sandboxstart.BindTable(in, 1000, 1000)
			if err != nil {
				t.Fatal(err)
			}
			got := hookrender.Delivery{Pack: pack.Name(in.Runtime), Version: in.RuntimeVersion, Transport: pack.Terminal}
			for _, row := range rows {
				if row.SourceRole == profile.RoleManagedSettings {
					if row.Source != in.Sources.ManagedSettings || row.IsDir {
						t.Fatal("unexpected managed settings source or kind")
					}
					got.Rows = append(got.Rows, hookrender.Measurement{
						Dest: row.Inside, Kind: "file", ReadOnly: row.Kind == profile.KindRoBind,
						BindRole: pack.ProviderPolicy, Role: "provider-policy", SHA256: in.Sources.ManagedSettingsSHA256,
					})
				}
				for _, companion := range fixture.Rows[1:] {
					if row.Inside == companion.Dest {
						t.Fatalf("unexpected scratch companion at %s", companion.Dest)
					}
				}
			}
			if !slices.Equal(got.Rows, []hookrender.Measurement{policy}) {
				t.Fatal("expected the single matching policy row")
			}
			if err := src.VerifyDelivery(s, fixtureHelperPin, got); err == nil {
				t.Fatal("accepted policy alone")
			}

			// Reserve every occupied profile destination, including optional
			// host paths. The root setup/remount is scaffolding and the managed
			// file is itself the policy under test.
			src.Layout.CoreRows = []string{"/ataniq/hook"}
			for _, row := range rows {
				if row.Inside != "/" && row.SourceRole != profile.RoleManagedSettings {
					src.Layout.CoreRows = append(src.Layout.CoreRows, row.Inside)
				}
			}
			for _, dest := range []string{profile.HomeInside, src.Layout.Config, profile.SkillsInside(rt), profile.InstructionInside(rt), src.Layout.Tree} {
				if !slices.Contains(src.Layout.CoreRows, dest) {
					t.Fatalf("scratch profile missing %s", dest)
				}
			}
			t.Run("default", func(t *testing.T) {
				plain := s
				plain.Agent = ""
				checkBindDelivery(t, b, src, plain, got.Rows)
			})
			if rt == profile.Claude {
				t.Run("reviewer", func(t *testing.T) {
					checkBindDelivery(t, b, src, s, got.Rows)
				})
			}
		})
	}
}

// Measure a fresh preview independently of the golden reader. Read-only
// status and the helper binary are simulated, never observed on a host.
func previewRows(t *testing.T, src hookrender.Source, s lp.Snapshot) []lp.Measurement {
	t.Helper()
	files, err := src.Preview(s)
	if err != nil {
		t.Fatal(err)
	}
	var rows []lp.Measurement
	add := func(dest, kind string, bind pack.BindRole, role, sum string) {
		rows = append(rows, lp.Measurement{
			Dest: dest, Kind: kind, ReadOnly: true, BindRole: bind, Role: role, SHA256: sum,
		})
	}
	for _, doc := range files.Documents {
		bind := pack.ConfigOverlay
		switch doc.Role {
		case "provider-policy", "managed-hooks":
			bind = pack.ProviderPolicy
		case "trust-entry":
			bind = ""
		}
		add(doc.Dest, "file", bind, doc.Role, digest([]byte(doc.Content)))
	}
	for _, bind := range src.Declaration.Sandbox[s.Version].Binds {
		if bind.Role == pack.ConfigOverlay && bind.Kind == "folder" {
			add(bind.Inside, bind.Kind, bind.Role, "", lp.FolderDigest(bind.Inside, rows))
		}
	}
	for _, bind := range files.TreeOverlays {
		add(path.Join(src.Layout.Tree, bind.Inside), bind.Kind, bind.Role, "", digest(nil))
	}
	add("/ataniq/hook/table.json", "file", "", "helper-table", digest([]byte(files.HelperTable)))
	add("/ataniq/hook/ataniq-hook", "file", "", "helper-binary", fixtureHelperPin)
	return rows
}

func pinnedBinds(t *testing.T, b build, src hookrender.Source) (lp.DeliveryBinds, string) {
	t.Helper()
	raw := make(map[string][]byte)
	for _, name := range []string{pack.ManifestPath, pack.HooksPath, pack.SandboxPath} {
		raw[name] = read(t, path.Join("..", string(b.name), name))
	}
	pin, ok := holder.DeclarationDigest(b.name)
	if sum, err := pack.DeclarationDigest(raw); !ok || err != nil || sum != pin {
		t.Fatalf("declaration differs from holder pin: %s, %v", sum, err)
	}
	d, err := pack.DecodeDeclaration(raw, src.Layout)
	if err != nil || !reflect.DeepEqual(d, src.Declaration) {
		t.Fatalf("registered declaration differs from pinned files: %v", err)
	}
	// Neither exact build declares optional binds. Reviewer selection
	// changes the contents of a required folder, never its presence.
	return lp.DeliveryBinds{
		Layout: src.Layout, Declared: d.Sandbox[b.version].Binds, Optional: map[string]bool{},
	}, pin
}

func checkBindDelivery(t *testing.T, b build, src hookrender.Source, s lp.Snapshot, scratch []lp.Measurement) {
	t.Helper()
	binds, pin := pinnedBinds(t, b, src)
	store := "/home/lead/.codex/sessions"
	if b.name == "claude" {
		store = "/home/lead/.claude/projects"
	}
	if slices.Contains(src.Layout.CoreRows, store) {
		t.Fatalf("unexpected scratch store bind at %s", store)
	}
	stores := []string{store}

	// The release, request and spec labels exercise identity matching only.
	// There is no encoded spec or approved launch for either candidate.
	label := string(b.name) + "/" + b.version + "/" + s.Agent
	id := lp.DeliveryIdentity{
		Pack: b.name, Version: b.version, Transport: pack.Terminal,
		Builtin: string(b.name) + "@fixture+offline", DeclarationDigest: pin,
		ProfileDigest: digest([]byte("fixture request " + label)), SpecDigest: digest([]byte("fixture spec " + label)),
		Epoch: 1, RegistryID: s.Role, IntentID: "fixture-" + label, Config: src.Layout.Config, Tree: src.Layout.Tree,
	}
	want := lp.DeliveryEvidence{Identity: id, Rows: fixtureDelivery(t, b, id.Tree, s.Agent).Rows}
	got := lp.DeliveryEvidence{Identity: id, Rows: previewRows(t, src, s)}
	if err := lp.VerifyBindDelivery(id, binds, want, got, stores); err != nil {
		t.Fatal(err)
	}

	refuse := func(label string, selection lp.DeliveryBinds, expected, observed lp.DeliveryEvidence, destinations []string) {
		t.Helper()
		if lp.VerifyBindDelivery(id, selection, expected, observed, destinations) == nil {
			t.Errorf("accepted %s", label)
		}
	}
	partial := lp.DeliveryEvidence{Identity: id, Rows: scratch}
	refuse("scratch table", binds, want, partial, nil)
	refuse("scratch even granting store", binds, want, partial, stores)
	refuse("missing store", binds, want, got, nil)
	refuse("duplicate store", binds, want, got, []string{store, store})
	refuse("extra store", binds, want, got, []string{store, id.Config + "/extra"})
	refuse("policy as store", binds, want, got, []string{scratch[0].Dest})
	other := binds
	other.Optional = map[string]bool{store: false}
	refuse("optional choice for required store", other, want, got, stores)
	stale := got
	stale.Identity.Version = b.older
	refuse("older screen build", binds, want, stale, stores)
	stale = got
	stale.Identity.DeclarationDigest = digest([]byte("changed declaration"))
	refuse("matching stale declaration", binds, stale, stale, stores)

	for i, row := range got.Rows {
		bad := got
		bad.Rows = slices.Delete(slices.Clone(got.Rows), i, i+1)
		refuse("omitted "+row.Dest, binds, want, bad, stores)
		if row.BindRole == pack.ProviderPolicy || row.Kind == "folder" {
			refuse("both omit "+row.Dest, binds, bad, bad, stores)
		}
		bad.Rows = slices.Clone(got.Rows)
		bad.Rows[i].SHA256 = digest([]byte("substitution"))
		refuse("changed "+row.Dest, binds, want, bad, stores)
		bad.Rows[i] = row
		bad.Rows[i].ReadOnly = false
		refuse("writable "+row.Dest, binds, want, bad, stores)
		refuse("both writable "+row.Dest, binds, bad, bad, stores)
	}
	for _, extra := range []lp.Measurement{
		{Dest: store, Kind: "folder", BindRole: pack.SessionStore, ReadOnly: true, SHA256: digest(nil)},
		{Dest: store, Kind: "file", BindRole: pack.ProviderPolicy, Role: "store", ReadOnly: true, SHA256: digest([]byte("store"))},
		{Dest: "/etc/extra", Kind: "file", BindRole: pack.ProviderPolicy, Role: "extra", ReadOnly: true, SHA256: digest([]byte("extra"))},
	} {
		bad := got
		bad.Rows = append(slices.Clone(got.Rows), extra)
		refuse("extra "+extra.Kind+" "+extra.Dest, binds, want, bad, stores)
		refuse("both include "+extra.Kind+" "+extra.Dest, binds, bad, bad, stores)
	}

	// Change both sides together so a simple inventory comparison cannot
	// catch the overlap. Only mutate copies of the decoded bind list.
	rt := profile.Runtime(b.name)
	overlaps := []string{profile.SkillsInside(rt), profile.InstructionInside(rt)}
	for _, row := range got.Rows {
		if row.BindRole == pack.ConfigOverlay && row.Kind == "folder" || row.Role == "trust-entry" {
			overlaps = append(overlaps, row.Dest+"/state")
		}
	}
	for i, bind := range binds.Declared {
		switch bind.Role {
		case pack.SessionStore:
			for _, dest := range overlaps {
				bad := binds
				bad.Declared = slices.Clone(binds.Declared)
				bad.Declared[i].Inside = dest
				refuse("overlapping store "+dest, bad, want, got, []string{dest})
			}
		case pack.ProviderPolicy:
			bad := binds
			bad.Declared = slices.Clone(binds.Declared)
			bad.Declared[i].Inside = "/etc/hosts"
			moved := got
			moved.Rows = slices.Clone(got.Rows)
			for j, row := range moved.Rows {
				if row.Dest == bind.Inside {
					moved.Rows[j].Dest = "/etc/hosts"
				}
			}
			refuse("policy over core file "+bind.Inside, bad, moved, moved, stores)
		}
	}
}

// TestDeliveryRequest stops at the holder's request. The common labels below
// isolate the inventory pin across builds and reviewer choices. They represent
// no approved binding, encoded spec, workload observation or launch authority.
func TestDeliveryRequest(t *testing.T) {
	var cases []deliveryRequest
	for _, b := range builds {
		agents := []string{""}
		if b.name == "claude" {
			agents = append(agents, "reviewer")
		}
		for _, agent := range agents {
			cases = append(cases, requestInventory(t, b, agent))
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.check(t)
			for _, other := range cases {
				if other.name != tc.name {
					refuseDeliveryRequest(t, "pin from "+other.name, other.context, tc.binds, tc.preview)
				}
			}
		})
	}
}

type deliveryRequest struct {
	name    string
	context deliverywire.Context
	binds   lp.DeliveryBinds
	preview lp.DeliveryEvidence
	scratch []lp.Measurement
}

func deliveryPin(t *testing.T, binds lp.DeliveryBinds, e lp.DeliveryEvidence) string {
	t.Helper()
	sum, err := deliverywire.PinsDigest(e.Identity, binds, e)
	if err != nil || sum == "" {
		t.Fatal("refused complete delivery pins")
	}
	return sum
}

func requestInventory(t *testing.T, b build, agent string) deliveryRequest {
	t.Helper()
	rt := profile.Runtime(b.name)
	cfg, sb := policyScratch(t, rt, b.version)
	src := source(t, rt, cfg.Role.Project())
	s := lp.Snapshot{Pack: b.name, Version: b.version, Transport: pack.Terminal, Role: cfg.Role.String(), Agent: agent}
	fixture := fixtureDelivery(t, b, src.Layout.Tree, agent)
	policy := fixture.Rows[0]
	in, err := provision.BuildInputs(cfg, sb, policy.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if rt == profile.Codex {
		in.Sources.ManagedSettingsInside = policy.Dest // same concession as TestScratchDelivery
	}
	rows, err := sandboxstart.BindTable(in, 1000, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var scratch []lp.Measurement
	src.Layout.CoreRows = []string{"/ataniq/hook"}
	for _, row := range rows {
		if row.SourceRole == profile.RoleManagedSettings {
			scratch = append(scratch, lp.Measurement{
				Dest: row.Inside, Kind: "file", ReadOnly: row.Kind == profile.KindRoBind,
				BindRole: pack.ProviderPolicy, Role: "provider-policy", SHA256: in.Sources.ManagedSettingsSHA256,
			})
		} else if row.Inside != "/" {
			src.Layout.CoreRows = append(src.Layout.CoreRows, row.Inside)
		}
	}
	if !slices.Equal(scratch, []lp.Measurement{policy}) {
		t.Fatal("expected the single scratch policy row")
	}
	binds, declaration := pinnedBinds(t, b, src)
	id := lp.DeliveryIdentity{
		Pack: b.name, Version: b.version, Transport: pack.Terminal,
		Builtin: string(b.name) + "@fixture+offline", DeclarationDigest: declaration,
		ProfileDigest: digest([]byte("fixture request")), SpecDigest: digest([]byte("fixture spec")),
		Epoch: 1, RegistryID: s.Role, IntentID: "fixture", Config: src.Layout.Config, Tree: src.Layout.Tree,
	}
	want := lp.DeliveryEvidence{Identity: id, Rows: slices.Clone(fixture.Rows)}
	got := lp.DeliveryEvidence{Identity: id, Rows: previewRows(t, src, s)}
	store := id.Config + "/sessions"
	if rt == profile.Claude {
		store = id.Config + "/projects"
	}
	if err := lp.VerifyBindDelivery(id, binds, want, got, []string{store}); err != nil {
		t.Fatal(err)
	}
	// Preview visits the selected agent first. Give both independent lists
	// the same order without dropping duplicates or copying any row across.
	byDest := func(a, b lp.Measurement) int { return strings.Compare(a.Dest, b.Dest) }
	slices.SortFunc(want.Rows, byDest)
	slices.SortFunc(got.Rows, byDest)
	if !slices.Equal(want.Rows, got.Rows) {
		t.Fatal("preview differs from reviewed inventory")
	}
	c := deliverywire.Context{
		BindingSHA256: digest([]byte("fixture binding")), WrapperSHA256: digest([]byte("fixture wrapper")),
		ManifestSHA256: digest([]byte("fixture manifest")), SandboxProfileSHA256: digest([]byte("fixture sandbox")),
		SpecSHA256: id.SpecDigest, HelperSHA256: fixtureHelperPin, PinsSHA256: deliveryPin(t, binds, want),
	}
	if deliveryPin(t, binds, got) != c.PinsSHA256 {
		t.Fatal("preview pin differs from fixture")
	}
	name := string(b.name) + "/" + b.version
	if agent != "" {
		name += "/" + agent
	}
	return deliveryRequest{name, c, binds, got, scratch}
}

func refuseDeliveryRequest(t *testing.T, label string, ctx deliverywire.Context, selection lp.DeliveryBinds, e lp.DeliveryEvidence) {
	t.Helper()
	h, frame, key, err := deliverywire.NewRequest(ctx, e.Identity, selection, e)
	if err != deliverywire.ErrRefused || h != (deliverywire.Holder{}) || frame != nil || key != (deliverywire.Key{}) {
		t.Errorf("%s: expected refusal without holder, frame or key", label)
	}
}

func (tc deliveryRequest) check(t *testing.T) {
	c, binds, got := tc.context, tc.binds, tc.preview
	id := got.Identity
	h, frame, key, err := deliverywire.NewRequest(c, id, binds, got)
	// The v1 frame places the canonical pins after length, challenge and
	// context digest, before the MAC. Check the bytes actually sent.
	const start, mac = 4 + 32 + 32, 32
	if err != nil || h == (deliverywire.Holder{}) || len(frame) <= start+mac || len(frame) > deliverywire.MaxRequestBytes {
		t.Fatal("missing complete delivery request")
	}
	if digest(frame[start:len(frame)-mac]) != c.PinsSHA256 {
		t.Fatal("request does not carry the fixture pins")
	}
	copyKey := key
	raw, err := key.Take()
	if err != nil || raw == [32]byte{} || bytes.Contains(frame, raw[:]) {
		t.Fatal("missing or exposed measurement key")
	}
	clear(raw[:])
	if again, err := copyKey.Take(); err != deliverywire.ErrRefused || again != [32]byte{} {
		t.Fatal("key copy survived consumption")
	}

	invalid := func(label string, selection lp.DeliveryBinds, e lp.DeliveryEvidence) {
		t.Helper()
		if sum, err := deliverywire.PinsDigest(id, selection, e); err != deliverywire.ErrRefused || sum != "" {
			t.Errorf("%s: pinned invalid inventory", label)
		}
		refuseDeliveryRequest(t, label, c, selection, e)
	}
	changed := func(label string, selection lp.DeliveryBinds, e lp.DeliveryEvidence) string {
		t.Helper()
		sum := deliveryPin(t, selection, e)
		if sum == c.PinsSHA256 {
			t.Errorf("%s: unchanged pin", label)
		}
		refuseDeliveryRequest(t, label, c, selection, e)
		return sum
	}
	// Scratch supplies at most the policy (TestScratchDelivery). Even
	// granting every other file cannot replace a required folder root.
	bad := got
	bad.Rows = tc.scratch
	invalid("scratch policy alone", binds, bad)
	bad.Rows = slices.Clone(got.Rows)
	bad.Rows[0], bad.Rows[1] = bad.Rows[1], bad.Rows[0]
	changed("row order", binds, bad)
	less := binds
	less.Layout.CoreRows = slices.DeleteFunc(slices.Clone(binds.Layout.CoreRows), func(dest string) bool {
		return dest == "/etc/hosts"
	})
	changed("missing core reservation", less, got)
	stale := got
	stale.Identity.DeclarationDigest = digest([]byte("other declaration"))
	changed("other declaration", binds, stale)
	for i, row := range got.Rows {
		bad.Rows = slices.Clone(got.Rows)
		bad.Rows[i].SHA256 = digest([]byte("changed content"))
		switch {
		case row.Kind == "folder" || row.Role == "agent":
			invalid("inconsistent folder digest "+row.Dest, binds, bad)
		case row.Role == "helper-binary":
			// Even a new inventory pin cannot replace the separate helper pin.
			other := c
			other.PinsSHA256 = changed("helper binary", binds, bad)
			refuseDeliveryRequest(t, "repinned helper binary", other, binds, bad)
		default:
			changed("changed "+row.Dest, binds, bad)
		}
		bad.Rows = slices.Delete(slices.Clone(got.Rows), i, i+1)
		if row.Role == "agent" || row.Role == "trust-entry" {
			// Neither file has a bind of its own. A consistent omission
			// is structurally possible but must change the approved pin.
			for j, parent := range bad.Rows {
				if parent.Kind == "folder" {
					bad.Rows[j].SHA256 = lp.FolderDigest(parent.Dest, bad.Rows)
				}
			}
			changed("missing "+row.Dest, binds, bad)
		} else {
			invalid("missing "+row.Dest, binds, bad)
		}
	}
	for i, d := range binds.Declared {
		if d.Role != pack.SessionStore {
			continue
		}
		other := binds
		other.Declared = slices.Delete(slices.Clone(binds.Declared), i, i+1)
		changed("missing store declaration", other, got)
		other.Declared = slices.Clone(binds.Declared)
		other.Declared[i].Inside += "-other"
		changed("moved store", other, got)
		// Neither declaration has optional binds. Exercise both decisions
		// on a copy only, holding every immutable measurement fixed.
		other.Declared[i] = d
		other.Declared[i].Optional = true
		invalid("missing store choice", other, got)
		other.Optional = map[string]bool{d.Inside: true}
		selected := c
		selected.PinsSHA256 = changed("optional store selected", other, got)
		other.Optional[d.Inside] = false
		if changed("optional store omitted", other, got) == selected.PinsSHA256 {
			t.Error("optional store decision left the pin unchanged")
		}
		refuseDeliveryRequest(t, "changed store choice", selected, other, got)
	}
}
