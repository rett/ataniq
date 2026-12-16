package clientapi

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// n4Handler is a ManagedHandler whose capabilities and effects the test
// chooses, and that records the connection ID of every call.
type n4Handler struct {
	mu     sync.Mutex
	caps   map[Principal]TargetCapabilities
	ids    []ConnID
	handle func(ctx context.Context, target, op string) (any, *ErrorBody)
}

func (h *n4Handler) Capabilities(ctx context.Context) (TargetCapabilities, error) {
	p, _ := PrincipalFromContext(ctx)
	h.mu.Lock()
	defer h.mu.Unlock()
	out := TargetCapabilities{}
	for target, ops := range h.caps[p] {
		out[target] = slices.Clone(ops)
	}
	return out, nil
}

func (h *n4Handler) HandleManaged(ctx context.Context, target, op string, _ json.RawMessage) (any, *ErrorBody) {
	if id, ok := ConnFromContext(ctx); ok {
		h.mu.Lock()
		h.ids = append(h.ids, id)
		h.mu.Unlock()
	}
	if h.handle != nil {
		return h.handle(ctx, target, op)
	}
	return "served", nil
}

// setOps replaces the operations of one target of one principal.
func (h *n4Handler) setOps(p Principal, target string, ops ...string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.caps == nil {
		h.caps = map[Principal]TargetCapabilities{}
	}
	if h.caps[p] == nil {
		h.caps[p] = TargetCapabilities{}
	}
	h.caps[p][target] = ops
}

func (h *n4Handler) seen() []ConnID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.ids)
}

// closeRecord is one call of OnClose.
type closeRecord struct {
	p      Principal
	id     ConnID
	kind   string
	reason CloseReason
}

type closeLog struct {
	mu   sync.Mutex
	recs []closeRecord
}

func (l *closeLog) add(p Principal, id ConnID, kind string, r CloseReason) {
	l.mu.Lock()
	l.recs = append(l.recs, closeRecord{p, id, kind, r})
	l.mu.Unlock()
}

func (l *closeLog) all() []closeRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.recs)
}

// deskPeer is the peer's end of a net.Pipe served by a ManagedServer. A
// goroutine reads every line the server writes, so that a write of the
// server never waits for the test.
type deskPeer struct {
	t     *testing.T
	c     net.Conn
	lines chan []byte
	ended chan struct{} // closed when ServeConn returned
	// server is the listener's end, when a desk harness made the pair.
	server net.Conn
}

func serveDesk(t *testing.T, ctx context.Context, m *ManagedServer) *deskPeer {
	t.Helper()
	serverEnd, peerEnd := net.Pipe()
	d := &deskPeer{t: t, c: peerEnd, lines: make(chan []byte, 64), ended: make(chan struct{})}
	go func() {
		defer close(d.ended)
		m.ServeConn(ctx, serverEnd)
	}()
	go func() {
		defer close(d.lines)
		br := bufio.NewReader(peerEnd)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			d.lines <- line
		}
	}()
	t.Cleanup(func() { peerEnd.Close(); <-d.ended })
	return d
}

func (d *deskPeer) send(line string) {
	d.t.Helper()
	d.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := d.c.Write([]byte(line + "\n")); err != nil {
		d.t.Fatalf("write: %v", err)
	}
}

// next returns the next line the server wrote; ok is false when the stream
// ended or nothing came within the wait.
func (d *deskPeer) next(wait time.Duration) (line []byte, ok bool) {
	select {
	case line, ok = <-d.lines:
		return line, ok
	case <-time.After(wait):
		return nil, false
	}
}

func (d *deskPeer) response() (Response, []byte) {
	d.t.Helper()
	line, ok := d.next(5 * time.Second)
	if !ok {
		d.t.Fatal("no response line")
	}
	var r Response
	if err := json.Unmarshal(line, &r); err != nil {
		d.t.Fatalf("response %q: %v", line, err)
	}
	return r, line
}

func (d *deskPeer) ask(line string) Response {
	d.t.Helper()
	d.send(line)
	r, _ := d.response()
	return r
}

// waitEnded waits for ServeConn to return.
func (d *deskPeer) waitEnded(wait time.Duration) bool {
	select {
	case <-d.ended:
		return true
	case <-time.After(wait):
		return false
	}
}

