package leaddaemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
)

// pk4Approved is an offline comparison target. The caller must authenticate
// the binding and card facts and independently pin the policy, requirements
// (including the final byte digest), profile layout and complete manifest.
// Today's signed records alone cannot supply these. No composition sets
// managedDrive.spec. An agreement grants neither a start nor a release.
type pk4Approved struct {
	Binding                  wire.LaunchBinding
	DefinitionRevision       string
	DefinitionSHA256         string
	ProfileDigest            string
	Provider                 managedprovision.CardProvider
	PolicyDigest, Recognizer string
	Want                     wire.LaunchRequirements
	Manifest                 lp.DeliveryEvidence
	Layout                   pk4Layout
	// Pin presence or absence for every optional destination independently
	// of the candidate files and mutable stores.
	OptionalBinds map[string]bool
	// The declaration names binds but does not identify hook documents.
	// Pin the complete set of rendered hook settings for this exact build
	// independently of the candidate inventory and the card's boolean.
	HookSettings []lp.Measurement
}

// pk4Layout pins inside paths independently of both inventories and the
// declaration. Other holds all remaining occupied profile destinations.
type pk4Layout struct {
	Config, Tree, Skills, Instructions string
	Other                              []string
}

func (l pk4Layout) bindLayout() (pack.BindLayout, error) {
	if l.Skills == l.Instructions || path.Dir(l.Skills) != l.Config || path.Dir(l.Instructions) != l.Config {
		return pack.BindLayout{}, errPK4Managed
	}
	return pack.BindLayout{
		Config: l.Config, Tree: l.Tree,
		CoreRows: append([]string{l.Config, l.Tree, "/ataniq/hook", l.Skills, l.Instructions}, l.Other...),
	}, nil
}

// pk4ManagedProducer handles fresh terminal leads. It consumes the registry's
// verified entry and the provisioner's exact file. It neither verifies a
// signature nor infers approval from the file's card. The sandbox plan,
// agent installation and effective mounts are outside this comparison.
// Keep the sources stable through agreement. File bytes are measured again
// before dial, but this cannot detect changes on a host.
// DecodeFile is the trusted strict format decoder for a policy role. It has
// no I/O and receives only the bytes measured here, never a caller's view.
type pk4ManagedProducer struct {
	Approved    pk4Approved
	Registry    leadregistry.Entry
	Inputs      []byte
	Declaration map[string][]byte
	Policy      *lp.Policy
	Files       []pk4Source
	// SessionStores are synthetic observations outside LaunchSpec. No
	// store content or writable mount is conveyed by this comparison.
	SessionStores []string
	DecodeFile    func(role string, data []byte) ([]lp.Entry, error)
}

var errPK4Managed = errors.New("leaddaemon: managed launch evidence refused")

