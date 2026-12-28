package launcher

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launchhandoff"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/sandboxnet"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// unitPrefix refuses a record whose unit names do not start with the layout's
// prefix. The dev layout's unit prefix is the one unitid derives, as the
// release layout's is, so the check refuses only a record whose names do not
// start with the layout's prefix.
func (rc *reqCtx) unitPrefix(v launchrec.Verified) *Refusal {
	for _, n := range []string{v.HolderUnit, v.WorkloadUnit} {
		if !strings.HasPrefix(n, rc.cfg.Layout.UnitPrefix) {
			return refuse(brokerwire.CodeLayoutMismatch, "a unit name does not start with the layout's prefix")
		}
	}
	return nil
}

// devResidue refuses a start on a release host that holds the dev launch
// configuration folder (dev launch note 4.3). A layout whose own configuration
// folder is that folder is the dev layout, for which it is no residue.
func (rc *reqCtx) devResidue() *Refusal {
	residue := hostlayout.DevResidue()
	if residue == rc.cfg.Layout.ConfigDir {
		return nil
	}
	switch ok, err := exists(hostJoin(rc.cfg.Root, residue)); {
	case err != nil:
		return refuse(brokerwire.CodeDevResidue, "the dev configuration folder cannot be examined")
	case ok:
		return refuse(brokerwire.CodeDevResidue, "the dev configuration folder exists")
	}
	return nil
}

// project returns the project of the role, after the role has been classified
// as a lead's or a coordinator's.
func (rc *reqCtx) project(role string) (*projectConf, *Refusal) {
	kind, err := unitid.ClassifyRole(role)
	switch {
	case err != nil:
		return nil, refuse(brokerwire.CodeMalformed, "the role is not a role")
	case kind == unitid.RoleSupervisor:
		return nil, refuse(brokerwire.CodeSupervisorRefused, "the launcher starts no supervisor")
	}
	p := rc.tr.projects[projectOf(role)]
	if p == nil {
		return nil, refuse(brokerwire.CodeUnknownProject, "the project is not in the projects file")
	}
	return p, nil
}

// exeUse is an executable of the layout's library folder that a start names in
// a unit: its name there, and the build of the activation record it must hash
// to ("" when the start does not compare it).
type exeUse struct {
	name  string
	build activation.Executable
}

// policy is step 3 of a start: root's fixed table. It checks the role, the
// project, the unit prefix, the dev residue, the digest and build tags of each
// executable named, and the build tags of the peer daemon's executable. Only
// when all of those pass does it compare the hashes of the descriptors it read
// with the activation record's builds (N6 3.3): the peer daemon's first (through
// the peer's pidfd), then each executable that names a build, so every refusal
// of the rows before keeps its code. A swap of a file between its hash and the
// manager's exec needs root, which is inside the trust boundary. Its last two
// checks read the kernel's ptrace floor (N7 5.3) and then the host's vsock mode
// for new network namespaces, each once: at start-holder before any name is
// consumed, at start-workload before the start is sent. unit is the unit that
// is to start, for the journal.
func (rc *reqCtx) policy(v launchrec.Verified, unit string, act *activation.Verified, exes ...exeUse) (*projectConf, *Refusal) {
	proj, ref := rc.project(v.Role)
	if ref != nil {
		return nil, ref
	}
	if ref := rc.unitPrefix(v); ref != nil {
		return nil, ref
	}
	if ref := rc.devResidue(); ref != nil {
		return nil, ref
	}
	hashes := make([]string, len(exes))
	for i, exe := range exes {
		h, ref := checkExecutable(rc.cfg, rc.tr, exe.name)
		if ref != nil {
			return nil, ref
		}
		hashes[i] = h
	}
	f, err := rc.cfg.PeerExe(rc.peer)
	if err != nil {
		return nil, refuse(brokerwire.CodeTaggedExecutable, "peer executable: unreadable")
	}
	peerHash, ref := checkPeerExecutable(rc.cfg, f)
	if ref != nil {
		return nil, ref
	}
	if err := act.Record.Builds.Check(activation.ExeAtaniqd, peerHash); err != nil {
		return nil, buildsRefusal(err)
	}
	for i, exe := range exes {
		if exe.build == "" {
			continue
		}
		if err := act.Record.Builds.Check(exe.build, hashes[i]); err != nil {
			return nil, buildsRefusal(err)
		}
	}
	if ref := rc.ptraceFloor(); ref != nil {
		return nil, ref
	}
	if ref := rc.vsockLocal(unit); ref != nil {
		return nil, ref
	}
	if ref := rc.portFloor(unit); ref != nil {
		return nil, ref
	}
	return proj, nil
}

