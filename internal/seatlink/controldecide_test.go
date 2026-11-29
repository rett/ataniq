package seatlink

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
)

// ctlEntry is a control challenge the fake desk drew.
type ctlEntry struct {
	card       string
	digest     string
	decision   string
	nonce      []byte
	challenge  []byte
	credential string
}

// decisionDesk is the daemon's side of the decisions of seat.control: the
// control challenge drawn with the daemon's own function and the assertion
// verified with the daemon's verifier, over the credentials of a fake desk
// that also serves the login.
type decisionDesk struct {
	desk    *controlDesk
	login   *fakeDesk
	entries map[string]ctlEntry
	decides []ctlDecide
	// tamperChallenge, when set, changes the answer to a challenge.
	tamperChallenge func(*ctlChallengeResult)
}

// verb answers the verbs of the decisions, with the control desk's lock held.
func (d *decisionDesk) verb(verb string, params json.RawMessage) (json.RawMessage, error) {
	switch verb {
	case ctlVerbChallenge:
		return d.challenge(params)
	case ctlVerbDecide:
		return d.decide(params)
	}
	return nil, seatgate.NewCodedError("bad-params")
}

// other answers the login, which the app's session needs.
func (d *decisionDesk) other(op string, params json.RawMessage) (json.RawMessage, error) {
	if op == OpLoginChallenge || op == OpLogin {
		return d.login.handle(context.Background(), seatgate.Peer{}, op, params)
	}
	return nil, seatgate.NewCodedError(codeUnknownOp)
}

func (d *decisionDesk) challenge(params json.RawMessage) (json.RawMessage, error) {
	var q ctlChallenge
	if seatgate.DecodeStrict(params, &q) != nil {
		return nil, seatgate.NewCodedError("bad-params")
	}
	h, ok := d.desk.cards[q.Card]
	if !ok {
		return nil, seatgate.NewCodedError(codeApprovalVoid)
	}
	if q.CardSHA256 != h.digest {
		return nil, seatgate.NewCodedError(codeBindingMismatch)
	}
	if _, revoked, ok := d.key(q.Credential); !ok || revoked {
		return nil, seatgate.NewCodedError(codeKeyUnknown)
	}
	card, err := controlcard.Decode(h.raw)
	if err != nil {
		return nil, seatgate.NewCodedError(codeDecisionInvalid)
	}
	nonce := make([]byte, 32)
	rand.Read(nonce)
	idb := make([]byte, 8)
	rand.Read(idb)
	ch, err := card.Challenge(d.desk.gate, q.Decision, nonce)
	if err != nil {
		return nil, seatgate.NewCodedError(codeDecisionInvalid)
	}
	id := hex.EncodeToString(idb)
	d.entries[id] = ctlEntry{card: q.Card, digest: q.CardSHA256, decision: q.Decision, nonce: nonce, challenge: ch, credential: q.Credential}
	res := ctlChallengeResult{ChallengeID: id, Challenge: append([]byte(nil), ch...), Nonce: nonce, ExpiresAt: record.FormatTime(time.Now().Add(5 * time.Minute))}
	if d.tamperChallenge != nil {
		d.tamperChallenge(&res)
	}
	return json.Marshal(res)
}

func (d *decisionDesk) key(display string) (credkind.Credential, bool, bool) {
	d.login.mu.Lock()
	defer d.login.mu.Unlock()
	for _, k := range d.login.keys {
		if DisplayID(k.CredentialID) == display {
			return k, d.login.revoked[string(k.CredentialID)], true
		}
	}
	return credkind.Credential{}, false, false
}

