//go:build linux

package serve

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
)

// The cases of the drain of a managed holder (CF01, slice 6a). They run as
// subtests of TestCF01.
var drainCases = []struct {
	name string
	f    func(t *testing.T)
}{
	{"SendInFlight", testDrainSendInFlight},
	{"RemovedSenderJoined", testDrainRemovedSenderJoined},
	{"HalfOpen", testDrainHalfOpen},
	{"OtherDeviceSurvives", testDrainOtherDeviceSurvives},
	{"DrainReceipt", testDrainReceipt},
	{"FencedConnRefused", testDrainFencedConnRefused},
	{"ScratchRefusesDrain", testDrainScratchRefuses},
	{"DrainNeverLogsDeskConn", testDrainNeverLogsDeskConn},
}

// drainRequest is a drain order for revision rev (the id is made from it),
// this holder's launch and the desk connections conns.
func (m *mrig) drainRequest(rev uint64, conns ...string) wire.Request {
	return wire.Request{Op: wire.OpDrain, Epoch: testEpoch, Drain: &wire.DrainOrder{
		RevokeID: fmt.Sprintf("%032x", 0xd0<<16|rev), Revision: rev, Launch: m.binding.Launch(), DeskConns: conns,
	}}
}

// drain asks the holder to drain conns, as the enrolled daemon.
func (m *mrig) drain(rev uint64, conns ...string) wire.Response {
	m.t.Helper()
	return m.ask(encodeRequest(m.t, m.drainRequest(rev, conns...)))
}

// mustReceipt checks that an answer is the receipt of revision rev with the
// counts, for this holder's launch.
func (m *mrig) mustReceipt(resp wire.Response, rev uint64, viewers, tickets int) {
	m.t.Helper()
	d := resp.Drain
	if !resp.OK || d == nil {
		m.t.Fatalf("answer %+v, want a receipt", resp)
	}
	want := wire.DrainReceipt{
		RevokeID: fmt.Sprintf("%032x", 0xd0<<16|rev), Revision: rev, Launch: m.binding.Launch(), Viewers: viewers, Tickets: tickets,
	}
	if *d != want {
		m.t.Fatalf("receipt %+v, want %+v", *d, want)
	}
}

func fencedNow(s *Server) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.fenced)
}

func viewerNow(s *Server) (*client, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.viewer, len(s.clients)
}

func running(t *testing.T, e *env) {
	t.Helper()
	select {
	case <-e.sess.Done():
		t.Fatal("the session was stopped")
	default:
	}
}

// helloAndWelcome sends a Hello and reads the Welcome only.
func helloAndWelcome(t *testing.T, p *pipe, ticket string, b wire.AttachBinding) {
	t.Helper()
	if err := wire.Write(p.client, wire.ToHolder, wire.TypeHello, helloFor(t, ticket, &b)); err != nil {
		t.Fatalf("send the Hello: %v", err)
	}
	f, err := wire.NewReader(p.client, wire.ToClient).Next()
	if err != nil || f.Type != wire.TypeWelcome {
		t.Fatalf("the answer to a good Hello: %q, %v", wire.TypeName(f.Type), err)
	}
}

