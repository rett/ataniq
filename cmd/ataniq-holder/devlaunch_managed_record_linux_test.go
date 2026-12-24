//go:build linux && ataniq_devlaunch

package main

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/recorder"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadrecord"
	"ataniq/internal/leadunit"
)

// The tests of the dev launch build's record part (managed_record_linux.go):
// its run in a released managed start of the serve rig, over a real hub of
// the attach service, with a socket as the holder's standard error so that
// the part's journal lines are sent (rigJournal), and its steps alone. Root's
// uid is the test user's, so that the test can make root's switch and
// folders, the desk group is the project folder's own, and the disk answers
// its free space with fixed numbers, so that no test depends on the host's.

// withRecord sets the record part's settings for the test.
func withRecord(t *testing.T, s recordSettings) {
	old := recordConfig
	recordConfig = s
	t.Cleanup(func() { recordConfig = old })
}

// recordWideWait is the end's wait of the tests whose stop must not be late:
// the recorder's own (recordSettings.endWait) and the seam's
// (partEndDeadline). A stop that waited on a hung disk would run it out and
// say stop-late=1; a slow host comes nowhere near it.
const recordWideWait = 10 * time.Second

// withEndDeadline sets the seam's wait of the end steps for the test.
func withEndDeadline(t *testing.T, d time.Duration) {
	old := partEndDeadline
	partEndDeadline = d
	t.Cleanup(func() { partEndDeadline = old })
}

// withDeskGroup makes the desk group's lookup give gid, or err when set.
func withDeskGroup(t *testing.T, gid uint32, err error) {
	old := lookupDeskGroup
	lookupDeskGroup = func(string) (uint32, error) { return gid, err }
	t.Cleanup(func() { lookupDeskGroup = old })
}

// recordDisk is the host's disk with room enough, whatever the test's file
// system has free, and segment writes that wait while hang is set.
type recordDisk struct {
	recorder.OSDisk
	mu   sync.Mutex
	hang chan struct{}
}

func (d *recordDisk) Free(string) (uint64, uint64, error) { return 100 << 30, 200 << 30, nil }

func (d *recordDisk) Create(path string, perm fs.FileMode) (recorder.File, error) {
	f, err := d.OSDisk.Create(path, perm)
	if err != nil || !strings.HasSuffix(path, recorder.SegmentSuffix) {
		return f, err
	}
	return &recordSegFile{File: f, d: d}, nil
}

// hangWrites makes every later segment write wait until the test ends.
func (d *recordDisk) hangWrites(t *testing.T) {
	c := make(chan struct{})
	t.Cleanup(func() { close(c) })
	d.mu.Lock()
	d.hang = c
	d.mu.Unlock()
}

type recordSegFile struct {
	recorder.File
	d *recordDisk
}

func (f *recordSegFile) Write(p []byte) (int, error) {
	f.d.mu.Lock()
	hang := f.d.hang
	f.d.mu.Unlock()
	if hang != nil {
		<-hang
	}
	return f.File.Write(p)
}

// recordFolders makes, under root, the recordings folder and the project's
// folder of key as the recorder's rules want them, and root's switch of the
// project with seven days when on. It makes the desk group the project
// folder's group and returns the project's folder.
func recordFolders(t *testing.T, root, key string, on bool) string {
	t.Helper()
	lay := hostlayout.Current()
	capDir(t, hostJoin(root, lay.RecordingSwitchDir), 0o755)
	if on {
		recordSwitch(t, root, key)
	}
	recs := hostJoin(root, lay.RecordingsDir)
	capDir(t, recs, 0o755)
	proj := filepath.Join(recs, key)
	capDir(t, proj, os.ModeSetgid|0o750)
	fi, err := os.Lstat(proj)
	if err != nil {
		t.Fatal(err)
	}
	withDeskGroup(t, fi.Sys().(*syscall.Stat_t).Gid, nil)
	return proj
}

