package leadrecord

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"time"

	"ataniq/internal/leadholder/wire"
)

// Version is the format version that this package writes and the only one it
// reads.
const Version = 1

// MaxAt is the latest time of a record. A recording that goes on for longer
// needs a new segment.
const MaxAt = 24 * time.Hour

const (
	magic      = "ataniqLR"
	intentLen  = 32
	versionEnd = len(magic) + 4
	// fixedLen is the header up to and including the length of the lead's name.
	fixedLen     = versionEnd + 8 + 8 + intentLen + 2 + 2 + 1
	sumLen       = 4
	maxHeaderLen = fixedLen + wire.MaxLead + sumLen
	// recordLen is what a record has before its frame.
	recordLen = 8 + 2*sumLen
	// maxStart is the last millisecond of the year 9999.
	maxStart = 253402300799999
)

var (
	// ErrVersion is a segment of a format version that this package lacks.
	// The version is read before the header's checksum, which another version
	// may place elsewhere, so a damaged version field also reads as this.
	ErrVersion = errors.New("leadrecord: unknown format version")
	// ErrDamaged is a file that is no segment, or a segment that is wrong in
	// another way than being cut off at its end.
	ErrDamaged = errors.New("leadrecord: damaged segment")
)

func damaged(err error) error { return fmt.Errorf("%w: %w", ErrDamaged, err) }

// Header says what a segment is a recording of.
type Header struct {
	// Lead is the lead's role name, 1 to [wire.MaxLead] bytes of plain text.
	Lead string
	// Launch is the launch that was recorded.
	Launch wire.LaunchID
	// Start is the wall clock at the start of the segment. The file has whole
	// milliseconds, and a [Reader] returns UTC.
	Start time.Time
	// Size is the size of the terminal at the start.
	Size wire.Size
}

func (h Header) validate() error {
	if h.Lead == "" || wire.Sanitize(h.Lead, wire.MaxLead, false) != h.Lead {
		return fmt.Errorf("the lead's name is not 1 to %d bytes of plain text", wire.MaxLead)
	}
	if err := h.Launch.Validate(); err != nil {
		return err
	}
	if ms := h.Start.UnixMilli(); ms < 1 || ms > maxStart {
		return errors.New("the start time is out of range")
	}
	caps := wire.DefaultCaps()
	if h.Size.Columns < 1 || h.Size.Columns > caps.MaxColumns || h.Size.Rows < 1 || h.Size.Rows > caps.MaxRows {
		return fmt.Errorf("the terminal size %dx%d is out of range", h.Size.Columns, h.Size.Rows)
	}
	return nil
}

// Record is one frame and its time since the start of the segment.
type Record struct {
	At    time.Duration
	Frame wire.Frame
}

// order is the rule for the records of a segment, the same for both ends.
type order struct {
	started bool
	last    time.Duration
}

func (o *order) check(at time.Duration, typ byte) error {
	if at < o.last || at > MaxAt {
		return errors.New("the time of a record goes back or is out of range")
	}
	switch typ {
	case wire.TypeSnapshot:
	case wire.TypeOutput, wire.TypeModes, wire.TypeSize, wire.TypeState,
		wire.TypeRole, wire.TypeCheck, wire.TypeNotice, wire.TypeExit:
		if !o.started {
			return errors.New("the first frame is not a snapshot")
		}
	default:
		// This includes a Welcome, which belongs to one connection, and a
		// History, which the holder never gives its recorder.
		return fmt.Errorf("frame type 0x%02x does not belong in a recording", typ)
	}
	return nil
}

func (o *order) took(at time.Duration) { o.started, o.last = true, at }

// headSum is the checksum of a record's time, payload checksum and frame
// header. b starts with the record.
func headSum(b []byte) uint32 {
	return crc32.Update(crc32.ChecksumIEEE(b[:recordLen-sumLen]), crc32.IEEETable, b[recordLen:recordLen+wire.HeaderLen])
}

// Writer writes one segment. It is not safe for concurrent use.
type Writer struct {
	w     io.Writer
	order order
	err   error
}

// NewWriter writes the header h to w and returns a Writer for the records. It
// writes nothing when h is not valid.
func NewWriter(w io.Writer, h Header) (*Writer, error) {
	if err := h.validate(); err != nil {
		return nil, fmt.Errorf("leadrecord: header: %w", err)
	}
	b := make([]byte, 0, maxHeaderLen)
	b = append(b, magic...)
	b = binary.BigEndian.AppendUint32(b, Version)
	b = binary.BigEndian.AppendUint64(b, uint64(h.Start.UnixMilli()))
	b = binary.BigEndian.AppendUint64(b, h.Launch.Epoch)
	b = append(b, h.Launch.Intent...)
	b = binary.BigEndian.AppendUint16(b, uint16(h.Size.Columns))
	b = binary.BigEndian.AppendUint16(b, uint16(h.Size.Rows))
	b = append(b, byte(len(h.Lead)))
	b = append(b, h.Lead...)
	b = binary.BigEndian.AppendUint32(b, crc32.ChecksumIEEE(b))
	wr := &Writer{w: w}
	if err := wr.write(b); err != nil {
		return nil, err
	}
	return wr, nil
}

