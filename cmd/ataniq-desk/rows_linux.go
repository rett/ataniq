package main

import (
	"fmt"
	"slices"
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

// keyGroup is the group of the footer that a key stands in.
type keyGroup uint8

const (
	keysLook   keyGroup = iota // what the desk shows
	keysLead                   // what acts on the selected lead
	keysWindow                 // the control window
	keysDesk                   // the desk itself
	keyGroups
)

type keyHint struct {
	group keyGroup
	text  string
}

const (
	quitHint = "q quit"
	// footerSpace is between a note on a key and the keys. A gap between two
	// groups is as wide.
	footerSpace = "   "
	groupSpace  = " │ "
	keySpace    = "  "
)

// keptKeys are the keys of the footer in the order in which a narrow one keeps
// them: it drops the last first. The keys that only take power away (q, c, L, x
// and b) stay longer than those that ask for something or act on the work of a
// lead. p is the first to go, since it takes no room from a key that acts.
const keptKeys = "rnjqvcLxbwsmip"

// rank is the place in keptKeys of the hint's key, which is its first character.
func (h keyHint) rank() int { return strings.IndexByte(keptKeys, h.text[0]) }

// keyHints are the footer's keys that v offers, in the order in which each group
// shows them.
func (s *deskScreen) keyHints(v deskView) []keyHint {
	var hints []keyHint
	add := func(group keyGroup, text string) { hints = append(hints, keyHint{group, text}) }
	if s.waiting == "" && s.pending.count > 0 {
		if s.pending.current().Op == "" {
			add(keysLook, "n pending")
		} else {
			add(keysLook, "r receipt")
			if s.pending.canCycle() {
				add(keysLook, fmt.Sprintf("n next %d/%d", s.pending.cursor+1, s.pending.count))
			}
		}
	}
	if v.Select {
		add(keysLook, "j/k select")
	}
	add(keysDesk, quitHint)
	for _, b := range bindings {
		if v.Ops.has(b.op) {
			add(b.group, string(b.key)+" "+b.label)
		}
	}
	if v.Play {
		add(keysLook, playHint)
	}
	return hints
}

// footerKeys lays out the hints on cols columns, by group. Where they do not fit
// together it drops them one by one, in the reverse order of keptKeys. A hint is
// whole or not there.
func footerKeys(hints []keyHint, cols int) string {
	for ; len(hints) > 0; hints = withoutLast(hints) {
		var groups []string
		for group := range keyGroups {
			var keys []string
			for _, h := range hints {
				if h.group == group {
					keys = append(keys, h.text)
				}
			}
			if keys != nil {
				groups = append(groups, strings.Join(keys, keySpace))
			}
		}
		if text := strings.Join(groups, groupSpace); deskgrid.TextWidth(text) <= cols {
			return text
		}
	}
	return ""
}

// withoutLast is hints without the one that a narrow footer drops first.
func withoutLast(hints []keyHint) []keyHint {
	last := 0
	for i, h := range hints {
		if h.rank() >= hints[last].rank() {
			last = i
		}
	}
	return slices.Delete(slices.Clone(hints), last, last+1)
}
