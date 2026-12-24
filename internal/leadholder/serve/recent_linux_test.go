//go:build linux

package serve

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/peercred"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The recent rows that a holder's pane keeps go to a viewer in a History frame
// right after each snapshot and each still picture. The tests over a socket
// use the fake agent; the others drive the hub by hand.

// recentFrames is what a viewer gets of a screen with recent rows.
const recentFrames = "snapshot history modes size state role"

// recentRig is newHubRig with a pane of its own that keeps rows recent rows.
func recentRig(t *testing.T, cols, lines, rows int, mods ...func(*Config)) *hubRig {
	t.Helper()
	r := newHubRig(t, mods...)
	p := sessionpane.New(cols, lines, sessionpane.Options{RecentRows: rows})
	t.Cleanup(p.Close)
	r.p, r.s.pane = p, p
	r.s.facts, _ = wireFacts(session.Facts{}) // else no State frame encodes, and a sender ends at it
	return r
}

// scrollLines writes the numbered lines from to to-1 to the rig's pane.
func (r *hubRig) scrollLines(from, to int) {
	for i := from; i < to; i++ {
		r.p.Write(fmt.Appendf(nil, "line %d\r\n", i))
	}
}

// wantFrames is wants for a queue that may hold a History.
func (r *hubRig) wantFrames(c *client, when, want string) []item {
	r.t.Helper()
	_, items := r.take(c)
	var names []string
	for _, it := range items {
		name := wire.TypeName(it.typ)
		if it.typ == wire.TypeNotice {
			n, err := wire.DecodeNotice(it.data)
			if err != nil {
				r.t.Fatal(err)
			}
			name += ":" + string(n.Reason)
		}
		names = append(names, name)
	}
	if got := strings.Join(names, " "); got != want {
		r.t.Fatalf("%s: the client got [%s], want [%s]", when, got, want)
	}
	return items
}

// unsent is c's snapUnsent and the length of its queue.
func (r *hubRig) unsent(c *client) (bool, int) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	return c.snapUnsent, len(c.q)
}

// startSender runs c's sender on one end of a net.Pipe, whose writes wait for
// the reader, and returns the other end. The cleanup ends the sender.
func (r *hubRig) startSender(c *client) net.Conn {
	hub, mine := net.Pipe()
	_ = mine.SetDeadline(time.Now().Add(patience))
	c.conn, c.done = hub, make(chan struct{})
	go c.sender()
	r.t.Cleanup(func() {
		mine.Close()
		r.s.mu.Lock()
		r.s.removeLocked(c, "test-over", "", "", "")
		r.s.mu.Unlock()
		waitClosed(r.t, c.done, "the end of the sender")
	})
	return mine
}

// nextFrame reads one frame and fails unless it is of type typ.
func nextFrame(t *testing.T, rd *wire.Reader, typ byte) wire.Frame {
	t.Helper()
	f, err := rd.Next()
	if err != nil || f.Type != typ {
		t.Fatalf("read a %s, %v; want a %s", wire.TypeName(f.Type), err, wire.TypeName(typ))
	}
	return f
}

