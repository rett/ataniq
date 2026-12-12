package tests

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestRenderOwnerCheckBoundary(t *testing.T) {
	const state = "ataniq/internal/renderbroker/rbstate"
	const setter = state + "/vectortest"
	const challenge = state + "/internal/vectorchallenge"
	forbidden := func(list string) []string {
		var found []string
		deps := strings.Fields(list)
		for _, pkg := range []string{setter, "testing"} {
			if slices.Contains(deps, pkg) {
				found = append(found, pkg)
			}
		}
		return found
	}
	for _, tags := range []string{"", "ataniq_devlaunch"} {
		deps := goListIn(t, "..", "-tags="+tags, "-deps", "./cmd/ataniq-render", "./cmd/ataniq-render-witness")
		if found := forbidden(deps); len(found) != 0 {
			t.Errorf("render commands depend on %v (tags %q)", found, tags)
		}
		testDeps := goListIn(t, "..", "-tags="+tags, "-deps", "-test", "./internal/renderbroker/rbvector")
		if found := forbidden(testDeps); !slices.Equal(found, []string{setter, "testing"}) {
			t.Errorf("rbvector test control detected %v (tags %q)", found, tags)
		}

		// Go itself limits imports of the internal package to this subtree.
		// Only the core consumes the challenge and only vectortest supplies it.
		format := fmt.Sprintf(`{{range .Imports}}{{if eq . %q}}{{$.ImportPath}}{{"\n"}}{{end}}{{end}}`, challenge)
		importers := strings.Fields(goListIn(t, "..", "-tags="+tags, "-f", format, "./internal/renderbroker/rbstate/..."))
		slices.Sort(importers)
		if !slices.Equal(importers, []string{state, setter}) {
			t.Errorf("challenge importers %v (tags %q)", importers, tags)
		}
	}
}
