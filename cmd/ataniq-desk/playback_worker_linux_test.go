package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"
)

func init() {
	// A renderer that shows the first size it was given, whatever comes later.
	childModes["first-size"] = func() int {
		grid := &deskgrid.Grid{}
		for {
			frame, err := deskgrid.ReadFrame(os.Stdin)
			if err == io.EOF {
				return 0
			}
			if err != nil {
				return 1
			}
			if frame.Kind == deskgrid.KindResize && len(grid.Rows) == 0 {
				rows, cols, err := deskgrid.ParseResize(frame.Payload)
				if err != nil {
					return 1
				}
				grid = playerGrid(fmt.Sprintf("first size %dx%d", rows, cols))
			}
			if deskgrid.EncodeGrid(os.Stdout, grid) != nil {
				return 1
			}
		}
	}
}

// playbackDesk is a desk whose daemon has one lead, and a folder with a made-up
// recording of that lead's launch.
type playbackDesk struct {
	*controlFixture
	rig *playerRig
}

func newPlaybackDesk(t *testing.T) *playbackDesk {
	t.Helper()
	d := &playbackDesk{newControlPeer(t), newPlayerRig(t)}
	if d.row.Target != d.rig.row.Target || d.row.Launch.ID() != d.rig.launch.ID() {
		t.Fatal("the recording is of another lead or launch than the desk's row")
	}
	d.rig.short(d.rig.wireLaunch(), d.rig.now.Add(-time.Hour), "made-up")
	d.steady = time.Now()
	d.tuneViews = func(v *Views) {
		v.recordings = d.rig.src
		v.args = []string{"first-size"}
	}
	return d
}

// worker starts the worker and waits for the row's recording state, whose
// answer publishes a screen of its own. After it a read that changes nothing
// publishes none.
func (d *playbackDesk) worker() *controlWorker {
	d.t.Helper()
	w := d.controlFixture.worker()
	d.settled(w)
	return w
}

func (d *playbackDesk) settled(w *controlWorker) {
	d.t.Helper()
	if d.views.recordings != nil {
		w.waitRecording(d.t, recordedAt(d.rig.now.Add(-time.Hour+time.Second)))
	}
}

// plays opens the recording with p and waits for its screen.
func (d *playbackDesk) plays(w *controlWorker, rows, cols int) *playback {
	d.t.Helper()
	w.pressAt('p', rows, cols)
	p := w.screen.play
	if p == nil {
		d.t.Fatalf("p opened no recording: %q", w.screen.note)
	}
	waitFor(d.t, "the screen of the recording", func() bool { return p.display(time.Now()).grid != nil })
	return p
}

// between makes a change of the daemon's world while the last reply of a periodic
// read is held, so that no read mixes two worlds.
func (d *playbackDesk) between(w *controlWorker, change func()) {
	d.t.Helper()
	paused, resume := d.pauseReply(clientapi.OpWindowStatus)
	defer resume()
	for {
		select {
		case <-paused:
			d.set(change)
			return
		case w.screen = <-w.updates:
		case <-time.After(5 * time.Second):
			d.t.Fatal("no read began")
		}
	}
}

// closed checks that p was closed and that its goroutine ends.
func (d *playbackDesk) closed(p *playback) {
	d.t.Helper()
	if !p.isClosed() {
		d.t.Error("the recording is not closed")
	}
	d.rig.waitIdle()
}

// quiet waits until n periodic reads have begun in a row without a published
// screen, and gives how many screens came before.
func (d *playbackDesk) quiet(w *controlWorker, n int) (published int) {
	d.t.Helper()
	hellos := func() int {
		d.mu.Lock()
		defer d.mu.Unlock()
		n := 0
		for _, r := range d.requests {
			if r.Op == clientapi.OpHello {
				n++
			}
		}
		return n
	}
	from := hellos()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		select {
		case w.screen = <-w.updates:
			published++
			from = hellos()
		case <-time.After(5 * time.Millisecond):
			if hellos() >= from+n {
				return published
			}
		}
	}
	d.t.Fatal("the periodic reads never became quiet")
	return
}

