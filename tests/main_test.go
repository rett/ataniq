package tests

import (
	"fmt"
	"os"
	"testing"
)

// TestMain refuses a run whose $ATANIQ_TEST_SH is not usable (see
// testshell_test.go), runs the tests and then removes what the package built
// once for all of them: the originals of the run kit's real binaries (see
// canaryRealOriginals), which no single test owns.
func TestMain(m *testing.M) {
	if testShErr != nil {
		fmt.Fprintf(os.Stderr, "tests: %v\n", testShErr)
		os.Exit(2)
	}
	code := m.Run()
	canaryRealCleanup()
	devLaunchDeploySeatCleanup()
	os.Exit(code)
}
