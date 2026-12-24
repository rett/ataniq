package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/fakeagent"
	"ataniq/internal/leadholder/ptyhost"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/terminalconsole/sessionpane"
	"ataniq/internal/viewwire"

	"golang.org/x/sys/unix"
)

// The desk's view against the real holder service. Every frame the desk gets
// here is made by the service for a real terminal and copied by the daemon's
// own view relay behind the managed stream server; the scripted frames of
// holderFrames have no part in it. So a frame of the service that the desk's
// follow does not accept ends a view here.
//
// Only the ends are the test's: the lead is scriptedLead, the view tokens and
// the directory are holderRig's, and the holder is a scratch one, because a
// managed one needs a launch folder of root. See attachConn for what that
// changes.

const (
	// holderPatience bounds a wait for what must happen, on a loaded host.
	holderPatience = 30 * time.Second
	// holderCheck is the service's check interval.
	holderCheck = 20 * time.Millisecond
	// holderQueue is the service's queue for a client. It is small, so that a
	// reader that is held back is behind after little output.
	holderQueue = 64 << 10
)

// scriptedLead is the child mode of the lead: each line it reads is a script of
// the fake agent, which it runs.
const scriptedLead = "scripted-lead"

func init() {
	childModes[scriptedLead] = func() int {
		if code := fakeagent.Run("raw; say READY"); code != 0 {
			return code
		}
		for in := bufio.NewScanner(os.Stdin); in.Scan(); {
			if code := fakeagent.Run(in.Text()); code != 0 {
				return code
			}
		}
		return 0
	}
}

func TestDeskAgainstHolderService(t *testing.T) {
	exe := staticTestRenderer(t)
	for _, tc := range []struct {
		name string
		run  func(*holderRig)
	}{
		{"quiet lead", holderQuietLead},
		{"output and a split sequence", holderSplitOutput},
		{"checks of a quiet lead", holderChecks},
		{"size changes between output", holderSizes},
		{"resync", holderResync},
		{"too slow", holderTooSlow},
		{"detach and open again", holderReopen},
		{"the lead exits", holderExit},
		{"the holder stops", holderStops},
	} {
		t.Run(tc.name, func(t *testing.T) { tc.run(newHolderRig(t, exe)) })
	}
}

// A lead that drew its screen before the view and says nothing more is shown.
func holderQuietLead(r *holderRig) {
	r.print("\x1b[2J\x1b[3;5HREVIEW \x1b[1mREADY\x1b[m \u2714\x1b[5;7HChoice: ")
	drawn := r.position()
	v, _ := r.open()
	r.shows(v, "Choice:")
	r.until("a check", func() bool { return r.received(wire.TypeCheck) > 0 })
	if r.received(wire.TypeSnapshot) != 1 || r.received(wire.TypeOutput) != 0 || r.position() != drawn {
		r.t.Fatal("the screen did not come from one snapshot alone")
	}
}

// Output lands where the holder's cursor is, also when a control sequence or a
// character is cut between two writes.
func holderSplitOutput(r *holderRig) {
	r.print("\x1b[2J\x1b[5;7HChoice: ")
	v, _ := r.open()
	r.shows(v, "Choice:")
	r.print("YES")
	r.shows(v, "Choice: YES")
	for _, part := range []string{"\x1b[9;1", "2HMOVED \xe2\x9c", "\x94 \x1b]2;a ti", "tle\aEND"} {
		start := r.position()
		r.print(part)
		// The relay has read this part before the next is written, so the
		// service did not join the two.
		r.until("the part", func() bool { return r.streamed() == r.position() })
		if f := r.lastData(); f.Type != wire.TypeOutput || framePosition(f) != start {
			r.t.Fatalf("the part at %d did not come as an output of its own", start)
		}
	}
	r.shows(v, "MOVED \u2714 END")
}

