//go:build linux && !ataniq_canary && !ataniq_devlaunch

package sandboxstart

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/plan"
	"ataniq/internal/leadsandbox/sandboxnet"
)

const (
	// localPolicy is the one network policy of the single-machine mode.
	localPolicy = sandboxnet.PolicyProviderSocket
	// localAudit is the number of the check that this mode cannot make.
	localAudit = 10
	// localNotAudited is what a start says of that check.
	localNotAudited = "nobody outside the project has audited this sandbox"
)

// localWords says in plain words what each check is for, by its number.
var localWords = [assert.NumAssertions + 1]string{
	1:          "Ataniq's own sockets and files are hidden from the agent",
	2:          "the agent has only the settings and rights it was given",
	3:          "the agent cannot reach other programs on this computer",
	4:          "the agent cannot look up names on the network",
	5:          "the agent cannot type into your terminal",
	6:          "your logins, your keys and your other folders are hidden",
	7:          "your folder can be given to the agent, and git's config, hooks and info in it are read-only",
	8:          "the agent cannot change the rules it was given",
	9:          "the agent runs once, in its own service",
	localAudit: "the sandbox was audited",
	11:         "the folders of other agents are hidden",
	12:         "the agent reaches its provider's servers and no others on the network",
}

// localCheck names the check n.
func localCheck(n int) string {
	if n < 1 || n >= len(localWords) {
		return fmt.Sprintf("the unknown check %d", n)
	}
	return fmt.Sprintf("check %d (%s)", n, localWords[n])
}

// localUnaudited is the one result that this mode excuses: what assertion 10 is
// without a store of qualification records.
func localUnaudited(spec assert.Spec) assert.Result {
	return assert.CheckQualification(nil, spec.Runtime, "", spec.Digest, time.Time{})
}

// judgeLocal judges the whole report. Every required result must be there once
// and be ok, but for the one of assertion 10, which must be localUnaudited. It
// returns how many checks passed, and why the report does not allow a start, in
// words for the user.
func judgeLocal(rep assert.Report, spec assert.Spec) (passed int, problems []string) {
	byID := map[string][]assert.Result{}
	for _, r := range rep.Results {
		byID[r.ID] = append(byID[r.ID], r)
	}
	for _, a := range assert.Assertions() {
		var ids []string
		if a.HasInside() || a.Where == assert.Outside {
			ids = append(ids, a.ID)
		}
		if a.Where == assert.Both {
			ids = append(ids, a.ID+assert.OutsideSuffix)
		}
		before := len(problems)
		for _, id := range ids {
			got := byID[id]
			delete(byID, id)
			why := ""
			switch {
			case len(got) == 0:
				why = "has no result"
			case len(got) > 1:
				why = "has more than one result"
			case got[0].Number != a.Number:
				why = "has a result with another number"
			case a.Number == localAudit:
				if got[0] != localUnaudited(spec) {
					why = "has a result that this mode cannot have: " + got[0].Detail
				}
			case got[0].Status == assert.StatusFailed:
				why = "failed: " + got[0].Detail
			case got[0].Status == assert.StatusNotChecked:
				why = "could not be made: " + got[0].Detail
			case got[0].Status != assert.StatusOK:
				why = "has an unknown result"
			}
			if why != "" {
				problems = append(problems, assert.EscapeDetail(localCheck(a.Number)+" "+why))
			}
		}
		if len(problems) == before && a.Number != localAudit {
			passed++
		}
	}
	if len(byID) > 0 {
		problems = append(problems, "the report has a result of an unknown check")
	}
	if len(spec.Optional) > 0 {
		problems = append(problems, "the start marks a check as optional")
	}
	if len(problems) > 0 {
		return passed, problems
	}
	// The judgement of every other start, with the one result excused.
	full := rep
	full.Results = append([]assert.Result(nil), rep.Results...)
	for i := range full.Results {
		if full.Results[i] == localUnaudited(spec) {
			full.Results[i].Status = assert.StatusOK
		}
	}
	return passed, requireAll(full, spec)
}

// localPassed is the text for the user of a start whose checks passed.
func localPassed(passed int) string {
	return fmt.Sprintf("%d checks passed; 1 not made: %s", passed, localNotAudited)
}

// localRelease lets the agent run after the checks of the single-machine mode.
// It decides from its own fields and the request alone and reads no flag, file
// or variable, so that nothing on the machine can turn a check off.
type localRelease struct {
	// spec is the spec of the start.
	spec assert.Spec
	// filter is the digest of the filter's bytes, read after the sandbox had
	// opened the file.
	filter string
}

// Release implements Releaser.
func (r localRelease) Release(_ context.Context, req ReleaseRequest) error {
	switch {
	case r.spec.NetworkPolicy != localPolicy:
		return errors.New("the network policy is not the one of this mode")
	case r.filter != plan.FilterSHA256 || !r.spec.SeccompExpected:
		return errors.New("the system call filter is not Ataniq's own")
	case req.SpecDigest != r.spec.Digest || req.ProfileDigest != r.spec.Digest:
		return errors.New("the request is for another start")
	case req.Waiver != localNotAudited:
		return errors.New("the request does not say that the sandbox was not audited")
	}
	rep := assert.Report{Version: assert.ReportVersion, Digest: req.SpecDigest, Results: req.Results}
	if _, problems := judgeLocal(rep, r.spec); len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}
