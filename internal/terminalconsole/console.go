// Package terminalconsole presents bounded, read-only cockpit projections.
//
// The console is a fixture: it shows a fictional snapshot and replays a
// recorded session into an embedded session pane. It has no live backend, no
// process and no network, and no key press, paste or mouse event leaves it
// except into the input sink it was given, which discards them by default.
// The one other thing it sends out is text the person selects in the session
// pane with the mouse, copied to the outer terminal's clipboard with OSC 52.
// An import guard test keeps the package away from every client, mutation,
// process and network package.
//
// With Options.Live set the same cockpit shows a live scratch session that a
// holder keeps, whose bytes come from a LiveSource: an interface this package
// defines and another package implements, because this one may not open a
// socket. See live.go.
//
// With Options.Label set the cockpit shows a labelled, read-only view of its
// source in place of the fixture: nothing in it is called a fixture, no
// recording is replayed, and every control stays unavailable with its reason.
// See view.go. A source that can change is asked again on a tick, from a
// command, and a refresh that fails keeps the last view and shows its age.
// See refresh.go.
//
// With Options.Leads set the L key opens the leads view, where the leads of
// a daemon are listed and started, stopped, messaged and attached to. See
// Options.Leads and package leadctl.
//
// With Options.Pairing set (see WithPairing) the P key opens the pair-a-phone
// view, where a QR code and eight words pair a phone from the desk. See package
// pairview.
//
// With a window of at least MinCols by MinRows the console draws the cockpit:
// three panes, a timeline and a key bar. Below that it falls back to
// single-column pages.
package terminalconsole

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"ataniq/internal/terminalconsole/approvals"
	"ataniq/internal/terminalconsole/leadctl"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionreplay"
)

// Source supplies a snapshot, not an authority for commands or state changes.
// The snapshot is taken when the model is made. It is taken again, on a
// tick, only when Options.Refresh says so or the source is a Refresher: see
// refresh.go.
type Source interface{ Snapshot() Projection }

// Projection describes display data and why live control is unavailable.
type Projection struct {
	// OfflineHomes lists homes missing from this read due to an outage.
	// Offline marks an outage of the entire source.
	OfflineHomes       []string
	Offline            bool
	Projects           []Project
	ControlUnavailable string
	// Operator names the operator the cockpit shows in the context block.
	Operator string
	// Gate is the pending gate, shown as data: no approval is possible.
	Gate Gate
	// Contract lists the attachment contract checks and their state.
	Contract []Check
	// Timeline lists events, oldest first.
	Timeline []TimelineEntry
	// Controls lists the controls the cockpit knows of. Each is unavailable,
	// and carries the reason.
	Controls []Control
	// Facts are facts about where the projection comes from, such as a
	// service's version, shown first in the evidence pane. The fixture has
	// none.
	Facts []Check
	// Problem, when it is not empty, says why the source has nothing to
	// show. The cockpit then draws it and NextStep, which says what a
	// person can do about it, where the projects and leads would be.
	Problem, NextStep string
	// DevBand is the daemon's dev launch band, nil when the daemon sent
	// none. A projection with it shows the band on every view; one without
	// it and without a Problem, not Offline, drops it; any other keeps the
	// band the console has. See devband.go.
	DevBand *DevBand
}
type Project struct {
	HomeID, ID string
	Offline    bool
	Name       string
	Leads      []Lead
	Tasks      []string
}
type Lead struct {
	ID, ConversationID string
	Epoch              uint64
	Name               string
	// State is the lead's state in a word or two, shown beside its name in
	// the tree. Empty shows the name alone.
	State        string
	Subagents    []string
	Conversation []string
	Session      Session
}

// Session describes a lead's session and its binding, as data.
type Session struct {
	Provider, Runtime, Authority, Host, ID, Attachment string
	Binding, Execution                                 string
}

// Gate is a pending gate: what would be approved, by whom, and its state.
type Gate struct{ Action, Scope, Target, Approver, State string }

