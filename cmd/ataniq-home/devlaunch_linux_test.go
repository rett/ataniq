//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
)

// showSHA256 is the sha256 of the dev golden's file bytes at epoch 7, made
// outside Go once:
//
//	sed 's/"activation_epoch":"3"/"activation_epoch":"7"/' \
//	  internal/activation/testdata/waiver.json | sha256sum
const showSHA256 = "2ba6f4aa7ef5bee06e8a1eab8221aceec15f49b03381d4f262dca4ce664a4de0"

// showRecord is the dev golden of the activation package's tests
// (internal/activation/testdata/waiver.json) at epoch 7, read from that file so
// that a change of the dev profile that the activation package follows does not
// break this test.
func showRecord() activation.Record {
	file, err := os.ReadFile("../../internal/activation/testdata/waiver.json")
	if err != nil {
		panic(err)
	}
	rec, err := activation.Decode(file)
	if err != nil {
		panic(err)
	}
	rec.ActivationEpoch = 7
	return rec
}

// devExe is the one place the dev home runs from: the dev folder and the
// home's name, as the layout names them.
func devExe() string {
	l := hostlayout.Current()
	return path.Join(l.LibDir, l.HomeExe)
}

// ownExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func ownExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// enter runs entry over the host root and returns the exit code, the standard
// output and the diagnostics. It runs entry in a goroutine and fails after 30
// seconds: a test that expects a refusal must not hang when none comes.
func enter(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	type result struct {
		code      int
		out, diag string
	}
	done := make(chan result, 1)
	go func() {
		var out, diag bytes.Buffer
		code := entry(root, args, &out, &diag, 1000)
		done <- result{code, out.String(), diag.String()}
	}()
	select {
	case r := <-done:
		return r.code, r.out, r.diag
	case <-time.After(30 * time.Second):
		t.Fatalf("entry %q did not return", args)
		return 0, "", ""
	}
}

