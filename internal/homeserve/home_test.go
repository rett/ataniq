package homeserve

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/assignment/wire"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
	"ataniq/internal/homeproject"
)

// homeCase is one case of TestHomeBackend. Each file adds its cases.
type homeCase struct {
	name string
	run  func(*testing.T)
}

var homeCases []homeCase

func addCases(cs ...homeCase) { homeCases = append(homeCases, cs...) }

func TestHomeBackend(t *testing.T) {
	for _, c := range homeCases {
		t.Run(c.name, c.run)
	}
}

// Made-up values of the rig.
var testAuthority = func() string {
	sum := sha256.Sum256([]byte("homeserve test instance"))
	return hex.EncodeToString(sum[:])
}()

const (
	testIncarnation = "00112233445566778899aabbccddeeff"
	testBoot        = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	otherBoot       = "1b2c3d4e-5f60-4b7c-8d9e-0f1a2b3c4d5e"
	testUID         = 4242
	testCgroup      = "/system.slice/test-daemon.service"
	// The fake clock starts here: a boot time and a real time in nanoseconds.
	startBoot = 9_000_000_000_000
	startReal = 1_800_000_000_000_000_000
)

func hexOf(seed string, n int) string {
	sum := sha256.Sum256([]byte(seed))
	s := hex.EncodeToString(sum[:])
	for len(s) < n {
		s += s
	}
	return s[:n]
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, k, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func pubOf(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// fakeClock is the clock of the store and of the backend.
type fakeClock struct {
	mu         sync.Mutex
	boot, real uint64
}

func (c *fakeClock) Boottime() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.boot }
func (c *fakeClock) Realtime() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.real }

// advance moves the boot clock by boot and the real clock by real (which may
// be negative).
func (c *fakeClock) advance(boot time.Duration, real time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.boot += uint64(boot)
	c.real = uint64(int64(c.real) + int64(real))
}

// countingWitness counts the session reads the store makes of the witness.
type countingWitness struct {
	checkpoint.SessionClient
	reads atomic.Int64
}

func (c *countingWitness) SessionRead(ctx context.Context, q checkpoint.ReadRequest) (checkpoint.View, error) {
	c.reads.Add(1)
	return c.SessionClient.SessionRead(ctx, q)
}

// spyStore is the real store with its refreshes (a read with no challenge
// given) announced.
type spyStore struct {
	Store
	refreshed chan struct{}
}

func (s *spyStore) WitnessView(ctx context.Context, challenge checkpoint.ID) (enrollment.WitnessRead, error) {
	r, err := s.Store.WitnessView(ctx, challenge)
	if challenge == (checkpoint.ID{}) {
		select {
		case s.refreshed <- struct{}{}:
		default:
		}
	}
	return r, err
}

// rig is a real store, enrolled at a checkpoint.Memory witness, with managed
// rows seeded through homeproject, and a backend over it.
type rig struct {
	t       *testing.T
	ctx     context.Context
	clock   *fakeClock
	w       *checkpoint.Memory
	witness *countingWitness
	home    ed25519.PrivateKey
	witKey  ed25519.PrivateKey
	daemon  ed25519.PrivateKey
	root    string
	bindDir string
	b       enrollment.Binding
	store   *enrollment.Store
	spy     *spyStore
	signer  assignment.Signer
	pin     homegate.DaemonPin
	ticks   chan time.Time
	be      *Backend
}

