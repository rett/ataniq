package recorder

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
)

var size100x30 = wire.Size{Columns: 100, Rows: 30}

// A segment starts at the first snapshot of its connection: the Welcome is
// not in it, its header has the lead, the launch, the snapshot's time and the
// size of the Size frame that follows the snapshot, and each record has its
// time since the start.
func TestSegmentStartsAtTheSnapshot(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	r.clk.advance(1500 * time.Millisecond)
	start := r.clk.Now()
	c.snapshot(10, size100x30)
	r.eventually("the snapshot's records", func() bool { return r.rec.Status().Records == 3 })
	r.clk.advance(2 * time.Second)
	c.output(10, []byte("hello"))
	r.eventually("the output", func() bool { return r.rec.Status().Records == 4 })
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q", got)
	}

	segs := r.segments()
	if len(segs) != 1 || segs[0] != SegmentName(start) {
		t.Fatalf("segments %v, want [%s]", segs, SegmentName(start))
	}
	h, recs := r.readSegment(segs[0])
	want := leadrecord.Header{Lead: "demo/lead", Launch: r.cfg.Launch, Start: start, Size: size100x30}
	if h != want {
		t.Fatalf("header %+v, want %+v", h, want)
	}
	var types []byte
	for _, rec := range recs {
		types = append(types, rec.Frame.Type)
	}
	if !bytes.Equal(types, []byte{wire.TypeSnapshot, wire.TypeModes, wire.TypeSize, wire.TypeOutput}) {
		t.Fatalf("record types %q", types)
	}
	if recs[0].At != 0 || recs[3].At != 2*time.Second {
		t.Fatalf("record times %v and %v", recs[0].At, recs[3].At)
	}
	if _, data, err := wire.DecodeOutput(recs[3].Frame.Payload); err != nil || string(data) != "hello" {
		t.Fatalf("output %q, %v", data, err)
	}
	for _, name := range []string{segs[0], StartFileName} {
		fi, err := os.Lstat(filepath.Join(r.project, name))
		must(t, err)
		if fi.Mode() != 0o640 {
			t.Fatalf("%s has mode %v", name, fi.Mode())
		}
	}
	st := r.rec.Status()
	if st.Early != 1 || st.Refused != 0 || st.Failures != 0 || st.Segments != 1 || st.Attaches != 1 {
		t.Fatalf("status %+v", st)
	}
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
}

// earlyFrame checks that the frames before a connection's first snapshot are
// dropped: no failure, no refused record, no state line beyond snapshot-wait,
// and no segment file when the connection then ends.
func earlyFrame(t *testing.T, frames []wire.Frame, after string) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	for _, f := range frames {
		c.must(f.Type, f.Payload)
	}
	r.eventually("the early frames", func() bool { return r.rec.Status().Early == uint64(1+len(frames)) })
	_ = c.c.Close()
	// Wait for what only the connection's end causes: the Exit ends the
	// recorder; otherwise it attaches again after its minute's wait.
	if after == StateEnded {
		select {
		case <-r.rec.done:
		case <-time.After(10 * time.Second):
			t.Fatal("the recorder did not end")
		}
	} else {
		r.nextConn()
		if n := r.hub.attempts(); n != 2 {
			t.Fatalf("%d attach calls", n)
		}
	}
	if got := r.state(); got != after {
		t.Fatalf("state %q, want %q", got, after)
	}
	st := r.rec.Status()
	if st.Failures != 0 || st.Refused != 0 || st.Records != 0 || st.Segments != 0 || st.Bytes != 0 {
		t.Fatalf("status %+v", st)
	}
	if files := r.files(); len(files) != 0 {
		t.Fatalf("files in the project's folder: %v", files)
	}
	want := []string{StateSnapshotWait}
	if after != StateSnapshotWait {
		want = append(want, after)
	}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("state lines %v, want %v", got, want)
	}
}

func TestEarlySnapshotWaitingNoticeIsDropped(t *testing.T) {
	n := pay(wire.EncodeNotice(wire.Notice{Reason: wire.ReasonSnapshotWaiting, Text: "waiting for a quiet point"}))
	earlyFrame(t, []wire.Frame{{Type: wire.TypeNotice, Payload: n}}, StateSnapshotWait)
}

func TestEarlyStateIsDropped(t *testing.T) {
	earlyFrame(t, []wire.Frame{{Type: wire.TypeState, Payload: []byte(`{}`)}}, StateSnapshotWait)
}

