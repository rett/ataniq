//go:build linux && ataniq_devlaunch

package launcher

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"ataniq/internal/activation"
	"ataniq/internal/homegate/frame"
	"ataniq/internal/hostlayout"
	"ataniq/internal/launcher/brokerwire"
	holderwire "ataniq/internal/leadholder/wire"
	"ataniq/internal/leadunit"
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
	recordings                                   string
}

func profileNames() goldenNames {
	l := hostlayout.Current()
	rel := func(p string) string { return strings.TrimPrefix(p, "/") }
	return goldenNames{l.HolderUserPrefix + "01", l.WorkloadUserPrefix + "01", l.SlicePrefix,
		rel(l.LibDir), l.HolderExe, rel(l.InstanceRun), rel(l.LauncherRun), rel(l.ConfigDir), rel(l.RecordingsDir)}
}

// The waiver-uses record's tests. The store is opened by New in a dev build, so
// every rig has one; a test that needs a line the hooks have not written yet
// appends it through the store.

// usesT0 is the store clock of the tests that fix it: an hour into the
// fixture waiver's window, so a start at it is inside the waiver.
var usesT0 = fixtureSigned.Add(time.Hour)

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

// treeSnapshot is every file and folder below root with its mode and content.
func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		v := info.Mode().String()
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += " " + string(b)
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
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
				if m["seq"] != float64(i+1) || m["prev_hash"] != prev || m["at"] != usesT0.Format(usesTimeLayout) || m["boot_id"] != bootA {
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
		// A store that is not trusted refuses starts, names itself, and writes
		// nothing; the stops of a launch that runs are served.
		for name, spoil := range map[string]func(rg *rig){
			"a changed chain": func(rg *rig) {
				b := readFile(t, rg.tree.usesPath())
				if err := os.WriteFile(rg.tree.usesPath(), []byte(strings.Replace(b, `"epoch":"1"`, `"epoch":"7"`, 1)), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			"an anchor absent": func(rg *rig) {
				if err := os.Remove(rg.tree.usesAnchorPath()); err != nil {
					t.Fatal(err)
				}
			},
		} {
			t.Run("starts are refused and stops served after "+name, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				rg.srv.Close()
				spoil(rg)
				rg.start()
				file := readFile(t, rg.tree.usesPath())
				line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b'})
				rg.refusedHolder(line, rec, brokerwire.CodeRecordRollback, "waiver-uses record: ")
				rg.refusedWorkload(l, brokerwire.CodeRecordRollback, "waiver-uses record: ")
				ok, ref := rg.signal(l.line, l.holder, "SIGTERM", l.state)
				rg.mustOK(ok, ref)
				ok, ref = rg.inspect(l.line, l.holder)
				rg.mustOK(ok, ref)
				if got := readFile(t, rg.tree.usesPath()); got != file {
					t.Error("a degraded store wrote the file")
				}
				if d, _ := rg.srv.Degraded(); d {
					t.Error("the consumed record is degraded")
				}
			})
		}
	})

	// The printer reads the record as the command does: through the trust
	// root's rules, with no lock, writing nothing.
	addCase("waiver-uses", "PrintShowsChain", func(t *testing.T) {
		old := usesBootID
		usesBootID = func() (string, error) { return bootA, nil }
		t.Cleanup(func() { usesBootID = old })
		print := func(rg *rig) (string, error) {
			var b bytes.Buffer
			err := PrintWaiverUses(rg.tree.root, rg.tree.lay, &b)
			return b.String(), err
		}
		filled := func(t *testing.T) *rig {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1), stopLine(), seenLine(2))
			return rg
		}
		t.Run("the lines verbatim and the summary", func(t *testing.T) {
			rg := filled(t)
			before := treeSnapshot(t, rg.tree.root)
			got, err := print(rg)
			if err != nil {
				t.Fatal(err)
			}
			want := readFile(t, rg.tree.usesPath()) + "waiver-uses: 3 records, chain whole, run anchor agrees\n"
			if got != want {
				t.Errorf("printed %q, want %q", got, want)
			}
			if after := treeSnapshot(t, rg.tree.root); !equalSnapshots(before, after) {
				t.Error("the printer changed the tree")
			}
		})
		t.Run("the anchor's verdicts", func(t *testing.T) {
			rg := filled(t)
			head := rg.tree.usesAnchor()
			write := func(a anchorFile) {
				line, err := encodeUses(a)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(rg.tree.usesAnchorPath(), line, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lines := rg.tree.usesLines()
			for name, c := range map[string]struct {
				set  func()
				word string
			}{
				"absent":   {func() { os.Remove(rg.tree.usesAnchorPath()) }, "absent"},
				"another":  {func() { write(anchorFile{BootID: bootB, Hash: head.Hash, Seq: head.Seq}) }, "of another boot"},
				"differs":  {func() { write(anchorFile{BootID: bootA, Hash: hexOf('1', 64), Seq: head.Seq}) }, "differs"},
				"one line": {func() { write(anchorFile{BootID: bootA, Hash: chainOf(lines[2]), Seq: 2}) }, "agrees (one line ahead)"},
				"two lines": {func() {
					write(anchorFile{BootID: bootA, Hash: chainOf(lines[1]), Seq: 1})
				}, "differs"},
			} {
				c.set()
				got, err := print(rg)
				if err != nil || !strings.HasSuffix(got, "chain whole, run anchor "+c.word+"\n") {
					t.Errorf("%s: %q %v", name, got, err)
				}
			}
		})
		t.Run("a broken chain", func(t *testing.T) {
			rg := filled(t)
			b := readFile(t, rg.tree.usesPath())
			lines := strings.SplitAfter(b, "\n")
			bad := strings.Replace(b, "SIGTERM", "SIGKILL", 1)
			if err := os.WriteFile(rg.tree.usesPath(), []byte(bad), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := print(rg)
			if err == nil || !strings.Contains(err.Error(), "line 4") || strings.Contains(err.Error(), "SIG") || strings.Contains(err.Error(), "ataniq-m2") {
				t.Fatalf("error %v", err)
			}
			// The lines before the break, the changed one among them.
			if want := lines[0] + lines[1] + strings.Replace(lines[2], "SIGTERM", "SIGKILL", 1); got != want {
				t.Errorf("printed %q, want %q", got, want)
			}
		})
		t.Run("no record yet", func(t *testing.T) {
			// No state folder at all.
			tr := newTree(t)
			var b bytes.Buffer
			if err := PrintWaiverUses(tr.root, tr.lay, &b); err != nil || b.String() != "waiver-uses: no record yet\n" {
				t.Errorf("%q %v", b.String(), err)
			}
			// The folder, and no file.
			rg := newRig(t)
			rg.srv.Close()
			if err := os.Remove(rg.tree.usesPath()); err != nil {
				t.Fatal(err)
			}
			got, err := print(rg)
			if err != nil || got != "waiver-uses: no record yet\n" {
				t.Errorf("%q %v", got, err)
			}
		})
		t.Run("a file others can read", func(t *testing.T) {
			rg := filled(t)
			if err := os.Chmod(rg.tree.usesPath(), 0o644); err != nil {
				t.Fatal(err)
			}
			if got, err := print(rg); err == nil || got != "" {
				t.Errorf("%q %v", got, err)
			}
		})
		t.Run("a torn tail", func(t *testing.T) {
			rg := filled(t)
			f, err := os.OpenFile(rg.tree.usesPath(), os.O_WRONLY|os.O_APPEND, 0)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteString(`{"seq":4,"prev_`)
			f.Close()
			before := treeSnapshot(t, rg.tree.root)
			got, err := print(rg)
			if err != nil {
				t.Fatal(err)
			}
			whole := strings.TrimSuffix(readFile(t, rg.tree.usesPath()), `{"seq":4,"prev_`)
			want := whole + "waiver-uses: 3 records, chain whole, run anchor agrees; the last line has no LF and is not shown\n"
			if got != want {
				t.Errorf("printed %q, want %q", got, want)
			}
			if after := treeSnapshot(t, rg.tree.root); !equalSnapshots(before, after) {
				t.Error("the printer cut the torn tail or changed the tree")
			}
		})
	})
}

