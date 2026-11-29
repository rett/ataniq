package clientapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	attachTarget = "lead-a"
	attachLaunch = "launch-7-a3f09c"
)

type attachClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *attachClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *attachClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// attachBackendStub is the caller's side: the verified channel of each
// principal and the current launch of each target.
type attachBackendStub struct {
	mu          sync.Mutex
	channels    map[Principal]AttachChannel
	launches    map[string]string
	authorizeN  int
	connsSeen   []ConnID
	channelFail bool
	// onAuthorize, when set, runs at the start of every Authorize call, with
	// no lock held: a test changes the world while a call is in flight.
	onAuthorize func()
}

func (b *attachBackendStub) Channel(ctx context.Context, p Principal) (AttachChannel, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if id, ok := ConnFromContext(ctx); ok {
		b.connsSeen = append(b.connsSeen, id)
	}
	ch, ok := b.channels[p]
	if !ok || b.channelFail {
		return AttachChannel{}, errors.New("private reason")
	}
	return ch, nil
}

func (b *attachBackendStub) Authorize(_ context.Context, _ AttachChannel, target, launch, mode string) error {
	b.mu.Lock()
	hook := b.onAuthorize
	b.mu.Unlock()
	if hook != nil {
		hook()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.authorizeN++
	if b.launches[target] != launch || mode != ModeViewer {
		return errors.New("private reason")
	}
	return nil
}

func (b *attachBackendStub) set(p Principal, f func(*AttachChannel)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := b.channels[p]
	f(&ch)
	b.channels[p] = ch
}

func (b *attachBackendStub) hook(f func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.onAuthorize = f
}

func (b *attachBackendStub) authorizations() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.authorizeN
}

var (
	attachOwner1 = Principal{Issuer: "home", ClientID: "owner-laptop"}
	attachOwner2 = Principal{Issuer: "home", ClientID: "owner-phone"}
	attachReader = Principal{Issuer: "home", ClientID: "reader"}
)

type attachFixture struct {
	t       *testing.T
	clock   *attachClock
	backend *attachBackendStub
	attach  *Attach
	server  *ManagedServer
	base    *n4Handler
	start   time.Time

	mu       sync.Mutex
	redeemed []Ticket
	redeem   func(Ticket) error
	who      sync.Map // net.Conn to Principal
	closed   chan ConnID
}

func newAttachFixture(t *testing.T) *attachFixture {
	t.Helper()
	start := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	f := &attachFixture{t: t, clock: &attachClock{t: start}, start: start, closed: make(chan ConnID, 16)}
	f.backend = &attachBackendStub{
		channels: map[Principal]AttachChannel{
			attachOwner1: {Device: "laptop", Session: "s1", EnrollmentRev: 4, PolicyRev: 9, Owner: true},
			attachOwner2: {Device: "phone", Session: "s2", EnrollmentRev: 2, PolicyRev: 9, Owner: true},
			attachReader: {Device: "tablet", Session: "s3", EnrollmentRev: 1, PolicyRev: 9},
		},
		launches: map[string]string{attachTarget: attachLaunch},
	}
	var err error
	f.attach, err = NewAttach(AttachOptions{
		Backend: f.backend, Now: f.clock.now,
		Redeem: func(_ context.Context, tk Ticket) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.redeem != nil {
				if err := f.redeem(tk); err != nil {
					return err
				}
			}
			f.redeemed = append(f.redeemed, tk)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	ops := []string{OpAttachIssue, OpAttachOpen}
	base := &n4Handler{}
	for _, p := range []Principal{attachOwner1, attachOwner2, attachReader} {
		base.setOps(p, attachTarget, ops...)
		base.setOps(p, "lead-b", ops...)
	}
	f.base = base
	f.server = NewManagedServer(f.attach.Wrap(base), ManagedOptions{
		ResolvePrincipal: func(_ context.Context, c net.Conn) (Principal, error) {
			p, ok := f.who.Load(c)
			if !ok {
				return Principal{}, errors.New("unknown connection")
			}
			return p.(Principal), nil
		},
		OnClose: func(_ Principal, id ConnID, _ string, _ CloseReason) {
			f.attach.ConnClosed(id)
			f.closed <- id
		},
	})
	return f
}

// dial opens one desk stream as p and returns its client.
func (f *attachFixture) dial(p Principal) *ManagedClient {
	f.t.Helper()
	serverEnd, clientEnd := net.Pipe()
	f.who.Store(serverEnd, p)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.server.ServeConn(context.Background(), serverEnd)
	}()
	mc := NewManagedClient(clientEnd)
	f.t.Cleanup(func() { mc.Close(); <-done })
	return mc
}

func (f *attachFixture) issue(mc *ManagedClient) (AttachIssueResult, error) {
	return mc.AttachIssue(context.Background(), attachTarget, attachLaunch, ModeViewer)
}

func (f *attachFixture) open(mc *ManagedClient, r AttachIssueResult) (AttachOpenResult, error) {
	return mc.AttachOpen(context.Background(), attachTarget, r, attachLaunch, ModeViewer)
}

func (f *attachFixture) redeemedTickets() []Ticket {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Ticket(nil), f.redeemed...)
}

