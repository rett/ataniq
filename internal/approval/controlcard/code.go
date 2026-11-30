package controlcard

import (
	"encoding/binary"
	"errors"
	"io"
	"sync"
)

// The alphabet of a short code: Crockford's base32, which leaves out I, L, O
// and U, so a code read aloud or off a screen is not misread.
const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// CodeBits is the number of random bits in a short code.
const CodeBits = 30

// remembered is how many codes a [Coder] remembers to never draw them again.
const remembered = 4096

// maxDraws is how many times a [Coder] draws for one code before it gives up.
const maxDraws = 16

// ErrNoFreshCode is the refusal of a [Coder] that drew only codes it had
// already given: its source of randomness is not random.
var ErrNoFreshCode = errors.New("controlcard: no fresh code from the source of randomness")

// ValidCode reports whether s has the form of a short code: two groups of
// three characters of the Crockford alphabet, in capitals, with a dash
// between, such as "K7Q-4MZ".
func ValidCode(s string) bool {
	if len(s) != 7 || s[3] != '-' {
		return false
	}
	for i := 0; i < 7; i++ {
		if i == 3 {
			continue
		}
		ok := false
		for j := 0; j < len(crockford); j++ {
			ok = ok || s[i] == crockford[j]
		}
		if !ok {
			return false
		}
	}
	return true
}

// Coder draws short codes. Every card gets a fresh one: a window, a renewal, a
// start and an unlock each have their own, so that the console's frame shows
// the code of the one card it waits for, and a competing request from another
// process of the desk's UID shows another. A code is not a secret and not an
// authenticator; it ties the card the owner approves to the console the owner
// is looking at. A Coder keeps the codes it gave, most recent
// 4096 of them in memory, and never gives one of them again.
type Coder struct {
	mu   sync.Mutex
	r    io.Reader
	seen map[string]struct{}
	ring []string
	next int
}

// NewCoder returns a Coder that draws from r, which is crypto/rand's reader
// in the daemon and a fixed one in a test.
func NewCoder(r io.Reader) *Coder {
	return &Coder{r: r, seen: make(map[string]struct{}, remembered), ring: make([]string, 0, remembered)}
}

// Next draws a code of [CodeBits] random bits that this Coder did not give
// before. It fails with the reader's error when the reader fails or gives
// fewer than four bytes, and with [ErrNoFreshCode] when it draws only codes
// already given.
func (c *Coder) Next() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for range maxDraws {
		var b [4]byte
		if _, err := io.ReadFull(c.r, b[:]); err != nil {
			return "", err
		}
		code := encodeCode(binary.BigEndian.Uint32(b[:]) >> (32 - CodeBits))
		if _, dup := c.seen[code]; dup {
			continue
		}
		if len(c.ring) < remembered {
			c.ring = append(c.ring, code)
		} else {
			delete(c.seen, c.ring[c.next])
			c.ring[c.next] = code
			c.next = (c.next + 1) % remembered
		}
		c.seen[code] = struct{}{}
		return code, nil
	}
	return "", ErrNoFreshCode
}

// encodeCode writes 30 bits as six characters in two groups.
func encodeCode(v uint32) string {
	var out [7]byte
	for i := 0; i < 6; i++ {
		d := crockford[(v>>(25-5*uint(i)))&31]
		if i < 3 {
			out[i] = d
		} else {
			out[i+1] = d
		}
	}
	out[3] = '-'
	return string(out[:])
}
