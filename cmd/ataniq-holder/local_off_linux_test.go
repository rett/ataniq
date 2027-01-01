//go:build linux && (ataniq_canary || ataniq_devlaunch)

package main

import (
	"strings"
	"testing"
)

// A build with a tag refuses every line that carries --local, in plain words.
func TestTaggedBuildRefusesLocal(t *testing.T) {
	for _, args := range [][]string{
		{"--local", "demo", "--epoch", "1", "--launch-intent", strings.Repeat("a", 32), "--cols", "80", "--rows", "24"},
		{"--local=demo"},
		{"--scratch", "-local", "demo"},
	} {
		r := newRig(t)
		if code := r.runNow(args); code != exitRefuse {
			t.Errorf("%v: exit %d, want %d", args, code, exitRefuse)
		}
		if want := "ataniq-holder: refused: this is a test build of Ataniq, and only the release build starts an agent with --local\n"; r.errbuf.String() != want {
			t.Errorf("%v: stderr %q", args, r.errbuf.String())
		}
		nothingStarted(t, r)
	}
	if strings.Contains(helpText(), "--local") {
		t.Error("the help names a mode that this build does not have")
	}
}
