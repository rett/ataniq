package main

import (
	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"ataniq/internal/terminalconsole/deskgrid"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
	"golang.org/x/sys/unix"
)

// The terminal modes the session sets and gives back: the alternate screen,
// autowrap off (a row can then never wrap onto the next, whatever a width
// table says) and a hidden cursor.
const (
	screenOn  = "\x1b[?2004h\x1b[?1049h\x1b[?7l\x1b[?25l\x1b[2J"
	screenOff = "\x1b[?2004l\x1b[0m\x1b[?25h\x1b[?7h\x1b[?1049l"
)

// promptDwell starts after a newly displayed prompt's write and input flush.
const promptDwell = 600 * time.Millisecond

// makeRaw puts the terminal of f in raw mode and returns the function that
// restores it.
func makeRaw(f *os.File) (func(), error) {
	fd := int(f.Fd())
	old, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	if err != nil {
		return nil, err
	}
	t := *old
	t.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	t.Oflag &^= unix.OPOST
	t.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	t.Cflag &^= unix.CSIZE | unix.PARENB
	t.Cflag |= unix.CS8
	t.Cc[unix.VMIN], t.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, unix.TCSETS, &t); err != nil {
		return nil, err
	}
	return func() { unix.IoctlSetTermios(fd, unix.TCSETS, old) }, nil
}

// Use layout defaults for missing dimensions. A confirmation needs both
// dimensions from the output terminal at paint, read and dispatch.
func termSize(fd uintptr) (rows, cols int, known bool) {
	ws, err := unix.IoctlGetWinsize(int(fd), unix.TIOCGWINSZ)
	if err != nil {
		return 24, 80, false
	}
	rows, cols = int(ws.Row), int(ws.Col)
	known = rows > 0 && cols > 0
	if rows == 0 {
		rows = 24
	}
	if cols == 0 {
		cols = 80
	}
	return rows, cols, known
}

// keyMsg is one read of the keyboard, or the error that ended it.
type keyMsg struct {
	generation uint64
	data       []byte
	err        error
	prompt     *confirmationGeneration // prompt that data was typed at, if any; a quit read cancelled it
}

// missedKey is a key that was read and not taken, because the worker was busy
// with a refresh or a new screen had been painted. It never acts on a later
// screen. Until it is retired, the worker can still take a key that waits.
type missedKey struct {
	key        byte
	prompt     *confirmationGeneration // the prompt it was typed at, if any
	generation uint64                  // the paint it was typed at
}

func (k keyMsg) missed() missedKey {
	if len(k.data) != 1 {
		return missedKey{}
	}
	return missedKey{k.data[0], k.prompt, k.generation}
}

type deskTerminal struct {
	painted     atomic.Uint64
	resize      atomic.Uint64 // geometry changes observed by the reader or paint loop
	mu          sync.Mutex    // serialize reads of the tty and parser with a paint's input flush
	read        func([]byte) (int, error)
	fd          int32
	queued      func() (int, error)
	now         func() time.Time
	size        func(uintptr) (int, int, bool)
	ticks       <-chan time.Time
	parser      *ansi.Parser
	pasting     bool
	mouseBytes  int
	prompt      inputPrompt
	dwellUntil  time.Time               // nonzero until the arming flush completes
	cancellable bool                    // stays true across refits after the initial dwell
	drainedQuit *confirmationGeneration // owner of a decoded quit consumed by a flush
	drainedKey  missedKey               // the last single key consumed by a flush
}

type inputPrompt struct {
	generation *confirmationGeneration
	fits       bool
	lineWidth  int
	// exact: the prompt fits only at the size it was drawn at. A send's
	// confirmation shows its whole text, laid out for that size.
	exact      bool
	outputFD   uintptr
	rows, cols int
	resize     uint64 // SIGWINCH can coalesce a resize away and back
	// compose is the compose screen's session, which then takes the keyboard
	// (see deskTerminal.decode). It is never set with a generation.
	compose *composeSession
}

func (p inputPrompt) sampleOutput() (matches, fits bool) {
	if p.generation == nil {
		return true, true
	}
	rows, cols, known := termSize(p.outputFD)
	matches = known && rows == p.rows && cols == p.cols
	return matches, known && confirmationFits(rows, cols, p.lineWidth) && (matches || !p.exact)
}

// Under mu, check the output geometry on both sides of the input read.
// A later resize cannot make a key from an undrawn layout affirmative.
func (t *deskTerminal) readInput(buf []byte) ([]byte, int, error) {
	p := &t.prompt
	beforeMatch, beforeFit := p.sampleOutput()
	n, err := t.read(buf)
	if err != nil {
		return nil, 0, err
	}
	key := t.decode(buf[:n])
	afterMatch, afterFit := p.sampleOutput()
	if n > 0 && (!beforeMatch || !afterMatch) {
		t.resize.Add(1)
		// Clipping dismisses the prompt even during its initial dwell.
		// While it still fits, cancellation starts only after that dwell.
		initialDwell := !t.dwellUntil.IsZero() && !t.cancellable
		yes := len(key) == 1 && key[0] == 'y'
		if !p.fits || !beforeFit || !afterFit || (!initialDwell && !yes) {
			p.generation.cancelled.Store(true)
		}
		if initialDwell || !isQuit(key) {
			return nil, 0, nil
		}
	}
	return key, n, nil
}

