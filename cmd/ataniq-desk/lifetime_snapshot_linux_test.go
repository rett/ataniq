package main

import (
	"bytes"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// Every way a stream ends has its state, clears the picture, and leaves the lead
// free to be opened again.
func TestSnapshotStreamInterruption(t *testing.T) {
	exe := staticTestRenderer(t)
	// half is a resync and the first of the two lines of a snapshot.
	half := func(f *controlFixture, h holderFrames) []byte {
		lines := f.lines(h.notice(wire.ReasonResync), h.snapshot(5, bytes.Repeat([]byte("x"), viewwire.MaxPartBytes)))
		if n := bytes.Count(lines, []byte("\n")); n != 3 {
			t.Fatalf("%d lines", n)
		}
		return lines[:bytes.LastIndexByte(lines[:len(lines)-1], '\n')+1]
	}
	for _, tc := range []struct {
		name   string
		state  string
		send   func(*controlFixture, holderFrames) []byte
		hangup bool // the peer then closes the connection
	}{
		{"connection lost", StateLost, func(*controlFixture, holderFrames) []byte { return nil }, true},
		{"connection lost inside a snapshot", StateLost, half, true},
		{"end line inside a snapshot", StateLost, func(f *controlFixture, h holderFrames) []byte {
			b := half(f, h)
			// The encoder counted the line that is left out.
			end := f.endLine(viewwire.EndClosing)
			next := bytes.Replace(end, []byte(`"seq":7`), []byte(`"seq":6`), 1)
			if bytes.Equal(next, end) {
				t.Fatalf("end line %s", end)
			}
			return append(b, next...)
		}, false},
		{"line left out", StateLost, func(f *controlFixture, h holderFrames) []byte {
			f.lines(h.modes())
			return f.lines(h.modes())
		}, false},
		{"not a line", StateLost, func(*controlFixture, holderFrames) []byte { return []byte("text of the peer\n") }, false},
		{"end line", StateClosed, func(f *controlFixture, h holderFrames) []byte { return f.endLine(viewwire.EndHolderEnded) }, false},
		{"exit", StateClosed, func(f *controlFixture, h holderFrames) []byte { return f.lines(h.exit()) }, false},
		{"renderer", StateFailed, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			h := holderFrames{t, f}
			stream := []wire.Frame{h.hello(), h.snapshot(5, snapshotOf(t, 80, 24, "SCREEN ")), h.output(5, "SHOWN")}
			f.viewStreams = [][]wire.Frame{stream, stream}
			w := f.worker()
			v := w.view()
			waitGrid(t, v, "SCREEN SHOWN")
			if tc.send == nil {
				if err := v.cmd.Process.Kill(); err != nil {
					t.Fatal(err)
				}
			} else if b := tc.send(f, h); len(b) > 0 {
				if err := f.sendRaw(b); err != nil {
					t.Fatal(err)
				}
			}
			if tc.hangup {
				f.mu.Lock()
				f.child.Close()
				f.mu.Unlock()
			} else {
				f.peerEOF()
			}
			w.viewEnded(v, tc.state)

			v = w.view()
			waitGrid(t, v, "SCREEN SHOWN")
			if w.screen.viewError != "" {
				t.Fatalf("the new view kept %q", w.screen.viewError)
			}
			w.press('v')
			f.peerEOF()
			w.viewEnded(v, StateClosed)
			f.checkOperations(0, viewwire.OpViewOpen, viewwire.OpViewOpen)
		})
	}
}

// The first thing that ends a view is why it ended, whatever comes after it.
func TestFirstCauseWins(t *testing.T) {
	for _, first := range []string{StateNotReceived, StateLost, StateFailed, StateClosed} {
		p := play(t, renderTimeout, renderTimeout)
		if first != StateFailed {
			p.mu.Lock()
			p.endLocked(first)
			p.mu.Unlock()
		}
		p.answers.Close() // the renderer's output ends, which is a failure if nothing came before
		waitClosed(t, p.Done(), "the end of the view")
		for _, later := range []string{StateLost, StateNotReceived, StateClosed} {
			p.end(later)
		}
		p.Close()
		if p.State() != first {
			t.Errorf("%q became %q", first, p.State())
		}
	}
}
