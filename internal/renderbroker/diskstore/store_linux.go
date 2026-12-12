package diskstore

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/renderbroker/rbstate"
)

// The errors of this package, found with errors.Is.
var (
	// ErrLocked says that the domain folder is open elsewhere, in this
	// process or another. Open refuses at once and does not wait.
	ErrLocked = errors.New("diskstore: the domain is open elsewhere")
	// ErrNotPrivate says that a folder or file is a symbolic link, is not a
	// plain file or folder, belongs to another user, or can be reached by
	// the group or others.
	ErrNotPrivate = errors.New("diskstore: a folder or file is not private")
	// ErrEmpty says that the folder holds no domain yet: nothing was ever
	// saved in it.
	ErrEmpty = errors.New("diskstore: the folder holds no domain")
	// ErrDamaged says that the files do not read back as the domain last
	// saved: a file is missing, cut short, too large, changed, or does not
	// match the sha256 that names it.
	ErrDamaged = errors.New("diskstore: the domain's files are damaged")
	// ErrMalformed refuses a save of bytes that are not a domain in
	// canonical form. Nothing is written.
	ErrMalformed = errors.New("diskstore: not a canonical domain")
	// ErrTooLarge refuses a save of an output over MaxOutputBytes, or of an
	// envelope or root file over MaxDocumentBytes. Nothing is written.
	ErrTooLarge = errors.New("diskstore: over the size limit")
	// ErrBroken says that a save failed once it had started to write, so it
	// is not known what the disk holds. The store refuses every later save
	// and load until it is closed and opened again.
	ErrBroken = errors.New("diskstore: a write failed; the store refuses every call until it is opened again")
	// ErrClosed says that the store was closed.
	ErrClosed = errors.New("diskstore: the store is closed")
)

const (
	// MaxOutputBytes is the most one output body may hold: the per-envelope
	// output budget of formats.md section 9.
	MaxOutputBytes = 256 << 20
	// MaxDocumentBytes is the most a root or envelope file may hold.
	MaxDocumentBytes = 256 << 20
)

type limits struct{ output, document int64 }

// The folders of a domain.
const (
	envelopesDir = "envelopes"
	outputsDir   = "outputs"
	rootFile     = "root"
)

// domain is one domain folder held open and locked.
type domain struct {
	kind   string
	limits limits

	mu        sync.Mutex
	dir       folder // locked with flock until Close
	envelopes folder
	outputs   folder
	// known holds the envelope and output files of the committed root that
	// this process wrote or read and checked; a save writes only the others.
	known  map[string]bool
	broken error
	closed bool
	// step is called before each step of a save that changes the disk. It
	// is nil outside the tests.
	step step
}

// open opens the domain of kind in its subfolder of the state folder at
// path, named after the kind. Nothing else in the state folder is made,
// read, listed or removed: other files live there (the broker key).
func open(path, kind string, checkExisting func() error) (*domain, error) {
	return openDomain(path, kind, checkExisting, func(string) error { return nil })
}

// openDomain is open with at called before each step of the open that
// changes the disk, as a save calls the domain's step.
func openDomain(path, kind string, checkExisting func() error, at step) (_ *domain, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, errors.New("diskstore: the path must be absolute and clean")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, openError(path, err)
	}
	state := folder{name: path, f: f}
	defer state.f.Close()
	if _, err := checkPrivate(state.fd(), true, path); err != nil {
		return nil, err
	}
	dir, err := openFolder(state, kind, true, at)
	if err != nil {
		return nil, err
	}
	dir.name = "."
	d := &domain{kind: kind, limits: limits{MaxOutputBytes, MaxDocumentBytes}, dir: dir, known: map[string]bool{}}
	defer func() {
		if err != nil {
			d.release()
		}
	}()
	if err := syscall.Flock(d.dir.fd(), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("diskstore: lock %s/%s: %w", path, kind, err)
	}
	if checkExisting != nil {
		var st unix.Stat_t
		switch err := unix.Fstatat(d.dir.fd(), rootFile, &st, unix.AT_SYMLINK_NOFOLLOW); {
		case err == nil:
			if err := checkExisting(); err != nil {
				return nil, err
			}
		case !errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("diskstore: stat %s: %w", rootFile, err)
		}
	}
	if d.envelopes, err = openFolder(d.dir, envelopesDir, true, at); err != nil {
		return nil, err
	}
	if kind == kindStore {
		if d.outputs, err = openFolder(d.dir, outputsDir, true, at); err != nil {
			return nil, err
		}
	}
	// Temporary files are writes that never committed.
	for _, dir := range d.folders() {
		if err := dir.removeTemporary(); err != nil {
			return nil, err
		}
	}
	return d, nil
}

// removeTemporary keeps every committed file and removes only the
// temporary ones.
func (d folder) removeTemporary() error {
	names, err := d.names()
	if err != nil {
		return err
	}
	var errs []error
	for _, name := range names {
		if strings.HasPrefix(name, tmpPrefix) {
			if err := syscall.Unlinkat(d.fd(), name); err != nil && !errors.Is(err, syscall.ENOENT) {
				errs = append(errs, fmt.Errorf("diskstore: remove %s: %w", d.join(name), err))
			}
		}
	}
	return errors.Join(errs...)
}

func (d *domain) at(point string) error {
	if d.step == nil {
		return nil
	}
	return d.step(point)
}

// folders lists the open folders, the domain folder first.
func (d *domain) folders() []folder {
	all := []folder{d.dir, d.envelopes}
	if d.outputs.f != nil {
		all = append(all, d.outputs)
	}
	return all
}

func (d *domain) usable() error {
	switch {
	case d.closed:
		return ErrClosed
	case d.broken != nil:
		return d.broken
	}
	return nil
}

