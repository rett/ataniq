//go:build linux

package main

import (
	"bytes"
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/unitid"
)

// The tests of the start mode. In-process cases call runManagedStart with fake
// deps whose calls are logged: "nothing was asked" is the log, "nothing was
// started" the fake's count, "nothing was sent" end of file with zero bytes at
// the test's accepted end, or a non-blocking accept that finds nothing. The
// executed cases run the test binary as the probe in a fake managed mode
// (modeManaged): the cgroup, the own user and the listener's cgroup come from
// a settings file the test names, the listener's user is read from the kernel,
// the dial and the launcher are real, and RunWorkload is a stand-in that
// records what it got, writes one byte on the connection and launches the
// vector the test named. Every socket is a unix stream socket made with
// golang.org/x/sys/unix under t.TempDir() and bound or dialed through a
// descriptor of its folder, so the length of the temporary folder never
// matters. Nothing here sleeps to prove that something did not happen.

const (
	// testInputs is a command line's path of root's file: below a rule root of
	// the tests, where a test stages one.
	testInputs = "/etc/sandbox-inputs/sample/lead.json"
)

// sampleTuple is a lead's launch of test bytes.
func sampleTuple() unitid.Tuple {
	return unitid.Tuple{
		Authority: strings.Repeat("a1", 32), Incarnation: strings.Repeat("b2", 16), Role: "sample/lead",
		Launch: unitid.Launch{Epoch: 3, Intent: strings.Repeat("c3", 16)},
	}
}

func sampleStem(t *testing.T) string {
	t.Helper()
	stem, err := sandboxstart.StemOf(sampleTuple())
	must(t, err)
	return stem
}

// tripwire is deps whose every function fails the test when it is called: a
// command line that is refused asks nothing of the world.
func tripwire(t *testing.T) managedDeps {
	trip := func(name string) { t.Errorf("the deps were asked: %s", name) }
	return managedDeps{
		setNotDumpable: func() error { trip("setNotDumpable"); return nil },
		closeAbove2:    func() error { trip("closeAbove2"); return nil },
		readCgroup:     func() (string, error) { trip("readCgroup"); return "", nil },
		readProcs:      func(string) (string, error) { trip("readProcs"); return "", nil },
		pid:            func() int { trip("pid"); return 0 },
		ids:            func() (uint32, uint32) { trip("ids"); return 0, 0 },
		identities: func() (assert.FileIdentity, assert.FileIdentity, error) {
			trip("identities")
			return assert.FileIdentity{}, assert.FileIdentity{}, nil
		},
		dial: func(dialRequest, peerFunc) (dialed, error) { trip("dial"); return dialed{}, nil },
		peer: func(int) (peerFacts, error) { trip("peer"); return peerFacts{}, nil },
		host: func() sandboxstart.WorkloadHost { trip("host"); return nil },
		runWorkload: func(context.Context, sandboxstart.WorkloadConfig) sandboxstart.WorkloadResult {
			trip("runWorkload")
			return sandboxstart.WorkloadResult{}
		},
	}
}

// ---- UsageRefused ----

