//go:build linux

package main

// The managed command line of the holder: ataniq-holder --managed --launch-dir
// DIR, the exact line the root launcher builds for a holder unit (the holder
// case of buildSpec in internal/launcher/spec.go). The launch it serves comes
// from the root-written record in DIR, never from a flag.
//
// No release build starts a managed lead: there is no release path (no release
// descriptor, no signed go). So the managed mode reads and checks, and then
// ends in a refusal, managed-not-ready, exit 2, in the untagged build. Up to that
// refusal it takes no role lock, writes no state file or event log, makes no
// socket, opens no session, sends only its refusal on the inherited carrier, runs no sandbox
// start sequence and executes nothing. The canary build refuses the line
// before it reads anything (managed-tag); the dev launch build fills the
// release seam in devlaunch_linux.go and goes on past step 13.
//
// The steps, in this order, the first fault being the one reported:
//
//  0. First of all, the process is made non-dumpable (launch-handoff). It
//     writes nothing.
//  1. The launch folder's place in the host layout (launch-dir); nothing is read.
//  2. The installed managed activation record, through internal/activation
//     (activation-off, activation-invalid, activation-mismatch for its phase).
//  3. The launcher's root-owned instance file, which pins the home key
//     (instance-file).
//  4. The launch record copy in the launch folder, reached by the trust walk
//     from the root (every folder on the way owned by the trusted owner and not
//     writable by group or others, no link), verified with the launcher's start
//     check against the home key of the instance file (launch-record).
//  5. The launch folder's name against the verified record, and the installed
//     activation record against the launch (binding-mismatch,
//     activation-mismatch).
//  6. The probe and hook executables the sandbox will use, hashed and compared
//     with the record's builds (executable, build-mismatch).
//  7. The record's role is a project's lead: stage 1 has sandbox inputs for
//     leads only (sandbox-inputs).
//  8. The launcher's projects file: the project's one line, whose holder
//     account is this process (projects-file).
//  9. The holder's own unit: its cgroup is the record's holder unit in the
//     instance's slice, and the workload unit beside it is a peer the hook
//     port admits (binding-mismatch).
//  10. Root's sandbox inputs of the role, at the one path the layout and the
//      record give, the sources they name and the agent's pin (sandbox-inputs,
//      agent-digest).
//  11. The launch's hook folder: the holder's own, mode 02750, empty
//      (hook-folder).
//  12. The state folder in the launch folder: the holder's own, mode 0700,
//      empty (state-folder).
//
//  13. The release seam, the package variable managedRelease: no file of the
//      untagged or canary build assigns it, so it is nil there and the run ends
//      here in managed-not-ready, before a ready message or a socket.
//
// The dev launch build, which fills the seam in devlaunch_linux.go, goes on
// (managed_handoff_linux.go and managed_serve_linux.go):
//
//  14. The handoff: the ptrace floor, the ready message and the per-launch
//      secret and terminal on the launcher's carrier (launch-handoff).
//  15. The setup: state/ checked again, still empty (state-folder), the event
//      log and the state file in state/, the release value (managed-not-ready
//      when it is a nil value), the session over the handed terminal, the
//      service with the launch's binding and secret, start.sock (removed when
//      it fails the check after binding), the canary and the filter
//      (managed-setup).
//  16. The start: once the daemon is proven, the managed half of the start
//      sequence over start.sock; a refused start ends in start-refused with
//      its reason once the refused phase was served, its wait passed, a stop
//      came, or the service or the terminal ended; a released one serves
//      until its terminal ends or a stop comes (exit 0), or its service ends
//      by itself (serve-ended), and then closes the service, the starter's
//      connection, the link and the session, in that order.
//
// Every step from 7 to 12 reads only and waits for nothing. The secret is in
// no file, and the managed holder creates no child, in any step.
//
// A refusal is one line, "ataniq-holder: refused: CODE: reason". The reason
// names the check and the rule, never a path, an id, a user, a workspace, a
// digest, a file's content, a key or the record's line.

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	awire "ataniq/internal/assignment/wire"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launchhandoff/definition"
	"ataniq/internal/leadholder/hookport"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// The words of the managed command line and of the folders below the
// instance's run folder. The launcher's own are in internal/launcher/names.go
// and spec.go, and a test reads that source to keep the two in step.
const (
	managedFlag   = "--managed"
	launchDirFlag = "--launch-dir"
	// holderFolder is the folder of the launch folders under
	// <InstanceRun>/<inst16>/.
	holderFolder = "holder"
	// stemPrefix starts the stem of a holder unit's name, which names the
	// launch folder.
	stemPrefix = "ataniq-m2-"
	// holderUnitSuffix follows the stem in the holder unit's name.
	holderUnitSuffix = "-holder.service"
	// recordFile is the root-written copy of the launch record in the launch
	// folder, and confSuffix ends the name of an instance file. Both are the
	// launcher's (internal/launcher/names.go and parse.go).
	recordFile = "launch.record"
	confSuffix = ".conf"
	// bootIDFile is the current boot's identity below the proc root.
	bootIDFile = "sys/kernel/random/boot_id"
)

// The bounds of what is read.
const (
	// maxInstanceFile is the longest instance file, the launcher's bound.
	maxInstanceFile = 64 << 10
	// maxExecutable is the most bytes of an executable that is hashed.
	maxExecutable = 256 << 20
	// maxBootID bounds the read of the boot identity.
	maxBootID = 128
)

// managedOwner is the user that owns every file and folder the managed mode
// trusts: root, in production. It is a variable only for tests, which replace it
// and put it back, never in parallel (as serve's launcherUID).
var managedOwner uint32 = 0

