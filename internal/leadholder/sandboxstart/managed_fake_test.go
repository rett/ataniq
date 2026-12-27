//go:build linux

package sandboxstart

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// The fakes and samples of the managed half of the sequence. Every value is
// obvious test bytes.

// goldenInputsFile is managedprovision's golden managed inputs file, which this
// package may read (its brief, lead question 3).
const goldenInputsFile = "../../managedprovision/testdata/inputs.golden"

// goldenManaged reads and decodes the golden managed inputs file, with a
// provider host that the managed policy takes (withPolicyHost).
func goldenManaged(t *testing.T) (managedprovision.Managed, []byte) {
	t.Helper()
	raw, err := os.ReadFile(goldenInputsFile)
	if err != nil {
		t.Fatal(err)
	}
	m, err := managedprovision.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return withPolicyHost(t, m, raw)
}

// withPolicyHost is a golden managed file, m of the bytes raw, as the judge of
// a managed start takes it. The goldens name a provider host under .invalid.
// When the managed policy has an egress proxy, the copy names the first of its
// tunnel hosts instead and is encoded again; without a proxy, any host is
// taken and the golden itself comes back.
func withPolicyHost(t *testing.T, m managedprovision.Managed, raw []byte) (managedprovision.Managed, []byte) {
	t.Helper()
	p := managedPolicyOf(t)
	if !p.HasProxy() {
		return m, raw
	}
	in, err := parseInputs(m.Inputs)
	if err != nil {
		t.Fatal(err)
	}
	const key = `"provider_host":"`
	old := key + in.ProviderHost + `"`
	if n := strings.Count(string(m.Inputs), old); n != 1 {
		t.Fatalf("the golden holds %d times %s", n, old)
	}
	m.Inputs = []byte(strings.Replace(string(m.Inputs), old, key+p.TunnelHosts()[0]+`"`, 1))
	return m, encodeManaged(t, m)
}

// sampleTuple is a lead's launch of the project, epoch 3.
func sampleTuple(project string) unitid.Tuple {
	return unitid.Tuple{
		Authority: strings.Repeat("a1", 32), Incarnation: strings.Repeat("b2", 16),
		Role: project + "/lead", Launch: unitid.Launch{Epoch: 3, Intent: strings.Repeat("c3", 16)},
	}
}

// editInner returns m with its inner inputs changed by edit, on the decoded
// object, encoded compact again.
func editInner(t *testing.T, m managedprovision.Managed, edit func(map[string]any)) managedprovision.Managed {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(m.Inputs, &obj); err != nil {
		t.Fatal(err)
	}
	edit(obj)
	b, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	m.Inputs = b
	m.Agent.Argv = append([]string(nil), m.Agent.Argv...)
	m.Agent.Env = append([]string(nil), m.Agent.Env...)
	return m
}

// encodeManaged is the canonical file of m.
func encodeManaged(t *testing.T, m managedprovision.Managed) []byte {
	t.Helper()
	raw, err := managedprovision.Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// sub returns obj[key] as an object.
func sub(obj map[string]any, key string) map[string]any { return obj[key].(map[string]any) }

// ---- the starter's rig ----

// pipeConn is one end of a net.Pipe as a LinkConn; a pipe has no half close.
type pipeConn struct{ net.Conn }

func (c pipeConn) Admit() error      { return nil }
func (c pipeConn) CloseWrite() error { return c.Conn.Close() }

// wHost is the fake system as the starter's host, with a ptrace floor ("" is
// unreadable) that wAssert answers.
type wHost struct {
	*fakeSystem
	ptrace string
	// resolve, when set, is the resolver ResolveSources runs the sources
	// through (mountpoints.ResolveSourcesWith); nil is the fake system's,
	// which resolves every path to itself.
	resolve func(string) (string, error)
	// idRoot, when set, is a folder of the test's tree whose identity, and
	// the identities below it, Identity reads from the real file system
	// (identityBelow); every other path has none, as in the fake system.
	idRoot string
}

func (h *wHost) Assert() assert.System {
	return wAssert{h.fakeSystem.assertSys, &h.ptrace, h.idRoot}
}

// identityBelow is the identity of p as System.Identity reads it (lstat,
// without following a link at its end) when p is root or lies below it, and
// other's answer for every other path. An empty root is no root.
func identityBelow(root, p string, other func(string) (assert.FileIdentity, error)) (assert.FileIdentity, error) {
	if root == "" || (p != root && !strings.HasPrefix(p, root+"/")) {
		return other(p)
	}
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		return assert.FileIdentity{}, err
	}
	return assert.FileIdentity{Device: st.Dev, Inode: st.Ino}, nil
}

