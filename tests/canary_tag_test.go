package tests

// This file holds the line around the build tag that compiles canary mode. It
// is not itself behind the tag and passes with and without it. Every check is
// written so that an empty set passes: none of the tagged packages need exist.
// The checks are plain functions over a tree, a text or a package listing, and
// the Test...Check functions below run them over small synthetic inputs, so the
// guard is itself tested.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

const canaryTag = "ataniq_canary"

// canaryAllowedPaths are the only places a Go file's build constraint may name
// the tag, apart from canaryAllowedTestFiles. Each is a folder, with its subfolders.
var canaryAllowedPaths = []string{
	"internal/leadcanary/",
	"internal/leadholder/sandboxstart/",
	"internal/leadholder/injectbridge/",
	"internal/leadholder/screenrec/",
	"internal/leadholder/canaryroot/",
	"internal/leadholder/serve/",
	"internal/leadcontrol/",
	"internal/leadchat/",
	"internal/leaddaemon/",
	"internal/mirror/",
	"cmd/ataniqd/",
	"cmd/ataniq-holder/",
	"cmd/ataniq-canary/",
	"cmd/ataniq-canary-standin/",
	// The never-paired file of the dev launch tag names this tag only to fail the pairing.
	"internal/hostlayout/devlaunch_conflict.go",
}

var canaryAllowedTestFiles = []string{
	// Task 44 exercises the tagged renderer against the registered packs.
	// Retire this entry when the renderer no longer needs the tag.
	"packs/all/hookrender_test.go",
	// The Linux policy delivery test uses canary provisioning to compare
	// the previewed policy with the proposed sandbox bind. Retire this
	// entry when the test no longer needs canary-only code.
	"packs/all/policy_delivery_linux_test.go",
}

// canaryWholePaths hold packages that have no file outside the tag: an untagged
// build cannot import them, and every Go file in them, tests included, carries
// the tag (or, in canarySharedPaths, the constraint shared with the dev build).
var canaryWholePaths = []string{
	"internal/leadcanary/",
	"internal/leadholder/injectbridge/",
	"internal/leadholder/screenrec/",
	"internal/leadholder/canaryroot/",
	"internal/leadcontrol/",
	"internal/leadchat/",
	"cmd/ataniq-canary/",
	"cmd/ataniq-canary-standin/",
}

// canarySharedPaths are the packages of canaryWholePaths that the dev launch
// build may hold too. Every Go file in them has exactly the constraint
// devLaunchSharedExpr, so no build without either tag holds them.
var canarySharedPaths = []string{
	"internal/leadholder/injectbridge/",
	"internal/leadholder/screenrec/",
}

// canaryRequiredFiles are single files outside the wholly tagged packages that
// must need the tag: their package also builds without it, and removing the
// constraint would still compile there, so that the code would ship in the
// release binaries that import the package with no check failing. Each is a
// path from the repository root. A file that is not in the tree is no problem
// here (an empty tree passes); the repository check below holds that each one
// exists, so that a rename cannot leave the list behind.
var canaryRequiredFiles = []string{
	"internal/mirror/import.go",
	"internal/mirror/import_test.go",
}

// canaryForbiddenDeps are the packages that no command may depend on without
// the tag, as paths below the module.
var canaryForbiddenDeps = []string{
	"internal/leadcanary",
	"internal/leadholder/injectbridge",
	"internal/leadholder/screenrec",
	"internal/leadholder/canaryroot",
	"internal/leadcontrol",
	"internal/leadchat",
}

// canaryMakeTargets are the Makefile targets whose recipes may name the tag.
// test-ownerchannel runs the pair of tags together, and scratch-seat-build
// builds the daemon with the pair, so they name this one too (the owner
// channel's guard holds the recipe of scratch-seat-build to its exact lines).
var canaryMakeTargets = []string{"test-canary", "canary-build", "test-ownerchannel", "scratch-seat-build"}

// canaryManagedBuildTarget is the release build of the managed executables. Its
// recipe names no build tag at all (checkMakefileTag refuses a tag in it), so
// it can never join canaryMakeTargets.
const canaryManagedBuildTarget = "managed-build"

// canaryManagedBuildTagMarkers are the words by which a recipe line names a
// build tag in any form: -tags X, -tags=X, a GOFLAGS assignment, a tag's name.
var canaryManagedBuildTagMarkers = []string{"-tags", "GOFLAGS", "ataniq_"}

func underAnyPath(p string, folders []string) bool {
	for _, folder := range folders {
		if strings.HasPrefix(p, folder) {
			return true
		}
	}
	return false
}

// headerConstraints returns the build constraints in the header of a Go file,
// the lines before the package clause, and the constraint lines that do not
// parse.
func headerConstraints(data string) ([]constraint.Expr, []string) {
	all, _, _, bad := headerConstraintsGo(data)
	return all, bad
}

// headerConstraintsGo also returns the constraints the go command applies: the
// go:build line alone when the file has one, and the plus build lines
// otherwise, where a plus build line counts only when a blank line follows it
// before anything else and no block comment comes before it. It reports
// whether the file has a go:build line. Placement uses every line that names
// the tag, which is the conservative reading, and requirement uses the applied
// constraints. A UTF-8 byte order mark at the start is dropped first, as the go
// command drops it: a constraint after it still applies.
func headerConstraintsGo(data string) (all, applied []constraint.Expr, hasGoBuild bool, bad []string) {
	data = strings.TrimPrefix(data, "\uFEFF")
	var goBuild, plusBuild, pending []constraint.Expr
	inBlock, ended := false, false
	for _, line := range strings.Split(data, "\n") {
		s := strings.TrimSpace(line)
		if !inBlock && s == "" {
			if !ended {
				plusBuild = append(plusBuild, pending...)
				pending = nil
			}
			continue
		}
		if inBlock || strings.HasPrefix(s, "/*") {
			ended = true
			var rest string
			rest, inBlock = afterBlockComments(s, inBlock)
			if !inBlock && rest != "" && !strings.HasPrefix(rest, "//") {
				break // code follows the comment: the header is over
			}
			continue
		}
		if !strings.HasPrefix(s, "//") {
			break
		}
		if constraint.IsGoBuild(s) || constraint.IsPlusBuild(s) {
			expr, err := constraint.Parse(s)
			if err != nil {
				bad = append(bad, s)
				continue
			}
			all = append(all, expr)
			if constraint.IsGoBuild(s) {
				goBuild = append(goBuild, expr)
			} else {
				pending = append(pending, expr)
			}
		}
	}
	if len(goBuild) > 1 && slices.ContainsFunc(goBuild, exprNamesTag) {
		bad = append(bad, "more than one go:build line, one of which names "+canaryTag)
	}
	if len(goBuild) > 0 {
		return all, goBuild, true, bad
	}
	return all, plusBuild, false, bad
}

// afterBlockComments drops the block comments that open or continue on a line
// and returns what follows them and whether one is still open.
func afterBlockComments(s string, inBlock bool) (string, bool) {
	for {
		if inBlock {
			i := strings.Index(s, "*/")
			if i < 0 {
				return "", true
			}
			s, inBlock = strings.TrimSpace(s[i+2:]), false
		} else if strings.HasPrefix(s, "/*") {
			s, inBlock = s[2:], true
		} else {
			return s, false
		}
	}
}

func exprNamesTag(e constraint.Expr) bool {
	switch e := e.(type) {
	case *constraint.TagExpr:
		return e.Tag == canaryTag
	case *constraint.NotExpr:
		return exprNamesTag(e.X)
	case *constraint.AndExpr:
		return exprNamesTag(e.X) || exprNamesTag(e.Y)
	case *constraint.OrExpr:
		return exprNamesTag(e.X) || exprNamesTag(e.Y)
	}
	return false
}

// buildsWithoutTag reports whether the file would be built with every other
// tag set and the canary tag not.
func buildsWithoutTag(exprs []constraint.Expr) bool { return buildsWithout(exprs, canaryTag) }

// buildsWithout reports whether the file would be built with every other tag
// set and none of tags.
func buildsWithout(exprs []constraint.Expr, tags ...string) bool {
	for _, e := range exprs {
		if !e.Eval(func(tag string) bool { return !slices.Contains(tags, tag) }) {
			return false
		}
	}
	return true
}

// skipCanaryDir reports the folders check (1) does not read: .git, the
// top-level build folder, which holds ignored build output, and a folder that
// holds its own go.mod file inside a folder that ./... and make test-canary
// skip, which is another module, such as a nested checkout under a hidden tool
// folder. A module that make test-canary does reach, such as a directory
// replacement under third_party, is built into the binaries and is read. A
// folder named go.mod is no module, and a folder named build deeper in the
// tree is a package like any other.
func skipCanaryDir(fsys fs.FS, p, name string) bool {
	if name == ".git" || p == "build" {
		return true
	}
	if !inGoSkippedDir(p + "/x.go") {
		return false
	}
	fi, err := fs.Stat(fsys, path.Join(p, "go.mod"))
	return err == nil && !fi.IsDir()
}

// inGoSkippedDir reports whether a file lies in a folder that ./... and the
// grep of make test-canary skip: testdata, or a folder whose name starts with
// a dot or an underscore. Go still builds such a package when something
// imports it, so a file there must not name the tag: its tests would never
// run.
func inGoSkippedDir(p string) bool {
	dir := path.Dir(p)
	if dir == "." {
		return false
	}
	for _, part := range strings.Split(dir, "/") {
		if part == "testdata" || strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return true
		}
	}
	return false
}