func (d *decisionDesk) decide(params json.RawMessage) (json.RawMessage, error) {
	var q ctlDecide
	if seatgate.DecodeStrict(params, &q) != nil {
		return nil, seatgate.NewCodedError("bad-params")
	}
	d.decides = append(d.decides, q)
	e, ok := d.entries[q.ChallengeID]
	delete(d.entries, q.ChallengeID)
	if !ok {
		return nil, seatgate.NewCodedError(ownerwire.CodeChallengeStale)
	}
	if e.card != q.Card || e.digest != q.CardSHA256 || e.decision != q.Decision {
		return nil, seatgate.NewCodedError(codeDecisionInvalid)
	}
	key, _, ok := d.key(e.credential)
	if !ok || !bytes.Equal(q.Assertion.CredentialID, key.CredentialID) {
		return nil, seatgate.NewCodedError(ownerwire.CodeAssertionInvalid)
	}
	// The assertion is over the control challenge, which a login's or a
	// decision's is not.
	if _, err := credkind.Verify(key, credkind.AssertionInput{
		CredentialID: q.Assertion.CredentialID, ClientDataJSON: q.Assertion.ClientDataJSON,
		AuthenticatorData: q.Assertion.AuthenticatorData, Signature: q.Assertion.Signature,
	}, credkind.Expect{Challenge: e.challenge, Origin: seatOrigin, RPID: seatRPID}); err != nil {
		return nil, seatgate.NewCodedError(ownerwire.CodeAssertionInvalid)
	}
	state := record.StateApproved
	if q.Decision == record.DecisionDeny {
		state = record.StateDenied
	}
	return json.Marshal(ctlDecideResult{State: string(state), Line: string(state) + " on the phone"})
}

// ctlPhoneRig is a control rig with a phone whose passkey the desk has paired.
type ctlPhoneRig struct {
	*ctlRig
	dd         *decisionDesk
	phone      *webauthntest.Authenticator
	credential string
}

func newPhoneCtlRig(t *testing.T, caps ...string) *ctlPhoneRig {
	t.Helper()
	r := newCtlRig(t, caps...)
	dd := &decisionDesk{desk: r.desk, login: newFakeDesk(r.desk.gate), entries: map[string]ctlEntry{}}
	phone, err := webauthntest.New(seatRPID, seatOrigin)
	if err != nil {
		t.Fatal(err)
	}
	dd.login.pair(t, phone)
	r.desk.mu.Lock()
	r.desk.verb, r.desk.other = dd.verb, dd.other
	r.desk.mu.Unlock()
	return &ctlPhoneRig{ctlRig: r, dd: dd, phone: phone, credential: DisplayID(phone.CredentialID)}
}

// request is a decision of the card shown, as the app builds it: read whole
// a second ago.
func (r *ctlPhoneRig) request(c seatapp.ControlCard, approve bool) seatapp.DecideChallengeRequest {
	return seatapp.DecideChallengeRequest{ID: c.ID, BindingSHA256: c.BindingSHA256, Approve: approve, Credential: r.credential,
		Reading: seatapp.Reading{Opened: r.now.Add(-time.Second), Whole: seatapp.AllWhole}, Now: r.now}
}

