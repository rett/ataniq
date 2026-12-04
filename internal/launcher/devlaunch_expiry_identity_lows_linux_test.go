//go:build linux && ataniq_devlaunch

package launcher

import (
	"context"
	"testing"

	"ataniq/internal/leadunit"
)

func TestDevExpiryReplacementDuringEmpty(t *testing.T) {
	rg := newRig(t)
	l := rg.startLead(1, 'a')
	// Once TERM unloads the original holder, return its unloaded snapshot
	// but install a replacement before Empty examines the old group.
	rg.units.tweak = func(st *leadunit.State) {
		if st.Unit == l.holder && !st.Loaded {
			if err := rg.fake.AddForeign(l.holder, "replacement holder"); err != nil {
				t.Fatal(err)
			}
		}
	}
	rg.useClock(fixtureNotAfter)
	rg.srv.uses.expire(context.Background(), rg.srv)

	calls := rg.fake.CallsOf(leadunit.MethodEmpty)
	if len(calls) != 1 || calls[0].Err != nil || !calls[0].Empty || calls[0].Invocation != l.state.InvocationID {
		t.Fatalf("expected one emptiness proof for the original holder, got %+v", calls)
	}
	current, err := rg.fake.Inspect(context.Background(), l.holder)
	if err != nil || !current.Live() || current.InvocationID == l.state.InvocationID {
		t.Fatalf("replacement holder = %+v, error = %v", current, err)
	}
	ex := rg.tree.lastUses().(*usesExpired)
	if len(ex.Launches) != 1 || ex.Launches[0].Intent != l.rec.LaunchIntent || !ex.Launches[0].Unstoppable {
		t.Fatalf("expiry inventory after holder replacement = %+v", ex.Launches)
	}
}
