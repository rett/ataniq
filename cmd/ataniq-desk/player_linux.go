package main

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadrecord"
	"ataniq/internal/terminalconsole/deskgrid"

	"golang.org/x/sys/unix"
)

// The player of a lead's recording. One goroutine reads the segments and gives
// their frames, through the frame step of the live view, to a confined renderer
// of the recording's own. It decodes no frame itself. What it says about the
// recording is one of the texts below: nothing a lead wrote is shown outside
// the renderer's grid, and no file name or path is shown at all.

// playViewPrefix starts the renderer key of a recording. No lead's live view
// has such a key: those start with "lead2/".
const playViewPrefix = "recording/"

const (
	// playMaxWait is the longest wait before a record, at any speed.
	playMaxWait = time.Second
	// playHold is how long the line that ends an entry stays before the next
	// entry is loaded.
	playHold = 2 * time.Second
	// playKeyWait is how long a segment or launch key waits for another one
	// before anything is opened.
	playKeyWait = 300 * time.Millisecond
	// playMove is how far one key moves in recorded time.
	playMove = time.Minute
	// playGap is the longest time between two records that no line tells of:
	// the line comes only for more than this.
	playGap = 2 * time.Minute
	// playSlowAfter is how long a file operation may run before the state says
	// that the disk is slow. The state then counts in steps of playSlowStep.
	playSlowAfter = 2 * time.Second
	playSlowStep  = time.Second
	// playMaxSpeed is the highest speed; each is twice the one before.
	playMaxSpeed = 8
	// playKeys is how many keys may wait for the goroutine; more are dropped.
	playKeys = 64
)

// The states. Those that end in a space go on with a count or a duration. A
// recording can also be in the state recordingUnknown or playTooMany.
const (
	playReading      = "reading the recordings folder (" // and the files read so far
	playReadingEnd   = " files)"
	playPlaying      = "playing"
	playPaused       = "paused"
	playMoving       = "moving"
	playQuiet        = "quiet for " // and the recorded time
	playQuietEnd     = " (shortened)"
	playSlow         = "disk slow: nothing read for " // and the seconds
	playSlowEnd      = "s"
	playFailed       = "recording view failed"
	playRestartsCap  = "recording view failed: too many restarts"
	playNoneInFolder = "no recording of this lead in the folder"
)

// The lines: what is missing or damaged at a place of the recording.
const (
	playLineBefore     = "nothing recorded for about " // and the time
	playLineBeforeEnd  = " before this segment"
	playLineOverlap    = "times overlap with the segment before"
	playLineBeforeBad  = "the entry before this one could not be read"
	playLineLaunch     = "another launch starts here"
	playLineFirst      = "first segment listed"
	playLineUnreadable = "segment could not be read"
	playLineVersion    = "segment of another format version: not shown"
	playLineResync     = "resync: output is missing here"
	playLineGap        = "no record for " // and the time
	playLineGapEnd     = " here"
	playLineCut        = "last record cut off"
	playLineDamaged    = "segment damaged here: the rest is not shown"
	playLineBroken     = "segment breaks the stream's rules here: the rest is not shown"
	playLineExit       = "the holder reported the lead's end here"
	playLineOversize   = "segment over the size limit: the rest is not shown"
	playLineNothing    = "nothing to show in this segment"
	playLineEnd        = "end of recording as listed at " // and the time of the listing
)

// playTexts holds every text that a display of a recording can have as its
// state or its line. A text with a count, a duration or a time has its fixed
// parts here.
var playTexts = []string{
	playReading, playReadingEnd, playPlaying, playPaused, playMoving,
	playQuiet, playQuietEnd, playSlow, playSlowEnd, playFailed, playRestartsCap,
	playNoneInFolder, playTooMany, recordingUnknown,
	playLineBefore, playLineBeforeEnd, playLineOverlap, playLineBeforeBad,
	playLineLaunch, playLineFirst, playLineUnreadable, playLineVersion,
	playLineResync, playLineGap, playLineGapEnd, playLineCut, playLineDamaged,
	playLineBroken, playLineExit, playLineOversize, playLineNothing, playLineEnd,
}

// errPlayBusy is returned while the goroutine of an earlier recording has not
// ended, as one that hangs in a file read.
var errPlayBusy = errors.New("another recording is still closing")

