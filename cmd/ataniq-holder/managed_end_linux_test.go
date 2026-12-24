//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/leadunit"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The end of a released start whose terminal has ended: the holder lets the
// service return, so that a viewer gets the Exit frame, before it closes
// anything. The holder's timer is the test's in every case but one, so no case
// depends on how fast the host is.

// endServer is the holder's service with its end recorded: the holder's log of
// calls gets "serve returned" when Serve returned and "close service" at the
// first Close, and closed is closed then.
type endServer struct {
	managedServer
	r      *endRig
	once   sync.Once
	closed chan struct{}
}

func (s *endServer) Serve() error {
	err := s.managedServer.Serve()
	s.r.note("serve returned")
	return err
}

func (s *endServer) Close() error {
	s.once.Do(func() {
		s.r.note(fmt.Sprintf("close service, session done %v", isClosed(s.r.config().Session.Done())))
		close(s.closed)
	})
	return s.managedServer.Close()
}

// heldServer is a service whose Serve returns only when the test lets it, also
// after a Close.
type heldServer struct {
	*fakeServer
	let chan struct{}
}

func (s *heldServer) Serve() error {
	close(s.serving)
	<-s.let
	return nil
}

func (s *heldServer) Close() error { return nil }

// endRig is a released start of the rig with an endServer, whose other closes
// are recorded too, and a timer of the test's.
type endRig struct {
	*srig
	srv *endServer
	// waits gets the bound of each wait for the service, and fire ends one.
	waits chan time.Duration
	fire  chan time.Time
	// realTimer gives the holder a real timer. Set before begin.
	realTimer bool
}

// newEndRig returns nil in a build that refuses --managed. made returns the
// service for the holder's configuration.
func newEndRig(t *testing.T, made func(*endRig, serve.Config) (managedServer, error)) *endRig {
	t.Helper()
	f := newMFix(t)
	if f.underTag(f.lineArgs()...) {
		return nil
	}
	r := &endRig{srig: newSRig(t, f), waits: make(chan time.Duration, 4), fire: make(chan time.Time)}
	r.srv = &endServer{r: r, closed: make(chan struct{})}
	r.sigc = make(chan os.Signal) // a send returns only once the holder took it
	r.listened = func(ln net.Listener) net.Listener {
		return markListener{ln, sync.OnceFunc(func() { r.note("close link") })}
	}
	r.start = r.released
	tweak := f.tweak
	f.tweak = func(d *deps) {
		tweak(d)
		record := d.managed.newServer
		d.managed.newServer = func(c serve.Config) (managedServer, error) {
			if _, err := record(c); err != nil {
				return nil, err
			}
			srv, err := made(r, c)
			if err != nil {
				t.Errorf("the service: %v", err)
				return nil, err
			}
			r.srv.managedServer = srv
			return r.srv, nil
		}
		d.managed.serveTimer = func(bound time.Duration) <-chan time.Time {
			r.waits <- bound
			if r.realTimer {
				return time.After(bound)
			}
			return r.fire
		}
	}
	return r
}

// released is releaseStart with the link left open for the holder to close, and
// the closes of the link and of the starter's connection recorded.
func (r *endRig) released(s *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
	cfg.Link = keepLink{cfg.Link}
	hs, err := releaseStart(s, ctx, cfg)
	if hs.Starter != nil {
		hs.Starter.LinkConn = orderConn{hs.Starter.LinkConn.(pipeConn), sync.OnceFunc(func() { r.note("close starter") })}
	}
	return hs, err
}

// held is the service of a rig that returns when let is called.
func held(t *testing.T) (made func(*endRig, serve.Config) (managedServer, error), let func()) {
	ch := make(chan struct{})
	let = sync.OnceFunc(func() { close(ch) })
	t.Cleanup(let)
	return func(r *endRig, _ serve.Config) (managedServer, error) { return &heldServer{r.srig.srv, ch}, nil }, let
}

// waiting requires that the holder began to wait for the service, with its
// bound, before it closed it.
func (r *endRig) waiting() {
	r.t.Helper()
	var bound time.Duration
	select {
	case bound = <-r.waits:
	case <-r.srv.closed:
		// The wait may have been over already, but it came first.
		select {
		case bound = <-r.waits:
		default:
			r.t.Fatalf("the holder closed the service without a wait: %q", r.ends())
		}
	case <-time.After(patience):
		r.t.Fatal("the holder neither waits for the service nor closes it")
	}
	if bound != serveReturnWait {
		r.t.Errorf("the holder waits %v for the service, want %v", bound, serveReturnWait)
	}
}

