package deskgrid

import (
	"strconv"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

// Rect is a pane on the screen, in terminal cells counted from 1: the row and
// column of its top left cell, and its size.
type Rect struct {
	Row, Col, Rows, Cols int
}

// Valid reports whether the pane is at least one cell and its position is
// positive and small enough for the terminal's cursor-position sequence.
func (r Rect) Valid() bool {
	return r.Row >= 1 && r.Col >= 1 && r.Rows >= 1 && r.Cols >= 1 &&
		r.Row <= 9999 && r.Col <= 9999 && r.Rows <= 9999 && r.Cols <= 9999
}

// RuneWidth is the number of terminal cells the broker takes r to fill: 0, 1
// or 2. It is the broker's own measure; no width a renderer reports is used.
// A rune that is not printable is 0.
func RuneWidth(r rune) int {
	switch {
	case r >= 0x20 && r < 0x7f:
		return 1
	case !Printable(r):
		return 0
	}
	return min(ansi.StringWidth(string(r)), 2)
}

// TextWidth is the width of s in cells, after FilterText, by RuneWidth.
func TextWidth(s string) int {
	n := 0
	for _, r := range FilterText(s) {
		n += RuneWidth(r)
	}
	return n
}

// MoveTo appends the sequence that puts the cursor on a cell. The broker moves
// explicitly before every row it draws, so that what a row held cannot move the
// start of the next.
func MoveTo(dst []byte, row, col int) []byte {
	dst = append(dst, 0x1b, '[')
	dst = strconv.AppendInt(dst, int64(row), 10)
	dst = append(dst, ';')
	dst = strconv.AppendInt(dst, int64(col), 10)
	return append(dst, 'H')
}

var sgrReset = []byte("\x1b[0m")

// appendStyle appends the sequence that selects the colours and attributes of c
// from the plain state.
func appendStyle(dst []byte, c Cell) []byte {
	dst = append(dst, 0x1b, '[', '0')
	for _, a := range [...]struct {
		bit Attrs
		sgr string
	}{{Bold, ";1"}, {Faint, ";2"}, {Italic, ";3"}, {Underline, ";4"}, {Blink, ";5"}, {Reverse, ";7"}, {Strike, ";9"}} {
		if c.Attrs&a.bit != 0 {
			dst = append(dst, a.sgr...)
		}
	}
	dst = appendColor(dst, c.FG, 30, 90, "38")
	dst = appendColor(dst, c.BG, 40, 100, "48")
	return append(dst, 'm')
}

func appendColor(dst []byte, c Color, low, high int, ext string) []byte {
	if !c.valid() {
		return dst
	}
	switch c >> 24 {
	case 1:
		n := int(c & 0xff)
		dst = append(dst, ';')
		switch {
		case n < 8:
			return strconv.AppendInt(dst, int64(low+n), 10)
		case n < 16:
			return strconv.AppendInt(dst, int64(high+n-8), 10)
		}
		dst = append(dst, ext...)
		dst = append(dst, ";5;"...)
		return strconv.AppendInt(dst, int64(n), 10)
	case 2:
		dst = append(dst, ';')
		dst = append(dst, ext...)
		dst = append(dst, ";2;"...)
		dst = strconv.AppendInt(dst, int64(c>>16&0xff), 10)
		dst = append(dst, ';')
		dst = strconv.AppendInt(dst, int64(c>>8&0xff), 10)
		dst = append(dst, ';')
		return strconv.AppendInt(dst, int64(c&0xff), 10)
	}
	return dst
}

// Draw appends the bytes that paint g into pane. Every pane row is painted:
// it starts with an explicit cursor move to the row's first cell, holds the
// row's cells laid out by the broker's own widths and clipped to the pane's
// width (never to the terminal's), and ends with plain spaces to the pane's
// right edge; rows past the grid's are blank, and rows of the grid past the
// pane's are not drawn. A rune that is not printable is drawn as Replacement
// and a colour or attribute that is not valid as plain, so a grid that was
// not checked cannot widen what is written. A zero-width rune is left out, and
// a wide rune that does not fit in what is left of the row becomes a space.
//
// The output holds the cursor-move and graphic-rendition sequences built here
// from numbers, the runes that survived, and nothing else: no control
// character but ESC, as the first byte of those two sequences. The terminal
// autowrap should be off (the broker turns it off), so that nothing wraps.
// Draw returns dst unchanged for a pane that is not Valid.
func Draw(dst []byte, pane Rect, g *Grid) []byte {
	if !pane.Valid() {
		return dst
	}
	for y := range pane.Rows {
		dst = MoveTo(dst, pane.Row+y, pane.Col)
		dst = append(dst, sgrReset...)
		used := 0
		if g != nil && y < len(g.Rows) {
			var cur Cell
			styled := false
			for _, c := range g.Rows[y] {
				r := FilterRune(c.Rune)
				if c.Rune <= 0 {
					r = Replacement
				}
				w := RuneWidth(r)
				if w == 0 {
					continue
				}
				if used+w > pane.Cols {
					if used < pane.Cols { // a wide rune with one cell left
						r, w = ' ', 1
					} else {
						break
					}
				}
				c.Rune = r
				c.Attrs &= allAttrs
				if !c.FG.valid() {
					c.FG = Default
				}
				if !c.BG.valid() {
					c.BG = Default
				}
				if !styled || c.FG != cur.FG || c.BG != cur.BG || c.Attrs != cur.Attrs {
					dst = appendStyle(dst, c)
					cur, styled = c, true
				}
				dst = utf8.AppendRune(dst, r)
				used += w
			}
			if styled {
				dst = append(dst, sgrReset...)
			}
		}
		for ; used < pane.Cols; used++ {
			dst = append(dst, ' ')
		}
	}
	return dst
}

// Text appends the filtered, clipped text s on one row of the screen: an
// explicit move to (row, col), the text laid out by the broker's widths and
// clipped to cols cells, and plain spaces up to cols. It is how the broker
// draws a string that came from the daemon.
func Text(dst []byte, row, col, cols int, s string) []byte {
	r := Rect{Row: row, Col: col, Rows: 1, Cols: cols}
	if !r.Valid() {
		return dst
	}
	cells := make([]Cell, 0, len(s))
	for _, ru := range FilterText(s) {
		cells = append(cells, Cell{Rune: ru})
	}
	return Draw(dst, r, &Grid{Rows: [][]Cell{cells}})
}
