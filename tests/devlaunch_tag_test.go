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
//     channel tag; the injection code the dev build shares with canary mode is
//     the exact files of devLaunchSharedFiles with their tests, each with the
//     one constraint devLaunchSharedExpr, and the control server's release
//     handler has its exact negation; the files of the mode for one machine are
//     the exact files of devLaunchLocalFiles, each with its one constraint;
//  2. never paired: the conflict file makes the folder of internal/hostlayout
//     hold two packages when the dev tag is set with the canary tag, the owner
//     channel tag or both, which go list reports as a load error, and the dev
//     tag alone loads, with every package that holds a dev-tagged file
//     importing internal/hostlayout;
//  3. the Makefile and the scripts: the tag is named only in the recipes of
//     make devlaunch-build and make test-devlaunch, never with another tag,
//     nothing else names either target, and nothing under scripts or deploy
//     names the tag or a target outside a comment line, but scripts/suite.sh,
//     the runner of make suite, which names the test target on one line;
//  4. the workflow names neither the tag nor make devlaunch-build;
//  5. closures: the test closure of ./tests/ and the closure of the desk
//     binary, listed with the dev tag alone as well as untagged, hold no file
//     whose build constraint names the canary, the owner channel or the dev
//     tag, and the dev listing selects the same sources (for ./tests/ also the
//     same cgo settings) as the untagged one, so that ./tests/, which runs
//     once, in make test, builds the same in make test-devlaunch;
//  6. the mark: internal/buildtags answers the same text as the layout's const
//     Mark, and no file of the tree holds it but a Go file whose constraint
//     builds it only with linux and the tag (the layout's file and the dev
//     tests), never an untagged file, an off counterpart, a testdata file, a
//     page or a script;
//  7. no non-test Go file outside internal/hostlayout fixes a host path of the
//     production layout in a string literal, but the files of the debt list
//     devLaunchHostPathAllowed;
//  8. the test target and its CI job: while any Go file names the tag the
//     Makefile has make test-devlaunch, a rule of exactly "test-devlaunch:
//     doctor", once, in .PHONY, with the recipe of make test-canary for the
//     dev tag (the same grep, so that the tagged test targets stay in
//     lockstep); and test.yml has one job test-devlaunch that runs only make
//     -n bootstrap, make bootstrap and make test-devlaunch, in
//     that order, uses only the checkout and setup-go actions, so that it
//     builds and uploads nothing, never names the tag, holds no key that
//     could change what it runs or keep it from failing, and has read-only
//     permissions;
//  9. every dev main checks its host first: in each command of
//     devLaunchCommands that is not in the list devLaunchStartPending, main
//     calls entry and nothing else of the package, the first statement of
//     entry is the if that calls devStart and returns on its error, the dev
//     build's devStart reaches the layout's StartLine, CheckHost and CheckSelf,
//     and the release build's devStart is one file's return nil. An entry
//     whose command passes is refused in the list (the check cannot see the
//     list's history, so it does not hold that the list only shrinks).
//
// The exact lines of make devlaunch-build and make test-devlaunch are held by
// TestDevLaunchBuildTarget and check 8.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"ataniq/internal/buildtags"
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
	"internal/leadholder/session/devlaunch_linux.go",
	"internal/inject/sendtable/send_devlaunch.go",
	"internal/leaddaemon/devlaunch_expiry_linux.go",
	"internal/leaddaemon/devlaunch_handover_linux.go",
	"internal/leaddaemon/devlaunch_reattach_linux.go",
	"internal/leaddaemon/devlaunch_define_linux.go",
	"internal/leaddaemon/devlaunch_pk4_linux.go",
	"internal/leaddaemon/devlaunch_preflight_linux.go",
	"cmd/ataniqd/devlaunch_linux.go",
	"cmd/ataniqd/devlaunch_waiver_linux.go",
	"cmd/ataniq-holder/devlaunch_linux.go",
	"cmd/ataniq-holder/devlaunch_refusal_linux.go",
	"cmd/ataniq-holder/managed_capture_linux.go",
	"cmd/ataniq-holder/managed_inject_linux.go",
	"cmd/ataniq-holder/managed_interrupt_linux.go",
	"cmd/ataniq-holder/managed_record_linux.go",
	"cmd/ataniq-home/devlaunch_linux.go",
	"cmd/ataniq-launcher/devlaunch_linux.go",
	"cmd/ataniq-witness/devlaunch_linux.go",
	"cmd/ataniq-render/devlaunch_linux.go",
	"cmd/ataniq-render-witness/devlaunch_linux.go",
}

// devLaunchSharedFiles are the exact non-test files of the injection and
// recording code that the dev build shares with canary mode: the bridge, the
// screen recorder, the control server's inject handler, and the holder's
// status-report counters, recording hook and recorder start. Each is in the
// tree and has exactly the constraint devLaunchSharedExpr. A new one needs a
// reviewed edit of this list.
var devLaunchSharedFiles = []string{
	"cmd/ataniq-holder/record_shared_linux.go",
	"internal/leadholder/injectbridge/bridge.go",
	"internal/leadholder/injectbridge/deliverer.go",
	"internal/leadholder/injectbridge/doc.go",
	"internal/leadholder/injectbridge/hook.go",
	"internal/leadholder/injectbridge/result.go",
	"internal/leadholder/screenrec/doc.go",
	"internal/leadholder/screenrec/recorder.go",
	"internal/leadholder/screenrec/watch.go",
	"internal/leadholder/serve/inject_canary_linux.go",
}

// devLaunchSharedOffFiles are the handler of a build with neither tag, which
// has no deliverer, and its test. Each has exactly the constraint
// devLaunchSharedOffExpr.
var devLaunchSharedOffFiles = []string{
	"internal/leadholder/serve/inject_off_linux.go",
	"internal/leadholder/serve/inject_off_linux_test.go",
}

// The constraints of the shared files, as constraint.Expr prints them. The
// second negates the tags of the first, so that every linux build has exactly
// one of the two handlers.
const (
	devLaunchSharedExpr    = "linux && (ataniq_canary || ataniq_devlaunch)"
	devLaunchSharedOffExpr = "linux && !(ataniq_canary || ataniq_devlaunch)"
)

// devLaunchLocalFiles are the exact files of the mode for one machine, each with
// the one constraint it has to the letter. The mode is in the build with neither
// the dev nor the canary tag, and the two local_off files are what a build with
// one of these tags has in its place: the refusal of the mode, and its test. A
// new one needs a reviewed edit of this list.
var devLaunchLocalFiles = map[string]string{
	"cmd/ataniq-holder/local_linux.go":                           devLaunchLocalExpr,
	"cmd/ataniq-holder/local_linux_test.go":                      devLaunchLocalTestExpr,
	"cmd/ataniq-holder/local_off_linux.go":                       devLaunchSharedExpr,
	"cmd/ataniq-holder/local_off_linux_test.go":                  devLaunchSharedExpr,
	"internal/leadholder/sandboxstart/local_gate_linux.go":       devLaunchLocalExpr,
	"internal/leadholder/sandboxstart/local_linux.go":            devLaunchLocalExpr,
	"internal/leadholder/sandboxstart/local_linux_amd64_test.go": devLaunchLocalTestExpr,
	"internal/leadholder/sandboxstart/local_release_linux.go":    devLaunchLocalExpr,
}

// The constraints of the files of the mode for one machine.
const (
	devLaunchLocalExpr     = "linux && !ataniq_canary && !ataniq_devlaunch"
	devLaunchLocalTestExpr = "linux && amd64 && !ataniq_canary && !ataniq_devlaunch"
)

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

// devLaunchSuiteScript is the one file under scripts that may name the test
// target outside a comment line: the runner of make suite, which runs the
// target by its name, as CI's fourth job does. It names it on one line, the
// list of the make targets it runs, and never the build target or the tag.
const devLaunchSuiteScript = "scripts/suite.sh"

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
	devLaunchOutside   = iota // not one of the allowed files
	devLaunchTagged           // a file that needs the tag
	devLaunchConflict         // the conflict file
	devLaunchOff              // the counterpart that is built without the tag
	devLaunchShared           // injection code that needs the tag or the canary tag
	devLaunchSharedOff        // its counterpart that is built with neither
	devLaunchLocal            // a file of the mode for one machine
)

