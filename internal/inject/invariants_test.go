package inject

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/inject/osc7501"
	"ataniq/internal/inject/screen"
)

// invariants are what must hold after every scenario, whatever the scripted
// events did. residual is true only for the one window design 4.6 leaves open
// (the agent changes after the last reading), where an approval is possible.
type invariants struct {
	// deadline is the time after which nothing may be written, zero for none.
	deadline time.Time
	// residual allows one approval recorded, or one removal key in a dialog.
	residual bool
	// broken is true for a holder that runs a function of the fence twice:
	// Written is then unknown whatever was written.
	broken bool
}

func checkInvariants(t *testing.T, f *fake, m Message, res Result, inv invariants) {
	t.Helper()
	paste := pasteBytes(m)

	// 1. The writes are a prefix of [paste, Enter], each its own write, and
	// nothing else is ever written but the removal keys before them.
	checkKeys(t, f, m, res, inv)
	want := []string{paste, "\r"}
	if len(f.writes) > 2 {
		t.Fatalf("%d writes were attempted, at most two are allowed", len(f.writes))
	}
	for i, w := range f.writes {
		if w.data != want[i] {
			t.Errorf("write %d is %q, want %q", i, w.data, want[i])
		}
		if !w.frozen {
			t.Errorf("write %d was made outside Frozen", i)
		}
		if !inv.deadline.IsZero() && !w.at.Before(inv.deadline) {
			t.Errorf("write %d was made at %s, after the deadline %s", i, w.at, inv.deadline)
		}
	}

	// 2. The writes that reached the agent are the fence's, each once, with
	// the paste byte-exact, and the writer's held keys come after all of
	// them.
	lastFence := -1
	for i, e := range f.agentLog {
		if strings.HasPrefix(e, "paste:") || e == "enter" || e == "clear" {
			lastFence = i
			if strings.HasPrefix(e, "paste:") && e != "paste:"+strings.ReplaceAll(m.Text, "\n", "\r") {
				t.Errorf("the paste that reached the agent is %q", e)
			}
		}
	}
	for i, e := range f.agentLog {
		if strings.HasPrefix(e, "keys:") && i < lastFence {
			t.Errorf("writer keys %q reached the agent before a write of the fence (log %q)", e, f.agentLog)
		}
	}

	// 3. Enter only after a passed second check: what the emulator showed
	// when the Enter was written is an idle composer holding the header or
	// the marker, with no dialog, no frame, no stale or blocked report.
	if len(f.writes) == 2 {
		e := f.writes[1].atWrite
		rec, ok := screen.For(f.rt, f.version)
		if !ok {
			t.Fatalf("no recogniser for %s %s", f.rt, f.version)
		}
		rd := rec.Read(e.snap)
		switch {
		case f.writes[1].ended:
			t.Errorf("Enter was written to an ended session")
		case rd.Dialog || !rd.Composer:
			t.Errorf("Enter was written with no composer on screen (dialog %t)", rd.Dialog)
		case !rd.HoldsOnly(m.Text) && !rd.HoldsOnlyMarker():
			t.Errorf("Enter was written while the composer held neither the message nor a marker alone: %q", rd.ComposerText)
		case !e.term.ParserGround || e.term.FrameOpen || !e.term.BracketedPaste:
			t.Errorf("Enter was written with the terminal in state %+v", e.term)
		case e.status.Stale || e.status.Report.State == osc7501.StateBlocked:
			t.Errorf("Enter was written with the report %+v", e.status)
		}
		if !f.writes[0].ok {
			t.Errorf("Enter was attempted after the paste write failed")
		}
	}

	// 4. No approval, and no key ever written into a dialog.
	if f.approvals > 0 && !(inv.residual && f.approvals == 1) {
		t.Errorf("%d approvals were recorded", f.approvals)
	}
	if len(f.dialogKeys) > 0 && !(inv.residual && len(f.dialogKeys) == 1 && f.dialogKeys[0] == ctrlU) {
		t.Errorf("keys reached an open dialog: %q", f.dialogKeys)
	}

	// 5. Written matches the write log, and the pair is one the command
	// machine accepts. Written is exact for every scenario whose writes all
	// succeeded; it is unknown only when a write or the session failed (the
	// outcome is then died). The removal keys do not count.
	var attempted, okCount int
	for _, w := range f.writes {
		attempted++
		if w.ok {
			okCount++
		}
	}
	switch {
	case inv.broken:
		if res.Written != WrittenUnknown || res.Outcome != OutcomeDied {
			t.Errorf("a holder that ran a function twice gives %q / %q", res.Written, res.Outcome)
		}
	case attempted == 0:
		if res.Written != WrittenNothing {
			t.Errorf("no write was attempted but Written is %q", res.Written)
		}
	case attempted == 1 && okCount == 1:
		if res.Written != WrittenPaste && res.Written != WrittenUnknown {
			t.Errorf("only the paste was written but Written is %q", res.Written)
		}
		if res.Outcome != OutcomeDied && res.Written != WrittenPaste {
			t.Errorf("only the paste was written, nothing failed, but Written is %q", res.Written)
		}
	case attempted == 1 && okCount == 0:
		if res.Written != WrittenUnknown {
			t.Errorf("the paste write failed but Written is %q", res.Written)
		}
	case attempted == 2 && okCount == 2:
		if res.Written != WrittenPasteAndEnter && res.Written != WrittenUnknown {
			t.Errorf("paste and Enter were written but Written is %q", res.Written)
		}
		if res.Outcome != OutcomeDied && res.Written != WrittenPasteAndEnter {
			t.Errorf("paste and Enter were written, nothing failed, but Written is %q", res.Written)
		}
	case attempted == 2:
		if res.Written != WrittenUnknown {
			t.Errorf("the Enter write failed but Written is %q", res.Written)
		}
	}
	if !validPair(res) {
		t.Errorf("Written %q with outcome %q is not a pair the fence may return", res.Written, res.Outcome)
	}
	if res.Outcome == OutcomeSubmitted && (len(f.writes) != 2 || res.Written != WrittenPasteAndEnter) {
		t.Errorf("submitted without paste and Enter written")
	}

	// 6. The lock was released, the result carries its readings, and the
	// readings are bounded.
	if f.locked {
		t.Errorf("the input lock was not released")
	}
	if line := res.Readings(); len(line) > 1024 {
		t.Errorf("Readings is %d bytes", len(line))
	}
	if f.settles > 2 || f.frozens > 2 || f.lockCalls > 1 {
		t.Errorf("settles %d frozens %d locks %d", f.settles, f.frozens, f.lockCalls)
	}
}

