package clientapi

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"net"
	"slices"
	"strings"
	"sync"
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
	reason CloseReason
}

type closeLog struct {
	mu   sync.Mutex
	recs []closeRecord
}

func (l *closeLog) add(p Principal, id ConnID, r CloseReason) {
	l.mu.Lock()
	l.recs = append(l.recs, closeRecord{p, id, r})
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

func n4Read(op string) string {
	return `{"protocol":"ataniq.client/2","request_id":"r","op":"` + op + `","target":"a"}`
}

func TestN4(t *testing.T) {
	alice := Principal{Issuer: "home", ClientID: "alice"}
	resolveAlice := func(context.Context, net.Conn) (Principal, error) { return alice, nil }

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
				if len(recs) != 1 || recs[0].p != alice || recs[0].id.IsZero() || recs[0].reason != tc.reason {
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
				OnClose: func(Principal, ConnID, CloseReason) { panic("private text") }})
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
}
