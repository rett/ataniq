//go:build linux && ataniq_canary

package main

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

// A scratch or canary daemon never constructs the home client (N6, section 8:
// "constructing the home client"). The refusal at open is the client's own: New
// refuses a registry that is not a version 3 managed one, which a scratch
// registry never is (internal/homeclient, RefusesScratchRegistry). This test is
// the other half: a source check that no file of the scratch run reaches the
// package, and that it stays true when the managed composition imports it.

const homeClientImport = "ataniq/internal/homeclient"

// scratchHCDirs are the folders of the daemon, its lead control plane and its
// canary tree; a folder that ends in "/..." is read with its subfolders.
var scratchHCDirs = []string{
	"cmd/ataniqd",
	"internal/leaddaemon",
	"internal/leadcontrol",
	"internal/leadchat",
	"internal/leadcanary/...",
}

const (
	scratchHCCanary = "ataniq_canary"
	scratchHCOwner  = "ataniq_ownerchannel"
)

// scratchHCTagSets are the build tag sets a file is judged under. The first is
// the build without any tag: the managed daemon's.
var scratchHCTagSets = [][]string{
	nil,
	{scratchHCCanary},
	{scratchHCOwner},
	{scratchHCCanary, scratchHCOwner},
}

var scratchHCKnownOS = []string{"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js",
	"linux", "nacl", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos"}

var scratchHCKnownArch = []string{"386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips",
	"mipsle", "mips64", "mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le", "riscv", "riscv64", "s390",
	"s390x", "sparc", "sparc64", "wasm"}

// scratchHCNameBuilds applies the file-name constraint of Go (_GOOS, _GOARCH and
// _GOOS_GOARCH before the extension) for linux/amd64.
func scratchHCNameBuilds(name string) bool {
	stem := strings.TrimSuffix(strings.TrimSuffix(name, ".go"), "_test")
	parts := strings.Split(stem, "_")
	if len(parts) < 2 {
		return true
	}
	last := parts[len(parts)-1]
	if slices.Contains(scratchHCKnownArch, last) {
		if last != "amd64" {
			return false
		}
		if len(parts) >= 3 && slices.Contains(scratchHCKnownOS, parts[len(parts)-2]) {
			return parts[len(parts)-2] == "linux"
		}
		return true
	}
	if slices.Contains(scratchHCKnownOS, last) {
		return last == "linux"
	}
	return true
}

// scratchHCFile is one source file of the scratch run's folders.
type scratchHCFile struct {
	dir, name string
	tree      *ast.File
	imports   bool            // imports the home client
	expr      constraint.Expr // nil when the file has no constraint line
	builds    []bool          // under each of scratchHCTagSets
}

func (f scratchHCFile) path() string { return path.Join(f.dir, f.name) }

// tagged says the file builds under some tag and not without one: it is a file
// of the scratch run, or of the owner channel.
func (f scratchHCFile) tagged() bool {
	return !f.builds[0] && (f.builds[1] || f.builds[2] || f.builds[3])
}

// namesTag says the file's constraint mentions either tag.
func (f scratchHCFile) namesTag() bool {
	if f.expr == nil {
		return false
	}
	found := false
	scratchHCWalk(f.expr, func(tag string) {
		if tag == scratchHCCanary || tag == scratchHCOwner {
			found = true
		}
	})
	return found
}

func scratchHCWalk(e constraint.Expr, visit func(tag string)) {
	switch x := e.(type) {
	case *constraint.TagExpr:
		visit(x.Tag)
	case *constraint.NotExpr:
		scratchHCWalk(x.X, visit)
	case *constraint.AndExpr:
		scratchHCWalk(x.X, visit)
		scratchHCWalk(x.Y, visit)
	case *constraint.OrExpr:
		scratchHCWalk(x.X, visit)
		scratchHCWalk(x.Y, visit)
	}
}

func scratchHCEval(e constraint.Expr, tags []string) bool {
	return e.Eval(func(tag string) bool {
		switch {
		case tag == "linux", tag == "amd64", tag == "unix", tag == "gc":
			return true
		case strings.HasPrefix(tag, "go1."):
			return true
		}
		return slices.Contains(tags, tag)
	})
}

// scratchHCRead parses one file and judges its build constraint under each tag
// set with go/build/constraint. The constraint is the //go:build line before
// the package clause.
func scratchHCRead(fset *token.FileSet, fsys fs.FS, dir, name string) (scratchHCFile, error) {
	src, err := fs.ReadFile(fsys, path.Join(dir, name))
	if err != nil {
		return scratchHCFile{}, err
	}
	tree, err := parser.ParseFile(fset, path.Join(dir, name), src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return scratchHCFile{}, err
	}
	f := scratchHCFile{dir: dir, name: name, tree: tree}
	for _, imp := range tree.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return scratchHCFile{}, err
		}
		if p == homeClientImport {
			f.imports = true
		}
	}
	for _, group := range tree.Comments {
		if group.End() > tree.Package {
			break
		}
		for _, c := range group.List {
			if !constraint.IsGoBuild(c.Text) {
				continue
			}
			if f.expr, err = constraint.Parse(c.Text); err != nil {
				return scratchHCFile{}, fmt.Errorf("%s: %v", path.Join(dir, name), err)
			}
		}
	}
	nameOK := scratchHCNameBuilds(name)
	for _, tags := range scratchHCTagSets {
		ok := nameOK
		if ok && f.expr != nil {
			ok = scratchHCEval(f.expr, tags)
		}
		f.builds = append(f.builds, ok)
	}
	return f, nil
}