func (t *deskTerminal) keyboard(f *os.File) {
	if t.now == nil {
		t.now = time.Now
	}
	t.read, t.fd = f.Read, int32(f.Fd())
	t.size = termSize
	t.queued = func() (int, error) { return unix.IoctlGetInt(int(t.fd), unix.TIOCINQ) }
	t.parser = ansi.NewParser()
	t.parser.SetHandler(ansi.Handler{HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
		if cmd == 'M' && len(params) == 0 {
			t.mouseBytes = 3
		}
		if cmd != '~' || len(params) != 1 {
			return
		}
		switch params[0].Param(-1) {
		case 200:
			t.pasting = true
		case 201:
			t.pasting = false
		}
	}})
}

func (t *deskTerminal) decode(buf []byte) []byte {
	if c := t.prompt.compose; c != nil {
		// The compose screen takes every byte, a paste among them, and gives
		// back only its own keys. The parser does not see them.
		if key := c.input(buf); key != 0 {
			return []byte{key}
		}
		return nil
	}
	single := len(buf) == 1 && !t.pasting && t.mouseBytes == 0 && t.parser.State() == parser.GroundState
	for _, b := range buf {
		if t.mouseBytes > 0 {
			t.mouseBytes--
			continue
		}
		t.parser.Advance(b)
	}
	if single && !t.pasting && t.parser.State() == parser.GroundState {
		return []byte{buf[0]}
	}
	return nil
}

func (t *deskTerminal) readKey(gen uint64, buf []byte) keyMsg {
	t.mu.Lock()
	defer t.mu.Unlock()
	if gen != t.painted.Load() {
		// The paint flushed the previous queue. Poll again before reading
		// so the first fresh key belongs to the new generation.
		return keyMsg{err: unix.EAGAIN}
	}
	// Sample before consuming the byte: descheduling after Read must not arm it.
	readAt := t.now()
	key, n, err := t.readInput(buf)
	if err != nil {
		return keyMsg{err: err}
	}
	key, err = t.promptKey(key, n)
	msg := keyMsg{generation: gen, data: key, err: err, prompt: t.prompt.generation}
	if !t.dwellUntil.IsZero() && !readAt.Before(t.dwellUntil) {
		// The reader got the lock before the dwell timer. This read and
		// everything still queued precede arming for confirmation.
		if err := t.finishDwell(); err != nil {
			return keyMsg{err: err}
		}
	}
	return msg
}

// Register a cancellation against the prompt that owned the bytes. Channel
// delivery may wait until after the worker has finished its reread.
func (t *deskTerminal) promptKey(key []byte, n int) ([]byte, error) {
	if n == 0 {
		return nil, nil // wake the loop for a read discarded by a resize
	}
	yes := len(key) == 1 && key[0] == 'y'
	if !t.dwellUntil.IsZero() && (!t.cancellable || yes) {
		return nil, unix.EAGAIN
	}
	if t.prompt.generation != nil && !(yes && t.prompt.fits) {
		t.prompt.generation.cancelled.Store(true)
		if !isQuit(key) {
			return nil, nil // a cancelling key cannot also open another action
		}
	}
	return key, nil
}

var errInputBusy = errors.New("terminal input queue still busy")

// A tty write can exceed the first readable count. Drain through the old
// prompt and parser until two consecutive checks find the input queue empty.
// Only this terminal reads the raw tty, and readKey holds the same lock.
func (t *deskTerminal) drainInput() error {
	var buf [256]byte
	for empty, batches := 0, 0; empty < 2; {
		queued, err := t.queued()
		if err != nil {
			return err
		}
		if queued == 0 {
			empty++
			continue
		}
		if batches == 64 {
			// Leave the observed bytes readable for any poll waiting on mu.
			// Submission cannot use a prompt whose flush did not finish.
			if t.prompt.generation != nil {
				t.prompt.generation.cancelled.Store(true)
			}
			t.dwellUntil = time.Time{}
			return errInputBusy
		}
		empty = 0
		key, n, err := t.readInput(buf[:min(queued, len(buf))])
		if err != nil {
			return err
		}
		key, _ = t.promptKey(key, n)
		if isQuit(key) {
			t.drainedQuit = t.prompt.generation
		}
		if len(key) == 1 {
			t.drainedKey = missedKey{key[0], t.prompt.generation, t.painted.Load()}
		}
		batches++
	}
	return nil
}

// With mu held, retire any poll that might have observed a drained key.
func (t *deskTerminal) finishDwell() error {
	if err := t.drainInput(); err == errInputBusy {
		return nil // the flush dismissed the prompt
	} else if err != nil {
		return err
	}
	// Retire polls that saw the drained queue even if this paint cannot arm.
	t.painted.Add(1)
	if !t.cancellable {
		if matches, _ := t.prompt.sampleOutput(); !matches {
			t.resize.Add(1)
		}
		if t.prompt.resize != t.resize.Load() {
			return nil // the refitted prompt must complete its own initial wait
		}
	}
	t.dwellUntil = time.Time{}
	t.cancellable = true
	return nil
}

// Arm an idle prompt at its deadline even when no key wakes the reader.
func (t *deskTerminal) checkDwell() (time.Duration, *confirmationGeneration, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	var remaining time.Duration
	var err error
	if !t.dwellUntil.IsZero() {
		remaining = t.dwellUntil.Sub(t.now())
		if remaining <= 0 {
			err = t.finishDwell()
			remaining = 0
		}
	}
	quit := t.drainedQuit
	t.drainedQuit = nil
	return remaining, quit, err
}