// mustEnd reads the client end of a connection until it ends and checks that
// it ended with EOF, and returns what came before it.
func mustEnd(t *testing.T, p *pipe) int {
	t.Helper()
	n := 0
	buf := make([]byte, 4096)
	for {
		m, err := p.client.Read(buf)
		n += m
		if err == nil {
			continue
		}
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
			t.Fatalf("the connection did not end: %v", err)
		}
		return n
	}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(patience):
		t.Fatalf("%s did not happen", what)
	}
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func testDrainSendInFlight(t *testing.T) {
	m := newManaged(t)
	a, b := m.bindFor(deskHash("send A")), m.bindFor(deskHash("send B"))
	tk := m.issue(a.DeskConn)
	p := m.attach(m.daemon())
	snaps := m.e.count(cntSnapshotsTaken)
	// The viewer reads the Welcome and then stops reading, so the sender is
	// caught writing the Snapshot into the pipe.
	helloAndWelcome(t, p, tk, a)
	w0 := p.server.writes.Load()
	poll(t, func() string { return "the sender to write the snapshot" }, func() bool { return p.server.writes.Load() > w0 })
	m.e.waitCount(cntSnapshotsTaken, snaps+1)
	cl, _ := viewerNow(m.e.srv)
	if cl == nil {
		t.Fatal("no viewer is attached")
	}

	resp := m.drain(3, a.DeskConn)
	m.mustReceipt(resp, 3, 1, 0)
	// When the receipt was read, the sender had returned.
	if !isClosed(cl.done) {
		t.Error("the receipt came before the viewer's sender returned")
	}
	if v, n := viewerNow(m.e.srv); v != nil || n != 0 {
		t.Errorf("after the receipt: viewer %v, %d clients", v != nil, n)
	}
	writes := p.server.writes.Load()
	snapsAfter := m.e.count(cntSnapshotsTaken)
	// Only bytes already in flight reach the client, and then it ends.
	mustEnd(t, p)
	waitClosed(t, p.done, "the end of the connection function")
	if got := p.server.writes.Load(); got != writes {
		t.Errorf("the holder wrote %d times after the receipt", got-writes)
	}
	if got := m.e.count(cntSnapshotsTaken); got != snapsAfter {
		t.Errorf("%s went from %d to %d after the receipt", cntSnapshotsTaken, snapsAfter, got)
	}
	if got := m.e.count(cntViewersDrained); got != 1 {
		t.Errorf("%s is %d, want 1", cntViewersDrained, got)
	}
	running(t, m.e)
	// A fresh ticket for another desk connection attaches and gets a Snapshot.
	m.attachBound(m.issue(b.DeskConn), b)
}

// A viewer the hub took out on its own (an overflow while its snapshot was
// unsent) has a sender that may still be writing a frame it took before the
// removal; a drain that names its desk connection closes the socket and
// answers only after that sender returned, though nothing is attached.
func testDrainRemovedSenderJoined(t *testing.T) {
	// The hub's own close comes later, so the drain's close ends the sender.
	m := newManaged(t, func(c *Config) { c.NoticeWait = time.Hour })
	a := m.bindFor(deskHash("removed A"))
	tk := m.issue(a.DeskConn)
	p := m.attach(m.daemon())
	snaps := m.e.count(cntSnapshotsTaken)
	helloAndWelcome(t, p, tk, a) // then the test stops reading
	w0 := p.server.writes.Load()
	poll(t, func() string { return "the sender to write the snapshot" }, func() bool { return p.server.writes.Load() > w0 })
	m.e.waitCount(cntSnapshotsTaken, snaps+1)
	cl, _ := viewerNow(m.e.srv)
	if cl == nil {
		t.Fatal("no viewer is attached")
	}
	s := m.e.srv
	s.mu.Lock()
	unsent := cl.snapUnsent
	if unsent {
		s.overflowLocked(cl) // an overflow while the snapshot is unsent: too slow
	}
	s.mu.Unlock()
	if !unsent {
		t.Fatal("the snapshot is not in flight")
	}
	if v, n := viewerNow(s); v != nil || n != 0 {
		t.Fatalf("after the overflow: viewer %v, %d clients", v != nil, n)
	}
	if isClosed(cl.done) {
		t.Fatal("the sender returned before the drain")
	}

	resp := m.drain(4, a.DeskConn)
	m.mustReceipt(resp, 4, 0, 0)
	if !isClosed(cl.done) {
		t.Error("the receipt came while the removed viewer's sender could still write")
	}
	s.mu.Lock()
	left := len(s.unjoined)
	s.mu.Unlock()
	if left != 0 {
		t.Errorf("%d removed viewers kept after their senders returned", left)
	}
	mustEnd(t, p)
	waitClosed(t, p.done, "the end of the connection function")
	running(t, m.e)
}

