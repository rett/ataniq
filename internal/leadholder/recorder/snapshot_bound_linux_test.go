package recorder

import (
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// The bound on a connection's first snapshot (snapshotWait): a connection that
// has written no snapshot record within it of its attach is ended with
// no-snapshot and tried again after Limits.Retry. The state is snapshot-wait
// from the attach until the first snapshot record is written, and recording
// from then on.

// awaitBound waits until the connection's snapshot bound is pending, so that a
// move of the clock is measured from the attach.
func (r *rig) awaitBound() {
	r.t.Helper()
	r.eventually("the snapshot bound", func() bool { return r.clk.pending(snapshotWait) == 1 })
}

// readers counts the goroutines in the recorder's read of a connection: those
// of every recorder in the test binary, not only the rig's, so a reader left
// by an earlier test counts too.
func readers() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return strings.Count(string(buf[:n]), "(*Recorder).read(")
		}
		buf = make([]byte, 2*len(buf))
	}
}

// noReader waits until no goroutine of a recorder's read is left in the test
// binary.
func (r *rig) noReader() {
	r.t.Helper()
	r.eventually("no read goroutine", func() bool { return readers() == 0 })
}

// TestSnapshotBoundFires: a hub that sends only a Welcome (and, in a subtest,
// a snapshot-waiting Notice) keeps the recorder at snapshot-wait until the
// bound; at the bound the connection is closed, the state is no-snapshot,
// which is no disk failure, and no file was made.
func TestSnapshotBoundFires(t *testing.T) {
	if snapshotWait != 30*time.Second {
		t.Fatalf("the snapshot bound is %v, want 30 s", snapshotWait)
	}
	notice := pay(wire.EncodeNotice(wire.Notice{Reason: wire.ReasonSnapshotWaiting, Text: "waiting for a quiet point"}))
	for name, frames := range map[string][]wire.Frame{
		"welcome":        nil,
		"waiting-notice": {{Type: wire.TypeNotice, Payload: notice}},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			r.start()
			c := r.conn()
			c.welcome()
			for _, f := range frames {
				c.must(f.Type, f.Payload)
			}
			r.eventually("the early frames", func() bool { return r.rec.Status().Early == uint64(1+len(frames)) })
			r.awaitBound()
			r.clk.advance(snapshotWait - time.Millisecond)
			if c.closed() {
				t.Fatal("the connection was closed before the bound")
			}
			if got := r.state(); got != StateSnapshotWait {
				t.Fatalf("state %q before the bound", got)
			}
			r.clk.advance(time.Millisecond)
			r.waitState(StateNoSnapshot)
			r.eventually("the connection closed", c.closed)
			if st := r.rec.Status(); st.Failures != 0 || st.Segments != 0 || st.Records != 0 || st.Attaches != 1 {
				t.Fatalf("status %+v", st)
			}
			if files := r.files(); len(files) != 0 {
				t.Fatalf("files in the project's folder: %v", files)
			}
			if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateNoSnapshot}) {
				t.Fatalf("state lines %v", got)
			}
		})
	}
}

