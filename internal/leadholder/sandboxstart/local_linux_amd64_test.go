//go:build linux && amd64 && !ataniq_canary && !ataniq_devlaunch

package sandboxstart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadsandbox/seccompfilter"
	"ataniq/internal/leadsandbox/startwire"
)

const (
	localUnit   = "ataniq-agent-" + sampleProject + ".service"
	localIntent = "0123456789abcdef0123456789abcdef"
	localClient = "a stand-in for the client\n"
)

// localWorld is a world with an agent of the single-machine mode: the user's
// folder, the agent's own folders and the files that a start hashes are real.
type localWorld struct {
	*world
	cfg    LocalConfig
	sys    *localFake
	probe  *localProbe
	folder string
	filter string
	client string
}

// localFake is the fake system with the real local checks.
type localFake struct {
	*fakeSystem
	localSystem
	bwrap  string
	cgroup string
}

func (s *localFake) Getenv(n string) string    { return s.fakeSystem.Getenv(n) }
func (s *localFake) Now() time.Time            { return s.fakeSystem.Now() }
func (s *localFake) IDs() (uint32, uint32)     { return s.fakeSystem.IDs() }
func (s *localFake) Username() (string, error) { return s.fakeSystem.Username() }
func (s *localFake) CheckHost(in Inputs) ([]ExeRecord, error) {
	return nil, errors.New("it wants pasta")
}
func (s *localFake) ToolVersions(context.Context, ToolPaths) ToolVersions {
	return ToolVersions{Errors: []string{"it wants pasta"}}
}
func (s *localFake) CheckOwnClone(profile.Inputs, uint32) (mountpoints.Report, error) {
	return mountpoints.Report{}, errors.New("it wants a clone")
}
func (s *localFake) PrepareMountPoints(in profile.Inputs) error {
	if err := s.hit("PrepareMountPoints"); err != nil {
		return err
	}
	return s.localSystem.PrepareMountPoints(in)
}
func (s *localFake) CheckMountPoints(in profile.Inputs) (mountpoints.Report, error) {
	if err := s.hit("CheckMountPoints"); err != nil {
		return mountpoints.Report{}, err
	}
	return s.localSystem.CheckMountPoints(in)
}
func (s *localFake) DeriveResolv() (sandboxnet.Result, error) {
	return sandboxnet.Result{}, errors.New("it reads the host's servers")
}
func (s *localFake) MakeBound(root, role string) (Bound, error) {
	return s.fakeSystem.MakeBound(root, role)
}
func (s *localFake) ResolveSources(in profile.Inputs) (mountpoints.Resolution, error) {
	return s.fakeSystem.ResolveSources(in)
}
func (s *localFake) HostHas(p string) bool { return s.fakeSystem.HostHas(p) }
func (s *localFake) OpenReport(string, string) (ReportChannel, error) {
	return nil, errors.New("it is the channel of another start")
}
func (s *localFake) NewCanary() (*assert.Canary, error) { return s.fakeSystem.NewCanary() }
func (s *localFake) CheckBindSources(rows []mountpoints.ResolvedSource) mountpoints.Report {
	return s.fakeSystem.CheckBindSources(rows)
}
func (s *localFake) Assert() assert.System       { return localAssert{s.fakeSystem.Assert(), s.cgroup} }
func (s *localFake) RoleLock() assert.RoleLock   { return s.fakeSystem.RoleLock() }
func (s *localFake) Lingering() assert.Lingering { return s.fakeSystem.Lingering() }
func (s *localFake) BwrapVersion(context.Context, string) ToolVersions {
	return ToolVersions{Bwrap: s.bwrap}
}
func (s *localFake) CheckPlainFolder(in profile.Inputs, uid uint32) (mountpoints.Report, error) {
	s.hit("CheckPlainFolder")
	return s.localSystem.CheckPlainFolder(in, uid)
}
func (s *localFake) CheckLocalHost(in Inputs, client, sum string) ([]ExeRecord, error) {
	s.hit("CheckLocalHost")
	return s.localSystem.CheckLocalHost(in, client, sum)
}

type localAssert struct {
	assert.System
	cgroup string
}

func (a localAssert) ReadFile(p string, limit int) ([]byte, error) {
	if p == "/proc/self/cgroup" {
		return []byte("0::" + a.cgroup + "\n"), nil
	}
	return a.System.ReadFile(p, limit)
}

// localProbe is a launcher whose child is a fake sandbox: it connects to the
// gate of the plan as the pass-through step does, and writes the probe's line.
type localProbe struct {
	w *localWorld
	// pid is the number the launcher gives for the child.
	pid int
	// connects is how many connections it makes before the launch returns.
	connects int
	// before runs in the launch, before the connections.
	before func()
	// line changes the report.
	line func(*assert.Report)
	// talk, when set, stands for all that follows the admission byte.
	talk func(net.Conn)

	launches int
	child    *localKid
	sent     []byte // the line
	admitted []byte
	got      []byte // all that came after the admission byte
	done     chan struct{}
}

