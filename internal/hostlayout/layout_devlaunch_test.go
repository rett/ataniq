//go:build linux && ataniq_devlaunch

package hostlayout

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// root makes a temporary tree and returns its folder and a read-only view.
func root(t *testing.T) (string, fs.FS) {
	t.Helper()
	dir := t.TempDir()
	return dir, os.DirFS(dir)
}

// put writes a file, with its folders, under dir.
func put(t *testing.T, dir, name, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// wantRefusal requires err to be a Refusal with this code and marker.
func wantRefusal(t *testing.T, err error, code, marker string) *Refusal {
	t.Helper()
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("err = %v, want a *Refusal with code %q and marker %q", err, code, marker)
	}
	if r.Code != code || (marker != "" && r.Marker != marker) {
		t.Fatalf("refusal = {%q %q %q}, want code %q marker %q", r.Code, r.Marker, r.Detail, code, marker)
	}
	if !strings.Contains(r.Error(), r.Code) || !strings.Contains(r.Error(), r.Marker) {
		t.Fatalf("Error() = %q does not name the code and the marker", r.Error())
	}
	return r
}

// fingerprint returns a well-formed fingerprint derived from seed.
func fingerprint(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

const devExe = "/usr/lib/ataniq-devlaunch/ataniqd-devlaunch"

func TestDevLayout(t *testing.T) {
	t.Run("Golden", func(t *testing.T) {
		want := Layout{
			LibDir:             "/usr/lib/ataniq-devlaunch",
			ConfigDir:          "/etc/ataniq-devlaunch",
			ManagedConfig:      "/etc/ataniq-devlaunch/managed.json",
			RecordPath:         "/etc/ataniq-devlaunch/waiver.json",
			RecordSigPath:      "",
			RecordSignersPath:  "",
			ProductionPinsPath: "/etc/ataniq-devlaunch/production-pins",
			SeatPins:           "/etc/ataniq-devlaunch/seat-pins",
			Desks:              "/etc/ataniq-devlaunch/desks",
			RosterAnchor:       "/etc/ataniq-devlaunch/roster-anchor",
			Ceilings:           "/etc/ataniq-devlaunch/ceilings",
			RosterDeny:         "/etc/ataniq-devlaunch/roster-deny",
			LauncherDigests:    "/etc/ataniq-devlaunch/launcher/digests",
			LauncherInstances:  "/etc/ataniq-devlaunch/launcher/instances",
			LauncherProjects:   "/etc/ataniq-devlaunch/launcher/projects",
			LauncherState:      "/var/lib/ataniq-devlaunch-launcher",
			LauncherRun:        "/run/ataniq-devlaunch-launcher",
			LauncherSock:       "/run/ataniq-devlaunch-launcher-sock",
			HomeGate:           "/run/ataniq-devlaunch-home",
			InstanceRun:        "/run/ataniq-devlaunch-instance",
			DeskState:          "/var/lib/ataniq-devlaunch-desk",
			WitnessGuard:       "/var/lib/ataniq-devlaunch-witness",
			RecordingsDir:      "/var/lib/ataniq-devlaunch-recordings",
			RecordingSwitchDir: "/etc/ataniq-devlaunch/recording",

			RenderStateDir:             "/var/lib/ataniq-devlaunch-render",
			RenderSocketDir:            "/run/ataniq-devlaunch-render",
			RenderOperatorSocketDir:    "/run/ataniq-devlaunch-render-operator",
			RenderWitnessStateDir:      "/var/lib/ataniq-devlaunch-render-witness",
			RenderWitnessSocketDir:     "/run/ataniq-devlaunch-render-witness",
			RenderAnchorRelaySocketDir: "/run/ataniq-devlaunch-render-anchor-relay",
			RenderSignersPath:          "/etc/ataniq-devlaunch/render-signers",
			RenderPacksDir:             "/etc/ataniq-devlaunch/render-packs",
			RenderGatePeersPath:        "/etc/ataniq-devlaunch/render-gate-peers",
			RenderAnchorPinsPath:       "/etc/ataniq-devlaunch/render-anchor-pins",

			SandboxInputs: "/etc/ataniq-devlaunch/sandbox-inputs",
			AgentsDir:     "/usr/lib/ataniq-devlaunch-agents",
			DaemonExe:     "ataniqd-devlaunch",
			HomeExe:       "ataniq-home-devlaunch",
			LauncherExe:   "ataniq-launcher-devlaunch",
			HolderExe:     "ataniq-holder-devlaunch",
			WitnessExe:    "ataniq-witness-devlaunch",

			RenderExe:        "ataniq-render-devlaunch",
			RenderWitnessExe: "ataniq-render-witness-devlaunch",

			ProbeExe:    "ataniq-probe",
			HookExe:     "ataniq-hook",
			DeskExe:     "ataniq-desk",
			DaemonUser:  "ataniqd-dev",
			HomeUser:    "ataniq-home-dev",
			WitnessUser: "ataniq-witness-dev",

			RenderUser:            "ataniq-render-dev",
			RenderWitnessUser:     "ataniq-render-witness-dev",
			RenderAnchorRelayUser: "ataniq-render-anchor-relay-dev",
			RenderEgressUser:      "ataniq-render-egress-dev",

			HolderUserPrefix:   "ataniq-dev-h",
			WorkloadUserPrefix: "ataniq-dev-w",
			DeskUser:           "ataniq-desk-owner-dev",
			HomeGateGroup:      "ataniq-homegate-dev",
			LaunchGroup:        "ataniq-launch-dev",
			DeskGroup:          "ataniq-desk-dev",
			RenderGateGroup:    "ataniq-render-gate-dev",
			UnitPrefix:         "ataniq-m2-",
			SlicePrefix:        "ataniq-dev-",
			WitnessUnit:        "ataniq-dev-witness.service",
			DaemonUnit:         "ataniq-dev-daemon.service",
			HomeUnit:           "ataniq-dev-home.service",
			LauncherUnit:       "ataniq-dev-launcher.service",
			LauncherSocket:     "ataniq-dev-launcher.socket",

			RenderUnit:               "ataniq-dev-render.service",
			RenderSocketUnit:         "ataniq-dev-render.socket",
			RenderOperatorSocketUnit: "ataniq-dev-render-operator.socket",
			RenderWitnessUnit:        "ataniq-dev-render-witness.service",
			RenderAnchorRelayUnit:    "ataniq-dev-render-anchor-relay.service",
			RenderEgressUnit:         "ataniq-dev-render-egress.service",
			RenderEgressSocketUnit:   "ataniq-dev-render-egress.socket",
			RenderWitnessSocketUnit:  "ataniq-dev-render-witness.socket",
		}
		if got := Current(); got != want {
			t.Errorf("Current() = %+v, want %+v", got, want)
		}
		if Mode != "devlaunch" {
			t.Errorf("Mode = %q, want devlaunch", Mode)
		}
		// The text is built from two pieces so that no test file holds it whole.
		if Mark != "ATANIQ-DEVLAUNCH"+"-BUILD-v1" {
			t.Errorf("Mark = %q", Mark)
		}
		line := StartLine()
		if !strings.Contains(line, Mark) || !strings.Contains(line, "2027-01-30T00:00:00Z") {
			t.Errorf("StartLine() = %q, want the mark and the sunset", line)
		}
		if got, err := Current().HolderUser(7); err != nil || got != "ataniq-dev-h07" {
			t.Errorf("HolderUser(7) = %q, %v", got, err)
		}
		if got, err := Current().WorkloadUser(12); err != nil || got != "ataniq-dev-w12" {
			t.Errorf("WorkloadUser(12) = %q, %v", got, err)
		}
	})

	t.Run("ResidueIsDevConfigDir", func(t *testing.T) {
		if got, want := DevResidue(), Current().ConfigDir; got != want {
			t.Errorf("DevResidue() = %q, want the dev ConfigDir %q", got, want)
		}
	})

	t.Run("RenderSignersUnderDevConfigDir", func(t *testing.T) {
		if !under(dev.RenderSignersPath, DevResidue()) {
			t.Errorf("RenderSignersPath %q is outside %q", dev.RenderSignersPath, DevResidue())
		}
	})

	t.Run("RenderGatePeersInDevConfigDir", func(t *testing.T) {
		if dev.RenderGatePeersPath == dev.ConfigDir || !under(dev.RenderGatePeersPath, dev.ConfigDir) || !under(dev.RenderGatePeersPath, DevResidue()) {
			t.Errorf("RenderGatePeersPath %q is not below the dev ConfigDir %q", dev.RenderGatePeersPath, dev.ConfigDir)
		}
		for name, v := range stringFields(dev) {
			if name == "RenderGatePeersPath" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if under(v, dev.RenderGatePeersPath) || under(dev.RenderGatePeersPath, v) {
				t.Errorf("RenderGatePeersPath %q and %s %q are equal or one is below the other", dev.RenderGatePeersPath, name, v)
			}
		}
	})

	t.Run("RenderPacksInDevConfigDir", func(t *testing.T) {
		if dev.RenderPacksDir == dev.ConfigDir || !under(dev.RenderPacksDir, dev.ConfigDir) || !under(dev.RenderPacksDir, DevResidue()) {
			t.Errorf("RenderPacksDir %q is not below the dev ConfigDir %q", dev.RenderPacksDir, dev.ConfigDir)
		}
		for name, v := range stringFields(dev) {
			if name == "RenderPacksDir" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if under(v, dev.RenderPacksDir) || under(dev.RenderPacksDir, v) {
				t.Errorf("RenderPacksDir %q and %s %q are equal or one is below the other", dev.RenderPacksDir, name, v)
			}
		}
	})

	t.Run("SandboxInputsUnderConfigDir", func(t *testing.T) {
		if dev.SandboxInputs == dev.ConfigDir || !under(dev.SandboxInputs, dev.ConfigDir) {
			t.Errorf("SandboxInputs %q is not below ConfigDir %q", dev.SandboxInputs, dev.ConfigDir)
		}
		if !under(dev.SandboxInputs, DevResidue()) {
			t.Errorf("SandboxInputs %q is not below the dev residue %q", dev.SandboxInputs, DevResidue())
		}
		for name, v := range stringFields(dev) {
			if name == "SandboxInputs" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if under(v, dev.SandboxInputs) || under(dev.SandboxInputs, v) {
				t.Errorf("SandboxInputs %q and %s %q are equal or one is below the other", dev.SandboxInputs, name, v)
			}
		}
	})

	t.Run("AgentsDirNotUnderLibDir", func(t *testing.T) {
		for _, lib := range []string{dev.LibDir, production.LibDir} {
			if under(dev.AgentsDir, lib) || under(lib, dev.AgentsDir) {
				t.Errorf("AgentsDir %q and LibDir %q are equal or one is below the other", dev.AgentsDir, lib)
			}
		}
		for name, v := range stringFields(dev) {
			if name == "AgentsDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if under(v, dev.AgentsDir) || under(dev.AgentsDir, v) {
				t.Errorf("AgentsDir %q and %s %q are equal or one is below the other", dev.AgentsDir, name, v)
			}
		}
	})

	t.Run("DisjointFromRelease", func(t *testing.T) {
		d, p := stringFields(dev), stringFields(production)
		isPath := func(v string) bool { return strings.HasPrefix(v, "/") }
		for dn, dv := range d {
			if !isPath(dv) {
				continue
			}
			for pn, pv := range p {
				if !isPath(pv) {
					continue
				}
				if under(dv, pv) || under(pv, dv) {
					t.Errorf("dev %s %q and release %s %q are equal or one is below the other", dn, dv, pn, pv)
				}
			}
		}

		accounts := []string{"DaemonUser", "HomeUser", "WitnessUser", "RenderUser", "RenderWitnessUser", "RenderAnchorRelayUser", "RenderEgressUser", "HolderUserPrefix", "WorkloadUserPrefix", "DeskUser", "HomeGateGroup", "LaunchGroup", "DeskGroup", "RenderGateGroup"}
		for _, dn := range accounts {
			if (strings.HasSuffix(dn, "User") || strings.HasPrefix(dn, "Render")) && !strings.HasSuffix(d[dn], "-dev") {
				t.Errorf("dev %s %q lacks the -dev suffix", dn, d[dn])
			}
			for _, pn := range accounts {
				if d[dn] == p[pn] {
					t.Errorf("dev %s and release %s are both %q", dn, pn, d[dn])
				}
			}
		}
		if dev.DeskUser == dev.DeskGroup {
			t.Errorf("the dev desk account and group are both %q", dev.DeskUser)
		}

		tagged := []string{"DaemonExe", "HomeExe", "LauncherExe", "HolderExe", "WitnessExe", "RenderExe", "RenderWitnessExe"}
		for _, n := range tagged {
			if d[n] == p[n] {
				t.Errorf("%s is %q in both layouts", n, d[n])
			}
		}
		for _, n := range []string{"ProbeExe", "HookExe", "DeskExe"} {
			if d[n] != p[n] {
				t.Errorf("%s is %q in dev and %q in release, want equal", n, d[n], p[n])
			}
		}

		const inst = "0123456789abcdef"
		ds, err := dev.Slice(inst)
		if err != nil {
			t.Fatal(err)
		}
		ps, err := production.Slice(inst)
		if err != nil {
			t.Fatal(err)
		}
		if ds == ps {
			t.Errorf("both layouts name the slice %q", ds)
		}
		// A dev slice is no release slice: after the release prefix the rest
		// is not sixteen hex digits.
		if rest, ok := strings.CutPrefix(ds, production.SlicePrefix); ok {
			if _, err := production.Slice(strings.TrimSuffix(rest, ".slice")); err == nil {
				t.Errorf("the dev slice %q reads as a release slice", ds)
			}
		}
		if dev.WitnessUnit == production.WitnessUnit || dev.WitnessUnit == ds || production.WitnessUnit == ps {
			t.Errorf("a witness unit equals another unit name")
		}

		// Each dev service unit differs from every release unit name and
		// starts with the dev slice prefix (the one-use unit prefix is the
		// release one).
		relUnits := unitFields(production)
		for dn, dv := range unitFields(dev) {
			if dv == ps {
				t.Errorf("dev %s equals the release slice %q", dn, ps)
			}
			for _, pv := range relUnits {
				if dv == pv {
					t.Errorf("dev %s and a release unit are both %q", dn, dv)
				}
			}
			if !strings.HasPrefix(dv, dev.SlicePrefix) {
				t.Errorf("dev %s %q does not start with the dev slice prefix %q", dn, dv, dev.SlicePrefix)
			}
		}
		for _, pv := range relUnits {
			if strings.HasPrefix(pv, dev.UnitPrefix) || strings.HasPrefix(pv, production.UnitPrefix) {
				t.Errorf("the release unit %q starts with a one-use unit prefix", pv)
			}
		}
	})

	t.Run("ServiceUnitsNotOneUse", func(t *testing.T) {
		const inst = "0123456789abcdef"
		slice, err := dev.Slice(inst)
		if err != nil {
			t.Fatal(err)
		}
		isHex32 := func(s string) bool {
			if len(s) != 32 {
				return false
			}
			for _, c := range []byte(s) {
				if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
					return false
				}
			}
			return true
		}
		// A one-use name is the dev unit prefix, 32 lower-case hex digits and
		// the purpose's suffix.
		readsOneUse := func(v string) bool {
			rest, ok := strings.CutPrefix(v, dev.UnitPrefix)
			if !ok {
				return false
			}
			for _, purpose := range []string{"-holder.service", "-workload.service"} {
				if stem, ok := strings.CutSuffix(rest, purpose); ok && isHex32(stem) {
					return true
				}
			}
			return false
		}
		// The control: a real one-use name reads as one, so the test can fail.
		if !readsOneUse(dev.UnitPrefix + strings.Repeat("0123456789abcdef", 2) + "-holder.service") {
			t.Errorf("a one-use name of the dev unit prefix %q does not read as one", dev.UnitPrefix)
		}
		units := unitFields(dev)
		units["Slice"] = slice
		for name, v := range units {
			if strings.HasPrefix(v, dev.UnitPrefix) {
				t.Errorf("dev %s %q starts with the one-use unit prefix %q", name, v, dev.UnitPrefix)
			}
			if readsOneUse(v) {
				t.Errorf("dev %s %q reads as a one-use unit name", name, v)
			}
			if name != "WitnessUnit" && name != "Slice" && (v == dev.WitnessUnit || v == slice) {
				t.Errorf("dev %s %q equals the witness unit or the slice", name, v)
			}
		}
	})

	t.Run("UnitPrefixIsTheDerivedOne", func(t *testing.T) {
		if dev.UnitPrefix != production.UnitPrefix || dev.UnitPrefix != "ataniq-m2-" {
			t.Errorf("dev UnitPrefix = %q, release = %q, want both ataniq-m2-", dev.UnitPrefix, production.UnitPrefix)
		}
		if dev.UnitPrefix == dev.SlicePrefix || strings.HasPrefix(dev.UnitPrefix, dev.SlicePrefix) || strings.HasPrefix(dev.SlicePrefix, dev.UnitPrefix) {
			t.Errorf("dev UnitPrefix %q and SlicePrefix %q are equal or one is a prefix of the other", dev.UnitPrefix, dev.SlicePrefix)
		}
		if got := Current().UnitPrefix; got != dev.UnitPrefix {
			t.Errorf("Current().UnitPrefix = %q, want %q", got, dev.UnitPrefix)
		}
	})

	t.Run("DevSliceIsNoReleaseSlice", func(t *testing.T) {
		if dev.SlicePrefix == production.SlicePrefix {
			t.Fatalf("both layouts have the slice prefix %q", dev.SlicePrefix)
		}
		// After the release prefix the dev prefix goes on with "dev-", which
		// is not hex, so no dev slice reads as a release slice.
		for _, inst := range []string{strings.Repeat("0", 16), strings.Repeat("f", 16), "0123456789abcdef", "dddddddddddddddd", "deadbeefdeadbeef"} {
			ds, err := dev.Slice(inst)
			if err != nil {
				t.Fatal(err)
			}
			ps, err := production.Slice(inst)
			if err != nil {
				t.Fatal(err)
			}
			if ds == ps {
				t.Errorf("both layouts name the slice %q", ds)
			}
			if rest, ok := strings.CutPrefix(ds, production.SlicePrefix); ok {
				if _, err := production.Slice(strings.TrimSuffix(rest, ".slice")); err == nil {
					t.Errorf("the dev slice %q reads as a release slice", ds)
				}
			}
			if strings.HasPrefix(ps, dev.SlicePrefix) {
				t.Errorf("the release slice %q starts with the dev slice prefix %q", ps, dev.SlicePrefix)
			}
		}
	})

	t.Run("AuthorityHostRefused", func(t *testing.T) {
		_, emptyFS := root(t)
		if err := CheckHost(emptyFS, devExe); err != nil {
			t.Fatalf("an empty root: %v", err)
		}
		for _, name := range []string{"etc/authority-host", "opt/authority-host", "var/lib/authority-host"} {
			for _, kind := range []string{"folder", "file", "dangling"} {
				dir, fsys := root(t)
				full := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				var err error
				switch kind {
				case "folder":
					err = os.Mkdir(full, 0o755)
				case "file":
					err = os.WriteFile(full, nil, 0o644)
				case "dangling":
					err = os.Symlink(filepath.Join(dir, "nowhere"), full)
				}
				if err != nil {
					t.Fatal(err)
				}
				wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, name)
			}
		}
	})

	t.Run("ActivationRefused", func(t *testing.T) {
		for _, name := range []string{"etc/ataniq/managed-activation.json", "etc/ataniq/managed-activation.json.sig", "etc/ataniq/activation-signers"} {
			dir, fsys := root(t)
			put(t, dir, name, "x")
			wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, name)
		}
		// The folder alone, where the desk's file lives, is no marker.
		dir, fsys := root(t)
		put(t, dir, "etc/ataniq/desk.conf", "x")
		if err := CheckHost(fsys, devExe); err != nil {
			t.Errorf("etc/ataniq with desk.conf: %v", err)
		}
	})

	t.Run("LauncherInstanceRefused", func(t *testing.T) {
		dir, fsys := root(t)
		if err := os.MkdirAll(filepath.Join(dir, "etc/ataniq/launcher/instances"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := CheckHost(fsys, devExe); err != nil {
			t.Fatalf("the empty folder: %v", err)
		}
		put(t, dir, "etc/ataniq/launcher/instances/0123456789abcdef", "x")
		wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, "etc/ataniq/launcher/instances")
	})

	t.Run("UsrLibAtaniqRefused", func(t *testing.T) {
		dir, fsys := root(t)
		put(t, dir, "usr/lib/ataniq/ataniqd", "x")
		wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, "usr/lib/ataniq")

		dir, fsys = root(t)
		put(t, dir, "usr/lib/ataniq-devlaunch/ataniqd-devlaunch", "x")
		if err := CheckHost(fsys, devExe); err != nil {
			t.Errorf("a file under the dev folder: %v", err)
		}

		// Mode 0 does not stop root, so the row is left out for root.
		if os.Geteuid() != 0 {
			dir, fsys = root(t)
			lib := filepath.Join(dir, "usr/lib/ataniq")
			if err := os.MkdirAll(lib, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(lib, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(lib, 0o755) })
			r := wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, "usr/lib/ataniq")
			if r.Detail != "unreadable" {
				t.Errorf("detail = %q, want unreadable", r.Detail)
			}
		}
	})

	t.Run("RosterAnchorRefused", func(t *testing.T) {
		dir, fsys := root(t)
		put(t, dir, "etc/ataniq/roster-anchor", "x")
		wantRefusal(t, CheckHost(fsys, devExe), CodeProductionHost, "etc/ataniq/roster-anchor")
	})

	t.Run("RootWithoutLstatRefused", func(t *testing.T) {
		_, fsys := root(t)
		// A struct that embeds only the interface hides the root's Lstat.
		wantRefusal(t, CheckHost(struct{ fs.FS }{fsys}, devExe), CodeProductionHost, "root")
	})

	t.Run("OwnPathUnderUsrLibRefused", func(t *testing.T) {
		_, fsys := root(t)
		for _, exe := range []string{"/usr/lib/ataniq/ataniqd", "/usr/lib/ataniq/x/y", "/usr/lib/ataniq"} {
			wantRefusal(t, CheckHost(fsys, exe), CodeProductionHost, "usr/lib/ataniq")
		}
		if err := CheckHost(fsys, devExe); err != nil {
			t.Errorf("%s: %v", devExe, err)
		}
		for _, exe := range []string{"ataniqd-devlaunch", "", "/usr/lib/ataniq-devlaunch/../ataniq/ataniqd", "/usr/lib/ataniq-devlaunch//ataniqd-devlaunch", "/usr/lib/ataniq-devlaunch/"} {
			wantRefusal(t, CheckHost(fsys, exe), CodeProductionHost, "own-path")
		}
	})

	t.Run("ProductionPinRefused", func(t *testing.T) {
		const pins = "etc/ataniq-devlaunch/production-pins"
		a, b, c := fingerprint("a"), fingerprint("b"), fingerprint("c")

		dir, fsys := root(t)
		put(t, dir, pins, "# production keys\n\n"+a+"\n"+b+"\n")
		r := wantRefusal(t, CheckPins(fsys, []string{c, b}), CodeProductionHost, "production-pins")
		if r.Detail != b {
			t.Errorf("detail = %q, want the fingerprint %q", r.Detail, b)
		}
		if err := CheckPins(fsys, []string{c}); err != nil {
			t.Errorf("a key not in the file: %v", err)
		}
		if err := CheckPins(fsys, nil); err != nil {
			t.Errorf("no key: %v", err)
		}
		wantRefusal(t, CheckPins(fsys, []string{"SHA256:short"}), CodePinsInvalid, "")
		wantRefusal(t, CheckPins(fsys, []string{strings.TrimPrefix(c, "SHA256:")}), CodePinsInvalid, "")
		wantRefusal(t, CheckPins(fsys, []string{c + "="}), CodePinsInvalid, "")
		wantRefusal(t, CheckPins(fsys, []string{"SHA256:" + strings.Repeat("-", 43)}), CodePinsInvalid, "")

		_, absent := root(t)
		wantRefusal(t, CheckPins(absent, []string{c}), CodePinsMissing, "")

		for _, content := range []string{"", "# only a comment\n\n# and another\n"} {
			dir, fsys = root(t)
			put(t, dir, pins, content)
			wantRefusal(t, CheckPins(fsys, []string{c}), CodePinsMissing, "")
		}
		for _, line := range []string{"not a fingerprint", "SHA256:" + strings.Repeat("A", 42), a + " ", " " + a, "sha256:" + strings.TrimPrefix(a, "SHA256:")} {
			dir, fsys = root(t)
			put(t, dir, pins, a+"\n"+line+"\n")
			wantRefusal(t, CheckPins(fsys, []string{c}), CodePinsInvalid, "")
		}
	})

	t.Run("MachineMismatch", func(t *testing.T) {
		// The golden value was computed outside Go:
		//   printf 'ataniq.devlaunch.machine\0%s' 0123456789abcdef0123456789abcdef | sha256sum
		const id = "0123456789abcdef0123456789abcdef"
		const hash = "3f4632a710894b85c352626d765b0a67a98e7179372d765eb4296e43025385c1"
		for _, content := range []string{id, id + "\n"} {
			dir, fsys := root(t)
			put(t, dir, "etc/machine-id", content)
			got, err := MachineHash(fsys)
			if err != nil || got != hash {
				t.Errorf("MachineHash(%q) = %q, %v, want %s", content, got, err, hash)
			}
			if err := CheckMachine(fsys, hash); err != nil {
				t.Errorf("CheckMachine(%q): %v", content, err)
			}
			wantRefusal(t, CheckMachine(fsys, strings.Repeat("0", 64)), CodeMachineMismatch, "")
			wantRefusal(t, CheckMachine(fsys, strings.ToUpper(hash)), CodeMachineMismatch, "")
			wantRefusal(t, CheckMachine(fsys, hash[:63]), CodeMachineMismatch, "")
		}
		for _, content := range []string{strings.ToUpper(id), id[:31], id + "0", id + "\n\n", id + "\r\n", " " + id, "\n" + id, ""} {
			dir, fsys := root(t)
			put(t, dir, "etc/machine-id", content)
			if _, err := MachineHash(fsys); err == nil {
				t.Errorf("MachineHash(%q) accepted the file", content)
			}
			r := wantRefusal(t, CheckMachine(fsys, hash), CodeMachineMismatch, "")
			if strings.Contains(r.Error(), id) {
				t.Errorf("the error holds the raw identity: %v", r)
			}
		}
		_, absent := root(t)
		wantRefusal(t, CheckMachine(absent, hash), CodeMachineMismatch, "")

		// The bytes a caller read itself give the same answers, and no more
		// than MachineIDMaxBytes of them are accepted.
		if MachineIDMaxBytes != 33 {
			t.Errorf("MachineIDMaxBytes = %d", MachineIDMaxBytes)
		}
		for _, content := range []string{id, id + "\n"} {
			if got, err := MachineHashOf([]byte(content)); err != nil || got != hash {
				t.Errorf("MachineHashOf(%q) = %q, %v", content, got, err)
			}
			if err := CheckMachineBytes([]byte(content), hash); err != nil {
				t.Errorf("CheckMachineBytes(%q): %v", content, err)
			}
			wantRefusal(t, CheckMachineBytes([]byte(content), strings.Repeat("0", 64)), CodeMachineMismatch, "")
			wantRefusal(t, CheckMachineBytes([]byte(content), hash[:63]), CodeMachineMismatch, "")
		}
		for _, content := range []string{id + "\n" + strings.Repeat("0", 64), id + "0", id + "\n\n", ""} {
			if _, err := MachineHashOf([]byte(content)); err == nil {
				t.Errorf("MachineHashOf(%q) accepted the bytes", content)
			}
			wantRefusal(t, CheckMachineBytes([]byte(content), hash), CodeMachineMismatch, "")
		}
	})

	t.Run("RunsOnlyFromDevTrustRoot", func(t *testing.T) {
		for _, name := range []string{"ataniqd-devlaunch", "ataniq-home-devlaunch", "ataniq-launcher-devlaunch", "ataniq-holder-devlaunch", "ataniq-witness-devlaunch",
			"ataniq-render-devlaunch", "ataniq-render-witness-devlaunch"} {
			if err := CheckSelf("/usr/lib/ataniq-devlaunch/"+name, "run"); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		for _, exe := range []string{
			"/usr/lib/ataniq-devlaunch/ataniqd",
			"/usr/lib/ataniq-devlaunch/ataniq-probe",
			"/usr/lib/ataniq-devlaunch/ataniq-render",
			"/usr/lib/ataniq-devlaunch/ataniq-render-witness",
			"/usr/lib/ataniq/ataniq-render-devlaunch",
			"/tmp/x/ataniq-render-witness-devlaunch",
			"/usr/lib/ataniq-devlaunch/sub/ataniqd-devlaunch",
			"/usr/local/bin/ataniqd-devlaunch",
			"/tmp/x/ataniqd-devlaunch",
			"/usr/lib/ataniq/ataniqd-devlaunch",
			"/usr/lib/ataniq-devlaunch2/ataniqd-devlaunch",
			"/usr/lib/ataniq-devlaunch/../ataniq-devlaunch/ataniqd-devlaunch",
			"ataniqd-devlaunch",
			"",
		} {
			wantRefusal(t, CheckSelf(exe, "run"), CodeOutsideTrustRoot, "")
		}
	})

	t.Run("ReadOnlyCommandsExempt", func(t *testing.T) {
		for _, exe := range []string{"/usr/local/bin/ataniqd", "/tmp/x/ataniqd-devlaunch", devExe} {
			for _, cmd := range []string{"waiver-draft", "--version"} {
				if err := CheckSelf(exe, cmd); err != nil {
					t.Errorf("%s %s: %v", exe, cmd, err)
				}
			}
		}
		for _, cmd := range []string{"run", "waiver-check", "", "--Version", "--version ", "waiver-draft2"} {
			wantRefusal(t, CheckSelf("/tmp/x/ataniqd-devlaunch", cmd), CodeOutsideTrustRoot, "")
		}
		// The exemption is from the location rule only: the host check still applies.
		_, fsys := root(t)
		wantRefusal(t, CheckHost(fsys, "/usr/lib/ataniq/ataniqd"), CodeProductionHost, "")
	})

	t.Run("SunsetRefusesStarts", func(t *testing.T) {
		if err := CheckSunset(Sunset.Add(-time.Second)); err != nil {
			t.Errorf("one second before: %v", err)
		}
		for _, at := range []time.Time{Sunset, Sunset.Add(time.Second), Sunset.Add(24 * time.Hour * 400)} {
			wantRefusal(t, CheckSunset(at), CodeSunset, "")
		}
		// A time in another zone is compared as an instant.
		if err := CheckSunset(Sunset.Add(-time.Second).In(time.FixedZone("x", 7*3600))); err != nil {
			t.Errorf("one second before, in another zone: %v", err)
		}
	})
}

// TestDevLayoutNoEmptyField holds every field of the dev table set, but the
// two the dev record has no file for, so a new field cannot be left empty.
func TestDevLayoutNoEmptyField(t *testing.T) {
	for name, v := range stringFields(dev) {
		if v == "" && name != "RecordSigPath" && name != "RecordSignersPath" {
			t.Errorf("dev field %s is empty", name)
		}
	}
}