// TestSnapshotBoundRecordingState: the state is snapshot-wait after the attach
// and after the Snapshot frame, which the recorder holds for the Size frame,
// and recording once the snapshot record is written. When the connection ends
// after the snapshot and before the Size frame, the held snapshot is written
// at the end, and recording comes before the next code.
func TestSnapshotBoundRecordingState(t *testing.T) {
	t.Run("size", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		r.waitState(StateSnapshotWait)
		c.welcome()
		c.must(wire.TypeSnapshot, pay(wire.EncodeSnapshot(0, []byte("snapshot"))))
		// A write on the pipe returns once the recorder's read took the frame,
		// and the read hands a frame to the loop before it reads the next. So
		// once the second Modes is sent, the loop has taken the first Modes
		// and so has handled the Snapshot. Both are held: no record yet.
		c.must(wire.TypeModes, pay(wire.EncodeModes(wire.Modes{})))
		c.must(wire.TypeModes, pay(wire.EncodeModes(wire.Modes{})))
		if st := r.rec.Status(); st.State != StateSnapshotWait || st.Records != 0 || st.Segments != 0 {
			t.Fatalf("after the Snapshot frame: status %+v", st)
		}
		c.must(wire.TypeSize, pay(wire.EncodeSize(size100x30)))
		r.eventually("the snapshot's records", func() bool { return r.rec.Status().Records == 4 })
		if got := r.state(); got != StateRecording {
			t.Fatalf("state %q after the snapshot record", got)
		}
		r.idle()
		if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
			t.Fatalf("state lines %v", got)
		}
	})
	// The disk fails on the second held record: recording comes right after
	// the snapshot record, before the rest of what was held.
	t.Run("second-record", func(t *testing.T) {
		r := newRig(t, Limits{})
		// The writes to a segment file: its header, the snapshot record and
		// then the Modes record, which fails.
		r.disk.set(func(d *fakeDisk) { d.segFailAt, d.segErr = 3, syscall.ENOSPC })
		r.start()
		c := r.conn()
		c.welcome()
		c.snapshot(0, size100x30)
		r.waitState(StateDiskFull)
		want := []string{StateSnapshotWait, StateRecording, StateDiskFull}
		if got := r.lines(); !slices.Equal(got, want) {
			t.Fatalf("state lines %v, want %v", got, want)
		}
		if st := r.rec.Status(); st.Records != 1 || st.Segments != 1 || st.Failures != 1 {
			t.Fatalf("status %+v", st)
		}
	})
	t.Run("ended", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		c.welcome()
		c.must(wire.TypeSnapshot, pay(wire.EncodeSnapshot(0, []byte("snapshot"))))
		c.must(wire.TypeModes, pay(wire.EncodeModes(wire.Modes{})))
		_ = c.c.Close()
		r.nextConn()
		r.waitState(StateSnapshotWait)
		if st := r.rec.Status(); st.Segments != 1 || st.Records != 2 || st.Failures != 0 {
			t.Fatalf("status %+v", st)
		}
		if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording, StateSnapshotWait}) {
			t.Fatalf("state lines %v", got)
		}
	})
}

// TestSnapshotBoundLateSnapshot: a Snapshot sent to a connection that the
// bound ended is never recorded: the send fails, no segment appears, the
// recorder does not attach again before the retry and stays no-snapshot.
func TestSnapshotBoundLateSnapshot(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	r.awaitBound()
	r.clk.advance(snapshotWait)
	r.waitState(StateNoSnapshot)
	if err := c.send(wire.TypeSnapshot, pay(wire.EncodeSnapshot(0, []byte("snapshot")))); err == nil {
		t.Fatal("a Snapshot to the ended connection was read")
	}
	r.idle()
	if segs := r.segments(); len(segs) != 0 {
		t.Fatalf("segments %v", segs)
	}
	r.noConn()
	if st := r.rec.Status(); st.Attaches != 1 || st.State != StateNoSnapshot || st.Records != 0 {
		t.Fatalf("status %+v", st)
	}
	r.clk.advance(r.rec.lim.Retry - time.Millisecond)
	r.idle()
	r.noConn()
	if got := r.state(); got != StateNoSnapshot {
		t.Fatalf("state %q before the retry", got)
	}
}

