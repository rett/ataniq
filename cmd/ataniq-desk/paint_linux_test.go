package main

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"golang.org/x/sys/unix"
)

// Reader tests that stop before dispatch inspect only the decoded data and error.
func (t *deskTerminal) readData(gen uint64, buf []byte) ([]byte, error) {
	msg := t.readKey(gen, buf)
	return msg.data, msg.err
}

// Advance only the terminal's elapsed clock. The PTY and its poller stay real.
func fakePromptClock(terminal *deskTerminal) func(time.Duration) {
	base := time.Now()
	var elapsed atomic.Int64
	terminal.now = func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
	return func(d time.Duration) { elapsed.Add(int64(d)) }
}

// Advance to the timer event and wait for its locked arming transition.
func advanceAndArm(t *testing.T, terminal *deskTerminal, advance func(time.Duration)) func(time.Duration) {
	t.Helper()
	return func(d time.Duration) {
		t.Helper()
		advance(d)
		if _, _, err := terminal.checkDwell(); err != nil {
			t.Fatal(err)
		}
	}
}

func lockScreen() *deskScreen {
	s := new(deskScreen)
	s.caps = clientapi.TargetCapabilities{"directory": {clientapi.OpDirectoryList, clientapi.OpDeskLock}}
	s.confirm.Op = clientapi.OpDeskLock
	s.generation = new(confirmationGeneration)
	return s
}

func resizeDeskPTY(t *testing.T, tty *os.File, rows, cols uint16) {
	t.Helper()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: rows, Col: cols}); err != nil {
		t.Fatal(err)
	}
}

func testInputPrompt(t *testing.T, tty *os.File, cols uint16) inputPrompt {
	t.Helper()
	resizeDeskPTY(t, tty, 8, cols)
	s := lockScreen()
	return inputPrompt{generation: s.generation, fits: s.fits(8, int(cols)), lineWidth: len(s.confirm.Line()), outputFD: tty.Fd(), rows: 8, cols: int(cols)}
}

// A reader on one PTY and a lock prompt painted on another. Tests run inside
// synctest and choose when the loop receives a real read or a resize notice.
type armedDeskPTY struct {
	terminal       deskTerminal
	master, output *os.File
	prompt         *deskScreen
	keys           chan keyMsg
	sigs           chan os.Signal
	actions        chan deskKey
	updates        chan *deskScreen
	done           chan struct{}
	advance        func(time.Duration)
}

func newArmedDeskPTY(t *testing.T) *armedDeskPTY {
	t.Helper()
	d := newDeskPTY(t)
	advanceAndArm(t, &d.terminal, d.advance)(promptDwell)
	return d
}

func newDeskPTY(t *testing.T) *armedDeskPTY {
	t.Helper()
	master, input := openPty(t)
	_, output := openPty(t)
	restore, err := makeRaw(input)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	resizeDeskPTY(t, input, 8, 80)
	resizeDeskPTY(t, output, 8, 80)
	d := &armedDeskPTY{master: master, output: output, prompt: lockScreen(),
		keys: make(chan keyMsg), sigs: make(chan os.Signal, 1), actions: make(chan deskKey, 1)}
	d.advance = fakePromptClock(&d.terminal)
	d.terminal.keyboard(input)
	updates := make(chan *deskScreen)
	d.updates = updates
	end := make(chan error)
	d.done = make(chan struct{})
	go func() {
		defer close(d.done)
		if err := d.terminal.loop(output, d.sigs, d.keys, updates, d.actions, end); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(func() { close(end); <-d.done })
	updates <- d.prompt
	synctest.Wait()
	return d
}

func (d *armedDeskPTY) queue(t *testing.T, key string) {
	t.Helper()
	if _, err := d.master.WriteString(key); err != nil {
		t.Fatal(err)
	}
	fds := []unix.PollFd{{Fd: d.terminal.fd, Events: unix.POLLIN}}
	if n, err := unix.Poll(fds, 1000); n != 1 || err != nil {
		t.Fatalf("queue %q: poll returned %d, %v", key, n, err)
	}
}

func (d *armedDeskPTY) read() keyMsg {
	return d.terminal.readKey(d.terminal.painted.Load(), make([]byte, 1))
}

// Change the output PTY size between the two geometry samples of a real read.
func (d *armedDeskPTY) readAcrossResize(t *testing.T, input string, rows, cols uint16) keyMsg {
	t.Helper()
	d.queue(t, input)
	read := d.terminal.read
	d.terminal.read = func(buf []byte) (int, error) {
		n, err := read(buf)
		resizeDeskPTY(t, d.output, rows, cols)
		return n, err
	}
	defer func() { d.terminal.read = read }()
	return d.terminal.readKey(d.terminal.painted.Load(), make([]byte, len(input)))
}

func TestDeskFitToFitAcrossRead(t *testing.T) {
	for _, size := range []string{"wider", "back to painted size"} {
		t.Run(size, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				msg := d.readAcrossResize(t, "y", 8, 100)
				if msg.err != nil || len(msg.data) != 0 {
					t.Fatalf("crossed read: key %q, error %v", msg.data, msg.err)
				}
				if size == "back to painted size" {
					resizeDeskPTY(t, d.output, 8, 80)
				}
				d.queue(t, "y") // queued before the refit, so the paint must flush it
				d.keys <- msg
				synctest.Wait()
				select {
				case k := <-d.actions:
					t.Fatalf("crossed read dispatched %q", k.key)
				default:
				}
				if n, err := d.terminal.queued(); n != 0 || err != nil {
					t.Fatalf("after refit: %d bytes queued, error %v", n, err)
				}
				d.advance(promptDwell - time.Millisecond)
				d.queue(t, "y")
				if msg := d.read(); msg.err != unix.EAGAIN {
					t.Fatalf("confirmation before refit dwell elapsed: key %q, error %v", msg.data, msg.err)
				}
				advanceAndArm(t, &d.terminal, d.advance)(time.Millisecond)
				d.queue(t, "y")
				msg = d.read()
				if msg.err != nil || string(msg.data) != "y" || !d.prompt.promptLive() {
					t.Fatalf("fresh confirmation after refit: key %q, error %v, live %v", msg.data, msg.err, d.prompt.promptLive())
				}
				d.keys <- msg
				synctest.Wait()
				select {
				case k := <-d.actions:
					if k.key != 'y' || k.screen != d.prompt {
						t.Fatalf("refitted prompt dispatched %q for screen %p", k.key, k.screen)
					}
				default:
					t.Fatal("refitted prompt did not dispatch the fresh confirmation")
				}
			})
		})
	}
}

func TestDeskRowsOnlyAcrossRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newArmedDeskPTY(t)
		msg := d.readAcrossResize(t, "y", 9, 80)
		if msg.err != nil || len(msg.data) != 0 {
			t.Fatalf("rows changed across read: key %q, error %v", msg.data, msg.err)
		}
		d.keys <- msg
		synctest.Wait()
		remaining, _, err := d.terminal.checkDwell()
		if !d.prompt.promptLive() || d.terminal.prompt.generation != d.prompt.generation || remaining != promptDwell || err != nil {
			t.Fatalf("rows-only refit: live %v, remaining %v, error %v", d.prompt.promptLive(), remaining, err)
		}
	})
}

func TestDeskResizeReadDuringInitialDwell(t *testing.T) {
	for _, key := range []string{"n", "q"} {
		t.Run(key, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newDeskPTY(t)
				d.advance(promptDwell - time.Millisecond)
				msg := d.readAcrossResize(t, key, 8, 100)
				if msg.err != nil || len(msg.data) != 0 || !d.prompt.promptLive() {
					t.Fatalf("initial dwell: key %q, error %v, live %v", msg.data, msg.err, d.prompt.promptLive())
				}
				// The old paint reaches its deadline before the loop handles the read.
				advanceAndArm(t, &d.terminal, d.advance)(time.Millisecond)
				d.keys <- msg
				synctest.Wait()
				d.queue(t, "q")
				if quit := d.read(); quit.err != unix.EAGAIN || len(quit.data) != 0 {
					t.Fatalf("quit during refitted initial wait: key %q, error %v", quit.data, quit.err)
				}
				p := d.terminal.prompt
				remaining, _, err := d.terminal.checkDwell()
				if p.generation != d.prompt.generation || p.cols != 100 || p.resize == 0 ||
					!d.prompt.promptLive() || d.terminal.cancellable || remaining != promptDwell || err != nil {
					t.Fatalf("refit during initial dwell: prompt %+v, remaining %v, error %v", p, remaining, err)
				}
			})
		})
	}
	t.Run("clipped quit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := newDeskPTY(t)
			msg := d.readAcrossResize(t, "q", 8, 30)
			if msg.err != nil || len(msg.data) != 0 || d.prompt.promptLive() {
				t.Fatalf("clipped during initial dwell: key %q, error %v, live %v", msg.data, msg.err, d.prompt.promptLive())
			}
			d.keys <- msg
			synctest.Wait()
			if d.terminal.prompt.generation != nil {
				t.Fatal("clipped quit left the cancelled prompt painted")
			}
		})
	})
}

func TestDeskResizeDuringInitialDwellRepaint(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		master, tty := openPty(t)
		restore, err := makeRaw(tty)
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
		resizeDeskPTY(t, tty, 8, 80)
		ticks := make(chan time.Time)
		terminal := deskTerminal{ticks: ticks}
		terminal.keyboard(tty)
		var hold atomic.Bool
		out := &heldWrite{terminalOutput: tty, started: make(chan struct{}), resume: make(chan struct{}),
			matches: func([]byte) bool { return hold.Load() }}
		updates := make(chan *deskScreen)
		keys := make(chan keyMsg)
		sigs := make(chan os.Signal, 1)
		end := make(chan error)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := terminal.loop(out, sigs, keys, updates, nil, end); err != nil {
				t.Error(err)
			}
		}()
		defer func() { close(end); <-done }()
		resume := sync.OnceFunc(func() { close(out.resume) })
		defer resume()
		updates <- lockScreen()
		synctest.Wait()
		time.Sleep(promptDwell - time.Millisecond)
		hold.Store(true)
		ticks <- time.Now()
		<-out.started
		resizeDeskPTY(t, tty, 8, 100)
		sigs <- syscall.SIGWINCH
		time.Sleep(2 * time.Millisecond)
		resume()
		synctest.Wait()
		if p := terminal.prompt; p.cols != 100 || !p.fits {
			t.Fatalf("expected a refitted prompt, got %+v", p)
		}
		readQuit := func() keyMsg {
			t.Helper()
			if _, err := master.WriteString("q"); err != nil {
				t.Fatal(err)
			}
			return terminal.readKey(terminal.painted.Load(), make([]byte, 1))
		}
		if msg := readQuit(); msg.err != unix.EAGAIN || len(msg.data) != 0 {
			t.Fatalf("quit during refitted initial wait: key %q, error %v", msg.data, msg.err)
		}
		time.Sleep(promptDwell)
		synctest.Wait()
		msg := readQuit()
		if msg.err != nil || string(msg.data) != "q" {
			t.Fatalf("quit after refitted wait: key %q, error %v", msg.data, msg.err)
		}
		keys <- msg
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("quit after refitted wait left the desk running")
		}
	})
}

