//go:build linux && ataniq_devlaunch

package launcher

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
)

// The dev half of the profile seam. A dev launch build's record is the
// unsigned waiver: the fixture gets the waiver's five members, and the reader
// of a test decodes it and takes its digest, as the dev profile's reader does
// after its file checks. The release half is devlaunch_off_linux_test.go.

// The fixture's signing window, computed once per test binary so that two
// fixtures of one spec are the same bytes and have one digest. The window is
// an hour behind and six days ahead: inside the profile's seven days.
var (
	fixtureSigned   = time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	fixtureNotAfter = fixtureSigned.Add(6 * 24 * time.Hour)
)

const fixtureTimeLayout = "2006-01-02T15:04:05Z"

// fixtureProfile gives the fixture record the waiver's members. Every check
// this build lacks is listed, so the lists the checks leave empty are empty.
func fixtureProfile(r *activation.Record) {
	r.SignedAt = fixtureSigned.Format(fixtureTimeLayout)
	r.Waiver = activation.Waiver{
		Machine:              hexOf('4', 64),
		NotAfter:             fixtureNotAfter.Format(fixtureTimeLayout),
		Reason:               "launcher test waiver",
		AbsentChecks:         []string{"assertion-10", "g12-go", "pk4-client", "s3-provider-facts", "s6-qualification", "sb2-holder"},
		ProductionPinsSHA256: hexOf('3', 64),
	}
	r.ProfileDigests = nil
	r.ReportDigest = ""
	r.Providers = nil
}

// stateOf is the State the reader of a test returns for a built fixture: the
// record decoded from its bytes, and the digest of those bytes. A record that
// does not decode is an Invalid state.
func stateOf(a actFiles) activation.State {
	rec, err := activation.Decode(a.file)
	if err != nil {
		ae, ok := err.(*activation.Error)
		if !ok {
			ae = &activation.Error{Reason: activation.ReasonInvalid, Detail: err.Error()}
		}
		return activation.State{Status: activation.Invalid, Reason: ae}
	}
	return activation.State{Status: activation.Valid, Verified: &activation.Verified{Record: rec, Digest: activation.Digest(a.file)}}
}

// flipIndex is the byte of the record that makeActivation's flip changes: the
// opening brace. A byte in the middle of an unsigned waiver can change to
// another that still decodes (a hex digit to another hex digit) and then gives
// a valid record with another digest; the first byte never decodes.
func flipIndex(int) int { return 0 }

// releaseProfileOnly skips a case whose subject a dev build has not: a
// signature, a signer pin, a namespace of the record, the release layout's
// record paths, the dev residue refusal (the dev layout's own folder is no
// residue) and the release mode's refusal of the dev tag.
func releaseProfileOnly(t *testing.T, why string) {
	t.Helper()
	t.Skip("release profile only: " + why)
}

// flippedDetail is the start of the detail of a record whose flipped byte the
// reader refuses: the unsigned record does not decode.
const flippedDetail = "invalid: "

// acceptsOwnTag reports whether the launcher of the build accepts an executable
// whose build the word names (buildRefusal's words): the dev tag and the mark
// are a dev launcher's own.
func acceptsOwnTag(word string) bool { return word == "ataniq_devlaunch" || word == "mark" }

// goldenNames are the names and layout paths (no leading slash) that the
// goldens of the spec hold: the dev layout's.
type goldenNames struct {
	holderUser, workloadUser, slicePrefix        string
	libDir, holderExe, instRun, launcherRun, cfg string
}

func profileNames() goldenNames {
	l := hostlayout.Current()
	rel := func(p string) string { return strings.TrimPrefix(p, "/") }
	return goldenNames{l.HolderUserPrefix + "01", l.WorkloadUserPrefix + "01", l.SlicePrefix,
		rel(l.LibDir), l.HolderExe, rel(l.InstanceRun), rel(l.LauncherRun), rel(l.ConfigDir)}
}

// The waiver-uses record's tests. The store is opened by New in a dev build, so
// every rig has one; a test that needs a line the hooks have not written yet
// appends it through the store.

// usesT0 is the store clock of the tests that fix it.
var usesT0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func TestWaiverUses(t *testing.T) { runSuite(t, "waiver-uses") }

func (tr *tree) usesPath() string {
	return tr.abs(filepath.Join(tr.lay.LauncherState, usesFileName))
}
func (tr *tree) usesAnchorPath() string {
	return tr.abs(filepath.Join(tr.lay.LauncherRun, usesHeadName))
}
func (tr *tree) usesTornPath() string {
	return tr.abs(filepath.Join(tr.lay.LauncherState, usesTornName))
}

// usesLines returns the lines of the record file, header first.
func (tr *tree) usesLines() []string {
	tr.t.Helper()
	return strings.Split(strings.TrimSuffix(readFile(tr.t, tr.usesPath()), "\n"), "\n")
}

