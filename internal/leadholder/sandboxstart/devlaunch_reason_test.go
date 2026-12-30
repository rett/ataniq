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
	x := newReasonReports(t)
	notChecked, failed := withResult(x.good, 10, assert.StatusNotChecked), withResult(x.good, 10, assert.StatusFailed)
	twice := notChecked
	twice.Results = append(slices.Clone(notChecked.Results), resultOf(t, notChecked.Results, 10))
	x.check(t, []reasonCase{
		{"10 not checked, inside failed", x.failInside(notChecked), wire.StartInsideFailed},
		{"10 not checked, outside failed", x.failOutside(notChecked), wire.StartOutsideFailed},
		{"10 not checked, a missing result", x.without(notChecked, 9), wire.StartOutsideFailed},
		{"10 failed, inside failed", x.failInside(failed), wire.StartNotQualified},
		{"10 failed, outside failed", x.failOutside(failed), wire.StartNotQualified},
		{"10 failed, a missing result", x.without(failed, 9), wire.StartNotQualified},
		{"two results of 10 not checked, inside failed", x.failInside(twice), wire.StartNotQualified},
		{"two results of 10 not checked, outside failed", x.failOutside(twice), wire.StartNotQualified},
	})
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
