package leadregistry

import "fmt"

// frozenV2Header is the header reader of a build that knows format versions 1
// and 2 only: the build of develop afbd934f, before the managed journal. It
// is a frozen copy and is never edited to follow headerPayload: the body of
// validate is, byte for byte, the body of headerPayload.validate of that
// build. A journal of a newer format version must make it refuse, with the
// words of an unknown version, so that an older daemon never opens a registry
// it cannot read (TestRegistryV3/FrozenV2ReaderRefuses). The constants and
// helpers it names are those the registry still has.
type frozenV2Header struct {
	Format      string `json:"format"`
	Version     int    `json:"version"`
	Authority   string `json:"authority,omitempty"`
	Incarnation string `json:"incarnation,omitempty"`
}

func (h *frozenV2Header) validate() error {
	if h.Format != formatName {
		return fmt.Errorf("not a lead registry (format %q)", h.Format)
	}
	switch h.Version {
	case formatVersion:
		if h.Authority != "" || h.Incarnation != "" {
			return fmt.Errorf("instance fields in a legacy header")
		}
	case boundFormatVersion:
		if !validAuthority(h.Authority) ||
			len(h.Incarnation) != 32 || !isLowerHex([]byte(h.Incarnation)) {
			return fmt.Errorf("invalid instance binding")
		}
	default:
		return fmt.Errorf("unsupported format version %d", h.Version)
	}
	return nil
}
