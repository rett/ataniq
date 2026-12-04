//go:build linux

package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/leadholder/sandboxstart"
	"ataniq/internal/leadsandbox/startwire"
	"ataniq/internal/managedprovision"
	"ataniq/internal/unitid"
)

// The tests of the prepare mode run it in this process with the fake deps of
// the start mode's rig (mdRig), whose call log shows what was asked, or with
// the real sequence's half behind it over a staged tree under t.TempDir(). The
// test binary never runs it as a program, and nothing here starts a process.

// runPrepare runs the prepare mode on args and returns the status, standard
// error and what was written to standard output (nothing is expected).
func (r *mdRig) runPrepare(args []string) (code int, stderr, stdout string) {
	r.t.Helper()
	pr, pw, err := os.Pipe()
	must(r.t, err)
	saved := os.Stdout
	os.Stdout = pw
	var buf bytes.Buffer
	code = runManagedPrepare(args, &buf, r.d)
	os.Stdout = saved
	pw.Close()
	var out bytes.Buffer
	_, err = out.ReadFrom(pr)
	pr.Close()
	must(r.t, err)
	return code, buf.String(), out.String()
}

// newPrepRig is the rig of the start mode, run from a session scope as root's
// printed step is, as a user other than root.
func newPrepRig(t *testing.T) *mdRig {
	t.Helper()
	r := newMDRig(t, false)
	r.cgroup = "0::/user.slice/user-1000.slice/session-1.scope\n"
	return r
}

// prepareArgs is a valid command line of the prepare mode.
func prepareArgs() []string { return []string{optManagedPrepare, optInputs, testInputs} }

// okPrepare is a PrepareWorkspace that succeeds, and counts its calls.
func (r *mdRig) okPrepare() {
	r.d.prepare = func(sandboxstart.PrepareConfig) (string, error) {
		r.log("prepare")
		return "", nil
	}
}

// prepareLine is the one line of a success.
const prepareLine = "ataniq-probe: managed-prepare: done: the folders and mount points are made and checked; the stamp is root's\n"

// listing names every entry below dir with its mode.
func listing(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	must(t, filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		out = append(out, p+" "+info.Mode().String())
		return nil
	}))
	return out
}