type localKid struct {
	*fakeChild
	pid int
}

func (k *localKid) PID() int { return k.pid }

func (p *localProbe) Launch(argv []string) (LocalChild, error) {
	p.launches++
	p.child = &localKid{&fakeChild{exited: make(chan struct{}), gone: true}, p.pid}
	if p.before != nil {
		p.before()
	}
	i := slices.Index(argv, plan.PassFDsConnect)
	if i < 0 {
		return nil, errors.New("the plan has no gate")
	}
	sock := argv[i+3]
	var st unix.Stat_t
	if err := unix.Lstat(sock, &st); err != nil {
		return nil, err
	}
	if want := strconv.FormatUint(st.Dev, 10) + ":" + strconv.FormatUint(st.Ino, 10); argv[i+2] != want {
		return nil, errors.New("the plan pins another socket")
	}
	dir, err := os.Open(filepath.Dir(sock))
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var conns []net.Conn
	for range p.connects {
		// The path of the test's folder may be too long for a socket.
		c, err := net.Dial("unix", "/proc/self/fd/"+strconv.Itoa(int(dir.Fd()))+"/"+filepath.Base(sock))
		if err != nil {
			return nil, err
		}
		conns = append(conns, c)
	}
	p.w.sys.mu.Lock()
	rep := (&fakeChannel{s: p.w.sys.fakeSystem}).line(p.w.sys.digest)
	p.w.sys.mu.Unlock()
	if p.line != nil {
		p.line(&rep)
	}
	p.sent = assert.EncodeLine(rep)
	go p.play(conns)
	return p.child, nil
}

func (p *localProbe) play(conns []net.Conn) {
	defer close(p.done)
	if len(conns) == 0 {
		return
	}
	for _, c := range conns {
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
	}
	c := conns[0]
	var b [1]byte
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return
	}
	p.admitted = append(p.admitted, b[0])
	if p.talk != nil {
		p.talk(c)
		return
	}
	c.Write(p.sent)
	p.got, _ = io.ReadAll(c)
}

