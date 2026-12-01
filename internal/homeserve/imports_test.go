package homeserve

import (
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
	"testing"
)

// sourceFiles parses the package's non-test files.
func sourceFiles(t *testing.T) (map[string]*ast.File, map[string][]byte) {
	t.Helper()
	names, err := filepath.Glob("*.go")
	must(t, err)
	files, texts := map[string]*ast.File{}, map[string][]byte{}
	fset := token.NewFileSet()
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		must(t, err)
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		must(t, err)
		files[name], texts[name] = f, src
	}
	if len(files) == 0 {
		t.Fatal("no source file was checked")
	}
	return files, texts
}

func TestImports(t *testing.T) {
	// The home backend reaches no lead package and not the daemon's home
	// client, directly or through another package, in its code or its tests.
	t.Run("NoLeadPackages", func(t *testing.T) {
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-test", "-f", "{{.ImportPath}}", ".")
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v\n%s", err, out)
		}
		paths := strings.Fields(string(out))
		for _, path := range paths {
			for _, p := range []string{"ataniq/internal/leadregistry", "ataniq/internal/leaddaemon", "ataniq/internal/leadunit", "ataniq/internal/homeclient"} {
				if path == p || strings.HasPrefix(path, p+"/") {
					t.Errorf("homeserve depends on %s", path)
				}
			}
		}
		for _, want := range []string{"ataniq/internal/enrollment", "ataniq/internal/homegate"} {
			if !slices.Contains(paths, want) {
				t.Errorf("the dependency list lacks %s: the check did not read the package", want)
			}
		}
	})

	// No source file opens a file, a socket or a process; only the kernel
	// clock's file reads the clocks; no file has a build constraint.
	t.Run("NoFilesSocketsOrProcesses", func(t *testing.T) {
		files, texts := sourceFiles(t)
		banned := []string{"os", "os/exec", "net", "syscall", "path/filepath", "io/fs", "unsafe", "plugin"}
		for name, f := range files {
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				must(t, err)
				if slices.Contains(banned, path) {
					t.Errorf("%s imports %s", name, path)
				}
				if path == "golang.org/x/sys/unix" && name != "clock_linux.go" {
					t.Errorf("%s imports %s; only clock_linux.go may", name, path)
				}
				if path == "ataniq/internal/instanceid" {
					t.Errorf("%s imports %s directly", name, path)
				}
			}
			if regexp.MustCompile(`(?m)^(//go:build|// \+build)`).Match(texts[name]) {
				t.Errorf("%s has a build constraint", name)
			}
		}
	})
}
