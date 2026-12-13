package controlcard

import (
	"errors"
	"time"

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
	switch c.Kind {
	case KindKeyAdd:
		return ownerwire.KeyAddChallenge(instance, c.ID, digest, decision, nonce)
	case KindKeyRemove:
		return ownerwire.KeyRemoveChallenge(instance, c.ID, digest, decision, nonce)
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

// ErrNotStart is the refusal of a start's values from a card of another kind.
var ErrNotStart = errors.New("controlcard: the card is not a start card")

// StartValues returns the values of a start card that the bind-launch request
// carries: key, head.generation, head.binding_id, role, supersedes and
// profile_digest. The daemon builds the request from the approved card's
// values and recomputes them at the start; any difference is a void grant,
// never a silent rebind, and [RequestValues] is the type both sides compare
// with ==, after [Supersedes] is compared by value.
func (c Card) StartValues() (RequestValues, error) {
	if c.Kind != KindStart || c.Start == nil {
		return RequestValues{}, ErrNotStart
	}
	s := c.Start
	v := RequestValues{Key: s.Key, Head: s.Head, Role: s.Role, ProfileDigest: s.ProfileDigest}
	if s.Supersedes != nil {
		sup := *s.Supersedes
		v.Supersedes = &sup
	}
	return v, nil
}

// Equal reports whether v and o are the same values, comparing Supersedes by
// value.
func (v RequestValues) Equal(o RequestValues) bool {
	if (v.Supersedes == nil) != (o.Supersedes == nil) {
		return false
	}
	if v.Supersedes != nil && *v.Supersedes != *o.Supersedes {
		return false
	}
	v.Supersedes, o.Supersedes = nil, nil
	return v == o
}

// Bytes returns the canonical bytes of the values: exactly the members of the
// bind-launch request, under its names, with the keys sorted. The request
// requires supersedes (N1 section 2.5), whose value is null for the role's
// first launch, so a nil Supersedes is written as null and never left out.
func (v RequestValues) Bytes() ([]byte, error) {
	sup := v.Supersedes
	v.Supersedes = nil // the record codec leaves a nil pointer out
	out, err := record.Marshal(&v, "values")
	if err != nil {
		return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: err.Error()}
	}
	if sup != nil {
		tail, err := record.Marshal(sup, "supersedes")
		if err != nil {
			return nil, &record.Error{Code: record.CodeRecordInvalid, Detail: err.Error()}
		}
		return supersedesMember(out, tail), nil
	}
	return supersedesMember(out, []byte("null")), nil
}

// supersedesMember adds the supersedes member to the object out, which has
// none. In sorted key order it comes last: head, key, profile_digest, role,
// supersedes.
func supersedesMember(out, value []byte) []byte {
	res := append([]byte{}, out[:len(out)-1]...)
	res = append(res, `,"supersedes":`...)
	res = append(res, value...)
	return append(res, '}')
}

// SeatStartDecision returns the decision member of the launch record that a
// start card's approval rests on: kind seat-start, the card's id, the digest of
// the card as shown and the time of the decision (to the second, UTC). The
// home copies it from the request and does not check the assertion behind it;
// the seat's journal keeps the card's displayed bytes under the same digest.
// It refuses a card that is not a start card.
func (c Card) SeatStartDecision(decidedAt time.Time) (Decision, error) {
	if c.Kind != KindStart {
		return Decision{}, ErrNotStart
	}
	digest, err := Digest(c)
	if err != nil {
		return Decision{}, err
	}
	return Decision{Kind: DecisionKindSeatStart, CardID: c.ID, CardSHA256: digest, DecidedAt: record.FormatTime(decidedAt)}, nil
}
