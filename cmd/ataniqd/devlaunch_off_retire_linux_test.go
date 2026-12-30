//go:build linux && !ataniq_devlaunch

package main

import (
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leaddaemon"
)

func TestDevAdminRetireAbsent(t *testing.T) {
	w := admSetup(t)
	if code, _, usage := w.run(t, "retire", "--project", "sample"); code != leaddaemon.ExitUsage || w.reads != 0 || len(w.dials) != 0 || strings.Contains(usage+usageText(), "admin retire") {
		t.Fatalf("release accepted or advertised retire: %d %s", code, usage)
	}
	if slices.Contains(leaddaemon.AdminOps(), "devlaunch.retire") || slices.Contains(leaddaemon.AdminWords(), "retire-refused") {
		t.Fatal("release has the retire operation or its word")
	}
}
