package gatehost

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/seatgate"
)

// ccWord is an error of the control port that carries a gate word.
type ccWord string

func (w ccWord) Error() string    { return "control port refused" }
func (w ccWord) GateCode() string { return string(w) }

// ccPort is a fake control port: it records each call and answers with
// answer, or with a result of the verb asked.
type ccPort struct {
	mu     sync.Mutex
	calls  []ownerwire.SeatControlParams
	srcs   []ownerwire.Source
	gates  []ownerwire.Gate
	err    error
	answer func(ownerwire.SeatControlParams) ownerwire.SeatControlResult
}

func (f *ccPort) SeatControl(_ context.Context, src ownerwire.Source, g ownerwire.Gate, p ownerwire.SeatControlParams) (ownerwire.SeatControlResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, p)
	f.srcs = append(f.srcs, src)
	f.gates = append(f.gates, g)
	if f.err != nil {
		return ownerwire.SeatControlResult{}, f.err
	}
	if f.answer != nil {
		return f.answer(p), nil
	}
	return ccResult(p.Verb), nil
}

func (f *ccPort) n() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

const (
	ccCardID = "cc-0123456789abcdef0123456789abcdef"
	ccDigest = "5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d5d"
	ccTime   = "2026-11-28T10:42:07Z"
)

// ccResult is a result of each verb that its encoder takes.
func ccResult(verb string) ownerwire.SeatControlResult {
	r := ownerwire.SeatControlResult{Verb: verb}
	switch verb {
	case ownerwire.ControlVerbState:
		r.State = &ownerwire.SeatControlState{Desks: []ownerwire.ControlDesk{{Principal: "desk:owner", Account: "ataniq-desk-owner"}}}
	case ownerwire.ControlVerbShow:
		card := []byte(`{"id":"` + ccCardID + `"}`)
		r.Shown = &ownerwire.SeatControlShown{Card: card, SHA256: record.Digest(card), ExpiresAt: ccTime, State: "pending"}
	case ownerwire.ControlVerbAct:
		r.Acted = &ownerwire.SeatControlActed{}
	case ownerwire.ControlVerbChallenge:
		r.Challenge = &ownerwire.SeatControlChallenge{ChallengeID: anID, Challenge: make([]byte, 32), Nonce: make([]byte, 32), ExpiresAt: ccTime}
	case ownerwire.ControlVerbDecide:
		r.Decided = &ownerwire.SeatControlDecided{State: "approved", Line: "window opened for 1 lead"}
	case ownerwire.ControlVerbNotices:
		r.Notices = &ownerwire.SeatControlNotices{}
	}
	return r
}