func (t *deskTerminal) takeDrainedKey() missedKey {
	t.mu.Lock()
	defer t.mu.Unlock()
	k := t.drainedKey
	t.drainedKey = missedKey{}
	return k
}

func (t *deskTerminal) publishPaint(prompt inputPrompt) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.drainInput(); err != nil {
		return err
	}
	if old := t.prompt.compose; old != prompt.compose {
		if old != nil {
			// Back to single keys: the parser starts afresh, inside a paste
			// if the compose screen ended in one.
			if t.parser != nil {
				t.parser.Reset()
			}
			t.pasting, t.mouseBytes = old.pasting(), 0
		}
		if prompt.compose != nil {
			prompt.compose.enter(t.pasting)
		}
	}
	newGeneration := prompt.generation != t.prompt.generation
	if newGeneration {
		t.cancellable = false
	}
	if prompt.generation == nil {
		t.dwellUntil = time.Time{}
	} else if newGeneration || (prompt.fits && prompt != t.prompt) {
		t.dwellUntil = t.now().Add(promptDwell)
	}
	t.prompt = prompt
	t.painted.Add(1)
	return nil
}

func (t *deskTerminal) readKeys(ctx context.Context, f *os.File) <-chan keyMsg {
	t.keyboard(f)
	return t.pollKeys(ctx, unix.Poll, t.readKey)
}

func (t *deskTerminal) pollKeys(ctx context.Context, poll func([]unix.PollFd, int) (int, error), read func(uint64, []byte) keyMsg) <-chan keyMsg {
	ch := make(chan keyMsg)
	go func() {
		fds := []unix.PollFd{{Fd: t.fd, Events: unix.POLLIN}}
		buf := make([]byte, 256)
		for {
			gen := t.painted.Load()
			_, err := poll(fds, -1)
			if err == unix.EINTR {
				continue
			}
			msg := keyMsg{err: err}
			if err == nil {
				msg = read(gen, buf)
				if msg.err == unix.EAGAIN {
					continue
				}
			}
			select {
			case ch <- msg:
			case <-ctx.Done():
				return
			}
			if msg.err != nil {
				return
			}
		}
	}()
	return ch
}

// isQuit reports whether one read of the keyboard is a single q, Ctrl-C or
// Ctrl-D. A paste that holds a q is not a key.
func isQuit(b []byte) bool {
	return len(b) == 1 && (b[0] == 'q' || b[0] == 3 || b[0] == 4)
}

// Each published screen belongs to one reading of one connection, and to the
// later ones that changed nothing (see unchanged). A key for a superseded
// screen cannot act on a new selection or survive a reconnect.
type deskScreen struct {
	deskState
	view       *View
	play       *playback // the open recording, nil without one; paint then shows nothing else
	viewError  string    // fixed broker text for this selection, independent of command receipts
	waiting    string
	submitting chan uint64 // receives the resize revision after the verified paint and flush
	missed     keyNote     // the footer's word on a key typed at this screen; only the terminal loop's copy sets it
}

// keyNote is what the footer says about a key that the worker has not taken.
type keyNote uint8

const (
	noKeyNote keyNote = iota
	// keyMissed: a key was dropped and can no longer act, and no key waits that
	// could.
	keyMissed
	// keyWaits: a key waits and can still act, because the worker has not taken
	// a key of this screen yet. It hides a keyMissed for another key until the
	// worker takes the one that waits.
	keyWaits
)

// words is the note that goes before a footer's help.
func (n keyNote) words() string {
	if n == keyWaits {
		return waitsNote
	}
	return missedNote
}

// atPrompt is the whole footer of a prompt that has no room for words ahead of
// its keys.
func (n keyNote) atPrompt() string {
	if n == keyWaits {
		return waitsPromptNote
	}
	return missedPromptNote
}

const (
	// missedNote fits the narrowest screen, 24 columns.
	missedNote = "Key missed. Press again."
	waitsNote  = "Key waits."
	// The footer of a prompt without room for the note ahead of its keys. Both
	// are shorter than any confirmation line.
	missedPromptNote = "Missed. y again, other key cancels"
	waitsPromptNote  = "Waits. Other key cancels"
)

// wants reports whether k, which waits or was dropped, would mean something if it
// were pressed now on this screen. A key that was typed at another prompt, or
// before the prompt was shown, does not: the user has to read the prompt first.
func (s *deskScreen) wants(k missedKey, now time.Time) bool {
	switch {
	case s.promptLive():
		// A quit typed at this prompt has cancelled it.
		return k.key == 'y' && k.prompt == s.generation
	case s.compose != nil:
		// The compose screen gives only its own keys and Ctrl-C and Ctrl-D.
		return k.key == keyReview || k.key == keyComposeClose || k.key == 3 || k.key == 4
	case isQuit([]byte{k.key}):
		return true
	case s.play != nil:
		// p closes the recording, and the others are the keys of its player.
		return k.key == 'p' || playKey(k.key)
	case k.key == 0 || s.waiting != "" || s.submitting != nil:
		return false
	}
	v := s.viewAt(now)
	switch k.key {
	case 'j', 'k':
		return v.Select
	case 'n':
		return s.pending.canCycle()
	case 'r':
		return s.pending.current().Op != ""
	case 'p':
		return v.Play
	}
	for _, b := range bindings {
		if b.key == k.key && v.Ops.has(b.op) {
			return true
		}
	}
	return false
}

