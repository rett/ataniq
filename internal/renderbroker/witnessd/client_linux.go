package witnessd

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"ataniq/internal/peercred"
	"ataniq/internal/renderbroker/ipc"
	"ataniq/internal/renderbroker/rbstate"
)

// ErrBehind says that the witness's journal does not extend the anchor: it
// is shorter, or holds another mark at the anchor's sequence. The witness
// was restored or replaced, and the broker serves nothing.
var ErrBehind = errors.New("witnessd: the witness is behind the broker's anchor")

// ErrNotWitness says that the server's hello did not come from the
// witness's account.
var ErrNotWitness = errors.New("witnessd: the server is not the witness")

const defaultTimeout = 30 * time.Second

// ClientConfig is what a Client is made of.
type ClientConfig struct {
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
	cfg ClientConfig

	mu sync.Mutex
	// known is set while seq, wire and parsed are the witness as the
	// client last read or wrote it; any failure clears it, and the next
	// call reads again.
	known  bool
	seq    int64
	wire   []byte
	parsed *rbstate.WitnessDoc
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
	return &Client{cfg: cfg}, nil
}

// exchange runs one request on a new connection: it reads the hello with
// the server's credentials, sends the request and reads the answer.
func (c *Client) exchange(r request) (State, error) {
	body, err := encodeRequest(r)
	if err != nil {
		return State{}, err
	}
	d := net.Dialer{Timeout: c.cfg.Timeout, Control: peercred.PassCredControl}
	conn, err := d.Dial("unix", c.cfg.Socket)
	if err != nil {
		return State{}, fmt.Errorf("witnessd: connect to the witness: %w", err)
	}
	defer conn.Close()
	deadline := time.Now().Add(c.cfg.Timeout)
	conn.SetDeadline(deadline)
	if err := c.readHello(conn); err != nil {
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
func (c *Client) readHello(conn net.Conn) error {
	header, sender, err := peercred.ReadCredentialed(conn, 4)
	if err != nil {
		return fmt.Errorf("witnessd: read the witness's hello: %w", err)
	}
	if sender.UID != c.cfg.WitnessUID {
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

// read reads the witness and holds it to the anchor: the journal must
// extend the anchor's mark. The anchor then moves to the witness's last
// mark.
func (c *Client) read() error {
	c.known = false
	anchored, err := c.cfg.Anchor.Load()
	if err != nil {
		return err
	}
	s, err := c.exchange(request{Kind: KindRead, At: anchored.Seq})
	if err != nil {
		return err
	}
	if anchored.Seq > 0 && (s.Seq < anchored.Seq || s.At != anchored.Head) {
		return fmt.Errorf("%w: the anchor holds mark %d, the witness is at %d", ErrBehind, anchored.Seq, s.Seq)
	}
	var parsed *rbstate.WitnessDoc
	switch {
	case s.Witness == nil && s.Digest != "":
		return fmt.Errorf("%w: a state without its document", ErrMalformed)
	case s.Witness != nil:
		if digest(s.Witness) != s.Digest {
			return fmt.Errorf("%w: the document does not match its digest", ErrMalformed)
		}
		if parsed, err = parse(s.Witness); err != nil {
			return err
		}
	}
	if s.Seq > anchored.Seq {
		if err := c.cfg.Anchor.Save(Mark{Seq: s.Seq, Head: s.Head}); err != nil {
			return err
		}
	}
	c.known, c.seq, c.wire, c.parsed = true, s.Seq, s.Witness, parsed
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
	if !c.known {
		if err := c.read(); err != nil {
			return err
		}
	}
	c.known = false
	next, err := parse(wire)
	if err != nil {
		return err
	}
	kind := classify(c.wire, c.parsed, wire, next)
	r := request{Kind: kind, After: c.seq, Evidence: ev}
	if kind != KindPrepare && (len(ev.Receipts) != 0 || len(ev.OwnerRecords) != 0) {
		return history("receipt evidence outside prepare")
	}
	if kind != KindGeneration {
		r.Witness = wire
	}
	s, err := c.exchange(r)
	if err != nil {
		return err
	}
	if s.Seq != c.seq+1 || s.Digest != digest(wire) {
		return fmt.Errorf("%w: the witness answered mark %d with another document", ErrMalformed, s.Seq)
	}
	if err := c.cfg.Anchor.Save(Mark{Seq: s.Seq, Head: s.Head}); err != nil {
		return err
	}
	c.known, c.seq, c.wire, c.parsed = true, s.Seq, append([]byte(nil), wire...), next
	return nil
}
