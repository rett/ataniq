//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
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

// The release build has no dev start: no mark line, and a host with every
// production marker, which is where a release runs, is not read.
func TestNoDevStartInRelease(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"etc/authority-host", "usr/lib/ataniq", "etc/ataniq"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/lib/ataniq/ataniq-render"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	if code := entry(t.Context(), root, []string{"help"}, &diag); code != 2 || diag.String() != usage+"\n" {
		t.Fatalf("exit %d, journal %q", code, diag.String())
	}
	missing := filepath.Join(t.TempDir(), "absent", "root")
	for _, args := range [][]string{nil, {"help"}, {"serve"}} {
		diag.Reset()
		if err := devStart(missing, args, &diag); err != nil || diag.Len() != 0 {
			t.Fatalf("%v: %v, %q", args, err, diag.String())
		}
	}
}
