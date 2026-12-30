//go:build !ataniq_devlaunch

package hostlayout

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/unitid"
)

// literalsOf returns the string literals of a Go file.
func literalsOf(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return true
	})
	return out
}

// sourceFiles returns the non-test Go files of the package, with whether each
// is built only with the dev launch tag.
func sourceFiles(t *testing.T) map[string]bool {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		devOnly := false
		for _, l := range headerLines(string(src)) {
			if strings.HasPrefix(l, "//go:build") && strings.Contains(l, "ataniq_devlaunch") && !strings.Contains(l, "!ataniq_devlaunch") {
				devOnly = true
			}
		}
		out[name] = devOnly
	}
	return out
}

// belowPath reports whether p is dir or lies below it, by path component.
func belowPath(p, dir string) bool {
	return p == dir || strings.HasPrefix(p, dir+"/")
}

func TestLayout(t *testing.T) {
	t.Run("ReleaseGolden", func(t *testing.T) {
		want := Layout{
			LibDir:             "/usr/lib/ataniq",
			ConfigDir:          "/etc/ataniq",
			ManagedConfig:      "/etc/ataniq/managed.json",
			RecordPath:         "/etc/ataniq/managed-activation.json",
			RecordSigPath:      "/etc/ataniq/managed-activation.json.sig",
			RecordSignersPath:  "/etc/ataniq/activation-signers",
			ProductionPinsPath: "",
			SeatPins:           "/etc/ataniq/seat-pins",
			Desks:              "/etc/ataniq/desks",
			RosterAnchor:       "/etc/ataniq/roster-anchor",
			Ceilings:           "/etc/ataniq/ceilings",
			RosterDeny:         "/etc/ataniq/roster-deny",
			LauncherDigests:    "/etc/ataniq/launcher/digests",
			LauncherInstances:  "/etc/ataniq/launcher/instances",
			LauncherProjects:   "/etc/ataniq/launcher/projects",
			LauncherState:      "/var/lib/ataniq-launcher",
			LauncherRun:        "/run/ataniq-launcher",
			LauncherSock:       "/run/ataniq-launcher-sock",
			HomeGate:           "/run/ataniq-home",
			InstanceRun:        "/run/ataniq",
			DeskState:          "/var/lib/ataniq-desk",
			WitnessGuard:       "/var/lib/authority-host",
			RecordingsDir:      "/var/lib/ataniq-recordings",
			RecordingSwitchDir: "/etc/ataniq/recording",

			RenderStateDir:             "/var/lib/ataniq-render",
			RenderSocketDir:            "/run/ataniq-render",
			RenderOperatorSocketDir:    "/run/ataniq-render-operator",
			RenderWitnessStateDir:      "/var/lib/ataniq-render-witness",
			RenderWitnessSocketDir:     "/run/ataniq-render-witness",
			RenderAnchorRelaySocketDir: "/run/ataniq-render-anchor-relay",
			RenderSignersPath:          "/etc/ataniq/render-signers",
			RenderPacksDir:             "/etc/ataniq/render-packs",
			RenderGatePeersPath:        "/etc/ataniq/render-gate-peers",
			RenderAnchorPinsPath:       "/etc/ataniq/render-anchor-pins",

			SandboxInputs: "/etc/ataniq/sandbox-inputs",
			AgentsDir:     "/usr/lib/ataniq-agents",
			DaemonExe:     "ataniqd",
			HomeExe:       "ataniq-home",
			LauncherExe:   "ataniq-launcher",
			HolderExe:     "ataniq-holder",
			WitnessExe:    "ataniq-witness",

			RenderExe:        "ataniq-render",
			RenderWitnessExe: "ataniq-render-witness",

			ProbeExe:    "ataniq-probe",
			HookExe:     "ataniq-hook",
			DeskExe:     "ataniq-desk",
			DaemonUser:  "ataniqd",
			HomeUser:    "ataniq-home",
			WitnessUser: "ataniq-witness",

			RenderUser:            "ataniq-render",
			RenderWitnessUser:     "ataniq-render-witness",
			RenderAnchorRelayUser: "ataniq-render-anchor-relay",
			RenderEgressUser:      "ataniq-render-egress",

			HolderUserPrefix:   "ataniq-h",
			WorkloadUserPrefix: "ataniq-w",
			DeskUser:           "ataniq-desk-owner",
			HomeGateGroup:      "ataniq-homegate",
			LaunchGroup:        "ataniq-launch",
			DeskGroup:          "ataniq-desk",
			RenderGateGroup:    "ataniq-render-gate",
			UnitPrefix:         "ataniq-m2-",
			SlicePrefix:        "ataniq-",
			WitnessUnit:        "ataniq-witness.service",
			DaemonUnit:         "ataniqd.service",
			HomeUnit:           "ataniq-home.service",
			LauncherUnit:       "ataniq-launcher.service",
			LauncherSocket:     "ataniq-launcher.socket",

			RenderUnit:               "ataniq-render.service",
			RenderSocketUnit:         "ataniq-render.socket",
			RenderOperatorSocketUnit: "ataniq-render-operator.socket",
			RenderWitnessUnit:        "ataniq-render-witness.service",
			RenderAnchorRelayUnit:    "ataniq-render-anchor-relay.service",
			RenderEgressUnit:         "ataniq-render-egress.service",
			RenderEgressSocketUnit:   "ataniq-render-egress.socket",
			RenderWitnessSocketUnit:  "ataniq-render-witness.socket",
		}
		if got := Current(); got != want {
			t.Errorf("Current() = %+v, want %+v", got, want)
		}
		if Mode != "release" {
			t.Errorf("Mode = %q, want release", Mode)
		}
		if s := StartLine(); s != "" {
			t.Errorf("StartLine() = %q, want empty", s)
		}

		// Every field that is not an executable, account, group or unit name
		// is a path.
		isName := func(name string) bool {
			for _, suffix := range []string{"Exe", "User", "UserPrefix", "Group", "UnitPrefix", "SlicePrefix", "Unit", "Socket"} {
				if strings.HasSuffix(name, suffix) {
					return true
				}
			}
			return false
		}
		for name, v := range stringFields(Current()) {
			if v == "" && name != "ProductionPinsPath" {
				t.Errorf("field %s is empty", name)
			}
			if v != "" && !isName(name) && (!path.IsAbs(v) || path.Clean(v) != v) {
				t.Errorf("path field %s = %q is not absolute and clean", name, v)
			}
		}

		l := Current()
		if got, err := l.HolderUser(7); err != nil || got != "ataniq-h07" {
			t.Errorf("HolderUser(7) = %q, %v", got, err)
		}
		if got, err := l.WorkloadUser(99); err != nil || got != "ataniq-w99" {
			t.Errorf("WorkloadUser(99) = %q, %v", got, err)
		}
		for _, n := range []int{0, 100, -1} {
			if _, err := l.HolderUser(n); !errors.Is(err, ErrInvalid) {
				t.Errorf("HolderUser(%d) err = %v, want ErrInvalid", n, err)
			}
			if _, err := l.WorkloadUser(n); !errors.Is(err, ErrInvalid) {
				t.Errorf("WorkloadUser(%d) err = %v, want ErrInvalid", n, err)
			}
		}
		if got, err := l.Slice("0123456789abcdef"); err != nil || got != "ataniq-0123456789abcdef.slice" {
			t.Errorf("Slice = %q, %v", got, err)
		}
		for _, bad := range []string{"", "0123456789ABCDEF", "0123456789abcde", "0123456789abcdef0", "0123456789abcdeg", "0123456789abcde\n"} {
			if _, err := l.Slice(bad); !errors.Is(err, ErrInvalid) {
				t.Errorf("Slice(%q) err = %v, want ErrInvalid", bad, err)
			}
		}
	})

	t.Run("ServiceUnitsNotOneUse", func(t *testing.T) {
		l := Current()
		units := unitFields(l)
		for name, v := range units {
			if _, _, err := unitid.ParseName(v); err == nil {
				t.Errorf("%s %q parses as a one-use unit name", name, v)
			}
		}
		slice, err := l.Slice("0123456789abcdef")
		if err != nil {
			t.Fatal(err)
		}
		devPrefix := devUnitPrefix(t)
		for name, v := range units {
			if v == slice || (name != "WitnessUnit" && v == l.WitnessUnit) {
				t.Errorf("%s %q equals the slice or the witness unit", name, v)
			}
			if strings.HasPrefix(v, l.UnitPrefix) || strings.HasPrefix(v, devPrefix) {
				t.Errorf("%s %q starts with a one-use unit prefix (%q or %q)", name, v, l.UnitPrefix, devPrefix)
			}
		}
	})

	t.Run("SandboxInputsUnderConfigDir", func(t *testing.T) {
		l := Current()
		// The helper tells a folder from a longer name by path component.
		if !belowPath("/usr/lib/ataniq/x", "/usr/lib/ataniq") || belowPath("/usr/lib/ataniq-agents", "/usr/lib/ataniq") {
			t.Fatal("belowPath does not compare by path component")
		}
		if l.SandboxInputs == l.ConfigDir || !belowPath(l.SandboxInputs, l.ConfigDir) {
			t.Errorf("SandboxInputs %q is not below ConfigDir %q", l.SandboxInputs, l.ConfigDir)
		}
		for name, v := range stringFields(l) {
			if name == "SandboxInputs" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if belowPath(v, l.SandboxInputs) || belowPath(l.SandboxInputs, v) {
				t.Errorf("SandboxInputs %q and %s %q are equal or one is below the other", l.SandboxInputs, name, v)
			}
		}
	})

	// The packs carry the hosts a job may reach and the pricing rules: the
	// folder is root's configuration, never in a folder the broker's account
	// writes, and no other folder of the layout lies in it.
	t.Run("RenderPacksInConfigDir", func(t *testing.T) {
		l := Current()
		if l.RenderPacksDir == l.ConfigDir || !belowPath(l.RenderPacksDir, l.ConfigDir) {
			t.Errorf("RenderPacksDir %q is not below ConfigDir %q", l.RenderPacksDir, l.ConfigDir)
		}
		for name, v := range stringFields(l) {
			if name == "RenderPacksDir" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if belowPath(v, l.RenderPacksDir) || belowPath(l.RenderPacksDir, v) {
				t.Errorf("RenderPacksDir %q and %s %q are equal or one is below the other", l.RenderPacksDir, name, v)
			}
		}
	})

	// The gate peers decide who reaches the broker's gate: the file is
	// root's configuration in ConfigDir, never in or above a folder of the
	// layout, and no other name of the layout lies in it.
	t.Run("RenderGatePeersInConfigDir", func(t *testing.T) {
		l := Current()
		if l.RenderGatePeersPath == l.ConfigDir || !belowPath(l.RenderGatePeersPath, l.ConfigDir) {
			t.Errorf("RenderGatePeersPath %q is not below ConfigDir %q", l.RenderGatePeersPath, l.ConfigDir)
		}
		for name, v := range stringFields(l) {
			if name == "RenderGatePeersPath" || name == "ConfigDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if belowPath(v, l.RenderGatePeersPath) || belowPath(l.RenderGatePeersPath, v) {
				t.Errorf("RenderGatePeersPath %q and %s %q are equal or one is below the other", l.RenderGatePeersPath, name, v)
			}
		}
	})

	t.Run("AgentsDirNotUnderLibDir", func(t *testing.T) {
		l := Current()
		if !belowPath("/usr/lib/ataniq/x", "/usr/lib/ataniq") || belowPath("/usr/lib/ataniq-agents", "/usr/lib/ataniq") {
			t.Fatal("belowPath does not compare by path component")
		}
		if belowPath(l.AgentsDir, l.LibDir) || belowPath(l.LibDir, l.AgentsDir) {
			t.Errorf("AgentsDir %q and LibDir %q are equal or one is below the other", l.AgentsDir, l.LibDir)
		}
		for name, v := range stringFields(l) {
			if name == "AgentsDir" || !strings.HasPrefix(v, "/") {
				continue
			}
			if belowPath(v, l.AgentsDir) || belowPath(l.AgentsDir, v) {
				t.Errorf("AgentsDir %q and %s %q are equal or one is below the other", l.AgentsDir, name, v)
			}
		}
	})

	t.Run("NoDevPathInRelease", func(t *testing.T) {
		for name, v := range stringFields(Current()) {
			if strings.Contains(v, "devlaunch") || strings.Contains(v, "ataniq-dev") || strings.HasSuffix(v, "-dev") {
				t.Errorf("release field %s = %q names the dev launch layout", name, v)
			}
		}
		var checked int
		for name, devOnly := range sourceFiles(t) {
			if devOnly || name == "residue.go" {
				continue
			}
			checked++
			for _, lit := range literalsOf(t, name) {
				if strings.Contains(lit, "devlaunch") || strings.Contains(lit, "-dev") {
					t.Errorf("%s holds the string literal %q", name, lit)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})

	t.Run("DevResidueOnlyInResidueFile", func(t *testing.T) {
		lits := literalsOf(t, "residue.go")
		if len(lits) != 1 || lits[0] != DevResidue() {
			t.Fatalf("residue.go string literals = %q, want exactly %q", lits, DevResidue())
		}
		var checked int
		for name, devOnly := range sourceFiles(t) {
			if devOnly || name == "residue.go" {
				continue
			}
			checked++
			for _, lit := range literalsOf(t, name) {
				if strings.Contains(lit, DevResidue()) {
					t.Errorf("%s holds the dev residue folder in the string literal %q", name, lit)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})

	t.Run("NoMarkInRelease", func(t *testing.T) {
		mark := "ATANIQ-DEVLAUNCH" + "-BUILD-v1"
		var checked int
		for name := range sourceFiles(t) {
			if name == "layout_devlaunch.go" {
				continue
			}
			checked++
			for _, lit := range literalsOf(t, name) {
				if strings.Contains(lit, mark) {
					t.Errorf("%s holds the build mark in a string literal", name)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})
}

// devUnitPrefix reads the dev column's UnitPrefix from layout_devlaunch.go by
// go/parser: the dev column is not built without its tag.
func devUnitPrefix(t *testing.T) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "layout_devlaunch.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got string
	ast.Inspect(f, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "dev" || len(vs.Values) != 1 {
			return true
		}
		lit, ok := vs.Values[0].(*ast.CompositeLit)
		if !ok {
			return true
		}
		for _, e := range lit.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			val, ok2 := kv.Value.(*ast.BasicLit)
			if ok && ok2 && key.Name == "UnitPrefix" && val.Kind == token.STRING {
				if got, err = strconv.Unquote(val.Value); err != nil {
					t.Fatal(err)
				}
			}
		}
		return false
	})
	if got == "" {
		t.Fatal("layout_devlaunch.go has no dev UnitPrefix")
	}
	return got
}
