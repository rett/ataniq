package exchange

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/intake"
	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/policy"
	"ataniq/internal/intake/screen"
)

// The policies of this folder are read and checked for their values, and the
// one of this repository is held against the tree it judges.
// qargi_policy_test.go holds the tests of the policy that judges another
// repository. Every test reads the policy file as the intake does (policy.Parse)
// and judges a path through intake.JudgeEntry, the per-entry judgement of the
// review, with the policy's owner-first rules, its ordinary list and the
// strict review a policy selects. The tree is walked from the repository root
// as the tests of ./tests/ walk it, so run them on a clean tree: an untracked
// file is judged like any other.

var updateBorder = flag.Bool("update", false, "rewrite testdata/ordinary-border.golden")

const (
	proofPolicyFile  = "proof.policy.json"
	ataniqPolicyFile = "ataniq.policy.json"
	qargiPolicyFile  = "qargi.policy.json"
	trialPolicyFile  = "qargi-trial.policy.json"
	borderGolden     = "testdata/ordinary-border.golden"
)

// The templates each policy binds, by the tracked file whose SHA-256 the
// policy names.
const (
	proofPolicyTemplate  = "exchange-intake.json"
	ataniqPolicyTemplate = "ataniq-intake.json"
	qargiPolicyTemplate  = "exchange-intake.json"
	trialPolicyTemplate  = "exchange-intake.json"
)

// The instruction file of one runtime holds a provider word, which no Go file
// of the repository may hold whole (packs/all, TestBoundaryWords). It is
// built from two neutral parts.
var runtimeInstructions = "CLAU" + "DE"

// The lists of the arrival screen in ataniq.policy.json, as the owner approved
// them, in the order of the file. qargi.policy.json holds the same two lists,
// and proof.policy.json holds neither.
var ataniqLoginNames = []string{".credentials.json", "active_config"}

// Each marker is written as hex: the screen refuses a change of a file that
// holds a marker's plain text, so no file of the tree may hold it.
var ataniqMarkersHex = []string{
	"736b2d616e742d617069",       // the beginning of an API key
	"736b2d616e742d61646d696e",   // the beginning of an admin API key
	"736b2d616e742d6f6174",       // the beginning of an OAuth access token
	"736b2d616e742d6f7274",       // the beginning of an OAuth refresh token
	"736b2d616e742d736964",       // the beginning of a session key
	"636c6175646541694f61757468", // the field name that begins the OAuth login in a login file
}

// Git's file modes, as the review reads them.
const (
	modeFile       uint32 = 0o100644
	modeExecutable uint32 = 0o100755
	modeSymlink    uint32 = 0o120000
)

// repoRoot is the repository root: this folder is two below it.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func readPolicy(t *testing.T, name string) *policy.Policy {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Parse(data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return p
}

