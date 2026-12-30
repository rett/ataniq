package inject

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
	"ataniq/internal/inject/versions"
)

var (
	// oldMsg is the caller's earlier message, of three rows, and newMsg the one
	// it sends now.
	oldMsg = message("m1", "Please read the notes.\nTell me what comes next.")
	newMsg = message("m2", "a new message\nof two lines")
)

// oldMarker is a marker with the lines the tests say the caller's paste had. The
// client has given it another number since.
const oldMarker = "[Pasted text #7 +5 lines]"

// recordedClears are the recorded sessions in which a client got one Ctrl+U after
// another: what the composer held, the removal of it, and the screens, the first
// before any key and each other after one more. Two sessions can share a screen.
var recordedClears = func() []recordedClear {
	const header = "[ataniq-msg id=sample-1 from=ataniq kind=desk]"
	rows := header + "\nPlease read the notes.\nTell me what comes next."
	line := "One long line for the test:"
	for i := range 40 {
		line += fmt.Sprintf(" word%02d", i)
	}
	points := Removal{
		Text:   header + "\nThe first point.\nThe second point.\nThe third point.\nThe fourth point.\nThe last point.",
		Marker: true, MarkerLines: 5,
	}
	return []recordedClear{
		{"three rows", rows, "", Removal{Text: rows}, []string{"offline-paste-three-lines",
			"offline-clear-rows-1", "offline-clear-rows-2", "offline-clear-rows-3", "offline-clear-rows-4", "offline-clear-rows-5"}},
		{"a wrapped line", line, "", Removal{Text: line}, []string{"offline-clear-long",
			"offline-clear-long-1", "offline-clear-long-2", "offline-clear-long-3", "offline-clear-long-4", "offline-clear-rows-5"}},
		{"a marker", "", "[Pasted text #1 +5 lines]", points, []string{"offline-paste-collapsed", "offline-clear-rows-5"}},
		{"three rows after an interrupt", rows, "", Removal{Text: rows}, []string{"offline-paste-three-lines",
			"offline-clear-rows-1", "offline-clear-rows-2", "offline-clear-rows-3", "offline-clear-rows-4", "offline-interrupted-cleared"}},
		{"a marker after an interrupt", "", "[Pasted text #2 +5 lines]", points, []string{"offline-marker-back", "offline-interrupted-cleared"}},
	}
}()

// recordedBlanks are such sessions with a text whose rows, or whose end, have blanks
// behind them. All end in the same empty composer.
var recordedBlanks = func() []recordedClear {
	words := strings.Fields("alpha bravo charlie delta echo foxtrot golf hotel india juliet kilo lima mike " +
		"november oscar papa quebec romeo sierra tango uniform victor whiskey xray yankee zulu")
	line := func(blanks, n int) string {
		return strings.Join(slices.Concat(words, words)[:n], strings.Repeat(" ", blanks))
	}
	return []recordedClear{
		recordedText("two blanks between the words", line(2, 35), "two-blanks", "two-blanks-1", "two-blanks-2", "two-blanks-3"),
		recordedText("three blanks between the words", line(3, 31), "three-blanks", "three-blanks-1", "three-blanks-2", "three-blanks-3"),
		recordedText("a blank at the end", "please read the notes and say what is in them ", "end-blank"),
		recordedText("a blank at the end of a wrapped line", line(1, 31)+" ", "end-blank-wrapped", "end-blank-wrapped-1", "end-blank-wrapped-2"),
		recordedText("two blanks after each full stop", "Read the notes.  Then write a short answer for the reader.  Keep it plain.  "+
			"Do not change any file.  When all is done, say so in one line.  Wait for the next message.", "mixed", "mixed-1", "mixed-2"),
		// Its last row alone is the same screen as that of the wrapped line above.
		recordedText("an empty row between two wrapped lines", line(1, 23)+"\n\n"+line(2, 20),
			"break", "break-1", "break-2", "break-3", "break-4", "end-blank-wrapped-2"),
	}
}()

// recordedLongWords are such sessions with a word longer than a row.
var recordedLongWords = []recordedClear{
	recordedText("a long word in a line", "look at "+strings.Repeat("a", 100)+" and say what it is", "long-word", "long-word-1"),
	recordedText("a long word alone", strings.Repeat("b", 200), "only-long-word", "only-long-word-1", "only-long-word-2"),
}

// recordedText is a session with a text of the caller's. Its screens are given without
// the beginning of their names, and without the empty composer at the end.
func recordedText(name, text string, screens ...string) recordedClear {
	c := recordedClear{name: name, text: text, removal: Removal{Text: text}}
	for _, s := range append(screens, "rows-5") {
		c.screens = append(c.screens, "offline-clear-"+s)
	}
	return c
}

type recordedClear struct {
	name, text, marker string
	removal            Removal
	screens            []string
}

// playing makes the session show recorded screens: the first now, and the next one
// after each Ctrl+U. The last is an empty composer, and the fake goes on from there.
func (f *fake) playing(screens []string) *fake {
	f.emu.snap = recordedSnap(f.t, screens[0], true)
	rest := screens[1:]
	f.onKey = func(f *fake) {
		snap := recordedSnap(f.t, rest[0], true)
		if rest = rest[1:]; len(rest) == 0 {
			f.draft, f.marker, f.pending, f.cut, f.onKey = "", "", "", true, nil
		}
		f.push(f.echoDelay, func(e *emuState) { e.snap = snap })
	}
	return f
}

// TestRemovalRecorded: over the recorded screens the removal takes as many keys as
// the recording did, and the new message follows.
func TestRemovalRecorded(t *testing.T) { removesRecorded(t, recordedClears) }

// TestRemovalBlanksRecorded: the same where the text has blanks at the end of a row.
func TestRemovalBlanksRecorded(t *testing.T) { removesRecorded(t, recordedBlanks) }

// TestRemovalLongWord: the same where a word longer than a row is cut at the edge and
// the cursor stands right behind the full row.
func TestRemovalLongWord(t *testing.T) { removesRecorded(t, recordedLongWords) }

// removesRecorded removes the text of each session, on its recorded screens and on
// those of the fake client. A removal that has begun goes on from every screen, and one
// that has not touches none but the first.
func removesRecorded(t *testing.T, sessions []recordedClear) {
	for _, c := range sessions {
		t.Run(c.name, func(t *testing.T) {
			last := len(c.screens) - 1
			start := func(i int, begun bool) *fake {
				m := c.removal
				m.Begun = begun
				f := newFake351(t).removing(m)
				f.clearKey = ctrlU
				if i < last {
					f.playing(c.screens[i:])
				} else {
					f.emu.snap = recordedSnap(t, c.screens[i], true)
				}
				return f
			}
			f := start(0, false)
			wantSent(t, f, deliver(t, f, newMsg), last)
			for i := range c.screens {
				f := start(i, true)
				wantSent(t, f, deliver(t, f, newMsg), last-i)
				if i == 0 || i == last {
					continue
				}
				f = start(i, false)
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
				if !res.HeldText {
					t.Errorf("screen %d, none begun: %s", i, res.Readings())
				}
			}
			// The fake client, from the same text.
			f = newFake351(t).holding(c.text, c.marker).removing(c.removal)
			f.clearKey = ctrlU
			wantSent(t, f, deliver(t, f, newMsg), last)
			// Without the key nothing is written over any of them.
			for i := range last {
				f := start(i, true)
				f.clearKey = ""
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
			}
		})
	}
}

