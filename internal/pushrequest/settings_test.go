package pushrequest

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// sampleSettings are good settings whose files lie in dir. It makes no file.
func sampleSettings(dir string) Settings {
	s := Settings{Version: 1, Project: "demo", Role: "lead", Mirror: dir + "/mirrors/demo.git", Remote: "git@github.com:example/demo.git",
		DeployKey: dir + "/key", KnownHosts: dir + "/known_hosts", TokenFile: dir + "/token", Journal: dir + "/journal",
		Acceptance: dir + "/acceptance.json", Policy: dir + "/policy.json", JudgedPaths: []string{"scripts/publish.sh"}, Workflow: "ci.yml", Jobs: []string{"suite", "tags"},
		SecretScan: Scanner{Command: []string{dir + "/scan-secret"}, Report: reportFindings},
		NameScan:   Scanner{Command: []string{dir + "/scan-name"}, Report: reportList}}
	s.GitHub.Owner, s.GitHub.Name = "example", "demo"
	return s
}

// put writes a file with exactly this mode, whatever was there.
func put(t *testing.T, path, text string, mode os.FileMode) {
	t.Helper()
	os.Remove(path)
	if err := os.WriteFile(path, []byte(text), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	sample := sampleSettings(dir)
	data, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	// The optional number is left out, as its zero is not a value of the file.
	good := strings.Replace(string(data), `"mirror_owner":null,`, "", 1)
	path := dir + "/settings.json"
	put(t, path, good, 0o644)
	s, err := LoadSettings(path)
	if err != nil || s.Remote != sample.Remote || s.MirrorOwner != nil {
		t.Fatalf("LoadSettings: %v %+v", err, s)
	}
	for _, tc := range []struct{ old, new string }{
		{`{"version":1`, `{"version":2`},
		{`{`, `{"force":true,`},
		{`{`, `{"version":1,`},
		{`"project":"demo"`, `"project":"other"`},
		{`"role":"lead"`, `"role":"le/ad"`},
		{`"owner":"example"`, `"owner":"someone"`},
		{`git@github.com:example/demo.git`, `git@example.com:example/demo.git`},
		{`git@github.com:example/demo.git`, `https://github.com/example/demo.git`},
		{`git@github.com:example/demo.git`, `-oProxyCommand=x`},
		{dir + `/key`, `key`},
		{dir + `/key`, dir + `/a b`},
		{dir + `/known_hosts`, dir + `/%h`},
		{dir + `/token`, dir + `/../token`},
		{`"workflow":"ci.yml"`, `"workflow":"../ci.yml"`},
		{`"workflow":"ci.yml"`, `"workflow":"ci"`},
		{`["suite","tags"]`, `[]`},
		{`["suite","tags"]`, `["suite","suite"]`},
		{`["scripts/publish.sh"]`, `["../x"]`},
		{`["scripts/publish.sh"]`, `["a//b"]`},
		{`["scripts/publish.sh"]`, `[""]`},
		{`["scripts/publish.sh"]`, `["/"]`},
		{`["scripts/publish.sh"]`, `["[ab]"]`},
		{`["scripts/publish.sh"]`, `["x","y","x"]`},
		{`["scripts/publish.sh"]`, `["` + strings.Repeat("x", 256) + `"]`},
		{`["scripts/publish.sh"]`, `null`},
		{`"policy":"` + dir + `/policy.json",`, ``},
		{dir + `/policy.json`, `policy.json`},
		{dir + `/policy.json`, dir + `/./policy.json`},
		{`"delete_merged":false,`, ``},
		{`"delete_merged":false`, `"delete_merged":null`},
		{`"delete_merged":false`, `"delete_merged":"true"`},
		{`"delete_merged":false`, `"delete_merged":1`},
		{`"report":"list"`, `"report":"text"`},
		{dir + `/scan-name`, `scan-name`},
		{`"acceptance"`, `"Acceptance"`},
	} {
		if !strings.Contains(good, tc.old) {
			t.Fatalf("the case %q changes nothing", tc.old)
		}
		put(t, path, strings.Replace(good, tc.old, tc.new, 1), 0o600)
		if _, err := LoadSettings(path); err == nil {
			t.Errorf("%q for %q is accepted", tc.new, tc.old)
		}
	}
	put(t, path, good, 0o620)
	if _, err := LoadSettings(path); err == nil {
		t.Error("a file that the group can write is accepted")
	}
	put(t, path, good, 0o600)
	if err := os.Symlink("settings.json", dir+"/link.json"); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadSettings(dir + "/link.json"); err == nil {
		t.Error("a link is accepted")
	}
	if _, err := LoadSettings("settings.json"); err == nil {
		t.Error("a relative path is accepted")
	}
	if got := sample.readURL(); got != "https://github.com/example/demo.git" {
		t.Errorf("readURL = %q", got)
	}
}

func noon() time.Time { return time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC) }

