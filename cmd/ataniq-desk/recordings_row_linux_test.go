package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/terminalconsole/deskgrid"
	"ataniq/internal/viewwire"
)

func TestDeskRecordingsConf(t *testing.T) {
	const base = "socket=/run/ataniq/x/desk/desk.sock\nuid=997\n"
	c, err := parseConf(base)
	if err != nil || c.recordings != "" {
		t.Fatalf("without the key: %+v %v", c, err)
	}
	long := "/" + strings.Repeat("r", 200) + "/recordings"
	for _, path := range []string{"/var/lib/x-recordings", "/a", long} {
		c, err := parseConf(base + "recordings = " + path + "\n")
		if err != nil || c.recordings != path || c.socket != "/run/ataniq/x/desk/desk.sock" || c.uid != 997 {
			t.Errorf("recordings %q: %+v %v", path, c, err)
		}
	}
	if c, err := parseConf("# x\nrecordings=/r\n\n" + base); err != nil || c.recordings != "/r" {
		t.Errorf("recordings first: %+v %v", c, err)
	}
	const secret = "private-name"
	for name, value := range map[string]string{
		"empty":          "",
		"root":           "/",
		"relative":       secret + "/r",
		"dot":            "/a/./" + secret,
		"dot dot":        "/a/../" + secret,
		"double slash":   "/a//" + secret,
		"trailing slash": "/a/" + secret + "/",
		"nul":            "/a/" + secret + "\x00b",
	} {
		_, err := parseConf(base + "recordings=" + value + "\n")
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if !strings.Contains(err.Error(), "recordings") || strings.Contains(err.Error(), secret) {
			t.Errorf("%s: %q does not name the key or shows the value", name, err)
		}
	}
	_, err = parseConf(base + "recordings=/a\nrecordings=/" + secret + "\n")
	if err == nil || !strings.Contains(err.Error(), "recordings given twice") || strings.Contains(err.Error(), secret) {
		t.Errorf("twice: %v", err)
	}
	if _, err := parseConf("recordings=/a\n"); err == nil {
		t.Error("recordings alone was accepted")
	}

	// readConf takes the line from the file.
	p := filepath.Join(shortDir(t), "desk.conf")
	if err := os.WriteFile(p, []byte(base+"recordings=/r/s\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := readConf(p, uint32(os.Getuid())); err != nil || c.recordings != "/r/s" {
		t.Fatalf("readConf: %+v %v", c, err)
	}

	// Only the key makes the session list recordings, and only the key playback
	// lets it play them.
	if v := viewsFor(conf{socket: "/a", uid: 5}, 0); v.recordings != nil {
		t.Error("without the key the views have a recordings folder")
	}
	v := viewsFor(conf{socket: "/a", uid: 5, recordings: "/r/s"}, 7)
	if v.recordings == nil || v.recordings.path != "/r/s" || v.recordings.owner != 7 || v.recordings.projectOK == nil || v.recordings.read == nil {
		t.Fatalf("with the key: %+v", v.recordings)
	}
	if v.recordings.mayPlay() || (*recordings)(nil).mayPlay() {
		t.Error("without the key playback the desk may play")
	}
	if v := viewsFor(conf{socket: "/a", uid: 5, recordings: "/r/s", playback: true}, 7); !v.recordings.mayPlay() {
		t.Error("with both keys the desk may not play")
	}
}

func TestDeskPlaybackConf(t *testing.T) {
	const base = "socket=/run/ataniq/x/desk/desk.sock\nuid=997\n"
	const path = "recordings=/r\n"
	for name, tc := range map[string]struct {
		text     string
		playback bool
	}{
		"no line":           {base + path, false},
		"after recordings":  {base + path + "playback=on\n", true},
		"before recordings": {"playback=on\n" + base + path, true},
		"spaces":            {base + path + " playback \t=  on \n", true},
		"in a comment":      {base + path + "# playback=on\n", false},
	} {
		if c, err := parseConf(tc.text); err != nil || c != (conf{socket: "/run/ataniq/x/desk/desk.sock", uid: 997, recordings: "/r", playback: tc.playback}) {
			t.Errorf("%s: %+v %v", name, c, err)
		}
	}
	const value, secret = "desk configuration: playback has a value that is not allowed", "private-name"
	for name, tc := range map[string]struct{ text, want string }{
		"off":                {base + path + "playback=off\n", value},
		"empty":              {base + path + "playback=\n", value},
		"capitals":           {base + path + "playback=ON\n", value},
		"another value":      {base + path + "playback=" + secret + "\n", value},
		"twice":              {base + path + "playback=on\nplayback=on\n", "desk configuration: playback given twice"},
		"without recordings": {base + "playback=on\n", "desk configuration: playback without recordings"},
		"alone, first":       {"playback=on\n" + base, "desk configuration: playback without recordings"},
	} {
		c, err := parseConf(tc.text)
		if err == nil || err.Error() != tc.want || c != (conf{}) {
			t.Errorf("%s: %+v %v, want %q", name, c, err, tc.want)
		}
	}
}

// rowWordScreen is viewScreen with an authority of 64 characters and the
// status live output.
func rowWordScreen(t *testing.T) *deskScreen {
	g := &deskgrid.Grid{Rows: [][]deskgrid.Cell{{{Rune: 'x'}}}}
	s := viewScreen(t, g)
	s.rows[0].Authority = strings.Repeat("h", 64)
	return s
}

func TestDeskRecordingsRowWords(t *testing.T) {
	stamp := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	texts := []string{recordingOn, recordedAt(stamp), recordingNone, recordingUnknown}
	if texts[1] != "last screen recorded 2026-01-02T03:04:05Z" {
		t.Fatalf("%q", texts[1])
	}

	t.Run("each text shows whole at 80 columns", func(t *testing.T) {
		for _, text := range texts {
			s := rowWordScreen(t)
			s.recording = recordingState{recordingTagOf(s.row()), text}
			label := s.painted(testRows, 80)[1]
			if want := "live output   " + text + "   1/1   tools/lead   hhh"; !strings.HasPrefix(label, want) {
				t.Errorf("%q, want it to start %q", label, want)
			}
			// Without a view status it comes first.
			s.view = nil
			if label := s.painted(testRows, 80)[1]; !strings.HasPrefix(label, text+"   1/1   tools/lead") {
				t.Errorf("without a view: %q", label)
			}
			// stale stays in front of everything.
			s.rows[0].Stale, s.rows[0].StaleReason = true, "home unreachable"
			if label := s.painted(testRows, 80)[1]; !strings.HasPrefix(label, "stale   "+text+"   1/1") {
				t.Errorf("stale: %q", label)
			}
		}
	})

	t.Run("the compose screen replaces the label", func(t *testing.T) {
		s := rowWordScreen(t)
		s.recording = recordingState{recordingTagOf(s.row()), recordingOn}
		s.openCompose()
		if label := s.painted(testRows, 80)[1]; label != "Message to tools/lead" {
			t.Errorf("compose: %q", label)
		}
	})

	t.Run("a send's confirmation replaces the label", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			_, w := composeStart(t)
			w.compose("hello")
			s := *w.screen
			for _, text := range texts {
				s.recording = recordingState{recordingTagOf(s.row()), text}
				if s.recordingText() != text {
					t.Fatalf("the state does not match the selection: %q", s.recordingText())
				}
				for _, cols := range []int{80, testCols} {
					if label := s.painted(testRows, cols)[1]; label != "Review the message to tools/lead" {
						t.Errorf("%q at %d columns: %q", text, cols, label)
					}
				}
			}
		})
	})

	t.Run("no text until one for the selection came", func(t *testing.T) {
		screens := map[string]func(*testing.T) *deskScreen{
			"live output": rowWordScreen,
			"no view":     func(t *testing.T) *deskScreen { s := rowWordScreen(t); s.view = nil; return s },
			"no row":      func(t *testing.T) *deskScreen { return &deskScreen{} },
			"lock prompt": func(t *testing.T) *deskScreen { return lockScreen() },
			"stale": func(t *testing.T) *deskScreen {
				s := rowWordScreen(t)
				s.rows[0].Stale, s.rows[0].StaleReason = true, "home unreachable"
				return s
			},
			"two rows": func(t *testing.T) *deskScreen {
				s := rowWordScreen(t)
				other := s.rows[0]
				other.ProjectID, other.BindingID = "other", "binding-other"
				other.Target = other.DirectoryTarget.ID()
				s.rows = append(s.rows, other)
				s.caps[other.Target] = []string{viewwire.OpViewOpen}
				return s
			},
		}
		now := time.Now()
		for name, build := range screens {
			s := build(t)
			want := s.paint(testRows, 80, now)
			// The zero state, a state of another lead and one of another
			// launch of this lead paint as the zero state does.
			row := s.row()
			other := recordingTagOf(row)
			other.target += "x"
			relaunched := recordingTagOf(row)
			relaunched.launch = clientapi.DirectoryLaunch{Epoch: 99, Intent: strings.Repeat("e", 32)}.ID()
			for _, tag := range []recordingTag{other, relaunched} {
				s.recording = recordingState{tag, recordingOn}
				if got := s.paint(testRows, 80, now); !bytes.Equal(got, want) {
					t.Errorf("%s: a state of another lead or launch changed the paint", name)
				}
			}
			if s.recordingText() != "" {
				t.Errorf("%s: %q", name, s.recordingText())
			}
		}
		// The label of a screen without a state is the one the desk always drew.
		s := rowWordScreen(t)
		if label := s.painted(testRows, testCols)[1]; label != "live output   1/1   tools/lead   "+strings.Repeat("h", 64)+"   (greeting matched lead and epoch only)" {
			t.Errorf("%q", label)
		}
		// A move of the selection forgets the state.
		s.recording = recordingState{recordingTagOf(s.row()), recordingOn}
		s.forgetSelection()
		if s.recording != (recordingState{}) {
			t.Error("forgetSelection kept the recording state")
		}
	})

	t.Run("states known without a listing", func(t *testing.T) {
		src := newRecordings("/nonexistent", 0)
		src.read = func(string, clientapi.DirectoryLaunch, time.Time) string {
			t.Error("read a folder")
			return ""
		}
		w := recordingWatch{src: src}
		s := rowWordScreen(t).deskState
		for _, tc := range []struct {
			name   string
			change func(*clientapi.DirectoryRow)
			want   string
		}{
			{"no launch", func(r *clientapi.DirectoryRow) { r.Launch = nil }, recordingNone},
			{"an invalid launch", func(r *clientapi.DirectoryRow) { r.Launch = &clientapi.DirectoryLaunch{Epoch: 0, Intent: "x"} }, recordingNone},
			{"an invalid project", func(r *clientapi.DirectoryRow) { r.ProjectID = "../x" }, recordingUnknown},
			{"an empty project", func(r *clientapi.DirectoryRow) { r.ProjectID = "" }, recordingUnknown},
		} {
			row := s.rows[0]
			tc.change(&row)
			st := s
			st.rows = []clientapi.DirectoryRow{row}
			w.poll(&st, time.Now())
			if got := st.recordingText(); got != tc.want {
				t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
			}
		}
		// Without the key nothing happens.
		st := s
		(&recordingWatch{}).poll(&st, time.Now())
		if st.recording != (recordingState{}) {
			t.Error("a watch without the key set a state")
		}
	})

	t.Run("without the key the worker lists nothing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			addOtherLead(f)
			w := f.worker()
			if f.views.recordings != nil {
				t.Fatal("the test views have a recordings folder")
			}
			for _, k := range []byte("jk") {
				w.press(k)
				time.Sleep(5 * time.Second)
				w.next()
				if w.screen.recording != (recordingState{}) {
					t.Fatalf("after %c: %+v", k, w.screen.recording)
				}
			}
		})
	})

	t.Run("the worker", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			other := addOtherLead(f)
			lister := newHeldLister()
			defer lister.releaseAll()
			f.tuneViews = func(v *Views) {
				v.recordings = newRecordings("/nonexistent", 0)
				v.recordings.read = lister.read
			}
			w := f.worker()
			// The first listing has not answered: no text.
			lister.started(t, "tools", *f.row.Launch)
			if w.screen.recordingText() != "" {
				t.Fatalf("before the answer: %q", w.screen.recordingText())
			}
			lister.answer("tools", recordingOn)
			w.waitRecording(t, recordingOn)
			if label := w.screen.painted(testRows, testCols)[1]; !strings.HasPrefix(label, "recording   1/2   tools/lead") {
				t.Fatalf("%q", label)
			}

			// The next tick lists again. An answer that changes nothing
			// publishes no screen, since each new one drains typed keys; a
			// changed answer publishes exactly one.
			for _, tc := range []struct {
				answer string
				want   int
			}{{recordingOn, 0}, {recordingNone, 1}, {recordingOn, 1}} {
				w.next() // the tick's screen
				lister.started(t, "tools", *f.row.Launch)
				lister.answer("tools", tc.answer)
				if n := w.published(); n != tc.want || w.screen.recordingText() != tc.answer {
					t.Fatalf("answer %q: %d screens showing %q, want %d", tc.answer, n, w.screen.recordingText(), tc.want)
				}
			}

			// After j the new row shows nothing until its own answer, and
			// never the first row's text.
			w.press('j')
			if w.screen.row().Target != other.Target || w.screen.recordingText() != "" {
				t.Fatalf("after j: %q on %q", w.screen.recordingText(), w.screen.row().LeadRole)
			}
			lister.started(t, "other", *other.Launch)
			lister.answer("other", recordingNone)
			w.waitRecording(t, recordingNone)

			// An answer for a row no longer selected is dropped, and the
			// selection gets a listing of its own.
			w.press('k')
			if w.screen.recordingText() != "" {
				t.Fatalf("after k: %q", w.screen.recordingText())
			}
			lister.started(t, "tools", *f.row.Launch)
			w.press('j')
			lister.answer("tools", recordingOn)
			lister.started(t, "other", *other.Launch)
			// The dropped answer changed nothing, so no screen came.
			if n := w.published(); n != 0 || w.screen.row().Target != other.Target || w.screen.recordingText() != "" {
				t.Fatalf("%d screens; showed the answer of the other row: %q", n, w.screen.recordingText())
			}
			last := recordedAt(time.Now())
			lister.answer("other", last)
			w.waitRecording(t, last)
			if label := w.screen.painted(testRows, testCols)[1]; !strings.HasPrefix(label, last+"   2/2   other/lead") {
				t.Fatalf("%q", label)
			}
		})
	})

	t.Run("a prompt that ended is published with an unchanged answer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			lister := newHeldLister()
			defer lister.releaseAll()
			f.tuneViews = func(v *Views) {
				v.recordings = newRecordings("/nonexistent", 0)
				v.recordings.read = lister.read
			}
			w := f.worker()
			lister.started(t, "tools", *f.row.Launch)
			lister.answer("tools", recordingOn)
			w.waitRecording(t, recordingOn)
			w.next() // the tick's screen; a listing runs
			lister.started(t, "tools", *f.row.Launch)
			w.press('L')
			prompt := w.screen
			if !prompt.promptLive() || prompt.confirm.Op != clientapi.OpDeskLock {
				t.Fatal("no lock prompt")
			}
			before := f.requestIndex()
			// The terminal cancels the prompt by itself, as at a paint that
			// cannot show it, and the listing then answers what was shown.
			prompt.generation.cancelled.Store(true)
			lister.answer("tools", recordingOn)
			if n := w.published(); n != 1 || w.screen.confirm.Op != "" || w.screen.promptLive() || w.screen.recordingText() != recordingOn {
				t.Fatalf("%d screens, prompt %q", n, w.screen.confirm.Op)
			}
			// A key typed at the screen with the prompt does not act.
			w.keys <- deskKey{prompt, 'w', testRows, testCols, 0}
			w.published()
			f.checkOperations(before)
			if w.screen.requestID != "" {
				t.Fatal("the key typed at the ended prompt requested a window")
			}
		})
	})

	t.Run("a listing of an earlier connection", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			lister := newHeldLister()
			defer lister.releaseAll()
			src := newRecordings("/nonexistent", 0)
			src.read = lister.read
			s := rowWordScreen(t).deskState
			earlier := recordingWatch{src: src}
			earlier.poll(&s, time.Now())
			lister.started(t, "tools", *s.row().Launch)
			time.Sleep(400 * time.Millisecond)
			// The connection after a reconnect cannot list while that one
			// runs, and wakes at its deadline, not at the next tick.
			later := recordingWatch{src: src}
			st := s
			later.poll(&st, time.Now())
			if later.result != nil || later.late == nil || st.recordingText() != "" {
				t.Fatalf("result %v, deadline %v, text %q", later.result, later.late, st.recordingText())
			}
			began := time.Now()
			<-later.late
			if waited := time.Since(began); waited != recordingDeadline-400*time.Millisecond {
				t.Fatalf("woke after %v", waited)
			}
			if !later.expire(&st, time.Now()) || st.recordingText() != recordingUnknown {
				t.Fatalf("at the deadline: %q", st.recordingText())
			}
			if later.expire(&st, time.Now()) {
				t.Error("a second deadline with nothing new reported a change")
			}
			if n := lister.count(); n != 1 {
				t.Fatalf("%d listings ran", n)
			}
		})
	})

	t.Run("a listing that hangs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			f := newControlPeer(t)
			addOtherLead(f)
			lister := newHeldLister()
			defer lister.releaseAll()
			f.tuneViews = func(v *Views) {
				v.recordings = newRecordings("/nonexistent", 0)
				v.recordings.read = lister.read
			}
			w := f.worker()
			lister.started(t, "tools", *f.row.Launch)
			// After the deadline the row says so, and keys still act.
			w.waitRecording(t, recordingUnknown)
			// No second listing starts while the first hangs, so the new
			// row is unknown at once.
			w.press('j')
			if w.screen.row().LeadRole != "other/lead" || w.screen.recordingText() != recordingUnknown {
				t.Fatalf("after j: %q", w.screen.recordingText())
			}
			time.Sleep(5 * time.Second)
			w.waitRecording(t, recordingUnknown)
			if n := lister.count(); n != 1 {
				t.Fatalf("%d listings ran", n)
			}
			w.press('k')
			w.waitRecording(t, recordingUnknown)
			// The hung listing answers at last, and the next one runs.
			lister.answer("tools", recordingOn)
			w.waitRecording(t, recordingOn)
			time.Sleep(3 * time.Second)
			lister.started(t, "tools", *f.row.Launch)
			lister.answer("tools", recordingNone)
			w.waitRecording(t, recordingNone)
		})
	})
}

