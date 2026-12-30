//go:build linux && ataniq_devlaunch

package main

// The record part of the dev launch build's managed session (an optional part
// of managed_seam_linux.go). It is never in a release build.
//
// Once the start was released, it runs the segment recorder (package
// recorder) over the holder's own hub: the recorder's attach function is the
// service's Record (partServer), which the recorder calls with one end of a
// fresh net.Pipe for each segment, so ending a segment is closing that
// connection and attaching again. The recorder writes the lead's raw stream
// into segment files in the project's folder of the layout's recordings
// folder, <RecordingsDir>/<project key>/, and only while root's switch for the
// project, RecordingSwitchDir/<project key>, grants a length (the recorder's
// rules on the switch, the folders, the limits and the period are in package
// recorder). So recording is off unless root switched it on.
//
// Everything the recorder is given comes from what the start verified, never
// from a field a lead can write: the two folders of the build's layout below
// the root, the record's project key, role, role epoch and launch intent, the
// holder's own uid, root's uid and the gid of the layout's desk group. The
// group is looked up in the part's prepare, which reads the group database
// and writes no line and makes no file. A prepare that is late (the seam's
// prepare wait) drops the part with the seam's event line prepare-late only:
// no journal line of the part follows. Every line of the part is written by
// its start, after the release, or by its end, and the end writes none when
// the start step was never called, so a refused start writes no line of the
// part and makes no file.
//
// The part never refuses or delays a start and never changes the exit status.
// A desk group that cannot be looked up (desk-group) and a configuration the
// recorder refuses (config) mean not recorded, with one journal line and no
// recorder. A start that was called but did not start the recorder, because
// the seam judged it not successful or the end came first, means not recorded
// too, with the line not-started: nothing else that outlives the launch folder
// would tell it. At most one of these three lines is written for a launch
// (recordPart.own), it has no counts and is not a last line, and nothing waits
// for it. A wrong folder, a switch that is off or used up, a full or hung disk
// and the rest of the recorder's states are its own state codes. A
// session that ends before the hub's first snapshot leaves no segment and is
// no failure: the recorder drops every frame before the first snapshot, so
// the lines are snapshot-wait and ended only. A hub that gives no snapshot
// within the recorder's 30 s bound gives a no-snapshot line, and the
// recorder tries again a minute later.
//
// The recorder's state goes to the holder's journal (partLaunch.Journal), not
// to the event log, which lives in the launch folder and goes at an ordinary
// close: state lines, and one last line after the end with the count final=1,
// each the code and the recorder's counts only (recordCounts), never a path,
// a recorded byte or a text of the screen. A state that is empty, before the
// recorder's first check returned, is written as no-state. The recorder calls
// its OnState from its own goroutine, which must not wait, so OnState only
// puts the newest state into a mailbox of one slot, and one goroutine of the
// part writes the state lines (recordLines): a line for the newest state code
// when it differs from the last one written. A code that is replaced before
// the writer runs is not written. The end stops that goroutine before it
// writes the last line, so no state line follows the last.
//
// OnState and the goroutine each recover a panic. A recovered panic of the
// writer ends the state lines; the last line is still attempted once, under
// its own recover. A panic of the part never ends the lead. The recorder's own
// goroutines recover no panic: a panic there would end the holder. That is a
// known rest.
//
// The end stops the recorder with the smaller of recordEndWait and the time
// left to the seam's deadline: the recorder closes its connection at once, so
// the hub never waits for it, and a hung file operation is left behind and
// costs the segment's tail, never the stop. Then the last line carries the
// final counts, so a run that ends shows its bytes per hour; a recorder that
// had not stopped in time adds stop-late=1. After such a late stop the last
// line's code is the recorder's state at the end, which may never have been
// written as a state line.
//
// One recorder per project folder: package recorder requires that exactly one
// recorder use a project's folder at a time, and the desk's rule that a newer
// header of another launch means "not recorded" depends on it too. The holder
// runs one recorder for its one launch, but nothing here stops two launches of
// one project, as a lead and a coordinator, from recording into the same
// folder at once; no lock is taken. The capture part writes only below the
// folder capture/ of the project's folder, where the segment recorder never
// writes, so the two may run for one project.

import (
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"

	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
)

// recordEndWait is the longest the part's end waits for the recorder's Stop.
// It is below the seam's partEndWait by the room the last line needs
// (TestManagedRecordStopBudget), so a part that ends within it is never noted
// end-late.
const recordEndWait = 200 * time.Millisecond

