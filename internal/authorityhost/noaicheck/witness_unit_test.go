package noaicheck

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	releaseService = "ataniq-witness.service"
	devService     = "ataniq-dev-witness.service"
)

func TestWitnessEgressUnit(t *testing.T) {
	grant := func(a string) string { return "[Service]\nIPAddressAllow=" + a + "\n" }
	dropIn := func(unitDir string) string { return "etc/systemd/system/" + unitDir + "/egress.conf" }

	t.Run("ReleaseScopesUnchanged", func(t *testing.T) {
		want := []string{"ataniq-witness.service.d", "ataniq-.service.d", "service.d"}
		if got := witnessDropInScopes(releaseService); !slices.Equal(got, want) {
			t.Fatalf("%q, want %q", got, want)
		}
		if WitnessService != releaseService || WitnessUnit != "etc/systemd/system/"+releaseService {
			t.Fatal(WitnessService, WitnessUnit)
		}
	})

	t.Run("DevScopes", func(t *testing.T) {
		want := []string{"ataniq-dev-witness.service.d", "ataniq-dev-.service.d", "ataniq-.service.d", "service.d"}
		if got := witnessDropInScopes(devService); !slices.Equal(got, want) {
			t.Fatalf("%q, want %q", got, want)
		}
	})

	t.Run("GrantReadOnlyUnderNamedUnit", func(t *testing.T) {
		addr := netip.MustParseAddr("192.0.2.4")
		for _, tc := range []struct{ granted, other string }{{devService, releaseService}, {releaseService, devService}} {
			f := newFixture(t)
			f.file(dropIn(tc.granted+".d"), grant("192.0.2.4"))
			got, err := WitnessEgressAddress(f.root, tc.granted, false)
			if err != nil || got != addr {
				t.Errorf("%s: %v, %v", tc.granted, got, err)
			}
			got, err = WitnessEgressAddress(f.root, tc.other, false)
			if err != nil || got.IsValid() {
				t.Errorf("%s over a grant of %s: %v, %v", tc.other, tc.granted, got, err)
			}
		}
	})

	t.Run("PrefixDropInApplies", func(t *testing.T) {
		for _, second := range []string{grant("192.0.2.5"), "[Service]\nIPAddressAllow=\n"} {
			f := newFixture(t)
			f.file(dropIn(devService+".d"), grant("192.0.2.4"))
			f.file("etc/systemd/system/ataniq-dev-.service.d/more.conf", second)
			if _, err := WitnessEgressAddress(f.root, devService, false); err != errWitnessEgress {
				t.Errorf("dev unit with prefix drop-in %q: %v", second, err)
			}
			got, err := WitnessEgressAddress(f.root, releaseService, false)
			if err != nil || got.IsValid() {
				t.Errorf("release unit reads the dev prefix: %v, %v", got, err)
			}
		}
	})

	t.Run("BadUnitRefused", func(t *testing.T) {
		f := newFixture(t)
		f.file(dropIn(releaseService+".d"), grant("192.0.2.4"))
		for _, unit := range []string{"", "ataniq-witness", "x.socket", "../x.service", "a/b.service", "a@b.service",
			"Ataniq.service", "-a.service", "a-.service", ".service", "a.b.service", "a\x00b.service", "1a.service",
			"a_b.service", "a b.service", strings.Repeat("a", 256-len(".service")) + ".service"} {
			if _, err := WitnessEgressAddress(f.root, unit, false); err != errWitnessEgress {
				t.Errorf("%q: %v", unit, err)
			}
		}
	})

	t.Run("SystemctlNamesUnit", func(t *testing.T) {
		tool := filepath.Join(t.TempDir(), "systemctl")
		script := "#!/bin/sh\n" +
			"test \"$*\" = '--system show --all -p IPAddressAllow,IPAddressDeny -p LoadState " + devService + "' || exit 1\n" +
			"printf '%s\\n' 'LoadState=loaded' 'IPAddressAllow=' 'IPAddressDeny=any'\nexit 0\n"
		if err := os.WriteFile(tool, []byte(script), 0755); err != nil {
			t.Fatal(err)
		}
		if err := queryWitnessEgress(tool, devService, netip.Addr{}, false); err != nil {
			t.Errorf("dev unit: %v", err)
		}
		if err := queryWitnessEgress(tool, releaseService, netip.Addr{}, false); err == nil {
			t.Error("the release unit passed a stub that wants the dev unit")
		}
	})
}
