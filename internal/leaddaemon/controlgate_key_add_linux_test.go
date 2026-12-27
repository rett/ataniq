package leaddaemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

const addPrincipal = "seat-owner"

func addPhone(t *testing.T) *webauthntest.Authenticator {
	t.Helper()
	a, err := webauthntest.New(cgRPID, cgOrigin)
	if err != nil {
		t.Fatal(err)
	}
	a.Flags |= webauthntest.FlagBE | webauthntest.FlagBS
	a.AAGUID[0], a.SignCount = 1, 7
	return a
}

func addNamedOwner(t *testing.T, r *cgRig) *webauthntest.Authenticator {
	t.Helper()
	// Keep the rig's unbound credential too. Each card counts only its own keys.
	a := addPhone(t)
	if _, err := r.keys.AddKey(seatkeys.NewKey{Principal: addPrincipal, Kind: "passkey",
		BackupEligible: true, BackupState: true, AAGUID: a.AAGUID, Counter: a.SignCount,
		CredentialID: a.CredentialID, PublicKey: a.SPKI(), PairedAt: cgStart, Words: cgWords}); err != nil {
		t.Fatal(err)
	}
	return a
}

func addAdmin(t *testing.T, r *cgRig) (*Admin, *adRec) {
	t.Helper()
	addNamedOwner(t, r)
	rec := &adRec{}
	return adNew(t, adConfig(r, rec)), rec
}

func addCode(t *testing.T, s *Admin, replace bool, want string) string {
	t.Helper()
	var out AdminPairCodeResult
	word := adWord(adCall(t, s, AdminPairCode, AdminPairCodeParams{Add: true, Replace: replace}, &out))
	if word != want || (out.Code == "") != (want != "") {
		t.Fatalf("add code: word %q, want %q, empty code %v", word, want, out.Code == "")
	}
	return out.Code
}

func addPresent(r *cgRig, principal, code string, a *webauthntest.Authenticator) error {
	src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12", Principal: principal}
	_, err := (controlPairPort{r.svc}).PairPresent(context.Background(), src, ownerwire.SeatPairParams{
		Code: code, CredentialID: a.CredentialID, PublicKey: a.SPKI(), AuthenticatorData: a.RegistrationAuthData(), RPID: cgRPID,
	})
	return err
}

func addPending(t *testing.T, r *cgRig, s *Admin, principal string) (*webauthntest.Authenticator, AdminPairState) {
	t.Helper()
	a := addPhone(t)
	if err := addPresent(r, principal, addCode(t, s, false, ""), a); err != nil {
		t.Fatal(err)
	}
	st := adPairStatus(t, s)
	if st.Phase != AdminPhasePending || st.PendingID == "" {
		t.Fatalf("pending: %+v", st)
	}
	return a, st
}

func addConfirm(t *testing.T, s *Admin, id, want string) AdminPaired {
	t.Helper()
	var out AdminPaired
	word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: id}, &out))
	if word != want || (out.Card == "") != (want != "") {
		t.Fatalf("confirm: word %q, want %q, card %q", word, want, out.Card)
	}
	return out
}

func addJournal(t *testing.T, r *cgRig) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	j, err := controljournal.Create(dir, controljournal.Options{Now: r.clk.now, Rand: r.svc.cfg.Rand})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { j.Close() })
	r.svc.cfg.Journal = j.Event
	r.svc.cfg.NewestAt = j.NewestAt
	return dir
}

func TestKeyAddRaise(t *testing.T) {
	t.Run("unbound", func(t *testing.T) { testKeyAddRaise(t, "", addPrincipal, "this gate's owner") })
	t.Run("named", func(t *testing.T) { testKeyAddRaise(t, addPrincipal, "", addPrincipal) })
}

