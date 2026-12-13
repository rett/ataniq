package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/authorityhost/decisionguard"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatlink"
)

// innerPort is the link's place in these tests: a daemon port that answers
// challenges and decisions, counts them and records the order of the calls in
// the log it shares with the file seam. It has no ShownControlBytes and no
// control port; fakeControl has both.
type innerPort struct {
	unwiredDaemon
	log *seamLog
	now func() time.Time

	mu         sync.Mutex
	next       int
	life       time.Duration
	challenges []seatapp.DecideChallengeRequest
	decides    []seatapp.DecideRequest
	dropped    []string
	decideErr  error
	decideRes  seatapp.DecideResult
	onDecide   func()
	nonce      []byte
}

func (p *innerPort) Offer(string, string, seatapp.Reading, time.Time) seatapp.Offer {
	return seatapp.Offer{Approve: true, Deny: true}
}

func (p *innerPort) DecideChallenge(_ context.Context, r seatapp.DecideChallengeRequest) (seatapp.DecideChallenge, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.next++
	p.challenges = append(p.challenges, r)
	life := p.life
	if life == 0 {
		life = 5 * time.Minute
	}
	return seatapp.DecideChallenge{ID: fmt.Sprintf("%016x", 0xabcd0000+p.next), Challenge: p.nonce, Expires: p.now().Add(life),
		Frame: seatapp.DecisionFrame{ID: r.ID, BindingSHA256: r.BindingSHA256, Approve: r.Approve}}, nil
}

func (p *innerPort) Decide(_ context.Context, r seatapp.DecideRequest) (seatapp.DecideResult, error) {
	p.log.add("decide")
	if p.onDecide != nil {
		p.onDecide()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.decides = append(p.decides, r)
	res := p.decideRes
	if res.State == "" && p.decideErr == nil {
		res.State = "approved"
	}
	return res, p.decideErr
}

func (p *innerPort) DropChallenge(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dropped = append(p.dropped, id)
}

func (p *innerPort) counts() (challenges, decides int, dropped []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.challenges), len(p.decides), append([]string(nil), p.dropped...)
}

// fakeControl is an innerPort with the link's two additions: the bytes of
// the cards it showed, and the control port.
type fakeControl struct {
	*innerPort
	cards map[string][]byte
	// shown, when not nil, answers ShownControlBytes instead.
	shown func(id, sha string) ([]byte, bool)

	acts    []seatapp.ControlActRequest
	onAct   func()
	actErr  error
	actRes  seatapp.ControlActResult
	offered bool
	reads   []string
}

func (f *fakeControl) ShownControlBytes(id, sha string) ([]byte, bool) {
	if f.shown != nil {
		return f.shown(id, sha)
	}
	b, ok := f.cards[id]
	if !ok || record.Digest(b) != sha {
		return nil, false
	}
	return append([]byte(nil), b...), true
}

func (f *fakeControl) ControlOffered() bool { return f.offered }

func (f *fakeControl) ControlState(context.Context) (seatapp.ControlState, error) {
	f.reads = append(f.reads, "state")
	return seatapp.ControlState{Desks: []seatapp.ControlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner"}}}, nil
}

func (f *fakeControl) ControlCard(_ context.Context, id string) (seatapp.ControlCard, error) {
	f.reads = append(f.reads, "card "+id)
	return seatapp.ControlCard{ID: id}, nil
}

func (f *fakeControl) ControlAct(_ context.Context, a seatapp.ControlActRequest) (seatapp.ControlActResult, error) {
	if f.onAct != nil {
		f.onAct()
	}
	f.log.add("act " + a.Act)
	f.acts = append(f.acts, a)
	return f.actRes, f.actErr
}

// rig is a guard over a fake link and a journal, with the codes the guard
// logged and the order of the calls.
type rig struct {
	t       *testing.T
	dir     string
	j       *seatJournal
	seam    *fileSeam
	inner   *fakeControl
	g       guardedDaemon
	hook    *controlHook
	log     *seamLog
	refused *[]string
	logged  *[]string
	clock   *fakeClock
	// cur is the hook's time, and the inner port's.
	cur  time.Time
	gate string
}

// newRig opens a journal in a new folder, with the seam over its file, and
// puts a fake link behind a guard with the journal's hook for the golden
// cards' gate.
func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, dir: journalDir(t), log: &seamLog{}, clock: newFakeClock(), gate: goldenGate(t), refused: new([]string), logged: new([]string)}
	r.cur = time.Date(2026, 11, 28, 10, 50, 0, 0, time.UTC)
	r.seam = &fileSeam{log: r.log}
	o := seamOptions(r.seam)
	o.now = r.clock.Now
	r.j = mustOpen(t, r.dir, o)
	r.log.mu.Lock()
	r.log.calls = nil
	r.log.mu.Unlock()
	r.seam.writes, r.seam.syncs = 0, 0
	r.setInner()
	r.attach(r.j, r.gate)
	return r
}

func (r *rig) setInner() {
	r.inner = &fakeControl{innerPort: &innerPort{log: r.log, now: func() time.Time { return r.cur }}, cards: map[string][]byte{}, offered: true}
}

// attach builds the guard over the rig's inner port with the hook of the
// journal j for the gate.
func (r *rig) attach(j *seatJournal, gate string) {
	r.hook = newControlHook(j, gate, func(f string, a ...any) { *r.logged = append(*r.logged, fmt.Sprintf(f, a...)) })
	r.hook.now = func() time.Time { return r.cur }
	r.g = newGuardedDaemon(r.inner, stateDir(r.t), func(code string) { *r.refused = append(*r.refused, code) }).withControlJournal(r.hook)
}

// show makes the link remember a card as shown.
func (r *rig) show(g goldenCard) { r.inner.cards[g.card.ID] = g.bytes }

func (r *rig) tapReq(g goldenCard, approve bool) seatapp.DecideChallengeRequest {
	return seatapp.DecideChallengeRequest{ID: g.card.ID, BindingSHA256: g.sha, Approve: approve, Credential: testKeyID, Now: r.cur,
		Reading: seatapp.Reading{Whole: seatapp.AllWhole}}
}

// tap asks for the challenge of a decision on a golden card.
func (r *rig) tap(g goldenCard, approve bool) (seatapp.DecideChallenge, error) {
	r.t.Helper()
	r.show(g)
	return r.g.DecideChallenge(context.Background(), r.tapReq(g, approve))
}

