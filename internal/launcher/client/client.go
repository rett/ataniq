// Package client is the daemon's side of the root launcher's broker socket:
// a [leadunit.Manager] and a [leadunit.Fencer] bound to one signed launch
// record. In managed mode the daemon has no systemd call; every start,
// inspection, signal, emptiness proof and fence of the two units of a launch
// goes through a [Launch] made by [Client.Launch].
//
// What the client checks and what it leaves to the launcher. The client
// decodes the record line for its shape and derives the two unit names from its
// tuple through internal/unitid; it checks nothing a daemon could vouch for (the
// signature, the log, the instance, the boot and the expiry are the launcher's,
// from root's files) and sends the line as it is. It refuses locally, with no
// connection, a unit that is not one of the launch's two names, a State of
// another unit and a signal other than SIGTERM and SIGKILL.
//
// [Launch.Start] sends start-holder or start-workload by the spec's unit name
// and ignores every other member of the spec: the launcher builds the unit from
// root's policy, never from the daemon's. The daemon builds the spec only for
// the manager interface and for its own comparison of an inspection.
//
// The launch's secret goes in one request only: start-holder, from a handle
// made by [Client.LaunchWithSecret], which sends it once and forgets it. No
// other request, reply, error or formatted handle holds it; a handle made by
// [Client.Launch] has none and refuses a holder start ([ErrNoHolderSecret]).
//
// One request goes over one connection. On each connection the client reads
// the server's peer through internal/peercred before it writes a byte and
// refuses unless it is root. Errors: a start whose reply was lost or whose
// transport failed after the request may have been written wraps
// [leadunit.ErrReplyLost]; a failure to reach the launcher, and every transport
// failure of another operation, wraps [leadunit.ErrUnavailable]; the launcher's
// refusal start-lost (a lost manager reply, or any failure of the launcher
// after a start that may have been delivered, a started unit it cannot bind to
// the launch included) wraps [leadunit.ErrReplyLost], so that unavailable and
// unbound, on a start, keep meaning a start that was not sent; the
// refusals not-loaded, invocation-changed, unbound and partial-signal wrap
// [leadunit.ErrNotLoaded], [leadunit.ErrInvocationChanged], [leadunit.ErrUnbound]
// and [leadunit.ErrPartialSignal]; and every refusal is a *[Refusal] too.
//
// The package imports neither internal/launcher nor internal/leadunit/systemdmgr:
// the daemon never builds the system scope.
package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"time"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
)

// launcherUID is the user the launcher runs as: root. Only a test replaces it.
var launcherUID uint32 = 0

// DefaultTimeout bounds one request when [Config.Timeout] is zero.
const DefaultTimeout = 30 * time.Second

// Config configures a [Client].
type Config struct {
	// BootLimitNS is the dev daemon's additional ceiling for holder starts.
	BootLimitNS uint64
	// SignalFrame optionally selects the signal frame for a caller. Its body
	// is always the validated signal request. Nil uses the standard frame.
	SignalFrame func(context.Context) byte
	// Dial opens a connection to the broker socket.
	Dial func(ctx context.Context) (net.Conn, error)
	// Peers reads the peer of a connection.
	Peers peercred.Reader
	// Timeout bounds one request, from the dial to the reply; zero means
	// [DefaultTimeout].
	Timeout time.Duration
}

// Client talks to the launcher.
type Client struct {
	cfg Config
	seq atomic.Uint64
}

