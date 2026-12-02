package seatgate

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"sync"
	"testing"
	"time"
)

// The tests of ServerConfig.Presence. They open no socket: the server is
// handed an in-memory listener whose connections are the server's ends of
// net.Pipe pairs, and a client dials by taking the other end.

// presListener is an in-memory listener: dial makes a pipe, hands one end to
// Accept and returns the other.
type presListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newPresListener() *presListener {
	return &presListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *presListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *presListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *presListener) Addr() net.Addr { return presAddr{} }

func (l *presListener) dial(ctx context.Context, _ string) (net.Conn, error) {
	srv, cli := net.Pipe()
	select {
	case l.conns <- srv:
		return cli, nil
	case <-l.done:
		srv.Close()
		cli.Close()
		return nil, net.ErrClosed
	case <-ctx.Done():
		srv.Close()
		cli.Close()
		return nil, ctx.Err()
	}
}

type presAddr struct{}

func (presAddr) Network() string { return "pipe" }
func (presAddr) String() string  { return "pipe" }

// presEvent is one call of Presence.
type presEvent struct {
	fp string
	up bool
}

// presRig is a server on an in-memory listener whose Presence calls are sent
// on events.
type presRig struct {
	t      *testing.T
	ln     *presListener
	srv    Identity
	seat   Identity
	events chan presEvent
	cancel context.CancelFunc
	done   chan struct{}
}

func newPresRig(t *testing.T, mut func(*ServerConfig)) *presRig {
	t.Helper()
	r := &presRig{t: t, ln: newPresListener(), srv: newID(t, "gate"), seat: newID(t, "seat"),
		events: make(chan presEvent, 16), done: make(chan struct{})}
	cfg := ServerConfig{
		TLS:  ServerTLS(r.srv, []string{r.seat.Fingerprint()}),
		Caps: []string{"pair"},
		Presence: func(p Peer, up bool) {
			r.events <- presEvent{p.Fingerprint, up}
		},
	}
	if mut != nil {
		mut(&cfg)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	go func() {
		defer close(r.done)
		Serve(ctx, r.ln, cfg, HandlerFunc(func(context.Context, Peer, string, json.RawMessage) (json.RawMessage, error) { return nil, nil }))
	}()
	t.Cleanup(r.stop)
	return r
}

func (r *presRig) stop() {
	r.cancel()
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Error("Serve did not return")
	}
}

// client dials a real client that says hello.
func (r *presRig) client() *Client {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, "gate.example.invalid:7443", ClientConfig{
		TLS:  ClientTLS(r.seat, r.srv.Fingerprint(), "gate.example.invalid"),
		Caps: []string{"pair"}, Dial: r.ln.dial,
	})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.Close() })
	return c
}

// raw dials as id and completes the TLS handshake, and says nothing.
func (r *presRig) raw(id Identity) (*tls.Conn, error) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	nc, err := r.ln.dial(ctx, "")
	if err != nil {
		return nil, err
	}
	tc := tls.Client(nc, ClientTLS(id, r.srv.Fingerprint(), "gate.example.invalid"))
	nc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err != nil {
		nc.Close()
		return nil, err
	}
	nc.SetDeadline(time.Time{})
	r.t.Cleanup(func() { nc.Close() })
	return tc, nil
}

// presAsk writes one frame and reads the answer, or reports that none came.
func presAsk(t *testing.T, tc *tls.Conn, payload string) (response, error) {
	t.Helper()
	tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := writeFrame(tc, []byte(payload)); err != nil {
		return response{}, err
	}
	p, err := readFrame(tc)
	if err != nil {
		return response{}, err
	}
	return decodeResponse(p)
}

// next waits for the next event.
func (r *presRig) next(what string) presEvent {
	r.t.Helper()
	return within(r.t, what, r.events, 5*time.Second)
}

// quiet fails the test when an event comes within d.
func (r *presRig) quiet(d time.Duration) {
	r.t.Helper()
	select {
	case e := <-r.events:
		r.t.Fatalf("an unexpected Presence call %+v", e)
	case <-time.After(d):
	}
}

// presWaitEnded waits until reading tc fails: the server ended the connection.
func presWaitEnded(t *testing.T, tc *tls.Conn) {
	t.Helper()
	tc.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 64)
	for {
		if _, err := tc.Read(buf); err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				t.Fatal("the server did not end the connection")
			}
			return
		}
	}
}

const presHello = `{"id":1,"op":"seat.hello","params":{"proto":1,"caps":["pair"],"role":"seat"}}`