// checkCanaryPlacement is check (1): a Go file whose constraint names the tag
// lies under canaryAllowedPaths and in no folder that ./... skips, and every
// Go file of a wholly tagged package, and each file of canaryRequiredFiles
// that is in the tree, carries a go:build line that needs the tag, that is, is
// not built without it. A plus build line alone does not satisfy the second
// rule. A file of canarySharedPaths has the constraint shared with the dev
// launch build, to the letter.
func checkCanaryPlacement(fsys fs.FS) []string {
	var problems []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && skipCanaryDir(fsys, p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		exprs, applied, hasGoBuild, bad := headerConstraintsGo(string(data))
		for _, line := range bad {
			if strings.Contains(line, canaryTag) {
				problems = append(problems, fmt.Sprintf("%s: unreadable build constraint %q", p, line))
			}
		}
		named := slices.ContainsFunc(exprs, exprNamesTag)
		if inGoSkippedDir(p) {
			if named {
				problems = append(problems, fmt.Sprintf("%s: the build constraint names %s in a folder that ./... and make test-canary skip", p, canaryTag))
			}
			return nil
		}
		switch {
		case named && !underAnyPath(p, canaryAllowedPaths) && !slices.Contains(canaryAllowedTestFiles, p):
			problems = append(problems, fmt.Sprintf("%s: the build constraint names %s outside the allowed paths", p, canaryTag))
		case named && !(hasGoBuild && slices.ContainsFunc(applied, exprNamesTag)):
			problems = append(problems, fmt.Sprintf("%s: %s is named, but not in a go:build line that the go command applies", p, canaryTag))
		case underAnyPath(p, canarySharedPaths):
			if rule := devLaunchExactRule(applied, hasGoBuild, devLaunchSharedExpr); rule != "" {
				problems = append(problems, fmt.Sprintf("%s: a file of a package shared with the dev launch build %s", p, rule))
			}
		case underAnyPath(p, canaryWholePaths) && (!hasGoBuild || !named || buildsWithoutTag(applied)):
			problems = append(problems, fmt.Sprintf("%s: a file of a wholly tagged package does not require %s", p, canaryTag))
		case slices.Contains(canaryRequiredFiles, p) && (!hasGoBuild || !named || buildsWithoutTag(applied)):
			problems = append(problems, fmt.Sprintf("%s: a file that must need %s does not require it in a go:build line", p, canaryTag))
		}
		return nil
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// canaryNamedPaths are the folders whose files named canary_* are canary mode
// or its release counterpart, and so carry a constraint that says which.
var canaryNamedPaths = []string{
	"cmd/ataniq-holder/",
	"internal/leaddaemon/",
	"cmd/ataniqd/",
	"internal/leadholder/serve/",
	"internal/leadholder/sandboxstart/",
}

// canaryNamedPrefix starts the name of such a file, and canaryOffPrefix the
// name of the release counterpart of one, which forbids the tag.
const (
	canaryNamedPrefix = "canary_"
	canaryOffPrefix   = "canary_off_"
)

// canaryUntaggedByDesign are the files named canary_* that have no constraint
// on purpose: they test the whole folder, whatever its constraints, and the
// same test must hold in a build with the tag and in one without it.
var canaryUntaggedByDesign = []string{"canary_imports_test.go"}

// checkCanaryNamedFiles is the naming rule of check (1): a Go file named
// canary_* in canaryNamedPaths carries a go:build line that the go command
// applies and that needs the tag, so that it is not built without it, or,
// when its name starts with canary_off_, one that names the tag and is not
// built with it. A file in canaryUntaggedByDesign has no requirement. A
// constraint that was weakened to linux alone, or left out, is a problem.
func checkCanaryNamedFiles(fsys fs.FS) []string {
	var problems []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && skipCanaryDir(fsys, p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		base := path.Base(p)
		if !strings.HasSuffix(p, ".go") || !strings.HasPrefix(base, canaryNamedPrefix) ||
			!underAnyPath(p, canaryNamedPaths) || inGoSkippedDir(p) ||
			slices.Contains(canaryUntaggedByDesign, base) {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		_, applied, hasGoBuild, _ := headerConstraintsGo(string(data))
		named := hasGoBuild && slices.ContainsFunc(applied, exprNamesTag)
		if strings.HasPrefix(base, canaryOffPrefix) {
			if !named || !buildsNeverWithTag(applied) {
				problems = append(problems, fmt.Sprintf("%s: a release counterpart does not forbid %s in a go:build line", p, canaryTag))
			}
			return nil
		}
		if !hasGoBuild || !named || buildsWithoutTag(applied) {
			problems = append(problems, fmt.Sprintf("%s: a file named %s* does not require %s in a go:build line", p, canaryNamedPrefix, canaryTag))
		}
		return nil
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// canaryManagedPrefixes start the names of the files of the managed path: the
// managed composition and its holder, the control-card gate, the admin socket,
// the role router and the seat gate's listener. They are release code, so that
// their tests run in make test and none of them is hidden behind a tag.
var canaryManagedPrefixes = []string{"managed_", "controlgate_", "admin_", "router_linux", "seatgate_listen_"}

// checkCanaryManagedFiles is check (8): a Go file in canaryNamedPaths, its
// subfolders included, whose name starts with one of canaryManagedPrefixes has
// no constraint line, go:build or plus build, that names the canary tag or the
// owner channel's tag, negated or not. Every constraint line counts, applied or
// not, as placement reads them in check (1). Folders that ./... skips are not
// read.
func checkCanaryManagedFiles(fsys fs.FS) []string {
	var problems []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && skipCanaryDir(fsys, p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		base := path.Base(p)
		if !strings.HasSuffix(p, ".go") || !underAnyPath(p, canaryNamedPaths) || inGoSkippedDir(p) ||
			!slices.ContainsFunc(canaryManagedPrefixes, func(prefix string) bool { return strings.HasPrefix(base, prefix) }) {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		exprs, _, _, bad := headerConstraintsGo(string(data))
		for _, line := range bad {
			if strings.Contains(line, canaryTag) || strings.Contains(line, ownerTag) {
				problems = append(problems, fmt.Sprintf("%s: unreadable build constraint %q in a file of the managed path", p, line))
			}
		}
		for _, tag := range []string{canaryTag, ownerTag} {
			if slices.ContainsFunc(exprs, func(e constraint.Expr) bool { return exprNames(e, tag) }) {
				problems = append(problems, fmt.Sprintf("%s: a file of the managed path has a build constraint that names %s", p, tag))
			}
		}
		return nil
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// buildsNeverWithTag reports whether the file is not built when the canary tag
// is set, whatever the other tags are.
func buildsNeverWithTag(exprs []constraint.Expr) bool {
	for _, tags := range []func(string) bool{
		func(tag string) bool { return true },
		func(tag string) bool { return tag == canaryTag },
	} {
		for _, e := range exprs {
			if e.Eval(tags) {
				return false
			}
		}
	}
	return true
}

var makeRuleLine = regexp.MustCompile(`^([A-Za-z0-9_.%/ -]+):($|[^=])`)

// canaryTargetRef finds the name of one of canaryMakeTargets as a word, but
// test-ownerchannel, which the owner channel's guard reads.
var canaryTargetRef = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])(test-canary|canary-build|scratch-seat-build)($|[^A-Za-z0-9_.-])`)

var makeInclude = regexp.MustCompile(`^-?s?include\s`)

var makePhony = regexp.MustCompile(`^\.PHONY\s*:`)

// checkMakefileTag is the first half of check (2): in a Makefile the tag
// appears only inside the recipes of canaryMakeTargets. A comment, a variable,
// the .PHONY line, a prerequisite line and the recipe of any other target are
// all outside. Two more lines are problems, so that no other target and no
// other file can reach the tagged targets: a mention of a name in
// canaryMakeTargets anywhere but a comment, the .PHONY line and the rule line
// that defines it (a prerequisite or a recipe of another target), and an
// include, whose file this check does not read. A line of the recipe of
// managed-build, continuations included, that names a build tag in any form is
// a problem of its own, whichever tag it names. The limit of a text check is
// a name that is assembled at run time or by make's own expansion.
// A script that a recipe runs is not read here either: scripts/suite.sh, the
// runner of make suite, runs test-canary and test-ownerchannel by name, as
// CI's jobs do, and checkNoCanaryTagUnder keeps the tag out of it.
func checkMakefileTag(text string) []string {
	var problems []string
	var targets []string
	continued, continuedRecipe, continuedPhony := false, false, false
	for i, line := range strings.Split(text, "\n") {
		recipe := strings.HasPrefix(line, "\t")
		phony := continued && continuedPhony || makePhony.MatchString(line)
		if continued {
			recipe = continuedRecipe
		} else if !recipe {
			trimmed := strings.TrimSpace(line)
			if m := makeRuleLine.FindStringSubmatch(line); m != nil {
				targets = strings.Fields(m[1])
			} else if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				targets = nil
			}
		}
		wasContinued := continued
		continued = strings.HasSuffix(line, "\\")
		continuedRecipe = recipe
		continuedPhony = phony
		trimmed := strings.TrimSpace(line)
		var problem string
		if !recipe && !wasContinued && makeInclude.MatchString(trimmed+" ") {
			problem = "includes another makefile, which this check does not read"
		}
		if recipe && slices.Contains(targets, canaryManagedBuildTarget) {
			for _, marker := range canaryManagedBuildTagMarkers {
				if problem == "" && strings.Contains(line, marker) {
					problem = "the recipe of " + canaryManagedBuildTarget + " names a build tag, and it builds with none"
				}
			}
		}
		if problem == "" && strings.Contains(line, canaryTag) {
			allowed := recipe && len(targets) > 0
			for _, target := range targets {
				allowed = allowed && slices.Contains(canaryMakeTargets, target)
			}
			if !allowed {
				problem = fmt.Sprintf("names %s outside the recipes of %s", canaryTag, strings.Join(canaryMakeTargets, " and "))
			}
		}
		if problem == "" && canaryTargetRef.MatchString(line) && !strings.HasPrefix(trimmed, "#") && !phony {
			own := false
			if m := makeRuleLine.FindStringSubmatch(line); m != nil && !recipe && !wasContinued {
				own = !canaryTargetRef.MatchString(line[len(m[1])+1:])
			}
			if !own {
				problem = "another line names " + strings.TrimSpace(canaryTargetRef.FindString(line))
			}
		}
		if problem != "" {
			problems = append(problems, fmt.Sprintf("Makefile:%d: %s", i+1, problem))
		}
	}
	return problems
}

// checkNoCanaryTagUnder is the second half of check (2): no file under the
// folders names the tag.
func checkNoCanaryTagUnder(fsys fs.FS, folders ...string) []string {
	var problems []string
	for _, folder := range folders {
		err := fs.WalkDir(fsys, folder, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			if bytes.Contains(data, []byte(canaryTag)) {
				problems = append(problems, fmt.Sprintf("%s: names %s", p, canaryTag))
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) && !strings.Contains(err.Error(), "file does not exist") {
			problems = append(problems, folder+": "+err.Error())
		}
	}
	return problems
}

// A listing line of check (3) is import path, "|", "err" when the package or a
// dependency does not load, "|", and the dependencies, space separated.
const canaryDepsFormat = `{{.ImportPath}}|{{if or .Error .DepsErrors}}err{{end}}|{{join .Deps " "}}`

func pathIsOrUnder(p, base string) bool {
	return p == base || strings.HasPrefix(p, base+"/")
}

// checkCanaryCmdDeps is check (3): without the tag, no command depends on a
// wholly tagged library package, and the daemon depends on nothing under
// internal/inject. The listing is of the commands, with their dependencies.
func checkCanaryCmdDeps(module, listing string) []string {
	var problems []string
	for _, line := range strings.Split(listing, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			problems = append(problems, fmt.Sprintf("unreadable listing line %q", line))
			continue
		}
		pkg, failed, deps := parts[0], parts[1], strings.Fields(parts[2])
		if !strings.HasPrefix(pkg, module+"/cmd/") {
			continue
		}
		if failed != "" {
			problems = append(problems, fmt.Sprintf("%s does not load without the tag", pkg))
		}
		for _, dep := range deps {
			for _, forbidden := range canaryForbiddenDeps {
				if pathIsOrUnder(dep, module+"/"+forbidden) {
					problems = append(problems, fmt.Sprintf("%s depends on %s without the tag", pkg, dep))
				}
			}
			if pkg == module+"/cmd/ataniqd" && pathIsOrUnder(dep, module+"/internal/inject") {
				problems = append(problems, fmt.Sprintf("%s depends on %s", pkg, dep))
			}
		}
	}
	return problems
}

func listedModules(listing string) map[string]bool {
	modules := map[string]bool{}
	for _, line := range strings.Split(listing, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			modules[line] = true
		}
	}
	return modules
}

// checkCanaryModules is check (4): the tagged listing names no module that the
// untagged listing does not.
func checkCanaryModules(untagged, tagged string) []string {
	have := listedModules(untagged)
	var extra []string
	for module := range listedModules(tagged) {
		if !have[module] {
			extra = append(extra, module)
		}
	}
	sort.Strings(extra)
	var problems []string
	for _, module := range extra {
		problems = append(problems, fmt.Sprintf("module %s is used only with the tag", module))
	}
	return problems
}

// canaryLibraryOnly returns the packages, as paths below the module, that no
// build without the tag may import by any path: the library packages of
// canaryForbiddenDeps and the ones of canaryWholePaths, which have no file
// outside the tag. The two lists name the same packages
// (TestCanaryTagForbiddenListsAgree), so a package added to one cannot be left
// out of the checks that read the other.
func canaryLibraryOnly() []string {
	var out []string
	for _, p := range canaryForbiddenDeps {
		out = append(out, strings.TrimSuffix(p, "/"))
	}
	for _, p := range canaryWholePaths {
		if p = strings.TrimSuffix(p, "/"); !strings.HasPrefix(p, "cmd/") && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// namesCanaryOnly reports whether the import path is, or is below, one of the
// packages of canaryLibraryOnly.
func namesCanaryOnly(module, importPath string) bool {
	return namesPackageOf(module, importPath, canaryLibraryOnly())
}

// namesPackageOf reports whether the import path is, or is below, one of pkgs,
// which are paths below the module.
func namesPackageOf(module, importPath string, pkgs []string) bool {
	return slices.ContainsFunc(pkgs, func(p string) bool { return pathIsOrUnder(importPath, module+"/"+p) })
}

// canarySharedImporters are the folders, besides those of canarySharedPaths,
// whose files may import the packages of canarySharedPaths when they need the
// canary or the dev launch tag: the holder's own. Each is exact: a subfolder is
// another package and is not allowed.
var canarySharedImporters = []string{"cmd/ataniq-holder"}

// canaryRefusedImports returns the packages of canaryLibraryOnly that the file
// at path p with these constraints may not import: all of them, but the ones of
// canarySharedPaths when the file needs the canary or the dev launch tag, as
// those packages do, and lies in a folder of canarySharedImporters or of
// canarySharedPaths. A dev file of the daemon, the launcher or any other
// command or library is refused the bridge and the recorder.
func canaryRefusedImports(p string, applied []constraint.Expr) []string {
	refused := canaryLibraryOnly()
	dir := path.Dir(p)
	if buildsWithout(applied, canaryTag, devLaunchTag) ||
		!slices.Contains(canarySharedImporters, dir) && !slices.Contains(canarySharedPaths, dir+"/") {
		return refused
	}
	return slices.DeleteFunc(refused, func(p string) bool { return slices.Contains(canarySharedPaths, p+"/") })
}

// canaryWaiverIdents are the names that carry the canary slice's waiver of
// assertion 10 (no qualification record): the text constant of canaryroot,
// which the start sequence, the start event, the daemon's declaration and the
// holder's state file take it from, and the two functions of the start
// sequence's canary half (internal/leadholder/sandboxstart/canary_linux.go):
// excuseQualification, the judgement that reads a not-checked assertion 10 as
// ok and never names the constant, and waiverText, which hands the constant to
// the start. The untagged core of the start sequence reaches them only through
// the neutral seams modeGate and modeJudge, so neither name is in a file built
// without the tag, its release counterpart canary_off_linux.go included.
// canaryWaiverText is the same text written out, in lower case, so that a copy
// of the constant is found as well as a use of it. A file that holds either is
// part of the waiver and must need the tag.
var canaryWaiverIdents = []string{"WaiverText", "excuseQualification", "waiverText"}

const canaryWaiverText = "assertion 10 waived"

// checkCanaryUntaggedSource is check (6), the source half of the guard on what
// a build without the tag may hold. It reads every Go file that the go command
// builds without the tag (its applied constraints are met with every other tag
// set, as buildsWithoutTag reads them, so a file that needs only the owner
// channel's tag is read too) in every folder ./... reaches, and refuses:
//
//   - an import of a package of canaryLibraryOnly, in any file, tests included
//     (a file of the holder or of the shared packages that needs the dev
//     launch tag may import the packages that build shares:
//     canaryRefusedImports).
//     Check (3) reads the dependencies of the commands, and a library that no
//     command reaches would pass it; this reads every file.
//   - a go:linkname line that names such a package: the symbol is reached with
//     no import.
//   - in a production file (not a _test.go file), the use or a copy of the
//     waiver: an identifier of canaryWaiverIdents or a string that holds
//     canaryWaiverText. The waiver is canary slice only, so code that applies
//     it, or states it, in the untagged build is an extraction of a launcher
//     that drags the waiver along. A test file may name it, to hold that it is
//     absent.
//
// The limits of a source check: a waiver written with another name and another
// text, a text assembled at run time, and a package reached only through a
// module that is not this one are not seen. Folders that ./... skips are not
// read, as in check (1).
func checkCanaryUntaggedSource(fsys fs.FS, module string) []string {
	var problems []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && skipCanaryDir(fsys, p, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || inGoSkippedDir(p) {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		_, applied, _, _ := headerConstraintsGo(string(data))
		if !buildsWithoutTag(applied) {
			return nil
		}
		problems = append(problems, canaryUntaggedFileProblems(p, data, module, canaryRefusedImports(p, applied))...)
		return nil
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// canaryUntaggedFileProblems reads one file that a build without the tag
// compiles, for checkCanaryUntaggedSource. The file may not reach refused.
func canaryUntaggedFileProblems(p string, data []byte, module string, refused []string) []string {
	file, err := parser.ParseFile(token.NewFileSet(), p, data, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return []string{fmt.Sprintf("%s: not read, so not checked: %v", p, err)}
	}
	var problems []string
	for _, imp := range file.Imports {
		ip, err := strconv.Unquote(imp.Path.Value)
		if err == nil && namesPackageOf(module, ip, refused) {
			problems = append(problems, fmt.Sprintf("%s: imports %s, which needs %s, in a build without it", p, ip, canaryTag))
		}
	}
	for _, group := range file.Comments {
		for _, c := range group.List {
			if strings.HasPrefix(c.Text, "//go:linkname ") && slices.ContainsFunc(refused, func(only string) bool {
				return strings.Contains(c.Text, module+"/"+only)
			}) {
				problems = append(problems, fmt.Sprintf("%s: a go:linkname reaches a package that needs %s: %s", p, canaryTag, c.Text))
			}
		}
	}
	if strings.HasSuffix(p, "_test.go") {
		return problems
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.Ident:
			if slices.Contains(canaryWaiverIdents, n.Name) {
				problems = append(problems, fmt.Sprintf("%s: the waiver of the canary slice (%s) is used in a build without %s", p, n.Name, canaryTag))
			}
		case *ast.BasicLit:
			if n.Kind != token.STRING {
				break
			}
			if s, err := strconv.Unquote(n.Value); err == nil && strings.Contains(strings.ToLower(s), canaryWaiverText) {
				problems = append(problems, fmt.Sprintf("%s: the text of the canary slice's waiver is in a build without %s", p, canaryTag))
			}
		}
		return true
	})
	return problems
}

// canaryGraphFormat is the listing of check (7): an import path, "|", and the
// packages it imports directly, separated by tabs (an import of a test variant
// is written "path [pkg.test]", with a space in it).
const canaryGraphFormat = "{{.ImportPath}}|{{join .Imports \"\t\"}}"

// graphName drops the " [pkg.test]" that a test variant of a package carries.
func graphName(s string) string {
	name, _, _ := strings.Cut(s, " [")
	return name
}

// checkCanaryImportGraph is check (7): in the listing of every package and its
// dependencies, tests included, built without the tag (canaryGraphFormat), no
// package of the module imports a package of canaryLibraryOnly. It reads the
// whole graph, not the commands' (check 3): a library that no command reaches,
// a test file and an import in the middle of a chain are all caught. Each
// problem names the shortest chain from a command to the importing package, or
// says that no command reaches it.
func checkCanaryImportGraph(module, listing string) []string {
	imports := map[string][]string{}
	var pkgs []string
	var problems []string
	for _, line := range strings.Split(listing, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, rest, ok := strings.Cut(line, "|")
		if !ok {
			problems = append(problems, fmt.Sprintf("unreadable listing line %q", line))
			continue
		}
		name = graphName(name)
		if _, seen := imports[name]; !seen {
			pkgs = append(pkgs, name)
			imports[name] = nil
		}
		for _, imp := range strings.Split(rest, "\t") {
			if imp = graphName(strings.TrimSpace(imp)); imp != "" && !slices.Contains(imports[name], imp) {
				imports[name] = append(imports[name], imp)
			}
		}
	}
	sort.Strings(pkgs)
	// The shortest chains from the commands: breadth first, in name order.
	parent := map[string]string{}
	var queue []string
	for _, pkg := range pkgs {
		if strings.HasPrefix(pkg, module+"/cmd/") && !strings.HasSuffix(pkg, ".test") {
			parent[pkg] = ""
			queue = append(queue, pkg)
		}
	}
	for len(queue) > 0 {
		pkg := queue[0]
		queue = queue[1:]
		next := slices.Clone(imports[pkg])
		sort.Strings(next)
		for _, imp := range next {
			if _, seen := parent[imp]; !seen {
				parent[imp] = pkg
				queue = append(queue, imp)
			}
		}
	}
	for _, pkg := range pkgs {
		if !pathIsOrUnder(pkg, module) || namesCanaryOnly(module, pkg) {
			continue
		}
		next := slices.Clone(imports[pkg])
		sort.Strings(next)
		for _, imp := range next {
			if !namesCanaryOnly(module, imp) {
				continue
			}
			chain, where := []string{pkg, imp}, "no command reaches it"
			if _, ok := parent[pkg]; ok {
				chain, where = []string{imp}, "reached from a command"
				for at := pkg; at != ""; at = parent[at] {
					chain = append([]string{at}, chain...)
				}
			}
			problems = append(problems, fmt.Sprintf("%s imports %s, which needs %s (%s): %s", pkg, imp, canaryTag, where, strings.Join(chain, " -> ")))
		}
	}
	return problems
}

// canaryClosureFormat is the listing of check (9): an import path, "|", and the
// Go files the build selects, space separated.
const canaryClosureFormat = `{{.ImportPath}}|{{join .GoFiles " "}}`

// The files of the control server's inject handler: the one of the canary and
// the dev launch build, and the one of every other build, which has no
// deliverer.
const (
	injectOnFile  = "inject_canary_linux.go"
	injectOffFile = "inject_off_linux.go"
)

// injectFiles returns the names of a list of Go files that start with inject_.
func injectFiles(goFiles string) []string {
	return slices.DeleteFunc(strings.Fields(goFiles), func(name string) bool { return !strings.HasPrefix(name, "inject_") })
}

// checkCanaryHolderRelease is check (9): the release holder holds none of the
// injection code. Its listing (go list -deps of cmd/ataniq-holder with no tag,
// canaryClosureFormat) names no package of canaryLibraryOnly and none of the
// injection library, and the control server is built with injectOffFile as its
// one inject file. Check (3) reads the packages of every command; this reads
// the files too, as the handler shares its package with release code.
func checkCanaryHolderRelease(module, listing string) []string {
	var problems []string
	served := false
	for _, line := range strings.Split(listing, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		pkg, files, ok := strings.Cut(line, "|")
		if !ok {
			problems = append(problems, fmt.Sprintf("unreadable listing line %q", line))
			continue
		}
		if namesCanaryOnly(module, pkg) || pathIsOrUnder(pkg, module+"/internal/inject") {
			problems = append(problems, fmt.Sprintf("the release holder holds %s", pkg))
		}
		if pkg == module+"/internal/leadholder/serve" {
			served = true
			if got := injectFiles(files); !slices.Equal(got, []string{injectOffFile}) {
				problems = append(problems, fmt.Sprintf("the release holder's control server is built with the inject files %q, want only %s", got, injectOffFile))
			}
		}
	}
	if !served {
		problems = append(problems, "the release holder's listing does not name the control server")
	}
	return problems
}

func yamlIndent(s string) int { return len(s) - len(strings.TrimLeft(s, " ")) }

// yamlKey finds a key at the start of a line, quoted or not and with or
// without white space before its colon, so that it can be written plain.
var yamlKey = regexp.MustCompile(`^(\s*(?:-\s+)?)["']?([A-Za-z0-9_-]+)["']?\s*:`)

// stripYAMLComment drops a whole-line comment and a trailing one that follows
// a space, and writes a quoted key plain, as YAML and GitHub read it. It is for
// the plain workflow files of this project, not for YAML in general.
func stripYAMLComment(s string) string {
	if strings.HasPrefix(strings.TrimSpace(s), "#") {
		return ""
	}
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimRight(s[:i], " ")
	}
	return yamlKey.ReplaceAllString(s, "$1$2:")
}

// workflowJobLines returns the lines of a job of a workflow file, the job key
// included, and whether there is one.
func workflowJobLines(text, name string) ([]string, bool) {
	var out []string
	inJobs, inJob := false, false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(stripYAMLComment(raw), " ")
		switch {
		case line == "":
			if inJob {
				out = append(out, raw)
			}
		case yamlIndent(line) == 0:
			inJobs = line == "jobs:"
			inJob = false
		case inJobs && yamlIndent(line) == 2:
			inJob = line == "  "+name+":"
			if inJob {
				out = append(out, raw)
			}
		case inJob:
			out = append(out, raw)
		}
	}
	return out, len(out) > 0
}

// workflowPermissions reads the permissions key at the given indent in the
// lines. It reports whether the key is there and, if it is not read-only, what
// is wrong.
func workflowPermissions(lines []string, indent int) (bool, string) {
	key := strings.Repeat(" ", indent) + "permissions:"
	for i, raw := range lines {
		line := strings.TrimRight(stripYAMLComment(raw), " ")
		if !strings.HasPrefix(line, key) {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(line, key))
		readOnly := func(entry string) string {
			name, v, _ := strings.Cut(strings.TrimSpace(entry), ":")
			if v = strings.TrimSpace(v); v != "read" && v != "none" {
				return fmt.Sprintf("permission %s is %q", strings.TrimSpace(name), v)
			}
			return ""
		}
		switch {
		case value == "read-all" || value == "{}":
			return true, ""
		case strings.HasPrefix(value, "{"):
			for _, entry := range strings.Split(strings.Trim(value, "{} "), ",") {
				if msg := readOnly(entry); msg != "" {
					return true, msg
				}
			}
			return true, ""
		case value == "":
			seen := false
			for _, next := range lines[i+1:] {
				next = stripYAMLComment(next)
				if strings.TrimSpace(next) == "" {
					continue
				}
				if yamlIndent(next) <= indent {
					break
				}
				seen = true
				if msg := readOnly(next); msg != "" {
					return true, msg
				}
			}
			if !seen {
				return true, "the permissions are empty"
			}
			return true, ""
		}
		return true, fmt.Sprintf("the permissions are %q", value)
	}
	return false, ""
}

// workflowFlowKey finds a run or uses key written inside a flow mapping
// (a step as {uses: ./x}, or a key after a comma) and captures its value.
var workflowFlowKey = regexp.MustCompile(`[{,]\s*["']?(run|uses)["']?\s*:\s*("[^"]*"|'[^']*'|[^,}]*)`)

// workflowKeyValues returns the values of a run or uses key in the lines. A
// key in a block mapping gives its value on the line, or, when the value is
// empty or a block scalar (| or >), the lines below it that are indented more
// than the key, one value per line. A key inside a flow mapping on one line
// gives its value too. Quotes around a value are dropped.
func workflowKeyValues(lines []string, key string) []string {
	var values []string
	unquote := func(v string) string { return strings.TrimSpace(strings.Trim(strings.TrimSpace(v), `"'`)) }
	for i, raw := range lines {
		line := stripYAMLComment(raw)
		for _, m := range workflowFlowKey.FindAllStringSubmatch(line, -1) {
			if m[1] == key {
				values = append(values, unquote(m[2]))
			}
		}
		trimmed := strings.TrimSpace(line)
		keyIndent := yamlIndent(line)
		if strings.HasPrefix(trimmed, "- ") {
			trimmed = strings.TrimSpace(trimmed[2:])
			keyIndent += 2
		}
		if !strings.HasPrefix(trimmed, key+":") {
			continue
		}
		value := strings.TrimSpace(strings.TrimPrefix(trimmed, key+":"))
		if value == "" || strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") {
			block := value != ""
			for _, next := range lines[i+1:] {
				t := strings.TrimSpace(next)
				if t == "" || !block && strings.HasPrefix(t, "#") {
					continue
				}
				if yamlIndent(next) <= keyIndent {
					break
				}
				values = append(values, unquote(t))
			}
			continue
		}
		values = append(values, unquote(value))
	}
	return values
}

// workflowRunCommands returns the commands of the run steps in the lines.
func workflowRunCommands(lines []string) []string { return workflowKeyValues(lines, "run") }

// workflowUses returns the actions the lines use.
func workflowUses(lines []string) []string { return workflowKeyValues(lines, "uses") }

// workflowUnreadForms returns the lines of a job written in a form that the
// readers above do not see through: a flow mapping or sequence, which can hold
// a step, a run, an if or a continue-on-error (permissions may be written as a
// flow mapping, which workflowPermissions reads), a complex or merge key, and
// an anchor, an alias or a tag at the start of a value. The lines of a block
// scalar are text, not YAML, and are not looked at.
func workflowUnreadForms(lines []string) []string {
	var out []string
	blockIndent := -1
	for _, raw := range lines {
		line := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := yamlIndent(line)
		if blockIndent >= 0 {
			if indent > blockIndent {
				continue
			}
			blockIndent = -1
		}
		for strings.HasPrefix(trimmed, "- ") {
			trimmed = strings.TrimSpace(trimmed[2:])
			indent += 2
		}
		key, value := "", trimmed
		if m := workflowPlainKey.FindStringSubmatch(trimmed); m != nil {
			key, value = m[1], strings.TrimSpace(m[2])
		}
		if strings.HasPrefix(value, "|") || strings.HasPrefix(value, ">") {
			blockIndent = indent
			continue
		}
		flow := strings.HasPrefix(value, "{") && key != "permissions" || strings.HasPrefix(value, "[")
		if flow || strings.HasPrefix(trimmed, "? ") || strings.HasPrefix(trimmed, "<<") || value != "" && strings.ContainsRune("&*!", rune(value[0])) {
			out = append(out, trimmed)
		}
	}
	return out
}

// workflowPlainKey splits a line into a plain key and the rest of the line.
var workflowPlainKey = regexp.MustCompile(`^([A-Za-z0-9_-]+):(?:\s+(.*))?$`)

// workflowLine is a line of a workflow file outside a block scalar: its key
// written plain (empty when the line does not start with a key these checks
// read), the indent of the key's mapping, and its text.
type workflowLine struct {
	key    string
	indent int
	text   string
}

// workflowLines returns the lines outside comments and block scalars. A dash
// before a key opens a mapping two columns in, as the workflow files of this
// project are written.
func workflowLines(lines []string) []workflowLine {
	var out []workflowLine
	blockIndent := -1
	for _, raw := range lines {
		line := stripYAMLComment(raw)
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		indent := yamlIndent(line)
		if blockIndent >= 0 {
			if indent > blockIndent {
				continue
			}
			blockIndent = -1
		}
		for strings.HasPrefix(trimmed, "- ") {
			trimmed = strings.TrimSpace(trimmed[2:])
			indent += 2
		}
		m := workflowPlainKey.FindStringSubmatch(trimmed)
		if m == nil {
			out = append(out, workflowLine{"", indent, trimmed})
			continue
		}
		out = append(out, workflowLine{m[1], indent, trimmed})
		if v := strings.TrimSpace(m[2]); strings.HasPrefix(v, "|") || strings.HasPrefix(v, ">") {
			blockIndent = indent
		}
	}
	return out
}

// canaryJobKeys are the only keys the test-canary job, its steps and their
// with blocks may hold, and canaryWorkflowKeys the only top-level keys of
// test.yml, which apply to that job too. Only the workflow may set env, and
// only for the test timeout, and it may set run-name, once and only to
// releaseRunNameLine, the name the release tool reads from the run of a release
// pull request (a sample workflow may omit it). Any other key (defaults, shell,
// working-directory, container, services, strategy and the like) could change
// what make test-canary does or whether it runs: make reads MAKEFLAGS from the
// environment, a custom shell need not run the script, and another working
// directory holds another Makefile. The list is flat: a key on it is allowed
// at any depth of the job.
var (
	canaryJobKeys = []string{"test-canary", "runs-on", "timeout-minutes", "permissions", "contents", "steps", "name",
		"uses", "with", "run", "persist-credentials", "fetch-depth", "fetch-tags", "go-version-file"}
	canaryWorkflowKeys = []string{"name", "run-name", "on", "permissions", "concurrency", "env", "jobs"}
)

// releaseRunNameLine is the one top-level run-name line of test.yml. It records
// the event, the pull request's base branch and its head commit in the name of
// a run that a pull request starts, and the branch name for any other event.
const releaseRunNameLine = `run-name: ${{ github.event_name == 'pull_request' && format('qargi release PR {0} into {1} at {2}', github.event.number, github.base_ref, github.event.pull_request.head.sha) || github.ref_name }}`

// checkWorkflowKeys checks the top-level keys shared by all jobs. A sample
// workflow may omit env and run-name. TestWorkflowTestTimeout requires env in
// test.yml and TestWorkflowDeclaresReleaseChecks requires run-name.
func checkWorkflowKeys(text string) (timeout string, problems []string) {
	lines := workflowLines(strings.Split(text, "\n"))
	runNames := 0
	for i, line := range lines {
		switch {
		case line.indent != 0:
		case line.key == "":
			problems = append(problems, fmt.Sprintf("test.yml: the workflow has the top-level line %q, which does not start with a key this check reads", line.text))
		case line.key == "run-name":
			runNames++
			if runNames > 1 || line.text != releaseRunNameLine {
				problems = append(problems, "test.yml: the top-level key run-name may only be the one line "+releaseRunNameLine+" once")
			}
		case line.key == "env":
			if timeout != "" || line.text != "env:" || i+1 == len(lines) ||
				lines[i+1].indent != 2 || lines[i+1].text != "TEST_TIMEOUT: 25m" ||
				(i+2 < len(lines) && lines[i+2].indent != 0) {
				problems = append(problems, "test.yml: the top-level key env may only set TEST_TIMEOUT: 25m once")
				continue
			}
			timeout = strings.TrimPrefix(lines[i+1].text, "TEST_TIMEOUT: ")
		case !slices.Contains(canaryWorkflowKeys, line.key):
			problems = append(problems, fmt.Sprintf("test.yml: the workflow has the top-level key %s, and nothing but %s is allowed", line.key, strings.Join(canaryWorkflowKeys, ", ")))
		}
	}
	return timeout, problems
}

func TestWorkflowTestTimeout(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ".github/workflows/test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	value, problems := checkWorkflowKeys(text)
	reportCanaryProblems(t, problems)
	timeout, err := time.ParseDuration(value)
	if err != nil || timeout <= 0 {
		t.Fatalf("test.yml: missing or invalid workflow TEST_TIMEOUT %q", value)
	}
	for _, name := range []string{"test", "test-canary", ownerWorkflowJob, devLaunchTestTarget} {
		job, _ := workflowJobLines(text, name)
		var limits []string
		for _, line := range workflowLines(job) {
			if line.key == "env" {
				t.Errorf("test.yml: %s must inherit the workflow environment", name)
			}
			if line.indent == 4 && line.key == "timeout-minutes" {
				limits = append(limits, strings.TrimPrefix(line.text, "timeout-minutes: "))
			}
		}
		if len(limits) != 1 {
			t.Errorf("test.yml: %s needs exactly one job timeout-minutes", name)
			continue
		}
		minutes, err := strconv.Atoi(limits[0])
		if err != nil || timeout >= time.Duration(minutes)*time.Minute {
			t.Errorf("test.yml: TEST_TIMEOUT %s must be below %s timeout-minutes %q", value, name, limits[0])
		}
	}
}

// releaseChecksPrefix starts the one comment line of test.yml that lists the
// jobs a release pull request needs, as a JSON list of strings in the order of
// the jobs. releaseTypesLine is what the pull_request trigger sets: the three
// types a bare pull_request means, and edited, so that a change of the base
// branch gives a new run with the new name.
const (
	releaseChecksPrefix = "# qargi-release-checks:"
	releaseTypesLine    = "types: [opened, synchronize, reopened, edited]"
)

// releaseCheckProblems reads a workflow the way the release tool does: the raw
// lines, so that a quoted key, a comment after a value and white space before
// a colon (which stripYAMLComment writes plain) are seen. It reports what keeps
// the checks of a release pull request from being accepted: the run name, the
// declaration of the required jobs and their keys, which are the names of their
// checks, and the types of the pull_request trigger.
func releaseCheckProblems(text string) []string {
	var problems []string
	raw := strings.Split(text, "\n")
	runNames := 0
	var decls []string
	for _, line := range raw {
		if m := yamlKey.FindStringSubmatch(line); m != nil && m[2] == "run-name" {
			runNames++
			if line != releaseRunNameLine {
				problems = append(problems, fmt.Sprintf("the run-name line %q is not exactly %q", line, releaseRunNameLine))
			}
		}
		if strings.HasPrefix(line, releaseChecksPrefix) {
			decls = append(decls, strings.TrimPrefix(line, releaseChecksPrefix))
		}
	}
	if runNames != 1 {
		problems = append(problems, fmt.Sprintf("the workflow has %d run-name lines, and exactly one is required", runNames))
	}

	var listed []string
	listOK := false
	if len(decls) != 1 {
		problems = append(problems, fmt.Sprintf("the workflow has %d lines that start with %q, and exactly one is required", len(decls), releaseChecksPrefix))
	} else {
		var items []any
		err := json.Unmarshal([]byte(decls[0]), &items)
		listOK = err == nil && items != nil
		for _, item := range items {
			s, ok := item.(string)
			listOK = listOK && ok
			listed = append(listed, s)
		}
		if !listOK {
			problems = append(problems, fmt.Sprintf("what follows %q is no JSON list of strings: %q", releaseChecksPrefix, decls[0]))
		}
	}

	var jobs []string
	inJobs, inOn, inPullRequest, hasPullRequest := false, false, false, false
	var types []string
	for _, line := range workflowLines(raw) {
		switch {
		case line.indent == 0:
			inJobs, inOn, inPullRequest = line.key == "jobs", line.key == "on", false
		case inJobs && line.indent == 2 && line.key != "":
			jobs = append(jobs, line.key)
		case inJobs && line.indent == 4 && (line.key == "name" || line.key == "strategy") && len(jobs) > 0:
			problems = append(problems, fmt.Sprintf("the job %s has the key %s, which would give its check another name than its key", jobs[len(jobs)-1], line.key))
		case inOn && line.indent == 2:
			inPullRequest = line.key == "pull_request"
			hasPullRequest = hasPullRequest || inPullRequest
		case inOn && inPullRequest && line.indent == 4 && line.key == "types":
			types = append(types, line.text)
		}
	}
	if listOK && !slices.Equal(listed, jobs) {
		problems = append(problems, fmt.Sprintf("the declared checks %q are not the job keys %q, in order", listed, jobs))
	}
	switch {
	case !hasPullRequest:
		problems = append(problems, "the workflow has no pull_request trigger written as a mapping")
	case len(types) != 1 || types[0] != releaseTypesLine:
		problems = append(problems, fmt.Sprintf("the pull_request trigger must have exactly one line %q, and has %q", releaseTypesLine, types))
	}
	return problems
}

// TestWorkflowDeclaresReleaseChecks holds the two lines the release tool needs
// from test.yml (the run name and the declaration of the jobs), the job keys
// that give the check names, and the types of the pull_request trigger.
func TestWorkflowDeclaresReleaseChecks(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), ".github/workflows/test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	reportCanaryProblems(t, releaseCheckProblems(text))

	const decl = `# qargi-release-checks: ["test", "test-canary", "test-ownerchannel", "test-devlaunch"]`
	const types = "    types: [opened, synchronize, reopened, edited]"
	for _, line := range []string{decl, releaseRunNameLine, types} {
		if strings.Count("\n"+text, "\n"+line+"\n") != 1 {
			t.Errorf("test.yml does not hold the line %q exactly once", line)
		}
	}
	for _, tc := range []struct{ name, old, new string }{
		{"no run-name", releaseRunNameLine + "\n", ""},
		{"another run-name", "qargi release PR", "release PR"},
		{"another run-name by its event", "github.event_name == 'pull_request'", "github.event_name == 'push'"},
		{"a second run-name", releaseRunNameLine + "\n", releaseRunNameLine + "\n" + releaseRunNameLine + "\n"},
		{"a quoted run-name key", "\nrun-name:", "\n\"run-name\":"},
		{"a single quoted run-name key", "\nrun-name:", "\n'run-name':"},
		{"white space before the colon of run-name", "\nrun-name:", "\nrun-name :"},
		{"a trailing comment after the run-name", releaseRunNameLine + "\n", releaseRunNameLine + " # x\n"},
		{"no declaration", decl + "\n", ""},
		{"two declarations", decl + "\n", decl + "\n" + decl + "\n"},
		{"a declaration that is no JSON list", `["test", "test-canary", "test-ownerchannel", "test-devlaunch"]`, "test, test-canary, test-ownerchannel, test-devlaunch"},
		{"a declaration with single quotes", `["test", "test-canary", "test-ownerchannel", "test-devlaunch"]`, `['test', 'test-canary', 'test-ownerchannel', 'test-devlaunch']`},
		{"a declaration with text after the list", `"test-devlaunch"]`, `"test-devlaunch"] more`},
		{"a declaration whose item is no string", `"test-devlaunch"]`, `7]`},
		{"a job missing from the list", `, "test-devlaunch"]`, "]"},
		{"a job in the list that the workflow lacks", `"test-devlaunch"]`, `"test-devlaunch", "test-other"]`},
		{"the right names in another order", `["test", "test-canary", "test-ownerchannel", "test-devlaunch"]`, `["test-canary", "test", "test-ownerchannel", "test-devlaunch"]`},
		{"a job with a name", "  test-canary:\n    runs-on", "  test-canary:\n    name: other\n    runs-on"},
		{"a job with a strategy", "  test-devlaunch:\n    runs-on", "  test-devlaunch:\n    strategy:\n      matrix:\n        x: [1]\n    runs-on"},
		{"pull_request with no types", "\n" + types, ""},
		{"pull_request with a type missing", ", edited]", "]"},
		{"pull_request with a type added", ", edited]", ", edited, labeled]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(text, tc.old) {
				t.Fatalf("test.yml lacks %q", tc.old)
			}
			got := releaseCheckProblems(strings.Replace(text, tc.old, tc.new, 1))
			if len(got) != 1 {
				t.Fatalf("problems %q, want exactly one", got)
			}
		})
	}
}

// CI relies on each test target to run doctor exactly once. A file named
// doctor must not suppress the check, and a failed check must stop all tests.
func TestCanaryTagMakeTargetWorkflowDoctor(t *testing.T) {
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(makefile)
	if !managedBuildPhonyHas(mk, "doctor") {
		t.Fatal("doctor must be phony")
	}
	data, err := os.ReadFile(filepath.Join(root(t), ".github/workflows/test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		target string
		runs   []string
		tests  int
	}{
		{"test", []string{"make -n bootstrap", "make bootstrap", "make test", "make changelog-check"}, 2},
		{"test-canary", canaryJobRuns, 1},
		{ownerMakeTarget, ownerJobRuns, 2},
		{devLaunchTestTarget, devLaunchJobRuns, 1},
	} {
		t.Run(tc.target, func(t *testing.T) {
			if rules := managedBuildRuleLines(mk, tc.target); !slices.Equal(rules, []string{tc.target + ": doctor"}) {
				t.Errorf("want doctor as sole prerequisite, got %q", rules)
			}
			job, ok := workflowJobLines(string(data), tc.target)
			if runs := workflowRunCommands(job); !ok || !slices.Equal(runs, tc.runs) {
				t.Errorf("test.yml: got %q, want %q in order", runs, tc.runs)
			}
			dir, _ := devLaunchMakeFixture(t)
			if err := os.WriteFile(filepath.Join(dir, "doctor"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			stub := testShebang + `echo "$1" >> calls
if [ "$1" = doctor ]; then exit "$DOCTOR_STATUS"; fi
`
			if err := os.WriteFile(filepath.Join(dir, "scripts/go-tool.sh"), []byte(stub), 0644); err != nil {
				t.Fatal(err)
			}
			bin := fakePath(t, "exit 10\n")
			devLaunchLinkTool(t, bin, "sort")
			for _, status := range []int{1, 0} {
				cmd := exec.Command(filepath.Join(bin, "make"), "SHELL="+testShPath, tc.target)
				cmd.Dir = dir
				cmd.Env = []string{"PATH=" + bin, "DOCTOR_STATUS=" + strconv.Itoa(status)}
				out, err := cmd.CombinedOutput()
				if (err == nil) != (status == 0) {
					t.Fatalf("doctor status %d, make returned %v\n%s", status, err, out)
				}
				calls := filepath.Join(dir, "calls")
				want := "doctor\n"
				if status == 0 {
					want += strings.Repeat("test\n", tc.tests)
				}
				if got, err := os.ReadFile(calls); err != nil || string(got) != want {
					t.Fatalf("doctor status %d, wrapper calls %q (%v), want %q", status, got, err, want)
				}
				if err := os.Remove(calls); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// canaryJobRuns are the only commands the test-canary job runs.
var canaryJobRuns = []string{"make -n bootstrap", "make bootstrap", "make test-canary"}

// canaryJobUses are the only actions the test-canary job uses. Anything else,
// a composite action of the repository included, could keep build output or
// run a tagged build.
var canaryJobUses = []string{"actions/checkout@", "actions/setup-go@"}

// canaryRunKitPath is the folder of the canary run kit. A file there may build
// with the tag, so no workflow run line may name it.
var canaryRunKitPath = regexp.MustCompile(`qualification/canary($|[^A-Za-z0-9_.-])`)

// canaryJobGuardKey finds a key that can keep a job or a step from failing,
// quoted or not. The job is refused when it holds a flow mapping, which could
// hold one (workflowUnreadForms).
var canaryJobGuardKey = regexp.MustCompile(`^["']?(if|continue-on-error)["']?\s*:`)

// checkCanaryWorkflow is check (5). Its input is every file under .github:
// the workflow files directly below .github/workflows by their file name, and
// every other file (composite actions, nested folders, anything else) by its
// path. No file names the tag, or canary-build or scratch-seat-build outside a
// comment, no run line of any file names the run kit's folder, and no file uses
// a local action outside .github. test.yml has a job test-canary that runs the make target and never
// names the tag, uses only the actions of canaryJobUses, has no if or
// continue-on-error that could keep it from failing, has read-only
// permissions, and is written in no flow style, with no complex or merge key
// and with no anchor, alias or YAML tag. The job holds only the keys of
// canaryJobKeys and test.yml only the top-level keys of canaryWorkflowKeys, so
// that no other environment, shell, default or working directory changes what the
// job's make test-canary does; a line of the job, or a top-level line of
// test.yml, that does not start with a key these checks read is refused.
//
// A text check reads lines. A run or uses key is read wherever it starts a
// line (after a dash or not), follows a brace or a comma on a line, or is
// quoted, and its value is read on its line or below it as a block scalar. The
// test-canary job also refuses every form that could hide a key from these
// readers: a flow mapping or sequence (except permissions), a complex or merge
// key, and an anchor, an alias or a YAML tag. A uses value that has one, or an
// escape, is refused in every file.
//
// The limits that remain in every file but that job are: a key spelled with
// escapes or reached only through a complex key; a flow mapping whose key and
// value are on different lines; a value split over lines inside quotes; a run
// value that is an alias of text defined elsewhere; a run line that assembles
// at run time, or spells with escapes, the text of the tag, of canary-build or
// of the run kit's folder (for example from two shell variables); and what an
// action of another repository runs once the repository is checked out, which
// is allowed outside the test-canary job.
//
// The limits that remain for the job itself are: the key lists are flat, so a
// listed key is accepted at any depth of the job and its value is read only
// where a check above names it (runs-on, timeout-minutes, name and the values
// under with are not read, and neither is the version of a listed action nor
// what that action does); the values of the top-level keys of test.yml other
// than permissions, env and run-name are not read (on and concurrency decide
// when the job starts and whether a newer run cancels it; only the types of the
// pull_request trigger of on are read, by TestWorkflowDeclaresReleaseChecks);
// a permissions value written as
// a flow mapping over several lines; and whatever acts on the job from
// outside test.yml, such as settings of the repository or the organisation,
// the runner's image and environment, and the Makefile, which check (2) reads
// only for the tag.
func checkCanaryWorkflow(files map[string]string) []string {
	var problems []string
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		var kept []string
		for _, line := range strings.Split(files[name], "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "#") {
				kept = append(kept, line)
			}
		}
		for _, target := range []string{"canary-build", "scratch-seat-build"} {
			if strings.Contains(strings.Join(kept, "\n"), target) {
				problems = append(problems, name+": names "+target)
			}
		}
		if strings.Contains(files[name], canaryTag) {
			problems = append(problems, name+": names the tag "+canaryTag)
		}
		for _, run := range workflowRunCommands(kept) {
			if canaryRunKitPath.MatchString(run) {
				problems = append(problems, fmt.Sprintf("%s: a run line names the canary run kit: %q", name, run))
			}
		}
		// A local action outside .github is a file this check does not read.
		// A value written with escapes, a tag, an anchor or an alias cannot be
		// read as a path, so it is refused too.
		for _, use := range workflowUses(kept) {
			switch {
			case strings.Contains(use, `\`) || use != "" && strings.ContainsRune("&*!", rune(use[0])):
				problems = append(problems, fmt.Sprintf("%s: uses %s, which this check cannot read as a path", name, use))
			case strings.HasPrefix(use, "./") && !strings.HasPrefix(path.Clean(use), ".github/"):
				problems = append(problems, fmt.Sprintf("%s: uses the local action %s, outside .github", name, use))
			}
		}
	}
	text, ok := files["test.yml"]
	if !ok {
		return append(problems, "test.yml: missing")
	}
	job, ok := workflowJobLines(text, "test-canary")
	if !ok {
		return append(problems, "test.yml: no job test-canary")
	}
	runs := workflowRunCommands(job)
	if !slices.Contains(runs, "make test-canary") {
		problems = append(problems, "test.yml: the test-canary job does not run make test-canary")
	}
	for _, run := range runs {
		if !slices.Contains(canaryJobRuns, run) {
			problems = append(problems, fmt.Sprintf("test.yml: the test-canary job runs %q, and nothing but %s is allowed", run, strings.Join(canaryJobRuns, ", ")))
		}
	}
	for _, use := range workflowUses(job) {
		if !slices.ContainsFunc(canaryJobUses, func(prefix string) bool { return strings.HasPrefix(use, prefix) }) {
			problems = append(problems, fmt.Sprintf("test.yml: the test-canary job uses %s, and nothing but %s is allowed", use, strings.Join(canaryJobUses, ", ")))
		}
	}
	forms := workflowUnreadForms(job)
	for _, form := range forms {
		problems = append(problems, fmt.Sprintf("test.yml: the test-canary job has %q, a form this check does not read", form))
	}
	// The job holds only listed keys, and every line of it starts with a key.
	for _, line := range workflowLines(job) {
		switch {
		case line.key == "" && !slices.Contains(forms, line.text):
			problems = append(problems, fmt.Sprintf("test.yml: the test-canary job has the line %q, which does not start with a key this check reads", line.text))
		case line.key != "" && !slices.Contains(canaryJobKeys, line.key):
			problems = append(problems, fmt.Sprintf("test.yml: the test-canary job has the key %s, and nothing but %s is allowed", line.key, strings.Join(canaryJobKeys, ", ")))
		}
	}
	_, keyProblems := checkWorkflowKeys(text)
	problems = append(problems, keyProblems...)
	for _, raw := range job {
		key := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(stripYAMLComment(raw)), "- "))
		if canaryJobGuardKey.MatchString(key) {
			problems = append(problems, fmt.Sprintf("test.yml: the test-canary job has %q, which could keep it from failing", key))
		}
	}
	found, msg := workflowPermissions(job, 4)
	if !found {
		found, msg = workflowPermissions(strings.Split(text, "\n"), 0)
		if !found {
			msg = "neither the job nor the workflow states its permissions"
		}
	}
	if msg != "" {
		problems = append(problems, "test.yml: the test-canary job is not read-only: "+msg)
	}
	return problems
}

// canaryGithubFiles reads every file under .github, the input of
// checkCanaryWorkflow: a file directly below .github/workflows by its file
// name, every other file by its path.
func canaryGithubFiles(fsys fs.FS) (map[string]string, error) {
	files := map[string]string{}
	err := fs.WalkDir(fsys, ".github", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		if path.Dir(p) == ".github/workflows" {
			p = path.Base(p)
		}
		files[p] = string(data)
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil
	}
	return files, err
}

// namesCanaryPackage reports whether a go list pattern names a wholly tagged
// package or something below one.
func namesCanaryPackage(pattern string) bool {
	p := "/" + strings.TrimPrefix(pattern, "./") + "/"
	for _, whole := range canaryWholePaths {
		if strings.Contains(p, "/"+whole) {
			return true
		}
	}
	return false
}

// canaryGoTool finds the Go executable the way the helper script does for the
// doctor: the one on PATH when it is the pinned version, else the one recorded
// by the bootstrap.
func canaryGoTool(t *testing.T) string {
	t.Helper()
	dir := root(t)
	pin, err := os.ReadFile(filepath.Join(dir, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	version := strings.TrimSpace(string(pin))
	exact := func(tool string) bool {
		cmd := exec.Command(tool, "version")
		cmd.Env = canaryGoEnv()
		out, err := cmd.Output()
		return err == nil && strings.HasPrefix(string(out), "go version go"+version+" ")
	}
	if tool, err := exec.LookPath("go"); err == nil && exact(tool) {
		return tool
	}
	record, err := os.ReadFile(filepath.Join(dir, "build", "go-toolchain"))
	if err == nil {
		lines := strings.Split(strings.TrimRight(string(record), "\n"), "\n")
		if len(lines) == 2 && lines[0] == version && filepath.IsAbs(lines[1]) && strings.HasSuffix(lines[1], "/bin/go") && exact(lines[1]) {
			return lines[1]
		}
	}
	t.Fatalf("no Go %s: run make bootstrap", version)
	return ""
}

// canaryGoEnv is the environment of the helper script: offline, no module or
// flag setting of the caller, and in particular no GOFLAGS, so that no tag
// comes in from outside.
func canaryGoEnv() []string {
	return append(os.Environ(), "GOENV=off", "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOPRIVATE=", "GONOPROXY=none", "GONOSUMDB=none", "GOTOOLCHAIN=local", "GOPROXY=off", "GOSUMDB=off")
}

// canaryGoList runs go list in the repository, offline, through goListOnce.
// Without the tag it refuses a pattern that names a wholly tagged package:
// with no Go file left, that is an error, and the checks must not depend on
// it.
func canaryGoList(t *testing.T, tagged bool, flags []string, patterns ...string) string {
	t.Helper()
	args := []string{"list"}
	if tagged {
		args = append(args, "-tags", canaryTag)
	} else {
		for _, pattern := range patterns {
			if namesCanaryPackage(pattern) {
				t.Fatalf("go list without the tag must not name the wholly tagged package %s", pattern)
			}
		}
	}
	return goListOnce(t, append(append(args, flags...), patterns...))
}

// goListed holds the output of every go list goListOnce ran, by its Go
// executable, folder and arguments.
var goListed = struct {
	sync.Mutex
	out map[string]string
}{out: map[string]string{}}

// goListOnce runs go list with the arguments in the repository, offline, once
// per test process: the guards of both tags ask for some of the same listings,
// and the repository does not change while the tests run. A failed run is not
// kept.
func goListOnce(t *testing.T, args []string) string {
	t.Helper()
	tool, dir := canaryGoTool(t), root(t)
	key := strings.Join(append([]string{tool, dir}, args...), "\x00")
	goListed.Lock()
	defer goListed.Unlock()
	if out, ok := goListed.out[key]; ok {
		return out
	}
	cmd := exec.Command(tool, args...)
	cmd.Dir = dir
	cmd.Env = canaryGoEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	goListed.out[key] = string(out)
	return string(out)
}

func reportCanaryProblems(t *testing.T, problems []string) {
	t.Helper()
	for _, p := range problems {
		t.Error(p)
	}
}

// TestCanaryTag holds the nine checks of the build tag on the repository.
func TestCanaryTag(t *testing.T) {
	dir := root(t)
	repo := os.DirFS(dir)

	t.Run("1_placement", func(t *testing.T) {
		reportCanaryProblems(t, checkCanaryPlacement(repo))
		reportCanaryProblems(t, checkCanaryNamedFiles(repo))
		// Every file of canaryRequiredFiles is there, so that a rename or a
		// removal cannot leave the list checking nothing.
		for _, p := range canaryRequiredFiles {
			if _, err := fs.Stat(repo, p); err != nil {
				t.Errorf("%s is in canaryRequiredFiles and is not in the tree: %v", p, err)
			}
		}
	})

	t.Run("2_makefile_and_scripts", func(t *testing.T) {
		makefile, err := os.ReadFile(filepath.Join(dir, "Makefile"))
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, checkMakefileTag(string(makefile)))
		reportCanaryProblems(t, checkNoCanaryTagUnder(repo, ".github", "scripts"))
		if slices.Contains(canaryMakeTargets, canaryManagedBuildTarget) {
			t.Errorf("canaryMakeTargets holds %s, whose recipe names no build tag", canaryManagedBuildTarget)
		}
	})

	t.Run("3_untagged_dependencies", func(t *testing.T) {
		module := strings.TrimSpace(canaryGoList(t, false, nil, "-m"))
		listing := canaryGoList(t, false, []string{"-e", "-f", canaryDepsFormat}, "./cmd/...")
		reportCanaryProblems(t, checkCanaryCmdDeps(module, listing))
	})

	t.Run("4_modules", func(t *testing.T) {
		flags := []string{"-deps", "-test", "-f", "{{with .Module}}{{.Path}}{{end}}"}
		untagged := canaryGoList(t, false, flags, "./...")
		tagged := canaryGoList(t, true, flags, "./...")
		reportCanaryProblems(t, checkCanaryModules(untagged, tagged))
	})

	t.Run("5_workflow", func(t *testing.T) {
		files, err := canaryGithubFiles(repo)
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, checkCanaryWorkflow(files))
	})

	t.Run("6_untagged_source", func(t *testing.T) {
		module := strings.TrimSpace(canaryGoList(t, false, nil, "-m"))
		reportCanaryProblems(t, checkCanaryUntaggedSource(repo, module))
	})

	t.Run("7_untagged_import_graph", func(t *testing.T) {
		module := strings.TrimSpace(canaryGoList(t, false, nil, "-m"))
		listing := canaryGoList(t, false, []string{"-e", "-deps", "-test", "-f", canaryGraphFormat}, "./...")
		reportCanaryProblems(t, checkCanaryImportGraph(module, listing))
	})

	t.Run("8_managed_files", func(t *testing.T) {
		reportCanaryProblems(t, checkCanaryManagedFiles(repo))
	})

	t.Run("9_holder_release_closure", func(t *testing.T) {
		module := strings.TrimSpace(canaryGoList(t, false, nil, "-m"))
		listing := canaryGoList(t, false, []string{"-deps", "-f", canaryClosureFormat}, "./cmd/ataniq-holder")
		reportCanaryProblems(t, checkCanaryHolderRelease(module, listing))
		// Each of the two tags swaps the handler, so the check above looks for
		// the file that holds it.
		for _, tag := range []string{canaryTag, devLaunchTag} {
			files := goListOnce(t, []string{"list", "-tags", tag, "-f", `{{join .GoFiles " "}}`, "./internal/leadholder/serve/"})
			if got := injectFiles(files); !slices.Equal(got, []string{injectOnFile}) {
				t.Errorf("with %s the control server is built with the inject files %q, want only %s", tag, got, injectOnFile)
			}
		}
	})
}

func goSource(header string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(header + "\n\npackage x\n")}
}

// The constraint lines of the sample Go files. They are built from strings so
// that no line of this file starts with a constraint.
const (
	hdrTagged  = "//go:build linux && ataniq_canary"
	hdrNegated = "//go:build linux && !ataniq_canary"
	hdrPlain   = "//go:build linux"
	hdrShared  = "//go:build " + devLaunchSharedExpr
	// The old style lines, alone or after a go:build line.
	hdrPlusTagged = "// +build linux,ataniq_canary"
	hdrPlusPlain  = "// +build linux"
)

func TestCanaryTagPlacementCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		bad   []string // paths named by the problems
	}{
		{"no tagged file", fstest.MapFS{"cmd/x/main.go": goSource(hdrPlain), "go.mod": {Data: []byte("module m\n")}}, nil},
		{"empty tree", fstest.MapFS{}, nil},
		{"a tagged file in an allowed folder", fstest.MapFS{
			"cmd/ataniqd/canary.go":          goSource(hdrTagged),
			"cmd/ataniq-holder/canary.go":    goSource(hdrTagged),
			"internal/leaddaemon/deep/x.go":  goSource(hdrTagged),
			"internal/leadholder/serve/x.go": goSource(hdrTagged),
		}, nil},
		{"a tagged file in a wholly tagged package", fstest.MapFS{
			"internal/leadcanary/a.go":                  goSource(hdrTagged),
			"internal/leadcanary/sub/a_test.go":         goSource(hdrTagged),
			"internal/leadholder/sandboxstart/a.go":     goSource(hdrTagged),
			"internal/leadholder/injectbridge/a.go":     goSource(hdrShared),
			"internal/leadholder/screenrec/a_test.go":   goSource(hdrShared),
			"internal/leadholder/canaryroot/a.go":       goSource(hdrTagged),
			"cmd/ataniq-canary/main.go":                 goSource(hdrTagged),
			"cmd/ataniq-canary-standin/main.go":         goSource(hdrTagged),
			"cmd/ataniq-canary-standin/main_test.go":    goSource(hdrTagged),
			"internal/leadholder/serve/untagged_one.go": goSource(hdrPlain),
		}, nil},
		{"a tagged file in the wrong place", fstest.MapFS{
			"internal/other/x.go":         goSource(hdrTagged),
			"cmd/ataniqx/main.go":         goSource(hdrTagged),
			"internal/leadholder/x.go":    goSource(hdrTagged),
			"internal/leadholder/serve/x": &fstest.MapFile{Data: []byte("not go")},
		}, []string{"internal/other/x.go", "cmd/ataniqx/main.go", "internal/leadholder/x.go"}},
		{"a test file in the wrong place", fstest.MapFS{"internal/other/x_test.go": goSource(hdrTagged)}, []string{"internal/other/x_test.go"}},
		{"only the two named pack tests may use the tag", fstest.MapFS{
			"packs/all/hookrender_test.go":            goSource("//go:build ataniq_canary"),
			"packs/all/policy_delivery_linux_test.go": goSource(hdrTagged),
			"packs/all/policy_delivery_test.go":       goSource(hdrTagged),
			"packs/all/policy_delivery_linux.go":      goSource(hdrTagged),
		}, []string{"packs/all/policy_delivery_test.go", "packs/all/policy_delivery_linux.go"}},
		{"a negated mention counts as naming", fstest.MapFS{
			"internal/other/x.go":            goSource(hdrNegated),
			"internal/leadholder/serve/x.go": goSource(hdrNegated),
		}, []string{"internal/other/x.go"}},
		{"an untagged file in a wholly tagged package", fstest.MapFS{
			"internal/leadcanary/a.go":           goSource(hdrTagged),
			"internal/leadcanary/sub/b.go":       goSource(hdrPlain),
			"internal/leadholder/screenrec/c.go": goSource(""),
			"cmd/ataniq-canary/main_test.go":     goSource(hdrPlain),
		}, []string{"internal/leadcanary/sub/b.go", "internal/leadholder/screenrec/c.go", "cmd/ataniq-canary/main_test.go"}},
		{"the sandbox start is no longer wholly tagged", fstest.MapFS{
			"internal/leadholder/sandboxstart/run.go":          goSource(hdrPlain),
			"internal/leadholder/sandboxstart/run_test.go":     goSource(hdrPlain),
			"internal/leadholder/sandboxstart/canary_linux.go": goSource(hdrTagged),
			"internal/leadholder/sandboxstart/canary_off.go":   goSource(hdrNegated),
		}, nil},
		{"a negated file in a wholly tagged package", fstest.MapFS{
			"internal/leadholder/injectbridge/a.go": goSource(hdrNegated),
		}, []string{"internal/leadholder/injectbridge/a.go"}},
		{"a package shared with the dev launch build has the shared constraint alone", fstest.MapFS{
			"internal/leadholder/injectbridge/a.go":      goSource(hdrTagged),
			"internal/leadholder/injectbridge/b_test.go": goSource("//go:build linux && ataniq_canary && ataniq_devlaunch"),
			"internal/leadholder/injectbridge/c.go":      goSource("//go:build ataniq_canary || ataniq_devlaunch"),
			"internal/leadholder/injectbridge/d.go":      goSource("//go:build linux && ataniq_devlaunch"),
			"internal/leadholder/screenrec/a.go":         goSource(hdrShared + " || darwin"),
			"internal/leadholder/screenrec/b.go":         goSource("//go:build linux && (ataniq_canary || ataniq_devlaunch || ataniq_ownerchannel)"),
			"internal/leadholder/screenrec/c_test.go":    goSource(hdrPlain),
			"internal/leadholder/screenrec/d.go":         goSource(hdrShared),
		}, []string{"internal/leadholder/injectbridge/a.go", "internal/leadholder/injectbridge/b_test.go",
			"internal/leadholder/injectbridge/c.go", "internal/leadholder/injectbridge/d.go", "internal/leadholder/screenrec/a.go",
			"internal/leadholder/screenrec/b.go", "internal/leadholder/screenrec/c_test.go"}},
		{"a file that must need the canary tag may not have the shared constraint", fstest.MapFS{
			"internal/leadcanary/a.go":            goSource(hdrShared),
			"internal/leadholder/canaryroot/a.go": goSource(hdrShared),
			"internal/mirror/import.go":           goSource(hdrShared),
		}, []string{"internal/leadcanary/a.go", "internal/leadholder/canaryroot/a.go", "internal/mirror/import.go"}},
		{"a constraint that does not require the tag", fstest.MapFS{
			"internal/leadholder/canaryroot/a.go": goSource("//go:build linux || ataniq_canary"),
		}, []string{"internal/leadholder/canaryroot/a.go"}},
		{"the folder name is matched whole", fstest.MapFS{
			"cmd/ataniq-canary-extra/main.go":    goSource(hdrPlain),
			"internal/leadcanaryx/a.go":          goSource(hdrPlain),
			"internal/leadholder/serve/x.go":     goSource(hdrTagged),
			"cmd/ataniq-canary-standin/main.go":  goSource(hdrTagged),
			"cmd/ataniq-canary-standin2/main.go": goSource(hdrTagged),
		}, []string{"cmd/ataniq-canary-standin2/main.go"}},
		{"a string that mentions the tag is not a constraint", fstest.MapFS{
			"tests/canary_x_test.go": &fstest.MapFile{Data: []byte("package tests\n\nconst tag = \"ataniq_canary\"\n\n// //go:build linux && ataniq_canary\n")},
			"internal/other/x.go":    &fstest.MapFile{Data: []byte("package x\n\n//go:build ataniq_canary\n")},
		}, nil},
		{"a constraint after a license comment", fstest.MapFS{
			"internal/other/x.go": &fstest.MapFile{Data: []byte("/* license\n//go:build ataniq_canary\n*/\n\n// Copyright\n" + hdrTagged + "\n\npackage x\n")},
		}, []string{"internal/other/x.go"}},
		{"the top-level build folder and another module are not read", fstest.MapFS{
			"build/x.go":               goSource(hdrTagged),
			"build/sub/x.go":           goSource(hdrTagged),
			".tool/worktrees/w/go.mod": {Data: []byte("module m\n")},
			".tool/worktrees/w/internal/leadcanary/a.go":     goSource(hdrTagged),
			".tool/worktrees/w/internal/other/x.go":          goSource(hdrTagged),
			"internal/leadcanary/testdata/untagged_input.go": goSource(""),
			"internal/_old/plain.go":                         goSource(hdrPlain),
		}, nil},
		// Go builds a package in testdata or in a dot or underscore folder when
		// something imports it, but ./... and make test-canary skip it, so its
		// tests would never run.
		{"a tagged file in a folder Go skips", fstest.MapFS{
			"internal/other/testdata/x.go":   goSource(hdrTagged),
			".hidden/x.go":                   goSource(hdrTagged),
			"internal/_old/x.go":             goSource(hdrTagged),
			"internal/leadcanary/_impl/x.go": goSource(hdrTagged),
			"internal/leadcanary/.impl/x.go": goSource(hdrTagged),
		}, []string{".hidden/x.go", "internal/_old/x.go", "internal/leadcanary/.impl/x.go", "internal/leadcanary/_impl/x.go", "internal/other/testdata/x.go"}},
		// A tagged package under internal/_x that a tagged package imports is
		// built by every tagged binary, and make test-canary would not run it.
		{"a tagged package that a tagged package imports, in an underscore folder", fstest.MapFS{
			"internal/leadcanary/b.go": &fstest.MapFile{Data: []byte(hdrTagged + "\n\npackage b\n\nimport _ \"example.test/m/internal/_x\"\n")},
			"internal/_x/x.go":         goSource(hdrTagged),
			"internal/_x/x_test.go":    goSource(hdrTagged),
		}, []string{"internal/_x/x.go", "internal/_x/x_test.go"}},
		// A nested checkout in a folder ./... skips holds its own module,
		// which is not read.
		{"a nested checkout with tagged code", fstest.MapFS{
			"go.mod":                                    {Data: []byte("module m\n")},
			"internal/leadcanary/a.go":                  goSource(hdrTagged),
			".tool/worktrees/w/go.mod":                  {Data: []byte("module m\n")},
			".tool/worktrees/w/internal/other/x.go":     goSource(hdrTagged),
			".tool/worktrees/w/internal/_x/x.go":        goSource(hdrTagged),
			"scratch/checkout/go.mod":                   {Data: []byte("module m\n")},
			"scratch/checkout/internal/leadcanary/a.go": goSource(hdrPlain),
		}, nil},
		// A module that ./... and make test-canary reach, such as a directory
		// replacement, is built into the binaries and read; a folder named
		// go.mod is no module, in a skipped folder or not.
		{"a module make test-canary reaches, and a folder named go.mod", fstest.MapFS{
			"go.mod":                            {Data: []byte("module m\n")},
			"third_party/patched/p/go.mod":      {Data: []byte("module p\n")},
			"third_party/patched/p/x.go":        goSource(hdrTagged),
			"internal/evil/go.mod/README":       {Data: []byte("x\n")},
			"internal/evil/x.go":                goSource(hdrTagged),
			".tool/worktrees/w/go.mod/README":   {Data: []byte("x\n")},
			".tool/worktrees/w/internal/x/x.go": goSource(hdrTagged),
		}, []string{".tool/worktrees/w/internal/x/x.go", "internal/evil/x.go", "third_party/patched/p/x.go"}},
		{"an old style line is read", fstest.MapFS{
			"internal/other/x.go": goSource("// +build ataniq_canary"),
		}, []string{"internal/other/x.go"}},
		// The go command applies the go:build line alone when a file has one
		// and the plus build lines only otherwise.
		{"a plus build line that the go command ignores", fstest.MapFS{
			"cmd/ataniq-canary-standin/main.go": goSource(hdrPlain + "\n" + hdrPlusTagged),
			"internal/leadcanary/a.go":          goSource(hdrPlain + "\n" + hdrPlusTagged),
			"internal/leadcanary/b.go":          goSource(hdrTagged + "\n" + hdrPlusPlain),
		}, []string{"cmd/ataniq-canary-standin/main.go", "internal/leadcanary/a.go"}},
		// Wherever a file names the tag, it does so in a go:build line: a plus
		// build line alone is refused outside the wholly tagged paths too, where
		// it would be read or not by the go command as the blank line and the
		// block comments decide.
		{"a plus build line alone naming the tag", fstest.MapFS{
			"internal/leaddaemon/a.go":       goSource(hdrPlusTagged),
			"internal/leaddaemon/b.go":       goSource(hdrPlusPlain),
			"internal/leadholder/serve/c.go": goSource(hdrPlusPlain),
			"internal/leadholder/serve/d.go": goSource(hdrPlusTagged),
			"cmd/ataniqd/e.go":               goSource(hdrPlain + "\n" + hdrPlusTagged),
			"cmd/ataniq-holder/f.go":         goSource(hdrTagged + "\n" + hdrPlusPlain),
		}, []string{"cmd/ataniqd/e.go", "internal/leaddaemon/a.go", "internal/leadholder/serve/d.go"}},
		// The go command does not read a plus build line that no blank line
		// follows, so the file builds without the tag.
		{"a plus build line that no blank line follows", fstest.MapFS{
			"internal/leaddaemon/canary_q2.go": &fstest.MapFile{Data: []byte(hdrPlusTagged + "\npackage leaddaemon\n")},
			"cmd/ataniqd/canary_q3.go":         &fstest.MapFile{Data: []byte("/* c */\n" + hdrPlusTagged + "\n\npackage main\n")},
			"cmd/ataniqd/canary_ok.go":         &fstest.MapFile{Data: []byte(hdrTagged + "\npackage main\n")},
		}, []string{"cmd/ataniqd/canary_q3.go", "internal/leaddaemon/canary_q2.go"}},
		// The header ends at the code that follows a block comment on its line,
		// so a line after that is no constraint, and a wholly tagged file that
		// has no constraint before it does not require the tag.
		{"a go:build line after code that follows a block comment", fstest.MapFS{
			"internal/leadcanary/a.go": &fstest.MapFile{Data: []byte("/* c */ package leadcanary\n" + hdrTagged + "\n")},
			"internal/leadcanary/b.go": &fstest.MapFile{Data: []byte("/* c\n*/ package leadcanary\n" + hdrTagged + "\n")},
			"internal/leadcanary/c.go": &fstest.MapFile{Data: []byte("/* c */ // note\n" + hdrTagged + "\n\npackage leadcanary\n")},
			"internal/leaddaemon/v.go": &fstest.MapFile{Data: []byte("/* c */ package leaddaemon\n" + hdrTagged + "\n")},
			"internal/leadcanary/d.go": &fstest.MapFile{Data: []byte("/* c */ /* d */\n" + hdrTagged + "\n\npackage leadcanary\n")},
			"internal/leadcanary/e.go": &fstest.MapFile{Data: []byte("/* c\nd */\n" + hdrTagged + "\n\npackage leadcanary\n")},
		}, []string{"internal/leadcanary/a.go", "internal/leadcanary/b.go"}},
		{"a plus build line alone in a wholly tagged package", fstest.MapFS{
			"internal/leadcanary/a.go":          goSource(hdrPlusTagged),
			"internal/leadcanary/b.go":          goSource(hdrPlusPlain),
			"cmd/ataniq-canary-standin/main.go": goSource(hdrPlusTagged),
			"internal/leadcanary/c.go":          goSource(hdrTagged),
		}, []string{"cmd/ataniq-canary-standin/main.go", "internal/leadcanary/a.go", "internal/leadcanary/b.go"}},
		// The go command reads a plus build line only when a blank line follows
		// it and no block comment comes before it, and in these packages a plus
		// build line is not enough either way.
		{"a plus build line that the go command does not read in a wholly tagged package", fstest.MapFS{
			"internal/leadcanary/a.go":          &fstest.MapFile{Data: []byte(hdrPlusTagged + "\npackage a\n")},
			"internal/leadcanary/b.go":          &fstest.MapFile{Data: []byte("/* license */\n" + hdrPlusTagged + "\n\npackage a\n")},
			"cmd/ataniq-canary-standin/main.go": &fstest.MapFile{Data: []byte(hdrPlusTagged + "\npackage main\n")},
		}, []string{"cmd/ataniq-canary-standin/main.go", "internal/leadcanary/a.go", "internal/leadcanary/b.go"}},
		{"two go:build lines, one naming the tag", fstest.MapFS{
			"internal/leadcanary/a.go": goSource(hdrTagged + "\n" + hdrPlain),
			"internal/leadcanary/b.go": goSource(hdrPlain + "\n" + hdrPlain),
		}, []string{"internal/leadcanary/a.go", "internal/leadcanary/b.go"}},
		// Only the top-level build folder holds build output.
		{"a build folder below the top level is a package", fstest.MapFS{
			"internal/leadcanary/build/b.go":  goSource(hdrPlain),
			"internal/other/build/b.go":       goSource(hdrTagged),
			"internal/leadcanary/build/ok.go": goSource(hdrTagged),
			"build/x.go":                      goSource(hdrTagged),
		}, []string{"internal/leadcanary/build/b.go", "internal/other/build/b.go"}},
		{"an unreadable constraint that names the tag", fstest.MapFS{
			"internal/other/x.go": goSource("//go:build ataniq_canary &&"),
		}, []string{"internal/other/x.go"}},
		{"the required files carry the tag", fstest.MapFS{
			"internal/mirror/import.go":      goSource(hdrTagged),
			"internal/mirror/import_test.go": goSource(hdrTagged),
			"internal/mirror/mirror.go":      goSource(hdrPlain),
		}, nil},
		{"a required file without its constraint", fstest.MapFS{
			"internal/mirror/import.go":      goSource(""),
			"internal/mirror/import_test.go": goSource(hdrPlain),
			"internal/mirror/mirror.go":      goSource(hdrPlain),
		}, []string{"internal/mirror/import.go", "internal/mirror/import_test.go"}},
		{"a required file with a plus build line, or an or, or a negation", fstest.MapFS{
			"internal/mirror/import.go":      goSource(hdrPlusTagged),
			"internal/mirror/import_test.go": goSource("//go:build linux && ataniq_canary || darwin"),
		}, []string{"internal/mirror/import.go", "internal/mirror/import_test.go"}},
		{"a required file negated", fstest.MapFS{
			"internal/mirror/import.go": goSource(hdrNegated),
		}, []string{"internal/mirror/import.go"}},
		{"a file of the same name elsewhere is not required", fstest.MapFS{
			"internal/other/import.go": goSource(hdrPlain),
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := checkCanaryPlacement(tc.files)
			var got []string
			for _, p := range problems {
				got = append(got, strings.SplitN(p, ":", 2)[0])
			}
			sort.Strings(got)
			want := slices.Clone(tc.bad)
			sort.Strings(want)
			if !slices.Equal(got, want) {
				t.Fatalf("problems for %v, want %v:\n%s", got, want, strings.Join(problems, "\n"))
			}
		})
	}
}

// canaryCorrectTree is a tree as the slice leaves it: the wholly tagged
// packages, a helper package for the tests of one of them, and tagged files
// beside untagged ones in the packages that also build without the tag, with
// a nested checkout of the same tree under a hidden tool folder.
func TestCanaryTagNamedFilesCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		bad   []string // paths named by the problems
	}{
		{"empty tree", fstest.MapFS{}, nil},
		{"tagged files and their counterparts", fstest.MapFS{
			"cmd/ataniq-holder/canary_linux.go":            goSource(hdrTagged),
			"cmd/ataniq-holder/canary_x_test.go":           goSource(hdrTagged),
			"cmd/ataniqd/canary_off_linux.go":              goSource(hdrNegated),
			"internal/leaddaemon/canary_off_linux_test.go": goSource(hdrNegated),
			"internal/leadholder/serve/canary_y.go":        goSource(hdrTagged),
		}, nil},
		{"the file with no constraint on purpose", fstest.MapFS{
			"cmd/ataniqd/canary_imports_test.go":         goSource(""),
			"internal/leaddaemon/canary_imports_test.go": goSource(""),
		}, nil},
		{"a test file weakened to linux", fstest.MapFS{
			"cmd/ataniq-holder/canary_a_test.go": goSource(hdrPlain),
		}, []string{"cmd/ataniq-holder/canary_a_test.go"}},
		{"a source file weakened to linux", fstest.MapFS{
			"internal/leaddaemon/canary_a.go": goSource(hdrPlain),
		}, []string{"internal/leaddaemon/canary_a.go"}},
		{"a file with no constraint", fstest.MapFS{
			"cmd/ataniqd/canary_b.go":                    goSource(""),
			"internal/leadholder/serve/canary_c_test.go": goSource(""),
		}, []string{"cmd/ataniqd/canary_b.go", "internal/leadholder/serve/canary_c_test.go"}},
		{"a plus build line alone does not count", fstest.MapFS{
			"cmd/ataniqd/canary_d.go": goSource(hdrPlusTagged),
		}, []string{"cmd/ataniqd/canary_d.go"}},
		{"a negated file that is not a counterpart", fstest.MapFS{
			"cmd/ataniqd/canary_e.go": goSource(hdrNegated),
		}, []string{"cmd/ataniqd/canary_e.go"}},
		{"a counterpart that does not forbid the tag", fstest.MapFS{
			"cmd/ataniqd/canary_off_a.go":      goSource(hdrPlain),
			"cmd/ataniqd/canary_off_b.go":      goSource(hdrTagged),
			"cmd/ataniqd/canary_off_c.go":      goSource(""),
			"cmd/ataniqd/canary_off_d_test.go": goSource(hdrNegated),
		}, []string{"cmd/ataniqd/canary_off_a.go", "cmd/ataniqd/canary_off_b.go", "cmd/ataniqd/canary_off_c.go"}},
		{"an or that lets the file build without the tag", fstest.MapFS{
			"cmd/ataniqd/canary_f.go": goSource("//go:build linux && ataniq_canary || darwin"),
		}, []string{"cmd/ataniqd/canary_f.go"}},
		{"other names and other folders are not read", fstest.MapFS{
			"cmd/ataniqd/main_linux.go":        goSource(hdrPlain),
			"cmd/ataniqd/xcanary_g.go":         goSource(hdrPlain),
			"cmd/ataniqd/canary_h.txt":         &fstest.MapFile{Data: []byte("x")},
			"internal/other/canary_i.go":       goSource(hdrPlain),
			"cmd/ataniqd/testdata/canary_j.go": goSource(hdrPlain),
		}, nil},
		{"a subfolder is read", fstest.MapFS{
			"internal/leaddaemon/sub/canary_k.go": goSource(hdrPlain),
		}, []string{"internal/leaddaemon/sub/canary_k.go"}},
		{"a sandbox start file weakened to linux", fstest.MapFS{
			"internal/leadholder/sandboxstart/canary_x.go":          goSource(hdrPlain),
			"internal/leadholder/sandboxstart/canary_off_x.go":      goSource(hdrPlain),
			"internal/leadholder/sandboxstart/canary_linux.go":      goSource(hdrTagged),
			"internal/leadholder/sandboxstart/canary_off_linux.go":  goSource(hdrNegated),
			"internal/leadholder/sandboxstart/canary_run_test.go":   goSource(hdrTagged),
			"internal/leadholder/sandboxstart/run.go":               goSource(hdrPlain),
			"internal/leadholder/sandboxstart/canary_off_y_test.go": goSource(hdrTagged),
		}, []string{"internal/leadholder/sandboxstart/canary_x.go", "internal/leadholder/sandboxstart/canary_off_x.go",
			"internal/leadholder/sandboxstart/canary_off_y_test.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := checkCanaryNamedFiles(tc.files)
			var got []string
			for _, p := range problems {
				got = append(got, strings.SplitN(p, ":", 2)[0])
			}
			sort.Strings(got)
			want := slices.Clone(tc.bad)
			sort.Strings(want)
			if !slices.Equal(got, want) {
				t.Errorf("problems for %v, want %v: %q", got, want, problems)
			}
		})
	}
}

// TestCanaryTagManagedFilesCheck runs check (8) on small trees: a file of the
// managed path names neither tag, whatever the form of its constraint.
func TestCanaryTagManagedFilesCheck(t *testing.T) {
	const (
		hdrOwner        = "//go:build linux && ataniq_ownerchannel"
		hdrOwnerNegated = "//go:build linux && !ataniq_ownerchannel"
		hdrBoth         = "//go:build linux && ataniq_canary && ataniq_ownerchannel"
	)
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		bad   []string // paths named by the problems, one per problem
	}{
		{"empty tree", fstest.MapFS{}, nil},
		{"untagged managed files pass", fstest.MapFS{
			"internal/leaddaemon/managed_linux.go":              goSource(hdrPlain),
			"internal/leaddaemon/managed_linux_test.go":         goSource(hdrPlain),
			"internal/leaddaemon/controlgate_linux.go":          goSource(hdrPlain),
			"internal/leaddaemon/admin_linux.go":                goSource(""),
			"internal/leaddaemon/router_linux.go":               goSource(hdrPlain),
			"internal/leaddaemon/router_linux_test.go":          goSource(hdrPlain),
			"internal/leaddaemon/seatgate_listen_linux.go":      goSource(hdrPlain),
			"internal/leaddaemon/seatgate_listen_linux_test.go": goSource(hdrPlain),
			"cmd/ataniqd/managed_flags_linux.go":                goSource(hdrPlain + "\n" + hdrPlusPlain),
			"cmd/ataniqd/admin_linux.go":                        goSource("//go:build linux && !windows"),
			"cmd/ataniq-holder/managed_linux.go":                goSource(hdrPlain),
			"internal/leadholder/sandboxstart/managed_x.go":     goSource(hdrPlain),
		}, nil},
		{"canary tag refused", fstest.MapFS{
			"internal/leaddaemon/managed_linux.go":          goSource(hdrTagged),
			"cmd/ataniqd/admin_linux_test.go":               goSource(hdrTagged),
			"internal/leaddaemon/sub/controlgate_linux.go":  goSource(hdrTagged),
			"cmd/ataniq-holder/managed_linux.go":            goSource(hdrPlusTagged),
			"internal/leadholder/serve/router_linux_x.go":   goSource(hdrPlain + "\n" + hdrPlusTagged),
			"internal/leadholder/sandboxstart/managed_y.go": goSource("//go:build linux || ataniq_canary"),
		}, []string{"internal/leaddaemon/managed_linux.go", "cmd/ataniqd/admin_linux_test.go",
			"internal/leaddaemon/sub/controlgate_linux.go", "cmd/ataniq-holder/managed_linux.go",
			"internal/leadholder/serve/router_linux_x.go", "internal/leadholder/sandboxstart/managed_y.go"}},
		{"owner tag refused", fstest.MapFS{
			"internal/leaddaemon/seatgate_listen_linux.go": goSource(hdrOwner),
			"cmd/ataniqd/managed_run_linux.go":             goSource(hdrOwner),
			"internal/leaddaemon/admin_linux.go":           goSource(hdrBoth),
		}, []string{"internal/leaddaemon/seatgate_listen_linux.go", "cmd/ataniqd/managed_run_linux.go",
			"internal/leaddaemon/admin_linux.go", "internal/leaddaemon/admin_linux.go"}},
		{"negated tag refused", fstest.MapFS{
			"internal/leaddaemon/managed_linux.go":     goSource(hdrNegated),
			"cmd/ataniqd/controlgate_linux.go":         goSource(hdrOwnerNegated),
			"cmd/ataniq-holder/managed_off_linux.go":   goSource(hdrNegated),
			"internal/leaddaemon/router_linux_test.go": goSource("//go:build !ataniq_canary"),
		}, []string{"internal/leaddaemon/managed_linux.go", "cmd/ataniqd/controlgate_linux.go",
			"cmd/ataniq-holder/managed_off_linux.go", "internal/leaddaemon/router_linux_test.go"}},
		{"other names and folders not read", fstest.MapFS{
			"internal/other/managed_linux.go":            goSource(hdrTagged),
			"cmd/ataniq-canary/admin_linux.go":           goSource(hdrTagged),
			"cmd/ataniqd/xmanaged_linux.go":              goSource(hdrTagged),
			"cmd/ataniqd/canary_router_linux.go":         goSource(hdrTagged),
			"internal/leaddaemon/router.go":              goSource(hdrTagged),
			"internal/leaddaemon/seatgate_linux.go":      goSource(hdrOwner),
			"internal/leaddaemon/managed_linux.txt":      &fstest.MapFile{Data: []byte(hdrTagged)},
			"cmd/ataniqd/testdata/managed_linux.go":      goSource(hdrTagged),
			"internal/leaddaemon/_old/admin_linux.go":    goSource(hdrTagged),
			"internal/leadholder/screenrec/managed_a.go": goSource(hdrTagged),
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := checkCanaryManagedFiles(tc.files)
			var got []string
			for _, p := range problems {
				got = append(got, strings.SplitN(p, ":", 2)[0])
			}
			sort.Strings(got)
			want := slices.Clone(tc.bad)
			sort.Strings(want)
			if !slices.Equal(got, want) {
				t.Errorf("problems for %v, want %v: %q", got, want, problems)
			}
		})
	}
}

func canaryCorrectTree() map[string]string {
	tagged := hdrTagged + "\n\npackage x\n"
	plain := "package x\n"
	files := map[string]string{
		"go.mod":                                           "module example.test/m\n",
		"internal/leadcanary/a.go":                         tagged,
		"internal/leadcanary/a_test.go":                    tagged,
		"internal/leadcanary/standin/a.go":                 tagged,
		"internal/leadcanary/standin/a_test.go":            tagged,
		"internal/leadcanary/provision/a.go":               tagged,
		"internal/leadcanary/provision/a_test.go":          tagged,
		"internal/leadcanary/provision/provisiontest/a.go": tagged,
		"internal/leadholder/canaryroot/a.go":              tagged,
		"internal/leadholder/sandboxstart/a.go":            hdrPlain + "\n\npackage x\n",
		"internal/leadholder/sandboxstart/a_test.go":       hdrPlain + "\n\npackage x\n",
		"internal/leadholder/sandboxstart/canary_linux.go": tagged,
		"internal/leadholder/sandboxstart/canary_off.go":   hdrNegated + "\n\npackage x\n",
		"internal/leadholder/injectbridge/a.go":            hdrShared + "\n\npackage x\n",
		"cmd/ataniq-canary/main.go":                        tagged,
		"cmd/ataniq-canary-standin/main.go":                tagged,
		"cmd/ataniq-canary-standin/main_test.go":           tagged,
		"internal/leadholder/eventlog/a.go":                plain,
		"tests/a_test.go":                                  plain,
	}
	for _, dir := range []string{"internal/leadholder/serve", "internal/leaddaemon", "cmd/ataniqd", "cmd/ataniq-holder"} {
		files[dir+"/a.go"] = plain
		files[dir+"/b.go"] = hdrPlain + "\n\npackage x\n"
		files[dir+"/canary.go"] = tagged
		files[dir+"/canary_test.go"] = tagged
	}
	for name, content := range maps.Clone(files) {
		if name != "tests/a_test.go" {
			files[".tool/worktrees/w/"+name] = content
		}
	}
	return files
}

// A correct tree passes the placement check, read from a temporary folder, and
// make test-canary (below) lists exactly its tagged packages.
func TestCanaryTagCorrectTree(t *testing.T) {
	dir := t.TempDir()
	for name, content := range canaryCorrectTree() {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	reportCanaryProblems(t, checkCanaryPlacement(os.DirFS(dir)))
}

const goodMakefile = `.PHONY: test test-canary

# A comment.
VAR = value

test: doctor
	@sh scripts/go-tool.sh test ./...

# The tagged run.
test-canary: doctor
	@pkgs=$$(grep -rl 'ataniq_canary' .); \
	sh scripts/go-tool.sh test -tags ataniq_canary $${pkgs:-./tests/}

canary-build: doctor
	@sh scripts/go-tool.sh build -tags ataniq_canary ./cmd/ataniq-canary
`

// The go command applies a plus build line only when a blank line follows it
// before anything else and no block comment comes before it. Placement still
// reads every line that names the tag, and the applied list is what a file is
// built by.
func TestCanaryTagHeaderConstraints(t *testing.T) {
	for _, tc := range []struct {
		name       string
		data       string
		all        int
		applied    int
		hasGoBuild bool
	}{
		{"a plus build line, a blank line, the package", hdrPlusTagged + "\n\npackage a\n", 1, 1, false},
		{"a plus build line then the package", hdrPlusTagged + "\npackage a\n", 1, 0, false},
		{"a plus build line, a blank line, a doc comment", hdrPlusTagged + "\n\n// Package a.\npackage a\n", 1, 1, false},
		{"a plus build line then a comment then a blank line", hdrPlusTagged + "\n// A comment.\n\npackage a\n", 1, 1, false},
		{"a plus build line after a line comment", "// A comment.\n" + hdrPlusTagged + "\n\npackage a\n", 1, 1, false},
		{"a block comment before a plus build line", "/* license */\n" + hdrPlusTagged + "\n\npackage a\n", 1, 0, false},
		{"a multi-line block comment before a plus build line", "/* license\n*/\n" + hdrPlusTagged + "\n\npackage a\n", 1, 0, false},
		{"a plus build line, a blank line, a block comment", hdrPlusTagged + "\n\n/* license */\npackage a\n", 1, 1, false},
		{"a plus build line then a block comment", hdrPlusTagged + "\n/* license */\n\npackage a\n", 1, 0, false},
		{"a tab after the plus build line", "// +build\tlinux,ataniq_canary\n\npackage a\n", 1, 1, false},
		{"a go:build line needs no blank line", hdrTagged + "\npackage a\n", 1, 1, true},
		{"a go:build line wins over a plus build line", hdrPlain + "\n" + hdrPlusTagged + "\n\npackage a\n", 2, 1, true},
		{"no constraint", "package a\n", 0, 0, false},
		{"code after a block comment ends the header", "/* c */ package a\n" + hdrTagged + "\n", 0, 0, false},
		{"code after a multi-line block comment ends the header", "/* c\n*/ package a\n" + hdrTagged + "\n", 0, 0, false},
		{"a line comment after a block comment is no constraint", "/* c */ " + hdrTagged + "\n\npackage a\n", 0, 0, false},
		{"a block comment closed on its line, a constraint below", "/* c */\n" + hdrTagged + "\n\npackage a\n", 1, 1, true},
		{"two block comments on a line", "/* c */ /* d */\n" + hdrTagged + "\n\npackage a\n", 1, 1, true},
		{"a block comment that closes then opens again", "/* c\n*/ /* d\n*/\n" + hdrTagged + "\n\npackage a\n", 1, 1, true},
		{"a byte order mark before a go:build line", "\uFEFF" + hdrTagged + "\n\npackage a\n", 1, 1, true},
		{"a byte order mark before a plus build line", "\uFEFF" + hdrPlusTagged + "\n\npackage a\n", 1, 1, false},
		{"a go:build line of an assembly file", hdrTagged + "\n\n#include \"textflag.h\"\n", 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			all, applied, hasGoBuild, bad := headerConstraintsGo(tc.data)
			if len(all) != tc.all || len(applied) != tc.applied || hasGoBuild != tc.hasGoBuild || len(bad) != 0 {
				t.Fatalf("all %d, applied %d, go:build %v, bad %v; want %d, %d, %v", len(all), len(applied), hasGoBuild, bad, tc.all, tc.applied, tc.hasGoBuild)
			}
		})
	}
}

func TestCanaryTagMakefileCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		bad  []int // line numbers
	}{
		{"no mention", ".PHONY: test\n\ntest: doctor\n\t@sh scripts/go-tool.sh test ./...\n", nil},
		{"empty", "", nil},
		{"the two targets", goodMakefile, nil},
		{"after a blank line and a comment in the recipe", "test-canary: doctor\n\t@true\n\n# note\n\t@echo ataniq_canary\n", nil},
		{"in another target", "test: doctor\n\t@sh scripts/go-tool.sh test -tags ataniq_canary ./...\n", []int{2}},
		{"in the other target's continued line", "test: doctor\n\t@true; \\\n\techo ataniq_canary\n", []int{3}},
		{"in a continuation that does not start with a tab", "test-canary: doctor\n\t@true; \\\necho ataniq_canary\n\n.PHONY: all\n", nil},
		{"in a comment", "# the ataniq_canary tag\ntest-canary:\n\t@true\n", []int{1}},
		{"in the phony line", ".PHONY: test-canary ataniq_canary\n", []int{1}},
		{"in a variable", "TAG = ataniq_canary\n", []int{1}},
		{"in a prerequisite line", "test-canary: ataniq_canary\n\t@true\n", []int{1}},
		{"in a recipe that follows a variable", "test-canary:\n\t@true\nX = 1\n\t@echo ataniq_canary\n", []int{4}},
		{"in a recipe after the allowed target ended", "test-canary:\n\t@true\n\ntest:\n\t@echo ataniq_canary\n", []int{5}},
		{"in a rule of several targets", "test-canary test:\n\t@echo ataniq_canary\n", []int{2}},
		{"in a variable that continues", "X = a \\\n\tataniq_canary\ntest-canary:\n\t@true\n", []int{2}},
		// No other target may run the tagged ones, and no other file may hold a
		// target that builds with the tag.
		{"a prerequisite of another target", "test: doctor test-canary\n\t@true\n", []int{1}},
		{"a prerequisite of the build target", "release-build: canary-build\n\t@true\n", []int{1}},
		{"a recipe that calls a tagged target", "test: doctor\n\t@$(MAKE) canary-build\n", []int{2}},
		{"a recipe that calls the other tagged target", "test: doctor\n\t@make -C . test-canary\n", []int{2}},
		{"a tagged target that runs the other", "test-canary: doctor\n\t@$(MAKE) canary-build\n", []int{2}},
		{"a tagged target that depends on the other", "test-canary: canary-build\n\t@true\n", []int{1}},
		{"a call that also names the tag is one problem", "test-canary: doctor\n\t@$(MAKE) canary-build ataniq_canary\n", []int{2}},
		{"a variable that names a tagged target", "T = test-canary\n", []int{1}},
		{"an include", "include canary.mk\n", []int{1}},
		{"an include that may be missing", "-include canary.mk\n", []int{1}},
		{"a silent include", "sinclude canary.mk\n", []int{1}},
		{"an indented include", "ifdef X\n  include canary.mk\nendif\n", []int{2}},
		{"names that only look like an include", "includedir = x\nINCLUDES = y\n", nil},
		{"the targets in comments and a continued phony line", ".PHONY: test \\\n\ttest-canary\n# test-canary and canary-build\n", nil},
		{"a name that only contains a tagged target's", "test-canary-x: doctor\n\t@true\nmy-canary-build:\n\t@true\n", nil},
		// The daemon built with the pair of tags: its recipe may name the tag,
		// and no other line may name the target.
		{"the pair build", "scratch-seat-build: doctor\n\t@mkdir -p build/scratch-seat\n\t@sh scripts/go-tool.sh build -tags ataniq_ownerchannel,ataniq_canary -trimpath -o build/scratch-seat/ataniqd ./cmd/ataniqd\n", nil},
		{"the pair build in the phony line and a comment", ".PHONY: test scratch-seat-build\n# scratch-seat-build is the owner's\n", nil},
		{"the pair build's recipe shared with another target", "scratch-seat-build other: doctor\n\t@sh scripts/go-tool.sh build -tags ataniq_ownerchannel,ataniq_canary ./cmd/ataniqd\n", []int{2}},
		{"a prerequisite of another target names the pair build", "release: doctor scratch-seat-build\n\t@true\n", []int{1}},
		{"a recipe that calls the pair build", "test: doctor\n\t@$(MAKE) scratch-seat-build\n", []int{2}},
		{"the canary build runs the pair build", "canary-build: doctor\n\t@$(MAKE) scratch-seat-build\n", []int{2}},
		{"the pair build depends on the canary build", "scratch-seat-build: canary-build\n\t@true\n", []int{1}},
		{"a variable that names the pair build", "T = scratch-seat-build\n", []int{1}},
		{"a name that only contains the pair build's", "my-scratch-seat-build: doctor\n\t@true\nscratch-seat-builds:\n\t@true\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []int
			for _, p := range checkMakefileTag(tc.text) {
				var n int
				if _, err := fmt.Sscanf(p, "Makefile:%d:", &n); err != nil {
					t.Fatalf("problem %q: %v", p, err)
				}
				got = append(got, n)
			}
			if !slices.Equal(got, tc.bad) {
				t.Fatalf("lines %v, want %v", got, tc.bad)
			}
		})
	}
}

// TestCanaryTagManagedBuildRecipe seeds checkMakefileTag with the rule of
// make managed-build: its recipe names no build tag, and a tag of any name, a
// -tags flag in either form and a GOFLAGS assignment are each one problem, on
// its own line, with the words of managed-build and not the canary tag's.
func TestCanaryTagManagedBuildRecipe(t *testing.T) {
	const rule = "managed-build: doctor\n"
	const build = "\t@sh scripts/go-tool.sh build "
	const rest = "-trimpath -o build/managed/ataniqd ./cmd/ataniqd\n"
	const want = "the recipe of managed-build names a build tag"
	managed := rule + "\t@mkdir -p build/managed\n" +
		"\t@sh scripts/go-tool.sh build -trimpath -o build/managed/ataniqd ./cmd/ataniqd\n" +
		"\t@CGO_ENABLED=0 GOOS=linux GOARCH=amd64 sh scripts/go-tool.sh build -trimpath -o build/managed/ataniq-probe ./cmd/ataniq-probe\n"
	for _, tc := range []struct {
		name string
		text string
		bad  []int // line numbers
	}{
		{"the_managed_build", managed, nil},
		{"canary_tag", rule + build + "-tags " + canaryTag + " " + rest, []int{2}},
		{"owner_tag", rule + build + "-tags " + ownerTag + " " + rest, []int{2}},
		{"dev_tag", rule + build + "-tags ataniq_" + "devlaunch " + rest, []int{2}},
		{"tags_flag", rule + build + "-tags=netgo " + rest, []int{2}},
		{"goflags", rule + "\t@GOFLAGS=-mod=mod sh scripts/go-tool.sh build " + rest, []int{2}},
		{"continued_line", rule + "\t@true; \\\n\techo " + canaryTag + "\n", []int{3}},
		{"shared_with_canary_build", "managed-build canary-build: doctor\n" + build + "-tags " + canaryTag + " " + rest, []int{2}},
		{"longer_name", "managed-build-x: doctor\n" + build + "-tags netgo " + rest, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problems := checkMakefileTag(tc.text)
			var got []int
			for _, p := range problems {
				var n int
				if _, err := fmt.Sscanf(p, "Makefile:%d:", &n); err != nil {
					t.Fatalf("problem %q: %v", p, err)
				}
				got = append(got, n)
				if !strings.Contains(p, want) {
					t.Errorf("problem %q does not hold %q", p, want)
				}
			}
			if !slices.Equal(got, tc.bad) {
				t.Fatalf("lines %v, want %v: %q", got, tc.bad, problems)
			}
		})
	}
}

func TestCanaryTagNoMentionUnderCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		bad   []string
	}{
		{"neither folder exists", fstest.MapFS{"Makefile": {Data: []byte("x")}}, nil},
		{"clean folders", fstest.MapFS{"scripts/a.sh": {Data: []byte("echo\n")}, ".github/workflows/test.yml": {Data: []byte("name: test\n")}}, nil},
		{"a script names the tag", fstest.MapFS{"scripts/a.sh": {Data: []byte("go test -tags ataniq_canary\n")}}, []string{"scripts/a.sh"}},
		{"a workflow comment names the tag", fstest.MapFS{".github/workflows/x.yml": {Data: []byte("# ataniq_canary\n")}}, []string{".github/workflows/x.yml"}},
		{"a deep file names the tag", fstest.MapFS{".github/actions/y/action.yml": {Data: []byte("x: ataniq_canary\n")}}, []string{".github/actions/y/action.yml"}},
		{"another folder may", fstest.MapFS{"docs/a.md": {Data: []byte("ataniq_canary\n")}}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, p := range checkNoCanaryTagUnder(tc.files, ".github", "scripts") {
				got = append(got, strings.SplitN(p, ":", 2)[0])
			}
			if !slices.Equal(got, tc.bad) {
				t.Fatalf("problems for %v, want %v", got, tc.bad)
			}
		})
	}
}

func TestCanaryTagDependencyCheck(t *testing.T) {
	const m = "example.test/m"
	line := func(pkg, failed string, deps ...string) string {
		return pkg + "|" + failed + "|" + strings.Join(deps, " ") + "\n"
	}
	for _, tc := range []struct {
		name    string
		listing string
		want    int
	}{
		{"no command", "", 0},
		{"commands with ordinary dependencies", line(m+"/cmd/ataniqd", "", "fmt", m+"/internal/leaddaemon", m+"/internal/leadholder/serve") +
			line(m+"/cmd/ataniq-holder", "", m+"/internal/leadholder/eventlog"), 0},
		{"a packages that is not a command is not checked", line(m+"/internal/x", "", m+"/internal/leadcanary"), 0},
		{"a command that needs leadcanary", line(m+"/cmd/ataniq-intake", "", m+"/internal/leadcanary"), 1},
		{"a command that needs a package below leadcanary", line(m+"/cmd/ataniq-intake", "", m+"/internal/leadcanary/preflight"), 1},
		{"each of the three below leadholder", line(m+"/cmd/a", "", m+"/internal/leadholder/screenrec") +
			line(m+"/cmd/b", "", m+"/internal/leadholder/injectbridge") +
			line(m+"/cmd/c", "", m+"/internal/leadholder/canaryroot"), 3},
		{"the sandbox start is no longer canary only", line(m+"/cmd/a", "", m+"/internal/leadholder/sandboxstart") +
			line(m+"/cmd/ataniq-holder", "", m+"/internal/leadholder/sandboxstart", m+"/internal/leadholder/serve"), 0},
		{"a package with a similar name", line(m+"/cmd/a", "", m+"/internal/leadcanaryx", m+"/internal/leadholder/sandboxstarter"), 0},
		{"the daemon needs the injection library", line(m+"/cmd/ataniqd", "", m+"/internal/inject"), 1},
		{"the daemon needs a package of it", line(m+"/cmd/ataniqd", "", m+"/internal/inject/deliver"), 1},
		{"another command may need it", line(m+"/cmd/ataniq-holder", "", m+"/internal/inject"), 0},
		{"the daemon and a package with a similar name", line(m+"/cmd/ataniqd", "", m+"/internal/injectbridge"), 0},
		{"a command that does not load", line(m+"/cmd/a", "err"), 1},
		{"an unreadable line", "garbage\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkCanaryCmdDeps(m, tc.listing); len(got) != tc.want {
				t.Fatalf("%d problems, want %d: %v", len(got), tc.want, got)
			}
		})
	}
}

func TestCanaryTagModuleCheck(t *testing.T) {
	for _, tc := range []struct {
		name             string
		untagged, tagged string
		want             []string
	}{
		{"both empty", "", "", nil},
		{"the same", "a\nb\n\n", "b\n\na\n", nil},
		{"fewer with the tag", "a\nb\n", "a\n", nil},
		{"one more with the tag", "a\n", "a\nz\n", []string{"module z is used only with the tag"}},
		{"two more, in order", "a\n", "y\nz\na\n", []string{"module y is used only with the tag", "module z is used only with the tag"}},
		{"nothing without, something with", "", "z\n", []string{"module z is used only with the tag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkCanaryModules(tc.untagged, tc.tagged)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%v, want %v", got, tc.want)
			}
		})
	}
}

const goodWorkflow = `# Runs the tests.
name: test

on:
  pull_request:

permissions:
  contents: read

jobs:
  test:
    runs-on: ubuntu-24.04
    steps:
      - uses: actions/checkout@v4
      - run: make test
  test-canary:
    runs-on: ubuntu-24.04
    timeout-minutes: 30
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v4
        with:
          persist-credentials: false
      - uses: actions/setup-go@v5
        with:
          go-version-file: .go-version
      - run: make -n bootstrap
      - run: make bootstrap
      - run: make test-canary
`

func TestCanaryTagWorkflowCheck(t *testing.T) {
	edit := func(old, new string) map[string]string {
		if !strings.Contains(goodWorkflow, old) {
			t.Fatalf("the sample workflow lacks %q", old)
		}
		return map[string]string{"test.yml": strings.Replace(goodWorkflow, old, new, 1)}
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		bad   bool
	}{
		{"the sample", map[string]string{"test.yml": goodWorkflow}, false},
		{"the workflow test timeout", edit("\njobs:", "\nenv:\n  TEST_TIMEOUT: 25m\njobs:"), false},
		{"make flags beside the timeout", edit("\njobs:", "\nenv:\n  TEST_TIMEOUT: 25m\n  MAKEFLAGS: n\njobs:"), true},
		{"the run name of a release pull request", edit("name: test\n", "name: test\n"+releaseRunNameLine+"\n"), false},
		{"another run name", edit("name: test\n", "name: test\nrun-name: test\n"), true},
		{"the run name twice", edit("name: test\n", "name: test\n"+releaseRunNameLine+"\n"+releaseRunNameLine+"\n"), true},
		{"a disabled timeout", edit("\njobs:", "\nenv:\n  TEST_TIMEOUT: 0\njobs:"), true},
		{"another workflow without the tag", map[string]string{"test.yml": goodWorkflow, "other.yml": "name: other\n"}, false},
		{"a comment that names the tag in the sample is caught by the tag check", edit("# Runs the tests.", "# ataniq_canary"), true},
		{"the tag in a step", edit("- run: make test-canary", "- run: sh scripts/go-tool.sh test -tags ataniq_canary ./..."), true},
		{"no test.yml", map[string]string{"other.yml": "name: other\n"}, true},
		{"no job", map[string]string{"test.yml": strings.Replace(goodWorkflow, "  test-canary:", "  other:", 1)}, true},
		{"the job does not run the target", edit("      - run: make test-canary\n", ""), true},
		{"another workflow runs canary-build", map[string]string{"test.yml": goodWorkflow, "release.yml": "jobs:\n  b:\n    steps:\n      - run: make canary-build\n"}, true},
		{"the first job runs canary-build", edit("- run: make test\n", "- run: make canary-build\n"), true},
		{"a comment that names canary-build is not a run", map[string]string{"test.yml": goodWorkflow, "x.yml": "# make canary-build is for people\nname: x\n"}, false},
		{"an extra step", edit("      - run: make bootstrap\n", "      - run: make bootstrap\n      - run: make test-patched\n"), true},
		{"a block run with an extra command", edit("      - run: make bootstrap\n", "      - run: |\n          make bootstrap\n          make canary-build\n"), true},
		{"a block run with the allowed commands", edit("      - run: make bootstrap\n", "      - run: |\n          make bootstrap\n"), false},
		{"duplicate doctor", edit("      - run: make test-canary\n", "      - run: make doctor\n      - run: make test-canary\n"), true},
		{"an artifact upload", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: actions/upload-artifact@v4\n"), true},
		{"a cache save", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: actions/cache@v4\n"), true},
		{"a cache save action", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: actions/cache/save@v4\n"), true},
		{"a cache restore is not on the list", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: actions/cache/restore@v4\n"), true},
		{"an action that is not on the list", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: some-org/ship@v1\n"), true},
		{"a composite action of the repository", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - uses: ./.github/actions/b\n"), true},
		{"a reusable workflow as the job", edit("    timeout-minutes: 30\n    permissions", "    uses: ./.github/workflows/other.yml\n    permissions"), true},
		{"the actions on the list at another version", edit("actions/setup-go@v5", "actions/setup-go@v6"), false},
		{"an action that only starts like one on the list", edit("actions/setup-go@v5", "actions/setup-go-x@v5"), true},
		{"an upload in a composite action that the job does not use", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - uses: actions/upload-artifact@v4\n"}, false},
		{"a composite action that runs canary-build", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - run: make canary-build\n      shell: sh\n"}, true},
		{"a composite action that names the tag", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - run: go build -tags ataniq_canary ./...\n      shell: sh\n"}, true},
		{"a composite action that only mentions canary-build in a comment", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "# not canary-build\nruns:\n  using: composite\n  steps: []\n"}, false},
		{"a file that is not yaml names canary-build", map[string]string{"test.yml": goodWorkflow, ".github/scripts/ship.sh": "make canary-build\n"}, true},
		{"another workflow runs scratch-seat-build", map[string]string{"test.yml": goodWorkflow, "release.yml": "jobs:\n  b:\n    steps:\n      - run: make scratch-seat-build\n"}, true},
		{"the first job runs scratch-seat-build", edit("- run: make test\n", "- run: make scratch-seat-build\n"), true},
		{"a composite action that runs scratch-seat-build", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - run: make scratch-seat-build\n      shell: sh\n"}, true},
		{"a file that is not yaml names scratch-seat-build", map[string]string{"test.yml": goodWorkflow, ".github/scripts/ship.sh": "make scratch-seat-build\n"}, true},
		{"a comment that names scratch-seat-build is not a run", map[string]string{"test.yml": goodWorkflow, "x.yml": "# make scratch-seat-build is for the owner\nname: x\n"}, false},
		{"another workflow names the tag", map[string]string{"test.yml": goodWorkflow, "other.yml": "# ataniq_canary\n"}, true},
		{"a quoted if on the job", edit("    timeout-minutes: 30\n    permissions", "    'if': always()\n    permissions"), true},
		{"a quoted continue-on-error on a step of the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n        \"continue-on-error\": true\n"), true},
		// A quoted key is the plain key to YAML and to GitHub, and white space
		// may come before the colon.
		{"a quoted permissions key that writes", edit("    permissions:\n      contents: read\n    steps", "    'permissions': write-all\n    steps"), true},
		{"a double quoted permissions key that writes", edit("    permissions:\n      contents: read\n    steps", "    \"permissions\": write-all\n    steps"), true},
		{"a permissions key with a space before the colon that writes", edit("    permissions:\n      contents: read\n    steps", "    permissions : write-all\n    steps"), true},
		{"a quoted permissions key that is read-only", edit("    permissions:\n      contents: read\n    steps", "    'permissions':\n      'contents': read\n    steps"), false},
		{"a quoted permission that writes", edit("      contents: read\n    steps", "      'contents': write\n    steps"), true},
		{"a quoted job key", edit("  test-canary:", "  \"test-canary\":"), false},
		{"a quoted run key that runs the run kit in another workflow", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - 'run': sh qualification/canary/run/build.sh\n"}, true},
		{"a double quoted run key with a space before the colon", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - \"run\" : sh qualification/canary/run/build.sh\n"}, true},
		{"a quoted run key with a block value that runs the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - 'run': |\n          sh qualification/canary/run/build.sh\n"}, true},
		{"a quoted run key that is not the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - 'run': make test\n"}, false},
		{"a quoted run key in the job that is not on the list", edit("      - run: make bootstrap\n", "      - run: make bootstrap\n      - \"run\": sh qualification/canary/run/ship.sh\n"), true},
		{"a quoted run key in the job that is on the list", edit("      - run: make bootstrap\n", "      - 'run': make bootstrap\n"), false},
		{"a quoted run key in a composite action that runs the run kit", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - 'run': sh qualification/canary/x.sh\n      shell: sh\n"}, true},
		{"a quoted uses key for an action that is not on the list", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - 'uses': actions/cache@v4\n"), true},
		// A local action or a run line in a form other than a block key.
		{"a local action in a flow mapping step", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {uses: ./tools/ship}\n"}, true},
		{"a local action after a comma in a flow mapping", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {name: ship, uses: \"./tools/ship\"}\n"}, true},
		{"a local action in a flow sequence of steps", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n    steps: [{uses: './tools/ship'}]\n"}, true},
		{"a local action in a flow mapping under a quoted key", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {'uses' : ./tools/ship}\n"}, true},
		{"a local action under .github in a flow mapping", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {uses: ./.github/actions/b}\n"}, false},
		{"an action of another repository in a flow mapping", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {uses: some-org/ship@v1}\n"}, false},
		{"a local action in a folded block scalar", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: >-\n          ./tools/ship\n"}, true},
		{"a local action in a literal block scalar", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: |\n          ./tools/ship\n"}, true},
		{"a local action on the line below its key", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses:\n          ./tools/ship\n"}, true},
		{"a local action under .github in a block scalar", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: >-\n          ./.github/actions/b\n"}, false},
		{"a local action written with escapes", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: \"\\x2e/tools/ship\"\n"}, true},
		{"a local action that is an alias", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: *ship\n"}, true},
		{"a local action with a YAML tag", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: !!str ./tools/ship\n"}, true},
		{"a run kit run line in a flow mapping", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {run: sh qualification/canary/run/build.sh}\n"}, true},
		{"a run kit run line after a comma in a flow mapping", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {shell: sh, 'run': \"sh qualification/canary/run/build.sh\"}\n"}, true},
		{"a run kit run line on the line below its key", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - run:\n          sh qualification/canary/run/build.sh\n"}, true},
		{"a run line in a flow mapping that is not the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - {run: make test}\n"}, false},
		// The test-canary job holds only listed keys and test.yml only listed
		// top-level keys: each of these would keep make test-canary from
		// running while the job stays green.
		{"make flags in the job's environment", edit("    timeout-minutes: 30\n", "    timeout-minutes: 30\n    env:\n      MAKEFLAGS: n\n"), true},
		{"make flags in the workflow's environment", edit("\npermissions:\n  contents: read\n", "\nenv:\n  MAKEFLAGS: n\npermissions:\n  contents: read\n"), true},
		{"a shell that runs nothing on the step", edit("      - run: make test-canary\n", "      - run: make test-canary\n        shell: true {0}\n"), true},
		{"a default shell of the workflow", edit("\npermissions:\n  contents: read\n", "\ndefaults:\n  run:\n    shell: true {0}\npermissions:\n  contents: read\n"), true},
		{"a working directory with another Makefile", edit("      - run: make test-canary\n", "      - run: make test-canary\n        working-directory: .github/fake\n"), true},
		{"a quoted shell key on the step", edit("      - run: make test-canary\n", "      - run: make test-canary\n        'shell' : true {0}\n"), true},
		{"a shell key spelled with an escape on the step", edit("      - run: make test-canary\n", "      - run: make test-canary\n        \"sh\\x65ll\": true {0}\n"), true},
		{"an environment key spelled with an escape in the workflow", edit("\npermissions:\n  contents: read\n", "\n\"\\x65nv\":\n  MAKEFLAGS: n\npermissions:\n  contents: read\n"), true},
		{"a key of the job in another case", edit("    timeout-minutes: 30\n", "    timeout-minutes: 30\n    Env:\n      MAKEFLAGS: n\n"), true},
		{"a container on the job", edit("    timeout-minutes: 30\n", "    timeout-minutes: 30\n    container: some-org/image\n"), true},
		{"a step of the job with a name", edit("      - run: make test-canary\n", "      - name: the tagged tests\n        run: make test-canary\n"), false},
		{"an environment on the first job is not this job's", edit("      - run: make test\n", "      - run: make test\n        env:\n          X: y\n"), false},
		// The test-canary job is held to the forms the readers see through.
		{"a flow mapping step in the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - {uses: actions/checkout@v4}\n"), true},
		{"a flow mapping step that runs in the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - {run: make doctor}\n"), true},
		{"a flow mapping step that guards the job", edit("      - run: make test-canary\n", "      - {if: always(), run: make test-canary}\n"), true},
		{"a flow mapping step with a local action in the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - {uses: ./tools/ship}\n"), true},
		{"a flow sequence of steps in the job", edit("    steps:\n      - uses: actions/checkout@v4\n        with:\n          persist-credentials: false\n      - uses: actions/setup-go@v5\n        with:\n          go-version-file: .go-version\n      - run: make -n bootstrap\n      - run: make bootstrap\n      - run: make test-canary\n", "    steps: [{run: make test-canary}]\n"), true},
		{"a flow mapping that holds the guard keys", edit("      - uses: actions/checkout@v4\n        with:\n          persist-credentials: false\n", "      - uses: actions/checkout@v4\n        with: {persist-credentials: false}\n"), true},
		{"a complex key in the job", edit("    timeout-minutes: 30\n", "    timeout-minutes: 30\n    ? if\n    : always()\n"), true},
		{"a merge key in the job", edit("    timeout-minutes: 30\n", "    timeout-minutes: 30\n    <<: *guard\n"), true},
		{"an alias in the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n      - *extra\n"), true},
		{"an anchor in the job", edit("      - run: make bootstrap\n", "      - run: &d make bootstrap\n"), true},
		{"a YAML tag in the job", edit("      - run: make bootstrap\n", "      - run: !!str make bootstrap\n"), true},
		{"permissions written as a flow mapping stay allowed", edit("    permissions:\n      contents: read\n    steps", "    permissions: {contents: read}\n    steps"), false},
		{"a local action outside .github in another workflow", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: ./tools/ship\n"}, true},
		{"a local action at the root in another workflow", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: ./\n"}, true},
		{"a quoted local action outside .github under a quoted key", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - 'uses': \"./tools/ship\"\n"}, true},
		{"a local action that leaves .github", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: ./.github/../tools/ship\n"}, true},
		{"a local action outside .github in a composite action", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - uses: ./tools/ship\n"}, true},
		{"a local action under .github in another workflow", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: ./.github/actions/b\n"}, false},
		{"an action of another repository in another workflow", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - uses: some-org/ship@v1\n"}, false},
		{"continue-on-error on the job", edit("    timeout-minutes: 30\n    permissions", "    continue-on-error: true\n    permissions"), true},
		{"if on the job", edit("    timeout-minutes: 30\n    permissions", "    if: always()\n    permissions"), true},
		{"if on a step of the job", edit("      - run: make test-canary\n", "      - if: always()\n        run: make test-canary\n"), true},
		{"continue-on-error on a step of the job", edit("      - run: make test-canary\n", "      - run: make test-canary\n        continue-on-error: true\n"), true},
		{"if and continue-on-error in the first job are not this job's", edit("      - run: make test\n", "      - if: github.event_name == 'push'\n        continue-on-error: true\n        run: make test\n"), false},
		{"a run line that runs a file of the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - run: sh qualification/canary/build.sh\n"}, true},
		{"a block run line that runs a file of the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - run: |\n          cd .\n          ./qualification/canary/run/x\n"}, true},
		{"a run line that enters the folder of the run kit", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - run: cd qualification/canary\n"}, true},
		{"a run line in a composite action that runs the run kit", map[string]string{"test.yml": goodWorkflow, ".github/actions/b/action.yml": "runs:\n  using: composite\n  steps:\n    - run: sh qualification/canary/x.sh\n      shell: sh\n"}, true},
		{"the run kit named in a comment or a path filter is not a run line", map[string]string{"test.yml": goodWorkflow, "other.yml": "# qualification/canary/x\non:\n  push:\n    paths:\n      - qualification/canary/**\n"}, false},
		{"a folder that only starts like the run kit's", map[string]string{"test.yml": goodWorkflow, "other.yml": "jobs:\n  b:\n    steps:\n      - run: sh qualification/canary-notes/x.sh\n"}, false},
		{"an artifact upload in the first job is not this job's", edit("      - run: make test\n", "      - run: make test\n      - uses: actions/upload-artifact@v4\n"), false},
		{"write permission", edit("      contents: read\n    steps", "      contents: write\n    steps"), true},
		{"a second permission that writes", edit("      contents: read\n    steps", "      contents: read\n      packages: write\n    steps"), true},
		{"permissions of none", edit("      contents: read\n    steps", "      contents: none\n    steps"), false},
		{"permissions of read-all", edit("    permissions:\n      contents: read\n    steps", "    permissions: read-all\n    steps"), false},
		{"permissions of write-all", edit("    permissions:\n      contents: read\n    steps", "    permissions: write-all\n    steps"), true},
		{"permissions inline", edit("    permissions:\n      contents: read\n    steps", "    permissions: {contents: read}\n    steps"), false},
		{"permissions inline that write", edit("    permissions:\n      contents: read\n    steps", "    permissions: {contents: read, id-token: write}\n    steps"), true},
		{"permissions inherited from a read-only workflow", edit("    permissions:\n      contents: read\n    steps", "    steps"), false},
		{"permissions inherited from a workflow that writes", map[string]string{"test.yml": strings.NewReplacer("    permissions:\n      contents: read\n    steps", "    steps", "\npermissions:\n  contents: read\n", "\npermissions:\n  contents: write\n").Replace(goodWorkflow)}, true},
		{"permissions stated nowhere", map[string]string{"test.yml": strings.NewReplacer("    permissions:\n      contents: read\n    steps", "    steps", "\npermissions:\n  contents: read\n", "\n").Replace(goodWorkflow)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := tc.files
			problems := checkCanaryWorkflow(files)
			if (len(problems) > 0) != tc.bad {
				t.Fatalf("problems %v, want bad=%v", problems, tc.bad)
			}
		})
	}
}

func TestCanaryTagUnreadForms(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
		want []string
	}{
		{"block forms only", "    runs-on: x\n    permissions:\n      contents: read\n    steps:\n      - uses: a@v1\n        with:\n          k: v\n      - run: ${{ x }}\n", nil},
		{"permissions as a flow mapping", "    permissions: {contents: read}\n", nil},
		{"the lines of a block scalar are text", "      - run: |\n          { make doctor; }\n          [ -f x ] && *.go\n      - run: make x\n", nil},
		{"a folded block scalar", "      - run: >-\n          {a}\n    name: x\n", nil},
		{"text after the block scalar is read again", "      - run: |\n          a\n      - {run: b}\n", []string{"{run: b}"}},
		{"a flow step", "      - {uses: ./x}\n", []string{"{uses: ./x}"}},
		{"a flow sequence", "    steps: [a, b]\n", []string{"steps: [a, b]"}},
		{"a flow sequence entry", "      - [a]\n", []string{"[a]"}},
		{"a flow mapping value", "        with: {a: b}\n", []string{"with: {a: b}"}},
		{"a complex key", "    ? if\n", []string{"? if"}},
		{"a merge key", "    <<: *x\n", []string{"<<: *x"}},
		{"an anchor", "    a: &x b\n", []string{"a: &x b"}},
		{"an alias", "      - *x\n", []string{"*x"}},
		{"a YAML tag", "    a: !!str b\n", []string{"a: !!str b"}},
		{"a comment", "    # {a: b}\n    a: b # [c]\n", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := workflowUnreadForms(strings.Split(tc.text, "\n"))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%q, want %q", got, tc.want)
			}
		})
	}
}

func TestCanaryTagGithubFiles(t *testing.T) {
	files, err := canaryGithubFiles(fstest.MapFS{
		".github/workflows/test.yml":         {Data: []byte("a")},
		".github/workflows/nested/other.yml": {Data: []byte("b")},
		".github/actions/b/action.yml":       {Data: []byte("c")},
		".github/CODEOWNERS":                 {Data: []byte("d")},
		"docs/x.md":                          {Data: []byte("e")},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"test.yml":                           "a",
		".github/workflows/nested/other.yml": "b",
		".github/actions/b/action.yml":       "c",
		".github/CODEOWNERS":                 "d",
	}
	if !maps.Equal(files, want) {
		t.Fatalf("files %v, want %v", files, want)
	}
	if files, err := canaryGithubFiles(fstest.MapFS{}); err != nil || len(files) != 0 {
		t.Fatalf("no .github: %v, %v", files, err)
	}
}

func TestCanaryTagListRefusesTaggedPackages(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		names   bool
	}{
		{"./...", false},
		{"./cmd/...", false},
		{"./internal/leadholder/...", false},
		{"./internal/leadholder/serve", false},
		{"./cmd/ataniq-canaryx", false},
		{"./tests/", false},
		{"-m", false},
		{"./internal/leadcanary", true},
		{"internal/leadcanary/...", true},
		{"example.test/m/internal/leadcanary/preflight", true},
		{"./internal/leadholder/sandboxstart", false},
		{"./cmd/ataniq-hook", false},
		{"./internal/leadholder/injectbridge/...", true},
		{"./internal/leadholder/screenrec", true},
		{"./internal/leadholder/canaryroot", true},
		{"./cmd/ataniq-canary", true},
		{"./cmd/ataniq-canary-standin", true},
	} {
		if got := namesCanaryPackage(tc.pattern); got != tc.names {
			t.Errorf("namesCanaryPackage(%q) = %v, want %v", tc.pattern, got, tc.names)
		}
	}
}

// make test-canary runs doctor, then the tagged tests of every package that
// holds a file whose constraint names the tag, found at run time, and with no
// such package runs ./tests/ alone, so that go test is never given an empty
// list. ./tests/ is otherwise left to make test (see
// TestCanaryTagTestsClosure).
func TestCanaryTagMakeTarget(t *testing.T) {
	const runTest = "test -timeout=40m -tags ataniq_canary "
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"no tagged package", map[string]string{
			"internal/a/a.go": "package a\n",
			"tests/x_test.go": "package tests\n\nconst tag = \"ataniq_canary\"\n",
		}, runTest + "./tests/"},
		{"tagged packages", map[string]string{
			"internal/leadcanary/a.go":          hdrTagged + "\n\npackage a\n",
			"internal/leadcanary/sub/b_test.go": hdrTagged + "\n\npackage a\n",
			"internal/leadcanary/sub/b.go":      hdrTagged + "\n\npackage a\n",
			"internal/leaddaemon/c.go":          hdrNegated + "\n\npackage a\n",
			"internal/leaddaemon/d.go":          hdrTagged + "\n\npackage a\n",
			"internal/plain/e.go":               "package a\n",
			"internal/leadcanary/testdata/f.go": hdrTagged + "\n\npackage a\n",
			"cmd/ataniqd/main.go":               "// +build ignore\n\npackage main\n",
			"cmd/ataniq-holder/canary.go":       "//go:build linux && ataniq_canary\n\npackage main\n",
			"tests/y_test.go":                   "package tests\n",
		}, runTest + "./cmd/ataniq-holder ./internal/leadcanary ./internal/leadcanary/sub ./internal/leaddaemon"},
		// Every form Go builds with the tag is found.
		{"every form Go builds with the tag", map[string]string{
			"internal/plusonly/p.go":     hdrPlusTagged + "\n\npackage a\n",
			"internal/plusonly/q.go":     "// +build\tlinux,ataniq_canary\n\npackage a\n",
			"internal/plusonly/r.go":     "//+build linux,ataniq_canary\n\npackage a\n",
			"internal/tabbed/t.go":       "//go:build\tlinux && ataniq_canary\n\npackage a\n",
			"internal/indented/i.go":     "  \t" + hdrTagged + "\n\npackage a\n",
			"internal/nested/build/n.go": hdrTagged + "\n\npackage a\n",
			"build/o.go":                 hdrTagged + "\n\npackage a\n",
			"internal/plain/p.go":        hdrPlusPlain + "\n\npackage a\n",
			"internal/plain/q.go":        "// the ataniq_canary tag is not a constraint\n\npackage a\n",
		}, runTest + "./build ./internal/indented ./internal/nested/build ./internal/plusonly ./internal/tabbed"},
		// Go's ./... skips folders that start with a dot or an underscore,
		// such as a nested checkout under a hidden tool folder with its own
		// go.mod.
		{"folders Go skips", map[string]string{
			"internal/leadcanary/a.go":                   hdrTagged + "\n\npackage a\n",
			".tool/worktrees/w/go.mod":                   "module ataniq\n",
			".tool/worktrees/w/internal/leadcanary/a.go": hdrTagged + "\n\npackage a\n",
			"internal/_old/a.go":                         hdrTagged + "\n\npackage a\n",
			".hidden/a.go":                               hdrTagged + "\n\npackage a\n",
		}, runTest + "./internal/leadcanary"},
		// The tree the slice leaves, with a nested checkout under a hidden folder.
		{"a correct tree with tagged packages", canaryCorrectTree(), runTest +
			"./cmd/ataniq-canary ./cmd/ataniq-canary-standin ./cmd/ataniq-holder ./cmd/ataniqd " +
			"./internal/leadcanary ./internal/leadcanary/provision ./internal/leadcanary/provision/provisiontest " +
			"./internal/leadcanary/standin ./internal/leaddaemon ./internal/leadholder/canaryroot " +
			"./internal/leadholder/injectbridge ./internal/leadholder/sandboxstart ./internal/leadholder/serve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, pin := fixture(t)
			makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0644); err != nil {
				t.Fatal(err)
			}
			for name, content := range tc.files {
				full := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			path := fakePath(t, `case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
list|mod) :;;
test) shift; printf '%s\n' "test $*" >> "$LOG";;
*) exit 10;;
esac
`)
			sortPath, err := exec.LookPath("sort")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(sortPath, filepath.Join(path, "sort")); err != nil {
				t.Fatal(err)
			}
			run := func(env ...string) {
				t.Helper()
				log := filepath.Join(t.TempDir(), "log")
				cmd := exec.Command(filepath.Join(path, "make"), "SHELL="+testShPath, testShEnv+"=", "TEST_TIMEOUT=40m", "test-canary")
				cmd.Dir = dir
				cmd.Env = append(append(environWithoutTestSh(), "PATH="+path, "LOG="+log), env...)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("make test-canary: %s %v", out, err)
				}
				got, err := os.ReadFile(log)
				if err != nil || string(got) != tc.want+"\n" {
					t.Fatalf("go ran %q (%v), want %q\n%s", got, err, tc.want, out)
				}
				if !strings.Contains(string(out), "ok: go version go"+pin) {
					t.Fatalf("doctor did not run first:\n%s", out)
				}
			}
			run()
			// make test ATANIQ_TEST_SH=... forwards the assignment to a
			// nested make in MAKEFLAGS, in this form; the empty one on the
			// command line wins, so the wrapper adds no -count=1.
			run("MAKEFLAGS= -- " + testShEnv + "=/usr/bin/dash")
		})
	}
}

// Inject failures only in package discovery. The wrapper also calls grep and
// dirname during doctor. The second owner scan must finish before either test.
func checkTagScanFailures(t *testing.T, target string, scan int) {
	t.Helper()
	for _, tc := range []struct {
		tool, output string
		status       int
	}{
		{"grep", "", 2},
		{"grep", "./partial/a.go", 2},
		{"grep", "./partial/a.go", 1},
		{"dirname", "", 1},
		{"dirname", "./partial", 1},
		{"sort", "", 1},
		{"sort", "./partial", 1},
	} {
		t.Run(fmt.Sprintf("scan%d/%s/status%d/partial=%t", scan, tc.tool, tc.status, tc.output != ""), func(t *testing.T) {
			dir, pin := devLaunchMakeFixture(t)
			bin := fakePathWithout(t, `case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
list|mod) :;;
test) printf 'unexpected test %s\n' "$*" >&2;;
*) exit 10;;
esac
`, "grep", "dirname")
			for _, tool := range []string{"grep", "dirname", "sort"} {
				real, err := exec.LookPath(tool)
				if err != nil {
					t.Fatal(err)
				}
				// Fail the first dirname only, so a later success cannot
				// hide its status. Drain sort's input before failing.
				script := ahfHandOver(testShebang+`tool=${0##*/}
case "$tool:$1" in
grep:-rl)
    if [ -f scan ]; then echo 2 > scan; else echo 1 > scan; fi;;
dirname:./first/a.go|sort:-u) ;;
*) PATH=@PATH@ exec '@REAL@' "$@";;
esac
if [ "$tool" = "$FAIL_TOOL" ] && [ "$(cat scan)" = "$FAIL_SCAN" ]; then
    if [ "$tool" = sort ]; then cat >/dev/null; fi
    echo "injected failure" >&2
    if [ -n "$PARTIAL" ]; then echo "$PARTIAL"; fi
    exit "$STATUS"
fi
if [ "$tool" = grep ]; then printf '%s\n' ./first/a.go ./second/b.go; exit 0; fi
PATH=@PATH@ exec '@REAL@' "$@"
`, real)
				if err := os.WriteFile(filepath.Join(bin, tool), []byte(script), 0755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command(filepath.Join(bin, "make"), "SHELL="+testShPath, testShEnv+"=", target)
			cmd.Dir = dir
			cmd.Env = append(environWithoutTestSh(), "PATH="+bin, "MAKEFLAGS=", "FAIL_SCAN="+strconv.Itoa(scan),
				"FAIL_TOOL="+tc.tool, "PARTIAL="+tc.output, "STATUS="+strconv.Itoa(tc.status))
			out, err := cmd.CombinedOutput()
			if err == nil || !bytes.Contains(out, []byte("injected failure")) || bytes.Contains(out, []byte("unexpected test")) {
				t.Fatalf("make %s must stop at the injected failure before any test: %v\n%s", target, err, out)
			}
		})
	}
}

func TestCanaryTagMakeTargetScanFailures(t *testing.T) {
	checkTagScanFailures(t, "test-canary", 1)
	// The same where the stubbed tools of the machine are wrappers.
	t.Run("behind_wrappers", func(t *testing.T) {
		for _, tool := range []string{"grep", "dirname", "sort"} {
			ahfWrapTool(t, tool)
		}
		checkTagScanFailures(t, "test-canary", 1)
	})
}

// test-canary is a phony target and, like the other test targets, depends on
// doctor.
func TestCanaryTagMakeTargetDeclaration(t *testing.T) {
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(makefile)
	if !regexp.MustCompile(`(?m)^\.PHONY:.*\btest-canary\b`).MatchString(text) {
		t.Error("test-canary is not in .PHONY")
	}
	if !regexp.MustCompile(`(?m)^test-canary: doctor$`).MatchString(text) {
		t.Error("test-canary does not depend on doctor")
	}
}

// canaryOnlyListsAgree: check (3) reads canaryForbiddenDeps and checks (1), (6)
// and (7) read canaryWholePaths, so every wholly tagged library package is in
// both, and every forbidden package is a wholly tagged one. A package that is
// in one list only would be guarded by some of the checks and not the others.
func TestCanaryTagForbiddenListsAgree(t *testing.T) {
	var whole []string
	for _, p := range canaryWholePaths {
		if !strings.HasPrefix(p, "cmd/") {
			whole = append(whole, strings.TrimSuffix(p, "/"))
		}
	}
	forbidden := slices.Clone(canaryForbiddenDeps)
	sort.Strings(whole)
	sort.Strings(forbidden)
	if !slices.Equal(whole, forbidden) {
		t.Errorf("canaryWholePaths (libraries) is %v and canaryForbiddenDeps is %v: they must name the same packages", whole, forbidden)
	}
	if got := canaryLibraryOnly(); len(got) != len(forbidden) {
		t.Errorf("canaryLibraryOnly is %v, want the packages of canaryForbiddenDeps", got)
	}
	for _, p := range canarySharedPaths {
		if !slices.Contains(canaryWholePaths, p) {
			t.Errorf("canarySharedPaths names %s, which is not in canaryWholePaths", p)
		}
	}
}

// goText is the text of a Go file: its constraint lines, a package clause and a body.
func goText(header, body string) *fstest.MapFile {
	if header != "" {
		header += "\n\n"
	}
	return &fstest.MapFile{Data: []byte(header + "package x\n\n" + body)}
}

func TestCanaryTagUntaggedSourceCheck(t *testing.T) {
	const m = "example.test/m"
	imp := func(pkg string) string { return "import _ \"" + m + "/" + pkg + "\"\n" }
	const hdrOwner = "//go:build linux && ataniq_ownerchannel"
	const hdrNotCanary = "//go:build !ataniq_canary"
	const hdrDev = "//go:build linux && ataniq_devlaunch"
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		bad   []string // paths named by the problems, one per problem
	}{
		{"an empty tree", fstest.MapFS{}, nil},
		{"ordinary code", fstest.MapFS{
			"internal/lib/a.go": goText(hdrPlain, imp("internal/leadrole")+"const Name = \"waiver\"\n"),
		}, nil},
		{"a tagged file may import and name everything", fstest.MapFS{
			"internal/leaddaemon/a.go": goText(hdrTagged, imp("internal/leadcanary")+imp("internal/leadholder/canaryroot")+"var _ = canaryroot.WaiverText\nconst T = \"assertion 10 waived: x\"\n"),
		}, nil},
		{"a file that is not built without the tag, by a plus build line", fstest.MapFS{
			"internal/leaddaemon/a.go": goText(hdrPlusTagged+"\n\n"+hdrTagged, imp("internal/leadcanary")),
		}, nil},
		{"an untagged file imports each of the packages", fstest.MapFS{
			"internal/a/a.go": goText("", imp("internal/leadcanary")),
			"internal/c/c.go": goText("", imp("internal/leadholder/injectbridge")),
			"internal/d/d.go": goText("", imp("internal/leadholder/screenrec")),
			"internal/e/e.go": goText("", imp("internal/leadholder/canaryroot")),
			"internal/f/f.go": goText("", imp("internal/leadcontrol")),
			"internal/g/g.go": goText("", imp("internal/leadchat")),
		}, []string{"internal/a/a.go", "internal/c/c.go", "internal/d/d.go", "internal/e/e.go", "internal/f/f.go", "internal/g/g.go"}},
		{"the sandbox start may be imported untagged", fstest.MapFS{
			"internal/b/b.go":      goText("", imp("internal/leadholder/sandboxstart")),
			"internal/b/b_test.go": goText(hdrPlain, imp("internal/leadholder/sandboxstart")),
		}, nil},
		{"the canary excuse by name", fstest.MapFS{
			"internal/leadholder/sandboxstart/judge.go":        goText(hdrPlain, "func f() { excuseQualification(nil) }\n"),
			"internal/leadholder/sandboxstart/canary_off.go":   goText(hdrNotCanary, "func excuseQualification(x any) {}\n"),
			"internal/leadholder/sandboxstart/canary_linux.go": goText(hdrTagged, "func excuseQualification(x any) {}\nfunc g() { excuseQualification(nil) }\n"),
		}, []string{"internal/leadholder/sandboxstart/judge.go", "internal/leadholder/sandboxstart/canary_off.go"}},
		{"the canary waiver text function", fstest.MapFS{
			"internal/leadholder/sandboxstart/run.go":          goText(hdrPlain, "var w = waiverText(true)\n"),
			"internal/other/w.go":                              goText("", "func waiverText(bool) string { return \"\" }\n"),
			"internal/leadholder/sandboxstart/canary_linux.go": goText(hdrTagged, "func waiverText(bool) string { return \"\" }\n"),
			"internal/leadholder/sandboxstart/run_test.go":     goText(hdrPlain, "var w = waiverText(true)\n"),
		}, []string{"internal/leadholder/sandboxstart/run.go", "internal/other/w.go"}},
		{"an untagged file imports a package below one", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, imp("internal/leadcanary/provision")),
		}, []string{"internal/a/a.go"}},
		{"a similar name is another package", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, imp("internal/leadcanaryx")+imp("internal/leadholder/sandboxstarter")),
		}, nil},
		{"a named, aliased and blank import are all read", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "import (\n\tc \""+m+"/internal/leadcanary\"\n\t. \""+m+"/internal/leadchat\"\n)\n\nvar _ = c.X\n"),
		}, []string{"internal/a/a.go", "internal/a/a.go"}},
		{"an untagged test file imports one", fstest.MapFS{
			"internal/a/a_test.go": goText(hdrPlain, imp("internal/leadcanary")),
		}, []string{"internal/a/a_test.go"}},
		{"a file for the owner channel's tag alone is built without the canary tag", fstest.MapFS{
			"internal/a/a.go": goText(hdrOwner, imp("internal/leadcanary")),
			"internal/b/b.go": goText(hdrNotCanary, imp("internal/leadcanary")),
		}, []string{"internal/a/a.go", "internal/b/b.go"}},
		// A file that forbids the dev launch tag is not read here, as it is not
		// built with every other tag set (see buildsWithoutTag); check (7) and
		// the compiler refuse its import in a release build.
		{"a dev file of the holder may reach what that build shares, and nothing else", fstest.MapFS{
			"cmd/ataniq-holder/devlaunch_linux.go":     goText(hdrDev, imp("internal/leadholder/injectbridge")+imp("internal/leadholder/screenrec")),
			"cmd/ataniq-holder/devlaunch_x_test.go":    goText(hdrDev, imp("internal/leadholder/injectbridge")),
			"cmd/ataniq-holder/sub/devlaunch_linux.go": goText(hdrDev, imp("internal/leadholder/injectbridge")),
			"cmd/ataniqd/devlaunch_linux.go":           goText(hdrDev, imp("internal/leadholder/injectbridge")),
			"internal/launcher/devlaunch_linux.go":     goText(hdrDev, imp("internal/leadholder/injectbridge")),
			"cmd/ataniq-render/devlaunch_linux.go":     goText(hdrDev, imp("internal/leadholder/screenrec")),
			"internal/a/a.go":                          goText(hdrDev, imp("internal/leadholder/injectbridge")),
			"internal/b/b.go":                          goText(hdrDev, imp("internal/leadcanary")),
			"cmd/ataniq-holder/devlaunch_y_linux.go":   goText(hdrDev, imp("internal/leadcanary")),
			"internal/c/c.go":                          goText(hdrPlain, imp("internal/leadholder/screenrec")),
			"internal/d/d.go":                          goText("//go:build linux && (ataniq_devlaunch || ataniq_ownerchannel)", imp("internal/leadholder/screenrec")),
			"internal/leadholder/screenrec/a.go":       goText(hdrShared, imp("internal/leadholder/injectbridge")),
			"internal/leadholder/screenrec/l.go":       goText(hdrShared, "import _ \"unsafe\"\n\n//go:linkname f "+m+"/internal/leadholder/injectbridge.F\nfunc f()\n"),
			"internal/leadholder/injectbridge/a.go":    goText(hdrShared, imp("internal/leadholder/canaryroot")),
			"internal/leadholder/injectbridge/l.go":    goText(hdrShared, "import _ \"unsafe\"\n\n//go:linkname f "+m+"/internal/leadchat.F\nfunc f()\n"),
			"internal/leadholder/injectbridge/a_x.go":  goText(hdrShared, "var s = x.WaiverText\n"),
		}, []string{"cmd/ataniq-holder/sub/devlaunch_linux.go", "cmd/ataniqd/devlaunch_linux.go", "internal/launcher/devlaunch_linux.go",
			"cmd/ataniq-render/devlaunch_linux.go", "internal/a/a.go", "internal/b/b.go", "cmd/ataniq-holder/devlaunch_y_linux.go",
			"internal/c/c.go", "internal/d/d.go", "internal/leadholder/injectbridge/a.go",
			"internal/leadholder/injectbridge/l.go", "internal/leadholder/injectbridge/a_x.go"}},
		{"a linkname to a package", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "import _ \"unsafe\"\n\n//go:linkname f "+m+"/internal/leadcanary.F\nfunc f()\n"),
			"internal/b/b.go": goText(hdrPlain, "import _ \"unsafe\"\n\n//go:linkname g "+m+"/internal/leadrole.G\nfunc g()\n"),
		}, []string{"internal/a/a.go"}},
		{"the waiver's constant", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "var s = x.WaiverText\n"),
			"internal/b/b.go": goText(hdrPlain, "const WaiverText = \"\"\n"),
		}, []string{"internal/a/a.go", "internal/b/b.go"}},
		{"a copy of the waiver's text", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "const s = \"assertion 10 waived: canary slice, no qualification record\"\n"),
			"internal/b/b.go": goText(hdrPlain, "const s = `Assertion 10 Waived`\n"),
			"internal/c/c.go": goText(hdrPlain, "const s = \"assertion 10\"\n"),
		}, []string{"internal/a/a.go", "internal/b/b.go"}},
		{"the waiver in a comment is not code", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "// WaiverText says assertion 10 waived.\nconst s = 1\n"),
		}, nil},
		{"a test file may name the waiver", fstest.MapFS{
			"internal/a/a_test.go": goText(hdrPlain, "var s = x.WaiverText\nconst t = \"assertion 10 waived\"\n"),
		}, nil},
		{"a field named waiver is data", fstest.MapFS{
			"internal/a/a.go": goText(hdrPlain, "type T struct{ Waiver string }\n"),
		}, nil},
		{"folders that ./... skips are not read", fstest.MapFS{
			"internal/a/testdata/a.go": goText("", imp("internal/leadcanary")),
			"internal/a/_x/a.go":       goText("", imp("internal/leadcanary")),
			".tool/w/go.mod":           {Data: []byte("module m\n")},
			".tool/w/a.go":             goText("", imp("internal/leadcanary")),
		}, nil},
		{"a file that does not parse is refused, not skipped", fstest.MapFS{
			"internal/a/a.go": {Data: []byte("package x\n\nfunc (\n")},
		}, []string{"internal/a/a.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := checkCanaryUntaggedSource(tc.files, m)
			var paths []string
			for _, p := range got {
				paths = append(paths, strings.SplitN(p, ":", 2)[0])
			}
			sort.Strings(paths)
			want := slices.Clone(tc.bad)
			sort.Strings(want)
			if !slices.Equal(paths, want) {
				t.Fatalf("problems for %v, want %v: %v", paths, want, got)
			}
		})
	}
}

func TestCanaryTagImportGraphCheck(t *testing.T) {
	const m = "example.test/m"
	line := func(pkg string, imports ...string) string {
		return pkg + "|" + strings.Join(imports, "\t") + "\n"
	}
	for _, tc := range []struct {
		name    string
		listing string
		want    []string
	}{
		{"nothing", "", nil},
		{"ordinary packages", line(m+"/cmd/a", "fmt", m+"/internal/x") + line(m+"/internal/x", "os") + line("fmt"), nil},
		{"the wholly tagged packages import each other", line(m+"/cmd/a", m+"/internal/x") + line(m+"/internal/x") +
			line(m+"/internal/leadcanary", m+"/internal/leadholder/canaryroot") + line(m+"/internal/leadholder/canaryroot"), nil},
		{"a command imports one", line(m+"/cmd/a", m+"/internal/leadcanary"), []string{
			m + "/cmd/a imports " + m + "/internal/leadcanary, which needs ataniq_canary (reached from a command): " + m + "/cmd/a -> " + m + "/internal/leadcanary"}},
		{"a library imports one, a command reaches the library", line(m+"/cmd/a", m+"/internal/x") + line(m+"/internal/x", m+"/internal/leadholder/screenrec"), []string{
			m + "/internal/x imports " + m + "/internal/leadholder/screenrec, which needs ataniq_canary (reached from a command): " + m + "/cmd/a -> " + m + "/internal/x -> " + m + "/internal/leadholder/screenrec"}},
		{"the sandbox start is release code", line(m+"/cmd/a", m+"/internal/x") + line(m+"/internal/x", m+"/internal/leadholder/sandboxstart") +
			line(m+"/internal/leadholder/sandboxstart", m+"/internal/leadsandbox/assert"), nil},
		{"through a middle package, by the shortest chain", line(m+"/cmd/a", m+"/internal/x", m+"/internal/y") + line(m+"/cmd/b", m+"/internal/y") +
			line(m+"/internal/x", m+"/internal/z") + line(m+"/internal/y", m+"/internal/z") + line(m+"/internal/z", m+"/internal/leadchat"), []string{
			m + "/internal/z imports " + m + "/internal/leadchat, which needs ataniq_canary (reached from a command): " + m + "/cmd/a -> " + m + "/internal/x -> " + m + "/internal/z -> " + m + "/internal/leadchat"}},
		{"a library that no command reaches", line(m+"/cmd/a", "fmt") + line(m+"/internal/orphan", m+"/internal/leadcontrol"), []string{
			m + "/internal/orphan imports " + m + "/internal/leadcontrol, which needs ataniq_canary (no command reaches it): " + m + "/internal/orphan -> " + m + "/internal/leadcontrol"}},
		{"a test variant", line(m+"/cmd/a", m+"/internal/x") + line(m+"/internal/x", "os") +
			line(m+"/internal/x [x.test]", "os", m+"/internal/leadcanary/provision", "testing"), []string{
			m + "/internal/x imports " + m + "/internal/leadcanary/provision, which needs ataniq_canary (reached from a command): " + m + "/cmd/a -> " + m + "/internal/x -> " + m + "/internal/leadcanary/provision"}},
		{"a test variant of a dependency is the same package", line(m+"/cmd/a", m+"/internal/x") +
			line(m+"/internal/x [m.test]", m+"/internal/y [m.test]") + line(m+"/internal/y [m.test]", m+"/internal/leadcanary"), []string{
			m + "/internal/y imports " + m + "/internal/leadcanary, which needs ataniq_canary (reached from a command): " + m + "/cmd/a -> " + m + "/internal/x -> " + m + "/internal/y -> " + m + "/internal/leadcanary"}},
		{"a package of another module is not read", line("other.test/p", m+"/internal/leadcanary"), nil},
		{"a similar name", line(m+"/cmd/a", m+"/internal/leadcanaryx", m+"/internal/leadholder/sandboxstarter"), nil},
		{"one problem for each import", line(m+"/internal/x", m+"/internal/leadchat", m+"/internal/leadcontrol"), []string{
			m + "/internal/x imports " + m + "/internal/leadchat, which needs ataniq_canary (no command reaches it): " + m + "/internal/x -> " + m + "/internal/leadchat",
			m + "/internal/x imports " + m + "/internal/leadcontrol, which needs ataniq_canary (no command reaches it): " + m + "/internal/x -> " + m + "/internal/leadcontrol"}},
		{"an unreadable line", "garbage\n", []string{`unreadable listing line "garbage"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkCanaryImportGraph(m, tc.listing); !slices.Equal(got, tc.want) {
				t.Fatalf("%q, want %q", got, tc.want)
			}
		})
	}
}

