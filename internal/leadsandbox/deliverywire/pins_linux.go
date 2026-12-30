package deliverywire

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/pack"
)

// Context is provisioned independently of both messages. All values are
// lowercase SHA-256. BindingSHA256 covers json.Marshal of the entire validated
// launch binding (role, home, binding ID, holder authority/store/incarnation,
// epoch and intent). WrapperSHA256 covers the approved wrapper and
// ManifestSHA256 the exact static commitment it pins. SandboxProfileSHA256
// is the probe profile, distinct from the requested profile in the identity.
// SpecSHA256 covers the exact encoded launch spec. HelperSHA256 is the
// independently approved executable. Obtain PinsSHA256 with PinsDigest
// from the approved delivery inputs for this same binding.
type Context struct {
	BindingSHA256, WrapperSHA256, ManifestSHA256               string
	SandboxProfileSHA256, SpecSHA256, HelperSHA256, PinsSHA256 string
}

func digest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func (c Context) valid() bool {
	empty := digest(nil)
	for _, s := range [...]string{c.BindingSHA256, c.WrapperSHA256, c.ManifestSHA256,
		c.SandboxProfileSHA256, c.SpecSHA256, c.HelperSHA256, c.PinsSHA256} {
		var sum [32]byte
		if len(s) != 64 || s == empty || strings.ToLower(s) != s {
			return false
		}
		if _, err := hex.Decode(sum[:], []byte(s)); err != nil || sum == [32]byte{} {
			return false
		}
	}
	return true
}

func (c Context) canonical() []byte {
	raw, _ := json.Marshal(c) // strings only
	return raw
}

func (c Context) hash() [32]byte {
	return sha256.Sum256(c.canonical())
}

// The v1 projection has one copy of the common identity and layout roots.
// Explicit struct conversions require a review if the policy types change.
// All collections are present, even empty. JSON sorts the optional map keys.
// Order in the other collections is part of the pin.
type pins struct {
	Identity identity
	CoreRows []string
	Declared []bind
	Optional map[string]bool
	Rows     []row
}

type identity struct {
	Pack                                pack.Name
	Builtin, DeclarationDigest, Version string
	Transport                           pack.Transport
	ProfileDigest, SpecDigest           string
	Epoch                               uint64
	RegistryID, IntentID, Config, Tree  string
}

type bind struct {
	Role         pack.BindRole
	Kind, Inside string
	Optional     bool
}

type row struct {
	Dest, Kind   string
	ReadOnly     bool
	BindRole     pack.BindRole
	Role, SHA256 string
}

func (p pins) inputs() (lp.DeliveryIdentity, lp.DeliveryBinds, lp.DeliveryEvidence) {
	id := lp.DeliveryIdentity(p.Identity)
	b := lp.DeliveryBinds{
		Layout:   pack.BindLayout{Config: id.Config, Tree: id.Tree, CoreRows: p.CoreRows},
		Optional: p.Optional,
	}
	for _, d := range p.Declared {
		b.Declared = append(b.Declared, pack.Bind(d))
	}
	e := lp.DeliveryEvidence{Identity: id}
	for _, r := range p.Rows {
		e.Rows = append(e.Rows, lp.Measurement(r))
	}
	return id, b, e
}

// PinsDigest commits to the secret-free inputs of delivery.Verify. Keep
// inputs stable during the call. The canonical projection is limited to
// 512 KiB. No caller data is retained. The layout's
// environment callback is outside measurement and is never invoked or sent.
func PinsDigest(id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) (string, error) {
	raw, _, err := encodePins(id, b, e)
	if err != nil {
		return "", err
	}
	return digest(raw), nil
}

type inventory struct {
	files, folders, stores int
	nonempty               int64
	helper                 string
}

func (i inventory) plausible(v delivery.Evidence) bool {
	return v.Files == i.files && v.Folders == i.folders && v.Stores == i.stores &&
		v.Bytes >= i.nonempty && v.Bytes <= i.nonempty*delivery.MaxFileBytes &&
		v.Bytes <= delivery.MaxTotalBytes
}

func validPath(p string) bool {
	return len(p) <= delivery.MaxPathBytes && utf8.ValidString(p) && path.IsAbs(p) &&
		path.Clean(p) == p && strings.Count(p, "/") <= delivery.MaxDepth
}