// ResolveSources is the fake system's, or the real resolution of
// mountpoints through h.resolve when the test gave one.
func (h *wHost) ResolveSources(in profile.Inputs) (mountpoints.Resolution, error) {
	if h.resolve == nil {
		return h.fakeSystem.ResolveSources(in)
	}
	if err := h.hit("ResolveSources"); err != nil {
		return mountpoints.Resolution{}, err
	}
	return mountpoints.ResolveSourcesWith(in, h.resolve, func(string) (string, error) { return "", syscall.EINVAL })
}

type wAssert struct {
	*fakeAssertSystem
	ptrace *string
	idRoot string
}

func (a wAssert) Identity(p string) (assert.FileIdentity, error) {
	return identityBelow(a.idRoot, p, a.fakeAssertSystem.Identity)
}

func (a wAssert) ReadFile(p string, limit int) ([]byte, error) {
	if p == ptraceScopeFile && *a.ptrace != "" {
		return []byte(*a.ptrace), nil
	}
	return a.fakeAssertSystem.ReadFile(p, limit)
}

// fakeWChild exits when the test closes exited; fakeWLauncher records each
// vector and starts nothing.
type fakeWChild struct {
	mu            sync.Mutex
	exited        chan struct{}
	status        startwire.Exit
	stops, closes int
}

func (k *fakeWChild) Exited() <-chan struct{} { return k.exited }
func (k *fakeWChild) Stop(time.Duration)      { k.mu.Lock(); k.stops++; k.mu.Unlock() }
func (k *fakeWChild) Status() startwire.Exit  { return k.status }
func (k *fakeWChild) Close() error            { k.mu.Lock(); k.closes++; k.mu.Unlock(); return nil }

type fakeWLauncher struct {
	mu       sync.Mutex
	argv     [][]string
	kid      *fakeWChild
	launched chan struct{}
}

func (l *fakeWLauncher) Launch(argv []string) (WorkloadChild, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.argv = append(l.argv, append([]string(nil), argv...))
	close(l.launched)
	return l.kid, nil
}

func (l *fakeWLauncher) launches() int { l.mu.Lock(); defer l.mu.Unlock(); return len(l.argv) }

// wRig is a starter over temporary trees: root's files below a rule root of
// the test's own (inputs /sbx/sample/lead.json, the tools in /bin), a real
// workspace, a fake host and launcher, and a scripted holder over a pipe.
type wRig struct {
	t                    *testing.T
	base, root, ws, hook string
	m                    managedprovision.Managed
	raw                  []byte
	tup                  unitid.Tuple
	pinned               startwire.FileID
	host                 *wHost
	lch                  *fakeWLauncher
	cfg                  WorkloadConfig
	editStart            func(*startwire.Start)
	onReady              func(c net.Conn, r startwire.Ready) bool
	afterLaunch          func(c net.Conn) bool
	frames               []startwire.Body
}

const rigInputs = "/sbx/sample/lead.json"

func writeFile(t *testing.T, p string, data []byte, mode os.FileMode) {
	t.Helper()
	mkdir(t, filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, data, mode); err != nil || os.Chmod(p, mode) != nil {
		t.Fatal(p, err)
	}
}

func identityOf(t *testing.T, p string) assert.FileIdentity {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return assert.FileIdentity{Device: st.Dev, Inode: st.Ino}
}

