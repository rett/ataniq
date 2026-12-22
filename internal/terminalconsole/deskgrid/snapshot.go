package deskgrid

import (
	"encoding/binary"
	"io"
)

// Snapshot transactions travel on one view's ordered pipe, never interleaved.
const SnapshotLimit = 19<<20 - 8
const chunkHeader = 8
const chunkSize = MaxPayload - chunkHeader

func ChunkBounds(b []byte) (int, int, error) {
	if len(b) <= chunkHeader || len(b) > MaxPayload {
		return 0, 0, ErrFrame
	}
	total := int(binary.BigEndian.Uint32(b))
	off := int(binary.BigEndian.Uint32(b[4:]))
	if total <= 0 || total > SnapshotLimit || off < 0 || off >= total || off%chunkSize != 0 || len(b)-chunkHeader != min(total-off, chunkSize) {
		return 0, 0, ErrFrame
	}
	return total, off, nil
}

func WriteSnapshot(w io.Writer, data []byte) error {
	if len(data) == 0 || len(data) > SnapshotLimit {
		return ErrFrame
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

func ReadSnapshot(r io.Reader, first Frame) ([]byte, error) {
	total, off, err := ChunkBounds(first.Payload)
	if first.Kind != KindSnapshot || err != nil || off != 0 {
		return nil, ErrFrame
	}
	data := make([]byte, total)
	n := copy(data, first.Payload[chunkHeader:])
	for n < total {
		next, err := ReadFrame(r)
		if err != nil {
			return nil, io.ErrUnexpectedEOF
		}
		size, offset, err := ChunkBounds(next.Payload)
		if next.Kind != KindSnapshot || err != nil || size != total || offset != n {
			return nil, ErrFrame
		}
		n += copy(data[n:], next.Payload[chunkHeader:])
	}
	return data, nil
}
