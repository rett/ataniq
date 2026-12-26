package leaddaemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadlifecycle"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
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
			co := leadregistry.Entry{Role: coordinator(t, "alpha", "feature"), Manager: manager, Epoch: 7}
			c.set(&co, "alpha")
			f.entries = append(f.entries, co)
			if _, alpha, beta := removedRows(t, h, f.directoryFixture); alpha != c.rest || beta {
				t.Errorf("coordinator of %q %+v: alpha removed %t, beta removed %t", manager, c, alpha, beta)
			}
			// Another project's coordinator is of no concern.
			f.entries[len(f.entries)-1].Role = coordinator(t, "beta", "feature")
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
		co := leadregistry.Entry{Role: coordinator(t, "beta", "feature"), Manager: leadregistry.ManagerAtaniq, Epoch: 7}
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
		"a coordinator's":         {open: []leadregistry.DispatchEntry{entry(coordinator(t, "alpha", "feature"))}},
		"another project's":       {open: []leadregistry.DispatchEntry{entry(mrRole(t, "beta")), entry(coordinator(t, "beta", "feature"))}, want: true},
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
	co := coordinator(t, "alpha", "feature")
	for name, c := range map[string]struct {
		closing func(leadrole.Role) bool
		want    bool
	}{
		"no close set":          {nil, true},
		"an empty close set":    {func(leadrole.Role) bool { return false }, true},
		"the lead":              {func(r leadrole.Role) bool { return r == mrRole(t, "alpha") }, false},
		"a coordinator":         {func(r leadrole.Role) bool { return r == co }, false},
		"another project's":     {func(r leadrole.Role) bool { return r.Project() == "beta" }, true},
		"a role with no launch": {func(r leadrole.Role) bool { return r == coordinator(t, "alpha", "unlisted") }, true},
	} {
		h, f := newRemovedFixture(t)
		for _, role := range []leadrole.Role{co, coordinator(t, "beta", "feature")} {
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

// removedTree is a sandbox inputs folder below a private root, read by the
// production rule with the test's own uid.
type removedTree struct {
	t   *testing.T
	dir string
}

// newRemovedTree gives the configuration an empty inputs folder. The modes are
// set apart from the umask, which must not break the rule.
func newRemovedTree(t *testing.T, cfg *ManagedConfig) removedTree {
	t.Helper()
	root := t.TempDir()
	cfg.SandboxInputs = "/inputs"
	cfg.inputsRule = &managedprovision.Rule{Root: root, Owner: uint32(os.Getuid())}
	x := removedTree{t: t, dir: filepath.Join(root, "inputs")}
	if err := errors.Join(os.Chmod(root, 0o755), os.Mkdir(x.dir, 0o700), os.Chmod(x.dir, 0o700)); err != nil {
		t.Fatal(err)
	}
	return x
}

func (x removedTree) folder(project string) {
	x.t.Helper()
	p := filepath.Join(x.dir, project)
	if err := errors.Join(os.Mkdir(p, 0o700), os.Chmod(p, 0o700)); err != nil {
		x.t.Fatal(err)
	}
}

func (x removedTree) put(project, name string, data []byte) {
	x.t.Helper()
	p := filepath.Join(x.dir, project, name)
	if err := errors.Join(os.WriteFile(p, data, 0o600), os.Chmod(p, 0o644)); err != nil {
		x.t.Fatal(err)
	}
}

// removedLines are the journal's lines on removed marks.
func removedLines(log string) []string {
	var out []string
	for _, line := range strings.Split(log, "\n") {
		if strings.Contains(line, "removed mark") {
			out = append(out, line)
		}
	}
	return out
}

// defineCoordinator defines a coordinator of project, run by ataniq, with the
// project's home row.
func (r *mrRig) defineCoordinator(project, feature string) leadrole.Role {
	r.t.Helper()
	role := coordinator(r.t, project, feature)
	a := leadregistry.Assignment{Head: r.head(project), PublicDigest: mrHex("1d2c3b4a"),
		Ledger: leadregistry.LedgerRef{Digest: mrHex("9a8b7c6d"), LedgerID: mrLedger, Sequence: 5}}
	if _, err := r.reg.DefineBound(role, leadregistry.ManagerAtaniq, mrProfile(), a); err != nil {
		r.t.Fatalf("DefineBound(%s): %v", role, err)
	}
	return role
}

func TestRemovedMarksLoad(t *testing.T) {
	t.Run("composed", func(t *testing.T) {
		r := newMRRig(t)
		projects := []string{"both", "gone", "linked", "loose", "missing", "unmarked"}
		for _, p := range projects {
			r.define(p)
		}
		// A coordinator gives its project no second reading: loose has one line.
		r.defineCoordinator("loose", "feature")
		x := newMRRun(t, r)
		tree := newRemovedTree(t, &x.cfg)
		for _, p := range projects {
			if p != "missing" {
				tree.folder(p)
			}
			if p != "missing" && p != "unmarked" {
				tree.put(p, "lead.removed", nil)
			}
		}
		tree.put("both", "lead.json", []byte("an inputs file is not read here"))
		tree.put("loose", "lead.removed", []byte("x"))
		if err := os.Symlink("nowhere", filepath.Join(tree.dir, "linked", "lead.json")); err != nil {
			t.Fatal(err)
		}
		m := composeDeskFixture(t, x)
		for _, p := range projects {
			if got := m.removed.has(p); got != (p == "gone") {
				t.Errorf("%s is marked: %t", p, got)
			}
		}
		// No line for the three good readings, and no path in the others'.
		want := []string{
			"ataniqd: removed mark of linked: not read: inputs-rule",
			"ataniqd: removed mark of loose: not read: mark-rule",
			"ataniqd: removed mark of missing: not read: mark-rule",
		}
		got := removedLines(x.log.String())
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("journal lines %q, want %q", got, want)
		}

		// A registry that cannot be read leaves the set empty.
		before := x.log.String()
		m.removed = newRemovedMarks(m.cfg.projectRemoved, m.logf)
		m.reg.Close()
		m.loadRemoved()
		if log := strings.TrimPrefix(x.log.String(), before); m.removed.has("gone") ||
			log != "ataniqd: removed marks: not read: the registry cannot be read\n" {
			t.Errorf("a closed registry: marked %t, journal %q", m.removed.has("gone"), log)
		}
	})
	t.Run("no inputs folder", func(t *testing.T) {
		r := newMRRig(t)
		r.define("gone")
		x := newMRRun(t, r)
		if x.cfg.SandboxInputs != "" {
			t.Fatalf("the fixture has the inputs folder %q", x.cfg.SandboxInputs)
		}
		m := composeDeskFixture(t, x)
		if got := removedLines(x.log.String()); m.removed.has("gone") || len(got) != 0 {
			t.Errorf("marked %t, journal lines %q", m.removed.has("gone"), got)
		}
	})
	t.Run("a path that cannot be made", func(t *testing.T) {
		cfg := ManagedConfig{SandboxInputs: "inputs"}
		if marked, code := cfg.projectRemoved("gone"); marked || code != planInputsRole {
			t.Errorf("a relative folder: %t, %q", marked, code)
		}
		cfg.SandboxInputs = "/inputs"
		if marked, code := cfg.projectRemoved("No/Name"); marked || code != planInputsRole {
			t.Errorf("a bad project: %t, %q", marked, code)
		}
	})
	t.Run("the set", func(t *testing.T) {
		answer, code, during := true, "", func() {}
		var log strings.Builder
		s := newRemovedMarks(func(string) (bool, string) { during(); return answer, code },
			func(format string, a ...any) { fmt.Fprintf(&log, format+"\n", a...) })
		s.reload("gone")
		if !s.has("gone") || s.has("other") {
			t.Errorf("after a reload: gone %t, other %t", s.has("gone"), s.has("other"))
		}
		answer = false
		if s.reload("gone"); s.has("gone") {
			t.Error("a reload that finds no mark keeps the project")
		}
		// The check read the folder before the inputs file came back.
		answer, during = true, func() { s.clear("gone") }
		if s.reload("gone"); s.has("gone") {
			t.Error("a clear during the check loses to its answer")
		}
		during = func() { s.clear("other") }
		if s.reload("gone"); !s.has("gone") {
			t.Error("another project's clear during the check wins")
		}
		during = func() {}
		if s.clear("gone"); s.has("gone") {
			t.Error("a clear keeps the project")
		}
		if s.reload("gone"); !s.has("gone") {
			t.Error("a reload after a clear is not stored")
		}
		if log.Len() != 0 {
			t.Errorf("journal %q without a fault", log.String())
		}
		answer, code = false, "mark-rule"
		if s.reload("a\nb"); log.String() != `removed mark of a\nb: not read: mark-rule`+"\n" {
			t.Errorf("journal %q", log.String())
		}
	})
	t.Run("overlapping reloads", func(t *testing.T) {
		// The first check reads the mark and is slow to answer. The mark goes
		// meanwhile, and the second check finds none.
		var checks atomic.Int32
		reading, answer := make(chan struct{}), make(chan struct{})
		s := newRemovedMarks(func(string) (bool, string) {
			if checks.Add(1) > 1 {
				return false, ""
			}
			close(reading)
			<-answer
			return true, ""
		}, t.Logf)
		first, second := make(chan struct{}), make(chan struct{})
		go func() { defer close(first); s.reload("gone") }()
		<-reading
		go func() { defer close(second); s.reload("gone") }()
		// Reloads that did not wait for each other would store the second
		// answer here, and the first one over it.
		select {
		case <-second:
			t.Error("the second reload did not wait for the first")
		case <-time.After(100 * time.Millisecond):
		}
		// The desk does not wait for a reload that reads.
		if s.has("gone") {
			t.Error("marked before any answer")
		}
		close(answer)
		<-first
		<-second
		if n := checks.Load(); n != 2 || s.has("gone") {
			t.Errorf("after %d checks the older answer is kept: %t", n, s.has("gone"))
		}
	})
	t.Run("a nil set", func(t *testing.T) {
		var s *removedMarks
		s.reload("gone")
		s.clear("gone")
		if s.has("gone") {
			t.Error("a nil set has a project")
		}
	})
}

func TestRemovedMarksClearedByInputsRead(t *testing.T) {
	raw, err := os.ReadFile("../managedprovision/testdata/inputs.golden")
	if err != nil {
		t.Fatal(err)
	}
	var cfg ManagedConfig
	tree := newRemovedTree(t, &cfg)
	tree.folder("sample")
	s := newRemovedMarks(func(string) (bool, string) { return true, "" }, t.Logf)
	s.reload("sample")
	s.reload("other")
	read := s.clearing(cfg.readInputs)
	role := mrRole(t, "sample")
	fails := func(name string, want error) {
		t.Helper()
		if _, _, err := read(role); !errors.Is(err, want) || !s.has("sample") {
			t.Errorf("%s: %v, want %v; marked %t", name, err, want, s.has("sample"))
		}
	}
	fails("no file", managedprovision.ErrRule)
	tree.put("sample", "lead.json", []byte("not an inputs file"))
	fails("bad content", managedprovision.ErrInvalid)
	tree.put("sample", "lead.json", raw)
	m, got, err := read(role)
	if err != nil || m.Project != "sample" || string(got) != string(raw) {
		t.Fatalf("the read's results are not passed on: %q, %d bytes, %v", m.Project, len(got), err)
	}
	if s.has("sample") || !s.has("other") {
		t.Errorf("after the read: sample %t, other %t", s.has("sample"), s.has("other"))
	}
}

// unreadableDispatches is the registry with open dispatch entries that cannot
// be read.
type unreadableDispatches struct{ *leadregistry.Registry }

func (unreadableDispatches) OpenDispatches() ([]leadregistry.DispatchEntry, error) {
	return nil, errors.New("fixture: no reading")
}

// removedPicture is all the desk can see and act on but the member itself.
type removedPicture struct {
	Rows     []clientapi.DirectoryRow
	Targets  []deskcontrol.TargetRef
	Launches map[string]string
	Ops      map[string][]string
}

// takeRemovedPicture reads the picture, whether alpha's row is marked and the
// directory's aggregate target, which the picture holds by a fixed name.
func takeRemovedPicture(t *testing.T, f *windowFixture) (p removedPicture, removed bool, aggregate string) {
	t.Helper()
	owner := f.x.r.owner()
	p = removedPicture{Rows: f.m.rowsOf(owner), Targets: f.m.targetsOf(owner), Launches: map[string]string{}, Ops: map[string][]string{}}
	if len(p.Rows) != 1 || p.Rows[0].Target != f.target {
		t.Fatalf("rows = %+v, want alpha's", p.Rows)
	}
	removed, p.Rows[0].Removed = p.Rows[0].Removed, false
	launch, known := managedDeskDirectory{f.m}.Launch(owner, deskcontrol.Target(f.target))
	p.Launches[f.target] = fmt.Sprintf("%s %t", launch, known)
	r := mrAsk(t, f.c, f.br, "", clientapi.OpHello)
	var hello clientapi.ManagedHelloResult
	if !r.OK || json.Unmarshal(r.Result, &hello) != nil {
		t.Fatalf("hello = %+v", r)
	}
	for target, ops := range hello.Capabilities {
		if !strings.HasPrefix(target, viewOpenTargetPrefix) {
			if aggregate != "" {
				t.Fatalf("two aggregate targets: %v", hello.Capabilities)
			}
			aggregate, target = target, "the directory"
		}
		p.Ops[target] = ops
	}
	if aggregate == "" || len(p.Ops) != 2 {
		t.Fatalf("capabilities = %v", hello.Capabilities)
	}
	return p, removed, aggregate
}

func TestRemovedDeskTargetsUnchanged(t *testing.T) {
	resting := func(r *mrRig) leadregistry.Intent {
		r.t.Helper()
		_, in := r.launch("alpha")
		r.outcome("alpha", in, leadregistry.OutcomeFailed, "")
		if _, err := r.reg.SetState(mrRole(r.t, "alpha"), leadregistry.StateChange{Epoch: in.Epoch, Expected: leadregistry.NoExpectation(),
			State: leadregistry.StateStopped, Evidence: leadregistry.EvidenceObservation,
			Reason: leadregistry.Reason{Code: "test-setup", Detail: "set by the test"}, Proof: "the fixture's proof"}); err != nil {
			r.t.Fatal(err)
		}
		return in
	}
	for _, c := range []struct {
		name     string
		registry func(*mrRig) leadregistry.Intent
		composed func(*windowFixture, assignment.LaunchID)
		removed  bool
	}{
		{"resting", resting, func(*windowFixture, assignment.LaunchID) {}, true},
		{"running", func(r *mrRig) leadregistry.Intent { _, in := r.requested("alpha"); return in },
			func(*windowFixture, assignment.LaunchID) {}, false},
		{"closing", resting, func(f *windowFixture, l assignment.LaunchID) {
			f.m.drive.closer.pend(mrRole(f.t, "alpha"), l, leadlifecycle.RetireIfNeverSent, codeDaemonRestart)
		}, false},
		{"unreadable", resting, func(f *windowFixture, _ assignment.LaunchID) {
			f.m.dir.registry = unreadableDispatches{f.m.reg}
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newControlRig(t)
			r.define("alpha")
			in := c.registry(r)
			x := newMRRun(t, r)
			withDrive(x, func() ([]byte, error) { return []byte("2"), nil })
			x.cfg.EUID = func() int { return mrDaemonUID } // a started daemon fills it in itself
			tree := newRemovedTree(t, &x.cfg)
			tree.folder("alpha")
			f := composeWindowFixture(t, x, fmt.Sprintf("launch/%d/%s", in.Epoch, in.ID))
			c.composed(f, assignment.LaunchID{Epoch: in.Epoch, Intent: in.ID})
			_, id := f.requestWindow()
			f.approveWindow(id)

			before, removed, plain := takeRemovedPicture(t, f)
			ops := before.Ops[f.target]
			for _, op := range []string{clientapi.OpBrakeStop, clientapi.OpWindowStatus, clientapi.OpLeadStop} {
				if !slices.Contains(ops, op) {
					t.Errorf("alpha's operations %v lack %s", ops, op)
				}
			}
			if removed || f.m.removed.has("alpha") {
				t.Fatal("alpha is marked before the mark")
			}
			tree.put("alpha", "lead.removed", nil)
			f.m.removed.reload("alpha")
			if !f.m.removed.has("alpha") {
				t.Fatalf("the mark was not read\nlog:\n%s", x.log)
			}
			after, removed, marked := takeRemovedPicture(t, f)
			if removed != c.removed {
				t.Errorf("alpha's row is marked: %t, want %t", removed, c.removed)
			}
			if !reflect.DeepEqual(after, before) {
				t.Errorf("the mark changes what the desk can act on:\n before %+v\n after  %+v", before, after)
			}
			if (marked != plain) != c.removed {
				t.Errorf("the aggregate target was %q and is %q", plain, marked)
			}
			// The window of before the mark still answers for the target.
			if s, _ := f.status(); s.Epoch == 0 {
				t.Errorf("window status after the mark = %+v", s)
			}
		})
	}
}
