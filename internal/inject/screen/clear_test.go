package screen

import (
	"strings"
	"testing"
)

// restingFooter is a known footer of claude 2.1.325, the version mustFor gives.
const restingFooter = "  ⏸ manual mode on"

// cursorAt returns the snapshot with the cursor in column x of the row that is
// up rows above the last row of the composer box. The screen ends in the box,
// the lower rule and the footer.
func cursorAt(s Snapshot, x, up int) Snapshot {
	s.CursorX, s.CursorY = x, strings.Count(strings.TrimRight(s.Text, "\n"), "\n")-2-up
	return s
}

// withoutEnd returns the reading without ComposerRows, CursorAtEnd and
// CursorPastBlank, for the tests that compare a whole reading with one written down
// without them. TestCursorAtEnd and TestCursorPastBlank hold them.
func withoutEnd(r Reading) Reading {
	r.ComposerRows, r.CursorAtEnd, r.CursorPastBlank = 0, false, false
	return r
}

// recordedEnds holds ComposerRows and CursorAtEnd of every recorded claude
// composer, by version and name. The fixtures do not store them.
var recordedEnds = map[string]struct {
	rows int
	end  bool
}{
	"2.1.325/background-shell-a":         {1, true},
	"2.1.325/background-shell-b":         {1, true},
	"2.1.325/collapsed-paste-footer-a":   {1, true},
	"2.1.325/collapsed-paste-footer-b":   {1, true},
	"2.1.325/collapsed-paste-footer-c":   {1, true},
	"2.1.325/idle-after-approval":        {1, true},
	"2.1.325/idle-after-background-done": {1, true},
	"2.1.325/idle-after-three-turns":     {1, true},
	"2.1.325/idle-after-turn":            {1, true},
	"2.1.325/idle-before-paste":          {1, true},
	"2.1.325/pasted-header-accepted":     {1, true},
	"2.1.325/typed-long-prompt":          {2, true},
	"2.1.325/typed-one-row":              {1, true},
	"2.1.325/typed-slash-exit":           {1, true},
	"2.1.325/typed-two-rows":             {2, true},
	"2.1.325/working-spinner":            {1, true},
	// Only a hint: the cursor is on its first character.
	"2.1.325/idle-ghost-suggestion": {1, false},
	"2.1.325/idle-hint-manual":      {1, false},
	"2.1.325/start-hint-auto":       {1, false},

	"2.1.351/offline-clear-break":             {5, true},
	"2.1.351/offline-clear-break-2":           {4, true},
	"2.1.351/offline-clear-break-3":           {3, true},
	"2.1.351/offline-clear-break-4":           {2, true},
	"2.1.351/offline-clear-long-word":         {2, true},
	"2.1.351/offline-clear-long-word-1":       {1, true},
	"2.1.351/offline-clear-mixed":             {3, true},
	"2.1.351/offline-clear-mixed-1":           {3, true},
	"2.1.351/offline-clear-only-long-word":    {3, true},
	"2.1.351/offline-clear-only-long-word-1":  {2, true},
	"2.1.351/offline-clear-only-long-word-2":  {1, true},
	"2.1.351/offline-clear-three-blanks":      {4, true},
	"2.1.351/offline-clear-three-blanks-1":    {4, true},
	"2.1.351/offline-clear-two-blanks":        {4, true},
	"2.1.351/offline-clear-long":              {5, true},
	"2.1.351/offline-clear-long-2":            {4, true},
	"2.1.351/offline-clear-long-4":            {2, true},
	"2.1.351/offline-clear-rows-1":            {3, true},
	"2.1.351/offline-clear-rows-2":            {2, true},
	"2.1.351/offline-clear-rows-3":            {2, true},
	"2.1.351/offline-clear-rows-4":            {1, true},
	"2.1.351/offline-clear-rows-5":            {1, true},
	"2.1.351/offline-idle-empty":              {1, true},
	"2.1.351/offline-interrupted":             {1, true},
	"2.1.351/offline-interrupted-cleared":     {1, true},
	"2.1.351/offline-marker-back":             {1, true},
	"2.1.351/offline-paste-after-text":        {1, true},
	"2.1.351/offline-paste-at-menu":           {2, true},
	"2.1.351/offline-paste-collapsed":         {1, true},
	"2.1.351/offline-paste-command-menu":      {2, true},
	"2.1.351/offline-paste-one-line":          {1, true},
	"2.1.351/offline-paste-three-lines":       {3, true},
	"2.1.351/offline-slash-menu":              {1, true},
	"2.1.351/offline-text":                    {1, true},
	"2.1.351/offline-two-rows":                {2, true},
	"2.1.351/offline-working-blanks-back":     {1, true},
	"2.1.351/offline-working-paste":           {3, true},
	"2.1.351/offline-working-paste-collapsed": {1, true},
	"2.1.351/offline-working-retry":           {1, true},
	"2.1.351/offline-working-text":            {1, true},
	// A row that wrapped below it is gone, and the cursor is one column further.
	"2.1.351/offline-clear-long-1": {4, false},
	"2.1.351/offline-clear-long-3": {2, false},
	// The cursor is behind one blank of the text or more.
	"2.1.351/offline-clear-break-1":             {4, false},
	"2.1.351/offline-clear-end-blank":           {1, false},
	"2.1.351/offline-clear-end-blank-wrapped":   {3, false},
	"2.1.351/offline-clear-end-blank-wrapped-1": {2, false},
	"2.1.351/offline-clear-end-blank-wrapped-2": {1, false},
	"2.1.351/offline-clear-mixed-2":             {1, false},
	"2.1.351/offline-clear-three-blanks-2":      {2, false},
	"2.1.351/offline-clear-three-blanks-3":      {1, false},
	"2.1.351/offline-clear-two-blanks-1":        {3, false},
	"2.1.351/offline-clear-two-blanks-2":        {2, false},
	"2.1.351/offline-clear-two-blanks-3":        {1, false},
	// Typed blanks, with the cursor after them.
	"2.1.351/offline-blanks":         {1, false},
	"2.1.351/offline-working-blanks": {1, false},
	// The cursor is at the start of a last row that holds text.
	"2.1.351/offline-two-rows-cut": {2, false},
	// Only a hint.
	"2.1.351/offline-queued":      {1, false},
	"2.1.351/offline-send-failed": {1, false},
	// The terminal's cursor is hidden.
	"2.1.351/accept-background-running": {1, false},
	"2.1.351/accept-continue-start":     {1, false},
	"2.1.351/accept-idle-after-turn":    {1, false},
	"2.1.351/accept-plan-attempt":       {1, false},
	"2.1.351/accept-question-attempt":   {1, false},
	"2.1.351/accept-refused-tool":       {1, false},
	"2.1.351/accept-start":              {1, false},
	"2.1.351/accept-working":            {1, false},
}

