//go:build linux && !ataniq_canary && !ataniq_devlaunch

package sandboxstart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/mountpoints"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/profile"
)

// LocalConfig is one start in the single-machine mode: an agent of the user in
// an ordinary folder of the user, without a network device.
type LocalConfig struct {
	// Name is the agent's name. Its unit is ataniq-agent-NAME.service.
	Name string
	// Inputs are the inputs as read from their file, with the caller's statement
	// about an earlier instance (NoLeadHasRun or PreviousInstanceStopped).
	Inputs Inputs
	// Profile is the agent's profile. The kind of the workspace, the user's
	// folder, the git folder and the folder of the egress socket are taken from
	// it, because the inputs file cannot say them; all else must be what the
	// inputs give.
	Profile profile.Inputs
	// Argv is the client's program alone, and Env its extra environment.
	Argv []string
	Env  []profile.EnvVar
	// Continue is the client's own flag for going on with its last conversation, or
	// "" for a plain start. Nothing else can follow Argv on the command line.
	Continue string
	// Job are the arguments of a run without a screen, with the word for going on
	// among them, or none. The caller makes them: no word of the user is there, because
	// every user of the machine can read a command line. With Job there is no Continue.
	Job []string
	// ProfileDigest is the pinned digest of the profile, and ClientSHA256 that
	// of the client's file.
	ProfileDigest string
	ClientSHA256  string
	// Epoch, 1 or more, and Intent, 32 lower-case hex digits, name this start.
	// The release is bound to them.
	Epoch  uint64
	Intent string

	limits localLimits // zero but in tests
}

// continueFlag is the form of LocalConfig.Continue: one flag without a value.
var continueFlag = regexp.MustCompile(`^--[a-z]+(-[a-z]+)*$`)

// jobArgument is the form of one of LocalConfig.Job, and maxJobArguments bounds them.
var jobArgument = regexp.MustCompile(`^[ -~]{1,200}$`)

const maxJobArguments = 16

// localLimits bound the waits on the gate.
type localLimits struct{ admit, report, end time.Duration }

// LocalSystem is the System of a local start.
type LocalSystem interface {
	System
	// CheckLocalHost is CheckHost without pasta, which this mode does not run.
	// It also hashes the client's file against its pin.
	CheckLocalHost(in Inputs, client, clientSHA256 string) ([]ExeRecord, error)
	// FilterDigest hashes the file of the system call filter.
	FilterDigest(file string) (string, error)
	// BwrapVersion asks bubblewrap alone for its version.
	BwrapVersion(ctx context.Context, bwrap string) ToolVersions
	// CheckPlainFolder judges the user's folder and the agent's own folders.
	CheckPlainFolder(in profile.Inputs, uid uint32) (mountpoints.Report, error)
}

// LocalChild is a Child that says its process id. The first program of a local
// plan is the pass-through step, which connects to the gate, so the id is that
// of the one peer the gate admits.
type LocalChild interface {
	Child
	PID() int
}

// LocalLauncher is the Launcher of a local start.
type LocalLauncher interface {
	Launch(argv []string) (LocalChild, error)
}

// LocalStarted is a start that succeeded: the agent runs. Waiver says that the
// sandbox was not audited, and Results holds the true result of assertion 10.
type LocalStarted struct {
	Started
	// Checks says to the user what was checked.
	Checks string
}

type localSystem struct{ *realSystem }

// NewLocalSystem returns the real LocalSystem.
func NewLocalSystem(cfg SystemConfig) (LocalSystem, error) {
	s, err := NewSystem(cfg)
	if err != nil {
		return nil, err
	}
	return localSystem{s.(*realSystem)}, nil
}

