package deskgrid

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// The limits of a grid. A pane is never larger than these, and the broker
// bounds what it draws to its own pane in any case.
const (
	MaxRows = 256
	MaxCols = 512

	// MaxKept is the most rows that scrolled off a renderer keeps.
	MaxKept = 2000

	cellBytes = 13
	// placeBytes is the trailer that says where in the kept rows a grid is:
	// Above and Kept, two bytes each, then one byte of flags.
	placeBytes = 5
	// MaxGridBytes is the largest grid frame body: every row full, and the
	// trailer.
	MaxGridBytes = 2 + MaxRows*(2+MaxCols*cellBytes) + placeBytes
)

// The flags of the trailer. A bit that is not one of them is refused.
const (
	flagFullScreen = 1 << iota
	flagOldest

	allFlags = flagFullScreen | flagOldest
)

// ErrGrid is returned, wrapped, for a grid that breaks a rule: test with
// errors.Is.
var ErrGrid = errors.New("deskgrid: invalid grid")

// Color is a cell colour. The top byte is the kind: 0 the terminal's default
// (the rest is zero), 1 an indexed colour (the low byte, the rest zero), 2 a
// true colour (the low three bytes are red, green and blue).
type Color uint32

// Default is the terminal's own colour.
const Default Color = 0

// Indexed is palette colour n.
func Indexed(n uint8) Color { return 1<<24 | Color(n) }

// RGB is a true colour.
func RGB(r, g, b uint8) Color { return 2<<24 | Color(r)<<16 | Color(g)<<8 | Color(b) }

func (c Color) valid() bool {
	switch c >> 24 {
	case 0:
		return c == 0
	case 1:
		return c>>8 == 1<<16
	case 2:
		return true
	}
	return false
}

// Attrs is a set of cell attributes.
type Attrs uint8

// The attributes. Conceal and rapid blink are not among them: nothing a lead
// prints may hide text from the owner.
const (
	Bold Attrs = 1 << iota
	Faint
	Italic
	Underline
	Blink
	Reverse
	Strike

	allAttrs = Bold | Faint | Italic | Underline | Blink | Reverse | Strike
)

// Cell is one cell of a grid. Rune is one printable rune; a space is a blank
// cell. A cell does not say how wide it is: the broker measures.
type Cell struct {
	Rune   rune
	FG, BG Color
	Attrs  Attrs
}

func (c Cell) check() error {
	switch {
	case c.Rune <= 0 || !Printable(c.Rune):
		return fmt.Errorf("%w: rune %#x is not printable", ErrGrid, c.Rune)
	case !c.FG.valid() || !c.BG.valid():
		return fmt.Errorf("%w: colour %#x or %#x", ErrGrid, uint32(c.FG), uint32(c.BG))
	case c.Attrs&^allAttrs != 0:
		return fmt.Errorf("%w: attributes %#x", ErrGrid, uint8(c.Attrs))
	}
	return nil
}

// Grid is a renderer's picture of its lead: rows of cells, top to bottom. The
// rows need not be of one length: a renderer leaves out the cell that a wide
// rune covers, and the broker lays the runes out itself.
//
// The other fields say where in the lead's rows the picture is. They are the
// renderer's claim, for words only: [Draw] does not look at them.
type Grid struct {
	Rows [][]Cell

	// Above is how many rows the picture is above the newest part. Zero is the
	// live part.
	Above int
	// Kept is how many rows that scrolled off the renderer keeps.
	Kept int
	// FullScreen is set while the lead draws on its full-screen page, which
	// keeps no rows.
	FullScreen bool
	// Oldest is set when the first row shown is the oldest one kept.
	Oldest bool
}

