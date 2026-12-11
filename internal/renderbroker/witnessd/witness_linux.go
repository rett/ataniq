package witnessd

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/rbstate"
)

// The errors of this package, found with errors.Is.
var (
	// ErrNotPrivate says that the state folder or the journal is a symbolic
	// link, not a plain folder or file, another user's, or reachable by the
	// group or others.
	ErrNotPrivate = errors.New("witnessd: a folder or file is not private")
	// ErrDamaged says that the journal is not a chain of marks, or that the
	// document matches neither its last mark nor the one before it. The
	// witness serves nothing.
	ErrDamaged = errors.New("witnessd: the witness's history is damaged")
	// ErrMalformed refuses bytes that are not a canonical witness document.
	ErrMalformed = errors.New("witnessd: not a canonical witness document")
	// ErrConflict refuses a change that names another journal sequence than
	// the witness's last: the state it was made on is not the witness's.
	ErrConflict = errors.New("witnessd: the witness changed since it was read")
	// ErrEmpty says that the witness holds no document yet; ErrExists
	// refuses a first document where one is held.
	// ErrBrokerKey refuses a witness without a genesis public key.
	ErrBrokerKey = fmt.Errorf("%w: no valid broker key at genesis", ErrHistory)
	ErrEmpty     = errors.New("witnessd: the witness holds no document")
	ErrExists    = errors.New("witnessd: the witness already holds a document")
	// ErrNotCommit refuses a commit that changes more than committed marks of
	// prepared summaries.
	ErrNotCommit = errors.New("witnessd: not a commit of prepared summaries")
	// ErrBroken says that a write failed once it had started: the witness
	// refuses every call until it is opened again.
	ErrBroken = errors.New("witnessd: a write failed; the witness refuses every call until it is opened again")
	// ErrClosed says that the witness was closed.
	ErrClosed = errors.New("witnessd: the witness is closed")
)

// State is the witness as one answer sees it.
type State struct {
	// Seq and Head are the sequence and hash of the last journal mark; 0
	// and "" for an empty journal.
	Seq  int64
	Head string
	// Generation is the document's instance generation, 0 for none.
	Generation int64
	// Digest is the sha256 of the document, "" for none.
	Digest string
	// Witness is the document's bytes, nil for none. Only a read carries
	// them.
	Witness []byte
	// At is the hash of the mark a read asked for, "" when there is none.
	At string
	// Abandoned is the attempted document digest when the two marks after At
	// are a write and its abandon back to At's document.
	Abandoned string
}

// Witness is the witness domain held open: the document in diskstore's
// folder and the journal beside it. Its methods may be called from several
// goroutines; they run one after the other.
type Witness struct {
	mu      sync.Mutex
	doc     *diskstore.Witness
	journal *journal
	// wire and parsed are the document as committed; nil for none.
	wire   []byte
	parsed *rbstate.WitnessDoc
	broken error
	closed bool
	// step is called before each step of a write that changes the disk;
	// it is nil outside the tests.
	step func(point string) error
}

// Open opens the witness in the state folder at path: the document in its
// subfolder "witness" (diskstore.OpenWitness, which locks it) and the
// journal beside it. It checks the whole journal and the document against
// it (see the package comment), appending an abandon mark when the last
// change never committed. It answers diskstore.ErrLocked while the witness
// is open elsewhere, ErrNotPrivate for a folder or file that is not private
// and ErrDamaged for a history that does not hold together.
func Open(path string) (_ *Witness, err error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return nil, errors.New("witnessd: the path must be absolute and clean")
	}
	doc, err := diskstore.OpenWitness(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			doc.Close()
		}
	}()
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("witnessd: open the state folder: %w", err)
	}
	defer dir.Close()
	if err := checkPrivate(int(dir.Fd()), true, "the state folder"); err != nil {
		return nil, err
	}
	j, err := openJournal(dir)
	if err != nil {
		return nil, err
	}
	w := &Witness{doc: doc, journal: j}
	defer func() {
		if err != nil {
			j.close()
		}
	}()
	wire, err := doc.LoadWitness()
	switch {
	case errors.Is(err, diskstore.ErrEmpty):
		wire = nil
	case err != nil:
		return nil, err
	}
	var parsed *rbstate.WitnessDoc
	if wire != nil {
		if j.last != nil && len(j.brokerKey) != ed25519.PublicKeySize {
			return nil, ErrBrokerKey
		}
		if parsed, err = parse(wire); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrDamaged, err)
		}
	}
	if err := w.reconcile(wire, parsed); err != nil {
		return nil, err
	}
	w.wire, w.parsed = wire, parsed
	return w, nil
}

