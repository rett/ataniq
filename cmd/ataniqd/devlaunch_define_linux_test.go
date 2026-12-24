//go:build linux && ataniq_devlaunch

package main

import (
	"fmt"
	"strings"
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
	// A refused command prints the usage of this build, which names define.
	named := func(why, stderr string) {
		t.Helper()
		if !strings.HasSuffix(stderr, usageText()) || !strings.Contains(stderr, "ataniqd-devlaunch admin define --project NAME") {
			t.Fatalf("%s: the text does not end with the dev usage:\n%s", why, stderr)
		}
	}
	for _, name := range []string{"", "scratch-one", "throwaway-one", "a/b"} {
		code, _, stderr := w.run(t, "define", "--project", name)
		if code != leaddaemon.ExitUsage || w.reads != 0 {
			t.Fatalf("accepted %q", name)
		}
		named(fmt.Sprintf("project %q", name), stderr)
	}
	code, _, stderr := w.run(t, "defin", "--project", "sample")
	if code != leaddaemon.ExitUsage || w.reads != 0 {
		t.Fatalf("a mistyped command word: %d", code)
	}
	named("a mistyped command word", stderr)
	w.daemon.reply[leaddaemon.AdminDefine] = admOK(leaddaemon.AdminDefined{Outcome: "defined"})
	if code, out, why := w.run(t, "define", "--project", "sample"); code != 0 || out != "sample/lead: defined\n" {
		t.Fatalf("define: %d %s %s", code, out, why)
	}
}
