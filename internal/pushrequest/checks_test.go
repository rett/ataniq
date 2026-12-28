package pushrequest

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// The checks that need no network: a to f. The passing case of each is
// TestTheWholeWay.

// TestRequestTree is the half of check a that judges the request branch.
func TestRequestTree(t *testing.T) {
	l := newLab(t)
	good := l.feature("one", map[string]string{"one.txt": "1\n"})
	name, text := good.Nonce+".json", form(good)
	json := file{modeFile, name, text}
	for what, tc := range map[string]struct {
		files  []file
		detail string
	}{
		"nothing":                     {nil, "tree"},
		"a review text alone":         {[]file{{modeFile, good.Nonce + ".review.md", "x"}}, "tree"},
		"two requests":                {[]file{json, {modeFile, otherNonce + ".json", text}}, "tree"},
		"the text of another request": {[]file{json, {modeFile, otherNonce + ".review.md", "x"}}, "tree"},
		"another file":                {[]file{json, {modeFile, "notes.txt", "x"}}, "tree"},
		"three files":                 {[]file{json, {modeFile, good.Nonce + ".review.md", "x"}, {modeFile, "x", "x"}}, "tree"},
		"a link":                      {[]file{{"120000", name, "/etc/passwd"}}, "tree"},
		"an executable file":          {[]file{{modeExec, name, text}}, "tree"},
		"a submodule":                 {[]file{{"160000", name, l.develop}}, "tree"},
		"a folder":                    {[]file{{modeTree, name, l.gitIn(l.src, "rev-parse", l.develop+"^{tree}")}}, "tree"},
		"an empty folder beside it":   {[]file{json, {modeTree, "x", l.gitWith(l.src, "", "mktree")}}, "tree"},
		"a name with a newline":       {[]file{{modeFile, "c0de\n000000000000000000000000000.json", text}}, "tree"},
		"a name in capitals":          {[]file{{modeFile, strings.ToUpper(good.Nonce) + ".json", text}}, "tree"},
		"a short name":                {[]file{{modeFile, "c0de.json", text}}, "tree"},
		"another nonce inside":        {[]file{{modeFile, otherNonce + ".json", text}}, "nonce"},
		"a long request":              {[]file{{modeFile, name, text + strings.Repeat(" ", maxRequest)}}, "too-long"},
		"a long text":                 {[]file{json, {modeFile, good.Nonce + ".review.md", strings.Repeat("x", maxReviewText+1)}}, "too-long"},
		"a huge file":                 {[]file{{modeFile, name, strings.Repeat("x", 5<<20)}}, "too-long"},
	} {
		l.ask(tc.files...)
		if o := l.check()[0]; o.Word != Malformed || o.Detail != tc.detail || o.Nonce != "" {
			t.Errorf("%s: %+v", what, o)
		}
	}
	var many []file
	for i := range 300 {
		many = append(many, file{modeFile, strings.Repeat("x", 100) + string(rune('a'+i%26)) + strings.Repeat("y", i/26), "x"})
	}
	l.ask(many...)
	l.refused(l.check(), Malformed, "tree")

	blob, tree := l.blob("x"), l.gitWith(l.src, "100644 blob "+l.blob(text)+"\t"+name+"\x00", "mktree", "-z")
	for what, top := range map[string]string{
		"an empty tree":            "",
		"a file beside r":          "040000 tree " + tree + "\tr\x00100644 blob " + blob + "\tx\x00",
		"an empty folder beside r": "040000 tree " + tree + "\tr\x00040000 tree " + l.gitWith(l.src, "", "mktree") + "\ts\x00",
		"r is a file":              "100644 blob " + blob + "\tr\x00",
		"another folder":           "040000 tree " + tree + "\trr\x00",
	} {
		l.askTop(top)
		if o := l.check()[0]; o.Word != Malformed || o.Detail != "tree" {
			t.Errorf("%s: %+v", what, o)
		}
	}

	l.ask(json, file{modeFile, good.Nonce + ".review.md", strings.Repeat("x", maxReviewText)})
	l.want(l.check(), Ready)
	l.want(l.push(), Pushed, RunStarted)

	// The nonce is done: the same file gives the noted outcome, another file
	// under the same nonce is refused, and only the newest commit counts.
	l.ask(json)
	l.want(l.push(), Pushed)
	other := good
	other.New = l.commit(good.New, map[string]string{"x": "x\n"}, "next")
	other.Old, other.Version = good.New, 1
	l.collect(other.Branch, other.New)
	l.ask(file{modeFile, name, form(other)})
	l.refused(l.check(), Malformed, "nonce-used")
	l.refused(l.push(), Malformed, "nonce-used")
	l.gitIn(l.s.Mirror, "update-ref", "-d", "refs/leads/lead/heads/"+RequestsBranch)
	l.want(l.push(), NoRequest)
	if l.pushes() != 1 {
		t.Fatalf("%d pushes", l.pushes())
	}
}