// Check is one item of the attachment contract.
type Check struct{ Name, State string }

// TimelineEntry is one event of the timeline.
type TimelineEntry struct{ Time, Text string }

// Control is a control the cockpit lists but cannot offer. Key is how it
// would be reached. Approval marks the controls that decide a pending gate
// (approve and deny): with an approvals backend (Options.Backend) they are
// live and open the approvals view, where a decision is made on the card (an
// approval with its typed code, a denial without one), and without one they
// stay unavailable with their reason.
type Control struct {
	Name, Key, Reason string
	Approval          bool
}

// Limits on a projection.
const (
	maxProjects = 32
	maxLeads    = 32
	maxList     = 64
	maxContract = 16
	maxControls = 32
)

// Model holds its own sanitized, bounded copy of a source snapshot.
type Model struct {
	directoryOffline bool
	// resume holds the conversation and cockpit scroll positions of each visible target.
	resume                                           map[leadctl.Identity]resumePosition
	projects                                         []Project
	leadSelections                                   []int
	controlUnavailable                               string
	operator                                         string
	gate                                             Gate
	contract                                         []Check
	timeline                                         []TimelineEntry
	controls                                         []Control
	facts                                            []Check
	problem, nextStep                                string
	project, lead, projectCursor, leadCursor, scroll int
	page, theme, notice                              string
	// label is Options.Label, cleaned. Empty is the fixture.
	label         string
	width, height int

	opts Options
	cockpitState

	// lc is the leads view's part of the console.
	lc leadsState
	// pv is the pair-a-phone view's part of the console.
	pv pairState
	// db is the dev launch band's part of the console.
	db devBandState
}

func clean(s string) string {
	var b strings.Builder
	// Bound both inspection and output; do not emit partial UTF-8 sequences.
	for inspected := 0; len(s) > 0 && inspected < 4096; {
		r, n := utf8.DecodeRuneInString(s)
		if inspected+n > 4096 {
			break
		}
		s = s[n:]
		inspected += n
		if r == utf8.RuneError && n == 1 {
			continue
		}
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			continue
		}
		if b.Len()+n > 512 {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
func bounded(ss []string) []string {
	if len(ss) > maxList {
		ss = ss[:maxList]
	}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, clean(s))
	}
	return out
}
func cleanSession(s Session) Session {
	return Session{Provider: clean(s.Provider), Runtime: clean(s.Runtime), Authority: clean(s.Authority), Host: clean(s.Host),
		ID: clean(s.ID), Attachment: clean(s.Attachment), Binding: clean(s.Binding), Execution: clean(s.Execution)}
}

// New returns a console for source with the default options and the given
// theme, dark or light.
func New(source Source, theme string) *Model { return NewWithOptions(source, Options{Theme: theme}) }

// NewWithOptions returns a console for source. Call Close when the program
// has ended.
func NewWithOptions(source Source, o Options) *Model {
	if o.ReturnKey == (ReturnKey{}) {
		o.ReturnKey = DefaultReturnKey
	}
	if o.Recording == "" {
		o.Recording = DefaultRecording
	}
	m := &Model{theme: o.Theme, page: "projects", opts: o}
	m.db.band = copyBand(o.DevBand)
	m.label = clean(o.Label)
	m.initApprovals(o)
	m.after = tea.Tick
	m.focus = consoleFocus
	if o.Live != nil {
		// A live session shows only what the source reports: the snapshot of
		// the fixture projection, if one was given, is not read.
		m.initLive(o.Live)
		return m
	}
	if source == nil {
		m.startSession()
		return m
	}
	m.applyKeeping(source.Snapshot())
	m.initRefresh(source)
	// A labelled view is not the fixture: no recording is replayed in it.
	if !m.labelled() {
		m.startSession()
	}
	return m
}