func TestDeskCrossedQuitDuringUnfinishedPaint(t *testing.T) {
	for _, tc := range []struct{ name, key string }{{"q", "q"}, {"Ctrl-C", "\x03"}} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				quit := d.readAcrossResize(t, tc.key, 8, 100)
				if quit.err != nil || string(quit.data) != tc.key || quit.prompt != d.prompt.generation {
					t.Fatalf("crossed quit: %+v", quit)
				}
				// Keep a byte readable at every queue check, so the resize repaint
				// exhausts its flush limit before the quit reaches dispatch.
				reads := 0
				d.terminal.queued = func() (int, error) { return 1, nil }
				d.terminal.read = func(buf []byte) (int, error) {
					reads++
					buf[0] = 'y'
					return 1, nil
				}
				d.sigs <- syscall.SIGWINCH
				synctest.Wait()
				if reads == 0 || d.terminal.painted.Load() != quit.generation {
					t.Fatal("continuous input did not hold the repaint unfinished")
				}
				d.keys <- quit
				synctest.Wait()
				select {
				case <-d.done:
				default:
					t.Fatal("the unfinished repaint discarded its prompt's quit")
				}
			})
		})
	}
}

func TestDeskPasteAcrossDroppedRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newArmedDeskPTY(t)
		msg := d.readAcrossResize(t, "\x1b[200~", 7, 80)
		if msg.err != nil || len(msg.data) != 0 {
			t.Fatalf("crossed paste opener: key %q, error %v", msg.data, msg.err)
		}
		d.keys <- msg
		synctest.Wait()
		d.queue(t, "q")
		if msg := d.read(); msg.err != nil || len(msg.data) != 0 {
			t.Fatalf("pasted q after dropped paste opener: key %q, error %v", msg.data, msg.err)
		}
	})
}

func (d *armedDeskPTY) checkNoAction(t *testing.T) {
	t.Helper()
	select {
	case k := <-d.actions:
		if k.key != 0 {
			t.Errorf("dispatched stale key %q", k.key)
		}
	default:
	}
}

func TestDeskPromptGeometryAtRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newArmedDeskPTY(t)
		resizeDeskPTY(t, d.output, 8, 30)
		d.queue(t, "y")
		msg := d.read()
		if msg.err != nil {
			t.Fatal(msg.err)
		}
		resizeDeskPTY(t, d.output, 8, 80)
		d.keys <- msg
		synctest.Wait()
		if string(msg.data) == "y" || d.prompt.promptLive() {
			t.Errorf("clipped read returned %q, prompt live %v", msg.data, d.prompt.promptLive())
		}
		d.checkNoAction(t)
	})
}

func TestDeskPromptGeometryAcrossRead(t *testing.T) {
	for _, tc := range []struct {
		name          string
		before, after uint16
		key           string
	}{
		{"fit to clipped", 80, 30, "y"},
		{"clipped to fit", 30, 80, "y"},
		{"quit across resize", 80, 30, "q"},
		{"interrupt across resize", 80, 30, "\x03"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				resizeDeskPTY(t, d.output, 8, tc.before)
				msg := d.readAcrossResize(t, tc.key, 8, tc.after)
				var want string
				if isQuit([]byte(tc.key)) {
					want = tc.key
				}
				if msg.err != nil || string(msg.data) != want || d.prompt.promptLive() {
					t.Fatalf("read across resize returned %q, %v, prompt live %v", msg.data, msg.err, d.prompt.promptLive())
				}
			})
		})
	}
}

func TestDeskPromptGeometryAtDispatch(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rows, cols uint16
	}{
		{"rows", 9, 80},
		{"columns", 8, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				d.queue(t, "y")
				msg := d.read()
				if msg.err != nil || string(msg.data) != "y" {
					t.Fatalf("armed read: %q, %v", msg.data, msg.err)
				}
				// Both sizes fit. Withhold SIGWINCH so only the dispatch
				// sample can detect the change after the read.
				resizeDeskPTY(t, d.output, tc.rows, tc.cols)
				d.keys <- msg
				synctest.Wait()
				d.checkNoAction(t)
				if d.prompt.promptLive() {
					t.Error("dispatch kept the confirmation after a size mismatch")
				}
			})
		})
	}
}

