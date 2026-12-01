package buildtags_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImports checks that no non-test file of the package imports anything
// outside the standard library or any package a reader of untrusted files must
// not hold, and that no file of the package, its tests, fixture and test
// support carries a build constraint, so the package is in every build.
func TestImports(t *testing.T) {
	t.Run("StandardLibraryOnly", func(t *testing.T) {
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		var checked int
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
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(p, "/")
				switch {
				case strings.Contains(first, "."), first == "ataniq":
					t.Errorf("%s imports %q, which is outside the standard library", name, p)
				case p == "os", p == "os/exec", p == "os/signal", p == "syscall", p == "unsafe", p == "C", p == "plugin",
					p == "net", strings.HasPrefix(p, "net/"), strings.HasPrefix(p, "crypto/tls"):
					t.Errorf("%s imports %q, which an inert reader does not need", name, p)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
		var constrained, seen int
		err = filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") {
				return err
			}
			seen++
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for _, line := range strings.Split(string(src), "\n") {
				l := strings.TrimSpace(line)
				if strings.HasPrefix(l, "//go:build") || strings.HasPrefix(l, "// +build") {
					t.Errorf("%s carries a build constraint: %s", p, l)
					constrained++
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if seen == 0 {
			t.Fatal("no file was checked for a build constraint")
		}
	})
}
