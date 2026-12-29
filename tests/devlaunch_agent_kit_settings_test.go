//go:build linux

package tests

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The samples of a new lead with each kind of settings, and its agent.
const (
	dlakLeadAgent  = "claude"
	dlakTestFolder = "golden-claude"
	dlakWorkFolder = "golden-claude-work"
)

// The option --settings of the agent kit: test, the default, or work, the pack's
// second settings file, for a Claude lead that may run every shell command, in
// either mode. An update never changes the kind without the option.

// dlakWorkSettings is that file. The test settings are dlakPack's own.
const dlakWorkSettings = dlakPack + "work/managed-settings.json"

// What the step after says of the settings. dlakWorkWords comes with every run
// that has --settings work, and one of the others only when an update changes the
// kind or cannot tell. dlakKindOpen is for --settings test.
const (
	dlakWorkWords = " The lead has the work settings (--settings work): it may run every shell command without asking, and the sandbox, its own account and the network limit are the walls." +
		" It takes no message from the desk yet: the send table has no row for this settings file, and a row needs an attended check of its own."
	dlakKindRule = " A change of kind needs no define and no --start fresh: define compares the provider, the version and the permission mode, and each start reads the installed settings anew."
	dlakKindWork = " The installed lead.json names the test settings, so these steps change the kind of the lead's settings from test to work." + dlakKindRule
	dlakKindTest = " The installed lead.json names the work settings and this update was given --settings test, so these steps change the kind of the lead's settings from work to test: from its next start on the lead has the test settings, with their short list of commands." + dlakKindRule
	dlakKindOpen = " The installed lead.json names neither settings file of this kit, so its kind is unknown and the kit cannot tell whether the kind changes: from its next start on the lead has the test settings." + dlakKindRule
)

// The refusals of an update without --settings, by the installed settings.
const (
	dlakKeepWork = "refused: settings the installed lead.json names the work settings, and without --settings this update would install the test settings: give --settings work to keep the kind or --settings test to change it\n"
	dlakKeepOpen = "refused: settings the installed lead.json names neither the test settings nor the work settings of this kit, so its kind is unknown: give --settings test or --settings work\n"
)

// dlakKindGoldens are the update goldens that hold STEPS only: the folder, that of
// the other files, and what the step after says beyond golden-update-fresh's.
var dlakKindGoldens = []struct{ dir, base, says string }{
	{"golden-update-work-kept", "golden-update-work", dlakWorkWords},
	{"golden-update-test", "golden-update-fresh", dlakKindTest},
	{"golden-update-unknown", "golden-update-fresh", dlakKindOpen},
}

// dlakWorkGolden is a golden of the option: its folder, that of the run without
// it, the words of its sample run and what its step after says beyond the base's.
type dlakWorkGolden struct {
	dir, base string
	update    bool
	words     []string
	says      string
}

var dlakWorkGoldens = []dlakWorkGolden{
	{"golden-claude-work", "golden-claude", false, []string{"claude-work"}, dlakWorkWords},
	{"golden-update-work", "golden-update-fresh", true, []string{"fresh", "work"}, dlakWorkWords + dlakKindWork},
}

// golden is a file of the golden, or the pack's for the two that its folder leaves
// out: the work settings and the test lead's own guard hook.
func (g dlakWorkGolden) golden(t *testing.T, name string) string {
	t.Helper()
	switch name {
	case "managed-settings.json":
		return string(dlakRead(t, dlakWorkSettings))
	case "guard-hook":
		return string(dlakRead(t, dlakPack+name))
	}
	return string(dlakRead(t, dlakSamples+"/"+g.dir+"/"+name))
}

// baseGolden is the same file of the run without the option.
func (g dlakWorkGolden) baseGolden(t *testing.T, name string) string {
	t.Helper()
	if g.update {
		return dlakUpdates[0].golden(t, name)
	}
	return dlakClaude.golden(t, name)
}

