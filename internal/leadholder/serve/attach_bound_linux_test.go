//go:build linux

package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/peercred"
)

// The cases of bound viewer tickets (CF01, slice 5). They run as subtests of
// TestCF01.
var boundCases = []struct {
	name string
	f    func(t *testing.T)
}{
	{"WriterIssueDenied", testWriterIssueDenied},
	{"CopiedChannel", testCopiedChannel},
	{"OneWinner", testOneWinner},
	{"OwnerOnly", testOwnerOnly},
	{"Expired", testExpired},
	{"WrongLaunchNoSnapshot", testWrongLaunchNoSnapshot},
	{"ScratchRefusesBound", testScratchRefusesBound},
	{"ManagedNeedsBound", testManagedNeedsBound},
	{"DeskConnNeverLogged", testDeskConnNeverLogged},
}

// otherDeskConn is a desk connection hash that is not testDeskConn.
func otherDeskConn() string { return strings.Repeat("b2", 32) }

// deskHash is a desk connection hash made from a label: test bytes with no
// repeating pattern, for the cases that look for them in what the holder
// writes.
func deskHash(label string) string {
	sum := sha256.Sum256([]byte("test desk connection " + label))
	return hex.EncodeToString(sum[:])
}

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

// refusalEvents counts the refusal events with reason code in the log so far.
func refusalEvents(e *env, code string) int {
	n := 0
	for _, ev := range e.eventsNow() {
		if ev.Event == eventlog.EventRefusal && ev.Reason == code {
			n++
		}
	}
	return n
}

// slotsFree checks that the holder has no writer and no viewer and that the
// session still runs.
func slotsFree(t *testing.T, e *env) {
	t.Helper()
	e.srv.mu.Lock()
	w, v := e.srv.writer, e.srv.viewer
	e.srv.mu.Unlock()
	if w != nil || v != nil {
		t.Errorf("a slot is taken after a refusal: writer %v, viewer %v", w != nil, v != nil)
	}
	select {
	case <-e.sess.Done():
		t.Error("the session was stopped")
	default:
	}
}

// expectRefusal sends a Hello on an attach connection and checks that the
// holder answers exactly one refused-ticket notice and then ends the
// connection: no Welcome, no Snapshot, no snapshot taken, both slots free,
// the session running, the refusal counted once and logged with the code. It
// returns the notice's payload.
func expectRefusal(t *testing.T, e *env, conn net.Conn, hello []byte, code string) []byte {
	t.Helper()
	snaps, refused, events := e.count(cntSnapshotsTaken), e.count(cntRefusedTicket), refusalEvents(e, code)
	if err := wire.Write(conn, wire.ToHolder, wire.TypeHello, hello); err != nil {
		t.Fatalf("send the Hello: %v", err)
	}
	rd := wire.NewReader(conn, wire.ToClient)
	f, err := rd.Next()
	if err != nil {
		t.Fatalf("%s: no answer: %v", code, err)
	}
	if f.Type != wire.TypeNotice {
		t.Fatalf("%s: a frame of type %q, want the notice", code, wire.TypeName(f.Type))
	}
	n, err := wire.DecodeNotice(f.Payload)
	if err != nil || n.Reason != wire.ReasonRefusedTicket || n.Text != "the ticket is not valid" {
		t.Fatalf("%s: notice %+v, %v", code, n, err)
	}
	if g, err := rd.Next(); err == nil {
		t.Fatalf("%s: a frame of type %q after the notice", code, wire.TypeName(g.Type))
	}
	e.waitCount(cntRefusedTicket, refused+1)
	if got := e.count(cntRefusedTicket); got != refused+1 {
		t.Errorf("%s: %s went from %d to %d", code, cntRefusedTicket, refused, got)
	}
	poll(t, func() string { return "a refusal event " + code }, func() bool { return refusalEvents(e, code) > events })
	if got := e.count(cntSnapshotsTaken); got != snaps {
		t.Errorf("%s: %s went from %d to %d", code, cntSnapshotsTaken, snaps, got)
	}
	slotsFree(t, e)
	return f.Payload
}

