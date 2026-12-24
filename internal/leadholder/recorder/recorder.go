package recorder

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
	"ataniq/internal/leadrole"
)

// State codes of a [Status]. A state line holds one of them and counts, never
// a path or a recorded byte.
const (
	// StateSnapshotWait: the recorder is attached to the hub and waits for
	// the connection's first snapshot; nothing is written yet.
	StateSnapshotWait = "snapshot-wait"
	// StateRecording: the switch is on, the folders are right and a
	// connection's first snapshot record was written. It stays while the
	// recorder waits a minute after the hub ended its connection, and during
	// the next attach after a rotation until that connection writes its
	// snapshot record or the snapshot bound ends it. It stays too while the
	// recorder, fallen behind, waits for the hub's fresh snapshot after a
	// resync notice, until that snapshot record is written or the same bound
	// ends the connection.
	StateRecording = "recording"
	// StateNoSnapshot: the hub gave no snapshot within the bound, whether
	// the connection's first or the fresh one that follows a resync notice;
	// the connection was ended, what it wrote stays, and the recorder tries
	// again a minute later.
	StateNoSnapshot = "no-snapshot"
	// StateSwitchOff: the switch folder is wrong, or the project's switch
	// file is missing, malformed, wrongly owned or a link. Nothing is
	// recorded.
	StateSwitchOff = "switch-off"
	// StatePeriodOver: the length in the switch file is used up, counted from
	// the start of the project's recording period.
	StatePeriodOver = "period-over"
	// StateFolder: the recordings folder or the project's folder is missing
	// or wrong.
	StateFolder = "folder"
	// StateStartFile: the project's period-start file is malformed, wrongly
	// owned, a link or unreadable, or the temporary name period-start.tmp is
	// a folder or is taken again while the file is written. Another failure
	// of the write is a disk failure.
	StateStartFile = "start-file"
	// StateLowSpace: the file system has less free space than the floor.
	StateLowSpace = "low-space"
	// StateDiskFull: a write failed because the disk is full.
	StateDiskFull = "disk-full"
	// StateDiskHung: a file operation took longer than the operation time.
	StateDiskHung = "disk-hung"
	// StateDiskFailed: another file operation failed.
	StateDiskFailed = "disk-failed"
	// StateNotAttached: the hub refused the recorder, as when the service is
	// closing.
	StateNotAttached = "not-attached"
	// StateEnded: the session ended (an Exit frame came) and the recorder
	// stopped by itself.
	StateEnded = "ended"
)

// Fixed names and forms in the folders.
const (
	// StartFileName is the file in the project's folder that holds the start
	// of the project's recording period.
	StartFileName = "period-start"
	// StartTempName is the name period-start is written under before it is
	// linked to its own name. It is never a period-start or a segment.
	StartTempName = "period-start.tmp"
	// SegmentSuffix ends the name of every segment file.
	SegmentSuffix = ".seg"

	segmentLayout = "20060102T150405.000Z"
	startLayout   = "2006-01-02T15:04:05.000Z"
	maxSwitchFile = 64
	maxStartFile  = 64
	filePerm      = fs.FileMode(0o640)
	// maxHeld is the most frames held after a snapshot while the recorder
	// waits for the Size frame that gives the segment header its size.
	maxHeld = 4
	// tryNames is how many times a segment's start moves on by a
	// millisecond when its name is taken.
	tryNames = 8
	// maxCloses is the most files that wait for the worker to close them.
	maxCloses = 4
	// snapshotWait is the longest a connection may go from its attach to its
	// first snapshot record, and from a resync notice of the hub to the fresh
	// snapshot record that follows it. A connection that has written none by
	// then is ended with StateNoSnapshot and tried again after Limits.Retry.
	snapshotWait = 30 * time.Second
)

// fallbackSize is the header's size when the stream gives none after its
// snapshot: the size a managed terminal starts with.
var fallbackSize = wire.Size{Columns: 80, Rows: 24}

// Limits are the recorder's bounds. A zero field takes its default.
type Limits struct {
	// SegmentBytes ends a segment once it holds this many bytes (4 MiB).
	SegmentBytes int64
	// SegmentAge ends a segment once it is this old (1 hour, at most
	// leadrecord.MaxAt).
	SegmentAge time.Duration
	// CapBytes is the most bytes of segments in the project's folder (1 GiB).
	// The oldest segments go first; the period-start file is never removed.
	CapBytes int64
	// FloorBytes and FloorPercent are the free space under which nothing is
	// recorded: the larger of FloorBytes (5 GiB) and FloorPercent (10) of the
	// file system.
	FloorBytes   uint64
	FloorPercent uint64
	// Retry is the time between two tries after the recording went off, and
	// between two checks of the switch and the free space (1 minute).
	Retry time.Duration
	// OpTimeout is the longest a file operation may take before the disk
	// counts as hung (5 seconds).
	OpTimeout time.Duration
}

