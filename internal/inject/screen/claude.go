package screen

import (
	"regexp"
	"strings"
	"unicode"
)

// claude reads the screens of claude. The layout below is the same for every
// tested version; what a version's footer may say and what its composer may
// hold is its grammar.
//
// Layout, from the recorded screens: the composer is a box between two
// full-width rules of '─' at the bottom. Its first row starts with the prompt
// glyph '❯' and a blank (a no-break space in the empty composer); further
// rows are indented by two blanks. The footer is the one row directly below
// the lower rule and the last row of the screen: the mode line, or, while a
// collapsed paste ("[Pasted text #1 +20 lines]") is in the composer, the hint
// "paste again to expand" and no mode. An open dialog has no
// composer box: it ends in a row that starts with "Esc to cancel". No dialog of
// 2.1.351 but its two start questions is recorded. They are not on the alternate
// screen and show none of the marks, so they are unknown. The marks are looked
// for on its screens too, because a mark only ever makes a screen look less idle.
//
// Rows above the box are not read, except for the marks, the shell status line
// and, for 2.1.351, the working line (workingLine, workingRow). A menu that opens there
// leaves the composer in place, with what was typed or pasted in it. The recorded
// menu of a typed "/" is a composer that holds "/": not empty, and no message, so
// nothing is pasted or submitted. A pasted message that ends in "@", "@no" or
// "/mod" opens a menu too, and is submitted: the recorded Enter then sent the
// text as it stood and chose nothing from the menu.
type claude struct{ claudeGrammar }

// maxClaudeBox is the tallest composer box that is read.
const maxClaudeBox = 30

// claudeGrammar is what the recorded screens of one version show, as data for
// the one reader. A footer it does not hold is unknown, also when another
// version draws it. A version is read by whole lines, or by modes and hints.
type claudeGrammar struct {
	// lines maps a whole footer row, with its two blanks of indent, to what it
	// says. Nothing in it varies: another count or order is another line.
	lines map[string]claudeFooter
	// modes maps the first part of the footer to a short mode name.
	modes map[string]string
	// hints are the other parts of the footer, each separated from the others
	// by " · ". A shell count may stand among them.
	hints map[string]bool
	// pasteFooter is the whole footer while a collapsed paste is in the
	// composer: the hint replaces the mode line, so the footer shows no mode.
	// It is accepted only together with the pasted-text marker in the
	// composer. Empty when no such screen of the version is recorded.
	pasteFooter string
	// filled is true when composers of the version that hold something are
	// recorded. Left out, only a composer of one row that holds nothing is
	// known: text, a hint or a second row is unknown.
	filled bool
	// filledShows is true when the footer below a composer that holds something
	// is taken to show the working hint and the shell count as it does below an
	// empty one. Left out, the footer of such a composer says nothing of either
	// and the reading has StateHidden, unless the footer shows one after all.
	filledShows bool
	// lineUnread is true when the working line above the composer is not looked
	// for, neither in the last block nor further up. Left out, it is, and a line of
	// an unknown form counts as working.
	lineUnread bool
	// narrowest is the fewest columns a screen may have; a narrower one is
	// unknown. A working footer cut at the right edge can be the resting one
	// to the letter. Left out, no width is known.
	narrowest int
}

// claudeFooter is what a footer row says.
type claudeFooter struct {
	mode string
	// working is true with the working hint, shell with a shell count.
	working, shell bool
	// blankOnly is true for a line that is known only below a composer that
	// holds nothing.
	blankOnly bool
	// paste is true for the paste footer, which says nothing else.
	paste bool
}

