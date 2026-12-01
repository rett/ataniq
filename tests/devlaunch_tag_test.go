package tests

// This file holds the line around the dev launch build tag, ataniq_devlaunch.
// The tag builds the managed commands for the scratch machine with a second
// layout table (internal/hostlayout) and the dev waiver profile, so that a
// managed lead can be started there before the production activation exists.
// A release build never carries it: the tag is named in no workflow, script or
// deployment file, only in the recipes of two Makefile targets, and never
// together with the canary or the owner channel tag. This file is the
// counterpart of canary_tag_test.go and ownerchannel_tag_test.go for that tag
// and shares their helpers. It is not itself behind a tag, and every check is
// written so that an empty set passes: none of the tagged files need exist.
// The checks are plain functions over a tree, a text or a package listing, and
// the TestDevLaunchTag...Check functions below run them over small synthetic
// inputs, so the guard is itself tested.
//
// The checks are:
//  1. placement: a Go file whose build constraint names the tag is one of the
//     exact files of devLaunchTaggedFiles (or a dev test beside them), the
//     conflict file, or a counterpart of a tagged file, and each holds its
//     rule over the tags linux, the dev tag, the canary tag and the owner
//     channel tag;
//  2. never paired: the conflict file makes the folder of internal/hostlayout
//     hold two packages when the dev tag is set with the canary tag, the owner
//     channel tag or both, which go list reports as a load error, and the dev
//     tag alone loads, with every package that holds a dev-tagged file
//     importing internal/hostlayout;
//  3. the Makefile and the scripts: the tag is named only in the recipes of
//     make devlaunch-build and make test-devlaunch, never with another tag,
//     nothing else names either target, and nothing under scripts or deploy
//     names the tag or a target outside a comment line;
//  4. the workflow names neither the tag nor make devlaunch-build;
//  7. no non-test Go file outside internal/hostlayout fixes a host path of the
//     production layout in a string literal, but the files of the debt list
//     devLaunchHostPathAllowed.
//
// Checks 5, 6, 8 and 9 are added by later rows.

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

const devLaunchTag = "ataniq_devlaunch"

// devLaunchConflictFile is the one file that makes the pairs of the tag with
// the canary or the owner channel tag fail to load.
const devLaunchConflictFile = "internal/hostlayout/devlaunch_conflict.go"

// devLaunchConflictPackage is the package name the conflict file declares. The
// folder of internal/hostlayout then holds two packages, which go list reports
// as an error and does not see as an undefined identifier.
const devLaunchConflictPackage = "hostlayout_devlaunch_never_pairs"

// devLaunchHostlayout is the folder of the layout, below the module.
const devLaunchHostlayout = "internal/hostlayout"

// devLaunchTaggedFiles are the exact non-test files that may need the tag. A
// file of the list that is not in the tree is no problem. A new dev-tagged file
// needs a reviewed edit of this list.
var devLaunchTaggedFiles = []string{
	"internal/hostlayout/layout_devlaunch.go",
	"internal/activation/profile_devlaunch.go",
	"internal/launcher/devlaunch_linux.go",
	"internal/leadholder/sandboxstart/devlaunch_linux.go",
	"internal/leaddaemon/devlaunch_request_linux.go",
	"internal/leaddaemon/devlaunch_expiry_linux.go",
	"cmd/ataniqd/devlaunch_linux.go",
	"cmd/ataniqd/devlaunch_waiver_linux.go",
	"cmd/ataniq-holder/devlaunch_linux.go",
	"cmd/ataniq-home/devlaunch_linux.go",
	"cmd/ataniq-launcher/devlaunch_linux.go",
	"cmd/ataniq-witness/devlaunch_linux.go",
}

// devLaunchTags are the tags the rules of check 1 evaluate a constraint over,
// every assignment of them. Any other tag is false.
var devLaunchTags = []string{"linux", devLaunchTag, canaryTag, ownerTag}

// devLaunchTagSets are the tag sets of check 2: the dev tag alone, then each
// pairing of it.
var devLaunchTagSets = []string{
	devLaunchTag,
	devLaunchTag + "," + canaryTag,
	devLaunchTag + "," + ownerTag,
	devLaunchTag + "," + canaryTag + "," + ownerTag,
}

// The Makefile targets that may name the tag in a recipe, and the target of the
// managed commands, which names no tag.
const (
	devLaunchBuildTarget   = "devlaunch-build"
	devLaunchTestTarget    = "test-devlaunch"
	devLaunchManagedTarget = "managed-build"
)

// devLaunchHeader returns the build constraint line the go command reads.
func devLaunchHeader(expr string) string { return "//go:" + "build " + expr }

// devLaunchFolders are the folders of devLaunchTaggedFiles, the only folders
// that may hold a file that names the tag (besides the conflict file's, which
// is one of them), each exact: a subfolder is not allowed.
func devLaunchFolders() []string {
	var folders []string
	for _, p := range devLaunchTaggedFiles {
		if dir := path.Dir(p); !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
	}
	return folders
}

// The kinds of a file that names the tag.
const (
	devLaunchOutside  = iota // not one of the allowed files
	devLaunchTagged          // a file that needs the tag
	devLaunchConflict        // the conflict file
	devLaunchOff             // the counterpart that is built without the tag
)

// devLaunchKind returns the kind of the file at path p, by its place and name.
func devLaunchKind(p string) int {
	if p == devLaunchConflictFile {
		return devLaunchConflict
	}
	if !slices.Contains(devLaunchFolders(), path.Dir(p)) {
		return devLaunchOutside
	}
	base := path.Base(p)
	if strings.HasPrefix(base, "devlaunch_off_") || strings.Contains(base, "_release") {
		return devLaunchOff
	}
	if slices.Contains(devLaunchTaggedFiles, p) || strings.HasSuffix(base, "_test.go") && strings.Contains(base, "devlaunch") {
		return devLaunchTagged
	}
	return devLaunchOutside
}

