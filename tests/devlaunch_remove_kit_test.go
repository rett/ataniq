package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The dev removal kit (qualification/devlaunch/remove-kit.sh): it plans the
// removal of one managed project from a host of the dev layout and applies the
// plan only on the confirmation of its digest. These tests reach it only
// through --dry, the in-place --self-test and the sample forms --self-test
// tree, run and apply, each in a folder of the test, with a PATH of recording
// wrappers and failing stubs; --run is run only where it is refused before any
// host read (not root).

const (
	drkScript  = "qualification/devlaunch/remove-kit.sh"
	drkSamples = "qualification/devlaunch/remove-kit-self-test"
	drkWS      = "/srv/devlaunch-sample/alpha"
	drkUp      = "/srv/devlaunch-sample/upstream/alpha.git"
	drkBetaWS  = "/srv/devlaunch-sample/beta"
	drkInputs  = "/etc/ataniq-devlaunch/sandbox-inputs"
	drkProj    = "/etc/ataniq-devlaunch/launcher/projects"
	drkRunDir  = "/run/ataniq-devlaunch-instance"
	drkRec     = "/var/lib/ataniq-devlaunch-recordings"
	drkSwitch  = "/etc/ataniq-devlaunch/recording"
	drkAgeRule = "/etc/tmpfiles.d/ataniq-devlaunch-recordings.conf"
	drkKept    = "Kept recordings stay readable by the desk until the age rule deletes them."
	drkAgeOff  = "The age rule of the recordings is for every project and stays: when no project's folder is left below " + drkRec + ", the agent kit's step recordings-age-off removes it."
	drkUnseen  = "Work that was never committed in the workspace is destroyed unseen."
	drkStays   = "The project's registration in the home ledger and its history in the journals stay; see what stays behind."
	drkExports = "exported captures lie in " + drkRec + "-exports and are the owner's: exports of the project, if any, stay"
	drkGate    = "the render broker reads this file once at its start: after removing the entry, restart the dev render broker by hand"
)

// drkForbidden are the programs of the kit's NEVER list and others it has no
// use for: each is a failing stub on every PATH of these tests.
var drkForbidden = strings.Fields("git ssh scp sudo su runuser setpriv vi vim nano ed emacs python python3 perl ruby node sh bash dash chgrp install systemd-run busctl loginctl kill pkill usermod useradd groupadd curl wget make go ataniqd-devlaunch ataniq-render-devlaunch")

// drkHostTools are the host's account and unit programs and chown: under a self-test
// form the kit takes them from ROOT/tools only, so on PATH they are failing
// stubs.
var drkHostTools = strings.Fields("getent userdel groupdel systemctl chown")

// drkExtras are plain programs the kit does not use: a wrapper records a call
// of each, so that a call outside TOOLS shows.
var drkExtras = strings.Fields("head tail grep sort uniq cut tee dirname basename ln touch readlink realpath od cmp diff expr xargs env")

// drkText is the kit's text.
func drkText(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root(t), drkScript))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// drkTools are the kit's TOOLS and TOOLS_SAMPLE.
func drkTools(t *testing.T) ([]string, []string) {
	t.Helper()
	s := drkText(t)
	return strings.Fields(dlakQuoted(t, s, "TOOLS")), strings.Fields(dlakQuoted(t, s, "TOOLS_SAMPLE"))
}

// drkPlain is a PATH folder of recording wrappers and failing stubs. called
// records "NAME ARGS" of each failing stub that ran, used the name of each
// wrapper that ran and argv "NAME ARGS" of each (an argument may hold a
// newline, so argv is read for its text, used for its names).
type drkPlain struct{ dir, called, used, argv string }

// drkOpts change a PATH folder: uid is what id prints ("" runs the real id),
// omit drops a wrapper, hook puts shell lines into a wrapper before it runs
// the real program, and calls names a file the wrappers of rm, mv and find
// also append to when it exists (the sample's ROOT/tools/calls).
type drkOpts struct {
	uid   string
	omit  []string
	hook  map[string]string
	calls string
}

// drkFixedRe is the kit's line that sets PATH as the first command of --run.
var drkFixedRe = regexp.MustCompile(`(?m)^ +PATH=(/[^\s]*)$`)

// drkFixed are the folders of the kit's fixed PATH, in the kit's order, taken
// from the kit's own PATH=... line of --run.
func drkFixed(t *testing.T) []string {
	t.Helper()
	g := drkFixedRe.FindAllStringSubmatch(drkText(t), -1)
	if len(g) != 1 {
		t.Fatalf("the kit has %d lines PATH=..., want the one of --run", len(g))
	}
	return strings.Split(g[0][1], ":")
}

// drkReal is the real program NAME: the first executable regular file
// FOLDER/NAME of the kit's fixed folders, or "" when none holds it. The
// lookup never uses the PATH of whoever runs the test: a stand-in there (a
// script that runs the next program of that name on PATH, or a version
// manager's shim) would be started by the wrapper, would find the wrapper as
// the next one on the kit's PATH, and the two would call each other.
func drkReal(dirs []string, name string) string {
	for _, d := range dirs {
		f := filepath.Join(d, name)
		if info, err := os.Stat(f); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return f
		}
	}
	return ""
}

// drkPath makes the PATH folder of the kit: a failing stub for each name of
// drkForbidden and drkHostTools, and a recording wrapper for every other
// program of TOOLS, TOOLS_SAMPLE and drkExtras that runs the real program
// found by drkReal. A program found in none of the fixed folders gets no
// wrapper.
func drkPath(t *testing.T, o drkOpts) drkPlain {
	t.Helper()
	fixed := drkFixed(t)
	tmp := t.TempDir()
	p := drkPlain{dir: filepath.Join(tmp, "bin"), called: filepath.Join(tmp, "called"), used: filepath.Join(tmp, "used"), argv: filepath.Join(tmp, "argv")}
	if err := os.Mkdir(p.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(p.dir, name), []byte(testShebang+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range append(slices.Clone(drkForbidden), drkHostTools...) {
		write(n, "printf '%s\\n' \""+n+" $*\" >> '"+p.called+"'\nexit 97\n")
	}
	tools, sample := drkTools(t)
	for _, n := range append(append(slices.Clone(tools), sample...), drkExtras...) {
		if slices.Contains(drkHostTools, n) || slices.Contains(o.omit, n) {
			continue
		}
		bin := drkReal(fixed, n)
		if bin == "" {
			continue
		}
		body := "echo " + n + " >> '" + p.used + "'\nprintf '%s\\n' \"" + n + " $*\" >> '" + p.argv + "'\n"
		if o.calls != "" && (n == "rm" || n == "mv" || n == "find") {
			body += "if [ -f '" + o.calls + "' ]; then printf '%s\\n' \"" + n + " $*\" >> '" + o.calls + "'; fi\n"
		}
		body += o.hook[n]
		if n == "id" && o.uid != "" {
			body += "echo " + o.uid + "\nexit 0\n"
		} else {
			body += "exec '" + bin + "' \"$@\"\n"
		}
		write(n, body)
	}
	return p
}

func drkLines(file string) []string {
	b, err := os.ReadFile(file)
	if err != nil || len(b) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
}

// check fails when a failing stub ran or a wrapper outside the kit's programs
// ran. sample says whether TOOLS_SAMPLE may run (the self-test forms).
func (p drkPlain) check(t *testing.T, what string, sample bool) {
	t.Helper()
	if c := drkLines(p.called); len(c) != 0 {
		t.Errorf("%s ran a program it must never run: %q", what, c)
	}
	tools, extra := drkTools(t)
	allowed := slices.Clone(tools)
	if sample {
		allowed = append(allowed, extra...)
	}
	for _, n := range drkLines(p.used) {
		if !slices.Contains(allowed, n) {
			t.Errorf("%s ran %s, which is not one of %v", what, n, allowed)
		}
	}
}

// reset forgets what the wrappers recorded so far (the sample's tree).
func (p drkPlain) reset(t *testing.T) {
	t.Helper()
	for _, f := range []string{p.called, p.used, p.argv} {
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// drkRun runs the kit with a PATH folder and returns its combined output and
// exit status.
func drkRun(t *testing.T, p drkPlain, args ...string) (string, int) {
	t.Helper()
	cwd := t.TempDir()
	cmd := exec.Command(testShPath, append([]string{filepath.Join(root(t), drkScript)}, args...)...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=" + p.dir, "TMPDIR=" + cwd, "HOME=" + cwd, "LC_ALL=C"}
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("running the kit: %v", err)
		}
		code = ee.ExitCode()
	}
	return string(out), code
}

// drkRoot is a new empty sample root at a physical path. Its read-only
// subtree, if the test leaves it, is made writable again before the folder is
// removed.
func drkRoot(t *testing.T) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = filepath.WalkDir(r, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o755)
			}
			return nil
		})
	})
	return r
}

// drkTree builds the sample below a new root.
func drkTree(t *testing.T, p drkPlain) string {
	t.Helper()
	r := drkRoot(t)
	out, code := drkRun(t, p, "--self-test", "tree", r)
	if code != 0 {
		t.Fatalf("--self-test tree exited %d:\n%s", code, out)
	}
	return r
}

// drkSample is a PATH folder and a sample tree whose ROOT/tools/calls the
// wrappers of rm, mv and find also append to.
func drkSample(t *testing.T, o drkOpts) (drkPlain, string) {
	t.Helper()
	r := drkRoot(t)
	o.calls = r + "/tools/calls"
	p := drkPath(t, o)
	out, code := drkRun(t, p, "--self-test", "tree", r)
	if code != 0 {
		t.Fatalf("--self-test tree exited %d:\n%s", code, out)
	}
	return p, r
}

var drkDigestRe = regexp.MustCompile(`(?m)^plan sha256 ([0-9a-f]{64})$`)

// drkPlan runs the sample run without --confirm: it must exit 3 and print a
// digest.
func drkPlan(t *testing.T, p drkPlain, r string, extra ...string) (string, string) {
	t.Helper()
	out, code := drkRun(t, p, append([]string{"--self-test", "run", r, "--project", "alpha"}, extra...)...)
	if code != 3 {
		t.Fatalf("the plan exited %d, want 3:\n%s", code, out)
	}
	g := drkDigestRe.FindStringSubmatch(out)
	if g == nil {
		t.Fatalf("the plan prints no digest:\n%s", out)
	}
	if want := "nothing changed: to apply this plan, run again with --confirm " + g[1]; !strings.Contains(out, want+"\n") {
		t.Errorf("the plan does not end with %q:\n%s", want, out)
	}
	return out, g[1]
}

// drkApply plans and confirms; the apply must exit 0.
func drkApply(t *testing.T, p drkPlain, r string) string {
	t.Helper()
	_, d := drkPlan(t, p, r)
	out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
	if code != 0 {
		t.Fatalf("the apply exited %d:\n%s", code, out)
	}
	return out
}

// drkSnap is the sample's listing, without the stand-ins' call record.
func drkSnap(t *testing.T, r string) map[string]string {
	t.Helper()
	m := dlakSnapshot(t, r)
	delete(m, "tools/calls")
	return m
}

func drkWrite(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
}