// Append writes one record with one call to the underlying writer. A record
// that no [Reader] would accept is refused before anything is written, and does
// not break the Writer. After a failed write the segment may end inside a
// record, so every later call returns that error.
func (w *Writer) Append(rec Record) error {
	if w.err != nil {
		return w.err
	}
	if err := w.order.check(rec.At, rec.Frame.Type); err != nil {
		return fmt.Errorf("leadrecord: %w", err)
	}
	var buf bytes.Buffer
	buf.Grow(recordLen + wire.HeaderLen + len(rec.Frame.Payload))
	buf.Write(make([]byte, recordLen))
	if err := wire.Write(&buf, wire.ToClient, rec.Frame.Type, rec.Frame.Payload); err != nil {
		return err
	}
	b := buf.Bytes()
	binary.BigEndian.PutUint64(b, uint64(rec.At))
	binary.BigEndian.PutUint32(b[8:], crc32.ChecksumIEEE(rec.Frame.Payload))
	binary.BigEndian.PutUint32(b[12:], headSum(b))
	if err := w.write(b); err != nil {
		return err
	}
	w.order.took(rec.At)
	return nil
}

func (w *Writer) write(b []byte) error {
	n, err := w.w.Write(b)
	if err == nil && n < len(b) {
		err = io.ErrShortWrite
	}
	w.err = err
	return err
}

// Reader reads one segment. It is not safe for concurrent use.
type Reader struct {
	br     *bufio.Reader
	frames *wire.Reader
	header Header
	order  order
	cut    bool
	err    error
}

// NewReader reads the header of a segment from r, which it may read ahead of
// what it returns. A segment that ends before its header is whole holds nothing
// to show, and the error is then [io.EOF]. So does a file of at most
// [MaxZeroTail] zero bytes. Other errors are [ErrVersion], [ErrDamaged] and
// what r returned.
func NewReader(r io.Reader) (*Reader, error) {
	br := bufio.NewReader(r)
	zw := &zeroWatch{r: br}
	h, err := readHeader(zw)
	if errors.Is(err, ErrDamaged) && !zw.nonzero {
		if zeros, zerr := zeroTail(br, zw.n); zerr != nil {
			err = zerr
		} else if zeros {
			err = io.EOF
		}
	}
	if err == io.ErrUnexpectedEOF {
		err = io.EOF
	}
	if err != nil {
		return nil, err
	}
	return &Reader{br: br, frames: wire.NewReader(br, wire.ToClient), header: h}, nil
}

// MaxZeroTail is the most zero bytes that end a segment as a cut-off end. A
// power loss can leave the last writes of a file as zeros. More zeros than this
// are damage, so that a source that never ends still ends the reader.
const MaxZeroTail = 1 << 20

// zeroWatch counts the bytes it passed on and notes whether one was not zero.
type zeroWatch struct {
	r       io.Reader
	n       int
	nonzero bool
}

func (z *zeroWatch) Read(p []byte) (int, error) {
	n, err := z.r.Read(p)
	for _, c := range p[:n] {
		z.nonzero = z.nonzero || c != 0
	}
	z.n += n
	return n, err
}

// zeroTail reads the rest of br and reports whether it is all zero and, with
// the read zeros before it, at most MaxZeroTail bytes. It stops at the first
// byte that is not zero and at the first byte over the bound. An error other
// than the end of br is returned.
func zeroTail(br *bufio.Reader, read int) (bool, error) {
	total := read
	for {
		// Peek fills the buffer and refuses a reader that makes no progress.
		p, err := br.Peek(br.Size())
		for _, c := range p {
			if c != 0 {
				return false, nil
			}
		}
		if total += len(p); total > MaxZeroTail {
			return false, nil
		}
		if _, derr := br.Discard(len(p)); derr != nil {
			return false, derr
		}
		switch {
		case err == io.EOF:
			return true, nil
		case err != nil:
			return false, err
		}
	}
}

// zeroEnd reports whether a record whose head is right and whose payload is
// wrong is a cut-off end: nothing follows it in br, and the payload ends in 1
// to MaxZeroTail zero bytes. A power loss leaves that when the zeros begin at a
// block boundary inside the record. An error other than the end of br is
// returned.
func zeroEnd(br *bufio.Reader, payload []byte) (bool, error) {
	if _, err := br.Peek(1); err != io.EOF {
		return false, err
	}
	run := 0
	for i := len(payload) - 1; i >= 0 && payload[i] == 0; i-- {
		if run++; run > MaxZeroTail {
			return false, nil
		}
	}
	return run > 0, nil
}