func equalSnapshots(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// The cases of the hooks: what each start, stop and refusal writes.

// usesRecords decodes the lines of the record file after the header.
func (tr *tree) usesRecords() []usesRecord {
	tr.t.Helper()
	var out []usesRecord
	for i, l := range tr.usesLines()[1:] {
		r, err := decodeUses([]byte(l))
		if err != nil {
			tr.t.Fatalf("line %d: %v", i+2, err)
		}
		out = append(out, r)
	}
	return out
}

// usesKinds is the kinds of the lines, in order, as one string.
func (tr *tree) usesKinds() string {
	tr.t.Helper()
	var ks []string
	for _, r := range tr.usesRecords() {
		ks = append(ks, r.kind())
	}
	return strings.Join(ks, ",")
}

// lastUses returns the newest line of the record file.
func (tr *tree) lastUses() usesRecord {
	tr.t.Helper()
	rs := tr.usesRecords()
	if len(rs) == 0 {
		tr.t.Fatal("the record holds no line")
	}
	return rs[len(rs)-1]
}

// startCoord starts the coordinator f of the lead, which is running.
func (rg *rig) startCoord(lead started) started {
	rg.t.Helper()
	line, rec := testRecord(rg.t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true, act: rg.actSpec})
	ok, ref := rg.startHolder(line)
	ok = rg.mustOK(ok, ref)
	w, err := rec.WorkloadName()
	if err != nil {
		rg.t.Fatal(err)
	}
	return started{line: line, rec: rec, holder: rec.Unit.Name, workload: w, state: ok.State}
}

// invalidActivation is the state a reader returns for a waiver the dev
// profile's reader refused, with the reason word and a detail.
func invalidActivation(r activation.Reason, detail string) activation.State {
	return activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: r, Detail: detail}}
}

// refusedLine requires the newest line to be the refused line of a start.
func (rg *rig) refusedLine(op string, l started, code, detail string) {
	rg.t.Helper()
	r, ok := rg.tree.lastUses().(*usesRefused)
	if !ok {
		rg.t.Fatalf("the newest line is a %s line", rg.tree.lastUses().kind())
	}
	want := launchRef{Intent: l.rec.LaunchIntent, RoleEpoch: frame.Counter(l.rec.RoleEpoch)}
	if r.Op != op || r.Launch != want || r.Code != code || !strings.HasPrefix(r.Detail, detail) {
		rg.t.Errorf("refused line %+v, want %s %+v %s %q", *r, op, want, code, detail)
	}
}