// newWRig builds the trees; edit changes the managed file before it is
// written, whose profile digest the rig then pins.
func newWRig(t *testing.T, edit func(r *wRig, m *managedprovision.Managed)) *wRig {
	t.Helper()
	base := realpath(t, t.TempDir())
	r := &wRig{t: t, base: base, root: base + "/r", ws: base + "/ws", tup: sampleTuple("sample"), pinned: startwire.FileID{Dev: 9, Ino: 99}}
	stem, _ := StemOf(r.tup)
	r.hook = base + "/i/hook/" + stem
	mkdir(t, r.root, 0o755)
	mkdir(t, r.ws+"/state", 0o700)
	mkdir(t, r.ws+"/run", 0o700)
	gm, _ := goldenManaged(t)
	r.m = editInner(t, gm, func(o map[string]any) {
		o["state_root"], o["runtime_root"] = r.ws+"/state", r.ws+"/run"
		o["executables"] = map[string]any{"pasta": "/bin/pasta", "bwrap": "/bin/bwrap", "probe": "/bin/probe"}
	})
	r.m.Workspace = r.ws
	if edit != nil {
		edit(r, &r.m)
	}
	r.m.ProfileDigest = strings.Repeat("0", 64)
	if pin, err := r.pin(); err == nil {
		r.m.ProfileDigest, _ = pin.Digest()
	}
	r.raw = encodeManaged(t, r.m)
	for _, name := range []string{"pasta", "bwrap", "probe"} {
		writeFile(t, r.root+"/bin/"+name, []byte("sample "+name+"\n"), 0o755)
	}
	writeFile(t, r.root+rigInputs, r.raw, 0o644)
	writeFile(t, r.root+"/sbx/sample/lead.lock", nil, 0o640)
	writeFile(t, r.root+"/sbx/sample/lead.provisioned", nil, 0o644)
	var st unix.Stat_t
	if err := unix.Stat(r.root+"/sbx/sample/lead.lock", &st); err != nil {
		t.Fatal(err)
	}
	r.host = &wHost{fakeSystem: newFakeSystem(&world{t: t}), ptrace: "2\n"}
	r.lch = &fakeWLauncher{kid: &fakeWChild{exited: make(chan struct{}), status: startwire.Exit{How: startwire.HowExited, Code: 7}}, launched: make(chan struct{})}
	r.cfg = WorkloadConfig{
		HookDir: r.hook, InputsPath: rigInputs, Pinned: r.pinned,
		WorkDir: identityOf(t, r.ws), Self: identityOf(t, r.root+"/bin/probe"), GID: st.Gid,
		Rule: managedprovision.Rule{Root: r.root, Owner: uint32(os.Geteuid())}, Host: r.host, Launcher: r.lch,
		After: func(time.Duration) <-chan time.Time { return nil },
	}
	return r
}

// pin is the profile inputs of the rig's file, as both halves compute them.
func (r *wRig) pin() (profile.Inputs, error) {
	mi, err := JudgeManaged(r.m, r.raw, r.tup)
	if err != nil {
		return profile.Inputs{}, err
	}
	return managedPin(mi.Inputs)
}

// expected is the plan the holder computes for the rig: the starter's steps,
// on a host where no path is a link.
func (r *wRig) expected() *plan.Plan {
	t := r.t
	t.Helper()
	pin, err := r.pin()
	if err != nil {
		t.Fatal(err)
	}
	mi, _ := JudgeManaged(r.m, r.raw, r.tup)
	resolve := r.host.resolve
	if resolve == nil {
		resolve = func(p string) (string, error) { return p, nil }
	}
	res, err := mountpoints.ResolveSourcesWith(pin, resolve, func(string) (string, error) { return "", syscall.EINVAL })
	present, _ := presentOf(pin, res, func(string) bool { return true })
	walks, werr := mountpoints.PlanWalks(pin)
	p, _, perr := buildManagedPlan(managedPlanInput{in: mi.Inputs, pin: pin, hostSources: res.HostSources(), present: present, walks: walks, gate: gateFor(r.hook, r.pinned, r.tup)})
	if err = errors.Join(err, werr, perr); err != nil {
		t.Fatal(err)
	}
	return p
}

