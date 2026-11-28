// Package effectlog is the holder's durable table of consumed effect IDs
// (fence gap 13, the holder half of deduplication). It is socket-free: a
// caller hands it an effect ID and it answers whether that ID may start a
// PTY write, and keeps the answer across a crash. Nothing here writes to a
// PTY or touches a socket.
//
// # The rule it enforces
//
// An effect ID is consumed, durably, before the holder's first PTY write for
// that effect. [Log.Consume] returns a [Claim] only to the one caller that
// wins the insert. Every later consume of the same ID in the same epoch is
// refused with a [ConsumedError] that carries the earlier [Entry], and so the
// earlier [Outcome]. A restarted holder, a replayed frame and a second
// daemon retry all meet that refusal. A consumed ID with no proved outcome
// stays [OutcomeConsumed] (uncertain) across restart and is never started
// again by this package: only an explicit, later operator decision may
// settle it, through the same transition table.
//
// Paste and Enter are two writes bound to one ID. The winner records
// [Claim.Pasted] after the paste and calls [Claim.BeforeEnter] immediately
// before the Enter, which rechecks durable state (the entry is still in the
// pasted state), the epoch and the freeze flag. A refused recheck is followed
// by [Claim.Suppressed], which keeps the partial outcome. Enter has no ID of
// its own and cannot be consumed apart from its paste.
//
// # What a crash can leave
//
// Consume is durable when it returns: one record is written, the file is
// fsynced, and only then is a Claim returned. The cuts are therefore:
//
//   - before the record is durable: the ID is absent after restart, and no
//     PTY write happened, because the caller writes only after Consume
//     returns. Consuming it again is correct.
//   - after the record is durable and before the PTY write: the ID is
//     consumed with outcome [OutcomeConsumed]. After restart it is refused, so
//     zero writes happen. That is a valid result: it is the uncertain case.
//   - after the PTY write and before an outcome record: the same record,
//     the same refusal. The outcome stays uncertain; this package cannot tell
//     the two cuts apart, and does not try to.
//
// # Files, retention and bounds
//
// The log is one file, effects.v1.log, in an existing private (0700,
// caller-owned) directory; Create publishes it atomically (a temporary file
// is written, fsynced and hard-linked into place, then the directory is
// fsynced) and Open refuses a missing file, so storage that vanished is never
// silently replaced by an empty one. Ancestors of the directory must be
// trusted and are not walked as links; the final component is opened without
// following a symlink. An advisory lock on the directory admits one holder at
// a time ([ErrOwned]).
//
// Each line is a CRC-32 (8 hex digits), a space, one JSON record and a newline.
// The first line is a header (format version, a random store identity and the
// epoch floor). A consume record binds the ID to a 32-byte digest of the exact
// request. An outcome record moves an entry along the transition table. The
// store identity lets a caller that pinned it detect a restored older copy.
//
// Retention is one explicit rule. Entries are kept per epoch. While an
// epoch is current, no entry of it is ever forgotten: the table holds at most
// [Options.MaxEntries] of them, and the consume that would exceed the bound is
// refused with [ErrFull] rather than evicting an ID. The only forgetting is the
// advance to a higher epoch, which first rewrites the file, atomically, with
// the new epoch as its floor and no entries; from then on any consume for a
// lower epoch is refused ([ErrStaleEpoch]), so a forgotten ID can never be
// replayed. The epoch must come from the authenticated launch identity of the
// holder, never from a request body. An entry has at most three records, so
// the file is bounded by the header plus three lines per entry.
//
// # Torn or corrupt tail
//
// A final line without its newline is a torn write: its Consume never
// returned, so nothing was written to the PTY for it. Open truncates it,
// syncs, and reports the count in [Info.RecoveredBytes]. A lost outcome
// record leaves the earlier, more uncertain outcome, which is the safe side.
// Anything else (a bad checksum or record anywhere, including a complete last
// line, a missing header, an epoch that goes down, a duplicate ID, an
// outcome for an unknown ID, an illegal transition, or a file larger than the
// bound) makes Open refuse with [ErrCorrupt]. The file is not repaired: a
// missing consumed ID is never proof of absence.
//
// Any failed write, sync or rename makes the Log broken ([ErrBroken]): every
// later call refuses, and a reopen replays what the file proves.
package effectlog

import (
	"errors"
	"fmt"
	"sync"
)