// The session ends before the snapshot: a State and an Exit. The Exit ends
// the recorder, which is no failure.
func TestEarlyExitIsDropped(t *testing.T) {
	earlyFrame(t, []wire.Frame{
		{Type: wire.TypeState, Payload: []byte(`{}`)},
		{Type: wire.TypeExit, Payload: []byte(`{}`)},
	}, StateEnded)
}

// An Exit after the snapshot is recorded, and the recorder then ends by itself.
func TestExitEndsTheRecorder(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.must(wire.TypeState, []byte(`{}`))
	c.must(wire.TypeExit, []byte(`{}`))
	r.eventually("the records", func() bool { return r.rec.Status().Records == 5 })
	_ = c.c.Close()
	r.waitState(StateEnded)
	select {
	case <-r.rec.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the recorder did not end")
	}
	_, recs := r.readSegment(r.segments()[0])
	if last := recs[len(recs)-1].Frame.Type; last != wire.TypeExit {
		t.Fatalf("last record %q", last)
	}
}

// An Exit never ends its segment for size or age: the session is over, so the
// recorder waits for the connection's end and then ends, with one attach.
func TestNoRotationAfterExit(t *testing.T) {
	cases := map[string]struct {
		lim  Limits
		exit func(r *rig, c *hubConn)
	}{
		"crosses-the-size": {Limits{SegmentBytes: 300}, func(r *rig, c *hubConn) {
			c.must(wire.TypeExit, []byte(`{"pad":"`+strings.Repeat("x", 400)+`"}`))
		}},
		// The minute check comes only every hour, so no tick comes before
		// the Exit.
		"after-the-age": {Limits{SegmentAge: 10 * time.Minute, Retry: time.Hour}, func(r *rig, c *hubConn) {
			r.clk.advance(11 * time.Minute)
			c.must(wire.TypeExit, []byte(`{}`))
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, tc.lim)
			r.start()
			c := r.conn()
			c.welcome()
			c.snapshot(0, size100x30)
			r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
			tc.exit(r, c)
			r.eventually("the Exit", func() bool { return r.rec.Status().Records == 4 })
			_ = c.c.Close()
			r.waitState(StateEnded)
			select {
			case <-r.rec.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the recorder did not end")
			}
			if n := r.hub.attempts(); n != 1 {
				t.Fatalf("%d attach calls", n)
			}
			if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording, StateEnded}) {
				t.Fatalf("state lines %v", got)
			}
		})
	}
}

// A frame that the format refuses after the snapshot is counted and skipped;
// the recording goes on.
func TestRefusedRecord(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.welcome()
	c.output(0, []byte("x"))
	r.eventually("the output", func() bool { return r.rec.Status().Records == 4 })
	if st := r.rec.Status(); st.Refused != 1 || st.Failures != 0 || st.State != StateRecording {
		t.Fatalf("status %+v", st)
	}
}

// When another frame than Modes comes before the Size, the header has the
// size a managed terminal starts with, and the held frames are written.
func TestHeaderSizeFallback(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.must(wire.TypeSnapshot, pay(wire.EncodeSnapshot(0, []byte("s"))))
	c.output(0, []byte("a"))
	r.eventually("the records", func() bool { return r.rec.Status().Records == 2 })
	h, recs := r.readSegment(r.segments()[0])
	if h.Size != fallbackSize || len(recs) != 2 {
		t.Fatalf("header size %+v, %d records", h.Size, len(recs))
	}
}

// A segment ends at its byte limit: the connection is closed, the recorder
// attaches again at once, and the next segment starts at the new
// connection's snapshot.
func TestRotationBySize(t *testing.T) {
	r := newRig(t, Limits{SegmentBytes: 4096})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.output(0, make([]byte, 5000))
	c2 := r.conn()
	r.eventually("the old connection closed", c.closed)
	r.clk.advance(time.Second)
	c2.welcome()
	c2.output(0, []byte("lost: before the snapshot"))
	c2.snapshot(5000, size100x30)
	r.eventually("the second segment's snapshot", func() bool { return r.rec.Status().Records == 7 })
	segs := r.segments()
	if len(segs) != 2 {
		t.Fatalf("segments %v", segs)
	}
	_, recs := r.readSegment(segs[1])
	if recs[0].Frame.Type != wire.TypeSnapshot {
		t.Fatalf("second segment starts with %q", recs[0].Frame.Type)
	}
	if st := r.rec.Status(); st.Attaches != 2 || st.Early != 3 || st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
}

