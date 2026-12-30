//go:build linux

package serve

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
)

// recordOn attaches a recorder to s over net.Pipe, as the holder does, and
// reads the other end into a test client: the client restores the snapshot,
// follows the output and compares every Check with its own digest. The
// returned end is the holder's side, for a test that sends on it.
func recordOn(t *testing.T, s *Server) (*tclient, net.Conn) {
	t.Helper()
	hub, mine := net.Pipe()
	if err := s.Record(hub); err != nil {
		t.Fatalf("Record: %v", err)
	}
	c := &tclient{t: t, closed: make(chan struct{})}
	c.pane = sessionpane.New(80, 24, sessionpane.Options{Replies: func([]byte) { c.replies.Add(1) }})
	go func() {
		defer close(c.closed)
		rd := wire.NewReader(mine, wire.ToClient)
		for {
			f, err := rd.Next()
			c.mu.Lock()
			if err != nil {
				c.end = err
				c.mu.Unlock()
				return
			}
			c.frames = append(c.frames, f.Type)
			c.handle(f)
			c.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		mine.Close()
		<-c.closed
		c.pane.Close()
	})
	return c, mine
}

// silentRecorder attaches a recorder whose other end is never read.
func silentRecorder(t *testing.T, s *Server) {
	t.Helper()
	hub, mine := net.Pipe()
	t.Cleanup(func() { mine.Close() })
	if err := s.Record(hub); err != nil {
		t.Fatalf("Record: %v", err)
	}
}

// recorders is the recorders registered with s.
func recorders(s *Server) []*client {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*client
	for c := range s.clients {
		if c.recorder {
			out = append(out, c)
		}
	}
	return out
}

func recorderLeft(reason string) func(eventlog.Event) bool {
	return func(ev eventlog.Event) bool {
		return ev.Event == eventlog.EventDetach && ev.ClientName == recorderName && ev.Reason == reason
	}
}

func (e *env) status() wire.Status {
	e.t.Helper()
	r := e.mustControl(wire.Request{Op: wire.OpStatus, Epoch: testEpoch})
	if !r.OK || r.Status == nil {
		e.t.Fatalf("status: %+v", r)
	}
	return *r.Status
}

// The recorder takes no ticket and no slot and is not a present viewer: a
// viewer and a writer attach beside it, and all three follow the same output
// in step. What the recorder's side sends is read as from a viewer and never
// reaches the agent.
func TestRecordBesideAViewer(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo")
	waitScreen(t, e.sess, "READY")
	rec, mine := recordOn(t, e.srv)
	rec.waitSnapshots(1)
	rec.waitChecks(1)
	rec.mu.Lock()
	w0 := rec.welcome
	first := rec.frames[0]
	rec.mu.Unlock()
	if first != wire.TypeWelcome || w0 == nil || w0.Role != wire.RoleViewer || w0.Lead != "proj-lead" || w0.Epoch != testEpoch {
		t.Fatalf("the recorder's first frame %q, Welcome %+v", wire.TypeName(first), w0)
	}
	if st := e.status(); st.ViewerPresent || st.WriterPresent {
		t.Fatalf("with only the recorder: viewer present %v, writer present %v", st.ViewerPresent, st.WriterPresent)
	}
	if v, _ := viewerNow(e.srv); v != nil || len(registry(e.srv)) != 0 {
		t.Fatalf("the recorder holds the viewer slot (%v) or a ticket (%d)", v != nil, len(registry(e.srv)))
	}

	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	if st := e.status(); !st.ViewerPresent {
		t.Fatal("the viewer beside the recorder is not present")
	}
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	w.input("hi")
	waitRX(t, e.sess, "hi")
	e.inSync(rec)
	e.inSync(v)

	// Input from the recorder's side is refused as a viewer's.
	if err := wire.Write(mine, wire.ToHolder, wire.TypeInput, []byte("zz")); err != nil {
		t.Fatalf("send from the recorder's side: %v", err)
	}
	e.waitCount(cntViewerInput, 1)
	rec.waitNotice(wire.ReasonViewerInputRefused)
	w.input("!")
	waitRX(t, e.sess, "hi!")
	e.inSync(rec)
	rec.noProblems()
	v.noProblems()
	if n := len(recorders(e.srv)); n != 1 {
		t.Fatalf("%d recorders registered", n)
	}
}

