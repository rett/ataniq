package noaicheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// allKinds is every kind of a hit the check writes. A new kind must be added
// here and to the rows below: a kind nobody decided on is a finding (see
// TestAIFindingKinds), never a quiet pass at boot.
var allKinds = []string{
	KindBinary, KindTool, KindCredential, KindEnv, KindProcess, KindUnit,
	KindPort, KindPackage, KindNFT, KindUnreadable, KindPolicy,
	KindIncomplete, KindUnitLink, KindProxy,
}

// TestAIFindingKinds pins which hits are AI findings, the only ones that
// stop decisions at boot, before any waiver is read (Hit.Class). The direct
// AI tests (agent names, install and credential paths, AI key variables in
// profiles and units, running agent processes, forbidden packages) and the
// host's own allowlist findings are findings. So is every incomplete result,
// the check not finishing or not seeing a place, whoever owns the place and
// wherever it lies: only the owner's waiver turns one into a notice (see
// TestWaiverClassification). The one thing that is no finding is an installed
// package that is not in a filled packages.allow, a note.
func TestAIFindingKinds(t *testing.T) {
	for _, tc := range []struct {
		hit  Hit
		want Class
	}{
		{Hit{Kind: KindBinary, Path: "/usr/bin/agentx"}, ClassFinding},
		{Hit{Kind: KindTool, Path: "/usr/bin/npm"}, ClassFinding},
		{Hit{Kind: KindCredential, Path: "/home/x/.agentx"}, ClassFinding},
		{Hit{Kind: KindEnv, Path: "/etc/environment", Detail: "GEMINI_API_KEY"}, ClassFinding},
		{Hit{Kind: KindProcess, Path: "agentx"}, ClassFinding},
		{Hit{Kind: KindUnit, Path: "/etc/systemd/system/multi-user.target.wants/x.service"}, ClassFinding},
		{Hit{Kind: KindPort, Path: "tcp:0.0.0.0:8080"}, ClassFinding},
		{Hit{Kind: KindNFT, Path: "ruleset", Detail: DetailDigestDiffers}, ClassFinding},
		{Hit{Kind: KindProxy, Path: "x", Detail: DetailOutbound}, ClassFinding},
		{Hit{Kind: KindPackage, Path: "nodejs", Detail: DetailForbidden}, ClassFinding},

		// The check did not finish or could not see a place: a finding, in
		// a home, in /etc or under /usr/share alike.
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetBytes}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetTime}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetMemory}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetNesting}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/usr/local/deep", Detail: DetailDepth}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathInput, Detail: "nft-listing"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProc, Detail: "missing"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProcAccess, Detail: "3"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathProcIdentity, Detail: "1"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/home/x/.profile", Detail: "permission denied"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/usr/share/x/y", Detail: "permission denied"}, ClassFinding},
		{Hit{Kind: KindUnreadable, Path: "/etc/passwd", Detail: "missing"}, ClassFinding},
		{Hit{Kind: KindUnitLink, Path: "/etc/systemd/system/x", Detail: DetailLoop}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/x/.bashrc"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/home/x/.bashrc"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/systemd/system/x.service"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathEnvFile, Detail: "/etc/app/env"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPATH, Detail: "/etc/profile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/opt/rel/etc/caddy/Caddyfile"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathCaddyImport, Detail: "/tmp/site.caddy"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPackages, Detail: DetailMissing}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathPackages, Detail: DetailDB}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/var/lib/pacman/local/x-1", Detail: DetailNoName}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/usr/share/odd", Detail: DetailType}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/proc/net/tcp", Detail: DetailHeader}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/opt/rel/etc/x", Detail: DetailReleaseSymlink}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathNFT, Detail: DetailListingMissing}, ClassFinding},
		{Hit{Kind: KindPolicy, Path: FileUnitsAllow, Detail: DetailEmpty}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: PathWaivers, Detail: DetailMalformed}, ClassFinding},

		// The one note: an unlisted package.
		{Hit{Kind: KindPackage, Path: "ghostty", Detail: DetailNotAllowed}, ClassNote},

		// A kind or a name nobody classified is a finding: unknown inhibits.
		{Hit{Kind: "a-later-kind", Path: "x"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "a-later-name", Detail: "x"}, ClassFinding},
		{Hit{Kind: KindIncomplete, Path: "/x", Detail: "a-later-detail"}, ClassFinding},
	} {
		if got := tc.hit.Class(); got != tc.want {
			t.Errorf("%+v: class %q, want %q", tc.hit, got, tc.want)
		}
		if got := tc.hit.AIFinding(); got != (tc.want == ClassFinding) {
			t.Errorf("%+v: AIFinding %v", tc.hit, got)
		}
	}
}

