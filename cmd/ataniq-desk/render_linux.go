package main

import (
	"errors"
	"fmt"
	"image/color"
	"io"
	"os"
	"strconv"
	"unicode/utf8"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/sandboxfilter"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"golang.org/x/sys/unix"
)

// Exit codes of a renderer. The broker tells a missing confinement from any
// other failure by them; nothing a renderer writes is shown as text.
const (
	renderOK         = 0
	renderFailed     = 1
	renderNoConfine  = 3
	renderBadDescrip = 4
)

// minLandlockABI is the Landlock ABI the build requires. The renderer asks
// for every file right the kernel knows and grants none, and ABI 1 already
// handles open, read, write, execute and every create, remove and link right;
// the AI host's kernel is checked by the account kit.
const minLandlockABI = 1

// The frames and the decoders agree on the most bytes of a snapshot and of a
// history, and a screen the decoder accepts fits a grid. A constant below zero
// does not compile.
const (
	_ = uint(deskgrid.SnapshotLimit - snapshotcodec.MaxSnapshotBytes)
	_ = uint(snapshotcodec.MaxSnapshotBytes - deskgrid.SnapshotLimit)
	_ = uint(deskgrid.HistoryLimit - wire.MaxHistoryPayload)
	_ = uint(wire.MaxHistoryPayload - deskgrid.HistoryLimit)
	_ = uint(deskgrid.MaxRows - snapshotcodec.MaxRows)
	_ = uint(deskgrid.MaxCols - snapshotcodec.MaxCols)
)

// Why a frame was refused, as the log says it. The texts are fixed: the
// decoder's own error may describe what a lead put on its screen, so it is
// dropped where it is found.
var (
	errSnapshotFrames = errors.New("snapshot frames refused")
	errSnapshotDecode = errors.New("snapshot not decoded")
	errSnapshotState  = errors.New("snapshot state refused")
	errHistoryFrames  = errors.New("history frames refused")
	errHistoryDecode  = errors.New("history not decoded")
	errResize         = errors.New("resize refused")
	errKind           = errors.New("frame kind refused")
)

// renderDeps are the renderer's steps that touch the process, so that a test
// can show it does not read a byte when one of them refuses.
type renderDeps struct {
	// checkFDs refuses a start whose descriptors are not exactly the three it
	// was given: lead bytes in, grid out, log out.
	checkFDs func() error
	// confine makes the process unable to open anything or start anything.
	confine func() error
}

// renderMain is the renderer of a process: the broker's own binary, re-executed
// with the argument render and its three pipes.
func renderMain() int {
	return runRenderer(os.Stdin, os.Stdout, os.Stderr, renderDeps{checkFDs: checkDescriptors, confine: confine})
}

// checkDescriptors refuses a process that holds any descriptor but 0, 1 and 2,
// or whose three are not pipes. A broker opens everything close-on-exec and
// starts a renderer with exactly three; a renderer that finds more refuses
// rather than run with a socket or a file it was not meant to have. The
// folder listing's own descriptor is not counted.
func checkDescriptors() error {
	// The raw calls keep the listing from starting the runtime's poller, which
	// would hold descriptors of its own.
	own, err := unix.Open("/proc/self/fd", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	var names []string
	buf := make([]byte, 4096)
	for {
		n, err := unix.ReadDirent(own, buf)
		if err != nil {
			unix.Close(own)
			return err
		}
		if n <= 0 {
			break
		}
		_, _, names = unix.ParseDirent(buf[:n], -1, names)
	}
	unix.Close(own)
	for _, name := range names {
		if name == "." || name == ".." {
			continue
		}
		n, err := strconv.Atoi(name)
		if err != nil {
			return fmt.Errorf("descriptor %q", name)
		}
		if n > 2 && n != own {
			return fmt.Errorf("descriptor %d is open", n)
		}
	}
	for fd := 0; fd <= 2; fd++ {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return fmt.Errorf("descriptor %d: %v", fd, err)
		}
		if st.Mode&unix.S_IFMT != unix.S_IFIFO {
			return fmt.Errorf("descriptor %d is not a pipe", fd)
		}
	}
	return nil
}

