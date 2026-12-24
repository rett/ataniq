//go:build linux

// Package serve is the holder's attach and control service: the two unix
// sockets of one lead holder and everything between the hosted session and
// its clients (the lead-hosting design, section 2). It drives one
// [session.Session] and speaks the [wire] protocol. Linux only.
//
// # Sockets
//
// attach.sock is for consoles, control.sock for the daemon, both in a runtime
// folder that must be a real directory of this user with mode 0700. Each is
// created with mode 0600 before it listens, and a stale socket of an earlier
// holder is removed (the caller holds the role lock). Every accepted
// connection must come from this user (SO_PEERCRED), else it is closed and the
// refusal is logged and counted.
//
// The control socket also checks the peer process: the pidfd that SO_PEERPIDFD
// gives names the peer, and its pid must be the pid written in the daemon
// lock file while that file is locked (a non-blocking exclusive flock on a
// fresh open of it fails with "would block"; the probe is made only when the
// peer's pid is the file's, so no other process can make the holder take the
// lock for a moment). That is the stated limit of the
// design: any process of the same user that writes its own pid into that file
// and holds a lock on it passes, and so does one that replaces the daemon.
// The check separates the daemon from a process that merely runs as the same
// user and has not set that up; it does not separate it from one that has.
//
// A managed holder ([Config.Enrolled]) has another rule, and the lock file and
// the same-user allowance do not exist in it. Its two sockets are made in the
// launcher's ctl/ folder (owned by the holder user, group of the daemon, mode
// 02750) inside the root-owned launch folder, at mode 0660. Its one peer is the
// enrolled daemon: the UID and the exact cgroup come from the root-written peer
// file of the launch folder ([wire.EnrolledPeer]), which is read once, at New.
// Before a byte is read, and before a slot or a ticket is taken, every
// connection of either socket is read through [peercred], and a peer with the
// holder's own UID, another UID or another cgroup is refused. The cgroup is
// compared as read in the holder's cgroup namespace, and the launcher writes
// it as root reads it, so the two must be the same view.
//
// # Attach connections
//
// A connection's first frame is a Hello with a ticket that the daemon
// registered through the control socket. A ticket is single use: it is
// consumed by the first Hello that presents it, valid or not completed, and it
// expires. There is at most one writer and one viewer, and at most four
// connections in handshake. After the Welcome the client gets a snapshot of
// the emulator at a snapshot point, then Output frames from that position on.
// A managed holder takes only bound viewer tickets and has no writer: the
// Hello carries the ticket's binding (the desk connection hash the daemon
// asserts, and the launch), which is compared, with the launch against the
// holder's own, before a slot, a Welcome or a snapshot; the hash is never
// logged. A scratch holder refuses a binding.
//
// The enrolled daemon can fence a revoked viewer with a drain request naming
// desk connections: the holder fences them, voids their tickets, takes out
// their viewers (attached or half open), closes those connections and
// answers with a receipt only after the viewers' senders have returned. A
// ticket for a fenced connection is refused when it is registered and when it
// is presented, before a slot, a Welcome or a snapshot. A scratch holder
// answers a drain bad-request.
//
// A snapshot point is the end of a PTY chunk (or the gap between two) where
// the emulator's parser is at ground. With mode 2026 set the service waits
// up to a hold time after the parser first became quiescent, then takes the
// real state as it is. After 1 s without a point the client gets a
// snapshot-waiting notice, once, and the wait goes on.
//
// A lead that hangs inside a control sequence never comes to a point. So a
// viewer that has waited 5 s gets a still picture, once in each wait: a
// Snapshot of the screen as it stands, with its Modes, Size, State and Role and
// no Check. The client does not follow it, so no output, check or change comes
// after it. At the next point the client gets a resync notice and a fresh
// snapshot, but not before the picture was written out. A writer gets no still
// picture, because it would type at a screen that stands still, and the
// recorder gets none, because a recording holds only screens that output can
// follow.
//
// When the session's pane keeps recent rows ([session.Config.RecentRows]) and
// has some, a viewer gets them in a History frame directly after every
// Snapshot, a still picture included, at the Snapshot's position. A writer and
// the recorder get none. A History that cannot be encoded is counted as a
// snapshot error and left out, and the view goes on. The fresh snapshot after a
// still picture, or after an overflow while the rows are written, waits until
// the rows are out. Rows still queued when the session ends are dropped.
//
// # Fan-out
//
// The session calls one subscriber for each chunk, under its output lock. The
// subscriber copies the chunk into a bounded queue per client and returns;
// each client has one sender goroutine that writes the queue to its socket.
// The PTY loop never waits for a client. A queue holds at most [QueueBytes] of
// payload, plus one snapshot and, for a viewer, its recent rows (one History),
// which do not count. When it would overflow, the queued output is dropped, the
// client gets a resync notice and one fresh snapshot; an overflow while a
// snapshot is unsent, or a second one within the window, disconnects the
// client with a too-slow notice. A client whose socket takes no bytes for the
// stall time is disconnected. Output that arrives while a resync snapshot is
// waiting for its point is not queued: the snapshot covers it.
//
// # Writer input and the order of locks
//
// Only the writer reaches the PTY. A writer frame (Input, Paste, Resize) is
// handled with the input mutex held, from the check that the client is the
// writer to the end of the session call, and every change of writer
// (release-writer) and the writer's colours and size at its handshake are
// done with that mutex held as well. So when release-writer has answered ok no
// byte of the released client has reached the PTY or will, and a client that
// was released during its handshake sets neither the colours nor the size. A
// release waits for a write in flight: the frame's own PTY write deadline, plus
// whatever holds the session's input lock at that time, because the writer's
// frame holds the input mutex while it waits for that lock. That can be a
// terminal-reply write, which holds the lock for a PTY write deadline of its
// own, or a WithInputLock section. So a release can wait two PTY write
// deadlines plus any such section.
//
// A write to the agent that failed part-way breaks the session's input for
// good ([session.Session.InputBroken]). A writer whose Input or Paste then
// comes to nothing for that reason gets one Notice with the reason
// "input-broken" for its connection (the one whose own write broke the input
// as well), which is counted ("input_broken_notices") and logged once; status
// reports the state in its counters as "input_broken".
//
// The locks are taken in this order, and a lock is never taken while one that
// comes later in the list is held: the input mutex (inMu), the session's
// input lock, the session's output lock, the hub lock (mu), the pane's own
// lock, the session's counter lock. The subscriber runs under the session's
// output lock and takes mu, never inMu. Nothing that takes the session's
// output lock or its input lock (Input, Paste, Resize, Screen, Counters,
// SubscribeScreen) is called with mu held.
//
// # Start status
//
// A server with a [LaunchAuth] has a start status ([wire.StartStatus]) from
// New on, at the phase waiting, and every authenticated status answer carries
// a copy of it as the "start" member; a server without one has none, and
// SetStart refuses there. The holder's command moves it with [Server.SetStart],
// which allows only the steps of [wire.StartStepAllowed]: a phase is never
// skipped, repeated or taken back, and nothing follows released or refused.
// A first spec agreement can be published only while waiting. The optional
// callbacks of Config tell the command what the control socket saw.
// DaemonProven is called once per kind in the server's life: ProvenProof at the
// first verified proof, ProvenAgreement after the first agreed spec's ok answer
// was written in full; a refused proof, a refused spec and a failed write tell
// nothing to DaemonProven. LaunchPending brackets the first ACK attempt.
// LaunchAgreed gives the command that agreement's exact bytes before
// ProvenAgreement. StatusServed is called after each ok status answer of an
// authenticated daemon was written in full, with the phase that answer carried
// (and not for a refusal, another operation or a write that failed). All
// run on the connection's goroutine with no lock of the
// server held and the connection's control slot held, so a callback returns
// quickly and may call SetStart. The status callback is the holder's only
// evidence of the write: it says nothing about whether the daemon read the
// answer. No secret, nonce or MAC reaches a callback.
//
// # Injection
//
// The control socket's inject operation is the only way to the injection, and
// the attach socket has none. What the service does with it depends on the
// build. A release build answers disabled and never looks at the request's
// text. A build with the ataniq_canary or the ataniq_devlaunch tag answers
// disabled too, unless [Config] was given a Deliverer (the gate): with one, a
// request for this epoch with a message id and a text is delivered, one at a
// time (a second request while one runs is busy), within [InjectTimeout], and
// answered ok with the deliverer's result, or with uncertain, died, unknown
// when the deliverer panics, outlasts the time or returns a result the wire
// cannot carry. So a
// refusal of inject always means that nothing was written. A deliverer that
// outlasts the time keeps the gate shut until it returns. The two inject events
// carry the message id, the command id and the SHA-256 of the text, never the
// text. This package imports nothing from the injection tree: a Deliverer
// returns the wire's result.
//
// # Events and counters
//
// Events go to the event log through a bounded queue and a goroutine of their
// own, so a slow disk never holds the PTY loop. They carry names, pids, command
// lines, codes and counters: never a key or a byte of output. The service adds
// its counts to the session's ([session.Session.AddCount]), and status and the
// Exit frame add the pane's cap counters. A queue or a cap that is hit is
// counted.
package serve

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/buildid"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/session"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/peercred"
	"ataniq/internal/terminalconsole/sessionpane"
)

