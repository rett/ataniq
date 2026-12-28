package pushrequest

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestTheWholeWay: a feature is pushed and tested, its merge goes to develop,
// and the run there is found. Every row of the checks passes once here.
func TestTheWholeWay(t *testing.T) {
	l := newLab(t)
	f := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.check(), Ready)
	l.untouched()
	if len(l.gh.asked) != 0 || l.read(l.s.Journal+"/"+journalName) != "" {
		t.Fatalf("check asked GitHub (%q) or wrote the journal", l.gh.asked)
	}
	out := l.push()
	l.want(out, Pushed, RunStarted)
	if out[0].New != f.New || out[0].Origin != f.New || out[0].Nonce != f.Nonce || !slices.Equal(out[1].Runs, []int64{1001}) || out[0].Time == "" {
		t.Fatalf("outcomes %+v", out)
	}
	if l.farHead("feature/one") != f.New || l.pushes() != 1 {
		t.Fatal("GitHub does not hold the commit")
	}
	calls := l.read(l.calls)
	for _, want := range []string{"-F /dev/null", "-i " + l.dir + "/key", "IdentitiesOnly=yes", "IdentityAgent=none", "StrictHostKeyChecking=yes",
		"UserKnownHostsFile=" + l.dir + "/known_hosts", "git@github.com git-receive-pack 'example/demo.git'"} {
		if !strings.Contains(calls, want) {
			t.Errorf("the ssh command has no %q: %s", want, calls)
		}
	}

	// A repeat gives the noted outcome and does nothing.
	out = l.push()
	l.want(out, Pushed)
	if !out[0].Noted || l.pushes() != 1 || l.gh.starts != 1 {
		t.Fatalf("the repeat did something: %+v, %d pushes, %d starts", out, l.pushes(), l.gh.starts)
	}
	l.want(l.check(), Pushed)
	l.refused(l.verdict(""), RunWaits, "running")
	l.gh.end("success")
	l.want(l.verdict(f.New), RunPassed)
	l.want(l.verdict(""), NoRun)

	r := Request{Kind: KindDevelop, Branch: "develop", Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New),
		Members: []string{f.New, l.develop}}
	l.collect(DevelopNextBranch, r.New)
	r.Nonce = l.request(r)
	l.refused(l.check(), ReviewOpen, "no-record")
	l.record(r, 0)
	l.want(l.check(), Ready)
	l.gh.mu.Lock()
	l.gh.add(eventPush, "develop", r.New)
	l.gh.mu.Unlock()
	out = l.push()
	l.want(out, Pushed, RunStarted)
	if l.farHead("develop") != r.New || l.pushes() != 2 || l.gh.starts != 1 || out[1].Runs[0] != 1002 {
		t.Fatalf("develop: %+v, %d pushes, %d starts", out, l.pushes(), l.gh.starts)
	}
	l.gh.end("failure")
	l.refused(l.verdict(r.New), RunFailed, "test")
	st := l.do(func(p *Program) error { return p.Status("") })
	l.want(st, RunPassed, RunFailed)
	l.want(l.do(func(p *Program) error { return p.Status(f.New) }), RunPassed)

	// The next push to the feature branch goes from its old commit.
	next := Request{Kind: KindFeature, Branch: f.Branch, Old: f.New, New: l.commit(r.New, map[string]string{"two.txt": "2\n"}, "more")}
	l.collect(next.Branch, next.New)
	l.request(next)
	l.want(l.push(), Pushed, RunStarted)
	if l.farHead(f.Branch) != next.New {
		t.Fatal("the feature branch did not move")
	}
	if tags := l.gitIn(l.far, "for-each-ref", "--format=%(refname)"); tags != "refs/heads/develop\nrefs/heads/feature/one" {
		t.Fatalf("GitHub holds other refs: %s", tags)
	}
}

// TestDevelopNext: the merge is taken from develop-next while the lead's develop
// is still at old, or is not there, and it goes to develop on GitHub and nowhere
// else.
func TestDevelopNext(t *testing.T) {
	for _, there := range []bool{true, false} {
		l := newLab(t)
		r := l.tested("one")
		if !there {
			l.uncollect(developBranch)
		}
		l.gh.add(eventPush, developBranch, r.New)
		l.write("scan-secret", "#!/bin/sh\ntee '"+l.dir+"/given' >/dev/null; echo '{\"findings\":0}'\n", 0o755)
		l.want(l.check(), Ready)
		out := l.push()
		l.want(out, Pushed, RunStarted)
		for _, o := range append(out, l.do(func(p *Program) error { return p.Status(r.New) })...) {
			if o.Branch != developBranch {
				t.Errorf("the outcome names the branch %q", o.Branch)
			}
		}
		if refs := l.gitIn(l.far, "for-each-ref", "--format=%(refname) %(objectname)"); refs != "refs/heads/develop "+r.New+"\nrefs/heads/feature/one "+r.Head {
			t.Errorf("GitHub holds %s", refs)
		}
		// The name of the lead's branch leaves this machine in no way.
		given := l.read(l.dir + "/given")
		for where, text := range map[string]string{"the journal": l.read(l.s.Journal + "/" + journalName),
			"the ssh command": l.read(l.calls), "GitHub's log": l.read(l.moves), "what is scanned": given} {
			if strings.Contains(text, DevelopNextBranch) {
				t.Errorf("%s names %s", where, DevelopNextBranch)
			}
		}
		if !strings.HasPrefix(given, "branch develop\n") {
			t.Error("the scanner did not get the name of GitHub's branch")
		}
	}
}

// TestDevelopNextMovesOn: a request that is done is answered from the journal,
// wherever the lead's branches stand by then.
func TestDevelopNextMovesOn(t *testing.T) {
	l := newLab(t)
	r := l.tested("one")
	l.gh.add(eventPush, developBranch, r.New)
	l.want(l.push(), Pushed, RunStarted)
	for name, move := range map[string]func(){
		"the lead's develop came after": func() { l.collect(developBranch, r.New) },
		"another merge is on it": func() {
			l.collect(DevelopNextBranch, l.merge(r.New, l.commit(r.New, map[string]string{"x": "x\n"}, "x")))
		},
		"it is gone": func() { l.uncollect(DevelopNextBranch) },
	} {
		l.collect(DevelopNextBranch, r.New)
		move()
		out := l.push()
		l.want(out, Pushed)
		if !out[0].Noted || out[0].New != r.New || out[0].Branch != developBranch {
			t.Errorf("%s: %+v", name, out)
		}
		l.want(l.check(), Pushed)
	}
	// So is a new request for the same merge.
	l.uncollect(DevelopNextBranch)
	nonce := l.request(r)
	out := l.push()
	l.want(out, Pushed, RunStarted)
	l.repeated(out, nonce, 2, 1)
}

