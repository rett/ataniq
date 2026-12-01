package release

import (
	"regexp"

	"ataniq/internal/authorityhost/switcher"
)

// Limits on what a release holds, the switch's own (see the README, "Limits");
// the path rules (names, length and depth) are the switch's too, in
// switcher.ValidPath and switcher.MaxDepth.
const (
	// MaxEntries bounds the folders and files of a release.
	MaxEntries = 20000
	// MaxFileBytes bounds one file.
	MaxFileBytes = 512 << 20
	// MaxTotalBytes bounds the bytes of all files.
	MaxTotalBytes = 2 << 30
	// maxSmallFile bounds the files read whole: the sums, the manifest, the
	// lists and the units.
	maxSmallFile = 4 << 20
)

// shown is p fit to print: itself when it is a valid path, a fixed phrase
// otherwise, so no planted name reaches a line.
func shown(p string) string {
	if switcher.ValidPath(p) {
		return p
	}
	return "(name not shown)"
}

// valuePattern is what the builder accepts in the MANIFEST's built_on and
// go_version: letters, digits and ._:+-, 1 to 128 bytes. The switch accepts
// any non-empty text; this is stricter so that a value can never hold a line
// break, a comment mark or padding.
var valuePattern = regexp.MustCompile(`^[A-Za-z0-9._:+-]{1,128}$`)

// commitPattern is the full commit as MANIFEST names it, the switch's own
// limits: lowercase hex, 7 to 64 digits.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
