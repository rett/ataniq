package leaddaemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// view.open over the real managed server and desk control of the view relay's
// rig, and the bound viewer ticket against the PK-4 fake holder.

// vrInner is the managed handler under view.open: it lists the principal's
// rows with no operation, and one aggregate target that is not a lead.
type vrInner struct{ rows *vrRows }

const vrAggregate = "directory/test"

const vrOpenParams = `{"v":2,"launch":"launch/7/` + vrIntent + `"}`

func (h vrInner) Capabilities(ctx context.Context) (clientapi.TargetCapabilities, error) {
	p, _ := clientapi.PrincipalFromContext(ctx)
	caps := clientapi.TargetCapabilities{vrAggregate: {clientapi.OpDirectoryList}}
	h.rows.mu.Lock()
	defer h.rows.mu.Unlock()
	for t := range h.rows.m[p] {
		caps[string(t)] = []string{}
	}
	return caps, nil
}

func (h vrInner) HandleManaged(context.Context, string, string, json.RawMessage) (any, *clientapi.ErrorBody) {
	return map[string]bool{"inner": true}, nil
}

// vrTokens is the desk control as view.open sees it, counting the tokens
// asked for; err, when set, is every IssueView's answer.
type vrTokens struct {
	d      *deskcontrol.Desk
	issued atomic.Int32
	err    error
}

func (k *vrTokens) IssueView(p deskcontrol.Principal, conn clientapi.ConnID, ref deskcontrol.TargetRef) (string, error) {
	k.issued.Add(1)
	if k.err != nil {
		return "", k.err
	}
	return k.d.IssueView(p, conn, ref)
}

func (k *vrTokens) State(p deskcontrol.Principal) deskcontrol.State { return k.d.State(p) }

// newViewOpenRig is the relay's rig whose handler is view.open over vrInner.
func newViewOpenRig(t *testing.T, err error) (*vrRig, *vrTokens) {
	t.Helper()
	k := &vrTokens{err: err}
	r := newVRRig(t, vrOpts{handler: func(r *vrRig) clientapi.ManagedHandler {
		k.d = r.desk
		return ViewOpen{Tokens: k}.Wrap(vrInner{r.rows})
	}})
	return r, k
}

// ask sends one request on a control stream and reads its answer.
func (pe *vrPeer) ask(t *testing.T, target, op, params string) clientapi.Response {
	t.Helper()
	req := `{"protocol":"ataniq.client/2","request_id":"r","target":` + strconv.Quote(target) + `,"op":"` + op + `"`
	if params != "" {
		req += `,"params":` + params
	}
	_ = pe.c.SetDeadline(time.Now().Add(vrPatience))
	defer pe.c.SetDeadline(time.Time{})
	if _, err := pe.c.Write([]byte(req + "}\n")); err != nil {
		t.Fatal(err)
	}
	line, err := pe.br.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var resp clientapi.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("answer %s: %v", line, err)
	}
	return resp
}

// viewOpen asks view.open for target and returns the token, or the error
// code.
func (pe *vrPeer) viewOpen(t *testing.T, target, params string) (string, clientapi.ErrorCode) {
	t.Helper()
	resp := pe.ask(t, target, viewwire.OpViewOpen, params)
	if !resp.OK {
		return "", resp.Error.Code
	}
	tok, err := viewwire.DecodeOpenResult(resp.Result)
	if err != nil {
		t.Fatalf("result %s: %v", resp.Result, err)
	}
	return tok, ""
}

