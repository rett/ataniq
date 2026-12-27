package inject

import (
	"context"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

// sampleText is the text of the recorded paste of a header and two lines.
const sampleText = "[ataniq-msg id=sample-1 from=ataniq kind=desk]\nPlease read the notes.\nTell me what comes next."

// TestFake351MatchesFixtures: from the box down, the fake of 2.1.351
// draws the recorded screens, and the recogniser reads them alike.
func TestFake351MatchesFixtures(t *testing.T) {
	six := "one\ntwo\nthree\nfour\nfive\nsix"
	for _, c := range []struct {
		fixture, paste string
		mode           mode
		box            int
	}{
		{"offline-idle-empty", "", mIdle, 1},
		{"offline-working-retry", "", mWorking, 1},
		{"offline-paste-one-line", "Please read the notes and tell me what comes next.", mIdle, 1},
		{"offline-paste-three-lines", sampleText, mIdle, 3},
		{"offline-working-paste", sampleText, mWorking, 3},
		{"offline-paste-collapsed", six, mIdle, 1},
		{"offline-working-paste-collapsed", six, mWorking, 1},
	} {
		f := newFake351(t)
		f.mode = c.mode
		if c.paste != "" {
			f.onPaste(c.paste)
		}
		f.sync()
		fx, rows := loadFixture(t, fixtures351, c.fixture)
		snap := f.emu.snap
		mine := strings.Split(snap.Text, "\n")
		if len(mine) != len(rows) || snap.Rows != fx.Rows || snap.Cols != fx.Cols || snap.CursorX != fx.CursorX || snap.CursorY != fx.CursorY {
			t.Errorf("%s: %d rows, %dx%d, cursor %d,%d", c.fixture, len(mine), snap.Cols, snap.Rows, snap.CursorX, snap.CursorY)
			continue
		}
		for i := len(rows) - 3 - c.box; i < len(rows); i++ {
			// The blank after the prompt glyph is a no-break one or not.
			if a, b := strings.ReplaceAll(mine[i], "\u00a0", " "), strings.ReplaceAll(rows[i], "\u00a0", " "); strings.TrimRight(a, " ") != strings.TrimRight(b, " ") {
				t.Errorf("%s: row %d is %q, recorded %q", c.fixture, i, mine[i], rows[i])
			}
		}
		// The working line is two rows, above the row over the upper rule.
		top := len(rows) - 6 - c.box
		sign, retry := strings.HasPrefix(rows[top], "✻ "), strings.HasPrefix(rows[top+1], "  retrying in")
		if works := c.mode == mWorking; sign != works || retry != works || mine[top] != rows[top] || strings.HasPrefix(mine[top+1], "  retrying in") != works {
			t.Errorf("%s: the rows of the working line are %q, recorded %q", c.fixture, mine[top:top+2], rows[top:top+2])
		}
		rec, _ := screen.For(f.rt, f.version)
		if got := wantOf(rec.Read(snap)); got.Known != fx.Want.Known || got.ComposerEmpty != fx.Want.ComposerEmpty ||
			got.StateHidden != fx.Want.StateHidden || got.Working != fx.Want.Working || got.Mode != fx.Want.Mode || got.PastedMarker != fx.Want.PastedMarker {
			t.Errorf("%s: %+v, recorded %+v", c.fixture, got, fx.Want)
		}
	}
}

// evReport puts a report of the session in the PTY buffer, with no change of the
// screen.
func evReport(state osc7501.State, stale bool, tasks int) func(*fake) {
	return func(f *fake) {
		f.push(f.echoDelay, func(e *emuState) {
			e.status.Report.State, e.status.Stale, e.status.OpenTasks = state, stale, tasks
		})
	}
}

// evScreen puts a recorded screen in the PTY buffer. The report stays.
func evScreen(snap screen.Snapshot) func(*fake) {
	return func(f *fake) { f.push(f.echoDelay, func(e *emuState) { e.snap = snap }) }
}

// evTurn starts a turn whose report is lost, or comes later than any settle: the
// screen shows the working line, and the last report still says idle.
func evTurn(late bool) func(*fake) {
	return func(f *fake) {
		f.mode = mWorking
		f.draw(f.echoDelay, false)
		if st := f.status(); late {
			f.push(10*time.Second, func(e *emuState) { e.status = st })
		}
	}
}

// TestFenceDelivers351: on 2.1.351, from the recorded screen of an idle,
// empty composer, a message ends in one Enter, whether the client shows it as
// text or as the marker. The footer then hides the state, so a turn that starts
// after the paste must be seen in the working line above the composer or in the
// report, a task in the report, and a question in the report or by the composer
// that is gone. No Enter follows then.
func TestFenceDelivers351(t *testing.T) {
	one := Message{Text: message("m1", "").Header, Header: message("m1", "").Header}
	three := Message{Text: sampleText, Header: strings.SplitN(sampleText, "\n", 2)[0]}
	long := message("m2", "one\ntwo\nthree\nfour\nfive")
	messages := []struct {
		name   string
		m      Message
		marker bool
	}{{"one line", one, false}, {"three lines", three, false}, {"collapsed", long, true}}

	for _, c := range messages {
		t.Run(c.name, func(t *testing.T) {
			f := newFake351(t)
			res := deliver(t, f, c.m)
			wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
			if len(f.submissions) != 1 || f.submissions[0] != c.m.Text {
				t.Errorf("submissions %q", f.submissions)
			}
			if res.Before.ReportOnly || res.Before.Screen.StateHidden || !res.Before.Screen.ComposerEmpty {
				t.Errorf("the first check read %+v", res.Before)
			}
			after := res.After.Screen
			if !res.After.ReportOnly || !after.StateHidden || after.PastedMarker != c.marker || after.HeaderHeld == c.marker {
				t.Errorf("the second check read ReportOnly %v, %+v", res.After.ReportOnly, after)
			}
		})
		for _, e := range []struct {
			name, failed string
			do           func(*fake)
		}{
			{"a turn starts", "state working", evStartWorking},
			{"a turn starts, its report is lost", "state working", evTurn(false)},
			{"a turn starts, its report is late", "state working", evTurn(true)},
			{"a working report", "state working", evReport(osc7501.StateWorking, false, 0)},
			{"an open task", "state working", evReport(osc7501.StateIdle, false, 1)},
			{"an open task after a turn", "state working", evReport(osc7501.StateDone, false, 1)},
			{"a blocked report", "blocked", evReport(osc7501.StateBlocked, false, 0)},
			{"a failed turn", "state unknown", evReport(osc7501.StateError, false, 0)},
			{"a stale report", "state unknown", evReport(osc7501.StateIdle, true, 0)},
			// With the idle report that the recorded sessions kept.
			{"a panel", "no composer", evScreen(recordedSnap(t, "offline-config-menu", true))},
			{"a picker", "no composer", evScreen(recordedSnap(t, "offline-model-picker", true))},
			{"a start question", "no composer", evScreen(recordedSnap(t, "offline-start-trust", false))},
			{"the exit notice", "no composer", evScreen(recordedSnap(t, "offline-notice-exit", true))},
			// The dialog recorded with 2.1.325; none of this version is.
			{"a dialog", "blocked", evScreen(newFake(t, newFake351(t).rt).setMode(mDialog).emu.snap)},
		} {
			t.Run(c.name+", then "+e.name, func(t *testing.T) {
				f := newFake351(t).at(stepSettle2, e.do)
				res := deliver(t, f, c.m)
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if !hasFailed(res.After, e.failed) || len(f.submissions) != 0 {
					t.Errorf("failed %q, submissions %q", res.After.Failed, f.submissions)
				}
			})
		}
		// The client that works draws the box and the footer of the idle one: only
		// the line above and the report differ.
		idle, working := newFake351(t), newFake351(t)
		working.mode = mWorking
		for _, f := range []*fake{idle, working} {
			f.onPaste(c.m.Text)
			f.sync()
		}
		_, line, _ := strings.Cut(working.emu.snap.Text, "\n"+strings.Join(working.line, "\n")+"\n")
		if line == "" || !strings.HasSuffix(idle.emu.snap.Text, "\n"+line) || idle.emu.snap.CursorX != working.emu.snap.CursorX {
			t.Errorf("%s: the screens of an idle and a working client differ below the working line", c.name)
		}
	}

	// The first check is as strict as before: a filled composer is refused, and
	// so is a client that works.
	t.Run("a draft", func(t *testing.T) {
		f := newFake351(t).withDraft("a draft of the owner", time.Hour)
		res := deliver(t, f, three)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		for _, why := range []string{"composer not empty", "screen hides the state", "idle rests on the report alone"} {
			if !hasFailed(res.Before, why) {
				t.Errorf("no %q in %q", why, res.Before.Failed)
			}
		}
	})
	t.Run("a client that works under typed blanks", func(t *testing.T) {
		// With its report, and with one that is lost or late.
		for _, st := range []osc7501.State{osc7501.StateWorking, osc7501.StateIdle, osc7501.StateDone} {
			f := newFake351(t)
			f.emu.snap = recordedSnap(t, "offline-working-blanks-back", true)
			f.emu.status.Report.State = st
			res := deliver(t, f, three)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if len(res.Before.Failed) != 1 || !hasFailed(res.Before, "state working") {
				t.Errorf("report %s: failed %q, want the state alone to refuse", st, res.Before.Failed)
			}
		}
	})
}

// TestFenceStar351: the client also draws its working line behind the ASCII sign
// '*' (visible-working-star). A turn that starts after the paste, with its report
// lost or late, is seen in such a line too: there is a paste and no Enter.
func TestFenceStar351(t *testing.T) {
	messages := map[string]Message{
		"one line":    {Text: message("m1", "").Header, Header: message("m1", "").Header},
		"three lines": {Text: sampleText, Header: strings.SplitN(sampleText, "\n", 2)[0]},
		"collapsed":   message("m2", "one\ntwo\nthree\nfour\nfive"),
	}
	for name, m := range messages {
		for turn, late := range map[string]bool{"its report is lost": false, "its report is late": true} {
			t.Run(name+", then a turn starts, "+turn, func(t *testing.T) {
				f := newFake351(t)
				rest, ok := strings.CutPrefix(f.line[0], "✻ ")
				if !ok {
					t.Fatalf("the working line starts with another sign: %q", f.line[0])
				}
				f.line = append([]string{"* " + rest}, f.line[1:]...)
				f.at(stepSettle2, evTurn(late))
				res := deliver(t, f, m)
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if !hasFailed(res.After, "state working") || len(f.submissions) != 0 {
					t.Errorf("failed %q, submissions %q", res.After.Failed, f.submissions)
				}
			})
		}
	}
}

// TestFenceLineFurtherUp351: a turn starts after the paste, its report is lost or
// late, and the client prints a tool line below its working line. The line is still
// seen over the pasted text: there is a paste and no Enter.
func TestFenceLineFurtherUp351(t *testing.T) {
	for name, m := range map[string]Message{
		"one line":    {Text: message("m1", "").Header, Header: message("m1", "").Header},
		"three lines": {Text: sampleText, Header: strings.SplitN(sampleText, "\n", 2)[0]},
		"collapsed":   message("m2", "one\ntwo\nthree\nfour\nfive"),
	} {
		for _, late := range []bool{false, true} {
			f := newFake351(t)
			f.line = []string{"* Manifesting… (12s · ↓ 775 tokens)", "", "● Running ./check.sh"}
			f.at(stepSettle2, evTurn(late))
			res := deliver(t, f, m)
			wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
			if !hasFailed(res.After, "state working") || len(f.submissions) != 0 {
				t.Errorf("%s, late %v: failed %q, submissions %q", name, late, res.After.Failed, f.submissions)
			}
		}
	}
}

// TestFenceSecondCheckHeader: an idle that rests on the report alone passes the
// second check with this message in a composer that the first check read as empty.
// The header of an older message, or a message that was there before the paste,
// does not pass.
func TestFenceSecondCheckHeader(t *testing.T) {
	m := message("m2", "the body")
	older := message("m1", "the body")
	const alone = "idle rests on the report alone"

	// check runs the second check on a composer that holds text, with the given
	// screen reading of the first check.
	check := func(t *testing.T, holds string, before *Reading) (*run, bool) {
		t.Helper()
		f := newFake351(t).withDraft(holds, 0)
		r := &run{ctx: context.Background(), cl: mustClassifier(t, f), msg: m, timing: DefaultTiming(), mode: f.expected, now: f.now}
		r.res.Before = before
		r.pasteTried, r.pasteOK = true, true
		wrote := false
		if err := r.secondCheck(f, func(b []byte) error { wrote = string(b) == "\r"; return nil }); err != nil {
			t.Fatal(err)
		}
		if !r.res.After.ReportOnly {
			t.Fatalf("the idle does not rest on the report alone: %s", r.res.After)
		}
		return r, wrote
	}
	empty := &Reading{Screen: ScreenReading{ComposerEmpty: true}}

	t.Run("this header in a composer that was empty", func(t *testing.T) {
		r, wrote := check(t, m.Text, empty)
		if !wrote || !r.res.After.Passed() {
			t.Errorf("wrote %t, failed %q", wrote, r.res.After.Failed)
		}
		wantResult(t, r.res, WrittenPasteAndEnter, OutcomeSubmitted)
	})
	for name, c := range map[string]struct {
		holds  string
		before *Reading
		failed []string
	}{
		"the header of an older message": {older.Text, empty, []string{"does not hold the header", alone}},
		"no header":                      {"the body", empty, []string{"does not hold the header", alone}},
		"the header was there before":    {m.Text, &Reading{Screen: ScreenReading{HeaderHeld: true}}, []string{alone}},
		"no first check":                 {m.Text, nil, []string{alone}},
	} {
		t.Run(name, func(t *testing.T) {
			r, wrote := check(t, c.holds, c.before)
			if wrote || len(r.res.After.Failed) != len(c.failed) {
				t.Errorf("wrote %t, failed %q", wrote, r.res.After.Failed)
			}
			for _, why := range c.failed {
				if !hasFailed(r.res.After, why) {
					t.Errorf("no %q in %q", why, r.res.After.Failed)
				}
			}
			wantResult(t, r.res, WrittenPaste, OutcomeNotSubmitted)
		})
	}

	// In a whole fence. A composer that holds an older message, or this one from
	// an earlier attempt, gets no paste. An older message that takes the place of
	// the paste gets no Enter.
	for name, left := range map[string]Message{"an older message": older, "this message": m} {
		t.Run(name+" is left in the composer", func(t *testing.T) {
			f := newFake351(t).withDraft(left.Text, time.Hour)
			res := deliver(t, f, m)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if !hasFailed(res.Before, "composer not empty") {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
	}
	t.Run("an older message takes the place of the paste", func(t *testing.T) {
		f := newFake351(t).at(stepSettle2, func(f *fake) {
			f.draft, f.pending = older.Text, older.Text
			f.draw(f.echoDelay, false)
		})
		res := deliver(t, f, m)
		wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
		if !hasFailed(res.After, "does not hold the header") || !hasFailed(res.After, alone) {
			t.Errorf("failed %q", res.After.Failed)
		}
	})
}