// The codes of a managed refusal.
const (
	codeManagedTag   = "managed-tag"
	codeManagedUsage = "managed-usage"
	codeLaunchDir    = "launch-dir"
	codeNotReady     = "managed-not-ready"

	codeActivationOff      = "activation-off"
	codeActivationInvalid  = "activation-invalid"
	codeActivationMismatch = "activation-mismatch"
	codeInstanceFile       = "instance-file"
	codeLaunchRecord       = "launch-record"
	codeBindingMismatch    = "binding-mismatch"
	codeExecutable         = "executable"
	codeBuildMismatch      = "build-mismatch"

	// codeStateFolder refuses a state/ folder that is not the holder's own,
	// mode 0700 and empty; codeLaunchHandoff refuses every step of the
	// launcher's handoff: the dumpable flag, the ptrace floor, the ready
	// message and the handoff message.
	codeStateFolder   = "state-folder"
	codeLaunchHandoff = "launch-handoff"

	// codeProjectsFile refuses the launcher's projects file or the line of
	// the launch's project; codeSandboxInputs refuses a role that has no
	// sandbox inputs in this stage, root's inputs file of the role, or a
	// source it names; codeAgentDigest refuses an agent whose file is not
	// its pin; codeHookFolder refuses the launch's hook folder.
	codeProjectsFile  = "projects-file"
	codeSandboxInputs = "sandbox-inputs"
	codeAgentDigest   = "agent-digest"
	codeSkillsDigest  = "skills-digest"
	codeHookFolder    = "hook-folder"

	// codeManagedSetup refuses a step after the handoff and before serving;
	// codeStartRefused ends a start that was refused, with its reason;
	// codeServeEnded ends a released start whose attach and control service
	// ended by itself.
	codeManagedSetup = "managed-setup"
	codeStartRefused = "start-refused"
	codeServeEnded   = "serve-ended"
)

// managedNotReadyText is the reason of the refusal of an empty seam. It is
// one constant so that the dev-local release and the release row find one place
// to change.
const managedNotReadyText = "this build does not start managed leads yet; nothing was started"

// managedTagText is the reason of the refusal of a build with the
// ataniq_canary tag.
const managedTagText = "a build with the tag ataniq_canary never runs managed; nothing was read"

// managedConfig is what the managed command line selects: the launch folder as
// given. It is not yet checked against the host layout.
type managedConfig struct {
	launchDir string
}

// managedDeps are the seams of the managed mode. The zero value is the real
// host. No flag, environment variable or file selects any of them.
type managedDeps struct {
	// Only tests supply an independent launch intent. Neither the signed
	// record nor root's sandbox profile supplies the exact spec digest.
	intent sandboxstart.LaunchIntent
	// refusalFD is the pre-handoff carrier (standard input, or a test pair).
	refusalFD int
	// openWait, when set, is called once after the service's goroutine
	// started and before the open select, with the channel that closes
	// when the service ended. Tests only: it makes the select's tie
	// certain.
	openWait func(serveEnded <-chan struct{})
	// root is the prefix joined to every host-layout path; empty is "/". It
	// never comes from the command line.
	root string
	// activation reads the installed activation record; nil is
	// activation.Load.
	activation func() activation.State
	// boottime reads CLOCK_BOOTTIME in nanoseconds; nil reads the clock.
	boottime func() (uint64, error)

	// dumpable sets the process's dumpable flag; nil is
	// prctl(PR_SET_DUMPABLE). The managed mode calls it once, with false,
	// first of all.
	dumpable func(on bool) error
	// carrier takes the launcher's end of the handoff carrier: a descriptor
	// the caller owns. Nil duplicates descriptor 0 close-on-exec and puts the
	// null device on descriptor 0 at once, so that descriptor 0 never again
	// holds the launcher's socket.
	carrier func() (int, error)
	// handoffWait bounds the wait for the handoff message after the ready;
	// zero is launchhandoff.HandoffTimeout.
	handoffWait time.Duration
	// host is the holder's host-only seam of the start sequence under a read
	// rule; nil is sandboxstart.NewHolderHost.
	host func(managedprovision.Rule) sandboxstart.HolderHost

	// The seams after the release seam (managed_serve_linux.go), which only
	// the dev launch build reaches (devlaunch_linux.go). listen binds
	// start.sock; nil is hookport.ListenManaged. peers reads a start.sock
	// peer's credentials; nil is the kernel. filter installs the holder's
	// filter; nil is hookport.InstallFilter. newServer makes the attach and
	// control service; nil is serve.New. runHolder is the managed half of
	// the start sequence; nil is sandboxstart.RunHolder. refusedWait bounds
	// the serving of a refused start; zero is refusedServeWait.
	listen      func(folder, name string, m hookport.Managed) (net.Listener, error)
	peers       hookport.PeerReader
	filter      func() error
	newServer   func(serve.Config) (managedServer, error)
	runHolder   func(context.Context, sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error)
	refusedWait time.Duration
	// serveTimer is the timer of the wait for the service after the terminal
	// ended; nil is time.After. Tests only.
	serveTimer func(time.Duration) <-chan time.Time
	// waitEnd reads a released start's last frame from the starter; nil is
	// (*sandboxstart.StarterConn).WaitEnd.
	waitEnd func(*sandboxstart.StarterConn) (startwire.End, error)
	// gateStat stats start.sock through the hook folder's descriptor after
	// binding; nil is unix.Fstatat with AT_SYMLINK_NOFOLLOW. Tests only; no
	// flag, variable or file selects it.
	gateStat func(dirfd int, name string, st *unix.Stat_t) error
}

// holderHost is the host of the read rule r, through the seam.
func holderHost(m managedDeps, r managedprovision.Rule) sandboxstart.HolderHost {
	if m.host != nil {
		return m.host(r)
	}
	return sandboxstart.NewHolderHost(r)
}

// managedRule is the root-owned read rule of root's files below the managed
// root ("/" when empty), with the trusted owner.
func managedRule(root string) managedprovision.Rule {
	if root == "" {
		root = "/"
	}
	return managedprovision.Rule{Root: root, Owner: managedOwner}
}

// managedRefusal is the refusal parse makes of a line that carries --managed:
// the tag refusal and the usage refusal.
type managedRefusal struct{ code, reason string }

func (e managedRefusal) Error() string { return e.code + ": " + e.reason }

// managedFault is the refusal of one check of the managed mode.
type managedFault struct{ code, reason string }

// hasManagedToken reports whether an argument before "--" is the managed flag,
// in any form the flag package would read it: --managed, -managed, or either
// followed by "=".
func hasManagedToken(before []string) bool {
	for _, a := range before {
		switch {
		case a == "--managed", a == "-managed", strings.HasPrefix(a, "--managed="), strings.HasPrefix(a, "-managed="):
			return true
		}
	}
	return false
}

// parseManaged reads a command line that carries a managed token. A build
// that never runs managed refuses it at once, before anything else of the line
// is looked at. Otherwise the line must be exactly --managed, --launch-dir and
// the folder, in that order, as the launcher builds it, with nothing after (no
// "--" and agent command either); the folder itself is checked by the place
// rule, not here.
func parseManaged(before []string, dash bool) (managedConfig, error) {
	if !managedBuild {
		return managedConfig{}, managedRefusal{codeManagedTag, managedTagText}
	}
	if dash || len(before) != 3 || before[0] != managedFlag || before[1] != launchDirFlag {
		return managedConfig{}, managedRefusal{codeManagedUsage, "the managed command line is exactly " + managedFlag + " " + launchDirFlag + " DIR, and nothing else"}
	}
	return managedConfig{launchDir: before[2]}, nil
}

