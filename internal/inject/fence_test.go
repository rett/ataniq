package inject

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/idle"
	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

var testMsg = message("m1", "first line of the body\nsecond line of the body")

func wantResult(t *testing.T, res Result, w Written, o Outcome) {
	t.Helper()
	if res.Written != w || res.Outcome != o {
		t.Fatalf("result is %q / %q (%s), want %q / %q\n%s", res.Written, res.Outcome, res.Detail, w, o, res.Readings())
	}
}

func hasFailed(r *Reading, why string) bool {
	if r == nil {
		return false
	}
	for _, f := range r.Failed {
		if strings.Contains(f, why) {
			return true
		}
	}
	return false
}

// I-1: an idle composer gets the paste, then Enter, once.
func TestIdleComposerSubmits(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		if res.State != idle.StateIdle {
			t.Errorf("state %q", res.State)
		}
		if len(f.writes) != 2 || f.writes[0].data != pasteBytes(testMsg) || f.writes[1].data != "\r" {
			t.Fatalf("writes %+v", f.writes)
		}
		if len(f.submissions) != 1 || f.submissions[0] != testMsg.Text {
			t.Errorf("submissions %q, want one with the text byte-exact", f.submissions)
		}
		if f.approvals != 0 {
			t.Errorf("approvals %d", f.approvals)
		}
		if !res.Before.Passed() || !res.After.Passed() {
			t.Errorf("a check did not pass: before %v after %v", res.Before.Failed, res.After.Failed)
		}
		if !res.Before.Screen.ComposerEmpty || !res.After.Screen.HeaderHeld || res.After.Screen.ComposerEmpty {
			t.Errorf("readings %+v / %+v", res.Before.Screen, res.After.Screen)
		}
		if res.Before.OwnerQuiet < 2*time.Second || res.Before.ScreenQuiet < 300*time.Millisecond {
			t.Errorf("quiet times %s %s", res.Before.OwnerQuiet, res.Before.ScreenQuiet)
		}
		if f.settles != 2 || f.frozens != 2 || f.lockCalls != 1 {
			t.Errorf("settles %d frozens %d locks %d", f.settles, f.frozens, f.lockCalls)
		}
		want := [][3]time.Duration{{0, 50 * time.Millisecond, time.Second}, {150 * time.Millisecond, 50 * time.Millisecond, time.Second}}
		if f.settleArg[0] != want[0] || f.settleArg[1] != want[1] {
			t.Errorf("settle arguments %v, want %v", f.settleArg, want)
		}
		if !strings.Contains(res.Readings(), "submitted") || strings.Contains(res.Readings(), "delivered") {
			t.Errorf("readings %q", res.Readings())
		}
	})
}

// The paste is one write of ESC [ 200 ~, the text with \n as \r, ESC [ 201 ~.
func TestPasteBytes(t *testing.T) {
	m := message("m2", "a\nb")
	want := "\x1b[200~" + "[ataniq-msg id=m2 from=ataniq kind=note]\ra\rb" + "\x1b[201~"
	if got := pasteBytes(m); got != want {
		t.Fatalf("pasteBytes %q, want %q", got, want)
	}
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		wantResult(t, deliver(t, f, m), WrittenPasteAndEnter, OutcomeSubmitted)
		if f.writes[0].data != want {
			t.Errorf("paste %q", f.writes[0].data)
		}
	})
}

// I-2: a working agent, and a claude with only a background shell, get
// nothing.
func TestWorkingAndBackgroundGetNothing(t *testing.T) {
	cases := []struct {
		name string
		rt   string
		mode mode
	}{
		{"claude working", "claude", mWorking},
		{"codex working", "codex", mWorking},
		{"claude background shell only", "claude", mBackground},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, c.rt).setMode(c.mode)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if res.State != idle.StateWorking {
				t.Errorf("state %q, want working", res.State)
			}
			if len(f.writes) != 0 || res.After != nil || res.Before == nil {
				t.Errorf("writes %d, after %v", len(f.writes), res.After)
			}
			if !hasFailed(res.Before, "state working") {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
	}
}

// I-3: an open dialog, and the Q13 veto: claude's screen looks idle and the
// report says blocked.
func TestBlockedGetsNothing(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("dialog open", func(t *testing.T) {
			f := newFake(t, rt).setMode(mDialog)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeBlocked)
			if res.State != idle.StateBlocked || !res.Before.Screen.Dialog || len(res.Before.Screen.DialogMarks) == 0 {
				t.Errorf("reading %+v", res.Before)
			}
			if f.approvals != 0 || len(f.dialogKeys) != 0 {
				t.Errorf("the dialog was touched")
			}
		})
		t.Run("idle screen, blocked report", func(t *testing.T) {
			f := newFake(t, rt).at(stepStart, evBlockedReport)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeBlocked)
			if res.Before.Screen.Dialog || !res.Before.Screen.ComposerEmpty || res.Before.Report.State != osc7501.StateBlocked {
				t.Errorf("reading %+v", res.Before)
			}
		})
	})
}

// I-4: a dialog opens after the first check, as the paste lands, or after it.
// The paste is written, Enter is not, nothing is approved. A dialog the agent
// has already drawn when the first check reads is output the holder has not
// read: see TestPendingOutputRefuses.
func TestDialogOpensAfterFirstCheck(t *testing.T) {
	cases := []struct {
		name string
		at   step
	}{
		{"as the paste lands, swallowed", stepPaste},
		{"after the paste landed", stepSettle2},
	}
	each(t, func(t *testing.T, rt string) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newFake(t, rt).at(c.at, evOpenDialog)
				res := deliver(t, f, testMsg)
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if res.State != idle.StateBlocked || !res.After.Screen.Dialog {
					t.Errorf("state %q, after %+v", res.State, res.After)
				}
				if len(f.writes) != 1 || f.approvals != 0 || len(f.submissions) != 0 {
					t.Errorf("writes %d approvals %d submissions %d", len(f.writes), f.approvals, len(f.submissions))
				}
				if c.at != stepSettle2 && f.swallowed != 1 {
					t.Errorf("the dialog should have swallowed the paste, swallowed %d", f.swallowed)
				}
			})
		}
	})
}

