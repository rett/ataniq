package switcher

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Host paths of the unit environment check.
//
// An [os.Root] never follows an absolute symbolic link, even when it is
// rooted at "/", and systemd does: a drop-in masked with
// `ln -s /dev/null NAME.conf`, or an environment file kept elsewhere and
// linked into /etc, works on the host. resolveHost therefore follows the
// links itself, one component at a time, the way noaicheck's tree.resolve
// does for the no-AI check of step 4 (that code is private to its package, so
// the walk is mirrored here): an absolute target starts again at the
// root of the switch, and ".." stops at it. It differs from that walk in one
// case, kept from its resolveStrict: a ".." in a link's target that would
// climb above the root is refused. The rule holds for every root, the host's
// own "/" too: there the kernel stops at "/", but a real system has no such
// link for a good reason, and below a --root the check cannot say where
// systemd would end.
//
// A path that ends at /dev/null is the empty file: systemd reads
// EnvironmentFile=/dev/null as nothing and treats a drop-in linked to it as
// masked, so it sets nothing and hides a drop-in of the same name.

// maxHostLinks bounds the links followed while resolving one path, as the
// kernel does, so that a link loop ends with an error.
const maxHostLinks = 40

// devNull is the host path that reads as an empty file, relative to the root.
const devNull = "dev/null"

var (
	errHostLoop   = errors.New("too many levels of symbolic links")
	errHostEscape = errors.New("a link leads out of the root")
)

// missingInBase is the error of resolveHost for an entry that does not exist
// and that the switch itself may bring into being, since it moves the links
// current and previous of BaseDir and imports releases below it: the entry is
// BaseDir or lies below it, or the walk followed a link that does. It reads
// and unwraps as the plain error.
type missingInBase struct{ error }

func (e missingInBase) Unwrap() error { return e.error }

// inBase reports whether p, a clean path relative to the root, is BaseDir or
// lies below it.
func inBase(p string) bool {
	return p == BaseDir || strings.HasPrefix(p, BaseDir+"/")
}

// hostClean turns an absolute or relative path into a clean path relative to
// the root; ".." never climbs above it.
func hostClean(p string) string {
	p = path.Clean("/" + p)
	if p == "/" {
		return "."
	}
	return p[1:]
}

// resolveHost follows every link in p below r and returns the path, relative
// to r, of the entry it names, which holds no link. The entry must exist,
// except that a path ending at /dev/null is returned as dev/null whether or
// not the root holds it. The error for a missing entry is a missingInBase
// when the switch may bring that entry into being.
func resolveHost(r *os.Root, p string) (string, error) {
	parts := strings.Split(hostClean(p), "/")
	done := "."
	links := 0
	baseLink := false // a link at or below BaseDir was followed
	for len(parts) > 0 {
		c := parts[0]
		parts = parts[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if done == "." && links > 0 {
				return "", &fs.PathError{Op: "resolve", Path: p, Err: errHostEscape}
			}
			done = hostClean(path.Dir(done))
			continue
		}
		if rest := remaining(parts); done == "." && c == "dev" && len(rest) == 1 && rest[0] == "null" {
			return devNull, nil
		}
		next := path.Join(done, c)
		fi, err := r.Lstat(next)
		if err != nil {
			if (baseLink || inBase(next)) && errors.Is(err, fs.ErrNotExist) {
				err = missingInBase{err}
			}
			return "", err
		}
		if fi.Mode()&fs.ModeSymlink == 0 {
			done = next
			continue
		}
		baseLink = baseLink || inBase(next)
		links++
		if links > maxHostLinks {
			return "", &fs.PathError{Op: "resolve", Path: p, Err: errHostLoop}
		}
		target, err := r.Readlink(next)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(target, "/") {
			done = "."
		}
		parts = append(strings.Split(target, "/"), parts...)
	}
	return done, nil
}

// remaining drops the empty and "." words of a path's rest.
func remaining(parts []string) []string {
	var out []string
	for _, c := range parts {
		if c != "" && c != "." {
			out = append(out, c)
		}
	}
	return out
}