// ccParams are params of each verb that the decoder takes.
func ccParams(t testing.TB, verb string) json.RawMessage {
	t.Helper()
	p := ownerwire.SeatControlParams{Verb: verb}
	switch verb {
	case ownerwire.ControlVerbShow:
		p.Card = ccCardID
	case ownerwire.ControlVerbAct:
		p.Act, p.Principal, p.Credential = ownerwire.ControlActLock, "desk:owner", "fedcba9876543210"
	case ownerwire.ControlVerbChallenge:
		p.Card, p.CardSHA256, p.Decision, p.Credential = ccCardID, ccDigest, "approve", "fedcba9876543210"
	case ownerwire.ControlVerbDecide:
		p.ChallengeID, p.Card, p.CardSHA256, p.Decision, p.Assertion = anID, ccCardID, ccDigest, "approve", anAssertion()
	case ownerwire.ControlVerbNotices:
		p.After = 3
	}
	b, err := ownerwire.EncodeSeatControlParams(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var ccVerbs = []string{ownerwire.ControlVerbState, ownerwire.ControlVerbShow, ownerwire.ControlVerbAct,
	ownerwire.ControlVerbChallenge, ownerwire.ControlVerbDecide, ownerwire.ControlVerbNotices}

// newCards makes a control handler with the control cards over port, the
// pairing and the login of a fake that is every port, on a hand-moved clock.
func newCards(t *testing.T, port ControlPort) (*Handler, *allPorts, *logBook) {
	t.Helper()
	a := newAllPorts()
	lb := &logBook{}
	h, err := NewControl(a, a, theGate, func(fp string) bool { return fp == seatFP || fp == secondFP }, lb.logf, WithControlCards(port))
	if err != nil {
		t.Fatal(err)
	}
	clk := &testClock{t: h.now()}
	h.now = clk.now
	return h, a, lb
}

func TestControlCards(t *testing.T) {
	t.Run("ServedWithPort", func(t *testing.T) {
		port := &ccPort{}
		h, a, _ := newCards(t, port)
		for _, verb := range ccVerbs {
			out, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, ccParams(t, verb))
			if err != nil {
				t.Fatalf("%s: %v", verb, err)
			}
			got, err := ownerwire.DecodeSeatControlResult(verb, out)
			if err != nil || got.Verb != verb {
				t.Fatalf("%s: %s %v", verb, out, err)
			}
		}
		if port.n() != len(ccVerbs) || a.calls() != 0 {
			t.Fatalf("port calls %d, other calls %d", port.n(), a.calls())
		}
		for i, p := range port.calls {
			if p.Verb != ccVerbs[i] {
				t.Errorf("call %d: %+v", i, p)
			}
			if src := port.srcs[i]; src != (ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: seatFP[:16]}) {
				t.Errorf("call %d: source %+v", i, src)
			}
			if port.gates[i] != theGate {
				t.Errorf("call %d: gate %+v", i, port.gates[i])
			}
		}
		// The decide reached the port with its envelope as sent.
		if d := port.calls[4]; d.ChallengeID != anID || d.Card != ccCardID || d.CardSHA256 != ccDigest || len(d.Assertion.Signature) == 0 {
			t.Errorf("decide %+v", d)
		}
		// The pairing and the login are still served beside it.
		for _, op := range ControlOperations() {
			if _, err := h.Handle(context.Background(), seat, op, controlParams(t, op)); err != nil {
				t.Errorf("%s: %v", op, err)
			}
		}
	})

	t.Run("CapsListControl", func(t *testing.T) {
		h, _, _ := newCards(t, &ccPort{})
		if got := h.Caps(); !slices.Equal(got, []string{"pair", "login", "control"}) {
			t.Fatalf("Caps %q", got)
		}
		if got := ControlCardCaps(); !slices.Equal(got, []string{"pair", "login", "control"}) {
			t.Fatalf("ControlCardCaps %q", got)
		}
		if got := ControlCardOperations(); !slices.Equal(got, []string{"seat.pair", "seat.login-challenge", "seat.login", "seat.control"}) {
			t.Fatalf("ControlCardOperations %q", got)
		}
		if got := ControlCaps(); !slices.Equal(got, []string{"pair", "login"}) {
			t.Fatalf("ControlCaps %q", got)
		}
		if got := ControlOperations(); slices.Contains(got, ownerwire.OpSeatControl) {
			t.Fatalf("ControlOperations %q", got)
		}
	})

	t.Run("NoControlWithoutPort", func(t *testing.T) {
		port := &ccPort{}
		a := newAllPorts()
		plain, err := NewControl(a, a, theGate, pinnedOnly, nil)
		if err != nil {
			t.Fatal(err)
		}
		nilPort, err := NewControl(a, a, theGate, pinnedOnly, nil, WithControlCards(nil))
		if err != nil {
			t.Fatal(err)
		}
		reads, err := New(a, pinnedOnly, nil)
		if err != nil {
			t.Fatal(err)
		}
		deciding, err := NewDeciding(a, a, theGate, pinnedOnly, nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, h := range map[string]*Handler{"NewControl": plain, "WithControlCards(nil)": nilPort, "New": reads, "NewDeciding": deciding} {
			if slices.Contains(h.Caps(), CapControl) {
				t.Errorf("%s lists %q", name, h.Caps())
			}
			for _, verb := range ccVerbs {
				if out, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, ccParams(t, verb)); out != nil || codeOfErr(err) != CodeUnknownOp {
					t.Errorf("%s %s: %s %v", name, verb, out, err)
				}
				h.bound = bound{}
			}
		}
		if port.n() != 0 || a.calls() != 0 {
			t.Errorf("calls %d, %d", port.n(), a.calls())
		}
	})

	t.Run("UnpinnedNoPortCall", func(t *testing.T) {
		port := &ccPort{}
		for _, peer := range []seatgate.Peer{{Fingerprint: otherFP}, {}, {Fingerprint: strings.ToUpper(seatFP)}} {
			h, _, lb := newCards(t, port)
			for _, verb := range ccVerbs {
				if out, err := h.Handle(context.Background(), peer, ownerwire.OpSeatControl, ccParams(t, verb)); out != nil || codeOfErr(err) != CodeNotPinned {
					t.Errorf("%q %s: %s %v", peer.Fingerprint, verb, out, err)
				}
			}
			for _, l := range lb.all() {
				if !strings.Contains(l, "seat.control refused not-pinned") {
					t.Errorf("log %q", l)
				}
			}
		}
		if port.n() != 0 {
			t.Errorf("the port was called %d times", port.n())
		}
	})

	t.Run("BadParamsNoPortCall", func(t *testing.T) {
		port := &ccPort{}
		h, _, lb := newCards(t, port)
		bad := []string{
			``, `{}`, `not json`, `{"verb":"state","x":1}`, `{"verb":"state","verb":"state"}`, `{"Verb":"state"}`,
			`{"verb":"grant"}`, `{"verb":"show","card":"ap-feature-x"}`, `{"verb":"act","act":"open","principal":"desk:owner"}`,
			`{"verb":"act","act":"close","principal":"desk:owner","epoch":0}`, `{"verb":"decide","challenge_id":"zz"}`,
			`{"verb":"notices","after":-1}`, `{"verb":"state","card":"` + ccCardID + `"}`,
		}
		for _, p := range bad {
			var params json.RawMessage
			if p != "" {
				params = json.RawMessage(p)
			}
			if out, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, params); out != nil || codeOfErr(err) != CodeBadParams {
				t.Errorf("%q: %s %v", p, out, err)
			}
		}
		if port.n() != 0 {
			t.Errorf("the port was called %d times", port.n())
		}
		// bad-params counts against the bound, for every verb: 16 of them
		// shut the peer out.
		for i := len(bad); i < RefusalBound; i++ {
			if _, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, json.RawMessage(`{"verb":"grant"}`)); codeOfErr(err) != CodeBadParams {
				t.Fatalf("bad params %d: %v", i, err)
			}
		}
		if out, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, ccParams(t, ownerwire.ControlVerbState)); codeOfErr(err) != CodeTooManyRefusals {
			t.Errorf("after %d bad params: %s %v", RefusalBound, out, err)
		}
		for _, l := range lb.all() {
			if strings.Contains(l, "ap-feature-x") || strings.Contains(l, "grant") {
				t.Errorf("a log line holds the params: %q", l)
			}
		}
	})

	t.Run("ControlWordsPassed", func(t *testing.T) {
		for _, tc := range []struct {
			err     error
			verb    string
			code    string
			counted bool
		}{
			{ccWord(ownerwire.CodeWindowChanged), ownerwire.ControlVerbAct, "window-changed", false},
			{ccWord(ownerwire.CodeNotLocked), ownerwire.ControlVerbAct, "not-locked", false},
			{ccWord(ownerwire.CodeUnknownDesk), ownerwire.ControlVerbAct, "unknown-desk", true},
			{fmtWrap(ccWord(ownerwire.CodeUnknownDesk)), ownerwire.ControlVerbAct, "unknown-desk", true},
			{&record.Error{Code: record.CodeApprovalVoid}, ownerwire.ControlVerbChallenge, "approval-void", false},
			{&record.Error{Code: record.CodeApprovalExpired}, ownerwire.ControlVerbDecide, "approval-expired", false},
			{&record.Error{Code: record.CodeBindingMismatch}, ownerwire.ControlVerbChallenge, "binding-mismatch", true},
			{&record.Error{Code: record.CodeDecisionInvalid}, ownerwire.ControlVerbChallenge, "decision-invalid", true},
			{ccWord(ownerwire.CodeChallengeStale), ownerwire.ControlVerbDecide, "challenge-stale", false},
			{ccWord(ownerwire.CodeChallengesFull), ownerwire.ControlVerbChallenge, "challenges-full", false},
			{ccWord(ownerwire.CodeKeyRevoked), ownerwire.ControlVerbDecide, "key-revoked", false},
			{ccWord(ownerwire.CodeKeyProbation), ownerwire.ControlVerbAct, "key-probation", false},
			{ccWord(ownerwire.CodeKeyProbation), ownerwire.ControlVerbChallenge, "key-probation", false},
			{ccWord(ownerwire.CodeClockBack), ownerwire.ControlVerbDecide, "clock-back", false},
			{ccWord(ownerwire.CodeKindRefused), ownerwire.ControlVerbChallenge, "kind-refused", false},
			{ccWord(CodeKeyUnknown), ownerwire.ControlVerbChallenge, "key-unknown", true},
			{ccWord(ownerwire.CodeAssertionInvalid), ownerwire.ControlVerbDecide, "assertion-invalid", true},
			{ccWord(CodeBadParams), ownerwire.ControlVerbDecide, "bad-params", true},
			{ccWord(ownerwire.CodeKeyRevoked), ownerwire.ControlVerbState, "key-revoked", false},
			{&record.Error{Code: record.CodeApprovalVoid}, ownerwire.ControlVerbShow, "approval-void", false},
			{ccWord(ownerwire.CodeOwnerRecovery), ownerwire.ControlVerbAct, "owner-recovery-needed", false},
			{ccWord(CodeKeysUnavailable), ownerwire.ControlVerbState, "keys-unavailable", false},
		} {
			port := &ccPort{err: tc.err}
			h, _, _ := newCards(t, port)
			// RefusalBound + 1 refusals: one that counts shuts the peer
			// out, one that does not never does.
			var last error
			for i := 0; i <= RefusalBound; i++ {
				_, last = h.Handle(context.Background(), seat, ownerwire.OpSeatControl, ccParams(t, tc.verb))
				if i < RefusalBound && codeOfErr(last) != tc.code {
					t.Fatalf("%s %s: try %d answered %v", tc.verb, tc.code, i, last)
				}
			}
			if shut := codeOfErr(last) == CodeTooManyRefusals; shut != tc.counted {
				t.Errorf("%s %s: counted %v, want %v", tc.verb, tc.code, shut, tc.counted)
			}
		}
	})

	t.Run("OtherWordsFailed", func(t *testing.T) {
		cases := map[string]*ccPort{
			"a word of another operation": {err: ccWord(ownerwire.CodeGenesisBusy)},
			"a word of none":              {err: ccWord("marker-word")},
			"an empty word":               {err: ccWord("")},
			"an error with no word":       {err: errors.New("marker cause")},
			"a refusal not passed on":     {err: &record.Error{Code: record.CodeOwnerAway}},
			"another verb's answer": {answer: func(ownerwire.SeatControlParams) ownerwire.SeatControlResult {
				return ccResult(ownerwire.ControlVerbAct)
			}},
			"an answer that does not encode": {answer: func(p ownerwire.SeatControlParams) ownerwire.SeatControlResult {
				return ownerwire.SeatControlResult{Verb: p.Verb, State: &ownerwire.SeatControlState{Desks: make([]ownerwire.ControlDesk, 9)}}
			}},
		}
		for name, port := range cases {
			h, _, lb := newCards(t, port)
			if out, err := h.Handle(context.Background(), seat, ownerwire.OpSeatControl, ccParams(t, ownerwire.ControlVerbState)); out != nil || codeOfErr(err) != CodeFailed {
				t.Errorf("%s: %s %v", name, out, err)
			}
			for _, l := range lb.all() {
				if strings.Contains(l, "marker-word") || strings.Contains(l, "genesis-busy") {
					t.Errorf("%s: the log names the word: %q", name, l)
				}
			}
		}
	})
}

// fmtWrap wraps err as a caller's error does.
func fmtWrap(err error) error { return errors.Join(errors.New("while acting"), err) }
