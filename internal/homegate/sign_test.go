package homegate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
)

func seedKey(b byte) ed25519.PrivateKey {
	seed := make([]byte, ed25519.SeedSize)
	for i := range seed {
		seed[i] = b + byte(i)
	}
	return ed25519.NewKeyFromSeed(seed)
}

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

func testHello() Hello {
	return Hello{ProtoMin: 1, ProtoMax: 1, Authority: strings.Repeat("a", 64), Incarnation: "inc", Store: "ataniqd",
		KeyID: "SHA256:key", ClientNonce: strings.Repeat("01", 32)}
}

func testHome() HelloHomeBody {
	return HelloHomeBody{Proto: 1, Ledger: Ledger{Authority: strings.Repeat("b", 64), Store: "home", Incarnation: "li", LedgerID: "id"},
		LogID: "log", HomeKeyID: "SHA256:home", ServerNonce: strings.Repeat("02", 32)}
}

func TestTranscript(t *testing.T) {
	h, home := testHello(), testHome()
	tr, err := transcript(h, home)
	if err != nil {
		t.Fatal(err)
	}
	hb, _ := frame.Marshal(h, frame.MaxFrame)
	hhb, _ := frame.Marshal(home, frame.MaxFrame)
	if want := sha256.Sum256(append(hb, hhb...)); tr != Transcript(want) {
		t.Fatalf("T is not SHA-256(hello ‖ hello-home without sig): %s", tr)
	}
	// Every member of either part moves T.
	h2 := h
	h2.ClientNonce = strings.Repeat("03", 32)
	home2 := home
	home2.ServerNonce = strings.Repeat("04", 32)
	for name, other := range map[string]func() (Transcript, error){
		"client nonce": func() (Transcript, error) { return transcript(h2, home) },
		"server nonce": func() (Transcript, error) { return transcript(h, home2) },
	} {
		got, err := other()
		if err != nil || got == tr {
			t.Errorf("%s did not change T: %v", name, err)
		}
	}
	// The signature is not part of it: the signed struct marshals the same
	// members plus home_sig, and T uses the body alone.
	signed, _ := frame.Marshal(HelloHome{home, "sig"}, frame.MaxFrame)
	if !strings.Contains(string(signed), `"home_sig":"sig"`) || strings.Contains(string(hhb), "home_sig") {
		t.Fatalf("signature placement: %s / %s", signed, hhb)
	}
}

func TestChallenge(t *testing.T) {
	tr, _ := transcript(testHello(), testHome())
	nonce := []byte("nonce-bytes")
	got := tr.Challenge(nonce)
	h := sha256.New()
	h.Write([]byte("ataniq.homegate.challenge.v1\x00"))
	h.Write(nonce)
	h.Write(tr[:])
	if hex.EncodeToString(got[:]) != hex.EncodeToString(h.Sum(nil)) {
		t.Fatal("challenge is not SHA-256(domain ‖ nonce ‖ T)")
	}
	if tr.Challenge([]byte("other")) == got {
		t.Fatal("the nonce does not bind the challenge")
	}
	other := tr
	other[0] ^= 1
	if other.Challenge(nonce) == got {
		t.Fatal("the transcript does not bind the challenge")
	}
}