type deskKey struct {
	screen     *deskScreen
	key        byte
	rows, cols int
	resize     uint64
}

func deskFrameFits(rows, cols int) bool { return rows >= 8 && cols >= 24 }

// A receipt ends with the broker's hexadecimal command ID. Keep the ID
// together when it fits on a row, including after a terminal resize.
func noteRows(note string, cols int) []string {
	if deskgrid.TextWidth(note) > cols {
		if rows := splitNote(note, cols); rows != nil {
			return rows
		}
	}
	return []string{note}
}

// splitNote puts the command ID that ends note on rows of its own. It is nil for
// a note without one.
func splitNote(note string, cols int) []string {
	split := strings.LastIndex(note, " (")
	if split < 0 {
		return nil
	}
	result := note[:split]
	id, closed := strings.CutSuffix(note[split+2:], ")")
	if !closed || len(id) != 32 || strings.Trim(id, "0123456789abcdef") != "" {
		return nil
	}
	if len(result) > cols {
		result = strings.TrimPrefix(result, "lead.")
	}
	if len(id) > cols {
		return []string{result, id[:cols], id[cols:]}
	}
	return []string{result, id}
}

// removedProject is the first line of launchRows for a row that the daemon
// marks as a removed project's.
const removedProject = "Removed project"

// launchRows describes the directory record, independent of the live pane.
// Only fixed text and validated ASCII fields enter these bars. Never show a
// partial epoch or intent, even when a receipt leaves only one free row.
// A removed project's row says so first, and the rest gets the room left.
func launchRows(row clientapi.DirectoryRow, room, cols int) []string {
	if row.Target == "" || room <= 0 {
		return nil
	}
	if row.Removed {
		row.Removed = false
		return append([]string{removedProject}, launchRows(row, room-1, cols)...)
	}
	const provider = "Provider unverified"
	launch := "No launch recorded"
	var intent string
	switch {
	case row.Launch != nil && row.Launch.Valid():
		intent = "intent " + row.Launch.Intent
		launch = fmt.Sprintf("Recorded launch epoch %d", row.Launch.Epoch)
		if row.Stale {
			launch = fmt.Sprintf("Stale launch epoch %d", row.Launch.Epoch)
		} else if len(launch) > cols || (room == 1 && len(launch+"  "+intent+"  "+provider) > cols) {
			// Keep the full intent on a short, 80-column screen.
			launch = fmt.Sprintf("Launch epoch %d", row.Launch.Epoch)
		}
	case row.Stale:
		launch = "Stale launch unknown"
	case row.Launch != nil:
		launch = "Launch unknown"
	}
	full := launch
	if intent != "" {
		full += "  " + intent
	}
	if line := full + "  " + provider; len(line) <= cols {
		return []string{line}
	}
	summary := launch + "  " + provider
	if room == 1 {
		if len(summary) <= cols {
			return []string{summary}
		}
		return []string{provider}
	}
	if len(full) <= cols {
		return []string{full, provider}
	}
	if len(launch) > cols {
		return []string{"Enlarge for launch", provider}
	}
	if len(intent) > cols {
		intent = "Enlarge for intent"
	}
	if len(summary) <= cols {
		return []string{summary, intent}
	}
	if room >= 3 {
		return []string{launch, intent, provider}
	}
	return []string{launch, provider}
}

// At open, size the renderer for the ordinary one-line note. A wrapped
// receipt or resize can temporarily clip the pane, down to zero rows.
func deskPane(row clientapi.DirectoryRow, rows, cols, notes int) (deskgrid.Rect, []string) {
	space := rows - 5 - notes // header, selection, card, confirmation and help
	room := space
	if room > 1 {
		room-- // keep at least one line of output when possible
	}
	details := launchRows(row, room, cols)
	return deskgrid.Rect{Row: 4, Col: 1, Rows: space - len(details), Cols: cols}, details
}

// bottomRows is the part of a grid that a pane of so many rows shows, and how
// many rows are hidden above it. A grid can be taller than the pane, and a
// prompt is at the end of what a lead wrote, so the part ends at the last row
// with content unless that fits from the top. The grid is shared with its view:
// the result has its own slice of the same rows.
func bottomRows(g *deskgrid.Grid, rows int) (*deskgrid.Grid, int) {
	if g == nil {
		return nil, 0
	}
	end := len(g.Rows)
	for end > 0 && blankRow(g.Rows[end-1]) {
		end--
	}
	hidden := max(end-max(rows, 0), 0)
	return &deskgrid.Grid{Rows: g.Rows[hidden:]}, hidden
}

// blankRow reports whether nothing of a row shows on a plain screen.
func blankRow(row []deskgrid.Cell) bool {
	for _, c := range row {
		if c.Rune != ' ' && c.Rune != 0 || c.BG != deskgrid.Default ||
			c.Attrs&(deskgrid.Reverse|deskgrid.Underline|deskgrid.Strike) != 0 {
			return false
		}
	}
	return true
}

