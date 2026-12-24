//go:build linux

package serve

import (
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
)

// A still picture is the screen a viewer gets when the lead's output has stood
// inside a sequence for SnapshotStill: it is shown and not followed. The first
// tests drive the hub by hand, the last one goes over the socket.

const (
	screenFrames = "snapshot modes size state role"
	waitFrame    = "notice:snapshot-waiting"
	resyncFrame  = "notice:resync"
)

// take empties c's queue and returns its frames in order, by type and with the
// reason of a notice. The snapshot stays unsent until sent.
func (r *hubRig) take(c *client) (names string, items []item) {
	r.t.Helper()
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	items = c.q
	c.q, c.qBytes = nil, 0
	var out []string
	for _, it := range items {
		name := map[byte]string{
			wire.TypeSnapshot: "snapshot", wire.TypeModes: "modes", wire.TypeSize: "size", wire.TypeState: "state",
			wire.TypeRole: "role", wire.TypeCheck: "check", wire.TypeOutput: "output",
		}[it.typ]
		if it.typ == wire.TypeNotice {
			n, err := wire.DecodeNotice(it.data)
			if err != nil {
				r.t.Fatal(err)
			}
			name = "notice:" + string(n.Reason)
		}
		out = append(out, name)
	}
	return strings.Join(out, " "), items
}

// wants fails the test unless c's queue holds exactly these frames, and
// returns them.
func (r *hubRig) wants(c *client, when, want string) []item {
	r.t.Helper()
	got, items := r.take(c)
	if got != want {
		r.t.Fatalf("%s: the client got [%s], want [%s]", when, got, want)
	}
	return items
}

// sent is what the sender does when it has written a snapshot out.
func (r *hubRig) sent(c *client) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	c.snapUnsent = false
}

// after moves the clock and looks at the point end.
func (r *hubRig) after(d time.Duration, end uint64) {
	r.clock.advance(d)
	r.point(end)
}

// shows checks that the snapshot item is for position end and restores to the
// pane's screen.
func (r *hubRig) shows(it item, end uint64) {
	r.t.Helper()
	if it.typ != wire.TypeSnapshot || it.pos != end {
		r.t.Fatalf("a frame of type %q for position %d, want a snapshot for %d", it.typ, it.pos, end)
	}
	p := sessionpane.New(80, 24, sessionpane.Options{})
	defer p.Close()
	if err := p.Restore(it.data); err != nil {
		r.t.Fatal(err)
	}
	if p.Digest() != r.p.Digest() {
		r.t.Fatalf("the picture shows %q, the holder has %q", paneText(p), paneText(r.p))
	}
}

func (r *hubRig) counts(want map[string]uint64) {
	r.t.Helper()
	got := r.s.sess.Counters()
	for name, n := range want {
		if got[name] != n {
			r.t.Errorf("counter %s is %d, want %d", name, got[name], n)
		}
	}
}

// waitsStill is whether c waits for a snapshot point and does not stream.
func (r *hubRig) waitsStill(c *client) bool {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return c.wantSnap && !c.streaming && !c.removed
}

