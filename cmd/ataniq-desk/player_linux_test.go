package main

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
	"ataniq/internal/terminalconsole/deskgrid"
)

// playerClock is the clock of a player under test. It stands still. A timer
// runs out when the test passes its time, or at once if auto takes it.
type playerClock struct {
	mu     sync.Mutex
	at     time.Time
	auto   func(d time.Duration) bool
	timers []*playerTimer
	asked  []time.Duration // every timer that was started
}

type playerTimer struct {
	d     time.Duration
	until time.Time
	c     chan time.Time
	f     func() // of after; c is nil then
}

func (c *playerClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *playerClock) start(tm *playerTimer) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if tm.f == nil {
		c.asked = append(c.asked, tm.d)
		if c.auto != nil && c.auto(tm.d) {
			c.at = c.at.Add(tm.d)
			tm.c <- c.at
			return func() {}
		}
	}
	tm.until = c.at.Add(tm.d)
	c.timers = append(c.timers, tm)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.timers = slices.DeleteFunc(c.timers, func(other *playerTimer) bool { return other == tm })
	}
}

func (c *playerClock) playClock() playClock {
	return playClock{
		now: c.now,
		timer: func(d time.Duration) (<-chan time.Time, func()) {
			tm := &playerTimer{d: d, c: make(chan time.Time, 1)}
			return tm.c, c.start(tm)
		},
		after: func(d time.Duration, f func()) func() { return c.start(&playerTimer{d: d, f: f}) },
	}
}

// advance moves the clock and ends the timers that are due.
func (c *playerClock) advance(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	var due []*playerTimer
	c.timers = slices.DeleteFunc(c.timers, func(tm *playerTimer) bool {
		if tm.until.After(c.at) {
			return false
		}
		due = append(due, tm)
		return true
	})
	now := c.at
	c.mu.Unlock()
	for _, tm := range due {
		if tm.f != nil {
			tm.f()
		} else {
			tm.c <- now
		}
	}
}

// waits are the durations of the timers that run now.
func (c *playerClock) waits() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []time.Duration
	for _, tm := range c.timers {
		if tm.f == nil {
			out = append(out, tm.d)
		}
	}
	return out
}

func (c *playerClock) allAsked() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.asked)
}

// playerGate holds the calls that go through it while it is shut.
type playerGate struct {
	mu      sync.Mutex
	shut    chan struct{}
	waiting int
}

func (g *playerGate) close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.shut = make(chan struct{})
}

// open lets the held calls and all later ones go. It may be called again.
func (g *playerGate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.shut != nil {
		close(g.shut)
		g.shut = nil
	}
}

func (g *playerGate) pass() {
	g.mu.Lock()
	shut := g.shut
	if shut != nil {
		g.waiting++
	}
	g.mu.Unlock()
	if shut != nil {
		<-shut
		g.mu.Lock()
		g.waiting--
		g.mu.Unlock()
	}
}

func (g *playerGate) held() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.waiting > 0
}

// playerSink is a made-up renderer. Its grid holds the text of the latest
// restore and of the output after it.
type playerSink struct {
	opener  *playerOpener
	updated chan struct{}
	done    chan struct{}

	mu         sync.Mutex
	calls      []string
	text       string
	grid       *deskgrid.Grid
	sent, seen int
	state      string
	refuse     bool // every operation fails
	closes     int
	between    func() // runs once inside display, before the grid is read
}

var errPlayerRefused = errors.New("the made-up sink refuses")

func playerGrid(text string) *deskgrid.Grid {
	row := []deskgrid.Cell{}
	for _, r := range text {
		row = append(row, deskgrid.Cell{Rune: r})
	}
	return &deskgrid.Grid{Rows: [][]deskgrid.Cell{row}}
}

func (s *playerSink) do(call string, text func(string) string) error {
	s.opener.feed.pass()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, call)
	if s.refuse || s.closes > 0 {
		return errPlayerRefused
	}
	s.text = text(s.text)
	s.sent++
	if !s.opener.silent.Load() {
		s.answerLocked()
	}
	return nil
}

// answerLocked answers everything the sink was given.
func (s *playerSink) answerLocked() {
	s.seen = s.sent
	s.grid = playerGrid(s.text)
	s.news()
}

func (s *playerSink) answer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answerLocked()
}

func (s *playerSink) news() {
	select {
	case s.updated <- struct{}{}:
	default:
	}
}

func (s *playerSink) restore(b []byte) error {
	return s.do("restore "+string(b), func(string) string { return string(b) })
}

func (s *playerSink) Feed(b []byte) error {
	return s.do("feed "+string(b), func(old string) string { return old + string(b) })
}

func (s *playerSink) Resize(rows, cols int) error {
	return s.do(fmt.Sprintf("resize %dx%d", rows, cols), func(old string) string { return old })
}

// invalidate leaves the grid if the opener's sinks are stale, as no real
// renderer does.
func (s *playerSink) invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, "invalidate")
	if !s.opener.stale {
		s.grid = nil
	}
}

func (s *playerSink) display() (string, *deskgrid.Grid) {
	s.mu.Lock()
	between := s.between
	s.between = nil
	s.mu.Unlock()
	if between != nil {
		between()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, s.grid
}

func (s *playerSink) settled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sent == s.seen
}

func (s *playerSink) Updated() <-chan struct{} { return s.updated }
func (s *playerSink) Done() <-chan struct{}    { return s.done }

func (s *playerSink) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closes++; s.closes > 1 {
		return
	}
	s.grid = nil
	if s.state == StateRunning {
		s.state = StateClosed
	}
	select {
	case <-s.done:
	default:
		close(s.done)
	}
}

// die is the end of the renderer's process by itself.
func (s *playerSink) die() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state, s.grid = StateFailed, nil
	close(s.done)
}

func (s *playerSink) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.calls)
}

func (s *playerSink) closed() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closes
}

// setRefuse makes the sink refuse every later operation.
func (s *playerSink) setRefuse() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refuse = true
}

// playerOpener makes the sinks. Like the real opener it is exclusive.
type playerOpener struct {
	silent playerFlag // the sinks answer only when the test says so
	stale  bool       // the sinks keep the old grid until they answer
	start  playerGate // holds a start
	feed   playerGate // holds an operation of a sink

	mu    sync.Mutex
	err   error
	asked int
	sizes [][2]int // rows and columns of each time a sink was asked for
	sinks []*playerSink
}

type playerFlag struct {
	mu sync.Mutex
	on bool
}

func (f *playerFlag) Load() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.on }
func (f *playerFlag) Store(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on = on
}

func (o *playerOpener) open(rows, cols int) (playSink, error) {
	o.mu.Lock()
	o.asked++
	o.sizes = append(o.sizes, [2]int{rows, cols})
	o.mu.Unlock()
	o.start.pass()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.err != nil {
		return nil, o.err
	}
	if n := len(o.sinks); n > 0 && o.sinks[n-1].closed() == 0 {
		return nil, errViewInUse
	}
	s := &playerSink{opener: o, updated: make(chan struct{}, 1), done: make(chan struct{}), state: StateRunning}
	o.sinks = append(o.sinks, s)
	return s, nil
}

func (o *playerOpener) setErr(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.err = err
}

// opens is how often a sink was asked for.
func (o *playerOpener) opens() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.asked
}

func (o *playerOpener) last(t *testing.T) *playerSink {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.sinks) == 0 {
		t.Fatal("no sink was opened")
	}
	return o.sinks[len(o.sinks)-1]
}

// playerRig is a recording of made-up segments in a temporary folder, and what
// plays it.
type playerRig struct {
	*recordingsFixture
	h      holderFrames
	clock  *playerClock
	opener *playerOpener
	env    playEnv
	row    clientapi.DirectoryRow
	p      *playback

	mu    sync.Mutex
	files map[playFile]int
	gates map[playFile]*playerGate
}

func newPlayerRig(t *testing.T) *playerRig {
	t.Helper()
	r := &playerRig{
		recordingsFixture: newRecordingsFixture(t), h: holderFrames{t: t},
		clock: &playerClock{}, opener: &playerOpener{},
		files: map[playFile]int{}, gates: map[playFile]*playerGate{},
	}
	r.clock.at = r.now
	r.src.playback = true
	for what := playFileFolder; what <= playFileClose; what++ {
		r.gates[what] = &playerGate{}
	}
	r.env = playEnv{clock: r.clock.playClock(), entries: maxPlayEntries, segment: maxPlaySegment, beforeFile: func(what playFile) {
		r.mu.Lock()
		r.files[what]++
		r.mu.Unlock()
		r.gates[what].pass()
	}}
	target := clientapi.DirectoryTarget{Authority: "test-home", ProjectID: recordingsProject, LeadRole: playSourceLead, Generation: 1, BindingID: "binding"}
	r.row = clientapi.DirectoryRow{DirectoryTarget: target, Target: target.ID(), Launch: &r.launch}
	t.Cleanup(func() {
		for _, g := range r.gates {
			g.open()
		}
		r.opener.start.open()
		r.opener.feed.open()
		if r.p != nil {
			r.p.close()
		}
		r.waitIdle()
	})
	return r
}

// done is how often the player began that file operation.
func (r *playerRig) done(what playFile) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.files[what]
}

func (r *playerRig) alive() bool {
	r.src.mu.Lock()
	defer r.src.mu.Unlock()
	return r.src.playing
}

func (r *playerRig) waitIdle() {
	r.t.Helper()
	waitFor(r.t, "the player's goroutine to end", func() bool { return !r.alive() })
}

