package pushrequest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/mailboxwire"
	"ataniq/internal/intake/policy"
)

// policyText is an intake policy with these owner_first patterns.
func policyText(project, role string, ownerFirst ...string) string {
	list, _ := json.Marshal(append([]string{}, ownerFirst...))
	return `{"version":1,"project":"` + project + `","role":"` + role + `","template_sha256":"` + strings.Repeat("ab", 32) + `",
"fetch":{"max_source":1,"max_staged":1,"max_mirror":1,"timeout_seconds":1},
"screen":{"max_commits":1,"max_blob_bytes":1,"login_names":[],"markers_hex":[]},
"ordinary":[],"owner_first":` + string(list) + `,"targets":["accepted/*"],
"small":{"max_commits":1,"max_paths":1,"max_patch_bytes":1,"max_file_bytes":1},
"gates":[{"name":"test","command":"true"}]}`
}

// thePatterns are the owner_first patterns of the bench.
var thePatterns = []string{"scripts/publish.sh", "/bin/", "/install.sh", "Makefile", "*.mk", "/docs/guide.md", "/skills/"}

// policyOfTest reads a policy that is not a file of root.
func policyOfTest(path string) (*policy.Policy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return policy.Parse(data)
}

// TestJudgedPatterns: judged_paths takes the patterns of the policy and matches
// as the policy does.
func TestJudgedPatterns(t *testing.T) {
	flow := ".github/workflows/ci.yml"
	before := map[string]string{"bin/tool": "tool\n", "install.sh": "install\n", "sub/Makefile": "all:\n", "docs/guide.md": "guide\n"}
	for name, tc := range map[string]struct {
		judged   []string
		files    map[string]string
		rejected []string
	}{
		"a file of a folder":            {[]string{"/bin/"}, map[string]string{"bin/tool": "other\n"}, []string{"bin/tool"}},
		"a new file of a folder":        {[]string{"/bin/"}, map[string]string{"bin/deep/new": "x\n"}, []string{"bin/deep/new"}},
		"a file of a folder is gone":    {[]string{"/bin/"}, map[string]string{"bin/tool": ""}, []string{"bin/tool"}},
		"the folder of another place":   {[]string{"/bin/"}, map[string]string{"sub/bin/tool": "x\n"}, nil},
		"a file at the root":            {[]string{"/install.sh"}, map[string]string{"install.sh": "other\n", "sub/install.sh": "x\n"}, []string{"install.sh"}},
		"the file at the root is gone":  {[]string{"/install.sh"}, map[string]string{"install.sh": ""}, []string{"install.sh"}},
		"a name anywhere":               {[]string{"Makefile"}, map[string]string{"sub/Makefile": "x\n", "Makefile": "x\n"}, []string{"Makefile", "sub/Makefile"}},
		"a name in other letters":       {[]string{"Makefile"}, map[string]string{"makefile": "x\n"}, []string{"makefile"}},
		"an ending":                     {[]string{"*.mk"}, map[string]string{"a/b.mk": "x\n", "a/b.mkx": "x\n"}, []string{"a/b.mk"}},
		"a file where the folder was":   {[]string{"/bin/"}, map[string]string{"bin/tool": "", "bin": "x\n"}, []string{"bin", "bin/tool"}},
		"a workflow without a list":     {nil, map[string]string{flow: "weak\n"}, []string{flow}},
		"a new workflow beside a list":  {[]string{"/bin/"}, map[string]string{".github/workflows/x.yml": "x\n"}, []string{".github/workflows/x.yml"}},
		"owner-first and not judged":    {[]string{"/bin/"}, map[string]string{"install.sh": "other\n", "docs/guide.md": "other\n"}, nil},
		"every file that is not judged": {nil, map[string]string{"bin/tool": "x\n", "Makefile": "x\n", "scripts/publish.sh": "x\n"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.s.JudgedPaths = tc.judged
			l.develop = l.commit(l.develop, before, "more files")
			l.github(developBranch, l.develop)
			l.feature("one", tc.files)
			l.want(l.check(), Ready)
			out := l.push()
			if tc.rejected == nil {
				l.want(out, Pushed, RunStarted)
				return
			}
			if o := l.refused(out, OwnerFirst, "content"); !slices.Equal(o.Paths, tc.rejected) {
				t.Errorf("paths %q, want %q", o.Paths, tc.rejected)
			}
			l.untouched()
		})
	}

	t.Run("an accepted content of a pattern", func(t *testing.T) {
		l := newLab(t)
		l.s.JudgedPaths = []string{"/bin/"}
		l.feature("one", map[string]string{"bin/tool": "new\n"})
		l.refused(l.push(), OwnerFirst, "content")
		l.write("acceptance.json", `{"accepted":[{"path":"bin/tool","blob":"`+l.blob("new\n")+`","date":"2026-01-02"}]}`, 0o600)
		l.want(l.push(), Pushed, RunStarted)
	})
}

