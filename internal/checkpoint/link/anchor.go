package link

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/link/internal/frame"
	"ataniq/internal/seatgate"
)

// AnchorWitness is the broker-facing capability. The poll handler cannot enroll
// or retire keys, and the home poll never receives this capability.
type AnchorWitness interface {
	Advance([]byte) ([]byte, error)
	Read(string, anchor.Challenge) ([]byte, error)
}

// AnchorReadBody is signed by the broker instance key using raw Ed25519.
// The public keys are fixed-width and the epoch is unsigned big endian.
func AnchorReadBody(authority, broker ed25519.PublicKey, epoch uint64, challenge anchor.Challenge) []byte {
	body := binary.BigEndian.AppendUint64([]byte("render-anchor-read-request/1\x00"), epoch)
	body = append(body, authority...)
	body = append(body, broker...)
	return append(body, challenge[:]...)
}

// PollAnchor runs one independently paced polling lane. The peer can deliver
// only anchor operations, including when its certificate is otherwise trusted.
func (s *Server) PollAnchor(ctx context.Context, peer Remote, interval time.Duration, epoch uint64, store AnchorWitness) error {
	if store == nil || epoch == 0 || interval <= 0 || peer.Address == "" || !seatgate.ValidFingerprint(peer.ServerPin) {
		return &ConfigError{"invalid anchor poll configuration"}
	}
	if !s.anchorPolling.CompareAndSwap(false, true) {
		return &ConfigError{"anchor poll loop already running"}
	}
	defer s.anchorPolling.Store(false)
	var limits limiter
	return s.pollLoop(ctx, peer, interval, func(ctx context.Context, conn *tls.Conn, m frame.Message) error {
		if !limits.allow(false, ordinary) {
			return cp.ErrUnavailable
		}
		var answer []byte
		var err error
		switch m.Kind {
		case frame.AnchorAdvance:
			answer, err = store.Advance(m.Fields[0])
		case frame.AnchorRead:
			key := ed25519.PublicKey(m.Fields[0])
			id, keyErr := cp.KeyID(key)
			if keyErr != nil || len(m.Fields[1]) != len(anchor.Challenge{}) {
				return frame.ErrProtocol
			}
			challenge := anchor.Challenge(m.Fields[1])
			if !ed25519.Verify(key, AnchorReadBody(s.witnessPin, key, epoch, challenge), m.Fields[2]) {
				return cp.ErrRefused
			}
			answer, err = store.Read(id, challenge)
		default:
			return frame.ErrProtocol
		}
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return frame.New(frame.AnchorAnswer, answer).WriteToStream(conn)
	})
}

// AnchorAdministration exists only on the pinned, UID-checked owner endpoint.
type AnchorAdministration interface {
	AnchorEnroll(context.Context, ed25519.PublicKey) error
	AnchorStatus(context.Context, string) (anchor.Status, error)
	AnchorRetire(context.Context, string) error
}

func (o *owner) AnchorEnroll(ctx context.Context, key ed25519.PublicKey) error {
	_, err := o.exchange(ctx, frame.New(frame.OwnerAnchorEnroll, binary.BigEndian.AppendUint64(nil, o.Epoch), key))
	return err
}

func (o *owner) AnchorRetire(ctx context.Context, slot string) error {
	_, err := o.exchange(ctx, frame.New(frame.OwnerAnchorRetire, binary.BigEndian.AppendUint64(nil, o.Epoch), []byte(slot)))
	return err
}

func (o *owner) AnchorStatus(ctx context.Context, slot string) (anchor.Status, error) {
	var challenge anchor.Challenge
	rand.Read(challenge[:])
	a, err := o.exchange(ctx, frame.New(frame.OwnerAnchorStatus, binary.BigEndian.AppendUint64(nil, o.Epoch), []byte(slot), challenge[:]))
	var st anchor.Status
	if err == nil && !exactJSON(a.receipt.Body, &st) {
		err = cp.ErrUnavailable
	}
	return st, err
}

// The request includes its own length prefix and a fresh owner challenge.
func anchorStatusDigest(request, body []byte) [32]byte {
	h := sha256.New()
	h.Write(request)
	h.Write(body)
	return [32]byte(h.Sum(nil))
}

func ownerAnchorReply(ctx context.Context, admin AnchorAdministration, evidence WitnessEvidence, m frame.Message) ([]frame.Message, error) {
	f := m.Fields
	if len(f[0]) != 8 {
		return nil, frame.ErrProtocol
	}
	if binary.BigEndian.Uint64(f[0]) != evidence.WitnessEpoch() {
		return nil, cp.ErrStale
	}
	var err error
	switch m.Kind {
	case frame.OwnerAnchorEnroll:
		if _, err := cp.KeyID(f[1]); err != nil {
			return nil, cp.ErrRefused
		}
		err = admin.AnchorEnroll(ctx, f[1])
	case frame.OwnerAnchorRetire:
		err = admin.AnchorRetire(ctx, string(f[1]))
	case frame.OwnerAnchorStatus:
		if len(f[2]) != len(anchor.Challenge{}) || anchor.Challenge(f[2]) == (anchor.Challenge{}) {
			return nil, frame.ErrProtocol
		}
		st, err := admin.AnchorStatus(ctx, string(f[1]))
		if err != nil {
			return nil, anchorOwnerError(err)
		}
		body, err := json.Marshal(st)
		if err != nil {
			return nil, err
		}
		req, err := m.Marshal()
		if err != nil {
			return nil, err
		}
		sig, err := evidence.SignDisposition(ctx, anchorStatusDigest(req, body), "anchor-status")
		if err != nil {
			return nil, err
		}
		return []frame.Message{frame.New(frame.AnchorStatus, body, sig)}, nil
	default:
		return nil, frame.ErrProtocol
	}
	if err != nil {
		return nil, anchorOwnerError(err)
	}
	return []frame.Message{frame.New(frame.Granted)}, nil
}

func anchorOwnerError(err error) error {
	switch {
	case errors.Is(err, anchor.ErrEnrolled):
		return &cp.Reason{Kind: cp.EnrollmentConflict}
	case errors.Is(err, anchor.ErrUnknownKey):
		return &cp.Reason{Kind: cp.NotEnrolled}
	}
	return err
}
