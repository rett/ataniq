package ownerchannel

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/ownerjournal"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/webauthntest"
)

// CF01 slice 7: a card, and the seat credential that decides it, belong to
// the enrolled control principal they came from. These tests hold the rules
// of principal.go: the scratch owner channel keeps its legacy cards and keys
// as they were, a card of another principal is answered exactly as a card
// that is not there, and no count, listing, wait or notice tells one
// principal anything of another's.

// cfWorld is a seat world with two principals, "desk-a" and "desk-b", each
// with a passkey of its own, beside the legacy passkey of the world, and the
// service's notices told by principal.
type cfWorld struct {
	*seatWorld
	phoneA, phoneB *webauthntest.Authenticator
	keyA, keyB     ownerjournal.StoredKey

	nmu    sync.Mutex
	scoped map[string][]string
	// principalOf is the service's PrincipalOf; nil is none, and a service
	// with none refuses a request of a principal.
	principalOf func(project, requestID string) (string, bool)
}

// hostNamesNone is a PrincipalOf of a host that can name no card: the
// default of the world, so that requests of a principal are taken and a card
// with no count is shown to no one.
func hostNamesNone(string, string) (string, bool) { return "", false }

const (
	deskA = "desk-a"
	deskB = "desk-b"
)

func newCFWorld(t *testing.T) *cfWorld {
	t.Helper()
	sw := newSeatWorld(t)
	w := &cfWorld{seatWorld: sw, scoped: map[string][]string{}, principalOf: hostNamesNone}
	w.phoneA, w.keyA = w.pairFor(deskA)
	w.phoneB, w.keyB = w.pairFor(deskB)
	w.stop()
	w.startCF()
	return w
}

// startCF is the seat world's start with the principal's notices and the
// world's PrincipalOf.
func (w *cfWorld) startCF() {
	w.t.Helper()
	st, err := ownerjournal.Open(w.path)
	if err != nil {
		w.t.Fatal(err)
	}
	cfg := w.config(st)
	cfg.NoticeFor = func(principal, line string) {
		w.nmu.Lock()
		w.scoped[principal] = append(w.scoped[principal], line)
		w.nmu.Unlock()
	}
	cfg.PrincipalOf = w.principalOf
	svc, err := New(context.Background(), cfg)
	if err != nil {
		_ = st.Close()
		w.t.Fatalf("New: %v", err)
	}
	w.svc = svc
	w.svc.wait.clk = stepClock{now: w.clock.Now}
	w.t.Cleanup(func() { _ = svc.Close() })
}

func (w *cfWorld) restartCF() {
	w.t.Helper()
	w.stop()
	w.startCF()
}

// pairFor pairs a phone and puts its credential on the list for a principal,
// as the desk's confirm of a seat of that principal does.
func (w *cfWorld) pairFor(principal string) (*webauthntest.Authenticator, ownerjournal.StoredKey) {
	w.t.Helper()
	a, k := w.pairPhone(nil)
	w.keys.mu.Lock()
	defer w.keys.mu.Unlock()
	for i := range w.keys.keys {
		if w.keys.keys[i].ID == k.ID {
			w.keys.keys[i].Principal = principal
			k.Principal = principal
		}
	}
	return a, k
}

func (w *cfWorld) noticesOf(principal string) []string {
	w.nmu.Lock()
	defer w.nmu.Unlock()
	return append([]string(nil), w.scoped[principal]...)
}

// stepClock is the wait's clock on the clock of the stand-in door: a test
// moves it, and the floor between two looks passes when it does.
type stepClock struct{ now func() time.Time }

func (c stepClock) Now() time.Time { return c.now() }
func (c stepClock) NewTimer(d time.Duration) waitTimer {
	return realWaitTimer{time.NewTimer(d)}
}

// cardFor submits a request collected for a principal and returns the card.
func (w *cfWorld) cardFor(principal, name string) record.Pending {
	w.t.Helper()
	w.resetRef()
	c := w.collected(w.request(name, nil))
	c.Principal = principal
	st, err := w.svc.Submit(context.Background(), c)
	if err != nil {
		w.t.Fatalf("Submit %s: %v", name, err)
	}
	if st.State != RequestPending {
		w.t.Fatalf("the request for %s is %s (%s: %s), want pending", name, st.State, st.Code, st.Detail)
	}
	return w.pending(st.PendingID)
}