// run runs the starter against a holder that sends an honest start (changed by
// editStart), answers each ready with launch unless onReady says it is done,
// and reads every frame until the end of the connection.
func (r *wRig) run() WorkloadResult {
	r.t.Helper()
	l, _ := WireLaunch(r.tup)
	launchDir, _ := LaunchFolderOf(r.hook)
	start := startwire.Start{
		V: startwire.Version, Launch: l, InputsSHA256: managedprovision.Digest(r.raw), Gate: r.pinned,
		HolderFacts: startwire.HolderFacts{Paths: []string{launchDir, r.hook}, Identities: []startwire.FileID{{Dev: 7, Ino: 70}},
			Canary: startwire.Canary{TCP: "127.0.0.1:40123", Abstract: "ataniq-canary-sample"}},
		Plan: planRef(r.expected()),
	}
	if r.editStart != nil {
		r.editStart(&start)
	}
	sc, hc := net.Pipe()
	r.cfg.Conn = pipeConn{Conn: sc}
	done := make(chan []startwire.Body, 1)
	go func() {
		var got []startwire.Body
		defer func() { hc.Close(); done <- got }()
		rd := startwire.NewHolderReader(hc)
		for i := 0; ; i++ {
			b, err := rd.Next()
			if err != nil {
				return
			}
			got = append(got, b)
			if i == 0 && startwire.Write(hc, start) != nil {
				return
			}
			if rdy, ok := b.(startwire.Ready); ok {
				if r.onReady != nil && r.onReady(hc, rdy) || startwire.Write(hc, startwire.LaunchOrder{V: startwire.Version, PlanDigest: rdy.Plan.Digest}) != nil {
					return
				}
				if r.afterLaunch != nil && r.afterLaunch(hc) {
					return
				}
			}
		}
	}()
	res := RunWorkload(context.Background(), r.cfg)
	r.frames = <-done
	return res
}

// ---- the holder's rig ----

// eventLog keeps the events of a start in order.
type eventLog struct {
	mu sync.Mutex
	ev []string
}

func (l *eventLog) add(e string) { l.mu.Lock(); l.ev = append(l.ev, e); l.mu.Unlock() }
func (l *eventLog) list() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.ev...)
}

// fakeClock gives one channel per call of after, by limit and call number,
// so that two waits of the same limit never share one; fireCall closes the
// channel of the n-th call of a limit (from 0), made at once when that call
// is still to come.
type fakeClock struct {
	mu    sync.Mutex
	ch    map[time.Duration][]chan time.Time
	calls map[time.Duration]int
}

func (c *fakeClock) get(d time.Duration, n int) chan time.Time {
	if c.ch == nil {
		c.ch, c.calls = map[time.Duration][]chan time.Time{}, map[time.Duration]int{}
	}
	for len(c.ch[d]) <= n {
		c.ch[d] = append(c.ch[d], make(chan time.Time))
	}
	return c.ch[d][n]
}
func (c *fakeClock) after(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.calls[d]
	ch := c.get(d, n)
	c.calls[d] = n + 1
	return ch
}
func (c *fakeClock) fireCall(d time.Duration, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.get(d, n))
}

// refuseBound is the failure bound of a held fake: a fake that a right holder
// ends returns, or fires its wait, only when the bound passes, so that a wrong
// holder fails the case instead of hanging the package. A passing run never
// waits on it.
const refuseBound = 5 * time.Second

// halfConn is one end of two pipes, one per direction, so that CloseWrite
// shuts the sending side alone; admit is its peer check. It records its
// writes, those before the peer check, its shutdown and its closes. When
// eofAs is set (before the connection is offered), a read that the pipe ends
// with io.EOF gives no byte and eofAs instead.
type halfConn struct {
	r, w           net.Conn
	admit, shutErr error
	eofAs          error
	log            *eventLog
	writes, early  [][]byte
	admitted, shut bool
	closes         int
}

func halfPair(admit error, log *eventLog) (holderSide, peer *halfConn) {
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	return &halfConn{r: a1, w: b1, admit: admit, log: log}, &halfConn{r: b2, w: a2}
}