func TestDevLaunchAgentKitSettings(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"SampleRunsAreTheGoldens", dlakSetRuns},
		{"LeadJSONDiffersInTwoValues", dlakSetLead},
		{"StepsDifferInTheSettingsOnly", dlakSetSteps},
		{"CheckingStepsServeBothKinds", dlakSetChecks},
		{"UpdateSaysTheKind", dlakSetKind},
		{"KindGoldens", dlakSetKindGoldens},
		{"TestIsTheDefault", dlakSetTest},
		{"DigestWithTreeExclude", dlakSetExclude},
		{"PackFilePinned", dlakSetPack},
		{"Refusals", dlakSetRefusals},
		{"Guide", dlakSetGuide},
	} {
		t.Run(c.name, c.f)
	}
}

// dlakSetRuns: both modes write the files of their goldens and no other, and the
// golden folder holds no copy of a file of the pack.
func dlakSetRuns(t *testing.T) {
	dlakUnprivileged(t)
	files := append(dlakClaude.goldenFiles(t), "SHA256SUMS", "STEPS")
	for _, g := range dlakWorkGoldens {
		out, _ := dlakXRun{name: g.dir, update: g.update, words: g.words}.run(t, "")
		for _, f := range files {
			if f != dlakClaude.exe && dlakXOut(t, out, f) != g.golden(t, f) {
				t.Errorf("%s: OUT/%s is not its golden", g.dir, f)
			}
		}
		for rel, v := range dlakSnapshot(t, out) {
			if !strings.HasPrefix(v, "d") && !slices.Contains(files, rel) {
				t.Errorf("%s: OUT holds %s", g.dir, rel)
			}
		}
		ents, err := os.ReadDir(filepath.Join(root(t), dlakSamples, g.dir))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range ents {
			names = append(names, e.Name())
		}
		if want := []string{"SHA256SUMS", "STEPS", "git-identity.config", "instructions.md", "lead.json", "lead.skills.json"}; !slices.Equal(names, want) {
			t.Errorf("%s holds %v, want %v", g.dir, names, want)
		}
	}
}

// dlakSetLead: beside the run without the option, lead.json has another SHA-256 of
// the settings and another profile digest, and nothing else differs. The other
// files that the lead reads are the same.
func dlakSetLead(t *testing.T) {
	digest := regexp.MustCompile(`(?m)^K_CLAUDE_WORK_PROFILE_DIGEST=([0-9a-f]{64})$`).FindStringSubmatch(string(dlakRead(t, dlakScript)))
	if digest == nil {
		t.Fatal("the kit has no K_CLAUDE_WORK_PROFILE_DIGEST")
	}
	for _, g := range dlakWorkGoldens {
		decode := func(raw string) (lead, sources map[string]any) {
			if err := json.Unmarshal([]byte(raw), &lead); err != nil {
				t.Fatal(err)
			}
			return lead, lead["inputs"].(map[string]any)["sources"].(map[string]any)
		}
		work, src := decode(g.golden(t, "lead.json"))
		base, baseSrc := decode(g.baseGolden(t, "lead.json"))
		if src["managed_settings_sha256"] != dlakSha(dlakRead(t, dlakWorkSettings)) || src["managed_settings_sha256"] == baseSrc["managed_settings_sha256"] {
			t.Errorf("%s: the settings' SHA-256 is %v", g.dir, src["managed_settings_sha256"])
		}
		if work["profile_digest"] != digest[1] || work["profile_digest"] == base["profile_digest"] {
			t.Errorf("%s: the profile digest is %v, want the kit's %s", g.dir, work["profile_digest"], digest[1])
		}
		src["managed_settings_sha256"], work["profile_digest"] = baseSrc["managed_settings_sha256"], base["profile_digest"]
		a, _ := json.Marshal(work)
		b, _ := json.Marshal(base)
		if string(a) != string(b) {
			t.Errorf("%s: lead.json differs elsewhere:\n%s\n%s", g.dir, a, b)
		}
		for _, f := range []string{"instructions.md", "lead.skills.json", "git-identity.config", "guard-hook"} {
			if g.golden(t, f) != g.baseGolden(t, f) {
				t.Errorf("%s: %s is not that of the run without the option", g.dir, f)
			}
		}
	}
}