func (l Limits) withDefaults() Limits {
	if l.SegmentBytes <= 0 {
		l.SegmentBytes = 4 << 20
	}
	if l.SegmentAge <= 0 {
		l.SegmentAge = time.Hour
	}
	l.SegmentAge = min(l.SegmentAge, leadrecord.MaxAt)
	if l.CapBytes <= 0 {
		l.CapBytes = 1 << 30
	}
	if l.FloorBytes == 0 {
		l.FloorBytes = 5 << 30
	}
	if l.FloorPercent == 0 {
		l.FloorPercent = 10
	}
	l.FloorPercent = min(l.FloorPercent, 100)
	if l.Retry <= 0 {
		l.Retry = time.Minute
	}
	if l.OpTimeout <= 0 {
		l.OpTimeout = 5 * time.Second
	}
	return l
}

// Config is what the caller gives a recorder.
type Config struct {
	// Attach attaches the recorder's connection to the hub and returns at
	// once (serve.Server.Record in the holder). The recorder calls it once
	// per segment with one end of a fresh net.Pipe.
	Attach func(net.Conn) error
	// Folder is the recordings folder, with one folder per project in it.
	Folder string
	// SwitchDir is the switch folder, with one switch file per project.
	SwitchDir string
	// Project is the project key: the name of the project's folder and of
	// its switch file.
	Project string
	// Lead and Launch go into every segment header.
	Lead   string
	Launch wire.LaunchID
	// RootUID owns the recordings folder, the switch folder and the switch
	// file. HolderUID owns the project's folder and writes in it, and DeskGID
	// is the group of the project's folder.
	RootUID, HolderUID, DeskGID uint32
	// Clock and Disk default to SystemClock and OSDisk.
	Clock Clock
	Disk  Disk
	// OnState gets a state line at each change of the state code. It is
	// called from the recorder's goroutine and must return at once.
	OnState func(Status)
	Limits  Limits
}

// Status is the recorder's state line: a code and counts only.
type Status struct {
	// State is one of the State codes, or empty before the first.
	State string
	// Attaches counts the connections the hub took.
	Attaches uint64
	// Segments counts the segment files made.
	Segments uint64
	// Records counts the records written.
	Records uint64
	// Bytes counts the bytes written, headers included.
	Bytes uint64
	// BytesPerHour is the bytes written in the last 60 minutes.
	BytesPerHour uint64
	// Early counts the frames dropped before the first snapshot of a
	// connection, each connection's Welcome included.
	Early uint64
	// Refused counts the records that the segment format refused, as a
	// Welcome or a History after the snapshot. The recording goes on.
	Refused uint64
	// Failures counts the disk failures: a failed or hung file operation, a
	// full disk and too little free space.
	Failures uint64
	// Removed counts the segments that the size cap removed.
	Removed uint64
}

var (
	errHung    = errors.New("recorder: a file operation is hung")
	errStopped = errors.New("recorder: stopped")
)

// Recorder records one lead's stream into segment files.
type Recorder struct {
	cfg     Config
	lim     Limits
	clock   Clock
	disk    Disk
	project string

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	started  atomic.Bool

	mu    sync.Mutex
	st    Status
	rate  rate
	muted bool // Stop was called: no more state lines

	// The rest belongs to the loop's goroutine.
	jobs   chan *job
	closes chan closing
	hung   *job
	length time.Duration
	period time.Time // zero while the project has no period-start file
}

