package hostlayout

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// constraintOf maps every Go file of the package to the one go:build line it
// carries, or "" for none. A file the package gains must be added here, in the
// same change, with its line.
var constraintOf = map[string]string{
	"doc.go":                   "",
	"layout.go":                "",
	"production.go":            "",
	"residue.go":               "",
	"imports_test.go":          "",
	"admin_test.go":            "",
	"sockets.go":               "",
	"sockets_test.go":          "",
	"recording_test.go":        "",
	"layout_release.go":        "//go:build !ataniq_devlaunch",
	"layout_release_test.go":   "//go:build !ataniq_devlaunch",
	"layout_devlaunch.go":      "//go:build linux && ataniq_devlaunch",
	"layout_devlaunch_test.go": "//go:build linux && ataniq_devlaunch",
	"devlaunch_conflict.go":    "//go:build linux && ataniq_devlaunch && (ataniq_canary || ataniq_ownerchannel)",
}

// stringFields returns the name and value of every string field of l.
func stringFields(l Layout) map[string]string {
	out := map[string]string{}
	v := reflect.ValueOf(l)
	for i := 0; i < v.NumField(); i++ {
		if v.Field(i).Kind() != reflect.String {
			continue
		}
		out[v.Type().Field(i).Name] = v.Field(i).String()
	}
	return out
}

// unitFields returns the named service and socket units of the layout.
func unitFields(l Layout) map[string]string {
	units := map[string]string{}
	for name, value := range stringFields(l) {
		if strings.HasSuffix(name, "Unit") || name == "LauncherSocket" {
			units[name] = value
		}
	}
	return units
}

// headerLines returns the lines of a Go file before its package clause.
func headerLines(src string) []string {
	var out []string
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(line, "package ") {
			return out
		}
		out = append(out, strings.TrimRight(line, "\r"))
	}
	return out
}

// TestImports holds the package a leaf: standard library only, and a fixed
// build constraint for every file.
func TestImports(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("StandardLibraryOnly", func(t *testing.T) {
		var checked int
		for _, name := range files {
			if strings.HasSuffix(name, "_test.go") {
				continue
			}
			checked++
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				first, _, _ := strings.Cut(p, "/")
				if p == "C" || p == "unsafe" || strings.Contains(first, ".") || first == "ataniq" {
					t.Errorf("%s imports %q, which is not allowed here", name, p)
				}
			}
		}
		if checked == 0 {
			t.Fatal("no source file was checked")
		}
	})

	t.Run("ConstraintsExact", func(t *testing.T) {
		seen := map[string]bool{}
		for _, name := range files {
			seen[name] = true
			want, ok := constraintOf[name]
			if !ok {
				t.Errorf("%s is not a file this package may hold", name)
				continue
			}
			src, err := os.ReadFile(name)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, l := range headerLines(string(src)) {
				l = strings.TrimSpace(l)
				if strings.HasPrefix(l, "//go:build") || strings.HasPrefix(l, "// +build") {
					got = append(got, l)
				}
			}
			switch {
			case want == "" && len(got) != 0:
				t.Errorf("%s carries a build constraint: %q", name, got)
			case want != "" && (len(got) != 1 || got[0] != want):
				t.Errorf("%s: build constraint lines %q, want exactly %q", name, got, want)
			}
		}
		for name := range constraintOf {
			if !seen[name] {
				t.Errorf("%s is missing", name)
			}
		}
	})
}