func TestPlaybackOpens(t *testing.T) {
	t.Run("over a live view", func(t *testing.T) {
		d := newPlaybackDesk(t)
		w := d.worker()
		if keys := w.screen.painted(testRows, testCols)[testRows-1]; !strings.HasPrefix(keys, "v view  "+playHint+" │ ") {
			t.Fatalf("the help %q does not have the recording after the view", keys)
		}
		live := w.view()
		before := d.requestIndex()
		p := d.plays(w, 24, 80)
		if w.screen.view != nil || !live.ended() {
			t.Error("the live view is still open")
		}
		if got := p.display(time.Now()).text(); got != "first size 18x80" {
			t.Errorf("the renderer of the recording shows %q", got)
		}
		if pane, _ := deskPane(d.row, 24, 80, 1); pane.Rows == 18 {
			t.Error("the ordinary pane has the same size, so this test proves nothing")
		}
		if lines := w.screen.painted(24, 80); lines[0] == "" || !strings.HasPrefix(lines[0], playBar) || lines[3] != "first size 18x80" {
			t.Errorf("the screen is\n%s", strings.Join(lines, "\n"))
		}
		w.press('p')
		if w.screen.play != nil || w.screen.view != nil || w.screen.note != "" {
			t.Errorf("after the second p: recording %v, view %v, note %q", w.screen.play, w.screen.view, w.screen.note)
		}
		d.closed(p)
		w.twoReads()
		if w.screen.view != nil {
			t.Error("the live view opened again")
		}
		d.checkOperations(before)

		// Larger than any pane.
		p = d.plays(w, 1000, 1000)
		if got := p.display(time.Now()).text(); got != "first size 250x512" {
			t.Errorf("on a huge terminal the renderer shows %q", got)
		}
	})

	for name, change := range map[string]func(*controlFixture){
		"locked":            func(f *controlFixture) { f.locked = true },
		"no row":            func(f *controlFixture) { f.noRows = true },
		"status refused":    func(f *controlFixture) { f.refuseOp = clientapi.OpWindowStatus },
		"decision pending":  func(f *controlFixture) { f.pending = startID },
		"another project's": func(f *controlFixture) { f.row.ProjectID = "Tools"; f.row.Target = f.row.DirectoryTarget.ID() },
	} {
		t.Run("not offered, "+name, func(t *testing.T) {
			d := newPlaybackDesk(t)
			d.steady = time.Time{}
			change(d.controlFixture)
			w := d.controlFixture.worker()
			before := d.requestIndex()
			if page := w.painted(); strings.Contains(page, playHint) {
				t.Errorf("the help offers a recording:\n%s", page)
			}
			w.press('p')
			if w.screen.play != nil || d.rig.alive() || w.screen.note != "" {
				t.Errorf("p opened a recording: %v, %v, note %q", w.screen.play, d.rig.alive(), w.screen.note)
			}
			d.checkOperations(before)
		})
	}

	// pressOn gives the worker a p typed at the screen on, which it has replaced.
	pressOn := func(t *testing.T, d *playbackDesk, w *controlWorker, on *deskScreen) {
		t.Helper()
		if on.viewAt(time.Now()).Play {
			t.Error("the screen offers a recording")
		}
		select {
		case w.keys <- deskKey{on, 'p', testRows, testCols, 0}:
		case <-time.After(5 * time.Second):
			t.Fatal("the worker did not read the key")
		}
		w.next()
		if w.screen.play != nil || d.rig.alive() {
			t.Error("p opened a recording")
		}
	}
	t.Run("typed at a waiting screen since replaced", func(t *testing.T) {
		d := newPlaybackDesk(t)
		d.refuseLists = 1
		w := d.controlFixture.worker()
		on := w.screen
		if on.waiting == "" {
			t.Fatal("the first screen does not wait")
		}
		w.next()
		d.settled(w)
		pressOn(t, d, w, on)
	})
	t.Run("typed at a submitting screen since replaced", func(t *testing.T) {
		d := newPlaybackDesk(t)
		w := d.worker()
		w.press('b')
		w.keys <- deskKey{w.screen, 'y', testRows, testCols, 0}
		w.next()
		on := w.screen
		if on.submitting == nil {
			t.Fatal("the screen does not submit")
		}
		w.next()
		pressOn(t, d, w, on)
	})

	t.Run("while the last one closes", func(t *testing.T) {
		d := newPlaybackDesk(t)
		w := d.worker()
		playing := func(on bool) {
			d.rig.src.mu.Lock()
			defer d.rig.src.mu.Unlock()
			d.rig.src.playing = on
		}
		playing(true)
		w.press('p')
		if w.screen.play != nil || w.screen.note != playBusyNote {
			t.Errorf("recording %v, note %q", w.screen.play, w.screen.note)
		}
		if page := w.painted(); !strings.Contains(page, playBusyNote) {
			t.Errorf("the screen does not show the note:\n%s", page)
		}
		playing(false)
		p := d.plays(w, testRows, testCols)
		if w.screen.note != "" {
			t.Errorf("the note %q stayed", w.screen.note)
		}
		w.press('p')
		d.closed(p)

		// The result of a command is still there after a recording.
		w.press('b')
		w.press('y')
		note := w.screen.note
		if !strings.HasPrefix(note, clientapi.OpBrakeStop) {
			t.Fatalf("the brake-stop left the note %q", note)
		}
		p = d.plays(w, testRows, testCols)
		if w.screen.note != note {
			t.Errorf("the note is %q, want %q", w.screen.note, note)
		}
		w.press('p')
		d.closed(p)
		if page := w.painted(); w.screen.note != note || !strings.Contains(page, clientapi.OpBrakeStop) {
			t.Errorf("after the recording the note is %q", w.screen.note)
		}
	})
}