func newLocalWorld(t *testing.T) *localWorld {
	t.Helper()
	w := &localWorld{world: newWorld(t)}
	base := w.base
	w.folder, w.client = base+"/user/notes", base+"/owned/agent/bin/stand-in"
	w.filter = base + "/owned/filter.bpf"
	filter, err := seccompfilter.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	in := w.in
	in.AuthorityTag, in.AgentArgv = "", nil
	in.Identity = string(profile.IdentityUser)
	in.Executables.Pasta = "/nonexistent/pasta"
	in.Sources.Seccomp = &Seccomp{File: w.filter, SHA256: plan.FilterSHA256, ReviewedBPF: true}
	policy, err := sandboxnet.LookupPolicy(localPolicy)
	if err != nil {
		t.Fatal(err)
	}
	in.ProviderHost = policy.TunnelHosts()[0]
	l := in.layout()
	config, err := l.ConfigDir(profile.Runtime(in.Runtime))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{
		w.folder, base + "/run/ataniq", l.Home(), config, l.QargiRecords(), l.Requests(), l.Mail(), l.Mailbox(), l.Published(),
		in.Sources.LeadSkills, in.Sources.QargiInstall, in.Sources.AssignmentDir, in.Sources.ProjectionDir,
	} {
		mkdir(t, d, 0o700)
	}
	for p, data := range map[string]string{
		in.Executables.Bwrap: "bwrap", in.Executables.Probe: "probe", w.client: localClient, w.filter: string(filter),
		in.Sources.ManagedSettings: "{}", in.Sources.InstructionFile: "text", in.Sources.GitIdentityDir + "/" + profile.GitIdentityFileName: "",
	} {
		mkdir(t, filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	in.Sources.ManagedSettingsSHA256 = localSum("{}")

	w.cfg = LocalConfig{
		Name: sampleProject, Inputs: in, Argv: []string{profile.AgentInside + "/bin/stand-in"},
		Env:          []profile.EnvVar{{Name: "SAMPLE_SETTING", Value: "1"}},
		ClientSHA256: localSum(localClient), Epoch: 3, Intent: localIntent,
		limits: localLimits{admit: 10 * time.Second, report: 10 * time.Second, end: 10 * time.Second},
	}
	in.Network, in.EgressSocketDir = localPolicy, base+"/run/ataniq/egress"
	in.AgentArgv, in.AgentEnv = w.cfg.Argv, w.cfg.Env
	pin, err := in.checkedProfileInputs(uint32(os.Geteuid()), uint32(os.Getegid()))
	if err != nil {
		t.Fatal(err)
	}
	pin.Workspace, pin.GitMeta = profile.WorkspacePlain, ""
	pin.Folder = profile.PlainFolder{Dir: w.folder, Home: base + "/user", RuntimeDir: base + "/run/ataniq", SettingsDir: base + "/user/.config/ataniq"}
	w.cfg.Profile = pin
	if w.cfg.ProfileDigest, err = pin.Digest(); err != nil {
		t.Fatal(err)
	}

	real, err := NewLocalSystem(SystemConfig{RoleLock: &w.world.sys.lock})
	if err != nil {
		t.Fatal(err)
	}
	w.sys = &localFake{fakeSystem: w.world.sys, localSystem: real.(localSystem), bwrap: "bubblewrap " + MinBwrapBindFD, cgroup: "/user.slice/" + localUnit}
	// A user who does not linger: that is reported and not required.
	w.sys.linger.on = false
	w.sys.sysctl = "1\n"
	w.probe = &localProbe{w: w, pid: os.Getpid(), connects: 1, done: make(chan struct{})}
	return w
}

func localSum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (w *localWorld) start() (LocalStarted, error) {
	w.t.Helper()
	st, err := RunLocal(context.Background(), w.cfg, w.sys, w.probe)
	if w.probe.launches > 0 {
		<-w.probe.done
	}
	return st, err
}

// refused runs the start, which must be refused at step, and shows that no byte
// of a release went out and that nothing of the start is left.
func (w *localWorld) refused(step string) error {
	t := w.t
	t.Helper()
	st, err := w.start()
	var se *StepError
	if !errors.As(err, &se) || se.Step != step {
		t.Fatalf("error %v, want a refusal at %s", err, step)
	}
	if st.Child != nil || st.Checks != "" {
		t.Errorf("a refused start returned %+v", st)
	}
	if len(w.probe.got) != 0 {
		t.Errorf("the sandbox was sent %q", w.probe.got)
	}
	w.nothingLeft()
	return err
}

func (w *localWorld) nothingLeft() {
	t := w.t
	t.Helper()
	assertNothingOpen(t, w.world)
	if _, err := os.Lstat(RuntimeFolder(w.run, sampleRole) + "/" + startSockName); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the start socket is still there: %v", err)
	}
	if k := w.probe.child; k != nil && (len(k.stops) != 1 || k.closes != 1) {
		t.Errorf("the child was stopped %v times and closed %d times", k.stops, k.closes)
	}
}

func TestRunLocal(t *testing.T) {
	w := newLocalWorld(t)
	st, err := w.start()
	if err != nil {
		t.Fatal(err)
	}
	frame, err := assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: 3, Intent: localIntent, Digest: w.cfg.ProfileDigest}, w.probe.sent)
	if err != nil {
		t.Fatal(err)
	}
	if string(w.probe.admitted) != string([]byte{startwire.GateAdmit}) || string(w.probe.got) != string(frame) {
		t.Errorf("the sandbox was sent %q and %q, want one admission byte and %q", w.probe.admitted, w.probe.got, frame)
	}
	if want := "11 checks passed; 1 not made: nobody outside the project has audited this sandbox"; st.Checks != want {
		t.Errorf("the text is %q, want %q", st.Checks, want)
	}
	if ten := resultOf(t, st.Results, 10); ten.Status != assert.StatusNotChecked || !st.Waived || st.Waiver != localNotAudited {
		t.Errorf("assertion 10 is %+v, waived %v %q", ten, st.Waived, st.Waiver)
	}
	if st.ProfileDigest != w.cfg.ProfileDigest || st.Child != w.probe.child || len(w.probe.child.stops) != 0 {
		t.Errorf("the start returned %+v", st.Started)
	}
	steps := stepNames(st.Steps)
	want := []string{StepLaunch, StepReadReport, StepOutside, StepTrailing, StepCleanup, StepRelease}
	if n := len(steps); n < 6 || !slices.Equal(steps[n-6:], want) {
		t.Errorf("the steps end with %q, want %q", steps, want)
	}
	if slices.Contains(st.Plan.Argv, "/nonexistent/pasta") || st.Plan.Argv[0] != w.cfg.Inputs.Executables.Probe {
		t.Errorf("the plan starts %q", st.Plan.Argv[0])
	}
	policy, _ := sandboxnet.LookupPolicy(localPolicy)
	b := w.sys.bounds[0]
	if string(b.resolv) != policy.ResolvConf() {
		t.Errorf("resolv.conf is %q", b.resolv)
	}
	spec, err := assert.DecodeSpecBytes(b.spec)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(spec.OpenDescriptors, []int{GateReportFD, GateReleaseFD}) {
		t.Errorf("the open descriptors are %v", spec.OpenDescriptors)
	}
	for _, p := range []string{w.base + "/run", w.base + "/run/ataniq"} {
		if !slices.Contains(spec.OwnerPaths, p) {
			t.Errorf("the spec does not hide %s", p)
		}
	}
	if !slices.Contains(spec.HolderPaths, RuntimeFolder(w.run, sampleRole)+"/"+startSockName) {
		t.Errorf("the spec does not hide the start socket: %q", spec.HolderPaths)
	}
	assertNothingOpen(t, w.world)
}

