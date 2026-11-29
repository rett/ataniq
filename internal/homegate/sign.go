package homegate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"

	"ataniq/internal/assignment/wire"
	"ataniq/internal/homegate/frame"
)

// Signer makes an OpenSSH SSHSIG (armored, PROTOCOL.sshsig with SHA-512) of
// msg in the given namespace. The home signs with its home key through
// [KeySigner]; the daemon signs with its instance key through
// [InstanceSigner], which reads the key for each signature and clears it.
type Signer interface {
	Sign(namespace string, msg []byte) (string, error)
}

// SignerFunc adapts a function to a [Signer].
type SignerFunc func(namespace string, msg []byte) (string, error)

// Sign calls f.
func (f SignerFunc) Sign(namespace string, msg []byte) (string, error) { return f(namespace, msg) }

// KeySigner signs with an Ed25519 key held in memory.
func KeySigner(priv ed25519.PrivateKey) Signer {
	return SignerFunc(func(namespace string, msg []byte) (string, error) {
		return wire.SignNamespace(priv, namespace, msg)
	})
}

// KeyID is the identifier of a public key in hello and hello-home: its
// OpenSSH SHA256 fingerprint.
func KeyID(pub ed25519.PublicKey) string { return wire.KeyID(pub) }

// errBadSignature is a signature that does not verify against the pinned key
// in the namespace and over the bytes of the check.
var errBadSignature = errors.New("homegate: signature does not verify")

// checkSigner proves that a signer's signatures verify under pub, so a
// configuration that pairs a signer with another key fails at start.
func checkSigner(s Signer, pub ed25519.PublicKey, namespace string) error {
	msg := sha256.Sum256([]byte("ataniq.homegate.self-check"))
	sig, err := s.Sign(namespace, msg[:])
	if err != nil {
		return fmt.Errorf("homegate: the signer failed its self-check: %w", err)
	}
	if err := wire.VerifyNamespace(pub, namespace, msg[:], sig); err != nil {
		return fmt.Errorf("homegate: the signer does not match its public key: %w", err)
	}
	return nil
}

// Transcript is T = SHA-256(hello ‖ hello-home without home_sig), each part
// its canonical JSON.
type Transcript [sha256.Size]byte

func transcript(hello Hello, home HelloHomeBody) (Transcript, error) {
	h, err := frame.Marshal(hello, frame.MaxFrame)
	if err != nil {
		return Transcript{}, err
	}
	return transcriptOf(h, home)
}

// transcriptOf is T from the exact bytes of hello as they were sent.
func transcriptOf(hello []byte, home HelloHomeBody) (Transcript, error) {
	b, err := frame.Marshal(home, frame.MaxFrame)
	if err != nil {
		return Transcript{}, err
	}
	sum := sha256.New()
	sum.Write(hello)
	sum.Write(b)
	var t Transcript
	sum.Sum(t[:0])
	return t, nil
}

// String is the hex of T.
func (t Transcript) String() string { return hex.EncodeToString(t[:]) }

// Challenge is the challenge of a nonce-bound witness read:
// SHA-256("ataniq.homegate.challenge.v1\x00" ‖ nonce ‖ T).
func (t Transcript) Challenge(nonce []byte) [sha256.Size]byte {
	h := sha256.New()
	h.Write([]byte(ChallengeDomain))
	h.Write(nonce)
	h.Write(t[:])
	var out [sha256.Size]byte
	h.Sum(out[:0])
	return out
}

// readyMessage is what the home key signs in ready: T ‖ body.
func readyMessage(t Transcript, body ReadyBody) ([]byte, error) {
	b, err := frame.Marshal(body, frame.MaxFrame)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(nil), t[:]...), b...), nil
}

// replyMessage is what the home key signs in a reply: T ‖ seq ‖ body, with seq
// as 8 bytes big-endian and body the canonical JSON of the reply without its
// signature.
func replyMessage(t Transcript, seq frame.Counter, body any, max int) ([]byte, error) {
	b, err := frame.Marshal(body, max)
	if err != nil {
		return nil, err
	}
	msg := append([]byte(nil), t[:]...)
	msg = binary.BigEndian.AppendUint64(msg, uint64(seq))
	return append(msg, b...), nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
