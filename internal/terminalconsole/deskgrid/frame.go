package deskgrid

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Kind is the kind byte of a frame on the renderer's input pipe.
type Kind byte

// The kinds of frame. A renderer has one lead, so no frame names a lead.
const (
	// KindBytes carries bytes of the lead's terminal output.
	KindBytes Kind = 1
	// KindResize carries the pane's new size: rows then columns, each two
	// bytes, big-endian.
	KindResize Kind = 2
	// KindReset throws away the picture and starts it empty, at the size the
	// last resize gave. Its payload is empty.
	KindReset Kind = 3
	// KindSnapshot carries a total length, an offset and one canonical chunk.
	KindSnapshot Kind = 4
	// KindHistory carries one chunk of the lead's older rows, which scrolled
	// off its screen, laid out as a chunk of a snapshot.
	KindHistory Kind = 5
	// KindScroll asks for another part of the picture: a [Scroll], then the
	// number of rows the pane shows, two bytes, big-endian.
	KindScroll Kind = 6
)

// Scroll is the direction byte of a KindScroll frame.
type Scroll byte

// The directions. Zero is none of them.
const (
	// ScrollOlder asks for the part above the one shown.
	ScrollOlder Scroll = 1
	// ScrollNewer asks for the part below the one shown.
	ScrollNewer Scroll = 2
	// ScrollLive asks for the newest part, the lead's screen.
	ScrollLive Scroll = 3
)

// MaxPayload is the most bytes a frame carries.
const MaxPayload = 64 << 10

// ErrFrame is returned, wrapped, for a frame that breaks a rule of the
// format: test with errors.Is.
var ErrFrame = errors.New("deskgrid: invalid frame")

// Frame is one message to a renderer.
type Frame struct {
	Kind    Kind
	Payload []byte
}

// ResizePayload returns the payload of a KindResize frame, or an error for a
// size outside 1..MaxRows by 1..MaxCols.
func ResizePayload(rows, cols int) ([]byte, error) {
	if rows < 1 || rows > MaxRows || cols < 1 || cols > MaxCols {
		return nil, fmt.Errorf("%w: size %dx%d", ErrFrame, rows, cols)
	}
	return binary.BigEndian.AppendUint16(binary.BigEndian.AppendUint16(nil, uint16(rows)), uint16(cols)), nil
}

// ParseResize reads the size of a KindResize payload, with the limits of
// ResizePayload.
func ParseResize(p []byte) (rows, cols int, err error) {
	if len(p) != 4 {
		return 0, 0, fmt.Errorf("%w: resize payload of %d bytes", ErrFrame, len(p))
	}
	rows, cols = int(binary.BigEndian.Uint16(p)), int(binary.BigEndian.Uint16(p[2:]))
	if rows < 1 || rows > MaxRows || cols < 1 || cols > MaxCols {
		return 0, 0, fmt.Errorf("%w: size %dx%d", ErrFrame, rows, cols)
	}
	return rows, cols, nil
}

// ScrollPayload returns the payload of a KindScroll frame, or an error for
// another direction or a number of rows outside 1..MaxRows.
func ScrollPayload(dir Scroll, rows int) ([]byte, error) {
	if err := checkScroll(dir, rows); err != nil {
		return nil, err
	}
	return binary.BigEndian.AppendUint16([]byte{byte(dir)}, uint16(rows)), nil
}

// ParseScroll reads the direction and the rows of a KindScroll payload, with
// the limits of ScrollPayload.
func ParseScroll(p []byte) (Scroll, int, error) {
	if len(p) != 3 {
		return 0, 0, fmt.Errorf("%w: scroll payload of %d bytes", ErrFrame, len(p))
	}
	dir, rows := Scroll(p[0]), int(binary.BigEndian.Uint16(p[1:]))
	if err := checkScroll(dir, rows); err != nil {
		return 0, 0, err
	}
	return dir, rows, nil
}

func checkScroll(dir Scroll, rows int) error {
	if dir < ScrollOlder || dir > ScrollLive {
		return fmt.Errorf("%w: scroll direction %d", ErrFrame, dir)
	}
	if rows < 1 || rows > MaxRows {
		return fmt.Errorf("%w: scroll by a pane of %d rows", ErrFrame, rows)
	}
	return nil
}

// checkFrame is the rule both directions apply.
func checkFrame(kind Kind, payload []byte) error {
	switch kind {
	case KindSnapshot:
		_, _, err := ChunkBounds(payload)
		return err
	case KindHistory:
		_, _, err := chunkBounds(KindHistory, HistoryLimit, payload)
		return err
	case KindBytes:
		if len(payload) == 0 {
			return fmt.Errorf("%w: empty bytes frame", ErrFrame)
		}
		if len(payload) > MaxPayload {
			return fmt.Errorf("%w: payload of %d bytes", ErrFrame, len(payload))
		}
	case KindResize:
		_, _, err := ParseResize(payload)
		return err
	case KindScroll:
		_, _, err := ParseScroll(payload)
		return err
	case KindReset:
		if len(payload) != 0 {
			return fmt.Errorf("%w: reset with a payload", ErrFrame)
		}
	default:
		return fmt.Errorf("%w: kind %d", ErrFrame, kind)
	}
	return nil
}

// WriteFrame writes one frame: a four-byte big-endian payload length, the kind
// byte, the payload. It writes nothing for a frame ReadFrame would refuse, and
// the frame goes out in one Write.
func WriteFrame(w io.Writer, kind Kind, payload []byte) error {
	if err := checkFrame(kind, payload); err != nil {
		return err
	}
	b := make([]byte, 0, 5+len(payload))
	b = binary.BigEndian.AppendUint32(b, uint32(len(payload)))
	b = append(b, byte(kind))
	b = append(b, payload...)
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

// ReadFrame reads one frame. It returns io.EOF only at a frame boundary, and
// io.ErrUnexpectedEOF inside a frame. A length over MaxPayload is refused
// before any payload is read or allocated, and so is an unknown kind or a
// payload the kind does not allow.
func ReadFrame(r io.Reader) (Frame, error) {
	var head [5]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return Frame{}, err
	}
	n := binary.BigEndian.Uint32(head[:4])
	if n > MaxPayload {
		return Frame{}, fmt.Errorf("%w: length %d", ErrFrame, n)
	}
	f := Frame{Kind: Kind(head[4]), Payload: make([]byte, n)}
	if _, err := io.ReadFull(r, f.Payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return Frame{}, err
	}
	if err := checkFrame(f.Kind, f.Payload); err != nil {
		return Frame{}, err
	}
	return f, nil
}
