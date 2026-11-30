package wire

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/assignment"
)

func TestNamespacedSignature(t *testing.T) {
	const ns = "ataniq.homegate.client.v1"
	priv := testKey()
	pub := priv.Public().(ed25519.PublicKey)
	msg := bytes.Repeat([]byte{0xa5}, 32)

	t.Run("RoundTrip", func(t *testing.T) {
		sig, err := SignNamespace(priv, ns, msg)
		if err != nil {
			t.Fatal(err)
		}
		if err := VerifyNamespace(pub, ns, msg, sig); err != nil {
			t.Fatal(err)
		}
		if again, _ := SignNamespace(priv, ns, msg); again != sig {
			t.Fatal("Ed25519 signatures must be deterministic")
		}
		other := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public().(ed25519.PublicKey)
		for name, err := range map[string]error{
			"other namespace": VerifyNamespace(pub, "ataniq.homegate.v1", msg, sig),
			"other message":   VerifyNamespace(pub, ns, append(bytes.Clone(msg), 0), sig),
			"other key":       VerifyNamespace(other, ns, msg, sig),
			"short key":       VerifyNamespace(pub[:1], ns, msg, sig),
			"empty message":   VerifyNamespace(pub, ns, nil, sig),
			"trailing text":   VerifyNamespace(pub, ns, msg, sig+"x"),
			"bad namespace":   VerifyNamespace(pub, "has space", msg, sig),
		} {
			if err == nil {
				t.Errorf("%s: verified", name)
			}
		}
	})

	t.Run("NoDomainPrefix", func(t *testing.T) {
		// The assignment signature adds a domain prefix and fixes its
		// namespace; the two profiles must not accept each other's bytes.
		sig, _ := SignNamespace(priv, Namespace, msg)
		if Verify(pub, msg, sig) == nil {
			t.Fatal("an unprefixed signature verified as an assignment event")
		}
		event, _ := Sign(priv, msg)
		if VerifyNamespace(pub, Namespace, msg, event) == nil {
			t.Fatal("an assignment event signature verified as an unprefixed message")
		}
	})

	t.Run("EveryByteMatters", func(t *testing.T) {
		sig, _ := SignNamespace(priv, ns, msg)
		raw, err := unarmor(sig)
		if err != nil {
			t.Fatal(err)
		}
		for i := range raw {
			raw[i] ^= 1
			if VerifyNamespace(pub, ns, msg, armor(raw)) == nil {
				t.Fatalf("accepted mutation at %d", i)
			}
			raw[i] ^= 1
			if VerifyNamespace(pub, ns, msg, armor(raw[:i])) == nil {
				t.Fatalf("accepted cut at %d", i)
			}
		}
	})

	t.Run("Refusals", func(t *testing.T) {
		for _, bad := range []string{"", "has space", "ctl\x01", "naïve", strings.Repeat("n", 65)} {
			if _, err := SignNamespace(priv, bad, msg); !errors.Is(err, ErrNamespace) {
				t.Errorf("namespace %q: %v", bad, err)
			}
		}
		if _, err := SignNamespace(priv[:10], ns, msg); err == nil {
			t.Error("signed with a short key")
		}
		if _, err := SignNamespace(priv, ns, make([]byte, MaxNamespaceMessage+1)); !errors.Is(err, assignment.ErrLimit) {
			t.Errorf("oversize message: %v", err)
		}
		if got := KeyID(pub); !strings.HasPrefix(got, "SHA256:") {
			t.Errorf("key id %q", got)
		}
	})
}

// OpenSSH signs and verifies the same bytes as SignNamespace and
// VerifyNamespace: the namespaced profile is the plain PROTOCOL.sshsig one.
func TestNamespacedOpenSSH(t *testing.T) {
	exe := sshKeygen(t)
	const ns = "ataniq.homegate.v1"
	dir := t.TempDir()
	keyfile := filepath.Join(dir, "key")
	if out, err := exec.Command(exe, "-q", "-t", "ed25519", "-N", "", "-C", "fixture", "-f", keyfile).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	pin, _, err := LoadPublicKey(string(readFixture(t, keyfile+".pub")))
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("transcript bytes\x00with a NUL")
	cmd := exec.Command(exe, "-Y", "sign", "-f", keyfile, "-n", ns)
	cmd.Stdin = bytes.NewReader(msg)
	armored, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyNamespace(pin, ns, msg, string(armored)); err != nil {
		t.Fatalf("OpenSSH's signature: %v", err)
	}
	if VerifyNamespace(pin, "other.namespace", msg, string(armored)) == nil {
		t.Fatal("OpenSSH's signature verified in another namespace")
	}
}

func TestCanonicalizeLimit(t *testing.T) {
	big := []byte(`{"a":"` + strings.Repeat("x", recordLimit) + `"}`)
	if _, err := Canonicalize(big); !errors.Is(err, assignment.ErrLimit) {
		t.Fatalf("Canonicalize over the record limit: %v", err)
	}
	got, err := CanonicalizeLimit(big, 2*recordLimit)
	if err != nil || !bytes.Equal(got, big) {
		t.Fatalf("CanonicalizeLimit: %d bytes, %v", len(got), err)
	}
	if _, err := CanonicalizeLimit(big, recordLimit); !errors.Is(err, assignment.ErrLimit) {
		t.Fatalf("CanonicalizeLimit at the record limit: %v", err)
	}
	if got, err := CanonicalizeLimit([]byte(`{"b":"1","a":2}`), 100); err != nil || string(got) != `{"a":2,"b":"1"}` {
		t.Fatalf("sorting: %s, %v", got, err)
	}
}
