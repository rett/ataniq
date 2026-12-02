package main

import "testing"

// n4Case is one subtest of TestN4. The cases are defined across the test
// files of the package, each registered by an init function, and TestN4 runs
// them in the order the files are read.
type n4Case struct {
	name string
	run  func(*testing.T)
}

var n4Cases []n4Case

// n4 registers the subtest name of TestN4.
func n4(name string, run func(*testing.T)) {
	n4Cases = append(n4Cases, n4Case{name, run})
}

// TestN4 holds the checks of the seat journal (N4 7b): what the seat shows and
// sends of every control decision and act is kept in its own append-only
// file before it is sent. Nothing here listens, dials or starts anything.
func TestN4(t *testing.T) {
	if len(n4Cases) == 0 {
		t.Fatal("no N4 subtest is registered")
	}
	for _, c := range n4Cases {
		t.Run(c.name, c.run)
	}
}