func drkRead(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// drkReplace changes one text of a sample file.
func drkReplace(t *testing.T, path, old, new string) {
	t.Helper()
	s := drkRead(t, path)
	if !strings.Contains(s, old) {
		t.Fatalf("%s holds no %q", path, old)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	drkWrite(t, path, strings.Replace(s, old, new, 1), info.Mode().Perm())
}

// drkSetWord writes the sample word.
func drkSetWord(t *testing.T, r, text string) {
	t.Helper()
	drkWrite(t, r+drkInputs+"/alpha/lead.remove", text, 0o600)
}

// drkWordTime is the time that the sample's facts/files gives the word.
const drkWordTime = 1699999940

// drkFact puts lines into the sample's table facts/files ("PATH UID GID MODE LINKS
// TIME") before the others: the kit takes the first line of a path.
func drkFact(t *testing.T, r string, lines ...string) {
	t.Helper()
	f := r + "/facts/files"
	drkWrite(t, f, strings.Join(lines, "\n")+"\n"+drkRead(t, f), 0o644)
}

// drkSetMark puts the mark of an earlier removal into the sample, with a time.
func drkSetMark(t *testing.T, r string, unix int64) {
	t.Helper()
	mark := r + drkInputs + "/alpha/lead.removed"
	drkWrite(t, mark, "", 0o644)
	if err := os.Chtimes(mark, time.Unix(unix, 0), time.Unix(unix, 0)); err != nil {
		t.Fatal(err)
	}
}

const drkWordText = "project alpha\nlogin ended\ncommits collected\nrecordings delete\nupstream " + drkUp + "\n"

var drkStepRe = regexp.MustCompile(`(?m)^step (\d+) ([a-z]+): (do|already)$`)

// drkStates are the step states of a plan, by number.
func drkStates(out string) map[int]string {
	m := map[int]string{}
	for _, g := range drkStepRe.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(g[1])
		m[n] = g[3]
	}
	return m
}

// drkOrder is the order of a removal that --dry prints: each step's name and
// who types it.
func drkOrder(out string) [][2]string {
	var got [][2]string
	for _, g := range regexp.MustCompile(`(?m)^step ([a-z-]+) \(([a-z, ]+)\): `).FindAllStringSubmatch(out, -1) {
		got = append(got, [2]string{g[1], g[2]})
	}
	return got
}

func TestDevLaunchRemoveKit(t *testing.T) {
	dlakUnprivileged(t)
	t.Run("Dry", func(t *testing.T) {
		p := drkPath(t, drkOpts{})
		out, code := drkRun(t, p, "--dry", "--project", "alpha")
		if code != 0 {
			t.Fatalf("--dry exited %d:\n%s", code, out)
		}
		p.check(t, "--dry", false)
		want := [][2]string{{"commit", "owner"}, {"stop", "desk"}, {"end-login", "owner"}, {"collect", "collector"}, {"compare", "collector"},
			{"word", "root, owner"}, {"exchange-off", "root, lead"}, {"mail-off", "root, lead"}, {"retire", "root, lead"}, {"plan", "root, lead"}, {"apply", "root, lead"}, {"tell-daemon", "root, lead"}}
		got := drkOrder(out)
		if !slices.Equal(got, want) {
			t.Errorf("the order of a removal is\n%q\nwant\n%q", got, want)
		}
		for _, s := range []string{drkUnseen, drkStays,
			"No agent types a step of the owner's, but the lead may type the word file of a throwaway project that never held a login (qualification/devlaunch/README.md, What the lead may type on the scratch machine).\n",
			"step commit (owner): before the last stop, the owner sends the lead of the project a message from the desk: commit your work. Only the owner sends it, and only once the desk takes messages. ",
			"step retire (root, lead): /usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin retire --project alpha\n",
			"step plan (root, lead): remove-kit.sh --run --project alpha\n",
			"step apply (root, lead): the same with --confirm DIGEST\n",
			"step tell-daemon (root, lead): /usr/lib/ataniq-devlaunch/ataniqd-devlaunch admin retire --project alpha\n",
			"/lead.remove, root's, mode 0600, one link, at most 24 hours before the apply, and before any root step below, ",
			"    project alpha\n    login ended\n    commits collected\n    recordings delete\n",
			"\n  9 recordings: remove the switches " + drkSwitch + "/capture/alpha and " + drkSwitch + "/alpha, then " + drkRec + "/alpha whole; ",
			"\n" + drkAgeOff + "\n"} {
			if !strings.Contains(out, s) {
				t.Errorf("--dry does not print %q:\n%s", s, out)
			}
		}
		for _, s := range []string{drkUnseen, drkStays} {
			if !strings.Contains(out, "\n"+s+"\n") {
				t.Errorf("--dry does not print the sentence %q as a line of its own", s)
			}
		}
	})
	t.Run("SocketsOff", func(t *testing.T) {
		// The commands of the agent kit's own golden, for this project.
		golden := drkRead(t, filepath.Join(root(t), "qualification/devlaunch/agent-kit-self-test/golden-exchange/STEPS"))
		out, _ := drkRun(t, drkPath(t, drkOpts{}), "--dry", "--project", "alpha")
		for _, c := range [][3]string{{"exchange-off", "ataniq-dev-exchange-", "mail-off"}, {"mail-off", "ataniq-dev-mail-", "retire"}} {
			step, unit, next := c[0], c[1], c[2]
			_, steps, ok := strings.Cut(golden, "\nstep "+step+" (root, lead): ")
			if !ok {
				t.Fatalf("the agent kit's golden has no step %s", step)
			}
			var want string
			for _, l := range strings.Split(steps, "\n")[1:] {
				c, ok := strings.CutPrefix(l, "    $ ")
				if !ok {
					break
				}
				want += "    " + strings.ReplaceAll(c, unit+"sample", unit+"alpha") + "\n"
			}
			if strings.Count(want, "\n") != 6 || strings.Count(want, unit+"alpha") != 6 {
				t.Fatalf("the agent kit's %s is\n%s", step, want)
			}
			if !strings.Contains(out, " The commands:\n"+want+"step "+next+" ") {
				t.Errorf("--dry does not print the agent kit's commands of %s\n%s\nright before the step %s:\n%s", step, want, next, out)
			}
		}
	})
	t.Run("SelfTest", func(t *testing.T) {
		p := drkPath(t, drkOpts{})
		out, code := drkRun(t, p, "--self-test")
		if code != 0 || !regexp.MustCompile(`(?m)\Aself-test: ok `).MatchString(out) ||
			!regexp.MustCompile(`\nself-test: [0-9]+ checks passed\n\z`).MatchString(out) {
			t.Fatalf("--self-test exited %d:\n%s", code, out)
		}
		p.check(t, "--self-test", false)
		n := strings.Count(out, "\nself-test: ok case ")
		cases, err := os.ReadDir(filepath.Join(root(t), drkSamples, "cases"))
		if err != nil {
			t.Fatal(err)
		}
		if n < len(cases) {
			t.Errorf("--self-test judged %d cases, the folder holds %d", n, len(cases))
		}
		for _, s := range []string{"filter: ", "cap: ", "case fresh: the plan is the golden", "case fresh: the find words are the golden",
			"case fresh-no-upstream: the plan is the golden", "case after-5: the plan is the golden",
			"case after-12: the plan is the golden", "case last-project: the plan is the golden",
			"case recordings-keep: the plan is the golden", "case recordings-none: the plan is the golden",
			"case old-mark: the plan is the golden",
			"case r-script-folder-writable: refused: script-owner ", "case r-script-folder-owner: refused: script-owner ",
			"case r-script-folder-link: refused: script-owner ", "case r-script-folder-parent: refused: script-owner ",
			"case r-script-typed-link: refused: script-owner ",
			"case r-word-spent-started-record: refused: word-spent ",
			"case r-foreign-mount-short: refused: foreign-files the mount table holds a line with fewer than five fields, ",
			"case r-foreign-mount-short-cleanup: refused: foreign-files the mount table holds a line with fewer than five fields, ",
			"case after-mark-recordings: the plan is the golden",
			"case after-mark-workspace: the plan is the golden", "case after-mark-upstream: the plan is the golden"} {
			if !strings.Contains(out, "self-test: ok "+s) {
				t.Errorf("--self-test does not report %q", s)
			}
		}
	})
	t.Run("FirstCommands", func(t *testing.T) {
		s := drkText(t)
		if !strings.HasPrefix(s, "#!/bin/sh\n") {
			t.Errorf("the kit does not start with #!/bin/sh")
		}
		want := "\nset -eu\nset -f\nLC_ALL=C\nexport LC_ALL\nunset CDPATH ENV BASH_ENV\numask 077\n"
		i := strings.Index(s, want)
		if i < 0 {
			t.Fatalf("the kit's first commands are not %q", want)
		}
		for _, l := range strings.Split(s[:i], "\n") {
			if l != "" && !strings.HasPrefix(l, "#") {
				t.Errorf("a command comes before the first commands: %q", l)
			}
		}
		paths := regexp.MustCompile(`(?m)^\s*PATH=.*$`).FindAllString(s, -1)
		if len(paths) != 1 || strings.TrimSpace(paths[0]) != "PATH=/usr/sbin:/usr/bin:/sbin:/bin" {
			t.Errorf("the kit sets PATH %q, want once, the fixed PATH", paths)
		}
		run := strings.Index(s, "\n  --run)\n    PATH=/usr/sbin:/usr/bin:/sbin:/bin\n    export PATH\n")
		if run < 0 {
			t.Errorf("the fixed PATH is not the first command of the --run branch")
		}
		if strings.Contains(s, ".names") || strings.Contains(s, "names/") {
			t.Errorf("the kit names a names file")
		}
	})
}

// TestDevLaunchRemoveKitScriptFolders pins the lines that judge the script and its
// folders under --run. No test can run --run, and a sample run does not judge them,
// so only the text shows that --run does.
func TestDevLaunchRemoveKitScriptFolders(t *testing.T) {
	s := drkText(t)
	for what, want := range map[string]string{
		"gather_env reads the script and the typed path under --run": `
  if [ "$RUN_MODE" = run ]; then
    F_SCRIPT=$(stat -c '%u %g %a %h %s %Y %F' -- "$0") || F_SCRIPT=absent
    if [ "$TYPED" != "$HERE" ]; then F_TYPED=$TYPED; fi
  fi
}
`,
		"plan_front judges the folders under --run, right after the host": `
plan_front() {
  gather_env || return 1
  judge_env || return 1
  # The folders of this script, under --run and in a case of the self-test: who
  # may write in one of them may put another script in its place.
  if [ "$RUN_MODE" = run ] || [ -n "$CASE" ]; then
    gather_chain script "$HERE" || {
      fail script-owner 'the folders of this script cannot be read'
      return 1
    }
    judge_chain script script-owner strict || return 1
  fi
`,
		"the branch of --run sets the mode and the two paths": `
    RUN_MODE=run
    my_uid
    judge_user run "$UID_NOW" || refuse_err
    shift
    parse_opts 'project confirm' "$@" || refuse_err
    HERE=$(cd -P -- "$_dir" && pwd -P) || refuse usage 'cannot find the folder of this script'
    # TYPED is the folder as it was typed: another text than HERE has a link in it.
    TYPED=$(cd -L -- "$_dir" && pwd -L) || refuse usage 'cannot find the folder of this script'
    run_body
    ;;
`,
		"run_body makes the front checks before the lock": `
run_body() {
  plan_front || refuse_err
  take_lock || refuse_err
`,
	} {
		if n := strings.Count(s, want); n != 1 {
			t.Errorf("%s: the kit has these lines %d times, want once:%s", what, n, want)
		}
	}
	// The mode is set in two places alone: empty at the start and in that branch.
	if got := regexp.MustCompile(`\bRUN_MODE=\S*`).FindAllString(s, -1); !slices.Equal(got, []string{"RUN_MODE=''", "RUN_MODE=run"}) {
		t.Errorf("the kit sets the mode with %q", got)
	}
}

func TestDevLaunchRemoveKitLayout(t *testing.T) {
	s := drkText(t)
	fields := deskKitLayoutFields(t, "internal/hostlayout/layout_devlaunch.go", "dev")
	got := dlakLLines(t, s)
	for _, n := range []string{"L_CONFIG", "L_LIB", "L_AGENTS", "L_LAUNCHER_PROJECTS", "L_SANDBOX_INPUTS", "L_INSTANCE_RUN", "L_RENDER_GATE_PEERS",
		"L_HOLDER_PREFIX", "L_WORKLOAD_PREFIX", "L_UNIT_PREFIX", "L_DAEMON_EXE",
		"L_RECORDINGS", "L_RECORDING_SWITCH", "L_DESK_GROUP"} {
		if _, ok := got[n]; !ok {
			t.Errorf("the kit has no line %s=VALUE # hostlayout dev FIELD", n)
		}
	}
	for n, v := range got {
		f, ok := strings.CutPrefix(v[1], "hostlayout dev ")
		if !ok {
			t.Errorf("%s names %q, not a field of hostlayout dev", n, v[1])
			continue
		}
		if want, ok := fields[f]; !ok || want != v[0] {
			t.Errorf("%s=%s, the dev layout's %s is %q", n, v[0], f, want)
		}
	}
	mine := svcInstallMarkersBlock(t, drkScript)
	if theirs := svcInstallMarkersBlock(t, "qualification/devlaunch/deploy-root.sh"); mine != theirs {
		t.Errorf("the L_MARKERS block differs from the deploy kit's:\n%s\nwant\n%s", mine, theirs)
	}
	var lines []string
	for _, l := range strings.Split(mine, "\n")[2:] {
		if l != "" && l != "'" {
			lines = append(lines, l)
		}
	}
	if want := svcInstallCheckHostMarkers(t); !slices.Equal(lines, want) {
		t.Errorf("the markers are\n%q\nCheckHost's are\n%q", lines, want)
	}
	// The two capture names are the holder's, and the step the kit names for
	// the age rule is one of the agent kit's.
	holder := drkRead(t, filepath.Join(root(t), "cmd/ataniq-holder/managed_capture_linux.go"))
	for mine, theirs := range map[string]string{"K_CAPTURE_SWITCH": "captureSwitchFolder", "K_CAPTURE_FOLDER": "captureFolderName"} {
		k := regexp.MustCompile(`(?m)^` + mine + `=(\S+) # `).FindStringSubmatch(s)
		h := regexp.MustCompile(`(?m)^\s+` + theirs + `\s*= "([^"]+)"$`).FindStringSubmatch(holder)
		if k == nil || h == nil || k[1] != h[1] {
			t.Errorf("%s is %q, the holder's %s is %q", mine, k, theirs, h)
		}
	}
	agent := drkRead(t, filepath.Join(root(t), "qualification/devlaunch/agent-kit.sh"))
	if !strings.Contains(agent, "\n  step recordings-age-off ") {
		t.Errorf("the agent kit has no step recordings-age-off")
	}
	for _, n := range []string{"K_EXPORTS", "K_EXCHANGE_UNIT", "K_EXCHANGE_UNITS"} {
		re := regexp.MustCompile(`(?m)^` + n + `=(\S+) # `)
		if k, a := re.FindStringSubmatch(s), re.FindStringSubmatch(agent); k == nil || a == nil || k[1] != a[1] {
			t.Errorf("%s is %q, the agent kit's is %q", n, k, a)
		}
	}
}

// TestDevLaunchRemoveKitSampleProjects holds the sample's projects file to the
// prepare kit's golden it was copied from, so that a change of the prepare
// kit's form shows here.
func TestDevLaunchRemoveKitSampleProjects(t *testing.T) {
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join(root(t), rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	mine := read(drkSamples + "/sample/projects")
	theirs := read("qualification/devlaunch/prepare-self-test/golden/full/projects")
	if mine != theirs {
		t.Errorf("%s/sample/projects differs from the prepare kit's golden full/projects:\n%s\nwant\n%s", drkSamples, mine, theirs)
	}
}

func TestDevLaunchRemoveKitDryReadsNothing(t *testing.T) {
	dlakUnprivileged(t)
	// Every program is a recording stub that fails; id prints a user.
	mk := func() drkPlain {
		tmp := t.TempDir()
		p := drkPlain{dir: filepath.Join(tmp, "bin"), called: filepath.Join(tmp, "called")}
		if err := os.Mkdir(p.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		tools, sample := drkTools(t)
		for _, n := range append(append(append(slices.Clone(tools), sample...), drkForbidden...), drkExtras...) {
			body := "printf '%s\\n' \"" + n + " $*\" >> '" + p.called + "'\nexit 97\n"
			if n == "id" {
				body = "printf '%s\\n' \"id $*\" >> '" + p.called + "'\necho 1000\n"
			}
			if err := os.WriteFile(filepath.Join(p.dir, n), []byte(testShebang+body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return p
	}
	run := func(cwd string) (string, []string) {
		p := mk()
		cmd := exec.Command(testShPath, filepath.Join(root(t), drkScript), "--dry", "--project", "alpha")
		cmd.Dir = cwd
		cmd.Env = []string{"PATH=" + p.dir, "TMPDIR=" + cwd, "HOME=" + cwd, "LC_ALL=C"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("--dry: %v\n%s", err, out)
		}
		return string(out), drkLines(p.called)
	}
	full := t.TempDir()
	drkWrite(t, full+drkProj, drkRead(t, filepath.Join(root(t), drkSamples, "sample/projects")), 0o644)
	drkWrite(t, full+drkInputs+"/alpha/lead.remove", drkWordText, 0o600)
	a, ca := run(full)
	b, cb := run(t.TempDir())
	if a != b {
		t.Errorf("--dry prints otherwise when the files exist:\n%s\nand\n%s", a, b)
	}
	for _, c := range append(ca, cb...) {
		if c != "id -u" {
			t.Errorf("--dry ran %q; it runs only id -u", c)
		}
		if strings.Contains(c, "/") {
			t.Errorf("--dry gave a program a path: %q", c)
		}
	}
}

func TestDevLaunchRemoveKitWord(t *testing.T) {
	dlakUnprivileged(t)
	word := drkInputs + "/alpha/lead.remove"
	cases := []struct {
		name, want string
		change     func(t *testing.T, r string)
	}{
		{"missing", "refused: no-word ", func(t *testing.T, r string) { _ = os.Remove(r + word) }},
		{"a link", "refused: word-rule ", func(t *testing.T, r string) {
			drkWrite(t, r+"/srv/word", drkWordText, 0o600)
			_ = os.Remove(r + word)
			if err := os.Symlink(r+"/srv/word", r+word); err != nil {
				t.Fatal(err)
			}
		}},
		{"another owner", "refused: word-rule ", func(t *testing.T, r string) {
			drkFact(t, r, word+" 1000 1000 600 1 1699999940")
		}},
		{"too old", "refused: word-old ", func(t *testing.T, r string) {
			drkFact(t, r, word+" 0 0 600 1 1699900000")
		}},
		{"in the future", "refused: word-old ", func(t *testing.T, r string) {
			drkFact(t, r, word+" 0 0 600 1 1700000100")
		}},
		{"another project", "refused: word-project ", func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, "project alpha", "project beta", 1))
		}},
		{"an unknown line", "refused: word-form ", func(t *testing.T, r string) {
			drkSetWord(t, r, drkWordText+"delete everything\n")
		}},
		{"given-up without a name", "refused: word-form ", func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, "commits collected", "commits given-up", 1))
		}},
		{"a name with a blank", "refused: word-form ", func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, "commits collected", "commits given-up\ngiven-up refs/heads/a b", 1))
		}},
		{"upstream not absolute", "refused: word-form ", func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, "upstream /", "upstream ", 1))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			c.change(t, r)
			before := drkSnap(t, r)
			out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
			if code != 2 || !strings.HasPrefix(out, c.want) {
				t.Errorf("exit %d, want 2 and %q:\n%s", code, c.want, out)
			}
			if after := drkSnap(t, r); !mapsEqual(before, after) {
				t.Errorf("a refusal changed the sample")
			}
			p.check(t, "a word refusal", true)
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestDevLaunchRemoveKitRefusals(t *testing.T) {
	dlakUnprivileged(t)
	cases := []struct {
		name, want string
		opts       drkOpts
		args       []string
		change     func(t *testing.T, r string)
	}{
		{name: "root", want: "refused: root ", opts: drkOpts{uid: "0"}},
		{name: "usage", want: "refused: usage ", args: []string{"--force", "yes"}},
		{name: "usage - a stop that is no step", want: "refused: usage ", args: []string{"--stop-after", "15"}},
		{name: "usage - a control byte in an option", want: "refused: usage --pro?ject is not an option of this mode\n", args: []string{"--pro\x1bject", "alpha"}},
		{name: "usage - a space in an option", want: "refused: usage --project confirm is not an option of this mode\n", args: []string{"--project confirm", "alpha"}},
		{name: "production-host", want: "refused: production-host ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/etc/authority-host", "", 0o644)
		}},
		{name: "production-host - a folder marker", want: "refused: production-host ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/usr/lib/ataniq/entry", "", 0o644)
		}},
		{name: "no-dev-config", want: "refused: no-dev-config ", change: func(t *testing.T, r string) {
			if err := os.Rename(r+"/etc/ataniq-devlaunch", r+"/etc/ataniq-devlaunch.off"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "project-name", want: "refused: project-name ", args: []string{"--project", "A"}},
		{name: "project-name - a path", want: "refused: project-name ", args: []string{"--project", "../beta"}},
		{name: "unknown-project", want: "refused: unknown-project ", args: []string{"--project", "gamma"}},
		{name: "no-word", want: "refused: no-word ", change: func(t *testing.T, r string) { _ = os.Remove(r + drkInputs + "/alpha/lead.remove") }},
		{name: "word-rule", want: "refused: word-rule ", change: func(t *testing.T, r string) {
			drkFact(t, r, drkInputs+"/alpha/lead.remove 0 0 640 1 1699999940")
		}},
		{name: "word-form", want: "refused: word-form ", change: func(t *testing.T, r string) { drkSetWord(t, r, "project alpha\n") }},
		{name: "word-project", want: "refused: word-project ", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, "alpha\n", "beta\n", 1))
		}},
		{name: "word-old", want: "refused: word-old ", change: func(t *testing.T, r string) { drkWrite(t, r+"/facts/now", "1800000000\n", 0o644) }},
		{name: "shared-account", want: "refused: shared-account ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "holder=ataniq-dev-h02:912:912", "holder=ataniq-dev-h02:911:912")
		}},
		{name: "shared-account - a nested workspace", want: "refused: shared-account ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "workspace="+drkBetaWS, "workspace="+drkWS+"/beta")
		}},
		{name: "path-form", want: "refused: path-form ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "workspace="+drkWS+" ", "workspace="+drkWS+"+x ")
		}},
		{name: "path-form - two components", want: "refused: path-form the workspace /srv/alpha has fewer than three components\n", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "workspace="+drkWS+" ", "workspace=/srv/alpha ")
		}},
		{name: "shared-account - the executable folder", want: "refused: shared-account the workspace /usr/lib/ataniq-devlaunch/alpha is, holds or lies in ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "workspace="+drkWS+" ", "workspace=/usr/lib/ataniq-devlaunch/alpha ")
		}},
		{name: "shared-account - the agents folder", want: "refused: shared-account the workspace /usr/lib/ataniq-devlaunch-agents/alpha is, holds or lies in ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, "workspace="+drkWS+" ", "workspace=/usr/lib/ataniq-devlaunch-agents/alpha ")
		}},
		{name: "projects", want: "refused: projects ", change: func(t *testing.T, r string) {
			drkReplace(t, r+drkProj, " tasks=512\n", " tasks=512\r\n")
		}},
		{name: "account-mismatch", want: "refused: account-mismatch ", change: func(t *testing.T, r string) {
			drkReplace(t, r+"/etc/passwd", "root:x:0:0::/root:/bin/sh\n", "root:x:0:0::/root:/bin/sh\nintruder:x:921:921::/:/usr/sbin/nologin\n")
		}},
		{name: "other-removal", want: "refused: other-removal ", change: func(t *testing.T, r string) {
			drkWrite(t, r+drkInputs+"/beta/lead.removing", "", 0o600)
		}},
		{name: "record", want: "refused: record ", change: func(t *testing.T, r string) {
			drkWrite(t, r+drkInputs+"/alpha/lead.removing", "not a record\n", 0o600)
		}},
		{name: "processes", want: "refused: processes ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/proc/5000/status", "Name:\tlead\nUid:\t921\t921\t921\t921\nGid:\t921\t921\t921\t921\nGroups:\t\n", 0o644)
		}},
		{name: "processes - a group", want: "refused: processes ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/proc/5001/status", "Name:\tother\nUid:\t0\t0\t0\t0\nGid:\t0\t0\t0\t0\nGroups:\t10 911\n", 0o644)
		}},
		{name: "units", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/facts/units", "ataniq-m2-00112233445566778899aabbccddeeff-workload.service ataniq-dev-w01\n", 0o644)
		}},
		{name: "units - a unit file", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/etc/systemd/system/other.service.d/user.conf", "[Service]\nSupplementaryGroups=wheel 921\n", 0o644)
		}},
		{name: "units - the exchange socket without its file", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/facts/units", "ataniq-dev-exchange-alpha.socket root\n", 0o644)
		}},
		{name: "units - a collection", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/facts/units", "ataniq-dev-exchange-alpha@3-4242-1000.service root\n", 0o644)
		}},
		{name: "units - the mail socket without its file", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/facts/units", "ataniq-dev-mail-alpha.socket root\n", 0o644)
		}},
		{name: "units - a delivery", want: "refused: units ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/facts/units", "ataniq-dev-mail-alpha@3-4242-1000.service root\n", 0o644)
		}},
		{name: "runtime-files", want: "refused: runtime-files ", change: func(t *testing.T, r string) {
			drkWrite(t, r+drkRunDir+"/0123456789abcdef/o921_921_lease", "", 0o644)
		}},
		{name: "foreign-files", want: "refused: foreign-files ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/var/lib/o921_921_left", "", 0o644)
		}},
		{name: "foreign-files - a terminal", want: "refused: foreign-files ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/dev/pts/o921_921_7", "", 0o644)
		}},
		{name: "foreign-files - a System V object", want: "refused: foreign-files ", change: func(t *testing.T, r string) {
			f := r + "/proc/sysvipc/shm"
			drkWrite(t, f, drkRead(t, f)+"         0      32769   600                 4096   100   100      0   921   921   921   921          0          0 1700000000                    0                    0\n", 0o644)
		}},
		{name: "foreign-files - a mount in the workspace", want: "refused: foreign-files ", change: func(t *testing.T, r string) {
			f := r + "/proc/self/mountinfo"
			drkWrite(t, f, drkRead(t, f)+"40 21 0:40 / "+drkWS+"/state rw - tmpfs tmpfs rw\n", 0o644)
		}},
		{name: "foreign-files - a mount in lead.d", want: "refused: foreign-files a mount lies at or below the project's inputs folder", change: func(t *testing.T, r string) {
			f := r + "/proc/self/mountinfo"
			drkWrite(t, f, drkRead(t, f)+"40 21 0:40 / "+drkInputs+"/alpha/lead.d ro - tmpfs tmpfs ro\n", 0o644)
		}},
		{name: "references", want: "refused: references ", change: func(t *testing.T, r string) {
			drkWrite(t, r+"/etc/sudoers.d/alpha", "ataniq-dev-w01 ALL=(ALL) ALL\n", 0o644)
		}},
		{name: "references - the gate peers", want: "refused: references ", change: func(t *testing.T, r string) {
			drkReplace(t, r+"/etc/ataniq-devlaunch/render-gate-peers", "user=ataniq-dev-w02", "user=ataniq-dev-w01")
		}},
		{name: "workspace-parent", want: "refused: workspace-parent ", change: func(t *testing.T, r string) {
			drkFact(t, r, "/srv 1000 1000 - - -")
		}},
		{name: "workspace-parent - a link", want: "refused: workspace-parent ", change: func(t *testing.T, r string) {
			if err := os.Rename(r+drkWS, r+"/srv/moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(r+"/srv/moved", r+drkWS); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "upstream-parent", want: "refused: upstream-parent ", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, drkUp, "/srv/devlaunch-sample", 1))
		}},
		{name: "upstream-parent - the inputs folder", want: "refused: upstream-parent ", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, drkUp, drkInputs, 1))
		}},
		{name: "upstream-form - one component", want: "refused: upstream-form the upstream /opt has fewer than three components", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, drkUp, "/opt", 1))
		}},
		{name: "upstream-parent - usr", want: "refused: upstream-parent the upstream /usr is, holds or lies in /usr/lib/ataniq-devlaunch\n", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, drkUp, "/usr", 1))
		}},
		{name: "upstream-form - a shared folder", want: "refused: upstream-form the last component of the upstream /srv/devlaunch-sample/upstream is not alpha", change: func(t *testing.T, r string) {
			drkSetWord(t, r, strings.Replace(drkWordText, drkUp, "/srv/devlaunch-sample/upstream", 1))
		}},
		{name: "upstream-form - no repository", want: "refused: upstream-form the upstream " + drkUp + " has not the form of a repository", change: func(t *testing.T, r string) {
			_ = os.Remove(r + drkUp + "/HEAD")
		}},
		{name: "upstream-form - HEAD a link", want: "refused: upstream-form the upstream " + drkUp + " has not the form of a repository", change: func(t *testing.T, r string) {
			_ = os.Remove(r + drkUp + "/HEAD")
			if err := os.Symlink(r+"/tmp/root-file", r+drkUp+"/HEAD"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "tools", want: "refused: tools sha256sum ", opts: drkOpts{omit: []string{"sha256sum"}}},
		{name: "plan-changed", want: "refused: plan-changed the plan changed since you read it", args: []string{"--confirm", strings.Repeat("0", 64)}},
		{name: "sample - a stand-in missing", want: "refused: sample ", change: func(t *testing.T, r string) { _ = os.Remove(r + "/tools/getent") }},
		{name: "sample - no mark", want: "refused: sample ", change: func(t *testing.T, r string) { _ = os.Remove(r + "/.remove-kit-sample") }},
		{name: "inputs-parent - a link", want: "refused: inputs-parent " + drkInputs + "/alpha is not a folder", change: func(t *testing.T, r string) {
			if err := os.Rename(r+drkInputs+"/alpha", r+"/srv/inputs-moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(r+"/srv/inputs-moved", r+drkInputs+"/alpha"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "inputs-parent - writable by group", want: "refused: inputs-parent " + drkInputs + " is not root's", change: func(t *testing.T, r string) {
			drkFact(t, r, drkInputs+" 0 0 775 - -")
		}},
		{name: "sample - a link on the way", want: "refused: sample a link lies on the way from ROOT to /var/lib", change: func(t *testing.T, r string) {
			out := t.TempDir()
			drkWrite(t, out+"/var/tmp/o921_921_outside", "outside\n", 0o644)
			if err := os.Chmod(r+"/var/tmp", 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(r + "/var"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(out+"/var", r+"/var"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if drkRead(t, out+"/var/tmp/o921_921_outside") != "outside\n" {
					t.Errorf("the file outside ROOT changed")
				}
			})
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, r := drkSample(t, drkOpts{})
			p := drkPath(t, c.opts)
			if c.change != nil {
				c.change(t, r)
			}
			before := drkSnap(t, r)
			args := []string{"--self-test", "run", r, "--project", "alpha"}
			if len(c.args) > 0 && c.args[0] == "--project" {
				args = append([]string{"--self-test", "run", r}, c.args...)
			} else {
				args = append(args, c.args...)
			}
			out, code := drkRun(t, p, args...)
			answer := out
			if c.name == "plan-changed" {
				// The plan is printed first, the refusal is its last line.
				answer = out[strings.LastIndex(strings.TrimSuffix(out, "\n"), "\n")+1:]
			}
			if code != 2 || !strings.HasPrefix(answer, c.want) {
				t.Errorf("exit %d, want 2 and %q:\n%s", code, c.want, out)
			}
			if after := drkSnap(t, r); !mapsEqual(before, after) {
				t.Errorf("the refusal changed the sample")
			}
			p.check(t, "a refusal", true)
			if strings.ContainsRune(out, 0x1b) {
				t.Errorf("the refusal prints a control byte:\n%q", out)
			}
			if c.name == "runtime-files" {
				for _, s := range []string{"ataniqd-devlaunch admin retire --project alpha", "a reboot is the only other way"} {
					if !strings.Contains(out, s) {
						t.Errorf("the runtime-files refusal does not say %q", s)
					}
				}
			}
			if c.name == "references - the gate peers" && !strings.Contains(out, drkGate) {
				t.Errorf("the gate peers refusal does not say %q:\n%s", drkGate, out)
			}
			if strings.HasPrefix(c.name, "foreign-files - a mount") && strings.Contains(out, drkWS+"/") {
				t.Errorf("the mount refusal prints a path below the workspace:\n%s", out)
			}
		})
	}
	t.Run("not-root", func(t *testing.T) {
		p := drkPath(t, drkOpts{})
		out, code := drkRun(t, p, "--run", "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: not-root ") {
			t.Errorf("--run as a user exited %d:\n%s", code, out)
		}
		if c, u := drkLines(p.called), drkLines(p.used); len(c)+len(u) != 0 {
			t.Errorf("--run as a user ran a program of the test's PATH: %q %q", c, u)
		}
	})
}

// TestDevLaunchRemoveKitCron: a cron table or a cron script that names an account
// refuses, each place on its own; one that names another account does not.
func TestDevLaunchRemoveKitCron(t *testing.T) {
	dlakUnprivileged(t)
	files := []string{"/etc/crontab", "/etc/cron.d/job", "/etc/cron.hourly/job", "/etc/cron.daily/job", "/etc/cron.weekly/job", "/etc/cron.monthly/job", "/etc/cron.yearly/job", "/etc/anacrontab"}
	p, r := drkSample(t, drkOpts{})
	for _, f := range files {
		drkWrite(t, r+f, "0 4 * * * ataniq-dev-w02 /usr/bin/true\n1 4 * * * xataniq-dev-w01 /usr/bin/true\n", 0o644)
	}
	drkPlan(t, p, r)
	for i, f := range files {
		old := drkRead(t, r+f)
		drkWrite(t, r+f, "0 4 * * * ataniq-dev-"+[]string{"h01", "w01"}[i%2]+" /usr/bin/true\n", 0o644)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: references ") || !strings.HasSuffix(out, ":\n  "+f+"\n") {
			t.Errorf("%s: exit %d:\n%s", f, code, out)
		}
		drkWrite(t, r+f, old, 0o644)
	}
	drkApply(t, p, r)
	p.check(t, "the runs", true)
}

// TestDevLaunchRemoveKitCronLinks: a link in a cron folder is read through the
// link. One that leads to no regular file of root's refuses, in every folder.
func TestDevLaunchRemoveKitCronLinks(t *testing.T) {
	dlakUnprivileged(t)
	folders := []string{"/etc/cron.d", "/etc/cron.hourly", "/etc/cron.daily", "/etc/cron.weekly", "/etc/cron.monthly", "/etc/cron.yearly"}
	const target = "/usr/share/job"
	link := func(t *testing.T, r, to, from string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(r+from), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, r+from); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(t *testing.T, p drkPlain, r, want string) {
		t.Helper()
		before := drkSnap(t, r)
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha"); code != 2 || out != want {
			t.Errorf("exit %d, want 2 and %q:\n%s", code, want, out)
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("the refusal changed the sample")
		}
		p.check(t, "the refusal", true)
	}
	const (
		names = "refused: references these files name an account of alpha; remove the entries by hand:\n"
		bad   = "refused: references these links of the cron folders lead to no regular file of root's; remove them or repair them by hand:\n"
	)
	t.Run("a good target", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		var all string
		for _, f := range folders {
			link(t, r, r+target, f+"/job")
			all += "  " + f + "/job\n"
		}
		drkWrite(t, r+target, "0 4 * * * ataniq-dev-w01\n", 0o644)
		refused(t, p, r, names+all)
		drkWrite(t, r+target, "0 4 * * * ataniq-dev-w02 xataniq-dev-w01\n", 0o644)
		drkApply(t, p, r)
		p.check(t, "the removal", true)
	})
	for _, c := range []struct {
		name string
		make func(t *testing.T, r string)
	}{
		{"nothing", func(t *testing.T, r string) {}},
		{"a folder", func(t *testing.T, r string) { drkWrite(t, r+target+"/job", "", 0o644) }},
		{"another account's file", func(t *testing.T, r string) {
			drkWrite(t, r+target, "", 0o644)
			drkFact(t, r, target+" 1000 - - - -")
		}},
	} {
		t.Run("to "+c.name, func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			c.make(t, r)
			for _, f := range folders {
				link(t, r, r+target, f+"/job")
				refused(t, p, r, bad+"  "+f+"/job\n")
				if err := os.Remove(r + f + "/job"); err != nil {
					t.Fatal(err)
				}
			}
			drkPlan(t, p, r)
		})
	}
	t.Run("a file that cannot be read", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkWrite(t, r+target, "", 0o644)
		if err := os.Chmod(r+target, 0); err != nil {
			t.Fatal(err)
		}
		link(t, r, r+target, "/etc/cron.daily/job")
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: references ") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
	t.Run("out of the sample", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		for _, to := range []string{"/nowhere", "../job", r + "/../job"} {
			link(t, r, to, "/etc/cron.daily/job")
			if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha"); code != 2 || !strings.HasPrefix(out, "refused: sample a link of the sample leads ") {
				t.Errorf("a link to %q: exit %d:\n%s", to, code, out)
			}
			if err := os.Remove(r + "/etc/cron.daily/job"); err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("the host's line", func(t *testing.T) {
		// Only the sample's body runs here: the host's follows the link.
		host := `    FACT=$(stat -L -c '%u %g %a %h %s %Y %F' -- "$1" 2> /dev/null) || FACT=absent`
		if n := strings.Count(drkText(t), "\n"+host+"\n"); n != 1 {
			t.Errorf("the kit has the line %q %d times, want once", host, n)
		}
	})
}

func TestDevLaunchRemoveKitPlanDigest(t *testing.T) {
	dlakUnprivileged(t)
	p, r := drkSample(t, drkOpts{})
	before := drkSnap(t, r)
	a, d := drkPlan(t, p, r)
	b, d2 := drkPlan(t, p, r)
	if a != b || d != d2 {
		t.Errorf("the plan differs for the same sample:\n%s\nand\n%s", a, b)
	}
	if after := drkSnap(t, r); !mapsEqual(before, after) {
		t.Errorf("a plan without --confirm changed the sample")
	}
	for _, s := range []string{"line: " + drkRead(t, filepath.Join(root(t), drkSamples, "sample/projects"))[:strings.Index(drkRead(t, filepath.Join(root(t), drkSamples, "sample/projects")), "\n")],
		"  run: rm -rf --one-file-system -- " + drkWS + "\n", "  run: rm -rf --one-file-system -- " + drkUp + "\n",
		"word: upstream " + drkUp + "\n", "word time: 1699999940\n", "step 9 recordings: do\n",
		"  run: rm -f -- " + drkSwitch + "/capture/alpha " + drkSwitch + "/alpha\n", "  run: rm -rf --one-file-system -- " + drkRec + "/alpha\n",
		"search pruned: " + drkRec + "/alpha\n", "  note: " + drkUnseen + "\n",
		"skipped nfs4 /mnt/share\n"} {
		if !strings.Contains(a, s) {
			t.Errorf("the plan does not print %q:\n%s", s, a)
		}
	}
	wrong := func(what, digest string) {
		t.Helper()
		before := drkSnap(t, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", digest)
		if code != 2 || !strings.Contains(out, "refused: plan-changed the plan changed since you read it") {
			t.Errorf("%s: exit %d:\n%s", what, code, out)
		}
		if after := drkSnap(t, r); !mapsEqual(before, after) {
			t.Errorf("%s changed the sample", what)
		}
	}
	wrong("a wrong digest", strings.Repeat("a", 64))
	drkSetWord(t, r, strings.Replace(drkWordText, "recordings delete", "recordings keep", 1))
	_, d3 := drkPlan(t, p, r)
	if d3 == d {
		t.Errorf("a changed word leaves the digest")
	}
	wrong("the digest before the word changed", d)
	drkWrite(t, r+"/tmp/o921_921_new", "", 0o644)
	_, d4 := drkPlan(t, p, r)
	if d4 == d3 {
		t.Errorf("a new temporary file leaves the digest")
	}
	wrong("the digest before the new temporary file", d3)
	drkReplace(t, r+drkProj, "workspace="+drkWS+" ", "workspace="+drkWS+"-moved ")
	if err := os.Rename(r+drkWS, r+drkWS+"-moved"); err != nil {
		t.Fatal(err)
	}
	_, d5 := drkPlan(t, p, r)
	if d5 == d4 {
		t.Errorf("a changed workspace member leaves the digest")
	}
	wrong("the digest before the workspace member changed", d4)
	p.check(t, "the plans", true)
}

func TestDevLaunchRemoveKitApply(t *testing.T) {
	dlakUnprivileged(t)
	t.Run("Fresh", func(t *testing.T) {
		r := drkRoot(t)
		p := drkPath(t, drkOpts{calls: r + "/tools/calls"})
		out, code := drkRun(t, p, "--self-test", "apply", r)
		if code != 0 || !regexp.MustCompile(`\nself-test apply: [0-9]+ checks passed\n\z`).MatchString(out) {
			t.Fatalf("--self-test apply exited %d:\n%s", code, out)
		}
		p.check(t, "--self-test apply", true)
		calls := drkLines(r + "/tools/calls")
		in := drkInputs + "/alpha/"
		order := []string{
			"mv -f -T -- " + r + in + ".lead.removing.remove-kit-new " + r + in + "lead.removing",
			"rm -f -- " + r + in + "lead.provisioned",
			"rm -f -- " + r + in + "lead.json " + r + in + "lead.lock",
			"rm -rf --one-file-system -- " + r + in + "lead.d",
			"mv -f -T -- " + r + "/etc/ataniq-devlaunch/launcher/.projects.remove-kit-new " + r + drkProj,
			"rm -rf --one-file-system -- " + r + drkWS,
			"rm -rf --one-file-system -- " + r + drkUp,
			"rm -f -- " + r + drkSwitch + "/capture/alpha " + r + drkSwitch + "/alpha",
			"rm -rf --one-file-system -- " + r + drkRec + "/alpha",
			"find " + r + "/tmp -xdev -depth ( -name o911_* -o -name o921_* -o -name o*_911_* -o -name o*_921_* ) ! -type d -execdir rm -f -- {} ;",
			"find " + r + "/tmp -xdev -depth ( -name o911_* -o -name o921_* -o -name o*_911_* -o -name o*_921_* ) -type d -execdir rmdir -- {} ;",
			"userdel ataniq-dev-h01",
			"userdel ataniq-dev-w01",
			"groupdel ataniq-dev-h01",
			"groupdel ataniq-dev-w01",
			"mv -f -T -- " + r + in + ".lead.removed.remove-kit-new " + r + in + "lead.removed",
			"rm -f -- " + r + in + "lead.remove",
			"rm -f -- " + r + in + "lead.removing",
		}
		last := -1
		for _, o := range order {
			i := slices.Index(calls, o)
			if i < 0 {
				t.Errorf("the stubs saw no %q", o)
				continue
			}
			if i < last {
				t.Errorf("%q comes before the step before it", o)
			}
			last = i
		}
		if got, want := drkRead(t, r+drkProj), drkRead(t, filepath.Join(root(t), drkSamples, "golden/projects.after")); got != want {
			t.Errorf("the projects file is %q, want %q", got, want)
		}
		for _, gone := range []string{drkWS, drkUp, in + "lead.removing", in + "lead.remove", in + "lead.d", "/tmp/o921_921_note", "/tmp/o911_911_dir", "/tmp/o921_921_split\nroot-file"} {
			if _, err := os.Lstat(r + gone); err == nil {
				t.Errorf("%s is left", gone)
			}
		}
		if info, err := os.Lstat(r + in + "lead.removed"); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			t.Errorf("the mark is not an empty file: %v", err)
		}
		if got := drkRead(t, r+"/tmp/root-file"); got != "root's\n" {
			t.Errorf("the temporary file whose name a hit's second half spells is %q", got)
		}
		if strings.Contains(out, " /tmp/root-file\n") || strings.Contains(out, "\nroot-file") {
			t.Errorf("the output lists /tmp/root-file:\n%s", out)
		}
		for _, f := range []string{"/etc/passwd", "/etc/group"} {
			if s := drkRead(t, r+f); strings.Contains(s, "ataniq-dev-h01") || strings.Contains(s, "ataniq-dev-w01") || !strings.Contains(s, "ataniq-dev-w02") {
				t.Errorf("%s after the apply:\n%s", f, s)
			}
		}
		if !strings.Contains(out, "removed: alpha\n"+drkStays+"\n"+drkAgeOff+"\n") {
			t.Errorf("the apply does not end with the removal and the two sentences:\n%s", out)
		}
		if strings.Contains(out, drkWS+"/") || strings.Contains(out, drkUp+"/") || strings.Contains(out, drkBetaWS+"/") {
			t.Errorf("the apply printed a name below a workspace or the upstream:\n%s", out)
		}
	})
	t.Run("AStandInOnTheCallersPATH", func(t *testing.T) {
		// A stand-in for rm first on the PATH of the test's own process, as a
		// caller's shell may hold one: it runs the next rm on PATH. The
		// wrappers must not start it; it gives up after a few rounds, so a
		// wrapper that did would fail the apply rather than hang it.
		dir := t.TempDir()
		ran := filepath.Join(t.TempDir(), "ran")
		standIn := "printf '%s\\n' \"rm $*\" >> '" + ran + "'\n" +
			"n=${DRK_STANDIN_ROUND:-0}\n" +
			"if [ \"$n\" -ge 5 ]; then echo 'the stand-in for rm gives up' >&2; exit 1; fi\n" +
			"DRK_STANDIN_ROUND=$((n + 1))\nexport DRK_STANDIN_ROUND\n" +
			"_ifs=$IFS\nIFS=:\nfor d in $PATH; do\n" +
			"  IFS=$_ifs\n" +
			"  if [ \"$d\" != '" + dir + "' ] && [ -f \"$d/rm\" ] && [ -x \"$d/rm\" ]; then exec \"$d/rm\" \"$@\"; fi\n" +
			"done\necho 'the stand-in for rm finds no next rm' >&2\nexit 127\n"
		if err := os.WriteFile(filepath.Join(dir, "rm"), []byte(testShebang+standIn), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		r := drkRoot(t)
		p := drkPath(t, drkOpts{calls: r + "/tools/calls"})
		out, code := drkRun(t, p, "--self-test", "apply", r)
		if code != 0 || !regexp.MustCompile(`\nself-test apply: [0-9]+ checks passed\n\z`).MatchString(out) {
			t.Fatalf("--self-test apply with a stand-in for rm on the caller's PATH exited %d:\n%s", code, out)
		}
		p.check(t, "--self-test apply", true)
		if _, err := os.Lstat(ran); err == nil {
			t.Errorf("a wrapper started the caller's stand-in for rm: %q", drkLines(ran))
		}
	})
	t.Run("TheLastProject", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		s := drkRead(t, r+drkProj)
		drkWrite(t, r+drkProj, s[:strings.Index(s, "\n")+1], 0o644)
		// Without its line beta's workspace is no project's: the file of
		// alpha's number in it would be a hit.
		if err := os.Remove(r + drkBetaWS + "/o921_921_stray"); err != nil {
			t.Fatal(err)
		}
		drkApply(t, p, r)
		if got, want := drkRead(t, r+drkProj), drkRead(t, filepath.Join(root(t), drkSamples, "golden/projects.after-last")); got != want {
			t.Errorf("the projects file is %q, want %q", got, want)
		}
	})
	t.Run("AWorkspaceThatStays", func(t *testing.T) {
		// rm fails on the workspace and names a file below it: the kit
		// prints its exit status alone.
		r := drkRoot(t)
		hook := "for a; do if [ \"$a\" = '" + r + drkWS + "' ]; then echo \"rm: cannot remove '$a/state/o921_921_secret-name': Permission denied\" >&2; exit 1; fi; done\n"
		p := drkPath(t, drkOpts{hook: map[string]string{"rm": hook}})
		if out, code := drkRun(t, p, "--self-test", "tree", r); code != 0 {
			t.Fatalf("tree: %d %s", code, out)
		}
		_, d := drkPlan(t, p, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\nthe workspace could not be removed whole (rm exit 1)\nfailed step 7: ") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		if strings.Contains(out, "secret-name") || strings.Contains(out, drkWS+"/") {
			t.Errorf("a name below the workspace reached the output:\n%s", out)
		}
		if !strings.Contains(out, "applied before it: 1 2 3 4 5 6\n") || !strings.Contains(out, "The same command plans the rest") {
			t.Errorf("the failure does not name the steps applied and the way on:\n%s", out)
		}
	})
	t.Run("TheLastProjectContinued", func(t *testing.T) {
		// A run stopped after step 5 of the last project leaves the
		// launcher's comment alone: the record carries the rest.
		p, r := drkSample(t, drkOpts{})
		s := drkRead(t, r+drkProj)
		drkWrite(t, r+drkProj, s[:strings.Index(s, "\n")+1], 0o644)
		if err := os.Remove(r + drkBetaWS + "/o921_921_stray"); err != nil {
			t.Fatal(err)
		}
		_, d := drkPlan(t, p, r)
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", "5"); code != 1 {
			t.Fatalf("the stopped apply exited %d:\n%s", code, out)
		}
		plan, _ := drkPlan(t, p, r)
		if !strings.Contains(plan, "line source: the record\n") {
			t.Errorf("the plan after the last line is gone does not read the record:\n%s", plan)
		}
		drkApply(t, p, r)
		if got := drkRead(t, r+drkProj); got != "# no project\n" {
			t.Errorf("the projects file is %q", got)
		}
	})
	t.Run("AnAlikeName", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		line := "project=alpha-2 holder=ataniq-dev-h03:9110:9110 workload=ataniq-dev-w03:9210:9210 workspace=" + drkWS + "-2 memory=4294967296 swap=0 tasks=512\n"
		drkWrite(t, r+drkProj, drkRead(t, r+drkProj)+line, 0o644)
		drkWrite(t, r+drkWS+"-2/o9210_9210_work", "alpha-2's\n", 0o644)
		drkWrite(t, r+"/etc/passwd", drkRead(t, r+"/etc/passwd")+"ataniq-dev-h03:x:9110:9110::/:/usr/sbin/nologin\nataniq-dev-w03:x:9210:9210::/:/usr/sbin/nologin\n", 0o644)
		drkWrite(t, r+"/etc/group", drkRead(t, r+"/etc/group")+"ataniq-dev-h03:x:9110:\nataniq-dev-w03:x:9210:\n", 0o644)
		status := "Name:\tlead\nUid:\t9210\t9210\t9210\t9210\nGid:\t9210\t9210\t9210\t9210\nGroups:\t9210\n"
		drkWrite(t, r+"/proc/5100/status", status, 0o644)
		drkWrite(t, r+"/facts/units", drkRead(t, r+"/facts/units")+"ataniq-dev-exchange-alpha-2.socket root\nataniq-dev-exchange-alpha-2@1-2-3.service ataniq-dev-w03\n"+
			"ataniq-dev-mail-alpha-2.socket root\nataniq-dev-mail-alpha-2@1-2-3.service ataniq-dev-w03\n", 0o644)
		// A mount in alpha-2's inputs folder is not one in alpha's.
		drkWrite(t, r+drkInputs+"/alpha-2/lead.d/managed-settings.json", "{}\n", 0o644)
		drkWrite(t, r+"/proc/self/mountinfo", drkRead(t, r+"/proc/self/mountinfo")+"40 21 0:40 / "+drkInputs+"/alpha-2/lead.d ro - tmpfs tmpfs ro\n", 0o644)
		inputs := drkBelow(drkSnap(t, r), drkInputs+"/alpha-2")
		drkApply(t, p, r)
		if got := drkBelow(drkSnap(t, r), drkInputs+"/alpha-2"); len(inputs) == 0 || !mapsEqual(inputs, got) {
			t.Errorf("alpha-2's inputs are\n%v\nwere\n%v", got, inputs)
		}
		if want := "systemctl list-units --all --full --plain --no-legend --no-pager ataniq-dev-exchange-alpha.socket ataniq-dev-exchange-alpha@* ataniq-dev-mail-alpha.socket ataniq-dev-mail-alpha@*"; !slices.Contains(drkLines(r+"/tools/calls"), want) {
			t.Errorf("the kit did not call %q", want)
		}
		if !strings.HasSuffix(drkRead(t, r+drkProj), line) || drkRead(t, r+drkWS+"-2/o9210_9210_work") != "alpha-2's\n" || drkRead(t, r+"/proc/5100/status") != status {
			t.Errorf("the removal of alpha touched alpha-2")
		}
		if s := drkRead(t, r+"/etc/passwd"); !strings.Contains(s, "ataniq-dev-w03:x:9210") {
			t.Errorf("the removal of alpha took alpha-2's account")
		}
	})
}

