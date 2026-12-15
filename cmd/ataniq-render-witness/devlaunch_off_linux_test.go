//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The release build has no dev start: no mark line, and a host with every
// production marker, which is where a release runs, is not read.
func TestNoDevStartInRelease(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"etc/authority-host", "usr/lib/ataniq", "etc/ataniq"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "usr/lib/ataniq/ataniq-render-witness"), nil, 0o755); err != nil {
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
