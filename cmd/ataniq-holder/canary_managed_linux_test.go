//go:build linux && ataniq_canary

package main

import (
	"path/filepath"
	"testing"
)

// A build with the ataniq_canary tag never runs managed: it refuses --managed
// before it reads anything, with the one line, whatever else the line holds and
// whatever the tree is.
func TestTaggedHolderRefusesManaged(t *testing.T) {
	if managedBuild {
		t.Fatal("managedBuild is true in a build with the ataniq_canary tag")
	}
	h := newMHost(t)
	dir := h.launchDir(testInst16, testStem)
	missing := filepath.Join(h.root, "no", "such", "folder")
	cases := map[string][]string{
		"the launchers line":                  {managedFlag, launchDirFlag, dir},
		"a launch folder that does not exist": {managedFlag, launchDirFlag, missing},
		"a relative folder":                   {managedFlag, launchDirFlag, "relative"},
		"--managed alone":                     {managedFlag},
		"--managed=true":                      {"--managed=true"},
		"-managed":                            {"-managed"},
		"with --canary":                       {managedFlag, "--canary", launchDirFlag, dir},
		"with a full canary line": {
			managedFlag, "--canary", "--inject", "--sandbox-inputs", "/x/inputs", "--expected-mode", "plan", "--record-dir", "/x/record",
			"--role", "throwaway-a/lead", "--epoch", "1", "--launch-intent", "i", "--runtime", "r", "--runtime-version", "1", "--profile-digest", "d",
			"--tree", "/x/t", "--state-dir", "/x/s", "--runtime-dir", "/x/r", "--role-lock", "/x/l", "--daemon-lock", "/x/d", "--cols", "80", "--rows", "24",
			"--", "/bin/true",
		},
		"with --scratch and an agent": {"--scratch", managedFlag, "--", "/bin/true"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			h := newMHost(t)
			h.refusedWith(codeManagedTag, args...)
			if h.actCalls != 0 {
				t.Errorf("the activation record was read %d times", h.actCalls)
			}
			if got := h.stderr(); got != tagRefusal {
				t.Errorf("stderr %q, want %q", got, tagRefusal)
			}
		})
	}
	// A temp tree with no files at all gives the same answer: nothing of it is read.
	h = newMHost(t)
	h.refusedWith(codeManagedTag, managedFlag, launchDirFlag, dir)
	if got := h.stderr(); got != tagRefusal {
		t.Errorf("stderr %q, want %q", got, tagRefusal)
	}
	// A whole valid launch gives the same answer, and reads nothing of it.
	f := newMFix(t)
	f.refusedWith(codeManagedTag, f.lineArgs()...)
	if got := f.stderr(); got != tagRefusal || f.actCalls != 0 {
		t.Errorf("stderr %q after %d reads of the activation record, want %q after none", got, f.actCalls, tagRefusal)
	}
}
