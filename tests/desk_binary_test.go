package tests

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The desk binary is the login shell of an account that reads hostile text
// from leads, so its closure is kept small and untagged on purpose.

const deskCommand = "ataniq/cmd/ataniq-desk"

// deskAllowedOwn are the packages of this repository the desk binary's closure
// may hold besides the command itself. A later task that gives the desk a
// client of the daemon adds its package here, deliberately.
var deskAllowedOwn = []string{
	"ataniq/internal/peercred",
	"ataniq/internal/clientapi",
	"ataniq/internal/leadholder/wire",
	"ataniq/internal/terminalconsole/leadctl/desk",
	"ataniq/internal/viewwire",
	"ataniq/internal/sandboxfilter",
	"ataniq/internal/terminalconsole/deskgrid",
}

// deskForbidden are the packages and folders the closure never holds, named so
// that the failure says what was reached: the approvals view of the console,
// the owner channel and everything that decides on it, the scratch writer's
// path, the other commands and the canary and owner-channel run kits.
var deskForbidden = []string{
	"ataniq/internal/terminalconsole/approvals",
	"ataniq/internal/approval",
	"ataniq/internal/leadattach",
	"ataniq/internal/leadchat",
	"ataniq/internal/leadcontrol",
	"ataniq/internal/leaddaemon",
	"ataniq/internal/leadcanary",
	"ataniq/internal/ownerlocal",
	"ataniq/cmd/ataniq-console",
	"ataniq/cmd/ataniqd",
	"ataniq/qualification",
}

// deskListFlags are the fields of go list the guard reads. The command is
// built without its tests, so no -test.
var deskListFlags = []string{"-deps", "-json=ImportPath,Dir,Standard,GoFiles,CgoFiles,IgnoredGoFiles"}

// checkDeskClosure returns the problems of one listing of the desk binary's
// dependencies: a package of this repository that is neither the command nor
// allowed, or that is forbidden; a file of this repository whose build
// constraint names a guarded tag (a file the go command leaves out is read too,
// since another tag set may build it); a package that uses cgo.
func checkDeskClosure(tags string, pkgs []closurePackage) []string {
	var problems []string
	sawCommand := false
	for _, p := range pkgs {
		if p.Standard {
			continue
		}
		if len(p.CgoFiles) > 0 {
			problems = append(problems, fmt.Sprintf("tags %q: %s uses cgo", tags, p.ImportPath))
		}
		if !strings.HasPrefix(p.ImportPath, "ataniq/") {
			continue
		}
		switch {
		case p.ImportPath == deskCommand:
			sawCommand = true
		case slices.ContainsFunc(deskForbidden, func(f string) bool { return p.ImportPath == f || strings.HasPrefix(p.ImportPath, f+"/") }):
			problems = append(problems, fmt.Sprintf("tags %q: the closure holds forbidden package %s", tags, p.ImportPath))
		case !slices.Contains(deskAllowedOwn, p.ImportPath):
			problems = append(problems, fmt.Sprintf("tags %q: the closure holds %s, which is not on the list of the desk binary's packages", tags, p.ImportPath))
		}
		for _, name := range slices.Concat(p.GoFiles, p.IgnoredGoFiles) {
			data, err := os.ReadFile(filepath.Join(p.Dir, name))
			if err != nil {
				problems = append(problems, fmt.Sprintf("tags %q: %v", tags, err))
				continue
			}
			exprs, bad := headerConstraints(string(data))
			for _, e := range exprs {
				if namesGuardedTag(e) {
					problems = append(problems, fmt.Sprintf("tags %q: %s/%s has a build constraint that names a tag", tags, p.ImportPath, name))
				}
			}
			for _, b := range bad {
				problems = append(problems, fmt.Sprintf("tags %q: %s/%s: constraint line that does not parse: %s", tags, p.ImportPath, name, b))
			}
		}
	}
	if !sawCommand {
		problems = append(problems, fmt.Sprintf("tags %q: the listing does not hold %s", tags, deskCommand))
	}
	return problems
}