func TestSignedMessages(t *testing.T) {
	tr, _ := transcript(testHello(), testHome())
	body := RefusedBody{Seq: 3, Code: CodeBusy, Detail: "d", Retry: true, RetryAfterMS: 250}
	m3, err := replyMessage(tr, 3, body, frame.MaxFrame)
	if err != nil {
		t.Fatal(err)
	}
	canon, _ := frame.Marshal(body, frame.MaxFrame)
	want := append(append(append([]byte(nil), tr[:]...), 0, 0, 0, 0, 0, 0, 0, 3), canon...)
	if string(m3) != string(want) {
		t.Fatalf("reply message %x, want T ‖ be64(seq) ‖ body", m3)
	}
	m4, _ := replyMessage(tr, 4, body, frame.MaxFrame)
	if string(m3) == string(m4) {
		t.Fatal("the sequence number is not in the message")
	}
	rb := ReadyBody{SessionKeyID: "s", Fence: 1, Witness: WitnessView{State: "active"}}
	rm, _ := readyMessage(tr, rb)
	rc, _ := frame.Marshal(rb, frame.MaxFrame)
	if string(rm) != string(append(append([]byte(nil), tr[:]...), rc...)) {
		t.Fatal("ready message is not T ‖ body")
	}
	// A signature binds a reply to its connection.
	key := seedKey(9)
	s := KeySigner(key)
	sig, err := s.Sign(NamespaceReply, m3)
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.VerifyNamespace(pubOf(key), NamespaceReply, m3, sig); err != nil {
		t.Fatal(err)
	}
	moved := tr
	moved[1] ^= 1
	mm, _ := replyMessage(moved, 3, body, frame.MaxFrame)
	if wire.VerifyNamespace(pubOf(key), NamespaceReply, mm, sig) == nil {
		t.Fatal("a reply verified under another connection's transcript")
	}
}

func TestSignerChecks(t *testing.T) {
	a, b := seedKey(1), seedKey(2)
	if err := checkSigner(KeySigner(a), pubOf(a), NamespaceHome); err != nil {
		t.Fatal(err)
	}
	if err := checkSigner(KeySigner(a), pubOf(b), NamespaceHome); err == nil {
		t.Fatal("a signer for another key passed its check")
	}
	failing := SignerFunc(func(string, []byte) (string, error) { return "", errors.New("no key") })
	if err := checkSigner(failing, pubOf(a), NamespaceHome); err == nil {
		t.Fatal("a failing signer passed its check")
	}
	if KeyID(pubOf(a)) != wire.KeyID(pubOf(a)) || KeyID(pubOf(a)) == KeyID(pubOf(b)) {
		t.Fatal("key ids")
	}
}

func TestRequestDigest(t *testing.T) {
	a := BindLaunchBody{RequestID: "r1", Key: Raw(`{"home":"h"}`), Head: Raw(`{}`), PublicDigest: strings.Repeat("a", 64), Role: "lead",
		Decision: Raw(`null`), Unit: Raw(`{}`), ProfileDigest: strings.Repeat("b", 64), BootID: "boot", Supersedes: Raw(`null`), RegistryLaunchSeq: 4}
	d, err := RequestDigest(a)
	if err != nil || len(d) != 64 {
		t.Fatal(d, err)
	}
	b := a
	if d2, _ := RequestDigest(b); d2 != d {
		t.Fatal("equal bodies, different digests")
	}
	b.Role = "coordinator"
	if d2, _ := RequestDigest(b); d2 == d {
		t.Fatal("different bodies, one digest")
	}
	// seq is outside the digest: a request with another seq has the same one.
	if d2, _ := RequestDigest(BindLaunchRequest{Seq: 9, BindLaunchBody: a}.BindLaunchBody); d2 != d {
		t.Fatal("digest depends on seq")
	}
}

func TestMessageChecks(t *testing.T) {
	if err := testHello().check(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Hello){
		"range reversed":  func(h *Hello) { h.ProtoMin, h.ProtoMax = 2, 1 },
		"min zero":        func(h *Hello) { h.ProtoMin = 0 },
		"empty authority": func(h *Hello) { h.Authority = "" },
		"space in store":  func(h *Hello) { h.Store = "a b" },
		"nonce upper":     func(h *Hello) { h.ClientNonce = strings.Repeat("AB", 32) },
		"nonce short":     func(h *Hello) { h.ClientNonce = "ab" },
	} {
		h := testHello()
		mutate(&h)
		if h.check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := testHome().check(); err != nil {
		t.Fatal(err)
	}
	bad := testHome()
	bad.ServerNonce = "x"
	if bad.check() == nil {
		t.Error("a short server nonce was accepted")
	}
}
