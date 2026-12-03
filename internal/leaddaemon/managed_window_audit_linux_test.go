package leaddaemon

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/approval/controlcard"
	"ataniq/internal/approval/record"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
)

// windowAuditLine reads the durable record for one transition. Duplicate
// requests or decisions must not masquerade as one complete audit tuple.
func (f *windowFixture) windowAuditLine(kind string) []byte {
	f.t.Helper()
	b, err := os.ReadFile(filepath.Join(f.m.cfg.ControlDir, controljournal.FileName))
	if err != nil {
		f.t.Fatal(err)
	}
	var result []byte
	for _, line := range bytes.Split(bytes.TrimSpace(b), []byte("\n")) {
		var r struct{ Kind string }
		if err := json.Unmarshal(line, &r); err != nil {
			f.t.Fatal(err)
		}
		if r.Kind == kind {
			if result != nil {
				f.t.Fatalf("multiple %s records", kind)
			}
			result = line
		}
	}
	if result == nil {
		f.t.Fatalf("no %s record", kind)
	}
	return result
}

func auditField(t *testing.T, line []byte, key string, want any) {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(line, &fields); err != nil {
		t.Fatal(err)
	}
	raw, ok := fields[key]
	if want == nil {
		if ok {
			t.Fatalf("%s should be absent", key)
		}
		return
	}
	b, err := json.Marshal(want)
	if err != nil || !bytes.Equal(raw, b) {
		t.Errorf("%s = %s, want %s", key, raw, b)
	}
}

type breakJournalOnCard struct {
	ControlLeads
	journal *controljournal.Journal
}

func (l breakJournalOnCard) Lead(t deskcontrol.Target) (controlcard.Lead, bool) {
	l.journal.Break()
	return l.ControlLeads.Lead(t)
}

func init() {
	cgCase("WindowRecordCarriesRequestTuple", func(t *testing.T) {
		f := newWindowFixture(t)
		ref, id := f.requestWindow()
		p := f.x.r.owner()
		st := f.m.desk.State(p)
		line := f.windowAuditLine("requested")
		targets := []struct {
			Target string `json:"target"`
			Launch string `json:"launch_id"`
		}{{deskcontrol.Target(f.target).JournalID(), strings.TrimPrefix(f.launch, "launch/")}}
		for key, want := range map[string]any{
			"issuer": p.Issuer, "client_id": p.ClientID, "conn_hash": deskcontrol.HashConn(st.Conn), "request_id": ref.ID,
			"reason": "window", "window_epoch": nil, "targets": targets, "ops": []string{"stop", "start"},
			"idle_limit_ns": int64(30 * time.Minute), "absolute_limit_ns": int64(8 * time.Hour), "request_ttl_ns": int64(5 * time.Minute),
			"nonce_digest": record.Digest([]byte(cgNonce)), "short_code_digest": record.Digest([]byte(ref.Code)), "card_digest": f.seat.digest(id),
		} {
			auditField(t, line, key, want)
		}
	})

	cgCase("OpeningDecisionDigestRecorded", func(t *testing.T) {
		f := newWindowFixture(t)
		ref, id := f.requestWindow()
		digest := f.seat.digest(id)
		ch, code := f.seat.challenge(id, digest, "approve")
		if code != "" {
			t.Fatal(code)
		}
		a := cgSign(t, f.seat.phone, ch.Challenge)
		if r, code := f.seat.decide(ch.ChallengeID, id, digest, "approve", a); code != "" || r.State != "approved" {
			t.Fatalf("decision: %+v %s", r, code)
		}
		w := f.m.desk.State(f.x.r.owner()).Window
		line := f.windowAuditLine("opened")
		for key, want := range map[string]any{"request_id": ref.ID, "window_epoch": w.Epoch, "seat_key_id": f.seat.cred, "decision_digest": hex.EncodeToString(ch.Challenge), "assertion_digest": a.Digest()} {
			auditField(t, line, key, want)
		}
		if err := f.m.desk.LockFromSeat(f.x.r.owner()); err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"closed", "locked"} {
			line := f.windowAuditLine(kind)
			for key, want := range map[string]any{"actor": "seat", "reason": "lock", "window_epoch": w.Epoch, "request_id": ref.ID, "conn_hash": deskcontrol.HashConn(w.Conn)} {
				auditField(t, line, key, want)
			}
		}
	})

	cgCase("NoTextInWindowRecords", func(t *testing.T) {
		f := newWindowFixture(t)
		ref, id := f.requestWindow()
		f.approveWindow(id)
		for _, kind := range []string{"requested", "opened"} {
			line := f.windowAuditLine(kind)
			for _, value := range []string{ref.Code, cgNonce, cgHome, cgWords} {
				if bytes.Contains(line, []byte(value)) {
					t.Fatalf("%s contains private card input", kind)
				}
			}
			names := []string{"card_digest", "short_code_digest", "nonce_digest"}
			if kind == "opened" {
				names = []string{"decision_digest", "assertion_digest", "seat_key_id"}
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(line, &fields); err != nil {
				t.Fatal(err)
			}
			for _, key := range names {
				old := fields[key]
				if len(old) == 0 {
					t.Fatalf("missing %s", key)
				}
				for _, bad := range []string{ref.Code, "lead supplied text", strings.Repeat("a", len(old)), strings.Repeat("G", len(old)-2)} {
					original := fmt.Sprintf("%q:%s", key, old)
					replacement := fmt.Sprintf("%q:%q", key, bad)
					input := bytes.Replace(line, []byte(original), []byte(replacement), 1)
					if _, err := controljournal.Decode(append(input, '\n')); err == nil {
						t.Fatalf("accepted invalid %s", key)
					}
				}
			}
		}
	})

	cgCase("AppendFailureRefusesCard", func(t *testing.T) {
		f := newWindowFixture(t)
		f.seat.svc.cfg.Leads = breakJournalOnCard{f.seat.svc.cfg.Leads, f.m.journal}
		if f.ask("window.request", f.params()).OK || !f.m.journalFailed.Load() || len(f.seat.pendingIDs()) != 0 || f.m.desk.State(f.x.r.owner()).Pending != nil {
			t.Fatal("card escaped without its synced request")
		}
	})

	cgCase("AppendFailureRefusesOpening", func(t *testing.T) {
		f := newWindowFixture(t)
		_, id := f.requestWindow()
		f.m.journal.Break()
		if _, code := f.seat.decideCard(id, "approve"); code != "approval-void" || f.m.desk.State(f.x.r.owner()).Window != nil {
			t.Fatal("an unrecorded decision granted control")
		}
	})
}
