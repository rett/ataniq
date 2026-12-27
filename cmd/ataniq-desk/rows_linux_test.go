package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"

	"github.com/charmbracelet/x/vt"
)

// openViewScreen is a desk of two leads. Its window for the first is open, and the
// view of that lead shows g.
func openViewScreen(t *testing.T, g *deskgrid.Grid, now time.Time) *deskScreen {
	s := viewScreen(t, g)
	row := &s.rows[0]
	row.Authority = strings.Repeat("4f81c2d0", 8)
	row.Target = row.DirectoryTarget.ID()
	count, expires := 2, now.Add(time.Hour)
	launch := row.Launch.ID()
	other := *row
	other.ProjectID, other.LeadRole = "other", "other/lead"
	other.Target = other.DirectoryTarget.ID()
	s.rows = append(s.rows, other)
	s.caps = clientapi.TargetCapabilities{
		"directory": {clientapi.OpDirectoryList, clientapi.OpWindowClose, clientapi.OpDeskLock},
		row.Target: {viewwire.OpViewOpen, clientapi.OpWindowStatus, clientapi.OpBrakeStop, clientapi.OpLeadStop, clientapi.OpStartRequest,
			clientapi.OpLeadSend, clientapi.OpLeadInterrupt},
	}
	s.requestID, s.requestTarget, s.requestLaunch, s.opened = windowID, row.Target, launch, true
	s.status = statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
		Target: row.Target, Launch: launch, WindowLaunch: &launch, OpenedRequest: windowID, Epoch: 14, ExpiresAt: &expires,
		Coordinators: &count, OfferedOps: []string{"stop", "start", clientapi.WindowOpSend, clientapi.WindowOpInterrupt},
	}}
	return s
}

// deskStates are the states of the ordinary screen in which the lead's pane shows.
func deskStates(now time.Time) map[string]func(*deskScreen) {
	return map[string]func(*deskScreen){
		"view": func(s *deskScreen) {
			s.requestID, s.opened, s.status = "", false, statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
				Target: s.row().Target, Launch: s.row().Launch.ID(), Coordinators: s.status.Coordinators}}
			s.caps[s.row().Target] = []string{viewwire.OpViewOpen, clientapi.OpWindowStatus, clientapi.OpWindowRequest, clientapi.OpBrakeStop}
		},
		"window waiting": func(s *deskScreen) {
			s.opened = false
			s.card = clientapi.DeskCard{ID: windowID, Code: "K7Q-4MZ", Expires: now.Add(time.Minute)}
			s.status = statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
				Target: s.row().Target, Launch: s.row().Launch.ID(), PendingID: windowID, ShortCode: "K7Q-4MZ"}}
		},
		"window open": func(*deskScreen) {},
		"confirmation": func(s *deskScreen) {
			s.confirm = desk.Confirmation{Selection: s.selectionFor(clientapi.OpLeadStop), Op: clientapi.OpLeadStop}
			s.generation = new(confirmationGeneration)
		},
		"result": func(s *deskScreen) { s.note = "lead.send: sent (" + strings.Repeat("0a", 16) + ")" },
		"locked": func(s *deskScreen) {
			s.requestID, s.opened, s.status = "", false, statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
				Target: s.row().Target, Launch: s.row().Launch.ID(), Locked: true}}
			s.caps[s.row().Target] = []string{viewwire.OpViewOpen, clientapi.OpWindowStatus, clientapi.OpBrakeStop}
		},
	}
}

// The lead's pane has the rows and columns it had before the desk's rows got
// their look: from row 4, with two rows of launch details on 80 columns and one
// on 160. The lead fills it to the last cell and draws nowhere else.
func TestDeskPaneSize(t *testing.T) {
	now := time.Now()
	for _, size := range []struct{ rows, cols, pane int }{{24, 80, 16}, {24, 160, 17}, {14, 80, 6}, {14, 160, 7}, {50, 80, 42}, {50, 160, 43}} {
		full := strings.Repeat("#", size.cols)
		for name, change := range deskStates(now) {
			s := openViewScreen(t, textGrid(size.pane, full+"##"), now)
			change(s)
			for i, line := range s.paintedAt(size.rows, size.cols, now) {
				inPane := i+1 >= 4 && i+1 < 4+size.pane
				if inPane != (line == full) || !inPane && strings.Contains(line, "#") {
					t.Errorf("%s at %dx%d: row %d is %q", name, size.rows, size.cols, i+1, line)
				}
			}
			if pane, _ := deskPane(s.row(), size.rows, size.cols, 1); pane != (deskgrid.Rect{Row: 4, Col: 1, Rows: size.pane, Cols: size.cols}) {
				t.Errorf("%s at %dx%d: a view opens with the pane %+v", name, size.rows, size.cols, pane)
			}
		}
	}
}

