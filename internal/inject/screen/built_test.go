package screen

import (
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// fixtureNamed returns the fixture of a runtime by name.
func fixtureNamed(t *testing.T, runtime, name string) loaded {
	t.Helper()
	for _, l := range loadAll(t) {
		if l.runtime == runtime && l.name == name {
			return l
		}
	}
	t.Fatalf("no fixture %s/%s", runtime, name)
	return loaded{}
}

// claudeScreen builds a 36x120 claude screen: a transcript row, the rule, the
// box rows, the rule and the footer at the bottom.
func claudeScreen(box []string, footer string) Snapshot {
	rule := strings.Repeat("─", 120)
	r := make([]string, 36)
	r[3] = "● hello"
	n := 36 - 3 - len(box)
	r[n-1] = rule
	copy(r[n:], box)
	r[n+len(box)] = rule
	r[n+len(box)+1] = footer
	return Snapshot{Text: strings.Join(r, "\n"), Cols: 120, Rows: 36, CursorX: 2, CursorY: n, AltScreen: true}
}

func TestClaudeFooters(t *testing.T) {
	rec := mustFor(t, "claude")
	for _, c := range []struct {
		footer string
		known  bool
		mode   string
		shells bool
		work   bool
	}{
		{"  ⏸ manual mode on", true, "manual", false, false},
		{"  ⏸ manual mode on · ? for shortcuts", true, "manual", false, false},
		{"  ⏸ manual mode on · esc to interrupt", true, "manual", false, true},
		{"  ⏸ manual mode on · 1 shell · ↓ to manage", true, "manual", true, false},
		{"  ⏸ manual mode on · 2 shells · ↓ to manage", true, "manual", true, false},
		{"  ⏵⏵ auto mode on (shift+tab to cycle) · ← for agents", true, "auto", false, false},
		{"  ⏸ manual mode on · 0 shells", false, "", false, false},
		{"  ⏸ plan mode on", false, "", false, false},
		{"  ⏵⏵ accept edits on (shift+tab to cycle)", false, "", false, false},
		{"  ⏸ manual mode on · something new", false, "", false, false},
		{"  ⏸ manual mode on ·  ? for shortcuts", false, "", false, false},
		{"   ⏸ manual mode on", false, "", false, false},
		{"⏸ manual mode on", false, "", false, false},
		{"  shift+tab to cycle", false, "", false, false},
		// The paste hint is a footer only together with the marker in the
		// composer; this composer is empty.
		{"  paste again to expand", false, "", false, false},
	} {
		got := rec.Read(claudeScreen([]string{"❯ "}, c.footer))
		if got.Known != c.known || got.Mode != c.mode || got.BackgroundTask != c.shells || got.Working != c.work {
			t.Errorf("footer %q: %+v", c.footer, got)
		}
		if c.known && !got.ComposerEmpty {
			t.Errorf("footer %q: composer not empty: %+v", c.footer, got)
		}
	}
}

// TestStateHiddenOnlyUnderThePasteFooter: for claude 2.1.325 StateHidden is true
// exactly for the paste footer, on a built screen and on every recorded screen,
// and for codex it never is. The composers of claude 2.1.351 are in
// TestComposer351.
func TestStateHiddenOnlyUnderThePasteFooter(t *testing.T) {
	rec := mustFor(t, "claude")
	marker := "❯ x[Pasted text #1 +20 lines]"
	for _, c := range []struct {
		footer string
		hidden bool
	}{
		{"  paste again to expand", true},
		{"  ⏸ manual mode on", false},
		{"  ⏸ manual mode on · esc to interrupt", false},
		{"  ⏸ manual mode on · 1 shell · ↓ to manage", false},
	} {
		got := rec.Read(claudeScreen([]string{marker}, c.footer))
		if !got.Known || got.StateHidden != c.hidden || (len(got.Notes) > 0) != c.hidden {
			t.Errorf("%q: %+v", c.footer, got)
		}
	}
	// An unknown screen has no StateHidden: only the notes.
	if got := rec.Read(claudeScreen([]string{"❯ x"}, "  paste again to expand")); got.Known || got.StateHidden {
		t.Errorf("%+v", got)
	}
	n := 0
	for _, l := range loadAll(t) {
		if l.version == "2.1.351" {
			continue
		}
		got := recogniserFor(t, l).Read(l.snap())
		rs := strings.Split(strings.TrimRight(l.text, "\n"), "\n")
		paste := l.runtime == "claude" && got.Known && strings.TrimSpace(rs[len(rs)-1]) == "paste again to expand"
		if got.StateHidden != paste {
			t.Errorf("%s/%s: StateHidden=%v, paste footer=%v", l.runtime, l.name, got.StateHidden, paste)
		}
		if paste {
			n++
		}
	}
	if n == 0 {
		t.Error("no recorded screen with the paste footer")
	}
}

func TestClaudeBackgroundStatusLine(t *testing.T) {
	rec := mustFor(t, "claude")
	s := claudeScreen([]string{"❯ "}, "  ⏸ manual mode on · ? for shortcuts")
	if rec.Read(s).BackgroundTask {
		t.Fatal("a background task without a mark")
	}
	r := strings.Split(s.Text, "\n")
	r[20] = "✻ Sautéed for 1s · done 1:32 PM · 1 shell still running"
	s.Text = strings.Join(r, "\n")
	if got := rec.Read(s); !got.BackgroundTask || !got.ComposerEmpty {
		t.Errorf("status line not read: %+v", got)
	}
	// Above the bottom rows the status line is history.
	r[20] = ""
	r[1] = "✻ Sautéed for 1s · done 1:32 PM · 1 shell still running"
	s.Text = strings.Join(r, "\n")
	if rec.Read(s).BackgroundTask {
		t.Error("a status line above the bottom rows counted")
	}
}

func TestClaudeComposerShapes(t *testing.T) {
	rec := mustFor(t, "claude")
	foot := "  ⏸ manual mode on · ? for shortcuts"
	t.Run("two blank rows is not an empty composer", func(t *testing.T) {
		got := rec.Read(claudeScreen([]string{"❯ ", "  "}, foot))
		if got.ComposerEmpty || !got.Composer {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a bare prompt glyph is empty", func(t *testing.T) {
		if got := rec.Read(claudeScreen([]string{"❯"}, foot)); !got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
		if got := rec.Read(claudeScreen([]string{"❯   "}, foot)); !got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
	})
	t.Run("typed blanks are text, not an empty composer", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			x, y   int
			hidden bool
			want   bool
		}{
			{"cursor at the first input column", 2, 32, false, true},
			{"cursor after the typed blanks", 6, 32, false, false},
			{"cursor before the first input column", 1, 32, false, false},
			{"cursor on another row", 2, 20, false, false},
			{"cursor hidden", 2, 32, true, false},
		} {
			s := claudeScreen([]string{"❯     "}, foot)
			s.CursorX, s.CursorY, s.CursorHidden = c.x, c.y, c.hidden
			got := rec.Read(s)
			if !got.Known || !got.Composer || got.ComposerEmpty != c.want {
				t.Errorf("%s: %+v", c.name, got)
			}
			if !c.want && got.Holds(" ") {
				t.Errorf("%s: blanks held as a header: %+v", c.name, got)
			}
		}
	})
	t.Run("a collapsed paste and the paste footer", func(t *testing.T) {
		marker := "❯ paste one line[Pasted text #1 +20 lines]"
		hint := "  paste again to expand"
		got := rec.Read(claudeScreen([]string{marker}, hint))
		if !got.Known || !got.Composer || got.ComposerEmpty || !got.PastedMarker || got.Mode != "" ||
			got.ComposerText != "paste one line[Pasted text #1 +20 lines]" || got.Working || got.BackgroundTask {
			t.Errorf("%+v", got)
		}
		// The footer hides the working hint and the shell count: the
		// reading says so, and the false values are not observations.
		if !got.StateHidden || len(got.Notes) == 0 || !strings.Contains(got.Notes[0], "OSC 7501") {
			t.Errorf("paste footer: state not marked hidden: %+v", got)
		}
		// The marker on a continuation row counts as well.
		got = rec.Read(claudeScreen([]string{"❯ paste one line", "  [Pasted text #2]"}, hint))
		if !got.Known || got.ComposerEmpty || !got.PastedMarker || got.Mode != "" {
			t.Errorf("marker on a second row: %+v", got)
		}
		// Without the marker in the composer the footer is not known.
		for name, box := range map[string][]string{
			"empty composer":    {"❯ "},
			"bare glyph":        {"❯"},
			"typed text":        {"❯ paste one line"},
			"wrong marker":      {"❯ [Pasted text 1]"},
			"two rows, no mark": {"❯ one", "  two"},
			"marker as a glyph": {"[Pasted text #1 +2 lines]"},
			"codex marker":      {"❯ one", "  two [Pasted Content 12 chars]"},
		} {
			if got := rec.Read(claudeScreen(box, hint)); got.Known || got.ComposerEmpty || got.Mode != "" {
				t.Errorf("%s: %+v", name, got)
			}
		}
		// A faint marker is a hint, and a hint never makes the footer known.
		s := claudeScreen([]string{marker}, hint)
		s.CursorX, s.CursorY = 2, 32
		s.Faint = []Span{{Row: 32, From: 2, To: 44}}
		if got := rec.Read(s); got.Known || got.ComposerEmpty || got.Placeholder {
			t.Errorf("faint marker: %+v", got)
		}
		// Only the whole hint is the footer: no other part, no other blanks.
		for _, f := range []string{
			"  paste again to expand · ? for shortcuts",
			"  ⏸ manual mode on · paste again to expand",
			"   paste again to expand",
			"paste again to expand",
			"  Paste again to expand",
			"  paste again to expand now",
			"  paste again",
		} {
			if got := rec.Read(claudeScreen([]string{marker}, f)); got.Known {
				t.Errorf("footer %q: %+v", f, got)
			}
		}
	})
	t.Run("a box without a prompt is unknown", func(t *testing.T) {
		for _, row := range []string{"hello", "> hello", "❯hello", "  ❯ hello", ""} {
			if got := rec.Read(claudeScreen([]string{row}, foot)); got.Known {
				t.Errorf("%q: %+v", row, got)
			}
		}
	})
	t.Run("cursor outside the box", func(t *testing.T) {
		// Blanks are an empty composer only with the cursor at the first
		// input column of the prompt row; anywhere else the owner typed them.
		s := claudeScreen([]string{"❯ "}, foot)
		s.CursorY = 5
		if got := rec.Read(s); got.CursorInComposer || got.ComposerEmpty || !got.Composer {
			t.Errorf("%+v", got)
		}
		s.CursorY, s.CursorHidden = 32, true
		if got := rec.Read(s); got.CursorInComposer || got.ComposerEmpty {
			t.Errorf("hidden cursor counted: %+v", got)
		}
	})
	t.Run("rows below the footer are unknown", func(t *testing.T) {
		s := claudeScreen([]string{"❯ "}, foot)
		r := strings.Split(s.Text, "\n")
		r[35] = "  something below"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); got.Known {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a short rule is not a rule", func(t *testing.T) {
		s := claudeScreen([]string{"❯ "}, foot)
		s.Text = strings.Replace(s.Text, strings.Repeat("─", 120), strings.Repeat("─", 119), 1)
		if got := rec.Read(s); got.Known {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a tall box", func(t *testing.T) {
		box := []string{"❯ line 1"}
		for i := 2; i <= 12; i++ {
			box = append(box, "  line "+string(rune('a'+i)))
		}
		got := rec.Read(claudeScreen(box, foot))
		if !got.Known || got.ComposerEmpty || strings.Count(got.ComposerText, "\n") != 11 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("pasted marker", func(t *testing.T) {
		got := rec.Read(claudeScreen([]string{"❯ look at [Pasted text #1 +20 lines]"}, foot))
		if !got.PastedMarker || got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
		if got := rec.Read(claudeScreen([]string{"❯ look at [Pasted text 1"}, foot)); got.PastedMarker {
			t.Errorf("%+v", got)
		}
	})
}

// codexScreen builds a 36x120 codex screen with the composer rows at row 30.
func codexScreen(box []string, below ...string) Snapshot {
	r := make([]string, 36)
	r[3] = "• hello"
	copy(r[30:], box)
	copy(r[30+len(box)+1:], below)
	return Snapshot{Text: strings.Join(r, "\n"), Cols: 120, Rows: 36, CursorX: 2, CursorY: 30, AltScreen: true}
}

// codexTall builds a codex screen of h rows (a screen of at most MaxRows)
// whose bottom is a transcript row, a blank row, the composer rows, a blank row
// and the below rows. When they do not fit, the top is scrolled off. The cursor
// is on the prompt row, column 2, when that row is on the screen.
func codexTall(h int, box []string, below ...string) Snapshot {
	full := append([]string{"• hello", ""}, box...)
	full = append(full, "")
	full = append(full, below...)
	skipped := 0
	if len(full) > h {
		skipped = len(full) - h
		full = full[skipped:]
	}
	return Snapshot{
		Text: strings.Join(full, "\n"), Cols: 120, Rows: h,
		CursorX: 2, CursorY: 2 - skipped, AltScreen: true,
	}
}

// tallBox is a composer of n rows: a prompt row and n-1 continuation rows.
func tallBox(n int, prompt, cont string) []string {
	box := []string{prompt}
	for len(box) < n {
		box = append(box, cont)
	}
	return box
}

func TestCodexShapes(t *testing.T) {
	rec := mustFor(t, "codex")
	status := "  GPT-6-Luna medium · /home/user/work"
	t.Run("empty prompt, no hint", func(t *testing.T) {
		for _, p := range []string{"›", "› ", "› "} {
			got := rec.Read(codexScreen([]string{p}, status))
			if !got.ComposerEmpty || got.Placeholder || got.Mode != "" || got.BackgroundTask {
				t.Errorf("%q: %+v", p, got)
			}
		}
	})
	t.Run("hint text without style is owner text", func(t *testing.T) {
		got := rec.Read(codexScreen([]string{"› Ask Codex to do anything"}, status))
		if got.ComposerEmpty || got.ComposerText != "Ask Codex to do anything" {
			t.Errorf("%+v", got)
		}
	})
	t.Run("hint text with style is empty", func(t *testing.T) {
		s := codexScreen([]string{"› Ask Codex to do anything"}, status)
		s.Faint = []Span{{Row: 30, From: 2, To: 26}}
		got := rec.Read(s)
		if !got.ComposerEmpty || !got.Placeholder || got.ComposerText != "" {
			t.Errorf("%+v", got)
		}
	})
	t.Run("no status row is unknown", func(t *testing.T) {
		if got := rec.Read(codexScreen([]string{"› hi"})); got.Known {
			t.Errorf("%+v", got)
		}
	})
	t.Run("composer far from the bottom is unknown", func(t *testing.T) {
		got := rec.Read(codexScreen([]string{"› hi"}, "", "", "", "", "  status"))
		if got.Known {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a choice list is a dialog, not a composer", func(t *testing.T) {
		got := rec.Read(codexScreen([]string{"› 1. Yes, proceed (y)", "  2. No"}, status))
		if !got.Dialog || got.Composer || got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
	})
	t.Run("pasted marker on a continuation row", func(t *testing.T) {
		got := rec.Read(codexScreen([]string{"› look", "  [Pasted Content 5000 chars]"}, status))
		if !got.PastedMarker || got.ComposerEmpty || !got.Holds("look[PastedContent5000chars]") {
			t.Errorf("%+v", got)
		}
	})
	t.Run("echoed prompts above are not the composer", func(t *testing.T) {
		s := codexScreen([]string{"›"}, status)
		r := strings.Split(s.Text, "\n")
		r[20] = "› an earlier prompt"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); !got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
	})
	t.Run("working line", func(t *testing.T) {
		s := codexScreen([]string{"›"}, status)
		r := strings.Split(s.Text, "\n")
		r[27] = "• Working (4s • esc to interrupt)"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); !got.Working || !got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
	})
	t.Run("the hint must be the recorded text", func(t *testing.T) {
		for _, text := range []string{
			"Ask Codex to do anything else", "Ask Codex", "ask codex to do anything",
			"Type a message", "queued: do the thing", "x",
		} {
			s := codexScreen([]string{"› " + text}, status)
			s.Faint = []Span{{Row: 30, From: 2, To: 2 + len([]rune(text))}}
			got := rec.Read(s)
			if got.ComposerEmpty || got.Placeholder || got.ComposerText != text || !got.Composer {
				t.Errorf("faint %q read as a hint: %+v", text, got)
			}
		}
		// The recorded hint, with blanks after it, is still the hint.
		s := codexScreen([]string{"› Ask Codex to do anything   "}, status)
		s.Faint = []Span{{Row: 30, From: 2, To: 26}}
		if got := rec.Read(s); !got.ComposerEmpty || !got.Placeholder {
			t.Errorf("%+v", got)
		}
	})
	t.Run("typed blanks are text, not an empty composer", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			x, y   int
			hidden bool
			want   bool
		}{
			{"cursor at the first input column", 2, 30, false, true},
			{"cursor after the typed blanks", 6, 30, false, false},
			{"cursor before the first input column", 1, 30, false, false},
			{"cursor on another row", 2, 20, false, false},
			{"cursor hidden", 2, 30, true, false},
		} {
			s := codexScreen([]string{"›     "}, status)
			s.CursorX, s.CursorY, s.CursorHidden = c.x, c.y, c.hidden
			got := rec.Read(s)
			if !got.Known || !got.Composer || got.ComposerEmpty != c.want {
				t.Errorf("%s: %+v", c.name, got)
			}
			if !c.want && got.Holds(" ") {
				t.Errorf("%s: blanks held as a header: %+v", c.name, got)
			}
		}
	})
	t.Run("a tall composer is found from the bottom", func(t *testing.T) {
		for _, n := range []int{2, 17, 18, 19, 20, 21, 22, 40, 100, 190} {
			box := tallBox(n, "› first", "  line")
			box[n-1] = "   [Pasted Content 5000 chars]"
			got := rec.Read(codexTall(200, box, status, "  more status"))
			if !got.Known || !got.Composer || got.ComposerEmpty || !got.PastedMarker ||
				strings.Count(got.ComposerText, "\n") != n-1 || !got.CursorInComposer {
				t.Errorf("%d rows: %+v", n, got)
			}
			if !got.Holds("first") {
				t.Errorf("%d rows: header not held: %+v", n, got)
			}
		}
	})
	t.Run("a composer that does not fit the screen is never empty", func(t *testing.T) {
		// A message of 4 KiB of one-character lines is 2048 rows: the
		// screen shows the end of it. The prompt row is off the screen
		// when the rows do not fit, and the screen is unknown then; so it
		// is when the prompt row is the top row, because the blank row
		// above it cannot be seen.
		for _, n := range []int{150, 190, 195, 196, 197, 198, 199, 200, 300, 2048} {
			got := rec.Read(codexTall(200, tallBox(n, "› x", "  x"), status))
			if got.ComposerEmpty || got.Placeholder {
				t.Errorf("%d rows: %+v", n, got)
			}
			fits := n+3 <= 200 // the blank row above, the composer, the blank row and the status row
			if got.Known != fits {
				t.Errorf("%d rows: known=%v, want %v: %+v", n, got.Known, fits, got.Notes)
			}
		}
		// The tallest screen and a one-row composer on a small screen.
		if got := rec.Read(codexTall(5, []string{"› x"}, status)); !got.Known || got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
	})
	t.Run("a broken walk is unknown", func(t *testing.T) {
		box := tallBox(21, "› first", "  line")
		for name, mod := range map[string]func([]string){
			"blank row inside":       func(b []string) { b[10] = "" },
			"blanks only inside":     func(b []string) { b[10] = "   " },
			"row without indent":     func(b []string) { b[10] = " line" },
			"unindented text":        func(b []string) { b[10] = "line" },
			"no prompt row":          func(b []string) { b[0] = "  first" },
			"prompt glyph, no blank": func(b []string) { b[0] = "›first" },
			"prompt is a choice":     func(b []string) { b[0] = "› 1. first" },
		} {
			b := append([]string(nil), box...)
			mod(b)
			got := rec.Read(codexTall(36, b, status))
			if got.Known && !got.Dialog && got.ComposerEmpty {
				t.Errorf("%s: %+v", name, got)
			}
			if name != "prompt is a choice" && got.Known {
				t.Errorf("%s: read as known: %+v", name, got)
			}
			if name == "prompt is a choice" && (got.Composer || got.ComposerEmpty) {
				t.Errorf("%s: %+v", name, got)
			}
		}
		// The prompt row must be on the screen: with the prompt row
		// scrolled off, the transcript above it is not the composer.
		got := rec.Read(codexTall(20, box, status))
		if got.Known {
			t.Errorf("prompt row scrolled off: %+v", got)
		}
	})
	t.Run("a blank row must be directly above the prompt row", func(t *testing.T) {
		// The walk must not join transcript rows to the composer: what is
		// above the prompt row is a blank row, as in every recorded screen.
		box := tallBox(5, "› first", "  line")
		if got := rec.Read(codexTall(36, box, status)); !got.Known || !got.Composer {
			t.Fatalf("with the blank row: %+v", got)
		}
		for name, above := range map[string]string{
			"transcript row":      "• earlier answer",
			"echoed continuation": "  earlier line",
			"echoed prompt":       "› earlier prompt",
			"rule":                "────",
		} {
			s := codexTall(36, box, status)
			r := strings.Split(s.Text, "\n")
			r[1] = above
			s.Text = strings.Join(r, "\n")
			if got := rec.Read(s); got.Known || len(got.Notes) == 0 {
				t.Errorf("%s directly above: %+v", name, got)
			}
		}
		// A one-row composer is held to the same rule.
		s := codexScreen([]string{"› hi"}, status)
		r := strings.Split(s.Text, "\n")
		r[29] = "• answer"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); got.Known {
			t.Errorf("one row, no blank above: %+v", got)
		}
		// A prompt row at the top row: what is above it cannot be seen.
		s = Snapshot{Text: strings.Join([]string{"› hi", "", "  GPT-6-Luna medium · /home/user/work", "", ""}, "\n"), Cols: 120, Rows: 5, CursorX: 2, AltScreen: true}
		if got := rec.Read(s); got.Known {
			t.Errorf("prompt row at row 0: %+v", got)
		}
		// The same screen with a row above it is known.
		s = Snapshot{Text: strings.Join([]string{"", "› hi", "", "  GPT-6-Luna medium · /home/user/work", ""}, "\n"), Cols: 120, Rows: 5, CursorX: 2, CursorY: 1, AltScreen: true}
		if got := rec.Read(s); !got.Known || !got.Composer {
			t.Errorf("prompt row at row 1: %+v", got)
		}
	})
	t.Run("working line above a tall composer", func(t *testing.T) {
		working := "• Working (5s • esc to interrupt)"
		for _, n := range []int{1, 2, 10, 21} {
			s := codexTall(60, tallBox(n, "› first", "  line"), status)
			r := strings.Split(s.Text, "\n")
			// The working row is directly above the blank row that is
			// above the composer.
			r[0] = working
			s.Text = strings.Join(r, "\n")
			got := rec.Read(s)
			if !got.Known || !got.Composer || !got.Working {
				t.Errorf("%d rows: %+v", n, got)
			}
			s.Text = strings.Replace(s.Text, working, "• Worked for 5s", 1)
			if got := rec.Read(s); !got.Known || got.Working {
				t.Errorf("%d rows, no working row: %+v", n, got)
			}
		}
		// Rows farther above than the bottom window above the prompt row
		// are not looked at.
		s := codexTall(80, tallBox(21, "› first", "  line"), status)
		rows := []string{working}
		for i := 0; i < 30; i++ {
			rows = append(rows, "• earlier answer")
		}
		s.Text = strings.Join(rows, "\n") + "\n" + s.Text
		if got := rec.Read(s); !got.Known || got.Working {
			t.Errorf("working row far above: %+v", got)
		}
		// The text in the composer rows is not a working row.
		box := tallBox(21, "› first", "  line")
		box[10] = "  esc to interrupt)"
		if got := rec.Read(codexTall(60, box, status)); got.Working {
			t.Errorf("composer text read as the working row: %+v", got)
		}
	})
	t.Run("the nearest prompt row is the composer", func(t *testing.T) {
		// The echoed prompt of an earlier turn sits above the transcript
		// of the answer; only the prompt row at the top of the walk counts.
		s := codexTall(36, []string{"› now", "  and more"}, status)
		r := strings.Split(s.Text, "\n")
		r[0] = "› an earlier prompt"
		s.Text = strings.Join(r, "\n")
		got := rec.Read(s)
		if !got.Known || got.ComposerText != "now\nand more" {
			t.Errorf("%+v", got)
		}
	})
	t.Run("dialog marks in the bottom rows win over a tall composer", func(t *testing.T) {
		box := tallBox(21, "› first", "  line")
		s := codexTall(36, box, status)
		r := strings.Split(s.Text, "\n")
		// A tall composer starts above the bottom rows; this row is in them.
		last := len(r) - 1
		r[last-3] = "  Press enter to confirm or esc to cancel"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); !got.Dialog || got.Composer || got.ComposerEmpty {
			t.Errorf("%+v", got)
		}
		// The same text high up in the composer is not in the bottom rows.
		r[last-3] = "  line"
		r[last-21] = "  Press enter to confirm or esc to cancel"
		s.Text = strings.Join(r, "\n")
		if got := rec.Read(s); got.Dialog || !got.Composer {
			t.Errorf("%+v", got)
		}
	})

}