// confine is the renderer's confinement, in this order: the process becomes
// non-dumpable, Landlock takes away the file system, and the seccomp allow
// list takes everything else. It is the only code that does this; a renderer
// that cannot do all of it does not run: there is no fallback to seccomp alone.
// The seccomp program is built for this process's own ID and refuses prctl, so
// the dumpable flag is set first.
func confine() error {
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("dumpable: %w", err)
	}
	if _, err := sandboxfilter.RestrictFiles(minLandlockABI); err != nil {
		return fmt.Errorf("landlock: %w", err)
	}
	program, err := sandboxfilter.RendererProgram(os.Getpid())
	if err != nil {
		return err
	}
	return sandboxfilter.Install(program)
}

// runRenderer reads frames from in, keeps one terminal picture, and writes a
// grid to out after each operation: a bytes, resize, reset or scroll frame, or
// all the frames of one snapshot or one history. Its confinement is installed
// before it reads the first byte; if it cannot be, nothing is read and the exit
// code says so. A frame it refuses ends it, with no grid for that frame.
// The log gets short fixed messages only: it is bounded by the broker and never
// shown as text. It returns the exit code.
func runRenderer(in io.Reader, out, logw io.Writer, d renderDeps) int {
	logf := func(format string, args ...any) { fmt.Fprintf(logw, "render: "+format+"\n", args...) }
	if err := d.checkFDs(); err != nil {
		logf("descriptors: %v", err)
		return renderBadDescrip
	}
	// The picture exists, with the goroutine that drains its replies, before
	// the confinement: both only allocate and schedule.
	p := newPicture(24, 80)
	defer func() { p.close() }()
	if err := d.confine(); err != nil {
		logf("confinement missing: %v", err)
		return renderNoConfine
	}
	for {
		f, err := deskgrid.ReadFrame(in)
		if errors.Is(err, io.EOF) {
			return renderOK
		}
		if err != nil {
			logf("frame: %v", err)
			return renderFailed
		}
		if err := p.apply(in, f); err != nil {
			logf("%v", err)
			return renderFailed
		}
		if err := deskgrid.EncodeGrid(out, p.grid()); err != nil {
			logf("grid: %v", err)
			return renderFailed
		}
	}
}

// picture is the renderer's one terminal and the rows that scrolled off it.
type picture struct {
	// rows and cols are the terminal's size: the last resize's or, after a
	// snapshot, the snapshot's.
	rows, cols int
	// paneRows and paneCols are the last resize's, which a reset goes back to.
	paneRows, paneCols int
	emu                *vt.Emulator
	// kept holds the rows that scrolled off the main screen, and which part of
	// them and of the screen is shown.
	kept keptRows
}

func newPicture(rows, cols int) *picture {
	p := &picture{rows: rows, cols: cols, paneRows: rows, paneCols: cols}
	p.start()
	return p
}

// start makes the emulator and drains what it answers to a query in the lead's
// output: the answers go nowhere.
func (p *picture) start() {
	e := vt.NewEmulator(p.cols, p.rows)
	e.SetScrollbackSize(scrollWindow)
	// The emulator cuts a repeated character (CSI n b) at two lines and two
	// characters while it has a scrollback, and the screen would not be what it
	// is without one. So it has none during a longer repeat, and the rows that
	// such a repeat scrolls off are not kept.
	e.RegisterCsiHandler('b', func(params ansi.Params) bool {
		if n, _, _ := params.Param(0, 1); n > 2*e.Width()+2 {
			p.harvest()
			e.SetScrollbackSize(0)
		}
		return false // the emulator's own handler does the repeat
	})
	p.emu = e
	go io.Copy(io.Discard, e)
}

func (p *picture) close() { p.emu.Close() }

