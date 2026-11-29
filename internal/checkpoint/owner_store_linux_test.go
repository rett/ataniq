package checkpoint_test

import (
	"context"
	"crypto/ed25519"
	"os"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
)

// The owner's reclaim controls, policy-set and reclaim-ack, have their own
// revision and receipt chain. A running home (enrollment.Store) proves its place
// with the slot's State, Revision and LastReceiptDigest included, and treats any
// difference as a lost fence, so an owner control operation must never move
// State: the home's next advance has to succeed, and so must an older home's.

type storeFixture struct {
	t                      *testing.T
	ctx                    context.Context
	root                   enrollment.FileRoot
	home, session, witness ed25519.PrivateKey
	w                      *cp.Memory
	slot                   cp.Slot
	client                 cp.Client
	b                      enrollment.Binding
}

func newStoreFixture(t *testing.T) *storeFixture {
	t.Helper()
	gen := func() ed25519.PrivateKey {
		_, k, err := ed25519.GenerateKey(nil)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	f := &storeFixture{t: t, ctx: t.Context(), root: enrollment.FileRoot{Path: t.TempDir()}, home: gen(), session: gen(), witness: gen(),
		slot: cp.Slot{Witness: "w", Authority: "a", Store: "store"}}
	must(t, os.Chmod(f.root.Path, 0700))
	var err error
	f.w, err = cp.NewMemory(f.slot.Witness, 1, f.witness)
	must(t, err)
	must(t, f.w.Grant(f.slot, f.home.Public().(ed25519.PublicKey), true))
	f.client, err = f.w.Connect(f.slot, f.home, f.session, f.witness.Public().(ed25519.PublicKey))
	must(t, err)
	f.b, err = enrollment.Enroll(f.ctx, f.root, f.w.Administration(), f.slot, 1, f.home, f.witness.Public().(ed25519.PublicKey), nil)
	must(t, err)
	f.w.SetNoticeReady(true)
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *storeFixture) open() *enrollment.Store {
	f.t.Helper()
	s, err := enrollment.Start(f.ctx, f.root, f.b, f.client, f.session, nil)
	must(f.t, err)
	f.t.Cleanup(func() { must(f.t, s.Close()) })
	return s
}

// reconnect is the next process: a new session key, claiming after the last one.
func (f *storeFixture) reconnect() {
	f.t.Helper()
	_, key, err := ed25519.GenerateKey(nil)
	must(f.t, err)
	f.session = key
	f.client, err = f.w.Connect(f.slot, f.home, f.session, f.witness.Public().(ed25519.PublicKey))
	must(f.t, err)
}

func (f *storeFixture) state() cp.State {
	f.t.Helper()
	v, err := f.w.Administration().Read(f.ctx, cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{1}})
	must(f.t, err)
	return v.Current
}

var challenge byte = 10

// info is the owner's challenged, signed slot status.
func (f *storeFixture) info() cp.SlotInfo {
	f.t.Helper()
	challenge++
	q := cp.ReadRequest{Slot: f.slot, Challenge: cp.ID{challenge}}
	v, err := f.w.Administration().(cp.SlotAdministration).SlotStatus(f.ctx, q)
	must(f.t, err)
	info, err := cp.VerifySlotView(f.witness.Public().(ed25519.PublicKey), cp.OpSlotStatus, q, v)
	must(f.t, err)
	return info
}

// control is the control mutation the owner builds from what it read.
func (f *storeFixture) control() cp.ControlMutation {
	f.t.Helper()
	challenge++
	return cp.ControlMutation{ID: cp.ID{challenge, 1}, Expected: f.info().Position(f.slot)}
}

func (f *storeFixture) policy(on bool) {
	f.t.Helper()
	before := f.state()
	_, err := f.w.Administration().(cp.SlotAdministration).SetPolicy(f.ctx, cp.PolicySet{ControlMutation: f.control(), AutoReclaim: on})
	must(f.t, err)
	if f.state() != before {
		f.t.Fatal("policy-set changed the slot state")
	}
}

