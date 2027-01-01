package terminalconsole

import (
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"ataniq/internal/terminalconsole/sessionpane"
)

// The agent window (Options.Agent): one agent's screen over the whole window
// but its last row, for a person who only wants to use the agent. The agent
// has the keys from the start. The return key gives them to the last row,
// where q closes the window and ? opens the help. Nothing else of the cockpit
// is drawn or can be reached, and no text here uses the cockpit's words.
//
// The window closes by itself when the agent has ended or its connection is
// lost for good. AgentResult then says why, for the command to print once the
// terminal is as it was.

// The least size the holder gives an agent's screen. The window needs one row
// more, for the line.
const (
	agentMinCols = 20
	agentMinRows = 5
)

// agentGrace is how long a lost connection may take to come back, and an agent
// that is ending to be gone, before the window closes.
const agentGrace = 3 * time.Second

// AgentOutcome says why an agent window closed.
type AgentOutcome int

// The outcomes. The zero value is a window that the user closed.
const (
	AgentClosed AgentOutcome = iota
	// AgentEnded: the agent is gone.
	AgentEnded
	// AgentLost: the connection broke and did not come back. The agent may
	// still run.
	AgentLost
	// AgentNotShown: there never was a connection.
	AgentNotShown
)

// AgentResult is how an agent window ended. Status is the agent's exit status,
// or 128 and the signal that ended it, when StatusKnown.
type AgentResult struct {
	Outcome     AgentOutcome
	Status      int
	StatusKnown bool
}

// AgentResult returns the outcome once the program has ended.
func (m *Model) AgentResult() AgentResult { return m.agent.result }

// agentKeys says where the keys go.
type agentKeys int

const (
	agentTyping agentKeys = iota // to the agent
	agentMenu                    // to the last row
	agentHelp                    // to the help
)

type agentState struct {
	keys   agentKeys
	over   bool
	result AgentResult
	// seen is true once the agent's screen was there.
	seen bool
	// waiting is true while the grace time number wait runs.
	waiting bool
	wait    int
	// note is what the last row says until the next key: the same in more and
	// in fewer words. A sticky one stays.
	note   []string
	sticky bool
	// clipSaid is true once the line about the clipboard was shown.
	clipSaid bool
	// atOldest is true when there was no earlier page to show.
	atOldest bool
	helpTop  int
}

type agentGraceMsg struct{ wait int }

func (m *Model) agentOn() bool { return m.live.on() && m.opts.Agent != "" }

// agentLayout is the layout of the agent window. inner is empty when the window
// is too small.
func (m *Model) agentLayout() layout {
	w, h := min(m.width, maxCanvasCols), min(m.height, maxCanvasRows)
	l := layout{cockpit: true, canvas: uv.Rect(0, 0, w, h), keys: uv.Rect(0, max(0, h-1), w, min(h, 1))}
	if w >= agentMinCols && h > agentMinRows {
		l.inner = uv.Rect(0, 0, w, h-1)
	}
	return l
}

func (m *Model) agentUpdate(msg tea.Msg) tea.Cmd {
	if m.agent.over {
		return nil
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		return tea.Batch(m.setOuterSize(v.Width, v.Height), m.agentWatch())
	case tea.KeyPressMsg:
		return m.agentKey(v)
	case tea.PasteMsg:
		m.agentPaste(v.Content)
	case tea.MouseMsg:
		if ev := uvMouse(v); ev != nil && m.agent.keys == agentTyping {
			m.liveMouse(ev, m.layout().inner)
		}
	case tea.ModeReportMsg:
		m.onModeReport(v)
	case holdMsg:
		m.onHold(v)
	case resizeMsg:
		m.onResize(v)
	case liveMsg:
		cmd := m.onLive()
		m.agentNews()
		return tea.Batch(cmd, m.agentWatch())
	case liveGapMsg:
		return m.waitLive()
	case agentGraceMsg:
		return m.agentGraceOver(v)
	}
	return nil
}

// agentWatch closes the window when the agent is gone, and gives a connection
// that is down, or an agent that is ending, the grace time.
func (m *Model) agentWatch() tea.Cmd {
	a := &m.agent
	ended := m.sessionEnded()
	switch {
	case a.over:
		return nil
	case m.live.startErr != "":
		return m.agentFinish(AgentNotShown)
	case ended && m.live.st.Conn == LiveDisconnected:
		return m.agentFinish(AgentEnded)
	case !ended && m.live.st.Conn == LiveAttached:
		a.seen, a.waiting = true, false
		return nil
	case !ended && !m.liveDown(), a.waiting:
		return nil
	}
	a.waiting = true
	a.wait++
	n := a.wait
	return m.after(agentGrace, func(time.Time) tea.Msg { return agentGraceMsg{n} })
}

