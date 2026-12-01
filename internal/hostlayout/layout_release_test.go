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
			DaemonExe:          "ataniqd",
			HomeExe:            "ataniq-home",
			LauncherExe:        "ataniq-launcher",
			HolderExe:          "ataniq-holder",
			WitnessExe:         "ataniq-witness",
			ProbeExe:           "ataniq-probe",
			HookExe:            "ataniq-hook",
			DeskExe:            "ataniq-desk",
			DaemonUser:         "ataniqd",
			HomeUser:           "ataniq-home",
			WitnessUser:        "ataniq-witness",
			HolderUserPrefix:   "ataniq-h",
			WorkloadUserPrefix: "ataniq-w",
			DeskUser:           "ataniq-desk-owner",
			HomeGateGroup:      "ataniq-homegate",
			LaunchGroup:        "ataniq-launch",
			DeskGroup:          "ataniq-desk",
			UnitPrefix:         "ataniq-m2-",
			SlicePrefix:        "ataniq-",
			WitnessUnit:        "ataniq-witness.service",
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
			for _, suffix := range []string{"Exe", "User", "UserPrefix", "Group", "UnitPrefix", "SlicePrefix", "WitnessUnit"} {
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
