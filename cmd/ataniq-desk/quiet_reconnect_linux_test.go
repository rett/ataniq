package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/viewwire"
)

// A lead that says nothing still has its screen when the view is opened again,
// and the first output after that lands where the holder's cursor was.
func TestDeskQuietReattach(t *testing.T) {
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	h := holderFrames{t, f}
	const rows = 40
	rect, _ := deskPane(f.row, rows, testCols, 1)
	holder := sessionpane.New(rect.Cols, rect.Rows, sessionpane.Options{})
	defer holder.Close()
	state := func() []byte { return frameData(t)(holder.AppendSnapshot(nil)) }

	const before, delta = "\x1b[2J\x1b[3;5HREVIEW READY\x1b[5;7HChoice: ", "YES"
	empty := state()
	holder.Write([]byte(before))
	saved, wantBefore := state(), holder.TextSnapshot().Text
	holder.Write([]byte(delta))
	after, wantAfter := state(), holder.TextSnapshot().Text
	if !strings.Contains(wantBefore, "REVIEW READY") || !strings.Contains(wantAfter, "Choice: YES") {
		t.Fatalf("the holder's own screens:\n%s\n%s", wantBefore, wantAfter)
	}

	const pos = uint64(len(before))
	opens := []struct {
		name   string
		frames []wire.Frame
		want   string
	}{
		{"output after an empty screen", []wire.Frame{h.hello(), h.snapshot(0, empty), h.output(0, before)}, wantBefore},
		{"quiet", []wire.Frame{h.hello(), h.snapshot(pos, saved)}, wantBefore},
		{"output after a quiet screen", []wire.Frame{h.hello(), h.snapshot(pos, saved), h.output(pos, delta)}, wantAfter},
		{"quiet after the output", []wire.Frame{h.hello(), h.snapshot(pos+uint64(len(delta)), after)}, wantAfter},
	}
	var ops []string
	for _, o := range opens {
		f.viewStreams = append(f.viewStreams, o.frames)
		ops = append(ops, viewwire.OpViewOpen)
	}
	w := f.worker()
	for _, o := range opens {
		w.pressAt('v', rows, testCols)
		v := w.screen.view
		if v == nil {
			t.Fatalf("%s: %q", o.name, w.screen.viewError)
		}
		waitFor(t, o.name, func() bool { return gridText(v.Grid()) == o.want })
		if g := v.Grid(); len(g.Rows) != rect.Rows || v.State() != StateRunning {
			t.Fatalf("%s: %d rows, state %q", o.name, len(g.Rows), v.State())
		}
		w.pressAt('v', rows, testCols)
		f.peerEOF()
		w.viewEnded(v, StateClosed)
	}
	f.checkOperations(0, ops...)
}

// The label is read at a time the test gives, so nothing here waits for it.
func TestQuietViewLabel(t *testing.T) {
	const loud, silent = "live output   1/1   ", "live output   no update for 30s or more   1/1   "
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	clock := newTestClock()
	f.tuneViews = func(vs *Views) { vs.now = clock.now }
	h := holderFrames{t, f}
	f.viewStreams = [][]wire.Frame{{h.hello(), h.snapshot(5, snapshotOf(t, 80, 24, "QUIET SCREEN"))}}
	w := f.worker()
	v := w.view()
	waitGrid(t, v, "QUIET SCREEN")
	label := func(want string) {
		t.Helper()
		page := w.screen.paintedAt(testRows, testCols, clock.now())
		if !strings.HasPrefix(page[1], want) || strings.TrimSpace(page[3]) != "QUIET SCREEN" {
			t.Fatalf("want %q:\n%s", want, strings.Join(page, "\n"))
		}
	}
	for _, next := range []wire.Frame{h.check(5), h.modes(), h.output(5, "")} {
		label(loud)
		clock.advance(quietAfter - 1)
		label(loud)
		clock.advance(1)
		label(silent)
		clock.advance(time.Hour)
		label(silent)
		f.send(next)
		waitFor(t, "the frame", func() bool { return !v.quiet(clock.now()) })
		label(loud)
	}

	// A view without a picture is waiting, however long it is quiet.
	f.send(h.notice(wire.ReasonResync))
	waitFor(t, "the resync", func() bool { return v.Grid() == nil })
	clock.advance(time.Hour)
	if page := w.screen.paintedAt(testRows, testCols, clock.now()); !strings.HasPrefix(page[1], "waiting for screen   1/1   ") {
		t.Fatalf("a quiet view without a picture: %q", page[1])
	}
	if v.State() != StateRunning {
		t.Fatalf("the quiet view ended: %q", v.State())
	}
	w.press('v')
	w.viewEnded(v, StateClosed)
	f.checkOperations(0, viewwire.OpViewOpen)
}

// The label stands before the count of hidden rows, and both before the role.
func TestQuietLabelAndHiddenRows(t *testing.T) {
	const tall = 40
	s := viewScreen(t, &deskgrid.Grid{Rows: slices.Repeat([][]deskgrid.Cell{{{Rune: 'x'}}}, tall)})
	pane, _ := deskPane(s.row(), testRows, testCols, 1)
	now := time.Now()
	s.view.hear(now.Add(-quietAfter))
	want := fmt.Sprintf("live output   no update for 30s or more   %d rows hidden above   1/1   %s", tall-pane.Rows, s.row().LeadRole)
	if page := s.paintedAt(testRows, testCols, now); !strings.HasPrefix(page[1], want) {
		t.Errorf("label %q, want %q", page[1], want)
	}
	s.view.mu.Lock()
	s.view.failLocked()
	s.view.mu.Unlock()
	if page := s.paintedAt(testRows, testCols, now); !strings.HasPrefix(page[1], StateFailed+"   1/1   ") {
		t.Errorf("a failed view: label %q", page[1])
	}
}
