// Package launchcommit derives a fresh terminal lead's expected launch bytes
// offline. On Linux, VerifyCandidate checks agreement in the holder and
// returns pins for separate delivery measurement. Neither operation
// authenticates a launch record, establishes provider behavior or permits
// a start.
package launchcommit

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
)

const (
	Schema   = "ataniq.launch-commitment/1"
	MaxBytes = 4 * wire.MaxControlPayload
)

var ErrInvalid = errors.New("launchcommit: invalid or mismatched launch commitment")

// Commitment is encoded with encoding/json.Marshal, without a trailing LF.
// All members are required. Use empty arrays and objects for empty collections.
// Schema 1 fixes terminal transport, session support and launch spec version 1.
// Build is the exact terminal version, distinct from the builtin in Pack
// and the executable identity in HolderBuild. Optional keys are absolute
// inside destinations. Stores lists only selected mutable directories.
// There is no slot for a launch epoch, intent or final spec digest.
type Commitment struct {
	Schema               string
	RegistryID           string
	Pack                 wire.PackIdentity
	Provider             pack.Name
	Build                string
	HolderBuild          wire.HolderBuild
	HookFrame            uint16
	RequestedProfile     []byte
	PolicyDigest         string
	Recognizer           string
	DefinitionSHA256     string
	DefinitionRevision   string
	SandboxProfileDigest string
	Template             Template
	Layout               Layout
	Optional             map[string]bool
	Artifacts            []Artifact
	Stores               []string
}

// Template preserves wire order, including the order of policy and overlay
// rows. Env is in strictly increasing name order, as emitted by the producer.
type Template struct {
	Argv         []string
	Env          []wire.LaunchEnv
	PolicyFiles  []wire.PolicyFile
	HelperTable  string
	TreeOverlays []wire.TreeOverlay
	TrustFile    []byte
}

// Inputs are independent holder facts. Binding must come from a verified
// launch record. RequestedDigest covers the original registry bytes, distinct
// from the sandbox plan. Definition is the exact approved managed inputs file.
// Declaration and Policy are local pack data. HelperSHA256 independently
// identifies the helper executable. No field comes from the peer.
type Inputs struct {
	Binding              wire.LaunchBinding
	RequestedDigest      string
	SandboxProfileDigest string
	Definition           []byte
	Declaration          map[string][]byte
	Policy               *lp.Policy
	HelperSHA256         string
}

// Result owns its bytes and inventories. Want.SpecDigest covers Payload
// exactly. Binds includes unselected declarations and all optional decisions.
// HookSettings is the pinned subset of Manifest marked for mandatory hooks.
// Supply independent observations and store destinations to VerifyBindDelivery.
type Result struct {
	Payload      []byte
	Want         wire.LaunchRequirements
	Binds        lp.DeliveryBinds
	Manifest     lp.DeliveryEvidence
	HookSettings []lp.Measurement
	Stores       []string
}

// Derive requires an independently authenticated lowercase SHA-256 of raw.
// The caller must select that pin for this launch outside the commitment.
// Hashing a supplied document and trusting its own hash provides no approval.
func Derive(raw []byte, expectedSHA256 string, in Inputs) (Result, error) {
	if len(raw) > MaxBytes || managedprovision.Digest(raw) != expectedSHA256 || in.Binding.Validate() != nil {
		return Result{}, ErrInvalid
	}
	var c Commitment
	if json.Unmarshal(raw, &c) != nil || c.Schema != Schema || c.RegistryID != in.Binding.Role {
		return Result{}, ErrInvalid
	}
	// Reject alternate spellings, unknown, missing or repeated members and
	// noncanonical encodings even when the supplied digest matches.
	canonical, err := json.Marshal(c)
	if err != nil || !bytes.Equal(raw, canonical) {
		return Result{}, ErrInvalid
	}
	binds, err := c.checkInputs(in)
	if err != nil {
		return Result{}, ErrInvalid
	}
	t := c.Template
	spec := wire.LaunchSpec{
		Version: wire.LaunchSpecVersion, Pack: c.Pack, RegistryID: c.RegistryID,
		Epoch: in.Binding.Epoch, IntentID: in.Binding.Intent,
		RequestedProfile: c.RequestedProfile, ProfileDigest: in.RequestedDigest,
		Argv: t.Argv, Env: t.Env, PolicyFiles: t.PolicyFiles,
		HelperTable: t.HelperTable, TreeOverlays: t.TreeOverlays, TrustFile: t.TrustFile,
	}
	payload, err := wire.EncodeLaunchSpec(spec)
	if err != nil {
		return Result{}, ErrInvalid
	}
	want := wire.LaunchRequirements{
		Build: c.HolderBuild, Pack: c.Pack, SpecDigest: managedprovision.Digest(payload),
		HookFrame: c.HookFrame, Session: true,
	}
	// Apply the wire's build and capability grammar to the pinned values.
	_, err = wire.EncodeControlHello(wire.ControlHello{
		Version: wire.PreStartVersion, Selected: wire.PreStartVersion,
		Range: wire.VersionRange{Min: wire.PreStartVersion, Max: wire.PreStartVersion},
		Build: want.Build, Packs: []wire.PackIdentity{want.Pack},
		HookFrames: []uint16{want.HookFrame}, Session: want.Session, SpecDigest: want.SpecDigest,
	})
	if err != nil {
		return Result{}, ErrInvalid
	}
	manifest, err := c.delivery(spec, want.SpecDigest, binds, in.HelperSHA256)
	if err != nil {
		return Result{}, ErrInvalid
	}
	result := Result{Payload: payload, Want: want, Binds: binds, Manifest: manifest, Stores: c.Stores}
	for _, a := range c.Artifacts {
		if a.HookSettings {
			result.HookSettings = append(result.HookSettings, a.Measurement)
		}
	}
	return result, nil
}