func testKeyAddRaise(t *testing.T, principal, other, label string) {
	r := newCGRig(t)
	s, rec := addAdmin(t, r)
	dir := addJournal(t, r)
	marker := filepath.Join(dir, "key-add.used")
	before, err := r.keys.EnrollmentKeys()
	if err != nil {
		t.Fatal(err)
	}
	a, st := addPending(t, r, s, principal)
	addConfirm(t, s, "wrong", AdminPairingChanged)
	addCode(t, s, false, AdminPairingOpen)
	svc := r.svc
	journal := svc.cfg.Journal
	svc.cfg.Journal = func(rc controljournal.Record) error {
		if svc.authority.TryLock() {
			svc.authority.Unlock()
			t.Error("authority released during raise")
		}
		if svc.pmu.TryLock() {
			svc.pmu.Unlock()
			t.Error("pairing lock released during raise")
		}
		svc.mu.Lock()
		h := svc.cards[rc.CardID]
		if h == nil || h.state != cgReserved || svc.waitingLocked() != 1 {
			t.Error("missing reservation")
		}
		svc.mu.Unlock()
		if _, err := svc.show(principal, rc.CardID); err == nil {
			t.Error("reservation shown")
		}
		if state, err := svc.state(principal); err != nil || len(state.Pending) != 0 {
			t.Errorf("reservation listed: %v %v", state.Pending, err)
		}
		_, err := svc.challenge(ownerwire.Source{Principal: principal}, r.gate,
			ownerwire.SeatControlParams{Card: rc.CardID, CardSHA256: rc.CardDigest})
		if code, _ := record.CodeOf(err); code != record.CodeApprovalVoid {
			t.Errorf("reservation challenge: %v", err)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) || len(r.cardEvs) != 0 {
			t.Error("marker or event before journal")
		}
		if err := journal(rc); err != nil {
			return err
		}
		if fi, err := os.Stat(marker); err != nil || fi.Size() != 0 || len(r.cardEvs) != 0 {
			t.Error("missing marker or early publication")
		}
		return nil
	}
	out := addConfirm(t, s, st.PendingID, "")
	if !strings.Contains(strings.Join(r.logs, "\n"), out.Card+" "+label) {
		t.Errorf("raise log missing owner %q: %v", label, r.logs)
	}
	addConfirm(t, s, st.PendingID, AdminPairingOpen)
	if adPairStatus(t, s).Phase != AdminPhaseCard || len(r.cardEvs) != 1 || r.cardEvs[0].Kind != CardRaised ||
		r.cardEvs[0].Card != out.Card || strings.Contains(rec.logText(), out.Code) {
		t.Fatalf("card handoff: %+v", r.cardEvs)
	}
	after, err := r.keys.EnrollmentKeys()
	if err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("raise changed keys: %v", err)
	}
	state, err := svc.state(principal)
	if err != nil || len(state.Pending) != 1 || state.Pending[0].ID != out.Card {
		t.Fatalf("pending cards: %+v %v", state.Pending, err)
	}
	if _, err := svc.show(other, out.Card); err == nil {
		t.Fatal("card visible to another principal")
	}
	shown, err := svc.show(principal, out.Card)
	if err != nil || shown.State != cgPending || shown.SHA256 != record.Digest(shown.Card) {
		t.Fatalf("show: %+v %v", shown, err)
	}
	card, err := controlcard.Decode(shown.Card)
	want := controlcard.AddKey{Principal: principal, ID: seatkeys.KeyDisplayID(a.CredentialID),
		CredentialSHA256: record.Digest(a.CredentialID), KeySHA256: record.Digest(a.SPKI()), Words: st.Words,
		Kind: st.Kind, AAGUID: seatauth.FormatAAGUID(a.AAGUID), BackupEligible: true, BackupState: true,
		Expires: record.FormatTime(cgStart.Add(5 * time.Minute))}
	if err != nil || card.Kind != controlcard.KindKeyAdd || card.ID != out.Card || card.Code != out.Code || state.Pending[0].Code != card.Code || card.SeatKeys != 1 ||
		card.Requested != record.FormatTime(cgStart) || !reflect.DeepEqual(card.AddKey, &want) ||
		out.ID != want.ID || out.Words != strings.Join(st.Words, " ") || out.Kind != want.Kind {
		t.Fatalf("card %+v, claim %+v, want %+v: %v", card, card.AddKey, want, err)
	}
	if k := svc.cards[out.Card].addKey; k == nil || k.Principal != principal || k.Counter != a.SignCount || !bytes.Equal(k.PublicKey, a.SPKI()) {
		t.Fatal("credential not held for the decision")
	}
	data, err := os.ReadFile(filepath.Join(dir, controljournal.FileName))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	if len(lines) != 4 { // header, run, raised and the empty tail
		t.Fatalf("unexpected journal length: %d", len(lines))
	}
	rc, err := controljournal.Decode(lines[2])
	if err != nil || rc.Kind != controljournal.KindKeyAdd || rc.Reason != "raised" || rc.CardID != out.Card ||
		rc.CardDigest != shown.SHA256 || rc.Principal != principal || rc.NewKeyID != want.ID ||
		rc.CredentialSHA256 != want.CredentialSHA256 || rc.KeySHA256 != want.KeySHA256 {
		t.Fatalf("raised: %+v %v", rc, err)
	}
}

