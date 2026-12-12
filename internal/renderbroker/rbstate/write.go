package rbstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"ataniq/internal/renderbroker/rbrecord"
)

// The three-step write of formats.md section 1. A change to an envelope runs
// as:
//  1. the witness records a prepared summary of the new store entry, keeping
//     the summary before it as previous, and raises the clock floor;
//  2. the store commits;
//  3. the witness marks the summary committed.
//
// The broker takes no external action until step 3, and each step is a
// crash boundary (Boundary.Checkpoint). All fallible preparation happens
// before either domain changes: both domains are encoded first. Writes to
// one envelope are serialized; the documents themselves are read, changed
// and written under one lock. A save that fails from step 1 on, or whose
// answer is lost, takes the broker down until a startup resolves the
// prepared summary (halt), as a crash there would; every other write that
// starts with the witness does the same.
//
// Every write at run time is made under the write lock its operation took
// when it read the clock (clocked), so the writes are ordered as their
// times are: a write's time, and the floor check of its gate, are read after
// every earlier write raised the floor, and no write can come in between.
//
// A halt fences writes as well as requests. Every write at run time checks
// the down state first, before it reads the domains or judges the clock,
// and again just before its first save (fence), so an operation whose
// request was out when another operation halted the broker writes nothing
// of what came back: no receipt is signed into the domains and no counter
// moves, and the next startup decides the attempt from durable evidence
// alone, as after a crash. A write on a down broker answers BROKER_DOWN,
// never a refusal of its own such as CLOCK_ROLLBACK. Only a startup writes
// while the broker is down.

// Crash boundaries a write passes, named as the vector harness names them.
const (
	AfterPrepare = "after-prepare"
	AfterStore   = "after-store"
)

var (
	// ErrClockRollback refuses a write behind the clock floor: every path
	// that writes first refuses a clock behind the floor.
	ErrClockRollback = errors.New(string(rbrecord.ClockRollback))
	// ErrPolicyStale refuses a write that would carry a disagreeing policy
	// into the witness.
	ErrPolicyStale = errors.New(string(rbrecord.StoreStale))
)

// A Change edits private copies of both domains. It runs on the domains as
// they are when the write starts and must not write anything itself.
type Change func(s *StoreDoc, w *WitnessDoc) error

// serial hands out one lock per envelope id.
type serial struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// lock serializes operations on one envelope; it returns the unlock.
func (x *serial) lock(id string) func() {
	x.mu.Lock()
	if x.locks == nil {
		x.locks = map[string]*sync.Mutex{}
	}
	l := x.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		x.locks[id] = l
	}
	x.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// CommitEnvelope applies change and writes envelope id in three steps at
// time now. The caller holds the envelope's lock (Broker.Serialize) and the
// write lock, and read now under the write lock (clocked). The write is
// refused, with nothing written, when the broker is down (fence, first),
// the caller holds no write lock (ordered), now is behind the clock floor,
// or the change leaves the envelope without a store entry.
func (b *Broker) CommitEnvelope(id, now string, change Change) error {
	_, err := b.writeEnvelope(id, now, change)
	return err
}

// writeEnvelope returns the summary that reached the committed witness.
func (b *Broker) writeEnvelope(id, now string, change Change) (*Summary, error) {
	if err := b.fence(); err != nil {
		return nil, err
	}
	if err := b.ordered(); err != nil {
		return nil, err
	}
	v, err := b.load()
	if err != nil {
		return nil, err
	}
	s, w := v.Store, v.Witness
	if Behind(w, now) {
		return nil, ErrClockRollback
	}
	before := lastCommitted(w.Envelopes[id])
	if err := change(s, w); err != nil {
		return nil, err
	}
	entry := s.Envelopes[id]
	summary, err := Summarize(id, entry)
	if err != nil {
		return nil, fmt.Errorf("envelope %s: %w", id, err)
	}
	if err := raiseFloor(s, w, now); err != nil {
		return nil, err
	}
	var ev Evidence
	we := w.Envelopes[id]
	if we == nil {
		ev.Registration = &RegistrationEvidence{Envelope: entry.Envelope, Config: s.Config}
		we = &WitnessEntry{OwnerPin: ptrTo(s.Config.OwnerPin)}
		w.Envelopes[id] = we
	}
	entry.Quarantined, entry.Retired = copiesOf(we)
	if err := ev.add(id, before, &summary, entry); err != nil {
		return nil, err
	}
	if we.Current != nil {
		previous := *we.Current
		we.Previous = &previous
	}
	we.Current = &summary
	prepared, err := w.Encode()
	if err != nil {
		return nil, err
	}
	store, err := s.Encode()
	if err != nil {
		return nil, err
	}
	we.Current.Committed = true
	committed, err := w.Encode()
	if err != nil {
		return nil, err
	}
	if err := b.fence(); err != nil {
		return nil, err
	}
	if err := b.threeSteps(w.LastTime, prepared, store, committed, ev); err != nil {
		return nil, err
	}
	return &summary, nil
}

// errFenced is a write refused, with nothing written, because the broker is
// down: it answers BROKER_DOWN (refusedBy).
var errFenced = errors.New("rbstate: the broker is down; the write was refused and nothing was written")

