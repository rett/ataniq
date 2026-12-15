//go:build linux && !ataniq_devlaunch

package main

import (
	"strings"
	"testing"

	"ataniq/internal/leaddaemon"
)

func TestDevAdminDefineOff(t *testing.T) {
	w := admSetup(t)
	if code, _, usage := w.run(t, "define", "--project", "sample"); code != leaddaemon.ExitUsage || w.reads != 0 || len(w.dials) != 0 || strings.Contains(usage, "admin define") {
		t.Fatalf("release accepted or advertised define: %d %s", code, usage)
	}
	if _, ok := leaddaemon.AdminOpKind("devlaunch.define"); ok {
		t.Fatal("release has define wire kind")
	}
}