func TestStillPictureTime(t *testing.T) {
	const ms = time.Millisecond
	t.Run("inside a sequence", func(t *testing.T) {
		r := newHubRig(t)
		r.p.Write([]byte("HELLO\x1b]0;half"))
		c := r.client()
		r.point(100)
		r.wants(c, "at once", "")
		r.after(DefaultSnapshotNotice, 100)
		r.wants(c, "after the notice's time", waitFrame)
		r.after(DefaultSnapshotStill-DefaultSnapshotNotice-ms, 100)
		r.wants(c, "a millisecond before the time", "")
		r.after(ms, 100)
		r.shows(r.wants(c, "at the time", screenFrames)[0], 100)

		// None of what follows reaches the client: output, a size, a mode.
		r.p.Write([]byte("lf\amore\x1b[?1000h\x1b]0;again"))
		r.p.Resize(60, 20)
		for i := range 5 {
			r.after(time.Hour, uint64(101+i))
			r.wants(c, "before the picture is written out", "")
		}
		r.sent(c)
		r.p.Write([]byte("lf\amore\x1b[?1000l\x1b]0;again"))
		r.p.Resize(70, 22)
		for i := range 5 {
			r.after(time.Hour, uint64(201+i))
			r.wants(c, "after the picture was written out", "")
		}
		if !r.waitsStill(c) {
			t.Error("the client does not wait for a snapshot any more")
		}
		r.counts(map[string]uint64{cntStillPictures: 1, cntSnapshotsTaken: 0, cntSnapshotErrors: 0, cntResyncs: 0, cntChecks: 0})
	})

	t.Run("both due at one point", func(t *testing.T) {
		r := newHubRig(t)
		r.p.Write([]byte("HELLO\x1b[3"))
		c := r.client()
		r.after(time.Minute, 100)
		r.wants(c, "after a minute", waitFrame+" "+screenFrames)
	})

	t.Run("at ground in a synchronized frame", func(t *testing.T) {
		r := newHubRig(t, func(c *Config) { c.SnapshotHold = time.Hour })
		r.p.Write([]byte("\x1b[?2026hframe"))
		c := r.client()
		r.point(100)
		r.after(DefaultSnapshotStill, 100)
		r.wants(c, "in the hold", waitFrame)
		r.after(30*time.Minute, 100)
		r.wants(c, "late in the hold", "")
		r.counts(map[string]uint64{cntStillPictures: 0, cntSnapshotsTaken: 0})
	})

	for name, bad := range map[string]struct {
		size int
		err  error
	}{
		"a picture that failed":        {0, errors.New("no picture")},
		"a picture over the frame cap": {wire.MaxSnapshotData + 1, nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := newHubRig(t)
			r.p.Write([]byte("HELLO\x1b]0;half"))
			c := r.client()
			r.s.mu.Lock()
			r.s.stillLocked(c, 100, make([]byte, bad.size), bad.err)
			r.s.mu.Unlock()
			r.wants(c, "at the failure", "")
			r.after(DefaultSnapshotNotice, 100)
			r.wants(c, "after the failure", waitFrame)
			r.after(time.Hour, 100)
			r.wants(c, "long after the failure", "")
			if !r.waitsStill(c) {
				t.Fatal("the client does not wait any more")
			}
			r.counts(map[string]uint64{cntSnapshotErrors: 1, cntStillPictures: 0})
			r.p.Write([]byte("\a"))
			r.point(101)
			r.shows(r.wants(c, "at the quiet point", screenFrames+" check")[0], 101)
		})
	}
}

func TestStillPictureThenSnapshot(t *testing.T) {
	r := newHubRig(t, func(c *Config) { c.QueueBytes = 1000 })
	r.p.Write([]byte("HELLO\x1b]0;half"))
	c := r.client()
	r.after(DefaultSnapshotStill, 100)
	r.wants(c, "at the time", waitFrame+" "+screenFrames)

	r.p.Write([]byte("\a\x1b[2;3Hon it goes"))
	r.point(110)
	r.after(time.Minute, 110)
	r.wants(c, "at a quiet point before the picture is written out", "")
	r.sent(c)
	r.point(110)
	r.shows(r.wants(c, "at a quiet point", resyncFrame+" "+screenFrames+" check")[1], 110)
	if !r.streaming(c) {
		t.Fatal("the client does not stream")
	}
	r.counts(map[string]uint64{cntStillPictures: 1, cntSnapshotsTaken: 1, cntResyncs: 0, cntChecks: 1})

	// The checks go on, and the still picture was no overflow: the first one
	// resyncs the client.
	r.sent(c)
	r.after(DefaultCheckInterval, 110)
	r.wants(c, "an interval later", "check")
	r.overflow(c, 110)
	r.wants(c, "at the first overflow", resyncFrame)
	if !r.waitsStill(c) {
		t.Error("the first overflow removed the client")
	}
	r.counts(map[string]uint64{cntResyncs: 1, cntTooSlow: 0})
}

// overflow gives c more output than its queue takes.
func (r *hubRig) overflow(c *client, pos uint64) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	r.s.pushOutputLocked(c, pos, make([]byte, r.s.cfg.QueueBytes+1))
}

func TestStillPictureOncePerWait(t *testing.T) {
	r := newHubRig(t, func(c *Config) { c.QueueBytes = 1000 })
	r.p.Write([]byte("HELLO\x1b]0;half"))
	c := r.client()
	r.after(DefaultSnapshotStill, 100)
	r.wants(c, "in the first wait", waitFrame+" "+screenFrames)
	r.sent(c)
	r.p.Write([]byte("\a"))
	r.point(101)
	r.wants(c, "at the quiet point", resyncFrame+" "+screenFrames+" check")
	r.sent(c)

	r.p.Write([]byte("AGAIN\x1b[1;"))
	r.overflow(c, 101)
	r.wants(c, "at the overflow", resyncFrame)
	r.after(DefaultSnapshotStill-time.Millisecond, 110)
	r.wants(c, "before the time of the second wait", waitFrame)
	r.after(time.Millisecond, 110)
	r.shows(r.wants(c, "at the time of the second wait", screenFrames)[0], 110)
	r.sent(c)
	r.after(time.Hour, 110)
	r.wants(c, "an hour later", "")
	r.counts(map[string]uint64{cntStillPictures: 2, cntSnapshotsTaken: 1, cntResyncs: 1, cntTooSlow: 0})
}

