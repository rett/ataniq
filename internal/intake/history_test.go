package intake

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
)

func noChange(t *testing.T, r *Review, path string) {
	t.Helper()
	for _, c := range r.Changes {
		if c.Path == path {
			t.Errorf("%s is in the net change: %+v", path, c)
		}
	}
}

func TestHistoryOnlyAddedAndRemoved(t *testing.T) {
	s := newScene(t)
	s.put(".envrc", "export X=1\n")
	s.put("src/scratch.go", "package main\n")
	s.symlink("docs/link", "../.claude")
	s.gitlink("vendor/lib")
	s.commit("add several things\n")
	s.put("src/real.go", "package main\n")
	s.commit("add a real file\n")
	s.remove(".envrc")
	s.remove("src/scratch.go")
	s.remove("docs/link")
	s.remove("vendor/lib")
	s.commit("remove them again\n")
	s.finish()
	r := s.inspect()

	if len(r.Changes) != 1 || r.Changes[0].Path != "src/real.go" {
		t.Fatalf("net change: %+v", r.Changes)
	}
	if len(r.Flagged) != 3 {
		t.Fatalf("Flagged: %+v", r.Flagged)
	}
	for _, p := range []string{".envrc", "docs/link", "vendor/lib"} {
		f := flagFor(t, r.Flagged, FlagHistory, p)
		if !strings.Contains(f.Reason, "added and removed again") {
			t.Errorf("%s: reason %q", p, f.Reason)
		}
	}
	if f := flagFor(t, r.Flagged, FlagHistory, ".envrc"); f.Pattern != ".envrc" || !strings.Contains(f.Reason, "execution config") {
		t.Errorf(".envrc: %+v", f)
	}
	if f := flagFor(t, r.Flagged, FlagHistory, "docs/link"); !strings.Contains(f.Reason, "symlink") || f.Pattern != "" {
		t.Errorf("link: %+v", f)
	}
	if f := flagFor(t, r.Flagged, FlagHistory, "vendor/lib"); !strings.Contains(f.Reason, "submodule") {
		t.Errorf("gitlink: %+v", f)
	}
	for _, f := range r.Flagged {
		if f.Path == "src/scratch.go" {
			t.Errorf("an ordinary path is flagged: %+v", f)
		}
	}
	// A history flag is part of the digest.
	plain := *r
	plain.Flagged = nil
	if plain.Digest() == r.Digest() {
		t.Error("the digest ignores history flags")
	}
}

func TestHistoryOnlyEmptyNetChange(t *testing.T) {
	s := newScene(t)
	s.put(".mcp.json", "{}\n")
	s.commit("add\n")
	s.remove(".mcp.json")
	s.commit("remove\n")
	s.finish()
	r := s.inspect()
	if len(r.Changes) != 0 || len(r.Commits) != 2 {
		t.Fatalf("changes %+v, %d commits", r.Changes, len(r.Commits))
	}
	if len(r.Flagged) != 1 || r.Flagged[0].Kind != FlagHistory || r.Flagged[0].Path != ".mcp.json" {
		t.Errorf("Flagged: %+v", r.Flagged)
	}
}

func TestHistoryOnlyThroughAMerge(t *testing.T) {
	s := newScene(t)
	// A side branch adds a file that the merge then drops.
	s.put(".mcp.json", "{}\n")
	side := s.commit("side adds the MCP file\n")
	s.checkout(s.base)
	s.put("src/main.go", "package main\n// mainline\n")
	mainline := s.commit("mainline change\n")
	// The merge result has no .mcp.json.
	s.checkout(mainline)
	s.commit("merge, dropping the MCP file\n", mainline, side)
	s.finish()
	r := s.inspect()
	noChange(t, r, ".mcp.json")
	flagFor(t, r.Flagged, FlagHistory, ".mcp.json")
	if len(r.Commits) != 3 || len(r.Commits[0].Parents) != 2 {
		t.Errorf("commits: %+v", r.Commits)
	}
}