// The part's own code words, beside the recorder's state codes.
const (
	// recordDeskGroup: the layout's desk group cannot be looked up; nothing is
	// recorded.
	recordDeskGroup = "desk-group"
	// recordConfigWord: the recorder refused its configuration; nothing is
	// recorded.
	recordConfigWord = "config"
	// recordNotStarted: the start step was called but did not start the
	// recorder, because the seam judged the start not successful, as late, or
	// the end came first; nothing is recorded.
	recordNotStarted = "not-started"
	// recordNoState is the code of a line of a recorder without a state yet:
	// its first check has not returned.
	recordNoState = "no-state"
	// recordFinal is the count of the last line, 1, which tells it from a
	// state line.
	recordFinal = "final"
	// recordStopLate is the count of the last line, 1, when the recorder had
	// not stopped within the end's wait.
	recordStopLate = "stop-late"
)

// recordSettings are the part's settings. The zero value is the real thing;
// only tests change it.
type recordSettings struct {
	// rootUID is root's: it owns the recordings folder, the switch folder and
	// the switch.
	rootUID uint32
	// tweak changes the recorder's configuration (its clock, disk and
	// limits) before it is made; started is given the recorder once it was
	// started.
	tweak   func(*recorder.Config)
	started func(*recorder.Recorder)
	// endWait replaces recordEndWait when it is not zero, so that a test can
	// hold a stop that must not wait to a bound no slow host reaches.
	endWait time.Duration
}

var recordConfig recordSettings

// lookupDeskGroup returns the gid of a group by its name. Only tests replace
// it.
var lookupDeskGroup = func(name string) (uint32, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		return 0, err
	}
	id, err := strconv.ParseUint(g.Gid, 10, 32)
	if err != nil {
		return 0, err
	}
	return uint32(id), nil
}

// The record part is the last of the dev launch build's optional parts; the
// one init of managed_inject_linux.go adds it.

// recordPart is the part's state for one launch.
type recordPart struct {
	set     recordSettings
	gid     uint32
	noGroup bool // the desk group could not be looked up
	// journal is the part's partLaunch.Journal, for the part's own lines.
	journal func(code string, counts map[string]uint64)

	// mu guards the fields below. It is held only to read or set them and to
	// start the recorder, which only starts its goroutines, never across a
	// call that can block, nor across a journal line: so a start the seam left
	// running late either started the recorder before the end set ended, and
	// the end then stops it, or sees ended and starts nothing.
	mu     sync.Mutex
	called bool // the start step was called
	ended  bool
	told   bool // one of the part's own lines was taken (own)
	rec    *recorder.Recorder
	lines  *recordLines
}

// prepareRecord looks up the desk group and keeps the result. It reads the
// group database, makes no file and writes no line.
func prepareRecord(_ *session.Config, l partLaunch) (partSteps, error) {
	p := &recordPart{set: recordConfig, journal: l.Journal}
	gid, err := lookupDeskGroup(l.Layout.DeskGroup)
	p.gid, p.noGroup = gid, err != nil
	return partSteps{start: p.start, end: p.end}, nil
}

// start makes and starts the recorder, unless the end has run or the seam
// judged the start not successful: then it starts nothing and writes the line
// not-started, unless the launch has its one own line already.
func (p *recordPart) start(st partStart) error {
	if p.call() {
		p.own(recordNotStarted)
		return nil
	}
	l := st.Launch
	if p.noGroup {
		p.own(recordDeskGroup)
		return nil
	}
	lines := &recordLines{journal: l.Journal, wake: make(chan struct{}, 1), quit: make(chan struct{}), done: make(chan struct{})}
	cfg := recorder.Config{
		Folder:    hostJoin(l.Root, l.Layout.RecordingsDir),
		SwitchDir: hostJoin(l.Root, l.Layout.RecordingSwitchDir),
		Project:   l.Record.Key.Project,
		Lead:      l.Record.Role,
		Launch:    wire.LaunchID{Epoch: l.Record.RoleEpoch, Intent: l.Record.LaunchIntent},
		RootUID:   p.set.rootUID, HolderUID: uint32(os.Geteuid()), DeskGID: p.gid,
		OnState: lines.put,
	}
	if st.Server != nil {
		cfg.Attach = st.Server.Record
	}
	if p.set.tweak != nil {
		p.set.tweak(&cfg)
	}
	rec, err := recorder.New(cfg)
	if err != nil {
		// The error names the field, never a value; it is not written.
		p.own(recordConfigWord)
		return nil
	}
	if !p.begin(rec, lines, st.Stopped) {
		p.own(recordNotStarted)
		return nil
	}
	if p.set.started != nil {
		p.set.started(rec)
	}
	return nil
}

// call notes that the start step was called, and says whether the end has run.
func (p *recordPart) call() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.called = true
	return p.ended
}

