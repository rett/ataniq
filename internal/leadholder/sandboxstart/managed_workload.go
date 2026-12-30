//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"io"
	"path"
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

// WorkloadHost is the methods of System the starter's steps need, with the
// same signatures: none prepares, opens a report channel, makes a canary or
// asks a role lock or lingering, and none reads the host's resolv.conf. The
// starter has no way to the host's servers: it writes the policy's own line.
type WorkloadHost interface {
	IDs() (uid, gid uint32)
	CheckHost(in Inputs) ([]ExeRecord, error)
	ToolVersions(ctx context.Context, tools ToolPaths) ToolVersions
	CheckOwnClone(in profile.Inputs, uid uint32) (mountpoints.Report, error)
	CheckMountPoints(in profile.Inputs) (mountpoints.Report, error)
	MakeBound(runtimeRoot, layoutRole string) (Bound, error)
	ResolveSources(in profile.Inputs) (mountpoints.Resolution, error)
	HostHas(path string) bool
	CheckBindSources(rows []mountpoints.ResolvedSource) mountpoints.Report
	Assert() assert.System
}

// NewWorkloadHost is the real WorkloadHost: the real system with the default
// lingering folder and no role lock, which no method of the interface asks.
func NewWorkloadHost() WorkloadHost {
	return &realSystem{cfg: SystemConfig{LingerDir: DefaultLingerDir}}
}

// WorkloadLauncher starts the starter's own vector: the probe's launcher
// (probe-managed-start). This package starts nothing itself.
type WorkloadLauncher interface {
	Launch(argv []string) (WorkloadChild, error)
}

// WorkloadChild is the started vector's first process; Stop ends its group
// (SIGTERM, grace, SIGKILL), Status is how it ended once Exited is closed.
type WorkloadChild interface {
	Exited() <-chan struct{}
	Stop(grace time.Duration)
	Status() startwire.Exit
	Close() error
}

// WorkloadConfig is what the probe gives RunWorkload: HookDir, InputsPath and
// RecordingsDir from its command line (nothing comes from the holder), the dialed start.sock
// and the identity it pinned, the identities of the working folder and of its
// own executable, its group (the lock's), the read rule (RootRule in
// production), the host, the launcher and the clock (nil is time.After).
type WorkloadConfig struct {
	HookDir, InputsPath string
	Conn                LinkConn
	Pinned              startwire.FileID
	WorkDir, Self       assert.FileIdentity
	GID                 uint32
	Rule                managedprovision.Rule
	Host                WorkloadHost
	Launcher            WorkloadLauncher
	After               func(time.Duration) <-chan time.Time
	// RecordingsDir is the host layout's folder of the leads' recordings
	// (hostlayout RecordingsDir), the root above every project's folder, which
	// the probe's command line gives: this package cannot import the layout,
	// because the probe imports it, and the probe is the one build every
	// layout shares. Set, it must be an absolute, clean path other than "/",
	// or the start is refused before the first frame, and it is a holder path
	// of the spec and of the starter's own outside check. The holder compares
	// the spec's holder paths with its own (HolderConfig.RecordingsDir), so
	// the two halves must name the same folder or both none. Empty, the holder
	// paths are the ones without it. The path is compared as written, never
	// resolved: the caller must give a folder whose real path is itself. The
	// managed holder refuses the start before the workload runs when the
	// folder, or the deepest of its ancestors that exists, is a symbolic link
	// or is not its own real path, or cannot be looked up for any reason but
	// its absence; a missing folder below plain folders is not refused.
	RecordingsDir string

	build managedPlanFunc // nil is buildManagedPlan
}

// WorkloadResult is how RunWorkload ended: a code of startwire.Codes(), the
// step it ended at (empty for exited) and the child's exit when one ran.
type WorkloadResult struct {
	Code string
	Step string
	Exit *startwire.Exit
}

