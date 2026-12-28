package gitenv

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func testToken() string { return "only-for-the-push" }

const (
	idA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	idB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// tail returns the arguments after the -c settings, and the settings.
func tail(argv []string) (keys, rest []string) {
	i := 1
	for ; i+1 < len(argv) && argv[i] == "-c"; i += 2 {
		keys = append(keys, argv[i+1])
	}
	return keys, argv[i:]
}

func TestRemoteCommandsHaveOneForm(t *testing.T) {
	g := Git{Path: "/usr/bin/git"}
	read, err := g.LsRemote("/srv/w.git", "https://github.com/example/demo.git", "refs/heads/develop", "refs/heads/feature/a")
	if err != nil {
		t.Fatal(err)
	}
	keys, rest := tail(read.Argv)
	if want := append(settings([]string{"https"}), httpSettings...); !reflect.DeepEqual(keys, want) {
		t.Errorf("settings of a read\n got  %q\n want %q", keys, want)
	}
	if want := []string{"--git-dir=/srv/w.git", "ls-remote", "--quiet", "--refs", "--end-of-options",
		"https://github.com/example/demo.git", "refs/heads/develop", "refs/heads/feature/a"}; !reflect.DeepEqual(rest, want) {
		t.Errorf("ls-remote = %q", rest)
	}
	fetch, err := g.FetchRemote("/srv/w.git", "https://github.com/example/demo.git", "refs/heads/develop", "refs/remote/develop")
	if err != nil {
		t.Fatal(err)
	}
	if _, rest := tail(fetch.Argv); rest[len(rest)-1] != "refs/heads/develop:refs/remote/develop" || !slices.Contains(rest, "--no-tags") {
		t.Errorf("fetch = %q", rest)
	}
	push, err := g.PushCommit("/srv/w.git", "https://github.com/example/demo.git", testToken,
		"refs/heads/feature/a", idA, idB)
	if err != nil {
		t.Fatal(err)
	}
	keys, rest = tail(push.Argv)
	if want := []string{"--git-dir=/srv/w.git", "push", "--porcelain", "--no-verify", "--no-follow-tags", "--no-signed",
		"--no-recurse-submodules", "--force-with-lease=refs/heads/feature/a:" + idA, "--end-of-options",
		"https://github.com/example/demo.git", idB + ":refs/heads/feature/a"}; !reflect.DeepEqual(rest, want) {
		t.Errorf("push\n got  %q\n want %q", rest, want)
	}
	if want := slices.Concat(settings([]string{"https"}), httpSettings, []string{"push.followTags=false", "push.gpgSign=false"}); !slices.Equal(keys, want) {
		t.Error("wrong push settings")
	}
	expected := g.Env(Cmd{GitDir: "/srv/w.git"})
	for i, kv := range expected {
		if strings.HasPrefix(kv, "GIT_ALLOW_PROTOCOL=") {
			expected[i] = "GIT_ALLOW_PROTOCOL=https"
		}
	}
	if !slices.Equal(read.Env, expected) || !slices.Equal(fetch.Env, expected) {
		t.Error("unexpected environment on a read")
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + testToken()))
	expected = append(expected, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.https://github.com/example/demo.git.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic "+basic)
	if !slices.Equal(push.Env, expected) {
		t.Error("wrong header or environment")
	}
	for _, r := range []Remote{read, fetch, push} {
		for _, arg := range r.Argv {
			if strings.Contains(arg, testToken()) || strings.Contains(arg, basic) || strings.Contains(arg, "Authorization") {
				t.Error("credential in argv")
			}
		}
	}
	created, err := g.PushCommit("/srv/w.git", "https://github.com/example/demo.git", testToken, "refs/heads/a", "", idB)
	if err != nil || !slices.Contains(created.Argv, "--force-with-lease=refs/heads/a:") {
		t.Errorf("a new branch: %v %q", err, created.Argv)
	}
	gone, err := g.DeleteFeature("/srv/w.git", "https://github.com/example/demo.git", testToken, "refs/heads/feature/a", idA)
	if err != nil {
		t.Fatal(err)
	}
	// It is the push command with nothing before the colon.
	want := slices.Clone(push.Argv)
	want[len(want)-1] = ":refs/heads/feature/a"
	if !reflect.DeepEqual(gone.Argv, want) || !reflect.DeepEqual(gone.Env, push.Env) {
		t.Errorf("deletion\n got  %q\n want %q", gone.Argv, want)
	}
}

func TestRemoteCommandsRefuse(t *testing.T) {
	g := Git{Path: "/usr/bin/git"}
	const good, remote = "https://github.com/example/demo.git", "git@github.com:example/demo.git"
	for _, url := range []string{"", "http://github.com/a/b", "https://user@github.com/a/b", "https://github.com:1/a/b",
		"https://github.com/a/../b", "https://github.com/a?b", "https://github.com/a%2fb", "ext::sh -c x", "--upload-pack=x",
		"/srv/r.git", "file://host/a", "ssh://github.com/a/b", remote, good + "\n"} {
		if _, err := g.PushCommit("/srv/w.git", url, testToken, "refs/heads/a", idA, idB); err == nil {
			t.Errorf("PushCommit accepts %q", url)
		}
		if _, err := g.LsRemote("/srv/w.git", url, "refs/heads/a"); err == nil {
			t.Errorf("LsRemote accepts %q", url)
		}
		if _, err := g.FetchRemote("/srv/w.git", url, "refs/heads/a", "refs/x/a"); err == nil {
			t.Errorf("FetchRemote accepts %q", url)
		}
	}
	for _, ref := range []string{"", "develop", "refs/heads/", "refs/heads/a b", "refs/heads/*", "refs/heads/-a", "refs/heads/a..b",
		"refs/heads/.a", "refs/heads/a.lock", "refs/heads/a.", "+refs/heads/a", "refs/heads/a:refs/heads/b", "refs//a", "refs/heads/a\n"} {
		if _, err := g.LsRemote("/srv/w.git", good, ref); err == nil {
			t.Errorf("LsRemote accepts the ref %q", ref)
		}
		if _, err := g.FetchRemote("/srv/w.git", good, ref, "refs/x/a"); err == nil {
			t.Errorf("FetchRemote accepts the source %q", ref)
		}
		if _, err := g.FetchRemote("/srv/w.git", good, "refs/heads/a", ref); err == nil {
			t.Errorf("FetchRemote accepts the target %q", ref)
		}
		if _, err := g.PushCommit("/srv/w.git", good, testToken, ref, idA, idB); err == nil {
			t.Errorf("PushCommit accepts the ref %q", ref)
		}
	}
	if _, err := g.LsRemote("/srv/w.git", good); err == nil {
		t.Error("LsRemote accepts no ref")
	}
	if _, err := g.LsRemote("w.git", good, "refs/heads/a"); err == nil {
		t.Error("LsRemote accepts a relative repository")
	}
	if _, err := (Git{}).LsRemote("/srv/w.git", good, "refs/heads/a"); err == nil {
		t.Error("LsRemote accepts a Git without a path")
	}
	for name, f := range map[string]func() (Remote, error){
		"no token": func() (Remote, error) { return g.PushCommit("/srv/w.git", good, nil, "refs/heads/a", idA, idB) },
		"empty token": func() (Remote, error) {
			return g.PushCommit("/srv/w.git", good, func() string { return "" }, "refs/heads/a", idA, idB)
		},
		"a tag": func() (Remote, error) { return g.PushCommit("/srv/w.git", good, testToken, "refs/tags/a", idA, idB) },
		"a name for a commit": func() (Remote, error) {
			return g.PushCommit("/srv/w.git", good, testToken, "refs/heads/a", idA, "HEAD")
		},
		"no commit": func() (Remote, error) { return g.PushCommit("/srv/w.git", good, testToken, "refs/heads/a", idA, "") },
		"a name for the old": func() (Remote, error) {
			return g.PushCommit("/srv/w.git", good, testToken, "refs/heads/a", "develop", idB)
		},
	} {
		if r, err := f(); err == nil {
			t.Errorf("PushCommit accepts %s: %q", name, r.Argv)
		}
	}
	for _, ref := range []string{"", "develop", "feature/a", "refs/heads/develop", "refs/heads/master", "refs/heads/release/1", "refs/heads/feature",
		"refs/heads/feature/", "refs/heads/feature/a/b", "refs/heads/feature/*", "refs/heads/feature/a b", "refs/heads/feature/a..b",
		"refs/heads/feature/../develop", "refs/heads/feature/-a", "refs/heads/feature/a.lock", "refs/heads/feature/a\n", "+refs/heads/feature/a",
		"refs/heads/feature/a:refs/heads/develop", ":refs/heads/develop", "refs/tags/feature/a", "refs/heads/Feature/a"} {
		if r, err := g.DeleteFeature("/srv/w.git", good, testToken, ref, idA); err == nil {
			t.Errorf("DeleteFeature accepts the ref %q: %q", ref, r.Argv)
		}
	}
	for name, f := range map[string]func() (Remote, error){
		"an ssh remote": func() (Remote, error) {
			return g.DeleteFeature("/srv/w.git", remote, testToken, "refs/heads/feature/a", idA)
		},
		"no token": func() (Remote, error) { return g.DeleteFeature("/srv/w.git", good, nil, "refs/heads/feature/a", idA) },
		"no commit": func() (Remote, error) {
			return g.DeleteFeature("/srv/w.git", good, testToken, "refs/heads/feature/a", "")
		},
		"a name for the commit": func() (Remote, error) {
			return g.DeleteFeature("/srv/w.git", good, testToken, "refs/heads/feature/a", "HEAD")
		},
		"a relative repository": func() (Remote, error) { return g.DeleteFeature("w.git", good, testToken, "refs/heads/feature/a", idA) },
	} {
		if r, err := f(); err == nil {
			t.Errorf("DeleteFeature accepts %s: %q", name, r.Argv)
		}
	}
	// The general builder still knows no remote.
	for _, c := range []Cmd{
		{GitDir: "/srv/w.git", Args: []string{"push", remote}},
		{GitDir: "/srv/w.git", Args: []string{"ls-remote", good}},
		{GitDir: "/srv/w.git", Args: []string{"fetch", good}, Protocols: []string{"https"}},
	} {
		if _, err := g.Argv(c); err == nil {
			t.Errorf("Argv accepts %q", c.Args)
		}
	}
}

// TestRemoteCommandsWithGit runs the four commands with the installed git.
func TestRemoteCommandsWithGit(t *testing.T) {
	g := needGit(t)
	env := fixtureEnv(t)
	far := bare(t, g)
	src := source(t, g)
	first := strings.TrimSpace(fixture(t, g, env, src, "rev-parse", "HEAD"))
	fixture(t, g, env, src, "commit", "--allow-empty", "-m", "second")
	second := strings.TrimSpace(fixture(t, g, env, src, "rev-parse", "HEAD"))
	fixture(t, g, env, src, "push", far, first+":refs/heads/develop", first+":refs/tags/v1")
	work := bare(t, g)
	do := func(r Remote, err error) (string, error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return run(r.Argv, r.Env, "/", "")
	}
	out, err := do(g.LsRemote(work, "file://"+far, "refs/heads/develop", "refs/heads/none"))
	if err != nil || out != first+"\trefs/heads/develop\n" {
		t.Fatalf("ls-remote: %v %q", err, out)
	}
	if out, err := do(g.FetchRemote(work, "file://"+far, "refs/heads/develop", "refs/far/develop")); err != nil {
		t.Fatalf("fetch: %v %q", err, out)
	}
	if out := fixture(t, g, env, work, "for-each-ref", "--format=%(objectname) %(refname)"); out != first+" refs/far/develop" {
		t.Fatalf("refs after the fetch: %q", out)
	}

	push := func(ref, old, id string) (string, error) {
		return do(g.PushCommit(src+"/.git", "file://"+far, testToken, ref, old, id))
	}
	if out, err := push("refs/heads/develop", second, second); err == nil {
		t.Fatalf("a push with a stale lease succeeds: %q", out)
	}
	if out, err := push("refs/heads/develop", "", second); err == nil {
		t.Fatalf("a push that wants no branch succeeds on one: %q", out)
	}
	if out, err := push("refs/heads/develop", first, second); err != nil {
		t.Fatalf("push: %v %q", err, out)
	}
	if out, err := push("refs/heads/new", "", first); err != nil {
		t.Fatalf("push of a new branch: %v %q", err, out)
	}
	if out := fixture(t, g, env, far, "for-each-ref", "--format=%(objectname) %(refname)"); out !=
		second+" refs/heads/develop\n"+first+" refs/heads/new\n"+first+" refs/tags/v1" {
		t.Fatalf("refs after the pushes: %q", out)
	}
	fixture(t, g, env, src, "push", far, first+":refs/heads/feature/a", second+":refs/heads/feature/a2")
	drop := func(old string) (string, error) {
		return do(g.DeleteFeature(src+"/.git", "file://"+far, testToken, "refs/heads/feature/a", old))
	}
	if out, err := drop(second); err == nil {
		t.Fatalf("a deletion with a stale lease succeeds: %q", out)
	}
	if out, err := drop(first); err != nil {
		t.Fatalf("deletion: %v %q", err, out)
	}
	if out := fixture(t, g, env, far, "for-each-ref", "--format=%(objectname) %(refname)"); out !=
		second+" refs/heads/develop\n"+second+" refs/heads/feature/a2\n"+first+" refs/heads/new\n"+first+" refs/tags/v1" {
		t.Fatalf("refs after the deletion: %q", out)
	}
}

func TestPushConfig(t *testing.T) {
	g := needGit(t)
	dir := bare(t, g)
	url := "https://github.com/example/demo.git"
	push := func() (Remote, error) { return g.PushCommit(dir, url, testToken, "refs/heads/develop", idA, idB) }
	config := filepath.Join(dir, "config")
	if err := os.WriteFile(config, []byte("[http]\n extraHeader = X-Foreign: yes\n[credential]\n helper = store\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := push(); err == nil {
		t.Fatal("accepted local config")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"commondir", "config.worktree"} {
		p := filepath.Join(dir, name)
		if err := os.Symlink("missing", p); err != nil {
			t.Fatal(err)
		}
		if _, err := push(); err == nil {
			t.Fatal("accepted " + name)
		}
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	cmd, err := push()
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{url, url + "2", "https://github.com/other/demo.git", "https://example.com/example/demo.git"} {
		out, err := run([]string{g.Path, "--git-dir=" + dir, "config", "--get-urlmatch", "http.extraHeader", target}, cmd.Env, "/", "")
		if target == url {
			if err != nil || !strings.HasPrefix(out, "Authorization: Basic ") {
				t.Fatal("missing header for repository")
			}
		} else if err == nil || out != "" {
			t.Error("header for another URL")
		}
	}
	local, err := g.PushCommit(dir, "file:///srv/demo.git", testToken, "refs/heads/a", idA, idB)
	if err != nil || !slices.Equal(local.Env, g.Env(Cmd{GitDir: dir, Protocols: []string{"file"}})) {
		t.Error("file push has a login")
	}
}
