//go:build linux

package serve

import (
	"net"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/leadholder/wire"
)

// serveReturns waits until Serve has returned nil, for at most limit.
func serveReturns(t *testing.T, e *env, limit time.Duration) {
	t.Helper()
	select {
	case err := <-e.served:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(limit):
		t.Fatalf("Serve did not return within %v", limit)
	}
}

func isFinishing(s *Server) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishing
}

func owedAnswers(s *Server) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.answering
}

// unreadControl is a control connection that the service serves and closes as
// it does an accepted one, over a net.Pipe: an answer that nobody reads stays
// unwritten, where a socket would take it into its buffer.
func unreadControl(t *testing.T, s *Server) net.Conn {
	t.Helper()
	mine, hub := net.Pipe()
	t.Cleanup(func() { mine.Close() })
	if err := mine.SetDeadline(time.Now().Add(patience)); err != nil {
		t.Fatal(err)
	}
	if !s.track(hub) {
		t.Fatal("the service took no connection")
	}
	if !s.spawn(func() {
		defer s.untrack(hub)
		defer hub.Close()
		s.controlExchange(hub)
	}) {
		t.Fatal("the service ran no connection")
	}
	return mine
}

func sendRequest(t *testing.T, c net.Conn, req wire.Request) {
	t.Helper()
	if err := wire.Write(c, wire.ControlRequests, wire.TypeRequest, encodeRequest(t, req)); err != nil {
		t.Fatal(err)
	}
}

func readResponse(t *testing.T, c net.Conn) wire.Response {
	t.Helper()
	f, err := wire.NewReader(c, wire.ControlResponses).Next()
	if err != nil {
		t.Fatalf("read the answer: %v", err)
	}
	r, err := wire.DecodeResponse(f.Payload)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A stop that was accepted is answered ok, though the session ended before the
// answer was written: the test holds the answer back until the end of the
// session is under way. That it gets there also shows that the stop does not
// wait for its own answer.
func TestStopAnswerSurvivesTheEnd(t *testing.T) {
	stop := wire.Request{Op: wire.OpStop, Epoch: testEpoch, CommandID: "stop-1"}
	// held is the configuration that holds the answer back. The waits are wide,
	// so that a slow host does not decide the test.
	held := func(at *atomic.Pointer[env]) func(*Config) {
		return func(c *Config) {
			c.answerWait, c.FlushWait, c.HandshakeTimeout = patience, patience, patience
			c.beforeAnswer = func() {
				e := at.Load()
				select {
				case <-e.sess.Done():
				case <-time.After(patience):
					t.Error("the stop did not end the session before its answer")
					return
				}
				for end := time.Now().Add(patience); !isFinishing(e.srv); time.Sleep(time.Millisecond) {
					if time.Now().After(end) {
						t.Error("the service did not begin to finish")
						return
					}
				}
				// Without the wait for the answer the service has closed the
				// connection by the end of this.
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	dial := func(t *testing.T, e *env) *net.UnixConn {
		c, err := sockDial(e.dir, ControlSocket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		if err := c.SetDeadline(time.Now().Add(2 * patience)); err != nil {
			t.Fatal(err)
		}
		return c
	}

	t.Run("legacy", func(t *testing.T) {
		var at atomic.Pointer[env]
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) { o.cfg = held(&at) })
		at.Store(e)
		waitScreen(t, e.sess, "READY")
		c := dial(t, e)
		sendRequest(t, c, stop)
		if r := readResponse(t, c); !r.OK {
			t.Errorf("stop: %+v", r)
		}
		serveReturns(t, e, patience)
	})

	t.Run("authenticated", func(t *testing.T) {
		var at atomic.Pointer[env]
		r := newRig(t, held(&at))
		at.Store(r.e)
		waitScreen(t, r.e.sess, "READY")
		c := dial(t, r.e)
		d := &dconn{t: t, r: r, c: c, rd: wire.NewReader(c, wire.ControlResponses)}
		d.handshake()
		d.mustSend(encodeRequest(t, stop))
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
			t.Errorf("stop: %+v, %v", resp, err)
		}
		serveReturns(t, r.e, patience)
	})
}

// A caller that never reads its answer holds up the end of the session for the
// answer bound and no longer.
func TestUnreadAnswerIsBounded(t *testing.T) {
	if answerWait > 250*time.Millisecond {
		t.Errorf("the answer bound is %v, want at most 250ms", answerWait)
	}
	var def Config
	if def.withDefaults(); def.answerWait != answerWait {
		t.Errorf("the default answer bound is %v, want %v", def.answerWait, answerWait)
	}

	// Longer than the session takes to end, so that the end shows the wait.
	const bound = 2 * time.Second
	e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.answerWait, c.FlushWait, c.HandshakeTimeout = bound, time.Hour, time.Hour
		}
	})
	waitScreen(t, e.sess, "READY")
	c := unreadControl(t, e.srv)
	from := time.Now()
	sendRequest(t, c, wire.Request{Op: wire.OpStop, Epoch: testEpoch})
	waitDone(t, e.sess)
	done := time.Now()
	serveReturns(t, e, patience)
	if d := time.Since(from); d < bound {
		t.Errorf("Serve returned %v after the stop was asked for: it did not wait %v for the answer", d, bound)
	}
	if d := time.Since(done); d > bound+5*time.Second {
		t.Errorf("Serve returned %v after the session ended, want about %v", d, bound)
	}
}