// hostJoin joins the root and host-layout paths, as the launcher's hostJoin
// does.
func hostJoin(root string, elems ...string) string {
	return path.Join(append([]string{root}, elems...)...)
}

// lowerHexN reports n lower-case hex digits.
func lowerHexN(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// launchPlace is a launch folder's name parts: the instance (16 lower hex) and
// the stem of its holder unit's name.
type launchPlace struct{ inst16, stem string }

// placeOf checks the launch folder's place in the host layout, reading
// nothing: dir must be root + InstanceRun + "/" + inst16 + "/holder/" + stem,
// the inst16 of 16 lower-case hex digits and the stem "ataniq-m2-" and 32
// lower-case hex digits, so that stem + "-holder.service" parses as a holder
// unit name.
func placeOf(dir, root string, lay hostlayout.Layout) (launchPlace, *managedFault) {
	bad := func(rule string) (launchPlace, *managedFault) {
		return launchPlace{}, &managedFault{codeLaunchDir, rule}
	}
	if !absPlain(dir) || path.Clean(dir) != dir {
		return bad("the launch folder is not an absolute, clean path of plain text")
	}
	rest, ok := strings.CutPrefix(dir, hostJoin(root, lay.InstanceRun)+"/")
	if !ok {
		return bad("the launch folder is not below the instances' run folder of the host layout")
	}
	parts := strings.Split(rest, "/")
	if len(parts) != 3 || parts[1] != holderFolder {
		return bad("the launch folder is not <instance>/" + holderFolder + "/<unit stem> below the instances' run folder")
	}
	inst16, stem := parts[0], parts[2]
	if !lowerHexN(inst16, 16) {
		return bad("the instance folder is not 16 lower-case hex digits")
	}
	stemHex, purpose, err := unitid.ParseName(stem + holderUnitSuffix)
	if err != nil || purpose != unitid.Holder || stem != stemPrefix+stemHex {
		return bad("the launch folder's name is not the stem of a holder unit")
	}
	return launchPlace{inst16: inst16, stem: stem}, nil
}

// say writes the refusal of a fault and returns the exit status.
func (f *managedFault) say(out holderOut) int {
	out.line("refused: %s: %s", f.code, f.reason)
	return exitRefuse
}

func fault(code, format string, args ...any) *managedFault {
	return &managedFault{code, fmt.Sprintf(format, args...)}
}

// runManaged is the managed mode. It returns the exit status, 2, after one
// line on stderr.
func runManaged(m managedConfig, d deps, out holderOut) int {
	refuse := func(bad *managedFault) int {
		// The inherited carrier still belongs to this launch. Report only the
		// closed code, once, without waiting or changing the refusal exit.
		packet := holderwire.PreflightPacket(bad.code)
		_ = unix.Sendmsg(d.managed.refusalFD, packet[:], nil, nil, unix.MSG_DONTWAIT|unix.MSG_NOSIGNAL)
		return bad.say(out)
	}
	if bad := makeNotDumpable(d.managed); bad != nil {
		return refuse(bad)
	}
	lay := hostlayout.Current()
	place, bad := placeOf(m.launchDir, d.managed.root, lay)
	if bad != nil {
		return refuse(bad)
	}
	act, bad := installedActivation(d.managed)
	if bad != nil {
		return refuse(bad)
	}
	inst, bad := readInstanceFile(d.managed.root, lay, place.inst16)
	if bad != nil {
		return refuse(bad)
	}
	rec, bad := readLaunchRecord(d.managed.root, lay, place, inst, d)
	if bad != nil {
		return refuse(bad)
	}
	if bad := bindLaunch(place, rec, act); bad != nil {
		return refuse(bad)
	}
	if bad := checkBuilds(d.managed.root, lay, act.Record.Builds); bad != nil {
		return refuse(bad)
	}
	if bad := checkLeadRole(rec); bad != nil {
		return refuse(bad)
	}
	proj, bad := readProjectsFile(d.managed.root, lay, rec.Key.Project)
	if bad != nil {
		return refuse(bad)
	}
	unit, bad := checkOwnUnit(d.procRoot, lay, place, rec, proj)
	if bad != nil {
		return refuse(bad)
	}
	in, bad := checkSandboxInputs(d.managed, lay, place, rec, act, proj)
	if bad != nil {
		return refuse(bad)
	}
	hookFD, hookPath, bad := openHookFolder(d.managed.root, lay, place)
	if bad != nil {
		return refuse(bad)
	}
	defer unix.Close(hookFD)
	if bad := checkStateFolder(d.managed.root, lay, place); bad != nil {
		return refuse(bad)
	}
	// Every check passed. The seam is empty but in the dev launch build: nothing
	// has been sent to the launcher and no socket exists.
	if managedRelease == nil {
		return refuse(notReady(rec))
	}
	h, bad := takeHandoff(d)
	if bad != nil {
		// Before the carrier was taken (e.g. a ptrace-floor refusal),
		// descriptor zero still reaches the launcher.
		return refuse(bad)
	}
	return serveManaged(managedLaunch{
		root: d.managed.root, lay: lay, place: place, act: act, rec: rec, proj: proj, unit: unit, in: in,
		hookFD: hookFD, hookPath: hookPath,
	}, h, d, out)
}

// notReady is the refusal of an empty seam: the launch in the record's
// own words, and the not-ready text.
func notReady(rec launchrec.Verified) *managedFault {
	intent := rec.LaunchIntent
	if len(intent) > 6 {
		intent = intent[:6]
	}
	return fault(codeNotReady, "launch %s epoch %d intent %s: %s", rec.Role, rec.RoleEpoch, intent, managedNotReadyText)
}

// installedActivation reads the installed managed activation record, through
// internal/activation, and requires it to be valid and to allow a start. The
// holder keeps no Seen: the epoch rule is the home's and the launcher's.
func installedActivation(m managedDeps) (activation.Verified, *managedFault) {
	load := m.activation
	if load == nil {
		load = activation.Load
	}
	st := load()
	word := func() string {
		if st.Reason == nil {
			return "no reason"
		}
		return string(st.Reason.Reason)
	}
	switch st.Status {
	case activation.Valid:
	case activation.Off:
		return activation.Verified{}, fault(codeActivationOff, "no managed activation record is installed (%s)", word())
	default:
		return activation.Verified{}, fault(codeActivationInvalid, "the installed managed activation record is not valid (%s)", word())
	}
	if st.Verified == nil {
		return activation.Verified{}, fault(codeActivationInvalid, "the installed managed activation record is not valid (no record)")
	}
	if err := st.Verified.Record.CheckPhase(activation.OpStart); err != nil {
		return activation.Verified{}, fault(codeActivationMismatch, "the installed record's phase does not allow a start (phase)")
	}
	return *st.Verified, nil
}

// instanceFile is what the holder uses of the launcher's instance file: the
// instance's authority and incarnation, the log, and the home key.
type instanceFile struct {
	authority, incarnation, logID string
	homeKey                       ed25519.PublicKey
}

// instanceKeys are the keys of an instance file, each exactly once: the
// launcher's list (internal/launcher/parse.go), of which the holder uses four.
var instanceKeys = []string{"authority", "incarnation", "log-id", "home-key", "daemon-uid", "daemon-gid", "daemon-cgroup"}

// readInstanceFile reads <LauncherInstances>/<inst16>.conf, the root-owned file
// that pins the home key, the log and the instance for the launcher, with the
// launcher's rules: every folder on the way and the file owned by the trusted
// owner and not group- or other-writable; the file regular, one link, mode
// 0644 or stricter, within 64 KiB; and its form.
func readInstanceFile(root string, lay hostlayout.Layout, inst16 string) (instanceFile, *managedFault) {
	bad := func(rule string) (instanceFile, *managedFault) {
		return instanceFile{}, fault(codeInstanceFile, "the launcher's instance file: %s", rule)
	}
	f, rule := openTrustedFile(root, path.Join(lay.LauncherInstances, inst16+confSuffix))
	if rule != "" {
		return bad(rule)
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return bad("cannot be inspected")
	}
	if rule := judgeInstanceFile(&st, managedOwner); rule != "" {
		return bad(rule)
	}
	b, err := io.ReadAll(io.LimitReader(f, maxInstanceFile+1))
	if err != nil || len(b) > maxInstanceFile {
		return bad("cannot be read within its size bound")
	}
	inst, err := parseInstanceFile(inst16, b)
	if err != nil {
		return bad(err.Error())
	}
	return inst, nil
}

// parseInstanceFile reads the form of an instance file: LF-terminated lines of
// a key, one blank and a value; no CR or NUL; no empty value, no key twice, no
// unknown key; the seven keys once each. The errors name rules, never a value.
func parseInstanceFile(inst16 string, b []byte) (instanceFile, error) {
	var zero instanceFile
	if len(b) == 0 {
		return zero, errors.New("is empty")
	}
	if strings.ContainsAny(string(b), "\r\x00") {
		return zero, errors.New("holds a CR or a NUL")
	}
	s := string(b)
	if !strings.HasSuffix(s, "\n") {
		return zero, errors.New("has a last line without an LF")
	}
	kv := map[string]string{}
	for i, l := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
		key, val, ok := strings.Cut(l, " ")
		if !ok || key == "" {
			return zero, fmt.Errorf("line %d is not a key, one blank and a value", i+1)
		}
		known := false
		for _, k := range instanceKeys {
			known = known || k == key
		}
		if !known {
			return zero, fmt.Errorf("line %d has an unknown key", i+1)
		}
		if _, dup := kv[key]; dup {
			return zero, fmt.Errorf("line %d repeats a key", i+1)
		}
		if val == "" || val[0] == ' ' || val[len(val)-1] == ' ' || strings.Contains(val, "\t") {
			return zero, fmt.Errorf("line %d has an empty value, a leading or trailing blank or a tab", i+1)
		}
		kv[key] = val
	}
	for _, k := range instanceKeys {
		if _, ok := kv[k]; !ok {
			return zero, errors.New("lacks one of the seven keys")
		}
	}
	inst := instanceFile{authority: kv["authority"], incarnation: kv["incarnation"], logID: kv["log-id"]}
	if !lowerHexN(inst.authority, 64) || inst.authority[:16] != inst16 {
		return zero, errors.New("has an authority that is not 64 lower-case hex digits starting with the file's name")
	}
	if !lowerHexN(inst.incarnation, 32) {
		return zero, errors.New("has an incarnation that is not 32 lower-case hex digits")
	}
	if !lowerHexN(inst.logID, 32) {
		return zero, errors.New("has a log-id that is not 32 lower-case hex digits")
	}
	key, _, err := awire.LoadPublicKey(kv["home-key"])
	if err != nil || !strings.HasPrefix(kv["home-key"], "ssh-ed25519 ") {
		return zero, errors.New("has a home-key that is not an ssh-ed25519 public key")
	}
	inst.homeKey = key
	// The three daemon fields are checked as the launcher checks them
	// (internal/launcher/parse.go): the holder does not use them, but a file
	// the launcher refuses is not an instance file.
	uid, ok := parseInstanceID(kv["daemon-uid"])
	if !ok {
		return zero, errors.New("has a daemon-uid that is not a canonical id from 1 to 2147483647 outside 61184 to 65519")
	}
	gid, ok := parseInstanceID(kv["daemon-gid"])
	if !ok {
		return zero, errors.New("has a daemon-gid that is not a canonical id from 1 to 2147483647 outside 61184 to 65519")
	}
	if _, err := holderwire.EncodeEnrolledPeer(holderwire.EnrolledPeer{Version: 1, UID: uid, GID: gid, Cgroup: kv["daemon-cgroup"]}); err != nil {
		return zero, errors.New("has a daemon-cgroup that is not the cgroup of a daemon unit")
	}
	return inst, nil
}

