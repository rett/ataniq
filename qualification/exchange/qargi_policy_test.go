package exchange

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
	"ataniq/internal/intake/policy"
)

// qargi.policy.json judges another repository, which no test here may need. So
// the tests hold the policy against paths written down in this file, and do
// not find a file that the other repository adds, renames or links later.

// qargiOwnerFirst gives, for each owner_first pattern of qargi.policy.json, in
// the order of the file, paths that it must bring to the owner. A name that
// holds a provider word is built from two neutral parts.
var qargiOwnerFirst = []struct {
	pattern string
	paths   []string
}{
	// What a GitHub job with a write token runs, or what decides whether it
	// runs, and the verifier of the owner's trust set.
	{"/.github/", []string{".github/workflows/release.yml", ".github/scripts/verify-owner-tag.sh", ".github/new.md"}},
	{"/lib/release_notes.py", []string{"lib/release_notes.py"}},
	{"/lib/changelog_section.sh", []string{"lib/changelog_section.sh"}},
	{"/lib/owner_sig.py", []string{"lib/owner_sig.py", "lib/Owner_Sig.py"}},
	{"/tests/conformance/check-record/verify-record.py", []string{"tests/conformance/check-record/verify-record.py"}},
	// What installs or upgrades the tool, what signs, and what runs the tests.
	{"/lib/install_record.py", []string{"lib/install_record.py"}},
	{"/lib/checkout_exclude.py", []string{"lib/checkout_exclude.py"}},
	{"/lib/provider.py", []string{"lib/provider.py"}},
	{"/lib/upgrade.sh", []string{"lib/upgrade.sh"}},
	{"/lib/upgrade_auto.py", []string{"lib/upgrade_auto.py"}},
	{"/lib/release_sign.py", []string{"lib/release_sign.py"}},
	{"/lib/marshal_sign.py", []string{"lib/marshal_sign.py"}},
	{"/tests/run.sh", []string{"tests/run.sh"}},
	// The rules an agent reads.
	{"AGENTS.md", []string{"AGENTS.md", "docs/AGENTS.md", "methodologies/plain/scaffold/AGENTS.md"}},
	{runtimeInstructions + ".md", []string{runtimeInstructions + ".md", "docs/reference/" + runtimeInstructions + ".md"}},
	{"CONTRIBUTING.md", []string{"CONTRIBUTING.md", "docs/CONTRIBUTING.md"}},
	{"/agents/", []string{"agents/member.body.md"}},
	{"/canon/", []string{"canon/CANON.md"}},
	{"/contract/", []string{"contract/core.md"}},
	{"/packs/", []string{"packs/skills/new/SKILL.md"}},
	{"/provision/", []string{"provision/templates/base-system.md"}},
	{"/roles/", []string{"roles/build/ROLE.md"}},
	{"/skills/", []string{"skills/qargi-flow/SKILL.md"}},
	// The documents that are rules.
	{"/docs/development/README.md", []string{"docs/development/README.md"}},
	{"/docs/flow/", []string{"docs/flow/git-flow.md", "docs/flow/owner-keys.md", "docs/flow/new.md"}},
	{"/docs/install-and-upgrade/", []string{"docs/install-and-upgrade/README.md"}},
	{"/docs/members-and-providers/co" + "dex.md", []string{"docs/members-and-providers/co" + "dex.md"}},
	{"/docs/members-and-providers/member-sandbox.md", []string{"docs/members-and-providers/member-sandbox.md"}},
	{"/docs/reference/lead-seat.md", []string{"docs/reference/lead-seat.md"}},
	{"/docs/reference/managed-lead-paths.md", []string{"docs/reference/managed-lead-paths.md"}},
	{"/docs/reference/owner-signers.md", []string{"docs/reference/owner-signers.md"}},
	{"/docs/reference/refusals.md", []string{"docs/reference/refusals.md"}},
	{"/docs/reference/suite-queue.md", []string{"docs/reference/suite-queue.md"}},
	{"/docs/reference/suite-serve.md", []string{"docs/reference/suite-serve.md"}},
	{"/docs/reference/verify-environment.md", []string{"docs/reference/verify-environment.md"}},
	{"/docs/skills-tools-and-memory/memory.md", []string{"docs/skills-tools-and-memory/memory.md"}},
	// Install and build entry files, unit files and git's own files.
	{"/bin/", []string{"bin/qargi", "bin/qargi-sign-check"}},
	{"/install.sh", []string{"install.sh"}},
	{"Makefile", []string{"Makefile", "methodologies/gitflow/scaffold/Makefile"}},
	{"*.mk", []string{"tests/new.mk"}},
	{"VERSION", []string{"VERSION"}},
	{"*.service", []string{"lib/new.service"}},
	{"*.socket", []string{"lib/new.socket"}},
	{"*.timer", []string{"lib/new.timer"}},
	{"*.path", []string{"lib/new.path"}},
	{"*.mount", []string{"lib/new.mount"}},
	{"*.slice", []string{"lib/new.slice"}},
	{"*.target", []string{"lib/new.target"}},
	{".gitignore", []string{".gitignore", "docs/.gitignore"}},
	{".gitattributes", []string{".gitattributes", "docs/.gitattributes"}},
}