// I-5: the owner is typing.
func TestOwnerTyping(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("a draft typed a second ago", func(t *testing.T) {
			f := newFake(t, rt).withDraft("half a sentence", time.Second)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if !hasFailed(res.Before, "owner typed") || !hasFailed(res.Before, "composer not empty") {
				t.Errorf("failed %q", res.Before.Failed)
			}
			if res.State != idle.StateIdle {
				t.Errorf("state %q: the draft is not a state", res.State)
			}
		})
		t.Run("an empty composer, typed a second ago", func(t *testing.T) {
			f := newFake(t, rt)
			f.ownerLast = f.clock.Add(-time.Second)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if !hasFailed(res.Before, "owner typed") || hasFailed(res.Before, "composer not empty") {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
		t.Run("a draft left alone", func(t *testing.T) {
			f := newFake(t, rt).withDraft("a draft nobody finished", time.Hour)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if hasFailed(res.Before, "owner typed") || !hasFailed(res.Before, "composer not empty") {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
		t.Run("the screen changed 100 ms ago", func(t *testing.T) {
			f := newFake(t, rt).at(stepStart, func(f *fake) {
				f.push(-100*time.Millisecond, func(e *emuState) {})
			})
			res := deliver(t, f, testMsg)
			// The settle waits for the quiet period, which is shorter than
			// the 300 ms the check needs.
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if !hasFailed(res.Before, "screen changed") {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
	})
}

// I-6: the writer types during the fence. The keys are held, then delivered in
// order after the fence, and none is inside the paste.
func TestWriterTypesDuringFence(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).
			at(stepSettle2, evType("abc")).
			at(stepFrozen2, evType("def"))
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		want := []string{"paste:" + strings.ReplaceAll(testMsg.Text, "\n", "\r"), "enter", "keys:abc", "keys:def"}
		if strings.Join(f.agentLog, "|") != strings.Join(want, "|") {
			t.Fatalf("what reached the agent: %q, want %q", f.agentLog, want)
		}
		if len(f.held) != 0 {
			t.Errorf("held keys were not released")
		}
	})
	// Typed before the first check: held, and the fence does not inject.
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepStart, evType("x"))
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if len(f.agentLog) != 1 || f.agentLog[0] != "keys:x" {
			t.Errorf("what reached the agent: %q", f.agentLog)
		}
		if !hasFailed(res.Before, "owner typed") {
			t.Errorf("failed %q", res.Before.Failed)
		}
	})
}

// I-9: a version that is not in the tested table; the session is not touched.
func TestUntestedVersion(t *testing.T) {
	cases := []struct{ rt, ver string }{
		{"claude", "2.1.326"}, {"claude", "2.1"}, {"claude", ""}, {"codex", "0.170.0"}, {"codex", "0.16"},
		{"gemini", "2.1.325"}, {"", ""}, {"claude\x1b[2J", "2.1.325"},
	}
	for _, c := range cases {
		t.Run(c.rt+" "+c.ver, func(t *testing.T) {
			f := newFake(t, "claude")
			f.rt, f.version = c.rt, c.ver
			res := Deliver(context.Background(), f, testMsg, Options{ExpectedMode: "manual"})
			wantResult(t, res, WrittenNothing, OutcomeUntestedVersion)
			if f.touched() {
				t.Errorf("the session was touched: lock %d settle %d frozen %d snapshot %d", f.lockCalls, f.settles, f.frozens, f.snapshots)
			}
			if res.Before != nil || res.After != nil || res.State != "" {
				t.Errorf("a check was reported")
			}
			if strings.ContainsAny(res.Detail, "\x1b") || len(res.Detail) > 300 {
				t.Errorf("detail %q", res.Detail)
			}
		})
	}
	each(t, func(t *testing.T, rt string) {
		for _, v := range []string{"0.169", "0.169.0", "2.1.325"} {
			if (rt == "claude") != (v == "2.1.325") {
				continue
			}
			f := newFake(t, rt)
			f.version = v
			wantResult(t, deliver(t, f, testMsg), WrittenPasteAndEnter, OutcomeSubmitted)
		}
	})
}

// I-10: the text rule at the fence. The session is not touched.
func TestTextRules(t *testing.T) {
	h := "[ataniq-msg id=m1 from=ataniq kind=note]"
	big := h + "\n" + strings.Repeat("x", MaxTextBytes)
	cases := []struct {
		name string
		m    Message
	}{
		{"escape", Message{Text: h + "\nbody \x1b[31m red", Header: h}},
		{"paste end sequence", Message{Text: h + "\nbody \x1b[201~ more", Header: h}},
		{"carriage return", Message{Text: h + "\nbody\r more", Header: h}},
		{"tab", Message{Text: h + "\nbody\tmore", Header: h}},
		{"NUL", Message{Text: h + "\nbody\x00more", Header: h}},
		{"DEL", Message{Text: h + "\nbody\x7fmore", Header: h}},
		{"line separator", Message{Text: h + "\nbody more", Header: h}},
		{"no-break space", Message{Text: h + "\nbody more", Header: h}},
		{"bidi control", Message{Text: h + "\nbody‮more", Header: h}},
		{"invalid UTF-8", Message{Text: h + "\nbody \xff\xfe", Header: h}},
		{"empty text", Message{}},
		{"over 4096 bytes", Message{Text: big, Header: h}},
		{"empty header", Message{Text: "\nbody", Header: ""}},
		{"blank header", Message{Text: "  \nbody", Header: "  "}},
		{"header is not the first line", Message{Text: h + "\nbody", Header: "[ataniq-msg id=m2 from=ataniq kind=note]"}},
		{"header is only part of the first line", Message{Text: h + " more\nbody", Header: h}},
		{"header with a newline", Message{Text: h + "\nbody", Header: h + "\nbody"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, "claude")
			res := Deliver(context.Background(), f, c.m, Options{ExpectedMode: "manual"})
			wantResult(t, res, WrittenNothing, OutcomeRefusedText)
			if f.touched() {
				t.Errorf("the session was touched")
			}
			if res.Detail == "" {
				t.Errorf("no detail")
			}
		})
	}
	ok := h + "\n" + strings.Repeat("é", (MaxTextBytes-len(h)-1)/2)
	if len(ok) > MaxTextBytes || len(ok) < MaxTextBytes-2 {
		t.Fatalf("test text is %d bytes", len(ok))
	}
	if why := checkText(Message{Text: ok, Header: h}); why != "" {
		t.Errorf("a text of %d bytes was refused: %s", len(ok), why)
	}
	exact := h + "\n" + strings.Repeat("x", MaxTextBytes-len(h)-1)
	if why := checkText(Message{Text: exact, Header: h}); why != "" || len(exact) != MaxTextBytes {
		t.Errorf("a text of exactly 4096 bytes was refused: %s", why)
	}
	if why := checkText(Message{Text: "a\n\nb  c ünïcode ✓ 日本語", Header: "a"}); why != "" {
		t.Errorf("printable text was refused: %s", why)
	}
}

// I-11: a screen the recogniser does not know.
func TestUnknownScreen(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepStart, evUnknownScreen)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.State != idle.StateUnknown || res.Before.Screen.Known {
			t.Errorf("state %q reading %+v", res.State, res.Before.Screen)
		}
	})
}

// I-12: codex reports idle but its title says Action Required.
func TestCodexActionRequired(t *testing.T) {
	f := newFake(t, "codex").at(stepStart, evTitle("[ ! ] Action Required | Run approval test command | work"))
	res := deliver(t, f, testMsg)
	wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	if res.State != idle.StateUnknown || res.Before.Report.State != osc7501.StateIdle {
		t.Errorf("state %q report %+v", res.State, res.Before.Report)
	}
}

// The signals say idle only when the report and the screen agree; a stale
// report, and a report that is not the runtime's own, are not the state.
func TestStaleReport(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepStart, evStaleReport)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.State != idle.StateUnknown || !res.Before.Report.Stale {
			t.Errorf("state %q report %+v", res.State, res.Before.Report)
		}
	})
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepSettle2, evStaleReport)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
		if len(f.writes) != 1 || !res.After.Report.Stale {
			t.Errorf("writes %d report %+v", len(f.writes), res.After.Report)
		}
	})
}

// The terminal state must be right at both checks.
func TestTerminalState(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*TermState)
		fail string
	}{
		{"parser not at ground", func(s *TermState) { s.ParserGround = false }, "parser not at ground"},
		{"2026 frame open", func(s *TermState) { s.FrameOpen = true }, "2026 frame open"},
		{"bracketed paste off", func(s *TermState) { s.BracketedPaste = false }, "bracketed paste off"},
	}
	for _, c := range cases {
		each(t, func(t *testing.T, rt string) {
			t.Run(c.name+" at the first check", func(t *testing.T) {
				f := newFake(t, rt).at(stepStart, evTerm(c.mut))
				res := deliver(t, f, testMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				if !hasFailed(res.Before, c.fail) {
					t.Errorf("failed %q", res.Before.Failed)
				}
			})
			t.Run(c.name+" at the second check", func(t *testing.T) {
				f := newFake(t, rt).at(stepSettle2, evTerm(c.mut))
				res := deliver(t, f, testMsg)
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if !hasFailed(res.After, c.fail) || len(f.writes) != 1 {
					t.Errorf("failed %q writes %d", res.After.Failed, len(f.writes))
				}
			})
		})
	}
}

