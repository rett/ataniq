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
	// MaxName bounds one name of a path: the name field of a USTAR header,
	// which names every folder and file of the archive.
	MaxName = 100
)

// namePattern is the bytes of a name inside a release: letters, digits and
// ._@+-, which covers unit names (foo@.service) and every file this tree
// ships. A newline, a space, a quote, a backslash or a control byte is never
// in one, so a name can be printed and listed in SHA256SUMS as it is.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,100}$`)

// ValidName reports whether name is one element of a path inside a
// release: 1 to MaxName bytes of letters, digits and ._@+-, and neither
// "." nor "..".
func ValidName(name string) bool {
	return name != "." && name != ".." && namePattern.MatchString(name)
}

// ValidPath reports whether p is a clean relative path of valid names, of
// 1 to MaxPath bytes, that a USTAR header can name: in its name field, or
// split at a slash into its prefix and name fields (see ustarSplit).
func ValidPath(p string) bool {
	if p == "" || len(p) > MaxPath {
		return false
	}
	if _, _, ok := ustarSplit(p); !ok {
		return false
	}
	for _, el := range strings.Split(p, "/") {
		if !ValidName(el) {
			return false
		}
	}
	return true
}

// WithinDepth reports whether the path p of a release, a folder or a file,
// is within the depth limit: a folder of at most MaxDepth names, a file of
// at most one more.
func WithinDepth(p string, folder bool) bool {
	depth := strings.Count(p, "/") + 1
	if folder {
		return depth <= MaxDepth
	}
	return depth <= MaxDepth+1
}