func (c *halfConn) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	if err == io.EOF && c.eofAs != nil {
		return 0, c.eofAs
	}
	return n, err
}
func (c *halfConn) Write(b []byte) (int, error) {
	if c.log != nil && len(b) > 1 {
		c.log.add("release written")
	}
	if !c.admitted {
		c.early = append(c.early, append([]byte(nil), b...))
	}
	c.writes = append(c.writes, append([]byte(nil), b...))
	return c.w.Write(b)
}
func (c *halfConn) Admit() error { c.admitted = c.admit == nil; return c.admit }
func (c *halfConn) CloseWrite() error {
	if c.shutErr != nil {
		return c.shutErr
	}
	c.shut = true
	return c.w.Close()
}
func (c *halfConn) Close() error { c.closes++; c.w.Close(); return c.r.Close() }

// recConn is the holder's end of the starter's pipe, with its closes.
type recConn struct {
	net.Conn
	closes int
}

func (c *recConn) Admit() error      { return nil }
func (c *recConn) CloseWrite() error { return c.Conn.Close() }
func (c *recConn) Close() error      { c.closes++; return c.Conn.Close() }

// fakeLink is start.sock: the test offers connections; Close unlinks it.
// Accept holds the connection hold, once taken, until release is closed or
// ctx is done, and closes taken when it takes it.
type fakeLink struct {
	conns          chan LinkConn
	gate           startwire.FileID
	mu             sync.Mutex
	closes         int
	closed         chan struct{}
	notGone        bool
	closeErr       error
	hold           LinkConn
	taken, release chan struct{}
	log            *eventLog
}

func (l *fakeLink) Accept(ctx context.Context) (LinkConn, error) {
	select {
	case c := <-l.conns:
		if l.hold != nil && c == l.hold {
			close(l.taken)
			select {
			case <-l.release:
			case <-ctx.Done():
			}
		}
		return c, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-l.closed:
		return nil, errClosed
	}
}
func (l *fakeLink) Gate() startwire.FileID { return l.gate }
func (l *fakeLink) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closes++; l.closes == 1 {
		close(l.closed)
		l.log.add("link closed")
	}
	return l.closeErr
}
func (l *fakeLink) Gone() (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closes > 0 && !l.notGone, nil
}

// fakeStatus records the phases; served answers JudgedServed (nil: at once,
// once judged was set). hold makes JudgedServed a held answer: it closes
// entered, then returns ctx.Err() when its context ends, or nil when
// refuseBound passes.
type fakeStatus struct {
	mu      sync.Mutex
	set     []wire.StartStatus
	served  func(ctx context.Context) error
	log     *eventLog
	entered chan struct{}
}

func (s *fakeStatus) hold() {
	s.entered = make(chan struct{})
	var once sync.Once
	s.served = func(ctx context.Context) error {
		once.Do(func() { close(s.entered) })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(refuseBound):
			return nil
		}
	}
}

func (s *fakeStatus) Set(st wire.StartStatus) error {
	s.mu.Lock()
	s.set = append(s.set, st)
	s.mu.Unlock()
	if st.Phase == wire.StartReported {
		s.log.add("report read")
	}
	if st.Phase == wire.StartJudged {
		s.log.add("judged")
	}
	return nil
}
func (s *fakeStatus) JudgedServed(ctx context.Context) error {
	if s.served != nil {
		return s.served(ctx)
	}
	if last := s.last(); last.Phase != wire.StartJudged {
		return errors.New("judged was not written")
	}
	s.log.add("judged-served")
	return nil
}
func (s *fakeStatus) last() wire.StartStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.set) == 0 {
		return wire.StartStatus{}
	}
	return s.set[len(s.set)-1]
}

// countReleaser counts the asks of the release seam. hold makes it a held
// seam: it closes asked once, then returns ctx.Err() when its context ends
// (and records that it did), or nil when refuseBound passes.
type countReleaser struct {
	asks     int
	err      error
	log      *eventLog
	asked    chan struct{}
	once     sync.Once
	ctxEnded atomic.Bool
}

func (f *countReleaser) hold() { f.asked = make(chan struct{}) }

