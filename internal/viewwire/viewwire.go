package viewwire

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
)

// MaxPartBytes is the most payload bytes one line carries. Its base64 form
// and the rest of the line, with the LF, fit [clientapi.MaxResponseBytes].
const MaxPartBytes = 512 << 10

// The two frames of a view stream.
const (
	FrameView = "view"
	FrameEnd  = "view-end"
)

// The reasons of an end line. The set is closed: any other reason is refused
// on encode and on decode.
const (
	// EndNoLaunch: the target is not a current row of the principal's
	// directory, or has no launch.
	EndNoLaunch = "no-launch"
	// EndHolderUnreachable: the holder could not be reached.
	EndHolderUnreachable = "holder-unreachable"
	// EndHolderBusy: the holder's viewer place stayed taken.
	EndHolderBusy = "holder-busy"
	// EndHolderRefused: the holder refused the ticket or answered with
	// something but a good Welcome.
	EndHolderRefused = "holder-refused"
	// EndHolderEnded: the holder closed the connection.
	EndHolderEnded = "holder-ended"
	// EndHolderProtocol: the holder broke the frame layer.
	EndHolderProtocol = "holder-protocol"
	// EndRelayBusy: the daemon relays as many views as it may.
	EndRelayBusy = "relay-busy"
	// EndClosing: the daemon is closing the view.
	EndClosing = "closing"
)

var endReasons = []string{
	EndNoLaunch, EndHolderUnreachable, EndHolderBusy, EndHolderRefused,
	EndHolderEnded, EndHolderProtocol, EndRelayBusy, EndClosing,
}

// EndReasons returns the reasons of an end line, in a fresh slice.
func EndReasons() []string { return append([]string(nil), endReasons...) }

// ValidEndReason reports whether r is a reason of an end line.
func ValidEndReason(r string) bool {
	for _, e := range endReasons {
		if r == e {
			return true
		}
	}
	return false
}

// Errors. They are wrapped with a fixed detail that never holds a line's
// data; test with errors.Is.
var (
	// ErrLine is a line that is not one of this grammar, or breaks the order
	// of the stream.
	ErrLine = errors.New("viewwire: malformed view line")
	// ErrTooLarge is a line over the response cap, or a frame whose size
	// passes the cap of its type.
	ErrTooLarge = errors.New("viewwire: over the size limit")
	// ErrEnded is an encode after the end line.
	ErrEnded = errors.New("viewwire: the view stream has ended")
)

func lineErr(why string) error { return fmt.Errorf("%w: %s", ErrLine, why) }

func sizeErr(why string) error { return fmt.Errorf("%w: %s", ErrTooLarge, why) }

// EndError is an end line that a [Reader] read: the view ended for Reason.
type EndError struct {
	Reason string
}

func (e *EndError) Error() string { return "viewwire: the view ended: " + e.Reason }

// holderTypes are the holder-to-client frame types of the attach protocol and
// their names on a view stream. A test checks the table against wire's.
var holderTypes = []struct {
	typ  byte
	name string
}{
	{wire.TypeWelcome, "welcome"}, {wire.TypeSnapshot, "snapshot"}, {wire.TypeOutput, "output"},
	{wire.TypeModes, "modes"}, {wire.TypeSize, "size"}, {wire.TypeState, "state"},
	{wire.TypeRole, "role"}, {wire.TypeCheck, "check"}, {wire.TypeNotice, "notice"},
	{wire.TypeExit, "exit"}, {wire.TypeHistory, "history"},
}

func typeName(typ byte) (string, bool) {
	for _, t := range holderTypes {
		if t.typ == typ {
			return t.name, true
		}
	}
	return "", false
}

func typeOf(name string) (byte, bool) {
	for _, t := range holderTypes {
		if t.name == name {
			return t.typ, true
		}
	}
	return 0, false
}

// ---- encoding ----

