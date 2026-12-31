//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/deliverywire"
)

// newSystem makes the System the inside checks run against. It is the one
// place the checks' view of the world can be replaced, by tests only, with a
// fake: the real checks are never weakened.
var newSystem = func(assert.Spec) assert.System { return assert.HostSystem{} }

// maxFailedLines is the most failed results listed on standard error.
const maxFailedLines = 40

// launchFunc runs the agent when the checks passed. It returns only the exit
// status of a failure, or the agent's status when the agent ran as a child of
// a waiting probe. reportFD is -1 when the report descriptor is already
// closed (after a release).
type launchFunc func(agent, env []string, reportFD int, stderr io.Writer) int

// insideDeps is what the inside mode needs from the world.
type insideDeps struct {
	system      func(assert.Spec) assert.System
	environ     func() []string
	launch      launchFunc
	forward     func(port int, socket string, agent []string, stderr io.Writer) int
	serveStrict func(context.Context, syscall.Conn, string, []byte) error
}

func hostInsideDeps() insideDeps {
	return insideDeps{
		system:      func(s assert.Spec) assert.System { return newSystem(s) },
		environ:     os.Environ,
		launch:      launchAgent,
		forward:     launchForwarded,
		serveStrict: deliverywire.ServeStrictGateV2,
	}
}

// runInside is the inside mode. In order: parse the command line; mark the
// report descriptor close-on-exec; with a release descriptor, mark it
// close-on-exec and check its kind (with --release-expect, that it is the
// gate connection); check that the agent is an executable
// regular file; read the spec; run the inside checks; write the report line,
// in full; decide from the report; serve strict delivery if selected;
// with a release descriptor, close the report descriptor, wait for one
// release frame and close the release descriptor;
// give the agent its session; close the other descriptors; execute the agent,
// under a policy without a network device as the child of the forwarder.
// It issues TIOCSTI only in the checks of such a policy and only on descriptor
// -1, never creates or writes a file, and never adds, removes or changes an
// environment variable (what it passes on is os.Environ, see doc.go).
func runInside(args []string, stderr io.Writer, d insideDeps) int {
	a, err := parseInside(args)
	if err != nil {
		return fail(stderr, exitSetup, "usage: %v", err)
	}
	// A descriptor of the runtime's poller is no report channel: a write to it
	// would not reach the holder, and the runtime reads it too.
	if runtimeOwned(a.ReportFD) {
		return fail(stderr, exitSetup, "cannot use the report descriptor %d: it is one of the Go runtime's own (a standard stream was non-blocking when the program started)", a.ReportFD)
	}
	// First, so that no later step, and no exec, can leak the descriptor.
	if err := setCloexec(a.ReportFD); err != nil {
		return fail(stderr, exitSetup, "cannot use the report descriptor %d: %v", a.ReportFD, err)
	}
	if a.ReleaseFD == 0 {
		if _, _, code := checkAndReport(a, stderr, d); code != 0 {
			return code
		}
		return d.launch(a.Agent, d.environ(), a.ReportFD, stderr)
	}
	// Before the agent check and the spec, so that a refused descriptor
	// leaves no report. Acceptance transfers the release descriptor and,
	// for strict delivery, the report descriptor. Close each exactly once.
	if code := acceptRelease(a, stderr); code != 0 {
		return code
	}
	spec, line, code := checkAndReport(a, stderr, d)
	if code != 0 {
		if a.StrictDeliveryV2 {
			unix.Close(a.ReportFD)
		}
		unix.Close(a.ReleaseFD)
		return code
	}
	return releaseThenLaunch(a, spec, line, stderr, d)
}

// checkAndReport is the middle of the inside mode: check the agent, read the
// spec, run the checks, write the report line and judge it. It returns the
// spec and the line written, and 0, when the agent may be started, or the exit
// status when it may not.
func checkAndReport(a insideArgs, stderr io.Writer, d insideDeps) (assert.Spec, []byte, int) {
	// Before the checks run, so that the common cause of a failed exec after
	// a good report is found while no report has been written.
	if err := checkAgent(a.Agent[0]); err != nil {
		return assert.Spec{}, nil, fail(stderr, exitSetup, "cannot use the agent %s: %v", quote(a.Agent[0]), err)
	}
	spec, err := readSpec(a.Spec)
	if err != nil {
		// No report: the holder sees the exit status.
		return assert.Spec{}, nil, fail(stderr, exitSetup, "cannot read the spec %s: %v", quote(a.Spec), err)
	}
	// Only a comparison: the frame never takes a value from the spec.
	if a.Expect != nil && spec.Digest != a.Expect.Digest {
		return assert.Spec{}, nil, fail(stderr, exitSetup, "the spec's digest is not the one %s names; no report is written", optReleaseExpect)
	}
	if _, _, ok := forwardPlace(spec); ok && a.ReleaseFD == 0 {
		return assert.Spec{}, nil, fail(stderr, exitSetup, "the network policy %s needs %s; no report is written", spec.NetworkPolicy, optReleaseFD)
	}
	rep := assert.RunInside(spec, d.system(spec))
	line := assert.EncodeLine(rep)
	fd := a.ReportFD
	if err := writeAll(func(p []byte) (int, error) { return unix.Write(fd, p) }, line); err != nil {
		return assert.Spec{}, nil, fail(stderr, exitSetup, "cannot write the report to descriptor %d: %v", fd, err)
	}
	if code := afterReport(rep, spec, stderr); code != 0 {
		return assert.Spec{}, nil, code
	}
	return spec, line, 0
}

// afterReport is the decision after the report is written: 0 when the agent
// may be started, exitFailed when assert.Failed says the report does not allow
// a start. Then the agent is not started, and the problems are listed on
// standard error, one line each, for a person: display only, the holder reads
// the report descriptor and the exit status.
func afterReport(rep assert.Report, spec assert.Spec, stderr io.Writer) int {
	if !assert.Failed(rep, spec) {
		return 0
	}
	problems := assert.Problems(rep, spec, assert.RequireInside)
	say(stderr, "the inside checks did not pass: %d problems; the agent is not started", len(problems))
	for i, p := range problems {
		if i == maxFailedLines {
			say(stderr, "  ... and %d more", len(problems)-i)
			break
		}
		say(stderr, "  %s", p)
	}
	return exitFailed
}

// checkAgent says the agent path is a regular file (a link is followed) that
// the process may execute: faccessat with X_OK, with the effective ids as
// execve uses them. It does not make the execve certain to work: a file that is
// not a program, or one that is replaced after the check, still fails later,
// after the report.
func checkAgent(path string) error {
	var st unix.Stat_t
	if err := unix.Stat(path, &st); err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("it is not a regular file")
	}
	if err := unix.Faccessat(unix.AT_FDCWD, path, unix.X_OK, unix.AT_EACCESS); err != nil {
		return fmt.Errorf("it is not executable: %w", err)
	}
	return nil
}

// readSpec reads the spec file: opened without following a link at the last
// component, without blocking and without becoming a controlling terminal,
// refused unless it is a regular file, then decoded with assert.DecodeSpec,
// which bounds what it reads. It uses plain system calls, so that no os.File
// (and no poller) is made.
func readSpec(path string) (assert.Spec, error) {
	fd, err := openRetry(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY|unix.O_CLOEXEC)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return assert.Spec{}, errors.New("it is a symbolic link")
		}
		return assert.Spec{}, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return assert.Spec{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		return assert.Spec{}, fmt.Errorf("it is not a regular file")
	}
	return assert.DecodeSpec(fdReader{fd})
}