// dlakSetSteps: with the digests of its own files taken out, a STEPS with the
// option is the one without it and the words of the step after.
func dlakSetSteps(t *testing.T) {
	for _, g := range dlakWorkGoldens {
		of := func(golden func(*testing.T, string) string) string {
			return dlakGeneric(t, dlakClaude, func(name string) string { return golden(t, name) }, golden(t, "STEPS"))
		}
		work, base := of(g.golden), of(g.baseGolden)
		if strings.Count(work, g.says) != 1 || strings.Replace(work, g.says, "", 1) != base {
			t.Errorf("%s/STEPS is not that of %s with the words %q", g.dir, g.base, g.says)
		}
		if !strings.Contains(dlakSteps(work)[0].text, g.says) || dlakSteps(work)[0].id != "after" {
			t.Errorf("%s: the words are not in the step after", g.dir)
		}
		// The steps name the file of this run and never the other kind's.
		steps := g.golden(t, "STEPS")
		if own, other := dlakSha(dlakRead(t, dlakWorkSettings)), dlakSha(dlakRead(t, dlakPack+"managed-settings.json")); strings.Count(steps, own) != 2 || strings.Contains(steps, other) {
			t.Errorf("%s: inputs and check do not each hold the SHA-256 of the work settings, or a step holds that of the test settings", g.dir)
		}
	}
	for _, dir := range []string{"golden-claude", "golden-update-fresh", "golden-update-continue", "golden-update-version"} {
		if steps := string(dlakRead(t, dlakSamples+"/"+dir+"/STEPS")); strings.Contains(steps, "work settings") || strings.Contains(steps, "--settings") {
			t.Errorf("%s/STEPS, without the option, speaks of the work settings", dir)
		}
	}
}

// dlakSetChecks: off-check's six strings each match one line of either file, and
// its count of the installed file is 6. sign-in-check and the capture steps are the
// same for both kinds, word for word.
func dlakSetChecks(t *testing.T) {
	dlakUnprivileged(t)
	steps := dlakSteps(dlakWorkGoldens[0].golden(t, "STEPS"))
	off := dlakStepByID(steps, "off-check")
	args := regexp.MustCompile(` -e '([^']*)'`).FindAllStringSubmatch(off.cmds[1], -1)
	if len(args) != 6 || !strings.HasPrefix(off.cmds[1], "grep -c -F ") || !strings.Contains(off.text, "The second must print 6") {
		t.Fatalf("off-check has %d strings: %s", len(args), off.cmds[1])
	}
	for _, file := range []string{dlakPack + "managed-settings.json", dlakWorkSettings} {
		lines := strings.Split(string(dlakRead(t, file)), "\n")
		seen := map[int]bool{}
		for i, l := range lines {
			for _, g := range args {
				if strings.Contains(l, g[1]) {
					seen[i] = true
				}
			}
		}
		if len(seen) != 6 {
			t.Errorf("off-check counts %d lines of %s, want 6", len(seen), file)
		}
	}
	for _, id := range []string{"off-check", "sign-in-check"} {
		a, b := dlakStepByID(steps, id), dlakStepByID(dlakClaudeSteps(t), id)
		if a.text != b.text || !slices.Equal(a.cmds, b.cmds) {
			t.Errorf("the step %s is not the same for both kinds", id)
		}
	}
	tree := dlakTree(t)
	dlakWrite(t, filepath.Join(tree, dlakSamples, "sample-claude-work/args"), string(dlakRead(t, dlakSamples+"/sample-claude-work/args"))+"--capture-disposable\n"+dlakSample+"\n")
	out, _ := dlakXRun{name: "work with the capture", words: []string{"claude-work"}}.run(t, tree)
	got := dlakSteps(dlakXOut(t, out, "STEPS"))
	for _, want := range dlakCaptureSteps(t) {
		if !slices.Contains(dlakCaptureIDs(), want.id) || want.id == "capture-hand-over" { // names the account of the run
			continue
		}
		if s := dlakStepByID(got, want.id); s.text != want.text || !slices.Equal(s.cmds, want.cmds) {
			t.Errorf("the step %s is not the same for both kinds", want.id)
		}
	}
}