// Hit.Waivable: only a hit about one file by a clean absolute path can be
// waived, with the kind word of the line and that file; the budget, a depth,
// an input, the processes, the package database, the firewall listing, a
// unit link, a policy, the waiver file and everything the check found never
// are.
func TestWaivable(t *testing.T) {
	for _, tc := range []struct {
		hit  Hit
		kind string
		file string
	}{
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/x/.bashrc"}, "env-source", "/home/x/.bashrc"},
		{Hit{Kind: KindIncomplete, Path: PathEnvSyntax, Detail: "/etc/profile.d/x.sh"}, "env-syntax", "/etc/profile.d/x.sh"},
		{Hit{Kind: KindIncomplete, Path: PathPATH, Detail: "/etc/profile"}, "path", "/etc/profile"},
		{Hit{Kind: KindIncomplete, Path: PathReleaseSyntax, Detail: "/opt/r/etc/caddy/Caddyfile"}, "release-syntax", "/opt/r/etc/caddy/Caddyfile"},
		{Hit{Kind: KindUnreadable, Path: "/usr/share/x/y", Detail: "permission denied"}, "unreadable", "/usr/share/x/y"},

		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetTime}, "", ""},
		// A file a unit or a Caddyfile requires that is not there: no file
		// was read, so no hash pins it.
		{Hit{Kind: KindIncomplete, Path: PathEnvFile, Detail: "/etc/app/env"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathCaddyImport, Detail: "/etc/caddy/x.caddy"}, "", ""},
		// An import chain stopped at its depth bound is never waivable.
		{Hit{Kind: KindIncomplete, Path: PathCaddyImportDepth, Detail: "/etc/c/7.caddy"}, "", ""},
		// An XDG_CONFIG_HOME the check could not use depends on other files
		// than the one that sets it: never waivable.
		{Hit{Kind: KindIncomplete, Path: PathEnvXDG, Detail: "/home/x/.bashrc"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: "/usr/local/deep", Detail: DetailDepth}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathInput, Detail: "nft-listing"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathProc, Detail: "missing"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathPackages, Detail: DetailMissing}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathNFT, Detail: DetailListingMissing}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathWaivers, Detail: "/x"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: "/x/y", Detail: DetailType}, "", ""},
		{Hit{Kind: KindUnitLink, Path: "/etc/systemd/system/x", Detail: DetailLoop}, "", ""},
		{Hit{Kind: KindPolicy, Path: FileUnitsAllow, Detail: DetailEmpty}, "", ""},
		{Hit{Kind: KindBinary, Path: "/usr/bin/agentx"}, "", ""},
		{Hit{Kind: KindEnv, Path: "/etc/environment", Detail: "GEMINI_API_KEY"}, "", ""},
		{Hit{Kind: "a-later-kind", Path: "/x"}, "", ""},
		// A subject that is not a clean absolute path.
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "x.service"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/../etc/profile"}, "", ""},
		{Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/"}, "", ""},
		{Hit{Kind: KindUnreadable, Path: "relative", Detail: "x"}, "", ""},
	} {
		reason, file, ok := tc.hit.Waivable()
		if ok != (tc.kind != "") || reason != tc.kind || file != tc.file {
			t.Errorf("%+v: Waivable = %q, %q, %v; want %q, %q", tc.hit, reason, file, ok, tc.kind, tc.file)
		}
	}
}

// Every kind is decided: kindIsFinding holds each of allKinds and nothing
// else, and a hit of any kind is a finding before a waiver is read (what is
// found, and what the check could not cover), whoever owns its place.
func TestEveryKindIsClassified(t *testing.T) {
	for _, k := range allKinds {
		if _, ok := kindIsFinding[k]; !ok {
			t.Errorf("kind %q is in no entry of kindIsFinding", k)
			continue
		}
		if !(Hit{Kind: k, Path: "/x", Detail: DetailForbidden}).AIFinding() {
			t.Errorf("a hit of kind %q is not a finding", k)
		}
	}
	for k := range kindIsFinding {
		if !slices.Contains(allKinds, k) {
			t.Errorf("kindIsFinding names %q, which allKinds lacks", k)
		}
	}
}

