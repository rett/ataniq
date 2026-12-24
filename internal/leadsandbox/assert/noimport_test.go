package assert

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertNoImport fails if a non-test file of the package imports path.
func assertNoImport(t *testing.T, path string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v %v", files, err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if strings.Trim(imp.Path.Value, `"`) == path {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
}

// The one exchange a check makes on a connection, Ask, writes a request and
// reads a head by hand: the package has no HTTP client and no TLS of its own.
func TestAssertHasNoHTTPOrTLS(t *testing.T) {
	for _, path := range []string{"net/http", "crypto/tls"} {
		assertNoImport(t, path)
	}
}