// Check returns an error that matches ErrGrid when g is over a limit, holds a
// cell that breaks a rule or says it is at a place that cannot be: Kept is 0 to
// MaxKept, Above is 0 to Kept+MaxRows, and Oldest needs an Above that is not
// zero.
func (g *Grid) Check() error {
	if len(g.Rows) > MaxRows {
		return fmt.Errorf("%w: %d rows", ErrGrid, len(g.Rows))
	}
	if err := g.checkPlace(); err != nil {
		return err
	}
	for _, row := range g.Rows {
		if len(row) > MaxCols {
			return fmt.Errorf("%w: a row of %d cells", ErrGrid, len(row))
		}
		for _, c := range row {
			if err := c.check(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *Grid) checkPlace() error {
	switch {
	case g.Kept < 0 || g.Kept > MaxKept:
		return fmt.Errorf("%w: %d rows kept", ErrGrid, g.Kept)
	case g.Above < 0 || g.Above > g.Kept+MaxRows:
		return fmt.Errorf("%w: %d rows above the newest part with %d kept", ErrGrid, g.Above, g.Kept)
	case g.Oldest && g.Above == 0:
		return fmt.Errorf("%w: the live part starts at the oldest row", ErrGrid)
	}
	return nil
}

// hasPlace reports whether a field of the trailer is not zero.
func (g *Grid) hasPlace() bool {
	return g.Above != 0 || g.Kept != 0 || g.FullScreen || g.Oldest
}

// EncodeGrid writes g as one frame: a four-byte big-endian body length, the
// row count (two bytes), and for each row its cell count (two bytes) and its
// cells (rune, foreground, background as four bytes each, attributes one byte).
// When a field beside Rows is not zero a trailer of five bytes follows the last
// row: Above and Kept (two bytes each) and the flags (bit 0 FullScreen, bit 1
// Oldest). A grid DecodeGrid would refuse is not written.
func EncodeGrid(w io.Writer, g *Grid) error {
	if err := g.Check(); err != nil {
		return err
	}
	n := 2
	for _, row := range g.Rows {
		n += 2 + len(row)*cellBytes
	}
	if g.hasPlace() {
		n += placeBytes
	}
	b := make([]byte, 0, 4+n)
	b = binary.BigEndian.AppendUint32(b, uint32(n))
	b = binary.BigEndian.AppendUint16(b, uint16(len(g.Rows)))
	for _, row := range g.Rows {
		b = binary.BigEndian.AppendUint16(b, uint16(len(row)))
		for _, c := range row {
			b = binary.BigEndian.AppendUint32(b, uint32(c.Rune))
			b = binary.BigEndian.AppendUint32(b, uint32(c.FG))
			b = binary.BigEndian.AppendUint32(b, uint32(c.BG))
			b = append(b, byte(c.Attrs))
		}
	}
	if g.hasPlace() {
		var flags byte
		if g.FullScreen {
			flags |= flagFullScreen
		}
		if g.Oldest {
			flags |= flagOldest
		}
		b = binary.BigEndian.AppendUint16(b, uint16(g.Above))
		b = binary.BigEndian.AppendUint16(b, uint16(g.Kept))
		b = append(b, flags)
	}
	_, err := w.Write(b)
	return err
}

// DecodeGrid reads one grid frame, strictly. It returns io.EOF only at a frame
// boundary. A body length over MaxGridBytes is refused before it is read; a
// count over a limit, a body whose length does not match its counts, a rune
// that is not printable, an unknown colour or attribute bit, all return an
// error that matches ErrGrid (a short read is io.ErrUnexpectedEOF), and no
// part of the grid is returned. After the last row comes nothing or exactly the
// trailer of EncodeGrid. A trailer with an unknown flag, one of zeros and one
// that Check refuses are errors too, so a grid has one encoding.
func DecodeGrid(r io.Reader) (*Grid, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(head[:])
	if n > MaxGridBytes || n < 2 {
		return nil, fmt.Errorf("%w: body of %d bytes", ErrGrid, n)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return nil, err
	}
	rows := int(binary.BigEndian.Uint16(body))
	if rows > MaxRows {
		return nil, fmt.Errorf("%w: %d rows", ErrGrid, rows)
	}
	body = body[2:]
	g := &Grid{Rows: make([][]Cell, 0, rows)}
	for range rows {
		if len(body) < 2 {
			return nil, fmt.Errorf("%w: body ends inside a row header", ErrGrid)
		}
		cols := int(binary.BigEndian.Uint16(body))
		body = body[2:]
		if cols > MaxCols {
			return nil, fmt.Errorf("%w: a row of %d cells", ErrGrid, cols)
		}
		if len(body) < cols*cellBytes {
			return nil, fmt.Errorf("%w: body ends inside a row", ErrGrid)
		}
		row := make([]Cell, cols)
		for i := range row {
			c := Cell{
				Rune:  rune(binary.BigEndian.Uint32(body)),
				FG:    Color(binary.BigEndian.Uint32(body[4:])),
				BG:    Color(binary.BigEndian.Uint32(body[8:])),
				Attrs: Attrs(body[12]),
			}
			body = body[cellBytes:]
			if err := c.check(); err != nil {
				return nil, err
			}
			row[i] = c
		}
		g.Rows = append(g.Rows, row)
	}
	if len(body) == 0 {
		return g, nil
	}
	if len(body) != placeBytes {
		return nil, fmt.Errorf("%w: %d bytes after the last row", ErrGrid, len(body))
	}
	flags := body[4]
	if flags&^allFlags != 0 {
		return nil, fmt.Errorf("%w: flags %#x", ErrGrid, flags)
	}
	g.Above, g.Kept = int(binary.BigEndian.Uint16(body)), int(binary.BigEndian.Uint16(body[2:]))
	g.FullScreen, g.Oldest = flags&flagFullScreen != 0, flags&flagOldest != 0
	if !g.hasPlace() {
		return nil, fmt.Errorf("%w: a trailer of zeros", ErrGrid)
	}
	if err := g.checkPlace(); err != nil {
		return nil, err
	}
	return g, nil
}