// TestDialogAfterPasteStaysDialog: the dumps taken after the fence pasted into
// an open dialog still read as a dialog, with no composer and nothing held.
func TestDialogAfterPasteStaysDialog(t *testing.T) {
	for _, c := range [][2]string{{"claude", "dialog-write-after-paste"}, {"codex", "dialog-command-after-paste"}} {
		l := fixtureNamed(t, c[0], c[1])
		got := mustFor(t, c[0]).Read(l.snap())
		if !got.Known || !got.Dialog || got.Composer || got.ComposerEmpty || got.CursorInComposer || got.Holds("ataniq") {
			t.Errorf("%s: %+v", c[0], got)
		}
	}
}

// TestKnownFalseKeepsOnlyNotes is checked over every unknown fixture.
func TestKnownFalseKeepsOnlyNotes(t *testing.T) {
	n := 0
	for _, l := range loadAll(t) {
		got := recogniserFor(t, l).Read(l.snap())
		if got.Known {
			continue
		}
		n++
		got.Notes = nil
		if !reflect.DeepEqual(got, Reading{}) {
			t.Errorf("%s/%s: %+v", l.runtime, l.name, got)
		}
	}
	if n == 0 {
		t.Fatal("no unknown fixture")
	}
}

// TestClaude325ReadingsUnchanged holds the reading of every recorded screen of
// claude 2.1.325, with the cursor as recorded and with its flag flipped, to
// values written down before another version had a grammar.
func TestClaude325ReadingsUnchanged(t *testing.T) {
	// The composer text with the flag flipped, where it is not the recorded
	// one: a hint is text once the cursor on it is hidden.
	flippedText := map[string]string{
		"idle-ghost-suggestion": "Reply with the numbers 1 to 80, one per line, nothing else",
		"idle-hint-manual":      `Try "edit <filepath> to..."`,
		"start-hint-auto":       `Try "edit <filepath> to..."`,
	}
	n := 0
	for _, l := range loadAll(t) {
		if l.runtime != "claude" || l.version != "2.1.325" {
			continue
		}
		n++
		rec := recogniserFor(t, l)
		s, want := l.snap(), normalise(l.fix.Want)
		if got := normalise(toWant(withoutEnd(rec.Read(s)))); !reflect.DeepEqual(got, want) {
			t.Errorf("%s as recorded:\n got  %+v\n want %+v", l.name, got, want)
		}
		// Hidden, a composer loses its cursor and its emptiness. Visible, a
		// dialog, recorded with a hidden cursor, is the same dialog. Nothing
		// else changes.
		s.CursorHidden = !s.CursorHidden
		want.CursorInComposer, want.ComposerEmpty, want.Placeholder = false, false, false
		if text, ok := flippedText[l.name]; ok {
			want.ComposerText = text
		}
		if got := normalise(toWant(withoutEnd(rec.Read(s)))); !reflect.DeepEqual(got, want) {
			t.Errorf("%s with the cursor flag flipped:\n got  %+v\n want %+v", l.name, got, want)
		}
	}
	if n != 24 {
		t.Errorf("%d recorded screens, want 24", n)
	}
}