// claudeGrammars holds the grammar of every tested version, by the version as
// the table in package versions spells it.
var claudeGrammars = map[string]claudeGrammar{
	"2.1.325": {
		modes: map[string]string{
			"⏸ manual mode on":                     "manual",
			"⏵⏵ auto mode on (shift+tab to cycle)": "auto",
		},
		hints: map[string]bool{
			"? for shortcuts":  true,
			"esc to interrupt": true,
			"← for agents":     true,
			"↓ to manage":      true,
		},
		// row1/claude-s2 mark-017 and mark-018, row2/cfg4-B-claude-r2
		// dump-f-paste.
		pasteFooter: "paste again to expand",
		filled:      true,
		filledShows: true,
		lineUnread:  true,
		narrowest:   minCols,
	},
	// Each line is named by the recorded screens that show it.
	"2.1.351": {
		lines: map[string]claudeFooter{
			// accept-idle-after-turn, visible-rest-long-turn,
			// visible-rest-interrupted, offline-interrupted-cleared. Also every
			// composer that holds something, whether the client works or not:
			// offline-text, offline-working-text and the others.
			"  ⏵⏵ accept edits on (shift+tab to cycle)": {mode: "acceptEdits"},
			// offline-idle-empty. The agents hint leaves the footer as soon as the
			// composer holds something.
			"  ⏵⏵ accept edits on (shift+tab to cycle) · ← for agents": {mode: "acceptEdits", blankOnly: true},
			// accept-working, accept-plan-attempt, offline-working-retry,
			// offline-queued.
			"  ⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt": {mode: "acceptEdits", working: true},
			// accept-start, accept-continue-start, accept-refused-tool,
			// accept-question-attempt.
			"  ⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt · ← for agents": {mode: "acceptEdits", working: true},
			// accept-background-running.
			"  ⏵⏵ accept edits on · 1 shell · esc to interrupt · ↓ to manage": {mode: "acceptEdits", working: true, shell: true},
			// visible-shell-open.
			"  ⏵⏵ accept edits on · 1 shell · esc to interrupt · ← for agents · ↓ to manage": {mode: "acceptEdits", working: true, shell: true},
			// visible-agent-started, visible-refused-command. It says nothing of a
			// background task: it stays for a while after the agent has ended
			// (visible-agent-ended).
			"  ⏵⏵ accept edits on · /tasks to see subagents · esc to interrupt": {mode: "acceptEdits", working: true},
			// A resting line with a shell count or with /tasks is not recorded.
		},
		// offline-paste-collapsed, offline-paste-after-text,
		// offline-working-paste-collapsed.
		pasteFooter: "paste again to expand",
		// offline-text, offline-two-rows, offline-paste-three-lines and others.
		// filledShows is left out: offline-working-text, offline-working-blanks
		// and offline-working-paste have the resting footer.
		filled: true,
		// The width of every recorded screen.
		narrowest: 80,
	},
}

var (
	claudeShells       = regexp.MustCompile(`^[1-9][0-9]* shells?$`)
	claudeShellsStatus = regexp.MustCompile(` · [1-9][0-9]* shells? still running$`)
	// claudeFinished is the one recorded line that starts with a sign and stands
	// over a client at rest: "✻ Baked for 31s · done 11:17 AM", with minutes after a
	// longer turn: "✻ Cogitated for 10m 53s · done 2:32 PM" (visible-rest-long-turn,
	// accept-rest-minutes). The verb varies. A weekday before the clock is recorded
	// only further up, over an older turn (visible-working-old-finished), and hours
	// not at all: neither is taken for rest.
	claudeFinished = regexp.MustCompile(`^✻ \pL+ for (?:(?:[1-9]|[1-5][0-9])m )?[0-9]+s · done [0-9]{1,2}:[0-9]{2} [AP]M$`)
	// claudeFinishedOlder is the finished line as it may stand over an older turn:
	// the same, or with a weekday before the clock. Only workingRow asks it. Of the
	// weekdays only Thursday is recorded.
	claudeFinishedOlder = regexp.MustCompile(`^✻ \pL+ for (?:(?:[1-9]|[1-5][0-9])m )?[0-9]+s · done (?:(?:Mon|Tues|Wednes|Thurs|Fri|Satur|Sun)day )?[0-9]{1,2}:[0-9]{2} [AP]M$`)
)

// claudeSigns are the turning signs that start the working line. The ASCII '*' is
// one of them (visible-working-star, visible-shell-closed). Over a composer that
// holds text this line is the screen's only sign of work, so a sign that is missing
// here hides a turn whose report is late or lost.
const claudeSigns = "·✢✳✶✻✽*"