// scratchHCTopLevel returns the names a file declares at top level, not its
// methods.
func scratchHCTopLevel(tree *ast.File) []string {
	var names []string
	for _, d := range tree.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil && d.Name.Name != "init" && d.Name.Name != "_" {
				names = append(names, d.Name.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					names = append(names, s.Name.Name)
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.Name != "_" {
							names = append(names, n.Name)
						}
					}
				}
			}
		}
	}
	return names
}

// Resolve the identifiers in each scratch build. Only a package-scope
// object can be a managed declaration, including when used as a literal key.
func scratchHCUses(fset *token.FileSet, files []scratchHCFile, declared map[string]string, imports func(string, int) (types.Importer, error)) ([]string, error) {
	var hits []string
	for set := 1; set < len(scratchHCTagSets); set++ {
		var inputs, tagged []*ast.File
		for _, f := range files {
			if f.builds[set] {
				inputs = append(inputs, f.tree)
				if f.tagged() {
					tagged = append(tagged, f.tree)
				}
			}
		}
		if len(tagged) == 0 {
			continue
		}
		dir := files[0].dir
		imp, err := imports(dir, set)
		if err != nil {
			return nil, err
		}
		conf := types.Config{Importer: imp}
		info := types.Info{Uses: make(map[*ast.Ident]types.Object)}
		pkg, err := conf.Check("ataniq/"+dir, fset, inputs, &info)
		if err != nil {
			return nil, fmt.Errorf("check %s with %v: %w", dir, scratchHCTagSets[set], err)
		}
		for _, tree := range tagged {
			ast.Inspect(tree, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				from, managed := declared[id.Name]
				if obj := info.Uses[id]; managed && obj != nil && obj.Parent() == pkg.Scope() {
					hits = append(hits, fmt.Sprintf("%s is built only with a tag and uses %s (of %s)", fset.PositionFor(tree.Pos(), false).Filename, id.Name, from))
				}
				return true
			})
		}
	}
	slices.Sort(hits)
	return slices.Compact(hits), nil
}

