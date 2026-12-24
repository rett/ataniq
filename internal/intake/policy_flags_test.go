package intake

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"ataniq/internal/intake/execconfig"
)

// docsOnly is an ordinary list for these tests: Markdown files directly in
// docs/. Package intake does not import package policy, so the list is a
// plain function here.
func docsOnly(path string) bool {
	rest, ok := strings.CutPrefix(path, "docs/")
	return ok && strings.HasSuffix(rest, ".md") && !strings.Contains(rest, "/")
}

// inspectWith reviews the scene's branches with the request's policy fields
// and a zero rule set unless rules are given.
func (s *scene) inspectWith(ordinary func(string) bool, id string, strict bool, rules execconfig.Set) *Review {
	s.t.Helper()
	req := Request{BaseRef: upstreamRef, TipRef: leadRef, Rules: rules,
		Ordinary: ordinary, OrdinaryID: id, Strict: strict}
	r, err := Inspect(context.Background(), s.source(), req)
	if err != nil {
		s.t.Fatalf("Inspect: %v", err)
	}
	return r
}

// flagsOf returns the flags of a path in the flagged list.
func flagsOf(r *Review, path string) []Flag {
	var out []Flag
	for _, f := range r.Flagged {
		if f.Path == path {
			out = append(out, f)
		}
	}
	return out
}

// TestOrdinaryListFlagsWhatIsNotOnIt: under an ordinary list, a changed path
// that is not on it gets exec-config, in the net change and as history-only;
// a path on it gets nothing; the rules still apply; the list and its name
// come together; and the name is in the digest.
func TestOrdinaryListFlagsWhatIsNotOnIt(t *testing.T) {
	s := newScene(t, "Makefile", "all:\n")
	s.put("docs/a.md", "a\n")
	s.put("src/new.go", "package main\n")
	s.put("Makefile", "all:\n\techo changed\n")
	s.commit("work\n")
	s.put("tmp/scratch.txt", "x\n")
	s.commit("a scratch file\n")
	s.remove("tmp/scratch.txt")
	s.commit("the scratch file goes again\n")
	s.finish()

	r := s.inspectWith(docsOnly, "list-one", false, execconfig.Default())
	if r.OrdinaryID != "list-one" || r.Strict {
		t.Fatalf("review mode %q %v", r.OrdinaryID, r.Strict)
	}
	if got := byPath(t, r, "docs/a.md").Flags; len(got) != 0 {
		t.Errorf("docs/a.md is on the list and has flags %+v", got)
	}
	f := flagFor(t, byPath(t, r, "src/new.go").Flags, FlagExecConfig, "src/new.go")
	if f.Reason != reasonOffList || f.Pattern != "" {
		t.Errorf("src/new.go: flag %+v", f)
	}
	mk := byPath(t, r, "Makefile").Flags
	if got := kinds(mk); !reflect.DeepEqual(got, []FlagKind{FlagExecConfig}) {
		t.Fatalf("Makefile: kinds %v", got)
	}
	if mk[0].Pattern == "" || !strings.Contains(mk[0].Reason, reasonOffList) {
		t.Errorf("Makefile: the rule's flag should hold the rule's pattern and both reasons: %+v", mk[0])
	}
	h := flagFor(t, r.Flagged, FlagHistory, "tmp/scratch.txt")
	if !strings.Contains(h.Reason, reasonOffList) || !strings.Contains(h.Reason, "added and removed again") {
		t.Errorf("tmp/scratch.txt: history flag %+v", h)
	}

	// Without the list only the rule's flag is left.
	plain := s.inspectWith(nil, "", false, execconfig.Default())
	if got := byPath(t, plain, "src/new.go").Flags; len(got) != 0 {
		t.Errorf("without a list src/new.go has flags %+v", got)
	}
	if got := flagsOf(plain, "tmp/scratch.txt"); len(got) != 0 {
		t.Errorf("without a list tmp/scratch.txt has flags %+v", got)
	}

	// The same answers under another name give another digest.
	other := s.inspectWith(docsOnly, "list-two", false, execconfig.Default())
	if !reflect.DeepEqual(other.Flagged, r.Flagged) {
		t.Fatal("the same list gave other flags")
	}
	if other.Digest() == r.Digest() {
		t.Error("the name of the list is not in the digest")
	}

	for _, c := range []struct {
		ordinary func(string) bool
		id       string
	}{{docsOnly, ""}, {nil, "list-one"}} {
		req := Request{BaseRef: upstreamRef, TipRef: leadRef, Ordinary: c.ordinary, OrdinaryID: c.id}
		if _, err := Inspect(context.Background(), s.source(), req); err == nil {
			t.Errorf("a list (%v) without its name, or a name %q without a list, is accepted", c.ordinary != nil, c.id)
		}
	}
}