// ptraceFloor refuses a start when kernel.yama.ptrace_scope is below 2, or
// cannot be read: the secret goes to a holder only while no sibling of its
// user can attach to it (N7 5.3, C3). The detail says which, never the bytes.
func (rc *reqCtx) ptraceFloor() *Refusal {
	if rc.cfg.PtraceScope == nil {
		return refuse(brokerwire.CodePtraceScope, "the kernel's ptrace floor cannot be read")
	}
	b, err := rc.cfg.PtraceScope()
	level, ok := parsePtraceScope(b)
	switch {
	case err != nil || !ok:
		return refuse(brokerwire.CodePtraceScope, "the kernel's ptrace floor cannot be read")
	case level < 2:
		return refuse(brokerwire.CodePtraceScope, "the kernel's ptrace floor is below 2")
	}
	return nil
}

// startRefused refuses the start of unit as unavailable for a setting or an
// address of the host, and writes the same words as one line to the journal: the
// daemon keeps only the code. why is one of the launcher's fixed texts. It never
// holds what was read of the host or a reader's error.
func (rc *reqCtx) startRefused(unit, why string) *Refusal {
	fmt.Fprintf(rc.s.journal, "ataniq-launcher: start refused: unit %s: %s\n", unit, why)
	return refuse(brokerwire.CodeUnavailable, "%s", why)
}

// vsockLocal refuses the start of unit unless net.vsock.child_ns_mode of the
// host is exactly local, optionally followed by one LF: only then does every
// network namespace made afterwards from the host's, pasta's for the sandbox
// included, have a vsock of its own that reaches neither the host nor the
// hypervisor. It does not show that the agent runs in one. The daemon keeps
// only the code, so each refusal also writes one line to the journal. Neither
// the detail nor the line holds the bytes that were read or the reader's error.
func (rc *reqCtx) vsockLocal(unit string) *Refusal {
	var mode []byte
	err := errors.New("no reader")
	if rc.cfg.VsockMode != nil {
		mode, err = rc.cfg.VsockMode()
	}
	var why string
	switch {
	case err != nil:
		why = "the host's vsock namespace mode cannot be read"
	case string(mode) != "local" && string(mode) != "local\n":
		why = "the host's vsock namespace mode is not local"
	default:
		return nil
	}
	return rc.startRefused(unit, why)
}

// floorPolicy is what portFloor reads of the launcher's network policy.
type floorPolicy interface {
	HasProxy() bool
	Ready() bool
	ProxyHostPort() uint16
}

// startNetwork is the network policy of the launcher's starts. Only tests
// replace it.
var startNetwork = func() (floorPolicy, error) { return sandboxnet.LookupPolicy(networkPolicy) }

// errPortFloorUnread is the error CheckPortFloor gives a value that does not
// parse: an empty value never does.
var errPortFloorUnread = sandboxnet.CheckPortFloor(nil, 0)

