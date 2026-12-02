package activation

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// nonTestFiles lists the package's Go files that are not tests.
func nonTestFiles(t *testing.T) []string {
	t.Helper()
	all, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range all {
		if !strings.HasSuffix(f, "_test.go") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		t.Fatal("no non-test file")
	}
	return files
}

func init() {
	register("ImportsLeaf", func(t *testing.T) {
		allowed := map[string]bool{
			"golang.org/x/sys/unix":           true,
			"ataniq/internal/assignment":      true,
			"ataniq/internal/assignment/wire": true,
			"ataniq/internal/hostlayout":      true,
			"ataniq/internal/leadrole":        true,
		}
		forbidden := func(p string) bool {
			return p == "os/exec" || p == "net" || strings.HasPrefix(p, "net/") || p == "plugin" || p == "unsafe" || p == "syscall"
		}
		for _, name := range nonTestFiles(t) {
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(p, "/")
				switch {
				case allowed[p]:
				case forbidden(p):
					t.Errorf("%s imports %s", name, p)
				case strings.Contains(first, ".") || first == "ataniq":
					t.Errorf("%s imports %s, which is not in the allowed list", name, p)
				}
			}
		}
	})
}