// dlakSetKind: an update with the option says when the kind changes, in either form
// of --start, and says nothing of the kind when it stays. Without the option it
// goes on only over the test settings: over any others it prints one refusal and
// writes nothing.
func dlakSetKind(t *testing.T) {
	dlakUnprivileged(t)
	test := string(dlakRead(t, dlakSamples+"/golden-claude/lead.json"))
	work := string(dlakRead(t, dlakSamples+"/golden-claude-work/lead.json"))
	testSum, workSum := dlakSha(dlakRead(t, dlakPack+"managed-settings.json")), dlakSha(dlakRead(t, dlakWorkSettings))
	other := strings.Replace(test, testSum, strings.Repeat("e", 64), 1)
	exclude := strings.Replace(string(dlakRead(t, dlakSamples+"/golden-update-tree-exclude/lead.json")), testSum, workSum, 1)
	version := strings.Replace(string(dlakRead(t, dlakSamples+"/sample-update/lead.json")), testSum, workSum, 1)
	if other == test || !strings.Contains(exclude, workSum) || !strings.Contains(version, workSum) {
		t.Fatal("an installed sample was not changed")
	}
	if string(dlakRead(t, dlakSamples+"/bad/update-settings-work/lead.json")) != work || string(dlakRead(t, dlakSamples+"/bad/update-settings-unknown/lead.json")) != other {
		t.Error("an installed lead.json of bad/ is not the golden's, or not that with settings of neither kind")
	}
	const newVersion = " The installed lead.json names another client version: "
	openWork := strings.Replace(dlakKindOpen, "has the test settings.", "has the work settings.", 1)
	for _, c := range []struct {
		name, installed string
		word            string // --settings' value, or no option
		says            string
		version         bool
		refused         string
	}{
		{"test stays", test, "", "", false, ""},
		{"test stays, named", test, "test", "", false, ""},
		{"test to work", test, "work", dlakWorkWords + dlakKindWork, false, ""},
		{"work stays", work, "work", dlakWorkWords, false, ""},
		{"work to test", work, "test", dlakKindTest, false, ""},
		{"work without the option", work, "", "", false, dlakKeepWork},
		{"work with an exclude file to test", exclude, "test", dlakKindTest, false, ""},
		{"work with an exclude file without the option", exclude, "", "", false, dlakKeepWork},
		{"work of another version to test", version, "test", dlakKindTest, true, ""},
		{"work of another version without the option", version, "", "", false, dlakKeepWork},
		{"unknown to test", other, "test", dlakKindOpen, false, ""},
		{"unknown to work", other, "work", dlakWorkWords + openWork, false, ""},
		{"unknown without the option", other, "", "", false, dlakKeepOpen},
	} {
		for _, u := range dlakUpdates[:2] {
			start := u.start
			r, _ := dlakUpdateRoot(t, dlakRootOpts{}, []byte(c.installed))
			before := dlakSnapshot(t, r)
			out := filepath.Join(r, "out")
			args := []string{"--self-test", "update", r, out, start}
			if c.word != "" {
				args = append(args, c.word)
			}
			text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, args...)
			if c.refused != "" {
				if code != 2 || text != c.refused {
					t.Errorf("%s, %s: exit %d with %q, want %q", c.name, start, code, text, c.refused)
				}
				if !maps.Equal(dlakSnapshot(t, r), before) {
					t.Errorf("%s, %s: the refused update wrote something", c.name, start)
				}
				continue
			}
			if code != 0 {
				t.Fatalf("%s, %s: exit %d:\n%s", c.name, start, code, text)
			}
			steps := dlakXOut(t, out, "STEPS")
			dlakCheckPlan(t, dlakSteps(steps), dlakSha([]byte(c.installed)))
			after := dlakSteps(steps)[0].text
			want := "SHA-256 " + dlakClaudeSHA256 + "." + c.says + " " + dlakNoQargi + " Each step below "
			if c.version {
				want = "SHA-256 " + dlakClaudeSHA256 + "." + c.says + newVersion
			}
			if !strings.Contains(after, want) {
				t.Errorf("%s, %s: the step after does not hold %q: %s", c.name, start, want, after)
			}
			if c.says == "" && steps != u.golden(t, "STEPS") {
				t.Errorf("%s, %s: STEPS is not golden-update-%s's", c.name, start, u.form)
			}
			sum := testSum
			if c.word == "work" {
				sum = workSum
			}
			if dlakSha([]byte(dlakXOut(t, out, "managed-settings.json"))) != sum || !strings.Contains(dlakXOut(t, out, "lead.json"), `"managed_settings_sha256":"`+sum+`"`) {
				t.Errorf("%s, %s: OUT does not hold the settings that the run names", c.name, start)
			}
			// define compares nothing that a change of kind changes.
			if none := "\nNo define: the installed lead.json names Claude Code 2.1.351 already.\n"; strings.Contains(text, none) == c.version {
				t.Errorf("%s, %s: the words on define are wrong:\n%s", c.name, start, text)
			}
		}
	}
}