// mustAttach sends a Hello and reads the Welcome and then the frames up to
// the first Snapshot. It returns the Welcome.
func mustAttach(t *testing.T, conn net.Conn, hello []byte) wire.Welcome {
	t.Helper()
	if err := wire.Write(conn, wire.ToHolder, wire.TypeHello, hello); err != nil {
		t.Fatalf("send the Hello: %v", err)
	}
	rd := wire.NewReader(conn, wire.ToClient)
	f, err := rd.Next()
	if err != nil || f.Type != wire.TypeWelcome {
		t.Fatalf("the answer to a good Hello: %q %s, %v", wire.TypeName(f.Type), f.Payload, err)
	}
	w, err := wire.DecodeWelcome(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	for {
		f, err := rd.Next()
		if err != nil {
			t.Fatalf("no snapshot after the Welcome: %v", err)
		}
		if f.Type == wire.TypeSnapshot {
			return w
		}
	}
}

// attachBound attaches as the enrolled daemon with a bound Hello and returns
// the connection once the snapshot has come. The caller ends it with detach.
func (m *mrig) attachBound(ticket string, b wire.AttachBinding) *pipe {
	m.t.Helper()
	p := m.attach(m.daemon())
	if w := mustAttach(m.t, p.client, helloFor(m.t, ticket, &b)); w.Role != wire.RoleViewer {
		m.t.Fatalf("attached as %q", w.Role)
	}
	return p
}

// detach ends an attached connection and waits until the holder has let go.
func (p *pipe) detach() {
	p.client.Close()
	<-p.done
}

// plant registers a ticket by hand, under the hub lock.
func plant(s *Server, rec ticketRec) {
	s.mu.Lock()
	s.tickets = append(s.tickets, rec)
	s.mu.Unlock()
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

	// (c) A writer ticket planted with a binding is refused at attach: no
	// Welcome, and no writer.
	m2 := newManaged(t)
	tk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	pb := m2.bindFor(testDeskConn())
	plant(m2.e.srv, ticketRec{ticket: tk, role: wire.RoleWriter, bind: &pb, expires: time.Now().Add(time.Minute)})
	expectRefusal(t, m2.e, m2.attach(m2.daemon()).client, helloFor(t, tk, &pb), "attach-writer-refused")
	if n := m2.tickets(); n != 0 {
		t.Errorf("the planted ticket was not used up: %d tickets", n)
	}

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

func testCopiedChannel(t *testing.T) {
	m := newManaged(t)
	a, b := m.bindFor(testDeskConn()), m.bindFor(otherDeskConn())
	// A ticket for desk connection A presented with B: refused before
	// anything is sent.
	tk := m.issue(a.DeskConn)
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &b), "attach-desk-conn")
	// It is used up: presented again with A it is unknown.
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &a), "attach-ticket-unknown")
	// A fresh ticket for A presented with A gets the Welcome and a Snapshot.
	m.attachBound(m.issue(a.DeskConn), a)
}

