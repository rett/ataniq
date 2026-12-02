// The import test: the package is standard library only, in every build.

package startwire

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowed is what a non-test file may import.
var allowed = map[string]bool{
	"bytes": true, "encoding/base64": true, "encoding/binary": true, "encoding/json": true,
	"errors": true, "fmt": true, "io": true, "sort": true, "strconv": true, "strings": true, "unicode/utf8": true,
}

// refused is what no file may import: the network, a process, a plugin,
// unsafe memory and C.
func refused(p string) bool {
	return p == "net" || strings.HasPrefix(p, "net/") || p == "os/exec" || p == "plugin" || p == "unsafe" || p == "C"
}

func checkImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 4 {
		t.Fatalf("only %d files were found", len(files))
	}
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			l := strings.TrimSpace(line)
			if strings.HasPrefix(l, "//go:build") || strings.HasPrefix(l, "// +build") {
				t.Errorf("%s carries a build constraint: %s", name, l)
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		test := strings.HasSuffix(name, "_test.go")
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			first, _, _ := strings.Cut(p, "/")
			switch {
			case refused(p):
				t.Errorf("%s imports %q, which is refused", name, p)
			case strings.Contains(first, ".") || first == "ataniq":
				t.Errorf("%s imports %q, which is not the standard library", name, p)
			case !test && !allowed[p]:
				t.Errorf("%s imports %q, which is not in the allow-list", name, p)
			}
		}
	}
}