// The installed file changes the checks and the words on the kind.
func dlakSetKindGoldens(t *testing.T) {
	dlakUnprivileged(t)
	text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--self-test")
	if code != 0 {
		t.Fatalf("--self-test exited %d:\n%s", code, text)
	}
	for _, g := range dlakKindGoldens {
		steps, base := string(dlakRead(t, dlakSamples+"/"+g.dir+"/STEPS")), string(dlakRead(t, dlakSamples+"/"+g.base+"/STEPS"))
		base = dlakPlanOver(t, base, g.dir)
		if g.base == "golden-update-work" {
			base = strings.Replace(base, dlakKindWork, "", 1)
		} else {
			steps = strings.Replace(steps, g.says, "", 1)
		}
		if steps != base || !strings.Contains(dlakSteps(string(dlakRead(t, dlakSamples+"/"+g.dir+"/STEPS")))[0].text, g.says) {
			t.Errorf("%s/STEPS is not that of %s with the words %q in the step after", g.dir, g.base, g.says)
		}
		for _, w := range []string{g.dir + " STEPS", g.dir + " holds STEPS only"} {
			if !strings.Contains(text, "self-test: ok "+w+"\n") {
				t.Errorf("the self-test does not say ok %s", w)
			}
		}
	}
	for _, w := range []string{"bad update-settings-work", "bad update-settings-unknown"} {
		if !strings.Contains(text, "self-test: ok "+w+"\n") {
			t.Errorf("the self-test does not say ok %s", w)
		}
	}
}

// dlakSetTest: --write with --settings test writes what it writes without the option.
func dlakSetTest(t *testing.T) {
	dlakUnprivileged(t)
	tree := dlakTree(t)
	dlakWrite(t, filepath.Join(tree, dlakSamples, "sample-claude/args"), string(dlakRead(t, dlakSamples+"/sample-claude/args"))+"--settings\ntest\n")
	out, _ := dlakXRun{name: "write with --settings test", words: []string{"claude"}}.run(t, tree)
	for _, f := range append(dlakClaude.goldenFiles(t), "SHA256SUMS", "STEPS") {
		if f != dlakClaude.exe && dlakXOut(t, out, f) != dlakClaude.golden(t, f) {
			t.Errorf("OUT/%s is not that of golden-claude", f)
		}
	}
}

// dlakSetExclude: with --tree-exclude too, lead.json pins the second digest of the
// work settings.
func dlakSetExclude(t *testing.T) {
	dlakUnprivileged(t)
	tree := dlakTree(t)
	dlakWrite(t, filepath.Join(tree, dlakSamples, "sample-update/args"), string(dlakRead(t, dlakSamples+"/sample-update/args"))+"--settings\nwork\n")
	out, _ := dlakXRun{name: "work with an exclude file", update: true, words: []string{"fresh", "tree-exclude"}}.run(t, tree)
	digest := regexp.MustCompile(`(?m)^K_CLAUDE_WORK_PROFILE_DIGEST_EXCLUDE=([0-9a-f]{64})$`).FindStringSubmatch(string(dlakRead(t, dlakScript)))
	lead := dlakXOut(t, out, "lead.json")
	if digest == nil || !strings.Contains(lead, `"profile_digest":"`+digest[1]+`"`) || !strings.Contains(lead, `"git_exclude_sha256":"`) {
		t.Errorf("lead.json does not pin %v: %s", digest, lead)
	}
}

