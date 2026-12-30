//go:build linux && ataniq_devlaunch

package leaddaemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/assignment/launchrec"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/leadunit"
	"ataniq/internal/unitid"
)

// retireRig is a composed daemon whose drive has a fake lifecycle with the
// retire. The registry is prepared before the daemon opens it.
type retireRig struct {
	t *testing.T
	x *mrRun
	m *managedDaemon
	l *retireDVLife
	// tree is the sandbox inputs folder, with nothing in it.
	tree removedTree
}

func newRetireRig(t *testing.T, prepare func(r *mrRig)) *retireRig {
	t.Helper()
	r := newMRRig(t)
	prepare(r)
	x := newMRRun(t, r)
	withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
	x.cfg.EUID = func() int { return mrDaemonUID }
	tree := newRemovedTree(t, &x.cfg)
	m := composeDeskFixture(t, x)
	l := &retireDVLife{dvLife: &dvLife{}}
	m.drive.life = l
	m.drive.bootID = func() (string, error) { return mrBoot, nil }
	return &retireRig{t: t, x: x, m: m, l: l, tree: tree}
}

// retire asks for the project's retire and returns its answer and the journal
// lines of the call.
func (f *retireRig) retire(project string) (AdminRetired, []string, error) {
	f.t.Helper()
	before := f.x.log.String()
	var res AdminRetired
	err := adCall(f.t, f.m.admin, AdminRetire, AdminRetireParams{project}, &res)
	log := strings.TrimSuffix(strings.TrimPrefix(f.x.log.String(), before), "\n")
	if log == "" {
		return res, nil, err
	}
	return res, strings.Split(log, "\n"), err
}

// want is a retire that must answer res.
func (f *retireRig) want(project string, want AdminRetired) []string {
	f.t.Helper()
	got, lines, err := f.retire(project)
	if err != nil || !reflect.DeepEqual(got, want) {
		f.t.Fatalf("retire %s: %+v, %v, want %+v\njournal %q", project, got, err, want, lines)
	}
	return lines
}

// refused is a retire that must be refused with the log code, one line and no
// call of the lifecycle.
func (f *retireRig) refused(project, code string) {
	f.t.Helper()
	asked := len(f.l.calls())
	_, lines, err := f.retire(project)
	if adWord(err) != "retire-refused" || len(lines) != 1 || lines[0] != "ataniqd: managed retire: refused "+code {
		f.t.Fatalf("retire %s: %v, journal %q, want %s", project, err, lines, code)
	}
	if n := len(f.l.calls()); n != asked {
		f.t.Fatalf("a refused retire asked %d times", n-asked)
	}
}

// asked are the launches of each call of the lifecycle's retire.
func (f *retireRig) asked() [][]assignment.LaunchID {
	var out [][]assignment.LaunchID
	for _, ts := range f.l.calls() {
		out = append(out, retireIDs(ts))
	}
	return out
}

