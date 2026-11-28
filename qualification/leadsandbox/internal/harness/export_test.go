//go:build linux && amd64

package harness

import "ataniq/internal/leadsandbox/profile"

// InputsForTest gives a test of the package the profile inputs the harness
// derives from a configuration, with the two paths it makes in the attempt
// folder: the tests compare what a run did with what the inputs give.
func InputsForTest(c *Config, resolvConf, specDir string) (profile.Inputs, error) {
	return c.inputs(resolvConf, specDir)
}

// CaseResultIDsForTest gives the ids of the results the harness itself writes
// for case G1 and for case S21 (the others come from the probe's table), so
// that the manual test checks the manual against the names in the code.
func CaseResultIDsForTest() (g1, s21 []string) {
	return []string{resultG1NoLink, resultG1NoWritable, resultG1Count},
		[]string{resultS21Refused, resultS21RefusedOther, resultS21Restored, resultS21Covered}
}