// dlakSetPack: the kit takes the work settings only with the SHA-256 that their
// golden's sums hold, and only a run with the option reads the file. An update
// needs the sums of both kinds, or it could not say that the kind changes.
func dlakSetPack(t *testing.T) {
	dlakUnprivileged(t)
	tree := dlakTree(t)
	kit := filepath.Join(tree, dlakScript)
	file, sums := filepath.Join(tree, dlakWorkSettings), filepath.Join(tree, dlakSamples, "golden-claude-work/SHA256SUMS")
	good, goodSums := string(dlakRead(t, dlakWorkSettings)), dlakWorkGoldens[0].golden(t, "SHA256SUMS")
	const (
		pack   = "refused: pack work/managed-settings.json "
		pinned = pack + "does not have the SHA-256 that agent-kit-self-test/golden-claude-work/SHA256SUMS holds for it\n"
	)
	run := func(what, want string, args ...string) {
		t.Helper()
		r, _ := dlakUpdateRoot(t, dlakRootOpts{}, dlakRead(t, dlakSamples+"/golden-claude/lead.json"))
		if args[0] == "write" {
			r = dlakRoot(t, "", dlakRootOpts{})
		}
		out := filepath.Join(r, "out")
		text, code := dlakRun(t, dlakRunOpts{script: kit, plain: dlakQuiet(t)}, append([]string{"--self-test", args[0], r, out}, args[1:]...)...)
		if want == "" {
			if code != 0 {
				t.Errorf("%s: %v exited %d:\n%s", what, args, code, text)
			}
			return
		}
		if code != 2 || text != want {
			t.Errorf("%s: %v exited %d with %q, want %q", what, args, code, text, want)
		}
		if _, err := os.Lstat(out); err == nil {
			t.Errorf("%s: %v made OUT", what, args)
		}
	}
	dlakWrite(t, file, strings.Replace(good, `"WebFetch",`, `"WebFetch2",`, 1))
	run("an edited file", pinned, "write", "claude-work")
	run("an edited file", pinned, "update", "fresh", "work")
	run("an edited file", "", "write", "claude")
	dlakWrite(t, file, string(dlakRead(t, dlakPack+"managed-settings.json")))
	run("the test settings in its place", pinned, "write", "claude-work")
	dlakRemove(t, file)
	run("no file", pack+"is not a readable regular file of the pack (a link is refused)\n", "write", "claude-work")
	run("no file", "", "update", "fresh")
	dlakLink(t, filepath.Join(tree, dlakPack, "managed-settings.json"), file)
	run("a link", pack+"is not a readable regular file of the pack (a link is refused)\n", "write", "claude-work")
	dlakRemove(t, file)
	dlakWrite(t, file, good)

	_, rest, _ := strings.Cut(goodSums, "  managed-settings.json\n")
	dlakWrite(t, sums, rest)
	run("no line in the sums", pinned, "write", "claude-work")
	run("no line in the sums", "refused: pack agent-kit-self-test/golden-claude-work/SHA256SUMS holds no SHA-256 of the other settings file\n", "update", "fresh")
	run("no line in the sums", "", "write", "claude")
}