// twoReads lets the time of two refreshes go by and takes the screens that come.
func (w *controlWorker) twoReads() {
	for end := time.After(4500 * time.Millisecond); ; {
		select {
		case w.screen = <-w.updates:
		case <-end:
			return
		}
	}
}

// Without playback in desk.conf p is no key of the desk, whether or not the file
// names a recordings folder. The recording state does not depend on it.
func TestPlaybackOff(t *testing.T) {
	for name, folder := range map[string]bool{"no recordings line": false, "recordings alone": true} {
		t.Run(name, func(t *testing.T) {
			d := newPlaybackDesk(t)
			d.rig.src.playback = false
			var folders atomic.Int64 // how often a project's folder was opened
			projectOK := d.rig.src.projectOK
			d.rig.src.projectOK = func(uid, gid uint32) bool { folders.Add(1); return projectOK(uid, gid) }
			tune := d.tuneViews
			d.tuneViews = func(v *Views) {
				if folder {
					tune(v)
				}
				v.refreshEvery = time.Hour // so every request and listing after the first is the key's
			}
			w := d.worker()
			if (d.views.recordings != nil) != folder || w.screen.playback {
				t.Fatalf("recordings folder %v, playback %v", d.views.recordings != nil, w.screen.playback)
			}
			state := ""
			if folder {
				state = recordedAt(d.rig.now.Add(-time.Hour + time.Second))
			}
			const view, others = "v view", " │ b brake-stop │ w request window │ q quit  L lock desk"
			now := time.Now()
			check := func(when string) {
				t.Helper()
				if got := w.screen.recordingText(); got != state {
					t.Errorf("%s the recording state is %q, want %q", when, got, state)
				}
				for _, size := range [][2]int{{8, 24}, {testRows, 80}, {testRows, testCols}} {
					got := string(w.screen.paint(size[0], size[1], now))
					if strings.Contains(got, playHint) || strings.Contains(got, "RECORDING") || !folder && strings.Contains(got, "recording") {
						t.Errorf("%s, at %v the screen has a word on playing: %q", when, size, got)
					}
					// The switch adds the hint after the view, and nothing else.
					with := *w.screen
					with.playback = true
					lines, more := w.screen.paintedAt(size[0], testCols, now), with.paintedAt(size[0], testCols, now)
					if lines[size[0]-1] != view+others || more[size[0]-1] != view+"  "+playHint+others {
						t.Errorf("%s: help %q, with playback %q", when, lines[size[0]-1], more[size[0]-1])
					}
					if strings.Join(lines[:size[0]-1], "\n") != strings.Join(more[:size[0]-1], "\n") {
						t.Errorf("%s: playback changes more than the help", when)
					}
				}
			}
			check("at first")
			if w.screen.wants(missedKey{key: 'p'}, now) {
				t.Error("a missed p is kept")
			}
			requests, opened := d.requestIndex(), folders.Load()
			w.press('p')
			if w.screen.play != nil || w.screen.note != "" || d.rig.alive() {
				t.Errorf("p did something: recording %v, note %q", w.screen.play, w.screen.note)
			}
			if n := d.requestIndex() - requests; n != 0 {
				t.Errorf("p made %d requests", n)
			}
			if n := folders.Load() - opened; n != 0 {
				t.Errorf("p opened the project's folder %d times", n)
			}
			check("after p")
		})
	}
}

