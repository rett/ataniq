package launcher

import (
	"os"
	"sync"
	"testing"

	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/unitid"
)

const (
	invA = "0123456789abcdef0123456789abcdef"
	invB = "fedcba9876543210fedcba9876543210"
)

const (
	bootA = "0f8e7d6c-5b4a-4938-8271-605f4e3d2c1b"
	bootB = "1a2b3c4d-5e6f-4789-8a9b-0c1d2e3f4a5b"
)

// fakeClock is a Clock a test sets.
type fakeClock struct {
	mu   sync.Mutex
	boot string
	now  uint64
	err  error
}

func newClock() *fakeClock { return &fakeClock{boot: bootA, now: 1_005_000_000_000} }

func (c *fakeClock) BootID() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.boot, c.err
}

func (c *fakeClock) Boottime() (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now, c.err
}

func (c *fakeClock) set(boot string, now uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.boot, c.now = boot, now
}

// config returns the Config of the tree with the fake clock and no other seam.
func (tr *tree) config(clock Clock) *Config {
	return &Config{Root: tr.root, Layout: tr.lay, Mode: hostlayout.Mode, Clock: clock}
}

// launchNames returns the holder and workload name of a launch of the fixture
// authority and incarnation.
func launchNames(t testing.TB, role string, epoch uint64, intent string, parent *launchRef) (holder, workload string, digest string) {
	t.Helper()
	tup := unitid.Tuple{Authority: tAuthority, Incarnation: tIncarnation, Role: role, Launch: unitid.Launch{Epoch: epoch, Intent: intent}}
	if parent != nil {
		tup.Parent = &unitid.Launch{Epoch: uint64(parent.RoleEpoch), Intent: parent.Intent}
	}
	d, err := tup.Digest()
	if err != nil {
		t.Fatal(err)
	}
	holder, _ = d.UnitName(unitid.Holder)
	workload, _ = d.UnitName(unitid.Workload)
	return holder, workload, d.String()
}

func intentOf(c byte) string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = c
	}
	return string(b)
}

// consumedFor returns a consumed record for the launch of the lead role of the
// project with the epoch, in the boot.
func consumedFor(t testing.TB, role string, epoch uint64, intent string, parent *launchRef, boot string) *consumedRec {
	t.Helper()
	h, w, d := launchNames(t, role, epoch, intent, parent)
	return &consumedRec{
		BootID: boot, Inst16: tInst16, Incarnation: tIncarnation, LogID: tLogID,
		LaunchID: launchRef{Intent: intent, RoleEpoch: frame.Counter(epoch)}, Role: role, Parent: parent,
		TupleDigest: d, Names: []string{h, w}, RecordDigest: sum([]byte(h + w)),
	}
}

func readFile(t testing.TB, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

type chownCall struct {
	name     string
	uid, gid int
}
