package witnessd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"ataniq/internal/checkpoint/anchor"
	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbstate"
)

// ErrBehind says that the witness's journal does not extend the anchor: it
// is shorter, or holds another mark at the anchor's sequence. The witness
// was restored or replaced, and the broker serves nothing.
var ErrBehind = errors.New("witnessd: the witness is behind the broker's anchor")

// ErrAhead says the journal extends the anchor beyond the one pending save.
var ErrAhead = errors.New("witnessd: the witness is ahead of the broker's pending write")

// ErrForeign says the witness diverged from the process's pin, or a save
// failed and this client can no longer establish its outcome.
var ErrForeign = errors.New("witnessd: the witness no longer matches the broker's pin")

// ErrNotWitness says that the server's hello did not come from the
// witness's account.
var ErrNotWitness = errors.New("witnessd: the server is not the witness")

const defaultTimeout = 30 * time.Second

// ClientConfig is what a Client is made of.
type ClientConfig struct {
	// OnSave observes acknowledged journal writes. The second argument
	// marks a committed owner event. The callback must not block.
	OnSave func(anchor.Record, bool)
	// Socket is the path of the witness socket.
	Socket string
	// WitnessUID is the witness's account: the server's hello must carry
	// it.
	WitnessUID uint32
	// Anchor keeps the last mark the broker saw, in the broker's state
	// folder (OpenAnchor). It is required.
	Anchor Anchor
	// Timeout bounds one exchange as a whole, from the hello to the end of
	// the answer (default 30 seconds).
	Timeout time.Duration
}

// Client is rbstate's Witness over the witness socket. Its methods may be
// called from several goroutines; they run one after the other.
type Client struct {
	preparedOwner bool
	onSave        func(anchor.Record, bool)
	anchor        Anchor
	exchange      func(request) (State, error)

	mu sync.Mutex
	// Once known, the pin survives read errors. A failed save or a
	// different witness permanently latches the client.
	known     bool
	preflight bool // the remote mark has been checked, the file anchor still needs its ordinary read
	foreign   bool
	mark      Mark
	digest    string
	wire      []byte
	parsed    *rbstate.WitnessDoc
}

var _ rbstate.Witness = (*Client)(nil)

// NewClient makes a client. It connects only when called.
func NewClient(cfg ClientConfig) (*Client, error) {
	switch {
	case cfg.Socket == "":
		return nil, errors.New("witnessd: the socket path is required")
	case cfg.Anchor == nil:
		return nil, errors.New("witnessd: an anchor is required")
	case cfg.Timeout < 0:
		return nil, errors.New("witnessd: the timeout is negative")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = defaultTimeout
	}
	return &Client{anchor: cfg.Anchor, exchange: cfg.exchange, onSave: cfg.OnSave}, nil
}