func (f *countReleaser) Release(ctx context.Context, _ ReleaseRequest) error {
	f.asks++
	f.log.add("release asked")
	if f.asked == nil {
		return f.err
	}
	f.once.Do(func() { close(f.asked) })
	select {
	case <-ctx.Done():
		f.ctxEnded.Store(true)
		return ctx.Err()
	case <-time.After(refuseBound):
		return nil
	}
}

// within waits for ch up to refuseBound and says whether it came.
func within(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	case <-time.After(refuseBound):
		return false
	}
}

// hHost is the holder's fake host: the sources pass, every row of the host is
// its own real path, the canary is assert's, and the outside reads are logged.
type hHost struct {
	sys     *fakeSystem
	log     *eventLog
	srcErr  error
	canary  []*assert.Canary
	sysctl  string
	records []string
	// resolve, when set, is the resolver of the rows of the host; nil
	// resolves every path to itself.
	resolve func(string) (string, error)
	// idRoot is as wHost's: the folder whose identities Identity reads from
	// the real file system.
	idRoot string
}

func (h *hHost) CheckSources(Inputs, string, string) ([]ExeRecord, error) {
	return []ExeRecord{{Name: "probe", Path: "/bin/probe", SHA256: strings.Repeat("0", 64)}}, h.srcErr
}
func (h *hHost) HostRows(pin profile.Inputs) (map[string]string, map[string]bool, error) {
	resolve := h.resolve
	if resolve == nil {
		resolve = func(p string) (string, error) { return p, nil }
	}
	res, err := mountpoints.ResolveSourcesWith(pin, resolve, func(string) (string, error) { return "", syscall.EINVAL })
	present, _ := presentOf(pin, res, func(string) bool { return true })
	return res.HostSources(), present, err
}
func (h *hHost) NewCanary() (*assert.Canary, error) {
	c, err := assert.NewCanary()
	if err == nil {
		h.canary = append(h.canary, c)
	}
	return c, err
}
func (h *hHost) Assert() assert.System { return hAssert{h.sys.assertSys, h.log, h.idRoot} }
func (h *hHost) Now() time.Time        { return h.sys.Now() }

type hAssert struct {
	*fakeAssertSystem
	log    *eventLog
	idRoot string
}

func (a hAssert) ReadFile(p string, limit int) ([]byte, error) {
	if p != profile.HostMachineIDFile { // read before any connection, for the user identity
		a.log.add("outside")
	}
	return a.fakeAssertSystem.ReadFile(p, limit)
}

func (a hAssert) Identity(p string) (assert.FileIdentity, error) {
	return identityBelow(a.idRoot, p, a.fakeAssertSystem.Identity)
}

// hRig is a holder over the starter's trees, with a scripted starter and
// inside probe on the other ends of pipes.
type hRig struct {
	*wRig
	link   *fakeLink
	status *fakeStatus
	rel    *countReleaser
	hh     *hHost
	clock  *fakeClock
	log    *eventLog
	hcfg   HolderConfig

	noStarter, starterGone, preLaunch, badGate bool
	lateAccept, noReport, goneAfterLaunch      bool
	gateShutErr, gateEOFAs                     error
	editReady                                  func(*startwire.Ready)
	endInstead                                 *startwire.End
	report                                     func(digest string) []byte
	afterReport                                func(g *halfConn)
	afterFrame                                 func(g *halfConn)

	// starterRecordings is the recordings folder the scripted starter's
	// command gives it (WorkloadConfig.RecordingsDir): its spec lists it.
	starterRecordings string

	starter             net.Conn
	hStarter            *recConn
	pre, bad, badHolder *halfConn
	late, lateHolder    *halfConn
	preGot              []byte
	gate, gatePeer      *halfConn
	admitByte           []byte
	frame               []byte
	peerDone            chan struct{}
	// ended is closed by run once RunHolder returned.
	ended chan struct{}
}

func newHRig(t *testing.T) *hRig { return newHRigWith(t, nil) }