// Names of the sockets in the runtime folder.
const (
	AttachSocket  = "attach.sock"
	ControlSocket = "control.sock"
)

// Limits and default timings (the lead-hosting design, sections 2.1 to 2.5).
const (
	// QueueBytes is the default bound of a client's output queue, in payload
	// bytes. One snapshot and, for a viewer, its recent rows may wait outside
	// it as well.
	QueueBytes = 1 << 20
	// MaxHandshakes is the most attach connections that wait for their
	// Hello at once; a further one is closed at once.
	MaxHandshakes = 4
	// MaxTickets is the most tickets that wait for their Hello.
	MaxTickets = 4
	// MaxFenced is the most desk connections a managed holder keeps fenced
	// after drains; a full fence drops its oldest.
	MaxFenced = 64

	DefaultTicketLifetime   = 30 * time.Second
	DefaultCheckInterval    = 5 * time.Second
	DefaultHandshakeTimeout = 5 * time.Second
	DefaultStall            = 30 * time.Second
	DefaultOverflowWindow   = 10 * time.Second
	DefaultSnapshotNotice   = time.Second
	DefaultSnapshotStill    = 5 * time.Second
	DefaultSnapshotHold     = 150 * time.Millisecond
	DefaultFlushWait        = 2 * time.Second
	DefaultPollInterval     = 100 * time.Millisecond

	// maxControlConns bounds the control requests handled at once.
	maxControlConns = 8
	// snapshotPoll is how often a client that waits for a snapshot point, or a
	// viewer whose check is due and waits for a quiet point, is looked at when
	// no output arrives.
	snapshotPoll = 10 * time.Millisecond

	// answerWait is the longest the end of a session waits for the control
	// answers that are owed, so that a caller that does not read cannot hold it
	// up. A managed holder gives its viewers 500 ms for their last frames and
	// the whole service 750 ms to return (cmd/ataniq-holder); this wait runs
	// beside the first and is below both, so neither bound changes.
	answerWait = 250 * time.Millisecond
	// eventQueue is the length of the event queue.
	eventQueue = 512
	// maxCmdline is the most bytes of /proc/PID/cmdline that are kept.
	maxCmdline = 512
)