// apply replaces the model's copy of the source's data with a sanitized,
// bounded copy of in. It does not touch the selection: see applyKeeping.
func (m *Model) apply(in Projection, room int) {
	m.takeBand(in)
	m.directoryOffline = in.Offline
	m.contract, m.timeline, m.controls, m.facts, m.projects, m.leadSelections = nil, nil, nil, nil, nil, nil
	m.controlUnavailable = clean(in.ControlUnavailable)
	if m.controlUnavailable == "" {
		m.controlUnavailable = "No live control capability is available."
	}
	m.operator = clean(in.Operator)
	m.gate = Gate{Action: clean(in.Gate.Action), Scope: clean(in.Gate.Scope), Target: clean(in.Gate.Target),
		Approver: clean(in.Gate.Approver), State: clean(in.Gate.State)}
	for _, c := range in.Contract[:min(len(in.Contract), maxContract)] {
		m.contract = append(m.contract, Check{Name: clean(c.Name), State: clean(c.State)})
	}
	for _, e := range in.Timeline[:min(len(in.Timeline), maxList)] {
		m.timeline = append(m.timeline, TimelineEntry{Time: clean(e.Time), Text: clean(e.Text)})
	}
	for _, c := range in.Controls[:min(len(in.Controls), maxControls)] {
		m.controls = append(m.controls, Control{Name: clean(c.Name), Key: clean(c.Key), Reason: clean(c.Reason), Approval: c.Approval})
	}
	ps := in.Projects
	if len(ps) > room {
		ps = ps[:room]
	}
	for _, p := range ps {
		if in.Offline || slices.Contains(in.OfflineHomes, p.HomeID) {
			continue
		}
		if len(p.ID) > 256 || len(p.HomeID) > 256 || p.HomeID != "" && p.ID == "" {
			continue
		}
		cp := Project{Name: clean(p.Name), HomeID: p.HomeID, ID: p.ID, Offline: p.Offline, Tasks: bounded(p.Tasks)}
		ls := p.Leads
		if len(ls) > maxLeads {
			ls = ls[:maxLeads]
		}
		for _, l := range ls {
			if len(l.ID) > 256 || len(l.ConversationID) > 256 {
				continue
			}
			cp.Leads = append(cp.Leads, Lead{
				ID: l.ID, ConversationID: l.ConversationID, Epoch: l.Epoch,
				Name: clean(l.Name), State: clean(l.State), Subagents: bounded(l.Subagents),
				Conversation: bounded(l.Conversation), Session: cleanSession(l.Session),
			})
		}
		m.projects = append(m.projects, cp)
		m.leadSelections = append(m.leadSelections, 0)
	}
	for _, c := range in.Facts[:min(len(in.Facts), maxContract)] {
		m.facts = append(m.facts, Check{Name: clean(c.Name), State: clean(c.State)})
	}
	m.problem, m.nextStep = clean(in.Problem), clean(in.NextStep)
}

// Init sends tea.Raw(ansi.RequestModeUnicodeCore), which asks the outer
// terminal for mode 2027 (Unicode core) whatever the environment is, because
// Bubble Tea usually skips its own query when SSH_TTY is set. The answer comes
// back as a tea.ModeReportMsg, and Bubble Tea's own handling of it switches its
// width method. Init does not override the environment Bubble Tea reads, since
// that would also turn on synchronized output (2026) over SSH.
func (m *Model) Init() tea.Cmd { return tea.Raw(ansi.RequestModeUnicodeCore) }

// Recordings returns the names of the fixture recordings the console can
// replay, sorted.
func Recordings() []string { return sessionreplay.FixtureNames() }

// DefaultRecording is the fixture recording replayed unless Options says
// otherwise.
const DefaultRecording = "title.jsonl"