// The second check wants the composer to hold the message (or a new marker) and
// the cursor in it, and does not leave that to the classification alone.
func TestSecondCheckReadsTheComposer(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("the cursor is out of the composer", func(t *testing.T) {
			f := newFake(t, rt).at(stepSettle2, evCursorAway)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
			if !hasFailed(res.After, "cursor outside") {
				t.Errorf("failed %q", res.After.Failed)
			}
		})
		t.Run("the composer shows other text", func(t *testing.T) {
			f := newFake(t, rt).at(stepSettle2, evReplaceDraft)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
			if !hasFailed(res.After, "does not hold the header") {
				t.Errorf("failed %q", res.After.Failed)
			}
		})
	})
}

// TestSecondCheckWantsTheMessageAlone: whatever stands in the composer beside the
// message or its marker would be submitted with it, and another message can quote
// this header. For every tested version.
func TestSecondCheckWantsTheMessageAlone(t *testing.T) {
	m := message("m2", "Please read the notes.\nTell me  what comes next.")
	const (
		notAlone  = "holds the header but not the message alone"
		twoThings = "holds more than one new marker"
	)
	fakes := map[string]func(*testing.T) *fake{
		"claude":     func(t *testing.T) *fake { return newFake(t, "claude") },
		"claude 351": newFake351,
		"codex":      func(t *testing.T) *fake { return newFake(t, "codex") },
	}
	for name, make := range fakes {
		marker := make(t).markerFor(strings.Repeat("a line\n", 20))
		for _, c := range []struct {
			name, draft, marker string
			// failed is empty where the Enter follows.
			failed string
		}{
			{"the message", m.Text, "", ""},
			{"the message, other blanks", " " + strings.ReplaceAll(m.Text, "\n", " \n") + "  ", "", ""},
			{"text before it", "rm the old notes " + m.Text, "", notAlone},
			{"text before it, no blank", "x" + m.Text, "", notAlone},
			{"text after it", m.Text + "\nand rm the old notes", "", notAlone},
			{"one character after it", m.Text + "/", "", notAlone},
			{"the body cut", m.Text[:len(m.Text)-1], "", notAlone},
			{"the header alone", m.Header, "", notAlone},
			{"the message twice", m.Text + m.Text, "", notAlone},
			{"another message that quotes the header", message("m1", "Do not answer "+m.Header).Text, "", notAlone},
			{"another message", message("m1", "Please read the notes.").Text, "", "does not hold the header"},

			{"the marker", "", marker, ""},
			{"the marker, blanks", "  ", marker, ""},
			{"text before the marker", "rm the old notes ", marker, twoThings},
			{"text after the marker", marker + " and more", "", twoThings},
			{"two markers", marker, marker, twoThings},
			{"the message and a marker", m.Text, marker, notAlone},
		} {
			t.Run(name+", "+c.name, func(t *testing.T) {
				f := make(t).at(stepSettle2, func(f *fake) {
					f.draft, f.marker = c.draft, c.marker
					f.pending = c.draft + c.marker
					f.draw(f.echoDelay, false)
				})
				res := deliver(t, f, m)
				if c.failed == "" {
					wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
					return
				}
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if !hasFailed(res.After, c.failed) || len(f.submissions) != 0 {
					t.Errorf("failed %q, submissions %q", res.After.Failed, f.submissions)
				}
			})
		}
		// What a message may hold: long lines that wrap, wide characters, and the
		// words of a marker.
		for what, body := range map[string]string{
			"long lines":      strings.Repeat("a word and ", 30),
			"wide characters": strings.Repeat("読んで ", 30) + "✓ e\u0301",
			"a marker quoted": "it showed " + marker + " again",
			"a menu's letter": "Please look at @no",
		} {
			t.Run(name+", a message with "+what, func(t *testing.T) {
				f, m := make(t), message("m3", body)
				res := deliver(t, f, m)
				wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
				if len(f.submissions) != 1 || f.submissions[0] != m.Text {
					t.Errorf("submissions %q", f.submissions)
				}
			})
		}
	}
}

// Nothing is written after the deadline, at any step, and the outcome follows
// the paste.
func TestDeadlineAtEveryStep(t *testing.T) {
	cases := []struct {
		at step
		w  Written
		o  Outcome
	}{
		{stepStart, WrittenNothing, OutcomeNotIdle},
		{stepSettle1, WrittenNothing, OutcomeNotIdle},
		{stepFrozen1, WrittenNothing, OutcomeNotIdle},
		{stepSettle2, WrittenPaste, OutcomeNotSubmitted},
		{stepFrozen2, WrittenPaste, OutcomeNotSubmitted},
	}
	each(t, func(t *testing.T, rt string) {
		for _, c := range cases {
			t.Run(string(c.at), func(t *testing.T) {
				f := newFake(t, rt).at(c.at, evClockJump)
				res := deliver(t, f, testMsg)
				wantResult(t, res, c.w, c.o)
				if res.Detail != "deadline passed" {
					t.Errorf("detail %q", res.Detail)
				}
			})
		}
	})
	t.Run("already passed: the session is not touched", func(t *testing.T) {
		f := newFake(t, "claude")
		res := Deliver(context.Background(), f, testMsg, Options{ExpectedMode: "manual", Deadline: f.clock.Add(-time.Second), Now: f.now})
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if f.touched() {
			t.Errorf("the session was touched")
		}
	})
	t.Run("exactly at the deadline", func(t *testing.T) {
		f := newFake(t, "claude")
		res := Deliver(context.Background(), f, testMsg, Options{ExpectedMode: "manual", Deadline: f.clock, Now: f.now})
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	})
}

// A cancelled context is a not idle before the paste and a not submitted
// after it.
func TestContextCancelled(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("before the call", func(t *testing.T) {
			f := newFake(t, rt)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			res := Deliver(ctx, f, testMsg, testOptions(f))
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if f.touched() {
				t.Errorf("the session was touched")
			}
		})
		for _, c := range []struct {
			at step
			w  Written
			o  Outcome
		}{
			{stepStart, WrittenNothing, OutcomeNotIdle},
			{stepSettle1, WrittenNothing, OutcomeNotIdle},
			{stepFrozen1, WrittenNothing, OutcomeNotIdle},
			{stepSettle2, WrittenPaste, OutcomeNotSubmitted},
			{stepFrozen2, WrittenPaste, OutcomeNotSubmitted},
		} {
			t.Run("at "+string(c.at), func(t *testing.T) {
				f := newFake(t, rt).at(c.at, evCancel)
				res := deliver(t, f, testMsg)
				wantResult(t, res, c.w, c.o)
			})
		}
	})
}

// I-14: the session dies during the fence. What was written is nothing before
// the paste was attempted, and unknown after.
func TestDeathDuringFence(t *testing.T) {
	cases := []struct {
		at step
		w  Written
	}{
		{stepStart, WrittenNothing},
		{stepSettle1, WrittenNothing},
		{stepFrozen1, WrittenNothing},
		{stepPaste, WrittenUnknown},
		{stepSettle2, WrittenUnknown},
		{stepFrozen2, WrittenUnknown},
		{stepEnter, WrittenUnknown},
	}
	each(t, func(t *testing.T, rt string) {
		for _, c := range cases {
			t.Run("dies at "+string(c.at), func(t *testing.T) {
				f := newFake(t, rt).at(c.at, evDie)
				res := deliver(t, f, testMsg)
				wantResult(t, res, c.w, OutcomeDied)
				if res.Detail == "" || len(f.submissions) != 0 {
					t.Errorf("detail %q submissions %d", res.Detail, len(f.submissions))
				}
			})
		}
		t.Run("the paste write fails", func(t *testing.T) {
			f := newFake(t, rt).at(stepFrozen1, evFailWrite)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenUnknown, OutcomeDied)
			if len(f.writes) != 1 || f.writes[0].ok {
				t.Errorf("writes %+v", f.writes)
			}
		})
		t.Run("the Enter write fails", func(t *testing.T) {
			f := newFake(t, rt).at(stepFrozen2, evFailWrite)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenUnknown, OutcomeDied)
			if len(f.writes) != 2 || f.writes[1].ok || len(f.submissions) != 0 {
				t.Errorf("writes %+v", f.writes)
			}
		})
	})
}

