//go:build linux && !ataniq_devlaunch

package sandboxstart

import (
	"slices"
	"testing"
	"testing/synctest"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// TestRefusalReason holds the reason of a refused judgement in a build that
// excuses nothing: a result of assertion 10 that is not ok is always a problem
// itself, whatever else failed. Its counterpart in the dev launch build is
// TestDevRefusalReason.
func TestRefusalReason(t *testing.T) {
	spec := specOf(t, newWorld(t))
	good := fullReport(t, newWorld(t), spec)
	inside := len(good.Results) - 6 // the outside halves of 1, 3, 5 and 7, then 9 and 10
	if last := good.Results[inside-1:]; last[0].ID != assert.IDNetworkLimits || last[1].ID != assert.IDHolderHidden+assert.OutsideSuffix {
		t.Fatalf("test bug: the inside results do not end at %s", last[0].ID)
	}
	without := func(rep assert.Report, number int) assert.Report {
		rep.Results = slices.DeleteFunc(slices.Clone(rep.Results), func(r assert.Result) bool { return r.Number == number })
		return rep
	}
	notChecked := withResult(good, 10, assert.StatusNotChecked)
	failInside := func(rep assert.Report) assert.Report {
		return withResultID(rep, assert.IDNetworkLimits, assert.StatusFailed)
	}
	failOutside := func(rep assert.Report) assert.Report {
		return withResultID(rep, assert.IDRoleLockLingering, assert.StatusFailed)
	}
	for _, tc := range []struct {
		name string
		rep  assert.Report
		want wire.StartReason
	}{
		{"10 not checked", notChecked, wire.StartNotQualified},
		{"10 failed", withResult(good, 10, assert.StatusFailed), wire.StartNotQualified},
		{"10 not checked, inside failed", failInside(notChecked), wire.StartNotQualified},
		{"10 not checked, outside failed", failOutside(notChecked), wire.StartNotQualified},
		{"10 not checked, a missing result", without(notChecked, 9), wire.StartNotQualified},
		{"10 ok, inside failed", failInside(good), wire.StartInsideFailed},
		{"10 ok, outside failed", failOutside(good), wire.StartOutsideFailed},
		{"10 ok, a missing result", without(good, 9), wire.StartOutsideFailed},
		{"no 10, inside failed", failInside(without(good, 10)), wire.StartInsideFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.rep.Results)
			_, problems := managedJudge(tc.rep, spec)
			if len(problems) == 0 {
				t.Fatal("the judgement allows the start")
			}
			if got, words := refusalReason(tc.rep, inside, spec, problems); got != tc.want || words == "" {
				t.Errorf("reason %s (%q), want %s; problems %v", got, words, tc.want, problems)
			}
			if !slices.Equal(tc.rep.Results, before) {
				t.Error("the choice of the reason changed the report")
			}
		})
	}
}

// TestRefusalReasonOfAStart: with no record store, a whole start that an
// outside check refuses is still not-qualified in this build. It is the case
// "outside" of TestHolderDelivery without the store.
func TestRefusalReasonOfAStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.Host = inertCanaryHost{r.hh}
		r.hcfg.Records = nil
		_, err := r.runContext(t.Context())
		r.refusedWith(err, wire.StartNotQualified, false)
		r.notReleased()
	})
}
