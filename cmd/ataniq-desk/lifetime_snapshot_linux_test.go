package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"
)

func init() {
	// A renderer that cannot be confined, after the broker wrote its size.
	childModes["no-confine"] = func() int {
		deskgrid.ReadFrame(os.Stdin)
		return renderNoConfine
	}
	// Renderers that end before they read their size.
	childModes["exit-at-once"] = func() int { return 1 }
	childModes["exit-no-confine"] = func() int { return renderNoConfine }
}

// testClock is a clock that a test moves.
type testClock struct {
	start time.Time
	moved atomic.Int64
}

func newTestClock() *testClock { return &testClock{start: time.Now()} }

func (c *testClock) now() time.Time { return c.start.Add(time.Duration(c.moved.Load())) }

func (c *testClock) advance(d time.Duration) { c.moved.Add(int64(d)) }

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
	type interruption struct {
		name   string
		state  string
		send   func(*controlFixture, holderFrames) []byte
		hangup bool // the peer then closes the connection
		early  bool // the stream has only its greeting yet
	}
	cases := []interruption{
		{name: "connection lost", state: StateLost, send: func(*controlFixture, holderFrames) []byte { return nil }, hangup: true},
		{name: "connection lost inside a snapshot", state: StateLost, send: half, hangup: true},
		{name: "end line inside a snapshot", state: StateLost, send: func(f *controlFixture, h holderFrames) []byte {
			b := half(f, h)
			// The encoder counted the line that is left out.
			end := f.endLine(viewwire.EndClosing)
			next := bytes.Replace(end, []byte(`"seq":7`), []byte(`"seq":6`), 1)
			if bytes.Equal(next, end) {
				t.Fatalf("end line %s", end)
			}
			return append(b, next...)
		}},
		{name: "line left out", state: StateLost, send: func(f *controlFixture, h holderFrames) []byte {
			f.lines(h.modes())
			return f.lines(h.modes())
		}},
		{name: "not a line", state: StateLost, send: func(*controlFixture, holderFrames) []byte { return []byte("text of the peer\n") }},
		{name: "exit", state: StateLeadEnded, send: func(f *controlFixture, h holderFrames) []byte { return f.lines(h.exit()) }},
		{name: "exit before the first snapshot", state: StateLeadEnded, early: true, send: func(f *controlFixture, h holderFrames) []byte { return f.lines(h.exit()) }},
		// The payload is not looked at, so one that does not decode changes nothing.
		{name: "exit that does not decode", state: StateLeadEnded, send: func(f *controlFixture, h holderFrames) []byte {
			return f.lines(h.frame(wire.TypeExit, []byte("text of the peer"), nil))
		}},
		{name: "renderer", state: StateFailed},
	}
	// The daemon's relay gives holder-ended, holder-protocol or closing after the
	// greeting. The desk reads the others too, so they follow the same rule.
	for _, reason := range viewwire.EndReasons() {
		state := StateLost
		switch reason {
		case viewwire.EndClosing:
			state = StateClosed
		case viewwire.EndHolderEnded:
			state = StateHolderEnded
		}
		send := func(f *controlFixture, h holderFrames) []byte { return f.endLine(reason) }
		cases = append(cases,
			interruption{name: "end line " + reason, state: state, send: send},
			interruption{name: "end line " + reason + " before the first snapshot", state: state, send: send, early: true})
	}
	// A holder that said that it dropped the desk did not end the view in the
	// ordinary way, whatever its end line says afterwards.
	for _, notice := range []wire.Reason{wire.ReasonTooSlow, wire.ReasonStalled} {
		send := func(f *controlFixture, h holderFrames) []byte {
			return append(f.lines(h.notice(notice)), f.endLine(viewwire.EndHolderEnded)...)
		}
		cases = append(cases,
			interruption{name: "notice " + string(notice) + " then end line holder-ended", state: StateLost, send: send},
			interruption{name: "notice " + string(notice) + " then end line holder-ended before the first snapshot", state: StateLost, send: send, early: true})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newControlPeer(t)
			f.renderer = exe
			h := holderFrames{t, f}
			stream := []wire.Frame{h.hello(), h.snapshot(5, snapshotOf(t, 80, 24, "SCREEN ")), h.output(5, "SHOWN")}
			f.viewStreams = [][]wire.Frame{stream, stream}
			if tc.early {
				f.viewStreams[0] = stream[:1]
			}
			w := f.worker()
			v := w.view()
			if !tc.early {
				waitGrid(t, v, "SCREEN SHOWN")
			}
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
	for _, first := range []string{StateNotReceived, StateLost, StateHolderEnded, StateLeadEnded, StateFailed, StateClosed} {
		p := play(t, renderTimeout, renderTimeout)
		if first != StateFailed {
			p.mu.Lock()
			p.endLocked(first)
			p.mu.Unlock()
		}
		p.answers.Close() // the renderer's output ends, which is a failure if nothing came before
		waitClosed(t, p.Done(), "the end of the view")
		for _, later := range []string{StateLost, StateHolderEnded, StateLeadEnded, StateNotReceived, StateClosed} {
			p.end(later)
		}
		p.Close()
		if p.State() != first {
			t.Errorf("%q became %q", first, p.State())
		}
	}
}

