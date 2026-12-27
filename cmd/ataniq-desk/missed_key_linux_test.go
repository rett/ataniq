package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"

	"golang.org/x/sys/unix"
)

// The confirming key arrives while the worker reads the directory again, and
// waits. The read changes the screen, so the key is dropped. The prompt stays, the
// footer says that the key was missed, and nothing is sent until it comes again.
func TestDeskMissedConfirmation(t *testing.T) {
	f := newControlFixture(t)
	f.ready()
	f.key("b")
	f.sees(testRows, "y confirm")
	paused, resume := f.pauseReply(clientapi.OpHello)
	defer resume()
	select {
	case <-paused:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not pause")
	}
	before := f.requestIndex()
	f.key("y")
	f.sees(testRows, waitsNote+"   y confirm")
	f.sees(testRows-1, "Brake-stop")
	// The dialog note marks the paint of the paused refresh.
	f.mu.Lock()
	f.dialog = true
	f.mu.Unlock()
	resume()
	f.sees(testRows-2, "Waiting on a dialog")
	f.sees(testRows, missedNote+"   y confirm")
	f.checkOperations(before)
	f.key("y")
	waitFor(t, "the confirmed brake-stop", func() bool { return len(f.effects()) != 0 })
	waitFor(t, "a footer without the note", func() bool {
		line := f.line(testRows)
		return strings.Contains(line, "L lock desk") && !strings.Contains(line, missedNote)
	})
	f.checkOperations(before, clientapi.OpBrakeStop)
}

// newSteadyDesk is a desk whose refreshes change nothing until the test does,
// and come often enough to wait for.
func newSteadyDesk(t *testing.T) *controlFixture {
	f := newControlPeer(t)
	f.steady = time.Now()
	f.tuneViews = func(v *Views) { v.refreshEvery = 50 * time.Millisecond }
	f.startTerminal()
	f.ready()
	return f
}

// settle returns when every read that has begun is over, with the screen it
// published, and at least one that began after the call.
func (f *controlFixture) settle() {
	f.t.Helper()
	from := f.requestIndex()
	waitFor(f.t, "three more refreshes", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		hellos := 0
		for _, r := range f.requests[from:] {
			if r.Op == clientapi.OpHello {
				hellos++
			}
		}
		return hellos >= 3
	})
}

// prompts opens the prompt of key. The first refresh after a change publishes
// once more, which would drop the key.
func (f *controlFixture) prompts(key, words string) {
	f.t.Helper()
	f.settle()
	f.key(key)
	f.sees(testRows-1, words)
	f.sees(testRows, "y confirm")
}

// awaitHello returns the reply of the paused hello, not yet sent.
func (f *controlFixture) awaitHello(paused <-chan any) clientapi.ManagedHelloResult {
	f.t.Helper()
	select {
	case reply := <-paused:
		return reply.(clientapi.ManagedHelloResult)
	case <-time.After(5 * time.Second):
		f.t.Fatal("no read began")
	}
	panic("unreachable")
}

// typedInRead holds the next refresh at its hello and types key, which the
// terminal then keeps for the worker.
func (f *controlFixture) typedInRead(key string) (reply clientapi.ManagedHelloResult, before int, resume func()) {
	f.t.Helper()
	f.settle()
	paused, resume := f.pauseReply(clientapi.OpHello)
	f.t.Cleanup(resume)
	reply = f.awaitHello(paused)
	before = f.requestIndex()
	f.key(key)
	f.sees(testRows, waitsNote)
	return reply, before, resume
}

func (f *controlFixture) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// submits checks that op was sent once, for the row on the screen.
func (f *controlFixture) submits(before int, op string) {
	f.t.Helper()
	waitFor(f.t, "the confirmed "+op, func() bool { return len(f.effects()) != 0 })
	f.settle()
	f.checkOperations(before, op)
	req := f.operation(op)
	cmd, err := clientapi.DecodeLeadCommand(op, req.Params)
	if err != nil || req.Target != f.row.Target || cmd.Launch != f.row.Launch.ID() || (cmd.WindowEpoch == 7) != (op != clientapi.OpBrakeStop) || (cmd.Card == startID) != (op == clientapi.OpLeadStart) {
		f.t.Fatalf("submitted %+v for %q, %v", cmd, req.Target, err)
	}
}

