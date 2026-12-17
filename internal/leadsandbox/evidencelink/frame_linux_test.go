package evidencelink

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"

	"ataniq/internal/leadsandbox/assert"
)

func encoded(first, second []byte) []byte {
	var data []byte
	for _, b := range [][]byte{first, second, nil} {
		data = binary.BigEndian.AppendUint32(data, uint32(len(b)))
		data = append(data, b...)
	}
	return data
}

func TestFramesExact(t *testing.T) {
	for _, tc := range []struct {
		format        framing
		first, second []byte
	}{
		{toChild, []byte{0, '\n', 255}, []byte{0}},
		{toChild, make([]byte, MaxBootstrapBytes), make([]byte, MaxRequestBytes)},
		{toHolder, make([]byte, MaxReplyBytes), append(bytes.Repeat([]byte("x"), assert.MaxReportLineBytes-1), '\n')},
	} {
		var buf bytes.Buffer
		if err := tc.format.write(&buf, tc.first, tc.second); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(buf.Bytes(), encoded(tc.first, tc.second)) {
			t.Fatal("wrong wire bytes")
		}
		first, second, err := tc.format.read(iotest.OneByteReader(&buf))
		if err != nil || !bytes.Equal(tc.first, first) || !bytes.Equal(tc.second, second) {
			t.Fatal("frames changed in transit")
		}
	}
}

func mustReject(t *testing.T, format framing, r io.Reader) {
	t.Helper()
	a, b, err := format.read(r)
	if a != nil || b != nil || err != ErrLink {
		t.Fatalf("expected no data and ErrLink, got lengths %d and %d, error %v", len(a), len(b), err)
	}
}

func TestFramesLimits(t *testing.T) {
	opaque, line := []byte("private"), []byte("line\n")
	for _, tc := range []struct {
		format        framing
		first, second []byte
	}{
		{toChild, nil, opaque},
		{toChild, opaque, nil},
		{toChild, make([]byte, MaxBootstrapBytes+1), opaque},
		{toChild, opaque, make([]byte, MaxRequestBytes+1)},
		{toHolder, nil, line},
		{toHolder, make([]byte, MaxReplyBytes+1), line},
		{toHolder, opaque, append(make([]byte, assert.MaxReportLineBytes), '\n')},
		{toHolder, opaque, nil},
		{toHolder, opaque, []byte("\n")},
		{toHolder, opaque, []byte("line")},
		{toHolder, opaque, []byte("line\r\n")},
		{toHolder, opaque, []byte("line\nsecond\n")},
		{toHolder, opaque, []byte("line\nsuffix")},
	} {
		var buf bytes.Buffer
		if err := tc.format.write(&buf, tc.first, tc.second); err != ErrLink || buf.Len() != 0 {
			t.Fatal("invalid outbound frames not refused before writing")
		}
		mustReject(t, tc.format, bytes.NewReader(encoded(tc.first, tc.second)))
	}
}

func TestFramesRequireEndAndEOF(t *testing.T) {
	wire := encoded([]byte("private"), []byte("line\n"))
	for _, format := range []framing{toChild, toHolder} {
		for i := range wire {
			mustReject(t, format, bytes.NewReader(wire[:i]))
		}
		mustReject(t, format, bytes.NewReader(append(bytes.Clone(wire), 0)))
		mustReject(t, format, bytes.NewReader(bytes.Repeat(wire, 2)))
		mustReject(t, format, bytes.NewReader([]byte{255, 255, 255, 255}))
		mustReject(t, format, bytes.NewReader(append(bytes.Clone(wire[:len(wire)-4]), wire...)))
		bad := errors.New("private diagnostic")
		mustReject(t, format, io.MultiReader(bytes.NewReader(wire), iotest.ErrReader(bad)))
		if err := format.write(errorWriter{bad}, []byte("private"), []byte("line\n")); err != ErrLink {
			t.Fatal("write error not redacted")
		}
	}
}

type errorWriter struct{ error }

func (w errorWriter) Write([]byte) (int, error) { return 0, w.error }