// Options configures the console.
type Options struct {
	// Theme is "dark" or "light".
	Theme string
	// ReturnKey is the key that leaves session focus. The zero value is
	// DefaultReturnKey.
	ReturnKey ReturnKey
	// Recording names the fixture recording to replay. Empty means
	// DefaultRecording. A name that is not a fixture leaves the pane empty.
	Recording string
	// Linger keeps the replayed session open this long after the recording's
	// last event before its end applies, so that a person can try the focus
	// and zoom keys on a session that is still running. Zero applies the end
	// at its recorded time.
	Linger time.Duration
	// Input receives what the person types, pastes or clicks while the
	// session has focus. Nil discards it, which is what the fixture console
	// does.
	Input sessionpane.InputSink
	// Live is a live session source. Nil means the fixture replay. With a
	// source the console shows a live scratch session through a holder: the
	// snapshot, Recording, Linger and Input are not used, the session's input
	// goes to the sink the source returns, and nothing of the fixture is
	// shown as if it were live data. See LiveSource.
	Live LiveSource
	// Agent, with Live, shows only the live session, as the agent of this name,
	// in the whole window but one line: see agentwindow.go.
	Agent string
	// Refresh is how often the source is asked again. Zero means
	// DefaultRefresh for a source that is a Refresher and never for any
	// other, so the fixture is asked once; a negative value means never.
	// It is not used with Live. See refresh.go.
	Refresh time.Duration
	// Label says what the cockpit shows, in the header and on the session
	// frame, such as "a service's view, read-only". Empty means the demo
	// fixture. With a label nothing is called a fixture and no recording is
	// replayed: the view has no session terminal.
	Label string
	// Backend is where the approvals come from. The console imports no
	// backend of its own: the command hands it one, the sample backend with
	// --demo. Nil means there is no owner channel in this build: the
	// approvals screen says so and nothing can be decided. With a backend the
	// cockpit reads its listing again every ApprovalsRefresh, shows the oldest
	// waiting card as the pending gate and the decisions in the timeline, and
	// opens the approvals view with g. See approvals.go.
	Backend approvals.Backend
	// ApprovalsRefresh is how often the listing is read again. Zero means
	// DefaultApprovalsRefresh; a negative value means never.
	ApprovalsRefresh time.Duration
	// Now is the clock of the approvals pieces: presence, the arrival strip,
	// the bell and the view's times. Nil means time.Now.
	Now func() time.Time
	// Random is the source of the run's session id and of the confirm code.
	// Nil means the system's random source.
	Random io.Reader
	// Leads is where the leads view reads from and sends its commands to.
	// The console imports no client of its own: the command hands it one.
	// Nil means there is no lead control in this daemon: the L key opens a
	// screen that says so. With a backend L opens the view, in console
	// focus only (a key typed while the session has the focus goes to the
	// session), and every key goes to the view before any key of the
	// console until Esc closes it. See package leadctl.
	Leads leadctl.Backend
	// Pairing is where a phone is paired from the desk: the daemon, handed
	// over by the command (the console imports no client of its own). Nil
	// means pairing is not configured: the P key shows NoPairing and does
	// nothing. With a backend P opens the pair-a-phone view, in console
	// focus only, and every key goes to the view before any key of the
	// console until Esc closes it. See WithPairing and package pairview.
	Pairing PairingBackend
	// PairingOrigin is the approval app's address, such as
	// "https://app.example": the QR holds it and the one-time code. See
	// pairview.ValidOrigin.
	PairingOrigin string
	// BellOff turns the bell off. The bell rings once for a card that arrives
	// while the owner is not present, and is on by default.
	BellOff bool
	// DevBand is the dev launch band known when the console is made: the
	// attach console's, from the leads view's attach request, and the next
	// daemon console's after an attach. Nil means none yet. It is the band
	// until a projection says otherwise (see Projection.DevBand); no option
	// hides one.
	DevBand *DevBand
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.live.begun {
		m.refreshLive()
	}
	if m.agentOn() {
		return m, m.agentUpdate(msg)
	}
	switch v := msg.(type) {
	case tea.WindowSizeMsg:
		// The views are given the window less the dev launch band's row.
		return m, m.setOuterSize(v.Width, v.Height)
	case tea.KeyPressMsg:
		beat := m.activity()
		if m.leadsOpen() {
			// An open leads screen has every key before the cockpit's own.
			return m, tea.Batch(beat, m.leadsKey(v))
		}
		if m.pairOpen() {
			// An open pair-a-phone view has every key before the cockpit's own.
			return m, tea.Batch(beat, m.pairUpdate(v))
		}
		if m.opensLeads(v) {
			return m, tea.Batch(beat, m.openLeads())
		}
		if m.opensPair(v) {
			return m, tea.Batch(beat, m.openPair())
		}
		return m, tea.Batch(beat, m.onKey(v))
	case tea.PasteMsg:
		if m.pairOpen() {
			// A paste is nothing to the pair-a-phone view, and it is not the
			// cockpit's while the view is open.
			return m, nil
		}
		if m.leadsOpen() {
			// A paste is the leads view's: the message editor takes it.
			return m, m.leadsUpdate(msg)
		}
		if m.apprOpen() {
			// A paste is the approvals view's: it refuses one in a field.
			return m, m.forward(msg)
		}
		m.onPaste(v.Content)
	case tea.MouseMsg:
		// An event on the dev launch band is dropped; one below it is moved
		// up by the band's row.
		v, ok := m.bandMouse(v)
		if !ok {
			return m, nil
		}
		beat := m.activity()
		if m.apprOpen() || m.leadsOpen() || m.pairOpen() {
			return m, beat
		}
		return m, tea.Batch(beat, m.onMouse(v))
	case tea.ModeReportMsg:
		m.onModeReport(v)
		return m, tea.Batch(m.forward(msg), m.apprGraphemes())
	case tickMsg:
		return m, m.onTick(v)
	case holdMsg:
		m.onHold(v)
	case tea.FocusMsg, tea.BlurMsg:
		// The outer terminal's focus events are requested when the session asks
		// for them, but the input sink has no method for them yet: they are
		// dropped.
	case resizeMsg:
		m.onResize(v)
	case liveMsg:
		return m, m.onLive()
	case liveGapMsg:
		return m, m.waitLive()
	case refreshTickMsg:
		return m, m.onRefreshTick(v)
	case refreshMsg:
		had := m.db.band != nil
		m.onRefresh(v)
		return m, m.afterBandChange(had)
	case apprTickMsg:
		return m, m.onApprTick(v)
	case apprListMsg:
		return m, m.onApprList(v)
	case apprLimitMsg:
		m.onApprLimit(v)
	default:
		// What is left is an open view's own: the answers to its commands
		// and what its pager asks for.
		if m.pairOpen() {
			return m, m.pairUpdate(msg)
		}
		if m.leadsOpen() {
			return m, m.leadsUpdate(msg)
		}
		return m, m.forward(msg)
	}
	return m, nil
}

