package homeclient

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate"
	"ataniq/internal/peercred"
)

// DefaultFreshFor is how old a witness view may be (N1's F).
const DefaultFreshFor = 5 * time.Minute

// RegistryVersion is the registry header version of a managed daemon.
const RegistryVersion = 3

// Config configures a [Client]. The caller reads the boot identity and
// resolves the home's user id; this package reads no file.
type Config struct {
	// Gate is the homegate client's configuration: the daemon's identity and
	// signer and the pins of the home. An empty Home.LogID means the home has
	// not made its log yet: the serve check passes on a registry with no
	// launch, every start is refused home-pin-incomplete, and nothing is
	// dialed.
	Gate homegate.ClientConfig
	// HomeUID is the user id the home's socket peer must have.
	HomeUID uint32
	// WitnessKeyID names the pinned witness key, for details only.
	WitnessKeyID string
	// BootID is the current boot's identity.
	BootID string
	// Dial connects to the home. Nil means DialHome.
	Dial func(ctx context.Context) (net.Conn, error)
	// Peers reads the home's credentials from its end of the socket.
	Peers peercred.Reader

	Registry Registry
	// Units, Consumed and Witness may be nil while their rows are not there:
	// nil Units and nil Consumed treat every caught-up record as used, nil
	// Witness makes every view stale.
	Units    Units
	Consumed Consumed
	Witness  Witness
	Clock    Clock
	Notices  Notices

	// Activation is the daemon's local reading of the activation record;
	// [Client.SetActivation] changes it.
	Activation LocalActivation
	// RetryWaits are the waits between the sends of a bind-launch. Nil means
	// homegate.BindRetryWaits; an empty slice means no retry.
	RetryWaits []time.Duration
	// FreshFor is the longest age of a witness view; zero means five minutes.
	FreshFor time.Duration
}

// pendingBind is the one valid record a Bind returned that the registry does
// not hold yet.
type pendingBind struct {
	v   launchrec.Verified
	seq uint64
}

// entry is a verified launch of the registry.
type entry struct {
	v       launchrec.Verified
	outcome string
	reason  string
}

// Client is the daemon's side of the home gate. It is safe for concurrent
// use.
type Client struct {
	cfg    Config
	gate   *homegate.Client // nil while the log id is not pinned
	expect launchrec.Expect
	// lane serializes the launch check, refreshes and binds (one slot).
	lane chan struct{}

	mu       sync.Mutex
	serving  bool
	serveErr *ServeError // the serve check's last failure, nil while serving
	entries  []entry     // the last verified view of the registry
	cache    map[string]launchrec.Verified
	laneBind bool // the lane is held by a Bind

	conn        *homegate.Conn
	session     WitnessSession
	haveSess    bool
	failed      *Error // why the last attempt did not get through step 6
	snap        *homegate.SnapshotBody
	viewOK      bool
	viewWhy     string
	viewSentNS  uint64
	caughtUp    bool
	ahead       bool
	aheadNote   string
	aheadRaised string // the evidence the owner was last told of
	pending     *pendingBind
	owed        []owedOutcome // caught-up records whose outcome is not written yet
	activation  LocalActivation
	closed      bool
}

// New checks that the registry is a managed registry for these pins and
// returns a client. It reads no socket and dials nothing; the registry is read
// for its header only.
func New(cfg Config) (*Client, error) {
	id := cfg.Gate.Identity
	switch {
	case cfg.Registry == nil || cfg.Peers == nil || cfg.Clock == nil || cfg.Notices == nil:
		return nil, errors.New("homeclient: a client needs a registry, a peer reader, a clock and a notice sink")
	case cfg.HomeUID == 0:
		return nil, errors.New("homeclient: the home's user id is not set")
	case cfg.BootID == "":
		return nil, errors.New("homeclient: the boot identity is not set")
	case len(cfg.Gate.Home.PublicKey) != ed25519.PublicKeySize:
		return nil, errors.New("homeclient: the pinned home key is not an Ed25519 public key")
	case id.Authority == "" || id.Incarnation == "":
		return nil, errors.New("homeclient: the daemon's identity is not set")
	}
	if cfg.RetryWaits == nil {
		cfg.RetryWaits = homegate.BindRetryWaits
	}
	cfg.RetryWaits = append([]time.Duration(nil), cfg.RetryWaits...)
	if cfg.FreshFor == 0 {
		cfg.FreshFor = DefaultFreshFor
	}
	hdr, err := cfg.Registry.Header()
	if err != nil {
		return nil, fmt.Errorf("%w: the header is unreadable", ErrNotManaged)
	}
	if m := headerMismatch(hdr, cfg); m != "" {
		return nil, fmt.Errorf("%w: %s", ErrNotManaged, m)
	}
	c := &Client{
		cfg:  cfg,
		lane: make(chan struct{}, 1),
		expect: launchrec.Expect{
			HomeKey:     cfg.Gate.Home.PublicKey,
			LogID:       cfg.Gate.Home.LogID,
			Authority:   id.Authority,
			Incarnation: id.Incarnation,
		},
		cache:      map[string]launchrec.Verified{},
		activation: cfg.Activation,
	}
	if cfg.Gate.Home.LogID != "" {
		if c.gate, err = homegate.NewClient(cfg.Gate); err != nil {
			return nil, fmt.Errorf("homeclient: the gate client: %w", err)
		}
	}
	return c, nil
}