// waitClosed reports whether the stream is closed from the peer's side,
// reading and dropping what is left.
func (d *deskPeer) waitClosed(wait time.Duration) bool {
	deadline := time.After(wait)
	for {
		select {
		case _, ok := <-d.lines:
			if !ok {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

// principalConn is a stream that proves a principal chosen by the test.
type principalConn struct {
	net.Conn
	p Principal
}

func resolveByConn(_ context.Context, c net.Conn) (Principal, error) {
	if pc, ok := c.(principalConn); ok {
		return pc.p, nil
	}
	return Principal{}, errors.New("no principal")
}

// serveDeskAs is serveDesk for a stream whose proof names p.
func serveDeskAs(t *testing.T, ctx context.Context, m *ManagedServer, p Principal) *deskPeer {
	t.Helper()
	serverEnd, peerEnd := net.Pipe()
	d := &deskPeer{t: t, c: peerEnd, lines: make(chan []byte, 64), ended: make(chan struct{})}
	go func() {
		defer close(d.ended)
		m.ServeConn(ctx, principalConn{serverEnd, p})
	}()
	go func() {
		defer close(d.lines)
		br := bufio.NewReader(peerEnd)
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				return
			}
			d.lines <- line
		}
	}()
	t.Cleanup(func() { peerEnd.Close(); <-d.ended })
	return d
}

const openControl = `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`

func openView(token string) string {
	return `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"view-stream","token":"` + token + `"}`
}

// fakeGate is a ControlGate that admits one control stream per principal and
// issues the view tokens a test puts in it.
type fakeGate struct {
	mu       sync.Mutex
	opens    []gateOpen
	live     map[Principal]ConnID
	windows  int // times a second control stream "closed the window"
	tokens   map[string]ViewGrant
	resolved []string
}

type gateOpen struct {
	p  Principal
	id ConnID
}

func (g *fakeGate) OpenControl(ctx context.Context, p Principal, id ConnID) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if got, ok := ConnFromContext(ctx); !ok || got != id {
		panic("the gate's context lacks the connection ID")
	}
	g.opens = append(g.opens, gateOpen{p, id})
	if _, taken := g.live[p]; taken {
		g.windows++
		return errors.New("a control connection is open")
	}
	if g.live == nil {
		g.live = map[Principal]ConnID{}
	}
	g.live[p] = id
	return nil
}

func (g *fakeGate) ResolveView(_ context.Context, _ Principal, token string) (ViewGrant, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resolved = append(g.resolved, token)
	grant, ok := g.tokens[token]
	if !ok {
		return ViewGrant{}, errors.New("unknown token")
	}
	return grant, nil
}

// closed is the gate's half of OnClose.
func (g *fakeGate) closed(p Principal, id ConnID) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.live[p] == id {
		delete(g.live, p)
	}
}

func (g *fakeGate) grant(token string, v ViewGrant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.tokens == nil {
		g.tokens = map[string]ViewGrant{}
	}
	g.tokens[token] = v
}

func (g *fakeGate) opened() []gateOpen {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.opens)
}

func n4Read(op string) string {
	return `{"protocol":"ataniq.client/2","request_id":"r","op":"` + op + `","target":"a"}`
}

