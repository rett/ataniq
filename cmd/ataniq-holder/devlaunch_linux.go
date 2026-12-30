//go:build linux && ataniq_devlaunch

package main

// This file is the dev launch build's own part of the holder, never the
// untagged build's: the start check (devStart), and the dev-local release and
// the dev open rule of start.sock (devManagedRelease and devProofOpens), the
// values of the two seams of managed_serve_linux.go in this build, which init
// fills: the one assignment of either seam in the command. The release is
// deleted with the G-12 rows (dev 3.2, 6.2), once the signed go releases a
// managed start.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// devLaunchStamp is the two facts this build puts on the state file and on
// every event line: that it is a dev launch build, and the digest of the waiver
// the launch runs under, which is the activation record's digest the checks
// before the release seam bound to the launch record. It is the one source of
// either fact; the untagged build's (devlaunch_off_linux.go) is the zero stamp.
func devLaunchStamp(act activation.Verified) eventlog.Stamp {
	return eventlog.Stamp{DevLaunchMode: true, WaiverSHA256: act.Digest}
}

// managedUsage is the help's paragraph of the managed command line in the dev
// launch build.
func managedUsage() string {
	return `--managed --launch-dir DIR is the command line the root launcher builds for a
holder unit, and nothing else may go with it. This is the dev launch build, for
the scratch machine only: the line is checked as a release build checks it,
then the holder takes the launcher's handoff, serves the attach and control
service and, once the daemon is proven, runs the managed half of the start
sequence. A start is released only by the dev-local release, under the dev
waiver. A refused start ends in start-refused, exit 2; a released one runs until
its terminal ends or a stop signal comes.
`
}

// devOwnExe reads the path of the running executable. Only tests replace it.
var devOwnExe = func() (string, error) { return os.Readlink("/proc/self/exe") }

// devStart is the start check of a dev launch build, run by entry before the
// command line is parsed. It writes the mark line to diag on every invocation,
// --version and --help included. Then, in this order, and stopping at the
// first refusal:
//
//  1. the executable's own path is read, and must be absolute and clean;
//  2. no production marker is present under hostRoot, and the executable does
//     not lie under the production folder (hostlayout.CheckHost);
//  3. the executable is a dev executable in the dev folder
//     (hostlayout.CheckSelf; --version is exempt from this rule only);
//  4. its name is the holder's (hostlayout.Current().HolderExe).
//
// On a refusal it writes the refusal's text, whose parts are fixed codes, fixed
// marker names and fixed details, as one more line to diag and returns it. It
// opens nothing else and starts nothing.
//
// Not here, on purpose: the sunset and the machine. The activation reader
// checks both at each read, and the managed holder reads the waiver at its
// check 2 and again at the release.
func devStart(hostRoot string, args []string, diag io.Writer) error {
	fmt.Fprintln(diag, hostlayout.StartLine())
	op := ""
	if len(args) > 0 {
		op = args[0]
	}
	err := devCheck(hostRoot, op)
	if err != nil {
		fmt.Fprintln(diag, err)
	}
	return err
}

func devCheck(hostRoot, op string) error {
	exe, err := devOwnExe()
	if err != nil {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "unreadable"}
	}
	if !path.IsAbs(exe) || path.Clean(exe) != exe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not absolute and clean"}
	}
	if err := hostlayout.CheckHost(os.DirFS(hostRoot), exe); err != nil {
		return err
	}
	if err := hostlayout.CheckSelf(exe, op); err != nil {
		return err
	}
	if path.Base(exe) != hostlayout.Current().HolderExe {
		return &hostlayout.Refusal{Code: hostlayout.CodeOutsideTrustRoot, Marker: "own-path", Detail: "not the holder executable"}
	}
	return nil
}

// init composes the dev launch build's managed start: the dev-local release
// and the dev open rule of start.sock fill the two seams, so that runManaged
// goes on past its step 13 in this build. The untagged and canary builds fill
// neither.
func init() {
	managedRelease = devManagedRelease
	proofOpensStart = devProofOpens
}

// The checks of the dev waiver this file reads, as the dev profile lists them
// (knownChecks in internal/activation/profile_devlaunch.go).
const (
	devCheckAssertion10 = "assertion-10"
	devCheckG12Go       = "g12-go"
	devCheckPK4Client   = "pk4-client"
)

// devJudgedRecheck bounds the release's own ask of the written judged answer.
// The sequence has already waited for it (its served limit) before it asks
// the release, so this is a recheck, not a second wait.
const devJudgedRecheck = 5 * time.Second

// devEventLog is what the release uses of the event log; *eventlog.Log has it.
type devEventLog interface {
	Append(eventlog.Kind, eventlog.EventName, eventlog.Fields) error
}

// devRelease is the dev-local release (dev 3.2, N7 2.6 step 7): the release
// seam's value in the dev launch build. The sequence asks it once, after its
// judgement passed, the holder's judged answer was served and start.sock is
// gone; Release then, in this order, the first refusal winning:
//
//  1. refuses a done context;
//  2. asks the written judged answer again, bounded by recheck, and reads or
//     writes nothing before it returned nil;
//  3. checks the report and the request again: results, exactly one result of
//     assertion 10, nothing failed and no unknown status, not checked only for
//     the provider's assertion 4 and for 10, a not-checked 10 only with the
//     dev excuse's text and no other text;
//  4. refuses a production marker under the host root (hostlayout.CheckHost),
//     one that appeared since the start check included;
//  5. reads the waiver again through the loader: valid, the same digest as
//     the bound record and the launch record's, a phase that allows a start,
//     g12-go listed, and assertion-10 listed when 10 was excused (the reader
//     refuses an expired waiver, the sunset, another machine and the pins);
//  6. refuses a context that is done by now;
//  7. writes the event line dev-local-release with the waiver's digest, and
//     releases only when it was written.
//
// A refusal names the check, never a value it read. It holds no lock across a
// wait, starts nothing, touches no socket and writes no frame: the sequence
// writes the one frame after a nil.
type devRelease struct {
	capture  startRefusal
	rec      launchrec.Verified
	act      activation.Verified
	hostRoot string
	load     func() activation.State
	log      devEventLog
	judged   func(context.Context) error
	recheck  time.Duration
}

