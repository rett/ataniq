package inject

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"ataniq/internal/inject/idle"
	"ataniq/internal/inject/screen"
	"ataniq/internal/inject/versions"
)

// The bounds of a removal.
const (
	// maxKeys is the most removal keys of one Deliver call.
	maxKeys = 24
	// maxStill is how many keys in a row may change nothing.
	maxStill = 2
	// maxClearRows is the most rows a composer may have for a removal key. Each
	// row takes at most two keys, one for its text and one for the row.
	maxClearRows = 12
	// clearTime is the time after the first key in which another may follow.
	clearTime = 4 * time.Second
	// clearLeft is the least time that must be left before the deadline for a
	// key.
	clearLeft = 4 * time.Second
	// clearSettle is the least a Settle after a key waits.
	clearSettle = 50 * time.Millisecond
	// edgeFree is how many columns the composer leaves free at the right edge of the
	// screen. The first of them is the last column in which the cursor stands: there
	// it is behind a full row.
	edgeFree = 2
)

// heldDetail is the Detail of a result with HeldText.
const heldDetail = "the composer holds text that is not removed"

// Removal is the caller's own earlier text, which Deliver may take out of the
// composer before it pastes a new message (Options.Removal). It is what the last
// Deliver call returned as Result.Pasted, whatever its outcome was.
type Removal struct {
	// Text is the text of the caller's last paste, "" when there is none. A text
	// that breaks the rule of Message.Text, or holds only blanks, counts as "",
	// and with "" nothing in the composer is the caller's, whatever the other
	// fields say.
	Text string
	// Marker is true when that paste was seen as one marker for pasted text and
	// nothing else.
	Marker bool
	// MarkerLines is the number of lines that marker showed. It is what the
	// second check read (screen.Reading.PastedLines), never a count made from
	// Text: the two differ.
	MarkerLines int
	// Begun is true when an earlier removal of Text stopped half way, so that
	// the composer may hold only a beginning of it.
	Begun bool
}

// Format prints the removal with the length of its text in place of the text, for
// every verb, so that no log line or test failure shows a message. Go calls it for a
// value, for a pointer and for one inside a struct, a list or a map.
//
// Go does not call it for a Removal in an unexported field of another struct, and
// prints the text then: such a field should be a pointer, which prints as an
// address, or its struct should have a Format of its own. The field Text itself and
// what does not print with package fmt, such as encoding/json, show the text too.
func (m Removal) Format(s fmt.State, _ rune) {
	fmt.Fprintf(s, "inject.Removal{Text: %d bytes, Marker: %t, MarkerLines: %d, Begun: %t}", len(m.Text), m.Marker, m.MarkerLines, m.Begun)
}

// cleaned returns the removal with a text that cannot be the caller's paste left
// out.
func (m Removal) cleaned() Removal {
	if checkRunes(m.Text) != "" || strings.TrimSpace(m.Text) == "" {
		m.Text = ""
	}
	return m
}

// clearKeyOf returns the key that removes text in the composer of a tested
// version, from the one table. It is empty for every version today, and then no
// removal key is ever written. Only a test of this package can set
// opts.testClearKey.
func clearKeyOf(runtime, version string, opts Options) string {
	if opts.testClearKey != "" {
		return opts.testClearKey
	}
	e, _ := versions.Lookup(runtime, version)
	return e.ClearKey
}

// composerAt is what a removal key can change: what the composer holds, how many
// rows it has, and the cursor. The rows count because the text leaves out the
// blank rows at its end.
type composerAt struct {
	text       string
	rows, x, y int
}

// remover is the removal of one Deliver call.
type remover struct {
	Removal         // cleaned
	given   Removal // as the caller gave it
	key     string  // empty: no key is written
	// gone is true when a look read the composer as empty after a removal had
	// begun, in this call or before it: nothing is left of the text then.
	gone bool
	// last is the reading of the last look, and at what it saw in the composer.
	last *Reading
	at   composerAt
	// still counts the last keys that changed nothing.
	still int
	// first is when the first key was written.
	first time.Time
}