func wantCode(t *testing.T, err error, code ErrorCode) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func mustIssue(t *testing.T, f *attachFixture, mc *ManagedClient) AttachIssueResult {
	t.Helper()
	r, err := f.issue(mc)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	return r
}

// attachCases are the subtests of TestCF01 for the ticket operations.
var attachServiceCases = []struct {
	name string
	run  func(*testing.T)
}{
	{"TicketBindsDeskConnHash", testTicketBindsDeskConnHash},
	{"TicketRecordBindsFields", testTicketRecordBindsFields},
	{"IssueResultShape", testIssueResultShape},
	{"InvalidParamsReachNoBackend", testInvalidParamsReachNoBackend},
	{"WriterModeRefused", testWriterModeRefused},
	{"UnredeemedExpiresAt30s", testUnredeemedExpiresAt30s},
	{"FirstOwnerDeviceReservesSlot", testFirstOwnerDeviceReservesSlot},
	{"LowerScopeCannotReserveOrOpen", testLowerScopeCannotReserveOrOpen},
	{"SpentHeldUntilDrain", testSpentHeldUntilDrain},
	{"ConnCloseReleasesUnredeemed", testConnCloseReleasesUnredeemed},
	{"SpentSurvivesConnClose", testSpentSurvivesConnClose},
	{"SameConnReissueReplaces", testSameConnReissueReplaces},
	{"OneWinner", testOneWinner},
	{"ChangedChannelRefusedAtOpen", testChangedChannelRefusedAtOpen},
	{"MismatchSpendsNothing", testMismatchSpendsNothing},
	{"RevokeDropsPending", testRevokeDropsPending},
	{"HolderRefusalReleases", testHolderRefusalReleases},
	{"BadCallsAndOptions", testBadCallsAndOptions},
	{"TicketTargetAndLaunchChecked", testTicketTargetAndLaunchChecked},
	{"EpochRevokeInFlight", testEpochRevokeInFlight},
	{"PrincipalCheckedUnderForgedContext", testPrincipalCheckedUnderForgedContext},
	{"ReplyReportedAfterSpend", testReplyReportedAfterSpend},
}

