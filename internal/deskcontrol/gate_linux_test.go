package deskcontrol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"sync"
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

// admitHandler is a managed handler whose capability snapshot comes from the
// Desk's window, and whose "lead.stop" is admitted by the Desk. between runs
// after the admission and before the reply.
type admitHandler struct {
	d       *Desk
	between func(Admission)

	mu       sync.Mutex
	calls    int
	effected error
}

func (h *admitHandler) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	p, _ := clientapi.PrincipalFromContext(ctx)
	caps := clientapi.TargetCapabilities{}
	if w := h.d.State(p).Window; w != nil {
		for _, t := range w.Targets {
			for _, o := range w.Ops {
				caps[string(t.Target)] = append(caps[string(t.Target)], "lead."+string(o))
			}
		}
	}
	return caps, nil
}

func (h *admitHandler) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *clientapi.ErrorBody) {
	h.mu.Lock()
	h.calls++
	h.mu.Unlock()
	var in struct {
		CommandID string `json:"command_id"`
		Epoch     uint64 `json:"epoch"`
		Launch    string `json:"launch"`
		Digest    string `json:"payload_digest"`
	}
	p, _ := clientapi.PrincipalFromContext(ctx)
	conn, _ := clientapi.ConnFromContext(ctx)
	if err := json.Unmarshal(params, &in); err != nil || op != "lead.stop" {
		return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
	}
	adm, err := h.d.Admit(p, conn, AdmitRequest{
		CommandID: in.CommandID, Epoch: in.Epoch, Ref: ref(Target(target), LaunchID(in.Launch)), Op: OpStop, PayloadDigest: in.Digest,
	})
	if err != nil && !errors.Is(err, ErrAlreadyAdmitted) {
		return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
	}
	if h.between != nil {
		h.between(adm)
	}
	eff := h.d.Effected(adm.Authorization)
	h.mu.Lock()
	h.effected = eff
	h.mu.Unlock()
	return adm.Receipt(map[string]string{"outcome": "stopped"}), nil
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
	// The window ends after the command is admitted and before the reply: by
	// a deadline, and by the seat. The reply is a receipt, released by the
	// managed server as one, never "forbidden". The effect found no window and
	// moved nothing, and the same command answers with its earlier admission.
	// A command that was not admitted before the end is forbidden: the
	// handler's capabilities come from the Desk, which has no window left.
	n4("ExpiryAfterCommitIsReceiptNotForbidden", func(t *testing.T) {
		for name, end := range map[string]func(*rig){
			"idle": func(r *rig) { r.clk.advance(DefaultIdleTimeout) },
			"seat": func(r *rig) { r.d.CloseFromSeat(deskP) },
		} {
			t.Run(name, func(t *testing.T) {
				r := newRig(t)
				r.rows.set(deskP, "lead-a", "L1")
				h := &admitHandler{d: r.d, between: func(Admission) { end(r) }}
				m := clientapi.NewManagedServer(h, clientapi.ManagedOptions{
					ResolvePrincipal: func(_ context.Context, c net.Conn) (Principal, error) { return c.(principalConn).p, nil },
					Gate:             r.d,
					OnClose:          r.d.OnClose,
				})
				pe := serve(t, m, deskP)
				if resp := pe.ask(t, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`); resp.Error != nil {
					t.Fatalf("open: %+v", resp.Error)
				}
				conn := r.d.State(deskP).Conn
				w := r.window(deskP, conn, ref("lead-a", "L1"))
				line := func(id string) string {
					return `{"protocol":"ataniq.client/2","request_id":"` + id + `","op":"lead.stop","target":"lead-a","params":` +
						`{"command_id":"` + id + `","epoch":` + utoa(w.Epoch) + `,"launch":"L1","payload_digest":"` + digest + `"}}`
				}
				resp := pe.ask(t, line("cmd-1"))
				if !resp.OK || resp.Error != nil {
					t.Fatalf("the reply of an admitted stop after the window ended: %+v", resp)
				}
				var got struct {
					CommandID string            `json:"command_id"`
					Admission string            `json:"admission"`
					Receipt   map[string]string `json:"receipt"`
				}
				if err := json.Unmarshal(resp.Result, &got); err != nil {
					t.Fatal(err)
				}
				recs := r.log.records()
				if len(recs) != 1 || got.CommandID != "cmd-1" || got.Admission != recs[0].AdmissionID || got.Receipt["outcome"] != "stopped" {
					t.Fatalf("receipt %s, records %+v", resp.Result, recs)
				}
				h.mu.Lock()
				eff := h.effected
				h.mu.Unlock()
				wantErr(t, eff, ErrNoWindow)
				if st := r.d.State(deskP); st.Window != nil {
					t.Fatalf("the window is still open: %+v", st.Window)
				}
				// The same command again: the Desk answers with the earlier
				// admission, which the handler turns into the same receipt.
				adm, err := r.d.Admit(deskP, conn, areq("cmd-1", w.Epoch, ref("lead-a", "L1"), OpStop))
				wantErr(t, err, ErrAlreadyAdmitted)
				if rc := adm.Receipt(nil); rc.CommandID != got.CommandID || rc.Admission != got.Admission {
					t.Fatalf("repeat: %+v", rc)
				}
				// A command that was not admitted before the end is forbidden,
				// and the handler never ran.
				h.mu.Lock()
				before := h.calls
				h.mu.Unlock()
				resp = pe.ask(t, line("cmd-2"))
				if resp.OK || resp.Error == nil || resp.Error.Code != clientapi.CodeForbidden {
					t.Fatalf("a command after the end: %+v", resp)
				}
				h.mu.Lock()
				after := h.calls
				h.mu.Unlock()
				if after != before || len(r.log.records()) != 1 {
					t.Fatalf("handler calls %d -> %d, records %d", before, after, len(r.log.records()))
				}
			})
		}
	})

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

		token, err := r.d.IssueView(deskP, st.Conn, ref("lead-a", "L1"))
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

func utoa(n uint64) string { return strconv.FormatUint(n, 10) }
