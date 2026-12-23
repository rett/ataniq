package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// The view relay against a real managed server and desk control, a fake
// directory, fake holders that speak wire over net.Pipe, and a fake resolver
// of holders. No socket, no unit, no network.

// TestN4ViewRelay holds the cases of the view relay (N4 J6).
func TestN4ViewRelay(t *testing.T) {
	t.Run("ViewRelayNoInput", testViewRelayNoInput)
	t.Run("ViewTokenWrongConnRefused", testViewTokenWrongConnRefused)
	t.Run("ViewClosesOnParentClose", testViewClosesOnParentClose)
	t.Run("LockFinishesRelay", testLockFinishesRelay)
	t.Run("FreshSnapshotAfterReconnect", testViewFreshSnapshotAfterReconnect)
	t.Run("BoundTicketPerStream", testViewBoundTicketPerStream)
	t.Run("WelcomeChecked", testViewWelcomeChecked)
	t.Run("RelayInOrder", testViewRelayInOrder)
	t.Run("HolderBusyRetried", testViewHolderBusyRetried)
	t.Run("NoLaunchNoDial", testViewNoLaunchNoDial)
	t.Run("NoTicketNoDial", testViewNoTicketNoDial)
	t.Run("HolderProtocolEnds", testViewHolderProtocolEnds)
	t.Run("SlowDeskEnds", testViewSlowDeskEnds)
	t.Run("SlowStartKeepsTheView", testViewSlowStartKeepsTheView)
	t.Run("LockDuringSlowStart", testViewLockDuringSlowStart)
	t.Run("EndLineNotRead", testViewEndLineNotRead)
	t.Run("DaemonSetsTheViewLimit", testViewDaemonSetsTheLimit)
	t.Run("RelayCap", testViewRelayCap)
	t.Run("StreamClosedAfterEnd", testViewStreamClosedAfterEnd)
	t.Run("OpenLineAgrees", testViewOpenLineAgrees)
	t.Run("NothingSecretFormatted", testViewNothingSecretFormatted)
	t.Run("ViewTierSnapshotFields", testViewTierSnapshotFields)
	t.Run("ViewOpenIssuesToken", testViewOpenIssuesToken)
	t.Run("ViewOpenCapabilityOnLeadsOnly", testViewOpenCapabilityOnLeadsOnly)
	t.Run("ViewOpenRefusals", testViewOpenRefusals)
	t.Run("PK4TicketCall", testViewPK4TicketCall)
	t.Run("FilesUntaggedNoPaths", testViewFilesUntaggedNoPaths)
}

// vrPatience bounds a wait for something that must happen: a liveness bound,
// generous for a 19 MiB frame under the race detector on a loaded host.
const vrPatience = 30 * time.Second

var (
	vrOwner = clientapi.Principal{Issuer: "desk", ClientID: "desk:owner"}
	vrOther = clientapi.Principal{Issuer: "desk", ClientID: "desk:other"}
)

// vrTarget is the directory target of a test project's lead.
func vrTarget(project string) string {
	return clientapi.DirectoryTarget{
		Authority: strings.Repeat("a", 64), ProjectID: project, LeadRole: "lead", Generation: 1, BindingID: "bind-" + project,
	}.ID()
}

// vrIntent is the launch intent of the tests: obvious test bytes that a
// formatted value must not show.
const vrIntent = "1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d1d"

const vrLead = "proj-lead"

// vrRows is the directory: the targets each principal may control.
type vrRows struct {
	mu sync.Mutex
	m  map[clientapi.Principal]map[deskcontrol.Target]deskcontrol.LaunchID
}

func (r *vrRows) Launch(p deskcontrol.Principal, t deskcontrol.Target) (deskcontrol.LaunchID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.m[p][t]
	return l, ok
}

func (r *vrRows) set(p clientapi.Principal, target string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m[p] == nil {
		r.m[p] = map[deskcontrol.Target]deskcontrol.LaunchID{}
	}
	r.m[p][deskcontrol.Target(target)] = deskLaunchOf(7, vrIntent)
}

func (r *vrRows) drop(p clientapi.Principal, target string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m[p], deskcontrol.Target(target))
}

type vrHome struct{}

func (vrHome) Current() deskcontrol.HomeView { return deskcontrol.HomeView{} }

type vrAdmissions struct{}

func (vrAdmissions) AppendAdmitted(deskcontrol.AdmittedRecord) error { return nil }

// vrNoOps is a managed handler that offers nothing: the streams only open.
type vrNoOps struct{}

func (vrNoOps) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	return clientapi.TargetCapabilities{}, nil
}

func (vrNoOps) HandleManaged(context.Context, string, string, json.RawMessage) (any, *clientapi.ErrorBody) {
	return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
}

// ---- the fake holders ----

type vrTicket struct {
	ticket string
	bind   wire.AttachBinding
}

// vrHolder is one target's holder: its ticket answers are scripted, every
// ticket call and dial is counted, and each dial hands the test the holder's
// end of a pipe.
type vrHolder struct {
	lead   string
	launch wire.LaunchID
	conns  chan *vrHConn

	mu      sync.Mutex
	answers []error
	tickets []vrTicket
	dials   int
	// via, when set, registers the ticket in place of the script.
	via func(ctx context.Context, ticket string, bind wire.AttachBinding) error
	// before, when set, runs at the start of each dial; its error fails the
	// dial.
	before func(ctx context.Context) error
}

func (h *vrHolder) ticket(ctx context.Context, ticket string, bind wire.AttachBinding) error {
	h.mu.Lock()
	h.tickets = append(h.tickets, vrTicket{ticket, bind})
	via := h.via
	var err error
	if len(h.answers) > 0 {
		err, h.answers = h.answers[0], h.answers[1:]
	}
	h.mu.Unlock()
	if via != nil {
		return via(ctx, ticket, bind)
	}
	return err
}

func (h *vrHolder) dial(ctx context.Context) (net.Conn, error) {
	h.mu.Lock()
	h.dials++
	before := h.before
	h.mu.Unlock()
	if before != nil {
		if err := before(ctx); err != nil {
			return nil, err
		}
	}
	client, server := net.Pipe()
	hc := &vrHConn{c: server, in: make(chan vrIn, 64)}
	go hc.read()
	h.conns <- hc
	return client, nil
}

func (h *vrHolder) counts() (tickets []vrTicket, dials int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]vrTicket(nil), h.tickets...), h.dials
}

// script sets the answers of the next ticket calls.
func (h *vrHolder) script(answers ...error) {
	h.mu.Lock()
	h.answers = answers
	h.mu.Unlock()
}

