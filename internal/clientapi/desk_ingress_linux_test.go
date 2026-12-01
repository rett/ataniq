package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/peercred"
)

const (
	testAuthority = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testEUID      = 4300

	// The accounts of the test layout: none is a real one.
	uidOwner    = 1001
	uidKey3     = 1002
	uidLead     = 4310
	uidHolder   = 4311
	uidHome     = 4312
	uidWorkload = 4320 // and 4321, of a second project
	uidStranger = 9999
)

const deskMapText = "# the desks of the test host\n" +
	"1001 ataniq-desk-owner desk:owner owner\n" +
	"1002 ataniq-desk-key3 desk:key3 owner\n"

// lockedReader is a peercred.Fake that is safe to change while the accept
// loop reads it.
type lockedReader struct {
	mu sync.Mutex
	f  peercred.Fake
}

func (r *lockedReader) Read(c net.Conn) (peercred.Peer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.f.Read(c)
}

func (r *lockedReader) set(c net.Conn, uid uint32) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.f.ByConn == nil {
		r.f.ByConn = map[net.Conn]peercred.Cred{}
	}
	r.f.ByConn[c] = peercred.Cred{UID: uid, GID: 7, PID: 99}
}

func (r *lockedReader) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.f.Err = err
}

// countingHandler is an n4Handler that counts every call.
type countingHandler struct {
	n4Handler
	calls atomic.Int64
}

func (h *countingHandler) Capabilities(ctx context.Context) (TargetCapabilities, error) {
	h.calls.Add(1)
	return h.n4Handler.Capabilities(ctx)
}

func (h *countingHandler) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *ErrorBody) {
	h.calls.Add(1)
	return h.n4Handler.HandleManaged(ctx, target, op, params)
}

type refusal struct {
	uid    uint32
	reason string
}

// deskCfg is what a test changes in the default layout.
type deskCfg struct {
	mapText   string
	service   map[uint32]string
	authority string
	mopts     func(*ManagedOptions)
	opts      func(*DeskOptions)
	sys       func(*fakeSockSys)
}

// deskHarness is a desk listener over a fake listener and a fake system.
type deskHarness struct {
	t        *testing.T
	d        *DeskListener
	fl       *fakeListener
	reader   *lockedReader
	h        *countingHandler
	gate     *fakeGate
	logs     *closeLog
	sys      *fakeSockSys
	cancel   context.CancelFunc
	done     chan error
	mu       sync.Mutex
	refusals []refusal
}

// buildDesk makes the listener, without serving. It returns the error of
// ListenDesk and the harness, whose parts are set either way.
func buildDesk(t *testing.T, cfg deskCfg) (*deskHarness, error) {
	t.Helper()
	text := cfg.mapText
	if text == "" {
		text = deskMapText
	}
	mapPath := writeDeskMap(t, text)
	files := newFakeDeskSys(testDaemonGID)
	sys := cleanSockSys(t)
	sys.euid = testEUID
	sys.files = files
	sys.listener = newFakeListener()
	if cfg.sys != nil {
		cfg.sys(sys)
	}
	h := &deskHarness{t: t, fl: sys.listener.(*fakeListener), reader: &lockedReader{}, h: &countingHandler{},
		gate: &fakeGate{}, logs: &closeLog{}, sys: sys, done: make(chan error, 1)}
	mopts := ManagedOptions{Gate: h.gate, OnClose: func(p Principal, id ConnID, kind string, r CloseReason) {
		h.gate.closed(p, id)
		h.logs.add(p, id, kind, r)
	}}
	if cfg.mopts != nil {
		cfg.mopts(&mopts)
	}
	authority := cfg.authority
	if authority == "" {
		authority = testAuthority
	}
	opts := DeskOptions{
		Authority: authority, MapPath: mapPath, DaemonGID: testDaemonGID, SocketPath: testSockPath, DeskGID: testDeskGID,
		ServiceUIDs: cfg.service, Peer: h.reader,
		OnRefused: func(uid uint32, reason string) {
			h.mu.Lock()
			h.refusals = append(h.refusals, refusal{uid, reason})
			h.mu.Unlock()
		},
	}
	if cfg.opts != nil {
		cfg.opts(&opts)
	}
	d, err := listenDesk(sys, h.h, mopts, opts)
	h.d = d
	return h, err
}