// TestStrictFlagsAnExecutableFile: the strict review flags an executable file
// in the final change, one added and removed again inside the branch, one
// whose mode alone changed, and one that was executable inside the branch
// and is not at its tip. A review that is not strict flags none of them, and
// the mode is in the digest.
func TestStrictFlagsAnExecutableFile(t *testing.T) {
	s := newScene(t, "src/mode.sh", "echo mode\n")
	s.putMode("tools/run", "100755", "echo run\n")
	s.putMode("src/mode.sh", "100755", "echo mode\n")
	s.commit("an executable file and a mode change\n")
	s.putMode("bin/tool", "100755", "echo tool\n")
	s.putMode("src/was.sh", "100755", "echo was\n")
	s.commit("two more executable files\n")
	s.remove("bin/tool")
	s.putMode("src/was.sh", "100644", "echo was\n")
	s.commit("one goes, one is no longer executable\n")
	s.finish()

	r := s.inspectWith(nil, "", true, execconfig.Set{})
	for _, p := range []string{"tools/run", "src/mode.sh"} {
		f := flagFor(t, byPath(t, r, p).Flags, FlagExecConfig, p)
		if f.Reason != reasonExecutable {
			t.Errorf("%s: flag %+v", p, f)
		}
	}
	if ch := byPath(t, r, "src/mode.sh"); ch.Status != 'M' || ch.OldMode != 0o100644 || ch.NewMode != 0o100755 || ch.OldID != ch.NewID {
		t.Errorf("src/mode.sh is not a change of the mode alone: %+v", ch)
	}
	h := flagFor(t, r.Flagged, FlagHistory, "bin/tool")
	if !strings.Contains(h.Reason, reasonExecutable) || !strings.Contains(h.Reason, "added and removed again") {
		t.Errorf("bin/tool: history flag %+v", h)
	}
	if got := byPath(t, r, "src/was.sh").Flags; len(got) != 0 {
		t.Errorf("src/was.sh is not executable at the tip and has change flags %+v", got)
	}
	w := flagFor(t, r.Flagged, FlagHistory, "src/was.sh")
	if !strings.Contains(w.Reason, reasonExecutable) || !strings.Contains(w.Reason, "was an executable file inside the branch") {
		t.Errorf("src/was.sh: history flag %+v", w)
	}

	plain := s.inspectWith(nil, "", false, execconfig.Set{})
	if len(plain.Flagged) != 0 {
		t.Errorf("a review that is not strict flags %+v", plain.Flagged)
	}
	if plain.Strict || !r.Strict {
		t.Error("the review does not hold its mode")
	}

	// A change with nothing for the strict review to flag still has another
	// digest in the strict mode.
	q := newScene(t)
	q.put("src/plain.go", "package main\n")
	q.commit("plain\n")
	q.finish()
	strict, loose := q.inspectWith(nil, "", true, execconfig.Set{}), q.inspectWith(nil, "", false, execconfig.Set{})
	if len(strict.Flagged) != 0 || len(loose.Flagged) != 0 {
		t.Fatalf("flags %+v %+v", strict.Flagged, loose.Flagged)
	}
	if strict.Digest() == loose.Digest() {
		t.Error("the strict mode is not in the digest")
	}
}

// TestStrictFlagsAnOddPathOnALeadBranch: on a lead branch the strict review
// flags an odd path, which only merge mode did before; a review that is not
// strict does not.
func TestStrictFlagsAnOddPathOnALeadBranch(t *testing.T) {
	s := newScene(t)
	s.put("docs/a:b.md", "a stream\n")
	s.putMode("docs/c:d.md", "100755", "both\n")
	s.put("docs/plain.md", "plain\n")
	s.commit("odd paths\n")
	s.finish()

	r := s.inspectWith(nil, "", true, execconfig.Set{})
	f := flagFor(t, byPath(t, r, "docs/a:b.md").Flags, FlagOddPath, "docs/a:b.md")
	if !strings.Contains(f.Reason, "a colon") {
		t.Errorf("odd-path flag %+v", f)
	}
	if got := kinds(byPath(t, r, "docs/c:d.md").Flags); !reflect.DeepEqual(got, []FlagKind{FlagExecConfig, FlagOddPath}) {
		t.Errorf("docs/c:d.md: kinds %v", got)
	}
	if got := byPath(t, r, "docs/plain.md").Flags; len(got) != 0 {
		t.Errorf("docs/plain.md: flags %+v", got)
	}
	if hasFlag(r.Flagged, FlagOddPath) == false {
		t.Error("the odd paths are not in the flagged list")
	}
	plain := s.inspectWith(nil, "", false, execconfig.Set{})
	if len(plain.Flagged) != 0 {
		t.Errorf("a review that is not strict flags %+v", plain.Flagged)
	}
}

