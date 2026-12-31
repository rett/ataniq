package terminalconsole

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	returnPress = tea.KeyPressMsg{Code: '\\', Mod: tea.ModCtrl}
	pgUpPress   = tea.KeyPressMsg{Code: tea.KeyPgUp}
	pgDownPress = tea.KeyPressMsg{Code: tea.KeyPgDown}
)

func newAgentRig(t *testing.T, w, h int, f *fakeLive) *liveRig {
	t.Helper()
	return newLiveRig(t, w, h, f, Options{Agent: "notes"})
}

// lastRow is the window's own line, and checks that no text of the window is
// in the cockpit's words.
func (r *liveRig) lastRow() string {
	r.t.Helper()
	rows := r.rows()
	last := rows[len(rows)-1]
	noCockpitWords(r.t, last)
	return strings.TrimRight(last, " ")
}

var cockpitWords = regexp.MustCompile(`(?i)\b(scratch|holder|epoch|daemon|lead|writer|viewer|session|cockpit|console|ticket)\b`)

func noCockpitWords(t *testing.T, s string) {
	t.Helper()
	if w := cockpitWords.FindString(s); w != "" {
		t.Errorf("the text says %q:\n%s", w, s)
	}
}

func (r *liveRig) line(want ...string) {
	r.t.Helper()
	got := r.lastRow()
	for _, w := range want {
		if !strings.Contains(got, w) {
			r.t.Fatalf("the line %q lacks %q", got, w)
		}
	}
}

// ends says that the window has closed with this outcome.
func (r *liveRig) ends(want AgentResult) {
	r.t.Helper()
	if !r.m.agent.over || r.f.closes != 1 || r.m.AgentResult() != want {
		r.t.Fatalf("over %v, connection closed %d times, %+v, want %+v", r.m.agent.over, r.f.closes, r.m.AgentResult(), want)
	}
}

// grace runs the time that a loss may take.
func (r *liveRig) grace() tea.Cmd {
	r.t.Helper()
	for i, s := range r.sched {
		if msg, ok := s.fn(s.at).(agentGraceMsg); ok {
			if s.d != agentGrace {
				r.t.Fatalf("the time is %v", s.d)
			}
			r.sched = slices.Delete(r.sched, i, i+1)
			_, cmd := r.m.Update(msg)
			return cmd
		}
	}
	r.t.Fatal("no time was set for the loss")
	return nil
}

func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	switch msg := cmd().(type) {
	case tea.QuitMsg:
		return true
	case tea.BatchMsg:
		return slices.ContainsFunc(msg, quits)
	}
	return false
}

func TestAgentWindowGivesTheAgentAllButOneRow(t *testing.T) {
	for _, size := range [][2]int{{80, 24}, {110, 34}} {
		w, h := size[0], size[1]
		f := newFake(LiveWriter)
		r := newAgentRig(t, w, h, f)
		if f.start.Cols != w || f.start.Rows != h-1 {
			t.Fatalf("%v: the agent is told %dx%d", size, f.start.Cols, f.start.Rows)
		}
		address := "https://example.org/" + strings.Repeat("a", w-20)
		f.emit(address + "\x1b[" + strings.Repeat("9", 3) + ";1Hbottom")
		r.pump()
		rows := r.rows()
		if len(rows) != h || rows[0] != address || !strings.HasPrefix(rows[h-2], "bottom") {
			t.Fatalf("%v: %d rows\n%s", size, len(rows), strings.Join(rows, "\n"))
		}
		r.line("notes is running", `Ctrl+\ then q: close`, "goes on", "?: help")
		if c := r.m.View().Cursor; c == nil || c.X != 6 || c.Y != h-2 {
			t.Fatalf("%v: the cursor is at %+v", size, c)
		}
	}
}

func TestAgentWindowFollowsTheWindow(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 110, 34, f)
	r.size(80, 24)
	r.m.Update(r.sched[len(r.sched)-1].fn(r.t0))
	if got := f.sizes(); len(got) != 1 || got[0] != [2]int{80, 23} {
		t.Fatalf("asked for %v", got)
	}
}

