package rbsig

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

type SSHSignature struct {
	Alg       string `json:"alg"`
	Namespace string `json:"namespace"`
	Principal string `json:"principal"`
	KeyID     string `json:"key_id"`
	Value     string `json:"value"`
}

// OwnerPin is the broker's independently configured owner identity.
type OwnerPin struct {
	Principal string `json:"principal"`
	KeyID     string `json:"key_id"`
}

var (
	ErrOwnerSignature = errors.New("OWNER_SIGNATURE")
	ErrOwnerNamespace = errors.New("OWNER_NAMESPACE")
	ErrOwnerPrincipal = errors.New("OWNER_PRINCIPAL")
	ErrOwnerKey       = errors.New("OWNER_KEY")
)

// VerifySSHSIG checks an owner signature in the order of formats.md §3.
// namespace comes from the record format, independently of sig.
func VerifySSHSIG(pin OwnerPin, namespace string, message []byte, sig SSHSignature) error {
	if sig.Alg != "sshsig" {
		return ErrOwnerSignature
	}
	if namespace == "" || sig.Namespace != namespace {
		return ErrOwnerNamespace
	}
	if pin.Principal == "" || sig.Principal != pin.Principal {
		return ErrOwnerPrincipal
	}
	if pin.KeyID == "" || sig.KeyID != pin.KeyID {
		return ErrOwnerKey
	}
	blob, ok := parseSSHSIG(sig.Value)
	if !ok {
		return ErrOwnerSignature
	}
	if string(blob.namespace) != namespace {
		return ErrOwnerNamespace
	}
	if fingerprint(blob.keyBlob) != pin.KeyID {
		return ErrOwnerKey
	}
	if !blob.verify(message) {
		return ErrOwnerSignature
	}
	return nil
}

const (
	beginArmor = "-----BEGIN SSH SIGNATURE-----"
	endArmor   = "-----END SSH SIGNATURE-----"
	skKeyType  = "sk-ssh-ed25519@openssh.com"
)

type sshBlob struct {
	keyBlob, public, namespace, hashName []byte
	keyType, sigType, signature          []byte
	application                          []byte
	flags                                byte
	counter                              uint32
}

// Read length-prefixed fields without allocating from an untrusted length.
// A truncated field poisons the reader so it cannot look like an empty field.
type sshReader struct {
	rest []byte
	bad  bool
}

func (r *sshReader) field() []byte {
	if len(r.rest) < 4 || uint64(binary.BigEndian.Uint32(r.rest)) > uint64(len(r.rest)-4) {
		r.bad = true
		return nil
	}
	n := int(binary.BigEndian.Uint32(r.rest))
	value := r.rest[4 : 4+n]
	r.rest = r.rest[4+n:]
	return value
}

func (r *sshReader) done() bool { return !r.bad && len(r.rest) == 0 }

func parseSSHSIG(armor string) (sshBlob, bool) {
	var b sshBlob
	armor = strings.ReplaceAll(armor, "\r\n", "\n")
	body, ok := strings.CutPrefix(armor, beginArmor+"\n")
	if !ok {
		return b, false
	}
	body, ok = strings.CutSuffix(strings.TrimSuffix(body, "\n"), "\n"+endArmor)
	if !ok || strings.Contains(body, "\r") {
		return b, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(body)
	fields, ok := bytes.CutPrefix(raw, []byte("SSHSIG\x00\x00\x00\x01"))
	if err != nil || !ok {
		return b, false
	}
	r := sshReader{rest: fields}
	b.keyBlob = r.field()
	b.namespace = r.field()
	reserved := r.field()
	b.hashName = r.field()
	sig := sshReader{rest: r.field()}
	if !r.done() || len(reserved) != 0 {
		return b, false
	}
	key := sshReader{rest: b.keyBlob}
	b.keyType = key.field()
	b.public = key.field()
	switch string(b.keyType) {
	case edKeyType:
	case skKeyType:
		b.application = key.field()
	default:
		return b, false
	}
	if !key.done() || len(b.public) != ed25519.PublicKeySize {
		return b, false
	}
	b.sigType = sig.field()
	b.signature = sig.field()
	if string(b.sigType) == skKeyType {
		if sig.bad || len(sig.rest) != 5 {
			return b, false
		}
		b.flags = sig.rest[0]
		b.counter = binary.BigEndian.Uint32(sig.rest[1:])
		return b, true
	}
	return b, sig.done()
}

func (b sshBlob) verify(message []byte) bool {
	var digest []byte
	switch string(b.hashName) {
	case "sha512":
		sum := sha512.Sum512(message)
		digest = sum[:]
	case "sha256":
		sum := sha256.Sum256(message)
		digest = sum[:]
	default:
		return false
	}
	if !bytes.Equal(b.keyType, b.sigType) {
		return false
	}
	signed := sshString([]byte("SSHSIG"), b.namespace)
	signed = sshString(signed, nil) // reserved
	signed = sshString(signed, b.hashName)
	signed = sshString(signed, digest)
	if string(b.keyType) == skKeyType {
		return b.verifySKEd25519(signed)
	}
	return ed25519.Verify(b.public, signed, b.signature)
}

// Security keys require an authenticator flags and counter policy and an
// attended fixture. Until then every sk-ssh-ed25519 signature is refused.
func (b sshBlob) verifySKEd25519(message []byte) bool {
	return false
}
