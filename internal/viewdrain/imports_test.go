package viewdrain

import (
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestImports(t *testing.T) {
	t.Run("StandardLibraryOnly", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("listing Go files: %v", err)
		}
		checked := 0
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			checked++
			f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case path == "os", path == "net", path == "syscall", path == "log", path == "log/slog", path == "unsafe", path == "C",
					strings.HasPrefix(path, "os/"), strings.HasPrefix(path, "net/"):
					t.Errorf("%s imports %q", name, path)
				}
				pkg, err := build.Default.Import(path, "", build.FindOnly)
				if err != nil || !pkg.Goroot {
					t.Errorf("%s imports %q outside the standard library", name, path)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no non-test Go file checked")
		}
	})
}
