//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// acceptsOwnTag reports whether the launcher of the build accepts its own
// executable when the word (buildRefusal's) names its build: no word, in a
// release build.
func acceptsOwnTag(string) bool { return false }

func TestWaiverUsesOff(t *testing.T) {
	// A release launcher has no dev command and no start check: the word is no
	// command, and the usage is the release's, whatever markers the host holds
	// (the authority host holds them by design).
	t.Run("NoDevCommandInRelease", func(t *testing.T) {
		root := t.TempDir()
		for _, p := range []string{
			"etc/authority-host", "opt/authority-host", "var/lib/authority-host", "etc/ataniq/managed-activation.json",
			"etc/ataniq/managed-activation.json.sig", "etc/ataniq/activation-signers", "etc/ataniq/launcher/instances/0123456789abcdef.conf",
			"usr/lib/ataniq/ataniq-launcher", "etc/ataniq/roster-anchor",
		} {
			full := filepath.Join(root, p)
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		oldEuid, oldOpen := geteuid, openSelf
		geteuid = func() int { return 0 }
		openSelf = func() (*os.File, error) {
			t.Error("a release launcher opened its own executable for devlaunch")
			return nil, os.ErrNotExist
		}
		t.Cleanup(func() { geteuid, openSelf = oldEuid, oldOpen })
		for _, args := range [][]string{{"devlaunch", "uses"}, {"devlaunch"}, {"devlaunch", "list"}} {
			var out, errb bytes.Buffer
			if code := entry(root, args, &out, &errb); code != 2 {
				t.Errorf("%v: exit %d", args, code)
			}
			if out.Len() != 0 || errb.String() != usageGolden {
				t.Errorf("%v: stdout %q stderr %q", args, out.String(), errb.String())
			}
		}
	})
}