func (s *deskScreen) paint(rows, cols int, now time.Time) []byte {
	if !deskFrameFits(rows, cols) {
		return deskgrid.Text([]byte("\x1b[2J"), 1, 1, min(cols, 9999), "terminal too small")
	}
	if s.play != nil {
		return s.paintPlayback(rows, cols, now)
	}
	rows, cols = min(rows, deskgrid.MaxRows), min(cols, deskgrid.MaxCols)
	v := s.viewAt(now)
	header := "ataniq-desk   view tier"
	switch v.Header {
	case headerLocked:
		header += "   desk locked; unlock on the seat"
	case headerWaiting:
		header += "   " + s.waiting
	case headerOpen:
		header = fmt.Sprintf("ataniq-desk   control window open   epoch %d", v.Epoch)
	case headerRootStop:
		header = fmt.Sprintf("ROOT stop-only   emergency window   epoch %d", v.Epoch)
	case headerForeign:
		header += "   control window unavailable"
	case headerPending:
		header += "   seat decision pending"
	case headerUnresolved:
		header += "   request pending or unknown"
	case headerNone:
		header += "   no active control window"
	default:
		// Without a row, or with a status the desk could not read, no window
		// state and no card are shown. The request ID stays for the
		// connection-wide close.
		header += "   window status unavailable"
	}
	pending := s.pending.current()
	notes, result := s.notes(v, cols)
	firstNote := rows - 1 - len(notes)
	pane, details := deskPane(s.row(), rows, cols, len(notes))
	// Lead cells occupy rows 4 through the row before the launch details.
	// Every other row is broker-owned and is painted after the pane.
	var grid *deskgrid.Grid
	// The compose screen and a send's confirmation take the pane, and the
	// lead's output stays hidden while they show. The confirmation shows the
	// whole text, or the footer asks for a larger terminal.
	sending := s.promptLive() && s.confirm.Op == clientapi.OpLeadSend && v.Ops.has(s.confirm.Op)
	label := "No lead selected"
	r := s.row()
	if r.Target != "" {
		lead := fmt.Sprintf("%d/%d   %s   ", s.index+1, len(s.rows), r.LeadRole)
		label = lead + r.Authority
		// The recording state goes after the whole view status and ahead of
		// the row's identity, whose authority alone can fill the row.
		if recording := s.recordingText(); recording != "" {
			label = recording + "   " + label
		}
		// Keep view status ahead of long roles, including on the last
		// repaint of a failed renderer before the worker drops the pane.
		status := s.viewError
		var greeting string
		if s.view != nil && v.Ops.View {
			status, grid = s.view.display()
			if status == StateRunning {
				status = "live output"
				if grid == nil {
					status = "waiting for screen"
				} else if s.view.quiet(now) {
					status += "   no update for 30s or more"
				}
				// Ahead of the role too: rows that are not shown matter more.
				var hidden int
				if grid, hidden = bottomRows(grid, pane.Rows); hidden == 1 {
					status += "   1 row hidden above"
				} else if hidden > 1 {
					status += fmt.Sprintf("   %d rows hidden above", hidden)
				}
				greeting = "   (greeting matched lead and epoch only)"
			}
		}
		if status != "" {
			label = status + "   " + label
		}
		if r.Stale {
			label = "stale   " + label + "   " + r.StaleReason
		}
		// A long instance is cut where it does not fit, while the free row for
		// notes shows the whole of it.
		if short, whole := shortInstance(r.Authority), "Instance "+r.Authority; short != "" && notes[0] == "" &&
			s.compose == nil && !sending && deskgrid.TextWidth(label) > cols && len(whole) <= cols {
			label = strings.Replace(label, lead+r.Authority, lead+short, 1)
			notes[0] = whole
		}
		if greeting != "" && deskgrid.TextWidth(label)+len(greeting) <= cols {
			label += greeting
		}
	}
	switch {
	case s.compose != nil:
		grid, label = s.compose.grid(pane.Rows, cols), "Message to "+r.LeadRole
	case sending:
		grid, label = s.send.grid(cols), "Review the message to "+r.LeadRole
	}
	out := deskgrid.Draw(nil, pane, grid)
	out = styled(out, 1, cols, deskgrid.Bold, header)
	out = deskgrid.Text(out, 2, 1, cols, label)
	cardLine := ""
	if v.Code {
		cardLine = desk.CardLine(s.card.Code, s.card.Expires, now)
		if len(cardLine) > cols {
			cardLine = "Seat card code: " + s.card.Code
		}
	}
	if cardLine != "" {
		out = styled(out, 3, cols, deskgrid.Bold|deskgrid.Reverse, cardLine)
	} else {
		out = deskgrid.Text(out, 3, 1, cols, ruleText("", cols))
	}
	for i, detail := range details {
		if i == 0 {
			detail = ruleText(detail, cols) // it ends the pane
		}
		out = deskgrid.Text(out, firstNote-len(details)+i, 1, cols, detail)
	}
	weight := deskgrid.Attrs(0)
	if result {
		weight = deskgrid.Bold
	}
	for i, note := range notes {
		out = styled(out, firstNote+i, cols, weight, note)
	}
	line, lineStyle := "", deskgrid.Bold
	if s.promptLive() && v.Ops.has(s.confirm.Op) {
		line, lineStyle = s.confirmationLine(), deskgrid.Reverse
	}
	help := "q quit"
	if v.Select {
		help = "j/k select   " + help
	}
	if line != "" {
		if s.fitsAt(rows, cols, now) {
			help = "y confirm   any other key cancels"
		} else {
			help = "Enlarge terminal to confirm"
		}
	} else if s.compose != nil {
		line, help = s.compose.status(), s.compose.footer(cols, s.missed)
	} else {
		if pending.Op != "" {
			line = s.note
		}
		if line == "" && s.unsent.open && (pending.Op != "" || s.note != "") {
			// Another result has the row above.
			line = strings.Join(s.resultRows(unsentNote, s.unsent.lead, cols), "  ")
		}
		if s.waiting == "" && s.pending.count > 0 {
			if pending.Op == "" {
				help = "n pending   " + help
			} else if s.pending.canCycle() {
				help = fmt.Sprintf("r receipt  n next %d/%d   ", s.pending.cursor+1, s.pending.count) + help
			} else {
				help = "r receipt   " + help
			}
		}
		var hints []string
		for _, b := range bindings {
			if v.Ops.has(b.op) {
				hints = append(hints, string(b.key)+" "+b.label)
			}
		}
		if v.Play {
			hints = append(hints, playHint) // last: it takes no room from a key that acts
		}
		if len(hints) > 0 {
			help += "   " + strings.Join(hints, "   ")
		}
	}
	if s.submitting != nil {
		help = "q quit"
	}
	if s.missed != noKeyNote && s.compose == nil {
		// In the footer it hides no receipt, code or confirmation.
		withNote := s.missed.words() + "   " + help
		switch {
		case s.promptLive() && len(withNote) > cols:
			help = s.missed.atPrompt() // the way to cancel stays visible
		default:
			help = withNote
		}
	}
	if line == "" {
		lineStyle = 0
	}
	out = styled(out, rows-1, cols, lineStyle, line)
	return deskgrid.Text(out, rows, 1, cols, help)
}