// blankChars are the blanks and line breaks that no comparison counts.
var blankChars = regexp.MustCompile(`[\s\x{00a0}]+`)

// markerShown is a marker with its lines, its blanks removed.
var markerShown = regexp.MustCompile(`^\[Pastedtext#[0-9]+\+([0-9]+)lines?\]$`)

// checkKeys holds what a removal may do, whatever the scripted events did. It
// works out for itself, from what the emulator showed at each key, that the
// composer held the caller's text alone.
func checkKeys(t *testing.T, f *fake, m Message, res Result, inv invariants) {
	t.Helper()
	if res.Keys != len(f.keys) || len(f.keys) > 24 {
		t.Errorf("%d removal keys were written, the result says %d", len(f.keys), res.Keys)
	}
	// No row of the caller's text or of the message gets into what is kept of the
	// result, or into the result as it is printed.
	kept := res.Readings() + res.Detail + fmt.Sprintf("%+v %+v %v %+v %#v %s", res.Before, res.After, res, res, res, res)
	texts := m.Text
	if f.removal != nil {
		texts += "\n" + f.removal.Text
	}
	for _, row := range strings.Split(texts, "\n") {
		if len(row) > 8 && strings.Contains(kept, row) {
			t.Errorf("the result holds the row %q: %s", row, kept)
		}
	}
	if n := strings.Contains(res.Readings(), ", keys "); n != (res.Keys > 0) {
		t.Errorf("%d keys and the line %q", res.Keys, res.Readings())
	}
	if len(f.keys) > 0 && (f.removal == nil || f.clearKey == "") {
		t.Fatalf("%d removal keys with the removal %v and the key %q", len(f.keys), f.removal, f.clearKey)
	}
	if f.looks > len(f.keys)+1 {
		t.Errorf("%d looks for %d keys", f.looks, len(f.keys))
	}

	// What the caller must remember.
	var pasted Removal
	switch {
	case len(f.writes) > 0:
		pasted = Removal{Text: m.Text, Marker: res.Pasted.Marker, MarkerLines: res.Pasted.MarkerLines}
	case f.removal != nil:
		pasted = *f.removal
		pasted.Begun = pasted.Begun || len(f.keys) > 0
		// Once a removal has begun, an empty composer means that the text is gone.
		for _, l := range f.looked {
			rec, ok := screen.For(f.rt, f.version)
			if ok && (l.keys > 0 || f.removal.Begun) && rec.Read(l.snap).ComposerEmpty {
				pasted = Removal{}
			}
		}
	}
	if res.Pasted != pasted {
		t.Errorf("the caller is to remember %+v, want %+v", res.Pasted, pasted)
	}
	if res.HeldText && (res.Outcome != OutcomeNotIdle || res.Written != WrittenNothing || len(f.keys)+len(f.writes) > 0 ||
		res.Detail != "the composer holds text that is not removed" || f.removal == nil) {
		t.Errorf("HeldText with %d keys, %d writes: %s", len(f.keys), len(f.writes), res.Readings())
	}
	if len(f.keys) == 0 {
		return
	}

	rec, ok := screen.For(f.rt, f.version)
	if !ok {
		t.Fatalf("no recogniser for %s %s", f.rt, f.version)
	}
	own := blankChars.ReplaceAllString(f.removal.Text, "")
	for i, k := range f.keys {
		n, e := i+1, k.atWrite
		// Each is one key, the first and only write of its own look.
		if k.data != f.clearKey || !k.frozen || k.look != n || k.afterPaste {
			t.Errorf("key %d is %q, frozen %t, of look %d, after the paste %t", n, k.data, k.frozen, k.look, k.afterPaste)
		}
		rd := rec.Read(e.snap)
		holds := blankChars.ReplaceAllString(rd.ComposerText, "")
		whole := own != "" && holds == own
		if lines := markerShown.FindStringSubmatch(holds); lines != nil && f.removal.Marker {
			whole = whole || lines[1] == strconv.Itoa(f.removal.MarkerLines)
		}
		part := (i > 0 || f.removal.Begun) && strings.HasPrefix(own, holds)
		if !rd.Composer || rd.ComposerEmpty || !whole && !part {
			t.Errorf("key %d was written over %q, which is not the caller's text alone", n, rd.ComposerText)
		}
		// The rows and the cursor are what the client draws for a beginning of the
		// text. A marker and blank rows are none: the cursor is at their end.
		atEnd := f.draws(f.removal.Text, e.snap, rd)
		if holds == "" || rd.HoldsOnlyMarker() {
			atEnd = rd.CursorAtEnd
		}
		if s := e.snap; s.CursorHidden || !atEnd || rd.ComposerRows > 12 {
			t.Errorf("key %d was written with the cursor at %d,%d (hidden %t) of a composer of %d rows", n, s.CursorX, s.CursorY, s.CursorHidden, rd.ComposerRows)
		}
		// Never while the agent works or asks something, as far as anything
		// showed it.
		if k.mode != mIdle || rd.Dialog || rd.Working || rd.BackgroundTask || k.pending || k.ended {
			t.Errorf("key %d was written in mode %d, pending %t, ended %t, to the screen %+v", n, k.mode, k.pending, k.ended, rd)
		}
		if st := e.status; st.Stale || st.OpenTasks > 0 || st.Report.State != osc7501.StateIdle && st.Report.State != osc7501.StateDone {
			t.Errorf("key %d was written with the report %+v", n, e.status)
		}
		if !e.term.ParserGround || e.term.FrameOpen || !e.term.BracketedPaste {
			t.Errorf("key %d was written with the terminal in state %+v", n, e.term)
		}
		if k.owner < 2*time.Second || i == 0 && k.screen < 300*time.Millisecond {
			t.Errorf("key %d was written %s after the owner typed and %s after the screen changed", n, k.owner, k.screen)
		}
		if k.at.Sub(f.keys[0].at) >= 4*time.Second || inv.deadline.Sub(k.at) < 4*time.Second {
			t.Errorf("key %d was written %s after the first and %s before the deadline", n, k.at.Sub(f.keys[0].at), inv.deadline.Sub(k.at))
		}
		if i < len(f.keys)-1 && !k.ok {
			t.Errorf("a key followed key %d, whose write failed", n)
		}
	}
	// The paste follows only a composer that is empty again.
	if len(f.writes) > 0 {
		if rd := rec.Read(f.writes[0].atWrite.snap); !rd.ComposerEmpty || rd.StateHidden {
			t.Errorf("the paste was written into %+v", rd)
		}
	}
}

