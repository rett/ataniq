package tests

// This file holds the guard of make managed-build, the target that builds the
// managed executables of a release: the daemon, the holder, the launcher and
// the home, and the probe and the hook static for Linux/amd64, into
// build/managed/, each under its release name, with no build tag at all. The
// managed activation record names the SHA-256 of exactly these six files, so
// the owner compares the record with what the target builds.
//
// Every check below is a plain function over a Makefile text or over lines (the
// recipe, or what make -n prints) that returns its problems, so that a seeded
// text can drive it and the guard is itself tested: each seeded case gives
// exactly one problem. The checks run on the real Makefile as well, through
// make -n, which runs nothing, and through a real make with a fake Go that
// only logs its arguments. Nothing here runs a built file, and nothing here
// builds one. The file has no build constraint, imports the standard library
// only, and passes with and without any tag.
//
// The checks are:
//  1. NoTagInRecipe: no line of the recipe, and no line make -n prints, holds a
//     build tag in any form (-tags X, -tags=X, a paired list, a GOFLAGS
//     assignment, a continued line);
//  2. DoctorFirst: the rule is exactly "managed-build: doctor", defined once
//     and in .PHONY, and doctor runs before every build;
//  3. ExactRecipe: the recipe is exactly managedBuildRecipe, line for line;
//  4. OnlyBuildDir: every build writes one file under build/managed/, and the
//     one folder made is build/managed;
//  5. ReleaseNames: each of the six commands is built once, under the name of
//     its folder, which is the release name of the layout and of the record;
//  6. StaticProbeAndHook: the probe and the hook are static for Linux/amd64,
//     no other command is, and each command is built with the flags of the
//     target that builds it today;
//  7. Instructions: the shared root rules describe the target.

import (
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	managedBuildTarget = "managed-build"
	managedBuildRule   = "managed-build: doctor"
	managedBuildDir    = "build/managed/"
	// managedBuildStaticEnv is the environment of the two static builds.
	managedBuildStaticEnv = "CGO_ENABLED=0 GOOS=linux GOARCH=amd64"
	// managedBuildDevTag is spelled here only to be refused in the recipe.
	managedBuildDevTag = "ataniq_" + "devlaunch"
)

// managedBuildRecipe is the recipe of the target, each line as it stands after
// its one tab.
var managedBuildRecipe = []string{
	"@mkdir -p build/managed",
	"@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniqd ./cmd/ataniqd",
	"@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-holder ./cmd/ataniq-holder",
	"@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-launcher ./cmd/ataniq-launcher",
	"@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-home ./cmd/ataniq-home",
	"@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-probe ./cmd/ataniq-probe",
	"@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-hook ./cmd/ataniq-hook",
}

// managedBuildCommands are the commands the target builds, in recipe order:
// the six executables of the record.
var managedBuildCommands = []string{"./cmd/ataniqd", "./cmd/ataniq-holder", "./cmd/ataniq-launcher", "./cmd/ataniq-home", "./cmd/ataniq-probe", "./cmd/ataniq-hook"}

// managedBuildStatic are the two commands that run inside the sandbox and so
// are built static for Linux/amd64.
var managedBuildStatic = []string{"./cmd/ataniq-probe", "./cmd/ataniq-hook"}

// managedBuildNotManaged are commands that are named only to be refused: none
// of them is an executable of the record. A command whose folder starts with
// managedBuildCanaryPrefix is refused too.
var managedBuildNotManaged = []string{"./cmd/ataniq-witness", "./cmd/ataniq-desk", "./cmd/ataniq-seat", "./cmd/ataniq-console"}

const managedBuildCanaryPrefix = "./cmd/ataniq-canary"

var managedBuildGoBuild = regexp.MustCompile(`(go-tool\.sh|(^|[^A-Za-z0-9_-])go)\s+build\b`)

var managedBuildGoDirect = regexp.MustCompile(`(^|[^A-Za-z0-9_-])go\s+\S`)

// managedBuildRuleLines returns the rule lines of a Makefile text whose targets
// include target: not a recipe line, not a continued line, not a .PHONY line.
func managedBuildRuleLines(text, target string) []string {
	var rules []string
	continued := false
	for _, line := range strings.Split(text, "\n") {
		was := continued
		continued = strings.HasSuffix(line, "\\")
		if was || strings.HasPrefix(line, "\t") || makePhony.MatchString(line) {
			continue
		}
		if m := makeRuleLine.FindStringSubmatch(line); m != nil && slices.Contains(strings.Fields(m[1]), target) {
			rules = append(rules, line)
		}
	}
	return rules
}

