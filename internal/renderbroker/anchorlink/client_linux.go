// Package anchorlink connects the render broker to the polled authority witness.
package anchorlink

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbsig"
)

// Signer is the broker's existing instance key.
type Signer interface {
	Public() ed25519.PublicKey
	Sign([]byte) (rbsig.EdSignature, error)
}

// Refusal carries a verified reason from the authority witness.
type Refusal struct{ Reason anchor.Code }

func (r *Refusal) Error() string { return "anchor witness refused: " + string(r.Reason) }

type Client struct {
	socket            string
	dial              func(string, string, time.Duration) (net.Conn, error)
	authority, broker ed25519.PublicKey
	epoch             uint64
	signer            Signer
	timeout           time.Duration
}

// NewClient pins both identities and the authority epoch before any connection.
// A zero timeout selects a 30-second deadline for the entire exchange.
func NewClient(socket string, authority ed25519.PublicKey, epoch uint64, signer Signer, timeout time.Duration) (*Client, error) {
	if socket == "" || epoch == 0 || signer == nil || timeout < 0 {
		return nil, errors.New("anchorlink: invalid client configuration")
	}
	if _, err := cp.KeyID(authority); err != nil {
		return nil, err
	}
	broker := signer.Public()
	if _, err := cp.KeyID(broker); err != nil {
		return nil, err
	}
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	return &Client{socket: socket, dial: net.DialTimeout, authority: slices.Clone(authority), broker: slices.Clone(broker), epoch: epoch, signer: signer, timeout: timeout}, nil
}

// Advance submits the exact signed record and returns its verified wire receipt.
// A caller can repeat that record after an uncertain delivery.
func (c *Client) Advance(record []byte) ([]byte, error) {
	r, err := anchor.VerifyRecord(c.broker, record)
	if err != nil || r.Epoch != c.epoch {
		return nil, anchor.ErrMalformed
	}
	wire, err := c.exchange(link.NewAnchorAdvance(record))
	if err != nil {
		return nil, err
	}
	a, err := anchor.VerifyAdvance(c.authority, c.epoch, record, wire)
	if err != nil {
		return nil, err
	}
	if a.Reason != "" {
		return nil, &Refusal{a.Reason}
	}
	return wire, nil
}

// Read authenticates the held record (nil for an empty slot). The caller
// must supply a fresh challenge for each read, including retries.
func (c *Client) Read(challenge anchor.Challenge) (*anchor.Record, error) {
	if challenge == (anchor.Challenge{}) {
		return nil, anchor.ErrMalformed
	}
	body := link.AnchorReadBody(c.authority, c.broker, c.epoch, challenge)
	sig, err := c.signer.Sign(body)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(sig.Value)
	if err != nil {
		return nil, err
	}
	wire, err := c.exchange(link.NewAnchorRead(c.broker, challenge, raw))
	if err != nil {
		return nil, err
	}
	record, reason, err := anchor.VerifyRead(c.authority, c.broker, c.epoch, challenge, wire)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return nil, &Refusal{reason}
	}
	return record, nil
}

// The local reply is one bounded frame: the witness's exact signed bytes,
// or a relay timeout. Only the former goes to the evidence verifier.
const timeoutReply = "timeout"

func (c *Client) exchange(q link.AnchorRequest) ([]byte, error) {
	deadline := time.Now().Add(c.timeout)
	conn, err := c.dial("unix", c.socket, time.Until(deadline))
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return nil, err
	}
	if err := q.Write(conn); err != nil {
		return nil, err
	}
	answer, err := ipc.ReadFrameBy(conn, cp.MaxFrame, deadline)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(answer, []byte(timeoutReply)) {
		return nil, fmt.Errorf("anchor relay: %w", os.ErrDeadlineExceeded)
	}
	return answer, nil
}
