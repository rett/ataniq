package screen

import (
	"bytes"
	"strconv"

	"ataniq/internal/exchange/gitenv"
)

// maxBatchHeader is the longest header line of "cat-file --batch" and
// "--batch-check" accepted: an id, a type and a size.
const maxBatchHeader = 128

// batchReader reads the output of "cat-file --batch" as it arrives: for each
// object a line "<id> <type> <size>", the content and a newline. The objects
// must be those of want, in order, of the type typ, and when sizes is set of
// those sizes. It holds no content: each piece goes to content as it comes.
type batchReader struct {
	want  []string
	sizes []int64
	typ   string
	// object, when set, gets the size of object i from its header, before
	// any of its content; content gets each piece of the content; end is
	// called after its last piece. Each may stop the run with an error.
	object  func(i int, size int64) error
	content func(i int, p []byte) error
	end     func(i int) error

	i     int
	state int
	head  []byte
	left  int64
}

const (
	inHeader = iota
	inContent
	inNewline
)

func (b *batchReader) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		switch b.state {
		case inHeader:
			j := bytes.IndexByte(p, '\n')
			part := p
			if j >= 0 {
				part = p[:j]
			}
			if len(b.head)+len(part) > maxBatchHeader {
				return 0, errBadOutput
			}
			b.head = append(b.head, part...)
			if j < 0 {
				return n, nil
			}
			p = p[j+1:]
			size, err := b.header()
			if err != nil {
				return 0, err
			}
			if b.object != nil {
				if err := b.object(b.i, size); err != nil {
					return 0, err
				}
			}
			b.head, b.left = b.head[:0], size
			b.state = inContent
			if size == 0 {
				b.state = inNewline
			}
		case inContent:
			k := min(int64(len(p)), b.left)
			if err := b.content(b.i, p[:k]); err != nil {
				return 0, err
			}
			p, b.left = p[k:], b.left-k
			if b.left == 0 {
				b.state = inNewline
			}
		case inNewline:
			if p[0] != '\n' {
				return 0, errBadOutput
			}
			p = p[1:]
			if err := b.end(b.i); err != nil {
				return 0, err
			}
			b.i++
			b.state = inHeader
		}
	}
	return n, nil
}

// header checks the header line of object b.i and returns its size.
func (b *batchReader) header() (int64, error) {
	if b.i >= len(b.want) {
		return 0, errBadOutput
	}
	id, typ, size, ok := parseBatchLine(b.head)
	if !ok || id != b.want[b.i] || typ != b.typ || (b.sizes != nil && size != b.sizes[b.i]) {
		return 0, errBadOutput
	}
	return size, nil
}

// finish reports an error unless every object of want was read whole.
func (b *batchReader) finish() error {
	if b.i != len(b.want) || b.state != inHeader || len(b.head) > 0 {
		return errBadOutput
	}
	return nil
}

// parseBatchLine reads "<id> <type> <size>" (no newline). A line such as
// "<id> missing" is not one.
func parseBatchLine(line []byte) (id, typ string, size int64, ok bool) {
	parts := bytes.Split(line, []byte{' '})
	if len(parts) != 3 || !gitenv.IsObjectID(string(parts[0])) || len(parts[2]) == 0 || len(parts[2]) > 19 {
		return "", "", 0, false
	}
	n, err := strconv.ParseInt(string(parts[2]), 10, 64)
	if err != nil || n < 0 || parts[2][0] == '+' {
		return "", "", 0, false
	}
	return string(parts[0]), string(parts[1]), n, true
}

// markerScan searches one object's content, piece by piece, for the markers
// of a Screen. It carries the last bytes of a piece to the next, so a marker
// that two pieces share is found; it holds no more than that.
type markerScan struct {
	s     *Screen
	tail  []byte
	found bool
}

func (m *markerScan) reset() {
	m.tail, m.found = m.tail[:0], false
}

func (m *markerScan) write(p []byte) {
	if m.found || len(m.s.cfg.Markers) == 0 || len(p) == 0 {
		return
	}
	if len(m.tail) > 0 {
		// The seam: the carried bytes and the start of this piece.
		seam := append(m.tail, p[:min(m.s.keep, len(p))]...)
		if m.s.hasMarker(seam) {
			m.found = true
			return
		}
		m.tail = seam[:len(m.tail)]
	}
	if m.s.hasMarker(p) {
		m.found = true
		return
	}
	// Carry the last keep bytes of what was seen so far.
	if len(p) >= m.s.keep {
		m.tail = append(m.tail[:0], p[len(p)-m.s.keep:]...)
		return
	}
	m.tail = append(m.tail, p...)
	if extra := len(m.tail) - m.s.keep; extra > 0 {
		m.tail = append(m.tail[:0], m.tail[extra:]...)
	}
}
