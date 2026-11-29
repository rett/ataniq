package checkpoint_test

import (
	"crypto/ed25519"
	"errors"
	"reflect"
	"strings"
	"testing"

	cp "ataniq/internal/checkpoint"
)

// A reclaim-ack names the reclaims the owner saw, and the saved request keeps
// them exactly. A policy-set names none, and neither form accepts the other's
// fields.
func TestReclaimAckIntent(t *testing.T) {
	slot := cp.Slot{Witness: "witness", Authority: "west", Store: "s"}
	m := cp.ControlMutation{ID: cp.ID{1}, Expected: cp.ControlPosition{Slot: slot}}
	digest := strings.Repeat("ab", 32)
	const wid = "witness-key"
	for _, seen := range []cp.ReclaimsSeen{{}, {Digest: digest}, {Count: 3, Digest: digest}} {
		q := cp.ReclaimAck{ControlMutation: m, Seen: seen}
		b, err := q.Body(wid)
		if err != nil {
			t.Fatalf("%+v: %v", seen, err)
		}
		back, err := cp.ParseIntent("reclaim-ack", wid, b)
		if err != nil || !reflect.DeepEqual(back, q) {
			t.Fatalf("round trip of %+v: %+v, %v", seen, back, err)
		}
		other := cp.ReclaimAck{ControlMutation: m, Seen: cp.ReclaimsSeen{Count: seen.Count + 1, Digest: digest}}
		if ob, _ := other.Body(wid); string(ob) == string(b) {
			t.Fatal("the saved request does not depend on the reclaims seen")
		}
	}
	for _, bad := range []cp.ReclaimsSeen{{Count: 1}, {Digest: "short"}, {Count: 1, Digest: strings.ToUpper(digest)}} {
		var reason *cp.Reason
		if _, err := (cp.ReclaimAck{ControlMutation: m, Seen: bad}).Body(wid); !errors.As(err, &reason) || reason.Kind != cp.InvalidRequest {
			t.Fatalf("%+v was accepted: %v", bad, err)
		}
	}
	// A reclaim-ack body without the seen values, or a policy-set with them, is not valid.
	p, err := cp.PolicySet{ControlMutation: m, AutoReclaim: true}.Body(wid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp.ParseIntent("reclaim-ack", wid, p); err == nil {
		t.Fatal("a policy-set body parsed as a reclaim-ack")
	}
	a, err := cp.ReclaimAck{ControlMutation: m}.Body(wid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cp.ParseIntent("policy-set", wid, a); err == nil {
		t.Fatal("a reclaim-ack body parsed as a policy-set")
	}
}

// A witness-signed control receipt whose request digest matches the saved
// request is still refused when what it says it did differs: a policy-set whose
// receipt carries another policy, a reclaim-ack whose receipt covers other
// reclaims (or a policy-set's receipt, which covers none), a hold that is not
// lifted, or a count that is not zero.
func TestMatchReceiptControlOutcome(t *testing.T) {
	seed := make([]byte, ed25519.SeedSize)
	seed[0] = 7
	key := ed25519.NewKeyFromSeed(seed)
	pin := key.Public().(ed25519.PublicKey)
	wid, err := cp.KeyID(pin)
	if err != nil {
		t.Fatal(err)
	}
	slot := cp.Slot{Witness: wid, Authority: "west", Store: "s"}
	const epoch = 4
	m := cp.ControlMutation{ID: cp.ID{9}, Expected: cp.ControlPosition{Slot: slot}}
	digest := strings.Repeat("cd", 32)
	other := strings.Repeat("ef", 32)
	sign := func(op string, body []byte, auto, hold bool, since uint64, covered *cp.ReclaimsSeen) cp.Receipt {
		t.Helper()
		b, err := cp.EncodeControlAck(cp.ControlAckInput{Operation: op, KeyID: wid, ID: m.ID, RequestDigest: cp.RequestDigest(body), Slot: slot,
			Epoch: epoch, JournalSequence: 1, Revision: 1, AutoReclaim: auto, Hold: hold, SinceAck: since, Covered: covered})
		if err != nil {
			t.Fatal(err)
		}
		sig, err := cp.Sign(cp.WitnessNamespace, key, b)
		if err != nil {
			t.Fatal(err)
		}
		return cp.Receipt{Body: b, Signature: sig}
	}
	refused := func(name string, op string, body []byte, r cp.Receipt) {
		t.Helper()
		if err := cp.MatchReceipt(pin, epoch, op, body, r); !errors.Is(err, cp.ErrUnknownOutcome) {
			t.Fatalf("%s: a receipt that differs from the request matched: %v", name, err)
		}
	}

	seen := cp.ReclaimsSeen{Count: 2, Digest: digest}
	ack, err := cp.ReclaimAck{ControlMutation: m, Seen: seen}.Body(wid)
	if err != nil {
		t.Fatal(err)
	}
	if err := cp.MatchReceipt(pin, epoch, "reclaim-ack", ack, sign("reclaim-ack", ack, false, false, 0, &seen)); err != nil {
		t.Fatalf("the receipt that says what the request asked did not match: %v", err)
	}
	for name, covered := range map[string]cp.ReclaimsSeen{
		"other count":  {Count: 3, Digest: digest},
		"other digest": {Count: 2, Digest: other},
	} {
		refused("reclaim-ack covering "+name, "reclaim-ack", ack, sign("reclaim-ack", ack, false, false, 0, &covered))
	}
	refused("reclaim-ack leaving the hold", "reclaim-ack", ack, sign("reclaim-ack", ack, false, true, 0, &seen))
	refused("reclaim-ack leaving a count", "reclaim-ack", ack, sign("reclaim-ack", ack, false, false, 1, &seen))
	refused("reclaim-ack answered by a policy-set receipt", "reclaim-ack", ack, sign("policy-set", ack, false, false, 0, nil))

	for _, auto := range []bool{true, false} {
		set, err := cp.PolicySet{ControlMutation: m, AutoReclaim: auto}.Body(wid)
		if err != nil {
			t.Fatal(err)
		}
		if err := cp.MatchReceipt(pin, epoch, "policy-set", set, sign("policy-set", set, auto, false, 0, nil)); err != nil {
			t.Fatalf("policy %v: the receipt that says what the request asked did not match: %v", auto, err)
		}
		refused("policy-set carrying the other policy", "policy-set", set, sign("policy-set", set, !auto, false, 0, nil))
	}
}
