package peercred

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package, its tests included, imports the standard library and
// golang.org/x/sys only, so it stays a leaf that any package may import
// without taking on another package of this module. A standard package has no
// dot in the first element of its path.
func TestImports(t *testing.T) {
	t.Run("StandardLibraryAndXSysOnly", func(t *testing.T) {
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		files, usesSys := 0, false
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			files++
			f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if path == "golang.org/x/sys/unix" {
					usesSys = true
					continue
				}
				first, _, _ := strings.Cut(path, "/")
				if strings.Contains(first, ".") || first == "ataniq" {
					t.Errorf("%s imports %s, which is neither the standard library nor golang.org/x/sys", e.Name(), path)
				}
			}
		}
		if files < 5 {
			t.Fatalf("read %d Go files, want the whole package", files)
		}
		if !usesSys {
			t.Fatal("no file imports golang.org/x/sys/unix: the test did not read the package")
		}
	})
}