func testOneWinner(t *testing.T) {
	m := newManaged(t)
	b := m.bindFor(deskHash("one winner"))
	tk := m.issue(b.DeskConn)
	snaps := m.e.count(cntSnapshotsTaken)
	conns := []*pipe{m.attach(m.daemon()), m.attach(m.daemon())}
	type result struct {
		first  byte
		notice wire.Notice
		snap   bool
		err    error
	}
	results := make([]result, len(conns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, p := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r := &results[i]
			if r.err = wire.Write(p.client, wire.ToHolder, wire.TypeHello, helloFor(t, tk, &b)); r.err != nil {
				return
			}
			rd := wire.NewReader(p.client, wire.ToClient)
			f, err := rd.Next()
			if r.err = err; err != nil {
				return
			}
			r.first = f.Type
			if f.Type == wire.TypeNotice {
				r.notice, r.err = wire.DecodeNotice(f.Payload)
				return
			}
			for f.Type != wire.TypeSnapshot {
				if f, r.err = rd.Next(); r.err != nil {
					return
				}
			}
			r.snap = true
		}()
	}
	close(start)
	wg.Wait()
	winner := -1
	for i, r := range results {
		if r.err != nil {
			t.Fatalf("attach %d: %v", i, r.err)
		}
		switch r.first {
		case wire.TypeWelcome:
			if winner >= 0 {
				t.Fatal("two Welcomes for one ticket")
			}
			if !r.snap {
				t.Fatal("the winner got no snapshot")
			}
			winner = i
		case wire.TypeNotice:
			if r.notice.Reason != wire.ReasonRefusedTicket {
				t.Fatalf("attach %d: notice %+v", i, r.notice)
			}
		default:
			t.Fatalf("attach %d: a frame of type %q", i, wire.TypeName(r.first))
		}
	}
	if winner < 0 {
		t.Fatal("no Welcome")
	}
	m.e.waitEvent("the loser's refusal", named(eventlog.EventRefusal, "attach-ticket-unknown"))
	if got := m.e.count(cntRefusedTicket); got != 1 {
		t.Errorf("%s is %d, want 1", cntRefusedTicket, got)
	}
	if got := m.e.count(cntSnapshotsTaken); got != snaps+1 {
		t.Errorf("%s went from %d to %d, want one more", cntSnapshotsTaken, snaps, got)
	}
	m.e.srv.mu.Lock()
	viewer, writer := m.e.srv.viewer, m.e.srv.writer
	m.e.srv.mu.Unlock()
	if viewer == nil || writer != nil {
		t.Fatalf("after one Welcome: viewer %v, writer %v", viewer != nil, writer != nil)
	}
	// After the winner detaches, a ticket for another desk connection is
	// registered and attaches.
	conns[winner].detach()
	other := m.bindFor(deskHash("after the winner"))
	m.attachBound(m.issue(other.DeskConn), other)
}

func testOwnerOnly(t *testing.T) {
	m := newManaged(t)
	b := m.bindFor(testDeskConn())
	tk := m.issue(b.DeskConn)
	hello := helloFor(t, tk, &b)
	for _, c := range []struct {
		name string
		cred peercred.Cred
	}{
		{"the holder's user", daemonWith(func(c *peercred.Cred) { c.UID = euid32() })(m)},
		{"another user", daemonWith(func(c *peercred.Cred) { c.UID++ })(m)},
		{"the daemon's user in another cgroup", daemonWith(func(c *peercred.Cred) { c.Cgroup = "/system.slice/other.service" })(m)},
	} {
		before := m.e.count(cntRefusedUID)
		p := m.attach(c.cred)
		sent := make(chan error, 1)
		go func() { sent <- wire.Write(p.client, wire.ToHolder, wire.TypeHello, hello) }()
		<-p.done
		p.client.Close()
		<-sent
		if r, w := p.server.reads.Load(), p.server.writes.Load(); r != 0 || w != 0 {
			t.Errorf("%s: the holder read %d and wrote %d times", c.name, r, w)
		}
		if got := m.e.count(cntRefusedUID); got != before+1 {
			t.Errorf("%s: %s went from %d to %d", c.name, cntRefusedUID, before, got)
		}
		if n := m.tickets(); n != 1 {
			t.Fatalf("%s: the ticket was used up (%d tickets)", c.name, n)
		}
		slotsFree(t, m.e)
	}
	if got := m.e.count(cntRefusedTicket); got != 0 {
		t.Errorf("%s is %d", cntRefusedTicket, got)
	}
	// The daemon's presentation then gets the Welcome.
	m.attachBound(tk, b).detach()
	// A control connection of a peer that is not enrolled cannot register a
	// ticket: it is refused before any read.
	req := encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b))
	before := m.e.count(cntControlPeer)
	p := m.control(daemonWith(func(c *peercred.Cred) { c.UID++ })(m))
	sent := make(chan error, 1)
	go func() { sent <- wire.Write(p.client, wire.ControlRequests, wire.TypeRequest, req) }()
	<-p.done
	p.client.Close()
	<-sent
	if r, w := p.server.reads.Load(), p.server.writes.Load(); r != 0 || w != 0 {
		t.Errorf("control: the holder read %d and wrote %d times", r, w)
	}
	if got := m.e.count(cntControlPeer); got != before+1 {
		t.Errorf("%s went from %d to %d", cntControlPeer, before, got)
	}
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets after a control connection that is not enrolled", n)
	}
}