// workingLine reports whether the last block of rows above the composer, whose
// upper rule is row upper, is the line of a client that works: "✽ Marinating…
// (2s · ↓ 142 tokens)" or "✻ Connection refused — …", which wraps onto indented
// rows. Blank rows and a hint at the right edge may follow it. The transcript
// keeps older text, so nothing above that block is read, with one exception: an
// indented block that touches the rule is a menu, and the block above it is read.
//
// Only the finished line on a row of its own is taken for rest. Any other row
// that starts at the first column with a sign counts as working, so the answer
// can only make a screen less idle. False proves nothing: a high composer can
// push the line off the screen.
func (g *grid) workingLine(upper int) bool {
	gap := g.gap
	// block returns the first row of the block that ends at row i.
	block := func(i int) int {
		for i > 0 && leadingSpaces(g.rows[i]) > 0 && !gap(i-1) {
			i--
		}
		return i
	}
	i := upper - 1
	if i >= 0 && !gap(i) {
		if top := block(i); leadingSpaces(g.rows[top]) > 0 {
			i = top - 1
		}
	}
	for i >= 0 && gap(i) {
		i--
	}
	if i < 0 {
		return false
	}
	top := block(i)
	row := trimRight(g.rows[top])
	if !strings.ContainsRune(claudeSigns, row[0]) {
		return false
	}
	return top != i || !claudeFinished.MatchString(string(row))
}

// gap reports whether a row separates two blocks above the composer: it is blank or
// holds only a hint at the right edge.
func (g *grid) gap(i int) bool {
	return blank(g.rows[i]) || leadingSpaces(g.rows[i]) >= g.cols/2
}

// workingRow reports whether any of the bottom rows above the composer, whose upper
// rule is row upper, starts at the first column with a sign and is no finished line
// on a row of its own. It is for a composer that holds something: the footer then
// hides the state, and an Enter may follow. workingLine reads the last block only,
// so a row that the client prints below its line would hide a turn from it. The
// finished lines of older turns stay in the transcript, so here one with a weekday
// counts as finished too.
//
// It is asked beside workingLine and never in its place, so it can only make a
// screen less idle.
func (g *grid) workingRow(upper int) bool {
	for i := g.windowStart(); i < upper; i++ {
		row := trimRight(g.rows[i])
		if len(row) == 0 || !strings.ContainsRune(claudeSigns, row[0]) {
			continue
		}
		wraps := leadingSpaces(g.rows[i+1]) > 0 && !g.gap(i+1)
		if wraps || !claudeFinishedOlder.MatchString(string(row)) {
			return true
		}
	}
	return false
}

// claudeMarks finds the marks of an open dialog in the bottom rows. A mark
// counts only at the start of a row, after at most one blank: dialogs draw
// their lines like that, while the transcript starts its rows with a glyph or
// indents them by two blanks.
func claudeMarks(g *grid) []string {
	var marks []string
	for i := g.windowStart(); i <= g.last; i++ {
		rs := trimRight(g.rows[i])
		lead := leadingSpaces(rs)
		if lead > 1 {
			continue
		}
		body := rs[lead:]
		for _, seg := range strings.Split(string(body), " · ") {
			if strings.HasPrefix(seg, "Esc to cancel") {
				marks = addMark(marks, "Esc to cancel")
			}
		}
		if hasPrefix(body, "Do you want to") {
			marks = addMark(marks, "Do you want to")
		}
		if lead == 1 && choiceLine(body, '❯') {
			marks = addMark(marks, "❯ N.")
		}
	}
	return marks
}

// footer reads the footer row. ok is false for any footer that is not one of
// the version's recorded kinds.
func (v claudeGrammar) footer(rs []rune) (f claudeFooter, ok bool) {
	rs = trimRight(rs)
	if f, ok = v.lines[string(rs)]; ok {
		return f, true
	}
	if leadingSpaces(rs) != 2 {
		return claudeFooter{}, false
	}
	line := string(rs[2:])
	if v.pasteFooter != "" && line == v.pasteFooter {
		return claudeFooter{paste: true}, true
	}
	parts := strings.Split(line, " · ")
	if f.mode, ok = v.modes[parts[0]]; !ok {
		return claudeFooter{}, false
	}
	for _, p := range parts[1:] {
		switch {
		case v.hints[p]:
			if p == "esc to interrupt" {
				f.working = true
			}
		case claudeShells.MatchString(p):
			f.shell = true
		default:
			return claudeFooter{}, false
		}
	}
	return f, true
}