// TestOwnBranchesStayHere: no request takes a branch ataniq/... to GitHub, or
// names one in the place of a branch there.
func TestOwnBranchesStayHere(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	d := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: r.New, Feature: r.Branch, New: l.merge(l.develop, r.New)}
	for _, own := range []string{DevelopNextBranch, RequestsBranch} {
		for _, old := range []string{noneID, l.develop} {
			f := r
			f.Branch, f.Old = own, old
			l.collect(own, f.New)
			l.request(f)
			l.refused(l.push(), Malformed, "branch")
		}
		m := d
		m.Branch = own
		l.collect(own, m.New)
		l.request(m)
		l.refused(l.push(), Malformed, "branch")
		m = d
		m.Feature = own
		l.request(m)
		l.refused(l.push(), Malformed, "branch")
	}
	l.untouched()
}

// TestOriginMoved is check g.
func TestOriginMoved(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.github(r.Branch, l.develop)
	if o := l.refused(l.push(), OriginMoved, "branch"); o.Origin != l.develop {
		t.Errorf("origin %q", o.Origin)
	}
	if o := l.refused(l.push(), OriginMoved, "branch"); !o.Noted {
		t.Error("a closed request was checked again")
	}
	r.Old = r.New
	r.New = l.commit(r.Old, map[string]string{"x": "y"}, "next")
	l.collect(r.Branch, r.New)
	l.request(r)
	l.refused(l.push(), OriginMoved, "branch")
	l.gitIn(l.far, "update-ref", "-d", "refs/heads/feature/one")
	l.request(r)
	if o := l.refused(l.push(), OriginMoved, "branch"); o.Origin != noneID {
		t.Errorf("origin %q", o.Origin)
	}
	l.untouched()
}

// TestNotRead: GitHub that cannot be read refuses, closes nothing and leaves no
// line in the journal.
func TestNotRead(t *testing.T) {
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.must(os.Rename(l.far, l.far+".away"))
	l.refused(l.push(), NotRead, "branches")
	l.must(os.Rename(l.far+".away", l.far))
	if l.read(l.s.Journal+"/"+journalName) != "" {
		t.Error("the journal was written")
	}
	l.want(l.push(), Pushed, RunStarted)
}

// TestNewBranchHoldsDevelop is check h, and the second scan that it makes when
// this machine's develop is ahead of GitHub's.
func TestNewBranchHoldsDevelop(t *testing.T) {
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	ahead := l.commit(l.develop, map[string]string{"b.txt": "b\n"}, "ahead")
	l.github("develop", ahead)
	if o := l.refused(l.push(), NotForward, "develop"); o.Origin != ahead {
		t.Errorf("origin %q", o.Origin)
	}
	l.untouched()

	l = newLab(t)
	hidden := l.commit(l.develop, map[string]string{"b.txt": "SECRETMARK\n"}, "only on this machine")
	l.gitIn(l.src, "push", "--quiet", l.s.Mirror, hidden+":refs/heads/develop")
	r := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.commit(hidden, map[string]string{"b.txt": "b\n"}, "two")}
	l.collect(r.Branch, r.New)
	l.request(r)
	l.want(l.check(), Ready)
	l.refused(l.push(), ScanRefused, "secret-found")
	l.untouched()
}

