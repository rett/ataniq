package leaddaemon

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/seatapp"
	"ataniq/internal/seatgate"
	"ataniq/internal/seatlink"
)

// The tests of the decision of a control card (controlgate_decide_linux.go),
// and the one test that runs the seat's real link against the real gate.

// challenge asks the control challenge of a card, with the rig's credential.
func (r *cgRig) challenge(id, digest, decision string) (ownerwire.SeatControlChallenge, string) {
	r.t.Helper()
	return r.challengeAs(id, digest, decision, r.cred)
}

func (r *cgRig) challengeAs(id, digest, decision, cred string) (ownerwire.SeatControlChallenge, string) {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbChallenge, Card: id, CardSHA256: digest, Decision: decision, Credential: cred})
	if code != "" {
		return ownerwire.SeatControlChallenge{}, code
	}
	return *res.Challenge, ""
}

// cgSign has a phone sign a challenge.
func cgSign(t *testing.T, a *webauthntest.Authenticator, challenge []byte) ownerwire.Assertion {
	t.Helper()
	got, err := a.Get(challenge)
	if err != nil {
		t.Fatal(err)
	}
	return ownerwire.Assertion{CredentialID: got.CredentialID, AuthenticatorData: got.AuthenticatorData, ClientDataJSON: got.ClientDataJSON, Signature: got.Signature}
}

func (r *cgRig) decide(chID, id, digest, decision string, a ownerwire.Assertion) (ownerwire.SeatControlDecided, string) {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbDecide, ChallengeID: chID, Card: id, CardSHA256: digest, Decision: decision, Assertion: a})
	if code != "" {
		return ownerwire.SeatControlDecided{}, code
	}
	return *res.Decided, ""
}

// digest shows a card and returns its digest.
func (r *cgRig) digest(id string) string {
	r.t.Helper()
	s, code := r.show(id)
	if code != "" {
		r.t.Fatalf("show %s: %s", id, code)
	}
	return s.SHA256
}

// decideCard shows, challenges and decides a card with the rig's phone.
func (r *cgRig) decideCard(id, decision string) (ownerwire.SeatControlDecided, string) {
	r.t.Helper()
	d := r.digest(id)
	ch, code := r.challenge(id, d, decision)
	if code != "" {
		return ownerwire.SeatControlDecided{}, code
	}
	return r.decide(ch.ChallengeID, id, d, decision, cgSign(r.t, r.phone, ch.Challenge))
}

// cgVoidDesk is the desk with a Decide that voids: it injects a commit that
// the desk refuses, and calls nothing of the desk for it.
type cgVoidDesk struct {
	ControlDesk
	mu    sync.Mutex
	calls int
}

func (d *cgVoidDesk) DecideVerified(deskcontrol.RequestID, bool, deskcontrol.DecisionEvidence) (deskcontrol.Outcome, error) {
	d.mu.Lock()
	d.calls++
	d.mu.Unlock()
	return deskcontrol.Outcome{}, &deskcontrol.VoidError{Reason: deskcontrol.VoidConnection}
}