func TestKeyAddDecisionPrincipal(t *testing.T) {
	for _, tc := range []struct{ name, principal, other string }{
		{"unbound", "", addPrincipal}, {"named", addPrincipal, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCGRig(t)
			phones := map[string]*webauthntest.Authenticator{"": r.phone, addPrincipal: addNamedOwner(t, r)}
			r.clk.advance(seatkeys.NewFor)
			s := adNew(t, adConfig(r, &adRec{}))
			_, st := addPending(t, r, s, tc.principal)
			id := addConfirm(t, s, st.PendingID, "").Card
			h := r.svc.cards[id]
			src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12", Principal: tc.principal}
			other := src
			other.Principal = tc.other
			p := ownerwire.SeatControlParams{Card: id, CardSHA256: h.digest, Decision: record.DecisionApprove,
				Credential: seatkeys.KeyDisplayID(phones[tc.other].CredentialID)}
			_, err := r.svc.challenge(other, r.gate, p)
			if code, _ := record.CodeOf(err); code != record.CodeApprovalVoid {
				t.Fatalf("other principal challenged the card: %v", err)
			}
			_, err = r.svc.commit(other, p, deskcontrol.DecisionEvidence{SeatKeyID: p.Credential})
			if code, _ := record.CodeOf(err); code != record.CodeApprovalVoid {
				t.Fatalf("other principal reached commit: %v", err)
			}
			// Even a signed answer to the owner's challenge cannot change source.
			phone := phones[tc.principal]
			p.Credential = seatkeys.KeyDisplayID(phone.CredentialID)
			ch, err := r.svc.challenge(src, r.gate, p)
			if err != nil {
				t.Fatal(err)
			}
			p.ChallengeID, p.Assertion = ch.ChallengeID, cgSign(t, phone, ch.Challenge)
			if _, err := r.svc.decide(other, r.gate, p); !errors.Is(err, seatauth.ErrChallengeStale) {
				t.Fatalf("decision with substituted principal: %v", err)
			}
			if h.state != cgPending || h.addKey == nil || len(r.acts) != 1 {
				t.Fatal("substitution changed the pending add")
			}
		})
	}
}

func TestKeyAddReplace(t *testing.T) {
	r := newCGRig(t)
	s, _ := addAdmin(t, r)
	_, st := addPending(t, r, s, addPrincipal)
	out := addConfirm(t, s, st.PendingID, "")
	h := r.svc.cards[out.Card]
	addCode(t, s, false, AdminPairingOpen)
	if _, word := adPairCode(t, s, false); word != AdminPairingOpen {
		t.Fatalf("plain code with pending card: %s", word)
	}
	if _, word := adPairCode(t, s, true); word != AdminSeatConfirmNeeded {
		t.Fatalf("plain replacement: %s", word)
	}
	if h.state != cgPending || h.addKey == nil || len(r.acts) != 1 || adPairStatus(t, s).Phase != AdminPhaseCard {
		t.Fatal("plain replacement altered the pending card")
	}
	h.state = cgDeciding
	addCode(t, s, true, AdminPairingOpen)
	addCode(t, s, false, AdminPairingOpen)
	if h.state != cgDeciding || len(r.acts) != 1 {
		t.Fatal("deciding card withdrawn")
	}
	h.state = cgPending
	journal := r.svc.cfg.Journal
	r.svc.cfg.Journal = func(rc controljournal.Record) error {
		if r.auth.PairStatus().Phase != seatauth.PairCard || h.state != cgWithdrawn || h.addKey != nil {
			t.Error("replacement started before withdrawal")
		}
		return journal(rc)
	}
	addCode(t, s, true, "")
	if len(r.acts) != 2 || r.acts[1].Kind != controljournal.KindKeyAdd || r.acts[1].Reason != cgWithdrawn ||
		r.acts[1].CardID != out.Card || adPairStatus(t, s).Phase != AdminPhaseWaiting {
		t.Fatalf("withdrawal: %+v", r.acts)
	}
}

