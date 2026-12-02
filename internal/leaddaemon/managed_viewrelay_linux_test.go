package leaddaemon

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// The view relay against a real managed server and desk control, a fake
// directory, fake holders that speak wire over net.Pipe, and a fake resolver
// of holders. No socket, no unit, no network.

// TestN4ViewRelay holds the cases of the view relay (N4 J6).
func TestN4ViewRelay(t *testing.T) {
	t.Run("NoLaunchNoDial", testViewNoLaunchNoDial)
	t.Run("OpenLineAgrees", testViewOpenLineAgrees)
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
	r.m[p][deskcontrol.Target(target)] = deskcontrol.LaunchID("launch/7/" + vrIntent)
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

	mu      sync.Mutex
	answers []error
	tickets []vrTicket
	dials   int
	// via, when set, registers the ticket in place of the script.
	via func(ctx context.Context, ticket string, bind wire.AttachBinding) error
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

func (h *vrHolder) dial(context.Context) (net.Conn, error) {
	h.mu.Lock()
	h.dials++
	h.mu.Unlock()
	return nil, errors.New("no attach socket in these cases")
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
	peers    map[clientapi.Principal][]net.Conn
}

func newVRRig(t *testing.T, o vrOpts) *vrRig {
	t.Helper()
	r := &vrRig{t: t, rows: &vrRows{m: map[clientapi.Principal]map[deskcontrol.Target]deskcontrol.LaunchID{}},
		served: map[string][]clientapi.ConnID{}, peers: map[clientapi.Principal][]net.Conn{}}
	r.holders = &vrHolders{rows: r.rows, m: map[string]*vrHolder{}}
	desk, err := deskcontrol.New(deskcontrol.Config{
		Now: time.Now, Rand: rand.Reader, Directory: r.rows, Home: vrHome{}, Admissions: vrAdmissions{}, EndConn: r.endConn,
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
		ServeView: r.serveView,
	})
	return r
}

// holder adds a target of p with its holder.
func (r *vrRig) holder(p clientapi.Principal, project string) (string, *vrHolder) {
	target := vrTarget(project)
	h := &vrHolder{lead: vrLead, launch: wire.LaunchID{Epoch: 7, Intent: vrIntent}}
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

// endConn is the desk's EndConn: it ends every desk stream of p.
func (r *vrRig) endConn(p clientapi.Principal, _ clientapi.ConnID) {
	r.mu.Lock()
	peers := append([]net.Conn(nil), r.peers[p]...)
	r.mu.Unlock()
	for _, c := range peers {
		c.Close()
	}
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
	r.mu.Lock()
	r.peers[p] = append(r.peers[p], cli)
	r.mu.Unlock()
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
	tok, err := r.desk.IssueView(p, conn, deskcontrol.Target(target))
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

func vrDeskConn(id clientapi.ConnID) string { return deskcontrol.HashConn(id) }

// ---- the cases ----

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
