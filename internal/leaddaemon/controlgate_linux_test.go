package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	mrand "math/rand/v2"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/seatgate"
)

// The tests of the gate-side control cards (controlgate_linux.go and
// controlgate_decide_linux.go). They carry no build tag and open no socket:
// the desk is a real deskcontrol.Desk whose control connections are opened
// through a real clientapi.ManagedServer over net.Pipe, the list of keys a
// real seatkeys file in a temporary folder, the passkeys webauthntest's, the
// clock a fake one. Every top-level name here starts with cg, so that nothing
// collides with the tagged test files of the package.

// cgCases are the subtests of TestN4, in the order they run; each test file
// adds its own in init.
var cgCases []struct {
	name string
	fn   func(*testing.T)
}

func cgCase(name string, fn func(*testing.T)) {
	cgCases = append(cgCases, struct {
		name string
		fn   func(*testing.T)
	}{name, fn})
}

func TestN4(t *testing.T) {
	for _, c := range cgCases {
		t.Run(c.name, c.fn)
	}
}

const (
	cgOrigin = "https://seat.example.invalid"
	cgRPID   = "seat.example.invalid"
	cgNonce  = "5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c5c"
	cgWords  = "acorn bridge cedar delta ember falcon garden harbor"
	cgHome   = "tools home"
)

var (
	cgOwner = clientapi.Principal{Issuer: "desk", ClientID: "desk:owner"}
	cgOther = clientapi.Principal{Issuer: "desk", ClientID: "desk:other"}
	cgStart = time.Date(2026, 11, 28, 10, 40, 0, 0, time.UTC)
)

// cgClock is the fake clock of the tests.
type cgClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *cgClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *cgClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// cgRows is the desk's directory: the targets every principal may control,
// at their launch.
type cgRows struct {
	mu sync.Mutex
	m  map[deskcontrol.Target]deskcontrol.LaunchID
}

func (r *cgRows) Launch(_ deskcontrol.Principal, t deskcontrol.Target) (deskcontrol.LaunchID, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	l, ok := r.m[t]
	return l, ok
}

func (r *cgRows) set(t deskcontrol.Target, l deskcontrol.LaunchID) {
	r.mu.Lock()
	r.m[t] = l
	r.mu.Unlock()
}

type cgHomeView struct{}

func (cgHomeView) Current() deskcontrol.HomeView {
	return deskcontrol.HomeView{Session: "S1", ViewFresh: true}
}

type cgAdmissions struct{}

func (cgAdmissions) AppendAdmitted(deskcontrol.AdmittedRecord) error { return nil }

// cgNames names a target as a lead of its own project, and a launch by its
// digest; a target "unnamed" and the empty launch have no name.
type cgNames struct{}

func (cgNames) Lead(t deskcontrol.Target) (controlcard.Lead, bool) {
	if t == "unnamed" {
		return controlcard.Lead{}, false
	}
	return controlcard.Lead{Authority: strings.Repeat("0f", 32), Project: string(t), Role: "lead", Generation: "4", BindingID: "bd-" + string(t)}, true
}

func (cgNames) Launch(id deskcontrol.LaunchID) (controlcard.Launch, bool) {
	if id == "" {
		return controlcard.Launch{}, false
	}
	sum := sha256.Sum256([]byte(id))
	return controlcard.Launch{RoleEpoch: "12", Intent: hex.EncodeToString(sum[:16])}, true
}

// cgCounts are the held and queued sends.
type cgCounts struct {
	mu     sync.Mutex
	held   int
	queued map[deskcontrol.Target]int
}

func (c *cgCounts) Held(deskcontrol.Principal) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.held
}

func (c *cgCounts) Queued(_ deskcontrol.Principal, t deskcontrol.Target) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.queued[t]
}

// cgConn is a server end of a pipe with the principal it proved.
type cgConn struct {
	net.Conn
	p clientapi.Principal
}

// cgPeer is the desk's end of a stream served by the real managed server.
type cgPeer struct {
	c     net.Conn
	br    *bufio.Reader
	ended chan struct{}
}

func (pe *cgPeer) waitEnded(d time.Duration) bool {
	select {
	case <-pe.ended:
		return true
	case <-time.After(d):
		return false
	}
}

// cgRig is a desk, the control-card service over it, the gate's handler, a
// key file with one phone paired, and a record of what each reported.
type cgRig struct {
	t      *testing.T
	clk    *cgClock
	rows   *cgRows
	desk   *deskcontrol.Desk
	srv    *clientapi.ManagedServer
	keys   *seatkeys.KeyFile
	keyDir string
	auth   *seatauth.Auth
	svc    *ControlCards
	h      *gatehost.Handler
	gateID seatgate.Identity
	seatID seatgate.Identity
	gate   ownerwire.Gate
	counts *cgCounts
	phone  *webauthntest.Authenticator
	cred   string
	// fanout, when set, is the desk's sink in place of the service's
	// Observe (a test that wraps it).
	fanout func(deskcontrol.Event)

	mu      sync.Mutex
	cardEvs []CardEvent
	deskEvs []deskcontrol.Event
	acts    []controljournal.Record
	ended   []deskcontrol.ConnID
	logs    []string
	views   map[deskcontrol.Principal][]*cgPeer
	ctl     map[deskcontrol.ConnID]*cgPeer
}

