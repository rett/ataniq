package witnessd

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/renderbroker/anchorlink"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// CheckMark reads the authenticated local journal without updating its file
// anchor. Pin the tip we checked so the next ordinary read must see it too.
func (c *Client) CheckMark(m anchor.Mark) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, err := c.exchange(request{Kind: KindRead, At: m.Seq})
	if err != nil {
		return err
	}
	if s.Seq < m.Seq || s.At != m.Head || (s.Seq == m.Seq && s.Head != m.Head) {
		return fmt.Errorf("%w: authority=%d/%s local=%d/%s", ErrBehind, m.Seq, m.Head, s.Seq, s.Head)
	}
	if c.foreign || c.known && (s.Seq != c.mark.Seq || s.Head != c.mark.Head || s.Digest != c.digest) {
		c.foreign = true
		return ErrForeign
	}
	if digest(s.Witness) != s.Digest {
		return ErrMalformed
	}
	var doc *rbstate.WitnessDoc
	if s.Witness != nil {
		doc, err = parse(s.Witness)
		if err != nil {
			return err
		}
	}
	c.known, c.mark, c.digest = true, Mark{Seq: s.Seq, Head: s.Head}, s.Digest
	c.wire, c.parsed = s.Witness, doc
	c.preflight = true
	return nil
}

// A registration or successor introduces a committed summary. A release adds
// a plan, and a lift removes a stop. Compare committed summaries so a prepare
// alone cannot trigger an advance for any of them.
func ownerCommit(before, after *rbstate.WitnessDoc) bool {
	if before == nil {
		return false
	}
	for id, entry := range after.Envelopes {
		if entry.Current == nil || !entry.Current.Committed {
			continue
		}
		prev := lastCommitted(before.Envelopes[id])
		curr := entry.Current
		if prev == nil || len(curr.Plans) > len(prev.Plans) {
			return true
		}
		// Stops are in receipt order. New stops follow all prior ones.
		if len(prev.Stops) > len(curr.Stops) || !slices.Equal(prev.Stops, curr.Stops[:len(prev.Stops)]) {
			return true
		}
	}
	return false
}

// AnchorPeer verifies reads and advance receipts under both pins.
type AnchorPeer interface {
	Read(anchor.Challenge) (*anchor.Record, error)
	Advance([]byte) ([]byte, error)
}

// RemoteAnchor is used by startup and then by one background worker. An
// uncertain advance retains its exact wire bytes until receipt or refusal.
type RemoteAnchor struct {
	connect func(time.Duration) (AnchorPeer, error)
	epoch   uint64
	signer  rbrecord.Signer

	accepted *anchor.Mark
	pending  []byte
	proposed anchor.Mark
}

// ReadMark performs one challenged read. An enrolled, empty slot has no mark.
func (a *RemoteAnchor) ReadMark(timeout time.Duration) (*anchor.Mark, error) {
	p, err := a.connect(timeout)
	if err != nil {
		return nil, err
	}
	var nonce anchor.Challenge
	rand.Read(nonce[:])
	r, err := p.Read(nonce)
	if err != nil || r == nil {
		return nil, err
	}
	return &r.Mark, nil
}

// NewRemoteAnchor continues from the mark verified during startup.
func NewRemoteAnchor(epoch uint64, signer rbrecord.Signer, previous *anchor.Mark, connect func(time.Duration) (AnchorPeer, error)) *RemoteAnchor {
	return &RemoteAnchor{epoch: epoch, signer: signer, accepted: previous, connect: connect}
}

// Covers reports whether an accepted advance already includes this sequence.
func (a *RemoteAnchor) Covers(seq int64) bool { return a.accepted != nil && a.accepted.Seq >= seq }

// ErrAnchorConflict means a verified read disagrees with the accepted mark.
var ErrAnchorConflict = errors.New("anchor-conflict")

// Advance verifies the current mark by challenged read when the tip is idle.
// Otherwise it submits at most one record. After retrying a prior record,
// covered can be false on success and the caller must submit the newer mark.
func (a *RemoteAnchor) Advance(r anchor.Record, now time.Time, timeout time.Duration) (covered bool, err error) {
	if a.pending == nil {
		if a.accepted != nil && *a.accepted == r.Mark {
			held, err := a.ReadMark(timeout)
			if err != nil {
				return false, err
			}
			if held == nil || *held != r.Mark {
				return false, fmt.Errorf("%w: accepted=%+v authority=%+v", ErrAnchorConflict, r.Mark, held)
			}
			return true, nil
		}
		r.Epoch, r.Previous, r.Time = a.epoch, a.accepted, now.UTC().Format("2006-01-02T15:04:05Z")
		a.pending, err = anchor.SignRecord(a.signer, r)
		if err != nil {
			return false, err
		}
		a.proposed = r.Mark
	}
	peer, err := a.connect(timeout)
	if err == nil {
		_, err = peer.Advance(a.pending)
	}
	if err != nil {
		var refusal *anchorlink.Refusal
		if errors.As(err, &refusal) {
			return false, fmt.Errorf("%w: previous=%+v proposed=%+v", err, a.accepted, a.proposed)
		}
		return false, err
	}
	m := a.proposed
	a.accepted = &m
	a.pending = nil
	return m == r.Mark, nil
}
