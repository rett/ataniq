//go:build linux && ataniq_devlaunch

package sandboxstart

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// TestDevRefusalReason holds the reason of a refused judgement in the dev
// launch build: a result of assertion 10 that the build excuses is no problem,
// so the reason is that of the check that failed. A result of it that is not
// excused is a problem as in every build (TestRefusalReason).
func TestDevRefusalReason(t *testing.T) {
	spec, good := devGoodReport(t)
	inside := len(good.Results) - 6 // the outside halves of 1, 3, 5 and 7, then 9 and 10
	if last := good.Results[inside-1:]; last[0].ID != assert.IDNetworkLimits || last[1].ID != assert.IDHolderHidden+assert.OutsideSuffix {
		t.Fatalf("test bug: the inside results do not end at %s", last[0].ID)
	}
	without := func(rep assert.Report, number int) assert.Report {
		rep.Results = slices.DeleteFunc(slices.Clone(rep.Results), func(r assert.Result) bool { return r.Number == number })
		return rep
	}
	notChecked, failed := withResult(good, 10, assert.StatusNotChecked), withResult(good, 10, assert.StatusFailed)
	twice := notChecked
	twice.Results = append(slices.Clone(notChecked.Results), resultOf(t, notChecked.Results, 10))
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
		{"10 not checked, inside failed", failInside(notChecked), wire.StartInsideFailed},
		{"10 not checked, outside failed", failOutside(notChecked), wire.StartOutsideFailed},
		{"10 not checked, a missing result", without(notChecked, 9), wire.StartOutsideFailed},
		{"10 failed", failed, wire.StartNotQualified},
		{"10 failed, inside failed", failInside(failed), wire.StartNotQualified},
		{"10 failed, outside failed", failOutside(failed), wire.StartNotQualified},
		{"10 failed, a missing result", without(failed, 9), wire.StartNotQualified},
		{"two results of 10 not checked, inside failed", failInside(twice), wire.StartNotQualified},
		{"two results of 10 not checked, outside failed", failOutside(twice), wire.StartNotQualified},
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

// TestDevRefusalReasonOfAStart makes whole starts with the waiver's proof and
// no record store, as TestDeliveryDevProof does: the refusal names the side of
// the check that failed, in the error and in the status, and nothing is
// released.
func TestDevRefusalReasonOfAStart(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		report     func(r *hRig) func(string) []byte
		want       wire.StartReason
	}{
		{"outside", "assertion 3 (" + assert.IDLoopbackUnreach + assert.OutsideSuffix + ")", nil, wire.StartOutsideFailed},
		{"inside", "assertion 12 (" + assert.IDNetworkLimits + "): failed",
			func(r *hRig) func(string) []byte { return r.lineWith(12, assert.StatusFailed) }, wire.StartInsideFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newHRig(t)
			r.hcfg.Host = inertCanaryHost{r.hh}
			r.hcfg.Records = nil
			r.hcfg.Intent = LaunchIntent{}
			g := NewLaunchGate(r.hcfg.Binding, r.hcfg.Intent)
			g.WaivedProof()
			r.hcfg.Evidence = g.Evidence()
			r.hcfg.Release = waivedRelease{r.rel, r.hcfg.Binding}
			r.hcfg.seams = holderSeams{}
			if tc.report != nil {
				r.report = tc.report(r)
			}
			_, err := r.run()
			r.refusedWith(err, tc.want, false)
			r.notReleased()
			if !strings.Contains(err.Error(), tc.text) {
				t.Errorf("the error does not name the check %q: %v", tc.text, err)
			}
		})
	}
}