func TestDevLaunchRemoveKitResume(t *testing.T) {
	dlakUnprivileged(t)
	// Until the line is gone step 4 is made again, until the accounts are gone
	// steps 6 and 11 are, and step 13 always is.
	again := map[int]int{4: 5, 6: 12, 11: 12, 13: 14}
	for stop := 1; stop <= 13; stop++ {
		t.Run("after "+strconv.Itoa(stop), func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			_, d := drkPlan(t, p, r)
			out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", strconv.Itoa(stop))
			if code != 1 || !strings.Contains(out, "stopped after step "+strconv.Itoa(stop)+" (--stop-after)") {
				t.Fatalf("the stopped apply exited %d:\n%s", code, out)
			}
			plan, _ := drkPlan(t, p, r)
			st := drkStates(plan)
			for n := 1; n <= stop; n++ {
				want := "already"
				if stop < again[n] {
					want = "do"
				}
				if st[n] != want {
					t.Errorf("step %d is %q after a stop after step %d, want %q:\n%s", n, st[n], stop, want, plan)
				}
			}
			if st[14] != "do" || st[13] != "do" {
				t.Errorf("steps 13 and 14 are not left to do:\n%s", plan)
			}
			drkApply(t, p, r)
			if _, err := os.Stat(r + drkInputs + "/alpha/lead.removed"); err != nil {
				t.Errorf("the continued apply left no mark: %v", err)
			}
			p.check(t, "the continued apply", true)
		})
	}
	t.Run("OnlyTheCleanupIsLeft", func(t *testing.T) {
		// The mark and the record are there and the line is gone. A workspace
		// and an upstream at the old paths were made since, for all the kit
		// knows for a new project: the rest of the removal leaves both.
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{"rm": "for a; do case $a in */lead.remove) exit 1 ;; esac; done\n"}})
		out, code := drkRun(t, q, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\nfailed step 14: ") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		drkGone(t, r, drkWS, drkUp)
		drkWrite(t, r+drkWS+"/new", "a new project's\n", 0o644)
		drkWrite(t, r+drkUp+"/new", "a new project's\n", 0o644)
		plan, _ := drkPlan(t, p, r)
		st := drkStates(plan)
		for n := 1; n <= 13; n++ {
			if st[n] != "already" {
				t.Errorf("step %d is %q in the cleanup:\n%s", n, st[n], plan)
			}
		}
		if st[14] != "do" || !strings.Contains(plan, "\nupstream: "+drkUp+", there again: it stays\n") {
			t.Errorf("the cleanup does not leave the upstream, or step 14 is not left to do:\n%s", plan)
		}
		drkApply(t, p, r)
		for _, f := range []string{drkWS + "/new", drkUp + "/new"} {
			if got := drkRead(t, r+f); got != "a new project's\n" {
				t.Errorf("%s is %q after the cleanup", f, got)
			}
		}
		drkGone(t, r, drkInputs+"/alpha/lead.remove", drkInputs+"/alpha/lead.removing")
		p.check(t, "the cleanup", true)
	})
}

