//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/hostlayout"
)

// The dev build's stand-in switch, on the temporary tree of layoutIn: the
// switch is the test's own file, so standInOwner is the test's user.

const fixturePack = "../../internal/renderbroker/testdata/render-broker/vectors/flux-3-1/pack-fixture/generator.json"

// ownSwitch makes the test's user the switch's owner for the test.
func ownSwitch(t *testing.T) {
	t.Helper()
	before := standInOwner
	standInOwner = uint32(os.Geteuid())
	t.Cleanup(func() { standInOwner = before })
}

// writeSwitch writes the switch with the text and mode.
func writeSwitch(t *testing.T, l hostlayout.Layout, text string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(l.ConfigDir, standInName)
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

// installFixture installs the vector fixture pack in the layout's packs
// folder.
func installFixture(t *testing.T, l hostlayout.Layout) {
	t.Helper()
	data, err := os.ReadFile(fixturePack)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(l.RenderPacksDir, "flux-3-1")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "generator.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "generator.json"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A switch that holds "on" makes the stand-in the broker's transport, for
// the installed packs; "off" and no switch leave the transport that sends
// nothing while no key is on file.
func TestDevStandInSwitch(t *testing.T) {
	ownSwitch(t)
	for _, tc := range []struct {
		name, text string // "" writes no switch
		want, not  string
	}{
		{"on", "on\n", "the stand-in provider answers every provider request for the packs flux-3-1", "no provider key is on file"},
		{"on without a newline", "on", "the stand-in provider answers", "no provider key is on file"},
		{"off", "off\n", "no provider key is on file", "stand-in"},
		{"absent", "", "no provider key is on file", "stand-in"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := layoutIn(t)
			installFixture(t, l)
			h := goodHost(t, l)
			startWitness(t, l, h)
			if tc.text != "" {
				writeSwitch(t, l, tc.text, 0o644)
			}
			b := start(t, h, l, options{})
			b.serving(t)
			if code := b.stop(t); code != 0 {
				t.Fatalf("exit %d:\n%s", code, b.stderr.String())
			}
			out := b.stderr.String()
			if !strings.Contains(out, tc.want) || strings.Contains(out, tc.not) {
				t.Fatalf("the output lacks %q or holds %q:\n%s", tc.want, tc.not, out)
			}
		})
	}
}

// A switch that is not root's plain file holding "on" or "off" refuses the
// start before the broker serves.
func TestDevStandInSwitchRefuses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		make  func(t *testing.T, l hostlayout.Layout)
		error string
	}{
		{"other text", func(t *testing.T, l hostlayout.Layout) { writeSwitch(t, l, "yes\n", 0o644) }, `holds neither "on" nor "off"`},
		{"two lines", func(t *testing.T, l hostlayout.Layout) { writeSwitch(t, l, "on\n\n", 0o644) }, `holds neither "on" nor "off"`},
		{"group writable", func(t *testing.T, l hostlayout.Layout) { writeSwitch(t, l, "on\n", 0o664) }, "writable by its group or others"},
		{"setuid", func(t *testing.T, l hostlayout.Layout) { writeSwitch(t, l, "on\n", 0o644|os.ModeSetuid) }, "setuid"},
		{"symbolic link", func(t *testing.T, l hostlayout.Layout) {
			target := filepath.Join(t.TempDir(), "target")
			if err := os.WriteFile(target, []byte("on\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(l.ConfigDir, standInName)); err != nil {
				t.Fatal(err)
			}
		}, "a symbolic link"},
		{"two links", func(t *testing.T, l hostlayout.Layout) {
			path := writeSwitch(t, l, "on\n", 0o644)
			if err := os.Link(path, filepath.Join(l.ConfigDir, "other")); err != nil {
				t.Fatal(err)
			}
		}, "2 links"},
		{"a folder", func(t *testing.T, l hostlayout.Layout) {
			if err := os.Mkdir(filepath.Join(l.ConfigDir, standInName), 0o755); err != nil {
				t.Fatal(err)
			}
		}, "not a regular file"},
		{"another owner", func(t *testing.T, l hostlayout.Layout) {
			writeSwitch(t, l, "on\n", 0o644)
			standInOwner = uint32(os.Geteuid()) + 1
		}, "owned by user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ownSwitch(t)
			l := layoutIn(t)
			h := goodHost(t, l)
			startWitness(t, l, h)
			tc.make(t, l)
			code, out := runOnce(t, h, l)
			if code != 1 || !strings.Contains(out, "refused: the stand-in switch") || !strings.Contains(out, tc.error) {
				t.Fatalf("exit %d, want 1 with the switch's refusal %q:\n%s", code, tc.error, out)
			}
		})
	}
}

