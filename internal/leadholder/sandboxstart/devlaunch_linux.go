//go:build linux && ataniq_devlaunch

package sandboxstart

import (
	"ataniq/internal/hostlayout"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadsandbox/assert"
)

// This file is the dev launch build's judgement of a managed start: the
// excuse of assertion 10, for the dev build only, never the untagged build.
// It is removed by the record-store row (dev R11), once a qualification
// record can be had. The holder's dev release requires the waiver to list
// assertion-10 before it releases an excused start, and refuses one whose
// request carries another text. The scratch sequence keeps modeJudge and
// excuses nothing in this build.

// A proof event alone cannot grant the exception. Require the command's
// dev release to confirm the waiver for this launch before any host check.
func devProofAllowed(c *HolderConfig) bool {
	r, ok := c.Release.(interface{ WaivesLaunchSpec(wire.LaunchBinding) bool })
	return ok && r.WaivesLaunchSpec(c.Binding)
}

const (
	// DevWaiverText is the text of the excuse, which the release request
	// carries when the judgement applied it. It is not the canary slice's
	// text, whose words no build without the canary tag may hold (check 6 of
	// the canary tag guard).
	DevWaiverText = "assertion 10 excused in a " + hostlayout.Mode + " build: no qualification record"
	// devQualificationNumber is the number of the assertion about the
	// qualification record in the table of the design.
	devQualificationNumber = 10
)

// managedJudge judges the whole report of a managed start: every result is
// required, as in every build, except that exactly one result of assertion 10
// (its number and its ID both), not checked, is read as ok in a copy of the
// report, and DevWaiverText is returned. A failed result of assertion 10, a
// second one, and a result of any other assertion that is failed, not checked
// or missing all stay problems, and the text is then "". The report it is given
// is not changed.
func managedJudge(rep assert.Report, spec assert.Spec) (waiver string, problems []string) {
	if i := devQualificationResult(rep); i >= 0 && rep.Results[i].Status == assert.StatusNotChecked {
		excused := rep
		excused.Results = append([]assert.Result(nil), rep.Results...)
		excused.Results[i].Status = assert.StatusOK
		if problems := requireAll(excused, spec); len(problems) > 0 {
			return "", problems
		}
		return DevWaiverText, nil
	}
	return "", requireAll(rep, spec)
}

// devQualificationResult is the index of the one result of assertion 10 in the
// report, or -1 when there is none, more than one, or one whose number and ID
// do not both say assertion 10.
func devQualificationResult(rep assert.Report) int {
	at := -1
	for i, r := range rep.Results {
		if r.Number != devQualificationNumber && r.ID != assert.IDQualificationRecord {
			continue
		}
		if at >= 0 {
			return -1
		}
		at = i
	}
	if at >= 0 && (rep.Results[at].Number != devQualificationNumber || rep.Results[at].ID != assert.IDQualificationRecord) {
		return -1
	}
	return at
}