// TestLocalCommandLines shows the two command lines that a start can have.
func TestLocalCommandLines(t *testing.T) {
	program := profile.AgentInside + "/bin/stand-in"
	for word, want := range map[string][]string{"": {"--", program}, "--continue": {"--", program, "--continue"}} {
		w := newLocalWorld(t)
		w.cfg.Continue = word
		st, err := w.start()
		if err != nil {
			t.Fatal(err)
		}
		if argv := st.Plan.Argv; !slices.Equal(argv[len(argv)-len(want):], want) {
			t.Errorf("%q: the plan is %q, want it to end with %q", word, argv, want)
		}
		if st.ProfileDigest != w.cfg.ProfileDigest {
			t.Errorf("%q: the profile digest is %s", word, st.ProfileDigest)
		}
	}
}

func TestLocalJobArguments(t *testing.T) {
	good := []string{"-p", "Read /a/b.", "--most", "1.50"}
	for name, c := range map[string]struct {
		job  []string
		goOn string
		ok   bool
	}{
		"a job":          {good, "", true},
		"and a flag":     {good, "--continue", false},
		"an empty word":  {[]string{"-p", ""}, "", false},
		"two lines":      {[]string{"-p", "a\nb"}, "", false},
		"a long word":    {[]string{strings.Repeat("x", 201)}, "", false},
		"too many words": {strings.Split(strings.Repeat("x ", 16)+"x", " "), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			w.cfg.Job, w.cfg.Continue = c.job, c.goOn
			_, err := w.start()
			if c.ok != (err == nil) || !c.ok && !strings.Contains(err.Error(), "agent command line") {
				t.Errorf("the start gives %v", err)
			}
		})
	}
}

// TestRunLocalAgain starts an agent that ran before: the folder is checked and
// the client is hashed again, and the mount points are not made again.
func TestRunLocalAgain(t *testing.T) {
	w := newLocalWorld(t)
	if _, err := w.start(); err != nil {
		t.Fatal(err)
	}
	w.sys.calls = nil
	w.cfg.Inputs.NoLeadHasRun, w.cfg.Inputs.PreviousInstanceStopped = false, true
	w.probe = &localProbe{w: w, pid: os.Getpid(), connects: 1, done: make(chan struct{})}
	if _, err := w.start(); err != nil {
		t.Fatal(err)
	}
	calls := w.sys.callList()
	if !slices.Contains(calls, "CheckPlainFolder") || !slices.Contains(calls, "CheckLocalHost") || slices.Contains(calls, "PrepareMountPoints") {
		t.Errorf("the second start made the calls %q", calls)
	}
}

// TestLocalChecksRefuse gives every number of the table a failed and a
// not-checked result, and shows that no release goes out. Assertion 10 has only
// one result in this mode, which TestRunLocal has.
func TestLocalChecksRefuse(t *testing.T) {
	for _, a := range assert.Assertions() {
		if a.Number == localAudit {
			continue
		}
		for _, status := range []assert.Status{assert.StatusFailed, assert.StatusNotChecked} {
			t.Run(strconv.Itoa(a.Number)+" "+string(status), func(t *testing.T) {
				w := newLocalWorld(t)
				words := "failed: "
				if status == assert.StatusNotChecked {
					words = "could not be made: "
				}
				switch {
				case a.Number == 9 && status == assert.StatusFailed:
					w.sys.lock.held = false
				case a.Number == 9:
					w.sys.lock.err = errors.New("no answer")
				default:
					w.sys.probeStatus[a.Number] = status
				}
				err := w.refused(StepOutside)
				if want := localCheck(a.Number) + " " + words; !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal %q does not say %q", err, want)
				}
			})
		}
	}
	for name, c := range map[string]struct {
		set   func(*localWorld)
		check int
	}{
		"something reached the host":  {func(w *localWorld) { w.sys.hitCanary = true }, 3},
		"no word on an earlier agent": {func(w *localWorld) { w.cfg.Inputs.NoLeadHasRun = false; w.prepared() }, 7},
		"another unit":                {func(w *localWorld) { w.sys.cgroup = "/user.slice/ataniq-agent-other.service" }, 9},
		"no control group":            {func(w *localWorld) { w.sys.cgroup = "" }, 9},
		"a terminal's own scope":      {func(w *localWorld) { w.sys.cgroup = "/user.slice/session-1.scope" }, 9},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			c.set(w)
			if err := w.refused(StepOutside); !strings.Contains(err.Error(), localCheck(c.check)) {
				t.Errorf("the refusal %q does not name check %d", err, c.check)
			}
		})
	}
}