// endWithoutRecord ends the terminal and returns once the session knows it,
// with the session's final write held until write is called. It needs no seam:
// the session reads its last screen under its output lock before it writes the
// record, and Screen holds that lock.
func (r *endRig) endWithoutRecord() (write func()) {
	r.t.Helper()
	sess := r.config().Session
	locked, let := make(chan struct{}), make(chan struct{})
	write = sync.OnceFunc(func() { close(let) })
	r.t.Cleanup(write)
	go sess.Screen(func(*sessionpane.Pane, uint64) { close(locked); <-let })
	<-locked
	r.slave.Close()
	poll(r.t, func() string { return "the end of the stream in the session's facts" }, func() bool {
		return sess.Facts().StreamEnded == session.Yes
	})
	if isClosed(sess.Done()) {
		r.t.Fatal("the session is done while its final write is held")
	}
	return write
}

// ends are the recorded calls of the end.
func (r *endRig) ends() (out []string) {
	for _, c := range r.calls() {
		if c == "serve returned" || strings.HasPrefix(c, "close ") {
			out = append(out, c)
		}
	}
	return out
}

func (r *endRig) endedInOrder(want ...string) {
	r.t.Helper()
	r.endedWith(exitOK, "", "")
	if got := r.ends(); !slices.Equal(got, want) {
		r.t.Errorf("the end was %q, want %q", got, want)
	}
}

// The end with a service that returned first, and the end without that.
var (
	servedEnd = []string{"serve returned", "close service, session done true", "close starter", "close link"}
	boundEnd  = servedEnd[1:]
)

