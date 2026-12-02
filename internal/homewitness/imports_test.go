package homewitness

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

// moduleImports are the packages of this module the leaf's files import, and
// stdImports the standard library packages they may import.
var (
	moduleImports = []string{"ataniq/internal/checkpoint", "ataniq/internal/homeclient", "ataniq/internal/homegate"}
	stdImports    = []string{"bytes", "crypto/ed25519", "errors", "fmt", "slices"}
)

// notInClosure are the folders the leaf must not reach, even through another
// package: the home's closure and the daemon's own.
var notInClosure = []string{
	"ataniq/internal/homeserve", "ataniq/internal/enrollment", "ataniq/internal/leaddaemon",
	"ataniq/internal/leadregistry", "ataniq/internal/leadlifecycle", "ataniq/internal/leadunit",
	"ataniq/internal/launcher",
}

func TestImports(t *testing.T) {
	t.Run("LeafImports", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		var module []string
		checked := 0
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(src), "\n") {
				if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
					t.Errorf("%s has a build line", f)
				}
			}
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checked++
			parsed, err := parser.ParseFile(token.NewFileSet(), f, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, spec := range parsed.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case strings.HasPrefix(path, "ataniq/"):
					if !slices.Contains(module, path) {
						module = append(module, path)
					}
				case !slices.Contains(stdImports, path):
					t.Errorf("%s imports %s", f, path)
				}
			}
		}
		if checked < 2 {
			t.Fatalf("read %d source files", checked)
		}
		slices.Sort(module)
		if !slices.Equal(module, moduleImports) {
			t.Errorf("the leaf imports %v of this module, want %v", module, moduleImports)
		}
	})

	t.Run("NoHomeServer", func(t *testing.T) {
		cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-f", "{{.ImportPath}}", ".")
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOFLAGS=", "GOTOOLCHAIN=local", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go list: %v\n%s", err, out)
		}
		paths := strings.Fields(string(out))
		for _, path := range paths {
			for _, p := range notInClosure {
				if path == p || strings.HasPrefix(path, p+"/") {
					t.Errorf("the leaf depends on %s", path)
				}
			}
		}
		// The check read the package: it sees what the leaf builds on.
		for _, want := range []string{"ataniq/internal/checkpoint", "ataniq/internal/homeclient"} {
			if !slices.Contains(paths, want) {
				t.Errorf("the dependency list lacks %s: the check did not read the package", want)
			}
		}
	})
}