// The id bounds of the launcher's parseID (internal/launcher/names.go).
const (
	maxInstanceID     = 1<<31 - 1
	dynamicInstanceLo = 61184
	dynamicInstanceHi = 65519
)

// parseInstanceID reads a canonical decimal id of an instance file: no sign,
// no leading zero, at most ten digits, from 1 to 2147483647 and outside the
// dynamic range 61184 to 65519. It is the launcher's parseID.
func parseInstanceID(s string) (uint32, bool) {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	var n uint64
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + uint64(s[i]-'0')
	}
	if n < 1 || n > maxInstanceID || (n >= dynamicInstanceLo && n <= dynamicInstanceHi) {
		return 0, false
	}
	return uint32(n), true
}

// readLaunchRecord reads the root-written copy of the launch record in the
// launch folder and verifies it with the launcher's start check against the
// instance file's home key, log and instance, this boot and the boot clock. The
// launch folder is reached only by the trust walk from the root, by the layout
// and the checked place, never by the path given on the command line.
func readLaunchRecord(root string, lay hostlayout.Layout, place launchPlace, inst instanceFile, d deps) (launchrec.Verified, *managedFault) {
	dfd, rule := openLaunchFolder(root, lay, place)
	if rule != "" {
		return launchrec.Verified{}, fault(codeLaunchRecord, "the launch folder or its record copy: %s", rule)
	}
	line, rule := readLaunchCopy(dfd, recordFile, launchrec.MaxRecordBytes+1)
	unix.Close(dfd)
	if rule != "" {
		return launchrec.Verified{}, fault(codeLaunchRecord, "the launch folder or its record copy: %s", rule)
	}
	bootID, err := readBootID(d.procRoot)
	if err != nil {
		return launchrec.Verified{}, fault(codeLaunchRecord, "the boot identity cannot be read")
	}
	boottime := d.managed.boottime
	if boottime == nil {
		boottime = bootNanoseconds
	}
	now, err := boottime()
	if err != nil {
		return launchrec.Verified{}, fault(codeLaunchRecord, "the boot clock cannot be read")
	}
	v, err := launchrec.VerifyForStart(line, launchrec.Expect{
		HomeKey: inst.homeKey, LogID: inst.logID, Authority: inst.authority, Incarnation: inst.incarnation, BootID: bootID,
	}, now)
	if err != nil {
		reason := string(launchrec.ReasonMalformed)
		var le *launchrec.Error
		if errors.As(err, &le) {
			reason = string(le.Reason)
		}
		return launchrec.Verified{}, fault(codeLaunchRecord, "%s: the record fails the launcher's start check", reason)
	}
	return v, nil
}