// load reads the domain the last committed save wrote.
func (d *domain) load() ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.usable(); err != nil {
		return nil, err
	}
	root, err := d.dir.readFile(rootFile, d.limits.document)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, ErrEmpty
	}
	if err != nil {
		return nil, err
	}
	read := map[string]bool{}
	envelope := func(r ref) ([]byte, error) {
		data, err := d.envelopes.readRef(r, d.limits.document)
		read[envelopesDir+"/"+r.name] = err == nil
		return data, err
	}
	output := func(r ref) ([]byte, error) {
		if d.outputs.f == nil {
			return nil, fmt.Errorf("%w: a witness names an output", ErrDamaged)
		}
		data, err := d.outputs.readRef(r, d.limits.output)
		read[outputsDir+"/"+r.name] = err == nil
		return data, err
	}
	wire, err := joinDomain(d.kind, root, envelope, output)
	if err != nil {
		return nil, err
	}
	d.known = read
	return wire, nil
}

// save commits wire as the domain. See the package comment.
func (d *domain) save(wire []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.usable(); err != nil {
		return err
	}
	l, err := splitDomain(d.kind, wire, d.limits)
	if err != nil {
		return err
	}
	if err := d.commit(l); err != nil {
		d.broken = fmt.Errorf("%w: %w", ErrBroken, err)
		return d.broken
	}
	known := map[string]bool{}
	for name := range l.envelopes {
		known[envelopesDir+"/"+name] = true
	}
	for name := range l.outputs {
		known[outputsDir+"/"+name] = true
	}
	d.known = known
	// The commit is durable. A file left behind here is removed by a later
	// save, so a failure to remove one is not a failed write.
	d.cleanup(l)
	return nil
}

// commit writes the files the root names that the disk may lack, and then
// the root.
func (d *domain) commit(l *layout) error {
	for _, set := range []struct {
		dir   folder
		what  string
		files map[string][]byte
	}{{d.outputs, "output", l.outputs}, {d.envelopes, "envelope", l.envelopes}} {
		wrote := false
		for name, data := range set.files {
			if d.known[set.dir.name+"/"+name] {
				continue
			}
			if err := set.dir.writeFile(name, set.what, data, d.at); err != nil {
				return err
			}
			wrote = true
		}
		if wrote {
			if err := set.dir.sync(d.at); err != nil {
				return err
			}
		}
	}
	if err := d.dir.writeFile(rootFile, "root", l.root, d.at); err != nil {
		return err
	}
	return d.dir.sync(d.at)
}

func (d *domain) cleanup(l *layout) {
	keep := map[string]bool{}
	for name := range l.envelopes {
		keep[name] = true
	}
	d.envelopes.remove(keep, d.at)
	if d.outputs.f != nil {
		keep = map[string]bool{}
		for name := range l.outputs {
			keep[name] = true
		}
		d.outputs.remove(keep, d.at)
	}
}

func (d *domain) close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.release()
}

// release closes the folders; closing the domain folder drops the lock.
func (d *domain) release() error {
	var errs []error
	for _, dir := range []folder{d.outputs, d.envelopes, d.dir} {
		if dir.f != nil {
			errs = append(errs, dir.f.Close())
		}
	}
	return errors.Join(errs...)
}

// Store keeps the store domain in a folder. It is rbstate's Store. Its
// methods may be called from several goroutines; they run one after the
// other.
type Store struct{ d *domain }

// Witness keeps the witness domain in a folder. It is rbstate's Witness.
type Witness struct{ d *domain }

var (
	_ rbstate.Store   = (*Store)(nil)
	_ rbstate.Witness = (*Witness)(nil)
)

// OpenStore opens the store domain in the subfolder "store" of the state
// folder at path, making the subfolder with mode 0700 when it is missing.
// The path must be absolute and clean, and neither folder may be a symbolic
// link or reachable by the group or others. It answers ErrLocked while the
// domain is open elsewhere and ErrNotPrivate for a folder that is not
// private. A new folder holds no domain until the first save: LoadStore
// answers ErrEmpty.
func OpenStore(path string) (*Store, error) {
	return OpenStoreChecked(path, nil)
}

// OpenStoreChecked opens the store as OpenStore does. If its root exists,
// checkExisting runs under the lock before any subfolder repair or temporary
// file cleanup. An error from the check refuses the open and releases the lock.
func OpenStoreChecked(path string, checkExisting func() error) (*Store, error) {
	d, err := open(path, kindStore, checkExisting)
	if err != nil {
		return nil, err
	}
	return &Store{d}, nil
}

// OpenWitness opens the witness domain in the subfolder "witness" of the
// state folder at path, as OpenStore opens the store. A witness folder has
// no outputs folder.
func OpenWitness(path string) (*Witness, error) {
	d, err := open(path, kindWitness, nil)
	if err != nil {
		return nil, err
	}
	return &Witness{d}, nil
}

// LoadStore returns the canonical bytes of the store the last committed
// save wrote.
func (s *Store) LoadStore() ([]byte, error) { return s.d.load() }

// SaveStore commits wire, the store's canonical bytes, as a whole.
func (s *Store) SaveStore(wire []byte) error { return s.d.save(wire) }

// Close drops the lock and the folders. A closed store answers ErrClosed.
func (s *Store) Close() error { return s.d.close() }

// LoadWitness returns the canonical bytes of the witness the last
// committed save wrote.
func (w *Witness) LoadWitness() ([]byte, error) { return w.d.load() }

// SaveWitness commits wire, the witness's canonical bytes, as a whole.
func (w *Witness) SaveWitness(wire []byte, _ rbstate.Evidence) error { return w.d.save(wire) }

// Close drops the lock and the folders. A closed witness answers ErrClosed.
func (w *Witness) Close() error { return w.d.close() }
