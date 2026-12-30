package screen

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/gitenv"
)

// *Screen has the Check method of the Screen interface that internal/mirror
// declares, written out here so that the package does not import it.
var _ interface {
	Check(ctx context.Context, git gitenv.Git, gitDir string, refNames, tips, known []string) error
} = (*Screen)(nil)

// TestScreenRefusesATipThatIsNoCommit: rev-list without --objects skips a
// tip that is a tree or a blob, so its content would pass unjudged. A tip
// that is a tree, a blob, a tag or missing is an error, not a refusal, and
// the error names no id or path.
func TestScreenRefusesATipThatIsNoCommit(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me "+sampleMarker+"\n")
	base := l.commit("root\n")
	l.link("src/shortcut", "../README.md")
	tree := l.tree(l.files)
	tag := l.run([]byte("object "+base+"\ntype commit\ntag sample\ntagger Sample Tagger <t@example.invalid> 1700000000 +0000\n\nmsg\n"),
		"hash-object", "-t", "tag", "-w", "--stdin")
	cases := map[string]string{
		"a tree":  tree,
		"a blob":  l.files["README.md"].id,
		"a tag":   tag,
		"missing": strings.Repeat("7", 40),
	}
	for name, tip := range cases {
		t.Run(name, func(t *testing.T) {
			err := l.check(testConfig(), nil, []string{tip}, nil)
			var r *Refusal
			if !errors.Is(err, errTipNotCommit) || errors.As(err, &r) {
				t.Fatalf("want the error for a tip that is no commit, got %v", err)
			}
			noneOf(t, err.Error(), []string{tip, tip[:7], base, base[:7], l.dir})
			// Next to a commit tip too.
			if err := l.check(testConfig(), nil, []string{base, tip}, []string{base}); !errors.Is(err, errTipNotCommit) {
				t.Fatalf("with a commit tip beside it: %v", err)
			}
		})
	}
	// The commit itself is judged: the marker in its file is found.
	want(t, l.check(testConfig(), nil, []string{base}, nil), KindLoginMarker, 1)
}

// TestScreenContextEndsDuringAGitRun: when the context ends while a git run
// is under way, Check returns the context's error, no refusal, and the error
// names nothing of the repository. A stand-in for git marks that it started
// and then waits; the test ends the context only after the mark, so the
// timing of the machine does not matter.
func TestScreenContextEndsDuringAGitRun(t *testing.T) {
	l := newLab(t)
	l.put("README.md", "read me\n")
	tip := l.commit("root\n")
	dir := t.TempDir()
	started := filepath.Join(dir, "started")
	script := filepath.Join(dir, "git")
	if strings.ContainsRune(dir, '\'') {
		t.Fatalf("the temporary folder holds a quote")
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\n: > '"+started+"'\nexec sleep 600\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	stand, err := gitenv.New(script)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(testConfig())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Check(ctx, stand, l.dir, nil, []string{tip}, nil) }()
	limit := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("Check ended before the git run started: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(limit) {
			t.Fatal("the stand-in for git did not start")
		}
	}
	cancel()
	var got error
	select {
	case got = <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("Check did not return after the context ended")
	}
	var r *Refusal
	if !errors.Is(got, context.Canceled) || errors.As(got, &r) {
		t.Fatalf("want the context's error, got %v", got)
	}
	noneOf(t, got.Error(), []string{l.dir, dir, script, tip, tip[:7]})
}