// The checks of a quiet lead keep its view open and heard: the desk would
// otherwise say that there was no update.
func holderChecks(r *holderRig) {
	r.print("STILL HERE")
	v, _ := r.open()
	r.shows(v, "STILL HERE")
	drawn := r.position()
	for range 5 {
		checks := r.received(wire.TypeCheck)
		r.clock.advance(quietAfter)
		r.until("a check that the desk hears", func() bool {
			return r.received(wire.TypeCheck) > checks && !v.quiet(r.clock.now())
		})
	}
	if r.received(wire.TypeOutput) != 0 || r.position() != drawn {
		r.t.Fatal("the lead was not quiet")
	}
	r.shows(v, "STILL HERE")
}

// The holder changes the terminal's size in the middle of the output, up to
// both of its limits, and once more with no output after it.
func holderSizes(r *holderRig) {
	r.print("FIRST")
	v, _ := r.open()
	r.shows(v, "FIRST")
	for i, size := range [][2]int{{60, 12}, {120, 40}, {1, 1}, {1 << 20, 1 << 20}, {100, 30}} {
		long := strings.Repeat(fmt.Sprintf("%d wraps ", i), 20)
		r.print("\r\nBEFORE " + long)
		r.resize(size[0], size[1])
		r.print("\r\nAFTER " + long + "\r\n#" + strconv.Itoa(i))
		r.shows(v, "#"+strconv.Itoa(i))
	}
	quiet := r.position()
	r.resize(72, 18)
	r.shows(v, "#4")
	if r.position() != quiet || r.received(wire.TypeSnapshot) != 1 {
		r.t.Fatal("the last size did not come alone, after one snapshot")
	}
}

// A desk that does not read makes the service drop its queue, with a change of
// the size in it, and send its screen again. The output leaves a sequence open,
// so the service has to wait with its snapshot, and must send neither the output
// nor the change of the size that come meanwhile.
func holderResync(r *holderRig) {
	r.print("\x1b[2J\x1b[HOLD SCREEN")
	v, conn := r.open()
	r.shows(v, "OLD SCREEN")

	step := r.printer("\x1b]2;" + strings.Repeat("what the desk misses ", 400))
	release := conn.holdBack()
	r.t.Cleanup(release)
	r.resize(90, 20)
	r.overflow("resyncs", step)
	step()
	r.resize(110, 25)
	r.print("\a\x1b[2J\x1b[4;4HFINAL \x1b[3")
	if n := r.count("snapshots_taken"); n != 1 {
		r.t.Fatalf("%d snapshots while a sequence is open", n)
	}
	r.print("1mSCREEN\x1b[m")
	r.until("the new snapshot", func() bool { return r.count("snapshots_taken") == 2 })
	if strings.Contains(gridText(v.Grid()), "FINAL SCREEN") {
		r.t.Fatal("the desk was not held back")
	}
	release()
	r.shows(v, "FINAL SCREEN")

	if n := r.count("resyncs"); n != 1 || r.count("too_slow_disconnects") != 0 || r.received(wire.TypeSnapshot) != 2 {
		r.t.Fatalf("%d resyncs, %d snapshots", n, r.received(wire.TypeSnapshot))
	}
	frames := r.frames()
	at := slices.IndexFunc(frames, func(f wire.Frame) bool {
		n, err := wire.DecodeNotice(f.Payload)
		return f.Type == wire.TypeNotice && err == nil && n.Reason == wire.ReasonResync
	})
	if at < 0 {
		r.t.Fatal("no notice of the resync")
	}
	next := slices.IndexFunc(frames[at:], func(f wire.Frame) bool { return f.Type == wire.TypeSnapshot })
	if next < 0 {
		r.t.Fatal("no snapshot after the notice")
	}
	if had, now := dataEnd(frames[:at]), framePosition(frames[at+next]); had >= now {
		r.t.Fatalf("no output was dropped: the desk had %d bytes and the snapshot is at %d", had, now)
	}

	// The view goes on from the new screen.
	r.print("\x1b[6;4HNEXT")
	r.shows(v, "NEXT")
}

