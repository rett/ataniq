//go:build linux && !ataniq_canary

package sandboxstart

import (
	"errors"

	"ataniq/internal/leadsandbox/assert"
)

// This file is the release counterpart of canary_linux.go: the two seams of
// the start sequence in a build without the ataniq_canary tag. That build has
// no canary mode and no waiver.

// errCanaryInputs is the refusal of inputs in canary mode.
var errCanaryInputs = errors.New(`sandbox start refused before any step: the inputs say "canary": true, and a build without the ataniq_canary tag takes no canary inputs`)

// modeGate is called by RunWith first, before any step and before any call of
// the System. It refuses inputs in canary mode with a plain error, and reads
// nothing: not the System, not the roots, not the rest of the inputs, so that
// it refuses them even when they are otherwise invalid.
func modeGate(in Inputs, _ System) error {
	if in.Canary {
		return errCanaryInputs
	}
	return nil
}

// modeJudge is the judgement of the step outside-checks: every result is
// required, the one of assertion 10 included, whatever the inputs say. It
// never applies a waiver, so the waiver's text is always "".
func modeJudge(rep assert.Report, spec assert.Spec, _ Inputs) (waiver string, problems []string) {
	return "", requireAll(rep, spec)
}