// deskSources are the sources of this repository's packages the listing
// selects, one entry for each file, for comparing tag sets.
func deskSources(pkgs []closurePackage) []string {
	var out []string
	for _, p := range pkgs {
		if strings.HasPrefix(p.ImportPath, "ataniq/") {
			for _, f := range p.GoFiles {
				out = append(out, p.ImportPath+"/"+f)
			}
		}
	}
	slices.Sort(out)
	return out
}

// deskClosureGuard lists the closure under each tag set the targets build
// with, checks each, and compares the sources each selects with the untagged
// ones: the tags must change nothing in the desk binary.
func deskClosureGuard(list func(tags string) (string, error)) []string {
	var problems, untagged []string
	for _, tags := range closureTagSets {
		listing, err := list(tags)
		if err != nil {
			problems = append(problems, fmt.Sprintf("tags %q: %v", tags, err))
			continue
		}
		pkgs, err := decodeClosure(listing)
		if err != nil {
			problems = append(problems, fmt.Sprintf("tags %q: %v", tags, err))
			continue
		}
		problems = append(problems, checkDeskClosure(tags, pkgs)...)
		in := deskSources(pkgs)
		if tags == "" {
			untagged = in
			continue
		}
		if !slices.Equal(untagged, in) {
			problems = append(problems, fmt.Sprintf("tags %q select other sources of the desk binary than the untagged build", tags))
		}
	}
	return problems
}

func TestN4(t *testing.T) {
	t.Run("DeskImportGuard", func(t *testing.T) {
		list := func(tags string) (string, error) {
			return ownerGoList(t, tags, deskListFlags, "./cmd/ataniq-desk/"), nil
		}
		reportCanaryProblems(t, deskClosureGuard(list))
	})
}

// The guard finds what it is for, on listings made by hand.
func TestDeskImportGuardCheck(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	plain := write("plain.go", "package x\n")
	tagged := write("tagged.go", "//go:build ataniq_canary\n\npackage x\n")
	oldStyle := write("old.go", "// +build ataniq_ownerchannel\n\npackage x\n")
	command := closurePackage{ImportPath: deskCommand, Dir: dir, GoFiles: []string{plain}}
	allowed := closurePackage{ImportPath: "ataniq/internal/peercred", Dir: dir, GoFiles: []string{plain}}
	for _, tc := range []struct {
		name string
		pkgs []closurePackage
		want string // a substring of a problem; empty for none
	}{
		{"clean", []closurePackage{allowed, command}, ""},
		{"standard and foreign packages are not read", []closurePackage{{ImportPath: "net", Standard: true, CgoFiles: []string{"cgo.go"}}, {ImportPath: "golang.org/x/sys/unix", Dir: dir, GoFiles: []string{tagged}}, command}, ""},
		{"approvals view", []closurePackage{{ImportPath: "ataniq/internal/terminalconsole/approvals", Dir: dir, GoFiles: []string{plain}}, command}, "forbidden package ataniq/internal/terminalconsole/approvals"},
		{"owner channel", []closurePackage{{ImportPath: "ataniq/internal/approval/ownerchannel", Dir: dir, GoFiles: []string{plain}}, command}, "forbidden package ataniq/internal/approval/ownerchannel"},
		{"scratch writer path", []closurePackage{{ImportPath: "ataniq/internal/leadattach", Dir: dir, GoFiles: []string{plain}}, command}, "forbidden package ataniq/internal/leadattach"},
		{"another package of the repository", []closurePackage{{ImportPath: "ataniq/internal/inject", Dir: dir, GoFiles: []string{plain}}, command}, "not on the list"},
		{"a tagged file in an allowed package", []closurePackage{{ImportPath: "ataniq/internal/peercred", Dir: dir, GoFiles: []string{plain, tagged}}, command}, "names a tag"},
		{"a file left out by the tag", []closurePackage{{ImportPath: "ataniq/internal/peercred", Dir: dir, GoFiles: []string{plain}, IgnoredGoFiles: []string{oldStyle}}, command}, "names a tag"},
		{"a tagged file in the command", []closurePackage{{ImportPath: deskCommand, Dir: dir, GoFiles: []string{tagged}}}, "names a tag"},
		{"cgo", []closurePackage{{ImportPath: "example.test/c", Dir: dir, CgoFiles: []string{"x.go"}}, command}, "uses cgo"},
		{"no command", []closurePackage{allowed}, "does not hold"},
	} {
		problems := checkDeskClosure("", tc.pkgs)
		switch {
		case tc.want == "" && len(problems) != 0:
			t.Errorf("%s: %v", tc.name, problems)
		case tc.want != "" && !slices.ContainsFunc(problems, func(p string) bool { return strings.Contains(p, tc.want) }):
			t.Errorf("%s: %v, want one with %q", tc.name, problems, tc.want)
		}
	}
	// Tag sets that select other sources are found.
	listings := map[string]string{
		"":                         `{"ImportPath":"ataniq/cmd/ataniq-desk","Dir":"` + dir + `","GoFiles":["plain.go"]}`,
		canaryTag:                  `{"ImportPath":"ataniq/cmd/ataniq-desk","Dir":"` + dir + `","GoFiles":["plain.go","more.go"]}`,
		ownerTag:                   `{"ImportPath":"ataniq/cmd/ataniq-desk","Dir":"` + dir + `","GoFiles":["plain.go"]}`,
		ownerTag + "," + canaryTag: `{"ImportPath":"ataniq/cmd/ataniq-desk","Dir":"` + dir + `","GoFiles":["plain.go"]}`,
	}
	write("more.go", "package x\n")
	problems := deskClosureGuard(func(tags string) (string, error) { return listings[tags], nil })
	if len(problems) != 1 || !strings.Contains(problems[0], "select other sources") {
		t.Errorf("a tag that adds a source: %v", problems)
	}
}

