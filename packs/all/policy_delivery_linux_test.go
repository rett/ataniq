//go:build linux && ataniq_canary

package all_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadcanary"
	"ataniq/internal/leadcanary/provision"
	"ataniq/internal/leadcanary/provision/hookrender"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/pack"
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
			fixture := fixtureDelivery(t, b)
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
					dest := strings.Replace(companion.Dest, "/work/sample/", src.Layout.Tree+"/", 1)
					if row.Inside == dest {
						t.Fatalf("unexpected scratch companion at %s", dest)
					}
				}
			}
			if !slices.Equal(got.Rows, []hookrender.Measurement{policy}) {
				t.Fatal("expected the single matching policy row")
			}
			if err := src.VerifyDelivery(s, fixtureHelperPin, got); err == nil {
				t.Fatal("accepted policy alone")
			}
		})
	}
}
