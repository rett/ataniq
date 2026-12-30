//go:build linux

package tests

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The option --tree-exclude of the agent kit: the lines of the lead's
// .git/info/exclude, installed as root beside the other sources and bound
// read-only by the start, in either mode.

// dlakExclGolden is a golden of the option: its folder, that of the run without
// the option, and the words of its sample run. The second agent of dlakAgents is
// the one that --update takes.
type dlakExclGolden struct {
	dir, base string
	update    bool
	words     []string
	agent     dlakAgent
}

var dlakExclGoldens = []dlakExclGolden{
	{"golden-tree-exclude", "golden", false, []string{"tree-exclude"}, dlakStandin},
	{"golden-update-tree-exclude", "golden-update-fresh", true, []string{"fresh", "tree-exclude"}, dlakAgents[1]},
}

// dlakExclFiles are the files of such a golden; the others are the base's.
var dlakExclFiles = []string{"SHA256SUMS", "STEPS", "lead.json", "tree-exclude"}

func (g dlakExclGolden) golden(t *testing.T, name string) string {
	t.Helper()
	switch {
	case slices.Contains(dlakExclFiles, name):
		return string(dlakRead(t, dlakSamples+"/"+g.dir+"/"+name))
	case g.update:
		return dlakUpdates[0].golden(t, name)
	}
	return g.agent.golden(t, name)
}

func TestDevLaunchAgentKitExclude(t *testing.T) {
	for _, c := range []struct {
		name string
		f    func(*testing.T)
	}{
		{"SampleRunsAreTheGoldens", dlakExclRuns},
		{"LeadJSONDiffersInThreeValues", dlakExclLead},
		{"InstalledAsRootsFile", dlakExclInstalled},
		{"UpdateWithoutTheOptionSaysSo", dlakExclEnds},
		{"Refusals", dlakExclRefusals},
		{"Guide", dlakExclGuide},
	} {
		t.Run(c.name, c.f)
	}
}

// dlakExclRuns: both modes write the files of their goldens, the file with the
// bytes it was given, and beside them the files of the run without the option.
func dlakExclRuns(t *testing.T) {
	dlakUnprivileged(t)
	for _, g := range dlakExclGoldens {
		out, _ := dlakXRun{name: g.dir, update: g.update, words: g.words}.run(t, "")
		files := append(g.agent.goldenFiles(t), "SHA256SUMS", "STEPS", "tree-exclude")
		for _, f := range files {
			if f != g.agent.exe && dlakXOut(t, out, f) != g.golden(t, f) {
				t.Errorf("%s: OUT/%s is not its golden", g.dir, f)
			}
		}
		for rel, v := range dlakSnapshot(t, out) {
			if !strings.HasPrefix(v, "d") && !slices.Contains(files, rel) {
				t.Errorf("%s: OUT holds %s", g.dir, rel)
			}
		}
		if got := g.golden(t, "tree-exclude"); got != string(dlakRead(t, dlakSamples+"/sample-tree-exclude/tree-exclude")) {
			t.Errorf("%s: tree-exclude is not the file of the option: %q", g.dir, got)
		}
		ents, err := os.ReadDir(filepath.Join(root(t), dlakSamples, g.dir))
		if err != nil || len(ents) != len(dlakExclFiles) {
			t.Errorf("%s holds %d files (%v), want %v", g.dir, len(ents), err, dlakExclFiles)
		}
	}
}

