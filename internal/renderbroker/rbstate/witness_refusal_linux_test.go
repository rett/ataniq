package rbstate

import (
	"crypto/ed25519"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// missingProof drops evidence between the broker and the real witness.
type missingProof struct{ Witness }

func (w missingProof) SaveWitness(wire []byte, ev Evidence) error {
	if len(ev.OwnerRecords) != 0 {
		ev.OwnerRecords = nil
	} else {
		ev.Receipts = nil
	}
	return w.Witness.SaveWitness(wire, ev)
}

func TestPrepareRefusalHalting(t *testing.T) {
	for _, owner := range []bool{false, true} {
		e := newAdmitEnv(t, nil)
		stop := func() Answer { return e.b.Stop(e.notification(t, "OUTPUT_MISMATCH", nil, nil)) }
		if owner {
			e.appended(t, stop(), 1, rbrecord.QargiStop, nil, "stopped")
		}
		e.m.judged(t, e.signer.key.Public().(ed25519.PublicKey))
		e.m.judge = missingProof{e.m.judge}
		if owner {
			a := e.unchanged(t, func() Answer { return e.reconcile(t, e.k1, e.reopenRecord(t, rbrecord.QargiStop, 1)) })
			want(t, a, "error", rbrecord.OwnerSignature)
		} else {
			want(t, e.unchanged(t, stop), "error", rbrecord.BrokerDown)
		}
		if len(e.m.refused) != 1 || e.b.Down() == owner {
			t.Fatalf("owner %v, witness refusals %v, broker down %v", owner, e.m.refused, e.b.Down())
		}
	}
}
