package packfs

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"ataniq/internal/hostlayout"
)

// DirName is the name of the packs folder in the broker's state folder.
// hostlayout names the state folder (RenderStateDir) but no packs folder.
const DirName = "packs"

// Dir is the packs folder of this build.
func Dir() string { return filepath.Join(hostlayout.Current().RenderStateDir, DirName) }

// Registry is the set of installed packs, each by its skill-manifest/1
// digest. It is read once and does not change.
type Registry struct {
	byDigest map[string]*Pack
	byName   map[string]*Pack
}

// LoadRegistry loads every pack of the packs folder dir, the loader of the
// service. The folder is acquired without following a link and must be
// root's, with no group or world write bit; every entry must be a pack
// directory that loads, root's like every entry of the pack, and no two packs
// may share a digest. Any refusal refuses the whole folder. A missing folder
// is an error that wraps fs.ErrNotExist.
func LoadRegistry(dir string) (*Registry, error) { return Options{}.LoadRegistry(dir) }

// LoadRegistry loads the packs folder dir as the package LoadRegistry does
// but with o's owner.
func (o Options) LoadRegistry(dir string) (*Registry, error) {
	fd, st, err := openRoot(dir)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && errors.Is(e.Err, syscall.ENOENT) {
			return nil, &Error{Code: e.Code, Path: e.Path, Err: fs.ErrNotExist}
		}
		return nil, err
	}
	folder := os.NewFile(uintptr(fd), dir)
	defer folder.Close()
	if err := o.check(st, dir); err != nil {
		return nil, err
	}
	names, err := folder.Readdirnames(-1)
	if err != nil {
		return nil, refuse(CodeUnreadable, dir, err)
	}
	slices.Sort(names)
	r := &Registry{byDigest: map[string]*Pack{}, byName: map[string]*Pack{}}
	for _, name := range names {
		pfd, pst, err := openDirAt(fd, name, name, dirFlags)
		if err != nil {
			return nil, err
		}
		if pst.Dev != st.Dev {
			syscall.Close(pfd)
			return nil, refuse(CodeOutsideRoot, name, errors.New("on another device than the packs folder"))
		}
		p, err := o.load(pfd, pst, name)
		if err != nil {
			var e *Error
			if errors.As(err, &e) {
				if e.Path == "." {
					e.Path = name
				} else {
					e.Path = name + "/" + e.Path
				}
			}
			return nil, err
		}
		if other, ok := r.byDigest[p.Digest]; ok {
			return nil, refuse(CodeDuplicatePack, name, errors.New("the digest of pack "+other.Name))
		}
		r.byDigest[p.Digest] = p
		r.byName[name] = p
	}
	return r, nil
}

// Lookup answers the pack with the skill-manifest/1 digest.
func (r *Registry) Lookup(digest string) (*Pack, bool) {
	p, ok := r.byDigest[digest]
	return p, ok
}

// Digests answers the digests of the installed packs, sorted.
func (r *Registry) Digests() []string { return slices.Sorted(maps.Keys(r.byDigest)) }

// FS answers the packs as rbstate.Deps.Packs takes them: each loaded form by
// its directory name. The map is new on every call.
func (r *Registry) FS() map[string]fs.FS {
	out := make(map[string]fs.FS, len(r.byName))
	for name, p := range r.byName {
		out[name] = p.FS
	}
	return out
}