// devLaunchKind returns the kind of the file at path p, by its place and name.
func devLaunchKind(p string) int {
	if p == devLaunchConflictFile {
		return devLaunchConflict
	}
	if _, ok := devLaunchLocalFiles[p]; ok {
		return devLaunchLocal
	}
	if slices.Contains(devLaunchSharedFiles, p) || devLaunchSharedTest(p) {
		return devLaunchShared
	}
	if slices.Contains(devLaunchSharedOffFiles, p) {
		return devLaunchSharedOff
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

// devLaunchSharedTest reports whether p is a test of the shared files: any test
// in the folder of a package of canarySharedPaths, or one of the inject
// handler, by its name.
func devLaunchSharedTest(p string) bool {
	if !strings.HasSuffix(p, "_test.go") {
		return false
	}
	dir, base := path.Split(p)
	return slices.Contains(canarySharedPaths, dir) || dir == "internal/leadholder/serve/" && strings.HasPrefix(base, "inject_canary_")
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

// devLaunchExactRule is the rule of a shared file: its one go:build line is
// want to the letter, so that no other tag or term lets it into another build.
// It returns what is wrong, or "".
func devLaunchExactRule(applied []constraint.Expr, hasGoBuild bool, want string) string {
	if !hasGoBuild || len(applied) != 1 || applied[0].String() != want {
		return "does not have the one constraint " + want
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
// go command applies, and is accepted only as one of these kinds, each with its
// rule over the assignments of linux, the dev tag, the canary tag and the owner
// channel tag (see devLaunchKind): a file of devLaunchTaggedFiles, or a test
// beside them whose name holds devlaunch, that is built only with linux and the
// tag; the conflict file, built exactly when the tag is paired with another;
// a counterpart in an allowed folder, named devlaunch_off_* or holding
// _release, that is never built with the tag; and a file of
// devLaunchSharedFiles, a test of them, or a file of devLaunchSharedOffFiles,
// whose constraint is held to the letter even when it does not name the tag, as
// is that of a file of devLaunchLocalFiles.
func devLaunchCheckPlacement(fsys fs.FS) []string {
	var problems []string
	err := devLaunchWalkGo(fsys, func(p string, data []byte) {
		all, applied, hasGoBuild, bad := headerConstraintsGo(string(data))
		for _, line := range bad {
			if strings.Contains(line, devLaunchTag) {
				problems = append(problems, fmt.Sprintf("%s: unreadable build constraint %q", p, line))
			}
		}
		kind := devLaunchKind(p)
		shared := kind == devLaunchShared || kind == devLaunchSharedOff
		if !shared && kind != devLaunchLocal && !slices.ContainsFunc(all, devLaunchNames) {
			return
		}
		inApplied := slices.ContainsFunc(applied, devLaunchNames)
		rule := ""
		switch kind {
		case devLaunchTagged:
			rule = devLaunchTaggedRule(applied)
		case devLaunchConflict:
			rule = devLaunchConflictRule(applied)
		case devLaunchOff:
			rule = devLaunchOffRule(applied)
		case devLaunchShared:
			rule = devLaunchExactRule(applied, hasGoBuild, devLaunchSharedExpr)
		case devLaunchSharedOff:
			rule = devLaunchExactRule(applied, hasGoBuild, devLaunchSharedOffExpr)
		case devLaunchLocal:
			rule = devLaunchExactRule(applied, hasGoBuild, devLaunchLocalFiles[p])
		}
		switch {
		case shared:
			if rule != "" {
				problems = append(problems, fmt.Sprintf("%s: a file of the injection code %s", p, rule))
			}
		case kind == devLaunchLocal:
			if rule != "" {
				problems = append(problems, fmt.Sprintf("%s: a file of the mode for one machine %s", p, rule))
			}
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
// files that are accepted as files that need the tag, or that need it or the
// canary tag, and whether any Go file names the tag at all.
func devLaunchPackages(fsys fs.FS) (folders []string, named bool, err error) {
	err = devLaunchWalkGo(fsys, func(p string, data []byte) {
		if !devLaunchFileNames(data) {
			return
		}
		named = true
		if kind := devLaunchKind(p); (kind == devLaunchTagged || kind == devLaunchShared) && !strings.HasSuffix(p, "_test.go") {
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
// exact lines are held by TestDevLaunchBuildTarget); the recipe of test-devlaunch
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
// comment line, but scripts/suite.sh, the runner of make suite, which names the
// test target on one line. A folder that is not there passes.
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
// anywhere, and each line outside a comment line that names either target, but
// scripts/suite.sh, the runner of make suite, which names the test target on
// one line: that line is no problem, and a second one is. The name is the
// file's slash path below the root of the tree.
func devLaunchMentions(name, text string) []string {
	var problems []string
	allowed := 0
	if name == devLaunchSuiteScript {
		allowed = 1
	}
	for i, line := range strings.Split(text, "\n") {
		if strings.Contains(line, devLaunchTag) {
			problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, devLaunchTag))
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		for _, target := range []string{devLaunchBuildTarget, devLaunchTestTarget} {
			if !strings.Contains(line, target) {
				continue
			}
			if target == devLaunchTestTarget && allowed > 0 {
				allowed--
				continue
			}
			problems = append(problems, fmt.Sprintf("%s:%d: names %s", name, i+1, target))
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

// devLaunchClosureSets are the tag settings check (5) lists the closures under:
// none, and the dev tag alone, which is how make test-devlaunch runs. The
// pairings of the dev tag are not listed: the dev tag with the canary or the
// owner channel tag does not load where internal/hostlayout is imported
// (check 2), and no target builds them. closureTagSets, which the pack
// inventory also reads, stays as it is.
var devLaunchClosureSets = []string{"", devLaunchTag}

// devLaunchListClosure lists and decodes the closure under tags. An error of
// either step is the one problem returned.
func devLaunchListClosure(list func(tags string) (string, error), tags string) ([]closurePackage, []string) {
	listing, err := list(tags)
	if err == nil {
		var pkgs []closurePackage
		if pkgs, err = decodeClosure(listing); err == nil {
			return pkgs, nil
		}
	}
	return nil, []string{fmt.Sprintf("tags %q: %v", tags, err)}
}

// devLaunchCheckTestsClosure is the first half of check (5): the test closure
// of ./tests/, listed with list (go list with closureListFlags) under each set
// of devLaunchClosureSets, holds no file whose constraint names one of the
// three tags (checkTestsClosure, which reads the files a constraint leaves out
// too), and the dev listing selects the same sources and cgo settings as the
// untagged one (compareClosureInputs), so that ./tests/, which runs once, in
// make test, builds the same in make test-devlaunch. A listing or decode error
// is a problem, and so is an untagged closure that selects no source. When the
// untagged listing fails there is nothing to compare with, and the walk stops.
func devLaunchCheckTestsClosure(list func(tags string) (string, error), testsDir string, headers *closureHeaders) []string {
	var problems, untagged []string
	for _, tags := range devLaunchClosureSets {
		pkgs, bad := devLaunchListClosure(list, tags)
		if bad != nil {
			problems = append(problems, bad...)
			if tags == "" {
				return problems
			}
			continue
		}
		problems = append(problems, checkTestsClosure(tags, pkgs, testsDir, headers)...)
		in := closureInputs(pkgs, testsDir)
		if tags == "" {
			if len(in) == 0 {
				return append(problems, "the untagged build of ./tests/ selects no source")
			}
			untagged = in
			continue
		}
		problems = append(problems, compareClosureInputs(tags, untagged, in)...)
	}
	return problems
}

// devLaunchCheckDeskClosure is the second half of check (5): the closure of
// the desk binary, listed with list (go list with deskListFlags) under each
// set of devLaunchClosureSets, passes checkDeskClosure, and the dev listing
// selects the sources of this repository's packages that the untagged one
// does. A listing or decode error is a problem, and when the untagged one
// fails the walk stops.
func devLaunchCheckDeskClosure(list func(tags string) (string, error)) []string {
	var problems, untagged []string
	for _, tags := range devLaunchClosureSets {
		pkgs, bad := devLaunchListClosure(list, tags)
		if bad != nil {
			problems = append(problems, bad...)
			if tags == "" {
				return problems
			}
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

// devLaunchCheckClosures is check (5): both halves, over the closure of
// ./tests/ (listTests) and of ./cmd/ataniq-desk/ (listDesk).
func devLaunchCheckClosures(listTests, listDesk func(tags string) (string, error), testsDir string, headers *closureHeaders) []string {
	return append(devLaunchCheckTestsClosure(listTests, testsDir, headers), devLaunchCheckDeskClosure(listDesk)...)
}

// devLaunchLayoutFile is the file of the layout that declares the mark.
const devLaunchLayoutFile = "internal/hostlayout/layout_devlaunch.go"

// devLaunchCheckMarkSource is the first half of check (6): the layout's const
// Mark, if the layout file is in the tree, is a package-level constant with a
// plain string literal for its value that is equal to mark, the text
// internal/buildtags answers, which is what a release scans the binaries for.
// The two are copies of one text that nothing else holds equal. An empty mark
// is a problem, a missing const or a value that is not a literal is a problem,
// and a missing layout file is none (an empty set passes).
func devLaunchCheckMarkSource(fsys fs.FS, mark string) []string {
	if mark == "" {
		return []string{"the mark is empty"}
	}
	data, err := fs.ReadFile(fsys, devLaunchLayoutFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return []string{devLaunchLayoutFile + ": " + err.Error()}
	}
	file, err := parser.ParseFile(token.NewFileSet(), devLaunchLayoutFile, data, parser.SkipObjectResolution)
	if err != nil {
		return []string{fmt.Sprintf("%s: does not parse: %v", devLaunchLayoutFile, err)}
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if name.Name != "Mark" {
					continue
				}
				var lit *ast.BasicLit
				if i < len(vs.Values) {
					lit, _ = vs.Values[i].(*ast.BasicLit)
				}
				if lit == nil || lit.Kind != token.STRING {
					return []string{devLaunchLayoutFile + ": const Mark is not a plain string literal"}
				}
				value, err := strconv.Unquote(lit.Value)
				switch {
				case err != nil:
					return []string{fmt.Sprintf("%s: const Mark does not unquote: %v", devLaunchLayoutFile, err)}
				case value != mark:
					return []string{fmt.Sprintf("%s: const Mark is %q, and internal/buildtags answers %q", devLaunchLayoutFile, value, mark)}
				}
				return nil
			}
		}
	}
	return []string{devLaunchLayoutFile + ": no package-level const Mark"}
}

// devLaunchCheckMark is the second half of check (6): no file of the tree holds
// mark but a Go file, outside the folders ./... skips, whose applied build
// constraint is built only when linux and the dev tag are both set, and is
// built for linux with the tag alone (devLaunchTaggedRule): the layout's file
// and the dev tests. The walk reads every file, Go or not, and so catches the
// text in a Markdown page, a script or a testdata file, and it is accepted by
// the constraint, never by the file's name or folder. It skips what
// skipCanaryDir skips (.git, the top-level build folder, a nested module
// inside a folder ./... skips) and the top-level dist, which are ignored build
// output. It does not read a symbolic link to a folder, nor one whose target
// is missing, nor a file that is not a regular file (a socket, a pipe); any
// other file that cannot be read is a problem. An empty mark is a problem, as
// every file holds the empty text. The walk reads the working tree, not git's
// list, so an untracked file that quotes the mark fails it too.
func devLaunchCheckMark(fsys fs.FS, mark string) []string {
	if mark == "" {
		return []string{"the mark is empty"}
	}
	var problems []string
	needle := []byte(mark)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot be read: %v", p, err))
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != "." && (skipCanaryDir(fsys, p, d.Name()) || p == "dist") {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if fi, err := fs.Stat(fsys, p); err != nil || !fi.Mode().IsRegular() {
				return nil
			}
		} else if !d.Type().IsRegular() {
			return nil
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot be read: %v", p, err))
			return nil
		}
		if !bytes.Contains(data, needle) {
			return nil
		}
		reason := ""
		if !strings.HasSuffix(p, ".go") {
			reason = "it is not a Go file"
		} else if inGoSkippedDir(p) {
			reason = "it lies in a folder that ./... and make test-devlaunch skip"
		} else {
			_, applied, _, _ := headerConstraintsGo(string(data))
			if rule := devLaunchTaggedRule(applied); rule != "" {
				reason = "its build constraint " + rule
			}
		}
		if reason != "" {
			problems = append(problems, fmt.Sprintf("%s: holds the dev build's mark, which only a Go file built with linux and the dev tag alone may hold, and %s", p, reason))
		}
		return nil
	})
	if err != nil {
		problems = append(problems, "walking the tree: "+err.Error())
	}
	return problems
}

// devLaunchCommands are the commands built with the tag that have dev code
// (design section 1.1; make devlaunch-build builds all seven, both witnesses
// and the render broker included): check (9) reads each folder. The render broker's dev file also holds its stand-in switch
// (devlaunch_standin_test.go holds its closure).
var devLaunchCommands = []string{"cmd/ataniqd", "cmd/ataniq-holder", "cmd/ataniq-home", "cmd/ataniq-launcher", "cmd/ataniq-witness",
	"cmd/ataniq-render", "cmd/ataniq-render-witness"}

// devLaunchPendingEntry is a command whose dev build does not pass check (9)
// yet, with the reason and the row that removes it from the list.
type devLaunchPendingEntry struct {
	command, reason string
}

// devLaunchStartPending are the commands whose dev build does not yet check
// its host before anything else (design section 4.2: every dev binary does).
// Check (9) refuses an entry whose command passes, one that names a command
// outside devLaunchCommands and one that repeats, so an entry leaves the list
// in the commit that makes its command pass. It cannot see the list's history:
// an entry added for a command that fails is accepted, and review refuses it
// (no row adds one). The rest of the commands are held to the shape of the
// witness's and the home's start.
var devLaunchStartPending = []devLaunchPendingEntry{
	{"cmd/ataniqd", "its dev files hold the banner setter and the waiver commands but no start check; the row devlaunch-start-checks gives it devStart and the entry that calls it, with its tagged TestDevStartRefusesProductionHost"},
}

// devLaunchHostlayoutImport is the import path of the layout, whose calls
// check (9) looks for.
const devLaunchHostlayoutImport = "ataniq/internal/hostlayout"

// devLaunchStartCalls are the functions of the layout that the code a dev
// start runs must call: the mark line, the host's markers, the binary's own
// place.
var devLaunchStartCalls = []string{"StartLine", "CheckHost", "CheckSelf"}

// devLaunchMainFile is a non-test Go file of a command, parsed, and whether
// the dev build and the release build select it.
type devLaunchMainFile struct {
	name         string
	file         *ast.File
	dev, release bool
}

// devLaunchDecl is a package-level function with the file that declares it.
type devLaunchDecl struct {
	fn   *ast.FuncDecl
	file devLaunchMainFile
}

// devLaunchContext is the build context of one build of a command, over fsys:
// linux on amd64 without cgo, with the given tags.
func devLaunchContext(fsys fs.FS, tags ...string) *build.Context {
	ctx := build.Default
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "linux", "amd64", false
	ctx.BuildTags = tags
	ctx.JoinPath = path.Join
	ctx.OpenFile = func(p string) (io.ReadCloser, error) { return fsys.Open(p) }
	ctx.IsDir = func(p string) bool {
		fi, err := fs.Stat(fsys, p)
		return err == nil && fi.IsDir()
	}
	ctx.HasSubdir = func(root, dir string) (string, bool) { return "", false }
	ctx.ReadDir = func(dir string) ([]fs.FileInfo, error) {
		entries, err := fs.ReadDir(fsys, dir)
		if err != nil {
			return nil, err
		}
		infos := make([]fs.FileInfo, 0, len(entries))
		for _, e := range entries {
			fi, err := e.Info()
			if err != nil {
				return nil, err
			}
			infos = append(infos, fi)
		}
		return infos, nil
	}
	return &ctx
}

// devLaunchReadMain parses the non-test Go files of the command folder, no
// subfolder, and asks the go command's own rule (go/build's MatchFile) which
// of them the dev build and the release build select. It answers the problems
// of a folder or a file it cannot read, in which case the files are not used.
func devLaunchReadMain(fsys fs.FS, command string) ([]devLaunchMainFile, []string) {
	entries, err := fs.ReadDir(fsys, command)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, []string{command + ": the command folder is missing"}
	}
	if err != nil {
		return nil, []string{fmt.Sprintf("%s: %v", command, err)}
	}
	dev, release := devLaunchContext(fsys, devLaunchTag), devLaunchContext(fsys)
	var files []devLaunchMainFile
	var problems []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		p := path.Join(command, name)
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot be read: %v", p, err))
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), p, data, parser.SkipObjectResolution)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: does not parse: %v", p, err))
			continue
		}
		f := devLaunchMainFile{name: p, file: parsed}
		f.dev, err = dev.MatchFile(command, name)
		if err == nil {
			f.release, err = release.MatchFile(command, name)
		}
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: the go command cannot decide whether it selects the file: %v", p, err))
			continue
		}
		files = append(files, f)
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return files, nil
}

// devLaunchDecls returns the package-level functions, by name, of the files
// that pick selects.
func devLaunchDecls(files []devLaunchMainFile, pick func(devLaunchMainFile) bool) map[string][]devLaunchDecl {
	decls := map[string][]devLaunchDecl{}
	for _, f := range files {
		if !pick(f) {
			continue
		}
		for _, d := range f.file.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil {
				decls[fn.Name.Name] = append(decls[fn.Name.Name], devLaunchDecl{fn, f})
			}
		}
	}
	return decls
}

// devLaunchCalls returns the names of the plain calls in n, a call whose
// function is a bare name, in the order they are met, each once.
func devLaunchCalls(n ast.Node) []string {
	var names []string
	if n == nil {
		return nil
	}
	ast.Inspect(n, func(n ast.Node) bool {
		if call, ok := n.(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok && !slices.Contains(names, id.Name) {
				names = append(names, id.Name)
			}
		}
		return true
	})
	return names
}

// devLaunchImportName is the name the file gives the package of the import
// path, or "" when it does not import it by a name a selector can use.
func devLaunchImportName(f *ast.File, importPath string) string {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err != nil || p != importPath {
			continue
		}
		switch {
		case imp.Name == nil:
			return path.Base(importPath)
		case imp.Name.Name == "_" || imp.Name.Name == ".":
			return ""
		}
		return imp.Name.Name
	}
	return ""
}

// devLaunchStartGuard reports whether the first statement of fn is an if that
// calls devStart in its init or its condition, is taken when the result is not
// nil, and ends in a return.
func devLaunchStartGuard(fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Body.List) == 0 {
		return false
	}
	guard, ok := fn.Body.List[0].(*ast.IfStmt)
	if !ok || guard.Body == nil || len(guard.Body.List) == 0 {
		return false
	}
	cond, ok := guard.Cond.(*ast.BinaryExpr)
	if !ok || cond.Op != token.NEQ {
		return false
	}
	if nilIdent, ok := cond.Y.(*ast.Ident); !ok || nilIdent.Name != "nil" {
		return false
	}
	called := slices.Contains(devLaunchCalls(cond.X), "devStart")
	if guard.Init != nil {
		called = called || slices.Contains(devLaunchCalls(guard.Init), "devStart")
	}
	_, returns := guard.Body.List[len(guard.Body.List)-1].(*ast.ReturnStmt)
	return called && returns
}

// devLaunchReturnsNil reports whether the body of fn is exactly return nil.
func devLaunchReturnsNil(fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Body.List) != 1 {
		return false
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	id, ok := ret.Results[0].(*ast.Ident)
	return ok && id.Name == "nil"
}

// devLaunchLayoutCalls returns the functions of the layout, by name, that the
// code reachable from devStart calls through the file's own name for the
// layout's package, following calls to package-level functions declared in
// files that only the dev build selects.
func devLaunchLayoutCalls(start devLaunchDecl, dev map[string][]devLaunchDecl) map[string]bool {
	found := map[string]bool{}
	seen := map[*ast.FuncDecl]bool{start.fn: true}
	queue := []devLaunchDecl{start}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		if d.fn.Body == nil {
			continue
		}
		pkg := devLaunchImportName(d.file.file, devLaunchHostlayoutImport)
		ast.Inspect(d.fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fun.X.(*ast.Ident); ok && pkg != "" && x.Name == pkg {
					found[fun.Sel.Name] = true
				}
			case *ast.Ident:
				for _, next := range dev[fun.Name] {
					if next.file.dev && !next.file.release && !seen[next.fn] {
						seen[next.fn] = true
						queue = append(queue, next)
					}
				}
			}
			return true
		})
	}
	return found
}

// devLaunchMainRules returns the problems of one command's files against the
// shape of the dev start, which the witness has and the home has: the dev
// build declares exactly one main, entry and devStart; main and entry are
// declared in files the release build selects too (they are the same code in
// both builds); main calls entry and no other package-level function of the
// dev build; the first statement of entry is an if that calls devStart and
// returns when it answers an error; the code reachable from devStart calls the
// layout's StartLine, CheckHost and CheckSelf; and the release build declares
// exactly one devStart, in a file the dev build does not select, whose body is
// return nil, so that a release start reads no host file.
func devLaunchMainRules(command string, files []devLaunchMainFile) []string {
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, command+": "+fmt.Sprintf(format, args...))
	}
	dev := devLaunchDecls(files, func(f devLaunchMainFile) bool { return f.dev })
	release := devLaunchDecls(files, func(f devLaunchMainFile) bool { return f.release })
	for _, name := range []string{"main", "entry", "devStart"} {
		if n := len(dev[name]); n != 1 {
			add("the dev build declares %s %d times, and exactly one declaration is required", name, n)
		}
	}
	for _, name := range []string{"main", "entry"} {
		for _, d := range dev[name] {
			if !d.file.release {
				add("%s is declared in %s, which the release build does not select, and main and entry must be the same code in both builds", name, d.file.name)
			}
		}
	}
	if mains := dev["main"]; len(mains) == 1 {
		var calls []string
		if body := mains[0].fn.Body; body != nil {
			calls = devLaunchCalls(body)
		}
		if !slices.Contains(calls, "entry") {
			add("main does not call entry")
		}
		for _, name := range calls {
			if name != "entry" && len(dev[name]) > 0 {
				add("main calls %s, another package-level function of the dev build, and may call only entry", name)
			}
		}
	}
	if entries := dev["entry"]; len(entries) == 1 && !devLaunchStartGuard(entries[0].fn) {
		add("the first statement of entry is not an if that calls devStart, is taken when it answers an error and returns")
	}
	if starts := dev["devStart"]; len(starts) == 1 {
		found := devLaunchLayoutCalls(starts[0], dev)
		for _, name := range devLaunchStartCalls {
			if !found[name] {
				add("the code reachable from devStart does not call hostlayout.%s", name)
			}
		}
	}
	if offs := release["devStart"]; len(offs) != 1 {
		add("the release build declares devStart %d times, and exactly one declaration is required", len(offs))
	} else {
		if offs[0].file.dev {
			add("the release build's devStart is declared in %s, which the dev build also selects", offs[0].file.name)
		}
		if !devLaunchReturnsNil(offs[0].fn) {
			add("the release build's devStart is not exactly return nil")
		}
	}
	return problems
}

// devLaunchCheckMains is check (9): every command of commands that is not
// pending has the shape of devLaunchMainRules, and every command that is
// pending still fails it. For each command folder (its subfolders are not
// read) it parses the non-test Go files and asks go/build which of them the
// dev build and the release build select, on linux and amd64 without cgo.
// A command folder that is missing, a file that does not parse, an entry of
// pending that names a command outside commands, a command listed twice (in
// either list) and a pending command that passes are problems, so an entry
// leaves the list in the commit that makes its command pass (an entry added
// for a command that fails is accepted: the check has no history). The rules
// run on every command; a pending command's own problems are not reported,
// and one that declares a devStart of another shape (called from a function
// that is not main's entry) stays pending without a problem.
//
// The limits of the check, which are the source's and not the run's: calls
// are matched by name, so a local variable that shadows a package-level
// function or the layout's package name is not seen; main may call
// package-level functions only through a selector or entry; the order inside
// devStart (the start line, then the host's markers, then the binary's own
// place) and that the process exits before it reads any other file are not
// read from the source. Each command's tagged test that runs the dev start on
// a production host, TestDevStartRefusesProductionHost (the witness's is
// TestDevWitnessRefusesAuthorityHost), holds them at run time.
func devLaunchCheckMains(fsys fs.FS, commands []string, pending []devLaunchPendingEntry) []string {
	var problems []string
	for i, command := range commands {
		if slices.Contains(commands[:i], command) {
			problems = append(problems, fmt.Sprintf("devLaunchCommands names %s twice", command))
		}
	}
	isPending := map[string]bool{}
	for _, e := range pending {
		switch {
		case !slices.Contains(commands, e.command):
			problems = append(problems, fmt.Sprintf("devLaunchStartPending names %s, which is not in devLaunchCommands", e.command))
		case isPending[e.command]:
			problems = append(problems, fmt.Sprintf("devLaunchStartPending names %s twice", e.command))
		}
		isPending[e.command] = true
	}
	for i, command := range commands {
		if slices.Contains(commands[:i], command) {
			continue
		}
		files, bad := devLaunchReadMain(fsys, command)
		if bad != nil {
			problems = append(problems, bad...)
			continue
		}
		rules := devLaunchMainRules(command, files)
		switch {
		case !isPending[command]:
			problems = append(problems, rules...)
		case len(rules) == 0:
			problems = append(problems, fmt.Sprintf("%s is in devLaunchStartPending and passes this check; remove it from the list", command))
		}
	}
	return problems
}

// TestDevLaunchTag holds the checks of the build tag on the repository.
func TestDevLaunchTag(t *testing.T) {
	dir := root(t)
	repo := os.DirFS(dir)

	t.Run("1_placement", func(t *testing.T) {
		reportCanaryProblems(t, devLaunchCheckPlacement(repo))
		// Every shared file is there, so that a rename or a removal cannot leave
		// the lists behind.
		for _, p := range slices.Concat(devLaunchSharedFiles, devLaunchSharedOffFiles) {
			if _, err := fs.Stat(repo, p); err != nil {
				t.Errorf("%s is a listed shared file and is not in the tree: %v", p, err)
			}
		}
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

	t.Run("5_closures", func(t *testing.T) {
		listTests := func(tags string) (string, error) { return ownerGoList(t, tags, closureListFlags, "./tests/"), nil }
		listDesk := func(tags string) (string, error) {
			return ownerGoList(t, tags, deskListFlags, "./cmd/ataniq-desk/"), nil
		}
		reportCanaryProblems(t, devLaunchCheckClosures(listTests, listDesk, filepath.Join(dir, "tests"), newClosureHeaders()))
	})

	t.Run("6_mark_only_in_tagged_files", func(t *testing.T) {
		mark := buildtags.Mark()
		reportCanaryProblems(t, devLaunchCheckMarkSource(repo, mark))
		reportCanaryProblems(t, devLaunchCheckMark(repo, mark))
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

	t.Run("8_test_target_and_ci_job", func(t *testing.T) {
		makefile, err := os.ReadFile(filepath.Join(dir, "Makefile"))
		if err != nil {
			t.Fatal(err)
		}
		_, named, err := devLaunchPackages(repo)
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, devLaunchCheckTestTarget(string(makefile), named))
		files, err := canaryGithubFiles(repo)
		if err != nil {
			t.Fatal(err)
		}
		reportCanaryProblems(t, devLaunchCheckCIJob(files, string(makefile), named))
	})

	t.Run("9_every_dev_main_calls_marker_check", func(t *testing.T) {
		reportCanaryProblems(t, devLaunchCheckMains(repo, devLaunchCommands, devLaunchStartPending))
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
	for _, p := range append([]string{"internal/leadholder/injectbridge/x_test.go", "internal/leadholder/serve/inject_canary_x_linux_test.go"}, devLaunchSharedFiles...) {
		listed[p] = devLaunchSource(devLaunchSharedExpr)
	}
	for _, p := range devLaunchSharedOffFiles {
		listed[p] = devLaunchSource(devLaunchSharedOffExpr)
	}
	for p, expr := range devLaunchLocalFiles {
		listed[p] = devLaunchSource(expr)
	}
	const (
		bridge  = "internal/leadholder/injectbridge/bridge.go"
		handler = "internal/leadholder/serve/inject_canary_linux.go"
		off     = "internal/leadholder/serve/inject_off_linux.go"
		exact   = "a file of the injection code does not have the one constraint "
	)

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
		{"shared_file_without_a_constraint", fstest.MapFS{handler: devLaunchSource("")}, exact + devLaunchSharedExpr},
		{"shared_file_weakened_to_linux", fstest.MapFS{handler: devLaunchSource("linux")}, exact + devLaunchSharedExpr},
		{"shared_file_with_the_dev_tag_alone", fstest.MapFS{handler: devLaunchSource(devLaunchOn)}, exact + devLaunchSharedExpr},
		{"shared_file_with_one_more_way_in", fstest.MapFS{bridge: devLaunchSource(devLaunchSharedExpr + " || darwin")}, exact + devLaunchSharedExpr},
		{"shared_file_with_a_plus_build_line_only", fstest.MapFS{bridge: goSource("// +build linux\n// +build ataniq_canary ataniq_devlaunch")}, exact + devLaunchSharedExpr},
		{"shared_test_weakened_to_linux", fstest.MapFS{"internal/leadholder/screenrec/x_test.go": devLaunchSource("linux")}, exact + devLaunchSharedExpr},
		{"release_handler_that_forbids_one_tag", fstest.MapFS{off: devLaunchSource("linux && !ataniq_canary")}, exact + devLaunchSharedOffExpr},
		{"release_handler_without_a_constraint", fstest.MapFS{off: devLaunchSource("")}, exact + devLaunchSharedOffExpr},
		{"unlisted_file_in_a_shared_package", fstest.MapFS{"internal/leadholder/injectbridge/extra.go": devLaunchSource(devLaunchSharedExpr)},
			"outside the listed files"},
		{"unlisted_file_beside_the_handler", fstest.MapFS{"internal/leadholder/serve/deliver_linux.go": devLaunchSource(devLaunchSharedExpr)},
			"outside the listed files"},
		{"shared_constraint_elsewhere", fstest.MapFS{"cmd/ataniqd/devlaunch_linux.go": devLaunchSource(devLaunchSharedExpr)},
			"is built without linux and the tag together"},
		{"local_file_built_with_the_tag", fstest.MapFS{"cmd/ataniq-holder/local_linux.go": devLaunchSource("linux && !ataniq_canary")},
			"a file of the mode for one machine does not have the one constraint " + devLaunchLocalExpr},
		{"local_file_without_a_constraint", fstest.MapFS{"internal/leadholder/sandboxstart/local_gate_linux.go": devLaunchSource("")},
			"a file of the mode for one machine does not have the one constraint " + devLaunchLocalExpr},
		{"local_refusal_left_out_of_canary", fstest.MapFS{"cmd/ataniq-holder/local_off_linux.go": devLaunchSource(devLaunchOn)},
			"a file of the mode for one machine does not have the one constraint " + devLaunchSharedExpr},
		{"unlisted_local_file", fstest.MapFS{"cmd/ataniq-holder/local_more_linux.go": devLaunchSource(devLaunchLocalExpr)},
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
		{"shared_package_with_hostlayout", map[string]string{
			"internal/leadholder/screenrec/watch.go": devLaunchHeader(devLaunchSharedExpr) + "\n\npackage screenrec\n\nimport _ \"example.test/m/internal/hostlayout\"\n",
		}, ""},
		{"shared_package_without_hostlayout", map[string]string{
			"internal/leadholder/screenrec/watch.go": devLaunchHeader(devLaunchSharedExpr) + "\n\npackage screenrec\n",
		}, "internal/leadholder/screenrec holds a dev-tagged file and does not import internal/hostlayout"},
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
		{"suite_script_names_the_test_target_once", fstest.MapFS{"scripts/suite.sh": {Data: []byte("#!/bin/sh\n# make test-devlaunch is a group\ntargets='test-patched test-devlaunch'\n")}}, ""},
		{"suite_script_names_the_test_target_twice", fstest.MapFS{"scripts/suite.sh": {Data: []byte("make test-devlaunch\nmake test-devlaunch\n")}}, "scripts/suite.sh:2: names test-devlaunch"},
		{"suite_script_names_the_build_target", fstest.MapFS{"scripts/suite.sh": {Data: []byte("make devlaunch-build\n")}}, "scripts/suite.sh:1: names devlaunch-build"},
		{"suite_script_names_the_tag_in_a_comment", fstest.MapFS{"scripts/suite.sh": {Data: []byte("# -tags ataniq_devlaunch\n")}}, "scripts/suite.sh:1: names ataniq_devlaunch"},
		{"another_script_names_the_test_target", fstest.MapFS{"scripts/x.sh": {Data: []byte("make test-devlaunch\n")}}, "scripts/x.sh:1: names test-devlaunch"},
		{"a_suite_script_elsewhere_names_the_test_target", fstest.MapFS{"deploy/scripts/suite.sh": {Data: []byte("make test-devlaunch\n")}}, "deploy/scripts/suite.sh:1: names test-devlaunch"},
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

// The recipes of the two targets, held to these exact lines (each without its
// leading tab). make devlaunch-build is the one target that builds binaries
// with the tag, and make test-devlaunch the one that tests the code behind it.
// They are self-contained: a later row that removes the dev launch mode
// deletes both targets, and nothing else refers to them.
const devLaunchBuildDir = "build/devlaunch/"

var devLaunchBuildRecipe = []string{
	"@mkdir -p build/devlaunch",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniqd-devlaunch ./cmd/ataniqd",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-holder-devlaunch ./cmd/ataniq-holder",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-launcher-devlaunch ./cmd/ataniq-launcher",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-home-devlaunch ./cmd/ataniq-home",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-witness-devlaunch ./cmd/ataniq-witness",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-render-devlaunch ./cmd/ataniq-render",
	"@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o build/devlaunch/ataniq-render-witness-devlaunch ./cmd/ataniq-render-witness",
}

// The shared scan is part of the recipe. Pin it as well as its callers so
// moving commands into a Make variable cannot hide an extra step.
const taggedPackages = `tagged_packages = \
	if files=$$(grep -rl --include='*.go' --exclude-dir='.?*' --exclude-dir='_*' --exclude-dir=testdata -E '^[[:space:]]*//(go:build|[[:space:]]*\+build)[[:space:]].*$(2)' .); then \
		[ -n "$$files" ] || exit 1; \
		dirs=$$(printf '%s\n' "$$files" | while IFS= read -r f; do dirname "$$f" || exit $$?; done) || exit $$?; \
		$(1)=$$(printf '%s\n' "$$dirs" | LC_ALL=C sort -u) || exit $$?; \
		[ -n "$${$(1)}" ] || exit 1; \
	else \
		rc=$$?; \
		[ "$$rc" -eq 1 ] && [ -z "$$files" ] || exit "$$rc"; \
		$(1)=./tests/; \
	fi`

var devLaunchTestRecipe = []string{
	`@$(call tagged_packages,pkgs,ataniq_devlaunch); \`,
	`sh scripts/go-tool.sh test -timeout=$(TEST_TIMEOUT) -tags ataniq_devlaunch $$pkgs`,
}

// devLaunchBuildCommands are the commands the build target builds, in recipe
// order, each into build/devlaunch/ with the suffix -devlaunch: the seven of
// devLaunchCommands, the render broker and the render witness last (hostlayout
// dev RenderExe and RenderWitnessExe).
var devLaunchBuildCommands = []string{"./cmd/ataniqd", "./cmd/ataniq-holder", "./cmd/ataniq-launcher", "./cmd/ataniq-home", "./cmd/ataniq-witness",
	"./cmd/ataniq-render", "./cmd/ataniq-render-witness"}

var devLaunchGoBuild = regexp.MustCompile(`(go-tool\.sh|(^|[^A-Za-z0-9_-])go)\s+build\b`)

// devLaunchRuleLines returns the rule lines of a Makefile text whose targets
// include target: not a recipe line, not a continued line, not a .PHONY line.
func devLaunchRuleLines(text, target string) []string {
	var rules []string
	continued := false
	for _, line := range strings.Split(text, "\n") {
		was := continued
		continued = strings.HasSuffix(line, "\\")
		if was || strings.HasPrefix(line, "\t") || makePhony.MatchString(line) {
			continue
		}
		if m := makeRuleLine.FindStringSubmatch(line); m != nil && slices.Contains(strings.Fields(m[1]), target) {
			rules = append(rules, line)
		}
	}
	return rules
}

// devLaunchRecipeOf returns the recipe lines of the first rule whose only
// target is target, each without its one leading tab. Blank lines and comment
// lines between recipe lines are skipped, as make skips them; the line after a
// backslash is a recipe line whatever it starts with.
func devLaunchRecipeOf(text, target string) []string {
	var recipe []string
	in, found, continued := false, false, false
	for _, line := range strings.Split(text, "\n") {
		switch {
		case in && (continued || strings.HasPrefix(line, "\t")):
			recipe = append(recipe, strings.TrimPrefix(line, "\t"))
			continued = strings.HasSuffix(line, "\\")
		case in && (strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#")):
		case in:
			return recipe
		case !found && !makePhony.MatchString(line):
			if m := makeRuleLine.FindStringSubmatch(line); m != nil {
				if fields := strings.Fields(m[1]); len(fields) == 1 && fields[0] == target {
					in, found = true, true
				}
			}
		}
	}
	return recipe
}

// devLaunchPhonyHas reports whether a .PHONY line, with its continued lines,
// lists target.
func devLaunchPhonyHas(text, target string) bool {
	continued := false
	for _, line := range strings.Split(text, "\n") {
		phony := continued || makePhony.MatchString(line)
		if phony && slices.Contains(strings.Fields(line), target) {
			return true
		}
		continued = phony && strings.HasSuffix(line, "\\")
	}
	return false
}

// devLaunchRuleProblems holds the rule of target to one line, exactly
// "target: doctor", defined once and listed in a .PHONY line.
func devLaunchRuleProblems(text, target string) []string {
	var problems []string
	rules := devLaunchRuleLines(text, target)
	want := target + ": doctor"
	for _, rule := range rules {
		if rule != want {
			problems = append(problems, fmt.Sprintf("the rule of %s is %q, and nothing but %q is allowed: doctor its sole prerequisite, no other target, no ::, no recipe on the rule line", target, rule, want))
		}
	}
	switch {
	case len(rules) == 0:
		problems = append(problems, "no rule of "+target)
	case len(rules) > 1:
		problems = append(problems, fmt.Sprintf("%d rules of %s, and one is allowed", len(rules), target))
	}
	if !devLaunchPhonyHas(text, target) {
		problems = append(problems, target+" is not in a .PHONY line")
	}
	return problems
}

// devLaunchBuildRuleProblems holds the rule of make devlaunch-build.
func devLaunchBuildRuleProblems(text string) []string {
	return devLaunchRuleProblems(text, devLaunchBuildTarget)
}

// devLaunchTabbed shows recipe lines as they stand in a Makefile.
func devLaunchTabbed(lines []string) string {
	var b strings.Builder
	for _, line := range lines {
		b.WriteString("\t" + line + "\n")
	}
	return b.String()
}

// devLaunchRecipeProblems holds the recipe of target to exactly want: no line
// more or less, none reordered, none continued.
func devLaunchRecipeProblems(text, target string, want []string) []string {
	got := devLaunchRecipeOf(text, target)
	if slices.Equal(got, want) {
		return nil
	}
	return []string{fmt.Sprintf("the recipe of %s is\n%sand it must be exactly\n%s", target, devLaunchTabbed(got), devLaunchTabbed(want))}
}

// devLaunchBuildRecipeProblems holds the recipe of make devlaunch-build to
// devLaunchBuildRecipe.
func devLaunchBuildRecipeProblems(text string) []string {
	return devLaunchRecipeProblems(text, devLaunchBuildTarget, devLaunchBuildRecipe)
}

// devLaunchBuildFlags reads the -o and -tags values of a Go build line and
// its last word, the package.
func devLaunchBuildFlags(fields []string) (outs, tags []string, pkg string) {
	for i := 0; i < len(fields); i++ {
		switch f := fields[i]; {
		case f == "-o" || f == "-tags":
			value := ""
			if i+1 < len(fields) {
				value = fields[i+1]
				i++
			}
			if f == "-o" {
				outs = append(outs, value)
			} else {
				tags = append(tags, value)
			}
		case strings.HasPrefix(f, "-o="):
			outs = append(outs, strings.TrimPrefix(f, "-o="))
		case strings.HasPrefix(f, "-tags="):
			tags = append(tags, strings.TrimPrefix(f, "-tags="))
		}
	}
	if len(fields) > 0 {
		pkg = fields[len(fields)-1]
	}
	return outs, tags, pkg
}

// devLaunchBuildDirLineProblem is the first problem of one line, or "".
func devLaunchBuildDirLineProblem(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	if strings.Contains(line, canaryTag) || strings.Contains(line, ownerTag) {
		return fmt.Sprintf("%q names %s or %s, and the dev tag is never paired", line, canaryTag, ownerTag)
	}
	if fields[0] == "mkdir" && strings.Join(fields, " ") != "mkdir -p build/devlaunch" {
		return fmt.Sprintf("%q makes a folder, and nothing but \"mkdir -p build/devlaunch\" is allowed", line)
	}
	if devLaunchGoBuild.MatchString(line) {
		outs, tags, _ := devLaunchBuildFlags(fields)
		if len(outs) != 1 {
			return fmt.Sprintf("%q has %d -o flags, and exactly one is required: Go would write into the checkout root", line, len(outs))
		}
		out := outs[0]
		switch {
		case path.IsAbs(out):
			return fmt.Sprintf("%q writes to the absolute path %s", line, out)
		case !strings.HasPrefix(out, devLaunchBuildDir):
			return fmt.Sprintf("%q writes %s, which is outside %s", line, out, devLaunchBuildDir)
		case slices.Contains(strings.Split(out, "/"), ".."):
			return fmt.Sprintf("%q writes %s, which climbs out with ..", line, out)
		case path.Clean(out) != out:
			return fmt.Sprintf("%q writes %s, which is not a clean path", line, out)
		}
		if len(tags) == 0 {
			return fmt.Sprintf("%q builds without -tags", line)
		}
		for _, tag := range tags {
			if tag != devLaunchTag {
				return fmt.Sprintf("%q sets -tags %s, and nothing but %s is allowed", line, tag, devLaunchTag)
			}
		}
	}
	for _, field := range fields {
		for from := 0; ; {
			i := strings.Index(field[from:], "build/")
			if i < 0 {
				break
			}
			rest := field[from+i:]
			if rest != "build/devlaunch" && !strings.HasPrefix(rest, devLaunchBuildDir) {
				return fmt.Sprintf("%q names %s, outside build/devlaunch", line, rest)
			}
			from += i + len("build/")
		}
	}
	return ""
}

// devLaunchBuildDirProblems reads recipe lines, or the lines make -n prints,
// and refuses a build that writes outside build/devlaunch/. One problem is
// reported per line.
func devLaunchBuildDirProblems(lines []string) []string {
	var problems []string
	for _, line := range lines {
		if p := devLaunchBuildDirLineProblem(strings.TrimPrefix(line, "@")); p != "" {
			problems = append(problems, p)
		}
	}
	return problems
}

// devLaunchBuildNameProblems reads the same lines and holds each build to its
// command and its output name: the output base is the command's name and the
// suffix -devlaunch, and each of the seven commands (the witness's and the two
// render commands among them) is built once.
func devLaunchBuildNameProblems(lines []string) []string {
	var problems []string
	built := map[string]int{}
	for _, raw := range lines {
		line := strings.TrimPrefix(raw, "@")
		if !devLaunchGoBuild.MatchString(line) {
			continue
		}
		outs, _, pkg := devLaunchBuildFlags(strings.Fields(line))
		switch {
		case !slices.Contains(devLaunchBuildCommands, pkg):
			problems = append(problems, fmt.Sprintf("%q builds %s, which is not one of %v", line, pkg, devLaunchBuildCommands))
		default:
			built[pkg]++
			if len(outs) != 1 || outs[0] == "" {
				continue
			}
			base, want := path.Base(outs[0]), path.Base(pkg)+"-devlaunch"
			switch {
			case base == path.Base(pkg):
				problems = append(problems, fmt.Sprintf("%q names its output %s, a release name without the suffix -devlaunch", line, base))
			case base != want:
				problems = append(problems, fmt.Sprintf("%q names its output %s, and the output of %s is %s", line, base, pkg, want))
			}
		}
	}
	for _, pkg := range devLaunchBuildCommands {
		if built[pkg] != 1 {
			problems = append(problems, fmt.Sprintf("%s is built %d times, and once is required", pkg, built[pkg]))
		}
	}
	return problems
}

// devLaunchCheckTestTarget is check (8): while any Go file names the tag
// (tagged), the Makefile has make test-devlaunch. Whenever it has the rule, it
// is exactly "test-devlaunch: doctor", once, in .PHONY, with the recipe of
// devLaunchTestRecipe; and when the Makefile has make test-canary, that
// recipe with the canary tag replaced by the dev tag is that same recipe, so
// that the three tagged test targets stay in lockstep. The CI half of the
// check is devLaunchCheckCIJob.
func devLaunchCheckTestTarget(text string, tagged bool) []string {
	rules := devLaunchRuleLines(text, devLaunchTestTarget)
	if len(rules) == 0 {
		if tagged {
			return []string{"no " + devLaunchTestTarget + " while Go files name the tag"}
		}
		return nil
	}
	problems := devLaunchRuleProblems(text, devLaunchTestTarget)
	if len(problems) > 0 {
		return problems
	}
	problems = devLaunchRecipeProblems(text, devLaunchTestTarget, devLaunchTestRecipe)
	if !strings.Contains("\n"+text, "\n"+taggedPackages+"\n") || strings.Count(text, "tagged_packages =") != 1 {
		problems = append(problems, "expected exactly one definition of the shared tagged_packages scan")
	}
	if canary := devLaunchRecipeOf(text, "test-canary"); len(canary) > 0 && !slices.Equal(canary, devLaunchCanaryRecipe()) {
		problems = append(problems, "test-canary and test-devlaunch must use the same scan and test recipe with their own tags")
	}
	return problems
}

// devLaunchJobKeys are the only keys the test-devlaunch job, its steps and
// their with blocks may hold, for the reasons canaryJobKeys gives. The list is
// flat.
var devLaunchJobKeys = []string{devLaunchTestTarget, "runs-on", "timeout-minutes", "permissions", "contents", "steps", "name",
	"uses", "with", "run", "persist-credentials", "fetch-depth", "fetch-tags", "go-version-file"}

// devLaunchJobRuns are the only commands the job runs, in this order: it
// builds nothing.
var devLaunchJobRuns = []string{"make -n bootstrap", "make bootstrap", "make " + devLaunchTestTarget}

// devLaunchJobCount counts the jobs of the workflow text that are named
// test-devlaunch, read as workflowJobLines reads a job key.
func devLaunchJobCount(text string) int {
	count, inJobs := 0, false
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimRight(stripYAMLComment(raw), " ")
		switch {
		case line == "":
		case yamlIndent(line) == 0:
			inJobs = line == "jobs:"
		case inJobs && line == "  "+devLaunchTestTarget+":":
			count++
		}
	}
	return count
}

// devLaunchCheckCIJob is the CI half of check (8). Its input is every file
// under .github as for checkCanaryWorkflow, the Makefile's text, and whether
// any Go file names the tag (tagged). test.yml must be there. While tagged,
// it has the job test-devlaunch; whenever it has one, there is exactly one,
// the Makefile has the rule it runs, and the job (every line of it, comments
// included) never names the tag, runs exactly the commands of devLaunchJobRuns
// in that order, so that it builds nothing, uses only the actions of
// canaryJobUses, so that it uploads nothing, is written in no form the readers
// do not see through, holds only the keys of devLaunchJobKeys, has no key that
// could keep it from failing, and has read-only permissions, its own or the
// workflow's, and test.yml itself holds only the top-level keys of
// canaryWorkflowKeys. The limits of checkCanaryWorkflow hold here too. A job
// that does not exist while no file names the tag is no problem (an empty set
// passes).
func devLaunchCheckCIJob(files map[string]string, makefile string, tagged bool) []string {
	text, ok := files["test.yml"]
	if !ok {
		return []string{"test.yml: missing"}
	}
	job, found := workflowJobLines(text, devLaunchTestTarget)
	if !found {
		if tagged {
			return []string{"test.yml: no job " + devLaunchTestTarget + " while Go files name the tag"}
		}
		return nil
	}
	if n := devLaunchJobCount(text); n != 1 {
		return []string{fmt.Sprintf("test.yml: %d jobs named %s, and exactly one is required", n, devLaunchTestTarget)}
	}
	var problems []string
	add := func(format string, args ...any) {
		problems = append(problems, "test.yml: the "+devLaunchTestTarget+" job "+fmt.Sprintf(format, args...))
	}
	if len(devLaunchRuleLines(makefile, devLaunchTestTarget)) == 0 {
		add("runs make %s, and the Makefile has no rule of that name", devLaunchTestTarget)
	}
	for _, line := range job {
		if strings.Contains(line, devLaunchTag) {
			add("names the tag %s: %q", devLaunchTag, strings.TrimSpace(line))
		}
	}
	runs := workflowRunCommands(job)
	allowed := true
	for _, run := range runs {
		if !slices.Contains(devLaunchJobRuns, run) {
			allowed = false
			add("runs %q, and nothing but %s is allowed", run, strings.Join(devLaunchJobRuns, ", "))
		}
	}
	if allowed && !slices.Equal(runs, devLaunchJobRuns) {
		add("runs %q, and exactly %q, in that order, is required", runs, devLaunchJobRuns)
	}
	for _, use := range workflowUses(job) {
		if !slices.ContainsFunc(canaryJobUses, func(prefix string) bool { return strings.HasPrefix(use, prefix) }) {
			add("uses %s, and nothing but %s is allowed", use, strings.Join(canaryJobUses, ", "))
		}
	}
	forms := workflowUnreadForms(job)
	for _, form := range forms {
		add("has %q, a form this check does not read", form)
	}
	for _, line := range workflowLines(job) {
		switch {
		case line.key == "" && !slices.Contains(forms, line.text):
			add("has the line %q, which does not start with a key this check reads", line.text)
		case line.key != "" && !slices.Contains(devLaunchJobKeys, line.key):
			add("has the key %s, and nothing but %s is allowed", line.key, strings.Join(devLaunchJobKeys, ", "))
		}
	}
	_, keyProblems := checkWorkflowKeys(text)
	problems = append(problems, keyProblems...)
	for _, raw := range job {
		key := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(stripYAMLComment(raw)), "- "))
		if canaryJobGuardKey.MatchString(key) {
			add("has %q, which could keep it from failing", key)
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
		add("is not read-only: %s", msg)
	}
	return problems
}

// devLaunchExpectOne checks a seeded case: no problem for want "", else
// exactly one that holds want.
func devLaunchExpectOne(t *testing.T, got []string, want string) {
	t.Helper()
	if want == "" {
		if len(got) != 0 {
			t.Fatalf("problems for a text that is allowed: %q", got)
		}
		return
	}
	if len(got) != 1 || !strings.Contains(got[0], want) {
		t.Fatalf("problems %q, want exactly one that holds %q", got, want)
	}
}

// devLaunchCanaryRecipe differs only in the tag used for discovery and tests.
func devLaunchCanaryRecipe() []string {
	recipe := slices.Clone(devLaunchTestRecipe)
	for i, line := range recipe {
		recipe[i] = strings.ReplaceAll(line, devLaunchTag, canaryTag)
	}
	return recipe
}

// devLaunchRule joins a rule line and its recipe lines, each after one tab.
func devLaunchRule(rule string, recipe []string) []string {
	lines := []string{rule}
	for _, line := range recipe {
		lines = append(lines, "\t"+line)
	}
	return lines
}

func TestDevLaunchTagTestTargetCheck(t *testing.T) {
	const phony = ".PHONY: test-canary test-devlaunch"
	const rule = "test-devlaunch: doctor"
	canary := devLaunchRule("test-canary: doctor", devLaunchCanaryRecipe())
	canary = append([]string{taggedPackages, ""}, canary...)
	text := func(phony string, rest ...string) string {
		return devLaunchMk(append(append([]string{phony, ""}, canary...), append([]string{""}, rest...)...)...)
	}
	exact := devLaunchRule(rule, devLaunchTestRecipe)
	edit := func(i int, from, to string) []string {
		recipe := slices.Clone(devLaunchTestRecipe)
		if !strings.Contains(recipe[i], from) {
			t.Fatalf("the recipe line %d does not hold %q", i, from)
		}
		recipe[i] = strings.Replace(recipe[i], from, to, 1)
		return devLaunchRule(rule, recipe)
	}
	valid := text(phony, exact...)
	editScan := func(from, to string) string {
		if !strings.Contains(taggedPackages, from) {
			t.Fatalf("scan lacks %q", from)
		}
		return strings.Replace(valid, from, to, 1)
	}
	for _, tc := range []struct {
		name   string
		text   string
		tagged bool
		want   string // a substring of the one problem, or "" for none
	}{
		{"no_tagged_file_no_target", text(".PHONY: test-canary"), false, ""},
		{"tagged_exact_target", text(phony, exact...), true, ""},
		{"tagged_file_no_target", text(".PHONY: test-canary"), true, "no test-devlaunch while Go files name the tag"},
		{"not_phony", text(".PHONY: test-canary", exact...), true, "test-devlaunch is not in a .PHONY line"},
		{"second_rule", text(phony, append(append(slices.Clone(exact), ""), exact...)...), true, "2 rules of test-devlaunch"},
		{"other_prerequisite", text(phony, devLaunchRule("test-devlaunch: doctor other", devLaunchTestRecipe)...), true, "nothing but \"test-devlaunch: doctor\" is allowed"},
		{"recipe_drops_testdata_exclusion", editScan(" --exclude-dir=testdata", ""), true, "shared tagged_packages scan"},
		{"recipe_drops_plus_build_form", editScan(`|[[:space:]]*\+build`, ""), true, "shared tagged_packages scan"},
		{"recipe_without_fallback", editScan("=./tests/", "="), true, "shared tagged_packages scan"},
		{"recipe_scan_status_lost_to_a_pipe", editScan(" .); then", " . | cat); then"), true, "shared tagged_packages scan"},
		{"recipe_scan_status_not_held", editScan("-eq 1", "-le 2"), true, "shared tagged_packages scan"},
		{"duplicate_scan", valid + taggedPackages + "\n", true, "shared tagged_packages scan"},
		{"recipe_wrong_scan_tag", text(phony, edit(0, devLaunchTag, canaryTag)...), true, "the recipe of test-devlaunch"},
		{"recipe_extra_line", text(phony, append(slices.Clone(exact), "\t@echo extra")...), true, "the recipe of test-devlaunch"},
		{"differs_from_test_canary", strings.Replace(valid, "pkgs,"+canaryTag, "pkgs,other", 1), true, "must use the same scan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devLaunchExpectOne(t, devLaunchCheckTestTarget(tc.text, tc.tagged), tc.want)
		})
	}
}

// devLaunchMakeFixture is a folder with the real Makefile, the go helper and
// its pin, and the pin.
func devLaunchMakeFixture(t *testing.T) (dir, pin string) {
	t.Helper()
	dir, pin = fixture(t)
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0644); err != nil {
		t.Fatal(err)
	}
	return dir, pin
}

// devLaunchLinkTool links a tool of the host into a fake PATH folder.
func devLaunchLinkTool(t *testing.T, path, name string) {
	t.Helper()
	tool, err := exec.LookPath(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(tool, filepath.Join(path, name)); err != nil {
		t.Fatal(err)
	}
}

// devLaunchGrepStub replaces the grep of a fake PATH folder with one that runs
// the host's grep, except that it exits with the status in GREP_FAIL, when that
// is set, for the scan that discovers the tagged files (the one that names the
// tag), so that a failed scan can be seeded without a file mode, which root
// reads past.
func devLaunchGrepStub(t *testing.T, path string) {
	t.Helper()
	real, err := exec.LookPath("grep")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(path, "grep")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	script := ahfHandOver(testShebang+`case "$*" in *`+devLaunchTag+`*) [ -z "$GREP_FAIL" ] || exit "$GREP_FAIL";; esac
PATH=@PATH@ exec '@REAL@' "$@"
`, real)
	if err := os.WriteFile(link, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
}

// devLaunchRunTestTarget runs make test-devlaunch over a tree of the given
// files with a fake Go tool, which logs each test run and fails a run whose
// arguments start with failPrefix, when that is not empty. It returns the log
// and the output.
func devLaunchRunTestTarget(t *testing.T, files map[string]string, failPrefix string, env ...string) (string, string, error) {
	t.Helper()
	dir, pin := devLaunchMakeFixture(t)
	for name, content := range files {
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
test) shift; printf '%s\n' "test $*" >> "$LOG"
	case "$*" in "$FAIL"*) [ -z "$FAIL" ] || exit 1;; esac;;
*) exit 10;;
esac
`)
	devLaunchLinkTool(t, path, "sort")
	devLaunchGrepStub(t, path)
	log := filepath.Join(t.TempDir(), "log")
	cmd := exec.Command(filepath.Join(path, "make"), "SHELL="+testShPath, testShEnv+"=", "TEST_TIMEOUT=40m", devLaunchTestTarget)
	cmd.Dir = dir
	cmd.Env = append(append(environWithoutTestSh(), "PATH="+path, "LOG="+log, "FAIL="+failPrefix), env...)
	out, err := cmd.CombinedOutput()
	got, _ := os.ReadFile(log)
	return string(got), string(out), err
}

func TestDevLaunchTagMakeTargetScanFailures(t *testing.T) {
	checkTagScanFailures(t, devLaunchTestTarget, 1)
}

// make test-devlaunch runs doctor, then the tests of every package that holds
// a file whose constraint names the tag, found at run time, and with no such
// package runs ./tests/ alone, so that go test is never given an empty list.
func TestDevLaunchTagMakeTarget(t *testing.T) {
	const run = "test -timeout=40m -tags ataniq_devlaunch "
	tagged := devLaunchHeader(devLaunchTag) + "\n\npackage a\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string // the packages of the one run
	}{
		{"no_tagged_package", map[string]string{
			"internal/a/a.go": "package a\n",
			"tests/x_test.go": "package tests\n\nconst tag = \"" + devLaunchTag + "\"\n",
		}, "./tests/"},
		{"finds_each_tagged_folder", map[string]string{
			"cmd/ataniqd/d.go":                          tagged,
			"internal/hostlayout/devlaunch_conflict.go": devLaunchHeader(devLaunchTag+" && ("+canaryTag+" || "+ownerTag+")") + "\n\npackage a\n",
			"internal/activation/p_other.go":            devLaunchHeader("!"+devLaunchTag) + "\n\npackage a\n",
			"internal/plain/e.go":                       "package a\n",
			"internal/other/comment.go":                 "// the " + devLaunchTag + " tag\n\npackage a\n",
			"tests/y_test.go":                           "package tests\n",
		}, "./cmd/ataniqd ./internal/activation ./internal/hostlayout"},
		{"every_constraint_form", map[string]string{
			"internal/plusonly/p.go":     "// +build linux," + devLaunchTag + "\n\npackage a\n",
			"internal/tabbed/t.go":       "//go:build\tlinux && " + devLaunchTag + "\n\npackage a\n",
			"internal/indented/i.go":     "  \t" + tagged,
			"internal/nested/build/n.go": tagged,
		}, "./internal/indented ./internal/nested/build ./internal/plusonly ./internal/tabbed"},
		{"skips_what_go_skips", map[string]string{
			"cmd/ataniqd/o.go":                   tagged,
			"cmd/ataniqd/testdata/f.go":          tagged,
			"internal/leadcanary/_old/g.go":      tagged,
			".hidden/a.go":                       tagged,
			".tool/worktrees/w/go.mod":           "module ataniq\n",
			".tool/worktrees/w/cmd/ataniqd/o.go": tagged,
		}, "./cmd/ataniqd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := run + tc.want + "\n"
			got, out, err := devLaunchRunTestTarget(t, tc.files, "")
			if err != nil {
				t.Fatalf("make %s: %s %v", devLaunchTestTarget, out, err)
			}
			if got != want {
				t.Fatalf("go ran\n%s\nwant\n%s\n%s", got, want, out)
			}
			if !strings.Contains(out, "ok: go version go") {
				t.Fatalf("doctor did not run first:\n%s", out)
			}
		})
	}

	// The grep of the machine may be a wrapper that runs the next grep on PATH.
	t.Run("grep_behind_a_wrapper", func(t *testing.T) {
		ahfWrapTool(t, "grep")
		got, out, err := devLaunchRunTestTarget(t, map[string]string{"cmd/ataniqd/o.go": tagged}, "")
		if want := run + "./cmd/ataniqd\n"; err != nil || got != want {
			t.Fatalf("make %s: %v, go ran\n%s\nwant\n%s\n%s", devLaunchTestTarget, err, got, want, out)
		}
	})

	t.Run("failing_run_fails", func(t *testing.T) {
		files := map[string]string{"cmd/ataniqd/o.go": tagged}
		got, out, err := devLaunchRunTestTarget(t, files, strings.TrimPrefix(run, "test "))
		if err == nil {
			t.Fatalf("make %s passed although the run failed:\n%s", devLaunchTestTarget, out)
		}
		if want := run + "./cmd/ataniqd\n"; got != want {
			t.Fatalf("go ran\n%s\nwant\n%s", got, want)
		}
	})

	// A scan that fails (grep exits 2, not 1) must fail the target and run
	// nothing: it may not fall back to ./tests/ alone, which would omit the
	// tagged packages' tests without a word. A scan that finds nothing (exit
	// 1) keeps the fallback.
	t.Run("failed_scan_fails_and_runs_nothing", func(t *testing.T) {
		files := map[string]string{"cmd/ataniqd/o.go": tagged}
		got, out, err := devLaunchRunTestTarget(t, files, "", "GREP_FAIL=2")
		if err == nil {
			t.Fatalf("make %s passed although the scan failed:\n%s", devLaunchTestTarget, out)
		}
		if got != "" {
			t.Fatalf("go ran after a failed scan:\n%s", got)
		}
	})

	// make test ATANIQ_TEST_SH=... forwards the assignment to a nested make
	// in MAKEFLAGS, in this form; the empty one on the command line wins, so
	// the wrapper adds no -count=1.
	t.Run("nested_make_assignment", func(t *testing.T) {
		files := map[string]string{"cmd/ataniqd/o.go": tagged, "internal/hostlayout/l.go": tagged}
		got, out, err := devLaunchRunTestTarget(t, files, "", "MAKEFLAGS= -- "+testShEnv+"=/usr/bin/dash")
		if err != nil {
			t.Fatalf("make %s: %s %v", devLaunchTestTarget, out, err)
		}
		if want := run + "./cmd/ataniqd ./internal/hostlayout\n"; got != want {
			t.Fatalf("go ran\n%s\nwant\n%s\n%s", got, want, out)
		}
		if strings.Contains(got, "-count=1") {
			t.Fatalf("the wrapper added -count=1:\n%s", got)
		}
		if !strings.Contains(out, "ok: go version go") {
			t.Fatalf("doctor did not run first:\n%s", out)
		}
	})
}

// devLaunchMakeDryRun runs make -n devlaunch-build in a folder with the real
// Makefile and a Go that fails everything, so that a line that ran would show,
// and returns the lines it printed.
func devLaunchMakeDryRun(t *testing.T) []string {
	t.Helper()
	dir, _ := devLaunchMakeFixture(t)
	path := fakePath(t, "exit 10\n")
	cmd := exec.Command(filepath.Join(path, "make"), "-n", "--no-print-directory", devLaunchBuildTarget)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+path, "MAKEFLAGS=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n %s: %s %v", devLaunchBuildTarget, out, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "build")); !os.IsNotExist(err) {
		t.Errorf("make -n made build/: %v", err)
	}
	return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
}

// devLaunchRealBuildRun runs make devlaunch-build for real in a folder with a
// Go that logs a build, prints "built" for it and fails anything else, and
// returns the folder, the log and the output.
func devLaunchRealBuildRun(t *testing.T) (dir, log, out string) {
	t.Helper()
	dir, pin := devLaunchMakeFixture(t)
	path := fakePath(t, `case "$1" in
version) printf 'go version go`+pin+` linux/amd64\n';;
list|mod) :;;
build) shift; printf '%s\n' "build $*" >> "$LOG"; printf 'built\n';;
*) printf '%s\n' "other $*" >> "$LOG"; exit 10;;
esac
`)
	devLaunchLinkTool(t, path, "mkdir")
	logFile := filepath.Join(t.TempDir(), "log")
	cmd := exec.Command(filepath.Join(path, "make"), "SHELL="+testShPath, devLaunchBuildTarget)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+path, "LOG="+logFile)
	combined, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make %s: %s %v", devLaunchBuildTarget, combined, err)
	}
	got, _ := os.ReadFile(logFile)
	return dir, string(got), string(combined)
}

