package main

import (
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite testdata/usage.golden")

// goldenUsage is the usage of the command and of every subcommand, in one
// text.
func goldenUsage() string {
	var names []string
	for n := range subUsage {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString("=== ataniq-intake help\n")
	b.WriteString(usageText)
	for _, n := range names {
		b.WriteString("\n=== ataniq-intake help " + n + "\n")
		b.WriteString(subUsage[n])
	}
	return b.String()
}

func TestGoldenUsage(t *testing.T) {
	path := filepath.Join("testdata", "usage.golden")
	got := goldenUsage()
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Fatalf("the usage differs from %s; run the test with -update to rewrite it and read the diff", path)
	}
}

func TestEverySubcommandHasUsage(t *testing.T) {
	for name := range commands {
		if subUsage[name] == "" {
			t.Errorf("no usage for %s", name)
		}
	}
	for name := range subUsage {
		if commands[name] == nil {
			t.Errorf("usage for %s, which is no subcommand", name)
		}
		if !strings.Contains(usageText, "  "+name) {
			t.Errorf("the usage does not list %s", name)
		}
	}
}

// TestUsageMentionsWhatTheOwnerMustKnow keeps the sentences that the task
// requires from being edited out.
func TestUsageMentionsWhatTheOwnerMustKnow(t *testing.T) {
	for _, want := range []string{
		"the same list must be given to review and to integrate",
		"working checkout is never touched",
		"Without a usable template it refuses",
	} {
		if !strings.Contains(strings.Join(strings.Fields(usageText), " "), want) {
			t.Errorf("the usage lacks %q", want)
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(subUsage["verify"]), " "), "as /bin/sh -c COMMAND inside the verification sandbox, in the scratch clone") {
		t.Error("the verify usage does not say where COMMAND runs")
	}
	if !strings.Contains(strings.Join(strings.Fields(subUsage["review"]), " "), "the digest covers the paths that the rules flag") {
		t.Error("the review usage does not say that the digest covers the paths that the path rules flag")
	}
}

func TestHelpForms(t *testing.T) {
	w := newWorld(t)
	for _, args := range [][]string{nil, {"help"}, {"-h"}, {"--help"}} {
		code, out, errb := w.run(args...)
		if code != exitOK || out != usageText || errb != "" {
			t.Errorf("%v: exit %d, stderr %q", args, code, errb)
		}
	}
	for name, u := range subUsage {
		for _, args := range [][]string{{"help", name}, {name, "-h"}, {name, "--help"}} {
			code, out, errb := w.run(args...)
			if code != exitOK || out != u || errb != "" {
				t.Errorf("%v: exit %d, stderr %q", args, code, errb)
			}
		}
	}
	code, out, _ := w.run("help", "nosuch")
	if code != exitUsage || out != "" {
		t.Errorf("help nosuch: %d %q", code, out)
	}
	if len(w.loads) != 0 {
		t.Error("help loaded a template")
	}
}

func TestUsageErrors(t *testing.T) {
	w := newWorld(t)
	w.initMirror()
	w.lead(testRole)
	s, p := w.state, testProject
	cases := map[string][]string{
		"unknown subcommand":               {"frobnicate"},
		"subcommand with escape":           {"\x1b[2Jfetch"},
		"unknown flag":                     {"init", "--state", s, "--project", p, "--nope"},
		"positional argument":              {"init", "--state", s, "--project", p, "extra"},
		"no state":                         {"init", "--project", p},
		"no project":                       {"init", "--state", s},
		"relative state":                   {"init", "--state", "rel/state", "--project", p},
		"unclean state":                    {"init", "--state", s + "/../" + filepath.Base(s), "--project", p},
		"state is missing":                 {"init", "--state", s + "/none", "--project", p},
		"state is a file":                  {"init", "--state", filepath.Join(w.other, "sandbox.json"), "--project", p},
		"bad project":                      {"init", "--state", s, "--project", "Bad_Name"},
		"flag without value":               {"init", "--state"},
		"fetch without role":               {"fetch", "--state", s, "--project", p, "--sandbox", "x"},
		"fetch bad role":                   {"fetch", "--state", s, "--project", p, "--role", "../x", "--sandbox", "x"},
		"fetch bad timeout":                {"fetch", "--state", s, "--project", p, "--role", testRole, "--sandbox", "x", "--timeout", "soon"},
		"fetch zero timeout":               {"fetch", "--state", s, "--project", p, "--role", testRole, "--sandbox", "x", "--timeout", "0s"},
		"fetch negative size":              {"fetch", "--state", s, "--project", p, "--role", testRole, "--sandbox", "x", "--max-staged", "-1"},
		"fetch zero size":                  {"fetch", "--state", s, "--project", p, "--role", testRole, "--sandbox", "x", "--max-mirror", "0"},
		"review without branch":            {"review", "--state", s, "--project", p, "--role", testRole, "--target", "main"},
		"review without target":            {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main"},
		"review bad escape":                {"review", "--state", s, "--project", p, "--role", testRole, "--branch", `a\q`, "--target", "main"},
		"review bad branch":                {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "-x", "--target", "main"},
		"review bad rule":                  {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--path-rule", "[x]"},
		"verify without gate":              {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"review empty policy":              {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--policy", ""},
		"review policy and rule":           {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--policy", "x", "--path-rule", "a"},
		"verify empty policy":              {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--policy", "", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify policy and gate":           {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--policy", "x", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify short tip":                 {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work, "--tip", "abc123"},
		"verify empty tip":                 {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work, "--tip", ""},
		"verify gate no equals":            {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "true", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify gate bad name":             {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "Bad=true", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify gate empty":                {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify gate newline":              {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=x\ny", "--sandbox", "x", "--records", w.records, "--work", w.work},
		"verify without records":           {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--work", w.work},
		"verify without work":              {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--records", w.records},
		"integrate without tip":            {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records},
		"integrate short tip":              {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", "abc123", "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records},
		"integrate no digest":              {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--accept-change", "--records", w.records},
		"integrate bad digest":             {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("A", 64), "--accept-change", "--records", w.records},
		"integrate no records":             {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change"},
		"integrate bad path":               {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--accept-path", `a\q`, "--records", w.records},
		"integrate short path digest":      {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--accept-path-sha256", strings.Repeat("a", 63), "--records", w.records},
		"integrate upper-case path digest": {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--accept-path-sha256", strings.Repeat("A", 64), "--records", w.records},
		"integrate empty policy":           {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--policy", "", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records},
		"ordinary, no policy":              {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--ordinary", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records},
		"classify, no policy":              {"classify"},
		"classify empty policy":            {"classify", "--policy", ""},
		"classify policy twice":            {"classify", "--policy", "x", "--policy", "x"},
		"classify records twice":           {"classify", "--policy", "x", "--records", w.records, "--records", w.records},
		"classify with state":              {"classify", "--policy", "x", "--state", s},
		"classify with project":            {"classify", "--policy", "x", "--project", p},
		"classify a word":                  {"classify", "--policy", "x", "extra"},
		"classify empty records":           {"classify", "--policy", "x", "--records", ""},
		"classify rel. records":            {"classify", "--policy", "x", "--records", "records"},
		"branches bad role":                {"branches", "--state", s, "--project", p, "--role", "Bad"},
		"branches no owner":                {"branches", "--state", s, "--project", p, "--state-owner", ""},
		"review owner by name":             {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--state-owner", "owner"},
		"verify owner negative":            {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work, "--state-owner", "-1"},
		"init with an owner":               {"init", "--state", s, "--project", "second", "--state-owner", "0"},
		"init readers, bare":               {"init", "--state", s, "--project", "second", "--readers"},
		"review records owner":             {"review", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--records-owner", "0"},
		"verify records owner":             {"verify", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--gate", "a=true", "--sandbox", "x", "--records", w.records, "--work", w.work, "--records-owner", "0"},
		"checks without owner":             {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records, "--verifications", w.other},
		"owner without checks":             {"integrate", "--state", s, "--project", p, "--role", testRole, "--branch", "main", "--target", "main", "--tip", strings.Repeat("a", 40), "--digest", strings.Repeat("a", 64), "--accept-change", "--records", w.records, "--verifications-owner", "0"},
		"fetch with readers":               {"fetch", "--state", s, "--project", p, "--role", testRole, "--sandbox", "x", "--readers"},
	}
	names := make([]string, 0, len(cases))
	for n := range cases {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, name := range names {
		code, out, errb := w.run(cases[name]...)
		if code != exitUsage || out != "" || errb == "" {
			t.Errorf("%s: exit %d\nstdout %q\nstderr %q", name, code, out, errb)
		}
		noControl(t, name, errb)
	}
	if len(w.loads) != 0 {
		t.Errorf("a usage error loaded a template: %v", w.loads)
	}
}

func TestStateRootChecks(t *testing.T) {
	w := newWorld(t)
	link := filepath.Join(w.other, "link")
	if err := os.Symlink(w.state, link); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := w.run("init", "--state", link, "--project", testProject); code != exitUsage || !strings.Contains(errb, "symlink") {
		t.Errorf("a symlink as the state root: %d %s", code, errb)
	}
	open := filepath.Join(w.other, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if code, _, errb := w.run("init", "--state", open, "--project", testProject); code != exitUsage || !strings.Contains(errb, "writable") {
		t.Errorf("a state root that others write: %d %s", code, errb)
	}
	if _, err := os.Stat(filepath.Join(open, "mirrors")); err == nil {
		t.Error("init made a folder in a refused state root")
	}
}

func TestNoGitIsAFailure(t *testing.T) {
	w := newWorld(t)
	w.git.Path = ""
	code, _, errb := w.sub("init")
	if code != exitFailed || !strings.Contains(errb, "git") {
		t.Fatalf("exit %d\n%s", code, errb)
	}
}

// TestIntegrateUsageSaysWhatToDoAfterAnUnknownOutcome: the help tells the
// owner that a target at the tip means the branch moved without a record, and
// that the output of the command is then the record.
func TestIntegrateUsageSaysWhatToDoAfterAnUnknownOutcome(t *testing.T) {
	flat := strings.Join(strings.Fields(subUsage["integrate"]), " ")
	for _, want := range []string{
		"If the target is at the tip, the branch moved and no intake record was written",
		"keep the output of the command as the record of that intake",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the integrate help does not say %q", want)
		}
	}
}