func testTicketBindsDeskConnHash(t *testing.T) {
	f := newAttachFixture(t)
	a, b := f.dial(attachOwner1), f.dial(attachOwner1)
	issued := mustIssue(t, f, a)

	// The copied token on a second connection of the same principal and
	// device opens nothing.
	_, err := f.open(b, issued)
	wantCode(t, err, CodeForbidden)
	if n := len(f.redeemedTickets()); n != 0 {
		t.Fatalf("copied ticket reached the holder side: %d redemptions", n)
	}
	// And it did not spend the original.
	if _, err := f.open(a, issued); err != nil {
		t.Fatalf("original open after a copied attempt: %v", err)
	}
	got := f.redeemedTickets()
	if len(got) != 1 {
		t.Fatalf("redemptions = %d", len(got))
	}
	f.backend.mu.Lock()
	idA := f.backend.connsSeen[0]
	f.backend.mu.Unlock()
	if got[0].Conn != idA.Hash() || got[0].Conn == (ConnHash{}) {
		t.Fatalf("ticket conn = %s, want the hash of the issuing connection %s", got[0].Conn, idA.Hash())
	}
	if strings.Contains(string(got[0].Conn[:]), string(idA[:])) {
		t.Fatal("the ticket carries the connection ID itself")
	}
	other := got[0]
	other.Conn = ConnID{1}.Hash()
	if other.Digest() == got[0].Digest() {
		t.Fatal("the digest ignores the connection hash")
	}
	// The hash is a domain-separated one: not a bare SHA-256 of the ID.
	if bare := sha256.Sum256(idA[:]); ConnHash(bare) == idA.Hash() {
		t.Fatal("the connection hash is not domain separated")
	}
}

func testTicketRecordBindsFields(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	if _, err := f.open(mc, issued); err != nil {
		t.Fatal(err)
	}
	tk := f.redeemedTickets()[0]
	want := Ticket{
		Redemption: issued.Redemption, Principal: attachOwner1, Device: "laptop", Session: "s1",
		EnrollmentRev: 4, PolicyRev: 9, Target: attachTarget, Launch: attachLaunch, Mode: ModeViewer,
		Conn: tk.Conn, ExpiresAt: f.start.Add(30 * time.Second), TokenHash: sha256.Sum256([]byte(issued.Token)),
	}
	if tk != want {
		t.Fatalf("ticket = %+v\nwant     %+v", tk, want)
	}
	if !issued.ExpiresAt.Equal(want.ExpiresAt) {
		t.Fatalf("expires_at = %s", issued.ExpiresAt)
	}
}

func testIssueResultShape(t *testing.T) {
	f := newAttachFixture(t)
	ask := pipeRequests(t, func(c net.Conn) { f.who.Store(c, attachOwner1); f.server.ServeConn(context.Background(), c) })
	r := ask(`{"protocol":"ataniq.client/2","request_id":"r","op":"attach.issue","target":"lead-a","params":{"v":1,"launch":"` + attachLaunch + `","mode":"viewer"}}`)
	if !r.OK {
		t.Fatalf("issue = %+v", r)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(r.Result, &fields); err != nil || len(fields) != 4 {
		t.Fatalf("result = %s", r.Result)
	}
	for _, k := range []string{"v", "redemption", "token", "expires_at"} {
		if _, ok := fields[k]; !ok {
			t.Fatalf("result lacks %s: %s", k, r.Result)
		}
	}
	if strings.Contains(string(r.Result), "launch") || strings.Contains(string(r.Result), "conn") {
		t.Fatalf("result carries ticket binding: %s", r.Result)
	}
}

func testInvalidParamsReachNoBackend(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	ctx := context.Background()
	for _, params := range []any{
		map[string]any{"v": 1, "launch": attachLaunch},
		map[string]any{"v": 1, "launch": attachLaunch, "mode": "viewer", "extra": true},
		map[string]any{"v": 2, "launch": attachLaunch, "mode": "viewer"},
	} {
		err := mc.Call(ctx, attachTarget, OpAttachIssue, params, nil)
		wantCode(t, err, CodeInvalidRequest)
	}
	err := mc.Call(ctx, attachTarget, OpAttachOpen, map[string]any{"v": 1, "redemption": "x", "token": "y", "launch": attachLaunch, "mode": "viewer"}, nil)
	wantCode(t, err, CodeInvalidRequest)
	if n := f.backend.authorizations(); n != 0 {
		t.Fatalf("a refused decode reached the backend: %d authorizations", n)
	}
	// The connection survives an invalid request.
	mustIssue(t, f, mc)
}

func testWriterModeRefused(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	_, err := mc.AttachIssue(context.Background(), attachTarget, attachLaunch, ModeWriter)
	wantCode(t, err, CodeForbidden)
	if n := f.backend.authorizations(); n != 0 {
		t.Fatalf("a writer request reached the backend: %d", n)
	}
	// It took no slot: another device reserves at once.
	mustIssue(t, f, f.dial(attachOwner2))
}

func testUnredeemedExpiresAt30s(t *testing.T) {
	t.Run("slot released", func(t *testing.T) {
		f := newAttachFixture(t)
		mustIssue(t, f, f.dial(attachOwner1))
		f.clock.advance(30*time.Second - time.Nanosecond)
		_, err := f.issue(f.dial(attachOwner2))
		wantCode(t, err, CodeAttachBusy)
		f.clock.advance(time.Nanosecond)
		mustIssue(t, f, f.dial(attachOwner2))
	})
	t.Run("open before and at expiry", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		f.clock.advance(30*time.Second - time.Nanosecond)
		if _, err := f.open(mc, issued); err != nil {
			t.Fatalf("open one tick before expiry: %v", err)
		}
		f2 := newAttachFixture(t)
		mc2 := f2.dial(attachOwner1)
		issued2 := mustIssue(t, f2, mc2)
		f2.clock.advance(30 * time.Second)
		_, err := f2.open(mc2, issued2)
		wantCode(t, err, CodeForbidden)
		if n := len(f2.redeemedTickets()); n != 0 {
			t.Fatalf("an expired ticket reached the holder side: %d", n)
		}
	})
	t.Run("redemption started is not expired", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		if _, err := f.open(mc, issued); err != nil {
			t.Fatal(err)
		}
		f.clock.advance(time.Hour)
		_, err := f.issue(f.dial(attachOwner2))
		wantCode(t, err, CodeAttachBusy)
	})
}

