package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The shell the shell tests use.
//
// Many tests write a stub or a helper script and run it, or run one of the
// repository's scripts. CI's /bin/sh is dash, and a development host's may be
// bash, which lets through what POSIX does not (a background command keeps
// its stdin under bash and gets /dev/null under dash, for one). So the shell
// of those tests is a setting: $ATANIQ_TEST_SH when it is set (an absolute
// path to an executable; `make test-dash` sets it to dash), else /bin/sh.
// No test names a shell of its own: a stub starts with testShebang, a script
// runs with testShPath as its program, a tools folder that holds an `sh`
// links it to testShPath, and a script that runs `sh` by name has such a
// folder first on its PATH (linkTestSh, testShDir).
//
// What a test must not change is a check of the product: a repository
// script's own first line is #!/bin/sh whatever shell the tests use, and a
// test that pins it reads that line as it is.
const testShEnv = "ATANIQ_TEST_SH"

var (
	// testShPath is the shell the shell tests run scripts with and name in
	// the first line of their stubs.
	testShPath string
	// testShebang is the first line of a stub script, with its newline.
	testShebang string
	// testShErr is set when $ATANIQ_TEST_SH is not usable; TestMain then
	// stops the run before any test starts.
	testShErr error
)

func init() {
	testShPath, testShErr = testShellFrom(os.Getenv(testShEnv))
	testShebang = "#!" + testShPath + "\n"
}

// testShellFrom is the shell for a value of $ATANIQ_TEST_SH: /bin/sh when it
// is empty, else the value when it is an absolute path to a file the current
// user may execute (the kernel's access check, not the mode bits alone: a
// file another user owns with mode 0700 has execute bits and still cannot be
// run).
func testShellFrom(value string) (string, error) {
	if value == "" {
		return "/bin/sh", nil
	}
	if !filepath.IsAbs(value) || filepath.Clean(value) != value {
		return "/bin/sh", fmt.Errorf("%s=%q is not a clean absolute path", testShEnv, value)
	}
	if strings.ContainsAny(value, " \t\n'\"\\$`") {
		return "/bin/sh", fmt.Errorf("%s=%q holds a space or a shell metacharacter, which a shebang line cannot carry", testShEnv, value)
	}
	st, err := os.Stat(value)
	if err != nil {
		return "/bin/sh", fmt.Errorf("%s=%q: %v", testShEnv, value, err)
	}
	if !st.Mode().IsRegular() {
		return "/bin/sh", fmt.Errorf("%s=%q is not an executable file", testShEnv, value)
	}
	// LookPath of a path with a slash checks that path only, with the
	// effective user's access (eaccess X_OK) on Linux.
	if _, err := exec.LookPath(value); err != nil {
		return "/bin/sh", fmt.Errorf("%s=%q is not an executable file for this user: %v", testShEnv, value, err)
	}
	return value, nil
}

// shStub returns a stub script's text with the test shell as its program: a
// text that starts with #!/bin/sh and a newline gets testShebang instead; any
// other text is returned as it is.
func shStub(body string) string {
	if rest, ok := strings.CutPrefix(body, "#!/bin/sh\n"); ok {
		return testShebang + rest
	}
	return body
}

// shLookPath is exec.LookPath, except that `sh` is the test shell: the tools
// folders tests build as a PATH link what it returns.
func shLookPath(name string) (string, error) {
	if name == "sh" {
		return testShPath, nil
	}
	return exec.LookPath(name)
}

// linkTestSh puts `sh`, a link to the test shell, in the folder dir. A test
// whose script runs `sh` by name (sh -n, sh -c, timeout 2 sh, a recipe's
// sh, SH=$(command -v sh)) puts such a folder first on the script's PATH:
// the host's /usr/bin/sh may be bash while the tests run under another.
func linkTestSh(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(testShPath, filepath.Join(dir, "sh")); err != nil {
		t.Fatal(err)
	}
}

// testShDir returns a new folder that holds nothing but the link of
// linkTestSh, for the front of a PATH that has no tools folder of its own.
func testShDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	linkTestSh(t, dir)
	return dir
}

// environWithoutTestSh is os.Environ() without $ATANIQ_TEST_SH, for a test
// that runs scripts/go-tool.sh on a stub go and reads the arguments it got:
// with the variable set the wrapper adds -count=1 to a test, which is the
// run's own setting and not what such a test checks. A test that runs a
// nested make also passes it the empty assignment ATANIQ_TEST_SH= on its
// command line: make test ATANIQ_TEST_SH=... forwards the assignment in
// MAKEFLAGS, which this keeps, and the nested make would set it again. The
// stub and the recipes still run under the test shell: its path is in their
// first line and in make's SHELL, not in the variable.
func environWithoutTestSh() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, testShEnv+"=") {
			env = append(env, kv)
		}
	}
	return env
}

// The shell of this run is the one $ATANIQ_TEST_SH names. Reading the
// variable during a test, after Go has started recording what the tests
// consult, also puts it in the key of Go's test cache for a run of go test
// that does not go through scripts/go-tool.sh, but only when this test runs:
// a -run filter that leaves it out leaves the variable out of the key, and a
// cached result under one shell could stand for a run under another. Through
// the wrapper, which adds -count=1 to a test run with the variable set, no
// run is cached, filtered or not.
func TestTestShellIsTheSetting(t *testing.T) {
	got, err := testShellFrom(os.Getenv(testShEnv))
	if err != nil || got != testShPath {
		t.Errorf("the shell of %s=%q is %q, %v; the tests use %q", testShEnv, os.Getenv(testShEnv), got, err, testShPath)
	}
}

