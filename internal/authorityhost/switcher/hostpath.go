package switcher

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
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
	errHostLoop    = errors.New("too many levels of symbolic links")
	errHostEscape  = errors.New("a link leads out of the root")
	errHostChanged = errors.New("changed while it was opened")
	errNotRegular  = errors.New("not a regular file")
)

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

// hostAbs is p, a clean path relative to the root, as an absolute path of
// the host.
func hostAbs(p string) string { return path.Join("/", p) }

// hostErr is err, met at the path p below the root, as a [*fs.PathError] with
// the absolute path of the host: never one relative to another root.
func hostErr(p string, err error) error {
	op := "open"
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		op, err = pe.Op, pe.Err
	}
	return &fs.PathError{Op: op, Path: hostAbs(p), Err: err}
}

// hostView is the host as a switch to one release leaves it, for reading. It
// is the host's root with the three changes the switch makes below BaseDir:
// the link current leads to releases/ID, the link previous to where current
// leads now, and the folder releases/ID holds the release, wherever its files
// are until then (the import's folder, the incoming folder of a dry run or a
// stage's copy). Nothing is changed on the host.
type hostView struct {
	root *os.Root
	// links are the links the switch moves, by path below the root, with
	// their new targets; none when current leads to the release already.
	links map[string]string
	// dir is the path below the root of the release's folder, and rel that
	// folder.
	dir string
	rel *os.Root
}

// newHostView opens the host below root as a switch to rel leaves it. It
// reads current itself: a stage has read no state. Without a current, as
// before a first switch, previous stays as it is.
func newHostView(root string, rel *release) (*hostView, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	current := path.Join(BaseDir, "current")
	target, exists, err := readLink(r, current)
	if err != nil {
		r.Close()
		return nil, err
	}
	v := &hostView{root: r, dir: path.Join(BaseDir, "releases", rel.id.Name), rel: rel.root}
	if next := path.Join("releases", rel.id.Name); target != next {
		v.links = map[string]string{current: next}
		if exists {
			v.links[path.Join(BaseDir, "previous")] = target
		}
	}
	return v, nil
}

func (v *hostView) Close() error { return v.root.Close() }

// at returns the root and the path below it to open for p, a path below the
// host's root that holds no link (see resolveHost).
func (v *hostView) at(p string) (*os.Root, string) {
	if v.rel != nil {
		if p == v.dir {
			return v.rel, "."
		}
		if sub, ok := strings.CutPrefix(p, v.dir+"/"); ok {
			return v.rel, sub
		}
	}
	return v.root, p
}

// removes reports whether the switch removes the entry p: the name beside a
// link it moves under which an earlier switch left a new one (see replaceLink).
func (v *hostView) removes(p string) bool {
	link, ok := strings.CutSuffix(p, ".new")
	return ok && v.links[link] != ""
}

// lstat looks at the entry p, which holds no link but perhaps its last name.
func (v *hostView) lstat(p string) (fs.FileInfo, error) {
	if v.removes(p) {
		return nil, hostErr(p, fs.ErrNotExist)
	}
	r, sub := v.at(p)
	info, err := r.Lstat(sub)
	if err != nil {
		return nil, hostErr(p, err)
	}
	return info, nil
}

// open opens the entry p, which holds no link, for reading: a folder, or
// else a regular file. Another entry is refused unopened, a path that is no
// folder with ENOTDIR. In a dry run with --from the release is the incoming
// folder, whose owner can swap an entry between the look and the open while the
// switch holds its lock: as in openFileIn, the open never waits for the writer
// of a fifo, and what was opened must be the very file or folder that was looked
// at. One that went away meanwhile is refused too, and never taken for one that
// was not there.
func (v *hostView) open(p string, folder bool) (*os.File, error) {
	before, err := v.lstat(p)
	if err != nil {
		return nil, err
	}
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	switch {
	case !folder && !before.Mode().IsRegular():
		return nil, errNotRegular
	case folder && !before.IsDir():
		return nil, hostErr(p, syscall.ENOTDIR)
	case folder:
		flags |= syscall.O_DIRECTORY
	}
	if hostOpenHook != nil {
		hostOpenHook(p)
	}
	r, sub := v.at(p)
	f, err := r.OpenFile(sub, flags, 0)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ELOOP) {
		err = errHostChanged
	}
	if err != nil {
		return nil, hostErr(p, err)
	}
	after, err := f.Stat()
	if err != nil || after.Mode().Type() != before.Mode().Type() || !os.SameFile(before, after) {
		f.Close()
		return nil, hostErr(p, errHostChanged)
	}
	return f, nil
}