// errPlayOff is returned when desk.conf does not let the desk play recordings.
// The desk offers no p then, so this is the second line of defence.
var errPlayOff = errors.New("playback is off")

// playSink is the renderer of a recording as the player uses it.
type playSink interface {
	stepSink
	display() (string, *deskgrid.Grid)
	settled() bool
	Updated() <-chan struct{}
	Done() <-chan struct{}
	Close()
}

var _ playSink = (*View)(nil)

// playSinkFor opens the recording's renderer of target in views. The key is
// not the live view's, so neither view can take the other's renderer or spend
// its restarts.
func playSinkFor(views *Views, target string) func(rows, cols int) (playSink, error) {
	return func(rows, cols int) (playSink, error) {
		v, err := views.open(playViewPrefix+target, rows, cols, false)
		if err != nil {
			return nil, err
		}
		return v, nil
	}
}

// playClock is the player's time; a test replaces it.
type playClock struct {
	now func() time.Time
	// timer gives one value on c after d, unless stop came first.
	timer func(d time.Duration) (c <-chan time.Time, stop func())
	// after calls f after d on a goroutine of its own, unless stop came first.
	after func(d time.Duration, f func()) (stop func())
}

func realPlayClock() playClock {
	return playClock{
		now: time.Now,
		timer: func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTimer(d)
			return t.C, func() { t.Stop() }
		},
		after: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		},
	}
}

// playFile names a file operation of the player.
type playFile uint8

const (
	playFileFolder  playFile = iota // the project's folder is opened
	playFileCatalog                 // the folder's names are read
	playFileName                    // readCatalog deals with the next name, or is done
	playFileOpen                    // a segment is opened
	playFileRead                    // a record is read
	playFileRewind                  // a segment is read again from its start
	playFileClose                   // a segment is closed
)

// playEnv is what a test replaces: the clock, the bounds of the files, and
// beforeFile, which is nil in a real run and else runs in the player's
// goroutine inside each file operation.
type playEnv struct {
	clock      playClock
	entries    int
	segment    int64
	beforeFile func(playFile)
}

// playDisplay is what the desk paints of a recording at one moment.
type playDisplay struct {
	state          string    // a text of playTexts
	at             time.Time // of the last record given to the renderer
	paused         bool
	speed          int
	entry, entries int // the entry's number from 1, 0 before one is loaded, and the count
	launch         int // the launch's number from 1, and 0 for an entry of no known launch
	launches       int
	epoch          uint64 // of the segment, as is intent; zero for an entry that is none
	intent         string
	line           string    // a text of playTexts, or empty
	lineAt         time.Time // the recorded time that line is about
	otherLeads     int       // segments of other leads in the folder
	unreadable     int       // entries that could not be read
	otherFormat    int       // entries of another format version
	grid           *deskgrid.Grid
	role           string // of the directory's row
}

// playback is one open recording.
//
// Its goroutine (playRun) does everything that can block. key, display, Updated
// and close are for other goroutines. mu guards the fields below it: the display
// copy, the closed flag and the pointer to the current sink. It is never held
// across a file operation, a start of a renderer, an operation on the sink, a
// channel operation or a call into recordings.
type playback struct {
	keys    chan byte
	updated chan struct{}
	// ended is closed by the first close. It wakes the goroutine, which cannot
	// see the flag change while it waits.
	ended chan struct{}

	mu sync.Mutex
	// The display copy. shown has no grid, and while blank is true none may be
	// put into a display. blanks counts how often the pane was made blank, so that display
	// can tell that a grid it read is of another place in the recording.
	shown  playDisplay
	blank  bool
	blanks uint64
	// since is when the file operation that runs began or last went on, and
	// zero while none runs; op is its number.
	since time.Time
	op    uint64

	closed bool
	sink   playSink
}

// openPlayback opens the recording of row's lead and starts its goroutine. The
// renderer, which open starts at rows and cols, comes with the first segment.
// The only errors are errPlayOff, before anything else is done, and errPlayBusy.
func (r *recordings) openPlayback(open func(rows, cols int) (playSink, error), row clientapi.DirectoryRow, rows, cols int) (*playback, error) {
	return r.openPlaybackIn(playEnv{clock: realPlayClock(), entries: maxPlayEntries, segment: maxPlaySegment}, open, row, rows, cols)
}