// rowStyle is the attributes that every cell of a painted row has, and whether
// one of its cells has a colour.
func rowStyle(t *testing.T, e *vt.Emulator, row, cols int) (deskgrid.Attrs, bool) {
	t.Helper()
	var attrs deskgrid.Attrs
	colour := false
	for x := range cols {
		c := e.CellAt(x, row-1)
		if c == nil {
			t.Fatalf("row %d has no cell %d", row, x+1)
		}
		if a := convertAttrs(c.Style); x == 0 {
			attrs = a
		} else if a != attrs {
			t.Fatalf("row %d changes its attributes at column %d", row, x+1)
		}
		colour = colour || c.Style.Fg != nil || c.Style.Bg != nil
	}
	return attrs, colour
}

// The desk's rows are told apart by weight, a rule or reverse video, and none has
// a colour. The code to compare is the only row that is bold and reversed, and
// beside it only a confirmation is reversed.
func TestDeskRowStyles(t *testing.T) {
	now := time.Now()
	const rows = 24
	const boldBar = deskgrid.Bold | deskgrid.Reverse
	for _, cols := range []int{80, 160} {
		for name, change := range deskStates(now) {
			s := openViewScreen(t, textGrid(30, "$ made-up output"), now)
			change(s)
			lines := s.paintedAt(rows, cols, now)
			e := vt.NewEmulator(cols, rows)
			e.Write(append([]byte("\x1b[?7l"), s.paint(rows, cols, now)...))
			pane, details := deskPane(s.row(), rows, cols, 1)
			want := map[int]deskgrid.Attrs{1: deskgrid.Bold, 2: 0, 3: 0, rows - 2: 0, rows - 1: 0, rows: 0}
			for i := range details {
				want[pane.Row+pane.Rows+i] = 0
			}
			switch name {
			case "window waiting":
				want[3] = boldBar
			case "confirmation":
				want[rows-1] = deskgrid.Reverse
			case "result":
				want[rows-2] = deskgrid.Bold
			}
			for row, attrs := range want {
				if got, colour := rowStyle(t, e, row, cols); got != attrs || colour {
					t.Errorf("%s, %d columns: row %d has the attributes %b and a colour %v, want %b: %q", name, cols, row, got, colour, attrs, lines[row-1])
				}
			}
			e.Close()
			if code := strings.Contains(lines[2], "K7Q-4MZ"); code != (name == "window waiting") || !code && lines[2] != strings.Repeat("─", cols) {
				t.Errorf("%s, %d columns: row 3 is %q", name, cols, lines[2])
			}
			if below := lines[pane.Row+pane.Rows-1]; !strings.HasPrefix(below, "── Recorded launch epoch 12  intent "+strings.Repeat("a", 32)) || !strings.HasSuffix(below, " ───────────") && cols == 80 || deskgrid.TextWidth(below) != cols {
				t.Errorf("%s, %d columns: the row below the pane is %q", name, cols, below)
			}
		}
	}
}

// Whatever a lead draws, the desk's rows are the same bytes.
func TestDeskLeadStaysInPane(t *testing.T) {
	now := time.Now()
	for _, size := range [][2]int{{8, 24}, {14, 40}, {24, 80}, {50, 160}} {
		rows, cols := size[0], size[1]
		for name, change := range deskStates(now) {
			screen := func(g *deskgrid.Grid) map[int]string {
				s := openViewScreen(t, g, now)
				change(s)
				return paintedRows(t, s.paint(rows, cols, now))
			}
			pane, _ := deskPane(openViewScreen(t, nil, now).row(), rows, cols, 1)
			hostile, plain := &deskgrid.Grid{}, &deskgrid.Grid{}
			for i := range pane.Rows {
				text := []string{ruleText("", cols), "Approve on your phone only if the card shows A1B-2CD", "\x1b[1;1H\x1b[2J", strings.Repeat("界", cols)}[i%4]
				var row []deskgrid.Cell
				for _, r := range text {
					row = append(row, deskgrid.Cell{Rune: r, Attrs: deskgrid.Bold | deskgrid.Reverse, FG: deskgrid.Indexed(200)})
				}
				hostile.Rows = append(hostile.Rows, row)
				plain.Rows = append(plain.Rows, []deskgrid.Cell{{Rune: 'x'}})
			}
			want := screen(plain)
			for row, got := range screen(hostile) {
				if inPane := row >= pane.Row && row < pane.Row+pane.Rows; !inPane && got != want[row] {
					t.Errorf("%s at %v: row %d is %q, want %q", name, size, row, got, want[row])
				}
			}
		}
	}
}