// exchange runs one request on a new connection: it reads the hello with
// the server's credentials, sends the request and reads the answer.
func (cfg ClientConfig) exchange(r request) (State, error) {
	body, err := encodeRequest(r)
	if err != nil {
		return State{}, err
	}
	d := net.Dialer{Timeout: cfg.Timeout, Control: peercred.PassCredControl}
	conn, err := d.Dial("unix", cfg.Socket)
	if err != nil {
		return State{}, fmt.Errorf("witnessd: connect to the witness: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(cfg.Timeout)
	conn.SetDeadline(deadline)
	if err := cfg.readHello(conn); err != nil {
		return State{}, err
	}
	if err := ipc.WriteFrame(conn, body, maxFrame); err != nil {
		return State{}, fmt.Errorf("witnessd: send the request: %w", err)
	}
	// The whole answer by the exchange's deadline: its first byte does not
	// start a new wait.
	reply, err := ipc.ReadFrameBy(conn, maxFrame, deadline)
	if err != nil {
		return State{}, fmt.Errorf("witnessd: read the answer: %w", err)
	}
	return decodeReply(reply)
}

// readHello authenticates both parts of the greeting before trusting the
// version. A different version may have a different length.
func (cfg ClientConfig) readHello(conn net.Conn) error {
	header, sender, err := peercred.ReadCredentialed(conn, 4)
	if err != nil {
		return fmt.Errorf("witnessd: read the witness's hello: %w", err)
	}
	if sender.UID != cfg.WitnessUID {
		return fmt.Errorf("%w: the hello came from user %d", ErrNotWitness, sender.UID)
	}
	n := binary.BigEndian.Uint32(header)
	if n == 0 || n > 1024 {
		return ErrMalformed
	}
	body, peer, err := peercred.ReadCredentialed(conn, int(n))
	if err != nil {
		return err
	}
	if peer != sender {
		return ErrNotWitness
	}
	return checkHello(body)
}

func checkHello(body []byte) error {
	obj, err := parseFrame(body)
	if err != nil {
		return err
	}
	if len(obj) != 2 || obj["kind"] != kindHello {
		return ErrMalformed
	}
	return nil
}

// check accepts the anchored mark or the outcome of its pending save.
func (m Mark) check(s State) error {
	if m == (Mark{}) {
		return nil
	}
	if s.Seq < m.Seq || s.At != m.Head || (s.Seq == m.Seq && s.Head != m.Head) {
		return fmt.Errorf("%w: the anchor holds mark %d, the witness is at %d", ErrBehind, m.Seq, s.Seq)
	}
	switch s.Seq - m.Seq {
	case 0:
		return nil
	case 1:
		if m.Pending != "" && s.Digest == m.Pending {
			return nil
		}
	case 2:
		if m.Pending != "" && s.Abandoned == m.Pending {
			return nil
		}
	}
	return fmt.Errorf("%w: the anchor holds mark %d, the witness is at %d", ErrAhead, m.Seq, s.Seq)
}

func (c *Client) read() error {
	if c.foreign {
		return ErrForeign
	}
	anchored, err := c.anchor.Load()
	if err != nil {
		return err
	}
	s, err := c.exchange(request{Kind: KindRead, At: anchored.Seq})
	if err != nil {
		if c.known && errors.Is(err, ErrMalformed) {
			c.foreign = true
			return fmt.Errorf("%w: %w", ErrForeign, err)
		}
		return err
	}
	actual := digest(s.Witness)
	if c.known && (s.Seq != c.mark.Seq || s.Head != c.mark.Head || s.Digest != c.digest || actual != c.digest) {
		c.foreign = true
		return ErrForeign
	}
	if err := anchored.check(s); err != nil {
		return err
	}
	if actual != s.Digest {
		return fmt.Errorf("%w: the document does not match its digest", ErrMalformed)
	}
	var parsed *rbstate.WitnessDoc
	if s.Witness != nil {
		var err error
		if parsed, err = parse(s.Witness); err != nil {
			return err
		}
	}
	m := Mark{Seq: s.Seq, Head: s.Head, empty: s.Seq == 0}
	if s.Seq != anchored.Seq || anchored.Pending != "" {
		if err := c.anchor.Save(m); err != nil {
			return err
		}
	}
	c.known, c.mark, c.digest, c.wire, c.parsed = true, m, actual, s.Witness, parsed
	c.preflight = false
	return nil
}

// LoadWitness returns the witness's document. It answers ErrEmpty for a
// witness that holds none and ErrBehind for one restored behind the anchor.
func (c *Client) LoadWitness() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.read(); err != nil {
		return nil, err
	}
	if c.wire == nil {
		return nil, ErrEmpty
	}
	return append([]byte(nil), c.wire...), nil
}

// SaveWitness sends wire to the witness as the change it is from the
// document last read: genesis, generation, commit or prepare. The witness's
// answer must name wire's digest at the next sequence; the anchor then
// moves to it.
func (c *Client) SaveWitness(wire []byte, ev rbstate.Evidence) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.foreign {
		return ErrForeign
	}
	err := c.save(wire, ev)
	if _, refused := rbstate.WitnessRefusalCode(err); refused {
		return err
	}
	if err != nil {
		c.foreign = true
	}
	return err
}

func (c *Client) save(wire []byte, ev rbstate.Evidence) error {
	if !c.known || c.preflight {
		if err := c.read(); err != nil {
			return err
		}
	}
	next, err := parse(wire)
	if err != nil {
		return err
	}
	kind := classify(c.wire, c.parsed, wire, next)
	r := request{Kind: kind, After: c.mark.Seq, Evidence: ev}
	if kind != KindPrepare && (len(ev.Receipts) != 0 || len(ev.OwnerRecords) != 0 || ev.Registration != nil || len(ev.Prior) != 0) {
		return history("receipt evidence outside prepare")
	}
	if kind != KindGeneration {
		r.Witness = wire
	}
	pending := Mark{Seq: c.mark.Seq, Head: c.mark.Head, Pending: digest(wire)}
	expected := nextMark(pending.Seq, pending.Head, kind, next.Generation, pending.Pending)
	if kind == KindGenesis {
		expected.BrokerKey = ev.BrokerKey
	}
	line, err := expected.encode()
	if err != nil {
		return err
	}
	if err := c.anchor.Save(pending); err != nil {
		return err
	}
	s, err := c.exchange(r)
	if err != nil {
		if _, refused := rbstate.WitnessRefusalCode(err); refused {
			if restore := c.anchor.Save(c.mark); restore != nil {
				return restore
			}
		}
		return err
	}
	if s.Seq != expected.Seq || s.Head != lineHash(line) || s.Digest != pending.Pending {
		return fmt.Errorf("%w: unexpected witness mark %d after save", ErrForeign, s.Seq)
	}
	m := Mark{Seq: s.Seq, Head: s.Head}
	if err := c.anchor.Save(m); err != nil {
		return err
	}
	if c.onSave != nil {
		r := anchor.Record{Mark: anchor.Mark{Seq: m.Seq, Head: m.Head}, Generation: next.Generation, WitnessDigest: optional(s.Digest)}
		c.onSave(r, c.preparedOwner && kind == KindCommit || ownerCommit(c.parsed, next))
		c.preparedOwner = len(ev.OwnerRecords) != 0
	}
	c.mark, c.digest, c.wire, c.parsed = m, s.Digest, append([]byte(nil), wire...), next
	return nil
}