func (localSystem) CheckLocalHost(in Inputs, client, clientSHA256 string) ([]ExeRecord, error) {
	exes, err := checkHost(in, hostTool{"bwrap", in.Executables.Bwrap}, hostTool{"probe", in.Executables.Probe})
	if err != nil {
		return nil, err
	}
	sum, size, err := digestFile("the client", client, maxAgentBytes, true)
	switch {
	case err != nil:
		return nil, err
	case sum != clientSHA256:
		return nil, fmt.Errorf("%w: the SHA-256 of %s is %s, not %s", ErrAgentDigest, client, sum, clientSHA256)
	}
	return append(exes, ExeRecord{Name: "agent", Path: client, SHA256: sum, Size: size}), nil
}

func (localSystem) FilterDigest(file string) (string, error) {
	sum, _, err := digestFile("sources.seccomp.file", file, maxSeccompBytes, true)
	return sum, err
}

func (s localSystem) BwrapVersion(ctx context.Context, bwrap string) (v ToolVersions) {
	run := s.cfg.RunVersion
	if run == nil {
		run = runVersion
	}
	out, err := run(ctx, bwrap)
	v.Bwrap = assert.EscapeDetail(out)
	if err != nil {
		v.Errors = []string{"bwrap --version: " + assert.EscapeDetail(err.Error())}
	}
	return v
}

func (localSystem) CheckPlainFolder(in profile.Inputs, uid uint32) (mountpoints.Report, error) {
	return mountpoints.CheckPlainFolder(in, uid)
}

// localStart is the state of one RunLocal. The steps it shares with a scratch
// start are attempt's.
type localStart struct {
	attempt
	cfg    LocalConfig
	host   LocalSystem
	start  LocalLauncher
	client string

	gate     *localGate
	conn     *os.File
	kid      LocalChild
	line     []byte
	filter   string
	passed   int
	released bool
}

// RunLocal starts an agent in the single-machine mode. The sandbox starts with
// Ataniq's probe alone. The probe reports what it finds inside, the holder adds
// what it finds outside, and only when judgeLocal allows the whole does the
// probe get the one frame that lets it run the agent.
//
// It has its own list of steps over those of a scratch start, and shares no
// judgement with one: there is no option here that excuses a check. After an
// error nothing of the start is left, as with Run.
func RunLocal(ctx context.Context, cfg LocalConfig, sys LocalSystem, launch LocalLauncher) (LocalStarted, error) {
	if sys == nil || launch == nil {
		return LocalStarted{}, errors.New("sandboxstart: no system or no launcher")
	}
	in := cfg.Inputs
	if in.Canary {
		return LocalStarted{}, errCanaryInputs
	}
	in.Network, in.EgressSocketDir = localPolicy, cfg.Profile.EgressSocketDir
	in.AgentArgv = append([]string(nil), cfg.Argv...)
	if cfg.Continue != "" {
		in.AgentArgv = append(in.AgentArgv, cfg.Continue)
	}
	in.AgentArgv = append(in.AgentArgv, cfg.Job...)
	in.AgentEnv = append([]profile.EnvVar(nil), cfg.Env...)
	in.ExpectedDigest = cfg.ProfileDigest
	in.HolderPaths = append(append([]string(nil), in.HolderPaths...), path.Join(RuntimeFolder(in.RuntimeRoot, in.LayoutRole), startSockName))
	if cfg.limits == (localLimits{}) {
		cfg.limits = localLimits{admit: gateLimit, report: durationSeconds(in.TimeLimitSeconds), end: endLimit}
	}
	l := &localStart{attempt: attempt{ctx: ctx, in: in, sys: sys}, cfg: cfg, host: sys, start: launch}
	return l.run()
}

