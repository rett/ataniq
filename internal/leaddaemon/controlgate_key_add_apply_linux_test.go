package leaddaemon

import (
	"bytes"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

func pendingAddCard(t *testing.T, r *cgRig, principal string) (*Admin, AdminPaired) {
	t.Helper()
	s := adNew(t, adConfig(r, &adRec{}))
	_, st := addPending(t, r, s, principal)
	return s, addConfirm(t, s, st.PendingID, "")
}

func checkAddEnd(t *testing.T, r *cgRig, out AdminPaired, state string, count int) {
	t.Helper()
	if got := r.auth.PairStatus().Phase; got == seatauth.PairCard {
		t.Errorf("auth still reports a card after %s", state)
	}
	h := r.svc.cards[out.Card]
	if h.state != state || h.addKey != nil {
		t.Fatalf("end %s, still held %v, want %s", h.state, h.addKey != nil, state)
	}
	keys, err := r.keys.EnrollmentKeys()
	if err != nil || len(keys) != count {
		t.Fatalf("got %d keys, want %d: %v", len(keys), count, err)
	}
	ns := r.svc.readNotices(0).Notices
	if len(ns) != 1 || ns[0].Kind != "key-add-"+state {
		t.Fatalf("notices: %+v", ns)
	}
}

func checkAddRecords(t *testing.T, dir, card string, want ...string) []controljournal.Record {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, controljournal.FileName))
	if err != nil {
		t.Fatal(err)
	}
	var records []controljournal.Record
	var reasons []string
	for _, line := range bytes.SplitAfter(data, []byte("\n")) {
		if len(line) == 0 {
			continue
		}
		rc, err := controljournal.Decode(line)
		if err != nil {
			t.Fatal(err)
		}
		if rc.Kind == controljournal.KindKeyAdd {
			if rc.CardID != card {
				t.Fatalf("record for another card %q", rc.CardID)
			}
			records = append(records, rc)
			reasons = append(reasons, rc.Reason)
		}
	}
	if !slices.Equal(reasons, want) {
		t.Fatalf("journal %v, want %v", reasons, want)
	}
	return records
}

func TestKeyAddZeroAAGUID(t *testing.T) {
	r := newCGRig(t)
	dir := addJournal(t, r)
	s := adNew(t, adConfig(r, &adRec{}))
	a := addPhone(t)
	a.AAGUID = [16]byte{}
	if err := addPresent(r, "", addCode(t, s, false, ""), a); err != nil {
		t.Fatal(err)
	}
	st := adPairStatus(t, s)
	out := addConfirm(t, s, st.PendingID, "")
	h := r.svc.cards[out.Card]
	if st.AAGUID != "" || h.card.AddKey.AAGUID != "" {
		t.Fatal("zero AAGUID must be an empty claim")
	}
	src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12"}
	p := ownerwire.SeatControlParams{Card: out.Card, CardSHA256: h.digest,
		Decision: record.DecisionApprove, Credential: seatkeys.KeyDisplayID(r.phone.CredentialID)}
	ch, err := r.svc.challenge(src, r.gate, p)
	if err != nil {
		t.Fatal(err)
	}
	p.ChallengeID, p.Assertion = ch.ChallengeID, cgSign(t, r.phone, ch.Challenge)
	if got, err := r.svc.decide(src, r.gate, p); err != nil || got.State != cgApproved {
		t.Fatalf("decision %+v: %v", got, err)
	}
	checkAddEnd(t, r, out, cgApproved, 2)
	checkAddRecords(t, dir, out.Card, "raised", "approved", "applied")
}