func TestProbeManagedPrepare(t *testing.T) {
	t.Run("UsageRefused", func(t *testing.T) {
		in := "/etc/x/sandbox-inputs/p/lead.json"
		hook := "/r/i/hook/" + sampleStem(t)
		if _, err := parseManagedPrepare([]string{optManagedPrepare, optInputs, in}); err != nil {
			t.Fatalf("the sample command line is refused: %v", err)
		}
		for _, c := range []struct {
			name string
			args []string
		}{
			{"no option", []string{optManagedPrepare}},
			{"inputs missing its value", []string{optManagedPrepare, optInputs}},
			{"inputs twice", []string{optManagedPrepare, optInputs, in, optInputs, in}},
			{"a value that starts with two hyphens", []string{optManagedPrepare, optInputs, "--x"}},
			{"the hook folder given", []string{optManagedPrepare, optHookDir, hook, optInputs, in}},
			{"the hook folder given after", []string{optManagedPrepare, optInputs, in, optHookDir, hook}},
			{"a positional", []string{optManagedPrepare, optInputs, in, "extra"}},
			{"two hyphens", []string{optManagedPrepare, optInputs, in, "--"}},
			{"an unknown option", []string{optManagedPrepare, optInputs, in, "--other"}},
			{"the start mode word after the mode word", []string{optManagedPrepare, optManagedStart, optInputs, in}},
			{"inputs relative", []string{optManagedPrepare, optInputs, "etc/x/p/lead.json"}},
			{"inputs unclean", []string{optManagedPrepare, optInputs, "/etc/x/../p/lead.json"}},
			{"inputs with a trailing slash", []string{optManagedPrepare, optInputs, in + "/"}},
			{"inputs the root", []string{optManagedPrepare, optInputs, "/"}},
			{"inputs without a folder", []string{optManagedPrepare, optInputs, "/p/lead.json"}},
			{"inputs not a json file", []string{optManagedPrepare, optInputs, "/etc/x/p/lead"}},
			{"inputs without a name before .json", []string{optManagedPrepare, optInputs, "/etc/x/p/.json"}},
			{"no mode word", []string{optInputs, in}},
			{"no arguments", nil},
		} {
			t.Run(c.name, func(t *testing.T) {
				r := newPrepRig(t)
				code, line, out := r.runPrepare(c.args)
				if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: usage: managed-prepare: ") {
					t.Errorf("exit %d, stderr %q", code, line)
				}
				oneLine(t, line)
				if out != "" {
					t.Errorf("standard output %q", out)
				}
				if log := r.callList(); len(log) != 0 {
					t.Errorf("the deps were asked: %v", log)
				}
			})
		}
	})

	t.Run("FlagSetMatchesTheGolden", func(t *testing.T) {
		raw, err := os.ReadFile("../../internal/managedprovision/testdata/prepare-argv.golden")
		must(t, err)
		if bytes.Contains(raw, []byte("\r")) || !bytes.HasSuffix(raw, []byte("\n")) {
			t.Fatal("the golden has a CR or no final LF")
		}
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		if len(lines) != 4 {
			t.Fatalf("the golden has %d lines, want 4", len(lines))
		}
		const probe, in = "/usr/lib/x/ataniq-probe", "/etc/x/sandbox-inputs/p/lead.json"
		vec := strings.Split(strings.NewReplacer("@PROBE@", probe, "@INPUTS@", in).Replace(strings.TrimSuffix(string(raw), "\n")), "\n")
		want, err := managedprovision.PrepareArgv(probe, in)
		must(t, err)
		if !slices.Equal(vec, want) {
			t.Errorf("the golden gives %q, PrepareArgv %q", vec, want)
		}
		a, err := parseManagedPrepare(vec[1:])
		if err != nil || a.Inputs != in {
			t.Errorf("the vector is refused or misread: %+v %v", a, err)
		}
		if lines[1] != optManagedPrepare || lines[2] != optInputs {
			t.Errorf("lines 2 and 3 are %q and %q", lines[1], lines[2])
		}
		if optManagedPrepare != managedprovision.PrepareFlag || optInputs != managedprovision.InputsFlag {
			t.Errorf("the probe's flags %q %q are not the provision's %q %q", optManagedPrepare, optInputs, managedprovision.PrepareFlag, managedprovision.InputsFlag)
		}
	})

	t.Run("StampedWorkspaceRefused", func(t *testing.T) {
		run := func(t *testing.T, stamp bool) (*mdRig, int, string, string, []string, []string) {
			r := newPrepRig(t)
			r.uid = r.owner // the workspace is the caller's own
			r.stageInputs("etc/sandbox-inputs/sample", stamp)
			r.self = exeIdentity(t)
			versions := 0
			r.d.host = func() sandboxstart.WorkloadHost {
				return &countHost{WorkloadHost: sandboxstart.NewWorkloadHost(), n: &versions}
			}
			r.d.prepare = func(cfg sandboxstart.PrepareConfig) (string, error) {
				r.log("prepare")
				return sandboxstart.PrepareWorkspace(cfg)
			}
			ws := filepath.Join(r.base, "ws")
			before := listing(t, ws)
			code, line, out := r.runPrepare(prepareArgs())
			if versions != 0 {
				t.Errorf("a tool version was asked %d times", versions)
			}
			if out != "" {
				t.Errorf("standard output %q", out)
			}
			return r, code, line, out, before, listing(t, ws)
		}
		t.Run("Stamped", func(t *testing.T) {
			_, code, line, _, before, after := run(t, true)
			if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: managed-prepare: "+startwire.CodeInputsRefused+": ") {
				t.Errorf("exit %d, stderr %q", code, line)
			}
			oneLine(t, line)
			if !slices.Equal(before, after) {
				t.Errorf("the workspace changed:\n%v\n%v", before, after)
			}
		})
		t.Run("NotStamped", func(t *testing.T) {
			r, code, line, _, _, _ := run(t, false)
			// It got past P4; the golden's tools are not the rule owner's.
			if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: managed-prepare: "+startwire.CodeToolRefused+": ") {
				t.Errorf("exit %d, stderr %q", code, line)
			}
			oneLine(t, line)
			if slices.Contains(r.callList(), "start") {
				t.Error("a process was started")
			}
		})
	})

	t.Run("InsideAOneUseUnitRefused", func(t *testing.T) {
		tup := sampleTuple()
		holder, err := tup.UnitName(unitid.Holder)
		must(t, err)
		workload, err := tup.UnitName(unitid.Workload)
		must(t, err)
		for _, leaf := range []string{workload, holder} {
			t.Run(leaf, func(t *testing.T) {
				r := newPrepRig(t)
				r.okPrepare()
				r.cgroup = "0::/system.slice/" + leaf + "\n"
				code, line, _ := r.runPrepare(prepareArgs())
				if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: managed-prepare: check-failed: ") {
					t.Errorf("exit %d, stderr %q", code, line)
				}
				if slices.Contains(r.callList(), "prepare") {
					t.Error("PrepareWorkspace was called")
				}
			})
		}
		for _, leaf := range []string{"user@1000.service", "session-1.scope", "ataniq-dev-daemon.service", "x-holder.service"} {
			t.Run(leaf, func(t *testing.T) {
				r := newPrepRig(t)
				r.okPrepare()
				r.cgroup = "0::/user.slice/" + leaf + "\n"
				code, line, _ := r.runPrepare(prepareArgs())
				if code != 0 || line != prepareLine {
					t.Errorf("exit %d, stderr %q", code, line)
				}
			})
		}
		t.Run("AgreesWithUnitidParseName", func(t *testing.T) {
			hex := strings.TrimPrefix(strings.TrimSuffix(holder, "-holder.service"), "ataniq-m2-")
			for _, name := range []string{
				holder, workload,
				"ataniq-m2-" + hex + "-holder.service.bak", "ataniq-m2-" + hex + "-workload.service.service",
				"ataniq-m2-" + hex[:31] + "-holder.service", "ataniq-m2-" + hex + "0-holder.service",
				"ataniq-m2-" + strings.ToUpper(hex) + "-holder.service", "ataniq-m1-" + hex + "-holder.service",
				"ataniq-m2-" + hex + "-other.service", "ataniq-m2-" + hex + "-holder-holder.service",
				"ataniq-m2-" + hex + "-holder@1.service", "ataniq-m2-" + hex + "holder.service",
				"ataniq-m2-" + hex + "-holder.scope", "-holder.service", "-workload.service", "x-holder.service",
				"ataniq-m2--holder.service", "ataniq-m2-" + hex + "-.service", "ataniq-m2-" + hex + ".service", "",
				"user@1000.service", "ataniq-dev-daemon.service",
			} {
				_, _, err := unitid.ParseName(name)
				if got, want := oneUseUnit(name), err == nil; got != want {
					t.Errorf("%q: the probe says %v, unitid.ParseName says %v", name, got, want)
				}
			}
		})
	})

	t.Run("AsRootRefused", func(t *testing.T) {
		r := newPrepRig(t)
		r.okPrepare()
		r.uid = 0
		code, line, _ := r.runPrepare(prepareArgs())
		if code != exitSetup || !strings.HasPrefix(line, "ataniq-probe: managed-prepare: check-failed: ") {
			t.Errorf("exit %d, stderr %q", code, line)
		}
		oneLine(t, line)
		log := r.callList()
		if slices.Contains(log, "prepare") || len(log) == 0 || log[0] != "dumpable" {
			t.Errorf("calls %v: the dumpable call must come first and PrepareWorkspace not be called", log)
		}
	})

	t.Run("RefusalIsOneLineWithACode", func(t *testing.T) {
		const marker = "MARKER-0123"
		check := func(t *testing.T, r *mdRig, want string) {
			t.Helper()
			code, line, out := r.runPrepare(prepareArgs())
			if code != exitSetup {
				t.Errorf("exit %d, want %d", code, exitSetup)
			}
			oneLine(t, line)
			if !strings.HasPrefix(line, "ataniq-probe: managed-prepare: "+want+": ") {
				t.Errorf("stderr %q, want the code %s", line, want)
			}
			if out != "" {
				t.Errorf("standard output %q", out)
			}
		}
		t.Run("root", func(t *testing.T) {
			r := newPrepRig(t)
			r.uid = 0
			check(t, r, startwire.CodeCheckFailed)
		})
		t.Run("a one-use unit", func(t *testing.T) {
			r := newPrepRig(t)
			r.cgroup = "0::/system.slice/" + r.stem + "-workload.service\n"
			check(t, r, startwire.CodeCheckFailed)
		})
		t.Run("a failing dumpable call", func(t *testing.T) {
			r := newPrepRig(t)
			r.dumpErr = errors.New("no")
			check(t, r, startwire.CodeCheckFailed)
		})
		t.Run("an unreadable control group", func(t *testing.T) {
			r := newPrepRig(t)
			r.cgErr = errors.New("no")
			check(t, r, startwire.CodeCheckFailed)
		})
		for _, code := range startwire.Codes() {
			if code == startwire.CodeExited {
				continue
			}
			t.Run("the sequence's "+code, func(t *testing.T) {
				r := newPrepRig(t)
				r.d.prepare = func(sandboxstart.PrepareConfig) (string, error) { return code, errors.New(marker) }
				check(t, r, code)
			})
		}
		t.Run("a code outside the list", func(t *testing.T) {
			r := newPrepRig(t)
			r.d.prepare = func(sandboxstart.PrepareConfig) (string, error) { return "no-such-code", errors.New(marker) }
			check(t, r, startwire.CodeCheckFailed)
		})
		t.Run("the code exited", func(t *testing.T) {
			r := newPrepRig(t)
			r.d.prepare = func(sandboxstart.PrepareConfig) (string, error) { return startwire.CodeExited, nil }
			check(t, r, startwire.CodeCheckFailed)
		})
		t.Run("an error without a code", func(t *testing.T) {
			r := newPrepRig(t)
			r.d.prepare = func(sandboxstart.PrepareConfig) (string, error) { return "", errors.New(marker) }
			check(t, r, startwire.CodeCheckFailed)
		})
	})

	t.Run("StartsNoProcess", func(t *testing.T) {
		t.Run("ASuccess", func(t *testing.T) {
			r := newPrepRig(t)
			r.uid = r.owner
			var got sandboxstart.PrepareConfig
			r.d.prepare = func(cfg sandboxstart.PrepareConfig) (string, error) {
				r.log("prepare")
				got = cfg
				return "", nil
			}
			code, line, out := r.runPrepare(prepareArgs())
			if code != 0 || line != prepareLine || out != "" {
				t.Errorf("exit %d, stderr %q, stdout %q", code, line, out)
			}
			for _, call := range r.callList() {
				if slices.Contains([]string{"start", "terminal", "env", "dial", "run"}, call) {
					t.Errorf("the prepare mode called %s", call)
				}
			}
			want := sandboxstart.PrepareConfig{
				InputsPath: testInputs, WorkDir: r.work, Self: r.self, UID: r.uid, GID: r.gid, Rule: got.Rule, Host: got.Host,
			}
			if got != want || got.Host == nil || got.Rule != (managedprovision.Rule{Root: "/rule", Owner: 77}) {
				t.Errorf("the config is %+v, want the deps' facts", got)
			}
		})
		t.Run("RealSequence", func(t *testing.T) {
			r := newPrepRig(t)
			r.uid = r.owner
			r.stageInputs("etc/sandbox-inputs/sample", false)
			r.self = exeIdentity(t)
			versions := 0
			r.d.host = func() sandboxstart.WorkloadHost {
				return &countHost{WorkloadHost: sandboxstart.NewWorkloadHost(), n: &versions}
			}
			r.d.prepare = sandboxstart.PrepareWorkspace
			code, line, _ := r.runPrepare(prepareArgs())
			if code != exitSetup || !strings.Contains(line, "managed-prepare: "+startwire.CodeToolRefused+": ") {
				t.Errorf("exit %d, stderr %q", code, line)
			}
			if versions != 0 || slices.Contains(r.callList(), "start") {
				t.Errorf("a tool version was asked %d times, or a process started: %v", versions, r.callList())
			}
		})
	})
}