func (r *recordings) openPlaybackIn(env playEnv, open func(rows, cols int) (playSink, error), row clientapi.DirectoryRow, rows, cols int) (*playback, error) {
	if !r.mayPlay() {
		return nil, errPlayOff
	}
	r.mu.Lock()
	busy := r.playing
	r.playing = true
	r.mu.Unlock()
	if busy {
		return nil, errPlayBusy
	}
	p := &playback{
		keys: make(chan byte, playKeys), updated: make(chan struct{}, 1), ended: make(chan struct{}),
		blank: true,
		shown: playDisplay{state: playReadingText(0), speed: 1, role: row.LeadRole},
	}
	run := &playRun{
		p: p, src: r, env: env, dir: -1, entry: -1, speed: 1, blank: true,
		project: row.ProjectID, role: row.LeadRole,
		open: func() (playSink, error) { return open(rows, cols) },
	}
	go run.run()
	return p, nil
}

// playKey reports whether k is a key of a recording: space, [ and ] for a
// minute, { and } for a segment, ( and ) for a launch, + and - for the speed.
func playKey(k byte) bool {
	switch k {
	case ' ', '[', ']', '{', '}', '(', ')', '+', '-':
		return true
	}
	return false
}

// key gives the player a key. Any other byte than those of playKey does
// nothing, and a key is dropped while playKeys others wait. It never blocks.
func (p *playback) key(k byte) {
	if !playKey(k) {
		return
	}
	select {
	case p.keys <- k:
	default:
	}
}

// Updated receives a value when anything of the display changed.
func (p *playback) Updated() <-chan struct{} { return p.updated }

func (p *playback) notify() {
	select {
	case p.updated <- struct{}{}:
	default:
	}
}

// display is what to paint at now. It never blocks: it reads the copy and what
// the sink has, and waits for no operation.
func (p *playback) display(now time.Time) playDisplay {
	p.mu.Lock()
	d, blank, blanks, since, sink := p.shown, p.blank, p.blanks, p.since, p.sink
	p.mu.Unlock()
	if !since.IsZero() && d.state != playFailed && d.state != playRestartsCap {
		if slow := now.Sub(since); slow >= playSlowAfter {
			d.state = playSlow + strconv.Itoa(int(slow/time.Second)) + playSlowEnd
		}
	}
	if sink == nil {
		return d
	}
	state, grid := sink.display()
	if playSinkFailed(state) {
		// The goroutine may hang in a file read and not have seen it.
		d.state = playFailed
		return d
	}
	if blank || state != StateRunning {
		return d
	}
	// The grid was read after the copy. If the pane was made blank between the
	// two, the grid can be of another entry than the copy; Updated has fired
	// or will.
	p.mu.Lock()
	same := p.blanks == blanks
	p.mu.Unlock()
	if same {
		d.grid = grid
	}
	return d
}

// playSinkFailed reports whether state is one a renderer's failure gives, and
// not the end by Close.
func playSinkFailed(state string) bool { return state != StateRunning && state != StateClosed }

// close ends the recording. It ends the renderer itself, because the goroutine
// can hang in a file read, and does not wait for the goroutine: its one wait is
// the sink's Close. It may be called again.
func (p *playback) close() {
	p.mu.Lock()
	first := !p.closed
	p.closed = true
	sink := p.sink
	p.mu.Unlock()
	if first {
		close(p.ended)
	}
	if sink != nil {
		sink.Close()
	}
}

func (p *playback) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// setSink makes s the current sink. It reports false when the recording is
// closed: close has not seen s then, and the caller closes it.
func (p *playback) setSink(s playSink) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed && s != nil {
		return false
	}
	p.sink = s
	return true
}

// slowed runs every playSlowStep while the file operation op runs, so that the
// seconds of the state are painted.
func (p *playback) slowed(clock playClock, op uint64) {
	p.mu.Lock()
	runs := p.op == op && !p.since.IsZero()
	p.mu.Unlock()
	if runs {
		p.notify()
		clock.after(playSlowStep, func() { p.slowed(clock, op) })
	}
}