func testDrainHalfOpen(t *testing.T) {
	// (a) A ticket registered for A and never presented is voided.
	m := newManaged(t, func(c *Config) { c.HandshakeTimeout = patience })
	a := m.bindFor(deskHash("half A"))
	tk := m.issue(a.DeskConn)
	if n := m.tickets(); n != 1 {
		t.Fatalf("%d tickets, want 1", n)
	}
	m.mustReceipt(m.drain(1, a.DeskConn), 1, 0, 1)
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets after the drain, want 0", n)
	}
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &a), "attach-ticket-unknown")

	// (b) A handshake that has claimed the viewer slot and is stuck writing
	// the Welcome (the test does not read) is drained: it never gets a
	// Snapshot and the slot is free.
	claimed := make(chan struct{}, 1)
	m2 := newManaged(t, func(c *Config) {
		c.HandshakeTimeout = patience
		c.afterTicketTake = func() {
			select {
			case claimed <- struct{}{}:
			default:
			}
		}
	})
	b := m2.bindFor(deskHash("half B"))
	tkb := m2.issue(b.DeskConn)
	pb := m2.attach(m2.daemon())
	snaps := m2.e.count(cntSnapshotsTaken)
	if err := wire.Write(pb.client, wire.ToHolder, wire.TypeHello, helloFor(t, tkb, &b)); err != nil {
		t.Fatal(err)
	}
	waitClosed(t, claimed, "the claim")
	poll(t, func() string { return "the viewer slot to be claimed" }, func() bool { v, _ := viewerNow(m2.e.srv); return v != nil })
	if _, n := viewerNow(m2.e.srv); n != 0 {
		t.Fatalf("the half-open viewer is registered (%d clients)", n)
	}
	m2.mustReceipt(m2.drain(2, b.DeskConn), 2, 1, 0)
	if v, n := viewerNow(m2.e.srv); v != nil || n != 0 {
		t.Errorf("after the receipt: viewer %v, %d clients", v != nil, n)
	}
	waitClosed(t, pb.done, "the end of the handshake")
	if got := mustEnd(t, pb); got != 0 {
		t.Errorf("%d bytes came to the drained viewer", got)
	}
	if got := m2.e.count(cntSnapshotsTaken); got != snaps {
		t.Errorf("%s went from %d to %d", cntSnapshotsTaken, snaps, got)
	}
	running(t, m2.e)
	// The slot is free for another desk connection.
	c := m2.bindFor(deskHash("half C"))
	m2.attachBound(m2.issue(c.DeskConn), c)

	// (c) A drain racing a handshake through one barrier: the handshake is
	// refused, or the viewer is drained. Never a viewer left streaming.
	m3 := newManaged(t, func(c *Config) { c.HandshakeTimeout = patience })
	for i := 0; i < 12; i++ {
		d := m3.bindFor(deskHash(fmt.Sprint("race ", i)))
		tk := m3.issue(d.DeskConn)
		p := m3.attach(m3.daemon())
		start := make(chan struct{})
		var wg sync.WaitGroup
		var resp wire.Response
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_ = wire.Write(p.client, wire.ToHolder, wire.TypeHello, helloFor(t, tk, &d))
			buf := make([]byte, 4096)
			for {
				if _, err := p.client.Read(buf); err != nil {
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			<-start
			resp = m3.drain(uint64(10+i), d.DeskConn)
		}()
		close(start)
		wg.Wait()
		if !resp.OK || resp.Drain == nil || resp.Drain.Viewers+resp.Drain.Tickets > 1 {
			t.Fatalf("round %d: answer %+v", i, resp)
		}
		waitClosed(t, p.done, "the end of the connection function")
		if v, n := viewerNow(m3.e.srv); v != nil || n != 0 {
			t.Fatalf("round %d: after the receipt, viewer %v, %d clients", i, v != nil, n)
		}
		if n := m3.tickets(); n != 0 {
			t.Fatalf("round %d: %d tickets", i, n)
		}
	}
	running(t, m3.e)
}

