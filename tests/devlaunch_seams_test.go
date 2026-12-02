package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestDevLaunchHolderSeamsAssignedOnlyByTheTaggedFile holds the release
// build's safety: the holder's two seams, managedRelease and proofOpensStart,
// stay nil unless the dev-tagged file assigns them. A non-test file of
// cmd/ataniq-holder that assigns either (in a function, an init or a
// declaration with a value) and is not that file is a failure.
func TestDevLaunchHolderSeamsAssignedOnlyByTheTaggedFile(t *testing.T) {
	assign := regexp.MustCompile(`(?m)^\s*(?:[\w.]+\s*,\s*)*(managedRelease|proofOpensStart)\s*(?:,\s*[\w.]+\s*)*(:?=|\+=)`)
	decl := regexp.MustCompile(`(?m)^var\s+(managedRelease|proofOpensStart)\s+[^=\n]*=`)
	files, err := filepath.Glob("../cmd/ataniq-holder/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no holder files found: %v", err)
	}
	var assigners []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if assign.Match(b) || decl.Match(b) {
			assigners = append(assigners, f)
			first := strings.SplitN(string(b), "\n", 2)[0]
			if filepath.Base(f) != "devlaunch_linux.go" || first != "//go:build linux && ataniq_devlaunch" {
				t.Errorf("%s assigns a release seam but is not the dev-tagged file devlaunch_linux.go", f)
			}
		}
	}
	if len(assigners) != 1 {
		t.Errorf("the seams are assigned in %q, want exactly devlaunch_linux.go", assigners)
	}
}
