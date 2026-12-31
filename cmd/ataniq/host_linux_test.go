package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWhereTheProgramsAre(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(p string) string {
		t.Helper()
		p = filepath.Join(base, p)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	put("usr/bin/ataniq")
	put("usr/lib/ataniq/" + probeProgram) // of another installation
	bin := filepath.Join(base, "usr/bin")
	if got, err := programOf(bin, probeProgram); err == nil {
		t.Errorf("found %s", got)
	}
	for _, p := range []string{"usr/libexec/ataniq-local/", "usr/bin/"} {
		want := put(p + probeProgram)
		if got, err := programOf(bin, probeProgram); err != nil || got != want {
			t.Errorf("found %q (%v), want %s", got, err, want)
		}
	}
}
