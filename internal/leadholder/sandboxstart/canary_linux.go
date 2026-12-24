//go:build linux && ataniq_canary

package sandboxstart

import (
	"fmt"

	"ataniq/internal/leadholder/canaryroot"
	"ataniq/internal/leadsandbox/assert"
)

// This file is the canary half of the start sequence: the root check and the
// layout-role rule of canary mode, and the canary slice's waiver of assertion
// 10. The untagged core reaches it only through the two seams modeGate and
// modeJudge; canary_off_linux.go is their counterpart in a build without the
// tag, which refuses canary mode and excuses nothing.

// modeGate is called by RunWith first, before any step and before any other
// call of the System. In canary mode it makes the root check of package
// canaryroot (the root's marker, its kind, the project's prefix) and requires
// the layout role to be the project's lead; it refuses with a plain error that
// wraps the *canaryroot.RefusedError, or with a plain error for the role.
// With canary false it checks nothing.
func modeGate(in Inputs, sys System) error {
	if !in.Canary {
		return nil
	}
	if err := canaryroot.Check(in.StateRoot, in.RuntimeRoot, in.Project, sys.Getenv); err != nil {
		return fmt.Errorf("sandbox start refused before any step: %w", err)
	}
	// The layout role of the slice is the project's lead (seams section 1).
	if want := in.Project + "-lead"; in.LayoutRole != want {
		return fmt.Errorf("sandbox start refused before any step: in canary mode the layout role is %q (the project's lead), not %q", want, clipText(in.LayoutRole))
	}
	return nil
}

// modeJudge is the judgement of the step outside-checks: the waiver's text,
// "" when no waiver was applied, and the problems that refuse the start. With
// canary false it is the judgement of the untagged build, requireAll.
func modeJudge(rep assert.Report, spec assert.Spec, in Inputs) (waiver string, problems []string) {
	waived, problems := excuseQualification(rep, spec, in.Canary)
	return waiverText(waived), problems
}

// excuseQualification judges the whole report, the probe's results and the
// outside ones, as the holder judges a start (assert.Problems with every result
// required), and says why it does not allow one; the list is empty when it
// does.
//
// In canary mode, and only then, assertion 10 is excused: the result of the
// qualification record that is not-checked is read as ok, and waived is true.
// A not-checked result does not say why. outsideChecks therefore passes canary
// true only when the start was given no record store, so a store whose lookup
// failed, which gives not-checked too, is not excused. A failed result of
// assertion 10 (a stale record, or a record for another digest) is not excused:
// the waiver covers what its text says, no qualification record. Nothing else is: a result
// of any other assertion that is failed, not checked or missing, a second
// result of assertion 10, a digest that is not the spec's, all stay problems.
// The waiver changes no result: the caller keeps the report as it is.
func excuseQualification(rep assert.Report, spec assert.Spec, canary bool) (waived bool, problems []string) {
	if canary {
		if i := qualificationResult(rep); i >= 0 && rep.Results[i].Status == assert.StatusNotChecked {
			excused := rep
			excused.Results = append([]assert.Result(nil), rep.Results...)
			excused.Results[i].Status = assert.StatusOK
			return true, requireAll(excused, spec)
		}
	}
	return false, requireAll(rep, spec)
}

// qualificationResult is the index of the one result of assertion 10 in the
// report, or -1 when there is none or more than one.
func qualificationResult(rep assert.Report) int {
	at := -1
	for i, r := range rep.Results {
		if r.Number != qualificationNumber && r.ID != assert.IDQualificationRecord {
			continue
		}
		if at >= 0 {
			return -1
		}
		at = i
	}
	if at >= 0 && (rep.Results[at].Number != qualificationNumber || rep.Results[at].ID != assert.IDQualificationRecord) {
		return -1
	}
	return at
}

// qualificationNumber is the number of the assertion about the qualification
// record in the table of the design.
const qualificationNumber = 10

// waiverText is the text Started carries when the waiver was applied, in full,
// and "" when it was not.
func waiverText(waived bool) string {
	if waived {
		return canaryroot.WaiverText
	}
	return ""
}