func (m *Model) agentGraceOver(v agentGraceMsg) tea.Cmd {
	a := &m.agent
	if !a.waiting || v.wait != a.wait {
		return nil
	}
	switch {
	case m.sessionEnded():
		return m.agentFinish(AgentEnded)
	case !m.liveDown():
		// It is connecting at this moment. If that fails, the time runs again.
		a.waiting = false
		return nil
	case a.seen:
		return m.agentFinish(AgentLost)
	}
	return m.agentFinish(AgentNotShown)
}

func (m *Model) agentFinish(o AgentOutcome) tea.Cmd {
	m.agent.over = true
	m.agent.result.Outcome = o
	if o == AgentEnded {
		_, m.agent.result.Status, m.agent.result.StatusKnown = m.paneEnded()
	}
	return m.quit()
}

// agentTakesKeys reports whether what the user types can go to the agent. With
// a window that is too small to show the agent it does not.
func (m *Model) agentTakesKeys() bool {
	return m.rep.pane != nil && m.liveWriter() && !m.sessionEnded() && !m.layout().inner.Empty()
}

func (m *Model) agentKey(k tea.KeyPressMsg) tea.Cmd {
	a := &m.agent
	if a.keys == agentTyping {
		m.dropAgentNote()
		if m.opts.ReturnKey.matches(k) {
			a.keys = agentMenu
		} else if m.agentTakesKeys() {
			m.rep.pane.Key(uv.KeyPressEvent(k))
		}
		return nil
	}
	a.atOldest = false
	step := map[rune]int{tea.KeyUp: -1, tea.KeyPgUp: -1, tea.KeyDown: 1, tea.KeyPgDown: 1}[k.Code]
	switch {
	case k.String() == "q" || isCapital(k, 'Q'):
		return m.agentFinish(AgentClosed)
	case a.keys == agentMenu && k.String() == "?":
		m.agentBack()
		a.keys, a.helpTop = agentHelp, 0
	case a.keys == agentMenu && (k.Code == tea.KeyPgUp || k.Code == tea.KeyPgDown):
		if m.rep.pane != nil {
			paged := m.rep.pane.PageRecent(step, m.layout().inner.Dy())
			a.atOldest = step < 0 && !paged
		}
	case a.keys == agentHelp && step != 0:
		box, _, ls := m.agentHelpBox(m.layout().inner)
		a.helpTop = min(max(0, a.helpTop+step), max(0, len(ls)-(box.Dy()-2)))
	default:
		m.agentBack()
	}
	return nil
}

// agentBack gives the keys back to the agent and shows its screen as it is now.
func (m *Model) agentBack() {
	m.agent.keys = agentTyping
	if m.rep.pane != nil {
		m.rep.pane.PageRecent(0, 0)
	}
}

func (m *Model) agentPaste(text string) {
	if !m.agentTakesKeys() {
		return
	}
	m.agentBack()
	m.dropAgentNote()
	if len(text) > maxPaste {
		m.agentPasteTooLong()
		return
	}
	m.rep.pane.Paste(stripPasteEnd(text))
}

func (m *Model) agentPasteTooLong() {
	m.setAgentNote("not pasted: it is too long. Put it in a file in the agent's folder", "not pasted: it is too long")
}

func (m *Model) setAgentNote(texts ...string) {
	if !m.agent.sticky {
		m.agent.note = texts
	}
}

func (m *Model) dropAgentNote() { m.setAgentNote() }

// The codes of the attach client's notices that the user can do something
// about. The rest speaks of what this window does not have, or is followed by
// a loss of the connection, which the window shows.
const (
	noticeInputBroken   = "input-broken"
	noticeInputDropped  = "input-dropped"
	noticeInputFenced   = "input-fenced"
	noticePasteTooLarge = "paste-too-large"
)

