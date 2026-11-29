package link

import (
	"bytes"
	"errors"
	"testing"

	cp "ataniq/internal/checkpoint"
)

// A second process submits the first process's advance with the proof the
// first one signed: it never holds the first key.
func TestSubmitStagedAdvance(t *testing.T) {
	f := newFixture(t, "witness")
	state := f.enroll(t, f.w.Administration())
	e := f.serve(t)
	ctx := t.Context()
	first, err := e.Connect(ctx, f.slot, f.home, f.session)
	must(t, err)
	r, err := first.Claim(ctx, cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: state}, NewSessionPublicKey: public(f.session)})
	must(t, err)
	claimed, err := cp.VerifyReceipt(f.pin, r)
	must(t, err)

	next := claimed.State.Head
	next.Sequence++
	next.Digest = "00000000000000000000000000000000000000000000000000000000000000dd"
	q := cp.Advance{Mutation: cp.Mutation{ID: cp.ID{3}, Expected: claimed.State}, Next: next}
	intent, err := cp.AdvanceBody(q)
	must(t, err)
	proof, err := cp.Sign(cp.SessionNamespace, f.session, intent)
	must(t, err)

	otherKey := key(t)
	second, err := e.Connect(ctx, f.slot, f.home, otherKey)
	must(t, err)
	sub, ok := second.(StagedSubmitter)
	if !ok {
		t.Fatalf("%T cannot submit a stored proof", second)
	}

	// A proof of another key is refused and changes nothing.
	wrong, err := cp.Sign(cp.SessionNamespace, otherKey, intent)
	must(t, err)
	var reason *cp.Reason
	if _, err = sub.SubmitAdvance(ctx, q, wrong); !errors.As(err, &reason) || reason.Kind != cp.Unauthorized {
		t.Fatalf("a proof of a foreign session: %v", err)
	}
	if _, err = sub.SubmitAdvance(ctx, q, nil); !errors.As(err, &reason) || reason.Kind != cp.InvalidRequest {
		t.Fatalf("an empty proof: %v", err)
	}
	foreign := q
	foreign.Expected.Slot.Store = "elsewhere"
	if _, err = sub.SubmitAdvance(ctx, foreign, proof); !errors.As(err, &reason) || reason.Kind != cp.Unauthorized {
		t.Fatalf("another slot: %v", err)
	}

	got, err := sub.SubmitAdvance(ctx, q, proof)
	must(t, err)
	ack, err := cp.VerifyReceipt(f.pin, got)
	must(t, err)
	if ack.Operation != "advance" || ack.State.Head != next || ack.State.SessionKeyID != claimed.State.SessionKeyID {
		t.Fatalf("receipt of the stored proof: %+v", ack)
	}
	if err := cp.MatchReceipt(f.pin, 1, "advance", intent, got); err != nil {
		t.Fatal(err)
	}

	// An exact resubmission returns the original receipt without a second change.
	again, err := sub.SubmitAdvance(ctx, q, proof)
	must(t, err)
	if !bytes.Equal(again.Body, got.Body) {
		t.Fatal("a resubmission committed a second receipt")
	}
}
