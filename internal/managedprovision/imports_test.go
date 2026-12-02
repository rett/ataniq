package managedprovision

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	unixPath     = "golang.org/x/sys/unix"
	safefilePath = "ataniq/internal/leadsandbox/safefile"
	leadrolePath = "ataniq/internal/leadrole"
)

// importsOf returns the import paths of the Go files of dir, by file name.
func importsOf(t *testing.T, dir string, tests bool) map[string][]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
	out := map[string][]string{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") && !tests {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range f.Imports {
			p, _ := strconv.Unquote(s.Path.Value)
			out[filepath.Base(file)] = append(out[filepath.Base(file)], p)
		}
	}
	if len(out) == 0 {
		t.Fatalf("no import in %s", dir)
	}
	return out
}

// standard reports whether p is a standard package: not of the module and no
// dot in its first element.
func standard(p string) bool {
	first, _, _ := strings.Cut(p, "/")
	return !strings.HasPrefix(p, "ataniq/") && !strings.Contains(first, ".")
}

func init() {
	inputsCases["ImportsNoSandboxstart"] = func(t *testing.T) {
		for file, imports := range importsOf(t, ".", true) {
			for _, p := range imports {
				switch {
				case p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || p == "os/signal" || p == "plugin" || p == "unsafe" || p == "C":
					t.Errorf("%s imports %s", file, p)
				case standard(p) || p == unixPath || p == safefilePath || p == leadrolePath:
				case strings.HasSuffix(file, "_test.go") && p == "ataniq/internal/managedprovision":
				default:
					t.Errorf("%s imports %s: not the standard library, %s, %s or %s", file, p, unixPath, safefilePath, leadrolePath)
				}
				if file == "format.go" && (p == unixPath || p == safefilePath) {
					t.Errorf("format.go imports %s: the format is pure", p)
				}
			}
		}
		// The closure: the two module leaves import the standard library and
		// golang.org/x/sys/unix only.
		for _, dir := range []string{"../leadsandbox/safefile", "../leadrole"} {
			for file, imports := range importsOf(t, dir, false) {
				for _, p := range imports {
					if !standard(p) && p != unixPath {
						t.Errorf("%s/%s imports %s: the package's closure grew", dir, file, p)
					}
				}
			}
		}
	}
}
