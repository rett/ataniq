package recorder

import (
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrecord"
)

// The bound on the fresh snapshot after a resync (snapshotWait again): when
// the recorder falls behind, the hub drops the queued output, sends a Notice
// of reason resync and sends no output until a snapshot at its next quiet
// point. The recorder bounds that wait as it does a connection's first
// snapshot, and stays recording while it waits.

// resyncNotice is the Notice frame's payload that the hub sends when it drops
// a client's queued output.
func resyncNotice() []byte {
	return pay(wire.EncodeNotice(wire.Notice{
		Reason: wire.ReasonResync, Text: "the client fell behind; a new snapshot follows",
	}))
}

// due returns when the pending timers of duration d fire, soonest first.
func (k *fakeClock) due(d time.Duration) []time.Time {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []time.Time
	for _, t := range k.timers {
		if t.d == d {
			out = append(out, t.when)
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out
}

// awaitBoundAt waits until exactly one snapshot bound is pending and it
// fires snapshotWait after at: a bound measured from there and from nowhere
// else.
func (r *rig) awaitBoundAt(at time.Time) {
	r.t.Helper()
	want := []time.Time{at.Add(snapshotWait)}
	r.eventually("the bound at "+want[0].Format("15:04:05.000"), func() bool {
		return slices.Equal(r.clk.due(snapshotWait), want)
	})
}

// awaitNoBound waits until no snapshot bound is pending.
func (r *rig) awaitNoBound() {
	r.t.Helper()
	r.eventually("no snapshot bound", func() bool { return r.clk.pending(snapshotWait) == 0 })
}

// written counts the records the recorder took, written or refused.
func (r *rig) written() uint64 {
	st := r.rec.Status()
	return st.Records + st.Refused
}

// awaitWritten waits until n records were taken in all.
func (r *rig) awaitWritten(n uint64) {
	r.t.Helper()
	r.eventually("records", func() bool { return r.written() >= n })
	if got := r.written(); got != n {
		r.t.Fatalf("%d records taken, want %d", got, n)
	}
}

// fence sends one Output frame and waits for its record. The recorder handles
// frames one at a time, and a frame's effect on the bound comes before the
// next frame's record, so once the fence is taken, what came before it is
// done. have is the count of records before it.
func (r *rig) fence(c *hubConn, have uint64) uint64 {
	r.t.Helper()
	c.output(0, []byte("fence"))
	r.awaitWritten(have + 1)
	return have + 1
}

// A resync notice after the snapshot starts the bound at the notice. A
// millisecond before it the connection is open and the state recording; at it
// the connection is ended with no-snapshot, which is no disk failure, and the
// segment written so far stays, to the notice.
func TestResyncBoundFires(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.output(0, []byte("x"))
	r.awaitWritten(4)
	r.awaitNoBound()
	// The bound is measured from the notice, not from the attach.
	r.clk.advance(10 * time.Second)
	at := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(5)
	r.awaitBoundAt(at)
	r.clk.advance(snapshotWait - time.Millisecond)
	// This write is read as an Output frame and recorded: the sixth record.
	if c.closed() {
		t.Fatal("the connection was closed before the bound")
	}
	r.awaitWritten(6)
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q before the bound", got)
	}
	r.clk.advance(time.Millisecond)
	r.waitState(StateNoSnapshot)
	r.eventually("the connection closed", c.closed)
	if st := r.rec.Status(); st.Failures != 0 || st.Segments != 1 || st.Records != 6 || st.Attaches != 1 {
		t.Fatalf("status %+v", st)
	}
	segs := r.segments()
	if len(segs) != 1 {
		t.Fatalf("segments %v", segs)
	}
	h, recs := r.readSegment(segs[0])
	if h.Size != size100x30 {
		t.Fatalf("header size %+v", h.Size)
	}
	var types []byte
	for _, rec := range recs {
		types = append(types, rec.Frame.Type)
	}
	want := []byte{wire.TypeSnapshot, wire.TypeModes, wire.TypeSize, wire.TypeOutput, wire.TypeNotice, wire.TypeOutput}
	if !slices.Equal(types, want) {
		t.Fatalf("record types %v, want %v", types, want)
	}
	if n, err := wire.DecodeNotice(recs[4].Frame.Payload); err != nil || n.Reason != wire.ReasonResync {
		t.Fatalf("the fifth record: %+v, %v", n, err)
	}
	want2 := []string{StateSnapshotWait, StateRecording, StateNoSnapshot}
	if got := r.lines(); !slices.Equal(got, want2) {
		t.Fatalf("state lines %v, want %v", got, want2)
	}
	r.idle()
	r.noReader()
}

// A snapshot record in time ends the wait: no bound is left, and far past it
// the connection is open and the output is recorded.
func TestResyncBoundSnapshotDisarms(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	c.output(0, []byte("x"))
	r.awaitWritten(4)
	at := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(5)
	r.awaitBoundAt(at)
	r.clk.advance(snapshotWait - 10*time.Second)
	c.snapshot(100, size100x30)
	r.awaitWritten(8)
	r.awaitNoBound()
	n := r.fence(c, 8)
	r.awaitNoBound()
	r.clk.advance(4 * snapshotWait)
	c.output(200, []byte("later"))
	r.awaitWritten(n + 1)
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q", got)
	}
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
	if st := r.rec.Status(); st.Failures != 0 || st.Segments != 1 || st.Attaches != 1 {
		t.Fatalf("status %+v", st)
	}
	if c.closed() {
		t.Fatal("the connection was closed")
	}
}