// What is owed no answer delays the end by nothing: a connection that sent
// nothing, one in the middle of the authenticated handshake, and one that does
// not read a refusal.
func TestIdleControlDelaysNothing(t *testing.T) {
	long := func(c *Config) {
		c.answerWait, c.FlushWait, c.HandshakeTimeout = time.Hour, time.Hour, time.Hour
	}

	t.Run("no request", func(t *testing.T) {
		r := newRig(t, long)
		waitScreen(t, r.e.sess, "READY")
		var conns [2]*net.UnixConn
		for i := range conns {
			c, err := sockDial(r.e.dir, ControlSocket)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.SetDeadline(time.Now().Add(patience)); err != nil {
				t.Fatal(err)
			}
			conns[i] = c
		}
		d := &dconn{t: t, r: r, c: conns[1], rd: wire.NewReader(conns[1], wire.ControlResponses)}
		d.hello(r.binding) // and no proof
		poll(t, func() string { return "both connections to be served" }, func() bool {
			r.e.srv.mu.Lock()
			defer r.e.srv.mu.Unlock()
			return r.e.srv.controlBusy == len(conns)
		})
		r.e.sess.Stop()
		serveReturns(t, r.e, patience)
	})

	t.Run("refused", func(t *testing.T) {
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) { o.cfg = long })
		waitScreen(t, e.sess, "READY")
		sendRequest(t, unreadControl(t, e.srv), wire.Request{Op: wire.OpInject, Epoch: testEpoch, CommandID: "inj-1"})
		e.waitEvent("the refused command", named("state", "inject"))
		e.sess.Stop()
		serveReturns(t, e, patience)
	})
}

// Once the holder is closing no request joins those its end waits for: a stop
// and a release-writer are refused and carry out nothing, and a status and a
// drain are answered but not waited for.
func TestCommandRefusedWhileFinishing(t *testing.T) {
	t.Run("drain", func(t *testing.T) {
		var at atomic.Pointer[env]
		var owed atomic.Int64
		m := newManaged(t, func(c *Config) {
			c.beforeAnswer = func() { owed.Store(int64(owedAnswers(at.Load().srv))) }
		})
		at.Store(m.e)
		a := m.bindFor(deskHash("finishing A"))
		m.issue(a.DeskConn)
		// The ticket's own answer is off the count before the drain is asked.
		poll(t, func() string { return "the ticket's answer to be settled" }, func() bool { return owedAnswers(m.e.srv) == 0 })
		finishing := func(v bool) {
			m.e.srv.mu.Lock()
			defer m.e.srv.mu.Unlock()
			m.e.srv.finishing = v
		}
		finishing(true)
		m.mustReceipt(m.drain(1, a.DeskConn), 1, 0, 1)
		if n := owed.Load(); n != 0 {
			t.Errorf("a drain while the holder finishes: %d answers were owed, want 0", n)
		}
		finishing(false)
		m.mustReceipt(m.drain(2, a.DeskConn), 2, 0, 0)
		if n := owed.Load(); n != 1 {
			t.Errorf("a drain while the holder runs: %d answers were owed, want 1", n)
		}
	})

	var at atomic.Pointer[env]
	var owed atomic.Int64
	e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.beforeAnswer = func() { owed.Store(int64(owedAnswers(at.Load().srv))) }
		}
	})
	at.Store(e)
	waitScreen(t, e.sess, "READY")
	w := e.attach(wire.RoleWriter)
	w.waitSnapshots(1)
	ask := func(req wire.Request, wantOwed int64) wire.Response {
		t.Helper()
		// A caller can read its answer before the service has settled it.
		poll(t, func() string { return "the last answer to be settled" }, func() bool { return owedAnswers(e.srv) == 0 })
		c := pipeControl(t, e.srv)
		sendRequest(t, c, req)
		r := readResponse(t, c)
		if n := owed.Load(); n != wantOwed {
			t.Errorf("%s: %d answers were owed, want %d", req.Op, n, wantOwed)
		}
		return r
	}
	for name, flag := range map[string]*bool{"finishing": &e.srv.finishing, "closed": &e.srv.closed} {
		set := func(v bool) {
			e.srv.mu.Lock()
			defer e.srv.mu.Unlock()
			*flag = v
		}
		set(true)
		for _, op := range []wire.Operation{wire.OpStop, wire.OpReleaseWriter} {
			if r := ask(wire.Request{Op: op, Epoch: testEpoch}, 0); r.OK || r.Code != wire.CodeBusy || r.Text != "the holder is closing" {
				t.Errorf("%s: %s: %+v", name, op, r)
			}
			if r := ask(wire.Request{Op: op, Epoch: testEpoch + 1}, 0); r.OK || r.Code != wire.CodeWrongEpoch {
				t.Errorf("%s: %s for another epoch: %+v", name, op, r)
			}
		}
		if r := ask(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}, 0); !r.OK || r.Status == nil || !r.Status.WriterPresent {
			t.Errorf("%s: status: %+v", name, r)
		}
		set(false)
	}
	// A stop that was carried out would end the session after the stop grace.
	select {
	case <-e.sess.Done():
		t.Fatal("a refused stop ended the session")
	case <-time.After(500 * time.Millisecond):
	}

	// The same requests while the holder is not closing: carried out, and owed.
	if r := ask(wire.Request{Op: wire.OpStatus, Epoch: testEpoch}, 1); !r.OK {
		t.Errorf("status: %+v", r)
	}
	if r := ask(wire.Request{Op: wire.OpReleaseWriter, Epoch: testEpoch}, 1); !r.OK || e.status().WriterPresent {
		t.Errorf("release-writer: %+v", r)
	}
	if r := ask(wire.Request{Op: wire.OpStop, Epoch: testEpoch}, 1); !r.OK {
		t.Errorf("stop: %+v", r)
	}
	serveReturns(t, e, patience)
	if n := owedAnswers(e.srv); n != 0 {
		t.Errorf("%d answers are owed after the end", n)
	}
}