// A key typed while the desk reads the directory and status again acts when the
// read changed nothing, and otherwise is dropped with the note. The worker and
// the terminal's loop run together, and the read is held while the key comes.
func TestDeskKeyOverRefresh(t *testing.T) {
	brake := func(f *controlFixture) { f.prompts("b", "Brake-stop tools/lead") }
	stop := func(f *controlFixture) {
		f.settle()
		f.open()
		f.prompts("x", "Stop tools/lead")
	}
	start := func(f *controlFixture) {
		f.settle()
		f.open()
		f.settle()
		f.key("s")
		f.sees(3, "R2D-9XK")
		f.set(func() { f.approved, f.pending = true, "" })
		f.sees(testRows, "s start")
		f.prompts("s", "Start tools/lead")
	}
	cases := map[string]func(*controlFixture){
		"plain key": func(f *controlFixture) {
			_, before, resume := f.typedInRead("v")
			resume()
			f.sees(4, paneText)
			f.settle()
			f.checkOperations(before, viewwire.OpViewOpen)
		},
		"pressed twice": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			f.key("y")
			waitFor(f.t, "the second key read", func() bool {
				f.terminal.mu.Lock()
				defer f.terminal.mu.Unlock()
				n, err := f.terminal.queued()
				return n == 0 && err == nil
			})
			f.sees(testRows, "y confirm")
			resume()
			f.submits(before, clientapi.OpBrakeStop)
		},
		// The next tick is due when the read ends. The key can wait for that read
		// too, or go first.
		"two reads": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			paused, resumeNext := f.pauseReply(clientapi.OpHello)
			f.t.Cleanup(resumeNext)
			resume()
			f.awaitHello(paused)
			resumeNext()
			f.submits(before, clientapi.OpBrakeStop)
		},
		"cancel key": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			f.key("n")
			f.sees(testRows, "b brake-stop")
			resume()
			f.settle()
			f.checkOperations(before)
		},
		"quit key": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			f.key("q")
			waitFor(f.t, "the end of the session", func() bool { return strings.Contains(f.screen.String(), screenOff) })
			resume()
			f.checkOperations(before)
		},
		"resize": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			f.signals <- syscall.SIGWINCH
			f.sees(testRows, missedNote+"   y confirm")
			resume()
			f.settle()
			f.checkOperations(before)
			f.sees(testRows, missedNote+"   y confirm")
			f.key("y")
			f.submits(before, clientapi.OpBrakeStop)
		},
		"another directory": func(f *controlFixture) {
			brake(f)
			_, before, resume := f.typedInRead("y")
			f.set(func() { f.refuseLists = 1 })
			resume()
			f.settle()
			f.sees(testRows, "b brake-stop")
			f.checkOperations(before)
		},
		// The retry replaced the screen, so the desk shows its state again even
		// if that is what the screen before the retry showed.
		"same directory after a retry": func(f *controlFixture) {
			_, before, resume := f.typedInRead("v")
			f.set(func() { f.refuseOp = clientapi.OpDirectoryList })
			paused, resumeNext := f.pauseReply(clientapi.OpHello)
			f.t.Cleanup(resumeNext)
			resume()
			f.awaitHello(paused)
			f.sees(1, "refreshing directory")
			f.set(func() { f.refuseOp = "" })
			resumeNext()
			f.sees(1, "no active control window")
			f.settle()
			f.checkOperations(before)
		},
	}
	for name, tc := range map[string]struct {
		prompt func(*controlFixture)
		op     string
	}{"brake-stop": {brake, clientapi.OpBrakeStop}, "stop": {stop, clientapi.OpLeadStop}, "start": {start, clientapi.OpLeadStart}} {
		cases["unchanged/"+name] = func(f *controlFixture) {
			tc.prompt(f)
			_, before, resume := f.typedInRead("y")
			resume()
			f.submits(before, tc.op)
		}
	}
	// note: the prompt stays, so the note tells the user to press y again.
	for name, tc := range map[string]struct {
		change func(*controlFixture, clientapi.ManagedHelloResult)
		note   bool
	}{
		"epoch": {func(f *controlFixture, _ clientapi.ManagedHelloResult) { f.epoch = 8 }, false},
		"launch": {func(f *controlFixture, _ clientapi.ManagedHelloResult) {
			f.row.Launch = &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("c", 32)}
		}, false},
		"selection": {func(f *controlFixture, _ clientapi.ManagedHelloResult) { f.noRows = true }, false},
		"rows": {func(f *controlFixture, reply clientapi.ManagedHelloResult) {
			reply.Capabilities[addOtherLead(f).Target] = f.otherOps
		}, true},
		"capabilities": {func(f *controlFixture, reply clientapi.ManagedHelloResult) {
			f.omitView = true
			ops := reply.Capabilities[f.row.Target]
			reply.Capabilities[f.row.Target] = slices.DeleteFunc(ops, func(op string) bool { return op == viewwire.OpViewOpen })
		}, true},
	} {
		cases["changed/"+name] = func(f *controlFixture) {
			stop(f)
			reply, before, resume := f.typedInRead("y")
			f.set(func() { tc.change(f, reply) })
			resume()
			f.settle()
			if tc.note {
				f.sees(testRows, missedNote+"   y confirm")
			} else {
				f.sees(testRows, "L lock desk")
				if line := f.line(testRows); strings.Contains(line, missedNote) {
					f.t.Errorf("footer %q without the prompt", line)
				}
			}
			f.checkOperations(before)
		}
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) { test(newSteadyDesk(t)) })
	}
}

// ptyScreen keeps what the terminal loop paints. Its size is that of tty.
type ptyScreen struct {
	sink
	tty *os.File
	// painted gets the footer of each paint before the loop goes on.
	painted func(footer string)
}

func (s *ptyScreen) Fd() uintptr { return s.tty.Fd() }

func (s *ptyScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.painted != nil {
		frame := new(sink)
		frame.buf.Write(p)
		rows, _, _ := termSize(s.Fd())
		s.painted((&controlFixture{screen: frame}).line(rows))
	}
	return s.buf.Write(p)
}

func (s *ptyScreen) onPaint(painted func(footer string)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.painted = painted
}

// missedKeyLoop is a terminal loop without a keyboard reader or a worker. The
// worker is busy unless the test takes a key from actions.
type missedKeyLoop struct {
	t        *testing.T
	terminal deskTerminal
	master   *os.File
	out      *ptyScreen
	sigs     chan os.Signal
	keys     chan keyMsg
	updates  chan *deskScreen
	actions  chan deskKey
}

func newMissedKeyLoop(t *testing.T, s *deskScreen) *missedKeyLoop {
	t.Helper()
	return newMissedKeyLoopOn(t, s, make(chan *deskScreen), make(chan deskKey))
}