func TestBoundDeskViewReplacement(t *testing.T) {
	for name, next := range map[string]wire.LaunchID{
		"intent":  {Epoch: 7, Intent: vrIntent[:31] + "e"},
		"epoch":   {Epoch: 8, Intent: vrIntent},
		"missing": {},
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := newViewOpenRig(t, nil)
			target, h := r.holder(vrOwner, "alpha")
			_, ctl := r.control(vrOwner)
			tok, code := ctl.viewOpen(t, target, vrOpenParams)
			if code != "" || tok == "" {
				t.Fatalf("original open: %q", code)
			}
			// Replace both the current row and the holder before consuming
			// the token. Even the same epoch can name another intent.
			var current deskcontrol.LaunchID
			if next.Epoch != 0 {
				current = deskLaunchOf(next.Epoch, next.Intent)
			}
			r.rows.mu.Lock()
			r.rows.m[vrOwner][deskcontrol.Target(target)] = current
			r.rows.mu.Unlock()
			h.launch = next
			if stale, code := ctl.viewOpen(t, target, vrOpenParams); stale != "" || code != clientapi.CodeForbidden {
				t.Fatalf("stale selection at issuance: %q", code)
			}
			r.mustView(vrOwner, tok).ended(t, viewwire.EndNoLaunch)
			if _, err := r.openView(vrOwner, tok, false); err == nil {
				t.Fatal("refused stream left the token reusable")
			}
			if tickets, dials := h.counts(); len(tickets) != 0 || dials != 0 {
				t.Fatalf("replacement received %d tickets and %d dials", len(tickets), dials)
			}
			if current == "" {
				return
			}
			// A fresh selection can view the replacement. Both the ticket
			// and attach Hello must name that same full launch.
			params, err := viewwire.OpenParams(clientapi.DirectoryLaunch{Epoch: next.Epoch, Intent: next.Intent})
			if err != nil {
				t.Fatal(err)
			}
			fresh, code := ctl.viewOpen(t, target, string(params))
			if code != "" || fresh == tok {
				t.Fatalf("fresh open: %q", code)
			}
			v := r.mustView(vrOwner, fresh)
			hc := h.accept(t)
			hello := hc.hello(t)
			tickets, dials := h.counts()
			if len(tickets) != 1 || dials != 1 || hello.Bind == nil || hello.Bind.Launch != next || !hello.Bind.Equal(tickets[0].bind) {
				t.Fatal("new viewer not bound to the replacement")
			}
			w := vrWelcome()
			w.Epoch = next.Epoch
			hc.send(t, wire.TypeWelcome, vrWelcomePayload(t, w))
			v.frame(t, wire.TypeWelcome)
			hc.c.Close()
			v.ended(t, viewwire.EndHolderEnded)
		})
	}
}

func testViewOpenIssuesToken(t *testing.T) {
	r, k := newViewOpenRig(t, nil)
	target, h := r.holder(vrOwner, "alpha")
	_, ctl := r.control(vrOwner)
	tok, code := ctl.viewOpen(t, target, vrOpenParams)
	if code != "" || viewwire.CheckToken(tok) != nil || k.issued.Load() != 1 {
		t.Fatalf("view.open: token %d characters, code %q", len(tok), code)
	}
	// The Desk resolves the token once: it opens one view stream.
	h.script(ErrViewHolderRefused)
	r.mustView(vrOwner, tok).ended(t, viewwire.EndHolderRefused)
	if _, err := r.openView(vrOwner, tok, false); err == nil {
		t.Fatal("the token opened a second view stream")
	}
	if tickets, _ := h.counts(); len(tickets) != 1 {
		t.Fatalf("%d tickets", len(tickets))
	}
	// Two asks give two tokens.
	tok2, _ := ctl.viewOpen(t, target, vrOpenParams)
	if tok2 == "" || tok2 == tok {
		t.Fatal("a second view.open did not give a new token")
	}
}

func testViewOpenCapabilityOnLeadsOnly(t *testing.T) {
	r, _ := newViewOpenRig(t, nil)
	ta, _ := r.holder(vrOwner, "alpha")
	tb, _ := r.holder(vrOwner, "beta")
	_, ctl := r.control(vrOwner)
	resp := ctl.ask(t, "", clientapi.OpHello, "")
	var hello clientapi.ManagedHelloResult
	if !resp.OK || json.Unmarshal(resp.Result, &hello) != nil {
		t.Fatalf("hello: %+v", resp)
	}
	want := clientapi.TargetCapabilities{
		ta: {viewwire.OpViewOpen}, tb: {viewwire.OpViewOpen}, vrAggregate: {clientapi.OpDirectoryList},
	}
	if len(hello.Capabilities) != len(want) {
		t.Fatalf("capabilities %v", hello.Capabilities)
	}
	for target, ops := range want {
		if !slices.Equal(hello.Capabilities[target], ops) {
			t.Fatalf("capabilities of %s: %v, want %v", target, hello.Capabilities[target], ops)
		}
	}
	// Not on a target that is not a lead, nor on one the inner handler
	// does not list.
	if _, code := ctl.viewOpen(t, vrAggregate, vrOpenParams); code != clientapi.CodeForbidden {
		t.Fatalf("view.open on the aggregate: %q", code)
	}
	if _, code := ctl.viewOpen(t, vrTarget("gamma"), vrOpenParams); code != clientapi.CodeForbidden {
		t.Fatalf("view.open on an unlisted lead: %q", code)
	}
	// Other operations pass to the inner handler unchanged.
	if resp := ctl.ask(t, vrAggregate, clientapi.OpDirectoryList, ""); !resp.OK || string(resp.Result) != `{"inner":true}` {
		t.Fatalf("directory.list: %+v", resp)
	}
	// The wrapper does not change the inner handler's lists.
	inner := vrInner{r.rows}
	caps, _ := inner.Capabilities(context.Background())
	ViewOpen{}.Wrap(inner).Capabilities(context.Background())
	if got, _ := inner.Capabilities(context.Background()); len(got) != len(caps) || len(got[vrAggregate]) != 1 {
		t.Fatalf("the inner capabilities changed: %v", got)
	}
}

