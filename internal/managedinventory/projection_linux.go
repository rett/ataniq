// Package managedinventory compares offline terminal launch projections.
// Callers authenticate all approval inputs, including the declaration and its
// complete bind selection, and keep inputs stable during each call. A match
// grants no authority and says nothing about actual mounts or file semantics.
package managedinventory

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/leadsandbox/deliverywire"
	"ataniq/internal/pack"
)

const (
	Schema = "ataniq.managed-inventory/2"
	// MaxBytes bounds the canonical payload. MaxRows counts all immutable
	// roots and individual files, including the two helper rows.
	MaxBytes = 512 << 10
	MaxRows  = 256
	maxBinds = 12
)

var ErrInvalid = errors.New("managedinventory: invalid or mismatched projection")

// Launch preserves the complete binding and original requested bytes, including
// fields ignored by a policy matcher. Version is the exact terminal build.
// Env is present and strictly sorted by name.
type Launch struct {
	Binding                             wire.LaunchBinding
	Pack                                pack.Name
	Builtin, DeclarationDigest, Version string
	RequestedProfile                    []byte
	Argv                                []string
	Env                                 []wire.LaunchEnv
}

// Mapping identifies one immutable row. Source is a clean locator, empty
// only for the standalone trust entry and helper executable. A child of a
// config folder has the same relative path under Source and Dest. HookSettings
// marks each mandatory hook document independently of its document role.
type Mapping struct {
	Source, Dest, Kind, Role string
	BindRole                 pack.BindRole
	ReadOnly, HookSettings   bool
}

// Source holds exact rendered bytes. Supply a non-nil empty slice for
// directory roots and empty tree overlays. Include every regular child of
// every config folder. Parent directories below those roots are implicit.
type Source struct {
	Mapping
	Data []byte
}

// Artifact pins one mapping and the complete file or lp.FolderDigest hash.
type Artifact struct {
	Mapping
	SHA256 string
}

// Trust selects exactly one whole file for Workspace (the inside tree).
// Role "trust-entry" selects a standalone document. Any other role must
// reference a mandatory config file by its exact destination and role.
type Trust struct {
	Workspace, Dest, Role string
}

// Approval is independent of the renderer. TrustFile is the entire reviewed
// document for Trust, even for an embedded trust setting. No content parsing
// or second trust file is involved. HelperSHA256 separately pins the binary.
// Artifacts and Stores are strictly ordered by inside path. Supply explicit
// empty collections for absent stores and optional decisions.
type Approval struct {
	Launch       Launch
	Binds        lp.DeliveryBinds
	Artifacts    []Artifact
	Stores       []string
	Trust        Trust
	TrustFile    []byte
	HelperSHA256 string
}

// Rendered supplies the actual launch inputs and all observations in the
// same order as Approval. Stores are mutable destinations only.
type Rendered struct {
	Launch  Launch
	Sources []Source
	Stores  []string
	Trust   Trust
}

// Result owns all its collections. Identity.SpecDigest covers Payload
// exactly. PinsSHA256 is deliverywire.PinsDigest(Identity, Binds, Evidence).
type Result struct {
	Payload    []byte
	Identity   lp.DeliveryIdentity
	Binds      lp.DeliveryBinds
	Evidence   lp.DeliveryEvidence
	PinsSHA256 string
}