// Encoder writes the lines of one view stream. It is not safe for concurrent
// use. Lines are returned without their LF.
type Encoder struct {
	seq   uint64
	ended bool
}

// Frame returns the lines of one holder frame. See [Encoder.EachLine].
func (e *Encoder) Frame(typ byte, payload []byte) ([][]byte, error) {
	var lines [][]byte
	err := e.EachLine(typ, payload, func(line []byte) error {
		lines = append(lines, line)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return lines, nil
}

// EachLine passes the lines of one holder frame to emit, one at a time, so
// that a caller need not hold the whole encoded frame. It refuses, before
// emit is called, a type that is not holder-to-client and a payload that the
// holder's frame layer refuses for its type (over its cap, or under its
// minimum). An error of emit ends the encoder: it is returned, and nothing
// more is encoded.
func (e *Encoder) EachLine(typ byte, payload []byte, emit func(line []byte) error) error {
	if e.ended {
		return ErrEnded
	}
	name, ok := typeName(typ)
	if !ok {
		return lineErr("not a holder-to-client frame type")
	}
	if err := wire.Write(io.Discard, wire.ToClient, typ, payload); err != nil {
		if errors.Is(err, wire.ErrTooLarge) {
			return sizeErr("a payload over the cap of its type")
		}
		return lineErr("a payload the frame layer refuses")
	}
	for part, off := uint64(0), 0; ; part++ {
		end := min(off+MaxPartBytes, len(payload))
		last := end == len(payload)
		e.seq++
		if err := emit(appendView(nil, e.seq, name, part, last, payload[off:end])); err != nil {
			e.ended = true
			return err
		}
		if last {
			return nil
		}
		off = end
	}
}

// End returns the end line. Nothing can be encoded after it.
func (e *Encoder) End(reason string) ([]byte, error) {
	if e.ended {
		return nil, ErrEnded
	}
	if !ValidEndReason(reason) {
		return nil, lineErr("not a reason of an end line")
	}
	e.ended = true
	e.seq++
	return appendEnd(nil, e.seq, reason), nil
}

func appendHead(b []byte, frame string, seq uint64) []byte {
	b = append(b, `{"protocol":"`...)
	b = append(b, clientapi.ProtocolV2...)
	b = append(b, `","frame":"`...)
	b = append(b, frame...)
	b = append(b, `","seq":`...)
	return strconv.AppendUint(b, seq, 10)
}

func appendView(b []byte, seq uint64, name string, part uint64, last bool, data []byte) []byte {
	if b == nil {
		b = make([]byte, 0, 160+base64.StdEncoding.EncodedLen(len(data)))
	}
	b = appendHead(b, FrameView, seq)
	b = append(b, `,"type":"`...)
	b = append(b, name...)
	b = append(b, `","part":`...)
	b = strconv.AppendUint(b, part, 10)
	b = append(b, `,"last":`...)
	b = strconv.AppendBool(b, last)
	b = append(b, `,"data":"`...)
	b = base64.StdEncoding.AppendEncode(b, data)
	return append(b, `"}`...)
}

func appendEnd(b []byte, seq uint64, reason string) []byte {
	b = appendHead(b, FrameEnd, seq)
	b = append(b, `,"reason":"`...)
	b = append(b, reason...)
	return append(b, `"}`...)
}

// ---- decoding ----

// viewLine is one decoded line of a view stream.
type viewLine struct {
	end    bool
	seq    uint64
	typ    byte
	part   uint64
	last   bool
	data   []byte
	reason string
}

// The fixed starts of the two lines.
var (
	viewHead = []byte(`{"protocol":"` + clientapi.ProtocolV2 + `","frame":"` + FrameView + `","seq":`)
	endHead  = []byte(`{"protocol":"` + clientapi.ProtocolV2 + `","frame":"` + FrameEnd + `","seq":`)
)

// cutUint reads a canonical unsigned decimal number at the start of b.
func cutUint(b []byte) (uint64, []byte, bool) {
	i := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		i++
	}
	if i == 0 || (b[0] == '0' && i > 1) {
		return 0, nil, false
	}
	n, err := strconv.ParseUint(string(b[:i]), 10, 64)
	return n, b[i:], err == nil
}

// cut cuts the fixed text sep from the start of b.
func cut(b []byte, sep string, ok bool) ([]byte, bool) {
	if !ok {
		return nil, false
	}
	return bytes.CutPrefix(b, []byte(sep))
}

// isBase64 reports whether b can be standard base64 with padding: groups of
// four, and no CR or LF, the two characters the decoder skips. The strict
// decoder refuses every other character outside the alphabet.
func isBase64(b []byte) bool {
	return len(b)%4 == 0 && bytes.IndexByte(b, '\r') < 0 && bytes.IndexByte(b, '\n') < 0
}

// decodeLine decodes one line (without its LF). It accepts only the bytes
// the encoder writes: the members in their order, no white space, no escape,
// canonical numbers and canonical padded base64. Any other form of the same
// values (an unknown, missing, repeated, case-folded or null member among
// them) is refused.
func decodeLine(b []byte) (viewLine, error) {
	var l viewLine
	var ok bool
	if rest, found := bytes.CutPrefix(b, endHead); found {
		l.end = true
		if l.seq, rest, ok = cutUint(rest); !ok || l.seq == 0 {
			return l, lineErr("seq is not a number from 1")
		}
		rest, ok = cut(rest, `,"reason":"`, true)
		reason, found := bytes.CutSuffix(rest, []byte(`"}`))
		if !ok || !found || !ValidEndReason(string(reason)) {
			return l, lineErr("not an end line with a reason of the set")
		}
		l.reason = string(reason)
		return l, nil
	}
	rest, found := bytes.CutPrefix(b, viewHead)
	if !found {
		return l, lineErr("not a line of a view stream in the encoder's form")
	}
	if l.seq, rest, ok = cutUint(rest); !ok || l.seq == 0 {
		return l, lineErr("seq is not a number from 1")
	}
	rest, ok = cut(rest, `,"type":"`, true)
	i := bytes.IndexByte(rest, '"')
	if !ok || i < 0 {
		return l, lineErr("not a view line in the encoder's form")
	}
	if l.typ, ok = typeOf(string(rest[:i])); !ok {
		return l, lineErr("not a holder-to-client frame type")
	}
	if rest, ok = cut(rest[i:], `","part":`, true); ok {
		l.part, rest, ok = cutUint(rest)
	}
	if rest, ok = cut(rest, `,"last":`, ok); ok {
		switch {
		case bytes.HasPrefix(rest, []byte("true")):
			l.last, rest = true, rest[4:]
		case bytes.HasPrefix(rest, []byte("false")):
			rest = rest[5:]
		default:
			ok = false
		}
	}
	rest, ok = cut(rest, `,"data":"`, ok)
	data, found := bytes.CutSuffix(rest, []byte(`"}`))
	if !ok || !found {
		return l, lineErr("not a view line in the encoder's form")
	}
	if !isBase64(data) || base64.StdEncoding.DecodedLen(len(data)) > MaxPartBytes+2 {
		return l, lineErr("data is not standard base64 of at most one part")
	}
	l.data = make([]byte, base64.StdEncoding.DecodedLen(len(data)))
	n, err := base64.StdEncoding.Strict().Decode(l.data, data)
	if err != nil || n > MaxPartBytes {
		return l, lineErr("data is not canonical standard base64 of at most one part")
	}
	l.data = l.data[:n]
	return l, nil
}

// Reader reads the lines of one view stream and returns whole frames. It is
// not safe for concurrent use. After an error that is not an end line every
// later call returns the same error.
type Reader struct {
	br    *bufio.Reader
	seq   uint64
	ended bool
	err   error

	// The frame being assembled.
	inFrame bool
	typ     byte
	part    uint64
	cap     int
	buf     []byte
}

// NewReader returns a Reader of the lines of r. A *bufio.Reader is used as it
// is, so that a caller that read lines before (the answer to the open frame)
// loses nothing it buffered.
func NewReader(r io.Reader) *Reader {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReaderSize(r, 64<<10)
	}
	return &Reader{br: br}
}

