package terminalconsole

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl"
)

// The dev launch band. While the daemon runs in the dev launch mode, row 0 of
// every view is a band that says so, which no key, option or view closes:
// DEV LAUNCH · waiver WORDS · expires T, in the warning colour, red in the
// waiver's last day and after it. Every view below it is drawn as if the
// window were one row shorter, and the mouse and the cursor are moved by the
// band's row. The text is the desk's rule (deskgrid.DevBandText), so that the
// console and the desk cannot say two things.

// DevBand is the daemon's dev launch band as the console shows it: the
// waiver's words and when it ends. It is the leads view's type, one value for
// the whole console.
type DevBand = leadctl.DevBand

// devBandState is the console's part of the band.
type devBandState struct {
	// band is the band shown, nil while there is none.
	band *DevBand
	// outerHeight is the window's height, as the last tea.WindowSizeMsg said;
	// Model.height is what the views get: that less the band's row.
	outerHeight int
	// sized is set by the first tea.WindowSizeMsg. Before it a change of the
	// band recomputes nothing: the first size does.
	sized bool
}

func copyBand(b *DevBand) *DevBand {
	if b == nil {
		return nil
	}
	c := *b
	return &c
}

// DevBand returns a copy of the band the console shows, nil without one. The
// command hands it to the next console it makes (Options.DevBand), so that
// the band is not lost between two consoles.
func (m *Model) DevBand() *DevBand { return copyBand(m.db.band) }

// takeBand applies the keep rule to a projection the model takes: a band in
// it sets the band; an answer of the daemon without one (no Problem, not
// offline) clears it; anything else (an outage, a refusal, a bad answer)
// keeps the band the model has, so that an outage does not look like a
// release daemon.
func (m *Model) takeBand(in Projection) {
	switch {
	case in.DevBand != nil:
		m.db.band = copyBand(in.DevBand)
	case in.Problem == "" && !in.Offline:
		m.db.band = nil
	}
}

// bandRows is the number of rows the band takes from the views: 1 while it is
// shown.
func (m *Model) bandRows() int {
	if m.db.band != nil {
		return 1
	}
	return 0
}

// setOuterSize takes the window's size and gives the views theirs: the
// window less the band's row.
func (m *Model) setOuterSize(w, h int) tea.Cmd {
	m.width = min(4096, max(0, w))
	m.db.outerHeight = min(4096, max(0, h))
	m.db.sized = true
	return m.resizeInner()
}

// resizeInner recomputes the views' height and resizes every view, as a new
// window size does.
func (m *Model) resizeInner() tea.Cmd {
	m.height = max(0, m.db.outerHeight-m.bandRows())
	m.resizeLeads()
	m.resizePair()
	return tea.Batch(m.onSize(), m.resizeApprovals())
}

// afterBandChange resizes the views when the band appeared or went since had
// was read; before the first window size it does nothing.
func (m *Model) afterBandChange(had bool) tea.Cmd {
	if (m.db.band != nil) == had || !m.db.sized {
		return nil
	}
	return m.resizeInner()
}

// bandMouse moves a mouse event below the band by its row. An event on the
// band's row is dropped (false).
func (m *Model) bandMouse(msg tea.MouseMsg) (tea.MouseMsg, bool) {
	if m.db.band == nil {
		return msg, true
	}
	if msg.Mouse().Y < 1 {
		return nil, false
	}
	switch e := msg.(type) {
	case tea.MouseClickMsg:
		e.Y--
		return e, true
	case tea.MouseReleaseMsg:
		e.Y--
		return e, true
	case tea.MouseWheelMsg:
		e.Y--
		return e, true
	case tea.MouseMotionMsg:
		e.Y--
		return e, true
	}
	return nil, false
}

// withBand puts the band on row 0 of v, which was drawn one row shorter, and
// moves its cursor down by the band's row.
func (m *Model) withBand(v tea.View) tea.View {
	if m.db.band == nil || m.width <= 0 || m.db.outerHeight <= 0 {
		return v
	}
	line := m.bandLine()
	if m.height <= 0 {
		v.Content = line
		v.Cursor = nil
		return v
	}
	v.Content = line + "\n" + v.Content
	if v.Cursor != nil {
		c := *v.Cursor
		c.Y++
		v.Cursor = &c
	}
	return v
}

// bandLine is the band's row: the desk's text, cut to the width with no tail
// mark (so DEV LAUNCH is left last), padded to the width, bold in the band's
// colours. The style is written here, after the text is final; the only text
// of the daemon in it is words that passed the waiver's rule.
func (m *Model) bandLine() string {
	b := m.db.band
	text, urgent := deskgrid.DevBandText(b.Words, b.NotAfter, m.clock())
	text = ansi.Truncate(text, m.width, "")
	if pad := m.width - ansi.StringWidth(text); pad > 0 {
		text += strings.Repeat(" ", pad)
	}
	fg, bg := deskgrid.DevBandColors(urgent)
	n := func(c uint8) string { return strconv.Itoa(int(c)) }
	sgr := "\x1b[0;1;38;2;" + n(fg[0]) + ";" + n(fg[1]) + ";" + n(fg[2]) +
		";48;2;" + n(bg[0]) + ";" + n(bg[1]) + ";" + n(bg[2]) + "m"
	return sgr + text + "\x1b[0m"
}