// PeerCred is what the kernel says of the process at the other end of a unix
// socket connection.
type PeerCred struct {
	UID uint32
	PID int
}

// Config describes one service. Session, Lead, Epoch, Runtime and Log are
// required, and so are Dir and DaemonLock for a scratch holder or Enrolled and
// LaunchAuth for a managed one; a zero timing or limit takes its default, and
// the functions at the end are for tests.
//
// A managed holder (Enrolled set) makes its sockets in the ctl/ folder of the
// launcher's launch folder at mode 0660, and its one peer is the daemon that
// the launch folder's root-written peer file names, by UID and by the exact
// cgroup of its unit, read through [peercred] before a byte is read. The
// cgroup is compared as read in the holder's cgroup namespace, which must be
// the one the launcher wrote it from. A peer with the holder's own UID is
// refused: the same-user lock-file allowance (DaemonLock) is the scratch rule
// only, and a managed holder has neither it nor a Dir, and always runs the
// authenticated exchange of LaunchAuth.
type Config struct {
	// Session is the hosted session. The service takes its one subscriber
	// slot. It never closes the session.
	Session *session.Session
	// Dir is the runtime folder of a scratch holder: a directory (never a
	// symlink) of this user with mode 0700. The sockets are made in it. A
	// managed holder has none.
	Dir string
	// Lead is the role name, Epoch the holder's epoch (never 0), Runtime and
	// RuntimeVersion what Welcome and status report.
	Lead           string
	Epoch          uint64
	Runtime        string
	RuntimeVersion string
	// Log is the event log. The service never closes it.
	Log *eventlog.Log
	// DaemonLock is the path of the daemon's lock file: the control socket
	// accepts the process whose pid it holds while it is locked. A managed
	// holder has none.
	DaemonLock string

	// Enrolled makes the holder a managed holder: its sockets are in the
	// launcher's ctl/ folder and their one peer is the daemon the root-written
	// peer file names. It takes only bound viewer tickets and never has a
	// writer. Nil keeps the scratch rule (Dir and DaemonLock).
	Enrolled *Enrolled
	// Peers reads a peer's credentials in managed mode; nil means
	// peercred.New(). The scratch rule never uses it.
	Peers peercred.Reader

	// Launch holds the independent expectations from this holder's launch
	// intent. With no spec digest its control hello is display-only.
	Launch wire.LaunchRequirements

	// PackIdentities returns the packs carried by the command for this build.
	// The first pre-start hello reads them once. A nil function advertises no packs.
	PackIdentities func(buildid.Identity) ([]wire.PackIdentity, error)

	// LaunchAuth, when set, makes the control socket require the daemon's
	// proof under a per-launch secret before it serves anything, and makes the
	// holder prove itself first (see LaunchAuth). Nil keeps the control socket
	// as it is for a scratch or canary holder; a managed holder requires it. New refuses a secret of the
	// wrong size, an invalid binding, and a binding whose epoch or role is not
	// Epoch or Lead.
	LaunchAuth *LaunchAuth

	// DaemonProven, when set, is told when the daemon is proven on the control
	// socket: ProvenProof at the first verified proof, ProvenAgreement after the
	// first spec this holder agreed to was answered ok in full. Each kind is
	// told at most once in the server's life, from the connection's goroutine,
	// with no lock of the server held and the connection's control slot held:
	// it must return quickly, and may call SetStart. It carries a kind and
	// nothing else. New refuses it without a LaunchAuth.
	DaemonProven func(kind ProvenKind)
	// LaunchPending lets the start link hold a dial while the first
	// authenticated, validated spec is being acknowledged. It receives
	// the admission deadline and returns a completion callback, called
	// even on a failed write. Neither callback conveys agreement.
	// Both run under the same callback rules as DaemonProven.
	LaunchPending func(time.Time) func()
	// LaunchAgreed receives the authenticated binding, the requirements
	// negotiated against this holder's hello and the exact payload as an
	// immutable string. Called once after a full OK write, under the same
	// callback rules as DaemonProven. The payload must never be logged.
	LaunchAgreed func(wire.LaunchBinding, wire.LaunchRequirements, string)
	// StatusServed, when set, is told after every ok status answer of an
	// authenticated daemon was written in full, with the phase the written
	// answer carried. It is the holder's only evidence of the write and says
	// nothing about whether the daemon read it. It is not called for a write
	// that failed, a refusal, another operation or an unauthenticated peer. It
	// runs as DaemonProven does, and may call SetStart. New refuses it without
	// a LaunchAuth.
	StatusServed func(phase wire.StartPhase)

	// holderHello supplies the compiled build, packs and capabilities.
	// Tests can substitute a different build or protocol range.
	holderHello func() (wire.ControlHello, error)

	// afterTicketTake is a test seam: a handshake calls it after it redeemed
	// the ticket and before it claims the slot, with the hub lock held, so it
	// must not take that lock. A test starts a release-writer there and sees
	// it wait for the claim; with the redemption and the claim under two
	// locks, the release would run between them and miss the handshake.
	afterTicketTake func()

	// beforeAnswer is a test seam: a control connection calls it after a
	// request was carried out or refused and before its answer is written,
	// with no lock held.
	beforeAnswer func()
	// answerWait replaces the constant of the same name in a test.
	answerWait time.Duration

	// InjectConfig is the injection's seam: empty in a release build, and in
	// a build with the ataniq_canary or the ataniq_devlaunch tag the
	// deliverer that opens the gate.
	InjectConfig

	// TicketLifetime is how long a registered ticket stays valid.
	TicketLifetime time.Duration
	// CheckInterval is the time between Check frames to a client.
	CheckInterval time.Duration
	// HandshakeTimeout is the time a connection has for its first frame, and
	// a control connection for its request and its response.
	HandshakeTimeout time.Duration
	// Stall is the time a client's socket may take no bytes before the client
	// is disconnected.
	Stall time.Duration
	// OverflowWindow is the time within which a second overflow disconnects a
	// client that was resynced.
	OverflowWindow time.Duration
	// SnapshotNotice is the time without a snapshot point after which a
	// client gets a snapshot-waiting notice.
	SnapshotNotice time.Duration
	// SnapshotStill is the time without a snapshot point after which a viewer
	// gets a still picture of the screen, when the parser is inside a
	// sequence. It runs beside SnapshotNotice.
	SnapshotStill time.Duration
	// SnapshotHold is how long, with mode 2026 set, a snapshot waits after the
	// parser first became quiescent.
	SnapshotHold time.Duration
	// FlushWait is how long a client gets at the end of the session to take its
	// last frames (the Exit record) before its connection is closed.
	FlushWait time.Duration
	// NoticeWait is how long a client that the service removes before the end
	// of the session gets to take its final notice before its connection is
	// closed; zero means FlushWait. It never holds up the end of the service,
	// nor a drain that names the client's desk connection: both close the
	// connection themselves.
	NoticeWait time.Duration
	// PollInterval is how often the lifetime facts are read while clients
	// are attached. With only the holder's own recorder attached they are
	// read at the recorder's slower wakes instead (record_linux.go).
	PollInterval time.Duration
	// QueueBytes bounds a client's output queue; the default is [QueueBytes].
	QueueBytes int

	// PeerCred reads the peer's credentials; the default uses SO_PEERCRED.
	PeerCred func(*net.UnixConn) (PeerCred, error)
	// PidfdPID reads the pid that a pidfd names; the default reads
	// /proc/self/fdinfo/N.
	PidfdPID func(fd int) (int, error)
	// Now is the clock for ticket lifetimes, check times and the overflow
	// window; the default is time.Now.
	Now func() time.Time
}