// playRun is the goroutine of a recording and what only that uses.
type playRun struct {
	p       *playback
	src     *recordings
	env     playEnv
	open    func() (playSink, error)
	project string
	role    string

	dir      int // the project's folder, -1 while it is not open
	cat      playCatalog
	launches []int // the launch's number of each entry, from 1; 0 for no segment
	launchN  int
	bad, old int // the entries that could not be read and those of another format

	// The entry that is loaded and what is open of it.
	entry  int  // the index in cat.entries, -1 before the first
	keyed  bool // a key asked for it, and another such key may follow
	opened bool // load was done
	seg    *playReader
	sink   playSink // the same as p.sink

	// One pass through the segment.
	step  frameStep
	rec   leadrecord.Record // the next record, when have is true
	have  bool
	taken bool          // a record of this pass was given to the step
	last  time.Duration // the time of that record
	shot  bool          // a snapshot of this pass was given to the sink
	// over is that the entry has ended, with its line, and final that nothing
	// comes after it. The recording then shows as paused until a key goes
	// elsewhere, which starts another pass.
	over, final bool

	// What the player does with it.
	failed  string // the state of a failed renderer
	paused  bool   // by the owner's key, never by the end of the recording
	speed   int
	blank   bool          // no grid may be shown
	settles bool          // the pane is shown once the sink has answered
	moving  bool          // records are taken without waiting
	target  time.Duration // where the move ends
	back    bool          // it ends before target, else at or after it
	quiet   time.Duration // the recorded time of the wait that runs, if shortened
	line    string
	lineAt  time.Time

	// The timer that runs, if stop is not nil, and since when.
	due      <-chan time.Time
	stop     func()
	dueSince time.Time
	// waited is how much of the wait before the next record is over, and
	// waitOver that all of it is.
	waited   time.Duration
	waitOver bool
}

func (r *playRun) run() {
	defer r.end()
	switch state := r.list(); state {
	case "":
	case playStopped:
		return
	default:
		r.rest(state)
		return
	}
	newest := len(r.cat.entries) - 1
	for r.cat.entries[newest].kind != playSegment {
		newest--
	}
	r.goTo(newest, false)
	for {
		event, k := r.poll()
		if event == playNothing {
			if r.advance() {
				continue
			}
			event, k = r.wait()
		}
		switch event {
		case playClosed:
			return
		case playSinkBroken:
			r.fail(playFailed)
		case playDue:
			r.timeUp()
		case playPressed:
			r.press(k)
		}
	}
}

// rest shows the state of a folder with nothing to play. It is final: only
// close ends it.
func (r *playRun) rest(state string) {
	p := r.p
	p.mu.Lock()
	p.shown.state = state
	p.shown.entries = len(r.cat.entries)
	p.shown.otherLeads, p.shown.unreadable, p.shown.otherFormat = r.cat.otherLeads, r.bad, r.old
	p.mu.Unlock()
	p.notify()
	<-p.ended
}

// end closes what the goroutine has, and only then lets another recording be
// opened.
func (r *playRun) end() {
	r.stopTimer()
	r.dropSink()
	if r.seg != nil {
		r.seg.close()
	}
	if r.dir >= 0 {
		unix.Close(r.dir)
	}
	r.src.mu.Lock()
	r.src.playing = false
	r.src.mu.Unlock()
}

// list opens the project's folder and reads its catalog, once. It returns ""
// when that holds a segment of the lead, else playStopped or the state to show.
func (r *playRun) list() string {
	var state string
	r.file(playFileFolder, func() { r.dir, state = r.src.openPlayFolder(r.project) })
	if state == recordingNone {
		return playNoneInFolder
	}
	if state != "" {
		return state
	}
	r.file(playFileCatalog, func() {
		r.cat, state = readCatalog(r.dir, r.role, r.env.entries, r.env.clock.now(), r.progress, r.p.isClosed)
	})
	if state != "" {
		return state
	}
	r.launches = make([]int, len(r.cat.entries))
	for i, e := range r.cat.entries {
		switch e.kind {
		case playUnreadable:
			r.bad++
		case playOtherVersion:
			r.old++
		case playSegment:
			if i == 0 || r.launches[i-1] == 0 || r.cat.entries[i-1].h.Launch != e.h.Launch {
				r.launchN++
			}
			r.launches[i] = r.launchN
		}
	}
	if r.launchN == 0 {
		return playNoneInFolder
	}
	return ""
}