func init() {
	cgAfterWithdraw = func(t *testing.T, r *cgRig, id string) {
		t.Helper()
		if _, code := r.challenge(id, strings.Repeat("0", 64), "approve"); code != "approval-void" {
			t.Fatalf("a challenge of a withdrawn card: %s", code)
		}
	}

	// The challenge is the control challenge of the gate's instance, the
	// card, its digest, the decision and the daemon's nonce; the passkey's
	// assertion over it opens the window in the real desk.
	cgCase("ControlChallengeVerified", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools", "web")
		d := r.digest(ref.ID)
		ch, code := r.challenge(ref.ID, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		want, err := ownerwire.ControlChallenge(r.gateID.Fingerprint(), ref.ID, d, "approve", ch.Nonce)
		if err != nil || !bytes.Equal(want, ch.Challenge) || len(ch.Nonce) != ownerwire.NonceBytes {
			t.Fatalf("the challenge is not the control challenge: %v", err)
		}
		if got := r.auth.Store().Len(seatauth.KindDecision); got != 1 {
			t.Fatalf("the store holds %d decision challenges", got)
		}
		out, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge))
		if code != "" || out.State != "approved" || out.Line != "window opened for 2 leads" {
			t.Fatalf("decide: %+v %s", out, code)
		}
		w := r.desk.State(cgOwner).Window
		if w == nil || len(w.Targets) != 2 || w.Conn != conn {
			t.Fatalf("the window %+v", w)
		}
		if got := r.showState(ref.ID); got != "approved" {
			t.Fatalf("the card is %s", got)
		}
		evs := r.cardEvents()
		if last := evs[len(evs)-1]; last.Kind != CardApproved || last.Credential != r.cred || last.SHA256 != d {
			t.Fatalf("event %+v", last)
		}
		// The card was decided once: a second decision of it is void.
		ch2, code := r.challenge(ref.ID, d, "approve")
		if code != "approval-void" {
			t.Fatalf("a challenge of a decided card: %+v %s", ch2, code)
		}
	})

	// An assertion over a Qargi decision's challenge or a login's, made with
	// the entry's nonce, is refused, takes no effect, and burns the challenge.
	// The Qargi gate's decision operations are not served.
	cgCase("QargiAssertionRefused", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools")
		d := r.digest(ref.ID)
		instance := r.gateID.Fingerprint()
		for name, other := range map[string]func(nonce []byte) ([]byte, error){
			"decision": func(nonce []byte) ([]byte, error) {
				return ownerwire.DecisionChallenge(instance, ownerwire.DecisionFrame{ID: "ap-feature-x", BindingSHA256: d, Decision: "approve", SignedOff: []record.SignOff{}}, nonce)
			},
			"login": func(nonce []byte) ([]byte, error) { return ownerwire.LoginChallenge(instance, nonce) },
		} {
			ch, code := r.challenge(ref.ID, d, "approve")
			if code != "" {
				t.Fatal(code)
			}
			wrong, err := other(ch.Nonce)
			if err != nil {
				t.Fatal(err)
			}
			if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, wrong)); code != ownerwire.CodeAssertionInvalid {
				t.Fatalf("%s: %s", name, code)
			}
			if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != ownerwire.CodeChallengeStale {
				t.Fatalf("%s: the challenge was not burnt: %s", name, code)
			}
			if r.desk.State(cgOwner).Window != nil || r.showState(ref.ID) != "pending" {
				t.Fatalf("%s took effect", name)
			}
		}
		for _, op := range []string{ownerwire.OpSeatChallenge, ownerwire.OpSeatDecide} {
			_, err := r.h.Handle(context.Background(), seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, op, []byte(`{}`))
			var ce seatgate.CodedError
			if !errors.As(err, &ce) || ce.Code() != "unknown-op" {
				t.Fatalf("%s: %v", op, err)
			}
		}
	})

	// The login of the gate and the control challenges are drawn into the
	// one store of the seat's authentication, and the files of the control
	// gate import it.
	cgCase("ControlGateUsesSeatauth", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		if _, err := r.h.Handle(context.Background(), seatgate.Peer{Fingerprint: r.seatID.Fingerprint()}, ownerwire.OpSeatLoginChallenge, nil); err != nil {
			t.Fatal(err)
		}
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools")
		if _, code := r.challenge(ref.ID, r.digest(ref.ID), "deny"); code != "" {
			t.Fatal(code)
		}
		store := r.auth.Store()
		if store.Len(seatauth.KindLogin) != 1 || store.Len(seatauth.KindDecision) != 1 {
			t.Fatalf("login %d, decision %d", store.Len(seatauth.KindLogin), store.Len(seatauth.KindDecision))
		}
		if !slices.Contains(cgImports(t, cgControlFiles(t)), "ataniq/internal/approval/seatauth") {
			t.Fatal("the control gate does not import seatauth")
		}
	})

	// The seat's real link over a real gate server and a pipe: the state, a
	// card, a lock and an unlock, and the decision of a window card with the
	// phone. The seat takes every answer, and the window opens.
	cgCase("SeatLinkSpeaksTheGate", func(t *testing.T) {
		r := newCGRig(t)
		ln := newCGListener()
		ctx, cancel := context.WithCancel(context.Background())
		served := make(chan struct{})
		go func() {
			defer close(served)
			seatgate.Serve(ctx, ln, seatgate.ServerConfig{TLS: seatgate.ServerTLS(r.gateID, []string{r.seatID.Fingerprint()}),
				Caps: r.h.Caps(), Presence: r.svc.PeerUp}, r.h)
		}()
		t.Cleanup(func() { cancel(); <-served })
		dctx, dcancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dcancel()
		client, err := seatgate.Dial(dctx, "gate.example.invalid:7443", seatgate.ClientConfig{
			TLS: seatgate.ClientTLS(r.seatID, r.gateID.Fingerprint(), "gate.example.invalid"), Caps: seatlink.Caps(), Dial: ln.dial})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		link, err := seatlink.New(client, seatlink.WithGatePin(r.gateID.Fingerprint()))
		if err != nil {
			t.Fatal(err)
		}
		cgEventually(t, "the seat's presence", r.svc.Reachable)
		conn, _ := r.connect(cgOwner)
		info, ref := r.raise(cgOwner, conn, "tools", "web")

		st, err := link.ControlState(dctx)
		if err != nil || len(st.Desks) != 2 || len(st.Pending) != 1 || st.Pending[0].ID != ref.ID || st.Pending[0].Code != info.Code || len(st.Credentials) != 1 {
			t.Fatalf("state %+v %v", st, err)
		}
		card, err := link.ControlCard(dctx, ref.ID)
		if err != nil || card.Code != info.Code || card.Gate != r.gateID.Fingerprint() || card.Window == nil || len(card.Window.Leads) != 2 || card.Ended {
			t.Fatalf("card %+v %v", card, err)
		}
		if _, err := link.ControlAct(dctx, seatapp.ControlActRequest{Credential: r.cred, Act: seatapp.ControlActLock, Principal: cgOther.ClientID}); err != nil {
			t.Fatalf("lock: %v", err)
		}
		un, err := link.ControlAct(dctx, seatapp.ControlActRequest{Credential: r.cred, Act: seatapp.ControlActUnlock, Principal: cgOther.ClientID})
		if err != nil || !ownerwire.ValidControlCardID(un.Card) {
			t.Fatalf("unlock: %+v %v", un, err)
		}
		if uc, err := link.ControlCard(dctx, un.Card); err != nil || uc.Unlock == nil || !uc.Unlock.BrakeRestored || uc.Unlock.LockedBy != "seat" {
			t.Fatalf("the unlock card %+v %v", uc, err)
		}
		ch, err := link.DecideChallenge(dctx, seatapp.DecideChallengeRequest{ID: ref.ID, BindingSHA256: card.BindingSHA256, Approve: true,
			Credential: r.cred, Reading: seatapp.Reading{Opened: cgStart, Whole: seatapp.AllWhole}, Now: cgStart})
		if err != nil {
			t.Fatalf("challenge: %v", err)
		}
		as, err := r.phone.Get(ch.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		out, err := link.Decide(dctx, seatapp.DecideRequest{ChallengeID: ch.ID, Frame: ch.Frame, CredentialID: as.CredentialID,
			AuthenticatorData: as.AuthenticatorData, ClientDataJSON: as.ClientDataJSON, Signature: as.Signature})
		if err != nil || out.State != "approved" {
			t.Fatalf("decide: %+v %v", out, err)
		}
		if w := r.desk.State(cgOwner).Window; w == nil || len(w.Targets) != 2 {
			t.Fatalf("no window: %+v", w)
		}
	})

	// A commit the desk voids has no effect: the card is void, the answer is
	// approval-void and no window opens. Once with a desk that voids, once
	// with the real desk whose connection ended unseen.
	cgCase("DecisionVoidZeroEffects", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools")
		void := &cgVoidDesk{ControlDesk: r.desk}
		r.svc.cfg.Desk = void
		if _, code := r.decideCard(ref.ID, "approve"); code != "approval-void" {
			t.Fatalf("a voided commit: %s", code)
		}
		r.svc.cfg.Desk = r.desk
		if void.calls != 1 || r.desk.State(cgOwner).Window != nil || r.showState(ref.ID) != "void" {
			t.Fatalf("calls %d, window %+v, card %s", void.calls, r.desk.State(cgOwner).Window, r.showState(ref.ID))
		}
		evs := r.cardEvents()
		if last := evs[len(evs)-1]; last.Kind != CardVoid || last.Credential != r.cred {
			t.Fatalf("event %+v", last)
		}
		// The real desk: the connection ends while the service does not
		// hear of it.
		r2 := newCGRig(t)
		r2.seatUp()
		conn2, pe := r2.connect(cgOwner)
		_, ref2 := r2.raise(cgOwner, conn2, "tools")
		d := r2.digest(ref2.ID)
		ch, _ := r2.challenge(ref2.ID, d, "approve")
		r2.mu.Lock()
		r2.fanout = func(deskcontrol.Event) {}
		r2.mu.Unlock()
		pe.c.Close()
		cgEventually(t, "the end of the connection", func() bool { return !r2.desk.State(cgOwner).HasConn })
		if _, code := r2.decide(ch.ChallengeID, ref2.ID, d, "approve", cgSign(t, r2.phone, ch.Challenge)); code != "approval-void" {
			t.Fatalf("a commit on an ended connection: %s", code)
		}
		if r2.desk.State(cgOwner).Window != nil || r2.showState(ref2.ID) != "void" {
			t.Fatal("the void commit took effect")
		}
	})

	// A challenge is used once, and a frame changed between challenge and
	// decide is no frame of it.
	cgCase("ReplayedChallengeStale", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools")
		d := r.digest(ref.ID)
		ch, _ := r.challenge(ref.ID, d, "deny")
		a := cgSign(t, r.phone, ch.Challenge)
		if out, code := r.decide(ch.ChallengeID, ref.ID, d, "deny", a); code != "" || out.State != "denied" {
			t.Fatalf("deny: %+v %s", out, code)
		}
		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "deny", a); code != ownerwire.CodeChallengeStale {
			t.Fatalf("a replay: %s", code)
		}
		_, ref2 := r.raise(cgOwner, conn, "web")
		d2 := r.digest(ref2.ID)
		for name, change := range map[string]func(id, digest, decision *string){
			"the decision": func(_, _, decision *string) { *decision = "approve" },
			"the digest":   func(_, digest, _ *string) { *digest = strings.Repeat("1", 64) },
			"the card":     func(id, _, _ *string) { *id = ref.ID },
		} {
			ch, code := r.challenge(ref2.ID, d2, "deny")
			if code != "" {
				t.Fatal(code)
			}
			id, digest, decision := ref2.ID, d2, "deny"
			change(&id, &digest, &decision)
			if _, code := r.decide(ch.ChallengeID, id, digest, decision, cgSign(t, r.phone, ch.Challenge)); code != ownerwire.CodeChallengeStale {
				t.Fatalf("%s changed: %s", name, code)
			}
		}
		if r.showState(ref2.ID) != "pending" || r.desk.State(cgOwner).Pending == nil {
			t.Fatal("a stale decide took effect")
		}
	})

	// A revoked credential draws no challenge, and one revoked between the
	// challenge and the decide decides nothing.
	cgCase("RevokedKeyRefused", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		_, ref := r.raise(cgOwner, conn, "tools")
		d := r.digest(ref.ID)
		phone2, cred2 := r.pair(cgStart.Add(-time.Hour))
		ch, code := r.challengeAs(ref.ID, d, "approve", cred2)
		if code != "" {
			t.Fatal(code)
		}
		remove := r.removalCard(cred2)
		if got, code := r.decideCard(remove, "approve"); code != "" || got.State != cgApproved {
			t.Fatalf("signed removal %+v, %s", got, code)
		}

		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, phone2, ch.Challenge)); code != ownerwire.CodeKeyRevoked {
			t.Fatalf("revoked between challenge and decide: %s", code)
		}
		if _, code := r.challengeAs(ref.ID, d, "approve", cred2); code != ownerwire.CodeKeyRevoked {
			t.Fatalf("revoked before the challenge: %s", code)
		}
		if r.desk.State(cgOwner).Window != nil || r.showState(ref.ID) != "pending" {
			t.Fatal("a revoked key decided")
		}
		// The rig's own key still decides.
		if out, code := r.decideCard(ref.ID, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("%+v %s", out, code)
		}
	})

	// A card past its time draws no challenge, and a decision drawn before
	// it ran out commits nothing.
	cgCase("ExpiredCardRefused", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools")
		calls := 0
		ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), func(bool, controlcard.Decision, time.Time) error { calls++; return nil })
		if err != nil {
			t.Fatal(err)
		}
		d := r.digest(ref.ID)
		r.clk.advance(4 * time.Minute)
		ch, code := r.challenge(ref.ID, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		r.clk.advance(90 * time.Second)
		if got := r.showState(ref.ID); got != "expired" {
			t.Fatalf("the card is %s", got)
		}
		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", cgSign(t, r.phone, ch.Challenge)); code != "approval-expired" {
			t.Fatalf("a decision of an expired card: %s", code)
		}
		if _, code := r.challenge(ref.ID, d, "approve"); code != "approval-expired" {
			t.Fatalf("a challenge of an expired card: %s", code)
		}
		if calls != 0 {
			t.Fatal("the decider was called")
		}
	})

	// The unlock card: answered to the seat's act, denied it keeps the lock,
	// approved it unlocks and brings the brake back; a second act replaces
	// the card that waits; with nothing locked it is not-locked.
	cgCase("UnlockCardRestoresBrake", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		if _, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0); code != ownerwire.CodeNotLocked {
			t.Fatalf("an unlock of an open desk: %s", code)
		}
		r.counts.mu.Lock()
		r.counts.held = 3
		r.counts.mu.Unlock()
		if _, code := r.act(ownerwire.ControlActLock, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		if _, code := r.act(ownerwire.ControlActBrakeOff, cgOwner, 0); code != "" {
			t.Fatal(code)
		}
		id, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		if code != "" {
			t.Fatal(code)
		}
		shown, _ := r.show(id)
		card, err := controlcard.Decode(shown.Card)
		if err != nil || card.Kind != "unlock" || card.Desk.Conn != nil || card.Unlock.LockedBy != "seat" || card.Unlock.Held != 3 || !card.Unlock.BrakeRestored {
			t.Fatalf("card %+v %v", card, err)
		}
		if out, code := r.decideCard(id, "deny"); code != "" || out.State != "denied" {
			t.Fatalf("deny: %+v %s", out, code)
		}
		if st := r.desk.State(cgOwner); !st.Locked || !st.BrakeOff {
			t.Fatalf("a deny unlocked: %+v", st)
		}
		first, _ := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		second, _ := r.act(ownerwire.ControlActUnlock, cgOwner, 0)
		c1, _ := r.show(first)
		c2, _ := r.show(second)
		d1, _ := controlcard.Decode(c1.Card)
		d2, _ := controlcard.Decode(c2.Card)
		if first == second || c1.State != "withdrawn" || c2.State != "pending" || d1.Code == d2.Code {
			t.Fatalf("the second unlock: %s %s, codes %s %s", c1.State, c2.State, d1.Code, d2.Code)
		}
		if out, code := r.decideCard(second, "approve"); code != "" || out.State != "approved" {
			t.Fatalf("approve: %+v %s", out, code)
		}
		if st := r.desk.State(cgOwner); st.Locked || st.BrakeOff {
			t.Fatalf("still locked: %+v", st)
		}
		if _, code := r.act(ownerwire.ControlActUnlock, cgOwner, 0); code != ownerwire.CodeNotLocked {
			t.Fatalf("an unlock after the unlock: %s", code)
		}
	})

	cgCase("TruncatedStartSkills", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools")
		start := cgStartBlock()
		start.Skills = &controlcard.Skills{InstructionSHA256: strings.Repeat("a", 64), More: 1}
		for i := 0; i < controlcard.MaxSkillRows; i++ {
			start.Skills.Packs = append(start.Skills.Packs, controlcard.SkillPack{Name: fmt.Sprintf("pack-%02d", i), SHA256: strings.Repeat("b", 64)})
		}
		var decisions []bool
		ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, start, func(approve bool, _ controlcard.Decision, _ time.Time) error {
			decisions = append(decisions, approve)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		digest := r.digest(ref.ID)
		if _, code := r.challenge(ref.ID, digest, "approve"); code != "decision-invalid" {
			t.Fatalf("approval challenge: %q", code)
		}
		store := r.auth.Store()
		if store.Len(seatauth.KindDecision) != 0 {
			t.Fatal("approval challenge issued")
		}
		// Give the phone an otherwise valid outstanding approval challenge to
		// exercise commit independently of challenge issuance.
		nonce, err := store.DrawNonce(ownerwire.NonceBytes)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := ownerwire.ControlChallenge(r.gate.Instance, ref.ID, digest, "approve", nonce)
		if err != nil {
			t.Fatal(err)
		}
		e := &seatauth.Entry{Kind: seatauth.KindDecision, Session: r.seatID.Fingerprint()[:16], Nonce: nonce, Challenge: ch,
			Ends: cgStart.Add(time.Minute), EndsWall: cgStart.Add(time.Minute), Credential: r.cred, Subject: ref.ID}
		if err := store.Add(e, cgStart); err != nil {
			t.Fatal(err)
		}
		if _, code := r.decide(e.ID, ref.ID, digest, "approve", cgSign(t, r.phone, ch)); code != "decision-invalid" {
			t.Fatalf("signed approval: %q", code)
		}
		if len(decisions) != 0 || r.showState(ref.ID) != cgPending {
			t.Fatal("approval changed the pending card")
		}
		if out, code := r.decideCard(ref.ID, "deny"); code != "" || out.State != cgDenied || !slices.Equal(decisions, []bool{false}) {
			t.Fatalf("deny: %+v %s, decisions %v", out, code, decisions)
		}
	})

	// A start card's decision calls back its decider once, with the decision
	// member a launch record rests on; an error of the decider is a void.
	cgCase("StartCardDecides", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, epoch := r.openWindow(cgOwner, "tools")
		type call struct {
			approve bool
			d       controlcard.Decision
		}
		var calls []call
		var fail error
		decider := func(approve bool, d controlcard.Decision, _ time.Time) error {
			calls = append(calls, call{approve, d})
			return fail
		}
		for i, tc := range []struct {
			decision string
			fail     error
			state    string
			code     string
		}{
			{"approve", nil, "approved", ""},
			{"deny", nil, "denied", ""},
			{"approve", errors.New("the launch is refused"), "void", "approval-void"},
		} {
			fail = tc.fail
			ref, err := r.svc.RaiseStart(cgOwner, conn, epoch, cgNonce, cgStartBlock(), decider)
			if err != nil {
				t.Fatal(err)
			}
			d := r.digest(ref.ID)
			out, code := r.decideCard(ref.ID, tc.decision)
			if code != tc.code || (code == "" && out.State != tc.state) || r.showState(ref.ID) != tc.state {
				t.Fatalf("%s: %+v %s, card %s", tc.decision, out, code, r.showState(ref.ID))
			}
			if len(calls) != i+1 {
				t.Fatalf("the decider was called %d times", len(calls))
			}
			c := calls[i]
			if c.approve != (tc.decision == "approve") || c.d.Kind != controlcard.DecisionKindSeatStart || c.d.CardID != ref.ID ||
				c.d.CardSHA256 != d || c.d.DecidedAt != record.FormatTime(cgStart) {
				t.Fatalf("%s: the decider got %+v", tc.decision, c)
			}
		}
	})

	// No desk call is made under the service's mutex: raise, read, act and
	// decide while the desk reports events (a window expires at the first
	// call) end within a deadline.
	cgCase("DeskCallsOutsideTheLock", func(t *testing.T) {
		within := func(what string, f func()) {
			t.Helper()
			done := make(chan struct{})
			go func() { defer close(done); f() }()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatalf("%s did not end: a desk call under the service's mutex", what)
			}
		}
		// The renewal whose request runs out before the commit: the desk
		// withdraws it and reports, inside the commit's call.
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.openWindow(cgOwner, "tools")
		info, err := r.desk.RenewRequest(cgOwner, conn, deskcontrol.RenewRequest{Nonce: cgNonce})
		if err != nil {
			t.Fatal(err)
		}
		ref, err := r.svc.RaiseRequest(info)
		if err != nil {
			t.Fatal(err)
		}
		d := r.digest(ref.ID)
		r.clk.advance(deskcontrol.DefaultRequestTTL - 10*time.Second)
		// The card itself is kept from running out, so that the commit
		// reaches the desk.
		r.svc.mu.Lock()
		r.svc.cards[ref.ID].expires = r.clk.now().Add(time.Hour)
		r.svc.mu.Unlock()
		ch, code := r.challenge(ref.ID, d, "approve")
		if code != "" {
			t.Fatal(code)
		}
		a := cgSign(t, r.phone, ch.Challenge)
		r.clk.advance(20 * time.Second)
		within("a decide", func() {
			if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", a); code != "approval-void" {
				t.Errorf("the decide of an expired request: %s", code)
			}
		})
		// A read, an act and a raise whose first desk call expires a window.
		r2 := newCGRig(t)
		r2.seatUp()
		conn2, _ := r2.openWindow(cgOwner, "tools")
		r2.clk.advance(deskcontrol.DefaultIdleTimeout + time.Second)
		within("a read", func() { r2.state() })
		connO, _ := r2.openWindow(cgOther, "web")
		r2.clk.advance(deskcontrol.DefaultIdleTimeout + time.Second)
		within("an act", func() { r2.act(ownerwire.ControlActClose, cgOther, 1) })
		infoO := r2.request(cgOther, connO, "web")
		if _, err := r2.desk.Decide(infoO.ID, true); err != nil {
			t.Fatal(err)
		}
		info2 := r2.request(cgOwner, conn2, "tools")
		r2.clk.advance(deskcontrol.DefaultIdleTimeout + time.Second)
		within("a raise", func() {
			if _, err := r2.svc.RaiseRequest(info2); err != nil && !errors.Is(err, ErrRequestNotPending) {
				t.Errorf("raise: %v", err)
			}
		})
		// Many at once, while the desk reports.
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := range 20 {
					switch (i + j) % 4 {
					case 0:
						r2.state()
					case 1:
						r2.act(ownerwire.ControlActBrakeOff, cgOther, 0)
					case 2:
						r2.svc.Observe(deskcontrol.Event{Kind: deskcontrol.EventBrake, Principal: cgOwner, Target: "tools", At: cgStart})
					case 3:
						r2.call(ownerwire.SeatControlParams{Verb: ownerwire.ControlVerbNotices})
					}
				}
			}()
		}
		within("the reads and acts at once", wg.Wait)
	})

	// No log line and no card event holds a code, a nonce, a challenge or an
	// assertion's bytes.
	cgCase("NoSecretsInLogs", func(t *testing.T) {
		r := newCGRig(t)
		r.seatUp()
		conn, _ := r.connect(cgOwner)
		info, ref := r.raise(cgOwner, conn, "tools")
		d := r.digest(ref.ID)
		ch, _ := r.challenge(ref.ID, d, "approve")
		a := cgSign(t, r.phone, ch.Challenge)
		bad := a
		bad.Signature = bytes.Repeat([]byte{0x30}, 8)
		r.decide(ch.ChallengeID, ref.ID, d, "approve", bad)
		ch, _ = r.challenge(ref.ID, d, "approve")
		a = cgSign(t, r.phone, ch.Challenge)
		if _, code := r.decide(ch.ChallengeID, ref.ID, d, "approve", a); code != "" {
			t.Fatal(code)
		}
		secrets := []string{info.Code, cgNonce, info.Nonce}
		for _, b := range [][]byte{ch.Nonce, ch.Challenge, a.Signature, a.ClientDataJSON, a.AuthenticatorData} {
			secrets = append(secrets, hex.EncodeToString(b), base64.StdEncoding.EncodeToString(b), string(b))
		}
		var texts []string
		texts = append(texts, r.logLines()...)
		for _, e := range r.cardEvents() {
			texts = append(texts, fmt.Sprintf("%+v", e))
		}
		if len(texts) < 3 {
			t.Fatalf("too few lines to judge: %q", texts)
		}
		for _, line := range texts {
			for _, s := range secrets {
				if len(s) >= 6 && strings.Contains(line, s) {
					t.Errorf("%q holds a secret", line)
				}
			}
		}
	})
}

