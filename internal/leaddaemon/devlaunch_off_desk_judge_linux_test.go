//go:build linux && !ataniq_devlaunch

package leaddaemon

import (
	"context"
	"strings"
	"testing"

	"ataniq/internal/activation"
)

func TestReleaseDeskStartCard(t *testing.T) {
	// The release record has no waiver members. Give the reader a valid
	// state with the digest of the example waiver, and count any reads.
	const waiver = `{"absent_checks":["pk4-client"]}`
	reads := 0
	read := func() activation.State {
		reads++
		return activation.State{Status: activation.Valid, Verified: &activation.Verified{Digest: activation.Digest([]byte(waiver))}}
	}
	t.Run("NoJudgeWithoutTheDevBuild", func(t *testing.T) {
		m := &managedDaemon{}
		if m.devDeskJudge(read) != nil || reads != 0 {
			t.Fatal("judge available outside the dev launch build")
		}
	})
	t.Run("ComposedStartsRefusePolicyUnavailable", func(t *testing.T) {
		f := newStartFixture(t)
		f.drive.readActivation = read
		f.m.cfg.DeskRecheck = func(context.Context, StartGrant) error { return nil }
		h := f.x.desk.h.(*deskOperations)
		h.starts = f.m.deskStartsWith(h.starts.planner, f.drive)
		if h.starts.judge != nil || h.starts.drive != nil {
			t.Fatal("composed a desk judge or drive outside the dev launch build")
		}
		r := f.request()
		if r.OK || r.Error == nil || r.Error.Code != "policy-unavailable" || len(f.seat.pendingIDs()) != 0 || len(f.home.calls) != 0 || reads != 0 {
			t.Fatalf("request = %+v", r)
		}
		if !strings.Contains(f.x.log.String(), "desk start of alpha/lead: policy-unavailable: no judge in this build\n") {
			t.Fatalf("missing policy refusal in %q", f.x.log.String())
		}
	})
}