func testDrainOtherDeviceSurvives(t *testing.T) {
	m := newManaged(t, func(c *Config) { c.CheckInterval = 30 * time.Millisecond })
	a, b := m.bindFor(deskHash("other A")), m.bindFor(deskHash("other B"))
	pb := m.attachBound(m.issue(b.DeskConn), b)
	m.mustReceipt(m.drain(1, a.DeskConn), 1, 0, 0)
	if v, n := viewerNow(m.e.srv); v == nil || n != 1 {
		t.Fatalf("after a drain for another device: viewer %v, %d clients", v != nil, n)
	}
	// B keeps streaming: the next Check comes after the receipt.
	rd := wire.NewReader(pb.client, wire.ToClient)
	for {
		f, err := rd.Next()
		if err != nil {
			t.Fatalf("the viewer of B stopped after a drain for A: %v", err)
		}
		if f.Type == wire.TypeCheck {
			break
		}
	}
	// A drain naming A and B closes B.
	m.mustReceipt(m.drain(2, a.DeskConn, b.DeskConn), 2, 1, 0)
	mustEnd(t, pb)
	waitClosed(t, pb.done, "the end of the connection function")
	if v, n := viewerNow(m.e.srv); v != nil || n != 0 {
		t.Errorf("after the receipt: viewer %v, %d clients", v != nil, n)
	}
	running(t, m.e)
}

func testDrainReceipt(t *testing.T) {
	m := newManaged(t)
	a := m.bindFor(deskHash("receipt A"))
	m.issue(a.DeskConn)
	// The receipt carries the order's id and revision and the holder's launch.
	m.mustReceipt(m.drain(5, a.DeskConn), 5, 0, 1)
	// A second drain of the same hashes drains nothing.
	m.mustReceipt(m.drain(6, a.DeskConn), 6, 0, 0)
	if f := fencedNow(m.e.srv); len(f) != 1 || f[0] != a.DeskConn {
		t.Errorf("the fence holds %d entries after two drains of one hash", len(f))
	}

	// Another launch, a request epoch that is not the holder's, and a
	// malformed order change nothing: a ticket stays registered, nothing is
	// fenced.
	c := m.bindFor(deskHash("receipt C"))
	m.issue(c.DeskConn)
	before, fenced := registry(m.e.srv), fencedNow(m.e.srv)
	unchanged := func(what string) {
		t.Helper()
		if after := registry(m.e.srv); len(after) != len(before) || (len(after) == 1 && after[0].ticket != before[0].ticket) {
			t.Errorf("%s: the registry changed", what)
		}
		if got := fencedNow(m.e.srv); !slices.Equal(got, fenced) {
			t.Errorf("%s: the fence changed from %d to %d entries", what, len(fenced), len(got))
		}
	}
	for _, o := range []struct {
		name   string
		launch wire.LaunchID
	}{
		{"another intent", wire.LaunchID{Epoch: m.binding.Epoch, Intent: otherIntent()}},
		{"another role epoch", wire.LaunchID{Epoch: m.binding.Epoch + 1, Intent: m.binding.Intent}},
	} {
		r := m.drainRequest(7, c.DeskConn)
		r.Drain.Launch = o.launch
		if resp := m.ask(encodeRequest(t, r)); resp.OK || resp.Code != wire.CodeWrongLaunch || resp.Drain != nil {
			t.Errorf("%s: answer %+v, want %s", o.name, resp, wire.CodeWrongLaunch)
		}
		unchanged(o.name)
	}
	r := m.drainRequest(7, c.DeskConn)
	r.Epoch = testEpoch + 1
	if resp := m.ask(encodeRequest(t, r)); resp.OK || resp.Code != wire.CodeWrongEpoch {
		t.Errorf("another epoch: answer %+v, want %s", resp, wire.CodeWrongEpoch)
	}
	unchanged("another epoch")
	raw := strings.Replace(string(encodeRequest(t, m.drainRequest(7, c.DeskConn))), `"desk_conns":["`+c.DeskConn+`"]`, `"desk_conns":[]`, 1)
	if resp := m.ask([]byte(raw)); resp.OK || (resp.Code != wire.CodeBadRequest && resp.Code != string(wire.RefuseSpecDigest)) {
		t.Errorf("a malformed order: answer %+v", resp)
	}
	unchanged("a malformed order")
	if n := m.tickets(); n != 1 {
		t.Errorf("%d tickets, want the one", n)
	}

	// 65 distinct hashes leave the last 64 fenced, oldest first.
	m2 := newManaged(t)
	var all []string
	for i := 0; i < 65; i++ {
		all = append(all, deskHash(fmt.Sprint("fence ", i)))
	}
	for i := 0; i < len(all); i += wire.MaxDrainConns {
		m2.mustReceipt(m2.drain(uint64(i+1), all[i:min(i+wire.MaxDrainConns, len(all))]...), uint64(i+1), 0, 0)
	}
	if got := fencedNow(m2.e.srv); !slices.Equal(got, all[1:]) || len(got) != MaxFenced {
		t.Errorf("the fence holds %d hashes, want the last %d in order", len(got), MaxFenced)
	}
}