// viewAt is deskState.viewAt for the screen, which also knows whether the
// worker is waiting or submitting.
func (s *deskScreen) viewAt(now time.Time) deskView {
	in := s.deskState.viewInput(now)
	in.Waiting, in.Submitting = s.waiting != "", s.submitting != nil
	return deriveView(in)
}

func (s *deskScreen) fits(rows, cols int) bool { return s.fitsAt(rows, cols, time.Now()) }

// fitsAt reports whether the confirmation fits completely: its line, and for
// a send the whole text in the pane that paint gives it at now.
func (s *deskScreen) fitsAt(rows, cols int, now time.Time) bool {
	if !confirmationFits(rows, cols, len(s.confirmationLine())) {
		return false
	}
	if s.confirm.Op != clientapi.OpLeadSend {
		return true
	}
	rows, cols = min(rows, deskgrid.MaxRows), min(cols, deskgrid.MaxCols)
	notes, _ := s.notes(s.viewAt(now), cols)
	pane, _ := deskPane(s.row(), rows, cols, len(notes))
	return len(s.send.grid(cols).Rows) <= pane.Rows
}

// notes are the rows above the confirmation line, and whether they are a result or
// another word on what was done, not a standing hint. A result names its lead where
// another one is selected.
func (s *deskScreen) notes(v deskView, cols int) (rows []string, result bool) {
	info, lead := s.note, s.noteLead()
	result = info != ""
	switch pending := s.pending.current(); {
	case pending.Op != "":
		info, lead, result = pending.message(), pending.lead(), true
	case info == "" && s.unsent.open:
		info, lead, result = unsentNote, s.unsent.lead, true
	case info == "" && v.NoteDialogWaiting:
		info = "Waiting on a dialog nobody can answer here."
	case info == "" && v.NoteStopCountUnknown:
		info = "Root Stop needs a confirmed coordinator count."
	case info == "" && v.NoteCountUnknown:
		info = "Brake-stop unavailable: coordinator count unknown."
	}
	return s.resultRows(info, lead, cols), result
}

func confirmationFits(rows, cols, width int) bool {
	return deskFrameFits(rows, cols) && width <= min(cols, deskgrid.MaxCols)
}

var bindings = []struct {
	key       byte
	label, op string
}{
	{'v', "view", viewwire.OpViewOpen}, {'w', "request window", clientapi.OpWindowRequest},
	{'s', "request start", clientapi.OpStartRequest}, {'s', "start", clientapi.OpLeadStart},
	{'x', "stop", clientapi.OpLeadStop}, {'m', "message", clientapi.OpLeadSend}, {'b', "brake-stop", clientapi.OpBrakeStop},
	// After the stops, whose hints a narrow footer then cuts no sooner.
	{'i', "interrupt", clientapi.OpLeadInterrupt},
	{'c', "close window", clientapi.OpWindowClose}, {'L', "lock desk", clientapi.OpDeskLock},
}

// playHint is the footer's word on p, which is no binding: it asks the daemon for
// nothing.
const playHint = "p recording"

// session keeps terminal hangup and quit responsive during a slow handshake,
// directory read or start. The worker owns the connections and view lifetimes.
func (terminal *deskTerminal) session(d *deps, conn net.Conn, dial func() (net.Conn, error), views *Views) (err error) {
	restore, err := makeRaw(d.stdin)
	if err != nil {
		return err
	}
	var outcome deskOutcome
	defer func() {
		restore()
		// The alternate screen is gone and the worker has handed back
		// every pending ID, even if a terminal failure ended the loop.
		if diagnostic := outcome.diagnostic(); diagnostic != "" {
			if err != nil {
				err = errors.New(diagnostic)
			} else {
				say(d, "%s", diagnostic)
			}
		}
	}()
	sigs, stop := d.signals()
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	keys := terminal.readKeys(ctx, d.stdin)
	updates := make(chan *deskScreen)
	actions := make(chan deskKey)
	ended := make(chan error, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); ended <- outcome.manageDesk(ctx, conn, dial, views, updates, actions) }()
	defer func() { cancel(); <-finished }()
	return terminal.loop(d.stdout, sigs, keys, updates, actions, ended)
}

