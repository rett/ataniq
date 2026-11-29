package instanceid

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rfcRoot writes a root whose key is the seed of RFC 8032 test vector 1.
func rfcRoot(t *testing.T) (string, ed25519.PublicKey) {
	t.Helper()
	seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	pub, _ := hex.DecodeString("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
	path := filepath.Join(t.TempDir(), "state")
	makeID(t, path, "")
	body := append([]byte(magic), seed...)
	sum := sha256.Sum256(body)
	if err := os.WriteFile(filepath.Join(path, FileName), append(body, sum[:]...), 0600); err != nil {
		t.Fatal(err)
	}
	return path, pub
}

func TestPublicView(t *testing.T) {
	t.Run("AuthorityFromPublicKey", func(t *testing.T) {
		path, pub := rfcRoot(t)
		view, err := LoadPublic(path)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(view.PublicKey, pub) {
			t.Fatalf("public key %x, want %x", view.PublicKey, pub)
		}
		fingerprint := sha256.Sum256(append([]byte("ataniq-instance-authority/1"), pub...))
		if view.Authority != hex.EncodeToString(fingerprint[:]) || view.Authority != AuthorityOf(view.PublicKey) {
			t.Fatalf("authority %s is not derived from the public key", view.Authority)
		}
		plain, err := Load(path)
		if err != nil || plain != view.Identity || view.Incarnation == "" {
			t.Fatalf("view identity %+v, Load %+v, %v", view.Identity, plain, err)
		}
		// The view is a copy: changing it changes no later load.
		view.PublicKey[0] ^= 1
		again, err := LoadPublic(path)
		if err != nil || !bytes.Equal(again.PublicKey, pub) {
			t.Fatalf("second load: %x, %v", again.PublicKey, err)
		}
		// A root that does not hold an identity gives no view.
		if _, err := LoadPublic(filepath.Join(t.TempDir(), "none")); err == nil {
			t.Fatal("a missing root gave a view")
		}
	})
}

// verifySSHSIG is an independent check of the armored signature, written from
// PROTOCOL.sshsig for the test, that accepts only the given namespace.
func verifySSHSIG(pub ed25519.PublicKey, namespace string, msg []byte, armored string) bool {
	body, ok := strings.CutPrefix(armored, armorHead+"\n")
	if !ok {
		return false
	}
	body, ok = strings.CutSuffix(body, "\n"+armorFoot+"\n")
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
	if err != nil {
		return false
	}
	r := &sshReader{b: raw}
	if string(r.fixed(6)) != "SSHSIG" || r.u32() != 1 {
		return false
	}
	blob := &sshReader{b: r.str()}
	if string(blob.str()) != "ssh-ed25519" || !bytes.Equal(blob.str(), pub) || blob.len() != 0 {
		return false
	}
	if string(r.str()) != namespace || len(r.str()) != 0 || string(r.str()) != "sha512" {
		return false
	}
	sig := &sshReader{b: r.str()}
	if string(sig.str()) != "ssh-ed25519" {
		return false
	}
	signature := sig.str()
	if r.len() != 0 || sig.len() != 0 || r.bad || blob.bad || sig.bad {
		return false
	}
	h := sha512.Sum512(msg)
	signed := []byte("SSHSIG")
	for _, f := range [][]byte{[]byte(namespace), nil, []byte("sha512"), h[:]} {
		signed = binary.BigEndian.AppendUint32(signed, uint32(len(f)))
		signed = append(signed, f...)
	}
	return ed25519.Verify(pub, signed, signature)
}

type sshReader struct {
	b   []byte
	bad bool
}

func (r *sshReader) len() int { return len(r.b) }

func (r *sshReader) fixed(n int) []byte {
	if len(r.b) < n {
		r.bad, r.b = true, nil
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *sshReader) u32() uint32 {
	b := r.fixed(4)
	if b == nil {
		return 0
	}
	return binary.BigEndian.Uint32(b)
}

func (r *sshReader) str() []byte {
	n := r.u32()
	if r.bad || uint64(n) > uint64(len(r.b)) {
		r.bad, r.b = true, nil
		return nil
	}
	return r.fixed(int(n))
}

func TestNamespacedSigner(t *testing.T) {
	const ns = "ataniq.homegate.client.v1"
	path, pub := rfcRoot(t)
	root, err := OpenRoot(path, false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	msg := []byte("transcript hash")

	t.Run("VerifiesInNamespace", func(t *testing.T) {
		sig, err := Sign(root, ns, msg)
		if err != nil {
			t.Fatal(err)
		}
		if !verifySSHSIG(pub, ns, msg, sig) {
			t.Fatalf("signature does not verify:\n%s", sig)
		}
		if verifySSHSIG(pub, ns, []byte("another message"), sig) {
			t.Fatal("signature verified for another message")
		}
		for _, bad := range []string{"", "has space", "ctl\x01", "naïve", strings.Repeat("n", 65)} {
			if _, err := Sign(root, bad, msg); err == nil {
				t.Errorf("namespace %q was accepted", bad)
			}
		}
	})

	t.Run("OtherNamespaceFails", func(t *testing.T) {
		sig, err := Sign(root, ns, msg)
		if err != nil {
			t.Fatal(err)
		}
		other, err := Sign(root, "ataniq.homegate.v1", msg)
		if err != nil {
			t.Fatal(err)
		}
		if sig == other {
			t.Fatal("two namespaces gave one signature")
		}
		if verifySSHSIG(pub, "ataniq.homegate.v1", msg, sig) || verifySSHSIG(pub, ns, msg, other) {
			t.Fatal("a signature verified in a namespace it was not made for")
		}
		if !verifySSHSIG(pub, "ataniq.homegate.v1", msg, other) {
			t.Fatal("the control signature does not verify")
		}
	})

	t.Run("KeyClearedAfterSign", func(t *testing.T) {
		seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
		calls := 0
		sig, err := sign(root, ns, msg, func(buffers ...[]byte) {
			calls++
			if len(buffers) != 2 {
				t.Fatalf("observer got %d buffers", len(buffers))
			}
			for i, b := range buffers {
				if len(b) < ed25519.SeedSize {
					t.Fatalf("buffer %d holds %d bytes", i, len(b))
				}
				if !bytes.Equal(b, make([]byte, len(b))) {
					t.Errorf("buffer %d is not cleared: %x", i, b)
				}
				if bytes.Contains(b, seed) {
					t.Errorf("buffer %d still holds the seed", i)
				}
			}
		})
		if err != nil || calls != 1 || !verifySSHSIG(pub, ns, msg, sig) {
			t.Fatalf("sign: calls %d, %v", calls, err)
		}
		if strings.Contains(sig, hex.EncodeToString(seed)) || strings.Contains(sig, string(seed)) {
			t.Fatal("the signature carries the seed")
		}
		// A refused key is cleared too, and signs nothing.
		os.WriteFile(filepath.Join(path, FileName), []byte("junk"), 0600)
		if out, err := Sign(root, ns, msg); err == nil || out != "" {
			t.Fatalf("a damaged key signed: %q, %v", out, err)
		}
	})
}