// A segment ends after an hour, also when the lead is quiet.
func TestRotationByAge(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.idle()
	r.clk.advance(59 * time.Minute)
	r.idle()
	r.noConn()
	r.clk.advance(time.Minute)
	c2 := r.conn()
	r.eventually("the old connection closed", c.closed)
	c2.welcome()
	c2.snapshot(0, size100x30)
	r.eventually("the second segment", func() bool { return r.rec.Status().Segments == 2 })
	if n := len(r.segments()); n != 2 {
		t.Fatalf("%d segments", n)
	}
}

// fill records one segment of about n bytes and waits until the recorder is
// on its next connection.
func (r *rig) fill(c *hubConn, n int) *hubConn {
	r.t.Helper()
	c.welcome()
	c.snapshot(0, size100x30)
	c.output(0, make([]byte, n))
	next := r.conn()
	r.eventually("the old connection closed", c.closed)
	return next
}

// The cap removes the oldest segments first and never the period-start file,
// so the end of the period stays where the first segment put it.
func TestCapKeepsThePeriod(t *testing.T) {
	r := newRig(t, Limits{SegmentBytes: 4096, CapBytes: 3 * 4096})
	r.writeSwitch("2h")
	r.start()
	c := r.conn()
	first := r.clk.Now()
	c = r.fill(c, 4500)
	firstSeg := r.segments()[0]
	startLine, err := os.ReadFile(filepath.Join(r.project, StartFileName))
	must(t, err)
	if string(startLine) != formatStart(first) {
		t.Fatalf("period-start %q", startLine)
	}
	for range 4 {
		// Less than the snapshot bound: the connection waits for its
		// snapshot, which fill sends next.
		r.clk.advance(time.Second)
		c = r.fill(c, 4500)
	}
	segs := r.segments()
	if slices.Contains(segs, firstSeg) {
		t.Fatalf("the first segment is still there: %v", segs)
	}
	if st := r.rec.Status(); st.Removed == 0 || st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
	var total int64
	for _, s := range segs {
		fi, err := os.Stat(filepath.Join(r.project, s))
		must(t, err)
		total += fi.Size()
	}
	if total > 3*4096 {
		t.Fatalf("%d bytes of segments over the cap", total)
	}
	again, err := os.ReadFile(filepath.Join(r.project, StartFileName))
	must(t, err)
	if !bytes.Equal(again, startLine) {
		t.Fatalf("period-start changed to %q", again)
	}

	// The period ends two hours after the first segment's start.
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the segment", func() bool { return r.rec.Status().Segments == 6 })
	r.idle()
	r.clk.advance(first.Add(2*time.Hour - time.Minute).Sub(r.clk.Now()))
	// The segment is over an hour old by now: it ends, and the recorder
	// attaches again. The new connection's snapshot is written before the
	// clock moves on, so only the minute check, not the snapshot bound,
	// can end it.
	c = r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the segment", func() bool { return r.rec.Status().Segments == 7 })
	r.idle()
	if got := r.state(); got != StateRecording {
		t.Fatalf("one minute before the end: state %q", got)
	}
	r.clk.advance(time.Minute)
	r.waitState(StatePeriodOver)
}