// Size limits.
const (
	// MaxIDLen is the longest effect ID, in bytes.
	MaxIDLen = 128
	// DefaultMaxEntries is the entry bound of an epoch when Options leaves it zero.
	DefaultMaxEntries = 16384
	// MinMaxEntries and MaxMaxEntries bound Options.MaxEntries.
	MinMaxEntries = 16
	MaxMaxEntries = 1 << 20
)

// Sentinel errors. Use errors.Is.
var (
	// ErrConsumed is the refusal of a second consume. The error is a
	// *ConsumedError and carries the earlier entry.
	ErrConsumed = errors.New("effectlog: effect ID already consumed")
	// ErrConflict means the second consume used a different request digest. It
	// is also an ErrConsumed.
	ErrConflict = errors.New("effectlog: effect ID reused with a different request")
	// ErrStaleEpoch means the epoch is below the log's current one.
	ErrStaleEpoch = errors.New("effectlog: stale epoch")
	// ErrFull means the current epoch already holds MaxEntries IDs. No ID is evicted.
	ErrFull = errors.New("effectlog: table full for this epoch")
	// ErrFrozen means new work and Enter are refused after Freeze.
	ErrFrozen = errors.New("effectlog: frozen")
	// ErrEnterRefused means the recheck before Enter failed.
	ErrEnterRefused = errors.New("effectlog: Enter refused")
	// ErrBadTransition means an outcome may not follow the recorded one.
	ErrBadTransition = errors.New("effectlog: outcome not allowed after the recorded one")
	// ErrCorrupt means the file cannot be trusted. It is not repaired.
	ErrCorrupt = errors.New("effectlog: corrupt log")
	// ErrBroken means an earlier I/O failure; reopen the log.
	ErrBroken = errors.New("effectlog: log broken by an earlier failure")
	// ErrClosed means the log is closed.
	ErrClosed = errors.New("effectlog: closed")
	// ErrOwned means another handle holds the directory lock.
	ErrOwned = errors.New("effectlog: directory already owned")
	// ErrInvalid means an argument is out of range.
	ErrInvalid = errors.New("effectlog: invalid argument")
)

// Outcome is what is durably known about an effect.
type Outcome string

// The outcomes. OutcomeConsumed is the uncertain one: the ID is spent and no
// proof of what reached the PTY exists.
const (
	OutcomeConsumed   Outcome = "consumed"    // spent; nothing proved
	OutcomePasted     Outcome = "pasted"      // the paste was written; Enter is not
	OutcomeDelivered  Outcome = "delivered"   // paste and Enter were written
	OutcomeNotWritten Outcome = "not-written" // proved: no byte reached the PTY
	OutcomePartial    Outcome = "partial"     // some bytes may have reached the PTY
	OutcomeSuppressed Outcome = "suppressed"  // pasted; Enter withheld on purpose
)

// Terminal reports whether no outcome may follow o.
func (o Outcome) Terminal() bool {
	return o == OutcomeDelivered || o == OutcomeNotWritten || o == OutcomePartial || o == OutcomeSuppressed
}

var transitions = map[Outcome][]Outcome{
	OutcomeConsumed: {OutcomePasted, OutcomeNotWritten, OutcomePartial, OutcomeDelivered},
	OutcomePasted:   {OutcomeDelivered, OutcomeSuppressed, OutcomePartial},
}

func allowed(from, to Outcome) bool {
	for _, t := range transitions[from] {
		if t == to {
			return true
		}
	}
	return false
}

func knownOutcome(o Outcome) bool {
	return o == OutcomeConsumed || o.Terminal() || o == OutcomePasted
}

// Digest binds an ID to the exact request, for example a SHA-256 of the
// canonical request and its payload. The zero Digest is refused.
type Digest [32]byte

// Entry is one consumed effect.
type Entry struct {
	Epoch   uint64
	ID      string
	Digest  Digest
	Outcome Outcome
}

// ConsumedError is the refusal of a second consume. Entry is the earlier one.
// Same is true when the digest matched (an exact duplicate) and false when the
// ID was reused with other content.
type ConsumedError struct {
	Entry Entry
	Same  bool
}

func (e *ConsumedError) Error() string {
	if e.Same {
		return fmt.Sprintf("effectlog: effect ID already consumed (earlier outcome %s)", e.Entry.Outcome)
	}
	return fmt.Sprintf("effectlog: effect ID reused with a different request (earlier outcome %s)", e.Entry.Outcome)
}