func testFirstOwnerDeviceReservesSlot(t *testing.T) {
	f := newAttachFixture(t)
	first := f.dial(attachOwner1)
	mustIssue(t, f, first)
	// Another owner device, and the same device on another connection, get
	// busy and take nothing.
	_, err := f.issue(f.dial(attachOwner2))
	wantCode(t, err, CodeAttachBusy)
	_, err = f.issue(f.dial(attachOwner1))
	wantCode(t, err, CodeAttachBusy)
	// A different launch has its own slot.
	f.backend.mu.Lock()
	f.backend.launches["lead-b"] = "launch-9"
	f.backend.mu.Unlock()
	if _, err := f.dial(attachOwner2).AttachIssue(context.Background(), "lead-b", "launch-9", ModeViewer); err != nil {
		t.Fatalf("another launch: %v", err)
	}
}

func testLowerScopeCannotReserveOrOpen(t *testing.T) {
	f := newAttachFixture(t)
	reader := f.dial(attachReader)
	_, err := f.issue(reader)
	wantCode(t, err, CodeForbidden) // forbidden, not busy, with or without a holder
	owner := f.dial(attachOwner1)
	issued := mustIssue(t, f, owner)
	_, err = f.issue(reader)
	wantCode(t, err, CodeForbidden)
	_, err = f.open(reader, issued)
	wantCode(t, err, CodeForbidden)
	if _, err := f.open(owner, issued); err != nil {
		t.Fatalf("owner open after the reader's refusals: %v", err)
	}
}

func testSpentHeldUntilDrain(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	if _, err := f.open(mc, issued); err != nil {
		t.Fatal(err)
	}
	_, err := f.open(mc, issued)
	wantCode(t, err, CodeForbidden) // one redemption, one viewer
	other := f.dial(attachOwner2)
	_, err = f.issue(other)
	wantCode(t, err, CodeAttachBusy)
	if !f.attach.Drain(issued.Redemption) {
		t.Fatal("the spent redemption was not held")
	}
	mustIssue(t, f, other)
}

