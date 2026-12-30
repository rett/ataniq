package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func init() {
	n4("ParseSeatJournalFlag", testParseSeatJournalFlag)
	n4("SeatImportsAllowList", testSeatImportsAllowList)
}

func testParseSeatJournalFlag(t *testing.T) {
	dir, fp := seatKey(t)
	pin := pinFile(t, fp+"\n", 0o600)
	base := []string{"--origin", seatOrigin, "--listen", "127.0.0.1:8080"}
	with := func(extra ...string) []string { return append(append([]string(nil), base...), extra...) }
	link := []string{"--gate", "192.0.2.1:4443", "--gate-pin-file", pin, "--identity", dir}
	entry := []string{"--gate-entry", "alpha,192.0.2.1:4443," + pin, "--identity", dir}
	journal := filepath.Join(t.TempDir(), "journal")
	for name, args := range map[string][]string{
		"a gate":       with(append(link, "--seat-journal", journal)...),
		"a gate entry": with(append(entry, "--seat-journal", journal)...),
	} {
		o, code, ok := parse(args, io.Discard)
		if !ok || code != 0 || o.seatJournal != journal {
			t.Errorf("%s: refused, or the folder is %q", name, o.seatJournal)
		}
	}
	if o, _, ok := parse(with(link...), io.Discard); !ok || o.seatJournal != "" {
		t.Error("the flag is not optional")
	}
	for name, args := range map[string][]string{
		"a relative path":          with(append(link, "--seat-journal", "journal")...),
		"a dot path":               with(append(link, "--seat-journal", "./journal")...),
		"a path with dots":         with(append(link, "--seat-journal", journal+"/../x")...),
		"a trailing slash":         with(append(link, "--seat-journal", journal+"/")...),
		"an empty value":           with(append(link, "--seat-journal", "")...),
		"no gate link":             with("--seat-journal", journal),
		"a relative path, no link": with("--seat-journal", "journal"),
		"the flag twice, one bad":  with(append(link, "--seat-journal", journal, "--seat-journal", "journal")...),
	} {
		var out bytes.Buffer
		if name == "an empty value" {
			// An empty value is the same as no flag, which is allowed.
			if _, _, ok := parse(args, io.Discard); !ok {
				t.Errorf("%s: refused", name)
			}
			continue
		}
		if _, code, ok := parse(args, &out); ok || code != 2 {
			t.Errorf("%s: accepted (code %d)", name, code)
		}
		if !strings.Contains(out.String(), "Usage: ataniq-seat") || !strings.Contains(out.String(), "--seat-journal") {
			t.Errorf("%s: no usage line in %q", name, out.String())
		}
	}
	if !strings.Contains(usageLine, "[--seat-journal DIR]") {
		t.Error("the usage line does not name the flag")
	}
}

// seatAllowedImports are the packages of this module the seat command's
// files may import.
var seatAllowedImports = map[string]bool{
	"ataniq/internal/seatapp":                     true,
	"ataniq/internal/seatgate":                    true,
	"ataniq/internal/seatlink":                    true,
	"ataniq/internal/seatnotice":                  true,
	"ataniq/internal/authorityhost/decisionguard": true,
	"ataniq/internal/approval/controlcard":        true,
	"ataniq/internal/approval/record":             true,
	"ataniq/internal/approval/ownerwire":          true,
	// The reader of the origin file: the standard library only, which its own
	// import test holds.
	"ataniq/internal/ownerlocal": true,
}

// testSeatImportsAllowList: the seat command, which runs on the authority
// host, imports the standard library and the seat's own packages only (no
// package of the AI host but the one shared reader of the origin file,
// internal/ownerlocal), has no cgo and no build constraint.
func testSeatImportsAllowList(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		checked++
		for _, sfx := range []string{"_linux", "_darwin", "_windows", "_freebsd", "_amd64", "_arm64", "_unix"} {
			if strings.HasSuffix(strings.TrimSuffix(name, ".go"), sfx) {
				t.Errorf("%s: a build constraint in the file's name", name)
			}
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments|parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, cg := range f.Comments {
			if cg.Pos() > f.Package {
				break
			}
			for _, c := range cg.List {
				if strings.HasPrefix(c.Text, "//go:build") || strings.HasPrefix(c.Text, "// +build") {
					t.Errorf("%s: a build constraint", name)
				}
			}
		}
		for _, im := range f.Imports {
			path, err := strconv.Unquote(im.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			first, _, _ := strings.Cut(path, "/")
			switch {
			case path == "C":
				t.Errorf("%s: imports C (cgo)", name)
			case seatAllowedImports[path]:
			case strings.Contains(first, "."), first == "ataniq":
				t.Errorf("%s: imports %s, which is not on the seat's list", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no file was checked")
	}
}
