package controlcard

import (
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/record"
)

// reader reads a card under the record rules: valid UTF-8, no float, no null,
// no control character, no repeated key, nothing after the object, and a key
// that must match the form's name byte for byte.
var reader = record.Reader{MaxDepth: 12, Noun: "card"}

// Encode returns the canonical bytes of c: the keys sorted, no whitespace and
// one spelling of every value, the form the record package writes. It makes
// the checks of [Decode], so what it returns always decodes, and it refuses a
// card of more than [MaxCardBytes] with record-too-large. The digest of a card
// is the digest of these bytes, and the passkey signs a challenge over it.
func Encode(c Card) ([]byte, error) {
	if err := check(&c); err != nil {
		return nil, err
	}
	out, err := record.Marshal(&c, "card")
	if err != nil {
		return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: err.Error()}
	}
	if len(out) > MaxCardBytes {
		return nil, &record.Error{Code: record.CodeRecordTooLarge, Detail: "the card is larger than 16384 bytes"}
	}
	return out, nil
}

// Decode reads a card from its bytes, in any JSON spelling of it, and checks
// its content. A card over [MaxCardBytes] is refused record-too-large and
// anything else record-invalid.
func Decode(data []byte) (Card, error) {
	if len(data) > MaxCardBytes {
		return Card{}, &record.Error{Code: record.CodeRecordTooLarge, Detail: "the card is larger than 16384 bytes"}
	}
	var c Card
	if err := reader.Unmarshal(data, "card", &c); err != nil {
		return Card{}, &record.Error{Code: record.CodeRecordInvalid, Detail: err.Error()}
	}
	if err := check(&c); err != nil {
		return Card{}, err
	}
	return c, nil
}

// Digest returns the digest of a card: the SHA-256, in lower-case
// hexadecimal, of its canonical bytes.
func Digest(c Card) (string, error) {
	data, err := Encode(c)
	if err != nil {
		return "", err
	}
	return record.Digest(data), nil
}

// Challenge returns the challenge the phone signs for the owner's decision on
// the card: [ownerwire.ControlChallenge] of the gate's instance, the card's id
// and digest, the decision and the daemon's nonce. The card's digest holds its
// kind, its code, the hash of the connection and every value it shows, so a
// challenge for one card is none for another. The instance is the home's gate
// the card shows (Home.Gate); an instance that differs from it is refused
// record-invalid, so a card is never signed for another gate than the one it
// names.
func (c Card) Challenge(instance, decision string, nonce []byte) ([]byte, error) {
	digest, err := Digest(c)
	if err != nil {
		return nil, err
	}
	if instance != c.Home.Gate {
		return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: "the instance is not the gate the card names"}
	}
	return ownerwire.ControlChallenge(instance, c.ID, digest, decision, nonce)
}

// Short returns the launch as a card draws it: the role epoch and the first 6
// digits of the intent, such as "12·a3f09c". The digest holds the launch
// whole.
func (l Launch) Short() string {
	if len(l.Intent) < 6 {
		return l.RoleEpoch + "·" + l.Intent
	}
	return l.RoleEpoch + "·" + l.Intent[:6]
}