func TestCursorAtEnd(t *testing.T) {
	rec := mustFor(t, "claude")
	edge := strings.Repeat("x", 118) // fills a row of 120 cells behind the prompt
	for _, c := range []struct {
		name string
		box  []string
		x    int
		up   int // rows above the last row of the box
		want bool
	}{
		{"behind the text", []string{"❯ hello"}, 7, 0, true},
		{"one column before", []string{"❯ hello"}, 6, 0, false},
		{"one column after", []string{"❯ hello"}, 8, 0, false},
		{"before the first input column", []string{"❯ hello"}, 0, 0, false},
		{"on the rule above", []string{"❯ hello"}, 7, 1, false},
		{"on the rule below", []string{"❯ hello"}, 7, -1, false},
		{"text with drawn blanks behind it", []string{"❯ hello   "}, 7, 0, true},
		{"after typed blanks", []string{"❯ hello   "}, 10, 0, false},
		{"a marker", []string{"❯ [Pasted text #1 +5 lines]"}, 27, 0, true},

		{"an empty composer", []string{"❯ "}, 2, 0, true},
		{"a bare prompt glyph", []string{"❯"}, 2, 0, true},
		{"an empty composer, one column off", []string{"❯ "}, 3, 0, false},
		{"an empty composer, the other way", []string{"❯ "}, 1, 0, false},
		{"after typed blanks alone", []string{"❯     "}, 6, 0, false},

		{"a wrapped row", []string{"❯ first row", "  second"}, 8, 0, true},
		{"the end of the row above", []string{"❯ first row", "  second"}, 11, 1, false},
		{"the last row's column, a row above", []string{"❯ first row", "  second"}, 8, 1, false},
		{"an empty last row after a cut", []string{"❯ first row", "  "}, 2, 0, true},
		{"an empty last row with its blanks dropped", []string{"❯ first row", ""}, 2, 0, true},
		{"an empty last row, one column off", []string{"❯ first row", "  "}, 3, 0, false},
		{"an empty last row, the first column", []string{"❯ first row", ""}, 0, 0, false},
		{"above an empty last row", []string{"❯ first row", "  "}, 11, 1, false},
		{"a blank row between", []string{"❯ first row", "", "  third"}, 7, 0, true},
		{"only blank rows", []string{"❯ ", "", "  "}, 2, 0, true},

		{"wide characters", []string{"❯ 日本"}, 6, 0, true},
		{"wide characters, counted as one cell each", []string{"❯ 日本"}, 4, 0, false},
		{"wide characters on another row", []string{"❯ 日本", "  ok"}, 4, 0, true},
		{"a wide character at the end of a wrapped row", []string{"❯ first row", "  a日"}, 5, 0, true},
		{"a combining character", []string{"❯ cafe\u0301"}, 6, 0, true},
		{"a combining character, counted as a cell", []string{"❯ cafe\u0301"}, 7, 0, false},
		// The two ways of measuring disagree, so neither answer is taken.
		{"a joined emoji as one", []string{"❯ \U0001F468\u200D\U0001F469"}, 4, 0, false},
		{"a joined emoji as its parts", []string{"❯ \U0001F468\u200D\U0001F469"}, 6, 0, false},
		{"a character with a selector, narrow", []string{"❯ \u2764\uFE0F"}, 3, 0, false},
		{"a character with a selector, wide", []string{"❯ \u2764\uFE0F"}, 4, 0, false},

		{"one cell free at the edge", []string{"❯ " + edge[1:]}, 119, 0, true},
		{"a row filled to the edge", []string{"❯ " + edge}, 119, 0, false},
		{"a row filled to the edge, behind the screen", []string{"❯ " + edge}, 120, 0, false},
	} {
		s := cursorAt(claudeScreen(c.box, restingFooter), c.x, c.up)
		got := rec.Read(s)
		if !got.Known || got.ComposerRows != len(c.box) || got.CursorAtEnd != c.want {
			t.Errorf("%s: CursorAtEnd %v, want %v, with %d rows: %+v", c.name, got.CursorAtEnd, c.want, len(c.box), got)
		}
		s.CursorHidden = true
		if got := rec.Read(s); got.CursorAtEnd || got.ComposerRows != len(c.box) {
			t.Errorf("%s, the cursor hidden: %+v", c.name, got)
		}
	}

	// Every other screen has neither.
	codexText := codexScreen([]string{"› hello"}, "  status")
	codexText.CursorX = 7
	for name, got := range map[string]Reading{
		"unknown screen": rec.Read(cursorAt(claudeScreen([]string{"❯ hello"}, "  no footer"), 7, 0)),
		"dialog":         rec.Read(cursorAt(claudeScreen([]string{"❯ hello"}, " Esc to cancel"), 7, 0)),
		"codex, text":    mustFor(t, "codex").Read(codexText),
		"codex, empty":   mustFor(t, "codex").Read(codexScreen([]string{"› "}, "  status")),
	} {
		if got.ComposerRows != 0 || got.CursorAtEnd {
			t.Errorf("%s: %+v", name, got)
		}
		if codex := strings.HasPrefix(name, "codex"); got.Composer != codex {
			t.Errorf("%s: the built screen is not what its name says: %+v", name, got)
		}
	}

	seen := map[string]bool{}
	for _, l := range loadAll(t) {
		name := l.version + "/" + l.name
		rec := recogniserFor(t, l)
		got := rec.Read(l.snap())
		if l.runtime != "claude" || !got.Composer {
			if got.ComposerRows != 0 || got.CursorAtEnd {
				t.Errorf("%s: no claude composer, and %+v", name, got)
			}
			continue
		}
		want, ok := recordedEnds[name]
		if !ok {
			t.Errorf("%s: a claude composer without a row in recordedEnds", name)
		}
		seen[name] = true
		if got.ComposerRows != want.rows || got.CursorAtEnd != want.end {
			t.Errorf("%s: %d rows, CursorAtEnd %v, want %d and %v", name, got.ComposerRows, got.CursorAtEnd, want.rows, want.end)
		}
		// Of all the places on the box and the rows around it, at most one is
		// the end, and it is on the last row of the box.
		ends := 0
		for up := -2; up <= got.ComposerRows; up++ {
			for x := -1; x <= l.fix.Cols; x++ {
				s := cursorAt(l.snap(), x, up)
				s.CursorHidden = false
				if r := rec.Read(s); r.CursorAtEnd {
					ends++
					if up != 0 || !r.CursorInComposer {
						t.Errorf("%s: the end is %d rows above the last row: %+v", name, up, r)
					}
				}
			}
		}
		if ends > 1 {
			t.Errorf("%s: %d places are the end", name, ends)
		}
	}
	for name := range recordedEnds {
		if !seen[name] {
			t.Errorf("recordedEnds has a row for %s, which is no recorded claude composer", name)
		}
	}
}