// Mirror only the current unextended leadregistry.Requested encoding. The
// holder must not depend on the registry. Even access mode, which the matcher
// does not consume, is required and covered by the exact byte digest.
func requested(raw []byte) (string, lp.View, error) {
	var r struct {
		Provider pack.Name `json:"provider"`
		Version  string    `json:"version"`
		Model    string    `json:"model"`
		Effort   string    `json:"effort"`
		Mode     string    `json:"permission_mode"`
		Access   string    `json:"access_mode"`
	}
	if json.Unmarshal(raw, &r) != nil || len(r.Access) > 128 || strings.TrimSpace(r.Access) == "" ||
		strings.ContainsFunc(r.Access, unicode.IsControl) || strings.ContainsAny(r.Access, "\u2028\u2029") ||
		r.Model == "" || r.Effort == "" || r.Mode == "" {
		return "", lp.View{}, ErrInvalid
	}
	canonical, err := json.Marshal(r)
	if err != nil || !bytes.Equal(raw, canonical) {
		return "", lp.View{}, ErrInvalid
	}
	return managedprovision.Digest(raw), lp.View{Pack: r.Provider, Version: r.Version, Model: r.Model, Effort: r.Effort, Mode: r.Mode}, nil
}

func (c Commitment) checkInputs(in Inputs) (lp.DeliveryBinds, error) {
	var none lp.DeliveryBinds
	role, err := leadrole.Parse(c.RegistryID)
	if err != nil || role.Kind() != leadrole.KindLead || in.Policy == nil || in.Policy.Digest() != c.PolicyDigest {
		return none, ErrInvalid
	}
	builtin, err := pack.BuiltinIdentity(c.Provider, c.HolderBuild.Version, c.HolderBuild.Revision)
	if err != nil || builtin != c.Pack.Name {
		return none, ErrInvalid
	}
	digest, view, err := requested(c.RequestedProfile)
	if err != nil || digest != in.RequestedDigest || view.Pack != c.Provider || view.Version != c.Build {
		return none, ErrInvalid
	}
	m, err := managedprovision.Decode(in.Definition)
	if err != nil || m.Card == nil || m.Project != role.Project() || managedprovision.Digest(in.Definition) != c.DefinitionSHA256 ||
		m.Card.Definition.Revision != c.DefinitionRevision || m.ProfileDigest != c.SandboxProfileDigest ||
		m.ProfileDigest != in.SandboxProfileDigest || m.ProfileDigest == strings.Repeat("0", 64) ||
		!slices.Equal(m.Agent.Argv, c.Template.Argv) || len(m.Agent.Env) != len(c.Template.Env) {
		return none, ErrInvalid
	}
	// The producer sorts by name and sandboxstart compares the definition
	// positionally. Check both before projecting to the policy's map.
	env := make(map[string]string, len(m.Agent.Env))
	for i, e := range c.Template.Env {
		name, value, _ := strings.Cut(m.Agent.Env[i], "=")
		if name != e.Name || value != e.Value || (i > 0 && c.Template.Env[i-1].Name >= e.Name) {
			return none, ErrInvalid
		}
		env[name] = value
	}
	layout, err := c.Layout.bindLayout()
	if err != nil {
		return none, ErrInvalid
	}
	layout.CheckExtraEnv = func(values map[string]string) error {
		if !maps.Equal(values, env) {
			return ErrInvalid
		}
		return nil
	}
	d, err := pack.DecodeDeclaration(in.Declaration, layout)
	if err != nil || d.Manifest.Name != c.Provider || !slices.ContainsFunc(d.Manifest.Builds, func(b pack.Build) bool {
		return b.Version == c.Build && slices.Contains(b.Transports, pack.Terminal)
	}) {
		return none, ErrInvalid
	}
	build := d.Sandbox[c.Build]
	sum, err := pack.DeclarationDigest(in.Declaration)
	if err != nil || sum != c.Pack.DeclarationDigest || build.Launch == nil {
		return none, ErrInvalid
	}
	s := lp.Snapshot{
		Pack: c.Provider, Version: c.Build, Role: c.RegistryID, Transport: pack.Terminal,
		Mode: view.Mode, Model: view.Model, Effort: view.Effort, Recognizer: c.Recognizer,
		Requested: c.RequestedProfile, ProfileDigest: digest,
	}
	spec := lp.Spec{Role: s.Role, Transport: s.Transport, Argv: c.Template.Argv, Env: env, ProfileDigest: digest}
	v, refusal := lp.Judge(in.Policy, *build.Launch, s, spec, requested)
	p := m.Card.Provider
	if refusal != nil || p.Name != string(c.Provider) || p.Build != c.Build || p.PermissionMode != view.Mode || p.Class != string(v.Class) {
		return none, ErrInvalid
	}
	// The two decoders and bindLayout allocate fresh collections per call.
	// Keep the declaration-only environment callback out of delivery data.
	layout.CheckExtraEnv = nil
	return lp.DeliveryBinds{Layout: layout, Declared: build.Binds, Optional: c.Optional}, nil
}