func TestJournal(t *testing.T) {
	const id = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const nonce = "7d1f0c52a9e84b36a5c3e2f10b9d8e76"
	settings := sampleSettings(t.TempDir())
	intent := entry{Event: evPushIntent, Nonce: nonce, Blob: "b1", Kind: KindFeature, Branch: "feature/a", Old: noneID, New: id}
	dir := t.TempDir()
	settings.Journal = dir
	if _, err := openJournal(settings, true, noon); err == nil {
		t.Fatal("a folder that others can open is accepted")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	open := func(writable bool) *journal {
		t.Helper()
		j, err := openJournal(settings, writable, noon)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	name := dir + "/" + journalName
	size := func() int64 {
		t.Helper()
		fi, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Size()
	}
	if err := open(false).note(intent); err == nil {
		t.Fatal("a journal for reading was written")
	}
	j := open(true)
	if err := j.note(intent); err != nil {
		t.Fatal(err)
	}
	if err := j.note(entry{Event: evPushed, Nonce: nonce, Origin: id}); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(name); err != nil || fi.Mode() != 0o600 {
		t.Fatalf("mode %v, %v", fi.Mode(), err)
	}
	before := size()
	for what, bad := range badNonces {
		e := intent
		e.Nonce = bad
		if err := j.note(e); err == nil || size() != before {
			t.Errorf("a nonce with %s is noted", what)
		}
	}
	if err := j.note(entry{Event: evPushed, Nonce: otherNonce}); err == nil {
		t.Error("an end without a beginning is accepted")
	}
	// That line is in the file and every later start stops at it.
	if _, err := openJournal(settings, true, noon); err == nil {
		t.Error("a journal with a line that makes no sense is accepted")
	}
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(string(data), "\n")
	whole := lines[0] + lines[1]

	// A line that a crash cut off is left out, and removed under the lock.
	if err := os.WriteFile(name, []byte(whole+`{"v":1,"ti`), 0o600); err != nil {
		t.Fatal(err)
	}
	cut := size()
	if r := open(false).state.byNonce[nonce]; !r.pushed || r.open || size() != cut {
		t.Fatalf("state %+v, size %d", r, size())
	}
	j = open(true)
	if size() != int64(len(whole)) {
		t.Fatalf("size %d, want %d", size(), len(whole))
	}
	if err := j.note(entry{Event: evStart, Nonce: nonce, After: 7}); err != nil {
		t.Fatal(err)
	}
	if r := open(false).state.byNonce[nonce]; len(r.starts) != 1 || r.starts[0].after != 7 {
		t.Fatalf("starts %+v", r.starts)
	}

	again := strings.Replace(strings.Replace(lines[0], evPushIntent, evSame, 1), nonce, otherNonce, 1)
	earlier := strings.Replace(again, `"b1"`, `"b1","earlier":"`+nonce+`"`, 1)
	if err := os.WriteFile(name, []byte(whole+earlier), 0o600); err != nil {
		t.Fatal(err)
	}
	if j := open(false); j.state.byNonce[otherNonce].same != j.state.byNonce[nonce] || len(j.state.openDevelop()) != 0 {
		t.Error("a repeat of a push is not taken as one")
	}
	merge := strings.Replace(strings.Replace(lines[0], KindFeature, KindDevelop, 1), "feature/a", "develop", 1)
	for what, text := range map[string]string{
		"a line in the middle that is no line": lines[0] + "x\n" + lines[1],
		"an empty line":                        lines[0] + "\n" + lines[1],
		"another version":                      strings.Replace(whole, `"v":1`, `"v":2`, 1),
		"a nonce with two requests":            lines[0] + strings.Replace(lines[0], `"b1"`, `"b2"`, 1),
		"an unknown event":                     lines[0] + strings.Replace(lines[1], `"pushed"`, `"shoved"`, 1),
		"a nonce of another form":              strings.ReplaceAll(whole, nonce, nonce[1:]),
		"an unknown field":                     strings.Replace(whole, `{`, `{"x":1,`, 1),
		"a run of no start":                    whole + strings.Replace(lines[1], `"pushed"`, `"run"`, 1),
		"a deletion after a feature's push":    whole + strings.Replace(lines[1], `"pushed"`, `"delete-intent"`, 1),
		"a deletion before the merge's push":   merge + strings.Replace(lines[1], `"pushed"`, `"delete-intent"`, 1),
		"a repeat of nothing":                  whole + again,
		"a repeat of an unknown request":       whole + strings.Replace(again, `"b1"`, `"b1","earlier":"`+strings.Repeat("e", 32)+`"`, 1),
		"a repeat of itself":                   whole + strings.Replace(earlier, otherNonce, nonce, 1),
		"a repeat of a push that is not made":  lines[0] + earlier,
		"a repeat for another commit":          whole + strings.Replace(earlier, id, strings.Repeat("c", 40), 1),
		"a repeat for another branch":          whole + strings.Replace(earlier, "feature/a", "feature/b", 1),
		"a repeat of another kind":             whole + strings.Replace(earlier, KindFeature, KindDevelop, 1),
	} {
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := openJournal(settings, true, noon); err == nil {
			t.Errorf("%s is accepted", what)
		}
	}
}

func TestLock(t *testing.T) {
	path := t.TempDir() + "/lock"
	free, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(path); !errors.Is(err, errBusy) {
		t.Fatalf("the second lock: %v", err)
	}
	free()
	free, err = lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	free()
	if err := os.Symlink("lock", path+"2"); err != nil {
		t.Fatal(err)
	}
	if _, err := lockFile(path + "2"); err == nil {
		t.Fatal("a link is taken for the lock")
	}
}

// TestSSHCommand: the command holds what the design asks for and no word that
// ssh would expand.
func TestSSHCommand(t *testing.T) {
	s := sampleSettings("/srv/push")
	argv := s.sshCommand("/usr/bin/ssh")
	if want := []string{"/usr/bin/ssh", "-F", "/dev/null", "-T", "-i", s.DeployKey}; !slices.Equal(argv[:6], want) {
		t.Errorf("begins %q", argv[:6])
	}
	for _, a := range argv {
		if strings.ContainsAny(a, "%~$\"' ") {
			t.Errorf("%q can be read as more than one word or path", a)
		}
	}
}