// portFloor refuses the start of unit under a network policy with an egress
// proxy unless the policy is ready and the host's
// net.ipv4.ip_unprivileged_port_start is above the proxy's host port: only
// then can no unprivileged account bind that port while the proxy's socket
// unit is down. Under a policy without a proxy it reads nothing and returns
// nil. Each refusal writes one line to the journal, as vsockLocal does.
// Neither the detail nor the line holds the bytes that were read or the
// reader's error.
func (rc *reqCtx) portFloor(unit string) *Refusal {
	p, err := startNetwork()
	var why string
	switch {
	case err != nil:
		why = "the managed network policy is unknown"
	case !p.HasProxy():
		return nil
	case !p.Ready():
		why = "the managed network policy is not ready"
	default:
		var b []byte
		err := errors.New("no reader")
		if rc.cfg.UnprivPortStart != nil {
			b, err = rc.cfg.UnprivPortStart()
		}
		switch ferr := sandboxnet.CheckPortFloor(b, p.ProxyHostPort()); {
		case err != nil || errors.Is(ferr, errPortFloorUnread):
			why = "the host's unprivileged port start cannot be read"
		case ferr != nil:
			why = "the host lets an unprivileged account bind the egress port"
		default:
			return nil
		}
	}
	return rc.startRefused(unit, why)
}

// parsePtraceScope reads the floor as one ASCII digit 0 to 3, optionally
// followed by one LF, and nothing else.
func parsePtraceScope(b []byte) (int, bool) {
	if len(b) == 2 && b[1] == '\n' {
		b = b[:1]
	}
	if len(b) != 1 || b[0] < '0' || b[0] > '3' {
		return 0, false
	}
	return int(b[0] - '0'), true
}

// readyWait bounds the wait of a start-holder's continuation for the holder's
// ready message. A test lowers it.
var readyWait = launchhandoff.ReadyTimeout

// handoffWait listens for the first message of a holder that may have started.
// For a successful submission it holds the launcher's end of the pair, the
// pseudo-terminal master's duplicate and the launch's secret. The server runs
// it outside its mutex before it writes the reply.
type handoffWait struct {
	end    *os.File
	master *os.File
	secret [launchhandoff.SecretSize]byte
}

// run waits at most readyWait for the holder's ready message and, only when it
// came and is well formed, sends the one handoff. Whatever happened, it then
// closes the end and the master and zeroes the secret. The wait ends early when
// ctx ends, or when the holder's end closes (a stop of the launch may be served
// meanwhile). A well-formed refusal identifies this holder's failed preflight.
func (w *handoffWait) run(ctx context.Context) *Refusal {
	stop := context.AfterFunc(ctx, func() { w.end.Close() })
	defer stop()
	defer w.drop()
	if err := w.end.SetReadDeadline(time.Now().Add(readyWait)); err != nil {
		return nil
	}
	raw, err := w.end.SyscallConn()
	if err != nil {
		return nil
	}
	var packet [3]byte
	var n, flags int
	var recvErr error
	// Both message kinds carry data only. With no control buffer the
	// kernel discards rights and signals MSG_CTRUNC if any were offered.
	err = raw.Read(func(fd uintptr) bool {
		for {
			n, _, flags, _, recvErr = unix.Recvmsg(int(fd), packet[:], nil, unix.MSG_DONTWAIT)
			if recvErr != unix.EINTR {
				return recvErr != unix.EAGAIN
			}
		}
	})
	if err != nil || recvErr != nil || flags&(unix.MSG_TRUNC|unix.MSG_CTRUNC) != 0 {
		return nil
	}
	if code := holderwire.ReadPreflightPacket(packet[:n]); code != "" {
		return refuse(brokerwire.CodeHolderRefused, "%s", code)
	}
	if w.master != nil && n == launchhandoff.ReadySize && packet[0] == launchhandoff.Version && packet[1] == launchhandoff.CodeReady {
		launchhandoff.SendHandoff(w.end, &w.secret, w.master)
	}
	return nil
}

