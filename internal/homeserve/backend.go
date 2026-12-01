package homeserve

import (
	"context"
	"errors"
	"sync"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
	"ataniq/internal/homegate"
)

// Store is the part of the home's admitted store that the backend uses. The
// backend never appends to the ledger, never shuts the store down and never
// calls the witness but through WitnessView.
type Store interface {
	BindLaunch(ctx context.Context, req enrollment.LaunchRequest, issue enrollment.IssueFunc) ([]byte, error)
	LookupLaunch(ctx context.Context, requestID string) (line []byte, head checkpoint.LaunchHead, found bool, err error)
	LaunchesSince(ctx context.Context, seq uint64, limit int) ([][]byte, checkpoint.LaunchHead, error)
	LatestLaunches(ctx context.Context) ([][]byte, checkpoint.LaunchHead, error)
	LaunchHead() (checkpoint.LaunchHead, error)
	Ledger() (assignment.Ledger, error)
	// Heads reads the ledger's checkpoint and the launch head in one hold
	// of the store lock: a watch is sent only a pair the home held.
	Heads() (assignment.Checkpoint, checkpoint.LaunchHead, error)
	WitnessView(ctx context.Context, challenge checkpoint.ID) (enrollment.WitnessRead, error)
	LastWitnessView() (enrollment.WitnessRead, bool)
}

var (
	_ Store            = (*enrollment.Store)(nil)
	_ homegate.Backend = (*Backend)(nil)
)

// Config is what the command that serves the gate gives the backend.
type Config struct {
	// Store is the home's admitted store, started with its launch log.
	Store Store
	// Binding is the home's installation binding: the ledger header, the
	// witness slot, its epoch and the witness's key.
	Binding enrollment.Binding
	// Daemon is the enrolled daemon's pin. Its authority is the ledger's and
	// its store is the daemon store word.
	Daemon homegate.DaemonPin
	// BootID is the host's boot identity, the one every record carries.
	BootID string
	// Clock reads CLOCK_BOOTTIME and CLOCK_REALTIME: KernelClock, or the
	// store's own clock.
	Clock enrollment.Clock
	// Activation reads the managed activation record. Nil means the
	// activation package's Load.
	Activation func() activation.State
	// Epochs keeps the highest activation epoch the home accepted.
	Epochs EpochStore
	// Ticks returns the channel of a ticker and its stop function. Nil means
	// a time.Ticker.
	Ticks func(time.Duration) (<-chan time.Time, func())
}

// ErrFenced is what Run returns once the witness showed the home's session
// lost, by another session, a higher fence or the slot's retirement: the
// command closes the store and exits non-zero.
var ErrFenced = errors.New("homeserve: the witness shows another session or a higher fence")

// Backend serves the gate over the store. Its methods may run at the same
// time for two connections.
type Backend struct {
	cfg        Config
	activation func() activation.State
	ticks      func(time.Duration) (<-chan time.Time, func())
	// row reads a row of the ledger the issue function is given. It is the
	// ledger's own Row; the package's tests put rows the ledger cannot hold in
	// its place.
	row func(assignment.Ledger, assignment.Key) (assignment.Row, bool)

	fenced    chan struct{}
	done      chan struct{}
	fenceOnce sync.Once
	closeOnce sync.Once

	mu       sync.Mutex
	bucket   bucket
	watchers map[*watcher]struct{}
	closed   bool // no watch is open or opens again
}

// New checks the configuration and returns a backend. It starts nothing: Run
// refreshes the witness view.
func New(cfg Config) (*Backend, error) {
	switch {
	case cfg.Store == nil:
		return nil, errors.New("homeserve: no store")
	case cfg.Clock == nil:
		return nil, errors.New("homeserve: no clock")
	case cfg.Epochs == nil:
		return nil, errors.New("homeserve: no store of the seen activation epoch")
	case cfg.BootID == "":
		return nil, errors.New("homeserve: no boot identity")
	case cfg.Daemon.Authority != cfg.Binding.Header.Authority:
		return nil, errors.New("homeserve: the daemon pin's authority is not the ledger's")
	case cfg.Daemon.Store != launchrec.DaemonStore:
		return nil, errors.New("homeserve: the daemon pin's store is not " + launchrec.DaemonStore)
	}
	b := &Backend{
		cfg:        cfg,
		activation: cfg.Activation,
		ticks:      cfg.Ticks,
		row:        assignment.Ledger.Row,
		fenced:     make(chan struct{}),
		done:       make(chan struct{}),
		watchers:   make(map[*watcher]struct{}),
	}
	if b.activation == nil {
		b.activation = activation.Load
	}
	if b.ticks == nil {
		b.ticks = func(d time.Duration) (<-chan time.Time, func()) {
			t := time.NewTicker(d)
			return t.C, t.Stop
		}
	}
	return b, nil
}

// Fenced is closed once a call saw the witness show another session, a
// higher fence or the slot retired. From then every method refuses
// witness-fenced, and the issue function refuses a bind already waiting on
// the store.
func (b *Backend) Fenced() <-chan struct{} { return b.fenced }

func (b *Backend) isFenced() bool {
	select {
	case <-b.fenced:
		return true
	default:
		return false
	}
}

// fence marks the home fenced and ends every watch.
func (b *Backend) fence() {
	b.fenceOnce.Do(func() {
		close(b.fenced)
		b.closeWatchers()
	})
}

// observe fences the backend when err shows the home's witness session lost:
// the store's fenced refusal, or a read that found the slot retired. A
// retirement clears the session and raises the fence; the store refuses the
// read before it compares them and keeps its installed view, but stops under
// its lock before it answers, and the backend latches it here: a young view
// of a retired slot must issue nothing (N1 section 2.4).
func (b *Backend) observe(err error) {
	var e *enrollment.Error
	if errors.As(err, &e) && (e.Reason == enrollment.WitnessFenced || e.Reason == enrollment.Retired) {
		b.fence()
	}
}

// Close stops Run and closes every watch channel. It does not close the store.
func (b *Backend) Close() error {
	b.closeOnce.Do(func() {
		close(b.done)
		b.closeWatchers()
	})
	return nil
}
