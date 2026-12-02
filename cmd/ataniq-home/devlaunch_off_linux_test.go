//go:build linux && !ataniq_devlaunch

package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/activation"
)

// showSHA256 is the sha256 of the release golden's file bytes at epoch 7, made
// outside Go once:
//
//	sed 's/"activation_epoch":"3"/"activation_epoch":"7"/' \
//	  internal/activation/testdata/record.json | sha256sum
const showSHA256 = "5e7a4345f4696c4b0c59cf93f8783ceed20cd4e49990c42a60bc2da96a11e148"

// showRecord is the golden record of the activation package's tests
// (internal/activation/testdata/record.json) at epoch 7. Every value is made
// up.
func showRecord() activation.Record {
	home := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	return activation.Record{
		Format: activation.Format, Schema: activation.Schema, ActivationEpoch: 7,
		Instance: activation.Instance{Authority: home, Incarnation: "00112233445566778899aabbccddeeff"},
		Home: activation.Home{KeyID: "SHA256:Gig69XssBGeWwssq4cXMcw03lGsz1rR/jTREy0EAMoE", LedgerID: "ffeeddccbbaa99887766554433221100",
			Store: "home-store", Incarnation: "0f1e2d3c4b5a69788796a5b4c3d2e1f0"},
		Witness: activation.Witness{Slot: activation.Slot{Witness: "witness-one", Authority: "authority-one", Store: "witness-store"},
			SlotEpoch: 2, PublicKeySHA256: "be70f5706593ee27530294e87963165ee8aa2decd672374a5ad8605782d914af"},
		Scope: []activation.Scope{{Home: home, Project: "alpha"}, {Home: home, Project: "beta"},
			{Home: "89abcdef0123456789abcdef0123456789abcdef0123456789abcdef01234567", Project: "gamma"}},
		Phase: 1,
		Builds: activation.Builds{Release: "0.1.0-test",
			Ataniqd:  "984421547a2b06c04c757ac150fb723f931096ddbe3a7ea571fd1b5f0045918a",
			Holder:   "5f3fb2cd9db7480736902d994d0015a43c4b8ef29b21ef58ee98accd41af93b4",
			Launcher: "61e611a4cbcd1bcb328271cbad599f8495d476c57373c0eca085903a411041dd",
			Probe:    "95b3f8e73e598caa8b4cef7fc5d65c4ee2009f25bb2f19fb1f3adc298fef1737",
			Hook:     "48798a4fa2aa8033d4da1512a1108210bf033261179240ec06050b73e44ef20f",
			Home:     "28130f454a043594d39b7a0594fcd43fd007921d450924a702dab0a4ed5023af"},
		ProfileDigests: []string{"0e6e83df5f191b313dc936769201cd3b4d1f3910717e811acfe11a7557a7488f",
			"a2fc13f22f663db0857cb487de5a0b2040c6aef5be0d776d5890ef4ae81639c9"},
		ReportDigest: "c39cb890e7d2885211b24ffa9d0cc193f36c74affc92ab1f9ed9434b97f2a6d6",
		Providers:    []activation.Provider{{Pack: "pack-a", Build: "build-1"}, {Pack: "pack-b", Build: "build-2"}},
		SignedAt:     "2026-01-02T03:04:05Z",
	}
}

func TestNoDevChecksInRelease(t *testing.T) {
	t.Run("NoStartLine", func(t *testing.T) {
		var out, diag bytes.Buffer
		if code := entry(t.TempDir(), []string{"help"}, &out, &diag, 1000); code != 0 || out.String() != usage+"\n" || diag.Len() != 0 {
			t.Fatalf("exit %d, out %q, diag %q", code, &out, &diag)
		}
		missing := filepath.Join(t.TempDir(), "absent", "root")
		for _, args := range [][]string{nil, {"help"}, {"--help"}, {"pins", "--config", "x"}, {"serve", "--managed", "--config", "x"}} {
			diag.Reset()
			if err := devStart(missing, args, &diag); err != nil || diag.Len() != 0 {
				t.Fatalf("%v: %v, %q", args, err, &diag)
			}
		}
	})
	t.Run("NoKeyCheck", func(t *testing.T) {
		if devKeyCheck("/") != nil || devKeyCheck(t.TempDir()) != nil {
			t.Error("a release build has a key check")
		}
		if productionEnv().checkKeys != nil {
			t.Error("the production environment has a key check")
		}
		configPath, _ := fixture(t)
		call(t, configPath, "identity-init")
		wantCode, wantOut, wantDiag := invoke(configPath, "pins", 1000)
		var out, diag bytes.Buffer
		if code := entry(t.TempDir(), []string{"pins", "--config", configPath}, &out, &diag, 1000); code != wantCode || out.String() != wantOut || diag.String() != wantDiag || diag.Len() != 0 {
			t.Fatalf("entry: exit %d, out %q, diag %q; run: exit %d, out %q, diag %q", code, &out, &diag, wantCode, wantOut, wantDiag)
		}
	})
	t.Run("OffFileReadsNothing", func(t *testing.T) {
		file, err := parser.ParseFile(token.NewFileSet(), "devlaunch_off_linux.go", nil, 0)
		must(t, err)
		funcs := map[string]bool{}
		for _, d := range file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				funcs[fn.Name.Name] = true
				if len(fn.Body.List) != 1 {
					t.Errorf("%s has %d statements, want the one return", fn.Name.Name, len(fn.Body.List))
					continue
				}
				ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					t.Errorf("%s: not a single return of one value", fn.Name.Name)
				} else if id, ok := ret.Results[0].(*ast.Ident); !ok || id.Name != "nil" {
					t.Errorf("%s: does not return nil", fn.Name.Name)
				}
			}
		}
		for _, want := range []string{"devStart", "devKeyCheck"} {
			if !funcs[want] {
				t.Errorf("the off file lacks %s", want)
			}
		}
		for node := range ast.Preorder(file) {
			switch n := node.(type) {
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && (x.Name == "hostlayout" || x.Name == "os") {
					t.Errorf("the off file names %s.%s", x.Name, n.Sel.Name)
				}
			case *ast.BasicLit:
				if n.Kind != token.STRING {
					continue
				}
				if v, err := strconv.Unquote(n.Value); err == nil && strings.HasPrefix(v, "/proc") {
					t.Errorf("the off file names %s", v)
				}
			}
		}
		for _, imp := range file.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p != "io" {
				t.Errorf("the off file imports %s", p)
			}
		}
	})
}
