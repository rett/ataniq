package evidencelink

import (
	"bytes"
	"encoding/binary"
	"io"

	"ataniq/internal/leadsandbox/assert"
)

// Inclusive limits for the three opaque frames. The probe line has its own
// limit, assert.MaxReportLineBytes, including the one terminating LF.
const (
	MaxBootstrapBytes = 64 << 10
	MaxRequestBytes   = 4 << 20
	MaxReplyBytes     = 64 << 10
)

// Each direction contains two nonempty frames in order, a zero length
// marking the end, then EOF. Lengths are unsigned big-endian byte counts.
// Even a complete end marker without EOF is insufficient.
type framing struct {
	first, second int
	probeLine     bool
}

var (
	toChild  = framing{MaxBootstrapBytes, MaxRequestBytes, false}
	toHolder = framing{MaxReplyBytes, assert.MaxReportLineBytes, true}
)

func (f framing) validSecond(b []byte) bool {
	return !f.probeLine || (len(b) > 1 && b[len(b)-1] == '\n' && !bytes.ContainsAny(b[:len(b)-1], "\r\n"))
}

func (f framing) write(w io.Writer, first, second []byte) error {
	if len(first) == 0 || len(first) > f.first ||
		len(second) == 0 || len(second) > f.second || !f.validSecond(second) {
		return ErrLink
	}
	for _, body := range [][]byte{first, second, nil} {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(len(body)))
		if n, err := w.Write(header[:]); err != nil || n != len(header) {
			return ErrLink
		}
		if len(body) != 0 {
			if n, err := w.Write(body); err != nil || n != len(body) {
				return ErrLink
			}
		}
	}
	return nil
}

func readFrame(r io.Reader, limit int) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, ErrLink
	}
	size := binary.BigEndian.Uint32(header[:])
	if size == 0 || size > uint32(limit) {
		return nil, ErrLink
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(r, body); err != nil {
		clear(body)
		return nil, ErrLink
	}
	return body, nil
}

func (f framing) read(r io.Reader) ([]byte, []byte, error) {
	first, err := readFrame(r, f.first)
	if err != nil {
		return nil, nil, ErrLink
	}
	second, err := readFrame(r, f.second)
	if err != nil || !f.validSecond(second) || !atEnd(r) {
		clear(first)
		clear(second)
		return nil, nil, ErrLink
	}
	return first, second, nil
}

func atEnd(r io.Reader) bool {
	var end [4]byte
	if _, err := io.ReadFull(r, end[:]); err != nil || end != [4]byte{} {
		return false
	}
	var trailing [1]byte
	n, err := r.Read(trailing[:])
	return n == 0 && err == io.EOF
}