// progress is readCatalog's: the disk answered, and done names were dealt with.
func (r *playRun) progress(done, _ int) {
	now := r.env.clock.now()
	r.p.mu.Lock()
	r.p.since = now
	r.p.shown.state = playReadingText(done)
	r.p.mu.Unlock()
	r.p.notify()
	if r.env.beforeFile != nil {
		r.env.beforeFile(playFileName)
	}
}

// file runs the file operation f and notes since when it runs.
func (r *playRun) file(what playFile, f func()) {
	p, clock := r.p, r.env.clock
	began := clock.now()
	p.mu.Lock()
	p.op++
	op := p.op
	p.since = began
	p.mu.Unlock()
	stop := clock.after(playSlowAfter, func() { p.slowed(clock, op) })
	if r.env.beforeFile != nil {
		r.env.beforeFile(what)
	}
	f()
	stop()
	p.mu.Lock()
	p.since = time.Time{}
	p.mu.Unlock()
	if clock.now().Sub(began) >= playSlowAfter {
		p.notify() // the state is no longer that of a slow disk
	}
}

// show puts what the goroutine has into the display copy, all of it under one
// hold of the mutex.
func (r *playRun) show() {
	e := r.cat.entries[r.entry]
	d := playDisplay{
		state: r.state(), at: e.start.Add(r.last), paused: r.paused || r.final, speed: r.speed,
		entry: r.entry + 1, entries: len(r.cat.entries),
		launch: r.launches[r.entry], launches: r.launchN,
		line: r.line, lineAt: r.lineAt,
		otherLeads: r.cat.otherLeads, unreadable: r.bad, otherFormat: r.old,
		role: r.role,
	}
	if e.kind == playSegment {
		d.epoch, d.intent = e.h.Launch.Epoch, e.h.Launch.Intent
	}
	p := r.p
	p.mu.Lock()
	p.shown = d
	if r.blank && !p.blank {
		p.blanks++
	}
	p.blank = r.blank
	p.mu.Unlock()
	p.notify()
}

func (r *playRun) state() string {
	switch {
	case r.failed != "":
		return r.failed
	case r.moving:
		return playMoving
	case r.paused || r.final:
		return playPaused
	case r.quiet > 0:
		return playQuiet + playTime(r.quiet) + playQuietEnd
	}
	return playPlaying
}

func playReadingText(files int) string { return playReading + strconv.Itoa(files) + playReadingEnd }

