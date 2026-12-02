package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"

	"ataniq/internal/assignment"
	cp "ataniq/internal/checkpoint"
	"ataniq/internal/checkpoint/link"
	"ataniq/internal/enrollment"
)

// fakeClock is the clock of the store and of the backend.
type fakeClock struct {
	mu         sync.Mutex
	boot, real uint64
}

func (c *fakeClock) Boottime() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.boot }
func (c *fakeClock) Realtime() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.real }
func (c *fakeClock) advance(d uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.boot += d
	c.real += d
}

// homeRig is a managed pilot whose daemon is enrolled, with every seam of the
// managed commands replaced: the link is a pipe the memory witness polls, the
// clock is fake, and each seam records its call.
type homeRig struct {
	*managedPilot
	t     *testing.T
	clock *fakeClock
	polls sync.WaitGroup

	mu     sync.Mutex
	calls  []string
	stores []*enrollment.Store
	links  []*pipeListener
	// ledger and head are the store's ledger and launch head just before
	// its last shutdown.
	ledger assignment.Ledger
	head   cp.LaunchHead
	// beforeShutdown, when set, runs at the start of the shutdown seam.
	beforeShutdown func()

	// The seams of serving: the activation state the reader returns, the
	// refresh ticks, the gate peers and the gate listener.
	gating
}

func newHomeRig(t *testing.T) *homeRig {
	t.Helper()
	r := &homeRig{managedPilot: newManagedPilot(t), t: t,
		clock: &fakeClock{boot: 9_000_000_000_000, real: 1_800_000_000_000_000_000}}
	r.gating = newGating()
	t.Cleanup(r.polls.Wait)
	r.enrolled(t)
	return r
}

func (r *homeRig) record(call string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, call)
}

// recorded returns the calls so far and forgets them.
func (r *homeRig) recorded() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	calls := r.calls
	r.calls = nil
	return calls
}

// lastStore is the store the last managed open returned.
func (r *homeRig) lastStore() *enrollment.Store {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.stores) == 0 {
		r.t.Fatal("no store was opened")
	}
	return r.stores[len(r.stores)-1]
}

// recordingListener records its first close.
type recordingListener struct {
	net.Listener
	once  sync.Once
	close func()
}

func (l *recordingListener) Close() error {
	l.once.Do(l.close)
	return l.Listener.Close()
}

// linkListener is the home's link listener: a pipe the memory witness polls
// until the listener closes.
func (r *homeRig) linkListener(address string) (net.Listener, error) {
	l := &pipeListener{incoming: make(chan net.Conn), closed: make(chan struct{})}
	remote := link.Remote{Address: address, ServerPin: r.p.home.tls.Fingerprint(), DialContext: l.dial}
	server, err := link.NewServer(r.tls, r.p.witness, remote, r.c.Slot)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.polls.Add(1)
	go func() {
		defer r.polls.Done()
		server.Poll(ctx, memoryWitness{r.w})
	}()
	go func() { <-l.closed; cancel() }()
	r.t.Cleanup(func() { l.Close() })
	r.mu.Lock()
	r.links = append(r.links, l)
	r.mu.Unlock()
	return &recordingListener{Listener: l, close: func() { r.record("link-closed") }}, nil
}

// linkServed reports whether the last link listener is still open.
func (r *homeRig) linkServed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.links) == 0 {
		return false
	}
	select {
	case <-r.links[len(r.links)-1].closed:
		return false
	default:
		return true
	}
}

// env is the environment of the rig: production seams wrapped to record their
// calls, the link replaced by the pipe and the host's values by made-up ones.
func (r *homeRig) env() *managedEnv {
	e := productionEnv()
	e.clock = r.clock
	e.bootID = func() (string, error) { return testBoot, nil }
	e.invocationID, e.pid, e.start = testInvocationID, 4242, 1_800_000_000
	e.listenLink = func(network, address string) (net.Listener, error) {
		r.record("link-listen")
		if network != "tcp" || address != r.c.Listen {
			r.t.Errorf("link listener on %s %s", network, address)
		}
		return r.linkListener(address)
	}
	connect := e.connect
	e.connect = func(ctx context.Context, ep *link.Endpoint, slot cp.Slot, home, session ed25519.PrivateKey) (cp.Client, error) {
		r.record("witness-connect")
		return connect(ctx, ep, slot, home, session)
	}
	start := e.startStore
	e.startStore = func(ctx context.Context, root enrollment.LedgerStore, b enrollment.Binding, client cp.Client,
		session ed25519.PrivateKey, restart *enrollment.Restart, l enrollment.LaunchLog) (*enrollment.Store, error) {
		s, err := start(ctx, root, b, client, session, restart, l)
		r.record("store-start")
		if s != nil {
			r.mu.Lock()
			r.stores = append(r.stores, s)
			r.mu.Unlock()
		}
		return s, err
	}
	shutdown := e.shutdown
	e.shutdown = func(ctx context.Context, s *enrollment.Store) (bool, error) {
		r.record("store-shutdown")
		if r.beforeShutdown != nil {
			r.beforeShutdown()
		}
		if l, err := s.Ledger(); err == nil {
			r.ledger = l
		}
		if h, err := s.LaunchHead(); err == nil {
			r.head = h
		}
		return shutdown(ctx, s)
	}
	r.serving(e)
	// The owner acknowledges the claim after a yield while the command waits.
	e.awaitHold = func(context.Context) error {
		r.record("hold-wait")
		r.acknowledge()
		return nil
	}
	return e
}