func (l *localStart) run() (LocalStarted, error) {
	for _, s := range []stepDef{
		{StepValidate, nil, l.validateLocal},
		{StepVersions, nil, l.bwrapVersion},
		{StepOwnClone, nil, l.plainFolder},
		{StepPrepare, func() string {
			if !l.in.NoLeadHasRun {
				return "the agent has run before: the mount points are checked, not made"
			}
			return ""
		}, l.prepare},
		{StepCheck, nil, func() error { return l.checkMountPoints(StepCheck) }},
		{StepResolv, nil, l.policyResolv},
		{StepResolve, nil, l.resolveSources},
		{StepChannel, nil, l.openGate},
		{StepCanary, nil, l.makeCanary},
		{StepBuild, nil, l.buildLocalPlan},
		{StepVerify, nil, l.verifyLocalPlan},
		{StepSpec, nil, l.writeLocalSpec},
		{StepRecheck, nil, l.recheckLocal},
		{StepBindSources, nil, l.checkBindSources},
		{StepLaunch, nil, l.launchLocal},
		{StepReadReport, nil, l.readGate},
		{StepOutside, nil, l.judge},
		{StepTrailing, nil, l.stillQuiet},
		{StepCleanup, nil, l.cleanup},
		{StepRelease, nil, l.release},
	} {
		if s.skip != nil {
			if why := s.skip(); why != "" {
				l.rec.skip(s.name, why)
				continue
			}
		}
		err := l.ctx.Err()
		if err != nil {
			err = fmt.Errorf("interrupted: %w", err)
		} else {
			err = s.fn()
		}
		if err != nil {
			l.rec.add(s.name, StepFailed, err)
			// The gate goes first: without it the probe cannot be released.
			if cerr := l.closeGate(); cerr != nil {
				err = fmt.Errorf("%w; gate: %v", err, cerr)
			}
			_, err = l.abort(s.name, err)
			return LocalStarted{}, err
		}
		l.rec.add(s.name, StepOK, nil)
	}
	l.conn.Close()
	return LocalStarted{
		Started: Started{
			Child: l.child, ProfileVersion: profile.Version, ProfileDigest: l.pl.Digest,
			Waived: true, Waiver: localNotAudited, Results: l.results, Steps: l.rec.list(),
			Executables: l.exes, Versions: l.versions, Notes: l.notes, Plan: l.pl,
		},
		Checks: localPassed(l.passed),
	}, nil
}

func (l *localStart) closeGate() error {
	var errs []error
	if l.conn != nil {
		errs = append(errs, l.conn.Close())
	}
	if l.gate != nil {
		errs = append(errs, l.gate.close())
	}
	return errors.Join(errs...)
}

