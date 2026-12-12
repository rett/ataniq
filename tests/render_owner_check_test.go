package tests

import (
	"slices"
	"strings"
	"testing"
)

func TestRenderOwnerCheckBoundary(t *testing.T) {
	for _, tags := range []string{"", "ataniq_devlaunch"} {
		deps := goListIn(t, "..", "-tags="+tags, "-deps", "./cmd/ataniq-render", "./cmd/ataniq-render-witness")
		if slices.Contains(strings.Fields(deps), "ataniq/internal/renderbroker/rbstate/vectortest") {
			t.Fatalf("render import graph includes the vector request boundary (tags %q)", tags)
		}
	}
}