// A resync notice before the first snapshot changes nothing: the first bound
// runs from the attach. One right behind the Snapshot, before the Modes and
// the Size, is handled in the step that opens the segment: the first bound
// ends and the new one runs from the notice.
func TestResyncBoundEarlyNotice(t *testing.T) {
	t.Run("before-snapshot", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		attach := r.clk.Now()
		c.welcome()
		r.awaitBoundAt(attach)
		r.clk.advance(10 * time.Second)
		c.must(wire.TypeNotice, resyncNotice())
		// The next early frame is handled after this notice's step is over.
		c.must(wire.TypeNotice, pay(wire.EncodeNotice(wire.Notice{Reason: wire.ReasonSnapshotWaiting, Text: "waiting"})))
		r.eventually("the early frames", func() bool { return r.rec.Status().Early == 3 })
		r.awaitBoundAt(attach)
		if st := r.rec.Status(); st.Records != 0 || st.Segments != 0 {
			t.Fatalf("status %+v", st)
		}
		// The first bound still ends the connection, at 30 s from the attach.
		r.clk.advance(snapshotWait - 10*time.Second)
		r.waitState(StateNoSnapshot)
		r.eventually("the connection closed", c.closed)
	})
	t.Run("behind-snapshot", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		c.welcome()
		r.awaitBoundAt(r.clk.Now())
		r.clk.advance(10 * time.Second)
		at := r.clk.Now()
		c.must(wire.TypeSnapshot, pay(wire.EncodeSnapshot(0, []byte("snapshot"))))
		c.must(wire.TypeNotice, resyncNotice())
		r.awaitWritten(2)
		r.awaitBoundAt(at)
		if got := r.state(); got != StateRecording {
			t.Fatalf("state %q", got)
		}
		// The first bound's 30 s are over and the connection goes on.
		r.clk.advance(snapshotWait - time.Millisecond)
		n := r.fence(c, 2)
		if got := r.state(); got != StateRecording {
			t.Fatalf("state %q before the bound", got)
		}
		r.clk.advance(time.Millisecond)
		r.waitState(StateNoSnapshot)
		r.eventually("the connection closed", c.closed)
		segs := r.segments()
		if len(segs) != 1 {
			t.Fatalf("segments %v", segs)
		}
		h, recs := r.readSegment(segs[0])
		if h.Size != fallbackSize || uint64(len(recs)) != n {
			t.Fatalf("header size %+v, %d records", h.Size, len(recs))
		}
		want := []string{StateSnapshotWait, StateRecording, StateNoSnapshot}
		if got := r.lines(); !slices.Equal(got, want) {
			t.Fatalf("state lines %v, want %v", got, want)
		}
	})
}