// devLaunchBuildText is a sample Makefile with the rule of the build target.
func devLaunchBuildText(phony, rule string, recipe []string) string {
	return devLaunchMk(append([]string{phony, ""}, devLaunchRule(rule, recipe)...)...)
}

// devLaunchRecipeLines are the recipe lines make -n prints for the target: the
// lines without their @.
func devLaunchRecipeLines() []string {
	lines := make([]string, len(devLaunchBuildRecipe))
	for i, line := range devLaunchBuildRecipe {
		lines[i] = strings.TrimPrefix(line, "@")
	}
	return lines
}

// devLaunchWith returns lines with the line at i replaced by repl, or removed
// when repl is nil.
func devLaunchWith(lines []string, i int, repl ...string) []string {
	out := slices.Clone(lines[:i])
	out = append(out, repl...)
	return append(out, lines[i+1:]...)
}

func TestDevLaunchBuildTarget(t *testing.T) {
	repo := os.DirFS(root(t))
	makefile, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	if err != nil {
		t.Fatal(err)
	}
	mk := string(makefile)
	const phony = ".PHONY: devlaunch-build"
	const rule = "devlaunch-build: doctor"

	t.Run("DoctorOnly", func(t *testing.T) {
		if got := devLaunchBuildRuleProblems(mk); len(got) != 0 {
			t.Fatalf("problems on the Makefile: %q", got)
		}
		lines := devLaunchMakeDryRun(t)
		if lines[0] != "sh scripts/go-tool.sh doctor" {
			t.Errorf("the first line of make -n is %q, want doctor's", lines[0])
		}
		if len(lines) != 1+len(devLaunchBuildRecipe) {
			t.Errorf("make -n printed %d lines, and another target's line may be among them:\n%s", len(lines), strings.Join(lines, "\n"))
		}
		_, pin := fixture(t)
		dir, log, out := devLaunchRealBuildRun(t)
		doctor := strings.Index(out, "ok: go version go"+pin)
		build := strings.Index(out, "built")
		if doctor < 0 || build < 0 || doctor > build {
			t.Errorf("doctor's line did not come before the first build:\n%s", out)
		}
		if log == "" {
			t.Errorf("nothing was built in %s", dir)
		}
		for _, tc := range []struct{ name, text, want string }{
			{"other_prerequisite", devLaunchBuildText(phony, "devlaunch-build: doctor other", devLaunchBuildRecipe), "nothing but \"devlaunch-build: doctor\" is allowed"},
			{"no_prerequisite", devLaunchBuildText(phony, "devlaunch-build:", devLaunchBuildRecipe), "nothing but \"devlaunch-build: doctor\" is allowed"},
			{"recipe_on_rule_line", devLaunchBuildText(phony, "devlaunch-build: doctor ; @echo hi", devLaunchBuildRecipe), "nothing but \"devlaunch-build: doctor\" is allowed"},
			{"double_colon", devLaunchBuildText(phony, "devlaunch-build:: doctor", devLaunchBuildRecipe), "nothing but \"devlaunch-build: doctor\" is allowed"},
			{"shared_rule", devLaunchBuildText(phony, "other devlaunch-build: doctor", devLaunchBuildRecipe), "nothing but \"devlaunch-build: doctor\" is allowed"},
			{"not_phony", devLaunchBuildText(".PHONY: other", rule, devLaunchBuildRecipe), "devlaunch-build is not in a .PHONY line"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devLaunchExpectOne(t, devLaunchBuildRuleProblems(tc.text), tc.want)
			})
		}
	})

	t.Run("ExactRecipe", func(t *testing.T) {
		if got := devLaunchBuildRecipeProblems(mk); len(got) != 0 {
			t.Fatalf("problems on the Makefile: %q", got)
		}
		want := append([]string{"sh scripts/go-tool.sh doctor"}, devLaunchRecipeLines()...)
		if got := devLaunchMakeDryRun(t); !slices.Equal(got, want) {
			t.Errorf("make -n printed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		dir, log, _ := devLaunchRealBuildRun(t)
		var wantLog string
		for _, line := range devLaunchRecipeLines()[1:] {
			wantLog += strings.TrimPrefix(line, "sh scripts/go-tool.sh ") + "\n"
		}
		if log != wantLog {
			t.Errorf("go ran\n%s\nwant\n%s", log, wantLog)
		}
		if fi, err := os.Stat(filepath.Join(dir, "build", "devlaunch")); err != nil || !fi.IsDir() {
			t.Errorf("build/devlaunch/ was not made: %v", err)
		}
		reordered := slices.Clone(devLaunchBuildRecipe)
		reordered[2], reordered[3] = reordered[3], reordered[2]
		continued := slices.Clone(devLaunchBuildRecipe)
		continued[2] += " \\"
		for _, tc := range []struct {
			name   string
			recipe []string
		}{
			{"extra_line", append(slices.Clone(devLaunchBuildRecipe), "@echo extra")},
			{"missing_line", devLaunchBuildRecipe[:len(devLaunchBuildRecipe)-1]},
			{"reordered", reordered},
			{"continued_line", continued},
			{"runs_a_built_binary", append(slices.Clone(devLaunchBuildRecipe), "@./build/devlaunch/ataniqd-devlaunch --version")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devLaunchExpectOne(t, devLaunchBuildRecipeProblems(devLaunchBuildText(phony, rule, tc.recipe)), "the recipe of devlaunch-build is")
			})
		}
	})

	t.Run("OnlyBuildDir", func(t *testing.T) {
		if got := devLaunchBuildDirProblems(devLaunchBuildRecipe); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		if got := devLaunchBuildDirProblems(devLaunchMakeDryRun(t)); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		ignore, err := os.ReadFile(filepath.Join(root(t), ".gitignore"))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(strings.Split(string(ignore), "\n"), "build/") {
			t.Error(".gitignore does not hold the line build/")
		}
		const build = "@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath "
		for _, tc := range []struct{ name, line, want string }{
			{"no_output_flag", build + "./cmd/ataniqd", "has 0 -o flags"},
			{"output_outside_folder", build + "-o build/canary/x ./cmd/ataniqd", "outside build/devlaunch/"},
			{"output_climbs_out", build + "-o build/devlaunch/../x ./cmd/ataniqd", "climbs out with .."},
			{"absolute_output", build + "-o /tmp/x ./cmd/ataniqd", "absolute path"},
			{"mkdir_other_folder", "@mkdir -p build/other", "nothing but \"mkdir -p build/devlaunch\" is allowed"},
			{"paired_tag", "@sh scripts/go-tool.sh build -tags ataniq_devlaunch,ataniq_canary -trimpath -o build/devlaunch/x ./cmd/ataniqd", "the dev tag is never paired"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devLaunchExpectOne(t, devLaunchBuildDirProblems(devLaunchWith(devLaunchBuildRecipe, 1, tc.line)), tc.want)
			})
		}
	})

	t.Run("NoOtherTargetNamesIt", func(t *testing.T) {
		if got := devLaunchCheckMakefile(mk); len(got) != 0 {
			t.Errorf("problems on the Makefile: %q", got)
		}
		if got := devLaunchCheckNoMentionUnder(repo, "scripts", "deploy"); len(got) != 0 {
			t.Errorf("problems under scripts and deploy: %q", got)
		}
		// The workflow runs make test-devlaunch, so it is held by check 4 (the
		// tag and the build target) and the CI half of check 8.
		files, err := canaryGithubFiles(repo)
		if err != nil {
			t.Fatal(err)
		}
		if got := devLaunchCheckWorkflow(files); len(got) != 0 {
			t.Errorf("problems under .github: %q", got)
		}
		for _, target := range []string{devLaunchBuildTarget, devLaunchTestTarget} {
			if rules := devLaunchRuleLines(mk, target); len(rules) != 1 {
				t.Errorf("%d rules of %s, want 1: %q", len(rules), target, rules)
			}
		}
		for _, line := range strings.Split(mk, "\n") {
			if m := makeRuleLine.FindStringSubmatch(line); m != nil && !makePhony.MatchString(line) {
				for _, target := range []string{devLaunchBuildTarget, devLaunchTestTarget} {
					if slices.Contains(strings.Fields(line[len(m[1])+1:]), target) {
						t.Errorf("a rule has %s as a prerequisite: %q", target, line)
					}
				}
			}
		}
		own := strings.Join(devLaunchRule(rule, devLaunchBuildRecipe), "\n")
		for _, tc := range []struct{ name, text, want string }{
			{"prerequisite_of_another", devLaunchMk(".PHONY: devlaunch-build release", own, "release: doctor devlaunch-build"), "another line names devlaunch-build"},
			{"recipe_calls_it", devLaunchMk(".PHONY: devlaunch-build release", own, "release: doctor", "\t@$(MAKE) devlaunch-build"), "another line names devlaunch-build"},
			{"variable_names_it", devLaunchMk("T = test-devlaunch"), "another line names test-devlaunch"},
			{"longer_name_allowed", devLaunchMk("my-devlaunch-build: doctor"), ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devLaunchExpectOne(t, devLaunchCheckMakefile(tc.text), tc.want)
			})
		}
	})

	t.Run("EveryOutputHasSuffix", func(t *testing.T) {
		if got := devLaunchBuildNameProblems(devLaunchBuildRecipe); len(got) != 0 {
			t.Errorf("problems on the recipe: %q", got)
		}
		if got := devLaunchBuildNameProblems(devLaunchMakeDryRun(t)); len(got) != 0 {
			t.Errorf("problems on make -n: %q", got)
		}
		const build = "@sh scripts/go-tool.sh build -tags ataniq_devlaunch -trimpath -o "
		for _, tc := range []struct {
			name   string
			recipe []string
			want   string
		}{
			{"release_name", devLaunchWith(devLaunchBuildRecipe, 1, build+"build/devlaunch/ataniqd ./cmd/ataniqd"), "a release name without the suffix -devlaunch"},
			{"witness_twice", append(slices.Clone(devLaunchBuildRecipe), build+"build/devlaunch/ataniq-witness-devlaunch ./cmd/ataniq-witness"), "./cmd/ataniq-witness is built 2 times"},
			{"witness_release_name", devLaunchWith(devLaunchBuildRecipe, 5, build+"build/devlaunch/ataniq-witness ./cmd/ataniq-witness"), "a release name without the suffix -devlaunch"},
			{"witness_missing", devLaunchWith(devLaunchBuildRecipe, 5), "./cmd/ataniq-witness is built 0 times"},
			{"name_of_another_command", devLaunchWith(devLaunchBuildRecipe, 1, build+"build/devlaunch/ataniq-home-devlaunch ./cmd/ataniqd"), "the output of ./cmd/ataniqd is ataniqd-devlaunch"},
			{"suffix_twice", devLaunchWith(devLaunchBuildRecipe, 1, build+"build/devlaunch/ataniqd-devlaunch-devlaunch ./cmd/ataniqd"), "the output of ./cmd/ataniqd is ataniqd-devlaunch"},
			{"command_missing", devLaunchWith(devLaunchBuildRecipe, 4), "./cmd/ataniq-home is built 0 times"},
			{"render_missing", devLaunchWith(devLaunchBuildRecipe, 6), "./cmd/ataniq-render is built 0 times"},
			{"render_witness_missing", devLaunchWith(devLaunchBuildRecipe, 7), "./cmd/ataniq-render-witness is built 0 times"},
			{"render_release_name", devLaunchWith(devLaunchBuildRecipe, 6, build+"build/devlaunch/ataniq-render ./cmd/ataniq-render"), "a release name without the suffix -devlaunch"},
			{"render_witness_twice", append(slices.Clone(devLaunchBuildRecipe), build+"build/devlaunch/ataniq-render-witness-devlaunch ./cmd/ataniq-render-witness"), "./cmd/ataniq-render-witness is built 2 times"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				devLaunchExpectOne(t, devLaunchBuildNameProblems(tc.recipe), tc.want)
			})
		}
	})

	t.Run("Instructions", func(t *testing.T) {
		requireInstructionImport(t, instructionEntry)
		row := instructionRow(t, "make devlaunch-build")
		requirePhrases(t, row, "Sole build with the dev tag", "`build/devlaunch/`", "No release, CI job or other target uses or depends on it",
			"The deploy kit installs the dev authority-host witness (`ataniq-witness-devlaunch`) with the others. It has no unit. The lead may run it by hand on scratch only, for the render-broker anchor only, with throwaway keys made there, each run logged",
			"Its other keys, slot and certificate are the owner's", "daemon, holder, launcher, home, authority-host witness, render broker and render witness",
			"The dev install kit installs the dev render units and never starts them", "`./tests/ -run 'DevLaunchTag\\|DevLaunchBuild'`")
		rules := agentInstructions(t)
		requirePhrases(t, rules, "An agent never runs a file of `build/devlaunch/`",
			"The `ataniq_devlaunch` tag is for the scratch machine only", "Never pair it with the canary or owner channel tag",
			"While dev-tagged code exists the whole suite is `make test`, `make test-canary`, `make test-ownerchannel` and `make test-devlaunch`",
			"CI runs it as its fourth job, naming the target and never the tag")
		guide := readFile(t, filepath.Join(root(t), "qualification/devlaunch/README.md"))
		requirePhrases(t, guide, "`ataniq-witness-devlaunch`", "`cmd/ataniq-witness`")
		forbidPhrases(t, rules, "The dev witness is not built", "no CI job runs it yet", "CI does not run it yet")
	})
}

