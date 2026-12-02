//go:build linux

package serve

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/peercred"
)

// launcherUIDAtStart is the value of launcherUID in the program as it is
// built: no case has replaced it yet when this is initialised.
var launcherUIDAtStart = launcherUID

const daemonCgroup = "/system.slice/ataniqd.service"

// ---- the launch folder under test ----

// tree is a launch folder as the launcher makes it: the peer file and the ctl/
// folder, in a temporary folder.
type tree struct {
	launch   string
	ctl      string
	peerFile string
	peer     wire.EnrolledPeer
}

func euid32() uint32 { return uint32(os.Geteuid()) }

// testPeer is the peer file's content in the tests: a daemon UID that is not
// the holder's, the test's own group, and the generic cgroup.
func testPeer() wire.EnrolledPeer {
	return wire.EnrolledPeer{Version: 1, UID: euid32() + 1000, GID: uint32(os.Getegid()), Cgroup: daemonCgroup}
}

// setLauncher makes the test user the launcher for the case, as root is the
// launcher in a real launch folder, and puts the variable back. The cases of
// this package do not run in parallel.
func setLauncher(t *testing.T, uid uint32) {
	t.Helper()
	old := launcherUID
	launcherUID = uid
	t.Cleanup(func() { launcherUID = old })
}

func setHolderGID(t *testing.T, gid int) {
	t.Helper()
	old := holderGID
	holderGID = func() int { return gid }
	t.Cleanup(func() { holderGID = old })
}

func mustChmod(t *testing.T, path string, mode uint32) {
	t.Helper()
	if err := unix.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// mustMode checks that path has exactly this mode (permission, setuid, setgid
// and sticky bits), so a file system that clears the setgid bit fails the test
// and does not let it go by.
func mustMode(t *testing.T, path string, want uint32) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	if got := st.Mode & 0o7777; got != want {
		t.Fatalf("%s has mode %04o after the chmod, want %04o: this file system cannot make the case", filepath.Base(path), got, want)
	}
}

func writePeerFile(t *testing.T, path string, content []byte) {
	t.Helper()
	_ = os.Remove(path)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	mustChmod(t, path, 0o440)
}

