package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/intake/policy"
	"ataniq/internal/mirror"
)

const (
	commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	nonce  = "7d1f0c52a9e84b36a5c3e2f10b9d8e76"
)

func call(args ...string) (status int, stdout, stderr string) {
	var out, errs bytes.Buffer
	status = runWith(context.Background(), args, &out, &errs, policyOfTest)
	return status, out.String(), errs.String()
}

// policyOfTest reads a policy that is not a file of root.
func policyOfTest(path string) (*policy.Policy, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return policy.Parse(data)
}

// TestWords: a command takes fixed words and full commit ids, and nothing else
// is looked at when a call is wrong.
func TestWords(t *testing.T) {
	for _, words := range [][]string{{"check"}, {"push"}, {"push", nonce}, {"push", "again", commit}, {"verdict"}, {"verdict", commit}, {"status"}, {"status", commit}} {
		if parse(words) == nil {
			t.Errorf("%q is refused", words)
		}
	}
	for _, words := range [][]string{
		{""}, {"Push"}, {"send"}, {"push", "--force"}, {"push", "-f"}, {"push", "origin"}, {"push", "develop"}, {"push", commit},
		{"push", nonce[1:]}, {"push", nonce + "a"},
		{"push", strings.ToUpper(nonce)}, {"push", nonce, nonce}, {"push", "again", nonce}, {"check", nonce}, {"verdict", nonce}, {"status", nonce}, {nonce},
		{"push", "again"}, {"push", "again", "HEAD"}, {"push", "again", commit, commit}, {"push", "again", "again", commit}, {"again", commit},
		{"push again", commit}, {"check", commit}, {"verdict", "HEAD"}, {"verdict", commit[:39]}, {"verdict", commit + "a"},
		{"verdict", strings.Repeat("a", 64)}, {"status", "all"}, {"verdict", commit, commit},
	} {
		if parse(words) != nil {
			t.Errorf("%q is accepted", words)
		}
		if status, out, errs := call(append([]string{"--settings", "/nowhere/settings.json"}, words...)...); status != exitUsage || out != "" || errs != usage {
			t.Errorf("%q: status %d, %q, %q", words, status, out, errs)
		}
	}
	for _, args := range [][]string{nil, {"check"}, {"--settings"}, {"--settings", "/x"}, {"--config", "/x", "check"},
		{"--settings", "/x", "--results"}, {"--settings", "/x", "--results", "/y"}, {"--settings", "/x", "push", "--results", "/y"},
		{"--results", "/y", "--settings", "/x", "push"}, {"--settings", "/x", "--results", "/y", "check"},
		{"--settings", "/x", "--results", "/y", "status"}, {"--settings", "/x", "--results", "/y", "status", commit},
		{"--settings", "/x", "--results", "/y", "--results", "/y", "push"}, {"--settings", "/x", "--results", "/y", "push", commit}} {
		if status, out, errs := call(args...); status != exitUsage || out != "" || errs != usage {
			t.Errorf("%q: status %d, %q, %q", args, status, out, errs)
		}
	}
	if status, out, _ := call("--help"); status != exitOK || out != usage {
		t.Errorf("--help: status %d", status)
	}
}

// bench makes a mirror, a journal folder and the text of a settings file.
func bench(t *testing.T) (dir, text string, write func(name, text string) string) {
	t.Helper()
	dir = t.TempDir()
	write = func(name, text string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	git, err := gitenv.Find()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"mirrors", "journal"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := mirror.Create(context.Background(), git, dir+"/mirrors/demo.git"); err != nil {
		t.Fatal(err)
	}
	write("policy.json", `{"version":1,"project":"demo","role":"lead","template_sha256":"`+strings.Repeat("ab", 32)+`",
"fetch":{"max_source":1,"max_staged":1,"max_mirror":1,"timeout_seconds":1},
"screen":{"max_commits":1,"max_blob_bytes":1,"login_names":[],"markers_hex":[]},"ordinary":[],"owner_first":[],"targets":["accepted/*"],
"small":{"max_commits":1,"max_paths":1,"max_patch_bytes":1,"max_file_bytes":1},"gates":[{"name":"test","command":"true"}]}`)
	text = strings.ReplaceAll(`{"version":1,"project":"demo","role":"lead","mirror":"DIR/mirrors/demo.git",
"github":{"owner":"example","name":"demo"},"remote":"git@github.com:example/demo.git","deploy_key":"DIR/key",
"known_hosts":"DIR/known_hosts","token_file":"DIR/token","journal":"DIR/journal","acceptance":"DIR/acceptance.json",
"policy":"DIR/policy.json","judged_paths":[],"workflow":"ci.yml","jobs":["suite"],"delete_merged":true,"secret_scan":{"command":["/bin/false"],"report":"list"},
"name_scan":{"command":["/bin/false"],"report":"list"}}`, "DIR", dir)
	return dir, text, write
}

func TestRun(t *testing.T) {
	dir, text, write := bench(t)
	settings := write("settings.json", text)

	if status, out, errs := call("--settings", settings, "status"); status != exitOK || out != "" || errs != "" {
		t.Errorf("status of nothing: %d %q %q", status, out, errs)
	}
	status, out, errs := call("--settings", settings, "check")
	var o struct{ Word, Time string }
	if err := json.Unmarshal([]byte(out), &o); err != nil || status != exitRefused || o.Word != "no-request" || o.Time == "" ||
		strings.Count(out, "\n") != 1 || errs != "" {
		t.Errorf("check without a request: %d %q %q", status, out, errs)
	}
	if err := os.Chmod(dir+"/journal", 0o755); err != nil {
		t.Fatal(err)
	}
	if status, out, errs := call("--settings", settings, "status"); status != exitStopped || !strings.Contains(out, `"stopped"`) || !strings.Contains(errs, "0700") {
		t.Errorf("an open journal: %d %q %q", status, out, errs)
	}
	bad := write("bad.json", strings.Replace(text, `"version":1`, `"version":1,"\u001b[31mred":1`, 1))
	if status, out, errs := call("--settings", bad, "check"); status != exitUsage || out != "" || strings.ContainsRune(errs, 0x1b) || !strings.Contains(errs, "unknown key") {
		t.Errorf("a bad settings file: %d %q %q", status, out, errs)
	}
}

// TestPolicyOfRoot: the command as main starts it takes an intake policy of
// root only. status reads none.
func TestPolicyOfRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("the files of this test are files of root")
	}
	_, text, write := bench(t)
	settings := write("settings.json", text)
	for word, want := range map[string]int{"check": exitStopped, "push": exitStopped, "status": exitOK} {
		var out, errs bytes.Buffer
		status := run(context.Background(), []string{"--settings", settings, word}, &out, &errs)
		if status != want || strings.Contains(errs.String(), "owned by uid") != (want == exitStopped) {
			t.Errorf("%s: %d %q %q", word, status, out.String(), errs.String())
		}
	}
}