// prepared makes the mount points as an earlier start did.
func (w *localWorld) prepared() {
	if err := w.sys.localSystem.PrepareMountPoints(w.cfg.Profile); err != nil {
		w.t.Fatal(err)
	}
}

// TestLocalReportRefused gives the gate lines that are no report of this start.
func TestLocalReportRefused(t *testing.T) {
	for name, line := range map[string]func(*assert.Report){
		"a missing result":  func(r *assert.Report) { r.Results = r.Results[1:] },
		"a doubled result":  func(r *assert.Report) { r.Results = append(r.Results, r.Results[0]) },
		"another start":     func(r *assert.Report) { r.Digest = strings.Repeat("0", 64) },
		"another version":   func(r *assert.Report) { r.Version-- },
		"the holder's own":  func(r *assert.Report) { r.Results = append(r.Results, localUnaudited(assert.Spec{Digest: r.Digest})) },
		"an unknown number": func(r *assert.Report) { r.Results[0].Number = 13 },
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			w.probe.line = line
			w.refused(StepReadReport)
		})
	}
}

// TestLocalReleaseDecides asks localRelease itself, with every result of a whole
// report changed in every way.
func TestLocalReleaseDecides(t *testing.T) {
	w := newLocalWorld(t)
	st, err := w.start()
	if err != nil {
		t.Fatal(err)
	}
	spec, err := assert.DecodeSpecBytes(w.sys.bounds[0].spec)
	if err != nil {
		t.Fatal(err)
	}
	good := localRelease{spec: spec, filter: plan.FilterSHA256}
	ask := func(r localRelease, change func(*ReleaseRequest)) error {
		req := ReleaseRequest{
			ProfileDigest: spec.Digest, SpecDigest: spec.Digest, ReportSHA256: localSum(""),
			Waiver: localNotAudited, Results: slices.Clone(st.Results),
		}
		if change != nil {
			change(&req)
		}
		return (&releaseAsk{r: r}).ask(context.Background(), req)
	}
	if err := ask(good, nil); err != nil {
		t.Fatalf("the report of a good start is refused: %v", err)
	}
	if len(st.Results) != 16 {
		t.Fatalf("%d results, want 16", len(st.Results))
	}
	for i, r := range st.Results {
		for _, s := range []assert.Status{assert.StatusOK, assert.StatusFailed, assert.StatusNotChecked, "other", ""} {
			if s == r.Status {
				continue
			}
			if ask(good, func(q *ReleaseRequest) { q.Results[i].Status = s }) == nil {
				t.Errorf("released with %s %q", r.ID, s)
			}
		}
		for name, change := range map[string]func(*ReleaseRequest){
			"missing":              func(q *ReleaseRequest) { q.Results = slices.Delete(q.Results, i, i+1) },
			"doubled":              func(q *ReleaseRequest) { q.Results = append(q.Results, r) },
			"under another number": func(q *ReleaseRequest) { q.Results[i].Number++ },
			"under another name":   func(q *ReleaseRequest) { q.Results[i].ID += "x" },
		} {
			if ask(good, change) == nil {
				t.Errorf("released with %s %s", r.ID, name)
			}
		}
	}
	// The other reason why assertion 10 is not checked: a store that fails.
	if ask(good, func(q *ReleaseRequest) {
		for i := range q.Results {
			if q.Results[i].Number == 10 {
				q.Results[i].Detail = "the record lookup failed: no answer"
			}
		}
	}) == nil {
		t.Error("released with a store that did not answer")
	}
	for name, change := range map[string]func(*ReleaseRequest){
		"another profile": func(q *ReleaseRequest) { q.ProfileDigest = strings.Repeat("0", 64) },
		"another spec":    func(q *ReleaseRequest) { q.SpecDigest = strings.Repeat("0", 64) },
		"no waiver":       func(q *ReleaseRequest) { q.Waiver = "" },
		"another waiver":  func(q *ReleaseRequest) { q.Waiver = "assertion 10 waived" },
	} {
		if ask(good, change) == nil {
			t.Errorf("released with %s", name)
		}
	}
	for name, change := range map[string]func(*localRelease){
		"another policy":     func(r *localRelease) { r.spec.NetworkPolicy = sandboxnet.PolicyOpen },
		"another filter":     func(r *localRelease) { r.filter = strings.Repeat("0", 64) },
		"no filter":          func(r *localRelease) { r.filter = "" },
		"no filter expected": func(r *localRelease) { r.spec.SeccompExpected = false },
		"an optional check":  func(r *localRelease) { r.spec.Optional = []int{4} },
	} {
		bad := good
		change(&bad)
		if ask(bad, nil) == nil {
			t.Errorf("released with %s", name)
		}
	}
}