func testViewOpenRefusals(t *testing.T) {
	r, k := newViewOpenRig(t, nil)
	target, _ := r.holder(vrOwner, "alpha")
	_, ctl := r.control(vrOwner)
	// No principal or connection in the context.
	if _, fail := (ViewOpen{Tokens: k}).Wrap(vrInner{r.rows}).HandleManaged(context.Background(), target, viewwire.OpViewOpen, json.RawMessage(vrOpenParams)); fail == nil || fail.Code != clientapi.CodeForbidden {
		t.Fatalf("no connection: %+v", fail)
	}
	// Bad params.
	for _, p := range []string{"", `{}`, `{"v":1}`, `{"v":2}`, `{"v":1,"x":1}`, `{"V":1}`, `{"v":null}`, `{"v":"1"}`} {
		if _, code := ctl.viewOpen(t, target, p); code != clientapi.CodeForbidden {
			t.Fatalf("params %q: %q", p, code)
		}
	}
	// Too many unused tokens.
	if k.issued.Load() != 0 {
		t.Fatal("invalid params reached token issuance")
	}
	for i := 0; i < deskcontrol.DefaultMaxViewTokens; i++ {
		if _, code := ctl.viewOpen(t, target, vrOpenParams); code != "" {
			t.Fatalf("token %d: %q", i, code)
		}
	}
	if _, code := ctl.viewOpen(t, target, vrOpenParams); code != viewwire.CodeViewBusy {
		t.Fatalf("over the token limit: %q", code)
	}
	// A plain v2 stream (no control connection of the desk): forbidden.
	plain := clientapi.NewManagedServer(ViewOpen{Tokens: k}.Wrap(vrInner{r.rows}), clientapi.ManagedOptions{
		ResolvePrincipal: func(context.Context, net.Conn) (clientapi.Principal, error) { return vrOwner, nil },
	})
	srv, cli := net.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		plain.ServeConn(context.Background(), srv)
	}()
	t.Cleanup(func() { cli.Close(); <-done })
	if _, code := (&vrPeer{c: cli, br: bufio.NewReader(cli)}).viewOpen(t, target, vrOpenParams); code != clientapi.CodeForbidden {
		t.Fatalf("a plain stream: %q", code)
	}

	// A principal locked from the seat, then on a new control connection:
	// forbidden, and no token is asked for.
	if err := r.desk.LockFromSeat(vrOwner); err != nil {
		t.Fatal(err)
	}
	<-ctl.ended
	_, ctl2 := r.control(vrOwner)
	before := k.issued.Load()
	if _, code := ctl2.viewOpen(t, target, vrOpenParams); code != clientapi.CodeForbidden {
		t.Fatalf("locked: %q", code)
	}
	if k.issued.Load() != before {
		t.Fatal("a token was asked for a locked principal")
	}

	// No randomness: internal.
	r, _ = newViewOpenRig(t, deskcontrol.ErrRandomness)
	target, _ = r.holder(vrOwner, "alpha")
	_, ctl = r.control(vrOwner)
	if _, code := ctl.viewOpen(t, target, vrOpenParams); code != clientapi.CodeInternal {
		t.Fatalf("no randomness: %q", code)
	}
}

// vrPK4 is a PK-4 fake holder whose answer to the request after the proof is
// resp (nil: the fake's own answer).
func vrPK4(t *testing.T, resp *wire.Response) (*pk4Holder, *pk4Net, *pk4Fake) {
	t.Helper()
	f := pk4NewFake(t)
	if resp != nil {
		f.answer = func(wire.LaunchAuthOffer, wire.LaunchAuthProof) []byte {
			p, err := wire.EncodeResponse(*resp)
			if err != nil {
				t.Error(err)
			}
			return p
		}
	}
	n := pk4NewNet(f.peer)
	return pk4MustHolder(t, pk4Config0(n.dial)), n, f
}