// handleFallbackKey handles a key in the single-column pages, shown below the
// cockpit's minimum size.
func (m *Model) handleFallbackKey(v tea.KeyPressMsg) tea.Cmd {
	key := v.String()
	if m.live.on() {
		if key == "q" || key == "ctrl+c" {
			return m.quit()
		}
		if pane := m.rep.pane; pane != nil {
			switch key {
			case "pgup":
				pane.PageRecent(-1, m.liveArea().Dy())
			case "pgdown":
				pane.PageRecent(1, m.liveArea().Dy())
			}
		}
		return nil
	}
	switch key {
	case "q", "ctrl+c":
		return m.quit()
	case "?":
		m.page = "help"
		m.scroll = 0
	case "ctrl+k":
		m.page = "actions"
		m.scroll = 0
	case "g":
		return m.openApprovals(false)
	case "esc", "backspace":
		switch m.page {
		case "conversation", "tasks":
			m.page = "leads"
		case "leads", "help", "actions":
			m.page = "projects"
		}
		m.scroll = 0
	case "up", "k":
		switch m.page {
		case "projects":
			m.moveProject(-1)
		case "leads":
			m.leadCursor = max(0, m.leadCursor-1)
		default:
			m.scroll = max(0, m.scroll-1)
			m.rememberScroll()
		}
	case "down", "j":
		switch m.page {
		case "projects":
			m.moveProject(1)
		case "leads":
			if m.project >= 0 && m.project < len(m.projects) {
				m.leadCursor = min(max(0, len(m.projects[m.project].Leads)-1), m.leadCursor+1)
			}
		default:
			m.scroll = min(max(0, len(m.lines())-1), m.scroll+1)
			m.rememberScroll()
		}
	case "enter":
		if m.page == "projects" && m.projectCursor >= 0 && m.projectCursor < len(m.projects) && !m.projects[m.projectCursor].Offline {
			if m.project >= 0 && m.project < len(m.projects) {
				m.leadSelections[m.project] = m.leadCursor
			}
			m.project = m.projectCursor
			m.leadCursor = m.leadSelections[m.project]
			m.lead = m.leadCursor
			m.page = "leads"
			m.restoreScroll()
			m.scroll = 0
		} else if m.page == "leads" && m.project >= 0 && m.project < len(m.projects) && m.leadCursor >= 0 && m.leadCursor < len(m.projects[m.project].Leads) {
			m.lead = m.leadCursor
			m.page = "conversation"
			m.restoreScroll()
		}
	case "t":
		if m.page == "leads" {
			m.page = "tasks"
			m.scroll = 0
		}
	case "a":
		m.notice = m.unavailable("a")
	}
	return nil
}