func TestManagedTerminalEnd(t *testing.T) {
	t.Run("ClosesAfterServeReturned", func(t *testing.T) {
		made, let := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		starter := starterOf(t, r.srig)
		r.slave.Close()
		r.waiting()
		if _, err := starter.Write([]byte{1}); err != nil {
			t.Errorf("the starter's connection is closed while the holder waits: %v", err)
		}
		let()
		r.endedInOrder(servedEnd...)
	})

	t.Run("GoesOnAtTheBound", func(t *testing.T) {
		made, _ := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		starterOf(t, r.srig)
		r.slave.Close()
		r.waiting()
		select {
		case r.fire <- time.Time{}:
		case <-r.srv.closed:
			t.Fatal("the holder closed the service before the bound")
		case <-time.After(patience):
			t.Fatal("the holder does not wait for its timer")
		}
		r.endedInOrder(boundEnd...)
	})

	t.Run("StopSignalDuringTheWait", func(t *testing.T) {
		made, let := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		starterOf(t, r.srig)
		r.slave.Close()
		r.waiting()
		r.signal(syscall.SIGTERM) // returns once the holder took it
		// A holder that reacts closes the service now. The time is only its
		// chance to do so: a slow host cannot make this fail.
		select {
		case <-r.srv.closed:
			t.Fatal("a stop signal ended the wait for the service")
		case <-time.After(100 * time.Millisecond):
		}
		let()
		r.endedInOrder(servedEnd...)
	})

	// The stop signal has been taken and the terminal has ended before the
	// holder looks at either.
	t.Run("StopSignalAndTerminalEndTogether", func(t *testing.T) {
		// select picks at random among ready cases: 20 tries make a miss about 2^-20.
		for try := range 20 {
			t.Run(fmt.Sprint(try), func(t *testing.T) {
				made, let := held(t)
				r := newEndRig(t, made)
				if r == nil {
					return
				}
				r.start = func(s *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
					s.signal(syscall.SIGTERM)
					<-ctx.Done() // the holder has seen the signal: nothing else ended yet
					s.slave.Close()
					<-s.config().Session.Done()
					return r.released(s, ctx, cfg)
				}
				r.serving()
				r.open(serve.ProvenAgreement)
				r.waiting()
				let()
				r.endedInOrder(servedEnd...)
			})
		}
	})

	// The terminal has ended and the session has not written its final record
	// when the stop signal comes. The one wait covers the record and the
	// service.
	for _, tc := range []struct {
		name string
		// written: the record is written before the wait's bound is reached.
		written bool
		want    []string
	}{
		{"StopSignalBeforeTheRecordAndNoRecordAtTheBound", false,
			[]string{"close service, session done false", "close starter", "close link"}},
		{"StopSignalBeforeTheRecordAndNoServiceAtTheBound", true, boundEnd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			made, _ := held(t)
			r := newEndRig(t, made)
			if r == nil {
				return
			}
			r.serving()
			r.open(serve.ProvenAgreement)
			starterOf(t, r.srig)
			write := r.endWithoutRecord()
			r.signal(syscall.SIGTERM)
			r.waiting()
			if tc.written {
				write()
				<-r.config().Session.Done()
			}
			select {
			case r.fire <- time.Time{}:
			case <-r.srv.closed:
				t.Fatal("the holder closed the service before the bound")
			case <-time.After(patience):
				t.Fatal("the holder does not wait for its timer")
			}
			select {
			case <-r.srv.closed:
			case <-time.After(patience):
				t.Fatal("the holder does not go on after the bound")
			}
			write()
			r.endedInOrder(tc.want...)
			if len(r.waits) != 0 {
				t.Error("the holder asked for a second timer")
			}
		})
	}

	t.Run("SecondStopSignalBeforeTheRecord", func(t *testing.T) {
		made, let := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.sigc = make(chan os.Signal, 2) // the holder need not take the second one
		r.serving()
		r.open(serve.ProvenAgreement)
		starterOf(t, r.srig)
		write := r.endWithoutRecord()
		r.signal(syscall.SIGTERM)
		r.waiting()
		r.signal(syscall.SIGTERM)
		// As above: only a holder that reacts closes the service in this time.
		select {
		case <-r.srv.closed:
			t.Fatal("a second stop signal ended the wait")
		case <-time.After(100 * time.Millisecond):
		}
		write()
		let()
		r.endedInOrder(servedEnd...)
	})

	t.Run("StopSignalWithALiveTerminal", func(t *testing.T) {
		made, _ := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.serving()
		r.open(serve.ProvenAgreement)
		starterOf(t, r.srig)
		r.stillServing()
		r.signal(syscall.SIGTERM)
		r.endedInOrder("close service, session done false", "close starter", "close link")
		if len(r.waits) != 0 {
			t.Error("the holder waited for the service")
		}
		// The terminal is still open, so the record says that its stream did
		// not end. The rig's StreamWait is short; Bounds checks the holder's.
		b, err := os.ReadFile(filepath.Join(r.stateDir, session.FinalName))
		if err != nil {
			t.Fatalf("the final record: %v", err)
		}
		var rec session.FinalRecord
		if err := json.Unmarshal(b, &rec); err != nil {
			t.Fatalf("the final record: %v", err)
		}
		if rec.Role != r.base.Role || rec.Facts.StreamEnded != session.No {
			t.Errorf("the final record is of %q with the stream ended %q, want %q and %q",
				rec.Role, rec.Facts.StreamEnded, r.base.Role, session.No)
		}
	})

	t.Run("Bounds", func(t *testing.T) {
		made, let := held(t)
		r := newEndRig(t, made)
		if r == nil {
			return
		}
		r.serving()
		if got := r.config().FlushWait; got != managedFlushWait {
			t.Errorf("the service's FlushWait is %v, want %v", got, managedFlushWait)
		}
		if got := r.config().NoticeWait; got != managedNoticeWait {
			t.Errorf("the service's NoticeWait is %v, want %v", got, managedNoticeWait)
		}
		if got := r.sessionConfig().StreamWait; got != managedStreamWait {
			t.Errorf("the session's StreamWait is %v, want %v", got, managedStreamWait)
		}
		r.stopped()
		let()
		var stop time.Duration
		for _, p := range leadunit.FixedProperties() {
			if p.Name == "TimeoutStopSec" {
				var err error
				if stop, err = time.ParseDuration(p.Value); err != nil {
					t.Fatal(err)
				}
			}
		}
		// The stop time, whoever stops the unit: systemd by its own limit, or the
		// daemon by its own.
		limit := min(stop, leadlifecycle.TermWait)
		// A viewer's bound ends before the holder's, and that and the two waits
		// for the start-end line leave more than half of the stop time.
		if !(managedFlushWait < serveReturnWait && serveReturnWait+2*startEndWait < limit/2) {
			t.Errorf("the bounds are %v, %v and twice %v in a stop time of %v (unit) and %v (daemon)",
				managedFlushWait, serveReturnWait, startEndWait, stop, leadlifecycle.TermWait)
		}
		// The wait for the stream of a live terminal leaves at least half of it
		// for the final record.
		if managedStreamWait > limit/2 {
			t.Errorf("the wait for the stream is %v in a stop time of %v (unit) and %v (daemon)",
				managedStreamWait, stop, leadlifecycle.TermWait)
		}
	})
}

