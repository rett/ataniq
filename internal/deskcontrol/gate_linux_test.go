package deskcontrol

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"ataniq/internal/clientapi"
)

// serverHandler is a managed handler that offers nothing: the streams of this
// test only open.
type serverHandler struct{}

func (serverHandler) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	return clientapi.TargetCapabilities{}, nil
}

func (serverHandler) HandleManaged(context.Context, string, string, json.RawMessage) (any, *clientapi.ErrorBody) {
	return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
}

type principalConn struct {
	net.Conn
	p Principal
}

// peer is the peer's end of a stream served by the real managed server.
type peer struct {
	c     net.Conn
	br    *bufio.Reader
	ended chan struct{}
}

func serve(t *testing.T, m *clientapi.ManagedServer, p Principal) *peer {
	t.Helper()
	srv, cli := net.Pipe()
	pe := &peer{c: cli, br: bufio.NewReader(cli), ended: make(chan struct{})}
	go func() {
		defer close(pe.ended)
		m.ServeConn(context.Background(), principalConn{srv, p})
	}()
	t.Cleanup(func() { cli.Close(); <-pe.ended })
	return pe
}

func (pe *peer) ask(t *testing.T, line string) clientapi.Response {
	t.Helper()
	pe.c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := pe.c.Write([]byte(line + "\n")); err != nil {
		t.Fatal(err)
	}
	raw, err := pe.br.ReadBytes('\n')
	if err != nil {
		t.Fatalf("no answer to %s: %v", line, err)
	}
	var resp clientapi.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	return resp
}

func (pe *peer) waitEnded(wait time.Duration) bool {
	select {
	case <-pe.ended:
		return true
	case <-time.After(wait):
		return false
	}
}

// foreignGate is a gate that passes the server's context to the Desk with a
// connection ID that is not the one in the context.
type foreignGate struct {
	d       *Desk
	foreign ConnID
}

func (g foreignGate) OpenControl(ctx context.Context, p Principal, _ ConnID) error {
	return g.d.OpenControl(ctx, p, g.foreign)
}

func (g foreignGate) ResolveView(ctx context.Context, p Principal, token string) (clientapi.ViewGrant, error) {
	return g.d.ResolveView(ctx, p, token)
}

func init() {
	// A call whose connection ID is not the one in the context is refused the
	// way a call without a context ID is (GateRefusesForeignContext): through
	// the real server, the stream is answered forbidden and closed, and the
	// desk holds no connection and reports nothing.
	n4("GateRefusesForeignConnID", func(t *testing.T) {
		r := newRig(t)
		m := clientapi.NewManagedServer(serverHandler{}, clientapi.ManagedOptions{
			ResolvePrincipal: func(_ context.Context, c net.Conn) (Principal, error) { return c.(principalConn).p, nil },
			Gate:             foreignGate{d: r.d, foreign: ConnID{0xEE}},
			OnClose:          r.d.OnClose,
		})
		pe := serve(t, m, deskP)
		resp := pe.ask(t, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
		if resp.Error == nil || resp.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("the stream with a foreign connection ID: %+v", resp)
		}
		if !pe.waitEnded(5 * time.Second) {
			t.Fatal("the refused stream stayed open")
		}
		if st := r.d.State(deskP); st.HasConn {
			t.Fatalf("the desk took a connection: %+v", st)
		}
		if got := r.events(); len(got) != 0 {
			t.Fatalf("events: %+v", got)
		}
	})

	// The desk behind a real managed server: the context that carries the
	// connection ID, the one-connection rule, the view token and OnClose.
	n4("GateOverServer", func(t *testing.T) {
		r := newRig(t)
		r.rows.set(deskP, "lead-a", "L1")
		viewOpened := make(chan struct{}, 1)
		m := clientapi.NewManagedServer(serverHandler{}, clientapi.ManagedOptions{
			ResolvePrincipal: func(_ context.Context, c net.Conn) (Principal, error) { return c.(principalConn).p, nil },
			Gate:             r.d,
			OnClose:          r.d.OnClose,
			ServeView: func(ctx context.Context, v *clientapi.ViewStream) {
				viewOpened <- struct{}{}
				<-ctx.Done()
			},
		})
		const open = `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`
		first := serve(t, m, deskP)
		if resp := first.ask(t, open); resp.Error != nil {
			t.Fatalf("the first control stream: %+v", resp.Error)
		}
		st := r.d.State(deskP)
		if !st.HasConn {
			t.Fatal("the desk did not take the connection")
		}
		second := serve(t, m, deskP)
		if resp := second.ask(t, open); resp.Error == nil || resp.Error.Code != clientapi.CodeForbidden {
			t.Fatalf("the second control stream: %+v", resp)
		}
		if !second.waitEnded(5 * time.Second) {
			t.Fatal("the refused stream stayed open")
		}
		if got := r.d.State(deskP); !got.HasConn || got.Conn != st.Conn {
			t.Fatal("the second stream disturbed the first")
		}

		token, err := r.d.IssueView(deskP, st.Conn, "lead-a")
		if err != nil {
			t.Fatal(err)
		}
		view := serve(t, m, deskP)
		resp := view.ask(t, `{"protocol":"ataniq.client/2","request_id":"v","frame":"open","kind":"view-stream","token":"`+token+`"}`)
		if resp.Error != nil {
			t.Fatalf("the view stream: %+v", resp.Error)
		}
		<-viewOpened
		if got := r.d.State(deskP); got.Views != 1 {
			t.Fatalf("views = %d", got.Views)
		}

		// The control stream ends: the desk forgets it, and the view ends.
		first.c.Close()
		if !first.waitEnded(5*time.Second) || !view.waitEnded(5*time.Second) {
			t.Fatal("the streams did not end")
		}
		if got := r.d.State(deskP); got.HasConn || got.Views != 0 {
			t.Fatalf("the desk still holds the connection: %+v", got)
		}
	})
}