// sign makes the phone's assertion over a challenge, as the decide request.
func (r *ctlPhoneRig) sign(t *testing.T, ch seatapp.DecideChallenge) seatapp.DecideRequest {
	t.Helper()
	as, err := r.phone.Get(ch.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	return seatapp.DecideRequest{ChallengeID: ch.ID, Frame: ch.Frame, CredentialID: as.CredentialID,
		AuthenticatorData: as.AuthenticatorData, ClientDataJSON: as.ClientDataJSON, Signature: as.Signature}
}

func n4ApproveWithheld(t *testing.T) {
	{
		r := newPhoneCtlRig(t)
		r.hold(t, mkWindow(r.desk.gate), "pending")
		c := r.show(t, "cc-win-0001")
		ctx := context.Background()
		// A card the page showed whole is offered both ways.
		whole := r.link.Offer(c.ID, c.BindingSHA256, seatapp.Reading{Opened: r.now.Add(-time.Second), Whole: seatapp.AllWhole}, r.now)
		if !whole.Approve || !whole.Deny || whole.Inhibited {
			t.Errorf("offer of a whole card %+v", whole)
		}
		// A card with a part the page did not show whole is offered no
		// approve, whatever else is true of it, and a deny stays.
		cut := r.link.Offer(c.ID, c.BindingSHA256, seatapp.Reading{Opened: r.now.Add(-time.Second), Whole: seatapp.Whole{}}, r.now)
		if cut.Approve || !strings.Contains(cut.ApproveWhy, "too long to show whole") || !cut.Deny {
			t.Errorf("offer of a cut card %+v", cut)
		}
		// An approve of it is not sent, and a deny is.
		q := r.request(c, true)
		q.Reading.Whole = seatapp.Whole{}
		var na *seatapp.NotAllowedError
		if _, err := r.link.DecideChallenge(ctx, q); !errors.As(err, &na) || !strings.Contains(na.Reason, "too long to show whole") {
			t.Errorf("approve of a cut card: %v", err)
		}
		if v := r.desk.calls(); len(v) != 1 {
			t.Errorf("the gate was asked %v after a refused approve", v)
		}
		q.Approve = false
		if _, err := r.link.DecideChallenge(ctx, q); err != nil {
			t.Errorf("deny of a cut card: %v", err)
		}
		// Neither is offered for a card the link did not show, shown at
		// another binding, or past its time.
		for name, o := range map[string]seatapp.Offer{
			"unshown":   r.link.Offer("cc-other-0001", c.BindingSHA256, seatapp.Reading{Whole: seatapp.AllWhole}, r.now),
			"rebound":   r.link.Offer(c.ID, strings.Repeat("0", 64), seatapp.Reading{Whole: seatapp.AllWhole}, r.now),
			"no digest": r.link.Offer(c.ID, "", seatapp.Reading{Whole: seatapp.AllWhole}, r.now),
			"ended":     r.link.Offer(c.ID, c.BindingSHA256, seatapp.Reading{Whole: seatapp.AllWhole}, r.now.Add(time.Hour)),
		} {
			if o.Approve || o.Deny || o.ApproveWhy == "" || o.DenyWhy == "" {
				t.Errorf("%s: offer %+v", name, o)
			}
		}
		// A link that cannot decide (no pin, or a gate without "control")
		// offers neither.
		noPin, _ := dial(t, r.gate, r.seat)
		if o := noPin.Offer(c.ID, c.BindingSHA256, seatapp.Reading{Whole: seatapp.AllWhole}, r.now); o.Approve || o.Deny {
			t.Errorf("a link with no pin offers %+v", o)
		}
	}
}

// unlockDecision is the decision of the unlock card c the owner approves
// with the phone, and denies.
func unlockDecision(t *testing.T, r *ctlPhoneRig, c seatapp.ControlCard) {
	ctx := context.Background()
	// The owner approves it with the phone: the challenge the desk drew
	// over the card's digest is the one the link recomputed, the desk
	// verifies the assertion over it, and the card is decided.
	ch, err := r.link.DecideChallenge(ctx, r.request(c, true))
	if err != nil {
		t.Fatalf("challenge: %v", err)
	}
	if !ch.Frame.Approve || ch.Frame.ID != c.ID || ch.Frame.BindingSHA256 != c.BindingSHA256 || len(ch.Frame.SignedOff) != 0 || ch.Frame.Reason != "" {
		t.Errorf("frame %+v", ch.Frame)
	}
	if string(r.desk.wire[len(r.desk.wire)-1]) != `{"verb":"challenge","card":"cc-unlock-0001","card_sha256":"`+c.BindingSHA256+`","decision":"approve","credential":"`+r.credential+`"}` {
		t.Errorf("challenge params %s", r.desk.wire[len(r.desk.wire)-1])
	}
	req := r.sign(t, ch)
	out, err := r.link.Decide(ctx, req)
	if err != nil || out.State != "approved" || out.Held || !strings.Contains(out.Line, "approved") {
		t.Fatalf("decide: %+v %v", out, err)
	}
	if _, err := r.link.Decide(ctx, req); !errors.Is(err, seatapp.ErrChallengeStale) {
		t.Errorf("the same challenge again: %v", err)
	}
	// A deny is a decision of its own challenge.
	ch, err = r.link.DecideChallenge(ctx, r.request(c, false))
	if err != nil || ch.Frame.Approve {
		t.Fatalf("deny challenge: %+v %v", ch, err)
	}
	if out, err := r.link.Decide(ctx, r.sign(t, ch)); err != nil || out.State != "denied" {
		t.Errorf("deny: %+v %v", out, err)
	}
	// An assertion over a Qargi decision's or a login's challenge is no
	// control decision: the desk's verifier refuses it.
	ch, _ = r.link.DecideChallenge(ctx, r.request(c, true))
	other, err := ownerwire.LoginChallenge(r.desk.gate, bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	wrong := r.sign(t, seatapp.DecideChallenge{ID: ch.ID, Frame: ch.Frame, Challenge: other})
	if _, err := r.link.Decide(ctx, wrong); !errors.Is(err, seatapp.ErrAssertionRefused) {
		t.Errorf("an assertion over a login challenge: %v", err)
	}
}

// TestControlChallengeIsRecomputed: a challenge the daemon answers that is
// not the one the link computes from its pin, the card's digest, the
// decision and the daemon's nonce is never handed to the phone; nothing is
// asked of the phone, and the room kept for the decision is let go.
func TestControlChallengeIsRecomputed(t *testing.T) {
	r := newPhoneCtlRig(t)
	ctx := context.Background()
	r.hold(t, mkUnlock(r.desk.gate), "pending")
	c := r.show(t, "cc-unlock-0001")
	flip := func(res *ctlChallengeResult) { res.Challenge[0] ^= 1 }
	for name, tamper := range map[string]func(*ctlChallengeResult){
		"a flipped challenge":    flip,
		"another nonce":          func(res *ctlChallengeResult) { res.Nonce = bytes.Repeat([]byte{1}, 32) },
		"a challenge of a login": func(res *ctlChallengeResult) { res.Challenge, _ = ownerwire.LoginChallenge(r.desk.gate, res.Nonce) },
	} {
		t.Run(name, func(t *testing.T) {
			r.desk.mu.Lock()
			r.dd.tamperChallenge = tamper
			r.desk.mu.Unlock()
			if _, err := r.link.DecideChallenge(ctx, r.request(c, true)); !errors.Is(err, seatapp.ErrChallengeDiffers) {
				t.Errorf("%v", err)
			}
		})
	}
	for name, tamper := range map[string]func(*ctlChallengeResult){
		"an id that is not one": func(res *ctlChallengeResult) { res.ChallengeID = "zz" },
		"a time that is none":   func(res *ctlChallengeResult) { res.ExpiresAt = "later" },
	} {
		t.Run(name, func(t *testing.T) {
			r.desk.mu.Lock()
			r.dd.tamperChallenge = tamper
			r.desk.mu.Unlock()
			if _, err := r.link.DecideChallenge(ctx, r.request(c, true)); !errors.Is(err, errDecisionAnswer) {
				t.Errorf("%v", err)
			}
		})
	}
	r.desk.mu.Lock()
	r.dd.tamperChallenge = nil
	r.desk.mu.Unlock()
	// What the request names must be what the link showed.
	q := r.request(c, true)
	q.BindingSHA256 = strings.Repeat("1", 64)
	if _, err := r.link.DecideChallenge(ctx, q); !errors.Is(err, seatapp.ErrCardChanged) {
		t.Errorf("another binding: %v", err)
	}
	q = r.request(c, true)
	q.SignedOff = []int{0}
	if _, err := r.link.DecideChallenge(ctx, q); !errors.Is(err, errFrame) {
		t.Errorf("a sign-off: %v", err)
	}
	q = r.request(c, false)
	q.Reason = "no"
	if _, err := r.link.DecideChallenge(ctx, q); !errors.Is(err, errFrame) {
		t.Errorf("a reason: %v", err)
	}
	q = r.request(c, true)
	q.Credential = "xyz"
	if _, err := r.link.DecideChallenge(ctx, q); !errors.Is(err, errCredential) {
		t.Errorf("a credential that is none: %v", err)
	}
	q = r.request(c, true)
	q.Now = r.now.Add(time.Hour)
	var na *seatapp.NotAllowedError
	if _, err := r.link.DecideChallenge(ctx, q); !errors.As(err, &na) {
		t.Errorf("a card past its time: %v", err)
	}
	// A link with no pin cannot recompute, so it draws nothing.
	noPin, _ := dial(t, r.gate, r.seat)
	if _, err := noPin.DecideChallenge(ctx, r.request(c, true)); !errors.Is(err, errNoPin) {
		t.Errorf("a link with no pin: %v", err)
	}
}