// pk4RegistryIntent uses the same encoding as Requested.Digest. In
// particular no access-mode field or other non-matcher byte can be lost.
func pk4RegistryIntent(raw []byte) (string, lp.View, error) {
	var r leadregistry.Requested
	if json.Unmarshal(raw, &r) != nil || !r.Pack.IsZero() {
		return "", lp.View{}, errPK4Managed
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(raw, canonical) {
		return "", lp.View{}, errPK4Managed
	}
	return managedprovision.Digest(raw), lp.View{Pack: pack.Name(r.Provider), Version: r.Version, Mode: r.PermissionMode, Model: r.Model, Effort: r.Effort}, nil
}

func (a pk4Approved) matches(b wire.LaunchBinding, e leadregistry.Entry) bool {
	if b.Validate() != nil || b != a.Binding || e.Assignment == nil || e.Intent == nil ||
		e.Role.Kind() != leadrole.KindLead || e.Role.String() != b.Role || e.ProfileLaunchable() != nil {
		return false
	}
	head, i := e.Assignment.Head, e.Intent
	return head.Key.Home == b.Home && head.Key.Project == e.Role.Project() && head.Key.Role == planRoleWord &&
		head.BindingID == b.BindingID && e.Epoch == b.Epoch && i.Epoch == b.Epoch && i.ID == b.Intent &&
		i.Outcome == leadregistry.OutcomeLaunched && i.ProfileDigest == a.ProfileDigest && e.Requested.Digest() == a.ProfileDigest
}

func (p pk4ManagedProducer) produce(ctx context.Context, b wire.LaunchBinding) (pk4LaunchInput, error) {
	if err := ctx.Err(); err != nil {
		return pk4LaunchInput{}, err
	}
	a, e := p.Approved, p.Registry
	if !a.matches(b, e) ||
		p.Policy == nil || p.Policy.Digest() != a.PolicyDigest || p.DecodeFile == nil ||
		a.Want.Build.Module == "" || a.Want.Build.Version == "" || a.Want.Build.Revision == "" ||
		a.Want.HookFrame == 0 || !a.Want.Session {
		return pk4LaunchInput{}, errPK4Managed
	}
	m, err := managedprovision.Decode(p.Inputs)
	if err != nil || m.Card == nil || m.Project != e.Role.Project() || managedprovision.Digest(p.Inputs) != a.DefinitionSHA256 ||
		m.Card.Definition.Revision != a.DefinitionRevision || m.Card.Provider != a.Provider {
		return pk4LaunchInput{}, errPK4Managed
	}
	// m.ProfileDigest pins the sandbox plan, distinct from Requested.
	raw, err := json.Marshal(e.Requested)
	if err != nil {
		return pk4LaunchInput{}, errPK4Managed
	}
	r := e.Requested
	s := lp.Snapshot{
		Pack: pack.Name(r.Provider), Version: r.Version, Role: b.Role, Transport: pack.Terminal,
		Mode: r.PermissionMode, Model: r.Model, Effort: r.Effort, Recognizer: a.Recognizer,
		Requested: raw, ProfileDigest: a.ProfileDigest,
	}
	build, err := p.build(s, m.Agent.Env)
	if err != nil {
		return pk4LaunchInput{}, err
	}
	rendered, refusal := lp.Expand(p.Policy, *build.Launch, s)
	if refusal != nil {
		return pk4LaunchInput{}, refusal
	}
	if !slices.Equal(rendered.Argv, m.Agent.Argv) {
		return pk4LaunchInput{}, errPK4Managed
	}
	spec := wire.LaunchSpec{
		Version: wire.LaunchSpecVersion, Pack: a.Want.Pack, RegistryID: b.Role, Epoch: b.Epoch, IntentID: b.Intent,
		RequestedProfile: raw, ProfileDigest: s.ProfileDigest, Argv: rendered.Argv, Env: []wire.LaunchEnv{},
	}
	for _, name := range slices.Sorted(maps.Keys(rendered.Env)) {
		spec.Env = append(spec.Env, wire.LaunchEnv{Name: name, Value: rendered.Env[name]})
	}
	// At most twelve wire binds, the trust entry and two helpers.
	if len(a.Manifest.Rows) > 15 || len(a.HookSettings) == 0 || len(a.HookSettings) > len(build.Binds) {
		return pk4LaunchInput{}, errPK4Managed
	}
	a.Manifest.Rows = slices.Clone(a.Manifest.Rows)
	a.Layout.Other = slices.Clone(a.Layout.Other)
	a.HookSettings = slices.Clone(a.HookSettings)
	a.OptionalBinds = maps.Clone(a.OptionalBinds)
	check := &pk4ManagedCheck{
		approved: a, files: p.Files, decode: p.DecodeFile,
		binds: build.Binds, stores: p.SessionStores,
	}
	rows, err := check.render(&spec)
	if err != nil {
		return pk4LaunchInput{}, err
	}
	payload, err := wire.EncodeLaunchSpec(spec)
	if err != nil {
		return pk4LaunchInput{}, errPK4Managed
	}
	sent, err := wire.DecodeLaunchSpec(payload, a.Want.SpecDigest)
	if err != nil {
		return pk4LaunchInput{}, err
	}
	inv, views, err := check.verify(s, sent, payload, rows)
	if err != nil {
		return pk4LaunchInput{}, err
	}
	decoded := pk4DecodedSpec(sent, pack.Terminal)
	s.Requested = sent.RequestedProfile
	judged, refusal := lp.JudgeManaged(p.Policy, *build.Launch, s, decoded, pk4RegistryIntent, inv, views)
	if refusal != nil {
		return pk4LaunchInput{}, refusal
	}
	provider := managedprovision.CardProvider{
		Name: string(judged.Pack), Build: judged.Build, PermissionMode: judged.Mode, Class: string(judged.Class),
		RemoteControlOff: judged.RemoteControlOff, WorkspaceHooksOff: judged.WorkspaceHooksOff,
		HookSettingsReadOnly: check.hookSettingsReadOnly(rows),
	}
	if !provider.HookSettingsReadOnly || provider != a.Provider || judged.PolicyDigest != a.PolicyDigest {
		return pk4LaunchInput{}, errPK4Managed
	}
	check.judged = judged
	return pk4LaunchInput{Spec: payload, Want: a.Want, Rendered: rendered, Policy: p.Policy,
		Snapshot: s, Intent: pk4RegistryIntent, managed: check}, nil
}

// Select the template from the pinned bytes, never from a second description
// of the declaration. Aliases do not select builds.
func (p pk4ManagedProducer) build(s lp.Snapshot, env []string) (pack.Sandbox, error) {
	layout, err := p.Approved.Layout.bindLayout()
	if err != nil {
		return pack.Sandbox{}, err
	}
	layout.CheckExtraEnv = func(values map[string]string) error {
		if len(values) != len(env) {
			return errPK4Managed
		}
		for _, pair := range env {
			key, value, _ := strings.Cut(pair, "=")
			if v, ok := values[key]; !ok || v != value {
				return errPK4Managed
			}
		}
		return nil
	}
	d, err := pack.DecodeDeclaration(p.Declaration, layout)
	if err != nil || d.Manifest.Name != s.Pack || !slices.ContainsFunc(d.Manifest.Builds, func(b pack.Build) bool {
		return b.Version == s.Version && slices.Contains(b.Transports, pack.Terminal)
	}) {
		return pack.Sandbox{}, errPK4Managed
	}
	digest, err := pack.DeclarationDigest(p.Declaration)
	build := d.Sandbox[s.Version]
	if err != nil || digest != p.Approved.Want.Pack.DeclarationDigest || build.Launch == nil || len(build.Launch.Env) != len(env) {
		return pack.Sandbox{}, errPK4Managed
	}
	return build, nil
}

// pk4Source is one complete in-memory candidate, including empty overlays.
// Source is the wire locator for a policy, overlay or helper table. No path
// is resolved here. Include every row, even a shadowing destination.
// ReadOnly is a synthetic observation. Only Data is measured here.
// Neither a matching manifest nor a declaration attests an actual mount.
type pk4Source struct {
	Source, Dest, Kind, Role string
	BindRole                 pack.BindRole
	ReadOnly                 bool
	Data                     []byte
}

type pk4ManagedCheck struct {
	approved pk4Approved
	judged   lp.Managed
	binds    []pack.Bind
	stores   []string
	files    []pk4Source
	decode   func(string, []byte) ([]lp.Entry, error)
}

// render fills the wire inventory and measures the same bytes. The offline
// subset supports individual policy/config files, empty tree overlays,
// a whole trust entry and both helpers. Other bind shapes fail closed.
func (c *pk4ManagedCheck) render(spec *wire.LaunchSpec) ([]lp.Measurement, error) {
	if len(c.files) != len(c.approved.Manifest.Rows) {
		return nil, errPK4Managed
	}
	var rows []lp.Measurement
	spec.PolicyFiles, spec.TreeOverlays = []wire.PolicyFile{}, []wire.TreeOverlay{}
	seen := make(map[string]bool)
	for _, f := range c.files {
		if f.Data == nil {
			return nil, errPK4Managed
		}
		if f.Role != "trust-entry" && f.Role != "helper-binary" {
			src := f.Source
			if seen[src] || path.Clean(src) != src || src == "." || src == "/" || src == ".." || strings.HasPrefix(src, "../") {
				return nil, errPK4Managed
			}
			seen[src] = true
		}
		hash := managedprovision.Digest(f.Data)
		rows = append(rows, lp.Measurement{
			Dest: f.Dest, Kind: f.Kind, Role: f.Role, BindRole: f.BindRole, ReadOnly: f.ReadOnly, SHA256: hash,
		})
		switch f.BindRole {
		case pack.ProviderPolicy, pack.ConfigOverlay:
			if f.Kind != "file" {
				return nil, errPK4Managed
			}
			spec.PolicyFiles = append(spec.PolicyFiles, wire.PolicyFile{Source: f.Source, Inside: f.Dest, SHA256: hash})
		case pack.TreeOverlay:
			rel := strings.TrimPrefix(f.Dest, c.approved.Layout.Tree+"/")
			spec.TreeOverlays = append(spec.TreeOverlays, wire.TreeOverlay{Rel: rel, Source: f.Source, Dir: f.Kind == "folder"})
		case "":
			switch f.Role {
			case "helper-table":
				spec.HelperTable = f.Source
			case "trust-entry":
				spec.TrustFile = bytes.Clone(f.Data)
			case "helper-binary":
				// Pinned by the manifest, with no wire member.
			default:
				return nil, errPK4Managed
			}
		default:
			return nil, errPK4Managed
		}
	}
	if spec.TrustFile == nil {
		return nil, errPK4Managed
	}
	return rows, nil
}

// verify compares independent launch pins, manifest and measurements before
// handing any data to the file decoder. The declaration must cover every bind.
func (c *pk4ManagedCheck) verify(s lp.Snapshot, spec wire.LaunchSpec, payload []byte, rows []lp.Measurement) (lp.Inventory, []lp.FileView, error) {
	a := c.approved
	layout, err := a.Layout.bindLayout()
	if err != nil {
		return nil, nil, err
	}
	id := lp.DeliveryIdentity{
		Pack: pack.Name(a.Provider.Name), Version: a.Provider.Build, Transport: pack.Terminal,
		Builtin: a.Want.Pack.Name, DeclarationDigest: a.Want.Pack.DeclarationDigest,
		ProfileDigest: a.ProfileDigest, SpecDigest: a.Want.SpecDigest,
		Epoch: a.Binding.Epoch, RegistryID: a.Binding.Role, IntentID: a.Binding.Intent,
		Config: layout.Config, Tree: layout.Tree,
	}
	got := lp.DeliveryEvidence{Rows: rows, Identity: lp.DeliveryIdentity{
		Pack: s.Pack, Version: s.Version, Transport: s.Transport,
		Builtin: spec.Pack.Name, DeclarationDigest: spec.Pack.DeclarationDigest,
		ProfileDigest: managedprovision.Digest(spec.RequestedProfile), SpecDigest: managedprovision.Digest(payload),
		Epoch: spec.Epoch, RegistryID: spec.RegistryID, IntentID: spec.IntentID, Config: id.Config, Tree: id.Tree,
	}}
	binds := lp.DeliveryBinds{
		Layout:   layout,
		Declared: c.binds, Optional: a.OptionalBinds,
	}
	if lp.VerifyBindDelivery(id, binds, a.Manifest, got, c.stores) != nil {
		return nil, nil, errPK4Managed
	}
	var inv lp.Inventory
	var views []lp.FileView
	expected := make(map[string]string)
	for _, row := range a.Manifest.Rows {
		if row.BindRole == pack.ProviderPolicy || row.BindRole == pack.ConfigOverlay {
			inv = append(inv, lp.ExpectedFile{PathRole: row.Role, Dest: row.Dest})
			expected[row.Dest] = row.SHA256
		}
	}
	for i, row := range rows {
		hash, ok := expected[row.Dest]
		if !ok {
			continue
		}
		entries, err := c.decode(row.Role, bytes.Clone(c.files[i].Data))
		if err != nil {
			return nil, nil, errPK4Managed
		}
		views = append(views, lp.FileView{PathRole: row.Role, Dest: row.Dest,
			BytesSHA256: hash, InstalledSHA256: row.SHA256, Entries: entries})
	}
	return inv, views, nil
}

// After VerifyBindDelivery, each measured row matches the pinned manifest.
// Require every expected hook document at a mandatory file bind of the
// pinned declaration. An unrelated policy file or helper cannot stand in.
func (c *pk4ManagedCheck) hookSettingsReadOnly(rows []lp.Measurement) bool {
	seen := make(map[string]bool)
	for _, want := range c.approved.HookSettings {
		if seen[want.Dest] || !want.ReadOnly || want.Kind != "file" ||
			(want.BindRole != pack.ProviderPolicy && want.BindRole != pack.ConfigOverlay) ||
			!slices.Contains(c.binds, pack.Bind{Role: want.BindRole, Kind: "file", Inside: want.Dest}) ||
			!slices.Contains(rows, want) {
			return false
		}
		seen[want.Dest] = true
	}
	return len(seen) != 0
}

// recheck runs in the real client before it dials. The spec is decoded
// against Want and the original independent pins must still hold.
func (c *pk4ManagedCheck) recheck(b wire.LaunchBinding, in pk4LaunchInput, spec wire.LaunchSpec, decoded lp.Spec) (lp.Verdict, error) {
	a := c.approved
	if b != a.Binding || in.Want != a.Want || in.Policy == nil || in.Policy.Digest() != a.PolicyDigest ||
		spec.RegistryID != b.Role || in.Rendered.Role != b.Role || decoded.Transport != pack.Terminal {
		return lp.Verdict{}, errPK4Managed
	}
	var fresh wire.LaunchSpec
	rows, err := c.render(&fresh)
	if err != nil || !slices.Equal(spec.PolicyFiles, fresh.PolicyFiles) || !slices.Equal(spec.TreeOverlays, fresh.TreeOverlays) ||
		spec.HelperTable != fresh.HelperTable || !bytes.Equal(spec.TrustFile, fresh.TrustFile) {
		return lp.Verdict{}, errPK4Managed
	}
	inv, views, err := c.verify(in.Snapshot, spec, in.Spec, rows)
	if err != nil {
		return lp.Verdict{}, err
	}
	if !c.hookSettingsReadOnly(rows) {
		return lp.Verdict{}, errPK4Managed
	}
	s := in.Snapshot
	s.Requested = spec.RequestedProfile
	checked, r := lp.RecheckManaged(in.Policy, decoded, s, pk4RegistryIntent, inv, views)
	if r != nil {
		return lp.Verdict{}, &pk4RecheckError{Refusal: r}
	}
	if !reflect.DeepEqual(c.judged, checked) {
		return lp.Verdict{}, errPK4Managed
	}
	return checked.Verdict, nil
}