func TestKeyAddReplaceAfterRevocation(t *testing.T) {
	for _, tc := range []struct {
		name, want string
	}{
		{"another owner", AdminSeatConfirmNeeded},
		{"last owner", AdminOwnerRecovery},
		{"deciding", AdminPairingOpen},
		{"withdrawal failed", AdminFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCGRig(t)
			dir := addJournal(t, r)
			if tc.name == "another owner" {
				addNamedOwner(t, r)
			}
			s, out := pendingAddCard(t, r, "")
			if err := r.keys.RevokeKeys([]string{r.cred}, cgStart); err != nil {
				t.Fatal(err)
			}
			if _, word := adPairCode(t, s, false); word != AdminPairingOpen {
				t.Fatalf("plain start: %s", word)
			}
			h := r.svc.cards[out.Card]
			if tc.name == "deciding" {
				h.state = cgDeciding
			}
			if tc.want == AdminFailed {
				r.svc.cfg.Journal = func(rc controljournal.Record) error {
					if rc.Reason != cgWithdrawn || rc.CardID != out.Card {
						t.Fatalf("unexpected record: %+v", rc)
					}
					return controljournal.ErrFull
				}
			}
			if got, word := adPairCode(t, s, true); word != tc.want || got.Code != "" {
				t.Fatalf("plain replacement: got %q, want %q", word, tc.want)
			}
			if tc.name == "deciding" {
				checkAddRecords(t, dir, out.Card, "raised")
				if h.state != cgDeciding || h.addKey == nil || adPairStatus(t, s).Phase != AdminPhaseCard {
					t.Fatal("recovery replacement disturbed a claimed add")
				}
				return
			}
			if tc.want == AdminSeatConfirmNeeded {
				checkAddRecords(t, dir, out.Card, "raised")
				if h.state != cgPending || h.addKey == nil {
					t.Fatal("withdrew while an owner was still enrolled")
				}
				return
			}
			if h.state != cgWithdrawn || h.addKey != nil {
				t.Fatal("pending add survived owner recovery")
			}
			if tc.want == AdminFailed {
				checkAddRecords(t, dir, out.Card, "raised")
				addCode(t, s, true, AdminFailed)
			} else {
				checkAddRecords(t, dir, out.Card, "raised", "withdrawn")
				if _, word := adPairCode(t, s, false); word != AdminOwnerRecovery {
					t.Fatalf("first pairing after withdrawal: %s", word)
				}
			}
		})
	}
}

func TestKeyAddReplacementStartFailure(t *testing.T) {
	r := newCGRig(t)
	s, out := pendingAddCard(t, r, "")
	for _, want := range []string{AdminKeysUnavailable, AdminFailed} {
		cfg := seatauth.Config{Now: func() (time.Time, time.Time) { return r.clk.now(), r.clk.now() }}
		if want == AdminFailed {
			cfg.Keys = r.keys
			cfg.PairRand = strings.NewReader("") // cannot generate the new code
		}
		auth, err := seatauth.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		other := adConfig(r, &adRec{})
		other.Pairing = auth
		addCode(t, adNew(t, other), true, want)
		h := r.svc.cards[out.Card]
		if h.state != cgPending || h.addKey == nil || len(r.acts) != 1 || adPairStatus(t, s).Phase != AdminPhaseCard {
			t.Fatalf("%s altered the pending card", want)
		}
	}
	if got, code := r.decideCard(out.Card, "approve"); code != "" || got.State != cgApproved {
		t.Fatalf("original approval: %+v, %s", got, code)
	}
}

