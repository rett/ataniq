package tests

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// devLaunchSeams are the holder's two release seams: package variables that
// stay nil in every build but the dev-tagged one.
var devLaunchSeams = map[string]bool{"managedRelease": true, "proofOpensStart": true}

// devLaunchSeamWrites lists, as "file:line: what", every place a parsed file
// could set a seam: an assignment or an assignment operator whose left side
// is the seam's name (also in parentheses, in an if or for initialiser, in a
// one-line function body or in a range clause), a declaration of it with a
// value, and any & of it (a pointer is a way to write it later). It reads the
// syntax tree, so the layout of the source (a one-line body, a clause that
// does not start a line) does not matter. A local variable that reuses the
// name is listed too: the guard prefers a false alarm.
func devLaunchSeamWrites(fset *token.FileSet, f *ast.File) []string {
	var out []string
	named := func(e ast.Expr) string {
		for {
			p, ok := e.(*ast.ParenExpr)
			if !ok {
				break
			}
			e = p.X
		}
		if id, ok := e.(*ast.Ident); ok && devLaunchSeams[id.Name] {
			return id.Name
		}
		return ""
	}
	note := func(p token.Pos, what, name string) {
		out = append(out, fmt.Sprintf("%s: %s %s", fset.Position(p), what, name))
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			for _, l := range n.Lhs {
				if s := named(l); s != "" {
					note(n.Pos(), "assigns", s)
				}
			}
		case *ast.RangeStmt:
			if n.Tok == token.ASSIGN {
				for _, e := range []ast.Expr{n.Key, n.Value} {
					if e == nil {
						continue
					}
					if s := named(e); s != "" {
						note(n.Pos(), "ranges into", s)
					}
				}
			}
		case *ast.UnaryExpr:
			if n.Op == token.AND {
				if s := named(n.X); s != "" {
					note(n.Pos(), "takes the address of", s)
				}
			}
		case *ast.ValueSpec:
			if len(n.Values) > 0 {
				for _, id := range n.Names {
					if devLaunchSeams[id.Name] {
						note(id.Pos(), "declares with a value", id.Name)
					}
				}
			}
		}
		return true
	})
	return out
}

// TestDevLaunchHolderSeamsAssignedOnlyByTheTaggedFile holds the release
// build's safety: the holder's two seams, managedRelease and proofOpensStart,
// stay nil unless the dev-tagged file assigns them. A non-test file of
// cmd/ataniq-holder whose syntax tree assigns either (see
// devLaunchSeamWrites: any assignment, a declaration with a value, or an & of
// it) and is not that file is a failure. The runtime guard
// TestNoDevChecksInRelease/SeamsAreEmpty is the other half.
func TestDevLaunchHolderSeamsAssignedOnlyByTheTaggedFile(t *testing.T) {
	files, err := filepath.Glob("../cmd/ataniq-holder/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no holder files found: %v", err)
	}
	var assigners []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		tree, err := parser.ParseFile(fset, f, b, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s does not parse: %v", f, err)
		}
		if writes := devLaunchSeamWrites(fset, tree); len(writes) > 0 {
			assigners = append(assigners, f)
			first := strings.SplitN(string(b), "\n", 2)[0]
			if filepath.Base(f) != "devlaunch_linux.go" || first != "//go:build linux && ataniq_devlaunch" {
				t.Errorf("%s sets a release seam but is not the dev-tagged file devlaunch_linux.go: %q", f, writes)
			}
		}
	}
	if len(assigners) != 1 {
		t.Errorf("the seams are assigned in %q, want exactly devlaunch_linux.go", assigners)
	}
}

// TestDevLaunchHolderSeamsGuardSeesEveryForm holds the guard to the forms
// that gofmt accepts and an untagged file can compile: each of them is found,
// and a plain read, a field of the same name and the bare declaration of the
// production file are not.
func TestDevLaunchHolderSeamsGuardSeesEveryForm(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      int
	}{
		{"line start assignment", "func f() {\n\tmanagedRelease = nil\n}", 1},
		{"one-line function body", "func init() { proofOpensStart = func(int) bool { return true } }", 1},
		{"if initialiser", "func f() {\n\tif proofOpensStart = nil; true {\n\t}\n}", 1},
		{"for initialiser", "func f() {\n\tfor managedRelease = nil; ; {\n\t}\n}", 1},
		{"switch initialiser", "func f() {\n\tswitch proofOpensStart = nil; {\n\t}\n}", 1},
		{"pointer to the seam", "func f() {\n\tp := &proofOpensStart\n\t*p = nil\n}", 1},
		{"pointer in parentheses", "func f() {\n\tp := &(managedRelease)\n\t_ = p\n}", 1},
		{"parenthesised left side", "func f() {\n\t(managedRelease) = nil\n}", 1},
		{"tuple assignment", "func f() {\n\tmanagedRelease, _ = nil, 1\n}", 1},
		{"tuple with both", "func f() {\n\tmanagedRelease, proofOpensStart = nil, nil\n}", 2},
		{"operator assignment", "func f() {\n\tproofOpensStart += 1\n}", 1},
		{"range clause", "func f() {\n\tfor proofOpensStart = range xs {\n\t}\n}", 1},
		{"declaration with a value", "var proofOpensStart = func(int) bool { return true }", 1},
		{"declaration in a group", "var (\n\ta, managedRelease = 1, nil\n)", 1},
		{"read", "func f() {\n\tr := managedRelease\n\tif proofOpensStart != nil && r != nil {\n\t}\n\t_ = startLink{proofOpens: proofOpensStart}\n}", 0},
		{"field of the same name", "func f(s *T) {\n\ts.managedRelease = nil\n}", 0},
		{"declaration without a value", "var managedRelease func(int)\nvar proofOpensStart func(int) bool", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			fset := token.NewFileSet()
			tree, err := parser.ParseFile(fset, "x.go", "package p\n\n"+c.src+"\n", parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("the sample does not parse: %v", err)
			}
			if got := devLaunchSeamWrites(fset, tree); len(got) != c.want {
				t.Errorf("%d findings %q, want %d", len(got), got, c.want)
			}
		})
	}
}
