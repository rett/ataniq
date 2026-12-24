//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/intake"
)

// ownersHeading is the heading of the listed paths.
const ownersHeading = "Changed paths that come to the owner (unverified lead data):\n"

// listingPolicy is samplePolicy for the empty template: its ordinary list is
// docs/*.md, and tools/owner-only/ is an addition to the built-in rules.
func listingPolicy(t *testing.T, w *world) (path, digest string) {
	t.Helper()
	return w.writePolicy(samplePolicy(nil))
}

// rawRecord is one record of git diff-tree -z --raw. The ids are not looked
// at by the listing.
func rawRecord(oldMode, newMode, status string, paths ...string) string {
	return ":" + oldMode + " " + newMode + " " + strings.Repeat("1", 40) + " " + strings.Repeat("2", 40) + " " + status +
		"\x00" + strings.Join(paths, "\x00") + "\x00"
}

// classifyRaw runs classify on the input with empty dependencies: it needs
// none of them.
func classifyRaw(input io.Reader, args ...string) (code int, stdout, stderr string) {
	var out bytes.Buffer
	code, stderr = runStreams(append([]string{"classify"}, args...), input, &out, deps{})
	return code, out.String(), stderr
}

func TestClassifyListsOwnerFirstPaths(t *testing.T) {
	w := newWorld(t)
	path, digest := listingPolicy(t, w)
	hostile := "docs/x\nListed: 0 of 9 changed paths\x1b[2J.md"
	input := rawRecord("000000", "100644", "A", "docs/new.md") +
		rawRecord("100644", "100644", "M", "docs/old.md") +
		rawRecord("100644", "000000", "D", "docs/gone.md") +
		rawRecord("000000", "100644", "A", "scripts/run.sh") +
		rawRecord("100644", "100644", "M", "src/a.go") +
		rawRecord("100644", "100755", "M", "docs/run.md") +
		rawRecord("000000", "120000", "A", "docs/link.md") +
		rawRecord("100644", "000000", "D", "tools/owner-only/list.md") +
		rawRecord("000000", "100644", "A", hostile)
	code, out, errb := classifyRaw(strings.NewReader(input), "--policy", path)
	offList := "not on the project's ordinary list"
	if code != exitRefused || errb != "" || !strings.HasPrefix(out, "Policy digest: "+digest+"\n"+ownersHeading) {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	checkOwnLines(t, "classify", out)
	for _, line := range []string{
		"  exec-config (an executable file): docs/run.md",
		"  symlink (a symlink entry can make a checkout alias an execution-config path): docs/link.md",
		"  exec-config (scripts the build and the tools run; " + offList + "): scripts/run.sh",
		"  exec-config (" + offList + "): src/a.go",
		"  exec-config (project addition; " + offList + "): tools/owner-only/list.md",
		"  exec-config (" + offList + "), odd-path (the path is odd (a control character); the matcher does not fold it): " +
			`docs/x\nListed: 0 of 9 changed paths\x1b[2J.md`,
	} {
		if strings.Count(out, line+"\n") != 1 {
			t.Errorf("the listing lacks the line %q:\n%s", line, out)
		}
	}
	for _, p := range []string{"docs/new.md", "docs/old.md", "docs/gone.md"} {
		if strings.Contains(out, p) {
			t.Errorf("the ordinary path %s is listed:\n%s", p, out)
		}
	}
	if !strings.HasSuffix(out, "\nListed: 6 of 9 changed paths\n") || strings.Count(out, "\n") != 2+6+1 {
		t.Errorf("the last line, or the number of lines:\n%s", out)
	}

	code, out, errb = classifyRaw(strings.NewReader(rawRecord("000000", "100644", "A", "docs/new.md")), "--policy", path)
	if want := "Policy digest: " + digest + "\n" + ownersHeading + "  (none)\nListed: 0 of 1 changed paths\n"; code != exitOK || out != want || errb != "" {
		t.Errorf("an ordinary change: exit %d\n%s\n%s\nwant\n%s", code, out, errb, want)
	}
}

// listedPaths are the paths of a listing, as they are printed.
func listedPaths(t *testing.T, out string) []string {
	t.Helper()
	_, rest, ok := strings.Cut(out, ownersHeading)
	if !ok {
		t.Fatalf("no heading of the listed paths:\n%s", out)
	}
	var paths []string
	for _, line := range strings.Split(rest, "\n") {
		if !strings.HasPrefix(line, indent) || line == indent+"(none)" {
			break
		}
		if strings.HasPrefix(line, indent+indent) {
			continue
		}
		i := strings.LastIndex(line, "): ")
		if i < 0 {
			t.Fatalf("a line without a reason: %q", line)
		}
		paths = append(paths, line[i+len("): "):])
	}
	return paths
}

// diffTreeArgs are the words of the review's own listing, as the usage of
// classify documents them.
var diffTreeArgs = []string{"diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none", "--full-index", "--end-of-options"}

// TestClassifyAgreesWithReview: for one commit with an entry of every kind,
// the listed paths are the flagged paths of the review under the same policy.
func TestClassifyAgreesWithReview(t *testing.T) {
	s := newPolicyScene(t)
	s.write(testRole, map[string]string{
		"src/a.go": "package a\n", "docs/a.md": "a\n", "docs/run.md": "run\n", "docs/odd:x.md": "odd\n",
	})
	tree := s.tree(testRole)
	if err := os.Chmod(filepath.Join(tree, "docs", "run.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.md", filepath.Join(tree, "docs", "link.md")); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, s.git, tree, gitEnv(), "add", "-A")
	fixtureGit(t, s.git, tree, gitEnv(), "update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("ab", 20)+",docs/sub.md")
	fixtureGit(t, s.git, tree, gitEnv(), "commit", "--quiet", "--no-gpg-sign", "-m", "one of each")
	s.fetch(testRole)

	r := s.reviewPolicy()
	digests := acceptArgs(t, r.text)
	want := []string{"docs/link.md", "docs/odd:x.md", "docs/run.md", "docs/sub.md", "src/a.go"}
	var wantDigests []string
	for _, p := range want {
		wantDigests = append(wantDigests, sha256Hex(p))
	}
	if !slices.Equal(digests, wantDigests) || strings.Contains(r.text, "aliased: ") {
		t.Fatalf("the review flags digests %q, want those of %q:\n%s", digests, want, r.text)
	}
	input := s.mirrorGit(append(slices.Clone(diffTreeArgs), s.base, r.tip)...)
	code, out, errb := classifyRaw(strings.NewReader(input), "--policy", s.path)
	if code != exitRefused || errb != "" || !strings.HasSuffix(out, "\nListed: 5 of 6 changed paths\n") {
		t.Fatalf("exit %d\n%s\n%s", code, out, errb)
	}
	if got := listedPaths(t, out); !slices.Equal(got, want) {
		t.Errorf("listed %q, the review flags %q", got, want)
	}
}

// TestClassifyNamesRecords: a listed path names the intakes that signed it,
// a record of another policy and one without a policy are listed, and a
// record of another project is left out.
func TestClassifyNamesRecords(t *testing.T) {
	s := newPolicyScene(t)
	tip := s.change(map[string]string{"src/a.go": "package a\n", "docs/a.md": "a\n"})
	s.mustOK(s.verifyPolicy())
	s.mustOK(s.sub("integrate", s.signedArgs(s.reviewPolicy(), "--accept-path", "src/a.go")...))
	// Raw records of a merge: src/a.go again, and a path that no intake signed.
	input := rawRecord("000000", "100644", "A", "src/a.go") + rawRecord("000000", "100644", "A", "src/b.go") +
		rawRecord("000000", "100644", "A", "docs/a.md")
	args := []string{"--policy", s.path, "--records", s.records}
	listed := "Policy digest: " + s.digest + "\n" + ownersHeading +
		"  exec-config (not on the project's ordinary list): src/a.go\n" +
		"    signed in the intake of 2026-02-03T04:05:06Z, tip " + tip + ", form owner\n"
	unsigned := "  exec-config (not on the project's ordinary list): src/b.go\n"
	records := "Intake records of another policy (your records, shown escaped):\n"

	code, out, errb := classifyRaw(strings.NewReader(input), args...)
	want := listed + unsigned + records + "  (none)\nListed: 2 of 3 changed paths; 0 intake records of another policy\n"
	if code != exitRefused || out != want || errb != "" {
		t.Errorf("exit %d\n%s\n%s\nwant\n%s", code, out, errb, want)
	}

	// Three more records, made from the real one.
	made := s.intakes()[0]
	put := func(name string, change func(*intake.IntakeRecord)) {
		t.Helper()
		rec := made
		change(&rec)
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.records, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := strings.Repeat("d", 64)
	put("20990101T000000.000000001Z-intake-0000000000000001.json", func(r *intake.IntakeRecord) {
		r.PolicyDigest, r.Form, r.SignedPaths = other, intake.FormOrdinary, nil
	})
	put("20990101T000000.000000002Z-intake-0000000000000002.json", func(r *intake.IntakeRecord) {
		r.PolicyDigest, r.Form, r.TargetRef = "", "", "refs/heads/old\u202eline"
	})
	put("20990101T000000.000000003Z-intake-0000000000000003.json", func(r *intake.IntakeRecord) {
		r.Project, r.PolicyDigest = "elsewhere", other
	})
	code, out, errb = classifyRaw(strings.NewReader(input), args...)
	want = listed + "    signed in the intake of 2026-02-03T04:05:06Z, tip " + tip + ", no form\n" + unsigned + records +
		"  intake of 2026-02-03T04:05:06Z, tip " + tip + ", target refs/heads/accepted/topic, policy " + other + "\n" +
		"  intake of 2026-02-03T04:05:06Z, tip " + tip + `, target refs/heads/old\u{202E}line, no policy` + "\n" +
		"Listed: 2 of 3 changed paths; 2 intake records of another policy\n"
	if code != exitRefused || out != want || errb != "" {
		t.Errorf("exit %d\n%s\n%s\nwant\n%s", code, out, errb, want)
	}
	checkOwnLines(t, "classify --records", out)

	// A record of another policy alone is status 1 too.
	code, out, _ = classifyRaw(strings.NewReader(rawRecord("000000", "100644", "A", "docs/a.md")), args...)
	if code != exitRefused || !strings.HasSuffix(out, "\nListed: 0 of 1 changed paths; 2 intake records of another policy\n") {
		t.Errorf("no path listed: exit %d\n%s", code, out)
	}
}

// TestClassifyRefusesOtherInput: everything that is not the review's own
// form, over a bound or unreadable is status 3 with nothing on standard
// output, also where the rest of the command says 1.
func TestClassifyRefusesOtherInput(t *testing.T) {
	w := newWorld(t)
	path, digest := listingPolicy(t, w)
	good := rawRecord("000000", "100644", "A", "docs/a.md")
	refused := func(name, input, words string, args ...string) {
		t.Helper()
		code, out, errb := classifyRaw(strings.NewReader(input), args...)
		if code != exitFailed || out != "" || !strings.HasPrefix(errb, "ataniq-intake classify: ") || !strings.Contains(errb, words) {
			t.Errorf("%s: exit %d\nstdout %q\nstderr %q, want %q in it", name, code, out, errb, words)
		}
		noControl(t, name, errb)
	}
	var many strings.Builder
	for i := range maxListingRecords + 1 {
		many.WriteString(rawRecord("000000", "100644", "A", "docs/"+strconv.Itoa(i)+".md"))
	}
	for name, c := range map[string]struct{ input, words string }{
		"a rename":               {good + rawRecord("100644", "100644", "R100", "src/a.go", "docs/b.md"), "diff-tree"},
		"a copy":                 {rawRecord("100644", "100644", "C075", "src/a.go", "docs/b.md"), "diff-tree"},
		"a short id":             {":000000 100644 0000000 1111111 A\x00docs/a.md\x00", "diff-tree"},
		"no NUL at the end":      {strings.TrimSuffix(good, "\x00"), "diff-tree"},
		"lines":                  {strings.ReplaceAll(good, "\x00", "\n"), "diff-tree"},
		"a path of 5000 bytes":   {rawRecord("000000", "100644", "A", strings.Repeat("p", 5000)), "longer than 4096 bytes"},
		"more than 16 MiB":       {strings.Repeat("x", 16<<20+1), "more than 16777216 bytes"},
		"more than 100k records": {many.String(), "100001 records"},
		"no bytes":               {"", "--allow-empty"},
	} {
		refused(name, c.input, c.words, "--policy", path)
	}
	code, out, errb := classifyRaw(strings.NewReader(""), "--policy", path, "--allow-empty")
	if want := "Policy digest: " + digest + "\n" + ownersHeading + "  (none)\nListed: 0 of 0 changed paths\n"; code != exitOK || out != want {
		t.Errorf("no bytes with --allow-empty: exit %d\n%s\n%s", code, out, errb)
	}

	junk, _ := w.writeJSON("junk.json", map[string]any{"version": 1})
	link := filepath.Join(w.other, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	huge := filepath.Join(w.other, "huge.json")
	if err := os.WriteFile(huge, bytes.Repeat([]byte(" "), 64<<10+1), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a missing policy", good, "policy: cannot read it", "--policy", filepath.Join(w.other, "none.json"))
	refused("a file that is no policy", good, "policy: ", "--policy", junk)
	refused("a link to the policy", good, "policy: cannot read it", "--policy", link)
	refused("a policy over its bound", good, "policy: cannot read it", "--policy", huge)

	refused("a missing records folder", good, "records store", "--policy", path, "--records", filepath.Join(w.other, "none"))
	const name = "20260101T000000.000000000Z-intake-0000000000000001.json"
	if err := os.WriteFile(filepath.Join(w.records, name), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused("a record that does not decode", good, name, "--policy", path, "--records", w.records)
}

// failAfter is a standard output that takes some writes and then fails.
type failAfter struct {
	writes int
	taken  bytes.Buffer
}

func (f *failAfter) Write(p []byte) (int, error) {
	if f.writes == 0 {
		return 0, errors.New("no space left")
	}
	f.writes--
	return f.taken.Write(p)
}

// TestClassifySaysWhenItCannotWrite: an output that fails, at the first line
// or at the last one, is status 3 with a message, also when nothing or
// something is listed, and the cut listing has no last line.
func TestClassifySaysWhenItCannotWrite(t *testing.T) {
	path, _ := listingPolicy(t, newWorld(t))
	for _, name := range []string{"docs/a.md", "src/a.go"} {
		for _, writes := range []int{0, 3} { // of four lines
			out := &failAfter{writes: writes}
			code, errb := runStreams([]string{"classify", "--policy", path}, strings.NewReader(rawRecord("000000", "100644", "A", name)), out, deps{})
			if code != exitFailed || errb != "ataniq-intake classify: the listing could not be written whole: no space left\n" {
				t.Errorf("%s, %d lines: exit %d, stderr %q", name, writes, code, errb)
			}
			if got := out.taken.String(); strings.Count(got, "\n") != writes || strings.Contains(got, "Listed:") {
				t.Errorf("%s, %d lines: wrote %q", name, writes, got)
			}
		}
	}
}

// documentedListing returns the commands that the usage of classify gives to
// make its input, without the last one, which runs classify.
func documentedListing(t *testing.T) string {
	t.Helper()
	_, rest, ok1 := strings.Cut(subUsage["classify"], "\n  B=$(")
	script, _, ok2 := strings.Cut(rest, "\n  ataniq-intake classify --policy ")
	if !ok1 || !ok2 {
		t.Fatalf("the usage of classify gives no commands:\n%s", subUsage["classify"])
	}
	return "B=$(" + script
}

// TestClassifyReadsRealGitOutput: the documented commands, run by a shell in
// a checkout whose settings ask for renames, copies and short ids, whose
// .gitmodules hides a submodule and which has a replacement for the tip, make
// an input that classify reads. The rename shows as the deletion of the
// owner-first path, and the submodule is listed. The bytes git printed are
// kept here too. Without a common ancestor the commands end with status 3.
func TestClassifyReadsRealGitOutput(t *testing.T) {
	w := newWorld(t)
	path, digest := listingPolicy(t, w)
	repo := filepath.Join(w.other, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string { t.Helper(); return fixtureGit(t, w.git, repo, gitEnv(), args...) }
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(repo, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "--quiet", "--object-format=sha1", "--initial-branch=develop")
	git("config", "diff.renames", "copies")
	git("config", "core.abbrev", "7")
	write("docs/a.md", "a\n")
	write("tools/owner-only/guide.md", "a guide that moves\n")
	write(".gitmodules", "[submodule \"sub\"]\n\tpath = docs/sub.md\n\turl = ./sub\n\tignore = all\n")
	git("add", "-A")
	git("commit", "--quiet", "--no-gpg-sign", "-m", "base")
	git("checkout", "--quiet", "-b", "feature/topic")
	write("docs/a.md", "a\nmore\n")
	write("scripts/run.sh", "echo run\n")
	git("mv", "tools/owner-only/guide.md", "docs/guide.md")
	git("add", "-A")
	git("update-index", "--add", "--cacheinfo", "160000,"+strings.Repeat("ab", 20)+",docs/sub.md")
	git("commit", "--quiet", "--no-gpg-sign", "-m", "the feature")
	// The target moves on: the merge base is not its tip.
	git("checkout", "--quiet", "develop")
	write("src/later.go", "package later\n")
	git("add", "-A")
	git("commit", "--quiet", "--no-gpg-sign", "-m", "later")
	git("replace", "feature/topic", "develop~1")
	git("checkout", "--quiet", "--orphan", "unrelated")
	git("commit", "--quiet", "--no-gpg-sign", "-m", "no common ancestor")
	git("checkout", "--quiet", "develop")

	listing := func(tip string) (*exec.Cmd, string, error) {
		script := strings.NewReplacer("BASE", "develop", "TIP", tip, "FILE.raw", "feature.raw").Replace(documentedListing(t))
		cmd := exec.Command("/bin/sh", "-c", script)
		cmd.Dir, cmd.Env = repo, gitEnv()
		msg, err := cmd.CombinedOutput()
		return cmd, script + "\n" + string(msg), err
	}
	for _, tip := range []string{"unrelated", "no-such-branch"} {
		if cmd, msg, err := listing(tip); err == nil || cmd.ProcessState.ExitCode() != exitFailed {
			t.Errorf("tip %s: %v, want exit status 3\n%s", tip, err, msg)
		}
	}
	if _, msg, err := listing("feature/topic"); err != nil {
		t.Fatalf("%v: %s", err, msg)
	}
	made, err := os.ReadFile(filepath.Join(repo, "feature.raw"))
	if err != nil {
		t.Fatal(err)
	}
	const printed = ":100644 100644 78981922613b2afb6025042ff6bd878ac1994e85 d49c2e721b44b101b9b65c1e2847063a0f0c53b9 M\x00docs/a.md\x00" +
		":000000 100644 0000000000000000000000000000000000000000 0942076558674d9fd6d34fbc1f60ee8619fe71b6 A\x00docs/guide.md\x00" +
		":000000 160000 0000000000000000000000000000000000000000 abababababababababababababababababababab A\x00docs/sub.md\x00" +
		":000000 100644 0000000000000000000000000000000000000000 5bd7bd58778e6f16e1d1c147693b9abb354ecf34 A\x00scripts/run.sh\x00" +
		":100644 000000 0942076558674d9fd6d34fbc1f60ee8619fe71b6 0000000000000000000000000000000000000000 D\x00tools/owner-only/guide.md\x00"
	if string(made) != printed {
		t.Errorf("git printed %q, want %q", made, printed)
	}
	offList := "not on the project's ordinary list"
	want := "Policy digest: " + digest + "\n" + ownersHeading +
		"  submodule (a submodule entry fetches and runs other code): docs/sub.md\n" +
		"  exec-config (scripts the build and the tools run; " + offList + "): scripts/run.sh\n" +
		"  exec-config (project addition; " + offList + "): tools/owner-only/guide.md\n" +
		"Listed: 3 of 5 changed paths\n"
	for name, input := range map[string]string{"what git made now": string(made), "the bytes kept here": printed} {
		if code, out, errb := classifyRaw(strings.NewReader(input), "--policy", path); code != exitRefused || out != want || errb != "" {
			t.Errorf("%s: exit %d\n%s\n%s\nwant\n%s", name, code, out, errb, want)
		}
	}

	// The guide gives the same commands, and their words are those of the
	// review's own listing, which stand in the source of internal/intake.
	guide, err := os.ReadFile(filepath.Join("..", "..", "docs", "lead-intake.md"))
	if err != nil {
		t.Fatal(err)
	}
	flat := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	if !strings.Contains(flat(string(guide)), flat(documentedListing(t))) {
		t.Errorf("the guide does not give the commands of the usage:\n%s", documentedListing(t))
	}
	if words := "git --no-replace-objects " + strings.Join(diffTreeArgs, " ") + ` "$M" "$T"`; !strings.Contains(flat(strings.ReplaceAll(documentedListing(t), "\\\n", " ")), words) {
		t.Errorf("the usage does not give %q", words)
	}
	source, err := os.ReadFile(filepath.Join("..", "..", "internal", "intake", "changes.go"))
	if err != nil {
		t.Fatal(err)
	}
	if words := `"` + strings.Join(diffTreeArgs, `", "`) + `", base, tip,`; !strings.Contains(flat(string(source)), words) {
		t.Errorf("the review's own listing does not have the words %s", words)
	}
}

// TestClassifyStartsNothing: classify works with empty dependencies, so with
// no git, no loader and no runner, and with an empty PATH.
func TestClassifyStartsNothing(t *testing.T) {
	w := newWorld(t)
	path, _ := listingPolicy(t, w)
	t.Setenv("PATH", "")
	t.Chdir(w.other)
	code, out, errb := classifyRaw(strings.NewReader(rawRecord("000000", "100644", "A", "docs/a.md")),
		"--policy", filepath.Base(path), "--records", w.records)
	if code != exitOK || errb != "" || !strings.HasSuffix(out, "\nListed: 0 of 1 changed paths; 0 intake records of another policy\n") {
		t.Errorf("exit %d\n%s\n%s", code, out, errb)
	}
	if entries, _ := os.ReadDir(w.records); len(entries) != 0 {
		t.Errorf("classify left %d files in the records folder", len(entries))
	}
}