// playerRows and playerCols are the size of the rig's pane, which is not that
// of its segments.
const playerRows, playerCols = 31, 97

func (r *playerRig) open() *playback {
	r.t.Helper()
	p, err := r.src.openPlaybackIn(r.env, r.opener.open, r.row, playerRows, playerCols)
	if err != nil {
		r.t.Fatal(err)
	}
	r.p = p
	return p
}

func (r *playerRig) display() playDisplay { return r.p.display(r.clock.now()) }

// see waits for a display that ok takes.
func (r *playerRig) see(what string, ok func(d playDisplay) bool) playDisplay {
	r.t.Helper()
	return r.seeWithin(5*time.Second, what, ok)
}

func (r *playerRig) seeWithin(patience time.Duration, what string, ok func(d playDisplay) bool) playDisplay {
	r.t.Helper()
	var d playDisplay
	for end := time.Now().Add(patience); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if d = r.display(); ok(d) {
			playerTextsKnown(r.t, d)
			return d
		}
	}
	r.t.Fatalf("timed out waiting for %s; the display is %+v, the timers %v", what, d, r.clock.waits())
	return d
}

func (r *playerRig) seeEntry(n int) playDisplay {
	r.t.Helper()
	return r.see(fmt.Sprintf("the screen of entry %d", n), func(d playDisplay) bool { return d.entry == n && d.grid != nil })
}

func (r *playerRig) seeLine(line string) playDisplay {
	r.t.Helper()
	return r.see(fmt.Sprintf("the line %q", line), func(d playDisplay) bool { return d.line == line })
}

func (r *playerRig) seeState(state string) playDisplay {
	r.t.Helper()
	return r.see(fmt.Sprintf("the state %q", state), func(d playDisplay) bool { return d.state == state })
}

// pass waits until the player waits for d, and lets that time go by.
func (r *playerRig) pass(d time.Duration) {
	r.t.Helper()
	r.waitsFor(d)
	r.clock.advance(d)
}

func (r *playerRig) waitsFor(d time.Duration) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if slices.Equal(r.clock.waits(), []time.Duration{d}) {
			return
		}
	}
	r.t.Fatalf("the player waits for %v, not for %v; the display is %+v", r.clock.waits(), d, r.display())
}

// write writes a segment of launch with recs, whose last write is at mtime. It
// returns its path's name.
func (r *playerRig) write(launch wire.LaunchID, start, mtime time.Time, recs ...leadrecord.Record) string {
	r.t.Helper()
	h := playSourceHeader(r.recordingsFixture, start)
	h.Launch = launch
	data, _ := playSourceBytes(r.t, h, recs)
	name := recorder.SegmentName(start)
	r.file(name, data, mtime)
	return name
}

// short writes a segment of one screen, which shows text, and a record a
// second later, which is waited for.
func (r *playerRig) short(launch wire.LaunchID, start time.Time, text string) string {
	r.t.Helper()
	return r.write(launch, start, start.Add(time.Second), r.screen(0, text), playerRec(time.Second, r.h.check(uint64(len(text)))))
}

// screen is a snapshot of text at the position of its length.
func (r *playerRig) screen(at time.Duration, text string) leadrecord.Record {
	return playerRec(at, r.h.snapshot(uint64(len(text)), []byte(text)))
}

func playerRec(at time.Duration, f wire.Frame) leadrecord.Record {
	return leadrecord.Record{At: at, Frame: f}
}

// playerLaunch is the launch number n beside the row's.
func playerLaunch(n int) wire.LaunchID {
	return wire.LaunchID{Epoch: uint64(20 + n), Intent: strings.Repeat(fmt.Sprintf("%x", n), 32)}
}

// playerTexts matches the texts that a display may have: those of playTexts,
// with a count, a duration or a time between or after the fixed parts.
var playerTexts = sync.OnceValue(func() *regexp.Regexp {
	var parts []string
	for _, text := range playTexts {
		parts = append(parts, regexp.QuoteMeta(text))
	}
	part := "(?:" + strings.Join(parts, "|") + ")"
	return regexp.MustCompile(`^` + part + `(?:[0-9][-0-9:TZ]*` + part + `?)?$`)
})

func playerTextsKnown(t *testing.T, d playDisplay) {
	t.Helper()
	for _, text := range []string{d.state, d.line} {
		if text != "" && !playerTexts().MatchString(text) {
			t.Errorf("the text %q is not made of playTexts", text)
		}
	}
}

func (d playDisplay) text() string { return gridText(d.grid) }

func TestPlaybackPlays(t *testing.T) {
	r := newPlayerRig(t)
	start := r.now.Add(-time.Hour)
	r.short(r.wireLaunch(), start.Add(-time.Hour), "older")
	r.write(r.wireLaunch(), start, start.Add(20*time.Second),
		r.screen(5*time.Millisecond, "NEW"),
		playerRec(405*time.Millisecond, r.h.output(3, "one")),
		playerRec(405*time.Millisecond, r.h.output(6, "two")),
		playerRec(1005*time.Millisecond, r.h.size(100, 30)),
		playerRec(9005*time.Millisecond, r.h.check(9)),
		playerRec(10*time.Second, r.h.output(9, "end")),
	)
	want := []string{"invalidate", "restore NEW", "feed one", "feed two", "resize 30x100", "feed end"}

	t.Run("at speed 1", func(t *testing.T) {
		r.clock.auto = func(time.Duration) bool { return true }
		r.open()
		d := r.seeLine(playLineEnd + r.now.Format(recordedLayout))
		if got := r.opener.last(t).log(); !slices.Equal(got, want) {
			t.Errorf("the sink was called %q, want %q", got, want)
		}
		waits := []time.Duration{400 * time.Millisecond, 600 * time.Millisecond, time.Second, 995 * time.Millisecond}
		if got := r.clock.allAsked(); !slices.Equal(got, waits) {
			t.Errorf("waited %v, want %v", got, waits)
		}
		if d.speed != 1 || d.entry != 2 || d.entries != 2 || d.launch != 1 || d.launches != 1 || !d.paused || d.state != playPaused ||
			!d.at.Equal(start.Add(10*time.Second)) || d.epoch != r.launch.Epoch || d.intent != r.launch.Intent || d.role != playSourceLead {
			t.Errorf("at the end: %+v", d)
		}
		if d.text() != "NEWonetwoend" {
			t.Errorf("at the end the screen is %q", d.text())
		}
		if n := r.opener.opens(); n != 1 {
			t.Errorf("%d sinks were opened", n)
		}
		r.p.close()
		r.waitIdle()
	})

	t.Run("at each speed", func(t *testing.T) {
		r.clock.auto = nil
		p := r.open()
		r.waitsFor(400 * time.Millisecond)
		if d := r.display(); d.state != playPlaying || d.entry != 2 || d.speed != 1 || d.paused || !d.at.Equal(start.Add(5*time.Millisecond)) {
			t.Errorf("at the start: %+v", d)
		}
		p.key('+')
		r.waitsFor(200 * time.Millisecond)
		// A change of the speed keeps what is over of the wait.
		r.clock.advance(50 * time.Millisecond)
		p.key('+')
		r.pass(50 * time.Millisecond)
		// The second record of that time waits for nothing.
		r.waitsFor(150 * time.Millisecond)
		if d := r.display(); !d.at.Equal(start.Add(405 * time.Millisecond)) {
			t.Errorf("after two records of one time: %+v", d)
		}
		p.key('+')
		r.pass(75 * time.Millisecond)
		// 8 s at speed 8 are the whole second, not shortened.
		r.waitsFor(time.Second)
		if d := r.display(); d.state != playPlaying || d.speed != 8 {
			t.Errorf("a wait of exactly a second: %+v", d)
		}
		r.clock.advance(time.Second)
		r.pass(995 * time.Millisecond / 8)
		r.seeState(playPaused)
	})

	// As the desk opens one, with the real time.
	t.Run("by the clock", func(t *testing.T) {
		r := newPlayerRig(t)
		r.write(r.wireLaunch(), start, start, r.screen(0, "NEW"),
			playerRec(100*time.Millisecond, r.h.output(3, "one")), playerRec(300*time.Millisecond, r.h.output(6, "two")))
		began := time.Now()
		p, err := r.src.openPlayback(r.opener.open, r.row, 24, 80)
		if err != nil {
			t.Fatal(err)
		}
		r.p = p
		d := r.see("the end", func(d playDisplay) bool { return strings.HasPrefix(d.line, playLineEnd) })
		if took := time.Since(began); took < 300*time.Millisecond || d.text() != "NEWonetwo" {
			t.Errorf("after %v: %+v %q", took, d, d.text())
		}
	})
}

