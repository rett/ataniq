package clientapi

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedModuleImport is the one package of this repository that clientapi may
// import: the peer-credential leaf, which holds itself to the standard
// library and golang.org/x/sys. It is the only rule that relaxes: every other
// import of the module stays refused, in every file, tests included.
const allowedModuleImport = "ataniq/internal/peercred"

// disallowedImports returns the imports of the Go source src that name this
// module and are not [allowedModuleImport].
func disallowedImports(t *testing.T, name string, src []byte) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if (path == "ataniq" || strings.HasPrefix(path, "ataniq/")) && path != allowedModuleImport {
			bad = append(bad, path)
		}
	}
	return bad
}

// TestImportsNoOtherPackageOfTheRepository keeps the wire structs this
// package's own: it must not import anything else from this module than the
// peercred leaf.
func TestImportsNoOtherPackageOfTheRepository(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no files: %v", err)
	}
	for _, name := range files {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range disallowedImports(t, name, src) {
			t.Errorf("%s imports %s", name, path)
		}
	}
}

// TestImportRuleAllowsExactlyOnePackage checks the rule itself: the peercred
// leaf passes, and a second package of the module, a sub-package of the leaf,
// the module's root and a renamed or blank import of any of them do not.
func TestImportRuleAllowsExactlyOnePackage(t *testing.T) {
	check := func(imports string) []string {
		return disallowedImports(t, "x.go", []byte("package x\n\nimport (\n"+imports+"\n)\n"))
	}
	for _, ok := range []string{
		`"ataniq/internal/peercred"`,
		`pc "ataniq/internal/peercred"`,
		`"fmt"`,
		`"golang.org/x/sys/unix"`,
		`"ataniqx/internal/other"`,
	} {
		if bad := check(ok); len(bad) != 0 {
			t.Errorf("%s refused: %v", ok, bad)
		}
	}
	for _, bad := range []string{
		`"ataniq/internal/instanceid"`,
		`"ataniq/internal/leaddaemon"`,
		`"ataniq/internal/peercred/sub"`,
		`"ataniq/internal/peercredential"`,
		`"ataniq/internal/peercred/"`,
		`"ataniq"`,
		`_ "ataniq/internal/consoleclient"`,
		`. "ataniq/internal/approval/ownerwire"`,
		`x "ataniq/cmd/ataniqd"`,
	} {
		if got := check(bad); len(got) != 1 {
			t.Errorf("%s accepted: %v", bad, got)
		}
	}
	// A second module package next to the allowed one is caught.
	if got := check(`"ataniq/internal/peercred"` + "\n" + `"ataniq/internal/instanceid"`); len(got) != 1 || got[0] != "ataniq/internal/instanceid" {
		t.Errorf("second package: %v", got)
	}
}
