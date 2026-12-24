package vt

import (
	"slices"

	uv "github.com/charmbracelet/ultraviolet"
)

// DefaultScrollbackSize is the default maximum number of lines in the scrollback buffer.
const DefaultScrollbackSize = 10000

// Scrollback represents a scrollback buffer that stores lines scrolled off the screen.
type Scrollback struct {
	lines    []uv.Line
	maxLines int
	// row is the last row that was made from a mark (pushMarked), rowCell the
	// cell of that mark and rowWidth the width: the rows that follow with the
	// same mark and width share it.
	row      uv.Line
	rowCell  *uv.Cell
	rowWidth int
}

// NewScrollback creates a new scrollback buffer with the given maximum number of lines.
func NewScrollback(maxLines int) *Scrollback {
	if maxLines <= 0 {
		maxLines = DefaultScrollbackSize
	}
	return &Scrollback{
		lines:    make([]uv.Line, 0, min(maxLines, 1000)), // Pre-allocate reasonable capacity
		maxLines: maxLines,
	}
}

// Push adds a line to the scrollback buffer.
// If the buffer is full, the oldest line is removed.
func (s *Scrollback) Push(line uv.Line) {
	if s == nil || s.maxLines <= 0 {
		return
	}

	// Find last non-empty cell to trim trailing empty cells.
	// This helps with wrapping and window resizing.
	lastNonEmpty := -1
	for i := len(line) - 1; i >= 0; i-- {
		c := &line[i]
		if !c.IsZero() && !c.Equal(&uv.EmptyCell) {
			lastNonEmpty = i
			break
		}
	}

	// Clone the line content up to and including the last non-empty cell
	cloned := slices.Clone(line[:lastNonEmpty+1])
	s.add(cloned, 1)
}

// pushMarked adds the row that Push would make of a line of width cells that
// are all *c, which is what the mark of a line says (see blank.go), without
// the line: a plain blank line is a row with no cells, and any other the cell
// once for each column. A row is made once and shared by the rows that follow
// it with the same cell, compared by pointer, and width. It adds the row n
// times, and none for n of zero or less. No count costs more than the size of
// the buffer.
func (s *Scrollback) pushMarked(c *uv.Cell, width, n int) {
	if s == nil || s.maxLines <= 0 || n <= 0 {
		return
	}
	if s.rowCell != c || s.rowWidth != width {
		row := uv.Line{}
		if !c.IsZero() && !c.Equal(&uv.EmptyCell) {
			row = make(uv.Line, width)
			for i := range row {
				row[i] = *c
			}
		}
		s.row, s.rowCell, s.rowWidth = row, c, width
	}
	s.add(s.row, n)
}

// add appends a row n times, n at least 1 and the size above zero. Nothing may
// change the row from here on. Of more rows than the buffer holds only as many
// as it holds are added. The oldest lines that have no room are dropped by
// starting the list later, so that the list moves only when its array is used
// up, and not for every line. When all of them are dropped the list starts
// again where it is.
func (s *Scrollback) add(line uv.Line, n int) {
	n = min(n, s.maxLines)
	if drop := len(s.lines) + n - s.maxLines; drop == len(s.lines) {
		s.lines = s.lines[:0]
	} else if drop > 0 {
		clear(s.lines[:drop]) // or the array would keep the lines
		s.lines = s.lines[drop:]
	}
	s.lines = slices.Grow(s.lines, n)
	for range n {
		s.lines = append(s.lines, line)
	}
}

// PushN adds n lines from the buffer starting at line y to the scrollback.
func (s *Scrollback) PushN(buf *uv.RenderBuffer, y, n int) {
	if s == nil || buf == nil || n <= 0 {
		return
	}

	for i := range min(n, buf.Height()-y) {
		if line := buf.Line(y + i); line != nil {
			s.Push(line)
		}
	}
}

// Len returns the number of lines in the scrollback buffer.
func (s *Scrollback) Len() int {
	if s == nil {
		return 0
	}
	return len(s.lines)
}

// MaxLines returns the maximum number of lines the scrollback buffer can hold.
func (s *Scrollback) MaxLines() int {
	if s == nil {
		return 0
	}
	return s.maxLines
}

// SetMaxLines sets the maximum number of lines in the scrollback buffer.
// If the current number of lines exceeds the new maximum, oldest lines are removed.
// Zero keeps no lines at all: the lines held are released and none is added.
// A negative number is ignored.
func (s *Scrollback) SetMaxLines(maxLines int) {
	if s == nil || maxLines < 0 {
		return
	}

	s.maxLines = maxLines
	if maxLines == 0 {
		s.lines = nil
		s.row, s.rowCell = nil, nil
	} else if len(s.lines) > maxLines {
		// Remove oldest lines
		s.lines = s.lines[len(s.lines)-maxLines:]
	}
}

// Line returns the line at the given index.
// Index 0 is the oldest line, Len()-1 is the most recent.
// Returns nil if index is out of bounds.
//
// Lines may share their cells: a caller must not change a line or a cell of
// one.
func (s *Scrollback) Line(index int) uv.Line {
	if s == nil || index < 0 || index >= len(s.lines) {
		return nil
	}
	return s.lines[index]
}

// Lines returns all lines in the scrollback buffer.
// Index 0 is the oldest line.
//
// Lines may share their cells: a caller must not change a line or a cell of
// one. The list is valid only until the next write to the emulator.
func (s *Scrollback) Lines() []uv.Line {
	if s == nil {
		return nil
	}
	return s.lines
}

// Clear removes all lines from the scrollback buffer.
func (s *Scrollback) Clear() {
	if s == nil {
		return
	}
	s.lines = s.lines[:0]
	s.row, s.rowCell = nil, nil
}

// CellAt returns the cell at the given position in the scrollback buffer.
// x is the column, y is the line index (0 = oldest).
// Returns nil if position is out of bounds.
//
// Lines may share their cells: a caller must not change a line or a cell of
// one.
func (s *Scrollback) CellAt(x, y int) *uv.Cell {
	line := s.Line(y)
	if line == nil || x < 0 || x >= len(line) {
		return nil
	}
	return &line[x]
}