func TestPlaybackKeys(t *testing.T) {
	t.Run("the keys", func(t *testing.T) {
		p := &playback{keys: make(chan byte, playKeys)}
		for b := range 256 {
			k := byte(b)
			if want := strings.IndexByte(" []{}()+-", k) >= 0; playKey(k) != want {
				t.Errorf("playKey(%q) is %v", k, !want)
			} else if !want {
				p.key(k)
			}
		}
		if n := len(p.keys); n != 0 {
			t.Errorf("%d other bytes reached the player", n)
		}
		// Nothing reads the channel here, so a key that waits would hang.
		for range playKeys + 5 {
			p.key('+')
		}
		if n := len(p.keys); n != playKeys {
			t.Errorf("%d keys wait", n)
		}
	})

	// jumps is a player whose entries have these launches; 0 is no segment.
	jumps := func(launches ...int) *playRun {
		return &playRun{launches: launches, cat: playCatalog{entries: make([]playEntry, len(launches))}}
	}
	t.Run("the entry of a jump", func(t *testing.T) {
		for _, tc := range []struct {
			run  *playRun
			key  byte
			want []int // for each entry, or -1
		}{
			{jumps(1, 1, 2, 0, 3, 3), '}', []int{1, 2, 3, 4, 5, -1}},
			{jumps(1, 1, 2, 0, 3, 3), '{', []int{-1, 0, 1, 2, 3, 4}},
			{jumps(1, 1, 2, 0, 3, 3), ')', []int{2, 2, 4, 4, -1, -1}},
			{jumps(1, 1, 2, 0, 3, 3), '(', []int{-1, 0, 0, 2, 2, 4}},
			{jumps(0, 1, 0), ')', []int{1, -1, -1}},
			{jumps(0, 1, 0), '(', []int{-1, -1, 1}},
			{jumps(1), '}', []int{-1}},
			{jumps(1), '{', []int{-1}},
			{jumps(1), ' ', []int{-1}},
		} {
			for at, want := range tc.want {
				tc.run.entry = at
				got, ok := tc.run.jump(tc.key)
				if !ok {
					got = -1
				}
				if got != want {
					t.Errorf("%q in %v from %d goes to %d, want %d", tc.key, tc.run.launches, at, got, want)
				}
			}
		}
	})

	t.Run("segments and launches", func(t *testing.T) {
		r := newPlayerRig(t)
		at := func(i int) time.Time { return r.now.Add(time.Duration(i-10) * time.Hour) }
		r.short(playerLaunch(1), at(1), "s1")
		r.short(playerLaunch(1), at(2), "s2")
		r.short(playerLaunch(2), at(3), "s3")
		r.file(recorder.SegmentName(at(4)), []byte("no segment"), at(4))
		r.short(playerLaunch(3), at(5), "s5")
		r.short(playerLaunch(3), at(6), "s6")
		p := r.open()
		d := r.seeEntry(6)
		if d.entries != 6 || d.launches != 3 || d.unreadable != 1 || d.launch != 3 {
			t.Fatalf("the newest entry: %+v", d)
		}
		launches := []int{1, 1, 2, 0, 3, 3}
		// Each step is a key and the entry it goes to, or 0 for none.
		for _, step := range []struct {
			key  byte
			want int
		}{
			{'}', 0}, {')', 0}, {'(', 5}, {'(', 3}, {'(', 1}, {'(', 0}, {'{', 0},
			{'}', 2}, {')', 3}, {'}', 4}, {'}', 5}, {'{', 4}, {')', 5}, {'{', 4}, {'(', 3}, {')', 5}, {'}', 6},
		} {
			before := r.display()
			p.key(step.key)
			if step.want == 0 {
				// The key after it shows that it was dealt with.
				p.key('+')
				d := r.see("a speed", func(d playDisplay) bool { return d.speed == 2 })
				if d.entry != before.entry || d.line != before.line || d.grid == nil {
					t.Errorf("%q at an end: %+v", step.key, d)
				}
				p.key('-')
				r.see("a speed", func(d playDisplay) bool { return d.speed == 1 })
				continue
			}
			d := r.see("the entry", func(d playDisplay) bool { return d.entry == step.want })
			if d.launch != launches[step.want-1] {
				t.Errorf("entry %d has launch %d", step.want, d.launch)
			}
			r.pass(playKeyWait)
			if step.want == 4 {
				if d := r.seeLine(playLineUnreadable); d.grid != nil || d.epoch != 0 || d.intent != "" || !d.at.Equal(at(4)) {
					t.Errorf("the unreadable entry: %+v", d)
				}
				continue
			}
			if d := r.seeEntry(step.want); d.text() != fmt.Sprintf("s%d", step.want) || d.epoch != uint64(20+d.launch) || d.state != playPlaying {
				t.Errorf("entry %d: %+v %q", step.want, d, d.text())
			}
		}
	})

	// The only segment, with records at these seconds.
	moves := func(t *testing.T) (*playerRig, time.Time) {
		r := newPlayerRig(t)
		start := r.now.Add(-time.Hour)
		recs := []leadrecord.Record{r.screen(0, "0")}
		for i, at := range []time.Duration{30, 60, 90, 150} {
			recs = append(recs, playerRec(at*time.Second, r.h.output(uint64(i+1), fmt.Sprint(i+1))))
		}
		r.write(r.wireLaunch(), start, start.Add(150*time.Second), recs...)
		return r, start
	}
	t.Run("minutes", func(t *testing.T) {
		r, start := moves(t)
		p := r.open()
		r.seeEntry(1)
		p.key(' ') // the moves of a paused play stay where they end
		r.seeState(playPaused)
		for i, step := range []struct {
			key    byte
			second time.Duration
			text   string
			line   string
		}{
			{'[', 0, "0", playLineFirst},
			{']', 60, "012", playLineFirst},
			{']', 150, "01234", playLineFirst},
			{'[', 90, "0123", playLineFirst},
			{'[', 30, "01", playLineFirst},
			{'[', 0, "0", playLineFirst},
			{'[', 0, "0", playLineFirst},
			{']', 60, "012", playLineFirst},
			{']', 150, "01234", playLineFirst},
			{']', 150, "01234", playLineEnd + r.now.Format(recordedLayout)},
			{']', 150, "01234", playLineEnd + r.now.Format(recordedLayout)},
			{' ', 150, "01234", playLineEnd + r.now.Format(recordedLayout)},
			{'[', 90, "0123", playLineFirst},
		} {
			before := r.opener.last(t).log()
			p.key(step.key)
			// The key after it shows that it was dealt with.
			speed := 2 - i%2
			p.key("+-"[i%2])
			d := r.see(fmt.Sprintf("step %d", i), func(d playDisplay) bool {
				return d.speed == speed && d.state == playPaused && d.grid != nil
			})
			if !d.at.Equal(start.Add(step.second*time.Second)) || d.text() != step.text || d.line != step.line {
				t.Errorf("step %d, %q: %+v %q", i, step.key, d, d.text())
			}
			if after := r.opener.last(t).log(); step.key == '[' && !slices.Equal(after[len(before):len(before)+2], []string{"invalidate", "restore 0"}) {
				t.Errorf("step %d, %q: the sink was called %q", i, step.key, after[len(before):])
			}
		}
		if n := r.done(playFileOpen); n != 1 {
			t.Errorf("the segment was opened %d times", n)
		}
		if asked := r.clock.allAsked(); len(asked) != 1 {
			t.Errorf("the paused play waited for %v", asked)
		}
	})
	t.Run("a minute past the end", func(t *testing.T) {
		r := newPlayerRig(t)
		r.short(r.wireLaunch(), r.now.Add(-2*time.Hour), "s1")
		r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s2")
		p := r.open()
		r.seeEntry(2)
		p.key('{')
		r.pass(playKeyWait)
		r.seeEntry(1)
		p.key(']')
		if d := r.seeEntry(2); d.text() != "s2" {
			t.Errorf("%+v", d)
		}
	})
	t.Run("two moves at once", func(t *testing.T) {
		r, start := moves(t)
		p := r.open()
		r.seeEntry(1)
		p.key(' ')
		r.seeState(playPaused)
		// Hold the move in its first record, so that the second key comes
		// while it runs.
		r.opener.feed.close()
		p.key(']')
		waitFor(t, "the move", r.opener.feed.held)
		p.key(']')
		r.opener.feed.open()
		d := r.see("the end of the move", func(d playDisplay) bool { return d.state == playPaused && d.grid != nil })
		if !d.at.Equal(start.Add(150 * time.Second)) {
			t.Errorf("two minutes on: %+v", d)
		}
	})
	t.Run("speed and pause", func(t *testing.T) {
		r, start := moves(t)
		p := r.open()
		r.waitsFor(time.Second)
		speed := 1
		for _, k := range "-++++++-" + "---" {
			p.key(byte(k))
			if k == '+' {
				speed = min(8, speed*2)
			} else {
				speed = max(1, speed/2)
			}
			r.see("the speed", func(d playDisplay) bool { return d.speed == speed })
		}
		r.waitsFor(time.Second)
		r.clock.advance(400 * time.Millisecond)
		p.key(' ')
		if d := r.see("a pause", func(d playDisplay) bool { return d.paused }); d.state != playPaused || d.grid == nil {
			t.Errorf("paused: %+v", d)
		}
		r.clock.advance(time.Hour)
		if w := r.clock.waits(); len(w) != 0 {
			t.Errorf("the paused play waits for %v", w)
		}
		p.key(' ')
		r.pass(600 * time.Millisecond)
		r.see("the next record", func(d playDisplay) bool { return d.at.Equal(start.Add(30*time.Second)) && !d.paused })
	})
	// The end of the recording pauses it too, until a key goes elsewhere. A pause
	// of the owner's own stays.
	t.Run("a key from the end", func(t *testing.T) {
		for _, own := range []bool{false, true} {
			for _, k := range "[{(" {
				t.Run(fmt.Sprintf("%c, paused %v", k, own), func(t *testing.T) {
					r := newPlayerRig(t)
					r.short(playerLaunch(1), r.now.Add(-2*time.Hour), "s1")
					r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s2")
					p := r.open()
					r.waitsFor(time.Second)
					if own {
						p.key(' ')
						r.seeState(playPaused)
						p.key(']') // the segment has no minute more
					} else {
						r.clock.advance(time.Second)
					}
					end := r.seeLine(playLineEnd + r.now.Format(recordedLayout))
					if !end.paused || end.state != playPaused {
						t.Errorf("at the end: %+v", end)
					}
					// A space there changes nothing, now or later.
					p.key(' ')
					entry := 2
					p.key(byte(k))
					if k != '[' {
						entry = 1
						r.pass(playKeyWait)
					}
					want := playPlaying
					if own {
						want = playPaused
					}
					d := r.see("the screen", func(d playDisplay) bool {
						return d.entry == entry && d.grid != nil && !strings.HasPrefix(d.line, playLineEnd)
					})
					if d.state != want || d.paused != own {
						t.Errorf("after the key: %+v, want the state %q", d, want)
					}
					if own {
						if w := r.clock.waits(); len(w) != 0 {
							t.Errorf("the paused play waits for %v", w)
						}
						return
					}
					r.waitsFor(time.Second) // for the next record
				})
			}
		}
	})
	t.Run("a paused play shows the entry a key goes to", func(t *testing.T) {
		r := newPlayerRig(t)
		r.short(r.wireLaunch(), r.now.Add(-2*time.Hour), "s1")
		r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s2")
		p := r.open()
		r.seeEntry(2)
		p.key(' ')
		p.key('{')
		r.pass(playKeyWait)
		if d := r.seeEntry(1); d.state != playPaused || d.text() != "s1" {
			t.Errorf("%+v", d)
		}
	})
}