// TestTipMoved is check b.
func TestTipMoved(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	next := l.commit(r.New, map[string]string{"x": "x\n"}, "next")
	l.collect(r.Branch, next)
	l.refused(l.check(), TipMoved, "collected")
	l.refused(l.push(), TipMoved, "collected")
	l.collect(r.Branch, r.New)
	if o := l.refused(l.push(), TipMoved, "collected"); !o.Noted {
		t.Error("a closed request was checked again")
	}
	l.gitIn(l.s.Mirror, "update-ref", "-d", "refs/leads/lead/heads/"+r.Branch)
	l.request(r)
	l.refused(l.push(), TipMoved, "collected")
	l.untouched()
}

// TestMergeTipMoved is check b for a merge: only develop-next counts, and the
// lead's own develop never stands in for it.
func TestMergeTipMoved(t *testing.T) {
	for name, prepare := range map[string]func(l *lab, r Request){
		"the merge is on develop only": func(l *lab, r Request) { l.collect(DevelopNextBranch, r.Old) },
		"there is no develop-next":     func(l *lab, _ Request) { l.uncollect(DevelopNextBranch) },
		"develop-next went on after it": func(l *lab, r Request) {
			l.collect(DevelopNextBranch, l.commit(r.New, map[string]string{"x": "x\n"}, "x"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			r := l.tested("one")
			before := l.pushes()
			l.collect(developBranch, r.New)
			prepare(l, r)
			l.refused(l.check(), TipMoved, "collected")
			if o := l.refused(l.push(), TipMoved, "collected"); o.Branch != developBranch {
				t.Errorf("the outcome names the branch %q", o.Branch)
			}
			// That is final: a new request is needed once the branch is right.
			l.collect(DevelopNextBranch, r.New)
			if o := l.refused(l.push(), TipMoved, "collected"); !o.Noted {
				t.Error("a closed request was checked again")
			}
			if l.pushes() != before {
				t.Fatal("GitHub moved")
			}
			l.gh.add(eventPush, developBranch, r.New)
			l.request(r)
			l.want(l.push(), Pushed, RunStarted)
		})
	}
}

// TestNothingOfTheRequestBranch is check c.
func TestNothingOfTheRequestBranch(t *testing.T) {
	l := newLab(t)
	try := func(what, id, detail string) {
		t.Helper()
		r := Request{Kind: KindFeature, Branch: "feature/one", Old: noneID, New: id}
		l.collect(r.Branch, id)
		l.request(r)
		if o := l.push()[0]; o.Word != ShapeWrong || o.Detail != detail {
			t.Errorf("%s: %+v", what, o)
		}
	}
	try("a folder r", l.commit(l.develop, map[string]string{"r/x": "x\n"}, "r"), "request-path")
	try("a file r", l.commit(l.develop, map[string]string{"r": "x\n"}, "r"), "request-path")
	added := l.commit(l.develop, map[string]string{"r/x": "x\n"}, "r")
	try("a folder r that is gone again", l.commit(added, map[string]string{"r/x": ""}, "no r"), "request-path")

	// The branch merges the request branch and takes its folder out again. The
	// request that asks for it is the merged commit itself.
	r := Request{Version: 1, Nonce: otherNonce, Kind: KindFeature, Branch: "feature/loop", Old: noneID}
	first := l.request(Request{Kind: KindFeature, Branch: "feature/loop", Old: noneID, New: l.develop})
	asked := l.gitIn(l.s.Mirror, "rev-parse", "refs/leads/lead/heads/"+RequestsBranch)
	l.gitIn(l.src, "fetch", "--quiet", l.s.Mirror, asked)
	r.New = l.gitWith(l.src, "merge", "commit-tree", "-F", "-", "-p", l.develop, "-p", asked, l.develop+"^{tree}")
	l.collect(r.Branch, r.New)
	next := l.gitWith(l.src, "request", "commit-tree", "-F", "-", "-p", asked,
		l.gitWith(l.src, "040000 tree "+l.gitWith(l.src, "100644 blob "+l.blob(form(r))+"\t"+r.Nonce+".json\x00", "mktree", "-z")+"\tr\x00", "mktree", "-z"))
	l.collect(RequestsBranch, next)
	l.refused(l.push(), ShapeWrong, "request-path")
	if first == "" {
		t.Fatal("no nonce")
	}
	l.untouched()

	// A name that only begins like it is fine.
	l = newLab(t)
	l.feature("two", map[string]string{"rr/x": "x\n", "a/r/x": "x\n"})
	l.want(l.push(), Pushed, RunStarted)
}

// TestNotForward is check d.
func TestNotForward(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.push(), Pushed, RunStarted)
	moves := l.pushes()
	r.Old, r.New = r.New, l.commit(l.develop, map[string]string{"one.txt": "again\n"}, "rebased")
	l.collect(r.Branch, r.New)
	l.request(r)
	l.refused(l.push(), NotForward, "old")
	r.Old = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	l.request(r)
	l.refused(l.push(), NotForward, "old-unknown")
	if l.pushes() != moves {
		t.Fatal("GitHub moved")
	}
}