func TestKeyAddFailedWithdrawal(t *testing.T) {
	r := newCGRig(t)
	dir := addJournal(t, r)
	s, out := pendingAddCard(t, r, "")
	journal := r.svc.cfg.Journal
	r.svc.cfg.Journal = func(rc controljournal.Record) error {
		if rc.Reason != cgWithdrawn || rc.CardID != out.Card {
			t.Errorf("unexpected journal event: %+v", rc)
		}
		return controljournal.ErrFull
	}
	addCode(t, s, true, AdminFailed)
	r.svc.cfg.Journal = journal
	addCode(t, s, false, AdminFailed)
	addCode(t, s, true, AdminFailed)
	if adPairStatus(t, s).Phase != AdminPhaseNone {
		t.Fatal("published a pairing despite failed withdrawal")
	}
	checkAddRecords(t, dir, out.Card, "raised")
	checkAddEnd(t, r, out, cgWithdrawn, 1)
}

func TestKeyAddFailedClose(t *testing.T) {
	for _, end := range []string{cgExpired, cgWithdrawn, cgVoid, cgDenied, cgApproved, "applied"} {
		t.Run(end, func(t *testing.T) {
			r := newCGRig(t)
			dir := addJournal(t, r)
			s, out := pendingAddCard(t, r, "")
			journal := r.svc.cfg.Journal
			r.svc.cfg.Journal = func(rc controljournal.Record) error {
				if rc.Reason == end {
					return controljournal.ErrFull
				}
				return journal(rc)
			}
			switch end {
			case cgExpired:
				r.clk.advance(5 * time.Minute)
				// The new start itself discovers the expiry.
				addCode(t, s, false, AdminFailed)
			case cgWithdrawn:
				r.svc.cards[out.Card].addKey.Principal = addPrincipal
				r.decideCard(out.Card, "approve")
			case cgVoid:
				r.svc.cards[out.Card].addKey.CredentialID = []byte("different")
				r.decideCard(out.Card, "approve")
			case cgDenied:
				r.decideCard(out.Card, "deny")
			case cgApproved, "applied":
				r.decideCard(out.Card, "approve")
			}
			r.svc.cfg.Journal = journal
			addCode(t, s, false, AdminFailed)
			addCode(t, s, true, AdminFailed)
			if end == cgVoid || end == "applied" {
				checkAddRecords(t, dir, out.Card, "raised", "approved")
			} else if end == cgDenied || end == cgApproved {
				checkAddRecords(t, dir, out.Card, "raised", "withdrawn")
			} else {
				checkAddRecords(t, dir, out.Card, "raised")
			}
		})
	}
}

func TestKeyAddExpiryRacesPairCode(t *testing.T) {
	r := newCGRig(t)
	dir := addJournal(t, r)
	s, out := pendingAddCard(t, r, "")
	r.clk.advance(5 * time.Minute)
	journal := r.svc.cfg.Journal
	r.svc.cfg.Journal = func(rc controljournal.Record) error {
		if rc.Reason != cgExpired {
			t.Fatalf("unexpected expiry event: %+v", rc)
		}
		// A seat read has dropped the key and released mu, but the
		// expiry has not reached the file. Race both starts at this point.
		addCode(t, s, false, AdminPairingOpen)
		addCode(t, s, true, AdminPairingOpen)
		checkAddRecords(t, dir, out.Card, "raised")
		return journal(rc)
	}
	if got, err := r.svc.show("", out.Card); err != nil || got.State != cgExpired {
		t.Fatalf("expiry: %+v, %v", got, err)
	}
	checkAddRecords(t, dir, out.Card, "raised", "expired")
	addCode(t, s, false, "")
}

func TestKeyAddFailedExpiryOnSeatRead(t *testing.T) {
	r := newCGRig(t)
	dir := addJournal(t, r)
	s, out := pendingAddCard(t, r, "")
	r.clk.advance(5 * time.Minute)
	journal := r.svc.cfg.Journal
	r.svc.cfg.Journal = func(rc controljournal.Record) error {
		if rc.Reason != cgExpired || rc.CardID != out.Card {
			t.Fatalf("unexpected expiry: %+v", rc)
		}
		return controljournal.ErrFull
	}
	if got, err := r.svc.show("", out.Card); err != nil || got.State != cgExpired {
		t.Fatalf("expiry: %+v, %v", got, err)
	}
	r.svc.cfg.Journal = journal
	checkAddEnd(t, r, out, cgExpired, 1)
	addCode(t, s, false, AdminFailed)
	addCode(t, s, true, AdminFailed)
	checkAddRecords(t, dir, out.Card, "raised")
}