// hostOpenHook, when a test sets it, is called with the path below the host's
// root of each entry between the look at it and its open.
var hostOpenHook func(p string)

// readLink returns the target of p when it is a symbolic link; the entry must
// exist.
func (v *hostView) readLink(p string) (target string, isLink bool, err error) {
	if target, ok := v.links[p]; ok {
		return target, true, nil
	}
	info, err := v.lstat(p)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return "", false, err
	}
	r, sub := v.at(p)
	if target, err = r.Readlink(sub); err != nil {
		return "", false, hostErr(p, err)
	}
	return target, true, nil
}

// hostEntry is an entry of a folder of the host.
type hostEntry struct {
	name string
	typ  fs.FileMode // its type bits
}

// madeIn returns the entries the switch makes in the folder dir, a path that
// holds no link, whether or not they are there already.
func (v *hostView) madeIn(dir string) []hostEntry {
	var made []hostEntry
	for p := range v.links {
		if path.Dir(p) == dir {
			made = append(made, hostEntry{name: path.Base(p), typ: fs.ModeSymlink})
		}
	}
	if v.rel != nil && path.Dir(v.dir) == dir {
		made = append(made, hostEntry{name: path.Base(v.dir), typ: fs.ModeDir})
	}
	return made
}

// place returns where the path p of the host leads, when that is BaseDir or
// below it, as an absolute path, and "" otherwise. For a path that leads to
// nothing it is where the walk ended.
func (v *hostView) place(p string) string {
	end, err := resolveHost(v, p)
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		end = hostClean(pe.Path)
	}
	if inBase(end) {
		return hostAbs(end)
	}
	return ""
}

// linkIn returns the link by which the absolute path p of the host leads into
// BaseDir: p itself, or the first folder on its way that leads there. What
// comes after that folder in p lies in BaseDir, today in the live release. It
// is "" when p does not lead there.
func (v *hostView) linkIn(p string) string {
	for i := 1; i <= len(p); i++ {
		if (i == len(p) || p[i] == '/') && v.place(p[:i]) != "" {
			return p[:i]
		}
	}
	return ""
}

// resolveHost follows every link in p in the view v and returns the path,
// relative to the host's root, of the entry it names, which holds no link.
// The entry must exist, except that a path ending at /dev/null is returned as
// dev/null whether or not the root holds it. An error is a [*fs.PathError]
// with an absolute path of the host: p for a loop and a climb above the root,
// and otherwise the entry at which the walk ended.
func resolveHost(v *hostView, p string) (string, error) {
	parts := strings.Split(hostClean(p), "/")
	done := "."
	links := 0
	for len(parts) > 0 {
		c := parts[0]
		parts = parts[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if done == "." && links > 0 {
				return "", &fs.PathError{Op: "resolve", Path: hostAbs(p), Err: errHostEscape}
			}
			done = hostClean(path.Dir(done))
			continue
		}
		if rest := remaining(parts); done == "." && c == "dev" && len(rest) == 1 && rest[0] == "null" {
			return devNull, nil
		}
		next := path.Join(done, c)
		target, isLink, err := v.readLink(next)
		if err != nil {
			return "", err
		}
		if !isLink {
			done = next
			continue
		}
		links++
		if links > maxHostLinks {
			return "", &fs.PathError{Op: "resolve", Path: hostAbs(p), Err: errHostLoop}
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
