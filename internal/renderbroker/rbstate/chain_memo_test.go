package rbstate

import (
	"bytes"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

type countingSigner struct {
	Signer
	calls int
}

func (s *countingSigner) Sign(message []byte) (rbsig.EdSignature, error) {
	s.calls++
	return s.Signer.Sign(message)
}

func TestReviewChainCost(t *testing.T) {
	e := newAdmitEnv(t, nil)
	delivered(t, e)
	config := e.storeConfig(t)
	e.commit(t, "renv-a", func(entry *Entry) {
		for int64(len(entry.Receipts)) < config.Limits.MaxReceiptsPerEnvelope-2 {
			if _, err := e.b.stopReceipt(config, e.m.now, entry, rbrecord.ReceiptFork,
				rbrecord.StopDetail{By: "broker", AtSequence: ptrTo(int64(1))}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.b.stopReceipt(config, e.m.now, entry, rbrecord.ReceiptCapReached,
			rbrecord.StopDetail{By: "broker"}); err != nil {
			t.Fatal(err)
		}
	})
	status := e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-1", "known_head": nil})
	reopen := e.k1.sign(t, e.reopenRecord(t, rbrecord.ReceiptFork, 2), reconcileNamespace, "sha512")
	signer := &countingSigner{Signer: e.signer}
	e.b.deps.Signer = signer
	checkStatus := func() {
		t.Helper()
		if a := e.b.Status(status, false); a.Kind != "stored" || a.Code != nil {
			t.Fatalf("status: %s %s", a.Kind, code(a))
		}
	}
	checkStatus()
	if int64(signer.calls) != config.Limits.MaxReceiptsPerEnvelope-1 {
		t.Fatalf("cold verification signed %d times", signer.calls)
	}
	signer.calls = 0
	if a := e.b.Reconcile(reopen); a.Kind != "receipt" || code(a) != rbrecord.OwnerReopened || len(a.Receipts) != 1 {
		t.Fatalf("reopen: %s %s", a.Kind, code(a))
	}
	checkStatus()
	if signer.calls != 1 {
		t.Errorf("append and status signed %d times, want 1", signer.calls)
	}
	signer.calls = 0
	checkStatus()
	if signer.calls != 0 {
		t.Errorf("unchanged status at capacity signed %d times", signer.calls)
	}
}

func TestChainMemoChangedReceipt(t *testing.T) {
	e := newAdmitEnv(t, nil)
	delivered(t, e)
	reported(t, e.status(t, "att-1", nil, false), "stored", "", "open", 1)
	e.commit(t, "renv-a", func(entry *Entry) {
		raw := entry.Receipts[0]
		// Both domains now agree on a legal timestamp the broker never signed.
		i := bytes.Index(raw, []byte(e.m.now))
		if i < 0 {
			t.Fatal("missing receipt timestamp")
		}
		raw[i+len(e.m.now)-2] = '1'
	})
	signer := &countingSigner{Signer: e.signer}
	e.b.deps.Signer = signer
	want(t, e.status(t, "att-1", nil, false), "error", rbrecord.StoreStale)
	if signer.calls != 1 {
		t.Fatalf("changed entry signed %d times", signer.calls)
	}
}

func TestChainMemoAfterStartup(t *testing.T) {
	e := newAdmitEnv(t, nil)
	e.boundsStop(t, "att-1", 1)
	signer := &countingSigner{Signer: e.signer}
	e.b.deps.Signer = signer
	want(t, e.b.Restart(), "recovered", "")
	if signer.calls == 0 {
		t.Fatal("startup did not verify the receipt")
	}
	signer.calls = 0
	reported(t, e.status(t, "att-1", nil, false), "stored", "", "stopped", 1)
	if signer.calls != 0 {
		t.Fatalf("status repeated %d signatures after full verification", signer.calls)
	}
}
