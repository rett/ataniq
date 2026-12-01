package launcher

import (
	"os"
	"testing"

	"ataniq/internal/buildtags/buildtagstest"
)

// The named suites of the package are run by one test function each; the
// subtests are registered by the init of the file that holds them, so each
// file keeps its cases beside the helpers they use. A case runs in the order
// it was registered. No case runs in parallel: some replace rootUID or geteuid.
type namedCase struct {
	name string
	fn   func(*testing.T)
}

var suites = map[string][]namedCase{}

// addCase registers the subtest name of the suite.
func addCase(suite, name string, fn func(*testing.T)) {
	suites[suite] = append(suites[suite], namedCase{name, fn})
}

func runSuite(t *testing.T, suite string) {
	t.Helper()
	if len(suites[suite]) == 0 {
		t.Fatalf("suite %s has no case", suite)
	}
	for _, c := range suites[suite] {
		t.Run(c.name, c.fn)
	}
}

func TestLauncherBound(t *testing.T)  { runSuite(t, "bound") }
func TestLauncherPolicy(t *testing.T) { runSuite(t, "policy") }
func TestConsumed(t *testing.T)       { runSuite(t, "consumed") }
func TestLauncherPeer(t *testing.T)   { runSuite(t, "peer") }
func TestLauncherWire(t *testing.T)   { runSuite(t, "wire") }

func TestLauncherActivation(t *testing.T) { runSuite(t, "activation") }

func TestMain(m *testing.M) {
	code := m.Run()
	buildtagstest.Cleanup()
	os.Exit(code)
}