func TestDeskPromptResizeRoundTrip(t *testing.T) {
	for _, atDispatch := range []bool{false, true} {
		name := "reader held"
		if atDispatch {
			name = "resize pending at dispatch"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				resizeDeskPTY(t, d.output, 8, 30)
				d.queue(t, "y")
				resizeDeskPTY(t, d.output, 8, 80)
				if atDispatch {
					msg := d.read()
					if msg.err != nil || string(msg.data) != "y" {
						t.Fatalf("read before resize delivery: %q, %v", msg.data, msg.err)
					}
					// The key won the loop's select. Make the resize pending
					// while dispatch samples the output, before it sends y.
					d.terminal.size = func(fd uintptr) (int, int, bool) {
						d.sigs <- syscall.SIGWINCH
						d.terminal.size = termSize
						return termSize(fd)
					}
					d.keys <- msg
				} else {
					d.sigs <- syscall.SIGWINCH
				}
				synctest.Wait()
				d.checkNoAction(t)
				if n, err := d.terminal.queued(); n != 0 || err != nil {
					t.Fatalf("after resize back to the painted width: %d queued bytes, %v", n, err)
				}
				d.advance(promptDwell - time.Millisecond)
				d.queue(t, "y")
				if msg := d.read(); msg.err != unix.EAGAIN || len(msg.data) != 0 {
					t.Fatalf("resize back to the painted width left the old prompt armed: %q, %v", msg.data, msg.err)
				}
				advanceAndArm(t, &d.terminal, d.advance)(time.Millisecond)
				d.queue(t, "y")
				if msg := d.read(); msg.err != nil || string(msg.data) != "y" || !d.prompt.promptLive() {
					t.Fatalf("fresh confirmation after dwell: %q, %v, live %v", msg.data, msg.err, d.prompt.promptLive())
				}
			})
		})
	}
}

func TestDeskUnreadPromptDwell(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 8, Col: 80}); err != nil {
		t.Fatal(err)
	}
	ticks := make(chan time.Time)
	terminal := deskTerminal{ticks: ticks}
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	queued := terminal.queued
	terminal.queued = func() (int, error) {
		advance(time.Second) // would exhaust a dwell started before the flush
		return queued()
	}
	updates := make(chan *deskScreen)
	sigs := make(chan os.Signal)
	end := make(chan error)
	done := make(chan error, 1)
	go func() { done <- terminal.loop(tty, sigs, nil, updates, nil, end) }()
	defer func() { close(end); <-done }()
	prompt := lockScreen()
	updates <- prompt
	ticks <- time.Now()
	// No reader at the master: the write has returned, but the operator
	// has not received even the first frame.
	read := func(s string) ([]byte, error) {
		t.Helper()
		if _, err := master.WriteString(s); err != nil {
			t.Fatal(err)
		}
		return terminal.readData(terminal.painted.Load(), make([]byte, 256))
	}
	advance(599 * time.Millisecond)
	for _, input := range []string{"y", "n", "q", "\x1b[200~"} {
		if key, err := read(input); err != unix.EAGAIN || key != nil || !prompt.promptLive() {
			t.Fatalf("input %q at 599ms: key %q, error %v, prompt live %v", input, key, err, prompt.promptLive())
		}
	}
	if _, err := master.WriteString("y"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "queued dwell input", func() bool { n, _ := queued(); return n == 1 })
	advance(time.Millisecond)
	ticks <- time.Now()
	ticks <- time.Now() // the loop has processed the deadline with the reader idle
	if n, err := queued(); err != nil || n != 0 || !prompt.promptLive() {
		t.Fatalf("arming flush: %d bytes remain, %v, prompt live %v", n, err, prompt.promptLive())
	}
	if key, _ := read("y"); key != nil || prompt.promptLive() {
		t.Fatal("paste spanning the dwell acted as a confirmation or failed to cancel")
	}
	updates <- lockScreen()
	ticks <- time.Now()
	if _, err := read("\x1b[201~"); err != unix.EAGAIN {
		t.Fatal("paste terminator acted during dwell")
	}
	advanceAndArm(t, &terminal, advance)(600 * time.Millisecond)
	if key, err := read("y"); string(key) != "y" || err != nil {
		t.Fatalf("fresh confirmation = %q, %v", key, err)
	}
}

func TestDeskPaintAfterStalePoll(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	terminal.keyboard(tty)
	woke, release := make(chan struct{}), make(chan struct{})
	result := make(chan error, 1)
	var first atomic.Bool
	first.Store(true)
	poll := func(fds []unix.PollFd, timeout int) (int, error) {
		n, err := unix.Poll(fds, timeout)
		if n > 0 && first.Swap(false) {
			close(woke)
			<-release
		}
		return n, err
	}
	terminal.pollKeys(t.Context(), poll, func(gen uint64, buf []byte) keyMsg {
		msg := terminal.readKey(gen, buf)
		select {
		case result <- msg.err:
		default:
		}
		return msg
	})
	if _, err := master.WriteString("y"); err != nil {
		t.Fatal(err)
	}
	<-woke
	if err := terminal.publishPaint(inputPrompt{}); err != nil {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-result:
		if err != unix.EAGAIN {
			t.Fatalf("stale poll read = %v", err)
		}
	case <-time.After(time.Second):
		master.WriteString("n") // release a regressed blocking Read for cleanup
		t.Fatal("stale poll blocked reading an empty tty")
	}
	if err := terminal.publishPaint(inputPrompt{}); err != nil {
		t.Fatal(err)
	}
}

