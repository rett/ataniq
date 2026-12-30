//go:build ataniq_canary

package hookrender

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/pack"
)

var helperDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Delivery is an independent observation of a terminal build's candidate
// artifacts. Include every overlay and any shadowing rows, without collapsing
// repeated destinations. Mutable session storage is outside this inventory.
type Delivery struct {
	Pack      pack.Name
	Version   string
	Transport pack.Transport
	Rows      []Measurement
}

type Measurement = lp.Measurement

// VerifyDelivery compares offline evidence with a fresh Preview and a trusted
// helper pin supplied separately from the measurements. It neither measures a
// host nor judges policy. Only Render can return an admitted launch.
func (src Source) VerifyDelivery(s lp.Snapshot, helperSHA256 string, measured Delivery) error {
	if s.Transport != pack.Terminal || measured.Pack != s.Pack || measured.Version != s.Version || measured.Transport != s.Transport {
		return errors.New("delivery differs from requested terminal build")
	}
	if !helperDigest.MatchString(helperSHA256) || helperSHA256 == strings.Repeat("0", 64) || helperSHA256 == hash("") {
		return errors.New("invalid helper pin")
	}
	files, err := src.Preview(s)
	if err != nil {
		return err
	}
	build := src.Declaration.Sandbox[s.Version]
	if s.Agent != "" && !slices.ContainsFunc(build.Launch.Agents, func(a pack.Agent) bool { return a.Name == s.Agent }) {
		return errors.New("unknown agent for delivery")
	}

	var expected []Measurement
	add := func(dest, kind string, bind pack.BindRole, role, sum string) {
		expected = append(expected, Measurement{
			Dest: dest, Kind: kind, ReadOnly: true, BindRole: bind, Role: role, SHA256: sum,
		})
	}

	// Preview requires a template for every declared policy/config file.
	// A selected definition may also be covered by a whole folder overlay.
	for _, doc := range files.Documents {
		var role pack.BindRole
		for _, b := range build.Binds {
			if b.Inside == doc.Dest || (b.Kind == "folder" && strings.HasPrefix(doc.Dest, b.Inside+"/")) {
				role = b.Role
				break
			}
		}
		if role == "" && doc.Role != "trust-entry" {
			return errors.New("rendered document lacks a declared bind")
		}
		add(doc.Dest, "file", role, doc.Role, hash(doc.Content))
	}
	for _, b := range build.Binds {
		if b.Role != pack.ConfigOverlay || b.Kind != "folder" {
			continue
		}
		add(b.Inside, b.Kind, b.Role, "", lp.FolderDigest(b.Inside, expected))
	}
	for _, b := range files.TreeOverlays {
		add(path.Join(src.Layout.Tree, b.Inside), b.Kind, b.Role, "", hash(""))
	}
	add("/ataniq/hook/table.json", "file", "", "helper-table", hash(files.HelperTable))
	add("/ataniq/hook/ataniq-hook", "file", "", "helper-binary", helperSHA256)
	return lp.CompareArtifacts(expected, measured.Rows)
}
