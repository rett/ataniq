package seatauth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"
)

// The bounds of the challenges of the seat gate (docs/design/seat-gate.md,
// "The store").
const (
	// ChallengeLife is how long a challenge may be used, measured with the
	// clock's reading as [Config].Now gives it, monotonic part included, as
	// the pairing's times are.
	ChallengeLife = 5 * time.Minute
	// MaxDecisionChallenges is the most decision challenges outstanding at
	// once. A 33rd is refused [ErrChallengesFull], unless one expired or is
	// replaced.
	MaxDecisionChallenges = 32
	// MaxLoginChallenges is the most login challenges outstanding at once.
	// A login challenge is never refused for room: the oldest is dropped.
	MaxLoginChallenges = 16
)

// Kind is what a challenge is for.
type Kind uint8

const (
	// KindDecision is a challenge for one decision of the owner on the phone.
	KindDecision Kind = iota + 1
	// KindLogin is a challenge for a login of the phone.
	KindLogin
)

func (k Kind) String() string {
	if k == KindLogin {
		return "login"
	}
	return "decision"
}

// Entry is one outstanding challenge, in memory only.
type Entry struct {
	// ID is 16 lower-case hexadecimal digits, 8 bytes drawn at random. [Store.Add]
	// sets it.
	ID   string
	Kind Kind
	// Session is the gate session that asked for it: only a call of that
	// session finds it.
	Session string
	// Principal is the principal of the source that asked for it, "" for the
	// scratch owner channel: only a call of the same principal uses it.
	Principal string
	// Nonce is the daemon's 32 random bytes, and Challenge the digest the
	// phone signs.
	Nonce     []byte
	Challenge []byte
	// Ends is when it expires, as the clock read it (monotonic part included
	// when the clock has one); EndsWall is the wall reading the result shows.
	Ends     time.Time
	EndsWall time.Time
	// Credential (the display id), Subject and Project are a decision
	// challenge's: the credential it may be answered with, what the
	// decision is about (the card's pending id; this package never reads
	// it) and the card's project.
	Credential string
	Subject    string
	Project    string
	// order counts the entries in the order they were added.
	order uint64
}

// expired reports whether the entry is expired at now: at its expiry it is.
func (e *Entry) expired(now time.Time) bool { return !now.Before(e.Ends) }

// Store holds the outstanding challenges of the seat gate. It is an [Auth]'s
// (or its owner's), so a restart, which makes a new one, drops every one: the
// owner taps again. It is safe for concurrent use; its one lock takes no other
// and is held across no call out but the log's.
type Store struct {
	mu      sync.Mutex
	rand    io.Reader
	entries map[string]*Entry
	next    uint64
	// log receives one line for each entry that expires or is dropped,
	// without anything of the entry but its kind and session.
	log func(line string)
}

// NewStore makes an empty store. r is the random source of the ids and nonces,
// crypto/rand when nil; log, when set, gets the lines above.
func NewStore(r io.Reader, log func(string)) *Store {
	if r == nil {
		r = rand.Reader
	}
	if log == nil {
		log = func(string) {}
	}
	return &Store{rand: r, entries: make(map[string]*Entry), log: log}
}

// maxIDDraws bounds how often an id is drawn again because the store holds
// it already. With 8 random bytes and at most 48 entries a second draw is
// already unlikely; a source that keeps giving the same bytes is broken.
const maxIDDraws = 8

// DrawNonce draws a nonce of n bytes from the store's source.
func (c *Store) DrawNonce(n int) ([]byte, error) {
	b := make([]byte, n)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := io.ReadFull(c.rand, b); err != nil {
		return nil, errRandom
	}
	return b, nil
}

// drawID draws an id the store does not hold; c.mu is held.
func (c *Store) drawID() (string, error) {
	var b [8]byte
	for i := 0; i < maxIDDraws; i++ {
		if _, err := io.ReadFull(c.rand, b[:]); err != nil {
			return "", errRandom
		}
		id := hex.EncodeToString(b[:])
		if _, taken := c.entries[id]; !taken {
			return id, nil
		}
	}
	return "", errRandom
}

// dropExpired drops the entries that are expired at now; c.mu is held.
func (c *Store) dropExpired(now time.Time) {
	for id, e := range c.entries {
		if e.expired(now) {
			delete(c.entries, id)
			c.log("a " + e.Kind.String() + " challenge of gate session " + e.Session + " expired unused")
		}
	}
}

// count returns how many entries of a kind the store holds; c.mu is held.
func (c *Store) count(k Kind) int {
	n := 0
	for _, e := range c.entries {
		if e.Kind == k {
			n++
		}
	}
	return n
}

// Add puts e in the store under a fresh id, which it sets, after the expired
// entries are dropped. A decision entry replaces, and burns, an entry of the
// same session, credential and subject, and is refused [ErrChallengesFull]
// when [MaxDecisionChallenges] remain; a login entry drops the oldest login
// entry when [MaxLoginChallenges] remain.
func (c *Store) Add(e *Entry, now time.Time) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropExpired(now)
	switch e.Kind {
	case KindDecision:
		for id, o := range c.entries {
			if o.Kind == KindDecision && o.Session == e.Session && o.Credential == e.Credential && o.Subject == e.Subject {
				delete(c.entries, id)
				c.log("a decision challenge of gate session " + o.Session + " was replaced by a new one for the same card and credential")
			}
		}
		if c.count(KindDecision) >= MaxDecisionChallenges {
			return ErrChallengesFull
		}
	case KindLogin:
		for c.count(KindLogin) >= MaxLoginChallenges {
			var oldest *Entry
			for _, o := range c.entries {
				if o.Kind == KindLogin && (oldest == nil || o.order < oldest.order) {
					oldest = o
				}
			}
			delete(c.entries, oldest.ID)
			c.log("the oldest login challenge, of gate session " + oldest.Session + ", was dropped to make room")
		}
	default:
		return errors.New("seatauth: a challenge of no kind")
	}
	id, err := c.drawID()
	if err != nil {
		return err
	}
	c.next++
	e.ID, e.order = id, c.next
	c.entries[id] = e
	return nil
}

// Take takes the entry of this id, kind and session out of the store, in one
// step under the store's lock, so that of two calls with one id only one has
// it. An entry of another kind or session is not found and stays where it is.
// The entry found is burnt whatever comes next; one that is expired is burnt
// and answered [ErrChallengeStale], as is an id no entry has.
func (c *Store) Take(id string, k Kind, session string, now time.Time) (*Entry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[id]
	if !ok || e.Kind != k || e.Session != session {
		return nil, ErrChallengeStale
	}
	delete(c.entries, id)
	if e.expired(now) {
		c.log("a " + e.Kind.String() + " challenge of gate session " + e.Session + " was used after it expired")
		return nil, ErrChallengeStale
	}
	return e, nil
}

// Len returns how many entries of a kind the store holds now, the expired ones
// included until something drops them. It is for the tests.
func (c *Store) Len(k Kind) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.count(k)
}
