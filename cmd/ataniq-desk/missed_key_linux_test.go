package main

import (
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"
	"ataniq/internal/viewwire"

	"golang.org/x/sys/unix"
)

// The confirming key arrives while the worker reads the directory again. The
// prompt stays, the footer says that the key was not taken, and nothing is sent
// until the key comes again.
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
	f.sees(testRows, missedNote+"   y confirm")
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
	f.sees(testRows, missedNote)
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
}

func (s *ptyScreen) Fd() uintptr { return s.tty.Fd() }

func (s *ptyScreen) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

// missedKeyLoop is a terminal loop without a keyboard reader or a worker. The
// worker is busy unless the test takes a key from actions.
type missedKeyLoop struct {
	t        *testing.T
	terminal deskTerminal
	master   *os.File
	out      *ptyScreen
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
		keys: make(chan keyMsg), updates: updates, actions: actions}
	l.terminal.keyboard(tty)
	end, done := make(chan error), make(chan error, 1)
	go func() { done <- l.terminal.loop(l.out, nil, l.keys, l.updates, l.actions, end) }()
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

func (l *missedKeyLoop) check(when string, note bool) {
	l.t.Helper()
	line := l.line(8)
	if (strings.HasPrefix(line, missedNote) || line == missedPromptNote) != note {
		l.t.Errorf("%s: footer %q, note wanted: %v", when, line, note)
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
				l.check("the j waits", true)
				l.press(l.typed(second, nil))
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
			l.press(l.typed('L', nil))
			l.check("the L waits", true)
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
			l.check("both typed", true)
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
			l.check("the j still waits", true)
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
				l.check("the review waits", true)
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
			l.check("busy worker", true)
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
		},
		// A key that waited for the worker was taken, not missed.
		"taken late": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.check("busy worker", true)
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
		},
		"the prompt ends": func(t *testing.T) {
			s := lockScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('y', s.generation))
			l.check("busy worker", true)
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
			l.check("typed at the result", true)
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
			l.check("fits", true)
			resizeDeskPTY(t, l.out.tty, 8, 40)
			time.Sleep(time.Second) // the next repaint
			synctest.Wait()
			l.check("too narrow", false)
			if !s.promptLive() {
				t.Error("the resize cancelled the prompt")
			}
		},
		"bound key": func(t *testing.T) {
			l := newMissedKeyLoop(t, ordinaryScreen())
			l.press(l.typed('L', nil))
			l.check("offered", true)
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
			}
		},
		"nothing offered": func(t *testing.T) {
			s := ordinaryScreen()
			s.waiting = "refreshing directory"
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('L', nil))
			l.check("waiting", false)
			s = ordinaryScreen()
			s.submitting = make(chan uint64, 1)
			l.show(s)
			l.press(l.typed('L', nil))
			l.check("submitting", false)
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

// checkMissedFooter paints the prompt of s with the note, at the narrowest width
// where the prompt fits and around 60 columns. How to confirm and how to cancel
// are both whole at every width.
func checkMissedFooter(t *testing.T, s *deskScreen) {
	t.Helper()
	frame := *s
	frame.missed = true
	narrowest := len(s.confirmationLine())
	if narrowest == 0 || !s.fits(testRows, narrowest) || s.fits(testRows, narrowest-1) {
		t.Fatalf("%q does not fit first at %d columns", s.confirmationLine(), narrowest)
	}
	for _, cols := range []int{narrowest, 59, 60} {
		want := missedPromptNote
		if cols >= 60 {
			want = missedNote + "   y confirm   any other key cancels"
		}
		if cols < narrowest {
			continue
		}
		if got := strings.TrimSpace(frame.painted(testRows, cols)[testRows-1]); got != want {
			t.Errorf("%q at %d columns: footer %q, want %q", s.confirmationLine(), cols, got, want)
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
		for _, op := range []string{clientapi.OpLeadStop, clientapi.OpBrakeStop, clientapi.OpLeadStart} {
			line := desk.Confirmation{Selection: sel, Op: op}.Line()
			if line != "" && len(line) < len(missedPromptNote) {
				t.Errorf("%q is shorter than the footer %q", line, missedPromptNote)
			}
		}
	}
}

func TestDeskMissedNoteFitsNarrowScreen(t *testing.T) {
	s := viewScreen(t, nil)
	s.missed = true
	if got := s.painted(8, 24)[7]; strings.TrimSpace(got) != missedNote {
		t.Fatalf("footer %q", got)
	}
}
