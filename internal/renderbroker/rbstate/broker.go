// Package rbstate is the render broker's state core: the typed store and
// witness domains, the three-step write, the authority rule, the clock floor,
// the down state, the instance generation and its deferred-operation
// handles, the slot-key lookup and the startup skeleton (formats.md sections
// 1, 7.4 and 9). Operations later rows build answer NotImplemented.
//
// The core imports only the standard library and its sibling packages, and
// makes no file, network or process calls: the domains, the clock, the
// signer and the crash boundaries come in through Deps.
package rbstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"sync"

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
	SaveWitness([]byte) error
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
	// domains guards one read-change-write of the documents.
	domains sync.Mutex
	// envelopes serializes the operations on one envelope.
	envelopes serial

	// Volatile process state, guarded by state.
	state      sync.Mutex
	generation int64
	down       bool
	// deferred is set while a policy disagreement holds back the
	// per-envelope startup checks and recovery.
	deferred bool
	handles  handles
}

// New starts a process on the domains as they are. The first process of a
// new broker runs on the generation its witness was created with; every
// later process takes a new one through Restart.
func New(deps Deps) *Broker {
	b := &Broker{deps: deps}
	b.handles.reset()
	v, err := b.load()
	if err != nil {
		b.down = true
		return b
	}
	b.generation = v.Witness.Generation
	return b
}

// view is one reading of both domains.
type view struct {
	Store   *StoreDoc
	Witness *WitnessDoc
}

func (b *Broker) load() (view, error) {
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
	return view{s, w}, nil
}

func (b *Broker) now() string { return b.deps.Clock.Now() }

// Generation is the process's instance generation.
func (b *Broker) Generation() int64 {
	b.state.Lock()
	defer b.state.Unlock()
	return b.generation
}

// Down tells whether the broker serves nothing: a startup was refused, the
// domains could not be read, or the process crashed.
func (b *Broker) Down() bool {
	b.state.Lock()
	defer b.state.Unlock()
	return b.down
}

// begin starts an operation: it holds off a startup until the operation
// ends, and answers BROKER_DOWN while the broker is down.
func (b *Broker) begin() (end func(), refused *Answer) {
	b.ops.RLock()
	if b.Down() {
		b.ops.RUnlock()
		a := Refuse(rbrecord.BrokerDown)
		return nil, &a
	}
	return b.ops.RUnlock, nil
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
	b.handles.reset()
}

// Restart starts the process up from the domains as they are (formats.md
// section 7.4, "Startup and instance identity"). In order:
//  1. it takes a new, non-repeating instance generation from the witness;
//  2. a clock behind the witnessed floor answers CLOCK_ROLLBACK and leaves
//     the broker down, having changed nothing but the generation;
//  3. it rewrites the store's copies of the witness and recomputes fenced;
//  4. a policy disagreement answers recovered STORE_STALE and defers the
//     per-envelope checks and recovery until a step restores agreement;
//  5. otherwise it runs the per-envelope checks and recovery.
func (b *Broker) Restart() Answer {
	b.ops.Lock()
	defer b.ops.Unlock()
	b.state.Lock()
	b.down, b.deferred = true, false
	b.handles.reset()
	b.state.Unlock()

	b.domains.Lock()
	defer b.domains.Unlock()
	now := b.now()
	v, err := b.load()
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
	if Behind(v.Witness, now) {
		return Refuse(rbrecord.ClockRollback)
	}
	agrees := PolicyAgrees(v.Store, v.Witness)
	if agrees {
		if err := b.startupChecks(v.Store, v.Witness); err != nil {
			return unbuilt(err)
		}
	}
	RewriteCopies(v.Store, v.Witness)
	if err := b.saveStore(v.Store); err != nil {
		return failed(err)
	}
	a := answer("recovered")
	if !agrees {
		code := rbrecord.StoreStale
		a.Code = &code
	}
	b.state.Lock()
	b.down, b.deferred = false, !agrees
	b.state.Unlock()
	return a
}

// startupChecks runs the per-envelope checks of section 7.4 and the recovery
// of section 7.3 on domains whose policy agrees with the witness: at a
// startup, or in the operation whose policy step restores agreement after a
// startup deferred them (section 1). The caller holds the domains lock and
// the operation lock alone. Later rows build them. Until then a broker with
// envelopes answers ErrNotImplemented and serves nothing rather than skip
// them.
func (b *Broker) startupChecks(s *StoreDoc, w *WitnessDoc) error {
	if len(envelopeIDs(s, w)) > 0 {
		return fmt.Errorf("rbstate: startup checks and recovery: %w", ErrNotImplemented)
	}
	return nil
}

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
// same operation and after its clock check, and ok is answered once they
// complete. A broker that cannot finish them serves nothing, as a startup
// that cannot. The caller holds the operation lock alone (beginPolicy).
func (b *Broker) resume(ok Answer) Answer {
	if !b.Deferred() {
		return ok
	}
	b.domains.Lock()
	defer b.domains.Unlock()
	v, err := b.load()
	if err == nil {
		err = b.startupChecks(v.Store, v.Witness)
	}
	b.state.Lock()
	defer b.state.Unlock()
	b.deferred = false
	if err != nil {
		b.down = true
		return unbuilt(err)
	}
	return ok
}

// Deferred tells whether a policy disagreement holds back the startup checks.
func (b *Broker) Deferred() bool {
	b.state.Lock()
	defer b.state.Unlock()
	return b.deferred
}

func (b *Broker) saveStore(s *StoreDoc) error {
	wire, err := s.Encode()
	if err != nil {
		return err
	}
	return b.deps.Store.SaveStore(wire)
}

func (b *Broker) saveWitness(w *WitnessDoc) error {
	wire, err := w.Encode()
	if err != nil {
		return err
	}
	return b.deps.Witness.SaveWitness(wire)
}
