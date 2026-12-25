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
	// A key that took a wrapped row away left the blank of the wrap behind the row
	// above, and the cursor stands behind that blank. Before a removal has begun the
	// blank would be one that somebody typed.
	if !scr.CursorAtEnd && !(begun && scr.CursorPastBlank) {
		rd.fail("cursor not at the end of the composer")
	}
	if scr.ComposerRows > maxClearRows {
		rd.fail("the composer has too many rows")
	}
	if rd.OwnerQuiet < r.timing.OwnerQuiet {
		rd.fail("the owner typed too recently")
	}
	if r.res.Keys == 0 && rd.ScreenQuiet < r.timing.ScreenQuiet {
		rd.fail("the screen changed too recently")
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
		rd.fail(why)
	} else if r.deadline.Sub(now) < clearLeft {
		rd.fail("the deadline is too near for a removal key")
	}
	if r.res.Keys > 0 && now.Sub(m.first) >= clearTime {
		rd.fail("the removal took too long")
	}
	if v.Pending() {
		rd.fail("output not yet read")
	}
	if len(rd.Failed) > 0 {
		r.res.HeldText = held
		if cl.State == idle.StateBlocked {
			r.end(OutcomeBlocked, rd.Failed[0])
		} else {
			r.end(OutcomeNotIdle, rd.Failed[0])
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