// validateLocal checks what the plan and the trial do not: that the inputs are
// this agent's and of this mode, and that the given profile is that of the
// inputs with the user's folder as the workspace.
func (l *localStart) validateLocal() error {
	in, given := l.in, l.cfg.Profile
	l.uid, l.gid = l.sys.IDs()
	l.runtimeDir = RuntimeFolder(in.RuntimeRoot, in.LayoutRole)
	l.boundDir = boundFolder(in.RuntimeRoot, in.LayoutRole)
	switch s := in.Sources.Seccomp; {
	case in.Project != l.cfg.Name || in.LayoutRole != l.cfg.Name+"-lead":
		return inputsErr("project", "the inputs are not those of the agent %q", clipText(l.cfg.Name))
	case in.Identity != string(profile.IdentityUser):
		return inputsErr("identity", "must be %q in this mode", profile.IdentityUser)
	case given.Network != localPolicy || l.cfg.Inputs.Network != "" && l.cfg.Inputs.Network != localPolicy:
		return inputsErr("network policy", "must be %s in this mode", localPolicy)
	case s == nil || s.SHA256 != plan.FilterSHA256:
		return inputsErr("sources.seccomp", "is not Ataniq's own filter")
	case in.Sources.RenderGateDir != "":
		return inputsErr("sources.render_gate_dir", "is given, and this mode has no render gate")
	case !given.PlainWorkspace():
		return inputsErr("profile", "the workspace is not a plain folder")
	case len(l.cfg.Argv) != 1:
		return inputsErr("agent command line", "is not the client's program alone")
	case l.cfg.Continue != "" && !continueFlag.MatchString(l.cfg.Continue):
		return inputsErr("agent command line", "what follows the client's program is not one flag without a value")
	case len(l.cfg.Job) > 0 && l.cfg.Continue != "":
		return inputsErr("agent command line", "has both a job and a flag")
	case len(l.cfg.Job) > maxJobArguments || slices.ContainsFunc(l.cfg.Job, func(a string) bool { return !jobArgument.MatchString(a) }):
		return inputsErr("agent command line", "the arguments of the job are not such as Ataniq makes")
	}
	if err := checkDigest("the pinned profile digest", l.cfg.ProfileDigest); err != nil {
		return err
	}
	if err := checkDigest("the pinned digest of the client", l.cfg.ClientSHA256); err != nil {
		return err
	}
	pin, err := in.trial(l.uid, l.gid)
	if err != nil {
		return err
	}
	pin.Workspace, pin.Folder, pin.GitMeta = given.Workspace, given.Folder, given.GitMeta
	if err := pin.Validate(); err != nil {
		return err
	}
	if err := sameProfile(pin, given, l.cfg.ProfileDigest); err != nil {
		return err
	}
	l.pin = pin
	program, ok := strings.CutPrefix(in.AgentArgv[0], profile.AgentInside+"/")
	if !ok || path.Clean(in.AgentArgv[0]) != in.AgentArgv[0] {
		return inputsErr("agent command line", "does not start a program of the client's folder")
	}
	l.client = path.Join(in.Sources.AgentInstall, program)
	if l.exes, err = l.host.CheckLocalHost(in, l.client, l.cfg.ClientSHA256); err != nil {
		return err
	}
	if err := l.checkFilter(); err != nil {
		return err
	}
	l.machineID, err = in.leadMachineID(pin.Folder.Dir, l.sys.Assert())
	return err
}

// sameProfile refuses a given profile that binds other sources than pin or has
// another digest than the pinned one.
func sameProfile(pin, given profile.Inputs, digest string) error {
	for _, p := range []profile.Inputs{pin, given} {
		switch got, err := p.Digest(); {
		case err != nil:
			return err
		case got != digest:
			return fmt.Errorf("the profile digest is %s, not the pinned %s", got, digest)
		}
	}
	a, err := pin.Binds()
	if err != nil {
		return err
	}
	b, err := given.Binds()
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(a, b) || !reflect.DeepEqual(pin.NeverMounted, given.NeverMounted) {
		return errors.New("the profile and the inputs name different sources")
	}
	return nil
}

// checkFilter hashes the filter's file. The pass-through step opens that file
// by its path and the plan knows only the digest it was given.
func (l *localStart) checkFilter() error {
	sum, err := l.host.FilterDigest(l.pin.SeccompFile)
	if err != nil {
		return err
	}
	if sum != plan.FilterSHA256 {
		return inputsErr("sources.seccomp.file", "the file's SHA-256 is %s, not that of Ataniq's own filter", sum)
	}
	l.filter = sum
	return nil
}

func (l *localStart) bwrapVersion() error {
	l.versions = l.host.BwrapVersion(l.ctx, l.in.Executables.Bwrap)
	if len(l.versions.Errors) > 0 {
		return errors.New("the version of bubblewrap could not be read: " + strings.Join(l.versions.Errors, "; "))
	}
	note, err := checkBwrapBindFD(l.versions.Bwrap)
	if note != "" {
		l.notes = append(l.notes, note)
	}
	return err
}

func (l *localStart) plainFolder() error {
	rep, err := l.host.CheckPlainFolder(l.pin, l.uid)
	if err != nil {
		return err
	}
	return rep.Err()
}