// historyOf encodes the item as the sender does and decodes the payload.
func historyOf(t *testing.T, it item) wire.History {
	t.Helper()
	p, err := it.payload()
	if err != nil {
		t.Fatal(err)
	}
	h, err := wire.DecodeHistory(p)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// sameRecent fails the test unless h is all of the rows in want, at pos.
func sameRecent(t *testing.T, h wire.History, pos uint64, want sessionpane.Recent) {
	t.Helper()
	if h.Position != pos || h.Oldest != want.Oldest || h.Approximate != want.Approximate || len(h.Entries) != len(want.Entries) {
		t.Fatalf("history of position %d, oldest %d, approximate %v, %d entries; want %d, %d, %v, %d", h.Position, h.Oldest,
			h.Approximate, len(h.Entries), pos, want.Oldest, want.Approximate, len(want.Entries))
	}
	for i, e := range want.Entries {
		if !bytes.Equal(h.Entries[i].Row, e.Row) || int(h.Entries[i].Omitted) != e.Omitted {
			t.Fatalf("entry %d of the history differs", i)
		}
	}
}

// keepRecent makes the session of a newEnv keep rows recent rows.
func keepRecent(rows int) func(*envOpts) {
	return func(o *envOpts) { o.session = func(c *session.Config) { c.RecentRows = rows } }
}

// sessionRecent is the rows that the session's pane keeps now.
func sessionRecent(s *session.Session) (r sessionpane.Recent, pos uint64) {
	s.Screen(func(p *sessionpane.Pane, at uint64) { r, pos = p.Recent(), at })
	return r, pos
}

func TestRecentHistoryFollowsSnapshot(t *testing.T) {
	const ring = 50
	e := newEnv(t, "raw; flood 100000 0 1", keepRecent(ring), func(o *envOpts) {
		o.cfg = func(c *Config) { c.CheckInterval = 50 * time.Millisecond }
	})
	waitPosition(t, e.sess, 64*(30+2*ring)) // lines of 64 bytes on 30 rows
	v := e.attach(wire.RoleViewer)
	v.waitSnapshots(1)
	v.waitFor("output after the snapshot", func() bool { return v.outBytes > 0 })
	v.waitChecks(3)

	v.mu.Lock()
	frames, histories := string(v.frames), slices.Clone(v.histories)
	v.mu.Unlock()
	if !strings.Contains(frames, string([]byte{wire.TypeSnapshot, wire.TypeHistory, wire.TypeModes})) ||
		strings.Count(frames, string(rune(wire.TypeSnapshot))) != 1 || len(histories) != 1 {
		t.Fatalf("the frames are %q, want one snapshot and one history right after it", frames)
	}
	// The lead wrote on since: the same output up to the position gives the
	// rows of that moment.
	h := histories[0]
	ref := sessionpane.New(100, 30, sessionpane.Options{RecentRows: ring})
	defer ref.Close()
	ref.Write(fakeagent.FloodBytes(1, int(h.Position)))
	want := ref.Recent()
	if len(want.Entries) != ring || want.Oldest == 0 {
		t.Fatalf("the lead scrolled too few rows: %d kept from %d on", len(want.Entries), want.Oldest)
	}
	sameRecent(t, h, h.Position, want)
}

func TestRecentHistoryNone(t *testing.T) {
	for name, tc := range map[string]struct {
		script string
		ring   int
	}{
		"no ring":                   {"raw; flood 0 12800 1; say READY; wait", 0},
		"nothing scrolled":          {"raw; say READY; wait", 50},
		"the alternate screen only": {"raw; mode alt; flood 0 12800 1; say READY; wait", 50},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, tc.script, keepRecent(tc.ring))
			waitScreen(t, e.sess, "READY")
			v := e.attach(wire.RoleViewer)
			v.waitChecks(1)
			v.mu.Lock()
			defer v.mu.Unlock()
			want := string([]byte{wire.TypeWelcome, wire.TypeSnapshot, wire.TypeModes, wire.TypeSize, wire.TypeState, wire.TypeRole, wire.TypeCheck})
			if got := string(v.frames); !strings.HasPrefix(got, want) || strings.ContainsRune(got, rune(wire.TypeHistory)) {
				t.Errorf("the frames are %q, want %q and no history", got, want)
			}
		})
	}
}