func cgIdentity(t *testing.T, name string) seatgate.Identity {
	t.Helper()
	certPEM, keyPEM, err := seatgate.GenerateIdentity(rand.Reader, time.Now(), name)
	if err != nil {
		t.Fatal(err)
	}
	id, err := seatgate.ParseIdentity(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newCGRig(t *testing.T) *cgRig {
	t.Helper()
	r := &cgRig{t: t, clk: &cgClock{t: cgStart}, rows: &cgRows{m: map[deskcontrol.Target]deskcontrol.LaunchID{}},
		counts: &cgCounts{queued: map[deskcontrol.Target]int{}}, gateID: cgIdentity(t, "gate"), seatID: cgIdentity(t, "seat"),
		views: map[deskcontrol.Principal][]*cgPeer{}, ctl: map[deskcontrol.ConnID]*cgPeer{}}
	r.gate = ownerwire.Gate{Instance: r.gateID.Fingerprint(), Origin: cgOrigin, RPID: cgRPID}
	desk, err := deskcontrol.New(deskcontrol.Config{
		Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{7}), Directory: r.rows, Home: cgHomeView{}, Admissions: cgAdmissions{},
		Sink: func(e deskcontrol.Event) {
			r.mu.Lock()
			r.deskEvs = append(r.deskEvs, e)
			f := r.fanout
			r.mu.Unlock()
			if f != nil {
				f(e)
				return
			}
			r.svc.Observe(e)
		},
		EndConn: r.endConn,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.desk = desk
	r.srv = clientapi.NewManagedServer(cgNoOps{}, clientapi.ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (clientapi.Principal, error) { return c.(cgConn).p, nil },
		Gate:             desk, OnClose: desk.OnClose, LivenessInterval: time.Hour,
		ServeView: func(ctx context.Context, _ *clientapi.ViewStream) { <-ctx.Done() },
	})
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	keys, err := seatkeys.OpenKeys(filepath.Join(dir, "keys"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { keys.Close() })
	r.keys = keys
	r.keyDir = dir
	auth, err := seatauth.New(seatauth.Config{Keys: keys, Now: func() (time.Time, time.Time) { n := r.clk.now(); return n, n },
		// As the managed daemon sets it: Notice alone, into its log.
		Notice: func(line string) {
			r.mu.Lock()
			r.logs = append(r.logs, "seat: "+SafeText(line))
			r.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.auth = auth
	r.phone, r.cred = r.pair(cgStart.Add(-48 * time.Hour))
	svc, err := NewControlCards(ControlCardsConfig{
		NewestAt: r.clk.now,
		Journal: func(rec controljournal.Record) error {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.acts = append(r.acts, rec)
			return nil
		}, Desk: desk, Auth: auth, Keys: keys, Gate: r.gate, HomeName: cgHome,
		Pinned: func(fp string) bool { return fp == r.seatID.Fingerprint() },
		Desks:  []ControlDeskName{{Principal: cgOwner, Account: "ataniq-desk-owner"}, {Principal: cgOther, Account: "ataniq_desk_other"}},
		Leads:  cgNames{}, Counts: r.counts, Now: r.clk.now, Rand: mrand.NewChaCha8([32]byte{9}),
		Log: func(format string, a ...any) {
			r.mu.Lock()
			r.logs = append(r.logs, fmtLine(format, a...))
			r.mu.Unlock()
		},
		Sink: func(e CardEvent) {
			r.mu.Lock()
			r.cardEvs = append(r.cardEvs, e)
			r.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	r.svc = svc
	h, err := svc.Handler()
	if err != nil {
		t.Fatal(err)
	}
	r.h = h
	r.rows.set("tools", "L1")
	r.rows.set("web", "L2")
	return r
}

// fmtLine formats a log line as the daemon's log does.
func fmtLine(format string, a ...any) string {
	var b strings.Builder
	b.WriteString(format)
	for _, v := range a {
		b.WriteString(" ")
		switch x := v.(type) {
		case string:
			b.WriteString(x)
		case error:
			b.WriteString(x.Error())
		default:
			j, _ := json.Marshal(x)
			b.Write(j)
		}
	}
	return b.String()
}

// cgNoOps is a managed handler that offers nothing: the streams only open.
type cgNoOps struct{}

func (cgNoOps) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	return clientapi.TargetCapabilities{}, nil
}

func (cgNoOps) HandleManaged(context.Context, string, string, json.RawMessage) (any, *clientapi.ErrorBody) {
	return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden}
}

// endConn is the desk's EndConn: it records the id and ends the stream.
func (r *cgRig) endConn(p deskcontrol.Principal, id deskcontrol.ConnID) {
	r.mu.Lock()
	r.ended = append(r.ended, id)
	pe := r.ctl[id]
	views := r.views[p]
	r.mu.Unlock()
	if pe != nil {
		pe.c.Close()
		return
	}
	for _, v := range views {
		v.c.Close()
	}
}

// serve opens a stream of p on the managed server and sends its open frame.
func (r *cgRig) serve(p deskcontrol.Principal, open string) (*cgPeer, clientapi.Response) {
	r.t.Helper()
	srv, cli := net.Pipe()
	pe := &cgPeer{c: cli, br: bufio.NewReader(cli), ended: make(chan struct{})}
	go func() {
		defer close(pe.ended)
		r.srv.ServeConn(context.Background(), cgConn{srv, p})
	}()
	r.t.Cleanup(func() { cli.Close(); <-pe.ended })
	cli.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := cli.Write([]byte(open + "\n")); err != nil {
		r.t.Fatal(err)
	}
	raw, err := pe.br.ReadBytes('\n')
	if err != nil {
		r.t.Fatalf("no answer to the open frame: %v", err)
	}
	cli.SetDeadline(time.Time{})
	var resp clientapi.Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		r.t.Fatal(err)
	}
	return pe, resp
}

// connect opens the control connection of p.
func (r *cgRig) connect(p deskcontrol.Principal) (deskcontrol.ConnID, *cgPeer) {
	r.t.Helper()
	pe, resp := r.serve(p, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
	if resp.Error != nil {
		r.t.Fatalf("open: %+v", resp.Error)
	}
	st := r.desk.State(p)
	if !st.HasConn {
		r.t.Fatal("the desk did not take the connection")
	}
	r.mu.Lock()
	r.ctl[st.Conn] = pe
	r.mu.Unlock()
	return st.Conn, pe
}

// view opens a view stream of p for a target, under its control connection.
func (r *cgRig) view(p deskcontrol.Principal, conn deskcontrol.ConnID, target deskcontrol.Target) *cgPeer {
	r.t.Helper()
	launch, _ := r.rows.Launch(p, target)
	token, err := r.desk.IssueView(p, conn, deskcontrol.TargetRef{Target: target, Launch: launch})
	if err != nil {
		r.t.Fatal(err)
	}
	pe, resp := r.serve(p, `{"protocol":"ataniq.client/2","request_id":"v","frame":"open","kind":"view-stream","token":"`+token+`"}`)
	if resp.Error != nil {
		r.t.Fatalf("view: %+v", resp.Error)
	}
	r.mu.Lock()
	r.views[p] = append(r.views[p], pe)
	r.mu.Unlock()
	return pe
}

// seatUp says a pinned seat connected.
func (r *cgRig) seatUp() { r.svc.PeerUp(seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, true) }

// pair makes a passkey for the seat's origin and puts it on the key file, for
// the managed seat (principal ""). It returns the phone and its display id.
func (r *cgRig) pair(at time.Time) (*webauthntest.Authenticator, string) {
	r.t.Helper()
	a, err := webauthntest.New(cgRPID, cgOrigin)
	if err != nil {
		r.t.Fatal(err)
	}
	reg := a.Create(bytes.Repeat([]byte{1}, 32))
	c, err := credkind.Register(credkind.RegistrationInput{RPID: a.RPID, CredentialID: reg.CredentialID, SPKI: reg.PublicKey, AuthenticatorData: reg.AuthenticatorData})
	if err != nil {
		r.t.Fatal(err)
	}
	add := r.keys.AddKey
	if rows, err := r.keys.EnrollmentKeys(); err == nil && len(rows) == 0 {
		add = r.keys.AddFirstKey
	}
	k, err := add(seatkeys.NewKey{CredentialID: c.CredentialID, PublicKey: c.SPKI, Kind: c.Kind, AAGUID: c.AAGUID,
		BackupEligible: c.BackupEligible, BackupState: c.BackupState, Counter: c.SignCount, PairedAt: at, Words: cgWords})
	if err != nil {
		r.t.Fatal(err)
	}
	return a, k.ID
}

// request asks for a window of p on conn over the targets, as the console's
// window.request does.
func (r *cgRig) request(p deskcontrol.Principal, conn deskcontrol.ConnID, targets ...deskcontrol.Target) deskcontrol.RequestInfo {
	r.t.Helper()
	var refs []deskcontrol.TargetRef
	for _, tg := range targets {
		l, _ := r.rows.Launch(p, tg)
		refs = append(refs, deskcontrol.TargetRef{Target: tg, Launch: l})
	}
	info, err := r.desk.Request(p, conn, deskcontrol.WindowRequest{Targets: refs, Ops: []deskcontrol.Op{deskcontrol.OpStop}, Nonce: cgNonce})
	if err != nil {
		r.t.Fatal(err)
	}
	return info
}

// raise requests a window and raises its card.
func (r *cgRig) raise(p deskcontrol.Principal, conn deskcontrol.ConnID, targets ...deskcontrol.Target) (deskcontrol.RequestInfo, CardRef) {
	r.t.Helper()
	info := r.request(p, conn, targets...)
	ref, err := r.svc.RaiseRequest(info)
	if err != nil {
		r.t.Fatalf("raise: %v", err)
	}
	return info, ref
}

// call sends one seat.control call through the gate's handler, as the pinned
// seat.
func (r *cgRig) call(p ownerwire.SeatControlParams) (ownerwire.SeatControlResult, string) {
	r.t.Helper()
	b, err := ownerwire.EncodeSeatControlParams(p)
	if err != nil {
		r.t.Fatalf("params %+v: %v", p, err)
	}
	return r.callRaw(p.Verb, b)
}

func (r *cgRig) callRaw(verb string, params []byte) (ownerwire.SeatControlResult, string) {
	r.t.Helper()
	out, err := r.h.Handle(context.Background(), seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, ownerwire.OpSeatControl, params)
	if err != nil {
		var ce seatgate.CodedError
		if !errors.As(err, &ce) {
			r.t.Fatalf("an error with no code: %v", err)
		}
		return ownerwire.SeatControlResult{}, ce.Code()
	}
	res, err := ownerwire.DecodeSeatControlResult(verb, out)
	if err != nil {
		r.t.Fatalf("the answer %s does not decode: %v", out, err)
	}
	return res, ""
}

func (r *cgRig) state() ownerwire.SeatControlState {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbState})
	if code != "" {
		r.t.Fatalf("state: %s", code)
	}
	return *res.State
}

func (r *cgRig) show(id string) (ownerwire.SeatControlShown, string) {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbShow, Card: id})
	if code != "" {
		return ownerwire.SeatControlShown{}, code
	}
	return *res.Shown, ""
}

func (r *cgRig) showState(id string) string {
	r.t.Helper()
	s, code := r.show(id)
	if code != "" {
		return code
	}
	return s.State
}

func (r *cgRig) act(act string, p deskcontrol.Principal, epoch int) (string, string) {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbAct, Credential: r.cred, Act: act, Principal: p.ClientID, Epoch: epoch})
	if code != "" {
		return "", code
	}
	return res.Acted.Card, ""
}

func (r *cgRig) pendingIDs() []string {
	var out []string
	for _, p := range r.state().Pending {
		out = append(out, p.ID)
	}
	return out
}

func (r *cgRig) cardEvents() []CardEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.cardEvs)
}

