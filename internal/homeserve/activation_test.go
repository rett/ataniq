package homeserve

import (
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/homegate"
)

func init() {
	addCases(homeCase{"ActivationInSnapshot", testActivationInSnapshot})
}

func (r *rig) snapshotActivationNow() homegate.Activation {
	r.t.Helper()
	body, err := r.be.Snapshot(r.ctx, r.session(), homegate.SnapshotRequest{Keys: homegate.Raw(`"all"`)})
	must(r.t, err)
	return body.Activation
}

func offState() activation.State {
	return activation.State{Status: activation.Off,
		Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "no managed activation record is installed"}}
}

func invalidState() activation.State {
	return activation.State{Status: activation.Invalid,
		Reason: &activation.Error{Reason: activation.ReasonInvalid, Detail: "signature: not valid for the pinned signer"}}
}

func testActivationInSnapshot(t *testing.T) {
	r := newRig(t)
	st := r.setRecord(r.record)
	if got := r.snapshotActivationNow(); got != (homegate.Activation{Present: true, Digest: st.Verified.Digest}) {
		t.Fatalf("a valid record: %+v", got)
	}
	calls := r.activationCalls()
	r.snapshotActivationNow()
	if r.activationCalls() != calls+1 {
		t.Fatal("a snapshot did not read the record exactly once")
	}
	other := r.record
	other.Home.Store = "another-store"
	for name, state := range map[string]activation.State{
		"off":            offState(),
		"off, no reason": {Status: activation.Off},
		"invalid":        invalidState(),
		"mismatched":     r.stateOf(other),
	} {
		r.setState(state)
		if got := r.snapshotActivationNow(); got != (homegate.Activation{}) {
			t.Fatalf("%s: %+v", name, got)
		}
	}
	// Rolled back: the home has seen a higher epoch.
	r.setRecord(r.record)
	r.epochs.seen = activation.Seen{Epoch: r.record.ActivationEpoch + 1, Digest: hexOf("later", 64)}
	if got := r.snapshotActivationNow(); got != (homegate.Activation{}) {
		t.Fatalf("rolled back: %+v", got)
	}
	// Reused: the seen epoch with another digest.
	r.epochs.seen = activation.Seen{Epoch: r.record.ActivationEpoch, Digest: hexOf("other", 64)}
	if got := r.snapshotActivationNow(); got != (homegate.Activation{}) {
		t.Fatalf("epoch reused: %+v", got)
	}
	// A record seen before, the same one: present.
	r.epochs.seen = activation.Seen{Epoch: r.record.ActivationEpoch, Digest: st.Verified.Digest}
	if got := r.snapshotActivationNow(); !got.Present {
		t.Fatal("the record already seen is not present")
	}
	if n := len(r.epochs.acceptCalls()); n != 0 {
		t.Fatalf("a snapshot accepted %d epochs", n)
	}
}
