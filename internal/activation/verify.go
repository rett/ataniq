package activation

import (
	"bytes"
	"crypto/ed25519"
	"strings"
	"unicode/utf8"

	"ataniq/internal/assignment/wire"
)

// maxPinBytes is the longest signer pin file.
const maxPinBytes = 4 << 10

// pinOption is the one option of the pin's key line.
const pinOption = `namespaces="` + Namespace + `"`

// ParseSigners reads the signer pin: an allowed-signers file of at most 4 KiB
// that holds exactly one key line,
//
//	PRINCIPAL namespaces="ataniq.managed.activation.v1" ssh-ed25519 BASE64 [COMMENT]
//
// Blank lines and lines that start with # are ignored. The pin names no
// namespace list and no other option (a cert-authority or a validity window
// would need interpretation), and only the ssh-ed25519 key type. A file this
// function accepts is one that `ssh-keygen -Y verify -f` accepts for the same
// key and namespace. It returns the key and its OpenSSH fingerprint.
func ParseSigners(pin []byte) (ed25519.PublicKey, string, error) {
	if e := signedProfile(); e != nil {
		return nil, "", e
	}
	if len(pin) > maxPinBytes {
		return nil, "", invalid("signer pin: over %d bytes", maxPinBytes)
	}
	if !utf8.Valid(pin) || bytes.ContainsAny(pin, "\x00\r") {
		return nil, "", invalid("signer pin: expected UTF-8 without NUL or CR")
	}
	var key string
	for _, line := range strings.Split(string(pin), "\n") {
		if strings.Trim(line, " \t") == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key != "" {
			return nil, "", invalid("signer pin: expected exactly one key line")
		}
		key = line
	}
	if key == "" {
		return nil, "", invalid("signer pin: expected exactly one key line")
	}
	if key[0] == ' ' || key[0] == '\t' {
		return nil, "", invalid("signer pin: expected the key line to start with its principal")
	}
	fields := strings.FieldsFunc(key, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(fields) < 4 {
		return nil, "", invalid("signer pin: expected a principal, the namespaces option, a key type and a key")
	}
	if !printable(fields[0], '!', 1, 256) || strings.Contains(fields[0], `"`) {
		return nil, "", invalid("signer pin: expected a principal of printable ASCII without a quote")
	}
	if fields[1] != pinOption {
		return nil, "", invalid("signer pin: expected exactly the option %s", pinOption)
	}
	if fields[2] != "ssh-ed25519" {
		return nil, "", invalid("signer pin: expected the ssh-ed25519 key type")
	}
	pub, id, err := wire.LoadPublicKey("ssh-ed25519 " + fields[3])
	if err != nil {
		return nil, "", invalid("signer pin: expected an Ed25519 key blob")
	}
	return pub, id, nil
}

// Verified is a record whose signature was checked against the pin.
type Verified struct {
	Record Record
	// Digest is Digest of the verified bytes.
	Digest string
	// KeyID is the fingerprint of the pinned key that signed.
	KeyID string
}

// Verify checks sig, an SSHSIG armor in namespace Namespace, over the exact
// bytes of file against the one key of pin, and only then decodes file. It
// accepts what `ssh-keygen -Y sign -n ataniq.managed.activation.v1 -f KEY FILE`
// writes. Every refusal is an *Error of reason invalid. A dev launch build
// verifies no signature (owner ruling Q2 (b)): there Verify and ParseSigners
// refuse every call before they read anything.
func Verify(file []byte, sig string, pin []byte) (Verified, error) {
	if e := signedProfile(); e != nil {
		return Verified{}, e
	}
	if len(file) > MaxRecordBytes {
		return Verified{}, invalid("file: over %d bytes", MaxRecordBytes)
	}
	pub, id, err := ParseSigners(pin)
	if err != nil {
		return Verified{}, err
	}
	// The wire package reads CRLF as LF; the armor ssh-keygen writes has no CR.
	if strings.Contains(sig, "\r") {
		return Verified{}, invalid("signature: expected an armor without CR")
	}
	if err := wire.VerifyNamespace(pub, Namespace, file, sig); err != nil {
		return Verified{}, invalid("signature: not valid for the pinned signer in the namespace of the record")
	}
	rec, err := Decode(file)
	if err != nil {
		return Verified{}, err
	}
	return Verified{Record: rec, Digest: Digest(file), KeyID: id}, nil
}