// recordSwitch writes root's switch of key under root: seven days.
func recordSwitch(t *testing.T, root, key string) string {
	t.Helper()
	p := filepath.Join(hostJoin(root, hostlayout.Current().RecordingSwitchDir), key)
	if err := os.WriteFile(p, []byte("7d\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// recordServer is the rig's server with a real hub behind its Record: the
// fake server serves the start sequence, and a service of serve.New in its
// scratch mode, over the same session, serves the recorder. Its Serve ends
// once both have ended, so the holder waits for the hub's end of the session
// as it waits for the real managed service's.
type recordServer struct {
	managedServer
	hub    *serve.Server
	attach func(net.Conn) error // nil is the hub's Record
}

func (s *recordServer) Serve() error {
	hubDone := make(chan struct{})
	go func() { _ = s.hub.Serve(); close(hubDone) }()
	err := s.managedServer.Serve()
	<-hubDone
	return err
}

func (s *recordServer) Close() error {
	err := s.managedServer.Close()
	_ = s.hub.Close()
	return err
}

func (s *recordServer) Record(c net.Conn) error {
	if s.attach != nil {
		return s.attach(c)
	}
	return s.hub.Record(c)
}

// recordRun is a recording rig: the serve rig, its journal and its disk.
type recordRun struct {
	*srig
	journal *journalSocket
	disk    *recordDisk
}

// recordRig is a serve rig whose start the fake RunHolder releases, with the
// dev launch build's own parts, the record part's settings (root's uid the
// test user's, the disk of the test, then tweak, and recordWideWait as the
// part's end wait and the seam's) and captureStepWait, and a journal socket as
// the holder's standard error. Its service has a real hub
// for the recorder (recordServer); attach, when set, replaces the hub's
// Record.
func recordRig(t *testing.T, tweak func(*recorder.Config), attach func(net.Conn) error) *recordRun {
	t.Helper()
	f := newMFix(t)
	r := newSRig(t, f)
	r.start, r.serveEndsWithSession = releaseStart, true
	disk := &recordDisk{}
	withRecord(t, recordSettings{rootUID: uint32(os.Geteuid()), endWait: recordWideWait, tweak: func(c *recorder.Config) {
		c.Disk = disk
		if tweak != nil {
			tweak(c)
		}
	}})
	withStepWait(t, captureStepWait)
	withEndDeadline(t, recordWideWait)
	dir, err := os.MkdirTemp("", "rec")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	inner := f.tweak
	f.tweak = func(d *deps) {
		inner(d)
		made := d.managed.newServer
		d.managed.newServer = func(c serve.Config) (managedServer, error) {
			fake, err := made(c)
			if err != nil {
				return nil, err
			}
			hub, err := serve.New(serve.Config{
				Session: c.Session, Log: c.Log, Lead: c.Lead, Epoch: c.Epoch, Runtime: c.Runtime, RuntimeVersion: c.RuntimeVersion,
				Dir: dir, DaemonLock: filepath.Join(dir, "daemon.lock"), FlushWait: c.FlushWait, NoticeWait: c.NoticeWait, Now: c.Now,
			})
			if err != nil {
				t.Errorf("the test's hub: %v", err)
				return nil, err
			}
			return &recordServer{managedServer: fake, hub: hub, attach: attach}, nil
		}
	}
	return &recordRun{srig: r, journal: rigJournal(t, r), disk: disk}
}

// released runs the rig's holder through a released start.
func (r *recordRun) released(t *testing.T) {
	t.Helper()
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r.srig)
	r.stillServing()
}

// awaitLine waits, for at most 10 s, for a line of the part with code.
func (r *recordRun) awaitLine(t *testing.T, code string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if slices.Contains(recordCodes(recordJournal(t, r.journal.text(t))), code) {
			return
		}
	}
	t.Fatalf("no line %q came; the journal holds %q", code, r.journal.text(t))
}

// recordLine is one journal line of the record part.
type recordLine struct {
	code   string
	counts map[string]uint64
}

// recordLinePattern is the form of a line of the part: its name, a code word
// and counts only.
var recordLinePattern = regexp.MustCompile(`^ataniq-holder: part-record: ([a-z0-9-]+)((?: [a-z0-9-]+=[0-9]+)*)$`)

// otherPartLine is the start of a journal line of a part, with the part's
// name: the dev launch build's other parts write their own lines (the inject
// part one per started launch).
var otherPartLine = regexp.MustCompile(`^ataniq-holder: part-([a-z0-9-]+): `)

// recordKeys are the keys of the counts of a state line; the last line has
// final besides, and stop-late when the recorder did not stop in time.
var recordKeys = []string{"attaches", "bytes", "bytes-per-hour", "early", "failures", "records", "refused", "removed", "segments"}

// recordJournal parses the holder's output, which must be the record part's
// lines and nothing else, each of the form, but for the lines of the other
// parts, which it skips.
func recordJournal(t *testing.T, out string) []recordLine {
	t.Helper()
	var lines []recordLine
	for _, s := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if s == "" {
			continue
		}
		if p := otherPartLine.FindStringSubmatch(s); p != nil && p[1] != "record" {
			continue
		}
		m := recordLinePattern.FindStringSubmatch(s)
		if m == nil {
			t.Errorf("the holder wrote %q, which is not a line of the record part", s)
			continue
		}
		l := recordLine{code: m[1], counts: map[string]uint64{}}
		for _, kv := range strings.Fields(m[2]) {
			k, v, _ := strings.Cut(kv, "=")
			n, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				t.Errorf("the line %q has a count that is not decimal", s)
			}
			l.counts[k] = n
		}
		lines = append(lines, l)
	}
	return lines
}