// Only a renderer that failed spends a restart. The clock stands still, so
// nothing leaves the window by itself.
func TestReopenDoesNotSpendRestarts(t *testing.T) {
	const rounds = maxRestarts + 2 // one more than the cap would allow
	f := newControlPeer(t)
	clock := newTestClock()
	f.tuneViews = func(vs *Views) { vs.now = clock.now }
	h := holderFrames{t, f}
	for range rounds {
		// Without frames the fixture sends its own screen and output.
		f.viewStreams = append(f.viewStreams, nil, []wire.Frame{h.hello()}, nil, nil)
	}
	for range maxRestarts + 1 {
		f.viewStreams = append(f.viewStreams, nil, nil)
	}
	f.viewStreams = append(f.viewStreams, nil) // after the window; the cap opens none
	w := f.worker()
	open := func() *View {
		t.Helper()
		v := w.view()
		waitFor(t, "the picture", func() bool { return v.Grid() != nil })
		return v
	}
	detach := func() {
		t.Helper()
		v := open()
		w.press('v')
		f.peerEOF()
		w.viewEnded(v, StateClosed)
	}
	for range rounds {
		detach()
		// The limit is short only for the view that gets no screen. The others
		// need the time in which their renderer starts. The worker reads the
		// limit between the key and its next screen, so this is no race.
		f.views.snapshotTimeout = 300 * time.Millisecond
		silent := w.view()
		f.views.snapshotTimeout = snapshotTimeout
		w.viewEnded(silent, StateNotReceived)
		f.peerEOF()
		v := open()
		f.mu.Lock()
		f.child.Close()
		f.mu.Unlock()
		w.viewEnded(v, StateLost)
		v = open()
		f.send(h.exit())
		w.viewEnded(v, StateLeadEnded)
		f.peerEOF()
	}
	for range maxRestarts + 1 {
		detach() // neither counts nor makes up for a failure
		v := open()
		if err := v.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		w.viewEnded(v, StateFailed)
		f.peerEOF()
	}
	w.capped(f)
	clock.advance(restartWindow)
	detach()
}

// capped tries twice to open the view of a lead whose renderer has failed too
// often. The desk says so, and asks the daemon for nothing.
func (w *controlWorker) capped(f *controlFixture) {
	w.t.Helper()
	before := f.requestIndex()
	for range 2 {
		w.press('v')
		if w.screen.view != nil || w.screen.viewError != StateRestartsCap || !strings.Contains(w.painted(), StateRestartsCap) {
			w.t.Fatalf("over the cap: view %v, %q", w.screen.view != nil, w.screen.viewError)
		}
	}
	f.checkOperations(before)
}

// The text of the cap is whole down to 30 columns. The narrowest screen cuts it
// at its end.
func TestRestartCapOnNarrowScreens(t *testing.T) {
	s := viewScreen(t, nil)
	s.view, s.viewError = nil, StateRestartsCap
	for cols, want := range map[int]string{
		testCols: StateRestartsCap + "   1/1", 40: StateRestartsCap + "   1/1",
		30: StateRestartsCap, 24: "view failed: too many re",
	} {
		if got := s.painted(testRows, cols)[1]; !strings.HasPrefix(got, want) {
			t.Errorf("%d columns: %q, want %q", cols, got, want)
		}
	}
}

// deadStart starts a renderer whose program ends at once, and gives it its first
// size only when it is dead. Otherwise the size nearly always goes into the pipe
// before that.
func deadStart(exe string, args []string, rows, cols int) (*View, error) {
	cmd, in, out, logr, err := spawn(exe, args)
	if err != nil {
		return nil, err
	}
	v := newView(cmd, in)
	go v.readLog(logr)
	go v.readGrids(out)
	<-v.Done()
	if err := v.firstSize(rows, cols); err != nil {
		return nil, err
	}
	return v, nil
}