// waitRecording takes screens until one shows want.
func (w *controlWorker) waitRecording(t *testing.T, want string) {
	t.Helper()
	for range 20 {
		if w.screen.recordingText() == want {
			return
		}
		w.next()
	}
	t.Fatalf("the row shows %q, want %q", w.screen.recordingText(), want)
}

// published waits until every goroutine of the bubble is blocked and takes
// the screens the worker published meanwhile, and returns how many came.
func (w *controlWorker) published() int {
	w.t.Helper()
	n := 0
	for {
		synctest.Wait()
		select {
		case w.screen = <-w.updates:
			n++
		default:
			return n
		}
	}
}

// heldLister is a listing that answers only when the test says, per project.
type heldLister struct {
	mu      sync.Mutex
	calls   int
	closed  bool // after releaseAll every listing answers at once
	starts  chan heldStart
	answers map[string]chan string
}

type heldStart struct {
	project string
	launch  clientapi.DirectoryLaunch
}

func newHeldLister() *heldLister {
	return &heldLister{starts: make(chan heldStart, 16), answers: map[string]chan string{}}
}

func (l *heldLister) answerChan(project string) chan string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		ch := make(chan string)
		close(ch)
		return ch
	}
	if l.answers[project] == nil {
		l.answers[project] = make(chan string)
	}
	return l.answers[project]
}

func (l *heldLister) read(project string, launch clientapi.DirectoryLaunch, now time.Time) string {
	l.mu.Lock()
	l.calls++
	closed := l.closed
	l.mu.Unlock()
	if closed {
		return recordingNone
	}
	answer := l.answerChan(project)
	l.starts <- heldStart{project, launch}
	return <-answer
}

func (l *heldLister) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls
}

// started waits for the next listing and checks what it lists.
func (l *heldLister) started(t *testing.T, project string, launch clientapi.DirectoryLaunch) {
	t.Helper()
	select {
	case s := <-l.starts:
		if s.project != project || s.launch != launch {
			t.Fatalf("listed %q %+v, want %q %+v", s.project, s.launch, project, launch)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("no listing of %q started", project)
	}
}

func (l *heldLister) answer(project, text string) { l.answerChan(project) <- text }

// releaseAll ends every listing that still waits, so that the bubble ends.
func (l *heldLister) releaseAll() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	for _, ch := range l.answers {
		close(ch)
	}
	l.answers = map[string]chan string{}
	for len(l.starts) > 0 {
		<-l.starts
	}
}