// New returns a Client.
func New(cfg Config) (*Client, error) {
	if cfg.Dial == nil || cfg.Peers == nil {
		return nil, errors.New("client: Dial and Peers are required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultTimeout
	}
	return &Client{cfg: cfg}, nil
}

// Refusal is a request the launcher refused: a code of the closed list of
// brokerwire and a short detail. It wraps the leadunit error of its code where
// there is one.
type Refusal struct {
	Code   string
	Detail string
	cause  error
}

func (r *Refusal) Error() string {
	if r.Detail == "" {
		return "launcher refused: " + r.Code
	}
	return "launcher refused: " + r.Code + ": " + r.Detail
}

// Unwrap returns the leadunit error of the refusal's code, or nil.
func (r *Refusal) Unwrap() error { return r.cause }

// refusal makes the error of a refusal: [leadunit.ErrNotLoaded] for not-loaded,
// [leadunit.ErrInvocationChanged] for invocation-changed, [leadunit.ErrUnbound]
// for unbound, [leadunit.ErrReplyLost] for start-lost,
// [leadunit.ErrPartialSignal] for partial-signal (a signal that is out, which
// the caller must not send again) and [leadunit.ErrUnavailable] for
// unavailable.
func refusal(ref *brokerwire.Refused) *Refusal {
	r := &Refusal{Code: ref.Code, Detail: ref.Detail}
	switch ref.Code {
	case brokerwire.CodeNotLoaded:
		r.cause = leadunit.ErrNotLoaded
	case brokerwire.CodeInvocationChanged:
		r.cause = leadunit.ErrInvocationChanged
	case brokerwire.CodeUnbound:
		r.cause = leadunit.ErrUnbound
	case brokerwire.CodeStartLost:
		r.cause = leadunit.ErrReplyLost
	case brokerwire.CodePartialSignal:
		r.cause = leadunit.ErrPartialSignal
	case brokerwire.CodeUnavailable:
		r.cause = leadunit.ErrUnavailable
	}
	return r
}

// ErrUnsupportedSignal is returned for a signal other than SIGTERM and SIGKILL.
// Nothing was sent.
var ErrUnsupportedSignal = errors.New("client: signal not supported")

// ErrNoHolderSecret is returned by a holder start on a handle that holds no
// launch secret: one made by [Client.Launch], or one whose secret a holder
// start already took. Nothing was sent.
var ErrNoHolderSecret = errors.New("client: the handle holds no launch secret for a holder start")

// ErrZeroHolderSecret is returned by [Client.LaunchWithSecret] for an all-zero
// secret.
var ErrZeroHolderSecret = errors.New("client: the launch secret is all zero")

// ErrNoInvocation is returned by an emptiness question for a State that names no
// invocation: the launcher is never asked that. A name that was never observed is
// fenced instead.
var ErrNoInvocation = errors.New("client: the state records no invocation")

// exchange sends one request over a new connection and returns the answer or the
// refusal. isStart says that a failure after the request may have been written
// leaves the outcome unknown.
func (c *Client) exchange(ctx context.Context, kind byte, req brokerwire.Request, isStart bool) (*brokerwire.OK, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	conn, err := c.cfg.Dial(ctx)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		return nil, fmt.Errorf("%w: the launcher is not reachable: %w", leadunit.ErrUnavailable, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}

	peer, err := c.cfg.Peers.Read(conn)
	if err != nil {
		return nil, fmt.Errorf("%w: the launcher's peer cannot be read: %w", leadunit.ErrUnavailable, err)
	}
	uid := peer.UID()
	peer.Close()
	if uid != launcherUID {
		return nil, fmt.Errorf("%w: the other end of the broker socket is not root", leadunit.ErrUnavailable)
	}

	lost := func(err error) error {
		if cerr := ctx.Err(); cerr != nil {
			err = fmt.Errorf("%w: %w", err, cerr)
		}
		if isStart {
			return fmt.Errorf("%w: the launcher's answer was not received: %w", leadunit.ErrReplyLost, err)
		}
		return fmt.Errorf("%w: the launcher's answer was not received: %w", leadunit.ErrUnavailable, err)
	}
	if sig, ok := req.(*brokerwire.SignalRequest); ok && c.cfg.SignalFrame != nil {
		if err := sig.Validate(); err != nil {
			return nil, err
		}
		err = frame.WriteValue(conn, c.cfg.SignalFrame(ctx), sig, frame.MaxFrame)
	} else {
		err = brokerwire.WriteRequest(conn, kind, req)
	}
	if err != nil {
		return nil, lost(err)
	}
	f, err := brokerwire.ReadFrame(conn, c.cfg.Timeout, c.cfg.Timeout)
	if err != nil {
		return nil, lost(err)
	}
	ok, ref, err := brokerwire.DecodeReply(f)
	if err != nil {
		return nil, lost(err)
	}
	switch {
	case ref != nil && uint64(ref.Seq) != req.RequestSeq() && ref.Seq != 0:
		return nil, lost(errors.New("the reply answers another request"))
	case ref != nil:
		return nil, refusal(ref)
	case uint64(ok.Seq) != req.RequestSeq():
		return nil, lost(errors.New("the reply answers another request"))
	}
	return ok, nil
}

func (c *Client) nextSeq() frame.Counter { return frame.Counter(c.seq.Add(1)) }

// Consumed is the launcher's answer to the question whether a name was consumed
// (N1 case C6): whether it was, whether a start was sent for it, and the stage
// that closed it, or "" while it is open.
type Consumed struct {
	Consumed bool
	Sent     bool
	Closed   string
}

// Consumed asks the launcher about a unit name. It needs no record: any name may
// be asked.
func (c *Client) Consumed(ctx context.Context, name string) (Consumed, error) {
	ok, err := c.exchange(ctx, brokerwire.KindConsumed, &brokerwire.ConsumedRequest{Seq: c.nextSeq(), Name: name}, false)
	if err != nil {
		return Consumed{}, err
	}
	if ok.Consumed == nil {
		return Consumed{}, fmt.Errorf("%w: the answer has no consumed member", leadunit.ErrUnavailable)
	}
	return Consumed{Consumed: ok.Consumed.Consumed, Sent: ok.Consumed.Sent, Closed: ok.Consumed.Closed}, nil
}