// refusedFor submits a request collected for a principal that ends without a
// card: the feature has moved.
func (w *cfWorld) refusedFor(principal, name string) {
	w.t.Helper()
	w.resetRef()
	c := w.collected(w.request(name, func(r *record.Request) { r.FeatureSHA = strings.Repeat("b", 40) }))
	c.Principal = principal
	st, err := w.svc.Submit(context.Background(), c)
	if err != nil {
		w.t.Fatalf("Submit %s: %v", name, err)
	}
	if st.State != RequestRefused {
		w.t.Fatalf("the request for %s is %s, want refused", name, st.State)
	}
}

func seatOf(principal, session string) Source {
	return Source{Surface: SurfaceSeat, Session: session, Principal: principal}
}

// absentID is the id of a card that is not there.
const absentID = "ap-20991231-9999"

// asAbsent is a frame for the card of the frame's id, aimed at a card that is
// not there.
func asAbsent(f ownerwire.DecisionFrame) ownerwire.DecisionFrame {
	f.ID = absentID
	return f
}

// sameAnswer fails the test unless the two errors are one answer: the same
// refusal with the same code and the same detail, or the same plain error.
func sameAnswer(t *testing.T, what string, foreign, absent error) {
	t.Helper()
	if foreign == nil || absent == nil {
		t.Fatalf("%s: foreign %v, absent %v: both must be refused", what, foreign, absent)
	}
	var fe, ae *record.Error
	switch fAs, aAs := errors.As(foreign, &fe), errors.As(absent, &ae); {
	case fAs != aAs:
		t.Fatalf("%s: foreign %v, absent %v: a refusal and a failure", what, foreign, absent)
	case fAs:
		if fe.Code != ae.Code || fe.Detail != ae.Detail {
			t.Fatalf("%s: foreign %s %q, absent %s %q", what, fe.Code, fe.Detail, ae.Code, ae.Detail)
		}
	}
	if foreign.Error() != absent.Error() {
		t.Fatalf("%s: foreign %q, absent %q", what, foreign, absent)
	}
}

func TestCF01(t *testing.T) {
	t.Run("LegacyUnbound", testCF01LegacyUnbound)
	t.Run("ForeignCard", testCF01ForeignCard)
	t.Run("HiddenCounts", testCF01HiddenCounts)
	t.Run("HiddenNotices", testCF01HiddenNotices)
	t.Run("RestartKeepsThePrincipal", testCF01Restart)
	t.Run("UnnamedCard", testCF01UnnamedCard)
	t.Run("PairingBindsThePrincipal", testCF01Pairing)
	t.Run("MalformedPrincipal", testCF01Malformed)
	t.Run("PrincipalNeedsPrincipalOf", testCF01NeedsPrincipalOf)
}

// A service with no PrincipalOf refuses a request of a principal: a card of
// it whose count was lost would be a legacy card, the scratch owner channel's.
// A request of none is taken as before, and nothing of the refused one is
// made: no card and no count.
func testCF01NeedsPrincipalOf(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	w.principalOf = nil
	w.restartCF()

	w.resetRef()
	c := w.collected(w.request("feature-a", nil))
	c.Principal = deskA
	if _, err := w.svc.Submit(ctx, c); !errors.Is(err, ErrNoPrincipalOf) {
		t.Fatalf("Submit of a request of desk-a with no PrincipalOf: %v, want %v", err, ErrNoPrincipalOf)
	}
	if n := len(w.entries(ownerjournal.KindCount)); n != 0 {
		t.Fatalf("the refused request was counted: %d counts", n)
	}
	entries, err := w.door.List(ctx)
	if err != nil || len(entries) != 0 {
		t.Fatalf("the refused request reached the door: %+v %v", entries, err)
	}

	// A request of none is a legacy request and is taken.
	l := w.cardFor("", "feature-l")
	if _, err := w.svc.ShowAs(ctx, "", l.ID); err != nil {
		t.Fatalf("the scratch channel is not shown its card: %v", err)
	}
}