// drop closes the end and any master and zeroes the secret.
func (w *handoffWait) drop() {
	w.end.Close()
	if w.master != nil {
		w.master.Close()
	}
	clear(w.secret[:])
}

// specOf builds the spec of a unit of the verified launch, without a
// supplementary group and without a network limit: the spec every comparison
// with an inspection uses.
func (rc *reqCtx) specOf(v launchrec.Verified, proj *projectConf, purpose unitid.Purpose, stdio *leadunit.Stdio) (leadunit.Spec, *Refusal) {
	name := v.HolderUnit
	if purpose == unitid.Workload {
		name = v.WorkloadUnit
	}
	return rc.specOfTuple(v.Record.Tuple(), proj, purpose, rc.s.cfg.GoFiles.Path(name), stdio, 0, nil)
}

// workloadStartSpec builds the spec of the workload the start sends: specOf's,
// with the render gate group's gid as its one supplementary group when gateGID
// is not 0 (renderGateGID), and with the network limit (hostNetwork). The spec
// it returns validates: no workload is sent, and no go-file placed, for one
// that would not.
func (rc *reqCtx) workloadStartSpec(v launchrec.Verified, proj *projectConf, stdio *leadunit.Stdio, gateGID uint32, network *leadunit.Network) (leadunit.Spec, *Refusal) {
	spec, ref := rc.specOfTuple(v.Record.Tuple(), proj, unitid.Workload, rc.s.cfg.GoFiles.Path(v.WorkloadUnit), stdio, gateGID, network)
	if ref != nil {
		return leadunit.Spec{}, ref
	}
	if err := spec.Validate(); err != nil {
		return leadunit.Spec{}, refuse(brokerwire.CodeUnavailable, "the unit's spec cannot be built")
	}
	return spec, nil
}

func (rc *reqCtx) specOfTuple(t unitid.Tuple, proj *projectConf, purpose unitid.Purpose, goFile string, stdio *leadunit.Stdio, gateGID uint32, network *leadunit.Network) (leadunit.Spec, *Refusal) {
	spec, err := buildSpec(specInput{Tuple: t, Purpose: purpose, Inst: rc.inst, Proj: proj, Layout: rc.cfg.Layout, Root: rc.cfg.Root, GoFile: goFile, Stdio: stdio, GateGID: gateGID, Network: network})
	if err != nil {
		return leadunit.Spec{}, refuse(brokerwire.CodeUnavailable, "the unit's spec cannot be built")
	}
	return spec, nil
}

var errDispatchExpired = errors.New("waiver-expired")

// submit rechecks the waiver after the durable send intent, at the last
// point the launcher controls before submitting the unit to the manager.
func (rc *reqCtx) submit(act *activation.Verified, spec leadunit.Spec) (leadunit.State, error) {
	if rc.s.uses.deadlinePassed(act) {
		return leadunit.State{}, errDispatchExpired
	}
	return rc.cfg.Units.Start(rc.ctx, spec)
}

// refusalOfStart makes the refusal of a start known not to have run.
func refusalOfStart(err error) *Refusal {
	switch {
	case err == errDispatchExpired:
		return refuse(brokerwire.CodeActivationInvalid, "%s", err)
	case errors.Is(err, leadunit.ErrUnitExists):
		return refuse(brokerwire.CodeNameUsed, "the manager has a unit of that name")
	}
	return refuse(brokerwire.CodeUnavailable, "the manager refused the start")
}