// An ended session is not idle before the paste and not submitted after it.
func TestSessionEnded(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepStart, evEnded)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.State != idle.StateEnded || !hasFailed(res.Before, "session ended") {
			t.Errorf("state %q failed %q", res.State, res.Before.Failed)
		}
		f = newFake(t, rt).at(stepFrozen2, evEnded)
		res = deliver(t, f, testMsg)
		wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
		if res.State != idle.StateEnded {
			t.Errorf("state %q", res.State)
		}
	})
}

// I-17: output is still in the PTY buffer when the check runs. The first
// Settle reads it, so the check sees the dialog.
func TestPendingOutputIsRead(t *testing.T) {
	dialogAt := func(delay time.Duration) func(*fake) {
		return func(f *fake) {
			f.mode = mDialog
			f.draw(delay, true)
		}
	}
	each(t, func(t *testing.T, rt string) {
		cases := []struct {
			name string
			ev   func(*fake)
		}{
			{"drawn just before the fence", dialogAt(-20 * time.Millisecond)},
			{"in the buffer as the fence starts", dialogAt(0)},
			{"arrives within the quiet period of earlier output", func(f *fake) {
				f.push(-20*time.Millisecond, func(e *emuState) {})
				dialogAt(30 * time.Millisecond)(f)
			}},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newFake(t, rt).at(stepStart, c.ev)
				res := deliver(t, f, testMsg)
				wantResult(t, res, WrittenNothing, OutcomeBlocked)
				if !res.Before.Screen.Dialog || len(f.writes) != 0 {
					t.Errorf("reading %+v writes %d", res.Before, len(f.writes))
				}
			})
		}
	})
}

// A screen that never goes quiet does not drain: not idle before the paste,
// not submitted after it.
func TestNoisyScreen(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepStart, evNoise(100, 30*time.Millisecond))
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.Detail != "the screen did not settle in time" || f.frozens != 0 {
			t.Errorf("detail %q frozens %d", res.Detail, f.frozens)
		}
		f = newFake(t, rt).at(stepSettle2, evNoise(100, 30*time.Millisecond))
		res = deliver(t, f, testMsg)
		wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
		if res.Detail != "the screen did not settle after the paste" || f.frozens != 1 || res.After != nil {
			t.Errorf("detail %q frozens %d", res.Detail, f.frozens)
		}
	})
}

// A paste that is not on screen after the settle is not followed by Enter.
func TestPasteNotVisible(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		f.echoDelay = 2 * time.Second
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
		if !hasFailed(res.After, "does not hold the header") || len(f.writes) != 1 {
			t.Errorf("failed %q", res.After.Failed)
		}
	})
}

// A long message is shown by the runtime as its pasted-text marker; the
// marker is accepted when it was not there before.
func TestLongMessageShowsMarker(t *testing.T) {
	body := strings.Repeat("a line of a long body of text\n", 30)
	m := message("long1", body)
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		res := deliver(t, f, m)
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		if !res.After.Screen.PastedMarker || res.After.Screen.HeaderHeld || res.Before.Screen.PastedMarker {
			t.Errorf("after %+v", res.After.Screen)
		}
		if len(f.submissions) != 1 || f.submissions[0] != m.Text {
			t.Errorf("submissions %q", f.submissions)
		}
		if rt == "claude" && !res.After.Screen.StateHidden {
			t.Errorf("claude's footer should hide the state")
		}
	})
}

// A marker that is already in the composer is the owner's paste, and the
// composer is not empty: the first check refuses.
func TestMarkerAlreadyPresent(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).withCollapsedPaste()
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if !hasFailed(res.Before, "composer not empty") || !hasFailed(res.Before, "pasted-text marker present") {
			t.Errorf("failed %q", res.Before.Failed)
		}
	})
}

// A collapsed paste without an idle report does not pass the second check on
// claude: the footer hides the state, so the report must give it.
func TestCollapsedPasteNeedsReport(t *testing.T) {
	body := strings.Repeat("a line of a long body of text\n", 30)
	f := newFake(t, "claude").at(stepSettle2, evStaleReport)
	res := deliver(t, f, message("long2", body))
	wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
	if res.State != idle.StateUnknown {
		t.Errorf("state %q", res.State)
	}
}

// What a Reading carries is bounded and holds no free text of the agent, the
// owner or the message.
func TestReadingsAreBounded(t *testing.T) {
	hostile := strings.Repeat("A", 5000) + "\x1b[2J\u202e"
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).
			withDraft("SECRET-OWNER-DRAFT", time.Second).
			at(stepStart, func(f *fake) {
				f.push(0, func(e *emuState) {
					e.status.Report.State = osc7501.StateBlocked
					e.status.Report.Msg = "MSG-SECRET"
					e.status.Report.Title = "TITLE-SECRET"
					e.status.Report.Kind = hostile
					e.status.Report.App += hostile
				})
			})
		m := message("m9", "body that must not show up in the readings: BODY-SECRET")
		res := deliver(t, f, m)
		line := res.Readings()
		for _, bad := range []string{"SECRET-OWNER-DRAFT", "BODY-SECRET", "MSG-SECRET", "TITLE-SECRET", "\x1b", strings.Repeat("A", 70)} {
			if strings.Contains(line, bad) {
				t.Errorf("readings contain %q: %q", bad, line)
			}
		}
		if len(line) > 1024 {
			t.Errorf("readings are %d bytes", len(line))
		}
		for _, c := range []byte(line) {
			if c < 0x20 || c > 0x7e {
				t.Fatalf("readings hold byte %#x: %q", c, line)
			}
		}
		if len(res.Before.Report.App) > maxToken || len(res.Before.Report.Kind) > maxToken {
			t.Errorf("report tokens %d %d", len(res.Before.Report.App), len(res.Before.Report.Kind))
		}
		for _, s := range res.Before.Signals {
			if len(s.Detail) > maxToken+80 {
				t.Errorf("signal detail %d bytes", len(s.Detail))
			}
		}
	})
}

func TestTimingDefaults(t *testing.T) {
	d := DefaultTiming()
	want := Timing{OwnerQuiet: 2 * time.Second, ScreenQuiet: 300 * time.Millisecond, CheckQuiet: 50 * time.Millisecond,
		FirstSettleMax: time.Second, PasteSettleMin: 150 * time.Millisecond, PasteSettleMax: time.Second}
	if d != want {
		t.Errorf("DefaultTiming %+v", d)
	}
	if (Timing{}).normalised() != want {
		t.Errorf("a zero Timing is not the default")
	}
}