// recordCodes are the codes of lines, the last line's with "+final".
func recordCodes(lines []recordLine) []string {
	var out []string
	for _, l := range lines {
		if l.counts[recordFinal] == 1 {
			out = append(out, l.code+"+final")
			continue
		}
		out = append(out, l.code)
	}
	return out
}

// recordSettled is codes without a first snapshot-wait line. Against the real
// hub, which sends its snapshot at once, the recorder is snapshot-wait from
// its attach and recording microseconds later, and the part's mailbox keeps
// only the newest state, so the snapshot-wait line may be replaced before the
// writer runs.
func recordSettled(codes []string) []string {
	if len(codes) > 0 && codes[0] == recorder.StateSnapshotWait {
		return codes[1:]
	}
	return codes
}

// segmentsOf lists the segment files of the project's folder.
func segmentsOf(t *testing.T, proj string) []string {
	t.Helper()
	ents, err := os.ReadDir(proj)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), recorder.SegmentSuffix) {
			out = append(out, filepath.Join(proj, e.Name()))
		}
	}
	return out
}

// awaitSegment waits, for at most 10 s, for a segment file whose header and
// snapshot were written, and returns its path.
func awaitSegment(t *testing.T, proj string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range segmentsOf(t, proj) {
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			rd, err := leadrecord.NewReader(f)
			if err == nil {
				_, err = rd.Next()
			}
			f.Close()
			if err == nil {
				return p
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no segment with its snapshot appeared in the project's folder")
	return ""
}

// recordStopTime is the stop time: the unit's TimeoutStopSec and the daemon's
// wait after its SIGTERM, whichever is smaller.
func recordStopTime(t *testing.T) time.Duration {
	t.Helper()
	var stop time.Duration
	for _, p := range leadunit.FixedProperties() {
		if p.Name == "TimeoutStopSec" {
			var err error
			if stop, err = time.ParseDuration(p.Value); err != nil {
				t.Fatal(err)
			}
		}
	}
	if stop <= 0 {
		t.Fatal("the unit has no TimeoutStopSec")
	}
	return min(stop, leadlifecycle.TermWait)
}

// recordPartEvents are the reasons of the event lines of the record part's
// state: the seam's own words only, as start-late.
func recordPartEvents(r *srig) []string {
	var out []string
	for _, e := range r.events() {
		if e.Event == eventlog.EventState && e.State == partStatePrefix+"record" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// TestManagedRecordStarts: after the release the recorder writes a segment of
// this launch into the project's folder (its header's lead, epoch and intent
// are the record's, its mode 0640), and the journal's first line says
// snapshot-wait (which the part's mailbox may replace) and then recording,
// with the counts; the last line counts the segment and its bytes; the holder
// ends as without the part.
func TestManagedRecordStarts(t *testing.T) {
	r := recordRig(t, nil, nil)
	key := r.base.Key.Project
	proj := recordFolders(t, r.root, key, true)
	r.released(t)
	if _, err := r.slave.Write([]byte("a recorded screen\r\n")); err != nil {
		t.Fatal(err)
	}
	seg := awaitSegment(t, proj)
	r.awaitLine(t, recorder.StateRecording)
	r.slave.Close()
	if code := r.ended(); code != exitOK {
		t.Errorf("exit %d, want %d; the journal %q", code, exitOK, r.journal.text(t))
	}
	f, err := os.Open(seg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rd, err := leadrecord.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	h := rd.Header()
	if want := (wire.LaunchID{Epoch: r.base.RoleEpoch, Intent: r.base.LaunchIntent}); h.Launch != want || h.Lead != r.base.Role {
		t.Errorf("the segment's header names %q of %+v, want %q of %+v", h.Lead, h.Launch, r.base.Role, want)
	}
	if fi, err := os.Lstat(seg); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("the segment's mode is %v: %v", fi.Mode(), err)
	}
	out := r.journal.text(t)
	t.Logf("the journal:\n%s", out)
	lines := recordJournal(t, out)
	if got := recordSettled(recordCodes(lines)); len(lines) < 2 || len(got) == 0 || got[0] != recorder.StateRecording {
		t.Fatalf("the journal holds %v, want snapshot-wait or recording first, recording before any other code and a last line", recordCodes(lines))
	}
	if c := lines[0].counts; c["attaches"] != 1 || len(c) != len(recordKeys) {
		t.Errorf("the recording line counts %v", c)
	}
	last := lines[len(lines)-1]
	if last.counts[recordFinal] != 1 || last.counts["segments"] < 1 || last.counts["bytes"] == 0 || last.counts["bytes-per-hour"] == 0 {
		t.Errorf("the last line counts %v, want final, a segment and its bytes", last.counts)
	}
	if r.stderr() != "" {
		t.Errorf("the rig's stderr holds %q", r.stderr())
	}
	if got := recordPartEvents(r.srig); len(got) != 0 {
		t.Errorf("the event log holds the part's lines %v", got)
	}
}

// TestManagedRecordRefusedStart: a refused start, with a real recordings
// folder and root's switch on, makes no file and writes no line of the part:
// the holder's lines are its refusal and the dev build's line of the
// refusing step, as without the part.
func TestManagedRecordRefusedStart(t *testing.T) {
	r := recordRig(t, nil, nil)
	key := r.base.Key.Project
	proj := recordFolders(t, r.root, key, true)
	r.start = nil // the rig's RunHolder refuses gate-silent
	r.serving()
	r.open(serve.ProvenAgreement)
	if code := r.ended(); code != exitRefuse {
		t.Errorf("exit %d, want %d", code, exitRefuse)
	}
	out := r.journal.text(t)
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "ataniq-holder: refused: "+codeStartRefused+": gate-silent: ") ||
		!strings.HasPrefix(lines[1], "ataniq-holder: dev: refused at ") || strings.Contains(out, "part-record") {
		t.Errorf("the holder wrote %q, want its refusal and its dev line only", out)
	}
	if ents, err := os.ReadDir(proj); err != nil || len(ents) != 0 {
		t.Errorf("the project's folder holds %v: %v", ents, err)
	}
}

// earlyServer is a part's server whose Record sends a Welcome, a Notice, a
// State and an Exit, and closes: a session that ends before the hub's first
// snapshot. Its sender first calls wait, when set: the recorder's
// snapshot-wait state and its ended state come microseconds apart, and the part's mailbox
// keeps only the newest, so a test that wants a line of each waits for the
// first before the frames go.
type earlyServer struct {
	t    *testing.T
	wait func()
	sent chan struct{}
	once sync.Once
}

func (s *earlyServer) Record(c net.Conn) error {
	welcome, err1 := wire.EncodeWelcome(wire.Welcome{Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: "demo/lead", Epoch: 3,
		Runtime: "sample", RuntimeVersion: "1", Caps: wire.DefaultCaps()})
	notice, err2 := wire.EncodeNotice(wire.Notice{Reason: wire.ReasonResync, Text: "the snapshot waits"})
	facts := wire.Facts{StreamEnded: wire.FactYes, TUIExited: wire.FactYes, TreeGone: wire.FactYes}
	state, err3 := wire.EncodeState(wire.State{Facts: facts, Idle: "unknown"})
	exit, err4 := wire.EncodeExit(wire.Exit{Facts: facts, LastScreen: "a last screen"})
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		s.t.Error(err)
	}
	go func() {
		if s.wait != nil {
			s.wait()
		}
		w := wire.NewWriter(c, wire.ToClient)
		for _, f := range []struct {
			typ byte
			p   []byte
		}{{wire.TypeWelcome, welcome}, {wire.TypeNotice, notice}, {wire.TypeState, state}, {wire.TypeExit, exit}} {
			if err := w.WriteFrame(f.typ, f.p); err != nil {
				break
			}
		}
		c.Close()
		s.once.Do(func() { close(s.sent) })
	}()
	return nil
}

// recordLaunch is the launch of a test of the part's steps alone, under root;
// its journal lines go to the test's list.
type recordLaunch struct {
	mu    sync.Mutex
	lines []recordLine
	l     partLaunch
}

func newRecordLaunch(root string, journal func(code string, counts map[string]uint64)) *recordLaunch {
	rl := &recordLaunch{}
	if journal == nil {
		journal = func(code string, counts map[string]uint64) {
			rl.mu.Lock()
			rl.lines = append(rl.lines, recordLine{code: code, counts: counts})
			rl.mu.Unlock()
		}
	}
	rl.l = partLaunch{
		Root: root, Layout: hostlayout.Current(),
		Record: launchrec.Verified{Record: launchrec.Record{Key: assignment.Key{Project: "demo"}, Role: "demo/lead",
			RoleEpoch: 3, LaunchIntent: strings.Repeat("0a", 16)}},
		Journal: journal,
	}
	return rl
}

func (rl *recordLaunch) codes() []string {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	return recordCodes(rl.lines)
}

// TestManagedRecordNoSnapshot: a session that ends before the hub's first
// snapshot (a Welcome, a Notice, a State and an Exit) leaves no segment and no
// file in the project's folder, and is no recording failure: the lines are
// snapshot-wait and ended and the last line, which counts the early frames
// and no failure.
func TestManagedRecordNoSnapshot(t *testing.T) {
	root := capRoot(t)
	proj := recordFolders(t, root, "demo", true)
	withRecord(t, recordSettings{rootUID: uint32(os.Geteuid()), endWait: recordWideWait, tweak: func(c *recorder.Config) { c.Disk = &recordDisk{} }})
	rl := newRecordLaunch(root, nil)
	steps, err := prepareRecord(&session.Config{}, rl.l)
	if err != nil || steps.start == nil || steps.end == nil {
		t.Fatalf("prepare: %v", err)
	}
	srv := &earlyServer{t: t, sent: make(chan struct{}), wait: func() {
		for deadline := time.Now().Add(10 * time.Second); !slices.Contains(rl.codes(), recorder.StateSnapshotWait); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Error("no snapshot-wait line came before the frames")
				return
			}
		}
	}}
	if err := steps.start(partStart{Server: srv, Launch: rl.l, Stopped: make(chan struct{})}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-srv.sent:
	case <-time.After(20 * time.Second):
		t.Fatal("the recorder did not attach")
	}
	for deadline := time.Now().Add(10 * time.Second); !slices.Contains(rl.codes(), recorder.StateEnded) && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	steps.end(time.Now().Add(recordWideWait))
	if got, want := rl.codes(), []string{recorder.StateSnapshotWait, recorder.StateEnded, recorder.StateEnded + "+final"}; !slices.Equal(got, want) {
		t.Fatalf("the lines are %v, want %v", got, want)
	}
	rl.mu.Lock()
	last := rl.lines[len(rl.lines)-1].counts
	rl.mu.Unlock()
	if last["early"] != 4 || last["segments"] != 0 || last["records"] != 0 || last["failures"] != 0 || last["attaches"] != 1 {
		t.Errorf("the last line counts %v", last)
	}
	if ents, err := os.ReadDir(proj); err != nil || len(ents) != 0 {
		t.Errorf("the project's folder holds %v: %v", ents, err)
	}
}