func (r *cgRig) endedConns() []deskcontrol.ConnID {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.ended)
}

func (r *cgRig) logLines() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.logs)
}

// cgEventually polls cond until it holds, or fails after five seconds.
func cgEventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// cgControlFiles are the non-test files of the control gate.
func cgControlFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("controlgate*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if !strings.HasSuffix(f, "_test.go") {
			out = append(out, f)
		}
	}
	if len(out) == 0 {
		t.Fatal("no control gate file")
	}
	return out
}

// cgImports are the direct imports of the files.
func cgImports(t *testing.T, files []string) []string {
	t.Helper()
	seen := map[string]bool{}
	for _, name := range files {
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			seen[p] = true
		}
	}
	var out []string
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func init() {
	// A window request's card: listed while it waits, shown as its canonical
	// bytes under their digest, with the desk's own code and the gate's
	// fingerprint; withdrawn by a request that replaces it, and by the end of
	// its connection.
	cgCase("RaiseAndWithdraw", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, pe := r.connect(cgOwner)
		info, ref := r.raise(cgOwner, conn, "tools", "web")
		if ref.Code != info.Code || ref.ID == string(info.ID) || !strings.HasPrefix(ref.ID, "cc-") || len(ref.ID) != 35 ||
			!ownerwire.ValidControlCardID(ref.ID) || !ref.ExpiresAt.Equal(info.ExpiresAt) {
			t.Fatalf("ref %+v for request %+v", ref, info)
		}
		st := r.state()
		if len(st.Pending) != 1 || st.Pending[0].ID != ref.ID || st.Pending[0].Kind != "window" || st.Pending[0].Principal != "desk:owner" {
			t.Fatalf("state %+v", st)
		}
		shown, code := r.show(ref.ID)
		if code != "" || shown.State != "pending" || record.Digest(shown.Card) != shown.SHA256 {
			t.Fatalf("show %+v %s", shown, code)
		}
		card, err := controlcard.Decode(shown.Card)
		if err != nil {
			t.Fatal(err)
		}
		if st.Pending[0].Code != card.Code || card.Code != info.Code {
			t.Fatalf("the state lists the code %q of the card %q", st.Pending[0].Code, card.Code)
		}
		if canon, err := controlcard.Encode(card); err != nil || !bytes.Equal(canon, shown.Card) {
			t.Fatalf("the bytes are not canonical: %v", err)
		}
		if card.ID != ref.ID || card.Code != info.Code || card.Home.Gate != r.gateID.Fingerprint() || card.Home.Name != cgHome ||
			card.Desk.Principal != "desk:owner" || card.Desk.Account != "ataniq-desk-owner" || card.SeatKeys != 1 ||
			card.Desk.Conn == nil || card.Desk.Conn.Hash != info.ConnHash || card.Desk.Conn.Nonce != cgNonce ||
			card.Window == nil || len(card.Window.Targets) != 2 || card.Window.IdleSeconds != 1800 || card.Window.AbsoluteSeconds != 8*3600 {
			t.Fatalf("card %+v", card)
		}
		// A request that replaces it withdraws it, and the old request
		// raises nothing again.
		info2, ref2 := r.raise(cgOwner, conn, "tools")
		if got := r.showState(ref.ID); got != "withdrawn" {
			t.Fatalf("the replaced card is %s", got)
		}
		if ids := r.pendingIDs(); !slices.Equal(ids, []string{ref2.ID}) {
			t.Fatalf("waiting %q", ids)
		}
		if _, err := r.svc.RaiseRequest(info); !errors.Is(err, ErrRequestNotPending) {
			t.Fatalf("the replaced request raised again: %v", err)
		}
		cgAfterWithdraw(t, r, ref.ID)
		// The end of the connection withdraws the second.
		pe.c.Close()
		cgEventually(t, "the withdrawal of the second card", func() bool { return r.showState(ref2.ID) == "withdrawn" })
		if len(r.state().Pending) != 0 {
			t.Fatal("a card waits after its connection ended")
		}
		if _, err := r.svc.RaiseRequest(info2); err == nil {
			t.Fatal("a request of an ended connection raised")
		}
		kinds := map[CardEventKind]int{}
		for _, e := range r.cardEvents() {
			kinds[e.Kind]++
			if e.SHA256 == "" || e.Principal != "desk:owner" || e.CardKind != "window" {
				t.Errorf("event %+v", e)
			}
		}
		if kinds[CardRaised] != 2 || kinds[CardWithdrawn] != 2 {
			t.Fatalf("events %+v", kinds)
		}
	})

	// The seat's lock: the window closes, the desk ends the control
	// connection and its view streams, a new request is refused, and the
	// brake, which only reduces, still grants on a new connection.
	cgCase("SeatLockEndsConns", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, pe := r.connect(cgOwner)
		v1 := r.view(cgOwner, conn, "tools")
		v2 := r.view(cgOwner, conn, "web")
		info, _ := r.raise(cgOwner, conn, "tools")
		if _, err := r.desk.Decide(info.ID, true); err != nil {
			t.Fatal(err)
		}
		if r.desk.State(cgOwner).Window == nil {
			t.Fatal("no window to close")
		}
		if card, code := r.act(ownerwire.ControlActLock, cgOwner, 0); code != "" || card != "" {
			t.Fatalf("lock: %q %s", card, code)
		}
		st := r.desk.State(cgOwner)
		if st.Window != nil || !st.Locked || st.LockedBy != controlcard.LockedBySeat || st.HasConn {
			t.Fatalf("after the lock: %+v", st)
		}
		ended := r.endedConns()
		if len(ended) != 3 || !slices.Contains(ended, conn) {
			t.Fatalf("ended %v", ended)
		}
		for _, p := range []*cgPeer{pe, v1, v2} {
			if !p.waitEnded(5 * time.Second) {
				t.Fatal("a stream stayed open after the lock")
			}
		}
		conn2, _ := r.connect(cgOwner)
		if _, err := r.desk.Request(cgOwner, conn2, deskcontrol.WindowRequest{Targets: []deskcontrol.TargetRef{{Target: "tools", Launch: "L1"}},
			Ops: []deskcontrol.Op{deskcontrol.OpStop}, Nonce: cgNonce}); !errors.Is(err, deskcontrol.ErrLocked) {
			t.Fatalf("a request while locked: %v", err)
		}
		if g, err := r.desk.Brake(cgOwner, conn2, "tools"); err != nil || g.Launch != "L1" {
			t.Fatalf("the brake while locked: %+v %v", g, err)
		}
		if st := r.state(); !st.Desks[0].Locked || st.Desks[0].Window != nil {
			t.Fatalf("state %+v", st.Desks[0])
		}
	})

	// With no seat connected, a brake and a second connection are queued; a
	// seat that connects reads both, and after it says it read them they
	// are gone. A 33rd notice drops the oldest, counted.
	cgCase("NoticesQueuedWhileAway", func(t *testing.T) {
		r := newCGRig(t)
		if r.svc.Reachable() {
			t.Fatal("reachable with no seat")
		}
		conn, _ := r.connect(cgOwner)
		if _, err := r.desk.Brake(cgOwner, conn, "tools"); err != nil {
			t.Fatal(err)
		}
		_, resp := r.serve(cgOwner, `{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`)
		if resp.Error == nil {
			t.Fatal("a second control connection opened")
		}
		r.seatUp()
		res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices})
		if code != "" {
			t.Fatal(code)
		}
		ns := res.Notices.Notices
		if len(ns) != 2 || ns[0].Kind != "brake" || ns[0].Project != "tools" || ns[0].Role != "lead" || ns[0].Principal != "desk:owner" ||
			ns[1].Kind != "second-connection" || ns[1].Project != "" || res.Notices.Dropped != 0 {
			t.Fatalf("notices %+v", res.Notices)
		}
		res, _ = r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices, After: ns[1].Seq})
		if len(res.Notices.Notices) != 0 {
			t.Fatalf("read notices again: %+v", res.Notices)
		}
		for i := range 33 {
			r.svc.QueueNotice(Notice{Kind: "break-glass", Principal: cgOwner, At: cgStart.Add(time.Duration(i) * time.Second)})
		}
		res, _ = r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices, After: ns[1].Seq})
		got := res.Notices
		if len(got.Notices) != 32 || got.Dropped != 1 || got.Notices[0].Seq != ns[1].Seq+2 || got.Notices[0].At != record.FormatTime(cgStart.Add(time.Second)) {
			t.Fatalf("after 33: %d notices, %d dropped, first %+v", len(got.Notices), got.Dropped, got.Notices[0])
		}
		// A notice the seat could not read is dropped.
		r.svc.QueueNotice(Notice{Kind: "Bad Kind", Principal: cgOwner, At: cgStart})
		res, _ = r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices, After: got.Notices[31].Seq})
		if len(res.Notices.Notices) != 0 {
			t.Fatalf("a bad notice was queued: %+v", res.Notices)
		}
	})

	// With no seat, a window card and a start card are refused, and a seat
	// that connects later sees no card and no notice of them.
	cgCase("NothingQueuedForDecisions", func(t *testing.T) {
		r := newCGRig(t)
		conn, _ := r.connect(cgOwner)
		info := r.request(cgOwner, conn, "tools")
		if _, err := r.svc.RaiseRequest(info); !errors.Is(err, ErrSeatUnreachable) {
			t.Fatalf("a window card with no seat: %v", err)
		}
		r.seatUp()
		info, _ = r.raise(cgOwner, conn, "tools")
		if _, err := r.desk.Decide(info.ID, true); err != nil {
			t.Fatal(err)
		}
		epoch := r.desk.State(cgOwner).Window.Epoch
		r.svc.PeerUp(seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, false)
		if _, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), func(bool, controlcard.Decision, time.Time) error { return nil }); !errors.Is(err, ErrSeatUnreachable) {
			t.Fatalf("a start card with no seat: %v", err)
		}
		r.seatUp()
		if st := r.state(); len(st.Pending) != 0 {
			t.Fatalf("waiting %+v", st.Pending)
		}
		res, _ := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices})
		if len(res.Notices.Notices) != 0 {
			t.Fatalf("notices %+v", res.Notices)
		}
		// A peer that left once is counted down once; another connection
		// of the same key keeps the seat reachable.
		seat := seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}
		r.svc.PeerUp(seat, true)
		r.svc.PeerUp(seat, false)
		if !r.svc.Reachable() {
			t.Fatal("unreachable with one connection left")
		}
		r.svc.PeerUp(seat, false)
		if r.svc.Reachable() {
			t.Fatal("reachable with none")
		}
		r.svc.PeerUp(seatgate.Peer{Fingerprint: strings.Repeat("ab", 32)}, true)
		if r.svc.Reachable() {
			t.Fatal("an unpinned peer makes the seat reachable")
		}
	})

	// The credentials come from the real key file, and so does a revoke; the
	// files of the control gate read no key file themselves.
	cgCase("ControlGateUsesSeatkeys", func(t *testing.T) {
		r := newCGRig(t)
		_, fresh := r.pair(cgStart.Add(-time.Hour))
		st := r.state()
		if len(st.Credentials) != 2 || st.Credentials[0].ID != fresh || !st.Credentials[0].New || st.Credentials[1].ID != r.cred || st.Credentials[1].New {
			t.Fatalf("credentials %+v", st.Credentials)
		}
		if err := r.keys.RevokeKeys([]string{fresh}, cgStart); err != nil {
			t.Fatal(err)
		}
		if st := r.state(); len(st.Credentials) != 1 || st.Credentials[0].ID != r.cred {
			t.Fatalf("after the revoke %+v", st.Credentials)
		}
		files := cgControlFiles(t)
		if !slices.Contains(cgImports(t, files), "ataniq/internal/approval/seatkeys") {
			t.Fatal("the control gate does not import seatkeys")
		}
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"os.Open", "os.ReadFile", "seatkeys.OpenKeys", "unix.Open", "\"os\""} {
				if bytes.Contains(src, []byte(bad)) {
					t.Errorf("%s holds %s", f, bad)
				}
			}
		}
	})

	// The direct non-test imports of the control gate's files, and their
	// closure, hold none of the owner channel's service, journal or host
	// adapter, nor the canary's or the interview's packages.
	cgCase("ControlGateNoOwnerImport", func(t *testing.T) {
		forbidden := []string{"internal/approval/ownerchannel", "internal/approval/ownerjournal", "internal/approval/hostadapter",
			"internal/leadcanary", "internal/leadcontrol", "internal/leadchat", "internal/leadholder/canaryroot", "internal/genesis/thread"}
		root := filepath.Join("..", "..")
		via := map[string]string{}
		for _, p := range cgImports(t, cgControlFiles(t)) {
			if !strings.HasPrefix(p, modulePath+"/") {
				continue
			}
			via[p] = "controlgate"
			for q, from := range closure(t, root, filepath.Join(root, strings.TrimPrefix(p, modulePath+"/"))) {
				if _, ok := via[q]; !ok {
					via[q] = from
				}
			}
		}
		if len(via) < 5 {
			t.Fatalf("closure %v", via)
		}
		for p, from := range via {
			rel := strings.TrimPrefix(p, modulePath+"/")
			for _, f := range forbidden {
				if rel == f || strings.HasPrefix(rel, f+"/") {
					t.Errorf("the control gate reaches %s through %s", p, from)
				}
			}
		}
	})

	// The handler over the service serves exactly the pairing, the login and
	// seat.control; every other operation is unknown-op and reaches no port.
	cgCase("GateOperationsExact", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		served := []string{ownerwire.OpSeatPair, ownerwire.OpSeatLoginChallenge, ownerwire.OpSeatLogin, ownerwire.OpSeatControl}
		if got := r.h.Caps(); !slices.Equal(got, []string{"pair", "login", "control"}) {
			t.Fatalf("caps %q", got)
		}
		ops := slices.Concat(ownerwire.Operations(), ownerwire.GateOperations(), []string{ownerwire.OpSeatControl})
		for _, op := range ops {
			r.h = mustHandler(t, r.svc)
			before := r.auth.Store().Len(seatauth.KindLogin) + r.auth.Store().Len(seatauth.KindDecision)
			_, err := r.h.Handle(context.Background(), seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, op, json.RawMessage(`{}`))
			var ce seatgate.CodedError
			code := ""
			if errors.As(err, &ce) {
				code = ce.Code()
			}
			after := r.auth.Store().Len(seatauth.KindLogin) + r.auth.Store().Len(seatauth.KindDecision)
			if slices.Contains(served, op) {
				if code == gatehost.CodeUnknownOp {
					t.Errorf("%s is not served", op)
				}
				continue
			}
			if code != gatehost.CodeUnknownOp || after != before {
				t.Errorf("%s: %v, store %d to %d", op, err, before, after)
			}
		}
		if len(r.cardEvents()) != 0 {
			t.Fatal("a card event")
		}
	})

	// No file of the control gate names a build tag.
	cgCase("ControlGateFileUntagged", func(t *testing.T) {
		files, err := filepath.Glob("controlgate*")
		if err != nil || len(files) < 2 {
			t.Fatalf("files %q %v", files, err)
		}
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(src), "\n") {
				if strings.HasPrefix(line, "package ") {
					break
				}
				if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
					t.Errorf("%s has a build line %q", f, line)
				}
			}
		}
	})

	// The seat's close names the window's epoch: the right one closes, a
	// wrong one is window-changed and closes nothing.
	cgCase("SeatCloseNamesEpoch", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		info, _ := r.raise(cgOwner, conn, "tools")
		if _, err := r.desk.Decide(info.ID, true); err != nil {
			t.Fatal(err)
		}
		epoch := int(r.desk.State(cgOwner).Window.Epoch)
		if _, code := r.act(ownerwire.ControlActClose, cgOwner, epoch+1); code != ownerwire.CodeWindowChanged {
			t.Fatalf("a wrong epoch: %s", code)
		}
		if r.desk.State(cgOwner).Window == nil {
			t.Fatal("a wrong epoch closed the window")
		}
		if _, code := r.act(ownerwire.ControlActClose, cgOther, epoch); code != ownerwire.CodeWindowChanged {
			t.Fatalf("a desk with no window: %s", code)
		}
		if _, code := r.act(ownerwire.ControlActClose, cgOwner, epoch); code != "" {
			t.Fatalf("the right epoch: %s", code)
		}
		if st := r.desk.State(cgOwner); st.Window != nil || st.LastClosed == nil || st.LastClosed.Reason != deskcontrol.CloseSeat {
			t.Fatalf("after the close %+v", st)
		}
		if _, code := r.act(ownerwire.ControlActClose, clientapi.Principal{Issuer: "desk", ClientID: "desk:nobody"}, 1); code != ownerwire.CodeUnknownDesk {
			t.Fatalf("an unknown desk: %s", code)
		}
	})

	// Brake off from the seat: the desk's brake refuses, and the state says
	// so.
	cgCase("BrakeOffFromSeat", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		if _, err := r.desk.Brake(cgOwner, conn, "tools"); !errors.Is(err, deskcontrol.ErrBrakeOff) {
			t.Fatalf("the brake after brake off: %v", err)
		}
		if st := r.state(); !st.Desks[0].BrakeOff || st.Desks[0].Locked || st.Desks[1].BrakeOff {
			t.Fatalf("state %+v", st.Desks)
		}
		// Twice is no harm.
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
	})

	// One start card waits per home.
	cgCase("StartCardOneOutstanding", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools", "web")
		decide := func(bool, controlcard.Decision, time.Time) error { return nil }
		ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), decide)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), decide); !errors.Is(err, ErrStartCardOutstanding) {
			t.Fatalf("a second start card: %v", err)
		}
		connO, epochO := r.openWindow(cgOther, "tools")
		if _, err := r.svc.RaiseStart(cgOther, connO, epochO, cgNonce, cgStartBlock(), decide); !errors.Is(err, ErrStartCardOutstanding) {
			t.Fatalf("a start card of another desk: %v", err)
		}
		if _, err := r.svc.RaiseStart(cgOwner, conn, epoch+1, cgNonce, cgStartBlock(), decide); !errors.Is(err, ErrNoStartWindow) {
			t.Fatalf("a start at another epoch: %v", err)
		}
		shown, _ := r.show(ref.ID)
		card, _ := controlcard.Decode(shown.Card)
		if card.Kind != "start" || card.Start.WindowEpoch != int(epoch) || card.Code == "" || card.Code == ref.ID || !ref.ExpiresAt.Equal(cgStart.Add(5*time.Minute)) {
			t.Fatalf("card %+v ref %+v", card, ref)
		}
	})

	// A start card and a renew card of the epoch are withdrawn when the
	// window closes.
	cgCase("WithdrawnOnWindowClose", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		r.counts.mu.Lock()
		r.counts.queued["tools"] = 2
		r.counts.mu.Unlock()
		conn, epoch := r.openWindow(cgOwner, "tools", "web")
		start, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), func(bool, controlcard.Decision, time.Time) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		info, err := r.desk.RenewRequest(cgOwner, conn, deskcontrol.RenewRequest{Targets: []deskcontrol.TargetRef{{Target: "tools", Launch: "L1"}}, Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		renew, err := r.svc.RaiseRequest(info)
		if err != nil {
			t.Fatal(err)
		}
		shown, _ := r.show(renew.ID)
		card, _ := controlcard.Decode(shown.Card)
		if card.Kind != "renew" || card.Renew.Epoch != int(epoch) || len(card.Renew.Queued) != 1 || card.Renew.Queued[0].Count != 2 {
			t.Fatalf("renew card %+v", card.Renew)
		}
		if ids := r.pendingIDs(); len(ids) != 2 {
			t.Fatalf("waiting %q", ids)
		}
		if _, code := r.act(ownerwire.ControlActClose, cgOwner, int(epoch)); code != "" {
			t.Fatal(code)
		}
		for _, id := range []string{start.ID, renew.ID} {
			if got := r.showState(id); got != "withdrawn" {
				t.Errorf("%s is %s", id, got)
			}
		}
		if ids := r.pendingIDs(); len(ids) != 0 {
			t.Fatalf("waiting %q", ids)
		}
	})

	// Every state the service answers is within the seat's caps, and the
	// 17th card is refused.
	cgCase("StateWithinSeatCaps", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		for i := range 20 {
			r.pair(cgStart.Add(-time.Duration(i+1) * time.Minute))
		}
		st := r.state()
		if len(st.Credentials) != 16 || len(st.Desks) != 2 {
			t.Fatalf("credentials %d desks %d", len(st.Credentials), len(st.Desks))
		}
		for i := 1; i < len(st.Credentials); i++ {
			if st.Credentials[i-1].Paired < st.Credentials[i].Paired {
				t.Fatal("the credentials are not the most recent first")
			}
		}
		if slices.ContainsFunc(st.Credentials, func(c ownerwire.ControlCredential) bool { return c.ID == r.cred }) {
			t.Fatal("the oldest credential is listed past the cap")
		}
		// Unlock cards of 16 locks fill the waiting cards; the 17th is
		// refused, and the state still encodes.
		var desks []ControlDeskName
		for i := range 8 {
			desks = append(desks, ControlDeskName{Principal: clientapi.Principal{Issuer: "desk", ClientID: "desk:d" + strconv.Itoa(i)}, Account: "acct" + strconv.Itoa(i)})
		}
		cfg := r.svc.cfg
		cfg.Desks = desks
		svc, err := NewControlCards(cfg)
		if err != nil {
			t.Fatal(err)
		}
		r.svc = svc
		r.h = mustHandler(t, svc)
		// The lock first: it withdraws the desk's waiting cards.
		p := desks[0].Principal
		r.desk.LockFromSeat(p)
		svc.Observe(deskcontrol.Event{Kind: deskcontrol.EventLocked, Principal: p, Actor: "seat", Reason: "lock", At: cgStart})
		for i := range 16 {
			svc.mu.Lock()
			svc.cards["cc-"+strconv.Itoa(1000+i)] = &heldCard{card: controlcard.Card{ID: "cc-" + strconv.Itoa(1000+i), Kind: "window", Code: "K7Q-4MZ"},
				principal: desks[i%8].Principal, state: cgPending, asked: cgStart, expires: cgStart.Add(time.Hour), order: uint64(i)}
			svc.mu.Unlock()
		}
		if _, code := r.act(ownerwire.ControlActUnlock, p, 0); code != "failed" {
			t.Fatalf("a 17th card: %s", code)
		}
		st = r.state()
		if len(st.Desks) != 8 || len(st.Pending) != 16 {
			t.Fatalf("desks %d pending %d", len(st.Desks), len(st.Pending))
		}
		// Nine desks are refused when the service is made.
		cfg.Desks = append(desks, ControlDeskName{Principal: clientapi.Principal{Issuer: "desk", ClientID: "desk:d9"}, Account: "acct9"})
		if _, err := NewControlCards(cfg); err == nil {
			t.Fatal("nine desks were taken")
		}
		cfg.Desks = []ControlDeskName{{Principal: clientapi.Principal{Issuer: "desk", ClientID: "Desk Owner"}, Account: "a"}}
		if _, err := NewControlCards(cfg); err == nil {
			t.Fatal("a principal the seat cannot show was taken")
		}
	})
}