// The scratch owner channel keeps working with cards and keys that are bound
// to none: its reads, its login and its decision run as they always did, its
// journal holds the entries every earlier build wrote, and what it does not
// meet is a managed card.
func testCF01LegacyUnbound(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	p := w.cardFor("", "feature-legacy")

	// The journal's count of a legacy request is the earlier entry: no principal.
	counts := w.entries(ownerjournal.KindCount)
	if len(counts) != 1 || strings.Contains(string(counts[0].Body), "principal") {
		t.Fatalf("the count of a legacy request: %+v", counts)
	}

	// The old methods are the legacy viewer's.
	l, err := w.svc.List(ctx)
	if err != nil || len(l.Pending) != 1 || l.Pending[0].ID != p.ID || l.Count.Requests != 1 {
		t.Fatalf("List: %+v %v", l, err)
	}
	if _, err := w.svc.Show(ctx, p.ID); err != nil {
		t.Fatalf("Show: %v", err)
	}
	if r, err := w.svc.WaitPending(ctx, ""); err != nil || r.Waiting != 1 {
		t.Fatalf("WaitPending: %+v %v", r, err)
	}

	// A managed card is not in the scratch channel's reach, in any read.
	m := w.cardFor(deskA, "feature-managed")
	l, err = w.svc.List(ctx)
	if err != nil || len(l.Pending) != 1 || l.Pending[0].ID != p.ID || l.Count.Requests != 1 {
		t.Fatalf("List after a managed card: %+v %v", l, err)
	}
	if _, err := w.svc.Show(ctx, m.ID); err == nil {
		t.Fatal("the scratch channel opened a managed card")
	}

	// The legacy credential logs in and decides the legacy card, as before,
	// from a source that names no principal.
	ch, err := w.svc.SeatLoginChallenge(ctx, gateSrc, testGate)
	if err != nil || len(ch.Allow) != 1 || string(ch.Allow[0]) != string(w.key.CredentialID) {
		t.Fatalf("the legacy login allows %d credentials: %v", len(ch.Allow), err)
	}
	res, err := w.decide(gateSrc, w.signed(frame(p, true)))
	if err != nil || res.State != record.StateApplied {
		t.Fatalf("the legacy decision: %+v %v", res, err)
	}

	// A legacy credential is no principal's: asked for from a principal's
	// source it is not on the list, and it is not made one by being used.
	w.resetRef()
	q := w.cardFor(deskA, "feature-managed-two")
	_, err = w.svc.SeatChallenge(ctx, seatOf(deskA, gateSrc.Session), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(q, false), Credential: w.key.ID})
	wantErr(t, err, ErrKeyUnknown)
	// And the credential of a principal is not the scratch channel's.
	w.resetRef()
	l2 := w.cardFor("", "feature-legacy-three")
	_, err = w.svc.SeatChallenge(ctx, gateSrc, testGate,
		ownerwire.SeatChallengeParams{Frame: frame(l2, false), Credential: w.keyA.ID})
	wantErr(t, err, ErrKeyUnknown)

	// The desk's console decides legacy cards and no other.
	w.resetRef()
	r := w.cardFor("", "feature-legacy-two")
	if res, err := w.env.decide(r, false); err != nil || res.State != record.StateDenied {
		t.Fatalf("the desk's decision of a legacy card: %+v %v", res, err)
	}
	w.beat()
	_, err = w.svc.Decide(ctx, src, frame(q, false))
	wantCode(t, err, record.CodeDecisionInvalid)
	if w.state(q.ID) != record.StatePending {
		t.Fatalf("the desk decided a managed card: %s", w.state(q.ID))
	}
}