func TestOwnerKeyRemovalDecision(t *testing.T) {
	r := newCGRig(t)
	id := r.removalCard(r.cred)
	digest := r.digest(id)
	challenge, code := r.challenge(id, digest, "approve")
	if code != "" {
		t.Fatal(code)
	}
	other, err := ownerwire.ControlChallenge(r.gate.Instance, id, digest, "approve", challenge.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(other, challenge.Challenge) {
		t.Fatal("ordinary control domain reused")
	}
	if _, code = r.decide(challenge.ChallengeID, id, digest, "approve", cgSign(t, r.phone, other)); code != "assertion-invalid" {
		t.Fatalf("control-domain assertion: %s", code)
	}
	if res, code := r.decideCard(id, "deny"); code != "" || res.State != cgDenied {
		t.Fatalf("deny %+v %s", res, code)
	}
	if keys, err := r.keys.EnrollmentKeys(); err != nil || len(keys) != 1 || keys[0].Revoked {
		t.Fatalf("after deny: %+v %v", keys, err)
	}

	// Both removals must be eligible when requested. Only the change in
	// live count after the first decision should void the other card.
	_, second := r.pair(cgStart.Add(-seatkeys.NewFor))
	last := r.removalCard(r.cred)
	if res, code := r.decideCard(r.removalCard(second), "approve"); code != "" || res.State != cgApproved {
		t.Fatalf("remove other key: %+v %s", res, code)
	}
	if _, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: r.cred, RemoveKeyID: second}); code != "removal-target-unavailable" {
		t.Fatalf("live caller, revoked target: %s", code)
	}
	if _, code := r.decideCard(last, "approve"); code != "approval-void" {
		t.Fatalf("stale last-key warning: %s", code)
	}
	if res, code := r.decideCard(r.removalCard(r.cred), "approve"); code != "" || res.State != cgApproved {
		t.Fatalf("remove last: %+v %s", res, code)
	}
	if _, err := r.keys.EnrollmentKeys(); !errors.Is(err, seatkeys.ErrOwnerRecovery) {
		t.Fatalf("after removal: %v", err)
	}
	if _, code := r.act(ownerwire.ControlActLock, cgOwner, 0); code != ownerwire.CodeKeyRevoked {
		t.Fatalf("revoked caller in recovery: %s", code)
	}

}