// Every incomplete hit the check writes is classified: the source's own
// calls that write one (c.hit(KindIncomplete, ...) and Hit{Kind:
// KindIncomplete ...}) are read, and the name of each, or, for a hit named
// by a path, its detail, must be in incompleteByName or incompleteByDetail,
// and each entry of those tables must be written by one of them. A hit that
// is written without a rule would be an AI finding (unknown inhibits), so a
// new incomplete hit is a decision, never a default.
func TestEveryIncompleteHitIsClassified(t *testing.T) {
	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	var parsed []*ast.File
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		parsed = append(parsed, f)
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.CONST {
				continue
			}
			for _, sp := range g.Specs {
				vs := sp.(*ast.ValueSpec)
				for i, id := range vs.Names {
					if i < len(vs.Values) {
						if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							v, _ := strconv.Unquote(lit.Value)
							consts[id.Name] = v
						}
					}
				}
			}
		}
	}
	// value is the string an expression stands for: a literal, or a
	// constant by its name.
	value := func(e ast.Expr) (string, bool) {
		switch x := e.(type) {
		case *ast.BasicLit:
			v, err := strconv.Unquote(x.Value)
			return v, err == nil
		case *ast.Ident:
			v, ok := consts[x.Name]
			return v, ok
		}
		return "", false
	}
	usedName, usedDetail := map[string]bool{}, map[string]bool{}
	check := func(pos token.Pos, path, detail ast.Expr) {
		at := fset.Position(pos)
		if p, ok := value(path); ok {
			usedName[p] = true
			if _, ok := incompleteByName[p]; !ok {
				t.Errorf("%s: incomplete hit named %q has no rule in incompleteByName", at, p)
			}
			return
		}
		if _, ok := path.(*ast.CallExpr); !ok {
			t.Errorf("%s: incomplete hit with a name that is neither a constant nor a path", at)
			return
		}
		d, ok := value(detail)
		if !ok {
			t.Errorf("%s: incomplete hit for a path with a detail that is not a constant", at)
			return
		}
		usedDetail[d] = true
		if _, ok := incompleteByDetail[d]; !ok {
			t.Errorf("%s: incomplete hit for a path with the detail %q has no rule in incompleteByDetail", at, d)
		}
	}
	sawCall := 0
	for _, f := range parsed {
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "hit" && len(x.Args) == 3 {
					if id, ok := x.Args[0].(*ast.Ident); ok && id.Name == "KindIncomplete" {
						sawCall++
						check(x.Pos(), x.Args[1], x.Args[2])
					}
				}
			case *ast.CompositeLit:
				if id, ok := x.Type.(*ast.Ident); ok && id.Name == "Hit" {
					var kind, path, detail ast.Expr
					for _, el := range x.Elts {
						kv, ok := el.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						switch kv.Key.(*ast.Ident).Name {
						case "Kind":
							kind = kv.Value
						case "Path":
							path = kv.Value
						case "Detail":
							detail = kv.Value
						}
					}
					if k, ok := kind.(*ast.Ident); ok && k.Name == "KindIncomplete" && path != nil {
						sawCall++
						check(x.Pos(), path, detail)
					}
				}
			}
			return true
		})
	}
	if sawCall < 20 {
		t.Errorf("found only %d places that write an incomplete hit: the scan no longer sees them", sawCall)
	}
	for name := range incompleteByName {
		if !usedName[name] {
			t.Errorf("incompleteByName has %q, which no incomplete hit is written with", name)
		}
	}
	for d := range incompleteByDetail {
		if !usedDetail[d] {
			t.Errorf("incompleteByDetail has %q, which no incomplete hit for a path is written with", d)
		}
	}
}

func TestReportExitStatus(t *testing.T) {
	ai := Hit{Kind: KindBinary, Path: "/usr/bin/agentx"}
	waivedHit := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/etc/profile"}
	unwaived := Hit{Kind: KindIncomplete, Path: PathEnvSource, Detail: "/home/x/.profile"}
	budget := Hit{Kind: KindIncomplete, Path: PathBudget, Detail: budgetEntries}
	unlisted := Hit{Kind: KindPackage, Path: "ghostty", Detail: DetailNotAllowed}
	classes := map[Hit]Class{waivedHit: ClassNotice}
	for _, tc := range []struct {
		name string
		hits []Hit
		want int
	}{
		{"no hit", nil, ExitClean},
		{"an AI finding", []Hit{ai}, ExitAIFinding},
		{"only a waived incomplete result", []Hit{waivedHit}, ExitNoticeOnly},
		{"only an unlisted package", []Hit{unlisted}, ExitNoticeOnly},
		{"a notice and a note", []Hit{waivedHit, unlisted}, ExitNoticeOnly},
		{"a notice and an AI finding", []Hit{waivedHit, ai}, ExitAIFinding},
		{"an AI finding first", []Hit{ai, waivedHit}, ExitAIFinding},
		{"the budget spent", []Hit{budget}, ExitAIFinding},
		{"an incomplete result nobody waived", []Hit{unwaived}, ExitAIFinding},
		{"an unwaived one with notices", []Hit{waivedHit, unlisted, unwaived}, ExitAIFinding},
	} {
		r := Report{Hits: tc.hits, classes: classes}
		if got := r.ExitStatus(); got != tc.want {
			t.Errorf("%s: exit status %d, want %d", tc.name, got, tc.want)
		}
	}
	r := Report{Hits: []Hit{waivedHit, ai, unlisted, budget, unwaived}, classes: classes}
	if got := r.AIFindings(); !slices.Equal(got, []Hit{ai, budget, unwaived}) {
		t.Errorf("AIFindings %v", got)
	}
}
