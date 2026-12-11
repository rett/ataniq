package tests

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The namespace registry (owner decision D7). Every SSHSIG namespace the
// repository signs or verifies is in the table below with the one package
// that owns it and the record it signs. A namespace is what keeps a signature
// made for one record from verifying as another, so two packages must never
// use one namespace for different records, and a new namespace must be added
// here, with its owner, in the same change that adds it to the code.
//
// The test reads every non-test Go file of the repository with go/parser,
// whatever its build constraints, and finds three things:
//
//   - an untyped constant or variable whose name contains "amespace" and whose
//     value is a string literal: a namespace the package declares (a typed
//     constant, such as a refusal code, is another kind of value);
//   - such a name whose value is a list of string literals: a package that
//     lists namespaces without owning them (the pin file reader of the render
//     broker lists the five owner namespaces it allows);
//   - a call of SignNamespace, VerifyNamespace, VerifySSHSIG or instanceid's
//     Sign with a string literal argument: a namespace spelled in place.
//
// Every one must match a row of the table. A namespace that is not in the
// table is refused. So is a namespace declared by a package that is not the
// row's owner (a collision), two rows of one namespace, and a row no code
// declares any more. Namespaces that only some other package builds from a
// constant (a call with a variable argument) are found at the constant.
//
// ssh-keygen's own namespace, which the scripts and documents spell in
// `-n NAME` and `namespaces="NAME"`, is not read: the authority host's
// release namespace is in the table because its Go verifier declares it.

// The uses a row may have.
const (
	useSSHSIG = "sshsig" // the namespace is signed or verified as an SSHSIG
	useDigest = "digest" // the namespace only prefixes a digest; no SSHSIG is made or checked
)

type namespaceRow struct {
	// Value is the namespace, spelled exactly as in the code.
	Value string
	// Package is the owner: the one package, as a slash path from the
	// repository root, that declares the namespace.
	Package string
	// Use is useSSHSIG or useDigest.
	Use string
	// Record is the record the namespace signs.
	Record string
	// PinList is the package that lists the namespace in a pin file's
	// namespaces option without owning it, or empty.
	PinList string
}

const renderOwner = "internal/renderbroker/rbstate"
const renderPinList = "internal/renderbroker/hostkey"

var namespaceRegistry = []namespaceRow{
	{"ataniq.managed.activation.v1", "internal/activation", useSSHSIG,
		"the managed activation record, signed by the owner (release profile)", ""},
	{"ataniq.devlaunch.waiver.v1", "internal/activation", useDigest,
		"the dev launch waiver's digest domain; the waiver is unsigned and is built only with the dev launch tag", ""},
	{"ataniq.assignment.event.v1", "internal/assignment/wire", useSSHSIG,
		"an assignment event", ""},
	{"ataniq.assignment.launch.v1", "internal/assignment/launchrec", useSSHSIG,
		"a launch record, signed by the home", ""},
	{"ataniq.homegate.v1", "internal/homegate", useSSHSIG,
		"the home gate's hello-home and ready, signed by the home key", ""},
	{"ataniq.homegate.client.v1", "internal/homegate", useSSHSIG,
		"the home gate's hello-proof, signed by the instance key", ""},
	{"ataniq.homegate.reply.v1", "internal/homegate", useSSHSIG,
		"every home gate reply after ready, signed by the home key", ""},
	{"ataniq.checkpoint.home.v1", "internal/checkpoint", useSSHSIG,
		"a checkpoint request, signed by the home key", ""},
	{"ataniq.checkpoint.session.v1", "internal/checkpoint", useSSHSIG,
		"a checkpoint request, signed by the session key", ""},
	{"ataniq.checkpoint.witness.v1", "internal/checkpoint", useSSHSIG,
		"a checkpoint receipt, status and disposition, signed by the witness", ""},
	{"ataniq-console-decision-v1", "internal/approval/credkind", useSSHSIG,
		"a scratch console decision, signed by a security key (scratch builds only)", ""},
	{"authority-host-release", "internal/authorityhost/switcher", useSSHSIG,
		"a release's SHA256SUMS on the authority host, signed with ssh-keygen", ""},
	{"render-envelope", renderOwner, useSSHSIG, "render-envelope/1, signed by the owner", renderPinList},
	{"render-reconcile", renderOwner, useSSHSIG, "render-reconcile/1, signed by the owner", renderPinList},
	{"render-qualify", renderOwner, useSSHSIG, "render-qualify/1, signed by the owner", renderPinList},
	{"render-lookup", renderOwner, useSSHSIG, "render-job-lookup/1, signed by the owner", renderPinList},
	{"render-release", renderOwner, useSSHSIG, "render-release/1, signed by the owner", renderPinList},
}

