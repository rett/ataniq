//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// devHolderExe is the one place the dev holder runs from: the dev folder and
// the holder's name, as the layout names them.
func devHolderExe() string {
	l := hostlayout.Current()
	return path.Join(l.LibDir, l.HolderExe)
}

// setOwnExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func setOwnExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// devEntry runs entry over the host root with deps that write the standard
// output and the command's diagnostics to out. It returns the exit code, the
// standard output, entry's own diagnostics and how many times mk was called.
func devEntry(t *testing.T, root string, args ...string) (code int, out, diag string, made int) {
	t.Helper()
	var o, d bytes.Buffer
	code = entry(root, args, &d, func() deps {
		made++
		return deps{stdout: &o, stderr: &o}
	})
	return code, o.String(), d.String(), made
}

// devRefusedLines is what a refused start writes to its diagnostics: the mark
// line and the refusal's line.
func devRefusedLines(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

// devSeed makes a folder, or a file with its folder, under the host root.
func devSeed(t *testing.T, root, name string, file bool) {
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

// devProductionMarkers is each marker of hostlayout.CheckHost, relative to the
// root, with the way a test seeds it alone, and a dangling link in a marker's
// place.
var devProductionMarkers = []struct {
	name, marker string
	seed         func(t *testing.T, root string)
}{
	{"authority-host etc", "etc/authority-host", func(t *testing.T, root string) { devSeed(t, root, "etc/authority-host", false) }},
	{"authority-host opt", "opt/authority-host", func(t *testing.T, root string) { devSeed(t, root, "opt/authority-host", false) }},
	{"authority-host var", "var/lib/authority-host", func(t *testing.T, root string) { devSeed(t, root, "var/lib/authority-host", false) }},
	{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/managed-activation.json", true) }},
	{"signature", "etc/ataniq/managed-activation.json.sig", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/managed-activation.json.sig", true) }},
	{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/activation-signers", true) }},
	{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/launcher/instances/one", true) }},
	{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { devSeed(t, root, "usr/lib/ataniq/ataniqd", true) }},
	{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { devSeed(t, root, "etc/ataniq/roster-anchor", true) }},
	{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
		if err := os.MkdirAll(filepath.Join(root, "var/lib"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")); err != nil {
			t.Fatal(err)
		}
	}},
}

// devSafeLines are command lines that run answers without reading a host
// file: the version, help, no argument and wrong usage. devCommandLines adds
// the managed line and a scratch line, which a test gives only to a start
// that is refused.
var (
	devSafeLines    = [][]string{{"--version"}, {"--help"}, {}, {"--no-such-flag"}}
	devCommandLines = append(slices.Clone(devSafeLines),
		[]string{managedFlag, launchDirFlag, "/run/ataniq-devlaunch-instance/0123456789abcdef/holder/x"},
		[]string{"--scratch", "--role", "demo/lead", "--", "/bin/true"})
)

// TestDevStartRefusesProductionHost is the per-command case: with one
// production marker present, every command line exits 2 with the mark line
// and the marker's line on its diagnostics and nothing else, the command's
// deps are never made, and the root is not changed.
func TestDevStartRefusesProductionHost(t *testing.T) {
	setOwnExe(t, devHolderExe(), nil)
	check := func(t *testing.T, root, want string) {
		t.Helper()
		for _, args := range devCommandLines {
			code, out, diag, made := devEntry(t, root, args...)
			if code != exitRefuse || out != "" || diag != want || made != 0 {
				t.Errorf("%q: exit %d, out %q, diag %q, deps made %d times", args, code, out, diag, made)
			}
		}
	}
	for _, m := range devProductionMarkers {
		t.Run(m.name, func(t *testing.T) {
			root := t.TempDir()
			m.seed(t, root)
			before := devListing(t, root)
			check(t, root, devRefusedLines(hostlayout.CodeProductionHost, m.marker, "present"))
			if after := devListing(t, root); !slices.Equal(before, after) {
				t.Errorf("the root changed: %v, was %v", after, before)
			}
		})
	}
	t.Run("unreadable folder", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Fatal("this test needs an unprivileged user: a folder of mode 0000 is readable by root")
		}
		root := t.TempDir()
		lib := filepath.Join(root, "usr/lib/ataniq")
		if err := os.MkdirAll(lib, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lib, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(lib, 0o755) })
		check(t, root, devRefusedLines(hostlayout.CodeProductionHost, "usr/lib/ataniq", "unreadable"))
	})
	t.Run("own path under the production folder", func(t *testing.T) {
		setOwnExe(t, "/usr/lib/ataniq/ataniq-holder", nil)
		check(t, t.TempDir(), devRefusedLines(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder"))
	})
}

// devListing is every path under dir, with its mode, for "nothing was
// created".
func devListing(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all = append(all, p+" "+info.Mode().String())
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return all
}

// TestDevHolderStart holds the dev holder's start check on a clean root.
func TestDevHolderStart(t *testing.T) {
	notInDev := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "the executable is not a dev executable in "+hostlayout.Current().LibDir)
	t.Run("StartLineOnEveryRun", func(t *testing.T) {
		for _, exe := range []string{devHolderExe(), "/srv/other/ataniq-holder-devlaunch", "/usr/lib/ataniq/ataniq-holder"} {
			setOwnExe(t, exe, nil)
			lines := devCommandLines
			if exe == devHolderExe() {
				lines = devSafeLines // these pass to run
			}
			for _, args := range lines {
				_, _, diag, _ := devEntry(t, t.TempDir(), args...)
				first, _, _ := strings.Cut(diag, "\n")
				if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
					t.Errorf("%s %q: first line %q", exe, args, first)
				}
			}
		}
	})
	t.Run("NotInTheDevFolderRefused", func(t *testing.T) {
		for _, exe := range []string{"/srv/other/ataniq-holder-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-holder-devlaunch",
			"/usr/lib/ataniq-devlaunch-agents/ataniq-holder-devlaunch"} {
			setOwnExe(t, exe, nil)
			for _, args := range [][]string{{"--help"}, {managedFlag, launchDirFlag, "/x"}} {
				code, out, diag, made := devEntry(t, t.TempDir(), args...)
				if code != exitRefuse || out != "" || diag != notInDev || made != 0 {
					t.Errorf("%s %q: exit %d, out %q, diag %q, deps made %d times", exe, args, code, out, diag, made)
				}
			}
		}
		setOwnExe(t, "ataniq-holder-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not absolute and clean") {
			t.Errorf("a relative own path: exit %d, diag %q, deps made %d times", code, diag, made)
		}
	})
	t.Run("NotTheHolderRefused", func(t *testing.T) {
		l := hostlayout.Current()
		for _, name := range []string{l.DaemonExe, l.HomeExe, l.LauncherExe, l.WitnessExe} {
			setOwnExe(t, path.Join(l.LibDir, name), nil)
			code, out, diag, made := devEntry(t, t.TempDir(), managedFlag, launchDirFlag, "/x")
			if want := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not the holder executable"); code != exitRefuse || out != "" || diag != want || made != 0 {
				t.Errorf("%s: exit %d, out %q, diag %q, deps made %d times", name, code, out, diag, made)
			}
		}
	})
	t.Run("OwnPathUnreadableRefused", func(t *testing.T) {
		setOwnExe(t, "", errors.New("no proc in this test"))
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if want := devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "unreadable"); code != exitRefuse || out != "" || diag != want || made != 0 {
			t.Errorf("exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
	})
	t.Run("VersionExemptFromTheFolderRule", func(t *testing.T) {
		setOwnExe(t, "/srv/other/ataniq-holder-devlaunch", nil)
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if code != exitOK || !strings.HasPrefix(out, "ataniq-holder ") || diag != hostlayout.StartLine()+"\n" || made != 1 {
			t.Errorf("--version: exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
		// The exemption is from the folder rule only: the host's markers and
		// the holder's name still apply, and only to --version alone.
		root := t.TempDir()
		devSeed(t, root, "etc/authority-host", false)
		if code, _, diag, made := devEntry(t, root, "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeProductionHost, "etc/authority-host", "present") {
			t.Errorf("--version on a production host: exit %d, diag %q, deps made %d times", code, diag, made)
		}
		setOwnExe(t, "/srv/other/ataniqd-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--version"); code != exitRefuse || made != 0 ||
			diag != devRefusedLines(hostlayout.CodeOutsideTrustRoot, "own-path", "not the holder executable") {
			t.Errorf("--version of another name: exit %d, diag %q, deps made %d times", code, diag, made)
		}
		setOwnExe(t, "/srv/other/ataniq-holder-devlaunch", nil)
		if code, _, diag, made := devEntry(t, t.TempDir(), "--help"); code != exitRefuse || made != 0 || diag != notInDev {
			t.Errorf("--help outside the dev folder: exit %d, diag %q, deps made %d times", code, diag, made)
		}
	})
	t.Run("PassesToRun", func(t *testing.T) {
		setOwnExe(t, devHolderExe(), nil)
		code, out, diag, made := devEntry(t, t.TempDir(), "--version")
		if code != exitOK || out != "ataniq-holder "+version+versionSuffix+"\n" || diag != hostlayout.StartLine()+"\n" || made != 1 {
			t.Errorf("exit %d, out %q, diag %q, deps made %d times", code, out, diag, made)
		}
	})
}