// apply does what one frame asks for, reading the rest of a snapshot or a
// history from in. Its error is one of the fixed ones above.
func (p *picture) apply(in io.Reader, f deskgrid.Frame) error {
	switch f.Kind {
	case deskgrid.KindSnapshot:
		data, err := deskgrid.ReadSnapshot(in, f)
		if err != nil {
			return errSnapshotFrames
		}
		st, _, err := snapshotcodec.Decode(data)
		if err != nil {
			return errSnapshotDecode
		}
		return p.restore(st)
	case deskgrid.KindHistory:
		data, err := deskgrid.ReadHistory(in, f)
		if err != nil {
			return errHistoryFrames
		}
		return p.history(data)
	case deskgrid.KindBytes:
		p.write(f.Payload)
	case deskgrid.KindResize:
		rows, cols, err := deskgrid.ParseResize(f.Payload)
		if err != nil {
			return errResize
		}
		p.resize(rows, cols)
	case deskgrid.KindReset:
		p.reset()
	case deskgrid.KindScroll:
		dir, pane, err := deskgrid.ParseScroll(f.Payload)
		if err != nil {
			return errKind
		}
		p.kept.scroll(dir, pane, p.rows)
	default:
		return errKind
	}
	return nil
}

// scrollWindow is the size of the emulator's scrollback, which rows only pass
// through on their way to the kept ones: one more than are kept.
const scrollWindow = deskgrid.MaxKept + 1

// write gives the emulator output in slices and takes the rows that scrolled off
// out of it after each. A line feed scrolls one row, so the window holds all the
// rows of a slice; if sequences that scroll many rows at once overflow it, the
// newest MaxKept are still there. Rows that scroll in the same slice before a
// CSI 3 J are not kept: it empties the window before they are taken out.
//
// A slice also ends after a digit and a b, which may be the end of a repeat that
// closed the window (see start), so that the output after it finds the window
// open again. After another form of such a repeat (CSI 500 ; b, or a control byte
// before the b) the window opens at the next slice, at most MaxKept bytes later,
// and the rows that scroll off until then are not kept.
//
// The end of a slice draws the character before it. When it falls between a
// character and its combining mark, a later repeat repeats that character, and
// not the one that it would repeat after one uncut write. The live rows can
// differ there.
func (p *picture) write(b []byte) {
	for len(b) > 0 {
		n := min(len(b), deskgrid.MaxKept)
		for i, c := range b[:n] {
			if c == 'b' && (i == 0 || b[i-1] >= '0' && b[i-1] <= '9') {
				n = i + 1
				break
			}
		}
		p.emu.Write(b[:n])
		p.harvest()
		b = b[n:]
	}
}

// harvest moves the rows that scrolled off the main screen from the emulator to
// the kept rows, and leaves the window empty and open. The full-screen page has
// no scrollback, so it gives none.
func (p *picture) harvest() {
	lines := p.emu.Scrollback().Lines()
	for _, line := range lines[max(0, len(lines)-deskgrid.MaxKept):] {
		p.kept.add(rowCells(len(line), line.At), p.rows)
	}
	// A size of zero releases the rows, which clearing would not.
	p.emu.SetScrollbackSize(0)
	p.emu.SetScrollbackSize(scrollWindow)
}

// history replaces the kept rows with the newest of an encoded history. An
// interval of rows that were never recorded is one row that says so. The emulator
// gets nothing of it. Every row is decoded before one is taken, so a history that
// is refused changes nothing.
func (p *picture) history(data []byte) error {
	h, err := wire.DecodeHistory(data)
	if err != nil {
		return errHistoryDecode
	}
	first := max(0, len(h.Entries)-deskgrid.MaxKept)
	rows := make([][]deskgrid.Cell, 0, len(h.Entries)-first)
	for i, e := range h.Entries {
		var row []deskgrid.Cell
		if e.Row == nil {
			row = plainRow(fmt.Sprintf("[%d rows not kept]", e.Omitted))
		} else {
			line, err := snapshotcodec.DecodeRecentRow(e.Row)
			if err != nil {
				return errHistoryDecode
			}
			row = rowCells(len(line), line.At)
		}
		if i >= first {
			rows = append(rows, trimRow(row))
		}
	}
	p.kept.replace(rows, p.rows)
	return nil
}