// TestRemovalBlanksForeign: over the same screens no key is written when the cursor is
// a column off, when a person typed a blank or a letter that the text does not have
// there, or when the text is another one. It holds for a removal that has begun and for
// one that has not.
func TestRemovalBlanksForeign(t *testing.T) {
	const cursor = "cursor not at the end of the composer"
	sessions := slices.Concat(recordedBlanks, recordedLongWords)
	unseen := 0
	for _, c := range sessions {
		for i, name := range c.screens[:len(c.screens)-1] {
			for _, begun := range []bool{false, true} {
				// refused runs the fence over the recorded screen after change, with the
				// caller's text own.
				refused := func(what, own string, change func(*fake)) {
					t.Helper()
					f := newFake351(t).removing(Removal{Text: own, Begun: begun})
					f.clearKey = ctrlU
					f.emu.snap = recordedSnap(t, name, true)
					change(f)
					res := deliver(t, f, newMsg)
					if res.Outcome != OutcomeNotIdle || res.Keys != 0 || len(f.keys)+len(f.writes) != 0 {
						t.Errorf("%s, begun %t, %s: %s", name, begun, what, res.Readings())
					}
					// The text itself is the caller's, so the cursor alone refuses.
					if own == c.text && strings.HasPrefix(what, "cursor") && (begun || i == 0) && !slices.Equal(res.Before.Failed, []string{cursor}) {
						t.Errorf("%s, begun %t, %s: failed %q", name, begun, what, res.Before.Failed)
					}
				}
				refused("cursor one column left", c.text, func(f *fake) { f.emu.snap.CursorX-- })
				refused("cursor one column right", c.text, func(f *fake) { f.emu.snap.CursorX++ })

				// typed is the screen the fake client draws with another text in the
				// composer. TestFakeClearIsRecorded holds that it draws the recorded one
				// for what the keys have left.
				left := newFake351(t).holding(c.text, "")
				for range i {
					left.onClear()
				}
				left.sync()
				typed := func(what, draft string) {
					t.Helper()
					now := newFake351(t).holding(draft, "").emu.snap
					if now.CursorX == left.emu.snap.CursorX && composerOf(now) == composerOf(left.emu.snap) {
						// The blanks of the text went past the edge, and the fake shows no more
						// behind them: this is the recorded screen.
						unseen++
						return
					}
					refused(what, c.text, func(f *fake) { f.emu.snap = now })
				}
				typed("a typed blank", left.draft+" ")
				typed("three typed blanks", left.draft+"   ")
				typed("a typed line break behind a blank", left.draft+" \n\n\n")
				typed("a typed letter", left.draft+"Q")
				typed("a letter behind a typed blank", left.draft+" Q")
				typed("a letter before the text", "Q"+left.draft)
				typed("another letter in the text", "Q"+left.draft[1:])

				// The texts of the other sessions. Some have the same words, with another
				// number of blanks between them.
				for _, other := range sessions {
					if !slices.Contains(other.screens, name) {
						refused("the text of "+other.name, other.text, func(*fake) {})
					}
				}
			}
		}
	}
	// One and three more blanks, on two screens, begun and not.
	if unseen != 8 {
		t.Errorf("a typed blank did not show %d times, want 8", unseen)
	}
}

// composerOf is the text of a screen from the upper rule of the composer down.
func composerOf(s screen.Snapshot) string {
	rows := strings.Split(s.Text, "\n")
	upper := len(rows) - 3
	for !strings.HasPrefix(rows[upper], "──") {
		upper--
	}
	return strings.Join(rows[upper:], "\n")
}

// TestRemovalEmptyRows: how many empty rows the composer may have behind the text.
func TestRemovalEmptyRows(t *testing.T) {
	eachClear(t, func(t *testing.T, make func() *fake) {
		full := strings.Repeat("w", make().boxWidth())
		for _, c := range []struct {
			name, text, holds string
			keys              int // 0: refused
		}{
			{"a blank past the edge", full + " next", full + " ", 1},
			{"a blank up to the edge", full[1:] + " next", full[1:] + " ", 1},
			{"a line break behind a full row", full + "\nnext", full + "\n", 2},
			{"a blank past the edge, then a line break", full + " \nnext", full + " \n", 2},
			{"two line breaks", "one\n\ntwo", "one\n\n", 3},

			{"no blank, a full row", full + "next", full + "\n", 0},
			{"a blank that fits", full[1:] + " next", full[1:] + "\n", 0},
			{"a blank between words", "one two", "one\n", 0},
			{"a line break too many", "one\ntwo", "one\n\n", 0},
			{"one too many behind a blank past the edge", full + " next", full + " \n", 0},
			{"one too many behind both", full + " \nnext", full + " \n\n", 0},
			{"a line break behind the whole text", "one two", "one two\n", 0},
			{"a missing blank", "one two", "one", 0},
			{"a missing blank of three", "one   two", "one  ", 0},
			{"a missing blank at the end", "one two ", "one two", 0},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := make().holding(c.holds, "").removing(Removal{Text: c.text, Begun: true})
				res := deliver(t, f, newMsg)
				if c.keys > 0 {
					wantSent(t, f, res, c.keys)
					return
				}
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
				if want := []string{"cursor not at the end of the composer"}; !slices.Equal(res.Before.Failed, want) {
					t.Errorf("failed %q", res.Before.Failed)
				}
			})
		}
	})
}

// TestRemovalWrappedAndBroken: a message with a wrapped line and a hard break. No
// recording has both. The wrapped line takes the five keys of its recording, and the
// other line the two of a row in the recording of three rows.
func TestRemovalWrappedAndBroken(t *testing.T) {
	line := recordedClears[1].text
	for name, text := range map[string]string{
		"the wrapped line last":  oldMsg.Header + "\n" + line,
		"the wrapped line first": line + "\nTell me what comes next.",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake351(t).holding(text, "").removing(Removal{Text: text})
			f.clearKey = ctrlU
			if rows := len(wrap(text, f.boxWidth())); rows != 6 {
				t.Fatalf("the composer has %d rows", rows)
			}
			wantSent(t, f, deliver(t, f, newMsg), 5+2)
			// It goes on from wherever it stopped.
			for n := 1; n < 5+2; n++ {
				f := newFake351(t).holding(text, "").removing(Removal{Text: text}).at(keySettleStep(n), evStartWorking)
				f.clearKey = ctrlU
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, n, true)
				f.nextFence()
				f.becomeIdle()
				f.removing(res.Pasted)
				wantSent(t, f, deliver(t, f, newMsg), 5+2-n)
			}
		})
	}
}

// holding puts text and a marker in the composer of an idle agent, an hour ago.
func (f *fake) holding(draft, marker string) *fake {
	f.withDraft(draft, time.Hour)
	f.marker, f.pending = marker, draft+marker
	f.sync()
	return f
}

// removing gives the fence the caller's earlier text.
func (f *fake) removing(m Removal) *fake {
	f.removal = &m
	return f
}

// wantKeys checks how many removal keys reached the session, and that they are the
// only writes when nothing is to follow them.
func wantKeys(t *testing.T, f *fake, res Result, keys int, only bool) {
	t.Helper()
	if len(f.keys) != keys || res.Keys != keys {
		t.Errorf("%d removal keys, the result says %d, want %d: %s", len(f.keys), res.Keys, keys, res.Readings())
	}
	if only && len(f.writes) != 0 {
		t.Errorf("%d other writes", len(f.writes))
	}
}

// wantSent checks that the new message, and nothing else, was submitted.
func wantSent(t *testing.T, f *fake, res Result, keys int) {
	t.Helper()
	wantResult(t, res, WrittenPasteAndEnter, OutcomeSubmitted)
	wantKeys(t, f, res, keys, false)
	if len(f.submissions) != 1 || f.submissions[0] != newMsg.Text {
		t.Errorf("submissions %q", f.submissions)
	}
	if len(f.writes) != 2 || f.writes[0].data != pasteBytes(newMsg) || f.writes[1].data != "\r" {
		t.Errorf("writes %+v", f.writes)
	}
	if b := res.Before; !b.Passed() || !b.Screen.ComposerEmpty || b.Screen.StateHidden || b.ReportOnly {
		t.Errorf("the first check read %s", b)
	}
}