// A desk that still does not read when the service has dropped its queue once is
// disconnected. The view was lost then, and must not look like one that ended in
// the normal way. The holder says so in a notice before it closes the
// connection, which is what sets this end apart from a plain stop of the holder.
//
// The service's own counters say that its queue overflowed twice. resyncs counts
// a first overflow, after which the service sends the client no output until it
// has queued a new snapshot. too_slow_disconnects counts only an overflow that
// comes while that snapshot is unsent or within the window after the first one.
// Here it is both: the desk reads nothing, and the window is longer than the
// test. One client is attached, so both counts are its own.
func holderTooSlow(r *holderRig) {
	r.print("\x1b[2J\x1b[HOLD SCREEN")
	r.views.frameTimeout = time.Hour // the hold must not end the view by itself
	v, conn := r.open()
	r.shows(v, "OLD SCREEN")

	step := r.printer(strings.Repeat("what the desk misses ", 400))
	release := conn.holdBack()
	r.t.Cleanup(release)
	r.overflow("resyncs", step)
	r.until("the new snapshot", func() bool { return r.count("snapshots_taken") == 2 })
	if r.count("too_slow_disconnects") != 0 {
		r.t.Fatal("the first overflow disconnected the desk")
	}
	r.overflow("too_slow_disconnects", step)
	if n := r.count("resyncs"); n != 1 {
		r.t.Fatalf("%d resyncs before the disconnect", n)
	}
	if v.State() != StateRunning || v.Grid() == nil {
		r.t.Fatalf("the desk was not held back: %q", v.State())
	}
	release()
	waitClosed(r.t, v.Done(), "the end of the view")
	if v.State() != StateLost || v.Grid() != nil {
		r.t.Fatalf("after the disconnect: %q, picture %v", v.State(), v.Grid() != nil)
	}
	// It was the daemon's end line, not a dropped connection or a bad frame.
	if reason := conn.endReason(); reason != viewwire.EndHolderEnded {
		r.t.Fatalf("the daemon ended the view with %q", reason)
	}
	if r.received(wire.TypeExit) != 0 {
		r.t.Fatal("the service sent an exit")
	}
	if !slices.ContainsFunc(r.frames(), func(f wire.Frame) bool {
		n, err := wire.DecodeNotice(f.Payload)
		return f.Type == wire.TypeNotice && err == nil && n.Reason == wire.ReasonTooSlow
	}) {
		r.t.Fatal("the service gave no notice that the desk was too slow")
	}

	// The lead is still there for a desk that reads.
	r.print("\x1b[2J\x1b[HSTILL HERE")
	v, _ = r.open()
	r.shows(v, "STILL HERE")
}

// A view that was closed leaves the holder free for the next one, which starts
// with what the lead wrote in between.
func holderReopen(r *holderRig) {
	r.print("FIRST ")
	for _, word := range []string{"SECOND ", "THIRD ", "FOURTH "} {
		v, conn := r.open()
		r.shows(v, "FIRST")
		r.print(word)
		r.shows(v, word[:len(word)-1])
		conn.detach()
		if v.State() != StateClosed || v.Grid() != nil {
			r.t.Fatalf("after the detach: %q, picture %v", v.State(), v.Grid() != nil)
		}
		r.print("UNSEEN ")
	}
	v, _ := r.open()
	r.shows(v, "FIRST SECOND UNSEEN THIRD UNSEEN FOURTH UNSEEN")
	if r.received(wire.TypeSnapshot) != 1 || r.received(wire.TypeOutput) != 0 {
		r.t.Fatal("the last view did not start from a snapshot alone")
	}
}

// The end of the lead ends its view, and the desk says so.
func holderExit(r *holderRig) {
	r.print("LAST WORDS")
	v, _ := r.open()
	r.shows(v, "LAST WORDS")
	r.run("exit 3")
	waitClosed(r.t, v.Done(), "the end of the view")
	if v.State() != StateLeadEnded || v.Grid() != nil {
		r.t.Fatalf("after the exit: %q, picture %v", v.State(), v.Grid() != nil)
	}
	if frames := r.frames(); frames[len(frames)-1].Type != wire.TypeExit {
		r.t.Fatal("the service's last frame is not its exit")
	}
}

