package sockpin

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// checkImports reads the imports of every Go file of the folder, tests
// included: each is a standard package or golang.org/x/sys/unix (a standard
// package has no dot in the first element of its path), and none is a package
// the lead sandbox's probe may not link (net, a process, a plugin, cgo, unsafe)
// or a clock. The probe links this package, so the rule holds for every file.
func checkImports(t *testing.T) {
	t.Helper()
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
			switch {
			case path == "golang.org/x/sys/unix":
				usesSys = true
				continue
			case path == "net", strings.HasPrefix(path, "net/"),
				path == "os/exec", path == "os/signal", path == "unsafe",
				path == "plugin", path == "time", path == "C":
				t.Errorf("%s imports %s, which this package may not import", e.Name(), path)
				continue
			}
			first, _, _ := strings.Cut(path, "/")
			if strings.Contains(first, ".") || first == "ataniq" {
				t.Errorf("%s imports %s, which is neither the standard library nor golang.org/x/sys/unix", e.Name(), path)
			}
		}
	}
	if files < 4 {
		t.Fatalf("read %d Go files, want the whole package", files)
	}
	if !usesSys {
		t.Fatal("no file imports golang.org/x/sys/unix: the check did not read the package")
	}
}
