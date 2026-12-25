//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"ataniq/internal/activation"
	"ataniq/internal/hostlayout"
	"ataniq/internal/leaddaemon"
	"ataniq/internal/leadunit"
)

// The files that may build or set the dev launch banner, and the two of them
// that only carry a value they are handed.
var (
	devLaunchSetters = []string{
		"internal/clientapi/wire.go",
		"internal/leaddaemon/daemon_linux.go",
		"internal/leaddaemon/status_linux.go",
		"cmd/ataniqd/devlaunch_linux.go",
	}
	devLaunchCarriers = []string{
		"internal/leaddaemon/daemon_linux.go",
		"internal/leaddaemon/status_linux.go",
	}
)

func TestNoDevLaunchInRelease(t *testing.T) {
	t.Run("ReleaseBeginSetsNothing", func(t *testing.T) {
		if hostlayout.Mode != "release" {
			t.Fatalf("the build's mode is %q", hostlayout.Mode)
		}
		clock := leadunit.NewFakeClock(time.Date(2026, 1, 8, 0, 0, 0, 0, time.UTC))
		var log bytes.Buffer
		cfg := leaddaemon.Config{Clock: clock, Log: &log}
		st := activation.State{Status: activation.Valid, Verified: &activation.Verified{Digest: strings.Repeat("ab", 32)}}
		stop, err := devLaunchBegin(&cfg, st)
		if err != nil || stop == nil {
			t.Fatalf("devLaunchBegin: %v, stop nil %v", err, stop == nil)
		}
		if cfg.DevLaunch != nil {
			t.Errorf("the release build set %+v", cfg.DevLaunch)
		}
		if log.Len() != 0 {
			t.Errorf("the release build wrote %q", log.String())
		}
		// A sleeper would be counted before the clock moves; none is waiting.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if err := clock.BlockUntil(ctx, 1); err == nil || clock.Sleepers() != 0 {
			t.Errorf("a sleeper is waiting: %v, %d", err, clock.Sleepers())
		}
		clock.Advance(time.Hour)
		stop()
		stop()
		if log.Len() != 0 || cfg.DevLaunch != nil {
			t.Errorf("after stop: log %q, banner %+v", log.String(), cfg.DevLaunch)
		}
	})

	t.Run("OnlyTheDevFileSetsIt", func(t *testing.T) {
		root := os.DirFS(path.Join("..", ".."))
		bad, files := scanDevLaunchSetters(t, root)
		if files == 0 {
			t.Fatal("the scan read no file")
		}
		for _, b := range bad {
			t.Error(b)
		}
		first, err := fs.ReadFile(root, "cmd/ataniqd/devlaunch_linux.go")
		if err != nil {
			t.Fatal(err)
		}
		if line, _, _ := strings.Cut(string(first), "\n"); line != "//go:build linux && ataniq_devlaunch" {
			t.Errorf("devlaunch_linux.go starts with %q", line)
		}
		off, err := fs.ReadFile(root, "cmd/ataniqd/devlaunch_off_linux.go")
		if err != nil {
			t.Fatal(err)
		}
		if line, _, _ := strings.Cut(string(off), "\n"); line != "//go:build linux && !ataniq_devlaunch" {
			t.Errorf("devlaunch_off_linux.go starts with %q", line)
		}
	})

	t.Run("ScanCatchesASeededSetter", func(t *testing.T) {
		seeded := fstest.MapFS{
			"internal/other/x.go": {Data: []byte(`package other

import "ataniq/internal/clientapi"

func a(cfg *config) { cfg.DevLaunch = &clientapi.DevLaunch{} }
func b() config     { return config{DevLaunch: nil} }
func c() any        { return new(clientapi.DevLaunch) }
func d() any        { return clientapi.DevLaunch{Epoch: 1} }
`)},
			"internal/leaddaemon/status_linux.go": {Data: []byte(`package leaddaemon

func ok(h *handler) result  { return result{DevLaunch: h.devLaunch.Clone()} }
func ok2(h *handler) result { return result{DevLaunch: h.cfg.DevLaunch} }
func bad(r *result)         { r.DevLaunch = makeOne() }
func bad2() result          { return result{DevLaunch: makeOne()} }
`)},
			"cmd/ataniqd/devlaunch_off_linux.go": {Data: []byte(`//go:build linux && !ataniq_devlaunch

package main

func f(c *cfg) { _ = c.DevLaunch }
`)},
			"cmd/ataniqd/devlaunch_linux.go": {Data: []byte(`//go:build linux && ataniq_devlaunch

package main

func g(cfg *config) { cfg.DevLaunch = banner() }
`)},
			"third_party/x/y.go": {Data: []byte(`package y

func z(c *cfg) { c.DevLaunch = nil }
`)},
			"internal/other/y_test.go": {Data: []byte(`package other

func z(c *cfg) { c.DevLaunch = nil }
`)},
		}
		bad, files := scanDevLaunchSetters(t, seeded)
		if files != 4 {
			t.Errorf("the scan read %d files, want 4", files)
		}
		joined := strings.Join(bad, "\n")
		for _, want := range []string{
			"internal/other/x.go:5: an assignment to DevLaunch",
			"internal/other/x.go:6: a DevLaunch key",
			"internal/other/x.go:7: new of DevLaunch",
			"internal/other/x.go:8: a DevLaunch literal",
			"internal/leaddaemon/status_linux.go:5: an assignment to DevLaunch from something that is not a read or a Clone",
			"internal/leaddaemon/status_linux.go:6: a DevLaunch key from something that is not a read or a Clone",
			"cmd/ataniqd/devlaunch_off_linux.go:5: names DevLaunch",
		} {
			if !strings.Contains(joined, want) {
				t.Errorf("the scan did not report %q; it reported:\n%s", want, joined)
			}
		}
		for _, not := range []string{"status_linux.go:3", "status_linux.go:4", "cmd/ataniqd/devlaunch_linux.go", "third_party", "y_test.go"} {
			if strings.Contains(joined, not) {
				t.Errorf("the scan reported %q:\n%s", not, joined)
			}
		}
		if bad, files := scanDevLaunchSetters(t, fstest.MapFS{}); len(bad) != 0 || files != 0 {
			t.Errorf("an empty tree: %v, %d", bad, files)
		}
	})
}

