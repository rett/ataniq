package anchor

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

const recordFormat = "render-anchor/1"
const maxWire = 8192

var ErrMalformed = errors.New("anchor: malformed or unauthenticated evidence")
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type Mark struct {
	Seq  int64  `json:"seq"`
	Head string `json:"head"`
}

// Record uses the local witness's mark and generation. A nil WitnessDigest
// represents a mark at which the witness holds no document.
type Record struct {
	Format      string `json:"format"`
	BrokerKeyID string `json:"broker_key_id"`
	Epoch       uint64 `json:"epoch,string"`
	Generation  int64  `json:"generation"`
	Mark
	WitnessDigest *string            `json:"witness_digest"`
	Previous      *Mark              `json:"previous"`
	Time          string             `json:"time"`
	Signature     *rbsig.EdSignature `json:"signature,omitempty"`
}

func (m Mark) valid() bool { return m.Seq > 0 && digestPattern.MatchString(m.Head) }

func validKeyID(id string) bool {
	raw, ok := strings.CutPrefix(id, "SHA256:")
	if !ok || len(raw) != base64.RawStdEncoding.EncodedLen(sha256.Size) {
		return false
	}
	b, err := base64.RawStdEncoding.Strict().DecodeString(raw)
	return err == nil && len(b) == sha256.Size
}

func (r Record) valid() bool {
	return r.Format == recordFormat && validKeyID(r.BrokerKeyID) && r.Epoch != 0 && r.Generation >= 0 && r.Mark.valid() &&
		(r.Previous == nil || r.Previous.valid()) && (r.WitnessDigest == nil || digestPattern.MatchString(*r.WitnessDigest)) &&
		rbjson.ValidTime(r.Time)
}

// SignRecord fills the format, key ID and signature using the broker's instance signer.
func SignRecord(key rbrecord.Signer, r Record) ([]byte, error) {
	if key == nil {
		return nil, rbsig.ErrKey
	}
	r.Format, r.BrokerKeyID = recordFormat, key.KeyID()
	if !r.valid() {
		return nil, ErrMalformed
	}
	return sign(&r, &r.Signature, key.Sign)
}

func VerifyRecord(pub ed25519.PublicKey, wire []byte) (Record, error) {
	var r Record
	if decode(wire, &r) != nil || !r.valid() || r.Signature == nil || r.BrokerKeyID != r.Signature.KeyID || verify(pub, wire, r.Signature) != nil {
		return Record{}, ErrMalformed
	}
	return r, nil
}

func canonical(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return rbjson.Canonicalize(raw)
}

// Round-tripping through the typed schema also rejects unknown, omitted,
// duplicate and case-folded fields and alternative JSON spellings.
func decode(wire []byte, dst any) error {
	if len(wire) > maxWire || json.Unmarshal(wire, dst) != nil {
		return ErrMalformed
	}
	b, err := canonical(dst)
	if err != nil || !bytes.Equal(b, wire) {
		return ErrMalformed
	}
	return nil
}

type signFunc func([]byte) (rbsig.EdSignature, error)

func sign(v any, field **rbsig.EdSignature, signer signFunc) ([]byte, error) {
	*field = nil
	body, err := canonical(v)
	if err != nil {
		return nil, err
	}
	sig, err := signer(body)
	if err != nil {
		return nil, err
	}
	*field = &sig
	return canonical(v)
}

func verify(pub ed25519.PublicKey, wire []byte, sig *rbsig.EdSignature) error {
	if sig == nil {
		return ErrMalformed
	}
	body, err := rbjson.RecordBytes(wire)
	if err != nil {
		return err
	}
	return rbsig.VerifyEd25519(pub, body, *sig)
}
