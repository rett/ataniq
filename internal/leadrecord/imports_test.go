package leadrecord_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImports keeps the package a leaf that the holder and the desk can both
// have: of this repository it knows the wire frames only, and it opens no file.
func TestImports(t *testing.T) {
	allowed := map[string]bool{
		"bufio": true, "bytes": true, "encoding/binary": true, "errors": true, "fmt": true,
		"hash/crc32": true, "io": true, "time": true,
		"ataniq/internal/leadholder/wire": true,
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
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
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