func encodePeer(t *testing.T, p wire.EnrolledPeer) []byte {
	t.Helper()
	b, err := wire.EncodeEnrolledPeer(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// newTree makes a correct launch folder for peer: the folder 0755, the peer
// file 0440, ctl/ 02750, all of the test user and its group. The test user is
// the launcher for the case.
func newTree(t *testing.T, peer wire.EnrolledPeer) *tree {
	t.Helper()
	setLauncher(t, euid32())
	tr := &tree{launch: filepath.Join(t.TempDir(), "launch"), peer: peer}
	tr.ctl = filepath.Join(tr.launch, wire.ControlFolderName)
	tr.peerFile = filepath.Join(tr.launch, wire.PeerFileName)
	if err := os.Mkdir(tr.launch, 0o700); err != nil {
		t.Fatal(err)
	}
	mustChmod(t, tr.launch, 0o755)
	writePeerFile(t, tr.peerFile, encodePeer(t, peer))
	if err := os.Mkdir(tr.ctl, 0o700); err != nil {
		t.Fatal(err)
	}
	mustChmod(t, tr.ctl, 0o2750)
	mustMode(t, tr.ctl, 0o2750)
	mustMode(t, tr.peerFile, 0o440)
	mustMode(t, tr.launch, 0o755)
	return tr
}

// entries lists the names in a folder.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

// openFDs counts the descriptors of this process.
func openFDs(t *testing.T) int {
	t.Helper()
	return len(entries(t, "/proc/self/fd"))
}

// makeSocket makes a socket file name in dir, as a stale one of an earlier
// holder.
func makeSocket(t *testing.T, dir, name string) {
	t.Helper()
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(dfd)
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(fd)
	if err := unix.Bind(fd, &unix.SockaddrUnix{Name: "/proc/self/fd/" + strconv.Itoa(dfd) + "/" + name}); err != nil {
		t.Fatal(err)
	}
}

// ---- the peers under test ----

// testPeers is a peercred.Reader over a Fake that counts the reads, the Peers
// it gave and the closes of them.
type testPeers struct {
	mu     sync.Mutex
	fake   peercred.Fake
	reads  int
	opened int
	closes int
}

func (p *testPeers) Read(c net.Conn) (peercred.Peer, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reads++
	pr, err := p.fake.Read(c)
	if err != nil {
		return nil, err
	}
	p.opened++
	return &countedPeer{Peer: pr, p: p}, nil
}

func (p *testPeers) set(f func(*peercred.Fake)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(&p.fake)
}

func (p *testPeers) counts() (reads, opened, closes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads, p.opened, p.closes
}

type countedPeer struct {
	peercred.Peer
	p *testPeers
}

func (c *countedPeer) Close() error {
	c.p.mu.Lock()
	c.p.closes++
	c.p.mu.Unlock()
	return c.Peer.Close()
}

// countConn is the server end of a pipe that counts what the server reads and
// writes.
type countConn struct {
	net.Conn
	reads, writes atomic.Int64
}

func (c *countConn) Read(b []byte) (int, error) {
	c.reads.Add(1)
	return c.Conn.Read(b)
}

func (c *countConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(b)
}

// ---- the managed holder under test ----

// mrig is a managed holder on a real session, with a launch folder, the fake
// peers and the seams of the scratch rule set to fail.
type mrig struct {
	*rig
	t        *testing.T
	tree     *tree
	peers    *testPeers
	seamUsed atomic.Int64
}

// newManaged makes a managed holder over a correct launch folder. mods change
// the config before New.
func newManaged(t *testing.T, mods ...func(*Config)) *mrig {
	t.Helper()
	tr := newTree(t, testPeer())
	m := &mrig{t: t, tree: tr, peers: &testPeers{}}
	m.peers.set(func(f *peercred.Fake) { f.Cred = m.daemon() })
	cfg, spec := preStartConfig(t)
	m.rig = &rig{secret: cf01Secret(), binding: cf01Binding(), spec: spec, want: cfg.Launch, dnonce: []byte("AB0123456789AB0123456789AB012345")}
	m.rig.e = newEnv(t, "raw; say READY; wait", func(o *envOpts) {
		o.cfg = func(c *Config) {
			c.Launch, c.holderHello = cfg.Launch, cfg.holderHello
			c.LaunchAuth = &LaunchAuth{Binding: m.binding, Secret: append([]byte(nil), m.secret...), Nonce: &seqReader{next: 0x80}}
			c.Dir, c.DaemonLock = "", ""
			c.Enrolled = &Enrolled{LaunchDir: tr.launch}
			c.Peers = m.peers
			c.PeerCred = func(*net.UnixConn) (PeerCred, error) {
				m.seamUsed.Add(1)
				t.Error("a managed holder read the scratch peer credentials")
				return PeerCred{}, errors.New("unused")
			}
			c.PidfdPID = func(int) (int, error) {
				m.seamUsed.Add(1)
				t.Error("a managed holder read a pidfd's pid by the scratch rule")
				return 0, errors.New("unused")
			}
			for _, f := range mods {
				f(c)
			}
		}
	})
	return m
}

// daemon is the enrolled daemon as the kernel would report it.
func (m *mrig) daemon() peercred.Cred {
	p := m.tree.peer
	return peercred.Cred{UID: p.UID, GID: p.GID, PID: os.Getpid(), Cgroup: p.Cgroup}
}

// sockets is the folder the holder's sockets are in.
func (m *mrig) sockets() string { return m.tree.ctl }

// pipe runs one of the managed connection functions over net.Pipe for a peer
// that the fake reads as cred (or fails with err), and returns the client end,
// the counting server end and a channel closed when the function returned.
type pipe struct {
	client net.Conn
	server *countConn
	done   chan struct{}
}

func (m *mrig) pipe(serve func(*Server, net.Conn), cred peercred.Cred, err error) *pipe {
	t := m.t
	t.Helper()
	client, srv := net.Pipe()
	p := &pipe{client: client, server: &countConn{Conn: srv}, done: make(chan struct{})}
	m.peers.set(func(f *peercred.Fake) {
		f.Err = err
		f.ByConn = map[net.Conn]peercred.Cred{p.server: cred}
	})
	go func() {
		defer close(p.done)
		defer srv.Close()
		serve(m.e.srv, p.server)
	}()
	t.Cleanup(func() {
		client.Close()
		<-p.done
	})
	_ = client.SetDeadline(time.Now().Add(patience))
	return p
}

func (m *mrig) control(cred peercred.Cred) *pipe {
	return m.pipe((*Server).serveEnrolledControl, cred, nil)
}

func (m *mrig) attach(cred peercred.Cred) *pipe {
	return m.pipe((*Server).serveEnrolledAttach, cred, nil)
}

// dial is a control connection of the enrolled daemon, with the daemon's side
// of the authenticated exchange.
func (m *mrig) dialDaemon() *dconn {
	p := m.control(m.daemon())
	return &dconn{t: m.t, r: m.rig, c: p.client, rd: wire.NewReader(p.client, wire.ControlResponses)}
}

// testDeskConn is the desk connection hash the daemon asserts in the tests:
// obvious test bytes, 64 lower-case hexadecimal characters.
func testDeskConn() string { return strings.Repeat("a1", 32) }

// bindFor is the binding of a viewer ticket for the desk connection dc and
// the rig's launch.
func (m *mrig) bindFor(dc string) wire.AttachBinding {
	return wire.AttachBinding{DeskConn: dc, Launch: m.binding.Launch()}
}

// issue registers a bound viewer ticket for the desk connection dc (the only
// ticket a managed holder takes) through an authenticated control connection
// of the daemon.
func (m *mrig) issue(dc string) string {
	t := m.t
	t.Helper()
	tk, err := wire.NewTicket()
	if err != nil {
		t.Fatal(err)
	}
	d := m.dialDaemon()
	d.handshake()
	b := m.bindFor(dc)
	req, err := wire.EncodeRequest(wire.Request{Op: wire.OpTicket, Epoch: testEpoch, Role: wire.RoleViewer, Ticket: tk, Bind: &b})
	if err != nil {
		t.Fatal(err)
	}
	d.mustSend(req)
	if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
		t.Fatalf("register a bound viewer ticket: %+v, %v", resp, err)
	}
	return tk
}

// helloFor is the Hello for a ticket with the binding b (nil for none).
func helloFor(t *testing.T, ticket string, b *wire.AttachBinding) []byte {
	t.Helper()
	p, err := wire.EncodeHello(wire.Hello{Version: wire.ProtocolVersion, Ticket: ticket, Bind: b, Name: "test-console", Columns: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// say sends the Hello and returns the first frame the holder answers with.
func say(t *testing.T, c net.Conn, ticket string) wire.Frame { return sayBound(t, c, ticket, nil) }

// sayBound is say with the binding b in the Hello.
func sayBound(t *testing.T, c net.Conn, ticket string, b *wire.AttachBinding) wire.Frame {
	t.Helper()
	if err := wire.Write(c, wire.ToHolder, wire.TypeHello, helloFor(t, ticket, b)); err != nil {
		t.Fatalf("send the Hello: %v", err)
	}
	f, err := wire.NewReader(c, wire.ToClient).Next()
	if err != nil {
		t.Fatalf("read the answer to the Hello: %v", err)
	}
	return f
}

func mustRefusedTicket(t *testing.T, f wire.Frame) {
	t.Helper()
	if f.Type != wire.TypeNotice {
		t.Fatalf("answer of type %q, want a notice", f.Type)
	}
	n, err := wire.DecodeNotice(f.Payload)
	if err != nil || n.Reason != wire.ReasonRefusedTicket {
		t.Fatalf("notice %+v, %v; want %s", n, err, wire.ReasonRefusedTicket)
	}
}

// ---- the admission cases ----

type admission struct {
	name string
	cred func(m *mrig) peercred.Cred
	err  error
	code string
}

func daemonWith(f func(c *peercred.Cred)) func(m *mrig) peercred.Cred {
	return func(m *mrig) peercred.Cred {
		c := m.daemon()
		f(&c)
		return c
	}
}

// refusals are the peers that must not be admitted, with the code each is
// refused with.
func refusals() []admission {
	return []admission{
		{name: "the credentials cannot be read", err: errors.New("no credentials"), code: "cred"},
		{name: "the holder's own user with the daemon's cgroup", code: "holder-uid", cred: daemonWith(func(c *peercred.Cred) { c.UID = euid32() })},
		{name: "another user with the daemon's cgroup", code: "uid", cred: daemonWith(func(c *peercred.Cred) { c.UID++ })},
		{name: "a sibling unit in the same slice", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.Cgroup = "/system.slice/other.service" })},
		{name: "a sub-cgroup of the daemon's", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.Cgroup += "/x" })},
		{name: "the slice itself", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.Cgroup = "/system.slice" })},
		{name: "the empty cgroup", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.Cgroup = "" })},
		{name: "the process is gone", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.CgroupErr = peercred.ErrGone })},
		{name: "another pid namespace", code: "cgroup", cred: daemonWith(func(c *peercred.Cred) { c.CgroupErr = peercred.ErrOtherNamespace })},
	}
}