// New checks cfg and returns a recorder that has not started. An error is a
// mistake of the caller's, never a fact of the host: a wrong folder or switch
// is a state of the running recorder.
func New(cfg Config) (*Recorder, error) {
	if cfg.Attach == nil {
		return nil, errors.New("recorder: no attach function")
	}
	if !leadrole.ValidProject(cfg.Project) {
		return nil, errors.New("recorder: the project key is not valid")
	}
	for _, p := range []string{cfg.Folder, cfg.SwitchDir} {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return nil, errors.New("recorder: a folder is not a clean absolute path")
		}
	}
	h := leadrecord.Header{Lead: cfg.Lead, Launch: cfg.Launch, Start: time.UnixMilli(1), Size: fallbackSize}
	if _, err := leadrecord.NewWriter(io.Discard, h); err != nil {
		return nil, fmt.Errorf("recorder: %w", err)
	}
	r := &Recorder{
		cfg: cfg, lim: cfg.Limits.withDefaults(), clock: cfg.Clock, disk: cfg.Disk,
		project: filepath.Join(cfg.Folder, cfg.Project),
		stop:    make(chan struct{}), done: make(chan struct{}),
		jobs: make(chan *job), closes: make(chan closing, maxCloses),
	}
	if r.clock == nil {
		r.clock = SystemClock{}
	}
	if r.disk == nil {
		r.disk = OSDisk{}
	}
	return r, nil
}

// Start starts the recorder's goroutines. A second call does nothing.
func (r *Recorder) Start() {
	if r.started.Swap(true) {
		return
	}
	go r.worker()
	go r.loop()
}

// Stop ends the recording and waits for the recorder at most budget. It closes
// the connection at once, so the hub never waits for the recorder, and leaves
// a hung file operation behind: the segment may lose its tail. It reports
// whether the recorder's loop ended within the budget.
//
// Stop mutes the state lines first: no state change made after Stop was
// called is delivered. A line that was being delivered when Stop was called
// may still run when Stop returns false; when it returns true, none runs, as
// the lines run on the loop's goroutine. Either way the worker may still
// finish the one file operation it is in (a hung one returns when the disk
// does) and close the files it was handed.
func (r *Recorder) Stop(budget time.Duration) bool {
	r.mu.Lock()
	r.muted = true
	r.mu.Unlock()
	r.stopOnce.Do(func() { close(r.stop) })
	if !r.started.Load() {
		return true
	}
	t := r.clock.NewTimer(budget)
	defer t.Stop()
	select {
	case <-r.done:
		return true
	case <-t.C():
		return false
	}
}

// Status returns the recorder's state line now.
func (r *Recorder) Status() Status {
	now := r.clock.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.st
	s.BytesPerHour = r.rate.hour(now)
	return s
}

func (r *Recorder) stopping() bool {
	select {
	case <-r.stop:
		return true
	default:
		return false
	}
}

func (r *Recorder) setState(code string) {
	now := r.clock.Now()
	r.mu.Lock()
	if diskCode(code) {
		r.st.Failures++
	}
	if r.st.State == code {
		r.mu.Unlock()
		return
	}
	r.st.State = code
	s := r.st
	s.BytesPerHour = r.rate.hour(now)
	deliver := r.cfg.OnState != nil && !r.muted
	r.mu.Unlock()
	// The decision is made under the lock that Stop takes to mute, so a
	// change after Stop is never delivered; OnState itself runs unlocked so
	// that Stop never waits for it.
	if deliver {
		r.cfg.OnState(s)
	}
}

func diskCode(code string) bool {
	switch code {
	case StateLowSpace, StateDiskFull, StateDiskHung, StateDiskFailed:
		return true
	}
	return false
}

func (r *Recorder) count(f func(*Status)) {
	r.mu.Lock()
	f(&r.st)
	r.mu.Unlock()
}

func (r *Recorder) wrote(n int) {
	now := r.clock.Now()
	r.mu.Lock()
	r.st.Bytes += uint64(n)
	r.rate.add(now, uint64(n))
	r.mu.Unlock()
}

// errCode is the state of a failed file operation.
func errCode(err error) string {
	switch {
	case errors.Is(err, errHung):
		return StateDiskHung
	case errors.Is(err, syscall.ENOSPC):
		return StateDiskFull
	}
	return StateDiskFailed
}

// rate is the bytes written in each of the last 60 minutes.
type rate struct {
	minute [60]int64
	bytes  [60]uint64
}

func minuteOf(t time.Time) (int64, int) {
	m := t.Unix() / 60
	return m, int((m%60 + 60) % 60)
}

func (q *rate) add(now time.Time, n uint64) {
	m, i := minuteOf(now)
	if q.minute[i] != m {
		q.minute[i], q.bytes[i] = m, 0
	}
	q.bytes[i] += n
}

func (q *rate) hour(now time.Time) uint64 {
	m, _ := minuteOf(now)
	var sum uint64
	for i, at := range q.minute {
		if at > m-60 && at <= m {
			sum += q.bytes[i]
		}
	}
	return sum
}