// TestPolicyOfTheProject: without the right policy no start that judges paths
// goes on, and GitHub is not asked. What only reads or asks about runs works.
func TestPolicyOfTheProject(t *testing.T) {
	l := newLab(t)
	l.s.JudgedPaths = []string{"/bin/", "Makefile"}
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	for name, tc := range map[string]struct {
		spoil func()
		want  string
	}{
		"it is missing":       {func() { l.must(os.Remove(l.s.Policy)) }, "no such file"},
		"it is no policy":     {func() { l.write("policy.json", "{}", 0o600) }, "policy"},
		"another project":     {func() { l.write("policy.json", policyText("other", "lead", thePatterns...), 0o600) }, "another project or role"},
		"another role":        {func() { l.write("policy.json", policyText("demo", "other", thePatterns...), 0o600) }, "another project or role"},
		"a pattern is gone":   {func() { l.write("policy.json", policyText("demo", "lead", "/bin/"), 0o600) }, `"Makefile"`},
		"no pattern at all":   {func() { l.write("policy.json", policyText("demo", "lead"), 0o600) }, `"/bin/"`},
		"a pattern like it":   {func() { l.write("policy.json", policyText("demo", "lead", "bin/", "Makefile"), 0o600) }, `"/bin/"`},
		"one without a slash": {func() { l.write("policy.json", policyText("demo", "lead", "/bin", "Makefile"), 0o600) }, `"/bin/"`},
		"one in other letters": {func() { l.write("policy.json", policyText("demo", "lead", "/bin/", "makefile"), 0o600) },
			`"Makefile"`},
		"one that covers it": {func() { l.write("policy.json", policyText("demo", "lead", "/*/", "Makefile"), 0o600) }, `"/bin/"`},
	} {
		tc.spoil()
		for _, f := range []func(*Program) error{
			func(p *Program) error { return p.Push(context.Background(), "") },
			func(p *Program) error { return p.Check(context.Background()) },
		} {
			out, err, _ := l.run(f)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: %v, want an error with %s", name, err, tc.want)
			}
			l.want(out, Stopped)
		}
		l.do(func(p *Program) error { return p.Status("") })
		l.refused(l.verdict(""), NoRun, "nothing-noted")
	}
	l.untouched()
	if len(l.gh.asked) != 0 || l.read(l.s.Journal+"/"+journalName) != "" {
		t.Errorf("GitHub was asked: %q, or the journal written", l.gh.asked)
	}
	// Makefile is built into every policy. The settings must still name one that
	// the policy file holds itself.
	l.write("policy.json", policyText("demo", "lead", "/bin/", "Makefile"), 0o600)
	l.want(l.push(), Pushed, RunStarted)
	if l.farHead(r.Branch) != r.New {
		t.Error("nothing was pushed")
	}
}

// TestPolicyOfRoot: the program itself reads the policy with the loader of the
// policy, which refuses a file that is not one of root.
func TestPolicyOfRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the files of this test are files of root")
	}
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	for _, f := range []func(*Program) error{
		func(p *Program) error { p.LoadPolicy = nil; return p.Push(context.Background(), "") },
		func(p *Program) error { p.LoadPolicy = nil; return p.Check(context.Background()) },
	} {
		out, err, _ := l.run(f)
		if err == nil || !strings.Contains(err.Error(), "owned by uid") {
			t.Errorf("error %v", err)
		}
		l.want(out, Stopped)
	}
	l.untouched()
}