// readLine reads one line within [clientapi.MaxResponseBytes] with its LF and
// returns it without the LF. A stream that ends between lines is io.EOF, one
// that ends inside a line io.ErrUnexpectedEOF.
func (r *Reader) readLine() ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.br.ReadSlice('\n')
		if len(line)+len(chunk) > clientapi.MaxResponseBytes {
			return nil, sizeErr("a line over the response cap")
		}
		line = append(line, chunk...)
		switch {
		case err == nil:
			return line[:len(line)-1], nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF) && len(line) > 0:
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
}

func (r *Reader) fail(err error) (wire.Frame, error) {
	r.err, r.buf = err, nil
	return wire.Frame{}, err
}

// Next reads lines until a frame is whole and returns it. An end line is an
// [*EndError]; a call after it reads io.EOF when the stream ends, and refuses
// anything else.
func (r *Reader) Next() (wire.Frame, error) {
	if r.err != nil {
		return wire.Frame{}, r.err
	}
	if r.ended {
		_, err := r.readLine()
		if err == nil {
			err = lineErr("a line after the end line")
		}
		return r.fail(err)
	}
	for {
		b, err := r.readLine()
		if err != nil {
			if errors.Is(err, io.EOF) && r.inFrame {
				err = io.ErrUnexpectedEOF
			}
			return r.fail(err)
		}
		l, err := decodeLine(b)
		if err != nil {
			return r.fail(err)
		}
		if l.seq != r.seq+1 {
			return r.fail(lineErr("a gap or a repeat in seq"))
		}
		r.seq = l.seq
		if l.end {
			if r.inFrame {
				return r.fail(lineErr("an end line inside a frame"))
			}
			r.ended = true
			return wire.Frame{}, &EndError{Reason: l.reason}
		}
		switch {
		case !r.inFrame && l.part != 0:
			return r.fail(lineErr("a frame that does not start at part 0"))
		case !r.inFrame:
			r.inFrame, r.typ, r.part, r.buf = true, l.typ, 0, nil
			r.cap, _ = wire.Cap(l.typ)
		case l.typ != r.typ:
			return r.fail(lineErr("a type change inside a frame"))
		case l.part != r.part+1:
			return r.fail(lineErr("a part out of order"))
		default:
			r.part = l.part
		}
		if len(l.data) == 0 && (l.part != 0 || !l.last) {
			return r.fail(lineErr("an empty part of a frame of several parts"))
		}
		if len(r.buf)+len(l.data) > r.cap {
			return r.fail(sizeErr("a frame over the cap of its type"))
		}
		r.buf = append(r.buf, l.data...)
		if !l.last {
			continue
		}
		r.inFrame = false
		f, err := checkFrame(r.typ, r.buf)
		r.buf = nil
		if err != nil {
			return r.fail(err)
		}
		return f, nil
	}
}

// checkFrame reads a whole frame again through the holder's frame reader, as
// if it came from the holder's socket.
func checkFrame(typ byte, payload []byte) (wire.Frame, error) {
	n := len(payload)
	hdr := [wire.HeaderLen]byte{typ, byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	f, err := wire.NewReader(io.MultiReader(bytes.NewReader(hdr[:]), bytes.NewReader(payload)), wire.ToClient).Next()
	switch {
	case err == nil:
		return f, nil
	case errors.Is(err, wire.ErrTooLarge):
		return wire.Frame{}, sizeErr("a frame over the cap of its type")
	}
	return wire.Frame{}, lineErr("a frame the holder's frame layer refuses")
}
