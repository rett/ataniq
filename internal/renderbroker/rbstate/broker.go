// Package rbstate is the render broker's state core: the typed store and
// witness domains, the three-step write, the authority rule, the clock floor,
// the down state, the instance generation and its deferred-operation
// handles, the slot-key lookup and the startup (formats.md sections 1, 7.4
// and 9). Operations later rows build answer NotImplemented.
//
// The core imports only the standard library and its sibling packages, and
// makes no file, network or process calls: the domains, the clock, the
// signer and the crash boundaries come in through Deps.
package rbstate

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// Store is the durable store domain: one authoritative writable store per
// instance key, written whole and atomically.
type Store interface {
	LoadStore() ([]byte, error)
	SaveStore([]byte) error
}

// Witness is the head witness, the separate durable domain the store must
// match.
type Witness interface {
	LoadWitness() ([]byte, error)
	SaveWitness(wire []byte, ev Evidence) error
}

// RegistrationEvidence binds the signed envelope to the witnessed configuration.
type RegistrationEvidence struct {
	Envelope json.RawMessage `json:"envelope"`
	Config   Config          `json:"config"`
}

// Evidence accompanies a witness prepare. Receipts holds each envelope's
// newly witnessed receipts in sequence order. OwnerRecords holds the canonical
// owner records those receipts name, keyed by digest.
// Prior links a settlement record's prior receipt to the witnessed head.
type Evidence struct {
	Registration *RegistrationEvidence        `json:"registration"`
	Prior        map[string][]json.RawMessage `json:"prior"`

	// BrokerKey is the instance's public key, supplied only for genesis.
	BrokerKey    ed25519.PublicKey            `json:"broker_key"`
	Receipts     map[string][]json.RawMessage `json:"receipts"`
	OwnerRecords map[string]json.RawMessage   `json:"owner_records"`
}

// Clock gives the current time as a section 2.5 time.
type Clock interface{ Now() string }

// Signer holds the broker's instance key.
type Signer = rbrecord.Signer

// Boundary is told each crash boundary a write passes (AfterPrepare,
// AfterStore). A test fake may end the process there by panicking.
type Boundary interface{ Checkpoint(point string) }

// Deps are the broker's process environment.
type Deps struct {
	Store    Store
	Witness  Witness
	Clock    Clock
	Signer   Signer
	Boundary Boundary
	// Monotonic measures elapsed operation time independently of Clock.
	// The default, time.Now, includes Go's monotonic reading.
	Monotonic func() time.Time
	// Packs are the pack directories, by name, for the rows that read them.
	Packs map[string]fs.FS
	// Transport carries the provider operation (provider.go).
	Transport Transport
}

// Answer is the broker's answer to one event (formats.md section 14,
// expected.answers). For an unsigned answer Receipts and Returned are empty.
type Answer struct {
	Kind          string
	Handle        *string
	Code          *rbrecord.Code
	EnvelopeState *string
	Ack           json.RawMessage
	Receipts      []json.RawMessage
	Returned      []int64
	NextSequence  *int64
	History       []json.RawMessage
	Output        json.RawMessage
	Lookup        json.RawMessage
	// Err explains an internal refusal (NotImplemented, a write that
	// failed); it is not part of the wire answer.
	Err error
}

func answer(kind string) Answer {
	return Answer{Kind: kind, Receipts: []json.RawMessage{}, Returned: []int64{}}
}

// Refuse is the unsigned error answer with code.
func Refuse(code rbrecord.Code) Answer {
	a := answer("error")
	a.Code = &code
	return a
}

// NotImplemented is the code of an operation the core does not implement
// yet. It is not a section 10 code, so no vector answer can match it.
const NotImplemented rbrecord.Code = "NOT_IMPLEMENTED"

// ErrNotImplemented marks an operation a later row implements.
var ErrNotImplemented = errors.New("not implemented")

func notImplemented(op string) Answer {
	a := Refuse(NotImplemented)
	a.Err = fmt.Errorf("rbstate: %s: %w", op, ErrNotImplemented)
	return a
}

// failed answers an internal failure: the broker cannot read or write its
// domains, so it serves nothing.
func failed(err error) Answer {
	a := Refuse(rbrecord.BrokerDown)
	a.Err = err
	return a
}