// TestDevLaunchRemoveKitCleanupLeavesAccounts: once the mark and the record are
// there and the line is gone, an account, a group, a process, a unit or a file
// of the old names or numbers was made since. The rest of the removal neither
// touches it nor stops at it. Without the mark every check and every deletion
// is as before.
func TestDevLaunchRemoveKitCleanupLeavesAccounts(t *testing.T) {
	dlakUnprivileged(t)
	const (
		mark   = drkInputs + "/alpha/lead.removed"
		record = drkInputs + "/alpha/lead.removing"
		word   = drkInputs + "/alpha/lead.remove"
		inTemp = "/tmp/o921_921_new"
		other  = "/srv/elsewhere/o911_911_new"
		users  = "ataniq-dev-h01:x:911:911::/:/usr/sbin/nologin\nataniq-dev-w01:x:921:921::/:/usr/sbin/nologin\n"
		groups = "ataniq-dev-h01:x:911:\nataniq-dev-w01:x:921:\n"
		note   = "  note: these have an old name and stay, each made since or a group that step 12 kept: "
	)
	add := func(t *testing.T, path, text string) { drkWrite(t, path, drkRead(t, path)+text, 0o644) }
	// marked is a sample whose removal stopped inside step 14, right after the
	// mark was written.
	marked := func(t *testing.T) (drkPlain, string) {
		t.Helper()
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{"rm": "for a; do case $a in */lead.remove) exit 1 ;; esac; done\n"}})
		if out, code := drkRun(t, q, "--self-test", "run", r, "--project", "alpha", "--confirm", d); code != 1 || !strings.Contains(out, "\nfailed step 14: ") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		for _, f := range []string{mark, record, word} {
			if _, err := os.Lstat(r + f); err != nil {
				t.Fatal(err)
			}
		}
		if s := drkRead(t, r+"/etc/passwd") + drkRead(t, r+"/etc/group") + drkRead(t, r+drkProj); strings.Contains(s, "ataniq-dev-h01") || strings.Contains(s, "ataniq-dev-w01") {
			t.Fatalf("the accounts or the line are left before the cleanup:\n%s", s)
		}
		return p, r
	}
	// cleans plans and applies the cleanup: the word and the record go and
	// nothing else in the sample changes.
	cleans := func(t *testing.T, p drkPlain, r, again string) {
		t.Helper()
		drkWrite(t, r+"/tools/calls", "", 0o644)
		p.reset(t)
		before := drkSnap(t, r)
		plan, _ := drkPlan(t, p, r)
		st := drkStates(plan)
		for n := 1; n <= 13; n++ {
			if st[n] != "already" {
				t.Errorf("step %d is %q in the cleanup", n, st[n])
			}
		}
		if n := strings.Count(plan, note); n != 1 || !strings.Contains(plan, "\n"+note+again+"\n") {
			t.Errorf("the plan has %d notes on an old name, want one, of %s", n, again)
		}
		_, last, _ := strings.Cut(plan, "\nstep 14 mark: do\n")
		if want := "  run: rm -f -- " + word + "\n  run: rm -f -- " + record + "\nplan sha256 "; !strings.HasPrefix(last, want) {
			t.Errorf("step 14 is not the removal of the word and the record alone")
		}
		if n := len(regexp.MustCompile(`\brm\b`).FindAllString(plan, -1)); n != 2 || strings.Contains(plan, "userdel") || strings.Contains(plan, "groupdel") || strings.Contains(plan, "rmdir") {
			t.Errorf("the plan has %d rm, want the 2 of step 14, or a userdel, a groupdel or an rmdir", n)
		}
		if t.Failed() {
			t.Logf("the plan:\n%s", plan)
		}
		drkApply(t, p, r)
		for _, c := range drkLines(r + "/tools/calls") {
			name, _, _ := strings.Cut(c, " ")
			if name != "getent" && c != "rm -f -- "+r+word && c != "rm -f -- "+r+record {
				t.Errorf("the cleanup called %q", c)
			}
		}
		after := drkSnap(t, r)
		for _, f := range []string{word, record} {
			f = strings.TrimPrefix(f, "/")
			if _, ok := before[f]; !ok {
				t.Fatalf("the listing before the cleanup has no %s", f)
			}
			delete(before, f)
		}
		if !mapsEqual(before, after) {
			t.Errorf("the cleanup changed more than the word and the record:\nbefore %v\nafter  %v", before, after)
		}
		p.check(t, "the cleanup", true)
	}
	const all = "the account ataniq-dev-h01, the account ataniq-dev-w01, the group ataniq-dev-h01, the group ataniq-dev-w01"
	t.Run("BothAccounts", func(t *testing.T) {
		p, r := marked(t)
		add(t, r+"/etc/passwd", users)
		add(t, r+"/etc/group", groups)
		drkWrite(t, r+inTemp, "new\n", 0o644)
		drkWrite(t, r+other, "new\n", 0o644)
		cleans(t, p, r, all)
		for _, f := range []string{inTemp, other} {
			if got := drkRead(t, r+f); got != "new\n" {
				t.Errorf("%s is %q after the cleanup", f, got)
			}
		}
	})
	t.Run("OnlyAGroup", func(t *testing.T) {
		p, r := marked(t)
		add(t, r+"/etc/group", "ataniq-dev-w01:x:921:\n")
		cleans(t, p, r, "the group ataniq-dev-w01")
	})
	t.Run("AnotherProjectAtWork", func(t *testing.T) {
		// Another project got the names, a number and the workspace's path and
		// runs: each of these is a refusal of a removal that is not over.
		p, r := marked(t)
		add(t, r+"/etc/passwd", "ataniq-dev-h01:x:913:913::/:/usr/sbin/nologin\nataniq-dev-w01:x:921:921::/:/usr/sbin/nologin\n")
		add(t, r+"/etc/group", "ataniq-dev-h01:x:913:\nataniq-dev-w01:x:921:ataniq-dev-h01\n")
		add(t, r+drkProj, "project=gamma holder=ataniq-dev-h01:913:913 workload=ataniq-dev-w01:921:921 workspace="+drkWS+" memory=4294967296 swap=0 tasks=512\n")
		add(t, r+"/facts/units", "ataniq-m2-1123456789abcdef0123456789abcdef-workload.service ataniq-dev-w01\n")
		add(t, r+"/etc/ataniq-devlaunch/render-gate-peers", "unit=ataniq-m2-*-workload.service user=ataniq-dev-w01\n")
		drkWrite(t, r+"/run/systemd/system/gamma.service", "[Service]\nUser=ataniq-dev-w01\n", 0o644)
		drkWrite(t, r+"/proc/5100/status", "Name:\tlead\nUid:\t921\t921\t921\t921\nGid:\t921\t921\t921\t921\nGroups:\t921\n", 0o644)
		drkWrite(t, r+drkRunDir+"/1123456789abcdef/o921_921_socket", "", 0o644)
		drkWrite(t, r+"/dev/pts/o921_921_3", "", 0o644)
		drkWrite(t, r+drkWS+"/o921_921_work", "gamma's\n", 0o644)
		cleans(t, p, r, all)
	})
	t.Run("WithoutTheMark", func(t *testing.T) {
		p, r := marked(t)
		add(t, r+"/etc/passwd", users)
		add(t, r+"/etc/group", groups)
		drkWrite(t, r+inTemp, "new\n", 0o644)
		drkWrite(t, r+other, "new\n", 0o644)
		if err := os.Remove(r + mark); err != nil {
			t.Fatal(err)
		}
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: foreign-files 1 files ") || !strings.HasSuffix(out, "\n  911:911 f "+other+"\n") {
			t.Errorf("a file outside the temporary folders: exit %d:\n%s", code, out)
		}
		if err := os.Remove(r + other); err != nil {
			t.Fatal(err)
		}
		plan, _ := drkPlan(t, p, r)
		st := drkStates(plan)
		for _, n := range []int{6, 10, 11, 12, 13, 14} {
			if st[n] != "do" {
				t.Errorf("step %d is %q without the mark:\n%s", n, st[n], plan)
			}
		}
		if strings.Contains(plan, note) || !strings.Contains(plan, "\n  run: userdel ataniq-dev-h01\n  run: userdel ataniq-dev-w01\n") {
			t.Errorf("the plan without the mark does not delete the accounts:\n%s", plan)
		}
		drkWrite(t, r+"/tools/calls", "", 0o644)
		drkApply(t, p, r)
		calls := drkLines(r + "/tools/calls")
		for _, c := range []string{"userdel ataniq-dev-h01", "userdel ataniq-dev-w01", "groupdel ataniq-dev-h01", "groupdel ataniq-dev-w01"} {
			if !slices.Contains(calls, c) {
				t.Errorf("the apply without the mark did not call %q", c)
			}
		}
		drkGone(t, r, inTemp, word, record)
		if _, err := os.Lstat(r + mark); err != nil {
			t.Errorf("the apply left no mark: %v", err)
		}
	})
}

func TestDevLaunchRemoveKitRecheckKeepsTheLine(t *testing.T) {
	dlakUnprivileged(t)
	r := drkRoot(t)
	hook := "for a; do case $a in */lead.d) printf '%s\\n' 'ataniq-m2-00112233445566778899aabbccddeeff-workload.service ataniq-dev-w01' >> '" + r + "/facts/units' ;; esac; done\n"
	p := drkPath(t, drkOpts{hook: map[string]string{"rm": hook}})
	if out, code := drkRun(t, p, "--self-test", "tree", r); code != 0 {
		t.Fatalf("tree: %d %s", code, out)
	}
	projects := drkRead(t, r+drkProj)
	_, d := drkPlan(t, p, r)
	out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
	if code != 1 || !strings.Contains(out, "stopped at step 4: ") || !strings.Contains(out, "applied before it: 1 2 3\n") {
		t.Fatalf("the apply with a new unit exited %d:\n%s", code, out)
	}
	if got := drkRead(t, r+drkProj); got != projects {
		t.Errorf("the projects file changed although step 4 stopped the run")
	}
	if _, err := os.Stat(r + drkWS); err != nil {
		t.Errorf("the workspace is gone although step 4 stopped the run")
	}
}