// A holder that closes its service while the lead still runs, as one does that is
// signalled before its lead has ended, ends the view as one that the holder
// ended. The desk was not told that the lead had ended, so it does not say that,
// and it was not dropped for reading too slowly, so the view is not lost.
func holderStops(r *holderRig) {
	r.print("STILL RUNNING")
	v, conn := r.open()
	r.shows(v, "STILL RUNNING")
	r.srv.Close()
	waitClosed(r.t, v.Done(), "the end of the view")
	if v.State() != StateHolderEnded || v.Grid() != nil {
		r.t.Fatalf("after the stop: %q, picture %v", v.State(), v.Grid() != nil)
	}
	if reason := conn.endReason(); reason != viewwire.EndHolderEnded {
		r.t.Fatalf("the daemon ended the view with %q", reason)
	}
	// The service never said that the lead ended or that the desk was dropped.
	for _, f := range r.frames() {
		if f.Type == wire.TypeExit {
			r.t.Fatal("the service sent an exit")
		}
		if n, err := wire.DecodeNotice(f.Payload); f.Type == wire.TypeNotice && err == nil &&
			(n.Reason == wire.ReasonTooSlow || n.Reason == wire.ReasonStalled) {
			r.t.Fatalf("the service sent a notice of %q", n.Reason)
		}
	}
	// The lead was still running.
	select {
	case <-r.sess.Done():
		r.t.Fatal("the lead ended")
	default:
	}
}

// holderRig is a lead with its holder's service, and the daemon's stream server
// and view relay in front of it. It is the server's gate and handler, and the
// relay's directory.
type holderRig struct {
	t     *testing.T
	root  string
	sess  *session.Session
	srv   *serve.Server
	row   clientapi.DirectoryRow
	views *Views
	clock *testClock // the clock of views

	server *clientapi.ManagedServer
	conns  sync.WaitGroup // the server's connections
	desk   *clientapi.DeskClient

	mu     sync.Mutex
	parent clientapi.ConnID
	tokens int
	token  string      // of the next view, once
	attach *attachConn // the latest connection to the service
}

// mods change the service's Config.
func newHolderRig(t *testing.T, exe string, mods ...func(*serve.Config)) *holderRig {
	t.Helper()
	noLeaks(t)
	r := &holderRig{t: t, root: shortDir(t), clock: newTestClock()}
	const lead, epoch = "test-lead", 7
	r.row = clientapi.DirectoryRow{
		DirectoryTarget: clientapi.DirectoryTarget{Authority: "test-home", ProjectID: "test", LeadRole: lead, Generation: 1, BindingID: "binding"},
		Launch:          &clientapi.DirectoryLaunch{Epoch: epoch, Intent: strings.Repeat("a", 32)},
	}
	r.row.Target = r.row.DirectoryTarget.ID()
	r.startHolder(lead, epoch, mods...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(r.frameLog())
		}
	})

	relay, err := leaddaemon.NewViewRelay(leaddaemon.ViewRelayConfig{
		Holders: r, HandshakeTimeout: holderPatience,
		// The holder is busy until it has read the detach of the view before.
		BusyRetries: int(holderPatience / holderCheck), BusyWait: holderCheck,
	})
	if err != nil {
		t.Fatal(err)
	}
	r.server = clientapi.NewManagedServer(r, clientapi.ManagedOptions{
		ResolvePrincipal: func(context.Context, net.Conn) (clientapi.Principal, error) {
			return clientapi.Principal{Issuer: "desk", ClientID: "desk:test"}, nil
		},
		// The desk that is held back must not lose its connection first.
		Gate: r, ServeView: relay.Serve, IdleTimeout: time.Hour, LivenessInterval: time.Hour, WriteTimeout: time.Hour,
	})
	t.Cleanup(r.conns.Wait)
	if r.desk, err = clientapi.OpenDesk(r.dial()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.desk.Close(); <-r.desk.Done() })

	r.views = testViews()
	r.views.exe, r.views.now = exe, r.clock.now
	t.Cleanup(r.views.Close)
	return r
}

