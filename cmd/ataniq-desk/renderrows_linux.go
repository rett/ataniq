package main

import (
	"ataniq/internal/terminalconsole/deskgrid"
)

// keptRows is the rows that scrolled off a renderer's main screen, and the rule
// that says which part of them and of the screen under them is shown. It knows
// no emulator. The zero value keeps nothing and shows the screen.
//
// The kept rows and the screen's rows count as one list, the oldest first. A
// page keeps one row in common with the page before it. The broker draws the
// screen from its last row with content, so a pane shows nothing lower than the
// screen's last rows, as many as fit it; the first page up starts from those.
// So no scroll jumps over a row.
type keptRows struct {
	// rows are the kept rows, at most deskgrid.MaxKept, each cut of the plain
	// blanks at its end. Rows may share their cells, and a grid shows them as they
	// are, so nothing may change a cell of a row or append to one.
	rows [][]deskgrid.Cell
	// above is how many rows the shown part ends above the bottom of the screen.
	// Zero is the screen itself, the live part.
	above int
	// pane is how many rows the pane shows, as the last scroll said. It counts
	// only while above is not zero.
	pane int
}

// trimRow cuts the plain blanks at the end of a row.
func trimRow(row []deskgrid.Cell) []deskgrid.Cell {
	for len(row) > 0 && row[len(row)-1] == (deskgrid.Cell{Rune: ' '}) {
		row = row[:len(row)-1]
	}
	return row
}

// add keeps one more row, the newest, for a screen of that many rows. The shown
// part stands still, until its rows are no longer kept.
func (k *keptRows) add(row []deskgrid.Cell, screen int) {
	if len(k.rows) == deskgrid.MaxKept {
		k.rows[0] = nil // or the array would hold it until it is copied
		k.rows = k.rows[1:]
	}
	k.rows = append(k.rows, trimRow(row))
	if k.above > 0 {
		k.above++
		k.settle(screen)
	}
}

// replace takes rows, at most deskgrid.MaxKept that trimRow has cut, for the
// kept ones.
func (k *keptRows) replace(rows [][]deskgrid.Cell, screen int) {
	k.rows = rows
	k.settle(screen)
}

// most is the largest above. It is at least one when a row is out of the pane's
// reach, or may be, so that the older rows can be reached also when all rows
// fit the pane.
func (k *keptRows) most(screen int) int {
	if len(k.rows) == 0 && screen <= k.pane {
		return 0
	}
	return max(1, len(k.rows)+screen-k.pane)
}

// settle brings a scrolled part back into the rows there are.
func (k *keptRows) settle(screen int) {
	if k.above > 0 {
		k.above = min(k.above, k.most(screen))
	}
}

// scroll moves the shown part of a pane of that many rows.
func (k *keptRows) scroll(dir deskgrid.Scroll, pane, screen int) {
	k.pane = pane
	page, bottom := max(1, pane-1), min(pane, screen)
	switch {
	case dir == deskgrid.ScrollOlder && k.above == 0:
		k.above = max(1, bottom-1)
	case dir == deskgrid.ScrollOlder:
		k.above += page
	case dir == deskgrid.ScrollNewer && k.above > bottom:
		k.above = max(k.above-page, bottom)
	default:
		k.above = 0
	}
	k.settle(screen)
}

// grid is the shown part, given the rows of the screen, with its place.
func (k *keptRows) grid(screen [][]deskgrid.Cell) *deskgrid.Grid {
	g := &deskgrid.Grid{Rows: screen, Above: k.above, Kept: len(k.rows)}
	if k.above == 0 {
		return g
	}
	end := len(k.rows) + len(screen) - k.above
	first := max(0, end-k.pane)
	g.Oldest = first == 0
	g.Rows = make([][]deskgrid.Cell, 0, end-first)
	for i := first; i < end; i++ {
		if i < len(k.rows) {
			g.Rows = append(g.Rows, k.rows[i])
		} else {
			g.Rows = append(g.Rows, screen[i-len(k.rows)])
		}
	}
	return g
}
