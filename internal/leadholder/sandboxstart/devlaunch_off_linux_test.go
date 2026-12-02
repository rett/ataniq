//go:build linux && !ataniq_devlaunch

package sandboxstart

import (
	"context"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// TestNoDevExcuseInRelease holds the judgement of a managed start in a build
// without the dev launch tag, the release among them: assertion 10 is never
// excused, and no text of it speaks of a waiver.
func TestNoDevExcuseInRelease(t *testing.T) {
	spec := specOf(t, newWorld(t))
	good := fullReport(t, newWorld(t), spec)
	t.Run("NotCheckedTenRefused", func(t *testing.T) {
		rep := withResult(good, 10, assert.StatusNotChecked)
		waiver, probs := managedJudge(rep, spec)
		if waiver != "" || len(probs) != 1 || !strings.Contains(probs[0], "assertion 10 ("+assert.IDQualificationRecord+"): not checked") {
			t.Errorf("waiver %q, problems %v; want no waiver and exactly assertion 10 not checked", waiver, probs)
		}
		if resultOf(t, rep.Results, 10).Status != assert.StatusNotChecked {
			t.Error("the judgement changed the report it was given")
		}
	})
	t.Run("NoWaiverWords", func(t *testing.T) {
		for _, st := range []assert.Status{assert.StatusOK, assert.StatusNotChecked, assert.StatusFailed} {
			waiver, probs := managedJudge(withResult(good, 10, st), spec)
			if waiver != "" {
				t.Errorf("10 %s: a waiver %q was applied", st, waiver)
			}
			for _, p := range probs {
				if low := strings.ToLower(p); strings.Contains(low, "waive") || strings.Contains(low, "devlaunch") {
					t.Errorf("10 %s: a problem speaks of a waiver: %q", st, p)
				}
			}
		}
		// A released managed start asks the seam with no waiver.
		r := newHRig(t)
		var req ReleaseRequest
		r.hcfg.Release = releaserFunc(func(ctx context.Context, q ReleaseRequest) error {
			req = q
			return r.rel.Release(ctx, q)
		})
		r.released(r.run())
		if req.Waiver != "" || len(req.Results) == 0 {
			t.Errorf("the release request carries waiver %q and %d results", req.Waiver, len(req.Results))
		}
	})
	// The case of TestManagedHolderStart that holds the managed start's
	// judgement of assertion 10 in this build: no record store, no release.
	t.Run("QualificationNotCheckedZeroReleases", func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.Records = nil
		_, err := r.run()
		r.refusedWith(err, wire.StartNotQualified, false)
	})
}

// releaserFunc is a release seam made of a function.
type releaserFunc func(context.Context, ReleaseRequest) error

func (f releaserFunc) Release(ctx context.Context, req ReleaseRequest) error { return f(ctx, req) }
