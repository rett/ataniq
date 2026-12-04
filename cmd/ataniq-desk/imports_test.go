package main

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedOwn are the packages of this repository the command imports directly:
// the authenticated desk and view protocols, the control display, the
// peer-credential leaf, the grid codec and the renderer's confinement.
// What the closure may hold is checked from tests/.
var allowedOwn = map[string]bool{
	"ataniq/internal/clientapi":                    true,
	"ataniq/internal/leadholder/wire":              true,
	"ataniq/internal/terminalconsole/leadctl/desk": true,
	"ataniq/internal/viewwire":                     true,
	"ataniq/internal/sandboxfilter":                true,
	"ataniq/internal/peercred":                     true,
	"ataniq/internal/terminalconsole/deskgrid":     true,
}

var allowedModules = map[string]bool{
	"golang.org/x/sys/unix":                  true,
	"github.com/charmbracelet/x/vt":          true,
	"github.com/charmbracelet/x/ansi/parser": true,
	"github.com/charmbracelet/x/ansi":        true,
	"github.com/charmbracelet/ultraviolet":   true,
}

// TestImportGuard reads the direct imports of the non-test files: of this
// repository only allowedOwn, and nothing that opens a network connection
// beyond the unix socket (net is needed for it; net/http and the like are not).
// Of other modules it takes the terminal emulator and its cell types (the
// renderer's) and x/sys.
func TestImportGuard(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		n++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case strings.HasPrefix(p, "ataniq/") && !allowedOwn[p]:
				t.Errorf("%s imports %s", name, p)
			case strings.HasPrefix(p, "net/"), p == "unsafe", p == "plugin", p == "C", p == "io/ioutil":
				t.Errorf("%s imports %s", name, p)
			case strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && !allowedModules[p]:
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
	if n < 5 {
		t.Fatalf("read %d files", n)
	}
}