// startHolder starts the lead in a session and the service on it, with this
// process as the daemon that the service's control socket accepts.
func (r *holderRig) startHolder(lead string, epoch uint64, mods ...func(*serve.Config)) {
	t := r.t
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	logs, state := filepath.Join(r.root, "log"), filepath.Join(r.root, "state")
	for _, dir := range []string{logs, state, r.sockets()} {
		check(os.Mkdir(dir, 0o700))
	}
	events, err := eventlog.Open(logs, eventlog.Options{})
	check(err)
	t.Cleanup(func() { events.Close() })
	r.sess, err = session.Start(session.Config{
		Role: "test/lead", Epoch: strconv.FormatUint(epoch, 10), Argv: []string{os.Args[0], scriptedLead}, Cols: 100, Rows: 30,
		RoleLock: filepath.Join(r.root, "lead.lock"), StateDir: state, Log: events,
		StopGrace: 300 * time.Millisecond, PTY: ptyhost.Config{NoCgroup: true},
	})
	check(err)
	t.Cleanup(func() { r.sess.Close() })

	lock, err := os.Create(filepath.Join(r.root, "daemon.lock"))
	check(err)
	t.Cleanup(func() { lock.Close() })
	_, err = fmt.Fprintln(lock, os.Getpid())
	check(err)
	check(unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB))
	cfg := serve.Config{
		Session: r.sess, Dir: r.sockets(), Lead: lead, Epoch: epoch, Runtime: "fake", Log: events, DaemonLock: lock.Name(),
		CheckInterval: holderCheck, PollInterval: holderCheck, QueueBytes: holderQueue,
		// A loaded host must not end the window between two overflows.
		HandshakeTimeout: holderPatience, Stall: time.Hour, OverflowWindow: time.Hour,
		// Nor may a sequence that a test holds open there give a still picture.
		SnapshotStill: time.Hour,
	}
	for _, mod := range mods {
		mod(&cfg)
	}
	srv, err := serve.New(cfg)
	check(err)
	r.srv = srv
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	t.Cleanup(func() {
		srv.Close()
		if err := <-served; err != nil {
			t.Errorf("the service ended with %v", err)
		}
	})
	r.until("the lead", func() bool { return r.position() == uint64(len("READY\r\n")) })
}

func (r *holderRig) sockets() string { return filepath.Join(r.root, "rt") }

// The directory and the tokens of the daemon.

func (r *holderRig) Capabilities(context.Context) (clientapi.TargetCapabilities, error) {
	return clientapi.TargetCapabilities{r.row.Target: {viewwire.OpViewOpen}}, nil
}

