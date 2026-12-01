//go:build linux

package serve

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
)

// The cases of bound viewer tickets (CF01, slice 5). They run as subtests of
// TestCF01.
var boundCases = []struct {
	name string
	f    func(t *testing.T)
}{
	{"WriterIssueDenied", testWriterIssueDenied},
	{"WrongLaunchNoSnapshot", testWrongLaunchNoSnapshot},
	{"ScratchRefusesBound", testScratchRefusesBound},
	{"ManagedNeedsBound", testManagedNeedsBound},
}

// otherDeskConn is a desk connection hash that is not testDeskConn.
func otherDeskConn() string { return strings.Repeat("b2", 32) }

func encodeRequest(t *testing.T, r wire.Request) []byte {
	t.Helper()
	p, err := wire.EncodeRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// ticketRequest is a ticket request for role with a fresh ticket and the
// binding b (nil for none).
func ticketRequest(t *testing.T, role wire.Role, b *wire.AttachBinding) wire.Request {
	t.Helper()
	tk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	return wire.Request{Op: wire.OpTicket, Epoch: testEpoch, Role: role, Ticket: tk, Bind: b}
}

// ask sends one request payload on an authenticated control connection of the
// enrolled daemon and returns the answer.
func (m *mrig) ask(p []byte) wire.Response {
	t := m.t
	t.Helper()
	d := m.dialDaemon()
	d.handshake()
	d.mustSend(p)
	raw := d.read()
	resp, err := wire.DecodeResponse(raw)
	if err != nil {
		t.Fatalf("answer %s: %v", raw, err)
	}
	return resp
}

// scratchAsk sends one request payload on a control connection of a scratch
// holder and returns the answer.
func scratchAsk(t *testing.T, e *env, p []byte) wire.Response {
	t.Helper()
	raw := controlRoundTrip(t, pipeControl(t, e.srv), p)
	resp, err := wire.DecodeResponse(raw)
	if err != nil {
		t.Fatalf("answer %s: %v", raw, err)
	}
	return resp
}

// registry is a copy of the holder's registered tickets.
func registry(s *Server) []ticketRec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tickets)
}

// mustRefuse checks that an answer is the refusal code and that the registry
// of tickets is what it was.
func mustRefuse(t *testing.T, s *Server, before []ticketRec, resp wire.Response, code, what string) {
	t.Helper()
	if resp.OK || resp.Code != code {
		t.Errorf("%s: answer %+v, want the refusal %q", what, resp, code)
	}
	if after := registry(s); !reflect.DeepEqual(after, before) {
		t.Errorf("%s: the registry of tickets changed from %d to %d entries", what, len(before), len(after))
	}
}

func testWriterIssueDenied(t *testing.T) {
	// (a) A managed holder answers an authenticated writer ticket
	// writer-refused and registers nothing.
	m := newManaged(t)
	resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleWriter, nil)))
	mustRefuse(t, m.e.srv, nil, resp, wire.CodeWriterRefused, "a writer ticket")
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets, want 0", n)
	}
	// ... also while a bound viewer ticket is outstanding.
	m.issue(testDeskConn())
	before := registry(m.e.srv)
	resp = m.ask(encodeRequest(t, ticketRequest(t, wire.RoleWriter, nil)))
	mustRefuse(t, m.e.srv, before, resp, wire.CodeWriterRefused, "a writer ticket beside a viewer ticket")

	// (b) The bytes of a writer ticket with a binding do not decode as a
	// request: refused, no ticket. After the proof the managed holder reads a
	// frame that is not a request as the launch spec, which it refuses too.
	b := m.bindFor(testDeskConn())
	bound := ticketRequest(t, wire.RoleViewer, &b)
	raw := strings.Replace(string(encodeRequest(t, bound)), `"role":"viewer"`, `"role":"writer"`, 1)
	resp = m.ask([]byte(raw))
	if resp.OK || (resp.Code != wire.CodeBadRequest && resp.Code != string(wire.RefuseSpecDigest)) {
		t.Errorf("a writer ticket with a binding: %+v", resp)
	}
	if after := registry(m.e.srv); !reflect.DeepEqual(after, before) {
		t.Errorf("a writer ticket with a binding changed the registry")
	}
	// A scratch holder answers the same bytes bad-request.
	e := newEnv(t, "raw; say READY; wait")
	mustRefuse(t, e.srv, nil, scratchAsk(t, e, []byte(raw)), wire.CodeBadRequest, "scratch, a writer ticket with a binding")

	// (d) A scratch holder still registers and attaches a writer ticket
	// (the --scratch-writer path is unchanged).
	w := ticketRequest(t, wire.RoleWriter, nil)
	if resp := scratchAsk(t, e, encodeRequest(t, w)); !resp.OK {
		t.Fatalf("scratch, a writer ticket: %+v", resp)
	}
	c := e.attachWith(w.Ticket)
	if c.welcome.Role != wire.RoleWriter {
		t.Fatalf("the scratch writer attached as %q", c.welcome.Role)
	}
	c.waitSnapshots(1)
	e.srv.mu.Lock()
	writer := e.srv.writer
	e.srv.mu.Unlock()
	if writer == nil {
		t.Fatal("the scratch holder has no writer")
	}
}

