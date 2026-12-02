//go:build linux && ataniq_devlaunch

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

// acceptsOwnTag reports whether the launcher of the build accepts its own
// executable when the word (buildRefusal's) names its build: the dev tag and the
// mark are a dev launcher's own.
func acceptsOwnTag(word string) bool { return word == "ataniq_devlaunch" || word == "mark" }

// devExe is the dev launcher's own path, a string no test opens.
func devExe() string {
	l := hostlayout.Current()
	return path.Join(l.LibDir, l.LauncherExe)
}

// asDev makes the command believe it is the executable exe and runs as uid, until
// the test ends. It forbids what the start check and the dev command must not
// reach: the own executable's descriptor and the record.
func asDev(t *testing.T, exe string, uid int) {
	t.Helper()
	oldExe, oldEuid, oldOpen, oldOwn, oldPrint := devOwnExe, geteuid, openSelf, ownCheck, printUses
	devOwnExe = func() (string, error) { return exe, nil }
	geteuid = func() int { return uid }
	t.Cleanup(func() { devOwnExe, geteuid, openSelf, ownCheck, printUses = oldExe, oldEuid, oldOpen, oldOwn, oldPrint })
}

// plantMarker makes the file p below root.
func plantMarker(t *testing.T, root, p string) {
	t.Helper()
	full := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWaiverUses(t *testing.T) {
	// `devlaunch uses` is root's: another user is refused before the record is
	// read, and root's call reaches the printer with the host root and the
	// layout, and nothing else.
	t.Run("RootOnlyPrint", func(t *testing.T) {
		root := t.TempDir()
		line := hostlayout.StartLine() + "\n"
		calls := 0
		asDev(t, devExe(), 1000)
		printUses = func(string, hostlayout.Layout, io.Writer) error { calls++; return nil }
		var out, errb bytes.Buffer
		if code := entry(root, []string{"devlaunch", "uses"}, &out, &errb); code != 1 {
			t.Errorf("as a user: exit %d", code)
		}
		if calls != 0 || out.Len() != 0 || errb.String() != line+"ataniq-launcher: this command is for root\n" {
			t.Errorf("as a user: %d calls, stdout %q stderr %q", calls, out.String(), errb.String())
		}
		geteuid = func() int { return 0 }
		var gotRoot string
		var gotLayout hostlayout.Layout
		printUses = func(r string, l hostlayout.Layout, w io.Writer) error {
			calls++
			gotRoot, gotLayout = r, l
			_, err := io.WriteString(w, "a line of the record\n")
			return err
		}
		out.Reset()
		errb.Reset()
		if code := entry(root, []string{"devlaunch", "uses"}, &out, &errb); code != 0 {
			t.Errorf("as root: exit %d", code)
		}
		if calls != 1 || gotRoot != root || gotLayout != hostlayout.Current() || out.String() != "a line of the record\n" || errb.String() != line {
			t.Errorf("as root: %d calls, root %q, stdout %q stderr %q", calls, gotRoot, out.String(), errb.String())
		}
		printUses = func(string, hostlayout.Layout, io.Writer) error { return errors.New("the record is not whole") }
		out.Reset()
		errb.Reset()
		if code := entry(root, []string{"devlaunch", "uses"}, &out, &errb); code != 1 || errb.String() != line+"ataniq-launcher: the record is not whole\n" {
			t.Errorf("an error: exit %d, stderr %q", code, errb.String())
		}
	})

	// Any other devlaunch command is a usage error, after the start line; and
	// every other usage error is still the release's, after the start line.
	t.Run("DevCommandUsage", func(t *testing.T) {
		root := t.TempDir()
		asDev(t, devExe(), 0)
		printUses = func(string, hostlayout.Layout, io.Writer) error {
			t.Error("the record was read for a usage error")
			return nil
		}
		line := hostlayout.StartLine() + "\n"
		for _, args := range [][]string{{"devlaunch"}, {"devlaunch", "uses", "x"}, {"devlaunch", "list"}} {
			var out, errb bytes.Buffer
			if code := entry(root, args, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != line+"usage: ataniq-launcher devlaunch uses\n" {
				t.Errorf("%v: exit %d, stdout %q stderr %q", args, code, out.String(), errb.String())
			}
		}
		for name, args := range usageCases {
			var out, errb bytes.Buffer
			if code := entry(root, args, &out, &errb); code != 2 || out.Len() != 0 || errb.String() != line+usageGolden {
				t.Errorf("%s: exit %d, stdout %q stderr %q", name, code, out.String(), errb.String())
			}
		}
	})
}

func TestDevStartRefusesProductionHost(t *testing.T) {
	// A production marker refuses every command first: the start line and the
	// refusal are the whole output, and the user, the own executable's
	// descriptor and the record are never reached.
	t.Run("MarkerBeforeAnyRead", func(t *testing.T) {
		root := t.TempDir()
		plantMarker(t, root, "etc/authority-host")
		line := hostlayout.StartLine() + "\n"
		for _, uid := range []int{0, 1000} {
			for _, args := range [][]string{{"serve"}, {"settle", "--instance", "0123456789abcdef"}, {"devlaunch", "uses"}, {"frobnicate"}} {
				asDev(t, devExe(), uid)
				reached := ""
				geteuid = func() int { reached = "geteuid"; return uid }
				openSelf = func() (*os.File, error) { reached = "openSelf"; return nil, os.ErrNotExist }
				ownCheck = func() (string, error) { reached = "ownCheck"; return "", nil }
				printUses = func(string, hostlayout.Layout, io.Writer) error { reached = "printUses"; return nil }
				var out, errb bytes.Buffer
				if code := entry(root, args, &out, &errb); code != 1 {
					t.Errorf("uid %d %v: exit %d", uid, args, code)
				}
				if want := line + "hostlayout: refused: production-host: etc/authority-host: present\n"; out.Len() != 0 || errb.String() != want {
					t.Errorf("uid %d %v: stdout %q stderr %q", uid, args, out.String(), errb.String())
				}
				if reached != "" {
					t.Errorf("uid %d %v: reached %s", uid, args, reached)
				}
			}
		}
	})

	// The executable's own place: outside the dev folder, in it with the name
	// of another executable, and under the production folder.
	t.Run("OutsideDevFolder", func(t *testing.T) {
		l := hostlayout.Current()
		for name, c := range map[string]struct{ exe, refusal string }{
			"another folder":         {path.Join("/opt", l.LauncherExe), "outside-dev-trust-root: own-path: the executable is not a dev executable in " + l.LibDir},
			"another name":           {path.Join(l.LibDir, "other"), "outside-dev-trust-root: own-path: the executable is not a dev executable in " + l.LibDir},
			"another dev executable": {path.Join(l.LibDir, l.HolderExe), "outside-dev-trust-root: own-path: not the launcher executable"},
			"not absolute":           {l.LauncherExe, "outside-dev-trust-root: own-path: not absolute and clean"},
			"the production folder":  {"/usr/lib/ataniq/ataniq-launcher", "production-host: usr/lib/ataniq: the executable lies under the production folder"},
		} {
			asDev(t, c.exe, 0)
			ownCheck = func() (string, error) { t.Errorf("%s: the own executable was checked", name); return "", nil }
			var out, errb bytes.Buffer
			if code := entry(t.TempDir(), []string{"serve"}, &out, &errb); code != 1 {
				t.Errorf("%s: exit %d", name, code)
			}
			if want := hostlayout.StartLine() + "\nhostlayout: refused: " + c.refusal + "\n"; out.Len() != 0 || errb.String() != want {
				t.Errorf("%s: stdout %q stderr %q, want %q", name, out.String(), errb.String(), want)
			}
		}
	})

	// A clean host and the dev path go on: the start line is on both streams of
	// serve, and the own executable is the next thing read.
	t.Run("CleanHostProceeds", func(t *testing.T) {
		asDev(t, devExe(), 0)
		opens := 0
		openSelf = func() (*os.File, error) { opens++; return nil, errors.New("no such file") }
		ownCheck = checkOwn
		var out, errb bytes.Buffer
		if code := entry(t.TempDir(), []string{"serve"}, &out, &errb); code != 1 {
			t.Errorf("exit %d", code)
		}
		line := hostlayout.StartLine() + "\n"
		if want := line + "ataniq-launcher: own executable: no such file\n"; errb.String() != want || out.String() != line || opens != 1 {
			t.Errorf("stdout %q stderr %q, %d opens", out.String(), errb.String(), opens)
		}
		if strings.Count(errb.String(), "refused") != 0 {
			t.Error("a clean host was refused")
		}
	})
}