func TestKeyAddLatePairCardEnded(t *testing.T) {
	r := newCGRig(t)
	s, _ := pendingAddCard(t, r, "")
	code := addCode(t, s, true, "")
	// Deliver the old handoff's end again after publishing the replacement.
	r.auth.PairCardEnded()
	if got := adPairStatus(t, s).Phase; got != AdminPhaseWaiting {
		t.Fatalf("replacement phase: %s", got)
	}
	if err := addPresent(r, "", code, addPhone(t)); err != nil {
		t.Fatal(err)
	}
	if got := adPairStatus(t, s).Phase; got != AdminPhasePending {
		t.Fatalf("replacement after presentation: %s", got)
	}
}

func TestKeyAddRootSlot(t *testing.T) {
	r := newCGRig(t)
	s, _ := addAdmin(t, r)
	remove := func() error {
		_, err := r.svc.act(ownerwire.Source{}, ownerwire.SeatControlParams{
			Act: ownerwire.ControlActKeyRemove, Credential: r.cred, RemoveKeyID: r.cred})
		return err
	}
	for range ownerwire.MaxControlPending - 1 {
		if err := remove(); err != nil {
			t.Fatal(err)
		}
	}
	if err := remove(); !errors.Is(err, ErrCardsFull) {
		t.Fatalf("seat took root's slot: %v", err)
	}
	_, st := addPending(t, r, s, addPrincipal)
	addConfirm(t, s, st.PendingID, "")
	if len(r.svc.cards) != ownerwire.MaxControlPending {
		t.Fatalf("cards: %d", len(r.svc.cards))
	}
}

func TestKeyAddFailedRaise(t *testing.T) {
	for _, tc := range []string{"full", "marker", "journal"} {
		t.Run(tc, func(t *testing.T) {
			r := newCGRig(t)
			s, rec := addAdmin(t, r)
			dir := addJournal(t, r)
			marker := filepath.Join(dir, "key-add.used")
			_, st := addPending(t, r, s, addPrincipal)
			switch tc {
			case "full":
				// Model a table already at the hard limit.
				for i := range ownerwire.MaxControlPending {
					r.svc.cards[string(rune('a'+i))] = &heldCard{state: cgDeciding}
				}
			case "marker":
				if err := os.Mkdir(marker, 0700); err != nil {
					t.Fatal(err)
				}
			case "journal":
				r.svc.cfg.Journal = func(controljournal.Record) error { return controljournal.ErrFull }
			}
			before := len(r.svc.cards)
			addConfirm(t, s, st.PendingID, AdminFailed)
			if got := r.auth.PairStatus().Phase; got != ownerwire.PairNone {
				t.Fatalf("failed raise left auth in phase %q", got)
			}
			if len(r.svc.cards) != before || len(r.cardEvs) != 0 || adPairStatus(t, s).Phase != AdminPhaseNone {
				t.Fatal("failed raise left a card")
			}
			if tc == "full" {
				if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) || !strings.Contains(rec.logText(), ErrCardsFull.Error()) {
					t.Fatalf("full table: marker %v, log %s", err, rec.logText())
				}
			}
			data, err := os.ReadFile(filepath.Join(dir, controljournal.FileName))
			if err != nil || bytes.Count(data, []byte("\n")) != 2 {
				t.Fatalf("journal changed: %v", err)
			}
			addConfirm(t, s, st.PendingID, AdminNoPairing)
			addCode(t, s, false, "")
		})
	}
}

// Supply the remaining revoked rows without writing a large key history.
type fullAddList struct{ *seatkeys.KeyFile }

func (k fullAddList) EnrollmentKeys() ([]seatkeys.StoredKey, error) {
	keys, err := k.KeyFile.EnrollmentKeys()
	for len(keys) < seatkeys.MaxKeys {
		keys = append(keys, seatkeys.StoredKey{Revoked: true})
	}
	return keys, err
}