// TestManagedRecordNotRecorded: no switch, a wrong or missing folder, a desk
// group that cannot be looked up and a configuration the recorder refuses
// each give one line with its code (and, where a recorder ran, the last line
// with the same code); the start is not refused, the seam notes nothing of the
// part, the holder's exit status is 0 as without the part, and nothing is
// made in the recordings folder. That the start returns at once is
// TestManagedRecordStartReturns.
func TestManagedRecordNotRecorded(t *testing.T) {
	for _, c := range []struct {
		name  string
		set   func(t *testing.T, root, key string)
		tweak func(*recorder.Config)
		want  []string
	}{
		{name: "no switch", set: func(t *testing.T, root, key string) { recordFolders(t, root, key, false) },
			want: []string{recorder.StateSwitchOff, recorder.StateSwitchOff + "+final"}},
		{name: "a wrong folder", set: func(t *testing.T, root, key string) {
			proj := recordFolders(t, root, key, true)
			if err := os.Chmod(proj, 0o770); err != nil {
				t.Fatal(err)
			}
		}, want: []string{recorder.StateFolder, recorder.StateFolder + "+final"}},
		{name: "a missing folder", set: func(t *testing.T, root, key string) {
			proj := recordFolders(t, root, key, true)
			if err := os.Remove(proj); err != nil {
				t.Fatal(err)
			}
		}, want: []string{recorder.StateFolder, recorder.StateFolder + "+final"}},
		{name: "no desk group", set: func(t *testing.T, root, key string) {
			recordFolders(t, root, key, true)
			withDeskGroup(t, 0, errors.New("no such group"))
		}, want: []string{recordDeskGroup}},
		{name: "a refused configuration", set: func(t *testing.T, root, key string) { recordFolders(t, root, key, true) },
			tweak: func(c *recorder.Config) { c.Folder = "relative" }, want: []string{recordConfigWord}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := recordRig(t, c.tweak, nil)
			key := r.base.Key.Project
			c.set(t, r.root, key)
			recs := hostJoin(r.root, hostlayout.Current().RecordingsDir)
			before, _ := os.ReadDir(recs)
			r.released(t)
			r.awaitLine(t, c.want[0])
			r.slave.Close()
			if code := r.ended(); code != exitOK {
				t.Errorf("exit %d, want %d; the journal %q", code, exitOK, r.journal.text(t))
			}
			if got := recordCodes(recordJournal(t, r.journal.text(t))); !slices.Equal(got, c.want) {
				t.Errorf("the lines are %v, want %v", got, c.want)
			}
			if got := recordPartEvents(r.srig); len(got) != 0 {
				t.Errorf("the seam noted the part: %v", got)
			}
			after, _ := os.ReadDir(recs)
			if len(after) != len(before) {
				t.Errorf("the recordings folder held %v and holds %v", before, after)
			}
			if ents, err := os.ReadDir(filepath.Join(recs, key)); err == nil && len(ents) != 0 {
				t.Errorf("the project's folder holds %v", ents)
			}
		})
	}
}