// job is one file operation in the worker. When the loop gives up on it, the
// worker runs its cleanup once it returns.
type job struct {
	fn      func() error
	cleanup func()
	mu      sync.Mutex
	done    bool
	gaveUp  bool
	err     error
	res     chan struct{}
}

// worker runs the file operations one at a time, and closes (and removes)
// the files the loop let go of. A close waits behind an operation that hangs
// on the same file, and the loop never waits for it.
func (r *Recorder) worker() {
	for {
		var j *job
		select {
		case c := <-r.closes:
			c.run(r.disk)
			continue
		case next, ok := <-r.jobs:
			if !ok {
				for {
					select {
					case c := <-r.closes:
						c.run(r.disk)
					default:
						return
					}
				}
			}
			j = next
		}
		err := j.fn()
		j.mu.Lock()
		j.done, j.err = true, err
		gaveUp := j.gaveUp
		j.mu.Unlock()
		close(j.res)
		if gaveUp && j.cleanup != nil {
			j.cleanup()
		}
	}
}

// do runs fn in the worker and waits at most the operation time. While an
// operation the loop gave up on has not returned, it runs nothing and returns
// errHung, so a hung disk holds one goroutine, not one per try.
func (r *Recorder) do(fn func() error, cleanup func()) error {
	if r.hung != nil {
		select {
		case <-r.hung.res:
			r.hung = nil
		default:
			return errHung
		}
	}
	j := &job{fn: fn, cleanup: cleanup, res: make(chan struct{})}
	t := r.clock.NewTimer(r.lim.OpTimeout)
	defer t.Stop()
	select {
	case r.jobs <- j:
	case <-t.C():
		return errHung
	case <-r.stop:
		return errStopped
	}
	gone := errHung
	select {
	case <-j.res:
		return j.err
	case <-t.C():
	case <-r.stop:
		gone = errStopped
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.done {
		return j.err
	}
	j.gaveUp = true
	r.hung = j
	return gone
}

func (r *Recorder) sleep(d time.Duration) bool {
	t := r.clock.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C():
		return true
	case <-r.stop:
		return false
	}
}

type outcome int

const (
	outStopped outcome = iota // Stop was called
	outEnded                  // the session ended
	outRotate                 // the segment is full or old: attach again now
	outAgain                  // the hub ended the connection: attach again after Retry
	outOff                    // the recording went off: try again after Retry
)

func (r *Recorder) loop() {
	defer close(r.done)
	defer close(r.jobs)
	var wait time.Duration
	rotated := false
	for {
		if wait > 0 && !r.sleep(wait) {
			return
		}
		if r.stopping() {
			return
		}
		wait = r.lim.Retry
		if code := r.ready(); code != "" {
			if r.stopping() {
				return
			}
			r.setState(code)
			rotated = false
			continue
		}
		out, code := r.connection(rotated)
		rotated = out == outRotate
		switch out {
		case outStopped:
			return
		case outEnded:
			r.setState(StateEnded)
			return
		case outRotate:
			wait = 0
		case outOff:
			if r.stopping() {
				return
			}
			r.setState(code)
		}
	}
}

// verdict is what a check of the folders found.
type verdict struct {
	code   string
	length time.Duration
	period time.Time
}

// ready checks the switch, the folders, the period and the free space, as one
// bounded operation, and returns the state code that stops the recording, or
// "" when it may go on.
func (r *Recorder) ready() string {
	now := r.clock.Now()
	var v verdict
	if err := r.do(func() error { v = r.check(now); return nil }, nil); err != nil {
		return errCode(err)
	}
	if v.code == "" {
		r.length, r.period = v.length, v.period
	}
	return v.code
}

// rootDir reports whether path is a folder, not a link, owned by root and
// writable by no one else.
func (r *Recorder) rootDir(path string) bool {
	fi, err := r.disk.Lstat(path)
	return err == nil && fi.Mode.IsDir() && fi.UID == r.cfg.RootUID && fi.Mode.Perm()&0o022 == 0
}

// projectMode is the mode of the project's folder: setgid, so that every file
// gets the desk group, and 0750.
const projectMode = fs.ModeDir | fs.ModeSetgid | 0o750

