package durable

import (
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"testing"
	"time"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
)

// The older home's records are signed bytes. These digests were taken from the
// code before yield and reclaim existed.
var olderRecords = map[string]string{
	"claim request":   "8c9c184a63579ce380ef88dfcd36ef38b6677bdb7f8856b3c9e45b3cc6896929",
	"claim receipt":   "6a102ad33e4d443c3ac9e1f4369bb7d911614baed090c4be748a7dc86eb87015",
	"advance request": "70b0ef6bec82c780b2788b4951ca3bfe884abb63475e72ed63532d5ff3a1f92e",
	"advance receipt": "b3c9b8f4cc1fc73e2298982a8b87de9d846afc58ef92d2be5f8073222a1dd7bb",
	"read reply":      "6f1a24a60579fd9e60143ab26a219cd044c65b6f843f26f02ff2f7baa16d5ceb",
}

func TestOldHomeNewWitnessGolden(t *testing.T) {
	witness, home, session := testKey("golden witness"), testKey("fixture home"), testKey("golden session")
	c := config(t, witness)
	w, err := Create(c)
	must(t, err)
	t.Cleanup(func() { must(t, w.Close()) })
	slot := cp.Slot{Witness: "witness", Authority: "west", Store: "s"}
	homeID, err := cp.KeyID(public(home))
	must(t, err)
	header, err := assignment.Header{Schema: 1, Authority: "west", Store: "s", LedgerID: "ledger", Incarnation: "incarnation", KeyID: homeID}.Bytes()
	must(t, err)
	e := cp.Enrollment{ID: cp.ID{1}, Slot: slot, HeaderBytes: header, HomePublicKey: public(home)}
	e.ProofOfPossession, err = cp.ProveEnrollment(home, e)
	must(t, err)
	must(t, w.Grant(slot, public(home), true))
	w.Inhibit(false)
	_, err = w.Administration().Enroll(t.Context(), e)
	must(t, err)
	client, err := w.Connect(slot, home, session, public(witness))
	must(t, err)
	got := map[string]string{}
	sum := func(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
	read := func(label byte) cp.State {
		v, err := client.Read(t.Context(), cp.ReadRequest{Slot: slot, Challenge: cp.ID{label}})
		must(t, err)
		if label == 2 {
			got["read reply"] = sum(v.Fresh.Body)
		}
		return v.Current
	}
	st := read(2)
	claim := cp.Claim{Mutation: cp.Mutation{ID: cp.ID{3}, Expected: st}, NewSessionPublicKey: public(session)}
	body, err := claim.Body("")
	must(t, err)
	got["claim request"] = sum(body)
	r, err := client.Claim(t.Context(), claim)
	must(t, err)
	got["claim receipt"] = sum(r.Body)
	st = read(4)
	next := st.Head
	next.Sequence++
	next.Digest = sum([]byte("next"))
	advance := cp.Advance{Mutation: cp.Mutation{ID: cp.ID{5}, Expected: st}, Next: next}
	body, err = advance.Body("")
	must(t, err)
	got["advance request"] = sum(body)
	r, err = client.Advance(t.Context(), advance)
	must(t, err)
	got["advance receipt"] = sum(r.Body)
	for name, want := range olderRecords {
		t.Logf("%q: %q,", name, got[name])
		if want != "" && got[name] != want {
			t.Errorf("%s changed: %s, want %s", name, got[name], want)
		}
	}
}

// A durable witness rebuilds the reclaim bookkeeping from its journal alone:
// the policy, the counts, the hold, the boot and launch records, and the
// obligation to close the session. Only the lease clock is not journaled.
func TestReclaimReplay(t *testing.T) {
	witness, home := testKey("replay witness"), testKey("fixture home")
	c := config(t, witness)
	w, err := Create(c)
	must(t, err)
	now := time.Unix(1_800_000_000, 0)
	slot := cp.Slot{Witness: "witness", Authority: "west", Store: "s"}
	homeID, err := cp.KeyID(public(home))
	must(t, err)
	header, err := assignment.Header{Schema: 1, Authority: "west", Store: "s", LedgerID: "ledger", Incarnation: "incarnation", KeyID: homeID}.Bytes()
	must(t, err)
	e := cp.Enrollment{ID: cp.ID{1}, Slot: slot, HeaderBytes: header, HomePublicKey: public(home)}
	e.ProofOfPossession, err = cp.ProveEnrollment(home, e)
	must(t, err)
	serve := func(w *Witness) {
		t.Helper()
		w.SetClock(func() time.Time { return now })
		w.SetNoticeReady(true)
		must(t, w.Grant(slot, public(home), true))
		w.Inhibit(false)
	}
	serve(w)
	_, err = w.Administration().Enroll(t.Context(), e)
	must(t, err)
	state := func(w *Witness) cp.State {
		t.Helper()
		v, err := w.Administration().Read(t.Context(), cp.ReadRequest{Slot: slot, Challenge: cp.ID{9}})
		must(t, err)
		return v.Current
	}
	connect := func(w *Witness, label string) (cp.SessionClient, []byte) {
		t.Helper()
		cl, err := w.Connect(slot, home, testKey("session "+label), public(witness))
		must(t, err)
		return cl.(cp.SessionClient), public(testKey("session " + label))
	}
	head := cp.LaunchHead{LogID: "log", Sequence: 3, ChainHash: hex.EncodeToString(make([]byte, 32))}
	id := func(n byte) cp.Mutation { return cp.Mutation{ID: cp.ID{n}, Expected: state(w)} }
	one, key1 := connect(w, "one")
	_, err = one.Claim(t.Context(), cp.Claim{Mutation: id(2), NewSessionPublicKey: key1, BootID: "boot", Launch: &head})
	must(t, err)
	// The owner's controls read the control position from a slot status, and
	// leave the slot's state alone.
	status := func(n byte) cp.SlotInfo {
		t.Helper()
		q := cp.ReadRequest{Slot: slot, Challenge: cp.ID{n}}
		v, err := w.Administration().(cp.SlotAdministration).SlotStatus(t.Context(), q)
		must(t, err)
		info, err := cp.VerifySlotView(public(witness), cp.OpSlotStatus, q, v)
		must(t, err)
		return info
	}
	control := func(n byte) cp.ControlMutation {
		t.Helper()
		return cp.ControlMutation{ID: cp.ID{n}, Expected: status(n).Position(slot)}
	}
	beforeOwner := state(w)
	_, err = w.Administration().(cp.SlotAdministration).SetPolicy(t.Context(), cp.PolicySet{ControlMutation: control(3), AutoReclaim: true})
	must(t, err)
	if state(w) != beforeOwner {
		t.Fatal("policy-set moved the slot state")
	}
	reclaim := func(label string, n byte, counter uint64) cp.SessionClient {
		t.Helper()
		now = now.Add(cp.SessionLease)
		cl, key := connect(w, label)
		_, err := cl.Reclaim(t.Context(), cp.Reclaim{Mutation: id(n), NewSessionPublicKey: key, Counter: counter, BootID: "boot", Class: cp.ClassRestart,
			Process: cp.Process{InvocationID: "invocation", PID: 7, Start: 1}, Local: cp.Local{RootDigest: hex.EncodeToString(make([]byte, 32)), Stage: cp.StageNone, Launch: head}})
		must(t, err)
		return cl
	}
	two := reclaim("two", 4, 1)
	_, err = two.Yield(t.Context(), cp.Yield{Mutation: id(5), Launch: head})
	must(t, err)
	three, key3 := connect(w, "three")
	_, err = three.Claim(t.Context(), cp.Claim{Mutation: id(6), NewSessionPublicKey: key3})
	must(t, err)
	beforeOwner = state(w)
	// The acknowledgement covers the reclaim and the claim after the yield the
	// owner read; the receipt records them, and a restart replays it.
	info := status(7)
	ack := cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: cp.ID{7}, Expected: info.Position(slot)}, Seen: info.Seen()}
	if ack.Seen.Count != 1 || ack.Seen.Digest == "" {
		t.Fatalf("status before the acknowledgement: %+v", info)
	}
	ackReceipt, err := w.Administration().(cp.SlotAdministration).AckReclaim(t.Context(), ack)
	must(t, err)
	if got, err := cp.VerifyControlReceipt(public(witness), ackReceipt); err != nil || got.Covered != ack.Seen {
		t.Fatalf("the receipt covers %+v, %v; the owner saw %+v", got.Covered, err, ack.Seen)
	}
	if state(w) != beforeOwner {
		t.Fatal("reclaim-ack moved the slot state")
	}
	reclaim("four", 8, 2)

	slotState := func(w *Witness) (cp.State, cp.Control, int64) {
		ctl := w.slots[slot].ctl.Clone()
		return w.slots[slot].state, *ctl, w.closingRecords
	}
	wantState, wantCtl, wantClosing := slotState(w)
	if wantCtl.Rev != 2 || wantCtl.Digest == "" || wantCtl.Reclaims != 2 || wantCtl.SinceAck != 1 || !wantCtl.Hold || wantCtl.HoldNext || !wantCtl.AutoReclaim || wantClosing != 2 {
		t.Fatalf("bookkeeping before restart: %+v closing %d", wantCtl, wantClosing)
	}
	must(t, w.Close())
	w, err = Open(c)
	must(t, err)
	t.Cleanup(func() { must(t, w.Close()) })
	gotState, gotCtl, gotClosing := slotState(w)
	if gotState != wantState || gotClosing != wantClosing || !reflect.DeepEqual(gotCtl, wantCtl) {
		t.Fatalf("replay differs:\n got %+v %+v %d\nwant %+v %+v %d", gotState, gotCtl, gotClosing, wantState, wantCtl, wantClosing)
	}
}
