package launchrec_test

import (
	"strings"
	"testing"
)

// The cases of TestLaunchRecord are registered by the files of the package, so
// that a slice of the work brings its own cases and the one test name stays. A
// case named "Group/Name" runs as a subtest Name of the subtest Group.
type launchCase struct {
	name string
	run  func(*testing.T)
}

var launchCases []launchCase

func launchRecord(name string, run func(*testing.T)) {
	launchCases = append(launchCases, launchCase{name, run})
}

func TestLaunchRecord(t *testing.T) {
	var groups []string
	byGroup := map[string][]launchCase{}
	for _, c := range launchCases {
		group, name, ok := strings.Cut(c.name, "/")
		if !ok {
			group, name = c.name, ""
		}
		if _, seen := byGroup[group]; !seen {
			groups = append(groups, group)
		}
		byGroup[group] = append(byGroup[group], launchCase{name, c.run})
	}
	for _, g := range groups {
		cases := byGroup[g]
		if len(cases) == 1 && cases[0].name == "" {
			t.Run(g, cases[0].run)
			continue
		}
		t.Run(g, func(t *testing.T) {
			for _, c := range cases {
				t.Run(c.name, c.run)
			}
		})
	}
}