// startDesk makes the listener and serves it until the test ends.
func startDesk(t *testing.T, cfg deskCfg) *deskHarness {
	t.Helper()
	h, err := buildDesk(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	go func() { h.done <- h.d.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-h.done:
		case <-time.After(10 * time.Second):
			t.Error("Serve did not return after its context ended")
		}
	})
	return h
}

// served waits for Serve to return and reports what it returned; the cleanup
// of startDesk waits for it again.
func (h *deskHarness) served(what string) error {
	h.t.Helper()
	select {
	case err := <-h.done:
		h.done <- err
		return err
	case <-time.After(10 * time.Second):
		h.t.Fatalf("Serve did not return after %s", what)
	}
	return nil
}

// connect hands a new connection of the peer with the UID to the listener.
// The peer's end reads every line the server writes.
func (h *deskHarness) connect(uid uint32) *deskPeer {
	h.t.Helper()
	serverEnd, peerEnd := net.Pipe()
	h.reader.set(serverEnd, uid)
	d := &deskPeer{t: h.t, c: peerEnd, lines: make(chan []byte, 64), ended: make(chan struct{}), server: serverEnd}
	go func() {
		defer close(d.ended)
		defer close(d.lines)
		buf := make([]byte, 0, 512)
		one := make([]byte, 1)
		for {
			if _, err := peerEnd.Read(one); err != nil {
				return
			}
			buf = append(buf, one[0])
			if one[0] == '\n' {
				d.lines <- append([]byte(nil), buf...)
				buf = buf[:0]
			}
		}
	}()
	h.t.Cleanup(func() { peerEnd.Close() })
	h.fl.conns <- serverEnd
	return d
}

func (h *deskHarness) refused() []refusal {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]refusal(nil), h.refusals...)
}

// wantRefused checks everything that a refused peer must see, and that nothing
// behind the admission was touched.
func (h *deskHarness) wantRefused(peer *deskPeer, uid uint32, reason string) {
	h.t.Helper()
	r, line := peer.response()
	if r.Protocol != ProtocolV2 || r.RequestID != "" || r.OK || r.Error == nil || r.Error.Code != CodeUnauthorized {
		h.t.Fatalf("refusal = %s", line)
	}
	if h.sys.wasGreeted(peer.server) {
		h.t.Fatal("a refused peer was sent the greeting")
	}
	// An open frame that the peer writes after connecting is never answered.
	peer.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	peer.c.Write([]byte(openControl + "\n"))
	if extra, ok := peer.next(100 * time.Millisecond); ok {
		h.t.Fatalf("a refused peer got a second line: %s", extra)
	}
	if !peer.waitClosed(10 * time.Second) {
		h.t.Fatal("the refused stream was not closed")
	}
	if got := h.refused(); len(got) != 1 || got[0] != (refusal{uid, reason}) {
		h.t.Fatalf("OnRefused = %+v, want {%d %s}", got, uid, reason)
	}
	snap := h.d.Counters()
	want := uint64(1)
	if reason == "peer-error" {
		if snap.PeerErrors != want || snap.RefusedUID != 0 {
			h.t.Fatalf("counters = %+v", snap)
		}
	} else if snap.RefusedUID != want || snap.PeerErrors != 0 {
		h.t.Fatalf("counters = %+v", snap)
	}
	h.wantUntouched()
}

func (h *deskHarness) wantUntouched() {
	h.t.Helper()
	if n := h.h.calls.Load(); n != 0 {
		h.t.Fatalf("the handler was called %d times", n)
	}
	h.gate.mu.Lock()
	opens, resolved := len(h.gate.opens), len(h.gate.resolved)
	h.gate.mu.Unlock()
	if opens != 0 || resolved != 0 {
		h.t.Fatalf("the gate was called: %d opens, %d resolves", opens, resolved)
	}
	if recs := h.logs.all(); len(recs) != 0 {
		h.t.Fatalf("OnClose ran: %+v", recs)
	}
}