// TestForReview: check and push name the other owner-first files that differ
// from develop. They refuse nothing, and no result has them.
func TestForReview(t *testing.T) {
	l := withResults(t)
	files := map[string]string{"docs/guide.md": "x\n", "skills/one/text.md": "x\n", "a.txt": "b\n", "CLAUDE" + ".md": "x\n"}
	r := l.feature("one", files)
	want := []string{"CLAUDE" + ".md", "docs/guide.md", "skills/one/text.md"}
	see := func(o Outcome, develop string) {
		t.Helper()
		if f := o.ForReview; f == nil || f.Develop != develop || f.Count != len(want) || f.Cut || !slices.Equal(f.Paths, want) {
			t.Errorf("for the review: %+v", o.ForReview)
		}
	}
	out := l.check()
	l.want(out, Ready)
	see(out[0], l.develop)
	out = l.push()
	l.want(out, Pushed, RunStarted)
	see(out[0], l.develop)
	if out[1].ForReview != nil {
		t.Error("they are told twice")
	}
	l.gh.end("success")

	// The reviewer needs them before there is a record.
	m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: r.New, Feature: r.Branch, New: l.merge(l.develop, r.New)}
	l.collect(DevelopNextBranch, m.New)
	l.request(m)
	see(l.refused(l.check(), ReviewOpen, "no-record"), l.develop)
	see(l.refused(l.push(), ReviewOpen, "no-record"), l.develop)
	l.must(l.resultsErr)
	for name, body := range l.files() {
		if l.result(name); strings.Contains(body, "guide") || strings.Contains(body, "review") && !strings.Contains(body, string(mailboxwire.WordReviewOpen)) {
			t.Errorf("a result has the files: %s", body)
		}
	}
	if strings.Contains(l.read(l.s.Journal+"/"+journalName), "guide") {
		t.Error("the journal has the files")
	}

	// A judged file is not among them, and a file that is gone is.
	l = newLab(t)
	l.develop = l.commit(l.develop, map[string]string{"docs/guide.md": "guide\n"}, "a guide")
	l.github(developBranch, l.develop)
	l.gitIn(l.src, "push", "--quiet", l.s.Mirror, l.develop+":refs/heads/develop")
	l.feature("one", map[string]string{"scripts/publish.sh": "x\n", "docs/guide.md": ""})
	want = []string{"docs/guide.md"}
	see(l.check()[0], l.develop)
	see(l.refused(l.push(), OwnerFirst, "content"), l.develop)

	// Many and long names are cut, and the outcome says so.
	l = newLab(t)
	l.feature("none", map[string]string{"x": "x\n"})
	if f := l.check()[0].ForReview; f == nil || f.Count != 0 || f.Cut {
		t.Errorf("no such file: %+v", f)
	}
	long := "skills/" + strings.Repeat("c", 113)
	l.feature("whole", map[string]string{long: "x\n"})
	if f := l.check()[0].ForReview; f.Cut || f.Paths[0] != long {
		t.Errorf("a name that just fits: %+v", f)
	}
	l.feature("long", map[string]string{long + "c": "x\n"})
	if f := l.check()[0].ForReview; !f.Cut || f.Count != 1 || f.Paths[0] != long {
		t.Errorf("a long name: %+v", f)
	}
	many := map[string]string{"skills/ do this": "x\n"}
	for i := range 30 {
		many[fmt.Sprintf("skills/x%02d", i)] = "x\n"
	}
	l.feature("many", many)
	f := l.push()[0].ForReview
	if !f.Cut || f.Count != 31 || len(f.Paths) != maxShownPaths || f.Paths[0] != `skills/\x20do\x20this` {
		t.Errorf("many names: %+v", f)
	}

	// A mirror that has no develop gives check nothing to compare with.
	l.gitIn(l.s.Mirror, "update-ref", "-d", "refs/heads/develop")
	l.feature("two", map[string]string{"docs/guide.md": "x\n"})
	if out := l.check(); out[0].Word != Ready || out[0].ForReview != nil {
		t.Errorf("without a develop: %+v", out)
	}
}