func readHeader(r io.Reader) (Header, error) {
	var b [maxHeaderLen]byte
	n, err := io.ReadFull(r, b[:versionEnd])
	if got := b[:min(n, len(magic))]; !bytes.HasPrefix([]byte(magic), got) {
		return Header{}, damaged(errors.New("this is not a recording"))
	}
	if err != nil {
		return Header{}, err
	}
	// The version comes before the checksum: another version may have another
	// header. A damaged version therefore reads as ErrVersion.
	if v := binary.BigEndian.Uint32(b[len(magic):]); v != Version {
		return Header{}, fmt.Errorf("%w: %d", ErrVersion, v)
	}
	if _, err := io.ReadFull(r, b[versionEnd:fixedLen]); err != nil {
		return Header{}, err
	}
	end := fixedLen + int(b[fixedLen-1])
	if end > fixedLen+wire.MaxLead {
		return Header{}, damaged(errors.New("the lead's name is too long"))
	}
	if _, err := io.ReadFull(r, b[fixedLen:end+sumLen]); err != nil {
		return Header{}, err
	}
	if binary.BigEndian.Uint32(b[end:]) != crc32.ChecksumIEEE(b[:end]) {
		return Header{}, damaged(errors.New("the header's checksum is wrong"))
	}
	f := b[versionEnd:]
	h := Header{
		Start: time.UnixMilli(int64(binary.BigEndian.Uint64(f))).UTC(),
		Launch: wire.LaunchID{
			Epoch:  binary.BigEndian.Uint64(f[8:]),
			Intent: string(f[16 : 16+intentLen]),
		},
		Size: wire.Size{
			Columns: int(binary.BigEndian.Uint16(f[16+intentLen:])),
			Rows:    int(binary.BigEndian.Uint16(f[18+intentLen:])),
		},
		Lead: string(b[fixedLen:end]),
	}
	if err := h.validate(); err != nil {
		return Header{}, damaged(err)
	}
	return h, nil
}

// Header returns the segment's header.
func (rd *Reader) Header() Header { return rd.header }

// Next returns the next record. The payload is the caller's to keep. The error
// is [io.EOF] at the end of the segment, also when its last record is cut off
// (see [Reader.CutOff]), [ErrDamaged], or what the underlying reader returned.
// Every later call returns the same error.
func (rd *Reader) Next() (Record, error) {
	if rd.err != nil {
		return Record{}, rd.err
	}
	rec, err := rd.next()
	if err != nil {
		rd.err = err
		return Record{}, err
	}
	rd.order.took(rec.At)
	return rec, nil
}

func (rd *Reader) next() (Record, error) {
	head, err := rd.br.Peek(recordLen + wire.HeaderLen)
	if err != nil {
		rd.cut = err == io.EOF && len(head) > 0
		return Record{}, err
	}
	if binary.BigEndian.Uint32(head[12:]) != headSum(head) {
		// The head is still unread, so the zeros are counted from the start
		// of the record. A head of zeros never has a right checksum.
		zeros, err := zeroTail(rd.br, 0)
		switch {
		case err != nil:
			return Record{}, err
		case zeros:
			rd.cut = true
			return Record{}, io.EOF
		}
		return Record{}, damaged(errors.New("the checksum of a record's head is wrong"))
	}
	// A time over the range of a Duration turns negative, which check refuses.
	at := time.Duration(binary.BigEndian.Uint64(head))
	sum := binary.BigEndian.Uint32(head[8:])
	if err := rd.order.check(at, head[recordLen]); err != nil {
		return Record{}, damaged(err)
	}
	if _, err := rd.br.Discard(recordLen); err != nil {
		return Record{}, err
	}
	f, err := rd.frames.Next()
	switch {
	case err == io.ErrUnexpectedEOF:
		rd.cut = true
		return Record{}, io.EOF
	case errors.Is(err, wire.ErrTooLarge), errors.Is(err, wire.ErrTooSmall):
		return Record{}, damaged(err)
	case err != nil:
		return Record{}, err
	}
	if crc32.ChecksumIEEE(f.Payload) != sum {
		zeros, err := zeroEnd(rd.br, f.Payload)
		switch {
		case err != nil:
			return Record{}, err
		case zeros:
			rd.cut = true
			return Record{}, io.EOF
		}
		return Record{}, damaged(errors.New("the checksum of a payload is wrong"))
	}
	return Record{At: at, Frame: f}, nil
}

// CutOff reports, after [io.EOF] from [Reader.Next], whether the segment ended
// inside a record. That is how a holder that was killed leaves it. The part of
// the record that is there is not returned.
func (rd *Reader) CutOff() bool { return rd.cut }