// A second resync notice while the bound runs starts it anew: it ends 30 s
// after the second notice, not the first.
func TestResyncBoundAgain(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.awaitWritten(3)
	first := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(4)
	r.awaitBoundAt(first)
	r.clk.advance(20 * time.Second)
	second := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(5)
	r.awaitBoundAt(second)
	// The first notice's 30 s are over; the connection goes on.
	r.clk.advance(10 * time.Second)
	n := r.fence(c, 5)
	r.awaitBoundAt(second)
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q after the first bound's time", got)
	}
	r.clk.advance(20*time.Second - time.Millisecond)
	n = r.fence(c, n)
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q before the second bound", got)
	}
	r.clk.advance(time.Millisecond)
	r.waitState(StateNoSnapshot)
	r.eventually("the connection closed", c.closed)
	if st := r.rec.Status(); st.Failures != 0 || st.Segments != 1 || st.Records != n {
		t.Fatalf("status %+v", st)
	}
}

// After an Exit no snapshot comes and no bound runs: an Exit ends the bound
// that waits, and a notice after an Exit starts none. The recorder waits for
// the connection's end, past the time of any bound, and ends with it.
func TestResyncBoundAfterExit(t *testing.T) {
	exit := []byte(`{}`)
	for name, order := range map[string][]string{
		"resync-then-exit": {"resync", "exit"},
		"exit-then-resync": {"exit", "resync"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, Limits{})
			r.start()
			c := r.conn()
			c.welcome()
			c.snapshot(0, size100x30)
			r.awaitWritten(3)
			have := uint64(3)
			for _, step := range order {
				if step == "resync" {
					c.must(wire.TypeNotice, resyncNotice())
				} else {
					c.must(wire.TypeExit, exit)
				}
				have++
				r.awaitWritten(have)
			}
			have = r.fence(c, have)
			r.awaitNoBound()
			r.clk.advance(3 * snapshotWait)
			have = r.fence(c, have)
			r.awaitNoBound()
			if got := r.state(); got != StateRecording {
				t.Fatalf("state %q after the bound's time", got)
			}
			_ = c.c.Close()
			select {
			case <-r.rec.done:
			case <-time.After(10 * time.Second):
				t.Fatal("the recorder did not end")
			}
			want := []string{StateSnapshotWait, StateRecording, StateEnded}
			if got := r.lines(); !slices.Equal(got, want) {
				t.Fatalf("state lines %v, want %v", got, want)
			}
			if st := r.rec.Status(); st.Attaches != 1 || st.Failures != 0 || st.Segments != 1 {
				t.Fatalf("status %+v", st)
			}
		})
	}
}

// Stop while the recorder waits for the fresh snapshot ends it within its
// budget and leaves neither the bound's timer nor the connection's read
// behind.
func TestResyncBoundStop(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.awaitWritten(3)
	at := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(4)
	r.awaitBoundAt(at)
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
}

