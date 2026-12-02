package main

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The import guard keeps the command small: it reads the direct imports of
// each non-test file and refuses a process package, any network package, cgo
// and every package of this module except the ones the file's rule allows.
// golang.org/x/sys/unix is the one module outside the standard library any
// file may use.
//
// Every file may import assert, profile and safefile. safefile is allowed
// because the pass-through mode walks each bind source by handle (rule B1) and
// must not have a second walker of its own: it imports only the standard
// library and golang.org/x/sys/unix, starts no process and uses no network.
// The package mountpoints, which holds the holder's check of the same walks,
// stays out: it is the holder's side (it resolves real paths, makes mount
// points and reads the tree's git files), and the probe needs none of that.
//
// The pass-through file, passfds_linux.go, may also import sockpin and
// startwire: two leaves over the standard library and golang.org/x/sys/unix
// that start no process and use no net. sockpin is the one way a managed
// process reaches a holder's socket, and startwire gives the one admission
// byte of the gate connection. No other file of the command may import them.
const passThroughFile = "passfds_linux.go"

// importAllowed is the one rule: whether the file named may import p.
func importAllowed(file, p string) bool {
	first, _, _ := strings.Cut(p, "/")
	switch {
	case p == "C" || p == "unsafe" || p == "os/exec" || p == "plugin":
		return false
	case p == "net" || strings.HasPrefix(p, "net/"):
		return false // includes net/http
	case strings.HasPrefix(p, "ataniq/"):
		switch p {
		case "ataniq/internal/leadsandbox/assert", "ataniq/internal/leadsandbox/profile", "ataniq/internal/leadsandbox/safefile":
			return true
		case "ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire":
			return file == passThroughFile
		}
		return false
	case strings.Contains(first, "."):
		return p == "golang.org/x/sys/unix"
	}
	return true
}

// importsOf reads the direct imports of a source file.
func importsOf(t *testing.T, name string) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestImportGuard(t *testing.T) {
	t.Run("EveryFileKeepsItsRule", func(t *testing.T) {
		entries, err := os.ReadDir(".")
		if err != nil {
			t.Fatal(err)
		}
		files := 0
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			files++
			for _, p := range importsOf(t, name) {
				if !importAllowed(name, p) {
					t.Errorf("%s imports %s", name, p)
				}
			}
		}
		if files == 0 {
			t.Fatal("no Go files checked")
		}
	})

	t.Run("PassThroughFileMayImportTwoMore", func(t *testing.T) {
		const sockpin, startwire = "ataniq/internal/sockpin", "ataniq/internal/leadsandbox/startwire"
		for _, c := range []struct {
			file, imp string
			want      bool
		}{
			{passThroughFile, sockpin, true}, {passThroughFile, startwire, true},
			{passThroughFile, "ataniq/internal/leadsandbox/safefile", true},
			{passThroughFile, "ataniq/internal/leadsandbox/mountpoints", false},
			{passThroughFile, "ataniq/internal/leadholder/sandboxstart", false},
			{passThroughFile, "ataniq/internal/hostlayout", false},
			{passThroughFile, "net", false}, {passThroughFile, "os/exec", false},
			{"inside_linux.go", sockpin, false}, {"inside_linux.go", startwire, false},
			{"args.go", sockpin, false}, {"args.go", startwire, false},
			{"release_linux.go", sockpin, false}, {"release_linux.go", startwire, false},
			{"other_linux.go", sockpin, false}, {"other_linux.go", startwire, false},
		} {
			if got := importAllowed(c.file, c.imp); got != c.want {
				t.Errorf("%s importing %s: allowed %v, want %v", c.file, c.imp, got, c.want)
			}
		}
		// The allowance is not dead text: the file really imports both.
		got := importsOf(t, passThroughFile)
		for _, p := range []string{sockpin, startwire} {
			if !slices.Contains(got, p) {
				t.Errorf("%s does not import %s", passThroughFile, p)
			}
		}
	})
}