func testWrongLaunchNoSnapshot(t *testing.T) {
	// (a) A bound ticket for another launch is answered wrong-launch: another
	// intent with the right role epoch, and another role epoch with the right
	// intent. Nothing is registered.
	m := newManaged(t)
	for _, c := range []struct {
		name   string
		launch wire.LaunchID
	}{
		{"another intent", wire.LaunchID{Epoch: m.binding.Epoch, Intent: otherIntent()}},
		{"another role epoch", wire.LaunchID{Epoch: m.binding.Epoch + 1, Intent: m.binding.Intent}},
		{"both", wire.LaunchID{Epoch: m.binding.Epoch + 1, Intent: otherIntent()}},
	} {
		b := wire.AttachBinding{DeskConn: testDeskConn(), Launch: c.launch}
		resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b)))
		mustRefuse(t, m.e.srv, nil, resp, wire.CodeWrongLaunch, c.name)
	}
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets, want 0", n)
	}
}

func testScratchRefusesBound(t *testing.T) {
	// On a scratch holder (no Enrolled), a bound ticket is answered
	// bad-request and not registered.
	e := newEnv(t, "raw; say READY; wait")
	b := wire.AttachBinding{DeskConn: testDeskConn(), Launch: cf01Binding().Launch()}
	resp := scratchAsk(t, e, encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b)))
	mustRefuse(t, e.srv, nil, resp, wire.CodeBadRequest, "scratch, a bound ticket")
	// A scratch holder with a LaunchAuth is no managed holder either.
	r := newRig(t)
	d := r.dial(t)
	d.handshake()
	d.mustSend(encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b)))
	if resp, err := wire.DecodeResponse(d.read()); err != nil || resp.OK || resp.Code != wire.CodeBadRequest {
		t.Errorf("a holder with a LaunchAuth and no Enrolled, a bound ticket: %+v, %v", resp, err)
	}
	if n := r.tickets(); n != 0 {
		t.Errorf("%d tickets, want 0", n)
	}
}

func testManagedNeedsBound(t *testing.T) {
	// On the managed rig an unbound viewer ticket is answered bad-request and
	// not registered.
	m := newManaged(t)
	resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleViewer, nil)))
	mustRefuse(t, m.e.srv, nil, resp, wire.CodeBadRequest, "an unbound viewer ticket")
	// A bound one is registered with its binding.
	tk := m.issue(testDeskConn())
	reg := registry(m.e.srv)
	if len(reg) != 1 || reg[0].ticket != tk || reg[0].role != wire.RoleViewer || reg[0].bind == nil || *reg[0].bind != m.bindFor(testDeskConn()) {
		t.Fatalf("the registry holds %d tickets after a bound one", len(reg))
	}
}
