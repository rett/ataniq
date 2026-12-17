package launchpolicy

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"ataniq/internal/pack"
)

// DeliveryIdentity identifies one terminal launch. Builtin is the full
// pack@release+revision, distinct from Version, the exact terminal build.
// DeclarationDigest covers the original pack files, ProfileDigest the
// requested profile bytes and SpecDigest the entire encoded launch spec.
type DeliveryIdentity struct {
	Pack              pack.Name
	Builtin           string
	DeclarationDigest string
	Version           string
	Transport         pack.Transport
	ProfileDigest     string
	SpecDigest        string
	Epoch             uint64
	RegistryID        string
	IntentID          string

	// Inside mount roots from the launch profile, independent of the rows.
	Config, Tree string
}

// DeliveryEvidence carries the identity recorded with an inventory. Include
// all overlays and shadowing rows without collapsing repeated destinations.
// Mutable session stores are outside the inventory.
type DeliveryEvidence struct {
	Identity DeliveryIdentity
	Rows     []Measurement
}

// Measurement describes one effective inside destination. BindRole names
// the declared bind covering it, if any. Role distinguishes documents
// within one bind role and identifies the two helper files.
//
// SHA256 is lower-case hex over the complete file or, for a folder, the
// sorted lines "relative-path file-sha256\n" for its regular files. Only
// implied parent directories are allowed. An empty folder hashes zero bytes.
type Measurement struct {
	Dest, Kind string
	ReadOnly   bool
	BindRole   pack.BindRole
	Role       string
	SHA256     string
}

const helperDir = "/ataniq/hook"

var emptySHA256 = fmt.Sprintf("%x", sha256.Sum256(nil))

func deliveryDigest(s string) bool {
	return shaPattern.MatchString(s) && s != strings.Repeat("0", 64)
}

// FolderDigest covers the complete set of regular files below a folder.
// Callers building expectations supply the rendered document rows.
func FolderDigest(folder string, rows []Measurement) string {
	var entries []string
	for _, row := range rows {
		if rel, ok := strings.CutPrefix(row.Dest, folder+"/"); ok && row.Kind == "file" {
			entries = append(entries, rel+" "+row.SHA256+"\n")
		}
	}
	slices.Sort(entries)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(entries, ""))))
}

func (id DeliveryIdentity) valid() bool {
	if !id.validLayoutRoots() {
		return false
	}
	name, build, _ := strings.Cut(id.Builtin, "@")
	sep := strings.LastIndexByte(build, '+')
	if name != string(id.Pack) || len(id.Builtin) > 256 || sep < 0 {
		return false
	}
	if _, err := pack.BuiltinIdentity(id.Pack, build[:sep], build[sep+1:]); err != nil {
		return false
	}
	for _, sum := range []string{id.DeclarationDigest, id.ProfileDigest, id.SpecDigest} {
		if !deliveryDigest(sum) || sum == emptySHA256 {
			return false
		}
	}
	for _, value := range []string{id.RegistryID, id.IntentID} {
		if len(value) > 256 || strings.TrimSpace(value) == "" || !utf8.ValidString(value) ||
			strings.ContainsFunc(value, func(r rune) bool { return !unicode.IsPrint(r) }) {
			return false
		}
	}
	return id.Transport == pack.Terminal && versionPattern.MatchString(id.Version) && id.Epoch != 0
}

