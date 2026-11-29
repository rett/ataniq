package link

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link/internal/frame"
)

// A restarted home reclaims a lapsed session over the link: the refusal codes
// cross the wire, and the session-read proves possession of a session key.
func TestReclaimOverLink(t *testing.T) {
	f := newFixture(t, "witness")
	now := time.Unix(1_800_000_000, 0)
	f.w.SetClock(func() time.Time { return now })
	f.w.SetNoticeReady(true)
	state := f.enroll(t, f.w.Administration())
	e := f.serve(t)
	ctx := t.Context()
	first, err := e.Connect(ctx, f.slot, f.home, f.session)
	must(t, err)
	head := cp.LaunchHead{LogID: "log", Sequence: 4, ChainHash: "00000000000000000000000000000000000000000000000000000000000000aa"}
	r, err := first.Claim(ctx, cp.Claim{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: state}, NewSessionPublicKey: public(f.session), BootID: "boot", Launch: &head})
	must(t, err)
	a, err := cp.VerifyReceipt(f.pin, r)
	must(t, err)
	if a.LeaseSeconds != uint64(cp.SessionLease/time.Second) {
		t.Fatalf("claim receipt: %+v", a)
	}
	slots := f.w.Administration().(cp.SlotAdministration)
	sq := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{20}}
	sv, err := slots.SlotStatus(ctx, sq)
	must(t, err)
	status, err := cp.VerifySlotView(f.pin, cp.OpSlotStatus, sq, sv)
	must(t, err)
	policy := cp.PolicySet{ControlMutation: cp.ControlMutation{ID: cp.ID{3}, Expected: status.Position(f.slot)}, AutoReclaim: true}
	pr, err := slots.SetPolicy(ctx, policy)
	must(t, err)
	if pa, err := cp.VerifyControlReceipt(f.pin, pr); err != nil || pa.Position.Revision != 1 || !pa.AutoReclaim {
		t.Fatalf("policy receipt: %+v %v", pa, err)
	}
	// The owner's policy left the state the home holds exactly as it was.
	pa := a

	secondKey := key(t)
	second, err := e.Connect(ctx, f.slot, f.home, secondKey)
	must(t, err)
	reclaim := cp.Reclaim{
		Mutation: cp.Mutation{ID: cp.ID{4}, Expected: pa.State}, NewSessionPublicKey: public(secondKey), Counter: 1, BootID: "boot", Class: cp.ClassRestart,
		Process: cp.Process{InvocationID: "invocation", PID: 9, Start: 1},
		Local:   cp.Local{RootDigest: "00000000000000000000000000000000000000000000000000000000000000bb", Stage: cp.StageNone, Launch: head},
	}
	_, err = second.(cp.SessionClient).Reclaim(ctx, reclaim)
	var reason *cp.Reason
	if !errors.As(err, &reason) || reason.Kind != cp.LeaseLive || !errors.Is(err, cp.ErrRefused) {
		t.Fatalf("a live lease: %v", err)
	}
	// The honest process renews; a key that is not the session's does not.
	read := func(c cp.Client, label byte, signer ed25519.PrivateKey) cp.SlotInfo {
		t.Helper()
		q := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{label}}
		v, err := c.(cp.SessionClient).SessionRead(ctx, q)
		must(t, err)
		info, err := cp.VerifySlotView(f.pin, cp.OpSessionRead, q, v)
		must(t, err)
		if want, _ := cp.KeyID(public(signer)); info.Session != want {
			t.Fatalf("proved key %q, want %q", info.Session, want)
		}
		return info
	}
	if info := read(first, 10, f.session); !info.Renewed || info.Remaining != cp.SessionLease || !info.AutoReclaim || info.Cap != cp.ReclaimCap {
		t.Fatalf("session read of the holder: %+v", info)
	}
	if info := read(second, 11, secondKey); info.Renewed {
		t.Fatalf("a stranger's key renewed the lease: %+v", info)
	}
	now = now.Add(cp.SessionLease)
	rr, err := second.(cp.SessionClient).Reclaim(ctx, reclaim)
	must(t, err)
	ra, err := cp.VerifyReceipt(f.pin, rr)
	must(t, err)
	if ra.Operation != "reclaim" || ra.LeaseSeconds == 0 || ra.State.Head != pa.State.Head {
		t.Fatalf("reclaim receipt: %+v", ra)
	}
	// The hold crosses the wire as its signed code; the owner sees the same through slot-status.
	next := ra.State.Head
	next.Sequence++
	next.Digest = "00000000000000000000000000000000000000000000000000000000000000cc"
	_, err = second.Advance(ctx, cp.Advance{Mutation: cp.Mutation{ID: cp.ID{5}, Expected: ra.State}, Next: next})
	if !errors.As(err, &reason) || reason.Kind != cp.HoldUnacknowledged {
		t.Fatalf("advance under hold: %v", err)
	}
	if info := read(second, 12, secondKey); !info.Renewed || !info.Hold || info.Reclaims != 1 || info.LastDigest != cp.ReceiptDigest(rr) {
		t.Fatalf("session read after reclaim: %+v", info)
	}
	// Both signatures of a session-read count: a request that names one session
	// key but is signed by another proves nothing, and the witness refuses it.
	c := second.(*client)
	q := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{13}}
	body, err := cp.SlotRequestBody(cp.OpSessionRead, q, c.wid, public(secondKey))
	must(t, err)
	homeSig, err := c.keys.signHome(body)
	must(t, err)
	wrong, err := cp.Sign(cp.SessionNamespace, f.session, body) // the first process's key signs for the second's
	must(t, err)
	_, err = c.slotView(ctx, cp.OpSessionRead, q, frame.New(frame.SessionRead, body, c.keys.home, homeSig, wrong))
	if !errors.As(err, &reason) || reason.Kind != cp.Unauthorized {
		t.Fatalf("a session-read signed by another key: %v", err)
	}
}