// TestContentRule is check i.
func TestContentRule(t *testing.T) {
	flow := ".github/workflows/ci.yml"
	type c struct {
		files    map[string]string
		accept   map[string]string // path and accepted content
		rejected []string
	}
	for name, tc := range map[string]c{
		"another workflow":           {files: map[string]string{flow: "weak\n"}, rejected: []string{flow}},
		"a new file in .github":      {files: map[string]string{".github/x.yml": "x\n"}, rejected: []string{".github/x.yml"}},
		"a workflow is gone":         {files: map[string]string{flow: ""}, rejected: []string{flow}},
		"a listed script":            {files: map[string]string{"scripts/publish.sh": "evil\n"}, rejected: []string{"scripts/publish.sh"}},
		"an accepted content":        {files: map[string]string{flow: "new\n"}, accept: map[string]string{flow: "new\n"}},
		"another content accepted":   {files: map[string]string{flow: "weak\n"}, accept: map[string]string{flow: "new\n"}, rejected: []string{flow}},
		"another path accepted":      {files: map[string]string{flow: "new\n"}, accept: map[string]string{"scripts/publish.sh": "new\n"}, rejected: []string{flow}},
		"a file beside a listed one": {files: map[string]string{"scripts/publish.sh.txt": "x\n", "scripts/other.sh": "x\n", ".githubx": "x\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.feature("one", tc.files)
			if tc.accept != nil {
				var list []string
				for p, text := range tc.accept {
					list = append(list, `{"path":"`+p+`","blob":"`+l.blob(text)+`","date":"2026-01-02"}`)
				}
				l.write("acceptance.json", `{"accepted":[`+strings.Join(list, ",")+`]}`, 0o600)
			}
			out := l.push()
			if tc.rejected == nil {
				l.want(out, Pushed, RunStarted)
				return
			}
			if o := l.refused(out, OwnerFirst, "content"); !slices.Equal(o.Paths, tc.rejected) || o.PathCount != len(tc.rejected) {
				t.Errorf("paths %q, want %q", o.Paths, tc.rejected)
			}
			l.untouched()
		})
	}

	t.Run("an old workflow without a change", func(t *testing.T) {
		// The branch holds develop, so check h passes, but a merge brought the old
		// file back: no commit of its own touches the path against its parent.
		l := newLab(t)
		old := l.commit(l.develop, map[string]string{"x.txt": "x\n"}, "cut early")
		strong := l.commit(l.develop, map[string]string{flow: "stronger\n"}, "stronger")
		l.github("develop", strong)
		r := Request{Kind: KindFeature, Branch: "feature/old", Old: noneID, New: l.gitWith(l.src, "keep mine", "commit-tree", "-F", "-", "-p", old, "-p", strong, old+"^{tree}")}
		l.collect(r.Branch, r.New)
		l.request(r)
		l.refused(l.push(), OwnerFirst, "content")

		// An existing branch that never moved: the old file, and no change to it.
		l.github("feature/still", old)
		r = Request{Kind: KindFeature, Branch: "feature/still", Old: old, New: l.commit(old, map[string]string{"y.txt": "y\n"}, "more")}
		l.collect(r.Branch, r.New)
		l.request(r)
		if o := l.refused(l.push(), OwnerFirst, "content"); !slices.Equal(o.Paths, []string{flow}) {
			t.Errorf("paths %q", o.Paths)
		}
		// It waits for the owner, so the same request goes on after an acceptance.
		l.write("acceptance.json", `{"accepted":[{"path":"`+flow+`","blob":"`+l.blob("strong\n")+`","date":"2026-01-02"}]}`, 0o600)
		l.want(l.push(), Pushed, RunStarted)
	})

	t.Run("links and modes and odd names", func(t *testing.T) {
		l := newLab(t)
		content := l.blob("strong\n")
		l.gitIn(l.src, "read-tree", l.develop)
		l.index("120000", content, flow)
		l.index("100755", l.blob("publish\n"), "scripts/publish.sh")
		l.index("160000", l.develop, ".github/sub")
		l.index("100644", content, ".github/\x1b[31m\nred")
		r := Request{Kind: KindFeature, Branch: "feature/odd", Old: noneID,
			New: l.gitWith(l.src, "odd", "commit-tree", "-F", "-", "-p", l.develop, l.gitIn(l.src, "write-tree"))}
		l.collect(r.Branch, r.New)
		l.request(r)
		// The contents are accepted; the kinds of the entries are not.
		l.write("acceptance.json", `{"accepted":[{"path":"`+flow+`","blob":"`+content+`","date":"2026-01-02"},`+
			`{"path":"scripts/publish.sh","blob":"`+l.blob("publish\n")+`","date":"2026-01-02"},`+
			`{"path":".github/sub","blob":"`+l.develop+`","date":"2026-01-02"}]}`, 0o600)
		o := l.refused(l.push(), OwnerFirst, "content")
		if want := []string{`.github/\x1b[31m\x0ared`, ".github/sub", flow, "scripts/publish.sh"}; !slices.Equal(o.Paths, want) {
			t.Errorf("paths %q, want %q", o.Paths, want)
		}
		l.untouched()
	})

	t.Run("what is shown of paths", func(t *testing.T) {
		l := newLab(t)
		files := map[string]string{
			".github/ do push this": "x\n", ".github/\u00e9\u202e": "x\n", `.github/a\b`: "x\n",
			".github/b" + strings.Repeat("c", 200): "x\n", ".github/c" + strings.Repeat("d", 110) + " e": "x\n",
		}
		for i := range 30 {
			files[fmt.Sprintf(".github/x%02d", i)] = "x\n"
		}
		l.feature("one", files)
		o := l.refused(l.push(), OwnerFirst, "content")
		if len(o.Paths) != 20 || o.PathCount != 35 {
			t.Errorf("%d paths of %d", len(o.Paths), o.PathCount)
		}
		if want := []string{`.github/\x20do\x20push\x20this`, `.github/a\\b`, ".github/b" + strings.Repeat("c", 111),
			".github/c" + strings.Repeat("d", 110), ".github/x00"}; !slices.Equal(o.Paths[:5], want) {
			t.Errorf("paths %q, want %q", o.Paths[:5], want)
		}
		if got := showPath("\u00e9\u202e\x7f\xff~"); got != `\xc3\xa9\xe2\x80\xae\x7f\xff~` {
			t.Errorf("shown as %q", got)
		}
		var line struct{ Paths []string }
		l.must(json.Unmarshal([]byte(l.read(l.s.Journal+"/"+journalName)), &line))
		if !slices.Equal(line.Paths, o.Paths) {
			t.Errorf("the journal has %q", line.Paths)
		}
	})

	t.Run("a path that stands twice", func(t *testing.T) {
		l := newLab(t)
		// The trees are written into the mirror by hand: no git makes them, and
		// the ordinary way into a mirror refuses them.
		in := func(stdin string, args ...string) string { return l.gitWith(l.s.Mirror, stdin, args...) }
		type item struct{ mode, name, id string }
		tree := func(items ...item) string {
			raw := ""
			for _, i := range items {
				id, err := hex.DecodeString(i.id)
				l.must(err)
				raw += strings.TrimPrefix(i.mode, "0") + " " + i.name + "\x00" + string(id)
			}
			return in(raw, "hash-object", "-t", "tree", "-w", "--literally", "--stdin")
		}
		file := func(name, text string) item { return item{modeFile, name, in(text, "hash-object", "-w", "--stdin")} }
		dir := func(name string, items ...item) item { return item{modeTree, name, tree(items...)} }
		strong, weak := file("ci.yml", "strong\n"), file("ci.yml", "weak\n")
		a, github := file("a.txt", "a\n"), dir(".github", dir("workflows", strong))
		scripts := dir("scripts", file("publish.sh", "publish\n"))

		for name, top := range map[string][]item{
			"a folder, the weak one first":      {dir(".github", dir("workflows", weak)), github, a, scripts},
			"a folder below":                    {dir(".github", dir("workflows", weak), dir("workflows", strong)), a, scripts},
			"two folders without a common file": {dir(".github", dir("workflows"), dir("workflows", strong)), a, scripts},
			"a judged file":                     {dir(".github", dir("workflows", weak, strong)), a, scripts},
			"a file that is not judged":         {github, a, scripts, dir("z", a, a)},
			"a link beside a folder":            {github, a, dir("z", item{"120000", "y", a.id}, dir("y", a)), scripts},
		} {
			r := Request{Kind: KindFeature, Branch: "feature/one", Old: noneID}
			r.New = in(name, "commit-tree", "-p", l.develop, "-F", "-", tree(top...))
			in("", "update-ref", "refs/leads/lead/heads/"+r.Branch, r.New)
			l.request(r)
			if o := l.push()[0]; o.Word != ShapeWrong || o.Detail != "path-twice" {
				t.Errorf("%s: %+v", name, o)
			}
		}
		l.untouched()

		request := file("c0de.json", "{}")
		in("", "update-ref", "refs/leads/lead/heads/"+RequestsBranch,
			in("request", "commit-tree", "-F", "-", tree(dir("r", request, request))))
		l.refused(l.push(), Malformed, "tree")

		// The same files, each once, are fine.
		r := Request{Kind: KindFeature, Branch: "feature/one", Old: noneID}
		r.New = in("once", "commit-tree", "-p", l.develop, "-F", "-", tree(github, a, scripts))
		in("", "update-ref", "refs/leads/lead/heads/"+r.Branch, r.New)
		l.request(r)
		l.want(l.push(), Pushed, RunStarted)
	})

	t.Run("an acceptance file that is not one", func(t *testing.T) {
		l := newLab(t)
		l.feature("one", map[string]string{flow: "new\n"})
		for _, text := range []string{``, `[]`, `{"accepted":[{"path":"a","blob":"b","date":"2026-01-02"}]}`,
			`{"accepted":[{"path":"a","blob":"` + l.develop + `","date":"soon"}]}`,
			`{"accepted":[{"path":"a","blob":"` + l.develop + `","date":"2026-01-02","by":"x"}]}`} {
			l.write("acceptance.json", text, 0o600)
			out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
			if !isStopped(err) {
				t.Errorf("%q: no error", text)
			}
			l.want(out, Stopped)
		}
		l.untouched()
	})
}