func (f *storeFixture) acknowledge() {
	f.t.Helper()
	before := f.state()
	info := f.info() // the control position and the reclaims it shows are read together
	challenge++
	q := cp.ReclaimAck{ControlMutation: cp.ControlMutation{ID: cp.ID{challenge, 1}, Expected: info.Position(f.slot)}, Seen: info.Seen()}
	_, err := f.w.Administration().(cp.SlotAdministration).AckReclaim(f.ctx, q)
	must(f.t, err)
	if f.state() != before {
		f.t.Fatal("reclaim-ack changed the slot state")
	}
}

// advance appends one signed event through the store and advances the witness.
func (f *storeFixture) advance(s *enrollment.Store, project string) {
	f.t.Helper()
	l, err := s.Ledger()
	must(f.t, err)
	h := assignment.Head{Key: assignment.Key{Home: f.slot.Authority, Project: project, Role: "lead"}}
	c := assignment.Command{Kind: assignment.Seed, Expected: h, RequestID: "request", TransferID: "transfer", Actor: "owner", Authorization: "approval",
		Candidate: assignment.Binding{Kind: "legacy", ID: "holder", Authority: h.Key.Home, Store: "store", Incarnation: "incarnation", Conversation: "conversation"}}
	for _, item := range [][3]string{{"enrollment", "holder", "verified"}, {"route", "qargi", "enabled"}} {
		c.Evidence = append(c.Evidence, assignment.Evidence{Kind: item[0], Subject: item[1], Outcome: item[2], Issuer: "owner", Revision: "one",
			Digest: strings.Repeat("a", 64), Scope: h, TransferID: c.TransferID})
	}
	e, _, err := assignment.Decide(l, c)
	must(f.t, err)
	signer, err := wire.NewSigner(f.b.Header, f.home)
	must(f.t, err)
	body, err := e.SigningBytes()
	must(f.t, err)
	e.Signature, err = signer.Sign(f.b.Header, body)
	must(f.t, err)
	if _, err := enrollment.AppendAndAdvance(f.ctx, s, *e); err != nil {
		f.t.Fatalf("advance after an owner control operation: %v", err)
	}
}

func TestOwnerControlThenAdvance(t *testing.T) {
	t.Run("PolicyThenAdvance", func(t *testing.T) {
		f := newStoreFixture(t)
		s := f.open()
		f.advance(s, "first")
		f.policy(true)
		// The writer read its state before the owner acted; its next advance
		// must still find that state at the witness.
		f.advance(s, "after policy on")
		f.policy(false)
		f.advance(s, "after policy off")
	})
	t.Run("AckThenAdvance", func(t *testing.T) {
		f := newStoreFixture(t)
		s := f.open()
		f.advance(s, "first")
		// The session ends by a yield and the next process claims after it, which
		// puts the slot under the advance hold until the owner acknowledges.
		head := cp.LaunchHead{LogID: "log", Sequence: 1, ChainHash: strings.Repeat("a", 64)}
		_, err := f.client.(cp.SessionClient).Yield(f.ctx, cp.Yield{Mutation: cp.Mutation{ID: cp.ID{2}, Expected: f.state()}, Launch: head})
		must(t, err)
		must(t, s.Close())
		f.reconnect()
		next := f.open()
		if !f.info().Hold {
			t.Fatal("a claim after a yield did not take the hold")
		}
		f.acknowledge()
		if f.info().Hold {
			t.Fatal("the acknowledgement left the hold")
		}
		f.advance(next, "after ack")
		// An acknowledgement with nothing left to acknowledge changes nothing either.
		f.acknowledge()
		f.advance(next, "after second ack")
	})
	t.Run("OlderHomePolicyThenAdvance", func(t *testing.T) {
		f := newStoreFixture(t)
		// The stand-in for a home built before the reclaim operations: it holds
		// nothing but the older client capabilities.
		f.client = struct{ cp.Client }{f.client}
		s := f.open()
		f.advance(s, "first")
		f.policy(true)
		f.advance(s, "after policy on")
		f.acknowledge()
		f.advance(s, "after ack")
	})
}
