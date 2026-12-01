package tests

// The checks of deploy/ai-host/desk/desk-kit.sh, the read-only check of the
// desk accounts of an AI host. No test runs it with --check, which reads the
// host as root: every run is --self-test (on the cases beside the script, on a
// case a test writes with --fixtures, or on a tree a test makes with --tree),
// or an argument refusal, which comes before anything is read. The checks of
// the agent rule, the script's source, the names block and the README are in
// ai_host_desk_kit_agents_test.go. Every name in these two files starts with
// deskKit or TestDeskKit.

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	deskKitScript = "deploy/ai-host/desk/desk-kit.sh"
	deskKitDir    = "deploy/ai-host/desk"
	deskKitInst   = "0123456789abcdef"
)

// deskKitCase is a subtest that runs the cases of one kind of finding or stop.
type deskKitCase struct {
	name  string   // the subtest
	kind  string   // the one kind its cases trip
	stop  bool     // a stop (exit 3), not a finding (exit 1)
	cases []string // the case folders of self-test/
}

// deskKitCases is every subtest that runs case folders: each folder of
// self-test/ is named here by exactly one of them (EveryKindHasACase checks
// that), and each trips its kind alone.
var deskKitCases = []deskKitCase{
	{"DeskOwnerMissing", "DeskOwnerMissing", false, []string{"desk-owner-missing"}},
	{"DeskShellIsAShell", "DeskShellIsAShell", false, []string{"desk-shell-is-a-shell"}},
	{"LockedWithoutPam", "LockedWithoutPam", false, []string{"locked-without-pam"}},
	{"DeskAccountHasPassword", "DeskAccountHasPassword", false, []string{"desk-account-has-password", "desk-account-has-password-missing"}},
	{"DeskUIDIsServiceUID", "DeskUIDIsServiceUID", false, []string{"desk-uid-is-service-uid"}},
	{"SharedAccount", "SharedAccount", false, []string{"shared-account", "shared-account-group"}},
	{"DeskPrimaryGroup", "DeskPrimaryGroup", false, []string{"desk-primary-group-not-own"}},
	{"DeskNotInDeskGroup", "DeskNotInDeskGroup", false, []string{"desk-not-in-desk-group"}},
	{"DeskInLaunchGroup", "DeskInLaunchGroup", false, []string{"desk-in-launch-group"}},
	{"DeskInHomegateGroup", "DeskInHomegateGroup", false, []string{"desk-in-homegate-group"}},
	{"DeskInServiceGroup", "DeskInServiceGroup", false, []string{"desk-in-holder-group", "desk-in-workload-group", "desk-in-daemon-group", "desk-in-home-group"}},
	{"DeskInSudoGroup", "DeskInSudoGroup", false, []string{"desk-in-sudo-group"}},
	{"DeskInOtherGroup", "DeskInOtherGroup", false, []string{"desk-in-other-group"}},
	{"InstanceUnknown", "InstanceUnknown", true, []string{"instance-none", "instance-many"}},
	{"UnreadableInput", "UnreadableInput", true, []string{"shadow-unreadable"}},
	{"UnparsedLine", "UnparsedLine", true, []string{"unparsed-line", "duplicate-name"}},
}

// deskKitEnv is the environment of every run: a temporary folder of the
// test's own, and nothing of the caller's.
func deskKitEnv(t *testing.T) []string {
	return []string{"PATH=/usr/bin:/bin", "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir(), "LC_ALL=C"}
}

// deskKitEnvDir returns the TMPDIR of an environment.
func deskKitEnvDir(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "TMPDIR="); ok {
			return v
		}
	}
	return ""
}

// deskKitUnprivileged skips a test that needs the self-test when it runs as
// root, which the self-test refuses (SelfTestRefusesRoot checks that).
func deskKitUnprivileged(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("the self-test refuses root")
	}
}

// deskKitRun runs the script with sh in a folder of its own and returns its
// output and exit status; it also checks that the run left TMPDIR empty.
func deskKitRun(t *testing.T, args ...string) (string, int) {
	t.Helper()
	env := deskKitEnv(t)
	out, code := ahRun(t, deskKitScript, t.TempDir(), env, args...)
	deskKitEmpty(t, env)
	return out, code
}