func (r *Recorder) check(now time.Time) verdict {
	if !r.rootDir(r.cfg.SwitchDir) {
		return verdict{code: StateSwitchOff}
	}
	data, fi, err := r.disk.ReadSmall(filepath.Join(r.cfg.SwitchDir, r.cfg.Project), maxSwitchFile)
	if err != nil || !fi.Mode.IsRegular() || fi.UID != r.cfg.RootUID || fi.Mode.Perm()&0o022 != 0 {
		return verdict{code: StateSwitchOff}
	}
	length, ok := ParseLength(data)
	if !ok {
		return verdict{code: StateSwitchOff}
	}
	if !r.rootDir(r.cfg.Folder) {
		return verdict{code: StateFolder}
	}
	pi, err := r.disk.Lstat(r.project)
	if err != nil || pi.UID != r.cfg.HolderUID || pi.GID != r.cfg.DeskGID ||
		pi.Mode&(fs.ModeType|fs.ModePerm|fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != projectMode {
		return verdict{code: StateFolder}
	}
	period, code := r.readStart()
	if code != "" {
		return verdict{code: code}
	}
	if !period.IsZero() && !now.Before(period.Add(length)) {
		return verdict{code: StatePeriodOver}
	}
	free, total, err := r.disk.Free(r.project)
	if err != nil {
		return verdict{code: StateDiskFailed}
	}
	if floor := max(r.lim.FloorBytes, total/100*r.lim.FloorPercent); free < floor {
		return verdict{code: StateLowSpace}
	}
	return verdict{length: length, period: period}
}

// MaxLength is the longest length a switch file may hold.
const MaxLength = 366 * 24 * time.Hour

// ParseLength reads a switch file: one line with a whole number and the unit d
// (days) or h (hours), as "7d", with or without a newline at its end, from one
// hour to MaxLength. Anything else is malformed.
func ParseLength(data []byte) (time.Duration, bool) {
	s := strings.TrimSuffix(string(data), "\n")
	if len(s) < 2 || len(s) > 5 {
		return 0, false
	}
	digits, unit := s[:len(s)-1], s[len(s)-1]
	if digits[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0, false
	}
	var d time.Duration
	switch unit {
	case 'd':
		d = time.Duration(n) * 24 * time.Hour
	case 'h':
		d = time.Duration(n) * time.Hour
	default:
		return 0, false
	}
	if d > MaxLength {
		return 0, false
	}
	return d, true
}

func formatStart(t time.Time) string { return t.UTC().Format(startLayout) + "\n" }

func parseStart(data []byte) (time.Time, bool) {
	s := string(data)
	t, err := time.Parse(startLayout, strings.TrimSuffix(s, "\n"))
	if err != nil || formatStart(t) != s || t.UnixMilli() < 1 {
		return time.Time{}, false
	}
	return t, true
}

// SegmentName is the name of the segment that starts at start: its time in
// UTC to the millisecond, so that names sort as the segments' starts.
func SegmentName(start time.Time) string {
	return start.UTC().Format(segmentLayout) + SegmentSuffix
}

func segmentStart(name string) (time.Time, bool) {
	base, ok := strings.CutSuffix(name, SegmentSuffix)
	if !ok {
		return time.Time{}, false
	}
	t, err := time.Parse(segmentLayout, base)
	if err != nil || SegmentName(t) != name {
		return time.Time{}, false
	}
	return t, true
}

// stamped is a frame and the time it was read.
type stamped struct {
	at  time.Time
	f   wire.Frame
	err error
}

func (r *Recorder) read(c net.Conn, out chan<- stamped, quit <-chan struct{}) {
	rd := wire.NewReader(c, wire.ToClient)
	for {
		f, err := rd.Next()
		select {
		case out <- stamped{at: r.clock.Now(), f: f, err: err}:
		case <-quit:
			return
		}
		if err != nil {
			return
		}
	}
}

// connection attaches one connection to the hub and records it until it ends.
// The state is snapshot-wait from the attach until the connection's first
// snapshot record is written, then recording; a connection that follows a
// rotation (rotated) keeps recording instead. A connection that has written
// no snapshot record within snapshotWait of its attach is ended with
// no-snapshot, unless an Exit came first. The same bound starts again at each
// resync notice after the first snapshot record (the hub dropped output and
// sends no more until a fresh snapshot) and ends at the next snapshot record
// that is written; an Exit ends it, and after an Exit nothing starts it. The
// state stays recording meanwhile.
func (r *Recorder) connection(rotated bool) (outcome, string) {
	hub, mine := net.Pipe()
	if err := r.cfg.Attach(hub); err != nil {
		_ = hub.Close()
		_ = mine.Close()
		return outOff, StateNotAttached
	}
	r.count(func(s *Status) { s.Attaches++ })
	if !rotated {
		r.setState(StateSnapshotWait)
	}
	quit := make(chan struct{})
	frames := make(chan stamped)
	go r.read(mine, frames, quit)
	c := &conn{r: r, waiting: true}
	// The hub is let go before the segment is closed, so a hung close never
	// holds the hub's sender.
	end := func() {
		close(quit)
		_ = mine.Close()
		_ = hub.Close()
		c.close()
	}
	defer end()
	tick := r.clock.NewTimer(r.lim.Retry)
	defer func() { tick.Stop() }()
	// The bound on the first snapshot record, and again on the fresh one
	// after a resync notice. While no snapshot record is awaited, or after
	// an Exit, the bound's channel is nil, so a timer that fired by then
	// never ends the connection. The deferred stop is of the current timer.
	bound := r.clock.NewTimer(snapshotWait)
	defer func() { bound.Stop() }()
	boundC := bound.C()
	for {
		select {
		case <-r.stop:
			return outStopped, ""
		case <-boundC:
			return outOff, StateNoSnapshot
		case fr := <-frames:
			if fr.err != nil {
				if code := c.ended(); code != "" {
					return outOff, code
				}
				if c.exit {
					return outEnded, ""
				}
				return outAgain, ""
			}
			code := c.frame(fr.at, fr.f)
			// After an Exit the session is over and no snapshot comes: the
			// recorder waits for the connection's end, as the minute check
			// does, and the bound no longer ends it. Nor does it once the
			// awaited snapshot record is written. A resync notice starts it
			// anew, from now.
			switch {
			case c.exit || !c.waiting:
				bound.Stop()
				boundC = nil
			case c.restart:
				bound.Stop()
				bound = r.clock.NewTimer(snapshotWait)
				boundC = bound.C()
			}
			c.restart = false
			if code != "" {
				return outOff, code
			}
			// After an Exit the session is over: a new connection would be
			// refused, so the segment is never ended for its size or age,
			// and the recorder waits for the connection's end.
			if !c.exit && c.full(fr.at) {
				return outRotate, ""
			}
		case <-tick.C():
			if !c.exit {
				if code := r.ready(); code != "" {
					return outOff, code
				}
				if c.full(r.clock.Now()) {
					return outRotate, ""
				}
			}
			tick = r.clock.NewTimer(r.lim.Retry)
		}
	}
}

// conn is the recording of one connection.
type conn struct {
	r        *Recorder
	snapped  bool
	recorded bool // its first snapshot record was written
	held     []stamped
	seg      *segment
	exit     bool
	// waiting is true while a snapshot record is awaited: from the attach
	// to the first one, and from a resync notice to the next one written.
	// restart is set by a resync notice, so that the loop starts the bound
	// anew; the loop clears it after each frame.
	waiting bool
	restart bool
}

// segment is one open segment file.
type segment struct {
	bw     *boundedWriter
	w      *leadrecord.Writer
	first  time.Time     // when its snapshot was read
	offset time.Duration // first less the header's whole milliseconds
	last   time.Duration
}

func (c *conn) frame(at time.Time, f wire.Frame) string {
	if f.Type == wire.TypeExit {
		c.exit = true
	}
	if !c.snapped {
		if f.Type != wire.TypeSnapshot {
			c.r.count(func(s *Status) { s.Early++ })
			return ""
		}
		c.snapped = true
		c.held = append(c.held, stamped{at: at, f: f})
		return ""
	}
	if c.seg != nil {
		return c.append(at, f)
	}
	c.held = append(c.held, stamped{at: at, f: f})
	switch f.Type {
	case wire.TypeSize:
		if size, err := wire.DecodeSize(f.Payload); err == nil {
			return c.open(size)
		}
	case wire.TypeModes:
		if len(c.held) < maxHeld {
			return ""
		}
	}
	return c.open(fallbackSize)
}

// ended writes what is held when the connection ends after its snapshot and
// before the Size frame.
func (c *conn) ended() string {
	if c.seg == nil && len(c.held) > 0 {
		return c.open(fallbackSize)
	}
	return ""
}

func (c *conn) full(now time.Time) bool {
	return c.seg != nil && (c.seg.bw.n >= c.r.lim.SegmentBytes || now.Sub(c.seg.first) >= c.r.lim.SegmentAge)
}

// open makes the segment of the held snapshot and writes what is held.
func (c *conn) open(size wire.Size) string {
	r := c.r
	first := c.held[0].at
	start := time.UnixMilli(first.UnixMilli()).UTC()
	if r.period.IsZero() {
		period, code := r.writeStart(start)
		if code != "" {
			return code
		}
		r.period = period
	}
	if !first.Before(r.period.Add(r.length)) {
		return StatePeriodOver
	}
	if code := r.enforceCap(); code != "" {
		return code
	}
	h := leadrecord.Header{Lead: r.cfg.Lead, Launch: r.cfg.Launch, Size: size}
	h.Start = start
	if _, err := leadrecord.NewWriter(io.Discard, h); err != nil {
		h.Size = fallbackSize
	}
	for range tryNames {
		path := filepath.Join(r.project, SegmentName(h.Start))
		f, err := r.create(path)
		if errors.Is(err, fs.ErrExist) {
			h.Start = h.Start.Add(time.Millisecond)
			continue
		}
		if err != nil {
			return errCode(err)
		}
		bw := &boundedWriter{r: r, f: f}
		w, err := leadrecord.NewWriter(bw, h)
		if err != nil {
			r.discard(f, path)
			return errCode(err)
		}
		r.count(func(s *Status) { s.Segments++ })
		c.seg = &segment{bw: bw, w: w, first: first, offset: first.Round(0).Sub(h.Start)}
		held := c.held
		c.held = nil
		for i, s := range held {
			if code := c.append(s.at, s.f); code != "" {
				if i == 0 {
					// The snapshot did not get in.
					c.seg = nil
					r.discard(f, path)
				}
				return code
			}
			if i == 0 && !c.recorded {
				// The connection's first snapshot record is written.
				c.recorded, c.waiting = true, false
				r.setState(StateRecording)
			}
		}
		return ""
	}
	return StateDiskFailed
}

// resynced notes a Notice frame after the connection's first snapshot record:
// one of reason resync means the hub dropped output and sends none until a
// fresh snapshot, so a snapshot record is awaited again. A frame that does not
// decode, one of another reason and any frame after an Exit change nothing.
// The frame is judged, not its record.
func (c *conn) resynced(f wire.Frame) {
	if f.Type != wire.TypeNotice || !c.recorded || c.exit {
		return
	}
	if n, err := wire.DecodeNotice(f.Payload); err == nil && n.Reason == wire.ReasonResync {
		c.waiting, c.restart = true, true
	}
}

func (c *conn) append(at time.Time, f wire.Frame) string {
	seg := c.seg
	c.resynced(f)
	d := max(at.Sub(seg.first)+seg.offset, seg.last)
	if err := seg.w.Append(leadrecord.Record{At: d, Frame: f}); err != nil {
		if seg.bw.failed != nil {
			return errCode(seg.bw.failed)
		}
		c.r.count(func(s *Status) { s.Refused++ })
		return ""
	}
	seg.last = d
	c.r.count(func(s *Status) { s.Records++ })
	if f.Type == wire.TypeSnapshot && c.recorded {
		// A fresh snapshot record is written: the wait is over. The
		// connection's first one is noted by open.
		c.waiting, c.restart = false, false
	}
	return ""
}

func (c *conn) close() {
	if c.seg != nil {
		c.r.closeFile(c.seg.bw.f)
		c.seg = nil
	}
}

// boundedWriter writes a segment file through the worker.
type boundedWriter struct {
	r      *Recorder
	f      File
	n      int64
	failed error
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	var n int
	err := b.r.do(func() error {
		var err error
		n, err = b.f.Write(p)
		return err
	}, nil)
	if err == nil && n < len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		b.failed = err
		return 0, err
	}
	b.n += int64(n)
	b.r.wrote(n)
	return n, nil
}

