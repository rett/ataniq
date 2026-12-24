package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const snapshotCodec = "ataniq/internal/terminalconsole/sessionpane/snapshotcodec"

// allowedOwn are the packages of this repository the command imports directly:
// the authenticated desk and view protocols, the control display, the
// peer-credential leaf, the grid codec, the renderer's snapshot decoder and its
// confinement, and the recording format, of which the broker reads only a
// segment's header. What the closure may hold is checked from tests/.
var allowedOwn = map[string]bool{
	"ataniq/internal/clientapi":                    true,
	"ataniq/internal/leadholder/wire":              true,
	"ataniq/internal/leadrecord":                   true,
	"ataniq/internal/terminalconsole/leadctl/desk": true,
	"ataniq/internal/viewwire":                     true,
	"ataniq/internal/sandboxfilter":                true,
	"ataniq/internal/peercred":                     true,
	"ataniq/internal/terminalconsole/deskgrid":     true,
	snapshotCodec:                                  true,
}

var allowedModules = map[string]bool{
	"golang.org/x/sys/unix":                  true,
	"github.com/charmbracelet/x/vt":          true,
	"github.com/charmbracelet/x/ansi/parser": true,
	"github.com/charmbracelet/x/ansi":        true,
	"github.com/charmbracelet/ultraviolet":   true,
}

// TestImportGuard reads the direct imports of the non-test files: of this
// repository only allowedOwn, and nothing that opens a network connection
// beyond the unix socket (net is needed for it; net/http and the like are not).
// Of other modules it takes the terminal emulator and its cell types (the
// renderer's) and x/sys.
func TestImportGuard(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	n := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		n++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			switch {
			case strings.HasPrefix(p, "ataniq/") && !allowedOwn[p]:
				t.Errorf("%s imports %s", name, p)
			case strings.HasPrefix(p, "net/"), p == "unsafe", p == "plugin", p == "C", p == "io/ioutil":
				t.Errorf("%s imports %s", name, p)
			case strings.Contains(strings.SplitN(p, "/", 2)[0], ".") && !allowedModules[p]:
				t.Errorf("%s imports %s", name, p)
			}
		}
	}
	if n < 5 {
		t.Fatalf("read %d files", n)
	}
}

// namesSnapshotDecode reports whether a file uses Decode or DecodeRecentRow of
// the snapshot codec, called or as a value, under whatever name it imports the
// package. A dot import counts as a use, since its names cannot be told apart
// here.
func namesSnapshotDecode(f *ast.File) bool {
	names := map[string]bool{}
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p != snapshotCodec {
			continue
		}
		switch {
		case imp.Name == nil:
			names["snapshotcodec"] = true
		case imp.Name.Name == ".":
			return true
		default:
			names[imp.Name.Name] = true
		}
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Decode" || sel.Sel.Name == "DecodeRecentRow") {
			if x, ok := sel.X.(*ast.Ident); ok && names[x.Name] {
				found = true
			}
		}
		return !found
	})
	return found
}

// A snapshot and a row of a history are a lead's bytes, so only the confined
// renderer decodes one. The broker may use the codec's limits.
func TestSnapshotDecodedOnlyInRenderer(t *testing.T) {
	for src, want := range map[string]bool{
		`import "` + snapshotCodec + `"; var _, _, _ = snapshotcodec.Decode(nil)`:           true,
		`import "` + snapshotCodec + `"; var decode = snapshotcodec.Decode`:                 true,
		`import codec "` + snapshotCodec + `"; var _, _, _ = codec.Decode(nil)`:             true,
		`import . "` + snapshotCodec + `"; var _, _, _ = Decode(nil)`:                       true,
		`import "` + snapshotCodec + `"; var _, _ = snapshotcodec.DecodeRecentRow(nil)`:     true,
		`import "` + snapshotCodec + `"; var decode = snapshotcodec.DecodeRecentRow`:        true,
		`import codec "` + snapshotCodec + `"; var _, _ = codec.DecodeRecentRow(nil)`:       true,
		`import . "` + snapshotCodec + `"; var _, _ = DecodeRecentRow(nil)`:                 true,
		`import "` + snapshotCodec + `"; const most = snapshotcodec.MaxRecentRowBytes`:      false,
		`import snapshotcodec "example.test/x"; var _ = snapshotcodec.DecodeRecentRow(nil)`: false,
		`import "` + snapshotCodec + `"; const most = snapshotcodec.MaxCols`:                false,
		`import snapshotcodec "example.test/x"; var _ = snapshotcodec.Decode(nil)`:          false,
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x; "+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := namesSnapshotDecode(f); got != want {
			t.Errorf("%s: %v, want %v", src, got, want)
		}
	}

	const renderer = "render_linux.go"
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	inRenderer := false
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		switch uses := namesSnapshotDecode(f); {
		case name == renderer:
			inRenderer = uses
		case uses:
			t.Errorf("%s decodes a snapshot; only %s may", name, renderer)
		}
	}
	if !inRenderer {
		t.Errorf("%s does not decode a snapshot: the check looks at the wrong name", renderer)
	}
}