// TestRemovalOwnText: the caller's text goes, one key at a time, and the new message
// follows.
func TestRemovalOwnText(t *testing.T) {
	rows := func(n int) string {
		return oldMsg.Header + strings.Repeat("\na row of the body", n-1)
	}
	eachClear(t, func(t *testing.T, make func() *fake) {
		for _, c := range []struct {
			name          string
			text, marker  string
			removal       Removal
			rows, removed int
		}{
			{"one row", oldMsg.Header, "", Removal{Text: oldMsg.Header}, 1, 1},
			{"three rows", oldMsg.Text, "", Removal{Text: oldMsg.Text}, 3, 5},
			{"a wrapped row", oldMsg.Header + " " + strings.Repeat("a word and ", 8) + "the end", "",
				Removal{Text: oldMsg.Header + " " + strings.Repeat("a word and ", 8) + "the end"}, 2, 2},
			{"a blank row between", oldMsg.Header + "\n\n\n\nthe end", "", Removal{Text: oldMsg.Header + "\n\n\n\nthe end"}, 5, 6},
			{"a marker with another number", "", oldMarker, Removal{Text: rows(6), Marker: true, MarkerLines: 5}, 1, 1},
			{"twelve rows", rows(12), "", Removal{Text: rows(12)}, 12, 23},
			// Shown whole, though the paste was seen as a marker.
			{"the text of a marker", oldMsg.Text, "", Removal{Text: oldMsg.Text, Marker: true, MarkerLines: 5}, 3, 5},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := make().holding(c.text, c.marker).removing(c.removal)
				if got := len(wrap(c.text+c.marker, f.boxWidth())); got != c.rows {
					t.Fatalf("the composer has %d rows, want %d", got, c.rows)
				}
				res := deliver(t, f, newMsg)
				wantSent(t, f, res, c.removed)
				// A look, a key and a Settle in turn, then the longer Settle and
				// the checks as ever.
				if f.looks != c.removed+1 || f.settles != 2 || f.frozens != 2 || len(f.clearArg) != c.removed+1 {
					t.Errorf("looks %d, settles %d and %d, checks %d", f.looks, len(f.clearArg), f.settles, f.frozens)
				}
				for i, arg := range f.clearArg {
					want := [3]time.Duration{50 * time.Millisecond, 50 * time.Millisecond, time.Second}
					if i == c.removed {
						want[0] = 300 * time.Millisecond
					}
					if arg != want {
						t.Errorf("settle %d of the removal is %v, want %v", i+1, arg, want)
					}
				}
			})
		}
		t.Run("an empty composer", func(t *testing.T) {
			f := make().removing(Removal{Text: oldMsg.Text})
			res := deliver(t, f, newMsg)
			wantSent(t, f, res, 0)
			if f.looks != 1 || f.settles != 2 || len(f.clearArg) != 0 || f.frozens != 2 {
				t.Errorf("looks %d, settles %d and %d, checks %d", f.looks, f.settles, len(f.clearArg), f.frozens)
			}
		})
	})
}

// TestRemovalRefusals: each condition refuses alone. The text stays as it is, and
// the failed conditions are exactly the ones named.
func TestRemovalRefusals(t *testing.T) {
	const (
		held   = "the composer holds text that is not removed"
		cursor = "cursor not at the end of the composer"
	)
	own := Removal{Text: oldMsg.Text}
	marked := Removal{Text: oldMsg.Text, Marker: true, MarkerLines: 5}
	type refusal struct {
		name    string
		removal Removal
		set     func(*fake)
		failed  []string
	}
	// texts are composers that hold something that is not the caller's.
	texts := []refusal{
		{"another text", own, func(f *fake) { f.holding("a draft of the owner", "") }, []string{held}},
		{"a character before", own, func(f *fake) { f.holding("x"+oldMsg.Text, "") }, []string{held}},
		{"a character behind", own, func(f *fake) { f.holding(oldMsg.Text+"x", "") }, []string{held}},
		{"a character changed", own, func(f *fake) { f.holding(strings.Replace(oldMsg.Text, "notes", "votes", 1), "") }, []string{held}},
		{"another message's header", own, func(f *fake) { f.holding(strings.Replace(oldMsg.Text, "id=m1", "id=m3", 1), "") }, []string{held}},
		{"the new message", own, func(f *fake) { f.holding(newMsg.Text, "") }, []string{held}},
		{"a beginning, and no removal begun", own, func(f *fake) { f.holding(oldMsg.Header, "") }, []string{held}},
		{"blank rows, and no removal begun", own, func(f *fake) { f.holding("\n", "") }, []string{held}},
		{"a marker with other lines", marked, func(f *fake) { f.holding("", "[Pasted text #1 +6 lines]") }, []string{held}},
		{"a marker without lines", marked, func(f *fake) { f.holding("", "[Pasted text #1]") }, []string{held}},
		{"two markers", marked, func(f *fake) { f.holding(oldMarker, oldMarker) }, []string{held}},
		{"text before the marker", marked, func(f *fake) { f.holding("and ", oldMarker) }, []string{held}},
		{"a marker, and none was seen", own, func(f *fake) { f.holding("", oldMarker) }, []string{held}},
		{"a marker, and none was seen, its lines given", Removal{Text: oldMsg.Text, MarkerLines: 5}, func(f *fake) { f.holding("", oldMarker) }, []string{held}},
		{"no earlier text", Removal{}, func(f *fake) { f.holding(oldMsg.Text, "") }, []string{held}},
		{"no earlier text, a marker", Removal{Marker: true, MarkerLines: 5}, func(f *fake) { f.holding("", oldMarker) }, []string{held}},
		{"no earlier text, one begun", Removal{Begun: true}, func(f *fake) { f.holding("\n", "") }, []string{held}},
		{"an earlier text of blanks", Removal{Text: " \n ", Begun: true}, func(f *fake) { f.holding("\n", "") }, []string{held}},
		{"an earlier text over the limit", Removal{Text: strings.Repeat("x", MaxTextBytes+1), Begun: true}, func(f *fake) { f.holding("xxx", "") }, []string{held}},
		{"an earlier text with a control character", Removal{Text: oldMsg.Text + "\x1b", Begun: true}, func(f *fake) { f.holding(oldMsg.Text, "") }, []string{held}},
		{"an empty key", own, func(f *fake) { f.holding(oldMsg.Text, ""); f.clearKey = "" }, []string{held}},
		{"an empty key, a marker", marked, func(f *fake) { f.holding("", oldMarker); f.clearKey = "" }, []string{held}},
		// What follows the content can fail as well: the text still stays. A check that
		// says the reading is out of date is in TestRemovalHeldStale.
		{"an empty key, the owner typed", own, func(f *fake) {
			f.holding(oldMsg.Text, "")
			f.clearKey, f.ownerLast = "", f.clock.Add(-time.Second)
		}, []string{held, "the owner typed too recently"}},
		{"another text of thirteen rows", own, func(f *fake) {
			f.holding(strings.Repeat("a row\n", 12)+"end", "")
		}, []string{held, "the composer has too many rows"}},
		{"another text, the cursor not at the end", own, func(f *fake) {
			f.holding("a draft of the owner", "")
			f.emu.snap.CursorX--
		}, []string{held, cursor}},
		{"another text, the deadline near", own, func(f *fake) {
			f.holding("a draft of the owner", "")
			f.limit = 4*time.Second - time.Millisecond
		}, []string{held, "the deadline is too near for a removal key"}},
	}
	// states are composers that hold the caller's text, and something else refuses.
	states := []refusal{
		{"cursor not at the end", own, func(f *fake) { f.emu.snap.CursorX-- }, []string{cursor}},
		{"cursor on the row above", own, func(f *fake) { f.emu.snap.CursorY-- }, []string{cursor}},
		{"cursor one column behind the end, and no removal begun", own, func(f *fake) { f.emu.snap.CursorX++ }, []string{cursor}},
		{"hidden cursor", own, func(f *fake) { f.emu.snap.CursorHidden = true }, []string{"state unknown", cursor}},
		{"a turn by the report", own, func(f *fake) { f.emu.status.Report.State = osc7501.StateWorking }, []string{"state working"}},
		{"a turn by the working line", own, func(f *fake) { f.mode = mWorking; f.emu.snap = f.snapshot() }, []string{"state working", "the screen shows a turn"}},
		{"a turn by Pending", own, func(f *fake) { f.at(lookStep(1), evStartWorking) }, []string{"output not yet read"}},
		{"a dialog", own, func(f *fake) { f.at(stepStart, evAnyDialog) }, []string{"blocked", "no composer", cursor, "the screen changed too recently"}},
		{"a dialog by the report", own, func(f *fake) { f.emu.status.Report.State = osc7501.StateBlocked }, []string{"blocked"}},
		{"a dialog by Pending", own, func(f *fake) { f.at(lookStep(1), evAnyDialog) }, []string{"output not yet read"}},
		{"a background task", own, func(f *fake) { f.emu.status.OpenTasks = 1 }, []string{"state working"}},
		{"a stale report", own, func(f *fake) { f.emu.status.Stale = true }, []string{"state unknown"}},
		{"another mode", own, func(f *fake) { f.expected = "other" }, []string{"state unknown"}},
		{"the session ended", own, func(f *fake) { f.ended = true }, []string{"session ended", "state ended"}},
		{"parser not at ground", own, func(f *fake) { f.emu.term.ParserGround = false }, []string{"parser not at ground"}},
		{"an open frame", own, func(f *fake) { f.emu.term.FrameOpen = true }, []string{"2026 frame open"}},
		{"bracketed paste off", own, func(f *fake) { f.emu.term.BracketedPaste = false }, []string{"bracketed paste off"}},
		{"thirteen rows", Removal{Text: strings.Repeat("a row\n", 12) + "end"}, func(f *fake) { f.holding(f.removal.Text, "") }, []string{"the composer has too many rows"}},
		{"the owner typed", own, func(f *fake) { f.ownerLast = f.clock.Add(-1900 * time.Millisecond) }, []string{"the owner typed too recently"}},
		{"the screen changed", own, func(f *fake) { f.emu.changed = f.clock.Add(-200 * time.Millisecond) }, []string{"the screen changed too recently"}},
		{"the deadline near", own, func(f *fake) { f.limit = 4*time.Second - time.Millisecond }, []string{"the deadline is too near for a removal key"}},
		{"cancelled", own, func(f *fake) { f.at(lookStep(1), evCancel) }, []string{"cancelled"}},
		// Nothing is said of the text when something before it refuses too.
		{"another text and a turn", own, func(f *fake) {
			f.holding("a draft of the owner", "")
			f.emu.status.Report.State = osc7501.StateWorking
		}, []string{"state working", held}},
		{"an empty key and an open frame", own, func(f *fake) { f.clearKey, f.emu.term.FrameOpen = "", true }, []string{"2026 frame open", held}},
	}
	eachClear(t, func(t *testing.T, make func() *fake) {
		for i, c := range slices.Concat(texts, states) {
			t.Run(c.name, func(t *testing.T) {
				f := make().holding(oldMsg.Text, "").removing(c.removal)
				c.set(f)
				draft, marker := f.draft, f.marker
				res := deliver(t, f, newMsg)
				want := OutcomeNotIdle
				if c.failed[0] == "blocked" {
					want = OutcomeBlocked
				}
				wantResult(t, res, WrittenNothing, want)
				wantKeys(t, f, res, 0, true)
				if !slices.Equal(res.Before.Failed, c.failed) || res.Detail != c.failed[0] {
					t.Errorf("detail %q, failed %q, want %q", res.Detail, res.Before.Failed, c.failed)
				}
				if res.HeldText != (i < len(texts)) {
					t.Errorf("HeldText is %t", res.HeldText)
				}
				if f.draft != draft || f.marker != marker || len(f.agentLog) != 0 || f.frozens != 0 {
					t.Errorf("the composer holds %q, the agent got %q", f.draft+f.marker, f.agentLog)
				}
			})
		}
		// The screen can show the task itself, where a screen of it is recorded.
		t.Run("a background task on the screen", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own)
			if f.base != nil {
				t.Skip("no such screen of this version is recorded")
			}
			f.mode = mBackground
			f.sync()
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 0, true)
			if want := []string{"state working", "the screen shows a background task"}; !slices.Equal(res.Before.Failed, want) || res.HeldText {
				t.Errorf("failed %q, HeldText %t", res.Before.Failed, res.HeldText)
			}
		})
	})
}