// managedBuildPhonyHas reports whether a .PHONY line, with its continued
// lines, lists target.
func managedBuildPhonyHas(text, target string) bool {
	continued := false
	for _, line := range strings.Split(text, "\n") {
		phony := continued || makePhony.MatchString(line)
		if phony && slices.Contains(strings.Fields(line), target) {
			return true
		}
		continued = phony && strings.HasSuffix(line, "\\")
	}
	return false
}

// managedBuildRecipeOfTarget returns the recipe lines, raw with their tab, of
// the first rule whose only target is target. It stops at the first line that
// is neither a recipe line nor the continuation of one.
func managedBuildRecipeOfTarget(text, target string) []string {
	var recipe []string
	in, continued := false, false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case in && (continued || strings.HasPrefix(line, "\t")):
			recipe = append(recipe, line)
			continued = strings.HasSuffix(line, "\\")
		case in:
			return recipe
		case !makePhony.MatchString(line) && !strings.HasPrefix(line, "\t"):
			if m := makeRuleLine.FindStringSubmatch(line); m != nil {
				if fields := strings.Fields(m[1]); len(fields) == 1 && fields[0] == target {
					in = true
				}
			}
		}
	}
	return recipe
}

// managedBuildRecipeOf returns the recipe lines of make managed-build.
func managedBuildRecipeOf(text string) []string {
	return managedBuildRecipeOfTarget(text, managedBuildTarget)
}

// managedBuildTabbed shows recipe lines as they stand in a Makefile.
func managedBuildTabbed(lines []string) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString("\t" + line + "\n")
	}
	return b.String()
}

// managedBuildRuleProblems holds the rule of make managed-build to one line,
// exactly "managed-build: doctor", defined once and listed in a .PHONY line.
func managedBuildRuleProblems(text string) []string {
	var problems []string
	rules := managedBuildRuleLines(text, managedBuildTarget)
	for _, rule := range rules {
		if rule != managedBuildRule {
			problems = append(problems, fmt.Sprintf("the rule of %s is %q, and nothing but %q is allowed: doctor its sole prerequisite, no other target, no ::, no recipe on the rule line, no continuation", managedBuildTarget, rule, managedBuildRule))
		}
	}
	switch {
	case len(rules) == 0:
		problems = append(problems, "no rule of "+managedBuildTarget)
	case len(rules) > 1:
		problems = append(problems, fmt.Sprintf("%d rules of %s, and one is allowed", len(rules), managedBuildTarget))
	}
	if !managedBuildPhonyHas(text, managedBuildTarget) {
		problems = append(problems, managedBuildTarget+" is not in a .PHONY line")
	}
	return problems
}

// managedBuildRecipeProblems holds the recipe of make managed-build to exactly
// managedBuildRecipe, each line after one tab: no line more or less, none
// reordered, none continued.
func managedBuildRecipeProblems(text string) []string {
	got := managedBuildRecipeOf(text)
	var want []string
	for _, line := range managedBuildRecipe {
		want = append(want, "\t"+line)
	}
	if slices.Equal(got, want) {
		return nil
	}
	return []string{fmt.Sprintf("the recipe of %s is\n%s\nand it must be exactly\n%s", managedBuildTarget, strings.Join(got, "\n"), strings.Join(want, "\n"))}
}

// managedBuildTagProblems reads recipe lines, or the lines make -n prints, and
// refuses a line that holds a build tag in any form: -tags X, -tags=X, --tags,
// a GOFLAGS assignment or any name that starts with ataniq_. One problem is
// reported per line.
func managedBuildTagProblems(lines []string) []string {
	var problems []string
	for _, line := range lines {
		for _, marker := range []string{"-tags", "--tags", "GOFLAGS", "ataniq_"} {
			if strings.Contains(line, marker) {
				problems = append(problems, fmt.Sprintf("%q holds %q, and managed-build builds with no build tag", line, marker))
				break
			}
		}
	}
	return problems
}

// managedBuildBare is a recipe line without its tab and its @, or a line make
// -n printed, which has neither.
func managedBuildBare(line string) string {
	return strings.TrimPrefix(strings.TrimPrefix(line, "\t"), "@")
}

