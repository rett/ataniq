package main

import (
	"strconv"
	"time"

	"ataniq/internal/terminalconsole/deskgrid"
)

// The frame of a recording. It shares no row with the ordinary screen, so that
// a recorded screen is not taken for a live one: the first row and the row above
// the help say RECORDING and "not live" at every size, whatever is between them.

// Every fixed text of the frame. A text that starts or ends in a space goes with
// a number or an intent there, except playBar: its space is the margin of the
// bar. The desk guide explains each of them.
const (
	playBar            = " RECORDING   not live" // the start of both bars; it fits the narrowest screen
	playBarNoKey       = "no key here reaches a lead"
	playBarPaused      = "paused"
	playBarSpeed       = "x"
	playRowEntry       = "entry "
	playRowLaunch      = "launch "
	playRowHiddenOne   = "1 row hidden above"
	playRowHidden      = " rows hidden above"
	playRowOtherLeads  = " of other leads"
	playRowUnreadable  = " unreadable"
	playRowOtherFormat = " other format"

	// The launch bar. The two after the first are for a screen without room
	// for the whole epoch.
	playLaunchEpoch  = "Recording of launch epoch "
	playLaunchShort  = "Launch epoch "
	playLaunchNoRoom = "Enlarge for launch"
	playLaunchIntent = "intent "

	playHelpClose  = "p close"
	playHelpPause  = "space pause"
	playHelpMinute = "[ ] minute"
	playHelpEntry  = "{ } entry"
	playHelpLaunch = "( ) launch"
	playHelpSpeed  = "+ - speed"
	playHelpQuit   = "q quit"
)

// playSpaces is between two parts of a row.
const playSpaces = "   "

// playPane is the pane of a recording on a terminal of that size: the whole
// screen but three rows above it and three below. The renderer of a recording
// starts at this size.
func playPane(rows, cols int) deskgrid.Rect {
	rows, cols = min(rows, deskgrid.MaxRows), min(cols, deskgrid.MaxCols)
	return deskgrid.Rect{Row: 4, Col: 1, Rows: rows - 6, Cols: cols}
}

// playRow joins the first of parts, as many as fit in cols. A part is there
// whole or not at all, except the first, which is always there and which the
// drawing cuts at the right if it is too wide alone.
func playRow(cols int, parts ...string) string {
	row := parts[0]
	for _, part := range parts[1:] {
		longer := row + playSpaces + part
		if deskgrid.TextWidth(longer) > cols {
			break
		}
		row = longer
	}
	return row
}

// paintPlayback is paint for a screen with a recording, on a terminal that is
// not too small. It draws nothing of the ordinary screen. Outside the pane there
// are only fixed texts, numbers and times that the desk formatted, and the role
// of the directory's row.
func (s *deskScreen) paintPlayback(rows, cols int, now time.Time) []byte {
	rows, cols = min(rows, deskgrid.MaxRows), min(cols, deskgrid.MaxCols)
	d := s.play.display(now)
	pane := playPane(rows, cols)
	grid, hidden := bottomRows(d.grid, pane.Rows)
	// The pane first, so that nothing in it can cover a row of the broker.
	out := deskgrid.Draw(nil, pane, grid)

	top := []string{playBar}
	if !d.at.IsZero() {
		top = append(top, d.at.UTC().Format(recordedLayout))
	}
	if d.paused {
		top = append(top, playBarPaused)
	} else {
		top = append(top, playBarSpeed+strconv.Itoa(d.speed))
	}
	line := ""
	if d.line != "" {
		line = playRow(cols, d.line, d.lineAt.UTC().Format(recordedLayout))
	}
	out = bar(out, 1, cols, playRow(cols, top...))
	out = deskgrid.Text(out, 2, 1, cols, playRow(cols, d.facts(hidden)...))
	out = bar(out, 3, cols, line)
	out = bar(out, rows-2, cols, d.launchText(cols))
	out = bar(out, rows-1, cols, playRow(cols, playBar, playBarNoKey))
	return bar(out, rows, cols, s.playHelp(cols))
}

// facts are the parts of the second row. hidden is how many rows of the recorded
// screen are above the pane.
func (d playDisplay) facts(hidden int) []string {
	parts := []string{d.state}
	if d.entry != 0 {
		parts = append(parts, playRowEntry+strconv.Itoa(d.entry)+"/"+strconv.Itoa(d.entries))
	}
	if d.launch != 0 {
		parts = append(parts, playRowLaunch+strconv.Itoa(d.launch)+"/"+strconv.Itoa(d.launches))
	}
	if hidden == 1 {
		parts = append(parts, playRowHiddenOne)
	} else if hidden > 1 {
		parts = append(parts, strconv.Itoa(hidden)+playRowHidden)
	}
	if d.otherLeads != 0 {
		parts = append(parts, strconv.Itoa(d.otherLeads)+playRowOtherLeads)
	}
	if d.unreadable != 0 {
		parts = append(parts, strconv.Itoa(d.unreadable)+playRowUnreadable)
	}
	if d.otherFormat != 0 {
		parts = append(parts, strconv.Itoa(d.otherFormat)+playRowOtherFormat)
	}
	return append(parts, d.role)
}

// launchText names the launch of the segment shown, and is empty when none is.
// Like launchRows it never shows a part of an epoch or of an intent.
func (d playDisplay) launchText(cols int) string {
	if d.epoch == 0 {
		return ""
	}
	epoch := strconv.FormatUint(d.epoch, 10)
	switch {
	case len(playLaunchEpoch+epoch) <= cols:
		return playRow(cols, playLaunchEpoch+epoch, playLaunchIntent+d.intent)
	case len(playLaunchShort+epoch) <= cols:
		return playLaunchShort + epoch
	}
	return playLaunchNoRoom
}

// playHelp is the last row: the note on a key, if one is due, and the keys. The
// two ways out, p and q, are always there, unless the note leaves no room for
// both.
func (s *deskScreen) playHelp(cols int) string {
	note, quit := "", playSpaces+playHelpQuit
	if s.missed != noKeyNote {
		note = s.missed.words() + playSpaces
	}
	room := cols - len(note) - len(quit)
	if room < len(playHelpClose) {
		return s.missed.words() // the narrowest screen has room for both keys
	}
	return note + playRow(room, playHelpClose, playHelpPause, playHelpMinute, playHelpEntry, playHelpLaunch, playHelpSpeed) + quit
}
