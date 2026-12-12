package rbstate

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// missingProof damages the evidence between the broker and the real witness.
type missingProof struct {
	Witness
	keepOwner bool
}

func (w missingProof) SaveWitness(wire []byte, ev Evidence) error {
	if w.keepOwner {
		for name := range ev.OwnerRecords {
			ev.OwnerRecords[name] = json.RawMessage(`{}`)
		}
	} else if len(ev.OwnerRecords) != 0 {
		ev.OwnerRecords = nil
	} else {
		ev.Receipts = nil
	}
	return w.Witness.SaveWitness(wire, ev)
}

func TestPrepareRefusalHalting(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		reconcile, keepOwner bool
		want                 rbrecord.Code
	}{
		{"missing receipt", false, false, rbrecord.BrokerDown},
		{"missing owner record", true, false, rbrecord.BrokerDown},
		{"invalid owner record", true, true, rbrecord.OwnerSignature},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			stop := func() Answer { return e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)) }
			op := stop
			if tc.reconcile {
				e.appended(t, stop(), 1, rbrecord.QargiStop, nil, "stopped")
				op = func() Answer { return e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.QargiStop, 1)) }
			}
			e.m.judged(t, e.signer.key.Public().(ed25519.PublicKey))
			e.m.judge = missingProof{e.m.judge, tc.keepOwner}
			want(t, e.unchanged(t, op), "error", tc.want)
			if len(e.m.refused) != 1 || e.b.Down() != (tc.want == rbrecord.BrokerDown) {
				t.Fatalf("witness refusals %v, broker down %v", e.m.refused, e.b.Down())
			}
		})
	}

	for _, change := range []string{"drop stop", "lift quarantine", "alter pending release", "retire", "bind successor"} {
		t.Run(change, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			e.appended(t, e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)), 1, rbrecord.QargiStop, nil, "stopped")
			e.freeze(t, "renv-a")
			if change == "alter pending release" {
				e.m.crashAt = AfterPrepare
				crashed(t, func() { e.b.Release(sealRelease(t, e.k1, e.releaseRecord(t))) })
			}
			e.m.judged(t, e.signer.key.Public().(ed25519.PublicKey))
			_, next := e.m.docs(t)
			entry := next.Envelopes["renv-a"]
			switch change {
			case "drop stop":
				entry.Current.Stops = []Pair{}
			case "lift quarantine":
				entry.Quarantine = nil
			case "alter pending release":
				entry.PendingRelease.PlanDigest = rbjson.ByteDigest([]byte("changed plan"))
			case "retire":
				entry.Retired = ptr("renv-missing")
			case "bind successor":
				entry.Retired = ptr("renv-b")
				next.Envelopes["renv-b"] = &WitnessEntry{Current: entry.Current, OwnerPin: entry.OwnerPin}
			}
			wire, err := next.Encode()
			if err != nil {
				t.Fatal(err)
			}
			a := e.unchanged(t, func() Answer { return refusedBy(e.b.prepareWitness(wire, Evidence{})) })
			want(t, a, "error", rbrecord.BrokerDown)
			if len(e.m.refused) != 1 || !e.b.Down() {
				t.Fatalf("witness refusals %v, broker down %v", e.m.refused, e.b.Down())
			}
		})
	}
}
