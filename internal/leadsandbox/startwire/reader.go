// The writer of a frame, and the reader of each side of the connection.

package startwire

import (
	"encoding/binary"
	"io"
)

// minLength is the least length field of a frame: the kind byte and the
// object "{}".
const minLength = 3

// Write checks the rules of the body, builds the whole frame, header and
// body, and writes it with one call of w.Write. A body that breaks a rule, or
// whose frame is over the bound of its kind, is refused with an [*Error] and
// nothing is written. An error of w is returned as it is.
func Write(w io.Writer, b Body) error {
	if b == nil {
		return malformed("there is no body")
	}
	if e := b.check(); e != nil {
		return e
	}
	data, e := encode(b)
	if e != nil {
		return e
	}
	n := 1 + len(data)
	if n > Bound(b.Kind()) {
		return refuse(CodeStartOversize, "the frame is over the bound of its kind")
	}
	frame := make([]byte, 4+n)
	binary.BigEndian.PutUint32(frame, uint32(n))
	frame[4] = byte(b.Kind())
	copy(frame[5:], data)
	_, err := w.Write(frame)
	return err
}

// Reader reads the frames one side of the connection takes, one at a time.
// It is not safe for use by more than one goroutine.
type Reader struct {
	r      io.Reader
	holder bool
	pos    int // the frames taken so far; an end takes it to 3
	hook   func()
	err    error
}

// NewHolderReader returns the reader of the holder, over what the starter
// writes. It takes "hello" or "end", then "ready" or "end", then "end", and
// after an "end" nothing. An "end" with the code "exited" is taken only in
// the third place.
func NewHolderReader(r io.Reader) *Reader { return &Reader{r: r, holder: true} }

// NewStarterReader returns the reader of the starter, over what the holder
// writes. It takes "start", then "launch", then nothing.
func NewStarterReader(r io.Reader) *Reader { return &Reader{r: r} }

// OnFirstByte sets the one function the reader calls after it has read the
// first byte of each frame and before it reads the second. The caller sets
// its deadline for the rest of the frame there; this package keeps no time.
func (r *Reader) OnFirstByte(f func()) { r.hook = f }

// takes says whether the reader takes a frame of the kind in its present
// place.
func (r *Reader) takes(k Kind) bool {
	switch {
	case !r.holder:
		return (r.pos == 0 && k == KindStart) || (r.pos == 1 && k == KindLaunch)
	case r.pos == 0:
		return k == KindHello || k == KindEnd
	case r.pos == 1:
		return k == KindReady || k == KindEnd
	}
	return r.pos == 2 && k == KindEnd
}

// Next reads exactly one frame, and no byte more, and returns its body.
//
// The checks run on the header before any byte of the body is read: the kind
// is one of the five (start-malformed), the reader takes it now
// (start-order), and the length is at least 3 (start-malformed) and at most
// the bound of the kind (start-oversize). Only then is a buffer made and the
// body read and decoded. An "end" with the code "exited" before the third
// place is start-order, which only the body can say.
//
// End of input before the first byte of a frame returns io.EOF as it is. End
// of input after it is a refusal, start-malformed. An error of the reader
// other than the end of input is returned as it is. After any error the
// reader is spent: every later call returns the same error and reads nothing.
func (r *Reader) Next() (Body, error) {
	if r.err != nil {
		return nil, r.err
	}
	b, err := r.next()
	if err != nil {
		r.err = err
		return nil, err
	}
	return b, nil
}

func cut(err error) error {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return malformed("the input ended inside a frame")
	}
	return err
}

func (r *Reader) next() (Body, error) {
	var h [5]byte
	if _, err := io.ReadFull(r.r, h[:1]); err != nil {
		return nil, err
	}
	if r.hook != nil {
		r.hook()
	}
	if _, err := io.ReadFull(r.r, h[1:]); err != nil {
		return nil, cut(err)
	}
	length, kind := binary.BigEndian.Uint32(h[:4]), Kind(h[4])
	switch {
	case Bound(kind) == 0:
		return nil, malformed("the kind byte is not one of the five kinds")
	case !r.takes(kind):
		return nil, refuse(CodeStartOrder, "the frame is not the one this side takes now")
	case length < minLength:
		return nil, malformed("the length field is under the least frame")
	case uint64(length) > uint64(Bound(kind)):
		return nil, refuse(CodeStartOversize, "the length field is over the bound of its kind")
	}
	data := make([]byte, length-1)
	if _, err := io.ReadFull(r.r, data); err != nil {
		return nil, cut(err)
	}
	b, e := decode(kind, data)
	if e != nil {
		return nil, e
	}
	if end, ok := b.(End); ok && r.holder && r.pos < 2 && end.Code == CodeExited {
		return nil, refuse(CodeStartOrder, "an end that exited came before the third place")
	}
	if kind == KindEnd {
		r.pos = 3
	} else {
		r.pos++
	}
	return b, nil
}