// hungServer is a part's server whose Record does not return until the test
// ends.
type hungServer struct {
	attached chan struct{}
	release  chan struct{}
	once     sync.Once
}

func (s *hungServer) Record(c net.Conn) error {
	s.once.Do(func() { close(s.attached) })
	<-s.release
	c.Close()
	return serve.ErrRecordClosed
}

// TestManagedRecordStartReturns: the part's start only starts the recorder,
// so it returns at once (here within 2 s), also when the recorder's attach
// never returns. The end then cannot stop the recorder in its wait: the one
// line is the last, with no state and stop-late=1.
func TestManagedRecordStartReturns(t *testing.T) {
	root := capRoot(t)
	recordFolders(t, root, "demo", true)
	withRecord(t, recordSettings{rootUID: uint32(os.Geteuid()), tweak: func(c *recorder.Config) { c.Disk = &recordDisk{} }})
	rl := newRecordLaunch(root, nil)
	steps, err := prepareRecord(&session.Config{}, rl.l)
	if err != nil || steps.start == nil || steps.end == nil {
		t.Fatalf("prepare: %v", err)
	}
	srv := &hungServer{attached: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(srv.release) })
	started := make(chan error, 1)
	go func() { started <- steps.start(partStart{Server: srv, Launch: rl.l, Stopped: make(chan struct{})}) }()
	select {
	case err := <-started:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the start did not return within 2 s")
	}
	select {
	case <-srv.attached:
	case <-time.After(10 * time.Second):
		t.Fatal("the recorder did not attach")
	}
	// A far deadline: only the recorder's own wait, recordEndWait, runs out.
	steps.end(time.Now().Add(10 * time.Second))
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if len(rl.lines) != 1 || rl.lines[0].code != recordNoState || rl.lines[0].counts[recordFinal] != 1 || rl.lines[0].counts[recordStopLate] != 1 {
		t.Errorf("the lines are %v, want one last %s line with %s=1", rl.lines, recordNoState, recordStopLate)
	}
}