// devLaunchWriteFiles writes the files of a map under dir.
func devLaunchWriteFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, data := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// devLaunchLister answers go list's stream of objects for the packages of each
// tag set, and an error for a tag set it has no packages for.
func devLaunchLister(sets map[string][]closurePackage) func(tags string) (string, error) {
	return func(tags string) (string, error) {
		pkgs, ok := sets[tags]
		if !ok {
			return "", errors.New("go list: boom")
		}
		var b strings.Builder
		enc := json.NewEncoder(&b)
		for _, p := range pkgs {
			if err := enc.Encode(p); err != nil {
				return "", err
			}
		}
		return b.String(), nil
	}
}

// devLaunchExpectAll checks a seeded case that may trip more than one rule:
// every problem the case expects, in the order the check returns them, each as
// a substring, and no other.
func devLaunchExpectAll(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("want %d problems holding %q, got %d:\n%s", len(want), want, len(got), strings.Join(got, "\n"))
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("problem %d is %q, want one holding %q", i, got[i], w)
		}
	}
}

func TestDevLaunchTagClosuresCheck(t *testing.T) {
	const devConstraint = "//go:build " + devLaunchTag + "\n\npackage x\n"
	dir := t.TempDir()
	devLaunchWriteFiles(t, dir, map[string]string{
		"tests/a_test.go": "package tests\n",
		"dep/dep.go":      "package dep\n",
		"dep/extra.go":    "package dep\n",
		"dep/dev.go":      devConstraint,
		"desk/main.go":    "package main\n",
		"desk/more.go":    "package main\n",
		"desk/dev.go":     devConstraint,
	})
	testsDir := filepath.Join(dir, "tests")
	testsPkg := closurePackage{ImportPath: "example.test/m/tests", Dir: testsDir, TestGoFiles: []string{"a_test.go"}}
	dep := func(built []string, ignored ...string) closurePackage {
		return closurePackage{ImportPath: "example.test/m/dep", Dir: filepath.Join(dir, "dep"), GoFiles: built, IgnoredGoFiles: ignored}
	}
	desk := func(built []string, ignored ...string) closurePackage {
		return closurePackage{ImportPath: deskCommand, Dir: filepath.Join(dir, "desk"), GoFiles: built, IgnoredGoFiles: ignored}
	}
	same := func(pkgs ...closurePackage) map[string][]closurePackage {
		return map[string][]closurePackage{"": pkgs, devLaunchTag: pkgs}
	}
	cleanTests := same(testsPkg, dep([]string{"dep.go"}))
	cleanDesk := same(desk([]string{"main.go"}))
	const devTags = `tags "` + devLaunchTag + `"`
	for _, tc := range []struct {
		name        string
		tests, desk map[string][]closurePackage
		want        []string // a substring for each problem, in order
	}{
		{"clean", cleanTests, cleanDesk, nil},
		// The point of each case is its first problem; the others are the
		// same fault seen by the other rules.
		{"tests_dev_file", map[string][]closurePackage{
			"":           {testsPkg, dep([]string{"dep.go"}, "dev.go")},
			devLaunchTag: {testsPkg, dep([]string{"dep.go", "dev.go"})},
		}, cleanDesk, []string{
			`tags "": the test closure of ./tests/ holds ` + filepath.Join(dir, "dep", "dev.go"),
			devTags + ": the test closure of ./tests/ holds " + filepath.Join(dir, "dep", "dev.go"),
			devTags + ": the test build of ./tests/ selects example.test/m/dep " + filepath.Join(dir, "dep", "dev.go"),
		}},
		{"tests_dev_file_left_out", same(testsPkg, dep([]string{"dep.go"}, "dev.go")), cleanDesk, []string{
			`tags "": the test closure of ./tests/ holds ` + filepath.Join(dir, "dep", "dev.go"),
			devTags + ": the test closure of ./tests/ holds " + filepath.Join(dir, "dep", "dev.go"),
		}},
		{"tests_dev_selects_more", map[string][]closurePackage{
			"":           {testsPkg, dep([]string{"dep.go"})},
			devLaunchTag: {testsPkg, dep([]string{"dep.go", "extra.go"})},
		}, cleanDesk, []string{devTags + ": the test build of ./tests/ selects example.test/m/dep " + filepath.Join(dir, "dep", "extra.go")}},
		{"tests_dev_leaves_out", map[string][]closurePackage{
			"":           {testsPkg, dep([]string{"dep.go", "extra.go"})},
			devLaunchTag: {testsPkg, dep([]string{"dep.go"})},
		}, cleanDesk, []string{devTags + ": the test build of ./tests/ leaves out example.test/m/dep " + filepath.Join(dir, "dep", "extra.go")}},
		{"tests_listing_error", map[string][]closurePackage{"": {testsPkg, dep([]string{"dep.go"})}}, cleanDesk,
			[]string{devTags + ": go list: boom"}},
		{"tests_untagged_listing_error", map[string][]closurePackage{devLaunchTag: {testsPkg}}, cleanDesk,
			[]string{`tags "": go list: boom`}},
		{"tests_untagged_selects_no_source", same(), cleanDesk, []string{
			`tags "": the listing holds no test file of ` + testsDir,
			"the untagged build of ./tests/ selects no source",
		}},
		{"desk_dev_file", cleanTests, map[string][]closurePackage{
			"":           {desk([]string{"main.go"}, "dev.go")},
			devLaunchTag: {desk([]string{"main.go", "dev.go"})},
		}, []string{
			`tags "": ` + deskCommand + "/dev.go has a build constraint that names a tag",
			devTags + ": " + deskCommand + "/dev.go has a build constraint that names a tag",
			devTags + " select other sources of the desk binary than the untagged build",
		}},
		{"desk_dev_selects_more", cleanTests, map[string][]closurePackage{
			"":           {desk([]string{"main.go"})},
			devLaunchTag: {desk([]string{"main.go", "more.go"})},
		}, []string{devTags + " select other sources of the desk binary than the untagged build"}},
		{"desk_listing_error", cleanTests, map[string][]closurePackage{"": {desk([]string{"main.go"})}},
			[]string{devTags + ": go list: boom"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := devLaunchCheckClosures(devLaunchLister(tc.tests), devLaunchLister(tc.desk), testsDir, newClosureHeaders())
			devLaunchExpectAll(t, got, tc.want)
		})
	}
	t.Run("broken_listing", func(t *testing.T) {
		broken := func(string) (string, error) { return "{", nil }
		got := devLaunchCheckTestsClosure(broken, testsDir, newClosureHeaders())
		devLaunchExpectAll(t, got, []string{`tags "": unexpected EOF`})
	})
}