// policyResolv writes the policy's own resolv.conf: nothing of the host's names
// goes inside.
func (l *localStart) policyResolv() error {
	network, err := l.pin.NetworkPolicy()
	if err != nil {
		return err
	}
	content := network.ResolvConf()
	if content == "" {
		return errors.New("the network policy has no resolv.conf of its own")
	}
	b, err := l.sys.MakeBound(l.in.RuntimeRoot, l.in.LayoutRole)
	if err != nil {
		return err
	}
	l.bound = b
	if err := b.WriteResolv([]byte(content)); err != nil {
		return err
	}
	return writeIdentityFiles(b, l.pin, l.machineID)
}

func (l *localStart) openGate() (err error) {
	l.gate, err = listenLocalGate(l.runtimeDir)
	return err
}

func (l *localStart) buildLocalPlan() error {
	present, err := l.hostPresent()
	if err != nil {
		return err
	}
	walks, err := mountpoints.PlanWalks(l.pin)
	if err != nil {
		return err
	}
	l.planOpt = plan.Options{
		BwrapPath: l.in.Executables.Bwrap, AgentArgv: append([]string(nil), l.in.AgentArgv...),
		HostPresent: present, HostSources: l.res.HostSources(), SourceWalks: walks, SeccompFD: SeccompFD,
		Gate: &plan.Gate{
			Path: path.Join(l.runtimeDir, startSockName), Dev: l.gate.id.Device, Ino: l.gate.id.Inode,
			ReportFD: GateReportFD, ReleaseFD: GateReleaseFD, RoleEpoch: l.cfg.Epoch, Intent: l.cfg.Intent,
		},
	}
	l.pl, err = plan.Build(l.pin, l.planOpt)
	return err
}

func (l *localStart) verifyLocalPlan() error {
	if err := requireGate(l.pl, l.planOpt); err != nil {
		return err
	}
	if err := l.verifyPlan(); err != nil {
		return err
	}
	binds, err := l.pin.Binds()
	if err != nil {
		return err
	}
	return checkHolderPaths(binds, l.pl, l.holderPaths())
}

func (l *localStart) writeLocalSpec() error {
	// Ataniq's runtime folder and the one it lies in, the user's, which also
	// has the sockets of D-Bus and systemd. They are not in the profile's list
	// of paths that are never mounted, because the bound folder lies in them.
	own := l.pin.Folder.RuntimeDir
	data, err := specBytes(l.pin, l.pl, assert.HostFacts{
		HolderPaths: l.holderPaths(), OwnerPaths: []string{own, path.Dir(own)},
		LoopbackTCP: l.canary.TCP, LoopbackTCP2: l.canary.TCP2, AbstractSocket: l.canary.Abstract,
		ProviderHost: l.in.ProviderHost, ManagedMarker: l.in.Sources.ManagedMarker, MachineID: l.machineID,
		OpenDescriptors: []int{GateReportFD, GateReleaseFD},
	}, nil, l.sys.Assert())
	if err != nil {
		return err
	}
	if l.spec, err = assert.DecodeSpecBytes(data); err != nil {
		return err
	}
	return l.bound.WriteSpec(data)
}

func (l *localStart) recheckLocal() error {
	if err := l.plainFolder(); err != nil {
		return err
	}
	if err := l.recheck(); err != nil {
		return err
	}
	return l.checkFilter()
}

func (l *localStart) launchLocal() error {
	k, err := l.start.Launch(append([]string(nil), l.pl.Argv...))
	if err != nil {
		return err
	}
	if k == nil {
		return errors.New("the launcher returned no child and no error")
	}
	l.child, l.kid = k, k
	return nil
}

