package rbstate

import (
	"bytes"
	"encoding/json"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The import tests present ledgers for renv-a (admit_test.go).

// ledger is renv-a's stored receipts, as a holder presents them.
func (e *admitEnv) ledger(t *testing.T) [][]byte {
	t.Helper()
	var out [][]byte
	for _, r := range e.entry(t).Receipts {
		out = append(out, bytes.Clone(r))
	}
	return out
}

func TestImport(t *testing.T) {
	t.Run("the stored ledger is restored, changing nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		e.uncertainAttempt(t, "att-2", "intent-2", 2)
		presented := e.ledger(t)
		// Whitespace and member order on the wire are free.
		o, err := rbjson.Parse(presented[0])
		if err != nil {
			t.Fatal(err)
		}
		if presented[0], err = json.MarshalIndent(o, "", "  "); err != nil {
			t.Fatal(err)
		}
		a := e.unchanged(t, func() Answer { return e.b.Import("renv-a", presented) })
		if a.Kind != "restored" || a.Code != nil || a.EnvelopeState == nil || *a.EnvelopeState != "open" ||
			len(a.Receipts)+len(a.Returned) != 0 {
			t.Fatalf("answer %+v", a)
		}
	})

	t.Run("a foreign ledger stops the envelope", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		presented := e.ledger(t)
		foreign := bytes.Replace(presented[0], []byte(`"id":"renv-a"`), []byte(`"id":"renv-b"`), 1)
		presented = append(presented, foreign)
		// The evidence is the digest of the canonical array of the
		// presented receipts.
		array := []byte("[")
		for i, r := range presented {
			c, err := rbjson.Canonicalize(r)
			if err != nil {
				t.Fatal(err)
			}
			if i > 0 {
				array = append(array, ',')
			}
			array = append(array, c...)
		}
		array = append(array, ']')
		e.tick("2026-12-09T10:02:00Z")
		r := e.ownerReceipts(t, e.b.Import("renv-a", presented), rbrecord.LedgerBindingMismatch, "stopped", 1)[0]
		if r.Kind != "stop" || int64(r.Sequence) != 2 || r.StopDetail == nil || r.StopDetail.By != "broker" ||
			r.StopDetail.EvidenceSHA256 == nil || string(*r.StopDetail.EvidenceSHA256) != rbjson.ByteDigest(array) {
			t.Fatalf("receipt %+v", r)
		}
		if stops := e.entry(t).Stopped; len(stops) != 1 || stops[0] != (Stop{Code: string(rbrecord.LedgerBindingMismatch), Sequence: 2, By: "broker"}) {
			t.Fatalf("stops %+v", stops)
		}
		// A truncated or reordered ledger is not the stored one either.
		e.ownerReceipts(t, e.b.Import("renv-a", nil), rbrecord.LedgerBindingMismatch, "stopped", 1)
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		presented := e.ledger(t)
		e.refusedUnchanged(t, rbrecord.Malformed, func() Answer { return e.b.Import("renv-a", [][]byte{[]byte("{")}) })
		e.refusedUnchanged(t, rbrecord.EnvelopeUnknown, func() Answer { return e.b.Import("renv-z", presented) })
		e.tick("2026-12-09T09:59:00Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.b.Import("renv-a", nil) })
		e.tick("2026-12-09T10:05:00Z")
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE") })
		e.refusedUnchanged(t, rbrecord.Quarantined, func() Answer { return e.b.Import("renv-a", nil) })
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Retired = ptr("renv-z") })
		e.refusedUnchanged(t, rbrecord.Retired, func() Answer { return e.b.Import("renv-a", nil) })
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine, w.Envelopes["renv-a"].Retired = nil, nil
			delete(s.Envelopes, "renv-a")
		})
		e.refusedUnchanged(t, rbrecord.EnvelopeUnknown, func() Answer { return e.b.Import("renv-a", presented) })
	})

	t.Run("a stop at a full ledger is the terminal stop", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 5, 0 })
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		r := e.ownerReceipts(t, e.b.Import("renv-a", nil), rbrecord.ReceiptCapReached, "stopped", 1)[0]
		if r.Kind != "stop" || int64(r.Sequence) != 2 {
			t.Fatalf("receipt %+v", r)
		}
		e.refusedUnchanged(t, rbrecord.ReceiptLimit, func() Answer { return e.b.Import("renv-a", nil) })
	})
}