func (c *Config) withDefaults() {
	if c.holderHello == nil {
		c.holderHello = sync.OnceValues(c.localHolderHello)
	}
	for _, d := range []struct {
		p *time.Duration
		v time.Duration
	}{
		{&c.TicketLifetime, DefaultTicketLifetime}, {&c.CheckInterval, DefaultCheckInterval},
		{&c.HandshakeTimeout, DefaultHandshakeTimeout}, {&c.Stall, DefaultStall},
		{&c.OverflowWindow, DefaultOverflowWindow}, {&c.SnapshotNotice, DefaultSnapshotNotice},
		{&c.SnapshotStill, DefaultSnapshotStill}, {&c.SnapshotHold, DefaultSnapshotHold},
		{&c.FlushWait, DefaultFlushWait}, {&c.PollInterval, DefaultPollInterval},
		{&c.answerWait, answerWait},
	} {
		if *d.p <= 0 {
			*d.p = d.v
		}
	}
	if c.QueueBytes <= 0 {
		c.QueueBytes = QueueBytes
	}
	if c.Peers == nil {
		c.Peers = peercred.New()
	}
	if c.PeerCred == nil {
		c.PeerCred = peerCred
	}
	if c.PidfdPID == nil {
		c.PidfdPID = pidfdPID
	}
	if c.Now == nil {
		c.Now = time.Now
	}
}