// openAs connects a mapped peer and opens a control stream.
func (h *deskHarness) openAs(uid uint32) *deskPeer {
	h.t.Helper()
	peer := h.connect(uid)
	if r := peer.ask(openControl); !r.OK {
		h.t.Fatalf("open = %+v", r)
	}
	if !h.sys.wasGreeted(peer.server) {
		h.t.Fatal("an admitted peer was served without the greeting")
	}
	return peer
}

// testGreetingFailureUnserved: an admitted connection that cannot be sent the
// greeting is closed unserved, as a peer error.
func testGreetingFailureUnserved(t *testing.T) {
	h := startDesk(t, deskCfg{sys: func(s *fakeSockSys) { s.greetErr = errors.New("no credentials sent") }})
	peer := h.connect(uidOwner)
	select {
	case line, ok := <-peer.lines:
		if ok {
			t.Fatalf("the peer got a line: %s", line)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the connection stayed open")
	}
	if snap := h.d.Counters(); snap.PeerErrors != 1 || snap.RefusedUID != 0 {
		t.Fatalf("counters = %+v", snap)
	}
	h.wantUntouched()
}

func testServiceUIDRefused(t *testing.T, role, reason string, uids []uint32, withService bool) {
	for _, uid := range uids {
		t.Run(reasonName(uid), func(t *testing.T) {
			cfg := deskCfg{}
			if withService {
				cfg.service = map[uint32]string{}
				for _, u := range uids {
					cfg.service[u] = role
				}
			}
			h := startDesk(t, cfg)
			peer := h.connect(uid)
			h.wantRefused(peer, uid, reason)
			// The stream of a mapped desk still works beside the refusals.
			if r := h.openAs(uidOwner).ask(n4Read("conversation.read")); r.OK {
				t.Fatal("a read without capabilities succeeded")
			}
			// A map that names the UID makes ListenDesk refuse.
			line := strconv.FormatUint(uint64(uid), 10) + " service_acct desk:service owner\n"
			h2, err := buildDesk(t, deskCfg{mapText: deskMapText + line, service: cfg.service})
			if err == nil || h2.d != nil {
				t.Fatalf("ListenDesk accepted a map that names UID %d: %v", uid, err)
			}
			if h2.sys.newFiles != 0 || h2.sys.listeners != 0 {
				t.Fatal("a listener was made for a refused map")
			}
		})
	}
}

func reasonName(uid uint32) string { return "uid " + strconv.FormatUint(uint64(uid), 10) }

func testV1Refused(t *testing.T) {
	const v1Open = `{"protocol":"ataniq.client/1","request_id":"o","frame":"open","kind":"control"}`
	t.Run("hello as the first line", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		peer := h.connect(uidOwner)
		wantError(t, peer.ask(helloReq), CodeForbidden)
		if !peer.waitClosed(5 * time.Second) {
			t.Fatal("the stream stayed open")
		}
		h.wantUntouched()
	})
	t.Run("v1 open frame", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		peer := h.connect(uidOwner)
		r := peer.ask(v1Open)
		wantError(t, r, CodeUnsupportedProtocol)
		if !reflect.DeepEqual(r.Error.SupportedProtocols, []string{ProtocolV2}) {
			t.Fatalf("supported_protocols = %v", r.Error.SupportedProtocols)
		}
		if !peer.waitClosed(5 * time.Second) {
			t.Fatal("the stream stayed open")
		}
		h.wantUntouched()
	})
	t.Run("v1 status after a v2 control open", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		peer := h.openAs(uidOwner)
		for _, req := range []string{statusReq, helloReq} {
			r := peer.ask(req)
			wantError(t, r, CodeUnsupportedProtocol)
			if r.Protocol != ProtocolV2 || !reflect.DeepEqual(r.Error.SupportedProtocols, []string{ProtocolV2}) {
				t.Fatalf("response = %+v", r)
			}
		}
		if n := h.h.calls.Load(); n != 0 {
			t.Fatalf("the handler was called %d times for v1 lines", n)
		}
		if got := h.gate.opened(); len(got) != 1 {
			t.Fatalf("gate opens = %+v", got)
		}
	})
}