// startHolder is the order of N2 3.3: any refusal sends no start and, before
// the consumed record is appended, writes nothing. The request's secret is
// copied and zeroed in the request at once; the copy is zeroed on every
// return. The launcher never logs, formats or writes a request body.
//
// The holder's standard input is one end of a socket pair; the launcher keeps
// the other and the master. Only a start that answers OK returns a
// continuation, which hands the secret and the master to the holder once it
// said it is ready (N7 5.3). On every other outcome the launcher closes both
// and sends nothing: a holder that may have started gets no secret.
func (rc *reqCtx) startHolder(req *brokerwire.StartHolderRequest) (*brokerwire.OK, *Refusal, *handoffWait) {
	s := rc.s
	secret := [launchhandoff.SecretSize]byte(req.HolderSecret)
	clear(req.HolderSecret[:])
	defer clear(secret[:])
	if s.uses == nil && req.BootLimitNS != 0 {
		return nil, refuse(brokerwire.CodeMalformed, "the request body is malformed"), nil
	}
	// 1. The record.
	v, ref := rc.verifyStart(req.Line)
	if ref != nil {
		return nil, ref, nil
	}
	// 2. The activation record.
	act, ref := rc.gate(v)
	if ref != nil {
		return nil, ref, nil
	}
	// 3. Root's policy, the ptrace floor and the vsock mode last.
	proj, ref := rc.policy(v, v.HolderUnit, act, exeUse{rc.cfg.Layout.HolderExe, activation.ExeHolder}, exeUse{name: rc.cfg.Layout.ProbeExe})
	if ref != nil {
		return nil, ref, nil
	}
	if ref := rc.usable(); ref != nil {
		return nil, ref, nil
	}
	spec, ref := rc.specOf(v, proj, unitid.Holder, nil)
	if ref != nil {
		return nil, ref, nil
	}
	// 4. The consumed index, read only.
	st := s.store.st
	for _, name := range []string{v.HolderUnit, v.WorkloadUnit} {
		if n := st.names[name]; n != nil {
			if n.launch.tupleDigest == v.TupleDigest {
				return nil, refuse(brokerwire.CodeNameUsed, "the name was consumed"), nil
			}
			return nil, refuse(brokerwire.CodeNameCollision, "the name was consumed for another tuple"), nil
		}
	}
	// 5. No open predecessor of the role in this instance, whatever its
	// incarnation or log: only settle closes those of another. A name that was
	// consumed and never sent is not open in this sense, because the launch
	// that is about to be consumed supersedes its launch.
	for _, l := range st.launches {
		if l.inst16 != rc.inst.Inst16 || l.role != v.Role {
			continue
		}
		for _, n := range l.names {
			if n.sent && n.closed == "" {
				return nil, refuse(brokerwire.CodeOpenPredecessor, "an earlier launch of the role has an open %s name", n.purpose), nil
			}
		}
	}
	if v.Parent != nil {
		if ref := rc.parentLive(v, proj); ref != nil {
			return nil, ref, nil
		}
	}
	// 6. Nothing of this launch exists yet.
	switch present, err := s.cfg.GoFiles.Present(v.HolderUnit); {
	case err != nil:
		return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be examined"), nil
	case present:
		return nil, refuse(brokerwire.CodeGoFilePresent, "the holder's go-file exists"), nil
	}
	folders, err := newLaunchFolders(rc.cfg, rc.inst, proj, v.HolderUnit)
	if err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the launch folders cannot be named"), nil
	}
	if ref := folders.checkParents(); ref != nil {
		return nil, ref, nil
	}
	if ref := folders.checkAbsent(); ref != nil {
		return nil, ref, nil
	}

	// A dev launch build writes the start line (and the waiver's, when it is
	// new) before anything below: no dev unit is sent without it on disk.
	if ref := s.uses.beforeStart(rc, v, act, uint64(req.BootLimitNS)); ref != nil {
		return nil, ref, nil
	}

	// 7. The highest accepted activation epoch is made durable, then the names
	// are consumed, durably, before anything is made. A start that refused
	// before this step raised no epoch.
	if err := s.store.noteActivation(act.Record.ActivationEpoch, act.Digest); err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written"), nil
	}
	rec := sha256.Sum256(v.Line[:len(v.Line)-1])
	cons := &consumedRec{
		BootID: v.BootID, Inst16: rc.inst.Inst16, Incarnation: v.Holder.Incarnation, LogID: v.LogID,
		LaunchID: launchRef{Intent: v.LaunchIntent, RoleEpoch: frame.Counter(v.RoleEpoch)}, Role: v.Role,
		TupleDigest: v.TupleDigest, Names: []string{v.HolderUnit, v.WorkloadUnit}, RecordDigest: hex.EncodeToString(rec[:]),
	}
	if v.Parent != nil {
		cons.Parent = &launchRef{Intent: v.Parent.LaunchIntent, RoleEpoch: frame.Counter(v.Parent.RoleEpoch)}
	}
	if err := s.store.appendRec(cons, true); err != nil {
		return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written"), nil
	}
	// The launches of the role before this one can no longer start a workload.
	for _, l := range st.launches {
		if l.inst16 == rc.inst.Inst16 && l.role == v.Role && l.names[0].name != v.HolderUnit {
			for _, n := range l.names {
				if n.closed == "" && !n.sent {
					if err := s.store.appendRec(&neverSentRec{Name: n.name}, true); err != nil {
						return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written"), nil
					}
				}
			}
		}
	}

	// 8. The folders, the PTY and the go-file.
	if err := folders.make(v.Line, req.Definition); err != nil {
		return nil, rc.abortStart(v, folders, nil, nil, false, "the launch folders cannot be made"), nil
	}
	master, slave, err := rc.cfg.PTY()
	if err != nil {
		return nil, rc.abortStart(v, folders, nil, nil, false, "the pseudo-terminal cannot be opened"), nil
	}
	if err := rc.cfg.Chown(slave, int(proj.WorkloadUID), int(proj.WorkloadGID)); err != nil {
		return nil, rc.abortStart(v, folders, master, slave, false, "the pseudo-terminal cannot be given to the workload"), nil
	}
	if err := fchmod(slave, ptySlaveMode); err != nil {
		return nil, rc.abortStart(v, folders, master, slave, false, "the pseudo-terminal cannot be given its mode"), nil
	}
	// The holder's PTY host polls the master: it is handed non-blocking,
	// through a duplicate whose mode no later Fd call changes. It reaches the
	// holder in the handoff message, not as the unit's standard input.
	hand, err := handoff(master, true)
	if err != nil {
		return nil, rc.abortStart(v, folders, master, slave, false, "the pseudo-terminal cannot be handed over"), nil
	}
	// The carrier: the holder's end is the unit's standard input, and nothing
	// is queued on it before the start.
	end, holderEnd, err := launchhandoff.Pair()
	if err != nil {
		hand.Close()
		return nil, rc.abortStart(v, folders, master, slave, false, "the launch's handoff socket cannot be made"), nil
	}
	dropPair := func() {
		end.Close()
		holderEnd.Close()
		hand.Close()
	}
	if err := s.cfg.GoFiles.Place(v.HolderUnit); err != nil {
		dropPair()
		if errors.Is(err, ErrGoFilePresent) {
			return nil, rc.abortStart(v, folders, master, slave, false, "the holder's go-file exists"), nil
		}
		return nil, rc.abortStart(v, folders, master, slave, false, "the go-file cannot be placed"), nil
	}

	// 9. The send, then the one start.
	if err := s.store.appendRec(&sendRec{Name: v.HolderUnit}, true); err != nil {
		dropPair()
		return nil, rc.abortStart(v, folders, master, slave, true, "the consumed record cannot be written"), nil
	}
	spec.Stdio = &leadunit.Stdio{Input: holderEnd}
	state, startErr := rc.submit(act, spec)
	holderEnd.Close()
	master.Close()

	// 10. What came of it.
	ok, ref := rc.afterStart(v.HolderUnit, spec, state, startErr)
	if startErr != nil && !errors.Is(startErr, leadunit.ErrReplyLost) {
		// The manager refused before it ran anything: the slave has no user.
		slave.Close()
	} else {
		s.slaves[v.HolderUnit] = slave
	}
	if ref != nil {
		// A refused or lost start hands nothing over: a holder that may have
		// started gets no secret and exits with launch-handoff.
		hand.Close()
		if ref.Code == brokerwire.CodeStartLost {
			// A fast refusal can precede the manager's first observation.
			// Listen for it even here, with neither secret nor master.
			return ok, ref, &handoffWait{end: end}
		}
		end.Close()
		return ok, ref, nil
	}
	return ok, nil, &handoffWait{end: end, master: hand, secret: secret}
}