func (r *holderRig) HandleManaged(_ context.Context, target, op string, params json.RawMessage) (any, *clientapi.ErrorBody) {
	launch, err := viewwire.DecodeOpenParams(params)
	if err != nil || target != r.row.Target || op != viewwire.OpViewOpen || launch != *r.row.Launch {
		return nil, &clientapi.ErrorBody{Code: clientapi.CodeForbidden, Message: "view refused"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tokens++
	r.token = fmt.Sprintf("%032x", r.tokens)
	return viewwire.OpenResult{V: 1, Token: r.token}, nil
}

func (r *holderRig) OpenControl(_ context.Context, _ clientapi.Principal, id clientapi.ConnID) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.parent = id
	return nil
}

func (r *holderRig) ResolveView(_ context.Context, _ clientapi.Principal, token string) (clientapi.ViewGrant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if token == "" || token != r.token {
		return clientapi.ViewGrant{}, errors.New("unknown view token")
	}
	r.token = ""
	launch := fmt.Sprintf("%d/%s", r.row.Launch.Epoch, r.row.Launch.Intent)
	return clientapi.ViewGrant{Parent: r.parent, Target: r.row.Target, Launch: launch, GracefulEnd: true}, nil
}

func (r *holderRig) ViewHolder(context.Context, clientapi.Principal, string) (leaddaemon.ViewHolder, error) {
	return leaddaemon.ViewHolder{
		Launch: wire.LaunchID{Epoch: r.row.Launch.Epoch, Intent: r.row.Launch.Intent}, Lead: r.row.LeadRole,
		Ticket: r.registerTicket, Dial: r.dialHolder,
	}, nil
}

// registerTicket registers a viewer ticket on the service's control socket.
func (r *holderRig) registerTicket(ctx context.Context, ticket string, _ wire.AttachBinding) error {
	c, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(r.sockets(), serve.ControlSocket))
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(holderPatience))
	req, err := wire.EncodeRequest(wire.Request{Op: wire.OpTicket, Epoch: r.row.Launch.Epoch, Role: wire.RoleViewer, Ticket: ticket})
	if err != nil {
		return err
	}
	if err := wire.Write(c, wire.ControlRequests, wire.TypeRequest, req); err != nil {
		return err
	}
	f, err := wire.NewReader(c, wire.ControlResponses).Next()
	if err != nil {
		return err
	}
	switch resp, err := wire.DecodeResponse(f.Payload); {
	case err != nil:
		return err
	case resp.Code == wire.CodeBusy:
		return leaddaemon.ErrViewHolderBusy
	case !resp.OK:
		return leaddaemon.ErrViewHolderRefused
	}
	return nil
}

func (r *holderRig) dialHolder(ctx context.Context) (net.Conn, error) {
	c, err := new(net.Dialer).DialContext(ctx, "unix", filepath.Join(r.sockets(), serve.AttachSocket))
	if err != nil {
		return nil, err
	}
	a := &attachConn{Conn: c}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attach = a
	return a, nil
}

// attachConn is the relay's connection to the service. It takes the binding out
// of the relay's hello, which a scratch holder refuses and only a managed one
// takes, and changes nothing else. It keeps what the relay read.
type attachConn struct {
	net.Conn
	greeted bool // only the relay's one writer uses it

	mu  sync.Mutex
	got []byte
}

func (c *attachConn) Write(b []byte) (int, error) {
	if c.greeted {
		return c.Conn.Write(b)
	}
	c.greeted = true
	f, err := wire.NewReader(bytes.NewReader(b), wire.ToHolder).Next()
	if err != nil {
		return 0, fmt.Errorf("the relay's first write is not one frame: %w", err)
	}
	hello, err := wire.DecodeHello(f.Payload)
	if err != nil {
		return 0, err
	}
	hello.Bind = nil
	payload, err := wire.EncodeHello(hello)
	if err != nil {
		return 0, err
	}
	return len(b), wire.Write(c.Conn, wire.ToHolder, wire.TypeHello, payload)
}

func (c *attachConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, b[:n]...)
	return n, err
}

// deskConn is the desk's end of a view stream.
type deskConn struct {
	net.Conn
	reading sync.Mutex
	detach  func() // ends the view and its connection

	mu  sync.Mutex
	got []byte // what the desk read
}

func (c *deskConn) Read(b []byte) (int, error) {
	c.reading.Lock() // waits while the reads are held back
	c.reading.Unlock()
	n, err := c.Conn.Read(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, b[:n]...)
	return n, err
}

// endReason is the reason of the end line that the desk read, or "" if there is
// none.
func (c *deskConn) endReason() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	rd := viewwire.NewReader(bufio.NewReader(bytes.NewReader(c.got)))
	err := rd.OpenAnswer("view")
	for err == nil {
		_, err = rd.Next()
	}
	var end *viewwire.EndError
	if !errors.As(err, &end) {
		return ""
	}
	return end.Reason
}

// holdBack stops the desk's reads, after one that is waiting already, until the
// result is called.
func (c *deskConn) holdBack() (release func()) {
	c.reading.Lock()
	return sync.OnceFunc(c.reading.Unlock)
}