// startEndWaits replaces the timer of the waits for the start-end line. It
// returns a channel with one entry for each wait, which says what was closed
// when it began. The bound that the holder asks for must be startEndWait, and it
// gets actual instead. Call it before the holder runs.
func (r *endRig) startEndWaits(actual time.Duration) <-chan string {
	began := make(chan string, 4)
	old := startEndTimer
	startEndTimer = func(bound time.Duration) <-chan time.Time {
		if bound != startEndWait {
			r.t.Errorf("the holder waits %v for the start-end line, want %v", bound, startEndWait)
		}
		began <- fmt.Sprintf("starter closed %v, session done %v",
			slices.Contains(r.ends(), "close starter"), isClosed(r.config().Session.Done()))
		return time.After(actual)
	}
	r.t.Cleanup(func() { startEndTimer = old })
	return began
}

// The two waits for the start-end line: before the starter's connection is
// closed, and before the event log is.
const (
	beforeStarter = "starter closed false, session done true"
	beforeLog     = "starter closed true, session done true"
)

// endWaits requires that the holder, which has returned, waited for the
// start-end line exactly as in want.
func (r *endRig) endWaits(began <-chan string, want ...string) {
	r.t.Helper()
	var got []string
	for len(began) > 0 {
		got = append(got, <-began)
	}
	if !slices.Equal(got, want) {
		r.t.Errorf("the holder's waits for the start-end line were %q, want %q", got, want)
	}
}

// startEndLines are the reasons of the start-end lines in the event log.
func (r *endRig) startEndLines() (out []string) {
	r.t.Helper()
	for _, e := range r.events() {
		if e.Event == eventlog.EventState && e.State == "start-end" {
			out = append(out, e.Reason)
		}
	}
	return out
}