func newMissedKeyLoopOn(t *testing.T, s *deskScreen, updates chan *deskScreen, actions chan deskKey) *missedKeyLoop {
	t.Helper()
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	resizeDeskPTY(t, tty, 8, 80)
	l := &missedKeyLoop{t: t, master: master, out: &ptyScreen{tty: tty},
		sigs: make(chan os.Signal, 1), keys: make(chan keyMsg), updates: updates, actions: actions}
	l.terminal.keyboard(tty)
	end, done := make(chan error), make(chan error, 1)
	go func() { done <- l.terminal.loop(l.out, l.sigs, l.keys, l.updates, l.actions, end) }()
	t.Cleanup(func() {
		close(end)
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	l.show(s)
	time.Sleep(promptDwell)
	synctest.Wait()
	return l
}

func (l *missedKeyLoop) show(s *deskScreen) {
	l.updates <- s
	synctest.Wait()
}

// typed is a key read at the painted screen, and at prompt.
func (l *missedKeyLoop) typed(key byte, prompt *confirmationGeneration) keyMsg {
	return keyMsg{generation: l.terminal.painted.Load(), data: []byte{key}, prompt: prompt}
}

func (l *missedKeyLoop) press(k keyMsg) {
	l.keys <- k
	synctest.Wait()
}

// take presses key and lets the worker take it.
func (l *missedKeyLoop) take(key byte) {
	l.t.Helper()
	l.keys <- l.typed(key, nil)
	if k := <-l.actions; k.key != key {
		l.t.Fatalf("the worker took %q, want %q", k.key, key)
	}
	synctest.Wait()
}

// queue leaves key unread in the terminal, for the flush of the next paint.
func (l *missedKeyLoop) queue(key string) {
	l.t.Helper()
	if _, err := l.master.WriteString(key); err != nil {
		l.t.Fatal(err)
	}
	if n, err := unix.Poll([]unix.PollFd{{Fd: l.terminal.fd, Events: unix.POLLIN}}, 1000); n != 1 || err != nil {
		l.t.Fatalf("queued %q: poll returned %d, %v", key, n, err)
	}
}

func (l *missedKeyLoop) line(row int) string {
	return (&controlFixture{screen: &l.out.sink}).line(row)
}

// noteOf is the note in a footer.
func noteOf(footer string) keyNote {
	switch {
	case strings.HasPrefix(footer, missedNote), footer == missedPromptNote, footer == composeMissedNarrow:
		return keyMissed
	case strings.HasPrefix(footer, waitsNote), footer == waitsPromptNote:
		return keyWaits
	}
	return noKeyNote
}

// check looks for the note of a dropped key.
func (l *missedKeyLoop) check(when string, note bool) {
	l.t.Helper()
	if line := l.line(8); (noteOf(line) == keyMissed) != note {
		l.t.Errorf("%s: footer %q, missed note wanted: %v", when, line, note)
	}
}

// waits looks for the note of a key that waits.
func (l *missedKeyLoop) waits(when string, note bool) {
	l.t.Helper()
	if line := l.line(8); (noteOf(line) == keyWaits) != note {
		l.t.Errorf("%s: footer %q, waiting note wanted: %v", when, line, note)
	}
}

// loopOver runs the terminal's loop over the worker w, whose refreshes change
// nothing. The test types the keys, and synctest's clock brings the refreshes.
func (w *controlWorker) loopOver() *missedKeyLoop {
	l := newMissedKeyLoopOn(w.t, w.screen, w.updates, w.keys)
	time.Sleep(5 * time.Second) // the first refresh can still publish
	synctest.Wait()
	return l
}

// holdRead waits for the next refresh and holds it.
func (l *missedKeyLoop) holdRead(f *controlFixture) func() {
	paused, resume := f.pauseReply(clientapi.OpHello)
	l.t.Cleanup(resume)
	<-paused
	synctest.Wait()
	return func() { resume(); synctest.Wait() }
}

// Of two different keys typed during one read the first acts. The second would
// act on the row that the first leaves, so it is dropped with the note.
func TestDeskFirstKeyWaits(t *testing.T) {
	for _, second := range []byte("wx") {
		t.Run("j then "+string(second), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.steady = time.Now()
				addOtherLead(f)
				w := f.worker()
				if second == 'x' {
					w.press('w')
					f.approveWorkerWindow(w)
				}
				l := w.loopOver()
				before := f.requestIndex()
				resume := l.holdRead(f)
				l.press(l.typed('j', nil))
				l.waits("the j waits", true)
				l.press(l.typed(second, nil))
				l.waits("the second key is dropped", true)
				move, resumeMove := f.pauseReply(clientapi.OpHello)
				t.Cleanup(resumeMove)
				resume()
				<-move // the worker took the j and reads the other row
				synctest.Wait()
				l.check("the j is taken", true)
				resumeMove()
				synctest.Wait()
				if line := l.line(2); !strings.HasPrefix(line, "2/2   other/lead") {
					t.Errorf("selection %q, want one move", line)
				}
				if line := l.line(8); strings.Contains(line, "y confirm") {
					t.Errorf("a prompt opened: %q", line)
				}
				// The other row offers w, but no x: its window is not open.
				l.check("after the move", second == 'w')
				time.Sleep(5 * time.Second)
				synctest.Wait()
				l.check("after two more refreshes", second == 'w')
				f.checkOperations(before)
			})
		})
	}
	t.Run("the loop alone", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := ordinaryScreen()
			s.caps["directory"] = append(s.caps["directory"], clientapi.OpWindowClose)
			s.requestID = "request"
			l := newMissedKeyLoop(t, s)
			for _, key := range []byte("LcL") { // the L again keeps the note of the c
				l.press(l.typed(key, nil))
			}
			if k := <-l.actions; k.key != 'L' {
				t.Fatalf("the worker took %q, want the first key", k.key)
			}
			synctest.Wait()
			l.check("the c is lost", true)
			l.take('c')
			l.check("the c is taken", false)
			// A key without a meaning takes no place and leaves no note.
			next := *s
			l.show(&next)
			l.press(l.typed('L', nil))
			l.press(l.typed('z', nil))
			if k := <-l.actions; k.key != 'L' {
				t.Fatalf("the worker took %q, want L", k.key)
			}
			synctest.Wait()
			l.check("nothing is lost", false)
			// It blocks no later key either, also when it came first.
			later := *s
			l.show(&later)
			l.press(l.typed('z', nil))
			l.check("the z waits", false)
			l.waits("the z waits", false)
			l.press(l.typed('L', nil))
			l.waits("the L waits", true)
			if k := <-l.actions; k.key != 'L' || k.screen != &later {
				t.Fatalf("the worker took %q, want L", k.key)
			}
			synctest.Wait()
			l.check("the L is taken", false)
		})
	})
	// The x is dropped behind the j. The read then closes the window, so the new
	// screen retires the j and offers no x: the note is for the j again.
	t.Run("j then x, the window closes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.steady = time.Now()
			addOtherLead(f)
			w := f.worker()
			w.press('w')
			f.approveWorkerWindow(w)
			l := w.loopOver()
			before := f.requestIndex()
			resume := l.holdRead(f)
			l.press(l.typed('j', nil))
			l.press(l.typed('x', nil))
			l.waits("both typed", true)
			f.set(func() { f.epoch = 0 })
			resume()
			if line := l.line(8); strings.Contains(line, "x stop") || !strings.Contains(line, "j/k select") {
				t.Fatalf("the window did not close: %q", line)
			}
			l.check("the j is dropped", true)
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if line := l.line(2); !strings.HasPrefix(line, "1/2   tools/lead") {
				t.Errorf("selection %q: the j acted on a later screen", line)
			}
			f.checkOperations(before)
		})
	})
	// An arrow key decodes to no key. Without a prompt it cancels nothing.
	t.Run("j then an arrow key", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			f.steady = time.Now()
			addOtherLead(f)
			l := f.worker().loopOver()
			resume := l.holdRead(f)
			l.types("j")
			l.types("\x1b[A")
			l.waits("the j still waits", true)
			resume()
			time.Sleep(5 * time.Second)
			synctest.Wait()
			if line := l.line(2); !strings.HasPrefix(line, "2/2   other/lead") {
				t.Errorf("selection %q, want one move", line)
			}
		})
	})
}

