//go:build ataniq_canary

package hookrender

import (
	"errors"
	"fmt"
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

// Measurement describes one effective inside destination. BindRole names the
// declared bind covering it, if any. Role distinguishes rendered documents
// even within one bind role, and identifies the two helper files.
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

	// Consume exactly one observation per expected destination. Equality
	// includes kind and effective read-only status, even under writable roots.
	rows := make(map[string]Measurement)
	for _, row := range measured.Rows {
		if _, found := rows[row.Dest]; found {
			return errors.New("duplicate delivery destination")
		}
		rows[row.Dest] = row
	}
	check := func(dest, kind string, bind pack.BindRole, role, sum string) error {
		want := Measurement{Dest: dest, Kind: kind, ReadOnly: true, BindRole: bind, Role: role, SHA256: sum}
		if rows[dest] != want {
			return fmt.Errorf("missing or mismatched delivery at %s", dest)
		}
		delete(rows, dest)
		return nil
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
		if err := check(doc.Dest, "file", role, doc.Role, hash(doc.Content)); err != nil {
			return err
		}
	}
	for _, b := range build.Binds {
		if b.Role != pack.ConfigOverlay || b.Kind != "folder" {
			continue
		}
		if err := check(b.Inside, b.Kind, b.Role, "", folderHash(b.Inside, files.Documents)); err != nil {
			return err
		}
	}
	for _, b := range files.TreeOverlays {
		if err := check(path.Join(src.Layout.Tree, b.Inside), b.Kind, b.Role, "", hash("")); err != nil {
			return err
		}
	}
	if err := check("/ataniq/hook/table.json", "file", "", "helper-table", hash(files.HelperTable)); err != nil {
		return err
	}
	if err := check("/ataniq/hook/ataniq-hook", "file", "", "helper-binary", helperSHA256); err != nil {
		return err
	}
	if len(rows) != 0 {
		return errors.New("unexpected delivery destination")
	}
	return nil
}

func folderHash(folder string, docs []Document) string {
	var entries []string
	for _, doc := range docs {
		if rel, ok := strings.CutPrefix(doc.Dest, folder+"/"); ok {
			entries = append(entries, rel+" "+hash(doc.Content)+"\n")
		}
	}
	slices.Sort(entries)
	return hash(strings.Join(entries, ""))
}