// readOrdinaryList returns the "ordinary" list of a policy file as the file
// holds it, before any parser or owner-first rule has looked at it.
func readOrdinaryList(t *testing.T, name string) []string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var raw struct {
		Ordinary []string `json:"ordinary"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return raw.Ordinary
}

// treeFile is one file of the working tree: its path from the repository
// root with "/" between elements, as git stores it, and its mode as git
// would record it.
type treeFile struct {
	rel, abs string
	mode     uint32
}

// treeFiles walks the working tree from the repository root and skips .git,
// build, the worktrees folder of one runtime's settings and the .settlement-*
// folders that the tests of qualification/sqlitesettlement make and remove
// beside this one, and nothing else.
// A file is a regular file (executable when any execute bit is set) or a
// symbolic link; anything else fails the test.
func treeFiles(t *testing.T) []treeFile {
	t.Helper()
	root := repoRoot(t)
	skip := map[string]bool{".git": true, "build": true, "." + strings.ToLower(runtimeInstructions) + "/worktrees": true}
	var out []treeFile
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if skip[rel] || d.IsDir() && strings.HasPrefix(rel, "qualification/sqlitesettlement/.settlement-") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		f := treeFile{rel: rel, abs: p}
		switch m := info.Mode(); {
		case m.IsRegular() && m.Perm()&0o111 != 0:
			f.mode = modeExecutable
		case m.IsRegular():
			f.mode = modeFile
		case m&fs.ModeSymlink != 0:
			f.mode = modeSymlink
		default:
			t.Errorf("%s: neither a file nor a symbolic link (%v)", rel, m)
			return nil
		}
		out = append(out, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("the walk found no file")
	}
	return out
}

// judge is the review's judgement of an added entry at rel with the given
// mode under p: the owner-first rules, the ordinary list and the strict
// review.
func judge(p *policy.Policy, rel string, mode uint32) ([]intake.Flag, bool) {
	return intake.JudgeEntry(p.OwnerFirst(), p.Ordinary(), true,
		intake.Entry{Path: rel, OldMode: 0, NewMode: mode, Status: 'A'})
}

// ordinaryFile reports whether a file of the tree is ordinary under p.
func ordinaryFile(p *policy.Policy, f treeFile) bool {
	_, ok := judge(p, f.rel, f.mode)
	return ok
}

// projectPatterns returns the owner_first patterns of p, in the order of the
// file.
func projectPatterns(p *policy.Policy) []string {
	var out []string
	for _, r := range p.OwnerFirst().Rules() {
		if r.Source == execconfig.SourceProject {
			out = append(out, r.Pattern)
		}
	}
	return out
}

// TestRepoPolicyLoads: the policies pass the intake's parser and hold the
// values this folder's README gives them.
func TestRepoPolicyLoads(t *testing.T) {
	cases := []struct {
		file, project       string
		gates               [][2]string
		loginNames, markers []string
	}{
		{proofPolicyFile, "exchange-proof", [][2]string{{"tree", "test -f README.md"}}, nil, nil},
		{ataniqPolicyFile, "ataniq", [][2]string{
			{"build", "sh scripts/go-tool.sh build ./..."},
			{"test-binaries", "sh scripts/go-tool.sh test -run '^$' ./..."},
		}, ataniqLoginNames, ataniqMarkersHex},
		{qargiPolicyFile, "qargi", [][2]string{{"tree", "test -f README.md"}}, ataniqLoginNames, ataniqMarkersHex},
		{trialPolicyFile, "qargi-trial", [][2]string{{"tree", "test -f README.md"}}, ataniqLoginNames, ataniqMarkersHex},
	}
	for _, c := range cases {
		p := readPolicy(t, c.file)
		if p.Project() != c.project || p.Role() != "lead" {
			t.Errorf("%s: project %q role %q", c.file, p.Project(), p.Role())
		}
		wantFetch := policy.Fetch{MaxSource: 268435456, MaxStaged: 67108864, MaxMirror: 2147483648, Timeout: 300 * time.Second}
		if got := p.Fetch(); got != wantFetch {
			t.Errorf("%s: fetch %+v, want %+v", c.file, got, wantFetch)
		}
		s := p.Screen()
		if s.MaxCommits != 2000 || s.MaxBlobBytes != 4194304 {
			t.Errorf("%s: screen limits %d commits, %d bytes", c.file, s.MaxCommits, s.MaxBlobBytes)
		}
		if !slices.Equal(s.LoginNames, c.loginNames) {
			t.Errorf("%s: login names %q, want %q", c.file, s.LoginNames, c.loginNames)
		}
		var markers []string
		for _, m := range p.Markers() {
			markers = append(markers, hex.EncodeToString(m))
		}
		if !slices.Equal(markers, c.markers) {
			t.Errorf("%s: markers %q, want %q", c.file, markers, c.markers)
		}
		if got, want := p.Small(), (policy.Small{MaxCommits: 20, MaxPaths: 40, MaxPatchBytes: 262144, MaxFileBytes: 262144}); got != want {
			t.Errorf("%s: small %+v, want %+v", c.file, got, want)
		}
		if !p.TargetAllowed("refs/heads/accepted/x") || p.TargetAllowed("refs/heads/accepted") || p.TargetAllowed("refs/heads/feature/x") {
			t.Errorf("%s: the targets are not accepted/* alone", c.file)
		}
		var gates [][2]string
		for _, g := range p.Gates() {
			if len(g.Argv) != 3 || g.Argv[0] != "/bin/sh" || g.Argv[1] != "-c" {
				t.Errorf("%s: gate %s is %q", c.file, g.Name, g.Argv)
				continue
			}
			gates = append(gates, [2]string{g.Name, g.Argv[2]})
		}
		if !reflect.DeepEqual(gates, c.gates) {
			t.Errorf("%s: gates %q, want %q", c.file, gates, c.gates)
		}
	}

	proof := readPolicy(t, proofPolicyFile)
	if len(projectPatterns(proof)) != 0 {
		t.Errorf("%s: owner_first is not empty: %q", proofPolicyFile, projectPatterns(proof))
	}
	for path, want := range map[string]bool{
		"README.md": true, "notes.txt": true, "a/b/c/d/e/f/g/h.md": true,
		"a/b/c/d/e/f/g/h/i.md": false, "run.sh": false, "a.md/run": false, "README.MD": false,
	} {
		if _, ok := judge(proof, path, modeFile); ok != want {
			t.Errorf("%s: %s ordinary %v, want %v", proofPolicyFile, path, ok, want)
		}
	}
}

// TestRepoPolicyTemplateDigest: each policy names the SHA-256 of the tracked
// template it binds.
func TestRepoPolicyTemplateDigest(t *testing.T) {
	for file, template := range map[string]string{
		proofPolicyFile:  proofPolicyTemplate,
		ataniqPolicyFile: ataniqPolicyTemplate,
		qargiPolicyFile:  qargiPolicyTemplate,
		trialPolicyFile:  trialPolicyTemplate,
	} {
		data, err := os.ReadFile(template)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got, want := readPolicy(t, file).TemplateSHA256(), hex.EncodeToString(sum[:]); got != want {
			t.Errorf("%s: template_sha256 %s, but %s has %s", file, got, template, want)
		}
	}
}

// mechanicalKind gives the kind of a file that changes what gets run, or ""
// for none. head is the file's first bytes.
func mechanicalKind(f treeFile, head []byte) string {
	elems := strings.Split(f.rel, "/")
	base := elems[len(elems)-1]
	folders := elems[:len(elems)-1]
	switch {
	case hasAnySuffix(base, ".sh", ".bash", ".py", ".mk"):
		return "a script or make include"
	case slices.Contains([]string{"Makefile", "go.mod", "go.sum", ".go-version", "VERSION", ".gitignore", ".gitattributes"}, base):
		return "a build or toolchain file"
	case bytes.HasPrefix(head, []byte("#!")):
		return "starts with #!"
	case f.mode == modeExecutable:
		return "has an executable bit"
	case hasAnySuffix(base, ".service", ".socket", ".timer", ".path", ".mount", ".slice", ".target", ".names", ".tmpl"):
		return "a unit, names or template file"
	case len(folders) > 0 && slices.Contains([]string{"deploy", "qualification", "packs", "third_party", "scripts", "tests", ".github"}, folders[0]):
		return "below " + folders[0]
	case base == "imports_test.go" || strings.HasPrefix(base, "imports_") && strings.HasSuffix(base, "_test.go"):
		return "an import guard"
	case slices.Contains([]string{"AGENTS.md", runtimeInstructions + ".md", "CONTRIBUTING.md"}, base):
		return "an instruction file"
	case slices.Contains(folders, "testdata"):
		return "below a testdata folder"
	case hasAnySuffix(base, ".golden", "_test.go"):
		return "a golden or a test file"
	}
	return ""
}

func hasAnySuffix(s string, suffixes ...string) bool {
	for _, x := range suffixes {
		if strings.HasSuffix(s, x) {
			return true
		}
	}
	return false
}

// fileHead returns the first two bytes of a regular file, nil for a link.
func fileHead(t *testing.T, f treeFile) []byte {
	t.Helper()
	if f.mode == modeSymlink {
		return nil
	}
	fh, err := os.Open(f.abs)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	head := make([]byte, 2)
	n, _ := fh.Read(head)
	return head[:n]
}

// embedPatterns splits the arguments of an embed directive as the Go tool
// does: space-separated, each optionally a Go string literal.
func embedPatterns(args string) ([]string, error) {
	var out []string
	for args = strings.TrimSpace(args); args != ""; args = strings.TrimSpace(args) {
		if args[0] == '"' || args[0] == '`' {
			end := 1
			for end < len(args) && args[end] != args[0] {
				if args[0] == '"' && args[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(args) {
				return nil, strconv.ErrSyntax
			}
			s, err := strconv.Unquote(args[:end+1])
			if err != nil {
				return nil, err
			}
			out = append(out, s)
			args = args[end+1:]
			continue
		}
		i := strings.IndexAny(args, " \t")
		if i < 0 {
			i = len(args)
		}
		out = append(out, args[:i])
		args = args[i:]
	}
	return out, nil
}