// types sends input through the terminal and its reader.
func (l *missedKeyLoop) types(input string) {
	l.t.Helper()
	l.queue(input)
	l.press(l.terminal.readKey(l.terminal.painted.Load(), make([]byte, 256)))
}

// A Ctrl-S on the compose screen waits for a read like any key. If the user
// types on, it is dropped: the review would open under the next letters.
func TestDeskHeldReview(t *testing.T) {
	for name, tc := range map[string]struct{ more, draft string }{
		"nothing more":         {"", "hello"},
		"text":                 {" more", "hello more"},
		"text and another key": {" more\x18", "hello more"},
		"start of a paste":     {"\x1b[200~more", "hellomore"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.steady = time.Now()
				f.sendOffered, f.sendGranted = true, true
				w := f.worker()
				w.press('w')
				f.approveWorkerWindow(w)
				w.press('m')
				compose := w.screen.compose
				l := w.loopOver()
				l.types("hello")
				before := f.requestIndex()
				resume := l.holdRead(f)
				l.types(string(rune(keyReview)))
				l.waits("the review waits", true)
				if tc.more != "" {
					l.types(tc.more)
				}
				resume()
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if opened := strings.Contains(l.line(2), "Review the message"); opened != (tc.more == "") {
					t.Errorf("review open: %v, %q", opened, l.line(2))
				}
				if compose.pasting() {
					if line := l.line(8); line != composePasting {
						t.Errorf("footer %q in an open paste", line)
					}
					l.types("\x1b[201~")
				}
				l.check("after the read", tc.more != "")
				if draft, _, _ := compose.state(); draft.Body() != tc.draft {
					t.Errorf("draft %q, want %q", draft.Body(), tc.draft)
				}
				f.checkOperations(before)
			})
		})
	}
}

// ordinaryScreen offers only L; the prompt of lockScreen is not open.
func ordinaryScreen() *deskScreen {
	s := lockScreen()
	s.confirm.Op, s.generation = "", nil
	return s
}