func TestLocalPeer(t *testing.T) {
	t.Run("another process", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.pid++
		if err := w.refused(StepReadReport); !errors.Is(err, errLocalPeer) {
			t.Errorf("error %v", err)
		}
		if len(w.probe.admitted) != 0 {
			t.Errorf("the stranger was sent %q", w.probe.admitted)
		}
	})
	t.Run("no process id", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.pid = 0
		if err := w.refused(StepReadReport); !errors.Is(err, errLocalPeer) {
			t.Errorf("error %v", err)
		}
	})
	t.Run("a second connection", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.connects = 2
		if err := w.refused(StepReadReport); !errors.Is(err, errLocalPeer) {
			t.Errorf("error %v", err)
		}
		if len(w.probe.admitted) != 0 {
			t.Errorf("the first peer was sent %q", w.probe.admitted)
		}
	})
	t.Run("another user", func(t *testing.T) {
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer unix.Close(fds[0])
		defer unix.Close(fds[1])
		uid := uint32(os.Geteuid())
		if err := checkLocalPeer(fds[0], os.Getpid(), uid); err != nil {
			t.Errorf("this process is refused: %v", err)
		}
		if err := checkLocalPeer(fds[0], os.Getpid(), uid+1); !errors.Is(err, errLocalPeer) {
			t.Errorf("another user: %v", err)
		}
	})
}

func TestLocalTimeLimits(t *testing.T) {
	const short = 50 * time.Millisecond
	for name, c := range map[string]struct {
		set  func(*localWorld)
		step string
	}{
		"nobody connects": {func(w *localWorld) { w.cfg.limits.admit, w.probe.connects = short, 0 }, StepReadReport},
		"no report": {func(w *localWorld) {
			w.cfg.limits.report = short
			w.probe.talk = func(c net.Conn) { w.probe.got, _ = io.ReadAll(c) }
		}, StepReadReport},
		"half a report": {func(w *localWorld) {
			w.cfg.limits.report = short
			w.probe.talk = func(c net.Conn) {
				c.Write(w.probe.sent[:len(w.probe.sent)-1])
				w.probe.got, _ = io.ReadAll(c)
			}
		}, StepReadReport},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			c.set(w)
			if err := w.refused(c.step); !errors.Is(err, errLocalTimeout) {
				t.Errorf("error %v", err)
			}
		})
	}
	t.Run("the gate stays open after the release", func(t *testing.T) {
		w := newLocalWorld(t)
		w.cfg.limits.end = short
		stopped := make(chan struct{})
		w.probe.talk = func(c net.Conn) {
			c.Write(w.probe.sent)
			<-stopped
		}
		_, err := RunLocal(context.Background(), w.cfg, w.sys, w.probe)
		close(stopped)
		<-w.probe.done
		var se *StepError
		if !errors.As(err, &se) || se.Step != StepRelease || !errors.Is(err, errLocalTimeout) {
			t.Errorf("error %v", err)
		}
		w.nothingLeft()
	})
}

// TestLocalSandboxEnds ends the child, or the start, in the middle of a wait
// whose limit is far away.
func TestLocalSandboxEnds(t *testing.T) {
	t.Run("before it connects", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.connects = 0
		w.probe.before = func() { close(w.probe.child.exited) }
		if err := w.refused(StepReadReport); !errors.Is(err, errLocalExited) {
			t.Errorf("error %v", err)
		}
	})
	t.Run("before its report", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.talk = func(c net.Conn) {
			close(w.probe.child.exited)
			w.probe.got, _ = io.ReadAll(c)
		}
		if err := w.refused(StepReadReport); !errors.Is(err, errLocalExited) {
			t.Errorf("error %v", err)
		}
	})
	t.Run("the start is cancelled", func(t *testing.T) {
		w := newLocalWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		w.probe.talk = func(c net.Conn) {
			cancel()
			w.probe.got, _ = io.ReadAll(c)
		}
		_, err := RunLocal(ctx, w.cfg, w.sys, w.probe)
		<-w.probe.done
		if !errors.Is(err, context.Canceled) || len(w.probe.got) != 0 {
			t.Errorf("error %v, sent %q", err, w.probe.got)
		}
		w.nothingLeft()
	})
}

