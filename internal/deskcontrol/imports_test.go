package deskcontrol

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func init() {
	// The package decides and records through interfaces: it holds launch IDs
	// and sessions as opaque values and reaches no lead, home, injection or
	// daemon package. Its non-test files import the standard library, the
	// client API and the control card, and nothing else.
	n4("ImportsStayLeaf", func(t *testing.T) {
		allowed := map[string]bool{
			"ataniq/internal/clientapi":            true,
			"ataniq/internal/approval/controlcard": true,
		}
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			checked++
			src, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("%s: %v", f, err)
			}
			for _, imp := range src.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatalf("%s: %v", f, err)
				}
				// A standard-library path has no dot in its first element.
				first, _, _ := strings.Cut(path, "/")
				if !strings.Contains(first, ".") && first != "ataniq" {
					continue
				}
				if !allowed[path] {
					t.Errorf("%s imports %s", f, path)
				}
			}
		}
		if checked < 8 {
			t.Fatalf("only %d non-test files were read", checked)
		}
	})
}