// recorder adds the recorder to the rig, waiting for its first snapshot point.
func (r *hubRig) recorder() *client {
	r.t.Helper()
	c := r.client()
	r.s.mu.Lock()
	c.recorder, c.name = true, recorderName
	r.s.mu.Unlock()
	return c
}

func (r *hubRig) checks(c *client) int { return len(r.checkDigests(c)) }

// The recorder's checks come every RecordCheckInterval, whatever the
// CheckInterval of the consoles.
func TestRecordChecksEveryMinute(t *testing.T) {
	r := newHubRig(t, func(c *Config) { c.CheckInterval = time.Second })
	r.p.Write([]byte("hello"))
	v, rc := r.client(), r.recorder()
	r.s.mu.Lock()
	for _, c := range []*client{v, rc} {
		c.wantSnap, c.streaming = false, true
	}
	r.s.mu.Unlock()
	r.point(100)
	if a, b := r.checks(v), r.checks(rc); a != 1 || b != 1 {
		t.Fatalf("the first point: viewer %d checks, recorder %d", a, b)
	}
	start := r.clock.Now()
	for r.clock.Now().Sub(start) < RecordCheckInterval-time.Second {
		r.clock.advance(time.Second)
		r.point(100)
		if n := r.checks(rc); n != 0 {
			t.Fatalf("a recorder check %v after the last", r.clock.Now().Sub(start))
		}
		if n := r.checks(v); n != 1 {
			t.Fatalf("the viewer got %d checks %v after the last", n, r.clock.Now().Sub(start))
		}
	}
	r.clock.advance(time.Second)
	r.point(100)
	if n := r.checks(rc); n != 1 {
		t.Fatalf("the recorder got %d checks after %v", n, RecordCheckInterval)
	}
}

// What the recorder alone asks of the timekeeper: the snapshot poll while it
// waits for a point, until the wait was noticed, then at most one look a
// second, and while it streams its next check, never the PollInterval of the
// consoles and never the snapshot poll of a viewer's overdue check.
func TestRecordAloneAsksForTheSlowPoll(t *testing.T) {
	r := newHubRig(t, func(c *Config) { c.PollInterval = 20 * time.Millisecond })
	rc := r.recorder()
	wake := func() time.Duration { return r.s.nextWake() }
	set := func(f func()) {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		f()
	}
	if d := wake(); d != snapshotPoll {
		t.Errorf("waiting for its snapshot: %v, want %v", d, snapshotPoll)
	}
	set(func() { rc.noticed = true })
	if d := wake(); d != recordWaitPoll {
		t.Errorf("a wait that was noticed: %v, want %v", d, recordWaitPoll)
	}
	now := r.clock.Now()
	set(func() { rc.wantSnap, rc.streaming, rc.nextCheck = false, true, now.Add(RecordCheckInterval) })
	if d := wake(); d != RecordCheckInterval {
		t.Errorf("streaming: %v, want %v", d, RecordCheckInterval)
	}
	set(func() { rc.nextCheck = now.Add(-time.Minute) })
	if d := wake(); d != recordWaitPoll {
		t.Errorf("an overdue check: %v, want %v", d, recordWaitPoll)
	}
	set(func() { rc.nextCheck = now.Add(RecordCheckInterval) })
	v := r.client()
	set(func() { v.wantSnap, v.streaming, v.nextCheck = false, true, now.Add(5*time.Second) })
	if d := wake(); d != 20*time.Millisecond {
		t.Errorf("with a console beside it: %v, want the PollInterval", d)
	}
	set(func() { delete(r.s.clients, v) })
	if d := wake(); d != RecordCheckInterval {
		t.Errorf("after the console left: %v, want %v", d, RecordCheckInterval)
	}
}

