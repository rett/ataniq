//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

const (
	devWitnessExe  = "/usr/lib/ataniq-devlaunch/ataniq-witness-devlaunch"
	releaseGuard   = "/var/lib/authority-host"
	devGuardFolder = "/var/lib/ataniq-devlaunch-witness"
)

// ownExe makes the seam answer exe for the rest of the test. These tests do
// not run in parallel.
func ownExe(t *testing.T, exe string, err error) {
	t.Helper()
	old := devOwnExe
	devOwnExe = func() (string, error) { return exe, err }
	t.Cleanup(func() { devOwnExe = old })
}

// enter runs entry with the dev witness's own path and returns the exit code,
// the standard output and the diagnostics.
func enter(t *testing.T, root string, args ...string) (int, string, string) {
	t.Helper()
	var out, diag bytes.Buffer
	code := entry(t.Context(), root, args, &out, &diag)
	return code, out.String(), diag.String()
}

func enterConfig(t *testing.T, configPath, op string) (int, string, string) {
	t.Helper()
	return enter(t, filepath.Dir(configPath), op, "--config", configPath)
}

func refusedLine(code, marker, detail string) string {
	return hostlayout.StartLine() + "\n" + (&hostlayout.Refusal{Code: code, Marker: marker, Detail: detail}).Error() + "\n"
}

func TestDevGuardFolder(t *testing.T) {
	t.Run("IsLayoutValue", func(t *testing.T) {
		if hostlayout.Mode != "devlaunch" {
			t.Fatalf("mode %q", hostlayout.Mode)
		}
		if guardDirectory != hostlayout.Current().WitnessGuard || guardDirectory != devGuardFolder {
			t.Fatalf("guard folder %q, layout %q", guardDirectory, hostlayout.Current().WitnessGuard)
		}
	})
	t.Run("DisjointFromAuthorityHost", func(t *testing.T) {
		under := func(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }
		if under(guardDirectory, releaseGuard) || under(releaseGuard, guardDirectory) {
			t.Fatalf("%q and %q overlap", guardDirectory, releaseGuard)
		}
	})
	t.Run("PinnedAtDevPath", func(t *testing.T) {
		ownExe(t, devWitnessExe, nil)
		_, configPath := fixture(t)
		if code, _, diag := enterConfig(t, configPath, "init"); code != 0 {
			t.Fatal(diag)
		}
		dir := filepath.Join(filepath.Dir(configPath), strings.TrimPrefix(devGuardFolder, "/"))
		must(t, os.Remove(dir))
		if code, _, _ := enterConfig(t, configPath, "check"); code != 1 {
			t.Fatalf("folder missing: exit %d", code)
		}
		must(t, os.WriteFile(dir, nil, 0644))
		if code, _, _ := enterConfig(t, configPath, "check"); code != 1 {
			t.Fatalf("a file: exit %d", code)
		}
		must(t, os.Remove(dir))
		must(t, os.Mkdir(dir, 0755))
		must(t, os.WriteFile(filepath.Join(dir, "decisions.inhibit"), nil, 0644))
		if code, out, diag := enterConfig(t, configPath, "check"); code != 0 {
			t.Fatalf("exit %d: %s%s", code, out, diag)
		}
	})
}