func (c claude) Read(s Snapshot) Reading {
	g, note := parse(s)
	if g == nil {
		return unknown(note)
	}
	if marks := claudeMarks(g); len(marks) > 0 {
		return Reading{Known: true, Dialog: true, DialogMarks: marks}
	}
	if !s.AltScreen {
		return unknown("not on the alternate screen")
	}
	if c.narrowest == 0 || s.Cols < c.narrowest {
		return unknown("screen is narrower than any recorded for this version")
	}
	lower := g.last - 1
	if lower < 1 || !g.isRule(lower) {
		return unknown("no composer box: no rule line directly above the last row")
	}
	upper := -1
	for i := lower - 1; i >= 0 && i >= lower-1-maxClaudeBox; i-- {
		if g.isRule(i) {
			upper = i
			break
		}
	}
	if upper < 0 {
		return unknown("no composer box: no upper rule line")
	}
	box := g.rows[upper+1 : lower]
	if len(box) == 0 {
		return unknown("composer box has no rows")
	}
	first := box[0]
	if len(first) == 0 || first[0] != '❯' || (len(first) > 1 && !unicode.IsSpace(first[1])) {
		return unknown("composer box has no prompt row")
	}
	if !c.filled && (len(box) > 1 || composerText(box, 2) != "") {
		return unknown("composer is not one blank row: no such screen of this version is recorded")
	}
	foot, ok := c.footer(g.rows[g.last])
	if !ok {
		return unknown("footer is not one of the recorded footers")
	}

	// The prompt glyph is no text, and only the first row has it.
	glyph := 0
	if len(box) == 1 {
		glyph = 1
	}
	r := Reading{
		Known:            true,
		Composer:         true,
		Mode:             foot.mode,
		Working:          foot.working,
		CursorInComposer: cursorIn(s, upper+1, lower-1),
		ComposerRows:     len(box),
		CursorAtEnd:      cursorAtEnd(s, lower-1, box[len(box)-1], glyph),
		CursorPast:       cursorPast(s, lower-1, box[len(box)-1], glyph),
		TextEnd:          textEnd(box),
		BackgroundTask:   foot.shell,
	}
	for i := g.windowStart(); i <= g.last; i++ {
		if claudeShellsStatus.MatchString(string(trimRight(g.rows[i]))) {
			r.BackgroundTask = true
		}
	}
	text := composerText(box, 2)
	switch {
	case len(box) == 1 && text == "" && emptyCursor(s, upper+1):
		r.ComposerEmpty = true
	case len(box) == 1 && hintOnly(s, upper+1, first, 2):
		r.ComposerEmpty = true
		r.Placeholder = true
	default:
		r.ComposerText = text
	}
	r.PastedMarker = strings.Contains(r.ComposerText, "[Pasted text #")
	// Blanks are held only where a visible cursor shows that they were typed: a
	// blank row with the cursor hidden or elsewhere cannot tell.
	holds := !r.ComposerEmpty && (text != "" || len(box) > 1 || r.CursorInComposer)
	if !foot.working && !c.lineUnread && (g.workingLine(upper) || holds && g.workingRow(upper)) {
		r.Working = true
		r.Notes = append(r.Notes, "working by the line above the composer; the footer does not show it")
	}
	if foot.paste {
		if r.ComposerEmpty || !r.PastedMarker {
			return unknown("paste footer without a pasted-text marker in the composer")
		}
		r.StateHidden = true
		if r.Working {
			return r
		}
		r.Notes = append(r.Notes, "paste footer: the working hint and the shell count are not shown, so Working and BackgroundTask are not observed; take the working state from the OSC 7501 report")
		return r
	}
	if holds && foot.blankOnly {
		return unknown("the agents hint in the footer below a composer that holds something")
	}
	if holds && !c.filledShows && !foot.working && !foot.shell {
		r.StateHidden = true
		if r.Working {
			return r
		}
		r.Notes = append(r.Notes, "filled composer: this version's footer then shows neither the working hint nor the shell count, so Working and BackgroundTask are not observed; take the working state from the OSC 7501 report")
	}
	return r
}
