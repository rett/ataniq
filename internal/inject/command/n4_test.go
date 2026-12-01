package command

import "testing"

// The cases of TestN4 (the desk sends of N4 section 3.3) are registered by the
// files of the package, so that a slice of the work brings its own cases and
// the one test name stays.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

func n4(name string, run func(*testing.T)) { n4Cases = append(n4Cases, n4Case{name, run}) }

func TestN4(t *testing.T) {
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}