func TestKeyAddApproveOnce(t *testing.T) {
	for _, tc := range []struct{ name, principal string }{{"unbound", ""}, {"named", addPrincipal}} {
		t.Run(tc.name, func(t *testing.T) {
			principal := tc.principal
			r := newCGRig(t)
			phone := r.phone
			count := 1
			if principal != "" {
				phone = addNamedOwner(t, r)
				count++
				r.clk.advance(seatkeys.NewFor)
			}
			dir := addJournal(t, r)
			s, out := pendingAddCard(t, r, principal)
			src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12", Principal: principal}
			p := ownerwire.SeatControlParams{Card: out.Card, CardSHA256: r.svc.cards[out.Card].digest,
				Decision: record.DecisionApprove, Credential: seatkeys.KeyDisplayID(phone.CredentialID)}
			first, err := r.svc.challenge(src, r.gate, p)
			if err != nil {
				t.Fatal(err)
			}
			// A second challenge in the same session would burn the first.
			other := src
			other.Session = "cd34cd34cd34cd34"
			second, err := r.svc.challenge(other, r.gate, p)
			if err != nil {
				t.Fatal(err)
			}
			journal := r.svc.cfg.Journal
			r.svc.cfg.Journal = func(rc controljournal.Record) error {
				if r.svc.authority.TryLock() {
					r.svc.authority.Unlock()
					t.Fatal("decision released authority")
				}
				keys, err := r.keys.EnrollmentKeys()
				if err != nil || rc.Reason == "approved" && len(keys) != count || rc.Reason == "applied" && len(keys) != count+1 {
					t.Fatalf("%s with %d keys: %v", rc.Reason, len(keys), err)
				}
				err = journal(rc)
				if rc.Reason == "approved" {
					r.clk.advance(time.Minute)
				}
				return err
			}
			p.ChallengeID, p.Assertion = first.ChallengeID, cgSign(t, phone, first.Challenge)
			got, err := r.svc.decide(src, r.gate, p)
			if err != nil || got.State != cgApproved || !strings.Contains(got.Line, out.ID) ||
				!strings.Contains(got.Line, out.Words) || !strings.Contains(got.Line, out.Kind) {
				t.Fatalf("decision %+v: %v", got, err)
			}
			if adPairStatus(t, s).Phase != AdminPhaseNone {
				t.Fatal("root still waiting")
			}
			records := checkAddRecords(t, dir, out.Card, "raised", "approved", "applied")
			if rc := records[1]; rc.SeatKeyID != p.Credential || rc.DecisionDigest != hex.EncodeToString(first.Challenge) || rc.AssertionDigest != p.Assertion.Digest() {
				t.Fatal("approval lacks signed evidence")
			}
			key, err := r.auth.SeatKey(principal, out.ID)
			if err != nil || key.Principal != principal || !key.PairedAt.Equal(r.clk.now()) || key.Words != out.Words || key.Kind != out.Kind {
				t.Fatalf("added key does not match the held credential at commit: %v", err)
			}
			p.ChallengeID, p.Assertion = second.ChallengeID, cgSign(t, phone, second.Challenge)
			_, err = r.svc.decide(other, r.gate, p)
			if code, _ := record.CodeOf(err); code != record.CodeApprovalVoid {
				t.Fatalf("second approval: %v", err)
			}
			checkAddEnd(t, r, out, cgApproved, count+1)
			checkAddRecords(t, dir, out.Card, "raised", "approved", "applied")
		})
	}
}

func TestKeyAddNoEffect(t *testing.T) {
	for _, end := range []string{cgDenied, cgExpired, cgWithdrawn} {
		t.Run(end, func(t *testing.T) {
			r := newCGRig(t)
			dir := addJournal(t, r)
			s, out := pendingAddCard(t, r, "")
			r.svc.cfg.Sink = nil
			switch end {
			case cgDenied:
				got, code := r.decideCard(out.Card, "deny")
				if code != "" || got.State != cgDenied || !strings.Contains(got.Line, "denied") {
					t.Fatalf("deny: %+v %s", got, code)
				}
				data, err := os.ReadFile(filepath.Join(r.keyDir, "pair-rejections.log"))
				if err != nil || !bytes.Contains(data, []byte(out.ID)) || !bytes.Contains(data, []byte(out.Words)) {
					t.Fatalf("missing rejection evidence: %v", err)
				}
			case cgExpired:
				journal := r.svc.cfg.Journal
				r.svc.cfg.Journal = func(rc controljournal.Record) error {
					if adPairStatus(t, s).Phase != AdminPhaseCard {
						t.Fatal("root stopped waiting before expiry was recorded")
					}
					return journal(rc)
				}
				r.clk.advance(5 * time.Minute)
				if _, code := r.decideCard(out.Card, "approve"); code != "approval-expired" {
					t.Fatalf("expiry: %s", code)
				}
			case cgWithdrawn:
				addCode(t, s, true, "")
			}
			if adPairStatus(t, s).Phase == AdminPhaseCard {
				t.Fatal("root still waiting")
			}
			checkAddEnd(t, r, out, end, 1)
			records := checkAddRecords(t, dir, out.Card, "raised", end)
			if rc := records[1]; end == cgDenied && (rc.SeatKeyID != r.cred || rc.DecisionDigest == "" || rc.AssertionDigest == "") {
				t.Fatal("denial lacks evidence")
			}
		})
	}
}