func testDrainFencedConnRefused(t *testing.T) {
	m := newManaged(t)
	a, b := m.bindFor(deskHash("fenced A")), m.bindFor(deskHash("fenced B"))
	m.mustReceipt(m.drain(1, a.DeskConn), 1, 0, 0)
	// A ticket request bound to A is answered fenced and registers nothing.
	before := registry(m.e.srv)
	resp := m.ask(encodeRequest(t, ticketRequest(t, wire.RoleViewer, &a)))
	mustRefuse(t, m.e.srv, before, resp, wire.CodeFenced, "a ticket for a drained connection")
	if n := m.tickets(); n != 0 {
		t.Errorf("%d tickets, want 0", n)
	}
	// A ticket bound to A, planted by hand, is refused at attach with the
	// refused-ticket notice only.
	tk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	pa := a
	plant(m.e.srv, ticketRec{ticket: tk, role: wire.RoleViewer, bind: &pa, expires: time.Now().Add(time.Minute)})
	expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, tk, &a), "attach-fenced")
	if n := m.tickets(); n != 0 {
		t.Errorf("the planted ticket was not used up: %d tickets", n)
	}
	// A ticket for B still attaches.
	m.attachBound(m.issue(b.DeskConn), b)
}

func testDrainScratchRefuses(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo; wait")
	waitScreen(t, e.sess, "READY")
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	tk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	plant(e.srv, ticketRec{ticket: tk, role: wire.RoleViewer, expires: time.Now().Add(time.Minute)})
	e.srv.mu.Lock()
	writer, viewer := e.srv.writer, e.srv.viewer
	e.srv.mu.Unlock()
	if writer == nil || viewer == nil {
		t.Fatal("the scratch holder lacks a slot")
	}
	before := registry(e.srv)

	order := func(mod func(r *wire.Request)) []byte {
		r := wire.Request{Op: wire.OpDrain, Epoch: testEpoch, Drain: &wire.DrainOrder{
			RevokeID: fmt.Sprintf("%032x", 0xd1), Revision: 1, Launch: cf01Binding().Launch(), DeskConns: []string{deskHash("scratch")},
		}}
		if mod != nil {
			mod(&r)
		}
		return encodeRequest(t, r)
	}
	for _, c := range []struct {
		name string
		p    []byte
		code string
	}{
		{"a drain", order(nil), wire.CodeBadRequest},
		{"another intent", order(func(r *wire.Request) { r.Drain.Launch.Intent = otherIntent() }), wire.CodeBadRequest},
		{"another role epoch", order(func(r *wire.Request) { r.Drain.Launch.Epoch++ }), wire.CodeBadRequest},
		{"another epoch", order(func(r *wire.Request) { r.Epoch++ }), wire.CodeWrongEpoch},
		{"a malformed order", []byte(strings.Replace(string(order(nil)), `"revision":1`, `"revision":0`, 1)), wire.CodeBadRequest},
	} {
		mustRefuse(t, e.srv, before, scratchAsk(t, e, c.p), c.code, "scratch, "+c.name)
		e.srv.mu.Lock()
		same := e.srv.writer == writer && e.srv.viewer == viewer && len(e.srv.clients) == 2 && len(e.srv.fenced) == 0
		e.srv.mu.Unlock()
		if !same {
			t.Errorf("scratch, %s: a slot or the fence changed", c.name)
		}
	}
	// The --scratch-writer path is unchanged: the writer's input still
	// reaches the PTY and the viewer still streams.
	w.input("z")
	waitRX(t, e.sess, "z")
	v.waitText("READY")
	running(t, e)
}

