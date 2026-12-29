package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func root(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func fakePath(t *testing.T, goScript string) string {
	t.Helper()
	return fakePathWithout(t, goScript)
}

// fakePathWithout is fakePath without the named tools.
func fakePathWithout(t *testing.T, goScript string, omit ...string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"git", "make", "sh", "dirname", "cat", "grep", "wc", "flock", "python3"} {
		if slices.Contains(omit, name) {
			continue
		}
		path, err := shLookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if goScript != "" {
		if err := os.WriteFile(filepath.Join(dir, "go"), []byte(testShebang+goScript), 0755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func fixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "scripts"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"scripts/go-tool.sh", ".go-version"} {
		b, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0644); err != nil {
			t.Fatal(err)
		}
	}
	pin, err := os.ReadFile(filepath.Join(dir, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	return dir, strings.TrimSpace(string(pin))
}

func runHelper(t *testing.T, dir, path, action string) (string, error) {
	t.Helper()
	cmd := exec.Command(testShPath, filepath.Join(dir, "scripts/go-tool.sh"), action)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "PATH="+path, "CDPATH=/", "GO111MODULE=off", "GOENV=hostile", "GOWORK=hostile", "GOTOOLCHAIN=auto", "GOPROXY=direct", "GOSUMDB=hostile", "GOFLAGS=-mod=mod", "GOPRIVATE=*", "GONOPROXY=*", "GONOSUMDB=*")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestToolchainResolution(t *testing.T) {
	// These expectations are independent of the helper under test.
	guard := `[ "${GO111MODULE-unset}" = on ] && [ "${GOENV-unset}" = off ] &&
[ "${GOWORK-unset}" = off ] && [ "${GOFLAGS-unset}" = '' ] &&
[ "${GOPRIVATE-unset}" = '' ] && [ "${GONOPROXY-unset}" = none ] &&
[ "${GONOSUMDB-unset}" = none ] || exit 9
`
	clean := []string{"GO111MODULE=on", "GOENV=off", "GOWORK=off", "GOFLAGS=", "GOPRIVATE=", "GONOPROXY=none", "GONOSUMDB=none"}
	for i, hostile := range []string{"GO111MODULE=off", "GOENV=hostile", "GOWORK=hostile", "GOFLAGS=-mod=mod", "GOPRIVATE=*", "GONOPROXY=*", "GONOSUMDB=*"} {
		env := append([]string(nil), clean...)
		env[i] = hostile
		cmd := exec.Command(testShPath, "-c", guard)
		cmd.Env = env
		if err := cmd.Run(); err == nil {
			t.Fatalf("environment guard accepted %s", hostile)
		}
	}
	cmd := exec.Command(testShPath, "-c", guard)
	cmd.Env = clean
	if err := cmd.Run(); err != nil {
		t.Fatalf("environment guard rejected clean environment: %v", err)
	}
	dir, version := fixture(t)
	selectedRoot := filepath.Join(t.TempDir(), "selected toolchain")
	if err := os.MkdirAll(filepath.Join(selectedRoot, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "calls")
	selected := testShebang + guard + "printf 'selected:%s:%s:%s:%s\\n' \"$1\" \"$GOTOOLCHAIN\" \"$GOPROXY\" \"$GOSUMDB\" >> \"$MARKER\"\ncase \"$1\" in version) printf 'go version go" + version + " linux/amd64\\n';; mod|list|test|build) :;; *) exit 3;; esac\n"
	if err := os.WriteFile(filepath.Join(selectedRoot, "bin", "go"), []byte(selected), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MARKER", marker)
	t.Setenv("SELECTED_ROOT", selectedRoot)
	driver := guard + "printf 'driver:%s:%s\\n' \"$1\" \"$GOTOOLCHAIN\" >> \"$MARKER\"\ncase \"$1:$GOTOOLCHAIN\" in env:go" + version + ") [ \"$2\" = GOROOT ] && [ \"$GOPROXY\" = https://proxy.golang.org,direct ] && [ \"$GOSUMDB\" = sum.golang.org ] && printf '%s\\n' \"$SELECTED_ROOT\";; version:local) printf 'go version go1.22.0 linux/amd64\\n';; *) exit 4;; esac\n"
	path := fakePath(t, driver)
	for _, name := range []string{"mkdir", "mktemp", "mv", "rm"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(p, filepath.Join(path, name)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := runHelper(t, dir, path, "doctor"); err == nil || !strings.Contains(out, "run make bootstrap") {
		t.Fatalf("missing state: %s %v", out, err)
	}
	if out, err := runHelper(t, dir, path, "bootstrap"); err != nil {
		t.Fatalf("bootstrap: %s %v", out, err)
	}
	for _, action := range []string{"doctor", "test", "build"} {
		if out, err := runHelper(t, dir, path, action); err != nil {
			t.Fatalf("%s: %s %v", action, out, err)
		}
	}
	calls, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"driver:env:go" + version, "driver:version:local", "selected:mod:local:https://proxy.golang.org,direct:sum.golang.org", "selected:test:local:off:off", "selected:build:local:off:off"} {
		if !strings.Contains(string(calls), want) {
			t.Fatalf("missing %q in %s", want, calls)
		}
	}
	if strings.Contains(string(calls), "driver:version:go") || strings.Contains(string(calls), "driver:test:") {
		t.Fatalf("automatic selection in offline path: %s", calls)
	}
	record := filepath.Join(dir, "build/go-toolchain")
	good, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"stale\n" + filepath.Join(selectedRoot, "bin/go") + "\n", string(good) + "extra\n", version + "\n/does/not/exist/bin/go\n", version + "\nrelative/bin/go\n"} {
		if err := os.WriteFile(record, []byte(bad), 0644); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"doctor", "test", "build"} {
			if out, err := runHelper(t, dir, path, action); err == nil || !strings.Contains(out, "run make bootstrap") {
				t.Fatalf("bad record %q %s: %s %v", bad, action, out, err)
			}
		}
	}
	if err := os.WriteFile(record, good, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".go-version"), []byte("1.99.0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, err := runHelper(t, dir, path, "doctor"); err == nil || !strings.Contains(out, "run make bootstrap") {
		t.Fatalf("changed pin: %s %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".go-version"), []byte(version+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(selectedRoot, "bin", "go"), []byte(testShebang+"printf 'go version go1.2.0 linux/amd64\\n'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := runHelper(t, dir, path, "doctor"); err == nil || !strings.Contains(out, "run make bootstrap") {
		t.Fatalf("mismatched executable: %s %v", out, err)
	}
	if out, err := runHelper(t, dir, path, "bootstrap"); err == nil || !strings.Contains(out, "resolved Go version mismatched") {
		t.Fatalf("mismatched bootstrap: %s %v", out, err)
	}
	exact := fakePath(t, guard+"[ \"$GOTOOLCHAIN\" = local ] && [ \"$GOPROXY\" = off ] && [ \"$GOSUMDB\" = off ] || exit 8\nprintf 'go version go"+version+" linux/amd64\\n'\n")
	if out, err := runHelper(t, dir, exact, "doctor"); err != nil {
		t.Fatalf("exact driver: %s %v", out, err)
	}
	if out, err := runHelper(t, dir, fakePath(t, ""), "doctor"); err == nil || !strings.Contains(out, "missing: go") {
		t.Fatalf("missing driver: %s %v", out, err)
	}
}

// Doctor must run both module checks offline and report each failure with the
// diagnostic of the failing Go command.
func TestDoctorModuleChecks(t *testing.T) {
	dir, pin := fixture(t)
	for _, tc := range []struct{ failing, want string }{
		{"none", "ok: module dependencies available and unmodified offline (go mod verify does not cover the directory replacements in third_party/patched; git protects those copies)\n"},
		{"list", "fail: packages or module dependencies do not load offline (diagnostic above); for a missing module run make bootstrap, for a checksum mismatch restore go.sum, or run chmod -R u+w on the named module directory in the module cache, remove it and run make bootstrap; otherwise fix the failing package"},
		{"mod", "fail: cached module dependencies modified"},
	} {
		path := fakePath(t, `[ "$GOTOOLCHAIN" = local ] && [ "$GOPROXY" = off ] && [ "$GOSUMDB" = off ] || exit 8
[ "$1" != list ] || [ "$*" = "list -deps -test ./..." ] || exit 11
[ "$1" != mod ] || [ "$*" = "mod verify" ] || exit 12
case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
`+tc.failing+`) printf 'go: downloading example.test/mod v1.0.0\ngo: example.test/mod@v1.0.0: diagnostic\n' >&2; exit 1;;
list|mod) :;;
*) exit 10;;
esac
`)
		out, err := runHelper(t, dir, path, "doctor")
		failed := tc.failing != "none"
		if (err != nil) != failed || !strings.Contains(out, tc.want) || strings.Contains(out, "\n  go: example.test/mod@v1.0.0: diagnostic\n") != failed || strings.Contains(out, "go: downloading") {
			t.Fatalf("%s: %s %v", tc.failing, out, err)
		}
	}
}

// A failing Go command that prints nothing, or only download progress, must not
// leave a blank line above the fail line.
func TestDoctorEmptyDiagnostic(t *testing.T) {
	dir, pin := fixture(t)
	for _, tc := range []struct{ name, printed string }{
		{"silent", ":"},
		{"downloading only", "printf 'go: downloading example.test/mod v1.0.0\\n' >&2"},
	} {
		path := fakePath(t, `case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
list) `+tc.printed+`; exit 1;;
*) exit 10;;
esac
`)
		out, err := runHelper(t, dir, path, "doctor")
		if err == nil || !strings.Contains(out, "\n  (no diagnostic from go)\nfail: packages or module dependencies do not load offline") || strings.Contains(out, "go: downloading") || strings.Contains(out, "\n  \n") {
			t.Fatalf("%s: %s %v", tc.name, out, err)
		}
	}
}

// Doctor reports a missing grep on its own line and does not run Go; the other
// actions refuse to continue.
func TestDoctorMissingGrep(t *testing.T) {
	dir, pin := fixture(t)
	path := fakePathWithout(t, "printf x > invoked\nprintf 'go version go"+pin+" linux/amd64\\n'\n", "grep")
	out, err := runHelper(t, dir, path, "doctor")
	if err == nil || !strings.Contains(out, "\nmissing: grep\n") || !strings.Contains(out, "ok: go available\n") || strings.Contains(out, "invalid Go toolchain pin") || strings.Contains(out, "ok: go version") {
		t.Fatalf("doctor without grep: %s %v", out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "invoked")); err == nil {
		t.Fatal("doctor ran Go without grep")
	}
	for _, action := range []string{"bootstrap", "test"} {
		out, err := runHelper(t, dir, path, action)
		if err == nil || !strings.Contains(out, "missing: grep") || strings.Contains(out, "invalid Go toolchain pin") {
			t.Fatalf("%s without grep: %s %v", action, out, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "invoked")); err == nil {
		t.Fatal("an action ran Go without grep")
	}
}

func TestDoctorMissingFlock(t *testing.T) {
	checkMissingTestTool(t, "flock")
}

func TestDoctorMissingPython3(t *testing.T) {
	checkMissingTestTool(t, "python3")
}

// Doctor can still check Go without these tools. Bootstrap must stop before running Go.
func checkMissingTestTool(t *testing.T, tool string) {
	t.Helper()
	dir, pin := fixture(t)
	path := fakePathWithout(t, "printf x > invoked\nprintf 'go version go"+pin+" linux/amd64\\n'\n", tool)
	missing := "missing: " + tool + "\n"
	if out, err := runHelper(t, dir, path, "bootstrap"); err == nil || out != missing {
		t.Fatalf("bootstrap without %s: %s %v", tool, out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "invoked")); err == nil {
		t.Fatalf("bootstrap ran Go without %s", tool)
	}
	out, err := runHelper(t, dir, path, "doctor")
	if err == nil || strings.Count(out, "\n"+missing) != 1 || !strings.Contains(out, "\nok: go version go"+pin+" ") || !strings.Contains(out, "\nok: module dependencies available") {
		t.Fatalf("doctor without %s: %s %v", tool, out, err)
	}
	if !strings.Contains(agentInstructions(t), " grep, flock, python3 and a Go driver") {
		t.Error("the prerequisite list must name flock and python3")
	}
}

func TestBootstrapPreview(t *testing.T) {
	dir := fakePath(t, "exit 99\n")
	cmd := exec.Command(filepath.Join(dir, "make"), "-n", "bootstrap")
	cmd.Dir = root(t)
	cmd.Env = append(os.Environ(), "PATH="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "sh scripts/go-tool.sh bootstrap") {
		t.Fatalf("preview %s; error %v", out, err)
	}
}

// Invalid pins must fail before the driver can execute, even through make.
func TestInvalidPin(t *testing.T) {
	for _, pin := range []string{"1.27.2; printf x > injected", "1.27.2\n1.27.3", "1.027.2", "1.27", "1.27.02", "1.20.1", "1.27.2$(printf x > injected)"} {
		t.Run(pin, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Mkdir(filepath.Join(dir, "scripts"), 0755); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"Makefile", "scripts/go-tool.sh"} {
				b, err := os.ReadFile(filepath.Join(root(t), name))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, name), b, 0644); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, ".go-version"), []byte(pin+"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			driver := fakePath(t, "printf x > invoked\nexit 0\n")
			positive := exec.Command(filepath.Join(driver, "go"))
			positive.Dir = dir
			if out, err := positive.CombinedOutput(); err != nil {
				t.Fatalf("positive driver: %s: %v", out, err)
			}
			if err := os.Remove(filepath.Join(dir, "invoked")); err != nil {
				t.Fatalf("positive driver did not create marker: %v", err)
			}
			for _, action := range []string{"bootstrap", "doctor", "test-dev"} {
				cmd := exec.Command(filepath.Join(driver, "make"), "SHELL="+testShPath, action)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "PATH="+driver)
				out, err := cmd.CombinedOutput()
				if err == nil || !strings.Contains(string(out), "error: invalid Go toolchain pin") {
					t.Fatalf("%s: %s; %v", action, out, err)
				}
			}
			for _, name := range []string{"invoked", "injected"} {
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Fatalf("marker %s: expected not-exist, got %v", name, err)
				}
			}
		})
	}
}

func TestMissingBootstrapDriver(t *testing.T) {
	dir, _ := fixture(t)
	if out, err := runHelper(t, dir, fakePath(t, ""), "bootstrap"); err == nil || !strings.Contains(out, "missing: Go bootstrap driver") {
		t.Fatalf("%s: %v", out, err)
	}
}

func TestBuildForwardsArgumentsWithOfflineSelection(t *testing.T) {
	dir, pin := fixture(t)
	path := fakePath(t, `[ "$GOTOOLCHAIN" = local ] && [ "$GOPROXY" = off ] && [ "$GOSUMDB" = off ] || exit 8
case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
build) shift; [ "$#" = 4 ] && [ "$1" = -trimpath ] && [ "$2" = -o ] && [ "$3" = 'some output' ] && [ "$4" = ./qualification/host/cmd/probe ] || exit 9;;
*) exit 10;;
esac
`)
	cmd := exec.Command(testShPath, filepath.Join(dir, "scripts/go-tool.sh"), "build", "-trimpath", "-o", "some output", "./qualification/host/cmd/probe")
	cmd.Env = append(os.Environ(), "PATH="+path, "GOTOOLCHAIN=auto", "GOPROXY=direct", "GOSUMDB=hostile")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build: %s %v", out, err)
	}
}

// A test run under a shell named by $ATANIQ_TEST_SH is never cached: the
// tests read the variable before Go records what they consult, so a cached
// result of a run under another shell could stand for it. The wrapper puts
// -count=1 before the arguments of a test (and only of a test) when the
// variable is set and not empty, and passes them on unchanged otherwise.
// Go takes -C DIR only as the first flag, so a leading -C DIR, --C DIR,
// -C=DIR or --C=DIR stays ahead of the count, and a -C with no directory
// goes to Go unchanged, for Go to refuse.
func TestGoToolTestUncachedUnderSelectedShell(t *testing.T) {
	dir, pin := fixture(t)
	path := fakePath(t, `case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n'; exit 0;;
esac
printf '%s\n' "$@"
`)
	base := append(environWithoutTestSh(), "PATH="+path)
	for _, c := range []struct {
		name string
		env  []string
		args []string
		want string
	}{
		{"test with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "./tests/", "-run", "X"}, "test\n-count=1\n./tests/\n-run\nX\n"},
		{"test with the shell unset", nil, []string{"test", "./tests/"}, "test\n./tests/\n"},
		{"test with the shell empty", []string{testShEnv + "="}, []string{"test", "./tests/"}, "test\n./tests/\n"},
		{"build with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"build", "-o", "x", "./cmd/ataniqd"}, "build\n-o\nx\n./cmd/ataniqd\n"},
		{"test -C DIR with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "-C", "d", "-run", "X", "./..."}, "test\n-C\nd\n-count=1\n-run\nX\n./...\n"},
		{"test -C=DIR with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "-C=d", "./..."}, "test\n-C=d\n-count=1\n./...\n"},
		{"test --C DIR with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "--C", "d", "./..."}, "test\n--C\nd\n-count=1\n./...\n"},
		{"test --C=DIR with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "--C=d", "./..."}, "test\n--C=d\n-count=1\n./...\n"},
		{"test -C with no directory and the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "-C"}, "test\n-C\n"},
		{"test without -C and the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"test", "./x"}, "test\n-count=1\n./x\n"},
		{"test -C DIR with the shell unset", nil, []string{"test", "-C", "d", "./..."}, "test\n-C\nd\n./...\n"},
		{"build -C DIR with the shell set", []string{testShEnv + "=/usr/bin/dash"}, []string{"build", "-C", "d", "./cmd/ataniqd"}, "build\n-C\nd\n./cmd/ataniqd\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cmd := exec.Command(testShPath, append([]string{filepath.Join(dir, "scripts/go-tool.sh")}, c.args...)...)
			cmd.Env = append(slices.Clone(base), c.env...)
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("%s: %v", out, err)
			}
			if string(out) != c.want {
				t.Errorf("go got %q, want %q", out, c.want)
			}
		})
	}
}

func TestMakefileTestTimeout(t *testing.T) {
	for target, runs := range map[string]int{
		"test": 2, "test-dash": 1, "test-patched": 1, "test-canary": 1,
		"test-ownerchannel": 2, "test-devlaunch": 1, "test-dev": 1,
	} {
		for _, timeout := range []string{"40m", "17m"} {
			cmd := exec.Command("make", "-n", target)
			cmd.Dir = root(t)
			// Keep the caller's TEST_TIMEOUT and MAKEFLAGS out of the default check.
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			if timeout != "40m" {
				cmd.Env = append(cmd.Env, "TEST_TIMEOUT="+timeout)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make -n %s: %v\n%s", target, err, out)
			}
			const test = "sh scripts/go-tool.sh test "
			want := test + "-timeout=" + timeout + " "
			if strings.Count(string(out), test) != runs || strings.Count(string(out), want) != runs {
				t.Errorf("make -n %s: want %d runs with %q\n%s", target, runs, want, out)
			}
		}
	}
}

// The first run of make test names ./tests/ before ./...: go starts the
// packages in the order of the patterns and runs a package named twice once,
// so the slowest package starts first. The run still ends with ./... .
func TestMakefileTestOrder(t *testing.T) {
	cmd := exec.Command("make", "-n", "test")
	cmd.Dir = root(t)
	// Keep the caller's TEST_TIMEOUT and MAKEFLAGS out of the check.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n test: %v\n%s", err, out)
	}
	var runs []string
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "sh scripts/go-tool.sh test ") && strings.Contains(line, " -timeout=") {
			runs = append(runs, line)
		}
	}
	if len(runs) != 2 {
		t.Fatalf("make -n test: want 2 runs, got %d\n%s", len(runs), out)
	}
	fields := strings.Fields(runs[0])
	if len(fields) < 2 || fields[len(fields)-1] != "./..." || fields[len(fields)-2] != "./tests/" {
		t.Errorf("make -n test: the first run must end with ./tests/ ./... in that order\n%s", runs[0])
	}
	if strings.Count(runs[0], "./tests/") != 1 || strings.Count(runs[0], "./...") != 1 {
		t.Errorf("make -n test: the first run names ./tests/ and ./... once each\n%s", runs[0])
	}
}

// Build the Linux home command only after the offline toolchain check.
// Keep the dry run in a fixture with a failing Go driver.
func TestHomeBuild(t *testing.T) {
	dir, _ := fixture(t)
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0644); err != nil {
		t.Fatal(err)
	}
	path := fakePath(t, "exit 10\n")
	cmd := exec.Command(filepath.Join(path, "make"), "-n", "--no-print-directory", "home-build")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+path, "MAKEFLAGS=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n home-build: %v\n%s", err, out)
	}
	want := "sh scripts/go-tool.sh doctor\nmkdir -p build/home\nsh scripts/go-tool.sh build -trimpath -o build/home/ataniq-home ./cmd/ataniq-home\n"
	if string(out) != want {
		t.Errorf("make -n home-build printed\n%swant\n%s", out, want)
	}
	phony := false
	for line := range strings.Lines(string(makefile)) {
		if targets, ok := strings.CutPrefix(line, ".PHONY:"); ok && slices.Contains(strings.Fields(targets), "home-build") {
			phony = true
		}
	}
	if !phony {
		t.Error("home-build must be phony")
	}
	requireInstructionImport(t, instructionEntry)
	requirePhrases(t, instructionRow(t, "make home-build"), "`build/home/`")
}