// TestJudgeEntryIsTheReviewsRule: for a fixture with a path off the list, an
// executable file, a link, a submodule, a rule's path and an odd path, the
// flags of each change of the review are what JudgeEntry gives for that
// entry, and an entry is ordinary by itself exactly when it has none.
func TestJudgeEntryIsTheReviewsRule(t *testing.T) {
	s := newScene(t, "docs/old.md", "old\n")
	s.put("src/off.go", "package main\n")
	s.putMode("docs/run.md", "100755", "run\n")
	s.symlink("docs/link.md", "../README.md")
	s.gitlink("docs/sub.md")
	s.put("Makefile", "all:\n")
	s.put("docs/a.md", "a\n")
	s.put("docs/odd:x.md", "odd\n")
	s.remove("docs/old.md")
	s.commit("one of each\n")
	s.finish()

	rules := execconfig.Default()
	r := s.inspectWith(docsOnly, "list", true, rules)
	if len(r.Changes) != 8 {
		t.Fatalf("%d changes: %+v", len(r.Changes), r.Changes)
	}
	for _, f := range r.Flagged {
		if f.Kind == FlagAliased || f.Kind == FlagHistory {
			t.Fatalf("the fixture has a flag that needs more than one entry: %+v", f)
		}
	}
	ordinary := 0
	for _, ch := range r.Changes {
		flags, ok := JudgeEntry(rules, docsOnly, true, Entry{Path: ch.Path, OldMode: ch.OldMode, NewMode: ch.NewMode, Status: ch.Status})
		if !reflect.DeepEqual(flags, ch.Flags) {
			t.Errorf("%s: the review has %+v, JudgeEntry gives %+v", ch.Path, ch.Flags, flags)
		}
		if ok != (len(ch.Flags) == 0) {
			t.Errorf("%s: ordinary by itself %v with flags %+v", ch.Path, ok, ch.Flags)
		}
		if ok {
			ordinary++
		}
	}
	if ordinary != 2 || len(byPath(t, r, "docs/a.md").Flags) != 0 || len(byPath(t, r, "docs/old.md").Flags) != 0 {
		t.Errorf("%d entries ordinary by themselves, want docs/a.md and the deleted docs/old.md", ordinary)
	}
	want := map[string][]FlagKind{
		"src/off.go":    {FlagExecConfig},
		"docs/run.md":   {FlagExecConfig},
		"docs/link.md":  {FlagSymlink},
		"docs/sub.md":   {FlagSubmodule},
		"Makefile":      {FlagExecConfig},
		"docs/odd:x.md": {FlagOddPath},
		"docs/old.md":   nil,
	}
	for p, k := range want {
		if got := kinds(byPath(t, r, p).Flags); !reflect.DeepEqual(got, k) {
			t.Errorf("%s: kinds %v, want %v", p, got, k)
		}
	}
}

// TestJudgeEntryUnknownStatusIsNeverOrdinary: an entry whose status the
// review's own listing never gives (a rename, a copy, none) is not ordinary
// in any mode, even on the list; the four statuses of the review are judged
// by path and mode alone.
func TestJudgeEntryUnknownStatusIsNeverOrdinary(t *testing.T) {
	for _, st := range []byte{'R', 'C', 'U', 'X', 0, 'a'} {
		for _, strict := range []bool{false, true} {
			for _, list := range []func(string) bool{nil, docsOnly} {
				flags, ok := JudgeEntry(execconfig.Set{}, list, strict, Entry{Path: "docs/a.md", OldMode: 0o100644, NewMode: 0o100644, Status: st})
				if ok || len(flags) != 1 || flags[0].Kind != FlagExecConfig || flags[0].Reason != reasonUnknownStatus {
					t.Errorf("status %q strict %v list %v: %v %+v", st, strict, list != nil, ok, flags)
				}
			}
		}
	}
	for _, st := range []byte{'A', 'M', 'D', 'T'} {
		if flags, ok := JudgeEntry(execconfig.Set{}, docsOnly, true, Entry{Path: "docs/a.md", OldMode: 0o100644, NewMode: 0o100644, Status: st}); !ok {
			t.Errorf("status %q: %+v", st, flags)
		}
	}
}

