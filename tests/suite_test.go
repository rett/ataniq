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
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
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

// suiteDoctorLine is what make -n prints first for a target that needs doctor.
const suiteDoctorLine = "sh scripts/go-tool.sh doctor"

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

// suiteNoGroup are the test targets of the Makefile that are no group: the
// shell tests again under dash, and those of the development tooling.
var suiteNoGroup = []string{"test-dash", "test-dev"}

// suiteMakefileTargets are the targets named test-* that the Makefile has a
// rule for, but suiteNoGroup, sorted.
func suiteMakefileTargets(mk string) []string {
	var names []string
	for _, line := range strings.Split(mk, "\n") {
		m := makeRuleLine.FindStringSubmatch(line)
		if m == nil || makePhony.MatchString(line) {
			continue
		}
		for _, name := range strings.Fields(m[1]) {
			if strings.HasPrefix(name, "test-") && !slices.Contains(suiteNoGroup, name) {
				names = append(names, name)
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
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

	// Each test target of the Makefile is a group, so that a new one is not
	// left out of the suite unseen.
	if got, want := slices.Sorted(slices.Values(names[len(names)-len(suiteMakeNames):])), suiteMakefileTargets(mk); !slices.Equal(got, want) {
		t.Errorf("the make targets among the groups are %q, and the Makefile has rules for %q", got, want)
	}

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

	// What make test runs, whole, is what the groups hold: ./tests/ and ./...,
	// and the patched packages exactly as make test-patched runs them.
	path := os.Getenv("PATH")
	inTest := suiteMakeDry(t, path, "test")
	inPatched := suiteMakeDry(t, path, "test-patched")
	if len(inPatched) != 2 || inPatched[0] != suiteDoctorLine || !strings.HasPrefix(inPatched[1], "sh scripts/go-tool.sh test ") {
		t.Fatalf("make test-patched runs %q, want doctor and one go test", inPatched)
	}
	if want := []string{suiteDoctorLine, "sh scripts/go-tool.sh test -timeout=" + suiteTimeout + " ./tests/ ./...", inPatched[1]}; !slices.Equal(inTest, want) {
		t.Errorf("make test runs %q, want %q: a run added there needs a group in %s", inTest, want, devLaunchSuiteScript)
	}
	for _, name := range suiteMakeNames {
		if rules := managedBuildRuleLines(mk, name); !slices.Equal(rules, []string{name + ": doctor"}) {
			t.Errorf("the rules of %s are %q, want doctor as its sole prerequisite", name, rules)
		}
	}
}

// TestSuiteQuick: make quick runs doctor, the quick tests of ./tests/ and every
// package of the group code with the patched ones, and nothing that judges a
// push or a release uses it, because it takes results from Go's test cache.
func TestSuiteQuick(t *testing.T) {
	mk := readFile(t, filepath.Join(root(t), "Makefile"))
	if rules := managedBuildRuleLines(mk, "quick"); !slices.Equal(rules, []string{"quick: doctor"}) {
		t.Errorf("the rules of quick are %q, want doctor as its sole prerequisite", rules)
	}
	if !managedBuildPhonyHas(mk, "quick") {
		t.Error("quick is not phony")
	}
	path := os.Getenv("PATH")
	lines := suiteMakeDry(t, path, "quick")
	if len(lines) != 4 || lines[0] != suiteDoctorLine {
		t.Fatalf("make quick runs %q, want doctor and three go tests", lines)
	}
	test := "sh scripts/go-tool.sh test -timeout=" + suiteTimeout + " "
	expr, ok := strings.CutPrefix(lines[1], test+"./tests/ -run ")
	if !ok {
		t.Fatalf("make quick runs %q second, want a run of ./tests/", lines[1])
	}
	re, err := regexp.Compile(strings.Trim(expr, "'"))
	if err != nil {
		t.Fatal(err)
	}
	names := suiteTestNames(t)
	for _, want := range []string{"TestRepositoryDocumentationLinks", "TestSuiteGroups", "TestSuiteQuick"} {
		if !slices.Contains(names, want) || !re.MatchString(want) {
			t.Errorf("make quick does not run %s", want)
		}
	}

	var code []string
	for _, g := range suiteList(t) {
		if g.name == "code" {
			for _, field := range strings.Fields(g.command) {
				if strings.HasPrefix(field, "./") {
					code = append(code, field)
				}
			}
		}
	}
	patched := suiteMakeDry(t, path, "test-patched")
	tail := strings.Fields(patched[len(patched)-1])
	at := slices.IndexFunc(tail, func(f string) bool { return strings.HasPrefix(f, "github.com/") })
	if len(code) == 0 || at < 0 {
		t.Fatalf("the group code names %q, make test-patched runs %q", code, patched)
	}
	if want := test + strings.Join(append(code, tail[at:]...), " "); lines[3] != want {
		t.Errorf("make quick runs %q last, want %q", lines[3], want)
	}

	// The cache does not see what a go command started by a test reads. The
	// list is kept by hand; held here are the packages that start "go" by that
	// name and those that build the fixtures of buildtagstest.
	fresh, ok := strings.CutPrefix(lines[2], strings.Replace(test, "test ", "test -count=1 ", 1))
	if !ok {
		t.Fatalf("make quick runs %q third, want a run with -count=1", lines[2])
	}
	goCommand := regexp.MustCompile(`exec\.Command(Context)?\((ctx, )?"go"|buildtagstest\.Fixtures\(`)
	var want []string
	for _, pattern := range code {
		top := strings.TrimSuffix(pattern, "/...")
		err := filepath.WalkDir(filepath.Join(root(t), top), func(name string, d fs.DirEntry, err error) error {
			if d != nil && d.IsDir() && strings.HasPrefix(d.Name(), ".settlement-") {
				return fs.SkipDir // made and removed by tests that run beside this one
			}
			if err != nil || d.IsDir() || !strings.HasSuffix(name, "_test.go") {
				return err
			}
			if goCommand.MatchString(readFile(t, name)) {
				dir, err := filepath.Rel(root(t), filepath.Dir(name))
				want = append(want, "./"+dir+"/")
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	got := strings.Fields(fresh)
	if len(want) == 0 {
		t.Error("no test of code starts go")
	}
	for _, pkg := range want {
		if !slices.Contains(got, pkg) {
			t.Errorf("make quick runs %q without the cache, and not %s, whose tests start go", got, pkg)
		}
	}

	for _, name := range []string{".github/workflows/test.yml", "scripts/suite.sh"} {
		if strings.Contains(readFile(t, filepath.Join(root(t), name)), "make quick") {
			t.Errorf("%s uses make quick, which takes results from the test cache", name)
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
	path := fakePath(t, "exit 99\n")
	lines := suiteMakeDry(t, path, "suite")
	if len(lines) != 2 || lines[0] != suiteDoctorLine || !strings.Contains(lines[1], "TEST_TIMEOUT="+suiteTimeout+" sh "+devLaunchSuiteScript) {
		t.Errorf("make -n suite prints %q", lines)
	}
	want := []string{suiteDoctorLine, "TEST_TIMEOUT=17m sh " + devLaunchSuiteScript + " code"}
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
// after that mark. The words from pass to all:hang are those of
// TestSuiteInterrupt: a group logs ready when it does what its word says, and
// then runs until it is stopped, or for released until the test makes a file.
// The number of processes a group starts is limited, for a script that does not
// stop it.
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
ready() {
  printf 'ready %s\n' "$g" >> "$SUITE_STUB_LOG"
}
start_many() {
  ready
  n=0
  while [ "$n" -lt 1000 ]; do
    sleep 300 &
    sleep 0.01
    n=$((n + 1))
  done
  wait
}
printf 'begin %s args=%s GOMAXPROCS=%s SH=%s TIMEOUT=%s MAKEFLAGS=%s MAKELEVEL=%s\n' "$g" "$*" "${GOMAXPROCS-unset}" "${ATANIQ_TEST_SH-unset}" "${TEST_TIMEOUT-unset}" "${MAKEFLAGS-unset}" "${MAKELEVEL-unset}" >> "$SUITE_STUB_LOG"
pass='ok  \tataniq/stub\t0.010s\n'
if has "$g:fail"; then
  printf "$pass"
  printf 'FAIL\tataniq/other\t0.010s\n'
  printf 'end %s\n' "$g" >> "$SUITE_STUB_LOG"
  exit 3
elif has "$g:failmany"; then
  printf "$pass"
  printf '%s\n' '--- FAIL: TestX (0.00s)'
  printf '\tFAIL\tataniq/indented\t0.010s\n'
  printf 'FAIL\tataniq/b\t0.010s\n'
  printf 'FAIL\tataniq/a [build failed]\n'
  printf 'FAIL\tataniq/b\t0.010s\n'
  printf 'FAIL\n'
  printf 'end %s\n' "$g" >> "$SUITE_STUB_LOG"
  exit 1
elif has "$g:failnonl"; then
  printf 'FAIL\tataniq/z\t0.010s'
  printf 'end %s\n' "$g" >> "$SUITE_STUB_LOG"
  exit 1
elif has "$g:cached"; then
  printf 'ok  \tataniq/stub\t(cached)\n'
elif has "$g:silent"; then
  :
elif has "$g:notests"; then
  printf 'ok  \tataniq/tests\t0.010s [no tests to run]\n'
elif has "$g:nomatch"; then
  printf 'go: warning: "./x/..." matched no packages\n'
  printf "$pass"
elif has "$g:nopackages"; then
  printf 'no packages to test\n'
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
elif has "$g:pass"; then
  printf "$pass"
elif has "$g:released"; then
  ready
  while [ ! -e "$SUITE_STUB_LOG.release" ]; do sleep 0.05; done
  printf "$pass"
elif has "$g:stubborn"; then
  trap '' TERM
  sleep 300 &
  ready
  wait
elif has "$g:starts"; then
  start_many
elif has "$g:stubborn-starts"; then
  trap '' TERM
  start_many
elif has all:hang; then
  sleep 300 &
  ready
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
	dir, bin, tmp, log string
}

func suiteNewFixture(t *testing.T) suiteFixture {
	t.Helper()
	dir := t.TempDir()
	f := suiteFixture{
		dir: filepath.Join(dir, "checkout"), tmp: filepath.Join(dir, "tmp"),
		log: filepath.Join(dir, "log"),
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
		"PATH=" + f.bin, "TMPDIR=" + f.tmp, "SUITE_STUB_LOG=" + f.log,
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
	if errors.Is(err, os.ErrNotExist) || err == nil && len(data) == 0 {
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
	return f.logged(t, "begin")
}

// logged are the groups with a line of the kind, sorted.
func (f suiteFixture) logged(t *testing.T, kind string) []string {
	t.Helper()
	var names []string
	for _, line := range f.logLines(t) {
		if fields := strings.Fields(line); fields[0] == kind {
			names = append(names, fields[1])
		}
	}
	slices.Sort(names)
	return names
}

var suiteResultLine = regexp.MustCompile(`^(\S+) +(\S.*), (?:[0-9]+|-) s$`)

// The last line of a whole run that passed, which a record of a run is
// searched for, and that of a run of one group.
var (
	suitePassedLine   = regexp.MustCompile(`^== suite: passed in [0-9]+ s \(all 8 groups\)$`)
	suiteOneGroupLine = regexp.MustCompile(`^== suite: one group passed in [0-9]+ s: tests-rest; the other groups did not run$`)
)

// suiteFailedPackages starts the line that names a failed group's packages.
// suiteFailedLines are the lines of the output that start with it.
const suiteFailedPackages = "== suite: failed packages of "

func suiteFailedLines(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, suiteFailedPackages) {
			lines = append(lines, line)
		}
	}
	return lines
}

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
		if code != 0 || !suitePassedLine.MatchString(last) || !slices.Equal(names, suiteNames()) {
			t.Errorf("exit status %d, groups %q, last line %q\n%s%s", code, names, last, out, stderr)
		}
		if strings.Contains(out, suiteFailedPackages) {
			t.Errorf("a run that passed names failed packages:\n%s", out)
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
	// and every other group ran and passed. A group that fails has a package
	// that passed in its output too, as a run of go test has.
	for _, tc := range []struct{ group, what, want string }{
		{"code", "fail", "FAIL (exit status 3)"},
		{"test-canary", "fail", "FAIL (exit status 3)"},
		{"code", "cached", "FAIL (a result came from the test cache)"},
		{"tests-devkits", "silent", "FAIL (no package passed)"},
		// The shell may report the killed job on standard error, so that is
		// not read.
		{"tests-hostkits", "killparent", "FAIL (not run)"},
		{"test-patched", "killparent", "FAIL (not run)"},
		{"tests-hostkits", "notests", "FAIL (no test ran)"},
		{"tests-devkits", "notests", "FAIL (no test ran)"},
		{"tests-rest", "notests", "FAIL (no test ran)"},
		{"code", "nomatch", "FAIL (a pattern matched no package)"},
		{"code", "nopackages", "FAIL (a pattern matched no package)"},
	} {
		t.Run(tc.group+"_"+tc.what, func(t *testing.T) {
			f := suiteNewFixture(t)
			out, _, code := f.run(t, tc.group+":"+tc.what, nil)
			names, verdicts, last := suiteResults(t, out)
			if code != 1 || !strings.HasPrefix(last, "== suite: FAILED") || strings.Contains(out, "suite: passed") || !slices.Equal(names, suiteNames()) {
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
			// One line names the failed packages, for this group alone: the
			// stub's failed package for the word fail, and none otherwise.
			wantNamed := "(none named)"
			if tc.what == "fail" {
				wantNamed = "ataniq/other"
			}
			if got, want := suiteFailedLines(out), []string{suiteFailedPackages + tc.group + ": " + wantNamed}; !slices.Equal(got, want) {
				t.Errorf("the lines that name failed packages are %q, want %q", got, want)
			}
		})
	}

	// A group's failed packages are the second field of the lines of its log
	// that start with FAIL and a tab, each once, in order, and the line stands
	// after the log and before the group's result line. A log may end without
	// a line break.
	t.Run("failed_packages", func(t *testing.T) {
		resultLine := regexp.MustCompile(`^== suite: code: FAIL \(exit status 1\), [0-9]+ s$`)
		for _, tc := range []struct{ what, want, lastOfLog string }{
			{"failmany", "ataniq/b ataniq/a", "FAIL\n"},
			{"failnonl", "ataniq/z", "FAIL\tataniq/z\t0.010s"},
		} {
			t.Run(tc.what, func(t *testing.T) {
				f := suiteNewFixture(t)
				out, _, code := f.run(t, "code:"+tc.what, nil)
				named := suiteFailedPackages + "code: " + tc.want
				// A log without a line break ends the line before it, as it
				// does the group's result line today, so the line is found
				// by its text and not by the start of a line of the output.
				if n := strings.Count(out, suiteFailedPackages); code != 1 || n != 1 {
					t.Fatalf("exit status %d, %d lines name failed packages, want 1\n%s", code, n, out)
				}
				// The log, the line and the result line, in this order and
				// with nothing between them.
				i := strings.Index(out, tc.lastOfLog+named+"\n")
				if i < 0 {
					t.Fatalf("the line does not stand directly after the log:\n%s", out)
				}
				after := strings.SplitN(out[i+len(tc.lastOfLog+named+"\n"):], "\n", 2)[0]
				if !resultLine.MatchString(after) {
					t.Errorf("the line after the names is %q, want the group's result line", after)
				}
				// Every line of today stays: the group's result line and its
				// verdict in the table.
				if _, verdicts, _ := suiteResults(t, out); verdicts["code"] != "FAIL (exit status 1)" {
					t.Errorf("code: %q", verdicts["code"])
				}
				if strings.Contains(out, "suite: passed") {
					t.Errorf("the output says the suite passed:\n%s", out)
				}
			})
		}
	})

	t.Run("one_group", func(t *testing.T) {
		f := suiteNewFixture(t)
		out, stderr, code := f.run(t, "", nil, "tests-rest")
		names, verdicts, last := suiteResults(t, out)
		if code != 0 || !suiteOneGroupLine.MatchString(last) || !slices.Equal(names, []string{"tests-rest"}) || verdicts["tests-rest"] != "ok" {
			t.Errorf("exit status %d, results %v, last line %q\n%s%s", code, verdicts, last, out, stderr)
		}
		if strings.Contains(out, "suite: passed") {
			t.Errorf("a run of one group says that the suite passed:\n%s", out)
		}
		if strings.Contains(out, suiteFailedPackages) {
			t.Errorf("a run of one group that passed names failed packages:\n%s", out)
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

// processes are the living processes that a run of the fixture started, the
// script among them, found by the log's path in their environment, so that one
// that has lost its parent is found too. A process that has ended has no
// environment. It finds none where /proc is not there.
func (f suiteFixture) processes() []int {
	var pids []int
	files, _ := filepath.Glob("/proc/[0-9]*/environ")
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil || !bytes.Contains(append([]byte{0}, data...), []byte("\x00SUITE_STUB_LOG="+f.log+"\x00")) {
			continue
		}
		if pid, err := strconv.Atoi(filepath.Base(filepath.Dir(file))); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}

// suiteWaitFor waits until the condition holds. The limit is wide, because the
// suite runs these tests under load.
func suiteWaitFor(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); !holds(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("after 60 s: %s", what)
		}
	}
}

// An interrupted run stops every process its groups started, says what each
// group had come to, keeps the logs and does not pass. So does a run whose
// output has lost its reader.
func TestSuiteInterrupt(t *testing.T) {
	first := append([]string{"code"}, append(slices.Clone(suiteTestsNames), "test-patched")...)
	const hung = "had not ended"
	for _, tc := range []struct {
		name, stubCase string
		signal         syscall.Signal // 0: the lost reader ends the run
		noReader       bool           // the reader is gone before the signal
		code           int
		ended          map[string]string // the verdicts of the groups that ended
	}{
		{"term", "code:fail tests-devkits:pass all:hang", syscall.SIGTERM, false, 143, map[string]string{"code": "FAIL (exit status 3)", "tests-devkits": "ok"}},
		{"int", "all:hang", syscall.SIGINT, false, 130, nil},
		{"hup", "all:hang", syscall.SIGHUP, false, 129, nil},
		{"reader_gone_before_the_signal", "all:hang", syscall.SIGTERM, true, 143, nil},
		{"reader_gone_in_a_run", "test-patched:released all:hang", 0, true, 141, map[string]string{"test-patched": "ok"}},
		{"children_ignore_term", "code:stubborn test-patched:stubborn all:hang", syscall.SIGTERM, false, 143, nil},
		{"children_start_others", "code:starts test-patched:starts all:hang", syscall.SIGTERM, false, 143, nil},
		{"children_ignore_term_and_start_others", "code:stubborn-starts all:hang", syscall.SIGTERM, false, 143, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := suiteNewFixture(t)
			cmd := f.command(tc.stubCase, nil)
			// Standard error is a file, so that a process that outlives the
			// script holds no pipe that Wait would wait for. Standard output
			// is a file too, or a pipe whose reading end the test closes.
			dir := t.TempDir()
			stdoutPath, stderrPath := filepath.Join(dir, "out"), filepath.Join(dir, "err")
			stdout, err1 := os.Create(stdoutPath)
			stderr, err2 := os.Create(stderrPath)
			reader, pipe, err3 := os.Pipe()
			if err := errors.Join(err1, err2, err3); err != nil {
				t.Fatal(err)
			}
			defer stdout.Close()
			defer stderr.Close()
			defer reader.Close()
			defer pipe.Close()
			cmd.Stdout, cmd.Stderr = stdout, stderr
			if tc.noReader {
				cmd.Stdout = pipe
			}
			// A signal that the test process was started with as ignored, as a
			// background job of a shell ignores INT, would be ignored in the
			// script too, and a shell cannot trap it then. One that the test
			// process handles has its default action in the script.
			handled := make(chan os.Signal, 1)
			signal.Notify(handled, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			err := cmd.Start()
			signal.Stop(handled)
			if err != nil {
				t.Fatal(err)
			}
			pipe.Close()
			done := make(chan struct{})
			go func() {
				cmd.Wait()
				close(done)
			}()
			t.Cleanup(func() {
				cmd.Process.Kill()
				<-done
				// None is left unless the test has failed.
				for range 100 {
					pids := f.processes()
					if len(pids) == 0 {
						return
					}
					for _, pid := range pids {
						syscall.Kill(pid, syscall.SIGKILL)
					}
					time.Sleep(20 * time.Millisecond)
				}
			})

			// The groups that start at once are where the case wants them.
			var ready []string
			for _, name := range first {
				if tc.ended[name] == "" || strings.Contains(tc.stubCase, name+":released") {
					ready = append(ready, name)
				}
			}
			slices.Sort(ready)
			suiteWaitFor(t, "the groups that start at once are not all there", func() bool {
				for name := range tc.ended {
					if slices.Contains(ready, name) {
						continue
					}
					found, _ := filepath.Glob(filepath.Join(f.tmp, "suite.*", name+".status"))
					if len(found) != 1 {
						return false
					}
					if data, err := os.ReadFile(found[0]); err != nil || !strings.HasSuffix(string(data), "\n") {
						return false
					}
				}
				return slices.Equal(f.logged(t, "ready"), ready)
			})
			if tc.noReader {
				reader.Close()
			}
			if tc.signal != 0 {
				err = cmd.Process.Signal(tc.signal)
			} else {
				err = os.WriteFile(f.log+".release", nil, 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-done:
			case <-time.After(60 * time.Second):
				t.Fatal("the script did not end")
			}
			if code := cmd.ProcessState.ExitCode(); code != tc.code {
				t.Errorf("the script ended with %v, want exit status %d", cmd.ProcessState, tc.code)
			}
			// What was killed may take a moment to be gone.
			suiteWaitFor(t, "a process of the run outlived the script", func() bool { return len(f.processes()) == 0 })

			out, err1 := os.ReadFile(stdoutPath)
			errOut, err2 := os.ReadFile(stderrPath)
			if err := errors.Join(err1, err2); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(errOut), "suite: interrupted") || strings.Contains(string(out), "passed") {
				t.Errorf("standard output:\n%s\nstandard error:\n%s", out, errOut)
			}
			// The logs stay, and the last line says where.
			left, err := filepath.Glob(filepath.Join(f.tmp, "*"))
			if err != nil || len(left) != 1 || !strings.HasSuffix(string(errOut), " "+left[0]+"\n") {
				t.Fatalf("TMPDIR holds %q (%v), want one folder that standard error names last:\n%s", left, err, errOut)
			}
			for _, name := range first {
				if _, err := os.Stat(filepath.Join(left[0], name+".log")); err != nil {
					t.Error(err)
				}
			}
			if tc.noReader {
				return
			}
			_, table, ok := strings.Cut(string(out), "== suite: interrupted; the groups that had started:\n")
			if !ok {
				t.Fatalf("the output does not say what the groups had come to:\n%s", out)
			}
			var got, want []string
			for _, line := range strings.Split(strings.TrimSuffix(table, "\n"), "\n") {
				if m := suiteResultLine.FindStringSubmatch(line); m != nil {
					got = append(got, m[1]+" "+m[2])
				} else {
					got = append(got, strings.Join(strings.Fields(line), " "))
				}
			}
			for _, name := range first {
				verdict := tc.ended[name]
				if verdict == "" {
					verdict = hung
				}
				want = append(want, name+" "+verdict)
			}
			if !slices.Equal(got, want) {
				t.Errorf("the groups had come to %q, want %q", got, want)
			}
		})
	}
}
