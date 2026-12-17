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
// and pins the helper separately. A match grants no launch authority.
func VerifyDelivery(launch DeliveryIdentity, expected, observed DeliveryEvidence) error {
	if !launch.valid() || expected.Identity != launch || observed.Identity != launch {
		return errors.New("missing or mismatched delivery identity")
	}
	if !slices.ContainsFunc(expected.Rows, func(m Measurement) bool { return m.BindRole == pack.ProviderPolicy }) {
		return errors.New("missing delivery policy")
	}
	return CompareArtifacts(expected.Rows, observed.Rows)
}

// CompareArtifacts compares candidate rows only. The canary renderer has
// a preview before there is a launch record. Managed qualification must use
// VerifyDelivery to bind both sets to the launch.
func CompareArtifacts(expected, observed []Measurement) error {
	rows := make(map[string]Measurement, len(observed))
	for _, row := range observed {
		if _, found := rows[row.Dest]; found {
			return errors.New("duplicate delivery destination")
		}
		rows[row.Dest] = row
	}
	var table, binary bool
	for _, want := range expected {
		if !want.valid() || want.Kind == "folder" && want.SHA256 != FolderDigest(want.Dest, expected) {
			return errors.New("invalid delivery artifact")
		}
		if rows[want.Dest] != want {
			return fmt.Errorf("missing or mismatched delivery at %s", want.Dest)
		}
		delete(rows, want.Dest)
		switch want.Role {
		case "helper-table":
			table = true
		case "helper-binary":
			binary = true
		}
	}
	if !table || !binary {
		return errors.New("missing delivery helper")
	}
	if len(rows) != 0 {
		return errors.New("unexpected delivery destination")
	}
	return nil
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
		return m.BindRole == "" && m.Dest == "/ataniq/hook/table.json"
	case "helper-binary":
		return m.BindRole == "" && m.Dest == "/ataniq/hook/ataniq-hook"
	case "trust-entry":
		return m.BindRole == ""
	default:
		return (m.BindRole == pack.ProviderPolicy || m.BindRole == pack.ConfigOverlay) &&
			strings.TrimSpace(m.Role) != "" && utf8.ValidString(m.Role) && !strings.ContainsFunc(m.Role, unicode.IsControl)
	}
}