var _ sandboxstart.Releaser = (*devRelease)(nil)

// devManagedRelease is the release seam's value in the dev launch build. It
// gives no value (so the command answers managed-not-ready before the session)
// for a context without an event log or a judged answer, an activation record
// that is not the launch record's, or a waiver that does not list g12-go.
func devManagedRelease(rc releaseContext) sandboxstart.Releaser {
	if rc.Log == nil || rc.JudgedServed == nil || rc.Activation.Digest != rc.Record.ActivationDigest ||
		!slices.Contains(rc.Activation.Record.Waiver.AbsentChecks, devCheckG12Go) {
		return nil
	}
	load := rc.Load
	if load == nil {
		load = activation.Load
	}
	return &devRelease{capture: rc.capture, rec: rc.Record, act: rc.Activation, hostRoot: rc.HostRoot, load: load, log: rc.Log,
		judged: rc.JudgedServed, recheck: devJudgedRecheck}
}

// devProofOpens is the open rule of start.sock in the dev launch build: the
// daemon's proof alone opens it only while the waiver lists pk4-client (N7
// 2.6 step 2) and the launch has no spec expectation.
func devProofOpens(v activation.Verified) bool {
	return slices.Contains(v.Record.Waiver.AbsentChecks, devCheckPK4Client)
}

// WaivesLaunchSpec rechecks the dev exception against the launch and
// activation held by the release, independently of the start link.
func (d *devRelease) WaivesLaunchSpec(b wire.LaunchBinding) bool {
	return d != nil && launchBinding(d.rec) == b && d.act.Digest == d.rec.ActivationDigest && devProofOpens(d.act)
}

// devRefused is a refusal of the dev-local release: the check, in fixed words.
func devRefused(check string) error { return errors.New("dev-local release refused: " + check) }

func (d *devRelease) Release(ctx context.Context, req sandboxstart.ReleaseRequest) error {
	if ctx.Err() != nil {
		return devRefused("the start was cancelled")
	}
	jctx, cancel := context.WithTimeout(ctx, d.recheck)
	err := d.judged(jctx)
	cancel()
	if err != nil {
		return devRefused("the holder's judged answer was not served")
	}
	excused, err := devCheckReport(req)
	if err != nil {
		return err
	}
	exe, err := devOwnExe()
	if err != nil {
		return devRefused("the holder's own path cannot be read")
	}
	if hostlayout.CheckHost(os.DirFS(d.hostRoot), exe) != nil {
		return devRefused("the host carries a production marker, or the holder lies under the production folder")
	}
	st := d.load()
	if st.Status != activation.Valid || st.Verified == nil {
		return devRefused("the waiver read again is not valid")
	}
	v := st.Verified
	switch {
	case v.Digest != d.act.Digest || v.Digest != d.rec.ActivationDigest:
		return devRefused("the waiver read again is not the launch's")
	case v.Record.CheckPhase(activation.OpStart) != nil:
		return devRefused("the waiver's phase does not allow a start")
	case !slices.Contains(v.Record.Waiver.AbsentChecks, devCheckG12Go):
		return devRefused("the waiver does not list " + devCheckG12Go)
	case excused && !slices.Contains(v.Record.Waiver.AbsentChecks, devCheckAssertion10):
		return devRefused("assertion 10 was excused and the waiver does not list " + devCheckAssertion10)
	}
	if ctx.Err() != nil {
		return devRefused("the start was cancelled")
	}
	if d.log.Append(eventlog.KindHolder, eventlog.EventState, eventlog.Fields{
		Role: d.rec.Role, Epoch: strconv.FormatUint(d.rec.RoleEpoch, 10),
		State: "dev-local-release", Reason: "dev-launch-waiver", Digest: v.Digest,
	}) != nil {
		return devRefused("the event line cannot be written")
	}
	d.capture.stop()
	return nil
}

// devCheckReport is step 3: the request's results and its waiver text. It
// returns whether the one result of assertion 10 is not checked, the excuse.
func devCheckReport(req sandboxstart.ReleaseRequest) (excused bool, err error) {
	if len(req.Results) == 0 {
		return false, devRefused("the request holds no results")
	}
	tens := 0
	for _, r := range req.Results {
		ten := r.Number == 10 || r.ID == assert.IDQualificationRecord
		if ten {
			tens++
			if r.Number != 10 || r.ID != assert.IDQualificationRecord {
				return false, devRefused("a result of assertion 10 is not one")
			}
		}
		switch r.Status {
		case assert.StatusOK:
		case assert.StatusNotChecked:
			if ten {
				excused = true
			} else if r.Number != 4 || r.ID != assert.IDProviderResolves {
				return false, devRefused("a result other than assertions 4 and 10 is not checked")
			}
		case assert.StatusFailed:
			return false, devRefused("a result failed")
		default:
			return false, devRefused("a result has an unknown status")
		}
	}
	switch {
	case tens != 1:
		return false, devRefused("the report has not exactly one result of assertion 10")
	case excused && req.Waiver != sandboxstart.DevWaiverText:
		return false, devRefused("assertion 10 is not checked and the request carries no dev excuse")
	case !excused && req.Waiver != "":
		return false, devRefused("the request carries a waiver for an assertion 10 that is ok")
	}
	return excused, nil
}