// frameLimit is the wait for the rest of a frame (N7 2.8); ptraceScopeFile
// the kernel's ptrace floor; refusedDetail the detail of every end of a
// refusal, fixed words that hold no value or path. The step names are the
// starter's own, beside the sequence's.
const (
	frameLimit      = 5 * time.Second
	ptraceScopeFile = "/proc/sys/kernel/yama/ptrace_scope"
	refusedDetail   = "the starter refused the start at this step"

	stepHello, stepStart, stepLock, stepReady, stepWait = "hello", "start", "workspace-lock", "ready", "wait"
)

type workload struct {
	ctx       context.Context
	cfg       WorkloadConfig
	host      WorkloadHost
	conn      LinkConn
	rd        *startwire.Reader
	rec       recorder
	gone      bool
	frameDone chan struct{}

	launchDir string
	tup       unitid.Tuple
	start     startwire.Start
	mi        ManagedInputs
	pin       profile.Inputs
	versions  ToolVersions
	notes     []string
	machineID string
	lock      *managedprovision.Lock
	bound     Bound
	walk      assert.StartWalk
	res       mountpoints.Resolution
	pl        *plan.Plan
	opt       plan.Options
	spec      []byte
}

type coded struct {
	code string
	err  error
}

func (c *coded) Error() string { return c.code }
func (c *coded) Unwrap() error { return c.err }

// RunWorkload is the starter's half of a managed start (N7 2.4, steps 5 to 11
// and 14). It reads the holder's start, opens root's file itself, checks its
// tools, takes the workspace lock (held until it returns), runs the workspace
// steps as the workload user, rebuilds the plan with the gate, refuses on its
// own outside facts, writes the spec and sends ready; on the holder's launch it
// starts its own vector and waits for it and for the holder's connection. Each
// refusal writes one end with its code and step, unless the connection is
// gone. The starter never makes a folder or a mount point but its bound folder
// and runs no program a frame names.
func RunWorkload(ctx context.Context, cfg WorkloadConfig) WorkloadResult {
	w := &workload{ctx: ctx, cfg: cfg, host: cfg.Host, conn: cfg.Conn}
	if w.cfg.After == nil {
		w.cfg.After = time.After
	}
	if w.cfg.build == nil {
		w.cfg.build = buildManagedPlan
	}
	defer w.closeAll()
	if w.conn == nil || w.host == nil || w.cfg.Launcher == nil || checkRecordingsDir(w.cfg.RecordingsDir) != nil {
		return WorkloadResult{Code: startwire.CodeCheckFailed, Step: stepHello}
	}
	w.rd = startwire.NewStarterReader(w.conn)
	w.rd.OnFirstByte(w.armFrame)
	const (
		launch, inputs, tool = startwire.CodeStartLaunch, startwire.CodeInputsRefused, startwire.CodeToolRefused
		ws, mismatch, check  = startwire.CodeWorkspaceRefused, startwire.CodePlanMismatch, startwire.CodeCheckFailed
	)
	for _, s := range []struct {
		name, code string
		fn         func() error
	}{
		{stepHello, launch, w.hello}, {stepStart, launch, w.readStart}, {StepValidate, inputs, w.inputs},
		{StepVersions, tool, w.tools}, {stepLock, inputs, w.takeLock},
		{StepValidate, ws, w.validate}, {StepOwnClone, ws, w.ownClone}, {StepCheck, ws, w.checkWalk},
		{StepResolv, ws, w.resolv}, {StepResolve, ws, w.resolve},
		{StepBuild, mismatch, w.plan}, {StepVerify, mismatch, w.verify}, {StepOutside, check, w.facts},
		{StepSpec, startwire.CodeSpecRefused, w.writeSpec}, {StepRecheck, check, w.recheck},
		{StepBindSources, check, w.bindSources}, {stepReady, launch, w.ready},
	} {
		err := s.fn()
		if err == nil {
			w.rec.add(s.name, StepOK, nil)
			continue
		}
		w.rec.add(s.name, StepFailed, err)
		code := s.code
		if c := (*coded)(nil); errors.As(err, &c) {
			code = c.code
		}
		if code != startwire.CodeHolderGone && !w.gone {
			w.gone = startwire.Write(w.conn, startwire.End{V: startwire.Version, Code: code, Step: s.name, Detail: refusedDetail}) != nil
		}
		return WorkloadResult{Code: code, Step: s.name}
	}
	return w.runChild()
}