func TestHistoryOnlyInTheChangeOfAMergeCommit(t *testing.T) {
	// A merge commit brings a file in ("evil merge") and a second merge
	// takes it out. No non-merge commit has it in its change: it shows only
	// in the change of a merge against each parent.
	s := newScene(t)
	s.put("a.txt", "a\n")
	left := s.commit("left\n")
	s.checkout(s.base)
	s.put("b.txt", "b\n")
	right := s.commit("right\n")
	s.checkout(s.base)
	s.put("c.txt", "c\n")
	other := s.commit("other\n")

	s.checkout(left)
	s.put("b.txt", "b\n")
	s.put(".githooks/pre-commit", "#!/bin/sh\n")
	merge1 := s.commit("merge with an extra file\n", left, right)
	s.remove(".githooks/pre-commit")
	s.put("c.txt", "c\n")
	s.commit("second merge, without it\n", merge1, other)
	s.finish()
	r := s.inspect()
	noChange(t, r, ".githooks/pre-commit")
	flagFor(t, r.Flagged, FlagHistory, ".githooks/pre-commit")
	if len(r.Changes) != 3 || len(r.Commits) != 5 {
		t.Errorf("%d changes, %d commits", len(r.Changes), len(r.Commits))
	}
}

func TestHistoryOnlyPathChangedKind(t *testing.T) {
	// A file is a symlink in the middle of the branch and a file again at its
	// tip: the net change is an ordinary change.
	s := newScene(t, "docs/l", "plain\n")
	s.symlink("docs/l", "../.claude")
	s.commit("make it a symlink\n")
	s.put("docs/l", "plain, changed\n")
	s.commit("make it a file again\n")
	s.finish()
	r := s.inspect()
	c := byPath(t, r, "docs/l")
	if c.Status != 'M' || len(c.Flags) != 0 {
		t.Errorf("net change: %+v", c)
	}
	f := flagFor(t, r.Flagged, FlagHistory, "docs/l")
	if !strings.Contains(f.Reason, "not one at its tip") {
		t.Errorf("reason: %q", f.Reason)
	}

	// A path that is still a symlink at the tip has its own flag and needs no
	// history flag.
	s = newScene(t, "docs/l", "plain\n")
	s.symlink("docs/l", "../a")
	s.commit("symlink\n")
	s.symlink("docs/l", "../b")
	s.commit("another target\n")
	s.finish()
	r = s.inspect()
	if hasFlag(r.Flagged, FlagHistory) {
		t.Errorf("Flagged: %+v", r.Flagged)
	}
}

func TestHistoryOnlyLimit(t *testing.T) {
	s := newScene(t)
	for _, p := range []string{"a", "b", "c", "d", "e"} {
		s.put("t/"+p, p+"\n")
	}
	s.commit("add five\n")
	for _, p := range []string{"a", "b", "c", "d", "e"} {
		s.remove("t/" + p)
	}
	s.commit("remove five\n")
	s.finish()
	req := s.request()
	req.Limits.MaxPaths = 2 // 8 records of history allowed, 10 listed
	if _, err := Inspect(context.Background(), s.source(), req); !errors.Is(err, ErrLimit) {
		t.Errorf("error = %v", err)
	}
	req.Limits.MaxPaths = 3
	if _, err := Inspect(context.Background(), s.source(), req); err != nil {
		t.Errorf("at the limit: %v", err)
	}
}