// damage changes a byte near the end of a file.
func (r *playerRig) damage(name string, mtime time.Time) {
	r.t.Helper()
	r.change(name, mtime, func(b []byte) []byte { b[len(b)-3] ^= 0xff; return b })
}

func (r *playerRig) cut(name string, mtime time.Time) {
	r.t.Helper()
	r.change(name, mtime, func(b []byte) []byte { return b[:len(b)-3] })
}

func (r *playerRig) change(name string, mtime time.Time, f func([]byte) []byte) {
	r.t.Helper()
	b, err := os.ReadFile(r.path(name))
	if err != nil {
		r.t.Fatal(err)
	}
	r.file(name, f(b), mtime)
}

func TestPlaybackMarks(t *testing.T) {
	const hour = time.Hour
	// Every case has the entry it is about at place 2 of 3, unless it says
	// otherwise, and begins with a play of that entry by a key.
	type rig = *playerRig
	first := func(r rig) { r.short(playerLaunch(1), r.now.Add(-9*hour), "first") }
	last := func(r rig) { r.short(playerLaunch(1), r.now.Add(-hour), "last") }
	middle := func(r rig, recs ...leadrecord.Record) string {
		first(r)
		last(r)
		at := r.now.Add(-5 * hour)
		return r.write(playerLaunch(1), at, at.Add(time.Second), append([]leadrecord.Record{r.screen(0, "SCREEN")}, recs...)...)
	}
	listed := playLineEnd + "2026-03-04T05:06:07Z"
	var lines []string
	for _, tc := range []struct {
		name  string
		make  func(r rig)
		keys  string // to the entry
		line  string
		at    time.Duration // the line's time, after the entry's start
		blank bool
		ends  bool // the line ends the entry
		pass  time.Duration
	}{
		{name: "a gap", make: func(r rig) { middle(r, playerRec(hour, r.h.check(6))) }, keys: "{",
			line: "nothing recorded for about 3:59:59 before this segment"},
		{name: "a gap of a second", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.short(playerLaunch(1), at.Add(-2*time.Second), "a")
			r.short(playerLaunch(1), at, "b")
		}, line: "nothing recorded for about 0:00:01 before this segment"},
		{name: "a gap under a second", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.short(playerLaunch(1), at.Add(-1999*time.Millisecond), "a")
			r.short(playerLaunch(1), at, "b")
		}, line: ""},
		{name: "one millisecond", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.write(playerLaunch(1), at.Add(-hour), at.Add(300*time.Microsecond), r.screen(0, "a"))
			r.short(playerLaunch(1), at, "b")
		}, line: ""},
		{name: "an overlap", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.write(playerLaunch(1), at.Add(-hour), at.Add(time.Millisecond), r.screen(0, "a"))
			r.short(playerLaunch(1), at, "b")
		}, line: "times overlap with the segment before"},
		{name: "after an unreadable entry", make: func(r rig) {
			middle(r, playerRec(hour, r.h.check(6)))
			r.file(recorder.SegmentName(r.now.Add(-6*hour)), []byte("no segment"), r.now)
		}, keys: "{", line: "the entry before this one could not be read"},
		{name: "after another format", make: func(r rig) {
			middle(r, playerRec(hour, r.h.check(6)))
			r.otherFormat(r.now.Add(-6 * hour))
		}, keys: "{", line: "the entry before this one could not be read"},
		{name: "another launch", make: func(r rig) {
			first(r)
			r.short(playerLaunch(2), r.now.Add(-hour), "b")
		}, line: "another launch starts here"},
		{name: "the first", make: func(r rig) { first(r); last(r) }, keys: "{", line: "first segment listed"},
		{name: "unreadable", make: func(r rig) {
			first(r)
			last(r)
			r.file(recorder.SegmentName(r.now.Add(-5*hour)), []byte("no segment"), r.now)
		}, keys: "{", line: "segment could not be read", blank: true, ends: true},
		{name: "another format", make: func(r rig) {
			first(r)
			last(r)
			r.otherFormat(r.now.Add(-5 * hour))
		}, keys: "{", line: "segment of another format version: not shown", blank: true, ends: true},
		{name: "a resync", make: func(r rig) {
			middle(r, playerRec(500*time.Millisecond, r.h.notice(wire.ReasonResync)), playerRec(time.Second, r.h.snapshot(9, []byte("AGAIN"))))
		}, keys: "{", pass: 500 * time.Millisecond, line: "resync: output is missing here", at: 500 * time.Millisecond, blank: true},
		{name: "a long time without a record", make: func(r rig) {
			middle(r, playerRec(2*time.Minute+time.Second, r.h.output(6, "x")), playerRec(hour, r.h.check(7)))
		}, keys: "{", pass: time.Second, line: "no record for 0:02:01 here", at: 2*time.Minute + time.Second},
		{name: "cut off", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.cut(middle(r, playerRec(500*time.Millisecond, r.h.output(6, "x")), playerRec(time.Second, r.h.output(7, "yyyyyyy"))), at)
		}, keys: "{", pass: 500 * time.Millisecond, line: "last record cut off", at: 500 * time.Millisecond, ends: true},
		{name: "damaged", make: func(r rig) {
			at := r.now.Add(-5 * hour)
			r.damage(middle(r, playerRec(500*time.Millisecond, r.h.output(6, "x")), playerRec(time.Second, r.h.output(7, "yyyyyyy"))), at)
		}, keys: "{", pass: 500 * time.Millisecond, line: "segment damaged here: the rest is not shown", at: 500 * time.Millisecond, ends: true},
		{name: "a broken rule", make: func(r rig) {
			middle(r, playerRec(500*time.Millisecond, r.h.output(99, "x")))
		}, keys: "{", pass: 500 * time.Millisecond, line: "segment breaks the stream's rules here: the rest is not shown", at: 500 * time.Millisecond, ends: true},
		{name: "the lead's end", make: func(r rig) {
			middle(r, playerRec(500*time.Millisecond, r.h.exit()))
		}, keys: "{", pass: 500 * time.Millisecond, line: "the holder reported the lead's end here", at: 500 * time.Millisecond, ends: true},
		{name: "oversized", make: func(r rig) {
			middle(r, playerRec(time.Second, r.h.output(6, strings.Repeat("x", 40000))))
			r.env.segment = 8 << 10
		}, keys: "{", line: "segment over the size limit: the rest is not shown", ends: true},
		{name: "no screen", make: func(r rig) {
			first(r)
			last(r)
			r.segment(playerLaunch(1), r.now.Add(-5*hour), r.now.Add(-5*hour))
		}, keys: "{", line: "nothing to show in this segment", blank: true, ends: true},
		{name: "the end", make: func(r rig) { first(r); last(r) }, pass: time.Second, line: listed, at: time.Second},
		{name: "the end, cut off", make: func(r rig) {
			first(r)
			at := r.now.Add(-hour)
			r.cut(r.write(playerLaunch(1), at, at, r.screen(0, "SCREEN"), playerRec(time.Second, r.h.output(6, "yyyyyyy"))), at)
		}, line: listed},
	} {
		lines = append(lines, tc.line)
		t.Run(tc.name, func(t *testing.T) {
			r := newPlayerRig(t)
			tc.make(r)
			p := r.open()
			d := r.see("the newest segment", func(d playDisplay) bool { return d.entry > 0 && d.entry == d.entries && d.grid != nil })
			at := d.entry - len(tc.keys)
			for _, k := range tc.keys {
				p.key(byte(k))
				r.pass(playKeyWait)
			}
			if tc.pass > 0 {
				r.pass(tc.pass)
			}
			d = r.see(fmt.Sprintf("the line %q", tc.line), func(d playDisplay) bool {
				return d.entry == at && d.line == tc.line && (d.grid == nil) == tc.blank
			})
			played := tc.at
			if tc.line == playLineBroken {
				played = 0 // the record was not given to the renderer
			}
			if start := r.starts()[at-1]; !d.lineAt.Equal(start.Add(tc.at)) || !d.at.Equal(start.Add(played)) {
				t.Errorf("the line is about %v and the play is at %v, want %v and %v", d.lineAt, d.at, start.Add(tc.at), start.Add(played))
			}
			if tc.ends {
				// The last screen stays for two seconds.
				r.waitsFor(playHold)
				r.clock.advance(playHold - time.Millisecond)
				if d := r.display(); d.entry != at || d.line != tc.line || (d.grid == nil) != tc.blank {
					t.Errorf("in the hold: %+v", d)
				}
				r.clock.advance(time.Millisecond)
				d := r.seeEntry(at + 1)
				// Forward play and a key show the same line before the next.
				p.key('{')
				r.pass(playKeyWait)
				r.see("the entry again", func(d playDisplay) bool { return d.entry == at })
				p.key('}')
				r.pass(playKeyWait)
				if again := r.seeEntry(at + 1); again.line != d.line {
					t.Errorf("a key shows %q, forward play %q", again.line, d.line)
				}
			}
			if strings.HasPrefix(tc.line, playLineEnd) {
				if !d.paused || d.state != playPaused || len(r.clock.waits()) != 0 {
					t.Errorf("at the end: %+v, waiting for %v", d, r.clock.waits())
				}
			}
		})
	}

	// At the end of the last entry a line that ends it stays for the hold, and
	// then comes the line of the end.
	t.Run("the last entry ends with a line", func(t *testing.T) {
		r := newPlayerRig(t)
		at := r.now.Add(-hour)
		r.write(playerLaunch(1), at, at, r.screen(0, "SCREEN"), playerRec(0, r.h.exit()))
		r.open()
		r.seeLine(playLineExit)
		r.pass(playHold)
		if d := r.seeLine(listed); d.text() != "SCREEN" || !d.paused {
			t.Errorf("%+v", d)
		}
	})
	t.Run("a key ends the hold", func(t *testing.T) {
		for _, k := range " +-][" {
			r := newPlayerRig(t)
			first(r)
			last(r)
			r.file(recorder.SegmentName(r.now.Add(-5*hour)), []byte("no segment"), r.now)
			p := r.open()
			r.seeEntry(3)
			p.key('{')
			r.pass(playKeyWait)
			r.seeLine(playLineUnreadable)
			r.waitsFor(playHold)
			p.key(byte(k))
			if d := r.seeEntry(3); d.paused {
				t.Errorf("after %q: %+v", k, d)
			}
		}
	})
	t.Run("every line has a case", func(t *testing.T) {
		all := strings.Join(lines, "\n")
		for _, text := range playTexts[slices.Index(playTexts, playLineBefore):] {
			if !strings.Contains(all, text) {
				t.Errorf("no case shows %q", text)
			}
		}
	})
}