// dlakExclLead: lead.json names the folder and the file's SHA-256, has the
// profile digest of the option and is otherwise that of the run without it.
func dlakExclLead(t *testing.T) {
	for _, g := range dlakExclGoldens {
		decode := func(raw string) (lead map[string]any, sources map[string]any) {
			if err := json.Unmarshal([]byte(raw), &lead); err != nil {
				t.Fatal(err)
			}
			return lead, lead["inputs"].(map[string]any)["sources"].(map[string]any)
		}
		with, src := decode(g.golden(t, "lead.json"))
		base, _ := decode(string(dlakRead(t, dlakSamples+"/"+g.base+"/lead.json")))
		dir := dlakConstsOf(t).inputs + "/" + dlakSample + "/lead.d/git-info"
		if src["git_info_dir"] != dir || src["git_exclude_sha256"] != dlakSha([]byte(g.golden(t, "tree-exclude"))) {
			t.Errorf("%s: the sources name %v and %v", g.dir, src["git_info_dir"], src["git_exclude_sha256"])
		}
		if with["profile_digest"] == base["profile_digest"] {
			t.Errorf("%s: the profile digest is that of the run without the option", g.dir)
		}
		delete(src, "git_info_dir")
		delete(src, "git_exclude_sha256")
		with["profile_digest"] = base["profile_digest"]
		a, _ := json.Marshal(with)
		b, _ := json.Marshal(base)
		if string(a) != string(b) {
			t.Errorf("%s: lead.json differs elsewhere:\n%s\n%s", g.dir, a, b)
		}
	}
}

// dlakExclEnds: over an installed lead.json that names the file, an update without
// the option says in its inputs step, and nowhere else, that the lines go and the
// old file stays. One with the option says nothing of it, nor does an update over
// a lead.json without the file (its goldens).
func dlakExclEnds(t *testing.T) {
	dlakUnprivileged(t)
	const ends = "golden-update-exclude-ends"
	sentence := " " + dlakQuoted(t, string(dlakRead(t, dlakScript)), "K_EXCLUDE_ENDS") + " " +
		dlakConstsOf(t).inputs + "/" + dlakSample + "/lead.d/git-info/exclude."
	for _, c := range []struct {
		golden string
		words  []string
	}{{ends, []string{"fresh"}}, {"golden-update-tree-exclude", []string{"fresh", "tree-exclude"}}} {
		r, _ := dlakUpdateRoot(t, dlakRootOpts{}, dlakRead(t, dlakSamples+"/golden-update-tree-exclude/lead.json"))
		out := filepath.Join(r, "out")
		text, code := dlakRun(t, dlakRunOpts{plain: dlakQuiet(t)}, append([]string{"--self-test", "update", r, out}, c.words...)...)
		if code != 0 {
			t.Fatalf("%s: the sample update exited %d:\n%s", c.golden, code, text)
		}
		want := string(dlakRead(t, dlakSamples+"/"+c.golden+"/STEPS"))
		if c.golden == "golden-update-tree-exclude" {
			want = dlakPlanOver(t, want, ends)
		}
		if dlakXOut(t, out, "STEPS") != want {
			t.Errorf("OUT/STEPS is not that of %s", c.golden)
		}
	}
	with, base := string(dlakRead(t, dlakSamples+"/"+ends+"/STEPS")), string(dlakRead(t, dlakSamples+"/golden-update-fresh/STEPS"))
	base = dlakPlanOver(t, base, ends)
	if strings.Count(with, sentence) != 1 || strings.Replace(with, sentence, "", 1) != base {
		t.Errorf("%s is not golden-update-fresh with the one sentence %q", ends, sentence)
	}
	if _, inputs, ok := strings.Cut(with, "\nstep inputs "); !ok || !strings.Contains(strings.SplitN(inputs, "\n", 2)[0], sentence) {
		t.Error("the sentence is not in the step inputs")
	}
}

