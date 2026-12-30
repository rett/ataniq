//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	_ "unsafe" // for go:linkname

	"golang.org/x/sys/unix"

	"ataniq/internal/clientapi"
	"ataniq/internal/controljournal"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/ptyhost"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadlock"
	"ataniq/internal/leadunit"
	"ataniq/internal/peercred"
	"ataniq/internal/terminalconsole/sessionpane"
)

// The tests of this file restart the daemon many times over a holder that runs
// on. The daemons are the composed ones, one after the other in the test's own
// process, so that whatever one of them leaves behind is still there to be
// counted. Each holder is a process of its own: this test binary, started once
// more, with the holder's real service, a real terminal and real sockets. The
// daemons reach it with their own dial and their own checks, and every
// connection's peer is read from the kernel. Made up are only the launcher, and
// the account and the control group of a process, which a test cannot give one:
// rmPeers says them for the process that the kernel names.
//
// An impostor is a process of this kind too.

// rmLimit is how long a test waits for something that must happen. Only a
// fault takes so long.
const rmLimit = 30 * time.Second

// holderLauncherUID is the account that must own a holder's launch folder. It
// is root's, and a variable for tests only. A holder process of this file sets
// it to the test's own account, which made the folder.
//
//go:linkname holderLauncherUID ataniq/internal/leadholder/serve.launcherUID
var holderLauncherUID uint32

func rmUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for end := time.Now().Add(rmLimit); !done(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited too long: %s", what)
		}
	}
}

// ---- who a process is ----

// rmPeer is the account and the control group that a process is said to have.
type rmPeer struct {
	UID    uint32
	Cgroup string
}

// rmPeers reads the peer of a connection from the kernel and then says the
// account and the control group that the table has for its process number. Like
// /proc, the table knows numbers only: a process that got the number of an
// ended one would be found under it. Whether the peer itself still runs is the
// kernel's word. A process that is not in the table is what it is.
type rmPeers struct {
	mu    sync.Mutex
	table map[int]rmPeer
	seen  map[int]bool
	// gate, while it is locked, holds up every read.
	gate sync.RWMutex
}

func (r *rmPeers) set(pid int, p rmPeer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.table == nil {
		r.table = map[int]rmPeer{}
	}
	r.table[pid] = p
}

// met returns the processes that were at the other end since the last call.
func (r *rmPeers) met() map[int]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := r.seen
	r.seen = nil
	return seen
}

func (r *rmPeers) Read(c net.Conn) (peercred.Peer, error) {
	r.gate.RLock()
	defer r.gate.RUnlock()
	p, err := peercred.New().Read(c)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.seen == nil {
		r.seen = map[int]bool{}
	}
	r.seen[p.PID()] = true
	if as, ok := r.table[p.PID()]; ok {
		return rmKnown{p, as}, nil
	}
	return p, nil
}

type rmKnown struct {
	peercred.Peer
	as rmPeer
}

func (p rmKnown) UID() uint32 { return p.as.UID }

func (p rmKnown) Cgroup() (string, error) {
	if _, err := p.Peer.Cgroup(); err != nil {
		return "", err
	}
	return p.as.Cgroup, nil
}

// rmDaemon is what a holder's peer file and the tables say of the daemon.
var rmDaemon = rmPeer{UID: mrDaemonUID, Cgroup: mrCgroup}

// ---- the processes ----

const (
	rmEnv     = "ATANIQ_TEST_RESTART_MANY"
	rmHolder  = "holder"  // serves a lead
	rmCaller  = "caller"  // calls a holder, as a daemon does
	rmListen  = "listen"  // makes its descriptor 3 a listener and ends
	rmConnect = "connect" // connects its descriptor 3 to a holder and ends
)

// rmConfig is the first line that a process reads. It says which secret the
// process has and does not hold it.
type rmConfig struct {
	Dir     string // the holder's launch folder
	Base    string // a folder of the holder's own
	Binding wire.LaunchBinding
	Guess   bool // the process does not know the launch's secret
	Peers   map[int]rmPeer
}

func (c rmConfig) secret() []byte {
	if c.Guess {
		return bytes.Clone(pk4OtherSecret)
	}
	return bytes.Clone(secretMarker)
}

// TestHelperRestartMany is the body of every process that the tests of this
// file start. It ends with its input, and so with the test that started it,
// however that one ends.
func TestHelperRestartMany(t *testing.T) {
	kind := os.Getenv(rmEnv)
	if kind == "" {
		t.Skip("helper process only")
	}
	in := bufio.NewReader(os.Stdin)
	line, err := in.ReadBytes('\n')
	var cfg rmConfig
	if err == nil {
		err = json.Unmarshal(line, &cfg)
	}
	ctl := filepath.Join(cfg.Dir, wire.ControlFolderName)
	var answer func(verb, rest string) string
	switch {
	case err != nil:
	case kind == rmHolder:
		answer, err = rmServe(cfg)
	case kind == rmCaller:
		answer = func(string, string) string {
			conn, err := rmDial(ctl)
			if err != nil {
				return err.Error()
			}
			defer conn.Close()
			return rmTalk(conn, cfg.Binding, cfg.secret())
		}
	case kind == rmListen:
		err = unix.Listen(3, 16)
	case kind == rmConnect:
		err = rmConnectTo(3, ctl)
	default:
		err = fmt.Errorf("no such process: %s", kind)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
	if answer == nil {
		os.Exit(0)
	}
	fmt.Println("ready")
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			os.Exit(0)
		}
		verb, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		fmt.Println(answer(verb, rest))
	}
}

// rmCounts is what a holder process says of itself.
type rmCounts struct {
	Files, Goroutines int
	Served            int  // the status answers that a proven daemon got
	Proven            bool // a daemon has proven itself
	Got               []string
}

