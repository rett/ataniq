package deskgrid

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package has no file, process or network access and imports nothing of
// this repository: its non-test files import the standard library, less os,
// io/ioutil, net, os/exec, syscall, unsafe and plugin, and the patched x/ansi
// for widths. The renderer and the broker both import it.
func TestImportGuard(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		files++
		f, err := parser.ParseFile(token.NewFileSet(), e.Name(), nil, parser.ImportsOnly)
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
			case p == "github.com/charmbracelet/x/ansi":
			case strings.Contains(first, ".") || first == "ataniq":
				t.Errorf("%s imports %s", e.Name(), p)
			case p == "os" || p == "net" || p == "syscall" || p == "unsafe" || p == "plugin" || p == "C" ||
				p == "io/ioutil" || strings.HasPrefix(p, "os/") || strings.HasPrefix(p, "net/"):
				t.Errorf("%s imports %s", e.Name(), p)
			}
		}
	}
	if files < 4 {
		t.Fatalf("read %d files, want the whole package", files)
	}
}
