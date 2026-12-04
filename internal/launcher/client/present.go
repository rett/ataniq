package client

import (
	"context"

	"ataniq/internal/leadunit"
)

// Present is the daemon's read-only unit inspector of N6 S6 (the
// homeclient.Units port): it says whether a unit of the launch the signed
// record line binds exists, by asking the launcher's inspect and nothing
// else. It never starts, observes, fences or signals.
//
// The launcher verifies the record as it does for a stop (the signature, the
// log, the instance, the boot and the names; no expiry), so a record of
// another boot is refused, and counts as present: an inhibition, never a lost
// start. Every error counts as present: a line that does not decode or that
// the launcher does not take, and a name that is not one of the launch's two
// ([leadunit.ErrUnbound]), with no connection; a refusal, an unreachable
// launcher, a transport failure and an answer with no state of the unit.
//
// A unit is absent only on the launcher's own word that it is not loaded:
// the manager's answer for a unit it does not have is not loaded with the
// active state unknown (the system manager maps not-found to that) or
// inactive, and nothing of the answer (an invocation, a control group or a
// main process) says otherwise. Every other state is present (fail closed).
func (c *Client) Present(ctx context.Context, line []byte, unit string) (bool, error) {
	l, err := c.Launch(line)
	if err != nil {
		return true, err
	}
	st, err := l.Inspect(ctx, unit)
	if err != nil {
		return true, err
	}
	return !absent(st), nil
}

// absent says whether a state is the manager's answer for a unit it does not
// have.
func absent(st leadunit.State) bool {
	return !st.Loaded && (st.Active == leadunit.ActiveUnknown || st.Active == leadunit.ActiveInactive) &&
		st.InvocationID == "" && st.ControlGroup == "" && st.ControlGroupID == "" && st.MainPID == 0
}
