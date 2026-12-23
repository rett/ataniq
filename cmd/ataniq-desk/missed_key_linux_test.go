package main

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/leadctl/desk"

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
	master, tty := openPty(t)
	restore, err := makeRaw(tty)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
	resizeDeskPTY(t, tty, 8, 80)
	l := &missedKeyLoop{t: t, master: master, out: &ptyScreen{tty: tty},
		keys: make(chan keyMsg), updates: make(chan *deskScreen), actions: make(chan deskKey)}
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

func (l *missedKeyLoop) check(when string, note bool) {
	l.t.Helper()
	line := (&controlFixture{screen: &l.out.sink}).line(8)
	if (strings.HasPrefix(line, missedNote) || line == missedPromptNote) != note {
		l.t.Errorf("%s: footer %q, note wanted: %v", when, line, note)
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