// nsDecl is a namespace a package declares.
type nsDecl struct{ Pkg, File, Name, Value string }

// nsList is a list of namespaces a package declares.
type nsList struct {
	Pkg, File, Name string
	Values          []string
}

// nsCall is a namespace spelled as a literal argument of a signing call.
type nsCall struct{ Pkg, File, Fn, Value string }

// namespaceCalls are the calls whose string literal arguments are namespaces.
// A call of instanceid.Sign is recognised by its package name.
var namespaceCalls = []string{"SignNamespace", "VerifyNamespace", "VerifySSHSIG"}

// namespaceSkipDirs are never read: the patched third-party copies, test data
// and the ignored build folders.
var namespaceSkipDirs = []string{".git", "third_party", "testdata", "vendor", "build", "node_modules"}

func validNamespaceSpelling(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

func stringLiteral(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(lit.Value)
	return s, err == nil
}

// scanNamespaces reads every non-test Go file below root.
func scanNamespaces(t *testing.T, root string) (decls []nsDecl, lists []nsList, calls []nsCall) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if slices.Contains(namespaceSkipDirs, d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		pkg := filepath.ToSlash(filepath.Dir(rel))
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if !strings.Contains(name.Name, "amespace") || i >= len(n.Values) {
						continue
					}
					if v, ok := stringLiteral(n.Values[i]); ok {
						// A typed constant is another kind of value (a refusal
						// code named OwnerNamespace), never a namespace.
						if n.Type == nil {
							decls = append(decls, nsDecl{pkg, rel, name.Name, v})
						}
						continue
					}
					comp, ok := n.Values[i].(*ast.CompositeLit)
					if !ok {
						continue
					}
					var vals []string
					for _, el := range comp.Elts {
						if v, ok := stringLiteral(el); ok {
							vals = append(vals, v)
						}
					}
					if len(vals) > 0 {
						lists = append(lists, nsList{pkg, rel, name.Name, vals})
					}
				}
			case *ast.CallExpr:
				fn := ""
				switch f := n.Fun.(type) {
				case *ast.Ident:
					fn = f.Name
				case *ast.SelectorExpr:
					fn = f.Sel.Name
					if x, ok := f.X.(*ast.Ident); ok && x.Name == "instanceid" && f.Sel.Name == "Sign" {
						fn = "instanceid.Sign"
					}
				}
				if !slices.Contains(namespaceCalls, fn) && fn != "instanceid.Sign" {
					return true
				}
				for _, a := range n.Args {
					if v, ok := stringLiteral(a); ok && v != "" {
						calls = append(calls, nsCall{pkg, rel, fn, v})
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return decls, lists, calls
}

// checkNamespaces judges what the code declares against the table and answers
// every problem, in a stable order.
func checkNamespaces(rows []namespaceRow, decls []nsDecl, lists []nsList, calls []nsCall) []string {
	var bad []string
	row := map[string]namespaceRow{}
	for _, r := range rows {
		switch {
		case !validNamespaceSpelling(r.Value):
			bad = append(bad, "the table names "+strconv.Quote(r.Value)+", which SSHSIG cannot carry (1 to 64 printable ASCII characters, no spaces)")
		case r.Package == "" || r.Record == "":
			bad = append(bad, "the row of "+r.Value+" has no owner package or no record")
		case r.Use != useSSHSIG && r.Use != useDigest:
			bad = append(bad, "the row of "+r.Value+" has the use "+strconv.Quote(r.Use)+", not sshsig or digest")
		}
		if prev, dup := row[r.Value]; dup {
			bad = append(bad, "the table has "+r.Value+" twice (for "+prev.Package+" and for "+r.Package+")")
		}
		row[r.Value] = r
	}
	declared := map[string]bool{}
	byPackage := map[string]string{}
	for _, d := range decls {
		r, ok := row[d.Value]
		switch {
		case !ok:
			bad = append(bad, "the namespace "+strconv.Quote(d.Value)+" ("+d.Name+" in "+d.File+") is not in the table")
			continue
		case r.Package != d.Pkg:
			bad = append(bad, "collision: the namespace "+d.Value+" is declared by "+d.Pkg+" ("+d.Name+" in "+d.File+") and is owned by "+r.Package)
			continue
		}
		declared[d.Value] = true
		key := d.Pkg + "\x00" + d.Value
		if prev, dup := byPackage[key]; dup && prev != d.Name {
			bad = append(bad, "the namespace "+d.Value+" is declared twice in "+d.Pkg+" (as "+prev+" and as "+d.Name+"): one namespace, one record")
		}
		byPackage[key] = d.Name
	}
	listed := map[string]bool{}
	for _, l := range lists {
		for _, v := range l.Values {
			r, ok := row[v]
			switch {
			case !ok:
				bad = append(bad, "the namespace "+strconv.Quote(v)+" ("+l.Name+" in "+l.File+") is not in the table")
			case r.PinList != l.Pkg:
				bad = append(bad, "collision: the namespace "+v+" is listed by "+l.Pkg+" ("+l.Name+" in "+l.File+"), which the table does not name as its pin list")
			default:
				listed[v] = true
			}
		}
	}
	for _, c := range calls {
		r, ok := row[c.Value]
		switch {
		case !ok:
			bad = append(bad, "the namespace "+strconv.Quote(c.Value)+" is spelled in a call of "+c.Fn+" in "+c.File+" and is not in the table")
		case r.Use == useDigest:
			bad = append(bad, "the namespace "+c.Value+" is a digest domain in the table and is passed to "+c.Fn+" in "+c.File)
		}
	}
	for _, r := range rows {
		if !declared[r.Value] {
			bad = append(bad, "the table names "+r.Value+" for "+r.Package+", which declares no such namespace")
		}
		if r.PinList != "" && !listed[r.Value] {
			bad = append(bad, "the table names "+r.PinList+" as a pin list of "+r.Value+", which lists no such namespace")
		}
	}
	slices.Sort(bad)
	return slices.Compact(bad)
}

// TestNamespaceRegistry holds the code to the table.
func TestNamespaceRegistry(t *testing.T) {
	decls, lists, calls := scanNamespaces(t, root(t))
	if len(decls) < len(namespaceRegistry) {
		t.Fatalf("the scan found %d namespace declarations for a table of %d rows: the scan is broken", len(decls), len(namespaceRegistry))
	}
	for _, p := range checkNamespaces(namespaceRegistry, decls, lists, calls) {
		t.Error(p)
	}
}

// TestNamespaceRegistryRenderList holds the render pin file's list to the
// five owner namespaces of the table, exactly and once each, so that a sixth
// render record cannot be added to the code without a row.
func TestNamespaceRegistryRenderList(t *testing.T) {
	_, lists, _ := scanNamespaces(t, root(t))
	var got []string
	for _, l := range lists {
		if l.Pkg == renderPinList {
			got = append(got, l.Values...)
		}
	}
	var want []string
	for _, r := range namespaceRegistry {
		if r.PinList == renderPinList {
			want = append(want, r.Value)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) || len(want) != 5 {
		t.Errorf("the render pin file lists %q, the table has %q for it, want the same five", got, want)
	}
}

// TestNamespaceRegistryRefuses runs the check over samples: each fault is
// refused by name and the clean sample passes.
func TestNamespaceRegistryRefuses(t *testing.T) {
	rows := []namespaceRow{
		{"a.one.v1", "internal/a", useSSHSIG, "record one", ""},
		{"a.two.v1", "internal/b", useSSHSIG, "record two", "internal/pins"},
		{"a.dom.v1", "internal/a", useDigest, "a digest domain", ""},
	}
	decls := []nsDecl{
		{"internal/a", "internal/a/x.go", "Namespace", "a.one.v1"},
		{"internal/b", "internal/b/y.go", "twoNamespace", "a.two.v1"},
		{"internal/a", "internal/a/z.go", "domainNamespace", "a.dom.v1"},
	}
	lists := []nsList{{"internal/pins", "internal/pins/p.go", "Namespaces", []string{"a.two.v1"}}}
	calls := []nsCall{{"internal/a", "internal/a/x.go", "VerifyNamespace", "a.one.v1"}}
	if bad := checkNamespaces(rows, decls, lists, calls); len(bad) != 0 {
		t.Fatalf("the clean sample is refused: %q", bad)
	}
	with := func(f func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall)) []string {
		r, d, l, c := slices.Clone(rows), slices.Clone(decls), slices.Clone(lists), slices.Clone(calls)
		f(&r, &d, &l, &c)
		return checkNamespaces(r, d, l, c)
	}
	for _, tc := range []struct {
		name string
		f    func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall)
		want string
	}{
		{"a namespace missing from the table", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*d = append(*d, nsDecl{"internal/c", "internal/c/n.go", "newNamespace", "a.new.v1"})
		}, `the namespace "a.new.v1" (newNamespace in internal/c/n.go) is not in the table`},
		{"a collision with another package", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*d = append(*d, nsDecl{"internal/c", "internal/c/n.go", "Namespace", "a.one.v1"})
		}, "collision: the namespace a.one.v1 is declared by internal/c"},
		{"one namespace twice in a package", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*d = append(*d, nsDecl{"internal/a", "internal/a/w.go", "otherNamespace", "a.one.v1"})
		}, "the namespace a.one.v1 is declared twice in internal/a"},
		{"two rows of one namespace", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*r = append(*r, namespaceRow{"a.one.v1", "internal/c", useSSHSIG, "record three", ""})
		}, "the table has a.one.v1 twice"},
		{"a row no code declares", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*r = append(*r, namespaceRow{"a.gone.v1", "internal/c", useSSHSIG, "gone", ""})
		}, "the table names a.gone.v1 for internal/c, which declares no such namespace"},
		{"a spelling SSHSIG cannot carry", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*r = append(*r, namespaceRow{"has space", "internal/c", useSSHSIG, "x", ""})
		}, `which SSHSIG cannot carry`},
		{"an unknown use", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			(*r)[0].Use = "mac"
		}, "has the use"},
		{"a list that is not the pin list", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*l = append(*l, nsList{"internal/c", "internal/c/l.go", "Namespaces", []string{"a.one.v1"}})
		}, "which the table does not name as its pin list"},
		{"a list with a namespace not in the table", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			(*l)[0].Values = append((*l)[0].Values, "a.new.v1")
		}, `the namespace "a.new.v1" (Namespaces in internal/pins/p.go) is not in the table`},
		{"a pin list that lost a namespace", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*l = nil
		}, "which lists no such namespace"},
		{"a literal in a signing call not in the table", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*c = append(*c, nsCall{"internal/c", "internal/c/s.go", "SignNamespace", "a.spelled.v1"})
		}, `the namespace "a.spelled.v1" is spelled in a call of SignNamespace`},
		{"a digest domain passed to a verifier", func(r *[]namespaceRow, d *[]nsDecl, l *[]nsList, c *[]nsCall) {
			*c = append(*c, nsCall{"internal/a", "internal/a/s.go", "VerifySSHSIG", "a.dom.v1"})
		}, "is a digest domain in the table and is passed to VerifySSHSIG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := with(tc.f)
			for _, p := range bad {
				if strings.Contains(p, tc.want) {
					return
				}
			}
			t.Errorf("no problem says %q: %q", tc.want, bad)
		})
	}
}