// unavailable returns the notice for a control reached by key: its reason, or
// the general one.
func (m *Model) unavailable(key string) string {
	for _, c := range m.controls {
		if c.Key == key {
			return "Unavailable: " + c.Name + ". " + c.Reason
		}
	}
	return "Unavailable: " + m.controlUnavailable
}

// quit stops the session replay and ends the program.
func (m *Model) quit() tea.Cmd {
	m.Close()
	return tea.Quit
}

func (m *Model) lines() []string {
	if m.live.on() {
		return m.liveLines()
	}
	lines := []string{"ATANIQ / DEMO FIXTURE", "Read-only fixture; no live backend", ""}
	// fixture marks the headings of the fixture's pages; a labelled view is
	// not one.
	fixture := " (fixture)"
	if m.labelled() {
		lines = []string{"ATANIQ / " + m.viewLabel(), "Read-only view; every control is unavailable", ""}
		fixture = ""
	}
	// The fixture shows nothing but this with no projects. A labelled view
	// keeps its help and its action list, whose reasons matter most then.
	if overlayPage := m.labelled() && (m.page == "help" || m.page == "actions"); !overlayPage {
		if m.problem != "" {
			return append(lines, m.problemLines(0)...)
		}
		if len(m.projects) == 0 {
			return append(lines, "No projects")
		}
	}
	var p Project
	if m.project >= 0 && m.project < len(m.projects) {
		p = m.projects[m.project]
	}
	switch m.page {
	case "projects":
		lines = append(lines, "Projects")
		for i, p := range m.projects {
			mark := "  "
			if i == m.projectCursor {
				mark = "> "
			}
			lines = append(lines, mark+p.label())
		}
	case "leads":
		lines = append(lines, "Project: "+p.label(), "Persistent leads"+fixture)
		if len(p.Leads) == 0 {
			lines = append(lines, "  No leads")
		}
		for i, l := range p.Leads {
			mark := "  "
			if i == m.leadCursor {
				mark = "> "
			}
			lines = append(lines, mark+leadText(l))
			for _, s := range l.Subagents {
				lines = append(lines, "    subagent: "+s)
			}
		}
	case "tasks":
		lines = append(lines, "Project: "+p.label(), "Tasks"+fixture)
		lines = append(lines, p.Tasks...)
	case "conversation":
		if m.lead >= 0 && m.lead < len(p.Leads) {
			l := p.Leads[m.lead]
			lines = append(lines, "Project: "+p.label()+" / Lead: "+l.Name, "Conversation"+fixture)
			lines = append(lines, l.Conversation...)
		}
	case "help":
		lines = append(lines, "Help", "Up/down or j/k: navigate or scroll", "Enter: open project or conversation", "t: project tasks   Esc: back", "g: approvals   L: lead control"+m.pairHelp(), "a: full attach (unavailable)   Ctrl+K: actions", "q or Ctrl-C: quit", "A window of "+sizeText(MinCols, MinRows)+" or more shows the cockpit.")
	case "actions":
		switch {
		case m.approvalsLive():
			lines = append(lines, "Actions (approve and deny open the approvals view)")
		case m.labelled():
			lines = append(lines, "Actions (all unavailable)")
		default:
			lines = append(lines, "Actions (all unavailable, fixture)")
		}
		for _, c := range m.controls {
			lines = append(lines, c.Name+": "+m.controlReason(c))
		}
		if len(m.controls) == 0 {
			lines = append(lines, m.controlUnavailable)
		}
	}
	return lines
}
func (m *Model) View() tea.View {
	if m.live.begun {
		m.refreshLive()
	}
	// The dev launch band is row 0 of every view, which is drawn one row
	// shorter while it is shown.
	return m.withBand(m.view())
}