func (r *rig) sendReq(ch seatapp.DecideChallenge) seatapp.DecideRequest {
	return seatapp.DecideRequest{ChallengeID: ch.ID, Frame: ch.Frame, CredentialID: testCredential,
		AuthenticatorData: bytes.Repeat([]byte{0xa1}, 37), ClientDataJSON: []byte(`{"type":"webauthn.get"}`), Signature: bytes.Repeat([]byte{0x5e}, 70)}
}

// decide taps and sends a decision on a golden card.
func (r *rig) decide(g goldenCard, approve bool) (seatapp.DecideResult, error) {
	r.t.Helper()
	ch, err := r.tap(g, approve)
	if err != nil {
		r.t.Fatalf("challenge: %v", err)
	}
	return r.g.Decide(context.Background(), r.sendReq(ch))
}

func (r *rig) records() []map[string]any {
	var out []map[string]any
	for _, l := range lines(readJournal(r.t, r.dir)) {
		out = append(out, members(r.t, l))
	}
	return out
}

func (r *rig) size() int { return len(readJournal(r.t, r.dir)) }

// wantInhibited requires err to be the refusal of decisions with the code.
func wantInhibited(t *testing.T, what string, err error, code string) {
	t.Helper()
	if !errors.Is(err, seatapp.ErrDecisionsInhibited) || !strings.Contains(err.Error(), "("+code+")") {
		t.Errorf("%s: %v, want decisions inhibited (%s)", what, err, code)
	}
}

func init() {
	n4("SeatJournalHasDisplayedDigest", testHasDisplayedDigest)
	n4("StartCardDigestMatchesLaunchRecord", testStartDigestMatchesLaunchRecord)
	n4("WrittenAndSyncedBeforeSent", testWrittenAndSyncedBeforeSent)
	n4("AppendFailureSendsNothing", testAppendFailureSendsNothing)
	n4("NoJournalNoControlDecision", testNoJournalNoControlDecision)
	n4("QargiDecisionsUnchanged", testQargiDecisionsUnchanged)
	n4("GuardStillFirst", testGuardStillFirst)
	n4("OutcomeRecorded", testOutcomeRecorded)
	n4("FrameMustMatchChallenge", testFrameMustMatchChallenge)
	n4("CardNotShownNotSent", testCardNotShownNotSent)
	n4("PendingBounded", testPendingBounded)
	n4("SentWithoutOutcomeUncertain", testSentWithoutOutcomeUncertain)
	n4("FullRefuses", testFullRefuses)
	n4("ActsJournaled", testActsJournaled)
	n4("ActsGoWithoutJournal", testActsGoWithoutJournal)
	n4("GateNamedInEveryRecord", testGateNamedInEveryRecord)
	n4("NoSecretsInJournal", testNoSecretsInJournal)
	n4("ControlPortPassesThroughGuard", testControlPortPassesThrough)
}

func testHasDisplayedDigest(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	start := time.Date(2026, 11, 28, 10, 45, 0, 0, time.UTC)
	r := newRig(t)
	for i, approve := range []bool{true, false} {
		ch, err := r.tap(g, approve)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); err != nil {
			t.Fatal(err)
		}
		recs := r.records()
		// header, then a decision and its outcome for each decision so far
		d := recs[1+2*i]
		shown, ok := r.inner.ShownControlBytes(g.card.ID, ch.Frame.BindingSHA256)
		if !ok {
			t.Fatal("the link no longer shows the card")
		}
		got, err := base64.StdEncoding.DecodeString(d["card"].(string))
		if err != nil || !bytes.Equal(got, shown) {
			t.Errorf("decision %d: the card is not the bytes the link showed", i+1)
		}
		if d["card_sha256"] != record.Digest(shown) || d["card_sha256"] != ch.Frame.BindingSHA256 {
			t.Errorf("decision %d: digest %v, frame binding %v", i+1, d["card_sha256"], ch.Frame.BindingSHA256)
		}
		want := "deny"
		if approve {
			want = "approve"
		}
		seq := int(d["seq"].(float64))
		for k, v := range map[string]any{
			"kind": "decision", "decision": want, "card_id": g.card.ID, "card_kind": "window", "gate": g.card.Home.Gate,
			"key_id": testKeyID, "challenge_id": ch.ID, "credential_id": base64.RawURLEncoding.EncodeToString(testCredential),
			"at": record.FormatTime(start.Add(time.Duration(seq) * time.Second)),
		} {
			if d[k] != v {
				t.Errorf("decision %d: %s is %v, want %v", i+1, k, d[k], v)
			}
		}
		o := recs[2+2*i]
		if o["kind"] != "outcome" || o["ref"] != d["seq"] || o["result"] != "reported" || o["state"] != "approved" {
			t.Errorf("decision %d: the outcome is %v", i+1, o)
		}
	}
}

func testStartDigestMatchesLaunchRecord(t *testing.T) {
	const want = "5f52c6cebd4d237fb28f33189bcb80c8c7128acdf61cc6f49027184a565fd612"
	g := golden(t, controlcard.KindStart)
	r := newRig(t)
	if _, err := r.decide(g, true); err != nil {
		t.Fatal(err)
	}
	d := r.records()[1]
	digest, err := controlcard.Digest(g.card)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := g.card.SeatStartDecision(r.cur)
	if err != nil {
		t.Fatal(err)
	}
	if d["card_sha256"] != digest || digest != want || d["card_sha256"] != launch.CardSHA256 || d["card_id"] != launch.CardID {
		t.Errorf("record %v, card digest %s, launch decision %+v", d["card_sha256"], digest, launch)
	}
	r.j.Close()
	checkJournalFindsStart(t, r.dir, want)
}

func testWrittenAndSyncedBeforeSent(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	r := newRig(t)
	var inFile bool
	r.inner.onDecide = func() {
		data, err := os.ReadFile(journalPath(r.dir))
		inFile = err == nil && bytes.Contains(data, []byte(`"kind":"decision"`)) && bytes.Contains(data, []byte(g.sha))
	}
	if _, err := r.decide(g, true); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.log.all(), ","); got != "write,sync,decide,write,sync" {
		t.Errorf("the order of the calls was %s, want the decision written and synced, sent, then its outcome", got)
	}
	if !inFile {
		t.Error("the decision's line was not in the file when the decision was sent")
	}
}