func TestKeyRemovalProbationRequest(t *testing.T) {
	r := newCGRig(t)
	_, second := r.pair(cgStart)
	_, third := r.pair(cgStart)
	if _, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: r.cred, RemoveKeyID: r.cred}); code != "key-probation" {
		t.Fatalf("leaving only probationary keys: %s", code)
	}
	if len(r.acts) != 0 || len(r.cardEvents()) != 0 || len(r.state().Pending) != 0 {
		t.Fatal("refused removal recorded an act or raised a card")
	}
	// A probationary key can still request removal of another new key.
	if _, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: second, RemoveKeyID: third}); code != "" {
		t.Fatalf("leaving the first key: %s", code)
	}
	// Once the first key is gone, a clock step back into probation
	// must not give its exemption to the oldest remaining key.
	r.clk.advance(seatkeys.NewFor)
	if res, code := r.decideCard(r.removalCard(r.cred), "approve"); code != "" || res.State != cgApproved {
		t.Fatalf("remove first at the boundary: %+v %s", res, code)
	}
	r.clk.advance(-time.Second)
	if _, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: second, RemoveKeyID: third}); code != "key-probation" {
		t.Fatalf("leaving the second key after a clock step: %s", code)
	}
}

func TestKeyRemovalAndKeyAddProbationChallenge(t *testing.T) {
	r := newCGRig(t)
	// Set the clock to the first credential's pairing time. Both keys
	// are brand new, but the enrollment's first may approve immediately.
	keys, err := r.keys.EnrollmentKeys()
	if err != nil {
		t.Fatal(err)
	}
	now := keys[0].PairedAt
	r.clk.advance(now.Sub(r.clk.now()))
	phone, second := r.pair(now)
	remove := r.removalCard(second)

	// The daemon has no add ceremony yet. Publish a canonical add card
	// directly to exercise the same challenge path as a removal.
	expires := now.Add(5 * time.Minute)
	add := controlcard.Card{Schema: controlcard.Schema, Kind: controlcard.KindKeyAdd, ID: "cc-add", Code: "P8A-6HJ",
		Home: controlcard.Home{Name: cgHome, Gate: r.gate.Instance}, Requested: record.FormatTime(now), SeatKeys: 2,
		AddKey: &controlcard.AddKey{Principal: "seat-1", ID: strings.Repeat("ab", 8), CredentialSHA256: strings.Repeat("ab", 32),
			KeySHA256: strings.Repeat("cd", 32), Words: strings.Fields(cgWords), Kind: "passkey",
			AAGUID: "00112233-4455-6677-8899-aabbccddeeff", Expires: record.FormatTime(expires)}}
	if _, err := r.svc.store(&heldCard{asked: now, expires: expires}, add, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{remove, add.ID} {
		d := r.digest(id)
		before := r.auth.Store().Len(seatauth.KindDecision)
		if _, code := r.challengeAs(id, d, "approve", second); code != "key-probation" {
			t.Fatalf("%s approve: %s", id, code)
		}
		if r.auth.Store().Len(seatauth.KindDecision) != before {
			t.Fatalf("%s stored a refused challenge", id)
		}
		if _, code := r.challenge(id, d, "approve"); code != "" {
			t.Fatalf("%s first key: %s", id, code)
		}
		ch, code := r.challengeAs(id, d, "deny", second)
		if code != "" {
			t.Fatalf("%s deny: %s", id, code)
		}
		if id == remove {
			if res, code := r.decide(ch.ChallengeID, id, d, "deny", cgSign(t, phone, ch.Challenge)); code != "" || res.State != cgDenied {
				t.Fatalf("signed denial: %+v %s", res, code)
			}
		}
	}
}

type cgRefuseRemoval struct {
	*seatkeys.KeyFile
	err error
}

func (k cgRefuseRemoval) RemoveOwnerKey(string, string, string, int, time.Time) error {
	return k.err
}

func TestKeyRemovalApplyRefusal(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{seatkeys.ErrProbation, "key-probation"},
		{seatkeys.ErrClockBack, "clock-back"},
		{seatkeys.ErrKeyUnknown, "approval-void"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			r := newCGRig(t)
			id := r.removalCard(r.cred)
			// Inject at apply only. A real removal has no clock floor.
			r.svc.cfg.Keys = cgRefuseRemoval{r.keys, fmt.Errorf("apply: %w", tc.err)}
			if _, code := r.decideCard(id, "approve"); code != tc.want {
				t.Fatalf("got %q, want %q", code, tc.want)
			}
			if state := r.showState(id); state != cgVoid {
				t.Fatalf("card ended %s", state)
			}
		})
	}
}

