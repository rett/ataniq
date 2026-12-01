package homeserve

import (
	"errors"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/homegate"
)

func init() {
	addCases(
		homeCase{"NoActivationNoRecord", testNoActivationNoRecord},
		homeCase{"ActivationInvalidRefused", testActivationInvalidRefused},
		homeCase{"ActivationWrongInstanceRefused", testActivationWrongInstanceRefused},
		homeCase{"ActivationWrongHomeRefused", testActivationWrongHomeRefused},
		homeCase{"ActivationWrongWitnessRefused", testActivationWrongWitnessRefused},
		homeCase{"ActivationEpochRollbackRefused", testActivationEpochRollbackRefused},
		homeCase{"ActivationProjectOutsideScope", testActivationProjectOutsideScope},
		homeCase{"ActivationDigestInRecord", testActivationDigestInRecord},
		homeCase{"DevWaiverShapeAccepted", testDevWaiverShapeAccepted},
		homeCase{"ActivationReaderDetailNotForwarded", testActivationReaderDetailNotForwarded},
	)
}

// offRefused binds and expects activation-off, no retry, with the detail's
// reason word, and no record.
func (r *rig) offRefused(n int, project, word string) {
	r.t.Helper()
	ref := r.bindRefused(r.body(reqID(n), project), homegate.CodeActivationOff)
	if ref.Retry || !strings.HasPrefix(ref.Detail, word) {
		r.t.Fatalf("activation-off %q (retry %v), want %q", ref.Detail, ref.Retry, word)
	}
}

func testNoActivationNoRecord(t *testing.T) {
	r := newRig(t)
	r.setState(offState())
	r.offRefused(1, "alpha", "absent")
	r.setState(activation.State{Status: activation.Off})
	r.offRefused(2, "alpha", "absent")
	if got := r.snapshotActivationNow(); got != (homegate.Activation{Present: false, Digest: ""}) {
		t.Fatalf("the snapshot's activation %+v", got)
	}
	if n := len(r.epochs.acceptCalls()); n != 0 {
		t.Fatalf("%d epochs accepted with no record", n)
	}
}

func testActivationInvalidRefused(t *testing.T) {
	r := newRig(t)
	r.setState(invalidState())
	r.offRefused(1, "alpha", "invalid")
}

// mismatches binds once per changed record and expects mismatch each time.
func (r *rig) mismatches(changes map[string]func(*activation.Record)) {
	r.t.Helper()
	n := 0
	for member, change := range changes {
		n++
		rec := r.validRecord()
		change(&rec)
		r.setRecord(rec)
		r.offRefused(n, "alpha", "mismatch: "+member)
		if got := r.snapshotActivationNow(); got.Present {
			r.t.Fatalf("%s: the snapshot shows the record present", member)
		}
	}
	r.setRecord(r.validRecord())
	r.bindOK(r.body(reqID(100), "alpha"))
}

func testActivationWrongInstanceRefused(t *testing.T) {
	r := newRig(t)
	r.mismatches(map[string]func(*activation.Record){
		"instance.authority":   func(rec *activation.Record) { rec.Instance.Authority = hexOf("another instance", 64) },
		"instance.incarnation": func(rec *activation.Record) { rec.Instance.Incarnation = hexOf("another incarnation", 32) },
	})
}

func testActivationWrongHomeRefused(t *testing.T) {
	r := newRig(t)
	r.mismatches(map[string]func(*activation.Record){
		"home.key_id":      func(rec *activation.Record) { rec.Home.KeyID = "SHA256:" + strings.Repeat("A", 43) },
		"home.ledger_id":   func(rec *activation.Record) { rec.Home.LedgerID = hexOf("another ledger", 32) },
		"home.store":       func(rec *activation.Record) { rec.Home.Store = "another-store" },
		"home.incarnation": func(rec *activation.Record) { rec.Home.Incarnation = hexOf("another home", 32) },
	})
}

func testActivationWrongWitnessRefused(t *testing.T) {
	r := newRig(t)
	r.mismatches(map[string]func(*activation.Record){
		"witness.slot.witness":      func(rec *activation.Record) { rec.Witness.Slot.Witness = "another-witness" },
		"witness.slot.authority":    func(rec *activation.Record) { rec.Witness.Slot.Authority = "another-authority" },
		"witness.slot.store":        func(rec *activation.Record) { rec.Witness.Slot.Store = "another-store" },
		"witness.slot_epoch":        func(rec *activation.Record) { rec.Witness.SlotEpoch++ },
		"witness.public_key_sha256": func(rec *activation.Record) { rec.Witness.PublicKeySHA256 = hexOf("another key", 64) },
	})
}