// rmServe runs the holder's service over a terminal without a program.
func rmServe(cfg rmConfig) (func(verb, rest string) string, error) {
	holderLauncherUID = uint32(os.Geteuid())
	for _, name := range []string{"log", "state"} {
		if err := os.MkdirAll(filepath.Join(cfg.Base, name), 0o700); err != nil {
			return nil, err
		}
	}
	log, err := eventlog.Open(filepath.Join(cfg.Base, "log"), eventlog.Options{})
	if err != nil {
		return nil, err
	}
	master, terminal, err := rmTerminal()
	if err != nil {
		return nil, err
	}
	sess, err := session.Start(session.Config{Role: cfg.Binding.Role, Epoch: strconv.FormatUint(cfg.Binding.Epoch, 10),
		AdoptedMaster: master, Cols: 100, Rows: 30, RoleLock: filepath.Join(cfg.Base, "lead.lock"),
		StateDir: filepath.Join(cfg.Base, "state"), Log: log, PTY: ptyhost.Config{NoCgroup: true}})
	if err != nil {
		return nil, err
	}
	peers := &rmPeers{table: cfg.Peers}
	d := &rmDeliverer{sess: sess, terminal: terminal}
	var served atomic.Int64
	var proven atomic.Bool
	srv, err := serve.New(serve.Config{Session: sess, Enrolled: &serve.Enrolled{LaunchDir: cfg.Dir}, Peers: peers,
		Lead: cfg.Binding.Role, Epoch: cfg.Binding.Epoch, Runtime: "sample", RuntimeVersion: "1", Log: log,
		LaunchAuth:   &serve.LaunchAuth{Binding: cfg.Binding, Secret: cfg.secret()},
		DaemonProven: func(serve.ProvenKind) { proven.Store(true) },
		StatusServed: func(wire.StartPhase) { served.Add(1) },
		InjectConfig: serve.InjectConfig{Deliverer: d, TakesMessages: func() bool { return true }}})
	if err != nil {
		return nil, err
	}
	for _, p := range []wire.StartPhase{wire.StartPreparing, wire.StartLaunched, wire.StartReported, wire.StartJudged, wire.StartReleased} {
		if err := srv.SetStart(wire.StartStatus{Phase: p}); err != nil {
			return nil, err
		}
	}
	before := runtime.NumGoroutine()
	go func() {
		fmt.Fprintln(os.Stderr, "the service ended:", srv.Serve())
		os.Exit(4)
	}()
	// The service runs with a goroutine for each of its two sockets and one for
	// its times. With them the process has what it has between two daemons.
	for end := time.Now().Add(rmLimit); runtime.NumGoroutine() < before+4; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			return nil, errors.New("the service does not start")
		}
	}
	return func(verb, rest string) string {
		switch verb {
		case "peer":
			number, as, _ := strings.Cut(rest, " ")
			pid, err := strconv.Atoi(number)
			var p rmPeer
			if err == nil {
				err = json.Unmarshal([]byte(as), &p)
			}
			if err != nil {
				return err.Error()
			}
			peers.set(pid, p)
		case "hold":
			peers.gate.Lock()
		case "go":
			peers.gate.Unlock()
		case "count":
			c := rmCounts{Files: rmFiles(), Goroutines: runtime.NumGoroutine(), Served: int(served.Load()), Proven: proven.Load(), Got: d.all()}
			b, err := json.Marshal(c)
			if err != nil {
				return err.Error()
			}
			return string(b)
		}
		return "ok"
	}, nil
}

// rmDeliverer writes a message to the terminal, as a program that shows what it
// is told does.
type rmDeliverer struct {
	sess     *session.Session
	terminal *os.File
	mu       sync.Mutex
	got      []string
}

func (d *rmDeliverer) all() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string{}, d.got...)
}

func (d *rmDeliverer) Deliver(ctx context.Context, id, text string) wire.InjectResult {
	d.mu.Lock()
	d.got = append(d.got, id)
	d.mu.Unlock()
	at := func() (pos uint64) {
		d.sess.Screen(func(_ *sessionpane.Pane, p uint64) { pos = p })
		return pos
	}
	from := at()
	n, err := d.terminal.WriteString("\n" + text)
	// It is submitted once the holder's screen shows it.
	for err == nil && at() < from+uint64(n) {
		time.Sleep(time.Millisecond)
		err = ctx.Err()
	}
	if err != nil {
		return wire.InjectResult{Outcome: wire.InjectOutcomeUncertain, Reason: wire.InjectReasonDied, Written: wire.InjectWrittenUnknown}
	}
	return wire.InjectResult{Outcome: wire.InjectOutcomeSubmitted, Written: wire.InjectWrittenWhole}
}

// rmTerminal opens a terminal and returns its two ends.
func rmTerminal() (master, terminal *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(fd), "master")
	n := 0
	if err = unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err == nil {
		n, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
	}
	if err == nil {
		terminal, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	}
	if err != nil {
		master.Close()
	}
	return master, terminal, err
}

// rmFiles counts the open descriptors of this process.
func rmFiles() int {
	names, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	return len(names) - 1 // without the one that reads the folder
}

// rmConnectTo connects a socket to the control socket in a ctl/ folder. The
// folder's own path may be too long for a socket's address.
func rmConnectTo(fd int, ctl string) error {
	return rmAt(ctl, func(dir string) error {
		return unix.Connect(fd, &unix.SockaddrUnix{Name: dir + "/" + managedControlSocket})
	})
}

// rmAt calls f with a short path of the folder.
func rmAt(folder string, f func(string) error) error {
	dir, err := os.Open(folder)
	if err != nil {
		return err
	}
	defer dir.Close()
	return f(fmt.Sprintf("/proc/self/fd/%d", dir.Fd()))
}

// rmSocket is a new socket that no process has named or connected yet.
func rmSocket() (*os.File, error) {
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), "socket"), nil
}

func rmDial(ctl string) (net.Conn, error) {
	f, err := rmSocket()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := rmConnectTo(int(f.Fd()), ctl); err != nil {
		return nil, err
	}
	return net.FileConn(f)
}

// What a caller gets of a holder, beside a refusal's code.
const (
	rmClosed = "closed without a byte"
	rmStatus = "a status"
)