func TestRecentHistoryReaders(t *testing.T) {
	t.Run("attached", func(t *testing.T) {
		e := newEnv(t, "raw; flood 0 12800 1; say READY; wait", keepRecent(50))
		waitScreen(t, e.sess, "READY")
		waitQuiet(t, e.sess)
		rec, _ := recordOn(t, e.srv)
		w := e.attach(wire.RoleWriter)
		w.waitChecks(1)
		v := e.attach(wire.RoleViewer)
		v.waitChecks(1)
		rec.waitChecks(1)
		for name, c := range map[string]struct {
			c    *tclient
			want int
		}{"viewer": {v, 1}, "writer": {w, 0}, "recorder": {rec, 0}} {
			c.c.mu.Lock()
			if n := len(c.c.histories); n != c.want {
				t.Errorf("the %s got %d histories, want %d", name, n, c.want)
			}
			c.c.mu.Unlock()
		}
		want, pos := sessionRecent(e.sess)
		v.mu.Lock()
		defer v.mu.Unlock()
		if len(want.Entries) != 50 || len(v.histories) != 1 {
			t.Fatalf("the ring has %d rows, the viewer %d histories", len(want.Entries), len(v.histories))
		}
		sameRecent(t, v.histories[0], pos, want)
	})
	t.Run("at one point", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10)
		r.scrollLines(0, 40)
		viewer, writer, recorder := r.client(), r.client(), r.recorder()
		r.s.mu.Lock()
		writer.role, r.s.writer = wire.RoleWriter, writer
		r.s.mu.Unlock()
		r.point(100)
		sameRecent(t, historyOf(t, r.wantFrames(viewer, "the viewer", recentFrames+" check")[1]), 100, r.p.Recent())
		r.wantFrames(writer, "the writer", screenFrames+" check")
		r.wantFrames(recorder, "the recorder", screenFrames+" check")
	})
}

func TestRecentHistoryAfterResync(t *testing.T) {
	r := recentRig(t, 80, 24, 10, func(c *Config) { c.QueueBytes = 1000 })
	r.scrollLines(0, 40)
	c := r.client()
	r.point(100)
	r.s.mu.Lock()
	if len(c.q) < 2 || c.q[1].typ != wire.TypeHistory {
		t.Fatalf("%d frames queued and no history behind the snapshot", len(c.q))
	}
	c.q, c.snapUnsent = c.q[1:], false // the sender wrote the snapshot
	r.s.mu.Unlock()
	before := r.p.Recent()

	r.overflow(c, 100)
	r.wantFrames(c, "at the overflow", resyncFrame)
	r.scrollLines(40, 45)
	r.point(150)
	items := r.wantFrames(c, "at the next point", recentFrames+" check")
	r.shows(items[0], 150)
	h := historyOf(t, items[1])
	sameRecent(t, h, 150, r.p.Recent())
	if h.Oldest != before.Oldest+5 {
		t.Errorf("the oldest row is %d, want 5 after %d", h.Oldest, before.Oldest)
	}
	r.counts(map[string]uint64{cntResyncs: 1, cntTooSlow: 0, cntSnapshotsTaken: 2})
}

// wideRows writes n rows of 500 cells, each cell with a style of its own.
func (r *hubRig) wideRows(n int) {
	var b []byte
	for i := range n {
		for x := range 500 {
			b = fmt.Appendf(b, "\x1b[38;2;%d;%d;%dmx", x%256, x/256, i%256)
		}
		b = append(b, "\r\n"...)
	}
	r.p.Write(b)
}

func TestRecentHistoryFits(t *testing.T) {
	r := recentRig(t, 500, 24, 1000)
	r.wideRows(700)
	recent := r.p.Recent()
	size := 0
	for _, e := range recent.Entries {
		size += len(e.Row)
	}
	if size <= wire.MaxHistoryPayload {
		t.Fatalf("the rows are %d bytes, not over the cap: this test needs more of them", size)
	}
	c := r.client()
	r.point(100)
	it := r.wantFrames(c, "at the point", recentFrames+" check")[1]
	p, err := it.payload()
	if err != nil || len(p) > wire.MaxHistoryPayload {
		t.Fatalf("a payload of %d bytes, %v", len(p), err)
	}
	h := historyOf(t, it)
	dropped := len(recent.Entries) - len(h.Entries)
	if dropped <= 0 || len(h.Entries) == 0 || h.Oldest != recent.Oldest+uint64(dropped) {
		t.Fatalf("%d of %d rows from %d on, the ring starts at %d", len(h.Entries), len(recent.Entries), h.Oldest, recent.Oldest)
	}
	// The rest is the ring's newest rows, and one more would not have fitted.
	recent.Oldest = h.Oldest
	next := recent.Entries[dropped-1].Row
	recent.Entries = recent.Entries[dropped:]
	sameRecent(t, h, 100, recent)
	if len(p)+len(next)+3 <= wire.MaxHistoryPayload {
		t.Errorf("a payload of %d bytes has room for the row before it, of %d", len(p), len(next))
	}
}

