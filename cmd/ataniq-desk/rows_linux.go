package main

import (
	"strings"

	"ataniq/internal/terminalconsole/deskgrid"
)

// How the desk's own rows are told apart. No row of the desk has a colour, so a
// screen without colours loses nothing:
//
//   - the status, the first row, is bold;
//   - the selected lead, the second, is plain;
//   - the third is a rule, or the code to compare with the phone. That one is bold
//     and reversed over the whole width, and nothing else is;
//   - the first row below the lead's pane, the launch, is in a rule;
//   - a result is bold, and a hint in its place is plain;
//   - an open confirmation is reversed;
//   - the keys are plain.
//
// The rules stand on rows that the desk always had, so they cost the pane nothing.
// The frame of a recording has rows of its own (see playpaint_linux.go).
const ruleRune = '─'

// styled draws a row of text with the same attributes across the screen.
func styled(dst []byte, row, cols int, attrs deskgrid.Attrs, text string) []byte {
	var cells []deskgrid.Cell
	for _, r := range deskgrid.FilterText(text) {
		cells = append(cells, deskgrid.Cell{Rune: r, Attrs: attrs})
	}
	for len(cells) < cols {
		cells = append(cells, deskgrid.Cell{Rune: ' ', Attrs: attrs})
	}
	return deskgrid.Draw(dst, deskgrid.Rect{Row: row, Col: 1, Rows: 1, Cols: cols}, &deskgrid.Grid{Rows: [][]deskgrid.Cell{cells}})
}

// bar draws a reversed row of text across the screen.
func bar(dst []byte, row, cols int, text string) []byte {
	return styled(dst, row, cols, deskgrid.Reverse, text)
}

// ruleText is text in a rule of cols columns, or the rule alone without a text.
// The text is never cut for the rule: what does not fit of the rule is left out.
func ruleText(text string, cols int) string {
	const lead = "── "
	if text == "" {
		return strings.Repeat(string(ruleRune), cols)
	}
	width := deskgrid.TextWidth(text)
	if used := width + deskgrid.TextWidth(lead); used <= cols {
		text, width = lead+text, used
	}
	if width+2 <= cols {
		text += " " + strings.Repeat(string(ruleRune), cols-width-1)
	}
	return text
}

// shortInstance is the start of a long hexadecimal instance, and empty for any
// other name, which is never shortened.
func shortInstance(name string) string {
	if len(name) < 32 || strings.Trim(name, "0123456789abcdef") != "" {
		return ""
	}
	return name[:8] + "…"
}