// The wakes of a live holder are counted, not timed: every look of the
// timekeeper reads the service's clock, so a clock that counts its calls
// counts the looks. A quiet lead with only the recorder is not looked at
// between two of its checks; a console beside it brings back the poll of the
// facts, and when the console leaves, the holder is quiet again.
func TestRecordWakesAreCounted(t *testing.T) {
	var calls atomic.Int64
	e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.Now = func() time.Time { calls.Add(1); return time.Now() }
		}
	})
	waitScreen(t, e.sess, "READY")
	rec, _ := recordOn(t, e.srv)
	rec.waitSnapshots(1)
	rec.waitChecks(1)
	// window counts the looks over one second, after the timer that was set
	// before it has run out.
	window := func() int64 {
		time.Sleep(300 * time.Millisecond)
		n := calls.Load()
		time.Sleep(time.Second)
		return calls.Load() - n
	}
	if n := window(); n != 0 {
		t.Errorf("with only the recorder: %d looks in a second, want none", n)
	}

	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	if n := window(); n < 10 {
		t.Errorf("with a console attached: %d looks in a second at a PollInterval of %v", n, e.cfg.PollInterval)
	}
	v.detach()
	v.waitEnd()
	poll(t, func() string { return "the console to leave" }, func() bool {
		_, n := viewerNow(e.srv)
		return n == 1
	})
	if n := window(); n != 0 {
		t.Errorf("after the console left: %d looks in a second, want none", n)
	}
	rec.noProblems()
}

// A recorder that never reads holds up neither the lead nor a writer: the
// agent gets its input and the writer sees the answer while the recorder's
// sender is caught in its first write, and the recorder is dropped as
// stalled after the stall time.
func TestRecordNeverReadingIsStalledOut(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo", func(o *envOpts) {
		o.cfg = func(c *Config) { c.Stall = 3 * time.Second; c.FlushWait = 20 * time.Second }
	})
	waitScreen(t, e.sess, "READY")
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	silentRecorder(t, e.srv)
	w.input("ab")
	waitRX(t, e.sess, "ab")
	w.waitText("RX:6162")
	if len(recorders(e.srv)) != 1 || e.count(cntStalled) != 0 {
		t.Fatal("the recorder was dropped before the writer was served: the test went too slowly to show the order")
	}
	e.waitCount(cntStalled, 1)
	e.waitEvent("the recorder dropped as stalled", recorderLeft("stalled"))
	if n := len(recorders(e.srv)); n != 0 {
		t.Fatalf("%d recorders after the stall", n)
	}
	w.input("c")
	waitRX(t, e.sess, "abc")
	w.noProblems()
}

// A recorder that never reads under a flood of output is dropped as too slow
// when its queue overflows, and the output loop goes on.
func TestRecordNeverReadingIsDroppedAsTooSlow(t *testing.T) {
	e := newEnv(t, "raw; say READY; flood 0 0 1", func(o *envOpts) {
		o.cfg = func(c *Config) { c.Stall = time.Hour; c.FlushWait = 20 * time.Second; c.QueueBytes = smallQueue }
	})
	waitPosition(t, e.sess, 1000)
	silentRecorder(t, e.srv)
	e.waitCount(cntTooSlow, 1)
	e.waitEvent("the recorder dropped as too slow", recorderLeft("too-slow"))
	// The output loop goes on after the drop: read the position now and wait
	// for it to advance, never compare at once.
	waitPosition(t, e.sess, position(e.sess)+1)
	if n := len(recorders(e.srv)); n != 0 {
		t.Fatalf("%d recorders after the overflow", n)
	}
}

// At the end of the session a recorder that never reads is closed after
// FlushWait like any client, and does not hold the end beyond it; a viewer
// gets its Exit as ever.
func TestRecordNeverReadingDoesNotHoldTheStop(t *testing.T) {
	const flushWait = 300 * time.Millisecond
	e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) { c.Stall = time.Hour; c.FlushWait = flushWait }
	})
	waitScreen(t, e.sess, "READY")
	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	silentRecorder(t, e.srv)
	if len(recorders(e.srv)) != 1 {
		t.Fatal("no recorder")
	}
	e.sess.Stop()
	waitDone(t, e.sess)
	over := time.Now()
	select {
	case err := <-e.served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("the recorder holds the end of the service")
	}
	// The end gives up on clients after FlushWait and one second more; a
	// recorder that is closed at FlushWait ends well before that.
	if took := time.Since(over); took >= flushWait+700*time.Millisecond {
		t.Errorf("the end of the service took %v with a FlushWait of %v", took, flushWait)
	}
	v.waitEnd()
	v.mu.Lock()
	if v.exit == nil {
		t.Error("the viewer got no Exit")
	}
	v.mu.Unlock()
	e.waitEvent("the recorder's end", recorderLeft("session-over"))
}