// create makes a file of mode 0640. A file that comes after the loop gave up
// on the operation is closed and removed: it is empty.
func (r *Recorder) create(path string) (File, error) {
	var f File
	err := r.do(func() error {
		var err error
		f, err = r.disk.Create(path, filePerm)
		return err
	}, func() {
		if f != nil {
			_ = f.Close()
			_ = r.disk.Remove(path)
		}
	})
	if err != nil {
		return nil, err
	}
	return f, nil
}

// closing is a file the loop let go of. remove, when set, is its path: the
// file holds no snapshot and goes.
type closing struct {
	f      File
	remove string
}

func (c closing) run(d Disk) {
	_ = c.f.Close()
	if c.remove != "" {
		_ = d.Remove(c.remove)
	}
}

// closeFile hands f to the worker to close and does not wait.
func (r *Recorder) closeFile(f File) { r.letGo(closing{f: f}) }

// discard hands f to the worker to close and remove: a segment file without
// a snapshot record (no header, a cut header, or a header alone) plays
// nothing.
func (r *Recorder) discard(f File, path string) { r.letGo(closing{f: f, remove: path}) }

// letGo queues c for the worker. The queue holds more than the one segment a
// connection has; should it be full, a goroutine of its own does it.
func (r *Recorder) letGo(c closing) {
	select {
	case r.closes <- c:
	default:
		go c.run(r.disk)
	}
}