func testConnCloseReleasesUnredeemed(t *testing.T) {
	f := newAttachFixture(t)
	a := f.dial(attachOwner1)
	mustIssue(t, f, a)
	b := f.dial(attachOwner2)
	_, err := f.issue(b)
	wantCode(t, err, CodeAttachBusy)
	a.Close()
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("OnClose did not run")
	}
	mustIssue(t, f, b)

}

func testSpentSurvivesConnClose(t *testing.T) {
	f := newAttachFixture(t)
	a := f.dial(attachOwner1)
	issued := mustIssue(t, f, a)
	if _, err := f.open(a, issued); err != nil {
		t.Fatal(err)
	}
	a.Close()
	select {
	case <-f.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("OnClose did not run")
	}
	_, err := f.issue(f.dial(attachOwner2))
	wantCode(t, err, CodeAttachBusy)
}

func testSameConnReissueReplaces(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	old := mustIssue(t, f, mc)
	fresh := mustIssue(t, f, mc) // a retry after a lost reply
	_, err := f.open(mc, old)
	wantCode(t, err, CodeForbidden)
	if _, err := f.open(mc, fresh); err != nil {
		t.Fatalf("the replacing ticket: %v", err)
	}
}

func testOneWinner(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	f.backend.mu.Lock()
	id := f.backend.connsSeen[0]
	f.backend.mu.Unlock()
	ctx := context.WithValue(context.WithValue(context.Background(), principalKey{}, attachOwner1), connIDKey{}, id)
	raw, _ := json.Marshal(AttachOpenParams{V: 1, Redemption: issued.Redemption, Token: issued.Token, Launch: attachLaunch, Mode: ModeViewer})
	const racers = 24
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, fail := f.attach.Handle(ctx, attachTarget, OpAttachOpen, raw); fail == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 || len(f.redeemedTickets()) != 1 {
		t.Fatalf("winners = %d, redemptions = %d; want one of each", wins, len(f.redeemedTickets()))
	}
}

func testChangedChannelRefusedAtOpen(t *testing.T) {
	for name, mutate := range map[string]func(*AttachChannel){
		"device":     func(c *AttachChannel) { c.Device = "other" },
		"session":    func(c *AttachChannel) { c.Session = "other" },
		"enrollment": func(c *AttachChannel) { c.EnrollmentRev++ },
		"policy":     func(c *AttachChannel) { c.PolicyRev++ },
		"owner":      func(c *AttachChannel) { c.Owner = false },
		"invalid":    func(c *AttachChannel) { c.PolicyRev = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAttachFixture(t)
			mc := f.dial(attachOwner1)
			issued := mustIssue(t, f, mc)
			orig := f.backend.channels[attachOwner1]
			f.backend.set(attachOwner1, mutate)
			_, err := f.open(mc, issued)
			wantCode(t, err, CodeForbidden)
			if len(f.redeemedTickets()) != 0 {
				t.Fatal("a changed channel reached the holder side")
			}
			f.backend.set(attachOwner1, func(c *AttachChannel) { *c = orig })
			if _, err := f.open(mc, issued); err != nil {
				t.Fatalf("the refusal spent the ticket: %v", err)
			}
		})
	}
	t.Run("backend failure", func(t *testing.T) {
		f := newAttachFixture(t)
		f.backend.channelFail = true
		_, err := f.issue(f.dial(attachOwner1))
		wantCode(t, err, CodeForbidden)
	})
}