func TestTestShellFrom(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "shell")
	plain := filepath.Join(dir, "plain")
	spaced := filepath.Join(dir, "a shell")
	// othersOnly has execute bits, but not the owner's: the owner, the
	// current user, may not run it, as with a 0700 file another user owns.
	othersOnly := filepath.Join(dir, "others-only")
	for _, f := range []struct {
		path string
		mode os.FileMode
	}{{exe, 0o755}, {plain, 0o644}, {spaced, 0o755}, {othersOnly, 0o611}} {
		if err := os.WriteFile(f.path, []byte("#!/bin/sh\n"), f.mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(f.path, f.mode); err != nil {
			t.Fatal(err)
		}
	}
	type shellCase struct {
		name, value, want, err string
	}
	cases := []shellCase{
		{"unset", "", "/bin/sh", ""},
		{"an executable", exe, exe, ""},
		{"relative", "dash", "", "not a clean absolute path"},
		{"not clean", dir + "/../" + filepath.Base(dir) + "/shell", "", "not a clean absolute path"},
		{"missing", filepath.Join(dir, "none"), "", "no such file"},
		{"not executable", plain, "", "not an executable file"},
		{"a folder", dir, "", "not an executable file"},
		{"a space", spaced, "", "shebang line cannot carry"},
	}
	// Root may run a file that has any execute bit, so the case holds only
	// for another user.
	if os.Geteuid() != 0 {
		cases = append(cases, shellCase{"execute bits this user does not have", othersOnly, "", "not an executable file for this user"})
	}
	for _, c := range cases {
		got, err := testShellFrom(c.value)
		if c.err == "" {
			if err != nil || got != c.want {
				t.Errorf("%s: got %q, %v; want %q", c.name, got, err, c.want)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.err) || !strings.Contains(err.Error(), testShEnv) {
			t.Errorf("%s: error %v; want one naming %s and %q", c.name, err, testShEnv, c.err)
		}
	}
}

func TestShStub(t *testing.T) {
	if got := shStub("#!/bin/sh\necho x\n"); got != testShebang+"echo x\n" {
		t.Errorf("shStub of a /bin/sh stub: %q", got)
	}
	for _, body := range []string{"echo x\n", "#!/bin/bash\necho x\n", "#!/bin/sh -e\necho x\n", ""} {
		if got := shStub(body); got != body {
			t.Errorf("shStub(%q) = %q, want it unchanged", body, got)
		}
	}
}

// A shell whose path holds a % is a usable setting, and the stubs whose
// text is made from a format keep it as it is: the path is an argument of
// the format, never part of it. The shell here is a link named dash%s%d to
// the test shell.
func TestShellPathWithPercentSign(t *testing.T) {
	dir := t.TempDir()
	shell := filepath.Join(dir, "dash%s%d")
	if err := os.Symlink(testShPath, shell); err != nil {
		t.Fatal(err)
	}
	if got, err := testShellFrom(shell); err != nil || got != shell {
		t.Fatalf("testShellFrom(%q) = %q, %v", shell, got, err)
	}
	shebang := "#!" + shell + "\n"
	firstLine := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		line, _, _ := strings.Cut(string(data), "\n")
		return line
	}

	// The run kit's stub that exits with a code.
	exit := filepath.Join(dir, "exit-stub")
	if err := os.WriteFile(exit, []byte(canaryExitStub(shebang, 3)), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := firstLine(exit); got != "#!"+shell {
		t.Errorf("the exit stub's first line is %q", got)
	}
	err := exec.Command(exit).Run()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 3 {
		t.Errorf("the exit stub ended with %v, want exit status 3", err)
	}

	// The fetch helper's switch stub: its stage writes a program whose
	// first line is the shell's.
	ctl, stages := filepath.Join(dir, "ctl"), filepath.Join(dir, "stages")
	calls := filepath.Join(ctl, "calls")
	if err := os.MkdirAll(ctl, 0o700); err != nil {
		t.Fatal(err)
	}
	sw := filepath.Join(dir, "ah-switch")
	if err := os.WriteFile(sw, []byte(ahfStubText(ahfStubSwitch, "ah-switch", shebang, ctl, calls, stages)), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := firstLine(sw); got != "#!"+shell {
		t.Errorf("the switch stub's first line is %q", got)
	}
	input := filepath.Join(dir, "release.tar")
	if err := os.WriteFile(input, []byte("sample release\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sw, "stage", "rel", "x", input)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the switch stub's stage: %v\n%s", err, out)
	}
	runMe := filepath.Join(stages, "rel."+fmt.Sprintf("%016x", 1), "bin", "run-me")
	if got := firstLine(runMe); got != "#!"+shell {
		t.Errorf("the staged program's first line is %q, want %q", got, "#!"+shell)
	}
	if out, err := exec.Command(runMe).CombinedOutput(); err != nil {
		t.Fatalf("the staged program: %v\n%s", err, out)
	}
	if data, err := os.ReadFile(calls); err != nil || !strings.Contains(string(data), "RAN\n") {
		t.Errorf("the staged program did not run: %q, %v", data, err)
	}
}