// TestManagedRecordStateLines: the part writes a line for each new state code
// of the recorder and one last line: here snapshot-wait (which the part's
// mailbox may replace, recordSettled) and recording, then switch-off once
// root removed the switch (the test waits for each), then the last line. Each line is the part's
// name, a code word and the counts of the state line only (the last line
// final besides), and no line holds the folder's path, the project's folder
// or a byte of the screen.
func TestManagedRecordStateLines(t *testing.T) {
	r := recordRig(t, func(c *recorder.Config) { c.Limits.Retry = 50 * time.Millisecond }, nil)
	key := r.base.Key.Project
	proj := recordFolders(t, r.root, key, true)
	r.released(t)
	if _, err := r.slave.Write([]byte("a secret on the screen\r\n")); err != nil {
		t.Fatal(err)
	}
	awaitSegment(t, proj)
	r.awaitLine(t, recorder.StateRecording)
	if err := os.Remove(filepath.Join(hostJoin(r.root, hostlayout.Current().RecordingSwitchDir), key)); err != nil {
		t.Fatal(err)
	}
	r.awaitLine(t, recorder.StateSwitchOff)
	r.slave.Close()
	if code := r.ended(); code != exitOK {
		t.Errorf("exit %d, want %d", code, exitOK)
	}
	out := r.journal.text(t)
	lines := recordJournal(t, out)
	want := []string{recorder.StateSnapshotWait, recorder.StateRecording, recorder.StateSwitchOff, recorder.StateSwitchOff + "+final"}
	if got := recordCodes(lines); !slices.Equal(recordSettled(got), want[1:]) {
		t.Errorf("the lines are %v, want %v (the first may be replaced)", got, want)
	}
	for i, l := range lines {
		want := recordKeys
		if i == len(lines)-1 {
			want = slices.Sorted(slices.Values(append(slices.Clone(recordKeys), recordFinal)))
		}
		var keys []string
		for k := range l.counts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, want) {
			t.Errorf("the line %q counts %v, want exactly %v", l.code, keys, want)
		}
	}
	for _, s := range []string{r.root, proj, key + "/", "secret", "screen"} {
		if strings.Contains(out, s) {
			t.Errorf("the journal holds %q: %q", s, out)
		}
	}
}