func testExpired(t *testing.T) {
	clock := &fakeClock{t: time.Now()}
	m := newManaged(t, func(c *Config) { c.Now = clock.Now })
	if m.e.srv.cfg.TicketLifetime != DefaultTicketLifetime || DefaultTicketLifetime != 30*time.Second {
		t.Fatalf("the ticket lifetime is %v (default %v), want 30s", m.e.srv.cfg.TicketLifetime, DefaultTicketLifetime)
	}
	life := m.e.srv.cfg.TicketLifetime
	b := m.bindFor(testDeskConn())
	// One nanosecond before its lifetime the ticket attaches.
	tk := m.issue(b.DeskConn)
	clock.advance(life - time.Nanosecond)
	p := m.attach(m.daemon())
	if f := sayBound(t, p.client, tk, &b); f.Type != wire.TypeWelcome {
		t.Fatalf("a ticket 1ns before its lifetime: a frame of type %q", wire.TypeName(f.Type))
	}
	p.detach()
	// At exactly its lifetime, and after it, it is refused.
	for _, d := range []time.Duration{life, life + time.Nanosecond} {
		tk := m.issue(b.DeskConn)
		clock.advance(d)
		expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &b), "attach-ticket-expired")
	}
}

func testWrongLaunchNoSnapshot(t *testing.T) {
	// (a) A bound ticket for another launch is answered wrong-launch: another
	// intent with the right role epoch, and another role epoch with the right
	// intent. Nothing is registered.
	m := newManaged(t)
	others := []struct {
		name   string
		launch wire.LaunchID
	}{
		{"another intent", wire.LaunchID{Epoch: m.binding.Epoch, Intent: otherIntent()}},
		{"another role epoch", wire.LaunchID{Epoch: m.binding.Epoch + 1, Intent: m.binding.Intent}},
		{"both", wire.LaunchID{Epoch: m.binding.Epoch + 1, Intent: otherIntent()}},
	}
	for _, c := range others {
		b := wire.AttachBinding{DeskConn: testDeskConn(), Launch: c.launch}
		resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleViewer, &b)))
		mustRefuse(t, m.e.srv, nil, resp, wire.CodeWrongLaunch, c.name)
	}
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets, want 0", n)
	}
	// (b) A registered ticket presented with the right desk connection and
	// another launch is refused before anything is sent.
	good := m.bindFor(testDeskConn())
	for _, c := range others {
		tk := m.issue(good.DeskConn)
		bad := wire.AttachBinding{DeskConn: good.DeskConn, Launch: c.launch}
		expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &bad), "attach-launch")
	}
	// A ticket planted for another launch, presented with that binding: the
	// launch is not the holder's.
	for _, c := range others {
		tk, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		bad := wire.AttachBinding{DeskConn: good.DeskConn, Launch: c.launch}
		plant(m.e.srv, ticketRec{ticket: tk, role: wire.RoleViewer, bind: &bad, expires: time.Now().Add(time.Minute)})
		expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &bad), "attach-launch")
	}
	// The right launch still attaches.
	m.attachBound(m.issue(good.DeskConn), good)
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
	// An unbound ticket presented with a bound Hello is refused.
	unbound := ticketRequest(t, wire.RoleViewer, nil)
	if resp := scratchAsk(t, e, encodeRequest(t, unbound)); !resp.OK {
		t.Fatalf("scratch, an unbound ticket: %+v", resp)
	}
	conn := e.dialAttach()
	_ = conn.SetDeadline(time.Now().Add(patience))
	expectRefusal(t, e, conn, helloFor(t, unbound.Ticket, &b), "attach-unbound")
	// An unbound ticket and Hello still attach.
	c := e.attach(wire.RoleViewer)
	c.waitSnapshots(1)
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
	// Presented with a Hello without a binding it is refused.
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, nil), "attach-unbound")
	// A ticket planted without a binding is refused with a bound Hello too.
	b := m.bindFor(testDeskConn())
	tk2, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	plant(m.e.srv, ticketRec{ticket: tk2, role: wire.RoleViewer, expires: time.Now().Add(time.Minute)})
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk2, &b), "attach-unbound")
	// The matching Hello gets the Welcome and a Snapshot.
	m.attachBound(m.issue(b.DeskConn), b)
}

