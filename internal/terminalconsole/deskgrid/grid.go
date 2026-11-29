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

	cellBytes = 13
	// MaxGridBytes is the largest grid frame body: every row full.
	MaxGridBytes = 2 + MaxRows*(2+MaxCols*cellBytes)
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
type Grid struct {
	Rows [][]Cell
}

// Check returns an error that matches ErrGrid when g is over a limit or holds
// a cell that breaks a rule.
func (g *Grid) Check() error {
	if len(g.Rows) > MaxRows {
		return fmt.Errorf("%w: %d rows", ErrGrid, len(g.Rows))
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

// EncodeGrid writes g as one frame: a four-byte big-endian body length, the
// row count (two bytes), and for each row its cell count (two bytes) and its
// cells (rune, foreground, background as four bytes each, attributes one byte).
// A grid DecodeGrid would refuse is not written.
func EncodeGrid(w io.Writer, g *Grid) error {
	if err := g.Check(); err != nil {
		return err
	}
	n := 2
	for _, row := range g.Rows {
		n += 2 + len(row)*cellBytes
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
	_, err := w.Write(b)
	return err
}

// DecodeGrid reads one grid frame, strictly. It returns io.EOF only at a frame
// boundary. A body length over MaxGridBytes is refused before it is read; a
// count over a limit, a body whose length does not match its counts, a rune
// that is not printable, an unknown colour or attribute bit, all return an
// error that matches ErrGrid (a short read is io.ErrUnexpectedEOF), and no
// part of the grid is returned.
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
	if len(body) != 0 {
		return nil, fmt.Errorf("%w: %d bytes after the last row", ErrGrid, len(body))
	}
	return g, nil
}