// managedBuildFlags reads the -o values of a Go build line and its last word,
// the package.
func managedBuildFlags(fields []string) (outs []string, pkg string) {
	for i := 0; i < len(fields); i++ {
		switch f := fields[i]; {
		case f == "-o":
			value := ""
			if i+1 < len(fields) {
				value = fields[i+1]
				i++
			}
			outs = append(outs, value)
		case strings.HasPrefix(f, "-o="):
			outs = append(outs, strings.TrimPrefix(f, "-o="))
		}
	}
	if len(fields) > 0 {
		pkg = fields[len(fields)-1]
	}
	return outs, pkg
}

// managedBuildDirLineProblem is the first problem of one line, or "".
func managedBuildDirLineProblem(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	if fields[0] == "mkdir" && strings.Join(fields, " ") != "mkdir -p build/managed" {
		return fmt.Sprintf("%q makes a folder, and nothing but \"mkdir -p build/managed\" is allowed", line)
	}
	if managedBuildGoBuild.MatchString(line) {
		outs, _ := managedBuildFlags(fields)
		if len(outs) != 1 {
			return fmt.Sprintf("%q has %d -o flags, and exactly one is required: Go would write into the checkout root", line, len(outs))
		}
		out := outs[0]
		switch {
		case path.IsAbs(out):
			return fmt.Sprintf("%q writes to the absolute path %s", line, out)
		case !strings.HasPrefix(out, managedBuildDir):
			return fmt.Sprintf("%q writes %s, which is outside %s", line, out, managedBuildDir)
		case slices.Contains(strings.Split(out, "/"), ".."):
			return fmt.Sprintf("%q writes %s, which climbs out with ..", line, out)
		case path.Clean(out) != out:
			return fmt.Sprintf("%q writes %s, which is not a clean path", line, out)
		}
	}
	for _, field := range fields {
		for from := 0; ; {
			i := strings.Index(field[from:], "build/")
			if i < 0 {
				break
			}
			rest := field[from+i:]
			if rest != "build/managed" && !strings.HasPrefix(rest, managedBuildDir) {
				return fmt.Sprintf("%q names %s, outside build/managed", line, rest)
			}
			from += i + len("build/")
		}
	}
	return ""
}

// managedBuildDirProblems reads recipe lines, or the lines make -n prints, and
// refuses a build that writes outside build/managed/ and a mkdir of any other
// folder. One problem is reported per line.
func managedBuildDirProblems(lines []string) []string {
	var problems []string
	for _, line := range lines {
		if p := managedBuildDirLineProblem(managedBuildBare(line)); p != "" {
			problems = append(problems, p)
		}
	}
	return problems
}

// managedBuildNameProblems reads the same lines and holds each build to its
// command and its output name: the output base is the command's own name, which
// is its release name, each of the six commands is built once, and no command
// that is not an executable of the record is built.
func managedBuildNameProblems(lines []string) []string {
	var problems []string
	built := map[string]int{}
	for _, raw := range lines {
		line := managedBuildBare(raw)
		if !managedBuildGoBuild.MatchString(line) {
			continue
		}
		outs, pkg := managedBuildFlags(strings.Fields(line))
		switch {
		case slices.Contains(managedBuildNotManaged, pkg) || strings.HasPrefix(pkg, managedBuildCanaryPrefix):
			problems = append(problems, fmt.Sprintf("%q builds %s, which is not a managed executable of the record", line, pkg))
		case !slices.Contains(managedBuildCommands, pkg):
			problems = append(problems, fmt.Sprintf("%q builds %s, which is not one of %v", line, pkg, managedBuildCommands))
		default:
			built[pkg]++
			if len(outs) == 1 && path.Base(outs[0]) != path.Base(pkg) {
				problems = append(problems, fmt.Sprintf("%q names its output %s, and the release name of %s is %s", line, path.Base(outs[0]), pkg, path.Base(pkg)))
			}
		}
	}
	for _, pkg := range managedBuildCommands {
		if built[pkg] != 1 {
			problems = append(problems, fmt.Sprintf("%s is built %d times, and once is required", pkg, built[pkg]))
		}
	}
	return problems
}