// fence refuses a write at run time once the broker is down (errFenced): a
// halt or a crash came while the operation ran. Each write at run time calls
// it first, so a down broker answers BROKER_DOWN whatever else the write
// would refuse, and again as the last step before its first save. It reads
// the down state under the lock that halt and Crash take to set it, so a
// halt recorded before that last check stops the write, and one recorded
// after it comes after the write began. A startup, which writes while the
// broker is down, does not call it.
func (b *Broker) fence() error {
	if b.Down() {
		return errFenced
	}
	return nil
}

// prepareWitness distinguishes a definitive refusal of the first save from a
// failed write whose outcome must be resolved by recovery.
func (b *Broker) prepareWitness(wire []byte, ev Evidence) error {
	if err := b.deps.Witness.SaveWitness(wire, ev); err != nil {
		if code, ok := WitnessRefusalCode(err); ok {
			return refusal(code)
		}
		return b.halt(err)
	}
	return nil
}

// threeSteps saves the prepared witness, the store and the committed
// witness, each save a crash boundary, the witnesses with the clock floor
// last. Once the first save is sent, any failure takes the broker down
// (halt), except a definitive owner-effect refusal before the prepare
// was written. The floor this process knows is raised to last once the witness
// took the prepared save, never before (witnessed).
func (b *Broker) threeSteps(last *string, prepared, store, committed []byte, ev Evidence) error {
	if err := b.prepareWitness(prepared, ev); err != nil {
		return err
	}
	b.witnessed(last)
	b.checkpoint(AfterPrepare)
	if err := b.deps.Store.SaveStore(store); err != nil {
		return b.halt(err)
	}
	b.checkpoint(AfterStore)
	if err := b.deps.Witness.SaveWitness(committed, Evidence{}); err != nil {
		return b.halt(err)
	}
	return nil
}

// CommitGlobal applies a change that names no envelope (a qualification, an
// operator change, a job lookup's audit entry) at time now: the witness
// first, the store after it. The witnessed policy follows the store only
// when the policy agreed before the change. While it disagrees, a change
// never changes the witnessed policy, and a change that touches the store's
// policy is refused unless it is a step toward the witness (towardWitness):
// an in-set qualification or the exact witnessed configuration (section 1).
// A save that fails, or whose answer is lost, takes the broker down (halt):
// the witness may hold a policy the store never got. A broker that is down
// writes nothing (fence, first). The caller holds the write lock and read
// now under it (clocked); a caller without it is refused (ordered).
func (b *Broker) CommitGlobal(now string, change Change) error {
	if err := b.fence(); err != nil {
		return err
	}
	if err := b.ordered(); err != nil {
		return err
	}
	v, err := b.load()
	if err != nil {
		return err
	}
	s, w := v.Store, v.Witness
	if Behind(w, now) {
		return ErrClockRollback
	}
	agreed := PolicyAgrees(s, w)
	before, err := PolicyOf(s)
	if err != nil {
		return err
	}
	if err := change(s, w); err != nil {
		return err
	}
	after, err := PolicyOf(s)
	if err != nil {
		return err
	}
	switch {
	case agreed:
		w.Policy = after
	case !samePolicy(before, after) && !towardWitness(before, after, w.Policy):
		return ErrPolicyStale
	}
	if err := raiseFloor(s, w, now); err != nil {
		return err
	}
	witness, err := w.Encode()
	if err != nil {
		return err
	}
	store, err := s.Encode()
	if err != nil {
		return err
	}
	if err := b.fence(); err != nil {
		return err
	}
	return b.saveDomainsWire(w.LastTime, witness, store)
}

func samePolicy(a, b Policy) bool {
	x, err1 := canonical(a)
	y, err2 := canonical(b)
	return err1 == nil && err2 == nil && string(x) == string(y)
}

// towardWitness tells whether a change of the store's policy from before to
// after only moves it toward the witnessed policy: the configuration stays or
// becomes the witnessed one, every qualification record the change puts in
// place is the witnessed record under that digest, and every record it
// removes is not one.
func towardWitness(before, after, witnessed Policy) bool {
	if after.Config != before.Config && after.Config != witnessed.Config {
		return false
	}
	isWitnessed := func(digest string, record []byte) bool {
		w, ok := witnessed.Qualifications[digest]
		return ok && sameRecord(w, record)
	}
	for digest, record := range after.Qualifications {
		if old, ok := before.Qualifications[digest]; ok && sameRecord(old, record) {
			continue
		}
		if !isWitnessed(digest, record) {
			return false
		}
	}
	for digest, record := range before.Qualifications {
		if _, ok := after.Qualifications[digest]; !ok && isWitnessed(digest, record) {
			return false
		}
	}
	return true
}

// sameRecord compares two stored records by their canonical bytes; a record
// that does not canonicalize equals nothing.
func sameRecord(a, b []byte) bool {
	x, err1 := canonical(json.RawMessage(a))
	y, err2 := canonical(json.RawMessage(b))
	return err1 == nil && err2 == nil && string(x) == string(y)
}

func (b *Broker) checkpoint(point string) {
	if b.deps.Boundary != nil {
		b.deps.Boundary.Checkpoint(point)
	}
}