// The canonical encoding is json.Marshal of this document. The trust
// selector references one artifact digest, never a duplicated document.
// Layout callbacks and mutable store contents have no representation.
type document struct {
	Schema       string
	Launch       Launch
	Config, Tree string
	CoreRows     []string
	Declared     []pack.Bind
	Optional     map[string]bool
	Artifacts    []Artifact
	Stores       []string
	Trust        Trust
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Project measures the renderer's exact sources and compares them with the
// independently supplied pins before returning any bytes.
func Project(a Approval, r Rendered) (Result, error) {
	result, err := a.canonical()
	if err != nil || len(r.Sources) != len(a.Artifacts) || r.Trust != a.Trust ||
		!r.Launch.matches(a.Launch) || !slices.Equal(a.Stores, r.Stores) || r.Stores == nil {
		return Result{}, ErrInvalid
	}
	rows := make([]lp.Measurement, len(r.Sources))
	total := 0
	for i, s := range r.Sources {
		if s.Mapping != a.Artifacts[i].Mapping || s.Data == nil || len(s.Data) > delivery.MaxFileBytes ||
			(s.Kind == "folder" && len(s.Data) != 0) || (s.Dest == a.Trust.Dest && !bytes.Equal(s.Data, a.TrustFile)) {
			return Result{}, ErrInvalid
		}
		total += len(s.Data)
		if total > delivery.MaxTotalBytes {
			return Result{}, ErrInvalid
		}
		rows[i] = s.measurement(digest(s.Data))
	}
	for i, row := range rows {
		if row.Kind == "folder" && row.BindRole == pack.ConfigOverlay {
			rows[i].SHA256 = lp.FolderDigest(row.Dest, rows)
		}
	}
	return result.check(lp.DeliveryEvidence{Identity: result.Identity, Rows: rows}, r.Stores)
}

// Verify is the holder-side comparison. Supply an independently pinned
// identity and fresh measurements. Reconstruct the only accepted bytes
// solely from approval, so even a rehashed alternate encoding fails.
func Verify(a Approval, id lp.DeliveryIdentity, payload []byte, measured lp.DeliveryEvidence, stores []string) (Result, error) {
	if len(payload) > MaxBytes || digest(payload) != id.SpecDigest || len(measured.Rows) > MaxRows {
		return Result{}, ErrInvalid
	}
	result, err := a.canonical()
	if err != nil || result.Identity != id || !bytes.Equal(result.Payload, payload) ||
		stores == nil || !slices.Equal(a.Stores, stores) {
		return Result{}, ErrInvalid
	}
	for _, row := range measured.Rows {
		if len(row.Dest) > delivery.MaxPathBytes {
			return Result{}, ErrInvalid
		}
	}
	return result.check(measured, stores)
}

func (m Mapping) measurement(sum string) lp.Measurement {
	return lp.Measurement{Dest: m.Dest, Kind: m.Kind, Role: m.Role, BindRole: m.BindRole, ReadOnly: m.ReadOnly, SHA256: sum}
}

// canonical constructs the expected bytes only. Neither caller may release
// them until check has verified declaration coverage and measured evidence.
func (a Approval) canonical() (Result, error) {
	b, l := a.Binds, a.Launch
	if len(a.Artifacts) > MaxRows || a.Stores == nil || len(a.Stores) > maxBinds || !l.valid() ||
		len(b.Declared) > maxBinds || len(b.Optional) > maxBinds || b.Optional == nil ||
		len(b.Layout.CoreRows) == 0 || len(b.Layout.CoreRows) > delivery.MaxCoreRows ||
		len(a.TrustFile) == 0 || len(a.TrustFile) > delivery.MaxFileBytes || !bounded(b) ||
		!a.Trust.valid() || a.Trust.Workspace != b.Layout.Tree {
		return Result{}, ErrInvalid
	}
	for i, dest := range a.Stores {
		if !locator(dest) || (i > 0 && a.Stores[i-1] >= dest) {
			return Result{}, ErrInvalid
		}
	}
	rows, ok := a.inventory()
	if !ok {
		return Result{}, ErrInvalid
	}
	id := lp.DeliveryIdentity{
		Pack: l.Pack, Builtin: l.Builtin, DeclarationDigest: l.DeclarationDigest, Version: l.Version, Transport: pack.Terminal,
		ProfileDigest: digest(l.RequestedProfile), Epoch: l.Binding.Epoch, RegistryID: l.Binding.Role, IntentID: l.Binding.Intent,
		Config: b.Layout.Config, Tree: b.Layout.Tree,
	}
	payload, err := json.Marshal(document{
		Schema: Schema, Launch: l, Config: id.Config, Tree: id.Tree, CoreRows: b.Layout.CoreRows,
		Declared: b.Declared, Optional: b.Optional, Artifacts: a.Artifacts, Stores: a.Stores, Trust: a.Trust,
	})
	if err != nil || len(payload) > MaxBytes {
		return Result{}, ErrInvalid
	}
	id.SpecDigest = digest(payload)
	expected := lp.DeliveryEvidence{Identity: id, Rows: rows}
	b.Layout.CheckExtraEnv = nil
	b.Layout.CoreRows = slices.Clone(b.Layout.CoreRows)
	b.Declared = slices.Clone(b.Declared)
	b.Optional = maps.Clone(b.Optional)
	return Result{Payload: payload, Identity: id, Binds: b, Evidence: expected}, nil
}

func (r Result) check(measured lp.DeliveryEvidence, stores []string) (Result, error) {
	if lp.VerifyBindDelivery(r.Identity, r.Binds, r.Evidence, measured, stores) != nil {
		return Result{}, ErrInvalid
	}
	pins, err := deliverywire.PinsDigest(r.Identity, r.Binds, r.Evidence)
	if err != nil {
		return Result{}, ErrInvalid
	}
	r.PinsSHA256 = pins
	return r, nil
}
