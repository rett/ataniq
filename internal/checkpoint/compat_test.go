package checkpoint_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
)

func seeded(label string) ed25519.PrivateKey {
	seed := sha256.Sum256([]byte(label))
	return ed25519.NewKeyFromSeed(seed[:])
}

// The older home's records are signed bytes. These digests were taken from the
// code before yield and reclaim existed; a witness that changes any of them
// would break a home that has not been upgraded.
var olderRecords = map[string]string{
	"claim request":   "37b687412e0952c44ab098ad7da5d7a08dfa44f798bd0cc0253fcc621272a273",
	"claim receipt":   "e5890624779ef02acdc7aa8533ee3d82171b1af38b9c518ab2aeb2605b3ea7d7",
	"advance request": "d0587c70fe8186d3c1e431164108bbf93540ac45ad78ef8a3eca4139f6a4479a",
	"advance receipt": "fc6a9b6294be004c2d435492c69b2820ff74219eac28615a9cfc320b00e2fc42",
	"read reply":      "162f99d7c06bba6dc5947b062cd6ac240741b23ed4cade49e155c0ae88d3fc00",
}

func TestOldHomeNewWitnessGolden(t *testing.T) {
	witness, home, session := seeded("golden witness"), seeded("golden home"), seeded("golden session")
	pin := witness.Public().(ed25519.PublicKey)
	w, err := cp.NewMemory("witness", 1, witness)
	if err != nil {
		t.Fatal(err)
	}
	slot := cp.Slot{Witness: "witness", Authority: "west", Store: "s"}
	homeID, err := cp.KeyID(home.Public().(ed25519.PublicKey))
	if err != nil {
		t.Fatal(err)
	}
	header, err := assignment.Header{Schema: 1, Authority: "west", Store: "s", LedgerID: "ledger", Incarnation: "incarnation", KeyID: homeID}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	e := cp.Enrollment{ID: cp.ID{1}, Slot: slot, HeaderBytes: header, HomePublicKey: home.Public().(ed25519.PublicKey)}
	if e.ProofOfPossession, err = cp.ProveEnrollment(home, e); err != nil {
		t.Fatal(err)
	}
	if err := w.Grant(slot, e.HomePublicKey, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Administration().Enroll(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	c, err := w.Connect(slot, home, session, pin)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	sum := func(b []byte) string { d := sha256.Sum256(b); return hex.EncodeToString(d[:]) }
	read := func(label byte) cp.State {
		q := cp.ReadRequest{Slot: slot, Challenge: cp.ID{label}}
		v, err := c.Read(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		if label == 2 {
			got["read reply"] = sum(v.Fresh.Body)
		}
		return v.Current
	}
	st := read(2)
	claim := cp.Claim{Mutation: cp.Mutation{ID: cp.ID{3}, Expected: st}, NewSessionPublicKey: session.Public().(ed25519.PublicKey)}
	body, err := claim.Body("")
	if err != nil {
		t.Fatal(err)
	}
	got["claim request"] = sum(body)
	r, err := c.Claim(t.Context(), claim)
	if err != nil {
		t.Fatal(err)
	}
	got["claim receipt"] = sum(r.Body)
	st = read(4)
	next := st.Head
	next.Sequence++
	next.Digest = sum([]byte("next"))
	advance := cp.Advance{Mutation: cp.Mutation{ID: cp.ID{5}, Expected: st}, Next: next}
	if body, err = advance.Body(""); err != nil {
		t.Fatal(err)
	}
	got["advance request"] = sum(body)
	if r, err = c.Advance(t.Context(), advance); err != nil {
		t.Fatal(err)
	}
	got["advance receipt"] = sum(r.Body)
	for name, want := range olderRecords {
		t.Logf("%q: %q,", name, got[name])
		if want != "" && got[name] != want {
			t.Errorf("%s changed: %s, want %s", name, got[name], want)
		}
	}
}