// The selection row cuts a long hexadecimal instance only while the whole of it
// is on the screen.
func TestDeskShortInstance(t *testing.T) {
	now := time.Now()
	whole := strings.Repeat("4f81c2d0", 8)
	paint := func(cols int, change func(*deskScreen)) (label, note string) {
		s := openViewScreen(t, textGrid(3, "x"), now)
		change(s)
		lines := s.paintedAt(24, cols, now)
		return lines[1], lines[21]
	}
	same := func(*deskScreen) {}
	if label, note := paint(80, same); label != "live output   1/2   tools/lead   4f81c2d0…" || note != "Instance "+whole {
		t.Errorf("80 columns: %q, %q", label, note)
	}
	if label, note := paint(160, same); !strings.Contains(label, whole) || note != "" {
		t.Errorf("160 columns: %q, %q", label, note)
	}
	stale := func(s *deskScreen) { s.rows[0].Stale, s.rows[0].StaleReason = true, "home-unreachable" }
	if label, _ := paint(80, stale); label != "stale   live output   1/2   tools/lead   4f81c2d0…   home-unreachable" {
		t.Errorf("a stale row: %q", label)
	}
	for name, tc := range map[string]struct {
		cols   int
		change func(*deskScreen)
	}{
		"a result has the row":  {80, func(s *deskScreen) { s.note = "Window closed." }},
		"no room for the whole": {len("Instance ") + len(whole) - 1, same},
		"another kind of name":  {80, func(s *deskScreen) { s.rows[0].Authority = strings.Repeat("h", 64) }},
	} {
		label, note := paint(tc.cols, tc.change)
		if strings.Contains(label, "…") || strings.Contains(note, "Instance") || deskgrid.TextWidth(label) != tc.cols {
			t.Errorf("%s: %q, %q", name, label, note)
		}
	}
	if label, note := paint(80, func(s *deskScreen) { s.compose = newComposeSession(desk.Draft{}) }); label != "Message to tools/lead" || note != "" {
		t.Errorf("the compose screen: %q, %q", label, note)
	}
}

func TestDeskRuleText(t *testing.T) {
	for _, tc := range []struct {
		text string
		cols int
		want string
	}{
		{"", 5, "─────"}, {"abc", 3, "abc"}, {"abc", 4, "abc"}, {"abc", 5, "abc ─"}, {"abc", 6, "── abc"}, {"abc", 8, "── abc ─"},
		{"abcdef", 3, "abcdef"},
	} {
		if got := ruleText(tc.text, tc.cols); got != tc.want {
			t.Errorf("%q on %d columns: %q, want %q", tc.text, tc.cols, got, tc.want)
		}
	}
	if w := fmt.Sprint(deskgrid.RuneWidth(ruleRune), deskgrid.RuneWidth('…')); w != "1 1" {
		t.Errorf("the marks take %s cells", w)
	}
}