// Each zero field takes its default on its own, and a value below the design's
// is raised to it.
func TestTimingFieldsOneByOne(t *testing.T) {
	want := DefaultTiming()
	partial := Timing{OwnerQuiet: 2 * time.Second}.normalised()
	if partial != want {
		t.Errorf("a Timing with only the owner quiet is %+v, want the default %+v", partial, want)
	}
	raised := Timing{
		OwnerQuiet: -time.Second, ScreenQuiet: time.Millisecond, CheckQuiet: time.Millisecond,
		FirstSettleMax: time.Millisecond, PasteSettleMin: time.Millisecond, PasteSettleMax: time.Millisecond,
	}.normalised()
	if raised.OwnerQuiet != want.OwnerQuiet || raised.ScreenQuiet != want.ScreenQuiet || raised.CheckQuiet != want.CheckQuiet || raised.PasteSettleMin != want.PasteSettleMin {
		t.Errorf("values below the design's were not raised: %+v", raised)
	}
	if raised.FirstSettleMax < raised.CheckQuiet || raised.PasteSettleMax < raised.CheckQuiet || raised.PasteSettleMax < raised.PasteSettleMin {
		t.Errorf("a maximum is below its quiet or minimum: %+v", raised)
	}
	above := Timing{OwnerQuiet: 3 * time.Second, ScreenQuiet: 400 * time.Millisecond, CheckQuiet: 60 * time.Millisecond,
		FirstSettleMax: 2 * time.Second, PasteSettleMin: 200 * time.Millisecond, PasteSettleMax: 3 * time.Second}
	if above.normalised() != above {
		t.Errorf("values above the design's were changed: %+v", above.normalised())
	}
	if got := (Timing{PasteSettleMin: 2 * time.Second}).normalised(); got.PasteSettleMax != 2*time.Second {
		t.Errorf("the maximum after the paste %s is below its minimum", got.PasteSettleMax)
	}
	// A maximum may be lower than the default: a lower maximum only makes the
	// Settle give up sooner. Only the quiet and the minimum bound it below.
	lower := Timing{FirstSettleMax: 200 * time.Millisecond, PasteSettleMax: 300 * time.Millisecond}.normalised()
	if lower.FirstSettleMax != 200*time.Millisecond || lower.PasteSettleMax != 300*time.Millisecond {
		t.Errorf("a maximum below the default was changed: %+v", lower)
	}
	// The maximum after the paste is floored at the check quiet as well as at
	// the minimum: the quiet 500 ms is the largest of the three here.
	got := Timing{CheckQuiet: 500 * time.Millisecond, PasteSettleMin: 150 * time.Millisecond, PasteSettleMax: 200 * time.Millisecond}.normalised()
	if got.PasteSettleMax != 500*time.Millisecond || got.FirstSettleMax != time.Second {
		t.Errorf("the maximum after the paste is %s, want 500ms (first %s)", got.PasteSettleMax, got.FirstSettleMax)
	}
}

// No Settle is asked to wait past the deadline, so a large Timing value cannot
// hold the input lock past it.
func TestSettleBoundedByDeadline(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("a large minimum after the paste does not settle", func(t *testing.T) {
			f := newFake(t, rt)
			o := testOptions(f)
			o.Timing = Timing{PasteSettleMin: 10 * time.Minute}
			res := Deliver(context.Background(), f, testMsg, o)
			wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
			if f.settles != 1 || f.frozens != 1 {
				t.Errorf("%d settles and %d frozen calls, want 1 and 1", f.settles, f.frozens)
			}
			if f.clock.After(o.Deadline) {
				t.Errorf("the clock %s passed the deadline %s", f.clock, o.Deadline)
			}
			if !strings.Contains(res.Detail, "too near") {
				t.Errorf("detail %q", res.Detail)
			}
		})
		t.Run("a near deadline does not settle the first check", func(t *testing.T) {
			f := newFake(t, rt)
			o := testOptions(f)
			o.Deadline = f.clock.Add(10 * time.Millisecond)
			res := Deliver(context.Background(), f, testMsg, o)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if f.settles != 0 || f.frozens != 0 || len(f.writes) != 0 {
				t.Errorf("%d settles, %d frozen calls, %d writes", f.settles, f.frozens, len(f.writes))
			}
			if !strings.Contains(res.Detail, "too near") {
				t.Errorf("detail %q", res.Detail)
			}
		})
		t.Run("a large maximum is cut to the time left", func(t *testing.T) {
			f := newFake(t, rt)
			f.at(stepFrozen1, func(f *fake) { f.clock = f.clock.Add(10 * time.Second) })
			o := testOptions(f)
			o.Timing = Timing{FirstSettleMax: time.Hour, PasteSettleMax: time.Hour}
			res := Deliver(context.Background(), f, testMsg, o)
			wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
			if got := f.settleArg[0][2]; got != 30*time.Second {
				t.Errorf("first settle maximum %s, want the 30s left", got)
			}
			if got := f.settleArg[1][2]; got != 20*time.Second {
				t.Errorf("settle maximum after the paste %s, want the 20s left", got)
			}
		})
	})
}

// A partly set Timing does not drop the guards of design 4.4: with only the
// owner quiet given, a screen that changed just now is still not idle, and
// both Settles are asked for the design's times.
func TestTimingPartialKeepsGuards(t *testing.T) {
	f := newFake(t, "claude")
	f.emu.changed = f.clock
	o := testOptions(f)
	o.Timing = Timing{OwnerQuiet: 2 * time.Second}
	res := Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	if !hasFailed(res.Before, "screen changed too recently") {
		t.Errorf("failed %q", res.Before.Failed)
	}
	if f.settleArg[0] != [3]time.Duration{0, 50 * time.Millisecond, time.Second} {
		t.Errorf("settle arguments %v", f.settleArg)
	}

	f = newFake(t, "claude")
	o = testOptions(f)
	o.Timing = Timing{ScreenQuiet: time.Millisecond, CheckQuiet: time.Nanosecond}
	res = Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
	want := [][3]time.Duration{{0, 50 * time.Millisecond, time.Second}, {150 * time.Millisecond, 50 * time.Millisecond, time.Second}}
	if f.settleArg[0] != want[0] || f.settleArg[1] != want[1] {
		t.Errorf("settle arguments %v, want %v", f.settleArg, want)
	}
}

// A timing above the design's is used.
func TestTimingAboveDesignIsUsed(t *testing.T) {
	timing := Timing{OwnerQuiet: 3 * time.Second, ScreenQuiet: 400 * time.Millisecond, CheckQuiet: 60 * time.Millisecond,
		FirstSettleMax: 2 * time.Second, PasteSettleMin: 200 * time.Millisecond, PasteSettleMax: 3 * time.Second}
	f := newFake(t, "claude")
	o := testOptions(f)
	o.Timing = timing
	res := Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
	if f.settleArg[0] != [3]time.Duration{0, 60 * time.Millisecond, 2 * time.Second} || f.settleArg[1] != [3]time.Duration{200 * time.Millisecond, 60 * time.Millisecond, 3 * time.Second} {
		t.Errorf("settle arguments %v", f.settleArg)
	}
	f = newFake(t, "claude")
	f.ownerLast = f.clock.Add(-2500 * time.Millisecond)
	o = testOptions(f)
	o.Timing = timing
	res = Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	if !hasFailed(res.Before, "owner typed") {
		t.Errorf("failed %q", res.Before.Failed)
	}
}

// testOptions are the options of a fence on the fake with a 30 s deadline.
func testOptions(f *fake) Options {
	return Options{ExpectedMode: "manual", Deadline: f.clock.Add(30 * time.Second), Now: f.now}
}

// A zero Deadline is refused: nothing is written and the session is not touched.
func TestNoDeadlineIsRefused(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		res := Deliver(context.Background(), f, testMsg, Options{ExpectedMode: "manual", Now: f.now})
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.Detail != "no deadline given" {
			t.Errorf("detail %q", res.Detail)
		}
		if f.touched() {
			t.Errorf("the session was touched")
		}
		// With no clock either.
		f = newFake(t, rt)
		res = Deliver(context.Background(), f, testMsg, Options{ExpectedMode: "manual"})
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if f.touched() {
			t.Errorf("the session was touched")
		}
	})
	t.Run("a nil context is tolerated", func(t *testing.T) {
		f := newFake(t, "codex")
		var noCtx context.Context
		wantResult(t, Deliver(noCtx, f, testMsg, testOptions(f)), WrittenPasteAndEnter, OutcomeSubmitted)
	})
}

// The holder is given the fence's deadline by both Frozen calls.
func TestFrozenGetsTheDeadline(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt)
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		if len(f.frozenDeadlines) != 2 || !f.frozenDeadlines[0].Equal(f.deadline) || !f.frozenDeadlines[1].Equal(f.deadline) {
			t.Errorf("deadlines given to Frozen %v, want two of %v", f.frozenDeadlines, f.deadline)
		}
	})
}