// cgAfterWithdraw, when set by another test file, checks more of a withdrawn
// card.
var cgAfterWithdraw = func(*testing.T, *cgRig, string) {}

func mustHandler(t *testing.T, svc *ControlCards) *gatehost.Handler {
	t.Helper()
	h, err := svc.Handler()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// openWindow connects p and opens a window over the targets, decided at the
// desk.
func (r *cgRig) openWindow(p deskcontrol.Principal, targets ...deskcontrol.Target) (deskcontrol.ConnID, uint64) {
	r.t.Helper()
	conn, _ := r.connect(p)
	info := r.request(p, conn, targets...)
	if _, err := r.desk.Decide(info.ID, true); err != nil {
		r.t.Fatal(err)
	}
	return conn, r.desk.State(p).Window.Epoch
}

// cgStartBlock is a start block whose values a card takes.
func cgStartBlock() controlcard.Start {
	return controlcard.Start{
		Key:           controlcard.Key{Home: strings.Repeat("0f", 32), Project: "tools", Role: "lead"},
		Head:          controlcard.Head{BindingID: "bd-tools", Generation: "4"},
		Role:          "lead",
		ProfileDigest: strings.Repeat("d1", 32),
		Definition:    controlcard.Definition{Revision: "7", SHA256: strings.Repeat("5d", 32)},
		Provider: controlcard.Provider{Name: "example", Build: "pinned build 1", PermissionMode: "default", Class: "ask",
			RemoteControlOff: true, WorkspaceHooksOff: true, HookSettingsReadOnly: true},
		Sandbox:   controlcard.Sandbox{Profile: "lead-default", Revision: "4", Egress: "provider-only", EgressRevision: "2"},
		Workspace: "tools/workspace",
		Budget:    "provider budget, 40 percent left",
	}
}

// cgListener is an in-memory listener for a gate server: dial makes a pipe,
// hands one end to Accept and returns the other. No socket is opened.
type cgListener struct {
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
}

func newCGListener() *cgListener {
	return &cgListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *cgListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *cgListener) Close() error {
	l.once.Do(func() { close(l.done) })
	return nil
}

func (l *cgListener) Addr() net.Addr { return cgAddr{} }

func (l *cgListener) dial(ctx context.Context, _ string) (net.Conn, error) {
	srv, cli := net.Pipe()
	select {
	case l.conns <- srv:
		return cli, nil
	case <-l.done:
	case <-ctx.Done():
	}
	srv.Close()
	cli.Close()
	return nil, net.ErrClosed
}

type cgAddr struct{}

func (cgAddr) Network() string { return "pipe" }
func (cgAddr) String() string  { return "pipe" }

func TestSeatActNeedsLiveCredential(t *testing.T) {
	r := newCGRig(t)
	_, revoked := r.pair(cgStart)
	if err := r.keys.RevokeKeys([]string{revoked}, cgStart); err != nil {
		t.Fatal(err)
	}
	for credential, want := range map[string]string{"": "bad-params", revoked: "key-revoked", "aabbccdd11223344": "key-unknown"} {
		params := map[string]string{"verb": "act", "principal": cgOwner.ClientID, "act": "lock"}
		if credential != "" {
			params["credential"] = credential
		}
		b, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		_, code := r.callRaw("act", b)
		if code != want || r.desk.State(cgOwner).Locked || len(r.acts) != 0 {
			t.Fatalf("credential %q: %s, want %s", credential, code, want)
		}
	}
	if _, code := r.act("lock", cgOwner, 0); code != "" || !r.desk.State(cgOwner).Locked || len(r.acts) != 1 || r.acts[0].SeatKeyID != r.cred {
		t.Fatalf("owner act: %s, journal %+v", code, r.acts)
	}
}

// login logs in at the gate with the rig's phone, as the pinned seat.
func (r *cgRig) login() ownerwire.SeatLoginResult {
	r.t.Helper()
	peer := seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}
	out, err := r.h.Handle(context.Background(), peer, ownerwire.OpSeatLoginChallenge, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	ch, err := ownerwire.DecodeSeatLoginChallengeResult(out)
	if err != nil {
		r.t.Fatal(err)
	}
	params, err := ownerwire.EncodeSeatLoginParams(ownerwire.SeatLoginParams{ChallengeID: ch.ChallengeID, Assertion: cgSign(r.t, r.phone, ch.Challenge)})
	if err != nil {
		r.t.Fatal(err)
	}
	if out, err = r.h.Handle(context.Background(), peer, ownerwire.OpSeatLogin, params); err != nil {
		r.t.Fatalf("login: %v", err)
	}
	res, err := ownerwire.DecodeSeatLoginResult(out)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

// A login and a control decision whose passkey reports a sign counter that did
// not grow each write one line to the daemon's log, and each is answered as one
// whose counter grew, which writes none.
func TestManagedGateWritesTheCounterNotice(t *testing.T) {
	r := newCGRig(t)
	r.seatUp()
	seatLines := func() []string {
		return slices.DeleteFunc(r.logLines(), func(line string) bool { return !strings.HasPrefix(line, "seat: ") })
	}
	use := func(p deskcontrol.Principal, target deskcontrol.Target, lines int) {
		t.Helper()
		before := len(seatLines())
		if got := r.login(); got.Credential != r.cred {
			t.Fatalf("the login answers credential %s, want %s", got.Credential, r.cred)
		}
		if got := len(seatLines()) - before; got != lines {
			t.Fatalf("the login wrote %d lines, want %d: %q", got, lines, seatLines())
		}
		conn, _ := r.connect(p)
		_, ref := r.raise(p, conn, target)
		before = len(seatLines())
		out, code := r.decideCard(ref.ID, "approve")
		if code != "" || out.State != "approved" || out.Line != "window opened for 1 lead" {
			t.Fatalf("the decision: %+v, %s", out, code)
		}
		if got := len(seatLines()) - before; got != lines {
			t.Fatalf("the decision wrote %d lines, want %d: %q", got, lines, seatLines())
		}
	}
	r.phone.CounterStep = 1
	use(cgOwner, "tools", 0)
	r.phone.CounterStep = 0
	use(cgOther, "web", 1)
	for _, line := range seatLines() {
		if !strings.Contains(line, "may have been copied") || !strings.Contains(line, r.cred) {
			t.Errorf("the line %q does not tell of a copy of %s", line, r.cred)
		}
	}
}