// TestRemovalHeldStale: a look that finds text which is not removed, and after it a
// reason why its reading may be out of date, does not say that text is in the way. The
// detail is that reason.
func TestRemovalHeldStale(t *testing.T) {
	const (
		held    = "the composer holds text that is not removed"
		typed   = "the owner typed too recently"
		changed = "the screen changed too recently"
		unread  = "output not yet read"
	)
	recent := func(f *fake) { f.emu.changed = f.clock.Add(-200 * time.Millisecond) }
	eachClear(t, func(t *testing.T, make func() *fake) {
		for _, c := range []struct {
			name   string
			set    func(*fake)
			detail string
			failed []string
		}{
			{"a turn by Pending", func(f *fake) { f.at(lookStep(1), evStartWorking) }, unread, []string{held, unread}},
			{"a dialog by Pending", func(f *fake) { f.at(lookStep(1), evAnyDialog) }, unread, []string{held, unread}},
			{"cancelled", func(f *fake) { f.at(lookStep(1), evCancel) }, "cancelled", []string{held, "cancelled"}},
			{"the deadline passed", func(f *fake) { f.at(lookStep(1), evClockJump) }, "deadline passed", []string{held, "deadline passed"}},
			{"the screen changed", recent, changed, []string{held, changed}},
			{"the screen changed, then output", func(f *fake) {
				recent(f)
				f.at(lookStep(1), evStartWorking)
			}, changed, []string{held, changed, unread}},
			{"the owner typed, then output", func(f *fake) {
				f.ownerLast = f.clock.Add(-time.Second)
				f.at(lookStep(1), evStartWorking)
			}, unread, []string{held, typed, unread}},
		} {
			for name, fill := range map[string]func(*fake){
				"another text": func(f *fake) { f.holding("a draft of the owner", "") },
				"no key":       func(f *fake) { f.holding(oldMsg.Text, ""); f.clearKey = "" },
			} {
				t.Run(c.name+", "+name, func(t *testing.T) {
					f := make().removing(Removal{Text: oldMsg.Text})
					fill(f)
					c.set(f)
					res := deliver(t, f, newMsg)
					wantResult(t, res, WrittenNothing, OutcomeNotIdle)
					wantKeys(t, f, res, 0, true)
					if res.HeldText || res.Detail != c.detail || !slices.Equal(res.Before.Failed, c.failed) {
						t.Errorf("HeldText %t, detail %q, failed %q, want %q and %q", res.HeldText, res.Detail, res.Before.Failed, c.detail, c.failed)
					}
				})
			}
		}
	})
}