// The check on a real module of its own, listed by the real go command: the
// dev tag is named by a file of a dependency of the test package, which only
// the dev listing builds.
func TestDevLaunchTagClosuresFixtureModule(t *testing.T) {
	tool := canaryGoTool(t)
	const testFile = "package tests\n\nimport (\n\t\"testing\"\n\n\t\"review/dep\"\n)\n\n" +
		"func TestValue(t *testing.T) {\n\tif v := dep.Value(); v != 0 {\n\t\tt.Fatalf(\"dependency returned %d, want 0\", v)\n\t}\n}\n"
	const plainDep = "package dep\n\n// Value is 0.\nfunc Value() int { return 0 }\n"
	const devDep = "//go:build " + devLaunchTag + "\n\npackage dep\n\n// Dev is built with the dev tag.\nfunc Dev() {}\n"
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  []string
	}{
		{"dependency_names_tag", map[string]string{"dep/dep.go": plainDep, "dep/dev.go": devDep}, []string{
			`tags "": the test closure of ./tests/ holds`,
			`tags "` + devLaunchTag + `": the test closure of ./tests/ holds`,
			`tags "` + devLaunchTag + `": the test build of ./tests/ selects review/dep`,
		}},
		{"clean_dependency", map[string]string{"dep/dep.go": plainDep}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{"go.mod": "module review\n\ngo 1.21\n", "tests/dep_test.go": testFile}
			maps.Copy(files, tc.files)
			devLaunchWriteFiles(t, dir, files)
			list := func(tags string) (string, error) {
				args := []string{"list"}
				if tags != "" {
					args = append(args, "-tags", tags)
				}
				cmd := exec.Command(tool, append(append(args, closureListFlags...), "./tests/")...)
				cmd.Dir = dir
				cmd.Env = canaryGoEnv()
				var stderr strings.Builder
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					return "", fmt.Errorf("go list: %v\n%s", err, stderr.String())
				}
				return string(out), nil
			}
			headers := newClosureHeaders()
			devLaunchExpectAll(t, devLaunchCheckTestsClosure(list, filepath.Join(dir, "tests"), headers), tc.want)
			if _, ok := headers.cache[filepath.Join(dir, "dep", "dep.go")]; !ok {
				t.Errorf("the check did not read dep/dep.go")
			}
		})
	}
}