func TestDevLaunchRemoveKitSearchPrunes(t *testing.T) {
	dlakUnprivileged(t)
	t.Run("ThePlan", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		for i := 1; i <= 51; i++ {
			drkWrite(t, r+"/var/tmp/o921_921_h"+strconv.Itoa(100+i), "", 0o644)
		}
		// The first hits printed are those of /var/tmp, which the search of
		// the root mount meets first.
		drkWrite(t, r+"/var/tmp/o921_921_caf\xc3\xa9", "", 0o644)
		out, _ := drkPlan(t, p, r)
		for _, bad := range []string{drkWS + "/", drkUp + "/", drkBetaWS + "/"} {
			if strings.Contains(out, bad) {
				t.Errorf("the plan prints a path below %s:\n%s", bad, out)
			}
		}
		if !strings.Contains(out, "search: 58 hits of the two accounts") {
			t.Errorf("the plan does not print the total:\n%s", out)
		}
		if !strings.Contains(out, "\n  and 8 more\n") {
			t.Errorf("the plan does not count the hits past %d:\n%s", 50, out)
		}
		if !strings.Contains(out, "921:921 f /var/tmp/o921_921_caf??\n") {
			t.Errorf("odd bytes of a name are not replaced:\n%s", out)
		}
		drkStartPoints(t, p, r)
	})
	t.Run("AFolderOutsideTheTemporaryFolders", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkWrite(t, r+"/var/lib/o921_921_rec/o921_921_one", "", 0o644)
		drkWrite(t, r+"/var/lib/o921_921_rec/sub/o921_921_two", "", 0o644)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: foreign-files 1 files") {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		if strings.Count(out, "921:921 d /var/lib/o921_921_rec\n") != 1 || strings.Contains(out, "/var/lib/o921_921_rec/") {
			t.Errorf("the folder is not printed once alone:\n%s", out)
		}
		drkStartPoints(t, p, r)
	})
	t.Run("AFolderWithoutAnOwner", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkWrite(t, r+"/var/lib/orphan_dir/orphan_inner", "", 0o644)
		drkWrite(t, r+"/var/lib/orphan_dir/sub/orphan_two", "", 0o644)
		out := drkApply(t, p, r)
		if !strings.Contains(out, "note: 2 files without an owner or a group\n") {
			t.Errorf("the note does not count the old file and the folder:\n%s", out)
		}
		if strings.Count(out, "-:- d /var/lib/orphan_dir\n") != 1 || strings.Contains(out, "/var/lib/orphan_dir/") {
			t.Errorf("the folder without an owner is not printed once alone:\n%s", out)
		}
		drkStartPoints(t, p, r)
	})
	t.Run("ThePredicate", func(t *testing.T) {
		s := drkText(t)
		g := regexp.MustCompile(`(?m)^ +search\) PRED=\$\(words (.*)\) ;;$`).FindAllStringSubmatch(s, -1)
		if len(g) != 2 {
			t.Fatalf("the kit has %d search predicates, want the sample's and the host's", len(g))
		}
		host := strings.NewReplacer(`"$S_HUID"`, "H", `"$S_WUID"`, "W", `"$S_HGID"`, "HG", `"$S_WGID"`, "WG").Replace(g[1][1])
		if host != `\( -uid H -o -uid W -o -gid HG -o -gid WG \)` {
			t.Errorf("the host's predicate is %s", host)
		}
		if n := strings.Count(s, "PRED=$("); n != 4 {
			t.Errorf("PRED is built in %d places, want the two bodies of the two predicates", n)
		}
	})
}

// Root may be refused the look at a desktop session's user-space mount points.
// The search accepts exactly that refusal: it still finds the files beside
// them, and any other line, point, status or silence of find stops the plan.
func TestDevLaunchRemoveKitUserSpaceMountPoints(t *testing.T) {
	dlakUnprivileged(t)
	bin := drkReal(drkFixed(t), "find")
	if bin == "" {
		t.Skip("no find in the kit's folders")
	}
	const (
		run   = "/run/user/1000"
		none  = "refused: foreign-files the search of the mount " + run + " did not finish"
		doc   = "find: 'ROOT" + run + "/doc': Permission denied\n"
		gvfs  = "find: 'ROOT" + run + "/gvfs': Permission denied\n"
		other = "find: 'ROOT" + run + "/other': Permission denied\n"
	)
	for _, c := range []struct {
		name, stderr, status, fs, want string
		hit                            bool
	}{
		{name: "both points", stderr: doc + gvfs, status: "1", fs: "fuse.portal"},
		{name: "a plain fuse point", stderr: doc, status: "1", fs: "fuse"},
		{name: "a file beside them", stderr: doc + gvfs, status: "1", fs: "fuse.portal", hit: true, want: "refused: foreign-files 1 files "},
		{name: "another folder too", stderr: doc + other, status: "1", fs: "fuse.portal", want: none},
		{name: "another folder alone", stderr: other, status: "1", fs: "fuse.portal", want: none},
		{name: "another error of a point", stderr: "find: 'ROOT" + run + "/doc': Input/output error\n", status: "1", fs: "fuse.portal", want: none},
		{name: "a longer line", stderr: "x" + doc, status: "1", fs: "fuse.portal", want: none},
		{name: "an empty line", stderr: doc + "\n" + gvfs, status: "1", fs: "fuse.portal", want: none},
		{name: "another status", stderr: doc, status: "2", fs: "fuse.portal", want: none},
		{name: "no line", status: "1", fs: "fuse.portal", want: none},
		{name: "a network mount", stderr: doc, status: "1", fs: "nfs4", want: none},
		{name: "a searched mount", stderr: doc, status: "1", fs: "tmpfs", want: none},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := drkRoot(t)
			hook := "if [ \"$2\" = '" + r + run + "' ]; then '" + bin + "' \"$@\"\ncat '" + r + "/tools/stderr' >&2\nexit " + c.status + "\nfi\n"
			p := drkPath(t, drkOpts{hook: map[string]string{"find": hook}, calls: r + "/tools/calls"})
			if out, code := drkRun(t, p, "--self-test", "tree", r); code != 0 {
				t.Fatalf("tree: %d %s", code, out)
			}
			drkWrite(t, r+"/tools/stderr", strings.ReplaceAll(c.stderr, "ROOT", r), 0o644)
			for _, d := range []string{"doc", "gvfs", "other"} {
				if err := os.MkdirAll(r+run+"/"+d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			m := r + "/proc/self/mountinfo"
			drkWrite(t, m, drkRead(t, m)+"50 21 0:50 / "+run+" rw - tmpfs tmpfs rw\n"+
				"51 50 0:51 / "+run+"/doc rw - "+c.fs+" portal rw\n"+
				"52 50 0:52 / "+run+"/gvfs rw - fuse.gvfsd-fuse gvfsd-fuse rw\n", 0o644)
			if c.hit {
				drkWrite(t, r+run+"/o921_921_left", "", 0o644)
			}
			if c.want == "" {
				out, _ := drkPlan(t, p, r)
				if !strings.Contains(out, "skipped "+c.fs+" "+run+"/doc\n") || strings.Contains(out, "Permission denied") {
					t.Errorf("the plan does not list the point as skipped, or shows the refusal:\n%s", out)
				}
				drkApply(t, p, r)
				return
			}
			out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
			if code != 2 || !strings.Contains(out, c.want) {
				t.Fatalf("exit %d, want 2 with %q:\n%s", code, c.want, out)
			}
			if c.hit && !strings.Contains(out, "\n  921:921 f "+run+"/o921_921_left\n") {
				t.Errorf("the file beside the points is not named:\n%s", out)
			}
			if !c.hit && c.stderr != "" && !strings.Contains(out, strings.Split(strings.ReplaceAll(c.stderr, "ROOT", r), "\n")[0]) {
				t.Errorf("the error of find is not shown:\n%s", out)
			}
		})
	}
}

// drkStartPoints fails when a find started at or below the workspace, the
// upstream, another project's workspace or the recordings folder.
func drkStartPoints(t *testing.T, p drkPlain, r string) {
	t.Helper()
	for _, l := range drkLines(p.argv) {
		f := strings.Fields(l)
		if len(f) < 3 || f[0] != "find" || f[1] != "-P" {
			continue
		}
		for _, bad := range []string{drkWS, drkUp, drkBetaWS, drkRec} {
			if f[2] == r+bad || strings.HasPrefix(f[2], r+bad+"/") {
				t.Errorf("a find started at %s", f[2])
			}
		}
	}
}

func TestDevLaunchRemoveKitRuntimeFiles(t *testing.T) {
	dlakUnprivileged(t)
	below := func(t *testing.T, p drkPlain, r string) {
		t.Helper()
		for _, l := range drkLines(p.argv) {
			n, args, _ := strings.Cut(l, " ")
			if n != "find" && strings.Contains(args, r+drkRunDir) {
				t.Errorf("%s names the runtime folder: %q", n, l)
			}
		}
	}
	p, r := drkSample(t, drkOpts{})
	p.reset(t)
	drkWrite(t, r+drkRunDir+"/0123456789abcdef/o921_921_socket", "", 0o644)
	out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
	if code != 2 || !strings.HasPrefix(out, "refused: runtime-files ") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, s := range []string{"admin retire --project alpha", "reboot"} {
		if !strings.Contains(out, s) {
			t.Errorf("the refusal does not name %q:\n%s", s, out)
		}
	}
	if strings.Contains(strings.ToLower(out), "restart") {
		t.Errorf("the refusal suggests a restart:\n%s", out)
	}
	if _, err := os.Stat(r + drkRunDir + "/0123456789abcdef/o921_921_socket"); err != nil {
		t.Errorf("the runtime file is gone")
	}
	below(t, p, r)
	p2, r2 := drkSample(t, drkOpts{})
	p2.reset(t)
	drkApply(t, p2, r2)
	below(t, p2, r2)
	if _, err := os.Stat(r2 + drkRunDir + "/0123456789abcdef/state"); err != nil {
		t.Errorf("the apply removed below the runtime folder")
	}
}

func TestDevLaunchRemoveKitAccounts(t *testing.T) {
	dlakUnprivileged(t)
	t.Run("NamesOnly", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkReplace(t, r+"/etc/group", "ataniq-dev-w01:x:921:\n", "ataniq-dev-w01:x:921:ataniq-dev-h02\n")
		out := drkApply(t, p, r)
		if !strings.Contains(out, "kept: the group ataniq-dev-w01 has the members ataniq-dev-h02\n") {
			t.Errorf("the group with a member is not printed as kept:\n%s", out)
		}
		if !strings.Contains(drkRead(t, r+"/etc/group"), "ataniq-dev-w01:x:921:ataniq-dev-h02\n") {
			t.Errorf("the group with a member is gone")
		}
		n := 0
		for _, l := range drkLines(r + "/tools/calls") {
			f := strings.Fields(l)
			if len(f) == 0 || (f[0] != "userdel" && f[0] != "groupdel") {
				continue
			}
			n++
			if len(f) != 2 || strings.HasPrefix(f[1], "-") {
				t.Errorf("%q is not a call with a name only", l)
			}
		}
		if n != 3 {
			t.Errorf("%d calls of userdel and groupdel, want 3", n)
		}
		p.check(t, "the apply", true)
	})
	t.Run("ANumberAnotherAccountHolds", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkReplace(t, r+"/etc/passwd", "root:x:0:0::/root:/bin/sh\n", "root:x:0:0::/root:/bin/sh\nintruder:x:921:921::/:/usr/sbin/nologin\n")
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: account-mismatch ") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
	t.Run("StandInsOnly", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkApply(t, p, r)
		drkRun(t, p, "--self-test")
		p.check(t, "the self-test forms", true)
		var seen []string
		for _, l := range drkLines(r + "/tools/calls") {
			seen = append(seen, strings.Fields(l + " x")[0])
		}
		// The word says recordings delete: chown is the other choice's alone.
		for _, n := range drkHostTools {
			if got, want := slices.Contains(seen, n), n != "chown"; got != want {
				t.Errorf("the stand-in %s was called: %v, want %v", n, got, want)
			}
		}
	})
	t.Run("NoTools", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		if err := os.Rename(r+"/tools", r+"/tools.off"); err != nil {
			t.Fatal(err)
		}
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: sample ") {
			t.Errorf("exit %d:\n%s", code, out)
		}
	})
	t.Run("TheRootOfTheHost", func(t *testing.T) {
		p := drkPath(t, drkOpts{})
		for _, form := range [][]string{{"tree", "/"}, {"run", "/", "--project", "alpha"}, {"apply", "/"}} {
			out, code := drkRun(t, p, append([]string{"--self-test"}, form...)...)
			if code != 2 || !strings.HasPrefix(out, "refused: sample ") {
				t.Errorf("%v: exit %d:\n%s", form, code, out)
			}
		}
		if c, u := drkLines(p.called), drkLines(p.used); len(c) != 0 || slices.ContainsFunc(u, func(l string) bool { return l != "id" }) {
			t.Errorf("a refused root ran %q %q", c, u)
		}
	})
	t.Run("ThroughALink", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(r, link); err != nil {
			t.Fatal(err)
		}
		out, code := drkRun(t, p, "--self-test", "run", link, "--project", "alpha")
		if code != 3 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		for _, l := range drkLines(p.argv) {
			if strings.Contains(l, link) {
				t.Errorf("a program was given the link's path, not the canonical root: %q", l)
			}
		}
	})
	t.Run("AnEmptyPATHElement", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		for _, path := range []string{p.dir + "::/bin", p.dir + ":bin"} {
			cmd := exec.Command(testShPath, filepath.Join(root(t), drkScript), "--self-test", "run", r, "--project", "alpha")
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=" + path, "LC_ALL=C", "HOME=" + cmd.Dir, "TMPDIR=" + cmd.Dir}
			out, _ := cmd.CombinedOutput()
			if !strings.HasPrefix(string(out), "refused: sample PATH holds") {
				t.Errorf("PATH %q: %s", path, out)
			}
		}
	})
}

func TestDevLaunchRemoveKitNeverRuns(t *testing.T) {
	dlakUnprivileged(t)
	p, r := drkSample(t, drkOpts{})
	for _, args := range [][]string{
		{"--dry", "--project", "alpha"},
		{"--self-test"},
		{"--self-test", "run", r, "--project", "alpha"},
		{"--self-test", "run", r, "--project", "gamma"},
		{"--self-test", "run", r, "--project", "alpha", "--confirm", strings.Repeat("b", 64)},
		{"--self-test", "bogus"},
		{"--bogus"},
	} {
		drkRun(t, p, args...)
	}
	drkApply(t, p, r)
	r2 := drkRoot(t)
	drkRun(t, p, "--self-test", "apply", r2)
	p.check(t, "every mode", true)
	for _, l := range drkLines(p.argv) {
		f := strings.Fields(l)
		if len(f) > 1 && f[0] == "chmod" && !strings.HasPrefix(l, "chmod 0555 -- "+r) && !strings.HasPrefix(l, "chmod -R u+w -- "+r) &&
			!strings.HasPrefix(l, "chmod 0555 -- "+r2) && !strings.HasPrefix(l, "chmod -R u+w -- "+r2) {
			t.Errorf("chmod outside a sample's own forms: %q", l)
		}
	}
	for _, l := range drkLines(r + "/tools/calls") {
		f := strings.Fields(l)
		if len(f) > 1 && f[0] == "systemctl" && f[1] != "list-units" && f[1] != "show" {
			t.Errorf("systemctl with the verb %s", f[1])
		}
	}
	t.Run("RunAsAUser", func(t *testing.T) {
		q := drkPath(t, drkOpts{})
		for _, args := range [][]string{{"--run", "--project", "alpha"}, {"--run", "--project", "alpha", "--confirm", strings.Repeat("c", 64)}, {"--run", "--bogus"}} {
			out, code := drkRun(t, q, args...)
			if code != 2 || !strings.HasPrefix(out, "refused: not-root ") {
				t.Errorf("%v: exit %d:\n%s", args, code, out)
			}
		}
		if c, u := drkLines(q.called), drkLines(q.used); len(c)+len(u) != 0 {
			t.Errorf("--run as a user ran a stub: %q %q", c, u)
		}
	})
	t.Run("TheText", func(t *testing.T) {
		// The commands of exchange-off and mail-off are printed by dry_cmd, which only
		// prints; every other line is held to the list.
		const dry = "\ndry_cmd() { say \"    $1\"; }\n"
		printed := regexp.MustCompile(`(?m)^  dry_cmd "[^"]*"$`)
		s := drkText(t)
		if n := len(printed.FindAllString(s, -1)); n != 6 || strings.Count(s, "dry_cmd") != 8 || !strings.Contains(s, dry) {
			t.Errorf("the kit has %d lines of dry_cmd, want the six of dry_off and a dry_cmd that prints", n)
		}
		s = printed.ReplaceAllString(s, "")
		for _, re := range []string{`(?m)^\s*(git|ssh|sudo|su|runuser|chown|python3?|perl)\s`, `(?m)systemctl (start|stop|restart|enable|disable|reload|daemon-reload|kill)\b`,
			`(?m)(userdel|groupdel) -`} {
			if m := regexp.MustCompile(re).FindString(s); m != "" {
				t.Errorf("the kit's text holds %q", m)
			}
		}
	})
}

// drkRecordingNames are parts of the names and bytes of the sample's
// recordings: none of them may reach an output or, but for the stand-in of
// chown, a program.
var drkRecordingNames = []string{"20000101T", ".seg", "period-start", "0123456789abcdef0123456789abcdef", "_0001.txt", "sample bytes", "sample screen", drkRec + "/alpha/", drkRec + "/beta/"}

// drkLinks is the kit's sentence on a recording with a second link.
const drkLinks = drkRec + "/alpha holds a file with more than one link, and recordings keep would change the owner of that file under its other name too"

// drkNoGroup is the kit's refusal of recordings keep without the desk group.
const drkNoGroup = "desk-group the group ataniq-desk-dev does not exist: recordings keep gives " + drkRec + "/alpha to it"

// drkNoRecording fails when an output names a recording, or holds a line about
// the project's recordings folder that is not one of the kit's fixed lines.
func drkNoRecording(t *testing.T, what, out string) {
	t.Helper()
	for _, n := range drkRecordingNames {
		if strings.Contains(out, n) {
			t.Errorf("%s prints %q:\n%s", what, n, out)
		}
	}
	fixed := []string{
		"search pruned: " + drkRec + "/alpha",
		"  run: rm -rf --one-file-system -- " + drkRec + "/alpha",
		"  run: chown -R -h -P root:ataniq-desk-dev " + drkRec + "/alpha",
		"  recordings folder " + drkRec + "/alpha",
		"refused: recordings-parent " + drkRec + "/alpha is not a folder (a link is refused)",
		"refused: recordings-links " + drkLinks,
		"refused: " + drkNoGroup,
		drkLinks,
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, drkRec+"/alpha") && !strings.HasPrefix(l, "  9 recordings: ") && !strings.HasPrefix(l, "self-test: ok ") && !slices.Contains(fixed, l) {
			t.Errorf("%s prints another line about the recordings folder: %q", what, l)
		}
	}
}