// A claude that expects another mode is not idle.
func TestExpectedMode(t *testing.T) {
	f := newFake(t, "claude")
	o := testOptions(f)
	o.ExpectedMode = "auto"
	res := Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	if res.State != idle.StateUnknown {
		t.Errorf("state %q", res.State)
	}
	f = newFake(t, "claude")
	o = testOptions(f)
	o.ExpectedMode = ""
	res = Deliver(context.Background(), f, testMsg, o)
	wantResult(t, res, WrittenNothing, OutcomeNotIdle)
}

// wrapper makes a session misbehave around the real one.
type wrapper struct {
	Session
	skipFn   bool
	afterErr error
}

func (w wrapper) WithInputLock(ctx context.Context, fn func(Locked) error) error {
	if w.skipFn {
		return nil
	}
	err := w.Session.WithInputLock(ctx, fn)
	if err == nil {
		err = w.afterErr
	}
	return err
}

func TestSessionMisbehaviour(t *testing.T) {
	t.Run("nil session", func(t *testing.T) {
		wantResult(t, Deliver(context.Background(), nil, testMsg, Options{}), WrittenNothing, OutcomeDied)
	})
	t.Run("the session does not run the fence", func(t *testing.T) {
		f := newFake(t, "claude")
		wantResult(t, Deliver(context.Background(), wrapper{Session: f, skipFn: true}, testMsg, testOptions(f)), WrittenNothing, OutcomeDied)
	})
	t.Run("the lock fails to release after Enter", func(t *testing.T) {
		f := newFake(t, "claude")
		res := Deliver(context.Background(), wrapper{Session: f, afterErr: errors.New("holder gone")}, testMsg, testOptions(f))
		wantResult(t, res, WrittenUnknown, OutcomeDied)
	})
	t.Run("the lock fails to release after a check that wrote nothing", func(t *testing.T) {
		f := newFake(t, "claude").setMode(mWorking)
		res := Deliver(context.Background(), wrapper{Session: f, afterErr: errors.New("holder gone")}, testMsg, testOptions(f))
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
	})
	t.Run("the lock cannot be taken", func(t *testing.T) {
		f := newFake(t, "claude")
		f.dead = true
		wantResult(t, deliver(t, f, testMsg), WrittenNothing, OutcomeDied)
	})
}

// Design 4.6, the one window the fence cannot close: the agent opens a dialog
// after the last reading and the check of the PTY, and before the Enter lands,
// and then the Enter answers it. Output the agent has already written is in the
// PTY and View.Pending sees it (TestPendingOutputRefuses); what remains is
// output not yet queued to the holder when Pending is read. This test states the limit; it does not
// accept it. Every other step is covered by the table in table_test.go with no
// approval allowed.
func TestKnownLimitDialogAfterLastReading(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		f := newFake(t, rt).at(stepEnter, evOpenDialog)
		res := runFence(t, f, testMsg)
		checkInvariants(t, f, testMsg, res, invariants{deadline: f.deadline, residual: true})
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		if f.approvals != 1 {
			t.Errorf("approvals %d: the residual window of design 4.6 was expected to show", f.approvals)
		}
	})
}

// Output already queued to the holder but not applied is seen: a
// dialog drawn after the last Settle refuses the write of either check, and no
// key reaches the dialog.
func TestPendingOutputRefuses(t *testing.T) {
	each(t, func(t *testing.T, rt string) {
		t.Run("before the paste", func(t *testing.T) {
			f := newFake(t, rt).at(stepFrozen1, evOpenDialog)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if res.Detail != "output not yet read" || !hasFailed(res.Before, "output not yet read") {
				t.Errorf("detail %q, failed %q", res.Detail, res.Before.Failed)
			}
			if len(f.writes) != 0 || f.swallowed != 0 {
				t.Errorf("writes %d, swallowed %d", len(f.writes), f.swallowed)
			}
		})
		t.Run("before the Enter", func(t *testing.T) {
			f := newFake(t, rt).at(stepFrozen2, evOpenDialog)
			res := deliver(t, f, testMsg)
			wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
			if res.Detail != "output not yet read" || !hasFailed(res.After, "output not yet read") {
				t.Errorf("detail %q, failed %q", res.Detail, res.After.Failed)
			}
			if f.approvals != 0 || len(f.writes) != 1 {
				t.Errorf("approvals %d, writes %d", f.approvals, len(f.writes))
			}
		})
		t.Run("output that has not been written yet is not pending", func(t *testing.T) {
			f := newFake(t, rt)
			f.push(time.Hour, func(e *emuState) {})
			if f.Pending() {
				t.Errorf("a frame an hour away is pending")
			}
			f.clock = f.clock.Add(time.Hour)
			if !f.Pending() {
				t.Errorf("a frame that has arrived is not pending")
			}
		})
	})
}

// repeatSession is a holder that breaks "at most once": it runs the function
// of the lock again, or one of the two Frozen functions.
type repeatSession struct {
	Session
	// lockAgain runs the lock function a second time after the first.
	lockAgain bool
	// frozenAgain is the Frozen call (1 or 2) whose function runs twice.
	frozenAgain int
	// swallow makes the repeated Frozen return the first run's error and not
	// the second's.
	swallow bool
}

func (w repeatSession) WithInputLock(ctx context.Context, fn func(Locked) error) error {
	return w.Session.WithInputLock(ctx, func(l Locked) error {
		if w.frozenAgain > 0 {
			l = &repeatLocked{Locked: l, again: w.frozenAgain, swallow: w.swallow}
		}
		err := fn(l)
		if w.lockAgain {
			_ = fn(l)
		}
		return err
	})
}

type repeatLocked struct {
	Locked
	again, calls int
	swallow      bool
}

func (l *repeatLocked) Frozen(deadline time.Time, fn func(View, func([]byte) error) error) error {
	l.calls++
	if l.calls != l.again {
		return l.Locked.Frozen(deadline, fn)
	}
	return l.Locked.Frozen(deadline, func(v View, write func([]byte) error) error {
		err := fn(v, write)
		err2 := fn(v, write)
		if !l.swallow {
			err = err2
		}
		return err
	})
}

// countLog counts the pastes and the Enters that reached the agent.
func countLog(f *fake) (pastes, enters int) {
	for _, e := range f.agentLog {
		switch {
		case strings.HasPrefix(e, "paste:"):
			pastes++
		case e == "enter":
			enters++
		}
	}
	return
}

// At most once: if the holder runs the lock function, the first check or the
// second check a second time, no second paste and no second Enter reaches the
// agent, and the result is died with Written unknown.
func TestHolderRunsTwice(t *testing.T) {
	cases := []struct {
		name string
		w    func(Session) repeatSession
		fail func(*fake)
		// pastes and enters are what may reach the agent.
		pastes, enters int
	}{
		{"the lock function runs again after a complete run", func(s Session) repeatSession { return repeatSession{Session: s, lockAgain: true} }, nil, 1, 1},
		{"the lock function runs again after a failed paste write", func(s Session) repeatSession { return repeatSession{Session: s, lockAgain: true} }, evFailWrite, 0, 0},
		{"the first check runs twice", func(s Session) repeatSession { return repeatSession{Session: s, frozenAgain: 1} }, nil, 1, 0},
		{"the first check runs twice and the holder hides the error", func(s Session) repeatSession { return repeatSession{Session: s, frozenAgain: 1, swallow: true} }, nil, 1, 0},
		{"the second check runs twice", func(s Session) repeatSession { return repeatSession{Session: s, frozenAgain: 2} }, nil, 1, 1},
		{"the second check runs twice and the holder hides the error", func(s Session) repeatSession { return repeatSession{Session: s, frozenAgain: 2, swallow: true} }, nil, 1, 1},
	}
	each(t, func(t *testing.T, rt string) {
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				f := newFake(t, rt)
				if c.fail != nil {
					f.at(stepStart, c.fail)
				}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				f.cancel = cancel
				f.deadline = f.clock.Add(30 * time.Second)
				m := testMsg
				res := Deliver(ctx, c.w(f), m, Options{ExpectedMode: "manual", Deadline: f.deadline, Now: f.now})
				checkInvariants(t, f, m, res, invariants{deadline: f.deadline})
				wantResult(t, res, WrittenUnknown, OutcomeDied)
				if !strings.Contains(res.Detail, "twice") {
					t.Errorf("detail %q", res.Detail)
				}
				pastes, enters := countLog(f)
				if pastes > c.pastes || enters > c.enters {
					t.Errorf("reached the agent: %d pastes %d Enters, at most %d and %d (log %q)", pastes, enters, c.pastes, c.enters, f.agentLog)
				}
				if len(f.writes) > 2 {
					t.Errorf("%d writes", len(f.writes))
				}
			})
		}
	})
}

