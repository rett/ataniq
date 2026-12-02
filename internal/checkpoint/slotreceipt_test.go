package checkpoint_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
)

// receiptWorld is one slot of a checkpoint.Memory witness, enrolled and
// claimed in the new form (with a boot), and its home's session client.
type receiptWorld struct {
	t       *testing.T
	ctx     context.Context
	w       *cp.Memory
	witness ed25519.PrivateKey
	pin     ed25519.PublicKey
	slot    cp.Slot
	state   cp.State
	session ed25519.PrivateKey
	c       cp.SessionClient
}

func srKey(label string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte("slot receipt test key " + label))
	return ed25519.NewKeyFromSeed(seed[:])
}
func srPub(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }
func srID(label string) cp.ID                      { return sha256.Sum256([]byte("slot receipt test " + label)) }

func srCheck(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func newReceiptWorld(t *testing.T) *receiptWorld {
	t.Helper()
	f := &receiptWorld{t: t, ctx: t.Context(), witness: srKey("witness"), slot: cp.Slot{Witness: "test-witness", Authority: "test-authority", Store: "test-store"}}
	f.pin = srPub(f.witness)
	var err error
	f.w, err = cp.NewMemory(f.slot.Witness, 1, f.witness)
	srCheck(t, err)
	home := srKey("home")
	f.session = srKey("session")
	homeID, err := cp.KeyID(srPub(home))
	srCheck(t, err)
	header := assignment.Header{Schema: 1, Authority: f.slot.Authority, Store: f.slot.Store, LedgerID: "test-ledger", Incarnation: "test-incarnation", KeyID: homeID}
	raw, err := header.Bytes()
	srCheck(t, err)
	e := cp.Enrollment{ID: srID("enroll"), Slot: f.slot, HeaderBytes: raw, HomePublicKey: srPub(home)}
	e.ProofOfPossession, err = cp.ProveEnrollment(home, e)
	srCheck(t, err)
	srCheck(t, f.w.Grant(f.slot, srPub(home), true))
	r, err := f.w.Administration().Enroll(f.ctx, e)
	srCheck(t, err)
	a, err := cp.VerifyReceipt(f.pin, r)
	srCheck(t, err)
	c, err := f.w.Connect(f.slot, home, f.session, f.pin)
	srCheck(t, err)
	f.c = c.(cp.SessionClient)
	launch := cp.LaunchHead{LogID: "test-launch-log", Sequence: 1, ChainHash: strings.Repeat("ab", 32)}
	r, err = f.c.Claim(f.ctx, cp.Claim{Mutation: cp.Mutation{ID: srID("claim"), Expected: a.State}, NewSessionPublicKey: srPub(f.session),
		BootID: "test-boot-one", Launch: &launch})
	srCheck(t, err)
	a, err = cp.VerifyReceipt(f.pin, r)
	srCheck(t, err)
	f.state = a.State
	return f
}

// read makes a session read with the challenge.
func (f *receiptWorld) read(ch cp.ID) (cp.View, error) {
	f.t.Helper()
	return f.c.SessionRead(f.ctx, cp.ReadRequest{Slot: f.slot, Challenge: ch})
}

func (f *receiptWorld) mustRead(ch cp.ID) cp.View {
	f.t.Helper()
	v, err := f.read(ch)
	srCheck(f.t, err)
	return v
}

// wantRefused says that err is a checkpoint refusal and nothing was returned.
func wantRefused(t *testing.T, what string, st cp.State, ch cp.ID, info cp.SlotInfo, err error) {
	t.Helper()
	if !errors.Is(err, cp.ErrRefused) {
		t.Errorf("%s: got %v, want a refusal", what, err)
	}
	if st != (cp.State{}) || ch != (cp.ID{}) || info.Session != "" || info.BootID != "" || info.Renewed {
		t.Errorf("%s: a refusal returned values", what)
	}
}

func TestSlotReceipt(t *testing.T) {
	t.Run("OpensAMemoryRead", func(t *testing.T) {
		f := newReceiptWorld(t)
		ch := srID("a chosen challenge")
		v := f.mustRead(ch)
		want, err := cp.VerifySlotView(f.pin, cp.OpSessionRead, cp.ReadRequest{Slot: f.slot, Challenge: ch}, v)
		srCheck(t, err)
		st, got, info, err := cp.VerifySlotReceipt(f.pin, cp.OpSessionRead, f.slot, v.Fresh)
		srCheck(t, err)
		if st != v.Current || st != f.state {
			t.Error("the opened state is not the view's")
		}
		if got != ch {
			t.Error("the opened challenge is not the read's")
		}
		sessionID, err := cp.KeyID(srPub(f.session))
		srCheck(t, err)
		if (info.LastLaunch == nil) != (want.LastLaunch == nil) || info.LastLaunch != nil && *info.LastLaunch != *want.LastLaunch {
			t.Error("the information's launch head is not VerifySlotView's")
		}
		info.LastLaunch, want.LastLaunch = nil, nil
		if info != want || info.Session != sessionID || !info.Renewed || info.BootID != "test-boot-one" {
			t.Errorf("the information is not VerifySlotView's, or not the read's")
		}
	})

	t.Run("TextRoundTrip", func(t *testing.T) {
		f := newReceiptWorld(t)
		r := f.mustRead(srID("round trip")).Fresh
		back, err := cp.ParseReceiptText(cp.ReceiptText(r))
		srCheck(t, err)
		if !bytes.Equal(back.Body, r.Body) || !bytes.Equal(back.Signature, r.Signature) {
			t.Error("the receipt does not round-trip through its text")
		}
		// A written-out body and signature give the written-out text.
		written := cp.Receipt{Body: []byte(`{"a":1}`), Signature: []byte("c2lnbmF0dXJl")}
		if got := cp.ReceiptText(written); got != "eyJhIjoxfQ.c2lnbmF0dXJl" {
			t.Errorf("the text is %q", got)
		}
		back, err = cp.ParseReceiptText("eyJhIjoxfQ.c2lnbmF0dXJl")
		srCheck(t, err)
		if string(back.Body) != `{"a":1}` || string(back.Signature) != "c2lnbmF0dXJl" {
			t.Error("the written-out text does not parse to its receipt")
		}
	})

	t.Run("TextRefusesOtherSpellings", func(t *testing.T) {
		good := "eyJhIjoxfQ.c2lnbmF0dXJl"
		bad := []string{"", ".", "abc", "abc.", ".abc", "a=b.c", "abc.d.e", "ab+c.def", "eyJhIjoxfQ==.c2lnbmF0dXJl", "eyJhIjoxfQ.c2lnbmF0dXJl=", "ab/c.def"}
		dot := strings.IndexByte(good, '.')
		for _, br := range []string{"\r", "\n", "\r\n"} {
			bad = append(bad, br+good, good+br, good[:dot]+br+good[dot:], good[:dot+1]+br+good[dot+1:],
				good[:dot]+br+"."+br+good[dot+1:])
		}
		for _, text := range bad {
			if _, err := cp.ParseReceiptText(text); !errors.Is(err, cp.ErrRefused) {
				t.Errorf("ParseReceiptText(%q): %v", text, err)
			}
		}
	})

	t.Run("BadSignatureRefused", func(t *testing.T) {
		f := newReceiptWorld(t)
		v := f.mustRead(srID("signature"))
		r := v.Fresh
		other := srKey("another witness")
		otherSig, err := cp.Sign(cp.WitnessNamespace, other, r.Body)
		srCheck(t, err)
		changed := bytes.Clone(r.Body)
		changed[len(changed)/2] ^= 1
		// A body that is not canonical JSON (a space after its first brace),
		// signed by the pinned key.
		loose := append([]byte("{ "), r.Body[1:]...)
		looseSig, err := cp.Sign(cp.WitnessNamespace, f.witness, loose)
		srCheck(t, err)
		// The same body signed by the pinned key in another namespace.
		homeSig, err := cp.Sign(cp.HomeNamespace, f.witness, r.Body)
		srCheck(t, err)
		for what, bad := range map[string]cp.Receipt{
			"another key":          {Body: r.Body, Signature: otherSig},
			"a body byte changed":  {Body: changed, Signature: r.Signature},
			"the signature cut":    {Body: r.Body, Signature: r.Signature[:len(r.Signature)-1]},
			"a non-canonical body": {Body: loose, Signature: looseSig},
			"another namespace":    {Body: r.Body, Signature: homeSig},
			"no signature":         {Body: r.Body},
		} {
			st, ch, info, err := cp.VerifySlotReceipt(f.pin, cp.OpSessionRead, f.slot, bad)
			wantRefused(t, what, st, ch, info, err)
		}
		// A pin that is not a key is refused with KeyID's error.
		st, ch, info, err := cp.VerifySlotReceipt(f.pin[:16], cp.OpSessionRead, f.slot, r)
		wantRefused(t, "a short pin", st, ch, info, err)
	})

	t.Run("OtherSlotRefused", func(t *testing.T) {
		f := newReceiptWorld(t)
		r := f.mustRead(srID("other slot")).Fresh
		for what, slot := range map[string]cp.Slot{
			"witness":   {Witness: "other-witness", Authority: f.slot.Authority, Store: f.slot.Store},
			"authority": {Witness: f.slot.Witness, Authority: "other-authority", Store: f.slot.Store},
			"store":     {Witness: f.slot.Witness, Authority: f.slot.Authority, Store: "other-store"},
		} {
			st, ch, info, err := cp.VerifySlotReceipt(f.pin, cp.OpSessionRead, slot, r)
			wantRefused(t, "another "+what, st, ch, info, err)
		}
	})

	t.Run("OtherOperationRefused", func(t *testing.T) {
		f := newReceiptWorld(t)
		session := f.mustRead(srID("session read")).Fresh
		admin, ok := f.w.Administration().(cp.SlotAdministration)
		if !ok {
			t.Fatal("the memory witness offers no slot status")
		}
		status, err := admin.SlotStatus(f.ctx, cp.ReadRequest{Slot: f.slot, Challenge: srID("slot status")})
		srCheck(t, err)
		if _, _, _, err := cp.VerifySlotReceipt(f.pin, cp.OpSlotStatus, f.slot, status.Fresh); err != nil {
			t.Fatalf("the slot status does not open as one: %v", err)
		}
		st, ch, info, err := cp.VerifySlotReceipt(f.pin, cp.OpSessionRead, f.slot, status.Fresh)
		wantRefused(t, "a slot-status opened as a session-read", st, ch, info, err)
		st, ch, info, err = cp.VerifySlotReceipt(f.pin, cp.OpSlotStatus, f.slot, session)
		wantRefused(t, "a session-read opened as a slot-status", st, ch, info, err)
	})

	t.Run("InhibitedIsUnavailable", func(t *testing.T) {
		f := newReceiptWorld(t)
		f.w.Inhibit(true)
		ch := srID("inhibited")
		v, err := f.read(ch)
		if err != cp.ErrUnavailable {
			t.Fatalf("the inhibited read: %v", err)
		}
		st, got, info, err := cp.VerifySlotReceipt(f.pin, cp.OpSessionRead, f.slot, v.Fresh)
		if err != cp.ErrUnavailable {
			t.Fatalf("got %v, want ErrUnavailable", err)
		}
		if st != f.state || got != ch || info.Renewed || info.Session == "" {
			t.Error("the inhibited view did not return its state, challenge and information")
		}
	})
}