func TestDeskMissedKeyNote(t *testing.T) {
	for name, test := range map[string]func(*testing.T){
		"confirmation": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			painted := l.terminal.painted.Load()
			l.press(l.typed('y', s.generation))
			l.waits("busy worker", true)
			if !s.promptLive() || l.terminal.painted.Load() != painted || !l.terminal.dwellUntil.IsZero() {
				t.Error("the note changed the prompt")
			}
			// The refresh keeps the prompt. The note stays with it.
			next := *s
			l.show(&next)
			l.check("after the refresh", true)
			l.keys <- l.typed('y', s.generation)
			if k := <-l.actions; k.key != 'y' || k.screen != &next {
				t.Fatalf("second key %q", k.key)
			}
			synctest.Wait()
			l.check("taken", false)
			// The worker acts on it now, so a repeat is not missed.
			l.press(l.typed('y', s.generation))
			l.check("repeat", false)
			l.waits("repeat", false)
		},
		// A key that waited for the worker was taken, not missed.
		"taken late": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.waits("busy worker", true)
			select {
			case k := <-l.actions:
				if k.key != 'y' || k.screen != s {
					t.Fatalf("the worker took %q", k.key)
				}
			default:
				t.Fatal("no key waits for the worker")
			}
			synctest.Wait()
			l.check("taken", false)
			// The worker acts on it now, so a repeat is not missed.
			l.press(l.typed('y', s.generation))
			l.check("repeat", false)
			l.waits("repeat", false)
		},
		// The worker acts on the first key and then shows a new screen, so the
		// second can never act, although the loop still holds it.
		"another key while the worker acts": func(t *testing.T) {
			s := ordinaryScreen()
			s.caps["directory"] = append(s.caps["directory"], clientapi.OpWindowClose)
			s.requestID = "request"
			l := newMissedKeyLoop(t, s)
			l.take('L')
			l.press(l.typed('c', nil))
			l.check("the worker acts on the L", true)
			next := *s
			l.show(&next)
			l.check("the result", true)
			select {
			case k := <-l.actions:
				t.Errorf("the worker got %q", k.key)
			default:
			}
		},
		"the prompt ends": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.waits("busy worker", true)
			l.show(ordinaryScreen())
			l.check("without the prompt", false)
			l.show(lockScreen())
			l.check("another prompt", false)
		},
		"older paint": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			old, early := l.typed('y', s.generation), l.typed('y', nil)
			next := *s
			l.show(&next)
			l.press(early)
			l.check("typed before the prompt", false)
			l.press(old)
			l.check("typed at the prompt", true)
			if !s.promptLive() {
				t.Error("a dropped y cancelled the prompt")
			}
		},
		"flushed": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.queue("y")
			next := *s
			l.show(&next)
			l.check("read by the flush of a paint", true)
		},
		// The second tap of a v arrives when the view of the first is shown.
		// Pressed once more, it would close that view.
		"repeat after the result": func(t *testing.T) {
			s := viewScreen(t, nil)
			l := newMissedKeyLoop(t, s)
			second := l.typed('v', nil)
			l.take('v')
			next := *s
			l.show(&next)
			l.press(second)
			l.check("typed before the result", false)
			l.press(l.typed('v', nil))
			l.waits("typed at the result", true)
		},
		"flushed repeat": func(t *testing.T) {
			s := viewScreen(t, nil)
			l := newMissedKeyLoop(t, s)
			l.take('v')
			l.queue("v")
			next := *s
			l.show(&next)
			l.check("flushed by the paint of the result", false)
			l.queue("v")
			later := *s
			l.show(&later)
			l.check("flushed by a later paint", true)
		},
		"the prompt no longer fits": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.waits("fits", true)
			resizeDeskPTY(t, l.out.tty, 8, 40)
			time.Sleep(time.Second) // the next repaint
			synctest.Wait()
			l.check("too narrow", false)
			l.waits("too narrow", false)
			if !s.promptLive() {
				t.Error("the resize cancelled the prompt")
			}
		},
		"bound key": func(t *testing.T) {
			l := newMissedKeyLoop(t, ordinaryScreen())
			l.press(l.typed('L', nil))
			l.waits("offered", true)
			l.keys <- l.typed('z', nil)
			<-l.actions
			synctest.Wait()
			l.check("the worker took another key", false)
		},
		"key without meaning": func(t *testing.T) {
			l := newMissedKeyLoop(t, ordinaryScreen())
			for _, key := range []byte("yzxjknr") {
				l.press(l.typed(key, nil))
				l.check("dropped "+string(key), false)
				l.waits("dropped "+string(key), false)
			}
		},
		"nothing offered": func(t *testing.T) {
			s := ordinaryScreen()
			s.waiting = "refreshing directory"
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('L', nil))
			l.check("waiting", false)
			l.waits("waiting", false)
			s = ordinaryScreen()
			s.submitting = make(chan uint64, 1)
			l.show(s)
			l.press(l.typed('L', nil))
			l.check("submitting", false)
			l.waits("submitting", false)
		},
		"quit": func(t *testing.T) {
			l := newMissedKeyLoop(t, ordinaryScreen())
			old := l.typed('q', nil)
			l.show(ordinaryScreen())
			l.press(old)
			l.check("typed at an older paint", true)
		},
	} {
		t.Run(name, func(t *testing.T) { synctest.Test(t, test) })
	}
}

// checkMissedFooter paints the prompt of s with each note, at the narrowest width
// where the prompt fits and around the widths where the usual keys fit beside the
// note. How to cancel is whole at every width, and after a missed key so is how to
// confirm.
func checkMissedFooter(t *testing.T, s *deskScreen) {
	t.Helper()
	narrowest := len(s.confirmationLine())
	if narrowest == 0 || !s.fits(testRows, narrowest) || s.fits(testRows, narrowest-1) {
		t.Fatalf("%q does not fit first at %d columns", s.confirmationLine(), narrowest)
	}
	for note, footer := range map[keyNote]struct {
		narrow string
		room   int // columns for the note and the usual keys
	}{keyMissed: {missedPromptNote, 60}, keyWaits: {waitsPromptNote, 46}} {
		frame := *s
		frame.missed = note
		for _, cols := range []int{narrowest, footer.room - 1, footer.room} {
			want := footer.narrow
			if cols >= footer.room {
				want = note.words() + "   y confirm   any other key cancels"
			}
			if cols < narrowest {
				continue
			}
			if got := strings.TrimSpace(frame.painted(testRows, cols)[testRows-1]); got != want {
				t.Errorf("%q at %d columns: footer %q, want %q", s.confirmationLine(), cols, got, want)
			}
		}
	}
}