// managedBuildStaticProblems reads the same lines and holds the probe and the
// hook to the static environment, every other build to none, and every build
// to the helper: no line runs go directly.
func managedBuildStaticProblems(lines []string) []string {
	var problems []string
	for _, raw := range lines {
		line := managedBuildBare(raw)
		if !managedBuildGoBuild.MatchString(line) {
			continue
		}
		_, pkg := managedBuildFlags(strings.Fields(line))
		const helper = "sh scripts/go-tool.sh build "
		switch {
		case managedBuildGoDirect.MatchString(line) && !strings.Contains(line, "go-tool.sh"):
			problems = append(problems, fmt.Sprintf("%q runs go directly, and every build goes through scripts/go-tool.sh", line))
		case slices.Contains(managedBuildStatic, pkg):
			if !strings.HasPrefix(line, managedBuildStaticEnv+" "+helper) {
				problems = append(problems, fmt.Sprintf("%q builds %s, which must start with %q: it runs inside the sandbox, so it is static for Linux/amd64", line, pkg, managedBuildStaticEnv+" "+helper))
			}
		default:
			if !strings.HasPrefix(line, helper) {
				problems = append(problems, fmt.Sprintf("%q builds %s, which must start with %q", line, pkg, helper))
			} else if strings.Contains(line, "CGO_ENABLED") || strings.Contains(line, "GOOS") || strings.Contains(line, "GOARCH") {
				problems = append(problems, fmt.Sprintf("%q sets a build environment for %s, which is built as the host builds it", line, pkg))
			}
		}
	}
	return problems
}

var managedBuildRecordExe = regexp.MustCompile(`(?m)^\s*(Exe\w+)\s+Executable\s*=\s*"([^"]+)"`)

// managedBuildRenderExes is the line of record.go that lists the render pair,
// the two executables a dev waiver's builds may hold and a release record
// never does: they are no managed executable of a release.
var managedBuildRenderExes = regexp.MustCompile(`(?m)^var renderExecutables = \[\]Executable\{([^}]*)\}$`)

var managedBuildLayoutExe = regexp.MustCompile(`(?m)^\s*(?:DaemonExe|HolderExe|LauncherExe|HomeExe|ProbeExe|HookExe):\s*"([^"]+)"`)

// managedBuildRecordNames returns the six executable names of the release
// activation record (the Executable constants of record.go but the render
// pair of renderExecutables) and the six release names of the layout, each
// sorted, read as text: this package must not import either one
// (internal/hostlayout holds a file whose constraint names a tag).
func managedBuildRecordNames(t *testing.T) (record, layout []string) {
	t.Helper()
	readFile := func(name string) string {
		b, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	rec := readFile("internal/activation/record.go")
	pair := managedBuildRenderExes.FindAllStringSubmatch(rec, -1)
	if len(pair) != 1 {
		t.Fatalf("record.go has %d lines of renderExecutables, want 1", len(pair))
	}
	render := strings.Split(strings.ReplaceAll(pair[0][1], " ", ""), ",")
	if len(render) != 2 {
		t.Fatalf("renderExecutables names %q, want the two of the render pair", render)
	}
	for _, m := range managedBuildRecordExe.FindAllStringSubmatch(rec, -1) {
		if !slices.Contains(render, m[1]) {
			record = append(record, m[2])
		}
	}
	slices.Sort(record)
	for _, m := range managedBuildLayoutExe.FindAllStringSubmatch(readFile("internal/hostlayout/production.go"), -1) {
		layout = append(layout, m[1])
	}
	slices.Sort(layout)
	return record, layout
}

// managedBuildExpectOne fails unless problems holds exactly one problem that
// contains want, or none when want is empty.
func managedBuildExpectOne(t *testing.T, problems []string, want string) {
	t.Helper()
	if want == "" {
		if len(problems) != 0 {
			t.Fatalf("problems %q, want none", problems)
		}
		return
	}
	if len(problems) != 1 {
		t.Fatalf("%d problems %q, want exactly one holding %q", len(problems), problems, want)
	}
	if !strings.Contains(problems[0], want) {
		t.Fatalf("problem %q does not hold %q", problems[0], want)
	}
}

// managedBuildText is a sample Makefile with the rule of the target.
func managedBuildText(phony, rule string, recipe []string) string {
	return phony + "\n\n" + rule + "\n" + managedBuildTabbed(recipe)
}

// managedBuildWith returns lines with the line at i replaced by repl, or
// removed when repl is empty.
func managedBuildWith(lines []string, i int, repl ...string) []string {
	out := slices.Clone(lines[:i])
	out = append(out, repl...)
	return append(out, lines[i+1:]...)
}

// managedBuildRecipeLines are the lines make -n prints for the recipe: the
// lines without their @.
func managedBuildRecipeLines() []string {
	lines := make([]string, len(managedBuildRecipe))
	for i, line := range managedBuildRecipe {
		lines[i] = managedBuildBare(line)
	}
	return lines
}

// managedBuildMakeFixture is a folder with the helper, the pin and the real
// Makefile.
func managedBuildMakeFixture(t *testing.T) (dir, pin string) {
	t.Helper()
	dir, pin = fixture(t)
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0644); err != nil {
		t.Fatal(err)
	}
	return dir, pin
}