// Server is the attach and control service of one holder. Make it with New,
// run it with Serve and stop it with Close.
type Server struct {
	cfg  Config
	sess *session.Session
	log  *eventlog.Log
	pane *sessionpane.Pane
	uid  uint32

	// enrolled is the peer file's content, read once by New; nil for a
	// scratch holder.
	enrolled *wire.EnrolledPeer

	dirfd     int
	attachLn  *net.UnixListener
	controlLn *net.UnixListener
	unsub     func()

	// inMu is held around a writer frame, from the role check to the end of
	// the session call, and around every change of writer. It is the first
	// lock of the order in the package doc.
	inMu sync.Mutex

	// mu is the hub lock. Lock order: inMu, the session's input lock, the
	// session's output lock, then mu, then the pane's own lock. Nothing that
	// takes the session's output lock (Screen, Resize, Counters,
	// SubscribeScreen) is called with mu held.
	mu          sync.Mutex
	clients     map[*client]struct{} // attached: after the Welcome
	writer      *client              // the claimed slots, attached or not yet
	viewer      *client
	tickets     []ticketRec
	fenced      []string  // drained desk connections, oldest first, at most MaxFenced
	unjoined    []*client // bound viewers taken out whose sender may not have returned (drain_linux.go)
	handshaking int
	controlBusy int
	answering   int // control requests being carried out or answered (oweAnswer)
	conns       map[net.Conn]struct{}
	closed      bool // teardown began: nothing new is accepted
	finishing   bool // the session is over

	// inj is the injection's own state (inject_off_linux.go, inject_canary_linux.go).
	inj injectState

	// start is the start status of a holder with a LaunchAuth, under mu; the
	// zero value of a server without one is never read. Only one connection
	// can be writing the first agreement. Never hold mu over a write.
	start           wire.StartStatus
	provenProofOnce sync.Once
	agreeing        bool
	agreed          bool

	// The emulator state the clients were told of.
	lastModes    sessionpane.ModeSet
	modesPayload []byte
	lastSize     wire.Size
	sizePayload  []byte
	state        stateKey
	statePayload []byte
	facts        wire.Facts
	exitStatus   *int
	nextFacts    time.Time
	snapHint     int
	// The digest of the screen at digestPos, when digestValid: it is cleared
	// when the size changes, as a resize does not move the position.
	digestHex   string
	digestPos   uint64
	digestValid bool

	stop         chan struct{}
	stopOnce     sync.Once
	teardownOnce sync.Once
	teardownErr  error
	served       atomic.Bool
	wg           sync.WaitGroup
	kick         chan struct{}
	gone         chan struct{} // the session is over, and the last client left or the last owed answer was settled

	evMu     sync.RWMutex
	evClosed bool
	evq      chan evItem
	evDone   chan struct{}
}

