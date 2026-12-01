package homeclient

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// goList returns the import paths of the dependency graph of the package, its
// tests left out, for linux.
func goList(t *testing.T, dir string) []string {
	t.Helper()
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-f", "{{.ImportPath}}", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	return strings.Fields(string(out))
}

// notAllowedDeps are the packages the home client must not reach, even through
// another package: the managed composition adapts them to the ports.
var notAllowedDeps = []string{
	"ataniq/internal/leadregistry", "ataniq/internal/leaddaemon", "ataniq/internal/leadunit",
	"ataniq/internal/leadlifecycle", "ataniq/internal/launcher", "ataniq/internal/clientapi",
	"ataniq/internal/deskcontrol", "ataniq/internal/leadcanary", "ataniq/internal/leadcontrol",
	"ataniq/internal/leadchat", "ataniq/internal/approval",
}

func forbidden(paths []string) []string {
	var bad []string
	for _, path := range paths {
		for _, p := range notAllowedDeps {
			if path == p || strings.HasPrefix(path, p+"/") {
				bad = append(bad, path)
			}
		}
	}
	return bad
}

// allowedImports are the module packages a source file may import.
var allowedImports = []string{
	"ataniq/internal/assignment", "ataniq/internal/assignment/launchrec", "ataniq/internal/homegate",
	"ataniq/internal/homegate/frame", "ataniq/internal/hostlayout", "ataniq/internal/peercred",
	"ataniq/internal/unitid", "golang.org/x/sys/unix",
	"ataniq/internal/dispatch/admission", "ataniq/internal/dispatch",
}

var notAllowedStd = []string{"os/exec", "syscall", "unsafe", "plugin"}

func TestImports(t *testing.T) {
	t.Run("HomeclientLeaf", func(t *testing.T) {
		paths := goList(t, ".")
		if bad := forbidden(paths); len(bad) != 0 {
			t.Errorf("the home client depends on %v", bad)
		}
		// The check read the package: it sees what the client builds on.
		for _, want := range []string{"ataniq/internal/homegate", "ataniq/internal/assignment/launchrec", "ataniq/internal/hostlayout"} {
			if !slices.Contains(paths, want) {
				t.Errorf("the dependency list lacks %s: the check did not read the package", want)
			}
		}

		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(src), "\n") {
				if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
					t.Errorf("%s has a build constraint line", f)
				}
			}
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			tree, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			for _, imp := range tree.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case slices.Contains(notAllowedStd, path):
					t.Errorf("%s imports %s", f, path)
				case strings.HasPrefix(path, "ataniq/") || strings.Contains(strings.SplitN(path, "/", 2)[0], "."):
					if !slices.Contains(allowedImports, path) {
						t.Errorf("%s imports %s, which is not on the list", f, path)
					}
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})

	// The check would see a package behind an intermediate package.
	t.Run("DetectsTransitivePackage", func(t *testing.T) {
		dir := t.TempDir()
		for name, src := range map[string]string{
			"go.mod":                 "module ataniq\n",
			"client/c.go":            "package client\nimport _ \"ataniq/internal/helper\"\n",
			"internal/helper/h.go":   "package helper\nimport _ \"ataniq/internal/launcher\"\n",
			"internal/launcher/l.go": "package launcher\n",
		} {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(src), 0600); err != nil {
				t.Fatal(err)
			}
		}
		bad := forbidden(goList(t, filepath.Join(dir, "client")))
		if len(bad) != 1 || bad[0] != "ataniq/internal/launcher" {
			t.Fatalf("missed the transitive package: %v", bad)
		}
	})
}