// The line start-end of the event log: the holder waits for it before it closes
// the log, and never longer than its bound.
func TestManagedStartEndLine(t *testing.T) {
	// released is a released start whose waits for the line get the bound actual.
	released := func(t *testing.T, actual time.Duration, waitEnd func(*sandboxstart.StarterConn) (startwire.End, error)) (*endRig, <-chan string) {
		r := newEndRig(t, func(r *endRig, _ serve.Config) (managedServer, error) { return r.srig.srv, nil })
		if r == nil {
			return nil, nil
		}
		r.serveEndsWithSession = true
		r.waitEnd = waitEnd
		began := r.startEndWaits(actual)
		r.serving()
		r.open(serve.ProvenAgreement)
		return r, began
	}

	// The End comes after the terminal's end, when the holder has closed the
	// service: it waits before it closes the starter's connection.
	t.Run("EndAfterTheTerminalEnded", func(t *testing.T) {
		r, began := released(t, patience, func(s *sandboxstart.StarterConn) (startwire.End, error) {
			_, err := io.ReadFull(s, make([]byte, 1)) // an error once the holder closed it
			return startwire.End{Code: startwire.CodeExited}, err
		})
		if r == nil {
			return
		}
		starter := starterOf(t, r.srig)
		r.slave.Close()
		select {
		case got := <-began:
			if got != beforeStarter {
				t.Errorf("the first wait began with %s, want %s", got, beforeStarter)
			}
		case <-time.After(patience):
			t.Fatal("the holder does not wait for the start-end line")
		}
		if _, err := starter.Write([]byte{1}); err != nil {
			t.Fatalf("the starter's connection is closed while the holder waits: %v", err)
		}
		r.endedInOrder(servedEnd...)
		r.endWaits(began, beforeLog)
		if got := r.startEndLines(); !slices.Equal(got, []string{startwire.CodeExited}) {
			t.Errorf("the start-end lines are %q, want one %q", got, startwire.CodeExited)
		}
	})

	// A stop signal finds the terminal alive. The holder closes the starter's
	// connection at once, and an End that was read is still logged.
	t.Run("EndAlreadyReadAtAStop", func(t *testing.T) {
		r, began := released(t, patience, func(s *sandboxstart.StarterConn) (startwire.End, error) {
			_, _ = io.ReadAll(s)
			return startwire.End{Code: startwire.CodeExited}, nil
		})
		if r == nil {
			return
		}
		starterOf(t, r.srig)
		r.stillServing()
		r.signal(syscall.SIGTERM)
		r.endedWith(exitOK, "", "")
		r.endWaits(began, beforeLog)
		if got := r.startEndLines(); !slices.Equal(got, []string{startwire.CodeExited}) {
			t.Errorf("the start-end lines are %q, want one %q", got, startwire.CodeExited)
		}
	})

	t.Run("NoEndEver", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			end  func(*endRig)
			want []string
		}{
			{"TerminalEnded", func(r *endRig) { r.slave.Close() }, []string{beforeStarter, beforeLog}},
			{"StopSignal", func(r *endRig) { r.stillServing(); r.signal(syscall.SIGTERM) }, []string{beforeLog}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				never := make(chan struct{})
				defer close(never)
				r, began := released(t, startEndWait, func(*sandboxstart.StarterConn) (startwire.End, error) {
					<-never
					return startwire.End{}, errors.New("the test is over")
				})
				if r == nil {
					return
				}
				starterOf(t, r.srig)
				tc.end(r)
				r.endedWith(exitOK, "", "") // within the rig's patience, so at the bound
				r.endWaits(began, tc.want...)
				if got := r.startEndLines(); len(got) != 0 {
					t.Errorf("the start-end lines are %q, want none", got)
				}
			})
		}
	})

	t.Run("NoStarter", func(t *testing.T) {
		r := newEndRig(t, func(r *endRig, _ serve.Config) (managedServer, error) { return r.srig.srv, nil })
		if r == nil {
			return
		}
		r.serveEndsWithSession = true
		r.start = func(r *srig, _ context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			cfg.Link.Close()
			r.slave.Close() // here, so that it never comes before the start
			return sandboxstart.HolderStarted{}, nil
		}
		began := r.startEndWaits(patience)
		r.serving()
		r.open(serve.ProvenAgreement)
		r.endedWith(exitOK, "", "")
		r.endWaits(began)
	})
}

// endViewer is a viewer of the real service, which the test reads by hand.
type endViewer struct {
	t    *testing.T
	conn *net.UnixConn
	rd   *wire.Reader
}

// next is the next frame, or false at the end of the connection.
func (v *endViewer) next() (wire.Frame, bool) {
	v.t.Helper()
	_ = v.conn.SetReadDeadline(time.Now().Add(patience))
	f, err := v.rd.Next()
	if ne, ok := err.(net.Error); ok && ne.Timeout() {
		v.t.Fatal("the service neither sends nor closes")
	}
	return f, err == nil
}