// A card of another principal is the same answer as a card that is not
// there, from every read and every step to a decision, and a guess changes
// nothing: not the journal, not a count, not a notice.
func testCF01ForeignCard(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	a := w.cardFor(deskA, "feature-a")
	b := w.cardFor(deskB, "feature-b")
	l := w.cardFor("", "feature-l")
	var digest string
	if s := a.Binding.Summary; s != nil {
		digest = s.ReviewDigest
	}
	page := ownerwire.PageParams{ID: a.ID, ReviewDigest: digest}
	pageAbsent := page
	pageAbsent.ID = absentID

	snapshot := func() string {
		var out []string
		for _, pr := range []string{"", deskA, deskB} {
			lst, err := w.svc.ListAs(ctx, pr)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%q: %+v", pr, lst))
		}
		out = append(out, fmt.Sprint(w.noticed()), fmt.Sprint(w.noticesOf(deskB)))
		return strings.Join(out, "\n")
	}
	before := snapshot()

	// Every read of desk-b, for a card of desk-a, is the read of an absent card.
	_, ferr := w.svc.ShowAs(ctx, deskB, a.ID)
	_, aerr := w.svc.ShowAs(ctx, deskB, absentID)
	sameAnswer(t, "show", ferr, aerr)
	wantCode(t, ferr, record.CodeApprovalVoid)
	_, ferr = w.svc.PathsAs(ctx, deskB, page)
	_, aerr = w.svc.PathsAs(ctx, deskB, pageAbsent)
	sameAnswer(t, "paths", ferr, aerr)
	_, ferr = w.svc.PatchAs(ctx, deskB, page)
	_, aerr = w.svc.PatchAs(ctx, deskB, pageAbsent)
	sameAnswer(t, "patch", ferr, aerr)
	// The same for the card of the scratch channel, and from the scratch
	// channel for a managed card.
	_, ferr = w.svc.ShowAs(ctx, deskB, l.ID)
	sameAnswer(t, "show of a legacy card", ferr, aerr0(t, w, deskB))
	_, ferr = w.svc.ShowAs(ctx, "", a.ID)
	sameAnswer(t, "show from the scratch channel", ferr, aerr0(t, w, ""))

	// A challenge for a foreign card is refused as one for an absent card, and
	// so is the same call with a key that is not the principal's.
	fa := frame(a, false)
	_, ferr = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: fa, Credential: w.keyB.ID})
	_, aerr = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: asAbsent(fa), Credential: w.keyB.ID})
	sameAnswer(t, "challenge", ferr, aerr)
	wantCode(t, ferr, record.CodeDecisionInvalid)
	_, ferr = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(b, false), Credential: w.keyA.ID})
	_, aerr = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(b, false), Credential: "00000000000000ff"})
	sameAnswer(t, "challenge with a foreign key", ferr, aerr)
	wantErr(t, ferr, ErrKeyUnknown)

	// The desk's decision of a foreign card and of an absent one are one
	// refusal, journaled alike.
	w.beat()
	k0 := w.kinds()
	_, ferr = w.svc.Decide(ctx, src, frame(a, false))
	k1 := w.kinds()
	_, aerr = w.svc.Decide(ctx, src, asAbsent(frame(a, false)))
	k2 := w.kinds()
	sameAnswer(t, "decide", ferr, aerr)
	if !reflect.DeepEqual(k1[len(k0):], k2[len(k1):]) {
		t.Fatalf("the journal took %v for a foreign card and %v for an absent one", k1[len(k0):], k2[len(k1):])
	}
	if w.state(a.ID) != record.StatePending {
		t.Fatalf("the foreign decision reached the card: %s", w.state(a.ID))
	}
	// And a disposal.
	_, ferr = w.svc.Dispose(ctx, seatToDesk(deskB), a.ID, record.StateApplied)
	_, aerr = w.svc.Dispose(ctx, seatToDesk(deskB), absentID, record.StateApplied)
	sameAnswer(t, "dispose", ferr, aerr)

	// A revoked key of another principal is as unknown as one never paired.
	if err := w.keys.RevokeKeys([]string{w.keyA.ID}, start); err != nil {
		t.Fatal(err)
	}
	_, ferr = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(b, false), Credential: w.keyA.ID})
	wantErr(t, ferr, ErrKeyUnknown)
	if err := w.keys.RevokeKeys([]string{w.keyA.ID}, start); err != nil {
		t.Fatal(err)
	}
	w.keys.mu.Lock()
	for i := range w.keys.keys {
		if w.keys.keys[i].ID == w.keyA.ID {
			w.keys.keys[i].Revoked = false
		}
	}
	w.keys.mu.Unlock()

	// The login's list holds the principal's own credentials only.
	lc, err := w.svc.SeatLoginChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate)
	if err != nil || len(lc.Allow) != 1 || string(lc.Allow[0]) != string(w.keyB.CredentialID) {
		t.Fatalf("desk-b's login allows %d credentials: %v", len(lc.Allow), err)
	}
	// A login with a credential of another principal is the login of a
	// stranger: the key is unknown.
	_, err = w.svc.SeatLogin(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, w.phoneA, lc.Challenge)})
	wantErr(t, err, ErrKeyUnknown)

	// A challenge of one principal is not another's, on the same session.
	shared := "cd34cd34cd34cd34"
	ch, err := w.svc.SeatChallenge(ctx, seatOf(deskA, shared), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(a, false), Credential: w.keyA.ID})
	if err != nil {
		t.Fatalf("desk-a's own challenge: %v", err)
	}
	_, err = w.svc.SeatDecide(ctx, seatOf(deskB, shared), testGate, ownerwire.SeatDecideParams{
		ChallengeID: ch.ChallengeID, Frame: frame(a, false), Assertion: sign(t, w.phoneA, ch.Challenge)})
	wantErr(t, err, ErrChallengeStale)

	// Nothing of it changed what anyone is told.
	if after := snapshot(); after != before {
		t.Fatalf("a guess changed what is told:\nbefore %s\nafter  %s", before, after)
	}

	// The card's own principal decides it, with its own key.
	w.resetRef()
	ch, err = w.svc.SeatChallenge(ctx, seatOf(deskA, shared), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(a, false), Credential: w.keyA.ID})
	if err != nil {
		t.Fatal(err)
	}
	res, err := w.svc.SeatDecide(ctx, seatOf(deskA, shared), testGate, ownerwire.SeatDecideParams{
		ChallengeID: ch.ChallengeID, Frame: frame(a, false), Assertion: sign(t, w.phoneA, ch.Challenge)})
	if err != nil || res.State != record.StateDenied {
		t.Fatalf("desk-a's own decision: %+v %v", res, err)
	}
}

