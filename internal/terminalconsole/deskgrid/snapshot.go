package deskgrid

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// SnapshotLimit is the most bytes one snapshot carries. Snapshot transactions
// travel on one view's ordered pipe, never interleaved.
const SnapshotLimit = 19<<20 - 8

// HistoryLimit is the most bytes one history, the older rows of a lead,
// carries. A history travels as a snapshot does, never interleaved.
const HistoryLimit = 4 << 20

// chunkHeader is the total length then the offset, each four bytes,
// big-endian, ahead of the data of a KindSnapshot or KindHistory payload.
const chunkHeader = 8

// chunkSize is the most data one chunk carries. Every chunk but the last is
// full, so an offset is always a multiple of it.
const chunkSize = MaxPayload - chunkHeader

// ChunkBounds checks the payload of a KindSnapshot frame and returns its total
// length and offset. It refuses a payload with no data, one over MaxPayload, a
// total of zero or over SnapshotLimit, an offset at or past the total or off a
// chunk boundary, and a data length other than a full chunk or the rest of the
// total. It allocates nothing.
func ChunkBounds(b []byte) (total, off int, err error) {
	return chunkBounds(KindSnapshot, SnapshotLimit, b)
}

// WriteSnapshot writes data as KindSnapshot frames, in order, each in one
// Write. It refuses empty data or data over SnapshotLimit before writing
// anything, and returns the first write error, leaving the later chunks
// unwritten.
func WriteSnapshot(w io.Writer, data []byte) error {
	return writeChunks(w, KindSnapshot, SnapshotLimit, data)
}

// ReadSnapshot joins the snapshot whose first chunk is first, read from r. It
// returns the whole snapshot or nothing: a first chunk that is not the first of
// its snapshot, or a later one that is of another kind, another total, repeated
// or out of order, is refused with ErrFrame, and a stream that ends first with
// io.ErrUnexpectedEOF. The buffer is allocated only after the first chunk has
// passed ChunkBounds, so its size never exceeds SnapshotLimit.
func ReadSnapshot(r io.Reader, first Frame) ([]byte, error) {
	return readChunks(r, KindSnapshot, SnapshotLimit, first)
}

// WriteHistory writes data as KindHistory frames, with the rules of
// WriteSnapshot and the limit HistoryLimit.
func WriteHistory(w io.Writer, data []byte) error {
	return writeChunks(w, KindHistory, HistoryLimit, data)
}

// ReadHistory joins the history whose first chunk is first, read from r, with
// the rules of ReadSnapshot and the limit HistoryLimit. The bytes are opaque
// here: whoever decodes them checks them.
func ReadHistory(r io.Reader, first Frame) ([]byte, error) {
	return readChunks(r, KindHistory, HistoryLimit, first)
}

// chunkName is what an error calls the thing that chunks of a kind make up.
func chunkName(kind Kind) string {
	if kind == KindHistory {
		return "history"
	}
	return "snapshot"
}

// chunkBounds is ChunkBounds for a chunk of the given kind and its limit.
func chunkBounds(kind Kind, limit int, b []byte) (total, off int, err error) {
	if len(b) <= chunkHeader || len(b) > MaxPayload {
		return 0, 0, fmt.Errorf("%w: %s chunk of %d bytes", ErrFrame, chunkName(kind), len(b))
	}
	t, o := binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:])
	if t == 0 || t > uint32(limit) {
		return 0, 0, fmt.Errorf("%w: %s total %d", ErrFrame, chunkName(kind), t)
	}
	if o >= t || o%chunkSize != 0 {
		return 0, 0, fmt.Errorf("%w: %s offset %d of %d", ErrFrame, chunkName(kind), o, t)
	}
	if want := min(int(t-o), chunkSize); len(b)-chunkHeader != want {
		return 0, 0, fmt.Errorf("%w: %s chunk of %d data bytes, want %d", ErrFrame, chunkName(kind), len(b)-chunkHeader, want)
	}
	return int(t), int(o), nil
}

// writeChunks is WriteSnapshot for the given kind and its limit.
func writeChunks(w io.Writer, kind Kind, limit int, data []byte) error {
	if len(data) == 0 || len(data) > limit {
		return fmt.Errorf("%w: %s of %d bytes", ErrFrame, chunkName(kind), len(data))
	}
	b := make([]byte, chunkHeader, MaxPayload)
	binary.BigEndian.PutUint32(b, uint32(len(data)))
	for off := 0; off < len(data); off += chunkSize {
		binary.BigEndian.PutUint32(b[4:], uint32(off))
		if err := WriteFrame(w, kind, append(b, data[off:min(off+chunkSize, len(data))]...)); err != nil {
			return err
		}
	}
	return nil
}

// readChunks is ReadSnapshot for the given kind and its limit. It allocates the
// buffer only after the first chunk has passed chunkBounds.
func readChunks(r io.Reader, kind Kind, limit int, first Frame) ([]byte, error) {
	if first.Kind != kind {
		return nil, fmt.Errorf("%w: kind %d starts a %s", ErrFrame, first.Kind, chunkName(kind))
	}
	total, off, err := chunkBounds(kind, limit, first.Payload)
	if err != nil {
		return nil, err
	}
	if off != 0 {
		return nil, fmt.Errorf("%w: %s starts at offset %d", ErrFrame, chunkName(kind), off)
	}
	data := make([]byte, total)
	n := copy(data, first.Payload[chunkHeader:])
	for n < total {
		next, err := ReadFrame(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return nil, err
		}
		if next.Kind != kind {
			return nil, fmt.Errorf("%w: kind %d inside a %s", ErrFrame, next.Kind, chunkName(kind))
		}
		size, offset, err := chunkBounds(kind, limit, next.Payload)
		if err != nil {
			return nil, err
		}
		if size != total || offset != n {
			return nil, fmt.Errorf("%w: %s chunk at %d of %d, want %d of %d", ErrFrame, chunkName(kind), offset, size, n, total)
		}
		n += copy(data[n:], next.Payload[chunkHeader:])
	}
	return data, nil
}
