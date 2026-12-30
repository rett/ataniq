//go:build linux && !ataniq_devlaunch

package sandboxstart

import "ataniq/internal/leadsandbox/assert"

func devProofAllowed(*HolderConfig) bool { return false }

// managedJudge judges the whole report of a managed start in a build without
// the dev launch tag, the release among them: every result is required, the
// one of assertion 10 included, and the text it returns is always "". Its
// counterpart in the dev launch build is devlaunch_linux.go.
func managedJudge(rep assert.Report, spec assert.Spec) (waiver string, problems []string) {
	return "", requireAll(rep, spec)
}
