//go:build linux

package sandboxstart

import (
	"ataniq/internal/leadsandbox/assert"
)

// requireAll judges the whole report, the probe's results and the outside
// ones, as the holder judges a start (assert.Problems with every result
// required), and says why it does not allow one; the list is empty when it
// does. Assertion 10 is one of the results: a start passes it only with a
// current qualification record. It is the judgement of both builds; only the
// canary mode of a build with the ataniq_canary tag excuses anything, in its
// own modeJudge (canary_linux.go).
func requireAll(rep assert.Report, spec assert.Spec) []string {
	return assert.Problems(rep, spec, assert.RequireAll)
}