// deskKitEmpty fails the test when the run left a file in its TMPDIR.
func deskKitEmpty(t *testing.T, env []string) {
	t.Helper()
	if ents, err := os.ReadDir(deskKitEnvDir(env)); err != nil || len(ents) != 0 {
		t.Errorf("the run left something in TMPDIR: %v %v", ents, err)
	}
}

// deskKitLines returns the lines of s that start with a prefix, in order.
func deskKitLines(s string, prefixes ...string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(l, p) }) {
			out = append(out, l)
		}
	}
	return out
}

var deskKitKindLine = regexp.MustCompile(`^(finding|stop): ([A-Za-z0-9]+): `)

// deskKitKinds returns the kinds of the finding and stop lines of a report.
func deskKitKinds(report string) []string {
	var kinds []string
	for _, l := range deskKitLines(report, "finding: ", "stop: ") {
		if m := deskKitKindLine.FindStringSubmatch(l); m != nil && !slices.Contains(kinds, m[2]) {
			kinds = append(kinds, m[2])
		}
	}
	return kinds
}

// deskKitCaseResult is the report and exit status of a run of a case; the
// cases are files of the repository, so a run's result is kept for the rest of
// the test run.
type deskKitCaseResult struct {
	out  string
	code int
}

var deskKitCaseRuns = map[string]deskKitCaseResult{}

// deskKitCaseRun runs the case folder and returns the report and the exit
// status.
func deskKitCaseRun(t *testing.T, c string) (string, int) {
	t.Helper()
	if r, ok := deskKitCaseRuns[c]; ok {
		return r.out, r.code
	}
	dir := filepath.Join(root(t), deskKitDir, "self-test", c)
	out, code := deskKitRun(t, "--self-test", "--fixtures", dir)
	deskKitCaseRuns[c] = deskKitCaseResult{out, code}
	return out, code
}

// deskKitExpected returns the finding, stop and note lines and the exit line
// of a case's expected.txt.
func deskKitExpected(t *testing.T, c string) (lines []string, exit string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", c, "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		switch {
		case strings.HasPrefix(l, "exit: "):
			exit = strings.TrimPrefix(l, "exit: ")
		case strings.HasPrefix(l, "finding: "), strings.HasPrefix(l, "stop: "), strings.HasPrefix(l, "note: "):
			lines = append(lines, l)
		}
	}
	return lines, exit
}

// deskKitCheckCase runs one case and checks its exit status, its exact finding
// or stop lines, and that no other kind appears.
func deskKitCheckCase(t *testing.T, sc deskKitCase, c string) {
	t.Helper()
	deskKitUnprivileged(t)
	out, code := deskKitCaseRun(t, c)
	want := 1
	if sc.stop {
		want = 3
	}
	if code != want {
		t.Errorf("%s: exit %d, want %d\n%s", c, code, want, out)
	}
	if kinds := deskKitKinds(out); !slices.Equal(kinds, []string{sc.kind}) {
		t.Errorf("%s: kinds %v, want only %s\n%s", c, kinds, sc.kind, out)
	}
	lines, exit := deskKitExpected(t, c)
	if exit != fmt.Sprint(want) || !strings.HasSuffix(out, "\nexit: "+exit+"\n") {
		t.Errorf("%s: expected.txt says exit %q, the report ends %q", c, exit, out[max(0, len(out)-12):])
	}
	// The notes the clean report has too are not the case's.
	clean, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range deskKitLines(out, "finding: ", "stop: ", "note: ") {
		if !strings.Contains("\n"+string(clean), "\n"+l+"\n") {
			got = append(got, l)
		}
	}
	if !slices.Equal(got, lines) {
		t.Errorf("%s: the report's finding, stop and note lines differ from expected.txt:\n got  %q\n want %q", c, got, lines)
	}
	tag := "finding: " + sc.kind + ": "
	if sc.stop {
		tag = "stop: " + sc.kind + ": "
	}
	if !strings.Contains(out, "\n"+tag) {
		t.Errorf("%s: no line %q:\n%s", c, tag, out)
	}
}