// newHRigWith is newHRig over a managed file that edit changed (newWRig).
func newHRigWith(t *testing.T, edit func(r *wRig, m *managedprovision.Managed)) *hRig {
	r := &hRig{wRig: newWRig(t, edit), log: &eventLog{}, clock: &fakeClock{}}
	r.link = &fakeLink{conns: make(chan LinkConn, 4), gate: r.pinned, closed: make(chan struct{}), log: r.log}
	r.status = &fakeStatus{log: r.log}
	r.rel = &countReleaser{log: r.log}
	r.hh = &hHost{sys: r.host.fakeSystem, log: r.log}
	launchDir, _ := LaunchFolderOf(r.hook)
	unit, _ := r.tup.UnitName(unitid.Holder)
	r.hcfg = HolderConfig{
		Tuple: r.tup, InputsRaw: r.raw, Workspace: r.ws, LaunchFolder: launchDir, HookFolder: r.hook,
		Host: r.hh, Link: r.link, Status: r.status,
		Unit:    assert.ManagedUnit{OwnCgroup: "/system.slice/ataniq-sample.slice/" + unit, HolderUnit: unit, Slice: "ataniq-sample.slice"},
		Records: &fakeRecords{s: r.host.fakeSystem}, Release: r.rel, After: r.clock.after,
	}
	r.installLaunch(t)
	r.report = r.honestLine
	return r
}

// honestLine is the probe's report line: every inside result ok.
func (r *hRig) honestLine(digest string) []byte {
	rep := assert.Report{Version: assert.ReportVersion, Digest: digest}
	for _, a := range assert.Assertions() {
		if a.HasInside() {
			rep.Results = append(rep.Results, assert.Result{Number: a.Number, ID: a.ID, Status: assert.StatusOK, Detail: "sample"})
		}
	}
	return assert.EncodeLine(rep)
}

// honestReady is the ready an honest starter sends for the start frame.
// machineID is the lead's machine id by the rule, from the fake host's.
func (r *hRig) machineID() string {
	id, err := profile.LeadMachineID([]byte(fakeHostID), r.m.Project, r.m.LayoutRole, r.m.Workspace)
	if err != nil {
		r.t.Error(err)
	}
	return id
}

func (r *hRig) honestReady(start startwire.Start) startwire.Ready {
	p := r.expected()
	pin, _ := r.pin()
	mi, _ := JudgeManaged(r.m, r.raw, r.tup)
	c := start.HolderFacts.Canary
	facts := assert.HostFacts{HolderPaths: managedHolderPaths(r.hcfg.LaunchFolder, r.hook, r.starterRecordings, pin), LoopbackTCP: c.TCP, LoopbackTCP2: c.TCP2,
		AbstractSocket: c.Abstract, ProviderHost: mi.Inputs.ProviderHost, ManagedMarker: mi.Inputs.Sources.ManagedMarker}
	if pin.Identity.UserPlaces() {
		facts.MachineID = r.machineID()
	}
	spec, err := specBytes(pin, p, facts, idsFromWire(start.HolderFacts.Identities), r.host.Assert())
	if err != nil {
		r.t.Error(err)
	}
	return startwire.Ready{V: startwire.Version, Plan: planRef(p), Spec: spec, Walk: startwire.Walk{Made: true}, LockHeld: true,
		Steps: []startwire.Step{{Name: StepValidate, Status: "ok"}}, Versions: startwire.Versions{Pasta: "pasta 2024", Bwrap: "bubblewrap " + MinBwrapBindFD}, Notes: []string{}}
}

// offer puts a connection on start.sock and returns the peer's end.
func (r *hRig) offerHalf(admit error) (*halfConn, *halfConn) {
	h, p := halfPair(admit, r.log)
	r.link.conns <- h
	return h, p
}

