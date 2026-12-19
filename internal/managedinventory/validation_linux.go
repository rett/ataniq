package managedinventory

import (
	"bytes"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/delivery"
	"ataniq/internal/pack"
)

func (l Launch) matches(a Launch) bool {
	return l.valid() && l.Binding == a.Binding && l.Pack == a.Pack && l.Version == a.Version &&
		l.Builtin == a.Builtin && l.DeclarationDigest == a.DeclarationDigest &&
		bytes.Equal(l.RequestedProfile, a.RequestedProfile) && slices.Equal(l.Argv, a.Argv) && slices.Equal(l.Env, a.Env)
}

// Preserve the launch text and collection limits without manufacturing a
// v1 spec (in particular, without a synthetic TrustFile).
func (l Launch) valid() bool {
	if l.Binding.Validate() != nil || len(l.Pack) > 40 || len(l.Version) > 256 ||
		len(l.Builtin) > 256 || len(l.DeclarationDigest) != 64 ||
		len(l.RequestedProfile) == 0 || len(l.RequestedProfile) > wire.MaxControlPayload ||
		len(l.Argv) == 0 || len(l.Argv) > 256 || l.Env == nil || len(l.Env) > 128 {
		return false
	}
	for _, arg := range l.Argv {
		if arg == "" || !text(arg, 4096) {
			return false
		}
	}
	for i, pair := range l.Env {
		if pair.Name == "" || !text(pair.Name, 256) || strings.Contains(pair.Name, "=") ||
			!text(pair.Value, 4096) || (i > 0 && pair.Name <= l.Env[i-1].Name) {
			return false
		}
	}
	return true
}

func text(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	})
}

func locator(s string) bool {
	return s != "" && s != "/" && s != "." && s != ".." && !strings.HasPrefix(s, "../") &&
		text(s, delivery.MaxPathBytes) && !strings.Contains(s, "\\") &&
		strings.Count(s, "/") <= delivery.MaxDepth && path.Clean(s) == s
}

func bounded(b lp.DeliveryBinds) bool {
	if !locator(b.Layout.Config) || !locator(b.Layout.Tree) {
		return false
	}
	for _, dest := range b.Layout.CoreRows {
		if !locator(dest) {
			return false
		}
	}
	for dest := range b.Optional {
		if !locator(dest) {
			return false
		}
	}
	for _, d := range b.Declared {
		if len(d.Kind) > 6 || len(d.Role) > delivery.MaxRoleBytes || !locator(d.Inside) {
			return false
		}
	}
	return true
}

func (m Mapping) bounded() bool {
	return len(m.Kind) <= 6 && len(m.BindRole) <= delivery.MaxRoleBytes &&
		text(m.Role, delivery.MaxRoleBytes) && locator(m.Dest) && path.IsAbs(m.Dest) &&
		(m.Source == "" || locator(m.Source))
}

func (t Trust) valid() bool {
	return locator(t.Workspace) && locator(t.Dest) && t.Role != "" && text(t.Role, delivery.MaxRoleBytes)
}

// Check both directions of folder coverage. A child cannot point outside
// its source folder, and a source below a folder cannot be repurposed at
// another destination. Strict destination order also sorts relative names.
func (a Approval) inventory() ([]lp.Measurement, bool) {
	rows := make([]lp.Measurement, len(a.Artifacts))
	sources := make(map[string]Mapping)
	folders := make(map[string]string)
	trust, hooks := false, false
	for i, f := range a.Artifacts {
		if !f.bounded() || len(f.SHA256) != 64 || (i > 0 && a.Artifacts[i-1].Dest >= f.Dest) {
			return nil, false
		}
		rows[i] = f.measurement(f.SHA256)
		standalone := f.Role == "trust-entry"
		if standalone || f.Role == "helper-binary" {
			if f.Source != "" {
				return nil, false
			}
		} else {
			if _, exists := sources[f.Source]; exists || f.Source == "" {
				return nil, false
			}
			sources[f.Source] = f.Mapping
		}
		if f.Role == "helper-binary" && f.SHA256 != a.HelperSHA256 {
			return nil, false
		}
		if f.Kind == "folder" && f.BindRole == pack.ConfigOverlay {
			folders[f.Dest] = f.Source
		}
		if f.HookSettings {
			if (f.BindRole != pack.ConfigOverlay && f.BindRole != pack.ProviderPolicy) || !a.mandatoryFile(f) {
				return nil, false
			}
			hooks = true
		}
		if standalone || f.Dest == a.Trust.Dest {
			if trust || f.Dest != a.Trust.Dest || f.Role != a.Trust.Role ||
				(!standalone && (f.BindRole != pack.ConfigOverlay || !a.mandatoryFile(f))) ||
				f.SHA256 != digest(a.TrustFile) {
				return nil, false
			}
			trust = true
		}
	}
	// Delivery also counts distinct implied directories within each
	// config folder, even though they have no measurement row.
	parents := make(map[string]bool)
	for _, f := range a.Artifacts {
		for p := path.Dir(f.Dest); p != "/"; p = path.Dir(p) {
			if root, ok := folders[p]; ok {
				if f.Source != root+strings.TrimPrefix(f.Dest, p) {
					return nil, false
				}
				for dir := path.Dir(f.Dest); dir != p; dir = path.Dir(dir) {
					parents[dir] = true
				}
				break
			}
		}
		for p := path.Dir(f.Source); p != "." && p != "/"; p = path.Dir(p) {
			if root, ok := sources[p]; ok && (root.Kind != "folder" || root.BindRole != pack.ConfigOverlay ||
				f.Dest != root.Dest+strings.TrimPrefix(f.Source, p)) {
				return nil, false
			}
		}
	}
	return rows, trust && hooks && len(rows)+len(a.Stores)+len(parents) <= delivery.MaxEntries
}

func (a Approval) mandatoryFile(f Artifact) bool {
	return f.Kind == "file" && slices.Contains(a.Binds.Declared, pack.Bind{Role: f.BindRole, Kind: "file", Inside: f.Dest})
}