// abortStart undoes what step 8 made before a start was sent: the go-file, the
// folders and the PTY. Both names, consumed and never sent, are closed
// never-sent, so the role can start again.
func (rc *reqCtx) abortStart(v launchrec.Verified, folders *launchFolders, master, slave *os.File, placed bool, why string) *Refusal {
	s := rc.s
	if placed {
		s.cfg.GoFiles.Remove(v.HolderUnit)
	}
	for _, f := range []*os.File{master, slave} {
		if f != nil {
			f.Close()
		}
	}
	folders.remove()
	for _, name := range []string{v.HolderUnit, v.WorkloadUnit} {
		if n := s.store.st.names[name]; n != nil && n.closed == "" {
			if n.sent {
				continue
			}
			s.store.appendRec(&neverSentRec{Name: name}, true)
		}
	}
	return refuse(brokerwire.CodeUnavailable, "%s", why)
}

// afterStart records the result of a start call and, for a unit that is loaded
// and the unit of the launch, its first observation: the invocation, the
// control group and its identity, written once, and the go-file removed as soon
// as it is recorded.
//
// Every failure here comes after a start that may have been delivered, so
// none of them is unavailable or unbound, which the daemon's client reads as
// a start that was never sent (leadunit.ErrUnavailable, leadunit.ErrUnbound):
// a failure to write the result, the first observation, or to remove the
// go-file is start-lost, and so is a started unit that is not loaded (it may
// have run and been collected, or failed a condition or a dependency; its
// go-file is removed first, and no observation is written), that
// leadunit.MatchBound does not accept or whose inspection names no
// invocation or control group yet (a job still queued); the daemon inspects
// and fences. A start answers OK only for a loaded unit that MatchBound
// accepts and whose first observation is recorded; the OK of a workload also
// needs the proof of its network limit, which follows this function
// (networkWait). The one exception is a
// start the manager refused before it ran anything, which is positive
// evidence that nothing started: its failed result keeps its refusal.
func (rc *reqCtx) afterStart(name string, spec leadunit.Spec, state leadunit.State, startErr error) (*brokerwire.OK, *Refusal) {
	s := rc.s
	outcome := outcomeOK
	var cleanupErr error
	switch {
	case startErr == nil:
	case errors.Is(startErr, leadunit.ErrReplyLost):
		outcome = outcomeLost
	default:
		outcome = outcomeRefused
		cleanupErr = s.cfg.GoFiles.Remove(name)
	}
	if err := s.store.appendRec(&resultRec{Name: name, Outcome: outcome}, true); err != nil {
		if outcome == outcomeRefused {
			return nil, refuse(brokerwire.CodeUnavailable, "the consumed record cannot be written")
		}
		return nil, refuse(brokerwire.CodeStartLost, "the result of a start that may have been delivered cannot be written")
	}
	switch outcome {
	case outcomeLost:
		return nil, refuse(brokerwire.CodeStartLost, "the reply of the start was lost")
	case outcomeRefused:
		if cleanupErr != nil {
			return nil, refuse(brokerwire.CodeUnavailable, "the go-file cannot be removed")
		}
		return nil, refusalOfStart(startErr)
	}
	if !state.Loaded {
		// The manager took the start, so the unit may have run and been
		// collected: not loaded is no proof that nothing ran. The go-file goes
		// first, so that no later pulled-in or queued start of the name runs.
		s.cfg.GoFiles.Remove(name)
		return nil, refuse(brokerwire.CodeStartLost, "the unit that was started is not loaded")
	}
	if err := leadunit.MatchBound(spec, state, nil); err != nil {
		return nil, refuse(brokerwire.CodeStartLost, "the unit that was started is not shown to be the unit of the launch")
	}
	if ref := rc.record(name, state, true); ref != nil {
		return nil, ref
	}
	return stateReply(state), nil
}