func testAppendFailureSendsNothing(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	for name, set := range map[string]func(*fileSeam){
		"a write error": func(s *fileSeam) { s.failWriteAt = 1 },
		"a short write": func(s *fileSeam) { s.shortWriteAt = 1 },
		"a sync error":  func(s *fileSeam) { s.failSyncAt = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			set(r.seam)
			ch, err := r.tap(g, true)
			if err != nil {
				t.Fatal(err)
			}
			_, err = r.g.Decide(context.Background(), r.sendReq(ch))
			wantInhibited(t, "the decision", err, codeJournalFailed)
			c, d, dropped := r.inner.counts()
			if d != 0 || len(dropped) != 1 || dropped[0] != ch.ID {
				t.Errorf("decisions sent %d, dropped %v, want none and %s", d, dropped, ch.ID)
			}
			if o := r.g.Offer(g.card.ID, g.sha, seatapp.Reading{}, r.cur); !o.Inhibited {
				t.Error("the next Offer of a control card was not inhibited")
			}
			_, err = r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
			wantInhibited(t, "the next challenge", err, codeJournalFailed)
			if c2, _, _ := r.inner.counts(); c2 != c {
				t.Errorf("the link was asked for %d challenges after the failure", c2-c)
			}
			if !contains(*r.refused, codeJournalFailed) {
				t.Errorf("logged %v, want the code", *r.refused)
			}
			// The next decision on this journal is not tried either.
			if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); err == nil {
				t.Error("a later Decide was relayed")
			}
			if _, d, _ := r.inner.counts(); d != 0 {
				t.Errorf("%d decisions sent", d)
			}
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func testNoJournalNoControlDecision(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	r := newRig(t)
	r.attach(nil, r.gate)
	r.show(g)
	if o := r.g.Offer(g.card.ID, g.sha, seatapp.Reading{}, r.cur); !o.Inhibited {
		t.Error("Offer is not inhibited without a journal")
	}
	_, err := r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
	wantInhibited(t, "the challenge", err, codeJournalOff)
	_, err = r.g.Decide(context.Background(), seatapp.DecideRequest{ChallengeID: testChallengeID,
		Frame: seatapp.DecisionFrame{ID: g.card.ID, BindingSHA256: g.sha, Approve: true}, CredentialID: testCredential})
	wantInhibited(t, "the decision", err, codeJournalOff)
	if c, d, _ := r.inner.counts(); c != 0 || d != 0 {
		t.Errorf("relayed %d challenges and %d decisions", c, d)
	}
	// A guard that no hook was attached to is the same.
	bare := newGuardedDaemon(r.inner, stateDir(t), nil)
	_, err = bare.DecideChallenge(context.Background(), r.tapReq(g, true))
	wantInhibited(t, "a bare guard's challenge", err, codeJournalOff)
	if c, _, _ := r.inner.counts(); c != 0 {
		t.Error("a bare guard relayed a challenge")
	}
	if !contains(*r.refused, codeJournalOff) {
		t.Errorf("logged %v", *r.refused)
	}
}

func testQargiDecisionsUnchanged(t *testing.T) {
	for _, name := range []string{"with a journal", "without one", "with an unusable one"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			switch name {
			case "without one":
				r.attach(nil, r.gate)
			case "with an unusable one":
				r.attach(unusableJournal(), r.gate)
			}
			before := r.size()
			const id = "ap-20261128-0001"
			if o := r.g.Offer(id, strings.Repeat("a", 64), seatapp.Reading{}, r.cur); !o.Approve || !o.Deny || o.Inhibited {
				t.Errorf("the offer of a Qargi card is %+v", o)
			}
			ch, err := r.g.DecideChallenge(context.Background(), seatapp.DecideChallengeRequest{ID: id, BindingSHA256: strings.Repeat("a", 64), Approve: true})
			if err != nil {
				t.Fatalf("challenge: %v", err)
			}
			res, err := r.g.Decide(context.Background(), seatapp.DecideRequest{ChallengeID: ch.ID, Frame: ch.Frame})
			if err != nil || res.State != "approved" {
				t.Errorf("decision: %+v %v", res, err)
			}
			if c, d, _ := r.inner.counts(); c != 1 || d != 1 {
				t.Errorf("relayed %d challenges and %d decisions", c, d)
			}
			if r.size() != before {
				t.Error("the journal gained a line for a Qargi card")
			}
		})
	}
}