// readStart reads the period-start file in the worker: the zero time when
// there is none, else its time or the code that stops the recording.
func (r *Recorder) readStart() (time.Time, string) {
	data, fi, err := r.disk.ReadSmall(filepath.Join(r.project, StartFileName), maxStartFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return time.Time{}, ""
	case err != nil || !fi.Mode.IsRegular() || fi.UID != r.cfg.HolderUID || fi.Mode.Perm()&0o022 != 0:
		return time.Time{}, StateStartFile
	}
	period, ok := parseStart(data)
	if !ok {
		return time.Time{}, StateStartFile
	}
	return period, ""
}

// writeStart makes the period-start file atomically and returns the start of
// the period, or the code that stops the recording. The line is written to
// StartTempName (exclusively, without following a link, mode 0640), synced
// and closed, and then linked to period-start, which fails when period-start
// exists: then that one is read and judged as the check does, and never
// replaced. A temporary name left by a crash is unlinked first (unlink never
// follows a link), so a file or a link there never redirects the write and
// never counts as a failure. A folder there cannot be unlinked: that stops the
// recording with start-file until it is removed. Any other failure of the
// unlink is a disk failure, as every other failed file operation.
func (r *Recorder) writeStart(start time.Time) (time.Time, string) {
	path := filepath.Join(r.project, StartFileName)
	tmp := filepath.Join(r.project, StartTempName)
	var period time.Time
	var code string
	err := r.do(func() error {
		if err := r.disk.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if r.isFolder(tmp, err) {
				code = StateStartFile
				return nil
			}
			return err
		}
		f, err := r.disk.Create(tmp, filePerm)
		if errors.Is(err, fs.ErrExist) {
			code = StateStartFile // planted again between the unlink and the create
			return nil
		}
		if err != nil {
			return err
		}
		line := formatStart(start)
		n, err := f.Write([]byte(line))
		if err == nil && n < len(line) {
			err = io.ErrShortWrite
		}
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = r.disk.Link(tmp, path)
		}
		_ = r.disk.Remove(tmp)
		switch {
		case err == nil:
			period = start
		case errors.Is(err, fs.ErrExist):
			if period, code = r.readStart(); code == "" && period.IsZero() {
				code = StateStartFile
			}
		default:
			return err
		}
		return nil
	}, nil)
	if err != nil {
		return time.Time{}, errCode(err)
	}
	return period, code
}

