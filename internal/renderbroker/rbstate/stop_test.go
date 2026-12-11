package rbstate

import (
	"maps"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// notification signs a render-stop/1 on renv-a with code, at_sequence and
// evidence, issued now.
func (e *admitEnv) notification(t *testing.T, c string, at, evidence any) []byte {
	t.Helper()
	return e.gateRequest(t, "render-stop/1", map[string]any{"code": c, "at_sequence": at, "evidence_sha256": evidence})
}

// qargiStop requires a QARGI_STOP receipt at sequence with the
// notification's detail, an unresolved stop by qargi, and the notification
// bound to it.
func (e *admitEnv) qargiStop(t *testing.T, a Answer, wire []byte, sequence int64, c string, at *int64) {
	t.Helper()
	r := e.appended(t, a, sequence, rbrecord.QargiStop, nil, "stopped")
	d := r.StopDetail
	if r.Kind != "stop" || d == nil || d.By != "qargi" || string(d.Code) != c || !equalPtr(d.AtSequence, at) ||
		d.EvidenceSHA256 != nil || d.Conflict != nil {
		t.Fatalf("stop receipt %+v", r)
	}
	entry := e.entry(t)
	if !slices.Contains(entry.Stopped, Stop{Code: "QARGI_STOP", Sequence: sequence, By: "qargi"}) {
		t.Fatalf("stops %+v", entry.Stopped)
	}
	if got := entry.StopNotices[recordDigest(t, wire)]; got != sequence {
		t.Fatalf("notice bound to %d, want %d", got, sequence)
	}
}

func TestStop(t *testing.T) {
	t.Run("a notification appends QARGI_STOP and is bound", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		wire := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		e.qargiStop(t, e.b.Stop(wire), wire, 1, "OUTPUT_MISMATCH", nil)
		// An exact retransmission returns the stored receipt and writes
		// nothing.
		answers(t, e.unchanged(t, func() Answer { return e.b.Stop(wire) }), "stored", "", []int64{1}, 0, "stopped")
		// So does a new notification of the same unresolved stop; it only
		// binds its own digest.
		e.tick("2026-12-09T10:01:00Z")
		again := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		before := e.entry(t)
		answers(t, e.b.Stop(again), "stored", "", []int64{1}, 0, "stopped")
		after := e.entry(t)
		if len(after.Receipts) != len(before.Receipts) || after.StopNotices[recordDigest(t, again)] != 1 ||
			len(after.StopNotices) != 2 || len(after.Stopped) != 1 {
			t.Fatalf("entry after the second notification %+v", after)
		}
		after.StopNotices = maps.Clone(before.StopNotices)
		if a, b := mustSummary(t, after), mustSummary(t, before); a.Entry != b.Entry {
			t.Fatal("the second notification wrote more than its binding")
		}
		if _, w := e.m.docs(t); *w.LastTime != "2026-12-09T10:01:00Z" {
			t.Fatalf("floor %s", *w.LastTime)
		}
		answers(t, e.unchanged(t, func() Answer { return e.b.Stop(again) }), "stored", "", []int64{1}, 0, "stopped")
	})

	t.Run("another detail stops again", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		first := e.notification(t, "OUTPUT_MISMATCH", int64(1), nil)
		e.qargiStop(t, e.b.Stop(first), first, 2, "OUTPUT_MISMATCH", ptr(int64(1)))
		e.tick("2026-12-09T10:01:00Z")
		other := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		e.qargiStop(t, e.b.Stop(other), other, 3, "OUTPUT_MISMATCH", nil)
		// The signed owner decision lifts only the first of the two stops.
		e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.QargiStop, 2)),
			rbrecord.OwnerReopened, "stopped", 1)
		e.tick("2026-12-09T10:02:00Z")
		renewed := e.notification(t, "OUTPUT_MISMATCH", int64(1), nil)
		e.qargiStop(t, e.b.Stop(renewed), renewed, 5, "OUTPUT_MISMATCH", ptr(int64(1)))
		// The first notification is still recognised by its binding.
		answers(t, e.unchanged(t, func() Answer { return e.b.Stop(first) }), "stored", "", []int64{2}, 0, "stopped")
	})

	t.Run("a stop cannot be lifted by editing the summaries", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		first := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		e.qargiStop(t, e.b.Stop(first), first, 1, "OUTPUT_MISMATCH", nil)
		e.commit(t, "renv-a", func(entry *Entry) { entry.Stopped = []Stop{} })
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.b.Stop(first) })
	})

	t.Run("a wrong envelope digest appends ENVELOPE_DIGEST_MISMATCH", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		wire := e.gateRequest(t, "render-stop/1", map[string]any{"code": "OUTPUT_MISMATCH", "at_sequence": nil,
			"evidence_sha256": nil, "envelope": map[string]any{"id": "renv-a", "sha256": "sha256:" + string(make64('a'))}})
		r := e.appended(t, e.b.Stop(wire), 1, rbrecord.EnvelopeDigestMismatch, nil, "stopped")
		if r.StopDetail.By != "broker" || string(*r.StopDetail.EvidenceSHA256) != recordDigest(t, wire) {
			t.Fatalf("stop %+v", r.StopDetail)
		}
		if len(e.entry(t).StopNotices) != 0 {
			t.Fatal("a misbound notification was bound")
		}
	})

	t.Run("a full ledger takes the terminal stop, then nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope = 3 })
		first := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		e.qargiStop(t, e.b.Stop(first), first, 1, "OUTPUT_MISMATCH", nil)
		e.tick("2026-12-09T10:01:00Z")
		r := e.appended(t, e.b.Stop(e.notification(t, "INTENT_MISMATCH", nil, nil)), 2, rbrecord.ReceiptCapReached, nil, "stopped")
		if r.Kind != "stop" || r.StopDetail.By != "broker" || !e.entry(t).Terminal {
			t.Fatalf("receipt %+v", r)
		}
		e.tick("2026-12-09T10:02:00Z")
		want(t, e.unchanged(t, func() Answer { return e.b.Stop(e.notification(t, "RECEIPT_FORK", nil, nil)) }), "error", rbrecord.ReceiptLimit)
		answers(t, e.unchanged(t, func() Answer { return e.b.Stop(first) }), "stored", "", []int64{1}, 0, "stopped")
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		wire := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		want(t, e.unchanged(t, func() Answer { return e.b.Stop([]byte(`{"format": "render-stop/1"}`)) }), "error", rbrecord.Malformed)
		want(t, e.unchanged(t, func() Answer {
			return e.b.Stop(sealLaunch(t, map[string]any{"format": "render-stop/1", "code": "OUTPUT_MISMATCH",
				"at_sequence": nil, "evidence_sha256": nil, "envelope": map[string]any{"id": "renv-a", "sha256": e.digest},
				"issued_at": e.m.now}, newEdSigner(9)))
		}), "error", rbrecord.BadSignature)
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
		want(t, e.unchanged(t, func() Answer { return e.b.Stop(wire) }), "error", rbrecord.Quarantined)
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine = nil
			s.Envelopes["renv-a"].StopNotices["sha256:"+string(make64('b'))] = 1
		})
		want(t, e.unchanged(t, func() Answer { return e.b.Stop(wire) }), "error", rbrecord.StoreStale)
		e.tick("2026-12-09T09:00:00Z")
		want(t, e.unchanged(t, func() Answer { return e.b.Stop(wire) }), "error", rbrecord.ClockRollback)
	})
}

// mustSummary is the entry's summary under renv-a.
func mustSummary(t *testing.T, e *Entry) Summary {
	t.Helper()
	s, err := Summarize("renv-a", e)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