func testGuardStillFirst(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	r := newRig(t)
	ch, err := r.tap(g, true)
	if err != nil {
		t.Fatal(err)
	}
	before := r.size()
	state := r.g.dir
	if err := os.WriteFile(filepath.Join(state, decisionguard.GuardFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
	wantInhibited(t, "the challenge", err, decisionguard.CodeInhibited)
	_, err = r.g.Decide(context.Background(), r.sendReq(ch))
	wantInhibited(t, "the decision", err, decisionguard.CodeInhibited)
	if o := r.g.Offer(g.card.ID, g.sha, seatapp.Reading{}, r.cur); !o.Inhibited {
		t.Error("Offer is not inhibited")
	}
	if r.size() != before {
		t.Error("the journal gained a line while decisions were inhibited")
	}
	if _, d, dropped := r.inner.counts(); d != 0 || !contains(dropped, ch.ID) {
		t.Errorf("sent %d decisions, dropped %v", d, dropped)
	}
	if got := *r.refused; len(got) != 2 || got[0] != decisionguard.CodeInhibited || got[1] != decisionguard.CodeInhibited {
		t.Errorf("logged %v, want the guard's code twice", got)
	}
	// The pending entry went with the refusal: after the inhibit is gone the
	// old challenge is no decision.
	os.Remove(filepath.Join(state, decisionguard.GuardFile))
	if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); !errors.Is(err, seatapp.ErrCardChanged) {
		t.Errorf("a refused challenge was decided later: %v", err)
	}
}

func testOutcomeRecorded(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	type tc struct {
		err          error
		res          seatapp.DecideResult
		result, code string
		state        string
	}
	cases := map[string]tc{
		"reported":           {res: seatapp.DecideResult{State: "approved", Line: "host line"}, result: "reported", state: "approved"},
		"reported another":   {res: seatapp.DecideResult{State: "denied"}, result: "reported", state: "denied"},
		"a state of no form": {res: seatapp.DecideResult{State: "Not A Word"}, result: "unknown", code: "state-unusable"},
		"outcome unknown":    {err: seatapp.ErrOutcomeUnknown, result: "unknown", code: "outcome-unknown"},
		"wrapped unknown":    {err: fmt.Errorf("lost: %w", seatapp.ErrOutcomeUnknown), result: "unknown", code: "outcome-unknown"},
		"an unlisted error":  {err: errors.New("something else"), result: "unknown", code: "other-error"},
		"not allowed":        {err: &seatapp.NotAllowedError{Reason: "r"}, result: "unknown", code: "other-error"},
	}
	for err, code := range map[error]string{
		seatapp.ErrChallengeStale: "challenge-stale", seatapp.ErrCardChanged: "card-changed", seatapp.ErrCardExpired: "card-expired",
		seatapp.ErrCannotDecide: "cannot-decide", seatapp.ErrAssertionRefused: "assertion-refused", seatapp.ErrKeyRevoked: "key-revoked",
		seatapp.ErrKindRefused: "kind-refused", seatapp.ErrBusy: "busy", seatapp.ErrNotOffered: "not-offered",
		seatapp.ErrDaemonUnavailable: "unavailable", seatapp.ErrTooLarge: "too-large",
	} {
		cases["refused "+code] = tc{err: err, result: "refused", code: code}
	}
	for name, c := range cases {
		r := newRig(t)
		r.inner.decideErr, r.inner.decideRes = c.err, c.res
		res, err := r.decide(g, true)
		if err != c.err || res != c.res {
			t.Errorf("%s: the inner result was not returned unchanged: %+v %v", name, res, err)
		}
		recs := r.records()
		o := recs[2]
		if o["kind"] != "outcome" || o["ref"] != recs[1]["seq"] || o["result"] != c.result {
			t.Errorf("%s: outcome %v", name, o)
			continue
		}
		if s, _ := o["state"].(string); s != c.state {
			t.Errorf("%s: state %q, want %q", name, s, c.state)
		}
		if s, _ := o["code"].(string); s != c.code {
			t.Errorf("%s: code %q, want %q", name, s, c.code)
		}
		if strings.Contains(string(readJournal(t, r.dir)), "host line") {
			t.Errorf("%s: the host's line is in the journal", name)
		}
	}
	// The outcome's write fails: the inner result is still returned, the
	// journal is failed, and the decision stays uncertain in the file.
	r := newRig(t)
	r.seam.failWriteAt = 2
	res, err := r.decide(g, true)
	if err != nil || res.State != "approved" {
		t.Errorf("an outcome that could not be written changed the result: %+v %v", res, err)
	}
	if len(*r.logged) != 1 || !strings.Contains((*r.logged)[0], codeJournalFailed) {
		t.Errorf("logged %v", *r.logged)
	}
	if code := r.j.status(); code != codeJournalFailed {
		t.Errorf("the journal is %q, want failed", code)
	}
	r.j.Close()
	j := mustOpen(t, r.dir, journalOptions{})
	if got := j.uncertainSeqs(); len(got) != 1 || got[0] != 2 {
		t.Errorf("uncertain after the reopen: %v, want [2]", got)
	}
}

func testFrameMustMatchChallenge(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	other := golden(t, controlcard.KindStart)
	mods := map[string]func(*seatapp.DecideRequest){
		"an unknown challenge": func(q *seatapp.DecideRequest) { q.ChallengeID = "0000000000000001" },
		"another id":           func(q *seatapp.DecideRequest) { q.Frame.ID = other.card.ID },
		"another binding":      func(q *seatapp.DecideRequest) { q.Frame.BindingSHA256 = other.sha },
		"another approve":      func(q *seatapp.DecideRequest) { q.Frame.Approve = !q.Frame.Approve },
	}
	for name, mod := range mods {
		r := newRig(t)
		ch, err := r.tap(g, true)
		if err != nil {
			t.Fatal(err)
		}
		before := r.size()
		q := r.sendReq(ch)
		mod(&q)
		if _, err := r.g.Decide(context.Background(), q); !errors.Is(err, seatapp.ErrCardChanged) {
			t.Errorf("%s: %v, want the card changed", name, err)
		}
		_, d, dropped := r.inner.counts()
		if d != 0 || !contains(dropped, q.ChallengeID) {
			t.Errorf("%s: sent %d, dropped %v", name, d, dropped)
		}
		if r.size() != before {
			t.Errorf("%s: the journal gained a line", name)
		}
	}
	// A credential id outside 16 to 1023 bytes: an error of its own.
	for name, n := range map[string]int{"a short credential id": 15, "a long credential id": 1024, "no credential id": 0} {
		r := newRig(t)
		ch, _ := r.tap(g, true)
		before := r.size()
		q := r.sendReq(ch)
		q.CredentialID = bytes.Repeat([]byte{7}, n)
		if _, err := r.g.Decide(context.Background(), q); !errors.Is(err, errCredentialSize) {
			t.Errorf("%s: %v", name, err)
		}
		if _, d, dropped := r.inner.counts(); d != 0 || !contains(dropped, ch.ID) || r.size() != before {
			t.Errorf("%s: sent %d, dropped %v", name, d, dropped)
		}
	}
	// The pending entry is used once.
	r := newRig(t)
	ch, _ := r.tap(g, true)
	if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); !errors.Is(err, seatapp.ErrCardChanged) {
		t.Errorf("a second Decide of one challenge: %v", err)
	}
	if _, d, _ := r.inner.counts(); d != 1 {
		t.Errorf("%d decisions sent", d)
	}
}

func testCardNotShownNotSent(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	other := golden(t, controlcard.KindStart)
	run := func(name string, setup func(*rig)) {
		r := newRig(t)
		setup(r)
		before := r.size()
		_, err := r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
		if !errors.Is(err, seatapp.ErrCardChanged) {
			t.Errorf("%s: %v, want the card changed", name, err)
		}
		if c, _, _ := r.inner.counts(); c != 0 || r.size() != before {
			t.Errorf("%s: the link was asked for %d challenges", name, c)
		}
	}
	run("a port without the accessor", func(r *rig) {
		r.g = newGuardedDaemon(r.inner.innerPort, stateDir(t), nil).withControlJournal(r.hook)
	})
	run("the port answers false", func(r *rig) {}) // nothing was shown
	run("bytes of another gate", func(r *rig) {
		r.show(g)
		r.hook.gate = strings.Repeat("a", 64)
	})
	run("bytes of another id", func(r *rig) {
		r.inner.shown = func(id, sha string) ([]byte, bool) { return other.bytes, true }
	})
	run("bytes that are not the digest", func(r *rig) {
		r.inner.shown = func(id, sha string) ([]byte, bool) {
			return golden(t, controlcard.KindWindow).bytes[:len(g.bytes)-1], true
		}
	})
	run("bytes that are not canonical", func(r *rig) {
		spaced := append([]byte(" "), g.bytes...)
		r.inner.shown = func(id, sha string) ([]byte, bool) { return spaced, true }
	})
	run("a card of another digest", func(r *rig) {
		r.inner.shown = func(id, sha string) ([]byte, bool) { return g.bytes, false }
	})
}