// own writes one of the part's own lines (desk-group, config or not-started),
// without counts, unless one was taken before: a launch has at most one of
// them. Who writes is decided under mu, and the line is written outside it, so
// a start and an end that run together never wait for each other's line. A
// panic in the line is recovered.
func (p *recordPart) own(code string) {
	p.mu.Lock()
	told := p.told
	p.told = true
	p.mu.Unlock()
	if told {
		return
	}
	defer func() { _ = recover() }()
	p.journal(code, nil)
}

// begin starts rec and its line writer, unless the end has run or stopped is
// closed. It reports whether it started them. It writes no line: when it
// started nothing, the start writes not-started.
func (p *recordPart) begin(rec *recorder.Recorder, lines *recordLines, stopped <-chan struct{}) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-stopped:
		return false
	default:
	}
	if p.ended {
		return false
	}
	p.rec, p.lines = rec, lines
	go lines.run()
	rec.Start()
	return true
}

// end stops the recorder within the smaller of recordEndWait and the time
// left to the deadline, stops the writer of the state lines, waiting for it
// at most until the deadline, and then writes the last line itself. A start
// that has not started the recorder by then starts nothing. When that start
// was called, the end writes the line not-started, unless the launch has its
// one own line already, and does not wait for the start. When it was never
// called, as after a refused start, the end writes nothing.
func (p *recordPart) end(deadline time.Time) {
	p.mu.Lock()
	p.ended = true
	called, rec, lines := p.called, p.rec, p.lines
	p.mu.Unlock()
	if rec == nil {
		if called {
			p.own(recordNotStarted)
		}
		return
	}
	wait := recordEndWait
	if p.set.endWait != 0 {
		wait = p.set.endWait
	}
	stopped := rec.Stop(min(wait, time.Until(deadline)))
	lines.finish(rec.Status(), !stopped, deadline)
}

// recordCounts are the counts of a line: the recorder's counters, and on the
// last line final=1 and, when late, stop-late=1.
func recordCounts(s recorder.Status, final, late bool) map[string]uint64 {
	c := map[string]uint64{
		"attaches": s.Attaches, "segments": s.Segments, "records": s.Records,
		"bytes": s.Bytes, "bytes-per-hour": s.BytesPerHour, "early": s.Early,
		"refused": s.Refused, "failures": s.Failures, "removed": s.Removed,
	}
	if final {
		c[recordFinal] = 1
	}
	if late {
		c[recordStopLate] = 1
	}
	return c
}

// recordCode is the code of a line: the recorder's state, or recordNoState
// before the first.
func recordCode(s recorder.Status) string {
	if s.State == "" {
		return recordNoState
	}
	return s.State
}

// recordLines writes the part's state lines from one goroutine until the end
// stops it: a line for the newest state code when it differs from the last
// one written, so a code replaced before the writer runs is not written. The
// end then writes the last line.
type recordLines struct {
	journal func(code string, counts map[string]uint64)
	wake    chan struct{} // one slot: a state waits
	quit    chan struct{} // closed by finish
	done    chan struct{} // closed when the writer has returned

	mu   sync.Mutex
	next recorder.Status // the newest state not written yet
	has  bool
}

// put is the recorder's OnState: it keeps the newest state and returns at
// once. A panic in it is recovered.
func (w *recordLines) put(s recorder.Status) {
	defer func() { _ = recover() }()
	w.mu.Lock()
	w.next, w.has = s, true
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// run writes the state lines until quit; a state that waits when quit comes
// is written first. A panic ends it: the part writes no more state lines.
func (w *recordLines) run() {
	defer close(w.done)
	defer func() { _ = recover() }()
	written := ""
	take := func() {
		w.mu.Lock()
		s, has := w.next, w.has
		w.has = false
		w.mu.Unlock()
		if has && recordCode(s) != written {
			written = recordCode(s)
			w.journal(written, recordCounts(s, false, false))
		}
	}
	for {
		select {
		case <-w.wake:
			take()
		case <-w.quit:
			take()
			return
		}
	}
}

// finish stops the writer, waits for it at most until the deadline, and then
// writes the last line with s, unless the writer had not returned by then: a
// state line must never follow the last. A writer that returned as the
// deadline came still gets its last line. A panic in the line is recovered.
func (w *recordLines) finish(s recorder.Status, late bool, deadline time.Time) {
	close(w.quit)
	t := time.NewTimer(time.Until(deadline))
	defer t.Stop()
	select {
	case <-w.done:
	case <-t.C:
		// Both may be ready, and select picks one at random.
		select {
		case <-w.done:
		default:
			return
		}
	}
	defer func() { _ = recover() }()
	w.journal(recordCode(s), recordCounts(s, true, late))
}