func TestDeskVerifiedPaintAcknowledgement(t *testing.T) {
	master, tty := openPty(t)
	newSink(master)
	ticks := make(chan time.Time)
	terminal := deskTerminal{ticks: ticks}
	terminal.keyboard(tty)
	submitting := make(chan uint64, 1)
	var inspecting, observed atomic.Bool
	queued := terminal.queued
	terminal.queued = func() (int, error) {
		if inspecting.Load() {
			observed.Store(true)
			select {
			case <-submitting:
				t.Error("worker released before verified input flush")
			default:
			}
		}
		return queued()
	}
	updates := make(chan *deskScreen)
	sigs := make(chan os.Signal)
	end := make(chan error)
	done := make(chan error, 1)
	go func() { done <- terminal.loop(tty, sigs, nil, updates, nil, end) }()
	defer func() { close(end); <-done }()
	ticks <- time.Now()
	inspecting.Store(true)
	updates <- &deskScreen{submitting: submitting}
	ticks <- time.Now()
	if !observed.Load() {
		t.Fatal("verified screen skipped publication")
	}
	select {
	case <-submitting:
	default:
		t.Fatal("completed verified paint did not release worker")
	}
}

func TestDeskUndrawnPrompt(t *testing.T) {
	for _, size := range []unix.Winsize{{Row: 7, Col: 80}, {Row: 8, Col: 23}, {Row: 7}, {Col: 23}, {Row: 12}, {Col: 100}, {}} {
		master, tty := openPty(t)
		restore, err := makeRaw(tty)
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
		if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &size); err != nil {
			t.Fatal(err)
		}
		rows, cols, _ := termSize(tty.Fd())
		wantRows, wantCols := int(size.Row), int(size.Col)
		if wantRows == 0 {
			wantRows = 24
		}
		if wantCols == 0 {
			wantCols = 80
		}
		if rows != wantRows || cols != wantCols {
			t.Errorf("reported %dx%d: layout %dx%d, want %dx%d", size.Row, size.Col, rows, cols, wantRows, wantCols)
		}
		var terminal deskTerminal
		advance := fakePromptClock(&terminal)
		terminal.keyboard(tty)
		updates := make(chan *deskScreen)
		sigs := make(chan os.Signal)
		end := make(chan error)
		done := make(chan error, 1)
		go func() { done <- terminal.loop(tty, sigs, nil, updates, nil, end) }()
		defer func() { close(end); <-done }()
		prompt := lockScreen()
		updates <- prompt
		sigs <- syscall.SIGWINCH
		terminal.mu.Lock()
		installed := terminal.prompt.generation != nil
		terminal.mu.Unlock()
		liveBefore := prompt.promptLive()
		advance(promptDwell)
		if _, err := master.WriteString("n"); err != nil {
			t.Fatal(err)
		}
		if _, err := terminal.readData(terminal.painted.Load(), make([]byte, 256)); err != nil {
			t.Errorf("%dx%d: ordinary key: %v", size.Row, size.Col, err)
		}
		if installed || liveBefore {
			t.Errorf("%dx%d: generation installed %v, prompt live before key %v, after %v",
				size.Row, size.Col, installed, liveBefore, prompt.promptLive())
		}
	}
}

func TestDeskPaintDrainsPastSnapshot(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	write := func(s string) {
		t.Helper()
		if n, err := master.WriteString(s); n != len(s) || err != nil {
			t.Fatalf("wrote %d of %d bytes: %v", n, len(s), err)
		}
	}
	queued := terminal.queued
	write(strings.Repeat("a", 4095) + "y")
	waitFor(t, "first tty buffer", func() bool { n, _ := queued(); return n == 4095 })

	// After the first empty observation make another byte readable before
	// the check returns. Publication must restart its empty-check count.
	var checks []int
	injected := false
	terminal.queued = func() (int, error) {
		n, err := queued()
		checks = append(checks, n)
		if err == nil && n == 0 && !injected {
			injected = true
			write("n")
			waitFor(t, "input after empty observation", func() bool { n, _ := queued(); return n > 0 })
		}
		return n, err
	}
	if err := terminal.publishPaint(testInputPrompt(t, tty, 80)); err != nil {
		t.Fatal(err)
	}
	n, err := queued()
	if err != nil || n != 0 || len(checks) < 4 || checks[len(checks)-2] != 0 || checks[len(checks)-1] != 0 {
		t.Fatalf("4096 bytes accepted, queue checks %v, residual %d (%v)", checks, n, err)
	}
	advanceAndArm(t, &terminal, advance)(promptDwell)
	write("y")
	key, err := terminal.readData(terminal.painted.Load(), make([]byte, 256))
	if err != nil || string(key) != "y" {
		t.Fatalf("fresh confirmation = %q, %v", key, err)
	}
}

// The tty can become readable before the reader gets the paint lock.
func TestDeskDwellQueuedBeforeReader(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	prompt := testInputPrompt(t, tty, 80)
	if err := terminal.publishPaint(prompt); err != nil {
		t.Fatal(err)
	}
	advance(599 * time.Millisecond)
	terminal.mu.Lock()
	if _, err := master.WriteString("yy"); err != nil {
		terminal.mu.Unlock()
		t.Fatal(err)
	}
	waitFor(t, "both dwell bytes queued", func() bool { n, _ := terminal.queued(); return n == 2 })
	advance(2 * time.Millisecond)
	terminal.mu.Unlock()
	buf := make([]byte, 256)
	key, err := terminal.readData(terminal.painted.Load(), buf[:1])
	if key != nil || err != unix.EAGAIN || prompt.generation.cancelled.Load() {
		t.Fatalf("key queued at 599ms, read at 601ms: %q, %v", key, err)
	}
	if n, err := terminal.queued(); err != nil || n != 0 {
		t.Fatalf("reader armed with %d queued bytes: %v", n, err)
	}
	if _, err := master.WriteString("y"); err != nil {
		t.Fatal(err)
	}
	key, err = terminal.readData(terminal.painted.Load(), buf)
	if string(key) != "y" || err != nil {
		t.Fatalf("fresh key: %q, %v", key, err)
	}
}