func testPendingBounded(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	t.Run("the oldest goes", func(t *testing.T) {
		r := newRig(t)
		var ids []string
		for i := 0; i < maxPendingControl; i++ {
			ch, err := r.tap(g, true)
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, ch.ID)
		}
		if _, _, dropped := r.inner.counts(); len(dropped) != 0 {
			t.Fatalf("dropped %v before the limit", dropped)
		}
		ch, err := r.tap(g, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, dropped := r.inner.counts(); len(dropped) != 1 || dropped[0] != ids[0] {
			t.Errorf("dropped %v, want the oldest, %s", dropped, ids[0])
		}
		if _, err := r.g.Decide(context.Background(), r.sendReq(seatapp.DecideChallenge{ID: ids[0], Frame: seatapp.DecisionFrame{ID: g.card.ID, BindingSHA256: g.sha, Approve: true}})); !errors.Is(err, seatapp.ErrCardChanged) {
			t.Errorf("the evicted challenge was decided: %v", err)
		}
		if _, err := r.g.Decide(context.Background(), r.sendReq(ch)); err != nil {
			t.Errorf("the newest was refused: %v", err)
		}
	})
	t.Run("expired ones go first", func(t *testing.T) {
		r := newRig(t)
		// The ten oldest live ten minutes and the others one.
		var long, short []string
		r.inner.life = 10 * time.Minute
		for i := 0; i < 10; i++ {
			ch, _ := r.tap(g, true)
			long = append(long, ch.ID)
		}
		r.inner.life = time.Minute
		for i := 0; i < maxPendingControl-10; i++ {
			ch, err := r.tap(g, true)
			if err != nil {
				t.Fatal(err)
			}
			short = append(short, ch.ID)
		}
		if _, _, dropped := r.inner.counts(); len(dropped) != 0 {
			t.Fatalf("dropped %v before the limit", dropped)
		}
		r.cur = r.cur.Add(2 * time.Minute)
		ch, err := r.tap(g, true)
		if err != nil {
			t.Fatal(err)
		}
		_, _, dropped := r.inner.counts()
		if len(dropped) != len(short) {
			t.Fatalf("dropped %d, want the %d expired and no more", len(dropped), len(short))
		}
		for i, id := range short {
			if dropped[i] != id {
				t.Errorf("dropped[%d] = %s, want %s", i, dropped[i], id)
			}
		}
		// The oldest are still decidable, and so is the new one.
		for _, id := range append(long[:1:1], ch.ID) {
			q := r.sendReq(seatapp.DecideChallenge{ID: id, Frame: seatapp.DecisionFrame{ID: g.card.ID, BindingSHA256: g.sha, Approve: true}})
			if _, err := r.g.Decide(context.Background(), q); err != nil {
				t.Errorf("%s was refused: %v", id, err)
			}
		}
	})
}

func testSentWithoutOutcomeUncertain(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	dir := journalDir(t)
	j := mustOpen(t, dir, journalOptions{})
	d1 := mustAppend(t, j, decisionEntry(g, "approve"))
	d2 := mustAppend(t, j, decisionEntry(g, "deny"))
	mustAppend(t, j, outcomeEntry(d1))
	j.Close()
	var logged []string
	logf := func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	j2, closeJ := openRunJournal(dir, journalOptions{}, logf)
	defer closeJ()
	if got := j2.uncertainSeqs(); len(got) != 1 || got[0] != d2 {
		t.Errorf("uncertain %v, want [%d]", got, d2)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "1 control decisions have no outcome") {
		t.Errorf("logged %q", logged)
	}
	if strings.Contains(logged[0], g.sha) || strings.Contains(logged[0], g.card.ID) {
		t.Error("the log line names a card")
	}
	closeJ()
	checkJournalListsUncertain(t, dir, d2)
}

func testFullRefuses(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	// A cap that holds the header and not one decision.
	dir := journalDir(t)
	probe := mustOpen(t, dir, journalOptions{})
	hdr := int64(len(readJournal(t, dir)))
	probe.Close()
	os.Remove(journalPath(dir))
	r := &rig{t: t, dir: dir, log: &seamLog{}, clock: newFakeClock(), gate: goldenGate(t), refused: new([]string), logged: new([]string)}
	r.cur = time.Date(2026, 11, 28, 10, 50, 0, 0, time.UTC)
	r.seam = &fileSeam{log: r.log}
	o := seamOptions(r.seam)
	o.now, o.max = r.clock.Now, hdr+100
	r.j = mustOpen(t, dir, o)
	r.setInner()
	r.attach(r.j, r.gate)
	before := r.size()
	ch, err := r.tap(g, true)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.g.Decide(context.Background(), r.sendReq(ch))
	wantInhibited(t, "the decision past the cap", err, codeJournalFull)
	if r.size() != before {
		t.Error("an append past the cap wrote bytes")
	}
	if _, d, dropped := r.inner.counts(); d != 0 || !contains(dropped, ch.ID) {
		t.Errorf("sent %d, dropped %v", d, dropped)
	}
	if o := r.g.Offer(g.card.ID, g.sha, seatapp.Reading{}, r.cur); !o.Inhibited {
		t.Error("Offer is not inhibited for a full journal")
	}
	_, err = r.g.DecideChallenge(context.Background(), r.tapReq(g, true))
	wantInhibited(t, "the next challenge", err, codeJournalFull)
	// An act is still taken.
	if _, err := r.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActLock, Principal: "desk:owner"}); err != nil {
		t.Errorf("an act with a full journal: %v", err)
	}
	if len(r.inner.acts) != 1 || r.size() != before {
		t.Errorf("acts %d, size changed %v", len(r.inner.acts), r.size() != before)
	}
}

