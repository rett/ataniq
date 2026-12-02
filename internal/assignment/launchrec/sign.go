package launchrec

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/unitid"
)

// SigningBytes returns what the home signs: Namespace, a NUL byte, and the
// canonical bytes of the record without its signature member (the member is
// removed, not emptied). The record must be valid in every other member.
func SigningBytes(r Record) ([]byte, error) {
	if err := r.validate(false); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, malformed("record: does not encode")
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		return nil, malformed("record: does not encode")
	}
	delete(members, "signature")
	raw, err = json.Marshal(members)
	if err != nil {
		return nil, malformed("record: does not encode")
	}
	body, err := wire.CanonicalizeLimit(raw, 4*MaxRecordBytes)
	if err != nil {
		return nil, malformed("record: does not canonicalize: %v", err)
	}
	return append([]byte(Namespace+"\x00"), body...), nil
}

// Seal signs r with the home's key and returns the line of the log. It refuses
// a record that already has a signature, one that is not valid, and one whose
// unit does not derive from its tuple.
func Seal(priv ed25519.PrivateKey, r Record) ([]byte, error) {
	if r.Signature != "" {
		return nil, malformed("signature: must be empty in the value to seal")
	}
	msg, err := SigningBytes(r)
	if err != nil {
		return nil, err
	}
	if err := CheckUnit(r); err != nil {
		return nil, err
	}
	sig, err := wire.SignNamespace(priv, Namespace, msg)
	if err != nil {
		return nil, malformed("signature: the key cannot sign")
	}
	r.Signature = sig
	return Encode(r)
}

// DeriveUnit derives the record's unit from its tuple, through unitid: the
// tuple digest, and the name of the holder unit.
func DeriveUnit(r Record) (Unit, error) {
	d, err := r.Tuple().Digest()
	if err != nil {
		return Unit{}, malformed("unit: the tuple is invalid: %v", err)
	}
	name, err := d.UnitName(unitid.Holder)
	if err != nil {
		return Unit{}, malformed("unit: %v", err)
	}
	return Unit{Name: name, TupleDigest: d.String()}, nil
}

// CheckUnit refuses, with ReasonNameMismatch, a record whose unit differs from
// DeriveUnit in either member: a workload name, another launch's name or a
// stale digest. A name proves nothing by itself; this recomputation does.
func CheckUnit(r Record) error {
	want, err := DeriveUnit(r)
	if err != nil {
		return err
	}
	switch {
	case r.Unit.TupleDigest != want.TupleDigest:
		return fail(ReasonNameMismatch, "unit.tuple_digest: does not derive from the tuple")
	case r.Unit.Name != want.Name:
		return fail(ReasonNameMismatch, "unit.name: does not derive from the tuple")
	}
	return nil
}

// VerifySignature decodes line and verifies its signature against pub, which
// the caller has pinned independently, in the launch namespace. It checks
// nothing else.
func VerifySignature(pub ed25519.PublicKey, line []byte) (Record, error) {
	r, err := Decode(line)
	if err != nil {
		return Record{}, err
	}
	msg, err := SigningBytes(r)
	if err != nil {
		return Record{}, err
	}
	if err := wire.VerifyNamespace(pub, Namespace, msg, r.Signature); err != nil {
		return Record{}, fail(ReasonBadSignature, "signature: does not verify under the pinned key in the launch namespace")
	}
	return r, nil
}

func trimLF(line []byte) []byte {
	if n := len(line); n > 0 && line[n-1] == '\n' {
		return line[:n-1]
	}
	return line
}

// ChainHash is the chain hash of a record line: the lower-case hex SHA-256 of
// ChainDomain, a NUL byte and the line without its LF.
func ChainHash(line []byte) string {
	h := sha256.New()
	h.Write([]byte(ChainDomain + "\x00"))
	h.Write(trimLF(line))
	return hex.EncodeToString(h.Sum(nil))
}

// HeaderHash is the lower-case hex SHA-256 of the header line without its LF
// and with no domain prefix. It is the previous_hash of record 1.
func HeaderHash(line []byte) string {
	sum := sha256.Sum256(trimLF(line))
	return hex.EncodeToString(sum[:])
}

// RequestDigest returns the request_digest of a bind-launch request: the
// lower-case hex SHA-256 of its canonical JSON without the top-level seq
// member, with no domain prefix. body is the JSON object as it arrived, with
// or without seq. No other member is read, so every one is covered.
func RequestDigest(body []byte) (string, error) {
	if len(body) > MaxRequestBytes {
		return "", malformed("request: longer than %d bytes", MaxRequestBytes)
	}
	canon, err := wire.CanonicalizeLimit(body, MaxRequestBytes)
	if err != nil {
		return "", malformed("request: not canonicalizable JSON (invalid JSON, a duplicate member or an inexact number)")
	}
	if len(canon) == 0 || canon[0] != '{' {
		return "", malformed("request: must be a JSON object")
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(canon, &members); err != nil {
		return "", malformed("request: must be a JSON object")
	}
	delete(members, "seq")
	raw, err := json.Marshal(members)
	if err != nil {
		return "", malformed("request: does not encode")
	}
	canon, err = wire.CanonicalizeLimit(raw, MaxRequestBytes)
	if err != nil {
		return "", malformed("request: does not canonicalize: %v", err)
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:]), nil
}

// MatchLedger checks that the header names the ledger of l: authority, store,
// incarnation, ledger_id and key_id equal. Otherwise ReasonForeignLedger.
func (h Header) MatchLedger(l assignment.Header) error {
	switch {
	case h.Authority != l.Authority:
		return fail(ReasonForeignLedger, "authority: differs from the ledger's")
	case h.Store != l.Store:
		return fail(ReasonForeignLedger, "store: differs from the ledger's")
	case h.Incarnation != l.Incarnation:
		return fail(ReasonForeignLedger, "incarnation: differs from the ledger's")
	case h.LedgerID != l.LedgerID:
		return fail(ReasonForeignLedger, "ledger_id: differs from the ledger's")
	case h.KeyID != l.KeyID:
		return fail(ReasonForeignLedger, "key_id: differs from the ledger's")
	}
	return nil
}
