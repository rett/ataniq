package activation

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"testing"
)

// exportedNames returns the sorted exported top-level names of a Go file's
// source: constants, variables, types and functions, and the exported methods
// as Receiver.Method. It parses the file whatever the build tag says.
func exportedNames(t *testing.T, name string) []string {
	t.Helper()
	src, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), name, src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					for _, n := range s.Names {
						if n.IsExported() {
							names = append(names, n.Name)
						}
					}
				case *ast.TypeSpec:
					if s.Name.IsExported() {
						names = append(names, s.Name.Name)
					}
				}
			}
		case *ast.FuncDecl:
			if !d.Name.IsExported() {
				continue
			}
			if d.Recv == nil {
				names = append(names, d.Name.Name)
				continue
			}
			recv := d.Recv.List[0].Type
			if star, ok := recv.(*ast.StarExpr); ok {
				recv = star.X
			}
			id, ok := recv.(*ast.Ident)
			if !ok {
				t.Fatalf("%s: the receiver of %s is not a plain type name", name, d.Name.Name)
			}
			names = append(names, id.Name+"."+d.Name.Name)
		}
	}
	slices.Sort(names)
	return names
}

func init() {
	// The two profile files are the only files that differ between the builds,
	// so their exported names are the exported surface that differs. A new
	// exported name in either is a reviewed edit of this list: untagged callers
	// must compile under both profiles.
	register("DevProfileSurface", func(t *testing.T) {
		release := exportedNames(t, "profile_release.go")
		wantRelease := []string{"Format", "Namespace", "Waiver"}
		if !slices.Equal(release, wantRelease) {
			t.Fatalf("profile_release.go exports %v, want %v", release, wantRelease)
		}
		dev := exportedNames(t, "profile_devlaunch.go")
		wantDev := []string{
			"ErrMachineMismatch", "ErrProductionPinsMissing", "ErrSunset", "ErrWaiverExpired", "ErrWaiverNotYetValid",
			"Format", "Namespace", "ReasonMachineMismatch", "ReasonProductionPinsMissing", "ReasonSunset",
			"ReasonWaiverExpired", "ReasonWaiverNotYetValid", "Waiver",
			"pinsFS.Open", "pinsFS.ReadFile",
		}
		slices.Sort(wantDev)
		if !slices.Equal(dev, wantDev) {
			t.Fatalf("profile_devlaunch.go exports %v, want %v", dev, wantDev)
		}
		for _, n := range release {
			if !slices.Contains(dev, n) {
				t.Errorf("%s is exported by the release profile and not by the dev profile", n)
			}
		}
	})
}