// Is makes errors.Is match ErrConsumed, and ErrConflict for a changed request.
func (e *ConsumedError) Is(target error) bool {
	return target == ErrConsumed || (target == ErrConflict && !e.Same)
}

// Options configures a Log. The zero value selects the defaults.
type Options struct {
	// MaxEntries bounds the IDs held for the current epoch. Default 16384;
	// MinMaxEntries..MaxMaxEntries.
	MaxEntries int
}

func (o Options) normalized() (Options, error) {
	if o.MaxEntries == 0 {
		o.MaxEntries = DefaultMaxEntries
	}
	if o.MaxEntries < MinMaxEntries || o.MaxEntries > MaxMaxEntries {
		return o, fmt.Errorf("%w: MaxEntries out of range", ErrInvalid)
	}
	return o, nil
}

// Info describes a log. It carries no entry.
type Info struct {
	StoreID        string // random identity written at Create; pin it to detect a restored copy
	Epoch          uint64 // the current epoch (the floor until a consume advances it)
	Entries        int    // IDs held for the current epoch
	Capacity       int    // MaxEntries
	RecoveredBytes int64  // bytes of a torn tail that Open truncated
	Frozen         bool
}

// Log is the consumed-ID table. It is safe for concurrent use. Create and
// Open return it; do not copy it.
type Log struct {
	mu      sync.Mutex
	store   *store
	opts    Options
	storeID string
	epoch   uint64
	entries map[string]*Entry
	order   []string // ids in consume order, for deterministic listing
	frozen  bool
	broken  bool
	closed  bool
	recov   int64
	fault   func(op string) error // test seam; nil in production
}

// Create makes a new log in dir, which must exist, be owned by the caller and
// have no group or other access. It refuses an existing log (os.ErrExist).
func Create(dir string, opts Options) (*Log, error) { return open(dir, opts, true, nil) }

// Open opens an existing log and replays it. It refuses a missing file
// (os.ErrNotExist) and a corrupt one ([ErrCorrupt]); it recovers only a torn
// tail, described in the package comment.
func Open(dir string, opts Options) (*Log, error) { return open(dir, opts, false, nil) }

// Info reports the log's state.
func (l *Log) Info() Info {
	l.mu.Lock()
	defer l.mu.Unlock()
	return Info{StoreID: l.storeID, Epoch: l.epoch, Entries: len(l.entries), Capacity: l.opts.MaxEntries, RecoveredBytes: l.recov, Frozen: l.frozen}
}

// Lookup returns the entry of an ID in the current epoch.
func (l *Log) Lookup(id string) (Entry, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.entries[id]
	if !ok {
		return Entry{}, false
	}
	return *e, true
}

// Unresolved lists, in consume order, the entries of the current epoch whose
// outcome is not terminal: the effects a freeze or a drain must still account
// for.
func (l *Log) Unresolved() []Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []Entry
	for _, id := range l.order {
		if e := l.entries[id]; !e.Outcome.Terminal() {
			out = append(out, *e)
		}
	}
	return out
}

// Freeze refuses new consumes and every later BeforeEnter, in this process.
// Outcomes of work already started can still be recorded, so a freeze after
// a paste keeps the partial outcome. It is not durable: the holder's own
// freeze state is the owner of that.
func (l *Log) Freeze() {
	l.mu.Lock()
	l.frozen = true
	l.mu.Unlock()
}

// Close releases the directory lock. It writes nothing and is idempotent.
func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	return l.store.close()
}

func (l *Log) usable() error {
	switch {
	case l.closed:
		return ErrClosed
	case l.broken:
		return ErrBroken
	}
	return nil
}

func (l *Log) hit(op string) error {
	if l.fault == nil {
		return nil
	}
	return l.fault(op)
}

// fail marks the log broken after an I/O failure whose effect on the file is
// not known, and returns the cause.
func (l *Log) fail(err error) error {
	l.broken = true
	return fmt.Errorf("%w: %w", ErrBroken, err)
}