// rmTalk asks the holder at the other end for its status as a daemon does, and
// says what came back. Unlike the daemon's own client it goes on when the
// holder's proof is not good under its secret, and then sends a proof of its
// own that is well made and made with that secret.
func rmTalk(conn net.Conn, binding wire.LaunchBinding, secret []byte) string {
	conn.SetDeadline(time.Now().Add(rmLimit))
	frames := wire.NewReader(conn, wire.ControlResponses)
	next := func() ([]byte, string) {
		f, err := frames.Next()
		switch {
		case err == nil:
		case errors.Is(err, io.EOF), errors.Is(err, unix.ECONNRESET):
			return nil, rmClosed
		default:
			return nil, "no answer: " + err.Error()
		}
		if r, err := wire.DecodeResponse(f.Payload); err == nil && !r.OK {
			return nil, "refused: " + r.Code
		}
		return f.Payload, ""
	}
	// A write fails if the holder has closed the connection. What it said
	// before is still there to be read.
	send := func(p []byte, err error) error {
		if err == nil {
			wire.Write(conn, wire.ControlRequests, wire.TypeRequest, p)
		}
		return err
	}
	offer, err := wire.NewLaunchAuthOffer(wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, binding, bytes.Repeat([]byte{7}, wire.LaunchAuthNonceSize))
	if err == nil {
		err = send(wire.EncodeLaunchAuthOffer(offer))
	}
	if err != nil {
		return err.Error()
	}
	p, end := next()
	if end != "" {
		return end
	}
	hello, err := wire.DecodeLaunchAuthHello(p)
	if err != nil {
		return err.Error()
	}
	if wire.VerifyLaunchAuthHello(secret, offer, hello) != nil {
		nonce, err := hex.DecodeString(hello.HolderNonce)
		if err == nil {
			hello, err = wire.SealLaunchAuthHello(secret, offer, wire.ControlHello{Build: hello.Build, Packs: hello.Packs,
				HookFrames: hello.HookFrames, Session: hello.Session, SpecDigest: hello.SpecDigest}, nonce)
		}
		if err != nil {
			return err.Error()
		}
	}
	proof, err := wire.SealLaunchAuthProof(secret, offer, hello)
	if err == nil {
		err = send(wire.EncodeLaunchAuthProof(proof))
	}
	if err == nil {
		err = send(wire.EncodeRequest(wire.Request{Op: wire.OpStatus, Epoch: binding.Epoch}))
	}
	if err != nil {
		return err.Error()
	}
	if p, end = next(); end != "" {
		return strings.Replace(end, rmClosed, "closed after the hello", 1)
	}
	if r, err := wire.DecodeResponse(p); err != nil || r.Status == nil {
		return "an answer that is no status"
	}
	return rmStatus
}

// rmProcess is a process of this file, from the outside.
type rmProcess struct {
	t    *testing.T
	pid  int
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *os.File
	r    *bufio.Reader
	said mrDLog // all that it wrote
	once sync.Once
}

func rmCommand(kind string, cfg rmConfig) (*exec.Cmd, []byte, error) {
	line, err := json.Marshal(cfg)
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperRestartMany$")
	cmd.Env = append(os.Environ(), rmEnv+"="+kind)
	return cmd, append(line, '\n'), err
}

func rmStart(t *testing.T, kind string, cfg rmConfig) *rmProcess {
	t.Helper()
	cmd, line, err := rmCommand(kind, cfg)
	if err != nil {
		t.Fatal(err)
	}
	p := &rmProcess{t: t, cmd: cmd}
	cmd.Stderr = &p.said
	out, err := cmd.StdoutPipe()
	if err == nil {
		p.in, err = cmd.StdinPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		t.Fatal(err)
	}
	p.pid, p.out, p.r = cmd.Process.Pid, out.(*os.File), bufio.NewReader(out)
	t.Cleanup(p.end)
	if got := p.line(strings.TrimSuffix(string(line), "\n")); got != "ready" {
		t.Fatalf("the %s process said %q\n%s", kind, got, &p.said)
	}
	return p
}

// line writes a line to the process and returns the one it answers with.
func (p *rmProcess) line(s string) string {
	p.t.Helper()
	p.out.SetReadDeadline(time.Now().Add(rmLimit))
	_, err := io.WriteString(p.in, s+"\n")
	var ans string
	if err == nil {
		ans, err = p.r.ReadString('\n')
	}
	io.WriteString(&p.said, ans)
	if err != nil {
		p.t.Fatalf("no answer from a process: %v\n%s", err, &p.said)
	}
	return strings.TrimSuffix(ans, "\n")
}

// end ends the process and searches all that it wrote.
func (p *rmProcess) end() {
	p.once.Do(func() {
		p.in.Close()
		late := time.AfterFunc(rmLimit, func() { p.cmd.Process.Kill() })
		defer late.Stop()
		if err := p.cmd.Wait(); err != nil {
			p.t.Errorf("a process ended with %v\n%s", err, &p.said)
		}
		wantNoMarker(p.t, "the output of a process", p.said.String())
	})
}

func (p *rmProcess) ok(s string) {
	p.t.Helper()
	if ans := p.line(s); ans != "ok" {
		p.t.Fatalf("a process said %q", ans)
	}
}

func (p *rmProcess) count() (c rmCounts) {
	p.t.Helper()
	if err := json.Unmarshal([]byte(p.line("count")), &c); err != nil {
		p.t.Fatal(err)
	}
	return c
}

// knows tells a holder process who the process with this number is said to be.
func (p *rmProcess) knows(pid int, as rmPeer) {
	p.t.Helper()
	b, err := json.Marshal(as)
	if err != nil {
		p.t.Fatal(err)
	}
	p.ok(fmt.Sprintf("peer %d %s", pid, b))
}

// rmGone runs a process that does one thing to the socket and ends, and
// returns the number that it had. The socket stays open in the test: whoever
// is at its other end still finds the ended process as its peer.
func rmGone(t *testing.T, kind string, cfg rmConfig, socket *os.File) int {
	t.Helper()
	cmd, line, err := rmCommand(kind, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin, cmd.ExtraFiles = bytes.NewReader(line), []*os.File{socket}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the %s process: %v\n%s", kind, err, out)
	}
	return cmd.Process.Pid
}

// ---- the host ----

// rmHost is an rsHost whose holders are processes and whose daemons dial them.
type rmHost struct {
	*rsHost
	whole *testing.T // the test that all of its daemons are subtests of
	root  string     // the folder that the daemons' walk starts from
	peers rmPeers    // the peers of the daemons' connections
	bases int
	sends int // so far
}

