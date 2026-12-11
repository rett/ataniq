package rbsig

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"strings"
	"testing"
)

type ownerCheck struct {
	pin       OwnerPin
	namespace string
	message   []byte
	sig       SSHSignature
}

func (c ownerCheck) verify() error {
	return VerifySSHSIG(c.pin, c.namespace, c.message, c.sig)
}

func envelopeFixture(t *testing.T) ownerCheck {
	t.Helper()
	var vectors signatureVectors
	unmarshal(t, fixture(t, "signatures.json"), &vectors)
	for _, row := range vectors.Checks {
		if row.Name == "envelope-owner" {
			var sig SSHSignature
			unmarshal(t, row.Record["signature"], &sig)
			return ownerCheck{vectors.OwnerPin, row.Namespace, row.preimage(t), sig}
		}
	}
	t.Fatal("missing owner envelope fixture")
	return ownerCheck{}
}

func TestSSHSIGStepOrder(t *testing.T) {
	owner := envelopeFixture(t)
	for _, tc := range []struct {
		name   string
		change func(*ownerCheck)
		want   error
	}{
		{"valid", func(c *ownerCheck) {}, nil},
		{"1-alg", func(c *ownerCheck) { c.sig.Alg = "ed25519" }, ErrOwnerSignature},
		{"2-stated-namespace", func(c *ownerCheck) { c.namespace = "render-lookup" }, ErrOwnerNamespace},
		{"3-principal", func(c *ownerCheck) { c.pin.Principal += ".other" }, ErrOwnerPrincipal},
		{"4-stated-key", func(c *ownerCheck) { c.sig.KeyID = "" }, ErrOwnerKey},
		{"5-armor", func(c *ownerCheck) { c.sig.Value = "invalid" }, ErrOwnerSignature},
		{"5-blob", func(c *ownerCheck) { c.sig.Value = armor([]byte("SSHSIG")) }, ErrOwnerSignature},
		{"6-embedded-namespace", func(c *ownerCheck) {
			c.namespace = "render-lookup"
			c.sig.Namespace = c.namespace
		}, ErrOwnerNamespace},
		{"7-embedded-key", func(c *ownerCheck) {
			c.pin.KeyID = fingerprint([]byte("other key"))
			c.sig.KeyID = c.pin.KeyID
		}, ErrOwnerKey},
		{"8-value", func(c *ownerCheck) { c.message = []byte("changed") }, ErrOwnerSignature},
		{"4-before-5", func(c *ownerCheck) {
			c.sig.KeyID = ""
			c.sig.Value = "invalid"
		}, ErrOwnerKey},
		{"6-before-7", func(c *ownerCheck) {
			c.namespace = "render-lookup"
			c.sig.Namespace = c.namespace
			c.pin.KeyID = fingerprint([]byte("other key"))
			c.sig.KeyID = c.pin.KeyID
		}, ErrOwnerNamespace},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := owner
			tc.change(&c)
			if got := c.verify(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func armor(blob []byte) string {
	return beginArmor + "\n" + base64.StdEncoding.EncodeToString(blob) + "\n" + endArmor + "\n"
}

// Build a second hash profile and an SK-shaped negative control. Both carry
// an ordinary Ed25519 signature over the SSHSIG signed data.
func sha256Check(priv ed25519.PrivateKey, keyType, hashName string) ownerCheck {
	message := []byte("test message")
	ns := "render-envelope"
	key := sshString(sshString(nil, []byte(keyType)), priv.Public().(ed25519.PublicKey))
	if keyType == skKeyType {
		key = sshString(key, []byte("ssh:test"))
	}
	digest := sha256.Sum256(message)
	payload := sshString([]byte("SSHSIG"), []byte(ns))
	payload = sshString(payload, nil)
	payload = sshString(payload, []byte(hashName))
	payload = sshString(payload, digest[:])
	sig := sshString(sshString(nil, []byte(keyType)), ed25519.Sign(priv, payload))
	if keyType == skKeyType {
		sig = binary.BigEndian.AppendUint32(append(sig, 5), 42)
	}
	blob := binary.BigEndian.AppendUint32([]byte("SSHSIG"), 1)
	blob = sshString(blob, key)
	blob = sshString(blob, []byte(ns))
	blob = sshString(blob, nil)
	blob = sshString(blob, []byte(hashName))
	blob = sshString(blob, sig)
	pin := OwnerPin{Principal: "test", KeyID: fingerprint(key)}
	return ownerCheck{pin, ns, message, SSHSignature{"sshsig", ns, pin.Principal, pin.KeyID, armor(blob)}}
}

func TestSSHSIGHash(t *testing.T) {
	var keys keyVectors
	unmarshal(t, fixture(t, "keys.json"), &keys)
	priv := keys.Ed25519.Keys["gate"].private(t)
	if err := sha256Check(priv, edKeyType, "sha256").verify(); err != nil {
		t.Fatal(err)
	}
	if err := sha256Check(priv, edKeyType, "unknown").verify(); err != ErrOwnerSignature {
		t.Fatalf("unsupported hash returned %v", err)
	}
}

func checkSecurityKeyRefusal(t *testing.T, keyType string, priv ed25519.PrivateKey) {
	t.Helper()
	c := sha256Check(priv, keyType, "sha256")
	b, ok := parseSSHSIG(c.sig.Value)
	if !ok || string(b.application) != "ssh:test" || b.flags != 5 || b.counter != 42 {
		t.Fatal("security-key control did not reach the flags and counter seam")
	}
	if err := c.verify(); err != ErrOwnerSignature {
		t.Fatalf("security-key control returned %v", err)
	}
}

func TestEd25519KeyBeforeValue(t *testing.T) {
	var keys keyVectors
	unmarshal(t, fixture(t, "keys.json"), &keys)
	pub := keys.Ed25519.Keys["gate"].private(t).Public().(ed25519.PublicKey)
	sig := EdSignature{Alg: "ed25519", KeyID: keys.Ed25519.Keys["rogue"].KeyID, Value: strings.Repeat("!", 88)}
	if err := VerifyEd25519(pub, nil, sig); err != ErrKey {
		t.Fatalf("wrong key and malformed value returned %v", err)
	}
	sig.KeyID = keys.Ed25519.Keys["gate"].KeyID
	if err := VerifyEd25519(pub, nil, sig); err != ErrSignature {
		t.Fatalf("malformed value returned %v", err)
	}
}