const maxBinds = 12

// Bound sizes before policy validation, copying or JSON expansion. Keep
// the same path, component and inventory limits as delivery.Verify.
func encodePins(id lp.DeliveryIdentity, b lp.DeliveryBinds, e lp.DeliveryEvidence) ([]byte, inventory, error) {
	var zero inventory
	if len(b.Declared) > maxBinds || len(b.Optional) > maxBinds ||
		len(b.Layout.CoreRows) > delivery.MaxCoreRows || len(e.Rows) > delivery.MaxEntries ||
		id.Transport != pack.Terminal || len(id.Pack) > 256 || len(id.Builtin) > 256 ||
		len(id.Version) > 256 || len(id.RegistryID) > 256 || len(id.IntentID) > 256 ||
		len(id.DeclarationDigest) != 64 || len(id.ProfileDigest) != 64 || len(id.SpecDigest) != 64 ||
		!validPath(id.Config) || !validPath(id.Tree) || b.Layout.Config != id.Config ||
		b.Layout.Tree != id.Tree || e.Identity != id {
		return nil, zero, ErrRefused
	}
	p := pins{Identity: identity(id), CoreRows: []string{}, Optional: make(map[string]bool)}
	core := make(map[string]bool)
	size := 0
	for _, s := range b.Layout.CoreRows {
		if !validPath(s) || core[s] {
			return nil, zero, ErrRefused
		}
		size += len(s)
		core[s] = true
		p.CoreRows = append(p.CoreRows, s)
	}
	for dest, selected := range b.Optional {
		if !validPath(dest) {
			return nil, zero, ErrRefused
		}
		p.Optional[dest] = selected
	}
	var stores []string
	for _, d := range b.Declared {
		if len(d.Inside) > delivery.MaxPathBytes || len(d.Role) > delivery.MaxRoleBytes || len(d.Kind) > 6 {
			return nil, zero, ErrRefused
		}
		dest := d.Inside
		if d.Role == pack.TreeOverlay {
			dest = id.Tree + "/" + dest
		}
		if !validPath(dest) {
			return nil, zero, ErrRefused
		}
		if d.Role == pack.SessionStore && (!d.Optional || b.Optional[dest]) {
			stores = append(stores, dest)
		}
		p.Declared = append(p.Declared, bind(d))
	}
	i := inventory{stores: len(stores)}
	empty := digest(nil)
	for _, r := range e.Rows {
		if !validPath(r.Dest) || len(r.Role) > delivery.MaxRoleBytes || len(r.BindRole) > delivery.MaxRoleBytes ||
			len(r.Kind) > 6 || len(r.SHA256) != 64 {
			return nil, zero, ErrRefused
		}
		size += len(r.Dest) + len(r.Role) + len(r.BindRole) + len(r.SHA256)
		if r.Role == "helper-binary" {
			i.helper = r.SHA256
		}
		if r.Kind == "folder" {
			i.folders++
		} else {
			i.files++
			if r.SHA256 != empty {
				i.nonempty++
			}
		}
		p.Rows = append(p.Rows, row(r))
	}
	if size > maxPinsBytes || len(e.Rows)+len(stores) > delivery.MaxEntries ||
		lp.VerifyBindDelivery(id, b, e, e, stores) != nil {
		return nil, zero, ErrRefused
	}
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > maxPinsBytes {
		return nil, zero, ErrRefused
	}
	return raw, i, nil
}

func measurePins(c Context, raw []byte, verify measure) (delivery.Evidence, error) {
	var p pins
	// Even an authenticated sender cannot select the input to the JSON
	// decoder independently of the trusted pin.
	if digest(raw) != c.PinsSHA256 || json.Unmarshal(raw, &p) != nil ||
		len(p.Rows) > delivery.MaxEntries || len(p.Declared) > maxBinds {
		return delivery.Evidence{}, ErrRefused
	}
	id, b, e := p.inputs()
	canonical, i, err := encodePins(id, b, e)
	if err != nil || !bytes.Equal(raw, canonical) || i.helper != c.HelperSHA256 || id.SpecDigest != c.SpecSHA256 {
		return delivery.Evidence{}, ErrRefused
	}
	got, err := verify(id, b, e)
	if err != nil || !i.plausible(got) {
		return delivery.Evidence{}, ErrRefused
	}
	return got, nil
}
