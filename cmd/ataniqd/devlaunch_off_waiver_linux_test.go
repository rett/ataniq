//go:build linux && !ataniq_devlaunch

package main

import (
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
)

func TestDevSetBuildsOff(t *testing.T) {
	t.Run("ReleaseRefuses", func(t *testing.T) {
		if hostlayout.Mode != "release" {
			t.Fatalf("the build's mode is %q", hostlayout.Mode)
		}
		r := newActivationRig(t)
		hash := strings.Repeat("a", 64)
		code := r.run([]string{"activation", "set-builds",
			"--ataniqd", hash, "--ataniq-holder", hash, "--ataniq-launcher", hash,
			"--ataniq-probe", hash, "--ataniq-hook", hash, "--ataniq-home", hash})
		if code != leaddaemon.ExitUsage || r.out.Len() != 0 || !strings.Contains(r.err.String(), "dev launch build only") {
			t.Errorf("exit %d, stdout %q, stderr %q", code, r.out.String(), r.err.String())
		}
	})
}