// Broker is one broker process. Its durable state lives only in the Store
// and Witness domains, read at the start of every operation; the rest is
// volatile and ends with the process (Crash, Restart).
type Broker struct {
	deps Deps

	// ops lets operations run together and a startup run alone.
	ops sync.RWMutex
	// domains is the write lock: it orders the witnessed writes and guards
	// one read-change-write of the documents. Every operation that writes,
	// or checks the clock floor before it writes, takes it and reads the
	// clock under it (clocked), and holds it until its last write, but
	// across a provider request (outside), so no other write can raise the
	// floor between a reading and the write or check that uses it. The
	// lock order is ops, then the envelope locks, then domains, then state;
	// an operation that needs two envelope locks (a registration naming a
	// predecessor) takes both in id order before domains (Register).
	domains sync.RWMutex
	// envelopes serializes the operations on one envelope.
	envelopes serial

	// Volatile process state, guarded by state.
	state      sync.Mutex
	chains     map[string]chainMemo
	generation int64
	down       bool
	// deferred is set while a policy disagreement holds back the
	// per-envelope startup checks and recovery.
	deferred bool
	handles  handles
	// floor is the witnessed clock floor, the witness's last_time, as this
	// process last read it or last saved it with a save the witness took
	// (witnessed); hasFloor is false while the witness holds none. Each request of the provider operation is
	// checked against it (sendClock), never against the store's copy.
	floor    time.Time
	hasFloor bool
}

// New starts a process on the domains as they are. The first process of a
// new broker runs on the generation its witness was created with; every
// later process takes a new one through Restart.
func New(deps Deps) *Broker {
	if deps.Monotonic == nil {
		deps.Monotonic = time.Now
	}
	b := &Broker{deps: deps}
	b.handles.reset()
	v, err := b.load()
	if err != nil {
		b.down = true
		return b
	}
	b.generation = v.Witness.Generation
	b.resetFloor(v.Witness.LastTime)
	return b
}

// view is one reading of both domains.
type view struct {
	Store   *StoreDoc
	Witness *WitnessDoc
}

// load rechecks the halt fence after a request acquires its locks.
func (b *Broker) load() (view, error) {
	if b.Down() {
		return view{}, errDown
	}
	return b.loadDomains()
}

// Startup reads the durable domains while the broker is down.
func (b *Broker) loadDomains() (view, error) {
	sw, err := b.deps.Store.LoadStore()
	if err != nil {
		return view{}, err
	}
	ww, err := b.deps.Witness.LoadWitness()
	if err != nil {
		return view{}, err
	}
	s, err := ParseStore(sw)
	if err != nil {
		return view{}, err
	}
	w, err := ParseWitness(ww)
	if err != nil {
		return view{}, err
	}
	b.witnessed(w.LastTime)
	return view{s, w}, nil
}

// witnessed raises the floor this process knows to last, the witness's
// last_time as just read, or as a witness save that succeeded carries it.
// It is raised only once the witness took the save: a save still out, or
// one that failed, leaves the floor where the witness last confirmed it, so
// no request is refused against a time the witness may never hold. A save
// that fails takes the broker down (halt), and every request then answers
// errDown before it looks at the floor. The known floor never goes down but
// at a startup (resetFloor).
func (b *Broker) witnessed(last *string) {
	if last == nil {
		return
	}
	t, err := ParseTime(*last)
	if err != nil {
		return
	}
	b.state.Lock()
	defer b.state.Unlock()
	if !b.hasFloor || t.After(b.floor) {
		b.floor, b.hasFloor = t, true
	}
}

// resetFloor sets the floor this process knows to last, the witness's
// last_time as a startup found it: a restored witness may hold an earlier
// one, and the witness alone decides.
func (b *Broker) resetFloor(last *string) {
	b.state.Lock()
	b.floor, b.hasFloor = time.Time{}, false
	b.state.Unlock()
	b.witnessed(last)
}

// sendClockLocked reads the provider clock with state held by the caller. It
// answers errDown once the broker is down, and errBehindFloor for a reading
// earlier than the witnessed clock floor (or not a time): the witness's
// last_time as this process last read it or saved it with a save the
// witness took, global to every envelope, never the store's copy or a
// reading the operation saved. The operation holds the write lock
// (clocked), so no write is out while it reads and every write that raised
// the floor was made at an earlier reading; it reads under the lock that
// guards the down state and the floor too, so a halt recorded before it
// stops the request.
func (b *Broker) sendClockLocked() (string, error) {
	if b.down {
		return "", errDown
	}
	now := b.now()
	t, err := ParseTime(now)
	if err != nil || (b.hasFloor && t.Before(b.floor)) {
		return now, errBehindFloor
	}
	return now, nil
}

func (b *Broker) now() string { return b.deps.Clock.Now() }

// clocked takes the write lock, which orders the witnessed writes, and reads
// the clock under it; unlock lets the lock go. An operation that writes, or
// that checks the clock floor before it writes, starts with it and holds it
// to its last write: its gate, its writes and the times its receipts carry
// are judged against a floor no other write can raise meanwhile, so a
// clock that moves forward is never behind the floor, and one that is
// behind it moved back. Every later reading of the operation is taken under
// the lock too (sendClock, and the writes after a provider request).
func (b *Broker) clocked() (now string, unlock func()) {
	b.domains.Lock()
	return b.now(), b.domains.Unlock
}

