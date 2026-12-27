package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ataniq/internal/exchange/gitenv"
	"ataniq/internal/mirror"
)

const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func call(args ...string) (status int, stdout, stderr string) {
	var out, errs bytes.Buffer
	status = run(context.Background(), args, &out, &errs)
	return status, out.String(), errs.String()
}

// TestWords: a command takes fixed words and full commit ids, and nothing else
// is looked at when a call is wrong.
func TestWords(t *testing.T) {
	for _, words := range [][]string{{"check"}, {"push"}, {"push", "again", commit}, {"verdict"}, {"verdict", commit}, {"status"}, {"status", commit}} {
		if parse(words) == nil {
			t.Errorf("%q is refused", words)
		}
	}
	for _, words := range [][]string{
		{""}, {"Push"}, {"send"}, {"push", "--force"}, {"push", "-f"}, {"push", "origin"}, {"push", "develop"}, {"push", commit},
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
	for _, args := range [][]string{nil, {"check"}, {"--settings"}, {"--settings", "/x"}, {"--config", "/x", "check"}} {
		if status, out, errs := call(args...); status != exitUsage || out != "" || errs != usage {
			t.Errorf("%q: status %d, %q, %q", args, status, out, errs)
		}
	}
	if status, out, _ := call("--help"); status != exitOK || out != usage {
		t.Errorf("--help: status %d", status)
	}
}

func TestRun(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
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
	text := strings.ReplaceAll(`{"version":1,"project":"demo","role":"lead","mirror":"DIR/mirrors/demo.git",
"github":{"owner":"example","name":"demo"},"remote":"git@github.com:example/demo.git","deploy_key":"DIR/key",
"known_hosts":"DIR/known_hosts","token_file":"DIR/token","journal":"DIR/journal","acceptance":"DIR/acceptance.json",
"judged_paths":[],"workflow":"ci.yml","jobs":["suite"],"secret_scan":{"command":["/bin/false"],"report":"list"},
"name_scan":{"command":["/bin/false"],"report":"list"}}`, "DIR", dir)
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