type evItem struct {
	name eventlog.EventName
	f    eventlog.Fields
}

// New checks the configuration and the runtime folder (for a managed holder,
// the launch folder, its peer file and its ctl/ folder), makes the two sockets
// and takes the session's subscriber slot. It starts only the goroutine that
// writes events to the log; Serve starts the rest. On an error nothing is left
// open.
func New(cfg Config) (*Server, error) {
	cfg.withDefaults()
	switch {
	case cfg.Session == nil:
		return nil, errors.New("serve: Config.Session is required")
	case cfg.Log == nil:
		return nil, errors.New("serve: Config.Log is required")
	case cfg.Enrolled == nil && cfg.Dir == "":
		return nil, errors.New("serve: Config.Dir is required")
	case cfg.Enrolled == nil && cfg.DaemonLock == "":
		return nil, errors.New("serve: Config.DaemonLock is required")
	case cfg.Enrolled != nil && cfg.Dir != "":
		return nil, errors.New("serve: Config.Dir is not used with Config.Enrolled")
	case cfg.Enrolled != nil && cfg.DaemonLock != "":
		return nil, errors.New("serve: Config.DaemonLock is not used with Config.Enrolled: a managed holder has no lock-file peer")
	case cfg.Enrolled != nil && cfg.LaunchAuth == nil:
		return nil, errors.New("serve: Config.Enrolled requires Config.LaunchAuth")
	case cfg.Epoch == 0:
		return nil, errors.New("serve: Config.Epoch must not be 0")
	}
	if err := cfg.checkLaunchAuth(); err != nil {
		return nil, err
	}
	// The welcome the service will send must encode: this checks the lead,
	// the runtime and the version before any socket exists.
	if _, err := wire.EncodeWelcome(wire.Welcome{
		Version: wire.ProtocolVersion, Role: wire.RoleViewer, Lead: cfg.Lead, Epoch: cfg.Epoch,
		Runtime: cfg.Runtime, RuntimeVersion: cfg.RuntimeVersion, Caps: wire.DefaultCaps(),
	}); err != nil {
		return nil, fmt.Errorf("serve: %w", err)
	}
	var (
		dirfd    int
		enrolled *wire.EnrolledPeer
		err      error
	)
	listen := listenIn
	if cfg.Enrolled != nil {
		var peer wire.EnrolledPeer
		if dirfd, peer, err = openEnrolled(cfg.Enrolled.LaunchDir); err != nil {
			return nil, err
		}
		enrolled = &peer
		listen = func(fd int, name string) (*net.UnixListener, error) { return listenEnrolled(fd, name, peer.GID) }
	} else if dirfd, err = openRuntimeDir(cfg.Dir); err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, sess: cfg.Session, log: cfg.Log, uid: uint32(os.Geteuid()),
		enrolled: enrolled, dirfd: dirfd,
		clients: map[*client]struct{}{}, conns: map[net.Conn]struct{}{},
		stop: make(chan struct{}), kick: make(chan struct{}, 1), gone: make(chan struct{}, 1),
		evq: make(chan evItem, eventQueue), evDone: make(chan struct{}),
	}
	if s.attachLn, err = listen(dirfd, AttachSocket); err != nil {
		unix.Close(dirfd)
		return nil, err
	}
	if s.controlLn, err = listen(dirfd, ControlSocket); err != nil {
		s.attachLn.Close()
		_ = unix.Unlinkat(dirfd, AttachSocket, 0)
		unix.Close(dirfd)
		return nil, err
	}
	if cfg.LaunchAuth != nil {
		s.start = wire.StartStatus{Phase: wire.StartWaiting}
	}
	s.facts, s.exitStatus = wireFacts(cfg.Session.Facts())
	unsub, err := cfg.Session.SubscribeScreen(func(p *sessionpane.Pane, _ uint64) { s.pane = p }, s.onChunk)
	if err != nil {
		s.attachLn.Close()
		s.controlLn.Close()
		_ = unix.Unlinkat(dirfd, AttachSocket, 0)
		_ = unix.Unlinkat(dirfd, ControlSocket, 0)
		unix.Close(dirfd)
		return nil, fmt.Errorf("serve: %w", err)
	}
	s.unsub = unsub
	go s.logger()
	return s, nil
}