// record writes the first observation of a loaded unit, once, and removes its
// go-file after it. A name that has an observation of that invocation is left
// as it is. When started says that the call follows a start (afterStart), every
// failure is start-lost: an inspection that names no invocation or control
// group yet, and a failure to write the observation or to remove the go-file.
// Otherwise the first is unbound and the others unavailable.
func (rc *reqCtx) record(name string, state leadunit.State, started bool) *Refusal {
	s := rc.s
	if state.InvocationID == "" || state.ControlGroup == "" || state.ControlGroupID == "" {
		if started {
			return refuse(brokerwire.CodeStartLost, "the unit that was started names no invocation or control group yet")
		}
		return refuse(brokerwire.CodeUnbound, "the inspection names no invocation or control group")
	}
	n := s.store.st.names[name]
	if n != nil && n.observed == nil {
		if err := s.store.appendRec(&observedRec{Name: name, InvocationID: state.InvocationID, CgroupPath: state.ControlGroup, CgroupID: state.ControlGroupID}, true); err != nil {
			return failedAfter(started, "the consumed record cannot be written")
		}
	}
	if err := s.cfg.GoFiles.Remove(name); err != nil {
		return failedAfter(started, "the go-file cannot be removed")
	}
	return nil
}

// failedAfter is the refusal of a failure of the launcher's own files: after a
// start that may have been delivered it is start-lost, never unavailable,
// which the daemon reads as a start that was not sent.
func failedAfter(started bool, why string) *Refusal {
	if started {
		return refuse(brokerwire.CodeStartLost, "%s", why)
	}
	return refuse(brokerwire.CodeUnavailable, "%s", why)
}

