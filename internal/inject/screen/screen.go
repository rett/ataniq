package screen

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"ataniq/internal/inject/versions"
)

// The caps of the holder's emulator. A snapshot larger than these is not a
// screen the holder could have produced, so it is read as unknown.
const (
	MaxRows = 200
	MaxCols = 500

	minRows = 5
	minCols = 20

	// bottomRows is how many rows, counted up from the last row that holds
	// anything, are examined for dialog marks and status lines.
	bottomRows = 20

	// maxFaintSpans bounds the style spans that are looked at.
	maxFaintSpans = 4096
)

// Span marks a run of faint (dim) characters on one row of a Snapshot. Row is
// the zero-based row of Text; From and To are zero-based character (rune)
// offsets in that row of Text, From included and To excluded. They are not
// cell columns: Snapshot.CursorX is a cell column, and the two differ after
// any character that is wider than one cell, so the holder converts the
// columns of the emulator's cells to offsets in the row's text.
type Span struct {
	Row, From, To int
}

// Snapshot is a text snapshot of one agent screen, as the holder's emulator
// shows it.
type Snapshot struct {
	// Text is the plain screen, rows joined by "\n". Trailing blanks of a
	// row may be trimmed or not, and one final "\n" is accepted.
	Text string
	// Cols and Rows are the size of the screen.
	Cols, Rows int
	// CursorX and CursorY are the zero-based cursor column and row.
	CursorX, CursorY int
	CursorHidden     bool
	AltScreen        bool
	Title            string

	// Faint lists the runs of faint (dim, SGR 2) characters. Both agents
	// draw their hint text in the empty composer ("Ask Codex to do
	// anything", "Try ...", and the ghost of the last prompt) in faint
	// style, while typed text is drawn plain; the characters are the same,
	// so plain text alone cannot tell a hint from owner text. Without
	// Faint (nil) a composer that shows any text is read as holding text,
	// never as empty. The holder fills it from the cell attributes of the
	// emulator. The holder must fill it from the cell attributes of its
	// emulator on every snapshot: when it leaves it nil, no composer that
	// shows a hint reads as empty (every recorded codex idle screen shows
	// one), so nothing would ever be injected. The offsets of the spans are
	// offsets in the row's text, not cell columns (see Span).
	Faint []Span
}

