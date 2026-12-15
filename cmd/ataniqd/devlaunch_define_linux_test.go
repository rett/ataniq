//go:build linux && ataniq_devlaunch

package main

import (
	"testing"

	"ataniq/internal/leaddaemon"
)

func TestDevAdminDefine(t *testing.T) {
	w := admSetup(t)
	w.euid = 1000
	if code, _, _ := w.run(t, "define", "--project", "sample"); code != leaddaemon.ExitConfig || w.reads != 0 {
		t.Fatal("non-root define read config")
	}
	w.euid = 0
	for _, name := range []string{"", "scratch-one", "throwaway-one", "a/b"} {
		if code, _, _ := w.run(t, "define", "--project", name); code != leaddaemon.ExitUsage || w.reads != 0 {
			t.Fatalf("accepted %q", name)
		}
	}
	w.daemon.reply[leaddaemon.AdminDefine] = admOK(leaddaemon.AdminDefined{Outcome: "defined"})
	if code, out, why := w.run(t, "define", "--project", "sample"); code != 0 || out != "sample/lead: defined\n" {
		t.Fatalf("define: %d %s %s", code, out, why)
	}
}