func TestAgentWindowKeysGoToTheAgentAtOnce(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	r.typ("qL?g")
	for _, k := range []tea.KeyPressMsg{ctrlC, tabKey, enterKey, zoomPress, pgUpPress, {Code: 'k', Mod: tea.ModCtrl}} {
		r.key(k)
	}
	r.m.Update(tea.PasteMsg{Content: "code"})
	want := []string{"q", "L", "?", "g", "ctrl+c", "tab", "enter", "f12", "pgup", "ctrl+k"}
	if !slices.Equal(f.sink.keys, want) || !slices.Equal(f.sink.pastes, []string{"code"}) {
		t.Fatalf("the agent got %q and %q, want %q", f.sink.keys, f.sink.pastes, want)
	}
	if r.m.leadsOpen() || r.m.pairOpen() || r.m.overlay != "" || r.m.zoom || r.m.agent.over {
		t.Fatal("a key reached the cockpit")
	}
}

func TestAgentWindowCloses(t *testing.T) {
	for _, q := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: 'q', Text: "Q", Mod: tea.ModCapsLock}} {
		f := newFake(LiveWriter)
		r := newAgentRig(t, 80, 24, f)
		r.key(returnPress)
		r.line("q: close window", "?: help", "PgUp: earlier output", "Esc: back")
		if !quits(r.key(q)) {
			t.Fatal("q did not close the window")
		}
		r.ends(AgentResult{Outcome: AgentClosed})
		if len(f.sink.keys) != 0 {
			t.Fatalf("the agent got %q", f.sink.keys)
		}
	}
}

func TestAgentWindowOtherKeysGoBackToTheAgent(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	for _, k := range []tea.KeyPressMsg{escKey, returnPress, {Code: 'x', Text: "x"}} {
		r.key(returnPress)
		r.key(k)
		r.line("notes is running")
	}
	r.key(returnPress)
	r.m.Update(tea.PasteMsg{Content: "code"})
	r.typ("a")
	if !slices.Equal(f.sink.keys, []string{"a"}) || !slices.Equal(f.sink.pastes, []string{"code"}) {
		t.Fatalf("the agent got %q and %q", f.sink.keys, f.sink.pastes)
	}
}

func TestAgentWindowHelp(t *testing.T) {
	for _, role := range []LiveRole{LiveWriter, LiveViewer} {
		f := newFake(role)
		r := newAgentRig(t, 80, 24, f)
		r.key(returnPress)
		r.typ("?")
		v := strings.Join(strings.Fields(strings.ReplaceAll(r.view(), "┃", " ")), " ")
		for _, want := range []string{
			`Ctrl+\ then q. It goes on running.`, "ataniq open notes", "ataniq stop notes", "PgUp", "64 lines at most",
			"hold Shift while you drag", "cannot change your clipboard", "Esc: back",
		} {
			if !strings.Contains(v, want) {
				t.Errorf("%s: the help lacks %q:\n%s", role, want, r.view())
			}
		}
		if got := strings.Contains(v, "only watch here"); got != (role == LiveViewer) {
			t.Errorf("%s: speaks of watching: %v", role, got)
		}
		noCockpitWords(t, v)
		r.key(escKey)
		r.line("notes is running")
		r.key(returnPress)
		r.typ("?")
		if !quits(r.key(tea.KeyPressMsg{Code: 'q', Text: "q"})) {
			t.Error("q did not close the window from the help")
		}
	}
}

