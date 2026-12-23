package recorder

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImports keeps the recorder to the frames, the segment format and the
// project name of this repository: it does not import the attach service, a
// command, the daemon or the host layout, whose paths the caller gives.
func TestImports(t *testing.T) {
	allowed := map[string]bool{
		"errors": true, "fmt": true, "io": true, "io/fs": true, "net": true, "os": true,
		"path/filepath": true, "slices": true, "strconv": true, "strings": true, "sync": true,
		"sync/atomic": true, "syscall": true, "time": true, "golang.org/x/sys/unix": true,
		"ataniq/internal/leadholder/wire": true, "ataniq/internal/leadrecord": true,
		"ataniq/internal/leadrole": true,
	}
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly|parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		// No build tag: the package joins the release closure as it is.
		for _, g := range f.Comments {
			for _, c := range g.List {
				if strings.HasPrefix(c.Text, "//go:build") || strings.HasPrefix(c.Text, "// +build") {
					t.Errorf("%s has a build constraint", name)
				}
			}
		}
		for _, imp := range f.Imports {
			seen++
			if p, err := strconv.Unquote(imp.Path.Value); err != nil || !allowed[p] {
				t.Errorf("%s imports %s", name, imp.Path.Value)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no import was checked")
	}
}
