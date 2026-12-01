package homeclient

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/hostlayout"
)

func init() {
	hc("SocketFromLayout", func(t *testing.T) {
		want := filepath.Join(hostlayout.Current().HomeGate, "gate.sock")
		if got := SocketPath(); got != want {
			t.Fatalf("SocketPath() = %q, want %q", got, want)
		}
		if GateSocketName != "gate.sock" {
			t.Fatalf("GateSocketName = %q", GateSocketName)
		}
		// No string literal of a source file of the package names a host path:
		// the folder comes from the layout table.
		files, err := filepath.Glob("*.go")
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			tree, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
			if err != nil {
				t.Fatal(err)
			}
			checked++
			ast.Inspect(tree, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, err := strconv.Unquote(lit.Value)
				if err == nil && strings.HasPrefix(s, "/") {
					t.Errorf("%s: the string literal %s starts with a slash", f, lit.Value)
				}
				return true
			})
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})
}