// devLaunchMarkFile is a sample Go file with a constraint line and a comment
// that holds the mark.
func devLaunchMarkFile(header, mark string) *fstest.MapFile {
	return &fstest.MapFile{Data: []byte(header + "\n\npackage x\n\n// " + mark + "\n")}
}

func TestDevLaunchTagMarkSourceCheck(t *testing.T) {
	mark := buildtags.Mark()
	layout := func(source string) fstest.MapFS {
		return fstest.MapFS{devLaunchLayoutFile: {Data: []byte(devLaunchHeader(devLaunchOn) + "\n\npackage hostlayout\n\n" + source + "\n")}}
	}
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		mark  string
		want  string // a substring of the one problem, or "" for none
	}{
		{"agrees", layout(`const Mark = "` + mark + `"`), mark, ""},
		{"agrees_in_a_group", layout("const (\n\tMode = \"x\"\n\tMark = `" + mark + "`\n)"), mark, ""},
		{"no_layout_file", fstest.MapFS{}, mark, ""},
		{"differs", layout(`const Mark = "` + mark + `x"`), mark, "const Mark is "},
		{"no_const", layout(`const Other = "` + mark + `"`), mark, "no package-level const Mark"},
		{"mark_is_a_variable", layout(`var Mark = "` + mark + `"`), mark, "no package-level const Mark"},
		{"const_not_literal", layout(`const Mark = "` + mark[:4] + `" + "` + mark[4:] + `"`), mark, "not a plain string literal"},
		{"const_from_another_name", layout(`const Other = "` + mark + `"` + "\nconst Mark = Other"), mark, "not a plain string literal"},
		{"does_not_parse", layout(`const Mark = `), mark, "does not parse"},
		{"empty_mark", layout(`const Mark = ""`), "", "the mark is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devLaunchExpectOne(t, devLaunchCheckMarkSource(tc.files, tc.mark), tc.want)
		})
	}
}

