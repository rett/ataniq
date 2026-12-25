package inject

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/idle"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

// stubView answers newReading's three questions of a view.
type stubView struct{ View }

func (stubView) Term() TermState            { return TermState{ParserGround: true} }
func (stubView) OwnerQuiet() time.Duration  { return 3 * time.Second }
func (stubView) ScreenQuiet() time.Duration { return 4 * time.Second }

func TestLastRow(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		want int
	}{
		"empty":                 {"", -1},
		"blanks only":           {"   \n\t \n", -1},
		"one row":               {"a", 0},
		"last row holds text":   {"a\n\nb", 2},
		"trailing blank rows":   {"a\n \n\n", 0},
		"text then blank lines": {"\n\nx   \n   \n", 2},
	} {
		if got := lastRow(c.text); got != c.want {
			t.Errorf("%s: lastRow = %d, want %d", name, got, c.want)
		}
	}
}

// The reading carries the shape of the screen as numbers and flags, and an
// unknown screen says the composer was not read instead of five false values.
func TestReadingStringCarriesTheScreenShape(t *testing.T) {
	snap := screen.Snapshot{Text: "SECRET-ROW\n\n   \nlast", Cols: 101, Rows: 24, CursorX: 2, CursorY: 20, AltScreen: false}

	unknown := newReading(stubView{}, snap, idle.Classification{State: idle.StateUnknown}, osc7501.Status{}, "").String()
	for _, want := range []string{", composer not read, screen 101x24 alt false cursor 2,20 last-row 3"} {
		if !strings.Contains(unknown, want) {
			t.Errorf("unknown screen: %q does not contain %q", unknown, want)
		}
	}
	if strings.Contains(unknown, "empty false") || strings.Contains(unknown, "cursor-in") || strings.Contains(unknown, "SECRET") {
		t.Errorf("unknown screen: %q", unknown)
	}

	var known idle.Classification
	known.State = idle.StateIdle
	known.Screen.Known, known.Screen.Composer, known.Screen.ComposerEmpty, known.Screen.CursorInComposer = true, true, true, true
	// An unknown screen on the alternate screen (a later rule failed) reads
	// alt true, and a known screen off it reads alt false: the flag is the
	// snapshot's, not the recogniser's verdict.
	snap.AltScreen = true
	if got := newReading(stubView{}, snap, idle.Classification{State: idle.StateUnknown}, osc7501.Status{}, "").String(); !strings.Contains(got, ", composer not read, screen 101x24 alt true cursor 2,20 last-row 3") {
		t.Errorf("unknown screen on the alternate screen: %q", got)
	}
	snap.AltScreen = false
	if got := newReading(stubView{}, snap, known, osc7501.Status{}, "").String(); !strings.Contains(got, "marker false, screen 101x24 alt false cursor 2,20 last-row 3") {
		t.Errorf("known screen off the alternate screen: %q", got)
	}
	snap.AltScreen = true
	line := newReading(stubView{}, snap, known, osc7501.Status{}, "").String()
	want := ", composer true empty true cursor-in true header false marker false, screen 101x24 alt true cursor 2,20 last-row 3"
	if !strings.Contains(line, want) {
		t.Errorf("known screen: %q does not contain %q", line, want)
	}
	if strings.Contains(line, "composer not read") || strings.Contains(line, "SECRET") {
		t.Errorf("known screen: %q", line)
	}
}

// The shape follows the failed conditions, so the conditions that decided the
// result keep their place at the front of a line that the wire cuts.
func TestReadingStringPutsTheShapeAfterTheFailedList(t *testing.T) {
	snap := screen.Snapshot{Text: "x", Cols: 101, Rows: 24, CursorX: 2, CursorY: 20}
	r := newReading(stubView{}, snap, idle.Classification{State: idle.StateIdle}, osc7501.Status{}, "")
	r.fail("the owner typed too recently")
	line := r.String()
	failed, shape := strings.Index(line, ", failed: the owner typed too recently"), strings.Index(line, ", screen 101x24 ")
	if failed < 0 || shape < 0 || failed > shape {
		t.Errorf("failed at %d, shape at %d: %q", failed, shape, line)
	}
	if !strings.HasSuffix(line, ", screen 101x24 alt false cursor 2,20 last-row 0") {
		t.Errorf("the shape does not end the line: %q", line)
	}
}