// TestRemovalStops: what happens between two keys stops the next one.
func TestRemovalStops(t *testing.T) {
	own := Removal{Text: oldMsg.Text}
	change := func(mut func(*emuState)) func(*fake) {
		return func(f *fake) { f.push(f.echoDelay, mut) }
	}
	eachClear(t, func(t *testing.T, make func() *fake) {
		for _, c := range []struct {
			name    string
			at      step
			do      func(*fake)
			keys    int
			outcome Outcome
			detail  string
		}{
			{"another text", keySettleStep(1), evReplaceDraft, 1, OutcomeNotIdle, "the composer holds other text after a removal key"},
			{"a character behind", keySettleStep(2), func(f *fake) { f.draft += "x"; f.draw(f.echoDelay, false) }, 2, OutcomeNotIdle, "the composer holds other text after a removal key"},
			{"a marker", keySettleStep(1), func(f *fake) { f.draft, f.marker = "", oldMarker; f.draw(f.echoDelay, false) }, 1, OutcomeNotIdle, "the composer holds other text after a removal key"},
			{"cursor not at the end", keySettleStep(2), change(func(e *emuState) { e.snap.CursorX-- }), 2, OutcomeNotIdle, "cursor not at the end of the composer"},
			{"cursor one column behind the end", keySettleStep(2), change(func(e *emuState) { e.snap.CursorX++ }), 2, OutcomeNotIdle, "cursor not at the end of the composer"},
			{"cursor two columns behind the end", keySettleStep(2), change(func(e *emuState) { e.snap.CursorX += 2 }), 2, OutcomeNotIdle, "cursor not at the end of the composer"},
			{"hidden cursor", keySettleStep(1), change(func(e *emuState) { e.snap.CursorHidden = true }), 1, OutcomeNotIdle, "state unknown"},
			{"a turn", keySettleStep(1), evStartWorking, 1, OutcomeNotIdle, "state working"},
			{"a turn by the report", keySettleStep(1), evReport(osc7501.StateWorking, false, 0), 1, OutcomeNotIdle, "state working"},
			{"a turn by the working line", keySettleStep(1), evTurn(false), 1, OutcomeNotIdle, "state working"},
			{"a turn by Pending", lookStep(2), evStartWorking, 1, OutcomeNotIdle, "output not yet read"},
			{"a dialog", keySettleStep(1), evAnyDialog, 1, OutcomeBlocked, "blocked"},
			{"a dialog by Pending", lookStep(3), evAnyDialog, 2, OutcomeNotIdle, "output not yet read"},
			{"a background task", keySettleStep(1), evReport(osc7501.StateIdle, false, 1), 1, OutcomeNotIdle, "state working"},
			{"a stale report", keySettleStep(1), evStaleReport, 1, OutcomeNotIdle, "state unknown"},
			{"thirteen rows", keySettleStep(1), func(f *fake) {
				f.draft = oldMsg.Header + strings.Repeat("\n", 12)
				f.draw(f.echoDelay, false)
			}, 1, OutcomeNotIdle, "the composer has too many rows"},
			{"the owner types", keySettleStep(1), evType("x"), 1, OutcomeNotIdle, "the owner typed too recently"},
			{"the screen does not settle", keySettleStep(1), evNoise(100, 30*time.Millisecond), 1, OutcomeNotIdle, "the screen did not settle after a removal key"},
			{"the deadline near", lookStep(2), func(f *fake) { f.clock = f.deadline.Add(-3 * time.Second) }, 1, OutcomeNotIdle, "the deadline is too near for a removal key"},
			{"the deadline passed", lookStep(2), evClockJump, 1, OutcomeNotIdle, "deadline passed"},
			{"4 s after the first key", lookStep(3), func(f *fake) { f.clock = f.keys[0].at.Add(4 * time.Second) }, 2, OutcomeNotIdle, "the removal took too long"},
			{"cancelled", keySettleStep(2), evCancel, 2, OutcomeNotIdle, "cancelled"},
			{"the session ended", keySettleStep(1), evEnded, 1, OutcomeNotIdle, "session ended"},
			{"the first key write fails", lookStep(1), evFailWrite, 1, OutcomeDied, "removal key write: fake: write failed"},
			{"a later key write fails", lookStep(3), evFailWrite, 3, OutcomeDied, "removal key write: fake: write failed"},
			{"the session dies in a write", keyStep(2), evDie, 2, OutcomeDied, "removal key write: fake: the session died"},
			{"the session dies after a key", keySettleStep(1), evDie, 1, OutcomeDied, "settle after a removal key: fake: the session died"},
			{"the session dies before a look", lookStep(2), evDie, 1, OutcomeDied, "look at the composer: fake: the session died"},
			// The composer is empty again, and the first check decides.
			{"a turn, all removed", stepCleared, evStartWorking, 5, OutcomeNotIdle, "state working"},
			{"output, all removed", stepCleared, func(f *fake) { f.push(290*time.Millisecond, func(*emuState) {}) }, 5, OutcomeNotIdle, "the screen changed too recently"},
			{"the owner types, all removed", stepCleared, evType("x"), 5, OutcomeNotIdle, "the owner typed too recently"},
			{"a dialog, all removed", stepFrozen1, evAnyDialog, 5, OutcomeNotIdle, "output not yet read"},
			{"the session dies, all removed", stepCleared, evDie, 5, OutcomeDied, "settle after a removal key: fake: the session died"},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := make().holding(oldMsg.Text, "").removing(own).at(c.at, c.do)
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, c.outcome)
				wantKeys(t, f, res, c.keys, true)
				if res.Detail != c.detail || res.HeldText {
					t.Errorf("detail %q, HeldText %t, want %q", res.Detail, res.HeldText, c.detail)
				}
				if res.Before == nil || res.After != nil || res.State != res.Before.State {
					t.Errorf("the result does not say what decided it: %s", res.Readings())
				}
				if c.keys == 5 && c.outcome == OutcomeNotIdle && !slices.Contains(res.Before.Failed, c.detail) {
					t.Errorf("Before is not the first check: %s", res.Before)
				}
			})
		}

		t.Run("no progress", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own)
			f.onKey = func(*fake) {}
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 2, true)
			if res.Detail != "the removal key changes nothing" {
				t.Errorf("detail %q", res.Detail)
			}
		})
		t.Run("one key without progress", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own)
			f.onKey = func(f *fake) { f.onKey = nil }
			wantSent(t, f, deliver(t, f, newMsg), 6)
		})
		t.Run("24 keys", func(t *testing.T) {
			// Each key changes the composer, and it never becomes empty.
			f := make().holding(oldMsg.Text, "").removing(own)
			f.onKey = func(f *fake) {
				f.draft = oldMsg.Header[:2+len(f.keys)%2]
				f.pending = f.draft
				f.draw(f.echoDelay, false)
			}
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 24, true)
			if res.Detail != "too many removal keys" {
				t.Errorf("detail %q", res.Detail)
			}
		})
		t.Run("4 s", func(t *testing.T) {
			// A slow client: a second for each key.
			f := make().holding(oldMsg.Text, "").removing(own)
			for n := 1; n < 24; n++ {
				f.at(keySettleStep(n), func(f *fake) { f.clock = f.clock.Add(time.Second) })
			}
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 4, true)
			if res.Detail != "the removal took too long" {
				t.Errorf("detail %q", res.Detail)
			}
		})

		// Two looks are no violation. The function of one look run twice is.
		for n := 1; n <= 3; n++ {
			for _, swallow := range []bool{false, true} {
				t.Run("a look run twice", func(t *testing.T) {
					f := make().holding(oldMsg.Text, "").removing(own)
					o := f.options()
					res := Deliver(context.Background(), repeatSession{Session: f, frozenAgain: n, swallow: swallow}, newMsg, o)
					checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline, broken: true})
					wantResult(t, res, WrittenUnknown, OutcomeDied)
					wantKeys(t, f, res, n, true)
					if res.Detail != "holder: a look at the composer was run twice" {
						t.Errorf("detail %q", res.Detail)
					}
				})
			}
		}
		t.Run("a look at another text run twice", func(t *testing.T) {
			f := make().holding("a draft of the owner", "").removing(own)
			res := Deliver(context.Background(), repeatSession{Session: f, frozenAgain: 1}, newMsg, f.options())
			checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline, broken: true})
			wantKeys(t, f, res, 0, true)
			if res.HeldText {
				t.Error("a result of a broken holder has HeldText")
			}
		})
		t.Run("the lock function run twice", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own).at(keySettleStep(1), evStaleReport)
			res := Deliver(context.Background(), repeatSession{Session: f, lockAgain: true}, newMsg, f.options())
			checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline, broken: true})
			wantKeys(t, f, res, 1, true)
		})
		t.Run("the lock fails to release after a key", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own).at(keySettleStep(1), evStaleReport)
			res := Deliver(context.Background(), wrapper{Session: f, afterErr: errors.New("holder gone")}, newMsg, f.options())
			checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline})
			wantResult(t, res, WrittenNothing, OutcomeDied)
			wantKeys(t, f, res, 1, true)
		})
		t.Run("the lock fails to release after a look that wrote nothing", func(t *testing.T) {
			f := make().holding("a draft of the owner", "").removing(own)
			res := Deliver(context.Background(), wrapper{Session: f, afterErr: errors.New("holder gone")}, newMsg, f.options())
			checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline})
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			if !res.HeldText {
				t.Errorf("HeldText is false: %s", res.Readings())
			}
		})

		// The window that stays open: what begins after Pending is read gets one
		// key, and no second one.
		t.Run("a dialog after the last reading", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(own).at(keyStep(2), evAnyDialog)
			res := runFence(t, f, newMsg)
			checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline, residual: true})
			wantResult(t, res, WrittenNothing, OutcomeBlocked)
			wantKeys(t, f, res, 2, true)
			if len(f.dialogKeys) != 1 {
				t.Errorf("the dialog got %q: the open window was expected to show", f.dialogKeys)
			}
		})

		// Every scripted event of the table at every step of a removal and of the
		// fence after it.
		steps := slices.Concat(allSteps, []step{stepCleared})
		for n := 1; n <= 6; n++ {
			steps = append(steps, lookStep(n), keyStep(n), keySettleStep(n))
		}
		for _, ev := range tableEvents {
			do := ev.do
			if ev.opensDialog {
				do = evAnyDialog
			}
			for _, at := range steps {
				if slices.Contains(ev.skip, at) {
					continue
				}
				for name, m := range map[string]Removal{"text": own, "marker": {Text: oldMsg.Text, Marker: true, MarkerLines: 5}} {
					t.Run(ev.name+" at "+string(at)+", "+name, func(t *testing.T) {
						f := make().holding(oldMsg.Text, "").removing(m)
						if m.Marker {
							f.holding("", oldMarker)
						}
						f.at(at, do)
						res := runFence(t, f, newMsg)
						residual := ev.opensDialog && (at == stepEnter || strings.HasPrefix(string(at), "key"))
						checkInvariants(t, f, newMsg, res, invariants{deadline: f.deadline, residual: residual})
					})
				}
			}
		}
	})
}