// After the bound the recorder attaches again after Limits.Retry, waits for
// that connection's snapshot and records it into a second segment; the first
// stays.
func TestResyncBoundRetry(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.awaitWritten(3)
	at := r.clk.Now()
	c.must(wire.TypeNotice, resyncNotice())
	r.awaitWritten(4)
	r.awaitBoundAt(at)
	r.clk.advance(snapshotWait)
	r.waitState(StateNoSnapshot)
	r.eventually("the connection closed", c.closed)
	r.idle()
	r.noConn()
	r.clk.advance(r.rec.lim.Retry)
	c2 := r.conn()
	if n := r.hub.attempts(); n != 2 {
		t.Fatalf("%d attach calls", n)
	}
	r.waitState(StateSnapshotWait)
	c2.welcome()
	c2.snapshot(0, size100x30)
	r.awaitWritten(7)
	r.awaitNoBound()
	segs := r.segments()
	if len(segs) != 2 {
		t.Fatalf("segments %v", segs)
	}
	if _, recs := r.readSegment(segs[0]); len(recs) != 4 || recs[3].Frame.Type != wire.TypeNotice {
		t.Fatalf("the first segment has %d records", len(recs))
	}
	if _, recs := r.readSegment(segs[1]); len(recs) != 3 {
		t.Fatalf("the second segment has %d records", len(recs))
	}
	want := []string{StateSnapshotWait, StateRecording, StateNoSnapshot, StateSnapshotWait, StateRecording}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("state lines %v, want %v", got, want)
	}
	if st := r.rec.Status(); st.Failures != 0 || st.Segments != 2 || st.Attaches != 2 {
		t.Fatalf("status %+v", st)
	}
}

// A notice of another reason and one that does not decode arm nothing: the
// connection stays open far past the bound's time.
func TestResyncBoundOtherNotices(t *testing.T) {
	r := newRig(t, Limits{})
	r.start()
	c := r.conn()
	c.welcome()
	c.snapshot(0, size100x30)
	r.awaitWritten(3)
	have := uint64(3)
	for _, payload := range [][]byte{
		pay(wire.EncodeNotice(wire.Notice{Reason: wire.ReasonSnapshotWaiting, Text: "waiting for a quiet point"})),
		pay(wire.EncodeNotice(wire.Notice{Reason: wire.ReasonWriterChanged, Text: "the writer changed"})),
		[]byte("not a notice"),
		[]byte("{}"),
	} {
		c.must(wire.TypeNotice, payload)
		have++
		r.awaitWritten(have)
		have = r.fence(c, have)
		r.awaitNoBound()
	}
	r.clk.advance(4 * snapshotWait)
	have = r.fence(c, have)
	if got := r.state(); got != StateRecording {
		t.Fatalf("state %q", got)
	}
	if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
		t.Fatalf("state lines %v", got)
	}
	if st := r.rec.Status(); st.Failures != 0 || st.Segments != 1 || st.Attaches != 1 || r.written() != have {
		t.Fatalf("status %+v", st)
	}
}