// refusedLine is what a refused start writes to the diagnostics: the mark
// line and the refusal's line.
func refusedLine(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

// seed makes a folder, or a file with its folder, under the host root.
func seed(t *testing.T, root, name string, file bool) {
	t.Helper()
	full := filepath.Join(root, name)
	if file {
		must(t, os.MkdirAll(filepath.Dir(full), 0755))
		must(t, os.WriteFile(full, nil, 0644))
		return
	}
	must(t, os.MkdirAll(full, 0755))
}

// productionMarkers is each marker of hostlayout.CheckHost, relative to the
// root, with the way a test seeds it alone.
var productionMarkers = []struct {
	name, marker string
	seed         func(t *testing.T, root string)
}{
	{"authority-host etc", "etc/authority-host", func(t *testing.T, root string) { seed(t, root, "etc/authority-host", false) }},
	{"authority-host opt", "opt/authority-host", func(t *testing.T, root string) { seed(t, root, "opt/authority-host", false) }},
	{"authority-host var", "var/lib/authority-host", func(t *testing.T, root string) { seed(t, root, "var/lib/authority-host", false) }},
	{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json", true) }},
	{"signature", "etc/ataniq/managed-activation.json.sig", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json.sig", true) }},
	{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/activation-signers", true) }},
	{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/launcher/instances/one", true) }},
	{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { seed(t, root, "usr/lib/ataniq/ataniqd", true) }},
	{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/roster-anchor", true) }},
	{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
		must(t, os.MkdirAll(filepath.Join(root, "var/lib"), 0755))
		must(t, os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")))
	}},
}

// listing is every path under dir, with its mode, for "nothing was created".
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var all []string
	must(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		all = append(all, p+" "+info.Mode().String())
		return nil
	}))
	return all
}

func TestDevHome(t *testing.T) {
	t.Run("ProductionHostRefused", func(t *testing.T) {
		ownExe(t, devExe(), nil)
		r := newHomeRig(t)
		state, binding := snapshotTree(t, r.c.State), snapshotTree(t, r.bindingDir)
		for _, tc := range productionMarkers {
			root := t.TempDir()
			tc.seed(t, root)
			code, out, diag := enter(t, root, r.serveArgs()...)
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, tc.marker, "present") {
				t.Errorf("%s: exit %d, out %q, diag %q", tc.name, code, out, diag)
			}
		}
		t.Run("UnreadableFolder", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Fatal("this test needs an unprivileged user: a folder of mode 0000 is readable by root")
			}
			root := t.TempDir()
			must(t, os.MkdirAll(filepath.Join(root, "usr/lib/ataniq"), 0755))
			must(t, os.Chmod(filepath.Join(root, "usr/lib/ataniq"), 0))
			t.Cleanup(func() { os.Chmod(filepath.Join(root, "usr/lib/ataniq"), 0755) })
			code, out, diag := enter(t, root, r.serveArgs()...)
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "unreadable") {
				t.Errorf("exit %d, out %q, diag %q", code, out, diag)
			}
		})
		t.Run("OwnPathUnderProductionLib", func(t *testing.T) {
			ownExe(t, "/usr/lib/ataniq/ataniq-home", nil)
			code, out, diag := enter(t, t.TempDir(), r.serveArgs()...)
			want := refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder")
			if code != 1 || out != "" || diag != want {
				t.Errorf("exit %d, out %q, diag %q", code, out, diag)
			}
		})
		if !sameFiles(state, snapshotTree(t, r.c.State)) || !sameFiles(binding, snapshotTree(t, r.bindingDir)) {
			t.Error("a refused start changed the state root or the binding folder")
		}
		r.noLaunchLog()
		r.expectCalls()
	})
	t.Run("OutsideDevLibRefused", func(t *testing.T) {
		configPath, _ := fixture(t)
		for _, exe := range []string{"/tmp/x/ataniq-home-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-home-devlaunch",
			"ataniq-home-devlaunch", "/usr/lib/ataniq-devlaunch/../ataniq-devlaunch/ataniq-home-devlaunch"} {
			ownExe(t, exe, nil)
			for _, args := range [][]string{{"pins", "--config", configPath}, {"--help"}} {
				code, out, diag := enter(t, t.TempDir(), args...)
				if code != 1 || out != "" || !strings.HasPrefix(diag, hostlayout.StartLine()+"\nhostlayout: refused: "+hostlayout.CodeOutsideTrustRoot+": own-path") || strings.Count(diag, "\n") != 2 {
					t.Errorf("%s %v: exit %d, out %q, diag %q", exe, args, code, out, diag)
				}
			}
		}
		relative := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "not absolute and clean")
		ownExe(t, "ataniq-home-devlaunch", nil)
		if _, _, diag := enter(t, t.TempDir(), "help"); diag != relative {
			t.Errorf("a relative own path: %q, want %q", diag, relative)
		}
	})
	t.Run("OtherDevExecutableRefused", func(t *testing.T) {
		ownExe(t, "/usr/lib/ataniq-devlaunch/ataniqd-devlaunch", nil)
		configPath, _ := fixture(t)
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "not the home executable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("UnreadableOwnPathRefused", func(t *testing.T) {
		ownExe(t, "", errors.New("no /proc"))
		configPath, _ := fixture(t)
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "unreadable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("HomeExecutableProceeds", func(t *testing.T) {
		ownExe(t, devExe(), nil)
		configPath, _ := fixture(t)
		call(t, configPath, "identity-init")
		wantCode, wantOut, wantDiag := invoke(configPath, "pins", 1000)
		if wantCode != 0 || wantDiag != "" {
			t.Fatalf("run: exit %d, %q", wantCode, wantDiag)
		}
		code, out, diag := enter(t, t.TempDir(), "pins", "--config", configPath)
		if code != 0 || out != wantOut || diag != hostlayout.StartLine()+"\n" {
			t.Errorf("pins: exit %d, out %q, diag %q", code, out, diag)
		}
		code, out, diag = enter(t, t.TempDir(), "help")
		if code != 0 || out != usage+"\n" || diag != hostlayout.StartLine()+"\n" {
			t.Errorf("help: exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("StartLineOnDiag", func(t *testing.T) {
		configPath, _ := fixture(t)
		call(t, configPath, "identity-init")
		old := loadActivation
		loadActivation = func() activation.State {
			return activation.State{Status: activation.Off, Reason: &activation.Error{Reason: activation.ReasonAbsent, Detail: "missing"}}
		}
		t.Cleanup(func() { loadActivation = old })
		for _, tc := range []struct {
			exe  string
			pass bool
		}{{"/tmp/x/ataniq-home-devlaunch", false}, {devExe(), true}} {
			ownExe(t, tc.exe, nil)
			for _, args := range [][]string{{"pins", "--config", configPath}, {"status", "--config", configPath},
				{"activation", "show", "--config", configPath}, {"help"}} {
				code, out, diag := enter(t, t.TempDir(), args...)
				first, _, _ := strings.Cut(diag, "\n")
				if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
					t.Errorf("%s %v: first line %q", tc.exe, args, first)
				}
				if strings.Contains(out, hostlayout.Mark) {
					t.Errorf("%s %v: the mark is on the standard output: %q", tc.exe, args, out)
				}
				if tc.pass == (code == 1) {
					t.Errorf("%s %v: exit %d", tc.exe, args, code)
				}
				if !tc.pass && out != "" {
					t.Errorf("%s %v: a refusal wrote %q", tc.exe, args, out)
				}
			}
		}
	})
}

// sameFiles reports whether two file maps hold the same names and bytes.
func sameFiles(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || !bytes.Equal(v, w) {
			return false
		}
	}
	return true
}

// TestDevStartRefusesProductionHost is the per-command case: with one
// production marker present, every command line of the usage and help exits 1
// with the mark line and the marker's line and nothing else, never a
// configuration error, and creates nothing.
func TestDevStartRefusesProductionHost(t *testing.T) {
	ownExe(t, devExe(), nil)
	root := t.TempDir()
	seed(t, root, "etc/authority-host", false)
	before := listing(t, root)
	golden, err := os.ReadFile("testdata/usage.golden")
	must(t, err)
	commands := [][]string{{"help"}, {"--help"}}
	for line := range strings.Lines(strings.TrimSuffix(string(golden), "\n")) {
		lines, _ := expandUsage(t, strings.TrimSuffix(line, "\n"))
		for _, units := range lines {
			commands = append(commands, flatten(units))
		}
	}
	want := refusedLine(hostlayout.CodeProductionHost, "etc/authority-host", "present")
	for _, args := range commands {
		if code, out, diag := enter(t, root, args...); code != 1 || out != "" || diag != want {
			t.Errorf("%q: exit %d, out %q, diag %q", args, code, out, diag)
		}
	}
	if len(commands) < 20 {
		t.Errorf("only %d command lines were run", len(commands))
	}
	if after := listing(t, root); !slices.Equal(before, after) {
		t.Errorf("the root changed: %v, was %v", after, before)
	}
}