// Behind the offer, openPlayback refuses by itself, and the desk says so.
func TestPlaybackOffRefusesOpen(t *testing.T) {
	d := newPlaybackDesk(t)
	w := d.worker()
	d.rig.src.playback = false // the screen offers p still
	w.press('p')
	if w.screen.play != nil || d.rig.alive() || w.screen.note != playUnavailableNote {
		t.Errorf("recording %v, note %q", w.screen.play, w.screen.note)
	}

	opened := 0
	sink := func(int, int) (playSink, error) { opened++; return nil, errors.New("opened") }
	d.rig.src.playing = true // also while another recording closes
	if p, err := d.rig.src.openPlayback(sink, d.rig.row, testRows, testCols); p != nil || err != errPlayOff {
		t.Errorf("opened %v, %v", p, err)
	}
	d.rig.src.playing = false
	if p, err := (*recordings)(nil).openPlayback(sink, d.rig.row, testRows, testCols); p != nil || err != errPlayOff {
		t.Errorf("without a folder: opened %v, %v", p, err)
	}
	if opened != 0 || d.rig.alive() {
		t.Errorf("%d renderers were started, alive %v", opened, d.rig.alive())
	}
}

// This is the second of the two layers that keep keys from a lead while a
// recording is shown. The keys come straight to the worker, without the terminal
// loop. A window is open, so that nearly every operation would be offered.
func TestPlaybackWorkerRefusesKeys(t *testing.T) {
	d := newPlaybackDesk(t)
	addOtherLead(d.controlFixture)
	d.sendOffered, d.sendGranted = true, true
	d.interruptOffered, d.interruptGranted = true, true
	w := d.worker()
	w.press('w')
	d.approveWorkerWindow(w)
	for _, op := range []string{viewwire.OpViewOpen, clientapi.OpStartRequest, clientapi.OpLeadStop, clientapi.OpLeadSend,
		clientapi.OpLeadInterrupt, clientapi.OpBrakeStop, clientapi.OpWindowClose, clientapi.OpDeskLock} {
		if !w.screen.can(op) {
			t.Fatalf("%s is not offered, so this test does not prove that its key is refused", op)
		}
	}
	p := d.plays(w, testRows, testCols)
	before, views := d.requestIndex(), d.viewSerial
	check := func(key byte) {
		t.Helper()
		w.press(key)
		s := w.screen
		if s.play != p || p.isClosed() {
			t.Fatalf("%q closed the recording", key)
		}
		if s.promptLive() || s.confirm.Op != "" || s.compose != nil {
			t.Fatalf("%q opened a prompt or the compose screen", key)
		}
		if s.index != 0 || s.view != nil || s.note != "" || s.pending.count != 0 {
			t.Fatalf("%q did something: index %d, view %v, note %q", key, s.index, s.view, s.note)
		}
	}
	for b := range 256 {
		if b != 'p' {
			check(byte(b))
		}
	}
	for _, b := range bindings {
		check(b.key)
		check('y')
	}
	if keys := len(p.keys); keys != 0 {
		t.Errorf("the worker gave the player %d keys", keys)
	}
	d.checkOperations(before)
	if d.viewSerial != views {
		t.Error("a view was opened")
	}
	w.press('p')
	if w.screen.play != nil {
		t.Error("p did not close the recording")
	}
	d.closed(p)
	d.checkOperations(before)
	// The keys act again.
	w.press('x')
	if w.screen.confirm.Op != clientapi.OpLeadStop {
		t.Errorf("after the recording x opened %q", w.screen.confirm.Op)
	}
}

