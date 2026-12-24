//go:build linux

package sandboxstart

import (
	"slices"
	"testing"
	"testing/synctest"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// reasonCase is a whole report that managedJudge refuses, and the reason of it.
type reasonCase struct {
	name string
	rep  assert.Report
	want wire.StartReason
}

// reasonReports are the spec and the whole report of a start that succeeded,
// the changes the tables of the reason make to a report, and check, which runs
// a table.
type reasonReports struct {
	spec   assert.Spec
	good   assert.Report
	inside int
}

func newReasonReports(t *testing.T) reasonReports {
	t.Helper()
	spec := specOf(t, newWorld(t))
	good := fullReport(t, newWorld(t), spec)
	inside := len(good.Results) - 6 // the outside halves of 1, 3, 5 and 7, then 9 and 10
	if last := good.Results[inside-1:]; last[0].ID != assert.IDNetworkLimits || last[1].ID != assert.IDHolderHidden+assert.OutsideSuffix {
		t.Fatalf("test bug: the inside results do not end at %s", last[0].ID)
	}
	return reasonReports{spec, good, inside}
}

func (reasonReports) failInside(rep assert.Report) assert.Report {
	return withResultID(rep, assert.IDNetworkLimits, assert.StatusFailed)
}

func (reasonReports) failOutside(rep assert.Report) assert.Report {
	return withResultID(rep, assert.IDRoleLockLingering, assert.StatusFailed)
}

// without is the report with no result of the assertion.
func (reasonReports) without(rep assert.Report, number int) assert.Report {
	rep.Results = slices.DeleteFunc(slices.Clone(rep.Results), func(r assert.Result) bool { return r.Number == number })
	return rep
}

// reasonWords are the words of each reason of a refused judgement, as the
// holder's error carries them. A reason that is not here fails the test, so a
// new reason needs its words written out.
var reasonWords = map[wire.StartReason]string{
	wire.StartNotQualified:  "assertion 10 is not ok",
	wire.StartInsideFailed:  "an inside check failed",
	wire.StartOutsideFailed: "the outside checks do not allow the start",
}

func (x reasonReports) check(t *testing.T, cases []reasonCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := slices.Clone(tc.rep.Results)
			_, problems := managedJudge(tc.rep, x.spec)
			if len(problems) == 0 {
				t.Fatal("the judgement allows the start")
			}
			wantWords, ok := reasonWords[tc.want]
			if !ok {
				t.Fatalf("test bug: no words are written out for the reason %s", tc.want)
			}
			if got, words := refusalReason(tc.rep, x.inside, x.spec, problems); got != tc.want || words != wantWords {
				t.Errorf("reason %s (%q), want %s (%q); problems %v", got, words, tc.want, wantWords, problems)
			}
			if !slices.Equal(tc.rep.Results, before) {
				t.Error("the choice of the reason changed the report")
			}
		})
	}
}

// TestRefusalReason holds the reason of a refused judgement. A result of
// assertion 10 that was not checked is a problem itself in every build but the
// dev launch build, whose answers for it TestDevRefusalReason holds. The other
// cases have one answer in every build.
func TestRefusalReason(t *testing.T) {
	x := newReasonReports(t)
	cases := []reasonCase{
		{"10 failed", withResult(x.good, 10, assert.StatusFailed), wire.StartNotQualified},
		{"10 ok, inside failed", x.failInside(x.good), wire.StartInsideFailed},
		{"10 ok, outside failed", x.failOutside(x.good), wire.StartOutsideFailed},
		{"10 ok, a missing result", x.without(x.good, 9), wire.StartOutsideFailed},
		{"no 10, inside failed", x.failInside(x.without(x.good, 10)), wire.StartInsideFailed},
	}
	if hostlayout.Mode != "devlaunch" {
		notChecked := withResult(x.good, 10, assert.StatusNotChecked)
		cases = append(cases,
			reasonCase{"10 not checked", notChecked, wire.StartNotQualified},
			reasonCase{"10 not checked, inside failed", x.failInside(notChecked), wire.StartNotQualified},
			reasonCase{"10 not checked, outside failed", x.failOutside(notChecked), wire.StartNotQualified},
			reasonCase{"10 not checked, a missing result", x.without(notChecked, 9), wire.StartNotQualified},
		)
	}
	x.check(t, cases)
}

// TestRefusalReasonOfAStart is the case "outside" of TestHolderDelivery with no
// record store: a whole start that an outside check refuses is not-qualified,
// but in the dev launch build, which excuses the missing record.
func TestRefusalReasonOfAStart(t *testing.T) {
	want := wire.StartNotQualified
	if hostlayout.Mode == "devlaunch" {
		want = wire.StartOutsideFailed
	}
	synctest.Test(t, func(t *testing.T) {
		r := newHRig(t)
		r.hcfg.Host = inertCanaryHost{r.hh}
		r.hcfg.Records = nil
		_, err := r.runContext(t.Context())
		r.refusedWith(err, want, false)
		r.notReleased()
	})
}