// agentNews puts what came with a wake-up on the last row, in plain words.
func (m *Model) agentNews() {
	a, name := &m.agent, m.opts.Agent
	for _, n := range m.live.notices {
		switch n.code {
		case NoticeHeldKey:
			m.setAgentNote("that key is not passed on: it could freeze or end "+name, "that key is not passed on")
		case noticePasteTooLarge:
			m.agentPasteTooLong()
		case noticeInputDropped, noticeInputFenced:
			m.setAgentNote("some of what you typed did not reach "+name+": look before you go on", "some of what you typed was lost")
		case noticeInputBroken:
			m.setAgentNote(name+" takes no more typing: stop it with: ataniq stop "+name, name+" takes no more typing")
			a.sticky = true
		}
	}
	m.live.notices, m.live.noticeLive, m.notice = nil, false, ""

	if !a.clipSaid && m.rep.pane != nil && m.rep.pane.ClipboardBlocked() > 0 {
		a.clipSaid = true
		text := "copying by key is blocked, select with the mouse"
		if m.liveModes().Mouse != uv.MouseModeNone {
			m.setAgentNote(text+" and hold Shift", text)
		} else {
			m.setAgentNote(text)
		}
	}
}

// agentLine returns the last row, longest text first, and its colour. page is
// the page of earlier output that is shown, 0 for none.
func (m *Model) agentLine(page, pages int) (texts []string, back lineKind) {
	a, name, ret := &m.agent, m.opts.Agent, m.opts.ReturnKey.String()
	hint := ret + " then q: close, ?: help"
	withHint := func(texts ...string) []string {
		return append([]string{texts[0] + " · " + hint}, texts...)
	}
	switch {
	case a.keys == agentHelp:
		return []string{"Esc: back to " + name + " · q: close this window (" + name + " goes on running)",
			"Esc: back · q: close this window", "Esc: back · q: close"}, lnHead
	case page > 0:
		at := strconv.Itoa(page) + " of " + strconv.Itoa(pages)
		return []string{"Earlier output, page " + at + " · PgUp, PgDn: move · Esc: back to " + name + " · q: close this window",
			"Earlier output, " + at + " · PgUp, PgDn: move · Esc: back · q: close", at + " · Esc: back"}, lnHead
	case a.keys == agentMenu && a.atOldest:
		return []string{"There is no earlier output to show · Esc: back to " + name + " · q: close this window",
			"No earlier output · Esc: back · q: close", "No earlier output"}, lnHead
	case a.keys == agentMenu:
		return []string{"q: close this window (" + name + " goes on running) · ?: help · PgUp: earlier output · Esc: back to " + name,
			"q: close window (it goes on) · ?: help · PgUp: earlier output · Esc: back",
			"q: close · ?: help · Esc: back", "q: close · Esc: back"}, lnHead
	case m.sessionEnded():
		return []string{name + " is ending"}, lnWarn
	case m.liveDown() && !a.seen:
		return withHint(name+" does not answer yet, trying again", name+" does not answer"), lnWarn
	case m.liveDown():
		return withHint("The connection to "+name+" is lost, trying to get it back", "Connection lost, trying again"), lnWarn
	case m.layout().inner.Empty():
		return withHint("This window is too small", "Too small"), lnWarn
	case m.live.st.Conn == LiveResyncing:
		return withHint("The screen of "+name+" is being drawn again", "Drawing again"), lnWarn
	case m.live.st.Conn != LiveAttached:
		return withHint("Connecting to "+name, "Connecting"), lnDim
	case len(a.note) > 0:
		return withHint(a.note...), lnWarn
	case m.live.st.Role != LiveWriter:
		return []string{
			name + " is running, and you can only watch here · " + ret + " then q: close this window · " + ret + " then ?: help",
			name + " is running, you can only watch here · " + ret + " then q: close, ?: help",
			name + " runs, watch only · " + hint, "Watch only · " + ret + ", q: close", ret + ", q: close",
		}, lnDim
	}
	return []string{
		name + " is running · " + ret + " then q: close this window (" + name + " goes on running) · " + ret + " then ?: help",
		name + " is running · " + ret + " then q: close this window (it goes on), ?: help",
		name + " is running · " + ret + " then q: close (it goes on), ?: help",
		name + " runs · " + ret + " then q: close, it goes on; ?: help",
		name + " runs · " + ret + ", q: close", ret + ", q: close",
	}, lnDim
}