func testViewPK4TicketCall(t *testing.T) {
	ticket := strings.Repeat("7e", 32)
	deskConn := strings.Repeat("c3", 32)
	check := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			return
		}
		for _, secret := range []string{ticket, deskConn, pk4TestBinding().Intent} {
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("the error holds a secret: %v", err)
			}
		}
	}
	// One authenticated exchange carries exactly the ticket request.
	h, n, f := vrPK4(t, nil)
	bind := wire.AttachBinding{DeskConn: deskConn, Launch: f.binding.Launch()}
	if err := h.viewTicket(context.Background(), ticket, bind); err != nil {
		t.Fatal(err)
	}
	seen := n.wait(t)
	if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 {
		t.Fatalf("%d connections, the first with %d frames", len(seen), len(seen[0].frames))
	}
	req, err := wire.DecodeRequest(seen[0].frames[2])
	if err != nil || req.Op != wire.OpTicket || req.Role != wire.RoleViewer || req.Ticket != ticket ||
		req.Epoch != f.binding.Epoch || req.Bind == nil || !req.Bind.Equal(bind) || req.CommandID != "" {
		t.Fatalf("the request is not the bound viewer ticket: %v", err)
	}
	// The answers map.
	for _, c := range []struct {
		code string
		want error
	}{
		{wire.CodeBusy, ErrViewHolderBusy},
		{wire.CodeWriterRefused, ErrViewHolderRefused},
		{wire.CodeWrongLaunch, ErrViewHolderRefused},
		{wire.CodeFenced, ErrViewHolderRefused},
		{wire.CodeBadRequest, ErrViewHolderRefused},
		{wire.CodeWrongEpoch, nil},
	} {
		h, n, _ := vrPK4(t, &wire.Response{Code: c.code, Text: "no"})
		err := h.viewTicket(context.Background(), ticket, bind)
		n.wait(t)
		check(t, err)
		switch {
		case c.want != nil && !errors.Is(err, c.want):
			t.Fatalf("%s: %v", c.code, err)
		case c.want == nil && (err == nil || errors.Is(err, ErrViewHolderBusy) || errors.Is(err, ErrViewHolderRefused)):
			t.Fatalf("%s: %v, want an unreachable holder", c.code, err)
		}
	}
	// A holder that cannot authenticate gets only the offer, and is
	// unreachable.
	n = pk4NewNet(func(conn net.Conn, r *wire.Reader, s *pk4Seen) {
		s.next(r)
		pk4Respond(conn, wire.Response{Code: string(wire.RefuseAuthUnavailable)})
		s.next(r)
	})
	err = pk4MustHolder(t, pk4Config0(n.dial)).viewTicket(context.Background(), ticket, bind)
	var ue *pk4UnauthenticatedError
	if !errors.As(err, &ue) || errors.Is(err, ErrViewHolderBusy) || errors.Is(err, ErrViewHolderRefused) {
		t.Fatalf("an unauthenticated holder: %v", err)
	}
	check(t, err)
	if seen := n.wait(t); len(seen) != 1 || len(seen[0].frames) != 1 || seen[0].proved {
		t.Fatal("more than the offer went to an unauthenticated holder")
	}
	// A malformed ticket sends nothing.
	n = pk4NewNet(f.peer)
	if err := pk4MustHolder(t, pk4Config0(n.dial)).viewTicket(context.Background(), "nope", bind); err == nil {
		t.Fatal("a malformed ticket was taken")
	}
	if len(n.wait(t)) != 0 {
		t.Fatal("a malformed ticket dialled the holder")
	}
}

func testViewFilesUntaggedNoPaths(t *testing.T) {
	allowed := map[string]bool{
		"ataniq/internal/clientapi": true, "ataniq/internal/deskcontrol": true,
		"ataniq/internal/leadholder/wire": true, "ataniq/internal/viewwire": true,
	}
	forbiddenStd := map[string]bool{
		"os": true, "os/exec": true, "syscall": true, "golang.org/x/sys/unix": true, "path": true,
		"path/filepath": true, "log": true, "log/slog": true,
	}
	forbiddenNames := map[string]bool{
		"TypeInput": true, "TypePaste": true, "TypeResize": true, "OpInject": true, "OpInterrupt": true,
		"OpReleaseWriter": true, "OpStop": true, "OpDrain": true, "RoleWriter": true,
	}
	for _, name := range []string{"managed_viewrelay_linux.go", "managed_viewopen_linux.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
				t.Errorf("%s has a build constraint line", name)
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			first, _, _ := strings.Cut(p, "/")
			if forbiddenStd[p] || (!allowed[p] && (strings.Contains(first, ".") || first == "ataniq")) {
				t.Errorf("%s imports %s", name, p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == "wire" && forbiddenNames[sel.Sel.Name] {
					t.Errorf("%s names wire.%s", name, sel.Sel.Name)
				}
			}
			return true
		})
	}
}