func TestDevLaunchTagMarkCheck(t *testing.T) {
	mark := buildtags.Mark()
	dev := func(header string) *fstest.MapFile { return devLaunchMarkFile(devLaunchHeader(header), mark) }
	text := &fstest.MapFile{Data: []byte("the mark is " + mark + "\n")}
	for _, tc := range []struct {
		name  string
		files fstest.MapFS
		mark  string
		want  string // a substring of the one problem, or "" for none
	}{
		{"dev_tagged_file", fstest.MapFS{devLaunchLayoutFile: dev(devLaunchOn)}, mark, ""},
		{"dev_tagged_test", fstest.MapFS{"cmd/ataniqd/devlaunch_linux_test.go": dev(devLaunchOn)}, mark, ""},
		{"dev_tagged_file_under_any_name", fstest.MapFS{"internal/x/y.go": dev(devLaunchOn)}, mark, ""},
		{"no_mark_anywhere", fstest.MapFS{"internal/x/x.go": goSource(""), "docs/x.md": {Data: []byte("text\n")}}, mark, ""},
		{"build_folder_skipped", fstest.MapFS{"build/devlaunch/x.txt": text}, mark, ""},
		{"git_folder_skipped", fstest.MapFS{".git/objects/x": text, "third_party/y/.git/x": text}, mark, ""},
		{"dist_folder_skipped", fstest.MapFS{"dist/x.txt": text}, mark, ""},
		{"nested_module_skipped", fstest.MapFS{".hidden/nested/go.mod": {Data: []byte("module nested\n")}, ".hidden/nested/x.txt": text}, mark, ""},
		{"untagged_go_file", fstest.MapFS{"internal/x/x.go": devLaunchMarkFile("", mark)},
			mark, "internal/x/x.go: holds the dev build's mark"},
		{"off_file", fstest.MapFS{"cmd/ataniqd/devlaunch_off_linux.go": dev(devLaunchOffExpr)},
			mark, "cmd/ataniqd/devlaunch_off_linux.go: holds the dev build's mark"},
		{"conflict_file", fstest.MapFS{devLaunchConflictFile: dev(devLaunchPair)},
			mark, devLaunchConflictFile + ": holds the dev build's mark"},
		{"canary_and_dev_file", fstest.MapFS{"internal/x/x.go": dev("linux && ataniq_devlaunch && ataniq_canary")},
			mark, "internal/x/x.go: holds the dev build's mark"},
		{"dev_without_linux", fstest.MapFS{"internal/x/x.go": dev("ataniq_devlaunch")},
			mark, "is built without linux and the tag together"},
		{"testdata_file", fstest.MapFS{"internal/x/testdata/y.go": dev(devLaunchOn)},
			mark, "internal/x/testdata/y.go: holds the dev build's mark"},
		{"markdown_file", fstest.MapFS{"docs/x.md": text}, mark, "docs/x.md: holds the dev build's mark"},
		{"shell_script", fstest.MapFS{"scripts/x.sh": {Data: []byte("#!/bin/sh\necho " + mark + "\n")}},
			mark, "scripts/x.sh: holds the dev build's mark"},
		{"empty_mark", fstest.MapFS{"x.txt": text}, "", "the mark is empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devLaunchExpectOne(t, devLaunchCheckMark(tc.files, tc.mark), tc.want)
		})
	}
}

// Links and what cannot be read, on a real folder: a link to a folder is not
// followed, a dangling link is skipped, a link to a file is read, and a file
// that cannot be read is a problem.
func TestDevLaunchTagMarkCheckFiles(t *testing.T) {
	mark := buildtags.Mark()
	dir := t.TempDir()
	devLaunchWriteFiles(t, dir, map[string]string{
		"plain/x.txt":       "no mark here\n",
		"build/held/x.txt":  mark + "\n",
		"holder/inside.txt": mark + "\n",
	})
	for name, target := range map[string]string{
		"link_to_build": "build",
		"link_to_plain": "plain",
		"dangling":      "missing",
		"holder_link":   "holder/inside.txt",
	} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}
	got := devLaunchCheckMark(os.DirFS(dir), mark)
	devLaunchExpectAll(t, got, []string{
		"holder/inside.txt: holds the dev build's mark",
		"holder_link: holds the dev build's mark",
	})
	if os.Geteuid() != 0 {
		unreadable := filepath.Join(dir, "plain", "x.txt")
		if err := os.Chmod(unreadable, 0); err != nil {
			t.Fatal(err)
		}
		got = devLaunchCheckMark(os.DirFS(dir), mark)
		if len(got) != 3 || !strings.Contains(got[2], "plain/x.txt: cannot be read") {
			t.Errorf("an unreadable file: %q", got)
		}
	}
}

// The sample command of TestDevLaunchTagMainCheck: the witness's shape (main,
// entry whose first statement is the start check, devStart in a dev file and
// its release counterpart), parsed and never built. A constraint line is made
// by devLaunchHeader so that no line of this file starts with one.
const (
	devLaunchMainWitness = `package main

import (
	"context"
	"io"
	"os"
	"os/signal"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code := entry(ctx, "/", os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func entry(ctx context.Context, hostRoot string, args []string, out, diag io.Writer) int {
	if err := devStart(hostRoot, args, diag); err != nil {
		return 1
	}
	return run(ctx, hostRoot, args, out, diag)
}

func run(ctx context.Context, hostRoot string, args []string, out, diag io.Writer) int { return 0 }
`
	// The home's main: os.Exit around the call of entry.
	devLaunchMainHome = `package main

import (
	"io"
	"os"
)

func main() {
	os.Exit(entry("/", os.Args[1:], os.Stdout, os.Stderr, os.Geteuid()))
}

func entry(hostRoot string, args []string, out, diag io.Writer, uid int) int {
	if err := devStart(hostRoot, args, diag); err != nil {
		return 1
	}
	return run(hostRoot, args, out, diag, uid)
}

func run(hostRoot string, args []string, out, diag io.Writer, uid int) int { return 0 }
`
	devLaunchMainDev = `

package main

import (
	"fmt"
	"io"
	"os"

	"ataniq/internal/hostlayout"
)

func devStart(hostRoot string, args []string, diag io.Writer) error {
	fmt.Fprintln(diag, hostlayout.StartLine())
	return devCheck(hostRoot)
}

func devCheck(hostRoot string) error {
	if err := hostlayout.CheckHost(os.DirFS(hostRoot), "/x"); err != nil {
		return err
	}
	return hostlayout.CheckSelf("/x", "")
}
`
	devLaunchMainOff = `

package main

import "io"

func devStart(hostRoot string, args []string, diag io.Writer) error { return nil }
`
)

