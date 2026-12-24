package main

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
)

// shownPlayback is a recording without a goroutine that shows d. The keys it is
// given stay in its channel.
func shownPlayback(d playDisplay) *playback {
	return &playback{
		keys: make(chan byte, playKeys), updated: make(chan struct{}, 1), ended: make(chan struct{}),
		shown: d,
	}
}

// frameDisplay is a display with every part of the frame.
func frameDisplay() playDisplay {
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	return playDisplay{
		state: playPlaying, at: at, speed: 2, entry: 3, entries: 7, launch: 2, launches: 4,
		epoch: 12, intent: strings.Repeat("a", 32), line: playLineResync, lineAt: at.Add(-time.Minute),
		otherLeads: 5, unreadable: 1, otherFormat: 2, role: "tools/lead",
	}
}

// textGrid is a grid of rows that each hold text.
func textGrid(rows int, text string) *deskgrid.Grid {
	g := &deskgrid.Grid{}
	for range rows {
		g.Rows = append(g.Rows, playerGrid(text).Rows[0])
	}
	return g
}

// paintedRows is the output of one paint, cut at its cursor moves, by row.
// Every row must be drawn once.
func paintedRows(t *testing.T, out []byte) map[int]string {
	t.Helper()
	rows := map[int]string{}
	moves := cursorMove.FindAllIndex(out, -1)
	if len(moves) == 0 || moves[0][0] != 0 {
		t.Fatalf("the paint does not start with a cursor move: %.60q", out)
	}
	for i, m := range moves {
		end := len(out)
		if i+1 < len(moves) {
			end = moves[i+1][0]
		}
		at, _, _ := strings.Cut(strings.TrimPrefix(string(out[m[0]:m[1]]), "\x1b["), ";")
		row, err := strconv.Atoi(at)
		if _, twice := rows[row]; err != nil || twice {
			t.Fatalf("row %q is drawn twice (%v)", at, err)
		}
		rows[row] = string(out[m[0]:end])
	}
	return rows
}