func init() {
	// The first start under a waiver writes its waiver-seen line, then its start
	// line; a later start under it, a restart and a second waiver do the rest.
	addCase("waiver-uses", "SeenOnce", func(t *testing.T) {
		rg := newRig(t)
		w := rg.act.state.Verified
		l := rg.startLead(1, 'a')
		if got := rg.tree.usesKinds(); got != "waiver-seen,start" {
			t.Fatalf("kinds %s", got)
		}
		seen := rg.tree.usesRecords()[0].(*usesSeen)
		if seen.WaiverSHA256 != w.Digest || seen.Epoch != 1 || seen.NotAfter != fixtureNotAfter.Format(usesTimeLayout) ||
			strings.Join(seen.AbsentChecks, ",") != strings.Join(w.Record.Waiver.AbsentChecks, ",") || len(seen.AbsentChecks) != 6 {
			t.Errorf("waiver-seen %+v", *seen)
		}
		rg.closeLead(l)
		l = rg.startLead(2, 'b')
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,start" {
			t.Errorf("a second start under the waiver: %s", got)
		}
		// A restart replays the file: the waiver is still seen.
		rg.closeLead(l)
		rg.start()
		l = rg.startLead(3, 'c')
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,start,start" {
			t.Errorf("a start after a restart: %s", got)
		}
		// A waiver of another epoch is one more waiver-seen.
		rg.closeLead(l)
		w2 := rg.useActivation(actSpec{epoch: 2}).Verified
		rg.startLead(4, 'd')
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,start,start,waiver-seen,start" {
			t.Fatalf("a second waiver: %s", got)
		}
		rs := rg.tree.usesRecords()
		if s2 := rs[4].(*usesSeen); s2.WaiverSHA256 != w2.Digest || s2.Epoch != 2 || w2.Digest == w.Digest {
			t.Errorf("second waiver-seen %+v", *s2)
		}
		if st := rs[5].(*usesStart); st.WaiverSHA256 != w2.Digest || st.Launch.RoleEpoch != 4 {
			t.Errorf("start under the second waiver %+v", *st)
		}
	})

	// The start line holds the launch, the unit names, the waiver, the card and
	// the two build hashes, and is on disk and anchored when the manager's start
	// is called.
	addCase("waiver-uses", "StartRecordsCardAndHashes", func(t *testing.T) {
		rg := newRig(t)
		rg.useClock(usesT0)
		var atStart []struct {
			lines  []string
			anchor anchorFile
		}
		rg.units.onStart = func(leadunit.Spec) {
			atStart = append(atStart, struct {
				lines  []string
				anchor anchorFile
			}{rg.tree.usesLines(), rg.tree.usesAnchor()})
		}
		l := rg.startLead(1, 'a')
		st := rg.tree.lastUses().(*usesStart)
		holderExe, err := os.ReadFile(rg.tree.abs(rg.tree.holderPath()))
		if err != nil {
			t.Fatal(err)
		}
		daemon, err := os.ReadFile(rg.peerExe)
		if err != nil {
			t.Fatal(err)
		}
		want := usesStart{
			BootLimitNS: frame.Counter(rg.clock.now + uint64(fixtureNotAfter.Sub(usesT0))),
			Launch:      launchRef{Intent: hexOf('a', 32), RoleEpoch: 1}, Project: "p", Role: "p/lead", Units: []string{l.holder, l.workload},
			WaiverSHA256: rg.act.state.Verified.Digest,
			Decision:     &usesDecision{CardID: "cc-20261128-0001", CardSHA256: hexOf('5', 64), DecidedAt: "2026-11-28T10:45:01Z"},
			Builds:       usesBuilds{Ataniqd: sum(daemon), Holder: sum(holderExe)}, Release: "dev-local",
		}
		st.usesBase = usesBase{}
		if !reflect.DeepEqual(*st, want) {
			t.Errorf("start line\n got  %+v %+v\n want %+v", *st, *st.Decision, want)
		}
		if len(atStart) != 1 {
			t.Fatalf("%d starts", len(atStart))
		}
		lines := atStart[0].lines
		if !strings.Contains(lines[len(lines)-1], `"kind":"start"`) || atStart[0].anchor.Seq != uint64(len(lines)-1) ||
			atStart[0].anchor.Hash != chainOf(lines[len(lines)-1]) {
			t.Errorf("at the manager's start the file ends %q and the anchor is %+v", lines[len(lines)-1], atStart[0].anchor)
		}
		// A coordinator has no decision.
		rg.startCoord(l)
		cs := rg.tree.lastUses().(*usesStart)
		if cs.Role != "p/coord/f" || cs.Decision != nil || cs.Launch.Intent != hexOf('c', 32) {
			t.Errorf("coordinator's start line %+v", *cs)
		}
	})

	// A start whose line cannot be written is refused before the consumed record
	// is touched, and the store stays closed to starts until a restart; stops
	// are served.
	addCase("waiver-uses", "RecordBeforeStart", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		line, rec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true})
		before := rg.snap()
		file := readFile(t, rg.tree.usesPath())
		real := rg.srv.uses.sync
		rg.srv.uses.sync = func(*os.File) error { return errors.New("the disk refused") }
		ok, ref := rg.startHolder(line)
		rg.refusedAt(ok, ref, brokerwire.CodeUnavailable, "the waiver-uses record cannot be written")
		rg.nothingHappened2(before, rec)
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		if rg.srv.uses.failed == nil {
			t.Error("the failed write did not close the store")
		}
		// Later starts are refused until a restart, even when the disk is back.
		rg.srv.uses.sync = real
		ok, ref = rg.startHolder(line)
		rg.refusedAt(ok, ref, brokerwire.CodeUnavailable, "the waiver-uses record cannot be written")
		rg.nothingHappened2(before, rec)
		// A signal of the earlier launch is served.
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		if got := readFile(t, rg.tree.usesPath()); !strings.HasPrefix(got, file) {
			t.Error("the closed store rewrote the file")
		}
		// A restart replays the file and opens the store again.
		rg.start()
		if u := rg.srv.uses; u.failed != nil || u.degraded {
			t.Errorf("after a restart: failed %v, degraded %v (%s)", u.failed, u.degraded, u.why)
		}
	})

	// An accepted signal writes a stop line; a refused signal and every other
	// stop-side operation write nothing.
	addCase("waiver-uses", "StopRecordsWho", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		c := rg.startCoord(l)
		lines := rg.tree.usesLines()
		for name, op := range rg.allStops(l, l.state) {
			if name == "signal" {
				continue
			}
			op()
			if got := rg.tree.usesLines(); len(got) != len(lines) {
				t.Errorf("%s wrote a line: %q", name, got[len(lines):])
			}
		}
		wrong := *l.state
		wrong.InvocationID = hexOf('9', 32)
		ok, ref := rg.signal(l.line, l.holder, "SIGTERM", &wrong)
		rg.mustRefuse(ok, ref, brokerwire.CodeInvocationChanged)
		if got := rg.tree.usesLines(); len(got) != len(lines) {
			t.Errorf("a refused signal wrote a line: %q", got[len(lines):])
		}
		for i, sig := range []string{"SIGTERM", "SIGKILL"} {
			target := []started{c, l}[i]
			ok, ref := rg.signal(target.line, target.holder, sig, target.state)
			rg.mustOK(ok, ref)
			st, isStop := rg.tree.lastUses().(*usesStop)
			want := usesStop{Launch: launchRef{Intent: target.rec.LaunchIntent, RoleEpoch: frame.Counter(target.rec.RoleEpoch)}, Unit: target.holder, Signal: sig, AskedBy: "daemon"}
			if !isStop {
				t.Fatalf("the newest line is a %s line", rg.tree.lastUses().kind())
			}
			st.usesBase = usesBase{}
			if *st != want {
				t.Errorf("stop line %+v, want %+v", *st, want)
			}
		}
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,start,stop,stop" {
			t.Errorf("kinds %s", got)
		}
	})

	addCase("waiver-uses", "HolderPreflightRefusal", func(t *testing.T) {
		for _, observation := range []string{"observed", "lost"} {
			t.Run(observation, func(t *testing.T) {
				rg := newRig(t)
				packet := holderwire.PreflightPacket("skills-digest")
				rg.setPlay(holderPlay{send: packet[:], hangUp: true})
				line, rec := testRecord(t, recOpts{act: rg.actSpec})
				if observation == "lost" {
					rg.fake.LoseNextStartReply(rec.Unit.Name)
				}
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, brokerwire.CodeHolderRefused)
				if ref.Detail != "skills-digest" {
					t.Fatalf("reply detail = %q", ref.Detail)
				}
				rg.refusedLine("start-holder", started{rec: rec}, ref.Code, ref.Detail)
				if got := rg.tree.usesKinds(); got != "waiver-seen,start,refused" {
					t.Fatalf("waiver-uses kinds = %s", got)
				}
			})
		}
	})

	addCase("waiver-uses", "TrustChangedDuringRefusalExpiry", func(t *testing.T) {
		rg := newRig(t)
		packet := holderwire.PreflightPacket("skills-digest")
		rg.setPlay(holderPlay{send: packet[:], hangUp: true})
		line, _ := testRecord(t, recOpts{act: rg.actSpec})
		rg.units.onStart = func(leadunit.Spec) { rg.useClock(fixtureNotAfter) }
		// The expiry stop runs after the holder has replied, before its
		// refusal is audited. Root replaces the incarnation during that stop.
		rg.units.onSignal = func(string) {
			rg.tree.writeInstance(rg.tree.instanceWith("incarnation", hexOf('c', 32)))
		}
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeHolderRefused)
		if ref.Detail != "skills-digest" {
			t.Fatalf("reply detail = %q", ref.Detail)
		}
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,stop,expired" {
			t.Fatalf("waiver-uses after trust changed during expiry: %s", got)
		}
	})

	addCase("waiver-uses", "TrustChangedDuringHolderWait", func(t *testing.T) {
		for _, tc := range []struct{ key, value string }{
			{"incarnation", hexOf('c', 32)},
			{"daemon-uid", "4601"},
			{"home-key", "invalid"},
		} {
			t.Run(tc.key, func(t *testing.T) {
				rg := newRig(t)
				rg.setPlay(playSilent)
				line, rec := testRecord(t, recOpts{act: rg.actSpec})
				started := rg.holderStarted()
				reply := rg.pendingStart(line)
				within(t, started, "the holder's start")
				// A second connection can answer only once the handoff
				// has released the server mutex.
				rg.mustOK(rg.consumed(rec.Unit.Name))
				rg.tree.writeInstance(rg.tree.instanceWith(tc.key, tc.value))
				packet := holderwire.PreflightPacket("skills-digest")
				if err := unix.Sendmsg(rg.holder(0).fd, packet[:], nil, nil, unix.MSG_NOSIGNAL); err != nil {
					t.Fatal(err)
				}
				select {
				case r := <-reply:
					if r.err != nil {
						t.Fatal(r.err)
					}
					rg.mustRefuse(r.ok, r.ref, brokerwire.CodeHolderRefused)
				case <-time.After(10 * time.Second):
					t.Fatal("the holder refusal did not reach the caller")
				}
				if got := rg.tree.usesKinds(); got != "waiver-seen,start" {
					t.Errorf("waiver-uses after trust changed: %s", got)
				}
			})
		}
	})

	// A refused start of a launch the home signed is a refused line with the
	// broker's code and its detail; a start whose line does not verify is not.
	addCase("waiver-uses", "RefusedRecordsReason", func(t *testing.T) {
		rg := newRig(t)
		lines := func() int { return len(rg.tree.usesLines()) }
		refuse := func(intent byte, code, detail string) started {
			t.Helper()
			line, rec := testRecord(t, recOpts{epoch: 1, intent: intent, act: rg.actSpec})
			n := lines()
			rg.refusedHolder(line, rec, code, detail)
			if lines() != n+1 {
				t.Fatalf("%s: %d lines, want %d", detail, lines(), n+1)
			}
			l := started{line: line, rec: rec}
			rg.refusedLine("start-holder", l, code, detail)
			return l
		}
		valid := rg.act.state
		rg.act.set(invalidActivation(activation.ReasonWaiverExpired, "the clock is at or after not_after"))
		refuse('b', brokerwire.CodeActivationInvalid, "waiver-expired:")
		rg.act.set(invalidActivation(activation.ReasonMachineMismatch, "etc/machine-id: a different machine"))
		refuse('c', brokerwire.CodeActivationInvalid, "machine-mismatch:")
		scope := actSpec{mutate: func(r *activation.Record) { r.Scope = []activation.Scope{{Home: tAuthority, Project: "q"}} }}
		rg.useActivation(scope)
		refuse('d', brokerwire.CodeActivationMismatch, "out-of-scope")
		rg.act.set(valid)
		rg.actSpec = actSpec{}
		// A layout that names another unit prefix than the names the record
		// derives (the prefix the dev table had before it took the derived one).
		rg.cfg.Layout.UnitPrefix = "ataniq-dev-"
		rg.start()
		refuse('e', brokerwire.CodeLayoutMismatch, "a unit name does not start with the layout's prefix")
		rg.cfg.Layout.UnitPrefix = rg.tree.lay.UnitPrefix
		rg.start()
		// A refused start-workload names its operation.
		l := rg.startLead(1, 'a')
		rg.act.set(offState())
		n := lines()
		rg.refusedWorkload(l, brokerwire.CodeActivationOff, "absent")
		if lines() != n+1 {
			t.Fatalf("%d lines, want %d", lines(), n+1)
		}
		rg.refusedLine("start-workload", l, brokerwire.CodeActivationOff, "absent")
		// A line that does not verify appends nothing, whatever the reason.
		bad, _ := testRecord(t, recOpts{key: otherTestKey(), intent: 'f'})
		n = lines()
		ok, ref := rg.startHolder(bad)
		rg.mustRefuse(ok, ref, brokerwire.CodeBadSignature)
		if lines() != n {
			t.Errorf("a line with a bad signature wrote %q", rg.tree.usesLines()[n:])
		}
	})

	// The time the newest waiver ends is written once, with the launches that
	// are open then.
	addCase("waiver-uses", "ExpiredListsRunning", func(t *testing.T) {
		rg := newRig(t)
		rg.useClock(usesT0)
		l := rg.startLead(1, 'a')
		c := rg.startCoord(l)
		rg.closeLead(c)
		rg.useClock(fixtureNotAfter.Add(-time.Second))
		rg.inspect(l.line, l.holder)
		if strings.Contains(rg.tree.usesKinds(), "expired") {
			t.Fatal("expired before the time")
		}
		rg.useClock(fixtureNotAfter)
		ok, ref := rg.inspect(l.line, l.holder)
		rg.mustOK(ok, ref)
		ex, isExpired := rg.tree.lastUses().(*usesExpired)
		if !isExpired {
			t.Fatalf("the newest line is a %s line", rg.tree.lastUses().kind())
		}
		wantOpen := []usesOpen{{Intent: hexOf('a', 32), RoleEpoch: 1, Role: "p/lead"}}
		if ex.WaiverSHA256 != rg.act.state.Verified.Digest || ex.NotAfter != fixtureNotAfter.Format(usesTimeLayout) || !reflect.DeepEqual(ex.Launches, wantOpen) {
			t.Errorf("expired line %+v, want open %+v", *ex, wantOpen)
		}
		// One line per waiver: any further request appends none.
		n := len(rg.tree.usesLines())
		rg.inspect(l.line, l.holder)
		rg.consumed(l.holder)
		if len(rg.tree.usesLines()) != n {
			t.Error("a further request wrote a line")
		}
		// A restart keeps it.
		rg.restartAt(fixtureNotAfter.Add(time.Hour))
		rg.inspect(l.line, l.holder)
		if len(rg.tree.usesLines()) != n {
			t.Error("the expired line was written again after a restart")
		}
		// While the consumed record is not trusted the open launches are not
		// known: the member is null.
		t.Run("an untrusted consumed record", func(t *testing.T) {
			rg := newRig(t)
			l := rg.startLead(1, 'a')
			if err := os.Remove(rg.tree.anchorPath()); err != nil {
				t.Fatal(err)
			}
			rg.restartAt(fixtureNotAfter)
			if d, _ := rg.srv.Degraded(); !d {
				t.Fatal("the consumed record is trusted")
			}
			rg.inspect(l.line, l.holder)
			last := rg.tree.usesLines()
			if ex, isExpired := rg.tree.lastUses().(*usesExpired); !isExpired || ex.Launches != nil || !strings.Contains(last[len(last)-1], `"launches":null`) {
				t.Errorf("the newest line is %q", last[len(last)-1])
			}
		})
	})

	// A start whose clock is behind the highest time of the file is refused at
	// both operations, whatever the time of the newest line.
	addCase("waiver-uses", "ClockBackRefused", func(t *testing.T) {
		rg := newRig(t)
		t10 := usesT0.Add(10 * time.Second)
		rg.useClock(t10)
		l := rg.startLead(1, 'a')
		back := t10.Add(-5 * time.Second)
		rg.useClock(back)
		detail := "clock-back: the clock is before the last waiver-uses line"
		cline, crec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true})
		rg.refusedHolder(cline, crec, brokerwire.CodeActivationInvalid, detail)
		rg.refusedWorkload(l, brokerwire.CodeActivationInvalid, detail)
		// The refused lines carry the earlier time, and do not lower the bar.
		refused := rg.tree.lastUses().(*usesRefused)
		if at := rg.tree.usesLines()[len(rg.tree.usesLines())-1]; !strings.Contains(at, `"at":"`+back.Format(usesTimeLayout)+`"`) {
			t.Errorf("the refused line is %s", at)
		}
		n := len(rg.tree.usesLines())
		rg.refusedHolder(cline, crec, brokerwire.CodeActivationInvalid, detail)
		rg.refusedWorkload(l, brokerwire.CodeActivationInvalid, detail)
		if len(rg.tree.usesLines()) != n || refused.Code != brokerwire.CodeActivationInvalid {
			t.Error("a repeated refusal wrote a line")
		}
		// The same second as the highest time is not behind it, and later is not.
		rg.useClock(t10)
		ok, ref := rg.startHolder(cline)
		rg.mustOK(ok, ref)
		rg.useClock(t10.Add(time.Second))
		ok, ref = rg.startWorkload(l.line)
		rg.mustOK(ok, ref)
	})

	// A production marker under the root refuses a start at both operations,
	// and the line names the marker.
	addCase("waiver-uses", "ProductionHostRefused", func(t *testing.T) {
		for _, m := range []struct{ name, marker, file string }{
			{"the authority host's folder", "etc/authority-host", "etc/authority-host"},
			{"the production activation record", "etc/ataniq/managed-activation.json", "etc/ataniq/managed-activation.json"},
			{"an instance of the production launcher", "etc/ataniq/launcher/instances", "etc/ataniq/launcher/instances/0123456789abcdef.conf"},
			{"an executable of the production folder", "usr/lib/ataniq", "usr/lib/ataniq/ataniq-holder"},
		} {
			t.Run(m.name, func(t *testing.T) {
				detail := "production-host: " + m.marker + ": present"
				rg := newRig(t)
				line, rec := testRecord(t, recOpts{})
				rg.tree.write("/"+m.file, "x", 0o644)
				rg.refusedHolder(line, rec, brokerwire.CodeTrustRoot, detail)
				rg.refusedLine("start-holder", started{rec: rec}, brokerwire.CodeTrustRoot, detail)
				if rg.starts() != 0 {
					t.Error("a unit was started")
				}
				// A launch that started before the marker appeared cannot start its
				// workload.
				rg2 := newRig(t)
				l := rg2.startLead(1, 'a')
				rg2.tree.write("/"+m.file, "x", 0o644)
				rg2.refusedWorkload(l, brokerwire.CodeTrustRoot, detail)
				rg2.refusedLine("start-workload", l, brokerwire.CodeTrustRoot, detail)
			})
		}
	})

	// Stops, signals, inspections, fences, emptiness proofs and retires are
	// answered as with a healthy store, whatever state the store is in.
	addCase("waiver-uses", "StopsNeverRefused", func(t *testing.T) {
		answers := func(rg *rig, l started) []string {
			var out []string
			for _, name := range []string{"inspect", "observe", "fence", "empty", "signal", "retire"} {
				ok, ref := rg.allStops(l, l.state)[name]()
				switch {
				case ref != nil:
					out = append(out, name+" refused "+ref.Code)
				case ok.Empty != nil:
					out = append(out, name+" "+fmt.Sprint(*ok.Empty))
				default:
					out = append(out, name+" ok")
				}
			}
			return out
		}
		healthy := newRig(t)
		want := answers(healthy, healthy.startLead(1, 'a'))
		for name, spoil := range map[string]func(u *usesStore){
			"degraded": func(u *usesStore) { u.degraded, u.why = true, "the test" },
			"failed":   func(u *usesStore) { u.failed = errors.New("the test") },
			"full":     func(u *usesStore) { u.full = true },
		} {
			t.Run(name, func(t *testing.T) {
				rg := newRig(t)
				l := rg.startLead(1, 'a')
				spoil(rg.srv.uses)
				file := readFile(t, rg.tree.usesPath())
				if got := answers(rg, l); !reflect.DeepEqual(got, want) {
					t.Errorf("answers %q, want %q", got, want)
				}
				if got := readFile(t, rg.tree.usesPath()); got != file {
					t.Error("a stop wrote the file")
				}
				// A start is refused, with the store's reason.
				line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b'})
				before := rg.snap()
				ok, ref := rg.startHolder(line)
				rg.mustRefuse(ok, ref, map[string]string{"degraded": brokerwire.CodeRecordRollback}[name]+map[string]string{"failed": brokerwire.CodeUnavailable, "full": brokerwire.CodeUnavailable}[name])
				rg.nothingHappened2(before, rec)
			})
		}
	})

	// One refused line per operation, launch and code, however often and in
	// whatever order they come; the cap ends growth.
	addCase("waiver-uses", "RefusalsBounded", func(t *testing.T) {
		rg := newRig(t)
		l := rg.startLead(1, 'a')
		valid := rg.act.state
		expired := invalidActivation(activation.ReasonWaiverExpired, "the clock is at or after not_after")
		off := offState()
		refusedCount := func() int {
			n := 0
			for _, r := range rg.tree.usesRecords() {
				if _, ok := r.(*usesRefused); ok {
					n++
				}
			}
			return n
		}
		refuse := func(intent byte, st activation.State) {
			t.Helper()
			line, _ := testRecord(t, recOpts{epoch: 1, intent: intent})
			rg.act.set(st)
			ok, ref := rg.startHolder(line)
			code := brokerwire.CodeActivationInvalid
			if st.Status == activation.Off {
				code = brokerwire.CodeActivationOff
			}
			rg.mustRefuse(ok, ref, code)
		}
		for range 3 {
			refuse('b', expired)
		}
		if got := refusedCount(); got != 1 {
			t.Fatalf("one refusal three times: %d lines", got)
		}
		for range 3 {
			refuse('b', off)
			refuse('b', expired)
		}
		if got := refusedCount(); got != 2 {
			t.Fatalf("two refusals in alternation: %d lines", got)
		}
		refuse('c', expired)
		if got := refusedCount(); got != 3 {
			t.Fatalf("the same code for another launch: %d lines", got)
		}
		// A restart replays the set: a repeat adds nothing.
		rg.start()
		refuse('b', off)
		refuse('c', expired)
		if got := refusedCount(); got != 3 {
			t.Fatalf("after a restart: %d lines", got)
		}
		// The cap: the line past it is not written, the store is full, starts
		// are refused and a signal is served.
		u := rg.srv.uses
		u.max = u.size
		refuse('d', expired)
		if got := refusedCount(); got != 3 || !u.full {
			t.Fatalf("past the cap: %d lines, full %v", got, u.full)
		}
		rg.act.set(valid)
		line, rec := testRecord(t, recOpts{epoch: 2, intent: 'e'})
		before := rg.snap()
		ok, ref := rg.startHolder(line)
		rg.refusedAt(ok, ref, brokerwire.CodeUnavailable, "the waiver-uses record is full")
		rg.nothingHappened2(before, rec)
		ok, ref = rg.signal(l.line, l.holder, "SIGTERM", l.state)
		rg.mustOK(ok, ref)
		if got := refusedCount(); got != 3 || strings.Contains(rg.tree.usesKinds(), "stop") {
			t.Errorf("a line was written past the cap: %s", rg.tree.usesKinds())
		}
	})

	// No line holds a secret or a signed file, whatever kinds it holds.
	addCase("waiver-uses", "NothingSecret", func(t *testing.T) {
		rg := newRig(t)
		rg.useClock(usesT0)
		l := rg.startLead(1, 'a')
		c := rg.startCoord(l)
		rg.signal(c.line, c.holder, "SIGTERM", c.state)
		bad, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
		rg.act.set(invalidActivation(activation.ReasonWaiverExpired, "the clock is at or after not_after"))
		rg.startHolder(bad)
		rg.useClock(fixtureNotAfter)
		rg.inspect(l.line, l.holder)
		if got := rg.tree.usesKinds(); got != "waiver-seen,start,start,stop,refused,stop,expired" {
			t.Fatalf("kinds %s", got)
		}
		file := readFile(t, rg.tree.usesPath())
		var launch struct {
			Signature string `json:"signature"`
		}
		if err := json.Unmarshal([]byte(l.line), &launch); err != nil {
			t.Fatal(err)
		}
		waiver := makeActivation(t, actSpec{})
		key := sshLine(testKey().Public().(ed25519.PublicKey))
		for name, secret := range map[string]string{
			"the launch line": l.line, "the signature": launch.Signature, "the home key": key, "its key blob": strings.Fields(key)[1],
			"the waiver file": string(waiver.file), "the reason": "launcher test waiver", "the machine": hexOf('4', 64),
			"the production pins": hexOf('3', 64), "the launch secret": strings.Repeat("Z", 8),
		} {
			if secret == "" || strings.Contains(file, secret) {
				t.Errorf("%s is in the record, or the test has none", name)
			}
		}
	})
}