func TestServerPresence(t *testing.T) {
	t.Run("UpAfterHello", func(t *testing.T) {
		r := newPresRig(t, nil)
		r.client()
		if e := r.next("the up call"); !e.up || e.fp != r.seat.Fingerprint() {
			t.Fatalf("event %+v", e)
		}
		r.quiet(200 * time.Millisecond)
	})

	t.Run("DownWhenClosed", func(t *testing.T) {
		t.Run("client closes", func(t *testing.T) {
			r := newPresRig(t, nil)
			c := r.client()
			if e := r.next("the up call"); !e.up {
				t.Fatalf("event %+v", e)
			}
			c.Close()
			if e := r.next("the down call"); e.up || e.fp != r.seat.Fingerprint() {
				t.Fatalf("event %+v", e)
			}
			r.quiet(200 * time.Millisecond)
		})
		t.Run("server idle-closes", func(t *testing.T) {
			r := newPresRig(t, func(c *ServerConfig) { c.IdleTimeout = 300 * time.Millisecond })
			tc, err := r.raw(r.seat)
			if err != nil {
				t.Fatal(err)
			}
			if resp, err := presAsk(t, tc, presHello); err != nil || resp.Code != "" {
				t.Fatalf("hello: %+v %v", resp, err)
			}
			if e := r.next("the up call"); !e.up {
				t.Fatalf("event %+v", e)
			}
			presWaitEnded(t, tc)
			if e := r.next("the down call"); e.up {
				t.Fatalf("event %+v", e)
			}
			r.quiet(200 * time.Millisecond)
		})
		t.Run("shutdown", func(t *testing.T) {
			r := newPresRig(t, nil)
			r.client()
			r.client()
			for range 2 {
				if e := r.next("the up calls"); !e.up {
					t.Fatalf("event %+v", e)
				}
			}
			r.stop()
			for range 2 {
				if e := r.next("the down calls"); e.up {
					t.Fatalf("event %+v", e)
				}
			}
			r.quiet(200 * time.Millisecond)
		})
	})

	t.Run("NoneBeforeHello", func(t *testing.T) {
		r := newPresRig(t, func(c *ServerConfig) { c.HelloTimeout = 300 * time.Millisecond })
		// A handshake and then silence until the hello's time runs out.
		tc, err := r.raw(r.seat)
		if err != nil {
			t.Fatal(err)
		}
		presWaitEnded(t, tc)
		// A handshake and then a request that is not a hello.
		tc2, err := r.raw(r.seat)
		if err != nil {
			t.Fatal(err)
		}
		if resp, err := presAsk(t, tc2, `{"id":1,"op":"seat.ping"}`); err != nil || resp.Code != CodeHelloRequired {
			t.Fatalf("a request before the hello: %+v %v", resp, err)
		}
		presWaitEnded(t, tc2)
		// A handshake that fails: a key that is not pinned. The client's side
		// of a TLS 1.3 handshake can end before the server refuses its
		// certificate; the hello is then never read.
		if tc3, err := r.raw(newID(t, "stranger")); err == nil {
			presWaitEnded(t, tc3)
		}
		r.quiet(300 * time.Millisecond)
	})

	t.Run("UnansweredHelloNeverUp", func(t *testing.T) {
		// The peer sends a hello and never reads the answer: the write of the
		// answer fails at its deadline, so the hello was not answered, and
		// the connection is not told up (nor down).
		r := newPresRig(t, func(c *ServerConfig) { c.WriteTimeout = 200 * time.Millisecond })
		tc, err := r.raw(r.seat)
		if err != nil {
			t.Fatal(err)
		}
		tc.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if err := writeFrame(tc, []byte(presHello)); err != nil {
			t.Fatal(err)
		}
		r.quiet(1 * time.Second)
		// The server ended the connection (the peer's read now fails), and a
		// good hello after it is the first up.
		r.client()
		if e := r.next("the up call"); !e.up {
			t.Fatalf("event %+v", e)
		}
		r.quiet(200 * time.Millisecond)
	})

	t.Run("RefusedHelloNeverUp", func(t *testing.T) {
		r := newPresRig(t, nil)
		for _, hello := range []string{
			`{"id":1,"op":"seat.hello","params":{"proto":2,"caps":["pair"],"role":"seat"}}`,
			`{"id":1,"op":"seat.hello","params":{"proto":1,"caps":["pair"],"role":"desk"}}`,
		} {
			tc, err := r.raw(r.seat)
			if err != nil {
				t.Fatal(err)
			}
			if resp, err := presAsk(t, tc, hello); err != nil || resp.Code == "" {
				t.Fatalf("a refused hello was answered %+v %v", resp, err)
			}
			presWaitEnded(t, tc)
		}
		r.quiet(300 * time.Millisecond)
		// A good hello after them is the first up.
		r.client()
		if e := r.next("the up call"); !e.up {
			t.Fatalf("event %+v", e)
		}
	})
}