// Build the desk command static, for Linux/amd64, after doctor, into
// build/desk/, with no tag; the lines of the guide say so.
func TestDeskBuild(t *testing.T) {
	dir, _ := fixture(t)
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0644); err != nil {
		t.Fatal(err)
	}
	path := fakePath(t, "exit 10\n")
	cmd := exec.Command(filepath.Join(path, "make"), "-n", "--no-print-directory", "desk-build")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+path, "MAKEFLAGS=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n desk-build: %v\n%s", err, out)
	}
	want := "sh scripts/go-tool.sh doctor\nmkdir -p build/desk\nCGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/desk/ataniq-desk ./cmd/ataniq-desk\n"
	if string(out) != want {
		t.Errorf("make -n desk-build printed\n%swant\n%s", out, want)
	}
	phony := false
	for line := range strings.Lines(string(makefile)) {
		if targets, ok := strings.CutPrefix(line, ".PHONY:"); ok && slices.Contains(strings.Fields(targets), "desk-build") {
			phony = true
		}
	}
	if !phony {
		t.Error("desk-build must be phony")
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		data, err := os.ReadFile(filepath.Join(root(t), name))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "`make desk-build`") || !strings.Contains(string(data), "`build/desk/`") || !strings.Contains(string(data), "docs/desk-control.md") {
			t.Errorf("%s must name the desk build target, its output directory and the guide", name)
		}
	}
}

// Doctor names the desk binary among what it checks.
func TestDoctorListsDeskBinary(t *testing.T) {
	cmd := exec.Command("make", "SHELL="+testShPath, "doctor")
	cmd.Dir = root(t)
	// The recipe runs `sh scripts/go-tool.sh doctor`: the test shell's
	// folder comes first on the PATH it finds sh in.
	cmd.Env = append(os.Environ(), "PATH="+testShDir(t)+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make doctor: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok: ataniq-desk (cmd/ataniq-desk") {
		t.Errorf("make doctor does not list the desk binary:\n%s", out)
	}
}
