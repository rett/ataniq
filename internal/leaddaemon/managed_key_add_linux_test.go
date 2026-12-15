package leaddaemon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/approval/record"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/controljournal"
	"ataniq/internal/homegate"
)

// Release the fixture's file locks before composing the next daemon.
func closeSweepStores(t *testing.T, m *managedDaemon) {
	t.Helper()
	if err := errors.Join(m.keys.Close(), m.journal.Close(), m.reg.Close()); err != nil {
		t.Fatal(err)
	}
}

// Stop with a real raised card or with an uncertain decision on either
// side of the key append. The next daemon reopens both files.
func interruptedKeyAdd(t *testing.T, r *mrRig, principal string, approve, appendKey bool) string {
	t.Helper()
	m := composeDeskFixture(t, newMRRun(t, r))
	newKey := func() seatkeys.NewKey {
		a := addPhone(t)
		return seatkeys.NewKey{Principal: principal, Kind: "passkey", Words: cgWords, PairedAt: m.Clock.Now(),
			CredentialID: a.CredentialID, PublicKey: a.SPKI(), AAGUID: a.AAGUID, Counter: a.SignCount,
			BackupEligible: true, BackupState: true}
	}
	signer, err := m.keys.AddFirstKey(newKey())
	if err != nil {
		t.Fatal(err)
	}
	cards := m.cards.Load()
	ref, err := cards.raiseKeyAdd(newKey())
	if err != nil {
		t.Fatal(err)
	}
	if approve {
		if appendKey {
			cards.cfg.Journal = func(rc controljournal.Record) error {
				if rc.Reason == "applied" {
					return controljournal.ErrFull
				}
				return m.journal.Event(rc)
			}
		} else {
			cards.cfg.Keys = uncertainAddKeys{m.keys}
		}
		evidence := fixtureDecision
		evidence.SeatKeyID = signer.ID
		if _, err := cards.applyKeyAdd(cards.cards[ref.ID], true, evidence); !errors.Is(err, seatkeys.ErrUncertain) {
			t.Fatalf("apply: %v", err)
		}
	}
	closeSweepStores(t, m)
	return ref.ID
}

func TestKeyAddOutcomeGuide(t *testing.T) {
	guide, err := os.ReadFile("../../docs/seat-gate.md")
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Join(strings.Fields(string(guide)), " ")
	for _, line := range []string{
		"After the card ends, the owner checks **Paired passkeys** at the seat.",
		"root's terminal also prints the outcome.",
		"If the daemon voids a card before approval because the signer was revoked, the card was invalid or the approval write failed, the seat shows that the card ended. If the withdrawal is recorded, root's terminal and the journal show `withdrawn`. After a failed outcome write, follow [Interrupted additions](#interrupted-additions).",
		"The daemon log says “A credential add was approved and not completed. Pair it again.”",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("missing outcome guidance %q", line)
		}
	}
}

func TestKeyAddSweepRestart(t *testing.T) {
	for _, tc := range []struct {
		name, principal, end string
		approve, appendKey   bool
	}{
		{"raised", "", "withdrawn", false, false},
		{"unbound absent", "", "void", true, false},
		{"unbound present", "", "applied", true, true},
		{"named absent", addPrincipal, "void", true, false},
		{"named present", addPrincipal, "applied", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newMRRig(t)
			id := interruptedKeyAdd(t, r, tc.principal, tc.approve, tc.appendKey)
			x := newMRRun(t, r)
			want := []string{"raised"}
			if tc.approve {
				want = append(want, "approved")
			}
			want = append(want, tc.end)
			// The admin step precedes ServeGate.
			x.cfg.trace = func(step string) {
				if step == "admin" {
					checkAddRecords(t, x.cfg.ControlDir, id, want...)
				}
			}
			m := composeDeskFixture(t, x)
			if x.gate.served != 1 || m.adminL == nil || len(m.journal.OpenKeyAdds()) != 0 {
				t.Fatalf("sweep or listeners: %s", x.log)
			}
			keys, err := m.keys.EnrollmentKeys()
			wantKeys := 1
			if tc.appendKey {
				wantKeys++
			}
			if err != nil || len(keys) != wantKeys {
				t.Fatalf("after sweep: %d keys, %v", len(keys), err)
			}
			ns := m.cards.Load().readNotices(0).Notices
			if tc.approve {
				if len(ns) != 1 || ns[0].Kind != "key-add-"+tc.end || ns[0].Principal != r.owner().ClientID {
					t.Fatalf("notices: %+v", ns)
				}
				line := "A credential add was approved and not completed. Pair it again."
				if tc.appendKey {
					line = "The approved credential add was completed for " + keys[1].ID + "."
				}
				if !strings.Contains(x.log.String(), line) {
					t.Fatalf("missing %q in %s", line, x.log)
				}
			} else if len(ns) != 0 {
				t.Fatalf("withdrawal reported a decision: %+v", ns)
			}
			addCode(t, m.admin, false, "")
		})
	}
}