func testActsJournaled(t *testing.T) {
	r := newRig(t)
	r.inner.actRes = seatapp.ControlActResult{}
	acts := []seatapp.ControlActRequest{
		{Act: seatapp.ControlActClose, Principal: "desk:owner", Epoch: 3},
		{Act: seatapp.ControlActLock, Principal: "desk:owner"},
		{Act: seatapp.ControlActBrakeOff, Principal: "desk:owner"},
	}
	for _, a := range acts {
		if _, err := r.g.ControlAct(context.Background(), a); err != nil {
			t.Fatal(err)
		}
	}
	r.inner.actRes = seatapp.ControlActResult{Card: "cc-20261128-0004"}
	if _, err := r.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActUnlock, Principal: "desk:owner"}); err != nil {
		t.Fatal(err)
	}
	recs := r.records()
	if len(recs) != 5 {
		t.Fatalf("%d records, want the header and four acts", len(recs))
	}
	want := []map[string]any{
		{"act": "close", "epoch": 3.0},
		{"act": "lock"},
		{"act": "brake-off"},
		{"act": "unlock", "card_id": "cc-20261128-0004"},
	}
	for i, w := range want {
		rec := recs[1+i]
		w["kind"], w["gate"], w["principal"], w["result"] = "act", r.gate, "desk:owner", "reported"
		for k, v := range w {
			if rec[k] != v {
				t.Errorf("act %d: %s is %v, want %v", i+1, k, rec[k], v)
			}
		}
		for _, k := range []string{"epoch", "card_id", "code"} {
			if _, has := w[k]; !has {
				if _, got := rec[k]; got {
					t.Errorf("act %d has a %s", i+1, k)
				}
			}
		}
	}
	// A refused act gives its fixed code.
	for err, code := range map[error]string{seatapp.ErrControlStale: "control-stale", seatapp.ErrNoCard: "no-card", seatapp.ErrBusy: "busy",
		seatapp.ErrNotOffered: "not-offered", seatapp.ErrDaemonUnavailable: "unavailable", seatapp.ErrTooLarge: "too-large"} {
		r := newRig(t)
		r.inner.actErr = err
		if _, got := r.g.ControlAct(context.Background(), acts[0]); got != err {
			t.Errorf("%s: the error changed to %v", code, got)
		}
		rec := r.records()[1]
		if rec["result"] != "refused" || rec["code"] != code || rec["epoch"] != 3.0 {
			t.Errorf("%s: record %v", code, rec)
		}
	}
	r2 := newRig(t)
	r2.inner.actErr = errors.New("something else")
	r2.g.ControlAct(context.Background(), acts[1])
	if rec := r2.records()[1]; rec["result"] != "unknown" || rec["code"] != "other-error" {
		t.Errorf("an unlisted error: %v", rec)
	}
	// An unlock with no valid card is not a reported unlock.
	r3 := newRig(t)
	r3.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActUnlock, Principal: "desk:owner"})
	if rec := r3.records()[1]; rec["result"] != "unknown" || rec["card_id"] != nil {
		t.Errorf("an unlock with no card: %v", rec)
	}
	// A request the journal cannot hold is not written, and is still passed on.
	r4 := newRig(t)
	before := r4.size()
	r4.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: "dance", Principal: "Desk"})
	if len(r4.inner.acts) != 1 || r4.size() != before || r4.j.status() != "" {
		t.Errorf("a form the journal does not hold: acts %d, changed %v, status %q", len(r4.inner.acts), r4.size() != before, r4.j.status())
	}
}

func testActsGoWithoutJournal(t *testing.T) {
	act := seatapp.ControlActRequest{Act: seatapp.ControlActLock, Principal: "desk:owner"}
	reached := func(name string, r *rig, n int) {
		t.Helper()
		if len(r.inner.acts) != n {
			t.Errorf("%s: %d acts reached the inner port, want %d", name, len(r.inner.acts), n)
		}
	}
	r := newRig(t)
	r.attach(nil, r.gate)
	if _, err := r.g.ControlAct(context.Background(), act); err != nil {
		t.Errorf("no journal: %v", err)
	}
	reached("no journal", r, 1)
	r = newRig(t)
	r.attach(unusableJournal(), r.gate)
	if _, err := r.g.ControlAct(context.Background(), act); err != nil {
		t.Errorf("an unusable journal: %v", err)
	}
	reached("an unusable journal", r, 1)
	// An append that fails: the act stands, the failure is logged, and the
	// journal is failed.
	r = newRig(t)
	r.seam.failWriteAt = 1
	if _, err := r.g.ControlAct(context.Background(), act); err != nil {
		t.Errorf("a failing journal: %v", err)
	}
	reached("a failing journal", r, 1)
	if len(*r.logged) != 1 || !strings.Contains((*r.logged)[0], codeJournalFailed) || r.j.status() != codeJournalFailed {
		t.Errorf("logged %v, status %q", *r.logged, r.j.status())
	}
	if _, err := r.g.ControlAct(context.Background(), act); err != nil {
		t.Error(err)
	}
	reached("a failed journal", r, 2)
	// A bare guard too, and an act that the port refuses is returned.
	r = newRig(t)
	r.g = newGuardedDaemon(r.inner, stateDir(t), nil)
	r.g.ControlAct(context.Background(), act)
	reached("a bare guard", r, 1)
	// The decision guard does not stand in the way of an act.
	r = newRig(t)
	os.WriteFile(filepath.Join(r.g.dir, decisionguard.GuardFile), nil, 0o644)
	if _, err := r.g.ControlAct(context.Background(), act); err != nil {
		t.Error(err)
	}
	reached("an inhibited host", r, 1)
}

// variant is the golden card of a kind with another gate.
func variant(t *testing.T, kind, gate string) goldenCard {
	g := golden(t, kind)
	g.card.Home.Gate = gate
	b, err := controlcard.Encode(g.card)
	if err != nil {
		t.Fatal(err)
	}
	g.bytes, g.sha = b, record.Digest(b)
	return g
}

