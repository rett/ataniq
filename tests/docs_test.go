package tests

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// This covers simple inline and explicit reference links and ATX heading anchors
// outside triple-backtick fences; it does not implement all Markdown or GFM.
var inlineLink = regexp.MustCompile(`\[[^\]]+\]\(([^ )]+)\)`)
var referenceLink = regexp.MustCompile(`\[[^\]]+\]\[([^\]]+)\]`)
var referenceDef = regexp.MustCompile(`^\[([^\]]+)\]:\s*(\S+)`)
var heading = regexp.MustCompile(`^#{1,6}\s+(.+?)\s*#*\s*$`)

func linesOutsideFences(data string) []string {
	var lines []string
	fenced := false
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			lines = append(lines, line)
		}
	}
	return lines
}

func anchor(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

// readContained opens every document through the same root, including sources.
func readContained(root, path string) ([]byte, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer fs.Close()
	return fs.ReadFile(rel)
}

func checkTarget(root, source, target string) error {
	u, err := url.Parse(target)
	if err != nil {
		return err
	}
	if u.IsAbs() || u.Host != "" {
		return nil
	}
	if filepath.IsAbs(filepath.FromSlash(u.Path)) {
		return fmt.Errorf("%s: absolute local path %s", source, target)
	}
	path := source
	if u.Path != "" {
		path = filepath.Join(filepath.Dir(source), filepath.FromSlash(u.Path))
	}
	data, err := readContained(root, path)
	if err != nil {
		return fmt.Errorf("%s: %s: %w", source, target, err)
	}
	if u.Fragment == "" {
		return nil
	}
	seen := map[string]int{}
	for _, line := range linesOutsideFences(string(data)) {
		if m := heading.FindStringSubmatch(line); m != nil {
			id := anchor(m[1])
			count := seen[id]
			seen[id]++
			if count > 0 {
				id = fmt.Sprintf("%s-%d", id, count)
			}
			if id == u.Fragment {
				return nil
			}
		}
	}
	return fmt.Errorf("%s: missing anchor %s", source, target)
}

func checkDoc(root, path string) error {
	data, err := readContained(root, path)
	if err != nil {
		return err
	}
	lines := linesOutsideFences(string(data))
	refs := map[string]string{}
	for _, line := range lines {
		if m := referenceDef.FindStringSubmatch(line); m != nil {
			refs[strings.ToLower(m[1])] = m[2]
		}
	}
	for _, line := range lines {
		for _, m := range inlineLink.FindAllStringSubmatch(line, -1) {
			if err := checkTarget(root, path, m[1]); err != nil {
				return err
			}
		}
		for _, m := range referenceLink.FindAllStringSubmatch(line, -1) {
			target, ok := refs[strings.ToLower(m[1])]
			if !ok {
				return fmt.Errorf("%s: missing reference %s", path, m[1])
			}
			if err := checkTarget(root, path, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func TestRepositoryDocumentationLinks(t *testing.T) {
	for _, name := range []string{"README.md", "AGENTS.md", "CONTRIBUTING.md", "CHANGELOG.md"} {
		if err := checkDoc(root(t), filepath.Join(root(t), name)); err != nil {
			t.Error(err)
		}
	}
	err := filepath.WalkDir(filepath.Join(root(t), "docs"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && filepath.Ext(path) == ".md" {
			return checkDoc(root(t), path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Keep newlines so a link after a code example still has its source line.
func changelogProse(data string) string {
	lines := strings.Split(data, "\n")
	opener := regexp.MustCompile("^`{3,}|^~{3,}")
	var fence string
	for i, line := range lines {
		s := strings.TrimSpace(line)
		if fence == "" {
			fence = opener.FindString(s)
			if fence == "" || fence[0] == '`' && strings.Contains(s[len(fence):], "`") {
				fence = ""
				continue
			}
		} else if strings.HasPrefix(s, fence) && strings.Trim(s, fence[:1]) == "" {
			fence = ""
		}
		lines[i] = ""
	}

	// Code spans close on a run of exactly as many backticks as opened
	// them. An unmatched run is literal and must not hide later links.
	prose := []byte(strings.Join(lines, "\n"))
	runs := regexp.MustCompile("`+|\\n[ \\t]*\\n").FindAllIndex(prose, -1)
	for i := 0; i < len(runs); i++ {
		start := runs[i]
		if prose[start[0]] == '\n' {
			continue
		}
		for j := i + 1; j < len(runs); j++ {
			end := runs[j]
			if prose[end[0]] == '\n' {
				break
			}
			if end[1]-end[0] != start[1]-start[0] {
				continue
			}
			for k := start[0]; k < end[1]; k++ {
				if prose[k] != '\n' {
					prose[k] = ' '
				}
			}
			i = j
			break
		}
	}
	return string(prose)
}

func unsafeChangelogLinks(data string) []string {
	// Check inline destinations (including titled links) and reference
	// definitions, where the actual target of a reference link is written.
	link := regexp.MustCompile(`(?m)(?:\[[^\]]*\]\(\s*|^[ \t]*\[[^\]\n]+\]:\s*)(<[^>\n]*>|(?:[^\s()]|\([^()\s]*\))*)`)
	allowed := regexp.MustCompile(`^(https://|http://|mailto:|/|#)`)
	prose := changelogProse(data)
	var problems []string
	for _, m := range link.FindAllStringSubmatchIndex(prose, -1) {
		target := strings.Trim(prose[m[2]:m[3]], "<>")
		if !allowed.MatchString(target) {
			line := 1 + strings.Count(prose[:m[2]], "\n")
			problems = append(problems, fmt.Sprintf("%d: link target %q", line, target))
		}
	}
	return problems
}

func TestChangelogLinksAreSiteSafe(t *testing.T) {
	dir := root(t)
	files, err := filepath.Glob(filepath.Join(dir, "changelog.d", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range append(files, filepath.Join(dir, "CHANGELOG.md")) {
		if filepath.Base(path) == "README.md" {
			continue
		}
		data, err := readContained(dir, path)
		if err != nil {
			t.Fatal(err)
		}
		for _, problem := range unsafeChangelogLinks(string(data)) {
			t.Errorf("%s:%s must start with https://, http://, mailto:, / or #", path, problem)
		}
	}
}

func TestChangelogLinkExamples(t *testing.T) {
	doc := "[a](https://example.org) [b](http://example.org) [c](mailto:a@example.org) [d](/guide) [e](#top)\n" +
		"```md\n[example](local.md)\n```\n~~~\n[ref]: local.md\n~~~\n" +
		"``a ` [example](local.md)\ncontinued`` and `[x](local.md)` [real](doc.md#part \"title\")\n" +
		"[bad]: ftp://example.org\n"
	want := `9: link target "doc.md#part", 10: link target "ftp://example.org"`
	if got := strings.Join(unsafeChangelogLinks(doc), ", "); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestHandoffWording(t *testing.T) {
	for _, doc := range []struct{ path, heading string }{
		{"design/roles-and-authority.md", "## Handoff"},
		{"runbooks.md", "## 5."},
	} {
		t.Run(doc.path, func(t *testing.T) {
			page := readFile(t, filepath.Join(root(t), "docs", doc.path))
			_, section, ok := strings.Cut(page, "\n"+doc.heading)
			if !ok {
				t.Fatalf("missing %s", doc.heading)
			}
			section, _, _ = strings.Cut(section, "\n## ")
			words := strings.Join(strings.Fields(strings.ToLower(section)), " ")
			fence := strings.Index(words, "fence the old holder")
			commit := strings.Index(words, "commit by transfer id")
			if fence < 0 || commit < 0 || fence >= commit {
				t.Error("describe fencing the old holder before committing by transfer ID")
			}
			if !strings.Contains(words, "rollback is a new higher-generation transfer") {
				t.Error("missing rollback generation rule")
			}
			for _, stale := range []string{"outgoing holder keeps the role", "old side gives up the lease"} {
				if strings.Contains(words, stale) {
					t.Errorf("obsolete handoff rule %q", stale)
				}
			}
		})
	}
}

func TestDocumentationLinkFixtures(t *testing.T) {
	outer := t.TempDir()
	dir := filepath.Join(outer, "root")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("target.md", "# A heading\n# A heading\n")
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outer, "outside.md"), []byte("# Outside\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outer, "outside.md"), filepath.Join(dir, "escape.md")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, content string
		pass          bool
	}{
		{"valid", "[x](target.md#a-heading-1)\n[y][ref]\n[ref]: target.md#a-heading\n", true},
		{"missing path", "[x](missing.md)\n", false},
		{"missing anchor", "[x](target.md#missing)\n", false},
		{"missing reference", "[x][unknown]\n", false},
		{"bad reference target", "[x][ref]\n[ref]: missing.md\n", false},
		{"parent within root", "[x](../target.md#a-heading)\n", true},
		{"traversal outside root", "[x](../../outside.md)\n", false},
		{"encoded escape", "[x](%2e%2e/%2e%2e/outside.md)\n", false},
		{"absolute path", "[x](" + filepath.ToSlash(filepath.Join(outer, "outside.md")) + ")\n", false},
		{"symlink escape", "[x](../escape.md)\n", false},
		{"external offline", "[x](https://example.invalid/path)\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write("nested/source.md", tc.content)
			// Existing fixtures use root-relative targets from a root-level source.
			source := filepath.Join(dir, "nested/source.md")
			if tc.name == "valid" || tc.name == "missing path" || tc.name == "missing anchor" || tc.name == "missing reference" || tc.name == "bad reference target" {
				write("source.md", tc.content)
				source = filepath.Join(dir, "source.md")
			}
			err := checkDoc(dir, source)
			if (err == nil) != tc.pass {
				t.Fatalf("error: %v", err)
			}
		})
	}
}

func TestDocumentationSourceContainment(t *testing.T) {
	outer := t.TempDir()
	root := filepath.Join(outer, "root")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outer, "outside.md")
	if err := os.WriteFile(outside, []byte("No links here.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "escape.md")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{link, filepath.Join(root, "..", "outside.md")} {
		if err := checkDoc(root, source); err == nil {
			t.Errorf("accepted source outside root: %s", source)
		}
	}
}

func TestProjectHomeOperatorSteps(t *testing.T) {
	for _, example := range []struct{ guide, state, project string }{
		{"scratch-leads.md", "STATE", "scratch-KEY"},
		{"canary-slice.md", "STATE", "PROJECT"},
		{"runbooks.md", "<state root>", "scratch-<key>"},
		{"lead-daemon.md", "DIR", "PROJECT"},
		{"federation.md", "DIR", "PROJECT"},
	} {
		data, err := os.ReadFile(filepath.Join(root(t), "docs", example.guide))
		if err != nil {
			t.Fatal(err)
		}
		init := "ataniqd init --state-dir " + example.state
		enroll := "ataniqd project-home --state-dir " + example.state + " --home self " + example.project
		_, after, ok := strings.Cut(string(data), init)
		if !ok || !strings.Contains(after, enroll) {
			t.Errorf("%s must show %q followed by %q", example.guide, init, enroll)
		}
	}
}

func TestManagedLeadIdentityGuides(t *testing.T) {
	for _, name := range []string{"lead-sandbox.md", "federation.md"} {
		data, err := os.ReadFile(filepath.Join(root(t), "docs", name))
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(data)), " ")
		for _, term := range []string{"`ATANIQ_AUTHORITY_TAG`", "`QARGI_LEAD`", "refuses daemon startup"} {
			if !strings.Contains(text, term) {
				t.Errorf("%s omits %s from the managed identity contract", name, term)
			}
		}
	}
}

func TestDeskGuideStartRefusals(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), "docs", "desk-control.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"`start-not-built`", "`desk-locked`"} {
		if !strings.Contains(string(data), reason) {
			t.Errorf("desk guide omits %s", reason)
		}
	}
}

func TestFederationStateRootFileTable(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join(root(t), "docs", "federation.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"instance.key", "store.incarnation", "registry/registry.jsonl", "registry/registry.jsonl.v1", "daemon.lock"} {
		if !strings.Contains(string(doc), "\n| `"+name+"` |") {
			t.Errorf("state root file table is missing %s", name)
		}
	}
}