// TestDeskConfirmationsFitSixtyColumns does the same for the lead commands.
func TestDeskMissedNoteKeepsCancel(t *testing.T) {
	s := lockScreen()
	checkMissedFooter(t, s)
	s.requestID = "request"
	s.caps["directory"] = append(s.caps["directory"], clientapi.OpWindowClose)
	s.confirm.Op = clientapi.OpWindowClose
	checkMissedFooter(t, s)
	// No role or launch makes a line that fits where the footer does not.
	launch := "launch/1/" + strings.Repeat("a", 32)
	for _, sel := range []desk.Selection{
		{Role: "a", Launch: launch, Epoch: 1, Count: 1, CardID: "card"},
		{Role: "a", Epoch: 1, Count: -1, CardID: "card"},
	} {
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpBrakeStop, clientapi.OpLeadStart, clientapi.OpLeadInterrupt} {
			line := desk.Confirmation{Selection: sel, Op: op}.Line()
			if line != "" && len(line) < len(missedPromptNote) {
				t.Errorf("%q is shorter than the footer %q", line, missedPromptNote)
			}
		}
	}
}

func TestDeskMissedNoteFitsNarrowScreen(t *testing.T) {
	s := viewScreen(t, nil)
	s.missed = keyMissed
	if got := s.painted(8, 24)[7]; strings.TrimSpace(got) != missedNote {
		t.Fatalf("footer %q", got)
	}
}

// narrowPrompt is the confirmation of a stop with the shortest line a role gives.
// It fits below 46 columns, where neither note fits beside the prompt's keys.
func narrowPrompt() *deskScreen {
	launch := &clientapi.DirectoryLaunch{Epoch: 1, Intent: strings.Repeat("a", 32)}
	one := 1
	s := new(deskScreen)
	s.rows = []clientapi.DirectoryRow{{Target: "a", LeadRole: "a", Launch: launch}}
	s.caps = clientapi.TargetCapabilities{"a": {clientapi.OpWindowStopStatus, clientapi.OpLeadStop}}
	s.status = statusRead{Outcome: notOffered, Target: "a", Launch: launch.ID()}
	s.root = clientapi.DeskStopStatus{Version: 1, Target: "a", Launch: launch.ID(), Epoch: 1, Coordinators: &one, ExpiresAt: time.Now().Add(time.Hour)}
	s.confirm = desk.Confirmation{Selection: s.selectionFor(clientapi.OpLeadStop), Op: clientapi.OpLeadStop}
	s.generation = new(confirmationGeneration)
	return s
}

// Each note on the main screen, at a prompt and on the compose screen. The note is
// whole at every width.
func TestDeskNoteWidths(t *testing.T) {
	for _, s := range []string{waitsNote, waitsPromptNote, composeWaitsNarrow, missedNote, composeMissedNarrow} {
		if len(s) > 24 {
			t.Errorf("%q does not fit on 24 columns", s)
		}
	}
	if len(waitsPromptNote) > len(missedPromptNote) {
		t.Errorf("%q is longer than %q", waitsPromptNote, missedPromptNote)
	}
	compose := ordinaryScreen()
	compose.compose = newComposeSession(desk.Draft{})
	const keys = "   y confirm   any other key cancels"
	for name, tc := range map[string]struct {
		s     *deskScreen
		wants map[int][2]string // the footer with keyMissed and with keyWaits
	}{
		"main": {ordinaryScreen(), map[int][2]string{
			24: {missedNote, waitsNote + "   q quit"},
			40: {missedNote + "   q quit", waitsNote + "   q quit  L lock desk"},
			45: {missedNote + "   q quit", waitsNote + "   q quit  L lock desk"},
			46: {missedNote + "   q quit  L lock desk", waitsNote + "   q quit  L lock desk"},
			80: {missedNote + "   q quit  L lock desk", waitsNote + "   q quit  L lock desk"},
		}},
		"prompt": {narrowPrompt(), map[int][2]string{
			45: {missedPromptNote, waitsPromptNote},
			80: {missedNote + keys, waitsNote + keys},
		}},
		"compose": {compose, map[int][2]string{
			24: {composeMissedNarrow, composeWaitsNarrow},
			40: {composeMissedNarrow, waitsNote + "   " + composeHelpShort},
			45: {missedNote + "   " + composeHelpNarrow, waitsNote + "   " + composeHelpShort},
			80: {missedNote + "   " + composeHelp, waitsNote + "   " + composeHelp},
		}},
	} {
		for cols, want := range tc.wants {
			if tc.s.promptLive() && !tc.s.fits(8, cols) {
				t.Errorf("the prompt %q does not fit on %d columns", tc.s.confirmationLine(), cols)
			}
			for i, note := range []keyNote{keyMissed, keyWaits} {
				frame := *tc.s
				frame.missed = note
				if got := frame.painted(8, cols)[7]; got != want[i] {
					t.Errorf("%s at %d columns: footer %q, want %q", name, cols, got, want[i])
				}
			}
		}
	}
	// No prompt fits on 40 columns. A key that waited there is retired, and the
	// footer has no note, only the way on.
	for _, cols := range []uint16{24, 40} {
		synctest.Test(t, func(t *testing.T) {
			s := narrowPrompt()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.waits("fits", true)
			resizeDeskPTY(t, l.out.tty, 8, cols)
			time.Sleep(time.Second)
			synctest.Wait()
			if want := "Enlarge terminal to confirm"[:min(cols, 27)]; l.line(8) != want {
				t.Errorf("%d columns: footer %q, want %q", cols, l.line(8), want)
			}
		})
	}
}