func TestDeskKit(t *testing.T) {
	t.Run("SelfTestRefusesRoot", deskKitSelfTestRefusesRoot)
	t.Run("CheckRefusesNonRoot", deskKitCheckRefusesNonRoot)
	t.Run("CheckRefusesFixtureArgs", deskKitCheckRefusesFixtureArgs)
	t.Run("CleanFixturePasses", deskKitCleanFixturePasses)
	for _, sc := range deskKitCases {
		t.Run(sc.name, func(t *testing.T) {
			for _, c := range sc.cases {
				deskKitCheckCase(t, sc, c)
			}
		})
	}
	t.Run("TreeListing", deskKitTreeListing)
	t.Run("TreeNeverPrintsSecrets", deskKitTreeNeverPrintsSecrets)
	t.Run("TreeRefusesFilesystemRoot", deskKitTreeRefusesFilesystemRoot)
	t.Run("SelfTestWritesNothing", deskKitSelfTestWritesNothing)
	t.Run("EveryKindHasACase", deskKitEveryKindHasACase)
	t.Run("PathsFromHostLayout", deskKitPathsFromHostLayout)
	t.Run("Source", deskKitSource)
	t.Run("AgentRule", deskKitAgentRule)
	t.Run("NoPrivateNames", deskKitNoPrivateNames)
	t.Run("ShellSyntax", deskKitShellSyntax)
	t.Run("ReadmeStepsMatchKinds", deskKitReadmeSteps)
	t.Run("EveryRefusalHasAFixture", deskKitEveryRefusalHasAFixture)
}

// deskKitMyUid is the one line of the script that finds the user number.
const deskKitMyUid = "my_uid() { id -u; }"

// deskKitWithUid writes a copy of the script, in a folder of its own, whose
// my_uid prints the given number, and returns its path. The copy has no
// self-test folder beside it: what it must do before any read is refuse.
func deskKitWithUid(t *testing.T, uid string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), deskKitMyUid); n != 1 {
		t.Fatalf("the script has %d lines %q, want 1", n, deskKitMyUid)
	}
	mod := strings.Replace(string(data), deskKitMyUid, "my_uid() { printf '"+uid+"\\n'; }", 1)
	path := filepath.Join(t.TempDir(), "desk-kit.sh")
	if err := os.WriteFile(path, []byte(mod), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// deskKitRunCopy runs a script copy with sh, in a folder of its own.
func deskKitRunCopy(t *testing.T, path string, args ...string) (string, int, []string) {
	t.Helper()
	env := deskKitEnv(t)
	cmd := exec.Command(testShPath, append([]string{path}, args...)...)
	cmd.Dir = t.TempDir()
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err == nil {
		return string(out), 0, env
	}
	exit, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatal(err)
	}
	return string(out), exit.ExitCode(), env
}

// The self-test refuses root before it reads anything: a copy whose my_uid
// says 0 refuses each form of it (the missing folders are never reported, so
// it did not look at them), and as root the real script does the same.
func deskKitSelfTestRefusesRoot(t *testing.T) {
	copyPath := deskKitWithUid(t, "0")
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, args := range [][]string{
		{"--self-test"},
		{"--self-test", "--fixtures", missing},
		{"--self-test", "--tree", missing},
	} {
		out, code, env := deskKitRunCopy(t, copyPath, args...)
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") || strings.Contains(out, missing) || strings.Contains(out, "self-test: ") {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
		deskKitEmpty(t, env)
	}
	if os.Geteuid() == 0 {
		out, code := deskKitRun(t, "--self-test")
		if code != 2 || !strings.Contains(out, "--self-test runs unprivileged") {
			t.Errorf("as root: exit %d\n%s", code, out)
		}
	}
}

