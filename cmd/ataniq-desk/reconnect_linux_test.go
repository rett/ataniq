package main

import (
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"
	"ataniq/internal/viewwire"
)

// Output after a snapshot continues the terminal state that the holder had: the
// other screen, an open character cluster, margins, colours and an open link.
func TestRestoredStateFollowsTerminal(t *testing.T) {
	exe := staticTestRenderer(t)
	for _, tc := range []struct{ name, before, after string }{
		{"alternate", "\x1b[4;8HMAIN\x1b[?1049h\x1b[HOTHER", "\x1b[?1049l RESUMED"},
		{"cluster", "\x1b[3;4He", "\u0301 READY"},
		{"margins", "\x1b[2;5r\x1b[5;4Hscroll\x1b[32m", "\r\nREADY"},
		{"private", "\x1b]2;TITLE_NEVER_DRAWN\a\x1b]8;;https://invalid.example/\x1b\\reading", "\x1b]8;;\x1b\\ READY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := newPicture(24, 80)
			defer control.close()
			v, err := startView(exe, []string{renderArg}, 17, 60, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			same := func(what string) {
				t.Helper()
				waitFor(t, what, func() bool { return reflect.DeepEqual(v.Grid(), control.grid()) })
			}
			control.write([]byte(tc.before))
			if err := v.restore(snapshotOf(t, 80, 24, tc.before)); err != nil {
				t.Fatal(err)
			}
			same("the restored screen")
			control.write([]byte(tc.after))
			feed(t, v, tc.after)
			same("the screen after later output")
			if strings.Contains(gridText(v.Grid()), "TITLE_NEVER_DRAWN") {
				t.Fatal("the title was drawn")
			}
		})
	}
}

func TestManagedSnapshotOrder(t *testing.T) {
	const pos, later = 20, 120
	exe := staticTestRenderer(t)

	// What a holder sends in order: a second snapshot at the same position,
	// with a wait and a change of the size.
	t.Run("in order", func(t *testing.T) {
		f := newControlPeer(t)
		f.renderer = exe
		h := holderFrames{t, f}
		holder := sessionpane.New(80, 24, sessionpane.Options{})
		defer holder.Close()
		state := func() []byte { return frameData(t)(holder.AppendSnapshot(nil)) }
		holder.Write([]byte("\x1b[1;1HOLD"))
		first := h.snapshot(pos, state())
		holder.Write([]byte("\x1b[2J\x1b[3;16HREADY "))
		second := h.snapshot(pos, state())
		around := []wire.Frame{h.modes(), h.size(80, 24), h.state(), h.role(wire.RoleViewer), h.check(pos)}
		frames := append([]wire.Frame{h.hello(), h.notice(wire.ReasonSnapshotWaiting), first}, around...)
		frames = append(frames, h.notice(wire.ReasonResync), h.notice(wire.ReasonSnapshotWaiting), h.role(wire.RoleViewer), second)
		frames = append(append(frames, around...), h.size(22, 24), h.output(pos, "DONE"), h.check(pos+4))
		f.viewStreams = [][]wire.Frame{frames}
		holder.Resize(22, 24)
		holder.Write([]byte("DONE"))
		w := f.worker()
		v := w.view()
		waitFor(t, "the second screen at its new width", func() bool { return gridText(v.Grid()) == holder.TextSnapshot().Text })
		w.press('v')
		f.peerEOF()
		w.viewEnded(v, StateClosed) // no frame after the output ended it
		f.checkOperations(0, viewwire.OpViewOpen)
	})

	// Each bad frame breaks one rule. The same stream is shown without it
	// first and stays open. The frames that follow the bad one are such that
	// the view would also stay open if the bad one was let through.
	old := snapshotOf(t, 80, 24, "\x1b[1;1HOLD ")
	for _, tc := range []struct {
		name  string
		after string // what the bad frame follows: hello, snapshot or resync
		bad   func(holderFrames) wire.Frame
		// from is where output would go on after a bad frame that moved the
		// position or was itself the snapshot.
		from uint64
	}{
		{name: "unsolicited snapshot", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.snapshot(pos, old) }},
		{name: "unsolicited later snapshot", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.snapshot(later, old) }, from: later},
		{name: "position goes back", after: "resync", bad: func(h holderFrames) wire.Frame { return h.snapshot(pos-1, old) }, from: pos - 1},
		{name: "check ahead", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.check(pos + 1) }},
		{name: "check behind", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.check(pos - 1) }},
		{name: "check before the first snapshot", after: "hello", bad: func(h holderFrames) wire.Frame { return h.check(0) }},
		{name: "check while waiting", after: "resync", bad: func(h holderFrames) wire.Frame { return h.check(pos) }},
		{name: "output ahead", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.output(pos+1, "x") }, from: pos + 2},
		{name: "output behind", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.output(pos-1, "x") }},
		{name: "output before the first snapshot", after: "hello", bad: func(h holderFrames) wire.Frame { return h.output(0, "x") }},
		{name: "output while waiting", after: "resync", bad: func(h holderFrames) wire.Frame { return h.output(pos, "x") }},
		{name: "size before the first snapshot", after: "hello", bad: func(h holderFrames) wire.Frame { return h.size(80, 24) }},
		{name: "size while waiting", after: "resync", bad: func(h holderFrames) wire.Frame { return h.size(80, 24) }},
		{name: "too many columns", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.size(snapshotcodec.MaxCols+1, 24) }},
		{name: "too few columns", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.size(snapshotcodec.MinCols-1, 24) }},
		{name: "too many rows", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.size(80, snapshotcodec.MaxRows+1) }},
		{name: "resync before the first snapshot", after: "hello", bad: func(h holderFrames) wire.Frame { return h.notice(wire.ReasonResync) }},
		{name: "resync while waiting", after: "resync", bad: func(h holderFrames) wire.Frame { return h.notice(wire.ReasonResync) }},
		{name: "second greeting", after: "snapshot", bad: holderFrames.hello},
		{name: "writer role", after: "snapshot", bad: func(h holderFrames) wire.Frame { return h.role(wire.RoleWriter) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			h := holderFrames{t, f}
			before := []wire.Frame{h.hello()}
			if tc.after != "hello" {
				before = append(before, h.snapshot(pos, old))
			}
			if tc.after == "resync" {
				before = append(before, h.notice(wire.ReasonResync))
			}
			good := []wire.Frame{h.output(pos, "MARK")}
			if tc.after != "snapshot" {
				good = []wire.Frame{h.snapshot(later, old), h.output(later, "MARK")}
			}
			afterBad := good
			if tc.from != 0 {
				afterBad = []wire.Frame{h.output(tc.from, "MARK")}
			}
			f.viewStreams = [][]wire.Frame{before, before}
			w := f.worker()

			v := w.view()
			f.send(good...)
			waitGrid(t, v, "MARK")
			w.press('v')
			f.peerEOF()
			w.viewEnded(v, StateClosed) // it was open until the detach

			v = w.view()
			f.sendRaw(f.lines(append([]wire.Frame{tc.bad(h)}, afterBad...)...)) // the desk may close in the middle
			w.viewEnded(v, StateLost)
			f.peerEOF()
			f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
		})
	}
}