func TestPlaybackEnds(t *testing.T) {
	often := func(d *playbackDesk) {
		tune := d.tuneViews
		d.tuneViews = func(v *Views) { tune(v); v.refreshEvery = 20 * time.Millisecond }
	}
	for name, tc := range map[string]struct {
		change func(*controlFixture)
		// lost is that the worker cannot go on, so that no note is due.
		lost bool
	}{
		"another target": {change: func(f *controlFixture) {
			f.row.BindingID = "binding-2"
			f.row.Target = f.row.DirectoryTarget.ID()
		}},
		"the row is gone": {change: func(f *controlFixture) { f.noRows = true }},
		"the row is gone, another stays": {change: func(f *controlFixture) {
			addOtherLead(f)
			f.noRows = true
		}},
		"locked":                     {change: func(f *controlFixture) { f.locked = true }},
		"the status is refused":      {change: func(f *controlFixture) { f.refuseOp = clientapi.OpWindowStatus }},
		"the status is not offered":  {change: func(f *controlFixture) { f.omitStatusOp = true }},
		"the directory is stale":     {change: func(f *controlFixture) { f.refuseLists = 1 }},
		"a decision waits":           {change: func(f *controlFixture) { f.pending = startID }},
		"the connection is lost":     {change: func(f *controlFixture) { f.parent.Close() }, lost: true},
		"it is lost during the read": {change: func(f *controlFixture) { f.dropOp = clientapi.OpWindowStatus }, lost: true},
	} {
		t.Run(name, func(t *testing.T) {
			d := newPlaybackDesk(t)
			often(d)
			w := d.worker()
			p := d.plays(w, testRows, testCols)
			before := d.requestIndex()
			d.between(w, func() { tc.change(d.controlFixture) })
			for n := 0; w.screen.play != nil; n++ {
				if n == 10 {
					t.Fatal("the recording is still open")
				}
				w.next()
			}
			d.closed(p)
			if !tc.lost && w.screen.note != playClosedNote {
				t.Errorf("the note is %q", w.screen.note)
			}
			if d.quiet(w, 5); w.screen.play != nil {
				t.Fatal("the recording opened again")
			}
			d.checkOperations(before)
			// The next recording of the lead takes the note away.
			if !tc.lost && w.screen.viewAt(time.Now()).Play && w.screen.row().ProjectID == recordingsProject {
				p := d.plays(w, testRows, testCols)
				if w.screen.note != "" {
					t.Errorf("the note %q stayed over the next recording", w.screen.note)
				}
				w.press('p')
				d.closed(p)
			}
		})
	}

	t.Run("the end of the session", func(t *testing.T) {
		d := newPlaybackDesk(t)
		w := d.worker()
		p := d.plays(w, testRows, testCols)
		w.cancel()
		if err := <-w.done; err != nil {
			t.Error(err)
		}
		w.stopped = true
		d.closed(p)
	})

	t.Run("not by a read that changes nothing", func(t *testing.T) {
		d := newPlaybackDesk(t)
		often(d)
		w := d.worker()
		p := d.plays(w, testRows, testCols)
		d.quiet(w, 5)
		if n := d.quiet(w, 20); n != 0 {
			t.Errorf("%d screens were published by reads that changed nothing", n)
		}
		if w.screen.play != p || p.isClosed() || w.screen.note != "" {
			t.Errorf("the recording: %v, closed %v, note %q", w.screen.play, p.isClosed(), w.screen.note)
		}
	})

	t.Run("not by a new launch", func(t *testing.T) {
		d := newPlaybackDesk(t)
		often(d)
		w := d.worker()
		p := d.plays(w, testRows, testCols)
		launch := clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("c", 32)}
		d.between(w, func() { d.row.Launch = &launch })
		for n := 0; w.screen.row().Launch.ID() != launch.ID(); n++ {
			if n == 10 {
				t.Fatal("the new launch did not come")
			}
			w.next()
		}
		d.quiet(w, 5)
		if w.screen.play != p || p.isClosed() || w.screen.note != "" {
			t.Errorf("the recording: %v, closed %v, note %q", w.screen.play, p.isClosed(), w.screen.note)
		}
		if bar := w.screen.painted(testRows, testCols)[testRows-3]; bar != "Recording of launch epoch 12   intent "+strings.Repeat("a", 32) {
			t.Errorf("the launch bar is %q", bar)
		}
	})
}