func newRMHost(t *testing.T) *rmHost {
	t.Helper()
	h := &rmHost{whole: t, root: t.TempDir(), rsHost: newRSHost(t)}
	h.run = filepath.Join(mrTemp(t), "r")
	t.Cleanup(func() {
		// No file of a holder has the secret either.
		err := filepath.WalkDir(h.root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			b, err := os.ReadFile(path)
			wantNoMarker(t, filepath.Base(path), string(b))
			return err
		})
		if err != nil {
			t.Error(err)
		}
	})
	return h
}

// in runs f as a subtest, so that what a daemon's rig opens for it is closed
// when f ends.
func (h *rmHost) in(name string, f func(t *testing.T)) {
	h.t.Helper()
	was := h.t
	ok := was.Run(name, func(t *testing.T) {
		h.t, h.r.t = t, t
		t.Cleanup(func() { h.t, h.r.t = was, was })
		f(t)
	})
	if !ok {
		was.FailNow()
	}
}

// ready makes the daemon dial the holders' sockets itself, and offer sends.
func (h *rmHost) ready(conns chan net.Conn) func(*handoverRun) {
	return func(x *handoverRun) {
		withDesk(conns)(x)
		x.cfg.sendPermit = func() error { return nil }
		var own func(context.Context, string, string) (holderDialer, error)
		seams, composed := x.cfg.driveSeams, x.cfg.composed
		x.cfg.driveSeams = func(d *managedDrive) { own = d.openDial; seams(d); d.openDial = own }
		x.cfg.composed = func(m *managedDaemon) {
			composed(m)
			me := uint32(os.Getuid())
			m.holderSockets = dialConfig{Root: h.root, InstanceRun: "/r", Inst16: dtInst16, RootUID: me, DaemonUID: mrDaemonUID,
				DaemonGID: uint32(os.Getgid()), Peers: &h.peers, Clock: m.Clock, DialTimeout: managedDialTimeout, Retry: managedDialRetry,
				Fstat: func(fd int, st *unix.Stat_t) error {
					err := unix.Fstat(fd, st)
					if st.Mode&0o7777 == ctlMode {
						st.Uid = dtOwner
					}
					return err
				}}
		}
	}
}

// folder makes the launch folder of a holder's unit as the launcher does.
func (h *rmHost) folder(holder string) string {
	h.t.Helper()
	stem, ok := launchStem(holder)
	if !ok {
		h.t.Fatalf("no holder's unit: %s", holder)
	}
	dir := filepath.Join(h.root, "r", dtInst16, launchHolderFolder, stem)
	ctl := filepath.Join(dir, wire.ControlFolderName)
	peer, err := wire.EncodeEnrolledPeer(wire.EnrolledPeer{Version: 1, UID: rmDaemon.UID, GID: uint32(os.Getegid()), Cgroup: rmDaemon.Cgroup})
	if err == nil {
		err = os.MkdirAll(ctl, 0o755)
	}
	for p := ctl; err == nil && p != h.root; p = filepath.Dir(p) {
		err = os.Chmod(p, 0o755)
	}
	if err == nil {
		err = unix.Chmod(ctl, ctlMode)
	}
	if file := filepath.Join(dir, wire.PeerFileName); err == nil {
		if err = os.WriteFile(file, peer, 0o440); err == nil {
			err = os.Chmod(file, 0o440)
		}
	}
	if err != nil {
		h.t.Fatal(err)
	}
	return dir
}

func (l rsLead) unit() rmPeer { return rmPeer{UID: dtOwner, Cgroup: "/test.slice/" + l.holder} }

func (h *rmHost) config(dir string, l rsLead) rmConfig {
	h.bases++
	return rmConfig{Dir: dir, Base: filepath.Join(h.root, fmt.Sprintf("own%d", h.bases)), Binding: l.fake.binding,
		Peers: map[int]rmPeer{os.Getpid(): rmDaemon}}
}

// serve starts the process of the lead's holder. It ends with the test t.
func (h *rmHost) serve(t *testing.T, l rsLead) *rmProcess {
	t.Helper()
	p := rmStart(t, rmHolder, h.config(h.folder(l.holder), l))
	h.peers.set(p.pid, l.unit())
	return p
}

// runs counts the runs of a daemon that the control journal has.
func (x *handoverRun) runs() (n int) {
	x.t.Helper()
	j := x.m.journal
	j.mu.Lock()
	defer j.mu.Unlock()
	err := controljournal.Replay(io.NewSectionReader(j.history, 0, j.size), func(r controljournal.Record) error {
		if r.Kind == controljournal.KindRun {
			n++
		}
		return nil
	})
	if err != nil {
		x.t.Fatal(err)
	}
	return n
}

// owned checks that the daemon is the lead's one owner: it has the secret and
// both locks, and the registry has the units of this launch open and no others.
// Nothing is to be closed any more.
func (h *rmHost) owned(x *handoverRun, l rsLead) {
	h.t.Helper()
	if !x.has(l) {
		h.t.Fatal("the daemon does not have the lead's secret")
	}
	for _, path := range []string{leadlock.DaemonPath(h.r.state), SocketLockPath(h.run)} {
		lock, err := leadlock.Acquire(path)
		if err == nil {
			lock.Release()
		}
		if !errors.Is(err, leadlock.ErrHeld{}) {
			h.t.Fatalf("another daemon could have the lead: %v", err)
		}
	}
	open, err := x.m.reg.OpenDispatches()
	if err != nil || len(open) != 2 || open[0].Launch != l.id || open[1].Launch != l.id || open[0].Role != l.role || open[1].Role != l.role {
		h.t.Fatalf("open units: %v, %v", open, err)
	}
	if n := x.m.drive.closer.left(); n != 0 {
		h.t.Fatalf("%d leads are still to be closed", n)
	}
}

// busy reports whether the holder has not yet noticed that an earlier viewer
// has gone.
func rmBusy(err error) bool {
	var r *pk4RefusalError
	return errors.As(err, &r) && r.Code == wire.CodeBusy
}