func testActivationEpochRollbackRefused(t *testing.T) {
	r := newRig(t)
	rec := r.validRecord()
	rec.ActivationEpoch = 4
	r.setRecord(rec)
	r.epochs.seen = activation.Seen{Epoch: 5, Digest: hexOf("five", 64)}
	r.offRefused(1, "alpha", "rollback")

	st := r.setRecord(r.validRecord())
	r.offRefused(2, "alpha", "rollback")

	r.epochs.seen = activation.Seen{Epoch: 4, Digest: hexOf("four", 64)}
	r.epochs.acceptErr = errors.New("disk full")
	r.offRefused(3, "alpha", "seen epoch not saved")
	r.epochs.acceptErr = nil
	r.epochs.seenErr = errors.New("unreadable")
	r.offRefused(4, "alpha", "seen epoch unreadable")
	r.epochs.seenErr = nil
	if n := len(r.epochs.acceptCalls()); n != 0 {
		t.Fatalf("%d epochs accepted by refused binds", n)
	}

	rec5 := r.bindOK(r.body(reqID(5), "alpha"))
	got := r.epochs.acceptCalls()
	want := activation.Seen{Epoch: 5, Digest: st.Verified.Digest}
	if len(got) != 1 || got[0] != want || rec5.ActivationDigest != want.Digest {
		t.Fatalf("accepted %+v, want %+v", got, want)
	}
}

func testActivationProjectOutsideScope(t *testing.T) {
	r := newRig(t, "alpha", "gamma")
	r.offRefused(1, "gamma", "out-of-scope")
	if got := r.snapshotActivationNow(); !got.Present {
		t.Fatal("the snapshot does not show the record present")
	}
	// alpha listed under another home only.
	rec := r.validRecord()
	rec.Scope = []activation.Scope{{Home: hexOf("another home", 64), Project: "alpha"}}
	r.setRecord(rec)
	r.offRefused(2, "alpha", "out-of-scope")
	if got := r.snapshotActivationNow(); !got.Present {
		t.Fatal("the snapshot does not show the record present")
	}
}

func testActivationDigestInRecord(t *testing.T) {
	r := newRig(t)
	calls := r.activationCalls()
	first := r.bindOK(r.body(reqID(1), "alpha"))
	if first.ActivationDigest != r.digest() || r.activationCalls() != calls+1 {
		t.Fatalf("digest %s, reads %d", first.ActivationDigest, r.activationCalls()-calls)
	}
	next := r.validRecord()
	next.ActivationEpoch++
	st := r.setRecord(next)
	b := r.body(reqID(2), "alpha")
	supersede(t, &b, first)
	calls = r.activationCalls()
	second := r.bindOK(b)
	if second.ActivationDigest != st.Verified.Digest || second.ActivationDigest == first.ActivationDigest ||
		r.activationCalls() != calls+1 {
		t.Fatal("the second record does not carry the new record's digest")
	}
	if got := r.epochs.acceptCalls(); len(got) != 2 || got[1].Epoch != next.ActivationEpoch {
		t.Fatalf("accepted %+v", got)
	}
}

func testDevWaiverShapeAccepted(t *testing.T) {
	r := newRig(t)
	rec := r.validRecord()
	rec.ProfileDigests, rec.Providers, rec.ReportDigest, rec.Builds = nil, nil, "", activation.Builds{}
	digest := activation.Digest([]byte("a dev waiver"))
	r.setState(activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: rec, Digest: digest, KeyID: ""}})
	if got := r.snapshotActivationNow(); got != (homegate.Activation{Present: true, Digest: digest}) {
		t.Fatalf("the snapshot's activation %+v", got)
	}
	if got := r.bindOK(r.body(reqID(1), "alpha")); got.ActivationDigest != digest {
		t.Fatal("the record does not carry the waiver's digest")
	}
}

// testActivationReaderDetailNotForwarded: the detail of a record the reader
// refused could name what the file holds (the decoder no longer echoes an
// unknown member's name, and a later reader might), so the home forwards
// the reason word alone; the details of its own checks
// name schema members only and are forwarded.
func testActivationReaderDetailNotForwarded(t *testing.T) {
	const marker = "zz-secret-marker-7f3a"
	r := newRig(t)
	_, decodeErr := activation.Decode([]byte(`{"` + marker + `":"x"}` + "\n"))
	var decoded *activation.Error
	if !errors.As(decodeErr, &decoded) {
		t.Fatalf("the case needs a decoder error: %v", decodeErr)
	}
	if strings.Contains(decoded.Detail, marker) {
		t.Fatalf("the decoder echoes the unknown member's name: %q", decoded.Detail)
	}
	states := []activation.State{
		{Status: activation.Invalid, Reason: decoded},
		{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: marker + ": unknown member"}},
		{Status: activation.Invalid, Reason: &activation.Error{Reason: "devlaunch-sunset", Detail: marker}},
		{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: marker}},
		{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.Reason(marker + " and more: words"), Detail: "x"}},
	}
	for i, st := range states {
		r.setState(st)
		ref := r.bindRefused(r.body(reqID(i+1), "alpha"), homegate.CodeActivationOff)
		if strings.Contains(ref.Detail, marker) || strings.Contains(ref.Detail, ":") {
			t.Errorf("state %d: the refusal forwards %q", i, ref.Detail)
		}
	}
	// A check of the home's own still names its member.
	rec := r.validRecord()
	rec.Home.Store = "another-store"
	r.setRecord(rec)
	r.offRefused(len(states)+1, "alpha", "mismatch: home.store")
}
