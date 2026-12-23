package tests

// This file checks make suite and its runner, scripts/suite.sh: that its
// groups hold each test and each package that make test and the tagged test
// targets run, each in exactly one group, and that the script passes a group
// only on positive evidence. The runner's own runs are tried in a temporary
// folder with a stub go-tool.sh and a stub make, so nothing here runs a real
// group.

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// suiteTimeout is the time limit of the Makefile's TEST_TIMEOUT.
const suiteTimeout = "40m"

// suiteTestsNames are the groups that share ./tests/, and suiteMakeNames the
// groups that are make targets, each in the script's order.
var (
	suiteTestsNames = []string{"tests-hostkits", "tests-devkits", "tests-rest"}
	suiteMakeNames  = []string{"test-patched", "test-canary", ownerMakeTarget, devLaunchTestTarget}
)

// suiteNames are all groups in the script's order.
func suiteNames() []string {
	return slices.Concat([]string{"code"}, suiteTestsNames, suiteMakeNames)
}

// suiteGroup is one line of scripts/suite.sh --list.
type suiteGroup struct {
	name, when, command string
}

// suiteList returns the lines of scripts/suite.sh --list, run with PATH and
// the given variables only.
func suiteList(t *testing.T, env ...string) []suiteGroup {
	t.Helper()
	cmd := exec.Command(testShPath, devLaunchSuiteScript, "--list")
	cmd.Dir = root(t)
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH")}, env...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("%s --list: %v\n%s", devLaunchSuiteScript, err, stderr.String())
	}
	var groups []suiteGroup
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) != 3 {
			t.Fatalf("a line of the list has %d fields, want 3: %q", len(fields), line)
		}
		groups = append(groups, suiteGroup{fields[0], fields[1], fields[2]})
	}
	return groups
}