// Consume spends id for epoch, durably, and returns the Claim of the one
// winner. The caller may write to the PTY only after Consume returns a Claim.
//
// A second consume returns a *ConsumedError holding the earlier entry; this
// holds while frozen too. epoch must be nonzero and not below the current one.
// A higher epoch first forgets every entry of the lower ones (see the package
// comment). id is 1..MaxIDLen bytes of [A-Za-z0-9._:-].
func (l *Log) Consume(epoch uint64, id string, digest Digest) (*Claim, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.usable(); err != nil {
		return nil, err
	}
	if epoch == 0 || !validID(id) || digest == (Digest{}) {
		return nil, ErrInvalid
	}
	if epoch < l.epoch {
		return nil, ErrStaleEpoch
	}
	if epoch == l.epoch {
		if e, ok := l.entries[id]; ok {
			return nil, &ConsumedError{Entry: *e, Same: e.Digest == digest}
		}
	}
	if l.frozen {
		return nil, ErrFrozen
	}
	if epoch > l.epoch {
		if err := l.advance(epoch); err != nil {
			return nil, err
		}
	}
	if len(l.entries) >= l.opts.MaxEntries {
		return nil, ErrFull
	}
	e := Entry{Epoch: epoch, ID: id, Digest: digest, Outcome: OutcomeConsumed}
	if err := l.append(encodeConsume(e), "consume"); err != nil {
		return nil, err
	}
	l.entries[id] = &e
	l.order = append(l.order, id)
	return &Claim{log: l, epoch: epoch, id: id}, nil
}

// advance forgets every entry of the lower epochs: it rewrites the file,
// atomically, with the new epoch as the floor and no entry.
func (l *Log) advance(epoch uint64) error {
	if err := l.store.compact(l.storeID, epoch, l.hit); err != nil {
		return l.fail(err)
	}
	l.epoch = epoch
	l.entries = make(map[string]*Entry)
	l.order = nil
	return nil
}

func (l *Log) append(line []byte, op string) error {
	if err := l.store.appendLine(line, op, l.hit); err != nil {
		return l.fail(err)
	}
	return nil
}

func (l *Log) transition(epoch uint64, id string, to Outcome) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.usable(); err != nil {
		return err
	}
	if epoch != l.epoch {
		return ErrStaleEpoch
	}
	e, ok := l.entries[id]
	if !ok {
		return ErrInvalid
	}
	if !allowed(e.Outcome, to) {
		return fmt.Errorf("%w: %s after %s", ErrBadTransition, to, e.Outcome)
	}
	if err := l.append(encodeOutcome(epoch, id, to), "outcome"); err != nil {
		return err
	}
	e.Outcome = to
	return nil
}

// Claim is the winner's handle on one consumed ID. It exists only in the
// process that won Consume; a restarted holder never has one.
type Claim struct {
	log   *Log
	epoch uint64
	id    string
}

// Entry returns the current durable state of the claim's effect.
func (c *Claim) Entry() Entry {
	e, _ := c.log.Lookup(c.id)
	return e
}

// Pasted records that the paste was written in full.
func (c *Claim) Pasted() error { return c.log.transition(c.epoch, c.id, OutcomePasted) }

// Delivered records that the Enter was written after the paste (or that the
// whole effect was written, for a single-write effect).
func (c *Claim) Delivered() error { return c.log.transition(c.epoch, c.id, OutcomeDelivered) }

// NotWritten records the proof that no byte reached the PTY.
func (c *Claim) NotWritten() error { return c.log.transition(c.epoch, c.id, OutcomeNotWritten) }

// Partial records that some bytes may have reached the PTY, for example after
// a write error part-way through the paste.
func (c *Claim) Partial() error { return c.log.transition(c.epoch, c.id, OutcomePartial) }

// Suppressed records that Enter was withheld after the paste.
func (c *Claim) Suppressed() error { return c.log.transition(c.epoch, c.id, OutcomeSuppressed) }

// BeforeEnter is the recheck the holder makes immediately before the Enter.
// It returns nil only when the log is usable and not frozen, the epoch is
// still current, and the entry's durable outcome is OutcomePasted. Otherwise
// it returns an error that is an ErrEnterRefused (and carries the cause); the
// caller then records Suppressed and writes nothing.
func (c *Claim) BeforeEnter() error {
	l := c.log
	l.mu.Lock()
	defer l.mu.Unlock()
	refuse := func(cause error) error { return fmt.Errorf("%w: %w", ErrEnterRefused, cause) }
	if err := l.usable(); err != nil {
		return refuse(err)
	}
	if l.frozen {
		return refuse(ErrFrozen)
	}
	if c.epoch != l.epoch {
		return refuse(ErrStaleEpoch)
	}
	e, ok := l.entries[c.id]
	if !ok || e.Outcome != OutcomePasted {
		return refuse(fmt.Errorf("outcome is not %s", OutcomePasted))
	}
	return nil
}

func validID(id string) bool {
	if id == "" || len(id) > MaxIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}
