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

// withoutEnd returns the reading without ComposerRows and CursorAtEnd, for the
// tests that compare a whole reading with one written down without the two.
// TestCursorAtEnd holds them.
func withoutEnd(r Reading) Reading {
	r.ComposerRows, r.CursorAtEnd = 0, false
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

	"2.1.351/offline-idle-empty":              {1, true},
	"2.1.351/offline-interrupted":             {1, true},
	"2.1.351/offline-interrupted-cleared":     {1, true},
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