func TestAgentWindowHelpScrollsInASmallWindow(t *testing.T) {
	r := newAgentRig(t, 40, 12, newFake(LiveWriter))
	r.key(returnPress)
	r.typ("?")
	if strings.Contains(r.view(), "clipboard.") {
		t.Fatal("the whole help fits: the test shows nothing")
	}
	for range 60 {
		r.key(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	if v := r.view(); !strings.Contains(v, "clipboard.") {
		t.Fatalf("the end of the help cannot be reached:\n%s", v)
	}
	r.key(tea.KeyPressMsg{Code: tea.KeyUp})
	if strings.Contains(r.view(), "clipboard.") {
		t.Fatal("the first key up did nothing")
	}
}

func TestAgentWindowEarlierOutput(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	r.key(returnPress)
	r.key(pgUpPress)
	r.line("o earlier output", "Esc: back")
	r.key(escKey)

	f.emit("first\r\n" + strings.Repeat("x\r\n", 30))
	r.pump()
	r.key(returnPress)
	r.key(pgUpPress)
	if v := r.view(); !strings.Contains(v, "first") || r.m.View().Cursor != nil {
		t.Fatalf("no earlier output:\n%s", v)
	}
	r.line("Earlier output, 1 of 1", "PgUp, PgDn: move")
	r.key(pgDownPress)
	r.line("q: close window")
	r.key(pgUpPress)
	r.key(escKey)
	if strings.Contains(r.view(), "first") {
		t.Fatal("the window did not go back to the agent's screen")
	}
	if len(f.sink.keys) != 0 {
		t.Fatalf("the agent got %q", f.sink.keys)
	}
}

func TestAgentWindowClosesWhenTheAgentEnds(t *testing.T) {
	gone := LiveEnd{Stream: FactYes, TUIExited: FactYes, TreeGone: FactYes}
	known := func(n int) LiveEnd {
		e := gone
		e.ExitStatus, e.ExitStatusKnown = n, true
		return e
	}
	for name, tc := range map[string]struct {
		end  LiveEnd
		want AgentResult
	}{
		"left":    {known(0), AgentResult{AgentEnded, 0, true}},
		"stopped": {known(143), AgentResult{AgentEnded, 143, true}},
		"crash":   {known(3), AgentResult{AgentEnded, 3, true}},
		"unknown": {gone, AgentResult{Outcome: AgentEnded}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake(LiveWriter)
			r := newAgentRig(t, 80, 24, f)
			f.set(func(s *LiveStatus) { s.End, s.Conn, s.Reason = tc.end, LiveDisconnected, "session ended" })
			_, cmd := r.m.Update(r.next())
			if !quits(cmd) {
				t.Fatal("the window did not close")
			}
			r.ends(tc.want)
		})
	}
}

// The agent's program has ended, but the last word of it does not come.
func TestAgentWindowDoesNotWaitForeverForTheEnd(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	f.set(func(s *LiveStatus) { s.End = LiveEnd{TUIExited: FactYes, ExitStatus: 1, ExitStatusKnown: true} })
	r.pump()
	r.line("notes is ending")
	r.typ("a")
	if len(f.sink.keys) != 0 || r.m.agent.over {
		t.Fatal("the window is as before")
	}
	if !quits(r.grace()) {
		t.Fatal("the window did not close")
	}
	r.ends(AgentResult{AgentEnded, 1, true})
}

func TestAgentWindowAfterALoss(t *testing.T) {
	down := func(s *LiveStatus) {
		s.Conn, s.Reason = LiveWaitingTicket, "waiting for a ticket (the holder closed the connection)"
	}
	t.Run("short", func(t *testing.T) {
		f := newFake(LiveWriter)
		r := newAgentRig(t, 80, 24, f)
		f.set(func(s *LiveStatus) { s.Conn = LiveResyncing })
		r.pump()
		r.line("The screen of notes is being drawn again")
		f.set(down)
		r.pump()
		r.line("The connection to notes is lost, trying to get it back")
		f.set(func(s *LiveStatus) { s.Conn = LiveAttached })
		r.pump()
		r.line("notes is running")
		r.grace()
		if r.m.agent.over {
			t.Fatal("a loss that was over closed the window")
		}
		// A second loss has a time of its own.
		f.set(down)
		r.pump()
		if !quits(r.grace()) {
			t.Fatal("the window did not close")
		}
		r.ends(AgentResult{Outcome: AgentLost})
	})
	t.Run("connecting when the time is over", func(t *testing.T) {
		f := newFake(LiveWriter)
		r := newAgentRig(t, 80, 24, f)
		f.set(down)
		r.pump()
		f.set(func(s *LiveStatus) { s.Conn = LiveConnecting })
		r.pump()
		r.grace()
		if r.m.agent.over {
			t.Fatal("closed while it was connecting")
		}
		f.set(down)
		r.pump()
		r.grace()
		r.ends(AgentResult{Outcome: AgentLost})
	})
	t.Run("closed by the user", func(t *testing.T) {
		f := newFake(LiveWriter)
		r := newAgentRig(t, 80, 24, f)
		f.set(down)
		r.pump()
		r.key(returnPress)
		r.typ("q")
		r.ends(AgentResult{Outcome: AgentClosed})
	})
}

func TestAgentWindowThatNeverShowsTheAgent(t *testing.T) {
	f := newFake("")
	f.st.Conn = LiveConnecting
	r := newAgentRig(t, 80, 24, f)
	r.line("Connecting to notes")
	f.set(func(s *LiveStatus) { s.Conn, s.Reason = LiveDisconnected, "cannot connect" })
	r.pump()
	r.line("notes does not answer yet")
	r.grace()
	r.ends(AgentResult{Outcome: AgentNotShown})

	f = newFake("")
	f.startErr = errors.New("no")
	r = newLiveRig(t, 0, 0, f, Options{Agent: "notes"})
	if !quits(r.size(80, 24)) {
		t.Fatal("the window stays open")
	}
	if got := r.m.AgentResult().Outcome; got != AgentNotShown {
		t.Fatalf("the outcome is %v", got)
	}
}

func TestAgentWindowThatOnlyWatches(t *testing.T) {
	f := newFake(LiveViewer)
	f.deaf = true
	f.st.Modes.Mouse = 3
	r := newAgentRig(t, 110, 34, f)
	r.line("notes is running", "you can only watch here", "q: close", "?: help")
	r.typ("a")
	r.m.Update(tea.PasteMsg{Content: "code"})
	r.m.Update(tea.MouseClickMsg{X: 1, Y: 1, Button: tea.MouseLeft})
	r.size(120, 40)
	for _, s := range r.sched {
		r.m.Update(s.fn(s.at))
	}
	if len(f.sink.keys)+len(f.sink.pastes)+len(f.sink.mouse)+len(f.sizes()) != 0 {
		t.Fatalf("it sent %v %v %v %v", f.sink.keys, f.sink.pastes, f.sink.mouse, f.sizes())
	}
	if v := r.m.View(); v.Cursor != nil || v.MouseMode != tea.MouseModeNone {
		t.Fatalf("cursor %v, mouse %v", v.Cursor, v.MouseMode)
	}
	r.key(returnPress)
	r.typ("q")
	r.ends(AgentResult{Outcome: AgentClosed})
}

// The mouse is the terminal's own, so that it can select. Only an agent that
// asks for the mouse gets it.
func TestAgentWindowMouse(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	if v := r.m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatalf("the mouse mode is %v", v.MouseMode)
	}
	f.set(func(s *LiveStatus) { s.Modes.Mouse = 3 })
	r.pump()
	if v := r.m.View(); v.MouseMode == tea.MouseModeNone {
		t.Fatal("the agent does not get the mouse")
	}
	r.m.Update(tea.MouseClickMsg{X: 7, Y: 0, Button: tea.MouseLeft})
	r.m.Update(tea.MouseClickMsg{X: 7, Y: 23, Button: tea.MouseLeft})
	if len(f.sink.mouse) != 1 || f.sink.mouse[0].Mouse().X != 7 {
		t.Fatalf("the agent got %v", f.sink.mouse)
	}
	r.key(returnPress)
	if v := r.m.View(); v.MouseMode != tea.MouseModeNone {
		t.Fatal("the mouse goes to the agent while the keys do not")
	}
}