// TestTestedFeature is check j.
func TestTestedFeature(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(l *lab)
		word    Word
		detail  string
	}{
		"the run is at work":    {func(l *lab) { l.gh.runs[0].attempts[0] = fakeAttempt{status: "queued"} }, RunWaits, "running"},
		"a test failed":         {func(l *lab) { l.gh.end("failure") }, RunFailed, "test"},
		"a lost runner":         {func(l *lab) { l.gh.end("lost") }, RunBroken, "no-verdict"},
		"cancelled":             {func(l *lab) { l.gh.end("cancelled") }, RunBroken, "no-verdict"},
		"out of time":           {func(l *lab) { l.gh.end("timed_out") }, RunBroken, "no-verdict"},
		"a part did not run":    {func(l *lab) { l.gh.runs[0].attempts[0].jobs[1] = job("tags", "skipped") }, RunBroken, "job-missing"},
		"a part is not there":   {func(l *lab) { l.gh.runs[0].attempts[0].jobs = []ghJob{job("suite", "success")} }, RunBroken, "job-missing"},
		"a part failed quietly": {func(l *lab) { l.gh.runs[0].attempts[0].jobs[0] = job("suite", "failure", "failure") }, RunFailed, "test"},
		"one of two parts of a name failed": {func(l *lab) {
			l.gh.runs[0].attempts[0].jobs = append(l.gh.runs[0].attempts[0].jobs, job("suite", "cancelled"))
		}, RunBroken, "job-missing"},
		"a failure repeated until it passed": {func(l *lab) {
			l.gh.end("failure")
			l.gh.runs[0].attempts = append(l.gh.runs[0].attempts, fakeAttempt{})
			l.gh.end("success")
		}, RunFailed, "test"},
		"the run of another commit": {func(l *lab) { l.gh.runs[0].HeadSHA = l.develop }, RunBroken, "other-run"},
		"the run of another file":   {func(l *lab) { l.gh.runs[0].Path = ".github/workflows/ci.yml.yml" }, RunBroken, "other-run"},
		"GitHub is silent": {func(l *lab) {
			l.gh.onAny = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(500); return true }
		}, NotRead, "runs"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			r := l.tested("one")
			before := l.pushes()
			tc.prepare(l)
			o := l.refused(l.push(), tc.word, tc.detail)
			if l.pushes() != before || l.farHead("develop") != l.develop {
				t.Fatal("develop moved")
			}
			if o.Nonce != r.Nonce || (tc.word != NotRead && !slices.Equal(o.Runs, []int64{1001})) {
				t.Errorf("outcome %+v", o)
			}
			if tc.word == RunFailed {
				// Final for the commit, whatever GitHub shows later.
				l.gh.runs[0].attempts = l.gh.runs[0].attempts[:1]
				l.gh.end("success")
				if o := l.refused(l.push(), RunFailed, "test"); !o.Noted {
					t.Error("the failure was judged again")
				}
				r.Nonce = l.request(r)
				l.refused(l.push(), RunFailed, "test")
				l.refused(l.again(r.Head), RunFailed, "test")
				return
			}
			// Everything else can be tried again with the same request.
			l.gh.onAny = nil
			l.gh.runs[0].HeadSHA, l.gh.runs[0].Path = r.Head, ".github/workflows/ci.yml@refs/heads/feature/one"
			l.gh.end("success")
			l.gh.add(eventPush, "develop", r.New)
			l.want(l.push(), Pushed, RunStarted)
		})
	}

	t.Run("a feature that this program did not push", func(t *testing.T) {
		l := newLab(t)
		head := l.commit(l.develop, map[string]string{"x": "x\n"}, "by hand")
		l.github("feature/hand", head)
		r := Request{Kind: KindDevelop, Branch: "develop", Old: l.develop, Head: head, Feature: "feature/hand", New: l.merge(l.develop, head)}
		l.collect(DevelopNextBranch, r.New)
		l.record(r, 0)
		l.request(r)
		l.refused(l.check(), NoRun, "not-pushed")
		l.refused(l.push(), NoRun, "not-pushed")
	})

	t.Run("a failed commit under another name", func(t *testing.T) {
		// noted: the failure is in the journal before the second request.
		for _, noted := range []bool{true, false} {
			l := newLab(t)
			one := l.feature("one", map[string]string{"one.txt": "1\n"})
			l.want(l.push(), Pushed, RunStarted)
			l.gh.end("failure")
			if noted {
				l.want(l.verdict(one.New), RunFailed)
			}
			two := one
			two.Branch = "feature/two"
			l.collect(two.Branch, two.New)
			two.Nonce = l.request(two)
			if noted {
				l.refused(l.check(), RunFailed, "test")
			}
			calls := l.read(l.calls)
			o := l.refused(l.push(), RunFailed, "test")
			if o.Nonce != two.Nonce || o.Branch != two.Branch || !slices.Equal(o.Runs, []int64{1001}) {
				t.Errorf("outcome %+v", o)
			}
			if l.pushes() != 1 || l.gh.starts != 1 || l.read(l.calls) != calls {
				t.Fatalf("%d pushes and %d starts", l.pushes(), l.gh.starts)
			}
			if o := l.refused(l.push(), RunFailed, "test"); !o.Noted {
				t.Error("the request is not closed")
			}
			// A new commit on top is another one.
			l.feature("two", map[string]string{"one.txt": "2\n"})
			l.want(l.push(), Pushed, RunStarted)
		}
	})

	t.Run("a merge of a commit that failed under another name", func(t *testing.T) {
		l := newLab(t)
		one := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.want(l.push(), Pushed, RunStarted)
		// The run of the first name is at work, so the second is no bad request.
		two := one
		two.Branch = "feature/two"
		l.collect(two.Branch, two.New)
		l.request(two)
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		l.want(l.verdict(two.New), RunWaits, RunWaits)
		d := Request{Version: 1, Kind: KindDevelop, Branch: "develop", Old: l.develop, Head: two.New, Feature: two.Branch, New: l.merge(l.develop, two.New)}
		l.collect(DevelopNextBranch, d.New)
		l.record(d, 0)
		l.request(d)
		l.want(l.check(), Ready)
		failed := l.gh.runs[0]
		failed.attempts[0] = fakeAttempt{status: "completed", conclusion: "failure", jobs: []ghJob{job("suite", "failure", "failure")}}
		if o := l.refused(l.push(), RunFailed, "test"); !slices.Equal(o.Runs, []int64{1001}) {
			t.Errorf("outcome %+v", o)
		}
		l.request(d)
		l.refused(l.check(), RunFailed, "test")
		if o := l.refused(l.again(two.New), RunFailed, "test"); o.Branch != two.Branch {
			t.Errorf("outcome %+v", o)
		}
		if l.farHead("develop") != l.develop || l.gh.starts != 2 {
			t.Fatalf("develop moved, or %d starts", l.gh.starts)
		}
	})

	t.Run("a commit without a verdict under another name", func(t *testing.T) {
		l := newLab(t)
		one := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("lost")
		l.want(l.verdict(one.New), RunBroken)
		one.Branch = "feature/two"
		l.collect(one.Branch, one.New)
		l.request(one)
		l.want(l.push(), Pushed, RunStarted)
	})

	t.Run("pushed under another name", func(t *testing.T) {
		l := newLab(t)
		r := l.tested("one")
		r.Feature = "feature/two"
		l.request(r)
		l.refused(l.push(), NoRun, "not-pushed")
	})
}