func TestDeskKeyClockSamplePrecedesRead(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	fakePromptClock(&terminal)
	terminal.keyboard(tty)
	if err := terminal.publishPaint(testInputPrompt(t, tty, 80)); err != nil {
		t.Fatal(err)
	}
	if _, err := master.WriteString("y"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "queued y", func() bool { n, _ := terminal.queued(); return n == 1 })
	// Model descheduling across Read: the clock crosses the boundary as
	// soon as the kernel has handed the single byte to the reader.
	var samples int
	start := terminal.now()
	terminal.now = func() time.Time {
		samples++
		n, err := terminal.queued()
		if err != nil || n != 1 {
			t.Errorf("key clock sampled with %d bytes still readable: %v", n, err)
			return start.Add(601 * time.Millisecond)
		}
		return start.Add(599 * time.Millisecond)
	}
	key, err := terminal.readData(terminal.painted.Load(), make([]byte, 256))
	if samples != 1 || key != nil || err != unix.EAGAIN {
		t.Fatalf("clock samples %d, boundary key %q, %v", samples, key, err)
	}
}

// hangsUp is a terminal that goes away as soon as it has shown the first screen:
// after that write and before the paint reads the waiting input. What turns the
// screen on goes through WriteString and is not counted.
type hangsUp struct {
	*os.File
	master *os.File
	writes int
}

func (h *hangsUp) Write(b []byte) (int, error) {
	n, err := h.File.Write(b)
	if h.writes++; h.writes == 1 {
		h.master.Close()
	}
	return n, err
}

// A terminal that goes away ends the session without an error, at whatever moment.
func TestDeskHangupDuringPaint(t *testing.T) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	terminal := deskTerminal{ticks: make(chan time.Time)}
	terminal.keyboard(tty)
	out := &hangsUp{File: tty, master: master}
	end := time.AfterFunc(10*time.Second, func() { panic("the session goes on without its terminal") })
	defer end.Stop()
	if err := terminal.loop(out, nil, nil, nil, nil, nil); err != nil || out.writes == 0 {
		t.Errorf("the session ends with %v after %d writes, want no error", err, out.writes)
	}
}

func TestDeskPaintUnderContinuousInput(t *testing.T) {
	master, tty := openPty(t)
	newSink(master)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	if err := unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 8, Col: 80}); err != nil {
		t.Fatal(err)
	}
	ticks := make(chan time.Time)
	terminal := deskTerminal{ticks: ticks}
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	queued := terminal.queued
	var producing atomic.Bool
	started := make(chan struct{}, 1)
	// Refill the real PTY on every empty observation while the producer
	// is enabled. A scheduler gap cannot accidentally end the stream.
	terminal.queued = func() (int, error) {
		n, err := queued()
		if n != 0 || err != nil || !producing.Load() {
			return n, err
		}
		if _, err := master.WriteString("y"); err != nil {
			return 0, err
		}
		if _, err := unix.Poll([]unix.PollFd{{Fd: terminal.fd, Events: unix.POLLIN}}, 1000); err != nil {
			return 0, err
		}
		select {
		case started <- struct{}{}:
		default:
		}
		return queued()
	}
	updates := make(chan *deskScreen)
	sigs := make(chan os.Signal)
	end := make(chan error)
	done := make(chan error, 1)
	keys := make(chan keyMsg)
	actions := make(chan deskKey, 1)
	go func() { done <- terminal.loop(tty, sigs, keys, updates, actions, end) }()
	defer func() { producing.Store(false); close(end); <-done }()
	prompt := lockScreen()
	updates <- prompt
	ticks <- time.Now()
	advanceAndArm(t, &terminal, advance)(promptDwell)
	gen := terminal.painted.Load()
	producing.Store(true)
	incoming := lockScreen()
	updates <- incoming
	<-started
	// The drain limit leaves one byte readable in the old generation.
	msg := terminal.readKey(gen, make([]byte, 1))
	if msg.err != nil || string(msg.data) != "y" || msg.generation != terminal.painted.Load() {
		t.Fatalf("key before publication: %q, %v, generation %d (want %d)", msg.data, msg.err, msg.generation, terminal.painted.Load())
	}
	keys <- msg
	ticks <- time.Now() // dispatch has finished
	select {
	case k := <-actions:
		t.Errorf("unfinished paint dispatched key %q", k.key)
	default:
	}
	if !incoming.generation.cancelled.Load() {
		t.Error("unfinished paint retained the incoming confirmation")
	}
	verified := &deskScreen{submitting: make(chan uint64, 1)}
	updates <- verified
	select {
	case sigs <- syscall.SIGTERM:
	case <-time.After(time.Second):
		t.Fatal("continuous PTY input held the paint lock across shutdown")
	}
	if !prompt.generation.cancelled.Load() {
		t.Error("an unfinished flush retained the outgoing confirmation")
	}
	select {
	case <-verified.submitting:
		t.Error("an unfinished flush acknowledged the verified screen")
	default:
	}
}