// TestHistoryOnlyMergeOfUpstreamIsNotTheLeads: the lead merges the advanced
// upstream into its branch, the normal way past a NotFastForwardError. The
// upstream's own change (a Makefile) is in the merge's diff against the
// lead's parent, but the merge equals the upstream parent there. It must not
// be flagged as something the branch added and removed again.
func TestHistoryOnlyMergeOfUpstreamIsNotTheLeads(t *testing.T) {
	s := newScene(t)
	s.put("src/lead.go", "package main\n")
	lead := s.commit("lead work\n")
	s.checkout(s.base)
	s.put("Makefile", "all:\n")
	up := s.commit("upstream adds a Makefile\n")
	s.publish(upstreamRef, up)
	s.checkout(lead)
	s.put("Makefile", "all:\n")
	s.commit("merge upstream\n", lead, up)
	s.finish()
	r := s.inspect()
	if len(r.Changes) != 1 || r.Changes[0].Path != "src/lead.go" {
		t.Errorf("changes: %+v", r.Changes)
	}
	if len(r.Flagged) != 0 {
		t.Errorf("Flagged: %+v", r.Flagged)
	}

	// The same merge, when the lead's side added the Makefile itself and the
	// merge then dropped it, is still flagged: the lead's own commit has it.
	s = newScene(t)
	s.put("Makefile", "all:\n")
	lead = s.commit("lead adds a Makefile\n")
	s.checkout(s.base)
	s.put("docs/up.md", "up\n")
	up = s.commit("upstream\n")
	s.publish(upstreamRef, up)
	s.checkout(lead)
	s.remove("Makefile")
	s.put("docs/up.md", "up\n")
	s.commit("merge upstream, dropping the Makefile\n", lead, up)
	s.finish()
	r = s.inspect()
	noChange(t, r, "Makefile")
	flagFor(t, r.Flagged, FlagHistory, "Makefile")
}

// TestHistoryOnlyOddPath: an odd path that a commit adds and a later one
// removes gets the flag history-only in a strict review and in merge mode, and
// none in a review of a lead branch that is not strict. For a path of the net
// change see TestHistoryOnlyOddPathOfTheNetChange.
func TestHistoryOnlyOddPath(t *testing.T) {
	s := newScene(t)
	s.put("docs/a:b.md", "odd\n")
	s.put("docs/plain.md", "plain\n")
	s.put("docs/stays.md", "stays\n")
	s.commit("add an odd path and two plain ones\n")
	s.remove("docs/a:b.md")
	s.remove("docs/plain.md")
	s.commit("remove the odd path and a plain one\n")
	s.finish()

	// oneFlag returns the only flag of the review, history-only on the odd path.
	oneFlag := func(name string, r *Review, path string) Flag {
		t.Helper()
		noChange(t, r, path)
		if len(r.Flagged) != 1 || r.Flagged[0].Kind != FlagHistory || r.Flagged[0].Path != path || r.Flagged[0].Pattern != "" {
			t.Fatalf("%s: flagged %+v, want one history-only flag on %q", name, r.Flagged, path)
		}
		for _, want := range []string{"added and removed again", "an odd path (a colon)"} {
			if !strings.Contains(r.Flagged[0].Reason, want) {
				t.Errorf("%s: reason %q lacks %q", name, r.Flagged[0].Reason, want)
			}
		}
		return r.Flagged[0]
	}

	f := oneFlag("strict, no list", s.inspectWith(nil, "", true, execconfig.Set{}), "docs/a:b.md")
	if strings.Contains(f.Reason, reasonOffList) {
		t.Errorf("without a list the reason speaks of one: %q", f.Reason)
	}
	if r := s.inspectWith(nil, "", false, execconfig.Set{}); len(r.Flagged) != 0 {
		t.Errorf("a lead branch reviewed without a policy: flagged %+v", r.Flagged)
	}
	// As a policy's own list, this one never holds an odd path. The reason
	// then has both parts.
	list := func(p string) bool { return docsOnly(p) && OddPath(p) == "" }
	f = oneFlag("strict, with a list", s.inspectWith(list, "list", true, execconfig.Set{}), "docs/a:b.md")
	if !strings.Contains(f.Reason, reasonOffList) {
		t.Errorf("the reason %q lacks the list's words", f.Reason)
	}

	// Merge mode, not strict: the feature's commits add and remove the path,
	// and the merge does not hold it.
	m := newMergeScene(t, func(l *lab) { l.put("feature.txt", "one\n") })
	m.checkout(m.feature)
	m.put("a:stream", "x\n")
	m.commit("add an odd path\n")
	m.remove("a:stream")
	m.feature = m.commit("remove it again\n")
	m.checkout(m.merge)
	m.merge = m.rawCommit("", "Merge feature/x into main\n", m.target, m.feature)
	m.publish(testPin, m.merge)
	r := m.inspectMerge()
	oneFlag("merge mode", r, "a:stream")
	so := okSignOff(r)
	if err := r.CheckSignOff(so); err != nil {
		t.Errorf("the full sign-off is refused: %v", err)
	}
	so.Paths = slices.DeleteFunc(slices.Clone(so.Paths), func(p string) bool { return p == "a:stream" })
	if err := r.CheckSignOff(so); err == nil {
		t.Error("a sign-off without the odd path is accepted")
	}
	// The same commits read as a lead branch without a policy carry no flag.
	m.publish(leadRef, m.merge)
	if lr := m.inspect(); len(lr.Flagged) != 0 {
		t.Errorf("the merge read as a lead branch: flagged %+v", lr.Flagged)
	}
}