// peer plays the starter and the inside probe.
func (r *hRig) peer(sc net.Conn) {
	defer close(r.peerDone)
	if r.noStarter {
		return
	}
	r.link.conns <- r.hStarter
	stem, _ := StemOf(r.tup)
	rd := startwire.NewStarterReader(sc)
	if startwire.Write(sc, startwire.Hello{V: startwire.Version, Stem: stem}) != nil {
		return
	}
	b, err := rd.Next()
	if err != nil {
		return
	}
	if r.starterGone {
		sc.Close()
		return
	}
	if r.preLaunch {
		_, r.pre = r.offerHalf(nil)
		r.preGot, _ = io.ReadAll(r.pre)
	}
	rdy := r.honestReady(b.(startwire.Start))
	if r.editReady != nil {
		r.editReady(&rdy)
	}
	var out startwire.Body = rdy
	if r.endInstead != nil {
		out = *r.endInstead
	}
	if r.lateAccept {
		// A connection that Accept has taken before ready, and hands over
		// only once ready was written: accepted before launch.
		r.lateHolder, r.late = halfPair(nil, r.log)
		r.link.hold, r.link.taken, r.link.release = r.lateHolder, make(chan struct{}), make(chan struct{})
		r.link.conns <- r.lateHolder
		<-r.link.taken
	}
	if startwire.Write(sc, out) != nil {
		return
	}
	if r.lateAccept {
		close(r.link.release)
	}
	if _, err := rd.Next(); err != nil {
		return
	}
	if r.goneAfterLaunch {
		// The starter is gone after launch and no gate comes: the gate wait
		// runs out only after the bound, unless the run ended first.
		sc.Close()
		go func() {
			select {
			case <-time.After(refuseBound):
				r.fireWait(waitGate)
			case <-r.ended:
			}
		}()
		return
	}
	if r.badGate {
		r.badHolder, r.bad = r.offerHalf(errors.New("another cgroup"))
	}
	r.gate, r.gatePeer = halfPair(nil, r.log)
	r.gate.shutErr, r.gate.eofAs = r.gateShutErr, r.gateEOFAs
	r.link.conns <- r.gate
	g := r.gatePeer
	r.admitByte = make([]byte, 1)
	if _, err := io.ReadFull(g, r.admitByte); err != nil {
		r.admitByte = nil
		return
	}
	if r.noReport {
		r.fireWait(waitReport) // no line: the report wait runs out
		r.frame, _ = io.ReadAll(g)
		return
	}
	if _, err := g.Write(r.report(r.expected().Digest)); err != nil {
		return
	}
	if r.afterReport != nil {
		r.afterReport(g)
	}
	r.frame, _ = io.ReadAll(g)
	if r.afterFrame != nil {
		r.afterFrame(g)
		return
	}
	g.CloseWrite()
}

// The holder's waits, in the order it starts them (the frame waits, of their
// own limit, aside).
const (
	waitStarter = iota
	waitReady
	waitGate
	waitReport
	waitServed
	waitEnd
)

// fireWait runs out the holder's wait w: the call of its limit that wait is,
// counting the earlier waits of the same limit (the ready wait and the
// report wait, the gate wait and the served wait can share one).
func (r *hRig) fireWait(w int) {
	mi, _ := JudgeManaged(r.m, r.raw, r.tup)
	limits := []time.Duration{starterLimit, readyLimit, gateLimit, time.Duration(mi.Inputs.TimeLimitSeconds) * time.Second, servedLimit, endLimit}
	n := 0
	for _, d := range limits[:w] {
		if d == limits[w] {
			n++
		}
	}
	r.clock.fireCall(limits[w], n)
}

// run runs the holder against the peer.
func (r *hRig) run() (HolderStarted, error) {
	return r.runContext(context.Background())
}

func (r *hRig) runContext(ctx context.Context) (HolderStarted, error) {
	r.peerDone, r.ended = make(chan struct{}), make(chan struct{})
	sc, hc := net.Pipe()
	r.starter, r.hStarter = sc, &recConn{Conn: hc}
	go r.peer(sc)
	st, err := RunHolder(ctx, r.hcfg)
	close(r.ended)
	if err != nil {
		sc.Close()
	}
	<-r.peerDone
	for _, c := range r.hh.canary {
		c.Close()
	}
	return st, err
}

// phases are the phases the holder set, and reason the reason of the last.
func (r *hRig) phases() []wire.StartPhase {
	r.status.mu.Lock()
	defer r.status.mu.Unlock()
	var out []wire.StartPhase
	for _, s := range r.status.set {
		out = append(out, s.Phase)
	}
	return out
}
