//go:build linux && !ataniq_devlaunch

package main

import (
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
