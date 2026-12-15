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
	"unicode/utf8"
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

// Match the site's Markdown subset for changelog links. Strip repeated quote
// and list markers as in site_md.py's _LINE_PREFIX before looking for fences.
var changelogPrefix = regexp.MustCompile(`^(?:[> \t]|(?:[-*+]|\p{Nd}+[.)])[ \t]+)*`)
var changelogCell = regexp.MustCompile(`(?:\\.|[^|\\])+`)
var fenceLanguage = regexp.MustCompile(`^[a-z0-9+_-]{1,20}$`)
var siteURL = regexp.MustCompile(`^(https://|http://|mailto:|/|#)`)

func checkChangelogURL(target string) error {
	switch {
	case target == "":
		return fmt.Errorf("link target %q is empty", target)
	case strings.ContainsFunc(target, func(r rune) bool {
		return unicode.IsSpace(r) || r < 0x20 || r == 0x7f || strings.ContainsRune("<>\"'`\\()\u200e\u200f", r) ||
			r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	}):
		return fmt.Errorf("link target %q contains a forbidden character (no spaces, quotes, parentheses, controls or direction marks)", target)
	case strings.HasPrefix(target, "//"):
		return fmt.Errorf("link target %q is protocol-relative. Use https://", target)
	case !siteURL.MatchString(target):
		return fmt.Errorf("link target %q must start with https://, http://, mailto:, / or #", target)
	}
	return nil
}

// Spans and link labels may wrap within a paragraph. Keep their opening
// lines so that a failure points to the start of the offending construct.
type changelogInline struct {
	problems        []string
	ticks, spanLine int
	linkLine        int
	hasText         bool
}

func (c *changelogInline) problem(line int, message string) {
	c.problems = append(c.problems, fmt.Sprintf("%d: %s", line, message))
}

func (c *changelogInline) endBlock() {
	if c.ticks != 0 {
		c.problem(c.spanLine, "unclosed code span")
		c.ticks = 0
	}
	if c.linkLine != 0 {
		c.problem(c.linkLine, "unclosed [ (use [text](url) or escape the bracket)")
		c.linkLine = 0
	}
}

// The first ) ends the target. Check it verbatim, without processing
// escapes or interpreting any of its characters as inline markup.
func (c *changelogInline) finishLink(s string, line int) string {
	start := c.linkLine
	c.linkLine = 0
	if start == 0 {
		c.problem(line, "stray ] (write \\] for a literal bracket)")
		return s
	}
	if !strings.HasPrefix(s, "(") {
		c.problem(start, "expected [text](url). Reference links and definitions are not supported")
		return s
	}
	target, rest, ok := strings.Cut(s[1:], ")")
	if !ok {
		c.problem(start, "unclosed link target")
		return ""
	}
	if err := checkChangelogURL(target); err != nil {
		c.problem(start, err.Error())
	} else if !c.hasText {
		c.problem(start, "a link needs text")
	}
	return rest
}

func (c *changelogInline) scan(s string, line int) {
	const punctuation = "\\`*_{}[]()#+-.!|<>~&\"'/:,;=?@$%^"
	for len(s) > 0 {
		if s[0] == '`' {
			rest := strings.TrimLeft(s, "`")
			run := len(s) - len(rest)
			switch {
			case c.ticks == 0:
				c.ticks, c.spanLine = run, line
			case c.ticks == run:
				c.ticks = 0
			default:
				c.hasText = true
			}
			s = rest
			continue
		}
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if r == ']' && c.ticks == 0 {
			s = c.finishLink(s, line)
			continue
		}
		if c.linkLine != 0 && !unicode.IsSpace(r) {
			c.hasText = true
		}
		if c.ticks != 0 {
			continue
		}
		switch r {
		case '\\':
			if len(s) == 0 || !strings.ContainsRune(punctuation, rune(s[0])) {
				c.problem(line, "a backslash escapes punctuation only")
			} else {
				s = s[1:]
			}
		case '<':
			next, _ := utf8.DecodeRuneInString(s)
			if unicode.IsLetter(next) || strings.ContainsRune("/!?", next) {
				c.problem(line, "raw HTML and autolinks are not supported")
			}
		case '!':
			if strings.HasPrefix(s, "[") {
				c.problem(line, "images are not supported")
			}
		case '[':
			if c.linkLine != 0 {
				c.problem(line, "a link cannot contain a link")
				c.linkLine = 0
				return
			}
			if strings.HasPrefix(s, "^") {
				c.problem(line, "footnotes are not supported")
				return
			}
			c.linkLine, c.hasText = line, false
		}
	}
}

func unsafeChangelogLinks(data string) []string {
	var c changelogInline
	var fenceLine, quoteDepth int
	for i, line := range strings.Split(data, "\n") {
		n := i + 1
		prefix := changelogPrefix.FindString(line)
		s := strings.TrimRightFunc(line[len(prefix):], unicode.IsSpace)
		if fenceLine != 0 {
			if s == "```" {
				fenceLine = 0
			} else if strings.HasPrefix(s, "```") {
				c.problem(n, "fence inside a fence")
			}
			continue
		}
		depth := strings.Count(prefix, ">")
		if depth != quoteDepth || strings.ContainsAny(prefix, "-*+.)") {
			c.endBlock()
		}
		quoteDepth = depth
		switch {
		case s == "":
			c.endBlock()
		case strings.HasPrefix(s, "~~~"):
			c.endBlock()
			c.problem(n, "~~~ fences are not supported; use ```")
		case strings.HasPrefix(s, "```"):
			c.endBlock()
			if !fenceLanguage.MatchString(strings.TrimSpace(s[3:])) {
				c.problem(n, "a fence needs a lower-case language such as text")
			}
			fenceLine = n
		case strings.HasPrefix(s, "#"):
			c.endBlock()
			c.scan(s, n)
			c.endBlock()
		case strings.HasPrefix(s, "|"):
			// The generator splits cells before scanning inline code.
			c.endBlock()
			for _, cell := range changelogCell.FindAllString(s, -1) {
				c.scan(strings.ReplaceAll(cell, `\|`, "|"), n)
				c.endBlock()
			}
		default:
			c.scan(s, n)
		}
	}
	c.endBlock()
	if fenceLine != 0 {
		c.problem(fenceLine, "unclosed fence")
	}
	return c.problems
}