// refuseBoth checks that the peer is refused on both sockets with code before
// any byte is read or written, counted once and logged with the reason, and
// that the Peer was closed. It leaves the holder's slots as they were.
func (m *mrig) refuseBoth(a admission) {
	t := m.t
	t.Helper()
	for _, s := range []struct {
		socket  string
		serve   func(*Server, net.Conn)
		counter string
		reason  string
	}{
		{"control", (*Server).serveEnrolledControl, cntControlPeer, "control-peer-" + a.code},
		{"attach", (*Server).serveEnrolledAttach, cntRefusedUID, "attach-peer-" + a.code},
	} {
		var cred peercred.Cred
		if a.cred != nil {
			cred = a.cred(m)
		}
		before := m.e.count(s.counter)
		reads, opened, closes := m.peers.counts()
		p := m.pipe(s.serve, cred, a.err)
		<-p.done
		if r, w := p.server.reads.Load(), p.server.writes.Load(); r != 0 || w != 0 {
			t.Errorf("%s, %s: the holder read %d times and wrote %d times before it refused", s.socket, a.name, r, w)
		}
		if got := m.e.count(s.counter); got != before+1 {
			t.Errorf("%s, %s: %s went from %d to %d, want one more", s.socket, a.name, s.counter, before, got)
		}
		m.e.waitEvent(s.reason, named(eventlog.EventRefusal, s.reason))
		r2, o2, c2 := m.peers.counts()
		if r2 != reads+1 {
			t.Errorf("%s, %s: %d peer reads, want 1", s.socket, a.name, r2-reads)
		}
		if c2-closes != o2-opened {
			t.Errorf("%s, %s: the peer was opened %d times and closed %d times", s.socket, a.name, o2-opened, c2-closes)
		}
	}
}

// ---- the tests ----