// run runs the command with the rig's environment and expects the exit code.
func (r *homeRig) run(want int, args ...string) (string, string) {
	r.t.Helper()
	var out, diag bytes.Buffer
	code := runEnv(r.env(), args, &out, &diag, 1000)
	if code != want {
		r.t.Fatalf("%q: exit %d, want %d; stdout %q, stderr %q", args, code, want, out.String(), diag.String())
	}
	return out.String(), diag.String()
}

func (r *homeRig) projectArgs(project string) []string {
	return []string{"project", "enroll", "--config", r.path, "--project", project, "--actor", "owner", "--authorization", "approval-" + project}
}

// enrollProject enrolls a project with one command.
func (r *homeRig) enrollProject(project string) {
	r.t.Helper()
	r.run(0, r.projectArgs(project)...)
}

// enrollSteps runs one session over some of a project's steps, to leave it
// part enrolled.
func (r *homeRig) enrollSteps(project string, steps ...string) {
	r.t.Helper()
	cmd, ok := parseCommand(r.projectArgs(project))
	c, err := loadConfig(r.path, fullPhase)
	must(r.t, err)
	if !ok {
		r.t.Fatal("the project arguments do not parse")
	}
	var out, diag bytes.Buffer
	must(r.t, projectSession(r.env(), cmd, c, steps, &out, &diag))
}

// acknowledge is the owner's slot-reclaim-ack at the witness: it lifts the
// advance hold a claim after a yield sets, against a status read.
func (r *homeRig) acknowledge() {
	r.t.Helper()
	admin := r.w.Administration().(cp.SlotAdministration)
	q := cp.ReadRequest{Slot: r.c.Slot}
	rand.Read(q.Challenge[:])
	v, err := admin.SlotStatus(r.t.Context(), q)
	must(r.t, err)
	info, err := cp.VerifySlotView(r.p.witness, cp.OpSlotStatus, q, v)
	must(r.t, err)
	if !info.Hold && !info.HoldNext && info.SinceAck == 0 {
		return
	}
	m := cp.ControlMutation{Expected: info.Position(r.c.Slot)}
	rand.Read(m.ID[:])
	_, err = admin.AckReclaim(r.t.Context(), cp.ReclaimAck{ControlMutation: m, Seen: info.Seen()})
	must(r.t, err)
}

// witness is the slot's state at the memory witness, read by the owner.
func (r *homeRig) witness() cp.State {
	r.t.Helper()
	q := cp.ReadRequest{Slot: r.c.Slot}
	rand.Read(q.Challenge[:])
	v, err := r.w.Administration().Read(r.t.Context(), q)
	must(r.t, err)
	return v.Current
}

// yielded fails unless the witness shows no session: the home yielded it.
func (r *homeRig) yielded() {
	r.t.Helper()
	if s := r.witness(); s.SessionKeyID != "" {
		r.t.Fatalf("the witness still shows session %s", s.SessionKeyID)
	}
}

// ordinaryClaim fails unless the last store started with an ordinary claim.
func (r *homeRig) ordinaryClaim() {
	r.t.Helper()
	if got := r.lastStore().Restarted(); got.Resumed != nil || got.Reclaim != nil {
		r.t.Fatalf("the start was not an ordinary claim: %+v", got)
	}
}

// expectCalls fails unless the recorded calls are want.
func (r *homeRig) expectCalls(want ...string) {
	r.t.Helper()
	if got := r.recorded(); !slices.Equal(got, want) {
		r.t.Fatalf("calls %s, want %s", strings.Join(got, " "), strings.Join(want, " "))
	}
}