// TestReviewRecord is check k.
func TestReviewRecord(t *testing.T) {
	l := newLab(t)
	r := l.tested("one")
	name := "journal/reviews/" + r.Old + "-" + r.Head + ".json"
	good := l.read(l.dir + "/" + name)
	before := l.pushes()
	for text, detail := range map[string]string{
		"": "bad-record", "{}": "bad-record",
		strings.Replace(good, `"high_open":0`, `"high_open":1`, 1):                "high-open",
		strings.Replace(good, `"high_open":0`, `"high_open":-1`, 1):               "bad-record",
		strings.Replace(good, `"high_open":0`, `"high_open":0,"high_open":0`, 1):  "bad-record",
		strings.Replace(good, `"high_open":0`, `"high_open":0,"note":"fine"`, 1):  "bad-record",
		strings.Replace(good, r.Head, r.New, 1):                                   "bad-record",
		strings.Replace(good, `"new":"`+r.New, `"new":"`+r.Head, 1):               "other-merge",
		strings.Replace(good, r.New, r.New[:39], 1):                               "bad-record",
		strings.Replace(good, `"new":"`+r.New+`",`, ``, 1):                        "bad-record",
		strings.Replace(good, `"accept"`, `"reject"`, 1):                          "not-accepted",
		strings.Replace(good, `"accept"`, `"Accept"`, 1):                          "not-accepted",
		strings.Replace(good, `"accept"`, `""`, 1):                                "not-accepted",
		strings.Replace(good, `"accept"`, `true`, 1):                              "bad-record",
		strings.Replace(good, `"verdict":"accept",`, ``, 1):                       "bad-record",
		strings.Replace(good, `second-reader`, ``, 1):                             "bad-record",
		strings.Replace(good, `second-reader`, `Second reader`, 1):                "bad-record",
		strings.Replace(good, `second-reader`, `-second`, 1):                      "bad-record",
		strings.Replace(good, `second-reader`, strings.Repeat("a", 41), 1):        "bad-record",
		strings.Replace(good, `"reviewer":"second-reader",`, ``, 1):               "bad-record",
		strings.Replace(good, `"date":"2026-01-02"`, `"date":"yesterday"`, 1):     "bad-record",
		strings.Replace(good, `"version":1`, `"version":2`, 1):                    "bad-record",
		strings.Replace(good, `"high_open":0`, `"high_open":null`, 1):             "bad-record",
		strings.Replace(good, `"date":"2026-01-02"`, `"date":"2026-01-02"} {`, 1): "bad-record",
	} {
		if text == good {
			t.Fatalf("a case for %s changes nothing", detail)
		}
		l.write(name, text, 0o600)
		l.refused(l.check(), ReviewOpen, detail)
		l.refused(l.push(), ReviewOpen, detail)
	}
	l.write(name, strings.Replace(good, `second-reader`, strings.Repeat("a", 40), 1), 0o600)
	l.want(l.check(), Ready)

	// Another merge of the same two commits, with the same files, says something
	// else in its message. The record is not for it.
	l.write(name, good, 0o600)
	other := r
	other.New = l.gitWith(l.src, "Merge into develop [skip ci]", "commit-tree", "-F", "-", "-p", r.Old, "-p", r.Head, r.Head+"^{tree}")
	l.collect(DevelopNextBranch, other.New)
	l.request(other)
	l.refused(l.check(), ReviewOpen, "other-merge")
	l.refused(l.push(), ReviewOpen, "other-merge")
	l.collect(DevelopNextBranch, r.New)
	l.request(r)

	l.write(name, good, 0o622)
	l.refused(l.push(), ReviewOpen, "bad-record")
	l.must(os.Remove(l.dir + "/" + name))
	l.refused(l.push(), ReviewOpen, "no-record")
	if l.pushes() != before {
		t.Fatal("develop moved")
	}
	l.write(name, good, 0o600)
	l.gh.add(eventPush, "develop", r.New)
	l.want(l.push(), Pushed, RunStarted)
}