// TestHistoryOnlyOddPathChangedBack: an odd path that the base has, and that
// the feature's commits change and change back, is in the tip's tree and not in
// the net change. Merge mode flags it history-only, with a reason that is true
// of it, and the reason is not in the digest.
func TestHistoryOnlyOddPathChangedBack(t *testing.T) {
	m := newMergeScene(t, func(l *lab) { l.put("feature.txt", "one\n") }, "a:stream", "x\n")
	m.checkout(m.feature)
	m.put("a:stream", "y\n")
	m.commit("change an odd path\n")
	m.put("a:stream", "x\n")
	m.feature = m.commit("change it back\n")
	m.checkout(m.merge)
	m.merge = m.rawCommit("", "Merge feature/x into main\n", m.target, m.feature)
	m.publish(testPin, m.merge)
	r := m.inspectMerge()
	noChange(t, r, "a:stream")
	want := []Flag{{Kind: FlagHistory, Path: "a:stream",
		Reason: "added and removed again, or changed and changed back, inside the branch, " +
			"so it enters history and the net change does not show it: an odd path (a colon)"}}
	if !reflect.DeepEqual(r.Flagged, want) {
		t.Fatalf("flagged %+v, want %+v", r.Flagged, want)
	}
	other := *r
	other.Flagged = []Flag{{Kind: FlagHistory, Path: "a:stream", Reason: "other words"}}
	if other.Digest() != r.Digest() {
		t.Error("the words of a reason change the digest")
	}
}

// TestHistoryOnlyOddPathOfTheNetChange: an odd path that is in the net change
// has its odd-path flag there. The history pass gives it no flag for its name,
// and a history-only flag it has for another cause (an executable file inside
// the branch, none at its tip) says nothing of the name.
func TestHistoryOnlyOddPathOfTheNetChange(t *testing.T) {
	s := newScene(t)
	s.put("docs/a:b.md", "one\n")
	s.putMode("docs/was:x.md", "100755", "was\n")
	s.commit("two odd paths, one an executable file\n")
	s.put("docs/a:b.md", "two\n")
	s.put("docs/was:x.md", "was\n")
	s.commit("no longer executable\n")
	s.finish()

	r := s.inspectWith(nil, "", true, execconfig.Set{})
	if got := kinds(flagsOf(r, "docs/a:b.md")); !reflect.DeepEqual(got, []FlagKind{FlagOddPath}) {
		t.Errorf("docs/a:b.md: kinds %v", got)
	}
	if got := kinds(flagsOf(r, "docs/was:x.md")); !reflect.DeepEqual(got, []FlagKind{FlagHistory, FlagOddPath}) {
		t.Fatalf("docs/was:x.md: kinds %v", got)
	}
	f := flagFor(t, r.Flagged, FlagHistory, "docs/was:x.md")
	if !strings.Contains(f.Reason, reasonExecutable) || strings.Contains(f.Reason, "odd path") {
		t.Errorf("docs/was:x.md: reason %q", f.Reason)
	}
}