// The wait for an answer runs beside the viewers' flush, not after it, and
// Close ends it. The viewer is the recorder's kind, over a pipe that nobody
// reads, so that it takes none of its last frames.
func TestAnswerWaitRunsBesideTheFlush(t *testing.T) {
	begin := func(t *testing.T, flushWait, answerWait time.Duration) (*env, time.Time) {
		e := newEnv(t, "raw; say READY; wait", func(o *envOpts) {
			o.cfg = func(c *Config) {
				c.answerWait, c.FlushWait = answerWait, flushWait
				c.HandshakeTimeout, c.Stall = time.Hour, time.Hour
			}
		})
		waitScreen(t, e.sess, "READY")
		silentRecorder(t, e.srv)
		c := unreadControl(t, e.srv)
		from := time.Now()
		sendRequest(t, c, wire.Request{Op: wire.OpStop, Epoch: testEpoch})
		waitDone(t, e.sess)
		return e, from
	}

	t.Run("bound", func(t *testing.T) {
		const flushWait = time.Second
		e, from := begin(t, flushWait, time.Hour)
		done := time.Now()
		serveReturns(t, e, patience)
		if d := time.Since(from); d < flushWait+time.Second {
			t.Errorf("Serve returned %v after the stop was asked for, before the bound of %v: the answer was not waited for", d, flushWait+time.Second)
		}
		if d := time.Since(done); d > flushWait+time.Second+5*time.Second {
			t.Errorf("Serve returned %v after the session ended, want about %v", d, flushWait+time.Second)
		}
	})

	// The answer bound is over just before the flush, so the flush is the end.
	// A bound that began after the flush would run into the FlushWait+1s.
	t.Run("together", func(t *testing.T) {
		const flushWait = 2 * time.Second
		e, from := begin(t, flushWait, flushWait-100*time.Millisecond)
		done := time.Now()
		serveReturns(t, e, patience)
		if d := time.Since(done); d >= flushWait+700*time.Millisecond {
			t.Errorf("Serve returned %v after the session ended with a FlushWait of %v: the answer bound did not begin with the flush", d, flushWait)
		}
		if d := time.Since(from); d < flushWait {
			t.Errorf("Serve returned %v after the stop was asked for, before the viewer's FlushWait of %v", d, flushWait)
		}
	})

	t.Run("close", func(t *testing.T) {
		e, _ := begin(t, time.Hour, time.Hour)
		poll(t, func() string { return "the service to finish" }, func() bool { return isFinishing(e.srv) })
		if n := owedAnswers(e.srv); n != 1 {
			t.Fatalf("%d answers are owed, want 1", n)
		}
		closed := make(chan error, 1)
		go func() { closed <- e.srv.Close() }()
		select {
		case err := <-closed:
			if err != nil {
				t.Errorf("Close: %v", err)
			}
		case <-time.After(patience):
			t.Fatal("Close waited for the answer")
		}
		serveReturns(t, e, patience)
	})
}