func testDeskConnNeverLogged(t *testing.T) {
	m := newManaged(t)
	a, b := m.bindFor(deskHash("A")), m.bindFor(deskHash("B"))
	var said [][]byte // every answer and notice the holder gave
	var tickets []string
	ask := func(r wire.Request, code string) {
		t.Helper()
		resp := m.ask(encodeRequest(t, r))
		if resp.OK != (code == "") || resp.Code != code {
			t.Fatalf("answer %+v, want %q", resp, code)
		}
		p, err := wire.EncodeResponse(resp)
		if err != nil {
			t.Fatal(err)
		}
		said = append(said, p)
		tickets = append(tickets, r.Ticket)
	}
	refuse := func(tk string, h *wire.AttachBinding, code string) {
		t.Helper()
		said = append(said, expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, h), code))
	}
	other := a
	other.Launch.Intent = otherIntent()
	ask(ticketRequest(t, wire.RoleViewer, &other), wire.CodeWrongLaunch)
	ask(ticketRequest(t, wire.RoleViewer, nil), wire.CodeBadRequest)
	ask(ticketRequest(t, wire.RoleWriter, nil), wire.CodeWriterRefused)
	for _, c := range []struct {
		hello *wire.AttachBinding
		code  string
	}{{&b, "attach-desk-conn"}, {nil, "attach-unbound"}, {&other, "attach-launch"}} {
		r := ticketRequest(t, wire.RoleViewer, &a)
		ask(r, "")
		refuse(r.Ticket, c.hello, c.code)
	}
	good := ticketRequest(t, wire.RoleViewer, &a)
	ask(good, "")
	m.attachBound(good.Ticket, a).detach()
	m.e.waitEvent("the detach", named(eventlog.EventDetach, ""))

	var haystack []string
	for _, p := range said {
		haystack = append(haystack, string(p))
	}
	files, err := os.ReadDir(m.e.logDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if p, err := os.ReadFile(filepath.Join(m.e.logDir, f.Name())); err == nil {
			haystack = append(haystack, string(p))
		}
	}
	for _, ev := range m.e.eventsNow() {
		haystack = append(haystack, fmt.Sprintf("%+v", ev))
	}
	for k, v := range m.e.sess.Counters() {
		haystack = append(haystack, fmt.Sprintf("%s=%d", k, v))
	}
	var secrets []string
	for _, h := range []string{a.DeskConn, b.DeskConn} {
		for i := 0; i+16 <= len(h); i++ {
			secrets = append(secrets, h[i:i+16])
		}
	}
	secrets = append(secrets, tickets...)
	secrets = append(secrets, other.Launch.Intent, a.Launch.Intent)
	for _, s := range secrets {
		for _, h := range haystack {
			if strings.Contains(h, s) || strings.Contains(h, strings.ToUpper(s)) {
				t.Errorf("%.16q... appears in %.80q", s, h)
			}
		}
	}
	// The refusals of the attach checks carry the code as the reason.
	for _, code := range []string{"attach-desk-conn", "attach-unbound", "attach-launch"} {
		if refusalEvents(m.e, code) != 1 {
			t.Errorf("%d refusal events %q, want 1", refusalEvents(m.e, code), code)
		}
	}
}