func TestDeadAtStartSpendsRestarts(t *testing.T) {
	for _, mode := range []string{"exit-at-once", "exit-no-confine"} {
		t.Run(mode, func(t *testing.T) {
			vs := testViews()
			clock := newTestClock()
			vs.args, vs.now, vs.start = []string{mode}, clock.now, deadStart
			defer vs.Close()
			for i := range maxRestarts + 1 {
				if v, err := vs.open("one", 24, 80, false); v != nil || !errors.Is(err, errDiedAtStart) {
					t.Fatalf("start %d: view %v, %v", i, v != nil, err)
				}
			}
			for range 2 {
				if _, err := vs.open("one", 24, 80, false); !errors.Is(err, ErrRestartCap) {
					t.Fatalf("one start too many: %v", err)
				}
			}
			clock.advance(restartWindow)
			if _, err := vs.open("one", 24, 80, false); !errors.Is(err, errDiedAtStart) {
				t.Fatalf("after the window: %v", err)
			}
		})
	}
	// The same when it is the write of the size that finds the pipe broken.
	t.Run("broken pipe", func(t *testing.T) {
		p := play(t, time.Hour, time.Hour)
		p.requests.Close()
		result := make(chan error, 1)
		go func() { result <- p.firstSize(24, 80) }()
		waitClosed(t, p.gone, "the end of the process")
		p.answers.Close()
		if err := writeResult(t, result); !errors.Is(err, errDiedAtStart) || !errors.Is(err, syscall.EPIPE) {
			t.Fatalf("a size that nobody can read: %v", err)
		}
	})
	t.Run("on the desk", func(t *testing.T) {
		f := newControlPeer(t)
		clock := newTestClock()
		f.tuneViews = func(vs *Views) {
			vs.args, vs.now, vs.start = []string{"exit-at-once"}, clock.now, deadStart
		}
		w := f.worker()
		for i := range maxRestarts + 1 {
			w.press('v')
			if w.screen.view != nil || w.screen.viewError != "View unavailable" {
				t.Fatalf("start %d: view %v, %q", i, w.screen.view != nil, w.screen.viewError)
			}
			f.peerEOF()
		}
		w.capped(f)
	})
}

// What never ran as a renderer is no failure of one.
func TestNoProcessSpendsNoRestart(t *testing.T) {
	vs := testViews()
	vs.args, vs.now = []string{"consume-no-grid"}, newTestClock().now
	defer vs.Close()
	exe := vs.exe
	for range maxRestarts + 2 {
		vs.exe = filepath.Join(t.TempDir(), "missing")
		if _, err := vs.open("one", 24, 80, false); !errors.Is(err, os.ErrNotExist) || errors.Is(err, errDiedAtStart) {
			t.Fatalf("a program that is not there: %v", err)
		}
		vs.exe = exe
		if _, err := vs.open("one", 0, 80, false); !errors.Is(err, deskgrid.ErrFrame) || errors.Is(err, errDiedAtStart) {
			t.Fatalf("a pane without rows: %v", err)
		}
	}
	if _, err := vs.open("one", 24, 80, false); err != nil {
		t.Fatalf("a renderer that can start: %v", err)
	}
}

// A failure counts once, however often the cap is looked at before the next
// open.
func TestRestartCheckCountsOnce(t *testing.T) {
	vs := testViews()
	vs.args, vs.now = []string{"no-confine"}, newTestClock().now
	defer vs.Close()
	for i := range maxRestarts + 1 {
		for range maxRestarts + 2 {
			if err := vs.checkCap("one"); err != nil {
				t.Fatalf("after %d failures: %v", i, err)
			}
		}
		v, err := vs.open("one", 24, 80, false)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		waitClosed(t, v.Done(), "the end of the renderer")
	}
	if err := vs.checkCap("one"); !errors.Is(err, ErrRestartCap) {
		t.Fatalf("after %d failures: %v", maxRestarts+1, err)
	}
	if err := vs.checkCap("other"); err != nil {
		t.Fatalf("another lead: %v", err)
	}
}

func TestUnconfinedRendererSpendsRestarts(t *testing.T) {
	vs := testViews()
	vs.args = []string{"no-confine"}
	vs.now = newTestClock().now
	defer vs.Close()
	for i := range maxRestarts + 1 {
		v, err := vs.open("one", 24, 80, false)
		if err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		waitClosed(t, v.Done(), "the end of the renderer")
		if v.State() != StateNoConfine {
			t.Fatalf("start %d: %q", i, v.State())
		}
	}
	for range 2 {
		if _, err := vs.open("one", 24, 80, false); !errors.Is(err, ErrRestartCap) {
			t.Fatalf("one start too many: %v", err)
		}
	}
	if _, err := vs.open("other", 24, 80, false); err != nil {
		t.Fatalf("another lead: %v", err)
	}
}