// devLaunchWalkGo calls visit for every Go file of the tree, but those under
// a folder that skipCanaryDir skips.
func devLaunchWalkGo(fsys fs.FS, visit func(p string, data []byte)) error {
	return fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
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
		visit(p, data)
		return nil
	})
}

// devLaunchBuilds reports whether the constraints are met when the tags of the
// map are set and every other tag is not.
func devLaunchBuilds(applied []constraint.Expr, set map[string]bool) bool {
	return allHold(applied, func(tag string) bool { return set[tag] })
}

// devLaunchAssignments returns every assignment of devLaunchTags.
func devLaunchAssignments() []map[string]bool {
	var all []map[string]bool
	for bits := 0; bits < 1<<len(devLaunchTags); bits++ {
		set := map[string]bool{}
		for i, tag := range devLaunchTags {
			set[tag] = bits&(1<<i) != 0
		}
		all = append(all, set)
	}
	return all
}

// devLaunchTaggedRule is the rule of a file that needs the tag: it is built
// only when linux and the tag are both set, and it is built for linux with the
// tag and neither other tag. It returns what is wrong, or "".
func devLaunchTaggedRule(applied []constraint.Expr) string {
	for _, set := range devLaunchAssignments() {
		if devLaunchBuilds(applied, set) && !(set["linux"] && set[devLaunchTag]) {
			return "is built without linux and the tag together"
		}
	}
	if !devLaunchBuilds(applied, map[string]bool{"linux": true, devLaunchTag: true}) {
		return "is not built for linux with the tag and neither other tag"
	}
	return ""
}

// devLaunchConflictRule is the rule of the conflict file: it is built exactly
// when the dev tag is set with the canary or the owner channel tag, on linux,
// and it is never built when that pairing is not set, whatever linux is. It
// returns what is wrong, or "".
func devLaunchConflictRule(applied []constraint.Expr) string {
	for _, set := range devLaunchAssignments() {
		paired := set[devLaunchTag] && (set[canaryTag] || set[ownerTag])
		built := devLaunchBuilds(applied, set)
		switch {
		case built && !paired:
			return "is built when the dev tag is not paired with the canary or the owner channel tag"
		case !built && paired && set["linux"]:
			return "is not built when the dev tag is paired with the canary or the owner channel tag"
		}
	}
	return ""
}

// devLaunchOffRule is the rule of the counterpart of a tagged file: it is never
// built with the tag, and it is built for linux without any of the three tags.
// It returns what is wrong, or "".
func devLaunchOffRule(applied []constraint.Expr) string {
	for _, set := range devLaunchAssignments() {
		if set[devLaunchTag] && devLaunchBuilds(applied, set) {
			return "is built with the tag"
		}
	}
	if !devLaunchBuilds(applied, map[string]bool{"linux": true}) {
		return "is not built for linux without the three tags"
	}
	return ""
}

func devLaunchNames(e constraint.Expr) bool { return exprNames(e, devLaunchTag) }

// devLaunchFileNames reports whether any header constraint of the file names
// the tag, negated or not.
func devLaunchFileNames(data []byte) bool {
	all, _, _, _ := headerConstraintsGo(string(data))
	return slices.ContainsFunc(all, devLaunchNames)
}

