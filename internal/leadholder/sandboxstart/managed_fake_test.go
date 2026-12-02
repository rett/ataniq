//go:build linux

package sandboxstart

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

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

// goldenManaged reads and decodes the golden managed inputs file.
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
	return m, raw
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
}

func (h *wHost) Assert() assert.System { return wAssert{h.fakeSystem.assertSys, &h.ptrace} }

type wAssert struct {
	*fakeAssertSystem
	ptrace *string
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
	res, err := mountpoints.ResolveSourcesWith(pin, func(p string) (string, error) { return p, nil }, func(string) (string, error) { return "", syscall.EINVAL })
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
