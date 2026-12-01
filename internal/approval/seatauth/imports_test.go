package seatauth

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package is a leaf: a file that is not a test imports the standard
// library and the five packages of this module it is built on, never a package
// that opens a file, a socket or a program, and no file of it has a build
// constraint that names a tag or a string that names a fixed path of the host.
// So a command that may not import the owner channel can import this package.
func TestImports(t *testing.T) {
	t.Run("SeatauthLeafOnly", func(t *testing.T) {
		allowed := map[string]bool{
			"ataniq/internal/approval/seatkeys":  true,
			"ataniq/internal/approval/credkind":  true,
			"ataniq/internal/approval/seatpair":  true,
			"ataniq/internal/approval/ownerwire": true,
			"ataniq/internal/approval/record":    true,
		}
		// What a test file may import besides: the package itself (the external
		// test package), the software authenticator, the gate's handler and
		// transport, which hold the leaf to the gate's words, and presence, whose
		// session rule the leaf restates.
		testOnly := map[string]bool{
			"ataniq/internal/approval/seatauth":     true,
			"ataniq/internal/approval/webauthntest": true,
			"ataniq/internal/approval/gatehost":     true,
			"ataniq/internal/approval/presence":     true,
			"ataniq/internal/seatgate":              true,
		}
		banned := map[string]bool{"os": true, "net": true, "os/exec": true, "syscall": true, "unsafe": true, "C": true}
		hostPaths := []string{"/etc/ataniq", "/usr/lib/ataniq", "/var/lib/ataniq", "/run/ataniq"}
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		sources := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") {
				continue
			}
			isTest := strings.HasSuffix(name, "_test.go")
			if !isTest {
				sources++
			}
			data, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				if constraint := strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build"); constraint && strings.Contains(line, "ataniq_") {
					t.Errorf("%s has a build constraint that names a tag: %s", name, line)
				}
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, data, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(path, "/")
				switch {
				case first == "ataniq":
					if !allowed[path] && !(isTest && testOnly[path]) {
						t.Errorf("%s imports %s", name, path)
					}
				case strings.Contains(first, "."):
					t.Errorf("%s imports %s, which is not the standard library", name, path)
				case !isTest && banned[path]:
					t.Errorf("%s imports %s", name, path)
				}
			}
			if isTest {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				for _, p := range hostPaths {
					if strings.HasPrefix(s, p) {
						t.Errorf("%s holds the string %q, a fixed path of the host", name, s)
					}
				}
				return true
			})
		}
		if sources < 3 {
			t.Fatalf("read %d files that are not tests, want the whole package", sources)
		}
	})
}
