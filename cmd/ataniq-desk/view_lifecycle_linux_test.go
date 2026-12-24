package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/terminalconsole/sessionpane/snapshotcodec"

	"github.com/charmbracelet/x/vt"
)

func init() {
	// Renderers that fail in one way each and never end on their own while
	// their input is open.
	childModes["consume-no-grid"] = func() int {
		io.Copy(io.Discard, os.Stdin)
		return 0
	}
	childModes["stall-on-snapshot"] = func() int {
		for {
			f, err := deskgrid.ReadFrame(os.Stdin)
			if err != nil || f.Kind == deskgrid.KindSnapshot {
				break
			}
			if deskgrid.EncodeGrid(os.Stdout, oneCell('S')) != nil {
				return 1
			}
		}
		io.Copy(io.Discard, os.Stdin)
		return 0
	}
	childModes["close-input"] = func() int {
		deskgrid.ReadFrame(os.Stdin)
		os.Stdin.Close()
		deskgrid.EncodeGrid(os.Stdout, oneCell('C'))
		time.Sleep(time.Minute) // the test kills it long before
		return 0
	}
}

func oneCell(r rune) *deskgrid.Grid {
	return &deskgrid.Grid{Rows: [][]deskgrid.Cell{{{Rune: r}}}}
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// startTimed is startView without the first resize and with its own limits.
func startTimed(t *testing.T, mode string, start, answer time.Duration) *View {
	t.Helper()
	cmd, in, out, logr, err := spawn(os.Args[0], []string{mode})
	if err != nil {
		t.Fatal(err)
	}
	v := newView(cmd, in)
	v.startTimeout, v.answerTimeout = start, answer
	go v.readLog(logr)
	go v.readGrids(out)
	t.Cleanup(v.Close)
	return v
}

// played is a view whose renderer the test plays: it holds the far ends of both
// pipes, so nothing is read or answered unless the test does it, and no pipe
// breaks when the process ends. The process is a real child that does nothing;
// gone is closed when it has ended.
type played struct {
	*View
	requests, answers *os.File
	gone              chan struct{}
}

func play(t *testing.T, start, answer time.Duration) *played {
	t.Helper()
	cmd, childIn, childOut, logr, err := spawn(os.Args[0], []string{"consume-no-grid"})
	if err != nil {
		t.Fatal(err)
	}
	requests, in, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, answers, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	p := &played{View: newView(cmd, in), requests: requests, answers: answers, gone: make(chan struct{})}
	p.startTimeout, p.answerTimeout = start, answer
	go func() {
		defer close(p.gone)
		defer childOut.Close()
		io.Copy(io.Discard, childOut)
	}()
	go p.readLog(logr)
	go p.readGrids(out)
	t.Cleanup(func() {
		answers.Close() // or the drain would wait for it
		p.Close()
		requests.Close()
		childIn.Close()
	})
	return p
}

func (p *played) answer(t *testing.T, r rune) {
	t.Helper()
	if err := deskgrid.EncodeGrid(p.answers, oneCell(r)); err != nil {
		t.Fatal(err)
	}
}

// feed is a Feed the test expects to be taken.
func feed(t *testing.T, v *View, s string) {
	t.Helper()
	if err := v.Feed([]byte(s)); err != nil {
		t.Fatalf("%v (state %q, log %q)", err, v.State(), v.Log())
	}
}

// feedUntilLimit is a Feed that the test expects to be taken, unless the view
// reached its own limit first. A test with a limit of a few milliseconds can be
// paused between the arming of the limit and the write, and the view then ends
// as it should: the write ends with the pipe's deadline, or with a closed pipe
// when the timer was first. Any other error, or an end in another state, fails.
func feedUntilLimit(t *testing.T, v *View, s string) {
	t.Helper()
	err := v.Feed([]byte(s))
	if err == nil {
		return
	}
	if ended := errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, io.ErrClosedPipe); !ended || v.State() != StateFailed {
		t.Fatalf("%v (state %q, log %q)", err, v.State(), v.Log())
	}
}

// feedBlocked starts a Feed of one frame that is larger than the pipe and
// returns when it is being written. Its result comes on the channel.
func (p *played) feedBlocked(t *testing.T) <-chan error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- p.Feed(make([]byte, deskgrid.MaxPayload)) }()
	waitFor(t, "a write in progress", func() bool { p.mu.Lock(); defer p.mu.Unlock(); return p.writing })
	return result
}

func writeResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("the write did not end")
		return nil
	}
}

// failed checks a view right after its failure was seen.
func failed(t *testing.T, v *View) {
	t.Helper()
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.state != StateFailed || v.grid != nil || v.watch != nil {
		t.Fatalf("state %q, picture %v, timer %v", v.state, v.grid != nil, v.watch != nil)
	}
}

// waitNoViewGoroutines waits until no goroutine of a view is left. The one that
// reads the grids ends only after the process was waited for, so then no child
// is left either.
func waitNoViewGoroutines(t *testing.T) {
	t.Helper()
	waitFor(t, "the goroutines of the views to end", func() bool {
		b := make([]byte, 1<<20)
		return !bytes.Contains(b[:runtime.Stack(b, true)], []byte("ataniq-desk.(*View)"))
	})
}

func TestManagedRendererIsExclusive(t *testing.T) {
	vs := testViews()
	vs.exe = staticTestRenderer(t)
	defer vs.Close()
	v, err := vs.open("one", 24, 80, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vs.open("one", 24, 80, false); err != errViewInUse {
		t.Fatalf("an exclusive open of a lead in use: %v", err)
	}
	if same, err := vs.Open("one", 24, 80); err != nil || same != v {
		t.Fatalf("a shared open of a lead in use: %p, want %p, %v", same, v, err)
	}
	v.Close()
	next, err := vs.open("one", 24, 80, false)
	if err != nil || next == v {
		t.Fatalf("the open after a close: %v, the closed view %v", err, next == v)
	}
	if err := v.Feed([]byte("OLD")); err == nil {
		t.Fatal("the closed view took output")
	}
	feed(t, next, "NEW")
	waitGrid(t, next, "NEW")
}

// A snapshot ends whatever sequence or character the output before it left open.
func TestRendererDiscardsPartialSequence(t *testing.T) {
	exe := staticTestRenderer(t)
	for _, partial := range []string{"\x1b[3;", "\x1b]2;HIDDEN", "\xe2\x82"} {
		v, err := startView(exe, []string{renderArg}, 24, 80, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer v.Close()
		feed(t, v, "OLD"+partial)
		waitGrid(t, v, "OLD")
		v.invalidate()
		if err := v.restore(fixtureSnapshot(t, 80, 24)); err != nil {
			t.Fatal(err)
		}
		for _, chunk := range []string{"NEXT", "\x1b[2;", "1H\xe2", "\x82\xac READY"} {
			feed(t, v, chunk)
		}
		waitGrid(t, v, "€ READY")
		if !strings.HasPrefix(gridText(v.Grid()), "NEXT") {
			t.Fatalf("old parser state leaked from %q", partial)
		}
		v.Close()
	}
}

// The test holds the output pipe open after a broken grid, so the drain cannot
// finish while it looks.
func TestBrokenGridClearsBeforeDrain(t *testing.T) {
	p := play(t, time.Hour, time.Hour)
	feed(t, p.View, "x")
	p.answer(t, 'X')
	waitGrid(t, p.View, "X")
	if _, err := p.answers.Write([]byte{255, 255, 255, 255, 255}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the picture to go", func() bool { return p.Grid() == nil })
	failed(t, p.View)
	waitClosed(t, p.gone, "the end of the process")
	if p.ended() {
		t.Fatal("the view ended before its output was drained")
	}
	p.answers.Close()
	waitClosed(t, p.Done(), "the end of the view")
	failed(t, p.View)
}

// An answer can be ready to read when its limit has passed and the timer's
// callback has not run yet: here the timer is an hour away.
func TestLateGridCannotCancelExpiry(t *testing.T) {
	v := newView(nil, nil)
	v.startTimeout = time.Hour
	v.mu.Lock()
	v.grid, v.sent = oneCell('A'), 1
	v.armLocked()
	v.watchBy = time.Now().Add(-time.Second)
	v.mu.Unlock()
	if v.acceptGrid(oneCell('B')) {
		t.Fatal("a late answer was accepted")
	}
	failed(t, v)
}

func TestDeskPipeInterrupted(t *testing.T) {
	exe := staticTestRenderer(t)
	for _, tc := range []struct{ name, log, state string }{
		{"truncated", "snapshot frames refused", StateFailed},
		{"invalid", "snapshot not decoded", StateFailed},
		{"late", "", StateClosed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, err := startView(exe, []string{renderArg}, 20, 80, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer v.Close()
			feed(t, v, "PREVIOUS")
			waitGrid(t, v, "PREVIOUS")
			v.invalidate()
			if v.Grid() != nil {
				t.Fatal("the old picture is still there")
			}
			if tc.name == "invalid" {
				if err := v.restore([]byte("bad snapshot")); err != nil {
					t.Fatal(err)
				}
			} else {
				in := &frames{t: t}
				in.snapshot(make([]byte, deskgrid.MaxPayload+50))
				if _, err := v.in.Write(in.Next(deskgrid.MaxPayload + 5)); err != nil {
					t.Fatal(err)
				}
				if tc.name == "late" {
					v.Close()
					if _, err := v.in.Write(in.Bytes()); err == nil {
						t.Fatal("the rest was written after the close")
					}
				} else {
					v.in.Close()
				}
			}
			waitClosed(t, v.Done(), "the end of the renderer")
			if v.Grid() != nil || v.State() != tc.state {
				t.Fatalf("state %q, picture %v", v.State(), v.Grid() != nil)
			}
			waitFor(t, "the renderer's reason", func() bool { return strings.Contains(v.Log(), tc.log) })
		})
	}
}

// Valid answers in order, without a process.
func TestDelayedGridAcrossResync(t *testing.T) {
	old, late, current := oneCell('A'), oneCell('B'), oneCell('C')
	for _, when := range []string{"live", "waiting", "replacing"} {
		t.Run(when, func(t *testing.T) {
			v := newView(nil, nil)
			v.startTimeout, v.answerTimeout = time.Hour, time.Hour
			reserve := func(k deskgrid.Kind) { v.mu.Lock(); v.reserveLocked(k); v.mu.Unlock() }
			reserve(deskgrid.KindSnapshot)
			if !v.acceptGrid(old) || v.Grid() != old {
				t.Fatal("the first picture is missing")
			}
			reserve(deskgrid.KindBytes)
			if when == "live" {
				if !v.acceptGrid(late) || v.Grid() != late {
					t.Fatal("an answer was lost without a resync")
				}
				return
			}
			v.invalidate()
			if v.Grid() != nil {
				t.Fatal("the picture survived the resync")
			}
			if when == "replacing" {
				reserve(deskgrid.KindSnapshot)
			}
			if !v.acceptGrid(late) || v.Grid() != nil {
				t.Fatal("an answer from before the resync was refused or shown")
			}
			if when == "waiting" {
				reserve(deskgrid.KindResize)
				if !v.acceptGrid(old) || v.Grid() != nil {
					t.Fatal("a resize gave a waiting view a picture")
				}
				reserve(deskgrid.KindSnapshot)
			}
			if !v.acceptGrid(current) || v.Grid() != current {
				t.Fatal("the replacement was lost")
			}
			if v.acceptGrid(late) {
				t.Fatal("an answer to nothing was accepted")
			}
			failed(t, v)
		})
	}
}

// A long queue that is answered steadily outlives the limit several times, and
// so does a write that waits behind it. The same view ends when the answers do.
func TestWatchdogMeasuresProgress(t *testing.T) {
	const limit, pace = 600 * time.Millisecond, 200 * time.Millisecond
	const answered, left = 10, 3
	p := play(t, limit, limit)
	began := time.Now()
	for range answered + left {
		feed(t, p.View, "x")
	}
	blocked := p.feedBlocked(t)
	var last time.Time
	for i := range answered {
		time.Sleep(pace)
		last = time.Now()
		r := rune('A' + i)
		p.answer(t, r)
		waitGrid(t, p.View, string(r))
	}
	if d := last.Sub(began); d < 3*limit {
		t.Fatalf("the backlog took %v, less than three limits of %v", d, limit)
	}
	// Read what is queued: the write that waited all the time goes through.
	go io.Copy(io.Discard, p.requests)
	if err := writeResult(t, blocked); err != nil {
		t.Fatalf("a write behind a steady queue: %v", err)
	}

	// The process and both pipes stay as they are: only the limit can end it.
	waitClosed(t, p.gone, "the end of a renderer that answers nothing")
	if d := time.Since(last); d < limit {
		t.Fatalf("ended %v after the last answer, the limit is %v", d, limit)
	}
	failed(t, p.View)
	if p.seen != answered || p.sent != answered+left+1 {
		t.Fatalf("%d answers to %d operations", p.seen, p.sent)
	}
}

func TestIdleViewHasNoLimit(t *testing.T) {
	const limit = 50 * time.Millisecond
	p := play(t, time.Hour, limit)
	feed(t, p.View, "x")
	p.answer(t, 'A')
	waitGrid(t, p.View, "A")
	p.mu.Lock()
	armed := p.watch != nil
	p.mu.Unlock()
	time.Sleep(3 * limit)
	if armed || p.State() != StateRunning || p.Grid() == nil {
		t.Fatalf("an idle view: timer %v, state %q", armed, p.State())
	}
	// An old deadline on the pipe would fail this. The new limit is long, so
	// that a pause of the test after its arming cannot fail the write.
	p.mu.Lock()
	p.answerTimeout = time.Hour
	p.mu.Unlock()
	feed(t, p.View, "y")
}

// The renderer answers a resize, then takes a resize and a snapshot and answers
// only the first.
func TestStalledReplacementAfterResize(t *testing.T) {
	const limit = 500 * time.Millisecond
	snap := fixtureSnapshot(t, 90, 30)
	v, err := startView(os.Args[0], []string{"stall-on-snapshot"}, 24, 80, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	waitGrid(t, v, "S")
	v.mu.Lock()
	v.answerTimeout = limit
	v.mu.Unlock()
	if err := v.Resize(30, 90); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	if err := v.restore(snap); err != nil {
		t.Fatal(err)
	}
	if v.Grid() != nil {
		t.Fatal("the old picture is still there while the snapshot is outstanding")
	}
	waitClosed(t, v.Done(), "the end of the stalled renderer")
	failed(t, v)
	// It was killed, and not before the limit.
	status := v.cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !status.Signaled() || status.Signal() != syscall.SIGKILL || v.sent != 3 || v.seen != 2 || time.Since(began) < limit {
		t.Fatalf("%s after %v, %d answers to %d operations", v.cmd.ProcessState, time.Since(began), v.seen, v.sent)
	}
}

func TestSendFailureIsNotAPlainClose(t *testing.T) {
	// The limits are an hour wherever a timer must not be what ends the view.
	t.Run("broken pipe", func(t *testing.T) {
		v := startTimed(t, "close-input", time.Hour, time.Hour)
		if err := v.Resize(24, 80); err != nil {
			t.Fatal(err)
		}
		waitGrid(t, v, "C") // its input is closed by now, and it runs on
		if err := v.Feed([]byte("x")); !errors.Is(err, syscall.EPIPE) {
			t.Fatalf("a write to a closed pipe: %v", err)
		}
		failed(t, v)
		waitClosed(t, v.Done(), "the end of the renderer")
		v.Close()
		failed(t, v)
	})
	for _, tc := range []struct {
		name  string
		limit time.Duration
	}{{"write deadline", 500 * time.Millisecond}, {"write deadline alone", time.Hour}} {
		t.Run(tc.name, func(t *testing.T) {
			p := play(t, time.Hour, tc.limit)
			feed(t, p.View, "x")
			p.answer(t, 'A')
			waitGrid(t, p.View, "A")
			blocked := p.feedBlocked(t)
			if tc.limit == time.Hour {
				p.in.SetWriteDeadline(time.Now())
			}
			// The test holds the pipe's other end, so no kill can end the write.
			if err := writeResult(t, blocked); !errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatalf("a write nobody reads: %v", err)
			}
			failed(t, p.View)
			waitClosed(t, p.gone, "the end of the process")
			p.answers.Close()
			p.Close()
			failed(t, p.View)
		})
	}
	t.Run("deliberate close", func(t *testing.T) {
		p := play(t, time.Hour, time.Hour)
		blocked := p.feedBlocked(t)
		closed := make(chan struct{})
		go func() { defer close(closed); p.Close() }()
		if err := writeResult(t, blocked); err == nil {
			t.Fatal("a write went through a close")
		}
		p.answers.Close()
		waitClosed(t, closed, "the close")
		if err := p.Feed([]byte("x")); err == nil {
			t.Fatal("a closed view took output")
		}
		if p.State() != StateClosed || p.Grid() != nil {
			t.Fatalf("a closed view: %q", p.State())
		}
	})
}

// A renderer that lies can answer an operation it has not read. That must not
// leave the write of it without a limit.
func TestAnswerBeforeReadKeepsTheLimit(t *testing.T) {
	// The answer must come before the limit, also if the test is paused.
	p := play(t, time.Hour, 500*time.Millisecond)
	blocked := p.feedBlocked(t)
	p.answer(t, 'A')
	if err := writeResult(t, blocked); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("a write nobody reads: %v", err)
	}
	failed(t, p.View)
	waitClosed(t, p.gone, "the end of the process")
	if p.seen != 1 {
		t.Fatalf("%d answers accepted", p.seen)
	}
}

// What is refused before a byte is written changes nothing.
func TestRefusedOperationUsesNoSlot(t *testing.T) {
	p := play(t, time.Hour, time.Hour)
	feed(t, p.View, "x")
	p.answer(t, 'A')
	waitGrid(t, p.View, "A")
	for name, err := range map[string]error{
		"no rows":            p.Resize(0, 80),
		"too many columns":   p.Resize(24, deskgrid.MaxCols+1),
		"empty snapshot":     p.restore(nil),
		"oversized snapshot": p.restore(make([]byte, deskgrid.SnapshotLimit+1)),
	} {
		if !errors.Is(err, deskgrid.ErrFrame) {
			t.Errorf("%s: %v", name, err)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sent != 1 || p.seen != 1 || p.watch != nil || p.grid == nil || p.state != StateRunning {
		t.Fatalf("%d answers to %d operations, timer %v, picture %v, state %q", p.seen, p.sent, p.watch != nil, p.grid != nil, p.state)
	}
}

func TestFirstStartHasLongerLimit(t *testing.T) {
	if v := newView(nil, nil); v.startTimeout != 15*time.Second || v.answerTimeout != 5*time.Second {
		t.Fatalf("limits %v and %v", v.startTimeout, v.answerTimeout)
	}
	// left is the time the next answer has.
	left := func(v *View) time.Duration {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.watch == nil {
			t.Fatal("no timer")
		}
		return time.Until(v.watchBy)
	}

	const limit = 100 * time.Millisecond
	p := play(t, time.Hour, limit)
	feed(t, p.View, "x")
	feed(t, p.View, "x")
	time.Sleep(3 * limit)
	if d := left(p.View); p.State() != StateRunning || d < time.Minute {
		t.Fatalf("a slow start: state %q, %v left", p.State(), d)
	}
	p.answer(t, 'A')
	waitClosed(t, p.gone, "the usual limit after the first answer")
	failed(t, p.View)
	if p.seen != 1 {
		t.Fatalf("%d answers accepted", p.seen)
	}

	// The longer limit is one too.
	p = play(t, limit, time.Hour)
	began := time.Now()
	feedUntilLimit(t, p.View, "x") // paused after the arming, the write meets the limit
	waitClosed(t, p.gone, "the limit of the first answer")
	failed(t, p.View)
	if d := time.Since(began); d < limit {
		t.Fatalf("ended after %v, the limit is %v", d, limit)
	}
}

// A callback that was already waiting when the view was closed does nothing. It
// would panic here if it did: there is no process to kill.
func TestTimerAfterClose(t *testing.T) {
	v := newView(nil, nil)
	v.mu.Lock()
	v.sent, v.startTimeout = 1, time.Millisecond
	v.armLocked()
	timer := v.watch
	time.Sleep(20 * time.Millisecond)
	v.endLocked(StateClosed) // Close, but for the process
	if timer.Stop() {
		t.Error("the callback had not started")
	}
	v.mu.Unlock()
	waitNoViewGoroutines(t)
	if v.State() != StateClosed {
		t.Fatalf("state %q", v.State())
	}
}

func TestCloseTwiceAndWithExpiry(t *testing.T) {
	const limit = 10 * time.Millisecond
	seen := map[string]int{}
	for i := range 20 {
		v := startTimed(t, "consume-no-grid", limit, limit)
		// The limit is 10 ms: a pause of the test can run it out before the
		// write, and the view has then failed at its limit, as one case here.
		feedUntilLimit(t, v, "x")
		time.Sleep(time.Duration(i) * time.Millisecond) // before, at and after the limit
		var closers sync.WaitGroup
		for range 2 {
			closers.Go(v.Close)
		}
		closers.Wait()
		state := v.State()
		if !v.ended() || state != StateClosed && state != StateFailed || v.Grid() != nil {
			t.Fatalf("closed: ended %v, state %q, picture %v", v.ended(), state, v.Grid() != nil)
		}
		if err := v.cmd.Process.Kill(); !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("a kill after the process was waited for: %v", err)
		}
		v.Close()
		if v.State() != state {
			t.Fatalf("another close made %q of %q", v.State(), state)
		}
		seen[state]++
	}
	t.Log(seen)
	waitNoViewGoroutines(t)
}

// startView closes the view whose first resize fails.
func TestFailedStartLeavesNothing(t *testing.T) {
	v, err := startView(os.Args[0], []string{"consume-no-grid"}, 0, 80, nil)
	if v != nil || !errors.Is(err, deskgrid.ErrFrame) {
		t.Fatalf("a start without rows: %v, %v", v, err)
	}
	waitNoViewGoroutines(t)
}

// fullScreens is the output that makes the largest snapshot: both screens full
// of the longest clusters, each in a style of its own, under as many of the
// longest links as a screen keeps.
func fullScreens() []byte {
	const cells = snapshotcodec.MaxRows * snapshotcodec.MaxCols
	var b bytes.Buffer
	n := 0
	for _, screen := range []string{"\x1b[H", "\x1b[?1049h\x1b[H"} {
		b.WriteString(screen)
		for i := range cells {
			if i%(cells/vt.MaxLiveLinks+1) == 0 {
				url := fmt.Sprintf("http://x.example/%d/", n)
				fmt.Fprintf(&b, "\x1b]8;%s;%s\x1b\\", strings.Repeat("p", vt.MaxLinkParams), url+strings.Repeat("u", vt.MaxLinkURL-len(url)))
			}
			n++
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%dm\x1b[48:4::%[1]d:%[2]d:%[3]d:4m\x1b[58;2;%[1]d;%[2]d;%[3]dma", n>>16, n>>8&0xff, n&0xff)
			b.WriteString(strings.Repeat("\u0e31", 21))
		}
		b.WriteString("\x1b]8;;\x1b\\")
	}
	return b.Bytes()
}

func TestTwoFullScreensAcrossRenderer(t *testing.T) {
	pane := sessionpane.New(snapshotcodec.MaxCols, snapshotcodec.MaxRows, sessionpane.Options{})
	defer pane.Close()
	pane.Write(fullScreens())
	snap := func(marker string) []byte {
		pane.Write([]byte("\x1b[H\x1b[0m" + marker))
		return frameData(t)(pane.AppendSnapshot(nil))
	}
	first, second := snap("FIRST"), snap("OTHER")
	if min(len(first), len(second)) < deskgrid.SnapshotLimit*9/10 {
		t.Fatalf("snapshots of %d and %d bytes, the limit is %d", len(first), len(second), deskgrid.SnapshotLimit)
	}

	v, err := startView(staticTestRenderer(t), []string{renderArg}, 24, 80, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	began := time.Now()
	for _, b := range [][]byte{first, second} {
		if err := v.restore(b); err != nil {
			t.Fatalf("%v (state %q, log %q)", err, v.State(), v.Log())
		}
	}
	waitGrid(t, v, "OTHER")
	t.Logf("%d and %d bytes restored in %v", len(first), len(second), time.Since(began))
	if g := v.Grid(); len(g.Rows) != snapshotcodec.MaxRows || strings.Contains(gridText(g), "FIRST") {
		t.Fatalf("%d rows, or the first screen", len(g.Rows))
	}
	// The one more answer is to the resize of the start. An answer too many
	// would fail the view before the next one.
	owed := func(n uint64) {
		t.Helper()
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.sent != n || v.seen != n || v.watch != nil || v.state != StateRunning {
			t.Fatalf("%d answers to %d operations, want %d, timer %v, state %q", v.seen, v.sent, n, v.watch != nil, v.state)
		}
	}
	owed(3)
	feed(t, v, "\x1b[HAFTER")
	waitGrid(t, v, "AFTER")
	owed(4)
}