func TestChangelogLinksAreSiteSafe(t *testing.T) {
	// The fold's section headings are release metadata. Match only whole
	// headings in CHANGELOG.md and keep their newlines for diagnostics.
	releaseHeading := regexp.MustCompile(`(?m)^## (?:\[Unreleased\]|\[\d+\.\d+\.\d+\] - \d{4}-\d{2}-\d{2})$`)
	dir := root(t)
	files, err := filepath.Glob(filepath.Join(dir, "changelog.d", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	changelog := filepath.Join(dir, "CHANGELOG.md")
	for _, path := range append(files, changelog) {
		if filepath.Base(path) == "README.md" {
			continue
		}
		data, err := readContained(dir, path)
		if err != nil {
			t.Fatal(err)
		}
		if path == changelog {
			data = releaseHeading.ReplaceAll(data, nil)
		}
		for _, problem := range unsafeChangelogLinks(string(data)) {
			t.Errorf("%s:%s", path, problem)
		}
	}
}

func TestChangelogLinkExamples(t *testing.T) {
	for _, tc := range []struct{ name, doc, want string }{
		{"allowed", "[a](https://example.org) [b](http://example.org) [c](mailto:a@example.org) [d](/guide) [e](#top)", ""},
		{"list tilde fence", "- ~~~\n  example\n  ~~~\n- [x](docs/x.md)",
			"1: ~~~ fences are not supported; use ```\n3: ~~~ fences are not supported; use ```\n" + `4: link target "docs/x.md"`},
		{"quoted list fence", "> 1. - ```md\n>      [x](local.md)\n>      ```\n", ""},
		{"after fence", "```md\n[x](local.md)\n```\n[x](docs/x.md)", `4: link target "docs/x.md"`},
		{"unclosed fence", "```md\n[x](local.md)", "1: unclosed fence"},
		{"missing fence language", "```\n[x](local.md)\n```", "1: a fence needs"},
		{"code span", "`[x](docs/x.md)`", ""},
		{"wrapped span", "``a ` [example](local.md)\ncontinued`` and `[x](local.md)` [real](doc.md#part \"title\")", `2: link target "doc.md#part \"title\""`},
		{"unclosed span", "intro\n``[example](local.md)`", "2: unclosed code span"},
		{"separate items", "- `one\n- [x](local.md)`", "1: unclosed code span"},
		{"separate cells", "| `one | [x](local.md)` |\n| --- | --- |", "1: unclosed code span"},
		{"escaped pipe", "| `one \\| [x](local.md)` |\n| --- |", ""},
		{"escaped backtick", "\\` [x](docs/x.md) `code`", `1: link target "docs/x.md"`},
		{"escaped punctuation", "\\` \\[literal\\] \\<tag> [a\\] `]`](/guide)", ""},
		{"nested label", "[dev [v2]](docs/x.md)", "1: a link cannot contain a link"},
		{"brackets in prose", "See [Unreleased]", "1: expected [text](url)"},
		{"unclosed label", "See [guide", "1: unclosed ["},
		{"reference", "[guide][ref]\n\n[ref]: docs/x.md \"Guide\"", "1: expected [text](url)"},
		{"definition", "[ref]: https://example.org \"Guide\"", "1: expected [text](url)"},
		{"autolink", "<ftp://example.org/guide>", "1: raw HTML and autolinks"},
		{"html", "See <b>guide</b>", "1: raw HTML and autolinks"},
		{"unicode tag", "See <é>", "1: raw HTML and autolinks"},
		{"comment", "<!-- note -->", "1: raw HTML and autolinks"},
		{"image", "![logo](/logo.png)", "1: images"},
		{"footnote", "[^note]", "1: footnotes"},
		{"empty label", "[ ](/guide)", "1: a link needs text"},
		{"unclosed target", "[x](/guide", "1: unclosed link target"},
		{"wrapped label", "[see\nguide](docs/x.md)", `1: link target "docs/x.md"`},
		{"protocol relative", "[x](//example.org)", `1: link target "//example.org"`},
		{"unsupported scheme", "[x](ftp://example.org)", `1: link target "ftp://example.org"`},
		{"empty", "[x]()", `1: link target ""`},
		{"space", "[x](/a b)", "1: link target"},
		{"angle brackets", "[x](<https://example.org>)", "1: link target"},
		{"backslash", `[x](/a\b)`, "1: link target"},
		{"quote", "[x](/a'b)", "1: link target"},
		{"parenthesis", "[x](/a(b))", "1: link target"},
		{"control", "[x](/a\x7f)", "1: link target"},
		{"direction", "[x](/a\u2066)", "1: link target"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(unsafeChangelogLinks(tc.doc), "\n")
			if tc.want == "" && got != "" || !strings.HasPrefix(got, tc.want) {
				t.Errorf("got %q, want prefix %q", got, tc.want)
			}
		})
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