// notes keeps the note of each paint from now on, without repeats.
func (l *missedKeyLoop) notes() *[]keyNote {
	seen := new([]keyNote)
	l.out.onPaint(func(footer string) {
		if note := noteOf(footer); len(*seen) == 0 || (*seen)[len(*seen)-1] != note {
			*seen = append(*seen, note)
		}
	})
	return seen
}

// While the worker is held in a read, a key that can still act waits, and no
// paint says that a key was missed.
func TestDeskKeyWaitsNote(t *testing.T) {
	for name, tc := range map[string]struct {
		open   string // the key that opens the prompt, if any
		keys   []string
		change func(*controlFixture)
		during []keyNote // while the read is held
		after  []keyNote // once it has ended, in order
		ops    []string
		footer string // in the end
	}{
		"unchanged": {open: "b", keys: []string{"y"}, during: []keyNote{keyWaits}, after: []keyNote{noKeyNote},
			ops: []string{clientapi.OpBrakeStop}},
		"the same key twice": {open: "b", keys: []string{"y", "y"}, during: []keyNote{keyWaits}, after: []keyNote{noKeyNote},
			ops: []string{clientapi.OpBrakeStop}},
		"changed, the prompt stays": {open: "b", keys: []string{"y"}, change: func(f *controlFixture) { f.dialog = true },
			during: []keyNote{keyWaits}, after: []keyNote{keyMissed}, footer: missedNote + "   y confirm   any other key cancels"},
		"changed, the prompt ends": {open: "b", keys: []string{"y"}, change: func(f *controlFixture) { f.noRows = true },
			during: []keyNote{keyWaits}, after: []keyNote{noKeyNote}},
		"cancelled":                 {open: "b", keys: []string{"y", "n"}, during: []keyNote{keyWaits, noKeyNote}},
		"cancelled by an arrow key": {open: "b", keys: []string{"y", "\x1b[A"}, during: []keyNote{keyWaits, noKeyNote}},
		"j, then w": {keys: []string{"j", "w"}, during: []keyNote{keyWaits}, after: []keyNote{keyMissed},
			footer: missedNote + "   j/k select │ w request window │ q quit"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.steady = time.Now()
				addOtherLead(f)
				l := f.worker().loopOver()
				if tc.open != "" {
					l.types(tc.open)
					time.Sleep(5 * time.Second)
					synctest.Wait()
					if !strings.HasPrefix(l.line(8), "y confirm") {
						t.Fatalf("no prompt: %q", l.line(8))
					}
				}
				before := f.requestIndex()
				resume := l.holdRead(f)
				seen := l.notes()
				for _, key := range tc.keys {
					l.types(key)
				}
				time.Sleep(3 * time.Second) // three more repaints
				synctest.Wait()
				if !slices.Equal(*seen, tc.during) {
					t.Errorf("notes during the read %v, want %v", *seen, tc.during)
				}
				f.checkOperations(before)
				if tc.change != nil {
					f.set(func() { tc.change(f) })
				}
				resume()
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if got, want := *seen, append(slices.Clone(tc.during), tc.after...); !slices.Equal(got, want) {
					t.Errorf("notes %v, want %v", got, want)
				}
				if line := l.line(8); !strings.HasPrefix(line, tc.footer) {
					t.Errorf("footer %q, want %q", line, tc.footer)
				}
				f.checkOperations(before, tc.ops...)
			})
		})
	}
}

// A key typed while the worker acts on an earlier one is dropped. The footer says
// so at once, but not for the same key again.
func TestDeskKeyWhileWorkerActs(t *testing.T) {
	for key, note := range map[string]keyNote{"w": keyMissed, "j": noKeyNote} {
		t.Run("j then "+key, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				f.steady = time.Now()
				addOtherLead(f)
				l := f.worker().loopOver()
				before := f.requestIndex()
				paused, resume := f.pauseReply(clientapi.OpHello)
				t.Cleanup(resume)
				l.types("j")
				<-paused // the worker took the j and reads the other row
				synctest.Wait()
				seen := l.notes()
				l.types(key)
				time.Sleep(2 * time.Second) // more repaints
				synctest.Wait()
				if want := []keyNote{note}; !slices.Equal(*seen, want) {
					t.Errorf("notes while the worker acts %v, want %v", *seen, want)
				}
				resume()
				time.Sleep(5 * time.Second)
				synctest.Wait()
				if line := l.line(2); !strings.HasPrefix(line, "2/2   other/lead") {
					t.Errorf("selection %q, want one move", line)
				}
				if want := []keyNote{note}; !slices.Equal(*seen, want) {
					t.Errorf("notes %v, want %v", *seen, want)
				}
				f.checkOperations(before)
			})
		})
	}
}