func TestEnrolledPeer(t *testing.T) {
	t.Run("LauncherOwnerIsRoot", func(t *testing.T) {
		if launcherUIDAtStart != 0 {
			t.Fatalf("launcherUID is %d in the program, want 0 (root)", launcherUIDAtStart)
		}
	})

	t.Run("LockHolderImpostorRefused", func(t *testing.T) {
		// A managed holder is refused a lock file by New, and has none.
		m := newManaged(t)
		cfg := m.e.cfg
		cfg.DaemonLock = m.e.lockPath
		if srv, err := New(cfg); err == nil {
			srv.Close()
			t.Fatal("New accepted Enrolled with DaemonLock")
		}
		// The holder's own user, whose pid is in the lock file that is held
		// (the scratch rule would let it be the daemon), is refused on both
		// sockets.
		m.refuseBoth(admission{
			name: "a lock holder of the holder's user", code: "holder-uid",
			cred: func(m *mrig) peercred.Cred {
				return peercred.Cred{UID: euid32(), GID: uint32(os.Getegid()), PID: os.Getpid(), Cgroup: daemonCgroup}
			},
		})
		if n := m.seamUsed.Load(); n != 0 {
			t.Errorf("the scratch seams were called %d times", n)
		}
	})

	t.Run("SameUIDAsHolderRefused", func(t *testing.T) {
		m := newManaged(t)
		m.refuseBoth(refusals()[1])
		// The holder is never its own daemon.
		e, _ := newBase(t, "raw; say READY; wait")
		tr := newTree(t, testPeer())
		writePeerFile(t, tr.peerFile, encodePeer(t, wire.EnrolledPeer{Version: 1, UID: euid32(), GID: uint32(os.Getegid()), Cgroup: daemonCgroup}))
		if srv, err := New(managedConfig(e, m, tr.launch)); err == nil {
			srv.Close()
			t.Fatal("New accepted a peer file naming the holder's own user")
		}
		if names := entries(t, tr.ctl); len(names) != 0 {
			t.Fatalf("New left %v in ctl/", names)
		}
	})

	t.Run("WrongCgroupRefused", func(t *testing.T) {
		m := newManaged(t)
		for _, a := range refusals() {
			if a.code == "cgroup" || a.name == "another user with the daemon's cgroup" {
				m.refuseBoth(a)
			}
		}
	})

	t.Run("WrongEpochRefused", func(t *testing.T) {
		m := newManaged(t)
		// The enrolled peer is admitted and completes the exchange; a legacy
		// request for another epoch is answered and counted.
		d := m.dialDaemon()
		d.handshake()
		d.mustSend([]byte(`{"op":"status","epoch":8}`))
		resp, err := wire.DecodeResponse(d.read())
		if err != nil || resp.OK || resp.Code != wire.CodeWrongEpoch {
			t.Fatalf("answer %+v, %v; want %s", resp, err, wire.CodeWrongEpoch)
		}
		if got := m.e.count(cntControlEpoch); got != 1 {
			t.Fatalf("%s is %d, want 1", cntControlEpoch, got)
		}
		// An offer for another epoch is refused before the holder says
		// anything else.
		other := m.binding
		other.Epoch++
		d = m.dialDaemon()
		_, p := d.offer(other)
		d.mustSend(p)
		d.refused(string(wire.RefuseBindingMismatch))
	})

	t.Run("WrongTicketRefused", func(t *testing.T) {
		m := newManaged(t)
		d := m.daemon()
		// A ticket that was never issued.
		never, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		mustRefusedTicket(t, say(t, m.attach(d).client, never))
		m.e.waitCount(cntRefusedTicket, 1)
		// A bound ticket issued through the authenticated socket attaches once.
		tk := m.issue(testDeskConn())
		b := m.bindFor(testDeskConn())
		c := m.attach(d)
		if f := sayBound(t, c.client, tk, &b); f.Type != wire.TypeWelcome {
			t.Fatalf("the enrolled peer got a frame of type %q, want the Welcome", f.Type)
		}
		c.client.Close()
		<-c.done
		// ... and is refused the second time.
		mustRefusedTicket(t, sayBound(t, m.attach(d).client, tk, &b))
		m.e.waitCount(cntRefusedTicket, 2)
		// A peer that is not enrolled is refused before any read, and the
		// ticket it presents is not used up.
		tk2 := m.issue(testDeskConn())
		before := m.e.count(cntRefusedUID)
		bad := m.attach(daemonWith(func(c *peercred.Cred) { c.UID++ })(m))
		<-bad.done
		if r, w := bad.server.reads.Load(), bad.server.writes.Load(); r != 0 || w != 0 {
			t.Fatalf("the holder read %d and wrote %d times for a peer that is not enrolled", r, w)
		}
		if got := m.e.count(cntRefusedUID); got != before+1 {
			t.Fatalf("%s is %d, want %d", cntRefusedUID, got, before+1)
		}
		if got := m.e.count(cntRefusedTicket); got != 2 {
			t.Fatalf("%s is %d: the ticket was taken by a peer that is not enrolled", cntRefusedTicket, got)
		}
		c = m.attach(d)
		if f := sayBound(t, c.client, tk2, &b); f.Type != wire.TypeWelcome {
			t.Fatalf("the ticket did not attach afterwards: a frame of type %q", f.Type)
		}
	})

	t.Run("LauncherFolderAccepted", func(t *testing.T) {
		m := newManaged(t)
		if got := entries(t, m.sockets()); len(got) != 2 {
			t.Fatalf("ctl/ holds %v, want the two sockets", got)
		}
		dialControl := func() *dconn {
			conn, err := sockDial(m.sockets(), ControlSocket)
			if err != nil {
				t.Fatalf("dial control.sock: %v", err)
			}
			t.Cleanup(func() { conn.Close() })
			_ = conn.SetDeadline(time.Now().Add(patience))
			return &dconn{t: t, r: m.rig, c: conn, rd: wire.NewReader(conn, wire.ControlResponses)}
		}
		d := dialControl()
		d.handshake()
		req, err := wire.EncodeRequest(wire.Request{Op: wire.OpStatus, Epoch: testEpoch})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(req)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK || resp.Status == nil {
			t.Fatalf("status answered %+v, %v", resp, err)
		}
		// A ticket through the real control socket, and an attach with it
		// through the real attach socket.
		tk, err := wire.NewTicket()
		if err != nil {
			t.Fatal(err)
		}
		d = dialControl()
		d.handshake()
		b := m.bindFor(testDeskConn())
		req, err = wire.EncodeRequest(wire.Request{Op: wire.OpTicket, Epoch: testEpoch, Role: wire.RoleViewer, Ticket: tk, Bind: &b})
		if err != nil {
			t.Fatal(err)
		}
		d.mustSend(req)
		if resp, err := wire.DecodeResponse(d.read()); err != nil || !resp.OK {
			t.Fatalf("ticket answered %+v, %v", resp, err)
		}
		conn, err := sockDial(m.sockets(), AttachSocket)
		if err != nil {
			t.Fatalf("dial attach.sock: %v", err)
		}
		t.Cleanup(func() { conn.Close() })
		_ = conn.SetDeadline(time.Now().Add(patience))
		if f := sayBound(t, conn, tk, &b); f.Type != wire.TypeWelcome {
			t.Fatalf("attach.sock answered a frame of type %q, want the Welcome", f.Type)
		}
		if n := m.seamUsed.Load(); n != 0 {
			t.Errorf("the scratch seams were called %d times", n)
		}
	})

	t.Run("PeerFileNotInHolderWritableFolder", func(t *testing.T) {
		e, _ := newBase(t, "raw; say READY; wait")
		ref := newManaged(t) // for the config pieces of a managed holder
		type row struct {
			name  string
			setup func(t *testing.T, tr *tree) string // returns the LaunchDir
		}
		onFile := func(f func(t *testing.T, tr *tree)) func(*testing.T, *tree) string {
			return func(t *testing.T, tr *tree) string { f(t, tr); return tr.launch }
		}
		var rows []row
		if os.Geteuid() != 0 { // as root the folder the test makes is the launcher's
			rows = append(rows, row{"launcherUID left at 0", func(t *testing.T, tr *tree) string {
				setLauncher(t, 0)
				return tr.launch
			}})
		}
		for _, mode := range []uint32{0o775, 0o757, 0o777} {
			rows = append(rows, row{"launch folder mode " + itoaOct(mode), onFile(func(t *testing.T, tr *tree) { mustChmod(t, tr.launch, mode) })})
		}
		rows = append(rows, row{"launch folder is a symlink to a correct one", func(t *testing.T, tr *tree) string {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(tr.launch, link); err != nil {
				t.Fatal(err)
			}
			return link
		}})
		for _, mode := range []uint32{0o640, 0o444, 0o460, 0o400, 0o600} {
			rows = append(rows, row{"peer file mode " + itoaOct(mode), onFile(func(t *testing.T, tr *tree) { mustChmod(t, tr.peerFile, mode) })})
		}
		rows = append(rows,
			row{"peer file group is not the holder's", func(t *testing.T, tr *tree) string {
				setHolderGID(t, os.Getegid()+1)
				return tr.launch
			}},
			row{"peer file is a symlink", onFile(func(t *testing.T, tr *tree) {
				other := filepath.Join(t.TempDir(), "peer")
				writePeerFile(t, other, encodePeer(t, tr.peer))
				_ = os.Remove(tr.peerFile)
				if err := os.Symlink(other, tr.peerFile); err != nil {
					t.Fatal(err)
				}
			})},
			row{"peer file has two links", onFile(func(t *testing.T, tr *tree) {
				if err := os.Link(tr.peerFile, filepath.Join(tr.launch, "peer2")); err != nil {
					t.Fatal(err)
				}
			})},
			row{"peer file is a FIFO", onFile(func(t *testing.T, tr *tree) {
				_ = os.Remove(tr.peerFile)
				if err := unix.Mkfifo(tr.peerFile, 0o440); err != nil {
					t.Fatal(err)
				}
				mustChmod(t, tr.peerFile, 0o440)
			})},
			row{"peer file is a directory", onFile(func(t *testing.T, tr *tree) {
				_ = os.Remove(tr.peerFile)
				if err := os.Mkdir(tr.peerFile, 0o700); err != nil {
					t.Fatal(err)
				}
				mustChmod(t, tr.peerFile, 0o440)
			})},
			row{"peer file is absent", onFile(func(t *testing.T, tr *tree) {
				if err := os.Remove(tr.peerFile); err != nil {
					t.Fatal(err)
				}
			})},
			row{"peer file is empty", onFile(func(t *testing.T, tr *tree) { writePeerFile(t, tr.peerFile, nil) })},
			row{"peer file is MaxPeerFile+1 bytes", onFile(func(t *testing.T, tr *tree) {
				writePeerFile(t, tr.peerFile, []byte(strings.Repeat("a", wire.MaxPeerFile+1)))
			})},
			row{"peer file is not a peer file", onFile(func(t *testing.T, tr *tree) {
				writePeerFile(t, tr.peerFile, []byte("not a peer file\n"))
			})},
			row{"peer file names uid 0", onFile(func(t *testing.T, tr *tree) {
				writePeerFile(t, tr.peerFile, []byte(`{"version":1,"uid":0,"gid":1,"cgroup":"/system.slice/ataniqd.service"}`+"\n"))
			})},
		)
		for _, r := range rows {
			t.Run(r.name, func(t *testing.T) {
				tr := newTree(t, testPeer())
				dir := r.setup(t, tr)
				cfg := managedConfig(e, ref, dir)
				fds := openFDs(t)
				srv, err := New(cfg)
				if err == nil {
					srv.Close()
					t.Fatal("New accepted the folder")
				}
				t.Logf("refused: %v", err)
				if names := entries(t, tr.ctl); len(names) != 0 {
					t.Errorf("New left %v in ctl/", names)
				}
				if got := openFDs(t); got != fds {
					t.Errorf("%d descriptors are open, was %d", got, fds)
				}
			})
		}

		// The same judgements on owners and groups the test user cannot make.
		const launcher, holder, group = 0, 996, 995
		dirSt := func(f func(*unix.Stat_t)) *unix.Stat_t {
			st := &unix.Stat_t{Mode: unix.S_IFDIR | 0o755, Uid: launcher}
			f(st)
			return st
		}
		fileSt := func(f func(*unix.Stat_t)) *unix.Stat_t {
			st := &unix.Stat_t{Mode: unix.S_IFREG | 0o440, Uid: launcher, Gid: group, Nlink: 1, Size: 80}
			f(st)
			return st
		}
		ctlSt := func(f func(*unix.Stat_t)) *unix.Stat_t {
			st := &unix.Stat_t{Mode: unix.S_IFDIR | unix.S_ISGID | 0o750, Uid: holder, Gid: group}
			f(st)
			return st
		}
		for _, c := range []struct {
			name string
			err  error
			want bool // refused
		}{
			{"a correct launch folder", judgeLaunchDir(dirSt(func(*unix.Stat_t) {}), launcher), false},
			{"a launch folder owned by the holder", judgeLaunchDir(dirSt(func(s *unix.Stat_t) { s.Uid = holder }), launcher), true},
			{"a launch folder owned by another user", judgeLaunchDir(dirSt(func(s *unix.Stat_t) { s.Uid = 1234 }), launcher), true},
			{"a launch folder that is not a directory", judgeLaunchDir(dirSt(func(s *unix.Stat_t) { s.Mode = unix.S_IFREG | 0o755 }), launcher), true},
			{"a launch folder the group can write", judgeLaunchDir(dirSt(func(s *unix.Stat_t) { s.Mode |= 0o020 }), launcher), true},
			{"a correct peer file", judgePeerFile(fileSt(func(*unix.Stat_t) {}), launcher, group), false},
			{"a peer file owned by the holder", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Uid = holder }), launcher, group), true},
			{"a peer file owned by another user", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Uid = 1234 }), launcher, group), true},
			{"a peer file of the launcher in another group", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Gid = group + 1 }), launcher, group), true},
			{"a peer file that is a directory", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o440 }), launcher, group), true},
			{"a peer file with a sticky bit", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Mode |= unix.S_ISVTX }), launcher, group), true},
			{"a peer file of two links", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Nlink = 2 }), launcher, group), true},
			{"a peer file over the cap", judgePeerFile(fileSt(func(s *unix.Stat_t) { s.Size = wire.MaxPeerFile + 1 }), launcher, group), true},
			{"a correct ctl folder", judgeControlDir(ctlSt(func(*unix.Stat_t) {}), holder, group), false},
			{"a ctl folder owned by another user", judgeControlDir(ctlSt(func(s *unix.Stat_t) { s.Uid = 1234 }), holder, group), true},
			{"a ctl folder owned by the launcher", judgeControlDir(ctlSt(func(s *unix.Stat_t) { s.Uid = launcher }), holder, group), true},
			{"a ctl folder in another group", judgeControlDir(ctlSt(func(s *unix.Stat_t) { s.Gid = group + 1 }), holder, group), true},
			{"a ctl folder without the setgid bit", judgeControlDir(ctlSt(func(s *unix.Stat_t) { s.Mode = unix.S_IFDIR | 0o750 }), holder, group), true},
			{"a ctl folder that is not a directory", judgeControlDir(ctlSt(func(s *unix.Stat_t) { s.Mode = unix.S_IFSOCK | unix.S_ISGID | 0o750 }), holder, group), true},
		} {
			if got := c.err != nil; got != c.want {
				t.Errorf("%s: refused %v (%v), want %v", c.name, got, c.err, c.want)
			}
		}
	})

	t.Run("ScratchFolderRuleUnchanged", func(t *testing.T) {
		e, _ := newBase(t, "raw; say READY; wait")
		srv, err := New(e.cfg)
		if err != nil {
			t.Fatalf("a 0700 folder of this user is refused: %v", err)
		}
		for _, name := range []string{AttachSocket, ControlSocket} {
			var st unix.Stat_t
			if err := unix.Lstat(filepath.Join(e.dir, name), &st); err != nil {
				t.Fatal(err)
			}
			if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0o7777 != 0o600 {
				t.Errorf("%s has mode %o, want a socket of 0600", name, st.Mode)
			}
		}
		srv.Close()
		for _, mode := range []uint32{0o2750, 0o750} {
			mustChmod(t, e.dir, mode)
			if s, err := New(e.cfg); err == nil {
				s.Close()
				t.Errorf("the scratch rule accepted a folder of mode %04o", mode)
			}
			if names := entries(t, e.dir); len(names) != 0 {
				t.Errorf("a refused New left %v", names)
			}
		}
		mustChmod(t, e.dir, 0o700)
		for name, mod := range map[string]func(*Config){
			"no lock":             func(c *Config) { c.DaemonLock = "" },
			"no folder":           func(c *Config) { c.Dir = "" },
			"neither of the two":  func(c *Config) { c.Dir, c.DaemonLock = "", "" },
			"a launch auth alone": func(c *Config) { c.DaemonLock = ""; c.LaunchAuth = managedAuth(t) },
		} {
			cfg := e.cfg
			mod(&cfg)
			if s, err := New(cfg); err == nil {
				s.Close()
				t.Errorf("%s: New accepted the config", name)
			}
		}
	})

	t.Run("ConfigExclusive", func(t *testing.T) {
		e, _ := newBase(t, "raw; say READY; wait")
		ref := newManaged(t)
		tr := newTree(t, testPeer())
		for _, c := range []struct {
			name string
			mod  func(*Config)
		}{
			{"Dir is set", func(c *Config) { c.Dir = e.dir }},
			{"DaemonLock is set", func(c *Config) { c.DaemonLock = e.lockPath }},
			{"no LaunchAuth", func(c *Config) { c.LaunchAuth = nil }},
			{"a relative LaunchDir", func(c *Config) { c.Enrolled = &Enrolled{LaunchDir: "launch"} }},
			{"an empty LaunchDir", func(c *Config) { c.Enrolled = &Enrolled{} }},
			{"an unclean LaunchDir", func(c *Config) { c.Enrolled = &Enrolled{LaunchDir: tr.launch + "/../launch"} }},
			{"a LaunchDir with a trailing slash", func(c *Config) { c.Enrolled = &Enrolled{LaunchDir: tr.launch + "/"} }},
		} {
			t.Run(c.name, func(t *testing.T) {
				cfg := managedConfig(e, ref, tr.launch)
				c.mod(&cfg)
				fds := openFDs(t)
				srv, err := New(cfg)
				if err == nil {
					srv.Close()
					t.Fatal("New accepted the config")
				}
				t.Logf("refused: %v", err)
				if names := entries(t, tr.ctl); len(names) != 0 {
					t.Errorf("New left %v in ctl/", names)
				}
				if got := openFDs(t); got != fds {
					t.Errorf("%d descriptors are open, was %d", got, fds)
				}
			})
		}
		// And the same config, whole, is accepted: the slot was free.
		srv, err := New(managedConfig(e, ref, tr.launch))
		if err != nil {
			t.Fatalf("the correct config: %v", err)
		}
		srv.Close()
	})

	t.Run("ControlFolderRefused", func(t *testing.T) {
		e, _ := newBase(t, "raw; say READY; wait")
		ref := newManaged(t)
		for _, c := range []struct {
			name  string
			setup func(t *testing.T, tr *tree)
		}{
			{"mode 0750", func(t *testing.T, tr *tree) { mustChmod(t, tr.ctl, 0o750) }},
			{"mode 0700", func(t *testing.T, tr *tree) { mustChmod(t, tr.ctl, 0o700) }},
			{"mode 02770", func(t *testing.T, tr *tree) { mustChmod(t, tr.ctl, 0o2770) }},
			{"mode 02755", func(t *testing.T, tr *tree) { mustChmod(t, tr.ctl, 0o2755) }},
			{"mode 02700", func(t *testing.T, tr *tree) { mustChmod(t, tr.ctl, 0o2700) }},
			{"another group than the peer file names", func(t *testing.T, tr *tree) {
				p := tr.peer
				p.GID++
				writePeerFile(t, tr.peerFile, encodePeer(t, p))
			}},
			{"a symlink to a correct folder", func(t *testing.T, tr *tree) {
				other := filepath.Join(t.TempDir(), "ctl")
				if err := os.Mkdir(other, 0o700); err != nil {
					t.Fatal(err)
				}
				mustChmod(t, other, 0o2750)
				if err := os.Remove(tr.ctl); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(other, tr.ctl); err != nil {
					t.Fatal(err)
				}
			}},
			{"absent", func(t *testing.T, tr *tree) {
				if err := os.Remove(tr.ctl); err != nil {
					t.Fatal(err)
				}
			}},
			{"a regular file in it", func(t *testing.T, tr *tree) {
				if err := os.WriteFile(filepath.Join(tr.ctl, "x"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}},
			{"a stale control socket in it", func(t *testing.T, tr *tree) { makeSocket(t, tr.ctl, ControlSocket) }},
			{"a stale attach socket in it", func(t *testing.T, tr *tree) { makeSocket(t, tr.ctl, AttachSocket) }},
		} {
			t.Run(c.name, func(t *testing.T) {
				tr := newTree(t, testPeer())
				c.setup(t, tr)
				var before []os.FileInfo
				if fi, err := os.Lstat(tr.ctl); err == nil && fi.IsDir() {
					for _, n := range entries(t, tr.ctl) {
						info, err := os.Lstat(filepath.Join(tr.ctl, n))
						if err != nil {
							t.Fatal(err)
						}
						before = append(before, info)
					}
				}
				fds := openFDs(t)
				srv, err := New(managedConfig(e, ref, tr.launch))
				if err == nil {
					srv.Close()
					t.Fatal("New accepted the folder")
				}
				t.Logf("refused: %v", err)
				for _, b := range before {
					after, err := os.Lstat(filepath.Join(tr.ctl, b.Name()))
					if err != nil || !os.SameFile(b, after) {
						t.Errorf("the entry %s was removed or replaced (%v)", b.Name(), err)
					}
				}
				if got := openFDs(t); got != fds {
					t.Errorf("%d descriptors are open, was %d", got, fds)
				}
			})
		}
		// None of these held the session's subscriber slot.
		tr := newTree(t, testPeer())
		srv, err := New(managedConfig(e, ref, tr.launch))
		if err != nil {
			t.Fatalf("the correct folder after the refusals: %v", err)
		}
		srv.Close()
	})

	t.Run("SocketsModeAndGroup", func(t *testing.T) {
		m := newManaged(t)
		check := func() {
			for _, name := range []string{AttachSocket, ControlSocket} {
				var st unix.Stat_t
				if err := unix.Lstat(filepath.Join(m.sockets(), name), &st); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if st.Mode&unix.S_IFMT != unix.S_IFSOCK || st.Mode&0o7777 != 0o660 || st.Uid != euid32() || st.Gid != m.tree.peer.GID {
					t.Errorf("%s: mode %o owner %d group %d, want a socket of 0660, owner %d, group %d",
						name, st.Mode, st.Uid, st.Gid, euid32(), m.tree.peer.GID)
				}
			}
		}
		check()
		if err := m.e.srv.Close(); err != nil {
			t.Fatal(err)
		}
		if names := entries(t, m.sockets()); len(names) != 0 {
			t.Fatalf("Close left %v in ctl/", names)
		}
	})

	t.Run("AdmissionBeforeRead", func(t *testing.T) {
		m := newManaged(t)
		all := refusals()
		for _, a := range all {
			m.refuseBoth(a)
		}
		reads, opened, closes := m.peers.counts()
		if reads != 2*len(all) || closes != opened {
			t.Errorf("%d peer reads for %d refusals on two sockets; %d peers opened, %d closed", reads, len(all), opened, closes)
		}
		if got, want := m.e.count(cntControlPeer), uint64(len(all)); got != want {
			t.Errorf("%s is %d, want %d", cntControlPeer, got, want)
		}
		if got, want := m.e.count(cntRefusedUID), uint64(len(all)); got != want {
			t.Errorf("%s is %d, want %d", cntRefusedUID, got, want)
		}
		// An admitted peer's Peer is closed too, when the connection is done.
		p := m.control(m.daemon())
		(&dconn{t: t, r: m.rig, c: p.client, rd: wire.NewReader(p.client, wire.ControlResponses)}).handshake()
		p.client.Close()
		<-p.done
		if _, opened, closes := m.peers.counts(); opened != closes {
			t.Errorf("%d peers opened, %d closed", opened, closes)
		}
	})

	t.Run("ScratchSeamsUnused", func(t *testing.T) {
		m := newManaged(t)
		// Admitted and refused, over the pipes and over the real sockets.
		for _, a := range refusals() {
			m.refuseBoth(a)
		}
		d := m.dialDaemon()
		d.handshake()
		m.peers.set(func(f *peercred.Fake) { f.Err, f.ByConn = nil, nil })
		for _, name := range []string{ControlSocket, AttachSocket} {
			conn, err := sockDial(m.sockets(), name)
			if err != nil {
				t.Fatal(err)
			}
			if name == ControlSocket {
				d := &dconn{t: t, r: m.rig, c: conn, rd: wire.NewReader(conn, wire.ControlResponses)}
				_ = conn.SetDeadline(time.Now().Add(patience))
				d.handshake()
			}
			conn.Close()
		}
		m.peers.set(func(f *peercred.Fake) { f.ByConn = nil; f.Cred.UID = euid32() })
		for _, name := range []string{ControlSocket, AttachSocket} {
			conn, err := sockDial(m.sockets(), name)
			if err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(patience))
			var b [1]byte
			if _, err := conn.Read(b[:]); err == nil {
				t.Errorf("%s: the holder said something to a peer of its own user", name)
			}
			conn.Close()
		}
		if n := m.seamUsed.Load(); n != 0 {
			t.Errorf("the scratch seams were called %d times", n)
		}
	})

	t.Run("PeerReadOnceAtNew", func(t *testing.T) {
		m := newManaged(t)
		old := m.daemon()
		other := m.tree.peer
		other.UID++
		other.Cgroup = "/system.slice/other.service"
		writePeerFile(t, m.tree.peerFile, encodePeer(t, other))
		// The daemon of the file New read is still admitted ...
		d := m.control(old)
		cdial := &dconn{t: t, r: m.rig, c: d.client, rd: wire.NewReader(d.client, wire.ControlResponses)}
		cdial.handshake()
		// ... and the one of the new file is not.
		m.refuseBoth(admission{name: "the daemon of the rewritten file", code: "uid", cred: func(*mrig) peercred.Cred {
			return peercred.Cred{UID: other.UID, GID: other.GID, PID: os.Getpid(), Cgroup: other.Cgroup}
		}})
	})
}

// itoaOct formats a mode in octal for a case name.
func itoaOct(m uint32) string { return "0" + strconv.FormatUint(uint64(m), 8) }

// managedAuth is a LaunchAuth for the config of the tests.
func managedAuth(t *testing.T) *LaunchAuth {
	t.Helper()
	return &LaunchAuth{Binding: cf01Binding(), Secret: cf01Secret(), Nonce: &seqReader{next: 0x80}}
}

// managedConfig is the config of a managed holder over the launch folder dir,
// on the session of base, with the pieces a managed holder needs from ref.
func managedConfig(base *env, ref *mrig, dir string) Config {
	cfg := base.cfg
	cfg.Dir, cfg.DaemonLock = "", ""
	cfg.Enrolled = &Enrolled{LaunchDir: dir}
	cfg.Peers = ref.peers
	cfg.LaunchAuth = ref.e.cfg.LaunchAuth
	cfg.Launch, cfg.holderHello = ref.e.cfg.Launch, ref.e.cfg.holderHello
	return cfg
}