// TestLeadHandoverIsUnknownUntagged holds that a build without the dev launch
// tag answers the command as any word that it does not know: with the usage,
// which does not name it, and no line on standard output.
func TestLeadHandoverIsUnknownUntagged(t *testing.T) {
	for _, args := range [][]string{{"no-such-command"}, {"lead-handover"}, {"lead-handover", "extra"}} {
		ta := newTestApp(t, nil)
		if code := ta.run(args); code != leaddaemon.ExitUsage || ta.out.Len() != 0 || ta.err.String() != usageText() {
			t.Errorf("%q: exit %d, printed %q, standard error %q", args, code, ta.out.String(), ta.err.String())
		}
	}
	if strings.Contains(usageText(), "handover") {
		t.Error("the usage names the command")
	}
}

// scanDevLaunchSetters reads every non-test Go file of the tree, whatever its
// build constraint, and returns what it found that builds or sets the banner
// outside the files that may, and the number of files it read. A file under
// testdata, third_party, vendor or a dot folder is skipped.
func scanDevLaunchSetters(t *testing.T, fsys fs.FS) (found []string, files int) {
	t.Helper()
	err := fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			base := d.Name()
			if name != "." && (base == "testdata" || base == "third_party" || base == "vendor" || strings.HasPrefix(base, ".")) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return err
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			return err
		}
		files++
		found = append(found, devLaunchFindings(fset, f, name)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found, files
}

// devLaunchFindings returns the findings of one file.
func devLaunchFindings(fset *token.FileSet, f *ast.File, name string) []string {
	in := func(list []string) bool {
		for _, n := range list {
			if n == name {
				return true
			}
		}
		return false
	}
	allowed, carrier := in(devLaunchSetters), in(devLaunchCarriers)
	inClientapi := strings.HasPrefix(name, "internal/clientapi/")
	at := func(n ast.Node) string { return name + ":" + strconv.Itoa(fset.Position(n.Pos()).Line) + ": " }
	isType := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			id, ok := x.X.(*ast.Ident)
			return ok && id.Name == "clientapi" && x.Sel.Name == "DevLaunch"
		case *ast.Ident:
			return inClientapi && x.Name == "DevLaunch"
		}
		return false
	}
	// A right side that only carries a value: a read of a DevLaunch field or a
	// call of Clone.
	carries := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			return x.Sel.Name == "DevLaunch"
		case *ast.CallExpr:
			sel, ok := x.Fun.(*ast.SelectorExpr)
			return ok && sel.Sel.Name == "Clone"
		}
		return false
	}
	var found []string
	if name == "cmd/ataniqd/devlaunch_off_linux.go" {
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "DevLaunch" {
				found = append(found, at(id)+"names DevLaunch")
			}
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "DevLaunch" {
				found = append(found, at(sel)+"names DevLaunch")
			}
			return true
		})
		return found
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.CompositeLit:
			if x.Type != nil && isType(x.Type) && !allowed {
				found = append(found, at(x)+"a DevLaunch literal")
			}
			// A map literal's key is a value, not a field: the build-tag test
			// helper names its dev launch build that way.
			if _, isMap := x.Type.(*ast.MapType); isMap {
				return true
			}
			for _, el := range x.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "DevLaunch" {
					switch {
					case !allowed:
						found = append(found, at(kv)+"a DevLaunch key")
					case carrier && !carries(kv.Value):
						found = append(found, at(kv)+"a DevLaunch key from something that is not a read or a Clone")
					}
				}
			}
		case *ast.CallExpr:
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "new" && len(x.Args) == 1 && isType(x.Args[0]) && !allowed {
				found = append(found, at(x)+"new of DevLaunch")
			}
		case *ast.AssignStmt:
			for i, l := range x.Lhs {
				sel, ok := l.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "DevLaunch" {
					continue
				}
				switch {
				case !allowed:
					found = append(found, at(x)+"an assignment to DevLaunch")
				case carrier && (len(x.Rhs) != len(x.Lhs) || !carries(x.Rhs[i])):
					found = append(found, at(x)+"an assignment to DevLaunch from something that is not a read or a Clone")
				}
			}
		}
		return true
	})
	return found
}