// A missing, malformed, wrongly owned or linked switch file means nothing is
// recorded: the recorder does not attach and writes nothing, and looks again
// a minute later.
func TestSwitchOff(t *testing.T) {
	cases := []struct {
		name string
		set  func(r *rig)
	}{
		{"missing", func(r *rig) { must(r.t, os.Remove(r.switchF)) }},
		{"until-date", func(r *rig) { r.writeSwitch("until 2026-03-11T05:06:07Z\n") }},
		{"no-unit", func(r *rig) { r.writeSwitch("7\n") }},
		{"zero", func(r *rig) { r.writeSwitch("0d\n") }},
		{"words", func(r *rig) { r.writeSwitch("7 days\n") }},
		{"two-lines", func(r *rig) { r.writeSwitch("7d\n7d\n") }},
		{"too-long", func(r *rig) { r.writeSwitch("367d\n") }},
		{"empty", func(r *rig) { r.writeSwitch("") }},
		{"wrong-owner", func(r *rig) { r.disk.uid[r.switchF] = r.cfg.RootUID + 1 }},
		{"group-writable", func(r *rig) { must(r.t, os.Chmod(r.switchF, 0o664)) }},
		{"link", func(r *rig) {
			other := filepath.Join(r.root, "other")
			must(r.t, os.WriteFile(other, []byte("7d\n"), 0o644))
			must(r.t, os.Remove(r.switchF))
			must(r.t, os.Symlink(other, r.switchF))
		}},
		{"folder-not-root", func(r *rig) { r.disk.uid[r.cfg.SwitchDir] = r.cfg.RootUID + 1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			tc.set(r)
			r.start()
			r.waitState(StateSwitchOff)
			r.idle()
			r.clk.advance(time.Minute)
			r.idle()
			if n := r.hub.attempts(); n != 0 {
				t.Fatalf("%d attach calls", n)
			}
			if files := r.files(); len(files) != 0 {
				t.Fatalf("files %v", files)
			}
			if st := r.rec.Status(); st.Failures != 0 {
				t.Fatalf("status %+v", st)
			}
			if got := r.lines(); !slices.Equal(got, []string{StateSwitchOff}) {
				t.Fatalf("state lines %v", got)
			}
			// Root switches it on: the next minute records.
			r.disk.set(func(d *fakeDisk) { clear(d.uid) })
			r.writeSwitch("7d\n")
			r.clk.advance(time.Minute)
			c := r.conn()
			c.welcome()
			c.snapshot(0, size100x30)
			r.waitState(StateRecording)
		})
	}
}

func TestParseLength(t *testing.T) {
	good := map[string]time.Duration{
		"1h": time.Hour, "7d": 7 * 24 * time.Hour, "7d\n": 7 * 24 * time.Hour, "168h\n": 168 * time.Hour,
		"366d": MaxLength, "8784h": MaxLength,
	}
	for in, want := range good {
		if got, ok := ParseLength([]byte(in)); !ok || got != want {
			t.Errorf("%q: %v, %v", in, got, ok)
		}
	}
	for _, in := range []string{"", "d", "0h", "07d", "-1d", "+1d", "1m", "1D", "1d\n\n", " 1d", "1d ", "8785h", "99999h", "1.5d", "1w"} {
		if _, ok := ParseLength([]byte(in)); ok {
			t.Errorf("%q was accepted", in)
		}
	}
}

// The length used up: the recording stops by itself, and a new start of the
// lead does not start a new period.
func TestLengthUsedUp(t *testing.T) {
	r := newRig(t, Limits{})
	r.writeSwitch("1h\n")
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.idle()
	r.clk.advance(time.Hour)
	r.waitState(StatePeriodOver)
	r.eventually("the connection closed", c.closed)
	if st := r.rec.Status(); st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
	if !r.rec.Stop(time.Second) {
		t.Fatal("Stop")
	}

	// The lead starts again: the period is the project's and is over.
	r.mu.Lock()
	r.states = nil
	r.mu.Unlock()
	r.start()
	r.waitState(StatePeriodOver)
	r.idle()
	if n := r.hub.attempts(); n != 1 {
		t.Fatalf("%d attach calls", n)
	}
	// A longer length goes on with the same period.
	r.writeSwitch("2h\n")
	r.clk.advance(time.Minute)
	c = r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.waitState(StateRecording)
}

// Deleting the switch stops a recording within a minute.
func TestSwitchRemovedWhileRecording(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.idle()
	must(t, os.Remove(r.switchF))
	r.clk.advance(time.Minute)
	r.waitState(StateSwitchOff)
	r.eventually("the connection closed", c.closed)
}

// A wrong folder means nothing is recorded, never an error of New or Start.
func TestWrongFolder(t *testing.T) {
	cases := []struct {
		name string
		set  func(r *rig)
	}{
		{"missing", func(r *rig) { must(r.t, os.Remove(r.project)) }},
		{"no-setgid", func(r *rig) { must(r.t, os.Chmod(r.project, 0o750)) }},
		{"open-mode", func(r *rig) { must(r.t, os.Chmod(r.project, 0o755|os.ModeSetgid)) }},
		{"wrong-owner", func(r *rig) { r.disk.uid[r.project] = r.cfg.HolderUID + 1 }},
		{"wrong-group", func(r *rig) { r.disk.gid[r.project] = r.cfg.DeskGID + 1 }},
		{"link", func(r *rig) {
			real := filepath.Join(r.root, "real")
			must(r.t, os.Mkdir(real, 0o700))
			must(r.t, os.Chmod(real, 0o750|os.ModeSetgid))
			must(r.t, os.Remove(r.project))
			must(r.t, os.Symlink(real, r.project))
		}},
		{"recordings-not-root", func(r *rig) { r.disk.uid[r.folder] = r.cfg.RootUID + 1 }},
		{"recordings-writable", func(r *rig) { must(r.t, os.Chmod(r.folder, 0o777)) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, Limits{})
			tc.set(r)
			r.start()
			r.waitState(StateFolder)
			r.idle()
			if n := r.hub.attempts(); n != 0 {
				t.Fatalf("%d attach calls", n)
			}
			if fi, err := os.Lstat(r.project); err == nil && fi.IsDir() {
				if files := r.files(); len(files) != 0 {
					t.Fatalf("files %v", files)
				}
			}
		})
	}
}