// The hard case of a reading with open tasks: more than the tracker follows,
// with the longest ids, a composer that is known and holds a draft, and a title
// whose first glyph was not recorded. The reading keeps the whole detail of the
// report signal, and the first condition that failed, the one that decided the
// result, ends inside the first 512 bytes, the wire's cut (a literal, as below).
// The view's quiet times are whole seconds. Longer ones, such as 12.345s, push it
// past the cut in this case, because three bytes are left; the result's own
// detail, at the front of the line, names the condition all the same.
func TestReadingKeepsTheOpenTasks(t *testing.T) {
	for _, rt := range runtimes {
		f := newFake(t, rt).withDraft("a draft", time.Hour)
		cl, ok := idle.Lookup(rt, f.version)
		if !ok {
			t.Fatalf("%s: no classifier", rt)
		}
		var tr osc7501.Tracker
		tr.Observe([]byte("state=working:app="+f.app), time.Time{})
		for i := range osc7501.MaxTasks + 1 {
			tr.Observe([]byte(fmt.Sprintf("state=working:id=%064d", i)), time.Time{})
		}
		snap, st := f.snapshot(), tr.Status()
		snap.Title = "★ topic"
		c := cl.Classify(idle.Input{Report: st, Screen: snap, ExpectedMode: "manual"})
		if c.State != idle.StateWorking || !c.Screen.Composer || !strings.Contains(c.Signals[1].Detail, "not recorded") {
			t.Fatalf("%s: not the hard case: %+v", rt, c)
		}
		r := newReading(stubView{}, snap, c, st, "")
		if got := r.Signals[0]; got != c.Signals[0] || !strings.HasSuffix(got.Detail, "; 32+ open tasks: 0000000000000000 and 31 more") {
			t.Errorf("%s: the reading's report signal %+v, want the whole of %+v", rt, got, c.Signals[0])
		}
		r.fail("state working")
		r.fail("composer not empty")
		line := Result{Outcome: OutcomeNotIdle, Written: WrittenNothing, Detail: "state working", Before: r}.Readings()
		const first, second = ", failed: state working", ", composer not empty"
		at := strings.Index(line, first+second)
		if at < 0 || at+len(first) > 512 {
			t.Errorf("%s: the first failed condition starts at %d and ends past the wire's cut: %q", rt, at, line)
		}
		if !strings.HasPrefix(line, "not idle, written nothing: state working; ") {
			t.Errorf("%s: the line does not begin with the result: %q", rt, line)
		}
		t.Logf("%s: the first failed condition ends at byte %d", rt, at+len(first))
	}
}

// The line of an unknown screen on a live claude, the one the wire carries in
// its first 512 bytes (SanitizeDetail), fits with room to spare, also with
// three-digit sizes. The bound is the wire's, written as a literal: the test
// must not move with the constant that bounds the reading itself.
func TestUnknownScreenLineFitsTheWireCut(t *testing.T) {
	sig := []idle.Signal{
		{Source: idle.SourceReport, Says: "idle", Detail: "app claude-code"},
		{Source: idle.SourceTitle, Says: "no mark"},
		{Source: idle.SourceScreen, Says: "unknown", Detail: "no composer box: no rule line directly above the last row"},
		{Source: idle.SourceProcess, Says: "running"},
	}
	for name, snap := range map[string]screen.Snapshot{
		"live":        {Text: strings.Repeat("x\n", 22) + "x", Cols: 101, Rows: 24, CursorX: 2, CursorY: 20},
		"three digit": {Text: strings.Repeat("x\n", 100) + "x", Cols: 120, Rows: 120, CursorX: 100, CursorY: 100},
	} {
		r := newReading(stubView{}, snap, idle.Classification{State: idle.StateUnknown, Signals: sig}, osc7501.Status{Has: true}, "")
		for _, f := range []string{"state unknown", "composer not empty", "cursor outside the composer", "the screen changed too recently"} {
			r.fail(f)
		}
		res := Result{Outcome: OutcomeNotIdle, Written: WrittenNothing, Detail: "state unknown", Before: r}
		line := res.Readings()
		if len(line) > 512-10 {
			t.Errorf("%s: the line is %d bytes, over the wire cut of 512 less a margin of 10: %q", name, len(line), line)
		}
		if !strings.Contains(line, "last-row ") || !strings.HasSuffix(line, "; after: not read") {
			t.Errorf("%s: %q", name, line)
		}
	}
}

// The number of removal keys stands before the detail, and only when there is one.
// The line stays inside its bound.
func TestReadingsCountTheKeys(t *testing.T) {
	r := Result{Outcome: OutcomeNotIdle, Written: WrittenNothing, Detail: "state working"}
	const plain = "not idle, written nothing: state working; before: not read; after: not read"
	if got := r.Readings(); got != plain {
		t.Errorf("without keys: %q, want %q", got, plain)
	}
	// What the caller must remember, and that text is held, are not in the line.
	r.HeldText, r.Pasted = true, Removal{Text: "SECRET", Marker: true, MarkerLines: 77, Begun: true}
	if got := r.Readings(); got != plain {
		t.Errorf("with a text to remember: %q, want %q", got, plain)
	}
	r.Keys = maxKeys
	if got, want := r.Readings(), strings.Replace(plain, "nothing:", "nothing, keys 24:", 1); got != want {
		t.Errorf("with keys: %q, want %q", got, want)
	}
	r.Detail = strings.Repeat("x", 2*maxReadingText)
	if got := r.Readings(); len(got) != maxReadingText || !strings.HasPrefix(got, "not idle, written nothing, keys 24: x") {
		t.Errorf("a long line has %d bytes", len(got))
	}
}
