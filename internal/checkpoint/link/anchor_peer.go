package link

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"io"
	"net"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/link/internal/frame"
	"ataniq/internal/seatgate"
)

// AnchorRequest carries one broker operation. Keeping its frame private excludes
// home and owner operations from both the local socket and the poll response.
type AnchorRequest struct{ message frame.Message }

func NewAnchorAdvance(record []byte) AnchorRequest {
	m := frame.New(frame.AnchorAdvance, record)
	rand.Read(m.Nonce[:])
	return AnchorRequest{m}
}

func NewAnchorRead(key ed25519.PublicKey, challenge anchor.Challenge, signature []byte) AnchorRequest {
	return AnchorRequest{frame.New(frame.AnchorRead, key, challenge[:], signature)}
}

func ReadAnchorRequest(r io.Reader) (AnchorRequest, error) {
	m, err := frame.ReadMessage(r)
	if err != nil {
		return AnchorRequest{}, err
	}
	if m.Kind != frame.AnchorAdvance && m.Kind != frame.AnchorRead {
		return AnchorRequest{}, frame.ErrProtocol
	}
	return AnchorRequest{m}, nil
}

func (q AnchorRequest) Write(w io.Writer) error { return q.message.WriteToStream(w) }

// ServeAnchorPeer serves one authenticated poll at a time until the listener
// closes. next takes one waiting request, or returns a nil delivery function
// for an idle poll. Only a complete AnchorAnswer is delivered.
func ServeAnchorPeer(l net.Listener, id seatgate.Identity, witnessPin string, next func() (AnchorRequest, func([]byte))) error {
	if id.Fingerprint() == "" || !seatgate.ValidFingerprint(witnessPin) || next == nil {
		return &ConfigError{"invalid anchor peer configuration"}
	}
	return serveListener(l, serverTLS(id, witnessPin), 1, requestTimeout, homeAdmission(nil), func(_ context.Context, c *tls.Conn, m frame.Message) {
		if m.Kind != frame.Poll {
			return
		}
		req, deliver := next()
		if deliver == nil {
			_ = frame.New(frame.Idle).WriteToStream(c)
			return
		}
		if req.Write(c) != nil {
			return
		}
		answer, err := frame.ReadMessage(c)
		if err == nil && answer.Kind == frame.AnchorAnswer {
			deliver(answer.Fields[0])
		}
	})
}