// managedBuildDryRun runs make -n managed-build in a folder with the real
// Makefile and a Go that fails everything, so that a line that ran would show,
// and returns the lines it printed.
func managedBuildDryRun(t *testing.T) []string {
	t.Helper()
	dir, _ := managedBuildMakeFixture(t)
	bin := fakePath(t, "exit 10\n")
	cmd := exec.Command(filepath.Join(bin, "make"), "-n", "--no-print-directory", managedBuildTarget)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin, "MAKEFLAGS=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %s %v", managedBuildTarget, out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "build")); !os.IsNotExist(err) {
		t.Errorf("make -n made build/: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// managedBuildRealRun runs make managed-build for real in a folder with a fake
// Go that answers version (goVersion, or the pin when empty), list and mod,
// logs the environment and the arguments of a build, and fails anything else.
// It returns the folder, the log, the output and make's error.
func managedBuildRealRun(t *testing.T, goVersion string) (dir, log, out string, err error) {
	t.Helper()
	dir, pin := managedBuildMakeFixture(t)
	if goVersion == "" {
		goVersion = "go version go" + pin + " linux/amd64"
	}
	bin := fakePath(t, `case "$1" in
version) printf '%s\n' '`+goVersion+`';;
list|mod) :;;
build) shift; printf '%s\n' "CGO_ENABLED=${CGO_ENABLED-} GOOS=${GOOS-} GOARCH=${GOARCH-} build $*" >> "$LOG";;
*) exit 10;;
esac
`)
	mkdir, lookErr := exec.LookPath("mkdir")
	if lookErr != nil {
		t.Fatal(lookErr)
	}
	if err := os.Symlink(mkdir, filepath.Join(bin, "mkdir")); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "log")
	var env []string
	for _, kv := range environWithoutTestSh() {
		switch {
		case strings.HasPrefix(kv, "CGO_ENABLED="), strings.HasPrefix(kv, "GOOS="), strings.HasPrefix(kv, "GOARCH="), strings.HasPrefix(kv, "GOFLAGS="):
		default:
			env = append(env, kv)
		}
	}
	cmd := exec.Command(filepath.Join(bin, "make"), "SHELL="+testShPath, testShEnv+"=", managedBuildTarget)
	cmd.Dir = dir
	cmd.Env = append(env, "PATH="+bin, "LOG="+logFile, "MAKEFLAGS=")
	combined, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(logFile)
	return dir, string(got), string(combined), err
}

// TestManagedBuildTarget holds make managed-build to its rule and its recipe.
func TestManagedBuildTarget(t *testing.T) {
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(makefile)
	const phony = ".PHONY: managed-build"
	own := managedBuildText(phony, managedBuildRule, managedBuildRecipe)

	t.Run("NoTagInRecipe", func(t *testing.T) {
		if got := managedBuildTagProblems(managedBuildRecipeOf(mk)); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		dry := managedBuildDryRun(t)
		if got := managedBuildTagProblems(dry); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		for _, marker := range []string{"-tags", "ataniq_", "GOFLAGS"} {
			if strings.Contains(strings.Join(dry, "\n"), marker) {
				t.Errorf("make -n holds %q", marker)
			}
		}
		const build = "@sh scripts/go-tool.sh build "
		const rest = "-trimpath -o build/managed/ataniqd ./cmd/ataniqd"
		for _, tc := range []struct {
			name   string
			recipe []string
		}{
			{"canary_tag", managedBuildWith(managedBuildRecipe, 1, build+"-tags "+canaryTag+" "+rest)},
			{"owner_tag", managedBuildWith(managedBuildRecipe, 1, build+"-tags "+ownerTag+" "+rest)},
			{"dev_tag", managedBuildWith(managedBuildRecipe, 1, build+"-tags "+managedBuildDevTag+" "+rest)},
			{"paired_tags", managedBuildWith(managedBuildRecipe, 1, build+"-tags "+ownerTag+","+canaryTag+" "+rest)},
			{"tags_equals_form", managedBuildWith(managedBuildRecipe, 1, build+"-tags=netgo "+rest)},
			{"goflags_assignment", managedBuildWith(managedBuildRecipe, 1, "@GOFLAGS=-tags=x sh scripts/go-tool.sh build "+rest)},
			{"continued_line_tag", managedBuildWith(managedBuildRecipe, 1, build+rest+" \\", "-tags x")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				managedBuildExpectOne(t, managedBuildTagProblems(tc.recipe), "managed-build builds with no build tag")
			})
		}
	})

	t.Run("DoctorFirst", func(t *testing.T) {
		if got := managedBuildRuleProblems(mk); len(got) != 0 {
			t.Fatalf("problems on the Makefile: %q", got)
		}
		lines := managedBuildDryRun(t)
		if lines[0] != "sh scripts/go-tool.sh doctor" {
			t.Errorf("the first line of make -n is %q, want doctor's", lines[0])
		}
		for _, line := range lines[1:] {
			if !strings.Contains(line, "build/managed") {
				t.Errorf("make -n printed %q, which is not a line of managed-build", line)
			}
		}
		_, pin := fixture(t)
		dir, log, out, err := managedBuildRealRun(t, "")
		if err != nil {
			t.Fatalf("make %s: %s %v", managedBuildTarget, out, err)
		}
		doctor := strings.Index(out, "ok: go version go"+pin)
		if doctor < 0 {
			t.Errorf("doctor's line is not in the output:\n%s", out)
		}
		if log == "" {
			t.Errorf("nothing was built in %s", dir)
		}
		// A failed doctor stops every build.
		_, log, out, err = managedBuildRealRun(t, "go version go1.0.0 linux/amd64")
		if err == nil {
			t.Errorf("make %s passed with another Go version:\n%s", managedBuildTarget, out)
		}
		if log != "" {
			t.Errorf("a build ran after a failed doctor:\n%s", log)
		}
		if got := managedBuildRuleProblems(""); len(got) == 0 || !strings.Contains(got[0], "no rule of managed-build") {
			t.Errorf("an empty Makefile gives %q, want the rule's absence", got)
		}
		for _, tc := range []struct{ name, text, want string }{
			{"other_prerequisite", managedBuildText(phony, "managed-build: doctor other", managedBuildRecipe), "nothing but \"managed-build: doctor\" is allowed"},
			{"no_prerequisite", managedBuildText(phony, "managed-build:", managedBuildRecipe), "nothing but \"managed-build: doctor\" is allowed"},
			{"double_colon", managedBuildText(phony, "managed-build:: doctor", managedBuildRecipe), "nothing but \"managed-build: doctor\" is allowed"},
			{"recipe_on_rule_line", managedBuildText(phony, "managed-build: doctor ; @echo hi", managedBuildRecipe), "nothing but \"managed-build: doctor\" is allowed"},
			{"shared_rule", managedBuildText(phony, "other managed-build: doctor", managedBuildRecipe), "nothing but \"managed-build: doctor\" is allowed"},
			{"second_rule", own + "\n" + managedBuildRule + "\n" + managedBuildTabbed(managedBuildRecipe), "2 rules of managed-build"},
			{"not_phony", managedBuildText(".PHONY: other", managedBuildRule, managedBuildRecipe), "managed-build is not in a .PHONY line"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				managedBuildExpectOne(t, managedBuildRuleProblems(tc.text), tc.want)
			})
		}
	})

	t.Run("ExactRecipe", func(t *testing.T) {
		if got := managedBuildRecipeProblems(mk); len(got) != 0 {
			t.Fatalf("problems on the Makefile: %q", got)
		}
		want := append([]string{"sh scripts/go-tool.sh doctor"}, managedBuildRecipeLines()...)
		if got := managedBuildDryRun(t); !slices.Equal(got, want) {
			t.Errorf("make -n printed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		dir, log, out, err := managedBuildRealRun(t, "")
		if err != nil {
			t.Fatalf("make %s: %s %v", managedBuildTarget, out, err)
		}
		var wantLog string
		for _, cmd := range managedBuildCommands {
			static := "CGO_ENABLED= GOOS= GOARCH="
			if slices.Contains(managedBuildStatic, cmd) {
				static = "CGO_ENABLED=0 GOOS=linux GOARCH=amd64"
			}
			wantLog += static + " build -trimpath -o build/managed/" + path.Base(cmd) + " " + cmd + "\n"
		}
		if log != wantLog {
			t.Errorf("go ran\n%s\nwant\n%s", log, wantLog)
		}
		entries, err := os.ReadDir(filepath.Join(dir, "build"))
		if err != nil || len(entries) != 1 || entries[0].Name() != "managed" || !entries[0].IsDir() {
			t.Errorf("build/ holds %v (%v), want build/managed/ alone", entries, err)
		}
		reordered := slices.Clone(managedBuildRecipe)
		reordered[2], reordered[3] = reordered[3], reordered[2]
		continued := slices.Clone(managedBuildRecipe)
		continued[2] += " \\"
		for _, tc := range []struct {
			name   string
			recipe []string
		}{
			{"extra_line", append(slices.Clone(managedBuildRecipe), "@echo extra")},
			{"missing_line", managedBuildRecipe[:len(managedBuildRecipe)-1]},
			{"reordered", reordered},
			{"continued_line", continued},
			{"runs_a_built_binary", append(slices.Clone(managedBuildRecipe), "@./build/managed/ataniqd --version")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				managedBuildExpectOne(t, managedBuildRecipeProblems(managedBuildText(phony, managedBuildRule, tc.recipe)), "the recipe of managed-build is")
			})
		}
	})

	t.Run("OnlyBuildDir", func(t *testing.T) {
		if got := managedBuildDirProblems(managedBuildRecipeOf(mk)); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		if got := managedBuildDirProblems(managedBuildDryRun(t)); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		ignore, err := os.ReadFile(filepath.Join(root(t), ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(strings.Split(string(ignore), "\n"), "build/") {
			t.Error(".gitignore does not hold the line build/")
		}
		const build = "@sh scripts/go-tool.sh build -trimpath "
		for _, tc := range []struct{ name, line, want string }{
			{"no_output_flag", build + "./cmd/ataniqd", "has 0 -o flags"},
			{"output_outside_folder", build + "-o build/canary/ataniqd ./cmd/ataniqd", "outside build/managed/"},
			{"output_in_dev_folder", build + "-o build/devlaunch/ataniqd ./cmd/ataniqd", "outside build/managed/"},
			{"output_climbs_out", build + "-o build/managed/../ataniqd ./cmd/ataniqd", "climbs out with .."},
			{"absolute_output", build + "-o /usr/lib/ataniq/ataniqd ./cmd/ataniqd", "absolute path"},
			{"mkdir_other_folder", "@mkdir -p build", "nothing but \"mkdir -p build/managed\" is allowed"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				recipe := managedBuildWith(managedBuildRecipe, 1, tc.line)
				if strings.HasPrefix(tc.line, "@mkdir") {
					recipe = managedBuildWith(managedBuildRecipe, 0, tc.line)
				}
				managedBuildExpectOne(t, managedBuildDirProblems(recipe), tc.want)
			})
		}
	})

	t.Run("ReleaseNames", func(t *testing.T) {
		if got := managedBuildNameProblems(managedBuildRecipeOf(mk)); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		if got := managedBuildNameProblems(managedBuildDryRun(t)); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		var bases []string
		for _, line := range managedBuildRecipeOf(mk) {
			if managedBuildGoBuild.MatchString(line) {
				outs, _ := managedBuildFlags(strings.Fields(line))
				if len(outs) != 1 {
					t.Fatalf("%q has %d -o flags", line, len(outs))
				}
				bases = append(bases, path.Base(outs[0]))
			}
		}
		slices.Sort(bases)
		record, layout := managedBuildRecordNames(t)
		if len(record) != 6 || len(layout) != 6 {
			t.Fatalf("read %d names of the record and %d of the layout, want 6 each", len(record), len(layout))
		}
		if !slices.Equal(bases, record) {
			t.Errorf("the target builds %v, and the record names %v", bases, record)
		}
		if !slices.Equal(bases, layout) {
			t.Errorf("the target builds %v, and the release layout names %v", bases, layout)
		}
		const build = "@sh scripts/go-tool.sh build -trimpath -o "
		for _, tc := range []struct {
			name   string
			recipe []string
			want   string
		}{
			{"dev_suffix", managedBuildWith(managedBuildRecipe, 1, build+"build/managed/ataniqd-devlaunch ./cmd/ataniqd"), "the release name of ./cmd/ataniqd is ataniqd"},
			{"witness_built", append(slices.Clone(managedBuildRecipe), build+"build/managed/ataniq-witness ./cmd/ataniq-witness"), "not a managed executable of the record"},
			{"desk_built", append(slices.Clone(managedBuildRecipe), build+"build/managed/ataniq-desk ./cmd/ataniq-desk"), "not a managed executable of the record"},
			{"canary_command_built", append(slices.Clone(managedBuildRecipe), build+"build/managed/ataniq-canary ./cmd/ataniq-canary"), "not a managed executable of the record"},
			{"name_of_another_command", managedBuildWith(managedBuildRecipe, 1, build+"build/managed/ataniq-home ./cmd/ataniqd"), "the release name of ./cmd/ataniqd is ataniqd"},
			{"command_missing", managedBuildWith(managedBuildRecipe, 4), "./cmd/ataniq-home is built 0 times"},
			{"built_twice", append(slices.Clone(managedBuildRecipe), managedBuildRecipe[1]), "./cmd/ataniqd is built 2 times"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				managedBuildExpectOne(t, managedBuildNameProblems(tc.recipe), tc.want)
			})
		}
	})

	t.Run("StaticProbeAndHook", func(t *testing.T) {
		if got := managedBuildStaticProblems(managedBuildRecipeOf(mk)); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		if got := managedBuildStaticProblems(managedBuildDryRun(t)); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		// Each command is built with the flags of the target that builds it
		// today, only its output moved. A later row that changes or removes
		// one of those targets edits this comparison in the same change.
		for _, tc := range []struct {
			name, target string
			line         int
			from, to     string
		}{
			{"probe", "qualification-leadsandbox-build", 5, "build/managed/ataniq-probe", "build/ataniq-probe"},
			{"hook", "canary-build", 6, "build -trimpath -o build/managed/ataniq-hook", "build -tags " + canaryTag + " -trimpath -o build/canary/ataniq-hook"},
			{"home", "home-build", 4, "build/managed/ataniq-home", "build/home/ataniq-home"},
		} {
			line := "\t" + strings.Replace(managedBuildRecipe[tc.line], tc.from, tc.to, 1)
			if !slices.Contains(managedBuildRecipeOfTarget(mk, tc.target), line) {
				t.Errorf("make %s does not build the %s with the flags of make managed-build: no line %q", tc.target, tc.name, line)
			}
		}
		const rest = "-trimpath -o build/managed/ataniqd ./cmd/ataniqd"
		for _, tc := range []struct {
			name   string
			recipe []string
			want   string
		}{
			{"probe_not_static", managedBuildWith(managedBuildRecipe, 5, "@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-probe ./cmd/ataniq-probe"), "builds ./cmd/ataniq-probe, which must start with"},
			{"hook_not_static", managedBuildWith(managedBuildRecipe, 6, "@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-hook ./cmd/ataniq-hook"), "builds ./cmd/ataniq-hook, which must start with"},
			{"daemon_static", managedBuildWith(managedBuildRecipe, 1, "@"+managedBuildStaticEnv+" sh scripts/go-tool.sh build "+rest), "builds ./cmd/ataniqd, which must start with"},
			{"other_arch", managedBuildWith(managedBuildRecipe, 5, "@CGO_ENABLED=0 GOOS=linux GOARCH=arm64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-probe ./cmd/ataniq-probe"), "builds ./cmd/ataniq-probe, which must start with"},
			{"runs_go_directly", managedBuildWith(managedBuildRecipe, 1, "@go build -o build/managed/ataniqd ./cmd/ataniqd"), "runs go directly"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				managedBuildExpectOne(t, managedBuildStaticProblems(tc.recipe), tc.want)
			})
		}
	})

	t.Run("Instructions", func(t *testing.T) {
		row := instructionRow(t, "make managed-build")
		requirePhrases(t, row, "`build/managed/`", "with no build tag", "No CI job uses it yet", "`./tests/ -run 'ManagedBuild\\|CanaryTag\\|OwnerChannelTag'`")
		rules := agentInstructions(t)
		requirePhrases(t, rules, "An agent never runs a file of `build/devlaunch/` or `build/managed/`. Managed commands run only on an AI host, installed by root.")
		for line := range strings.Lines(rules) {
			if strings.Contains(line, managedBuildTarget) {
				forbidPhrases(t, line, canaryTag, ownerTag, managedBuildDevTag)
			}
		}
	})
}
