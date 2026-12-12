package anchor

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

// DefaultCapacity admits ten years of 48 advances a day across all slots.
// It is frozen for existing stores. Each journal frame pins the capacity,
// so changing the default makes those stores fail to open as damaged.
const DefaultCapacity = 10 * 365 * 48

var (
	ErrBroken     = errors.New("anchor store broken: storage failure, reopen required")
	ErrClosed     = errors.New("anchor: store closed")
	ErrEnrolled   = errors.New("anchor: key was already enrolled")
	ErrUnknownKey = errors.New("anchor: unknown or retired key")
)

// Config pins one activation epoch and authority signing key. Zero Capacity
// selects DefaultCapacity. The same configuration is required on reopen.
type Config struct {
	Authority ed25519.PrivateKey
	Epoch     uint64
	Capacity  int
}

type Status struct {
	Mark       Mark
	Generation int64
	Time       string
	Count      uint64
	Retired    bool
	Broken     bool `json:",omitempty"` // Store-wide failure. Slot fields are unavailable.
}

type slot struct {
	Status
	pub             ed25519.PublicKey
	record, receipt []byte
}

type operation struct {
	Kind    string            `json:"kind"`
	KeyID   string            `json:"key_id"`
	Public  ed25519.PublicKey `json:"public,omitempty"`
	Record  json.RawMessage   `json:"record,omitempty"`
	Receipt json.RawMessage   `json:"receipt,omitempty"`
}

type journal interface {
	append(operation, uint64) error
	close() error
}

type Store struct {
	mu      sync.Mutex
	cfg     Config
	pub     ed25519.PublicKey
	slots   map[string]*slot
	seq     uint64
	count   int
	log     journal
	stopped error
}

func NewMemory(cfg Config) (*Store, error) {
	if cfg.Epoch == 0 || cfg.Capacity < 0 {
		return nil, ErrMalformed
	}
	if len(cfg.Authority) != ed25519.PrivateKeySize || !cfg.Authority.Equal(ed25519.NewKeyFromSeed(cfg.Authority.Seed())) {
		return nil, rbsig.ErrKey
	}
	cfg.Authority = bytes.Clone(cfg.Authority)
	if cfg.Capacity == 0 {
		cfg.Capacity = DefaultCapacity
	}
	return &Store{cfg: cfg, pub: cfg.Authority.Public().(ed25519.PublicKey), slots: make(map[string]*slot)}, nil
}

func (s *Store) sign(b []byte) (rbsig.EdSignature, error) {
	return rbsig.SignEd25519(s.cfg.Authority, b)
}

func (s *Store) Enroll(pub ed25519.PublicKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return s.stopped
	}
	id, err := rbsig.KeyID(pub)
	if err != nil {
		return err
	}
	if s.slots[id] != nil {
		return ErrEnrolled
	}
	return s.commit(operation{Kind: "enroll", KeyID: id, Public: bytes.Clone(pub)}, Record{})
}

func (s *Store) Retire(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return s.stopped
	}
	if sl := s.slots[id]; sl == nil || sl.Retired {
		return ErrUnknownKey
	}
	return s.commit(operation{Kind: "retire", KeyID: id}, Record{})
}

func (s *Store) Status(id string) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return Status{}, s.stopped
	}
	sl := s.slots[id]
	if sl == nil {
		return Status{}, ErrUnknownKey
	}
	return sl.Status, nil
}

func (s *Store) Read(id string, nonce Challenge) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, s.stopped
	}
	if !validKeyID(id) {
		return nil, ErrMalformed
	}
	a := readAnswer{Format: readFormat, Epoch: s.cfg.Epoch, BrokerKeyID: id, Challenge: hex.EncodeToString(nonce[:])}
	sl := s.slots[id]
	switch {
	case nonce == (Challenge{}):
		a.Format, a.Reason = refusalFormat, Malformed
	case sl == nil || sl.Retired:
		a.Format, a.Reason = refusalFormat, UnknownKey
	default:
		a.Record = sl.record
	}
	return sign(&a, &a.Signature, s.sign)
}

// classify authenticates before comparing positions. A successful exact
// repeat is identified by the caller after authentication and before capacity.
func (s *Store) classify(wire []byte) (Record, *slot, Code) {
	var r Record
	if decode(wire, &r) != nil || !r.valid() || r.Signature == nil {
		return r, nil, Malformed
	}
	sl := s.slots[r.BrokerKeyID]
	if sl == nil || sl.Retired {
		return r, nil, UnknownKey
	}
	if r.Epoch != s.cfg.Epoch || r.Signature.KeyID != r.BrokerKeyID || verify(sl.pub, wire, r.Signature) != nil {
		return r, nil, Malformed
	}
	switch {
	case bytes.Equal(wire, sl.record):
		return r, sl, ""
	case r.Seq < sl.Mark.Seq || r.Generation < sl.Generation:
		return r, sl, Behind
	case r.Seq == sl.Mark.Seq || (r.Previous == nil) != (sl.Count == 0) || r.Previous != nil && *r.Previous != sl.Mark:
		return r, sl, Conflict
	case s.count >= s.cfg.Capacity:
		return r, sl, Capacity
	default:
		return r, sl, ""
	}
}

func (s *Store) Advance(wire []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped != nil {
		return nil, s.stopped
	}
	r, sl, reason := s.classify(wire)
	if reason == "" && bytes.Equal(wire, sl.record) {
		return bytes.Clone(sl.receipt), nil
	}
	a := AdvanceAnswer{Format: refusalFormat, Epoch: s.cfg.Epoch, RecordDigest: rbjson.ByteDigest(wire), Reason: reason}
	if reason == "" {
		a.Format, a.StoreSeq = receiptFormat, s.seq+1
	}
	answer, err := sign(&a, &a.Signature, s.sign)
	if err != nil || reason != "" {
		return answer, err
	}
	op := operation{Kind: "advance", KeyID: r.BrokerKeyID, Record: bytes.Clone(wire), Receipt: bytes.Clone(answer)}
	if err := s.commit(op, r); err != nil {
		return nil, err
	}
	return answer, nil
}

func (s *Store) commit(op operation, r Record) error {
	if s.log != nil {
		if err := s.log.append(op, s.seq+1); err != nil {
			s.stopped = errors.Join(ErrBroken, err)
			return s.stopped
		}
	}
	s.apply(op, r)
	return nil
}

func (s *Store) apply(op operation, r Record) {
	s.seq++
	switch op.Kind {
	case "enroll":
		s.slots[op.KeyID] = &slot{pub: op.Public}
	case "retire":
		s.slots[op.KeyID].Retired = true
	case "advance":
		sl := s.slots[op.KeyID]
		sl.Mark, sl.Generation, sl.Time = r.Mark, r.Generation, r.Time
		sl.record, sl.receipt = op.Record, op.Receipt
		sl.Count++
		s.count++
	}
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped == ErrClosed {
		return nil
	}
	s.stopped = ErrClosed
	if s.log != nil {
		return s.log.close()
	}
	return nil
}
