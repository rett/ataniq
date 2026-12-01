package ownerchannel

import (
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// The package imports, of this repository, only the packages the seams note
// lists for it, and nothing that opens a socket or runs a program, and
// gatehost, the seat gate's handler, for its adapter (gate.go). Its test files
// may also import the stand-in door, the software authenticator and the gate's
// transport package (for the peer and the coded error the handler's tests
// read).
func TestImportsOnlyWhatTheSeamsNoteAllows(t *testing.T) {
	allowed := map[string]bool{
		"ataniq/internal/approval/record":       true,
		"ataniq/internal/approval/card":         true,
		"ataniq/internal/approval/limits":       true,
		"ataniq/internal/approval/presence":     true,
		"ataniq/internal/approval/door":         true,
		"ataniq/internal/approval/ownerjournal": true,
		"ataniq/internal/approval/ownerwire":    true,
		"ataniq/internal/approval/seatpair":     true,
		"ataniq/internal/approval/credkind":     true,
		// auth.go: the adapter to the seat's authentication (the login, the
		// store of challenges, the counters and the pairing), which is a leaf.
		"ataniq/internal/approval/seatauth": true,
		// gate.go: the adapter of the service to the seat gate's handler,
		// which imports nothing of this package. It gives the handler the
		// words of the service's errors and holds the service to the
		// handler's ports.
		"ataniq/internal/approval/gatehost": true,
	}
	banned := map[string]bool{"net": true, "os/exec": true, "syscall": true, "os": true}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		files++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		isTest := strings.HasSuffix(name, "_test.go")
		for _, imp := range f.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			first, _, _ := strings.Cut(path, "/")
			switch {
			case first == "ataniq":
				testOnly := path == "ataniq/internal/approval/door/doortest" || path == "ataniq/internal/approval/webauthntest" ||
					path == "ataniq/internal/seatgate"
				if !allowed[path] && !(isTest && testOnly) {
					t.Errorf("%s imports %s", name, path)
				}
			case strings.Contains(first, "."):
				t.Errorf("%s imports %s, which is not the standard library", name, path)
			case !isTest && banned[path]:
				t.Errorf("%s imports %s", name, path)
			}
		}
		// No file carries a build line.
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "//go:"+"build") || strings.Contains(string(b), "// +"+"build") {
			t.Errorf("%s has a build line", name)
		}
	}
	if files < 10 {
		t.Fatalf("read %d files", files)
	}
}