// openLaunchFolder opens the launch folder through the trust walk from the
// root, by the layout and the checked place (never by the argument string): every
// folder from the root to the launch folder's parent is owned by the trusted
// owner and not writable by group or others, and no step is a link. The launch
// folder itself is judged by its own rule. It returns the descriptor of the
// folder (the caller closes it), or the rule it broke (never a path or a name).
func openLaunchFolder(root string, lay hostlayout.Layout, place launchPlace) (int, string) {
	pfd, last, rule := walkTrusted(root, path.Join(lay.InstanceRun, place.inst16, holderFolder, place.stem))
	if rule != "" {
		return -1, rule
	}
	dfd, err := unix.Openat(pfd, last, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		rule := "the launch folder cannot be opened as a folder"
		if isLink(pfd, last, err) {
			rule = "the launch folder is a symbolic link"
		}
		unix.Close(pfd)
		return -1, rule
	}
	unix.Close(pfd)
	var st unix.Stat_t
	if err := unix.Fstat(dfd, &st); err != nil {
		unix.Close(dfd)
		return -1, "the launch folder cannot be inspected"
	}
	if rule := judgeLaunchFolder(&st, managedOwner); rule != "" {
		unix.Close(dfd)
		return -1, rule
	}
	return dfd, ""
}

// readLaunchCopy reads a single bounded, root-written file in the verified
// launch folder. Both the signed record and the approved definition use the
// same owner, group, mode, link and descriptor checks.
func readLaunchCopy(dfd int, name string, limit int64) ([]byte, string) {
	fd, err := unix.Openat(dfd, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "the record copy cannot be opened (missing, or a link)"
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, "the record copy cannot be inspected"
	}
	if rule := judgeLaunchCopy(&st, managedOwner, uint32(os.Getegid()), limit); rule != "" {
		return nil, rule
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, "the record copy cannot be read within its size bound"
	}
	return b, ""
}

// readBootID reads the current boot's identity below procRoot ("/proc" when
// empty), without its final LF.
func readBootID(procRoot string) (string, error) {
	if procRoot == "" {
		procRoot = "/proc"
	}
	fd, err := unix.Open(path.Join(procRoot, bootIDFile), unix.O_RDONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return "", err
	}
	f := os.NewFile(uintptr(fd), "boot_id")
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxBootID+1))
	if err != nil || len(b) > maxBootID {
		return "", errors.New("unreadable")
	}
	return strings.TrimSuffix(string(b), "\n"), nil
}

// bootNanoseconds is CLOCK_BOOTTIME in nanoseconds, the clock the record's
// start window is in.
func bootNanoseconds() (uint64, error) {
	var ts unix.Timespec
	if err := unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts); err != nil {
		return 0, err
	}
	return uint64(ts.Sec)*1_000_000_000 + uint64(ts.Nsec), nil
}

// bindLaunch holds the launch folder, the verified record and the installed
// activation record to one another: the folder's stem is the record's holder
// unit and its instance the first 16 hex of the holder's authority; the
// installed record covers the record's instance and its home and project; and
// the record's activation_digest is the installed record's digest.
func bindLaunch(place launchPlace, rec launchrec.Verified, act activation.Verified) *managedFault {
	unitHex, purpose, err := unitid.ParseName(rec.HolderUnit)
	// VerifyForStart has already required the authority to equal the instance
	// file's 64 hex digits; the length guard only keeps the slice from panicking
	// if that ever changes.
	if err != nil || purpose != unitid.Holder || place.stem != stemPrefix+unitHex || len(rec.Holder.Authority) < 16 || place.inst16 != rec.Holder.Authority[:16] {
		return fault(codeBindingMismatch, "the launch folder is not the one the verified record names")
	}
	if err := act.Record.CheckInstance(rec.Holder.Authority, rec.Holder.Incarnation); err != nil {
		return fault(codeActivationMismatch, "the installed record is for another instance (instance)")
	}
	if err := act.Record.CheckScope(rec.Key.Home, rec.Key.Project); err != nil {
		return fault(codeActivationMismatch, "the installed record does not list the launch's home and project (scope)")
	}
	if rec.ActivationDigest != act.Digest {
		return fault(codeActivationMismatch, "the launch record's binding is not to the installed record (activation_digest)")
	}
	return nil
}

// checkBuilds hashes the probe and the hook executable the sandbox will use,
// from the layout's library folder, and compares them with the record's builds,
// the probe first.
func checkBuilds(root string, lay hostlayout.Layout, builds activation.Builds) *managedFault {
	for _, e := range []struct {
		exe  activation.Executable
		name string
		what string
	}{
		{activation.ExeProbe, lay.ProbeExe, "the probe executable"},
		{activation.ExeHook, lay.HookExe, "the hook executable"},
	} {
		sum, rule := hashExecutable(root, path.Join(lay.LibDir, e.name))
		if rule != "" {
			return fault(codeExecutable, "%s: %s", e.what, rule)
		}
		if err := builds.Check(e.exe, sum); err != nil {
			return fault(codeBuildMismatch, "%s does not hash to the record's build", e.what)
		}
	}
	return nil
}