// drkBelow are the entries of a snapshot at or below the host path DIR.
func drkBelow(snap map[string]string, dir string) map[string]string {
	dir = strings.TrimPrefix(dir, "/")
	m := map[string]string{}
	for k, v := range snap {
		if k == dir || strings.HasPrefix(k, dir+"/") {
			m[k] = v
		}
	}
	return m
}

// drkGone fails when a path of the sample is there.
func drkGone(t *testing.T, r string, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(r + p); err == nil {
			t.Errorf("%s is left", p)
		}
	}
}

func TestDevLaunchRemoveKitRecordingsDelete(t *testing.T) {
	dlakUnprivileged(t)
	t.Run("Whole", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkSetWord(t, r, drkWordText)
		before := drkSnap(t, r)
		p.reset(t)
		out := drkApply(t, p, r)
		drkGone(t, r, drkRec+"/alpha", drkSwitch+"/alpha", drkSwitch+"/capture/alpha")
		after := drkSnap(t, r)
		for _, stays := range []string{drkRec + "/beta", drkSwitch + "/beta", drkSwitch + "/capture/beta", drkAgeRule} {
			if b := drkBelow(before, stays); len(b) == 0 || !mapsEqual(b, drkBelow(after, stays)) {
				t.Errorf("%s changed:\n%v\nwas\n%v", stays, drkBelow(after, stays), b)
			}
		}
		folder := r + drkRec + "/alpha"
		whole := 0
		for _, l := range append(drkLines(p.argv), drkLines(r+"/tools/calls")...) {
			if strings.Contains(l, folder+"/") {
				t.Errorf("a program got a path below the recordings folder: %q", l)
			}
			if n, _, _ := strings.Cut(l, " "); strings.Contains(l, folder) && n != "find" && n != "stat" {
				if l != "rm -rf --one-file-system -- "+folder {
					t.Errorf("a program got the recordings folder: %q", l)
				}
				whole++
			}
		}
		if whole == 0 {
			t.Errorf("no rm got the recordings folder")
		}
		drkNoRecording(t, "the removal", out)
		p.check(t, "the removal", true)
	})
	t.Run("AFolderThatStays", func(t *testing.T) {
		r := drkRoot(t)
		hook := "for a; do if [ \"$a\" = '" + r + drkRec + "/alpha' ]; then echo \"rm: cannot remove '$a/20000101T000000.000Z.seg': Permission denied\" >&2; exit 1; fi; done\n"
		p := drkPath(t, drkOpts{hook: map[string]string{"rm": hook}})
		if out, code := drkRun(t, p, "--self-test", "tree", r); code != 0 {
			t.Fatalf("tree: %d %s", code, out)
		}
		_, d := drkPlan(t, p, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\nthe recordings folder could not be removed whole (rm exit 1)\nfailed step 9: ") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		drkNoRecording(t, "a removal that failed", out)
	})
}

func TestDevLaunchRemoveKitRecordingsKeep(t *testing.T) {
	dlakUnprivileged(t)
	word := strings.Replace(drkWordText, "recordings delete", "recordings keep", 1)
	owner := regexp.MustCompile(`/o[0-9]+_[0-9]+_`)
	// bare is a snapshot with the owners taken out of the names: in a sample
	// the name is the owner, which the stand-in of chown changes.
	bare := func(m map[string]string) map[string]string {
		b := map[string]string{}
		for k, v := range m {
			b[owner.ReplaceAllString(k, "/")] = v
		}
		return b
	}
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "InOneRun", true: "StoppedAfterTheStep"}[stop], func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			drkSetWord(t, r, word)
			folder := r + drkRec + "/alpha"
			links := map[string]string{"file-link": r + "/mnt/share/o921_921_remote", "folder-link": r + "/mnt/share"}
			for name, target := range links {
				if err := os.Symlink(target, folder+"/o911_911_"+name); err != nil {
					t.Fatal(err)
				}
			}
			before := drkSnap(t, r)
			plan, d := drkPlan(t, p, r)
			if !strings.Contains(plan, "\n  run: chown -R -h -P root:ataniq-desk-dev "+drkRec+"/alpha\n  note: "+drkKept+"\n") {
				t.Errorf("the plan does not print the chown and the sentence:\n%s", plan)
			}
			want := []string{"chown -R -h -P root:ataniq-desk-dev " + folder}
			if stop {
				out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", "9")
				if code != 1 {
					t.Fatalf("the stopped apply exited %d:\n%s", code, out)
				}
				want = append(want, want[0])
			}
			out := drkApply(t, p, r)
			after := drkSnap(t, r)
			if b, a := bare(drkBelow(before, drkRec+"/alpha")), bare(drkBelow(after, drkRec+"/alpha")); len(b) < 8 || !mapsEqual(b, a) {
				t.Errorf("the kept folder is\n%v\nwant\n%v", a, b)
			}
			for k := range drkBelow(after, drkRec+"/alpha") {
				if strings.Contains(k, "/o911_") || strings.Contains(k, "/o921_") {
					t.Errorf("%s still belongs to an account", k)
				}
			}
			for name, target := range links {
				if got, err := os.Readlink(folder + "/o0_931_" + name); err != nil || got != target {
					t.Errorf("the link %s leads to %q, want %q: %v", name, got, target, err)
				}
			}
			if !mapsEqual(drkBelow(before, "/mnt/share"), drkBelow(after, "/mnt/share")) {
				t.Errorf("the target of a link changed its owner: %v", drkBelow(after, "/mnt/share"))
			}
			for _, stays := range []string{drkRec + "/beta", drkSwitch + "/beta", drkSwitch + "/capture/beta", drkAgeRule} {
				if !mapsEqual(drkBelow(before, stays), drkBelow(after, stays)) {
					t.Errorf("%s changed", stays)
				}
			}
			drkGone(t, r, drkSwitch+"/alpha", drkSwitch+"/capture/alpha")
			var chowns []string
			for _, l := range drkLines(r + "/tools/calls") {
				if strings.HasPrefix(l, "chown ") {
					chowns = append(chowns, l)
				}
				if strings.HasPrefix(l, "rm ") && strings.Contains(l, folder) {
					t.Errorf("rm got the kept folder: %q", l)
				}
			}
			if !slices.Equal(chowns, want) {
				t.Errorf("the chown calls are %q, want %q", chowns, want)
			}
			drkNoRecording(t, "the plan and the apply", plan+out)
			p.check(t, "the apply", true)
		})
	}
	for _, name := range []string{"/o911_931_20000101T000000.000Z.seg", "/capture/0123456789abcdef0123456789abcdef/o911_911_0001.txt"} {
		t.Run("ASecondLink "+filepath.Base(filepath.Dir(name)), func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			drkSetWord(t, r, word)
			if err := os.Link(r+drkRec+"/alpha"+name, r+"/mnt/share/elsewhere"); err != nil {
				t.Fatal(err)
			}
			before := drkSnap(t, r)
			out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
			if code != 2 || out != "refused: recordings-links "+drkLinks+"\n" {
				t.Errorf("exit %d:\n%s", code, out)
			}
			if !mapsEqual(before, drkSnap(t, r)) {
				t.Errorf("the refusal changed the sample")
			}
			drkNoRecording(t, "the refusal", out)
			// To delete the folder takes one name away and changes no owner.
			drkSetWord(t, r, drkWordText)
			drkApply(t, p, r)
			drkGone(t, r, drkRec+"/alpha")
			if _, err := os.Lstat(r + "/mnt/share/elsewhere"); err != nil {
				t.Errorf("the other name is gone: %v", err)
			}
		})
	}
	t.Run("ASecondLinkAfterThePlan", func(t *testing.T) {
		// The link appears while step 9 removes the switches, after the plan
		// and its confirmation: the check right before the chown finds it.
		r := drkRoot(t)
		ln := drkReal(drkFixed(t), "ln")
		hook := "for a; do if [ \"$a\" = '" + r + drkSwitch + "/alpha' ]; then '" + ln + "' '" + r + drkRec + "/alpha/o911_931_period-start' '" + r + "/mnt/share/elsewhere'; fi; done\n"
		p := drkPath(t, drkOpts{hook: map[string]string{"rm": hook}})
		if out, code := drkRun(t, p, "--self-test", "tree", r); code != 0 {
			t.Fatalf("tree: %d %s", code, out)
		}
		drkSetWord(t, r, word)
		_, d := drkPlan(t, p, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\n"+drkLinks+"\nfailed step 9: ") {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if strings.Contains(drkRead(t, r+"/tools/calls"), "chown ") {
			t.Errorf("chown ran although a file has a second link")
		}
		drkNoRecording(t, "the failed apply", out)
	})
	t.Run("NoDeskGroup", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkSetWord(t, r, word)
		drkReplace(t, r+"/etc/group", "ataniq-desk-dev:x:931:\n", "")
		before := drkSnap(t, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || out != "refused: "+drkNoGroup+"\n" {
			t.Errorf("exit %d:\n%s", code, out)
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("the refusal changed the sample")
		}
		// Without a folder there is nothing to give away, and the other choice
		// needs no group.
		if err := os.RemoveAll(r + drkRec + "/alpha"); err != nil {
			t.Fatal(err)
		}
		drkPlan(t, p, r)
		q, r2 := drkSample(t, drkOpts{})
		drkReplace(t, r2+"/etc/group", "ataniq-desk-dev:x:931:\n", "")
		drkApply(t, q, r2)
	})
	t.Run("OneCommand", func(t *testing.T) {
		// The host's chown is written once, in the function of the two bodies.
		if n := len(regexp.MustCompile(`(?m)^[^#\n]*\$\(chown `).FindAllString(drkText(t), -1)); n != 1 {
			t.Errorf("the kit runs chown in %d places, want one", n)
		}
		host := `    _fc=$(chown -R -h -P "$1" "$P" 2>&1)`
		if n := strings.Count(drkText(t), "\n"+host+"\n"); n != 1 {
			t.Errorf("the kit has the line %q %d times, want once", host, n)
		}
	})
}

func TestDevLaunchRemoveKitRecordingsRefusals(t *testing.T) {
	dlakUnprivileged(t)
	table := func(line string) func(t *testing.T, r string) {
		return func(t *testing.T, r string) {
			drkFact(t, r, line)
		}
	}
	// asLink moves a path of the sample away and puts a link to it there;
	// asFolder puts a folder with a file in place of a switch.
	asLink := func(path string) func(t *testing.T, r string) {
		return func(t *testing.T, r string) {
			if err := os.Rename(r+path, r+"/srv/moved"); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(r+"/srv/moved", r+path); err != nil {
				t.Fatal(err)
			}
		}
	}
	asFolder := func(path string) func(t *testing.T, r string) {
		return func(t *testing.T, r string) {
			if err := os.Remove(r + path); err != nil {
				t.Fatal(err)
			}
			drkWrite(t, r+path+"/inside", "", 0o644)
		}
	}
	words := map[string]string{"delete": drkWordText, "keep": strings.Replace(drkWordText, "recordings delete", "recordings keep", 1)}
	for _, c := range []struct {
		name, want string
		change     func(t *testing.T, r string)
	}{
		{"the folder a link", "refused: recordings-parent " + drkRec + "/alpha is not a folder (a link is refused)\n", asLink(drkRec + "/alpha")},
		{"the parent of another owner", "refused: recordings-parent " + drkRec + " is not root's, or its group or others may write it\n", table(drkRec + " 911 911 - - -")},
		{"the parent writable by its group", "refused: recordings-parent " + drkRec + " is not root's, or its group or others may write it\n", table(drkRec + " - - 775 - -")},
		{"the switch a folder", "refused: recordings-switch " + drkSwitch + "/alpha is not a regular file", asFolder(drkSwitch + "/alpha")},
		{"the switch a link", "refused: recordings-switch " + drkSwitch + "/alpha is not a regular file", asLink(drkSwitch + "/alpha")},
		{"the capture switch a folder", "refused: recordings-switch " + drkSwitch + "/capture/alpha is not a regular file", asFolder(drkSwitch + "/capture/alpha")},
		{"the capture switch a link", "refused: recordings-switch " + drkSwitch + "/capture/alpha is not a regular file", asLink(drkSwitch + "/capture/alpha")},
	} {
		for choice, word := range words {
			t.Run(c.name+" - "+choice, func(t *testing.T) {
				p, r := drkSample(t, drkOpts{})
				drkSetWord(t, r, word)
				c.change(t, r)
				before := drkSnap(t, r)
				out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
				if code != 2 || !strings.HasPrefix(out, c.want) {
					t.Errorf("exit %d, want 2 and %q:\n%s", code, c.want, out)
				}
				if !mapsEqual(before, drkSnap(t, r)) {
					t.Errorf("the refusal changed the sample")
				}
				p.check(t, "a refusal", true)
			})
		}
	}
	t.Run("the project capture", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		empty := drkRoot(t)
		before := drkSnap(t, r)
		const name, usage = "refused: project-name --project is capture, the name of the capture switch folder\n", "refused: usage "
		for _, c := range []struct {
			want string
			args []string
		}{
			{name, []string{"--dry", "--project", "capture"}},
			{name, []string{"--self-test", "run", r, "--project", "capture"}},
			{name, []string{"--self-test", "run", r, "--project", "capture", "--confirm", strings.Repeat("a", 64), "--stop-after", "9"}},
			// These forms take no project at all.
			{usage, []string{"--self-test", "--project", "capture"}},
			{usage, []string{"--self-test", "tree", empty, "--project", "capture"}},
			{usage, []string{"--self-test", "apply", empty, "--project", "capture"}},
		} {
			p.reset(t)
			out, code := drkRun(t, p, c.args...)
			if code != 2 || !strings.HasPrefix(out, c.want) {
				t.Errorf("%q: exit %d, want 2 and %q:\n%s", c.args, code, c.want, out)
			}
			for _, l := range drkLines(p.argv) {
				if l != "id -u" {
					t.Errorf("%q ran %q", c.args, l)
				}
			}
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("a refusal changed the sample")
		}
		if e, err := os.ReadDir(empty); err != nil || len(e) != 0 {
			t.Errorf("a refusal wrote into an empty root: %v %v", e, err)
		}
	})
}

