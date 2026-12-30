package leaddaemon

import (
	"sync"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/managedprovision"
)

// markRuleCode is the log code of a removed mark that breaks its rule. The
// other codes of projectRemoved are the planner's.
const markRuleCode = "mark-rule"

// projectRemoved reads the two halves of a removed project: root's mark is in
// its sandbox inputs folder and no inputs file is. A project provisioned again
// under the same name has an inputs file, which ends the mark's effect. The
// string is a log code, "" without a fault; a fault is never true.
func (cfg *ManagedConfig) projectRemoved(project string) (bool, string) {
	role, err := leadrole.Lead(project)
	if err != nil {
		return false, planInputsRole
	}
	inputs, err := managedprovision.PathFor(cfg.SandboxInputs, role)
	if err != nil {
		return false, planInputsRole
	}
	mark, err := managedprovision.RemovedPath(inputs)
	if err != nil {
		return false, planInputsRole
	}
	marked, err := managedprovision.CheckRemoved(cfg.provisionRule(), mark)
	if err != nil {
		return false, markRuleCode
	}
	if !marked {
		return false, ""
	}
	absent, err := managedprovision.InputsAbsent(cfg.provisionRule(), inputs)
	if err != nil {
		return false, planInputsRule
	}
	return absent, ""
}

// removedMarks is the set of projects root's mark names as removed, held in
// memory because the directory asks it under the desk's mutex. It is a copy of
// the folders as they were at the last reload. A nil set has no project.
type removedMarks struct {
	check func(project string) (bool, string)
	logf  func(format string, a ...any)

	// reloading is held by one reload from its check to its store. The desk
	// never waits for it: has and clear take mu alone.
	reloading sync.Mutex

	mu     sync.Mutex
	marked map[string]bool
	// clears counts the clears of a project, so that a reload sees one that ran
	// during its check.
	clears map[string]uint64
}

func newRemovedMarks(check func(project string) (bool, string), logf func(format string, a ...any)) *removedMarks {
	return &removedMarks{check: check, logf: logf, marked: map[string]bool{}, clears: map[string]uint64{}}
}

// reload asks the check, with the set's mutex not held, and stores its answer.
// A clear of the project that runs meanwhile wins: the check may have read the
// folder before the inputs file came back. Reloads run one after another, each
// with its check and its store, so an older answer never replaces a later one.
func (s *removedMarks) reload(project string) {
	if s == nil {
		return
	}
	s.reloading.Lock()
	defer s.reloading.Unlock()
	s.mu.Lock()
	before := s.clears[project]
	s.mu.Unlock()
	marked, code := s.check(project)
	s.mu.Lock()
	if s.clears[project] == before {
		if marked {
			s.marked[project] = true
		} else {
			delete(s.marked, project)
		}
	}
	s.mu.Unlock()
	if code != "" {
		s.logf("removed mark of %s: not read: %s", SafeText(project), code)
	}
}

// clear takes the project out of the set.
func (s *removedMarks) clear(project string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.marked, project)
	s.clears[project]++
}

// has says whether the project is marked. It reads the set and nothing else.
func (s *removedMarks) has(project string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.marked[project]
}

// clearing is read, and a clear of the role's project after each read that
// succeeds: an inputs file that was read proves the project is not removed.
func (s *removedMarks) clearing(read func(leadrole.Role) (managedprovision.Managed, []byte, error)) func(leadrole.Role) (managedprovision.Managed, []byte, error) {
	return func(role leadrole.Role) (managedprovision.Managed, []byte, error) {
		m, raw, err := read(role)
		if err == nil {
			s.clear(role.Project())
		}
		return m, raw, err
	}
}

// loadRemoved reads the mark of every lead's project into the set.
func (m *managedDaemon) loadRemoved() {
	if m.cfg.SandboxInputs == "" {
		return
	}
	entries, err := m.reg.List()
	if err != nil {
		m.logf("removed marks: not read: the registry cannot be read")
		return
	}
	for _, e := range entries {
		if e.Role.Kind() == leadrole.KindLead {
			m.removed.reload(e.Role.Project())
		}
	}
}

// fillRemoved runs inside the directory revision check. It sets Removed on the
// row of a marked project whose every role is at rest, and changes nothing
// else: no row goes or moves, and no other member changes. What cannot be read
// leaves the row unmarked, which is the safe side: a client then treats it as
// any other row.
//
// The close set is not part of the registry's revision. A role put there after
// this read is seen by the next listing.
func (h *DirectoryHandler) fillRemoved(rows []clientapi.DirectoryRow, entries []leadregistry.Entry) {
	if h.marked == nil {
		return
	}
	// The marked projects with a row, less those with a role not at rest.
	rest := map[string]bool{}
	for _, row := range rows {
		if h.marked(row.ProjectID) {
			rest[row.ProjectID] = true
		}
	}
	if len(rest) == 0 {
		return
	}
	open := h.openDispatchRoles()
	if open == nil {
		return
	}
	// An open entry counts by its project, so that a coordinator's does even
	// when the registry lists no such role.
	for role := range open {
		delete(rest, role.Project())
	}
	// A coordinator counts whatever its manager.
	for _, e := range entries {
		if p := e.Role.Project(); rest[p] && (!atRest(e) || (h.closing != nil && h.closing(e.Role))) {
			delete(rest, p)
		}
	}
	for i := range rows {
		if rest[rows[i].ProjectID] {
			rows[i].Removed = true
		}
	}
}

// atRest says that the entry shows a role at rest and has no launch whose
// outcome is open. The states are an allow-list: one added later is not at rest
// until it is named here.
func atRest(e leadregistry.Entry) bool {
	switch e.Shown.State {
	case leadregistry.StateStopped, leadregistry.StateEnded, leadregistry.StateDesired:
	default:
		return false
	}
	return e.Intent == nil || (e.Intent.Outcome != leadregistry.OutcomePending && e.Intent.Outcome != "")
}

// setRemovedPorts gives the directory the marked projects and the roles whose
// last launch is still closing. It is called before the handler serves.
func (h *DirectoryHandler) setRemovedPorts(marked func(project string) bool, closing func(role leadrole.Role) bool) {
	h.marked, h.closing = marked, closing
}