func TestDevWitnessRefusesAuthorityHost(t *testing.T) {
	ownExe(t, devWitnessExe, nil)
	// seed makes a folder, or a file with its folder, under the fixture root.
	seed := func(t *testing.T, root, name string, file bool) {
		t.Helper()
		full := filepath.Join(root, name)
		if file {
			must(t, os.MkdirAll(filepath.Dir(full), 0755))
			must(t, os.WriteFile(full, nil, 0644))
			return
		}
		must(t, os.MkdirAll(full, 0755))
	}
	t.Run("AuthorityHostFolders", func(t *testing.T) {
		for _, marker := range []string{"etc/authority-host", "opt/authority-host", "var/lib/authority-host"} {
			_, configPath := fixture(t)
			root := filepath.Dir(configPath)
			seed(t, root, marker, false)
			code, out, diag := enterConfig(t, configPath, "check")
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, marker, "present") {
				t.Errorf("%s: exit %d, out %q, diag %q", marker, code, out, diag)
			}
		}
	})
	t.Run("OtherProductionMarkers", func(t *testing.T) {
		for _, tc := range []struct {
			name, marker string
			seed         func(t *testing.T, root string)
		}{
			{"record", "etc/ataniq/managed-activation.json", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/managed-activation.json", true) }},
			{"signers", "etc/ataniq/activation-signers", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/activation-signers", true) }},
			{"launcher instance", "etc/ataniq/launcher/instances", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/launcher/instances/one", true) }},
			{"production executable", "usr/lib/ataniq", func(t *testing.T, root string) { seed(t, root, "usr/lib/ataniq/ataniqd", true) }},
			{"roster anchor", "etc/ataniq/roster-anchor", func(t *testing.T, root string) { seed(t, root, "etc/ataniq/roster-anchor", true) }},
			{"dangling link", "var/lib/authority-host", func(t *testing.T, root string) {
				must(t, os.MkdirAll(filepath.Join(root, "var/lib"), 0755))
				must(t, os.Symlink("/nonexistent/target", filepath.Join(root, "var/lib/authority-host")))
			}},
		} {
			_, configPath := fixture(t)
			root := filepath.Dir(configPath)
			if tc.name == "dangling link" {
				must(t, os.RemoveAll(filepath.Join(root, "var/lib/authority-host")))
			}
			tc.seed(t, root)
			code, out, diag := enterConfig(t, configPath, "check")
			if code != 1 || out != "" || diag != refusedLine(hostlayout.CodeProductionHost, tc.marker, "present") {
				t.Errorf("%s: exit %d, out %q, diag %q", tc.name, code, out, diag)
			}
		}
	})
	t.Run("OwnPathUnderProductionLib", func(t *testing.T) {
		ownExe(t, "/usr/lib/ataniq/ataniq-witness", nil)
		_, configPath := fixture(t)
		code, out, diag := enterConfig(t, configPath, "check")
		want := refusedLine(hostlayout.CodeProductionHost, "usr/lib/ataniq", "the executable lies under the production folder")
		if code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("RefusedBeforeConfigRead", func(t *testing.T) {
		_, configPath := fixture(t)
		root := filepath.Dir(configPath)
		seed(t, root, "etc/authority-host", false)
		missing := filepath.Join(root, "no-such-config")
		code, _, diag := enter(t, root, "check", "--config", missing)
		if want := refusedLine(hostlayout.CodeProductionHost, "etc/authority-host", "present"); code != 1 || diag != want {
			t.Errorf("exit %d, diag %q", code, diag)
		}
		if strings.Contains(diag, "unsafe or missing witness file") {
			t.Error("the configuration was read")
		}
		if code, _, diag := enterConfig(t, configPath, "init"); code != 1 || !strings.Contains(diag, "production-host") {
			t.Errorf("init: exit %d, diag %q", code, diag)
		}
		entries, err := os.ReadDir(filepath.Join(root, "state"))
		must(t, err)
		if len(entries) != 0 {
			t.Errorf("the state folder holds %d entries", len(entries))
		}
	})
}

func TestDevWitnessTrustRoot(t *testing.T) {
	t.Run("OutsideDevLibRefused", func(t *testing.T) {
		for _, exe := range []string{"/tmp/x/ataniq-witness-devlaunch", "/usr/lib/ataniq-devlaunch/sub/ataniq-witness-devlaunch", "ataniq-witness-devlaunch"} {
			ownExe(t, exe, nil)
			_, configPath := fixture(t)
			code, out, diag := enterConfig(t, configPath, "check")
			if code != 1 || out != "" || !strings.HasPrefix(diag, hostlayout.StartLine()+"\nhostlayout: refused: "+hostlayout.CodeOutsideTrustRoot+": own-path") || strings.Count(diag, "\n") != 2 {
				t.Errorf("%s: exit %d, out %q, diag %q", exe, code, out, diag)
			}
		}
	})
	t.Run("OtherDevExecutableRefused", func(t *testing.T) {
		ownExe(t, "/usr/lib/ataniq-devlaunch/ataniqd-devlaunch", nil)
		_, configPath := fixture(t)
		code, out, diag := enterConfig(t, configPath, "check")
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "not the witness executable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("UnreadableOwnPathRefused", func(t *testing.T) {
		ownExe(t, "", errors.New("no /proc"))
		_, configPath := fixture(t)
		code, out, diag := enterConfig(t, configPath, "check")
		if want := refusedLine(hostlayout.CodeOutsideTrustRoot, "own-path", "unreadable"); code != 1 || out != "" || diag != want {
			t.Errorf("exit %d, out %q, diag %q", code, out, diag)
		}
	})
	t.Run("WitnessExecutableProceeds", func(t *testing.T) {
		ownExe(t, devWitnessExe, nil)
		_, configPath := fixture(t)
		if code, out, diag := enterConfig(t, configPath, "init"); code != 0 || out != "witness store initialized\n" || diag != hostlayout.StartLine()+"\n" {
			t.Fatalf("init: exit %d, out %q, diag %q", code, out, diag)
		}
		if code, out, diag := enterConfig(t, configPath, "check"); code != 0 || out != "witness check ok\n" || diag != hostlayout.StartLine()+"\n" {
			t.Fatalf("check: exit %d, out %q, diag %q", code, out, diag)
		}
	})
}

func TestDevWitnessStartLine(t *testing.T) {
	t.Run("MarkFirstOnDiag", func(t *testing.T) {
		_, configPath := fixture(t)
		root := filepath.Dir(configPath)
		for _, tc := range []struct {
			exe  string
			want int
		}{{"/tmp/x/ataniq-witness-devlaunch", 1}, {devWitnessExe, 0}} {
			ownExe(t, tc.exe, nil)
			if tc.want == 0 {
				if code, _, diag := enterConfig(t, configPath, "init"); code != 0 {
					t.Fatal(diag)
				}
			}
			for _, args := range [][]string{{"check", "--config", configPath}, {"--help"}} {
				code, out, diag := enter(t, root, args...)
				first, _, _ := strings.Cut(diag, "\n")
				if first != hostlayout.StartLine() || !strings.Contains(first, hostlayout.Mark) {
					t.Errorf("%s %v: first line %q", tc.exe, args, first)
				}
				if strings.Contains(out, hostlayout.Mark) {
					t.Errorf("%s %v: the mark is on out: %q", tc.exe, args, out)
				}
				if args[0] == "check" && code != tc.want {
					t.Errorf("%s: exit %d", tc.exe, code)
				}
			}
		}
	})
}

func TestDevWitnessEgressUnit(t *testing.T) {
	grant := func(t *testing.T, configPath, unit, address string) {
		t.Helper()
		dir := filepath.Join(filepath.Dir(configPath), "etc/systemd/system", unit+".d")
		must(t, os.MkdirAll(dir, 0755))
		must(t, os.WriteFile(filepath.Join(dir, "egress.conf"), []byte("[Service]\nIPAddressAllow="+address+"\n"), 0644))
	}
	t.Run("IsDevName", func(t *testing.T) {
		if got := hostlayout.Current().WitnessUnit; got != "ataniq-dev-witness.service" {
			t.Fatal(got)
		}
		if path.Base(hostlayout.Current().WitnessUnit) == "ataniq-witness.service" {
			t.Fatal("the release name")
		}
	})
	t.Run("DevDropInRead", func(t *testing.T) {
		ownExe(t, devWitnessExe, nil)
		_, configPath := fixture(t)
		if code, _, diag := enterConfig(t, configPath, "init"); code != 0 {
			t.Fatal(diag)
		}
		grant(t, configPath, "ataniq-dev-witness.service", "192.0.2.5/32")
		code, _, diag := enterConfig(t, configPath, "check")
		if code != 1 || !strings.Contains(diag, "invalid witness egress drop-in\n") {
			t.Fatalf("wrong grant: exit %d, diag %q", code, diag)
		}
		grant(t, configPath, "ataniq-dev-witness.service", "192.0.2.4/32")
		if code, out, diag := enterConfig(t, configPath, "check"); code != 0 {
			t.Fatalf("right grant: exit %d, %s%s", code, out, diag)
		}
	})
	t.Run("ReleaseDropInNotRead", func(t *testing.T) {
		ownExe(t, devWitnessExe, nil)
		_, configPath := fixture(t)
		if code, _, diag := enterConfig(t, configPath, "init"); code != 0 {
			t.Fatal(diag)
		}
		grant(t, configPath, "ataniq-witness.service", "192.0.2.5/32")
		if code, out, diag := enterConfig(t, configPath, "check"); code != 0 {
			t.Fatalf("exit %d, %s%s", code, out, diag)
		}
	})
}