// TestLocalNoise is a sandbox that does not wait for its release.
func TestLocalNoise(t *testing.T) {
	for name, more := range map[string]func(net.Conn){
		"a byte after the report": func(c net.Conn) { c.Write([]byte("x")) },
		"the end of the gate":     func(c net.Conn) { c.(*net.UnixConn).CloseWrite() },
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			sent := make(chan struct{})
			w.probe.talk = func(c net.Conn) {
				c.Write(w.probe.sent)
				more(c)
				close(sent)
				w.probe.got, _ = io.ReadAll(c)
			}
			// The holder asks for the user after the report and before it looks at
			// the gate again.
			wait := waitingSystem{w.sys, sent}
			_, err := RunLocal(context.Background(), w.cfg, wait, w.probe)
			<-w.probe.done
			var se *StepError
			if !errors.As(err, &se) || se.Step != StepTrailing || !errors.Is(err, errLocalNoise) || len(w.probe.got) != 0 {
				t.Errorf("error %v, sent %q", err, w.probe.got)
			}
			w.nothingLeft()
		})
	}
}

type waitingSystem struct {
	*localFake
	sent <-chan struct{}
}

func (s waitingSystem) Username() (string, error) {
	<-s.sent
	return s.localFake.Username()
}

func flipByte(t *testing.T, file string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	b[len(b)/2] ^= 1
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLocalFilterChanged(t *testing.T) {
	t.Run("before the start", func(t *testing.T) {
		w := newLocalWorld(t)
		flipByte(t, w.filter)
		w.refused(StepValidate)
		if w.probe.launches != 0 {
			t.Error("the sandbox was started")
		}
	})
	t.Run("right before the launch", func(t *testing.T) {
		w := newLocalWorld(t)
		_, err := RunLocal(context.Background(), w.cfg, changingSystem{w.sys, w}, w.probe)
		var se *StepError
		if !errors.As(err, &se) || se.Step != StepRecheck || w.probe.launches != 0 {
			t.Errorf("error %v, %d launches", err, w.probe.launches)
		}
	})
	t.Run("as the sandbox starts", func(t *testing.T) {
		w := newLocalWorld(t)
		w.probe.before = func() { flipByte(t, w.filter) }
		w.refused(StepReadReport)
	})
	t.Run("the inputs name another filter", func(t *testing.T) {
		w := newLocalWorld(t)
		s := *w.cfg.Inputs.Sources.Seccomp
		s.SHA256 = localSum("another")
		w.cfg.Inputs.Sources.Seccomp = &s
		w.refused(StepValidate)
	})
}

// changingSystem changes the filter once the start has looked at it.
type changingSystem struct {
	*localFake
	w *localWorld
}

func (s changingSystem) NewCanary() (*assert.Canary, error) {
	flipByte(s.w.t, s.w.filter)
	return s.localFake.NewCanary()
}

func TestLocalClientChanged(t *testing.T) {
	w := newLocalWorld(t)
	flipByte(t, w.client)
	if err := w.refused(StepValidate); !errors.Is(err, ErrAgentDigest) {
		t.Errorf("error %v", err)
	}
}

func TestLocalFolderRefused(t *testing.T) {
	w := newLocalWorld(t)
	w.prepared()
	w.cfg.Inputs.NoLeadHasRun, w.cfg.Inputs.PreviousInstanceStopped = false, true
	mkdir(t, w.folder+"/.git", 0o700)
	if err := w.refused(StepOwnClone); !errors.Is(err, mountpoints.ErrPlainFolder) {
		t.Errorf("error %v", err)
	}
	if w.probe.launches != 0 {
		t.Error("the sandbox was started")
	}
}

// TestLocalConfigRefused gives RunLocal starts that are not of this mode.
func TestLocalConfigRefused(t *testing.T) {
	for name, set := range map[string]func(*LocalConfig){
		"another agent":         func(c *LocalConfig) { c.Name = "other" },
		"the root identity":     func(c *LocalConfig) { c.Inputs.Identity = "" },
		"the owner identity":    func(c *LocalConfig) { c.Inputs.Identity = string(profile.IdentityOwner) },
		"an open profile":       func(c *LocalConfig) { c.Profile.Network = sandboxnet.PolicyOpen },
		"open inputs":           func(c *LocalConfig) { c.Inputs.Network = sandboxnet.PolicyOpen },
		"no filter":             func(c *LocalConfig) { c.Inputs.Sources.Seccomp = nil },
		"a clone":               func(c *LocalConfig) { c.Profile.Workspace = profile.WorkspaceClone },
		"no egress folder":      func(c *LocalConfig) { c.Profile.EgressSocketDir = "" },
		"no digest":             func(c *LocalConfig) { c.ProfileDigest = "" },
		"another digest":        func(c *LocalConfig) { c.ProfileDigest = strings.Repeat("0", 64) },
		"no client pin":         func(c *LocalConfig) { c.ClientSHA256 = "" },
		"another source":        func(c *LocalConfig) { c.Profile.LeadSkills += "-other" },
		"another hidden folder": func(c *LocalConfig) { c.Profile.NeverMounted = c.Profile.NeverMounted[1:] },
		"another setting":       func(c *LocalConfig) { c.Env = nil },
		"no program":            func(c *LocalConfig) { c.Argv = nil },
		"a word of its own":     func(c *LocalConfig) { c.Argv = append(c.Argv, "--continue") },
		"another flag as well": func(c *LocalConfig) {
			c.Argv, c.Continue = append(c.Argv, "--other"), "--continue"
		},
		"a word that is no flag": func(c *LocalConfig) { c.Continue = "continue" },
		"a flag with a value":    func(c *LocalConfig) { c.Continue = "--continue=x" },
		"two words in one":       func(c *LocalConfig) { c.Continue = "--continue --other" },
		"a second line":          func(c *LocalConfig) { c.Continue = "--continue\n" },
		"the end of the flags":   func(c *LocalConfig) { c.Continue = "--" },
		"a short flag":           func(c *LocalConfig) { c.Continue = "-c" },
		"a program elsewhere":    func(c *LocalConfig) { c.Argv = []string{"/usr/bin/sh"} },
		"a render gate":          func(c *LocalConfig) { c.Inputs.Sources.RenderGateDir = c.Inputs.StateRoot + "/gate" },
		"a way out of the client": func(c *LocalConfig) {
			c.Argv = []string{profile.AgentInside + "/../../usr/bin/sh"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			set(&w.cfg)
			w.refused(StepValidate)
			if w.probe.launches != 0 {
				t.Error("the sandbox was started")
			}
		})
	}
	for name, set := range map[string]func(*LocalConfig){
		"no epoch":  func(c *LocalConfig) { c.Epoch = 0 },
		"no intent": func(c *LocalConfig) { c.Intent = "" },
	} {
		t.Run(name, func(t *testing.T) {
			w := newLocalWorld(t)
			set(&w.cfg)
			w.refused(StepBuild)
		})
	}
	t.Run("canary inputs", func(t *testing.T) {
		w := newLocalWorld(t)
		w.cfg.Inputs.Canary = true
		if _, err := w.start(); !errors.Is(err, errCanaryInputs) || len(w.sys.callList()) != 0 {
			t.Errorf("error %v, calls %q", err, w.sys.callList())
		}
	})
}

// TestLocalStepsFail makes each effect of the start fail: no agent runs.
func TestLocalStepsFail(t *testing.T) {
	for call, step := range map[string]string{
		"PrepareMountPoints": StepPrepare, "CheckMountPoints": StepCheck, "MakeBound": StepResolv, "WriteResolv": StepResolv,
		"ResolveSources": StepResolve, "NewCanary": StepCanary, "WriteSpec": StepSpec, "Bound.Close": StepCleanup,
	} {
		t.Run(call, func(t *testing.T) {
			w := newLocalWorld(t)
			w.sys.fail[call] = errors.New("told to fail")
			w.refused(step)
		})
	}
	t.Run("an old bubblewrap", func(t *testing.T) {
		w := newLocalWorld(t)
		w.sys.bwrap = "bubblewrap 0.9.0"
		w.refused(StepVersions)
	})
}

func TestLocalGateEntry(t *testing.T) {
	sock := func(w *localWorld) string { return RuntimeFolder(w.run, sampleRole) + "/" + startSockName }
	t.Run("a leftover socket", func(t *testing.T) {
		w := newLocalWorld(t)
		if err := unix.Mknod(sock(w), unix.S_IFSOCK|0o600, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := w.start(); err != nil {
			t.Fatal(err)
		}
		w.probe.child = nil
		w.nothingLeft()
	})
	t.Run("a file in its place", func(t *testing.T) {
		w := newLocalWorld(t)
		if err := os.WriteFile(sock(w), []byte("kept"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := w.start()
		var se *StepError
		if !errors.As(err, &se) || se.Step != StepChannel {
			t.Errorf("error %v", err)
		}
		if b, err := os.ReadFile(sock(w)); err != nil || string(b) != "kept" {
			t.Errorf("the file holds %q, error %v", b, err)
		}
	})
}

// TestBwrapVersionAlone shows that the real system asks bubblewrap and nothing
// else.
func TestBwrapVersionAlone(t *testing.T) {
	var asked []string
	s, err := NewLocalSystem(SystemConfig{RoleLock: &fakeLock{}, RunVersion: func(_ context.Context, p string) (string, error) {
		asked = append(asked, p)
		return "bubblewrap 0.11.0", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if v := s.BwrapVersion(context.Background(), "/x/bwrap"); v.Bwrap != "bubblewrap 0.11.0" || len(v.Errors) != 0 || !slices.Equal(asked, []string{"/x/bwrap"}) {
		t.Errorf("version %+v, asked %q", v, asked)
	}
}