// A recorder that reads gets the State and then the Exit record at the end of
// the session, and its connection is closed.
func TestRecordGetsTheExitFrame(t *testing.T) {
	e := newEnv(t, "raw; say HELLO; echo 1; say BYE; exit 3")
	waitScreen(t, e.sess, "HELLO")
	rec, _ := recordOn(t, e.srv)
	rec.waitSnapshots(1)
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	w.input("x")
	rec.waitFor("the exit", func() bool { return rec.exit != nil })
	if err := rec.waitEnd(); err == nil {
		t.Error("the recorder's stream did not end")
	}
	rec.noProblems()
	rec.mu.Lock()
	x, frames := *rec.exit, rec.frames
	rec.mu.Unlock()
	if frames[len(frames)-1] != wire.TypeExit || frames[len(frames)-2] != wire.TypeState {
		t.Errorf("the last frames are %q", frames[len(frames)-2:])
	}
	if x.ExitStatus == nil || *x.ExitStatus != 3 || x.Facts.TUIExited != wire.FactYes {
		t.Errorf("exit %+v", x)
	}
	select {
	case err := <-e.served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("Serve did not return")
	}
	e.waitEvent("the recorder's end", recorderLeft("session-over"))
}

// A drain names desk connections, and the recorder has none: a drain that
// takes out a bound viewer leaves the recorder attached and streaming. The
// bound viewer attaches beside the recorder, so the slot was free.
func TestRecordDrainLeavesItAlone(t *testing.T) {
	m := newManaged(t)
	rec, _ := recordOn(t, m.e.srv)
	rec.waitSnapshots(1)
	rec.waitChecks(1)
	b := m.bindFor(deskHash("record B"))
	pb := m.attachBound(m.issue(b.DeskConn), b)
	m.mustReceipt(m.drain(1, b.DeskConn), 1, 1, 0)
	mustEnd(t, pb)
	waitClosed(t, pb.done, "the end of the drained viewer's connection")
	rs := recorders(m.e.srv)
	if len(rs) != 1 {
		t.Fatalf("%d recorders after the drain", len(rs))
	}
	if v, n := viewerNow(m.e.srv); v != nil || n != 1 {
		t.Fatalf("after the drain: viewer %v, %d clients", v != nil, n)
	}
	// It still streams: a check that is due reaches it.
	s := m.e.srv
	s.mu.Lock()
	removed := rs[0].removed
	rs[0].nextCheck = time.Time{}
	s.mu.Unlock()
	if removed {
		t.Fatal("the drain took the recorder out")
	}
	s.kickKeeper()
	rec.waitChecks(2)
	rec.mu.Lock()
	end := rec.end
	rec.mu.Unlock()
	if end != nil {
		t.Fatalf("the recorder's stream ended: %v", end)
	}
	running(t, m.e)
}

// There is at most one recorder: a second Record takes the first out with the
// reason replaced and closes its connection. After the end of the session
// Record refuses.
func TestRecordReplacesTheOldOneAndRefusesAfterTheEnd(t *testing.T) {
	e := newEnv(t, "raw; say READY; echo 1; exit 0")
	waitScreen(t, e.sess, "READY")
	first, _ := recordOn(t, e.srv)
	first.waitSnapshots(1)
	second, _ := recordOn(t, e.srv)
	second.waitSnapshots(1)
	first.waitEnd()
	e.waitEvent("the first recorder replaced", recorderLeft("replaced"))
	rs := recorders(e.srv)
	if len(rs) != 1 {
		t.Fatalf("%d recorders", len(rs))
	}
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	w.input("x")
	second.waitFor("the exit", func() bool { return second.exit != nil })
	select {
	case err := <-e.served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(patience):
		t.Fatal("Serve did not return")
	}
	hub, mine := net.Pipe()
	defer mine.Close()
	defer hub.Close()
	if err := e.srv.Record(hub); !errors.Is(err, ErrRecordClosed) {
		t.Fatalf("Record after the end: %v, want ErrRecordClosed", err)
	}
	if err := e.srv.Record(nil); err == nil {
		t.Fatal("Record took no connection")
	}
}