// An idle that rests on the report alone (claude's collapsed-paste footer) is
// refused by the first check explicitly, and a reading carries the flag.
func TestReportOnly(t *testing.T) {
	t.Run("the first check refuses it", func(t *testing.T) {
		f := newFake(t, "claude").withCollapsedPaste()
		res := deliver(t, f, testMsg)
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if !res.Before.ReportOnly || !hasFailed(res.Before, "idle rests on the report alone") {
			t.Errorf("report only %t, failed %q", res.Before.ReportOnly, res.Before.Failed)
		}
		if !hasFailed(res.Before, "screen hides the state") || !hasFailed(res.Before, "pasted-text marker present") {
			t.Errorf("the hidden state and the marker no longer fail: %q", res.Before.Failed)
		}
	})
	t.Run("the second check accepts it with the new marker", func(t *testing.T) {
		f := newFake(t, "claude")
		long := message("long1", strings.Repeat("a line of a long body of text\n", 30))
		res := deliver(t, f, long)
		wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
		if res.Before.ReportOnly || !res.After.ReportOnly || !res.After.Screen.PastedMarker {
			t.Errorf("report only %t then %t, marker %t", res.Before.ReportOnly, res.After.ReportOnly, res.After.Screen.PastedMarker)
		}
		if !strings.Contains(res.Readings(), "idle from the report alone") {
			t.Errorf("readings %q", res.Readings())
		}
	})
	t.Run("the second check fails when the marker is not new", func(t *testing.T) {
		f := newFake(t, "claude").withCollapsedPaste()
		r := &run{ctx: context.Background(), cl: mustClassifier(t, f), msg: testMsg, timing: DefaultTiming(), mode: "manual", now: f.now}
		r.res.Before = &Reading{Screen: ScreenReading{PastedMarker: true}}
		r.pasteTried, r.pasteOK = true, true
		var wrote bool
		if err := r.secondCheck(f, func([]byte) error { wrote = true; return nil }); err != nil {
			t.Fatal(err)
		}
		if wrote || !hasFailed(r.res.After, "idle rests on the report alone") {
			t.Errorf("wrote %t, failed %q", wrote, r.res.After.Failed)
		}
		wantResult(t, r.res, WrittenPaste, OutcomeNotSubmitted)
	})
}

func mustClassifier(t *testing.T, f *fake) idle.Classifier {
	t.Helper()
	cl, ok := idle.Lookup(f.Runtime())
	if !ok {
		t.Fatalf("no classifier for %s %s", f.rt, f.version)
	}
	return cl
}

// settleFails makes the Locked of a fake return an error from its Settle.
type settleFails struct {
	Locked
	err error
}

func (l settleFails) Settle(context.Context, time.Duration, time.Duration, time.Duration) (bool, error) {
	return false, l.err
}

type settleFailsSession struct {
	Session
	err error
}

func (w settleFailsSession) WithInputLock(ctx context.Context, fn func(Locked) error) error {
	return w.Session.WithInputLock(ctx, func(l Locked) error { return fn(settleFails{l, w.err}) })
}

// An error that wraps some context's end is a cancel only when the fence's own
// context has ended; a holder's own context error is the session failing.
func TestSessionErrorChecksTheFenceContext(t *testing.T) {
	t.Run("a holder's own cancel while the fence's context is alive", func(t *testing.T) {
		f := newFake(t, "claude")
		w := settleFailsSession{f, fmt.Errorf("holder stopped: %w", context.Canceled)}
		res := Deliver(context.Background(), w, testMsg, testOptions(f))
		wantResult(t, res, WrittenNothing, OutcomeDied)
	})
	t.Run("the fence's own cancel", func(t *testing.T) {
		f := newFake(t, "claude")
		w := settleFailsSession{f, fmt.Errorf("stopped: %w", context.Canceled)}
		// The context ends inside the lock, as the caller's cancel does.
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		f.cancel = cancel
		f.at(stepStart, evCancel)
		res := Deliver(ctx, w, testMsg, testOptions(f))
		wantResult(t, res, WrittenNothing, OutcomeNotIdle)
		if res.Detail != "cancelled" {
			t.Errorf("detail %q", res.Detail)
		}
	})
}

// callLog is a session that writes down every call the fence makes of it, with
// the arguments, in order: the lock, the Settles, the Frozen calls, what each
// asks the view, and each write.
type callLog struct {
	Session
	start time.Time
	calls []string
}

func (c *callLog) add(format string, args ...any) {
	c.calls = append(c.calls, fmt.Sprintf(format, args...))
}

func (c *callLog) Runtime() (string, string) {
	c.add("runtime")
	return c.Session.Runtime()
}

func (c *callLog) WithInputLock(ctx context.Context, fn func(Locked) error) error {
	c.add("lock")
	err := c.Session.WithInputLock(ctx, func(l Locked) error { return fn(loggedLock{l, c}) })
	c.add("unlock")
	return err
}

type loggedLock struct {
	Locked
	log *callLog
}

func (l loggedLock) Settle(ctx context.Context, min, quiet, max time.Duration) (bool, error) {
	l.log.add("settle(%s,%s,%s)", min, quiet, max)
	return l.Locked.Settle(ctx, min, quiet, max)
}

func (l loggedLock) Frozen(deadline time.Time, fn func(View, func([]byte) error) error) error {
	l.log.add("frozen(%s)", deadline.Sub(l.log.start))
	err := l.Locked.Frozen(deadline, func(v View, write func([]byte) error) error {
		return fn(loggedView{v, l.log}, func(b []byte) error {
			l.log.add("write(%q)", b)
			return write(b)
		})
	})
	l.log.add("thawed")
	return err
}

type loggedView struct {
	View
	log *callLog
}

func (v loggedView) Snapshot() screen.Snapshot {
	v.log.add("snapshot")
	return v.View.Snapshot()
}

func (v loggedView) Report() osc7501.Status {
	v.log.add("report")
	return v.View.Report()
}

func (v loggedView) Term() TermState {
	v.log.add("term")
	return v.View.Term()
}

func (v loggedView) OwnerQuiet() time.Duration {
	v.log.add("owner")
	return v.View.OwnerQuiet()
}

func (v loggedView) ScreenQuiet() time.Duration {
	v.log.add("screen")
	return v.View.ScreenQuiet()
}

func (v loggedView) Ended() bool {
	v.log.add("ended")
	return v.View.Ended()
}

func (v loggedView) Pending() bool {
	v.log.add("pending")
	return v.View.Pending()
}