// accept returns the holder's end of the next dial.
func (h *vrHolder) accept(t *testing.T) *vrHConn {
	t.Helper()
	select {
	case hc := <-h.conns:
		t.Cleanup(func() { hc.c.Close() })
		return hc
	case <-time.After(vrPatience):
		t.Fatal("the relay did not dial the holder")
	}
	return nil
}

// vrHConn is the holder's end of one attach connection: a goroutine reads
// what the relay sends.
type vrHConn struct {
	c  net.Conn
	in chan vrIn
}

type vrIn struct {
	f   wire.Frame
	err error
}

func (hc *vrHConn) read() {
	rd := wire.NewReader(hc.c, wire.ToHolder)
	for {
		f, err := rd.Next()
		hc.in <- vrIn{f, err}
		if err != nil {
			return
		}
	}
}

func (hc *vrHConn) next(t *testing.T) vrIn {
	t.Helper()
	select {
	case in := <-hc.in:
		return in
	case <-time.After(vrPatience):
		t.Fatal("the relay sent the holder nothing")
	}
	return vrIn{}
}

// hello reads the relay's Hello.
func (hc *vrHConn) hello(t *testing.T) wire.Hello {
	t.Helper()
	in := hc.next(t)
	if in.err != nil || in.f.Type != wire.TypeHello {
		t.Fatalf("first frame %q, %v; want the Hello", wire.TypeName(in.f.Type), in.err)
	}
	h, err := wire.DecodeHello(in.f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// rest reads what the relay sends until the connection ends, and returns the
// frame types.
func (hc *vrHConn) rest(t *testing.T) []byte {
	t.Helper()
	var types []byte
	for {
		in := hc.next(t)
		if in.err != nil {
			return types
		}
		types = append(types, in.f.Type)
	}
}

func (hc *vrHConn) send(t *testing.T, typ byte, payload []byte) {
	t.Helper()
	_ = hc.c.SetWriteDeadline(time.Now().Add(vrPatience))
	if err := wire.Write(hc.c, wire.ToClient, typ, payload); err != nil {
		t.Fatalf("holder: write %s: %v", wire.TypeName(typ), err)
	}
}

func vrWelcomePayload(t *testing.T, w wire.Welcome) []byte {
	t.Helper()
	p, err := wire.EncodeWelcome(w)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// welcome is the Welcome of a good holder for a viewer.
func vrWelcome() wire.Welcome {
	return wire.Welcome{Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: vrLead, Epoch: 7, Runtime: "fake", Caps: wire.DefaultCaps()}
}

// attachHolder reads the Hello and answers the good Welcome; it returns the
// Hello and the Welcome's payload.
func (hc *vrHConn) attach(t *testing.T) (wire.Hello, []byte) {
	t.Helper()
	h := hc.hello(t)
	w := vrWelcomePayload(t, vrWelcome())
	hc.send(t, wire.TypeWelcome, w)
	return h, w
}

// vrPayload is a payload of typ that the frame layer takes, marked with b.
func vrPayload(typ byte, b byte, extra int) []byte {
	for n := 0; n <= 64; n++ {
		if wire.Write(io.Discard, wire.ToClient, typ, make([]byte, n)) == nil {
			return bytes.Repeat([]byte{b}, n+extra)
		}
	}
	return nil
}

// vrHolders resolves a target to its holder for a principal, rechecking the
// directory as the composition does.
type vrHolders struct {
	rows *vrRows
	mu   sync.Mutex
	m    map[string]*vrHolder
	err  error
	asks int
}

func (hs *vrHolders) ViewHolder(_ context.Context, p clientapi.Principal, target string) (ViewHolder, error) {
	hs.mu.Lock()
	hs.asks++
	h, err := hs.m[target], hs.err
	hs.mu.Unlock()
	if err != nil {
		return ViewHolder{}, err
	}
	if _, ok := hs.rows.Launch(p, deskcontrol.Target(target)); !ok || h == nil {
		return ViewHolder{}, errors.New("not a current row of the principal's directory")
	}
	return ViewHolder{Launch: h.launch, Lead: h.lead, Ticket: h.ticket, Dial: h.dial}, nil
}

// ---- the rig ----

type vrClose struct {
	p      clientapi.Principal
	id     clientapi.ConnID
	kind   string
	reason clientapi.CloseReason
}

type vrOpts struct {
	relay func(*ViewRelayConfig)
	write time.Duration
	view  time.Duration // the limit of a view's frames; zero is write
	// handler is the managed handler of the server; nil offers nothing.
	handler func(*vrRig) clientapi.ManagedHandler
}

type vrRig struct {
	t       *testing.T
	rows    *vrRows
	desk    *deskcontrol.Desk
	srv     *clientapi.ManagedServer
	relay   *ViewRelay
	holders *vrHolders

	mu       sync.Mutex
	closes   []vrClose
	served   map[string][]clientapi.ConnID // view stream IDs by target, as ServeView got them
	serves   int
	returned int
}

func newVRRig(t *testing.T, o vrOpts) *vrRig {
	t.Helper()
	r := &vrRig{t: t, rows: &vrRows{m: map[clientapi.Principal]map[deskcontrol.Target]deskcontrol.LaunchID{}},
		served: map[string][]clientapi.ConnID{}}
	r.holders = &vrHolders{rows: r.rows, m: map[string]*vrHolder{}}
	desk, err := deskcontrol.New(deskcontrol.Config{
		Now: time.Now, Rand: rand.Reader, Directory: r.rows, Home: vrHome{}, Admissions: vrAdmissions{}, EndConn: func(_ clientapi.Principal, id clientapi.ConnID) { r.srv.End(id) },
	})
	if err != nil {
		t.Fatal(err)
	}
	r.desk = desk
	cfg := ViewRelayConfig{Holders: r.holders, HandshakeTimeout: 5 * time.Second, BusyWait: 5 * time.Millisecond, DetachWait: 300 * time.Millisecond}
	if o.relay != nil {
		o.relay(&cfg)
	}
	if r.relay, err = NewViewRelay(cfg); err != nil {
		t.Fatal(err)
	}
	var h clientapi.ManagedHandler = vrNoOps{}
	if o.handler != nil {
		h = o.handler(r)
	}
	r.srv = clientapi.NewManagedServer(h, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (clientapi.Principal, error) { return c.(vrConn).p, nil },
		Gate:             desk, OnClose: r.onClose, LivenessInterval: time.Hour, WriteTimeout: o.write,
		ViewWriteTimeout: o.view,
		ServeView:        r.serveView,
	})
	return r
}

// holder adds a target of p with its holder.
func (r *vrRig) holder(p clientapi.Principal, project string) (string, *vrHolder) {
	target := vrTarget(project)
	h := &vrHolder{lead: vrLead, launch: wire.LaunchID{Epoch: 7, Intent: vrIntent}, conns: make(chan *vrHConn, 8)}
	r.rows.set(p, target)
	r.holders.mu.Lock()
	r.holders.m[target] = h
	r.holders.mu.Unlock()
	return target, h
}

func (r *vrRig) serveView(ctx context.Context, v *clientapi.ViewStream) {
	r.mu.Lock()
	r.serves++
	r.served[v.Target()] = append(r.served[v.Target()], v.ID())
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.returned++
		r.mu.Unlock()
	}()
	r.relay.Serve(ctx, v)
}

func (r *vrRig) onClose(p clientapi.Principal, id clientapi.ConnID, kind string, reason clientapi.CloseReason) {
	r.mu.Lock()
	r.closes = append(r.closes, vrClose{p, id, kind, reason})
	r.mu.Unlock()
	r.desk.OnClose(p, id, kind, reason)
}

// serveCounts returns how many view streams ServeView got and how many of
// those calls returned.
func (r *vrRig) serveCounts() (serves, returned int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.serves, r.returned
}

// waitReturned waits until every ServeView call has returned.
func (r *vrRig) waitReturned() {
	r.t.Helper()
	deadline := time.Now().Add(vrPatience)
	for {
		s, n := r.serveCounts()
		if s == n {
			return
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("%d of %d ServeView calls returned", n, s)
		}
		time.Sleep(time.Millisecond)
	}
}

// streamID returns the ID of the i-th view stream of target.
func (r *vrRig) streamID(target string, i int) clientapi.ConnID {
	r.t.Helper()
	deadline := time.Now().Add(vrPatience)
	for {
		r.mu.Lock()
		ids := r.served[target]
		r.mu.Unlock()
		if len(ids) > i {
			return ids[i]
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("no view stream %d of the target", i)
		}
		time.Sleep(time.Millisecond)
	}
}

// closesOf returns the OnClose calls for id.
func (r *vrRig) closesOf(id clientapi.ConnID) []vrClose {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []vrClose
	for _, c := range r.closes {
		if c.id == id {
			out = append(out, c)
		}
	}
	return out
}

// vrConn is the server's end of a desk stream with the principal it proved.
type vrConn struct {
	net.Conn
	p clientapi.Principal
}

// vrPeer is the desk's end of one stream.
type vrPeer struct {
	c     net.Conn
	br    *bufio.Reader
	ended chan struct{}
}

// stream serves a new desk stream of p and sends its first line.
func (r *vrRig) stream(p clientapi.Principal, first []byte) *vrPeer {
	r.t.Helper()
	srv, cli := net.Pipe()
	pe := &vrPeer{c: cli, br: bufio.NewReader(cli), ended: make(chan struct{})}
	go func() {
		defer close(pe.ended)
		r.srv.ServeConn(context.Background(), vrConn{srv, p})
	}()
	r.t.Cleanup(func() { cli.Close(); <-pe.ended })
	_ = cli.SetWriteDeadline(time.Now().Add(vrPatience))
	if _, err := cli.Write(append(append([]byte(nil), first...), '\n')); err != nil {
		r.t.Fatal(err)
	}
	return pe
}

// control opens the control connection of p and returns its ID.
func (r *vrRig) control(p clientapi.Principal) (clientapi.ConnID, *vrPeer) {
	r.t.Helper()
	pe := r.stream(p, []byte(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`))
	_ = pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	line, err := pe.br.ReadBytes('\n')
	if err != nil {
		r.t.Fatalf("no answer to the control open: %v", err)
	}
	var resp clientapi.Response
	if json.Unmarshal(line, &resp) != nil || !resp.OK {
		r.t.Fatalf("control open: %s", line)
	}
	st := r.desk.State(p)
	if !st.HasConn {
		r.t.Fatal("the desk did not take the control connection")
	}
	return st.Conn, pe
}

// token issues a view token for target on the control connection conn.
func (r *vrRig) token(p clientapi.Principal, conn clientapi.ConnID, target string) string {
	r.t.Helper()
	launch, _ := r.rows.Launch(p, deskcontrol.Target(target))
	tok, err := r.desk.IssueView(p, conn, deskcontrol.TargetRef{Target: deskcontrol.Target(target), Launch: launch})
	if err != nil {
		r.t.Fatal(err)
	}
	return tok
}

// vrView is the desk's end of a view stream; with read, a goroutine reads
// its lines into items.
type vrView struct {
	pe    *vrPeer
	rd    *viewwire.Reader
	items chan vrItem
}

type vrItem struct {
	f   wire.Frame
	end string
	err error
}

// openView opens a view stream with token and returns it, or the open's
// refusal.
func (r *vrRig) openView(p clientapi.Principal, token string, read bool) (*vrView, error) {
	r.t.Helper()
	line, err := viewwire.EncodeOpen("v", token)
	if err != nil {
		r.t.Fatal(err)
	}
	pe := r.stream(p, line)
	v := &vrView{pe: pe, rd: viewwire.NewReader(pe.br), items: make(chan vrItem, 64)}
	_ = pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if err := v.rd.OpenAnswer("v"); err != nil {
		return nil, err
	}
	_ = pe.c.SetReadDeadline(time.Time{})
	if read {
		go func() {
			for {
				f, err := v.rd.Next()
				var end *viewwire.EndError
				if errors.As(err, &end) {
					v.items <- vrItem{end: end.Reason}
					continue
				}
				v.items <- vrItem{f: f, err: err}
				if err != nil {
					return
				}
			}
		}()
	}
	return v, nil
}

func (r *vrRig) mustView(p clientapi.Principal, token string) *vrView {
	r.t.Helper()
	v, err := r.openView(p, token, true)
	if err != nil {
		r.t.Fatalf("open the view: %v", err)
	}
	return v
}

func (v *vrView) next(t *testing.T) vrItem {
	t.Helper()
	select {
	case it := <-v.items:
		return it
	case <-time.After(vrPatience):
		t.Fatal("the desk read nothing on the view")
	}
	return vrItem{}
}

// frame reads the next frame and checks its type.
func (v *vrView) frame(t *testing.T, typ byte) wire.Frame {
	t.Helper()
	it := v.next(t)
	if it.err != nil || it.end != "" || it.f.Type != typ {
		t.Fatalf("the desk read %q (end %q, %v), want %q", wire.TypeName(it.f.Type), it.end, it.err, wire.TypeName(typ))
	}
	return it.f
}

// ended reads the end line with reason and then the end of the stream.
func (v *vrView) ended(t *testing.T, reason string) {
	t.Helper()
	it := v.next(t)
	if it.end != reason {
		t.Fatalf("the desk read %q (end %q, %v), want the end line %q", wire.TypeName(it.f.Type), it.end, it.err, reason)
	}
	v.eof(t)
}

// eof reads the end of the stream with no frame before it.
func (v *vrView) eof(t *testing.T) {
	t.Helper()
	it := v.next(t)
	if it.err != io.EOF {
		t.Fatalf("after the end the desk read %q (end %q, %v), want EOF", wire.TypeName(it.f.Type), it.end, it.err)
	}
}

// relaying opens a view of target for p, attaches its holder and reads the
// Welcome on the desk.
func (r *vrRig) relaying(p clientapi.Principal, conn clientapi.ConnID, target string, h *vrHolder) (*vrView, *vrHConn, wire.Hello) {
	r.t.Helper()
	v := r.mustView(p, r.token(p, conn, target))
	hc := h.accept(r.t)
	hello, w := hc.attach(r.t)
	if f := v.frame(r.t, wire.TypeWelcome); !bytes.Equal(f.Payload, w) {
		r.t.Fatal("the Welcome changed on the way")
	}
	return v, hc, hello
}

func vrDeskConn(id clientapi.ConnID) string { return deskcontrol.HashConn(id) }

// ---- the cases ----

func testViewRelayNoInput(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	// The ticket goes to the holder through the authenticated control
	// exchange, against the PK-4 fake.
	ph, pn, _ := vrPK4(t, nil)
	h.via = ph.viewTicket
	conn, _ := r.control(vrOwner)
	v, hc, hello := r.relaying(vrOwner, conn, target, h)
	// The holder sends every holder-to-client type; each reaches the desk.
	for i, typ := range []byte{wire.TypeSnapshot, wire.TypeOutput, wire.TypeModes, wire.TypeSize, wire.TypeState,
		wire.TypeRole, wire.TypeCheck, wire.TypeNotice, wire.TypeHistory, wire.TypeWelcome, wire.TypeExit} {
		p := vrPayload(typ, byte('a'+i), 3)
		hc.send(t, typ, p)
		if f := v.frame(t, typ); !bytes.Equal(f.Payload, p) {
			t.Fatalf("%s changed on the way", wire.TypeName(typ))
		}
	}
	// The desk writes on the view stream: the stream ends, and the holder
	// gets nothing of it, only the Detach.
	_ = v.pe.c.SetWriteDeadline(time.Now().Add(vrPatience))
	if _, err := v.pe.c.Write([]byte(`{"protocol":"ataniq.client/2","request_id":"x","op":"input","params":{"data":"DESKBYTES"}}` + "\n")); err != nil {
		t.Fatal(err)
	}
	for it := v.next(t); it.err == nil; it = v.next(t) {
		if it.end != "" {
			t.Fatalf("the desk read the end line %q", it.end)
		}
	}
	if types := hc.rest(t); string(types) != string([]byte{wire.TypeDetach}) {
		t.Fatalf("after the Hello the holder got %q, want one Detach", types)
	}
	r.waitReturned()
	tickets, dials := h.counts()
	if len(tickets) != 1 || dials != 1 {
		t.Fatalf("%d tickets and %d dials, want one of each", len(tickets), dials)
	}
	if hello.Bind == nil || !hello.Bind.Equal(tickets[0].bind) || hello.Ticket != tickets[0].ticket || hello.Version != wire.ProtocolVersion {
		t.Fatal("the Hello does not carry the registered bound ticket")
	}
	if tickets[0].bind.Launch != h.launch {
		t.Fatal("the binding names another launch")
	}
	seen := pn.wait(t)
	if len(seen) != 1 || !seen[0].proved || len(seen[0].frames) != 3 {
		t.Fatal("the ticket did not go in one authenticated exchange")
	}
	req, err := wire.DecodeRequest(seen[0].frames[2])
	if err != nil || req.Op != wire.OpTicket || req.Role != wire.RoleViewer || req.Bind == nil || !req.Bind.Equal(tickets[0].bind) || req.Ticket != hello.Ticket {
		t.Fatalf("the registered request is not the bound viewer ticket: %v", err)
	}
}

func testViewTokenWrongConnRefused(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	r.rows.set(vrOther, target)
	conn, ctl := r.control(vrOwner)
	r.control(vrOther)
	refused := func(what string, p clientapi.Principal, token string) {
		t.Helper()
		serves, _ := r.serveCounts()
		var re *viewwire.RefusedError
		if _, err := r.openView(p, token, false); !errors.As(err, &re) || re.Code != string(clientapi.CodeForbidden) {
			t.Fatalf("%s: the open was answered %v, want forbidden", what, err)
		}
		if now, _ := r.serveCounts(); now != serves {
			t.Fatalf("%s: ServeView ran", what)
		}
		if tickets, dials := h.counts(); len(tickets) != 0 || dials != 0 {
			t.Fatalf("%s: %d tickets, %d dials", what, len(tickets), dials)
		}
	}
	// Another principal presents the owner's token.
	tok := r.token(vrOwner, conn, target)
	refused("another principal", vrOther, tok)
	// The token is single use, also after another principal tried it: the
	// owner's own second presentation of a used token is refused.
	tok = r.token(vrOwner, conn, target)
	h.script(ErrViewHolderRefused)
	v := r.mustView(vrOwner, tok)
	v.ended(t, viewwire.EndHolderRefused)
	h.mu.Lock()
	h.tickets = nil
	h.mu.Unlock()
	refused("a second time", vrOwner, tok)
	// A token of a control connection that closed, presented after a new
	// one opened.
	tok = r.token(vrOwner, conn, target)
	ctl.c.Close()
	<-ctl.ended
	r.control(vrOwner)
	refused("after its connection closed", vrOwner, tok)
}

func testLockFinishesRelay(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, ctl := r.control(vrOwner)
	v, hc, _ := r.relaying(vrOwner, conn, target, h)
	locked := make(chan error, 1)
	go func() { locked <- r.desk.LockFromSeat(vrOwner) }()
	v.ended(t, viewwire.EndClosing)
	if got := hc.rest(t); !bytes.Equal(got, []byte{wire.TypeDetach}) {
		t.Fatalf("holder got %v, want Detach", got)
	}
	if err := <-locked; err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctl.ended:
	case <-time.After(vrPatience):
		t.Fatal("the locked control stream stayed open")
	}
}

func testViewClosesOnParentClose(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, ctl := r.control(vrOwner)
	v, hc, _ := r.relaying(vrOwner, conn, target, h)
	id := r.streamID(target, 0)
	ctl.c.Close()
	if types := hc.rest(t); string(types) != string([]byte{wire.TypeDetach}) {
		t.Fatalf("the holder got %q after the Hello, want one Detach and then the end", types)
	}
	v.eof(t)
	r.waitReturned()
	<-v.pe.ended
	closes := r.closesOf(id)
	if len(closes) != 1 || closes[0].kind != clientapi.KindViewStream || closes[0].reason != clientapi.CloseParent {
		t.Fatalf("OnClose of the view stream: %+v", closes)
	}
}

func testViewFreshSnapshotAfterReconnect(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	v1, hc1, hello1 := r.relaying(vrOwner, conn, target, h)
	snap1, out1 := vrPayload(wire.TypeSnapshot, '1', 40), vrPayload(wire.TypeOutput, '1', 41)
	hc1.send(t, wire.TypeSnapshot, snap1)
	hc1.send(t, wire.TypeOutput, out1)
	v1.frame(t, wire.TypeSnapshot)
	v1.frame(t, wire.TypeOutput)
	hc1.c.Close()
	v1.ended(t, viewwire.EndHolderEnded)
	r.waitReturned()

	v2, hc2, hello2 := r.relaying(vrOwner, conn, target, h)
	snap2 := vrPayload(wire.TypeSnapshot, '2', 40)
	hc2.send(t, wire.TypeSnapshot, snap2)
	if f := v2.frame(t, wire.TypeSnapshot); !bytes.Equal(f.Payload, snap2) {
		t.Fatal("stream 2's first snapshot is not the new connection's")
	}
	tickets, dials := h.counts()
	if len(tickets) != 2 || dials != 2 || tickets[0].ticket == tickets[1].ticket || hello1.Ticket == hello2.Ticket {
		t.Fatalf("%d tickets and %d dials; a reconnect is a new ticket", len(tickets), dials)
	}
	if want := vrDeskConn(r.streamID(target, 1)); tickets[1].bind.DeskConn != want || hello2.Bind.DeskConn != want {
		t.Fatal("stream 2's ticket does not bind stream 2")
	}
	if tickets[0].bind.DeskConn == tickets[1].bind.DeskConn {
		t.Fatal("both streams' tickets bind one desk connection")
	}
	// Nothing of connection 1 comes on stream 2.
	hc2.c.Close()
	v2.ended(t, viewwire.EndHolderEnded)
}

func testViewBoundTicketPerStream(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	ta, ha := r.holder(vrOwner, "alpha")
	tb, hb := r.holder(vrOwner, "beta")
	conn, _ := r.control(vrOwner)
	_, _, helloA := r.relaying(vrOwner, conn, ta, ha)
	_, _, helloB := r.relaying(vrOwner, conn, tb, hb)
	tka, _ := ha.counts()
	tkb, _ := hb.counts()
	if len(tka) != 1 || len(tkb) != 1 || tka[0].ticket == tkb[0].ticket {
		t.Fatal("two streams did not get two tickets")
	}
	for _, c := range []struct {
		target string
		tk     vrTicket
		hello  wire.Hello
		h      *vrHolder
	}{{ta, tka[0], helloA, ha}, {tb, tkb[0], helloB, hb}} {
		if c.tk.bind.DeskConn != vrDeskConn(r.streamID(c.target, 0)) || c.tk.bind.Launch != c.h.launch {
			t.Fatal("a binding does not name its own stream and its holder's launch")
		}
		if c.hello.Bind == nil || !c.hello.Bind.Equal(c.tk.bind) || c.hello.Ticket != c.tk.ticket {
			t.Fatal("a Hello's binding is not its ticket's")
		}
	}
}

func testViewWelcomeChecked(t *testing.T) {
	notice := func(reason wire.Reason) func(*testing.T, *vrHConn) {
		return func(t *testing.T, hc *vrHConn) {
			p, err := wire.EncodeNotice(wire.Notice{Reason: reason, Text: "no"})
			if err != nil {
				t.Fatal(err)
			}
			hc.send(t, wire.TypeNotice, p)
		}
	}
	welcome := func(f func(*wire.Welcome)) func(*testing.T, *vrHConn) {
		return func(t *testing.T, hc *vrHConn) {
			w := vrWelcome()
			f(&w)
			hc.send(t, wire.TypeWelcome, vrWelcomePayload(t, w))
		}
	}
	for _, c := range []struct {
		name   string
		answer func(*testing.T, *vrHConn)
		reason string
	}{
		{"Writer", welcome(func(w *wire.Welcome) { w.Role = "writer" }), viewwire.EndHolderRefused},
		{"OtherLead", welcome(func(w *wire.Welcome) { w.Lead = "other-lead" }), viewwire.EndHolderRefused},
		{"OtherEpoch", welcome(func(w *wire.Welcome) { w.Epoch = 8 }), viewwire.EndHolderRefused},
		{"OtherVersion", welcome(func(w *wire.Welcome) { w.Version = 2 }), viewwire.EndHolderRefused},
		{"RefusedTicket", notice(wire.ReasonRefusedTicket), viewwire.EndHolderRefused},
		{"RefusedBusy", notice(wire.ReasonRefusedBusy), viewwire.EndHolderBusy},
		{"OutputFirst", func(t *testing.T, hc *vrHConn) {
			hc.send(t, wire.TypeOutput, vrPayload(wire.TypeOutput, 'o', 4))
		}, viewwire.EndHolderRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newVRRig(t, vrOpts{})
			target, h := r.holder(vrOwner, "alpha")
			conn, _ := r.control(vrOwner)
			v := r.mustView(vrOwner, r.token(vrOwner, conn, target))
			hc := h.accept(t)
			hc.hello(t)
			c.answer(t, hc)
			v.ended(t, c.reason)
			if types := hc.rest(t); len(types) != 0 {
				t.Fatalf("the holder got %q after the Hello", types)
			}
			r.waitReturned()
		})
	}
}

func testViewRelayInOrder(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	v, hc, _ := r.relaying(vrOwner, conn, target, h)
	block := make([]byte, 4099)
	for i := range block {
		block[i] = byte(i*31) ^ byte(i>>5)
	}
	big := make([]byte, wire.MaxSnapshotPayload)
	for off := 0; off < len(big); off += len(block) {
		copy(big[off:], block)
	}
	script := []wire.Frame{
		{Type: wire.TypeModes, Payload: []byte(`{"dec":[],"ansi":[]}`)},
		{Type: wire.TypeSnapshot, Payload: big},
		{Type: wire.TypeOutput, Payload: vrPayload(wire.TypeOutput, 'x', 100)},
		{Type: wire.TypeCheck, Payload: vrPayload(wire.TypeCheck, 'c', 10)},
		{Type: wire.TypeOutput, Payload: vrPayload(wire.TypeOutput, 'y', 70000)},
		{Type: wire.TypeNotice, Payload: vrPayload(wire.TypeNotice, 'n', 5)},
		{Type: wire.TypeOutput, Payload: vrPayload(wire.TypeOutput, 'z', wire.MaxHolderPayload-8)},
		{Type: wire.TypeState, Payload: vrPayload(wire.TypeState, 's', 5)},
		{Type: wire.TypeExit, Payload: vrPayload(wire.TypeExit, 'e', 5)},
	}
	go func() {
		for _, f := range script {
			_ = hc.c.SetWriteDeadline(time.Now().Add(vrPatience))
			if wire.Write(hc.c, wire.ToClient, f.Type, f.Payload) != nil {
				return
			}
		}
		hc.c.Close()
	}()
	for i, want := range script {
		if got := v.frame(t, want.Type); !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("frame %d (%s) changed on the way", i, wire.TypeName(want.Type))
		}
	}
	v.ended(t, viewwire.EndHolderEnded)
}

func testViewHolderBusyRetried(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	h.script(ErrViewHolderBusy, ErrViewHolderBusy)
	r.relaying(vrOwner, conn, target, h)
	tickets, dials := h.counts()
	if len(tickets) != 3 || dials != 1 || tickets[0] != tickets[2] {
		t.Fatalf("%d ticket calls and %d dials, want 3 calls of one ticket and one dial", len(tickets), dials)
	}

	r = newVRRig(t, vrOpts{})
	target, h = r.holder(vrOwner, "alpha")
	conn, _ = r.control(vrOwner)
	h.script(ErrViewHolderBusy, ErrViewHolderBusy, ErrViewHolderBusy, ErrViewHolderBusy, ErrViewHolderBusy)
	v := r.mustView(vrOwner, r.token(vrOwner, conn, target))
	v.ended(t, viewwire.EndHolderBusy)
	tickets, dials = h.counts()
	if len(tickets) != 1+DefaultViewBusyRetries || dials != 0 {
		t.Fatalf("%d ticket calls and %d dials, want %d calls and no dial", len(tickets), dials, 1+DefaultViewBusyRetries)
	}
	// A refusal and an unreachable holder are not asked again.
	for _, c := range []struct {
		err    error
		reason string
	}{{ErrViewHolderRefused, viewwire.EndHolderRefused}, {errors.New("no route"), viewwire.EndHolderUnreachable}} {
		r = newVRRig(t, vrOpts{})
		target, h = r.holder(vrOwner, "alpha")
		conn, _ = r.control(vrOwner)
		h.script(c.err)
		r.mustView(vrOwner, r.token(vrOwner, conn, target)).ended(t, c.reason)
		if tickets, dials := h.counts(); len(tickets) != 1 || dials != 0 {
			t.Fatalf("%s: %d ticket calls and %d dials", c.reason, len(tickets), dials)
		}
	}
}

func testViewNoLaunchNoDial(t *testing.T) {
	for _, c := range []struct {
		name string
		prep func(r *vrRig, target string, h *vrHolder)
	}{
		{"ResolverError", func(r *vrRig, _ string, _ *vrHolder) {
			r.holders.mu.Lock()
			r.holders.err = errors.New("the registry cannot be read")
			r.holders.mu.Unlock()
		}},
		{"NeverLaunched", func(_ *vrRig, _ string, h *vrHolder) { h.launch = wire.LaunchID{} }},
		{"NotARowAnyMore", func(r *vrRig, target string, _ *vrHolder) { r.rows.drop(vrOwner, target) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newVRRig(t, vrOpts{})
			target, h := r.holder(vrOwner, "alpha")
			conn, _ := r.control(vrOwner)
			tok := r.token(vrOwner, conn, target)
			c.prep(r, target, h)
			r.mustView(vrOwner, tok).ended(t, viewwire.EndNoLaunch)
			if tickets, dials := h.counts(); len(tickets) != 0 || dials != 0 {
				t.Fatalf("%d tickets, %d dials", len(tickets), dials)
			}
			r.waitReturned()
		})
	}
}

// A daemon that cannot draw a ticket never reaches the holder. It does not close
// the view on its own account, so the end is not "closing".
func testViewNoTicketNoDial(t *testing.T) {
	r := newVRRig(t, vrOpts{relay: func(c *ViewRelayConfig) { c.Rand = iotest.ErrReader(errors.New("no randomness")) }})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	r.mustView(vrOwner, r.token(vrOwner, conn, target)).ended(t, viewwire.EndHolderUnreachable)
	if tickets, dials := h.counts(); len(tickets) != 0 || dials != 0 {
		t.Fatalf("%d tickets, %d dials", len(tickets), dials)
	}
	r.waitReturned()
}

func testViewHolderProtocolEnds(t *testing.T) {
	over := wire.MaxHolderPayload + 1
	for _, c := range []struct {
		name string
		hdr  []byte
	}{
		{"UnknownType", []byte{'x', 0, 0, 0, 0}},
		{"ClientType", []byte{wire.TypeInput, 0, 0, 0, 0}},
		{"OverCap", []byte{wire.TypeOutput, byte(over >> 24), byte(over >> 16), byte(over >> 8), byte(over)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newVRRig(t, vrOpts{})
			target, h := r.holder(vrOwner, "alpha")
			conn, _ := r.control(vrOwner)
			v, hc, _ := r.relaying(vrOwner, conn, target, h)
			_ = hc.c.SetWriteDeadline(time.Now().Add(vrPatience))
			if _, err := hc.c.Write(c.hdr); err != nil {
				t.Fatal(err)
			}
			v.ended(t, viewwire.EndHolderProtocol)
			if types := hc.rest(t); len(types) != 0 {
				t.Fatalf("the holder got %q after the Hello", types)
			}
			r.waitReturned()
		})
	}
}

func testViewSlowDeskEnds(t *testing.T) {
	r := newVRRig(t, vrOpts{write: 100 * time.Millisecond})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	// The desk opens the view and reads nothing more.
	if _, err := r.openView(vrOwner, r.token(vrOwner, conn, target), false); err != nil {
		t.Fatal(err)
	}
	hc := h.accept(t)
	hc.attach(t)
	if types := hc.rest(t); string(types) != string([]byte{wire.TypeDetach}) {
		t.Fatalf("the holder got %q after the Hello, want one Detach and then the end", types)
	}
	r.waitReturned()
}

// vrSlow has a general write limit that a test can wait out, and a limit for the
// frames of a view that it cannot.
var vrSlow = vrOpts{write: 200 * time.Millisecond, view: time.Hour}

// A desk that reads nothing for several general limits, as while its renderer
// starts, then gets every frame of the holder and its end line.
func testViewSlowStartKeepsTheView(t *testing.T) {
	r := newVRRig(t, vrSlow)
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	v, err := r.openView(vrOwner, r.token(vrOwner, conn, target), false)
	if err != nil {
		t.Fatal(err)
	}
	hc := h.accept(t)
	_, welcome := hc.attach(t)
	time.Sleep(3 * vrSlow.write)
	_ = v.pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if f, err := v.rd.Next(); err != nil || f.Type != wire.TypeWelcome || !bytes.Equal(f.Payload, welcome) {
		t.Fatalf("the first frame is %q, %v", wire.TypeName(f.Type), err)
	}
	out := vrPayload(wire.TypeOutput, 'o', 100)
	hc.send(t, wire.TypeOutput, out)
	if f, err := v.rd.Next(); err != nil || f.Type != wire.TypeOutput || !bytes.Equal(f.Payload, out) {
		t.Fatalf("the second frame is %q, %v", wire.TypeName(f.Type), err)
	}
	hc.c.Close()
	var end *viewwire.EndError
	if _, err := v.rd.Next(); !errors.As(err, &end) || end.Reason != viewwire.EndHolderEnded {
		t.Fatalf("after the holder's end the desk read %v", err)
	}
	r.waitReturned()
}

// A lock does not wait for a line that the desk does not read.
func testViewLockDuringSlowStart(t *testing.T) {
	r := newVRRig(t, vrSlow)
	target, h := r.holder(vrOwner, "alpha")
	conn, ctl := r.control(vrOwner)
	v, err := r.openView(vrOwner, r.token(vrOwner, conn, target), false)
	if err != nil {
		t.Fatal(err)
	}
	hc := h.accept(t)
	hc.attach(t)
	// One byte of the Welcome's line: the rest of it waits for the desk.
	_ = v.pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if _, err := io.ReadFull(v.pe.c, make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	locked := make(chan error, 1)
	go func() { locked <- r.desk.LockFromSeat(vrOwner) }()
	select {
	case err := <-locked:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(vrPatience):
		t.Fatal("the lock waits for the desk")
	}
	if types := hc.rest(t); !bytes.Equal(types, []byte{wire.TypeDetach}) {
		t.Fatalf("the holder got %q after the Hello, want one Detach", types)
	}
	r.waitReturned()
	select {
	case <-ctl.ended:
	case <-time.After(vrPatience):
		t.Fatal("the locked control stream stayed open")
	}
}

// The end line has the general limit, so that a desk that does not read it gives
// the relay's place back as soon as before. This also holds the text by which
// clientapi knows an end line to the one that viewwire writes.
func testViewEndLineNotRead(t *testing.T) {
	o := vrSlow
	o.relay = func(c *ViewRelayConfig) { c.MaxRelays = 1 }
	r := newVRRig(t, o)
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	v, err := r.openView(vrOwner, r.token(vrOwner, conn, target), false)
	if err != nil {
		t.Fatal(err)
	}
	hc := h.accept(t)
	hc.attach(t)
	_ = v.pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if f, err := v.rd.Next(); err != nil || f.Type != wire.TypeWelcome {
		t.Fatalf("the first frame is %q, %v", wire.TypeName(f.Type), err)
	}
	hc.c.Close()
	ended := time.Now()
	r.waitReturned()
	if took := time.Since(ended); took > vrPatience/2 {
		t.Fatalf("the relay waited %v for a desk that does not read the end line", took)
	}
	r.relaying(vrOwner, conn, target, h) // the one place is free again
}

// The daemon's limit is longer than a desk's renderer may take to start (15
// seconds, cmd/ataniq-desk) and shorter than the holder waits for a viewer. The
// general limit stays at its default.
func testViewDaemonSetsTheLimit(t *testing.T) {
	x := newMRRun(t, newMRRig(t))
	var got []clientapi.ManagedOptions
	take := x.cfg.TakeDesk
	x.cfg.TakeDesk = func(h clientapi.ManagedHandler, mo clientapi.ManagedOptions, o clientapi.DeskOptions) (DeskServer, error) {
		got = append(got, mo)
		return take(h, mo, o)
	}
	x.start()
	if len(got) != 1 || got[0].ViewWriteTimeout != 20*time.Second || got[0].WriteTimeout != 0 {
		t.Fatalf("the desk was taken %d times, limits %+v", len(got), got)
	}
	if v := got[0].ViewWriteTimeout; v <= 15*time.Second || v >= serve.DefaultStall {
		t.Fatalf("a view's limit of %v, the holder's is %v", v, serve.DefaultStall)
	}
}

func testViewRelayCap(t *testing.T) {
	r := newVRRig(t, vrOpts{relay: func(c *ViewRelayConfig) { c.MaxRelays = 2 }})
	ta, ha := r.holder(vrOwner, "alpha")
	tb, hb := r.holder(vrOwner, "beta")
	tc, hcc := r.holder(vrOwner, "gamma")
	conn, _ := r.control(vrOwner)
	r.relaying(vrOwner, conn, ta, ha)
	r.relaying(vrOwner, conn, tb, hb)
	r.mustView(vrOwner, r.token(vrOwner, conn, tc)).ended(t, viewwire.EndRelayBusy)
	if tickets, dials := hcc.counts(); len(tickets) != 0 || dials != 0 {
		t.Fatalf("over the cap: %d tickets, %d dials", len(tickets), dials)
	}
}

func testViewStreamClosedAfterEnd(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	once := func(id clientapi.ConnID) {
		t.Helper()
		deadline := time.Now().Add(vrPatience)
		for len(r.closesOf(id)) == 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if c := r.closesOf(id); len(c) != 1 || c[0].kind != clientapi.KindViewStream || c[0].p != vrOwner {
			t.Fatalf("OnClose of the view stream: %+v", c)
		}
	}
	n := 0
	// holder-refused.
	h.script(ErrViewHolderRefused)
	r.mustView(vrOwner, r.token(vrOwner, conn, target)).ended(t, viewwire.EndHolderRefused)
	once(r.streamID(target, n))
	n++
	// holder-ended, after frames.
	v, hc, _ := r.relaying(vrOwner, conn, target, h)
	hc.c.Close()
	v.ended(t, viewwire.EndHolderEnded)
	once(r.streamID(target, n))
	n++
	// closing: the daemon ends the relay; the holder is detached first.
	v, hc, _ = r.relaying(vrOwner, conn, target, h)
	id := r.streamID(target, n)
	if !r.relay.End(id) {
		t.Fatal("End did not find the relay")
	}
	if types := hc.rest(t); string(types) != string([]byte{wire.TypeDetach}) {
		t.Fatalf("the holder got %q, want one Detach", types)
	}
	v.ended(t, viewwire.EndClosing)
	once(id)
	n++
	// closing, when End comes during the handshake: the step it interrupts
	// does not change the reason, and the stream is closed all the same.
	n = vrEndInHandshake(t, r, conn, target, h, n, once)
	// no-launch.
	h.launch = wire.LaunchID{}
	r.mustView(vrOwner, r.token(vrOwner, conn, target)).ended(t, viewwire.EndNoLaunch)
	once(r.streamID(target, n))
	r.waitReturned()
	if r.relay.End(id) {
		t.Fatal("End found a relay that ended")
	}
}

// vrEndInHandshake ends a relay with End while it registers the ticket,
// while it dials, and after the Hello before the Welcome. Each time the desk
// reads the end line "closing" and the end of the stream, and OnClose reports
// the stream once. It returns the next stream index of target.
func vrEndInHandshake(t *testing.T, r *vrRig, conn clientapi.ConnID, target string, h *vrHolder, n int, once func(clientapi.ConnID)) int {
	t.Helper()
	// blocked waits in a step of the handshake until the relay's context
	// ends, and reports to the test that it is there.
	blocked := make(chan struct{}, 1)
	wait := func(ctx context.Context) error {
		blocked <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	set := func(via func(context.Context, string, wire.AttachBinding) error, before func(context.Context) error) {
		h.mu.Lock()
		h.via, h.before = via, before
		h.mu.Unlock()
	}
	end := func(step string, waited bool) {
		t.Helper()
		if waited {
			select {
			case <-blocked:
			case <-time.After(vrPatience):
				t.Fatalf("%s: the relay did not reach the step", step)
			}
		}
		id := r.streamID(target, n)
		if !r.relay.End(id) {
			t.Fatalf("%s: End did not find the relay", step)
		}
	}
	// While the ticket is registered.
	set(func(ctx context.Context, _ string, _ wire.AttachBinding) error { return wait(ctx) }, nil)
	v := r.mustView(vrOwner, r.token(vrOwner, conn, target))
	end("ticket", true)
	v.ended(t, viewwire.EndClosing)
	once(r.streamID(target, n))
	n++
	// While the holder is dialled.
	set(nil, wait)
	v = r.mustView(vrOwner, r.token(vrOwner, conn, target))
	end("dial", true)
	v.ended(t, viewwire.EndClosing)
	once(r.streamID(target, n))
	n++
	set(nil, nil)
	// After the Hello, before the Welcome: the holder reads the Hello and
	// does not answer.
	v = r.mustView(vrOwner, r.token(vrOwner, conn, target))
	hc := h.accept(t)
	hc.hello(t)
	end("welcome", false)
	v.ended(t, viewwire.EndClosing)
	once(r.streamID(target, n))
	if types := hc.rest(t); len(types) != 0 {
		t.Fatalf("the holder got %q after the Hello", types)
	}
	return n + 1
}

func testViewOpenLineAgrees(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	// The ok answer: the stream opened, and the relay served it.
	h.script(ErrViewHolderRefused)
	r.mustView(vrOwner, r.token(vrOwner, conn, target)).ended(t, viewwire.EndHolderRefused)
	// The forbidden answer to a token that was never issued.
	var re *viewwire.RefusedError
	if _, err := r.openView(vrOwner, strings.Repeat("0", 32), false); !errors.As(err, &re) || re.Code != string(clientapi.CodeForbidden) {
		t.Fatalf("an unknown token: %v", err)
	}
	// A first line that is not an open frame is refused with no request ID,
	// which the decoder reads as a refusal of this stream.
	pe := r.stream(vrOwner, []byte(`{"protocol":"ataniq.client/2","request_id":"v","frame":"open","kind":"view-stream"}`))
	_ = pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if err := viewwire.NewReader(pe.br).OpenAnswer("v"); !errors.As(err, &re) {
		t.Fatalf("an open frame without a token: %v", err)
	}
	pe = r.stream(vrOwner, []byte(`not json`))
	_ = pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	if err := viewwire.NewReader(pe.br).OpenAnswer("v"); !errors.As(err, &re) {
		t.Fatalf("a first line that is not JSON: %v", err)
	}
}

func testViewNothingSecretFormatted(t *testing.T) {
	r := newVRRig(t, vrOpts{})
	target, h := r.holder(vrOwner, "alpha")
	conn, _ := r.control(vrOwner)
	tok := r.token(vrOwner, conn, target)
	v, err := r.openView(vrOwner, tok, false)
	if err != nil {
		t.Fatal(err)
	}
	hc := h.accept(t)
	hello := hc.hello(t)
	hc.c.Close()
	// Read the raw end line.
	_ = v.pe.c.SetReadDeadline(time.Now().Add(vrPatience))
	endLine, err := v.pe.br.ReadString('\n')
	if err != nil || !strings.Contains(endLine, `"frame":"view-end"`) {
		t.Fatalf("end line %q, %v", endLine, err)
	}
	tickets, _ := h.counts()
	hash := vrDeskConn(r.streamID(target, 0))
	secrets := []string{hello.Ticket, tok, hash, vrIntent}
	if len(tickets) != 1 || tickets[0].ticket != hello.Ticket {
		t.Fatal("no ticket registered")
	}
	cfg := ViewRelayConfig{Holders: r.holders, Rand: bytes.NewReader([]byte(hello.Ticket))}
	vh := ViewHolder{Launch: h.launch, Lead: vrLead, Ticket: h.ticket, Dial: h.dial}
	var texts []string
	for _, x := range []any{cfg, &cfg, vh, &vh, r.relay} {
		texts = append(texts, fmt.Sprintf("%v", x), fmt.Sprintf("%+v", x), fmt.Sprintf("%#v", x), fmt.Sprint(x))
	}
	texts = append(texts, endLine, ErrViewHolderBusy.Error(), ErrViewHolderRefused.Error(), tickets[0].bind.String(), fmt.Sprintf("%#v", tickets[0].bind))
	for _, s := range texts {
		for _, secret := range secrets {
			if secret != "" && strings.Contains(s, secret) {
				t.Fatalf("%q holds a secret", s)
			}
		}
	}
}