func TestDeskRefittedConfirmationDwell(t *testing.T) {
	t.Run("clipped to fit", func(t *testing.T) { testRefittedConfirmationDwell(t, 30) })
	t.Run("fit to fit", func(t *testing.T) { testRefittedConfirmationDwell(t, 80) })
}

func testRefittedConfirmationDwell(t *testing.T, initialCols uint16) {
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	defer restore()
	var terminal deskTerminal
	advance := fakePromptClock(&terminal)
	terminal.keyboard(tty)
	prompt := testInputPrompt(t, tty, initialCols)
	if err := terminal.publishPaint(prompt); err != nil {
		t.Fatal(err)
	}
	advanceAndArm(t, &terminal, advance)(promptDwell)
	resizeDeskPTY(t, tty, 8, 100)
	prompt.cols, prompt.fits = 100, true
	if err := terminal.publishPaint(prompt); err != nil {
		t.Fatal(err)
	}
	read := func(key string) ([]byte, error) {
		t.Helper()
		if _, err := master.WriteString(key); err != nil {
			t.Fatal(err)
		}
		return terminal.readData(terminal.painted.Load(), make([]byte, 256))
	}
	advance(599 * time.Millisecond)
	if key, err := read("y"); key != nil || err != unix.EAGAIN {
		t.Fatalf("newly fitting confirmation accepted early key %q, %v", key, err)
	}
	if _, err := read("n"); err != nil || !prompt.generation.cancelled.Load() {
		t.Fatalf("cancellation of the same generation after refit: %v, cancelled %v", err, prompt.generation.cancelled.Load())
	}
}

func TestDeskQuitAtRefitDeadline(t *testing.T) {
	t.Run("same prompt", func(t *testing.T) { testQuitAtRefitDeadline(t, false, false, false) })
	t.Run("new prompt", func(t *testing.T) { testQuitAtRefitDeadline(t, true, false, false) })
	t.Run("timer first", func(t *testing.T) { testQuitAtRefitDeadline(t, false, true, false) })
	t.Run("timer first after size change", func(t *testing.T) { testQuitAtRefitDeadline(t, false, true, true) })
}

func testQuitAtRefitDeadline(t *testing.T, replacement, timerFirst, crossed bool) {
	synctest.Test(t, func(t *testing.T) {
		master, tty := openPty(t)
		restore, err := makeRaw(tty)
		if err != nil {
			t.Fatal(err)
		}
		defer restore()
		resizeDeskPTY(t, tty, 8, 30)
		var terminal deskTerminal
		advance := fakePromptClock(&terminal)
		terminal.keyboard(tty)
		keys := make(chan keyMsg)
		updates := make(chan *deskScreen)
		sigs := make(chan os.Signal)
		end := make(chan error)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := terminal.loop(tty, sigs, keys, updates, nil, end); err != nil {
				t.Error(err)
			}
		}()
		defer func() { close(end); <-done }()
		prompt := lockScreen()
		updates <- prompt
		synctest.Wait()
		advanceAndArm(t, &terminal, advance)(promptDwell)
		resizeDeskPTY(t, tty, 8, 80)
		sigs <- syscall.SIGWINCH
		synctest.Wait()
		advance(promptDwell)
		gen := terminal.painted.Load()
		if _, err := master.WriteString("q"); err != nil {
			t.Fatal(err)
		}
		if timerFirst {
			if crossed {
				resizeDeskPTY(t, tty, 8, 100)
			}
			fds := []unix.PollFd{{Fd: terminal.fd, Events: unix.POLLIN}}
			if n, err := unix.Poll(fds, 1000); err != nil || n != 1 {
				t.Fatalf("queued quit: poll returned %d, %v", n, err)
			}
			time.Sleep(promptDwell) // fire the loop timer inside synctest
			synctest.Wait()
			if prompt.promptLive() {
				t.Error("the arming drain did not cancel the prompt")
			}
			select {
			case <-done:
			default:
				t.Fatal("the arming drain consumed q but left the desk running")
			}
			return
		}
		// The reader wins the lock at the refit's deadline.
		msg := terminal.readKey(gen, make([]byte, 1))
		if msg.err != nil || string(msg.data) != "q" || prompt.promptLive() {
			t.Fatalf("refit quit: key %q, error %v, prompt live %v", msg.data, msg.err, prompt.promptLive())
		}
		if replacement {
			prompt = lockScreen()
			updates <- prompt
			synctest.Wait()
		}
		keys <- msg
		synctest.Wait()
		select {
		case <-done:
			if replacement {
				t.Fatal("quit from the previous prompt ended the new prompt")
			}
		default:
			if !replacement || !prompt.promptLive() {
				t.Fatalf("after refit quit: desk running, replacement %v, prompt live %v", replacement, prompt.promptLive())
			}
		}
	})
}