// TestAcceptEditsFixtures: the screens of claude 2.1.351 that were recorded from
// a managed lead with a hidden cursor are these nine, each a blank composer under
// an accept-edits footer. The cursor keeps every one of them from reading as
// empty. The ones with a visible cursor are in TestVisibleFixtures351, the ones
// recorded offline in TestOfflineFixtures351.
func TestAcceptEditsFixtures(t *testing.T) {
	base := Reading{Known: true, Composer: true, Mode: "acceptEdits"}
	working, background := base, base
	working.Working = true
	background.Working, background.BackgroundTask = true, true
	want := map[string]Reading{
		"accept-start":              working,
		"accept-idle-after-turn":    base,
		"accept-rest-minutes":       base,
		"accept-working":            working,
		"accept-background-running": background,
		"accept-refused-tool":       working,
		"accept-question-attempt":   working,
		"accept-plan-attempt":       working,
		"accept-continue-start":     working,
	}
	for _, l := range loadAll(t) {
		if l.runtime != "claude" || l.version != "2.1.351" || strings.HasPrefix(l.name, "offline-") || strings.HasPrefix(l.name, "visible-") {
			continue
		}
		w, ok := want[l.name]
		if !ok {
			t.Errorf("%s: not one of the nine recorded screens", l.name)
			continue
		}
		delete(want, l.name)
		if !l.fix.CursorHidden {
			t.Errorf("%s: recorded with a visible cursor", l.name)
		}
		if got := withoutEnd(recogniserFor(t, l).Read(l.snap())); !reflect.DeepEqual(got, w) {
			t.Errorf("%s:\n got  %+v\n want %+v", l.name, got, w)
		}
	}
	for name := range want {
		t.Errorf("no fixture %s", name)
	}
}

