//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"os"
	"path"
	"path/filepath"
	"testing"

	"ataniq/internal/authorityhost/noaicheck"
	"ataniq/internal/hostlayout"
)

func TestGuardFolderIsAuthorityHosts(t *testing.T) {
	if hostlayout.Mode != "release" {
		t.Fatalf("mode %q", hostlayout.Mode)
	}
	if guardDirectory != "/var/lib/authority-host" || guardDirectory != hostlayout.Current().WitnessGuard {
		t.Fatalf("guard folder %q, layout %q", guardDirectory, hostlayout.Current().WitnessGuard)
	}
}

func TestWitnessEgressUnitIsReleaseName(t *testing.T) {
	const release = "ataniq-witness.service"
	if got := hostlayout.Current().WitnessUnit; got != release || got != path.Base(noaicheck.WitnessUnit) {
		t.Fatalf("unit %q, noaicheck %q", got, noaicheck.WitnessUnit)
	}
	_, configPath := fixture(t)
	call(t, configPath, "init", 0)
	root := filepath.Dir(configPath)
	grant := func(unit, address string) {
		t.Helper()
		dir := filepath.Join(root, "etc/systemd/system", unit+".d")
		must(t, os.MkdirAll(dir, 0755))
		must(t, os.WriteFile(filepath.Join(dir, "egress.conf"), []byte("[Service]\nIPAddressAllow="+address+"\n"), 0644))
	}
	// The fixture's home is 192.0.2.4: a wrong grant under the dev unit's name
	// is not read by the release witness.
	grant("ataniq-dev-witness.service", "192.0.2.5/32")
	call(t, configPath, "check", 0)
	grant(release, "192.0.2.5/32")
	if got := call(t, configPath, "check", 1); got != "invalid witness egress drop-in\n" {
		t.Fatal(got)
	}
}

func TestNoDevChecksInRelease(t *testing.T) {
	t.Run("RunsWithAuthorityHostMarkers", func(t *testing.T) {
		_, configPath := fixture(t)
		root := filepath.Dir(configPath)
		for _, dir := range []string{"etc/authority-host", "opt/authority-host", "usr/lib/ataniq", "etc/ataniq"} {
			must(t, os.MkdirAll(filepath.Join(root, dir), 0755))
		}
		must(t, os.WriteFile(filepath.Join(root, "etc/ataniq/managed-activation.json"), nil, 0644))
		must(t, os.WriteFile(filepath.Join(root, "usr/lib/ataniq/ataniqd"), nil, 0755))
		for _, op := range []string{"init", "check"} {
			var all bytes.Buffer
			if code := entry(t.Context(), root, []string{op, "--config", configPath}, &all, &all); code != 0 {
				t.Fatalf("%s: exit %d, %s", op, code, &all)
			}
			if op == "check" && all.String() != "witness check ok\n" {
				t.Fatalf("output %q", all.String())
			}
		}
	})
	t.Run("NoStartLine", func(t *testing.T) {
		var out, diag bytes.Buffer
		if code := entry(t.Context(), t.TempDir(), []string{"--help"}, &out, &diag); code != 0 || out.String() != usage+"\n" || diag.Len() != 0 {
			t.Fatalf("exit %d, out %q, diag %q", code, &out, &diag)
		}
		diag.Reset()
		missing := filepath.Join(t.TempDir(), "absent", "root")
		for _, args := range [][]string{nil, {"check", "--config", "x"}} {
			if err := devStart(missing, args, &diag); err != nil || diag.Len() != 0 {
				t.Fatalf("%v: %v, %q", args, err, &diag)
			}
		}
	})
}