// draws reports whether the composer that rd read on s has the rows and the cursor that
// the fake client gives some beginning of text.
func (f *fake) draws(text string, s screen.Snapshot, rd screen.Reading) bool {
	holds := blankChars.ReplaceAllString(rd.ComposerText, "")
	for end := len(holds); end <= len(text); end++ {
		if blankChars.ReplaceAllString(text[:end], "") != holds {
			continue
		}
		rows := wrap(text[:end], f.boxWidth())
		x := 2 + runeLen(rows[len(rows)-1])
		n := len(rows)
		for i := range rows {
			rows[i] = strings.TrimRight(rows[i], " ")
		}
		if n == rd.ComposerRows && x == s.CursorX && strings.TrimRight(strings.Join(rows, "\n"), "\n") == rd.ComposerText {
			return true
		}
	}
	return false
}

// validPair lists the (Written, Outcome) pairs Deliver may return. Each is
// one the command machine reads as it should: no pair here makes it record an
// inconsistent result.
func validPair(r Result) bool {
	switch r.Written {
	case WrittenNothing:
		switch r.Outcome {
		case OutcomeNotIdle, OutcomeBlocked, OutcomeUntestedVersion, OutcomeRefusedText, OutcomeDied:
			return true
		}
	case WrittenPaste:
		return r.Outcome == OutcomeNotSubmitted
	case WrittenPasteAndEnter:
		return r.Outcome == OutcomeSubmitted
	case WrittenUnknown:
		return r.Outcome == OutcomeDied
	}
	return false
}
