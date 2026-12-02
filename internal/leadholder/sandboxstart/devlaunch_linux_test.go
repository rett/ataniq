//go:build linux && ataniq_devlaunch

package sandboxstart

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadsandbox/assert"
)

// requestReleaser records each request it is asked with and passes the ask on
// to the rig's counting releaser, so that released still counts one ask.
type requestReleaser struct {
	inner Releaser
	reqs  []ReleaseRequest
}

func (r *requestReleaser) Release(ctx context.Context, req ReleaseRequest) error {
	r.reqs = append(r.reqs, req)
	return r.inner.Release(ctx, req)
}

// devGoodReport is a spec and the whole report of a start of a world that
// succeeded: every result ok.
func devGoodReport(t *testing.T) (assert.Spec, assert.Report) {
	t.Helper()
	spec := specOf(t, newWorld(t))
	good := fullReport(t, newWorld(t), spec)
	if _, probs := managedJudge(good, spec); len(probs) != 0 {
		t.Fatalf("test bug: the good report has problems %v", probs)
	}
	return spec, good
}

// TestDevHolder holds the dev launch build's judgement of a managed start.
func TestDevHolder(t *testing.T) {
	notChecked := "assertion 10 (" + assert.IDQualificationRecord + "): not checked"
	t.Run("NotCheckedTenExcused", func(t *testing.T) {
		spec, good := devGoodReport(t)
		waiver, probs := managedJudge(withResult(good, 10, assert.StatusNotChecked), spec)
		if waiver != DevWaiverText || len(probs) != 0 {
			t.Errorf("waiver %q, problems %v; want the dev text and none", waiver, probs)
		}
		if waiver, probs := managedJudge(good, spec); waiver != "" || len(probs) != 0 {
			t.Errorf("an ok assertion 10: waiver %q, problems %v; want none of either", waiver, probs)
		}
	})
	t.Run("FailedTenNotExcused", func(t *testing.T) {
		spec, good := devGoodReport(t)
		waiver, probs := managedJudge(withResult(good, 10, assert.StatusFailed), spec)
		if waiver != "" || len(probs) != 1 || !strings.Contains(probs[0], "assertion 10 ("+assert.IDQualificationRecord+"): failed") {
			t.Errorf("waiver %q, problems %v; want no waiver and assertion 10 failed", waiver, probs)
		}
	})
	t.Run("NoOtherAssertionExcused", func(t *testing.T) {
		spec, good := devGoodReport(t)
		for _, r := range good.Results {
			if r.Number == 10 {
				continue
			}
			for _, st := range []assert.Status{assert.StatusFailed, assert.StatusNotChecked} {
				// A not-checked result the spec marks optional is no problem in
				// any build: the judgement's rule, not an excuse.
				if st == assert.StatusNotChecked && slices.Contains(spec.Optional, r.Number) {
					continue
				}
				for _, ten := range []assert.Status{assert.StatusOK, assert.StatusNotChecked} {
					rep := withResult(withResultID(good, r.ID, st), 10, ten)
					waiver, probs := managedJudge(rep, spec)
					if waiver != "" || !slices.ContainsFunc(probs, func(p string) bool { return strings.Contains(p, fmt.Sprintf("assertion %d (%s)", r.Number, r.ID)) }) {
						t.Errorf("%s %s with 10 %s: waiver %q, problems %v", r.ID, st, ten, waiver, probs)
					}
				}
			}
		}
		missing := good
		missing.Results = slices.DeleteFunc(slices.Clone(good.Results), func(r assert.Result) bool { return r.Number == 1 })
		if waiver, probs := managedJudge(withResult(missing, 10, assert.StatusNotChecked), spec); waiver != "" || len(probs) == 0 {
			t.Errorf("a missing result with 10 not checked: waiver %q, problems %v", waiver, probs)
		}
	})
	t.Run("OneResultOfTenOnly", func(t *testing.T) {
		spec, good := devGoodReport(t)
		rep := withResult(good, 10, assert.StatusNotChecked)
		i := slices.IndexFunc(rep.Results, func(r assert.Result) bool { return r.Number == 10 })
		if i < 0 {
			t.Fatal("test bug: no result of assertion 10")
		}
		twice := rep
		twice.Results = append(slices.Clone(rep.Results), rep.Results[i])
		otherNumber, otherID := withResult(good, 10, assert.StatusNotChecked), withResult(good, 10, assert.StatusNotChecked)
		otherNumber.Results[i].Number = 11
		otherID.Results[i].ID = "another-id"
		for name, r := range map[string]assert.Report{"two results of 10": twice, "the ID of 10 with another number": otherNumber, "10 with another ID": otherID} {
			if waiver, probs := managedJudge(r, spec); waiver != "" || len(probs) == 0 {
				t.Errorf("%s: waiver %q, problems %v; want no waiver and a problem", name, waiver, probs)
			}
		}
	})
	t.Run("ReportLeftAsItIs", func(t *testing.T) {
		spec, good := devGoodReport(t)
		rep := withResult(good, 10, assert.StatusNotChecked)
		before := slices.Clone(rep.Results)
		if waiver, _ := managedJudge(rep, spec); waiver != DevWaiverText {
			t.Fatalf("waiver %q", waiver)
		}
		if !slices.Equal(rep.Results, before) || resultOf(t, rep.Results, 10).Status != assert.StatusNotChecked {
			t.Error("the judgement changed the report it was given")
		}
		// The scratch sequence keeps its own judgement and excuses nothing.
		if waiver, probs := modeJudge(rep, spec, Inputs{}); waiver != "" || len(probs) != 1 || !strings.Contains(probs[0], notChecked) {
			t.Errorf("modeJudge: waiver %q, problems %v", waiver, probs)
		}
	})
	t.Run("TextNamesTheDevBuild", func(t *testing.T) {
		if !strings.Contains(DevWaiverText, hostlayout.Mode) || !strings.Contains(DevWaiverText, "no qualification record") ||
			!strings.HasPrefix(DevWaiverText, "assertion 10 ") || DevWaiverText == offWaiverText || strings.Contains(DevWaiverText, "canary") ||
			strings.Contains(DevWaiverText, "assertion 10 waived") {
			t.Errorf("the text %q does not name the dev launch build alone", DevWaiverText)
		}
	})
	t.Run("ManagedNotCheckedTenReachesTheSeam", func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.Records = nil
		rec := &requestReleaser{inner: r.rel}
		r.hcfg.Release = rec
		r.released(r.run())
		if len(rec.reqs) != 1 {
			t.Fatalf("the seam was asked %d times", len(rec.reqs))
		}
		req := rec.reqs[0]
		if req.Waiver != DevWaiverText {
			t.Errorf("the request's waiver is %q, want the dev text", req.Waiver)
		}
		if ten := resultOf(t, req.Results, 10); ten.Status != assert.StatusNotChecked {
			t.Errorf("the request's result of 10 is %s, want not checked", ten.Status)
		}
	})
}