// A period-start file that is wrong stops the recording; it is never
// rewritten.
func TestWrongStartFile(t *testing.T) {
	cases := map[string]func(r *rig, path string){
		"malformed": func(r *rig, path string) { must(r.t, os.WriteFile(path, []byte("yesterday\n"), 0o640)) },
		"wrong-owner": func(r *rig, path string) {
			must(r.t, os.WriteFile(path, []byte(formatStart(r.clk.Now())), 0o640))
			r.disk.uid[path] = r.cfg.HolderUID + 1
		},
		"link": func(r *rig, path string) {
			other := filepath.Join(r.root, "start")
			must(r.t, os.WriteFile(other, []byte(formatStart(r.clk.Now())), 0o640))
			must(r.t, os.Symlink(other, path))
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			path := filepath.Join(r.project, StartFileName)
			set(r, path)
			r.start()
			r.waitState(StateStartFile)
			r.idle()
			if n := r.hub.attempts(); n != 0 {
				t.Fatalf("%d attach calls", n)
			}
		})
	}
}

// Low free space: nothing is recorded until there is room again, looked at
// once a minute.
func TestLowSpace(t *testing.T) {
	r := newRig(t, Limits{})
	r.disk.set(func(d *fakeDisk) { d.free, d.total = 4<<30, 10<<30 }) // under 5 GiB
	r.start()
	r.waitState(StateLowSpace)
	r.idle()
	r.disk.set(func(d *fakeDisk) { d.free, d.total = 6<<30, 100<<30 }) // under 10 percent
	r.clk.advance(time.Minute)
	r.idle()
	if r.hub.attempts() != 0 {
		t.Fatal("attached on low space")
	}
	if st := r.rec.Status(); st.Failures != 2 {
		t.Fatalf("status %+v", st)
	}
	r.disk.set(func(d *fakeDisk) { d.free, d.total = 11<<30, 100<<30 })
	r.clk.advance(time.Minute)
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.waitState(StateRecording)
	if got := r.lines(); !slices.Equal(got, []string{StateLowSpace, StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
}

// Free space that falls while recording ends the segment at the next minute.
func TestLowSpaceWhileRecording(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.idle()
	r.disk.set(func(d *fakeDisk) { d.free = 1 << 30 })
	r.clk.advance(time.Minute)
	r.waitState(StateLowSpace)
	r.eventually("the connection closed", c.closed)
}

// A full disk (ENOSPC) ends the segment and the connection with one state
// line, and the recorder tries again a minute later.
func TestDiskFull(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.disk.set(func(d *fakeDisk) { d.writeErr = syscall.ENOSPC })
	c.output(0, []byte("x"))
	r.waitState(StateDiskFull)
	r.eventually("the connection closed", c.closed)
	r.idle()
	r.clk.advance(30 * time.Second)
	r.noConn()
	if st := r.rec.Status(); st.Failures != 1 {
		t.Fatalf("status %+v", st)
	}
	r.disk.set(func(d *fakeDisk) { d.writeErr = nil })
	r.clk.advance(30 * time.Second)
	c2 := r.conn()
	c2.welcome()
	c2.snapshot(0, size100x30)
	r.eventually("the second segment's snapshot", func() bool { return r.rec.Status().Records == 6 })
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording, StateDiskFull, StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
}

// A segment file whose header or snapshot record could not be written is
// removed: no segment without a snapshot stays behind, and the next try
// records.
func TestNoSegmentWithoutSnapshot(t *testing.T) {
	for name, at := range map[string]int{"header": 1, "snapshot": 2} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			r.disk.set(func(d *fakeDisk) { d.segFailAt, d.segErr = at, syscall.ENOSPC })
			r.start()
			c := r.conn()
			c.welcome()
			c.snapshot(0, size100x30)
			r.waitState(StateDiskFull)
			r.eventually("the file removed", func() bool { return len(r.segments()) == 0 })
			r.idle()
			r.disk.set(func(d *fakeDisk) { d.segFailAt = 0 })
			r.clk.advance(time.Minute)
			c2 := r.conn()
			c2.welcome()
			c2.snapshot(0, size100x30)
			r.eventually("the snapshot", func() bool { return r.rec.Status().Records >= 3 })
			segs := r.segments()
			if len(segs) != 1 {
				t.Fatalf("segments %v", segs)
			}
			if _, recs := r.readSegment(segs[0]); len(recs) == 0 || recs[0].Frame.Type != wire.TypeSnapshot {
				t.Fatalf("segment without its snapshot: %d records", len(recs))
			}
		})
	}
}

