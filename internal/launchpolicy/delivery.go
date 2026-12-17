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
	for _, root := range []string{id.Config, id.Tree} {
		if !utf8.ValidString(root) || root == helperDir || strings.HasPrefix(root, helperDir+"/") {
			return false
		}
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

// VerifyDelivery checks both inventories against an independent launch
// record. The caller supplies the complete expected set from trusted inputs
// and pins the helper separately. The rows alone cannot authenticate the
// declaration bytes or reveal omitted binds. A match grants no launch authority.
func VerifyDelivery(launch DeliveryIdentity, expected, observed DeliveryEvidence) error {
	if !launch.valid() || expected.Identity != launch || observed.Identity != launch {
		return errors.New("missing or mismatched delivery identity")
	}
	roots, err := compareArtifacts(expected.Rows, observed.Rows)
	if err != nil {
		return err
	}
	return launch.checkBinds(roots)
}

func (id DeliveryIdentity) checkBinds(roots []Measurement) error {
	layout := pack.BindLayout{
		Config: id.Config, Tree: id.Tree,
		CoreRows: []string{id.Config, id.Tree, helperDir},
	}
	var binds []pack.Bind
	var policy bool
	for _, row := range roots {
		inside := row.Dest
		switch row.BindRole {
		case "":
			if row.Role == "trust-entry" && path.Dir(inside) != id.Config {
				return errors.New("delivery trust entry outside config root")
			}
			continue
		case pack.ProviderPolicy:
			policy = true
		case pack.TreeOverlay:
			// Pack declarations use tree-relative names, never absolute paths.
			var ok bool
			if inside, ok = strings.CutPrefix(inside, id.Tree+"/"); !ok {
				return errors.New("delivery overlay outside tree")
			}
		}
		binds = append(binds, pack.Bind{Role: row.BindRole, Kind: row.Kind, Inside: inside})
	}
	if !policy {
		return errors.New("missing delivery policy")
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
