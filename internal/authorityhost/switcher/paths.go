package switcher

import (
	"regexp"
	"strings"
)

// The rules of a path inside a release, one for both sides: the release
// builder (ah-release) refuses a source it cannot ship under them, and the
// switch's own readers of a release use them too.
const (
	// MaxDepth bounds the folders below the top of a release: a folder's
	// path has at most MaxDepth names, and a file's one more.
	MaxDepth = 16
	// MaxPath bounds a path inside a release, in bytes: the USTAR limit
	// (a header names a path in a 155-byte prefix and a 100-byte name).
	MaxPath = 255
	// MaxName bounds one name of a path.
	MaxName = 128
)

// namePattern is the bytes of a name inside a release: letters, digits and
// ._@+-, which covers unit names (foo@.service) and every file this tree
// ships. A newline, a space, a quote, a backslash or a control byte is never
// in one, so a name can be printed and listed in SHA256SUMS as it is.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,128}$`)

// ValidName reports whether name is one element of a path inside a
// release: 1 to MaxName bytes of letters, digits and ._@+-, and neither
// "." nor "..".
func ValidName(name string) bool {
	return name != "." && name != ".." && namePattern.MatchString(name)
}

// ValidPath reports whether p is a clean relative path of valid names, of
// 1 to MaxPath bytes.
func ValidPath(p string) bool {
	if p == "" || len(p) > MaxPath {
		return false
	}
	for _, el := range strings.Split(p, "/") {
		if !ValidName(el) {
			return false
		}
	}
	return true
}
