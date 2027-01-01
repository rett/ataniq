package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The guard of make local-package, which builds the Debian package of the
// one-machine mode. It uses the readers of managed_build_test.go. Nothing here
// builds or runs a program of Ataniq.

const (
	localPackageTarget = "local-package"
	localPackageStatic = "@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath "
	localPackageStamp  = `-ldflags "-X main.version=$$(cat VERSION)" `
)

var localPackageRecipe = []string{
	"@mkdir -p build/local",
	localPackageStatic + localPackageStamp + "-o build/local/ataniq ./cmd/ataniq",
	localPackageStatic + localPackageStamp + "-o build/local/ataniq-holder ./cmd/ataniq-holder",
	localPackageStatic + localPackageStamp + "-o build/local/ataniq-egress ./cmd/ataniq-egress",
	localPackageStatic + localPackageStamp + "-o build/local/ataniq-phone ./cmd/ataniq-phone",
	localPackageStatic + "-o build/local/ataniq-probe ./cmd/ataniq-probe",
	localPackageStatic + "-o build/local/ataniq-console ./cmd/ataniq-console",
	"@sh scripts/go-tool.sh build -trimpath -o build/local/write-deb ./packaging/deb",
	"@./build/local/write-deb",
}

func TestLocalPackageTarget(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if rules := managedBuildRuleLines(text, localPackageTarget); !slices.Equal(rules, []string{"local-package: doctor"}) {
		t.Errorf("rules %q, want one, with doctor its sole prerequisite", rules)
	}
	if !managedBuildPhonyHas(text, localPackageTarget) {
		t.Error("local-package is not in a .PHONY line")
	}
	recipe := managedBuildRecipeOfTarget(text, localPackageTarget)
	if want := strings.TrimSuffix(managedBuildTabbed(localPackageRecipe), "\n"); strings.Join(recipe, "\n") != want {
		t.Errorf("the recipe is\n%s\nand it must be exactly\n%s", strings.Join(recipe, "\n"), want)
	}
	for _, line := range recipe {
		for _, marker := range []string{"-tags", "GOFLAGS", "ataniq_"} {
			if strings.Contains(line, marker) {
				t.Errorf("%q names a build tag", line)
			}
		}
	}
	// No other target depends on it or runs it.
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, localPackageTarget) && !strings.HasPrefix(line, "#") && !strings.HasPrefix(line, ".PHONY:") && line != "local-package: doctor" {
			t.Errorf("Makefile:%d: another line names local-package", i+1)
		}
	}
	// Go says nothing when -X names a variable that is not there.
	for _, p := range []string{"ataniq", "ataniq-holder", "ataniq-egress", "ataniq-phone"} {
		src, err := os.ReadFile(filepath.Join(root(t), "cmd", p, "main_linux.go"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), "\nvar version = ") {
			t.Errorf("cmd/%s has no variable version for the recipe to set", p)
		}
	}
}

// TestLocalPackageRun runs the target with a Go that only logs, and with a
// stand-in for the writer.
func TestLocalPackageRun(t *testing.T) {
	run := func(goVersion string) (log, out string, err error) {
		dir, pin := managedBuildMakeFixture(t)
		if goVersion == "" {
			goVersion = pin
		}
		if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("1.2.3\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		bin := fakePath(t, `case "$1" in
version) printf 'go version go`+goVersion+` linux/amd64\n';;
list|mod) :;;
build)
  printf '%s|' "CGO_ENABLED=${CGO_ENABLED-} GOOS=${GOOS-} GOARCH=${GOARCH-}" "$@" >> "$LOG"
  echo >> "$LOG"
  case "$*" in *write-deb*) ln -s "$WRITER" build/local/write-deb;; esac;;
*) exit 10;;
esac
`)
		for _, tool := range []string{"mkdir", "ln"} {
			p, err := exec.LookPath(tool)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(p, filepath.Join(bin, tool)); err != nil {
				t.Fatal(err)
			}
		}
		writer := filepath.Join(t.TempDir(), "writer")
		if err := os.WriteFile(writer, []byte(testShebang+"echo \"writer $# $(cat VERSION)\" >> \"$LOG\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		var env []string
		for _, kv := range environWithoutTestSh() {
			if name, _, _ := strings.Cut(kv, "="); !slices.Contains([]string{"CGO_ENABLED", "GOOS", "GOARCH", "GOFLAGS"}, name) {
				env = append(env, kv)
			}
		}
		logFile := filepath.Join(t.TempDir(), "log")
		cmd := exec.Command(filepath.Join(bin, "make"), "SHELL="+testShPath, testShEnv+"=", localPackageTarget)
		cmd.Dir = dir
		cmd.Env = append(env, "PATH="+bin, "LOG="+logFile, "WRITER="+writer, "MAKEFLAGS=")
		combined, err := cmd.CombinedOutput()
		got, _ := os.ReadFile(logFile)
		return string(got), string(combined), err
	}

	log, out, err := run("")
	if err != nil {
		t.Fatalf("make: %v\n%s", err, out)
	}
	const static = "CGO_ENABLED=0 GOOS=linux GOARCH=amd64|build|-trimpath|"
	const stamp = "-ldflags|-X main.version=1.2.3|"
	want := static + stamp + "-o|build/local/ataniq|./cmd/ataniq|\n" +
		static + stamp + "-o|build/local/ataniq-holder|./cmd/ataniq-holder|\n" +
		static + stamp + "-o|build/local/ataniq-egress|./cmd/ataniq-egress|\n" +
		static + stamp + "-o|build/local/ataniq-phone|./cmd/ataniq-phone|\n" +
		static + "-o|build/local/ataniq-probe|./cmd/ataniq-probe|\n" +
		static + "-o|build/local/ataniq-console|./cmd/ataniq-console|\n" +
		"CGO_ENABLED= GOOS= GOARCH=|build|-trimpath|-o|build/local/write-deb|./packaging/deb|\n" +
		"writer 0 1.2.3\n"
	if log != want {
		t.Errorf("ran\n%s\nwant\n%s", log, want)
	}
	if log, out, err := run("1.0.0"); err == nil || log != "" {
		t.Errorf("a failed doctor stops nothing: %v, ran %q\n%s", err, log, out)
	}
}