// view draws the open view at the height the views are given.
func (m *Model) view() tea.View {
	if m.width <= 0 || m.height <= 0 {
		return m.newView("")
	}
	if m.agentOn() {
		return m.agentView()
	}
	if m.pairOpen() {
		return m.pairView()
	}
	if m.leadsOpen() {
		return m.leadsView()
	}
	if m.apprOpen() {
		return m.approvalsView()
	}
	if m.layout().cockpit {
		return m.cockpitView()
	}
	return m.fallbackView()
}

// newView returns a view on the alternate screen.
func (m *Model) newView(content string) tea.View {
	v := tea.NewView(content)
	v.AltScreen = true
	return v
}

// fallbackView draws the single-column pages.
func (m *Model) fallbackView() tea.View {
	all := m.lines()
	lines := []string{all[0]}
	if m.height > 1 {
		body := all[1:]
		start := 0
		room := m.height - 1
		// Identity and selected row take precedence at height two. Otherwise
		// reserve a line for an unavailable-control notice.
		showNotice := m.notice != "" && (room > 1 || (m.page != "projects" && m.page != "leads"))
		if showNotice {
			room--
		}
		if m.page == "projects" {
			start = max(0, 3+m.projectCursor-(room-1))
		} else if m.page == "leads" {
			selected := 4
			if m.project >= 0 && m.project < len(m.projects) {
				for i := 0; i < m.leadCursor; i++ {
					selected += 1 + len(m.projects[m.project].Leads[i].Subagents)
				}
			}
			start = max(0, selected-(room-1))
		} else {
			start = min(m.scroll, max(0, len(body)-1))
		}
		start = min(start, len(body))
		end := start + min(room, len(body)-start)
		lines = append(lines, body[start:end]...)
		if showNotice {
			lines = append(lines, m.notice)
		}
	}
	for i, s := range lines {
		lines[i] = ansi.Truncate(s, m.width, "")
	}
	content := strings.Join(lines, "\n")
	// Styling is generated locally, after untrusted text has been sanitized.
	if content != "" {
		fg, bg := "97", "40"
		if m.theme == "light" {
			fg, bg = "30", "107"
		}
		content = fmt.Sprintf("\x1b[%s;%sm%s\x1b[0m", fg, bg, content)
	}
	return m.newView(content)
}

// AttachRequest is what the leads view asks of the program once a ticket for a
// lead is done: to end the console and attach to the lead, in the folder and
// with the ticket file the receipt named. The command reads it with Attach
// after the program ends.
type AttachRequest = leadctl.AttachRequest

// NoLeadControl is what the leads screen says when the console was given no
// backend.
const NoLeadControl = "no lead control in this daemon"