// Serve accepts connections until the session is over or Close is called. When
// the session is over, every client gets a State and an Exit frame and is
// closed, a control request that was carried out gets its answer (the wait for
// a caller that does not read is short), the sockets are removed and Serve
// returns nil. A call to Close makes it return too, without these waits. Serve
// may be called once.
func (s *Server) Serve() error {
	if !s.served.CompareAndSwap(false, true) {
		return errors.New("serve: Serve was called already")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.wg.Add(3)
	s.mu.Unlock()
	go s.acceptLoop(s.attachLn, s.handleAttach)
	go s.acceptLoop(s.controlLn, s.handleControl)
	go s.timekeeper()
	select {
	case <-s.sess.Done():
		s.finishSession()
	case <-s.stop:
	}
	return s.teardown()
}

// Close stops the service: it closes the sockets and every connection, removes
// the socket files, takes the subscriber slot back and waits for every
// goroutine. It does not stop the session. It may be called more than once, and
// while Serve runs.
func (s *Server) Close() error {
	s.stopOnce.Do(func() { close(s.stop) })
	return s.teardown()
}

func (s *Server) teardown() error {
	s.teardownOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		conns := make([]net.Conn, 0, len(s.conns))
		for c := range s.conns {
			conns = append(conns, c)
		}
		s.mu.Unlock()
		s.stopOnce.Do(func() { close(s.stop) })

		var errs []error
		for _, ln := range []*net.UnixListener{s.attachLn, s.controlLn} {
			if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				errs = append(errs, err)
			}
		}
		for _, name := range []string{AttachSocket, ControlSocket} {
			if err := unix.Unlinkat(s.dirfd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
				errs = append(errs, err)
			}
		}
		s.unsub() // outside mu: the subscriber takes mu
		for _, c := range conns {
			c.Close()
		}
		// Connections made between the snapshot of the set and the closed
		// flag were refused by track; the rest is closed above.
		s.wg.Wait()
		s.stopLogger()
		unix.Close(s.dirfd)
		s.teardownErr = errors.Join(errs...)
	})
	return s.teardownErr
}