func TestKeyAddCommitSigner(t *testing.T) {
	for _, tc := range []struct {
		name string
		want error
	}{
		{"removed", seatauth.ErrKeyRevoked},
		{"probation", seatauth.ErrKeyProbation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCGRig(t)
			_, signer := r.pair(cgStart)
			dir := addJournal(t, r)
			_, out := pendingAddCard(t, r, "")
			reasons := []string{"raised", "approved", "void"}
			if tc.name == "removed" {
				if err := r.keys.RevokeKeys([]string{signer}, cgStart); err != nil {
					t.Fatal(err)
				}
				reasons = []string{"raised", "withdrawn"}
			}
			// Enter at commit to exercise the checks after verification,
			// independent of challenge's early probation refusal.
			_, err := r.svc.commit(ownerwire.Source{}, ownerwire.SeatControlParams{Card: out.Card,
				CardSHA256: r.svc.cards[out.Card].digest, Decision: record.DecisionApprove},
				deskcontrol.DecisionEvidence{SeatKeyID: signer, DecisionDigest: strings.Repeat("a", 64), AssertionDigest: strings.Repeat("b", 64)})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			checkAddEnd(t, r, out, cgVoid, 2)
			checkAddRecords(t, dir, out.Card, reasons...)
		})
	}
}

type uncertainAddKeys struct{ *seatkeys.KeyFile }

func (uncertainAddKeys) AddOwnerKey(string, string, seatkeys.NewKey, seatkeys.CardDigests, int, time.Time, time.Time) error {
	return seatkeys.ErrUncertain
}

func TestKeyAddApplyFailures(t *testing.T) {
	for _, tc := range []struct {
		name, code, state string
		count             int
		reasons           []string
	}{
		{"approval write", "approval-void", cgVoid, 1, []string{"raised", "withdrawn"}},
		{"clock back", "clock-back", cgVoid, 1, []string{"raised", "approved", "void"}},
		{"wrong digest", "approval-void", cgVoid, 1, []string{"raised", "approved", "void"}},
		{"changed count", "approval-void", cgVoid, 2, []string{"raised", "approved", "void"}},
		{"wrong principal", "approval-void", cgVoid, 1, []string{"raised", "withdrawn"}},
		{"uncertain append", "failed", "uncertain", 1, []string{"raised", "approved"}},
		{"applied write", "failed", "uncertain", 2, []string{"raised", "approved"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newCGRig(t)
			dir := addJournal(t, r)
			_, out := pendingAddCard(t, r, "")
			h := r.svc.cards[out.Card]
			switch tc.name {
			case "wrong digest":
				h.addKey.CredentialID = []byte("different")
			case "changed count":
				r.pair(cgStart)
			case "wrong principal":
				h.addKey.Principal = addPrincipal
			case "uncertain append":
				r.svc.cfg.Keys = uncertainAddKeys{r.keys}
			}
			journal := r.svc.cfg.Journal
			r.svc.cfg.Journal = func(rc controljournal.Record) error {
				if tc.name == "approval write" && rc.Reason == "approved" || tc.name == "applied write" && rc.Reason == "applied" {
					return controljournal.ErrFull
				}
				if tc.name == "clock back" && rc.Reason == "approved" {
					// Only approved is ahead of the commit clock.
					r.clk.advance(time.Minute)
					defer r.clk.advance(-time.Second)
				}
				return journal(rc)
			}
			if _, code := r.decideCard(out.Card, "approve"); code != tc.code {
				t.Fatalf("got %q, want %q", code, tc.code)
			}
			checkAddEnd(t, r, out, tc.state, tc.count)
			checkAddRecords(t, dir, out.Card, tc.reasons...)
		})
	}
}