// owns reports whether the composer holds the caller's text and nothing else. A
// beginning of it, or blank rows with the cursor in the last one, are what a
// removal leaves half way: they count only when one has begun.
func (m *remover) owns(scr screen.Reading, begun bool) bool {
	if m.Text == "" || !scr.Composer {
		return false
	}
	if scr.HoldsOnly(m.Text) {
		return true
	}
	if lines, ok := scr.PastedLines(); ok && m.Marker && lines == m.MarkerLines {
		return true
	}
	if !begun {
		return false
	}
	return scr.HoldsStartOf(m.Text) || strings.TrimSpace(scr.ComposerText) == "" && scr.CursorAtEnd
}

// cursorFits reports whether the cursor stands where the caller's text puts it on a
// screen of cols columns. The rule is the same before the first key and after it.
//
// The characters that the composer shows are, one by one, a beginning of the text, so
// they fix one place in it. A key takes whole rows, and the blanks at which a line was
// wrapped stay behind the row above, all of them. So behind the last character stand
// the blanks that the text has at that place, up to its next line break, and only the
// cursor shows them:
//
//   - They fit into the row. The cursor is behind the last character by their number,
//     and one blank less or more is another column. A text without a blank there wants
//     the cursor right behind the character.
//   - They do not fit. The rest has an empty row of its own, with the cursor at the
//     beginning of it. A line break of the text at that place makes an empty row too.
//     The screen does not say how many blanks are on such a row, so any number passes
//     that goes past the edge. But there may only be as many empty rows as the text has
//     line breaks there, and one more when its blanks do not fit.
//
// So a composer that passes holds the caller's characters and, behind the last of them,
// what the text has there. Blanks between its words are not compared, here as in
// HoldsStartOf. Two more things cannot be told apart: a person may have taken out a
// blank or a line break at that place and typed it again, and blanks typed on an empty
// row may leave the cursor where it was. All of that is harmless: no character in the
// composer is anybody else's, and the key takes at most a few typed blanks with the
// caller's text.
//
// A marker, blank rows alone and another text have no such place. There the cursor must
// be at the end.
func (m *remover) cursorFits(scr screen.Reading, cols int) bool {
	blanks, ok := scr.BlanksBehind(m.Text)
	if !ok {
		return scr.CursorAtEnd
	}
	// The text rule leaves no other blank than the space, which takes one column.
	line, _, _ := strings.Cut(blanks, "\n")
	n, breaks := len(line), strings.Count(blanks, "\n")
	fit := scr.TextEnd+n <= cols-edgeFree
	// ComposerText leaves out the empty rows at the end.
	empty := scr.ComposerRows - 1 - strings.Count(scr.ComposerText, "\n")
	if empty == 0 {
		return fit && scr.CursorAtEnd == (n == 0) && scr.CursorPast == n
	}
	if !fit {
		breaks++
	}
	return scr.CursorAtEnd && empty <= breaks
}

// clear removes the caller's own text from the composer, one key at a time, each
// written by the look that read the composer. It returns true when the composer
// was read as empty and the first check may run, else false with the result set or
// the error that the lock function returns.
func (r *run) clear(l Locked) (bool, error) {
	t := r.timing
	for {
		k := &look{r: r}
		err := l.Frozen(r.deadline, k.check)
		if r.violation != "" {
			return false, errors.New("inject: " + r.violation)
		}
		if r.res.Outcome != "" {
			return false, nil
		}
		if err != nil {
			r.sessionError(err, "look at the composer")
			return false, nil
		}
		if !k.empty && !k.wrote {
			// The session did not run the look: finish says so.
			return false, nil
		}
		if k.empty && r.res.Keys == 0 {
			return true, nil
		}

		least := clearSettle
		if k.empty {
			least = t.ScreenQuiet // what the first check asks for
		}
		bound, ok := r.settleBound(least, t.CheckQuiet, max(t.FirstSettleMax, least))
		if !ok {
			r.end(OutcomeNotIdle, r.nearDetail("the deadline is too near to settle after a removal key"))
			return false, nil
		}
		drained, err := l.Settle(r.ctx, least, t.CheckQuiet, bound)
		if err != nil {
			r.sessionError(err, "settle after a removal key")
			return false, nil
		}
		if !drained {
			r.end(OutcomeNotIdle, "the screen did not settle after a removal key")
			return false, nil
		}
		if k.empty {
			return true, nil
		}
	}
}

// look is one Frozen call of a removal.
type look struct {
	r    *run
	runs int
	// empty is true when the composer was read as empty, wrote when the key was
	// written.
	empty, wrote bool
}