// checkLeadRole is step 7: stage 1 starts leads only, so only a project's lead
// has sandbox inputs (N7 4.1). A coordinator record is refused here, before
// any inputs file is looked for.
func checkLeadRole(rec launchrec.Verified) *managedFault {
	if k, err := unitid.ClassifyRole(rec.Role); err != nil || k != unitid.RoleLead {
		return fault(codeSandboxInputs, "only a project's lead has sandbox inputs in this stage, and the launch's role is not a lead")
	}
	return nil
}

// The holder's own cgroup below the proc root, and the bound of its read.
const (
	cgroupFile   = "self/cgroup"
	maxOwnCgroup = 4 << 10
)

// ownUnit is the holder's own unit as its cgroup shows it, and the workload's
// peer that it gives: the workload unit's cgroup beside its own, in the
// instance's slice, with the project's workload user and group.
type ownUnit struct {
	cgroup, slice string
	peer          hookport.Managed
}

// checkOwnUnit is step 9: <procRoot>/self/cgroup (one "0::" line, at most 4
// KiB) names a cgroup whose last element is the verified record's holder unit
// and whose parent element is the instance's slice of the layout. The
// workload's cgroup is that parent joined with the record's workload unit (N7
// 2.6 step 3), and the hook port's managed peer of it must validate. A fault
// is binding-mismatch, a reason of its own.
func checkOwnUnit(procRoot string, lay hostlayout.Layout, place launchPlace, rec launchrec.Verified, p projectLine) (ownUnit, *managedFault) {
	bad := func(rule string) (ownUnit, *managedFault) {
		return ownUnit{}, fault(codeBindingMismatch, "the holder's own unit: %s", rule)
	}
	if procRoot == "" {
		procRoot = "/proc"
	}
	fd, err := unix.Open(path.Join(procRoot, cgroupFile), unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return bad("its cgroup cannot be read")
	}
	f := os.NewFile(uintptr(fd), "cgroup")
	b, err := io.ReadAll(io.LimitReader(f, maxOwnCgroup+1))
	f.Close()
	if err != nil || len(b) > maxOwnCgroup {
		return bad("its cgroup cannot be read within its bound")
	}
	line, ok := strings.CutSuffix(string(b), "\n")
	cg, unified := strings.CutPrefix(line, "0::")
	if !ok || !unified || strings.ContainsAny(line, "\n\x00") {
		return bad("its cgroup is not one line of the unified hierarchy")
	}
	slice, err := lay.Slice(place.inst16)
	if err != nil || !path.IsAbs(cg) || path.Clean(cg) != cg || cg == "/" {
		return bad("its cgroup is not an absolute, clean path")
	}
	parent := path.Dir(cg)
	if path.Base(cg) != rec.HolderUnit || path.Base(parent) != slice {
		return bad("the holder does not run in the record's holder unit in the instance's slice")
	}
	u := ownUnit{cgroup: cg, slice: slice, peer: hookport.Managed{UID: p.workloadUID, GID: p.workloadGID, Unit: path.Join(parent, rec.WorkloadUnit)}}
	if u.peer.Validate() != nil {
		return bad("the workload unit beside it is not a peer the hook port admits")
	}
	return u, nil
}

// rootInputs is root's sandbox inputs of the launch, as the holder judged them
// before the handoff: the layout path, the read rule, the judged inputs and
// the host-only seam under that rule.
type rootInputs struct {
	path string
	rule managedprovision.Rule
	mi   sandboxstart.ManagedInputs
	host sandboxstart.HolderHost
}

// checkSandboxInputs is step 10. The path is the layout's folder of sandbox
// inputs and the record's role (managedprovision.PathFor): never a flag, never
// the starter's word (N7 4.1, "One active path"). The file is read by the
// root-owned rule; its workspace must be the projects file's; the start
// sequence's judge must take it for the record's tuple; its digest must be
// the definition in the approved card bound by the signed record. The agent
// and every root-owned source it names must pass the holder's host checks. When the
// installed activation record lists profile digests, the file's must be one of
// them (N7 4.1, the agent pin). No content, path or value of the file is in a
// refusal.
func checkSandboxInputs(m managedDeps, lay hostlayout.Layout, place launchPlace, rec launchrec.Verified, act activation.Verified, p projectLine) (rootInputs, *managedFault) {
	bad := func(code, rule string) (rootInputs, *managedFault) {
		return rootInputs{}, fault(code, "root's sandbox inputs of the role: %s", rule)
	}
	role, err := leadrole.Parse(rec.Role)
	if err != nil {
		return bad(codeSandboxInputs, "the record's role has no inputs path")
	}
	in := rootInputs{rule: managedRule(m.root)}
	if in.path, err = managedprovision.PathFor(lay.SandboxInputs, role); err != nil {
		return bad(codeSandboxInputs, "the record's role has no inputs path")
	}
	file, raw, err := managedprovision.Read(in.rule, in.path)
	switch {
	case errors.Is(err, managedprovision.ErrRule):
		return bad(codeSandboxInputs, "the file breaks the root-owned read rule (owner, mode, type, links, size, or a link or a loose folder on its way)")
	case errors.Is(err, managedprovision.ErrKey):
		return bad(codeSandboxInputs, "the file names another project than its path")
	case err != nil:
		return bad(codeSandboxInputs, "the file is not a managed inputs file of a lead")
	case file.Workspace != p.workspace:
		return bad(codeSandboxInputs, "the file's workspace is not the launcher's projects file's")
	}
	if in.mi, err = sandboxstart.JudgeManaged(file, raw, rec.Tuple()); err != nil {
		return bad(codeSandboxInputs, "the start sequence's judge refuses the file for the launch")
	}
	// JudgeManaged hashes raw with managedprovision.Digest, the planner's
	// function. All subsequent skill checks use the file decoded from raw.
	if !approvedInputs(m.root, lay, place, rec, in.mi.SHA256) {
		return bad(codeSandboxInputs, "the approved definition cannot be verified")
	}
	if err := sandboxstart.VerifySkills(in.rule, in.mi.Inputs, file.Skills, hostlayout.Mode == "devlaunch"); err != nil {
		return bad(codeSkillsDigest, "skills or instructions do not match their pins")
	}
	in.host = holderHost(m, in.rule)
	if _, err := in.host.CheckSources(in.mi.Inputs, in.mi.AgentHostPath, in.mi.AgentSHA256); err != nil {
		if errors.Is(err, sandboxstart.ErrAgentDigest) {
			return bad(codeAgentDigest, "the agent's file does not hash to the file's pin")
		}
		return bad(codeSandboxInputs, "a source or an executable it names breaks the root-owned rule or its digest")
	}
	if pins := act.Record.ProfileDigests; len(pins) > 0 && !slices.Contains(pins, file.ProfileDigest) {
		return bad(codeAgentDigest, "the file's profile digest is not one the installed activation record lists")
	}
	return in, nil
}