func testPrincipalFromMap(t *testing.T) {
	owner := Principal{Issuer: testAuthority, ClientID: "desk:owner"}
	key3 := Principal{Issuer: testAuthority, ClientID: "desk:key3"}
	var mu sync.Mutex
	seen := map[ConnID]Principal{}
	h := startDesk(t, deskCfg{})
	h.h.setOps(owner, "a", "conversation.read")
	h.h.setOps(key3, "a", "conversation.read")
	h.h.handle = func(ctx context.Context, target, op string) (any, *ErrorBody) {
		p, _ := PrincipalFromContext(ctx)
		id, _ := ConnFromContext(ctx)
		mu.Lock()
		seen[id] = p
		mu.Unlock()
		return "served", nil
	}
	a, b := h.openAs(uidOwner), h.openAs(uidKey3)
	for _, peer := range []*deskPeer{a, b} {
		if r := peer.ask(n4Read("conversation.read")); !r.OK {
			t.Fatalf("read = %+v", r)
		}
	}
	opens := h.gate.opened()
	if len(opens) != 2 {
		t.Fatalf("gate opens = %+v", opens)
	}
	byID := map[ConnID]Principal{opens[0].id: opens[0].p, opens[1].id: opens[1].p}
	if byID[opens[0].id] == byID[opens[1].id] {
		t.Fatalf("two desks have one principal: %+v", opens)
	}
	for id, p := range byID {
		if p.Issuer != testAuthority || (p != owner && p != key3) {
			t.Fatalf("gate principal = %+v", p)
		}
		mu.Lock()
		got := seen[id]
		mu.Unlock()
		if got != p {
			t.Fatalf("the handler saw %+v on the connection that opened as %+v", got, p)
		}
	}
	// A desk cannot name another principal.
	claim := `"principal":{"issuer":"` + testAuthority + `","client_id":"desk:key3"}`
	forged := `{"protocol":"ataniq.client/2","request_id":"f","op":"conversation.read","target":"a",` + claim + `}`
	wantError(t, a.ask(forged), CodeForbidden)
	b2 := h.connect(uidOwner)
	wantError(t, b2.ask(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control",`+claim+`}`), CodeForbidden)
	a.c.Close()
	b.c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for len(h.logs.all()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	closed := map[Principal]ConnID{}
	for _, rec := range h.logs.all() {
		if rec.kind != KindControl || rec.id.IsZero() || byID[rec.id] != rec.p {
			t.Fatalf("OnClose = %+v; gate opens %+v", rec, opens)
		}
		closed[rec.p] = rec.id
	}
	if len(closed) != 2 {
		t.Fatalf("OnClose calls = %+v", h.logs.all())
	}
	if e, ok := h.d.Map().ByClientID("desk:key3"); !ok || e.Account != "ataniq-desk-key3" || e.UID != uidKey3 {
		t.Fatalf("the listener's map: %+v, %v", e, ok)
	}
}

func testIssuerIsInstanceAuthority(t *testing.T) {
	t.Run("every desk gets the configured authority", func(t *testing.T) {
		auth := strings.Repeat("f0", 32)
		h := startDesk(t, deskCfg{authority: auth})
		h.openAs(uidOwner)
		h.openAs(uidKey3)
		opens := h.gate.opened()
		if len(opens) != 2 {
			t.Fatalf("gate opens = %+v", opens)
		}
		for _, o := range opens {
			if o.p.Issuer != auth {
				t.Fatalf("issuer = %q, want %q", o.p.Issuer, auth)
			}
		}
	})
	good := strings.Repeat("ab", 32)
	for name, auth := range map[string]string{
		"empty":                "",
		"63 digits":            good[:63],
		"65 digits":            good + "a",
		"upper case":           strings.ToUpper(good),
		"one upper-case digit": "A" + good[1:],
		"a non-hex byte":       "g" + good[1:],
		"a trailing newline":   good[:63] + "\n",
		"a desk prefix":        "desk:" + good[:59],
		"a desk prefix added":  "desk:" + good,
		"a space":              " " + good[1:],
	} {
		t.Run("refuses an authority that is "+name, func(t *testing.T) {
			h, err := buildDesk(t, deskCfg{authority: auth, opts: func(o *DeskOptions) { o.Authority = auth }})
			if err == nil || h.d != nil {
				t.Fatalf("authority %q accepted", auth)
			}
			if h.sys.newFiles != 0 || h.sys.listeners != 0 {
				t.Fatal("a listener was made")
			}
		})
	}
	t.Run("a map line cannot carry an issuer", func(t *testing.T) {
		h, err := buildDesk(t, deskCfg{mapText: "1001 ataniq-desk-owner desk:owner owner " + good + "\n"})
		if !errors.Is(err, ErrDeskMap) || h.d != nil {
			t.Fatalf("err = %v", err)
		}
		if _, err := ParseDeskMap([]byte("1001 ataniq-desk-owner " + good + ":desk:owner owner\n")); !errors.Is(err, ErrDeskMap) {
			t.Fatalf("an issuer in the principal field: %v", err)
		}
	})
	t.Run("the authority is the only source of an issuer", func(t *testing.T) {
		files, err := filepath.Glob("desk*.go")
		if err != nil {
			t.Fatal(err)
		}
		var sources []string
		fset := token.NewFileSet()
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(fset, name, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				var value ast.Expr
				switch n := n.(type) {
				case *ast.KeyValueExpr:
					if id, ok := n.Key.(*ast.Ident); ok && id.Name == "Issuer" {
						value = n.Value
					}
				case *ast.AssignStmt:
					for i, lhs := range n.Lhs {
						if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Issuer" && i < len(n.Rhs) {
							value = n.Rhs[i]
						}
					}
				}
				if value != nil {
					end := fset.Position(value.End()).Offset
					sources = append(sources, name+": "+string(src[fset.Position(value.Pos()).Offset:end]))
				}
				return true
			})
		}
		if want := []string{"desk_serve_linux.go: d.authority"}; !reflect.DeepEqual(sources, want) {
			t.Fatalf("assignments to Issuer in the desk files: %q, want %q", sources, want)
		}
	})
}

