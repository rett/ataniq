package main

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"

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

func (l *missedKeyLoop) check(when string, note bool) {
	l.t.Helper()
	line := (&controlFixture{screen: &l.out.sink}).line(8)
	if strings.HasPrefix(line, missedNote) != note {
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
			if _, err := l.master.WriteString("y"); err != nil {
				t.Fatal(err)
			}
			if n, err := unix.Poll([]unix.PollFd{{Fd: l.terminal.fd, Events: unix.POLLIN}}, 1000); n != 1 || err != nil {
				t.Fatalf("queued y: poll returned %d, %v", n, err)
			}
			next := *s
			l.show(&next)
			l.check("read by the flush of a paint", true)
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

func TestDeskMissedNoteFitsNarrowScreen(t *testing.T) {
	s := viewScreen(t, nil)
	s.missed = true
	if got := s.painted(8, 24)[7]; strings.TrimSpace(got) != missedNote {
		t.Fatalf("footer %q", got)
	}
}