// approvedInputs authenticates the launcher's copy with the verified record
// and compares it to this read of root's inputs. No card or file content is
// returned in a refusal.
func approvedInputs(root string, lay hostlayout.Layout, place launchPlace, rec launchrec.Verified, actual string) bool {
	if rec.Decision == nil {
		return false
	}
	dfd, rule := openLaunchFolder(root, lay, place)
	if rule != "" {
		return false
	}
	defer unix.Close(dfd)
	approval, rule := readLaunchCopy(dfd, definition.FileName, definition.MaxSize)
	if rule != "" {
		return false
	}
	digest, err := definition.Verify(approval, rec.Decision.CardSHA256)
	return err == nil && digest == actual
}

// hooksFolder is the folder of the hook folders below the instance's run
// folder, beside holderFolder (internal/launcher/names.go).
const hooksFolder = "hook"

// openHookFolder is step 11: <InstanceRun>/<inst16>/hook/<stem>, reached by
// the trust walk from the root (every folder to hook/ owned by the trusted
// owner, not writable by group or others, no link), and the folder itself
// opened O_PATH|O_DIRECTORY|O_NOFOLLOW: owned by this process's user, mode
// exactly 02750, and empty. Its group is the hook port's check, made when it
// binds. It returns the folder's descriptor, which the caller keeps and
// closes, and its path below the root.
func openHookFolder(root string, lay hostlayout.Layout, place launchPlace) (int, string, *managedFault) {
	bad := func(rule string) (int, string, *managedFault) {
		return -1, "", fault(codeHookFolder, "the launch's hook folder: %s", rule)
	}
	rel := path.Join(lay.InstanceRun, place.inst16, hooksFolder, place.stem)
	pfd, last, rule := walkTrusted(root, rel)
	if rule != "" {
		return bad(rule)
	}
	fd, err := unix.Openat(pfd, last, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		rule := "cannot be opened as a folder (missing, or not a folder)"
		if isLink(pfd, last, err) {
			rule = "is a symbolic link"
		}
		unix.Close(pfd)
		return bad(rule)
	}
	unix.Close(pfd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return bad("cannot be inspected")
	}
	if rule := judgeHookFolder(&st, uint32(os.Geteuid())); rule != "" {
		unix.Close(fd)
		return bad(rule)
	}
	rd, err := unix.Openat(fd, ".", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Close(fd)
		return bad("cannot be listed")
	}
	empty, err := folderEmpty(rd)
	unix.Close(rd)
	if err != nil || !empty {
		unix.Close(fd)
		return bad("is not empty (no socket may be in it before the holder binds)")
	}
	return fd, hostJoin(root, rel), nil
}

// judgeHookFolder is the rule of the hook folder: a folder of the holder's
// user, mode exactly 02750.
func judgeHookFolder(st *unix.Stat_t, uid uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return "is not a folder"
	case st.Uid != uid:
		return "is not the holder's own"
	case st.Mode&0o7777 != 0o2750:
		return "is not of mode 02750"
	}
	return ""
}

// stateFolderName is the holder's state folder in the launch folder, which the
// launcher makes at start-holder, beside ctl/ (internal/launcher/names.go).
const stateFolderName = "state"

// checkStateFolder checks the state folder (N7 6, rule 2): state in the launch
// folder, opened from the trust-walked descriptor of the launch folder without
// following a link, must be a folder of this process's user and group, mode
// exactly 0700, and empty. A planted file, lock, folder or link is a refusal,
// not an input. It reads only, and writes nothing.
func checkStateFolder(root string, lay hostlayout.Layout, place launchPlace) *managedFault {
	bad := func(rule string) *managedFault {
		return fault(codeStateFolder, "the state folder: %s", rule)
	}
	dfd, rule := openLaunchFolder(root, lay, place)
	if rule != "" {
		return bad("its launch folder: " + rule)
	}
	fd, err := unix.Openat(dfd, stateFolderName, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		rule := "cannot be opened as a folder (missing, or not a folder)"
		if isLink(dfd, stateFolderName, err) {
			rule = "is a symbolic link"
		}
		unix.Close(dfd)
		return bad(rule)
	}
	unix.Close(dfd)
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return bad("cannot be inspected")
	}
	if rule := judgeStateFolder(&st, uint32(os.Geteuid()), uint32(os.Getegid())); rule != "" {
		return bad(rule)
	}
	if empty, err := folderEmpty(fd); err != nil || !empty {
		return bad("is not empty (it may hold nothing when the holder starts)")
	}
	return nil
}

// judgeStateFolder is the rule of the state folder: a folder of the holder's
// user and group, mode exactly 0700.
func judgeStateFolder(st *unix.Stat_t, uid, gid uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return "is not a folder"
	case st.Uid != uid || st.Gid != gid:
		return "is not the holder's own, in its own group"
	case st.Mode&0o7777 != 0o700:
		return "is not of mode 0700"
	}
	return ""
}

// folderEmpty reports whether the folder open at fd (for reading) holds no
// entry but "." and "..".
func folderEmpty(fd int) (bool, error) {
	buf := make([]byte, 4096)
	for {
		n, err := unix.Getdents(fd, buf)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, err
		}
		if n == 0 {
			return true, nil
		}
		if _, _, names := unix.ParseDirent(buf[:n], -1, nil); len(names) > 0 {
			return false, nil
		}
	}
}

// hashExecutable opens an executable of the trust root, checks its rules and
// returns its SHA-256, in lower hex, read through the descriptor. The rule text
// of a fault is returned in place of the hash.
func hashExecutable(root, abs string) (sum, rule string) {
	f, rule := openTrustedFile(root, abs)
	if rule != "" {
		return "", rule
	}
	defer f.Close()
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return "", "cannot be inspected"
	}
	if rule := judgeExecutable(&st, managedOwner); rule != "" {
		return "", rule
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxExecutable+1))
	if err != nil || n > maxExecutable {
		return "", "cannot be read within its size bound"
	}
	return hex.EncodeToString(h.Sum(nil)), ""
}