// outside runs a provider request without the write lock and takes the
// lock back before it returns, also when f panics (a crash). Another
// envelope may write meanwhile, so the caller reads the clock again for
// what it writes next.
func (b *Broker) outside(f func()) {
	b.domains.Unlock()
	defer b.domains.Lock()
	f()
}

// errUnordered is a write called without the write lock: a programming
// error, refused with nothing written (it answers BROKER_DOWN).
var errUnordered = errors.New("rbstate: a write was called without the write lock; nothing was written")

// ordered refuses a write whose caller does not hold the write lock
// (errUnordered). The lock can be taken only when no one holds it, so a
// write called outside every operation is refused; it is a guard against a
// write path that skipped clocked, not a proof of ownership.
func (b *Broker) ordered() error {
	if b.domains.TryLock() {
		b.domains.Unlock()
		return errUnordered
	}
	return nil
}

// Generation is the process's instance generation.
func (b *Broker) Generation() int64 {
	b.state.Lock()
	defer b.state.Unlock()
	return b.generation
}

// Down tells whether the broker serves nothing: a startup was refused, the
// domains could not be read, a write failed once it had sent its first
// witness save (halt), or the process crashed.
func (b *Broker) Down() bool {
	b.state.Lock()
	defer b.state.Unlock()
	return b.down
}

// WhileServing runs a socket's first reply write or credential-store write
// under the halt fence. The callback must not call back into the broker.
func (b *Broker) WhileServing(write func()) bool {
	b.state.Lock()
	defer b.state.Unlock()
	if b.down {
		return false
	}
	write()
	return true
}

// begin starts an operation: it holds off a startup until the operation
// ends, and answers BROKER_DOWN while the broker is down.
func (b *Broker) begin() (end func(*Answer), refused *Answer) {
	b.ops.RLock()
	if b.Down() {
		b.ops.RUnlock()
		a := Refuse(rbrecord.BrokerDown)
		return nil, &a
	}
	return func(result *Answer) {
		// A halt during parsing or a read also fences the outgoing answer.
		if b.Down() && (result.Code == nil || *result.Code != rbrecord.BrokerDown) {
			*result = Refuse(rbrecord.BrokerDown)
		}
		b.ops.RUnlock()
	}, nil
}

// Serialize holds the lock of one envelope; it returns the unlock.
func (b *Broker) Serialize(id string) func() { return b.envelopes.lock(id) }

// Crash ends the process at an interruption: its volatile state is gone and
// it serves nothing until a startup.
func (b *Broker) Crash() {
	b.state.Lock()
	defer b.state.Unlock()
	b.down = true
	b.deferred = false
	b.chains = nil
	b.handles.reset()
}

// Restart starts the process up from the domains as they are (formats.md
// section 7.4, "Startup and instance identity"). It serves nothing until its
// own recovery is complete. In order:
//  1. it takes a new, non-repeating instance generation from the witness;
//  2. a clock behind the witnessed floor answers CLOCK_ROLLBACK and leaves
//     the broker down, having changed nothing but the generation;
//  3. a policy disagreement defers the per-envelope checks and recovery
//     until a step restores agreement: only the witnessed quarantines stay
//     in force (vector 70c), the copies are rewritten from the witness and
//     fenced is recomputed, and the answer is recovered STORE_STALE;
//  4. otherwise it runs the per-envelope checks and recovery, which also
//     rewrite the copies and fenced (startupChecks, startup.go);
//  5. it writes the witness and then the store, in the three steps of a
//     write when recovery appended receipts (commitStartup,
//     recover_attempt.go).
//
// It answers recovered, with the recovery receipts it appended, and with
// code QUARANTINED when an envelope is left fenced or frozen. A startup that
// cannot finish writes nothing beyond the generation and serves nothing.
func (b *Broker) Restart() Answer {
	b.ops.Lock()
	defer b.ops.Unlock()
	b.state.Lock()
	b.down, b.deferred = true, false
	b.chains = nil
	b.handles.reset()
	b.state.Unlock()

	now, unlock := b.clocked()
	defer unlock()
	v, err := b.loadDomains()
	if err != nil {
		return failed(err)
	}
	v.Witness.Generation++
	if err := b.saveWitness(v.Witness); err != nil {
		return failed(err)
	}
	b.state.Lock()
	b.generation = v.Witness.Generation
	b.state.Unlock()
	b.resetFloor(v.Witness.LastTime)
	if Behind(v.Witness, now) {
		return Refuse(rbrecord.ClockRollback)
	}
	agrees := PolicyAgrees(v.Store, v.Witness)
	var r startupResult
	if agrees {
		if r, err = b.startupChecks(v.Store, v.Witness, now); err != nil {
			return unbuilt(err)
		}
	} else {
		RewriteCopies(v.Store, v.Witness)
	}
	if err := b.commitStartup(v.Store, v.Witness, now, r); err != nil {
		return failed(err)
	}
	a := answer("recovered")
	a.Receipts = append(a.Receipts, r.receipts...)
	switch {
	case !agrees:
		a.Code = ptrTo(rbrecord.StoreStale)
	case r.frozen:
		a.Code = ptrTo(rbrecord.Quarantined)
	}
	b.state.Lock()
	b.down, b.deferred = false, !agrees
	b.state.Unlock()
	return a
}