func TestStillPictureReaders(t *testing.T) {
	r := newHubRig(t)
	r.p.Write([]byte("HELLO\x1b]0;half"))
	viewer, writer, recorder := r.client(), r.client(), r.recorder()
	r.s.mu.Lock()
	writer.role, r.s.writer = wire.RoleWriter, writer
	r.s.mu.Unlock()

	r.after(time.Hour, 100)
	r.wants(viewer, "the viewer", waitFrame+" "+screenFrames)
	r.wants(writer, "the writer", waitFrame)
	r.wants(recorder, "the recorder", waitFrame)
	r.after(time.Hour, 100)
	r.wants(writer, "the writer later", "")
	r.wants(recorder, "the recorder later", "")

	// A writer that was released waits on as the viewer. Its input is refused
	// now, and the Role frame says so.
	r.s.mu.Lock()
	released := r.s.releaseWriterLocked("")
	r.s.mu.Unlock()
	if !released {
		t.Fatal("no writer was released")
	}
	r.point(100)
	items := r.wants(writer, "the released writer", screenFrames)
	r.shows(items[0], 100)
	if ri, err := wire.DecodeRole(items[4].data); err != nil || ri.Role != wire.RoleViewer || ri.WriterPID != 0 {
		t.Errorf("the released writer's role is %+v (%v)", ri, err)
	}
	r.wants(recorder, "the recorder at the end", "")
	r.counts(map[string]uint64{cntStillPictures: 2, cntSnapshotsTaken: 0})
}

func TestStillPictureOverTheSocket(t *testing.T) {
	const check = 20 * time.Millisecond
	// A viewer attaches while the lead's output stands inside a string, and
	// gets the still picture. A byte of input lets the lead go on.
	open := func(t *testing.T, then string) (*env, *tclient) {
		t.Helper()
		e := newEnv(t, "raw; say READY; print "+hex.EncodeToString([]byte("\x1b]0;ti"))+"; echo 1; "+then, func(o *envOpts) {
			o.cfg = func(c *Config) {
				c.SnapshotNotice, c.SnapshotStill, c.CheckInterval = 50*time.Millisecond, 200*time.Millisecond, check
			}
		})
		waitScreen(t, e.sess, "READY")
		poll(t, func() string { return "the parser to be inside the string" }, func() bool {
			var q bool
			e.sess.Screen(func(p *sessionpane.Pane, _ uint64) { q = p.Quiescent() })
			return !q
		})
		v := e.attach(wire.RoleViewer)
		v.waitSnapshots(1)
		if got := v.text(); !strings.Contains(got, "READY") {
			t.Fatalf("the picture shows %q", got)
		}
		return e, v
	}
	goOn := func(t *testing.T, e *env) {
		t.Helper()
		if h := e.sess.Input([]byte("x")); h.Err != nil || h.Written != 1 {
			t.Fatalf("input: %+v", h)
		}
	}
	// after is the frames from the still picture on.
	after := func(v *tclient) string {
		v.mu.Lock()
		defer v.mu.Unlock()
		_, rest, _ := strings.Cut(string(v.frames), string(rune(wire.TypeSnapshot)))
		return rest
	}
	shown := string([]byte{wire.TypeModes, wire.TypeSize, wire.TypeState, wire.TypeRole})

	t.Run("goes on", func(t *testing.T) {
		e, v := open(t, "print 07; say DONE; wait")
		time.Sleep(10 * check) // a wrong check would come by now
		if got := after(v); got != shown {
			t.Fatalf("the frames after the picture are %q, want %q", got, shown)
		}
		goOn(t, e)
		v.waitNotice(wire.ReasonResync)
		v.waitSnapshots(2)
		v.waitChecks(3)
		if got := after(v); !strings.HasPrefix(got, shown+string([]byte{wire.TypeNotice, wire.TypeSnapshot})) {
			t.Errorf("the frames after the picture are %q, want %q, the notice and a snapshot", got, shown)
		}
		waitScreen(t, e.sess, "DONE")
		v.waitText("DONE")
		waitQuiet(t, e.sess)
		e.inSync(v)
		if e.count(cntStillPictures) != 1 || e.count(cntSnapshotsTaken) != 1 || e.count(cntResyncs) != 0 {
			t.Errorf("still pictures %d, snapshots %d, resyncs %d", e.count(cntStillPictures), e.count(cntSnapshotsTaken), e.count(cntResyncs))
		}
	})

	t.Run("the lead exits", func(t *testing.T) {
		e, v := open(t, "exit 3")
		goOn(t, e)
		_ = v.waitEnd()
		v.noProblems()
		if got, want := after(v), shown+string([]byte{wire.TypeState, wire.TypeExit}); got != want {
			t.Errorf("the frames after the picture are %q, want %q", got, want)
		}
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.exit == nil || v.exit.ExitStatus == nil || *v.exit.ExitStatus != 3 {
			t.Errorf("the exit record is %+v", v.exit)
		}
	})
}