func TestKeyAddRefusals(t *testing.T) {
	r := newCGRig(t)
	w := adNewPairWorld(t, r)
	first, _ := adService(t, r, w, w.auth)
	addCode(t, first, false, AdminNotEnrolled)
	code, word := adPairCode(t, first, false)
	if word != "" {
		t.Fatal(word)
	}
	adPhone(t, w.auth, code.Code)
	var paired AdminPaired
	if err := adCall(t, first, AdminPairConfirm, AdminPendingParams{PendingID: adPairStatus(t, first).PendingID}, &paired); err != nil ||
		paired.ID == "" || paired.Card != "" || paired.Code != "" {
		t.Fatalf("first pair: %+v %v", paired, err)
	}
	if err := os.Truncate(w.path, 9); err != nil {
		t.Fatal(err)
	}
	addCode(t, first, false, AdminOwnerRecovery)

	s, _ := addAdmin(t, r)
	_, st := addPending(t, r, s, "other")
	addConfirm(t, s, st.PendingID, AdminOwnerRecovery)
	addCode(t, s, false, "")
	r.clk.advance(10 * time.Minute)
	addConfirm(t, s, "expired", AdminPairingExpired)
	_, st = addPending(t, r, s, addPrincipal)
	r.clk.advance(10 * time.Minute)
	addConfirm(t, s, st.PendingID, AdminPairingExpired)

	full := fullAddList{r.keys}
	auth, err := seatauth.New(seatauth.Config{Keys: full, Now: func() (time.Time, time.Time) { return r.clk.now(), r.clk.now() }})
	if err != nil {
		t.Fatal(err)
	}
	r.svc.cfg.Keys, r.svc.cfg.Auth = full, auth
	cfg := adConfig(r, &adRec{})
	cfg.Keys, cfg.Pairing = full, auth
	s = adNew(t, cfg)
	_, st = addPending(t, r, s, addPrincipal)
	addConfirm(t, s, st.PendingID, AdminKeysFull)
	if len(r.acts) != 0 || len(r.svc.cards) != 0 {
		t.Fatal("refusal raised a card")
	}
}

func TestKeyAddRegistration(t *testing.T) {
	r := newCGRig(t)
	s, _ := addAdmin(t, r)
	code := addCode(t, s, false, "")
	for _, flag := range []byte{webauthntest.FlagUP, webauthntest.FlagUV} {
		a := addPhone(t)
		a.Flags &^= flag
		if err := addPresent(r, addPrincipal, code, a); !errors.Is(err, seatauth.ErrCredentialInvalid) {
			t.Fatalf("missing flag %d: %v", flag, err)
		}
	}
	a := addPhone(t)
	a.RPID = "other.invalid"
	if err := addPresent(r, addPrincipal, code, a); !errors.Is(err, seatauth.ErrCredentialInvalid) {
		t.Fatalf("wrong RP: %v", err)
	}
	bad := addPhone(t)
	data := bad.RegistrationAuthData()
	// The COSE algorithm is -7 (ES256). Substitute -8.
	alg := bytes.Index(bad.COSEKey(), []byte{3, 0x26})
	if alg < 0 {
		t.Fatal("missing COSE algorithm")
	}
	data[len(data)-len(bad.COSEKey())+alg+1] = 0x27
	_, err := (controlPairPort{r.svc}).PairPresent(context.Background(), ownerwire.Source{
		Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12", Principal: addPrincipal,
	}, ownerwire.SeatPairParams{Code: code, CredentialID: bad.CredentialID, PublicKey: bad.SPKI(), AuthenticatorData: data, RPID: cgRPID})
	if !errors.Is(err, seatauth.ErrCredentialInvalid) {
		t.Fatalf("non-ES256: %v", err)
	}
	if err := addPresent(r, addPrincipal, code, r.phone); !errors.Is(err, seatauth.ErrCredentialInvalid) {
		t.Fatalf("already listed: %v", err)
	}
	if st := adPairStatus(t, s); st.Phase != AdminPhaseNone {
		t.Fatalf("duplicate credential left a pairing: %+v", st)
	}
}