// shows opens a new view of the lead and checks that its first picture ends
// with the text.
func (h *rmHost) shows(x *handoverRun, l rsLead, text string) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), rmLimit)
	defer cancel()
	view, err := x.m.viewRelay.cfg.Holders.ViewHolder(ctx, h.r.owner(), string(h.r.target(l.project)))
	if err != nil {
		h.t.Fatal(err)
	}
	ticket, err := wire.NewTicket()
	if err != nil {
		h.t.Fatal(err)
	}
	bind := wire.AttachBinding{DeskConn: strings.Repeat("1", 64), Launch: view.Launch}
	rmUntil(h.t, "the holder takes a viewer", func() bool {
		if err = view.Ticket(ctx, ticket, bind); err != nil && !rmBusy(err) {
			h.t.Fatal(err)
		}
		return err == nil
	})
	conn, err := view.Dial(ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(rmLimit))
	hello, err := wire.EncodeHello(wire.Hello{Version: wire.ProtocolVersion, Ticket: ticket, Bind: &bind, Name: "a test", Columns: 100, Rows: 30})
	if err == nil {
		err = wire.Write(conn, wire.ToHolder, wire.TypeHello, hello)
	}
	for frames := wire.NewReader(conn, wire.ToClient); err == nil; {
		var f wire.Frame
		if f, err = frames.Next(); err != nil || f.Type != wire.TypeSnapshot {
			continue
		}
		wantNoMarker(h.t, "the picture", string(f.Payload))
		_, picture, err := wire.DecodeSnapshot(f.Payload)
		pane := sessionpane.New(100, 30, sessionpane.Options{})
		defer pane.Close()
		if err == nil {
			err = pane.Restore(picture)
		}
		if err != nil {
			h.t.Fatal(err)
		}
		if screen := strings.TrimSpace(pane.TextSnapshot().Text); !strings.HasSuffix(screen, text) {
			h.t.Fatalf("the last line is not %q:\n%s", text, screen)
		}
		return
	}
	h.t.Fatalf("no picture: %v", err)
}

// send sends one message to the lead from the owner's desk.
func (h *rmHost) send(x *handoverRun, conns chan net.Conn, l rsLead, id, text string) {
	h.t.Helper()
	// A desk may ask for six windows in a real hour, however many daemons there
	// are in it. After that the owner takes the next desk.
	p := h.r.owner()
	p.ClientID = fmt.Sprintf("desk:number%d", h.sends/deskcontrol.DefaultRequestsPerHour)
	h.sends++
	server, conn := net.Pipe()
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(rmLimit))
	conns <- mrConn{server, p}
	d := &rsDesk{x: x, conn: conn, r: bufio.NewReader(conn)}
	if ans := d.line(`{"protocol":"ataniq.client/2","request_id":"o","frame":"open","kind":"control"}`); strings.Contains(ans, `"error"`) {
		h.t.Fatalf("the open frame: %s", ans)
	}
	info, err := x.m.desk.Request(p, x.m.desk.State(p).Conn, deskcontrol.WindowRequest{Ops: []deskcontrol.Op{deskcontrol.OpSend},
		Targets: x.m.targetsOf(p), Nonce: cgNonce})
	if err != nil {
		h.t.Fatal(err)
	}
	out, err := x.m.desk.DecideVerified(info.ID, true, fixtureDecision)
	if err != nil {
		h.t.Fatal(err)
	}
	epoch := out.Window.Epoch
	rmUntil(h.t, "the message is sent", func() bool {
		ans := d.ask(l, epoch, clientapi.OpLeadSend, fmt.Sprintf(`"command_id":%q,"text":%q`, id, text))
		wantNoMarker(h.t, "an answer to the desk", ans)
		// The daemon gives the holder a short real time to say that it takes
		// messages. If a busy machine misses it, nothing was admitted.
		if strings.Contains(ans, `"`+clientapi.SendRefusedNotOffered+`"`) {
			return false
		}
		if !strings.Contains(ans, `"result":"done"`) {
			h.t.Fatalf("the send: %s\nlog:\n%s", ans, x.log)
		}
		return true
	})
}

// ---- a check that ends too late ----

type rmEvent struct {
	once sync.Once
	ch   chan struct{}
}

func newRMEvent() *rmEvent { return &rmEvent{ch: make(chan struct{})} }

func (e *rmEvent) happens() { e.once.Do(func() { close(e.ch) }) }

func (e *rmEvent) wait(t *testing.T, what string) {
	select {
	case <-e.ch:
	case <-time.After(rmLimit):
		t.Errorf("waited too long: %s", what)
	}
}

// lateClock is the clock of a daemon that checks two leads. The check of one
// of them gets every answer in time and passes, and then does not come back:
// the last thing that a check does is to end its own time limit, and the clock
// holds that up.
type lateClock struct {
	*leadunit.FakeClock
	mu   sync.Mutex
	slow <-chan struct{} // the end of the context of the check that is held up

	passed  *rmEvent // that check has passed and is held up
	waiting *rmEvent // the start waits for all checks, with a limit
	last    *rmEvent // the start has gone on to the last step of a lead
	goOn    *rmEvent // the check may come back
}

func newLateClock(c *leadunit.FakeClock) *lateClock {
	return &lateClock{FakeClock: c, passed: newRMEvent(), waiting: newRMEvent(), last: newRMEvent(), goOn: newRMEvent()}
}

func (c *lateClock) holdUp(ctx context.Context) {
	c.mu.Lock()
	c.slow = ctx.Done()
	c.mu.Unlock()
}

func (c *lateClock) Sleep(ctx context.Context, d time.Duration) error {
	switch d {
	case reattachAllBound:
		over := c.After(d)
		c.waiting.happens()
		select {
		case <-over:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	case reattachStepBound:
		c.last.happens()
	}
	err := c.FakeClock.Sleep(ctx, d)
	c.mu.Lock()
	slow := c.slow != nil && c.slow == ctx.Done()
	c.mu.Unlock()
	if slow {
		c.passed.happens()
		<-c.goOn.ch
	}
	return err
}

// rmChecks counts the checks of leads that have not returned. The daemon says
// it nowhere, so it is read from the stacks of the goroutines.
func rmChecks() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			buf = buf[:n]
			break
		}
		buf = make([]byte, 2*len(buf))
	}
	count := 0
	for g := range strings.SplitSeq(string(buf), "\n\n") {
		if strings.Contains(g, "(*reattacher).checkAll.func") && strings.Contains(g, "sync.(*WaitGroup).Go") {
			count++
		}
	}
	return count
}