// reconcile holds the document to the journal: it matches the last mark,
// or the mark before it, when the last change never committed (an abandon
// mark then records it).
func (w *Witness) reconcile(wire []byte, parsed *rbstate.WitnessDoc) error {
	j, have := w.journal, digest(wire)
	switch {
	case j.last == nil && wire == nil:
		return nil
	case j.last == nil:
		return fmt.Errorf("%w: a document with no history", ErrDamaged)
	case j.last.witness() == have:
		return nil
	case j.last.Kind != MarkAbandon && j.prev.witness() == have:
		generation := int64(0)
		if parsed != nil {
			generation = parsed.Generation
		}
		if err := j.append(j.next(MarkAbandon, generation, have), func(string) error { return nil }); err != nil {
			return err
		}
		return nil
	}
	return fmt.Errorf("%w: the document matches neither of the last two marks", ErrDamaged)
}

func (w *Witness) at(point string) error {
	if w.step == nil {
		return nil
	}
	return w.step(point)
}

func (w *Witness) usable() error {
	switch {
	case w.closed:
		return ErrClosed
	case w.broken != nil:
		return w.broken
	}
	return nil
}

func (w *Witness) state() State {
	s := State{Seq: w.journal.seq(), Head: w.journal.head(), Digest: digest(w.wire)}
	if w.parsed != nil {
		s.Generation = w.parsed.Generation
	}
	return s
}

// Read answers the witness as it is, with its document, and the hash of the
// mark at sequence at (none for 0 or a sequence past the last).
func (w *Witness) Read(at int64) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.usable(); err != nil {
		return State{}, err
	}
	s := w.state()
	if w.wire != nil {
		s.Witness = append([]byte(nil), w.wire...)
	}
	s.At = w.journal.at(at)
	j := w.journal
	if j.prev != nil && s.Seq-at == 2 && j.last.Kind == MarkAbandon &&
		j.prev.Kind != MarkAmend && j.prev.Kind != MarkAbandon && s.Digest == j.beforePrev {
		s.Abandoned = j.prev.witness()
	}
	return s, nil
}

// begin checks a change: the witness is usable and after is its last
// sequence.
func (w *Witness) begin(after int64) error {
	if err := w.usable(); err != nil {
		return err
	}
	if after != w.journal.seq() {
		return fmt.Errorf("%w: the change follows mark %d, the witness is at %d", ErrConflict, after, w.journal.seq())
	}
	return nil
}

// Genesis records the first document of an empty witness: a new broker's.
func (w *Witness) Genesis(after int64, wire []byte, key ed25519.PublicKey) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.begin(after); err != nil {
		return State{}, err
	}
	if w.wire != nil {
		return State{}, ErrExists
	}
	next, err := parse(wire)
	if err != nil {
		return State{}, err
	}
	if err := checkGenesis(next); err != nil {
		return State{}, err
	}
	if len(key) != ed25519.PublicKeySize {
		return State{}, ErrBrokerKey
	}
	m := w.journal.next(MarkGenesis, next.Generation, digest(wire))
	m.BrokerKey = key
	return w.write(m, wire, next)
}

// Prepare records a change of the document: the prepared summaries of a
// write, or a change that names no envelope. It keeps the generation and
// refuses a change that would rewrite history.
func (w *Witness) Prepare(after int64, wire []byte, ev rbstate.Evidence) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.begin(after); err != nil {
		return State{}, err
	}
	if w.wire == nil || len(w.journal.brokerKey) != ed25519.PublicKeySize {
		return State{}, ErrBrokerKey
	}
	next, err := w.change(wire, nil, ev)
	if err != nil {
		return State{}, err
	}
	return w.write(w.journal.next(MarkPrepare, next.Generation, digest(wire)), wire, next)
}

// Commit marks prepared summaries committed. The document must be the
// witness's with only those marks changed, and the last mark a prepare (the
// three-step write's step 3 follows its prepare, with only the store's
// commit between them) or a generation (a startup marks committed the
// prepared summaries its store holds, rbstate startup.go check step 4, in
// its first write after the generation it took).
func (w *Witness) Commit(after int64, wire []byte) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.begin(after); err != nil {
		return State{}, err
	}
	next, err := w.change(wire, w.checkCommit, rbstate.Evidence{})
	if err != nil {
		return State{}, err
	}
	return w.write(w.journal.next(MarkCommit, next.Generation, digest(wire)), wire, next)
}

