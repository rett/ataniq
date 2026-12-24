//go:build linux

package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// These tests know one account only, the one that runs them. That a second
// account reads through the group needs root and a host, and is not shown
// here.

// readersMode is the mode of a folder that a group may read.
const readersMode = os.ModeSetgid | 0o750

// setMode sets the mode of a file or folder and checks that it was kept.
func setMode(t *testing.T, p string, mode fs.FileMode) {
	t.Helper()
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	if got := modeOf(t, p); got != mode {
		t.Fatalf("%s has the mode %v after a chmod to %v: the test needs it", p, got, mode)
	}
}

// modeOf returns the permission bits and the setgid bit of a file or folder.
func modeOf(t *testing.T, p string) fs.FileMode {
	t.Helper()
	fi, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode() &^ fs.ModeType
}

// isEmpty fails the test when the folder holds anything.
func isEmpty(t *testing.T, what, dir string) {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(es) != 0 {
		t.Errorf("%s: %s holds %v", what, dir, es)
	}
}

// newReadersWorld is a world whose state root is prepared for readers, as root
// prepares it.
func newReadersWorld(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	setMode(t, w.state, readersMode)
	return w
}

// TestInitReaders: init --readers makes the mirrors folder and the mirror
// readable by the group, and refuses a state root that root did not prepare
// for it before anything is made. Without the flag the modes are as before.
func TestInitReaders(t *testing.T) {
	t.Run("the modes", func(t *testing.T) {
		w := newReadersWorld(t)
		out := w.mustOK(w.sub("init", "--readers"))
		if !strings.Contains(out, "\nReaders: ") {
			t.Errorf("the output does not name the readers:\n%s", out)
		}
		for _, p := range []string{filepath.Dir(w.mirrorPath()), w.mirrorPath(), filepath.Join(w.mirrorPath(), "objects")} {
			if got := modeOf(t, p); got != readersMode {
				t.Errorf("%s has the mode %v, want %v", p, got, readersMode)
			}
		}
		// A second project goes into the folder that is there.
		w.mustOK(w.run("init", "--state", w.state, "--project", "second", "--readers"))
	})
	t.Run("without the flag", func(t *testing.T) {
		for _, mode := range []fs.FileMode{0o700, readersMode} {
			w := newWorld(t)
			setMode(t, w.state, mode)
			out := w.mustOK(w.sub("init"))
			if strings.Contains(out, "\nReaders: ") {
				t.Errorf("the output names readers:\n%s", out)
			}
			if got := modeOf(t, filepath.Dir(w.mirrorPath())); got != 0o700 {
				t.Errorf("state root %v: the mirrors folder has the mode %v, want 0700", mode, got)
			}
			if got := modeOf(t, w.mirrorPath()); got.Perm() != 0o700 {
				t.Errorf("state root %v: the mirror has the mode %v, want 0700", mode, got)
			}
		}
	})
	t.Run("a state root that is not prepared", func(t *testing.T) {
		for _, tc := range []struct {
			mode   fs.FileMode
			reason string
		}{
			{0o700, "setgid"},
			{0o750, "setgid"},
			{os.ModeSetgid | 0o755, "others"},
			{os.ModeSetgid | 0o751, "others"},
			{os.ModeSetgid | 0o770, "writable"},
		} {
			w := newWorld(t)
			setMode(t, w.state, tc.mode)
			code, out, errb := w.sub("init", "--readers")
			if code != exitUsage || out != "" || !strings.Contains(errb, tc.reason) {
				t.Errorf("mode %v: exit %d, want %d and %q\n%s\n%s", tc.mode, code, exitUsage, tc.reason, out, errb)
			}
			isEmpty(t, tc.mode.String(), w.state)
		}
	})
	t.Run("a mirrors folder of another mode", func(t *testing.T) {
		w := newReadersWorld(t)
		mirrors := filepath.Dir(w.mirrorPath())
		if err := os.Mkdir(mirrors, 0o700); err != nil {
			t.Fatal(err)
		}
		setMode(t, mirrors, 0o700)
		code, out, errb := w.sub("init", "--readers")
		if code == exitOK || out != "" || !strings.Contains(errb, "setgid") {
			t.Errorf("exit %d\n%s\n%s", code, out, errb)
		}
		if got := modeOf(t, mirrors); got != 0o700 {
			t.Errorf("init changed the mode of the folder to %v", got)
		}
		isEmpty(t, "a refused mirrors folder", mirrors)
	})
	t.Run("a mirror that was not made leaves no folder", func(t *testing.T) {
		w := newReadersWorld(t)
		w.git.Path = "/bin/false"
		if code, _, errb := w.sub("init", "--readers"); code == exitOK {
			t.Fatalf("init passed without a git: %s", errb)
		}
		isEmpty(t, "after a failed init", w.state)
	})
}