// TestManagedRecordHungDisk: a recorder whose disk hangs in a segment's write,
// or whose attach never returns, keeps neither the holder past its stop time
// nor changes its exit status: the terminal's end and a stop signal each end
// the holder with 0 and the part's lines only, within the stop time; the
// recorder that could not stop in time says stop-late=1 in its last line. A
// hung disk never makes the stop late: with the rig's wide end waits, a stop
// that waited on the disk would run them out and say stop-late=1.
func TestManagedRecordHungDisk(t *testing.T) {
	limit := recordStopTime(t)
	for _, c := range []struct {
		name   string
		attach bool // the attach hangs, not the disk
		signal bool // a stop signal ends the holder, not the terminal
	}{
		{name: "the terminal ends"},
		{name: "a stop signal", signal: true},
		{name: "a hung attach", attach: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			var hang func(net.Conn) error
			attached := make(chan struct{})
			if c.attach {
				release := make(chan struct{})
				t.Cleanup(func() { close(release) })
				var once sync.Once
				hang = func(conn net.Conn) error {
					once.Do(func() { close(attached) })
					<-release
					conn.Close()
					return serve.ErrRecordClosed
				}
			}
			r := recordRig(t, nil, hang)
			if c.attach {
				// The attach never returns, so the end runs out
				// recordEndWait, under the seam's wide deadline.
				recordConfig.endWait = 0
			}
			key := r.base.Key.Project
			proj := recordFolders(t, r.root, key, true)
			if !c.attach {
				r.disk.hangWrites(t)
			}
			r.released(t)
			if c.attach {
				select {
				case <-attached:
				case <-time.After(10 * time.Second):
					t.Fatal("the recorder did not attach")
				}
			} else {
				// The snapshot record is never written, so the recorder
				// stays snapshot-wait.
				r.awaitLine(t, recorder.StateSnapshotWait)
				// The segment is made and its first write hangs.
				deadline := time.Now().Add(10 * time.Second)
				for len(segmentsOf(t, proj)) == 0 && time.Now().Before(deadline) {
					time.Sleep(5 * time.Millisecond)
				}
				if len(segmentsOf(t, proj)) == 0 {
					t.Fatal("the recorder made no segment")
				}
				if _, err := r.slave.Write([]byte("more output\r\n")); err != nil {
					t.Fatal(err)
				}
			}
			begun := time.Now()
			if c.signal {
				r.signal(syscall.SIGTERM)
			} else {
				r.slave.Close()
			}
			code := r.ended()
			took := time.Since(begun)
			out := r.journal.text(t)
			if code != exitOK {
				t.Errorf("exit %d, want %d; the journal %q", code, exitOK, out)
			}
			if took > limit {
				t.Errorf("the holder took %v to end, over the stop time %v", took, limit)
			}
			lines := recordJournal(t, out)
			if c.attach {
				// The recorder is caught in its first attach, before its
				// first state: its one line is the last, which says so.
				if len(lines) != 1 || lines[0].code != recordNoState || lines[0].counts[recordFinal] != 1 || lines[0].counts[recordStopLate] != 1 {
					t.Errorf("the lines are %v, want one last %s line with %s=1", lines, recordNoState, recordStopLate)
				}
			} else if len(lines) < 2 || lines[0].code != recorder.StateSnapshotWait || lines[len(lines)-1].counts[recordFinal] != 1 ||
				lines[len(lines)-1].counts[recordStopLate] != 0 {
				t.Errorf("the lines are %v, want snapshot-wait first and a last line of a recorder that stopped", lines)
			}
			if got := recordPartEvents(r.srig); len(got) != 0 {
				t.Errorf("the seam noted the part: %v", got)
			}
		})
	}
}