func TestRecentHistoryCostsNoQueue(t *testing.T) {
	const bound = 4000
	r := recentRig(t, 500, 24, 1000, func(c *Config) { c.QueueBytes = bound })
	r.wideRows(100)
	c := r.client()
	r.point(100)

	r.s.mu.Lock()
	small, large := 0, 0
	for _, it := range c.q {
		if it.typ == wire.TypeHistory {
			large = int(it.hist.Rows())
		} else if it.typ != wire.TypeSnapshot {
			small += len(it.data)
		}
	}
	counted := c.qBytes
	// Exactly what is left of the bound.
	r.s.pushOutputLocked(c, 100, make([]byte, bound-small-posLen))
	full, streams := c.qBytes, c.streaming
	r.s.mu.Unlock()
	if large < 70 || counted != small {
		t.Fatalf("with a history of %d rows the queue counts %d bytes, want the %d of the small frames", large, counted, small)
	}
	if full != bound || !streams {
		t.Fatalf("the queue took output up to %d bytes and streams %v; want %d and true", full, streams, bound)
	}
	r.sent(c)
	r.s.mu.Lock()
	r.s.pushOutputLocked(c, 100+uint64(bound-small-posLen), []byte("x"))
	r.s.mu.Unlock()
	r.wantFrames(c, "a byte over the bound", resyncFrame)
	if !r.waitsStill(c) {
		t.Error("the client does not wait for a new snapshot")
	}
}

func TestRecentHistoryEncodeErrorKeepsTheView(t *testing.T) {
	for name, last := range map[string]bool{"after a snapshot": false, "the last of a still picture": true} {
		t.Run(name, func(t *testing.T) {
			r := recentRig(t, 80, 24, 10)
			c := r.client()
			note, _ := r.s.notice(wire.ReasonResync, "the frame behind it")
			bad := &wire.History{Entries: []wire.HistoryEntry{{}}}
			if _, err := wire.EncodeHistory(*bad); !errors.Is(err, wire.ErrInvalid) {
				t.Fatalf("the history encodes: %v", err)
			}
			r.s.mu.Lock()
			c.snapUnsent = true
			r.s.pushLocked(c, item{typ: wire.TypeHistory, hist: bad, last: last}, true)
			r.s.pushLocked(c, note, true)
			r.s.pushLocked(c, note, true)
			r.s.mu.Unlock()
			rd := wire.NewReader(r.startSender(c), wire.ToClient)
			nextFrame(t, rd, wire.TypeNotice)
			if unsent, _ := r.unsent(c); unsent == last {
				t.Errorf("snapUnsent is %v after a dropped history with last %v", unsent, last)
			}
			nextFrame(t, rd, wire.TypeNotice)
			if !r.waitsStill(c) {
				t.Error("the client was removed")
			}
			r.counts(map[string]uint64{cntSnapshotErrors: 1})
		})
	}
}