// TestScan is check e: what the scanners are given, and what counts as a
// result.
func TestScan(t *testing.T) {
	base := func(l *lab) string { return l.develop }
	for name, tc := range map[string]struct {
		new    func(l *lab) string
		detail string
	}{
		"a secret in a file":  {func(l *lab) string { return l.commit(base(l), map[string]string{"x": "SECRETMARK\n"}, "x") }, "secret-found"},
		"a name in a message": {func(l *lab) string { return l.commit(base(l), map[string]string{"x": "x\n"}, "for NAMEMARK") }, "name-found"},
		"a name in a path":    {func(l *lab) string { return l.commit(base(l), map[string]string{"a/NAMEMARK/x": "x\n"}, "x") }, "name-found"},
		"a secret that is gone again": {func(l *lab) string {
			return l.commit(l.commit(base(l), map[string]string{"x": "SECRETMARK\n"}, "x"), map[string]string{"x": ""}, "gone")
		}, "secret-found"},
		"a file renamed to a name": {func(l *lab) string {
			return l.commit(base(l), map[string]string{"a.txt": "", "NAMEMARK.txt": "a\n"}, "x")
		}, "name-found"},
		"a name of an author": {func(l *lab) string {
			l.env = append(slices.Clone(l.env), "GIT_AUTHOR_NAME=NAMEMARK")
			return l.commit(base(l), map[string]string{"x": "x\n"}, "x")
		}, "name-found"},
		"a name in an address": {func(l *lab) string {
			l.env = append(slices.Clone(l.env), "GIT_COMMITTER_EMAIL=x@NAMEMARK.invalid")
			return l.commit(base(l), map[string]string{"x": "x\n"}, "x")
		}, "name-found"},
		"a message in another encoding": {func(l *lab) string {
			l.gitIn(l.src, "config", "i18n.commitEncoding", "UTF-16")
			return l.commit(base(l), map[string]string{"x": "x\n"}, "x")
		}, "encoding"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			r := Request{Kind: KindFeature, Branch: "feature/one", Old: noneID, New: tc.new(l)}
			l.collect(r.Branch, r.New)
			l.request(r)
			l.refused(l.check(), ScanRefused, tc.detail)
			l.refused(l.push(), ScanRefused, tc.detail)
			if o := l.refused(l.push(), ScanRefused, tc.detail); !o.Noted {
				t.Error("a found secret does not close the request")
			}
			l.untouched()
		})
	}

	for name, tc := range map[string]struct{ secret, name, detail string }{
		"it is missing":              {"", "ok", "secret-scanner"},
		"it fails":                   {"cat >/dev/null; echo '{\"findings\":0}'; exit 3", "ok", "secret-scanner"},
		"it says nothing":            {"cat >/dev/null", "ok", "secret-scanner"},
		"an unknown form":            {"cat >/dev/null; echo '{\"findings\":0,\"skipped\":1}'", "ok", "secret-scanner"},
		"a number below nothing":     {"cat >/dev/null; echo '{\"findings\":-1}'", "ok", "secret-scanner"},
		"it does not read its input": {"echo '{\"findings\":0}'", "ok", "secret-scanner"},
		"the list is null":           {"ok", "cat >/dev/null; echo null", "name-scanner"},
		"the list is an object":      {"ok", "cat >/dev/null; echo '{}'", "name-scanner"},
		"more after the list":        {"ok", "cat >/dev/null; echo '[] []'", "name-scanner"},
		"it is killed":               {"ok", "kill -9 $$", "name-scanner"},
		"it writes without end":      {"ok", "exec yes", "name-scanner"},
	} {
		t.Run("a scanner when "+name, func(t *testing.T) {
			l := newLab(t)
			l.feature("one", map[string]string{"one.txt": "1\n"})
			good := map[string]string{}
			for scanner, body := range map[string]string{"scan-secret": tc.secret, "scan-name": tc.name} {
				good[scanner] = l.read(l.dir + "/" + scanner)
				if body == "" {
					l.must(os.Remove(l.dir + "/" + scanner))
				} else if body != "ok" {
					l.write(scanner, "#!/bin/sh\n"+body+"\n", 0o755)
				}
			}
			l.refused(l.push(), ScanRefused, tc.detail)
			l.untouched()
			// The scanner was at fault and not the request, so it can go on.
			for scanner, text := range good {
				l.write(scanner, text, 0o755)
			}
			l.want(l.push(), Pushed, RunStarted)
		})
	}

	t.Run("what it is given", func(t *testing.T) {
		l := newLab(t)
		l.write("scan-secret", "#!/bin/sh\ntee '"+l.dir+"/given' >/dev/null; echo '{\"findings\":0}'\n", 0o755)
		r := l.feature("one", map[string]string{"dir/one.txt": "content of one\n"})
		l.want(l.check(), Ready)
		given := l.read(l.dir + "/given")
		for _, want := range []string{"branch feature/one\n", r.New + " commit ", "author Lead <lead@example.invalid>", "work on one", "\ndir/one.txt\n", "content of one\n"} {
			if !strings.Contains(given, want) {
				t.Errorf("the scanner did not get %q", want)
			}
		}
		if strings.Contains(given, "publish") {
			t.Error("the scanner got an old file")
		}
	})
}

