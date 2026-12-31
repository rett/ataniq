package sandboxforward

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The sandbox's probe links this package, so what it imports gets into the
// probe: only the standard library, without net/http, and golang.org/x/sys/unix.
func TestImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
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
			first, _, _ := strings.Cut(path, "/")
			own := strings.Contains(first, ".") || first == "ataniq"
			if own && path != "golang.org/x/sys/unix" || path == "net/http" || strings.HasPrefix(path, "net/http/") {
				t.Errorf("%s imports %s, which must not get into the probe", e.Name(), path)
			}
		}
	}
	if files < 2 {
		t.Fatalf("read %d Go files, want the whole package", files)
	}
}