func TestRecentHistoryStillPicture(t *testing.T) {
	// waiting takes the notice away, so that the next point at the time of the
	// still picture gives the picture alone.
	const rest = DefaultSnapshotStill - DefaultSnapshotNotice
	waiting := func(r *hubRig, cs ...*client) {
		r.t.Helper()
		r.after(DefaultSnapshotNotice, 100)
		for _, c := range cs {
			r.wantFrames(c, "at the notice's time", waitFrame)
		}
	}

	t.Run("frames", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10)
		r.scrollLines(0, 40)
		r.p.Write([]byte("\x1b]0;half"))
		c := r.client()
		waiting(r, c)
		r.after(rest, 100)
		items := r.wantFrames(c, "at the still picture's time", recentFrames)
		r.shows(items[0], 100)
		first := historyOf(t, items[1])
		sameRecent(t, first, 100, r.p.Recent())

		r.sent(c)
		r.p.Write([]byte("\a"))
		r.scrollLines(40, 41)
		r.point(120)
		items = r.wantFrames(c, "at the quiet point", resyncFrame+" "+recentFrames+" check")
		r.shows(items[1], 120)
		second := historyOf(t, items[2])
		sameRecent(t, second, 120, r.p.Recent())
		if second.Oldest != first.Oldest+1 {
			t.Errorf("the oldest row is %d, want one after %d", second.Oldest, first.Oldest)
		}
		r.counts(map[string]uint64{cntStillPictures: 1, cntSnapshotsTaken: 1})
	})

	t.Run("no rows", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10)
		r.p.Write([]byte("HELLO\x1b]0;half"))
		c := r.client()
		waiting(r, c)
		r.after(rest, 100)
		for i, it := range r.wantFrames(c, "at the still picture's time", screenFrames) {
			if it.last != (i == 0) {
				t.Errorf("last is %v on the %s", it.last, wire.TypeName(it.typ))
			}
		}
	})

	// inHistory reads the Snapshot and the first byte of the History, so that
	// the sender stands inside that frame, and returns a reader of the History
	// and what follows it.
	inHistory := func(t *testing.T, conn net.Conn) *wire.Reader {
		t.Helper()
		nextFrame(t, wire.NewReader(conn, wire.ToClient), wire.TypeSnapshot)
		b := make([]byte, 1)
		if _, err := io.ReadFull(conn, b); err != nil || b[0] != wire.TypeHistory {
			t.Fatalf("the frame after the snapshot is a %s, %v", wire.TypeName(b[0]), err)
		}
		return wire.NewReader(io.MultiReader(bytes.NewReader(b), conn), wire.ToClient)
	}
	screenRest := []byte{wire.TypeHistory, wire.TypeModes, wire.TypeSize, wire.TypeState, wire.TypeRole}

	t.Run("out together", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10)
		r.scrollLines(0, 40)
		r.p.Write([]byte("\x1b]0;half"))
		c := r.client()
		waiting(r, c)
		r.after(rest, 100)
		rd := inHistory(t, r.startSender(c))
		r.p.Write([]byte("\a"))
		_, queued := r.unsent(c)
		r.point(110)
		if unsent, n := r.unsent(c); !unsent || n != queued || !r.waitsStill(c) {
			t.Fatalf("inside the history: unsent %v, %d frames queued after %d", unsent, n, queued)
		}
		for _, typ := range screenRest {
			nextFrame(t, rd, typ)
		}
		poll(t, func() string { return "the picture to be out" }, func() bool { unsent, _ := r.unsent(c); return !unsent })
		r.point(110)
		for _, typ := range append([]byte{wire.TypeNotice, wire.TypeSnapshot}, screenRest...) {
			nextFrame(t, rd, typ)
		}
		nextFrame(t, rd, wire.TypeCheck)
	})

	t.Run("an ordinary snapshot", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10, func(c *Config) { c.QueueBytes = 1000 })
		r.scrollLines(0, 40)
		c := r.client()
		r.point(100)
		rd := inHistory(t, r.startSender(c))
		if unsent, _ := r.unsent(c); unsent {
			t.Fatal("the snapshot is unsent while its history is written")
		}
		// So an overflow now is a first one: a resync, not the end.
		r.overflow(c, 100)
		if !r.waitsStill(c) {
			t.Fatal("the first overflow inside the history removed the client")
		}
		r.counts(map[string]uint64{cntResyncs: 1, cntTooSlow: 0})
		// The new snapshot does not queue behind the rows, and the timekeeper
		// goes on looking for the point where it can be taken.
		r.point(110)
		if unsent, n := r.unsent(c); unsent || n != 1 || !r.waitsStill(c) {
			t.Fatalf("a quiet point inside the history: unsent %v, %d frames queued, want the notice alone", unsent, n)
		}
		if d := r.s.nextWake(); d > snapshotPoll {
			t.Errorf("the next look at the waiting client is in %v, want %v", d, snapshotPoll)
		}
		nextFrame(t, rd, wire.TypeHistory)
		nextFrame(t, rd, wire.TypeNotice)
		r.point(110)
		for _, typ := range append([]byte{wire.TypeSnapshot}, screenRest...) {
			nextFrame(t, rd, typ)
		}
		nextFrame(t, rd, wire.TypeCheck)
		r.counts(map[string]uint64{cntResyncs: 1, cntTooSlow: 0, cntSnapshotsTaken: 2})
	})

	t.Run("readers", func(t *testing.T) {
		r := recentRig(t, 80, 24, 10)
		r.scrollLines(0, 40)
		r.p.Write([]byte("\x1b]0;half"))
		viewer, writer, recorder := r.client(), r.client(), r.recorder()
		r.s.mu.Lock()
		writer.role, r.s.writer = wire.RoleWriter, writer
		r.s.mu.Unlock()
		waiting(r, viewer, writer, recorder)
		r.after(rest, 100)
		r.wantFrames(viewer, "the viewer", recentFrames)
		r.wantFrames(writer, "the writer", "")
		r.wantFrames(recorder, "the recorder", "")
		r.sent(viewer)
		r.p.Write([]byte("\a"))
		r.point(110)
		r.wantFrames(viewer, "the viewer at the quiet point", resyncFrame+" "+recentFrames+" check")
		r.wantFrames(writer, "the writer at the quiet point", screenFrames+" check")
		r.wantFrames(recorder, "the recorder at the quiet point", screenFrames+" check")
	})
}