// A key read before the worker waits for one is handed over when the worker
// arrives. A resize notice, a new screen or a later key retires it first.
func TestDeskKeyWaitsForWorker(t *testing.T) {
	for _, event := range []string{"worker arrives", "resize notice", "new screen", "later key"} {
		t.Run(event, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				d.actions <- deskKey{key: '!'} // the worker is not receiving yet
				d.queue(t, "y")
				msg := d.read()
				if msg.err != nil || string(msg.data) != "y" {
					t.Fatalf("armed read: %q, %v", msg.data, msg.err)
				}
				d.keys <- msg
				synctest.Wait()
				switch event {
				case "resize notice":
					d.sigs <- syscall.SIGWINCH
				case "new screen":
					d.updates <- lockScreen()
				case "later key":
					// This does not pin deliver = nil: the worker's place is still full.
					d.queue(t, "n")
					d.keys <- d.read()
				}
				synctest.Wait()
				if k := <-d.actions; k.key != '!' {
					t.Fatalf("worker's place held %q", k.key)
				}
				synctest.Wait()
				var got deskKey
				select {
				case got = <-d.actions:
				default:
				}
				switch {
				case event == "worker arrives":
					if got.key != 'y' || got.screen != d.prompt || !d.prompt.promptLive() {
						t.Fatalf("waiting confirmation: key %q, screen %p (want %p), prompt live %v", got.key, got.screen, d.prompt, d.prompt.promptLive())
					}
				case got.key != 0:
					t.Fatalf("retired confirmation reached the worker as %q", got.key)
				case event == "later key" && (got.screen != d.prompt || d.prompt.promptLive()):
					t.Fatalf("cancelling key: screen %p (want %p), prompt live %v", got.screen, d.prompt, d.prompt.promptLive())
				}
			})
		})
	}
}

// A y waits for the worker, and its prompt ends or a signal comes in the instant
// before the worker takes it. The loop then keeps it. A plain key does not
// belong to a prompt, and a cancel has to reach the worker.
func TestDeskHeldKeyRetired(t *testing.T) {
	const none = '!'
	signal := func(sig os.Signal) func(*armedDeskPTY) {
		return func(d *armedDeskPTY) { d.sigs <- sig }
	}
	for name, tc := range map[string]struct {
		plain   bool     // no prompt is open
		resized bool     // the terminal was resized at the prompt before
		keys    []string // one read each
		instant func(*armedDeskPTY)
		want    byte
		resizes uint64
		ends    bool
	}{
		"nothing happens":          {keys: []string{"y"}, instant: func(*armedDeskPTY) {}, want: 'y'},
		"prompt cancelled":         {keys: []string{"y"}, instant: func(d *armedDeskPTY) { d.prompt.generation.cancelled.Store(true) }, want: none},
		"resize pending":           {keys: []string{"y"}, instant: signal(syscall.SIGWINCH), want: none, resizes: 1},
		"hangup pending":           {keys: []string{"y"}, instant: signal(syscall.SIGHUP), want: none, ends: true},
		"plain key, resize":        {plain: true, keys: []string{"L"}, instant: signal(syscall.SIGWINCH), want: 'L', resizes: 1},
		"cancel":                   {keys: []string{"y", "n"}, instant: func(*armedDeskPTY) {}, want: 0},
		"cancel by an arrow key":   {keys: []string{"y", "\x1b[A"}, instant: func(*armedDeskPTY) {}, want: 0},
		"plain key, arrow key":     {plain: true, keys: []string{"L", "\x1b[A"}, instant: func(*armedDeskPTY) {}, want: 'L'},
		"cancel after a resize":    {resized: true, keys: []string{"y", "n"}, instant: func(*armedDeskPTY) {}, want: 0},
		"cancel, a resize pending": {keys: []string{"y", "n"}, instant: signal(syscall.SIGWINCH), want: 0, resizes: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d := newArmedDeskPTY(t)
				screen := d.prompt
				if tc.plain {
					screen = ordinaryScreen()
					d.updates <- screen
					synctest.Wait()
				}
				if tc.resized {
					d.sigs <- syscall.SIGWINCH
					synctest.Wait()
					advanceAndArm(t, &d.terminal, d.advance)(promptDwell)
				}
				d.actions <- deskKey{key: none} // the worker is not receiving yet
				for _, key := range tc.keys {
					d.queue(t, key)
					d.keys <- d.terminal.readKey(d.terminal.painted.Load(), make([]byte, 256))
					synctest.Wait()
				}
				resizes := d.terminal.resize.Load()
				// A repaint begins with a look at the size. The worker gets ready
				// then, so the loop finds both when it comes to its select.
				size := d.terminal.size
				d.terminal.size = func(fd uintptr) (int, int, bool) {
					d.terminal.size = size
					tc.instant(d)
					<-d.actions
					return size(fd)
				}
				d.keys <- keyMsg{} // of no paint: the loop drops it and repaints
				synctest.Wait()
				got := deskKey{screen: screen, key: none}
				select {
				case got = <-d.actions:
				default:
				}
				if got.key != tc.want || got.screen != screen {
					t.Errorf("the worker got %q for its screen: %v, want %q", got.key, got.screen == screen, tc.want)
				}
				if seen := d.terminal.resize.Load() - resizes; seen != tc.resizes {
					t.Errorf("%d resizes counted, want %d", seen, tc.resizes)
				}
				ended := false
				select {
				case <-d.done:
					ended = true
				default:
				}
				if ended != tc.ends {
					t.Errorf("session ended: %v, want %v", ended, tc.ends)
				}
			})
		})
	}
}
