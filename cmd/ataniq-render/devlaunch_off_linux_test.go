//go:build linux && !ataniq_devlaunch

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The release build has no stand-in switch: a file of that name in the
// configuration folder, even one that says "on", is never read, and the
// broker keeps the transport that sends nothing while no key is on file.
func TestReleaseHasNoStandInSwitch(t *testing.T) {
	l := layoutIn(t)
	h := goodHost(t, l)
	startWitness(t, l, h)
	if err := os.WriteFile(filepath.Join(l.ConfigDir, "render-standin"), []byte("on\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := start(t, h, l, options{})
	b.serving(t)
	if code := b.stop(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, b.stderr.String())
	}
	if out := b.stderr.String(); !strings.Contains(out, "no provider key is on file") || strings.Contains(out, "stand-in") {
		t.Fatalf("the release build read the stand-in switch:\n%s", out)
	}
}