// A key is retired while the loop writes a paint that says that it waits, and the
// worker gets ready in the same instant. The key does not reach it.
func TestDeskKeyRetiredDuringPaint(t *testing.T) {
	composing := ordinaryScreen()
	composing.compose = newComposeSession(desk.Draft{})
	for name, tc := range map[string]struct {
		s      *deskScreen
		key    byte
		change func(*deskScreen)
	}{
		"prompt cancelled": {lockScreen(), 'y', func(s *deskScreen) { s.generation.cancelled.Store(true) }},
		"changed draft":    {composing, keyReview, func(s *deskScreen) { s.compose.input([]byte("more")) }},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := newMissedKeyLoop(t, tc.s)
				l.press(l.typed(tc.key, tc.s.generation))
				l.waits("typed", true)
				free, stop := make(chan struct{}), make(chan struct{})
				defer close(stop)
				got := make(chan byte, 1)
				go func() {
					select {
					case <-free:
					case <-stop:
						return
					}
					select {
					case k := <-l.actions:
						got <- k.key
					case <-stop:
					}
				}()
				l.out.onPaint(func(footer string) {
					l.out.painted = nil // this paint only
					if noteOf(footer) != keyWaits {
						t.Errorf("footer %q before the change", footer)
					}
					tc.change(tc.s)
					close(free)
				})
				l.press(keyMsg{}) // of no paint: the loop drops it and repaints
				time.Sleep(2 * time.Second)
				synctest.Wait()
				select {
				case k := <-got:
					t.Errorf("the worker got %q", k)
				default:
				}
			})
		})
	}
}

// The worker is busy while a key waits, and gets ready at the first paint that says
// that a key was missed. No key typed before that paint reaches it, and the same
// key typed afterwards does.
func TestDeskMissedNoteMeansNoKeyActs(t *testing.T) {
	composing := func() *deskScreen {
		s := ordinaryScreen()
		s.compose = newComposeSession(desk.Draft{})
		return s
	}
	repaint := func(l *missedKeyLoop) { l.press(keyMsg{}) } // of no paint: the loop drops it
	// beforePaint runs do as the next repaint begins, ahead of its look at the size.
	beforePaint := func(l *missedKeyLoop, do func()) {
		size := l.terminal.size
		l.terminal.size = func(fd uintptr) (int, int, bool) {
			l.terminal.size = size
			do()
			return size(fd)
		}
		repaint(l)
	}
	for name, tc := range map[string]struct {
		screen func() *deskScreen
		key    byte
		retire func(*missedKeyLoop, *deskScreen)
		again  byte // key, unless its prompt ended
	}{
		"new screen": {ordinaryScreen, 'L', func(l *missedKeyLoop, s *deskScreen) {
			next := *s
			l.show(&next)
		}, 'L'},
		"new screen, the prompt stays": {lockScreen, 'y', func(l *missedKeyLoop, s *deskScreen) {
			next := *s
			l.show(&next)
		}, 'y'},
		// No y is missed without its prompt. The note is for an L that was typed
		// before the prompt ended.
		"ended prompt": {lockScreen, 'y', func(l *missedKeyLoop, s *deskScreen) {
			old := l.typed('L', nil)
			s.generation.cancelled.Store(true)
			repaint(l)
			l.press(old)
		}, 'L'},
		"new screen without the prompt": {lockScreen, 'y', func(l *missedKeyLoop, _ *deskScreen) {
			old := l.typed('L', nil)
			l.show(ordinaryScreen())
			l.press(old)
		}, 'L'},
		"resize": {lockScreen, 'y', func(l *missedKeyLoop, _ *deskScreen) {
			resizeDeskPTY(l.t, l.out.tty, 8, 100)
			repaint(l)
		}, 'y'},
		"resize notice": {lockScreen, 'y', func(l *missedKeyLoop, _ *deskScreen) {
			l.sigs <- syscall.SIGWINCH
			synctest.Wait()
		}, 'y'},
		"resize notice just before a paint": {lockScreen, 'y', func(l *missedKeyLoop, _ *deskScreen) {
			beforePaint(l, func() { l.sigs <- syscall.SIGWINCH })
		}, 'y'},
		"changed draft": {composing, keyReview, func(l *missedKeyLoop, _ *deskScreen) { l.types("more") }, keyReview},
		// The text is in the draft, and its message has not reached the loop.
		"changed draft just before a paint": {composing, keyReview, func(l *missedKeyLoop, s *deskScreen) {
			beforePaint(l, func() { s.compose.input([]byte("more")) })
		}, keyReview},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := tc.screen()
				l := newMissedKeyLoop(t, s)
				var mu sync.Mutex
				var order []string // paints and actions
				add := func(event string) {
					mu.Lock()
					defer mu.Unlock()
					order = append(order, event)
				}
				free, stop := make(chan struct{}), make(chan struct{})
				ready := sync.OnceFunc(func() { close(free) })
				defer close(stop)
				go func() {
					select {
					case <-free:
					case <-stop:
						return
					}
					for {
						select {
						case k := <-l.actions:
							add(fmt.Sprintf("action %q", k.key))
						case <-stop:
							return
						}
					}
				}()
				l.out.onPaint(func(footer string) {
					add("paint " + footer)
					if noteOf(footer) == keyMissed {
						ready()
					}
				})
				l.press(l.typed(tc.key, s.generation))
				l.waits("typed", true)
				tc.retire(l, s)
				time.Sleep(2 * time.Second) // more repaints
				synctest.Wait()
				mu.Lock()
				missed := slices.ContainsFunc(order, func(e string) bool { return noteOf(strings.TrimPrefix(e, "paint ")) == keyMissed })
				acted := slices.ContainsFunc(order, func(e string) bool { return strings.HasPrefix(e, "action") })
				mu.Unlock()
				if !missed || acted {
					t.Fatalf("missed note %v, action %v, in this order: %q", missed, acted, order)
				}
				l.press(l.typed(tc.again, l.terminal.prompt.generation))
				mu.Lock()
				defer mu.Unlock()
				if !slices.Contains(order, fmt.Sprintf("action %q", tc.again)) {
					t.Errorf("the key typed again did not act: %q", order)
				}
			})
		})
	}
}