// serveRealViewer runs the holder with the real service on its session, up to a
// viewer that has its first snapshot and has the terminal's words in it. The
// service uses the scratch rule for its sockets, because the managed one needs
// a launch folder of root: the session, the end of Serve, FlushWait and
// NoticeWait are the managed holder's. realTimer gives the holder a real timer,
// and mod changes the service's configuration.
func serveRealViewer(t *testing.T, words string, realTimer bool, mod func(*serve.Config)) (*endRig, *endViewer) {
	t.Helper()
	var sockets *rig
	r := newEndRig(t, func(r *endRig, c serve.Config) (managedServer, error) {
		cfg := serve.Config{
			Session: c.Session, Dir: sockets.runtime, DaemonLock: sockets.daemonLock, Lead: c.Lead, Epoch: testEpoch,
			Runtime: c.Runtime, RuntimeVersion: c.RuntimeVersion, Log: c.Log, FlushWait: c.FlushWait, NoticeWait: c.NoticeWait,
			HandshakeTimeout: patience, Stall: time.Hour,
		}
		mod(&cfg)
		srv, err := serve.New(cfg)
		if err != nil {
			return nil, err
		}
		return &servingServer{srv, r.srig.srv.serving}, nil
	})
	if r == nil {
		return nil, nil
	}
	r.realTimer = realTimer
	sockets = newRig(t)
	r.serving()
	r.open(serve.ProvenAgreement)
	starterOf(t, r.srig)
	if _, err := r.slave.WriteString(words); err != nil {
		t.Fatal(err)
	}
	sess := r.config().Session
	poll(t, func() string { return "the terminal's words in the session" }, func() bool {
		return sess.Counters()["output_bytes"] >= uint64(len(words))
	})

	ticket := sockets.newTicket(wire.RoleViewer)
	conn, err := sockets.sockDial(serve.AttachSocket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	hello, err := wire.EncodeHello(wire.Hello{Version: wire.ProtocolVersion, Ticket: ticket, Name: "test-viewer", Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	if err := wire.Write(conn, wire.ToHolder, wire.TypeHello, hello); err != nil {
		t.Fatal(err)
	}
	v := &endViewer{t, conn, wire.NewReader(conn, wire.ToClient)}
	for {
		f, ok := v.next()
		if !ok {
			t.Fatal("the service closed the viewer before its snapshot")
		}
		if f.Type == wire.TypeSnapshot {
			return r, v
		}
	}
}

// servingServer is the real service, which tells the rig that it serves.
type servingServer struct {
	*serve.Server
	serving chan struct{}
}

func (s *servingServer) Serve() error {
	close(s.serving)
	return s.Server.Serve()
}

// A viewer of the real service gets the Exit as its last frame when the
// terminal ends, and only then does the holder close the service.
func TestManagedViewerGetsTheExit(t *testing.T) {
	// The viewer reads, so the service's bound has no part here: a loaded host
	// must not reach it.
	r, v := serveRealViewer(t, "LAST WORDS", false, func(c *serve.Config) { c.FlushWait = time.Hour })
	if r == nil {
		return
	}
	r.slave.Close()
	v.lastIsTheExit()
	r.waiting()
	r.endedInOrder(servedEnd...)
}

// The viewer gets the same end when an ordinary stop signals the holder before
// the session has written its final record.
func TestManagedViewerGetsTheExitOfAStop(t *testing.T) {
	r, v := serveRealViewer(t, "LAST WORDS", false, func(c *serve.Config) { c.FlushWait = time.Hour })
	if r == nil {
		return
	}
	write := r.endWithoutRecord()
	r.signal(syscall.SIGTERM) // returns once the holder took it
	r.waiting()
	write()
	v.lastIsTheExit()
	r.endedInOrder(servedEnd...)
	if len(r.waits) != 0 {
		t.Error("the holder asked for a second timer")
	}
}

// setServiceSendBuffer sets the send buffer of the service's end of the
// connection. What a viewer has not read counts against that buffer, so it
// bounds what the kernel holds for the viewer on every host. The service's end
// is in this process: it is the connected socket with the name that the viewer
// is connected to.
func (v *endViewer) setServiceSendBuffer(size int) {
	v.t.Helper()
	name := v.conn.RemoteAddr().String()
	fds, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		v.t.Fatal(err)
	}
	set := 0
	for _, e := range fds {
		fd, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		sa, err := unix.Getsockname(fd)
		if un, ok := sa.(*unix.SockaddrUnix); err != nil || !ok || un.Name != name {
			continue
		}
		if listens, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN); err != nil || listens != 0 {
			continue
		}
		if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_SNDBUF, size); err != nil {
			v.t.Fatal(err)
		}
		set++
	}
	if set != 1 {
		v.t.Fatalf("%d sockets are the service's end of the viewer's connection, want 1", set)
	}
}

// lastIsTheExit reads up to the end of the connection and requires that the
// last frame is the Exit with the terminal's last words.
func (v *endViewer) lastIsTheExit() {
	v.t.Helper()
	var last wire.Frame
	for {
		f, ok := v.next()
		if !ok {
			break
		}
		last = wire.Frame{Type: f.Type, Payload: bytes.Clone(f.Payload)}
	}
	if last.Type != wire.TypeExit {
		v.t.Errorf("the viewer's last frame is %q, want the Exit", wire.TypeName(last.Type))
	} else if x, err := wire.DecodeExit(last.Payload); err != nil || !strings.Contains(x.LastScreen, "LAST WORDS") {
		v.t.Errorf("the Exit's last screen is %q, %v", x.LastScreen, err)
	}
}

