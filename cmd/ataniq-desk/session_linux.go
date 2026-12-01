package main

import (
	"errors"
	"io"
	"net"
	"os"
	"syscall"

	"ataniq/internal/terminalconsole/deskgrid"

	"golang.org/x/sys/unix"
)

// The terminal modes the session sets and gives back: the alternate screen,
// autowrap off (a row can then never wrap onto the next, whatever a width
// table says) and a hidden cursor.
const (
	screenOn  = "\x1b[?1049h\x1b[?7l\x1b[?25l\x1b[2J"
	screenOff = "\x1b[0m\x1b[?25h\x1b[?7h\x1b[?1049l"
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
	data []byte
	err  error
}

// readKeys reads the keyboard until it fails. The reader goroutine ends with
// the process; a read error (the terminal hung up) is the last message.
func readKeys(f *os.File) <-chan keyMsg {
	ch := make(chan keyMsg)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := f.Read(buf)
			if n > 0 {
				ch <- keyMsg{data: append([]byte(nil), buf[:n]...)}
			}
			if err != nil {
				ch <- keyMsg{err: err}
				return
			}
		}
	}()
	return ch
}

// watchConn reports when the daemon's end of conn is gone. Nothing is
// expected from the daemon after its greeting yet (the broker has sent it
// nothing), so a byte is as much a violation as a close: either ends the
// session.
func watchConn(conn net.Conn) <-chan error {
	ch := make(chan error, 1)
	go func() {
		var b [1]byte
		_, err := conn.Read(b[:])
		if err == nil {
			err = errors.New("the daemon sent a frame before the desk asked for one")
		} else if errors.Is(err, io.EOF) {
			err = errors.New("the daemon closed the connection")
		}
		ch <- err
	}()
	return ch
}

// isQuit reports whether one read of the keyboard is a single q, Ctrl-C or
// Ctrl-D. A paste that holds a q is not a key.
func isQuit(b []byte) bool {
	return len(b) == 1 && (b[0] == 'q' || b[0] == 3 || b[0] == 4)
}

// frame paints the screen: the body first, then the header and footer, so that
// the fixed frame is the last thing written and no pane can end up over it.
func frame(rows, cols int) []byte {
	var out []byte
	if rows < 3 || cols < 24 {
		return deskgrid.Text(out, 1, 1, cols, "terminal too small")
	}
	body := &deskgrid.Grid{}
	for _, line := range []string{
		"No lead is shown yet.",
		"The desk's control and view screens are not part of this build.",
	} {
		var row []deskgrid.Cell
		for _, r := range line {
			row = append(row, deskgrid.Cell{Rune: r})
		}
		body.Rows = append(body.Rows, row)
	}
	out = deskgrid.Draw(out, deskgrid.Rect{Row: 2, Col: 1, Rows: rows - 2, Cols: cols}, body)
	out = bar(out, 1, cols, " ataniq-desk   daemon connected")
	return bar(out, rows, cols, " q  quit")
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

// session runs the broker's screen over the checked connection until the
// terminal goes (hangup, a read error), a signal asks for the end, the owner
// quits, or the daemon's end of the connection goes. It returns nil for the
// first four and an error for the last.
func session(d *deps, conn net.Conn) error {
	restore, err := makeRaw(d.stdin)
	if err != nil {
		return err
	}
	defer restore()
	sigs, stop := d.signals()
	defer stop()
	keys := readKeys(d.stdin)
	gone := watchConn(conn)
	if _, err := io.WriteString(d.stdout, screenOn); err != nil {
		return err
	}
	defer io.WriteString(d.stdout, screenOff)
	for {
		rows, cols := termSize(d.stdout)
		if _, err := d.stdout.Write(frame(rows, cols)); err != nil {
			return nil // the terminal is gone
		}
		select {
		case sig := <-sigs:
			if sig == syscall.SIGWINCH {
				continue
			}
			return nil
		case k := <-keys:
			if k.err != nil || isQuit(k.data) {
				return nil
			}
		case err := <-gone:
			return err
		}
	}
}