// A snapshot record that the format refuses does not end the wait, and one
// that is written does. The recorder's own writer is used, with a segment whose
// first snapshot is so long ago that the next record's time is out of range.
func TestResyncBoundRefusedSnapshot(t *testing.T) {
	r := newRig(t, Limits{})
	rec, err := New(r.cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := r.clk.Now()
	start := time.UnixMilli(now.UnixMilli()).UTC()
	h := leadrecord.Header{Lead: r.cfg.Lead, Launch: r.cfg.Launch, Start: start, Size: size100x30}
	w, err := leadrecord.NewWriter(io.Discard, h)
	if err != nil {
		t.Fatal(err)
	}
	c := &conn{r: rec, recorded: true, snapped: true}
	c.seg = &segment{bw: &boundedWriter{r: rec}, w: w, first: now.Add(-leadrecord.MaxAt - time.Hour)}
	snap := wire.Frame{Type: wire.TypeSnapshot, Payload: pay(wire.EncodeSnapshot(0, []byte("snapshot")))}
	if code := c.append(now, wire.Frame{Type: wire.TypeNotice, Payload: resyncNotice()}); code != "" {
		t.Fatalf("code %q", code)
	}
	// The notice's own record is refused too (its time is out of range): the
	// frame is judged, so the bound is armed.
	if st := rec.Status(); st.Refused != 1 || !c.waiting || !c.restart {
		t.Fatalf("after the notice: status %+v, waiting %v, restart %v", st, c.waiting, c.restart)
	}
	if code := c.append(now, snap); code != "" {
		t.Fatalf("code %q", code)
	}
	if st := rec.Status(); st.Refused != 2 || !c.waiting || !c.restart {
		t.Fatalf("after the refused snapshot: status %+v, waiting %v, restart %v", st, c.waiting, c.restart)
	}
	c.seg.first = now
	if code := c.append(now.Add(time.Second), snap); code != "" {
		t.Fatalf("code %q", code)
	}
	if st := rec.Status(); st.Refused != 2 || st.Records != 1 || c.waiting || c.restart {
		t.Fatalf("after the snapshot: status %+v, waiting %v, restart %v", st, c.waiting, c.restart)
	}
}

// The minute check and the rotation go on while the recorder waits for the
// fresh snapshot, and either one ends the connection, and with it the bound.
func TestResyncBoundChecks(t *testing.T) {
	// The size of the first segment after the snapshot and the notice, so
	// that the next frame, a small one, is the one that fills the segment.
	t.Run("rotation", func(t *testing.T) {
		probe := newRig(t, Limits{})
		probe.start()
		pc := probe.conn()
		pc.welcome()
		pc.snapshot(0, size100x30)
		pc.must(wire.TypeNotice, resyncNotice())
		probe.awaitWritten(4)
		full := int64(probe.rec.Status().Bytes)

		r := newRig(t, Limits{SegmentBytes: full + 1})
		r.start()
		c := r.conn()
		c.welcome()
		c.snapshot(0, size100x30)
		at := r.clk.Now()
		c.must(wire.TypeNotice, resyncNotice())
		r.awaitWritten(4)
		r.awaitBoundAt(at)
		r.clk.advance(10 * time.Second)
		if st := r.rec.Status(); st.Attaches != 1 || int64(st.Bytes) != full {
			t.Fatalf("status %+v, want one attach and %d bytes", st, full)
		}
		// The hub sends this one while a client waits for its snapshot.
		c.must(wire.TypeNotice, pay(wire.EncodeNotice(wire.Notice{
			Reason: wire.ReasonSnapshotWaiting, Text: "waiting for a quiet point in the output to take a snapshot",
		})))
		c2 := r.conn()
		attach := r.clk.Now()
		r.eventually("the old connection closed", c.closed)
		// One bound, from the new attach: the old one ended with its connection.
		r.awaitBoundAt(attach)
		if got := r.state(); got != StateRecording {
			t.Fatalf("state %q after the rotation", got)
		}
		if got := r.lines(); !slices.Equal(got, []string{StateSnapshotWait, StateRecording}) {
			t.Fatalf("state lines %v", got)
		}
		c2.welcome()
		c2.snapshot(0, size100x30)
		r.awaitNoBound()
		if st := r.rec.Status(); st.Attaches != 2 || st.Segments != 2 || st.Failures != 0 {
			t.Fatalf("status %+v", st)
		}
	})
	// The minute check comes before the bound when the notice came 50 s after
	// the attach: the switch file is gone, so the recording is off.
	t.Run("minute-check", func(t *testing.T) {
		r := newRig(t, Limits{})
		r.start()
		c := r.conn()
		c.welcome()
		c.snapshot(0, size100x30)
		r.awaitWritten(3)
		r.clk.advance(50 * time.Second)
		at := r.clk.Now()
		c.must(wire.TypeNotice, resyncNotice())
		r.awaitWritten(4)
		r.awaitBoundAt(at)
		must(t, os.Remove(r.switchF))
		// 60 s from the attach is the check; the bound is 20 s later.
		r.clk.advance(10 * time.Second)
		r.waitState(StateSwitchOff)
		r.eventually("the connection closed", c.closed)
		want := []string{StateSnapshotWait, StateRecording, StateSwitchOff}
		if got := r.lines(); !slices.Equal(got, want) {
			t.Fatalf("state lines %v, want %v", got, want)
		}
		r.awaitNoBound()
		r.noReader()
	})
}