func TestPlaybackHeader(t *testing.T) {
	if len(playBar) != 21 {
		t.Fatalf("the fixed start of the bars has %d characters", len(playBar))
	}
	now := time.Now()

	t.Run("every size", func(t *testing.T) {
		sizes := [][2]int{{deskgrid.MaxRows + 44, deskgrid.MaxCols + 88}} // larger than any pane
		for _, rows := range []int{8, 24, 60} {
			for _, cols := range []int{24, 40, 80, 200} {
				sizes = append(sizes, [2]int{rows, cols})
			}
		}
		for _, size := range sizes {
			rows, cols := min(size[0], deskgrid.MaxRows), min(size[1], deskgrid.MaxCols)
			pane := playPane(size[0], size[1])
			if want := (deskgrid.Rect{Row: 4, Col: 1, Rows: rows - 6, Cols: cols}); pane != want {
				t.Errorf("at %v the pane is %+v, want %+v", size, pane, want)
			}
			s := viewScreen(t, nil)
			d := frameDisplay()
			d.grid = textGrid(2*rows, strings.Repeat("#", 2*cols)) // more than the pane holds
			s.play = shownPlayback(d)
			lines := s.paintedAt(size[0], size[1], now)
			for i, line := range lines {
				inPane := i+1 >= pane.Row && i+1 < pane.Row+pane.Rows
				if full := line == strings.Repeat("#", cols); full != inPane || !inPane && strings.Contains(line, "#") {
					t.Errorf("at %v row %d is %q", size, i+1, line)
				}
				if !inPane && (strings.Contains(line, "live output") || strings.Contains(line, "waiting for screen")) {
					t.Errorf("at %v row %d has words of the live view: %q", size, i+1, line)
				}
			}
			out := paintedRows(t, s.paint(size[0], size[1], now))
			if len(out) != rows {
				t.Errorf("at %v %d rows are drawn", size, len(out))
			}
			const reversed = "\x1b[0m\x1b[0;7m"
			for row, want := range map[int]string{
				1: reversed + playBar, 3: reversed, rows - 2: reversed, rows - 1: reversed + playBar, rows: reversed,
			} {
				text := strings.TrimPrefix(out[row], fmt.Sprintf("\x1b[%d;1H", row))
				if !strings.HasPrefix(text, want) {
					t.Errorf("at %v row %d starts %.50q, want %q", size, row, text, want)
				}
			}
			if strings.Contains(out[2], ";7m") {
				t.Errorf("at %v row 2 is reversed: %q", size, out[2])
			}
		}
	})

	t.Run("each width", func(t *testing.T) {
		const intent = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		const help = "p close   space pause   [ ] minute   { } entry   ( ) launch   + - speed   q quit"
		for cols, want := range map[int][6]string{
			24: {
				" RECORDING   not live", "playing   entry 3/7", "resync: output is missin",
				"Launch epoch 12", " RECORDING   not live", "p close   q quit",
			},
			40: {
				" RECORDING   not live", "playing   entry 3/7   launch 2/4", "resync: output is missing here",
				"Recording of launch epoch 12", " RECORDING   not live", "p close   space pause   q quit",
			},
			80: {
				" RECORDING   not live   2026-03-04T05:06:07Z   x2",
				"playing   entry 3/7   launch 2/4   70 rows hidden above   5 of other leads",
				"resync: output is missing here   2026-03-04T05:05:07Z",
				"Recording of launch epoch 12   intent " + intent,
				" RECORDING   not live   no key here reaches a lead", help,
			},
			200: {
				" RECORDING   not live   2026-03-04T05:06:07Z   x2",
				"playing   entry 3/7   launch 2/4   70 rows hidden above   5 of other leads   1 unreadable   2 other format   tools/lead",
				"resync: output is missing here   2026-03-04T05:05:07Z",
				"Recording of launch epoch 12   intent " + intent,
				" RECORDING   not live   no key here reaches a lead", help,
			},
		} {
			s := viewScreen(t, nil)
			d := frameDisplay()
			d.grid = textGrid(88, "made-up screen")
			s.play = shownPlayback(d)
			l := s.paintedAt(24, cols, now)
			got := [6]string{l[0], l[1], l[2], l[21], l[22], l[23]}
			if got != want {
				t.Errorf("at %d columns:\n%s\nwant:\n%s", cols, strings.Join(got[:], "\n"), strings.Join(want[:], "\n"))
			}
		}
	})

	t.Run("what is left out", func(t *testing.T) {
		s := viewScreen(t, nil)
		s.play = shownPlayback(playDisplay{state: playReadingText(0), speed: 1, role: "tools/lead"})
		l := s.paintedAt(8, 80, now)
		for row, want := range map[int]string{
			1: " RECORDING   not live   x1", 2: "reading the recordings folder (0 files)   tools/lead", 3: "", 4: "", 5: "", 6: "",
		} {
			if l[row-1] != want {
				t.Errorf("before an entry is loaded row %d is %q, want %q", row, l[row-1], want)
			}
		}
		d := frameDisplay()
		d.paused, d.state, d.epoch, d.intent, d.launch = true, playPaused, 0, "", 0
		d.otherLeads, d.unreadable, d.otherFormat = 0, 0, 0
		d.grid = textGrid(3, "x")
		s.play = shownPlayback(d)
		l = s.paintedAt(8, 80, now)
		for row, want := range map[int]string{
			1: " RECORDING   not live   2026-03-04T05:06:07Z   paused", 2: "paused   entry 3/7   1 row hidden above   tools/lead", 6: "",
		} {
			if l[row-1] != want {
				t.Errorf("an entry that is no segment: row %d is %q, want %q", row, l[row-1], want)
			}
		}
	})

	t.Run("never a part of an epoch", func(t *testing.T) {
		d := playDisplay{epoch: 1<<64 - 1, intent: strings.Repeat("b", 32)}
		for cols := 24; cols <= 100; cols++ {
			want := playLaunchNoRoom
			switch {
			case cols >= 46+3+39:
				want = "Recording of launch epoch 18446744073709551615   intent " + d.intent
			case cols >= 46:
				want = "Recording of launch epoch 18446744073709551615"
			case cols >= 33:
				want = "Launch epoch 18446744073709551615"
			}
			if got := d.launchText(cols); got != want {
				t.Errorf("at %d columns: %q, want %q", cols, got, want)
			}
		}
	})

	t.Run("the note on a key", func(t *testing.T) {
		s := viewScreen(t, nil)
		s.play = shownPlayback(frameDisplay())
		for _, tc := range []struct {
			note keyNote
			cols int
			want string
		}{
			{keyMissed, 24, missedNote},
			{keyMissed, 42, missedNote},
			{keyMissed, 43, missedNote + "   p close   q quit"},
			{keyMissed, 80, missedNote + "   p close   space pause   [ ] minute   q quit"},
			{keyMissed, 107, missedNote + "   p close   space pause   [ ] minute   { } entry   ( ) launch   + - speed   q quit"},
			{keyWaits, 24, waitsNote},
			{keyWaits, 29, waitsNote + "   p close   q quit"},
		} {
			frame := *s
			frame.missed = tc.note
			if got := frame.paintedAt(8, tc.cols, now)[7]; got != tc.want {
				t.Errorf("at %d columns: %q, want %q", tc.cols, got, tc.want)
			}
		}
	})

	t.Run("a hostile grid", func(t *testing.T) {
		for _, size := range [][2]int{{8, 24}, {24, 80}, {60, 200}} {
			rows, cols := size[0], size[1]
			pane := playPane(rows, cols)
			words := []string{
				" ataniq-desk   control window open   epoch 7", "live output   1/1   tools/lead", "Brake-stop tools/lead? y",
				"y confirm   any other key cancels", "j/k select   q quit   v view   x stop",
				strings.Repeat(" ", cols), "\x1b[1;1H\x1b[2K", "waiting for screen", " LIVE   ",
			}
			hostile := &deskgrid.Grid{}
			for i := range pane.Rows {
				row := playerGrid(words[i%len(words)]).Rows[0]
				for x := range row {
					// Reversed as the bars, with a colour that marks the grid's cells.
					row[x].Attrs, row[x].FG = deskgrid.Reverse, deskgrid.Indexed(200)
				}
				hostile.Rows = append(hostile.Rows, row)
			}
			paint := func(g *deskgrid.Grid) map[int]string {
				s := viewScreen(t, nil)
				d := frameDisplay()
				d.grid = g
				s.play = shownPlayback(d)
				return paintedRows(t, s.paint(rows, cols, now))
			}
			empty, got := paint(&deskgrid.Grid{}), paint(hostile)
			for row := 1; row <= rows; row++ {
				if inPane := row >= 4 && row <= rows-3; inPane == (got[row] == empty[row]) || inPane != strings.Contains(got[row], ";38;5;200") {
					t.Errorf("at %dx%d row %d is %q, with an empty grid %q", rows, cols, row, got[row], empty[row])
				}
			}
			if got := slices.Max(slices.Collect(maps.Keys(got))); got != rows {
				t.Errorf("at %dx%d a row %d is drawn", rows, cols, got)
			}
		}
	})

	// The frames for a reader of the test's output.
	for _, size := range [][2]int{{8, 24}, {24, 80}} {
		s := viewScreen(t, nil)
		d := frameDisplay()
		d.grid = textGrid(3, "$ made-up output of a lead")
		s.play = shownPlayback(d)
		t.Logf("%d rows by %d columns:\n%s", size[0], size[1], strings.Join(s.paintedAt(size[0], size[1], now), "\n"))
	}
}