// starts are the starts of the folder's segments, in order.
func (r *playerRig) starts() []time.Time {
	r.t.Helper()
	entries, err := os.ReadDir(r.path(""))
	if err != nil {
		r.t.Fatal(err)
	}
	var out []time.Time
	for _, e := range entries {
		out = append(out, playNameStart(e.Name()))
	}
	return out
}

// otherFormat writes a segment of another format version.
func (r *playerRig) otherFormat(start time.Time) {
	r.t.Helper()
	b := header(r.t, playSourceLead, playerLaunch(1), start)
	b[11] = 2
	r.file(recorder.SegmentName(start), b, start)
}

func TestPlaybackNoLeadText(t *testing.T) {
	const marker = "MARKER"
	r := newPlayerRig(t)
	frame := func(typ byte) func(b []byte, err error) wire.Frame {
		return func(b []byte, err error) wire.Frame { return r.h.frame(typ, b, err) }
	}
	notice := func(reason wire.Reason) wire.Frame {
		return frame(wire.TypeNotice)(wire.EncodeNotice(wire.Notice{Reason: reason, Text: marker}))
	}
	at := r.now.Add(-time.Hour)
	write := func(start time.Time, launch wire.LaunchID, end wire.Frame) {
		r.write(launch, start, start,
			r.screen(0, marker+" SCREEN"),
			playerRec(time.Second, notice(wire.ReasonWriterChanged)),
			playerRec(2*time.Second, frame(wire.TypeState)(wire.EncodeState(wire.State{Idle: wire.IdleUnknown, Facts: unknownFacts, Title: marker}))),
			playerRec(3*time.Second, frame(wire.TypeRole)(wire.EncodeRole(wire.RoleInfo{Role: wire.RoleViewer, WriterName: marker, WriterPID: 1, WriterCommand: marker}))),
			playerRec(4*time.Second, notice(wire.ReasonResync)),
			playerRec(5*time.Second, r.h.snapshot(40, []byte(marker+" AGAIN"))),
			playerRec(6*time.Second, end))
	}
	write(at.Add(-time.Hour), playerLaunch(1), frame(wire.TypeRole)(wire.EncodeRole(wire.RoleInfo{Role: wire.RoleWriter, WriterName: marker, WriterPID: 1, WriterCommand: marker})))
	write(at, playerLaunch(2), frame(wire.TypeExit)(wire.EncodeExit(wire.Exit{Facts: unknownFacts, Counters: map[string]uint64{}, LastScreen: marker})))
	// A file name is not shown either.
	r.file(marker+recordingSegmentSuffix, nil, r.now)

	inGrid := 0
	look := func(d playDisplay) {
		t.Helper()
		playerTextsKnown(t, d)
		if strings.Contains(d.text(), marker) {
			inGrid++
		}
		d.grid = nil
		if s := fmt.Sprintf("%+v", d); strings.Contains(s, marker) || strings.Contains(s, recordingSegmentSuffix) || strings.Contains(s, r.root) {
			t.Errorf("the display holds a lead's text or a path: %s", s)
		}
	}
	p := r.open()
	look(r.seeEntry(2))
	p.key('{')
	r.pass(playKeyWait)
	look(r.seeEntry(1))
	for _, line := range []string{playLineBroken, playLineExit} {
		for range 6 {
			look(r.display())
			r.pass(time.Second)
		}
		look(r.seeLine(line))
		r.pass(playHold)
	}
	look(r.see("the end", func(d playDisplay) bool { return strings.HasPrefix(d.line, playLineEnd) }))
	if inGrid < 5 {
		t.Errorf("the marker was in only %d grids", inGrid)
	}
}

// watch looks at the display without a pause until stop is called, which
// returns how many it saw.
func (r *playerRig) watch(look func(d playDisplay)) (stop func() int) {
	quit, done, n := make(chan struct{}), make(chan struct{}), 0
	go func() {
		defer close(done)
		for {
			select {
			case <-quit:
				return
			default:
				look(r.display())
				n++
			}
		}
	}()
	return func() int { close(quit); <-done; return n }
}

func TestPlaybackSegmentKeyEmptiesPane(t *testing.T) {
	r := newPlayerRig(t)
	r.opener.stale = true
	r.short(r.wireLaunch(), r.now.Add(-3*time.Hour), "s1")
	r.short(r.wireLaunch(), r.now.Add(-2*time.Hour), "s2")
	r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s3")
	p := r.open()
	r.seeEntry(3)
	sink := r.opener.last(t)
	r.opener.silent.Store(true)

	from, wrong := 3, 0
	for i, step := range []struct {
		key byte
		to  int
	}{{'{', 2}, {'{', 1}, {'}', 2}, {'(', 1}} {
		answered := false
		var mu sync.Mutex
		left := false
		stop := r.watch(func(d playDisplay) {
			mu.Lock()
			defer mu.Unlock()
			left = left || d.entry == step.to
			switch {
			case d.grid == nil:
			case d.entry == from && !left && d.text() == fmt.Sprintf("s%d", from):
			case d.entry == step.to && answered && d.text() == fmt.Sprintf("s%d", step.to):
			default:
				if wrong++; wrong < 5 {
					t.Errorf("step %d: entry %d with the grid %q, answered %v", i, d.entry, d.text(), answered)
				}
			}
		})
		calls := len(sink.log())
		p.key(step.key)
		r.pass(playKeyWait)
		waitFor(t, "the snapshot", func() bool { return len(sink.log()) == calls+2 })
		// The sink still gives its old grid, and says that it has news.
		if _, grid := sink.display(); gridText(grid) != fmt.Sprintf("s%d", from) {
			t.Fatalf("the sink's grid is %q", gridText(grid))
		}
		sink.news()
		for range 100 {
			if d := r.display(); d.grid != nil || d.entry != step.to {
				t.Fatalf("before the answer: %+v", d)
			}
		}
		mu.Lock()
		answered = true
		mu.Unlock()
		sink.answer()
		r.seeEntry(step.to)
		if n := stop(); n == 0 {
			t.Error("the watch saw nothing")
		}
		from = step.to
		// The record after the snapshot is a check, which the sink never sees.
		r.waitsFor(time.Second)
	}

	// The whole load of another entry goes by inside one display, between its
	// copy and the read of the sink's grid.
	r.opener.silent.Store(false)
	sink.mu.Lock()
	sink.between = func() {
		p.key('}')
		r.pass(playKeyWait)
		if d := r.seeEntry(2); d.text() != "s2" {
			t.Errorf("%+v", d)
		}
	}
	sink.mu.Unlock()
	if d := r.display(); d.grid != nil {
		t.Errorf("entry %d with the grid %q", d.entry, d.text())
	}
	r.seeEntry(2)
}