// dlakExclInstalled runs the printed inputs step on temporary folders: the file
// gets its place, bytes and mode; one that was swapped in OUT is not installed.
func dlakExclInstalled(t *testing.T) {
	const at = "etc/sandbox-inputs/sample/lead.d/git-info/exclude"
	h := dlakRootHostOf(t, dlakStandin, "tree-exclude")
	if out, errOut, code := h.run(t, "inputs", -1); code != 0 || out+errOut != "" {
		t.Fatalf("inputs exited %d with %q and %q", code, out, errOut)
	}
	want := "-rw-r--r-- " + dlakSha(dlakRead(t, dlakSamples+"/sample-tree-exclude/tree-exclude"))
	if got := h.files(t)[at]; got != want {
		t.Errorf("the installed file is %q, want %q", got, want)
	}
	if out, errOut, code := h.run(t, "agent", -1); code != 0 {
		t.Fatalf("agent exited %d with %q and %q", code, out, errOut)
	}
	if out, errOut, code := h.run(t, "check", 1); code != 0 || out != dlakChecked+"\n" {
		t.Errorf("check exited %d with %q and %q", code, out, errOut)
	}
	before := h.files(t)
	dlakWrite(t, filepath.Join(h.out, "tree-exclude"), "/other/\n")
	_, errOut, code := h.run(t, "inputs", -1)
	if code != 1 || !strings.Contains(errOut, "stop: a copy is not the file named here, the four installed files are as they were") {
		t.Errorf("another file in OUT: exit %d, %q", code, errOut)
	}
	if got := h.files(t); got[at] != want || len(got) != len(before) {
		t.Errorf("another file in OUT: the host holds %v, before %v", got, before)
	}
}

// dlakExclRefusals: the refusals that need a file of the test's own. The others
// are cases of the self-test's folder bad.
func dlakExclRefusals(t *testing.T) {
	dlakUnprivileged(t)
	dir := t.TempDir()
	file := func(name, content string) string {
		p := filepath.Join(dir, name)
		dlakWrite(t, p, content)
		return p
	}
	good := file("good", "/.tools/\n")
	link := filepath.Join(dir, "link")
	dlakLink(t, good, link)
	const unreadable = "the file is not a readable regular file (a link is refused)"
	for _, c := range []struct{ path, want string }{
		{filepath.Join(dir, "missing"), unreadable},
		{dir, unreadable},
		{link, unreadable},
		{file("no-lf", "/.tools/\n/.cache/"), "the last line has no LF"},
		{file("nul", "/.tools/\x00\n"), "the file is empty or holds a byte that is not printable ASCII or LF"},
		{file("bang", "/.tools/\n!/.tools/keep\n"), "a line starts with !, which takes back another rule"},
		{file("big", strings.Repeat("#"+strings.Repeat("x", 126)+"\n", 33)), "the file is over 4 KiB"},
		{file("long", strings.Repeat("/a\n", 65)), "the file has more than 64 lines"},
	} {
		want := "refused: tree-exclude " + c.want
		dlakWriteRefused(t, want, dlakLiveArgs(t, "--provider-host", "host.sample", "--tree-exclude", c.path)...)
	}
	dlakUpdateRefused(t, "refused: tree-exclude a line starts with !, which takes back another rule\n",
		dlakUpdateLive(t, "--agent", dlakAgents[1].name, "--start", "fresh", "--tree-exclude", filepath.Join(dir, "bang"))...)
	dlakWriteRefused(t, "refused: usage --tree-exclude is given twice", dlakLiveArgs(t, "--provider-host", "host.sample", "--tree-exclude", good, "--tree-exclude", good)...)
	// The largest file that passes: the refusal is a later one.
	edge := file("edge", strings.Repeat(strings.Repeat("x", 63)+"\n", 64))
	dlakWriteRefused(t, "refused: provider-host ", dlakLiveArgs(t, "--provider-host", "host", "--tree-exclude", edge)...)
}

func dlakExclGuide(t *testing.T) {
	_, section, _ := strings.Cut(string(dlakRead(t, dlakReadme)), "\n## The agent kit\n")
	flat := strings.Join(strings.Fields(section), " ")
	for _, want := range []string{
		"`--tree-exclude FILE`", "at most 4 KiB and 64 lines", "no line that starts with `!`",
		"No step writes or reads it below the state folder", "An `--update` without the option takes the lines away",
		"### Plain git inside the sandbox", "judge such a command by its effect, not by its exit code alone",
		"The step `inputs` then says that the lines go and that the old file stays installed and unused.",
		"The kit holds these rules on the lines.", "only to its SHA-256, its size, its owner and its mode",
		"from one pid namespace at a time", "Reading it is harmless.",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the README's agent kit section does not say: %s", want)
		}
	}
}
