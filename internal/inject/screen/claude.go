package screen

import (
	"regexp"
	"strings"
	"unicode"
)

// claude reads the screens of claude. The layout below is the same for every
// tested version; what a version's footer may say is its grammar.
//
// Layout, from the recorded screens: the composer is a box between two
// full-width rules of '─' at the bottom. Its first row starts with the prompt
// glyph '❯' and a blank (a no-break space in the empty composer); further
// rows are indented by two blanks. The footer is the one row directly below
// the lower rule and the last row of the screen: the mode line, or, while a
// collapsed paste ("[Pasted text #1 +20 lines]") is in the composer, the hint
// "paste again to expand" and no mode. An open dialog has no
// composer box: it ends in a row that starts with "Esc to cancel".
type claude struct{ claudeGrammar }

// maxClaudeBox is the tallest composer box that is read.
const maxClaudeBox = 30

// claudeGrammar is what the recorded screens of one version show, as data for
// the one reader. A footer it does not hold is unknown, also when another
// version draws it.
type claudeGrammar struct {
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
	},
}

var (
	claudeShells       = regexp.MustCompile(`^[1-9][0-9]* shells?$`)
	claudeShellsStatus = regexp.MustCompile(` · [1-9][0-9]* shells? still running$`)
)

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

// claudeFooter is what a footer row says.
type claudeFooter struct {
	mode string
	// working is true with the working hint, shell with a shell count.
	working, shell bool
	// paste is true for the paste footer, which says nothing else.
	paste bool
}

// footer reads the footer row. ok is false for any footer that is not one of
// the version's recorded kinds.
func (v claudeGrammar) footer(rs []rune) (f claudeFooter, ok bool) {
	rs = trimRight(rs)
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
	foot, ok := c.footer(g.rows[g.last])
	if !ok {
		return unknown("footer is not one of the recorded footers")
	}

	r := Reading{
		Known:            true,
		Composer:         true,
		Mode:             foot.mode,
		Working:          foot.working,
		CursorInComposer: cursorIn(s, upper+1, lower-1),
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
	if foot.paste {
		if r.ComposerEmpty || !r.PastedMarker {
			return unknown("paste footer without a pasted-text marker in the composer")
		}
		r.StateHidden = true
		r.Notes = append(r.Notes, "paste footer: the working hint and the shell count are not shown, so Working and BackgroundTask are not observed; take the working state from the OSC 7501 report")
	}
	return r
}