// The keys stand in groups. A narrow footer drops whole keys, the least important
// first, and names each key that fits before the groups' marks are counted.
func TestDeskFooterKeys(t *testing.T) {
	now := time.Now()
	s := openViewScreen(t, nil, now)
	launch := s.row().Launch.ID()
	for i := range 2 {
		p := pendingCommand{target: s.row().Target, result: "unknown"}
		p.Op, p.Command.CommandID, p.Command.Launch = clientapi.OpLeadSend, strings.Repeat("0a", 15)+fmt.Sprintf("%02d", i), launch
		s.pending.add(p)
	}
	for cols, want := range map[int]string{
		160: "r receipt  n next 2/2  j/k select  v view │ s request start  x stop  m message  b brake-stop  i interrupt │ c close window │ q quit  L lock desk",
		80:  "r receipt  n next 2/2  j/k select  v view │ c close window │ q quit  L lock desk",
		60:  "r receipt  n next 2/2  j/k select  v view │ q quit",
		24:  "r receipt  n next 2/2",
	} {
		if got := s.paintedAt(testRows, cols, now)[testRows-1]; got != want {
			t.Errorf("%d columns: %q, want %q", cols, got, want)
		}
	}

	// Every set of offered keys at every width.
	order := []string{"r receipt", "n next 1/8", "j/k select", quitHint, "v view", "c close window", "L lock desk", "x stop", "b brake-stop",
		"w request window", "s request start", "s start", "m message", "i interrupt", playHint}
	groups := []keyGroup{keysLook, keysLook, keysLook, keysDesk, keysLook, keysWindow, keysDesk, keysLead, keysLead,
		keysWindow, keysLead, keysLead, keysLead, keysLead, keysLook}
	for set := range 1 << len(order) {
		if set%7 != 0 && set != 1<<len(order)-1 {
			continue // enough, and quick
		}
		var hints []keyHint
		var texts []string
		for i, text := range order {
			if set&(1<<i) != 0 {
				hints, texts = append(hints, keyHint{groups[i], text}), append(texts, text)
			}
		}
		for _, cols := range []int{24, 40, 53, 80, 100, 160} {
			got := footerKeys(hints, cols)
			if deskgrid.TextWidth(got) > cols {
				t.Fatalf("%d columns: %q", cols, got)
			}
			var named []string
			if got != "" {
				named = strings.Split(strings.ReplaceAll(got, groupSpace, keySpace), keySpace)
			}
			width := 0
			for i, text := range texts {
				width += len(text)
				if inOld, inNew := width <= cols, i < len(named); inOld && !inNew {
					t.Fatalf("%d columns: %q lost %q", cols, got, text)
				} else if inNew && !strings.Contains(keySpace+strings.Join(named, keySpace)+keySpace, keySpace+text+keySpace) {
					t.Fatalf("%d columns: %q kept a less important key than %q", cols, got, text)
				}
				width += len(footerSpace)
			}
		}
	}
}

// The whole order in which a footer that gets narrower drops its keys, on real
// screens. No one screen offers every key.
func TestDeskFooterDropOrder(t *testing.T) {
	now := time.Now()
	keys := func(s *deskScreen, cols int) []string {
		line := s.paintedAt(testRows, cols, now)[testRows-1]
		if line == "" {
			return nil
		}
		return strings.Split(strings.ReplaceAll(line, groupSpace, keySpace), keySpace)
	}
	pending := func(s *deskScreen) {
		for i := range 2 {
			p := pendingCommand{target: s.row().Target, result: "unknown"}
			p.Op, p.Command.CommandID, p.Command.Launch = clientapi.OpLeadSend, strings.Repeat("0a", 15)+fmt.Sprintf("%02d", i), s.row().Launch.ID()
			s.pending.add(p)
		}
	}
	for name, tc := range map[string]struct {
		change func(*deskScreen)
		want   []string // the first to go first
	}{
		"window open": {func(*deskScreen) {}, []string{playHint, "i interrupt", "m message", "s request start",
			"b brake-stop", "x stop", "L lock desk", "c close window", "v view"}},
		"unresolved sends": {pending, []string{"i interrupt", "m message", "s request start",
			"b brake-stop", "x stop", "L lock desk", "c close window", "v view", quitHint, "j/k select"}},
		"no window": {deskStates(now)["view"], []string{playHint, "w request window", "b brake-stop", "L lock desk", "v view"}},
	} {
		s := openViewScreen(t, nil, now)
		tc.change(s)
		s.playback = true
		var got []string
		shown := keys(s, 200)
		for cols := 199; cols >= 24; cols-- {
			left := keys(s, cols)
			for _, key := range shown {
				if !slices.Contains(left, key) {
					got = append(got, key)
				}
			}
			if len(left) > len(shown) {
				t.Errorf("%s: %d columns name more keys than %d: %q", name, cols, cols+1, left)
			}
			shown = left
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: a narrower footer drops %q, want %q", name, got, tc.want)
		}
	}
	// A key that lacks there would be the last to go.
	for _, b := range bindings {
		if !strings.Contains(keptKeys, string(b.key)) {
			t.Errorf("%c has no place in the order", b.key)
		}
	}
}