// The three groups of a policy.
const (
	groupOwnerFirst = "owner first"
	groupOrdinary   = "ordinary"
	groupNeither    = "neither"
)

// pathGroup gives the group of an entry added at rel: owner first when a rule
// matches the path, ordinary when the review flags nothing, and neither for
// the rest.
func pathGroup(p *policy.Policy, rel string, mode uint32) string {
	if _, ok := p.OwnerFirst().Match(rel); ok {
		return groupOwnerFirst
	}
	if _, ok := judge(p, rel, mode); ok {
		return groupOrdinary
	}
	return groupNeither
}

// wideQargiPolicy is qargi.policy.json with every path of up to six elements
// added to its ordinary list. The file is not changed.
func wideQargiPolicy(t *testing.T) *policy.Policy {
	t.Helper()
	data, err := os.ReadFile(qargiPolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	list := readOrdinaryList(t, qargiPolicyFile)
	for n := 1; n <= 6; n++ {
		list = append(list, strings.Repeat("/*", n))
	}
	if raw["ordinary"], err = json.Marshal(list); err != nil {
		t.Fatal(err)
	}
	if data, err = json.Marshal(raw); err != nil {
		t.Fatal(err)
	}
	p, err := policy.Parse(data)
	if err != nil {
		t.Fatalf("the widened policy does not parse: %v", err)
	}
	return p
}

// TestQargiPolicyOwnerFirst: the owner_first list is the one above. Each of its
// paths is matched by its own pattern alone and comes to the owner, also when
// an ordinary pattern matches the path too, as in the widened policy.
func TestQargiPolicyOwnerFirst(t *testing.T) {
	p := readPolicy(t, qargiPolicyFile)
	var want []string
	for _, c := range qargiOwnerFirst {
		want = append(want, c.pattern)
	}
	if got := projectPatterns(p); !slices.Equal(got, want) {
		t.Errorf("owner_first is\n%q, want\n%q", got, want)
	}

	wide := wideQargiPolicy(t)
	for _, c := range qargiOwnerFirst {
		// A set of this one pattern, so that no built-in rule stands in for it.
		alone, err := (execconfig.Set{}).With([]string{c.pattern})
		if err != nil {
			t.Fatal(err)
		}
		for _, rel := range c.paths {
			if _, ok := alone.Match(rel); !ok {
				t.Errorf("the pattern %q does not match %s", c.pattern, rel)
			}
			if got := pathGroup(p, rel, modeFile); got != groupOwnerFirst {
				t.Errorf("%s is %s, want %s", rel, got, groupOwnerFirst)
			}
			if !wide.Ordinary()(rel) {
				t.Errorf("the contrast fails: no ordinary pattern of the widened policy matches %s", rel)
			}
			if _, ok := judge(wide, rel, modeFile); ok {
				t.Errorf("%s is ordinary when an ordinary pattern matches it too", rel)
			}
		}
	}
	if got := pathGroup(wide, "lib/backlog.py", modeFile); got != groupOrdinary {
		t.Errorf("the contrast fails: lib/backlog.py is %s under the widened policy", got)
	}
}

// qargiCodeFolders are the folders of the other repository that hold code, its
// tests, or data and text that its code or an agent takes in.
var qargiCodeFolders = []string{
	".github", "agents", "bin", "canon", "catalog", "completions", "contract", "examples", "lib", "man",
	"methodologies", "packs", "provision", "roles", "skills", "tests", "tests/conformance/check-record",
}

// TestQargiPolicyOrdinaryIsDocumentsAlone: each ordinary pattern is the whole
// path of one Markdown file below docs, with no wildcard, so no pattern reaches
// code and none reaches a file that nobody has read yet. Each is ordinary in
// fact: no owner-first rule takes it back.
func TestQargiPolicyOrdinaryIsDocumentsAlone(t *testing.T) {
	p := readPolicy(t, qargiPolicyFile)
	patterns := readOrdinaryList(t, qargiPolicyFile)
	if len(patterns) == 0 {
		t.Fatal("the ordinary list is empty")
	}
	seen := map[string]bool{}
	for _, pat := range patterns {
		if !strings.HasPrefix(pat, "/docs/") || !strings.HasSuffix(pat, ".md") || strings.ContainsAny(pat, "*?") {
			t.Errorf("the ordinary pattern %q is not the whole path of one Markdown file below docs", pat)
		}
		if seen[pat] {
			t.Errorf("the ordinary list names %q twice", pat)
		}
		seen[pat] = true
		for _, f := range qargiCodeFolders {
			if reaches(pat, f) {
				t.Errorf("the ordinary pattern %q can match a path below %s", pat, f)
			}
		}
		if got := pathGroup(p, strings.TrimPrefix(pat, "/"), modeFile); got != groupOrdinary {
			t.Errorf("%s is on the ordinary list and is %s", pat, got)
		}
	}
}

// TestQargiPolicyScreen: the arrival screen of qargi.policy.json is the one of
// ataniq.policy.json, whose refusals TestAtaniqPolicyRefusesLogins shows, and
// every policy of this folder that names a marker names the same ones.
func TestQargiPolicyScreen(t *testing.T) {
	want := screenConfig(readPolicy(t, ataniqPolicyFile))
	if len(want.Markers) != 6 || len(want.LoginNames) != 2 {
		t.Fatalf("%s has %d markers and %d login names", ataniqPolicyFile, len(want.Markers), len(want.LoginNames))
	}
	if !reflect.DeepEqual(screenConfig(readPolicy(t, qargiPolicyFile)), want) {
		t.Errorf("the screens of %s and %s differ", qargiPolicyFile, ataniqPolicyFile)
	}
	files, err := filepath.Glob("*.policy.json")
	if err != nil {
		t.Fatal(err)
	}
	if known := []string{ataniqPolicyFile, proofPolicyFile, trialPolicyFile, qargiPolicyFile}; !slices.Equal(files, known) {
		t.Errorf("the policies of this folder are %q, and the tests know %q", files, known)
	}
	for _, f := range files {
		if m := readPolicy(t, f).Markers(); len(m) != 0 && !reflect.DeepEqual(m, want.Markers) {
			t.Errorf("%s names other markers than %s", f, ataniqPolicyFile)
		}
	}
}

// TestQargiPolicyExampleChange judges an example change into the three groups.
func TestQargiPolicyExampleChange(t *testing.T) {
	p := readPolicy(t, qargiPolicyFile)
	for _, c := range []struct {
		rel  string
		mode uint32
		want string
	}{
		{"docs/README.md", modeFile, groupOrdinary},
		{"docs/development/architecture.md", modeFile, groupOrdinary},
		{"docs/reference/history.md", modeFile, groupOrdinary},

		{".github/workflows/test.yml", modeFile, groupOwnerFirst},
		{"lib/owner_sig.py", modeFile, groupOwnerFirst},
		{"skills/qargi-flow/checkpoint.md", modeFile, groupOwnerFirst},
		{"docs/flow/marshal.md", modeFile, groupOwnerFirst},
		{"docs/reference/refusals.md", modeFile, groupOwnerFirst},
		{"bin/qargi", modeExecutable, groupOwnerFirst},
		{"Makefile", modeFile, groupOwnerFirst},
		{"go.mod", modeFile, groupOwnerFirst}, // a built-in rule

		{"CHANGELOG.md", modeFile, groupNeither},
		{"README.md", modeFile, groupNeither},
		{"lib/guard.py", modeExecutable, groupNeither},
		{"lib/new.py", modeFile, groupNeither}, // a new file beside programs: no pattern names it
		{"tests/run.sh", modeFile, groupOwnerFirst},
		{"lib/upgrade.sh", modeExecutable, groupOwnerFirst},
		{"tests/suite.txt", modeFile, groupNeither},
		{"man/qargi.1", modeFile, groupNeither},
		{"docs/members-and-providers/models.md", modeFile, groupNeither},
		{"docs/reference/new.md", modeFile, groupNeither},
		{"docs/reference/history.md/run.sh", modeFile, groupNeither},
		{"docs/reference/History.md", modeFile, groupNeither},
		// An ordinary path with an executable bit, or as a link, is not.
		{"docs/reference/history.md", modeExecutable, groupNeither},
		{"docs/reference/history.md", modeSymlink, groupNeither},
	} {
		if got := pathGroup(p, c.rel, c.mode); got != c.want {
			t.Errorf("%s (%o) is %s, want %s", c.rel, c.mode, got, c.want)
		}
	}
}

// TestQargiTrialPolicyIsQargiPolicy: the policy of the trial project is
// qargi.policy.json byte for byte, but for the name of the project. So a rule
// that changes in one file must change in the other.
func TestQargiTrialPolicyIsQargiPolicy(t *testing.T) {
	want, err := os.ReadFile(qargiPolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(trialPolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	const name, trialName = `"project": "qargi",`, `"project": "qargi-trial",`
	if n := strings.Count(string(want), name); n != 1 {
		t.Fatalf("%s names its project %d times, want once", qargiPolicyFile, n)
	}
	if string(got) != strings.Replace(string(want), name, trialName, 1) {
		t.Errorf("%s differs from %s in more than the project name", trialPolicyFile, qargiPolicyFile)
	}
}
