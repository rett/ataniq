package leaddaemon

import (
	"ataniq/internal/clientapi"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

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
	// The marked projects with a row, false once a role is not at rest.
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