// late makes the check of the lead slow come back only when the start has
// stopped waiting for it, but is not yet done with the lead first: a stop that
// is under way holds that one's role. The function it returns waits until all
// of this has happened.
func (h *rmHost) late(x *handoverRun, first, slow rsLead) (wait func()) {
	t, clock := h.t, newLateClock(h.clock)
	x.cfg.Clock = clock
	seams := x.cfg.driveSeams
	x.cfg.driveSeams = func(d *managedDrive) {
		seams(d)
		open := d.openDial
		d.openDial = func(ctx context.Context, holder, cgroup string) (holderDialer, error) {
			if holder == slow.holder {
				clock.holdUp(ctx)
			}
			return open(ctx, holder, cgroup)
		}
	}
	over := make(chan struct{})
	go func() {
		defer close(over)
		defer clock.goOn.happens()
		until := func(what string, n int) {
			for end := time.Now().Add(rmLimit); rmChecks() > n; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Errorf("waited too long: %s", what)
					return
				}
			}
		}
		clock.passed.wait(t, "the slow check passes")
		clock.waiting.wait(t, "the start waits for the checks")
		until("the other check returns", 1)

		x.mu.Lock()
		m := x.mrRun.m
		x.mu.Unlock()
		held, leave, left := newRMEvent(), newRMEvent(), newRMEvent()
		go func() {
			defer left.happens()
			err := m.ctl.WithRole(context.Background(), first.role, func() error {
				held.happens()
				<-leave.ch
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
		held.wait(t, "the role is held")
		clock.Advance(reattachAllBound)
		clock.last.wait(t, "the start stops waiting")
		if n := rmChecks(); n != 1 {
			t.Errorf("%d checks are open when the start stops waiting, want the slow one", n)
		}
		clock.goOn.happens()
		until("the slow check returns", 0)
		leave.happens()
		left.wait(t, "the role is free")
	}()
	return func() { <-over }
}

// ---- the tests ----

// A daemon is restarted fifty times for a planned restart. Every time the next
// one takes the lead back from the same holder process, can show it and can
// send to it, and nothing is left behind.
func TestDevLaunchFiftyPlannedRestarts(t *testing.T) {
	const rounds, both = 50, 25 // in the round both, two leads are handed over
	// The runtime opens a few descriptors at the first use of a pipe or of a
	// process.
	rmGone(t, rmListen, rmConfig{}, func() *os.File {
		f, err := rmSocket()
		if err == nil {
			t.Cleanup(func() { f.Close() })
			err = rmAt(t.TempDir(), func(dir string) error { return unix.Bind(int(f.Fd()), &unix.SockaddrUnix{Name: dir + "/s"}) })
		}
		if err != nil {
			t.Fatal(err)
		}
		return f
	}())
	files, goroutines := rmFiles(), runtime.NumGoroutine()

	h := newRMHost(t)
	var (
		lead, other     rsLead
		holder, second  *rmProcess
		runs            int
		sent            []string
		began, finished rmCounts
	)
	// use shows the last message and sends the next one.
	use := func(x *handoverRun, conns chan net.Conn, n int) {
		if n > 0 {
			h.shows(x, lead, fmt.Sprintf("message of round %d.", n-1))
		}
		id := fmt.Sprintf("m%d", n)
		h.send(x, conns, lead, id, fmt.Sprintf("message of round %d.", n))
		sent = append(sent, id)
		if met := h.peers.met(); len(met) == 0 || !met[holder.pid] || len(met) > 1 && !(n == both && len(met) == 2 && met[second.pid]) {
			t.Fatalf("round %d: the daemon met the processes %v, the holder is %d", n, met, holder.pid)
		}
	}
	handed := func(x *handoverRun, want ...rsLead) {
		h.stop(x)
		got := x.handed()
		if got == nil || len(got.Leads) != len(want) {
			t.Fatalf("not %d leads are handed over\nlog:\n%s", len(want), x.log)
		}
		for i, l := range want {
			if got.Leads[i].Role != l.role || launchOf(got.Leads[i]) != l.id {
				t.Fatalf("lead %d of the file is %s", i, got.Leads[i].Role)
			}
		}
	}
	h.in("the first daemon", func(t *testing.T) {
		conns := make(chan net.Conn)
		x := h.start(0, h.ready(conns))
		lead = h.lead(x, rsAlpha)
		holder = h.serve(h.whole, lead)
		began = holder.count()
		use(x, conns, 0)
		runs = x.runs()
		handed(x, lead)
	})

	start := time.Now()
	for n := 1; n <= rounds; n++ {
		h.in(fmt.Sprintf("round %d", n), func(t *testing.T) {
			conns := make(chan net.Conn)
			wait := func() {}
			x := h.start(n, func(x *handoverRun) {
				h.ready(conns)(x)
				if n == both {
					wait = h.late(x, lead, other)
				}
			})
			wait()
			h.back(x, lead)
			if n == both {
				if strings.Contains(x.log.String(), other.said("reattached")) || x.has(other) {
					t.Fatalf("a lead was taken back by a check that ended too late\nlog:\n%s", x.log)
				}
				h.closed(x, other, reattachNotTaken)
				rmUntil(t, "the closing set is empty", func() bool { return x.m.drive.closer.left() == 0 })
				h.counted(x, 2, 1, 1)
			} else {
				h.counted(x, 1, 1, 0)
			}
			h.owned(x, lead)
			if got := x.runs(); got != runs+1 {
				t.Fatalf("the control journal has %d runs, want %d", got, runs+1)
			}
			runs++
			use(x, conns, n)
			h.noFile()
			switch n {
			case both - 1:
				other = h.lead(x, rsBeta)
				second = h.serve(h.whole, other)
				handed(x, lead, other)
			case both:
				second.end()
				fallthrough
			default:
				handed(x, lead)
			}
		})
	}
	took := time.Since(start)

	// Nothing grew. What a daemon or a connection had open may need a moment
	// to end.
	rmUntil(t, "the holder is as it was", func() bool {
		finished = holder.count()
		return finished.Files <= began.Files && finished.Goroutines <= began.Goroutines
	})
	if fmt.Sprint(finished.Got) != fmt.Sprint(sent) || finished.Served < rounds {
		t.Errorf("the holder got the messages %v and served %d times, want %v", finished.Got, finished.Served, sent)
	}
	holder.end()
	var filesNow, goroutinesNow int
	for end := time.Now().Add(rmLimit); ; time.Sleep(time.Millisecond) {
		filesNow, goroutinesNow = rmFiles(), runtime.NumGoroutine()
		if filesNow <= files && goroutinesNow <= goroutines {
			break
		}
		if time.Now().After(end) {
			buf := make([]byte, 1<<20)
			t.Fatalf("the daemons left something: %d descriptors, %d before, and %d goroutines, %d before\n%s",
				filesNow, files, goroutinesNow, goroutines, buf[:runtime.Stack(buf, true)])
		}
	}
	t.Logf("%d restarts in %v; descriptors and goroutines of the daemons' process: %d and %d before, %d and %d after; of the holder: %d and %d before, %d and %d after",
		rounds, took.Round(time.Millisecond), files, goroutines, filesNow, goroutinesNow, began.Files, began.Goroutines, finished.Files, finished.Goroutines)
}

// Between and during restarts, other processes pass themselves off as the
// daemon or as the holder.
func TestDevLaunchRestartImpostors(t *testing.T) {
	t.Run("daemon", testRestartFalseDaemons)
	t.Run("holder", testRestartFalseHolders)
}

// second starts the project's lead a second time, so that there is an earlier
// launch of it. The earlier one was stopped at the desk. Its holder does not
// know that and runs on.
func (h *rmHost) second(x *handoverRun, conns chan net.Conn) (l, old rsLead) {
	h.t.Helper()
	old = h.lead(x, rsAlpha)
	d := h.desk(x, conns)
	defer d.conn.Close()
	if ans := d.ask(old, d.window(deskcontrol.OpStop), clientapi.OpLeadStop, `"command_id":"s1"`); !strings.Contains(ans, `"result":"done"`) {
		h.t.Fatalf("the stop: %s\nlog:\n%s", ans, x.log)
	}
	l = h.lead(x, rsAlpha)
	if l.id.Epoch <= old.id.Epoch {
		h.t.Fatalf("the epoch %d follows %d", l.id.Epoch, old.id.Epoch)
	}
	return l, old
}

// A false daemon gets nothing of the holder, whether the true one runs or not,
// and the lead goes over to the next daemon all the same.
func testRestartFalseDaemons(t *testing.T) {
	h := newRMHost(t)
	var lead, old rsLead
	var holder *rmProcess
	conns := make(chan net.Conn)
	var x *handoverRun
	h.in("the first daemon", func(t *testing.T) {
		x = h.start(0, h.ready(conns))
		lead, old = h.second(x, conns)
		holder = h.serve(h.whole, lead)
		h.stop(x)
	})
	n := 0
	// round tries the impostor while no daemon runs, and again while the next
	// one has the lead.
	round := func(name, want string, try func(t *testing.T) string) {
		n++
		h.in(name, func(t *testing.T) {
			served := holder.count().Served
			check := func(when string) {
				if got := try(t); got != want {
					t.Errorf("%s the impostor got %q, want %q", when, got, want)
				}
				if got := holder.count().Served; want != rmStatus && got != served {
					t.Errorf("%s the holder told an impostor its status", when)
				}
			}
			check("between two daemons")
			served = holder.count().Served
			x := h.start(n, h.ready(conns))
			h.back(x, lead)
			h.counted(x, 1, 1, 0)
			h.owned(x, lead)
			served = holder.count().Served
			check("beside a daemon")
			h.send(x, conns, lead, fmt.Sprintf("m%d", n), "a message")
			h.owned(x, lead)
			h.stop(x)
			t.Logf("got: %s", want)
		})
	}
	for _, c := range []struct {
		name string
		as   rmPeer
		bind wire.LaunchBinding
		// guess: it does not know the secret.
		guess bool
		want  string
	}{
		// The first is none: it shows that the others fail for their one fault.
		{"all is right", rmDaemon, lead.fake.binding, false, rmStatus},
		{"another control group", rmPeer{rmDaemon.UID, "/system.slice/another.service"}, lead.fake.binding, false, rmClosed},
		{"another account", rmPeer{rmDaemon.UID + 1, rmDaemon.Cgroup}, lead.fake.binding, false, rmClosed},
		{"the holder's account", rmPeer{uint32(os.Geteuid()), rmDaemon.Cgroup}, lead.fake.binding, false, rmClosed},
		{"no secret", rmDaemon, lead.fake.binding, true, "refused: " + string(wire.RefuseAuthFailed)},
		{"an old epoch", rmDaemon, old.fake.binding, false, "refused: " + string(wire.RefuseBindingMismatch)},
	} {
		round(c.name, c.want, func(t *testing.T) string {
			cfg := h.config(h.launchDir(lead), lead)
			cfg.Binding, cfg.Guess = c.bind, c.guess
			p := rmStart(t, rmCaller, cfg)
			defer p.end()
			holder.knows(p.pid, c.as)
			return p.line("call")
		})
	}
	// The process that connected has ended, and its number is the daemon's: the
	// connection is in other hands.
	round("a process number used again", rmClosed, func(t *testing.T) string {
		socket, err := rmSocket()
		if err != nil {
			t.Fatal(err)
		}
		defer socket.Close()
		// The holder looks at the peer when the process has ended.
		holder.ok("hold")
		pid := rmGone(t, rmConnect, rmConfig{Dir: h.launchDir(lead)}, socket)
		holder.knows(pid, rmDaemon)
		holder.ok("go")
		conn, err := net.FileConn(socket)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		return rmTalk(conn, lead.fake.binding, secretMarker)
	})

	// A second daemon starts at the worst moment: the first one has taken the
	// file and is at the checks.
	n++
	h.in("a second daemon", func(t *testing.T) {
		y := h.prepare(n, h.ready(make(chan net.Conn)))
		var once sync.Once
		x := h.start(n, func(x *handoverRun) {
			h.ready(conns)(x)
			seams := x.cfg.driveSeams
			x.cfg.driveSeams = func(d *managedDrive) {
				seams(d)
				open := d.openDial
				d.openDial = func(ctx context.Context, holder, cgroup string) (holderDialer, error) {
					once.Do(func() {
						err := RunManaged(context.Background(), y.cfg)
						var se *StartupError
						if !errors.As(err, &se) || se.Step != StepLock || strings.Contains(y.log.String(), "managed") {
							t.Errorf("a second daemon started: %v\nlog:\n%s", err, y.log)
						}
						t.Logf("got: %v", se.Step)
					})
					return open(ctx, holder, cgroup)
				}
			}
		})
		h.back(x, lead)
		h.counted(x, 1, 1, 0)
		h.owned(x, lead)
		h.stop(x)
	})
	if met := h.peers.met(); len(met) != 1 || !met[holder.pid] {
		t.Errorf("the daemons met the processes %v, the holder is %d", met, holder.pid)
	}
}

// launchDir is the launch folder of the lead's holder.
func (h *rmHost) launchDir(l rsLead) string {
	stem, _ := launchStem(l.holder)
	return filepath.Join(h.root, "r", dtInst16, launchHolderFolder, stem)
}

// A false holder sits at the place of the true one when a daemon starts. The
// daemon does not take it for the lead and gives it no proof. It closes the
// lead, and no later daemon takes it back.
func testRestartFalseHolders(t *testing.T) {
	for _, c := range []struct {
		name string
		// place puts the impostor at the place of the lead's holder and returns
		// a function that says what it got.
		place func(t *testing.T, h *rmHost, l, old rsLead) func() string
		code  string
	}{
		{"another control group", func(t *testing.T, h *rmHost, l, _ rsLead) func() string {
			return h.usurp(t, l, l, rmPeer{UID: dtOwner, Cgroup: "/test.slice/another.service"}, false)
		}, codeHolderPeer},
		{"another account", func(t *testing.T, h *rmHost, l, _ rsLead) func() string {
			return h.usurp(t, l, l, rmPeer{UID: dtOwner + 1, Cgroup: l.unit().Cgroup}, false)
		}, codeHolderPeer},
		{"no secret", func(t *testing.T, h *rmHost, l, _ rsLead) func() string {
			return h.usurp(t, l, l, l.unit(), true)
		}, reattachProof},
		{"an old epoch", func(t *testing.T, h *rmHost, l, old rsLead) func() string {
			return h.usurp(t, l, old, l.unit(), false)
		}, reattachProof},
		{"a process number used again", func(t *testing.T, h *rmHost, l, _ rsLead) func() string {
			return h.usurpEnded(t, l)
		}, codeHolderPeer},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newRMHost(t)
			var lead, old rsLead
			var holder *rmProcess
			conns := make(chan net.Conn)
			h.in("the first daemon", func(t *testing.T) {
				x := h.start(0, h.ready(conns))
				lead, old = h.second(x, conns)
				holder = h.serve(h.whole, lead)
				h.stop(x)
			})
			got := c.place(t, h, lead, old)
			h.in("the next daemon", func(t *testing.T) {
				x := h.start(1, h.ready(conns))
				h.closed(x, lead, c.code)
				h.counted(x, 1, 0, 1)
				h.stop(x)
				if x.handed() != nil {
					t.Error("the closed lead was handed over")
				}
			})
			if g := got(); g != "nothing" {
				t.Errorf("the impostor got %s", g)
			}
			t.Logf("the daemon said %s, the impostor got nothing", c.code)
			if n := holder.count(); n.Proven || n.Served != 0 {
				t.Errorf("the true holder was asked: %+v", n)
			}
			h.in("the daemon after it", func(t *testing.T) {
				x := h.start(2, h.ready(conns))
				h.counted(x, 0, 0, 0)
				if x.has(lead) || strings.Contains(x.log.String(), "reattached\n") {
					t.Errorf("the closed lead is back\nlog:\n%s", x.log)
				}
				h.stop(x)
			})
		})
	}
}