// TestMergeShape is check f.
func TestMergeShape(t *testing.T) {
	l := newLab(t)
	d := l.tested("one")
	l.want(l.check(), Ready)
	unrelated := l.commit("", map[string]string{"z": "z\n"}, "from nothing")
	for name, tc := range map[string]struct {
		change func(r *Request)
		word   Word
		detail string
	}{
		"not a merge":             {func(r *Request) { r.New = l.commit(r.Head, map[string]string{"x": "x\n"}, "x") }, ShapeWrong, "parents"},
		"the parents turned":      {func(r *Request) { r.New = l.merge(r.Head, r.Old) }, ShapeWrong, "parents"},
		"three parents":           {func(r *Request) { r.New = l.octopus(r.Old, r.Head, unrelated) }, ShapeWrong, "parents"},
		"another head":            {func(r *Request) { r.Head = l.commit(r.Head, map[string]string{"x": "x\n"}, "x") }, ShapeWrong, "parents"},
		"something slipped in":    {func(r *Request) { r.New = l.slipped(r.Old, r.Head) }, ShapeWrong, "tree"},
		"a member that is not in": {func(r *Request) { r.Members = []string{r.Old, unrelated} }, ShapeWrong, "member"},
		"a member nobody knows":   {func(r *Request) { r.Members = []string{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} }, ShapeWrong, "member"},
		"a head without old": {func(r *Request) {
			r.Head = l.commit("", map[string]string{"y": "y\n"}, "elsewhere")
			r.New = l.merge(r.Old, r.Head)
		}, ShapeWrong, "head-behind"},
	} {
		r := d
		tc.change(&r)
		l.collect(DevelopNextBranch, r.New)
		l.collect("feature/keep", unrelated)
		l.request(r)
		if o := l.push()[0]; o.Word != tc.word || o.Detail != tc.detail {
			t.Errorf("%s: %+v", name, o)
		}
	}
	if l.farHead("develop") != l.develop {
		t.Fatal("develop moved")
	}
}

func (l *lab) octopus(parents ...string) string {
	args := []string{"commit-tree", "-F", "-"}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	return l.gitWith(l.src, "octopus", append(args, parents[1]+"^{tree}")...)
}

// slipped is a merge that holds a file which is in neither parent.
func (l *lab) slipped(old, head string) string {
	extra := l.commit(head, map[string]string{"extra.txt": "x\n"}, "extra")
	return l.gitWith(l.src, "Merge into develop", "commit-tree", "-F", "-", "-p", old, "-p", head, extra+"^{tree}")
}