// walkTrusted walks the clean absolute path abs of the host layout, below root
// ("/" when empty), component by component from a descriptor of the root, every
// step opened from the step before with O_NOFOLLOW: the root and every folder on
// the way but the last component must be owned by the trusted owner and not
// writable by group or others. Folders are opened with O_PATH, so each needs
// search permission only. It returns the descriptor of the last folder (the
// caller closes it), the last component, which the caller opens and judges, or
// the rule it broke (never a path); on a rule the descriptor is -1.
func walkTrusted(root, abs string) (int, string, string) {
	if root == "" {
		root = "/"
	}
	if !strings.HasPrefix(abs, "/") || path.Clean(abs) != abs || abs == "/" {
		return -1, "", "has no clean place in the host layout"
	}
	const folderFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	fd, err := unix.Open(root, folderFlags, 0)
	if err != nil {
		return -1, "", "cannot be reached: the root folder cannot be opened"
	}
	if rule := folderRule(fd); rule != "" {
		unix.Close(fd)
		return -1, "", "cannot be reached: the root folder " + rule
	}
	comps := strings.Split(abs[1:], "/")
	for _, c := range comps[:len(comps)-1] {
		next, err := unix.Openat(fd, c, folderFlags, 0)
		if err != nil {
			rule := "cannot be opened"
			switch {
			case errors.Is(err, unix.ENOENT):
				rule = "does not exist"
			case isLink(fd, c, err):
				rule = "is, or lies below, a symbolic link"
			case errors.Is(err, unix.ENOTDIR):
				rule = "lies below something that is not a folder"
			}
			unix.Close(fd)
			return -1, "", rule
		}
		unix.Close(fd)
		fd = next
		if rule := folderRule(fd); rule != "" {
			unix.Close(fd)
			return -1, "", "cannot be reached: a folder on its way " + rule
		}
	}
	return fd, comps[len(comps)-1], ""
}

// isLink reports whether an open of name below dirfd failed because the entry is
// a symbolic link: with O_PATH, O_DIRECTORY and O_NOFOLLOW a link fails with
// ENOTDIR, as a file does, so the entry is looked at without following it.
func isLink(dirfd int, name string, err error) bool {
	if errors.Is(err, unix.ELOOP) {
		return true
	}
	if !errors.Is(err, unix.ENOTDIR) {
		return false
	}
	var st unix.Stat_t
	return unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW) == nil && st.Mode&unix.S_IFMT == unix.S_IFLNK
}

// openTrustedFile opens the file abs, a clean absolute path of the host layout,
// below root through walkTrusted, with O_NOFOLLOW on the last component. It
// returns the opened file, which the caller judges, or the rule it broke (never
// a path).
func openTrustedFile(root, abs string) (*os.File, string) {
	dirfd, last, rule := walkTrusted(root, abs)
	if rule != "" {
		return nil, rule
	}
	fd, err := unix.Openat(dirfd, last, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	unix.Close(dirfd)
	if err != nil {
		switch {
		case errors.Is(err, unix.ENOENT):
			return nil, "does not exist"
		case errors.Is(err, unix.ELOOP):
			return nil, "is, or lies below, a symbolic link"
		case errors.Is(err, unix.ENOTDIR):
			return nil, "lies below something that is not a folder"
		}
		return nil, "cannot be opened"
	}
	return os.NewFile(uintptr(fd), "trusted"), ""
}

// folderRule judges one folder on the way to a trusted file: owned by the
// trusted owner and not writable by group or others. It returns the broken
// rule, or "".
func folderRule(fd int) string {
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil {
		return "cannot be inspected"
	}
	return judgeFolder(&st, managedOwner)
}

// The judges below take the result of an fstat and the owner (and group) the
// file must have, and return the rule it breaks, or "". They read nothing, so
// a test can give them any owner.

func judgeFolder(st *unix.Stat_t, owner uint32) string {
	switch {
	case st.Uid != owner:
		return "is not owned by the trusted owner"
	case st.Mode&0o022 != 0:
		return "can be written by its group or others"
	}
	return ""
}

// judgeInstanceFile is the launcher's rule for its instance file: a regular
// file of the trusted owner, one link, mode 0644 or stricter with no setuid,
// setgid or sticky bit, within 64 KiB.
func judgeInstanceFile(st *unix.Stat_t, owner uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "is not a regular file"
	case st.Uid != owner:
		return "is not owned by the trusted owner"
	case st.Nlink != 1:
		return "has more than one link"
	case st.Mode&0o7777&^0o644 != 0:
		return "has a mode looser than 0644, or a setuid, setgid or sticky bit"
	case st.Size > maxInstanceFile:
		return "is over its size bound"
	}
	return ""
}

// judgeLaunchFolder is the rule of serve's judgeLaunchDir: a folder of the
// trusted owner that neither its group nor others can write.
func judgeLaunchFolder(st *unix.Stat_t, owner uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFDIR:
		return "the launch folder is not a folder"
	case st.Uid != owner:
		return "the launch folder is not owned by the trusted owner"
	case st.Mode&0o022 != 0:
		return "the launch folder can be written by its group or others"
	}
	return ""
}

// judgeLaunchCopy is the rule for launch.record: a regular file of the trusted
// owner, in the holder's own group, mode exactly 0440, one link, at most one
// record and its LF.
func judgeLaunchCopy(st *unix.Stat_t, owner, group uint32, limit int64) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "the record copy is not a regular file"
	case st.Uid != owner:
		return "the record copy is not owned by the trusted owner"
	case st.Gid != group:
		return "the record copy is not in the holder's group"
	case st.Mode&0o7777 != 0o440:
		return "the record copy's mode is not 0440"
	case st.Nlink != 1:
		return "the record copy has more than one link"
	case st.Size < 1 || st.Size > limit:
		return "the record copy is empty or over its size bound"
	}
	return ""
}

// judgeExecutable is the rule for an executable that is hashed: a regular file
// of the trusted owner that neither its group nor others can write, with no
// setuid or setgid bit, within its size bound.
func judgeExecutable(st *unix.Stat_t, owner uint32) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFREG:
		return "is not a regular file"
	case st.Uid != owner:
		return "is not owned by the trusted owner"
	case st.Mode&0o022 != 0:
		return "can be written by its group or others"
	case st.Mode&(unix.S_ISUID|unix.S_ISGID) != 0:
		return "has a setuid or setgid bit"
	case st.Size > maxExecutable:
		return "is over its size bound"
	}
	return ""
}