func testMapNamingServiceUIDRefused(t *testing.T) {
	for role, uid := range map[string]uint32{
		ServiceDaemon: 4301, ServiceHome: uidHome, ServiceHolder: uidHolder, ServiceWorkload: uidWorkload, ServiceLead: uidLead,
	} {
		t.Run(role, func(t *testing.T) {
			h, err := buildDesk(t, deskCfg{
				mapText: deskMapText + strconv.FormatUint(uint64(uid), 10) + " svc_acct desk:svc owner\n",
				service: map[uint32]string{uid: role},
			})
			if err == nil || h.d != nil {
				t.Fatalf("a map that names the %s UID was accepted", role)
			}
			if h.sys.newFiles != 0 || h.sys.listeners != 0 {
				t.Fatal("a listener was made")
			}
		})
	}
	t.Run("the effective UID is a service UID though it is not listed", func(t *testing.T) {
		h, err := buildDesk(t, deskCfg{mapText: deskMapText + strconv.FormatUint(testEUID, 10) + " svc_acct desk:svc owner\n"})
		if err == nil || h.d != nil {
			t.Fatal("a map that names the effective UID was accepted")
		}
	})
	t.Run("an unknown role refuses", func(t *testing.T) {
		for _, role := range []string{"", "admin", "Lead", "desk", "root", "daemon "} {
			h, err := buildDesk(t, deskCfg{service: map[uint32]string{uidLead: role}})
			if err == nil || h.d != nil {
				t.Fatalf("role %q accepted", role)
			}
		}
	})
	t.Run("a map with no desk is ErrNoDesks", func(t *testing.T) {
		if _, err := buildDesk(t, deskCfg{mapText: "# none\n"}); !errors.Is(err, ErrNoDesks) {
			t.Fatalf("err = %v", err)
		}
	})
}