// devLaunchMainTree is the sample command at cmd/x, a MapFS of its three
// files, edited by mod.
func devLaunchMainTree(mod func(files map[string]string)) fstest.MapFS {
	files := map[string]string{
		"cmd/x/main_linux.go":          devLaunchMainWitness,
		"cmd/x/devlaunch_linux.go":     devLaunchHeader(devLaunchOn) + devLaunchMainDev,
		"cmd/x/devlaunch_off_linux.go": devLaunchHeader(devLaunchOffExpr) + devLaunchMainOff,
	}
	if mod != nil {
		mod(files)
	}
	tree := fstest.MapFS{}
	for name, text := range files {
		tree[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return tree
}

func TestDevLaunchTagMainCheck(t *testing.T) {
	dev := func(files map[string]string, from, to string) {
		const name = "cmd/x/devlaunch_linux.go"
		if !strings.Contains(files[name], from) {
			t.Fatalf("the dev file lacks %q", from)
		}
		files[name] = strings.Replace(files[name], from, to, 1)
	}
	shared := func(files map[string]string, from, to string) {
		const name = "cmd/x/main_linux.go"
		if !strings.Contains(files[name], from) {
			t.Fatalf("the shared file lacks %q", from)
		}
		files[name] = strings.Replace(files[name], from, to, 1)
	}
	// The command's start in the launcher's shape, which is not an entry: devStart
	// is called by run after its argument check.
	partial := func(files map[string]string) {
		files["cmd/x/main_linux.go"] = `package main

import (
	"io"
	"os"
)

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func run(args []string, diag io.Writer) int {
	if len(args) == 0 {
		return 2
	}
	if err := devStart("/", args, diag); err != nil {
		return 1
	}
	return 0
}
`
	}
	const (
		x       = "cmd/x"
		missing = "the dev build declares "
	)
	pending := func(commands ...string) []devLaunchPendingEntry {
		var list []devLaunchPendingEntry
		for _, c := range commands {
			list = append(list, devLaunchPendingEntry{c, "a sample"})
		}
		return list
	}
	for _, tc := range []struct {
		name     string
		tree     fstest.MapFS
		commands []string
		pending  []devLaunchPendingEntry
		want     []string // a substring for each problem, in order
	}{
		{"witness_shape", devLaunchMainTree(nil), []string{x}, nil, nil},
		{"home_shape", devLaunchMainTree(func(f map[string]string) { f["cmd/x/main_linux.go"] = devLaunchMainHome }), []string{x}, nil, nil},
		{"helper_in_dev_file", devLaunchMainTree(func(f map[string]string) {
			dev(f, "return devCheck(hostRoot)\n}", "return devAgain(hostRoot)\n}\n\nfunc devAgain(hostRoot string) error { return devCheck(hostRoot) }")
		}), []string{x}, nil, nil},
		{"hostlayout_alias", devLaunchMainTree(func(f map[string]string) {
			dev(f, "\t\"ataniq/internal/hostlayout\"", "\thl \"ataniq/internal/hostlayout\"")
			dev(f, "hostlayout.StartLine()", "hl.StartLine()")
			dev(f, "hostlayout.CheckHost(", "hl.CheckHost(")
			dev(f, "hostlayout.CheckSelf(", "hl.CheckSelf(")
		}), []string{x}, nil, nil},
		{"other_os_main_ignored", devLaunchMainTree(func(f map[string]string) {
			f["cmd/x/main_other.go"] = devLaunchHeader("!linux") + "\n\npackage main\n\nfunc main() {}\n"
		}), []string{x}, nil, nil},
		{"pending_without_start", devLaunchMainTree(func(f map[string]string) {
			delete(f, "cmd/x/devlaunch_linux.go")
			delete(f, "cmd/x/devlaunch_off_linux.go")
			f["cmd/x/main_linux.go"] = "package main\n\nfunc main() {}\n"
		}), []string{x}, pending(x), nil},
		{"no_dev_start", devLaunchMainTree(func(f map[string]string) {
			delete(f, "cmd/x/devlaunch_linux.go")
			shared(f, "\tif err := devStart(hostRoot, args, diag); err != nil {\n\t\treturn 1\n\t}\n", "")
		}), []string{x}, nil, []string{
			x + ": " + missing + "devStart 0 times",
			x + ": the first statement of entry is not an if that calls devStart",
		}},
		{"no_check_host", devLaunchMainTree(func(f map[string]string) {
			dev(f, "\tif err := hostlayout.CheckHost(os.DirFS(hostRoot), \"/x\"); err != nil {\n\t\treturn err\n\t}\n", "\t_ = os.DirFS(hostRoot)\n")
		}), []string{x}, nil, []string{x + ": the code reachable from devStart does not call hostlayout.CheckHost"}},
		{"no_check_self", devLaunchMainTree(func(f map[string]string) {
			dev(f, "\treturn hostlayout.CheckSelf(\"/x\", \"\")", "\treturn nil")
		}), []string{x}, nil, []string{x + ": the code reachable from devStart does not call hostlayout.CheckSelf"}},
		{"no_start_line", devLaunchMainTree(func(f map[string]string) {
			dev(f, "\tfmt.Fprintln(diag, hostlayout.StartLine())\n", "\tfmt.Fprintln(diag)\n")
		}), []string{x}, nil, []string{x + ": the code reachable from devStart does not call hostlayout.StartLine"}},
		{"helper_in_shared_file", devLaunchMainTree(func(f map[string]string) {
			dev(f, "return devCheck(hostRoot)\n}", "return devShared(hostRoot)\n}")
			dev(f, "func devCheck(", "func devUnused(")
			f["cmd/x/main_linux.go"] += `
func devShared(hostRoot string) error {
	if err := hostlayout.CheckHost(os.DirFS(hostRoot), "/x"); err != nil {
		return err
	}
	return hostlayout.CheckSelf("/x", "")
}
`
		}), []string{x}, nil, []string{
			x + ": the code reachable from devStart does not call hostlayout.CheckHost",
			x + ": the code reachable from devStart does not call hostlayout.CheckSelf",
		}},
		{"other_hostlayout_import", devLaunchMainTree(func(f map[string]string) {
			dev(f, "\t\"ataniq/internal/hostlayout\"", "\t\"example.test/m/hostlayout\"")
		}), []string{x}, nil, []string{
			x + ": the code reachable from devStart does not call hostlayout.StartLine",
			x + ": the code reachable from devStart does not call hostlayout.CheckHost",
			x + ": the code reachable from devStart does not call hostlayout.CheckSelf",
		}},
		{"main_skips_entry", devLaunchMainTree(func(f map[string]string) {
			shared(f, "code := entry(ctx, \"/\", os.Args[1:], os.Stdout, os.Stderr)", "code := run(ctx, \"/\", os.Args[1:], os.Stdout, os.Stderr)")
		}), []string{x}, nil, []string{
			x + ": main does not call entry",
			x + ": main calls run, another package-level function of the dev build",
		}},
		{"main_calls_run_too", devLaunchMainTree(func(f map[string]string) {
			shared(f, "\tstop()\n", "\tstop()\n\trun(ctx, \"/\", nil, os.Stdout, os.Stderr)\n")
		}), []string{x}, nil, []string{x + ": main calls run, another package-level function of the dev build"}},
		{"entry_runs_command_first", devLaunchMainTree(func(f map[string]string) {
			shared(f, "\tif err := devStart(hostRoot, args, diag); err != nil {\n\t\treturn 1\n\t}\n\treturn run(ctx, hostRoot, args, out, diag)",
				"\tcode := run(ctx, hostRoot, args, out, diag)\n\tif err := devStart(hostRoot, args, diag); err != nil {\n\t\treturn 1\n\t}\n\treturn code")
		}), []string{x}, nil, []string{x + ": the first statement of entry is not an if that calls devStart"}},
		{"entry_ignores_the_error", devLaunchMainTree(func(f map[string]string) {
			shared(f, "\tif err := devStart(hostRoot, args, diag); err != nil {\n\t\treturn 1\n\t}\n", "\tdevStart(hostRoot, args, diag)\n")
		}), []string{x}, nil, []string{x + ": the first statement of entry is not an if that calls devStart"}},
		{"entry_returns_on_success", devLaunchMainTree(func(f map[string]string) {
			shared(f, "err != nil {\n\t\treturn 1\n\t}\n\treturn run(ctx, hostRoot, args, out, diag)", "err == nil {\n\t\treturn 1\n\t}\n\treturn run(ctx, hostRoot, args, out, diag)")
		}), []string{x}, nil, []string{x + ": the first statement of entry is not an if that calls devStart"}},
		{"off_start_does_work", devLaunchMainTree(func(f map[string]string) {
			f["cmd/x/devlaunch_off_linux.go"] = devLaunchHeader(devLaunchOffExpr) + strings.Replace(devLaunchMainOff, "{ return nil }", "{\n\tdiag.Write(nil)\n\treturn nil\n}", 1)
		}), []string{x}, nil, []string{x + ": the release build's devStart is not exactly return nil"}},
		{"no_off_start", devLaunchMainTree(func(f map[string]string) { delete(f, "cmd/x/devlaunch_off_linux.go") }), []string{x}, nil,
			[]string{x + ": the release build declares devStart 0 times"}},
		{"off_start_in_a_shared_file", devLaunchMainTree(func(f map[string]string) {
			delete(f, "cmd/x/devlaunch_linux.go")
			delete(f, "cmd/x/devlaunch_off_linux.go")
			f["cmd/x/main_linux.go"] += "\nfunc devStart(hostRoot string, args []string, diag io.Writer) error { return nil }\n"
		}), []string{x}, nil, []string{
			x + ": the code reachable from devStart does not call hostlayout.StartLine",
			x + ": the code reachable from devStart does not call hostlayout.CheckHost",
			x + ": the code reachable from devStart does not call hostlayout.CheckSelf",
			x + ": the release build's devStart is declared in cmd/x/main_linux.go, which the dev build also selects",
		}},
		{"two_linux_mains", devLaunchMainTree(func(f map[string]string) {
			f["cmd/x/second_linux.go"] = "package main\n\nfunc main() {}\n"
		}), []string{x}, nil, []string{x + ": " + missing + "main 2 times"}},
		{"main_in_a_dev_file", devLaunchMainTree(func(f map[string]string) {
			shared(f, "func main() {", "func mainUnused() {")
			f["cmd/x/devmain_linux.go"] = devLaunchHeader(devLaunchOn) + "\n\npackage main\n\nfunc main() { entry() }\n"
		}), []string{x}, nil, []string{x + ": main is declared in cmd/x/devmain_linux.go, which the release build does not select"}},
		{"pending_passes", devLaunchMainTree(nil), []string{x}, pending(x),
			[]string{x + " is in devLaunchStartPending and passes this check; remove it from the list"}},
		{"pending_partial_start", devLaunchMainTree(partial), []string{x}, pending(x), nil},
		{"pending_twice", devLaunchMainTree(partial), []string{x}, pending(x, x), []string{"devLaunchStartPending names " + x + " twice"}},
		{"pending_unknown", devLaunchMainTree(nil), []string{x}, pending("cmd/y"),
			[]string{"devLaunchStartPending names cmd/y, which is not in devLaunchCommands"}},
		{"command_twice", devLaunchMainTree(nil), []string{x, x}, nil, []string{"devLaunchCommands names " + x + " twice"}},
		{"command_missing", devLaunchMainTree(nil), []string{"cmd/z"}, nil, []string{"cmd/z: the command folder is missing"}},
		{"pending_command_missing", devLaunchMainTree(nil), []string{"cmd/z"}, pending("cmd/z"), []string{"cmd/z: the command folder is missing"}},
		{"unparsable", devLaunchMainTree(func(f map[string]string) { f["cmd/x/main_linux.go"] = "package main\n\nfunc main( {\n" }), []string{x}, nil,
			[]string{x + "/main_linux.go: does not parse"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devLaunchExpectAll(t, devLaunchCheckMains(tc.tree, tc.commands, tc.pending), tc.want)
		})
	}
}

// devLaunchGoodWorkflow is a workflow file with the first three jobs, and
// devLaunchGoodJob the job test-devlaunch that completes it.
const (
	devLaunchGoodWorkflow = `name: test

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
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v4
      - run: make test-canary
  test-ownerchannel:
    runs-on: ubuntu-24.04
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v4
      - run: make test-ownerchannel
`
	devLaunchGoodJob = `  test-devlaunch:
    runs-on: ubuntu-24.04
    timeout-minutes: 30
    permissions:
      contents: read
    steps:
      - uses: actions/checkout@v4
        with:
          persist-credentials: false
          fetch-depth: 0
          fetch-tags: true
      - uses: actions/setup-go@v5
        with:
          go-version-file: .go-version
      - run: make -n bootstrap
      - run: make bootstrap
      - run: make test-devlaunch
`
)

func TestDevLaunchTagCIJobCheck(t *testing.T) {
	makefile := devLaunchMk(".PHONY: test-devlaunch", "", "test-devlaunch: doctor", "\t@true")
	const last = "      - run: make test-devlaunch\n"
	// job edits the job alone, and whole the workflow with the job.
	job := func(old, new string) string {
		if !strings.Contains(devLaunchGoodJob, old) {
			t.Fatalf("the sample job lacks %q", old)
		}
		return strings.Replace(devLaunchGoodJob, old, new, 1)
	}
	whole := func(job string) map[string]string {
		return map[string]string{"test.yml": devLaunchGoodWorkflow + job}
	}
	workflow := func(old, new string) map[string]string {
		if !strings.Contains(devLaunchGoodWorkflow, old) {
			t.Fatalf("the sample workflow lacks %q", old)
		}
		return map[string]string{"test.yml": strings.Replace(devLaunchGoodWorkflow, old, new, 1) + devLaunchGoodJob}
	}
	const (
		permissionsOfJob = "    permissions:\n      contents: read\n    steps:\n"
		topPermissions   = "\npermissions:\n  contents: read\n"
		timeout          = "    timeout-minutes: 30\n"
	)
	for _, tc := range []struct {
		name     string
		files    map[string]string
		makefile string
		tagged   bool
		want     []string // a substring for each problem, in order
	}{
		{"the_sample", whole(devLaunchGoodJob), makefile, true, nil},
		{"untagged_no_job", map[string]string{"test.yml": devLaunchGoodWorkflow}, makefile, false, nil},
		{"permissions_inherited", whole(job(permissionsOfJob, "    steps:\n")), makefile, true, nil},
		{"tagged_no_job", map[string]string{"test.yml": devLaunchGoodWorkflow}, makefile, true, []string{"no job test-devlaunch while Go files name the tag"}},
		{"no_test_yml", map[string]string{"other.yml": "name: other\n"}, makefile, true, []string{"test.yml: missing"}},
		{"no_makefile_rule", whole(devLaunchGoodJob), devLaunchMk(".PHONY: other", "", "other: doctor"), true, []string{"the Makefile has no rule of that name"}},
		{"names_the_tag", whole(job(last, last+"      - run: go test -tags ataniq_devlaunch ./...\n")), makefile, true, []string{
			"names the tag ataniq_devlaunch",
			`runs "go test -tags ataniq_devlaunch ./..."`,
		}},
		{"names_the_tag_in_a_comment", whole(job(last, "      # ataniq_devlaunch\n"+last)), makefile, true, []string{"names the tag ataniq_devlaunch"}},
		{"runs_the_build_target", whole(job(last, last+"      - run: make devlaunch-build\n")), makefile, true, []string{`runs "make devlaunch-build"`}},
		{"runs_another_command", whole(job(last, last+"      - run: make test\n")), makefile, true, []string{`runs "make test"`}},
		{"runs_out_of_order", whole(job("      - run: make bootstrap\n"+last, last+"      - run: make bootstrap\n")), makefile, true,
			[]string{"in that order, is required"}},
		{"does_not_run_the_target", whole(job(last, "")), makefile, true, []string{"in that order, is required"}},
		{"duplicate_doctor", whole(job(last, "      - run: make doctor\n"+last)), makefile, true, []string{`runs "make doctor"`}},
		{"uploads", whole(job(last, last+"      - uses: actions/upload-artifact@v4\n")), makefile, true, []string{"uses actions/upload-artifact@v4"}},
		{"local_action", whole(job(last, last+"      - uses: ./.github/actions/x\n")), makefile, true, []string{"uses ./.github/actions/x"}},
		{"continue_on_error", whole(job(timeout, timeout+"    continue-on-error: true\n")), makefile, true, []string{
			"has the key continue-on-error",
			`has "continue-on-error: true", which could keep it from failing`,
		}},
		{"if_on_a_step", whole(job(last, last+"        if: always()\n")), makefile, true, []string{
			"has the key if",
			`has "if: always()", which could keep it from failing`,
		}},
		{"needs", whole(job(timeout, timeout+"    needs: test\n")), makefile, true, []string{"has the key needs"}},
		{"env_in_job", whole(job(timeout, timeout+"    env:\n      MAKEFLAGS: n\n")), makefile, true, []string{"has the key env", "has the key MAKEFLAGS"}},
		{"env_in_workflow", workflow(topPermissions, "\nenv:\n  MAKEFLAGS: n\npermissions:\n  contents: read\n"), makefile, true, []string{"top-level key env"}},
		{"working_directory", whole(job(last, "        working-directory: build\n"+last)), makefile, true, []string{"has the key working-directory"}},
		{"flow_mapping_step", whole(job(last, last+"      - {run: make test}\n")), makefile, true, []string{
			`runs "make test"`,
			"a form this check does not read",
		}},
		{"write_permission", whole(job("contents: read", "contents: write")), makefile, true, []string{"is not read-only"}},
		{"permissions_stated_nowhere", map[string]string{"test.yml": strings.Replace(devLaunchGoodWorkflow, topPermissions, "\n", 1) + job(permissionsOfJob, "    steps:\n")},
			makefile, true, []string{"neither the job nor the workflow states its permissions"}},
		{"second_job_of_the_name", whole(devLaunchGoodJob + devLaunchGoodJob), makefile, true, []string{"2 jobs named test-devlaunch"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			devLaunchExpectAll(t, devLaunchCheckCIJob(tc.files, tc.makefile, tc.tagged), tc.want)
		})
	}
}