func TestDevLaunchRemoveKitRecordingsPlanWords(t *testing.T) {
	dlakUnprivileged(t)
	keep := strings.Replace(drkWordText, "recordings delete", "recordings keep", 1)
	t.Run("TheCaptureFolder", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		plan, _ := drkPlan(t, p, r)
		if !strings.Contains(plan, "\n  note: the project's recordings folder holds a folder capture\n") {
			t.Errorf("the plan does not name the capture folder:\n%s", plan)
		}
		if err := os.RemoveAll(r + drkRec + "/alpha/capture"); err != nil {
			t.Fatal(err)
		}
		if strings.Count(plan, "\n  note: "+drkExports+"\n") != 1 || strings.Count(plan, "-exports") != 1 {
			t.Errorf("the plan does not say once that the exports stay:\n%s", plan)
		}
		none, _ := drkPlan(t, p, r)
		if !strings.Contains(none, "\n  note: the project's recordings folder holds no folder capture\n") {
			t.Errorf("the plan does not say that there is no capture folder:\n%s", none)
		}
		drkNoRecording(t, "a plan", plan+none)
	})
	t.Run("NoRecordings", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		if err := os.RemoveAll(r + drkRec + "/alpha"); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(r + drkSwitch + "/alpha")
		_ = os.Remove(r + drkSwitch + "/capture/alpha")
		plan, _ := drkPlan(t, p, r)
		if drkStates(plan)[9] != "already" || !strings.Contains(plan, "\n  note: the project has no recordings folder\n") || strings.Contains(plan, "search pruned: "+drkRec) {
			t.Errorf("step 9 without recordings:\n%s", plan)
		}
		drkApply(t, p, r)
	})
	t.Run("EveryMode", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		for _, args := range [][]string{
			{"--dry", "--project", "alpha"},
			{"--self-test"},
			{"--self-test", "tree", drkRoot(t)},
			{"--self-test", "apply", drkRoot(t)},
			{"--self-test", "run", r, "--project", "alpha"},
			{"--self-test", "run", r, "--project", "alpha", "--confirm", strings.Repeat("b", 64)},
		} {
			out, _ := drkRun(t, p, args...)
			drkNoRecording(t, strings.Join(args[:min(2, len(args))], " "), out)
		}
		for _, word := range []string{drkWordText, keep} {
			p, r := drkSample(t, drkOpts{})
			drkSetWord(t, r, word)
			plan, _ := drkPlan(t, p, r)
			drkNoRecording(t, "a plan and its apply", plan+drkApply(t, p, r))
		}
	})
	t.Run("AFileLeftInAKeptFolder", func(t *testing.T) {
		// A chown that reaches no file and says nothing: the search after it
		// finds the files and names the folder alone, once.
		p, r := drkSample(t, drkOpts{})
		drkSetWord(t, r, keep)
		real := drkRead(t, r+"/tools/chown")
		standIn := func(body string) {
			t.Helper()
			if err := os.WriteFile(r+"/tools/chown", []byte(testShebang+body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		standIn("exit 0\n")
		_, d := drkPlan(t, p, r)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if want := "\nstopped at step 11: the search still finds 1 files of the two accounts:\n  recordings folder " + drkRec + "/alpha\napplied before it: 1 2 3 4 5 6 7 8 9 10\n"; code != 1 || !strings.Contains(out, want) {
			t.Errorf("exit %d, want 1 and %q:\n%s", code, want, out)
		}
		drkNoRecording(t, "the stopped apply", out)
		// A chown that fails names files in its messages: none is printed.
		standIn("echo \"chown: changing ownership of '$5/20000101T000000.000Z.seg': Operation not permitted\" >&2\nexit 1\n")
		_, d = drkPlan(t, p, r)
		out, code = drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if want := "\nthe recordings folder could not be given to root whole (chown exit 1)\nfailed step 9: "; code != 1 || !strings.Contains(out, want) {
			t.Errorf("exit %d, want 1 and %q:\n%s", code, want, out)
		}
		drkNoRecording(t, "the failed apply", out)
		// The same command goes on from there.
		if err := os.WriteFile(r+"/tools/chown", []byte(real), 0o755); err != nil {
			t.Fatal(err)
		}
		drkApply(t, p, r)
		if _, err := os.Stat(r + drkRec + "/alpha"); err != nil {
			t.Errorf("the kept folder is gone: %v", err)
		}
	})
	t.Run("AFileInAnotherProjectsRecordings", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		drkWrite(t, r+drkRec+"/beta/capture/o921_921_20000101T000001.000Z.seg", "", 0o644)
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if code != 2 || !strings.HasPrefix(out, "refused: foreign-files 1 files ") || !strings.HasSuffix(out, ":\n  recordings folder "+drkRec+"/beta\n") {
			t.Errorf("exit %d:\n%s", code, out)
		}
		drkNoRecording(t, "the refusal", out)
	})
}

// TestDevLaunchRemoveKitOldMark: a project that was removed, provisioned again
// and is removed a second time still has the mark of the first removal. That
// mark must never pass for the one of this removal, wherever it stops.
func TestDevLaunchRemoveKitOldMark(t *testing.T) {
	dlakUnprivileged(t)
	mark := drkInputs + "/alpha/lead.removed"
	record := drkInputs + "/alpha/lead.removing"
	// The old mark is older than the word, which is the one of this removal.
	old := func(t *testing.T, r string) { drkSetMark(t, r, drkWordTime-1) }
	first := "\nstep 1 record: do\n  run: rm -f -- " + mark + "\n  note: this mark is of an earlier removal of alpha: it goes before the record is written\n  file: " + record + " root root 0600\n"
	last := "\nstep 14 mark: do\n  file: " + mark + " root root 0644\n"
	// ends checks the end of a whole removal: the switches gone, the folder as
	// the word says, a new mark, and no record or word.
	ends := func(t *testing.T, r, choice string) {
		t.Helper()
		drkGone(t, r, drkSwitch+"/alpha", drkSwitch+"/capture/alpha", record, drkInputs+"/alpha/lead.remove", drkWS)
		if info, err := os.Lstat(r + mark); err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
			t.Errorf("the new mark is not an empty file: %v", err)
		}
		if n := strings.Count(drkRead(t, r+"/tools/calls"), "mv -f -T -- "+r+drkInputs+"/alpha/.lead.removed.remove-kit-new "+r+mark+"\n"); n != 1 {
			t.Errorf("the mark was written %d times, want once", n)
		}
		below := drkBelow(drkSnap(t, r), drkRec+"/alpha")
		if choice == "delete" && len(below) != 0 {
			t.Errorf("the recordings folder is left: %v", below)
		}
		if choice == "keep" && len(below) < 6 {
			t.Errorf("the kept recordings are %v", below)
		}
		for k := range below {
			if strings.Contains(k, "/o911_") {
				t.Errorf("%s still belongs to an account", k)
			}
		}
	}
	for _, choice := range []string{"delete", "keep"} {
		word := strings.Replace(drkWordText, "recordings delete", "recordings "+choice, 1)
		for _, stop := range []int{5, 7, 8} {
			t.Run(choice+" after "+strconv.Itoa(stop), func(t *testing.T) {
				p, r := drkSample(t, drkOpts{})
				drkSetWord(t, r, word)
				_, without := drkPlan(t, p, r)
				old(t, r)
				plan, d := drkPlan(t, p, r)
				if d == without || !strings.Contains(plan, first) || !strings.Contains(plan, last) {
					t.Errorf("the plan with an old mark does not hold %q and %q, or has the digest of the plan without:\n%s", first, last, plan)
				}
				out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", strconv.Itoa(stop))
				if code != 1 || !strings.Contains(out, "stopped after step "+strconv.Itoa(stop)+" (--stop-after)") {
					t.Fatalf("the stopped apply exited %d:\n%s", code, out)
				}
				drkGone(t, r, mark)
				rest, _ := drkPlan(t, p, r)
				if st := drkStates(rest); st[1] != "already" || st[9] != "do" || st[14] != "do" || !strings.Contains(rest, last) {
					t.Errorf("the plan of the rest is not to do steps 9 and 14:\n%s", rest)
				}
				drkApply(t, p, r)
				ends(t, r, choice)
				p.check(t, "the removal", true)
			})
		}
	}
	t.Run("StoppedBeforeTheRecord", func(t *testing.T) {
		// The old mark is gone and the record could not be written: the plan
		// starts from the start, as for a project without an old mark.
		p, r := drkSample(t, drkOpts{})
		clean, _ := drkPlan(t, p, r)
		old(t, r)
		_, d := drkPlan(t, p, r)
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{"mv": "for a; do case $a in */lead.removing) exit 1 ;; esac; done\n"}})
		out, code := drkRun(t, q, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\nfailed step 1: nothing after it was applied; applied before it: nothing\n") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		drkGone(t, r, mark, record)
		if again, _ := drkPlan(t, p, r); again != clean {
			t.Errorf("the plan after the stop is\n%s\nwant the plan without an old mark\n%s", again, clean)
		}
		drkApply(t, p, r)
		ends(t, r, "delete")
	})
	t.Run("ARecordBesideIt", func(t *testing.T) {
		// The first removal stopped inside step 14, its record is left, the line
		// is back and the owner typed a new word: mark and record are both of
		// that removal.
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", "1"); code != 1 {
			t.Fatalf("the stopped apply exited %d:\n%s", code, out)
		}
		old(t, r)
		plan, d := drkPlan(t, p, r)
		if !strings.Contains(plan, first) || !strings.Contains(plan, last) {
			t.Errorf("the plan keeps the mark beside the record:\n%s", plan)
		}
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", "5"); code != 1 {
			t.Fatalf("the stopped apply exited %d:\n%s", code, out)
		}
		drkApply(t, p, r)
		ends(t, r, "delete")
	})
	for name, change := range map[string]func(t *testing.T, r string){
		"a link": func(t *testing.T, r string) {
			if err := os.Symlink(r+"/tmp/root-file", r+mark); err != nil {
				t.Fatal(err)
			}
		},
		"a folder": func(t *testing.T, r string) { drkWrite(t, r+mark+"/inside", "", 0o644) },
		"another owner": func(t *testing.T, r string) {
			old(t, r)
			drkFact(t, r, mark+" 911 911 - - -")
		},
	} {
		t.Run(name, func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			change(t, r)
			before := drkSnap(t, r)
			out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
			if want := "refused: mark " + mark + " is not a regular file of root's\n"; code != 2 || out != want {
				t.Errorf("exit %d, want 2 and %q:\n%s", code, want, out)
			}
			if !mapsEqual(before, drkSnap(t, r)) {
				t.Errorf("the refusal changed the sample")
			}
		})
	}
}

// TestDevLaunchRemoveKitSpentWord: a word approves one removal. Outside the
// cleanup, a word that is not younger than the mark of an earlier removal was
// given for that one: the plan and the apply refuse it and change nothing. A
// younger word goes on from every place where its removal can stop.
func TestDevLaunchRemoveKitSpentWord(t *testing.T) {
	dlakUnprivileged(t)
	const (
		word   = drkInputs + "/alpha/lead.remove"
		record = drkInputs + "/alpha/lead.removing"
		mark   = drkInputs + "/alpha/lead.removed"
		spent  = "refused: word-spent " + word + " was given for the earlier removal of alpha: it is not younger than that removal's mark " + mark + ": a new word file is needed\n"
	)
	kit := func(t *testing.T, p drkPlain, r string, extra ...string) (string, int) {
		t.Helper()
		return drkRun(t, p, append([]string{"--self-test", "run", r, "--project", "alpha"}, extra...)...)
	}
	there := func(r, file string) bool {
		_, err := os.Lstat(r + file)
		return err == nil
	}
	// refused: the plan, and the apply with each digest, refuse the spent word
	// and change nothing.
	refused := func(t *testing.T, p drkPlain, r string, digests ...string) {
		t.Helper()
		before := drkSnap(t, r)
		runs := [][]string{nil}
		for _, d := range digests {
			runs = append(runs, []string{"--confirm", d})
		}
		for _, extra := range runs {
			if out, code := kit(t, p, r, extra...); code != 2 || out != spent {
				t.Errorf("the run with %q exited %d, want 2 and %q:\n%s", extra, code, spent, out)
			}
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("the refusal changed the sample")
		}
	}
	// whole: the sample's removal came to its end and wrote its own mark.
	whole := func(t *testing.T, r string) {
		t.Helper()
		drkGone(t, r, word, record, drkWS, drkUp)
		if info, err := os.Lstat(r + mark); err != nil || info.ModTime().Unix() <= drkWordTime {
			t.Errorf("the removal left no mark of its own: %v", err)
		}
		if s := drkRead(t, r+drkProj); strings.Contains(s, "project=alpha ") {
			t.Errorf("the line is left:\n%s", s)
		}
	}
	// stopIn applies the sample's removal and lets it fail in a step, at the
	// call of the program tool on the file name.
	stopIn := func(t *testing.T, p drkPlain, r, tool, name string, step int) {
		t.Helper()
		_, d := drkPlan(t, p, r)
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{tool: "for a; do case $a in */" + name + ") exit 1 ;; esac; done\n"}})
		if out, code := kit(t, q, r, "--confirm", d); code != 1 || !strings.Contains(out, "\nfailed step "+strconv.Itoa(step)+": ") {
			t.Fatalf("the apply exited %d, want a stop in step %d:\n%s", code, step, out)
		}
	}

	for _, c := range []struct {
		name  string
		mark  int64
		spent bool
	}{
		{"older than the mark", drkWordTime + 1, true},
		{"as old as the mark", drkWordTime, true},
		{"younger than the mark", drkWordTime - 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			_, without := drkPlan(t, p, r)
			// The plan names no time of the mark: this is the digest that a
			// plan on the spent word would have.
			drkSetMark(t, r, drkWordTime-1)
			_, d := drkPlan(t, p, r)
			drkSetMark(t, r, c.mark)
			if c.spent {
				refused(t, p, r, d, without)
				p.check(t, "the refusal", true)
				return
			}
			if out, code := kit(t, p, r, "--confirm", d); code != 0 {
				t.Fatalf("the apply exited %d:\n%s", code, out)
			}
			whole(t, r)
			p.check(t, "the removal", true)
		})
	}

	for _, c := range []struct {
		name, tool, file     string
		step                 int
		wantMark, wantRecord bool
	}{
		{"before the old mark goes", "rm", "lead.removed", 1, true, false},
		{"between the old mark and the record", "mv", "lead.removing", 1, false, false},
		{"before the new mark", "mv", "lead.removed", 14, false, true},
		{"between the new mark and the word", "rm", "lead.remove", 14, true, true},
		{"between the word and the record", "rm", "lead.removing", 14, true, true},
	} {
		t.Run("resumed after a stop "+c.name, func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			drkSetMark(t, r, drkWordTime-1)
			stopIn(t, p, r, c.tool, c.file, c.step)
			if there(r, mark) != c.wantMark || there(r, record) != c.wantRecord {
				t.Fatalf("the stop left the mark %v and the record %v, want %v and %v", there(r, mark), there(r, record), c.wantMark, c.wantRecord)
			}
			drkApply(t, p, r)
			whole(t, r)
			p.check(t, "the resumed removal", true)
		})
	}
	for _, stop := range []int{1, 4, 5, 13} {
		t.Run("resumed after step "+strconv.Itoa(stop), func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			drkSetMark(t, r, drkWordTime-1)
			_, d := drkPlan(t, p, r)
			if out, code := kit(t, p, r, "--confirm", d, "--stop-after", strconv.Itoa(stop)); code != 1 {
				t.Fatalf("the stopped apply exited %d:\n%s", code, out)
			}
			drkGone(t, r, mark)
			drkApply(t, p, r)
			whole(t, r)
		})
	}

	t.Run("the cleanup beside the old word", func(t *testing.T) {
		// The word is older than the mark and the line is gone: this is still
		// the cleanup, which needs no word and removes the old one.
		p, r := drkSample(t, drkOpts{})
		stopIn(t, p, r, "rm", "lead.remove", 14)
		if !there(r, word) {
			t.Fatal("the stop left no word")
		}
		drkSetMark(t, r, drkWordTime+1)
		plan, _ := drkPlan(t, p, r)
		if !strings.Contains(plan, "\nword: none needed: the mark is there, only the cleanup is left\n") ||
			!strings.Contains(plan, "\nstep 14 mark: do\n  run: rm -f -- "+word+"\n  run: rm -f -- "+record+"\nplan sha256 ") {
			t.Errorf("the plan is not the one of the cleanup:\n%s", plan)
		}
		drkApply(t, p, r)
		whole(t, r)
		p.check(t, "the cleanup", true)
	})

	t.Run("provisioned again beside the old word", func(t *testing.T) {
		// The removal stops between its mark and the word, and the project is
		// provisioned again as it was, within the word's 24 hours. Only a new
		// word removes the new project.
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		saved := map[string]string{}
		for _, f := range []string{drkProj, "/etc/passwd", "/etc/group"} {
			saved[f] = drkRead(t, r+f)
		}
		stopIn(t, p, r, "rm", "lead.remove", 14)
		for f, text := range saved {
			drkWrite(t, r+f, text, 0o644)
		}
		drkWrite(t, r+drkInputs+"/alpha/lead.provisioned", "", 0o644)
		drkWrite(t, r+drkWS+"/new", "a new project's\n", 0o644)
		drkSetMark(t, r, drkWordTime+1)
		refused(t, p, r, d)

		drkSetWord(t, r, strings.Replace(drkWordText, "upstream "+drkUp+"\n", "", 1))
		drkFact(t, r, word+" 0 0 600 1 "+strconv.Itoa(drkWordTime+2), drkInputs+"/alpha/lead.provisioned - - - - "+strconv.Itoa(drkWordTime+1))
		plan, _ := drkPlan(t, p, r)
		if st := drkStates(plan); st[1] != "do" || st[5] != "do" || st[7] != "do" || st[12] != "do" {
			t.Errorf("the new word plans no whole removal:\n%s", plan)
		}
		drkApply(t, p, r)
		whole(t, r)
	})
}

// TestDevLaunchRemoveKitWordAfterStart: a word is spent when the project was
// provisioned again or its lead was started at the time of the word or later. The
// stamp shows the first, the time of the recordings folder the second. A removal
// that has its record and has removed the stamp goes on.
func TestDevLaunchRemoveKitWordAfterStart(t *testing.T) {
	dlakUnprivileged(t)
	const (
		word    = drkInputs + "/alpha/lead.remove"
		stamp   = drkInputs + "/alpha/lead.provisioned"
		record  = drkInputs + "/alpha/lead.removing"
		mark    = drkInputs + "/alpha/lead.removed"
		folder  = drkRec + "/alpha"
		byStamp = "refused: word-spent " + word + " is not younger than the stamp " + stamp + ": alpha was provisioned again after the word: a new word file is needed\n"
		byStart = "refused: word-spent " + word + " is not younger than the last change of the recordings folder " + folder + ": a lead started after the word, or the age rule changed the folder: a new word file is needed\n"
	)
	changed := func(t *testing.T, r, path string, unix int) {
		t.Helper()
		drkFact(t, r, path+" - - - - "+strconv.Itoa(unix))
	}
	newWord := func(t *testing.T, r string, unix int) {
		t.Helper()
		drkFact(t, r, word+" 0 0 600 1 "+strconv.Itoa(unix))
	}
	refused := func(t *testing.T, p drkPlain, r, want string, digests ...string) {
		t.Helper()
		before := drkSnap(t, r)
		for _, d := range append([]string{""}, digests...) {
			args := []string{"--self-test", "run", r, "--project", "alpha"}
			if d != "" {
				args = append(args, "--confirm", d)
			}
			if out, code := drkRun(t, p, args...); code != 2 || out != want {
				t.Errorf("the run with the digest %q exited %d, want 2 and %q:\n%s", d, code, want, out)
			}
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("the refusal changed the sample")
		}
	}
	stopAfter := func(t *testing.T, p drkPlain, r string, step int) {
		t.Helper()
		_, d := drkPlan(t, p, r)
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d, "--stop-after", strconv.Itoa(step)); code != 1 {
			t.Fatalf("the stopped apply exited %d:\n%s", code, out)
		}
	}
	whole := func(t *testing.T, r string) {
		t.Helper()
		drkGone(t, r, word, stamp, record, folder, drkWS, drkUp)
		if _, err := os.Lstat(r + mark); err != nil {
			t.Errorf("the removal left no mark: %v", err)
		}
	}
	for _, path := range []struct{ name, path, want string }{{"the stamp", stamp, byStamp}, {"the recordings folder", folder, byStart}} {
		for _, c := range []struct {
			name  string
			unix  int
			spent bool
		}{{"older than the word", drkWordTime - 1, false}, {"as old as the word", drkWordTime, true}, {"younger than the word", drkWordTime + 1, true}} {
			t.Run(path.name+" "+c.name, func(t *testing.T) {
				p, r := drkSample(t, drkOpts{})
				_, d := drkPlan(t, p, r)
				changed(t, r, path.path, c.unix)
				if c.spent {
					refused(t, p, r, path.want, d)
					p.check(t, "the refusal", true)
					newWord(t, r, c.unix+1)
				}
				drkApply(t, p, r)
				whole(t, r)
			})
		}
	}
	t.Run("no recordings folder", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		if err := os.RemoveAll(r + folder); err != nil {
			t.Fatal(err)
		}
		changed(t, r, folder, drkWordTime+1)
		drkApply(t, p, r)
		whole(t, r)
	})
	t.Run("the folder changed after a stop after step 1", func(t *testing.T) {
		// The stamp is still there, so a lead could start: only a new word goes on.
		for _, unix := range []int{drkWordTime, drkWordTime + 1} {
			p, r := drkSample(t, drkOpts{})
			_, d := drkPlan(t, p, r)
			stopAfter(t, p, r, 1)
			for _, f := range []string{record, stamp} {
				if _, err := os.Lstat(r + f); err != nil {
					t.Fatal(err)
				}
			}
			_, d1 := drkPlan(t, p, r)
			changed(t, r, folder, unix)
			refused(t, p, r, byStart, d, d1)
			newWord(t, r, unix+1)
			drkApply(t, p, r)
			whole(t, r)
		}
	})
	t.Run("no start after a stop after step 1", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		stopAfter(t, p, r, 1)
		drkApply(t, p, r)
		whole(t, r)
	})
	for _, step := range []int{2, 5, 9} {
		t.Run("the folder changed after a stop after step "+strconv.Itoa(step), func(t *testing.T) {
			p, r := drkSample(t, drkOpts{})
			stopAfter(t, p, r, step)
			changed(t, r, folder, drkWordTime+1)
			drkApply(t, p, r)
			whole(t, r)
		})
	}
	t.Run("provisioned again after a stop after step 2", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		stopAfter(t, p, r, 2)
		drkGone(t, r, stamp)
		drkWrite(t, r+stamp, "", 0o644)
		changed(t, r, stamp, drkWordTime+1)
		refused(t, p, r, byStamp)
	})
	t.Run("a record of an earlier removal", func(t *testing.T) {
		// The record is beside the mark of its removal, and the line is back: it
		// is not a record of the removal that this word approves.
		p, r := drkSample(t, drkOpts{})
		stopAfter(t, p, r, 1)
		drkSetMark(t, r, drkWordTime-2)
		changed(t, r, folder, drkWordTime+1)
		refused(t, p, r, byStart)
	})
	t.Run("the cleanup", func(t *testing.T) {
		// The removal is over but for the word and the record: no word is judged.
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{"rm": "for a; do case $a in */lead.remove) exit 1 ;; esac; done\n"}})
		if out, code := drkRun(t, q, "--self-test", "run", r, "--project", "alpha", "--confirm", d); code != 1 || !strings.Contains(out, "\nfailed step 14: ") {
			t.Fatalf("the apply exited %d:\n%s", code, out)
		}
		drkWrite(t, r+stamp, "", 0o644)
		drkWrite(t, r+folder+"/new", "a new project's\n", 0o644)
		changed(t, r, stamp, drkWordTime+1)
		changed(t, r, folder, drkWordTime+1)
		drkApply(t, p, r)
		drkGone(t, r, word, record)
		if got := drkRead(t, r+folder+"/new"); got != "a new project's\n" {
			t.Errorf("the cleanup changed the new folder: %q", got)
		}
	})
}