// checkCommit refuses what is not a commit of prepared summaries, or a
// commit that does not follow a prepare or a generation.
func (w *Witness) checkCommit(next *rbstate.WitnessDoc) error {
	if !isCommit(w.wire, w.parsed, next) {
		return ErrNotCommit
	}
	if last := w.journal.last; last == nil || (last.Kind != MarkPrepare && last.Kind != MarkGeneration) {
		return fmt.Errorf("%w: a commit follows a prepare or a generation, not mark %d", ErrNotCommit,
			w.journal.seq())
	}
	return nil
}

// change checks a prepare or a commit of wire after the mark after: the
// request's own check (kind), when there is one, and then the rules of
// history (checkChange).
func (w *Witness) change(wire []byte, kind func(*rbstate.WitnessDoc) error, ev rbstate.Evidence) (*rbstate.WitnessDoc, error) {
	if w.wire == nil {
		return nil, ErrEmpty
	}
	next, err := parse(wire)
	if err != nil {
		return nil, err
	}
	if next.Generation != w.parsed.Generation {
		return nil, history("the generation would change from %d to %d outside a generation request",
			w.parsed.Generation, next.Generation)
	}
	if kind != nil {
		if err := kind(next); err != nil {
			return nil, err
		}
	}
	if err := checkChange(w.parsed, next, newProof(w.journal.brokerKey, ev)); err != nil {
		return nil, err
	}
	return next, nil
}

// NextGeneration raises the instance generation by one. The witness writes
// the new document itself; the answer names its digest.
func (w *Witness) NextGeneration(after int64) (State, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.begin(after); err != nil {
		return State{}, err
	}
	if w.wire == nil {
		return State{}, ErrEmpty
	}
	wire, next, err := raised(w.parsed)
	if err != nil {
		return State{}, err
	}
	return w.write(w.journal.next(MarkGeneration, next.Generation, digest(wire)), wire, next)
}

// write appends the mark of a change, syncs it and then commits the
// document. A failure once the journal is touched breaks the witness.
func (w *Witness) write(m mark, wire []byte, next *rbstate.WitnessDoc) (State, error) {
	if err := w.journal.append(m, w.at); err != nil {
		w.broken = fmt.Errorf("%w: %w", ErrBroken, err)
		return State{}, w.broken
	}
	if err := w.at("document"); err != nil {
		w.broken = fmt.Errorf("%w: %w", ErrBroken, err)
		return State{}, w.broken
	}
	if err := w.doc.SaveWitness(wire, rbstate.Evidence{}); err != nil {
		w.broken = fmt.Errorf("%w: %w", ErrBroken, err)
		return State{}, w.broken
	}
	w.wire, w.parsed = append([]byte(nil), wire...), next
	if err := w.at("answer"); err != nil {
		w.broken = fmt.Errorf("%w: %w", ErrBroken, err)
		return State{}, w.broken
	}
	return w.state(), nil
}

// Close drops the lock, the document's folders and the journal. A closed
// witness answers ErrClosed.
func (w *Witness) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	return errors.Join(w.journal.close(), w.doc.Close())
}

// Amend is the owner's offline repair of a witness: it opens the state
// folder at path (which fails with diskstore.ErrLocked while a server holds
// it), replaces the document with wire and records the replacement as an
// amend mark. It refuses a lower generation, so the generation counter
// still never goes back. The broker cannot reach it: it runs under the
// witness's account, on the witness's files.
func Amend(path string, wire []byte) error {
	w, err := Open(path)
	if err != nil {
		return err
	}
	defer w.Close()
	w.mu.Lock()
	defer w.mu.Unlock()
	next, err := parse(wire)
	if err != nil {
		return err
	}
	if w.wire == nil {
		return ErrBrokerKey
	}
	if w.parsed != nil && next.Generation < w.parsed.Generation {
		return history("an amendment would lower the generation from %d to %d", w.parsed.Generation, next.Generation)
	}
	_, err = w.write(w.journal.next(MarkAmend, next.Generation, digest(wire)), wire, next)
	return err
}