// Another write error turns the recording off as disk-failed.
func TestWriteFailed(t *testing.T) {
	r := newRig(t, Limits{})
	r.disk.set(func(d *fakeDisk) { d.writeErr = syscall.EIO })
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.waitState(StateDiskFailed)
	r.eventually("the connection closed", c.closed)
}

// A hung write is given up after the operation time: the segment and the
// connection end, no other operation starts while it hangs, and the recorder
// records again once it returned.
func TestHungWrite(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	hang := r.hang()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	r.disk.set(func(d *fakeDisk) { d.hang = hang.c })
	c.output(0, []byte("x"))
	r.eventually("the write's timer", func() bool { return r.clk.pending(r.rec.lim.OpTimeout) == 1 })
	r.clk.advance(r.rec.lim.OpTimeout)
	r.waitState(StateDiskHung)
	r.eventually("the connection closed", c.closed)
	r.idle()
	r.clk.advance(time.Minute)
	r.idle()
	if st := r.rec.Status(); st.Failures != 2 || st.Attaches != 1 {
		t.Fatalf("status %+v", st)
	}
	r.disk.set(func(d *fakeDisk) { d.hang = nil })
	hang.release()
	// The write returns in its own time: the recorder tries each minute
	// until it did.
	c2 := r.nextConn()
	c2.welcome()
	c2.snapshot(0, size100x30)
	r.eventually("the second segment's snapshot", func() bool { return r.rec.Status().Records == 6 })
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording, StateDiskHung, StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
}

// The recorder's end fits in the budget the caller passes, on the system
// clock, while a write hangs.
func TestStopWithinBudget(t *testing.T) {
	r := newRig(t, Limits{OpTimeout: time.Hour})
	r.cfg.Clock = SystemClock{}
	r.start()
	hang := r.hang()
	c := r.conn()
	c.welcome()
	r.disk.set(func(d *fakeDisk) { d.hang = hang.c })
	go func() {
		// The sends end with an error once Stop closed the connection.
		for _, typ := range []byte{wire.TypeSnapshot, wire.TypeModes, wire.TypeSize} {
			p := []byte(`{}`)
			if typ == wire.TypeSnapshot {
				p = make([]byte, 8)
			}
			if c.send(typ, p) != nil {
				return
			}
		}
	}()
	r.eventually("the hung write", func() bool { return r.disk.hanging.Load() == 1 })
	const budget = 250 * time.Millisecond
	t0 := time.Now()
	if !r.rec.Stop(budget) {
		t.Fatal("Stop reports the budget ran out")
	}
	if d := time.Since(t0); d > budget {
		t.Fatalf("Stop took %v", d)
	}
	r.eventually("the connection closed", c.closed)
}

// diskHang is a hang of the rig's disk (fakeDisk.hang) that the test may
// release, and that is released at the latest when the test ends.
type diskHang struct {
	c    chan struct{}
	once sync.Once
}

func (h *diskHang) release() { h.once.Do(func() { close(h.c) }) }