// beginRole begins the next launch of a lead or of a coordinator, which lives
// under its lead's current launch. The home signs no coordinator's start for
// this daemon yet, so the record is made here.
func beginRole(r *mrRig, role leadrole.Role) leadregistry.Intent {
	r.t.Helper()
	line := r.record(role.Project(), func(rec *launchrec.Record) {
		if role.Kind() != leadrole.KindCoordinator {
			return
		}
		e, err := r.reg.Get(role)
		lead, err2 := r.reg.Get(role.Parent())
		if err := errors.Join(err, err2); err != nil || lead.Intent == nil {
			r.t.Fatalf("a launch of %s: %v, its lead's %v", role, err, lead.Intent)
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s#%d", role, e.Epoch+1)))
		rec.Role, rec.RoleEpoch, rec.LaunchIntent, rec.Supersedes = role.String(), e.Epoch+1, hex.EncodeToString(sum[:16]), nil
		rec.Parent = &launchrec.Parent{RoleEpoch: lead.Intent.Epoch, LaunchIntent: lead.Intent.ID}
		if in := e.Intent; in != nil {
			rec.Supersedes = &launchrec.Supersedes{RoleEpoch: in.Epoch, LaunchIntent: in.ID, Outcome: string(in.Outcome)}
		}
	})
	in, err := r.reg.BeginLaunchBound(role, line)
	if err != nil {
		r.t.Fatalf("BeginLaunchBound(%s): %v", role, err)
	}
	return in
}

// showRole gives the role's launch its outcome and the role its state.
func showRole(r *mrRig, role leadrole.Role, in leadregistry.Intent, o leadregistry.Outcome, s leadregistry.State) {
	r.t.Helper()
	var ev leadregistry.UnitEvidence
	if o == leadregistry.OutcomeLaunched {
		ev = leadregistry.UnitEvidence{InvocationID: "inv-1", ControlGroupPath: "/test.slice/holder.service"}
	}
	_, err := r.reg.RecordOutcomeWith(role, in.ID, in.Epoch, o, ev, leadregistry.OutcomeOptions{})
	if err == nil {
		err = stateRole(r, role, in.Epoch, s)
	}
	if err != nil {
		r.t.Fatalf("%s %s: %v", role, s, err)
	}
}

func stateRole(r *mrRig, role leadrole.Role, epoch uint64, s leadregistry.State) error {
	c := leadregistry.StateChange{Epoch: epoch, Expected: leadregistry.NoExpectation(), State: s,
		Evidence: leadregistry.EvidenceObservation, Reason: leadregistry.Reason{Code: "test-setup", Detail: "set by the test"}}
	if s == leadregistry.StateStopped || s == leadregistry.StateEnded {
		c.Proof = "the fixture's proof"
	}
	_, err := r.reg.SetState(role, c)
	return err
}

// stoppedRole gives the role n launches, each closed, and leaves it stopped.
func stoppedRole(r *mrRig, role leadrole.Role, n int) []assignment.LaunchID {
	r.t.Helper()
	var out []assignment.LaunchID
	for range n {
		in := beginRole(r, role)
		showRole(r, role, in, leadregistry.OutcomeFailed, leadregistry.StateStopped)
		out = append(out, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID})
	}
	return out
}

// retireProject is a stopped lead and a stopped coordinator of project, each
// with n launches.
func retireProject(r *mrRig, project string, n int) (lead, co []assignment.LaunchID) {
	r.t.Helper()
	leadRole := r.define(project)
	coRole := r.defineCoordinator(project, "feature")
	lead = stoppedRole(r, leadRole, 1)
	co = stoppedRole(r, coRole, n)
	return append(lead, stoppedRole(r, leadRole, n-1)...), co
}