// A viewer that never reads leaves the service with frames that it cannot send.
// The service's own bound ends that, and the holder's does when the service's
// does not.
func TestManagedViewerThatNeverReads(t *testing.T) {
	const (
		sendBuffer = 64 << 10 // the kernel doubles it
		output     = 1 << 20  // so this is far more than the kernel holds for the viewer
	)
	for _, tc := range []struct {
		name  string
		flush time.Duration // 0 is the holder's own
		timer bool          // the holder has a real timer
		want  []string
	}{
		{"TheServiceClosesIt", 0, false, servedEnd},
		{"TheHolderGoesOn", time.Hour, true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, v := serveRealViewer(t, "LAST WORDS", tc.timer, func(c *serve.Config) {
				if tc.flush != 0 {
					c.FlushWait = tc.flush
				}
				c.NoticeWait = time.Hour  // the end does not use it
				c.QueueBytes = 4 * output // the viewer is not dropped for reading too slowly
			})
			if r == nil {
				return
			}
			v.setServiceSendBuffer(sendBuffer)
			sess := r.config().Session
			before := sess.Counters()["output_bytes"]
			if _, err := r.slave.Write(bytes.Repeat([]byte("unread. "), output/8)); err != nil {
				t.Fatal(err)
			}
			poll(t, func() string { return "the output in the session" }, func() bool {
				return sess.Counters()["output_bytes"] >= before+output
			})
			r.slave.Close()
			r.waiting()
			if tc.want != nil {
				r.endedInOrder(tc.want...)
			} else {
				// Serve returns because of the Close here, while the closes go on.
				r.endedWith(exitOK, "", "")
				if ends := r.ends(); len(ends) == 0 || ends[0] != boundEnd[0] {
					t.Errorf("the end was %q, want it to begin with %q", ends, boundEnd[0])
				}
			}
			// What the viewer did not read is still a stream without an Exit.
			for {
				f, ok := v.next()
				if !ok {
					return
				}
				if f.Type == wire.TypeExit {
					t.Fatal("the viewer was sent everything: it did not hold the service")
				}
			}
		})
	}
}

// A viewer that is dropped as too slow and reads again later than FlushWait, but
// within NoticeWait, still gets the reason as its last frame. FlushWait is the
// managed holder's own. NoticeWait is wide here, so that a loaded suite cannot
// close the viewer first. Its real value is held by the Bounds case above and
// by TestRemovedClientHasNoticeWait in internal/leadholder/serve.
func TestManagedSlowViewerGetsTheReason(t *testing.T) {
	const buffers = 64 << 10 // of the kernel (which doubles it) and of the queue
	r, v := serveRealViewer(t, "LAST WORDS", false, func(c *serve.Config) {
		c.QueueBytes = buffers
		c.NoticeWait = time.Minute
	})
	if r == nil {
		return
	}
	v.setServiceSendBuffer(buffers)
	// The viewer's time begins at the drop, which comes well before the terminal
	// has taken all the output of a slow host. So the test looks for it meanwhile.
	written := make(chan error, 1)
	go func() {
		_, err := r.slave.Write(bytes.Repeat([]byte("unread. "), 1<<17))
		written <- err
	}()
	poll(t, func() string { return "the viewer to be dropped as too slow" }, func() bool {
		return r.config().Session.Counters()["too_slow_disconnects"] == 1
	})
	time.Sleep(managedFlushWait + 200*time.Millisecond)
	var last wire.Frame
	for {
		f, ok := v.next()
		if !ok {
			break
		}
		last = wire.Frame{Type: f.Type, Payload: bytes.Clone(f.Payload)}
	}
	if last.Type != wire.TypeNotice {
		t.Errorf("the viewer's last frame is %q, want the notice", wire.TypeName(last.Type))
	} else if n, err := wire.DecodeNotice(last.Payload); err != nil || n.Reason != wire.ReasonTooSlow {
		t.Errorf("the viewer's last notice is %+v, %v, want the reason %q", n, err, wire.ReasonTooSlow)
	}
	if err := <-written; err != nil {
		t.Error(err)
	}
	r.signal(syscall.SIGTERM)
	r.endedWith(exitOK, "", "")
}