// hang returns a hang for the rig's disk. Call it after r.start: its cleanup
// then runs before the rig's own and before the test's folder is removed. It
// stops the recorder and waits for its loop, then releases the hang, and when
// the worker was still in the operation the loop gave up on, it waits until
// the worker has done every file operation it had left. A released write of
// the period-start file still links the file into the project's folder, so
// without the wait the worker can make a file while the folder is removed.
func (r *rig) hang() *diskHang {
	r.t.Helper()
	h := &diskHang{c: make(chan struct{})}
	rec := r.rec
	r.t.Cleanup(func() {
		defer h.release()
		go rec.Stop(time.Second)
		select {
		case <-rec.done:
		case <-time.After(10 * time.Second):
			r.t.Error("the recorder's loop did not end within 10 s")
			return
		}
		// The loop has ended, so it starts no operation and lets go of no
		// file. A worker that is still in the given-up operation waits on
		// the hang, so it is alive: a mark queued now, behind the files the
		// loop let go of, is the last thing it handles before it returns.
		hung := rec.hung
		if hung == nil {
			return
		}
		select {
		case <-hung.res:
			return // the operation has returned: no file operation is left but closes
		default:
		}
		mark := &markFile{closed: make(chan struct{})}
		select {
		case rec.closes <- closing{f: mark}:
			h.release()
		default:
			// The queue is full: once released, the worker takes from it,
			// and the mark gets in before the worker can find it empty.
			h.release()
			select {
			case rec.closes <- closing{f: mark}:
			case <-time.After(10 * time.Second):
				r.t.Error("the worker did not take from its queue within 10 s")
				return
			}
		}
		select {
		case <-mark.closed:
		case <-time.After(10 * time.Second):
			r.t.Error("the worker did not finish within 10 s of the hang's release")
		}
	})
	return h
}

// markFile is a file the worker closes and nothing else: its close says the
// worker got there.
type markFile struct{ closed chan struct{} }

func (m *markFile) Write(p []byte) (int, error) { return len(p), nil }
func (m *markFile) Sync() error                 { return nil }
func (m *markFile) Close() error                { close(m.closed); return nil }

// A state line that blocks does not hold Stop past its budget: Stop reports
// that the loop did not end in time. A state change made after Stop is never
// delivered, and the loop ends once the line returns.
func TestStopMutesStateLines(t *testing.T) {
	r := newRig(t, Limits{})
	r.cfg.Clock = SystemClock{}
	release := make(chan struct{})
	calls := make(chan string, 8)
	r.cfg.OnState = func(s Status) {
		calls <- s.State
		if s.State == StateSwitchOff {
			<-release
		}
	}
	must(t, os.Remove(r.switchF))
	r.start()
	if s := <-calls; s != StateSwitchOff {
		t.Fatalf("first state line %q", s)
	}
	// The loop is now inside the blocked line.
	const budget = 100 * time.Millisecond
	t0 := time.Now()
	if r.rec.Stop(budget) {
		t.Fatal("Stop reports the loop ended while its state line blocks")
	}
	if d := time.Since(t0); d > budget+500*time.Millisecond {
		t.Fatalf("Stop took %v", d)
	}
	r.rec.setState(StateNotAttached)
	close(release)
	select {
	case <-r.rec.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not end after its state line returned")
	}
	select {
	case s := <-calls:
		t.Fatalf("a state line after Stop: %q", s)
	default:
	}
}