// aerr0 is the refusal of a card that is not there, asked by the principal.
func aerr0(t *testing.T, w *cfWorld, principal string) error {
	t.Helper()
	_, err := w.svc.ShowAs(context.Background(), principal, absentID)
	return err
}

// seatToDesk is the owner's console, which names the principal it is a desk of.
func seatToDesk(principal string) Source {
	s := src
	s.Principal = principal
	return s
}

// No number a principal is shown moves with another's cards: not the count
// of requests, not the rows left out, not the version of what waits.
func testCF01HiddenCounts(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	list := func(principal string) ownerwire.Listing {
		t.Helper()
		l, err := w.svc.ListAs(ctx, principal)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	wait := func(principal string) ownerwire.SeatWaitResult {
		t.Helper()
		w.advance(2 * time.Second)
		r, err := w.svc.WaitPendingAs(ctx, principal, "")
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	// The scratch channel has a request, and desk-b has one.
	w.cardFor("", "feature-l")
	w.cardFor(deskB, "feature-b")
	legacy0, deskB0 := list(""), list(deskB)
	waitL0, waitB0 := wait(""), wait(deskB)
	if legacy0.Count.Requests != 1 || deskB0.Count.Requests != 1 || len(legacy0.Pending) != 1 || len(deskB0.Pending) != 1 {
		t.Fatalf("the starting counts: scratch %+v, desk-b %+v", legacy0.Count, deskB0.Count)
	}

	// Desk-a makes two cards and has one request refused.
	a1 := w.cardFor(deskA, "feature-a1")
	w.cardFor(deskA, "feature-a2")
	w.refusedFor(deskA, "feature-a3")
	if got := list(deskA); got.Count.Requests != 3 || len(got.Pending) != 2 || got.NotListed != 0 {
		t.Fatalf("desk-a's listing: %+v pending %d", got.Count, len(got.Pending))
	}
	if got := list(deskB); !reflect.DeepEqual(got, deskB0) {
		t.Fatalf("desk-b's listing moved:\n%+v\nwas\n%+v", got, deskB0)
	}
	if got := list(""); !reflect.DeepEqual(got, legacy0) {
		t.Fatalf("the scratch channel's listing moved:\n%+v\nwas\n%+v", got, legacy0)
	}
	// What waits: the same version and the same count for the others, and
	// desk-a's own set differs.
	if got := wait(deskB); got.Version != waitB0.Version || got.Waiting != waitB0.Waiting || !reflect.DeepEqual(got.Cards, waitB0.Cards) {
		t.Fatalf("desk-b's wait moved: %+v, was %+v", got, waitB0)
	}
	if got := wait(""); got.Version != waitL0.Version || got.Waiting != waitL0.Waiting {
		t.Fatalf("the scratch channel's wait moved: %+v, was %+v", got, waitL0)
	}
	if got := wait(deskA); got.Waiting != 2 || got.Version == waitB0.Version {
		t.Fatalf("desk-a's wait: %+v", got)
	}

	// A decision of desk-a ends its card and is a recent row of desk-a only.
	w.resetRef()
	ch, err := w.svc.SeatChallenge(ctx, seatOf(deskA, "ab12ab12ab12ab12"), testGate,
		ownerwire.SeatChallengeParams{Frame: frame(a1, false), Credential: w.keyA.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SeatDecide(ctx, seatOf(deskA, "ab12ab12ab12ab12"), testGate, ownerwire.SeatDecideParams{
		ChallengeID: ch.ChallengeID, Frame: frame(a1, false), Assertion: sign(t, w.phoneA, ch.Challenge)}); err != nil {
		t.Fatal(err)
	}
	if got := list(deskA); len(got.Recent) != 1 || len(got.Pending) != 1 {
		t.Fatalf("desk-a after its decision: %+v", got)
	}
	if got := list(deskB); !reflect.DeepEqual(got, deskB0) {
		t.Fatalf("desk-b's listing moved after desk-a's decision: %+v", got)
	}
	if got := list(""); !reflect.DeepEqual(got, legacy0) {
		t.Fatalf("the scratch channel's listing moved after desk-a's decision: %+v", got)
	}
	if got := wait(deskB); got.Version != waitB0.Version {
		t.Fatalf("desk-b's wait moved after desk-a's decision: %+v", got)
	}

	// The counts hold across a restart: they are the journal's.
	want := map[string]ownerwire.Listing{"": list(""), deskA: list(deskA), deskB: list(deskB)}
	w.restartCF()
	for pr, was := range want {
		got := list(pr)
		if got.Count != was.Count || len(got.Pending) != len(was.Pending) || len(got.Recent) != len(was.Recent) {
			t.Fatalf("%q after a restart: %+v, was %+v", pr, got, was)
		}
	}
}

// A line about a card, a request or a credential reaches the notices of its
// own principal, and a guess at another's makes none.
func testCF01HiddenNotices(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	a := w.cardFor(deskA, "feature-a")
	b := w.cardFor(deskB, "feature-b")

	// A guess of a foreign card and of an absent card tell no one anything.
	for _, id := range []string{a.ID, absentID} {
		_, _ = w.svc.ShowAs(ctx, deskB, id)
		_, _ = w.svc.PathsAs(ctx, deskB, ownerwire.PageParams{ID: id, ReviewDigest: strings.Repeat("0", 64)})
		_, _ = w.svc.SeatChallenge(ctx, seatOf(deskB, "ab12ab12ab12ab12"), testGate,
			ownerwire.SeatChallengeParams{Frame: ownerwire.DecisionFrame{ID: id, BindingSHA256: b.BindingSHA256, Decision: record.DecisionDeny, SignedOff: []record.SignOff{}}, Credential: w.keyB.ID})
	}
	if n := w.noticed(); len(n) != 0 {
		t.Fatalf("a guess made notices: %q", n)
	}
	for _, pr := range []string{"", deskA, deskB} {
		if n := w.noticesOf(pr); len(n) != 0 {
			t.Fatalf("a guess made notices for %q: %q", pr, n)
		}
	}

	// A passkey of desk-a whose counter stops growing is told to the operator
	// and to desk-a, and to no one else.
	w.phoneA.SignCount, w.phoneA.CounterStep = 10, 0
	login := func() {
		t.Helper()
		src := seatOf(deskA, "ab12ab12ab12ab12")
		lc, err := w.svc.SeatLoginChallenge(ctx, src, testGate)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.SeatLogin(ctx, src, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, w.phoneA, lc.Challenge)}); err != nil {
			t.Fatal(err)
		}
	}
	login()
	login()
	op := w.noticed()
	if len(op) != 1 || !strings.Contains(op[0], w.keyA.ID) || !strings.Contains(op[0], "may have been copied") {
		t.Fatalf("the operator's notices: %q", op)
	}
	if got := w.noticesOf(deskA); !reflect.DeepEqual(got, op) {
		t.Fatalf("desk-a's notices: %q, want %q", got, op)
	}
	for _, other := range []string{"", deskB} {
		if got := w.noticesOf(other); len(got) != 0 {
			t.Fatalf("the notices of %q hold a line about desk-a's passkey: %q", other, got)
		}
	}
	// The legacy passkey's line goes to the scratch channel's notices.
	w.phone.SignCount, w.phone.CounterStep = 10, 0
	for i := 0; i < 2; i++ {
		lc, err := w.svc.SeatLoginChallenge(ctx, gateSrc, testGate)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.svc.SeatLogin(ctx, gateSrc, testGate, ownerwire.SeatLoginParams{ChallengeID: lc.ChallengeID, Assertion: sign(t, w.phone, lc.Challenge)}); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.noticesOf(""); len(got) != 1 || !strings.Contains(got[0], w.key.ID) {
		t.Fatalf("the scratch channel's notices: %q", got)
	}
	if got := w.noticesOf(deskA); len(got) != 1 {
		t.Fatalf("desk-a's notices grew with the legacy passkey's: %q", got)
	}
	if got := w.noticesOf(deskB); len(got) != 0 {
		t.Fatalf("desk-b's notices: %q", got)
	}

	t.Run("DoorDecisionWithoutCount", testCF01DoorDecisionWithoutCount)
}

// A card with no count in the journal is no one's yet, whoever the host will
// name for it, so the line about a decision made at the door with none in the
// journal is the operator's alone: it reaches the notices of no principal, the
// scratch owner channel's (principal "") included.
func testCF01DoorDecisionWithoutCount(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	w.fault = "planned"
	w.resetRef()
	c := w.collected(w.request("feature-a", nil))
	c.Principal = deskA
	if _, err := w.svc.Submit(ctx, c); err == nil {
		t.Fatal("the fault did not stop the service")
	}
	w.fault = ""
	w.stop()
	entries, err := w.door.List(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the door holds %+v %v", entries, err)
	}
	id := entries[0].ID
	if _, err := w.stand.Decide(ctx, forgedFor(t, w.env, w.pending(id))); err != nil {
		t.Fatal(err)
	}

	// The host names desk-a for the card only when the service starts again,
	// after the line has been told.
	w.principalOf = func(project, _ string) (string, bool) { return deskA, project == "project-a" }
	w.startCF()
	var op []string
	for _, n := range w.noticed() {
		if strings.Contains(n, "decided at the door with no decision in the journal") && strings.Contains(n, id) {
			op = append(op, n)
		}
	}
	if len(op) != 1 {
		t.Fatalf("the operator was told %d times: %q", len(op), w.noticed())
	}
	// The card is desk-a's after that, from its count.
	if _, err := w.svc.ShowAs(ctx, deskA, id); err != nil {
		t.Fatalf("desk-a is not shown the card the host names for it: %v", err)
	}
	for _, pr := range []string{"", deskA, deskB} {
		for _, n := range w.noticesOf(pr) {
			if strings.Contains(n, id) {
				t.Fatalf("the notices of %q hold a line about a card with no count: %q", pr, n)
			}
		}
	}
}

// A card's principal is the journal's, not the process's: a service started
// again on the same journal and door shows each card to the principal it was
// collected for.
func testCF01Restart(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	a := w.cardFor(deskA, "feature-a")
	l := w.cardFor("", "feature-l")
	w.restartCF()
	if _, err := w.svc.ShowAs(ctx, deskA, a.ID); err != nil {
		t.Fatalf("desk-a lost its card across a restart: %v", err)
	}
	if _, err := w.svc.ShowAs(ctx, "", a.ID); err == nil {
		t.Fatal("the scratch channel gained a managed card across a restart")
	}
	if _, err := w.svc.ShowAs(ctx, deskB, a.ID); err == nil {
		t.Fatal("desk-b gained a card across a restart")
	}
	if _, err := w.svc.ShowAs(ctx, "", l.ID); err != nil {
		t.Fatalf("the legacy card was lost across a restart: %v", err)
	}
	if _, err := w.svc.ShowAs(ctx, deskA, l.ID); err == nil {
		t.Fatal("desk-a gained a legacy card across a restart")
	}
}

// uncountedCard stops the service between the plan and the count of a request
// collected for desk-a, starts it again on the PrincipalOf the world has, and
// returns the id of the card the door holds, which has no count.
func (w *cfWorld) uncountedCard(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	w.restartCF()
	w.fault = "planned"
	w.resetRef()
	c := w.collected(w.request("feature-a", nil))
	c.Principal = deskA
	if _, err := w.svc.Submit(ctx, c); err == nil {
		t.Fatal("the fault did not stop the service")
	}
	w.fault = ""
	w.restartCF()
	if n := len(w.entries(ownerjournal.KindCount)); n != 0 {
		t.Fatalf("a card with no principal was counted: %d counts", n)
	}
	entries, err := w.door.List(ctx)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the door holds %+v %v", entries, err)
	}
	return entries[0].ID
}

// inNoOnesHands checks that a card no one can name is in no one's listing,
// is answered to every principal as a card that is not there, and that the
// operator is told once, by the line of an unnamed card.
func (w *cfWorld) inNoOnesHands(t *testing.T, id string) {
	t.Helper()
	ctx := context.Background()
	for _, pr := range []string{"", deskA, deskB} {
		l, err := w.svc.ListAs(ctx, pr)
		if err != nil || len(l.Pending) != 0 {
			t.Fatalf("%q is shown a card the host cannot name: %+v %v", pr, l, err)
		}
		_, err = w.svc.ShowAs(ctx, pr, id)
		wantCode(t, err, record.CodeApprovalVoid)
	}
	if err := w.svc.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	told := 0
	for _, n := range w.noticed() {
		if strings.Contains(n, "no principal the host can name") && strings.Contains(n, id) {
			told++
		}
	}
	if told != 1 {
		t.Fatalf("the operator was told %d times: %q", told, w.noticed())
	}
	for _, pr := range []string{"", deskA, deskB} {
		for _, n := range w.noticesOf(pr) {
			if strings.Contains(n, id) {
				t.Fatalf("the notices of %q hold a line about a card no one can name: %q", pr, n)
			}
		}
	}
	if n := len(w.entries(ownerjournal.KindCount)); n != 0 {
		t.Fatalf("a card no one can name was counted: %d counts", n)
	}
}

// A card the journal has no count for is the host's to name: until it can, no
// one meets the card, and the operator is told once; once it can, the card is
// counted for that principal.
func testCF01UnnamedCard(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	w.principalOf = func(string, string) (string, bool) { return "", false }
	id := w.uncountedCard(t)
	w.inNoOnesHands(t, id)

	// The host can name it now.
	w.principalOf = func(project, requestID string) (string, bool) { return deskA, project == "project-a" }
	w.restartCF()
	if _, err := w.svc.ShowAs(ctx, deskA, id); err != nil {
		t.Fatalf("desk-a is not shown the card the host names for it: %v", err)
	}
	if _, err := w.svc.ShowAs(ctx, deskB, id); err == nil {
		t.Fatal("desk-b is shown desk-a's card")
	}
	counts := w.entries(ownerjournal.KindCount)
	if len(counts) != 1 || !strings.Contains(string(counts[0].Body), `"principal":"`+deskA+`"`) {
		t.Fatalf("the count of the named card: %+v", counts)
	}
	// Once there is a count the journal outranks the host: a name the host
	// gives afterwards, even one that is no principal, changes nothing.
	w.principalOf = func(string, string) (string, bool) { return "Desk A", true }
	if pr, ok := w.svc.principalOfCard(w.pending(id)); !ok || pr != deskA {
		t.Fatalf("principalOfCard: %q %v", pr, ok)
	}

	// A name the host gives that is no principal leaves a card with no count
	// unnamed: it is in no one's listing, and the operator is told.
	t.Run("InvalidName", func(t *testing.T) {
		for _, c := range []struct{ what, name string }{
			{"upper case and a space", "Desk A"},
			{"an underscore", "desk_a"},
			{"too long", strings.Repeat("a", 65)},
		} {
			t.Run(c.what, func(t *testing.T) {
				w := newCFWorld(t)
				w.principalOf = func(string, string) (string, bool) { return c.name, true }
				id := w.uncountedCard(t)
				if pr, ok := w.svc.principalOfCard(w.pending(id)); ok || pr != "" {
					t.Fatalf("principalOfCard answers %q %v for a name that is no principal", pr, ok)
				}
				w.inNoOnesHands(t, id)
			})
		}
	})
}

// The owner's confirm at the desk binds a seat's credential to the principal
// of the seat that presented it, and a seat of no principal pairs a legacy
// credential, as before.
func testCF01Pairing(t *testing.T) {
	for _, principal := range []string{"", deskA} {
		t.Run("principal="+principal, func(t *testing.T) {
			e, keys := pairEnv(t)
			code := e.mustStart()
			s := seatSrc
			s.Principal = principal
			if _, err := e.svc.PairPresent(context.Background(), s, newPhone(t, 1).params(code)); err != nil {
				t.Fatal(err)
			}
			if _, err := e.confirm(); err != nil {
				t.Fatal(err)
			}
			stored, _ := keys.Keys()
			if len(stored) != 1 || stored[0].Principal != principal {
				t.Fatalf("the stored key: %+v", stored)
			}
		})
	}
}

func testCF01Malformed(t *testing.T) {
	w := newCFWorld(t)
	ctx := context.Background()
	bad := "Desk A"
	if _, err := w.svc.ListAs(ctx, bad); !errors.Is(err, ErrPrincipal) {
		t.Fatalf("ListAs: %v", err)
	}
	if _, err := w.svc.ShowAs(ctx, bad, absentID); !errors.Is(err, ErrPrincipal) {
		t.Fatalf("ShowAs: %v", err)
	}
	if _, err := w.svc.WaitPendingAs(ctx, bad, ""); !errors.Is(err, ErrPrincipal) {
		t.Fatalf("WaitPendingAs: %v", err)
	}
	if _, err := w.svc.SeatLoginChallenge(ctx, seatOf(bad, "ab12ab12ab12ab12"), testGate); !errors.Is(err, ErrPrincipal) {
		t.Fatalf("SeatLoginChallenge: %v", err)
	}
	c := w.collected(w.request("feature-a", nil))
	c.Principal = bad
	if _, err := w.svc.Submit(ctx, c); !errors.Is(err, ErrPrincipal) {
		t.Fatalf("Submit: %v", err)
	}
	if n := len(w.entries(ownerjournal.KindCount)); n != 0 {
		t.Fatalf("a request of a malformed principal was counted: %d", n)
	}
}
