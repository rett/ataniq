package screen

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"ataniq/internal/exchange/gitenv"
)

// These tests run the installed git on a temporary bare repository, which
// stands for the staging repository. The screen runs through gitenv. The
// fixtures are written with plumbing (hash-object, mktree, commit-tree)
// straight into the repository, so that a tree can hold names that the index
// refuses. The environment of the fixture commands is explicit, so the
// developer's own git configuration plays no part.

const sampleMarker = "exchange-sample-marker"

func needGit(t *testing.T) gitenv.Git {
	t.Helper()
	g, err := gitenv.Find()
	if err != nil {
		t.Fatalf("these tests need an installed git: %v", err)
	}
	return g
}

// entry is one file of a fixture tree: its mode and its object.
type entry struct{ mode, id string }

// lab is a bare repository with a set of files that the next commit holds.
type lab struct {
	t     *testing.T
	git   gitenv.Git
	dir   string
	files map[string]entry
	cur   string
	clock int64
	// The identity of the next commits, when a test sets it.
	authorName, committerMail string
}

func newLab(t *testing.T) *lab {
	t.Helper()
	l := &lab{t: t, git: needGit(t), dir: t.TempDir(), files: map[string]entry{}, clock: 1_700_000_000}
	l.run(nil, "init", "--quiet", "--bare", l.dir)
	return l
}

func (l *lab) env() []string {
	name := l.authorName
	if name == "" {
		name = "Sample Author"
	}
	mail := l.committerMail
	if mail == "" {
		mail = "committer@example.invalid"
	}
	return []string{
		"PATH=/usr/bin:/bin",
		"HOME=/dev/null",
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=" + name,
		"GIT_AUTHOR_EMAIL=author@example.invalid",
		"GIT_COMMITTER_NAME=Sample Committer",
		"GIT_COMMITTER_EMAIL=" + mail,
		"GIT_AUTHOR_DATE=" + strconv.FormatInt(l.clock, 10) + " +0000",
		"GIT_COMMITTER_DATE=" + strconv.FormatInt(l.clock+1, 10) + " +0000",
	}
}

// run runs the installed git with the fixture environment, in the bare
// repository unless the first argument is "init". Git starts no maintenance of
// its own after the command, which would go on in the background.
func (l *lab) run(stdin []byte, args ...string) string {
	l.t.Helper()
	if args[0] != "init" {
		args = append([]string{"--git-dir=" + l.dir}, args...)
	}
	cmd := exec.Command(l.git.Path, append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	cmd.Dir = "/"
	cmd.Env = l.env()
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		l.t.Fatalf("fixture git %q: %v: %s", args, err, errb.String())
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// blob stores content and returns its id.
func (l *lab) blob(content string) string {
	l.t.Helper()
	return l.run([]byte(content), "hash-object", "-w", "--stdin")
}

func (l *lab) putMode(path, mode, content string) {
	l.t.Helper()
	l.files[path] = entry{mode, l.blob(content)}
}

func (l *lab) put(path, content string)     { l.t.Helper(); l.putMode(path, "100644", content) }
func (l *lab) putExec(path, content string) { l.t.Helper(); l.putMode(path, "100755", content) }
func (l *lab) link(path, target string)     { l.t.Helper(); l.putMode(path, "120000", target) }
func (l *lab) gitlink(path string)          { l.files[path] = entry{"160000", strings.Repeat("ab", 20)} }
func (l *lab) remove(path string)           { delete(l.files, path) }

// tree writes the files as nested trees and returns the top one's id.
func (l *lab) tree(files map[string]entry) string {
	l.t.Helper()
	sub := map[string]map[string]entry{}
	var in bytes.Buffer
	for _, p := range slices.Sorted(maps.Keys(files)) {
		e := files[p]
		if dir, rest, ok := strings.Cut(p, "/"); ok {
			if sub[dir] == nil {
				sub[dir] = map[string]entry{}
			}
			sub[dir][rest] = e
			continue
		}
		typ := "blob"
		if e.mode == "160000" {
			typ = "commit"
		}
		in.WriteString(e.mode + " " + typ + " " + e.id + "\t" + p + "\x00")
	}
	for _, dir := range slices.Sorted(maps.Keys(sub)) {
		in.WriteString("040000 tree " + l.tree(sub[dir]) + "\t" + dir + "\x00")
	}
	return l.run(in.Bytes(), "mktree", "-z", "--missing")
}

// commit writes the files as a commit with msg, on top of the current commit
// or of the given parents, and makes it the current one.
func (l *lab) commit(msg string, parents ...string) string {
	l.t.Helper()
	if parents == nil && l.cur != "" {
		parents = []string{l.cur}
	}
	return l.commitTree(l.tree(l.files), msg, parents...)
}

func (l *lab) commitTree(tree, msg string, parents ...string) string {
	l.t.Helper()
	l.clock += 60
	args := []string{"commit-tree", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	l.cur = l.run([]byte(msg), args...)
	return l.cur
}

// checkout makes a commit the current one and reads its files.
func (l *lab) checkout(c string) {
	l.t.Helper()
	l.files = map[string]entry{}
	out := l.run(nil, "ls-tree", "-r", "-z", "--full-tree", c)
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		meta, path, _ := strings.Cut(rec, "\t")
		f := strings.Fields(meta)
		l.files[path] = entry{f[0], f[2]}
	}
	l.cur = c
}

// size returns the size of an object.
func (l *lab) size(id string) int64 {
	l.t.Helper()
	n, err := strconv.ParseInt(l.run(nil, "cat-file", "-s", id), 10, 64)
	if err != nil {
		l.t.Fatal(err)
	}
	return n
}

// testConfig is the default configuration with the sample marker.
func testConfig() Config {
	c := Defaults()
	c.Markers = [][]byte{[]byte(sampleMarker)}
	return c
}

// check runs a screen of c on the lab.
func (l *lab) check(c Config, refNames, tips, known []string) error {
	l.t.Helper()
	s, err := New(c)
	if err != nil {
		l.t.Fatal(err)
	}
	return s.Check(context.Background(), l.git, l.dir, refNames, tips, known)
}

// counts returns the counts of a refusal, nil for no error, and fails the
// test on another error.
func counts(t *testing.T, err error) map[Kind]int {
	t.Helper()
	if err == nil {
		return nil
	}
	var r *Refusal
	if !errors.As(err, &r) {
		t.Fatalf("not a refusal: %v", err)
	}
	return r.Counts
}

// want checks that err is exactly the refusal with these counts, or nil
// when none are given.
func want(t *testing.T, err error, kv ...any) {
	t.Helper()
	got := counts(t, err)
	var exp map[Kind]int
	for i := 0; i < len(kv); i += 2 {
		if exp == nil {
			exp = map[Kind]int{}
		}
		exp[kv[i].(Kind)] = kv[i+1].(int)
	}
	if !maps.Equal(got, exp) {
		t.Fatalf("result %v (%v), want %v", got, err, exp)
	}
}