// check reads the composer and writes one removal key when every condition holds.
func (k *look) check(v View, write func([]byte) error) error {
	r, m := k.r, k.r.removal
	if k.runs++; k.runs > 1 {
		return r.repeated("a look at the composer")
	}
	rd, cl := r.read(v, "")
	m.last = rd
	scr := cl.Screen
	if scr.ComposerEmpty {
		k.empty = true
		// Before a removal has begun an empty composer says nothing of the text: the
		// client that works on it shows one, and an interrupt puts the text back.
		m.gone = m.Begun || r.res.Keys > 0
		return nil
	}

	if v.Ended() {
		rd.fail("session ended")
	}
	termFailures(rd)
	// An idle that rests on the report alone is enough here: a composer that holds
	// something can hide the state.
	switch cl.State {
	case idle.StateIdle:
	case idle.StateBlocked:
		rd.fail("blocked")
	default:
		rd.fail("state " + string(cl.State))
	}
	if scr.Working {
		rd.fail("the screen shows a turn")
	}
	if scr.BackgroundTask {
		rd.fail("the screen shows a background task")
	}
	// notCurrent fails the look for a reason that says its reading may be out of date.
	// Such a reading does not show that text is in the way. stale is the first reason.
	stale := ""
	notCurrent := func(why string) {
		rd.fail(why)
		if stale == "" {
			stale = why
		}
	}
	begun := m.Begun || r.res.Keys > 0
	held := false
	switch {
	case !scr.Composer:
		rd.fail("no composer")
	case r.res.Keys > 0 && !m.owns(scr, true):
		rd.fail("the composer holds other text after a removal key")
	case !m.owns(scr, begun), m.key == "":
		held = len(rd.Failed) == 0
		rd.fail(heldDetail)
	}
	if scr.ComposerRows > maxClearRows {
		rd.fail("the composer has too many rows")
	}
	if !m.cursorFits(scr, rd.Screen.Cols) {
		rd.fail("cursor not at the end of the composer")
	}
	if rd.OwnerQuiet < r.timing.OwnerQuiet {
		rd.fail("the owner typed too recently")
	}
	if r.res.Keys == 0 && rd.ScreenQuiet < r.timing.ScreenQuiet {
		notCurrent("the screen changed too recently")
	}
	at := composerAt{scr.ComposerText, scr.ComposerRows, rd.Screen.CursorX, rd.Screen.CursorY}
	if r.res.Keys > 0 && at == m.at {
		m.still++
	} else {
		m.still = 0
	}
	m.at = at
	if m.still >= maxStill {
		rd.fail("the removal key changes nothing")
	}
	if r.res.Keys >= maxKeys {
		rd.fail("too many removal keys")
	}
	// The clock and the PTY are read last, directly before the write.
	now := r.now()
	if why := r.stopped(); why != "" {
		notCurrent(why)
	} else if r.deadline.Sub(now) < clearLeft {
		rd.fail("the deadline is too near for a removal key")
	}
	if r.res.Keys > 0 && now.Sub(m.first) >= clearTime {
		rd.fail("the removal took too long")
	}
	if v.Pending() {
		notCurrent("output not yet read")
	}
	if len(rd.Failed) > 0 {
		why := rd.Failed[0]
		if held && stale != "" {
			// The answer is not about the text any more, and neither is its detail.
			held, why = false, stale
		}
		r.res.HeldText = held
		if cl.State == idle.StateBlocked {
			r.end(OutcomeBlocked, why)
		} else {
			r.end(OutcomeNotIdle, why)
		}
		return nil
	}

	if r.res.Keys == 0 {
		m.first = now
	}
	r.res.Keys++
	if err := write([]byte(m.key)); err != nil {
		r.died(err, "removal key write")
		return nil
	}
	k.wrote = true
	return nil
}

// remember returns what the caller must give the next call as its Removal
// (Result.Pasted).
func (r *run) remember() Removal {
	if r.pasteTried {
		return Removal{Text: r.msg.Text, Marker: r.marker, MarkerLines: r.markerLines}
	}
	if r.removal == nil || r.removal.gone {
		return Removal{}
	}
	left := r.removal.given
	if r.res.Keys > 0 {
		left.Begun = true
	}
	return left
}
