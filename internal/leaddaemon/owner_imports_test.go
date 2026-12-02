package leaddaemon

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// ownerFirstLine returns the first line of a file.
func ownerFirstLine(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(string(data), "\n")
	return first
}

// TestOwnerFilesCarryTheirConstraint: a file of the owner channel starts with
// the tagged constraint (the tests of both tags together name the canary tag
// as well), and a release counterpart with the untagged one. Every file of the
// package that names the owner channel in its name is one of the two.
func TestOwnerFilesCarryTheirConstraint(t *testing.T) {
	files, err := filepath.Glob("owner_*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no owner files: %v", err)
	}
	for _, name := range files {
		first := ownerFirstLine(t, name)
		switch {
		case strings.HasSuffix(name, "_imports_test.go"):
			// This file: both builds.
		case strings.HasPrefix(name, "owner_off_"):
			if first != "//go:build linux && !ataniq_ownerchannel" {
				t.Errorf("%s starts with %q", name, first)
			}
		case strings.HasPrefix(name, "owner_canary_"):
			if first != "//go:build linux && ataniq_ownerchannel && ataniq_canary" {
				t.Errorf("%s starts with %q", name, first)
			}
		default:
			if first != "//go:build linux && ataniq_ownerchannel" {
				t.Errorf("%s starts with %q", name, first)
			}
		}
	}
}

// TestNoUntaggedFileOfTheDaemonReachesTheOwnerChannel: a file of the package
// that does not need the tag imports nothing under internal/approval, so a
// build without the tag does not depend on the service, the journal or the
// stand-in for the door through the daemon. (The import guard of this package
// reads every file, and the tag guard in tests/ reads the build.)
//
// The one exception is the scratch leads' chat (chat_*_linux.go and its
// tests, behind the canary tag): it takes the wire's types of seat.chat from
// ownerwire, and nothing else of internal/approval (see chatImportsAllowed).
//
// The other is the managed control gate (controlgate*_linux.go and its
// tests) and the root admin service beside it (admin_*_linux.go and its
// tests), which carry no tag on purpose (N6 6.1 item 5), the dev launch
// build's one request on that socket (devlaunch_request_linux.go and
// devlaunch_off_request_linux.go, with their tests), and the managed
// daemon's composition that wires them (managed_*_linux.go and its tests),
// which have the same exception: they may import the
// packages of controlGateImportsAllowed, their tests also those of
// controlGateTestImportsAllowed, and nothing else of
// internal/approval, so they never reach the service, the journal, the host
// adapter or the stand-in for the door; the tag guard's check 7 holds the
// same of the build.
func TestNoUntaggedFileOfTheDaemonReachesTheOwnerChannel(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		first := ownerFirstLine(t, name)
		if strings.Contains(first, "ataniq_ownerchannel") && !strings.Contains(first, "!ataniq_ownerchannel") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if chatFile(name) && p == modulePath+"/internal/approval/ownerwire" {
				continue
			}
			if controlGateFile(name) && controlGateImportAllowed(name, strings.TrimPrefix(p, modulePath+"/")) {
				continue
			}
			if strings.HasPrefix(p, modulePath+"/internal/approval") {
				t.Errorf("%s, which is built without the tag, imports %s", name, p)
			}
		}
	}
}

// controlGateImportsAllowed are the packages under internal/approval that a
// file of the managed control gate may import: the gate's handler, the
// wire, the seat's authentication and list of keys, the verifier, the card
// and the record words.
var controlGateImportsAllowed = map[string]bool{
	"internal/approval/gatehost":    true,
	"internal/approval/ownerwire":   true,
	"internal/approval/seatauth":    true,
	"internal/approval/seatkeys":    true,
	"internal/approval/credkind":    true,
	"internal/approval/controlcard": true,
	"internal/approval/record":      true,
}

// controlGateTestImportsAllowed are the packages under internal/approval
// that only a test file of the managed control gate may import besides: the
// software passkey.
var controlGateTestImportsAllowed = map[string]bool{
	"internal/approval/webauthntest": true,
}

// controlGateFile reports whether a file of the package has the control
// gate's exception: the gate, the admin service, the dev request and the
// managed composition.
func controlGateFile(name string) bool {
	for _, prefix := range []string{"controlgate", "admin_", "devlaunch_request", "devlaunch_off_request", "managed_"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// controlGateImportAllowed reports whether the control gate's file name may
// import the package pkg (a path under the module).
func controlGateImportAllowed(name, pkg string) bool {
	return controlGateImportsAllowed[pkg] || (strings.HasSuffix(name, "_test.go") && controlGateTestImportsAllowed[pkg])
}

// TestControlGateTestOnlyImports: the software passkey is allowed in the
// control gate's tests and in none of its other files.
func TestControlGateTestOnlyImports(t *testing.T) {
	for _, c := range []struct {
		name, pkg string
		want      bool
	}{
		{"controlgate_linux.go", "internal/approval/webauthntest", false},
		{"controlgate_decide_linux.go", "internal/approval/webauthntest", false},
		{"controlgate_e2e_linux_test.go", "internal/approval/webauthntest", true},
		{"controlgate_linux.go", "internal/approval/seatauth", true},
		{"controlgate_linux_test.go", "internal/approval/ownerchannel", false},
		{"managed_starter_linux.go", "internal/approval/controlcard", true},
		{"managed_linux_test.go", "internal/approval/webauthntest", true},
		{"managed_linux.go", "internal/approval/webauthntest", false},
	} {
		if got := controlGateImportAllowed(c.name, c.pkg); got != c.want {
			t.Errorf("%s importing %s: allowed %v, want %v", c.name, c.pkg, got, c.want)
		}
	}
}

// TestManagedFilesOnlyControlGateImports: the managed composition's files
// have the control gate's exception and no more. A managed_ file that imports
// a package of internal/approval outside the gate's list is still refused,
// whatever it is named.
func TestManagedFilesOnlyControlGateImports(t *testing.T) {
	for _, c := range []struct {
		name, pkg string
		want      bool
	}{
		{"managed_linux.go", "internal/approval/seatkeys", true},
		{"managed_linux.go", "internal/approval/seatauth", true},
		{"managed_starter_linux.go", "internal/approval/controlcard", true},
		{"managed_linux.go", "internal/approval/ownerchannel", false},
		{"managed_linux.go", "internal/approval/ownerjournal", false},
		{"managed_linux.go", "internal/approval/hostadapter", false},
		{"managed_homeport_linux.go", "internal/approval/seatapp", false},
		{"managed_linux_test.go", "internal/approval/ownerjournal", false},
	} {
		allowed := controlGateFile(c.name) && controlGateImportAllowed(c.name, c.pkg)
		if allowed != c.want {
			t.Errorf("%s importing %s: allowed %v, want %v", c.name, c.pkg, allowed, c.want)
		}
	}
	for _, name := range []string{"managed_linux.go", "managed_viewrelay_linux.go", "controlgate_linux.go", "admin_linux.go",
		"devlaunch_request_linux.go", "devlaunch_off_request_linux_test.go"} {
		if !controlGateFile(name) {
			t.Errorf("%s has no exception", name)
		}
	}
	for _, name := range []string{"owner_linux.go", "lead_ext_linux.go", "daemon_linux.go", "seatgate_linux.go", "devlaunch_pk4_linux.go"} {
		if controlGateFile(name) {
			t.Errorf("%s has the control gate's exception", name)
		}
	}
}
