package leaddaemon

// The wire tests can run unchanged on a daemon without the desk operations.
// Only this test build can supply the fake policy judgment and lifecycle.
func (h *deskOperations) setStartFixture(d *managedDrive) {
	h.m.cfg.DeskRecheck = h.m.cfg.RootRecheck
	h.starts.judge = func(StartPlan) error { return nil }
	h.starts.planner.boundFacts = h.m.cfg.Plan
	h.starts.drive = d.driveGranted
}

func (h *deskOperations) clearStartPolicy() { h.starts.judge = nil }