func testMismatchSpendsNothing(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	ctx := context.Background()
	wrongToken := issued
	wrongToken.Token = strings.Repeat("A", 43)
	unknown := issued
	unknown.Redemption = strings.Repeat("0", 32)
	for name, try := range map[string]func() error{
		"wrong token": func() error {
			_, err := mc.AttachOpen(ctx, attachTarget, wrongToken, attachLaunch, ModeViewer)
			return err
		},
		"unknown ID": func() error {
			_, err := mc.AttachOpen(ctx, attachTarget, unknown, attachLaunch, ModeViewer)
			return err
		},
		"wrong launch": func() error { _, err := mc.AttachOpen(ctx, attachTarget, issued, "launch-8", ModeViewer); return err },
		"wrong mode":   func() error { _, err := mc.AttachOpen(ctx, attachTarget, issued, attachLaunch, ModeWriter); return err },
		"wrong target": func() error { _, err := mc.AttachOpen(ctx, "lead-b", issued, attachLaunch, ModeViewer); return err },
	} {
		err := try()
		if err == nil {
			t.Errorf("%s opened", name)
			continue
		}
		var e *Error
		if !errors.As(err, &e) || (e.Code != CodeForbidden && e.Code != CodeInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.redeemedTickets()) != 0 {
		t.Fatal("a mismatch reached the holder side")
	}
	if _, err := f.open(mc, issued); err != nil {
		t.Fatalf("mismatches spent the ticket: %v", err)
	}
}

func testRevokeDropsPending(t *testing.T) {
	f := newAttachFixture(t)
	a := f.dial(attachOwner1)
	pending := mustIssue(t, f, a)
	released, held := f.attach.Revoke(func(tk Ticket) bool { return tk.Device == "laptop" })
	if released != 1 || len(held) != 0 {
		t.Fatalf("revoke = %d, %v", released, held)
	}
	_, err := f.open(a, pending)
	wantCode(t, err, CodeForbidden)
	// The slot is free again.
	b := f.dial(attachOwner2)
	issued := mustIssue(t, f, b)
	if _, err := f.open(b, issued); err != nil {
		t.Fatal(err)
	}
	// A spent one is reported, not dropped.
	released, held = f.attach.Revoke(func(Ticket) bool { return true })
	if released != 0 || len(held) != 1 || held[0] != issued.Redemption {
		t.Fatalf("revoke of a spent ticket = %d, %v", released, held)
	}
	// A revoke on a non-matching ticket leaves it.
	c := f.dial(attachOwner1)
	f.attach.Drain(issued.Redemption)
	keep := mustIssue(t, f, c)
	if released, _ := f.attach.Revoke(func(Ticket) bool { return false }); released != 0 {
		t.Fatalf("released %d", released)
	}
	if _, err := f.open(c, keep); err != nil {
		t.Fatalf("a non-matching revoke dropped the ticket: %v", err)
	}
}

func testHolderRefusalReleases(t *testing.T) {
	f := newAttachFixture(t)
	f.redeem = func(Ticket) error { return errors.New("holder refused") }
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	_, err := f.open(mc, issued)
	wantCode(t, err, CodeForbidden)
	f.redeem = nil
	// Nothing was started, so nothing is held.
	mustIssue(t, f, f.dial(attachOwner2))
}

func testBadCallsAndOptions(t *testing.T) {
	f := newAttachFixture(t)
	ctx := context.Background()
	if _, fail := f.attach.Handle(ctx, attachTarget, OpAttachIssue, nil); fail == nil || fail.Code != CodeForbidden {
		t.Fatalf("a call without principal and connection = %+v", fail)
	}
	if _, err := NewAttach(AttachOptions{}); err == nil {
		t.Fatal("an issuer without a backend")
	}
	if got := f.attach.Operations(); len(got) != 2 || !validOperationName(got[0]) || !validOperationName(got[1]) {
		t.Fatalf("operations = %v", got)
	}
}

// The next subtests reach the ticket's own checks at open: the backend
// authorizes the call, so only the ticket can refuse it.

func testTicketTargetAndLaunchChecked(t *testing.T) {
	t.Run("launch", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		// The target's current launch is now another one, and a redemption
		// for it is authorized; the ticket is for the first.
		f.backend.mu.Lock()
		f.backend.launches[attachTarget] = "launch-8"
		f.backend.mu.Unlock()
		before := f.backend.authorizations()
		_, err := mc.AttachOpen(context.Background(), attachTarget, issued, "launch-8", ModeViewer)
		wantCode(t, err, CodeForbidden)
		if f.backend.authorizations() == before {
			t.Fatal("the backend did not authorize the call, so the ticket's own check was not reached")
		}
		if n := len(f.redeemedTickets()); n != 0 {
			t.Fatalf("a ticket for another launch reached the holder side: %d", n)
		}
		f.backend.mu.Lock()
		f.backend.launches[attachTarget] = attachLaunch
		f.backend.mu.Unlock()
		if _, err := f.open(mc, issued); err != nil {
			t.Fatalf("the refusal spent the ticket: %v", err)
		}
		if got := f.redeemedTickets(); len(got) != 1 || got[0].Launch != attachLaunch {
			t.Fatalf("redemptions = %v", got)
		}
	})
	t.Run("target", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		// The same launch ID is current on another target, whose
		// capabilities list the operation.
		f.backend.mu.Lock()
		f.backend.launches["lead-b"] = attachLaunch
		f.backend.mu.Unlock()
		before := f.backend.authorizations()
		_, err := mc.AttachOpen(context.Background(), "lead-b", issued, attachLaunch, ModeViewer)
		wantCode(t, err, CodeForbidden)
		if f.backend.authorizations() == before {
			t.Fatal("the backend did not authorize the call, so the ticket's own check was not reached")
		}
		if n := len(f.redeemedTickets()); n != 0 {
			t.Fatalf("a ticket for another target reached the holder side: %d", n)
		}
		if _, err := f.open(mc, issued); err != nil {
			t.Fatalf("the refusal spent the ticket: %v", err)
		}
		if got := f.redeemedTickets(); len(got) != 1 || got[0].Target != attachTarget {
			t.Fatalf("redemptions = %v", got)
		}
	})
}

