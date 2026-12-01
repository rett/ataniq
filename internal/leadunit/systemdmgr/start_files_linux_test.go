package systemdmgr

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"ataniq/internal/leadunit"
)

// textPipe returns the read end of a pipe that holds text, the write end
// already closed: what a tool reads from it is the text and then the end.
func textPipe(t *testing.T, text string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	if _, err := w.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

// scriptTools makes a folder with a busctl and a systemctl that are shell
// scripts the test wrote, and returns a system-scope runner over it. busctl
// runs busctlBody, systemctl runs systemctlBody. No real tool is involved. The
// bodies use only builtins: the runner's environment has no PATH.
func scriptTools(t *testing.T, busctlBody, systemctlBody string) *ExecRunner {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{toolBusctl: busctlBody, toolSystemctl: systemctlBody} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	r, err := newExecRunner([]string{dir}, SystemScope())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestStartFiles(t *testing.T) {
	ctx := context.Background()

	t.Run("PlainRunnerRefused", func(t *testing.T) {
		f := newBoundFix(t)
		inner := &fakeRunner{}
		m := newScopedManager(SystemScope(), plainRunner{inner}, newFakeKernel(), 0)
		for _, s := range []leadunit.Spec{f.leadHolder, f.leadWorkload, f.coordHolder, f.coordWorkload} {
			st, err := m.Start(ctx, s)
			if !errors.Is(err, leadunit.ErrUnavailable) || !errors.Is(err, ErrNotLaunched) {
				t.Errorf("%s: %v", s.Unit, err)
			}
			if st.Unit != "" {
				t.Errorf("a state: %+v", st)
			}
		}
		if n := len(inner.recorded()) + len(inner.fileCalls()); n != 0 {
			t.Fatalf("%d calls on a runner that cannot hand descriptors", n)
		}
	})

	t.Run("ExecRunnerHandsDescriptors", func(t *testing.T) {
		// Each of the descriptors 3, 4 and 5 is a pipe with its own text.
		r := scriptTools(t, `read -r a <&3; read -r b <&4; read -r c <&5; printf '%s|%s|%s' "$a" "$b" "$c"`, `exit 9`)
		out, err := r.RunFiles(ctx, []string{toolBusctl, "--system", "call"},
			[]*os.File{textPipe(t, "one\n"), textPipe(t, "two\n"), textPipe(t, "three\n")})
		if err != nil || out != "one|two|three" {
			t.Fatalf("%q %v", out, err)
		}

		// One file given twice is at both numbers: both are the same open
		// file, so the second read finds the first line taken.
		r = scriptTools(t, `read -r a <&3; read -r b <&4; printf '%s|%s' "$a" "$b"`, `exit 9`)
		same := textPipe(t, "x\ny\n")
		out, err = r.RunFiles(ctx, []string{toolBusctl, "--system"}, []*os.File{same, same})
		if err != nil || out != "x|y" {
			t.Fatalf("one file, two numbers: %q %v", out, err)
		}

		// Run hands none: the same tool sees no descriptor 3.
		r = scriptTools(t, `if [ -e /proc/self/fd/3 ]; then echo open; else echo none; fi`, `exit 9`)
		out, err = r.Run(ctx, []string{toolBusctl, "--system"})
		if err != nil || out != "none\n" {
			t.Fatalf("Run: %q %v", out, err)
		}
	})

	t.Run("SystemctlTakesNoFiles", func(t *testing.T) {
		marker := filepath.Join(t.TempDir(), "ran")
		r := scriptTools(t, `echo run > `+marker+`.busctl`, `echo run > `+marker+`.systemctl`)
		file := textPipe(t, "x\n")
		for name, c := range map[string]struct {
			argv  []string
			files []*os.File
		}{
			"files for systemctl":     {[]string{toolSystemctl, "--system", "show"}, []*os.File{file}},
			"nil file for systemctl":  {[]string{toolSystemctl, "--system", "show"}, []*os.File{nil}},
			"nil file for busctl":     {[]string{toolBusctl, "--system", "call"}, []*os.File{nil}},
			"nil among files, busctl": {[]string{toolBusctl, "--system", "call"}, []*os.File{file, nil, file}},
		} {
			out, err := r.RunFiles(ctx, c.argv, c.files)
			if !errors.Is(err, ErrNotLaunched) || out != "" {
				t.Errorf("%s: %q %v", name, out, err)
			}
		}
		for _, m := range []string{".busctl", ".systemctl"} {
			if _, err := os.Stat(marker + m); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the tool ran (%s): %v", m, err)
			}
		}
		// A control that proves the marker shows a run: no files, systemctl.
		if _, err := r.RunFiles(ctx, []string{toolSystemctl, "--system", "show"}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(marker + ".systemctl"); err != nil {
			t.Fatalf("the control did not run: %v", err)
		}
	})
}
