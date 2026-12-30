//go:build linux

package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dlakWriteStop  = "stop: lead.json already exists. A previous run may have installed it. Check the lead before printing new steps."
	dlakUpdateStop = "stop: the installed lead.json changed since these steps were printed. A previous run may have installed the new file. Print the steps again."
)

func dlakPlanCheck(path, digest string) string {
	if digest == "" {
		return "test ! -e " + path + " && test ! -L " + path + " || { echo '" + dlakWriteStop + "' >&2; exit 1; }"
	}
	return "test ! -L " + path + " && test -f " + path + " && printf '%s\\n' '" + digest + "  " + path + "' | sha256sum --check --strict --status || { echo '" + dlakUpdateStop + "' >&2; exit 1; }"
}

func dlakInstalledSum(t *testing.T, golden string) string {
	t.Helper()
	if !strings.HasPrefix(golden, "golden-update-") {
		return ""
	}
	dir := dlakTestFolder
	switch golden {
	case "golden-update-test", "golden-update-work-kept":
		dir = dlakWorkFolder
	case "golden-update-version":
		dir = "sample-update"
	case "golden-update-unknown":
		dir = "bad/update-settings-unknown"
	case "golden-update-exclude-ends":
		dir = "golden-update-tree-exclude"
	}
	return dlakSha(dlakRead(t, dlakSamples+"/"+dir+"/lead.json"))
}

// The base plan is over the first mode's test settings. Change only its
// checks to expect the installed file of another sample.
func dlakPlanOver(t *testing.T, base, golden string) string {
	t.Helper()
	path := dlakConstsOf(t).inputs + "/" + dlakSample + "/lead.json"
	old := dlakPlanCheck(path, dlakInstalledSum(t, "golden-update-fresh"))
	if strings.Count(base, old) != 3 {
		t.Fatal("expected three checks of the original lead.json")
	}
	return strings.ReplaceAll(base, old, dlakPlanCheck(path, dlakInstalledSum(t, golden)))
}

func dlakCheckPlan(t *testing.T, steps []dlakStep, digest string) string {
	t.Helper()
	want := dlakPlanCheck(dlakConstsOf(t).inputs+"/"+dlakSample+"/lead.json", digest)
	first := ""
	for _, s := range steps {
		if len(s.cmds) > 0 && first == "" {
			first = s.cmds[0]
		}
		switch s.id {
		case "workspace", "agent", "hook", "qargi", "inputs":
			if len(s.cmds) < 2 || s.cmds[0] != want || s.id == "inputs" && s.cmds[len(s.cmds)-2] != want {
				t.Fatalf("%s lacks the check of lead.json in order", s.id)
			}
		}
	}
	if first != want {
		t.Fatalf("first command %q, want %q", first, want)
	}
	return first
}

func TestDevLaunchAgentKitPlan(t *testing.T) {
	dlakUnprivileged(t)
	for _, o := range dlakRootOutputs(t) {
		dlakCheckPlan(t, o.steps, dlakInstalledSum(t, o.what))
	}
	for _, c := range []struct{ name, installed, option string }{
		{"new", "", ""},
		{"test", dlakTestFolder, ""},
		{"work", dlakWorkFolder, "test"},
		{"version", "sample-update", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var r, digest string
			var args []string
			stop := dlakWriteStop
			if c.installed == "" {
				r = dlakRoot(t, "", dlakRootOpts{})
				args = []string{"write", r, r + "/out", dlakLeadAgent}
			} else {
				b := dlakRead(t, dlakSamples+"/"+c.installed+"/lead.json")
				r, _ = dlakUpdateRoot(t, dlakRootOpts{}, b)
				args = []string{"update", r, r + "/out", "continue"}
				if c.option != "" {
					args = append(args, c.option)
				}
				digest, stop = dlakSha(b), dlakUpdateStop
			}
			text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, append([]string{"--self-test"}, args...)...)
			if code != 0 {
				t.Fatalf("sample exited %d: %s", code, text)
			}
			line := dlakCheckPlan(t, dlakSteps(text), digest)
			path := dlakConstsOf(t).inputs + "/" + dlakSample + "/lead.json"
			line = strings.ReplaceAll(line, path, r+path)
			bin := testShDir(t)
			sum, err := exec.LookPath("sha256sum")
			if err != nil {
				t.Fatal(err)
			}
			dlakLink(t, sum, filepath.Join(bin, "sha256sum"))
			check := func(what string, pass bool) {
				t.Helper()
				cmd := exec.Command(testShPath, "-c", line+"\necho next")
				cmd.Dir = r
				cmd.Env = []string{"PATH=" + bin, "LC_ALL=C"}
				out, err := cmd.CombinedOutput()
				if pass && (err != nil || string(out) != "next\n") || !pass && (cmd.ProcessState.ExitCode() != 1 || string(out) != stop+"\n") {
					t.Errorf("%s: %v, %q", what, err, out)
				}
			}
			file := r + path
			check("as printed", true)
			if digest != "" {
				dlakRemove(t, file)
				check("missing", false)
				dlakLink(t, filepath.Join(root(t), dlakSamples, c.installed, "lead.json"), file)
				check("link to the same bytes", false)
				dlakRemove(t, file)
			} else if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
				t.Fatal(err)
			}
			dlakLink(t, "missing", file)
			check("dangling link", false)
			dlakRemove(t, file)
			dlakWrite(t, file, dlakXOut(t, r+"/out", "lead.json"))
			check("after success", false)
			other := dlakWorkFolder
			if c.name == "work" {
				other = dlakTestFolder
			}
			dlakWrite(t, file, string(dlakRead(t, dlakSamples+"/"+other+"/lead.json")))
			check("other settings", false)
		})
	}
}

// Replace the file as the parser starts, between the two digests. Both
// versions are valid for the requested update.
func TestDevLaunchAgentKitPlanChangedDuringRead(t *testing.T) {
	dlakUnprivileged(t)
	r, dir := dlakUpdateRoot(t, dlakRootOpts{}, dlakRead(t, dlakSamples+"/"+dlakTestFolder+"/lead.json"))
	p := dlakQuiet(t)
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Fatal(err)
	}
	body := testShebang + "for arg; do if [ \"$arg\" = '" + dir + "/lead.json' ]; then cp '" + filepath.Join(root(t), dlakSamples, dlakWorkFolder+"/lead.json") + "' \"$arg\" || exit 1; fi; done\n" + dlakExecReal(awk) + " \"$@\"\n"
	dlakWrite(t, filepath.Join(p.dir, "awk"), body)
	text, code := dlakRun(t, dlakRunOpts{plain: p}, "--self-test", "update", r, r+"/out", "fresh", "test")
	if code != 2 || text != "refused: installed lead.json changed or could not be read\n" {
		t.Fatalf("exit %d: %s", code, text)
	}
	if _, err := os.Lstat(r + "/out"); !os.IsNotExist(err) {
		t.Errorf("expected no OUT: %v", err)
	}
}