func testGateNamedInEveryRecord(t *testing.T) {
	gateB := strings.Repeat("b", 64)
	a := newRig(t)
	b := &rig{t: t, dir: a.dir, log: a.log, clock: a.clock, gate: gateB, refused: new([]string), logged: new([]string), cur: a.cur}
	b.j = a.j
	b.setInner()
	b.attach(a.j, gateB)
	ga, gb := golden(t, controlcard.KindWindow), variant(t, controlcard.KindWindow, gateB)
	if _, err := a.decide(ga, true); err != nil {
		t.Fatal(err)
	}
	if _, err := b.decide(gb, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActLock, Principal: "desk:owner"}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActClose, Principal: "desk:owner", Epoch: 1}); err != nil {
		t.Fatal(err)
	}
	// A card of one gate is no card of the other's guard.
	b.show(ga)
	if _, err := b.g.DecideChallenge(context.Background(), b.tapReq(ga, true)); !errors.Is(err, seatapp.ErrCardChanged) {
		t.Errorf("a card of gate A through gate B's guard: %v", err)
	}
	recs := a.records()
	wantGate := []string{"", ga.card.Home.Gate, "", gb.card.Home.Gate, "", ga.card.Home.Gate, gateB}
	if len(recs) != len(wantGate) {
		t.Fatalf("%d records, want %d", len(recs), len(wantGate))
	}
	for i, rec := range recs {
		if int(rec["seq"].(float64)) != i+1 {
			t.Errorf("record %d has seq %v", i+1, rec["seq"])
		}
		if g, _ := rec["gate"].(string); g != wantGate[i] {
			t.Errorf("record %d (%v) names gate %q, want %q", i+1, rec["kind"], g, wantGate[i])
		}
	}
	// The outcome of each refers to its own decision.
	if recs[2]["ref"] != recs[1]["seq"] || recs[4]["ref"] != recs[3]["seq"] {
		t.Errorf("outcomes refer to %v and %v", recs[2]["ref"], recs[4]["ref"])
	}
}

func testNoSecretsInJournal(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	r := newRig(t)
	secrets := map[string][]byte{
		"signature":          []byte("SIGNATURE-bytes-0123456789-abcdef"),
		"authenticator data": []byte("AUTHDATA-bytes-0123456789-abcdef-xyz"),
		"client data":        []byte(`{"type":"webauthn.get","challenge":"CLIENTDATA-secret-0123456789"}`),
		"challenge":          []byte("CHALLENGE-bytes-0123456789-abcdef"),
		"host line":          []byte("HOST-LINE: the host said this much"),
	}
	r.inner.nonce = secrets["challenge"]
	r.inner.decideRes = seatapp.DecideResult{State: "approved", Line: string(secrets["host line"])}
	ch, err := r.tap(g, true)
	if err != nil {
		t.Fatal(err)
	}
	q := r.sendReq(ch)
	q.Signature, q.AuthenticatorData, q.ClientDataJSON = secrets["signature"], secrets["authenticator data"], secrets["client data"]
	if _, err := r.g.Decide(context.Background(), q); err != nil {
		t.Fatal(err)
	}
	r.g.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActLock, Principal: "desk:owner"})
	file := string(readJournal(t, r.dir))
	for name, b := range secrets {
		for form, enc := range map[string]string{
			"raw": string(b), "base64": base64.StdEncoding.EncodeToString(b), "base64 without padding": base64.RawStdEncoding.EncodeToString(b),
			"base64url": base64.URLEncoding.EncodeToString(b), "base64url without padding": base64.RawURLEncoding.EncodeToString(b),
			"hex": hex.EncodeToString(b),
		} {
			// Padding may legitimately be a part of another base64 run, so look for the
			// body without it, from the first characters.
			if strings.Contains(file, strings.TrimRight(enc, "=")) {
				t.Errorf("the %s is in the file in %s form", name, form)
			}
		}
	}
	// A shift of the base64 alignment is not caught by the whole-run search, so look for
	// the plain words too.
	for _, w := range []string{"SIGNATURE", "AUTHDATA", "CLIENTDATA", "CHALLENGE", "HOST-LINE", "webauthn"} {
		if strings.Contains(file, w) {
			t.Errorf("%q is in the file", w)
		}
	}
	for _, rec := range r.records() {
		for k := range rec {
			switch k {
			case "signature", "authenticator_data", "client_data", "challenge", "nonce", "line", "token", "code_word":
				t.Errorf("a record has a %s member", k)
			}
		}
	}
}

func testControlPortPassesThrough(t *testing.T) {
	g := golden(t, controlcard.KindWindow)
	r := newRig(t)
	// The guard is a control port, offered as the inner port is.
	var gd seatapp.Daemon = r.g
	c, ok := gd.(seatapp.Control)
	if !ok {
		t.Fatal("the guard is not a seatapp.Control")
	}
	if !c.ControlOffered() {
		t.Error("ControlOffered is false over an offering port")
	}
	r.inner.offered = false
	if c.ControlOffered() {
		t.Error("ControlOffered is true over a port that does not offer")
	}
	r.inner.offered = true
	// Not offered over a port that has no control.
	bare := newGuardedDaemon(r.inner.innerPort, stateDir(t), nil)
	var bd seatapp.Daemon = bare
	bc, ok := bd.(seatapp.Control)
	if !ok || bc.ControlOffered() {
		t.Errorf("a guard over a port with no control: offered %v", ok && bc.ControlOffered())
	}
	if _, err := bc.ControlState(context.Background()); !errors.Is(err, seatapp.ErrNotOffered) {
		t.Errorf("state over no control: %v", err)
	}
	if _, err := bc.ControlCard(context.Background(), g.card.ID); !errors.Is(err, seatapp.ErrNotOffered) {
		t.Errorf("card over no control: %v", err)
	}
	if _, err := bc.ControlAct(context.Background(), seatapp.ControlActRequest{}); !errors.Is(err, seatapp.ErrNotOffered) {
		t.Errorf("act over no control: %v", err)
	}
	// State, card and act reach the inner port while decisions are inhibited.
	os.WriteFile(filepath.Join(r.g.dir, decisionguard.GuardFile), nil, 0o644)
	if _, err := c.ControlState(context.Background()); err != nil {
		t.Errorf("state: %v", err)
	}
	if cc, err := c.ControlCard(context.Background(), g.card.ID); err != nil || cc.ID != g.card.ID {
		t.Errorf("card: %+v %v", cc, err)
	}
	if _, err := c.ControlAct(context.Background(), seatapp.ControlActRequest{Act: seatapp.ControlActLock, Principal: "desk:owner"}); err != nil {
		t.Errorf("act: %v", err)
	}
	if len(r.inner.reads) != 2 || len(r.inner.acts) != 1 {
		t.Errorf("the inner port saw reads %v and %d acts", r.inner.reads, len(r.inner.acts))
	}
	// The other optional ports pass through with a journal attached: a port
	// that has them is asked, and one that has not is told it is not offered.
	var _ seatapp.ChallengeDropper = r.g
	r.g.DropChallenge("0123456789abcdef")
	if _, _, dropped := r.inner.counts(); !contains(dropped, "0123456789abcdef") {
		t.Errorf("DropChallenge did not reach the inner port: %v", dropped)
	}
	if _, err := r.g.Genesis(context.Background(), seatapp.GenesisCall{}); !errors.Is(err, seatapp.ErrNotOffered) {
		t.Errorf("Genesis over a port without it: %v", err)
	}
	if _, err := r.g.Chat(context.Background(), seatapp.ChatCall{}); !errors.Is(err, seatapp.ErrNotOffered) || r.g.ChatOffered() {
		t.Errorf("Chat over a port without it: %v", err)
	}
	if r.g.Watch().Watching || r.g.WatchChanged() != nil || r.g.ChatHint().Live || r.g.ChatHintChanged() != nil {
		t.Error("the watch and the chat hint are not off over a port without them")
	}
	full := &everyPort{fakeControl: r.inner, ch: make(chan struct{})}
	r.inner = full.fakeControl
	r.g = newGuardedDaemon(full, stateDir(t), nil).withControlJournal(r.hook)
	if v, err := r.g.Genesis(context.Background(), seatapp.GenesisCall{}); err != nil || v.State != seatapp.GenesisStateThreads || full.gen != 1 {
		t.Errorf("Genesis: %+v %v %d", v, err, full.gen)
	}
	if v, err := r.g.Chat(context.Background(), seatapp.ChatCall{Verb: "leads"}); err != nil || v.State != "leads" || !r.g.ChatOffered() {
		t.Errorf("Chat: %+v %v", v, err)
	}
	if !r.g.Watch().Watching || r.g.WatchChanged() != full.ch || !r.g.ChatHint().Live || r.g.ChatHintChanged() != full.ch {
		t.Error("the watch and the chat hint were not passed through")
	}
	if !r.g.ControlOffered() {
		t.Error("the control port is no longer offered behind the other ports")
	}
}