// newManagedRecent is newManagedEcho with a session that keeps rows recent rows
// and an agent that scrolled more than that before it says READY.
func newManagedRecent(t *testing.T, rows int) *mrig {
	t.Helper()
	tr := newTree(t, testPeer())
	m := &mrig{t: t, tree: tr, peers: &testPeers{}}
	m.peers.set(func(f *peercred.Fake) { f.Cred = m.daemon() })
	cfg, spec := preStartConfig(t)
	m.rig = &rig{secret: cf01Secret(), binding: cf01Binding(), spec: spec, want: cfg.Launch, dnonce: []byte("AB0123456789AB0123456789AB012345")}
	m.rig.e = newEnv(t, "raw; flood 0 12800 1; say READY; echo", keepRecent(rows), func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.Launch, c.holderHello = cfg.Launch, cfg.holderHello
			c.LaunchAuth = &LaunchAuth{Binding: m.binding, Secret: append([]byte(nil), m.secret...), Nonce: &seqReader{next: 0x80}}
			c.Dir, c.DaemonLock = "", ""
			c.Enrolled = &Enrolled{LaunchDir: tr.launch}
			c.Peers = m.peers
		}
	})
	waitScreen(t, m.e.sess, "READY")
	waitQuiet(t, m.e.sess)
	return m
}

func TestManagedRecentHistory(t *testing.T) {
	const ring = 50
	m := newManagedRecent(t, ring)
	// view attaches a bound viewer and returns the frame after its snapshot,
	// which is all of the rows that the quiet lead's pane keeps.
	view := func(dc string) (*pipe, wire.History) {
		t.Helper()
		p := m.relayAttach(dc)
		h, err := wire.DecodeHistory(nextFrame(t, wire.NewReader(p.client, wire.ToClient), wire.TypeHistory).Payload)
		if err != nil {
			t.Fatal(err)
		}
		want, pos := sessionRecent(m.e.sess)
		if len(want.Entries) != ring {
			t.Fatalf("the ring has %d rows, want %d", len(want.Entries), ring)
		}
		sameRecent(t, h, pos, want)
		return p, h
	}
	a, first := view(deskHash("recent rows A"))
	if err := wire.Write(a.client, wire.ToHolder, wire.TypeDetach, nil); err != nil {
		t.Fatal(err)
	}
	mustEnd(t, a)
	waitClosed(t, a.done, "the end of the first view's connection")
	// Rows scroll while nobody views.
	m.e.sess.Input([]byte("two"))
	waitRX(t, m.e.sess, "two")
	waitQuiet(t, m.e.sess)
	if _, second := view(deskHash("recent rows B")); second.Oldest <= first.Oldest || second.Position <= first.Position {
		t.Errorf("the second history starts at row %d of position %d, the first at %d of %d", second.Oldest, second.Position, first.Oldest, first.Position)
	}
}