// TestRawRecordsOfAnotherFormAreRefused: the review reads only its own
// listing form (diff-tree -r -z --raw --no-renames --full-index). A record of
// a porcelain diff (a rename or copy: status R or C with a score and two
// paths; a shortened id) is refused by the parser as "unexpected output".
func TestRawRecordsOfAnotherFormAreRefused(t *testing.T) {
	full := func(c byte) string { return strings.Repeat(string(c), 40) }
	good := ":100644 100644 " + full('a') + " " + full('b') + " M\x00docs/a.md\x00"
	if recs, err := parseRaw([]byte(good), false); err != nil || len(recs) != 1 || recs[0].path != "docs/a.md" {
		t.Fatalf("the review's own form: %v %+v", err, recs)
	}
	for name, out := range map[string]string{
		"a rename with a score and two paths": ":100644 100644 " + full('a') + " " + full('a') + " R100\x00docs/a.md\x00docs/b.md\x00",
		"a copy with a score and two paths":   ":100644 100644 " + full('a') + " " + full('a') + " C075\x00docs/a.md\x00docs/b.md\x00",
		"a rename letter and two paths":       ":100644 100644 " + full('a') + " " + full('a') + " R\x00docs/a.md\x00docs/b.md\x00",
		"shortened ids":                       ":100644 100644 aaaaaaa bbbbbbb M\x00docs/a.md\x00",
		"no NUL at the end":                   ":100644 100644 " + full('a') + " " + full('b') + " M\x00docs/a.md",
	} {
		_, err := parseRaw([]byte(out), false)
		if err == nil || !strings.Contains(err.Error(), "unexpected output of git diff-tree") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// One record of one path with a one-letter status R parses; the review
	// refuses that status after parsing ("unexpected status", in changes),
	// and JudgeEntry never calls such an entry ordinary
	// (TestJudgeEntryUnknownStatusIsNeverOrdinary).
	recs, err := parseRaw([]byte(":100644 100644 "+full('a')+" "+full('b')+" R\x00docs/a.md\x00"), false)
	if err != nil || len(recs) != 1 || recs[0].status != 'R' {
		t.Fatalf("%v %+v", err, recs)
	}
}

// fixedReview is a review written out by hand, so that its digest does not
// depend on git: every field the digest reads has a value.
func fixedReview() *Review {
	zero := strings.Repeat("0", 40)
	return &Review{
		BaseRef: upstreamRef, TipRef: leadRef,
		Base: strings.Repeat("1", 40), Tip: strings.Repeat("2", 40),
		Commits: []Commit{{ID: strings.Repeat("2", 40), Parents: []string{strings.Repeat("1", 40)}, Subject: "work"}},
		Changes: []Change{
			{Path: "Makefile", Status: 'M', OldMode: 0o100644, NewMode: 0o100644,
				OldID: strings.Repeat("a", 40), NewID: strings.Repeat("b", 40),
				Flags: []Flag{{Kind: FlagExecConfig, Path: "Makefile", Pattern: "Makefile", Reason: "a build entry point"}}},
			{Path: "docs/link", Status: 'A', OldMode: 0, NewMode: 0o120000,
				OldID: zero, NewID: strings.Repeat("c", 40),
				Flags: []Flag{{Kind: FlagSymlink, Path: "docs/link", Reason: "a symlink entry"}}},
			{Path: "src/run.sh", Status: 'A', OldMode: 0, NewMode: 0o100755,
				OldID: zero, NewID: strings.Repeat("d", 40)},
		},
		Flagged: []Flag{
			{Kind: FlagExecConfig, Path: "Makefile", Pattern: "Makefile", Reason: "a build entry point"},
			{Kind: FlagSymlink, Path: "docs/link", Reason: "a symlink entry"},
			{Kind: FlagHistory, Path: "gone.mk", Pattern: "*.mk", Reason: "added and removed again"},
		},
	}
}

// baseDigest is the digest of fixedReview, computed with the code of the
// base before the review knew a policy.
const baseDigest = "0f84b45c771bb58a118d8e134711757d3877c0ac29d3bda9d8b342201dd2f3cc"

// TestRequestWithoutPolicyIsUnchanged: with no list and no strict mode the
// digest is the one the base computed, either mode changes it, and a review
// of a fixture without a policy flags neither an executable file nor an odd
// path on a lead branch.
func TestRequestWithoutPolicyIsUnchanged(t *testing.T) {
	r := fixedReview()
	if got := r.Digest(); got != baseDigest {
		t.Fatalf("digest %s, the base computed %s", got, baseDigest)
	}
	r.Strict = true
	strict := r.Digest()
	r.Strict, r.OrdinaryID = false, "list"
	listed := r.Digest()
	r.Strict = true
	both := r.Digest()
	seen := map[string]bool{baseDigest: true}
	for _, d := range []string{strict, listed, both} {
		if seen[d] {
			t.Errorf("a mode does not change the digest: %s", d)
		}
		seen[d] = true
	}

	s := newScene(t)
	s.putMode("tools/run", "100755", "echo run\n")
	s.put("docs/a:b.md", "odd\n")
	s.commit("work\n")
	s.finish()
	rev, err := Inspect(context.Background(), s.source(), s.request())
	if err != nil {
		t.Fatal(err)
	}
	if rev.Strict || rev.OrdinaryID != "" {
		t.Errorf("review mode %v %q", rev.Strict, rev.OrdinaryID)
	}
	for _, f := range rev.Flagged {
		t.Errorf("a review without a policy flags %+v", f)
	}
}