// TestVisibleFixtures351: the screens of claude 2.1.351 that were recorded from a
// managed lead with a visible cursor are these eleven, each an empty composer under
// an accept-edits footer. Two of them are at rest. Only a shell count in the footer
// says that a background task runs: the footer that names /tasks is there after the
// agent has ended too.
func TestVisibleFixtures351(t *testing.T) {
	rest := Reading{Known: true, Composer: true, ComposerEmpty: true, CursorInComposer: true, Mode: "acceptEdits"}
	working, background := rest, rest
	working.Working = true
	background.Working, background.BackgroundTask = true, true
	want := map[string]Reading{
		"visible-rest-long-turn":       rest,
		"visible-rest-interrupted":     rest,
		"visible-shell-open":           background,
		"visible-working-long":         working,
		"visible-working-old-finished": working,
		"visible-working-star":         working,
		"visible-shell-closed":         working,
		"visible-agent-started":        working,
		"visible-agent-ended":          working,
		"visible-agent-gone":           working,
		"visible-refused-command":      working,
	}
	for _, l := range loadAll(t) {
		if !strings.HasPrefix(l.name, "visible-") {
			continue
		}
		w, ok := want[l.name]
		if !ok || l.runtime != "claude" || l.version != "2.1.351" {
			t.Errorf("%s %s %s: not one of the eleven recorded screens", l.runtime, l.version, l.name)
			continue
		}
		delete(want, l.name)
		if l.fix.CursorHidden {
			t.Errorf("%s: recorded with a hidden cursor", l.name)
		}
		if got := withoutEnd(recogniserFor(t, l).Read(l.snap())); !reflect.DeepEqual(got, w) {
			t.Errorf("%s:\n got  %+v\n want %+v", l.name, got, w)
		}
	}
	for name := range want {
		t.Errorf("no fixture %s", name)
	}
}

// TestFootersArePerVersion: a mode line that only one version of claude was
// recorded with is unknown to the other, and 2.1.351 takes nothing but its
// recorded lines. The paste footer was recorded with both, and both take it only
// with the marker in the composer.
func TestFootersArePerVersion(t *testing.T) {
	read := func(version, footer string) Reading {
		t.Helper()
		rec, ok := For("claude", version)
		if !ok {
			t.Fatalf("no recogniser for claude %s", version)
		}
		return rec.Read(claudeScreen([]string{"❯ "}, footer))
	}
	const paste = "  paste again to expand"

	// The footers of the recorded composers, by version.
	recorded := map[string]map[string]bool{"2.1.325": {}, "2.1.351": {}}
	for _, l := range loadAll(t) {
		if l.runtime == "claude" && l.fix.Want.Composer {
			r := rows(l.text)
			recorded[l.version][r[len(r)-1]] = true
		}
	}
	for version, footers := range recorded {
		rec, _ := For("claude", version)
		with := rec.Read(claudeScreen([]string{"❯ [Pasted text #1 +20 lines]"}, paste))
		if !footers[paste] || !with.Known || !with.StateHidden || with.Mode != "" || read(version, paste).Known {
			t.Errorf("%s: paste footer recorded %v, with the marker %+v, without %+v", version, footers[paste], with, read(version, paste))
		}
		delete(footers, paste)
	}
	// Footers the parts of 2.1.325 make, which no screen of it shows whole.
	for _, f := range []string{
		"  ⏸ manual mode on · 2 shells · ↓ to manage",
		"  ⏸ manual mode on · 1 shell · esc to interrupt · ↓ to manage",
		"  ⏵⏵ auto mode on (shift+tab to cycle)",
		"  ⏵⏵ auto mode on (shift+tab to cycle) · esc to interrupt",
	} {
		recorded["2.1.325"][f] = true
	}
	for version, other := range map[string]string{"2.1.325": "2.1.351", "2.1.351": "2.1.325"} {
		if len(recorded[version]) < 4 {
			t.Errorf("%s: only %d footers", version, len(recorded[version]))
		}
		for f := range recorded[version] {
			if recorded[other][f] {
				t.Errorf("footer %q was recorded with both versions", f)
			}
			if got := read(version, f); !got.Known {
				t.Errorf("%s: its own footer %q: %+v", version, f, got)
			}
			if got := read(other, f); got.Known {
				t.Errorf("%s: footer %q of %s: %+v", other, f, version, got)
			}
		}
	}

	for _, f := range []string{
		// An extra part.
		"  ⏵⏵ accept edits on (shift+tab to cycle) · ← for agents · ? for shortcuts",
		"  ⏵⏵ accept edits on (shift+tab to cycle) · ? for shortcuts",
		"  ⏵⏵ accept edits on (shift+tab to cycle) · 1 shell",
		"  ⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt · ? for shortcuts",
		"  ⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt · ← for agents · ↓ to manage",
		"  ⏵⏵ accept edits on (shift+tab to cycle) · 1 shell · esc to interrupt · ↓ to manage",
		"  ⏵⏵ accept edits on · 1 shell · esc to interrupt · ↓ to manage · ← for agents",
		// Another order.
		"  ⏵⏵ accept edits on (shift+tab to cycle) · ← for agents · esc to interrupt",
		"  ⏵⏵ accept edits on · esc to interrupt · 1 shell · ↓ to manage",
		"  ⏵⏵ accept edits on · 1 shell · ↓ to manage · esc to interrupt",
		"  ⏵⏵ accept edits on · 1 shell · ← for agents · esc to interrupt · ↓ to manage",
		"  ⏵⏵ accept edits on · esc to interrupt · 1 shell · ← for agents · ↓ to manage",
		"  ⏵⏵ accept edits on · esc to interrupt · /tasks to see subagents",
		"  esc to interrupt · ⏵⏵ accept edits on (shift+tab to cycle)",
		// Another number of blanks.
		"   ⏵⏵ accept edits on (shift+tab to cycle)",
		" ⏵⏵ accept edits on (shift+tab to cycle)",
		"⏵⏵ accept edits on (shift+tab to cycle)",
		"  ⏵⏵  accept edits on (shift+tab to cycle)",
		"  ⏵⏵ accept edits on  (shift+tab to cycle)",
		"  ⏵⏵ accept edits on (shift+tab to cycle) ·  esc to interrupt",
		"  ⏵⏵ accept edits on\u00a0(shift+tab to cycle)",
		// A missing hint.
		"  ⏵⏵ accept edits on",
		"  ⏵⏵ accept edits on · esc to interrupt",
		"  ⏵⏵ accept edits on · 1 shell",
		"  ⏵⏵ accept edits on · 1 shell · ↓ to manage",
		"  ⏵⏵ accept edits on · 1 shell · esc to interrupt",
		"  ⏵⏵ accept edits on · 1 shell · ← for agents · ↓ to manage",
		"  ⏵⏵ accept edits on · /tasks to see subagents",
		"  ⏵⏵ accept edits on · esc to interrupt · ↓ to manage",
		// Another count.
		"  ⏵⏵ accept edits on · 2 shells · esc to interrupt · ↓ to manage",
		"  ⏵⏵ accept edits on · 2 shells · esc to interrupt · ← for agents · ↓ to manage",
		"  ⏵⏵ accept edits on · 2 shells · /tasks to see subagents · esc to interrupt",
		"  ⏵⏵ accept edits on · 0 shells · esc to interrupt · ↓ to manage",
		"  ⏵⏵ accept edits on · 1 shells · esc to interrupt · ↓ to manage",
		// Other words.
		"  ⏵⏵ Accept edits on (shift+tab to cycle)",
		"  ⏵⏵ accept edits on (shift+tab to cycle",
		"  ⏸ accept edits on (shift+tab to cycle)",
		"  ⏸ plan mode on (shift+tab to cycle)",
		// Recorded offline, and left unknown.
		"  ⏸ plan mode on (shift+tab to cycle) · ← for agents",
		"  ⏸ manual mode on · ? for shortcuts · ← for agents",
		"  ctrl+c again to exit",
	} {
		if got := read("2.1.351", f); got.Known || len(got.Notes) == 0 {
			t.Errorf("2.1.351: footer %q: %+v", f, got)
		}
		if strings.Contains(f, "ccept edits") {
			if got := read("2.1.325", f); got.Known {
				t.Errorf("2.1.325: footer %q: %+v", f, got)
			}
		}
	}
}