// TestRemovalThenSend: a message that got no Enter, and what the caller then
// remembers, is enough to send the next one. The bytes of the paste and the Enter
// are the ones of a fence without a removal.
func TestRemovalThenSend(t *testing.T) {
	eachClear(t, func(t *testing.T, make func() *fake) {
		for name, first := range map[string]Message{
			"as text":     oldMsg,
			"as a marker": message("m1", strings.Repeat("a line of a long body of text\n", 30)),
		} {
			t.Run(name, func(t *testing.T) {
				f := make().at(stepSettle2, evReport(osc7501.StateWorking, false, 0))
				res := deliver(t, f, first)
				wantResult(t, res, WrittenPaste, OutcomeNotSubmitted)
				if res.Pasted.Text != first.Text || res.Pasted.Marker != (f.marker != "") || res.Pasted.Begun {
					t.Fatalf("the caller is to remember %+v", res.Pasted)
				}

				f.nextFence()
				f.becomeIdle()
				if f.marker != "" {
					// The client gives the marker a new number.
					f.marker = strings.Replace(f.marker, "#1", "#2", 1)
					f.sync()
				}
				f.removing(res.Pasted)
				keys := 5
				if f.marker != "" {
					keys = 1
				}
				res = deliver(t, f, newMsg)
				wantSent(t, f, res, keys)
				want := append(slices.Repeat([]string{"clear"}, keys), "paste:"+strings.ReplaceAll(newMsg.Text, "\n", "\r"), "enter")
				if !slices.Equal(f.agentLog, want) {
					t.Errorf("the agent got %q, want %q", f.agentLog, want)
				}

				// The same bytes as with an empty composer and no removal.
				plain := make()
				deliver(t, plain, newMsg)
				for i, w := range plain.writes {
					if f.writes[i].data != w.data {
						t.Errorf("write %d is %q, without a removal %q", i, f.writes[i].data, w.data)
					}
				}
				if !slices.Equal(f.settleArg, plain.settleArg) {
					t.Errorf("settles %v, without a removal %v", f.settleArg, plain.settleArg)
				}
			})
		}
		t.Run("keys of the owner come after all of it", func(t *testing.T) {
			f := make().holding(oldMsg.Text, "").removing(Removal{Text: oldMsg.Text}).at(stepSettle2, evType("abc"))
			res := deliver(t, f, newMsg)
			wantSent(t, f, res, 5)
			if n := len(f.agentLog); f.agentLog[n-1] != "keys:abc" {
				t.Errorf("the agent got %q", f.agentLog)
			}
		})
	})
}

// TestRemovalBegun: a removal that stopped half way goes on in the next call.
func TestRemovalBegun(t *testing.T) {
	begun := Removal{Text: oldMsg.Text, Begun: true}
	eachClear(t, func(t *testing.T, make func() *fake) {
		for _, c := range []struct {
			name, holds string
			keys        int
		}{
			{"the whole text", oldMsg.Text, 5},
			{"two rows", oldMsg.Header + "\nPlease read the notes.", 3},
			{"an empty last row", oldMsg.Header + "\n", 2},
			{"cut inside a word", oldMsg.Header + "\nPlease re", 3},
			{"blank rows", "\n\n", 2},
			{"nothing", "", 0},
			// It cannot be told who typed it.
			{"one character that begins the text", oldMsg.Text[:1], 1},
		} {
			t.Run(c.name, func(t *testing.T) {
				f := make().holding(c.holds, "").removing(begun)
				wantSent(t, f, deliver(t, f, newMsg), c.keys)
			})
		}
		for _, c := range []struct{ name, holds, marker string }{
			{"a later part", "Tell me what comes next.", ""},
			{"text behind a beginning", oldMsg.Header + "\nPlease write", ""},
			{"another text", "a draft of the owner", ""},
			{"a marker", "", oldMarker},
		} {
			t.Run("not the caller's, "+c.name, func(t *testing.T) {
				f := make().holding(c.holds, c.marker).removing(begun)
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
				if !res.HeldText {
					t.Errorf("HeldText is false: %s", res.Readings())
				}
			})
		}
		t.Run("blank rows, the cursor above the last", func(t *testing.T) {
			f := make().holding("\n", "").removing(begun)
			f.emu.snap.CursorY--
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 0, true)
		})
		t.Run("the cursor one column behind the end", func(t *testing.T) {
			// The text has a line break there, and no blank.
			f := make().holding(oldMsg.Header, "").removing(begun)
			f.emu.snap.CursorX++
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 0, true)
			// Here it has one.
			f = make().holding(oldMsg.Header, "").removing(Removal{Text: oldMsg.Header + " more", Begun: true})
			f.emu.snap.CursorX++
			wantSent(t, f, deliver(t, f, newMsg), 1)
		})
		t.Run("blank rows, the cursor one column behind the end", func(t *testing.T) {
			f := make().holding("\n", "").removing(begun)
			f.emu.snap.CursorX++
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 0, true)
		})
		// Blanks that go past the edge have a row of their own. No screen shows the
		// cursor on the full row for them, neither cut off at the edge nor behind it.
		for name, c := range map[string]struct {
			free, x int // columns free in the row, and those of the cursor behind its text
			blanks  string
		}{
			"one blank, the cursor past the edge":        {0, 1, " "},
			"one blank, the cursor at the edge":          {0, 0, " "},
			"two blanks, the cursor cut off at the edge": {1, 1, "  "},
			"two blanks, the cursor past the edge":       {1, 2, "  "},
		} {
			t.Run("a full row, "+name, func(t *testing.T) {
				f := make()
				row := strings.Repeat("w", f.boxWidth()-c.free)
				f.holding(row, "").removing(Removal{Text: row + c.blanks + "next", Begun: true})
				f.emu.snap.CursorX += c.x
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
			})
		}
		// The client leaves two columns free. In a row without them the cursor stands on
		// the last character.
		t.Run("a row filled to the edge of the screen", func(t *testing.T) {
			f := make().holding("x", "").removing(Removal{Text: strings.Repeat("x", 300), Begun: true})
			s := &f.emu.snap
			s.Text = strings.Replace(s.Text, "❯\u00a0x", "❯\u00a0"+strings.Repeat("x", s.Cols-2), 1)
			s.CursorX = s.Cols - 1
			res := deliver(t, f, newMsg)
			wantResult(t, res, WrittenNothing, OutcomeNotIdle)
			wantKeys(t, f, res, 0, true)
			if want := []string{"cursor not at the end of the composer"}; !slices.Equal(res.Before.Failed, want) {
				t.Errorf("failed %q", res.Before.Failed)
			}
		})
		t.Run("stopped after each key", func(t *testing.T) {
			for n := 1; n <= 4; n++ {
				f := make().holding(oldMsg.Text, "").removing(Removal{Text: oldMsg.Text}).at(keySettleStep(n), evStartWorking)
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, n, true)
				if res.Pasted != begun {
					t.Fatalf("the caller is to remember %+v", res.Pasted)
				}
				f.nextFence()
				f.becomeIdle()
				f.removing(res.Pasted)
				wantSent(t, f, deliver(t, f, newMsg), 5-n)
			}
		})
	})
}