// TestDevelopOnItsWay is check l.
func TestDevelopOnItsWay(t *testing.T) {
	l := newLab(t)
	d := l.tested("one")
	before := l.pushes()

	carry := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.commit(d.New, map[string]string{"two": "2\n"}, "on the merge")}
	l.collect(carry.Branch, carry.New)
	l.request(carry)
	l.refused(l.push(), DevelopOpen, "merge") // only develop-next holds the merge

	// The lead's develop holds it, and develop-next does not or is gone.
	l.collect(developBranch, d.New)
	l.collect(DevelopNextBranch, l.develop)
	l.refused(l.push(), DevelopOpen, "merge")
	l.uncollect(DevelopNextBranch)
	l.refused(l.push(), DevelopOpen, "merge")

	// Neither holds it, but the request is noted and open.
	l.collect(DevelopNextBranch, d.New)
	l.record(d, 1)
	d.Nonce = l.request(d)
	l.refused(l.push(), ReviewOpen, "high-open")
	l.collect(developBranch, l.develop)
	l.collect(DevelopNextBranch, l.develop)
	l.request(carry)
	l.refused(l.push(), DevelopOpen, "merge")
	if l.pushes() != before {
		t.Fatal("GitHub moved")
	}

	// A feature without the merge goes through meanwhile.
	l.feature("three", map[string]string{"three": "3\n"})
	l.want(l.push(), Pushed, RunStarted)

	// When develop is on GitHub the first one goes through too.
	l.gh.runs[0].attempts[0].status = "completed"
	l.record(d, 0)
	l.collect(DevelopNextBranch, d.New)
	l.request(d)
	l.gh.add(eventPush, "develop", d.New)
	l.want(l.push(), Pushed, RunStarted)
	l.request(carry)
	l.want(l.push(), Pushed, RunStarted)
}

// TestDevelopNextLeftBehind: a merge that was refused for good stays on
// develop-next. It holds up only a feature that contains it, until the lead has
// built the branch again.
func TestDevelopNextLeftBehind(t *testing.T) {
	l := newLab(t)
	d := l.tested("one")
	good, wrong := d.New, l.slipped(d.Old, d.Head)
	d.New = wrong
	l.collect(DevelopNextBranch, wrong)
	l.request(d)
	l.refused(l.push(), ShapeWrong, "tree")

	l.feature("two", map[string]string{"two": "2\n"})
	l.want(l.push(), Pushed, RunStarted)

	carry := Request{Version: 1, Kind: KindFeature, Branch: "feature/three", Old: noneID,
		New: l.commit(wrong, map[string]string{"three": "3\n"}, "on the wrong merge")}
	l.collect(carry.Branch, carry.New)
	carry.Nonce = l.request(carry)
	l.refused(l.push(), DevelopOpen, "merge")

	d.New = good
	l.collect(DevelopNextBranch, good)
	l.request(d)
	l.want(l.check(), Ready)
	// The request of the feature did not close, so the same one goes on.
	l.ask(file{modeFile, carry.Nonce + ".json", form(carry)})
	l.want(l.push(), Pushed, RunStarted)
}

// TestDevelopNextGivenUp: a merge whose request can be tried again stays on its
// way when the lead builds the branch again, until the same request is answered
// once more, with tip-moved.
func TestDevelopNextGivenUp(t *testing.T) {
	l := newLab(t)
	d := l.tested("one")
	l.record(d, 1)
	l.refused(l.push(), ReviewOpen, "high-open")
	l.collect(DevelopNextBranch, l.develop)

	carry := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.commit(d.New, map[string]string{"two": "2\n"}, "on the merge")}
	l.collect(carry.Branch, carry.New)
	l.request(carry)
	l.refused(l.push(), DevelopOpen, "merge")

	l.ask(file{modeFile, d.Nonce + ".json", form(d)})
	l.refused(l.push(), TipMoved, "collected")
	l.request(carry)
	l.want(l.push(), Pushed, RunStarted)
}

// TestTheLease: somebody moves the branch after the checks. git's lease holds,
// and the outcome says what GitHub holds and never that it was pushed.
func TestTheLease(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	other := l.commit(l.develop, map[string]string{"o": "o\n"}, "somebody else")
	// The ssh script moves the branch before it serves the push.
	l.gitIn(l.src, "push", "--quiet", l.far, other+":refs/keep/other")
	l.must(os.WriteFile(l.moves, nil, 0o600))
	l.write("ssh", "#!/bin/sh\ngit --git-dir='"+l.far+"' update-ref refs/heads/"+r.Branch+" "+other+"\nexec git-receive-pack '"+l.far+"'\n", 0o755)
	if o := l.refused(l.push(), Unclear, "other-commit"); o.Origin != other {
		t.Errorf("origin %q", o.Origin)
	}
	if l.farHead(r.Branch) != other || l.pushes() != 0 {
		t.Fatal("the push went over another commit")
	}
	l.refused(l.push(), Unclear, "other-commit")
	l.refused(l.check(), Unclear, "other-commit")
	l.refused(l.verdict(""), Unclear, "other-commit")
	if l.gh.starts != 0 {
		t.Error("a run was started")
	}
}