// TestNamespaceRegistryScanFindsFixtures proves the scan itself, on a sample
// tree: it reads a constant, a variable list and a literal call, skips test
// files and the skipped folders, and reads a file whatever its build
// constraint says.
func TestNamespaceRegistryScanFindsFixtures(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, text string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/a/a.go", "//go:build ataniq_nothing\n\npackage a\n\nconst Namespace = \"s.one.v1\"\n")
	write("internal/a/a_test.go", "package a\n\nconst testNamespace = \"s.test.v1\"\n")
	write("internal/b/b.go", "package b\n\nvar Namespaces = [...]string{\"s.two.v1\", \"s.three.v1\"}\n\nfunc f() { VerifyNamespace(nil, \"s.four.v1\", nil, \"\"); instanceid.Sign(nil, \"s.five.v1\", nil); other(\"s.six.v1\") }\n")
	write("third_party/p/p.go", "package p\n\nconst Namespace = \"s.skipped.v1\"\n")
	write("internal/c/testdata/c.go", "package c\n\nconst Namespace = \"s.skipped2.v1\"\n")
	decls, lists, calls := scanNamespaces(t, dir)
	if len(decls) != 1 || decls[0] != (nsDecl{"internal/a", "internal/a/a.go", "Namespace", "s.one.v1"}) {
		t.Errorf("decls = %v", decls)
	}
	if len(lists) != 1 || lists[0].Pkg != "internal/b" || !slices.Equal(lists[0].Values, []string{"s.two.v1", "s.three.v1"}) {
		t.Errorf("lists = %v", lists)
	}
	var got []string
	for _, c := range calls {
		got = append(got, c.Fn+" "+c.Value)
	}
	if !slices.Equal(got, []string{"VerifyNamespace s.four.v1", "instanceid.Sign s.five.v1"}) {
		t.Errorf("calls = %q", got)
	}
}