// Reading is what a recogniser sees on one screen. Known is false for any
// screen the recogniser cannot place; then every other field except Notes is
// its zero value.
type Reading struct {
	// Known is true when the screen fits a layout the recogniser was
	// written from: a composer, or an open dialog.
	Known bool
	// Composer is true when the composer is at its place on the screen.
	Composer bool
	// ComposerEmpty is true when the composer holds nothing: no characters
	// but blanks with the cursor visible at the first input column of the
	// prompt row, or only the runtime's faint hint text. Blanks with the
	// cursor anywhere else are text the owner typed. It implies Composer,
	// CursorInComposer and not Dialog. Known limit: blanks the owner typed,
	// with the cursor then moved back to the first input column (Home), read
	// as empty too, because the screen shows the same as an empty composer.
	// For claude 2.1.351 the footer then hides the working state as well, and
	// StateHidden cannot say so: only the working line above the composer and the
	// runtime's own report tell that it works.
	ComposerEmpty bool
	// ComposerText is what the composer holds, rows joined by "\n", without
	// the prompt glyph and without a faint hint. Empty for an empty
	// composer. A consumer must test ComposerEmpty and never
	// ComposerText == "": the text is empty too when the composer holds only
	// blanks that the owner typed (or a box of blank rows), which is not an
	// empty composer.
	ComposerText string
	// CursorInComposer is true when the cursor is visible and on a row of
	// the composer.
	CursorInComposer bool
	// ComposerRows is how many rows the composer box has, blank rows included
	// (claude only; zero for codex and without a composer).
	ComposerRows int
	// CursorAtEnd is true when the cursor is visible, on the last row of the
	// composer box and right behind the last character of that row, or, when
	// that row is blank, at its first input column (claude only). False says
	// nothing about where the cursor is. It is false too, with the cursor
	// where typing left it, when
	//   - the text ends in blanks: the snapshot may drop them, so the last
	//     character is the last one that is not a blank;
	//   - the last row is filled to the right edge of the screen: no column is
	//     left behind it;
	//   - the row holds characters whose width in cells is not sure (see cells);
	//   - the composer shows only a hint: the cursor is before it.
	//
	// True does not rule out blanks behind the cursor: the screen does not show
	// them.
	CursorAtEnd bool
	// CursorPast is how many columns the cursor stands behind the place that
	// CursorAtEnd asks for, when it is visible, on the last row of the composer box,
	// and that row holds more than blanks (claude only). The cursor stands there
	// behind blanks that the screen does not show: typed or pasted ones, or those at
	// which a line was wrapped, which stay when Ctrl+U has taken the wrapped row away.
	// They cannot be told apart. It is 0 at that place, before it, and wherever else
	// CursorAtEnd is false: 0 alone says nothing.
	CursorPast int
	// TextEnd is the column right behind the last character of the composer box that
	// is not a blank, on whatever row it is (claude only). It is 0 when there is no
	// such character, and when the width of its row is not sure.
	TextEnd int
	// Dialog is true when the bottom rows carry a mark of an open dialog;
	// DialogMarks names the marks found. An open dialog replaces the
	// composer, so Composer is false then.
	Dialog      bool
	DialogMarks []string
	// BackgroundTask is true when the screen shows a running background
	// task (claude only). When StateHidden is true the shell count of the
	// footer is not shown, so false does not mean that no shell runs.
	BackgroundTask bool
	// Mode is the permission mode the footer shows, as a short name (claude
	// only; empty for codex).
	Mode string
	// PastedMarker is true when the composer holds the runtime's marker
	// for pasted text.
	PastedMarker bool
	// Notes says why a screen is unknown, or what was noticed.
	Notes []string
	// StateHidden is true when the reading shows that the screen leaves out
	// the working hint and the footer's shell count (claude only). That is so
	// under the footer "paste again to expand" (a collapsed paste is in the
	// composer), which replaces the whole footer line, and, for claude
	// 2.1.351, with a composer that holds anything: text, a second row, or
	// blanks with a visible cursor in the composer but not at its first input
	// column. That footer is the resting one to the letter, also while the
	// agent works, and it still shows the mode; the paste footer shows none.
	// Then the false values of Working and of the footer part of
	// BackgroundTask are not observations. A consumer must not take a false
	// Working for rest then, and needs the runtime's own report (OSC 7501). A
	// Note says so as well. A true Working stands: for claude 2.1.351 the working
	// line above the composer is read too. False does not promise that the state
	// is shown: see the known limit of ComposerEmpty.
	StateHidden bool

	// Working is true when the screen shows the runtime's working line:
	// claude's footer "esc to interrupt", for claude 2.1.351 also the line that
	// starts with a turning sign above the composer, and codex's "Working (...
	// esc to interrupt)" line. It is a mark, not a verdict on idleness. When
	// StateHidden is true, false does not mean that the agent is idle, and the
	// consumer needs the OSC 7501 report.
	Working bool
	// Placeholder is true when the composer shows only the runtime's faint
	// hint text, which ComposerEmpty counts as empty.
	Placeholder bool
}

// Recogniser reads the screen of one runtime at one version.
type Recogniser interface {
	// Read says what the snapshot shows. It never panics and keeps no state.
	Read(Snapshot) Reading
}

// For returns the recogniser for a runtime and version. Only the tested pairs
// of the table in package versions exist (claude 2.1.325 and 2.1.351, and codex
// 0.169, whose recorded build 0.169.0 the table lists as an alias). Any other
// pair, any empty value and any runtime without a recogniser here is not found.
func For(runtime, version string) (Recogniser, bool) {
	e, ok := versions.Lookup(runtime, version)
	if !ok {
		return nil, false
	}
	switch e.Runtime {
	case "claude":
		// Each version has its own grammar: one without is not found.
		v, ok := claudeGrammars[e.Version]
		if !ok {
			return nil, false
		}
		return claude{v}, true
	case "codex":
		return codex{}, true
	}
	return nil, false
}