func testDrainNeverLogsDeskConn(t *testing.T) {
	m := newManaged(t, func(c *Config) { c.HandshakeTimeout = patience })
	a, b := m.bindFor(deskHash("log A")), m.bindFor(deskHash("log B"))
	var said [][]byte
	var tickets []string
	record := func(resp wire.Response) {
		p, err := wire.EncodeResponse(resp)
		if err != nil {
			t.Fatal(err)
		}
		said = append(said, p)
	}
	// A ticket outstanding for B and drained, then an attached viewer for A
	// and drained (one viewer place: the two cannot be held together).
	tkb := m.issue(b.DeskConn)
	tickets = append(tickets, tkb)
	resp := m.drain(1, b.DeskConn)
	m.mustReceipt(resp, 1, 0, 1)
	record(resp)
	tk := m.issue(a.DeskConn)
	tickets = append(tickets, tk)
	p := m.attachBound(tk, a)
	resp = m.drain(2, a.DeskConn)
	m.mustReceipt(resp, 2, 1, 0)
	record(resp)
	mustEnd(t, p)
	// The fenced forms.
	r := ticketRequest(t, wire.RoleViewer, &a)
	tickets = append(tickets, r.Ticket)
	resp = m.ask(encodeRequest(t, r))
	if resp.Code != wire.CodeFenced {
		t.Fatalf("answer %+v", resp)
	}
	record(resp)
	ptk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	tickets = append(tickets, ptk)
	pa := a
	plant(m.e.srv, ticketRec{ticket: ptk, role: wire.RoleViewer, bind: &pa, expires: time.Now().Add(time.Minute)})
	said = append(said, expectRefusal(t, m.e, m.attach(m.daemon()).client, helloFor(t, ptk, &a), "attach-fenced"))
	m.e.waitEvent("the drained viewer's detach", named(eventlog.EventDetach, "drained"))

	// The receipt names the holder's own launch, as the wire says, to the
	// daemon that proved itself; that intent is looked for everywhere else.
	var answers, haystack []string
	for _, s := range said {
		answers = append(answers, string(s))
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
		secrets = append(secrets, h)
		for i := 0; i+16 <= len(h); i++ {
			secrets = append(secrets, h[i:i+16])
		}
	}
	secrets = append(secrets, tickets...)
	for _, s := range secrets {
		for _, h := range append(slices.Clone(answers), haystack...) {
			if strings.Contains(h, s) || strings.Contains(h, strings.ToUpper(s)) {
				t.Errorf("%.16q... appears in %.80q", s, h)
			}
		}
	}
	for _, h := range haystack {
		if strings.Contains(h, a.Launch.Intent) {
			t.Errorf("the launch intent appears in %.80q", h)
		}
	}
	// The command is in the log by its name and outcome.
	found := false
	for _, ev := range m.e.eventsNow() {
		if ev.Event == eventlog.EventState && ev.Reason == string(wire.OpDrain) && ev.Outcome == "ok" {
			found = true
		}
	}
	if !found {
		t.Error("no command event for the drain")
	}
}