// TestRemovalRemembers holds Result.Pasted for every way a call can end.
func TestRemovalRemembers(t *testing.T) {
	own := Removal{Text: oldMsg.Text}
	begun := Removal{Text: oldMsg.Text, Begun: true}
	pasted := Removal{Text: newMsg.Text}
	long := message("m2", strings.Repeat("a line of a long body of text\n", 30))
	eachClear(t, func(t *testing.T, make func() *fake) {
		lines := strings.Count(long.Text, "\n") + 1
		if make().base != nil {
			lines-- // this version counts the line breaks
		}
		marked := Removal{Text: long.Text, Marker: true, MarkerLines: lines}
		for _, c := range []struct {
			name    string
			f       *fake
			m       Message
			outcome Outcome
			want    Removal
		}{
			{"submitted", make(), newMsg, OutcomeSubmitted, pasted},
			{"submitted as a marker", make(), long, OutcomeSubmitted, marked},
			{"submitted after a removal", make().holding(oldMsg.Text, "").removing(own), newMsg, OutcomeSubmitted, pasted},
			{"no Enter", make().at(stepSettle2, evStaleReport), newMsg, OutcomeNotSubmitted, pasted},
			{"no Enter, a marker", make().at(stepSettle2, evStaleReport), long, OutcomeNotSubmitted, marked},
			{"no Enter, two markers", make().at(stepSettle2, func(f *fake) { f.draft = oldMarker; f.draw(f.echoDelay, false) }), long, OutcomeNotSubmitted, Removal{Text: long.Text}},
			{"no second check", make().at(stepSettle2, evNoise(100, 30*time.Millisecond)), long, OutcomeNotSubmitted, Removal{Text: long.Text}},
			{"the paste write fails", make().at(stepFrozen1, evFailWrite), newMsg, OutcomeDied, pasted},
			{"the paste write fails after a removal", make().holding(oldMsg.Text, "").removing(own).at(stepFrozen1, evFailWrite), newMsg, OutcomeDied, pasted},
			{"the Enter write fails", make().at(stepFrozen2, evFailWrite), newMsg, OutcomeDied, pasted},
			{"the session dies after the paste", make().at(stepSettle2, evDie), long, OutcomeDied, Removal{Text: long.Text}},
			{"a removal stops", make().holding(oldMsg.Text, "").removing(own).at(keySettleStep(1), evStaleReport), newMsg, OutcomeNotIdle, begun},
			// The one key took the marker, and the next look saw that, or was not made.
			{"a removal stops, a marker", make().holding("", oldMarker).removing(Removal{Text: long.Text, Marker: true, MarkerLines: 5}).at(keySettleStep(1), evStaleReport), newMsg, OutcomeNotIdle, Removal{}},
			{"a removal stops unseen, a marker", make().holding("", oldMarker).removing(Removal{Text: long.Text, Marker: true, MarkerLines: 5}).at(keySettleStep(1), evDie), newMsg, OutcomeDied,
				Removal{Text: long.Text, Marker: true, MarkerLines: 5, Begun: true}},
			{"a removal key fails", make().holding(oldMsg.Text, "").removing(own).at(lookStep(1), evFailWrite), newMsg, OutcomeDied, begun},
			{"all removed, no paste", make().holding(oldMsg.Text, "").removing(own).at(stepCleared, evStaleReport), newMsg, OutcomeNotIdle, Removal{}},
			{"nothing done", make().holding("a draft of the owner", "").removing(begun), newMsg, OutcomeNotIdle, begun},
			{"nothing done, no removal", make().holding(oldMsg.Text, ""), newMsg, OutcomeNotIdle, Removal{}},
			{"a refused text", make().removing(own), Message{Text: "\x1b"}, OutcomeRefusedText, own},
		} {
			t.Run(c.name, func(t *testing.T) {
				var before Removal
				if c.f.removal != nil {
					before = *c.f.removal
				}
				res := deliver(t, c.f, c.m)
				if res.Outcome != c.outcome || res.Pasted != c.want {
					t.Errorf("%s: the caller is to remember %+v, want %+v", res.Readings(), res.Pasted, c.want)
				}
				if c.f.removal != nil && *c.f.removal != before {
					t.Errorf("the caller's own value was changed to %+v", *c.f.removal)
				}
			})
		}
	})
}

// TestRemovalRemembersRefusals: a call that writes nothing gives the caller back what
// it remembered, at every ending. Only when a removal had begun does an empty
// composer mean that the text is gone.
func TestRemovalRemembersRefusals(t *testing.T) {
	type ending struct {
		name    string
		outcome Outcome
		// empty is true when a look reads an empty composer.
		empty bool
		run   func(t *testing.T, f *fake) Result
	}
	// ends is a call of the whole fence on the fake after set.
	ends := func(set func(*fake)) func(*testing.T, *fake) Result {
		return func(t *testing.T, f *fake) Result {
			set(f)
			return deliver(t, f, newMsg)
		}
	}
	// calls is a call with another context, session, message or options.
	calls := func(m Message, change func(*fake, *Options) (context.Context, Session)) func(*testing.T, *fake) Result {
		return func(t *testing.T, f *fake) Result {
			o := f.options()
			ctx, s := change(f, &o)
			return Deliver(ctx, s, m, o)
		}
	}
	plain := func(f *fake, _ *Options) (context.Context, Session) { return context.Background(), f }
	filled := func(f *fake) { f.holding("a draft of the owner", "") }
	endings := []ending{
		{"a refused text", OutcomeRefusedText, false, calls(Message{Text: "\x1b", Header: "\x1b"}, plain)},
		{"a header that is not the first line", OutcomeRefusedText, false, calls(Message{Text: newMsg.Text, Header: "x"}, plain)},
		{"no session", OutcomeDied, false, calls(newMsg, func(*fake, *Options) (context.Context, Session) { return context.Background(), nil })},
		{"an untested version", OutcomeUntestedVersion, false, ends(func(f *fake) { f.version = "0.0.1" })},
		{"no deadline", OutcomeNotIdle, false, calls(newMsg, func(f *fake, o *Options) (context.Context, Session) {
			o.Deadline = time.Time{}
			return context.Background(), f
		})},
		{"the deadline passed", OutcomeNotIdle, false, calls(newMsg, func(f *fake, o *Options) (context.Context, Session) {
			o.Deadline = f.clock
			return context.Background(), f
		})},
		{"cancelled before the call", OutcomeNotIdle, false, calls(newMsg, func(f *fake, _ *Options) (context.Context, Session) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx, f
		})},

		{"the lock is not given", OutcomeDied, false, ends(evDie)},
		{"the session does not run the fence", OutcomeDied, false, calls(newMsg, func(f *fake, _ *Options) (context.Context, Session) {
			return context.Background(), wrapper{Session: f, skipFn: true}
		})},
		{"cancelled under the lock", OutcomeNotIdle, false, ends(func(f *fake) { f.at(stepSettle1, evCancel) })},
		{"the session dies", OutcomeDied, false, ends(func(f *fake) { f.at(stepSettle1, evDie) })},
		{"the screen does not settle", OutcomeNotIdle, false, ends(func(f *fake) { f.at(stepSettle1, evNoise(100, 30*time.Millisecond)) })},
		{"the deadline too near to settle", OutcomeNotIdle, false, ends(func(f *fake) { f.limit = 10 * time.Millisecond })},
		{"the session dies before the look", OutcomeDied, false, ends(func(f *fake) { f.at(lookStep(1), evDie) })},

		{"another text", OutcomeNotIdle, false, ends(filled)},
		{"no key for the version", OutcomeNotIdle, false, ends(func(f *fake) { f.holding(oldMsg.Text, ""); f.clearKey = "" })},
		{"a dialog", OutcomeBlocked, false, ends(func(f *fake) { f.at(stepStart, evAnyDialog) })},
		{"an unknown screen", OutcomeNotIdle, false, ends(func(f *fake) { f.at(stepStart, evUnknownScreen) })},
		{"a turn, a text in the composer", OutcomeNotIdle, false, ends(func(f *fake) { f.holding(oldMsg.Text, "").at(stepStart, evStartWorking) })},
		{"the lock fails to release", OutcomeNotIdle, false, calls(newMsg, func(f *fake, _ *Options) (context.Context, Session) {
			filled(f)
			return context.Background(), wrapper{Session: f, afterErr: errors.New("holder gone")}
		})},
		{"a look run twice", OutcomeDied, false, calls(newMsg, func(f *fake, _ *Options) (context.Context, Session) {
			filled(f)
			return context.Background(), repeatSession{Session: f, frozenAgain: 1}
		})},

		{"a turn, an empty composer", OutcomeNotIdle, true, ends(func(f *fake) { f.setMode(mWorking) })},
		{"the owner typed, an empty composer", OutcomeNotIdle, true, ends(func(f *fake) { f.ownerLast = f.clock })},
		{"a stale report, an empty composer", OutcomeNotIdle, true, ends(func(f *fake) { f.at(stepStart, evStaleReport) })},
		{"output before the first check", OutcomeNotIdle, true, ends(func(f *fake) { f.at(stepFrozen1, evStartWorking) })},
		{"the session dies after an empty look", OutcomeDied, true, ends(func(f *fake) { f.at(stepFrozen1, evDie) })},
	}
	eachClear(t, func(t *testing.T, make func() *fake) {
		for _, e := range endings {
			for name, m := range map[string]Removal{
				"a text":        {Text: oldMsg.Text},
				"a marker":      {Text: oldMsg.Text, Marker: true, MarkerLines: 5},
				"a text, begun": {Text: oldMsg.Text, Begun: true},
				"nothing":       {},
				"an unfit text": {Text: "x\x1b"},
				"unfit, begun":  {Text: " ", Marker: true, Begun: true},
			} {
				t.Run(e.name+", "+name, func(t *testing.T) {
					f := make().removing(m)
					res := e.run(t, f)
					wantResult(t, res, map[bool]Written{true: WrittenUnknown, false: WrittenNothing}[strings.Contains(res.Detail, "twice")], e.outcome)
					wantKeys(t, f, res, 0, true)
					want := m
					if e.empty && m.Begun {
						want = Removal{}
					}
					if res.Pasted != want {
						t.Errorf("the caller is to remember %+v, want %+v", res.Pasted, want)
					}
				})
			}
			t.Run(e.name+", no removal", func(t *testing.T) {
				f := make()
				res := e.run(t, f)
				if len(f.writes) == 0 && res.Pasted != (Removal{}) {
					t.Errorf("the caller is to remember %+v", res.Pasted)
				}
			})
		}

		// The reason for the rule: the message is sent, the next one is refused while
		// the agent works on it, and an interrupt puts the text back.
		t.Run("a refused send, then an interrupt", func(t *testing.T) {
			f := make()
			first := deliver(t, f, oldMsg)
			wantResult(t, first, WrittenPasteAndEnter, OutcomeSubmitted)
			f.settleAll()

			f.nextFence()
			second := deliver(t, f.removing(first.Pasted), newMsg)
			wantResult(t, second, WrittenNothing, OutcomeNotIdle)

			f.nextFence()
			f.submissions = nil
			f.draft, f.pending = oldMsg.Text, oldMsg.Text
			f.becomeIdle()
			wantSent(t, f, deliver(t, f.removing(second.Pasted), newMsg), 5)
		})
	})
}