// Holds reports whether the composer text contains header, with blanks and
// line breaks removed from both (the composer wraps long lines). An empty
// header, or a header of only blanks, is never held.
func (r Reading) Holds(header string) bool {
	want := squash(header)
	if want == "" || !r.Composer {
		return false
	}
	return strings.Contains(squash(r.ComposerText), want)
}

// HoldsOnly reports whether the composer holds text and nothing else, with
// blanks and line breaks removed from both: the composer wraps long lines, and
// the snapshot drops the blanks at the end of a row. A text of only blanks is
// never held.
func (r Reading) HoldsOnly(text string) bool {
	want := squash(text)
	return want != "" && r.Composer && squash(r.ComposerText) == want
}

// HoldsStartOf reports whether the composer holds a beginning of text and
// nothing else, with blanks and line breaks removed from both, as in HoldsOnly.
// The whole text counts as a beginning. Nothing does not: a composer that is
// empty, or holds only blanks or blank rows, holds no beginning, and a text of
// only blanks has none. It says what the composer holds and not who put it
// there: one character that a person typed can be the beginning of a text.
func (r Reading) HoldsStartOf(text string) bool {
	have := squash(r.ComposerText)
	return have != "" && r.Composer && strings.HasPrefix(squash(text), have)
}

// BlanksBehind returns the blanks and line breaks that text has right behind the
// beginning of it that the composer holds, up to its next other character or its end.
// ok is what HoldsStartOf says, and blanks is empty without it. What the composer has
// there is another matter: ComposerText leaves out the blanks at the end of a row.
func (r Reading) BlanksBehind(text string) (blanks string, ok bool) {
	if !r.HoldsStartOf(text) {
		return "", false
	}
	for range squash(r.ComposerText) {
		text = strings.TrimLeftFunc(text, unicode.IsSpace)
		_, n := utf8.DecodeRuneInString(text)
		text = text[n:]
	}
	return text[:len(text)-len(strings.TrimLeftFunc(text, unicode.IsSpace))], true
}

// markerAlone is one marker for pasted text, as claude and codex draw it.
var markerAlone = regexp.MustCompile(`^\[Pasted (text #[0-9]+( \+[0-9]+ lines?)?|Content [0-9]+ chars)\]$`)

// HoldsOnlyMarker reports whether the composer holds one marker for pasted
// text and nothing else but blanks.
func (r Reading) HoldsOnlyMarker() bool {
	return r.Composer && r.PastedMarker && markerAlone.MatchString(strings.TrimSpace(r.ComposerText))
}

// claudeMarker is one marker for pasted text as claude draws it, with its
// number of lines.
var claudeMarker = regexp.MustCompile(`^\[Pasted text #[0-9]+(?: \+([0-9]+) lines?)?\]$`)