// recordedPastBlank names the recorded claude composers with CursorPastBlank: the
// last row of a wrapped line is gone, and the blank of the wrap is still there, or
// the text ends in a blank.
var recordedPastBlank = map[string]bool{
	"2.1.351/offline-clear-long-1":              true,
	"2.1.351/offline-clear-long-3":              true,
	"2.1.351/offline-clear-end-blank":           true,
	"2.1.351/offline-clear-end-blank-wrapped":   true,
	"2.1.351/offline-clear-end-blank-wrapped-1": true,
	"2.1.351/offline-clear-end-blank-wrapped-2": true,
}

func TestCursorPastBlank(t *testing.T) {
	rec := mustFor(t, "claude")
	edge := strings.Repeat("x", 118) // fills a row of 120 cells behind the prompt
	for _, c := range []struct {
		name string
		box  []string
		x    int
		up   int // rows above the last row of the box
		want bool
	}{
		{"behind the text", []string{"❯ hello"}, 7, 0, false},
		{"one column behind that", []string{"❯ hello"}, 8, 0, true},
		{"two columns", []string{"❯ hello"}, 9, 0, false},
		{"in the text", []string{"❯ hello"}, 6, 0, false},
		{"the blank drawn", []string{"❯ hello "}, 8, 0, true},
		{"more blanks drawn", []string{"❯ hello   "}, 8, 0, true},
		{"after more typed blanks", []string{"❯ hello   "}, 10, 0, false},
		{"on the rule above", []string{"❯ hello"}, 8, 1, false},
		{"on the rule below", []string{"❯ hello"}, 8, -1, false},
		{"a marker", []string{"❯ [Pasted text #1 +5 lines]"}, 28, 0, true},

		{"a wrapped row", []string{"❯ first row", "  second"}, 9, 0, true},
		{"behind the row above", []string{"❯ first row", "  second"}, 12, 1, false},
		{"the last row's column, a row above", []string{"❯ first row", "  second"}, 9, 1, false},

		// A blank row has no last character.
		{"an empty composer", []string{"❯ "}, 2, 0, false},
		{"after one typed blank", []string{"❯ "}, 3, 0, false},
		{"a bare prompt glyph", []string{"❯"}, 3, 0, false},
		{"behind the prompt glyph", []string{"❯"}, 1, 0, false},
		{"an empty last row", []string{"❯ first row", "  "}, 2, 0, false},
		{"an empty last row, one column off", []string{"❯ first row", "  "}, 3, 0, false},
		{"an empty last row with its blanks dropped", []string{"❯ first row", ""}, 1, 0, false},

		{"wide characters", []string{"❯ 日本"}, 7, 0, true},
		{"wide characters, counted as one cell each", []string{"❯ 日本"}, 5, 0, false},
		{"a combining character", []string{"❯ cafe\u0301"}, 7, 0, true},
		{"a combining character, counted as a cell", []string{"❯ cafe\u0301"}, 8, 0, false},
		// The two ways of measuring disagree: 4 or 6 cells, 3 or 4.
		{"a joined emoji as one", []string{"❯ \U0001F468\u200D\U0001F469"}, 5, 0, false},
		{"a joined emoji as its parts", []string{"❯ \U0001F468\u200D\U0001F469"}, 7, 0, false},
		{"a character with a selector, narrow", []string{"❯ \u2764\uFE0F"}, 4, 0, false},
		{"a character with a selector, wide", []string{"❯ \u2764\uFE0F"}, 5, 0, false},

		{"two cells free at the edge", []string{"❯ " + edge[2:]}, 119, 0, true},
		{"one cell free, at the edge", []string{"❯ " + edge[1:]}, 119, 0, false},
		{"one cell free, behind the screen", []string{"❯ " + edge[1:]}, 120, 0, false},
		{"a row filled to the edge", []string{"❯ " + edge}, 119, 0, false},
		{"a row filled to the edge, behind the screen", []string{"❯ " + edge}, 121, 0, false},
	} {
		s := cursorAt(claudeScreen(c.box, restingFooter), c.x, c.up)
		got := rec.Read(s)
		if !got.Known || got.ComposerRows != len(c.box) || got.CursorPastBlank != c.want {
			t.Errorf("%s: CursorPastBlank %v, want %v: %+v", c.name, got.CursorPastBlank, c.want, got)
		}
		s.CursorHidden = true
		if got := rec.Read(s); got.CursorPastBlank {
			t.Errorf("%s, the cursor hidden: %+v", c.name, got)
		}
	}

	codexText := codexScreen([]string{"› hello"}, "  status")
	codexText.CursorX = 8
	for name, got := range map[string]Reading{
		"unknown screen": rec.Read(cursorAt(claudeScreen([]string{"❯ hello"}, "  no footer"), 8, 0)),
		"dialog":         rec.Read(cursorAt(claudeScreen([]string{"❯ hello"}, " Esc to cancel"), 8, 0)),
		"codex, text":    mustFor(t, "codex").Read(codexText),
	} {
		if got.CursorPastBlank {
			t.Errorf("%s: %+v", name, got)
		}
	}

	seen := 0
	for _, l := range loadAll(t) {
		name := l.version + "/" + l.name
		rec := recogniserFor(t, l)
		got := rec.Read(l.snap())
		if got.CursorPastBlank != recordedPastBlank[name] {
			t.Errorf("%s: CursorPastBlank is %v", name, got.CursorPastBlank)
		}
		if got.CursorPastBlank {
			seen++
		}
		if l.runtime != "claude" || !got.Composer {
			continue
		}
		// Of all the places on the last row, the one is right behind the other,
		// or neither is there, or the row is blank and only the end is.
		s := l.snap()
		s.CursorHidden = false
		end, past := -1, -1
		for x := 0; x < s.Cols; x++ {
			r := rec.Read(cursorAt(s, x, 0))
			if r.CursorAtEnd {
				end = x
			}
			if r.CursorPastBlank {
				if past >= 0 {
					t.Errorf("%s: columns %d and %d are one behind the end", name, past, x)
				}
				past = x
			}
		}
		if past >= 0 && past != end+1 || past < 0 && end != 2 {
			t.Errorf("%s: the end is column %d, the blank behind it %d", name, end, past)
		}
	}
	if seen != len(recordedPastBlank) {
		t.Errorf("%d recorded screens have the cursor behind a blank, want %d", seen, len(recordedPastBlank))
	}

	// A row of the full width is recorded above an empty one: its blank is on the
	// row below, and there the cursor is at the end.
	full := fixtureNamed(t, "claude", "offline-clear-long-2")
	r := rows(full.text)
	if n := len([]rune(r[full.fix.CursorY-1])); n != full.fix.Cols-2 || strings.TrimSpace(r[full.fix.CursorY]) != "" || full.fix.CursorX != 2 {
		t.Errorf("offline-clear-long-2: a row of %d cells above %q, the cursor in column %d", n, r[full.fix.CursorY], full.fix.CursorX)
	}
}