func deliveryOverlap(a, b string) bool {
	return a == b || a == "/" || b == "/" ||
		strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

func (id DeliveryIdentity) validLayoutRoots() bool {
	for _, root := range []string{id.Config, id.Tree} {
		if !utf8.ValidString(root) || deliveryOverlap(root, helperDir) {
			return false
		}
	}
	return true
}

// VerifyDelivery checks both inventories against an independent launch
// record. The caller supplies the complete expected set from trusted inputs
// and pins the helper separately. The rows alone cannot authenticate the
// declaration bytes or reveal omitted binds. A match grants no launch authority.
func VerifyDelivery(launch DeliveryIdentity, expected, observed DeliveryEvidence) error {
	if !launch.valid() || expected.Identity != launch || observed.Identity != launch {
		return errors.New("missing or mismatched delivery identity")
	}
	binds, err := launch.measuredBinds(expected.Rows, observed.Rows)
	if err != nil {
		return err
	}
	return launch.validateBinds(binds, nil)
}

// DeliveryBinds describes the independently pinned selection for one exact
// build. Declared includes every bind, even absent optional ones. Optional
// maps each optional bind's absolute inside destination (including the tree
// root for tree overlays) to its explicit selection. Supply the consumer's
// layout including occupied profile paths. Config, Tree and the helper
// directory are always reserved. Only the trust entry may also sit under
// non-root ancestors of its designated mount. CheckExtraEnv is never called.
type DeliveryBinds struct {
	Layout   pack.BindLayout
	Declared []pack.Bind
	Optional map[string]bool
}

// VerifyBindDelivery adds exact declaration coverage to VerifyDelivery.
// Supply the complete pinned and measured immutable inventories, including
// each folder root and every regular file below it. Stores are independently
// observed mutable folder destinations, never documents or wire policy files.
// The caller authenticates the declaration, selected build, optional choices
// and manifest. This checks no host state and grants no launch authority.
func VerifyBindDelivery(launch DeliveryIdentity, binds DeliveryBinds, expected, observed DeliveryEvidence, stores []string) error {
	if !launch.valid() || expected.Identity != launch || observed.Identity != launch ||
		binds.Layout.Config != launch.Config || binds.Layout.Tree != launch.Tree {
		return errors.New("missing or mismatched delivery identity")
	}
	return binds.compare(launch, expected.Rows, observed.Rows, stores)
}

// CompareArtifacts checks a preview before a wire spec exists. Only Pack,
// Version and Transport of s identify the selected build here. The caller
// must pin the corresponding declaration and rows. For a launch record use
// VerifyBindDelivery to check both inventories against its identity too.
func (binds DeliveryBinds) CompareArtifacts(s Snapshot, expected, observed []Measurement, stores []string) error {
	id := DeliveryIdentity{
		Pack: s.Pack, Version: s.Version, Transport: s.Transport,
		Config: binds.Layout.Config, Tree: binds.Layout.Tree,
	}
	if s.Transport != pack.Terminal || !versionPattern.MatchString(s.Version) || !id.validLayoutRoots() {
		return errors.New("invalid delivery preview")
	}
	return binds.compare(id, expected, observed, stores)
}

func (binds DeliveryBinds) compare(launch DeliveryIdentity, expected, observed []Measurement, stores []string) error {
	measured, err := launch.measuredBinds(expected, observed)
	if err != nil {
		return err
	}
	// Declaration validation compares binds with core rows, never core
	// rows with each other. Check the undeclared files first. measuredBinds
	// already required their direct parents to be Config or helperDir.
	core := slices.Clone(binds.Layout.CoreRows)
	for _, row := range expected {
		if row.BindRole != "" {
			continue
		}
		parent := path.Dir(row.Dest)
		for _, reserved := range binds.Layout.CoreRows {
			// Like config overlays, the trust entry may live in a Config
			// mount nested under the home. Helpers have no such exception.
			if reserved == parent || (row.Role == "trust-entry" &&
				reserved != "/" && strings.HasPrefix(parent, reserved+"/")) {
				continue
			}
			if deliveryOverlap(row.Dest, reserved) {
				return fmt.Errorf("delivery %s overlaps core row %q", row.Role, reserved)
			}
		}
		// helperDir is always reserved. Add the trust file to protect
		// it from stores and even unselected optional binds.
		if row.Role == "trust-entry" {
			core = append(core, row.Dest)
		}
	}
	if err := launch.validateBinds(binds.Declared, core); err != nil {
		return err
	}

	// After layout validation each destination identifies at most one bind.
	// Match the whole row, retaining the declaration's tree-relative spelling.
	selected := make(map[pack.Bind]bool)
	choices := 0
	for _, b := range binds.Declared {
		if !utf8.ValidString(b.Inside) {
			return errors.New("invalid delivery bind destination")
		}
		if b.Optional {
			dest := b.Inside
			if b.Role == pack.TreeOverlay {
				dest = launch.Tree + "/" + dest
			}
			present, ok := binds.Optional[dest]
			if !ok {
				return fmt.Errorf("missing optional bind decision at %s", dest)
			}
			choices++
			if !present {
				continue
			}
			b.Optional = false
		}
		selected[b] = true
	}
	if choices != len(binds.Optional) {
		return errors.New("unexpected optional bind decision")
	}
	for _, b := range measured {
		if !selected[b] {
			return fmt.Errorf("unexpected delivery bind at %s", b.Inside)
		}
		delete(selected, b)
	}
	for _, dest := range stores {
		b := pack.Bind{Role: pack.SessionStore, Kind: "folder", Inside: dest}
		if !selected[b] {
			return errors.New("unexpected or duplicate session store")
		}
		delete(selected, b)
	}
	if len(selected) != 0 {
		return errors.New("missing selected delivery bind")
	}
	return nil
}

func (launch DeliveryIdentity) measuredBinds(expected, observed []Measurement) ([]pack.Bind, error) {
	roots, err := compareArtifacts(expected, observed)
	if err != nil {
		return nil, err
	}
	var binds []pack.Bind
	var policy bool
	for _, row := range roots {
		inside := row.Dest
		switch row.BindRole {
		case "":
			if row.Role == "trust-entry" && path.Dir(inside) != launch.Config {
				return nil, errors.New("delivery trust entry outside config root")
			}
			continue
		case pack.ProviderPolicy:
			policy = true
		case pack.TreeOverlay:
			// Pack declarations use tree-relative names, never absolute paths.
			var ok bool
			if inside, ok = strings.CutPrefix(inside, launch.Tree+"/"); !ok {
				return nil, errors.New("delivery overlay outside tree")
			}
		}
		binds = append(binds, pack.Bind{Role: row.BindRole, Kind: row.Kind, Inside: inside})
	}
	if !policy {
		return nil, errors.New("missing delivery policy")
	}
	return binds, nil
}

func (id DeliveryIdentity) validateBinds(binds []pack.Bind, core []string) error {
	layout := pack.BindLayout{
		Config: id.Config, Tree: id.Tree,
		CoreRows: append([]string{id.Config, id.Tree, helperDir}, core...),
	}
	// The pack exposes its bind rules through Declaration.Validate. Wrap
	// these binds in a minimal manifest solely for that structural check.
	d := pack.Declaration{
		Manifest: pack.Manifest{
			Name: id.Pack, Class: "runtime", Vendor: "delivery", Display: string(id.Pack),
			NoWordsReason: "bind validation only",
			Builds:        []pack.Build{{Version: id.Version, Transports: []pack.Transport{id.Transport}, Source: "delivery"}},
		},
		Sandbox: map[string]pack.Sandbox{id.Version: {Binds: binds}},
	}
	return d.Validate(layout)
}

// CompareArtifacts compares candidate rows only. The canary renderer has
// a preview before there is a launch record. Managed qualification must use
// VerifyDelivery to bind both sets to the launch.
func CompareArtifacts(expected, observed []Measurement) error {
	_, err := compareArtifacts(expected, observed)
	return err
}

// Return the top-level artifacts for bind validation. Files inside a
// config folder contribute to its digest but do not claim separate binds.
func compareArtifacts(expected, observed []Measurement) ([]Measurement, error) {
	rows := make(map[string]Measurement, len(expected))
	roles := make(map[string]bool)
	for _, row := range expected {
		if !row.valid() {
			return nil, errors.New("invalid delivery artifact")
		}
		if _, found := rows[row.Dest]; found {
			return nil, errors.New("duplicate delivery destination")
		}
		if row.Role != "" {
			if roles[row.Role] {
				return nil, errors.New("duplicate delivery document role")
			}
			roles[row.Role] = true
		}
		rows[row.Dest] = row
	}
	if !roles["helper-table"] || !roles["helper-binary"] {
		return nil, errors.New("missing delivery helper")
	}
	var roots []Measurement
	for _, want := range expected {
		covered := false
		for p := path.Dir(want.Dest); p != "/"; p = path.Dir(p) {
			parent, ok := rows[p]
			if !ok {
				continue
			}
			if parent.Kind != "folder" || parent.BindRole != pack.ConfigOverlay ||
				want.Kind != "file" || want.BindRole != pack.ConfigOverlay {
				return nil, errors.New("overlapping delivery artifacts")
			}
			covered = true
		}
		if !covered {
			roots = append(roots, want)
		}
		if want.Kind == "folder" && want.SHA256 != FolderDigest(want.Dest, expected) {
			return nil, errors.New("invalid delivery folder digest")
		}
	}
	for _, got := range observed {
		want, ok := rows[got.Dest]
		if !ok {
			return nil, errors.New("unexpected or duplicate delivery destination")
		}
		if got != want {
			return nil, fmt.Errorf("mismatched delivery at %s", want.Dest)
		}
		delete(rows, got.Dest)
	}
	if len(rows) != 0 {
		return nil, errors.New("missing delivery destination")
	}
	return roots, nil
}

func (m Measurement) valid() bool {
	if !m.ReadOnly || !deliveryDigest(m.SHA256) || m.Dest == "/" || !path.IsAbs(m.Dest) ||
		path.Clean(m.Dest) != m.Dest || !utf8.ValidString(m.Dest) || strings.ContainsFunc(m.Dest, unicode.IsControl) {
		return false
	}
	if m.Kind != "file" && m.Kind != "folder" {
		return false
	}
	if m.BindRole == pack.TreeOverlay {
		return m.Role == "" && m.SHA256 == emptySHA256
	}
	if m.Kind == "folder" {
		return m.BindRole == pack.ConfigOverlay && m.Role == ""
	}
	if m.SHA256 == emptySHA256 {
		return false
	}
	switch m.Role {
	case "helper-table":
		return m.BindRole == "" && m.Dest == helperDir+"/table.json"
	case "helper-binary":
		return m.BindRole == "" && m.Dest == helperDir+"/ataniq-hook"
	case "trust-entry":
		return m.BindRole == ""
	default:
		return (m.BindRole == pack.ProviderPolicy || m.BindRole == pack.ConfigOverlay) &&
			strings.TrimSpace(m.Role) != "" && utf8.ValidString(m.Role) && !strings.ContainsFunc(m.Role, unicode.IsControl)
	}
}
