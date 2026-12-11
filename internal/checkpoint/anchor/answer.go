package anchor

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbsig"
)

type Code string

const (
	Behind     Code = "anchor-behind"
	Conflict   Code = "anchor-conflict"
	UnknownKey Code = "unknown-key"
	Capacity   Code = "capacity"
	Malformed  Code = "malformed"
)

func (c Code) valid() bool {
	switch c {
	case Behind, Conflict, UnknownKey, Capacity, Malformed:
		return true
	}
	return false
}

const (
	receiptFormat = "render-anchor-receipt/1"
	refusalFormat = "render-anchor-refusal/1"
	readFormat    = "render-anchor-read/1"
)

// AdvanceAnswer authenticates the digest of the entire submitted wire record,
// including its signature. Only an accepted advance has a store sequence.
type AdvanceAnswer struct {
	Format       string             `json:"format"`
	Epoch        uint64             `json:"epoch,string"`
	RecordDigest string             `json:"record_digest"`
	StoreSeq     uint64             `json:"store_seq,string,omitempty"`
	Reason       Code               `json:"reason,omitempty"`
	Signature    *rbsig.EdSignature `json:"signature,omitempty"`
}

func VerifyAdvance(pub ed25519.PublicKey, epoch uint64, record, answer []byte) (AdvanceAnswer, error) {
	var a AdvanceAnswer
	if decode(answer, &a) != nil || verify(pub, answer, a.Signature) != nil ||
		epoch == 0 || a.Epoch != epoch || a.RecordDigest != rbjson.ByteDigest(record) {
		return AdvanceAnswer{}, ErrMalformed
	}
	switch {
	case a.Format == receiptFormat && a.Reason == "" && a.StoreSeq > 0,
		a.Format == refusalFormat && a.Reason.valid() && a.StoreSeq == 0:
		return a, nil
	}
	return AdvanceAnswer{}, ErrMalformed
}

type Challenge [32]byte

type readAnswer struct {
	Format      string             `json:"format"`
	Epoch       uint64             `json:"epoch,string"`
	BrokerKeyID string             `json:"broker_key_id"`
	Challenge   string             `json:"challenge"`
	Record      json.RawMessage    `json:"record"`
	Reason      Code               `json:"reason,omitempty"`
	Signature   *rbsig.EdSignature `json:"signature,omitempty"`
}

// VerifyRead checks both pins, the epoch and this read's nonce. A nil record
// with an empty reason is an enrolled, empty slot.
func VerifyRead(authority, broker ed25519.PublicKey, epoch uint64, nonce Challenge, wire []byte) (*Record, Code, error) {
	id, err := rbsig.KeyID(broker)
	var a readAnswer
	if err != nil || decode(wire, &a) != nil || verify(authority, wire, a.Signature) != nil ||
		a.BrokerKeyID != id || a.Epoch != epoch || epoch == 0 || a.Challenge != hex.EncodeToString(nonce[:]) {
		return nil, "", ErrMalformed
	}
	if a.Format == refusalFormat && string(a.Record) == "null" &&
		(a.Reason == UnknownKey && nonce != (Challenge{}) || a.Reason == Malformed && nonce == (Challenge{})) {
		return nil, a.Reason, nil
	}
	if a.Format != readFormat || a.Reason != "" || nonce == (Challenge{}) {
		return nil, "", ErrMalformed
	}
	if string(a.Record) == "null" {
		return nil, "", nil
	}
	r, err := VerifyRecord(broker, a.Record)
	if err != nil || r.Epoch != epoch {
		return nil, "", ErrMalformed
	}
	return &r, "", nil
}
