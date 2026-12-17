//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/eventlog"
	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadholder/serve"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// devHolderExe is the one place the dev holder runs from: the dev folder and
// the holder's name, as the layout names them.
func devHolderExe() string {
	l := hostlayout.Current()
	return path.Join(l.LibDir, l.HolderExe)
}

// setOwnExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func setOwnExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// devEntry runs entry over the host root with deps that write the standard
// output and the command's diagnostics to out. It returns the exit code, the
// standard output, entry's own diagnostics and how many times mk was called.
func devEntry(t *testing.T, root string, args ...string) (code int, out, diag string, made int) {
	t.Helper()
	var o, d bytes.Buffer
	code = entry(root, args, &d, func() deps {
		made++
		return deps{stdout: &o, stderr: &o}
	})
	return code, o.String(), d.String(), made
}

// devRefusedLines is what a refused start writes to its diagnostics: the mark
// line and the refusal's line.
func devRefusedLines(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

// devSeed makes a folder, or a file with its folder, under the host root.
func devSeed(t *testing.T, root, name string, file bool) {
	t.Helper()
	full := filepath.Join(root, name)
	if file {
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
}

// devProductionMarkers is each marker of hostlayout.CheckHost, relative to the
// root, with the way a test seeds it alone, and a dangling link in a marker's
// place.
var devProductionMarkers = []struct {
	name, marker string
	seed         func(t *testing.T, root string)
}{
	{"authority-host etc", "etc/authority-host", func(t *testing.T, root string) { devSeed(t, root, "etc/authority-host", false) }},
	{"authority-host opt", "opt/authority-host", func(t *testing.T, root string) { devSeed(t, root, "opt/authority-host", false) }},
	{"authority-host var", "var/lib/authority-host", func(t *testing.T, root string) { devSeed(t, root, "var/lib/authority-host", false) }},
	{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/managed-activation.json", true) }},
	{"signature", "etc/ataniq/managed-activation.json.sig", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/managed-activation.json.sig", true) }},
	{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/activation-signers", true) }},
	{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/launcher/instances/one", true) }},
	{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { devSeed(t, root, "usr/lib/ataniq/ataniqd", true) }},
	{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/roster-anchor", true) }},
	{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
		if err := os.MkdirAll(filepath.Join(root, "var/lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")); err != nil {
			t.Fatal(err)
		}
	}},
}

// devSafeLines are command lines that run answers without reading a host
// file: the version, help, no argument and wrong usage. devCommandLines adds
// the managed line and a scratch line, which a test gives only to a start
// that is refused.
var (
	devSafeLines    = [][]string{{"--version"}, {"--help"}, {}, {"--no-such-flag"}}
	devCommandLines = append(slices.Clone(devSafeLines),
		[]string{managedFlag, launchDirFlag, "/run/ataniq-devlaunch-instance/0123456789abcdef/holder/x"},
		[]string{"--scratch", "--role", "demo/lead", "--", "/bin/true"})
)

// TestDevStartRefusesProductionHost is the per-command case: with one
// production marker present, every command line exits 2 with the mark line
// and the marker's line on its diagnostics and nothing else, the command's
// deps are never made, and the root is not changed.
func TestDevStartRefusesProductionHost(t *testing.T) {
	setOwnExe(t, devHolderExe(), nil)
	check := func(t *testing.T, root, want string) {
		t.Helper()
		for _, args := range devCommandLines {
			code, out, diag, made := devEntry(t, root, args...)
			if code != exitRefuse || out != "" || diag != want || made != 0 {
				t.Errorf("%q: exit %d, out %q, diag %q, deps made %d times", args, code, out, diag, made)
			}
		}
	}
	for _, m := range devProductionMarkers {
		t.Run(m.name, func(t *testing.T) {
			root := t.TempDir()
			m.seed(t, root)
			before := devListing(t, root)
			check(t, root, devRefusedLines(hostlayout.CodeProductionHost, m.marker, "present"))
			if after := devListing(t, root); !slices.Equal(before, after) {
				t.Errorf("the root changed: %v, was %v", after, before)
			}
		})
	}
	t.Run("unreadable folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Fatal("this test needs an unprivileged user: a folder of mode 0000 is readable by root")
		}
		root := t.TempDir()
		lib := filepath.Join(root, "usr/lib/ataniq")
		if err := os.MkdirAll(lib, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lib, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(lib, 0o755) })
		check(t, root, devRefusedLines(hostlayout.CodeProductionHost, "usr/lib/ataniq", "unreadable"))
	})
	t.Run("own path under the production folder", func(t *testing.T) {
		setOwnExe(t, "/usr/lib/ataniq/ataniq-holder", nil)
		check(t, t.TempDir(), devRefusedLines(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder"))
	})
}

// devListing is every path under dir, with its mode, for "nothing was
// created".
func devListing(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all = append(all, p+" "+info.Mode().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// TestDevHolderStart holds the dev holder's start check on a clean root.
func TestDevHolderStart(t *testing.T) {
	notInDev := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "the executable is not a dev executable in "+hostlayout.Current().LibDir)
	t.Run("StartLineOnEveryRun", func(t *testing.T) {
		for _, exe := range []string{devHolderExe(), "/srv/other/ataniq-holder-devlaunch", "/usr/lib/ataniq/ataniq-holder"} {
			setOwnExe(t, exe, nil)
			lines := devCommandLines
			if exe == devHolderExe() {
				lines = devSafeLines // these pass to run
			}
			for _, args := range lines {
				_, _, diag, _ := devEntry(t, t.TempDir(), args...)
				first, _, _ := strings.Cut(diag, "\n")
				if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
					t.Errorf("%s %q: first line %q", exe, args, first)
				}
			}
		}
	})
	t.Run("NotInTheDevFolderRefused", func(t *testing.T) {
		for _, exe := range []string{"/srv/other/ataniq-holder-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-holder-devlaunch",
			"/usr/lib/ataniq-devlaunch-agents/ataniq-holder-devlaunch"} {
			setOwnExe(t, exe, nil)
			for _, args := range [][]string{{"--help"}, {managedFlag, launchDirFlag, "/x"}} {
				code, out, diag, made := devEntry(t, t.TempDir(), args...)
				if code != exitRefuse || out != "" || diag != notInDev || made != 0 {
					t.Errorf("%s %q: exit %d, out %q, diag %q, deps made %d times", exe, args, code, out, diag, made)
				}
			}
		}
		setOwnExe(t, "ataniq-holder-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not absolute and clean") {
			t.Errorf("a relative own path: exit %d, diag %q, deps made %d times", code, diag, made)
		}
	})
	t.Run("NotTheHolderRefused", func(t *testing.T) {
		l := hostlayout.Current()
		for _, name := range []string{l.DaemonExe, l.HomeExe, l.LauncherExe, l.WitnessExe} {
			setOwnExe(t, path.Join(l.LibDir, name), nil)
			code, out, diag, made := devEntry(t, t.TempDir(), managedFlag, launchDirFlag, "/x")
			if want := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not the holder executable"); code != exitRefuse || out != "" || diag != want || made != 0 {
				t.Errorf("%s: exit %d, out %q, diag %q, deps made %d times", name, code, out, diag, made)
			}
		}
	})
	t.Run("OwnPathUnreadableRefused", func(t *testing.T) {
		setOwnExe(t, "", errors.New("no proc in this test"))
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if want := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "unreadable"); code != exitRefuse || out != "" || diag != want || made != 0 {
			t.Errorf("exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
	})
	t.Run("VersionExemptFromTheFolderRule", func(t *testing.T) {
		setOwnExe(t, "/srv/other/ataniq-holder-devlaunch", nil)
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if code != exitOK || !strings.HasPrefix(out, "ataniq-holder ") || diag != hostlayout.StartLine()+"\n" || made != 1 {
			t.Errorf("--version: exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
		// The exemption is from the folder rule only: the host's markers and
		// the holder's name still apply, and only to --version alone.
		root := t.TempDir()
		devSeed(t, root, "etc/authority-host", false)
		if code, _, diag, made := devEntry(t, root, "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeProductionHost, "etc/authority-host", "present") {
			t.Errorf("--version on a production host: exit %d, diag %q, deps made %d times", code, diag, made)
		}
		setOwnExe(t, "/srv/other/ataniqd-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not the holder executable") {
			t.Errorf("--version of another name: exit %d, diag %q, deps made %d times", code, diag, made)
		}
		setOwnExe(t, "/srv/other/ataniq-holder-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--help"); code != exitRefuse || made != 0 || diag != notInDev {
			t.Errorf("--help outside the dev folder: exit %d, diag %q, deps made %d times", code, diag, made)
		}
	})
	t.Run("PassesToRun", func(t *testing.T) {
		setOwnExe(t, devHolderExe(), nil)
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if code != exitOK || out != "ataniq-holder "+version+versionSuffix+"\n" || diag != hostlayout.StartLine()+"\n" || made != 1 {
			t.Errorf("exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
	})
}

// devLogged is one event the test log took.
type devLogged struct {
	kind eventlog.Kind
	name eventlog.EventName
	f    eventlog.Fields
}

// devTestLog records the events the release appends; err is what Append
// returns, and before runs first in each call.
type devTestLog struct {
	events []devLogged
	err    error
	before func()
}

func (l *devTestLog) Append(k eventlog.Kind, n eventlog.EventName, f eventlog.Fields) error {
	if l.before != nil {
		l.before()
	}
	l.events = append(l.events, devLogged{k, n, f})
	return l.err
}

// devRig is a dev-local release over the fixture's waiver and launch, a clean
// host root, a loader that answers st and a judged answer that is served,
// counting the loader's and the judged answer's calls.
type devRig struct {
	t      *testing.T
	d      *devRelease
	log    *devTestLog
	st     activation.State
	root   string
	loads  int
	judged int
}

func newDevRig(t *testing.T) *devRig {
	t.Helper()
	setOwnExe(t, devHolderExe(), nil)
	base := firstLeadRecord(t)
	base.Signature, base.Holder.Authority = "", testAuthority
	st, digest := makeActivation(t, base, actSpec{})
	if st.Status != activation.Valid || st.Verified == nil {
		t.Fatalf("the fixture's waiver is %+v, want valid", st)
	}
	base.ActivationDigest = digest
	r := &devRig{t: t, log: &devTestLog{}, st: st, root: t.TempDir()}
	r.d = &devRelease{
		rec: launchrec.Verified{Record: base}, act: *st.Verified, hostRoot: r.root, log: r.log, recheck: time.Minute,
		load:   func() activation.State { r.loads++; return r.st },
		judged: func(context.Context) error { r.judged++; return nil },
	}
	return r
}

// withWaiver is the rig's loader answer with the verified record changed by
// edit after decoding, its digest kept.
func (r *devRig) withWaiver(edit func(v *activation.Verified)) activation.State {
	v := *r.st.Verified
	v.Record.Waiver.AbsentChecks = slices.Clone(v.Record.Waiver.AbsentChecks)
	edit(&v)
	return activation.State{Status: activation.Valid, Verified: &v}
}

// devRequest is a release request with a result of every assertion, ok, but
// assertion 10's, which is ten, and the waiver text given.
func devRequest(ten assert.Status, waiver string) sandboxstart.ReleaseRequest {
	req := sandboxstart.ReleaseRequest{ProfileDigest: hexOf('a', 64), SpecDigest: hexOf('a', 64), ReportSHA256: hexOf('b', 64), Waiver: waiver}
	for _, a := range assert.Assertions() {
		st := assert.StatusOK
		if a.Number == 10 {
			st = ten
		}
		req.Results = append(req.Results, assert.Result{Number: a.Number, ID: a.ID, Status: st, Detail: "sample"})
	}
	return req
}

// withStatus is req with the result of assertion n set to st.
func withStatus(req sandboxstart.ReleaseRequest, n int, st assert.Status) sandboxstart.ReleaseRequest {
	req.Results = slices.Clone(req.Results)
	for i := range req.Results {
		if req.Results[i].Number == n {
			req.Results[i].Status = st
		}
	}
	return req
}

// refused requires a refusal with nothing appended to the event log.
func (r *devRig) refused(what string, err error) {
	r.t.Helper()
	if err == nil || !strings.HasPrefix(err.Error(), "dev-local release refused: ") {
		r.t.Errorf("%s: %v, want a refusal of the dev-local release", what, err)
	}
	if len(r.log.events) != 0 {
		r.t.Errorf("%s: the refusal appended %v", what, r.log.events)
	}
}

// devLogDir is a folder of mode 0700 for an event log.
func devLogDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// release asks the rig's release with req.
func (r *devRig) release(req sandboxstart.ReleaseRequest) error {
	return r.d.Release(context.Background(), req)
}

// TestDevHolder holds the dev launch build's release seam and open rule.
func TestDevHolder(t *testing.T) {
	// The build's own values of the seams, before any fixture empties them
	// for its test.
	buildRelease, buildProof := managedRelease, proofOpensStart
	ok, excused := devRequest(assert.StatusOK, ""), devRequest(assert.StatusNotChecked, sandboxstart.DevWaiverText)
	t.Run("ReleaseAfterEveryCheck", func(t *testing.T) {
		for name, req := range map[string]sandboxstart.ReleaseRequest{
			"assertion 10 ok": ok, "assertion 10 excused": excused, "the provider's assertion 4 not checked": withStatus(ok, 4, assert.StatusNotChecked),
		} {
			r := newDevRig(t)
			if err := r.release(req); err != nil || r.judged != 1 || r.loads != 1 || len(r.log.events) != 1 {
				t.Errorf("%s: %v, judged asked %d times, loaded %d times, %d events", name, err, r.judged, r.loads, len(r.log.events))
			}
		}
	})
	t.Run("JudgedAnswerAskedFirst", func(t *testing.T) {
		r := newDevRig(t)
		var order []string
		returned := false
		r.d.judged = func(context.Context) error { order = append(order, "judged"); returned = true; return nil }
		load := r.d.load
		r.d.load = func() activation.State {
			order = append(order, "load "+strconv.FormatBool(returned))
			return load()
		}
		r.log.before = func() { order = append(order, "log "+strconv.FormatBool(returned)) }
		if err := r.release(excused); err != nil {
			t.Fatal(err)
		}
		if want := []string{"judged", "load true", "log true"}; !slices.Equal(order, want) {
			t.Errorf("order %v, want %v", order, want)
		}
	})
	t.Run("NoJudgedAnswerReleasesNothing", func(t *testing.T) {
		r := newDevRig(t)
		r.d.recheck = 20 * time.Millisecond
		var bounded bool
		r.d.judged = func(ctx context.Context) error {
			_, bounded = ctx.Deadline()
			<-ctx.Done()
			return ctx.Err()
		}
		r.refused("a judged answer that never comes", r.release(ok))
		if !bounded || r.loads != 0 {
			t.Errorf("bounded %v, the waiver was read %d times", bounded, r.loads)
		}
		r = newDevRig(t)
		r.d.judged = func(context.Context) error { return errors.New("the test serves no judged answer") }
		r.refused("a judged answer that failed", r.release(ok))
		if r.loads != 0 {
			t.Errorf("the waiver was read %d times", r.loads)
		}
	})
	t.Run("FailedResultReleasesNothing", func(t *testing.T) {
		for _, a := range assert.Assertions() {
			r := newDevRig(t)
			r.refused("assertion "+strconv.Itoa(a.Number)+" failed", r.release(withStatus(ok, a.Number, assert.StatusFailed)))
			r.refused("assertion "+strconv.Itoa(a.Number)+" of an unknown status", r.release(withStatus(ok, a.Number, assert.Status("unknown"))))
			if a.Number != 4 && a.Number != 10 {
				r.refused("assertion "+strconv.Itoa(a.Number)+" not checked", r.release(withStatus(ok, a.Number, assert.StatusNotChecked)))
			}
			if r.loads != 0 {
				t.Errorf("assertion %d: the waiver was read %d times", a.Number, r.loads)
			}
		}
		r := newDevRig(t)
		none := ok
		none.Results = nil
		r.refused("no results", r.release(none))
	})
	t.Run("NotCheckedTenNeedsTheExcuseAndTheListing", func(t *testing.T) {
		r := newDevRig(t)
		if err := r.release(excused); err != nil {
			t.Errorf("the excuse with the listing: %v", err)
		}
		for name, req := range map[string]sandboxstart.ReleaseRequest{
			"no text":             devRequest(assert.StatusNotChecked, ""),
			"another text":        devRequest(assert.StatusNotChecked, "assertion 10 excused in another build"),
			"a text with 10 ok":   devRequest(assert.StatusOK, sandboxstart.DevWaiverText),
			"another text, 10 ok": devRequest(assert.StatusOK, "obvious test text"),
		} {
			r := newDevRig(t)
			r.refused(name, r.release(req))
		}
		// A decoded waiver of this build must list assertion-10, so one that
		// does not is made directly as a Verified.
		r = newDevRig(t)
		r.st = r.withWaiver(func(v *activation.Verified) {
			v.Record.Waiver.AbsentChecks = slices.DeleteFunc(v.Record.Waiver.AbsentChecks, func(c string) bool { return c == devCheckAssertion10 })
		})
		r.refused("a waiver without assertion-10", r.release(excused))
		if err := r.release(ok); err != nil {
			t.Errorf("an ok assertion 10 needs no listing: %v", err)
		}
	})
	t.Run("FailedTenNotExcused", func(t *testing.T) {
		for _, text := range []string{sandboxstart.DevWaiverText, ""} {
			r := newDevRig(t)
			r.refused("10 failed", r.release(devRequest(assert.StatusFailed, text)))
		}
		// Two results of 10, or one that is 10 by its number or its ID only.
		twice := excused
		twice.Results = append(slices.Clone(excused.Results), assert.Result{Number: 10, ID: assert.IDQualificationRecord, Status: assert.StatusNotChecked})
		other := withStatus(excused, 10, assert.StatusNotChecked)
		for i := range other.Results {
			if other.Results[i].Number == 10 {
				other.Results[i].ID = "another-id"
			}
		}
		for name, req := range map[string]sandboxstart.ReleaseRequest{"two results of 10": twice, "10 with another ID": other} {
			r := newDevRig(t)
			r.refused(name, r.release(req))
		}
	})
	t.Run("WaiverReadAgainAtRelease", func(t *testing.T) {
		r0 := newDevRig(t)
		for name, st := range map[string]activation.State{
			"off":              {Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent}},
			"invalid":          {Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonInvalid}},
			"valid, no record": {Status: activation.Valid},
			"another digest":   r0.withWaiver(func(v *activation.Verified) { v.Digest = hexOf('9', 64) }),
			"phase 3":          r0.withWaiver(func(v *activation.Verified) { v.Record.Phase = 3 }),
			"phase 0":          r0.withWaiver(func(v *activation.Verified) { v.Record.Phase = 0 }),
			"no g12-go": r0.withWaiver(func(v *activation.Verified) {
				v.Record.Waiver.AbsentChecks = slices.DeleteFunc(v.Record.Waiver.AbsentChecks, func(c string) bool { return c == devCheckG12Go })
			}),
		} {
			r := newDevRig(t)
			r.st = st
			r.refused(name, r.release(ok))
			if r.loads != 1 {
				t.Errorf("%s: the waiver was read %d times", name, r.loads)
			}
		}
		// The launch record names another record than the one the start bound.
		r := newDevRig(t)
		r.d.rec.ActivationDigest = hexOf('9', 64)
		r.refused("a launch of another record", r.release(ok))
	})
	t.Run("ExpiredOrSunsetReleasesNothing", func(t *testing.T) {
		for _, reason := range []activation.Reason{activation.ReasonWaiverExpired, activation.ReasonSunset, activation.ReasonMachineMismatch, activation.ReasonProductionPinsMissing} {
			r := newDevRig(t)
			r.st = activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: reason, Detail: "obvious test detail"}}
			r.refused(string(reason), r.release(excused))
		}
	})
	t.Run("ProductionMarkerAtReleaseRefused", func(t *testing.T) {
		for _, m := range devProductionMarkers {
			r := newDevRig(t)
			m.seed(t, r.root) // a marker that appeared since the start check
			r.refused(m.name, r.release(ok))
			if r.loads != 0 {
				t.Errorf("%s: the waiver was read %d times", m.name, r.loads)
			}
		}
		r := newDevRig(t)
		setOwnExe(t, "", errors.New("no proc in this test"))
		r.refused("an own path that cannot be read", r.release(ok))
		r = newDevRig(t)
		setOwnExe(t, "/usr/lib/ataniq/ataniq-holder", nil)
		r.refused("an own path under the production folder", r.release(ok))
	})
	t.Run("CancelledReleasesNothing", func(t *testing.T) {
		r := newDevRig(t)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r.refused("cancelled before", r.d.Release(ctx, ok))
		if r.judged != 0 || r.loads != 0 {
			t.Errorf("judged asked %d times, waiver read %d times", r.judged, r.loads)
		}
		r = newDevRig(t)
		ctx, cancel = context.WithCancel(context.Background())
		defer cancel()
		load := r.d.load
		r.d.load = func() activation.State { cancel(); return load() }
		r.refused("cancelled while the waiver was read", r.d.Release(ctx, excused))
	})
	t.Run("EventLogNamesTheWaiver", func(t *testing.T) {
		r := newDevRig(t)
		dir := devLogDir(t)
		l, err := eventlog.Open(dir, eventlog.Options{})
		if err != nil {
			t.Fatal(err)
		}
		r.d.log = l
		if err := r.release(excused); err != nil {
			t.Fatal(err)
		}
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
		evs, err := eventlog.Read(dir)
		if err != nil {
			t.Fatal(err)
		}
		rec := r.d.rec
		if len(evs) != 1 || evs[0].Kind != eventlog.KindHolder || evs[0].Event != eventlog.EventState || evs[0].State != "dev-local-release" ||
			evs[0].Reason != "dev-launch-waiver" || evs[0].Digest != r.st.Verified.Digest || evs[0].Digest != rec.ActivationDigest ||
			evs[0].Role != rec.Role || evs[0].Epoch != strconv.FormatUint(rec.RoleEpoch, 10) {
			t.Errorf("events %+v", evs)
		}
	})
	t.Run("FailedEventWriteReleasesNothing", func(t *testing.T) {
		r := newDevRig(t)
		r.log.err = errors.New("the test's log is full")
		if err := r.release(ok); err == nil || !strings.Contains(err.Error(), "event line") {
			t.Errorf("a failed event write: %v", err)
		}
		r = newDevRig(t)
		l, err := eventlog.Open(devLogDir(t), eventlog.Options{})
		if err != nil {
			t.Fatal(err)
		}
		l.Close()
		r.d.log = l
		if err := r.release(ok); err == nil {
			t.Error("a closed event log released the start")
		}
	})
	t.Run("RefusalsNameNoValue", func(t *testing.T) {
		var errs []error
		add := func(r *devRig, req sandboxstart.ReleaseRequest) { errs = append(errs, r.release(req)) }
		r := newDevRig(t)
		r.d.judged = func(context.Context) error { return errors.New("judged " + hexOf('f', 64)) }
		add(r, ok)
		add(newDevRig(t), withStatus(ok, 2, assert.StatusFailed))
		add(newDevRig(t), devRequest(assert.StatusNotChecked, "obvious test waiver text"))
		r = newDevRig(t)
		devSeed(t, r.root, "etc/authority-host", false)
		add(r, ok)
		r = newDevRig(t)
		r.st = activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: activation.ReasonWaiverExpired, Detail: "obvious test detail"}}
		add(r, ok)
		r = newDevRig(t)
		r.st = r.withWaiver(func(v *activation.Verified) { v.Digest = hexOf('9', 64) })
		add(r, ok)
		r = newDevRig(t)
		r.log.err = errors.New("log " + hexOf('e', 64))
		add(r, ok)
		w := r.st.Verified.Record.Waiver
		for _, err := range errs {
			if err == nil {
				t.Fatal("a case released")
			}
			for _, v := range []string{r.d.act.Digest, hexOf('9', 64), hexOf('f', 64), hexOf('e', 64), r.root, devHolderExe(), "etc/authority-host",
				sandboxstart.DevWaiverText, "obvious test", "waiver-expired", w.Machine, w.Reason, w.ProductionPinsSHA256, r.d.rec.Role, r.d.rec.LaunchIntent} {
				if strings.Contains(err.Error(), v) {
					t.Errorf("the refusal %q names %q", err, v)
				}
			}
		}
	})
	t.Run("FillRefusesAnIncompleteContext", func(t *testing.T) {
		r := newDevRig(t)
		l, err := eventlog.Open(devLogDir(t), eventlog.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Close() })
		judged := func(context.Context) error { return nil }
		full := releaseContext{Record: r.d.rec, Activation: r.d.act, HostRoot: r.root, Log: l, JudgedServed: judged}
		got, isDev := devManagedRelease(full).(*devRelease)
		if !isDev || got == nil || got.recheck != devJudgedRecheck || got.hostRoot != r.root || got.log != devEventLog(l) ||
			reflect.ValueOf(got.load).Pointer() != reflect.ValueOf(activation.Load).Pointer() {
			t.Fatalf("a complete context gave %+v", got)
		}
		load := func() activation.State { return r.st }
		withLoad := full
		withLoad.Load = load
		if got, _ := devManagedRelease(withLoad).(*devRelease); got == nil || reflect.ValueOf(got.load).Pointer() != reflect.ValueOf(load).Pointer() {
			t.Errorf("the context's loader is not the release's: %+v", got)
		}
		noLog, noJudged, otherDigest, noG12 := full, full, full, full
		noLog.Log = nil
		noJudged.JudgedServed = nil
		otherDigest.Record.ActivationDigest = hexOf('9', 64)
		noG12.Activation = *r.withWaiver(func(v *activation.Verified) {
			v.Record.Waiver.AbsentChecks = slices.DeleteFunc(v.Record.Waiver.AbsentChecks, func(c string) bool { return c == devCheckG12Go })
		}).Verified
		for name, rc := range map[string]releaseContext{"no event log": noLog, "no judged answer": noJudged, "another record": otherDigest, "no g12-go": noG12} {
			if rel := devManagedRelease(rc); rel != nil || !nilRelease(rel) {
				t.Errorf("%s: the fill gave %+v", name, rel)
			}
		}
	})
	t.Run("ProofAloneOpensStartOnlyWhilePK4Absent", func(t *testing.T) {
		r := newDevRig(t)
		b := launchBinding(r.d.rec)
		if !r.d.WaivesLaunchSpec(b) {
			t.Fatal("missing dev waiver")
		}
		stale := b
		stale.Epoch++
		if r.d.WaivesLaunchSpec(stale) {
			t.Fatal("waiver accepted for another launch")
		}
		if !devProofOpens(r.d.act) {
			t.Error("a waiver that lists pk4-client does not open start.sock on the proof")
		}
		without := r.withWaiver(func(v *activation.Verified) {
			v.Record.Waiver.AbsentChecks = slices.DeleteFunc(v.Record.Waiver.AbsentChecks, func(c string) bool { return c == devCheckPK4Client })
		})
		if devProofOpens(*without.Verified) || devProofOpens(activation.Verified{}) {
			t.Error("a waiver without pk4-client opens start.sock on the proof")
		}
		r.d.act = *without.Verified
		if r.d.WaivesLaunchSpec(b) {
			t.Error("release excused the spec without pk4-client")
		}
	})
	t.Run("CheckNamesAreTheProfiles", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "activation", "testdata", "waiver.json"))
		if err != nil {
			t.Fatal(err)
		}
		golden, err := activation.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []string{devCheckAssertion10, devCheckG12Go, devCheckPK4Client} {
			if !slices.Contains(golden.Waiver.AbsentChecks, c) {
				t.Errorf("%q is not a check of the dev profile's golden %v", c, golden.Waiver.AbsentChecks)
			}
		}
	})
	t.Run("ClosureIsTheUntaggedOne", func(t *testing.T) {
		args := []string{"list", "-deps", "-tags", "ataniq_devlaunch", "."}
		cmd := exec.Command(guardGoTool(t), args...)
		cmd.Env = guardGoEnv()
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
		}
		deps := strings.Split(string(out), "\n")
		if len(deps) < 10 {
			t.Fatalf("the dependency list is too short to be one: %q", out)
		}
		list, err := os.ReadFile("../../packs/holder/testdata/dependencies.txt")
		if err != nil {
			t.Fatal(err)
		}
		allowed := slices.Clone(scratchRepoDeps)
		for line := range strings.Lines(string(list)) {
			dep, _, _ := strings.Cut(line, "#")
			allowed = append(allowed, strings.TrimSpace(dep))
		}
		for _, p := range checkRepoDeps(deps, allowed) {
			t.Error(p)
		}
	})
	t.Run("SeamsAreTheDevFills", func(t *testing.T) {
		if reflect.ValueOf(buildRelease).Pointer() != reflect.ValueOf(devManagedRelease).Pointer() {
			t.Error("the release seam of the dev launch build is not devManagedRelease")
		}
		if reflect.ValueOf(buildProof).Pointer() != reflect.ValueOf(devProofOpens).Pointer() {
			t.Error("the open rule of the dev launch build is not devProofOpens")
		}
	})
	t.Run("ServeComposesTheDevFills", func(t *testing.T) {
		f := newMFix(t)
		r := newSRig(t, f)
		managedRelease, proofOpensStart = devManagedRelease, devProofOpens
		var given *devRelease
		r.start = func(r *srig, ctx context.Context, cfg sandboxstart.HolderConfig) (sandboxstart.HolderStarted, error) {
			given, _ = cfg.Release.(*devRelease)
			return refuseStart(cfg, wire.StartGateSilent)
		}
		r.serving()
		// The fixture's waiver lists pk4-client: the daemon's proof alone
		// opens start.sock.
		r.open(serve.ProvenProof)
		r.endedWith(exitRefuse, codeStartRefused, "gate-silent")
		if r.called("RunHolder") != 1 {
			t.Fatalf("RunHolder was called %d times", r.called("RunHolder"))
		}
		if given == nil || given.act.Digest != f.digest || given.rec.ActivationDigest != f.digest || given.log == nil ||
			given.load == nil || given.judged == nil || given.hostRoot != f.root || given.recheck != devJudgedRecheck {
			t.Errorf("RunHolder was given the release %+v", given)
		}
	})
	t.Run("HelpSaysTheDevRelease", func(t *testing.T) {
		var b bytes.Buffer
		if code := run([]string{"--help"}, deps{stderr: &b}); code != exitOK {
			t.Fatalf("exit %d", code)
		}
		help := b.String()
		for _, w := range []string{"--managed --launch-dir DIR", "dev-local release", "scratch machine"} {
			if !strings.Contains(help, w) {
				t.Errorf("the help does not say %q", w)
			}
		}
		for _, w := range []string{"No build", "Every build", "canary"} {
			if strings.Contains(help, w) {
				t.Errorf("the help says %q", w)
			}
		}
	})
	t.Run("DevBuildGoesPastTheSeam", func(t *testing.T) {
		if buildRelease == nil {
			t.Fatal("the dev launch build fills no release seam")
		}
		f := newMFix(t)
		r := newSRig(t, f)
		managedRelease, proofOpensStart = buildRelease, buildProof
		tw := f.tweak
		f.tweak = func(d *deps) { tw(d); d.managed.handoffWait = 20 * time.Millisecond }
		r.begin()
		// The ready on the carrier is the run past the seam; the test waits on
		// run's return, not on a clock.
		r.carrier.awaitReady()
		r.endedWith(exitRefuse, codeLaunchHandoff, "no well-formed handoff")
		if r.carrier.taken != 1 || strings.Contains(r.stderr(), codeNotReady) {
			t.Errorf("the carrier was taken %d times; stderr %q", r.carrier.taken, r.stderr())
		}
	})
}
