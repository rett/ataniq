package viewwire

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImportGuard: the package is a leaf that both ends of a view stream
// share. Its non-test files import only the standard library, clientapi and
// the holder's wire package, and no file of it carries a build constraint.
func TestImportGuard(t *testing.T) {
	allowed := map[string]bool{"ataniq/internal/clientapi": true, "ataniq/internal/leadholder/wire": true}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no files: %v", err)
	}
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build") {
				t.Errorf("%s has a build constraint line", name)
			}
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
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
			if !allowed[p] && strings.Contains(first, ".") || !allowed[p] && strings.HasPrefix(p, "ataniq") {
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
}