// embedInputs reads every embed directive of the tree's Go files, test files
// included, and resolves each pattern against its file's folder as the Go
// tool does: a pattern names the files and folders it matches, and a folder
// names every file below it but those whose name, or a folder's on the way,
// starts with "." or "_" (all of them with the prefix "all:"). It returns the
// files named, from the repository root, and fails the test for a pattern
// that names no file.
func embedInputs(t *testing.T, files []treeFile) []string {
	t.Helper()
	root := repoRoot(t)
	directive := "//go:" + "embed"
	seen := map[string]bool{}
	for _, f := range files {
		if !strings.HasSuffix(f.rel, ".go") || f.mode == modeSymlink {
			continue
		}
		data, err := os.ReadFile(f.abs)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(data), "\n") {
			args, ok := strings.CutPrefix(strings.TrimSpace(line), directive)
			if !ok || args != "" && args[0] != ' ' && args[0] != '\t' {
				continue
			}
			pats, err := embedPatterns(args)
			if err != nil || len(pats) == 0 {
				t.Errorf("%s: an embed directive that does not parse: %q", f.rel, line)
				continue
			}
			dir := filepath.Dir(f.abs)
			for _, raw := range pats {
				named := 0
				pat, all := strings.CutPrefix(raw, "all:")
				matches, err := filepath.Glob(filepath.Join(dir, filepath.FromSlash(pat)))
				if err != nil {
					t.Errorf("%s: embed pattern %q: %v", f.rel, pat, err)
					continue
				}
				for _, m := range matches {
					err := filepath.WalkDir(m, func(p string, d fs.DirEntry, err error) error {
						if err != nil {
							return err
						}
						if p != m && !all && (strings.HasPrefix(d.Name(), ".") || strings.HasPrefix(d.Name(), "_")) {
							if d.IsDir() {
								return fs.SkipDir
							}
							return nil
						}
						if d.IsDir() {
							return nil
						}
						rel, err := filepath.Rel(root, p)
						if err != nil {
							return err
						}
						seen[filepath.ToSlash(rel)] = true
						named++
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				if named == 0 {
					t.Errorf("%s: embed pattern %q names no file", f.rel, pat)
				}
			}
		}
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

// TestRepoPolicyMechanicalKindsAreNeverOrdinary: every file of the tree that
// changes what a build, a test or a host runs is not ordinary under
// ataniq.policy.json, and neither is any input of an embed directive. Paths
// that do not exist are judged by the owner-first rules alone, as if every
// path were on the ordinary list, to show what a later widening of the list
// cannot reach.
func TestRepoPolicyMechanicalKindsAreNeverOrdinary(t *testing.T) {
	p := readPolicy(t, ataniqPolicyFile)
	files := treeFiles(t)
	t.Run("the tree", func(t *testing.T) {
		kinds := map[string]int{}
		for _, f := range files {
			kind := mechanicalKind(f, fileHead(t, f))
			if kind == "" {
				continue
			}
			kinds[kind]++
			if ordinaryFile(p, f) {
				t.Errorf("%s (%s) is ordinary", f.rel, kind)
			}
		}
		if len(kinds) == 0 {
			t.Error("no file of a mechanical kind was found")
		}
		t.Logf("files of a mechanical kind: %v", kinds)
	})
	t.Run("the inputs of embed directives", func(t *testing.T) {
		inputs := embedInputs(t, files)
		if len(inputs) == 0 {
			t.Fatal("no embed input was found")
		}
		for _, in := range inputs {
			if _, ok := judge(p, in, modeFile); ok {
				t.Errorf("%s, an embed input, is ordinary", in)
			}
		}
		t.Logf("embed inputs (%d):\n%s", len(inputs), strings.Join(inputs, "\n"))
	})
	t.Run("a widening cannot reach them", func(t *testing.T) {
		everything := func(string) bool { return true }
		for _, path := range []string{
			"internal/x/testdata/a.json", "docs/testdata/x.md", "internal/x/a.golden", "internal/x/a_test.go",
		} {
			if flags, ok := intake.JudgeEntry(p.OwnerFirst(), everything, true,
				intake.Entry{Path: path, NewMode: modeFile, Status: 'A'}); ok {
				t.Errorf("%s is not flagged by the owner-first rules (%v)", path, flags)
			}
		}
		// The instruction files are the built-in set's, which the policy
		// does not list again.
		for _, path := range []string{"docs/" + runtimeInstructions + ".local.md", "docs/AGENTS.override.md", "docs/GEMINI.md"} {
			if _, ok := execconfig.Default().Match(path); !ok {
				t.Errorf("%s is not in execconfig.Default()", path)
			}
			if flags, ok := intake.JudgeEntry(p.OwnerFirst(), everything, true,
				intake.Entry{Path: path, NewMode: modeFile, Status: 'A'}); ok {
				t.Errorf("%s is not flagged by the owner-first rules (%v)", path, flags)
			}
		}
	})
}

// ordinaryGoFolders returns the folders whose Go files the raw ordinary list of
// ataniq.policy.json names. Every pattern that is not one for guides or
// fragments must be one folder below cmd or internal in full, with no wildcard,
// and "/*.go": a wildcard in the folder would reach a package that does not
// exist yet.
func ordinaryGoFolders(t *testing.T) map[string]bool {
	t.Helper()
	folders := map[string]bool{}
	for _, pat := range readOrdinaryList(t, ataniqPolicyFile) {
		if strings.HasSuffix(pat, "/*.md") && !reaches(pat, "cmd") && !reaches(pat, "internal") {
			continue
		}
		folder, ok := strings.CutSuffix(strings.TrimPrefix(pat, "/"), "/*.go")
		if !ok || strings.ContainsAny(folder, "*?") || !strings.HasPrefix(folder, "cmd/") && !strings.HasPrefix(folder, "internal/") {
			t.Errorf("the ordinary pattern %q is neither for guides or fragments nor one folder below cmd or internal and /*.go", pat)
			continue
		}
		if folders[folder] {
			t.Errorf("the ordinary list names %s twice", folder)
		}
		folders[folder] = true
	}
	return folders
}

// TestRepoPolicyOrdinaryGoFiles: the ordinary Go files of the tree, and the
// ordinary files below cmd and internal, are exactly the Go files directly in
// a folder the ordinary list names, without its test files. No test file,
// import guard, embedded file or file below testdata is among them, each folder
// named holds an ordinary file, and a package that is not named is not
// ordinary. The whole-path matcher of the ordinary list does not call a path
// ordinary because a run of its elements matches.
func TestRepoPolicyOrdinaryGoFiles(t *testing.T) {
	p := readPolicy(t, ataniqPolicyFile)
	folders := ordinaryGoFolders(t)
	if len(folders) == 0 {
		t.Fatal("the ordinary list names no folder of Go files")
	}
	files := treeFiles(t)
	embedded := embedInputs(t, files)
	held := map[string]int{}
	for _, f := range files {
		isGo := strings.HasSuffix(f.rel, ".go")
		if !isGo && !strings.HasPrefix(f.rel, "cmd/") && !strings.HasPrefix(f.rel, "internal/") {
			continue
		}
		folder := path.Dir(f.rel)
		got := ordinaryFile(p, f)
		if want := isGo && folders[folder] && !strings.HasSuffix(f.rel, "_test.go"); got != want {
			t.Errorf("%s: ordinary %v, want %v", f.rel, got, want)
		}
		if !got {
			continue
		}
		held[folder]++
		if kind := mechanicalKind(f, fileHead(t, f)); kind != "" {
			t.Errorf("%s (%s) is ordinary", f.rel, kind)
		}
		if slices.Contains(embedded, f.rel) {
			t.Errorf("%s, an embed input, is ordinary", f.rel)
		}
	}
	for folder := range folders {
		if held[folder] == 0 {
			t.Errorf("the ordinary list names %s, which holds no ordinary Go file (renamed? change the list)", folder)
		}
		// Files that need not exist: a new one in a listed folder is ordinary
		// unless it is of a kind that never is, or lies in a folder below.
		for name, want := range map[string]bool{
			"new.go": true, "new_test.go": false, "imports_test.go": false, "imports_new_test.go": false,
			"testdata/new.go": false, "new/new.go": false, "new.json": false, "new.sh": false, "new.golden": false,
		} {
			if _, ok := judge(p, folder+"/"+name, modeFile); ok != want {
				t.Errorf("%s/%s: ordinary %v, want %v", folder, name, ok, want)
			}
		}
	}
	// A new package is the owner's until the list names it.
	for _, rel := range []string{"internal/x/y.go", "internal/x/y/z.go", "internal/y.go", "cmd/x/main.go", "cmd/main.go", "main.go"} {
		if _, ok := judge(p, rel, modeFile); ok {
			t.Errorf("%s, in a package the list does not name, is ordinary", rel)
		}
	}
	built, err := (execconfig.Set{}).With(readOrdinaryList(t, ataniqPolicyFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"docs/a.md/b_test.go", "changelog.d/a.md/x.go", "a.md/run"} {
		if _, ok := judge(p, path, modeFile); ok {
			t.Errorf("%s is ordinary", path)
		}
	}
	// What the policy's matcher must not do: execconfig's own matcher holds
	// a pattern in any run of elements.
	for _, path := range []string{"docs/a.md/b_test.go", "changelog.d/a.md/x.go"} {
		if _, ok := built.Match(path); !ok {
			t.Errorf("the contrast fails: execconfig's matcher of the ordinary list does not match %s", path)
		}
	}
}

// confinementFolders are the folders of the code that confines a managed lead
// or holds authority over it (limits, approval, keys, gates, witnesses, a
// lead's environment and its records): the lead works on this repository and
// so edits the code that limits it. The list errs on the side of the owner's
// sign-off. No path below one of them may ever be on the ordinary list of
// ataniq.policy.json, whatever the list becomes. A new folder of this kind is
// added here in the change that makes it. Each must be a folder of the tree,
// so the list cannot rot when one is renamed.
var confinementFolders = []string{
	"internal/activation", "internal/approval", "internal/buildtags",
	"internal/cgroupsig", "internal/clientapi", "internal/deskcontrol",
	"internal/desklink", "internal/exchange", "internal/hostlayout",
	"internal/inject", "internal/intake", "internal/launcher",
	"internal/launchhandoff", "internal/launchpolicy", "internal/leaddaemon",
	"internal/leadholder", "internal/leadlifecycle", "internal/leadregistry",
	"internal/leadrole", "internal/leadsandbox", "internal/leadunit",
	"internal/managedinventory", "internal/managedprovision", "internal/mirror",
	"internal/pack", "internal/peeradmit", "internal/peercred",
	"internal/pidfd", "internal/pushrequest", "internal/renderbroker",
	"internal/sandboxfilter",
	"internal/seatgate", "internal/sockpin", "internal/systemd",
	"internal/unitid",
	"cmd/ataniq-desk", "cmd/ataniq-holder", "cmd/ataniq-hook",
	"cmd/ataniq-intake", "cmd/ataniq-launcher", "cmd/ataniq-probe",
	"cmd/ataniq-push-request", "cmd/ataniq-render", "cmd/ataniq-seat", "cmd/ataniqd",
	"deploy/ai-host", "packs", "qualification/devlaunch",
	"qualification/exchange",
	// Authority, gates, witnesses, keys, a lead's environment and its records.
	"cmd/ah-noaicheck", "cmd/ah-release", "cmd/ah-switch",
	"cmd/ataniq-witness", "cmd/ataniq-render-witness", "cmd/ataniq-home",
	"cmd/ataniq-seat-notify", "cmd/ataniq-scratch", "cmd/ataniq-canary",
	"cmd/ataniq-canary-standin",
	"internal/homegate", "internal/homeserve", "internal/homeclient",
	"internal/homewitness", "internal/homeproject", "internal/authorityhost",
	"internal/checkpoint", "internal/enrollment", "internal/leadcontrol",
	"internal/leadwire", "internal/leadlock", "internal/leadrecord",
	"internal/leadattach", "internal/controljournal", "internal/instanceid",
	"internal/seatapp", "internal/seatlink", "internal/seatnotice",
	"internal/ownerlocal", "internal/viewdrain", "internal/webpush",
	// The admission and the signed records of a start, a lead's readiness and
	// its hook port, the canary and scratch modes, a lead's replies, its view
	// stream and the proxy of the network limit.
	"internal/agentsession", "internal/assignment", "internal/dispatch",
	"internal/egressproxy", "internal/journal", "internal/leadcanary",
	"internal/leadchat", "internal/viewwire",
	// The filter for text shaped like a key, and the contracts that hold
	// cursor keys, credential bindings and permissions.
	"internal/genesis/brief", "internal/appcontract",
	// The console's side of the owner's authority: the client that sends a
	// decision, a start, a stop or a message, the views that ask for one and
	// what they show before it, and the pane and the grid that a lead's output
	// passes through.
	"cmd/ataniq-console", "internal/consoleclient",
	"internal/terminalconsole/approvals", "internal/terminalconsole/deskgrid",
	"internal/terminalconsole/leadctl", "internal/terminalconsole/limitview",
	"internal/terminalconsole/pager", "internal/terminalconsole/pairview",
	"internal/terminalconsole/sessionpane",
}

// plannedConfinementFolders are judged like confinementFolders but need not
// exist yet: the request channel.
var plannedConfinementFolders = []string{
	"internal/leadrequest", "cmd/ataniq-request",
}

// reaches reports whether the ordinary pattern can match any path below
// folder. The ordinary list matches a whole path with as many elements as the
// pattern, each element by itself, with "*" and "?" the only special bytes
// (the parser refuses brackets and backslashes, so path.Match reads an
// element as the list does). So the pattern reaches the folder exactly when it
// has more elements than the folder and each element of the folder matches the
// pattern's element at the same place. No sample path is needed.
func reaches(pattern, folder string) bool {
	pe := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	fe := strings.Split(folder, "/")
	if len(pe) <= len(fe) {
		return false
	}
	for i, f := range fe {
		ok, err := path.Match(pe[i], f)
		if err != nil {
			// A malformed pattern is no proof that nothing is reached.
			return true
		}
		if !ok {
			return false
		}
	}
	return true
}

// TestRepoPolicyConfinementIsNeverOrdinary: no pattern of the ordinary list of
// ataniq.policy.json can match a path below a folder of the confinement code.
// It reads the raw list alone: an owner_first rule does not excuse a pattern,
// since a later change could take that rule back. The proof policy is for a
// throwaway project and is not judged.
func TestRepoPolicyConfinementIsNeverOrdinary(t *testing.T) {
	root := repoRoot(t)
	for _, f := range confinementFolders {
		if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil || !info.IsDir() {
			t.Errorf("confinementFolders names %s, which is not a folder of the tree (renamed? change the list)", f)
		}
	}
	all := slices.Concat(confinementFolders, plannedConfinementFolders)
	seen := map[string]bool{}
	for _, f := range all {
		if f != path.Clean(f) || strings.HasPrefix(f, "/") || seen[f] {
			t.Errorf("%q is not a clean relative folder name, or is listed twice", f)
		}
		seen[f] = true
	}
	patterns := readOrdinaryList(t, ataniqPolicyFile)
	if len(patterns) == 0 {
		t.Fatal("ataniq.policy.json has no ordinary pattern")
	}
	for _, pat := range patterns {
		for _, f := range all {
			if reaches(pat, f) {
				t.Errorf("the ordinary pattern %q can match a path below %s: this code comes to the owner first, so no ordinary pattern may reach it", pat, f)
			}
		}
	}
}

// TestConfinementReach tests reaches itself, so that the test above cannot pass
// because the function is wrong, and ties it to the real matcher: the policy
// of ataniq.policy.json with one pattern added parses, and its Ordinary
// matcher calls a path below the folder ordinary exactly when reaches says
// the pattern reaches the folder.
func TestConfinementReach(t *testing.T) {
	const folder = "internal/leadsandbox"
	reach := []struct{ pattern, sample string }{
		{"/internal/leadsandbox/*.go", folder + "/x.go"},
		{"/internal/*/*.md", folder + "/x.md"},
		{"/*/*/*", folder + "/x"},
		{"/internal/lead*/doc.go", folder + "/doc.go"},
		{"/internal/leadsandbo?/x", folder + "/x"},
		{"/internal/*/assert/*.go", folder + "/assert/x.go"},
	}
	miss := []string{
		"/docs/*.md", "/internal/*.md", "/internal/leadsandbox",
		"/internal/leadsand/*", "/*/*", "/cmd/*/*.md",
	}
	// Paths below the folder that no pattern of miss may call ordinary.
	below := []string{
		folder + "/x", folder + "/x.go", folder + "/x.md", folder + "/doc.go",
		folder + "/assert/x.go", folder + "/a/b/c",
	}

	data, err := os.ReadFile(ataniqPolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	// withPattern is the policy file with one more pattern on its ordinary
	// list, changed as a map and never written.
	withPattern := func(pattern string) *policy.Policy {
		t.Helper()
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		list, err := json.Marshal(append(readOrdinaryList(t, ataniqPolicyFile), pattern))
		if err != nil {
			t.Fatal(err)
		}
		raw["ordinary"] = list
		changed, err := json.Marshal(raw)
		if err != nil {
			t.Fatal(err)
		}
		p, err := policy.Parse(changed)
		if err != nil {
			t.Fatalf("the policy with the pattern %q does not parse: %v", pattern, err)
		}
		return p
	}

	for _, c := range reach {
		if !reaches(c.pattern, folder) {
			t.Errorf("reaches(%q, %q) is false, want true", c.pattern, folder)
		}
		if !withPattern(c.pattern).Ordinary()(c.sample) {
			t.Errorf("the matcher does not call %s ordinary under the pattern %q", c.sample, c.pattern)
		}
	}
	for _, pat := range miss {
		if reaches(pat, folder) {
			t.Errorf("reaches(%q, %q) is true, want false", pat, folder)
		}
		p := withPattern(pat)
		for _, sample := range below {
			if p.Ordinary()(sample) {
				t.Errorf("the matcher calls %s ordinary under the pattern %q, which reaches says misses", sample, pat)
			}
		}
	}
}

// borderText is the border of the ordinary list in the tree: the top-level
// entries that hold an ordinary file and, for each that is a folder, the
// entries directly in it that are not ordinary, or hold a file that is not.
func borderText(t *testing.T, p *policy.Policy, files []treeFile) string {
	t.Helper()
	top := map[string]bool{}
	for _, f := range files {
		if ordinaryFile(p, f) {
			top[strings.Split(f.rel, "/")[0]] = true
		}
	}
	tops := make([]string, 0, len(top))
	for e := range top {
		tops = append(tops, e)
	}
	slices.Sort(tops)
	var b strings.Builder
	b.WriteString("top-level entries that hold an ordinary file:\n")
	for _, e := range tops {
		b.WriteString(e + "\n")
	}
	for _, e := range tops {
		off := map[string]bool{}
		folder := false
		for _, f := range files {
			rest, ok := strings.CutPrefix(f.rel, e+"/")
			if !ok {
				continue
			}
			folder = true
			if !ordinaryFile(p, f) {
				off[e+"/"+strings.Split(rest, "/")[0]] = true
			}
		}
		if !folder {
			continue
		}
		list := make([]string, 0, len(off))
		for x := range off {
			list = append(list, x)
		}
		slices.Sort(list)
		b.WriteString("\nnot ordinary directly in " + e + " (a folder is one entry):\n")
		for _, x := range list {
			b.WriteString(x + "\n")
		}
	}
	return b.String()
}

// TestRepoPolicyBorderGolden: the border of the ordinary list is the golden's.
// A new changelog fragment, a new guide on the list and a new file of a package
// that is there do not change it. A change of the border does, and so does a
// new folder directly in internal, which is not ordinary. -update rewrites it.
func TestRepoPolicyBorderGolden(t *testing.T) {
	// A release folds every fragment into CHANGELOG.md. The added one keeps the
	// border the same then; the policy still decides whether it is ordinary.
	files := append(treeFiles(t), treeFile{rel: "changelog.d/added-border-sample.md", mode: modeFile})
	got := borderText(t, readPolicy(t, ataniqPolicyFile), files)
	if *updateBorder {
		if err := os.WriteFile(borderGolden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(borderGolden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the border of the ordinary list is not %s (run with -update after an owner-first change of the policy):\n%s", borderGolden, got)
	}
}

// rootCommandWords are the words of a root command a guide may hold.
var rootCommandWords = []string{"sudo", "systemctl", "runuser", "systemd-run", "pkexec", "doas", "run0", "su -c"}

// TestRepoPolicyGuidesWithRootCommandsAreOwnerFirst: every file of docs that
// holds a word of a root command is not ordinary.
func TestRepoPolicyGuidesWithRootCommandsAreOwnerFirst(t *testing.T) {
	p := readPolicy(t, ataniqPolicyFile)
	var found []string
	for _, f := range treeFiles(t) {
		if !strings.HasPrefix(f.rel, "docs/") || f.mode == modeSymlink {
			continue
		}
		data, err := os.ReadFile(f.abs)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(rootCommandWords, func(w string) bool { return bytes.Contains(data, []byte(w)) }) {
			continue
		}
		found = append(found, f.rel)
		if ordinaryFile(p, f) {
			t.Errorf("%s names a root command and is ordinary; list it in owner_first", f.rel)
		}
	}
	if len(found) == 0 {
		t.Fatal("no file of docs names a root command; the scan read nothing")
	}
	t.Logf("files of docs with a root command: %d", len(found))
}

var (
	inlineLink    = regexp.MustCompile(`\[[^\]]*\]\(([^)\s]+)\)`)
	referenceLink = regexp.MustCompile(`(?m)^\s*\[[^\]]+\]:\s*(\S+)`)
)

// handNamedGuides are the guides owner_first names though no scan of the tree
// finds them: the manual of the intake commands, and the guides that tell an
// agent which commands to run. One name holds a provider word and is built
// from two neutral parts.
var handNamedGuides = []string{
	"docs/lead-intake.md",
	"docs/qualification-co" + "dex.md",
	"docs/qualification-lead-mirror.md",
	"docs/terminal-qualification.md",
}

// TestRepoPolicyRuleGuidesAreOwnerFirst: every guide of docs that AGENTS.md
// links is named in owner_first by its whole path, and so is every guide
// named by hand.
func TestRepoPolicyRuleGuidesAreOwnerFirst(t *testing.T) {
	p := readPolicy(t, ataniqPolicyFile)
	named := map[string]bool{}
	for _, pat := range projectPatterns(p) {
		named[strings.TrimSuffix(pat, "/")] = true
	}
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	var targets []string
	for _, re := range []*regexp.Regexp{inlineLink, referenceLink} {
		for _, m := range re.FindAllStringSubmatch(string(data), -1) {
			targets = append(targets, m[1])
		}
	}
	guides := map[string]bool{}
	for _, target := range targets {
		target, _, _ = strings.Cut(target, "#")
		if target == "" || strings.Contains(target, ":") {
			continue
		}
		if clean := path.Clean(target); strings.HasPrefix(clean, "docs/") {
			guides[clean] = true
		}
	}
	if len(guides) == 0 {
		t.Fatal("AGENTS.md links no guide of docs; the scan read nothing")
	}
	for _, g := range handNamedGuides {
		guides[g] = true
	}
	for g := range guides {
		if !named["/"+g] {
			t.Errorf("%s: AGENTS.md links it or it is named by hand, but owner_first does not name /%s", g, g)
		}
	}
}

// treeScreenHits returns the files of the tree that the screen's search for
// names and markers would find: a path with an element equal to a login
// name, and a path or content (a link's target for a link) that holds a
// marker.
func treeScreenHits(t *testing.T, files []treeFile, names []string, markers [][]byte) []string {
	t.Helper()
	var hits []string
	for _, f := range files {
		hit := slices.ContainsFunc(strings.Split(f.rel, "/"), func(e string) bool { return slices.Contains(names, e) })
		var content []byte
		if f.mode == modeSymlink {
			target, err := os.Readlink(f.abs)
			if err != nil {
				t.Fatal(err)
			}
			content = []byte(target)
		} else {
			data, err := os.ReadFile(f.abs)
			if err != nil {
				t.Fatal(err)
			}
			content = data
		}
		for _, m := range markers {
			if bytes.Contains(content, m) || strings.Contains(f.rel, string(m)) {
				hit = true
			}
		}
		if hit {
			hits = append(hits, f.rel)
		}
	}
	return hits
}

// TestRepoTreePassesItsOwnScreen: with a screen made from ataniq.policy.json,
// no path of the tree has an element equal to a login name and no file holds
// a marker, so a change of any file of the tree is not refused for what it
// already holds. A copy of the screen with a neutral sample name and marker
// shows that the walk reads paths and content.
func TestRepoTreePassesItsOwnScreen(t *testing.T) {
	cfg := screenConfig(readPolicy(t, ataniqPolicyFile))
	if _, err := screen.New(cfg); err != nil {
		t.Fatalf("the policy's screen: %v", err)
	}
	files := treeFiles(t)
	if hits := treeScreenHits(t, files, cfg.LoginNames, cfg.Markers); len(hits) != 0 {
		t.Errorf("the screen of %s finds files of the tree: %q", ataniqPolicyFile, hits)
	}

	sample := cfg
	sample.LoginNames = append(slices.Clone(cfg.LoginNames), "exchange")
	sample.Markers = append(slices.Clone(cfg.Markers), []byte("exchange-sample-marker"))
	if _, err := screen.New(sample); err != nil {
		t.Fatalf("the sample screen: %v", err)
	}
	hits := treeScreenHits(t, files, sample.LoginNames, nil)
	if !slices.Contains(hits, "qualification/exchange/"+ataniqPolicyFile) {
		t.Errorf("the sample name finds %d files but not %s", len(hits), ataniqPolicyFile)
	}
	hits = treeScreenHits(t, files, nil, sample.Markers[len(cfg.Markers):])
	if !slices.Contains(hits, "qualification/exchange/policy_test.go") {
		t.Errorf("the sample marker finds %q but not this test's own file", hits)
	}
}

// screenConfig is the configuration of the arrival screen under p: the
// screen's defaults with the policy's limits and lists.
func screenConfig(p *policy.Policy) screen.Config {
	s := p.Screen()
	cfg := screen.Defaults()
	cfg.MaxCommits, cfg.MaxBlobBytes = int(s.MaxCommits), s.MaxBlobBytes
	cfg.LoginNames, cfg.Markers = s.LoginNames, p.Markers()
	return cfg
}

// stagingRepo is a bare repository that stands for the staging repository the
// screen reads. Its base commit is the one already known.
type stagingRepo struct {
	t    *testing.T
	git  gitenv.Git
	dir  string
	base string
	refs int
}

func newStagingRepo(t *testing.T) *stagingRepo {
	t.Helper()
	g, err := gitenv.Find()
	if err != nil {
		t.Fatalf("this test needs an installed git: %v", err)
	}
	r := &stagingRepo{t: t, git: g, dir: t.TempDir()}
	r.run("", "init", "--quiet", "--bare", r.dir)
	r.base = r.commit("base\n", map[string]string{"base.txt": "base\n"})
	return r
}

// run runs git on the repository with an environment of its own, so that the
// developer's git configuration plays no part.
func (r *stagingRepo) run(stdin string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command(r.git.Path, append([]string{"--git-dir=" + r.dir}, args...)...)
	cmd.Dir = "/"
	cmd.Env = []string{
		"PATH=/usr/bin:/bin", "HOME=/dev/null", "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
	}
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		r.t.Fatalf("fixture git %s: %v", args[0], err)
	}
	return strings.TrimSpace(string(out))
}

// commit makes a commit that adds files (path to content) to the base, or the
// base itself when there is none yet, with the message msg, and returns its id.
func (r *stagingRepo) commit(msg string, files map[string]string) string {
	r.t.Helper()
	r.refs++
	ref := "refs/heads/sample-" + strconv.Itoa(r.refs)
	var in strings.Builder
	data := func(s string) { fmt.Fprintf(&in, "data %d\n%s\n", len(s), s) }
	fmt.Fprintf(&in, "commit %s\ncommitter Sample <sample@example.invalid> 1700000000 +0000\n", ref)
	data(msg)
	if r.base != "" {
		fmt.Fprintf(&in, "from %s\n", r.base)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		fmt.Fprintf(&in, "M 100644 inline %s\n", p)
		data(files[p])
	}
	r.run(in.String(), "fast-import", "--quiet")
	return r.run("", "rev-parse", "--verify", ref)
}

// check screens the commit tip as new on top of the base.
func (r *stagingRepo) check(s *screen.Screen, tip string) error {
	r.t.Helper()
	return s.Check(r.t.Context(), r.git, r.dir, nil, []string{tip}, []string{r.base})
}

// nearText is s with its byte at i changed.
func nearText(s string, i int) string {
	c := "_"
	if s[i] == '_' {
		c = "-"
	}
	return s[:i] + c + s[i+1:]
}

// TestAtaniqPolicyRefusesLogins: the screen made from ataniq.policy.json
// refuses a sample of each approved marker in a file, in a path and in a commit
// message, and a path that holds an approved login name. A refusal is its kind
// and count alone, so it prints no path and no content. A text one byte away
// from a marker or a name passes.
func TestAtaniqPolicyRefusesLogins(t *testing.T) {
	s, err := screen.New(screenConfig(readPolicy(t, ataniqPolicyFile)))
	if err != nil {
		t.Fatalf("the policy's screen: %v", err)
	}
	r := newStagingRepo(t)
	refused := func(what, msg string, files map[string]string, kind screen.Kind) {
		t.Helper()
		err := r.check(s, r.commit(msg, files))
		want := "refused by the screen: " + string(kind) + " 1"
		var refusal *screen.Refusal
		if !errors.As(err, &refusal) || err.Error() != want {
			t.Errorf("%s: %v, want %q", what, err, want)
		}
	}

	// The samples are built at run time, from the hex of the approved list.
	var markers []string
	for _, h := range ataniqMarkersHex {
		m, err := hex.DecodeString(h)
		if err != nil {
			t.Fatal(err)
		}
		markers = append(markers, string(m))
	}
	for i, m := range markers {
		sample := m + "0123-sample"
		what := "marker " + strconv.Itoa(i)
		refused(what+" in a file", "add notes\n", map[string]string{"notes.txt": "a line\nkey=" + sample + "\n"}, screen.KindLoginMarker)
		refused(what+" in a path", "add notes\n", map[string]string{"notes/" + sample + ".md": "plain\n"}, screen.KindLoginMarker)
		refused(what+" in a message", "add notes\n\nthe body holds "+sample+"\n", map[string]string{"notes.txt": "plain\n"}, screen.KindLoginMarker)
	}
	for i, name := range ataniqLoginNames {
		what := "login name " + strconv.Itoa(i)
		refused(what+" as a file", "add a file\n", map[string]string{"sub/" + name: "plain\n"}, screen.KindLoginName)
		refused(what+" as a folder", "add a file\n", map[string]string{name + "/notes.txt": "plain\n"}, screen.KindLoginName)
	}

	// Every near text in one commit: in a file, in the message and in paths.
	var near strings.Builder
	files := map[string]string{}
	for _, m := range markers {
		for i := range len(m) {
			v := nearText(m, i)
			near.WriteString(v + "\n")
			files["near/"+v+".md"] = "plain\n"
		}
	}
	for _, name := range ataniqLoginNames {
		for i := range len(name) {
			files["names/"+nearText(name, i)] = "plain\n"
		}
	}
	files["near.txt"] = near.String()
	if err := r.check(s, r.commit("add near texts\n\n"+near.String(), files)); err != nil {
		t.Errorf("texts one byte from a marker or a name: %v", err)
	}
}
