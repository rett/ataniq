// Package frame is the wire codec of the home gate (internal/homegate) and of
// the daemon's root admin socket, which reuses it with kinds of its own.
//
// A frame is a 4-byte big-endian length, then a payload of that many bytes: a
// version byte (1), a kind byte, and the body, which is canonical JSON
// (RFC 8785 as the assignment wire profile has it: members in sorted order,
// no white space, integers only). The length counts the whole payload, so at
// most max bytes follow the length. The reader refuses a length above max
// before it allocates, and a length below 2.
//
// Decoding is strict. Unmarshal accepts a body only when it is exactly the
// canonical encoding of the value it decoded into, which refuses in one rule
// an unknown member, a missing member (a value left at its zero would encode
// differently), a duplicate member, a member name in another case, white
// space, a different order, a number written another way, and trailing bytes.
// Counters travel as decimal strings (see [Counter]) so that no value is
// lost to a number type with 53 bits.
//
// The package imports the standard library and internal/assignment/wire (for
// the canonical encoder), nothing else of this module.
package frame

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"ataniq/internal/assignment/wire"
)

const (
	// Version is the only frame version.
	Version = 1
	// MaxFrame is the longest payload of an ordinary frame.
	MaxFrame = 64 << 10
	// MaxLarge is the longest payload of a snapshot reply.
	MaxLarge = 256 << 10

	headerLen  = 4
	prefixLen  = 2 // version and kind
	maxCounter = 1<<64 - 1
)

var (
	// ErrTooLarge is a frame, or a body, over the limit. A reader returns it
	// after the four length bytes and nothing more.
	ErrTooLarge = errors.New("frame: too large")
	// ErrMalformed is a frame or body the strict decoder refuses.
	ErrMalformed = errors.New("frame: malformed")
	// ErrVersion is a frame with a version other than 1.
	ErrVersion = errors.New("frame: unknown version")
	// ErrNotCanonical is a body that decodes but is not the canonical
	// encoding of what it decoded into: an unknown, missing, duplicate or
	// differently written member, a different order, spacing or trailing
	// bytes. It matches [ErrMalformed].
	ErrNotCanonical = fmt.Errorf("%w: not canonical, or members unknown or missing", ErrMalformed)
)

// Frame is one decoded frame.
type Frame struct {
	Kind byte
	Body []byte
}

// Write writes one frame of the given kind in a single call to w. The payload
// (two prefix bytes and body) must not exceed max.
func Write(w io.Writer, kind byte, body []byte, max int) error {
	n := prefixLen + len(body)
	if n > max {
		return fmt.Errorf("%w: %d bytes over %d", ErrTooLarge, n, max)
	}
	buf := make([]byte, 0, headerLen+n)
	buf = binary.BigEndian.AppendUint32(buf, uint32(n))
	buf = append(buf, Version, kind)
	buf = append(buf, body...)
	_, err := w.Write(buf)
	return err
}

// WriteValue marshals v canonically and writes it as a frame of the given
// kind.
func WriteValue(w io.Writer, kind byte, v any, max int) error {
	body, err := Marshal(v, max-prefixLen)
	if err != nil {
		return err
	}
	return Write(w, kind, body, max)
}

// Read reads one frame whose payload is at most max bytes.
func Read(r io.Reader, max int) (Frame, error) {
	return read(r, max, nil)
}

// ReadConn reads one frame from c. It waits at most idle for the first byte
// (no limit when idle is 0), and once a byte has arrived the rest of the frame
// must come within started (no limit when 0). It leaves a read deadline on c.
func ReadConn(c net.Conn, max int, idle, started time.Duration) (Frame, error) {
	deadline := func(d time.Duration) {
		if d > 0 {
			c.SetReadDeadline(time.Now().Add(d))
		} else {
			c.SetReadDeadline(time.Time{})
		}
	}
	deadline(idle)
	return read(c, max, func() { deadline(started) })
}

func read(r io.Reader, max int, begun func()) (Frame, error) {
	var head [headerLen]byte
	if _, err := io.ReadFull(r, head[:1]); err != nil {
		return Frame{}, err
	}
	if begun != nil {
		begun()
	}
	if _, err := io.ReadFull(r, head[1:]); err != nil {
		return Frame{}, unexpected(err)
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > uint32(max) {
		return Frame{}, fmt.Errorf("%w: length %d over %d", ErrTooLarge, n, max)
	}
	if n < prefixLen {
		return Frame{}, fmt.Errorf("%w: length %d has no version and kind", ErrMalformed, n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		return Frame{}, unexpected(err)
	}
	if payload[0] != Version {
		return Frame{}, fmt.Errorf("%w %d", ErrVersion, payload[0])
	}
	return Frame{Kind: payload[1], Body: payload[prefixLen:]}, nil
}

func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// Marshal returns the canonical JSON of v, at most max bytes. Only integers
// are allowed as numbers; use [Counter] for a counter.
func Marshal(v any, max int) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if len(raw) > max {
		return nil, fmt.Errorf("%w: body of %d bytes over %d", ErrTooLarge, len(raw), max)
	}
	out, err := wire.CanonicalizeLimit(raw, max)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	return out, nil
}

// Unmarshal decodes a body of at most max bytes into v, which must be a
// pointer, and refuses it unless it is exactly the canonical encoding of the
// value that came out of it.
func Unmarshal(raw []byte, v any, max int) error {
	if len(raw) > max {
		return fmt.Errorf("%w: body of %d bytes over %d", ErrTooLarge, len(raw), max)
	}
	canon, err := wire.CanonicalizeLimit(raw, max)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if string(canon) != string(raw) {
		return ErrNotCanonical
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	again, err := Marshal(v, max)
	if err != nil {
		return err
	}
	if string(again) != string(raw) {
		return ErrNotCanonical
	}
	return nil
}

// Counter is an unsigned 64-bit counter that travels as a decimal string
// without leading zeros ("0", "17"), so that no number type truncates it. The
// decoder refuses a JSON number, a sign, a space, a leading zero and a value
// over 2^64-1.
type Counter uint64

// MarshalJSON writes the decimal string.
func (c Counter) MarshalJSON() ([]byte, error) {
	return strconv.AppendQuote(nil, strconv.FormatUint(uint64(c), 10)), nil
}

// UnmarshalJSON reads the decimal string.
func (c *Counter) UnmarshalJSON(b []byte) error {
	var s string
	if len(b) < 2 || b[0] != '"' || json.Unmarshal(b, &s) != nil {
		return fmt.Errorf("%w: a counter is a decimal string", ErrMalformed)
	}
	if len(s) == 0 || len(s) > 20 || (len(s) > 1 && s[0] == '0') {
		return fmt.Errorf("%w: counter %q is not canonical", ErrMalformed, s)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return fmt.Errorf("%w: counter %q is not canonical", ErrMalformed, s)
		}
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil || n > maxCounter {
		return fmt.Errorf("%w: counter %q is out of range", ErrMalformed, s)
	}
	*c = Counter(n)
	return nil
}