func TestPlaybackMoveKeepsPaneBlank(t *testing.T) {
	r := newPlayerRig(t)
	r.opener.stale = true
	start := r.now.Add(-time.Hour)
	r.write(r.wireLaunch(), start, start, r.screen(0, "0"),
		playerRec(30*time.Second, r.h.output(1, "1")), playerRec(70*time.Second, r.h.output(2, "2")), playerRec(80*time.Second, r.h.output(3, "3")))
	p := r.open()
	r.seeEntry(1)
	p.key(' ')
	r.seeState(playPaused)
	sink := r.opener.last(t)
	r.opener.silent.Store(true)
	for _, step := range []struct {
		key    byte
		calls  int
		second time.Duration
		text   string
	}{{']', 2, 70, "012"}, {'[', 2, 0, "0"}, {']', 2, 70, "012"}} {
		calls := len(sink.log())
		p.key(step.key)
		r.seeState(playMoving)
		waitFor(t, "the operations of the move", func() bool { return len(sink.log()) == calls+step.calls })
		sink.news()
		for range 200 {
			if d := r.display(); d.grid != nil || d.state != playMoving {
				t.Fatalf("%q before the answer: %+v", step.key, d)
			}
		}
		sink.answer()
		d := r.seeState(playPaused)
		if d.text() != step.text || !d.at.Equal(start.Add(step.second*time.Second)) {
			t.Errorf("after %q: %+v %q", step.key, d, d.text())
		}
	}
}

func TestPlaybackHeldKeyReadsOnce(t *testing.T) {
	r := newPlayerRig(t)
	const entries = 25
	for i := range entries {
		r.short(r.wireLaunch(), r.now.Add(time.Duration(i-entries)*time.Hour), fmt.Sprintf("s%d", i+1))
	}
	p := r.open()
	r.seeEntry(entries)
	p.key('(')
	r.pass(playKeyWait)
	r.seeEntry(1)
	opened, calls := r.done(playFileOpen), len(r.opener.last(t).log())
	for i := range 20 {
		p.key('}')
		r.see("the next number", func(d playDisplay) bool { return d.entry == i+2 && d.grid == nil })
		if i%7 == 0 {
			// Time goes by between the keys, and each starts it again.
			r.waitsFor(playKeyWait)
			r.clock.advance(playKeyWait - time.Millisecond)
		}
	}
	if n := r.done(playFileOpen); n != opened {
		t.Errorf("%d segments were opened while the key was held", n-opened)
	}
	r.pass(playKeyWait)
	if d := r.seeEntry(21); d.text() != "s21" {
		t.Errorf("%+v", d)
	}
	if n := r.done(playFileOpen); n != opened+1 {
		t.Errorf("%d segments were opened, want 1", n-opened)
	}
	if got := r.opener.last(t).log()[calls:]; !slices.Equal(got, []string{"invalidate", "restore s21"}) {
		t.Errorf("the sink was called %q", got)
	}
}

func TestPlaybackQuietShortened(t *testing.T) {
	r := newPlayerRig(t)
	start := r.now.Add(-2 * time.Hour)
	r.write(r.wireLaunch(), start, start, r.screen(0, "0"),
		playerRec(time.Hour, r.h.output(1, "1")),
		playerRec(time.Hour+2*time.Minute, r.h.output(2, "2")),
		playerRec(time.Hour+2*time.Minute+500*time.Millisecond, r.h.output(3, "3")))
	r.open()
	d := r.seeState("quiet for 1:00:00 (shortened)")
	if d.line != playLineFirst || !d.at.Equal(start) || d.text() != "0" {
		t.Errorf("in the hole: %+v", d)
	}
	r.pass(time.Second)
	d = r.seeState("quiet for 0:02:00 (shortened)")
	// Two minutes are not more than two minutes: the line stays the one of
	// the hour.
	if d.line != "no record for 1:00:00 here" || !d.lineAt.Equal(start.Add(time.Hour)) || d.text() != "01" {
		t.Errorf("after the hole: %+v", d)
	}
	r.pass(time.Second)
	r.waitsFor(500 * time.Millisecond)
	if d := r.display(); d.state != playPlaying || d.line != "no record for 1:00:00 here" {
		t.Errorf("after two minutes: %+v", d)
	}
}

func TestPlaybackSinkFailure(t *testing.T) {
	setup := func(t *testing.T) *playerRig {
		r := newPlayerRig(t)
		for i, text := range []string{"s1", "s2", "s3"} {
			start := r.now.Add(time.Duration(i-5) * time.Hour)
			r.write(r.wireLaunch(), start, start, r.screen(0, text), playerRec(500*time.Millisecond, r.h.output(2, "x")), playerRec(time.Second, r.h.output(3, "y")))
		}
		r.open()
		r.seeEntry(3)
		return r
	}
	failure := func(t *testing.T, r *playerRig, state string, sink *playerSink) {
		t.Helper()
		d := r.seeState(state)
		if d.grid != nil || strings.Contains(d.line, "damaged") || strings.Contains(d.line, "rules") {
			t.Errorf("%+v", d)
		}
		waitFor(t, "the end of the failed sink", func() bool { return sink == nil || sink.closed() > 0 })
		// Only a segment or launch key goes on, and one without an entry
		// does not.
		reads, opens, asked := r.done(playFileRead), r.done(playFileOpen), r.opener.opens()
		for _, k := range " +-[]" {
			r.p.key(byte(k))
		}
		waitFor(t, "the keys to be read", func() bool { return len(r.p.keys) == 0 })
		r.clock.advance(time.Minute)
		if d := r.display(); d.state != state || d.speed != 1 || d.paused {
			t.Errorf("other keys: %+v", d)
		}
		if r.done(playFileRead) != reads || r.done(playFileOpen) != opens || r.opener.opens() != asked || !r.alive() {
			t.Error("the failed play went on")
		}
	}
	// afterDeath ends the sink of entry from while gate holds the goroutine,
	// presses keys and lets the goroutine go.
	afterDeath := func(t *testing.T, r *playerRig, sink *playerSink, gate *playerGate, from int) {
		t.Helper()
		sink.die()
		if d := r.display(); d.state != playFailed || d.entry != from || d.grid != nil {
			t.Fatalf("the failure: %+v", d)
		}
		opened := r.done(playFileOpen)
		for _, k := range " +{" {
			r.p.key(byte(k))
		}
		gate.open()
		r.see("the entry before", func(d playDisplay) bool { return d.entry == from-1 })
		r.pass(playKeyWait)
		d := r.seeEntry(from - 1)
		if d.text() != fmt.Sprintf("s%d", from-1) || d.state != playPlaying || d.paused || d.speed != 1 {
			t.Errorf("after the keys: %+v %q", d, d.text())
		}
		if n := r.opener.opens(); n != 2 || r.opener.last(t) == sink {
			t.Errorf("%d sinks were asked for", n)
		}
		if n := r.done(playFileOpen) - opened; n != 1 {
			t.Errorf("%d segments were opened after the failure", n)
		}
	}
	t.Run("a refused feed", func(t *testing.T) {
		r := setup(t)
		sink := r.opener.last(t)
		sink.setRefuse()
		r.pass(500 * time.Millisecond)
		failure(t, r, "recording view failed", sink)
		if n := r.done(playFileOpen); n != 1 {
			t.Errorf("%d segments were opened", n)
		}
		r.p.key('}') // the newest has none after it
		r.p.key('{')
		// The opener refuses while the sink before is not closed.
		r.pass(playKeyWait)
		if d := r.seeEntry(2); d.text() != "s2" || d.state != playPlaying {
			t.Errorf("%+v", d)
		}
		if n := r.opener.opens(); n != 2 || r.opener.last(t) == sink {
			t.Errorf("%d sinks were asked for", n)
		}
		// The first start and the one after the failure have the pane's size.
		size := [2]int{playerRows, playerCols}
		r.opener.mu.Lock()
		defer r.opener.mu.Unlock()
		if want := [][2]int{size, size}; !slices.Equal(r.opener.sizes, want) {
			t.Errorf("sinks of the sizes %v were asked for, want %v", r.opener.sizes, want)
		}
	})
	t.Run("an end by itself", func(t *testing.T) {
		r := setup(t)
		sink := r.opener.last(t)
		sink.die()
		failure(t, r, playFailed, sink)
	})
	t.Run("the state alone", func(t *testing.T) {
		r := setup(t)
		sink := r.opener.last(t)
		sink.mu.Lock()
		sink.state, sink.grid = StateNoConfine, nil
		sink.mu.Unlock()
		// The display does not wait for the goroutine to see it.
		if d := r.display(); d.state != playFailed || d.grid != nil {
			t.Errorf("%+v", d)
		}
		sink.news()
		failure(t, r, playFailed, sink)
	})
	// The failure is on the screen while the goroutine is still in a file
	// operation. A key pressed then is a key after the failure.
	for _, tc := range []struct {
		name string
		gate playFile
		hold func(r *playerRig) // from the first wait of entry 3 into the gate
		from int                // the entry that fails
	}{
		{"a key while a segment is opened", playFileOpen, func(r *playerRig) {
			r.p.key('{')
			r.pass(playKeyWait)
		}, 2},
		{"a key while a record is read", playFileRead, func(r *playerRig) { r.pass(500 * time.Millisecond) }, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := setup(t)
			r.waitsFor(500 * time.Millisecond)
			sink, gate := r.opener.last(t), r.gates[tc.gate]
			gate.close()
			tc.hold(r)
			waitFor(t, "the file operation", gate.held)
			afterDeath(t, r, sink, gate, tc.from)
		})
	}
	t.Run("a key while the end of a segment is read", func(t *testing.T) {
		r := setup(t)
		r.p.key('{')
		r.pass(playKeyWait)
		r.pass(500 * time.Millisecond)
		r.waitsFor(500 * time.Millisecond)
		sink, gate := r.opener.last(t), r.gates[playFileRead]
		gate.close()
		r.pass(500 * time.Millisecond)
		waitFor(t, "the file operation", gate.held)
		afterDeath(t, r, sink, gate, 2)
	})
	t.Run("an opener that refuses", func(t *testing.T) {
		r := setup(t)
		sink := r.opener.last(t)
		sink.die()
		r.seeState(playFailed)
		r.opener.setErr(errors.New("no process"))
		r.p.key('{')
		r.pass(playKeyWait)
		failure(t, r, playFailed, nil)
		r.opener.setErr(fmt.Errorf("wrapped: %w", ErrRestartCap))
		r.p.key('{')
		r.pass(playKeyWait)
		failure(t, r, "recording view failed: too many restarts", nil)
		r.opener.setErr(nil)
		r.p.key('}')
		r.pass(playKeyWait)
		r.seeEntry(2)
	})
}