// saveDomains writes the witness and then the store (saveDomainsWire).
func (b *Broker) saveDomains(s *StoreDoc, w *WitnessDoc) error {
	witness, err := w.Encode()
	if err != nil {
		return err
	}
	store, err := s.Encode()
	if err != nil {
		return err
	}
	return b.saveDomainsWire(w.LastTime, witness, store)
}

// saveDomainsWire saves the encoded witness, with the clock floor last, and
// then the encoded store. Once the witness save is sent, any failure takes
// the broker down (halt); the floor this process knows is raised to last
// only once the witness took the save (witnessed).
func (b *Broker) saveDomainsWire(last *string, witness, store []byte) error {
	if err := b.deps.Witness.SaveWitness(witness, Evidence{}); err != nil {
		return b.halt(err)
	}
	b.witnessed(last)
	if err := b.deps.Store.SaveStore(store); err != nil {
		return b.halt(err)
	}
	return nil
}

// halt takes the broker down when a write fails once it has sent its first
// witness save: that save, a later store save or witness save, or only the
// answer to one of them. The domains may then hold anything between the
// write's first step and its last: a prepared summary, a pending release or
// a successor's binding the store never got, or a store the witness never
// marked committed. Only a startup resolves those (startup.go check,
// resolvePending), so the broker serves nothing until Restart, as after a
// crash at the same boundary. A broker that went on serving would carry the
// prepared summary into its next write on the envelope as the previous one
// (CommitEnvelope), which the witness refuses, and every later write there
// would fail. The error halt returns answers BROKER_DOWN (refusedBy).
func (b *Broker) halt(err error) error {
	b.state.Lock()
	b.down = true
	b.state.Unlock()
	return &halted{err}
}

// halted is the error of a write that took the broker down (halt).
type halted struct{ err error }

func (h *halted) Error() string {
	return "rbstate: a write failed after its witness save; down: " + h.err.Error()
}
func (h *halted) Unwrap() error { return h.err }

// unbuilt answers a startup that could not finish: NotImplemented for checks
// a later row builds, BROKER_DOWN for a domain it could not read or write.
func unbuilt(err error) Answer {
	if !errors.Is(err, ErrNotImplemented) {
		return failed(err)
	}
	a := Refuse(NotImplemented)
	a.Err = err
	return a
}

// beginPolicy starts an operation that changes the policy (a qualification
// or an operator change). It runs alone, as a startup does: the policy
// decides every other operation, and its step may resume a deferred startup.
// It answers BROKER_DOWN while the broker is down.
func (b *Broker) beginPolicy() (end func(), refused *Answer) {
	b.ops.Lock()
	if b.Down() {
		b.ops.Unlock()
		a := Refuse(rbrecord.BrokerDown)
		return nil, &a
	}
	return b.ops.Unlock, nil
}

// resume finishes a policy step that restored agreement (section 1). When a
// startup deferred its per-envelope checks and recovery, they run now, in the
// same operation and after its clock check, at the step's clock, and their
// decisions are written (commitStartup); ok is answered once they complete,
// carrying the recovery receipts they appended (vectors 69d, 69p). A broker
// that cannot finish them serves nothing, as a startup that cannot. The
// caller holds the operation lock alone (beginPolicy).
func (b *Broker) resume(ok Answer) Answer {
	if !b.Deferred() {
		return ok
	}
	now, unlock := b.clocked()
	defer unlock()
	v, err := b.load()
	var r startupResult
	if err == nil {
		if r, err = b.startupChecks(v.Store, v.Witness, now); err == nil {
			err = b.commitStartup(v.Store, v.Witness, now, r)
		}
	}
	b.state.Lock()
	defer b.state.Unlock()
	b.deferred = false
	if err != nil {
		b.down = true
		return unbuilt(err)
	}
	ok.Receipts = append(ok.Receipts, r.receipts...)
	return ok
}

// Deferred tells whether a policy disagreement holds back the startup checks.
func (b *Broker) Deferred() bool {
	b.state.Lock()
	defer b.state.Unlock()
	return b.deferred
}

func (b *Broker) saveWitness(w *WitnessDoc) error {
	wire, err := w.Encode()
	if err != nil {
		return err
	}
	if err := b.deps.Witness.SaveWitness(wire, Evidence{}); err != nil {
		return err
	}
	b.witnessed(w.LastTime)
	return nil
}