// The dev start, on a temporary host root. A refusal is checked through entry
// with "help": a start that passed would print the usage after the mark line,
// so the exact output shows that nothing ran after the refusal.

const devRenderExe = "/usr/lib/ataniq-devlaunch/ataniq-render-devlaunch"

// ownExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func ownExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// atTime makes the sunset check's clock answer now for the rest of the test.
func atTime(t *testing.T, now time.Time) {
	t.Helper()
	old := devNow
	devNow = func() time.Time { return now }
	t.Cleanup(func() { devNow = old })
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
	ownExe(t, devRenderExe, nil)
	for _, tc := range []struct {
		name, marker string
		seed         func(t *testing.T, root string)
	}{
		{"authority host", "etc/authority-host", func(t *testing.T, root string) { seed(t, root, "etc/authority-host", false) }},
		{"authority host opt", "opt/authority-host", func(t *testing.T, root string) { seed(t, root, "opt/authority-host", false) }},
		{"authority host state", "var/lib/authority-host", func(t *testing.T, root string) { seed(t, root, "var/lib/authority-host", false) }},
		{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json", true) }},
		{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/activation-signers", true) }},
		{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/launcher/instances/one", true) }},
		{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { seed(t, root, "usr/lib/ataniq/ataniq-render", true) }},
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
		ownExe(t, "/usr/lib/ataniq/ataniq-render", nil)
		code, diag := enter(t, t.TempDir(), "help")
		if want := refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder"); code != 1 || diag != want {
			t.Errorf("exit %d, journal %q", code, diag)
		}
	})
}

func TestDevStartTrustRoot(t *testing.T) {
	t.Run("outside the dev folder", func(t *testing.T) {
		for _, exe := range []string{"/tmp/x/ataniq-render-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-render-devlaunch", "/usr/local/bin/ataniq-render"} {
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
		{"another dev executable", "/usr/lib/ataniq-devlaunch/ataniq-render-witness-devlaunch", nil, "not the render broker executable"},
		{"not clean", "/usr/lib/ataniq-devlaunch/../ataniq-devlaunch/ataniq-render-devlaunch", nil, "not absolute and clean"},
		{"relative", "ataniq-render-devlaunch", nil, "not absolute and clean"},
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
	t.Run("the render broker proceeds", func(t *testing.T) {
		ownExe(t, devRenderExe, nil)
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

// The start is refused at and after the dev sunset, and not before it.
func TestDevStartSunset(t *testing.T) {
	ownExe(t, devRenderExe, nil)
	for _, at := range []time.Time{hostlayout.Sunset, hostlayout.Sunset.Add(24 * time.Hour)} {
		atTime(t, at)
		code, diag := enter(t, t.TempDir(), "serve")
		if want := refusedLine(hostlayout.CodeSunset, "sunset", hostlayout.Sunset.Format(time.RFC3339)); code != 1 || diag != want {
			t.Errorf("%s: exit %d, journal %q", at, code, diag)
		}
	}
	atTime(t, hostlayout.Sunset.Add(-time.Second))
	var diag bytes.Buffer
	if err := devStart(t.TempDir(), []string{"serve"}, &diag); err != nil {
		t.Fatalf("one second before the sunset: %v", err)
	}
}

// The mark line is the journal's first line on every invocation, refused or
// not.
func TestDevStartLine(t *testing.T) {
	for _, exe := range []string{"/tmp/x/ataniq-render-devlaunch", devRenderExe} {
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