// TestManagedRecordStopBudget: the part bounds the recorder's stop by
// recordEndWait, which leaves room in the seam's partEndWait for the last
// line, so a part that keeps its bound is never noted end-late. The seam's
// own test holds partEndWait in the stop time (TestManagedSeamStopBudget).
func TestManagedRecordStopBudget(t *testing.T) {
	if !(recordEndWait < partEndWait) {
		t.Errorf("the recorder's end bound %v is not below the parts' end wait %v", recordEndWait, partEndWait)
	}
}

// TestManagedRecordJournalPanics: a journal that panics at every line stops
// the part's lines and nothing else: the start and the end return, the end
// within its deadline, and no panic leaves the part. The frames go only once
// the writer took its first line, as in TestManagedRecordNoSnapshot, so the
// writer panics at the snapshot-wait line.
func TestManagedRecordJournalPanics(t *testing.T) {
	root := capRoot(t)
	recordFolders(t, root, "demo", true)
	withRecord(t, recordSettings{rootUID: uint32(os.Geteuid()), tweak: func(c *recorder.Config) { c.Disk = &recordDisk{} }})
	first := make(chan string, 1)
	rl := newRecordLaunch(root, func(code string, _ map[string]uint64) {
		select {
		case first <- code:
		default:
		}
		panic("the journal panics")
	})
	steps, err := prepareRecord(&session.Config{}, rl.l)
	if err != nil {
		t.Fatal(err)
	}
	var code string
	took := make(chan struct{})
	srv := &earlyServer{t: t, sent: make(chan struct{}), wait: func() {
		select {
		case code = <-first:
		case <-time.After(10 * time.Second):
			t.Error("the writer took no line")
		}
		close(took)
	}}
	if err := steps.start(partStart{Server: srv, Launch: rl.l, Stopped: make(chan struct{})}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-took:
	case <-time.After(20 * time.Second):
		t.Fatal("the recorder did not attach")
	}
	if code != recorder.StateSnapshotWait {
		t.Errorf("the writer's first line is %q, want %q", code, recorder.StateSnapshotWait)
	}
	deadline := time.Now().Add(partEndWait)
	steps.end(deadline)
	if late := time.Since(deadline); late > 500*time.Millisecond {
		t.Errorf("the end returned %v after its deadline", late)
	}
	select {
	case <-srv.sent:
	case <-time.After(10 * time.Second):
		t.Error("the early server's sender did not end")
	}
}

// TestManagedRecordLastLine: the last line comes after a writer that panicked,
// attempted once under its own recover, and it comes whenever the writer has
// returned, also when the end's deadline has passed too, so that select could
// pick either.
func TestManagedRecordLastLine(t *testing.T) {
	newLines := func(journal func(string, map[string]uint64)) *recordLines {
		return &recordLines{journal: journal, wake: make(chan struct{}, 1), quit: make(chan struct{}), done: make(chan struct{})}
	}
	t.Run("after a panic", func(t *testing.T) {
		var got []string
		w := newLines(func(code string, counts map[string]uint64) {
			if counts[recordFinal] == 1 {
				code += "+final"
			}
			got = append(got, code)
			panic("the journal panics")
		})
		go w.run()
		w.put(recorder.Status{State: recorder.StateRecording})
		<-w.done // the writer took the line and panicked
		w.put(recorder.Status{State: recorder.StateEnded})
		w.finish(recorder.Status{State: recorder.StateEnded}, false, time.Now().Add(time.Hour))
		if want := []string{recorder.StateRecording, recorder.StateEnded + "+final"}; !slices.Equal(got, want) {
			t.Errorf("the journal got %v, want %v", got, want)
		}
	})
	t.Run("at the deadline", func(t *testing.T) {
		for i := range 200 {
			n := 0
			w := newLines(func(string, map[string]uint64) { n++ })
			close(w.done) // the writer has returned
			w.finish(recorder.Status{State: recorder.StateEnded}, false, time.Now().Add(-time.Second))
			if n != 1 {
				t.Fatalf("run %d: %d last lines, want 1", i, n)
			}
		}
	})
}

// TestManagedRecordPart: the dev launch build's parts end with the record part.
func TestManagedRecordPart(t *testing.T) {
	if n := len(managedParts); n == 0 || managedParts[n-1].name != "record" {
		t.Errorf("the last part is not the record part: %d parts", n)
	}
}