// A start line written by hand, as a damaged or edited file would hold it: the
// base members are set here and the line is appended to the file with the
// anchor left where it was.
func handStart(role string, d *usesDecision) *usesStart {
	unit := "ataniq-m2-" + hexOf('b', 32)
	return &usesStart{Launch: launchRef{Intent: hexOf('a', 32), RoleEpoch: 1}, Project: "p", Role: role,
		Units: []string{unit + "-holder.service", unit + "-workload.service"}, WaiverSHA256: hexOf('1', 64), Decision: d,
		Builds: usesBuilds{Ataniqd: hexOf('6', 64), Holder: hexOf('7', 64)}, Release: usesReleaseGo}
}

// validCard is the decision of a lead's start line.
func validCard() *usesDecision {
	return &usesDecision{CardID: "cc-20261128-0001", CardSHA256: hexOf('5', 64), DecidedAt: "2026-11-28T10:45:01Z"}
}

func (tr *tree) appendHand(r *usesStart) {
	tr.t.Helper()
	lines := tr.usesLines()
	r.Seq, r.PrevHash, r.Kind = uint64(len(lines)), chainOf(lines[len(lines)-1]), usesKindStart
	r.At, r.BootID = usesT0.Format(usesTimeLayout), bootA
	b, err := encodeUses(r)
	if err != nil {
		tr.t.Fatal(err)
	}
	f, err := os.OpenFile(tr.usesPath(), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		tr.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		tr.t.Fatal(err)
	}
}