func TestPlaybackBrokenSegment(t *testing.T) {
	r := newPlayerRig(t)
	r.env.segment = 16 << 10
	at := func(i int) time.Time { return r.now.Add(time.Duration(i-10) * time.Hour) }
	write := func(i int, end wire.Frame) string {
		return r.write(r.wireLaunch(), at(i), at(i), r.screen(0, fmt.Sprintf("s%d", i)), playerRec(500*time.Millisecond, end))
	}
	write(1, r.h.output(99, "x"))
	r.damage(write(2, r.h.output(2, "yyyyyyy")), at(2))
	r.cut(write(3, r.h.output(2, "yyyyyyy")), at(3))
	write(4, r.h.output(2, strings.Repeat("x", 60000)))
	write(5, r.h.check(2))
	p := r.open()
	r.seeEntry(5)
	p.key('(')
	r.pass(playKeyWait)
	r.pass(500 * time.Millisecond)
	for i, line := range []string{
		"segment breaks the stream's rules here: the rest is not shown",
		"segment damaged here: the rest is not shown",
		"last record cut off",
		"segment over the size limit: the rest is not shown",
	} {
		d := r.seeLine(line)
		if d.entry != i+1 || d.state != playPlaying || d.text() != fmt.Sprintf("s%d", i+1) {
			t.Errorf("%+v %q", d, d.text())
		}
		r.pass(playHold)
	}
	r.seeEntry(5)
	if r.opener.opens() != 1 || r.opener.last(t).closed() != 0 {
		t.Error("a broken segment ended the sink")
	}
	// A move into a broken end shows the last screen before it.
	p.key('(')
	r.pass(playKeyWait)
	r.seeEntry(1)
	p.key(']')
	if d := r.seeLine(playLineBroken); d.entry != 1 {
		t.Errorf("%+v", d)
	}
	r.waitsFor(playHold)
	if d := r.display(); d.text() != "s1" || d.state != playPlaying {
		t.Errorf("%+v", d)
	}
	p.key('[')
	if d := r.see("the start", func(d playDisplay) bool { return d.line == playLineFirst && d.grid != nil }); d.text() != "s1" {
		t.Errorf("%+v", d)
	}
}

func TestPlaybackCloseStartsNoRenderer(t *testing.T) {
	setup := func(t *testing.T) *playerRig {
		r := newPlayerRig(t)
		r.short(r.wireLaunch(), r.now.Add(-2*time.Hour), "s1")
		r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s2")
		return r
	}
	// accepted waits until a new recording is accepted, and closes that.
	accepted := func(t *testing.T, r *playerRig) {
		t.Helper()
		waitFor(t, "a new recording to be accepted", func() bool {
			p, err := r.src.openPlaybackIn(r.env, r.opener.open, r.row, 24, 80)
			if err == nil {
				r.p = p
			} else if err != errPlayBusy {
				t.Fatal(err)
			}
			return err == nil
		})
		r.p.close()
		r.waitIdle()
	}

	t.Run("in the catalog", func(t *testing.T) {
		for _, names := range []int{1, 3} { // names dealt with, of 2; 3 is the end
			r := setup(t)
			r.gates[playFileCatalog].close()
			r.open()
			waitFor(t, "the catalog", r.gates[playFileCatalog].held)
			r.gates[playFileName].close()
			r.gates[playFileCatalog].open()
			for range names - 1 {
				waitFor(t, "a name", r.gates[playFileName].held)
				held := r.gates[playFileName]
				n := r.done(playFileName)
				held.mu.Lock()
				shut := held.shut
				held.shut = make(chan struct{})
				held.mu.Unlock()
				close(shut)
				waitFor(t, "the next name", func() bool { return r.done(playFileName) == n+1 })
			}
			waitFor(t, "a name", r.gates[playFileName].held)
			r.p.close()
			if !r.alive() {
				t.Error("the goroutine ended while its read is held")
			}
			r.gates[playFileName].open()
			r.waitIdle()
			if n := r.opener.opens(); n != 0 {
				t.Errorf("after %d names: %d sinks were opened after the close", names, n)
			}
			if n := r.done(playFileName); n != names {
				t.Errorf("%d names were dealt with, %d before the close", n, names)
			}
			accepted(t, r)
		}
	})
	t.Run("right before a start", func(t *testing.T) {
		r := setup(t)
		p := &playback{ended: make(chan struct{})}
		p.close()
		run := &playRun{p: p, open: func() (playSink, error) { return r.opener.open(24, 80) }}
		if run.startSink() || run.sink != nil || r.opener.opens() != 0 {
			t.Errorf("a closed recording asked for %d sinks", r.opener.opens())
		}
	})
	t.Run("inside a start", func(t *testing.T) {
		r := setup(t)
		r.opener.start.close()
		r.open()
		waitFor(t, "the start", r.opener.start.held)
		r.p.close()
		if !r.alive() {
			t.Error("the goroutine ended inside the start")
		}
		r.opener.start.open()
		r.waitIdle()
		if n := r.opener.last(t).closed(); n == 0 {
			t.Error("the sink of a closed recording was not closed")
		}
		if n := r.opener.opens(); n != 1 {
			t.Errorf("%d sinks were asked for", n)
		}
		if calls := r.opener.last(t).log(); len(calls) != 0 {
			t.Errorf("the sink of a closed recording was called %q", calls)
		}
		accepted(t, r)
	})
	t.Run("a second recording", func(t *testing.T) {
		r := setup(t)
		r.open()
		r.seeEntry(2)
		opens, folders := r.opener.opens(), r.done(playFileFolder)
		if p, err := r.src.openPlaybackIn(r.env, r.opener.open, r.row, 24, 80); p != nil || err != errPlayBusy {
			t.Errorf("%v %v", p, err)
		}
		if p, err := r.src.openPlayback(r.opener.open, r.row, 24, 80); p != nil || err != errPlayBusy {
			t.Errorf("%v %v", p, err)
		}
		if r.opener.opens() != opens || r.done(playFileFolder) != folders {
			t.Error("a refused recording started something")
		}
	})
	t.Run("in the play", func(t *testing.T) {
		r := setup(t)
		r.open()
		r.seeEntry(2)
		r.p.key('{') // and its wait
		r.see("the entry", func(d playDisplay) bool { return d.entry == 1 })
		r.waitsFor(playKeyWait)
		sink := r.opener.last(t)
		r.p.close()
		if sink.closed() == 0 {
			t.Error("close left the sink open")
		}
		r.p.close() // once more does nothing
		r.waitIdle()
		if r.opener.opens() != 1 {
			t.Error("a sink was opened after the close")
		}
		accepted(t, r)
	})

	for _, tc := range []struct {
		name string
		make func(t *testing.T) *playerRig
	}{
		{"paused", func(t *testing.T) *playerRig {
			r := setup(t)
			r.open()
			r.seeEntry(2)
			r.p.key(' ')
			r.seeState(playPaused)
			return r
		}},
		{"in the wait before a record", func(t *testing.T) *playerRig {
			r := setup(t)
			r.open()
			r.waitsFor(time.Second)
			return r
		}},
		{"in a hold", func(t *testing.T) *playerRig {
			r := setup(t)
			r.write(r.wireLaunch(), r.now.Add(-time.Minute), r.now, r.screen(0, "s"), playerRec(0, r.h.exit()))
			r.open()
			r.waitsFor(playHold)
			return r
		}},
		{"at the end", func(t *testing.T) *playerRig {
			r := setup(t)
			r.open()
			r.pass(time.Second)
			r.see("the end", func(d playDisplay) bool { return strings.HasPrefix(d.line, playLineEnd) })
			return r
		}},
		{"before the answer to a snapshot", func(t *testing.T) *playerRig {
			r := setup(t)
			r.opener.silent.Store(true)
			r.open()
			waitFor(t, "the snapshot", func() bool { return r.opener.opens() == 1 && len(r.opener.last(t).log()) == 2 })
			return r
		}},
		{"without a segment", func(t *testing.T) *playerRig {
			r := newPlayerRig(t)
			r.open()
			r.seeState(playNoneInFolder)
			return r
		}},
		{"after a failure", func(t *testing.T) *playerRig {
			r := setup(t)
			r.open()
			r.seeEntry(2)
			sink := r.opener.last(t)
			sink.die()
			r.seeState(playFailed)
			waitFor(t, "the end of the sink", func() bool { return sink.closed() > 0 })
			return r
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.make(t)
			r.p.close()
			accepted(t, r)
		})
		t.Run(tc.name+", the keys full", func(t *testing.T) {
			r := tc.make(t)
			// Whether the goroutine takes one of the keys before it ends does
			// not matter: they change nothing that starts a sink.
			for range 3 * playKeys {
				r.p.key('+')
			}
			opens := r.opener.opens()
			r.p.close()
			r.waitIdle()
			if r.opener.opens() != opens {
				t.Error("a sink was opened after the close")
			}
			accepted(t, r)
		})
	}
}