// devLaunchCheckPlacement is check (1): a Go file whose constraint names the
// tag lies in no folder that ./... skips, names it in the one go:build line the
// go command applies, and is accepted only as one of three kinds, each with its
// rule over the assignments of linux, the dev tag, the canary tag and the owner
// channel tag (see devLaunchKind): a file of devLaunchTaggedFiles, or a test
// beside them whose name holds devlaunch, that is built only with linux and the
// tag; the conflict file, built exactly when the tag is paired with another;
// and a counterpart in an allowed folder, named devlaunch_off_* or holding
// _release, that is never built with the tag.
func devLaunchCheckPlacement(fsys fs.FS) []string {
	var problems []string
	err := devLaunchWalkGo(fsys, func(p string, data []byte) {
		all, applied, hasGoBuild, bad := headerConstraintsGo(string(data))
		for _, line := range bad {
			if strings.Contains(line, devLaunchTag) {
				problems = append(problems, fmt.Sprintf("%s: unreadable build constraint %q", p, line))
			}
		}
		if !slices.ContainsFunc(all, devLaunchNames) {
			return
		}
		inApplied := slices.ContainsFunc(applied, devLaunchNames)
		kind := devLaunchKind(p)
		rule := ""
		switch kind {
		case devLaunchTagged:
			rule = devLaunchTaggedRule(applied)
		case devLaunchConflict:
			rule = devLaunchConflictRule(applied)
		case devLaunchOff:
			rule = devLaunchOffRule(applied)
		}
		switch {
		case inGoSkippedDir(p):
			problems = append(problems, fmt.Sprintf("%s: the build constraint names %s in a folder that ./... and make test-devlaunch skip", p, devLaunchTag))
		case hasGoBuild && len(applied) > 1 && inApplied:
			problems = append(problems, fmt.Sprintf("%s: more than one go:build line, one of which names %s", p, devLaunchTag))
		case !(hasGoBuild && inApplied):
			problems = append(problems, fmt.Sprintf("%s: %s is named, but not in a go:build line that the go command applies", p, devLaunchTag))
		case kind == devLaunchOutside:
			problems = append(problems, fmt.Sprintf("%s: the build constraint names %s outside the listed files; a new dev-tagged file needs a reviewed edit of devLaunchTaggedFiles", p, devLaunchTag))
		case rule != "":
			problems = append(problems, fmt.Sprintf("%s: a file that names %s %s", p, devLaunchTag, rule))
		}
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// devLaunchPackages returns the folders, below the module, of the non-test
// files that are accepted as files that need the tag, and whether any Go file
// names the tag at all.
func devLaunchPackages(fsys fs.FS) (folders []string, named bool, err error) {
	err = devLaunchWalkGo(fsys, func(p string, data []byte) {
		if !devLaunchFileNames(data) {
			return
		}
		named = true
		if devLaunchKind(p) == devLaunchTagged && !strings.HasSuffix(p, "_test.go") {
			if dir := path.Dir(p); !slices.Contains(folders, dir) {
				folders = append(folders, dir)
			}
		}
	})
	return folders, named, err
}

// devLaunchListed is the part of go list -json that check (2) reads.
type devLaunchListed struct {
	ImportPath string
	Error      *devLaunchListError
	DepsErrors []*devLaunchListError
	Deps       []string
}

type devLaunchListError struct{ Err string }

// devLaunchListFields is the -json selection that decodes into devLaunchListed.
const devLaunchListFields = "-json=ImportPath,Error,DepsErrors,Deps"

// devLaunchDecode decodes a stream of go list -json objects.
func devLaunchDecode(listing string) ([]devLaunchListed, error) {
	var pkgs []devLaunchListed
	dec := json.NewDecoder(strings.NewReader(listing))
	for {
		var pkg devLaunchListed
		if err := dec.Decode(&pkg); err != nil {
			if errors.Is(err, io.EOF) {
				return pkgs, nil
			}
			return nil, err
		}
		pkgs = append(pkgs, pkg)
	}
}

// devLaunchErrors returns the text of the package's own error and the text of
// its dependencies' errors.
func devLaunchErrors(pkg devLaunchListed) (own, deps string) {
	if pkg.Error != nil {
		own = pkg.Error.Err
	}
	var all []string
	for _, e := range pkg.DepsErrors {
		if e != nil {
			all = append(all, e.Err)
		}
	}
	return own, strings.Join(all, "\n")
}

// devLaunchCheckPairs is check (2), over the listings of go list -e with each
// tag set of devLaunchTagSets, by its tags, of internal/hostlayout and of each
// folder of devPkgs (below the module). With the dev tag alone no listed
// package has an error or a dependency's error, and every folder but
// internal/hostlayout lists internal/hostlayout among its dependencies. With
// each pairing, internal/hostlayout's own error, and every other listed
// package's error or dependency error, holds the conflict package name. With
// no listing and no folder it passes.
func devLaunchCheckPairs(module string, listings map[string][]devLaunchListed, devPkgs []string) []string {
	if len(devPkgs) == 0 && len(listings) == 0 {
		return nil
	}
	folders := []string{devLaunchHostlayout}
	for _, dir := range devPkgs {
		if !slices.Contains(folders, dir) {
			folders = append(folders, dir)
		}
	}
	var problems []string
	for _, tags := range devLaunchTagSets {
		pkgs, ok := listings[tags]
		if !ok {
			problems = append(problems, fmt.Sprintf("no listing with the tags %s", tags))
			continue
		}
		for _, folder := range folders {
			i := slices.IndexFunc(pkgs, func(p devLaunchListed) bool { return p.ImportPath == module+"/"+folder })
			if i < 0 {
				problems = append(problems, fmt.Sprintf("%s is not in the listing with the tags %s", folder, tags))
				continue
			}
			own, deps := devLaunchErrors(pkgs[i])
			switch {
			case tags == devLaunchTag && (own != "" || deps != ""):
				problems = append(problems, fmt.Sprintf("%s does not load with %s alone: %s", folder, devLaunchTag, strings.TrimSpace(own+"\n"+deps)))
			case tags == devLaunchTag && folder != devLaunchHostlayout && !slices.Contains(pkgs[i].Deps, module+"/"+devLaunchHostlayout):
				problems = append(problems, fmt.Sprintf("%s holds a dev-tagged file and does not import %s", folder, devLaunchHostlayout))
			case tags != devLaunchTag && folder == devLaunchHostlayout && !strings.Contains(own, devLaunchConflictPackage):
				problems = append(problems, fmt.Sprintf("%s loads with the tags %s: its own error is %q, and it must name %s", folder, tags, own, devLaunchConflictPackage))
			case tags != devLaunchTag && folder != devLaunchHostlayout && !strings.Contains(own+"\n"+deps, devLaunchConflictPackage):
				problems = append(problems, fmt.Sprintf("%s loads with the tags %s: no error of it or of its dependencies names %s", folder, tags, devLaunchConflictPackage))
			}
		}
	}
	return problems
}

// devLaunchPairProblems runs check (2) on a tree: it finds the folders that
// hold a dev-tagged file, asks list for the listing of each tag set, and
// decodes it. With no dev-tagged file and none that names the tag it asks for
// nothing.
func devLaunchPairProblems(fsys fs.FS, module string, list func(tags string, patterns []string) string) []string {
	folders, named, err := devLaunchPackages(fsys)
	if err != nil {
		return []string{"walking the tree: " + err.Error()}
	}
	if len(folders) == 0 && !named {
		return nil
	}
	if _, err := fs.Stat(fsys, devLaunchConflictFile); err != nil {
		return []string{devLaunchConflictFile + ": the conflict file is missing, and the pairs would load"}
	}
	patterns := []string{"./" + devLaunchHostlayout + "/"}
	for _, dir := range folders {
		if dir != devLaunchHostlayout {
			patterns = append(patterns, "./"+dir+"/")
		}
	}
	listings := map[string][]devLaunchListed{}
	for _, tags := range devLaunchTagSets {
		pkgs, err := devLaunchDecode(list(tags, patterns))
		if err != nil {
			return []string{fmt.Sprintf("the listing with the tags %s cannot be decoded: %v", tags, err)}
		}
		listings[tags] = pkgs
	}
	return devLaunchCheckPairs(module, listings, folders)
}

var (
	devLaunchBuildRef   = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])` + devLaunchBuildTarget + `($|[^A-Za-z0-9_.-])`)
	devLaunchTestRef    = regexp.MustCompile(`(^|[^A-Za-z0-9_.-])` + devLaunchTestTarget + `($|[^A-Za-z0-9_.-])`)
	devLaunchGoDirect   = regexp.MustCompile(`(^|[^A-Za-z0-9_-])go\s+\S`)
	devLaunchGoBuilding = regexp.MustCompile(`(^|[^A-Za-z0-9_-])go\s+(build|install|run|generate)\b`)
)

// devLaunchCheckMakefile is the first half of check (3): in a Makefile the tag
// appears only inside a recipe of devlaunch-build or test-devlaunch, and
// neither recipe names the canary or the owner channel tag. The rule of each
// target is exactly "NAME: doctor", and there is one. The recipe of
// devlaunch-build runs the Go command only through scripts/go-tool.sh (its
// exact lines are the row that adds the target); the recipe of test-devlaunch
// runs only the verb test of the helper and builds nothing. No other line names
// either target, so that no target depends on one and nothing else runs one,
// but a comment, the .PHONY line and the target's own rule line. A rule or a
// recipe line of managed-build names none of the three tags. An include is a
// problem, as its file is not read. The limit of a text check is a name that is
// assembled at run time or by make's own expansion.
func devLaunchCheckMakefile(text string) []string {
	var problems []string
	var targets []string
	rules := map[string]int{}
	continued, continuedRecipe, continuedPhony := false, false, false
	for i, line := range strings.Split(text, "\n") {
		recipe := strings.HasPrefix(line, "\t")
		phony := continued && continuedPhony || makePhony.MatchString(line)
		var ruleOf []string
		if continued {
			recipe = continuedRecipe
		} else if !recipe {
			trimmed := strings.TrimSpace(line)
			if m := makeRuleLine.FindStringSubmatch(line); m != nil {
				targets = strings.Fields(m[1])
				ruleOf = targets
			} else if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
				targets = nil
			}
		}
		wasContinued := continued
		continued = strings.HasSuffix(line, "\\")
		continuedRecipe = recipe
		continuedPhony = phony
		trimmed := strings.TrimSpace(line)
		sole := ""
		if len(targets) == 1 {
			sole = targets[0]
		}
		inBuild := recipe && sole == devLaunchBuildTarget
		inTest := recipe && sole == devLaunchTestTarget
		inManaged := slices.Contains(targets, devLaunchManagedTarget) && (recipe || ruleOf != nil)

		var problem string
		if !recipe && !wasContinued && makeInclude.MatchString(trimmed+" ") {
			problem = "includes another makefile, which this check does not read"
		}
		if problem == "" && strings.Contains(line, devLaunchTag) && !inBuild && !inTest {
			problem = fmt.Sprintf("names %s outside the recipes of %s and %s", devLaunchTag, devLaunchBuildTarget, devLaunchTestTarget)
		}
		if problem == "" && (inBuild || inTest) && (strings.Contains(line, canaryTag) || strings.Contains(line, ownerTag)) {
			problem = fmt.Sprintf("the recipe of %s names %s or %s, and the tag is never paired", sole, canaryTag, ownerTag)
		}
		if problem == "" && inManaged && (strings.Contains(line, devLaunchTag) || strings.Contains(line, canaryTag) || strings.Contains(line, ownerTag)) {
			problem = devLaunchManagedTarget + " names a build tag, and none is allowed"
		}
		for _, target := range []string{devLaunchBuildTarget, devLaunchTestTarget} {
			if problem != "" || !slices.Contains(ruleOf, target) {
				continue
			}
			rules[target]++
			switch {
			case line != target+": doctor":
				problem = fmt.Sprintf("the rule of %s is %q, and nothing but %q is allowed: doctor its sole prerequisite, no other target, no recipe on the rule line", target, line, target+": doctor")
			case rules[target] > 1:
				problem = fmt.Sprintf("a second rule of %s, and one is allowed", target)
			}
		}
		if problem == "" && inBuild && devLaunchGoDirect.MatchString(line) {
			problem = "the recipe of " + devLaunchBuildTarget + " runs go directly, and nothing but scripts/go-tool.sh is allowed"
		}
		if problem == "" && inTest {
			for _, m := range ownerGoToolVerb.FindAllStringSubmatch(line, -1) {
				if m[1] != "test" {
					problem = fmt.Sprintf("the recipe of %s runs the Go command %s, and nothing but test is allowed", devLaunchTestTarget, m[1])
				}
			}
			if problem == "" && devLaunchGoBuilding.MatchString(line) {
				problem = "the recipe of " + devLaunchTestTarget + " runs go directly to build or run"
			}
		}
		for _, ref := range []struct {
			name string
			re   *regexp.Regexp
		}{{devLaunchBuildTarget, devLaunchBuildRef}, {devLaunchTestTarget, devLaunchTestRef}} {
			if problem != "" || !ref.re.MatchString(line) || strings.HasPrefix(trimmed, "#") || phony {
				continue
			}
			own := false
			if m := makeRuleLine.FindStringSubmatch(line); m != nil && !recipe && !wasContinued {
				own = !ref.re.MatchString(line[len(m[1])+1:])
			}
			if !own {
				problem = "another line names " + ref.name
			}
		}
		if problem != "" {
			problems = append(problems, fmt.Sprintf("Makefile:%d: %s", i+1, problem))
		}
	}
	return problems
}

// devLaunchCheckNoMentionUnder is the second half of check (3): no file under
// the folders names the tag, anywhere, and none names either target outside a
// comment line. A folder that is not there passes.
func devLaunchCheckNoMentionUnder(fsys fs.FS, folders ...string) []string {
	var problems []string
	for _, folder := range folders {
		err := fs.WalkDir(fsys, folder, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				return err
			}
			problems = append(problems, devLaunchMentions(p, string(data))...)
			return nil
		})
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, folder+": "+err.Error())
		}
	}
	return problems
}

// devLaunchMentions reports each line of a file's text that names the tag
// anywhere, and each line outside a comment line that names either target.
func devLaunchMentions(name, text string) []string {
	var problems []string
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, devLaunchTag) {
			problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, devLaunchTag))
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, target := range []string{devLaunchBuildTarget, devLaunchTestTarget} {
			if strings.Contains(line, target) {
				problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, target))
			}
		}
	}
	return problems
}

// devLaunchCheckWorkflow is check (4): no file under .github names the tag,
// even in a comment, and no line outside a comment line names the build target.
// The test target is not read here.
func devLaunchCheckWorkflow(files map[string]string) []string {
	var problems []string
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		for i, line := range strings.Split(files[name], "\n") {
			switch {
			case strings.Contains(line, devLaunchTag):
				problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, devLaunchTag))
			case !strings.HasPrefix(strings.TrimSpace(line), "#") && strings.Contains(line, devLaunchBuildTarget):
				problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, devLaunchBuildTarget))
			}
		}
	}
	return problems
}

// devLaunchHostPrefixes are the starts of the fixed host paths of the
// production layout, which only internal/hostlayout may write.
var devLaunchHostPrefixes = []string{"/etc/ataniq", "/usr/lib/ataniq", "/var/lib/ataniq", "/run/ataniq"}

// devLaunchHostPathAllowed are the non-test Go files outside internal/hostlayout
// that hold such a literal and may keep it, one per line, each with its reason.
// A file leaves the list when it reads its path from the layout. The repository
// test fails when a file of the list is not in the tree.
var devLaunchHostPathAllowed = []string{
	"cmd/ataniq-desk/conf_linux.go", // the desk reads one fixed path (design R2); untagged, on the desk's closure
	"internal/activation/record.go", // debt: moves to internal/hostlayout (design R2)
}

// devLaunchCheckHostPaths is check (7): no non-test Go file outside
// internal/hostlayout/, in a folder that ./... reads, and not one of allowed,
// holds a string literal, interpreted or raw, that starts with a path of
// devLaunchHostPrefixes. A file that does not parse is a problem. Comments and
// test files are not read. The limit of the check is a path that is built by
// joining parts or by a constant expression: it is not seen.
func devLaunchCheckHostPaths(fsys fs.FS, allowed []string) []string {
	var problems []string
	err := devLaunchWalkGo(fsys, func(p string, data []byte) {
		if strings.HasSuffix(p, "_test.go") || inGoSkippedDir(p) || strings.HasPrefix(p, devLaunchHostlayout+"/") || slices.Contains(allowed, p) {
			return
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, p, data, 0)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: does not parse: %v", p, err))
			return
		}
		ast.Inspect(file, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, prefix := range devLaunchHostPrefixes {
				if strings.HasPrefix(value, prefix) {
					problems = append(problems, fmt.Sprintf("%s:%d: the literal %q fixes a host path outside internal/hostlayout", p, fset.Position(lit.Pos()).Line, value))
					break
				}
			}
			return true
		})
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// TestDevLaunchTag holds the checks of the build tag on the repository.
func TestDevLaunchTag(t *testing.T) {
	dir := root(t)
	repo := os.DirFS(dir)

	t.Run("1_placement", func(t *testing.T) {
		reportCanaryProblems(t, devLaunchCheckPlacement(repo))
	})

	t.Run("2_never_paired", func(t *testing.T) {
		module := strings.TrimSpace(goListOnce(t, []string{"list", "-m"}))
		list := func(tags string, patterns []string) string {
			return goListOnce(t, append([]string{"list", "-e", "-tags", tags, devLaunchListFields}, patterns...))
		}
		reportCanaryProblems(t, devLaunchPairProblems(repo, module, list))
	})

	t.Run("3_makefile_and_scripts", func(t *testing.T) {
		makefile, err := os.ReadFile(filepath.Join(dir, "Makefile"))
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, devLaunchCheckMakefile(string(makefile)))
		reportCanaryProblems(t, devLaunchCheckNoMentionUnder(repo, "scripts", "deploy"))
	})

	t.Run("4_workflow", func(t *testing.T) {
		files, err := canaryGithubFiles(repo)
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, devLaunchCheckWorkflow(files))
	})

	t.Run("7_no_fixed_host_path_outside_layout", func(t *testing.T) {
		reportCanaryProblems(t, devLaunchCheckHostPaths(repo, devLaunchHostPathAllowed))
		// Every file of the list is there, so that a rename or a removal cannot
		// leave the list behind.
		for _, p := range devLaunchHostPathAllowed {
			if _, err := fs.Stat(repo, p); err != nil {
				t.Errorf("%s is in devLaunchHostPathAllowed and is not in the tree: %v", p, err)
			}
		}
	})
}

// devLaunchSource is a sample Go file with the constraint line, if any.
func devLaunchSource(expr string) *fstest.MapFile {
	if expr == "" {
		return goSource("")
	}
	return goSource(devLaunchHeader(expr))
}

const (
	devLaunchOn      = "linux && ataniq_devlaunch"
	devLaunchOffExpr = "linux && !ataniq_devlaunch"
	devLaunchPair    = "linux && ataniq_devlaunch && (ataniq_canary || ataniq_ownerchannel)"
)

func TestDevLaunchTagPlacementCheck(t *testing.T) {
	listed := fstest.MapFS{
		devLaunchConflictFile:                                     devLaunchSource(devLaunchPair),
		"internal/hostlayout/layout_release.go":                   devLaunchSource("!ataniq_devlaunch"),
		"internal/hostlayout/layout_release_test.go":              devLaunchSource("!ataniq_devlaunch"),
		"internal/hostlayout/layout_devlaunch_test.go":            devLaunchSource(devLaunchOn),
		"cmd/ataniqd/devlaunch_off_linux.go":                      devLaunchSource(devLaunchOffExpr),
		"cmd/ataniqd/devlaunch_waiver_linux_test.go":              devLaunchSource(devLaunchOn),
		"internal/leaddaemon/devlaunch_release_test.go":           devLaunchSource(devLaunchOffExpr),
		"internal/leaddaemon/unrelated.go":                        devLaunchSource("linux"),
		"internal/leaddaemon/not_tagged_devlaunch_x.go":           devLaunchSource(""),
		"internal/other/anything.go":                              devLaunchSource("linux"),
		".hidden/nested/go.mod":                                   {Data: []byte("module nested\n")},
		".hidden/nested/devlaunch_linux.go":                       devLaunchSource(devLaunchOn),
		"internal/leaddaemon/devlaunch_ignored.txt":               {Data: []byte("not a Go file")},
		"internal/leaddaemon/tag_in_the_body.go":                  {Data: []byte("package x\n\n// the tag " + devLaunchTag + " is named in a comment only\n")},
		"internal/launcher/devlaunch_off_linux_test.go":           devLaunchSource(devLaunchOffExpr),
		"internal/launcher/devlaunch_linux_test.go":               devLaunchSource(devLaunchOn),
		"internal/activation/profile_release.go":                  devLaunchSource("!ataniq_devlaunch"),
		"internal/leadholder/sandboxstart/devlaunch_off_linux.go": devLaunchSource(devLaunchOffExpr),
	}
	for _, p := range devLaunchTaggedFiles {
		listed[p] = devLaunchSource(devLaunchOn)
	}

	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		want  string // a substring of the one problem, or "" for none
	}{
		{"empty_tree", fstest.MapFS{}, ""},
		{"listed_files_pass", listed, ""},
		{"tagged_file_outside_the_list", fstest.MapFS{"internal/hostlayout/devlaunch_extra_linux.go": devLaunchSource(devLaunchOn)},
			"outside the listed files; a new dev-tagged file needs a reviewed edit of devLaunchTaggedFiles"},
		{"tagged_file_without_linux", fstest.MapFS{"cmd/ataniqd/devlaunch_linux.go": devLaunchSource("ataniq_devlaunch")},
			"is built without linux and the tag together"},
		{"plus_build_line_only", fstest.MapFS{"cmd/ataniqd/devlaunch_linux.go": goSource("// +build linux,ataniq_devlaunch")},
			"not in a go:build line that the go command applies"},
		{"tagged_file_in_testdata", fstest.MapFS{"internal/leaddaemon/testdata/x/devlaunch_request_linux.go": devLaunchSource(devLaunchOn)},
			"in a folder that ./... and make test-devlaunch skip"},
		{"release_file_built_with_the_tag", fstest.MapFS{"cmd/ataniqd/devlaunch_off_linux.go": devLaunchSource(devLaunchOn)},
			"is built with the tag"},
		{"tagged_test_outside_allowed_folders", fstest.MapFS{"internal/other/devlaunch_test.go": devLaunchSource(devLaunchOn)},
			"outside the listed files"},
		{"conflict_file_wrong_constraint", fstest.MapFS{devLaunchConflictFile: devLaunchSource(devLaunchOn)},
			"is built when the dev tag is not paired with the canary or the owner channel tag"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckPlacement(tc.files)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for a tree that is allowed: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("problems %q, want exactly one that holds %q", got, tc.want)
			}
		})
	}
}

// devLaunchWriteModule writes the files of a sample module into a temporary
// folder and returns it.
func devLaunchWriteModule(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// devLaunchSampleModule is a sample module with the layout of internal/hostlayout
// as the guard expects it, and a dev command that imports it.
func devLaunchSampleModule() map[string]string {
	return map[string]string{
		"go.mod":                                  "module example.test/m\n\ngo 1.21\n",
		"internal/hostlayout/layout_release.go":   devLaunchHeader("!ataniq_devlaunch") + "\n\npackage hostlayout\n\nconst Mode = \"release\"\n",
		"internal/hostlayout/layout_devlaunch.go": devLaunchHeader(devLaunchOn) + "\n\npackage hostlayout\n\nconst Mode = \"devlaunch\"\n",
		devLaunchConflictFile:                     devLaunchHeader(devLaunchPair) + "\n\npackage " + devLaunchConflictPackage + "\n",
		"cmd/ataniqd/main.go":                     "package main\n\nfunc main() {}\n",
		"cmd/ataniqd/devlaunch_linux.go": devLaunchHeader(devLaunchOn) +
			"\n\npackage main\n\nimport \"example.test/m/internal/hostlayout\"\n\nvar mode = hostlayout.Mode\n",
	}
}

func TestDevLaunchTagNeverPairedCheck(t *testing.T) {
	const module = "example.test/m"
	for _, tc := range []struct {
		name   string
		change map[string]string // files to set over the sample; "" removes a file
		want   string            // a substring of a problem, or "" for none
	}{
		{"no_tagged_file", map[string]string{
			"internal/hostlayout/layout_release.go": "", "internal/hostlayout/layout_devlaunch.go": "", devLaunchConflictFile: "", "cmd/ataniqd/devlaunch_linux.go": "",
		}, ""},
		{"conflict_refuses_every_pair", nil, ""},
		{"same_package_name_builds_the_pair", map[string]string{
			devLaunchConflictFile: devLaunchHeader(devLaunchPair) + "\n\npackage hostlayout\n",
		}, "loads with the tags " + devLaunchTag + "," + canaryTag},
		{"dev_tag_alone_fails_to_load", map[string]string{
			devLaunchConflictFile: devLaunchHeader(devLaunchOn) + "\n\npackage " + devLaunchConflictPackage + "\n",
		}, "does not load with " + devLaunchTag + " alone"},
		{"dev_package_without_hostlayout", map[string]string{
			"cmd/ataniqd/devlaunch_linux.go": devLaunchHeader(devLaunchOn) + "\n\npackage main\n\nvar mode = \"x\"\n",
		}, "holds a dev-tagged file and does not import internal/hostlayout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := devLaunchSampleModule()
			for name, content := range tc.change {
				if content == "" {
					delete(files, name)
				} else {
					files[name] = content
				}
			}
			dir := devLaunchWriteModule(t, files)
			list := func(tags string, patterns []string) string {
				return goListIn(t, dir, append([]string{"-e", "-tags", tags, devLaunchListFields}, patterns...)...)
			}
			got := devLaunchPairProblems(os.DirFS(dir), module, list)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for a sample that is right: %v", got)
				}
				return
			}
			if !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, tc.want) }) {
				t.Fatalf("problems %q, want one that holds %q", got, tc.want)
			}
		})
	}

	t.Run("unreadable_listing", func(t *testing.T) {
		dir := devLaunchWriteModule(t, devLaunchSampleModule())
		got := devLaunchPairProblems(os.DirFS(dir), module, func(string, []string) string { return "{not json" })
		if len(got) != 1 || !strings.Contains(got[0], "cannot be decoded") {
			t.Fatalf("problems %q", got)
		}
	})
	t.Run("conflict_file_missing", func(t *testing.T) {
		files := devLaunchSampleModule()
		delete(files, devLaunchConflictFile)
		dir := devLaunchWriteModule(t, files)
		got := devLaunchPairProblems(os.DirFS(dir), module, func(string, []string) string { return "" })
		if len(got) != 1 || !strings.Contains(got[0], "the conflict file is missing") {
			t.Fatalf("problems %q", got)
		}
	})
}

// devLaunchMk joins the lines of a sample Makefile.
func devLaunchMk(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func TestDevLaunchTagMakefileCheck(t *testing.T) {
	const (
		tab        = "\t"
		buildRule  = "devlaunch-build: doctor"
		testRule   = "test-devlaunch: doctor"
		buildLine  = tab + "@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniqd ./cmd/ataniqd"
		testLine   = tab + "@sh scripts/go-tool.sh test -tags ataniq_devlaunch ./internal/hostlayout/"
		otherRule  = "other: doctor"
		otherLine  = tab + "@sh scripts/go-tool.sh test ./..."
		phonyLine  = ".PHONY: devlaunch-build test-devlaunch other"
		phonyBreak = ".PHONY: other \\"
	)
	for _, tc := range []struct {
		name string
		text string
		want string // a substring of the one problem, or "" for none
	}{
		{"no_target", devLaunchMk(".PHONY: other", otherRule, otherLine), ""},
		{"tag_in_build_recipe", devLaunchMk(phonyLine, "# devlaunch-build builds the dev daemon", buildRule, tab+"@mkdir -p build/devlaunch", buildLine, otherRule, otherLine), ""},
		{"tag_in_test_recipe", devLaunchMk(phonyBreak, tab+"test-devlaunch", testRule, testLine, tab+"@sh scripts/go-tool.sh test ./cmd/ataniqd/ \\", tab+tab+"-tags ataniq_devlaunch", otherRule, otherLine), ""},
		{"tag_outside_the_recipes", devLaunchMk(otherRule, tab+"@sh scripts/go-tool.sh test -tags ataniq_devlaunch ./..."), "names ataniq_devlaunch outside the recipes"},
		{"recipe_names_both_tags", devLaunchMk(buildRule, tab+"@sh scripts/go-tool.sh build -tags ataniq_devlaunch,ataniq_canary ./cmd/ataniqd"), "the tag is never paired"},
		{"rule_has_other_prerequisite", devLaunchMk("devlaunch-build: doctor other", buildLine), "nothing but \"devlaunch-build: doctor\" is allowed"},
		{"test_recipe_builds", devLaunchMk(testRule, tab+"@sh scripts/go-tool.sh build -tags ataniq_devlaunch ./cmd/ataniqd"), "runs the Go command build"},
		{"other_target_depends_on_it", devLaunchMk(buildRule, buildLine, "release: devlaunch-build"), "another line names devlaunch-build"},
		{"another_line_names_the_target", devLaunchMk(testRule, testLine, otherRule, tab+"@$(MAKE) test-devlaunch"), "another line names test-devlaunch"},
		{"managed_build_names_a_tag", devLaunchMk("managed-build: doctor", tab+"@sh scripts/go-tool.sh build -tags ataniq_canary ./cmd/ataniqd"), "managed-build names a build tag"},
		{"includes_another_makefile", devLaunchMk("include other.mk"), "includes another makefile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckMakefile(tc.text)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for a Makefile that is allowed: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("problems %q, want exactly one that holds %q", got, tc.want)
			}
		})
	}
}

func TestDevLaunchTagNoMentionUnderCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		want  string
	}{
		{"clean", fstest.MapFS{"scripts/go-tool.sh": {Data: []byte("#!/bin/sh\nexec go \"$@\"\n")}, "deploy/ai-host/README.md": {Data: []byte("nothing\n")}}, ""},
		{"scripts_names_the_tag", fstest.MapFS{"scripts/x.sh": {Data: []byte("# -tags ataniq_devlaunch\n")}}, "scripts/x.sh:1: names ataniq_devlaunch"},
		{"deploy_names_the_target", fstest.MapFS{"deploy/a/run.sh": {Data: []byte("echo\nmake devlaunch-build\n")}}, "deploy/a/run.sh:2: names devlaunch-build"},
		{"comment_line_names_the_target", fstest.MapFS{"scripts/y.sh": {Data: []byte("# make test-devlaunch runs it\n\t  # and devlaunch-build builds\n")}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckNoMentionUnder(tc.files, "scripts", "deploy")
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for files that are allowed: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("problems %q, want exactly one that holds %q", got, tc.want)
			}
		})
	}
	t.Run("a_folder_that_is_not_there", func(t *testing.T) {
		if got := devLaunchCheckNoMentionUnder(fstest.MapFS{}, "scripts", "deploy"); len(got) != 0 {
			t.Fatalf("problems %q", got)
		}
	})
}

func TestDevLaunchTagWorkflowCheck(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"clean", map[string]string{"test.yml": "jobs:\n  test:\n    steps:\n      - run: make test\n      # make test-devlaunch is not read here\n      - run: make test-devlaunch\n"}, ""},
		{"job_runs_the_build_target", map[string]string{"test.yml": "jobs:\n  b:\n    steps:\n      - run: make devlaunch-build\n"}, "test.yml:4: names devlaunch-build"},
		{"comment_names_the_tag", map[string]string{"test.yml": "# the tag is ataniq_devlaunch\njobs: {}\n"}, "test.yml:1: names ataniq_devlaunch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckWorkflow(tc.files)
			if tc.want == "" {
				if len(got) != 0 {
					t.Fatalf("problems for a workflow that is allowed: %v", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], tc.want) {
				t.Fatalf("problems %q, want exactly one that holds %q", got, tc.want)
			}
		})
	}
}

func TestDevLaunchTagHostPathCheck(t *testing.T) {
	lib := func(body string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("package lib\n\n" + body + "\n")}
	}
	for _, tc := range []struct {
		name    string
		files   fstest.MapFS
		allowed []string
		want    []string // a substring of each problem, in order; none for no problem
	}{
		{"empty_tree", fstest.MapFS{}, nil, nil},
		{"literal_in_a_sample_package", fstest.MapFS{"internal/lib/a.go": lib("const P = \"/etc/ataniq/desk.conf\"")}, nil,
			[]string{"internal/lib/a.go:3: the literal \"/etc/ataniq/desk.conf\" fixes a host path outside internal/hostlayout"}},
		{"each_prefix", fstest.MapFS{"internal/lib/a.go": lib("var P = []string{\"/etc/ataniq/a\", \"/usr/lib/ataniq/b\", \"/var/lib/ataniq/c\", \"/run/ataniq/d\"}")}, nil,
			[]string{"\"/etc/ataniq/a\"", "\"/usr/lib/ataniq/b\"", "\"/var/lib/ataniq/c\"", "\"/run/ataniq/d\""}},
		{"raw_string", fstest.MapFS{"internal/lib/a.go": lib("const P = `/run/ataniq/sock`")}, nil, []string{"\"/run/ataniq/sock\""}},
		{"inside_hostlayout", fstest.MapFS{"internal/hostlayout/a.go": lib("const P = \"/etc/ataniq/desk.conf\"")}, nil, nil},
		{"test_file", fstest.MapFS{"internal/lib/a_test.go": lib("const P = \"/etc/ataniq/desk.conf\"")}, nil, nil},
		{"allow_listed_file", fstest.MapFS{"cmd/x/conf.go": lib("const P = \"/etc/ataniq/desk.conf\"")}, []string{"cmd/x/conf.go"}, nil},
		{"comment_only", fstest.MapFS{"internal/lib/a.go": lib("// the file is /etc/ataniq/desk.conf\n/* and /run/ataniq/x */\nconst P = 1")}, nil, nil},
		{"other_paths_pass", fstest.MapFS{"internal/lib/a.go": lib("var P = []string{\"/etc/passwd\", \"/var/lib/authority-host\", \"/run/user/1000\", \"etc/ataniq\"}")}, nil, nil},
		{"unparsable_file", fstest.MapFS{"internal/lib/a.go": {Data: []byte("package lib\n\nfunc (\n")}}, nil, []string{"internal/lib/a.go: does not parse"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckHostPaths(tc.files, tc.allowed)
			if len(got) != len(tc.want) {
				t.Fatalf("problems %q, want %d that hold %q", got, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				if !strings.Contains(got[i], want) {
					t.Errorf("problem %d is %q, want one that holds %q", i, got[i], want)
				}
			}
		})
	}
}
