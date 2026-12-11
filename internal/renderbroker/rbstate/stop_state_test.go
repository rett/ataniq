package rbstate

import (
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

func TestReviewReconcileState(t *testing.T) {
	for _, tc := range []struct {
		name     string
		count    int
		code     rbrecord.Code
		lift     bool
		declared rbrecord.EnvelopeState
	}{
		{"one of two lifted", 2, rbrecord.OwnerReopened, true, "open"},
		{"last lifted during settlement", 1, rbrecord.OwnerReconciled, true, "stopped"},
		{"settled without reopening", 1, rbrecord.OwnerReconciled, false, "open"},
		{"reopened without a named stop", 0, rbrecord.OwnerReopened, false, "open"},
		{"stopped refusal at genesis", 0, rbrecord.EnvelopeStopped, false, "open"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := verification{owners: map[string]ownerRecord{}, witnessed: &Summary{}}
			for i := range tc.count {
				v.ledger.receipts = append(v.ledger.receipts, &rbrecord.Receipt{
					Sequence: rbrecord.Positive(i + 1), Kind: "stop", Code: ptrTo(rbrecord.QargiStop),
					StopDetail: &rbrecord.StopDetail{By: "qargi"}, EnvelopeState: "stopped",
				})
				if i != 0 || !tc.lift {
					v.witnessed.Stops = append(v.witnessed.Stops, Pair{int64(i + 1), string(rbrecord.QargiStop)})
				}
			}
			r := &rbrecord.Receipt{Kind: "reconcile", Code: &tc.code, Sequence: rbrecord.Positive(tc.count + 1),
				EnvelopeState: tc.declared, OwnerRecordSHA256: ptrTo(rbrecord.Digest("owner"))}
			o := ownerRecord{}
			if tc.lift {
				o.reopen = &rbrecord.StopRef{Code: rbrecord.QargiStop, Sequence: 1}
			}
			if tc.code == rbrecord.EnvelopeStopped {
				r.Kind, r.Status, r.OwnerRecordSHA256 = "attempt", ptrTo("refused"), nil
			}
			v.owners["owner"] = o
			v.ledger.receipts = append(v.ledger.receipts, r)
			if failure := v.stops(); failure == nil || failure.Point != PointStops {
				t.Fatalf("expected a stop-walk failure, got %v", failure)
			}
		})
	}
}

func TestHistoryStateFromReceipt(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.boundsStop(t, "att-1", 1)
	e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-a"].Stopped = []Stop{} })
	a := e.receipts(t, 1)
	answers(t, a, "history", "", []int64{1}, 0, "stopped")
	e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes["renv-a"].Retired = ptrTo("renv-b") })
	answers(t, e.status(t, "att-1", nil, false), "stored", rbrecord.Retired, []int64{1}, 0, "stopped")
}

func TestSignedReopeningWithWrongState(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.boundsStop(t, "att-1", 1)
	r := e.ownerReceipts(t, e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.BoundReferences, 1)), rbrecord.OwnerReopened, "open", 1)[0]
	r.EnvelopeState = "stopped"
	wire, err := rbrecord.NewReceipt(e.signer, r.BrokerVersion, *r)
	if err != nil {
		t.Fatal(err)
	}
	e.commit(t, "renv-a", func(entry *Entry) { entry.Receipts[1] = wire })
	want(t, e.receipts(t, 1), "error", rbrecord.StoreStale)
	want(t, e.status(t, "att-1", nil, false), "error", rbrecord.StoreStale)
	want(t, e.b.Restart(), "recovered", rbrecord.Quarantined)
	_, w := e.m.docs(t)
	if q := w.Envelopes["renv-a"].Quarantine; q == nil || *q != StoreInconsistent {
		t.Fatalf("wrong startup quarantine: %v", q)
	}
}
