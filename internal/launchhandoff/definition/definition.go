// Package definition binds the managed inputs digest in a v2 holder start to
// the seat's approved card. The daemon authenticates the root launcher's UID,
// and the launcher authenticates the daemon's UID and unit cgroup. The launcher
// copies the envelope verbatim into the root-owned launch folder before
// submitting the unit. The holder independently checks the card bytes against
// the card hash in the home-signed launch record. Even the forwarder cannot
// replace the definition without breaking that binding.
package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

const (
	Version    = 2
	FileName   = "start.definition"
	headerSize = 1 + sha256.Size
	// MaxSize allows one canonical control card (controlcard.MaxCardBytes).
	MaxSize = headerSize + (16 << 10)
)

var ErrInvalid = errors.New("invalid approved start definition")

// Encode constructs the bounded start envelope: version, 32 digest bytes,
// then the complete canonical card that witnesses the digest.
func Encode(digest, card string) ([]byte, error) {
	if len(digest) != 2*sha256.Size || len(card) == 0 || len(card) > MaxSize-headerSize {
		return nil, ErrInvalid
	}
	b := make([]byte, headerSize+len(card))
	b[0] = Version
	if _, err := hex.Decode(b[1:headerSize], []byte(digest)); err != nil {
		return nil, ErrInvalid
	}
	copy(b[headerSize:], card)
	if got, err := Parse(b); err != nil || got != digest {
		return nil, ErrInvalid
	}
	return b, nil
}

// Parse checks the wire shape and returns only the definition digest in the
// card. The sender encodes the canonical card. The receiver authenticates
// those exact bytes with Verify before relying on the digest.
func Parse(b []byte) (string, error) {
	if len(b) <= headerSize || len(b) > MaxSize || b[0] != Version || [sha256.Size]byte(b[1:headerSize]) == [sha256.Size]byte{} {
		return "", ErrInvalid
	}
	var card struct {
		Schema string `json:"schema"`
		Kind   string `json:"kind"`
		Start  struct {
			Definition struct {
				SHA256 string `json:"sha256"`
			} `json:"definition"`
		} `json:"start"`
	}
	digest := hex.EncodeToString(b[1:headerSize])
	if json.Unmarshal(b[headerSize:], &card) != nil || card.Schema != "ataniq.control-card/1" || card.Kind != "start" || card.Start.Definition.SHA256 != digest {
		return "", ErrInvalid
	}
	return digest, nil
}

// Verify additionally binds the card to the digest from the verified record.
func Verify(b []byte, cardSHA256 string) (string, error) {
	digest, err := Parse(b)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b[headerSize:])
	if hex.EncodeToString(sum[:]) != cardSHA256 {
		return "", ErrInvalid
	}
	return digest, nil
}