func testEpochRevokeInFlight(t *testing.T) {
	revokeNothing := func(f *attachFixture) func() {
		// A revoke that matches no ticket still ends every call in flight.
		return func() { f.attach.Revoke(func(Ticket) bool { return false }) }
	}
	t.Run("issue", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		f.backend.hook(revokeNothing(f))
		_, err := f.issue(mc)
		wantCode(t, err, CodeForbidden)
		f.backend.hook(nil)
		// Nothing was reserved: another device takes the slot at once.
		mustIssue(t, f, f.dial(attachOwner2))
	})
	t.Run("open", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		f.backend.hook(revokeNothing(f))
		_, err := f.open(mc, issued)
		wantCode(t, err, CodeForbidden)
		if n := len(f.redeemedTickets()); n != 0 {
			t.Fatalf("a redemption in flight across a revoke reached the holder side: %d", n)
		}
		f.backend.hook(nil)
		if _, err := f.open(mc, issued); err != nil {
			t.Fatalf("the refused redemption spent the ticket: %v", err)
		}
	})
}

func testPrincipalCheckedUnderForgedContext(t *testing.T) {
	f := newAttachFixture(t)
	mc := f.dial(attachOwner1)
	issued := mustIssue(t, f, mc)
	f.backend.mu.Lock()
	id := f.backend.connsSeen[0]
	f.backend.mu.Unlock()
	// Another principal with the very same channel: only the ticket's own
	// principal check can tell it from the owner.
	f.backend.set(attachOwner2, func(c *AttachChannel) { *c = f.backend.channels[attachOwner1] })
	raw, _ := json.Marshal(AttachOpenParams{V: 1, Redemption: issued.Redemption, Token: issued.Token, Launch: attachLaunch, Mode: ModeViewer})
	forged := context.WithValue(context.WithValue(context.Background(), principalKey{}, attachOwner2), connIDKey{}, id)
	before := f.backend.authorizations()
	if _, fail := f.attach.Handle(forged, attachTarget, OpAttachOpen, raw); fail == nil || fail.Code != CodeForbidden {
		t.Fatalf("a forged principal opened: %+v", fail)
	}
	if f.backend.authorizations() == before {
		t.Fatal("the backend did not authorize the call, so the ticket's own check was not reached")
	}
	if n := len(f.redeemedTickets()); n != 0 {
		t.Fatalf("a forged principal reached the holder side: %d", n)
	}
	// A context with only one of the two is refused before any backend call.
	before = f.backend.authorizations()
	for name, ctx := range map[string]context.Context{
		"principal only":  context.WithValue(context.Background(), principalKey{}, attachOwner1),
		"connection only": context.WithValue(context.Background(), connIDKey{}, id),
	} {
		if _, fail := f.attach.Handle(ctx, attachTarget, OpAttachOpen, raw); fail == nil || fail.Code != CodeForbidden {
			t.Fatalf("%s: %+v", name, fail)
		}
	}
	if f.backend.authorizations() != before {
		t.Fatal("an incomplete context reached the backend")
	}
	// The real owner still redeems what the forgery did not spend.
	owner := context.WithValue(context.WithValue(context.Background(), principalKey{}, attachOwner1), connIDKey{}, id)
	if _, fail := f.attach.Handle(owner, attachTarget, OpAttachOpen, raw); fail != nil {
		t.Fatalf("the owner's open after the forgery: %+v", fail)
	}
}