// scratchHCList returns the non-test Go files of the folders, each as a dir
// and a name.
func scratchHCList(fsys fs.FS, dirs []string) ([][2]string, error) {
	var out [][2]string
	for _, d := range dirs {
		root, deep := strings.CutSuffix(d, "/...")
		err := fs.WalkDir(fsys, root, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if p != root && !deep {
					return fs.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				out = append(out, [2]string{path.Dir(p), path.Base(p)})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// scratchHCCheck reads the folders and returns what it found wrong, and how many
// files and tagged files of cmd/ataniqd it judged.
func scratchHCCheck(fsys fs.FS, dirs []string, imports func(string, int) (types.Importer, error)) (problems []string, files, taggedInCmd int, err error) {
	list, err := scratchHCList(fsys, dirs)
	if err != nil {
		return nil, 0, 0, err
	}
	fset := token.NewFileSet()
	byDir := map[string][]scratchHCFile{}
	for _, l := range list {
		f, err := scratchHCRead(fset, fsys, l[0], l[1])
		if err != nil {
			return nil, 0, 0, err
		}
		byDir[f.dir] = append(byDir[f.dir], f)
		files++
		if f.dir == "cmd/ataniqd" && f.tagged() {
			taggedInCmd++
		}
	}
	dirNames := make([]string, 0, len(byDir))
	for d := range byDir {
		dirNames = append(dirNames, d)
	}
	sort.Strings(dirNames)
	for _, d := range dirNames {
		declared := map[string]string{} // top-level name -> the managed file declaring it
		for _, f := range byDir[d] {
			if f.imports {
				for _, n := range scratchHCTopLevel(f.tree) {
					declared[n] = f.name
				}
			}
		}
		for _, f := range byDir[d] {
			if !slices.Contains(f.builds, true) {
				continue // never built on linux
			}
			switch {
			case f.imports && f.tagged():
				problems = append(problems, f.path()+" builds only with a tag and imports the home client")
			case f.imports && !strings.HasPrefix(f.name, "managed_"):
				problems = append(problems, f.path()+" imports the home client and is not a managed_*.go file")
			case f.imports && f.namesTag():
				problems = append(problems, f.path()+" imports the home client and its constraint names a scratch tag")
			}
		}
		if len(declared) != 0 {
			hits, err := scratchHCUses(fset, byDir[d], declared, imports)
			if err != nil {
				return nil, 0, 0, err
			}
			problems = append(problems, hits...)
		}
	}
	return problems, files, taggedInCmd, nil
}

func TestScratchNeverOpensHomeClient(t *testing.T) {
	// Load the selected toolchain's offline export data once per package and build.
	byBuild := map[string]types.Importer{}
	imports := func(dir string, set int) (types.Importer, error) {
		tags := strings.Join(scratchHCTagSets[set], ",")
		key := dir + ":" + tags
		if imp := byBuild[key]; imp != nil {
			return imp, nil
		}
		cmd := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "list", "-deps", "-export", "-tags", tags, "-f", "{{.ImportPath}} {{.Export}}", "ataniq/"+dir)
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "GOTOOLCHAIN=local", "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("list dependencies of %s: %w", key, err)
		}
		archives := map[string]string{}
		for line := range strings.Lines(string(out)) {
			name, file, _ := strings.Cut(strings.TrimSpace(line), " ")
			archives[name] = file
		}
		imp := importer.ForCompiler(token.NewFileSet(), "gc", func(name string) (io.ReadCloser, error) {
			return os.Open(archives[name])
		})
		byBuild[key] = imp
		return imp, nil
	}
	t.Run("Tree", func(t *testing.T) {
		root := os.DirFS("../..")
		if _, err := fs.Stat(root, "go.mod"); err != nil {
			t.Fatalf("the module root is not two folders up: %v", err)
		}
		problems, files, taggedInCmd, err := scratchHCCheck(root, scratchHCDirs, imports)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range problems {
			t.Error(p)
		}
		// The positive control: the check read the scratch run's own files.
		if files == 0 {
			t.Fatal("no file was checked")
		}
		if taggedInCmd == 0 {
			t.Fatal("no file of cmd/ataniqd that builds only with a tag was checked")
		}
	})

	// The check itself, over small trees.
	t.Run("Synthetic", func(t *testing.T) {
		const hdr = "package main\n\n"
		imp := "import _ \"" + homeClientImport + "\"\n"
		tree := func(files map[string]string) fstest.MapFS {
			m := fstest.MapFS{}
			for name, src := range files {
				m[name] = &fstest.MapFile{Data: []byte(src)}
			}
			return m
		}
		const canaryOnly = "//go:build linux && ataniq_canary\n\n"
		base := map[string]string{
			"internal/leaddaemon/doc.go":   "package leaddaemon\n",
			"cmd/ataniqd/main_linux.go":    "//go:build linux\n\n" + hdr + "func main() {}\n",
			"cmd/ataniqd/scratch_linux.go": canaryOnly + hdr + "func scratch() {}\n",
		}
		with := func(extra map[string]string) fstest.MapFS {
			files := map[string]string{}
			for k, v := range base {
				files[k] = v
			}
			for k, v := range extra {
				files[k] = v
			}
			return tree(files)
		}
		cases := []struct {
			name  string
			files map[string]string
			want  string // a substring of a problem, "" for none
		}{
			{"the base is clean", nil, ""},
			{"a managed file may import it", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": "//go:build linux\n\n" + hdr + imp + "func runManaged() {}\n"}, ""},
			{"a canary-only file imports it", map[string]string{
				"cmd/ataniqd/canary_x_linux.go": canaryOnly + hdr + imp}, "builds only with a tag and imports"},
			{"an owner-only file imports it", map[string]string{
				"internal/leaddaemon/owner_linux.go": "//go:build linux && ataniq_ownerchannel\n\n" + hdr + imp}, "builds only with a tag and imports"},
			{"a file of both tags imports it", map[string]string{
				"cmd/ataniqd/both_linux.go": "//go:build ataniq_canary && ataniq_ownerchannel\n\n" + hdr + imp}, "builds only with a tag and imports"},
			{"an untagged file with another name imports it", map[string]string{
				"cmd/ataniqd/main_gate_linux.go": hdr + imp}, "not a managed_*.go file"},
			{"a managed file whose constraint names the off tag", map[string]string{
				"cmd/ataniqd/managed_off_linux.go": "//go:build linux && !ataniq_canary\n\n" + hdr + imp}, "names a scratch tag"},
			{"a managed file that builds with the tag only", map[string]string{
				"cmd/ataniqd/managed_tag_linux.go": canaryOnly + hdr + imp}, "builds only with a tag and imports"},
			{"a canary-only file calls the managed composition", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": "//go:build linux\n\n" + hdr + imp + "func runManaged() {}\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "func other() { runManaged() }\n"}, "uses runManaged (of managed_run_linux.go)"},
			{"a map key can name a managed constant", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "const index = 1\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "type counts map[int]int\nvar _ = []counts{{index: 2}}\n"}, "uses index"},
			{"a keyed array index can name a managed constant", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "const index = 1\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "var _ = [...]int{index: 2}\n"}, "uses index"},
			{"a struct label is not a package constant", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "const index = 1\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "type entry struct{ index int }; var _ = []entry{{index: 2}}\n"}, ""},
			{"a shadowing map key is local", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "const index = 1\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "func other() { index := 2; _ = map[int]int{index: 1} }\n"}, ""},
			{"a local name is not the managed one", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": "//go:build linux\n\n" + hdr + imp + "func runManaged() {}\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "type T struct { runManaged int }; var x T\nfunc other() { runManaged := 1; _ = runManaged; _ = x.runManaged; _ = T{runManaged: 2} }\n"}, ""},
			{"a method may share a managed name", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "func runManaged() {}\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "type T struct{}\nfunc (T) runManaged() {}\n"}, ""},
			{"a method may not call a managed function", map[string]string{
				"cmd/ataniqd/managed_run_linux.go": hdr + imp + "func runManaged() {}\n",
				"cmd/ataniqd/canary_y_linux.go":    canaryOnly + hdr + "type T struct{}\nfunc (T) runManaged() { runManaged() }\n"}, "uses runManaged (of managed_run_linux.go)"},
			{"a file for another system is not built", map[string]string{
				"cmd/ataniqd/canary_z_windows.go": canaryOnly + hdr + imp}, ""},
		}
		for _, tc := range cases {
			problems, files, tagged, err := scratchHCCheck(with(tc.files), []string{"cmd/ataniqd", "internal/leaddaemon"}, imports)
			if err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			if tagged == 0 || files == 0 {
				t.Fatalf("%s: the check read %d files, %d tagged", tc.name, files, tagged)
			}
			switch {
			case tc.want == "" && len(problems) != 0:
				t.Errorf("%s: problems %v", tc.name, problems)
			case tc.want != "" && !strings.Contains(strings.Join(problems, "\n"), tc.want):
				t.Errorf("%s: problems %v do not say %q", tc.name, problems, tc.want)
			}
		}

		// With no tagged file in cmd/ataniqd the positive control reports none.
		_, _, tagged, err := scratchHCCheck(tree(map[string]string{
			"cmd/ataniqd/main_linux.go": "//go:build linux\n\n" + hdr + "func main() {}\n"}), []string{"cmd/ataniqd"}, imports)
		if err != nil || tagged != 0 {
			t.Fatalf("an untagged tree: tagged %d, %v", tagged, err)
		}
	})
}