func TestProbeManagedStart(t *testing.T) {
	t.Run("UsageRefused", func(t *testing.T) {
		hook := "/r/i/hook/" + sampleStem(t)
		in := "/etc/x/sandbox-inputs/p/lead.json"
		ok := func(opts ...string) []string { return append([]string{optManagedStart}, opts...) }
		good := ok(optHookDir, hook, optInputs, in)
		if _, err := parseManagedStart(good); err != nil {
			t.Fatalf("the sample command line is refused: %v", err)
		}
		for _, c := range []struct {
			name string
			args []string
		}{
			{"no option", ok()},
			{"hook folder missing", ok(optInputs, in)},
			{"inputs missing", ok(optHookDir, hook)},
			{"hook folder twice", ok(optHookDir, hook, optHookDir, hook, optInputs, in)},
			{"inputs twice", ok(optHookDir, hook, optInputs, in, optInputs, in)},
			{"value missing at the end", ok(optInputs, in, optHookDir)},
			{"value missing before an option", ok(optHookDir, optInputs, in)},
			{"value starts with two hyphens", ok(optHookDir, "--x", optInputs, in)},
			{"two hyphens", ok(optHookDir, hook, optInputs, in, "--")},
			{"two hyphens first", ok("--", optHookDir, hook, optInputs, in)},
			{"positional", ok(optHookDir, hook, optInputs, in, "extra")},
			{"positional first", ok("extra", optHookDir, hook, optInputs, in)},
			{"unknown option", ok(optHookDir, hook, optInputs, in, "--other", "x")},
			{"the prepare mode word after the mode word", ok(optManagedPrepare, optHookDir, hook, optInputs, in)},
			{"the start mode word twice", ok(optManagedStart, optHookDir, hook, optInputs, in)},
			{"hook folder relative", ok(optHookDir, "r/hook/x", optInputs, in)},
			{"hook folder is the root", ok(optHookDir, "/", optInputs, in)},
			{"hook folder has dot-dot", ok(optHookDir, "/a/../b", optInputs, in)},
			{"hook folder ends in a slash", ok(optHookDir, hook+"/", optInputs, in)},
			{"hook folder has a double slash", ok(optHookDir, "/a//b", optInputs, in)},
			{"inputs relative", ok(optHookDir, hook, optInputs, "etc/x/p/lead.json")},
			{"inputs is the root", ok(optHookDir, hook, optInputs, "/")},
			{"inputs has dot-dot", ok(optHookDir, hook, optInputs, "/a/../b/lead.json")},
			{"inputs ends in a slash", ok(optHookDir, hook, optInputs, in+"/")},
			{"inputs has a double slash", ok(optHookDir, hook, optInputs, "/a//b/lead.json")},
			{"inputs has no folder", ok(optHookDir, hook, optInputs, "/x/lead.json")},
			{"inputs is not a json file", ok(optHookDir, hook, optInputs, "/x/p/lead")},
			{"inputs has no name before .json", ok(optHookDir, hook, optInputs, "/x/p/.json")},
			{"inputs ends in another suffix", ok(optHookDir, hook, optInputs, "/x/p/lead.txt")},
			{"no mode word", []string{optHookDir, hook, optInputs, in}},
			{"no arguments", nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				var buf bytes.Buffer
				code := runManagedStart(c.args, &buf, tripwire(t))
				if code != exitSetup {
					t.Errorf("exit %d, want %d", code, exitSetup)
				}
				oneLine(t, buf.String())
				if !strings.HasPrefix(buf.String(), "ataniq-probe: usage: managed-start: ") {
					t.Errorf("stderr %q", buf.String())
				}
			})
		}
		t.Run("a mode word that is not first is not a mode", func(t *testing.T) {
			var buf bytes.Buffer
			code := execute([]string{"probe", "--spec", "/x/spec.json", "--report-fd", "3", optManagedStart, "--", "/bin/true"}, &buf)
			if code != exitSetup || !strings.HasPrefix(buf.String(), "ataniq-probe: usage: unknown option") {
				t.Errorf("exit %d, stderr %q", code, buf.String())
			}
		})
	})

	// ---- FlagSetMatchesTheLaunchersCommandLine ----

	t.Run("FlagSetMatchesTheLaunchersCommandLine", func(t *testing.T) {
		raw, err := os.ReadFile("../../internal/launcher/testdata/workload-argv.golden")
		must(t, err)
		if bytes.Contains(raw, []byte("\r")) || !bytes.HasSuffix(raw, []byte("\n")) {
			t.Fatal("the golden has a CR or no final LF")
		}
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if len(lines) != 6 {
			t.Fatalf("the golden has %d lines, want 6", len(lines))
		}
		for i, want := range []string{optManagedStart, optHookDir, optInputs} {
			if got := lines[[]int{1, 2, 4}[i]]; got != want {
				t.Errorf("line %d is %q, want %q", []int{2, 3, 5}[i], got, want)
			}
		}
		stem := sampleStem(t)
		probe, hook := "/usr/lib/x/ataniq-probe", "/r/i/hook/"+stem
		subst := strings.NewReplacer("@PROBE@", probe, "@HOOKDIR@", hook, "@SANDBOX_INPUTS@", "/etc/x/sandbox-inputs", "@ROLE@", "p/lead")
		vec := strings.Split(subst.Replace(strings.TrimSuffix(string(raw), "\n")), "\n")
		if vec[0] != probe {
			t.Fatalf("the first line is %q, want the probe", vec[0])
		}
		a, err := parseManagedStart(vec[1:])
		if err != nil {
			t.Fatalf("the launcher's command line is refused: %v", err)
		}
		if a.HookDir != hook || a.Inputs != "/etc/x/sandbox-inputs/p/lead.json" {
			t.Errorf("paths %+v", a)
		}
		if _, err := sandboxstart.LaunchFolderOf(a.HookDir); err != nil {
			t.Errorf("the hook folder fails the stem check: %v", err)
		}
		// Without one of the three lines the parser refuses; with the two
		// options swapped it accepts.
		for _, drop := range []int{1, 2, 4} {
			cut := slices.Delete(slices.Clone(vec[1:]), drop-1, drop)
			if _, err := parseManagedStart(cut); err == nil {
				t.Errorf("accepted without line %d", drop+1)
			}
		}
		swapped := []string{vec[1], vec[4], vec[5], vec[2], vec[3]}
		if got, err := parseManagedStart(swapped); err != nil || got != a {
			t.Errorf("swapped options: %+v, %v", got, err)
		}
	})
}