// restore replaces the terminal with st, at the size st has: the output that
// follows was written for that size, and the broker clips the grid to its
// pane. The kept rows were those of the terminal before it, so they go. A
// refused state leaves the picture as it was.
func (p *picture) restore(st vt.State) error {
	if p.emu.SetState(st) != nil {
		return errSnapshotState
	}
	p.rows, p.cols = st.Height, st.Width
	p.kept = keptRows{}
	return nil
}

// resize changes the terminal's size. The emulator's own resize drops the
// scroll margins and the tab stops, so one to the same size is not passed on.
func (p *picture) resize(rows, cols int) {
	p.paneRows, p.paneCols = rows, cols
	if p.rows == rows && p.cols == cols {
		return
	}
	p.rows, p.cols = rows, cols
	p.emu.Resize(cols, rows)
	p.harvest()
	p.kept.settle(rows)
}

func (p *picture) reset() {
	p.rows, p.cols = p.paneRows, p.paneCols
	p.emu.Close()
	p.kept = keptRows{}
	p.start()
}

// grid is the part of the lead's rows that is shown: its screen or, after a
// scroll, an older part.
func (p *picture) grid() *deskgrid.Grid {
	rows := make([][]deskgrid.Cell, 0, p.rows)
	for y := range p.rows {
		rows = append(rows, rowCells(p.cols, func(x int) *uv.Cell { return p.emu.CellAt(x, y) }))
	}
	g := p.kept.grid(rows)
	g.FullScreen = p.emu.IsAltScreen()
	return g
}

// rowCells reads a row of n terminal cells as one the broker will accept: one
// printable rune a cell, the first rune of a cell's cluster (a rune that may not
// be shown is the replacement character), the cell a wide rune covers left out,
// colours from the closed set and the attributes the format has. Nothing is sent
// that the lead could use to move the cursor, set a title, a link or a clipboard.
func rowCells(n int, at func(x int) *uv.Cell) []deskgrid.Cell {
	row := make([]deskgrid.Cell, 0, n)
	skip := false
	for x := range n {
		c := at(x)
		if skip {
			skip = false
			if c == nil || c.Content == "" {
				continue
			}
		}
		cell := deskgrid.Cell{Rune: ' '}
		if c != nil {
			if r, _ := utf8.DecodeRuneInString(c.Content); c.Content != "" {
				cell.Rune = deskgrid.FilterRune(r)
			}
			cell.FG, cell.BG = convertColor(c.Style.Fg), convertColor(c.Style.Bg)
			cell.Attrs = convertAttrs(c.Style)
			skip = c.Width == 2
		}
		row = append(row, cell)
	}
	return row
}

func convertColor(c color.Color) deskgrid.Color {
	switch c := c.(type) {
	case nil:
		return deskgrid.Default
	case ansi.BasicColor:
		return deskgrid.Indexed(uint8(c))
	case ansi.IndexedColor:
		return deskgrid.Indexed(uint8(c))
	case color.RGBA:
		return deskgrid.RGB(c.R, c.G, c.B)
	}
	r, g, b, _ := c.RGBA()
	return deskgrid.RGB(uint8(r>>8), uint8(g>>8), uint8(b>>8))
}

func convertAttrs(s uv.Style) deskgrid.Attrs {
	var a deskgrid.Attrs
	for _, m := range [...]struct {
		from uint8
		to   deskgrid.Attrs
	}{
		{uv.AttrBold, deskgrid.Bold}, {uv.AttrFaint, deskgrid.Faint}, {uv.AttrItalic, deskgrid.Italic},
		{uv.AttrBlink, deskgrid.Blink}, {uv.AttrReverse, deskgrid.Reverse}, {uv.AttrStrikethrough, deskgrid.Strike},
	} {
		if s.Attrs&m.from != 0 {
			a |= m.to
		}
	}
	if s.Underline != 0 {
		a |= deskgrid.Underline
	}
	return a
}
