package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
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
		if last := w.screen.painted(testRows, testCols)[testRows-1]; !strings.HasSuffix(last, "   "+playHint) {
			t.Fatalf("the help %q does not end with the recording", last)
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
	t.Run("on a screen that waits", func(t *testing.T) {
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
	t.Run("on a screen that submits", func(t *testing.T) {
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

func TestPlaybackWithoutRecordingsLine(t *testing.T) {
	d := newPlaybackDesk(t)
	d.tuneViews = nil
	w := d.worker()
	if d.views.recordings != nil || w.screen.hasRecordings {
		t.Fatal("the desk has a recordings folder")
	}
	const help = "q quit   v view   w request window   b brake-stop   L lock desk"
	now := time.Now()
	check := func(when string) {
		t.Helper()
		for _, size := range [][2]int{{8, 24}, {testRows, 80}, {testRows, testCols}} {
			got := w.screen.paint(size[0], size[1], now)
			if bytes.Contains(got, []byte("recording")) || bytes.Contains(got, []byte("RECORDING")) {
				t.Errorf("%s, at %v the screen has a word on recordings: %q", when, size, got)
			}
			without := *w.screen
			without.play, without.hasRecordings = nil, false
			if !bytes.Equal(got, without.paint(size[0], size[1], now)) {
				t.Errorf("%s, at %v the paint differs from that without the fields", when, size)
			}
			// The line of desk.conf adds the hint at the end, and nothing else.
			with := without
			with.hasRecordings = true
			lines, more := without.paintedAt(size[0], testCols, now), with.paintedAt(size[0], testCols, now)
			if lines[size[0]-1] != help || more[size[0]-1] != help+"   "+playHint {
				t.Errorf("%s: help %q, with a recordings line %q", when, lines[size[0]-1], more[size[0]-1])
			}
			if strings.Join(lines[:size[0]-1], "\n") != strings.Join(more[:size[0]-1], "\n") {
				t.Errorf("%s: a recordings line changes more than the help", when)
			}
		}
	}
	check("at first")
	before := d.requestIndex()
	w.press('p')
	if w.screen.play != nil || w.screen.note != "" || d.rig.alive() {
		t.Errorf("p did something: recording %v, note %q", w.screen.play, w.screen.note)
	}
	check("after p")
	d.checkOperations(before)
}

// This is the second of the two layers that keep keys from a lead while a
// recording is shown. The keys come straight to the worker, without the terminal
// loop. A window is open, so that nearly every operation would be offered.
func TestPlaybackWorkerRefusesKeys(t *testing.T) {
	d := newPlaybackDesk(t)
	addOtherLead(d.controlFixture)
	d.sendOffered, d.sendGranted = true, true
	w := d.worker()
	w.press('w')
	d.approveWorkerWindow(w)
	for _, op := range []string{viewwire.OpViewOpen, clientapi.OpStartRequest, clientapi.OpLeadStop, clientapi.OpLeadSend,
		clientapi.OpBrakeStop, clientapi.OpWindowClose, clientapi.OpDeskLock} {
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