// A call that changed something reports it: the server's recheck after the
// handler must not turn an open that started a redemption into "forbidden",
// and must not leave a token the peer never saw holding the slot.
func testReplyReportedAfterSpend(t *testing.T) {
	t.Run("open survives a capability change", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		// The holder side is told, and in the same call the principal loses
		// attach.open on the target.
		f.redeem = func(Ticket) error {
			f.base.setOps(attachOwner1, attachTarget, OpAttachIssue)
			return nil
		}
		got, err := f.open(mc, issued)
		if err != nil {
			t.Fatalf("a redemption that started was reported as %v", err)
		}
		if got.Redemption != issued.Redemption || got.Launch != attachLaunch || got.Mode != ModeViewer {
			t.Fatalf("acknowledgement = %+v", got)
		}
		if n := len(f.redeemedTickets()); n != 1 {
			t.Fatalf("redemptions = %d", n)
		}
		// The change took effect for the next call.
		_, err = f.open(mc, issued)
		wantCode(t, err, CodeForbidden)
		// And the redemption is held, not released.
		_, err = f.issue(f.dial(attachOwner2))
		wantCode(t, err, CodeAttachBusy)
	})
	t.Run("issue withheld releases its slot", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		f.backend.hook(func() { f.base.setOps(attachOwner1, attachTarget) })
		_, err := f.issue(mc)
		wantCode(t, err, CodeForbidden)
		f.backend.hook(nil)
		// The token was never delivered, so it holds nothing.
		mustIssue(t, f, f.dial(attachOwner2))
	})
	t.Run("open withheld after a principal change stays held", func(t *testing.T) {
		f := newAttachFixture(t)
		mc := f.dial(attachOwner1)
		issued := mustIssue(t, f, mc)
		other := f.dial(attachOwner2)
		f.redeem = func(Ticket) error {
			f.who.Range(func(k, v any) bool {
				if v.(Principal) == attachOwner1 {
					f.who.Store(k, attachReader)
				}
				return true
			})
			return nil
		}
		_, err := f.open(mc, issued)
		wantCode(t, err, CodeForbidden)
		// The lost reply: the holder side was told, so the slot is held until
		// the holder drains it.
		if n := len(f.redeemedTickets()); n != 1 {
			t.Fatalf("redemptions = %d", n)
		}
		_, err = f.issue(other)
		wantCode(t, err, CodeAttachBusy)
		if _, held := f.attach.Revoke(func(tk Ticket) bool { return tk.Redemption == issued.Redemption }); len(held) != 1 {
			t.Fatalf("revoke did not report the held redemption: %v", held)
		}
		if !f.attach.Drain(issued.Redemption) {
			t.Fatal("the redemption was not held")
		}
		mustIssue(t, f, other)
	})
}