// TestDevLaunchRemoveKitLock: one run at a time. A plan or an apply holds an
// exclusive lock on the sandbox inputs folder from before the first file is read
// until it ends, writes nothing for it, and leaves its descriptor to no program.
func TestDevLaunchRemoveKitLock(t *testing.T) {
	dlakUnprivileged(t)
	const busy = "refused: busy another run of this kit or another program holds the lock on " + drkInputs + ": wait until it has ended; root finds the holder with lslocks\n"
	t.Run("Taken", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		_, d := drkPlan(t, p, r)
		dir, err := os.Open(r + drkInputs)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatalf("a plan that ended left its lock: %v", err)
		}
		before := drkSnap(t, r)
		p.reset(t)
		// The lock is one for all projects.
		for _, args := range [][]string{{"alpha"}, {"alpha", "--confirm", d}, {"beta"}} {
			out, code := drkRun(t, p, append([]string{"--self-test", "run", r, "--project"}, args...)...)
			if code != 2 || out != busy {
				t.Errorf("%q: exit %d, want 2 and %q:\n%s", args, code, busy, out)
			}
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("a refusal changed the sample")
		}
		for _, l := range drkLines(p.argv) {
			if strings.Contains(l, "/alpha/lead.") {
				t.Errorf("a refused run read a file of the project: %q", l)
			}
		}
		if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_UN); err != nil {
			t.Fatal(err)
		}
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d); code != 0 {
			t.Errorf("the apply after the lock was given back exited %d:\n%s", code, out)
		}
		p.check(t, "the runs", true)
	})
	t.Run("HeldToTheEnd", func(t *testing.T) {
		// Each program of the plan and the apply looks at the lock and at its own
		// descriptors before it does its work.
		_, r := drkSample(t, drkOpts{})
		fixed := drkFixed(t)
		seen := filepath.Join(t.TempDir(), "seen")
		probe := func(name string) string {
			return "if '" + drkReal(fixed, "flock") + "' -n '" + r + drkInputs + "' '" + drkReal(fixed, "true") + "'; then echo '" + name + " free' >> '" + seen + "'; else echo '" + name + " held' >> '" + seen + "'; fi\n" +
				"for fd in /proc/$$/fd/*; do if [ \"$fd\" -ef '" + r + drkInputs + "' ]; then echo '" + name + " has the descriptor' >> '" + seen + "'; fi; done\n"
		}
		hook := map[string]string{}
		// These run only after the lock is taken; the first three also start in
		// a pipe or in a command substitution.
		programs := []string{"find", "sha256sum", "tr", "rm", "mv"}
		for _, n := range programs {
			hook[n] = probe(n)
		}
		for _, n := range []string{"getent", "systemctl", "userdel", "groupdel"} {
			programs = append(programs, n)
			f := r + "/tools/" + n
			first, rest, _ := strings.Cut(drkRead(t, f), "\n")
			drkWrite(t, f, first+"\n"+probe(n)+rest, 0o755)
		}
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: hook})
		drkApply(t, q, r)
		lines := drkLines(seen)
		for _, n := range programs {
			if !slices.Contains(lines, n+" held") {
				t.Errorf("%s did not run under the lock", n)
			}
		}
		for _, l := range lines {
			if !strings.HasSuffix(l, " held") {
				t.Errorf("under the run: %s", l)
			}
		}
	})
	t.Run("NoFolder", func(t *testing.T) {
		p, r := drkSample(t, drkOpts{})
		if err := os.Rename(r+drkInputs, r+drkInputs+".off"); err != nil {
			t.Fatal(err)
		}
		out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha")
		if want := "refused: inputs-parent " + drkInputs + " is no folder that can be opened: each run locks it\n"; code != 2 || out != want {
			t.Errorf("exit %d, want 2 and %q:\n%s", code, want, out)
		}
	})
}

// TestDevLaunchRemoveKitFullHitList: step 10 prints 50 hits and removes all of
// them, so the plan holds the digest of the whole list. A change of the 51st alone
// changes the plan's digest, and a change after the plan was made stops step 10.
func TestDevLaunchRemoveKitFullHitList(t *testing.T) {
	dlakUnprivileged(t)
	// Fifty folders, each in the one before, and a file in the last: the search
	// meets them in this order, and /var/tmp before every other temporary folder.
	sample := func(t *testing.T) (drkPlain, string, string) {
		t.Helper()
		p, r := drkSample(t, drkOpts{})
		if err := os.Remove(r + "/var/tmp/o921_921_cache"); err != nil {
			t.Fatal(err)
		}
		dir := "/var/tmp"
		for i := 1; i <= 50; i++ {
			dir += "/o921_921_" + strconv.Itoa(i)
		}
		drkWrite(t, r+dir+"/o921_921_first", "", 0o644)
		return p, r, dir
	}
	sum := regexp.MustCompile(`(?m)^search sha256: [0-9a-f]{64}\n`)
	t.Run("ThePlan", func(t *testing.T) {
		p, r, dir := sample(t)
		a, d := drkPlan(t, p, r)
		if err := os.Rename(r+dir+"/o921_921_first", r+dir+"/o921_921_other"); err != nil {
			t.Fatal(err)
		}
		b, d2 := drkPlan(t, p, r)
		if strings.Contains(a, "o921_921_first") || strings.Contains(b, "o921_921_other") || !strings.Contains(a, "  921:921 d "+dir+"\n  and ") {
			t.Fatalf("the plan does not print the 50 folders alone:\n%s", a)
		}
		same := func(plan string) string {
			return drkDigestRe.ReplaceAllString(sum.ReplaceAllString(strings.ReplaceAll(plan, d2, d), ""), "")
		}
		if len(sum.FindAllString(a, -1)) != 1 || same(a) != same(b) {
			t.Errorf("the two plans differ in more than the digest of the list:\n%s\nand\n%s", a, b)
		}
		if d == d2 {
			t.Errorf("a changed 51st hit leaves the digest of the plan")
		}
		before := drkSnap(t, r)
		if out, code := drkRun(t, p, "--self-test", "run", r, "--project", "alpha", "--confirm", d); code != 2 || !strings.Contains(out, "refused: plan-changed ") {
			t.Errorf("the digest before the change: exit %d:\n%s", code, out)
		}
		if !mapsEqual(before, drkSnap(t, r)) {
			t.Errorf("the refusal changed the sample")
		}
		drkApply(t, p, r)
		drkGone(t, r, "/var/tmp/o921_921_1")
	})
	t.Run("Step10", func(t *testing.T) {
		p, r, dir := sample(t)
		_, d := drkPlan(t, p, r)
		change := "for a; do case $a in */lead.provisioned) '" + drkReal(drkFixed(t), "mv") + "' '" + r + dir + "/o921_921_first' '" + r + dir + "/o921_921_other' ;; esac; done\n"
		q := drkPath(t, drkOpts{calls: r + "/tools/calls", hook: map[string]string{"rm": change}})
		out, code := drkRun(t, q, "--self-test", "run", r, "--project", "alpha", "--confirm", d)
		if code != 1 || !strings.Contains(out, "\nstopped at step 10: the temporary folders no longer hold exactly the hits of the plan: nothing was removed there; plan again\n") {
			t.Errorf("exit %d, want a stop at step 10:\n%s", code, out)
		}
		if _, err := os.Lstat(r + dir + "/o921_921_other"); err != nil {
			t.Errorf("step 10 removed the changed file: %v", err)
		}
		drkApply(t, p, r)
		drkGone(t, r, "/var/tmp/o921_921_1")
	})
}

// drkSection is the README's section on the removal of a project, up to the
// next second-level heading.
func drkSection(t *testing.T) string {
	t.Helper()
	readme := string(dlakRead(t, dlakReadme))
	_, s, ok := strings.Cut(readme, "\n## Removing a project\n")
	if !ok {
		t.Fatal("the README has no section ## Removing a project")
	}
	s, next, _ := strings.Cut(s, "\n## ")
	if !strings.HasPrefix(next, "The seat kit\n") {
		t.Errorf("the section does not come right before ## The seat kit")
	}
	return s
}

// TestDevLaunchRemoveKitWordFirst: the word file comes right after compare, and
// no root step is typed before it. The kit's own order, the one that --dry prints
// and the guide's table are the same.
func TestDevLaunchRemoveKitWordFirst(t *testing.T) {
	dlakUnprivileged(t)
	var kit [][2]string
	for _, l := range strings.Split(strings.TrimSpace(dlakQuoted(t, drkText(t), "K_WHO")), "\n") {
		name, who, _ := strings.Cut(l, " ")
		kit = append(kit, [2]string{name, who})
	}
	out, code := drkRun(t, drkPath(t, drkOpts{}), "--dry", "--project", "alpha")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, out)
	}
	_, table, _ := strings.Cut(drkSection(t), "\n### The order of a removal\n")
	table, _, _ = strings.Cut(table, "\n### ")
	var guide [][2]string
	for _, g := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| ([a-z, ]+) \\| ").FindAllStringSubmatch(table, -1) {
		guide = append(guide, [2]string{g[1], g[2]})
	}
	for what, order := range map[string][][2]string{"K_WHO": kit, "--dry": drkOrder(out), "the guide": guide} {
		if !slices.Equal(order, kit) {
			t.Errorf("the order of %s is\n%q\nK_WHO is\n%q", what, order, kit)
		}
		place := func(name string) int {
			return slices.IndexFunc(order, func(s [2]string) bool { return s[0] == name })
		}
		word := place("word")
		if word < 1 || order[word-1][0] != "compare" || order[word+1][0] != "exchange-off" || order[word+2][0] != "mail-off" {
			t.Fatalf("the word of %s is not between compare and the two sockets' steps: %q", what, order)
		}
		if first := slices.IndexFunc(order, func(s [2]string) bool { return strings.HasPrefix(s[1], "root") }); first != word {
			t.Errorf("a root step of %s comes before the word: %q", what, order)
		}
		if last := place("tell-daemon"); last != place("apply")+1 || last != len(order)-1 {
			t.Errorf("the last admin retire of %s does not follow the apply: %q", what, order)
		}
	}
	flat := strings.Join(strings.Fields(table), " ")
	for _, want := range []string{"no step marked `root` is typed before the word file exists", "The last `admin retire`, `tell-daemon`, follows the apply"} {
		if !strings.Contains(flat, want) {
			t.Errorf("the guide does not say: %s", want)
		}
	}
}

// drkCodes are the refusal codes of the kit's text, sorted: the first word
// given to refuse and fail, the code given to judge_chain, and the codes that
// judge_word's awk program prints.
func drkCodes(t *testing.T) []string {
	t.Helper()
	var codes []string
	for _, re := range []string{`(?m)\b(?:refuse|fail) ([a-z][a-z-]*) ["']`, `(?m)^  judge_chain [a-z]+ ([a-z-]+)`, `"ERR (word-[a-z]+) `} {
		found := regexp.MustCompile(re).FindAllStringSubmatch(drkText(t), -1)
		if len(found) == 0 {
			t.Fatalf("the kit's text has no %s", re)
		}
		for _, g := range found {
			codes = append(codes, g[1])
		}
	}
	slices.Sort(codes)
	return slices.Compact(codes)
}

// TestDevLaunchRemoveKitGuide holds the README's section to the kit: its
// refusal codes, the steps of --dry with who types each, the steps of the plan,
// and the lines of the owner's word.
func TestDevLaunchRemoveKitGuide(t *testing.T) {
	dlakUnprivileged(t)
	section := drkSection(t)
	out, code := drkRun(t, drkPath(t, drkOpts{}), "--dry", "--project", "alpha")
	if code != 0 {
		t.Fatalf("--dry exited %d:\n%s", code, out)
	}

	codes := drkCodes(t)
	if len(codes) < 36 || !slices.Contains(codes, "recordings-links") || !slices.Contains(codes, "word-project") || !slices.Contains(codes, "workspace-parent") {
		t.Errorf("the kit's text gives the codes %q", codes)
	}
	_, table, _ := strings.Cut(section, "\n### Refusals and exit codes of the remove kit\n")
	table, _, _ = strings.Cut(table, "\nExit codes:\n")
	var told []string
	for _, g := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\| ").FindAllStringSubmatch(table, -1) {
		told = append(told, g[1])
	}
	slices.Sort(told)
	if !slices.Equal(told, codes) {
		t.Errorf("the section's table has the codes\n%q\nthe kit has\n%q", told, codes)
	}

	order := drkOrder(out)
	if len(order) != 12 {
		t.Errorf("--dry prints %d steps, want 12", len(order))
	}
	at := 0
	for _, s := range order {
		i := strings.Index(section, "\n| `"+s[0]+"` | "+s[1]+" | ")
		if i < at {
			t.Errorf("the section has no row of the step %s (%s) after the step before it", s[0], s[1])
			continue
		}
		at = i
	}
	plan := regexp.MustCompile(`(?m)^  ([0-9]+) ([a-z]+): `).FindAllStringSubmatch(out, -1)
	if len(plan) != 14 {
		t.Errorf("--dry prints %d steps of the plan, want 14", len(plan))
	}
	for _, g := range plan {
		if !strings.Contains(section, "\n| "+g[1]+" | `"+g[2]+"` | ") {
			t.Errorf("the section has no row of step %s %s of the plan", g[1], g[2])
		}
	}

	_, word, _ := strings.Cut(out, "in exactly this form:\n")
	word, rest, ok := strings.Cut(word, "\n  or ")
	if !ok || strings.Count(word, "\n") != 3 {
		t.Fatalf("--dry prints the form of the word\n%s", word)
	}
	word = strings.ReplaceAll(strings.ReplaceAll("\n"+word, "\n    ", "\n"), "project alpha", "project NAME")
	if !strings.Contains(section, "\n```"+word+"\n```\n") {
		t.Errorf("the section does not show the word as the kit does:%s", word)
	}
	rest, _, _ = strings.Cut(rest, "\n")
	flat := strings.Join(strings.Fields(section), " ")
	for _, l := range []string{"commits given-up", "given-up REFNAME", "recordings keep", "upstream /ABSOLUTE/PATH"} {
		if !strings.Contains(rest, l) || !strings.Contains(flat, "`"+l+"`") {
			t.Errorf("the kit or the section does not name the line %q of the word", l)
		}
	}
	// Where the lead may type the word, a refusal that names the owner is wrong:
	// it says what must happen, not who does it.
	for _, l := range regexp.MustCompile(`(?m)^ *(?:refuse|fail) [a-z-]+ .*$`).FindAllString(drkText(t), -1) {
		if strings.Contains(l, "the owner types") {
			t.Errorf("a refusal says who types: %s", l)
		}
	}
	hours := regexp.MustCompile(`(?m)^K_WORD_HOURS=([0-9]+) `).FindStringSubmatch(drkText(t))
	if hours == nil || !strings.Contains(flat, "It is at most "+hours[1]+" hours old at each plan and at each apply") {
		t.Errorf("the section does not say the word's age limit %q", hours)
	}

	for _, want := range []string{
		"Any account that can read that folder can hold the lock too.", "Root finds the holder with `lslocks`, which prints the process of each lock.",
		"on the scratch machine only, never on the authority host or the AI host, each run logged, and only when the word file for that project exists",
		"The lead types the word file only for a throwaway project that never held a login", "Every other word file is the owner's, and no other agent types one.",
		"Work never committed in the workspace is destroyed unseen.",
		"a capture not yet exported is lost", "keeps the captures too, as root's files",
		"names a folder of the accounts once and never a name below it", "the only ways out are by hand",
		"counts the launcher's answers, not folders removed", "Never delete below the runtime folder by hand.", "A reboot is the only other way.",
		"until root removes `period-start.tmp` in the project's recordings folder",
		"still has its old mark: step 1 removes it first",
		"Of the checks of a removal, only another project's removal under way and a mount in the project's inputs folder still refuse.",
		"What every run checks first refuses there too: the host, the script, the tools, the folders of the inputs and of the projects file, the lock, the projects file, the record and the mark.",
		"The agent kit writes the stamp in one step only, `stamp` of its `--write`", "Its `--update` leaves the stamp as it is",
		"A start that records nothing new directly in that folder shows no such trace: the recording was switched off, its period was over, only the capture was on, or the start stopped before its first snapshot.",
		"The kit cannot tell then, so type the word again after any start.", "The age rule can also move that time: then the word is typed again",
		"A removal that stopped after its step 2 is not judged by this. One that stopped between step 1 and step 2 still is",
		"restart the dev render broker after removing the entry",
		"Root removes that subvolume by hand with `btrfs subvolume delete PATH`, and types the same command again",
		"It also removes a file that belongs to one of the two groups, whoever owns it", "the SHA-256 of the whole list",
		"systemctl reset-failed ataniq-dev-exchange-NAME.socket 'ataniq-dev-exchange-NAME@*'",
		"systemctl reset-failed ataniq-dev-mail-NAME.socket 'ataniq-dev-mail-NAME@*'",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the section does not say: %s", want)
		}
	}
	for _, m := range [][2]string{{"--dry", "`--project NAME`"}, {"--self-test", "none"}, {"--self-test tree", "`ROOT`"},
		{"--self-test run", "`ROOT --project NAME [--confirm DIGEST] [--stop-after STEP]`"}, {"--self-test apply", "`ROOT`"}, {"--run", "`--project NAME [--confirm DIGEST]`"}} {
		if !strings.Contains(section, "\n| `"+m[0]+"` | "+m[1]+" |\n") {
			t.Errorf("the section does not give the mode %s with its arguments %s", m[0], m[1])
		}
	}
	_, teardown, _ := strings.Cut(string(dlakRead(t, dlakReadme)), "\n## Teardown\n")
	if teardown, _, _ = strings.Cut(teardown, "\n## "); !strings.Contains(teardown, "(#removing-a-project)") {
		t.Errorf("the section Teardown does not lead to the removal of a project")
	}
}

// TestDevLaunchRemoveKitInstructionRow holds the kit's row of the rule file: who
// runs which mode, and right after the agent kit's row.
func TestDevLaunchRemoveKitInstructionRow(t *testing.T) {
	row := instructionRow(t, drkScript)
	requireAgentModeDeclaration(t, row, "`--dry` or `--self-test` only, never as root")
	requirePhrases(t, row, "Self-test writes only below a folder the caller made.",
		"Lead alone runs `--run` as root on the scratch machine only, never on the authority host or the AI host, each run logged, and only with the word file for that project.",
		"The lead types the printed root steps, `admin retire` included, each logged.",
		"The lead types the word file only for a throwaway project that never held a login. Every other word file is the owner's.",
		"`./tests/ -run DevLaunchRemoveKit`", "(qualification/devlaunch/README.md#removing-a-project)")
	forbidPhrases(t, row, strings.Fields("deploy.sh deploy-root.sh prepare.sh agent-kit.sh seat-kit.sh unitproof.sh install.sh")...)
	if agent := instructionRow(t, "qualification/devlaunch/agent-kit.sh"); !strings.Contains(agentInstructions(t), "\n"+agent+"\n"+row+"\n") {
		t.Errorf("the kit's row does not come right after the agent kit's")
	}
}