// TestComposer351: the composers of claude 2.1.351, built from the recorded
// screen after a turn with the cursor visible: which are empty, which hold
// something, and which of them hide the state.
func TestComposer351(t *testing.T) {
	l := fixtureNamed(t, "claude", "accept-idle-after-turn")
	rec := recogniserFor(t, l)
	const row = 21
	build := func(foot string, box ...string) Snapshot {
		r := rows(l.text)
		if !strings.HasPrefix(r[row], "❯") || len(r) != row+3 {
			t.Fatalf("the composer is not on row %d of %d", row, len(r))
		}
		if foot == "" {
			foot = r[row+2]
		}
		// The box grows upwards, over the transcript.
		mut := append([]string(nil), r[len(box)-1:row]...)
		mut = append(mut, box...)
		mut = append(mut, r[row+1], foot)
		s := l.fix.snapshot(join(mut))
		s.CursorHidden = false
		s.CursorY = row + 1 - len(box)
		return s
	}
	at := func(s Snapshot, x int) Snapshot { s.CursorX = x; return s }
	hide := func(s Snapshot) Snapshot { s.CursorHidden = true; return s }
	above := func(s Snapshot) Snapshot { s.CursorY = 0; return s }
	faint := func(s Snapshot, from, to int) Snapshot {
		s.Faint = []Span{{Row: s.CursorY, From: from, To: to}}
		return s
	}
	const (
		paste   = "  paste again to expand"
		agents  = "  ⏵⏵ accept edits on (shift+tab to cycle) · ← for agents"
		working = "  ⏵⏵ accept edits on (shift+tab to cycle) · esc to interrupt"
		shell   = "  ⏵⏵ accept edits on · 1 shell · esc to interrupt · ↓ to manage"
		marker  = "❯ [Pasted text #1 +20 lines]"
		hint    = `❯ Try "edit <filepath> to..."`
	)

	want := Reading{Known: true, Composer: true, ComposerEmpty: true, CursorInComposer: true, Mode: "acceptEdits"}
	for _, blank := range []string{"❯\u00a0", "❯ ", "❯", "❯" + strings.Repeat(" ", 79)} {
		if got := withoutEnd(rec.Read(build("", blank))); !reflect.DeepEqual(got, want) {
			t.Fatalf("composer %q: %+v, want %+v", blank, got, want)
		}
	}
	want.Placeholder = true
	if got := withoutEnd(rec.Read(faint(build("", hint), 2, len([]rune(hint))))); !reflect.DeepEqual(got, want) {
		t.Errorf("a faint hint: %+v, want %+v", got, want)
	}

	// The agents hint is known over a composer that holds nothing, or that shows
	// nothing: with the cursor hidden, the recorded blank rows say no more.
	want.Placeholder = false
	if got := withoutEnd(rec.Read(build(agents, "❯ "))); !reflect.DeepEqual(got, want) {
		t.Errorf("the agents hint: %+v, want %+v", got, want)
	}
	if got := rec.Read(hide(build(agents, "❯ "))); !got.Known || got.ComposerEmpty || got.StateHidden {
		t.Errorf("the agents hint, cursor hidden: %+v", got)
	}

	for name, c := range map[string]struct {
		s       Snapshot
		text    string
		hidden  bool
		working bool
	}{
		// Blanks with the cursor moved were typed.
		"blanks, column 0":  {s: at(build("", "❯     "), 0), hidden: true},
		"blanks, column 1":  {s: at(build("", "❯     "), 1), hidden: true},
		"blanks, column 3":  {s: at(build("", "❯     "), 3), hidden: true},
		"blanks, column 79": {s: at(build("", "❯     "), 79), hidden: true},
		"two blank rows":    {s: build("", "❯ ", "  "), hidden: true},
		// Without the cursor on the row nothing says that blanks were typed.
		"blank, cursor above":  {s: above(build("", "❯ "))},
		"blank, cursor hidden": {s: hide(build("", "❯ "))},

		"text":                      {s: at(build("", "❯ hello"), 7), text: "hello", hidden: true},
		"text, cursor at its start": {s: build("", "❯ hello"), text: "hello", hidden: true},
		"text, cursor hidden":       {s: hide(build("", "❯ hello")), text: "hello", hidden: true},
		"text, cursor above":        {s: above(build("", "❯ hello")), text: "hello", hidden: true},
		"text far to the right":     {s: build("", "❯ "+strings.Repeat(" ", 70)+"x"), text: strings.Repeat(" ", 70) + "x", hidden: true},
		"two rows":                  {s: at(build("", "❯ one", "  two"), 5), text: "one\ntwo", hidden: true},
		"a blank row and text":      {s: build("", "❯ ", "  two"), text: "\ntwo", hidden: true},
		"a hint, no style":          {s: build("", hint), text: hint[len("❯ "):], hidden: true},
		"the marker":                {s: at(build("", marker), 28), text: marker[len("❯ "):], hidden: true},
		"the marker, paste footer":  {s: at(build(paste, marker), 28), text: marker[len("❯ "):], hidden: true},
		// Only the second row says that the composer holds something.
		"two blank rows, cursor hidden":   {s: hide(build("", "❯ ", "  ")), hidden: true},
		"two blank rows, cursor above":    {s: above(build("", "❯ ", "  ")), hidden: true},
		"three blank rows, cursor hidden": {s: hide(build("", "❯ ", "  ", "")), hidden: true},
		// Not recorded: a footer that shows the state is still read.
		"text, working footer": {s: at(build(working, "❯ hello"), 7), text: "hello", working: true},
		"text, shell footer":   {s: at(build(shell, "❯ hello"), 7), text: "hello", working: true},
	} {
		got := rec.Read(c.s)
		if !got.Known || got.ComposerEmpty || got.ComposerText != c.text || got.StateHidden != c.hidden || got.Working != c.working {
			t.Errorf("%s: %+v", name, got)
		}
		if (len(got.Notes) == 1) != c.hidden {
			t.Errorf("%s: notes %q", name, got.Notes)
		}
	}

	for name, s := range map[string]Snapshot{
		"the paste footer, blank": build(paste, "❯ "),
		"the paste footer, text":  at(build(paste, "❯ hello"), 7),
		"the exit notice":         build("  ctrl+c again to exit", "❯ "),
		"text under a notice":     at(build("  ctrl+c again to exit", "❯ hello"), 7),
		// The agents hint leaves the footer with the first character.
		"the agents hint, text":           at(build(agents, "❯ hello"), 7),
		"the agents hint, typed blanks":   at(build(agents, "❯     "), 5),
		"the agents hint, two blank rows": hide(build(agents, "❯ ", "  ")),
		"the agents hint, the marker":     at(build(agents, marker), 28),
	} {
		if got := rec.Read(s); got.Known || got.ComposerEmpty || len(got.Notes) != 1 {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// TestHoldsOnly: a text with nothing beside it, whatever its blanks, and one
// marker with nothing beside it.
func TestHoldsOnly(t *testing.T) {
	const text = "[ataniq-msg id=m1 from=ataniq kind=note]\nthe body"
	for _, c := range []struct {
		composer     string
		only, marker bool
	}{
		{text, true, false},
		{"  [ataniq-msg id=m1 from=ataniq\nkind=note] the\nbo\ndy\u00a0 ", true, false},
		{"x" + text, false, false},
		{text + "x", false, false},
		{text[:len(text)-1], false, false},
		{"", false, false},
		{"[Pasted text #1 +20 lines]", false, true},
		{" [Pasted text #12 +1 line] \n", false, true},
		{"[Pasted text #2]", false, true},
		{"[Pasted Content 5000 chars]", false, true},
		{"[Pasted text #1 +20 lines][Pasted text #2]", false, false},
		{"[Pasted text #1 +20 lines]\n[Pasted text #2]", false, false},
		{"kept words [Pasted text #1 +60 lines]", false, false},
		{"[Pasted text #1 +60 lines]kept words", false, false},
		{"[Pasted text #1 +60 pages]", false, false},
		{"[Pasted text #]", false, false},
	} {
		r := Reading{Known: true, Composer: true, ComposerText: c.composer, PastedMarker: strings.Contains(c.composer, "[Pasted ")}
		if r.HoldsOnly(text) != c.only || r.HoldsOnlyMarker() != c.marker {
			t.Errorf("composer %q: HoldsOnly %t, HoldsOnlyMarker %t", c.composer, r.HoldsOnly(text), r.HoldsOnlyMarker())
		}
		r.Composer = false
		if r.HoldsOnly(text) || r.HoldsOnlyMarker() {
			t.Errorf("no composer, %q: held", c.composer)
		}
	}
	if (Reading{Composer: true}).HoldsOnly(" \n") {
		t.Error("a text of blanks is held")
	}
	// On the recorded screens: every marker the fence could see alone, and none
	// that stands beside typed or pasted text.
	alone := map[string]bool{"offline-paste-collapsed": true, "offline-working-paste-collapsed": true, "offline-marker-back": true}
	for _, l := range loadAll(t) {
		if r := recogniserFor(t, l).Read(l.snap()); r.HoldsOnlyMarker() != alone[l.name] {
			t.Errorf("%s %s: HoldsOnlyMarker %t for %q", l.version, l.name, r.HoldsOnlyMarker(), r.ComposerText)
		}
	}
}

// TestWorkingLine351: the last block above the composer that starts at the first
// column with a turning sign means that the client works, whatever the composer
// holds and the footer says. Only the finished line in its two recorded forms does
// not: after seconds, and after minutes and seconds. A sign further up counts only
// over a composer that holds something (TestWorkingLineAnywhere351).
func TestWorkingLine351(t *testing.T) {
	l := fixtureNamed(t, "claude", "accept-idle-after-turn")
	rec := recogniserFor(t, l)
	base := rows(l.text)
	const upper, finished = 20, "✻ Baked for 31s · done 11:17 AM"
	if base[18] != finished || base[21][:len("❯")] != "❯" {
		t.Fatalf("rows 18 and 21 are %q and %q", base[18], base[21])
	}
	// build puts the block directly above the upper rule, over the recorded
	// transcript, whose own finished line is gone.
	build := func(composer string, block ...string) Snapshot {
		r := append([]string(nil), base...)
		r[18] = ""
		copy(r[upper-len(block):], block)
		r[21] = composer
		s := l.fix.snapshot(join(r))
		s.CursorHidden, s.CursorY, s.CursorX = false, 21, len([]rune(composer))
		return s
	}
	const (
		verb  = " Marinating… (12s · ↓ 775 tokens)"
		tip   = "  ⎿  Tip: a hint below the line"
		retry = "✻ Connection refused — a firewall or proxy may be blocking it (ECONNREFUSED) ·"
		again = "  retrying in 1s · attempt 3/10"
	)
	edge := strings.Repeat(" ", 60) + "◐ medium · /effort"
	menu := []string{"    + notes.txt", "    + docs/notes-two.txt"}

	type test struct {
		block   []string
		working bool
	}
	cases := map[string]test{
		"wrapped":                     {[]string{retry, again, ""}, true},
		"wrapped, a hint at the edge": {[]string{retry, again, edge}, true},
		"a tip below":                 {[]string{"✻" + verb, tip, ""}, true},
		"blank rows below":            {[]string{"✶" + verb, "", "", ""}, true},
		"at the rule":                 {[]string{"✶" + verb}, true},
		"text above it":               {[]string{"● Some text.", "", "✽" + verb, ""}, true},
		"text directly above it":      {[]string{"● Some text.", "✽" + verb, ""}, true},
		"under a menu":                {append([]string{"✽" + verb, ""}, menu...), true},
		"wrapped, under a menu":       {append([]string{retry, again, ""}, menu...), true},

		// The finished line, by its shape.
		"finished":                 {[]string{finished, ""}, false},
		"finished, a hint":         {[]string{finished, edge}, false},
		"finished, another verb":   {[]string{"✻ Sautéed for 2s · done 1:31 PM", ""}, false},
		"finished, under a menu":   {append([]string{finished, ""}, menu...), false},
		"finished, another sign":   {[]string{"✽ Baked for 31s · done 11:17 AM", ""}, true},
		"finished, no time":        {[]string{"✻ Baked for 31s", ""}, true},
		"finished, two verbs":      {[]string{"✻ Baked it for 31s · done 11:17 AM", ""}, true},
		"finished, minutes":        {[]string{"✻ Baked for 1m 3s · done 11:17 AM", ""}, false},
		"finished, 59 minutes":     {[]string{"✻ Baked for 59m 59s · done 2:32 PM", ""}, false},
		"finished, 0 minutes":      {[]string{"✻ Baked for 0m 31s · done 11:17 AM", ""}, true},
		"finished, a leading zero": {[]string{"✻ Baked for 01m 3s · done 11:17 AM", ""}, true},
		"finished, 60 minutes":     {[]string{"✻ Baked for 60m 3s · done 11:17 AM", ""}, true},
		"finished, minutes alone":  {[]string{"✻ Baked for 2m · done 11:17 AM", ""}, true},
		"finished, two blanks":     {[]string{"✻ Baked for 1m  3s · done 11:17 AM", ""}, true},
		"finished, no blank":       {[]string{"✻ Baked for 1m3s · done 11:17 AM", ""}, true},
		"finished, an hour":        {[]string{"✻ Baked for 1h 2m 3s · done 11:17 AM", ""}, true},
		"finished, a weekday":      {[]string{"✻ Sautéed for 1m 47s · done Thursday 11:43 AM", ""}, true},
		"minutes, another sign":    {[]string{"✽ Baked for 1m 3s · done 11:17 AM", ""}, true},
		"minutes, the sign *":      {[]string{"* Baked for 1m 3s · done 11:17 AM", ""}, true},
		"minutes, more behind it":  {[]string{"✻ Baked for 1m 3s · done 11:17 AM · more", ""}, true},
		"finished, 24 hours":       {[]string{"✻ Baked for 31s · done 23:17", ""}, true},
		"minutes, 24 hours":        {[]string{"✻ Baked for 1m 3s · done 23:17", ""}, true},
		"finished, more behind it": {[]string{finished + " · more", ""}, true},
		"finished, a row below":    {[]string{finished, tip, ""}, true},

		// Over an empty composer the last block is read and no other.
		"nothing above":             {[]string{"", "", ""}, false},
		"text":                      {[]string{"● Some text.", ""}, false},
		"text after a sign":         {[]string{"✽" + verb, "", "● Some text.", ""}, false},
		"text after a list":         {[]string{"· one", "· two", "", "● Some text.", ""}, false},
		"a list in the text":        {[]string{"● Some text:", "  · one", "  ✻ two", ""}, false},
		"a list in a later block":   {[]string{"● Some text:", "", "  · one", "  · two", ""}, false},
		"a sign inside a row":       {[]string{"● one · two ✻ three", ""}, false},
		"an error line":             {[]string{"∷ API Error: Connection refused", ""}, false},
		"a menu under text":         {append([]string{"● Some text.", ""}, menu...), false},
		"a menu, a sign further up": {append([]string{"✽" + verb, "", "● Some text.", ""}, menu...), false},
		"a sign that is not known":  {[]string{"+" + verb, ""}, false},
		"a sign after one blank":    {[]string{" ✻" + verb, ""}, false},
		// What remains: such a list as the last block reads as working, until
		// anything is printed below it.
		"a list at the first column": {[]string{"● Some text.", "", "· one", "· two", ""}, true},
	}
	for _, sign := range claudeSigns {
		cases["the sign "+string(sign)] = test{[]string{string(sign) + verb, ""}, true}
		cases["the sign alone "+string(sign)] = test{[]string{string(sign), ""}, true}
	}
	further := map[string]bool{"text after a sign": true, "text after a list": true, "a menu, a sign further up": true}
	for name, c := range cases {
		for _, composer := range []string{"❯ ", "❯ hello", "❯    "} {
			got := rec.Read(build(composer, c.block...))
			want := c.working || further[name] && composer != "❯ "
			if !got.Known || got.Working != want || got.ComposerEmpty != (composer == "❯ ") || got.StateHidden == got.ComposerEmpty {
				t.Errorf("%s, composer %q: %+v, want Working %v", name, composer, got, want)
			}
		}
	}

	// A sign inside the composer is not above it, and a composer at the top of
	// the screen has nothing above it.
	if got := rec.Read(build("❯ ✻ hello", "", "")); !got.Known || got.Working {
		t.Errorf("a sign in the composer: %+v", got)
	}
	s := build("❯ hello")
	r := append([]string{base[20], "❯ hello"}, make([]string, 20)...)
	for i := range r[2:] {
		r[2+i] = "  more"
	}
	s.Text = join(append(r, base[22], base[23]))
	if got := rec.Read(s); !got.Known || got.Working || !got.StateHidden {
		t.Errorf("a composer up to the top row: %+v", got)
	}

	// Every recorded screen of the version, with the footer that says nothing:
	// the line alone tells the working ones from the others.
	const rest = "  ⏵⏵ accept edits on (shift+tab to cycle)"
	lines := []string{"Marinating…", "Hullaballooing…", "Manifesting…", "Working…", "retrying in"}
	seen := 0
	for _, l := range loadAll(t) {
		if l.runtime != "claude" || l.version != "2.1.351" {
			continue
		}
		rec := recogniserFor(t, l)
		before := rec.Read(l.snap())
		if !before.Known {
			continue
		}
		r := rows(l.text)
		if slices.ContainsFunc(lines, func(line string) bool { return strings.Contains(l.text, line) }) {
			seen++
			if !before.Working {
				t.Errorf("%s: a client that works: %+v", l.name, before)
			}
		} else if before.Working {
			t.Errorf("%s: a client at rest: %+v", l.name, before)
		}
		if before.PastedMarker {
			continue
		}
		r[len(r)-1] = rest
		s := l.snap()
		s.Text = join(r)
		if got := rec.Read(s); !got.Known || got.Working != before.Working {
			t.Errorf("%s with the resting footer: %+v, want Working %v", l.name, got, before.Working)
		}
	}
	if seen != 23 {
		t.Errorf("%d recorded screens of a client that works, want 23", seen)
	}

	// 2.1.325 does not read the line: its footer shows the state.
	old := fixtureNamed(t, "claude", "idle-after-turn")
	r = rows(old.text)
	for i := len(r) - 1; i > 0; i-- {
		if strings.HasPrefix(r[i], "✻ ") {
			r[i] = "✻" + verb
			break
		}
	}
	if s := old.snap(); join(r) == s.Text {
		t.Error("idle-after-turn has no finished line")
	} else if s.Text = join(r); recogniserFor(t, old).Read(s).Working {
		t.Error("2.1.325 reads the line above the composer")
	}
}

// lastBlockWorks is the reading of the working line as it was before a sign further
// up counted: the last block above the composer and nothing else, whatever the
// composer holds. It is kept apart from the code on purpose, so that a change
// there cannot change what the code is compared with.
func lastBlockWorks(r []string, upper, cols int) bool {
	finished := regexp.MustCompile(`^✻ \pL+ for (?:(?:[1-9]|[1-5][0-9])m )?[0-9]+s · done [0-9]{1,2}:[0-9]{2} [AP]M$`)
	indent := func(i int) int { return len(r[i]) - len(strings.TrimLeft(r[i], " ")) }
	gap := func(i int) bool { return strings.TrimSpace(r[i]) == "" || indent(i) >= cols/2 }
	top := func(i int) int {
		for i > 0 && indent(i) > 0 && !gap(i-1) {
			i--
		}
		return i
	}
	i := upper - 1
	if i >= 0 && !gap(i) && indent(top(i)) > 0 {
		i = top(i) - 1
	}
	for i >= 0 && gap(i) {
		i--
	}
	if i < 0 {
		return false
	}
	first := strings.TrimRightFunc(r[top(i)], unicode.IsSpace)
	return strings.ContainsAny(first[:1], "*") || slices.ContainsFunc([]string{"·", "✢", "✳", "✶", "✻", "✽"}, func(s string) bool {
		return strings.HasPrefix(first, s)
	}) && (top(i) != i || !finished.MatchString(first))
}

// upperRule returns the row of the composer's upper rule.
func upperRule(t *testing.T, r []string) int {
	t.Helper()
	for i := len(r) - 3; i >= 0; i-- {
		if r[i] != "" && strings.Trim(r[i], "─") == "" {
			return i
		}
	}
	t.Fatal("no upper rule")
	return 0
}

// TestWorkingLineAnywhere351: over a composer that holds something, a row of the
// bottom window that starts at the first column with a turning sign means that the
// client works, also with other rows printed below it. The footer hides the state
// there, and an Enter may follow. A finished line is no such row, with a weekday
// before the clock neither. Over an empty composer the last block alone is read.
func TestWorkingLineAnywhere351(t *testing.T) {
	const (
		verb    = " Manifesting… (12s · ↓ 775 tokens)"
		tip     = "  ⎿  Tip: a hint below the line"
		weekday = "✻ Sautéed for 1m 47s · done Thursday 11:43 AM"
	)
	if !strings.Contains(fixtureNamed(t, "claude", "visible-working-old-finished").text, "\n"+weekday+"\n") {
		t.Fatal("the line with a weekday is not the recorded one")
	}
	tool := []string{"", "● Running ./check.sh", ""}
	indented := []string{"", "  Checking the tree", "  ⎿  three files", ""}
	below := func(rows []string, line ...string) []string { return append(line, rows...) }

	l := fixtureNamed(t, "claude", "visible-rest-interrupted")
	rec := recogniserFor(t, l)
	base := rows(l.text)
	upper := upperRule(t, base)
	for i := range base[:upper] {
		base[i] = ""
	}
	type composer struct{ row, footer string }
	const rest = "  ⏵⏵ accept edits on (shift+tab to cycle)"
	empty := composer{"❯ ", rest}
	filled := []composer{{"❯ hello", rest}, {"❯    ", rest}, {"❯ [Pasted text #1 +5 lines]", "  paste again to expand"}}
	// build puts the rows directly above the upper rule, over an empty transcript.
	build := func(c composer, above []string) Snapshot {
		r := append([]string(nil), base...)
		copy(r[upper-len(above):], above)
		r[upper+1], r[len(r)-1] = c.row, c.footer
		s := l.snap()
		s.Text, s.CursorHidden, s.CursorY, s.CursorX = join(r), false, upper+1, len([]rune(c.row))
		return s
	}
	check := func(name string, above []string, overEmpty, overFilled bool) {
		t.Helper()
		if got := rec.Read(build(empty, above)); !got.Known || !got.ComposerEmpty || got.Working != overEmpty {
			t.Errorf("%s, empty composer: %+v, want Working %v", name, got, overEmpty)
		}
		for _, c := range filled {
			if got := rec.Read(build(c, above)); !got.Known || !got.StateHidden || got.Working != overFilled {
				t.Errorf("%s, composer %q: %+v, want Working %v", name, c.row, got, overFilled)
			}
		}
	}

	layouts := map[string][]string{"a tool line below": tool, "an indented block below": indented}
	for layout, rows := range layouts {
		for _, sign := range claudeSigns {
			name := layout + ", the sign " + string(sign)
			for form, line := range map[string][]string{
				"":            {string(sign) + verb},
				", a tip":     {string(sign) + verb, tip},
				", alone":     {string(sign)},
				", no clock":  {string(sign) + " Baked for 31s"},
				", hours":     {string(sign) + " Baked for 1h 2m 3s · done 11:17 AM"},
				", more":      {string(sign) + " Baked for 31s · done 11:17 AM · 1 shell still running"},
				", 24 hours":  {string(sign) + " Baked for 31s · done Thursday 23:17"},
				", other day": {string(sign) + " Baked for 31s · done Thu 11:17 AM"},
				", a date":    {string(sign) + " Baked for 31s · done Yesterday 11:17 AM"},
			} {
				check(name+form, below(rows, line...), false, true)
			}
			// Finished, but behind another sign.
			for _, line := range []string{" Baked for 31s · done 11:17 AM", " Baked for 31s · done Thursday 11:17 AM"} {
				check(name+line, below(rows, string(sign)+line), false, sign != '✻')
			}
		}
		for _, line := range []string{
			"✻ Baked for 31s · done 11:17 AM", "✻ Cogitated for 10m 53s · done 2:32 PM", weekday,
			"✻ Baked for 31s · done Monday 11:17 AM", "✻ Baked for 31s · done Tuesday 11:17 AM",
			"✻ Baked for 31s · done Wednesday 11:17 AM", "✻ Baked for 31s · done Friday 11:17 AM",
			"✻ Baked for 31s · done Saturday 11:17 AM", "✻ Baked for 31s · done Sunday 11:17 AM",
		} {
			check(layout+", "+line, below(rows, line), false, false)
			check(layout+", a row below, "+line, below(rows, line, tip), false, true)
			// A finished line hides no working one, above it or below it.
			check(layout+", two lines, "+line, below(rows, "*"+verb, "", line), false, true)
			check(layout+", two lines, "+line, below(rows, line, "", "*"+verb), false, true)
		}
		check(layout+", a sign after a blank", below(rows, " ✽"+verb), false, false)
		check(layout+", a sign in a list", below(rows, "● Some text:", "  · one", "  ✻ two"), false, false)
		check(layout+", a sign in a row", below(rows, "● one · two ✻ three"), false, false)
	}
	// As the last block the line with a weekday goes on to count as working.
	check("a weekday, last", []string{weekday, ""}, true, true)

	// The bottom window: its first row counts, the row above it does not.
	first := len(base) - bottomRows
	for i, want := range map[int]bool{first: true, first - 1: false} {
		above := append(make([]string, i), "✽"+verb)
		above = append(above, make([]string, upper-len(above))...)
		above[upper-2] = "● Some text."
		check("the line on row "+strconv.Itoa(i), above, false, want)
	}

	// 2.1.325 does not look for it: its footer shows the state, and no recorded
	// screen of it works over a filled composer.
	old := fixtureNamed(t, "claude", "typed-one-row")
	r := rows(old.text)
	u := upperRule(t, r)
	copy(r[u-4:], below(tool, "✽"+verb))
	s := old.snap()
	s.Text = join(r)
	if got := recogniserFor(t, old).Read(s); !got.Known || got.ComposerText == "" || got.Working {
		t.Errorf("2.1.325 with a sign further up: %+v", got)
	}
}

// TestWorkingLineOnlyBusier compares the reading of claude with the one from before
// a sign further up counted, over every recorded screen of every tested version: as
// recorded, with the cursor flag flipped, with a text in the blank composer, and
// with a tool line below the last block. No screen goes from working to idle. The
// recorded screens read as before. Only with a tool line below it, and only over a
// filled composer, does the line of a client that works count now and not before.
// No other field changes. codex has a reader of its own; its recorded screens are
// held to their written readings here.
func TestWorkingLineOnlyBusier(t *testing.T) {
	const rest = "  ⏵⏵ accept edits on (shift+tab to cycle)"
	screens, busier := 0, map[string][]string{}
	compare := func(l loaded, variant string, s Snapshot) {
		t.Helper()
		got := recogniserFor(t, l).Read(s)
		// The old reading: the footer's, and the last block of the version that
		// has a working line.
		footer := claudeGrammars[l.version]
		reads := !footer.lineUnread
		footer.lineUnread = true
		old := claude{footer}.Read(s)
		if r := rows(s.Text); old.Known && old.Composer && reads {
			old.Working = old.Working || lastBlockWorks(r, upperRule(t, r), s.Cols)
		}
		switch {
		case old.Working && !got.Working:
			t.Errorf("%s %s, %s: working before, idle now: %+v", l.version, l.name, variant, got)
		case got.Working && !old.Working:
			busier[variant] = append(busier[variant], l.name)
		}
		got.Working, got.Notes, old.Working, old.Notes = false, nil, false, nil
		if !reflect.DeepEqual(got, old) {
			t.Errorf("%s %s, %s: more than Working changed:\n now    %+v\n before %+v", l.version, l.name, variant, got, old)
		}
	}
	var works []string
	for _, l := range loadAll(t) {
		screens++
		recorded := recogniserFor(t, l).Read(l.snap())
		if recorded.Working != l.fix.Want.Working {
			t.Errorf("%s %s %s: Working %v, written down as %v", l.runtime, l.version, l.name, recorded.Working, l.fix.Want.Working)
		}
		if l.runtime != "claude" {
			continue
		}
		s := l.snap()
		compare(l, "as recorded", s)
		s.CursorHidden = !s.CursorHidden
		compare(l, "cursor flag flipped", s)
		if !recorded.Composer {
			continue
		}

		r := rows(l.text)
		upper := upperRule(t, r)
		pushed := append(append([]string(nil), r[3:upper]...), "", "● Running ./check.sh", "")
		pushed = append(pushed, r[upper:]...)
		s = l.snap()
		s.Text = join(pushed)
		compare(l, "a tool line below", s)
		if l.version != "2.1.351" {
			continue
		}
		if recorded.Working {
			works = append(works, l.name)
		}
		if recorded.ComposerText != "" {
			continue
		}
		// The blank composer, or its hint, filled.
		for variant, r := range map[string][]string{"filled": r, "filled, a tool line below": pushed} {
			r = append([]string(nil), r...)
			r[upper+1], r[len(r)-1] = "❯ hello", rest
			s = l.snap()
			s.Text, s.Faint, s.CursorHidden, s.CursorX, s.CursorY = join(r), nil, false, len("> hello"), upper+1
			compare(l, variant, s)
		}
	}
	for variant, names := range busier {
		t.Logf("%s: %d screens read as working now and not before: %q", variant, len(names), names)
	}
	for _, variant := range []string{"as recorded", "cursor flag flipped", "filled"} {
		if len(busier[variant]) != 0 {
			t.Errorf("%s: %q read as working now and not before, want none", variant, busier[variant])
		}
	}
	// These are the working screens of 2.1.351, every one: with what its composer
	// held, or with a text put there.
	got := append(append([]string(nil), busier["a tool line below"]...), busier["filled, a tool line below"]...)
	slices.Sort(got)
	slices.Sort(works)
	if got = slices.Compact(got); !slices.Equal(got, works) || len(works) != 23 {
		t.Errorf("with a tool line below, busier:\n got  %q\n want %q", got, works)
	}
	if screens == 0 {
		t.Error("no recorded screen")
	}
}

// TestOfflineFixtures351: the screens of claude 2.1.351 that were recorded
// offline are these, and each reads so. Their cursor is visible.
func TestOfflineFixtures351(t *testing.T) {
	const (
		header = "[ataniq-msg id=sample-1 from=ataniq kind=desk]"
		three  = header + "\nPlease read the notes.\nTell me what comes next."
		row    = "This line is longer than one row of the composer at eighty columns, so that"
		marker = "[Pasted text #1 +5 lines]"

		long1 = "One long line for the test: word00 word01 word02 word03 word04 word05 word06"
		long2 = long1 + "\nword07 word08 word09 word10 word11 word12 word13 word14 word15 word16"
		long3 = long2 + "\nword17 word18 word19 word20 word21 word22 word23 word24 word25 word26 word27"
		long4 = long3 + "\nword28 word29 word30 word31 word32 word33 word34 word35 word36 word37"

		atMenu      = header + "\nPlease look at @no"
		commandMenu = header + "\nPlease run /mod"
	)
	empty := Reading{Known: true, Composer: true, ComposerEmpty: true, CursorInComposer: true, Mode: "acceptEdits"}
	hint, working, workingHint := empty, empty, empty
	hint.Placeholder = true
	working.Working = true
	workingHint.Placeholder, workingHint.Working = true, true
	holds := func(text string) Reading {
		return Reading{Known: true, Composer: true, CursorInComposer: true, Mode: "acceptEdits", ComposerText: text, StateHidden: true}
	}
	pasted := func(text string) Reading {
		return Reading{Known: true, Composer: true, CursorInComposer: true, ComposerText: text, PastedMarker: true, StateHidden: true}
	}
	// The working line above the composer shows that the client works.
	works := func(r Reading) Reading { r.Working = true; return r }
	want := map[string]Reading{
		"idle-empty":          empty,
		"interrupted-cleared": empty,
		// Only the line above the composer shows that the client works.
		"working-blanks-back": working,

		"send-failed":   hint,
		"queued":        workingHint,
		"working-retry": working,

		"blanks":            holds(""),
		"interrupted":       holds("say hello"),
		"paste-one-line":    holds("Please read the notes and tell me what comes next."),
		"paste-three-lines": holds(three),
		"slash-menu":        holds("/"),
		"text":              holds("hello there"),
		"two-rows":          holds(row + "\nthe client has to wrap it onto a second row."),
		"two-rows-cut":      holds(row + "\n."),
		"working-blanks":    works(holds("")),
		"working-paste":     works(holds(three)),
		"working-text":      works(holds("and then say goodbye")),

		"clear-long":   holds(long4 + "\nword38 word39"),
		"clear-long-1": holds(long4),
		"clear-long-2": holds(long3),
		"clear-long-3": holds(long2),
		"clear-long-4": holds(long1),
		"clear-rows-1": holds(header + "\nPlease read the notes."),
		"clear-rows-2": holds(header + "\nPlease read the notes."),
		"clear-rows-3": holds(header),
		"clear-rows-4": holds(header),
		"clear-rows-5": empty,

		"paste-at-menu":      holds(atMenu),
		"paste-command-menu": holds(commandMenu),

		"paste-after-text":        pasted("kept words [Pasted text #1 +60 lines]"),
		"paste-collapsed":         pasted(marker),
		"working-paste-collapsed": works(pasted(marker)),
	}
	// The one marker above the resting footer, which shows the mode.
	back := holds("[Pasted text #2 +5 lines]")
	back.PastedMarker = true
	want["marker-back"] = back
	// Texts with blanks or a long word: their rows, and how many of them hold what is
	// left before any key and after each Ctrl+U.
	for _, c := range []struct {
		name string
		rows []string
		left []int
	}{
		{"clear-two-blanks", []string{
			"alpha  bravo  charlie  delta  echo  foxtrot  golf  hotel  india  juliet",
			"kilo  lima  mike  november  oscar  papa  quebec  romeo  sierra  tango",
			"uniform  victor  whiskey  xray  yankee  zulu  alpha  bravo  charlie  delta",
			"echo  foxtrot  golf  hotel  india",
		}, []int{4, 3, 2, 1}},
		{"clear-three-blanks", []string{
			"alpha   bravo   charlie   delta   echo   foxtrot   golf   hotel   india",
			"juliet   kilo   lima   mike   november   oscar   papa   quebec   romeo",
			"sierra   tango   uniform   victor   whiskey   xray   yankee   zulu   alpha",
			"bravo   charlie   delta   echo",
		}, []int{4, 3, 2, 1}},
		{"clear-end-blank", []string{"please read the notes and say what is in them"}, []int{1}},
		{"clear-end-blank-wrapped", []string{
			"alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima",
			"mike november oscar papa quebec romeo sierra tango uniform victor whiskey",
			"xray yankee zulu alpha bravo charlie delta echo",
		}, []int{3, 2, 1}},
		{"clear-long-word", []string{"look at " + strings.Repeat("a", 68), strings.Repeat("a", 32) + " and say what it is"}, []int{2, 1}},
		{"clear-only-long-word", []string{strings.Repeat("b", 76), strings.Repeat("b", 76), strings.Repeat("b", 48)}, []int{3, 2, 1}},
		{"clear-mixed", []string{
			"Read the notes.  Then write a short answer for the reader.  Keep it plain.",
			"Do not change any file.  When all is done, say so in one line.  Wait for the",
			"next message.",
		}, []int{3, 2, 1}},
		{"clear-break", []string{
			"alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima",
			"mike november oscar papa quebec romeo sierra tango uniform victor whiskey",
			"",
			"alpha  bravo  charlie  delta  echo  foxtrot  golf  hotel  india  juliet",
			"kilo  lima  mike  november  oscar  papa  quebec  romeo  sierra  tango",
		}, []int{5, 4, 2, 2, 2}},
	} {
		for keys, n := range c.left {
			name := c.name
			if keys > 0 {
				name += "-" + strconv.Itoa(keys)
			}
			want[name] = holds(strings.Join(c.rows[:n], "\n"))
		}
	}
	// What makes the others unknown, as their note says it.
	unknown := map[string]string{
		"config-menu":  "no rule line directly above the last row",
		"help-panel":   "no rule line directly above the last row",
		"model-picker": "no rule line directly above the last row",
		"mode-manual":  "footer is not one of the recorded footers",
		"mode-plan":    "footer is not one of the recorded footers",
		"notice-exit":  "footer is not one of the recorded footers",
		"start-key":    "not on the alternate screen",
		"start-trust":  "not on the alternate screen",
	}
	for _, l := range loadAll(t) {
		name, ok := strings.CutPrefix(l.name, "offline-")
		if !ok {
			continue
		}
		if l.runtime != "claude" || l.version != "2.1.351" || l.fix.CursorHidden {
			t.Errorf("%s %s %s: cursor hidden %v", l.runtime, l.version, l.name, l.fix.CursorHidden)
		}
		got := withoutEnd(recogniserFor(t, l).Read(l.snap()))
		notes := got.Notes
		got.Notes = nil
		if note, ok := unknown[name]; ok {
			delete(unknown, name)
			if !reflect.DeepEqual(got, Reading{}) || len(notes) != 1 || !strings.Contains(notes[0], note) {
				t.Errorf("%s: %+v, notes %q, want unknown: %s", name, got, notes, note)
			}
			continue
		}
		w, ok := want[name]
		if !ok {
			t.Errorf("%s: no reading is written down for it", name)
			continue
		}
		delete(want, name)
		if !reflect.DeepEqual(got, w) || (len(notes) == 1) != (w.StateHidden || name == "working-blanks-back") {
			t.Errorf("%s:\n got  %+v\n want %+v\n notes %q", name, got, w, notes)
		}
		// The header is found on the rows of the text, and in no collapsed paste.
		if held := strings.HasPrefix(w.ComposerText, header); got.Holds(header) != held {
			t.Errorf("%s: Holds(header) is %v", name, !held)
		}
	}
	for name := range want {
		t.Errorf("no fixture offline-%s", name)
	}
	for name := range unknown {
		t.Errorf("no fixture offline-%s", name)
	}
}

// TestGrammarDefaultsAreStrict: a grammar that leaves out what it knows of the
// composer, of its footer or of the width gets the strict rule. It is the grammar of 2.1.325,
// read on its own screens, with one field taken out at a time.
func TestGrammarDefaultsAreStrict(t *testing.T) {
	blank := fixtureNamed(t, "claude", "idle-after-turn").snap()
	text := fixtureNamed(t, "claude", "typed-one-row").snap()
	hint := fixtureNamed(t, "claude", "idle-hint-manual").snap()
	rows := fixtureNamed(t, "claude", "typed-two-rows").snap()

	full := claudeGrammars["2.1.325"]
	for name, s := range map[string]Snapshot{"blank": blank, "text": text, "hint": hint, "two rows": rows} {
		if got := (claude{full}).Read(s); !got.Known {
			t.Errorf("%s as listed: %+v", name, got)
		}
		noWidth := full
		noWidth.narrowest = 0
		if got := (claude{noWidth}).Read(s); got.Known {
			t.Errorf("%s with no width: %+v", name, got)
		}
		blankOnly := full
		blankOnly.filled = false
		if got := (claude{blankOnly}).Read(s); got.Known != (name == "blank") {
			t.Errorf("%s with filled left out: %+v", name, got)
		}
		noShow := full
		noShow.filledShows = false
		if got := (claude{noShow}).Read(s); !got.Known || got.StateHidden != (name == "text" || name == "two rows") {
			t.Errorf("%s with filledShows left out: %+v", name, got)
		}
	}
}