func TestPlaybackNoLockAcrossIO(t *testing.T) {
	setup := func(t *testing.T) *playerRig {
		r := newPlayerRig(t)
		r.write(r.wireLaunch(), r.now.Add(-time.Hour), r.now, r.screen(0, "s"),
			playerRec(500*time.Millisecond, r.h.output(1, "x")), playerRec(time.Second, r.h.output(2, "y")))
		r.open()
		r.waitsFor(500 * time.Millisecond)
		return r
	}
	calls := func(t *testing.T, r *playerRig, held func() bool) {
		t.Helper()
		sink := r.opener.last(t)
		returned := make(chan string, 3)
		go func() {
			for range 2 * playKeys { // more than the channel takes
				r.p.key('+')
			}
			returned <- "key"
			r.display()
			returned <- "display"
			r.p.close()
			returned <- "close"
		}()
		n := 0
		waitFor(t, "key, display and close to return", func() bool {
			select {
			case <-returned:
				n++
			default:
			}
			return n == 3
		})
		if !held() {
			t.Error("the hold ended before the calls returned")
		}
		if sink.closed() == 0 {
			t.Error("close did not close the sink")
		}
		if !r.alive() {
			t.Error("the goroutine ended in the hold")
		}
	}
	t.Run("a file read", func(t *testing.T) {
		r := setup(t)
		gate := r.gates[playFileRead]
		gate.close()
		r.clock.advance(500 * time.Millisecond)
		waitFor(t, "the read", gate.held)
		calls(t, r, gate.held)
		gate.open()
		r.waitIdle()
	})
	t.Run("a write to the sink", func(t *testing.T) {
		r := setup(t)
		gate := &r.opener.feed
		gate.close()
		r.clock.advance(500 * time.Millisecond)
		waitFor(t, "the write", gate.held)
		calls(t, r, gate.held)
		gate.open()
		r.waitIdle()
	})
}

// Every change of the display wakes who paints it.
func TestPlaybackUpdated(t *testing.T) {
	// change drains Updated, makes one change and waits for a value with which
	// the display has it.
	change := func(t *testing.T, r *playerRig, what string, do func(), ok func(d playDisplay) bool) {
		t.Helper()
		// What the sink said before may still be on its way.
		for quiet := false; !quiet; {
			select {
			case <-r.p.Updated():
			case <-time.After(20 * time.Millisecond):
				quiet = true
			}
		}
		if d := r.display(); ok(d) {
			t.Fatalf("%s: the display has it before: %+v", what, d)
		}
		do()
		patience := time.After(5 * time.Second)
		for {
			select {
			case <-r.p.Updated():
				if ok(r.display()) {
					return
				}
			case <-patience:
				t.Fatalf("%s: no value with the change; the display is %+v", what, r.display())
			}
		}
	}

	t.Run("in a play", func(t *testing.T) {
		r := newPlayerRig(t)
		r.short(r.wireLaunch(), r.now.Add(-2*time.Hour), "s1")
		start := r.now.Add(-time.Hour)
		r.write(r.wireLaunch(), start, start, r.screen(0, "s2"),
			playerRec(500*time.Millisecond, r.h.notice(wire.ReasonResync)),
			playerRec(time.Second, r.h.snapshot(9, []byte("AGAIN"))),
			playerRec(time.Minute, r.h.check(9)))
		p := r.open()
		r.seeEntry(2)
		r.waitsFor(500 * time.Millisecond)
		sink := r.opener.last(t)
		change(t, r, "a pause", func() { p.key(' ') }, func(d playDisplay) bool { return d.paused && d.state == playPaused })
		change(t, r, "the end of the pause", func() { p.key(' ') }, func(d playDisplay) bool { return !d.paused && d.state == playPlaying })
		change(t, r, "a speed", func() { p.key('+') }, func(d playDisplay) bool { return d.speed == 2 })
		change(t, r, "a grid", func() {
			sink.mu.Lock()
			defer sink.mu.Unlock()
			sink.grid = playerGrid("late")
			sink.news()
		}, func(d playDisplay) bool { return d.text() == "late" })
		change(t, r, "a line", func() { r.pass(250 * time.Millisecond) }, func(d playDisplay) bool { return d.line == playLineResync })
		change(t, r, "a quiet wait", func() { r.pass(250 * time.Millisecond) }, func(d playDisplay) bool {
			return d.state == playQuiet+"0:00:59"+playQuietEnd
		})
		change(t, r, "an entry", func() { p.key('{') }, func(d playDisplay) bool { return d.entry == 1 && d.grid == nil })
		change(t, r, "its screen", func() { r.pass(playKeyWait) }, func(d playDisplay) bool { return d.text() == "s1" })
		change(t, r, "a failure", sink.die, func(d playDisplay) bool { return d.state == playFailed })
	})
	t.Run("the state of the folder", func(t *testing.T) {
		r := newPlayerRig(t)
		names := r.gates[playFileName]
		names.close()
		r.open()
		waitFor(t, "the end of the names", names.held)
		change(t, r, "the state", names.open, func(d playDisplay) bool { return d.state == playNoneInFolder })
	})
}

// A file operation that hangs is said after two seconds, and the display is
// painted again as the seconds go by.
func TestPlaybackDiskSlow(t *testing.T) {
	r := newPlayerRig(t)
	r.short(r.wireLaunch(), r.now.Add(-time.Hour), "s1")
	gate := r.gates[playFileCatalog]
	gate.close()
	r.open()
	waitFor(t, "the catalog", gate.held)
	drain := func() bool {
		select {
		case <-r.p.Updated():
			return true
		default:
			return false
		}
	}
	drain()
	if d := r.display(); d.state != "reading the recordings folder (0 files)" {
		t.Errorf("%+v", d)
	}
	r.clock.advance(1999 * time.Millisecond)
	if d := r.display(); d.state != "reading the recordings folder (0 files)" || drain() {
		t.Errorf("before two seconds: %+v", d)
	}
	r.clock.advance(time.Millisecond)
	if d := r.display(); d.state != "disk slow: nothing read for 2s" || !drain() {
		t.Errorf("after two seconds: %+v", d)
	}
	r.clock.advance(time.Second)
	if d := r.display(); d.state != "disk slow: nothing read for 3s" || !drain() {
		t.Errorf("after three seconds: %+v", d)
	}
	// Each name that is dealt with starts the time again.
	names := r.gates[playFileName]
	names.close()
	gate.open()
	waitFor(t, "a name", names.held)
	if d := r.display(); d.state != "reading the recordings folder (0 files)" || !drain() {
		t.Errorf("after the names: %+v", d)
	}
	names.open()
	r.seeEntry(1)

	// A hung read of the play keeps its screen, and a renderer that fails
	// meanwhile is seen.
	read := r.gates[playFileRead]
	read.close()
	r.pass(time.Second)
	waitFor(t, "the read", read.held)
	r.clock.advance(5 * time.Second)
	if d := r.display(); d.state != "disk slow: nothing read for 5s" || d.text() != "s1" {
		t.Errorf("a hung read: %+v", d)
	}
	r.opener.last(t).die()
	if d := r.display(); d.state != playFailed || d.grid != nil {
		t.Errorf("a renderer that failed in a hung read: %+v", d)
	}
}

func TestPlaybackFolderStates(t *testing.T) {
	for _, tc := range []struct {
		name  string
		make  func(r *playerRig)
		state string
		other int
	}{
		{"no project folder", func(r *playerRig) { r.row.ProjectID = "absent" }, "no recording of this lead in the folder", 0},
		{"no recordings folder", func(r *playerRig) { os.RemoveAll(r.root) }, "recording state unknown", 0},
		{"a folder fault", func(r *playerRig) { r.src.owner++ }, "recording state unknown", 0},
		{"a refused project key", func(r *playerRig) { r.row.ProjectID = "../tools" }, "recording state unknown", 0},
		{"too many entries", func(r *playerRig) {
			r.env.entries = 2
			for _, name := range []string{"a", "b", "c"} {
				r.file(name, nil, r.now)
			}
		}, "recordings folder holds too many entries", 0},
		{"an empty folder", func(r *playerRig) {}, "no recording of this lead in the folder", 0},
		{"no segment of the lead", func(r *playerRig) {
			at := r.now.Add(-time.Hour)
			r.file(recorder.SegmentName(at), header(r.t, "tools/other", r.wireLaunch(), at), r.now)
			r.file(recorder.SegmentName(at.Add(time.Minute)), []byte("no segment"), r.now)
			r.otherFormat(at.Add(2 * time.Minute))
		}, "no recording of this lead in the folder", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newPlayerRig(t)
			tc.make(r)
			r.open()
			d := r.seeState(tc.state)
			want := playDisplay{state: tc.state, speed: 1, role: playSourceLead, otherLeads: tc.other, unreadable: tc.other, otherFormat: tc.other, entries: 2 * tc.other}
			if !reflect.DeepEqual(d, want) {
				t.Errorf("%+v, want %+v", d, want)
			}
			for _, k := range " []{}()+-" {
				r.p.key(byte(k))
			}
			r.clock.advance(time.Hour)
			if d := r.display(); !reflect.DeepEqual(d, want) || !r.alive() {
				t.Errorf("after the keys: %+v", d)
			}
			if r.opener.opens() != 0 {
				t.Error("a sink was opened")
			}
			r.p.close()
			r.waitIdle()
		})
	}
}