// recordedReading returns the reading of a recorded screen of claude.
func recordedReading(t *testing.T, name string) Reading {
	t.Helper()
	l := fixtureNamed(t, "claude", name)
	return recogniserFor(t, l).Read(l.snap())
}

func TestHoldsStartOf(t *testing.T) {
	const message = "[ataniq-msg id=sample-1 from=ataniq kind=desk]\nPlease read the notes.\nTell me what comes next."
	const wrapped = "This line is longer than one row of the composer at eighty columns, so that the client has to wrap it onto a second row."
	rec := mustFor(t, "claude")
	for _, c := range []struct {
		name string
		box  []string
		want bool
	}{
		{"the whole text", []string{"❯ [ataniq-msg id=sample-1 from=ataniq kind=desk]", "  Please read the notes.", "  Tell me what comes next."}, true},
		{"a row less", []string{"❯ [ataniq-msg id=sample-1 from=ataniq kind=desk]", "  Please read the notes."}, true},
		{"an empty last row after a cut", []string{"❯ [ataniq-msg id=sample-1 from=ataniq kind=desk]", "  "}, true},
		{"cut inside a word", []string{"❯ [ataniq-msg id=sam"}, true},
		{"a word wrapped over two rows", []string{"❯ [ataniq-msg id=sam", "  ple-1 from"}, true},
		{"one character", []string{"❯ ["}, true},
		{"one wrong character", []string{"❯ [ataniq-msg id=sample-2 from=ataniq kind=desk]"}, false},
		{"the last character wrong", []string{"❯ [ataniq-msg id=sample-1 from=ataniq kind=desk]", "  Pleasf"}, false},
		{"another case", []string{"❯ [Ataniq-msg"}, false},
		{"text before", []string{"❯ x[ataniq-msg id=sample-1"}, false},
		{"text behind a beginning", []string{"❯ [ataniq-msg id=sample-1 and more"}, false},
		{"text behind the whole text", []string{"❯ [ataniq-msg id=sample-1 from=ataniq kind=desk]", "  Please read the notes.", "  Tell me what comes next. x"}, false},
		{"a later part", []string{"❯ Please read the notes."}, false},
		{"a marker", []string{"❯ [Pasted text #1 +5 lines]"}, false},
		{"an empty composer", []string{"❯ "}, false},
		{"only blank rows", []string{"❯ ", "", "  "}, false},
	} {
		got := rec.Read(claudeScreen(c.box, restingFooter))
		if !got.Composer || got.HoldsStartOf(message) != c.want {
			t.Errorf("%s: HoldsStartOf is not %v: %+v", c.name, c.want, got)
		}
		// A text of only blanks is never held, whatever the composer holds.
		for _, blanks := range []string{"", "  ", " \n\u00a0\n"} {
			if got.HoldsStartOf(blanks) {
				t.Errorf("%s: holds a beginning of %q", c.name, blanks)
			}
		}
	}

	for _, c := range []struct {
		fixture, text string
		want          bool
	}{
		{"offline-paste-three-lines", message, true},
		{"offline-paste-three-lines", message + "\nAnd one more.", true},
		{"offline-paste-three-lines", strings.TrimSuffix(message, "."), false},
		{"offline-paste-three-lines", "x" + message, false},
		{"offline-text", "hello there", true},
		{"offline-text", "hello there, friend", true},
		{"offline-text", "hello", false},
		{"offline-text", "hello where", false},
		{"offline-interrupted", "say hello", true},
		{"offline-two-rows", wrapped, true},
		// Its second row is a full stop, which the sentence does not have there.
		{"offline-two-rows-cut", wrapped, false},
		{"offline-paste-collapsed", message, false},
		{"offline-blanks", message, false},
		{"offline-idle-empty", message, false},
		// A hint is not what the composer holds.
		{"offline-queued", "Press up to edit queued messages", false},
	} {
		if got := recordedReading(t, c.fixture); !got.Composer || got.HoldsStartOf(c.text) != c.want {
			t.Errorf("%s: HoldsStartOf(%q) is not %v: %+v", c.fixture, c.text, c.want, got)
		}
	}

	dialog := fixtureNamed(t, "claude", "dialog-write-open")
	if got := recogniserFor(t, dialog).Read(dialog.snap()); !got.Dialog || got.HoldsStartOf(dialog.text) {
		t.Errorf("a dialog: %+v", got)
	}
	// The method reads a codex composer as HoldsOnly does.
	codex := mustFor(t, "codex").Read(codexScreen([]string{"› hello"}, "  status"))
	if !codex.HoldsStartOf("hello there") || codex.HoldsStartOf("help") {
		t.Errorf("codex: %+v", codex)
	}
	if (Reading{}).HoldsStartOf("x") || (Reading{}).HoldsStartOf("") || (Reading{ComposerText: "x"}).HoldsStartOf("x") {
		t.Error("a beginning is held without a composer")
	}
}