// playTime is d in the form H:MM:SS.
func playTime(d time.Duration) string {
	s := int64(d / time.Second)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

// setLine sets the line, which is about the time at of the entry.
func (r *playRun) setLine(text string, at time.Duration) {
	r.line, r.lineAt = text, r.cat.entries[r.entry].start.Add(at)
}

// lineBefore is the line about what is before the entry, the same however the
// entry was reached. It gives a time only between two neighbouring segments of
// one launch.
func (r *playRun) lineBefore() string {
	i := r.entry
	if i == 0 {
		return playLineFirst
	}
	before := r.cat.entries[i-1]
	switch {
	case before.kind != playSegment:
		return playLineBeforeBad
	case r.launches[i-1] != r.launches[i]:
		return playLineLaunch
	}
	// The start in a header has whole milliseconds, rounded down. The last
	// write is rounded alike, or two events of one millisecond could seem to
	// overlap.
	switch gap := r.cat.entries[i].h.Start.Sub(before.mtime.Truncate(time.Millisecond)); {
	case gap < 0:
		return playLineOverlap
	case gap >= time.Second:
		return playLineBefore + playTime(gap) + playLineBeforeEnd
	}
	return ""
}

// playEvent is what the goroutine found or waited for.
type playEvent uint8

const (
	playNothing    playEvent = iota
	playClosed               // the recording was closed
	playPressed              // a key came
	playDue                  // the timer has run out
	playSinkNews             // the sink has a new grid
	playSinkBroken           // the sink failed
)

// poll looks for an event without waiting for one. It comes between any two
// records.
func (r *playRun) poll() (playEvent, byte) {
	if r.p.isClosed() {
		return playClosed, 0
	}
	select {
	case k := <-r.p.keys:
		return playPressed, k
	default:
	}
	if r.sink == nil {
		return playNothing, 0
	}
	select {
	case <-r.sink.Updated():
		return r.sinkNews(), 0
	case <-r.sink.Done():
		return playSinkBroken, 0
	default:
	}
	return playNothing, 0
}

// wait waits for an event. Once the catalog is read, every wait is this one.
func (r *playRun) wait() (playEvent, byte) {
	var updated, done <-chan struct{}
	if r.sink != nil {
		updated, done = r.sink.Updated(), r.sink.Done()
	}
	select {
	case <-r.p.ended:
		return playClosed, 0
	case k := <-r.p.keys:
		return playPressed, k
	case <-r.due:
		r.due, r.stop = nil, nil
		return playDue, 0
	case <-updated:
		return r.sinkNews(), 0
	case <-done:
		return playSinkBroken, 0
	}
}

func (r *playRun) sinkNews() playEvent {
	if state, _ := r.sink.display(); state != StateRunning {
		return playSinkBroken
	}
	r.p.notify()
	return playSinkNews
}

// sinkBroken reports whether the renderer has failed, which display shows at
// once, before the goroutine has handled it.
func (r *playRun) sinkBroken() bool {
	if r.sink == nil {
		return false
	}
	select {
	case <-r.sink.Done():
		return true
	default:
	}
	state, _ := r.sink.display()
	return playSinkFailed(state)
}

func (r *playRun) startTimer(d time.Duration) {
	r.dueSince = r.env.clock.now()
	r.due, r.stop = r.env.clock.timer(d)
}

// stopTimer stops the timer that runs and adds its time to waited.
func (r *playRun) stopTimer() {
	if r.stop == nil {
		return
	}
	r.stop()
	r.waited += r.env.clock.now().Sub(r.dueSince)
	r.due, r.stop = nil, nil
}

// timeUp is the end of the timer.
func (r *playRun) timeUp() {
	switch {
	case r.keyed:
		r.keyed = false
	case r.over:
		r.goOn()
	default:
		r.waitOver = true
	}
}

// goTo makes entry i the one that is loaded, with an empty pane. Nothing is
// opened yet. After a key that is so for playKeyWait, and each further segment
// or launch key starts over, so a held key opens one segment and not each.
func (r *playRun) goTo(i int, byKey bool) {
	r.stopTimer()
	r.entry, r.keyed, r.opened = i, byKey, false
	r.failed, r.line, r.lineAt = "", "", time.Time{}
	r.moving = false
	r.startPass()
	r.show()
	if r.seg != nil {
		r.file(playFileClose, r.seg.close)
		r.seg = nil
	}
	if byKey {
		r.startTimer(playKeyWait)
	}
}

// goOn is what follows an entry that has ended: the next one, or after the last
// the end of the recording. A failed renderer stays at its entry, which is the
// one that the failure is shown with.
func (r *playRun) goOn() {
	if r.sinkBroken() {
		r.fail(playFailed)
		return
	}
	if r.entry < len(r.cat.entries)-1 {
		r.goTo(r.entry+1, false)
		return
	}
	r.final = true
	r.endEntry(playLineEnd+r.cat.listed.UTC().Format(recordedLayout), r.last)
}

// startPass forgets the pass before, with the pane empty.
func (r *playRun) startPass() {
	r.step = frameStep{}
	r.rec, r.have = leadrecord.Record{}, false
	r.taken, r.last, r.shot = false, 0, false
	r.over, r.final = false, false
	r.blank, r.settles = true, false
	r.newWait()
}

// newWait forgets how much of a wait is over.
func (r *playRun) newWait() { r.waited, r.waitOver, r.quiet = 0, false, 0 }

// advance does the next thing that waits for no event. It reports false when
// there is none.
func (r *playRun) advance() bool {
	switch {
	case r.failed != "", r.keyed:
		return false
	case !r.opened:
		r.load()
	case r.settles:
		// After a resync without a snapshot the sink shows nothing, and says
		// nothing when it has answered.
		if r.step.live && !r.sink.settled() {
			return false
		}
		r.settles, r.moving, r.blank = false, false, false
		r.show()
	case r.over:
		if !r.final && !r.paused && r.stop == nil {
			r.startTimer(playHold)
		}
		return false
	case r.moving:
		r.moveOn()
	case r.paused && !r.blank:
		return false
	default:
		return r.playOn()
	}
	return true
}

// load opens the entry.
func (r *playRun) load() {
	r.opened = true
	e := r.cat.entries[r.entry]
	switch e.kind {
	case playUnreadable:
		r.endEntry(playLineUnreadable, 0)
		return
	case playOtherVersion:
		r.endEntry(playLineVersion, 0)
		return
	}
	if r.sink == nil && !r.startSink() {
		return
	}
	r.sink.invalidate()
	var err error
	r.file(playFileOpen, func() { r.seg, err = openPlaySegment(r.dir, e, r.env.segment) })
	if err != nil {
		r.seg = nil
		r.endEntry(playLineUnreadable, 0)
		return
	}
	r.setLine(r.lineBefore(), 0)
	r.show()
}

// startSink starts a renderer. The recording can be closed at any moment, and
// close ends only the sink it can see. So the flag is looked at right before
// the start, and again, together with the store of the sink, right after it.
func (r *playRun) startSink() bool {
	if r.p.isClosed() {
		return false
	}
	s, err := r.open()
	switch {
	case errors.Is(err, ErrRestartCap):
		r.fail(playRestartsCap)
		return false
	case err != nil:
		r.fail(playFailed)
		return false
	}
	if !r.p.setSink(s) {
		s.Close()
		return false
	}
	r.sink = s
	return true
}

// dropSink closes the sink. The pointer goes after that, so that a close of the
// recording at the same time waits for the end of the renderer too.
func (r *playRun) dropSink() {
	if r.sink == nil {
		return
	}
	r.sink.Close()
	r.sink = nil
	r.p.setSink(nil)
}

// fail stops the play after a failure of the renderer, which is closed here:
// its key is free again when the next is started. Only a segment or launch key
// goes on from here.
func (r *playRun) fail(state string) {
	r.stopTimer()
	r.failed, r.blank, r.moving, r.settles = state, true, false, false
	r.show()
	r.dropSink()
}

// endEntry ends the entry with line, which is about the time at. The pane keeps
// the last screen, and stays empty if there was none.
func (r *playRun) endEntry(line string, at time.Duration) {
	r.stopTimer()
	r.newWait()
	r.over = true
	r.setLine(line, at)
	if r.moving {
		r.moving, r.settles = r.shot, r.shot
	}
	r.show()
}

// read reads the next record. It reports false when there is none.
func (r *playRun) read() bool {
	var err error
	r.file(playFileRead, func() { r.rec, err = r.seg.next() })
	last := r.entry == len(r.cat.entries)-1
	switch {
	case err == nil:
		r.have = true
		return true
	case err == io.EOF:
		switch {
		case r.seg.cutOff() && !last:
			r.endEntry(playLineCut, r.last)
		case !r.shot:
			r.endEntry(playLineNothing, r.last)
		default:
			r.goOn()
		}
	case errors.Is(err, leadrecord.ErrDamaged):
		r.endEntry(playLineDamaged, r.last)
	case errors.Is(err, errPlayOversize):
		r.endEntry(playLineOversize, r.last)
	default:
		r.endEntry(playLineUnreadable, r.last)
	}
	return false
}

// playOn takes the next record when its time has come. It reports false when
// it has to be waited for.
func (r *playRun) playOn() bool {
	if !r.have && !r.read() {
		return true
	}
	if r.stop != nil {
		return false
	}
	if !r.waitOver {
		wait, quiet := r.delay()
		if quiet != r.quiet {
			r.quiet = quiet
			r.show()
		}
		if left := wait - r.waited; left > 0 {
			r.startTimer(left)
			return false
		}
	}
	r.take()
	return true
}

// delay is how long to wait before the next record and, if that is less than
// the recording and the speed ask for, the recorded time. The first record
// waits for nothing, nor does any before the first screen of a paused play.
func (r *playRun) delay() (wait, quiet time.Duration) {
	if !r.taken || r.paused {
		return 0, 0
	}
	d := r.rec.At - r.last
	if d > time.Duration(r.speed)*playMaxWait {
		return playMaxWait, d
	}
	return d / time.Duration(r.speed), 0
}

// take gives the next record to the step.
func (r *playRun) take() {
	rec := r.rec
	r.rec, r.have = leadrecord.Record{}, false
	r.newWait()
	gap := time.Duration(0)
	if r.taken {
		gap = rec.At - r.last
	}
	result := r.step.apply(r.sink, rec.Frame)
	switch result {
	case stepSinkFailed:
		r.fail(playFailed)
		return
	case stepBroken:
		r.endEntry(playLineBroken, rec.At)
		return
	}
	r.taken, r.last = true, rec.At
	switch {
	case result == stepExit:
		r.endEntry(playLineExit, rec.At)
		return
	case result == stepResync:
		r.setLine(playLineResync, rec.At)
	case gap > playGap:
		r.setLine(playLineGap+playTime(gap)+playLineGapEnd, rec.At)
	}
	if r.step.live && !r.shot {
		r.shot = true
		r.settles = !r.moving
	}
	r.show()
}

// move goes by in recorded time inside the segment, from where the play is or
// from where a move that runs would end.
func (r *playRun) move(by time.Duration) {
	from, runs := r.last, r.moving && !r.settles
	if runs {
		from = r.target
	}
	r.stopTimer()
	r.newWait()
	r.target, r.back = max(0, from+by), by < 0
	r.moving, r.settles, r.blank, r.final = true, false, true, false
	r.show()
	if !r.back || runs && r.last <= r.target {
		return
	}
	var err error
	r.file(playFileRewind, func() { err = r.seg.rewind() })
	r.startPass()
	if err != nil {
		r.endEntry(playLineUnreadable, 0)
		return
	}
	r.sink.invalidate()
	r.setLine(r.lineBefore(), 0)
	r.show()
}

// moveOn takes the next record of a move or ends the move. A move does not end
// between a resync and its snapshot, where there is no screen.
func (r *playRun) moveOn() {
	if !r.have && !r.read() {
		return
	}
	if r.back && r.step.live && r.rec.At > r.target {
		r.settles = true
		return
	}
	r.take()
	if r.moving && !r.back && r.step.live && r.last >= r.target {
		r.settles = true
	}
}

// press does what the key k asks for. A renderer that failed while the
// goroutine was in a file operation is handled first: the failure is on the
// screen already, so the key is one pressed after it.
func (r *playRun) press(k byte) {
	if r.sinkBroken() {
		r.fail(playFailed)
	}
	if i, ok := r.jump(k); ok {
		r.goTo(i, true)
		return
	}
	switch k {
	case '{', '}', '(', ')':
		return // there is no such entry
	}
	if r.failed != "" {
		return
	}
	switch k {
	case ' ':
		switch {
		case r.final:
			return
		case r.over:
			r.paused = false
		default:
			r.paused = !r.paused
			r.breakWait()
		}
	case '+', '-':
		speed := min(r.speed*2, playMaxSpeed)
		if k == '-' {
			speed = max(r.speed/2, 1)
		}
		if speed != r.speed {
			r.speed = speed
			r.breakWait()
		}
	case ']':
		if !r.opened || r.final {
			return
		}
		if !r.over {
			r.move(playMove)
			return
		}
		r.goOn()
		return
	case '[':
		if !r.opened {
			return
		}
		if r.seg != nil {
			r.move(-playMove)
			return
		}
	}
	if r.over && !r.final && !r.paused {
		r.goOn() // a key ends the hold
		return
	}
	r.show()
}

// breakWait ends the timer of a wait before a record, which starts again with
// what is left of it. No other timer ends for a change of the speed or a pause.
func (r *playRun) breakWait() {
	if !r.keyed && !r.over {
		r.stopTimer()
		r.quiet = 0
	}
}

// jump is the entry that a segment or launch key goes to from this one. It
// reports false when there is none, and for every other key.
func (r *playRun) jump(k byte) (int, bool) {
	switch at := r.entry; k {
	case '}':
		return at + 1, at+1 < len(r.cat.entries)
	case '{':
		return at - 1, at > 0
	case ')':
		for i := at + 1; i < len(r.launches); i++ {
			if n := r.launches[i]; n != 0 && n != r.launches[at] {
				return i, true
			}
		}
	case '(':
		// The launch of the entry before, whose first segment is wanted: this
		// one's own if it is not that segment itself.
		i := at - 1
		for i >= 0 && r.launches[i] == 0 {
			i--
		}
		if i < 0 {
			return 0, false
		}
		for i > 0 && r.launches[i-1] == r.launches[i] {
			i--
		}
		return i, true
	}
	return 0, false
}