// usurp starts a holder process of the launch as and puts its control socket
// at the place of the lead's.
func (h *rmHost) usurp(t *testing.T, l, as rsLead, peer rmPeer, guess bool) func() string {
	t.Helper()
	dir := h.folder(dtHolder)
	cfg := h.config(dir, as)
	cfg.Guess = guess
	p := rmStart(t, rmHolder, cfg)
	h.peers.set(p.pid, peer)
	h.usurpSocket(dir, l)
	return func() string {
		if met := h.peers.met(); !met[p.pid] || len(met) != 1 {
			t.Errorf("the daemon met the processes %v, the impostor is %d", met, p.pid)
		}
		if c := p.count(); c.Proven || c.Served != 0 {
			return fmt.Sprintf("a daemon's proof: %+v", c)
		}
		return "nothing"
	}
}

func (h *rmHost) usurpSocket(dir string, l rsLead) {
	h.t.Helper()
	at := filepath.Join(wire.ControlFolderName, managedControlSocket)
	if err := os.Rename(filepath.Join(dir, at), filepath.Join(h.launchDir(l), at)); err != nil {
		h.t.Fatal(err)
	}
}

// usurpEnded puts a control socket at the place of the lead's whose process
// has ended. That one's number is the number of a process in the holder's
// unit now, and the socket is served by a process that knows the secret.
func (h *rmHost) usurpEnded(t *testing.T, l rsLead) func() string {
	t.Helper()
	dir := h.folder(dtHolder)
	socket, err := rmSocket()
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	err = rmAt(filepath.Join(dir, wire.ControlFolderName), func(dir string) error {
		return unix.Bind(int(socket.Fd()), &unix.SockaddrUnix{Name: dir + "/" + managedControlSocket})
	})
	if err != nil {
		t.Fatal(err)
	}
	h.peers.set(rmGone(t, rmListen, rmConfig{}, socket), l.unit())
	listener, err := net.FileListener(socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	h.usurpSocket(dir, l)
	got := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			got <- "no connection: " + err.Error()
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(rmLimit))
		one := make([]byte, 1)
		if n, err := conn.Read(one); n != 0 || !errors.Is(err, io.EOF) {
			got <- fmt.Sprintf("%d bytes and %v", n, err)
			l.fake.peer(conn, wire.NewReader(io.MultiReader(bytes.NewReader(one), conn), wire.ControlRequests), &pk4Seen{})
			return
		}
		got <- "nothing"
	}()
	return func() string {
		select {
		case g := <-got:
			return g
		case <-time.After(rmLimit):
			return "no connection"
		}
	}
}