// leadsState is the console's part of the leads view.
type leadsState struct {
	// view is the open leads view, nil while it is closed. noControl is
	// whether the screen without a backend is open.
	view      *leadctl.Model
	noControl bool
	// attach is the request the view made, set when the program ended on it.
	attach *AttachRequest
}

// Attach returns the request to attach to a lead that the leads view made
// before it asked the program to end, and false when the program ended for
// another reason.
func (m *Model) Attach() (AttachRequest, bool) {
	if m.lc.attach == nil {
		return AttachRequest{}, false
	}
	return *m.lc.attach, true
}

// leadsOpen reports whether a leads screen has the keys: the view, or the
// screen that says there is no lead control.
func (m *Model) leadsOpen() bool { return m.lc.view != nil || m.lc.noControl }

func (m *Model) leadsColors() leadctl.Colors {
	p := paletteFor(m.theme)
	return leadctl.Colors{Fg: p.fg, Bg: p.bg, Dim: p.dim, Accent: p.accent, Warn: p.warn}
}

// openLeads opens the leads screen. It closes the arrival strip. Without a
// backend it opens the screen that says there is no lead control.
func (m *Model) openLeads() tea.Cmd {
	if m.directoryOffline {
		m.notice = "The directory is offline."
		return nil
	}
	l := &m.lc
	m.ap.strip.Dismiss()
	m.sel = selection{}
	m.overlay = ""
	if m.opts.Leads == nil {
		l.noControl = true
		return nil
	}
	l.view = leadctl.New(leadctl.Options{
		Backend: m.opts.Leads,
		Colors:  m.leadsColors(),
		Random:  m.ap.random,
		After:   m.afterFn,
	})
	w, h := m.apprSize()
	l.view.SetSize(w, h)
	return l.view.Init()
}

// closeLeads leaves the leads screen for the cockpit.
func (m *Model) closeLeads() { m.lc.view, m.lc.noControl = nil, false }

// resizeLeads gives an open leads view the size of the window.
func (m *Model) resizeLeads() {
	if m.lc.view != nil {
		w, h := m.apprSize()
		m.lc.view.SetSize(w, h)
	}
}

// leadsKey handles a key press while a leads screen is open. Every key goes to
// the view and none to the cockpit's own commands, ctrl+c aside: it quits from
// every screen.
func (m *Model) leadsKey(k tea.KeyPressMsg) tea.Cmd {
	if k.String() == "ctrl+c" {
		return m.quit()
	}
	if m.lc.noControl {
		if k.String() == "esc" {
			m.closeLeads()
		}
		return nil
	}
	return m.leadsUpdate(k)
}

// leadsUpdate hands msg to the view and carries out what it asks of the
// console.
func (m *Model) leadsUpdate(msg tea.Msg) tea.Cmd {
	l := &m.lc
	if l.view == nil {
		return nil
	}
	cmd, act := l.view.Update(msg)
	switch act.Kind {
	case leadctl.Close:
		m.closeLeads()
	case leadctl.Quit:
		return tea.Batch(cmd, m.quit())
	case leadctl.Attach:
		req := act.Attach
		l.attach = &req
		m.closeLeads()
		return tea.Batch(cmd, m.quit())
	}
	return cmd
}

// leadsView draws the open leads screen over the whole window.
func (m *Model) leadsView() tea.View {
	l := &m.lc
	w, h := m.apprSize()
	buf := uv.NewBuffer(w, h)
	p := &painter{buf: buf, pal: paletteFor(m.theme), graphemes: m.graphemes}
	p.fill(buf.Bounds())
	switch {
	case l.noControl:
		p.lines(uv.Rect(1, 0, max(0, w-1), h), []line{
			{"LEAD CONTROL", lnHead},
			{"", lnText},
			{NoLeadControl, lnWarn},
			{"No lead can be started, stopped or messaged from here.", lnText},
			{"", lnText},
			{"[esc] back", lnDim},
		})
	case l.view != nil:
		l.view.Draw(buf, buf.Bounds())
	}
	return m.newView(buf.Render())
}