// useClock makes the store's clock read at, from now on.
func (rg *rig) useClock(at time.Time) { rg.srv.uses.now = func() time.Time { return at } }

// restartAt makes the server again over the same files, with the store's clock
// at at.
func (rg *rig) restartAt(at time.Time) *usesStore {
	rg.t.Helper()
	rg.start()
	rg.useClock(at)
	return rg.srv.uses
}

// appendUses appends lines through the store and fails the test when one is
// refused.
func (rg *rig) appendUses(recs ...usesRecord) {
	rg.t.Helper()
	for _, r := range recs {
		if err := rg.srv.uses.append(r); err != nil {
			rg.t.Fatalf("append %s: %v", r.kind(), err)
		}
	}
}

// usesAnchor reads the run anchor of the record.
func (tr *tree) usesAnchor() anchorFile {
	tr.t.Helper()
	var a anchorFile
	b := readFile(tr.t, tr.usesAnchorPath())
	if err := frame.Unmarshal([]byte(strings.TrimSuffix(b, "\n")), &a, 1024); err != nil {
		tr.t.Fatalf("anchor %q: %v", b, err)
	}
	return a
}

// seenLine is a waiver-seen line of waiver n (digest and epoch).
func seenLine(n byte) *usesSeen {
	return &usesSeen{WaiverSHA256: hexOf('0'+n, 64), Epoch: frame.Counter(n), NotAfter: "2026-12-08T12:00:00Z", AbsentChecks: []string{"g12-go", "sb2-holder"}}
}

// stopLine is a stop line of a made-up launch.
func stopLine() *usesStop {
	return &usesStop{Launch: launchRef{Intent: hexOf('a', 32), RoleEpoch: 1}, Unit: "ataniq-m2-" + hexOf('b', 32) + "-holder.service", Signal: "SIGTERM", AskedBy: "daemon"}
}

// chainOf is the chain hash of a line, computed here and not by the store.
func chainOf(line string) string {
	s := sha256.Sum256([]byte("ataniq.launcher.waiver-uses.v1\x00" + line))
	return hex.EncodeToString(s[:])
}

