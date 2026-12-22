package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/viewwire"
)

// A holder's screen that is larger than the pane and takes several frames to
// the renderer replaces the one before a resync, and a fresh view shows it too.
func TestDeskPipeResync(t *testing.T) {
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	h := holderFrames{t, f}
	holder := sessionpane.New(240, 100, sessionpane.Options{})
	defer holder.Close()
	text := "\x1b]2;HIDDEN_TITLE\a" + denseScreen(100, 240) + "\x1b[98;1HNEW Choice: "
	holder.Write([]byte(text))
	saved := frameData(t)(holder.AppendSnapshot(nil))
	if len(saved) <= deskgrid.MaxPayload {
		t.Fatalf("a snapshot of %d bytes is one frame", len(saved))
	}
	pos := uint64(len(text))
	replacement := h.snapshot(pos, saved)
	f.viewStreams = [][]wire.Frame{
		{h.hello(), h.snapshot(0, fixtureSnapshot(t, 80, 24)), h.output(0, "STALE")},
		{h.hello(), replacement, h.output(pos, "YES")},
	}
	w := f.worker()
	for i, cols := range []int{80, testCols} {
		w.pressAt('v', 40, cols)
		v := w.screen.view
		if v == nil {
			t.Fatalf("no view: %q", w.screen.viewError)
		}
		marker := "NEW Choice: "
		if i == 0 {
			waitGrid(t, v, "STALE")
			f.send(h.notice(wire.ReasonResync))
			waitFor(t, "the old screen to go", func() bool { return v.Grid() == nil })
			if page := string(w.screen.paint(40, cols, time.Now())); !strings.Contains(page, "waiting for screen") || strings.Contains(page, "STALE") {
				t.Fatalf("after a resync:\n%s", page)
			}
			f.send(replacement)
		} else {
			holder.Write([]byte("YES"))
			marker = "NEW Choice: YES"
		}
		waitGrid(t, v, marker)
		if gridText(v.Grid()) != holder.TextSnapshot().Text {
			t.Fatal("the picture differs from the holder's")
		}
		// The desk's own size cuts the picture and does not change it.
		for _, width := range []int{80, testCols, 96} {
			page := w.screen.paint(40, width, time.Now())
			if !bytes.Contains(page, []byte(marker)) || !bytes.Contains(page, []byte("rows hidden above")) ||
				bytes.Contains(page, []byte("STALE")) || bytes.Contains(page, []byte("HIDDEN_TITLE")) {
				t.Fatalf("%d columns:\n%s", width, page)
			}
		}
		if g := v.Grid(); len(g.Rows) != 100 || len(g.Rows[0]) != 240 {
			t.Fatalf("a picture of %d rows and %d columns", len(g.Rows), len(g.Rows[0]))
		}
		w.pressAt('v', 40, cols)
		f.peerEOF()
		w.viewEnded(v, StateClosed)
	}
	f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
}

// The renderer answers its first size with a picture. That is not the lead's
// screen, so the desk does not show it as one.
func TestDeskWaitingForSnapshot(t *testing.T) {
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	h := holderFrames{t, f}
	f.viewStreams = [][]wire.Frame{{h.hello(), h.notice(wire.ReasonSnapshotWaiting)}}
	w := f.worker()
	v := w.view()
	waitFor(t, "the answer to the first size", func() bool { v.mu.Lock(); defer v.mu.Unlock(); return v.seen > 0 })
	if page := w.painted(); !strings.Contains(page, "waiting for screen") || strings.Contains(page, "live output") || v.Grid() != nil {
		t.Fatalf("before the first snapshot:\n%s", page)
	}
	f.send(h.snapshot(7, snapshotOf(t, 80, 24, "QUIET SCREEN")))
	waitGrid(t, v, "QUIET SCREEN")
	if page := w.painted(); strings.Contains(page, "waiting for screen") || !strings.Contains(page, "live output") || !strings.Contains(page, "QUIET SCREEN") {
		t.Fatalf("after the first snapshot:\n%s", page)
	}
	w.press('v')
	w.viewEnded(v, StateClosed)
	f.checkOperations(0, viewwire.OpViewOpen)
}