// Stop mutes the state lines when it is called, not when it returns: a state
// change made while Stop waits is not delivered, so no state line begins after
// Stop was called. A mute stored only as Stop returns lets that change through.
func TestStopMutesWhileItWaits(t *testing.T) {
	r := newRig(t, Limits{})
	release := make(chan struct{})
	var once sync.Once
	calls := make(chan string, 8)
	r.cfg.OnState = func(s Status) {
		calls <- s.State
		if s.State == StateSwitchOff {
			<-release
		}
	}
	must(t, os.Remove(r.switchF))
	r.start()
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	if s := <-calls; s != StateSwitchOff {
		t.Fatalf("first state line %q", s)
	}
	// The loop is inside the blocked line, which began before Stop. Stop's
	// budget is a timer of the rig's clock that nothing moves, so Stop waits
	// until the test moves it; its timer shows that Stop is waiting.
	const budget = 3 * time.Hour
	stopped := make(chan bool, 1)
	go func() { stopped <- r.rec.Stop(budget) }()
	r.eventually("Stop waiting", func() bool { return r.clk.pending(budget) == 1 })
	// A change made now, as the loop makes it, is not delivered.
	r.rec.setState(StateNotAttached)
	select {
	case s := <-calls:
		t.Fatalf("a state line began while Stop waited: %q", s)
	default:
	}
	r.clk.advance(budget)
	select {
	case ended := <-stopped:
		if ended {
			t.Fatal("Stop reports the loop ended while its state line blocks")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Stop did not return")
	}
	once.Do(func() { close(release) })
	select {
	case <-r.rec.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not end after its state line returned")
	}
	select {
	case s := <-calls:
		t.Fatalf("a state line after Stop: %q", s)
	default:
	}
}

// The hub refusing the recorder is retried once a minute.
func TestRetryOnceAMinute(t *testing.T) {
	r := newRig(t, Limits{})
	r.hub.err = errors.New("closing")
	r.start()
	r.waitState(StateNotAttached)
	r.idle()
	r.clk.advance(59 * time.Second)
	r.idle()
	if n := r.hub.attempts(); n != 1 {
		t.Fatalf("%d attach calls after 59 s", n)
	}
	r.clk.advance(time.Second)
	r.eventually("the second try", func() bool { return r.hub.attempts() == 2 })
	r.idle()
	if st := r.rec.Status(); st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
	if got := r.lines(); !slices.Equal(got, []string{StateNotAttached}) {
		t.Fatalf("state lines %v", got)
	}
}

// The state line counts the bytes written in the last hour.
func TestBytesPerHour(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.eventually("the snapshot", func() bool { return r.rec.Status().Records == 3 })
	st := r.rec.Status()
	if st.Bytes == 0 || st.BytesPerHour != st.Bytes {
		t.Fatalf("status %+v", st)
	}
	r.idle()
	r.clk.advance(30 * time.Minute)
	r.idle()
	c.output(0, make([]byte, 1000))
	r.eventually("the output", func() bool { return r.rec.Status().Records == 4 })
	st2 := r.rec.Status()
	if st2.BytesPerHour != st2.Bytes {
		t.Fatalf("after 30 minutes: %+v", st2)
	}
	r.idle()
	r.clk.advance(40 * time.Minute)
	// The segment is an hour old: it ends, and the next connection waits
	// for its snapshot, which writes nothing.
	r.conn()
	r.awaitBound()
	if got := r.rec.Status().BytesPerHour; got != st2.Bytes-st.Bytes {
		t.Fatalf("after 70 minutes: %d bytes per hour, want %d", got, st2.Bytes-st.Bytes)
	}
}

// A state line is a code and counts: nothing in it can hold a path or a
// recorded byte.
func TestStatusHoldsNoText(t *testing.T) {
	typ := reflect.TypeFor[Status]()
	for i := range typ.NumField() {
		f := typ.Field(i)
		switch {
		case f.Name == "State" && f.Type.Kind() == reflect.String:
		case f.Type.Kind() == reflect.Uint64:
		default:
			t.Errorf("Status.%s is a %v", f.Name, f.Type)
		}
	}
	codes := []string{
		StateSnapshotWait, StateRecording, StateNoSnapshot, StateSwitchOff, StatePeriodOver, StateFolder, StateStartFile, StateLowSpace,
		StateDiskFull, StateDiskHung, StateDiskFailed, StateNotAttached, StateEnded,
	}
	for _, c := range codes {
		if strings.Trim(c, "abcdefghijklmnopqrstuvwxyz-") != "" {
			t.Errorf("code %q", c)
		}
	}
}

func TestNewRefusesMistakes(t *testing.T) {
	r := newRig(t, Limits{})
	cases := map[string]func(*Config){
		"no attach":       func(c *Config) { c.Attach = nil },
		"bad project":     func(c *Config) { c.Project = "../x" },
		"relative folder": func(c *Config) { c.Folder = "recordings" },
		"unclean switch":  func(c *Config) { c.SwitchDir += "/" },
		"no lead":         func(c *Config) { c.Lead = "" },
		"bad launch":      func(c *Config) { c.Launch.Intent = "x" },
	}
	for name, set := range cases {
		cfg := r.cfg
		set(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestSegmentNames(t *testing.T) {
	a := time.Date(2026, 1, 2, 3, 4, 5, 678e6, time.UTC)
	if got := SegmentName(a); got != "20260102T030405.678Z.seg" {
		t.Fatalf("name %q", got)
	}
	if got, ok := segmentStart(SegmentName(a)); !ok || !got.Equal(a) {
		t.Fatalf("start %v, %v", got, ok)
	}
	for _, bad := range []string{"period-start", "20260102T030405.678Z.seg.tmp", "x.seg", "20260102T030405Z.seg"} {
		if _, ok := segmentStart(bad); ok {
			t.Errorf("%q read as a segment", bad)
		}
	}
	if got := formatStart(a); got != "2026-01-02T03:04:05.678Z\n" {
		t.Fatalf("start line %q", got)
	}
	if got, ok := parseStart([]byte(formatStart(a))); !ok || !got.Equal(a) {
		t.Fatalf("parse %v, %v", got, ok)
	}
}