// TestLostReply: the push is made and the connection ends without a word.
func TestLostReply(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	// The far side is killed after it moved the branch and before it answers.
	l.write("far.git/hooks/post-receive", "#!/bin/sh\ncat >>'"+l.moves+"'\nkill -9 $PPID\n", 0o755)
	l.want(l.push(), Pushed, RunStarted)
	if l.pushes() != 1 || l.farHead(r.Branch) != r.New {
		t.Fatalf("%d pushes", l.pushes())
	}

	// The far side does not answer at all: nothing is claimed, and the next
	// start makes the push once.
	l = newLab(t)
	r = l.feature("one", map[string]string{"one.txt": "1\n"})
	script := l.read(l.dir + "/ssh")
	l.write("ssh", "#!/bin/sh\nexit 255\n", 0o755)
	l.refused(l.push(), Unclear, "not-there")
	l.refused(l.verdict(""), Unclear, "not-there")
	l.write("ssh", script, 0o755)
	l.want(l.push(), Pushed, RunStarted)
	if l.pushes() != 1 || l.gh.starts != 1 || l.farHead(r.Branch) != r.New {
		t.Fatalf("%d pushes, %d starts", l.pushes(), l.gh.starts)
	}
}

// TestStart covers how the start of the test workflow can end.
func TestStart(t *testing.T) {
	drop := func(w http.ResponseWriter) {
		c, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			c.Close()
		}
	}
	t.Run("the reply is lost and the run is there", func(t *testing.T) {
		l := newLab(t)
		l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
			l.gh.add(eventStart, ref, l.farHead(ref))
			drop(w)
		}
		l.want(l.push(), Pushed, RunStarted)
		if l.gh.starts != 1 {
			t.Fatalf("%d starts", l.gh.starts)
		}
	})
	t.Run("the run shows up late", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.hidden = true
		out := l.push()
		l.want(out, Pushed, RunWaits)
		l.want(l.push(), Pushed, RunWaits)
		l.gh.hidden = false
		l.refused(l.verdict(r.New), RunWaits, "running")
		l.want(l.push(), Pushed)
		if l.gh.starts != 1 {
			t.Fatalf("%d starts", l.gh.starts)
		}
	})
	t.Run("the start is lost", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, _ string) { drop(w) }
		l.want(l.push(), Pushed, RunWaits)
		l.refused(l.again(r.New), RunWaits, "not-found")
		l.later(lostAfter)
		l.refused(l.verdict(r.New), RunBroken, "start-lost")
		if l.gh.starts != 1 {
			t.Fatalf("%d starts", l.gh.starts)
		}
		// Only the operator starts again.
		l.gh.onStart = nil
		l.want(l.again(r.New), RunStarted)
		l.gh.end("success")
		l.want(l.again(r.New), RunPassed)
		if l.gh.starts != 2 {
			t.Fatalf("%d starts", l.gh.starts)
		}
	})
	t.Run("GitHub refuses the start", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusUnprocessableEntity) }
		out := l.push()
		l.want(out, Pushed, RunBroken)
		if out[1].Detail != "start-refused" {
			t.Errorf("outcome %+v", out[1])
		}
		l.want(l.push(), Pushed)
		l.gh.onStart = nil
		l.want(l.again(r.New), RunStarted)
	})
	t.Run("a broken run is repeated and both ids are noted", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.want(l.push(), Pushed, RunStarted)
		l.want(l.again(r.New), RunWaits)
		l.gh.end("lost")
		out := l.again(r.New)
		l.want(out, RunStarted)
		if !slices.Equal(out[0].Runs, []int64{1001, 1002}) {
			t.Errorf("runs %v", out[0].Runs)
		}
		l.gh.end("failure")
		if o := l.refused(l.verdict(r.New), RunFailed, "test"); !slices.Equal(o.Runs, []int64{1001, 1002}) {
			t.Errorf("runs %v", o.Runs)
		}
		l.refused(l.again(r.New), RunFailed, "test")
		if l.gh.starts != 2 {
			t.Fatalf("%d starts", l.gh.starts)
		}
	})
	t.Run("the run took another commit", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
			l.gh.add(eventStart, ref, l.develop)
			w.WriteHeader(http.StatusNoContent)
		}
		out := l.push()
		l.want(out, Pushed, RunBroken)
		l.gh.end("success")
		l.refused(l.verdict(r.New), RunBroken, "other-run")
	})
	t.Run("two runs can be the one", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
			l.gh.add(eventStart, ref, r.New)
			l.gh.add(eventStart, ref, r.New)
			w.WriteHeader(http.StatusNoContent)
		}
		out := l.push()
		l.want(out, Pushed, RunBroken)
		if out[1].Detail != "more-than-one" || !slices.Equal(out[1].Runs, []int64{1001, 1002}) {
			t.Errorf("outcome %+v", out[1])
		}
		l.gh.end("success")
		l.refused(l.verdict(r.New), RunBroken, "more-than-one")
	})
	t.Run("an earlier run of another commit is not taken", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.add(eventStart, r.Branch, l.develop)
		l.gh.end("success")
		out := l.push()
		l.want(out, Pushed, RunStarted)
		if !slices.Equal(out[1].Runs, []int64{1002}) {
			t.Errorf("runs %v", out[1].Runs)
		}
	})
	t.Run("an earlier run of the commit counts", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.gh.add(eventStart, r.Branch, r.New)
		l.gh.end("success")
		out := l.push()
		l.want(out, Pushed, RunBroken)
		if out[1].Detail != "more-than-one" || !slices.Equal(out[1].Runs, []int64{1001, 1002}) {
			t.Errorf("outcome %+v", out[1])
		}
		l.gh.end("success")
		l.want(l.again(r.New), RunStarted)
		l.gh.end("success")
		l.want(l.verdict(r.New), RunPassed)
	})
	t.Run("again wants a pushed commit", func(t *testing.T) {
		l := newLab(t)
		l.refused(l.again(l.develop), NoRun, "not-pushed")
	})
	t.Run("no run on develop", func(t *testing.T) {
		l := newLab(t)
		r := l.tested("one")
		l.want(l.push(), Pushed, RunWaits)
		l.later(lostAfter)
		l.refused(l.verdict(r.New), RunBroken, "start-lost")
		l.gh.add(eventPush, "develop", r.New)
		l.refused(l.verdict(r.New), RunWaits, "running")
	})
}

