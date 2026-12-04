package leaddaemon

import (
	"sync"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
)

// fillCoordinatorCounts runs inside the directory revision check. A managed
// stop visits every launched Ataniq coordinator of the lead unless proven
// stopped with no open dispatch. An instance from a different or unknown
// parent launch cannot be presented as part of this launch's stop count.
func (h *DirectoryHandler) fillCoordinatorCounts(rows []clientapi.DirectoryRow, entries []leadregistry.Entry) {
	byLead := make(map[string]*clientapi.DirectoryRow, len(rows))
	for i := range rows {
		row := &rows[i]
		if row.Launch != nil {
			row.Coordinators = new(int)
			byLead[row.LeadRole] = row
		}
	}
	open := sync.OnceValue(h.openDispatchRoles)
	for _, co := range entries {
		if co.Role.Kind() != leadrole.KindCoordinator || co.Manager != leadregistry.ManagerAtaniq || co.Epoch == 0 {
			continue
		}
		row := byLead[co.Role.Parent().String()]
		if row == nil || row.Coordinators == nil {
			continue
		}
		if (co.Shown.State == leadregistry.StateStopped || co.Shown.State == leadregistry.StateEnded) && co.Shown.Proof != "" {
			// A stop with registry proof still visits a coordinator with an
			// open dispatch. If we cannot read that evidence the count is unknown.
			roles := open()
			if roles == nil {
				row.Coordinators = nil
				continue
			}
			if !roles[co.Role] {
				continue
			}
		}
		if co.Intent == nil || co.Intent.ParentEpoch != row.Launch.Epoch || co.Intent.ParentIntent != row.Launch.Intent {
			row.Coordinators = nil
			continue
		}
		*row.Coordinators++
	}
}

func (h *DirectoryHandler) openDispatchRoles() map[leadrole.Role]bool {
	reg, ok := h.registry.(interface {
		OpenDispatches() ([]leadregistry.DispatchEntry, error)
	})
	if !ok {
		return nil
	}
	ds, err := reg.OpenDispatches()
	if err != nil {
		return nil
	}
	roles := make(map[leadrole.Role]bool, len(ds))
	for _, d := range ds {
		roles[d.Role] = true
	}
	return roles
}