func init() {
	// A lead's start line always has its decision, as the launch record's
	// codec and its verifier ask, and its role is a lead's or a coordinator's:
	// a file that holds one without is not trusted, and its one-ahead line is
	// not taken as the head.
	addCase("waiver-uses", "LeadStartNeedsDecision", func(t *testing.T) {
		// handed is a rig whose file holds the header, a waiver-seen line and
		// a start line of the role that the anchor does not cover.
		handed := func(t *testing.T, role string, d *usesDecision) (rg *rig, anchor, file string) {
			rg = newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1))
			rg.srv.Close()
			anchor = readFile(t, rg.tree.usesAnchorPath())
			rg.tree.appendHand(handStart(role, d))
			return rg, anchor, readFile(t, rg.tree.usesPath())
		}
		// refused requires the store to be degraded at line 3, with both files
		// as they were, and no start, no print and no text of the role.
		refused := func(t *testing.T, rg *rig, anchor, file string, absent ...string) {
			t.Helper()
			u := rg.restartAt(usesT0)
			if !u.degraded || !strings.Contains(u.why, "line 3") {
				t.Fatalf("degraded %v, why %q, want it to name line 3", u.degraded, u.why)
			}
			for _, s := range absent {
				if strings.Contains(u.why, s) {
					t.Errorf("why %q holds %q", u.why, s)
				}
			}
			if got := readFile(t, rg.tree.usesAnchorPath()); got != anchor {
				t.Errorf("the anchor changed to %q", got)
			}
			if got := readFile(t, rg.tree.usesPath()); got != file {
				t.Error("the file changed")
			}
			line, rec := testRecord(t, recOpts{epoch: 2, intent: 'b'})
			rg.refusedHolder(line, rec, brokerwire.CodeRecordRollback, "waiver-uses record: ")
			old := usesBootID
			usesBootID = func() (string, error) { return bootA, nil }
			defer func() { usesBootID = old }()
			var b bytes.Buffer
			if err := PrintWaiverUses(rg.tree.root, rg.tree.lay, &b); err == nil || !strings.Contains(err.Error(), "line 3") {
				t.Errorf("the printer: %v", err)
			}
		}
		repaired := func(t *testing.T, rg *rig) {
			t.Helper()
			u := rg.restartAt(usesT0)
			if u.degraded {
				t.Fatalf("degraded: %s", u.why)
			}
			lines := rg.tree.usesLines()
			if len(lines) != 3 || rg.tree.usesAnchor() != (anchorFile{BootID: bootA, Hash: chainOf(lines[2]), Seq: 2}) {
				t.Errorf("anchor %+v after %d lines", rg.tree.usesAnchor(), len(lines))
			}
		}
		t.Run("a lead with no decision is not repaired", func(t *testing.T) {
			rg, anchor, file := handed(t, "p/lead", nil)
			refused(t, rg, anchor, file)
		})
		t.Run("a coordinator with no decision is repaired", func(t *testing.T) {
			rg, _, _ := handed(t, "p/coord/f", nil)
			repaired(t, rg)
		})
		t.Run("a lead with its decision is repaired", func(t *testing.T) {
			rg, _, _ := handed(t, "p/lead", validCard())
			repaired(t, rg)
		})
		for _, role := range []string{"supervisor", "p", "P/lead", "p/lead/x"} {
			t.Run("the role "+role+" is not a lead or a coordinator", func(t *testing.T) {
				rg, anchor, file := handed(t, role, validCard())
				refused(t, rg, anchor, file, "supervisor", "P/lead")
			})
		}
		t.Run("append refuses it too", func(t *testing.T) {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(seenLine(1))
			anchor, file := readFile(t, rg.tree.usesAnchorPath()), readFile(t, rg.tree.usesPath())
			if err := rg.srv.uses.append(handStart("p/lead", nil)); err == nil {
				t.Error("a lead's start line with no decision was appended")
			}
			if readFile(t, rg.tree.usesAnchorPath()) != anchor || readFile(t, rg.tree.usesPath()) != file {
				t.Error("a refused line changed a file")
			}
			if u := rg.srv.uses; u.degraded || u.failed != nil || u.full {
				t.Errorf("degraded %v, failed %v, full %v", u.degraded, u.failed, u.full)
			}
		})
	})
}