// dlakSetRefusals: live runs of both modes. The cases of the self-test's folder bad
// hold the same rules for the sample's code.
func dlakSetRefusals(t *testing.T) {
	dlakUnprivileged(t)
	const (
		word    = "refused: settings --settings is not test or work"
		standin = "refused: settings --settings is for --agent claude only"
		twice   = "refused: usage --settings is given twice"
	)
	live := func(extra ...string) []string {
		return dlakLiveArgs(t, append([]string{"--provider-host", "host.sample"}, extra...)...)
	}
	for _, w := range []string{"Test", "TEST", "test ", "tests", "test/", "Work", "work ", "WORK", "work/", "../work", "*"} {
		dlakWriteRefused(t, word, live("--agent", "claude", "--settings", w)...)
		dlakWriteRefused(t, word, live("--agent", "standin", "--settings", w)...)
		dlakWriteRefused(t, word, live("--settings", w)...)
		dlakUpdateRefused(t, word+"\n", dlakUpdateLive(t, "--agent", "claude", "--start", "fresh", "--settings", w)...)
	}
	for _, w := range []string{"test", "work"} {
		dlakWriteRefused(t, standin, live("--agent", "standin", "--settings", w)...)
		dlakWriteRefused(t, standin, live("--settings", w)...)
	}
	dlakWriteRefused(t, twice, live("--agent", "claude", "--settings", "work", "--settings", "work")...)
	dlakWriteRefused(t, "refused: usage --settings has an empty value", live("--agent", "claude", "--settings", "")...)
	dlakUpdateRefused(t, twice+"\n", dlakUpdateLive(t, "--agent", "claude", "--start", "fresh", "--settings", "work", "--settings", "test")...)
	for _, d := range []string{"claude-settings-twice", "claude-settings-unknown", "standin-settings", "standin-settings-test", "standin-settings-unknown"} {
		if _, err := os.Stat(filepath.Join(root(t), dlakSamples, "bad", d, "args")); err != nil {
			t.Error(err)
		}
	}
	// Each word reaches a live run past the option's own rules: the refusal is a
	// later one.
	for _, w := range []string{"test", "work"} {
		dlakWriteRefused(t, "refused: usage --agent-file is required with --agent claude", live("--agent", "claude", "--settings", w)...)
		if text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, "--dry", "--settings", w); code != 2 || !strings.HasPrefix(text, "refused: usage ") {
			t.Errorf("--dry --settings %s: exit %d, %q", w, code, text)
		}
	}
}

// dlakSetGuide: the guides say what the lead may run and why, and what does not
// hold it.
func dlakSetGuide(t *testing.T) {
	flat := func(name string) string { return strings.Join(strings.Fields(string(dlakRead(t, name))), " ") }
	_, part, ok := strings.Cut(string(dlakRead(t, dlakReadme)), "\n### The work settings\n")
	if !ok {
		t.Fatal("the README has no part ### The work settings")
	}
	part, _, _ = strings.Cut(part, "\n### ")
	requirePhrases(t, strings.Join(strings.Fields(part), " "), "such a lead may run every shell command: the sandbox, its own account and the network limit are the walls.",
		"A shell can read the login file.", "The network limit is what keeps the login in",
		"Hooks in the files of the lead's own agents are not run, because `allowManagedHooksOnly` is set. The guard hook gives each call of an agent to Qargi's guard and denies it without one",
		"The lead takes no message from the desk yet.", "has no row for this settings file, and a row needs an attended check of its own.",
		"An `--update` never changes the kind silently.", "A refusal names the kinds and the words to give, and nothing is written.", "A change of kind needs no define and no `--start fresh`.",
		"Nobody has tried a change of kind with `--start continue` yet.")
	requirePhrases(t, flat(dlakPack+"README.md"), "`permissions.allow` holds `Bash`, and `Read` and `Edit` for one folder, `/home/lead/.cache/qargi-runs`.", "**A shell can read the login file.**",
		"stops only the provider's own tools", "**Hooks in the files of the lead's own agents are not run.**", "**Such a lead takes no message from the desk yet.**",
		"The guard hook is the same file. There is no copy of it in `work/`.")
	requirePhrases(t, flat("docs/lead-injection.md"), "has no row, so a lead with it takes no message yet.")
	requirePhrases(t, flat("changelog.d/added-agent-kit-work-settings.md"), "`--settings work`", "takes no message from the desk yet", "An update never changes the kind of settings silently")
	requirePhrases(t, flat(dlakReadme), "With `--agent claude` both take `[--settings test|work]`")
	requirePhrases(t, dlakFunc(string(dlakRead(t, dlakScript)), "usage"), "and with --agent claude [--settings test|work]")
}
