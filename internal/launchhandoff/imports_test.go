package launchhandoff

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// checkImports holds the socket and definition codecs to their rules: each source is a Go
// file; its files that are not tests import only the standard library and
// golang.org/x/sys/unix, nothing of this module; and no file carries a build
// tag of this project. It is called from TestLaunchHandoff/ImportsAreTheTwo.
func checkImports(t *testing.T) {
	t.Helper()
	checkFolderImports(t, ".")
	checkFolderImports(t, "definition")
}

func checkFolderImports(t *testing.T, dir string) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	nonTest := 0
	for _, e := range ents {
		name := e.Name()
		if dir == "." && e.IsDir() && name == "definition" {
			continue
		}
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".go") {
			t.Errorf("%s is not a Go file", name)
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(src), "\n") {
			if strings.HasPrefix(line, "//go:build") && strings.Contains(line, "ataniq_") {
				t.Errorf("%s carries a build tag of this project: %s", name, line)
			}
			if strings.HasPrefix(line, "package ") {
				break
			}
		}
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		nonTest++
		f, err := parser.ParseFile(fset, name, src, parser.ImportsOnly)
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
			case dir == "." && p == "golang.org/x/sys/unix":
			case p == "C" || strings.Contains(first, ".") || first == "ataniq":
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
	if nonTest == 0 {
		t.Fatal("no file of the package was read")
	}
}