// suiteMakeDry returns the lines make -n prints for the arguments, run in the
// repository with the given PATH only.
func suiteMakeDry(t *testing.T, path string, args ...string) []string {
	t.Helper()
	cmd := exec.Command("make", append([]string{"-n"}, args...)...)
	cmd.Dir = root(t)
	cmd.Env = []string{"PATH=" + path}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// suiteGoTestLines are the lines that run go test through the wrapper.
func suiteGoTestLines(lines []string) []string {
	var found []string
	for _, line := range lines {
		if strings.Contains(line, "go-tool.sh test ") {
			found = append(found, line)
		}
	}
	return found
}

// suiteNumber reports whether a text is a whole number from 1.
func suiteNumber(text string) bool {
	n, err := strconv.Atoi(text)
	return err == nil && n >= 1 && strconv.Itoa(n) == text
}

// suiteTestNames returns the names of the tests, examples and fuzz tests that
// the files of ./tests/ define, but TestMain, which is none.
func suiteTestNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(root(t), "tests", "*_test.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files: %v", err)
	}
	var names []string
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name == "TestMain" {
				continue
			}
			for _, prefix := range []string{"Test", "Example", "Fuzz"} {
				rest, ok := strings.CutPrefix(fn.Name.Name, prefix)
				if !ok {
					continue
				}
				if r, _ := utf8.DecodeRuneInString(rest); rest == "" || !unicode.IsLower(r) {
					names = append(names, fn.Name.Name)
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

// Each test and each package that make test and the three tagged targets run
// is in exactly one group of make suite.
func TestSuiteGroups(t *testing.T) {
	groups := suiteList(t)
	var names []string
	for _, g := range groups {
		names = append(names, g.name)
	}
	if !slices.Equal(names, suiteNames()) {
		t.Fatalf("groups %q, want %q", names, suiteNames())
	}
	byName := map[string]suiteGroup{}
	for _, g := range groups {
		byName[g.name] = g
	}
	data, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(data)

	// The commands, whole.
	var patterns []string
	codeFields := strings.Split(byName["code"].command, " ")
	codeHead := []string{"sh", "scripts/go-tool.sh", "test", "-count=1", "-p", "N", "-timeout=" + suiteTimeout}
	if len(codeFields) <= len(codeHead) || !suiteNumber(codeFields[5]) {
		t.Fatalf("code runs %q", byName["code"].command)
	}
	codeHead[5] = codeFields[5]
	if !slices.Equal(codeFields[:len(codeHead)], codeHead) {
		t.Errorf("code runs %q, want it to start with %q", codeFields, codeHead)
	}
	pattern := regexp.MustCompile(`^\./[A-Za-z0-9_-]+/\.\.\.$`)
	for _, p := range codeFields[len(codeHead):] {
		if !pattern.MatchString(p) {
			t.Errorf("code has the argument %q, want only patterns of the form ./NAME/...", p)
		}
		patterns = append(patterns, p)
	}
	selector := func(name, flag string) string {
		head := "sh scripts/go-tool.sh test -count=1 -timeout=" + suiteTimeout + " ./tests/ " + flag + " "
		expr, ok := strings.CutPrefix(byName[name].command, head)
		if !ok || expr == "" || strings.Contains(expr, " ") {
			t.Fatalf("%s runs %q, want %q and one expression", name, byName[name].command, head)
		}
		return expr
	}
	hostkits := selector("tests-hostkits", "-run")
	devkits := selector("tests-devkits", "-run")
	rest := selector("tests-rest", "-skip")
	for _, name := range suiteMakeNames {
		fields := strings.Split(byName[name].command, " ")
		procs := ""
		if len(fields) == 6 {
			procs = strings.TrimPrefix(fields[2], "GOMAXPROCS=")
		}
		want := []string{"env", "TEST_TIMEOUT=" + suiteTimeout, "GOMAXPROCS=" + procs, "ATANIQ_TEST_SH=/bin/sh", "make", name}
		if !suiteNumber(procs) || !slices.Equal(fields, want) {
			t.Errorf("%s runs %q, want %q with a number of processors from 1", name, fields, want)
		}
	}
	for _, g := range groups {
		want := "start"
		if slices.Contains(suiteMakeNames, g.name) {
			want = "in-turn"
		}
		if g.when != want {
			t.Errorf("%s starts %q, want %q", g.name, g.when, want)
		}
	}

	// The time limit is the Makefile's, and the caller's reaches every group.
	limit := regexp.MustCompile(`(?m)^TEST_TIMEOUT \?= (\S+)$`).FindStringSubmatch(mk)
	if limit == nil || limit[1] != suiteTimeout {
		t.Errorf("the Makefile's TEST_TIMEOUT is %q, want %s", limit, suiteTimeout)
	}
	for i, g := range suiteList(t, "TEST_TIMEOUT=17m") {
		want := groups[i]
		if strings.Count(want.command, "="+suiteTimeout+" ") != 1 {
			t.Errorf("%s does not name its time limit once: %q", want.name, want.command)
		}
		want.command = strings.Replace(want.command, "="+suiteTimeout+" ", "=17m ", 1)
		if g != want {
			t.Errorf("with TEST_TIMEOUT=17m the list has %q, want %q", g, want)
		}
	}

	// The expressions. go test reads what follows a slash as an expression for
	// subtests, so a slash would make the check below read them wrongly.
	for _, expr := range []string{hostkits, devkits} {
		if !strings.HasPrefix(expr, "^Test") || strings.ContainsAny(expr, "/ \t\r\n\\'\"`") {
			t.Errorf("the expression %q does not start with ^Test, or has a slash, white space, a backslash or a quote", expr)
		}
	}
	if rest != hostkits+"|"+devkits {
		t.Errorf("tests-rest skips %q, want the two -run expressions joined: %q", rest, hostkits+"|"+devkits)
	}
	hostkitsRE, err1 := regexp.Compile(hostkits)
	devkitsRE, err2 := regexp.Compile(devkits)
	restRE, err3 := regexp.Compile(rest)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}

	// The tests of ./tests/.
	selected := map[string]int{}
	for _, name := range suiteTestNames(t) {
		var in []string
		if hostkitsRE.MatchString(name) {
			in = append(in, "tests-hostkits")
		}
		if devkitsRE.MatchString(name) {
			in = append(in, "tests-devkits")
		}
		if !restRE.MatchString(name) {
			in = append(in, "tests-rest")
		}
		if len(in) != 1 {
			t.Errorf("%s is in the groups %q, want exactly one", name, in)
		}
		for _, group := range in {
			selected[group]++
		}
	}
	for _, name := range suiteTestsNames {
		if selected[name] == 0 {
			t.Errorf("%s selects no test", name)
		}
	}
	t.Logf("tests in each group: %v", selected)

	// The packages.
	module := strings.TrimSpace(goListOnce(t, []string{"list", "-m"}))
	all := strings.Fields(goListOnce(t, []string{"list", "./..."}))
	code := strings.Fields(goListOnce(t, append([]string{"list"}, patterns...)))
	if slices.Contains(code, module+"/tests") {
		t.Error("code holds ./tests/, which the tests groups run")
	}
	both := append(slices.Clone(code), module+"/tests")
	slices.Sort(both)
	slices.Sort(all)
	if len(slices.Compact(slices.Clone(both))) != len(both) {
		t.Errorf("a package is named twice in %q", both)
	}
	if !slices.Equal(both, all) {
		t.Errorf("code and ./tests/ hold\n%q\nwant the packages of ./...\n%q", both, all)
	}
	for i, p := range patterns {
		if slices.Contains(patterns[:i], p) {
			t.Errorf("code names %s twice", p)
		}
		folder := module + strings.TrimSuffix(strings.TrimPrefix(p, "."), "/...")
		if !slices.ContainsFunc(code, func(pkg string) bool { return pkg == folder || strings.HasPrefix(pkg, folder+"/") }) {
			t.Errorf("%s matches no package", p)
		}
	}

	// What make test runs is what the groups hold: ./tests/ and ./..., and the
	// patched packages exactly as make test-patched runs them.
	path := os.Getenv("PATH")
	inTest := suiteGoTestLines(suiteMakeDry(t, path, "test"))
	inPatched := suiteGoTestLines(suiteMakeDry(t, path, "test-patched"))
	if len(inPatched) != 1 {
		t.Fatalf("make test-patched runs %q, want one go test", inPatched)
	}
	if want := []string{"sh scripts/go-tool.sh test -timeout=" + suiteTimeout + " ./tests/ ./...", inPatched[0]}; !slices.Equal(inTest, want) {
		t.Errorf("make test runs %q, want %q: a run added there needs a group in %s", inTest, want, devLaunchSuiteScript)
	}
	for _, name := range suiteMakeNames {
		if rules := managedBuildRuleLines(mk, name); !slices.Equal(rules, []string{name + ": doctor"}) {
			t.Errorf("the rules of %s are %q, want doctor as its sole prerequisite", name, rules)
		}
	}
}

func TestSuiteMakeTarget(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(data)
	if rules := managedBuildRuleLines(mk, "suite"); !slices.Equal(rules, []string{"suite: doctor"}) {
		t.Errorf("the rules of suite are %q, want doctor as its sole prerequisite", rules)
	}
	if !managedBuildPhonyHas(mk, "suite") {
		t.Error("suite is not phony")
	}
	const doctor = "sh scripts/go-tool.sh doctor"
	path := fakePath(t, "exit 99\n")
	lines := suiteMakeDry(t, path, "suite")
	if len(lines) != 2 || lines[0] != doctor || !strings.Contains(lines[1], "TEST_TIMEOUT="+suiteTimeout+" sh "+devLaunchSuiteScript) {
		t.Errorf("make -n suite prints %q", lines)
	}
	want := []string{doctor, "TEST_TIMEOUT=17m sh " + devLaunchSuiteScript + " code"}
	if lines := suiteMakeDry(t, path, "suite", "GROUP=code", "TEST_TIMEOUT=17m"); !slices.Equal(lines, want) {
		t.Errorf("make -n suite GROUP=code TEST_TIMEOUT=17m prints %q, want %q", lines, want)
	}

	// Doctor runs first, and nothing runs when it fails.
	t.Run("doctor_first", func(t *testing.T) {
		dir, _ := devLaunchMakeFixture(t)
		for name, body := range map[string]string{
			"scripts/go-tool.sh": "echo \"$1\" >> calls\nif [ \"$1\" = doctor ]; then exit \"$DOCTOR_STATUS\"; fi\n",
			devLaunchSuiteScript: "echo \"suite $*\" >> calls\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(testShebang+body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		bin := fakePath(t, "exit 10\n")
		calls := filepath.Join(dir, "calls")
		for _, tc := range []struct{ status, want string }{{"1", "doctor\n"}, {"0", "doctor\nsuite code\n"}} {
			cmd := exec.Command(filepath.Join(bin, "make"), "SHELL="+testShPath, "suite", "GROUP=code")
			cmd.Dir = dir
			cmd.Env = []string{"PATH=" + bin, "DOCTOR_STATUS=" + tc.status}
			out, err := cmd.CombinedOutput()
			if (err == nil) != (tc.status == "0") {
				t.Fatalf("doctor status %s, make returned %v\n%s", tc.status, err, out)
			}
			if got, err := os.ReadFile(calls); err != nil || string(got) != tc.want {
				t.Fatalf("doctor status %s, calls %q (%v), want %q", tc.status, got, err, tc.want)
			}
			if err := os.Remove(calls); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestSuiteScriptShell(t *testing.T) {
	script := filepath.Join(root(t), devLaunchSuiteScript)
	data, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "#!/bin/sh\n") {
		t.Errorf("%s does not start with #!/bin/sh", devLaunchSuiteScript)
	}
	for _, tag := range []string{canaryTag, ownerTag, devLaunchTag} {
		if strings.Contains(string(data), tag) {
			t.Errorf("%s names the build tag %s", devLaunchSuiteScript, tag)
		}
	}
	if out, err := exec.Command(testShPath, "-n", script).CombinedOutput(); err != nil {
		t.Errorf("sh -n: %v\n%s", err, out)
	}
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		t.Log("shellcheck is not installed: the script was only parsed")
		return
	}
	if out, err := exec.Command(sc, "-s", "sh", script).CombinedOutput(); err != nil {
		t.Errorf("shellcheck: %v\n%s", err, out)
	}
}

// suiteGoToolStub and suiteMakeStub set g, the group a stub stands for, and
// suiteStubBody does what SUITE_STUB_CASE says for it: words GROUP:WHAT. Each
// call is logged at its begin and at its end. The last make target leaves a
// mark after its end is logged, and a group with the word waits ends only
// after that mark.
const (
	suiteGoToolStub = `case " $* " in
  *' -skip '*) g=tests-rest ;;
  *' -run ^TestDevLaunch'*) g=tests-devkits ;;
  *' -run '*) g=tests-hostkits ;;
  *) g=code ;;
esac
`
	suiteMakeStub = "g=$1\n"
	suiteStubBody = `has() {
  case " ${SUITE_STUB_CASE-} " in *" $1 "*) return 0 ;; esac
  return 1
}
printf 'begin %s args=%s GOMAXPROCS=%s SH=%s TIMEOUT=%s MAKEFLAGS=%s MAKELEVEL=%s\n' "$g" "$*" "${GOMAXPROCS-unset}" "${ATANIQ_TEST_SH-unset}" "${TEST_TIMEOUT-unset}" "${MAKEFLAGS-unset}" "${MAKELEVEL-unset}" >> "$SUITE_STUB_LOG"
pass='ok  \tataniq/stub\t0.010s\n'
if has "$g:fail"; then
  printf 'end %s\n' "$g" >> "$SUITE_STUB_LOG"
  exit 3
elif has "$g:cached"; then
  printf 'ok  \tataniq/stub\t(cached)\n'
elif has "$g:silent"; then
  :
elif has "$g:notests"; then
  printf 'ok  \tataniq/tests\t0.010s [no tests to run]\n'
elif has "$g:nomatch"; then
  printf 'go: warning: "./x/..." matched no packages\n'
  printf "$pass"
elif has "$g:killparent"; then
  kill -9 "$PPID"
elif has "$g:slow"; then
  sleep 1
  printf "$pass"
elif has "$g:waits"; then
  n=0
  while [ ! -e "$SUITE_STUB_LOG.chain" ] && [ "$n" -lt 60 ]; do
    sleep 1
    n=$((n + 1))
  done
  [ -e "$SUITE_STUB_LOG.chain" ] || exit 4
  printf "$pass"
elif has "$g:hang" || has all:hang; then
  sleep 300 &
  printf '%s %s\n' "$$" "$!" >> "$SUITE_STUB_PIDS"
  wait
else
  printf "$pass"
fi
printf 'end %s\n' "$g" >> "$SUITE_STUB_LOG"
[ "$g" != test-devlaunch ] || : > "$SUITE_STUB_LOG.chain"
`
)

// suiteFixture is a folder with a copy of the real scripts/suite.sh beside a
// stub go-tool.sh, a PATH folder with a stub make, a private TMPDIR, and the
// files the stubs write.
type suiteFixture struct {
	dir, bin, tmp, log, pids string
}

func suiteNewFixture(t *testing.T) suiteFixture {
	t.Helper()
	dir := t.TempDir()
	f := suiteFixture{
		dir: filepath.Join(dir, "checkout"), tmp: filepath.Join(dir, "tmp"),
		log: filepath.Join(dir, "log"), pids: filepath.Join(dir, "pids"),
		// The real make is left out, so that the stub is a new file and not
		// a write through a link to the host's make.
		bin: fakePathWithout(t, "", "make"),
	}
	script, err := os.ReadFile(filepath.Join(root(t), devLaunchSuiteScript))
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{filepath.Join(f.dir, "scripts"), f.tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tool := range []string{"env", "date", "mktemp", "rm", "sleep"} {
		devLaunchLinkTool(t, f.bin, tool)
	}
	for _, file := range []struct {
		path, text string
		mode       os.FileMode
	}{
		{filepath.Join(f.dir, devLaunchSuiteScript), string(script), 0o644},
		{filepath.Join(f.dir, "scripts/go-tool.sh"), testShebang + suiteGoToolStub + suiteStubBody, 0o644},
		{filepath.Join(f.bin, "make"), testShebang + suiteMakeStub + suiteStubBody, 0o755},
	} {
		if err := os.WriteFile(file.path, []byte(file.text), file.mode); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// command is the script with the arguments, for the stubs' case. It has the
// variables of a make that runs it, and the given ones, and no others.
func (f suiteFixture) command(stubCase string, env []string, args ...string) *exec.Cmd {
	cmd := exec.Command(testShPath, append([]string{filepath.Join(f.dir, devLaunchSuiteScript)}, args...)...)
	cmd.Dir = f.dir
	cmd.Env = append([]string{
		"PATH=" + f.bin, "TMPDIR=" + f.tmp, "SUITE_STUB_LOG=" + f.log, "SUITE_STUB_PIDS=" + f.pids,
		"SUITE_STUB_CASE=" + stubCase, "MAKEFLAGS=-j4", "MAKELEVEL=3",
	}, env...)
	return cmd
}

// run runs the command and returns its standard output, its standard error and
// its exit status. The script must leave nothing in TMPDIR.
func (f suiteFixture) run(t *testing.T, stubCase string, env []string, args ...string) (string, string, int) {
	t.Helper()
	cmd := f.command(stubCase, env, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("the script did not run: %v", err)
	}
	f.checkTmpEmpty(t)
	return stdout.String(), stderr.String(), cmd.ProcessState.ExitCode()
}

func (f suiteFixture) checkTmpEmpty(t *testing.T) {
	t.Helper()
	if left, err := os.ReadDir(f.tmp); err != nil || len(left) != 0 {
		t.Errorf("the script left %v in TMPDIR (%v)", left, err)
	}
}

// logLines are the lines the stubs logged, none when no stub ran.
func (f suiteFixture) logLines(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// begun are the groups whose stub was called, sorted.
func (f suiteFixture) begun(t *testing.T) []string {
	t.Helper()
	var names []string
	for _, line := range f.logLines(t) {
		if fields := strings.Fields(line); fields[0] == "begin" {
			names = append(names, fields[1])
		}
	}
	slices.Sort(names)
	return names
}

var suiteResultLine = regexp.MustCompile(`^(\S+) +(\S.*), (?:[0-9]+|-) s$`)

// suiteResults reads the table at the end of the script's output: the groups
// in its order, the verdict of each, and the last line.
func suiteResults(t *testing.T, out string) (names []string, verdicts map[string]string, last string) {
	t.Helper()
	_, table, ok := strings.Cut(out, "== suite: results\n")
	if !ok {
		t.Fatalf("the output has no results:\n%s", out)
	}
	lines := strings.Split(strings.TrimSuffix(table, "\n"), "\n")
	verdicts = map[string]string{}
	for _, line := range lines[:len(lines)-1] {
		m := suiteResultLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("a result line is %q", line)
		}
		names = append(names, m[1])
		verdicts[m[1]] = m[2]
	}
	return names, verdicts, lines[len(lines)-1]
}

func TestSuiteRun(t *testing.T) {
	sorted := slices.Sorted(slices.Values(suiteNames()))

	t.Run("all_pass", func(t *testing.T) {
		f := suiteNewFixture(t)
		out, stderr, code := f.run(t, "tests-rest:waits test-patched:slow", nil)
		names, verdicts, last := suiteResults(t, out)
		if code != 0 || !strings.HasPrefix(last, "== suite: passed") || !slices.Equal(names, suiteNames()) {
			t.Errorf("exit status %d, groups %q, last line %q\n%s%s", code, names, last, out, stderr)
		}
		// tests-rest is ok only when the last make target ended beside it.
		for _, name := range suiteNames() {
			if verdicts[name] != "ok" {
				t.Errorf("%s: %q, want ok", name, verdicts[name])
			}
		}
		if got := f.begun(t); !slices.Equal(got, sorted) {
			t.Fatalf("the groups that ran are %q, want each once: %q", got, sorted)
		}
		lines := f.logLines(t)
		for _, g := range suiteList(t) {
			var want string
			if slices.Contains(suiteMakeNames, g.name) {
				want = "begin " + g.name + " args=" + g.name + " GOMAXPROCS=4 SH=/bin/sh TIMEOUT=" + suiteTimeout + " MAKEFLAGS=unset MAKELEVEL=unset"
			} else {
				want = "begin " + g.name + " args=" + strings.TrimPrefix(g.command, "sh scripts/go-tool.sh ") + " GOMAXPROCS=unset SH=unset TIMEOUT=unset MAKEFLAGS=unset MAKELEVEL=unset"
			}
			if !slices.Contains(lines, want) {
				t.Errorf("no call is %q in\n%s", want, strings.Join(lines, "\n"))
			}
		}
		// The make targets run one after another, in order.
		var chain, wantChain []string
		for _, line := range lines {
			if fields := strings.Fields(line); slices.Contains(suiteMakeNames, fields[1]) {
				chain = append(chain, fields[0]+" "+fields[1])
			}
		}
		for _, name := range suiteMakeNames {
			wantChain = append(wantChain, "begin "+name, "end "+name)
		}
		if !slices.Equal(chain, wantChain) {
			t.Errorf("the make targets ran as %q, want %q", chain, wantChain)
		}
		// They run beside the tests groups and not after them.
		if slices.Index(lines, "end tests-rest") < slices.Index(lines, "end "+devLaunchTestTarget) {
			t.Errorf("tests-rest ended before the last make target:\n%s", strings.Join(lines, "\n"))
		}
	})

	// One group does not pass: the suite fails, that group's line says why,
	// and every other group ran and passed.
	for _, tc := range []struct{ group, what, want string }{
		{"code", "fail", "FAIL (exit status 3)"},
		{"test-canary", "fail", "FAIL (exit status 3)"},
		{"code", "cached", "FAIL (a result came from the test cache)"},
		{"tests-devkits", "silent", "FAIL (no package passed)"},
		// The shell may report the killed job on standard error, so that is
		// not read.
		{"tests-hostkits", "killparent", "FAIL (not run)"},
		{"test-patched", "killparent", "FAIL (not run)"},
		{"tests-rest", "notests", "FAIL (no test ran)"},
		{"code", "nomatch", "FAIL (a pattern matched no package)"},
	} {
		t.Run(tc.group+"_"+tc.what, func(t *testing.T) {
			f := suiteNewFixture(t)
			out, _, code := f.run(t, tc.group+":"+tc.what, nil)
			names, verdicts, last := suiteResults(t, out)
			if code != 1 || !strings.HasPrefix(last, "== suite: FAILED") || !slices.Equal(names, suiteNames()) {
				t.Errorf("exit status %d, groups %q, last line %q\n%s", code, names, last, out)
			}
			for _, name := range suiteNames() {
				want := "ok"
				if name == tc.group {
					want = tc.want
				}
				if verdicts[name] != want {
					t.Errorf("%s: %q, want %q", name, verdicts[name], want)
				}
			}
			if got := f.begun(t); !slices.Equal(got, sorted) {
				t.Errorf("the groups that ran are %q, want each once: %q", got, sorted)
			}
		})
	}

	t.Run("one_group", func(t *testing.T) {
		f := suiteNewFixture(t)
		out, stderr, code := f.run(t, "", nil, "tests-rest")
		names, verdicts, last := suiteResults(t, out)
		if code != 0 || !strings.HasPrefix(last, "== suite: passed") || !slices.Equal(names, []string{"tests-rest"}) || verdicts["tests-rest"] != "ok" {
			t.Errorf("exit status %d, results %v, last line %q\n%s%s", code, verdicts, last, out, stderr)
		}
		if got := f.begun(t); !slices.Equal(got, []string{"tests-rest"}) {
			t.Errorf("the groups that ran are %q, want tests-rest alone", got)
		}
	})

	// Each of these runs no group.
	for _, tc := range []struct {
		name string
		env  []string
		args []string
		code int
		want string // on standard error
	}{
		{"unknown_group", nil, []string{"nope"}, 2, "no group nope"},
		{"no_packages_at_a_time", []string{"SUITE_CODE_P=0"}, nil, 2, "whole numbers from 1"},
		{"list", nil, []string{"--list"}, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := suiteNewFixture(t)
			out, stderr, code := f.run(t, "", tc.env, tc.args...)
			if code != tc.code || !strings.Contains(stderr, tc.want) {
				t.Errorf("exit status %d, want %d and %q\n%s%s", code, tc.code, tc.want, out, stderr)
			}
			if lines := f.logLines(t); len(lines) != 0 {
				t.Errorf("a group ran: %q", lines)
			}
		})
	}

	t.Run("the_callers_test_shell", func(t *testing.T) {
		f := suiteNewFixture(t)
		// A link of its own, so that the value differs from the default.
		shell := filepath.Join(testShDir(t), "sh")
		out, stderr, code := f.run(t, "", []string{testShEnv + "=" + shell})
		if code != 0 {
			t.Errorf("exit status %d\n%s%s", code, out, stderr)
		}
		seen := 0
		for _, line := range f.logLines(t) {
			if fields := strings.Fields(line); fields[0] == "begin" && slices.Contains(suiteMakeNames, fields[1]) {
				seen++
				if !strings.Contains(line, " SH="+shell+" ") {
					t.Errorf("a make target did not get the caller's shell: %q", line)
				}
			}
		}
		if seen != len(suiteMakeNames) {
			t.Errorf("%d make targets ran, want %d", seen, len(suiteMakeNames))
		}
	})
}

// An interrupted run stops what its groups started and does not pass. The
// time limits are wide, because the suite runs this test under load.
func TestSuiteInterrupt(t *testing.T) {
	f := suiteNewFixture(t)
	cmd := f.command("all:hang", nil)
	// Files and not pipes: a process that outlives the script would hold a
	// pipe open, and Wait would wait for it.
	outPath, errPath := filepath.Join(t.TempDir(), "out"), filepath.Join(t.TempDir(), "err")
	for _, o := range []struct {
		path string
		set  func(*os.File)
	}{{outPath, func(w *os.File) { cmd.Stdout = w }}, {errPath, func(w *os.File) { cmd.Stderr = w }}} {
		w, err := os.Create(o.path)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		o.set(w)
	}
	// recorded are the processes the stubs wrote down, two on each line.
	recorded := func() (lines int, pids []int) {
		data, _ := os.ReadFile(f.pids)
		for _, field := range strings.Fields(string(data)) {
			pid, err := strconv.Atoi(field)
			if err != nil || pid <= 1 {
				t.Fatalf("the stubs wrote the process ID %q", field)
			}
			pids = append(pids, pid)
		}
		return strings.Count(string(data), "\n"), pids
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		cmd.Wait()
		close(done)
	}()
	stopped := false
	t.Cleanup(func() {
		if stopped {
			return
		}
		cmd.Process.Kill()
		<-done
		_, pids := recorded()
		for _, pid := range pids {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	// code, the three tests groups and the first make target.
	for deadline := time.Now().Add(60 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if lines, _ := recorded(); lines == 5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the five groups that start at once did not start")
		}
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the script did not end after SIGTERM")
	}
	if code := cmd.ProcessState.ExitCode(); code != 143 {
		t.Errorf("the script ended with %v, want exit status 143", cmd.ProcessState)
	}
	stdout, err1 := os.ReadFile(outPath)
	stderr, err2 := os.ReadFile(errPath)
	if err := errors.Join(err1, err2); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(stderr), "interrupted") || strings.Contains(string(stdout), "passed") {
		t.Errorf("standard output:\n%s\nstandard error:\n%s", stdout, stderr)
	}
	f.checkTmpEmpty(t)
	// The script finds the processes below it in /proc, which Linux has.
	if runtime.GOOS != "linux" {
		return
	}
	lines, pids := recorded()
	if lines != 5 {
		t.Errorf("%d groups had started, want 5: a make target started after the signal", lines)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		pids = slices.DeleteFunc(pids, func(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
		if len(pids) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the processes %v outlived the script", pids)
		}
	}
	stopped = true
}
