//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
)

// The dev start, on a temporary host root. A refusal is checked through entry
// with "help": a start that passed would print the usage after the mark line,
// so the exact output shows that nothing ran after the refusal.

const devRenderWitnessExe = "/usr/lib/ataniq-devlaunch/ataniq-render-witness-devlaunch"

type invalidWaiverHost struct {
	*fakeHost
	reason activation.Reason
}

func (h invalidWaiverHost) LoadActivation() activation.State {
	return activation.State{Status: activation.Invalid, Reason: &activation.Error{Reason: h.reason, Detail: "detail\nfrom the waiver"}}
}

func TestDevWitnessStartRequiresLiveWaiver(t *testing.T) {
	// Each dev loader refusal must print just its reason before the witness
	// takes its socket, including both ends of the waiver window and sunset.
	for _, reason := range []activation.Reason{
		activation.ReasonProductionPinsMissing, activation.ReasonMachineMismatch,
		activation.ReasonWaiverNotYetValid, activation.ReasonWaiverExpired, activation.ReasonSunset,
	} {
		t.Run(string(reason), func(t *testing.T) {
			l := layoutIn(t)
			h := invalidWaiverHost{goodHost(t, l), reason}
			var diag bytes.Buffer
			code := run(t.Context(), []string{"serve"}, &diag, h, l)
			want := "activation: record invalid: " + string(reason) + "\nataniq-render-witness: refused: activation-render-hash\n"
			if code != 1 || diag.String() != want || h.gotPath != "" {
				t.Fatalf("exit %d, journal %q, inherited socket %q", code, diag.String(), h.gotPath)
			}
		})
	}
}

// ownExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func ownExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// enter runs entry on root and answers the exit code and the journal.
func enter(t *testing.T, root string, args ...string) (int, string) {
	t.Helper()
	var diag bytes.Buffer
	code := entry(t.Context(), root, args, &diag)
	return code, diag.String()
}

func refusedLine(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

// seed makes a folder, or a file with its folder, under the root.
func seed(t *testing.T, root, name string, file bool) {
	t.Helper()
	full := filepath.Join(root, name)
	if file {
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestDevStartRefusesProductionHost(t *testing.T) {
	ownExe(t, devRenderWitnessExe, nil)
	for _, tc := range []struct {
		name, marker string
		seed         func(t *testing.T, root string)
	}{
		{"authority host", "etc/authority-host", func(t *testing.T, root string) { seed(t, root, "etc/authority-host", false) }},
		{"authority host opt", "opt/authority-host", func(t *testing.T, root string) { seed(t, root, "opt/authority-host", false) }},
		{"authority host state", "var/lib/authority-host", func(t *testing.T, root string) { seed(t, root, "var/lib/authority-host", false) }},
		{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json", true) }},
		{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/launcher/instances/one", true) }},
		{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { seed(t, root, "usr/lib/ataniq/ataniq-render-witness", true) }},
		{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/roster-anchor", true) }},
		{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
			seed(t, root, "var/lib", false)
			if err := os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tc.seed(t, root)
			for _, args := range [][]string{{"help"}, {}} {
				if code, diag := enter(t, root, args...); code != 1 || diag != refusedLine(hostlayout.CodeProductionHost, tc.marker, "present") {
					t.Errorf("%v: exit %d, journal %q", args, code, diag)
				}
			}
		})
	}
	t.Run("own path under the production folder", func(t *testing.T) {
		ownExe(t, "/usr/lib/ataniq/ataniq-render-witness", nil)
		code, diag := enter(t, t.TempDir(), "help")
		if want := refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder"); code != 1 || diag != want {
			t.Errorf("exit %d, journal %q", code, diag)
		}
	})
}

func TestDevStartTrustRoot(t *testing.T) {
	t.Run("outside the dev folder", func(t *testing.T) {
		for _, exe := range []string{"/tmp/x/ataniq-render-witness-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-render-witness-devlaunch", "/usr/local/bin/ataniq-render-witness"} {
			ownExe(t, exe, nil)
			code, diag := enter(t, t.TempDir(), "help")
			if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "the executable is not a dev executable in /usr/lib/ataniq-devlaunch"); code != 1 || diag != want {
				t.Errorf("%s: exit %d, journal %q", exe, code, diag)
			}
		}
	})
	for _, tc := range []struct {
		name, exe string
		err       error
		detail    string
	}{
		{"another dev executable", "/usr/lib/ataniq-devlaunch/ataniq-render-devlaunch", nil, "not the render witness executable"},
		{"not clean", "/usr/lib/ataniq-devlaunch/../ataniq-devlaunch/ataniq-render-witness-devlaunch", nil, "not absolute and clean"},
		{"relative", "ataniq-render-witness-devlaunch", nil, "not absolute and clean"},
		{"unreadable", "", errors.New("no /proc"), "unreadable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownExe(t, tc.exe, tc.err)
			code, diag := enter(t, t.TempDir(), "help")
			if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", tc.detail); code != 1 || diag != want {
				t.Errorf("exit %d, journal %q", code, diag)
			}
		})
	}
	t.Run("the render witness proceeds", func(t *testing.T) {
		ownExe(t, devRenderWitnessExe, nil)
		var diag bytes.Buffer
		if err := devStart(t.TempDir(), []string{"serve"}, &diag); err != nil || diag.String() != hostlayout.StartLine()+"\n" {
			t.Fatalf("devStart: %v, journal %q", err, diag.String())
		}
		// entry goes on to the command: help is a wrong use.
		if code, diag := enter(t, t.TempDir(), "help"); code != 2 || diag != hostlayout.StartLine()+"\n"+usage+"\n" {
			t.Fatalf("exit %d, journal %q", code, diag)
		}
	})
}

// The mark line is the journal's first line on every invocation, refused or
// not.
func TestDevStartLine(t *testing.T) {
	for _, exe := range []string{"/tmp/x/ataniq-render-witness-devlaunch", devRenderWitnessExe} {
		ownExe(t, exe, nil)
		for _, args := range [][]string{nil, {"help"}, {"--help"}, {"serve", "now"}} {
			_, diag := enter(t, t.TempDir(), args...)
			first, _, _ := strings.Cut(diag, "\n")
			if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
				t.Errorf("%s %v: first line %q", exe, args, first)
			}
		}
	}
}