func TestManagedRetire(t *testing.T) {
	t.Run("RetiresEveryRoleOfTheProject", func(t *testing.T) {
		var lead, co []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) { lead, co = retireProject(r, "sample", 2) })
		f.tree.folder("sample")
		before, err := f.m.reg.Revision()
		if err != nil {
			t.Fatal(err)
		}
		lines := f.want("sample", AdminRetired{Retired: 4, Codes: []string{}})
		want := [][]assignment.LaunchID{{co[1], co[0]}, {lead[1], lead[0]}}
		if got := f.asked(); !reflect.DeepEqual(got, want) {
			t.Fatalf("asked %v, want the coordinator's launches, then the lead's: %v", got, want)
		}
		if last := lines[len(lines)-1]; len(lines) != 5 || last != "ataniqd: managed retire of sample (admin): 4 retired, 0 left, removed no" {
			t.Fatalf("journal %q", lines)
		}
		if after, err := f.m.reg.Revision(); err != nil || after != before {
			t.Fatalf("the registry moved from %d to %d, %v", before, after, err)
		}
		// What was retired is remembered.
		f.want("sample", AdminRetired{Codes: []string{}})
		if n := len(f.asked()); n != 2 {
			t.Fatalf("%d calls after a second retire, want the first one's two", n)
		}
	})

	t.Run("DesiredIsAccepted", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) {
			role := r.define("sample")
			ids := stoppedRole(r, role, 1)
			if err := stateRole(r, role, ids[0].Epoch, leadregistry.StateDesired); err != nil {
				t.Fatal(err)
			}
			r.defineCoordinator("sample", "feature") // never started
		})
		f.want("sample", AdminRetired{Retired: 1, Codes: []string{}})
	})

	t.Run("OpenRoleRefusesBeforeAnyCall", func(t *testing.T) {
		running := func(r *mrRig, role leadrole.Role) {
			showRole(r, role, beginRole(r, role), leadregistry.OutcomeLaunched, leadregistry.StateReady)
		}
		none := func(*mrRig) {}
		for name, c := range map[string]struct {
			prepare func(r *mrRig)
			compose func(f *retireRig)
		}{
			"a running lead":        {prepare: func(r *mrRig) { running(r, mrRole(t, "sample")) }},
			"a running coordinator": {prepare: func(r *mrRig) { running(r, coordinator(t, "sample", "feature")) }},
			"a pending launch":      {prepare: func(r *mrRig) { beginRole(r, coordinator(t, "sample", "feature")) }},
			"an open dispatch entry": {prepare: func(r *mrRig) {
				role := mrRole(t, "sample")
				in := beginRole(r, role)
				if _, err := r.reg.RecordDispatch(role, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID}, unitid.Holder,
					leadregistry.DispatchChange{Stage: leadregistry.StageRequested}); err != nil {
					t.Fatal(err)
				}
				showRole(r, role, in, leadregistry.OutcomeFailed, leadregistry.StateStopped)
			}},
			"an unreadable open list": {prepare: none, compose: func(f *retireRig) {
				f.m.dir.registry = unreadableDispatches{f.m.reg}
			}},
			"a role in the close set": {prepare: none, compose: func(f *retireRig) {
				f.m.drive.closer.pend(coordinator(t, "sample", "feature"), assignment.LaunchID{Epoch: 1, Intent: "1"}, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
			}},
		} {
			t.Run(name, func(t *testing.T) {
				f := newRetireRig(t, func(r *mrRig) {
					retireProject(r, "sample", 1)
					c.prepare(r)
				})
				if c.compose != nil {
					c.compose(f)
				}
				f.refused("sample", "role-open")
			})
		}
	})

	// The lifecycle looks again under the role's lock.
	t.Run("RoleOpenedMeanwhile", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) { retireProject(r, "sample", 1) })
		f.l.answer = func(context.Context, []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			return nil, leadlifecycle.ErrRoleOpen
		}
		_, lines, err := f.retire("sample")
		if adWord(err) != "retire-refused" || len(lines) != 2 || lines[1] != "ataniqd: managed retire: refused role-open" || len(f.asked()) != 1 {
			t.Fatalf("%v, journal %q, %d calls", err, lines, len(f.asked()))
		}
	})

	t.Run("OtherProjectUntouched", func(t *testing.T) {
		var lead, co []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) {
			lead, co = retireProject(r, "sample", 1)
			retireProject(r, "other", 2)
			// The other project runs, which does not refuse this one.
			role := mrRole(t, "other")
			showRole(r, role, beginRole(r, role), leadregistry.OutcomeLaunched, leadregistry.StateReady)
		})
		f.want("sample", AdminRetired{Retired: 2, Codes: []string{}})
		if got, want := f.asked(), [][]assignment.LaunchID{co, lead}; !reflect.DeepEqual(got, want) {
			t.Fatalf("asked %v, want only the project's %v", got, want)
		}
	})

	t.Run("LeftAndCodes", func(t *testing.T) {
		var lead, co []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) { lead, co = retireProject(r, "sample", 9) })
		f.l.answer = retireByLaunch(map[assignment.LaunchID]string{lead[1]: "still-open"})
		lines := f.want("sample", AdminRetired{Retired: 17, Left: 1, Codes: []string{"still-open"}})
		if last := lines[len(lines)-1]; last != "ataniqd: managed retire of sample (admin): 17 retired, 1 left, removed no" {
			t.Fatalf("journal ends with %q", last)
		}
		// Only what was left is asked again. A strict client reads [] and not
		// null: the empty list is not nil.
		f.l.answer = nil
		f.want("sample", AdminRetired{Retired: 1, Codes: []string{}})
		if got, want := f.asked()[2:], [][]assignment.LaunchID{{lead[1]}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("asked again %v, want %v", got, want)
		}

		// The codes are distinct, sorted and at most 16.
		f = newRetireRig(t, func(r *mrRig) { lead, co = retireProject(r, "sample", 9) })
		codes := map[assignment.LaunchID]string{}
		var want []string
		for i, id := range append(append([]assignment.LaunchID{}, lead...), co...) {
			code := fmt.Sprintf("code-%02d", max(i, 1))
			codes[id] = code
			if i > 0 && len(want) < 16 {
				want = append(want, code)
			}
		}
		f.l.answer = retireByLaunch(codes)
		f.want("sample", AdminRetired{Left: 18, Codes: want})
	})

	// A launch the launcher refuses for good is in neither count: only the
	// journal has its code, once.
	t.Run("RefusedForGoodIsNotCounted", func(t *testing.T) {
		var lead, co []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) { lead, co = retireProject(r, "sample", 1) })
		f.tree.folder("sample")
		f.l.answer = retireByLaunch(map[assignment.LaunchID]string{co[0]: "bad-signature"})
		lines := f.want("sample", AdminRetired{Retired: 1, Codes: []string{}})
		want := []string{
			fmt.Sprintf("ataniqd: managed retire of sample/coord/feature, launch %d/%s (admin): bad-signature", co[0].Epoch, co[0].Intent),
			fmt.Sprintf("ataniqd: managed retire of sample/lead, launch %d/%s (admin): retired", lead[0].Epoch, lead[0].Intent),
			"ataniqd: managed retire of sample (admin): 1 retired, 0 left, removed no",
		}
		if !reflect.DeepEqual(lines, want) {
			t.Fatalf("journal %q, want %q", lines, want)
		}
		lines = f.want("sample", AdminRetired{Codes: []string{}})
		if n := len(f.asked()); n != 2 || len(lines) != 1 {
			t.Fatalf("%d calls after a second retire, want the first one's two; journal %q", n, lines)
		}
	})

	t.Run("UnansweredReportsWhatWasDone", func(t *testing.T) {
		bound := adminRetireTimeout
		adminRetireTimeout = 50 * time.Millisecond
		t.Cleanup(func() { adminRetireTimeout = bound })
		f := newRetireRig(t, func(r *mrRig) { retireProject(r, "sample", 3) })
		f.l.answer = func(ctx context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			if end, ok := ctx.Deadline(); !ok || time.Until(end) > adminRetireTimeout {
				t.Errorf("the retire's context ends at %v (%t), want within the operation's time", end, ok)
			}
			<-ctx.Done()
			return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Retired: true}, {Launch: ts[1].Launch, Code: "unavailable"}},
				fmt.Errorf("%w: %w", leadunit.ErrUnavailable, ctx.Err())
		}
		// Left are the coordinator's unanswered launch, its launch with no
		// outcome and the three of the lead, which is not asked.
		f.want("sample", AdminRetired{Retired: 1, Left: 5, Codes: []string{"unavailable"}})
		if n := len(f.asked()); n != 1 {
			t.Fatalf("%d calls, want the coordinator's alone", n)
		}
		// A second retire asks again.
		adminRetireTimeout, f.l.answer = bound, nil
		f.want("sample", AdminRetired{Retired: 5, Codes: []string{}})
	})

	t.Run("CodedUnavailableIsLeft", func(t *testing.T) {
		var lead []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) { lead, _ = retireProject(r, "sample", 1) })
		f.l.answer = func(_ context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			if ts[0].Launch == lead[0] {
				return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Retired: true}}, nil
			}
			return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Code: "unavailable"}}, fmt.Errorf("the fake: %w", leadunit.ErrUnavailable)
		}
		f.want("sample", AdminRetired{Retired: 1, Left: 1, Codes: []string{"unavailable"}})
	})

	// A role whose retire could read nothing was not asked: its launches are
	// left, and not silently none.
	t.Run("NothingReadIsLeft", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) { retireProject(r, "sample", 2) })
		boot := f.m.drive.bootID
		f.m.drive.bootID = func() (string, error) { return "", errors.New("fixture: no reading") }
		f.want("sample", AdminRetired{Left: 4, Codes: []string{"not-read"}})
		if n := len(f.asked()); n != 0 {
			t.Fatalf("%d calls without the boot", n)
		}
		// The registry closes while the coordinator's launches are asked.
		f.m.drive.bootID = boot
		f.l.answer = func(ctx context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			f.m.reg.Close()
			return retireByLaunch(nil)(ctx, ts)
		}
		f.want("sample", AdminRetired{Retired: 2, Left: 2, Codes: []string{"not-read"}})
		f.refused("sample", "registry-refused")
	})

	t.Run("ReloadsTheMark", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) { retireProject(r, "alpha", 1) })
		row := func() bool {
			t.Helper()
			rows := f.m.rowsOf(f.x.r.owner())
			if len(rows) != 1 || rows[0].ProjectID != "alpha" {
				t.Fatalf("rows = %+v, want alpha's", rows)
			}
			return rows[0].Removed
		}
		f.tree.folder("alpha")
		f.want("alpha", AdminRetired{Retired: 2, Codes: []string{}})
		if row() {
			t.Fatal("the row is marked without a mark")
		}
		f.tree.put("alpha", "lead.removed", nil)
		if row() {
			t.Fatal("the mark was read before the retire")
		}
		lines := f.want("alpha", AdminRetired{Codes: []string{}, Removed: true})
		if !row() || len(lines) != 1 || lines[0] != "ataniqd: managed retire of alpha (admin): 0 retired, 0 left, removed yes" {
			t.Fatalf("the row is marked: %t, journal %q", row(), lines)
		}
		if err := os.Remove(filepath.Join(f.tree.dir, "alpha", "lead.removed")); err != nil {
			t.Fatal(err)
		}
		f.want("alpha", AdminRetired{Codes: []string{}})
		if row() {
			t.Fatal("the row kept the mark")
		}
	})

	t.Run("NoProjectLaunches", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) {
			r.define("sample")
			retireProject(r, "other", 1)
		})
		f.tree.folder("sample")
		f.tree.put("sample", "lead.removed", nil)
		f.want("sample", AdminRetired{Codes: []string{}, Removed: true})
		if n := len(f.asked()); n != 0 {
			t.Fatalf("%d calls for a project without a launch", n)
		}
	})

	t.Run("UnknownProjectIsRefused", func(t *testing.T) {
		f := newRetireRig(t, func(r *mrRig) { retireProject(r, "sample", 1) })
		f.refused("simple", "unknown-project")
		for _, name := range []string{"", "No/Name", "scratch-sample", "throwaway-sample"} {
			f.refused(name, "key-refused")
		}
		// A lifecycle that cannot retire would answer "retired 0".
		f.m.drive.life = f.l.dvLife
		f.refused("sample", "no-drive")
		f.m.drive = nil
		f.refused("sample", "no-drive")
	})

	t.Run("LogsCodesOnly", func(t *testing.T) {
		const secret = "QX-launcher-text-41be"
		var lead, co []assignment.LaunchID
		f := newRetireRig(t, func(r *mrRig) { lead, co = retireProject(r, "sample", 1) })
		f.tree.folder("sample")
		f.l.answer = func(_ context.Context, ts []leadlifecycle.RetireTarget) ([]leadlifecycle.RetireOutcome, error) {
			return []leadlifecycle.RetireOutcome{{Launch: ts[0].Launch, Code: "unavailable"}}, fmt.Errorf("%w: %s", leadunit.ErrUnavailable, secret)
		}
		lines := f.want("sample", AdminRetired{Left: 2, Codes: []string{"unavailable"}})
		want := []string{
			fmt.Sprintf("ataniqd: managed retire of sample/coord/feature, launch %d/%s (admin): unavailable", co[0].Epoch, co[0].Intent),
			fmt.Sprintf("ataniqd: managed retire of sample/lead, launch %d/%s (admin): unavailable", lead[0].Epoch, lead[0].Intent),
			"ataniqd: managed retire of sample (admin): 0 retired, 2 left, removed no",
		}
		if !reflect.DeepEqual(lines, want) {
			t.Fatalf("journal %q, want %q", lines, want)
		}
		// Nothing of a refused request reaches the journal.
		f.refused(secret+"/\n", "key-refused")
		before := f.x.log.String()
		err := adCall(t, f.m.admin, AdminRetire, map[string]string{"project": "sample", secret: secret}, &AdminRetired{})
		if log := strings.TrimPrefix(f.x.log.String(), before); adWord(err) != AdminMalformed || log != "ataniqd: managed retire: refused malformed\n" {
			t.Fatalf("a malformed request: %v, journal %q", err, log)
		}
	})
}