func (r *cgRig) removalCard(target string) string {
	r.t.Helper()
	res, code := r.call(ownerwire.SeatControlParams{Verb: "act", Act: "key-remove", Credential: r.cred, RemoveKeyID: target})
	if code != "" {
		r.t.Fatal(code)
	}
	return res.Acted.Card
}

type cgBeforeDecision struct {
	ControlDesk
	before func()
}

func (d cgBeforeDecision) DecideVerified(id deskcontrol.RequestID, approve bool, e deskcontrol.DecisionEvidence) (deskcontrol.Outcome, error) {
	d.before()
	return d.ControlDesk.DecideVerified(id, approve, e)
}

// Observe the verified removal assertion before it enters commit.
type cgCounterSignal struct {
	*seatkeys.KeyFile
	verified chan struct{}
}

func (k cgCounterSignal) RaiseCounter(id string, count uint32, at time.Time) error {
	err := k.KeyFile.RaiseCounter(id, count, at)
	close(k.verified)
	return err
}

func TestSignedRemovalAfterWindowDecision(t *testing.T) {
	r := newCGRig(t)
	signal := cgCounterSignal{r.keys, make(chan struct{})}
	auth, err := seatauth.New(seatauth.Config{Keys: signal, Now: func() (time.Time, time.Time) { n := r.clk.now(); return n, n }})
	if err != nil {
		t.Fatal(err)
	}
	r.svc.cfg.Auth = auth
	r.seatUp()
	conn, _ := r.connect(cgOwner)
	_, window := r.raise(cgOwner, conn, "tools")
	// Use a separate signing key for removal so only its assertion
	// advances a counter. Remove the key signing the window decision.
	signer, second := r.pair(cgStart.Add(-seatkeys.NewFor))
	signer.CounterStep = 1
	removal := r.removalCard(r.cred)
	digest := r.digest(removal)
	ch, code := r.challengeAs(removal, digest, "approve", second)
	if code != "" {
		t.Fatal(code)
	}
	sig := cgSign(t, signer, ch.Challenge)
	removed := make(chan string, 1)
	r.svc.cfg.Desk = cgBeforeDecision{r.desk, func() {
		if r.svc.authority.TryLock() {
			r.svc.authority.Unlock()
			t.Fatal("window decision lost the removal lock before its effect")
		}
		go func() {
			res, code := r.decide(ch.ChallengeID, removal, digest, "approve", sig)
			if code != "" {
				removed <- code
			} else {
				removed <- res.State
			}
		}()
		select {
		case <-signal.verified:
		case result := <-removed:
			t.Fatalf("removal returned before verification: %s", result)
		case <-time.After(5 * time.Second):
			t.Fatal("removal did not reach verification")
		}
		keys, err := r.keys.Keys()
		if err != nil || len(keys) != 2 || keys[0].Revoked {
			t.Fatalf("removal overtook the window decision: %+v %v", keys, err)
		}
	}}
	if got, code := r.decideCard(window.ID, "approve"); code != "" || got.State != cgApproved {
		t.Fatalf("window decision %+v %s", got, code)
	}
	if got := <-removed; got != cgApproved {
		t.Fatalf("signed removal: %s", got)
	}
	keys, err := r.keys.EnrollmentKeys()
	if err != nil || len(keys) != 2 || keys[0].ID != r.cred || !keys[0].Revoked || keys[1].Revoked || r.desk.State(cgOwner).Window == nil {
		t.Fatalf("final keys %+v, %v, window %+v", keys, err, r.desk.State(cgOwner).Window)
	}
}