// PastedLines returns the number of lines that claude's marker for pasted text
// shows, when the composer holds that one marker and nothing else but blanks
// (HoldsOnlyMarker). A marker without a number of lines gives 0. ok is false, and
// lines 0, for everything else: codex's marker, which counts characters, and a
// number too large for an int. The number is the one the marker shows: a paste of
// six lines was recorded as "+5 lines".
//
// The marker's own number (the 1 of "#1") is not returned, because it does not
// say which paste the marker stands for: after an interrupted send claude 2.1.351
// puts the same pasted text back under another number.
func (r Reading) PastedLines() (lines int, ok bool) {
	if !r.HoldsOnlyMarker() {
		return 0, false
	}
	m := claudeMarker.FindStringSubmatch(strings.TrimSpace(r.ComposerText))
	if m == nil {
		return 0, false
	}
	if m[1] == "" {
		return 0, true
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return n, true
}

// squash removes every blank and line break.
func squash(s string) string {
	return strings.Map(func(c rune) rune {
		if unicode.IsSpace(c) {
			return -1
		}
		return c
	}, s)
}

// unknown is the reading of a screen that cannot be placed.
func unknown(note string) Reading {
	return Reading{Notes: []string{note}}
}

// grid is a snapshot split into rows of characters.
type grid struct {
	rows [][]rune
	last int // index of the last row that holds a non-blank, -1 if none
	cols int
}

// parse validates a snapshot and splits it into rows. It returns a note and a
// nil grid when the snapshot is not a screen the holder could have produced.
func parse(s Snapshot) (*grid, string) {
	if s.Cols < minCols || s.Cols > MaxCols || s.Rows < minRows || s.Rows > MaxRows {
		return nil, "screen size outside 20x5 to 500x200"
	}
	if len(s.Text) > MaxRows*(4*MaxCols+1) {
		return nil, "text larger than the caps"
	}
	if !utf8.ValidString(s.Text) {
		return nil, "text is not valid UTF-8"
	}
	for _, c := range s.Text {
		if c != '\n' && (unicode.IsControl(c) || c == utf8.RuneError) {
			return nil, "text holds a control character"
		}
	}
	lines := strings.Split(s.Text, "\n")
	if len(lines) > 1 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > s.Rows {
		return nil, "more rows of text than the screen has"
	}
	g := &grid{rows: make([][]rune, len(lines)), last: -1, cols: s.Cols}
	for i, l := range lines {
		rs := []rune(l)
		if len(rs) > s.Cols {
			return nil, "a row is wider than the screen"
		}
		g.rows[i] = rs
		if !blank(rs) {
			g.last = i
		}
	}
	if g.last < 0 {
		return nil, "screen is empty"
	}
	return g, ""
}

func blank(rs []rune) bool {
	for _, c := range rs {
		if !unicode.IsSpace(c) {
			return false
		}
	}
	return true
}

// trimRight drops trailing blanks (the no-break space included).
func trimRight(rs []rune) []rune {
	n := len(rs)
	for n > 0 && unicode.IsSpace(rs[n-1]) {
		n--
	}
	return rs[:n]
}

// leadingSpaces counts the plain spaces at the start of a row.
func leadingSpaces(rs []rune) int {
	n := 0
	for n < len(rs) && rs[n] == ' ' {
		n++
	}
	return n
}

// windowStart is the first row of the bottom rows.
func (g *grid) windowStart() int {
	return max(0, g.last-bottomRows+1)
}

// isRule reports whether a row is one full-width rule line of '─'.
func (g *grid) isRule(i int) bool {
	rs := trimRight(g.rows[i])
	if len(rs) != g.cols {
		return false
	}
	for _, c := range rs {
		if c != '─' {
			return false
		}
	}
	return true
}

// hasPrefix reports whether the row starts with the given text.
func hasPrefix(rs []rune, p string) bool {
	return strings.HasPrefix(string(rs), p)
}

// choiceLine reports whether a row, with its leading blanks removed, is an
// option of a numbered list that starts with glyph: "<glyph> <digits>. ".
func choiceLine(rs []rune, glyph rune) bool {
	if len(rs) < 5 || rs[0] != glyph || rs[1] != ' ' {
		return false
	}
	i := 2
	for i < len(rs) && rs[i] >= '0' && rs[i] <= '9' {
		i++
	}
	return i > 2 && i+1 < len(rs) && rs[i] == '.' && rs[i+1] == ' '
}

// cursorIn reports whether the cursor is visible and on rows top to bottom.
func cursorIn(s Snapshot, top, bottom int) bool {
	return !s.CursorHidden && s.CursorY >= top && s.CursorY <= bottom &&
		s.CursorX >= 0 && s.CursorX < s.Cols
}

// cells returns how many cells a row's characters take, and whether that is
// sure. A terminal measures whole characters as they are drawn (the holder's
// emulator does) or adds up the code points. Only a row for which both ways give
// the same number is sure: a wide character and a letter with a combining mark
// are, an emoji joined from several or widened by a selector is not.
func cells(rs []rune) (n int, sure bool) {
	row := string(rs)
	n = ansi.StringWidth(row)
	return n, n == ansi.StringWidthWc(row)
}

// cursorAtEnd reports whether the cursor is visible and at the end of row, the
// last row of a claude composer: right behind its last character that is not a
// blank, or, when the row holds only blanks, at the first input column. textFrom
// is the offset behind the prompt glyph on the prompt row and 0 on any other.
func cursorAtEnd(s Snapshot, row int, rs []rune, textFrom int) bool {
	if !cursorIn(s, row, row) {
		return false
	}
	if blank(rs[min(textFrom, len(rs)):]) {
		return s.CursorX == 2
	}
	n, sure := cells(trimRight(rs))
	return sure && s.CursorX == n
}

// cursorPast returns how many columns the cursor stands behind the place where
// cursorAtEnd wants it, or 0 when it does not, or the row holds only blanks. The
// arguments are those of cursorAtEnd.
func cursorPast(s Snapshot, row int, rs []rune, textFrom int) int {
	if !cursorIn(s, row, row) || blank(rs[min(textFrom, len(rs)):]) {
		return 0
	}
	n, sure := cells(trimRight(rs))
	if !sure {
		return 0
	}
	return max(0, s.CursorX-n)
}

// textEnd returns the column behind the last character of the rows of a claude
// composer that is not a blank, and 0 when there is none or its row has no sure width.
func textEnd(rows [][]rune) int {
	for i := len(rows) - 1; i >= 0; i-- {
		glyph := 0
		if i == 0 {
			glyph = 1
		}
		if blank(rows[i][min(glyph, len(rows[i])):]) {
			continue
		}
		if n, sure := cells(trimRight(rows[i])); sure {
			return n
		}
		return 0
	}
	return 0
}

// emptyCursor reports whether the cursor is where it sits in an empty
// composer: visible, on the prompt row, at the first input column (after the
// prompt glyph and its blank). A composer that shows nothing but blanks is
// empty only then; with the cursor anywhere else the owner typed the blanks,
// and they are text. Every recorded empty composer has the cursor at column 2.
func emptyCursor(s Snapshot, row int) bool {
	return !s.CursorHidden && s.CursorY == row && s.CursorX == 2
}

// hintOnly reports whether the characters of row, from the offset textFrom,
// are all faint, there is at least one, and the cursor sits at the first of
// them. That is how both agents draw the hint in an empty composer.
func hintOnly(s Snapshot, row int, rs []rune, textFrom int) bool {
	if s.CursorHidden || s.CursorY != row || s.CursorX != textFrom {
		return false
	}
	spans := s.Faint
	if len(spans) > maxFaintSpans {
		spans = spans[:maxFaintSpans]
	}
	seen := false
	for i := textFrom; i < len(rs); i++ {
		if unicode.IsSpace(rs[i]) {
			continue
		}
		seen = true
		covered := false
		for _, sp := range spans {
			if sp.Row == row && sp.From <= i && i < sp.To {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return seen
}

// addMark appends a mark once.
func addMark(marks []string, m string) []string {
	for _, x := range marks {
		if x == m {
			return marks
		}
	}
	return append(marks, m)
}

// composerText joins the rows of a composer: the first row without its prompt,
// the others without their two blanks of indent, each without trailing blanks.
func composerText(rows [][]rune, promptLen int) string {
	var parts []string
	for i, rs := range rows {
		drop := 0
		if i == 0 {
			drop = min(promptLen, len(rs))
		} else {
			drop = min(leadingSpaces(rs), 2)
		}
		parts = append(parts, string(trimRight(rs[drop:])))
	}
	return strings.TrimRight(strings.Join(parts, "\n"), "\n")
}