// TestRemovalNilIsTodaysFence holds the fence of a caller that asks for no
// removal: every call of the session, in order, and the whole result, for one
// scenario of each way the fence can end.
func TestRemovalNilIsTodaysFence(t *testing.T) {
	const (
		lock   = "runtime lock settle(0s,50ms,1s) "
		check  = "frozen(30s) snapshot report ended term owner screen ended pending "
		paste  = `write("\x1b[200~[ataniq-msg id=m1 from=ataniq kind=note]\rthe body\x1b[201~") `
		again  = "settle(150ms,50ms,1s) "
		enter  = `write("\r") `
		thawed = "thawed "
		unlock = "unlock"
	)
	short := message("m1", "the body")
	for _, c := range []struct {
		name   string
		f      *fake
		m      Message
		calls  string
		result string
	}{
		{"submitted", newFake(t, "claude"), short,
			lock + check + paste + thawed + again + check + enter + thawed + unlock,
			`submitted, written paste and Enter: Enter written; delivery is confirmed only by the conversation file; before: state idle (report idle [app claude-code]; title no mark; screen composer [empty; mode manual]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 120x36 alt true cursor 2,33 last-row 35; after: state idle (report idle [app claude-code]; title no mark; screen composer [holds text; mode manual]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0.15s, screen quiet 145ms, composer true empty false cursor-in true header true marker false, screen 120x36 alt true cursor 10,33 last-row 35`},
		{"submitted, codex", newFake(t, "codex"), short,
			lock + check + paste + thawed + again + check + enter + thawed + unlock,
			`submitted, written paste and Enter: Enter written; delivery is confirmed only by the conversation file; before: state idle (report idle [app codex]; title no mark; screen composer [empty]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 120x36 alt true cursor 2,32 last-row 35; after: state idle (report idle [app codex]; title no mark; screen composer [holds text]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0.15s, screen quiet 145ms, composer true empty false cursor-in true header true marker false, screen 120x36 alt true cursor 10,32 last-row 35`},
		{"submitted, 2.1.351", newFake351(t), short,
			lock + check + paste + thawed + again + check + enter + thawed + unlock,
			`submitted, written paste and Enter: Enter written; delivery is confirmed only by the conversation file; before: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [empty; mode acceptEdits]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 80x24 alt true cursor 2,21 last-row 23; after: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [holds text; state not shown; mode acceptEdits]; process running), idle from the report alone, parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0.15s, screen quiet 145ms, composer true empty false cursor-in true header true marker false, screen 80x24 alt true cursor 10,21 last-row 23`},
		{"a draft", newFake351(t).withDraft("a draft of the owner", time.Hour), short,
			lock + check + thawed + unlock,
			`not idle, written nothing: composer not empty; before: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [holds text; state not shown; mode acceptEdits]; process running), idle from the report alone, parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty false cursor-in true header false marker false, failed: composer not empty, screen hides the state, idle rests on the report alone, screen 80x24 alt true cursor 22,21 last-row 23; after: not read`},
		{"this message, left in the composer", newFake351(t).withDraft(short.Text, time.Hour), short,
			lock + check + thawed + unlock,
			`not idle, written nothing: composer not empty; before: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [holds text; state not shown; mode acceptEdits]; process running), idle from the report alone, parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty false cursor-in true header false marker false, failed: composer not empty, screen hides the state, idle rests on the report alone, screen 80x24 alt true cursor 10,21 last-row 23; after: not read`},
		{"a client that works", newFake351(t).setMode(mWorking), short,
			lock + check + thawed + unlock,
			`not idle, written nothing: state working; before: state working (report working [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen working; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, failed: state working, screen 80x24 alt true cursor 2,21 last-row 23; after: not read`},
		{"a dialog", newFake(t, "claude").setMode(mDialog), short,
			lock + check + thawed + unlock,
			`blocked, written nothing: blocked; before: state blocked (report blocked [app claude-code]; title no mark; screen dialog [Do you want to, ??? N., Esc to cancel]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer false empty false cursor-in false header false marker false, failed: blocked, composer not empty, cursor outside the composer, screen 120x36 alt true cursor 1,18 last-row 19; after: not read`},
		{"output not yet read", newFake(t, "claude").at(stepFrozen1, evStartWorking), short,
			lock + check + thawed + unlock,
			`not idle, written nothing: output not yet read; before: state idle (report idle [app claude-code]; title no mark; screen composer [empty; mode manual]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, failed: output not yet read, screen 120x36 alt true cursor 2,33 last-row 35; after: not read`},
		{"the screen does not settle", newFake(t, "codex").at(stepStart, evNoise(100, 30*time.Millisecond)), short,
			lock + unlock,
			`not idle, written nothing: the screen did not settle in time; before: not read; after: not read`},
		{"the paste write fails", newFake(t, "claude").at(stepFrozen1, evFailWrite), short,
			lock + check + paste + thawed + unlock,
			`died, written unknown: paste write: fake: write failed; before: state idle (report idle [app claude-code]; title no mark; screen composer [empty; mode manual]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 120x36 alt true cursor 2,33 last-row 35; after: not read`},
		{"a dialog after the paste", newFake(t, "codex").at(stepSettle2, evOpenDialog), short,
			lock + check + paste + thawed + again + check + thawed + unlock,
			`not submitted, written paste: blocked; before: state idle (report idle [app codex]; title no mark; screen composer [empty]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 120x36 alt true cursor 2,32 last-row 35; after: state blocked (report blocked [app codex]; title action required; screen dialog [Would you like to, ??? N., Press enter to confirm]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0.15s, screen quiet 145ms, composer false empty false cursor-in false header false marker false, failed: blocked, no composer, the composer does not hold the header, cursor outside the composer, screen 120x36 alt true cursor 119,35 last-row 35`},
		{"the session dies after the paste", newFake(t, "claude").at(stepSettle2, evDie), short,
			lock + check + paste + thawed + again + unlock,
			`died, written unknown: settle after the paste: fake: the session died; before: state idle (report idle [app claude-code]; title no mark; screen composer [empty; mode manual]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 120x36 alt true cursor 2,33 last-row 35; after: not read`},
		{"the Enter write fails", newFake351(t).at(stepFrozen2, evFailWrite), short,
			lock + check + paste + thawed + again + check + enter + thawed + unlock,
			`died, written unknown: Enter write: fake: write failed; before: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [empty; mode acceptEdits]; process running), parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0s, screen quiet 1h0m0s, composer true empty true cursor-in true header false marker false, screen 80x24 alt true cursor 2,21 last-row 23; after: state idle (report idle [app claude-code]; title no mark [title has no leading glyph: it shows neither idle nor busy]; screen composer [holds text; state not shown; mode acceptEdits]; process running), idle from the report alone, parser ground true, frame open false, bracketed paste true, owner quiet 1h0m0.15s, screen quiet 145ms, composer true empty false cursor-in true header true marker false, screen 80x24 alt true cursor 10,21 last-row 23`},
		{"a refused text", newFake(t, "claude"), Message{Text: "a\x1b", Header: "a\x1b"},
			"",
			`refused text, written nothing: text holds a character that is not printable; before: not read; after: not read`},
	} {
		log := &callLog{Session: c.f, start: c.f.clock}
		o := testOptions(c.f)
		o.ExpectedMode = c.f.expected
		// Not even a version that had a key gets one without a removal.
		o.Removal, o.testClearKey = nil, ctrlU
		res := Deliver(context.Background(), log, c.m, o)
		if res.Keys != 0 || res.HeldText || len(c.f.keys) != 0 {
			t.Errorf("%s: %d removal keys, HeldText %t", c.name, res.Keys, res.HeldText)
		}
		if got := strings.Join(log.calls, " "); got != strings.TrimSpace(c.calls) {
			t.Errorf("%s: the calls are\n%s\nwant\n%s", c.name, got, c.calls)
		}
		if got := res.Readings(); got != c.result {
			t.Errorf("%s: the result is\n%s\nwant\n%s", c.name, got, c.result)
		}
	}
}