func (w *workload) closeAll() {
	w.lock.Close()
	if w.bound != nil {
		w.bound.Close()
	}
	if w.conn != nil {
		w.conn.Close()
	}
}

func (w *workload) armFrame() {
	done := make(chan struct{})
	w.frameDone = done
	timer, conn := w.cfg.After(frameLimit), w.conn
	go func() {
		select {
		case <-timer:
			conn.Close()
		case <-done:
		}
	}()
}

func (w *workload) next() (startwire.Body, error) {
	b, err := w.rd.Next()
	if w.frameDone != nil {
		close(w.frameDone)
		w.frameDone = nil
	}
	if we := (*startwire.Error)(nil); errors.As(err, &we) {
		return nil, &coded{we.Code, err}
	} else if err != nil {
		w.gone = true
		return nil, &coded{startwire.CodeHolderGone, err}
	}
	return b, nil
}

func (w *workload) hello() (err error) {
	if w.launchDir, err = LaunchFolderOf(w.cfg.HookDir); err != nil {
		return err
	}
	if err := startwire.Write(w.conn, startwire.Hello{V: startwire.Version, Stem: path.Base(w.cfg.HookDir)}); err != nil {
		w.gone = true
		return &coded{startwire.CodeHolderGone, err}
	}
	return nil
}

func (w *workload) readStart() error {
	b, err := w.next()
	if err != nil {
		return err
	}
	w.start = b.(startwire.Start)
	w.tup, err = TupleOf(w.start.Launch)
	var stem string
	if err == nil {
		stem, err = StemOf(w.tup)
	}
	_, project, perr := managedprovision.ParsePath(w.cfg.InputsPath)
	switch {
	case err != nil || perr != nil || stem != path.Base(w.cfg.HookDir) || w.tup.Role != project+"/"+managedprovision.LayoutRoleLead:
		return errors.New("the launch is not this unit's, or its role not the inputs path's")
	case w.start.Gate != w.cfg.Pinned:
		return &coded{startwire.CodeStartPeer, errors.New("the gate is not the pinned socket")}
	}
	return nil
}