func TestAgentWindowSaysOnceThatCopyingIsBlocked(t *testing.T) {
	const blocked = "copying by key is blocked, select with the mouse"
	const request = "\x1b]52;c;aGk=\a"
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	r.typ("c")
	f.emit(request)
	r.pump()
	r.line(blocked)
	if strings.Contains(r.m.View().Content, "\x1b]52") {
		t.Fatal("the request went on")
	}
	r.typ("a")
	r.line("notes is running")
	f.emit(request)
	r.pump()
	r.line("notes is running")

	f = newFake(LiveWriter)
	f.st.Modes.Mouse = 3
	r = newAgentRig(t, 80, 24, f)
	f.emit(request)
	r.pump()
	r.line(blocked + " and hold Shift")
}

func TestAgentWindowNotices(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	for code, want := range map[string]string{
		NoticeHeldKey: "that key is not passed on", noticePasteTooLarge: "not pasted: it is too long",
		noticeInputDropped: "some of what you typed", NoticeWriterChanged: "notes is running", "made-up": "notes is running",
	} {
		f.notify(LiveNotice{Code: code, Text: "the holder says"})
		r.pump()
		r.line(want)
		r.typ("a")
		r.line("notes is running")
	}
	r.m.Update(tea.PasteMsg{Content: strings.Repeat("a", maxPaste+1)})
	r.line("not pasted: it is too long")
	f.notify(LiveNotice{Code: noticeInputBroken}, LiveNotice{Code: NoticeHeldKey})
	r.pump()
	r.typ("a")
	r.line("notes takes no more typing: stop it with: ataniq stop notes")
}