// TestRemovalPrintsNoText: package fmt prints a Removal, and a Result with one,
// without the text, alone and inside other values.
func TestRemovalPrintsNoText(t *testing.T) {
	const secret = "SECRET words"
	m := Removal{Text: secret + "\nand more", Marker: true, MarkerLines: 5, Begun: true}
	r := Result{Written: WrittenPaste, Outcome: OutcomeNotSubmitted, Keys: 3, HeldText: true, Detail: "state working", Pasted: m}
	type inner struct{ Result }
	type outer struct {
		Name    string
		Removal Removal
		Pointer *Removal
		Result  Result
		List    []Removal
		Map     map[string]Result
		Any     any
		Options Options
	}
	const removal = "inject.Removal{Text: 21 bytes, Marker: true, MarkerLines: 5, Begun: true}"
	const result = "inject.Result{not submitted, written paste, keys 3: state working; before: not read; after: not read; held text true; pasted " + removal + "}"
	whole := outer{"name", m, &m, r, []Removal{m}, map[string]Result{"k": r}, m, Options{Removal: &m}}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d", "%40v"} {
		for name, c := range map[string]struct {
			value any
			want  string // the whole of it, or "" when Go prints something around it
		}{
			"a removal": {m, removal}, "a pointer to one": {&m, removal},
			"a result": {r, result}, "a pointer to a result": {&r, result}, "an embedded result": {inner{r}, result},
			"a struct": {whole, ""}, "a pointer to a struct": {&whole, ""},
			"a list": {[]Result{r}, ""}, "an error": {fmt.Errorf("a call: "+verb, r), ""},
		} {
			got := fmt.Sprintf(verb, c.value)
			if c.want != "" && got != c.want {
				t.Errorf("%s with %s: %s", name, verb, got)
			}
			if strings.Contains(got, "SECRET") || strings.Contains(got, "and more") || strings.Contains(got, fmt.Sprintf("%x", secret)) {
				t.Errorf("%s with %s shows the text: %s", name, verb, got)
			}
			if name == "a struct" && strings.Count(got, removal) != 7 {
				t.Errorf("%s with %s: %s", name, verb, got)
			}
		}
	}
	if got := fmt.Sprint(m, r) + fmt.Sprintln(whole); strings.Contains(got, "SECRET") {
		t.Errorf("print shows the text: %s", got)
	}
	if got := fmt.Sprintf("%v %+v", (*Removal)(nil), Options{}); !strings.HasPrefix(got, "<nil> ") {
		t.Errorf("no removal prints as %s", got)
	}

	// Where Go does not allow it: a value in an unexported field. A pointer there
	// prints as an address.
	type hides struct{ m Removal }
	type points struct{ m *Removal }
	if got := fmt.Sprintf("%v", hides{m}); !strings.Contains(got, secret) {
		t.Errorf("the comment of Removal.Format is out of date: %s", got)
	}
	if got := fmt.Sprintf("%v %+v %#v", points{&m}, points{&m}, points{&m}); strings.Contains(got, "SECRET") {
		t.Errorf("a pointer in an unexported field shows the text: %s", got)
	}
}

// TestClearKeyIsEmpty: no version has a removal key, so a fence that only has the
// table writes none, whatever the composer holds. No file of the package but a test
// gives the fence another key.
func TestClearKeyIsEmpty(t *testing.T) {
	n := 0
	for _, e := range versions.Tested() {
		if e.ClearKey != "" {
			t.Errorf("%s %s has the removal key %q", e.Runtime, e.Version, e.ClearKey)
		}
		for _, spelling := range e.Spellings() {
			if key := clearKeyOf(e.Runtime, spelling, Options{}); key != "" {
				t.Errorf("%s %s: the fence has the removal key %q", e.Runtime, spelling, key)
			}
			for _, m := range []Removal{{Text: oldMsg.Text}, {Text: oldMsg.Text, Begun: true}} {
				n++
				f := fakeOf(t, e)
				f.version = spelling
				f.holding(oldMsg.Text, "").removing(m)
				res := deliver(t, f, newMsg)
				wantResult(t, res, WrittenNothing, OutcomeNotIdle)
				wantKeys(t, f, res, 0, true)
				if !res.HeldText || res.Detail != "the composer holds text that is not removed" || len(f.agentLog) != 0 {
					t.Errorf("%s %s: HeldText %t, the agent got %q: %s", e.Runtime, spelling, res.HeldText, f.agentLog, res.Readings())
				}
				// An empty composer gets the message as ever.
				f = fakeOf(t, e).removing(m)
				f.version = spelling
				wantSent(t, f, deliver(t, f, newMsg), 0)
			}
		}
	}
	if n == 0 {
		t.Error("the table is empty")
	}

	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	for _, file := range files {
		name := file.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(src, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "testClearKey" {
				reads++
				if name != "clear.go" && name != "fence.go" {
					t.Errorf("%s names testClearKey", name)
				}
			}
			return true
		})
	}
	// Its declaration, and the test and the return of clearKeyOf.
	if reads != 3 {
		t.Errorf("testClearKey is named %d times outside the tests, want 3", reads)
	}
}