// agentHelpBox returns where the help is drawn in area, its title and its text.
func (m *Model) agentHelpBox(area uv.Rectangle) (box uv.Rectangle, title string, ls []line) {
	name, ret := m.opts.Agent, m.opts.ReturnKey.String()
	w := min(area.Dx(), 78)
	add := func(k lineKind, s string) {
		for _, s := range wrapLines(s, w-4) {
			ls = append(ls, line{s, k})
		}
	}
	add(lnHead, "Close this window")
	add(lnText, ret+" then q. It goes on running. Show it again with: ataniq open "+name)
	if m.opts.ReturnKey == DefaultReturnKey {
		add(lnText, `No \ on your keyboard? Ctrl+4 does the same in many terminals.`)
	}
	if m.live.st.Role == LiveViewer {
		add(lnHead, "Type")
		add(lnText, "You can only watch here, because another window was open first. To type, close both and use: ataniq open "+name)
	}
	add(lnHead, "Stop "+name)
	add(lnText, "In another terminal, or after closing this window: ataniq stop "+name)
	add(lnHead, "See earlier output")
	add(lnText, ret+" then PgUp. It goes back "+strconv.Itoa(sessionpane.RecentRowLimit)+" lines at most, and not to before this window was opened.")
	add(lnHead, "Copy text")
	add(lnText, "Mark it with the mouse and copy it the way your terminal does. If the mouse marks nothing, hold Shift while you drag.")
	add(lnText, "Copying by a key of "+name+" is blocked, so that it cannot change your clipboard.")

	h := min(area.Dy(), len(ls)+2)
	x, y := area.Min.X+(area.Dx()-w)/2, area.Min.Y+(area.Dy()-h)/2
	return uv.Rect(x, y, w, h), "Help", ls
}

func (m *Model) agentView() tea.View {
	a, l := &m.agent, m.layout()
	buf := uv.NewBuffer(l.canvas.Dx(), l.canvas.Dy())
	p := &painter{buf: buf, pal: paletteFor(m.theme), graphemes: m.graphemes}
	p.fill(l.canvas)

	live := m.agentTakesKeys() && a.keys == agentTyping
	page, pages := 0, 0
	switch {
	case l.inner.Empty():
		need := "This window is too small: " + m.opts.Agent + " needs " +
			strconv.Itoa(agentMinCols) + " columns and " + strconv.Itoa(agentMinRows+1) + " rows."
		var ls []line
		for _, s := range wrapLines(need, l.canvas.Dx()) {
			ls = append(ls, line{s, lnText})
		}
		p.lines(uv.Rect(0, 0, l.canvas.Dx(), l.keys.Min.Y), ls)
	case m.rep.pane != nil:
		page, pages = m.rep.pane.DrawViewport(buf, l.inner)
		p.settle(l.inner, m.sessionEnded() || m.liveDown())
	}
	if a.keys == agentHelp && !l.inner.Empty() {
		box, title, ls := m.agentHelpBox(l.inner)
		p.box(box, title, "", true)
		p.lines(uv.Rect(box.Min.X+2, box.Min.Y+1, box.Dx()-4, box.Dy()-2), ls[min(a.helpTop, len(ls)):])
	}
	m.drawAgentLine(p, l.keys, page, pages)

	v := m.newView(buf.Render())
	if live {
		// The mouse stays the terminal's own unless the agent asks for it: the
		// user selects and copies with the terminal here.
		switch modes := m.liveModes(); {
		case modes.Mouse >= uv.MouseModeMotion:
			v.MouseMode = tea.MouseModeAllMotion
		case modes.Mouse != uv.MouseModeNone:
			v.MouseMode = tea.MouseModeCellMotion
		}
		v.DisableBracketedPasteMode = !m.liveModes().BracketedPaste
		if pos, ok := m.rep.pane.Cursor(); ok && pos.In(l.inner) {
			v.Cursor = tea.NewCursor(pos.X, pos.Y)
		}
	}
	return v
}

// drawAgentLine draws the longest text that fits, in the window's colours the
// other way round, so that nobody takes the row for the agent's.
func (m *Model) drawAgentLine(p *painter, r uv.Rectangle, page, pages int) {
	texts, kind := m.agentLine(page, pages)
	text := texts[len(texts)-1]
	for _, s := range texts {
		if ansi.StringWidth(s) <= r.Dx() {
			text = s
			break
		}
	}
	st := uv.Style{Fg: p.pal.bg, Bg: p.style(kind).Fg}
	for x := r.Min.X; x < r.Max.X; x++ {
		p.buf.SetCell(x, r.Min.Y, &uv.Cell{Content: " ", Width: 1, Style: st})
	}
	p.text(r.Min.X, r.Min.Y, r.Dx(), text, st)
}