// TestRedirect: the token goes to the one host and never after a redirect.
func TestRedirect(t *testing.T) {
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	reached := false
	l.gh.onAny = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/elsewhere" {
			reached = true
			return true
		}
		http.Redirect(w, r, l.gh.server.URL+"/elsewhere", http.StatusTemporaryRedirect)
		return true
	}
	l.want(l.push(), Pushed, NotRead)
	if reached || l.gh.starts != 0 {
		t.Fatal("the redirect was followed")
	}
	// The start itself: a redirect is a clear no.
	l.gh.onAny = nil
	l.gh.onStart = func(w http.ResponseWriter, r *http.Request, _ string) {
		http.Redirect(w, r, l.gh.server.URL+"/elsewhere", http.StatusTemporaryRedirect)
	}
	l.want(l.push(), Pushed, RunBroken)
	if l.gh.starts != 1 {
		t.Fatalf("%d starts", l.gh.starts)
	}
}

// TestCrash ends the program at every step in turn and starts it again. GitHub
// is moved once, a run is started at most once, and no success is claimed that
// was not read back.
func TestCrash(t *testing.T) {
	probe := newLab(t)
	probe.feature("one", map[string]string{"one.txt": "1\n"})
	probe.want(probe.push(), Pushed, RunStarted)
	steps := probe.steps
	if want := []string{"push-noted", "push-made", "push-read", "pushed-noted", "start-noted", "start-made", "run-seen"}; !slices.Equal(steps, want) {
		t.Fatalf("steps %q, want %q", steps, want)
	}
	for _, step := range steps {
		t.Run(step, func(t *testing.T) {
			l := newLab(t)
			r := l.feature("one", map[string]string{"one.txt": "1\n"})
			l.stop = step
			out, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
			if !stopped {
				t.Fatal("the program was not stopped")
			}
			if len(out) > 0 && l.farHead(r.Branch) != r.New {
				t.Fatalf("claimed %+v", out)
			}
			l.stop = ""
			out = l.push()
			if step == "start-noted" {
				// Nobody can know that the start was not made, so it is not made
				// again by itself.
				l.want(out, Pushed, RunWaits)
				if l.gh.starts != 0 {
					t.Fatalf("%d starts", l.gh.starts)
				}
				l.later(lostAfter)
				l.want(l.again(r.New), RunStarted)
			} else {
				l.want(out, Pushed, RunStarted)
			}
			l.want(l.push(), Pushed)
			if l.pushes() != 1 || l.gh.starts != 1 || l.farHead(r.Branch) != r.New {
				t.Fatalf("%d pushes, %d starts", l.pushes(), l.gh.starts)
			}
		})
	}
}

// TestCrashThenVerdict: verdict finds the end of a push too, and starts nothing.
func TestCrashThenVerdict(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.stop = "push-made"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
		t.Fatal("not stopped")
	}
	l.stop = ""
	l.want(l.do(func(p *Program) error { return p.Status("") }), Unclear)
	l.want(l.verdict(""), Pushed, NoRun)
	if l.gh.starts != 0 {
		t.Fatal("verdict started a run")
	}
	l.want(l.again(r.New), RunStarted)
}

// TestTwoAtOnce: a second start while the first is at work does nothing.
func TestTwoAtOnce(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	at, on := make(chan bool), make(chan bool)
	l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
		at <- true
		<-on
		l.gh.add(eventStart, ref, l.farHead(ref))
		w.WriteHeader(http.StatusNoContent)
	}
	done := make(chan []Outcome)
	go func() {
		var out []Outcome
		p, err := New(l.s, func(o Outcome) error { out = append(out, o); return nil })
		if err == nil {
			p.from, p.ssh, p.LoadPolicy = "file://"+l.far, l.dir+"/ssh", policyOfTest
			p.sleep = func(context.Context, time.Duration) error { return nil }
			p.apiFor = func(a *api) { a.base, a.client.Transport = l.gh.server.URL, l.gh.server.Client().Transport }
			_ = p.Push(context.Background(), "")
		}
		done <- out
	}()
	<-at
	// The work folder of the first start stays while it is at work.
	if l.left = l.inWork(); len(l.left) != 1 {
		t.Errorf("work folders %q", l.left)
	}
	l.want(l.push(), Busy)
	l.want(l.verdict(""), Busy)
	l.want(l.again(r.New), Busy)
	on <- true
	l.want(<-done, Pushed, RunStarted)
	if l.pushes() != 1 || l.gh.starts != 1 {
		t.Fatalf("%d pushes, %d starts", l.pushes(), l.gh.starts)
	}
	if left := l.inWork(); len(left) != 0 {
		t.Errorf("left %q", left)
	}
}

// TestFilesOfAPush: a key or a token that others could read, a link, or a
// missing file stops the push before GitHub is asked for anything, and check
// does not look at them.
func TestFilesOfAPush(t *testing.T) {
	for name, spoil := range map[string]func(l *lab){
		"a key that the group reads":     func(l *lab) { l.must(os.Chmod(l.s.DeployKey, 0o640)) },
		"a key that is read-only":        func(l *lab) { l.must(os.Chmod(l.s.DeployKey, 0o400)) },
		"a token that others read":       func(l *lab) { l.must(os.Chmod(l.s.TokenFile, 0o604)) },
		"a known_hosts that others edit": func(l *lab) { l.must(os.Chmod(l.s.KnownHosts, 0o606)) },
		"no known_hosts":                 func(l *lab) { l.must(os.Remove(l.s.KnownHosts)) },
		"a key that is a link": func(l *lab) {
			l.must(os.Rename(l.s.DeployKey, l.dir+"/real"))
			l.must(os.Symlink("real", l.s.DeployKey))
		},
		"a token that is a folder": func(l *lab) { l.must(os.Remove(l.s.TokenFile)); l.must(os.Mkdir(l.s.TokenFile, 0o600)) },
		"an empty key":             func(l *lab) { l.write("key", "", 0o600) },
		"a token of two lines":     func(l *lab) { l.write("token", theToken+"\n"+theToken+"\n", 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newLab(t)
			l.feature("one", map[string]string{"one.txt": "1\n"})
			spoil(l)
			l.want(l.check(), Ready)
			out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
			if err == nil {
				t.Fatal("no error")
			}
			l.noSecret("the error", err.Error())
			l.want(out, Stopped)
			l.untouched()
			if len(l.gh.asked) != 0 {
				t.Errorf("GitHub was asked: %q", l.gh.asked)
			}
		})
	}
}
