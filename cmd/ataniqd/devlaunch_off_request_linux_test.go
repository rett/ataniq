//go:build linux && !ataniq_devlaunch

package main

import (
	"errors"
	"strings"
	"testing"
)

// The tests of the release counterpart of the dev launch command
// (devlaunch_off_linux.go): a build without the dev launch tag knows the word
// devlaunch only to say that it is not there, and reads and dials nothing.
// They run over the admin commands' seams (admin_linux_test.go).

func TestDevRequestCmdOff(t *testing.T) {
	run := func(t *testing.T, w *admWorld, args ...string) (code int, stdout, stderr string) {
		t.Helper()
		ta := newTestApp(t, nil)
		ta.geteuid = func() int { return w.euid }
		ta.readManagedConfig = func(string) (managedConfig, error) {
			w.reads++
			return managedConfig{}, errors.New("managed config: absent")
		}
		code = ta.run(args)
		return code, ta.out.String(), ta.err.String()
	}

	t.Run("RefusedInRelease", func(t *testing.T) {
		for _, args := range [][]string{
			{"devlaunch"},
			{"devlaunch", "request-start", "tools", "lead"},
			{"devlaunch", "request-start", "tools", "lead", "--config", "/etc/x.json"},
			{"devlaunch", "stop"},
		} {
			for _, euid := range []int{0, 1000} {
				w := admSetup(t)
				w.euid = euid
				code, out, errText := run(t, w, args...)
				if code != 2 || out != "" || errText != "ataniqd devlaunch: a command of the dev launch build only\n" {
					t.Errorf("%q as %d: exit %d, stdout %q, stderr %q", args, euid, code, out, errText)
				}
			}
		}
		// Another word is still the usage.
		w := admSetup(t)
		if code, _, errText := run(t, w, "devlaunches"); code != 2 || !strings.HasPrefix(errText, "usage: ataniqd run") {
			t.Fatalf("another word: exit %d, %q", code, errText)
		}
		if got := devAdminExplain("waiver-expired"); got != "" {
			t.Fatalf("an explanation in a build without the tag: %q", got)
		}
	})

	t.Run("ReadsNothing", func(t *testing.T) {
		w := admSetup(t)
		code, _, _ := run(t, w, "devlaunch", "request-start", "tools", "lead")
		if code != 2 || w.reads != 0 || len(w.checks) != 0 || len(w.dials) != 0 || len(w.daemon.requests()) != 0 || w.sleeps != 0 {
			t.Fatalf("exit %d: reads %d, checks %v, dials %v, requests %d", code, w.reads, w.checks, w.dials, len(w.daemon.requests()))
		}
	})
}