// everyPort is a link with every optional port the app asks for.
type everyPort struct {
	*fakeControl
	gen int
	ch  chan struct{}
}

func (p *everyPort) Genesis(context.Context, seatapp.GenesisCall) (seatapp.GenesisView, error) {
	p.gen++
	return seatapp.GenesisView{State: seatapp.GenesisStateThreads, Threads: []seatapp.GenesisThread{}}, nil
}
func (p *everyPort) ChatOffered() bool { return true }
func (p *everyPort) Chat(_ context.Context, c seatapp.ChatCall) (seatapp.ChatView, error) {
	return seatapp.ChatView{State: c.Verb}, nil
}
func (p *everyPort) Watch() seatlink.WatchState {
	return seatlink.WatchState{Watching: true, Version: "v"}
}
func (p *everyPort) WatchChanged() <-chan struct{}    { return p.ch }
func (p *everyPort) ChatHint() seatapp.ChatHint       { return seatapp.ChatHint{Live: true, Cursor: 9} }
func (p *everyPort) ChatHintChanged() <-chan struct{} { return p.ch }

func removalCard(t *testing.T, target string) goldenCard {
	t.Helper()
	g := golden(t, controlcard.KindUnlock)
	g.card.Kind, g.card.RemoveKeyID = controlcard.KindKeyRemove, target
	g.card.Desk, g.card.Unlock = controlcard.Desk{}, nil
	b, err := controlcard.Encode(g.card)
	if err != nil {
		t.Fatal(err)
	}
	return goldenCard{kind: g.card.Kind, card: g.card, bytes: b, sha: record.Digest(b)}
}

func TestKeyRemovalThroughSeatJournal(t *testing.T) {
	for _, decision := range []string{record.DecisionApprove, record.DecisionDeny} {
		t.Run(decision, func(t *testing.T) {
			r := newRig(t)
			const target = "1234567890abcdef"
			g := removalCard(t, target)
			r.inner.actRes.Card = g.card.ID
			act := seatapp.ControlActRequest{Act: seatapp.ControlActKeyRemove, RemoveKeyID: target, Credential: testKeyID}
			if _, err := r.g.ControlAct(context.Background(), act); err != nil {
				t.Fatal(err)
			}
			r.inner.decideRes.State = "approved"
			if decision == record.DecisionDeny {
				r.inner.decideRes.State = "denied"
			}
			if _, err := r.decide(g, decision == record.DecisionApprove); err != nil {
				t.Fatal(err)
			}
			if _, relayed, _ := r.inner.counts(); relayed != 1 {
				t.Fatal("decision did not reach the link")
			}
			if err := r.j.Close(); err != nil {
				t.Fatal(err)
			}
			j := mustOpen(t, r.dir, journalOptions{})
			if j.st.acts != 1 || j.st.approves+j.st.denies != 1 || len(j.uncertainSeqs()) != 0 {
				t.Fatalf("replayed chain: %+v", j.st)
			}
			recs := r.records()
			if len(recs) != 4 {
				t.Fatalf("got %d records", len(recs))
			}
			a, d, o := recs[1], recs[2], recs[3]
			if a["act"] != act.Act || a["remove_key_id"] != target || a["principal"] != "" || a["card_id"] != g.card.ID || a["result"] != jrReported ||
				d["card_kind"] != g.card.Kind || d["card_sha256"] != g.sha || d["decision"] != decision || d["key_id"] != testKeyID ||
				o["ref"] != d["seq"] || o["state"] != r.inner.decideRes.State {
				t.Fatalf("unexpected removal records: %v", recs)
			}
		})
	}
}

func TestRemovalTargetUnavailableJournalReplay(t *testing.T) {
	r := newRig(t)
	r.inner.actErr = seatapp.ErrRemovalTargetUnavailable
	const target = "fedcba9876543210"
	req := seatapp.ControlActRequest{Act: seatapp.ControlActKeyRemove, RemoveKeyID: target, Credential: testKeyID}
	if _, err := r.g.ControlAct(t.Context(), req); !errors.Is(err, seatapp.ErrControlStale) {
		t.Fatalf("removal refusal: %v", err)
	}
	r.j.Close()
	reopened := mustOpen(t, r.dir, journalOptions{})
	if reopened.st.acts != 1 {
		t.Fatalf("replayed %d acts", reopened.st.acts)
	}
	rec := r.records()[1]
	if rec["result"] != "refused" || rec["code"] != "removal-target-unavailable" || rec["remove_key_id"] != target {
		t.Fatalf("removal act: %v", rec)
	}
}