// isFolder reports whether err, the error of removing path, says that path is
// a folder: EISDIR, or EPERM where the system answers so for a folder (the
// folder is then looked at). It runs in the worker.
func (r *Recorder) isFolder(path string, err error) bool {
	switch {
	case errors.Is(err, syscall.EISDIR):
		return true
	case errors.Is(err, syscall.EPERM):
		fi, lerr := r.disk.Lstat(path)
		return lerr == nil && fi.Mode.IsDir()
	}
	return false
}

// enforceCap removes the oldest segments of the project's folder until they
// and one more full segment fit in the cap. Every segment there is closed.
func (r *Recorder) enforceCap() string {
	var removed uint64
	err := r.do(func() error {
		names, err := r.disk.List(r.project)
		if err != nil {
			return err
		}
		type seg struct {
			name string
			size int64
		}
		var segs []seg
		var total int64
		for _, name := range names {
			if _, ok := segmentStart(name); !ok {
				continue
			}
			fi, err := r.disk.Lstat(filepath.Join(r.project, name))
			if err != nil || !fi.Mode.IsRegular() {
				continue
			}
			segs = append(segs, seg{name, fi.Size})
			total += fi.Size
		}
		slices.SortFunc(segs, func(a, b seg) int { return strings.Compare(a.name, b.name) })
		for _, s := range segs {
			if total+r.lim.SegmentBytes <= r.lim.CapBytes {
				break
			}
			if err := r.disk.Remove(filepath.Join(r.project, s.name)); err != nil {
				return err
			}
			total -= s.size
			removed++
		}
		return nil
	}, nil)
	if err != nil {
		return errCode(err)
	}
	r.count(func(s *Status) { s.Removed += removed })
	return ""
}
