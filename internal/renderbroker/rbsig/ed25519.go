// Package rbsig authenticates render broker records. Callers supply the
// canonical bytes of the record with its top-level signature removed.
package rbsig

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
)

type EdSignature struct {
	Alg   string `json:"alg"`
	KeyID string `json:"key_id"`
	Value string `json:"value"`
}

var (
	ErrKey       = errors.New("invalid Ed25519 key or key_id")
	ErrSignature = errors.New("invalid Ed25519 signature")
)

const edKeyType = "ssh-ed25519"

// sshString appends an SSH length-prefixed string (RFC 4251).
func sshString(b, data []byte) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(len(data)))
	return append(b, data...)
}

func fingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// KeyID returns the OpenSSH SHA256 fingerprint of a raw Ed25519 public key.
func KeyID(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", ErrKey
	}
	return fingerprint(sshString(sshString(nil, []byte(edKeyType)), pub)), nil
}

func SignEd25519(priv ed25519.PrivateKey, message []byte) (EdSignature, error) {
	if len(priv) != ed25519.PrivateKeySize || !priv.Equal(ed25519.NewKeyFromSeed(priv.Seed())) {
		return EdSignature{}, ErrKey
	}
	id, _ := KeyID(priv.Public().(ed25519.PublicKey))
	value := ed25519.Sign(priv, message)
	return EdSignature{Alg: "ed25519", KeyID: id, Value: base64.StdEncoding.EncodeToString(value)}, nil
}

func VerifyEd25519(pub ed25519.PublicKey, message []byte, sig EdSignature) error {
	if sig.Alg != "ed25519" {
		return ErrSignature
	}
	id, err := KeyID(pub)
	if err != nil || sig.KeyID != id {
		return ErrKey
	}
	if len(sig.Value) != base64.StdEncoding.EncodedLen(ed25519.SignatureSize) {
		return ErrSignature
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(sig.Value)
	if err != nil || !ed25519.Verify(pub, message, raw) {
		return ErrSignature
	}
	return nil
}