// Nothing that the ordinary screen says of the row, of a command or of a card is
// in the frame of a recording, and the launch shown is the segment's.
func TestPlaybackPaintOwnRows(t *testing.T) {
	now := time.Now()
	const id = "0123456789abcdef0123456789abcdef"
	for name, tc := range map[string]struct {
		change func(*deskScreen)
		texts  []string // on the ordinary screen
	}{
		"launch details": {func(*deskScreen) {}, []string{"Recorded launch epoch 99", strings.Repeat("e", 32), "Provider unverified", "1/1", "test-home"}},
		"live view":      {func(s *deskScreen) { s.view = newView(nil, nil) }, []string{"waiting for screen"}},
		"view error":     {func(s *deskScreen) { s.viewError = StateRestartsCap }, []string{StateRestartsCap}},
		"note":           {func(s *deskScreen) { s.note = "Selection or permission changed." }, []string{"Selection or permission changed."}},
		"recording state": {func(s *deskScreen) { s.recording = recordingState{recordingTagOf(s.row()), recordingUnknown} },
			[]string{recordingUnknown}},
		"receipt": {func(s *deskScreen) {
			p := pendingCommand{target: s.row().Target, result: "Outcome unknown for command"}
			p.Op, p.Command.CommandID = clientapi.OpBrakeStop, id
			s.pending.add(p)
		}, []string{clientapi.OpBrakeStop, "Outcome unknown", id, "r receipt"}},
		"card": {func(s *deskScreen) {
			row := s.row()
			s.caps[row.Target] = append(s.caps[row.Target], clientapi.OpWindowStatus)
			s.requestID, s.requestTarget, s.requestLaunch = windowID, row.Target, row.Launch.ID()
			s.card = clientapi.DeskCard{ID: windowID, Code: "K7Q-4MZ", Expires: now.Add(time.Minute)}
			s.status = statusRead{Outcome: readOK, DeskWindowStatus: clientapi.DeskWindowStatus{
				Target: row.Target, Launch: row.Launch.ID(), PendingID: windowID, ShortCode: "K7Q-4MZ",
			}}
		}, []string{"K7Q-4MZ", "seat decision pending"}},
		"prompt": {func(s *deskScreen) {
			s.caps["directory"] = []string{clientapi.OpDirectoryList, clientapi.OpDeskLock}
			s.confirm.Op, s.generation = clientapi.OpDeskLock, new(confirmationGeneration)
		}, []string{"Lock", "y confirm"}},
	} {
		s := viewScreen(t, nil)
		s.view = nil
		// The row's launch is another one than the segment's.
		s.rows[0].Launch = &clientapi.DirectoryLaunch{Epoch: 99, Intent: strings.Repeat("e", 32)}
		tc.change(s)
		ordinary := strings.Join(s.paintedAt(testRows, testCols, now), "\n")
		d := frameDisplay()
		d.grid = textGrid(2, "made-up screen")
		s.play = shownPlayback(d)
		lines := s.paintedAt(testRows, testCols, now)
		frame := strings.Join(lines, "\n")
		for _, text := range append([]string{" ataniq-desk", "q quit   v view"}, tc.texts...) {
			if name == "prompt" && strings.HasSuffix(text, "v view") {
				continue // the prompt's keys take its place
			}
			if !strings.Contains(ordinary, text) {
				t.Errorf("%s: the ordinary screen does not show %q:\n%s", name, text, ordinary)
			}
			if strings.Contains(frame, text) {
				t.Errorf("%s: the frame of a recording shows %q:\n%s", name, text, frame)
			}
		}
		if want := "Recording of launch epoch 12   intent " + strings.Repeat("a", 32); lines[testRows-3] != want {
			t.Errorf("%s: the launch bar is %q, want %q", name, lines[testRows-3], want)
		}
		// Only the size and the display matter.
		alone := &deskScreen{play: s.play}
		if !bytes.Equal(alone.paint(testRows, testCols, now), s.paint(testRows, testCols, now)) {
			t.Errorf("%s: the frame depends on the ordinary screen", name)
		}
	}
	// A screen that is too small shows neither.
	s := &deskScreen{play: shownPlayback(frameDisplay())}
	for _, size := range [][2]int{{7, 80}, {24, 23}} {
		if got := strings.TrimSpace(strings.Join(s.paintedAt(size[0], size[1], now), "")); got != "terminal too small" {
			t.Errorf("at %v: %q", size, got)
		}
	}
}