// dial opens a stream to the daemon's server.
func (r *holderRig) dial() net.Conn {
	c, peer := net.Pipe()
	r.conns.Go(func() { r.server.ServeConn(context.Background(), peer) })
	return c
}

// open opens the lead's view as the desk does.
func (r *holderRig) open() (*View, *deskConn) {
	r.t.Helper()
	conn := new(deskConn)
	v, detach, err := openOutput(r.t.Context(), r.desk, func() (net.Conn, error) {
		conn.Conn = r.dial()
		return conn, nil
	}, r.row, r.views, 24, 80)
	if err != nil {
		r.t.Fatal(err)
	}
	conn.detach = detach
	r.t.Cleanup(detach)
	return v, conn
}

// run gives the lead a script.
func (r *holderRig) run(script string) {
	r.t.Helper()
	if h := r.sess.Input([]byte(script + "\n")); h.Err != nil || h.Written != len(script)+1 {
		r.t.Fatalf("the lead got %d of %d bytes: %v", h.Written, len(script)+1, h.Err)
	}
}

// print makes the lead write s in one write, and returns when the holder's
// terminal has it.
func (r *holderRig) print(s string) {
	r.t.Helper()
	before := r.position()
	r.run("print " + hex.EncodeToString([]byte(s)))
	r.until("the lead's output", func() bool { return r.position() == before+uint64(len(s)) })
}