func TestPastedLines(t *testing.T) {
	const huge = "99999999999999999999999999"
	rec := mustFor(t, "claude")
	for _, c := range []struct {
		name  string
		box   []string
		lines int
		ok    bool
	}{
		{"a marker with lines", []string{"❯ [Pasted text #2 +5 lines]"}, 5, true},
		{"another number, the same lines", []string{"❯ [Pasted text #17 +5 lines]"}, 5, true},
		{"one line", []string{"❯ [Pasted text #1 +1 line]"}, 1, true},
		{"no lines", []string{"❯ [Pasted text #1]"}, 0, true},
		{"many lines", []string{"❯ [Pasted text #1 +4095 lines]"}, 4095, true},
		{"a blank row behind it", []string{"❯ [Pasted text #1 +5 lines]", "  "}, 5, true},
		{"a huge number of lines", []string{"❯ [Pasted text #1 +" + huge + " lines]"}, 0, false},
		// The marker's own number is not read, so it cannot be too large.
		{"a huge number of its own", []string{"❯ [Pasted text #" + huge + " +5 lines]"}, 5, true},
		{"two markers", []string{"❯ [Pasted text #1 +5 lines][Pasted text #2 +5 lines]"}, 0, false},
		{"two markers on two rows", []string{"❯ [Pasted text #1 +5 lines]", "  [Pasted text #2]"}, 0, false},
		{"text behind it", []string{"❯ [Pasted text #1 +5 lines] x"}, 0, false},
		{"text before it", []string{"❯ x [Pasted text #1 +5 lines]"}, 0, false},
		{"text on the next row", []string{"❯ [Pasted text #1 +5 lines]", "  x"}, 0, false},
		{"a marker over two rows", []string{"❯ [Pasted text #1 +5", "  lines]"}, 0, false},
		{"a marker without its end", []string{"❯ [Pasted text #1 +5 lines"}, 0, false},
		{"a negative number", []string{"❯ [Pasted text #1 +-5 lines]"}, 0, false},
		{"codex's marker", []string{"❯ [Pasted Content 1024 chars]"}, 0, false},
		{"text", []string{"❯ hello"}, 0, false},
		{"an empty composer", []string{"❯ "}, 0, false},
		{"only blank rows", []string{"❯ ", "  "}, 0, false},
	} {
		got := rec.Read(claudeScreen(c.box, restingFooter))
		if lines, ok := got.PastedLines(); !got.Composer || lines != c.lines || ok != c.ok {
			t.Errorf("%s: PastedLines() = %d, %v, want %d, %v: %+v", c.name, lines, ok, c.lines, c.ok, got)
		}
	}

	// Of the recorded screens only these three hold one marker alone.
	alone := map[string]int{"offline-paste-collapsed": 5, "offline-working-paste-collapsed": 5, "offline-marker-back": 5}
	n := 0
	for _, l := range loadAll(t) {
		lines, ok := recogniserFor(t, l).Read(l.snap()).PastedLines()
		want, listed := alone[l.name]
		if ok != listed || lines != want {
			t.Errorf("%s/%s: PastedLines() = %d, %v, want %d, %v", l.runtime, l.name, lines, ok, want, listed)
		}
		if ok {
			n++
		}
	}
	if n != len(alone) {
		t.Errorf("%d recorded screens hold one marker alone, want %d", n, len(alone))
	}

	codex := mustFor(t, "codex").Read(codexScreen([]string{"› [Pasted Content 1024 chars]"}, "  status"))
	if lines, ok := codex.PastedLines(); !codex.HoldsOnlyMarker() || lines != 0 || ok {
		t.Errorf("codex: PastedLines() = %d, %v: %+v", lines, ok, codex)
	}
	// Readings no recogniser gives: refused, and no panic.
	const marker = "[Pasted text #1 +5 lines]"
	for _, r := range []Reading{
		{},
		{ComposerText: marker},
		{Composer: true, ComposerText: marker},
		{PastedMarker: true, ComposerText: marker},
		{Composer: true, PastedMarker: true},
		{Composer: true, PastedMarker: true, ComposerText: "\xff[Pasted text #"},
	} {
		if lines, ok := r.PastedLines(); ok || lines != 0 {
			t.Errorf("PastedLines() = %d, %v: %+v", lines, ok, r)
		}
	}
}
