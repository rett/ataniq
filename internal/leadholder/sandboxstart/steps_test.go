//go:build linux && ataniq_canary

package sandboxstart

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// harnessSteps reads the step names of the qualification harness from its
// source, as text: this package may not import it. The names are the string
// constants of its const block, in the order the file declares them, which is
// the order the harness runs them.
func harnessSteps(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../../../qualification/leadsandbox/internal/harness/steps.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`(?m)^\s+Step[A-Za-z]+\s+=\s+"([a-z][a-z-]*)"\s*$`)
	var names []string
	for _, m := range re.FindAllStringSubmatch(string(data), -1) {
		names = append(names, m[1])
	}
	if len(names) < 20 {
		t.Fatalf("read only %d step names from the harness source: %v", len(names), names)
	}
	return names
}

// TestStepNamesAreTheHarnessNames compares the steps of the sequence with the
// harness's: every name is a harness name, in the harness's order, but the one
// holder-only step, hook-port, which is not a harness name, sits exactly between
// resolv-conf and resolve-sources, and the harness steps this package does not
// have are the four the package comment names. It fails when the harness gains a
// step named hook-port (the step would no longer be holder-only) and on any other
// name the harness does not have.
func TestStepNamesAreTheHarnessNames(t *testing.T) {
	const holderOnly = "hook-port"
	harness := harnessSteps(t)
	at := map[string]int{}
	for i, n := range harness {
		at[n] = i
	}
	if _, ok := at[holderOnly]; ok {
		t.Errorf("the harness has a step %q: it is no longer holder-only", holderOnly)
	}
	mine := StepNames()
	last := -1
	var only []string
	for i, n := range mine {
		hi, ok := at[n]
		if !ok {
			if n != holderOnly {
				t.Errorf("step %q is not a step of the harness", n)
				continue
			}
			only = append(only, n)
			if i == 0 || i+1 >= len(mine) || mine[i-1] != StepResolv || mine[i+1] != StepResolve {
				t.Errorf("the holder-only step %q is not between %s and %s: %v", n, StepResolv, StepResolve, mine)
			}
			continue
		}
		if hi <= last {
			t.Errorf("step %q is out of the harness's order (position %d after %d)", n, hi, last)
		}
		last = hi
	}
	if len(only) != 1 {
		t.Errorf("the holder-only steps are %v, want exactly %q", only, holderOnly)
	}
	have := map[string]bool{}
	for _, n := range mine {
		have[n] = true
	}
	var missing []string
	for _, n := range harness {
		if !have[n] {
			missing = append(missing, n)
		}
	}
	want := "attempt-folder,planted-bind-paths,wait-exit,write-evidence"
	if strings.Join(missing, ",") != want {
		t.Errorf("the harness steps with no counterpart are %v, want %s", missing, want)
	}
}

// TestStepConstantsAreInOrder checks the exported constants are the list.
func TestStepConstantsAreInOrder(t *testing.T) {
	want := []string{
		StepValidate, StepVersions, StepOwnClone, StepPrepare, StepCheck, StepResolv, StepHookPort, StepResolve,
		StepChannel, StepCanary, StepBuild, StepVerify, StepSpec, StepRecheck, StepBindSources, StepLaunch,
		StepReadReport, StepOutside, StepStop, StepTrailing, StepCleanup,
	}
	got := StepNames()
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("StepNames = %v, want %v", got, want)
	}
	seen := map[string]bool{}
	for _, n := range got {
		if seen[n] {
			t.Errorf("step %q is listed twice", n)
		}
		seen[n] = true
	}
}
