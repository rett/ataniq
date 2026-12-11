package rbsig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const common = "../testdata/render-broker/vectors/common"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(common, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func unmarshal(t *testing.T, data []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

type vectorKey struct {
	KeyID   string `json:"key_id"`
	Public  string
	SeedHex string `json:"seed_hex"`
}

func (k vectorKey) private(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	seed, err := hex.DecodeString(k.SeedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		t.Fatalf("invalid fixture seed for %s", k.KeyID)
	}
	return ed25519.NewKeyFromSeed(seed)
}

type keyVectors struct {
	Ed25519 struct{ Keys map[string]vectorKey }
	Owner   struct {
		OwnerPin
		SSHPublic  string `json:"ssh_public"`
		Allowed    string `json:"allowed_signers_file"`
		Namespaces map[string]string
	}
}

type signatureCase struct {
	Name, Expect, Verify, Digest, Key, Namespace string
	Record                                       map[string]json.RawMessage
	SSHKeygen                                    struct {
		Principal string
		SignedHex string `json:"signed_bytes_hex"`
		Accept    bool   `json:"expect_exit_zero"`
	} `json:"ssh_keygen"`
}

type signatureVectors struct {
	Checks   []signatureCase
	OwnerPin OwnerPin `json:"owner_pin"`
}

// These fixtures use only strings and integers that encoding/json encodes
// canonically. Check the preimage against the independent digest in every row.
func (c signatureCase) preimage(t *testing.T) []byte {
	t.Helper()
	fields := make(map[string]any)
	for name, raw := range c.Record {
		if name == "signature" {
			continue
		}
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			t.Fatal(err)
		}
		fields[name] = v
	}
	message, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("sha256:%x", sha256.Sum256(message)); got != c.Digest {
		t.Fatalf("preimage digest %s, want %s", got, c.Digest)
	}
	return message
}

func TestSignatureVectors(t *testing.T) {
	var keys keyVectors
	var vectors signatureVectors
	unmarshal(t, fixture(t, "keys.json"), &keys)
	unmarshal(t, fixture(t, "signatures.json"), &vectors)
	if vectors.OwnerPin != keys.Owner.OwnerPin || len(vectors.Checks) == 0 {
		t.Fatal("missing signature checks or inconsistent owner pin")
	}
	for _, c := range vectors.Checks {
		t.Run(c.Name, func(t *testing.T) {
			message := c.preimage(t)
			switch c.Verify {
			case "ed25519":
				var sig EdSignature
				unmarshal(t, c.Record["signature"], &sig)
				priv := keys.Ed25519.Keys[c.Key].private(t)
				err := VerifyEd25519(priv.Public().(ed25519.PublicKey), message, sig)
				switch c.Expect {
				case "valid":
					if err != nil {
						t.Fatal(err)
					}
					got, err := SignEd25519(priv, message)
					if err != nil || got != sig {
						t.Fatalf("signed record differs from fixture: %v", err)
					}
				case "invalid":
					if err == nil {
						t.Fatal("accepted invalid signature")
					}
				default:
					t.Fatalf("unknown Ed25519 expectation %q", c.Expect)
				}
			case "sshsig":
				var sig SSHSignature
				unmarshal(t, c.Record["signature"], &sig)
				err := VerifySSHSIG(vectors.OwnerPin, c.Namespace, message, sig)
				got := "valid"
				if err != nil {
					got = err.Error()
				}
				if got != c.Expect {
					t.Fatalf("got %s, want %s", got, c.Expect)
				}
				if c.SSHKeygen.SignedHex != hex.EncodeToString(message) ||
					c.SSHKeygen.Principal != sig.Principal || c.SSHKeygen.Accept != (err == nil) {
					t.Fatal("signed bytes, principal or verdict differ from ssh-keygen fixture")
				}
			default:
				t.Fatalf("unknown verifier %q", c.Verify)
			}
		})
	}
}

func TestKeyVectors(t *testing.T) {
	var keys keyVectors
	unmarshal(t, fixture(t, "keys.json"), &keys)
	for role, k := range keys.Ed25519.Keys {
		t.Run(role, func(t *testing.T) {
			seed := sha256.Sum256([]byte("FAKE TEST KEY render-broker draft role=" + role + " NEVER USE"))
			priv := k.private(t)
			pub := priv.Public().(ed25519.PublicKey)
			id, err := KeyID(pub)
			if !bytes.Equal(seed[:], priv.Seed()) || base64.StdEncoding.EncodeToString(pub) != k.Public ||
				err != nil || id != k.KeyID {
				t.Fatal("derived seed, public key or fingerprint differs from fixture")
			}
		})
	}
	t.Run("owner", func(t *testing.T) {
		owner := keys.Owner
		line := strings.TrimSpace(string(fixture(t, "owner-ssh/owner-FAKE-TEST-KEY.pub")))
		fields := strings.Fields(line)
		if line != owner.SSHPublic || len(fields) < 2 || fields[0] != edKeyType {
			t.Fatal("unexpected fixture public key")
		}
		blob, err := base64.StdEncoding.DecodeString(fields[1])
		if err != nil || fingerprint(blob) != owner.KeyID {
			t.Fatal("owner public key fingerprint differs from pin")
		}
		allowed := strings.Fields(string(fixture(t, owner.Allowed)))
		if len(allowed) != 4 || allowed[0] != owner.Principal || !slices.Equal(fields[:2], allowed[2:]) {
			t.Fatal("unexpected allowed_signers identity")
		}
		var namespaces []string
		for _, ns := range owner.Namespaces {
			namespaces = append(namespaces, ns)
		}
		options := strings.Split(strings.TrimSuffix(strings.TrimPrefix(allowed[1], `namespaces="`), `"`), ",")
		slices.Sort(options)
		slices.Sort(namespaces)
		if !slices.Equal(options, namespaces) {
			t.Fatalf("allowed_signers namespaces %q, want %q", options, namespaces)
		}
	})
	t.Run("hardware_key_fixture", func(t *testing.T) {
		var sk struct {
			KeyType string `json:"key_type"`
			Status  string
		}
		unmarshal(t, fixture(t, "sk-fixture-placeholder.json"), &sk)
		if sk.Status != "placeholder" || sk.KeyType != skKeyType {
			t.Fatal("hardware-key fixture changed; review conformance before enabling it")
		}
		checkSecurityKeyRefusal(t, sk.KeyType, keys.Ed25519.Keys["gate"].private(t))
	})
}
