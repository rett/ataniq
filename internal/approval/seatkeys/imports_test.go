package seatkeys

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package is a leaf: it imports the standard library, the record package and
// golang.org/x/sys/unix, in its tests as well, and no file of it has a build
// constraint that names a tag. A standard package has no dot in the first
// element of its path and is not of this module. So it can be imported by an
// untagged command without bringing the journal, the owner channel or any other
// package of the module with it.
func TestImports(t *testing.T) {
	t.Run("SeatkeysRecordOnly", func(t *testing.T) {
		const record = "ataniq/internal/approval/record"
		const unix = "golang.org/x/sys/unix"
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		sources, usesRecord := 0, false
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") {
				continue
			}
			if !strings.HasSuffix(e.Name(), "_test.go") {
				sources++
			}
			data, err := os.ReadFile(e.Name())
			if err != nil {
				t.Fatal(err)
			}
			for _, line := range strings.Split(string(data), "\n") {
				if constraint := strings.HasPrefix(line, "//go:build") || strings.HasPrefix(line, "// +build"); constraint &&
					(strings.Contains(line, "ataniq_canary") || strings.Contains(line, "ataniq_ownerchannel")) {
					t.Errorf("%s has a build constraint that names a tag: %s", e.Name(), line)
				}
			}
			f, err := parser.ParseFile(token.NewFileSet(), e.Name(), data, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				switch {
				case path == record:
					usesRecord = true
				case path == unix:
				default:
					first, _, _ := strings.Cut(path, "/")
					if strings.Contains(first, ".") || first == "ataniq" {
						t.Errorf("%s imports %s, which is neither the standard library, %s nor %s", e.Name(), path, record, unix)
					}
				}
			}
		}
		if sources < 3 {
			t.Fatalf("read %d files that are not tests, want the whole package", sources)
		}
		if !usesRecord {
			t.Fatalf("no file imports %s: the test did not read the package", record)
		}
	})
}
