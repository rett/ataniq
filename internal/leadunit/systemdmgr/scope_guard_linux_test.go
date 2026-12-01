package systemdmgr

import (
	"bufio"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The guard: the system scope is constructed only by the root launcher. The
// test parses the Go source of the whole module, so a mention in a comment or a
// string is not a use, and a use under another name of the import, in a test
// file or in a file with a build constraint is one.

const (
	guardModule    = "ataniq"
	guardImport    = "ataniq/internal/leadunit/systemdmgr"
	guardDefDir    = "internal/leadunit/systemdmgr"
	guardDaemonSrc = "cmd/ataniqd/main_linux.go"
)

// guardAllowed are the package directories that may construct the system scope,
// besides this package. A subfolder is not the package: internal/launcher/client
// is the daemon's client of the launcher and runs in the daemon.
var guardAllowed = map[string]bool{
	"internal/launcher":   true,
	"cmd/ataniq-launcher": true,
	guardDefDir:           true,
}

// guardReport is what one scan of a source tree found.
type guardReport struct {
	offenders     []string // "dir/file.go:line what", sorted
	scanned       int
	sawDefinition bool // the package's own "func SystemScope"
	sawDaemon     bool // cmd/ataniqd/main_linux.go
}

// offenderFiles returns the files of the offenders, sorted and without
// repetition.
func (r guardReport) offenderFiles() []string {
	seen := map[string]bool{}
	var out []string
	for _, o := range r.offenders {
		f, _, _ := strings.Cut(o, ":")
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// findModuleRoot walks up from dir to the first go.mod whose module is
// "ataniq".
func findModuleRoot(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for {
		if moduleOf(filepath.Join(dir, "go.mod")) == guardModule {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", fmt.Errorf("no go.mod of module %s above the start", guardModule)
		}
		dir = up
	}
}

// moduleOf returns the module path of a go.mod, or "" when it is not there.
func moduleOf(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if w := strings.Fields(sc.Text()); len(w) >= 2 && w[0] == "module" {
			return strings.Trim(w[1], `"`)
		}
	}
	return ""
}

// scanSystemScope parses every Go file below root, test files and files with a
// build constraint included, and reports each use of the system scope outside
// the allowed package directories. It skips directories whose name starts with
// a dot and those named testdata or build, and any directory below root that
// has a go.mod of its own. A file that does not parse is an error.
func scanSystemScope(root string) (guardReport, error) {
	var rep guardReport
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if n := d.Name(); strings.HasPrefix(n, ".") || n == "testdata" || n == "build" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return fmt.Errorf("%s does not parse: %w", rel, err)
		}
		rep.scanned++
		rel = filepath.ToSlash(rel)
		dir := filepath.ToSlash(filepath.Dir(rel))
		if rel == guardDaemonSrc {
			rep.sawDaemon = true
		}
		if dir == guardDefDir {
			for _, decl := range f.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "SystemScope" {
					rep.sawDefinition = true
				}
			}
		}
		if guardAllowed[dir] {
			return nil
		}
		for _, imp := range f.Imports {
			if p, err := strconv.Unquote(imp.Path.Value); err != nil || p != guardImport {
				continue
			}
			local := "systemdmgr"
			if imp.Name != nil {
				local = imp.Name.Name
			}
			switch local {
			case "_":
				continue
			case ".":
				rep.offenders = append(rep.offenders, fmt.Sprintf("%s:%d dot import", rel, fset.Position(imp.Pos()).Line))
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "SystemScope" {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == local {
					rep.offenders = append(rep.offenders, fmt.Sprintf("%s:%d %s.SystemScope", rel, fset.Position(sel.Pos()).Line, local))
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		return guardReport{}, err
	}
	sort.Strings(rep.offenders)
	return rep, nil
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const guardCall = "var _ = systemdmgr.SystemScope()\n"

func guardFile(pkg, body string) string {
	return "package " + pkg + "\n\nimport \"" + guardImport + "\"\n\n" + body
}

func testOnlyLauncherConstructs(t *testing.T) {
	t.Run("RealTree", func(t *testing.T) {
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		root, err := findModuleRoot(wd)
		if err != nil {
			t.Fatal(err)
		}
		rep, err := scanSystemScope(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(rep.offenders) != 0 {
			t.Errorf("the system scope is constructed outside internal/launcher and cmd/ataniq-launcher:\n%s", strings.Join(rep.offenders, "\n"))
		}
		if rep.scanned == 0 {
			t.Error("no Go file was scanned")
		}
		if !rep.sawDefinition {
			t.Error("the definition of SystemScope was not seen")
		}
		if !rep.sawDaemon {
			t.Errorf("%s was not seen: the walk did not leave the package", guardDaemonSrc)
		}
	})

	t.Run("Fixture", func(t *testing.T) {
		root := t.TempDir()
		offending := guardFile("m", guardCall)
		writeTree(t, root, map[string]string{
			"go.mod": "module ataniq\n\ngo 1.21\n",
			// Accepted: the two package directories and the package itself.
			"internal/launcher/a.go":      guardFile("launcher", guardCall),
			"cmd/ataniq-launcher/main.go": guardFile("main", "func main() { _ = systemdmgr.SystemScope() }\n"),
			guardDefDir + "/scope.go":     "package systemdmgr\n\ntype Scope struct{}\n\nfunc SystemScope() Scope { return Scope{} }\n",
			// Accepted: an unrelated SystemScope, and a mention that is no use.
			"internal/w/own.go":     "package w\n\ntype t struct{}\n\nfunc (t) SystemScope() {}\n\nfunc SystemScope() int { return 1 }\n\nvar _ = SystemScope()\n\nfunc f() { t{}.SystemScope() }\n",
			"internal/w/mention.go": guardFile("w", "// systemdmgr.SystemScope() is for the launcher.\nconst s = \"systemdmgr.SystemScope\"\n\nvar _ systemdmgr.Scope\n"),
			// Reported.
			"internal/launcher/client/c.go": guardFile("client", guardCall),
			"internal/leaddaemon/d.go":      "package leaddaemon\n\nimport sm \"" + guardImport + "\"\n\nvar _ = sm.SystemScope()\n",
			"cmd/ataniqd/e_test.go":         guardFile("main", guardCall),
			"internal/x/f.go":               "package x\n\nimport . \"" + guardImport + "\"\n\nvar _ = Scope{}\n",
			"internal/y/g.go":               "//go:build ataniq_canary\n\npackage y\n\nimport \"" + guardImport + "\"\n\n" + guardCall,
			"internal/z/h.go":               guardFile("z", "var f = systemdmgr.SystemScope\n"),
			// Skipped: hidden, testdata, build and a folder with its own go.mod.
			".hidden/h.go":                     offending,
			"internal/q/testdata/t.go":         offending,
			"build/b.go":                       offending,
			"third_party/patched/m/go.mod":     "module m\n",
			"third_party/patched/m/m.go":       offending,
			"third_party/patched/m/sub/sub.go": offending,
		})
		sub := filepath.Join(root, "internal", "launcher")
		if got, err := findModuleRoot(sub); err != nil || got != root {
			t.Fatalf("module root %q, %v", got, err)
		}
		rep, err := scanSystemScope(root)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"cmd/ataniqd/e_test.go",
			"internal/launcher/client/c.go",
			"internal/leaddaemon/d.go",
			"internal/x/f.go",
			"internal/y/g.go",
			"internal/z/h.go",
		}
		if got := rep.offenderFiles(); !reflect.DeepEqual(got, want) {
			t.Fatalf("offenders\n got %q\nwant %q\nall %q", got, want, rep.offenders)
		}
		if len(rep.offenders) != len(want) {
			t.Fatalf("a file was reported twice: %q", rep.offenders)
		}
		if !rep.sawDefinition || rep.sawDaemon || rep.scanned != 11 {
			t.Fatalf("%+v", rep)
		}
		for _, o := range rep.offenders {
			if strings.HasPrefix(o, "internal/x/f.go") != strings.HasSuffix(o, "dot import") {
				t.Errorf("%s", o)
			}
		}

		// A file that does not parse fails the scan, and a tree with no
		// module of that name has no root.
		writeTree(t, root, map[string]string{"internal/bad/b.go": "package bad\n\nfunc (\n"})
		if _, err := scanSystemScope(root); err == nil || !strings.Contains(err.Error(), "internal/bad/b.go") {
			t.Fatalf("a file that does not parse: %v", err)
		}
		other := t.TempDir()
		writeTree(t, other, map[string]string{"go.mod": "module other\n"})
		if moduleOf(filepath.Join(other, "go.mod")) != "other" {
			t.Fatal("the module of a go.mod is not read")
		}
		if got, err := findModuleRoot(other); err == nil && got == other {
			t.Fatalf("a module that is not ataniq is its root")
		}
	})
}
