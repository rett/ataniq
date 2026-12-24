package inject

import (
	"context"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

// recordedSnap is a recorded screen of claude 2.1.351 as a snapshot. None of the
// ones used here holds faint text.
func recordedSnap(t *testing.T, name string, altScreen bool) screen.Snapshot {
	t.Helper()
	fx, rows := loadFixture(t, "claude-2.1.351", name)
	return screen.Snapshot{
		Text: strings.Join(rows, "\n"), Cols: fx.Cols, Rows: fx.Rows, CursorX: fx.CursorX, CursorY: fx.CursorY,
		AltScreen: altScreen, Title: "Claude Code",
	}
}

// sampleText is the text of the recorded paste of a header and two lines.
const sampleText = "[ataniq-msg id=sample-1 from=ataniq kind=desk]\nPlease read the notes.\nTell me what comes next."

// TestFake351MatchesFixtures: from the box down, the fake of claude 2.1.351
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
		fx, rows := loadFixture(t, "claude-2.1.351", c.fixture)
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

// TestFenceDelivers351: on claude 2.1.351, from the recorded screen of an idle,
// empty composer, a message ends in one Enter, whether the client shows it as
// text or as the marker. The screen then hides the state, so a turn, a task or a
// question that starts after the paste must be seen in the report or by the
// composer that is gone. No Enter follows then.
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
			{"a dialog", "blocked", func(f *fake) {
				d := newFake(t, "claude").setMode(mDialog).emu.snap
				evScreen(d)(f)
			}},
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
		// The client that works draws the very screen of the idle one: only the
		// report differs.
		idle, working := newFake351(t), newFake351(t)
		working.mode = mWorking
		for _, f := range []*fake{idle, working} {
			f.onPaste(c.m.Text)
			f.sync()
		}
		if idle.emu.snap.Text != working.emu.snap.Text || idle.emu.snap.CursorX != working.emu.snap.CursorX {
			t.Errorf("%s: the screens of an idle and a working client differ", c.name)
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
		f := newFake351(t)
		f.emu.snap = recordedSnap(t, "offline-working-blanks-back", true)
		f.emu.status.Report.State = osc7501.StateWorking
		res := deliver(t, f, three)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if len(res.Before.Failed) != 1 || !hasFailed(res.Before, "state working") {
			t.Errorf("failed %q, want the report alone to refuse", res.Before.Failed)
		}
	})
}

// TestFenceSecondCheckHeader: an idle that rests on the report alone passes the
// second check with the header of this message in a composer that the first check
// read as empty. The header of an older message, or a header that was there
// before the paste, does not pass.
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
