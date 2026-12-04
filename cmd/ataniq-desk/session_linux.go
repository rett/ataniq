package main

import (
	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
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

// termSize is the terminal's size, or 24 by 80 when it reports none.
func termSize(f *os.File) (rows, cols int) {
	ws, err := unix.IoctlGetWinsize(int(f.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Row == 0 || ws.Col == 0 {
		return 24, 80
	}
	return int(ws.Row), int(ws.Col)
}

// keyMsg is one read of the keyboard, or the error that ended it.
type keyMsg struct {
	generation uint64
	data       []byte
	err        error
}

type deskTerminal struct{ painted atomic.Uint64 }

// readKeys reads the keyboard until it fails. The reader goroutine ends with
// the process; a read error (the terminal hung up) is the last message.
func (t *deskTerminal) readKeys(ctx context.Context, f *os.File) <-chan keyMsg {
	ch := make(chan keyMsg)
	fd := int32(f.Fd())
	go func() {
		p := ansi.NewParser()
		pasting := false
		mouseBytes := 0
		p.SetHandler(ansi.Handler{HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if cmd == 'M' && len(params) == 0 {
				mouseBytes = 3
			}
			if cmd != '~' || len(params) != 1 {
				return
			}
			switch params[0].Param(-1) {
			case 200:
				pasting = true
			case 201:
				pasting = false
			}
		}})
		buf := make([]byte, 256)
		// Wait for input before sampling the screen. Sampling after Read
		// could assign a newer paint if the reader was descheduled.
		fds := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
		for {
			_, err := unix.Poll(fds, -1)
			if err == unix.EINTR {
				continue
			}
			gen := t.painted.Load()
			var n int
			if err == nil {
				n, err = f.Read(buf)
			}
			if n > 0 {
				single := n == 1 && !pasting && mouseBytes == 0 && p.State() == parser.GroundState
				for _, b := range buf[:n] {
					if mouseBytes > 0 {
						mouseBytes--
						continue
					}
					p.Advance(b)
				}
				var key []byte
				if single && !pasting && p.State() == parser.GroundState {
					key = []byte{buf[0]}
				}
				select {
				case ch <- keyMsg{data: key, generation: gen}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				select {
				case ch <- keyMsg{err: err}:
				case <-ctx.Done():
				}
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

// bar draws a reversed row of text across the screen.
func bar(dst []byte, row, cols int, text string) []byte {
	var cells []deskgrid.Cell
	for _, r := range deskgrid.FilterText(text) {
		cells = append(cells, deskgrid.Cell{Rune: r, Attrs: deskgrid.Reverse})
	}
	for len(cells) < cols {
		cells = append(cells, deskgrid.Cell{Rune: ' ', Attrs: deskgrid.Reverse})
	}
	return deskgrid.Draw(dst, deskgrid.Rect{Row: row, Col: 1, Rows: 1, Cols: cols}, &deskgrid.Grid{Rows: [][]deskgrid.Cell{cells}})
}

// Each published screen belongs to one reading of one connection. A key for
// a superseded screen cannot act on a new selection or survive a reconnect.
type deskScreen struct {
	deskState
	view       *View
	waiting    string
	submitting bool // refreshed screen while waiting for a confirmed command
}
type deskKey struct {
	screen     *deskScreen
	key        byte
	rows, cols int
}

func (s *deskScreen) paint(rows, cols int, now time.Time) []byte {
	if rows < 8 || cols < 24 {
		return deskgrid.Text([]byte("\x1b[2J"), 1, 1, min(cols, 9999), "terminal too small")
	}
	rows, cols = min(rows, deskgrid.MaxRows), min(cols, deskgrid.MaxCols)
	v := s.viewAt(now)
	header := " ataniq-desk   view tier"
	switch v.Header {
	case headerLocked:
		header += "   desk locked; unlock on the seat"
	case headerWaiting:
		header += "   " + s.waiting
	case headerOpen:
		header = fmt.Sprintf(" ataniq-desk   control window open   epoch %d", v.Epoch)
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
	// All lead cells are confined to rows 4..rows-3. Every other row is
	// broker-owned and is painted after the pane.
	var grid *deskgrid.Grid
	label := "No lead selected"
	if r := s.row(); r.Target != "" {
		label = fmt.Sprintf("%d/%d   %s   %s", s.index+1, len(s.rows), r.LeadRole, r.Authority)
		if r.Stale {
			label += "   stale: " + r.StaleReason
		}
	}
	info := s.note
	if s.view != nil {
		if s.view.State() == StateRunning {
			grid = s.view.Grid()
			label += "   live output since attach"
		} else {
			info = s.view.State()
		}
	}
	out := deskgrid.Draw(nil, deskgrid.Rect{Row: 4, Col: 1, Rows: rows - 6, Cols: cols}, grid)
	out = bar(out, 1, cols, header)
	out = deskgrid.Text(out, 2, 1, cols, label)
	cardLine := ""
	if v.Code {
		cardLine = desk.CardLine(s.card.Code, s.card.Expires, now)
		if len(cardLine) > cols {
			cardLine = "Seat card code: " + s.card.Code
		}
	}
	out = bar(out, 3, cols, cardLine)
	if info == "" && v.NoteCountUnknown {
		info = "Brake-stop unavailable: coordinator count unknown."
	}
	if v.NoteDialogWaiting {
		info = "Waiting on a dialog nobody can answer here."
	}
	out = deskgrid.Text(out, rows-2, 1, cols, info)
	line := ""
	if s.promptLive() && v.Ops.has(s.confirm.Op) {
		line = s.confirm.Line()
	}
	help := "q quit"
	if v.Select {
		help = "j/k select   " + help
	}
	if line != "" {
		if s.fits(rows, cols) {
			help = "y confirm   any other key cancels"
		} else {
			help = "Enlarge terminal to confirm"
		}
	} else {
		var hints []string
		for _, b := range bindings {
			if v.Ops.has(b.op) {
				hints = append(hints, string(b.key)+" "+b.label)
			}
		}
		if len(hints) > 0 {
			help += "   " + strings.Join(hints, "   ")
		}
	}
	if s.submitting {
		help = "q quit"
	}
	out = bar(out, rows-1, cols, line)
	return bar(out, rows, cols, help)
}

// viewAt is deskState.viewAt for the screen, which also knows whether the
// worker is waiting.
func (s *deskScreen) viewAt(now time.Time) deskView {
	in := s.deskState.viewInput(now)
	in.Waiting = s.waiting != ""
	return deriveView(in)
}

func (s *deskScreen) fits(rows, cols int) bool {
	return rows >= 8 && cols >= 24 && len(s.confirm.Line()) <= min(cols, deskgrid.MaxCols)
}

var bindings = []struct {
	key       byte
	label, op string
}{
	{'v', "view", viewwire.OpViewOpen}, {'w', "request window", clientapi.OpWindowRequest},
	{'s', "request start", clientapi.OpStartRequest}, {'s', "start", clientapi.OpLeadStart},
	{'x', "stop", clientapi.OpLeadStop}, {'b', "brake-stop", clientapi.OpBrakeStop},
	{'c', "close window", clientapi.OpWindowClose}, {'L', "lock desk", clientapi.OpDeskLock},
}

// session keeps terminal hangup and quit responsive during a slow handshake,
// directory read or start. The worker owns the connections and view lifetimes.
func session(d *deps, conn net.Conn, dial func() (net.Conn, error), views *Views) error {
	restore, err := makeRaw(d.stdin)
	if err != nil {
		return err
	}
	defer restore()
	sigs, stop := d.signals()
	defer stop()
	ctx, cancel := context.WithCancel(context.Background())
	var terminal deskTerminal
	keys := terminal.readKeys(ctx, d.stdin)
	updates := make(chan *deskScreen)
	actions := make(chan deskKey)
	ended := make(chan error, 1)
	finished := make(chan struct{})
	go func() { defer close(finished); ended <- manageDesk(ctx, conn, dial, views, updates, actions) }()
	defer func() { cancel(); <-finished }()
	return terminal.loop(d.stdout, sigs, keys, updates, actions, ended)
}

func (t *deskTerminal) loop(out *os.File, sigs <-chan os.Signal, keys <-chan keyMsg, updates <-chan *deskScreen, actions chan<- deskKey, ended <-chan error) error {
	if _, err := io.WriteString(out, screenOn); err != nil {
		return err
	}
	defer io.WriteString(out, screenOff)
	s := &deskScreen{waiting: "connecting"}
	var painted *deskScreen
	var paintedPrompt bool
	var changed <-chan struct{}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		rows, cols := termSize(out)
		now := time.Now()
		if s.promptLive() && !s.viewAt(now).Ops.has(s.confirm.Op) {
			// The ordinary footer replaces the prompt in this paint. Release
			// its generation so the worker accepts the first advertised key.
			s.generation.cancelled.Store(true)
		}
		displayedPrompt := s.promptLive() && s.fits(rows, cols)
		if _, err := out.Write(s.paint(rows, cols, now)); err != nil {
			return nil
		}
		if painted != s || paintedPrompt != displayedPrompt {
			painted, paintedPrompt = s, displayedPrompt
			t.painted.Add(1)
		}
		select {
		case sig := <-sigs:
			if sig != syscall.SIGWINCH {
				return nil
			}
		case k := <-keys:
			if k.err != nil {
				return nil
			}
			if k.generation != t.painted.Load() {
				continue
			}
			if isQuit(k.data) {
				return nil
			}
			key := byte(0)
			if len(k.data) == 1 {
				key = k.data[0]
			}
			rows, cols = termSize(out)
			if key == 'y' && (!displayedPrompt || !s.fits(rows, cols)) {
				key = 0
			}
			if s.promptLive() && key != 'y' {
				s.generation.cancelled.Store(true)
				key = 0 // this key cancels the prompt; it cannot open another
			}
			if rows >= 8 && cols >= 24 {
				select {
				case actions <- deskKey{s, key, rows, cols}:
				default:
				}
			}
		case s = <-updates:
			changed = nil
			if s.view != nil {
				changed = s.view.Updated()
			}
		case <-changed:
		case <-tick.C:
		case err := <-ended:
			return err
		}
	}
}