// headerMismatch names the first member of the registry's header that is not
// the pins', or returns "".
func headerMismatch(h RegistryHeader, cfg Config) string {
	pin := cfg.Gate.Home
	switch {
	case h.Version != RegistryVersion:
		return "header.version: is not 3"
	case h.Authority != cfg.Gate.Identity.Authority:
		return "header.authority: is not this daemon's"
	case h.Incarnation != cfg.Gate.Identity.Incarnation:
		return "header.incarnation: is not this daemon's"
	case h.HomeKeyID != homegate.KeyID(pin.PublicKey):
		return "header.home_key_id: is not the pinned home key's"
	case h.LedgerID != pin.Ledger.LedgerID:
		return "header.ledger_id: is not the pinned ledger's"
	case pin.LogID != "" && h.LaunchLogID != pin.LogID:
		return "header.launch_log_id: is not the pinned log's"
	}
	return ""
}

// Close ends the connection to the home, if any. The client holds no other
// resource, and no goroutine.
func (c *Client) Close() error {
	c.mu.Lock()
	conn := c.conn
	c.conn = nil
	c.closed = true
	c.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	return nil
}

// SetActivation replaces the daemon's local reading of the activation record,
// which the next [Client.StartAllowed] judges against the home's.
func (c *Client) SetActivation(a LocalActivation) {
	c.mu.Lock()
	c.activation = a
	c.mu.Unlock()
}

// Serving reports that the serve check passed.
func (c *Client) Serving() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serving
}

// Session is the witness session of the home this client last handshook with.
// It is false while the connection is closed or ended, since a session of an
// ended connection may be gone; a send's Request.Session takes it.
func (c *Client) Session() (WitnessSession, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil || ended(c.conn) || !c.haveSess {
		return WitnessSession{}, false
	}
	return c.session, true
}

func ended(conn *homegate.Conn) bool {
	select {
	case <-conn.Done():
		return true
	default:
		return false
	}
}

// acquire takes the lane. A Bind that finds another Bind in the lane is
// refused at once, launch-pending; anything else waits for the lane.
func (c *Client) acquire(ctx context.Context, bind bool) *Error {
	if bind {
		c.mu.Lock()
		busy := c.laneBind
		c.mu.Unlock()
		if busy {
			return fail(ReasonLaunchPending, "a bind-launch is in flight")
		}
	}
	select {
	case c.lane <- struct{}{}:
	case <-ctx.Done():
		return fail(ReasonUnreachable, "waiting for the lane: %v", ctx.Err())
	}
	if bind {
		c.mu.Lock()
		c.laneBind = true
		c.mu.Unlock()
	}
	return nil
}

func (c *Client) release(bind bool) {
	if bind {
		c.mu.Lock()
		c.laneBind = false
		c.mu.Unlock()
	}
	<-c.lane
}

// cloneVerified returns v with no pointer or slice shared with the cache.
func cloneVerified(v launchrec.Verified) launchrec.Verified {
	r := v.Record
	if r.Parent != nil {
		p := *r.Parent
		r.Parent = &p
	}
	if r.Decision != nil {
		d := *r.Decision
		r.Decision = &d
	}
	if r.Supersedes != nil {
		s := *r.Supersedes
		r.Supersedes = &s
	}
	v.Record = r
	v.Line = bytes.Clone(v.Line)
	return v
}

// lastOf returns the last entry's sequence and chain hash, or 0 and "".
func lastOf(entries []entry) (uint64, string) {
	if len(entries) == 0 {
		return 0, ""
	}
	last := entries[len(entries)-1].v
	return last.Sequence, launchrec.ChainHash(last.Line)
}

func sameLaunch(v launchrec.Verified, key assignment.Key, role string, id assignment.LaunchID) bool {
	return v.Key == key && v.Role == role && v.LaunchID == id
}

func itoa(n uint64) string { return strconv.FormatUint(n, 10) }