// TestSnapshotBoundStop: Stop while a connection waits for its snapshot ends
// the recorder within its budget and leaves neither the bound's timer nor the
// connection's read behind; a bound that fires leaves no read behind either.
func TestSnapshotBoundStop(t *testing.T) {
	t.Run("stop", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		c.welcome()
		r.awaitBound()
		ended := make(chan bool, 1)
		go func() { ended <- r.rec.Stop(time.Second) }()
		select {
		case ok := <-ended:
			if !ok {
				t.Fatal("Stop reports the budget ran out")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("Stop did not return within 10 s of real time")
		}
		r.eventually("the connection closed", c.closed)
		if n := r.clk.pending(snapshotWait); n != 0 {
			t.Fatalf("%d snapshot bounds pending", n)
		}
		r.noReader()
	})
	t.Run("bound", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		c.welcome()
		r.awaitBound()
		r.clk.advance(snapshotWait)
		r.waitState(StateNoSnapshot)
		r.eventually("the connection closed", c.closed)
		// The fired bound has left the fake clock, and idle shows that no
		// other bound waits; the check here is the reader's end.
		r.idle()
		r.noReader()
	})
}

// TestSnapshotBoundRetry: after no-snapshot the recorder attaches again after
// Limits.Retry, waits for that connection's snapshot and records it.
func TestSnapshotBoundRetry(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	r.awaitBound()
	r.clk.advance(snapshotWait)
	r.waitState(StateNoSnapshot)
	r.idle()
	r.clk.advance(r.rec.lim.Retry)
	c2 := r.conn()
	if n := r.hub.attempts(); n != 2 {
		t.Fatalf("%d attach calls", n)
	}
	r.waitState(StateSnapshotWait)
	c2.welcome()
	c2.snapshot(0, size100x30)
	r.eventually("the segment", func() bool { return r.rec.Status().Records == 3 })
	if segs := r.segments(); len(segs) != 1 {
		t.Fatalf("segments %v", segs)
	}
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q", got)
	}
	want := []string{StateSnapshotWait, StateNoSnapshot, StateSnapshotWait, StateRecording}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("state lines %v, want %v", got, want)
	}
	if st := r.rec.Status(); st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
}

// TestSnapshotBoundAfterExit: an Exit before any snapshot ends the session, so
// the bound no longer ends the connection: the recorder waits for the
// connection's end past the bound and then ends, with one attach.
func TestSnapshotBoundAfterExit(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	r.awaitBound()
	c.must(wire.TypeExit, []byte(`{}`))
	r.eventually("the Exit", func() bool { return r.rec.Status().Early == 2 })
	r.eventually("the bound stopped", func() bool { return r.clk.pending(snapshotWait) == 0 })
	r.clk.advance(snapshotWait + time.Second)
	if c.closed() {
		t.Fatal("the connection was closed after the Exit")
	}
	if got := r.state(); got != StateSnapshotWait {
		t.Fatalf("state %q after the bound", got)
	}
	_ = c.c.Close()
	select {
	case <-r.rec.done:
	case <-time.After(10 * time.Second):
		t.Fatal("the recorder did not end")
	}
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateEnded}) {
		t.Fatalf("state lines %v", got)
	}
	if st := r.rec.Status(); st.Attaches != 1 || st.Failures != 0 || st.Segments != 0 {
		t.Fatalf("status %+v", st)
	}
}

// TestSnapshotBoundRotation: the connection after a rotation keeps recording,
// with no state line, while it waits for its snapshot; one that sends none is
// ended at the bound with no-snapshot.
func TestSnapshotBoundRotation(t *testing.T) {
	r := newRig(t, Limits{SegmentBytes: 4096})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.output(0, make([]byte, 5000))
	c2 := r.conn()
	r.eventually("the old connection closed", c.closed)
	c2.welcome()
	r.awaitBound()
	r.clk.advance(snapshotWait - time.Millisecond)
	if c2.closed() {
		t.Fatal("the connection was closed before the bound")
	}
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q after the rotation", got)
	}
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v after the rotation", got)
	}
	r.clk.advance(time.Millisecond)
	r.waitState(StateNoSnapshot)
	r.eventually("the connection closed", c2.closed)
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording, StateNoSnapshot}) {
		t.Fatalf("state lines %v", got)
	}
	if st := r.rec.Status(); st.Segments != 1 || st.Attaches != 2 || st.Failures != 0 {
		t.Fatalf("status %+v", st)
	}
}
