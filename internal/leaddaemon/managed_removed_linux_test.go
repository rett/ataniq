package leaddaemon

import (
	"errors"
	"reflect"
	"testing"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// removedStates are the registry's shown states. A state added to the registry
// must be added here: leadregistry exports no list of them.
var removedStates = []leadregistry.State{
	leadregistry.StateDesired,
	leadregistry.StateStarting,
	leadregistry.StateReady,
	leadregistry.StateDegraded,
	leadregistry.StateStalled,
	leadregistry.StateStopping,
	leadregistry.StateStopped,
	leadregistry.StateEnded,
	leadregistry.StateUnknown,
}

// removedOutcomes are the registry's outcomes and the empty one, which no
// journal holds. The first two are open.
var removedOutcomes = []leadregistry.Outcome{
	"",
	leadregistry.OutcomePending,
	leadregistry.OutcomeLaunched,
	leadregistry.OutcomeAdopted,
	leadregistry.OutcomeFailed,
	leadregistry.OutcomeAbandoned,
	leadregistry.OutcomeExpiredUnsent,
}

// removedRegistry is the directory fixture with the registry's open dispatch
// entries, or the error of their read.
type removedRegistry struct {
	*directoryFixture
	open  []leadregistry.DispatchEntry
	err   error
	reads int
}

func (r *removedRegistry) OpenDispatches() ([]leadregistry.DispatchEntry, error) {
	r.reads++
	return r.open, r.err
}

// newRemovedFixture is the directory fixture with every lead at rest and the
// project alpha marked.
func newRemovedFixture(t *testing.T) (*DirectoryHandler, *removedRegistry) {
	t.Helper()
	h, f := newDirectoryFixture(t)
	for i := range f.entries {
		f.entries[i].Shown.State = leadregistry.StateStopped
		f.entries[i].Intent.Outcome = leadregistry.OutcomeFailed
	}
	reg := &removedRegistry{directoryFixture: f}
	h.registry = reg
	removedMark(h, nil, "alpha")
	return h, reg
}

// removedMark gives the handler the marked projects and the close set.
func removedMark(h *DirectoryHandler, closing func(leadrole.Role) bool, projects ...string) {
	set := map[string]bool{}
	for _, p := range projects {
		set[p] = true
	}
	h.setRemovedPorts(func(project string) bool { return set[project] }, closing)
}

func removedCoordinator(t *testing.T, project, feature string) leadrole.Role {
	t.Helper()
	role, err := leadrole.Coordinator(project, feature)
	if err != nil {
		t.Fatal(err)
	}
	return role
}

// removedRows reads the rows of the fixture's two projects, which must be
// there whatever is marked.
func removedRows(t *testing.T, h *DirectoryHandler, f *directoryFixture) (rows []clientapi.DirectoryRow, alpha, beta bool) {
	t.Helper()
	rows, err := h.rows(f.scope)
	if err != nil || len(rows) != 2 || rows[0].ProjectID != "alpha" || rows[1].ProjectID != "beta" {
		t.Fatalf("rows = %+v, %v, want alpha's and beta's", rows, err)
	}
	return rows, rows[0].Removed, rows[1].Removed
}

// removedCase is one shown state with no launch or with a launch's outcome.
type removedCase struct {
	state   leadregistry.State
	launch  bool
	outcome leadregistry.Outcome
	rest    bool
}

func (c removedCase) set(e *leadregistry.Entry, project string) {
	e.Shown.State, e.Intent = c.state, nil
	if c.launch {
		e.Intent = dv2Launch(project, 7)
		e.Intent.Outcome = c.outcome
	}
}

// removedCases are every state with no launch and with every outcome. The three
// states at rest are written out here, apart from the code's list.
func removedCases() []removedCase {
	var out []removedCase
	for _, s := range removedStates {
		rest := s == "stopped" || s == "ended" || s == "desired"
		out = append(out, removedCase{state: s, rest: rest})
		for i, o := range removedOutcomes {
			out = append(out, removedCase{state: s, launch: true, outcome: o, rest: rest && i >= 2})
		}
	}
	return out
}

func TestDirectoryRemovedAtRestOnly(t *testing.T) {
	seen := 0
	for _, c := range removedCases() {
		h, f := newRemovedFixture(t)
		c.set(f.entry(t, "alpha"), "alpha")
		c.set(f.entry(t, "beta"), "beta")
		if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha != c.rest || beta {
			t.Errorf("lead %+v: alpha removed %t, beta removed %t", c, alpha, beta)
		}
		if c.rest {
			seen++
		}
	}
	if seen != 3*6 {
		t.Errorf("%d cases at rest, want the three states with no launch and with five settled outcomes", seen)
	}
	// The same rule for a coordinator of the project, whoever manages it, while
	// the lead is stopped.
	for _, manager := range []leadregistry.Manager{leadregistry.ManagerAtaniq, leadregistry.ManagerTmux} {
		for _, c := range removedCases() {
			h, f := newRemovedFixture(t)
			co := leadregistry.Entry{Role: removedCoordinator(t, "alpha", "feature"), Manager: manager, Epoch: 7}
			c.set(&co, "alpha")
			f.entries = append(f.entries, co)
			if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha != c.rest || beta {
				t.Errorf("coordinator of %q %+v: alpha removed %t, beta removed %t", manager, c, alpha, beta)
			}
			// Another project's coordinator is of no concern.
			f.entries[len(f.entries)-1].Role = removedCoordinator(t, "beta", "feature")
			if _, alpha, beta := removedRows(t, h, f.directoryFixture); !alpha || beta {
				t.Errorf("beta's coordinator %+v: alpha removed %t, beta removed %t", c, alpha, beta)
			}
		}
	}
	// Without the ports no row is marked.
	h, f := newRemovedFixture(t)
	h.setRemovedPorts(nil, nil)
	if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha || beta {
		t.Error("a row is marked without the ports")
	}
}

func TestDirectoryRemovedNeverDropsARow(t *testing.T) {
	marked := 0
	for _, c := range removedCases() {
		h, f := newRemovedFixture(t)
		c.set(f.entry(t, "alpha"), "alpha")
		co := leadregistry.Entry{Role: removedCoordinator(t, "beta", "feature"), Manager: leadregistry.ManagerAtaniq, Epoch: 7}
		c.set(&co, "beta")
		f.entries = append(f.entries, co)
		removedMark(h, nil)
		plain, _, _ := removedRows(t, h, f.directoryFixture)
		removedMark(h, nil, "alpha", "beta", "private", "nowhere")
		with, alpha, beta := removedRows(t, h, f.directoryFixture)
		for i := range with {
			if with[i].Target != plain[i].Target {
				t.Errorf("%+v: row %d has the target %q, want %q", c, i, with[i].Target, plain[i].Target)
			}
			with[i].Removed = false
		}
		if !reflect.DeepEqual(with, plain) {
			t.Errorf("%+v: the mark changes another member:\n with    %+v\n without %+v", c, with, plain)
		}
		if alpha && beta {
			marked++
		}
	}
	if marked == 0 {
		t.Error("no case had both rows marked")
	}
}

func TestDirectoryRemovedOpenDispatch(t *testing.T) {
	entry := func(role leadrole.Role) leadregistry.DispatchEntry {
		return leadregistry.DispatchEntry{Role: role, Stage: leadregistry.StageRequested}
	}
	for name, c := range map[string]struct {
		open []leadregistry.DispatchEntry
		err  error
		want bool
	}{
		"none":                    {want: true},
		"the lead's":              {open: []leadregistry.DispatchEntry{entry(mrRole(t, "alpha"))}},
		"a coordinator's":         {open: []leadregistry.DispatchEntry{entry(removedCoordinator(t, "alpha", "feature"))}},
		"another project's":       {open: []leadregistry.DispatchEntry{entry(mrRole(t, "beta")), entry(removedCoordinator(t, "beta", "feature"))}, want: true},
		"another's and its own":   {open: []leadregistry.DispatchEntry{entry(mrRole(t, "beta")), entry(mrRole(t, "alpha"))}},
		"a read that fails":       {err: errors.New("fixture: no reading")},
		"entries beside an error": {open: []leadregistry.DispatchEntry{entry(mrRole(t, "beta"))}, err: errors.New("fixture: no reading")},
	} {
		h, f := newRemovedFixture(t)
		f.open, f.err = c.open, c.err
		if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha != c.want || beta {
			t.Errorf("%s: alpha removed %t, beta removed %t", name, alpha, beta)
		}
	}
	h, f := newRemovedFixture(t)
	h.registry = f.directoryFixture
	if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha || beta {
		t.Error("a row is marked over a registry that cannot say what is open")
	}
	// One read for all marked projects, and none without one.
	h, f = newRemovedFixture(t)
	removedMark(h, nil, "alpha", "beta")
	if _, alpha, beta := removedRows(t, h, f.directoryFixture); !alpha || !beta || f.reads != 1 {
		t.Errorf("two marked projects: alpha %t, beta %t, %d reads of the open entries, want one", alpha, beta, f.reads)
	}
	removedMark(h, nil, "private")
	if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha || beta || f.reads != 1 {
		t.Errorf("no marked row: alpha %t, beta %t, %d reads of the open entries, want no other", alpha, beta, f.reads)
	}
}

func TestDirectoryRemovedClosing(t *testing.T) {
	co := removedCoordinator(t, "alpha", "feature")
	for name, c := range map[string]struct {
		closing func(leadrole.Role) bool
		want    bool
	}{
		"no close set":          {nil, true},
		"an empty close set":    {func(leadrole.Role) bool { return false }, true},
		"the lead":              {func(r leadrole.Role) bool { return r == mrRole(t, "alpha") }, false},
		"a coordinator":         {func(r leadrole.Role) bool { return r == co }, false},
		"another project's":     {func(r leadrole.Role) bool { return r.Project() == "beta" }, true},
		"a role with no launch": {func(r leadrole.Role) bool { return r == removedCoordinator(t, "alpha", "unlisted") }, true},
	} {
		h, f := newRemovedFixture(t)
		for _, role := range []leadrole.Role{co, removedCoordinator(t, "beta", "feature")} {
			f.entries = append(f.entries, leadregistry.Entry{Role: role, Manager: leadregistry.ManagerAtaniq,
				Shown: leadregistry.Shown{State: leadregistry.StateDesired}})
		}
		removedMark(h, c.closing, "alpha")
		if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha != c.want || beta {
			t.Errorf("closing %s: alpha removed %t, beta removed %t", name, alpha, beta)
		}
	}
}

func TestDirectoryRemovedListingHash(t *testing.T) {
	h, f := newRemovedFixture(t)
	target := func() string {
		t.Helper()
		_, first, err := h.listing(f.scope)
		_, again, err2 := h.listing(f.scope)
		if err := errors.Join(err, err2); err != nil || first != again {
			t.Fatalf("the listing's target is not stable: %q, %q, %v", first, again, err)
		}
		return first
	}
	marked := target()
	removedMark(h, nil)
	plain := target()
	if marked == plain {
		t.Error("the marked and the unmarked listing have one target")
	}
	// A mark that shows on no row leaves the listing as it was.
	f.entry(t, "alpha").Shown.State = leadregistry.StateReady
	running := target()
	removedMark(h, nil, "alpha")
	if got := target(); got != running || got != plain {
		t.Errorf("the mark of a running project moves the listing: %q, %q, %q", got, running, plain)
	}
}
