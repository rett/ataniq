package main

import (
	"bytes"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// streamLimits sets the limits of the worker's streams.
func (f *controlFixture) streamLimits(snapshot, frame time.Duration) {
	f.tuneViews = func(vs *Views) { vs.snapshotTimeout, vs.frameTimeout = snapshot, frame }
}

func TestStreamLimits(t *testing.T) {
	if vs := NewViews(); vs.snapshotTimeout != 30*time.Second || vs.frameTimeout != 30*time.Second {
		t.Fatalf("limits %v and %v", vs.snapshotTimeout, vs.frameTimeout)
	}
}

// cutLast cuts the last line of b in half.
func cutLast(b []byte) []byte {
	last := bytes.LastIndexByte(b[:len(b)-1], '\n') + 1
	return b[:(last+len(b))/2]
}

// The limit of a first snapshot runs while the renderer starts. No case with one
// needs the renderer to be in time: each expects the view to end at the limit.
// A replacement has the short limit only from the first picture on.
func TestSnapshotDeadlines(t *testing.T) {
	const limit = 300 * time.Millisecond
	exe := staticTestRenderer(t)
	for _, tc := range []struct {
		name            string
		resync, notices bool
		part            bool // the snapshot starts and does not finish
	}{
		{name: "first"},
		{name: "first with notices", notices: true},
		{name: "first in part", part: true},
		{name: "replacement", resync: true},
		{name: "replacement with notices", resync: true, notices: true},
		{name: "replacement in part", resync: true, part: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			h := holderFrames{t, f}
			frames, first := []wire.Frame{h.hello()}, limit
			switch {
			case tc.resync:
				frames, first = append(frames, h.snapshot(5, snapshotOf(t, 80, 24, "FIRST SCREEN"))), time.Hour
			case tc.part:
				frames = append(frames, h.snapshot(5, fixtureSnapshot(t, 80, 24)))
				f.joinStream = cutLast
			}
			f.streamLimits(first, time.Hour) // so only the limit of a snapshot can end it
			f.viewStreams = [][]wire.Frame{frames}
			w := f.worker()
			began := time.Now()
			v := w.view()
			if tc.resync {
				waitGrid(t, v, "FIRST SCREEN")
				// The stream reads the limit next when it has the notice.
				f.views.snapshotTimeout = limit
				lines := f.lines(h.notice(wire.ReasonResync))
				if tc.part {
					lines = append(lines, cutLast(f.lines(h.snapshot(5, fixtureSnapshot(t, 80, 24))))...)
				}
				began = time.Now()
				if err := f.sendRaw(lines); err != nil {
					t.Fatal(err)
				}
			}
			if tc.notices {
				// They come for ten limits, unless the desk closes the stream.
				pace := time.NewTicker(limit / 4)
				defer pace.Stop()
				closed := false
				for i := 0; i < 40 && !closed; i++ {
					closed = f.sendRaw(f.lines(h.notice(wire.ReasonSnapshotWaiting))) != nil
					<-pace.C
				}
				if !closed {
					t.Fatalf("notices kept a view without a screen open for %v, the limit is %v", time.Since(began), limit)
				}
			}
			w.viewEnded(v, StateNotReceived)
			if d := time.Since(began); d < limit {
				t.Fatalf("ended after %v, the limit is %v", d, limit)
			}
			f.peerEOF()
			f.checkOperations(0, viewwire.OpViewOpen)
		})
	}
}

func TestStartedFrameHasDeadline(t *testing.T) {
	const limit = 200 * time.Millisecond
	exe := staticTestRenderer(t)
	for _, tc := range []struct {
		name string
		// start is what comes after an idle time.
		start func(*controlFixture, holderFrames) []byte
	}{
		{"one byte", func(f *controlFixture, h holderFrames) []byte { return []byte("{") }},
		{"one part of two", func(f *controlFixture, h holderFrames) []byte {
			lines := f.lines(h.output(5, string(make([]byte, viewwire.MaxPartBytes))))
			return lines[:len(lines)-100]
		}},
		{"with the frame before it", func(f *controlFixture, h holderFrames) []byte {
			lines := f.lines(h.output(5, "ONE"), h.output(8, "TWO"))
			return lines[:len(lines)-1]
		}},
		{"end line", func(f *controlFixture, h holderFrames) []byte {
			line := f.endLine(viewwire.EndHolderEnded)
			return line[:len(line)-1]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			f.streamLimits(time.Hour, limit)
			h := holderFrames{t, f}
			f.viewStreams = [][]wire.Frame{{h.hello(), h.snapshot(5, snapshotOf(t, 80, 24, "QUIET SCREEN"))}}
			w := f.worker()
			v := w.view()
			waitGrid(t, v, "QUIET SCREEN")
			time.Sleep(2 * limit)
			if v.State() != StateRunning || v.Grid() == nil {
				t.Fatalf("an idle view: %q", v.State())
			}
			began := time.Now()
			if err := f.sendRaw(tc.start(f, h)); err != nil {
				t.Fatal(err)
			}
			w.viewEnded(v, StateNotReceived)
			if d := time.Since(began); d < limit {
				t.Fatalf("ended after %v, the limit is %v", d, limit)
			}
			f.peerEOF()
			f.checkOperations(0, viewwire.OpViewOpen)
		})
	}
}

// Frames that arrive together are all read, and a silence after them has no
// limit: neither the one of the snapshot nor the one of the last frame.
//
// The first silence is about the limit of the first snapshot, so that limit must
// be short although the start of the renderer is part of it. The desk therefore
// gets the first frames in one write with the greeting: they are in its buffer
// before the limit begins, and are read even if it has run out by then.
func TestBufferedResumeAndSilence(t *testing.T) {
	const limit = 500 * time.Millisecond
	f := newControlPeer(t)
	f.renderer = staticTestRenderer(t)
	f.streamLimits(limit, limit)
	h := holderFrames{t, f}
	f.viewStreams = [][]wire.Frame{{h.hello(), h.snapshot(5, snapshotOf(t, 80, 24, "SCREEN")), h.output(5, " ONE")}}
	f.joinStream = func(b []byte) []byte { return b }
	w := f.worker()
	v := w.view()
	waitGrid(t, v, "SCREEN ONE")
	silence := func() {
		t.Helper()
		time.Sleep(2 * limit)
		if v.State() != StateRunning || v.Grid() == nil {
			t.Fatalf("after a silence of %v: %q", 2*limit, v.State())
		}
	}
	silence()
	f.send(h.output(9, " TWO"))
	waitGrid(t, v, "SCREEN ONE TWO")
	f.send(h.notice(wire.ReasonResync), h.snapshot(20, snapshotOf(t, 80, 24, "AGAIN")), h.output(20, " THREE"))
	waitGrid(t, v, "AGAIN THREE")
	silence()
	// The end line comes with the last frame, and the connection ends at once.
	// A connection that ended without the line would be a lost one.
	if err := f.sendRaw(append(f.lines(h.output(26, " LAST")), f.endLine(viewwire.EndClosing)...)); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.child.Close()
	f.mu.Unlock()
	w.viewEnded(v, StateClosed)
	f.checkOperations(0, viewwire.OpViewOpen)
}