func TestCanaryTagHolderReleaseCheck(t *testing.T) {
	const m = "example.test/m"
	line := func(pkg string, files ...string) string { return pkg + "|" + strings.Join(files, " ") + "\n" }
	serve := func(files ...string) string { return line(m+"/internal/leadholder/serve", files...) }
	good := line("fmt", "print.go") + line(m+"/internal/leadholder/session", "session_linux.go") +
		serve("control_linux.go", injectOffFile, "serve_linux.go") + line(m+"/cmd/ataniq-holder", "main_linux.go")
	const noServer = "does not name the control server"
	for _, tc := range []struct {
		name    string
		listing string
		want    []string // a substring of each problem, in order
	}{
		{"a release holder", good, nil},
		{"the bridge", good + line(m+"/internal/leadholder/injectbridge", "bridge.go"), []string{"holds " + m + "/internal/leadholder/injectbridge"}},
		{"the recorder", good + line(m+"/internal/leadholder/screenrec", "recorder.go"), []string{"holds " + m + "/internal/leadholder/screenrec"}},
		{"the injection library", good + line(m+"/internal/inject", "fence.go") + line(m+"/internal/inject/screen", "screen.go"),
			[]string{"holds " + m + "/internal/inject", "holds " + m + "/internal/inject/screen"}},
		{"a similar name", good + line(m+"/internal/injector", "a.go") + line(m+"/internal/leadholder/screenrecord", "a.go"), nil},
		{"the handler of the tagged builds", serve("control_linux.go", injectOnFile), []string{injectOnFile}},
		{"both handlers", serve(injectOnFile, injectOffFile), []string{injectOnFile}},
		{"no handler", serve("control_linux.go"), []string{"want only " + injectOffFile}},
		{"one more inject file", serve("inject_extra_linux.go", injectOffFile), []string{"inject_extra_linux.go"}},
		{"no control server", line(m+"/cmd/ataniq-holder", "main_linux.go"), []string{noServer}},
		{"nothing", "", []string{noServer}},
		{"an unreadable line", good + "garbage\n", []string{"unreadable listing line"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := checkCanaryHolderRelease(m, tc.listing); !slices.EqualFunc(got, tc.want, strings.Contains) {
				t.Fatalf("%q, want %q", got, tc.want)
			}
		})
	}
}