func newRig(t *testing.T, projects ...string) *rig {
	t.Helper()
	if len(projects) == 0 {
		projects = []string{"alpha"}
	}
	r := &rig{t: t, ctx: t.Context(), clock: &fakeClock{boot: startBoot, real: startReal},
		home: newKey(t), witKey: newKey(t), daemon: newKey(t), ticks: make(chan time.Time)}
	r.root, r.bindDir = t.TempDir(), t.TempDir()
	must(t, os.Chmod(r.root, 0o700))
	must(t, os.Chmod(r.bindDir, 0o700))
	slot := checkpoint.Slot{Witness: "w", Authority: testAuthority, Store: "home-store"}
	var err error
	r.w, err = checkpoint.NewMemory(slot.Witness, 1, r.witKey)
	must(t, err)
	must(t, r.w.Grant(slot, pubOf(r.home), true))
	r.b, err = enrollment.Enroll(r.ctx, enrollment.FileRoot{Path: r.root}, r.w.Administration(), slot, 1, r.home, pubOf(r.witKey), nil)
	must(t, err)
	session := newKey(t)
	c, err := r.w.Connect(slot, r.home, session, pubOf(r.witKey))
	must(t, err)
	r.witness = &countingWitness{SessionClient: c.(checkpoint.SessionClient)}
	r.store, err = enrollment.StartWithLaunchLog(r.ctx, enrollment.FileRoot{Path: r.root}, r.b, r.witness, session, nil, nil,
		enrollment.LaunchLog{BindingDir: r.bindDir, HomeKey: r.home, Clock: r.clock})
	must(t, err)
	t.Cleanup(func() { r.store.Close() })
	r.signer, err = wire.NewSigner(r.b.Header, r.home)
	must(t, err)
	r.spy = &spyStore{Store: r.store, refreshed: make(chan struct{}, 1)}
	r.pin = homegate.DaemonPin{UID: testUID, Authority: testAuthority, Incarnation: testIncarnation,
		Store: launchrec.DaemonStore, PublicKey: pubOf(r.daemon)}
	r.be, err = New(Config{Store: r.spy, Binding: r.b, Daemon: r.pin, BootID: testBoot, Clock: r.clock, Ticks: r.tickSource})
	must(t, err)
	t.Cleanup(func() { r.be.Close() })
	for _, p := range projects {
		r.seed(p)
	}
	must(t, r.be.Refresh(r.ctx))
	r.witness.reads.Store(0)
	return r
}

func (r *rig) tickSource(time.Duration) (<-chan time.Time, func()) { return r.ticks, func() {} }

// holder is the daemon's binding as the row of a project records it.
func (r *rig) holder(project string) assignment.Binding {
	return assignment.Binding{Authority: testAuthority, Conversation: "conversation-" + project, ID: "binding-" + project,
		Incarnation: testIncarnation, Kind: "managed", Store: launchrec.DaemonStore}
}

func (r *rig) key(project string) assignment.Key {
	return assignment.Key{Home: testAuthority, Project: project, Role: "lead"}
}

// seed enrolls one managed project row through homeproject, appending each
// event and advancing the witness as the owner's command does.
func (r *rig) seed(project string) {
	t := r.t
	t.Helper()
	p := homeproject.Project{Header: r.b.Header, Key: r.key(project), Holder: r.holder(project),
		Actor: "owner", Authorization: "approval-" + project}
	steps := []func(assignment.Ledger) (assignment.Event, error){
		func(l assignment.Ledger) (assignment.Event, error) { return homeproject.Seed(l, p, r.signer) },
		func(l assignment.Ledger) (assignment.Event, error) {
			return homeproject.ConfirmReceipt(l, p, r.signer, homeproject.Route)
		},
		func(l assignment.Ledger) (assignment.Event, error) { return homeproject.Open(l, p, r.signer) },
	}
	for _, step := range steps {
		l, err := r.store.Ledger()
		must(t, err)
		e, err := step(l)
		must(t, err)
		_, err = enrollment.AppendAndAdvance(r.ctx, r.store, e)
		must(t, err)
	}
}

func (r *rig) ledger() assignment.Ledger {
	l, err := r.store.Ledger()
	must(r.t, err)
	return l
}

func (r *rig) session() homegate.Session { return homegate.Session{ID: 1} }

// refused fails unless err is a refusal with the code.
func refused(t *testing.T, err error, code string) *homegate.Refusal {
	t.Helper()
	var ref *homegate.Refusal
	if !errors.As(err, &ref) || ref.Code != code {
		t.Fatalf("got %v, want a %s refusal", err, code)
	}
	if len(ref.Detail) > homegate.MaxDetail {
		t.Fatalf("detail of %d bytes", len(ref.Detail))
	}
	return ref
}
