package main

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// playbackScreen is the ordinary screen with a recording open.
func playbackScreen() *deskScreen {
	s := ordinaryScreen()
	s.play = shownPlayback(frameDisplay())
	return s
}

// given are the keys that wait for the player's goroutine, which p does not have.
func (p *playback) given() []byte {
	var keys []byte
	for {
		select {
		case k := <-p.keys:
			keys = append(keys, k)
		default:
			return keys
		}
	}
}

// playbackQuits are the quit keys of every screen but the compose screen.
var playbackQuits = []byte{'q', 3, 4}

// This is the first of the two layers that keep keys from a lead while a
// recording is shown. The worker here is none: it takes whatever it is given.
func TestPlaybackLoopKeys(t *testing.T) {
	// workerOf takes every action until the test ends, and gives those since the
	// last call.
	workerOf := func(l *missedKeyLoop) func() []byte {
		var mu sync.Mutex
		var got []byte
		stop := make(chan struct{})
		l.t.Cleanup(func() { close(stop) })
		go func() {
			for {
				select {
				case k := <-l.actions:
					mu.Lock()
					got = append(got, k.key)
					mu.Unlock()
				case <-stop:
					return
				}
			}
		}()
		return func() []byte {
			synctest.Wait()
			mu.Lock()
			defer mu.Unlock()
			keys := got
			got = nil
			return keys
		}
	}
	for name, test := range map[string]func(*testing.T){
		"one byte": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			worker := workerOf(l)
			for b := range 256 {
				key := byte(b)
				if slices.Contains(playbackQuits, key) {
					continue
				}
				l.press(l.typed(key, nil))
				var toWorker, toPlayer []byte
				switch {
				case key == 'p':
					toWorker = []byte{key}
				case playKey(key):
					toPlayer = []byte{key}
				}
				if got := worker(); !bytes.Equal(got, toWorker) {
					t.Errorf("after %q the worker got %q, want %q", key, got, toWorker)
				}
				if got := s.play.given(); !bytes.Equal(got, toPlayer) {
					t.Errorf("after %q the player got %q, want %q", key, got, toPlayer)
				}
			}
		},
		"several bytes": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			worker := workerOf(l)
			for _, read := range []string{"\x1b[A", "\x1b[200~]p x\x1b[201~", "pp", "  ", "é"} {
				l.types(read)
				if w, p := worker(), s.play.given(); len(w)+len(p) != 0 {
					t.Errorf("after the read %q the worker got %q and the player %q", read, w, p)
				}
			}
			// The same path gives single keys on.
			l.types("]")
			l.types("p")
			if w, p := worker(), s.play.given(); string(w) != "p" || string(p) != "]" {
				t.Errorf("the worker got %q and the player %q", w, p)
			}
			// Without a recording the worker gets the key 0 of such a read.
			l.show(ordinaryScreen())
			l.types("\x1b[A")
			if got := worker(); !bytes.Equal(got, []byte{0}) {
				t.Errorf("on the ordinary screen the worker got %q", got)
			}
		},
		"an older paint": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			worker := workerOf(l)
			space, p := l.typed(' ', nil), l.typed('p', nil)
			next := *s
			l.show(&next)
			l.press(space)
			l.check("a dropped key of the player", true)
			l.press(l.typed(' ', nil))
			l.check("the player took the key", false)
			if got := s.play.given(); string(got) != " " {
				t.Errorf("the player got %q, want the second key alone", got)
			}
			l.press(p)
			l.check("a dropped p", true)
			if got := worker(); len(got) != 0 {
				t.Errorf("the worker got %q of an older paint", got)
			}
			l.press(l.typed('p', nil))
			l.check("the worker took the p", false)
			if got := worker(); string(got) != "p" {
				t.Errorf("the worker got %q", got)
			}
		},
		"a key of the ordinary screen": func(t *testing.T) {
			l := newMissedKeyLoop(t, ordinaryScreen())
			worker := workerOf(l)
			lock := l.typed('L', nil)
			s := playbackScreen()
			l.show(s)
			l.press(lock)
			l.check("it means nothing here", false)
			if w, p := worker(), s.play.given(); len(w)+len(p) != 0 {
				t.Errorf("the worker got %q and the player %q", w, p)
			}
		},
		"too small": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			worker := workerOf(l)
			for _, size := range [][2]uint16{{7, 80}, {8, 23}} {
				resizeDeskPTY(t, l.out.tty, size[0], size[1])
				time.Sleep(time.Second) // the next repaint
				for _, key := range []byte(" ]p") {
					l.press(l.typed(key, nil))
				}
				if w, p := worker(), s.play.given(); len(w)+len(p) != 0 {
					t.Errorf("at %v the worker got %q and the player %q", size, w, p)
				}
			}
		},
		// No worker takes a key until the end.
		"while a p waits": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('p', nil))
			l.waits("the worker is busy", true)
			for _, key := range []byte("]x+L") {
				l.press(l.typed(key, nil))
				l.waits("after "+string(key), true)
			}
			l.types("\x1b[A")
			l.waits("after an arrow key", true)
			if got := s.play.given(); string(got) != "]+" {
				t.Errorf("the player got %q", got)
			}
			select {
			case k := <-l.actions:
				if k.key != 'p' || k.screen != s {
					t.Errorf("the worker took %q", k.key)
				}
			default:
				t.Error("no p waits for the worker")
			}
			if got := workerOf(l)(); len(got) != 0 {
				t.Errorf("the worker got %q after the p", got)
			}
			l.waits("the p is taken", false)
		},
		// The keys for the player do not take the note of the p that waits.
		"a waiting p is dropped": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			l.press(l.typed('p', nil))
			l.press(l.typed(']', nil))
			l.waits("after a key for the player", true)
			next := *s
			l.show(&next)
			l.check("after a new screen with the same recording", true)
			if got := workerOf(l)(); len(got) != 0 {
				t.Errorf("the worker got %q", got)
			}
			if got := s.play.given(); string(got) != "]" {
				t.Errorf("the player got %q", got)
			}
			// With no key waiting, a key for the player ends the note.
			l.press(l.typed(']', nil))
			l.check("after another key for the player", false)
		},
		// The player's news make the loop paint, and those of a closed recording
		// do not.
		"news": func(t *testing.T) {
			s := playbackScreen()
			l := newMissedKeyLoop(t, s)
			paints := 0
			l.out.onPaint(func(string) { paints++ })
			s.play.notify()
			synctest.Wait()
			if paints != 1 {
				t.Errorf("%d paints for a change of the display", paints)
			}
			l.show(ordinaryScreen())
			paints = 0
			s.play.notify()
			synctest.Wait()
			if paints != 0 {
				t.Errorf("%d paints for a recording that is closed", paints)
			}
			l.out.onPaint(nil)
		},
	} {
		t.Run(name, func(t *testing.T) { synctest.Test(t, test) })
	}
	for _, key := range playbackQuits {
		t.Run("quit", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := playbackScreen()
				l := newMissedKeyLoop(t, s)
				worker := workerOf(l)
				l.press(l.typed(key, nil))
				if !strings.HasSuffix(l.out.String(), screenOff) {
					t.Errorf("%q did not end the session", key)
				}
				if w, p := worker(), s.play.given(); len(w)+len(p) != 0 {
					t.Errorf("after %q the worker got %q and the player %q", key, w, p)
				}
			})
		})
	}
}

func TestPlaybackWants(t *testing.T) {
	s := playbackScreen()
	for b := range 256 {
		key := byte(b)
		want := key == 'p' || playKey(key) || slices.Contains(playbackQuits, key)
		if got := s.wants(missedKey{key: key}, time.Now()); got != want {
			t.Errorf("%q wanted: %v, want %v", key, got, want)
		}
	}
	for _, key := range []byte(" []{}()+-pq\x03\x04") {
		if !s.wants(missedKey{key: key}, time.Now()) {
			t.Errorf("%q is a key of a recording", key)
		}
	}
}

// A key of the player that is typed just after the recording closed means
// nothing on the ordinary screen.
func TestPlaybackKeysAreNotDeskKeys(t *testing.T) {
	desk := []byte("nrjkvyp")
	desk = append(desk, playbackQuits...)
	for _, b := range bindings {
		desk = append(desk, b.key)
	}
	n := 0
	for b := range 256 {
		if !playKey(byte(b)) {
			continue
		}
		n++
		if slices.Contains(desk, byte(b)) {
			t.Errorf("%q is also a key of the ordinary screen", byte(b))
		}
	}
	if n != 9 {
		t.Errorf("the player has %d keys", n)
	}
}