// spawn runs fn as a goroutine that Close waits for, unless teardown began.
func (s *Server) spawn(fn func()) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		fn()
	}()
	return true
}

// track adds a connection to the set that teardown closes; it reports false,
// and the caller closes the connection, when teardown began.
func (s *Server) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *Server) now() time.Time { return s.cfg.Now() }

// kickKeeper wakes the timekeeper.
func (s *Server) kickKeeper() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

func (s *Server) acceptLoop(ln *net.UnixListener, handle func(*net.UnixConn)) {
	defer s.wg.Done()
	for {
		c, err := ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			select { // a transient error (no descriptors): pause and go on
			case <-time.After(10 * time.Millisecond):
				continue
			case <-s.stop:
				return
			}
		}
		if !s.track(c) {
			c.Close()
			return
		}
		if !s.spawn(func() {
			defer s.untrack(c)
			defer c.Close()
			handle(c)
		}) {
			s.untrack(c)
			c.Close()
			return
		}
	}
}

// Counter names that the service adds to the session's counters.
const (
	cntRefusedUID       = "attach_refused_uid"
	cntRefusedFull      = "attach_refused_handshake_full"
	cntRefusedHandshake = "attach_refused_handshake"
	cntRefusedVersion   = "attach_refused_version"
	cntRefusedTicket    = "attach_refused_ticket"
	cntRefusedBusy      = "attach_refused_busy"
	cntControlPeer      = "control_refused_peer"
	cntControlEpoch     = "control_refused_epoch"
	cntControlOther     = "control_refused_other"
	cntBadFrames        = "bad_frames"
	cntViewerInput      = "viewer_input_refused"
	cntInputBroken      = "input_broken_notices"
	cntChecks           = "checks_sent"
	cntSnapshotsTaken   = "snapshots_taken"
	cntSnapshotErrors   = "snapshot_errors"
	cntSnapshotWaiting  = "snapshot_waiting_notices"
	cntStillPictures    = "still_pictures"
	cntResyncs          = "resyncs"
	cntTooSlow          = "too_slow_disconnects"
	cntStalled          = "stalled_disconnects"
	cntWriterChanges    = "writer_changes"
	cntViewersDrained   = "viewers_drained"
	cntTicketsDrained   = "tickets_drained"
	cntEventsDropped    = "events_dropped"
	cntEventErrors      = "event_log_errors"
)

// count adds one to a counter of the service. The names above are none of the
// session's reserved ones (a test checks it), so AddCount's error cannot occur.
func (s *Server) count(name string) { _ = s.sess.AddCount(name, 1) }

// allCounters is every counter of the session and the service, and the pane's
// cap counters. It takes the session's output lock: call it without mu.
func (s *Server) allCounters() map[string]uint64 {
	out := s.sess.Counters()
	if s.pane != nil {
		for _, v := range s.pane.Counters().List() {
			out[v.Name] = v.Value
		}
	}
	return out
}

// emit queues an event for the log. It never blocks: a full queue drops the
// event and counts it.
func (s *Server) emit(name eventlog.EventName, f eventlog.Fields) {
	s.evMu.RLock()
	defer s.evMu.RUnlock()
	if s.evClosed {
		s.count(cntEventsDropped)
		return
	}
	select {
	case s.evq <- evItem{name: name, f: f}:
	default:
		s.count(cntEventsDropped)
	}
}

// logger writes the queued events to the event log.
func (s *Server) logger() {
	defer close(s.evDone)
	for it := range s.evq {
		s.write(it)
	}
}

func (s *Server) write(it evItem) {
	if err := s.log.Append(eventlog.KindHolder, it.name, it.f); err != nil {
		s.count(cntEventErrors)
	}
}

// stopLogger closes the event queue and waits for the queued events to be
// written. It is called after every goroutine that emits has returned.
func (s *Server) stopLogger() {
	s.evMu.Lock()
	s.evClosed = true
	close(s.evq)
	s.evMu.Unlock()
	<-s.evDone
}