// readGate admits the sandbox and reads the probe's report.
func (l *localStart) readGate() (err error) {
	exited := l.child.Exited()
	if l.conn, err = l.gate.admit(l.ctx, l.cfg.limits.admit, exited, l.kid.PID(), l.uid); err != nil {
		return fmt.Errorf("the sandbox was not admitted: %w", err)
	}
	err = localWait(l.ctx, l.cfg.limits.report, exited, l.conn, func() (err error) {
		l.line, err = readLocalReport(l.conn)
		return err
	})
	if err != nil {
		return fmt.Errorf("no report came from the sandbox: %w", err)
	}
	rep, err := assert.ParseProbeLine(l.line)
	switch {
	case err != nil:
		return fmt.Errorf("the report is refused: %w", err)
	case rep.Digest != l.spec.Digest:
		return errors.New("the report is for another start")
	}
	l.report = rep
	// The sandbox has opened the filter's file by now.
	return l.checkFilter()
}

// judge makes the outside checks and judges the whole report.
func (l *localStart) judge() error {
	binds, err := l.pin.Binds()
	if err != nil {
		return err
	}
	user, _ := l.sys.Username()
	sys := l.sys.Assert()
	full := l.report.With(assert.RunOutside(assert.OutsideInput{
		Spec: l.spec, Role: l.in.LayoutRole, User: user, Version: l.in.RuntimeVersion, Now: l.sys.Now(),
		Binds: binds, HolderPaths: l.spec.HolderPaths, Canary: l.canary, Walk: l.walk,
		Sys: sys, Lock: l.sys.RoleLock(), Linger: l.sys.Lingering(),
		Agent: &assert.AgentUnit{OwnCgroup: ownCgroup(sys), Unit: "ataniq-agent-" + l.cfg.Name + ".service"},
	})...)
	l.results = full.Results
	passed, problems := judgeLocal(full, l.spec)
	if len(problems) > 0 {
		return errors.New("the agent was not started: " + strings.Join(problems, "; "))
	}
	l.passed = passed
	return nil
}

// ownCgroup is this process's control group path, "" when it cannot be read,
// which fails the check that asks for it.
func ownCgroup(sys assert.System) string {
	b, err := sys.ReadFile("/proc/self/cgroup", 4096)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		if p, ok := strings.CutPrefix(line, "0::"); ok {
			return p
		}
	}
	return ""
}

// stillQuiet looks once more at the canary, before cleanup closes it.
func (l *localStart) stillQuiet() error {
	if r := assert.CheckCanary(l.canary); r.Status != assert.StatusOK {
		return errors.New(localCheck(r.Number) + ": " + r.Detail)
	}
	return localQuiet(l.conn)
}

// release asks localRelease and writes the one release frame of the start. It
// is the only place that writes one, and the last step: nothing after it can
// refuse the start of an agent that already runs.
func (l *localStart) release() error {
	if l.released {
		return fmt.Errorf("%w: the start was released before", ErrNotReleased)
	}
	l.released = true
	sum := sha256.Sum256(l.line)
	ask := &releaseAsk{r: localRelease{spec: l.spec, filter: l.filter}}
	err := ask.ask(l.ctx, ReleaseRequest{
		ProfileDigest: l.pl.Digest, SpecDigest: l.spec.Digest, ReportSHA256: hex.EncodeToString(sum[:]),
		Waiver: localNotAudited, Results: l.results,
	})
	if err != nil {
		return err
	}
	frame, err := assert.BoundReleaseFrame(assert.ReleaseBinding{RoleEpoch: l.cfg.Epoch, Intent: l.cfg.Intent, Digest: l.pl.Digest}, l.line)
	if err != nil {
		return err
	}
	if err := localQuiet(l.conn); err != nil {
		return err
	}
	err = localWait(l.ctx, l.cfg.limits.end, l.child.Exited(), l.conn, func() error { return writeLocalRelease(l.conn, frame) })
	if err != nil {
		return fmt.Errorf("the release could not be sent: %w", err)
	}
	// An agent that ends at once is not a failure of the start: the child's end
	// is not watched here.
	if err := localWait(l.ctx, l.cfg.limits.end, nil, l.conn, func() error { return waitLocalEnd(l.conn) }); err != nil {
		return fmt.Errorf("the sandbox did not take the release: %w", err)
	}
	return nil
}