// goListIn runs go list in a folder that holds a module of its own, with the
// same offline environment as the listings of the repository. The sample
// has no revision of its own, so omit VCS stamping.
func goListIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(canaryGoTool(t), append([]string{"list", "-buildvcs=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = canaryGoEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

// seededModule is the sample module of TestCanaryTagSeededForbiddenDependency:
// three wholly tagged packages (the files that the checks name by path), the
// untagged core of the sandbox start with its canary half behind the tag, a
// command and a library it imports, and a library no command imports. Each case
// adds the files of its seed.
func seededModule() map[string]string {
	return map[string]string{
		"go.mod":                   "module example.test/m\n\ngo 1.21\n",
		"internal/leadcanary/a.go": "//go:build ataniq_canary\n\npackage leadcanary\n\nconst Name = \"canary\"\n",
		"internal/leadholder/canaryroot/a.go": "//go:build ataniq_canary\n\npackage canaryroot\n\n" +
			"const WaiverText = \"assertion 10 waived: canary slice, no qualification record\"\n",
		"internal/leadholder/screenrec/a.go":    "//go:build ataniq_canary\n\npackage screenrec\n\nfunc Record() {}\n",
		"internal/leadholder/sandboxstart/a.go": "package sandboxstart\n\nfunc Run() {}\n",
		"internal/leadholder/sandboxstart/canary_linux.go": "//go:build ataniq_canary\n\npackage sandboxstart\n\n" +
			"import \"example.test/m/internal/leadholder/canaryroot\"\n\nfunc waiverText() string { return canaryroot.WaiverText }\n",
		"cmd/app/main.go":           "package main\n\nimport \"example.test/m/internal/lib\"\n\nfunc main() { lib.F() }\n",
		"internal/lib/lib.go":       "package lib\n\nfunc F() {}\n",
		"internal/orphan/orphan.go": "package orphan\n\nfunc G() {}\n",
	}
}

// The guard is run on real sample modules, with the real go list: a dependency
// of the untagged build on tagged code, by every path that can be built, is
// refused, and the same code behind the tag is not.
func TestCanaryTagSeededForbiddenDependency(t *testing.T) {
	const m = "example.test/m"
	const unreached = "no command reaches it"
	for _, tc := range []struct {
		name  string
		files map[string]string
		// The problems of each check, as substrings of its lines, and whether
		// check (3), which reads the commands only, sees the seed.
		source, graph []string
		cmdSees       bool
	}{
		{"no seed", nil, nil, nil, false},
		{"the same imports behind the tag", map[string]string{
			"internal/lib/tagged.go": "//go:build ataniq_canary\n\npackage lib\n\nimport _ \"example.test/m/internal/leadcanary\"\nimport _ \"example.test/m/internal/leadholder/canaryroot\"\n\nconst W = canaryroot.WaiverText\n",
		}, nil, nil, false},
		{"a library imports tagged code, and a command imports the library", map[string]string{
			"internal/lib/seed.go": "package lib\n\nimport _ \"example.test/m/internal/leadholder/screenrec\"\n",
		}, []string{"internal/lib/seed.go: imports example.test/m/internal/leadholder/screenrec"},
			[]string{"(reached from a command): example.test/m/cmd/app -> example.test/m/internal/lib -> example.test/m/internal/leadholder/screenrec"}, true},
		{"a command reaches the untagged core of the sandbox start", map[string]string{
			"internal/lib/seed.go": "package lib\n\nimport _ \"example.test/m/internal/leadholder/sandboxstart\"\n",
		}, nil, nil, false},
		{"through a package in the middle", map[string]string{
			"internal/mid/mid.go":  "package mid\n\nimport _ \"example.test/m/internal/leadcanary\"\n",
			"internal/lib/seed.go": "package lib\n\nimport _ \"example.test/m/internal/mid\"\n",
		}, []string{"internal/mid/mid.go: imports example.test/m/internal/leadcanary"},
			[]string{"(reached from a command): example.test/m/cmd/app -> example.test/m/internal/lib -> example.test/m/internal/mid -> example.test/m/internal/leadcanary"}, true},
		{"a library that no command imports, which check (3) does not see", map[string]string{
			"internal/orphan/seed.go": "package orphan\n\nimport _ \"example.test/m/internal/leadcanary\"\n",
		}, []string{"internal/orphan/seed.go: imports example.test/m/internal/leadcanary"},
			[]string{"(" + unreached + "): example.test/m/internal/orphan -> example.test/m/internal/leadcanary"}, false},
		{"an untagged test file", map[string]string{
			"internal/lib/seed_test.go": "package lib\n\nimport _ \"example.test/m/internal/leadcanary\"\n",
		}, []string{"internal/lib/seed_test.go: imports example.test/m/internal/leadcanary"},
			[]string{"example.test/m/internal/lib imports example.test/m/internal/leadcanary"}, false},
		{"the waiver's constant from the root check", map[string]string{
			"internal/lib/seed.go": "package lib\n\nimport \"example.test/m/internal/leadholder/canaryroot\"\n\nvar Waiver = canaryroot.WaiverText\n",
		}, []string{"internal/lib/seed.go: imports example.test/m/internal/leadholder/canaryroot", "internal/lib/seed.go: the waiver of the canary slice (WaiverText)"},
			[]string{"example.test/m/internal/lib imports example.test/m/internal/leadholder/canaryroot"}, true},
		{"a copy of the waiver, which imports nothing", map[string]string{
			"internal/lib/seed.go": "package lib\n\nvar Waiver = \"assertion 10 waived: canary slice, no qualification record\"\n",
		}, []string{"internal/lib/seed.go: the text of the canary slice's waiver"}, nil, false},
		{"a file that only the owner channel's tag builds", map[string]string{
			"internal/lib/seed.go": "//go:build ataniq_ownerchannel\n\npackage lib\n\nimport _ \"example.test/m/internal/leadchat\"\n",
		}, []string{"internal/lib/seed.go: imports example.test/m/internal/leadchat"}, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := seededModule()
			maps.Copy(files, tc.files)
			for name, content := range files {
				full := filepath.Join(dir, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(full, []byte(content), 0644); err != nil {
					t.Fatal(err)
				}
			}
			sourceGot := checkCanaryUntaggedSource(os.DirFS(dir), m)
			graphListing := goListIn(t, dir, "-e", "-deps", "-test", "-f", canaryGraphFormat, "./...")
			graphGot := checkCanaryImportGraph(m, graphListing)
			cmdListing := goListIn(t, dir, "-e", "-f", canaryDepsFormat, "./cmd/...")
			cmdGot := checkCanaryCmdDeps(m, cmdListing)

			holds := func(name string, got, want []string) {
				t.Helper()
				if len(want) == 0 && len(got) != 0 {
					t.Errorf("%s: problems for no seed: %v", name, got)
				}
				for _, w := range want {
					if !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, w) }) {
						t.Errorf("%s: no problem names %q: %v", name, w, got)
					}
				}
			}
			holds("source check", sourceGot, tc.source)
			holds("import graph check", graphGot, tc.graph)
			if (len(cmdGot) > 0) != tc.cmdSees {
				t.Errorf("check (3) found %v, and sees the seed: %v", cmdGot, tc.cmdSees)
			}
			// A seed is refused by at least one of the two checks of the
			// untagged tree, and the sample with none is refused by neither.
			seeded := len(tc.source) > 0 || len(tc.graph) > 0
			if seeded != (len(sourceGot) > 0 || len(graphGot) > 0) {
				t.Errorf("seeded %v, but the problems are source %v and graph %v", seeded, sourceGot, graphGot)
			}
		})
	}
}