type terminalOutput interface {
	io.Writer
	Fd() uintptr
}

func (t *deskTerminal) loop(out terminalOutput, sigs <-chan os.Signal, keys <-chan keyMsg, updates <-chan *deskScreen, actions chan<- deskKey, ended <-chan error) error {
	if _, err := io.WriteString(out, screenOn); err != nil {
		return err
	}
	defer io.WriteString(out, screenOff)
	s := &deskScreen{waiting: "connecting"}
	var painted *deskScreen
	var paintedPrompt inputPrompt
	var changed <-chan struct{}
	var held deskKey                       // a key the worker was not yet waiting for
	var heldAt uint64                      // the paint that held was typed at
	var heldDraft desk.Draft               // the compose screen's draft that held was typed at
	var heldPrompt *confirmationGeneration // the prompt that held was typed at, if any
	var deliver chan<- deskKey             // actions while held waits, otherwise nil
	waiting := func() missedKey { return missedKey{held.key, heldPrompt, heldAt} }
	ticks := t.ticks
	if ticks == nil {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		ticks = tick.C
	}
	outputFD := out.Fd()
	// A resize may be ready alongside a key or the verified screen.
	pendingSignal := func() (os.Signal, bool) {
		select {
		case sig := <-sigs:
			return sig, true
		default:
			return nil, false
		}
	}
	// missed is the key that the footer calls missed once no key waits: a dropped
	// one, or the one that waits, in case it is retired. It lasts until the
	// worker takes a key or this one would mean nothing. taken is the last key
	// the worker took, at the paint takenAt. The same key again is only a repeat
	// while the worker acts on that, and also later if it was typed at that paint,
	// before its result was shown: pressed once more, a v would close its view.
	var missed missedKey
	var lost missedKey // a later key, dropped while held waited; missed once held is taken
	var taken deskKey
	var takenAt uint64
	drop := func(k missedKey) bool {
		repeat := k.key == taken.key && (taken.screen == s || k.generation <= takenAt)
		if repeat || !s.wants(k, time.Now()) {
			return false
		}
		missed = k
		return true
	}
	// retire drops the key that waits, for good, if it can no longer act. A new
	// screen retires it. A key typed at a prompt also goes with that prompt and
	// with a resize. A cancel (key 0) stays: it wakes the worker, which then clears
	// the dismissed prompt. On the compose screen it goes when the draft changes:
	// the reader puts text in the draft before its message comes here.
	retire := func(prompt inputPrompt) {
		if deliver == nil {
			return
		}
		gone := held.screen != s
		if heldPrompt != nil && held.key != 0 {
			gone = gone || heldPrompt.cancelled.Load() || held.resize != prompt.resize
		}
		if !gone && s.compose != nil {
			draft, _, _ := s.compose.state()
			gone = draft != heldDraft
		}
		if gone {
			deliver = nil
		}
	}
	for {
		resize := t.resize.Load()
		rows, cols, known := t.size(outputFD)
		if paintedPrompt.generation != nil && (!known || rows != paintedPrompt.rows || cols != paintedPrompt.cols) {
			resize = t.resize.Add(1)
		}
		now := time.Now()
		if s.promptLive() && (!known || !deskFrameFits(rows, cols) || !s.viewAt(now).Ops.has(s.confirm.Op)) {
			// This frame cannot show the prompt. Dismiss it at paint time.
			s.generation.cancelled.Store(true)
		}
		var prompt inputPrompt
		if s.promptLive() {
			width := len(s.confirmationLine())
			prompt = inputPrompt{
				generation: s.generation, fits: s.fitsAt(rows, cols, now), lineWidth: width,
				exact: s.confirm.Op == clientapi.OpLeadSend, outputFD: outputFD, rows: rows, cols: cols, resize: resize,
			}
		} else if s.compose != nil {
			prompt = inputPrompt{compose: s.compose}
		}
		// Only y is wanted at a prompt, and it cancels one that does not fit.
		fits := prompt.generation == nil || prompt.fits
		if missed.key != 0 && !(fits && s.wants(missed, now)) {
			missed = missedKey{}
			// The note can have been for a later key, dropped while held waited.
			// Then held gets it back, also if this screen retires held now.
			if fits && deliver != nil {
				drop(waiting())
			}
		}
		// Retire before the paint, so that a key that the footer calls missed can
		// never act, and one that it says waits still can.
		retire(prompt)
		// The note is no part of the published screen or of its prompt, so it
		// neither flushes input nor starts a new wait.
		frame := *s
		switch {
		// Once the worker has taken a key of this screen, it publishes a new one,
		// so a key held after that cannot act.
		case deliver != nil && taken.screen != s && fits && s.wants(waiting(), now):
			frame.missed = keyWaits
		case missed.key != 0:
			frame.missed = keyMissed
		}
		if _, err := out.Write(frame.paint(rows, cols, now)); err != nil {
			return nil
		}
		if painted != s || paintedPrompt != prompt {
			switch err := t.publishPaint(prompt); err {
			case nil:
				if painted != s && s.submitting != nil {
					endRows, endCols, endKnown := t.size(outputFD)
					if !endKnown || endRows != rows || endCols != cols {
						t.resize.Add(1)
					}
					if sig, pending := pendingSignal(); pending {
						if sig != syscall.SIGWINCH {
							return nil
						}
						t.resize.Add(1)
					}
					s.submitting <- t.resize.Load()
				}
				painted, paintedPrompt = s, prompt
				if drop(t.takeDrainedKey()) {
					continue // show the note now, not at the next tick
				}
			case errInputBusy:
				if s.generation != nil {
					s.generation.cancelled.Store(true)
				}
				painted = nil // retry the flush before dispatching or acknowledging
			default:
				return err
			}
		}
		var dwell <-chan time.Time
		if remaining, quit, err := t.checkDwell(); err != nil {
			return err
		} else if quit != nil && quit == s.generation {
			return nil
		} else if remaining > 0 {
			dwell = time.After(remaining)
		}
		if prompt.generation != nil && prompt.resize != t.resize.Load() {
			continue // the flush observed another resize during this paint
		}
		// Look again after the paint, and for a resize still pending. The reader can
		// have ended the prompt or changed the draft meanwhile. Its message then
		// follows and repaints, so no paint is due here: one could flush the cancel
		// that has to reach the worker. A signal or a cancellation can still come
		// after this look, so the worker refuses such a key too: by its current
		// screen, promptLive and the resize of the verified paint.
		retire(prompt)
		if deliver != nil && heldPrompt != nil && held.key != 0 {
			if sig, pending := pendingSignal(); pending {
				if sig != syscall.SIGWINCH {
					return nil
				}
				t.resize.Add(1)
				deliver = nil
				continue
			}
		}
		select {
		case deliver <- held:
			deliver = nil
			if held.key != 0 {
				taken, takenAt, missed = held, heldAt, lost
			}
		case <-dwell:
		case sig := <-sigs:
			if sig != syscall.SIGWINCH {
				return nil
			}
			t.resize.Add(1)
		case k := <-keys:
			if k.err != nil {
				return nil
			}
			if isQuit(k.data) && k.prompt != nil && k.prompt == s.generation {
				return nil
			}
			if painted == nil {
				continue
			}
			samePaint := k.generation == t.painted.Load()
			if isQuit(k.data) && samePaint {
				return nil
			}
			if prompt.generation != nil && prompt.resize != t.resize.Load() {
				continue
			}
			if !samePaint {
				drop(k.missed())
				continue
			}
			key := byte(0)
			if len(k.data) == 1 {
				key = k.data[0]
			}
			rows, cols, known = t.size(outputFD)
			if key == 'y' {
				// Both channels may have been ready. A pending resize
				// retires this paint even if the dimensions match again.
				if sig, pending := pendingSignal(); pending {
					if sig != syscall.SIGWINCH {
						return nil
					}
					t.resize.Add(1)
					continue
				}
				if !known || !prompt.fits || rows != prompt.rows || cols != prompt.cols {
					key = 0
				}
			}
			if s.promptLive() && key != 'y' {
				s.generation.cancelled.Store(true)
				key = 0 // this key cancels the prompt; it cannot open another
			}
			if s.compose != nil && key != keyReview && key != keyComposeClose {
				// The reader put any text in the draft: paint it. A key that
				// waits must not change the screen under someone who types on.
				deliver = nil
				continue
			}
			if deskFrameFits(rows, cols) {
				if s.play != nil && key != 'p' {
					// While a recording is shown the worker gets p and nothing else,
					// not even a key 0. The player acts on no lead, so its keys also
					// go past a p that waits. That p can still be dropped by a new
					// screen, so it keeps its note.
					if key != 0 {
						s.play.key(key)
						if deliver == nil {
							missed = missedKey{}
						}
					}
					continue
				}
				action := deskKey{s, key, rows, cols, prompt.resize}
				typed := missedKey{key, k.prompt, k.generation}
				if deliver == nil || !s.wants(waiting(), time.Now()) {
					lost = missedKey{}
				} else if key != held.key {
					// Another key does not replace one that waits and would do
					// something: after a j, an x would act on the row that the j
					// was to leave. A key 0 without a prompt is such another key.
					if drop(typed) {
						lost = typed
					}
					continue
				}
				// Only the same key again takes the place of such a key. Any key
				// takes that of one that would do nothing, such as a y whose prompt
				// a cancel (key 0) has just ended.
				deliver = nil
				select {
				case actions <- action:
					if key != 0 {
						taken, takenAt, missed = action, k.generation, lost
					}
				default:
					// The worker is reading, acts on an earlier key, or does not wait yet.
					held, heldAt, heldPrompt, deliver = action, k.generation, prompt.generation, actions
					if s.compose != nil {
						heldDraft, _, _ = s.compose.state()
					}
					drop(typed)
				}
			}
		case s = <-updates:
			changed = nil
			if s.view != nil {
				changed = s.view.Updated()
			}
			if s.play != nil {
				changed = s.play.Updated()
			}
		case <-changed:
		case <-ticks:
		case err := <-ended:
			return err
		}
	}
}
