package renderbroker

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestCoreFence(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "rb") {
			continue
		}
		err := filepath.WalkDir(entry.Name(), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			t.Run(path, func(t *testing.T) {
				checkCoreFile(t, path)
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func checkCoreFile(t *testing.T, path string) {
	t.Helper()
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}

	osNames := map[string]bool{"os": true}
	for _, imp := range file.Imports {
		name, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case name == "net", strings.HasPrefix(name, "net/"), name == "os/exec", name == "syscall":
			t.Errorf("%s: forbidden import %q", positions.Position(imp.Pos()), name)
		case name == "os" && imp.Name != nil:
			if imp.Name.Name == "." {
				t.Errorf("%s: dot import permits unqualified os calls", positions.Position(imp.Pos()))
			}
			osNames[imp.Name.Name] = true
		}
	}
	for selector := range ast.Preorder(file) {
		if sel, ok := selector.(*ast.SelectorExpr); ok {
			if ident, ok := sel.X.(*ast.Ident); ok && osNames[ident.Name] {
				t.Errorf("%s: forbidden selector %s.%s", positions.Position(sel.Pos()), ident.Name, sel.Sel.Name)
			}
		}
	}
}