func TestN4(t *testing.T) {
	alice := Principal{Issuer: "home", ClientID: "alice"}
	resolveAlice := func(context.Context, net.Conn) (Principal, error) { return alice, nil }

	testN4DeskIngress(t)
	testN4AdminSocket(t)

	t.Run("ConnIDPerConn", func(t *testing.T) {
		h := &n4Handler{}
		h.setOps(alice, "a", "conversation.read")
		var logs closeLog
		m := NewManagedServer(h, ManagedOptions{ResolvePrincipal: resolveAlice, OnClose: logs.add})
		first := serveDesk(t, context.Background(), m)
		second := serveDesk(t, context.Background(), m)
		var raw [][]byte
		for _, d := range []*deskPeer{first, second, first} {
			d.send(n4Read("conversation.read"))
			r, line := d.response()
			if !r.OK {
				t.Fatalf("read = %+v", r)
			}
			raw = append(raw, line)
		}
		ids := h.seen()
		if len(ids) != 3 {
			t.Fatalf("handler saw %d calls", len(ids))
		}
		if ids[0].IsZero() || ids[1].IsZero() {
			t.Fatal("zero connection ID")
		}
		if ids[0] != ids[2] {
			t.Fatalf("one connection saw two IDs: %v and %v", ids[0], ids[2])
		}
		if ids[0] == ids[1] {
			t.Fatal("two connections share an ID")
		}
		for _, line := range raw {
			for _, id := range ids {
				if strings.Contains(string(line), hex.EncodeToString(id[:])) {
					t.Fatalf("response carries the whole connection ID: %s", line)
				}
			}
		}
		if got := ids[0].String(); got != ids[0].Short() || len(got) != 8 {
			t.Fatalf("display form = %q", got)
		}
		first.c.Close()
		second.c.Close()
		first.waitEnded(5 * time.Second)
		second.waitEnded(5 * time.Second)
		recs := logs.all()
		if len(recs) != 2 {
			t.Fatalf("OnClose calls = %+v", recs)
		}
		got := []ConnID{recs[0].id, recs[1].id}
		if !slices.Contains(got, ids[0]) || !slices.Contains(got, ids[1]) {
			t.Fatalf("OnClose IDs %v, handler IDs %v", got, ids[:2])
		}
	})

	t.Run("OnCloseOnce", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			idle   time.Duration
			end    func(d *deskPeer, cancel context.CancelFunc)
			reason CloseReason
		}{
			{"peer closes", 0, func(d *deskPeer, _ context.CancelFunc) { d.c.Close() }, CloseEnded},
			{"context ends", 0, func(_ *deskPeer, cancel context.CancelFunc) { cancel() }, CloseShutdown},
			{"idle timeout", 50 * time.Millisecond, func(*deskPeer, context.CancelFunc) {}, CloseIdle},
		} {
			t.Run(tc.name, func(t *testing.T) {
				h := &n4Handler{}
				h.setOps(alice, "a", "conversation.read")
				var logs closeLog
				m := NewManagedServer(h, ManagedOptions{ResolvePrincipal: resolveAlice, OnClose: logs.add, IdleTimeout: tc.idle})
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				d := serveDesk(t, ctx, m)
				if r := d.ask(n4Read("conversation.read")); !r.OK {
					t.Fatalf("read = %+v", r)
				}
				tc.end(d, cancel)
				if !d.waitEnded(5 * time.Second) {
					t.Fatal("ServeConn did not return")
				}
				recs := logs.all()
				if len(recs) != 1 || recs[0].p != alice || recs[0].id.IsZero() || recs[0].kind != "" || recs[0].reason != tc.reason {
					t.Fatalf("OnClose calls = %+v, want one with reason %s", recs, tc.reason)
				}
				// A second end of the same connection reports nothing more.
				d.c.Close()
				cancel()
				time.Sleep(20 * time.Millisecond)
				if n := len(logs.all()); n != 1 {
					t.Fatalf("OnClose ran %d times", n)
				}
			})
		}
		t.Run("no principal proved", func(t *testing.T) {
			var logs closeLog
			m := NewManagedServer(&n4Handler{}, ManagedOptions{ResolvePrincipal: resolveAlice, OnClose: logs.add})
			d := serveDesk(t, context.Background(), m)
			d.c.Close()
			d.waitEnded(5 * time.Second)
			if recs := logs.all(); len(recs) != 0 {
				t.Fatalf("OnClose calls = %+v for a connection with no principal", recs)
			}
		})
		t.Run("panic is dropped", func(t *testing.T) {
			h := &n4Handler{}
			h.setOps(alice, "a", "conversation.read")
			m := NewManagedServer(h, ManagedOptions{ResolvePrincipal: resolveAlice,
				OnClose: func(Principal, ConnID, string, CloseReason) { panic("private text") }})
			d := serveDesk(t, context.Background(), m)
			d.ask(n4Read("conversation.read"))
			d.c.Close()
			if !d.waitEnded(5 * time.Second) {
				t.Fatal("ServeConn did not return after a panic in OnClose")
			}
		})
	})

	admittedCase := func(t *testing.T, result any) Response {
		t.Helper()
		h := &n4Handler{}
		h.setOps(alice, "a", "lead.stop")
		h.handle = func(context.Context, string, string) (any, *ErrorBody) {
			h.setOps(alice, "a") // the capability goes away while the call runs
			return result, nil
		}
		m := NewManagedServer(h, ManagedOptions{ResolvePrincipal: resolveAlice})
		d := serveDesk(t, context.Background(), m)
		r := d.ask(n4Read("lead.stop"))
		if again := d.ask(n4Read("lead.stop")); again.OK || again.Error == nil || again.Error.Code != CodeForbidden {
			t.Fatalf("the capability change did not take effect: %+v", again)
		}
		return r
	}

	t.Run("AdmittedReceiptSurvivesCapChange", func(t *testing.T) {
		for _, result := range []any{
			Admitted{CommandID: "cmd-1", Admission: "adm-1", Receipt: map[string]string{"outcome": "done"}},
			&Admitted{CommandID: "cmd-1", Admission: "adm-1", Receipt: map[string]string{"outcome": "done"}},
		} {
			r := admittedCase(t, result)
			if !r.OK {
				t.Fatalf("an admitted effect was reported as %+v", r)
			}
			var got struct {
				CommandID string            `json:"command_id"`
				Admission string            `json:"admission"`
				Receipt   map[string]string `json:"receipt"`
			}
			if err := json.Unmarshal(r.Result, &got); err != nil || got.CommandID != "cmd-1" ||
				got.Admission != "adm-1" || got.Receipt["outcome"] != "done" {
				t.Fatalf("receipt = %s, error = %v", r.Result, err)
			}
		}
		// A receipt that names no command is a defect of the handler, not an
		// admission.
		if r := admittedCase(t, Admitted{Admission: "adm-1"}); r.OK || r.Error == nil || r.Error.Code != CodeInternal {
			t.Fatalf("receipt without command = %+v", r)
		}
	})

	t.Run("AdmittedStillChecksPrincipal", func(t *testing.T) {
		h := &n4Handler{}
		h.setOps(alice, "a", "lead.stop")
		current := alice
		var mu sync.Mutex
		h.handle = func(context.Context, string, string) (any, *ErrorBody) {
			mu.Lock()
			current = Principal{Issuer: "home", ClientID: "other"}
			mu.Unlock()
			return Admitted{CommandID: "cmd-1", Admission: "adm-1"}, nil
		}
		m := NewManagedServer(h, ManagedOptions{ResolvePrincipal: func(context.Context, net.Conn) (Principal, error) {
			mu.Lock()
			defer mu.Unlock()
			return current, nil
		}})
		d := serveDesk(t, context.Background(), m)
		if r := d.ask(n4Read("lead.stop")); r.OK || r.Error == nil || r.Error.Code != CodeForbidden {
			t.Fatalf("receipt of a changed principal = %+v", r)
		}
	})

	t.Run("NotAdmittedStillForbidden", func(t *testing.T) {
		for _, result := range []any{"served", struct{ Command string }{"cmd-1"}, (*Admitted)(nil)} {
			r := admittedCase(t, result)
			if r.OK || r.Error == nil || r.Error.Code != CodeForbidden || r.Result != nil {
				t.Fatalf("result %v released after a capability change: %+v", result, r)
			}
		}
	})

	// deskServer is a server with a gate, for the tests of the kinds.
	type desk struct {
		h    *n4Handler
		gate *fakeGate
		logs *closeLog
		m    *ManagedServer
		view chan *ViewStream
		done chan context.Context
	}
	newDeskWith := func(t *testing.T, tune func(*ManagedOptions), principals ...Principal) *desk {
		t.Helper()
		d := &desk{h: &n4Handler{}, gate: &fakeGate{}, logs: &closeLog{},
			view: make(chan *ViewStream, 8), done: make(chan context.Context, 8)}
		for _, p := range principals {
			d.h.setOps(p, "a", "conversation.read")
		}
		opts := ManagedOptions{
			ResolvePrincipal: resolveByConn,
			Gate:             d.gate,
			OnClose: func(p Principal, id ConnID, kind string, r CloseReason) {
				d.gate.closed(p, id)
				d.logs.add(p, id, kind, r)
			},
			ServeView: func(ctx context.Context, v *ViewStream) {
				d.view <- v
				d.done <- ctx
				<-ctx.Done()
			},
		}
		if tune != nil {
			tune(&opts)
		}
		d.m = NewManagedServer(d.h, opts)
		return d
	}
	newDesk := func(t *testing.T, principals ...Principal) *desk { return newDeskWith(t, nil, principals...) }
	open := func(t *testing.T, d *desk, p Principal, line string) (*deskPeer, Response) {
		t.Helper()
		peer := serveDeskAs(t, context.Background(), d.m, p)
		return peer, peer.ask(line)
	}
	wantOpened := func(t *testing.T, r Response, kind string) OpenResult {
		t.Helper()
		var got OpenResult
		if !r.OK || r.RequestID != "o" || json.Unmarshal(r.Result, &got) != nil || got.Kind != kind || len(got.Conn) != 8 {
			t.Fatalf("open = %+v (result %s), want kind %s", r, r.Result, kind)
		}
		return got
	}
	wantRefused := func(t *testing.T, peer *deskPeer, r Response) {
		t.Helper()
		wantError(t, r, CodeForbidden)
		if !peer.waitClosed(5 * time.Second) {
			t.Fatal("a refused stream stayed open")
		}
	}

	t.Run("FirstFrameMustOpen", func(t *testing.T) {
		d := newDesk(t, alice)
		for _, line := range []string{
			managedHello,
			n4Read("conversation.read"),
			`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"admin"}`,
			`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control","token":"t"}`,
			`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"view-stream"}`,
		} {
			peer, r := open(t, d, alice, line)
			if r.OK || r.Error == nil {
				t.Fatalf("%s opened: %+v", line, r)
			}
			if !peer.waitClosed(5 * time.Second) {
				t.Fatalf("%s: the stream stayed open", line)
			}
		}
		if got := d.gate.opened(); len(got) != 0 {
			t.Fatalf("the gate was asked for a stream that did not open: %+v", got)
		}
		if got := d.logs.all(); len(got) != 0 {
			t.Fatalf("OnClose ran for refused streams: %+v", got)
		}
		// Only the proof of the stream's principal admits it.
		peer, r := open(t, d, Principal{}, openControl)
		wantRefused(t, peer, r)
	})

	t.Run("SecondControlConnAsksGate", func(t *testing.T) {
		d := newDesk(t, alice)
		first, r := open(t, d, alice, openControl)
		opened := wantOpened(t, r, KindControl)
		if r := first.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read on the control stream = %+v", r)
		}
		if ids := d.h.seen(); len(ids) != 1 || ids[0].Short() != opened.Conn {
			t.Fatalf("handler ID %v, shown %q", ids, opened.Conn)
		}

		second, r := open(t, d, alice, openControl)
		wantRefused(t, second, r)
		if r.Error.Message != msgForbidden {
			t.Fatalf("the refusal says %q", r.Error.Message)
		}
		got := d.gate.opened()
		if len(got) != 2 || got[0].p != alice || got[1].p != alice || got[0].id == got[1].id {
			t.Fatalf("the gate was asked %+v", got)
		}
		if d.gate.windows != 1 {
			t.Fatalf("the gate's consequence ran %d times", d.gate.windows)
		}
		if r := first.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("first control stream after the refusal = %+v", r)
		}
		if recs := d.logs.all(); len(recs) != 0 {
			t.Fatalf("OnClose ran for the refused stream: %+v", recs)
		}

		// When the first one ends the gate admits the next.
		first.c.Close()
		first.waitEnded(5 * time.Second)
		third, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		third.c.Close()
		third.waitEnded(5 * time.Second)
		if recs := d.logs.all(); len(recs) != 2 || recs[0].id != got[0].id || recs[1].reason != CloseEnded {
			t.Fatalf("OnClose calls = %+v", recs)
		}
	})

	t.Run("ViewStreamNeedsParent", func(t *testing.T) {
		bob := Principal{Issuer: "home", ClientID: "bob"}
		d := newDesk(t, alice, bob)

		// A token the gate does not know.
		peer, r := open(t, d, alice, openView("nope"))
		wantRefused(t, peer, r)

		// A token whose parent is no live control stream.
		d.gate.grant("orphan", ViewGrant{Parent: ConnID{1}, Target: "a", Launch: "L1"})
		peer, r = open(t, d, alice, openView("orphan"))
		wantRefused(t, peer, r)

		control, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		parent := d.gate.opened()[0].id
		d.gate.grant("tok", ViewGrant{Parent: parent, Target: "a", Launch: "L1"})
		d.gate.grant("empty", ViewGrant{Parent: parent, Launch: "L1"})
		d.gate.grant("unbound", ViewGrant{Parent: parent, Target: "a"})

		// Refuse a missing target or launch and another principal's parent.
		peer, r = open(t, d, alice, openView("empty"))
		wantRefused(t, peer, r)
		peer, r = open(t, d, alice, openView("unbound"))
		wantRefused(t, peer, r)
		peer, r = open(t, d, bob, openView("tok"))
		wantRefused(t, peer, r)
		if recs := d.logs.all(); len(recs) != 0 {
			t.Fatalf("OnClose ran for refused view streams: %+v", recs)
		}

		view, r := open(t, d, alice, openView("tok"))
		wantOpened(t, r, KindViewStream)
		v := <-d.view
		if v.Parent() != parent || v.Target() != "a" || v.Launch() != "L1" || v.ID() == parent || v.ID().IsZero() {
			t.Fatalf("view stream = parent %v target %q id %v", v.Parent(), v.Target(), v.ID())
		}
		if err := v.Send([]byte(`{"frame":"screen","text":"x"}`)); err != nil {
			t.Fatal(err)
		}
		if line, ok := view.next(5 * time.Second); !ok || string(line) != `{"frame":"screen","text":"x"}`+"\n" {
			t.Fatalf("frame = %q, %v", line, ok)
		}
		for _, bad := range [][]byte{[]byte("a\nb"), make([]byte, MaxResponseBytes)} {
			if err := v.Send(bad); !errors.Is(err, ErrBadFrame) {
				t.Fatalf("Send of a bad frame = %v", err)
			}
		}
		// A view stream is no parent: its ID is not a live control stream.
		d.gate.grant("grandchild", ViewGrant{Parent: v.ID(), Target: "a", Launch: "L1"})
		peer, r = open(t, d, alice, openView("grandchild"))
		wantRefused(t, peer, r)
		control.c.Close()
	})

	t.Run("ViewStreamAcceptsNoRequest", func(t *testing.T) {
		d := newDesk(t, alice)
		_, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		d.gate.grant("tok", ViewGrant{Parent: d.gate.opened()[0].id, Target: "a", Launch: "L1"})
		view, r := open(t, d, alice, openView("tok"))
		wantOpened(t, r, KindViewStream)
		view.send(n4Read("conversation.read"))
		resp, _ := view.response()
		wantError(t, resp, CodeForbidden)
		if !view.waitClosed(5 * time.Second) {
			t.Fatal("a view stream stayed open after a request")
		}
		if ids := d.h.seen(); len(ids) != 0 {
			t.Fatalf("a request on a view stream reached the handler: %v", ids)
		}
	})

	t.Run("ViewStreamClosesWithParent", func(t *testing.T) {
		d := newDesk(t, alice)
		control, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		parent := d.gate.opened()[0].id
		d.gate.grant("one", ViewGrant{Parent: parent, Target: "a", Launch: "L1"})
		d.gate.grant("two", ViewGrant{Parent: parent, Target: "b", Launch: "L1"})
		var views []*deskPeer
		var ctxs []context.Context
		for _, tok := range []string{"one", "two"} {
			view, r := open(t, d, alice, openView(tok))
			wantOpened(t, r, KindViewStream)
			views = append(views, view)
			<-d.view
			ctxs = append(ctxs, <-d.done)
		}
		// The view streams do not end while the parent lives.
		time.Sleep(30 * time.Millisecond)
		for i, view := range views {
			if ctxs[i].Err() != nil {
				t.Fatalf("view stream %d ended early", i)
			}
			select {
			case <-view.ended:
				t.Fatalf("view stream %d ended early", i)
			default:
			}
		}
		control.c.Close()
		for i, view := range views {
			if !view.waitClosed(5*time.Second) || !view.waitEnded(5*time.Second) {
				t.Fatalf("view stream %d outlived its parent", i)
			}
			if ctxs[i].Err() == nil {
				t.Fatalf("view stream %d: its callback's context did not end", i)
			}
		}
		// The parent's call comes after its children are closed.
		if !control.waitEnded(5 * time.Second) {
			t.Fatal("the parent's ServeConn did not return")
		}
		recs := d.logs.all()
		reasons := map[CloseReason]int{}
		for _, rec := range recs {
			reasons[rec.reason]++
			// The kind tells a view stream's call from its parent's.
			want := KindViewStream
			if rec.id == parent {
				want = KindControl
			}
			if rec.kind != want {
				t.Fatalf("OnClose call %+v has kind %q, want %q", rec, rec.kind, want)
			}
		}
		if len(recs) != 3 || reasons[CloseParent] != 2 || reasons[CloseEnded] != 1 {
			t.Fatalf("OnClose calls = %+v", recs)
		}
		// With the parent gone the token opens nothing.
		peer, r := open(t, d, alice, openView("one"))
		wantRefused(t, peer, r)
	})

	// pings reads liveness frames from a control stream until it closes or the
	// wait ends, echoing each one when echo is set, and returns the seq numbers
	// seen and whether the stream closed.
	pings := func(t *testing.T, peer *deskPeer, wait time.Duration, echo func(seq uint64) string) (seqs []uint64, closed bool) {
		t.Helper()
		deadline := time.Now().Add(wait)
		for time.Until(deadline) > 0 {
			line, ok := peer.next(time.Until(deadline))
			if !ok {
				return seqs, peer.waitClosed(time.Millisecond)
			}
			var f struct {
				Protocol string     `json:"protocol"`
				Frame    string     `json:"frame"`
				Seq      uint64     `json:"seq"`
				Error    *ErrorBody `json:"error"`
			}
			if json.Unmarshal(line, &f) == nil && f.Error != nil {
				continue // the answer to a garbled echo
			}
			if err := json.Unmarshal(line, &f); err != nil || f.Frame != FrameLiveness || f.Protocol != ProtocolV2 || f.Seq == 0 {
				t.Fatalf("frame = %q, error = %v", line, err)
			}
			seqs = append(seqs, f.Seq)
			if echo != nil {
				peer.send(echo(f.Seq))
			}
		}
		return seqs, false
	}
	echoOf := func(seq uint64) string {
		return `{"protocol":"ataniq.client/2","frame":"liveness","seq":` + strconv.FormatUint(seq, 10) + `}`
	}
	// The timings leave room for a loaded suite run: the echo timeout is
	// ten times the work of an echo, and no subtest takes a second.
	fast := func(o *ManagedOptions) {
		o.LivenessInterval, o.LivenessTimeout = 120*time.Millisecond, 80*time.Millisecond
	}

	t.Run("LivenessClosesSilentPeer", func(t *testing.T) {
		newDesk := func(t *testing.T) *desk {
			return newDeskWith(t, func(o *ManagedOptions) {
				o.LivenessInterval, o.LivenessTimeout = 150*time.Millisecond, 100*time.Millisecond
			}, alice)
		}
		// An echoing peer is kept: seq counts up from 1.
		t.Run("echoing peer", func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			alive, r := open(t, d, alice, openControl)
			wantOpened(t, r, KindControl)
			seqs, closed := pings(t, alive, 500*time.Millisecond, echoOf)
			if closed || len(seqs) < 3 || seqs[0] != 1 || seqs[1] != 2 {
				t.Fatalf("echoing peer: seqs %v, closed %v", seqs, closed)
			}
			if r := alive.ask(n4Read("conversation.read")); !r.OK {
				t.Fatalf("read after liveness = %+v", r)
			}
			if n := len(d.logs.all()); n != 0 {
				t.Fatalf("OnClose ran %d times for a live peer", n)
			}
		})

		// A silent peer, one that echoes a frame the server never sent, one
		// that garbles its echo and one that echoes after the timeout are all
		// ended with the reason liveness. The late echo comes after the
		// server closed the stream and changes nothing.
		for _, tc := range []struct {
			name string
			echo func(uint64) string
			late bool
		}{
			{"silent", nil, false},
			{"unsent seq", func(seq uint64) string { return echoOf(seq + 100) }, false},
			{"garbled echo", func(uint64) string { return `{"protocol":"ataniq.client/2","frame":"liveness","seq":"x"}` }, false},
			{"late echo", echoOf, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				d := newDesk(t)
				peer, r := open(t, d, alice, openControl)
				wantOpened(t, r, KindControl)
				start := time.Now()
				var seqs []uint64
				var closed bool
				if tc.late {
					line, ok := peer.next(3 * time.Second)
					var f struct {
						Seq uint64 `json:"seq"`
					}
					if !ok || json.Unmarshal(line, &f) != nil || f.Seq != 1 {
						t.Fatalf("first frame = %q, %v", line, ok)
					}
					seqs = []uint64{f.Seq}
					// Past the echo timeout: the stream is closed by now.
					time.Sleep(250 * time.Millisecond)
					peer.c.SetWriteDeadline(time.Now().Add(time.Second))
					peer.c.Write([]byte(echoOf(f.Seq) + "\n"))
					closed = peer.waitClosed(3 * time.Second)
				} else {
					seqs, closed = pings(t, peer, 3*time.Second, tc.echo)
				}
				if !closed || len(seqs) == 0 || seqs[0] != 1 {
					t.Fatalf("seqs %v, closed %v", seqs, closed)
				}
				if !tc.late {
					if took := time.Since(start); took < 200*time.Millisecond {
						t.Fatalf("closed after %v, before the echo timeout", took)
					}
				}
				if !peer.waitEnded(5 * time.Second) {
					t.Fatal("ServeConn did not return")
				}
				if recs := d.logs.all(); len(recs) != 1 || recs[0].reason != CloseLiveness || recs[0].kind != KindControl {
					t.Fatalf("OnClose calls = %+v", recs)
				}
			})
		}

		// A view stream is not pinged.
		t.Run("view stream", func(t *testing.T) {
			t.Parallel()
			d := newDesk(t)
			control, r := open(t, d, alice, openControl)
			wantOpened(t, r, KindControl)
			d.gate.grant("tok", ViewGrant{Parent: d.gate.opened()[0].id, Target: "a", Launch: "L1"})
			view, r := open(t, d, alice, openView("tok"))
			wantOpened(t, r, KindViewStream)
			// The control stream is pinged and echoed, so that only the view
			// stream's silence is under test.
			stop := make(chan struct{})
			defer close(stop)
			go func() {
				for {
					select {
					case line, ok := <-control.lines:
						var f struct {
							Seq uint64 `json:"seq"`
						}
						if !ok || json.Unmarshal(line, &f) != nil {
							return
						}
						control.c.Write([]byte(echoOf(f.Seq) + "\n"))
					case <-stop:
						return
					}
				}
			}()
			if line, ok := view.next(400 * time.Millisecond); ok {
				t.Fatalf("a view stream was sent %q", line)
			}
			if recs := d.logs.all(); len(recs) != 0 {
				t.Fatalf("a stream ended: %+v", recs)
			}
		})
	})

	t.Run("LivenessNotIdleReset", func(t *testing.T) {
		d := newDeskWith(t, func(o *ManagedOptions) {
			fast(o)
			o.IdleTimeout = 500 * time.Millisecond
		}, alice)
		peer, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		start := time.Now()
		seqs, closed := pings(t, peer, 3*time.Second, echoOf)
		took := time.Since(start)
		if !closed {
			t.Fatalf("echoes kept an idle control stream open for %v (%d echoes)", took, len(seqs))
		}
		if took < 400*time.Millisecond || len(seqs) < 3 {
			t.Fatalf("closed after %v with %d liveness frames, want the idle timeout", took, len(seqs))
		}
		if !peer.waitEnded(5 * time.Second) {
			t.Fatal("ServeConn did not return")
		}
		if recs := d.logs.all(); len(recs) != 1 || recs[0].reason != CloseIdle {
			t.Fatalf("OnClose calls = %+v, want one with reason idle", recs)
		}
		if snap := d.m.s.counters.Snapshot(); snap.Invalid != 0 || snap.Served[OpHello] != 0 {
			t.Fatalf("liveness counted as requests: %+v", snap)
		}
	})

	t.Run("LivenessInterleavesWithRequests", func(t *testing.T) {
		d := newDeskWith(t, fast, alice)
		peer, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		deadline := time.Now().Add(450 * time.Millisecond)
		var requests, frames int
		for time.Now().Before(deadline) {
			peer.send(n4Read("conversation.read"))
			// The answer may be preceded by liveness frames.
			for {
				line, ok := peer.next(5 * time.Second)
				if !ok {
					t.Fatal("stream ended during requests")
				}
				var f struct {
					Frame string `json:"frame"`
				}
				json.Unmarshal(line, &f)
				if f.Frame == FrameLiveness {
					var lf struct {
						Seq uint64 `json:"seq"`
					}
					json.Unmarshal(line, &lf)
					peer.send(echoOf(lf.Seq))
					frames++
					continue
				}
				var resp Response
				if json.Unmarshal(line, &resp) != nil || !resp.OK {
					t.Fatalf("response = %q", line)
				}
				requests++
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if requests < 5 || frames < 2 {
			t.Fatalf("%d requests, %d frames", requests, frames)
		}
	})

	// A handler that runs for many echo timeouts keeps a peer that echoes: it
	// is the daemon that is slow, not the peer silent.
	t.Run("LivenessDuringSlowHandler", func(t *testing.T) {
		d := newDeskWith(t, fast, alice)
		var calls atomic.Int32
		d.h.handle = func(ctx context.Context, _, _ string) (any, *ErrorBody) {
			if calls.Add(1) == 1 {
				select {
				case <-time.After(450 * time.Millisecond): // five echo timeouts
				case <-ctx.Done():
				}
			}
			return "slow", nil
		}
		peer, r := open(t, d, alice, openControl)
		wantOpened(t, r, KindControl)
		// Two requests in a row: the second waits in the queue behind the
		// first, and its answer follows the first's.
		peer.send(n4Read("conversation.read"))
		peer.send(n4Read("conversation.read"))
		var frames, answers int
		deadline := time.Now().Add(5 * time.Second)
		for answers < 2 && time.Now().Before(deadline) {
			line, ok := peer.next(time.Until(deadline))
			if !ok {
				t.Fatalf("stream ended after %d frames and %d answers: %+v", frames, answers, d.logs.all())
			}
			var f struct {
				Frame string `json:"frame"`
				Seq   uint64 `json:"seq"`
			}
			json.Unmarshal(line, &f)
			if f.Frame == FrameLiveness {
				frames++
				peer.send(echoOf(f.Seq))
				continue
			}
			var resp Response
			if json.Unmarshal(line, &resp) != nil || !resp.OK {
				t.Fatalf("response = %q", line)
			}
			answers++
		}
		if answers != 2 {
			t.Fatalf("%d answers", answers)
		}
		if frames < 3 {
			t.Fatalf("%d liveness frames during a slow handler call", frames)
		}
		for _, rec := range d.logs.all() {
			t.Fatalf("OnClose ran during the requests: %+v", rec)
		}
		if got := d.m.s.counters.Snapshot(); got.Invalid != 0 {
			t.Fatalf("counters = %+v", got)
		}
	})
}
