package leadregistry

import "testing"

// The cases of TestRegistryV3 are registered by the files of the package, so
// that each slice of the version 3 work brings its own cases and the one test
// name stays (the pattern of internal/deskcontrol's TestN4).
type v3Case struct {
	name string
	run  func(*testing.T)
}

var v3Cases []v3Case

func v3(name string, run func(*testing.T)) { v3Cases = append(v3Cases, v3Case{name, run}) }

func TestRegistryV3(t *testing.T) {
	for _, c := range v3Cases {
		t.Run(c.name, c.run)
	}
}