// inputs opens root's file by the read rule, from the command line's path only,
// and makes the lead's machine id.
func (w *workload) inputs() error {
	m, raw, err := managedprovision.Read(w.cfg.Rule, w.cfg.InputsPath)
	if err != nil {
		return err
	}
	var st unix.Stat_t
	switch {
	case managedprovision.Digest(raw) != w.start.InputsSHA256:
		return errors.New("the file is not the one the holder read")
	case m.Project+"/"+m.LayoutRole != w.tup.Role:
		return errors.New("the file's key is not the launch's")
	case unix.Lstat(m.Workspace, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR ||
		(assert.FileIdentity{Device: st.Dev, Inode: st.Ino}) != w.cfg.WorkDir:
		return errors.New("the workspace is not the working folder")
	}
	stamp, err := managedprovision.StampPath(w.cfg.InputsPath)
	if err != nil {
		return err
	}
	if ok, err := managedprovision.CheckStamp(w.cfg.Rule, stamp); err != nil || !ok {
		return errors.Join(err, errors.New("the workspace is not stamped as provisioned"))
	}
	if w.mi, err = JudgeManaged(m, raw, w.tup); err != nil {
		return err
	}
	w.machineID, err = w.mi.Inputs.leadMachineID(m.Workspace, w.host.Assert())
	return err
}

// checkTools is the tools' rule of the starter and of the prepare mode: each
// is a regular file of the rule's owner that group and others cannot write,
// opened by the read rule, and the probe is the caller's own executable.
func checkTools(r managedprovision.Rule, ex Executables, self assert.FileIdentity) error {
	for _, p := range []string{ex.Pasta, ex.Bwrap, ex.Probe} {
		f, err := managedprovision.OpenTrusted(r, p)
		var st unix.Stat_t
		if err == nil {
			err = unix.Fstat(int(f.Fd()), &st)
			f.Close()
		}
		switch {
		case err != nil:
			return err
		case st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != r.Owner || st.Mode&0o022 != 0:
			return errors.New("a tool is not a regular file of the trusted owner that only it can write")
		case p == ex.Probe && (assert.FileIdentity{Device: st.Dev, Inode: st.Ino}) != self:
			return errors.New("the probe of the inputs is not the caller's own executable")
		}
	}
	return nil
}

func (w *workload) tools() error {
	in := w.mi.Inputs
	if err := checkTools(w.cfg.Rule, in.Executables, w.cfg.Self); err != nil {
		return err
	}
	w.versions = w.host.ToolVersions(w.ctx, ToolPaths{Pasta: in.Executables.Pasta, Bwrap: in.Executables.Bwrap})
	note, err := checkBwrapBindFD(w.versions.Bwrap)
	if err == nil && len(w.versions.Errors) > 0 {
		err = errors.New("a tool version could not be read")
	}
	if note != "" {
		w.notes = append(w.notes, note)
	}
	return err
}

func (w *workload) takeLock() error {
	lockPath, err := managedprovision.LockPath(w.cfg.InputsPath)
	if err == nil {
		w.lock, err = managedprovision.OpenLock(w.cfg.Rule, lockPath, w.cfg.GID)
	}
	if err == nil {
		err = w.lock.Take()
	}
	if errors.Is(err, managedprovision.ErrLockHeld) {
		return &coded{startwire.CodeWorkspaceBusy, err}
	}
	return err
}

func (w *workload) validate() (err error) {
	if w.pin, err = managedPin(w.mi.Inputs); err == nil {
		_, err = w.host.CheckHost(w.mi.Inputs)
	}
	return err
}

func (w *workload) ownClone() error {
	uid, _ := w.host.IDs()
	rep, err := w.host.CheckOwnClone(w.pin, uid)
	return errors.Join(err, rep.Err())
}

// checkWalk is the start walk: a missing folder or mount point refuses the
// workspace, any other problem is a fact the outside facts refuse on.
func (w *workload) checkWalk() error {
	rep, err := w.host.CheckMountPoints(w.pin)
	w.walk = assert.StartWalk{Made: err == nil, Problems: len(rep.Problems)}
	if err == nil && rep.Has(mountpoints.ErrMissing) {
		err = rep.Err()
	}
	return err
}

// resolv writes the fixed resolv.conf of the network policy into the bound
// folder, with the files and the empty covers of the identity mode "user". A
// policy without one refuses the start: the starter derives none.
func (w *workload) resolv() error {
	network, err := w.pin.NetworkPolicy()
	if err == nil && network.ResolvConf() == "" {
		err = errors.New("the network policy has no fixed resolv.conf")
	}
	if err == nil {
		w.bound, err = w.host.MakeBound(w.mi.Inputs.RuntimeRoot, w.mi.Inputs.LayoutRole)
	}
	if err != nil {
		return err
	}
	if err := w.bound.WriteResolv([]byte(network.ResolvConf())); err != nil {
		return err
	}
	return writeIdentityFiles(w.bound, w.pin, w.machineID)
}

func (w *workload) resolve() (err error) {
	if w.res, err = w.host.ResolveSources(w.pin); err != nil {
		return err
	}
	return w.res.Report.Err()
}

func (w *workload) plan() error {
	present, err := presentOf(w.pin, w.res, w.host.HostHas)
	var walks []plan.SourceWalk
	if err == nil {
		walks, err = mountpoints.PlanWalks(w.pin)
	}
	if err == nil {
		w.pl, w.opt, err = w.cfg.build(managedPlanInput{in: w.mi.Inputs, pin: w.pin, hostSources: w.res.HostSources(), present: present, walks: walks,
			gate: gateFor(w.cfg.HookDir, w.cfg.Pinned, w.tup)})
	}
	if err == nil && requireGate(w.pl, w.opt) != nil {
		return &coded{startwire.CodePlanNoRelease, errNoGate}
	}
	return err
}

func (w *workload) verify() error {
	if err := verifyManaged(w.pl, w.opt, w.mi.Inputs, w.pin); err != nil || planRef(w.pl) != w.start.Plan {
		return errors.Join(err, errors.New("the plan is not the holder's"))
	}
	return nil
}

// readPtraceScope reads the ptrace floor by the launcher's rule
// (parsePtraceScope): one ASCII digit 0 to 3, optionally followed by one LF,
// and nothing else. The kernel's Yama has four levels, 0 to 3, so a fourth
// digit or more is not a reading of the floor and is refused, as anything
// else is; the error names no value it read.
func readPtraceScope(sys assert.System) (int, error) {
	b, err := sys.ReadFile(ptraceScopeFile, 16)
	if err != nil {
		return 0, err
	}
	if len(b) == 2 && b[1] == '\n' {
		b = b[:1]
	}
	if len(b) != 1 || b[0] < '0' || b[0] > '3' {
		return 0, errors.New("the ptrace floor is not a value the kernel gives")
	}
	return int(b[0] - '0'), nil
}

// facts are the starter's own outside facts, before any spec is written.
func (w *workload) facts() error {
	sys := w.host.Assert()
	binds, err := w.pin.Binds()
	switch n, perr := readPtraceScope(sys); {
	case !w.walk.Made || w.walk.Problems > 0:
		return errors.New("the start walk found a problem")
	case perr != nil || n < 2:
		return errors.New("the ptrace floor is below 2 or cannot be read")
	case assert.CheckTIOCSTIOutside(sys, w.pin.SeccompEnabled()).Status != assert.StatusOK:
		return errors.New("TIOCSTI is not blocked")
	case err == nil:
		err = checkHolderPaths(binds, w.pl, w.holderPaths())
	}
	return err
}

// holderPaths are the holder paths of the starter's spec and of its own outside
// check: the same list the holder builds from its own command.
func (w *workload) holderPaths() []string {
	return managedHolderPaths(w.launchDir, w.cfg.HookDir, w.cfg.RecordingsDir, w.pin)
}

func (w *workload) writeSpec() error {
	in, c := w.mi.Inputs, w.start.HolderFacts.Canary
	facts := assert.HostFacts{
		HolderPaths: w.holderPaths(),
		LoopbackTCP: c.TCP, LoopbackTCP2: c.TCP2, AbstractSocket: c.Abstract,
		ProviderHost: in.ProviderHost, ManagedMarker: in.Sources.ManagedMarker,
		MachineID: w.machineID,
	}
	data, err := specBytes(w.pin, w.pl, facts, idsFromWire(w.start.HolderFacts.Identities), w.host.Assert())
	if err == nil {
		err = w.bound.WriteSpec(data)
	}
	w.spec = data
	return err
}

// specBytes is the spec of a managed start, as writeSpec makes a scratch one:
// the holder's identities first, then the ones collected here, without
// repeats.
func specBytes(pin profile.Inputs, p *plan.Plan, facts assert.HostFacts, holderIDs []assert.FileIdentity, sys assert.System) ([]byte, error) {
	ids, err := assert.CollectIdentities(assert.IdentityPaths(pin, facts), sys.Identity)
	if err != nil {
		return nil, err
	}
	seen := map[assert.FileIdentity]bool{}
	for _, id := range append(append([]assert.FileIdentity(nil), holderIDs...), ids...) {
		if !seen[id] {
			seen[id] = true
			facts.Identities = append(facts.Identities, id)
		}
	}
	folders, err := assert.CoordinatorFolders(pin, sys.DirNames)
	if err == nil {
		facts.CoordinatorIdentities, err = assert.CollectIdentities(append(assert.CoordinatorIdentityPaths(pin, facts), folders...), sys.Identity)
	}
	if err != nil {
		return nil, err
	}
	spec, err := assert.NewSpec(pin, plan.InsideEnvironment(p), facts)
	if err != nil {
		return nil, err
	}
	return assert.EncodeSpec(spec)
}

func (w *workload) recheck() error {
	if err := w.checkWalk(); err != nil || w.walk.Problems > 0 {
		return errors.Join(err, errors.New("the start walk found a problem at the recheck"))
	}
	res, err := w.host.ResolveSources(w.pin)
	if err != nil || res.Report.Err() != nil || len(res.Sources) != len(w.res.Sources) {
		return errors.Join(err, res.Report.Err(), errors.New("the sources changed since the plan was built"))
	}
	for i, s := range res.Sources {
		if b := w.res.Sources[i]; s.Inside != b.Inside || s.Real != b.Real || s.Skipped != b.Skipped {
			return errors.New("a source resolves differently than when the plan was built")
		}
	}
	w.res = res
	return nil
}

func (w *workload) bindSources() error {
	rows, err := (&attempt{res2: w.res, pl: w.pl}).planBindRows()
	if err != nil {
		return err
	}
	return w.host.CheckBindSources(rows).Err()
}

func (w *workload) ready() error {
	r := startwire.Ready{
		V: startwire.Version, Plan: planRef(w.pl), Spec: w.spec, Walk: wireWalk(w.walk), LockHeld: true,
		Steps: wireSteps(w.rec.list()), Versions: startwire.Versions{Pasta: w.versions.Pasta, Bwrap: w.versions.Bwrap}, Notes: w.notes,
	}
	if err := startwire.Write(w.conn, r); err != nil {
		if we := (*startwire.Error)(nil); errors.As(err, &we) {
			return &coded{startwire.CodeCheckFailed, err}
		}
		w.gone = true
		return &coded{startwire.CodeHolderGone, err}
	}
	b, err := w.next()
	if err == nil && b.(startwire.LaunchOrder).PlanDigest != w.pl.Digest {
		err = errors.New("the launch names another plan")
	}
	return err
}

// runChild starts the starter's own vector and waits for it and for the next
// read on the holder's connection, whose end stops the child.
func (w *workload) runChild() WorkloadResult {
	child, err := w.cfg.Launcher.Launch(append([]string(nil), w.pl.Argv...))
	if err != nil || child == nil {
		w.gone = startwire.Write(w.conn, startwire.End{V: startwire.Version, Code: startwire.CodeLaunchFailed, Step: StepLaunch, Detail: refusedDetail}) != nil
		return WorkloadResult{Code: startwire.CodeLaunchFailed, Step: StepLaunch}
	}
	defer child.Close()
	read := make(chan int, 1)
	go func() {
		var b [1]byte
		n, _ := io.ReadFull(w.conn, b[:])
		read <- n
	}()
	select {
	case <-child.Exited():
		x := child.Status()
		w.gone = startwire.Write(w.conn, startwire.End{V: startwire.Version, Code: startwire.CodeExited, Exit: &x}) != nil
		return WorkloadResult{Code: startwire.CodeExited, Exit: &x}
	case n := <-read:
		child.Stop(assert.StopTermWait)
		if n > 0 {
			return WorkloadResult{Code: startwire.CodeStartOrder, Step: stepWait}
		}
	case <-w.ctx.Done():
		child.Stop(assert.StopTermWait)
	}
	return WorkloadResult{Code: startwire.CodeHolderGone, Step: stepWait}
}
