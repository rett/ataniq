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

// chunkHeader is the total length then the offset, each four bytes,
// big-endian, ahead of the data of a KindSnapshot payload.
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
	if len(b) <= chunkHeader || len(b) > MaxPayload {
		return 0, 0, fmt.Errorf("%w: snapshot chunk of %d bytes", ErrFrame, len(b))
	}
	t, o := binary.BigEndian.Uint32(b), binary.BigEndian.Uint32(b[4:])
	if t == 0 || t > SnapshotLimit {
		return 0, 0, fmt.Errorf("%w: snapshot total %d", ErrFrame, t)
	}
	if o >= t || o%chunkSize != 0 {
		return 0, 0, fmt.Errorf("%w: snapshot offset %d of %d", ErrFrame, o, t)
	}
	if want := min(int(t-o), chunkSize); len(b)-chunkHeader != want {
		return 0, 0, fmt.Errorf("%w: snapshot chunk of %d data bytes, want %d", ErrFrame, len(b)-chunkHeader, want)
	}
	return int(t), int(o), nil
}

// WriteSnapshot writes data as KindSnapshot frames, in order, each in one
// Write. It refuses empty data or data over SnapshotLimit before writing
// anything, and returns the first write error, leaving the later chunks
// unwritten.
func WriteSnapshot(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > SnapshotLimit {
		return fmt.Errorf("%w: snapshot of %d bytes", ErrFrame, len(data))
	}
	b := make([]byte, chunkHeader, MaxPayload)
	binary.BigEndian.PutUint32(b, uint32(len(data)))
	for off := 0; off < len(data); off += chunkSize {
		binary.BigEndian.PutUint32(b[4:], uint32(off))
		if err := WriteFrame(w, KindSnapshot, append(b, data[off:min(off+chunkSize, len(data))]...)); err != nil {
			return err
		}
	}
	return nil
}

// ReadSnapshot joins the snapshot whose first chunk is first, read from r. It
// returns the whole snapshot or nothing: a first chunk that is not the first of
// its snapshot, or a later one that is of another kind, another total, repeated
// or out of order, is refused with ErrFrame, and a stream that ends first with
// io.ErrUnexpectedEOF. The buffer is allocated only after the first chunk has
// passed ChunkBounds, so its size never exceeds SnapshotLimit.
func ReadSnapshot(r io.Reader, first Frame) ([]byte, error) {
	if first.Kind != KindSnapshot {
		return nil, fmt.Errorf("%w: kind %d starts a snapshot", ErrFrame, first.Kind)
	}
	total, off, err := ChunkBounds(first.Payload)
	if err != nil {
		return nil, err
	}
	if off != 0 {
		return nil, fmt.Errorf("%w: snapshot starts at offset %d", ErrFrame, off)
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
		if next.Kind != KindSnapshot {
			return nil, fmt.Errorf("%w: kind %d inside a snapshot", ErrFrame, next.Kind)
		}
		size, offset, err := ChunkBounds(next.Payload)
		if err != nil {
			return nil, err
		}
		if size != total || offset != n {
			return nil, fmt.Errorf("%w: snapshot chunk at %d of %d, want %d of %d", ErrFrame, offset, size, n, total)
		}
		n += copy(data[n:], next.Payload[chunkHeader:])
	}
	return data, nil
}
