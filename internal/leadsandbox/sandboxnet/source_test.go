package sandboxnet

// Tests that hold the package's source to its shape: the names that
// LookupPolicy knows are knownPolicies exactly, and the list of tunnel hosts
// is one declaration of literals that no other file assigns.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func parseFile(t *testing.T, name string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// packageFiles parses every non-test Go file of the package's folder.
func packageFiles(t *testing.T) map[string]*ast.File {
	t.Helper()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			files[name] = parseFile(t, name)
		}
	}
	if len(files) == 0 {
		t.Fatal("no Go files")
	}
	return files
}

// policyConstants are the string constants of type PolicyName that the
// package's source declares, by identifier.
func policyConstants(t *testing.T, files map[string]*ast.File) map[string]PolicyName {
	t.Helper()
	out := map[string]PolicyName{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				if typ, ok := v.Type.(*ast.Ident); !ok || typ.Name != "PolicyName" || len(v.Names) != len(v.Values) {
					continue
				}
				for i, n := range v.Names {
					lit, ok := v.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					out[n.Name] = PolicyName(s)
				}
			}
		}
	}
	return out
}

func TestLookupKnowsExactlyTheKnownPolicies(t *testing.T) {
	files := packageFiles(t)
	consts := policyConstants(t, files)
	var lookup *ast.FuncDecl
	for _, d := range files["policy.go"].Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "LookupPolicy" {
			lookup = fn
		}
	}
	if lookup == nil {
		t.Fatal("policy.go has no LookupPolicy")
	}
	var switches []*ast.SwitchStmt
	ast.Inspect(lookup.Body, func(n ast.Node) bool {
		if s, ok := n.(*ast.SwitchStmt); ok {
			switches = append(switches, s)
		}
		return true
	})
	if len(switches) != 1 {
		t.Fatalf("LookupPolicy has %d switch statements, want 1", len(switches))
	}
	if id, ok := switches[0].Tag.(*ast.Ident); !ok || id.Name != "name" || switches[0].Init != nil {
		t.Fatal("LookupPolicy's switch is not on its name")
	}
	var cases []PolicyName
	for _, s := range switches[0].Body.List {
		clause := s.(*ast.CaseClause)
		if clause.List == nil {
			t.Error("LookupPolicy's switch has a default case")
		}
		for _, e := range clause.List {
			id, ok := e.(*ast.Ident)
			if !ok {
				t.Errorf("a case of LookupPolicy is not a named constant")
				continue
			}
			v, ok := consts[id.Name]
			if !ok {
				t.Errorf("the case %s of LookupPolicy is not a PolicyName constant of the package", id.Name)
				continue
			}
			cases = append(cases, v)
		}
	}
	got, want := slices.Sorted(slices.Values(cases)), slices.Sorted(slices.Values(knownPolicies))
	if !slices.Equal(got, want) {
		t.Errorf("LookupPolicy knows %q, knownPolicies are %q", got, want)
	}
}

func TestProviderHostsFileShape(t *testing.T) {
	const file, name = "provider_hosts.go", "providerHosts"
	f := parseFile(t, file)
	if len(f.Imports) != 0 {
		t.Errorf("%s imports a package", file)
	}
	if len(f.Decls) != 1 {
		t.Fatalf("%s holds %d declarations, want 1", file, len(f.Decls))
	}
	g, ok := f.Decls[0].(*ast.GenDecl)
	if !ok || g.Tok != token.VAR || len(g.Specs) != 1 {
		t.Fatalf("the declaration of %s is not one var", file)
	}
	v := g.Specs[0].(*ast.ValueSpec)
	if len(v.Names) != 1 || v.Names[0].Name != name || v.Type != nil || len(v.Values) != 1 {
		t.Fatalf("%s does not declare %s alone", file, name)
	}
	lit, ok := v.Values[0].(*ast.CompositeLit)
	if !ok {
		t.Fatalf("%s is not a []string literal", name)
	}
	arr, ok := lit.Type.(*ast.ArrayType)
	if !ok || arr.Len != nil {
		t.Fatalf("%s is not a []string literal", name)
	}
	if elt, ok := arr.Elt.(*ast.Ident); !ok || elt.Name != "string" {
		t.Fatalf("%s is not a []string literal", name)
	}
	for i, e := range lit.Elts {
		if b, ok := e.(*ast.BasicLit); !ok || b.Kind != token.STRING {
			t.Errorf("element %d of %s is not a string literal", i, name)
		}
	}
	// providerHosts has values, and the policy is built from them.
	var hosts []string
	for _, e := range lit.Elts {
		if b, ok := e.(*ast.BasicLit); ok {
			s, _ := strconv.Unquote(b.Value)
			hosts = append(hosts, s)
		}
	}
	if !slices.Equal(hosts, providerHosts) || !slices.Equal(mustPolicy(t, PolicyProviderOnly).TunnelHosts(), hosts) {
		t.Errorf("the policy's hosts are not the literals of %s", file)
	}

	// No other file declares or assigns it, nor an element of it.
	isName := func(e ast.Expr) bool {
		for {
			switch x := e.(type) {
			case *ast.Ident:
				return x.Name == name
			case *ast.IndexExpr:
				e = x.X
			case *ast.SliceExpr:
				e = x.X
			case *ast.ParenExpr:
				e = x.X
			case *ast.StarExpr:
				e = x.X
			default:
				return false
			}
		}
	}
	for fname, pf := range packageFiles(t) {
		ast.Inspect(pf, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, l := range x.Lhs {
					if isName(l) {
						t.Errorf("%s assigns %s", fname, name)
					}
				}
			case *ast.IncDecStmt:
				if isName(x.X) {
					t.Errorf("%s changes %s", fname, name)
				}
			case *ast.UnaryExpr:
				if x.Op == token.AND && isName(x.X) {
					t.Errorf("%s takes the address of %s", fname, name)
				}
			case *ast.ValueSpec:
				if fname != file && slices.ContainsFunc(x.Names, func(n *ast.Ident) bool { return n.Name == name }) {
					t.Errorf("%s declares %s", fname, name)
				}
			case *ast.RangeStmt:
				if isName(x.Key) || isName(x.Value) {
					t.Errorf("%s assigns %s in a range", fname, name)
				}
			}
			return true
		})
	}
}
