//go:build linux && ataniq_devlaunch

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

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