func TestAgentWindowThatIsTooSmall(t *testing.T) {
	f := newFake(LiveWriter)
	r := newAgentRig(t, 80, 24, f)
	for _, size := range [][2]int{{19, 24}, {80, 5}, {19, 5}} {
		r.size(size[0], size[1])
		v := strings.Join(strings.Fields(r.view()), " ")
		if !strings.Contains(v, "This window is too small: notes needs 20 columns and 6 rows.") {
			t.Errorf("%v:\n%s", size, r.view())
		}
		noCockpitWords(t, v)
	}
	for _, s := range r.sched {
		r.m.Update(s.fn(s.at))
	}
	r.typ("a")
	if len(f.sink.keys) != 0 || len(f.sizes()) != 0 {
		t.Fatalf("keys %v, sizes %v", f.sink.keys, f.sizes())
	}
	for _, size := range [][2]int{{1, 1}, {3, 2}, {20, 6}} {
		r.size(size[0], size[1])
		for _, row := range r.rows() {
			if ansi.StringWidth(row) > size[0] {
				t.Errorf("%v: the row %q is too wide", size, row)
			}
		}
	}
	r.line(`Ctrl+\, q: close`)
	r.key(returnPress)
	r.typ("q")
	r.ends(AgentResult{Outcome: AgentClosed})
}

// At 80 columns the longest name still leaves room for the state and both keys.
func TestAgentWindowLineWithALongName(t *testing.T) {
	name := strings.Repeat("n", 31)
	for role, state := range map[LiveRole]string{LiveWriter: " runs", LiveViewer: " runs, watch only"} {
		r := newLiveRig(t, 80, 24, newFake(role), Options{Agent: name})
		r.line(name+state, `Ctrl+\ then q: close`, "?: help")
		if strings.Contains(r.lastRow(), "…") {
			t.Errorf("the line is cut: %q", r.lastRow())
		}
	}
}

func TestAgentWindowIdleRunsNoTimer(t *testing.T) {
	r := newAgentRig(t, 80, 24, newFake(LiveWriter))
	r.f.emit("hi")
	r.pump()
	if len(r.sched) != 0 || !r.blocked() {
		t.Fatalf("timers %v", r.sched)
	}
}