func TestKeyAddSweepMismatchedDigests(t *testing.T) {
	for _, field := range []string{"credential", "key"} {
		t.Run(field, func(t *testing.T) {
			r := newMRRig(t)
			m := composeDeskFixture(t, newMRRun(t, r))
			a := addPhone(t)
			// Model an open approval followed by first pairing on a
			// recovered gate. The display ID matches in both cases.
			raised := controljournal.Record{Kind: controljournal.KindKeyAdd, Reason: "raised",
				CardID: "cc-add-1", CardDigest: record.Digest([]byte("card")),
				NewKeyID:         seatkeys.KeyDisplayID(a.CredentialID),
				CredentialSHA256: record.Digest(a.CredentialID), KeySHA256: record.Digest(a.SPKI())}
			if field == "credential" {
				// Change only the last digit, outside the display ID.
				d := raised.CredentialSHA256
				raised.CredentialSHA256 = d[:63] + "0"
				if d[63] == '0' {
					raised.CredentialSHA256 = d[:63] + "1"
				}
			} else {
				raised.KeySHA256 = record.Digest(addPhone(t).SPKI())
			}
			if err := m.journal.Event(raised); err != nil {
				t.Fatal(err)
			}
			if err := m.journal.Event(controljournal.Record{Kind: raised.Kind, CardID: raised.CardID, Reason: "approved",
				SeatKeyID: fixtureDecision.SeatKeyID, DecisionDigest: fixtureDecision.DecisionDigest,
				AssertionDigest: fixtureDecision.AssertionDigest}); err != nil {
				t.Fatal(err)
			}
			if _, err := m.keys.AddFirstKey(seatkeys.NewKey{Kind: "passkey", Words: cgWords,
				PairedAt: m.Clock.Now(), CredentialID: a.CredentialID, PublicKey: a.SPKI()}); err != nil {
				t.Fatal(err)
			}
			closeSweepStores(t, m)
			x := newMRRun(t, r)
			composeDeskFixture(t, x)
			checkAddRecords(t, x.cfg.ControlDir, raised.CardID, "raised", "approved", "void")
		})
	}
}

func TestKeyAddSweepRecovery(t *testing.T) {
	r := newMRRig(t)
	r.define("alpha")
	r.requested("alpha")
	id := interruptedKeyAdd(t, r, "", true, false)
	x := newMRRun(t, r)
	x.home.rows = []homegate.SnapshotRow{mrRow(t, r, "alpha")}
	if err := os.Remove(filepath.Join(x.cfg.GateDir, seatkeys.EnrollmentMarker)); err != nil {
		t.Fatal(err)
	}
	m := composeDeskFixture(t, x)
	if x.gate.served != 1 || m.adminL == nil || len(m.cards.Load().readNotices(0).Notices) != 0 {
		t.Fatalf("recovery startup: %s", x.log)
	}
	checkAddRecords(t, x.cfg.ControlDir, id, "raised", "approved")
	addCode(t, m.admin, true, AdminOwnerRecovery)
	openOpsPeer(t, x, r.owner())
	conn := m.desk.State(r.owner()).Conn
	target := string(r.target("alpha"))
	if _, word := adOpen(t, m.admin, conn, []string{"send"}, 5, "recovery", target); word != AdminOwnerRecovery {
		t.Fatalf("send: %s", word)
	}
	if _, word := adOpen(t, m.admin, conn, []string{"stop"}, 5, "recovery", target); word != "" {
		t.Fatalf("stop: %s", word)
	}
}

func TestKeyAddSweepWriteFailure(t *testing.T) {
	r := newMRRig(t)
	id := interruptedKeyAdd(t, r, "", true, true)
	x := newMRRun(t, r)
	// Fail the marker check after journal replay, before the sweep.
	marker := filepath.Join(x.cfg.ControlDir, "key-add.used")
	x.cfg.ReadSeatPins = func(string) ([]string, error) {
		return []string{mrSeatPin}, os.WriteFile(marker, []byte("invalid"), 0600)
	}
	m := composeDeskFixture(t, x)
	if x.gate.served != 1 || m.adminL == nil || len(m.cards.Load().readNotices(0).Notices) != 0 {
		t.Fatalf("startup after write failure: %s", x.log)
	}
	checkAddRecords(t, x.cfg.ControlDir, id, "raised", "approved")
	if err := os.Truncate(marker, 0); err != nil {
		t.Fatal(err)
	}
	addCode(t, m.admin, false, AdminFailed)
	addCode(t, m.admin, true, AdminFailed)
	if _, word := adPairCode(t, m.admin, false); word != AdminSeatConfirmNeeded {
		t.Fatalf("ordinary pairing: %s", word)
	}
	closeSweepStores(t, m)
	next := newMRRun(t, r)
	m = composeDeskFixture(t, next)
	checkAddRecords(t, next.cfg.ControlDir, id, "raised", "approved", "applied")
	addCode(t, m.admin, false, "")
	closeSweepStores(t, m)
	// A clean replay must neither close the card again nor repeat the notice.
	clean := newMRRun(t, r)
	m = composeDeskFixture(t, clean)
	checkAddRecords(t, clean.cfg.ControlDir, id, "raised", "approved", "applied")
	if got := m.cards.Load().readNotices(0).Notices; len(got) != 0 {
		t.Fatalf("repeated notices: %+v", got)
	}
}