func init() {
	// A line whose kind is not of the table puts none of the kind's text in an
	// error: the reason of a degraded store reaches the daemon in the detail of
	// every refused start, and the printer's error reaches root's terminal.
	addCase("waiver-uses", "UnknownKindNamesNoText", func(t *testing.T) {
		old := usesBootID
		usesBootID = func() (string, error) { return bootA, nil }
		t.Cleanup(func() { usesBootID = old })
		for name, c := range map[string]struct{ kind, absent string }{
			"a plain kind":   {`"held-text-7f3a91"`, "held"},
			"a long kind":    {`"` + strings.Repeat("x", 2000) + `"`, "xxxxxxxx"},
			"an escaped one": {`"held\"text\\7f3a"`, "held"},
		} {
			t.Run(name, func(t *testing.T) {
				rg := newRig(t)
				rg.srv.Close()
				header := rg.tree.usesLines()[0]
				if err := os.WriteFile(rg.tree.usesPath(), []byte(header+"\n"+`{"kind":`+c.kind+"}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				file := readFile(t, rg.tree.usesPath())
				u := rg.restartAt(usesT0)
				if !u.degraded || !strings.Contains(u.why, "line 2") || strings.Contains(u.why, c.absent) {
					t.Fatalf("degraded %v, why %q, want it to name line 2 and not %q", u.degraded, u.why, c.absent)
				}
				line, _ := testRecord(t, recOpts{epoch: 2, intent: 'b'})
				_, ref := rg.startHolder(line)
				if ref == nil || ref.Code != brokerwire.CodeRecordRollback || strings.Contains(ref.Detail, c.absent) {
					t.Errorf("refusal %+v, want record-rollback without %q", ref, c.absent)
				}
				var b bytes.Buffer
				if err := PrintWaiverUses(rg.tree.root, rg.tree.lay, &b); err == nil || strings.Contains(err.Error(), c.absent) {
					t.Errorf("the printer's error is %v", err)
				}
				if got := readFile(t, rg.tree.usesPath()); got != file {
					t.Error("the file changed")
				}
			})
		}
		// A known kind with an unknown member is the canonical form's error,
		// which names the kind of the table and none of the member's text.
		_, err := decodeUses([]byte(`{"kind":"stop","note":"held-text-7f3a91"}`))
		if err == nil || strings.Contains(err.Error(), "held") {
			t.Errorf("an unknown member: %v", err)
		}
	})
}

func init() {
	// One stop line per launch, unit, signal and party that asked: a daemon
	// that keeps signalling a unit that outlives it grows no file. The signal
	// is delivered and answered as ever; only the line is not written again.
	addCase("waiver-uses", "StopsBounded", func(t *testing.T) {
		stops := func(rg *rig) int {
			n := 0
			for _, r := range rg.tree.usesRecords() {
				if _, ok := r.(*usesStop); ok {
					n++
				}
			}
			return n
		}
		rg := newRig(t)
		// Both holders outlive SIGTERM and SIGKILL, so every signal is
		// accepted again.
		_, lrec := testRecord(t, recOpts{epoch: 1, intent: 'a', act: rg.actSpec})
		_, crec := testRecord(t, recOpts{role: "p/coord/f", intent: 'c', parent: leadParent(), noDecide: true, act: rg.actSpec})
		for _, unit := range []string{lrec.Unit.Name, crec.Unit.Name} {
			rg.fake.SetProcs(unit, leadunit.ProcScript{Behavior: leadunit.SurviveKill})
		}
		l := rg.startLead(1, 'a')
		c := rg.startCoord(l)
		send := func(target started, sig string, times int) {
			t.Helper()
			for range times {
				ok, ref := rg.signal(target.line, target.holder, sig, target.state)
				rg.mustOK(ok, ref)
			}
		}
		round := func(stage string, want ...int) {
			t.Helper()
			before := rg.signals()
			send(l, "SIGTERM", 3)
			if got := stops(rg); got != want[0] {
				t.Errorf("%s: three SIGTERM leave %d stop lines, want %d", stage, got, want[0])
			}
			send(l, "SIGKILL", 2)
			if got := stops(rg); got != want[1] {
				t.Errorf("%s: two SIGKILL leave %d stop lines, want %d", stage, got, want[1])
			}
			send(c, "SIGTERM", 1)
			if got := stops(rg); got != want[2] {
				t.Errorf("%s: the coordinator's SIGTERM leaves %d stop lines, want %d", stage, got, want[2])
			}
			if got := rg.signals() - before; got != 6 {
				t.Errorf("%s: %d signals were delivered, want 6", stage, got)
			}
		}
		round("first", 1, 2, 3)
		// A restart replays the set: the same signals write nothing.
		rg.start()
		round("after a restart", 3, 3, 3)
		// The three lines are the three keys.
		var got []string
		for _, r := range rg.tree.usesRecords() {
			if s, ok := r.(*usesStop); ok {
				got = append(got, s.Unit+" "+s.Signal)
			}
		}
		if want := []string{l.holder + " SIGTERM", l.holder + " SIGKILL", c.holder + " SIGTERM"}; !reflect.DeepEqual(got, want) {
			t.Errorf("stop lines %q, want %q", got, want)
		}

		// A file written before the bound may hold repeats: it replays as
		// trusted, and takes a start.
		t.Run("repeats written before replay", func(t *testing.T) {
			rg := newRig(t)
			rg.useClock(usesT0)
			rg.appendUses(stopLine(), stopLine())
			if u := rg.restartAt(usesT0); u.degraded {
				t.Fatalf("degraded: %s", u.why)
			}
			rg.startLead(1, 'a')
			if got := rg.tree.usesKinds(); got != "stop,stop,waiver-seen,start" {
				t.Errorf("kinds %s", got)
			}
		})
	})
}