func init() {
	// The file is a hash chain of canonical lines under the layout's state
	// folder, root 0600, with its head in the run folder's anchor.
	addCase("waiver-uses", "ChainAndRunAnchor", func(t *testing.T) {
		// filled is a rig whose file holds the header and three lines.
		filled := func(t *testing.T) *rig {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1), stopLine(), seenLine(2))
			return rg
		}
		// degradedAfter restarts the server and requires the store to refuse
		// every append, with the consumed record as it was.
		degradedAfter := func(t *testing.T, rg *rig, why string) {
			t.Helper()
			consumed := readFile(t, rg.tree.recordPath())
			file := readFile(t, rg.tree.usesPath())
			u := rg.restartAt(usesT0)
			if !u.degraded || !strings.Contains(u.why, why) {
				t.Fatalf("degraded %v, why %q, want it to name %q", u.degraded, u.why, why)
			}
			if err := u.append(stopLine()); err == nil {
				t.Error("a degraded store appended")
			}
			if got := readFile(t, rg.tree.usesPath()); got != file {
				t.Error("a degraded store wrote the file")
			}
			if got := readFile(t, rg.tree.recordPath()); got != consumed {
				t.Error("the consumed record changed")
			}
			if d, _ := rg.srv.Degraded(); d {
				t.Error("the consumed record is degraded")
			}
		}
		t.Run("form", func(t *testing.T) {
			rg := filled(t)
			lines := rg.tree.usesLines()
			if len(lines) != 4 || lines[0] != `{"format":"ataniq-launcher-waiver-uses","version":1}` {
				t.Fatalf("lines %q", lines)
			}
			hdr := sha256.Sum256([]byte(lines[0]))
			prev := hex.EncodeToString(hdr[:])
			for i, l := range lines[1:] {
				var m map[string]any
				if err := json.Unmarshal([]byte(l), &m); err != nil {
					t.Fatal(err)
				}
				if m["seq"] != float64(i+1) || m["prev_hash"] != prev || m["at"] != "2026-12-02T12:00:00Z" || m["boot_id"] != bootA {
					t.Errorf("line %d: %s", i+2, l)
				}
				prev = chainOf(l)
			}
			for i, kind := range []string{"waiver-seen", "stop", "waiver-seen"} {
				if !strings.Contains(lines[i+1], `"kind":"`+kind+`"`) {
					t.Errorf("line %d is not a %s line", i+2, kind)
				}
			}
			if a := rg.tree.usesAnchor(); a != (anchorFile{BootID: bootA, Hash: prev, Seq: 3}) {
				t.Errorf("anchor %+v", a)
			}
			// root's, 0600, in the layout's folders.
			for _, p := range []string{rg.tree.usesPath(), rg.tree.usesAnchorPath()} {
				if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
					t.Errorf("%s: %v %v", p, fi, err)
				}
			}
			if !strings.HasPrefix(rg.tree.usesPath(), rg.tree.abs(rg.tree.lay.LauncherState)+"/") {
				t.Errorf("the file is %s", rg.tree.usesPath())
			}
			// A restart over a whole file is the same file and a store that
			// trusts it.
			consumed := readFile(t, rg.tree.recordPath())
			if u := rg.restartAt(usesT0); u.degraded || u.st.headSeq != 3 || readFile(t, rg.tree.recordPath()) != consumed {
				t.Errorf("degraded %v, head %d", u.degraded, u.st.headSeq)
			}
		})
		t.Run("a changed byte of an earlier line", func(t *testing.T) {
			rg := filled(t)
			b := readFile(t, rg.tree.usesPath())
			if err := os.WriteFile(rg.tree.usesPath(), []byte(strings.Replace(b, "SIGTERM", "SIGKILL", 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			degradedAfter(t, rg, "line 4")
		})
		t.Run("the anchor is absent within the boot", func(t *testing.T) {
			rg := filled(t)
			if err := os.Remove(rg.tree.usesAnchorPath()); err != nil {
				t.Fatal(err)
			}
			degradedAfter(t, rg, "missing within the boot")
		})
		t.Run("the anchor is of another boot", func(t *testing.T) {
			rg := filled(t)
			a := rg.tree.usesAnchor()
			a.BootID = bootB
			line, err := encodeUses(a)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(rg.tree.usesAnchorPath(), line, 0o600); err != nil {
				t.Fatal(err)
			}
			degradedAfter(t, rg, "another boot")
		})
		t.Run("the anchor is two lines behind", func(t *testing.T) {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1))
			old := readFile(t, rg.tree.usesAnchorPath())
			rg.appendUses(stopLine(), seenLine(2))
			if err := os.WriteFile(rg.tree.usesAnchorPath(), []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			degradedAfter(t, rg, "not the run anchor's")
		})
		t.Run("a new boot rewrites the anchor", func(t *testing.T) {
			rg := filled(t)
			rg.srv.Close()
			for _, p := range []string{rg.tree.usesAnchorPath(), rg.tree.anchorPath()} {
				if err := os.Remove(p); err != nil {
					t.Fatal(err)
				}
			}
			rg.clock.set(bootB, rg.clock.now)
			u := rg.restartAt(usesT0)
			if u.degraded {
				t.Fatalf("degraded: %s", u.why)
			}
			lines := rg.tree.usesLines()
			if a := rg.tree.usesAnchor(); a != (anchorFile{BootID: bootB, Hash: chainOf(lines[3]), Seq: 3}) {
				t.Errorf("anchor %+v", a)
			}
			rg.appendUses(stopLine())
			if got := rg.tree.usesLines(); len(got) != 5 || !strings.Contains(got[4], `"boot_id":"`+bootB+`"`) {
				t.Errorf("lines %q", got)
			}
		})
		t.Run("one line ahead of the anchor is repaired", func(t *testing.T) {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1), stopLine())
			old := readFile(t, rg.tree.usesAnchorPath())
			rg.appendUses(seenLine(2))
			if err := os.WriteFile(rg.tree.usesAnchorPath(), []byte(old), 0o600); err != nil {
				t.Fatal(err)
			}
			consumed := readFile(t, rg.tree.recordPath())
			u := rg.restartAt(usesT0)
			if u.degraded {
				t.Fatalf("degraded: %s", u.why)
			}
			lines := rg.tree.usesLines()
			if a := rg.tree.usesAnchor(); a != (anchorFile{BootID: bootA, Hash: chainOf(lines[3]), Seq: 3}) {
				t.Errorf("anchor %+v", a)
			}
			rg.appendUses(stopLine())
			if len(rg.tree.usesLines()) != 5 || readFile(t, rg.tree.recordPath()) != consumed {
				t.Error("the repaired store did not append, or the consumed record changed")
			}
		})
		t.Run("a torn tail is moved aside and cut", func(t *testing.T) {
			rg := filled(t)
			whole := readFile(t, rg.tree.usesPath())
			f, err := os.OpenFile(rg.tree.usesPath(), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(`{"seq":4,"prev_`); err != nil {
				t.Fatal(err)
			}
			f.Close()
			u := rg.restartAt(usesT0)
			if u.degraded {
				t.Fatalf("degraded: %s", u.why)
			}
			if got := readFile(t, rg.tree.usesPath()); got != whole {
				t.Errorf("the file is %q", got)
			}
			if got := readFile(t, rg.tree.usesTornPath()); got != `{"seq":4,"prev_` {
				t.Errorf("the torn side file is %q", got)
			}
			rg.appendUses(stopLine())
			if len(rg.tree.usesLines()) != 5 {
				t.Error("the store did not append after the cut")
			}
		})
	})
}