func testDeskConfigRefused(t *testing.T) {
	cases := map[string]deskCfg{
		"a ResolvePrincipal": {mopts: func(m *ManagedOptions) {
			m.ResolvePrincipal = func(context.Context, net.Conn) (Principal, error) { return Principal{Issuer: "x", ClientID: "y"}, nil }
		}},
		"no gate":           {mopts: func(m *ManagedOptions) { m.Gate = nil }},
		"a DeskGID of 0":    {opts: func(o *DeskOptions) { o.DeskGID = 0 }},
		"a daemon GID of 0": {opts: func(o *DeskOptions) { o.DaemonGID = 0 }},
		"another socket":    {opts: func(o *DeskOptions) { o.SocketPath = testSockDir + "/other.sock" }},
		"a relative map":    {opts: func(o *DeskOptions) { o.MapPath = "desks" }},
		"a bad descriptor environment": {sys: func(s *fakeSockSys) {
			delete(s.env, "LISTEN_PID")
		}},
	}
	for name, cfg := range cases {
		t.Run(name, func(t *testing.T) {
			h, err := buildDesk(t, cfg)
			if err == nil || h.d != nil {
				t.Fatal("ListenDesk accepted the configuration")
			}
			if h.sys.listeners != 0 {
				t.Fatal("a listener was made")
			}
		})
	}
	t.Run("a nil handler", func(t *testing.T) {
		if _, err := listenDesk(cleanSockSys(t), nil, ManagedOptions{Gate: &fakeGate{}}, DeskOptions{}); err == nil {
			t.Fatal("a nil handler was accepted")
		}
	})
	t.Run("no bind path in the options", func(t *testing.T) {
		typ := reflect.TypeOf(DeskOptions{})
		for i := 0; i < typ.NumField(); i++ {
			if name := strings.ToLower(typ.Field(i).Name); strings.Contains(name, "bind") || strings.Contains(name, "listen") || strings.Contains(name, "chmod") {
				t.Fatalf("DeskOptions has a field %s", typ.Field(i).Name)
			}
		}
	})
}

func testServeEndsWithContext(t *testing.T) {
	h := startDesk(t, deskCfg{})
	owner := h.openAs(uidOwner)
	key3 := h.openAs(uidKey3)
	h.cancel()
	if err := h.served("its context ended"); err != nil {
		t.Fatalf("Serve = %v", err)
	}
	// Serve returns after every ServeConn did, so OnClose has run already.
	recs := h.logs.all()
	if len(recs) != 2 {
		t.Fatalf("OnClose calls = %+v", recs)
	}
	got := map[string]bool{}
	for _, rec := range recs {
		if rec.reason != CloseShutdown || rec.kind != KindControl || rec.p.Issuer != testAuthority {
			t.Fatalf("OnClose = %+v", rec)
		}
		got[rec.p.ClientID] = true
	}
	if !got["desk:owner"] || !got["desk:key3"] {
		t.Fatalf("OnClose principals = %v", got)
	}
	if !owner.waitClosed(5*time.Second) || !key3.waitClosed(5*time.Second) {
		t.Fatal("a stream stayed open")
	}
	select {
	case <-h.fl.closed:
	default:
		t.Fatal("the listener was not closed")
	}
	h.d.Close()
	h.d.Close()
	if n := len(h.logs.all()); n != 2 {
		t.Fatalf("OnClose ran %d times in all", n)
	}
	if err := h.d.Serve(context.Background()); err == nil {
		t.Fatal("a closed listener served again")
	}
	t.Run("Close ends Serve too", func(t *testing.T) {
		h := startDesk(t, deskCfg{})
		peer := h.openAs(uidOwner)
		h.d.Close()
		h.d.Close()
		if err := h.served("Close"); err != nil {
			t.Fatalf("Serve = %v", err)
		}
		if !peer.waitClosed(5 * time.Second) {
			t.Fatal("the stream stayed open")
		}
		if n := len(h.logs.all()); n != 1 {
			t.Fatalf("OnClose ran %d times", n)
		}
	})
}