// TestResultsOption: a wrong folder is a wrong call and nothing is done, and a
// result that cannot be written is told on standard error, with status 3.
func TestResultsOption(t *testing.T) {
	dir, text, write := bench(t)
	results := dir + "/results"
	if err := os.Mkdir(results, 0o755); err != nil {
		t.Fatal(err)
	}
	// The secret scanner finds something, so the program never asks GitHub.
	scanner := write("scan", "#!/bin/sh\ncat >/dev/null\necho '[1]'\n")
	if err := os.Chmod(scanner, 0o700); err != nil {
		t.Fatal(err)
	}
	settings := write("settings.json", strings.Replace(text, "/bin/false", scanner, 1))
	git := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"--git-dir", dir + "/mirrors/demo.git"}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=Lead", "GIT_COMMITTER_NAME=Lead",
			"GIT_AUTHOR_EMAIL=lead@example.invalid", "GIT_COMMITTER_EMAIL=lead@example.invalid"}
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %q: %v", args, err)
		}
		return strings.TrimSpace(string(out))
	}
	blob := func(text string) string { t.Helper(); return git(text, "hash-object", "-w", "--stdin") }
	id := git("work", "commit-tree", "-F", "-", git("100644 blob "+blob("x")+"\tx\n", "mktree"))
	git("", "update-ref", "refs/leads/lead/heads/feature/one", id)
	ask := func(nonce string) {
		t.Helper()
		request := blob(`{"version":1,"nonce":"` + nonce + `","kind":"push-feature","branch":"feature/one","old":"none","new":"` + id + `"}`)
		folder := git("100644 blob "+request+"\t"+nonce+".json\n", "mktree")
		git("", "update-ref", "refs/leads/lead/heads/ataniq/requests", git("ask", "commit-tree", "-F", "-", git("040000 tree "+folder+"\tr\n", "mktree")))
	}
	ask(strings.Repeat("a", 32))

	for _, folder := range []string{results, "results", "", dir + "/none"} {
		if status, out, errs := call("--settings", settings, "--results", folder, "push"); status != exitUsage || out != "" || strings.Count(errs, "\n") != 1 {
			t.Errorf("the folder %q: %d %q %q", folder, status, out, errs)
		}
	}
	if _, err := os.Lstat(dir + "/journal/journal.jsonl"); err == nil {
		t.Error("a wrong call wrote the journal")
	}
	if err := os.Chmod(results, 0o700); err != nil {
		t.Fatal(err)
	}
	if status, out, errs := call("--settings", settings, "--results", results, "push"); status != exitRefused || !strings.Contains(out, `"secret-found"`) || errs != "" {
		t.Errorf("push: %d %q %q", status, out, errs)
	}
	files, err := os.ReadDir(results)
	if err != nil || len(files) != 1 {
		t.Fatalf("files %v %v", files, err)
	}
	if status, _, errs := call("--settings", settings, "--results", results, "verdict"); status != exitRefused || errs != "" {
		t.Errorf("verdict: %d %q", status, errs)
	}

	ask(strings.Repeat("b", 32))
	t.Cleanup(func() { os.Chmod(results, 0o700) })
	write("scan", "#!/bin/sh\ncat >/dev/null\nchmod 500 '"+results+"'\necho '[1]'\n")
	status, out, errs := call("--settings", settings, "--results", results, "push")
	if status != exitStopped || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"secret-found"`) ||
		strings.Count(errs, "\n") != 1 || !strings.Contains(errs, "the result of scan was not written") {
		t.Errorf("a folder that refuses: %d %q %q", status, out, errs)
	}
	if status, out, errs := call("--settings", settings, "push"); status != exitRefused || !strings.Contains(out, `"noted":true`) || errs != "" {
		t.Errorf("the repeat without the option: %d %q %q", status, out, errs)
	}
}