// --check refuses a user who is not root before it reads anything.
func deskKitCheckRefusesNonRoot(t *testing.T) {
	copyPath := deskKitWithUid(t, "1000")
	out, code, env := deskKitRunCopy(t, copyPath, "--check")
	if code != 2 || !strings.Contains(out, "--check runs as root: it reads /etc/shadow and the desk map, and runs sshd -T") || strings.Contains(out, "records") || strings.Contains(out, "== ") {
		t.Errorf("exit %d\n%s", code, out)
	}
	deskKitEmpty(t, env)
}

// --check is run only with arguments that are refused: nothing is read for
// them, so the run's TMPDIR stays empty and no folder it names is reported.
func deskKitCheckRefusesFixtureArgs(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-such-folder")
	for _, tc := range []struct {
		args []string
		msg  string
	}{
		{[]string{"--check", "--fixtures", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--tree", missing}, "--fixtures and --tree go with --self-test only"},
		{[]string{"--check", "--fixtures"}, "--fixtures needs a value"},
		{[]string{"--check", "--self-test"}, "give one of --check and --self-test"},
		{[]string{"--self-test", "--check"}, "give one of --check and --self-test"},
		{[]string{"--check", "--bogus"}, "unknown argument"},
		{[]string{"--check", "--polkit-read", "x"}, "unknown argument"},
		{[]string{"--self-test", "--tree", missing, "--fixtures", missing}, "--tree goes alone with --self-test"},
		{[]string{"--self-test", "--fixtures", missing, "--tree", missing}, "--tree goes alone with --self-test"},
		{[]string{"--fixtures", missing}, "usage:"},
		{nil, "usage:"},
	} {
		out, code := deskKitRun(t, tc.args...)
		if code != 2 || !strings.Contains(out, tc.msg) || strings.Contains(out, missing) {
			t.Errorf("%v: exit %d, want 2 and %q\n%s", tc.args, code, tc.msg, out)
		}
	}
}

// deskKitRelative runs the script by a path relative to dir, with the shell of
// the tests.
func deskKitRelative(t *testing.T, dir, rel string, args ...string) (string, int) {
	t.Helper()
	env := deskKitEnv(t)
	cmd := exec.Command(testShPath, append([]string{rel}, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	deskKitEmpty(t, env)
	if err == nil {
		return string(out), 0
	}
	exit, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatal(err)
	}
	return string(out), exit.ExitCode()
}

// deskKitCaseFolders lists the case folders beside the script.
func deskKitCaseFolders(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(root(t), deskKitDir, "self-test"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []string
	for _, e := range ents {
		if e.IsDir() {
			cases = append(cases, e.Name())
		}
	}
	return cases
}

// deskKitFull is the result of one run of the whole self-test, from the
// repository root by a relative path, with the kit's folder before and after.
type deskKitFull struct {
	out           string
	code          int
	before, after []string
}

var deskKitFullRun *deskKitFull

// deskKitFullSelfTest runs the whole self-test once for the test run: it is
// slow (a case is a run of the judges), and its result does not change.
func deskKitFullSelfTest(t *testing.T) *deskKitFull {
	t.Helper()
	deskKitUnprivileged(t)
	if deskKitFullRun == nil {
		dir := filepath.Join(root(t), deskKitDir)
		r := &deskKitFull{before: ahSnapshot(t, dir)}
		r.out, r.code = deskKitRelative(t, root(t), deskKitScript, "--self-test")
		r.after = ahSnapshot(t, dir)
		deskKitFullRun = r
	}
	return deskKitFullRun
}

// The clean case passes with no finding and no stop and prints its saved
// report; the whole self-test passes from the repository root by a relative
// path and from another folder, with one ok line for each case.
func deskKitCleanFixturePasses(t *testing.T) {
	deskKitUnprivileged(t)
	out, code := deskKitCaseRun(t, "clean")
	want, err := os.ReadFile(filepath.Join(root(t), deskKitDir, "self-test", "clean", "expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if code != 0 || out != string(want) || !strings.Contains(out, "\nresult: clean: ") || !strings.Contains(out, "\nfindings: 0; stops: 0\nresult: clean: the desk accounts hold on this host, as far as this check looks (judged: ") {
		t.Errorf("the clean case: exit %d\n%s", code, out)
	}
	if kinds := deskKitKinds(out); len(kinds) != 0 {
		t.Errorf("the clean case has kinds %v", kinds)
	}
	cases := deskKitCaseFolders(t)
	check := func(where, out string, code int) {
		t.Helper()
		last := fmt.Sprintf("self-test: ok, %d checks; it read only the fixtures, in place, ran no collector on the host, and wrote nothing\n", len(cases))
		if code != 0 || !strings.HasSuffix(out, last) {
			t.Errorf("%s: exit %d, want 0 and a last line %q\n%s", where, code, last, out)
		}
		for _, c := range cases {
			if !strings.Contains(out, "self-test: ok "+c+"\n") {
				t.Errorf("%s: no ok line for %s", where, c)
			}
		}
		if strings.Contains(out, "FAIL") {
			t.Errorf("%s: a FAIL line:\n%s", where, out)
		}
	}
	full := deskKitFullSelfTest(t)
	check("from the repository root", full.out, full.code)
	out, code = deskKitRelative(t, t.TempDir(), filepath.Join(root(t), deskKitScript), "--self-test")
	check("from another folder", out, code)
}

// The self-test, the one case and the tree listing write nothing: the kit's
// folder is unchanged and the run's TMPDIR stays empty.
func deskKitSelfTestWritesNothing(t *testing.T) {
	deskKitUnprivileged(t)
	dir := filepath.Join(root(t), deskKitDir)
	full := deskKitFullSelfTest(t)
	if !slices.Equal(full.before, full.after) {
		t.Error("the whole self-test changed deploy/ai-host/desk")
	}
	before := ahSnapshot(t, dir)
	deskKitRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "unparsed-line"))
	deskKitRun(t, "--self-test", "--fixtures", filepath.Join(dir, "self-test", "clean"))
	deskKitRun(t, "--self-test", "--tree", t.TempDir())
	if after := ahSnapshot(t, dir); !slices.Equal(before, after) {
		t.Error("the self-test changed deploy/ai-host/desk")
	}
}

// deskKitKindTable returns the kinds of the script's table: number, finding or
// stop, name.
func deskKitKindTable(t *testing.T) (numbers map[string]string, stops map[string]bool, order []string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), deskKitScript))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	_, rest, ok := strings.Cut(text, "KIND_TABLE='")
	if !ok {
		t.Fatal("the script has no KIND_TABLE")
	}
	table, _, ok := strings.Cut(rest, "'\n\n")
	if !ok {
		t.Fatal("the script's KIND_TABLE does not end")
	}
	numbers = map[string]string{}
	stops = map[string]bool{}
	for _, l := range strings.Split(table, "\n") {
		f := strings.SplitN(l, "|", 4)
		if len(f) != 4 || (f[1] != "finding" && f[1] != "stop") || f[2] == "" || f[3] == "" {
			t.Fatalf("a line of KIND_TABLE that is not NUMBER|finding or stop|KIND|text: %q", l)
		}
		if _, dup := numbers[f[2]]; dup {
			t.Errorf("kind %s is twice in KIND_TABLE", f[2])
		}
		numbers[f[2]] = f[0]
		stops[f[2]] = f[1] == "stop"
		order = append(order, f[2])
	}
	return numbers, stops, order
}

// Every kind of the script's table has a case that trips it, and only it; and
// every case folder is named by a subtest.
func deskKitEveryKindHasACase(t *testing.T) {
	deskKitUnprivileged(t)
	_, stops, order := deskKitKindTable(t)
	tripped := map[string]bool{}
	named := map[string]bool{"clean": true}
	for _, sc := range deskKitCases {
		if _, ok := stops[sc.kind]; !ok {
			t.Errorf("subtest %s names the kind %s, which the script does not have", sc.name, sc.kind)
		}
		if stops[sc.kind] != sc.stop {
			t.Errorf("subtest %s: stop is %v, the script says %v", sc.name, sc.stop, stops[sc.kind])
		}
		for _, c := range sc.cases {
			if named[c] {
				t.Errorf("case %s is named by two subtests", c)
			}
			named[c] = true
			out, _ := deskKitCaseRun(t, c)
			if !slices.Contains(deskKitKinds(out), sc.kind) {
				t.Errorf("case %s does not trip %s", c, sc.kind)
			} else {
				tripped[sc.kind] = true
			}
		}
	}
	for _, k := range order {
		if !tripped[k] {
			t.Errorf("no case trips the kind %s", k)
		}
	}
	for _, c := range deskKitCaseFolders(t) {
		if !named[c] {
			t.Errorf("the case folder %s is named by no subtest", c)
		}
		if info, err := os.Lstat(filepath.Join(root(t), deskKitDir, "self-test", c, "expected.txt")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: expected.txt is not a regular file", c)
		}
		if c == "clean" {
			continue
		}
		if info, err := os.Lstat(filepath.Join(root(t), deskKitDir, "self-test", c, "patch.txt")); err != nil || !info.Mode().IsRegular() {
			t.Errorf("%s: patch.txt is not a regular file", c)
		}
	}
}

// --- trees ----------------------------------------------------------------------

// deskKitTree is a temporary tree that stands for / in --tree. Its root is
// short, so that a socket path inside it stays under 108 bytes.
type deskKitTree struct {
	t    *testing.T
	root string
}

func deskKitNewTree(t *testing.T) *deskKitTree {
	t.Helper()
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return &deskKitTree{t: t, root: dir}
}

func deskKitPath(tr *deskKitTree, p string) string { return filepath.Join(tr.root, p) }

func deskKitDirAt(tr *deskKitTree, p string, mode os.FileMode) {
	tr.t.Helper()
	if err := os.MkdirAll(deskKitPath(tr, p), 0o755); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(deskKitPath(tr, p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

func deskKitFileAt(tr *deskKitTree, p, data string, mode os.FileMode) {
	tr.t.Helper()
	deskKitDirAt(tr, filepath.Dir(p), 0o755)
	if err := os.WriteFile(deskKitPath(tr, p), []byte(data), mode); err != nil {
		tr.t.Fatal(err)
	}
	if err := os.Chmod(deskKitPath(tr, p), mode); err != nil {
		tr.t.Fatal(err)
	}
}

const (
	deskKitFakeHash   = "$6$fakesalt$FAKEHASHTEXTOFTHEDESK"
	deskKitLockedHash = "!$6$lockedsalt$FAKELOCKEDHASHTEXT"
)

// deskKitFill makes the tree the listing tests read: accounts (with a comment
// and a home folder that must not be printed, but a desk account's), a shadow
// file with fake hashes, groups and the instance file.
func deskKitFill(tr *deskKitTree) {
	deskKitFileAt(tr, "etc/passwd", "root:x:0:0:Private Person,,,:/home/someone/root:/bin/bash\n"+
		"agent:x:1000:1000:Private Person,,,:/home/someone:/bin/bash\n"+
		"ataniqd:x:989:989::/var/lib/ataniqd:/usr/bin/nologin\n"+
		"ataniq-desk-owner:x:986:986:Private Person,,,:/var/empty/ataniq-desk:/usr/lib/ataniq/ataniq-desk\n"+
		"ataniq-desk-spare:x:982:982:Private Person,,,:/var/empty/ataniq-desk:/bin/bash\n", 0o644)
	deskKitFileAt(tr, "etc/shadow", "root:"+deskKitFakeHash+"x:19000:0:99999:7:::\n"+
		"agent:"+deskKitFakeHash+":19000::::::\n"+
		"ataniq-desk-owner:*:19000::::::\n"+
		"ataniq-desk-spare:"+deskKitLockedHash+":19000::::::\n", 0o600)
	deskKitFileAt(tr, "etc/group", "root:x:0:\nagent:x:1000:\nataniqd:x:989:\nataniq-desk-owner:x:986:\nataniq-desk:x:983:ataniq-desk-owner,ataniq-desk-spare\n", 0o644)
	deskKitFileAt(tr, "etc/ataniq/launcher/instances/"+deskKitInst+".conf", "authority "+deskKitInst+strings.Repeat("0", 48)+"\n", 0o644)
}

// deskKitListing runs --tree on the tree and returns its text and lines.
func deskKitListing(t *testing.T, tr *deskKitTree) (string, []string) {
	t.Helper()
	deskKitUnprivileged(t)
	out, code := deskKitRun(t, "--self-test", "--tree", tr.root)
	if code != 0 {
		t.Fatalf("--tree: exit %d\n%s", code, out)
	}
	return out, strings.Split(strings.TrimSuffix(out, "\n"), "\n")
}

// deskKitWant fails the test for each wanted line the listing lacks.
func deskKitWant(t *testing.T, lines []string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(lines, w) {
			t.Errorf("the listing lacks the line %q", w)
		}
	}
}

// The tree listing is the listing --check would make if the tree were /: the
// records say what the tree holds, and only the home of a desk account is
// named among the passwd fields it leaves out.
func deskKitTreeListing(t *testing.T) {
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	_, lines := deskKitListing(t, tr)
	deskKitWant(t, lines,
		"instance "+deskKitInst,
		"passwd root:0:0:/bin/bash",
		"passwd ataniq-desk-owner:986:986:/usr/lib/ataniq/ataniq-desk",
		"passwd ataniq-desk-spare:982:982:/bin/bash",
		"deskhome ataniq-desk-owner /var/empty/ataniq-desk",
		"deskhome ataniq-desk-spare /var/empty/ataniq-desk",
		"pwclass ataniq-desk-owner star", "pwclass ataniq-desk-spare hash",
		"group ataniq-desk:983:ataniq-desk-owner,ataniq-desk-spare",
	)
	for _, l := range lines {
		if strings.HasPrefix(l, "deskhome ") && !strings.Contains(l, "ataniq-desk-") {
			t.Errorf("a home that is not a desk account's: %s", l)
		}
	}
}

// The password field of an account, and the comment and the home of an account
// that is not a desk account, never reach the output.
func deskKitTreeNeverPrintsSecrets(t *testing.T) {
	tr := deskKitNewTree(t)
	deskKitFill(tr)
	out, lines := deskKitListing(t, tr)
	for _, bad := range []string{deskKitFakeHash, deskKitLockedHash, "fakesalt", "FAKEHASH", "lockedsalt", "FAKELOCKED", "$6$", "19000", "99999", "Private Person", "/home/someone", "/var/lib/ataniqd"} {
		if strings.Contains(out, bad) {
			t.Errorf("the listing holds %q:\n%s", bad, out)
		}
	}
	// An unreadable shadow file is the class unreadable, never a class guessed.
	if err := os.Remove(deskKitPath(tr, "etc/shadow")); err != nil {
		t.Fatal(err)
	}
	_, lines = deskKitListing(t, tr)
	deskKitWant(t, lines, "pwclass ataniq-desk-owner unreadable", "pwclass ataniq-desk-spare unreadable")
}

// --tree refuses the filesystem root, by any spelling, and a name that is not
// a folder; it reads nothing of / for them.
func deskKitTreeRefusesFilesystemRoot(t *testing.T) {
	deskKitUnprivileged(t)
	toRoot := filepath.Join(t.TempDir(), "to-root")
	if err := os.Symlink("/", toRoot); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"/", "//", "/.", "/tmp/..", toRoot, toRoot + "/"} {
		out, code := deskKitRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must not be the filesystem root") || strings.Contains(out, "passwd ") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	for _, arg := range []string{filepath.Join(t.TempDir(), "missing"), os.Args[0]} {
		out, code := deskKitRun(t, "--self-test", "--tree", arg)
		if code != 2 || !strings.Contains(out, "--tree must name a folder") {
			t.Errorf("--tree %s: exit %d\n%s", arg, code, out)
		}
	}
	out, code := deskKitRun(t, "--self-test", "--fixtures", "/")
	if code != 2 || !strings.Contains(out, "--fixtures must not be the filesystem root") {
		t.Errorf("--fixtures /: exit %d\n%s", code, out)
	}
}
