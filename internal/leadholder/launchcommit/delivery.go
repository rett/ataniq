package launchcommit

import (
	"path"
	"slices"
	"strings"

	lp "ataniq/internal/launchpolicy"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/pack"
)

// Layout pins the occupied inside paths. Other includes all remaining
// profile reservations.
type Layout struct {
	Config, Tree, Skills, Instructions string
	Other                              []string
}

func (l Layout) bindLayout() (pack.BindLayout, error) {
	if l.Other == nil || l.Skills == l.Instructions || path.Dir(l.Skills) != l.Config || path.Dir(l.Instructions) != l.Config {
		return pack.BindLayout{}, ErrInvalid
	}
	return pack.BindLayout{
		Config: l.Config, Tree: l.Tree,
		CoreRows: append([]string{l.Config, l.Tree, "/ataniq/hook", l.Skills, l.Instructions}, l.Other...),
	}, nil
}

// Artifact pins one immutable row and its wire locator. Trust bytes travel
// inline and the helper executable has no wire member, so both omit a locator
// (empty Source). HookSettings marks mandatory hook configuration files.
type Artifact struct {
	lp.Measurement
	Source       string
	HookSettings bool
}

// Compare the wire projection with the full inventory. Preserve multiplicity
// and require the order of each wire list to agree with the artifact order.
// Only individual policy/config files and empty tree overlays are supported.
func (c Commitment) delivery(s wire.LaunchSpec, digest string, binds lp.DeliveryBinds, helper string) (lp.DeliveryEvidence, error) {
	var none lp.DeliveryEvidence
	if len(c.Artifacts) > 15 || c.Optional == nil || c.Stores == nil {
		return none, ErrInvalid
	}
	id := lp.DeliveryIdentity{
		Pack: c.Provider, Builtin: s.Pack.Name, DeclarationDigest: s.Pack.DeclarationDigest,
		Version: c.Build, Transport: pack.Terminal, ProfileDigest: s.ProfileDigest, SpecDigest: digest,
		Epoch: s.Epoch, RegistryID: s.RegistryID, IntentID: s.IntentID,
		Config: c.Layout.Config, Tree: c.Layout.Tree,
	}
	want, projected := lp.DeliveryEvidence{Identity: id}, lp.DeliveryEvidence{Identity: id}
	files, overlays := s.PolicyFiles, s.TreeOverlays
	sources := make(map[string]bool)
	var trust, hooks bool
	for _, a := range c.Artifacts {
		row := a.Measurement
		want.Rows = append(want.Rows, row)
		src := a.Source
		if a.Role == "trust-entry" || a.Role == "helper-binary" {
			if src != "" {
				return none, ErrInvalid
			}
		} else {
			if sources[src] || path.Clean(src) != src || src == "." || src == "/" || src == ".." || strings.HasPrefix(src, "../") {
				return none, ErrInvalid
			}
			sources[src] = true
		}
		if a.HookSettings {
			if (a.BindRole != pack.ConfigOverlay && a.BindRole != pack.ProviderPolicy) ||
				!slices.Contains(binds.Declared, pack.Bind{Role: a.BindRole, Kind: "file", Inside: a.Dest}) {
				return none, ErrInvalid
			}
			hooks = true
		}
		switch a.BindRole {
		case pack.ProviderPolicy, pack.ConfigOverlay:
			if len(files) == 0 || files[0].Source != src {
				return none, ErrInvalid
			}
			row.Kind, row.Dest, row.SHA256 = "file", files[0].Inside, files[0].SHA256
			files = files[1:]
		case pack.TreeOverlay:
			// Empty overlays share a hash and have no document role.
			// A set comparison alone could miss swapped source links.
			if len(overlays) == 0 || overlays[0].Source != src || id.Tree+"/"+overlays[0].Rel != a.Dest {
				return none, ErrInvalid
			}
			row.Kind = "file"
			if overlays[0].Dir {
				row.Kind = "folder"
			}
			overlays = overlays[1:]
		case "":
			switch a.Role {
			case "helper-table":
				if src != s.HelperTable {
					return none, ErrInvalid
				}
			case "helper-binary":
				row.SHA256 = helper
			case "trust-entry":
				trust = true
				row.SHA256 = managedprovision.Digest(s.TrustFile)
			default:
				return none, ErrInvalid
			}
		default:
			return none, ErrInvalid
		}
		projected.Rows = append(projected.Rows, row)
	}
	if !trust || !hooks || len(files) != 0 || len(overlays) != 0 ||
		lp.VerifyBindDelivery(id, binds, want, projected, c.Stores) != nil {
		return none, ErrInvalid
	}
	return want, nil
}