// parentLive is the coordinator's check of step 5: its parent is the newest
// consumed lead launch of the project in this instance, and that launch's
// holder is observed, open and loaded on inspection, and is the unit of the
// launch.
func (rc *reqCtx) parentLive(v launchrec.Verified, proj *projectConf) *Refusal {
	st := rc.s.store.st
	lead := st.newestLaunch(rc.inst.Inst16, projectOf(v.Role)+"/lead")
	notLive := func() *Refusal {
		return refuse(brokerwire.CodeParentNotLive, "the lead launch is not the live parent")
	}
	if lead == nil || lead.launchID.Intent != v.Parent.LaunchIntent || uint64(lead.launchID.RoleEpoch) != v.Parent.RoleEpoch ||
		lead.incarnation != v.Holder.Incarnation {
		return notLive()
	}
	h := lead.holder()
	if h.observed == nil || h.closed != "" {
		return notLive()
	}
	tuple := unitid.Tuple{
		Authority: rc.inst.Authority, Incarnation: lead.incarnation, Role: lead.role,
		Launch: unitid.Launch{Epoch: uint64(lead.launchID.RoleEpoch), Intent: lead.launchID.Intent},
	}
	spec, ref := rc.specOfTuple(tuple, proj, unitid.Holder, rc.s.cfg.GoFiles.Path(h.name), nil, 0, nil)
	if ref != nil {
		return ref
	}
	state, err := rc.s.cfg.Units.Inspect(rc.ctx, h.name)
	if err != nil {
		return refuse(brokerwire.CodeUnavailable, "the parent's holder cannot be inspected")
	}
	if !state.Live() || leadunit.MatchBound(spec, state, nil) != nil {
		return notLive()
	}
	return nil
}