// printer returns a function that does what print does, for one s that is too
// long for a script.
func (r *holderRig) printer(s string) func() {
	r.t.Helper()
	file := filepath.Join(r.root, "output")
	if err := os.WriteFile(file, []byte(s), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return func() {
		r.t.Helper()
		before := r.position()
		r.run("printfile " + file)
		r.until("the lead's output", func() bool { return r.position() == before+uint64(len(s)) })
	}
}

// overflow makes the lead write with step until the service, whose client does
// not read, has counted its first event of that name. The kernel's buffer fills
// first, then the queue.
func (r *holderRig) overflow(counter string, step func()) {
	r.t.Helper()
	for steps := 0; r.count(counter) == 0; steps++ {
		if steps == 4096 {
			r.t.Fatalf("the service counted no %s", counter)
		}
		step()
	}
}

func (r *holderRig) resize(cols, rows int) {
	r.t.Helper()
	if _, _, err := r.sess.Resize(cols, rows); err != nil {
		r.t.Fatal(err)
	}
}

func (r *holderRig) position() (pos uint64) {
	r.sess.Screen(func(_ *sessionpane.Pane, p uint64) { pos = p })
	return pos
}

func (r *holderRig) count(name string) uint64 { return r.sess.Counters()[name] }

func (r *holderRig) until(what string, cond func() bool) {
	r.t.Helper()
	for end := time.Now().Add(holderPatience); !cond(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// shows waits until the picture of v is the holder's own screen, of the same
// size, and checks that this has the words and that v runs.
func (r *holderRig) shows(v *View, words string) {
	r.t.Helper()
	var want sessionpane.TextSnapshot
	r.sess.Screen(func(p *sessionpane.Pane, _ uint64) { want = p.TextSnapshot() })
	if !strings.Contains(want.Text, words) {
		r.t.Fatalf("the holder's own screen has no %q:\n%s", words, want.Text)
	}
	timeout := time.NewTimer(holderPatience)
	defer timeout.Stop()
	for {
		state, g := v.display()
		if state != StateRunning {
			r.t.Fatalf("the view ended %q (log %q) before %q", state, v.Log(), words)
		}
		if g != nil && len(g.Rows) == want.Rows && len(g.Rows[0]) == want.Cols && gridText(g) == want.Text {
			return
		}
		select {
		case <-v.Updated():
		case <-timeout.C:
			r.t.Fatalf("the desk shows\n%s\nand the holder has %dx%d\n%s", gridText(g), want.Cols, want.Rows, want.Text)
		}
	}
}

// frames are those the relay read from the service on its latest connection.
func (r *holderRig) frames() (frames []wire.Frame) {
	r.mu.Lock()
	c := r.attach
	r.mu.Unlock()
	if c == nil {
		return nil
	}
	c.mu.Lock()
	got := bytes.Clone(c.got)
	c.mu.Unlock()
	for rd := wire.NewReader(bytes.NewReader(got), wire.ToClient); ; {
		f, err := rd.Next()
		if err != nil {
			return frames
		}
		f.Payload = bytes.Clone(f.Payload)
		frames = append(frames, f)
	}
}

func (r *holderRig) received(typ byte) (n int) {
	for _, f := range r.frames() {
		if f.Type == typ {
			n++
		}
	}
	return n
}

// lastData is the latest snapshot or output.
func (r *holderRig) lastData() wire.Frame {
	frames := r.frames()
	for _, f := range slices.Backward(frames) {
		if f.Type == wire.TypeSnapshot || f.Type == wire.TypeOutput {
			return f
		}
	}
	return wire.Frame{}
}

// streamed is the position after everything the relay has read.
func (r *holderRig) streamed() uint64 { return dataEnd(r.frames()) }

// dataEnd is the position after the last snapshot or output of frames.
func dataEnd(frames []wire.Frame) (end uint64) {
	for _, f := range frames {
		switch f.Type {
		case wire.TypeSnapshot:
			end = framePosition(f)
		case wire.TypeOutput:
			_, data, _ := wire.DecodeOutput(f.Payload)
			end = framePosition(f) + uint64(len(data))
		}
	}
	return end
}

// framePosition is the position a snapshot, an output or a check is for.
func framePosition(f wire.Frame) (pos uint64) {
	switch f.Type {
	case wire.TypeSnapshot:
		pos, _, _ = wire.DecodeSnapshot(f.Payload)
	case wire.TypeOutput:
		pos, _, _ = wire.DecodeOutput(f.Payload)
	case wire.TypeCheck:
		check, _ := wire.DecodeCheck(f.Payload)
		pos = check.Position
	}
	return pos
}

// frameLog lists the end of the latest stream, for a test that failed.
func (r *holderRig) frameLog() string {
	const most = 100
	frames := r.frames()
	skipped := max(len(frames)-most, 0)
	var b strings.Builder
	fmt.Fprintf(&b, "the service's frames, after %d that are not listed:", skipped)
	for _, f := range frames[skipped:] {
		fmt.Fprintf(&b, "\n%s, %d bytes", wire.TypeName(f.Type), len(f.Payload))
		switch f.Type {
		case wire.TypeSnapshot, wire.TypeOutput, wire.TypeCheck:
			fmt.Fprintf(&b, ", position %d", framePosition(f))
		case wire.TypeNotice, wire.TypeSize, wire.TypeRole:
			fmt.Fprintf(&b, ", %s", f.Payload)
		}
	}
	return b.String()
}

// noLeaks checks at the end of the test, after its other cleanups, that no
// goroutine, descriptor or child process is left of it.
func noLeaks(t *testing.T) {
	t.Helper()
	count := func() [3]int {
		fds, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Error(err)
		}
		children := 0
		tasks, _ := filepath.Glob("/proc/self/task/*/children")
		for _, name := range tasks {
			b, _ := os.ReadFile(name) // a thread may have ended
			children += len(strings.Fields(string(b)))
		}
		return [3]int{runtime.NumGoroutine(), len(fds), children}
	}
	before := count()
	t.Cleanup(func() {
		for end := time.Now().Add(holderPatience); ; time.Sleep(5 * time.Millisecond) {
			after := count()
			if after[0] <= before[0] && after[1] <= before[1] && after[2] <= before[2] {
				return
			}
			if time.Now().After(end) {
				b := make([]byte, 1<<18)
				t.Errorf("goroutines, descriptors and children %v, before the test %v\n%s", after, before, b[:runtime.Stack(b, true)])
				return
			}
		}
	})
}
