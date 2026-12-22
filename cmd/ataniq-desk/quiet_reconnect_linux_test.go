package main

import (
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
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
