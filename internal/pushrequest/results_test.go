package pushrequest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/exchange/mailboxwire"
)

// withResults gives the bench a folder for the results.
func withResults(t *testing.T) *lab {
	t.Helper()
	l := newLab(t)
	l.results = l.dir + "/results"
	l.must(os.Mkdir(l.results, 0o700))
	return l
}

// files returns what the folder of the results holds, by name.
func (l *lab) files() map[string]string {
	l.t.Helper()
	entries, err := os.ReadDir(l.results)
	l.must(err)
	files := map[string]string{}
	for _, e := range entries {
		files[e.Name()] = l.read(filepath.Join(l.results, e.Name()))
	}
	return files
}

// result reads one file of the folder as the mailbox does.
func (l *lab) result(name string) mailboxwire.Result {
	l.t.Helper()
	path := filepath.Join(l.results, name)
	body := l.read(path)
	r, err := mailboxwire.ParseResult([]byte(body))
	if err != nil {
		l.t.Fatalf("the mailbox does not take %s: %q", name, body)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode() != 0o600 || name != r.Nonce+".json" {
		l.t.Errorf("%s: %v %v, nonce %s", name, fi.Mode(), err, r.Nonce)
	}
	l.noSecret("a result", body)
	return r
}

// deliveryNonce is the rule of the guide, written a second time.
func deliveryNonce(r mailboxwire.Result) string {
	r.Nonce = "00000000000000000000000000000000"
	body, _ := mailboxwire.FormatResult(r)
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])[:32]
}

// TestWordsOfTheMailbox reads every constant of the type Word from the source.
// The mailbox takes each of them but three, and has no other.
func TestWordsOfTheMailbox(t *testing.T) {
	t.Parallel()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var mine []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			spec, ok := n.(*ast.ValueSpec)
			if !ok {
				return true
			}
			if id, ok := spec.Type.(*ast.Ident); !ok || id.Name != "Word" || len(spec.Values) == 0 {
				return true
			}
			for _, v := range spec.Values {
				lit, ok := v.(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s: a word that is not a plain text", name)
				}
				w, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				mine = append(mine, w)
			}
			return true
		})
	}
	want := []string{string(Ready), string(NoRequest), string(Busy)}
	for _, w := range mailboxwire.Words() {
		if slices.Contains(want, string(w)) {
			t.Errorf("the mailbox takes %q", w)
		}
		want = append(want, string(w))
	}
	slices.Sort(mine)
	slices.Sort(want)
	if !slices.Equal(mine, want) {
		t.Errorf("the words of the program are\n%q, want those of the mailbox and three more\n%q", mine, want)
	}
}

// TestResults brings about every word that the mailbox takes, twice, with a
// minute between. An outcome of the journal gives the same file again, any
// other one a new file with a new nonce.
func TestResults(t *testing.T) {
	t.Parallel()
	push := func(l *lab) []Outcome { return l.push() }
	verdict := func(l *lab) []Outcome { return l.verdict("") }
	oneFile := map[string]string{"one.txt": "1\n"}
	pushed := func(how string) func(l *lab) string {
		return func(l *lab) string {
			r := l.feature("one", oneFile)
			l.want(l.push(), Pushed, RunStarted)
			if how != "" {
				l.gh.end(how)
			}
			return r.Nonce
		}
	}
	seen := map[string]bool{}
	for name, tc := range map[string]struct {
		prepare func(l *lab) string // returns the nonce of the request
		act     func(l *lab) []Outcome
		words   []Word
		feature mailboxwire.Word // final result also owed to the tested feature
		detail  string
		noted   bool // the outcome comes from the journal
		develop bool // GitHub's develop was read
		failed  []string
	}{
		"a push": {prepare: func(l *lab) string { return l.feature("one", oneFile).Nonce },
			act: push, words: []Word{Pushed, RunStarted}, noted: true, develop: true},
		"a run at work": {prepare: pushed(""), act: verdict, words: []Word{RunWaits}, detail: "running"},
		"a run that passed": {prepare: pushed("success"), act: func(l *lab) []Outcome { return l.verdict(l.farHead("feature/one")) },
			words: []Word{RunPassed}, noted: true},
		"a run that failed": {prepare: pushed("failure"), act: func(l *lab) []Outcome { return l.verdict(l.farHead("feature/one")) },
			words: []Word{RunFailed}, detail: "test", noted: true, failed: []string{"suite"}},
		"a failed run asked for again": {prepare: pushed("failure"), act: func(l *lab) []Outcome { return l.again(l.farHead("feature/one")) },
			words: []Word{RunFailed}, detail: "test", noted: true, failed: []string{"suite"}},
		"a run that broke": {prepare: pushed("lost"), act: verdict, words: []Word{RunBroken}, detail: "no-verdict", noted: true, failed: []string{"suite"}},
		"a run without a job": {prepare: func(l *lab) string {
			nonce := pushed("success")(l)
			l.gh.runs[0].attempts[0].jobs = l.gh.runs[0].attempts[0].jobs[:1]
			return nonce
		}, act: verdict, words: []Word{RunBroken}, detail: "job-missing", noted: true, failed: []string{"tags"}},
		"a start that was lost": {prepare: func(l *lab) string {
			l.gh.hidden = true
			r := l.feature("one", oneFile)
			l.want(l.push(), Pushed, RunWaits)
			l.later(lostAfter)
			return r.Nonce
		}, act: verdict, words: []Word{RunBroken}, detail: "start-lost"},
		"a request that is not JSON": {prepare: func(l *lab) string {
			nonce := strings.Repeat("a", 32)
			l.ask(file{modeFile, nonce + ".json", "x"})
			return nonce
		}, act: push, words: []Word{Malformed}, detail: "form"},
		"a nonce again": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.want(l.push(), Pushed, RunStarted)
			nonce := r.Nonce
			r.Old, r.New = r.New, l.commit(r.New, map[string]string{"two.txt": "2\n"}, "two")
			l.collect(r.Branch, r.New)
			l.ask(file{modeFile, nonce + ".json", form(r)})
			return nonce
		}, act: push, words: []Word{Malformed}, detail: "nonce-used"},
		"a letter": {prepare: func(l *lab) string {
			nonce := strings.Repeat("b", 32)
			l.ask(file{modeFile, nonce + ".json", `{"kind":"letter"}`})
			return nonce
		}, act: push, words: []Word{NotSupported}, detail: "letter"},
		"a branch that moved": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.collect(r.Branch, l.commit(r.New, map[string]string{"two.txt": "2\n"}, "two"))
			return r.Nonce
		}, act: push, words: []Word{TipMoved}, detail: "collected", noted: true},
		"a request path": {prepare: func(l *lab) string { return l.feature("one", map[string]string{"r/x": "x\n"}).Nonce },
			act: push, words: []Word{ShapeWrong}, detail: "request-path", noted: true},
		"a branch without develop": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.github("develop", l.commit(l.develop, map[string]string{"b.txt": "b\n"}, "ahead"))
			return r.Nonce
		}, act: push, words: []Word{NotForward}, detail: "develop", noted: true, develop: true},
		"a secret": {prepare: func(l *lab) string { return l.feature("one", map[string]string{"x": "SECRETMARK\n"}).Nonce },
			act: push, words: []Word{ScanRefused}, detail: "secret-found", noted: true},
		"a branch that is there": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.github(r.Branch, l.develop)
			return r.Nonce
		}, act: push, words: []Word{OriginMoved}, detail: "branch", noted: true, develop: true},
		"another workflow": {prepare: func(l *lab) string {
			return l.feature("one", map[string]string{".github/workflows/ci.yml": "other\n"}).Nonce
		}, act: push, words: []Word{OwnerFirst}, detail: "content", noted: true, develop: true},
		"a feature of another name": {prepare: func(l *lab) string {
			r := l.tested("one")
			r.Feature = "feature/two"
			return l.request(r)
		}, act: push, words: []Word{NoRun}, detail: "not-pushed", noted: true, develop: true},
		"a merge of a failed feature": {prepare: func(l *lab) string {
			r := l.tested("one")
			l.gh.end("failure")
			return r.Nonce
		}, act: push, words: []Word{RunFailed}, feature: mailboxwire.WordRunFailed, detail: "test", noted: true, develop: true, failed: []string{"suite"}},
		"a merge that waits for a run": {prepare: func(l *lab) string {
			r := l.tested("one")
			l.gh.runs[0].attempts[0] = fakeAttempt{status: "queued"}
			return r.Nonce
		}, act: push, words: []Word{RunWaits}, detail: "running", noted: true, develop: true},
		"a review with something open": {prepare: func(l *lab) string {
			r := l.tested("one")
			l.record(r, 1)
			return r.Nonce
		}, act: push, words: []Word{ReviewOpen}, feature: mailboxwire.WordRunPassed, detail: "high-open", noted: true, develop: true},
		"a merge on its way": {prepare: func(l *lab) string {
			d := l.tested("one")
			r := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.commit(d.New, map[string]string{"two": "2\n"}, "two")}
			l.collect(r.Branch, r.New)
			return l.request(r)
		}, act: push, words: []Word{DevelopOpen}, detail: "merge", noted: true, develop: true},
		"a lease that did not hold": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.beforePush = func() { l.gitIn(l.far, "update-ref", "refs/heads/"+r.Branch, l.develop) }
			return r.Nonce
		}, act: push, words: []Word{Unclear}, detail: "other-commit", noted: true, develop: true},
		"a merged branch that goes": {prepare: func(l *lab) string {
			l.s.DeleteMerged = true
			r := l.tested("one")
			l.gh.add(eventPush, "develop", r.New)
			return r.Nonce
		}, act: push, words: []Word{Pushed, BranchDeleted, RunStarted}, feature: mailboxwire.WordRunPassed, noted: true, develop: true},
		"a merged branch that stays": {prepare: func(l *lab) string {
			l.s.DeleteMerged = true
			r := l.tested("one")
			l.gh.add(eventPush, "develop", r.New)
			l.github(r.Feature, l.commit(r.Head, map[string]string{"x": "x\n"}, "somebody else"))
			return r.Nonce
		}, act: push, words: []Word{Pushed, BranchKept, RunStarted}, feature: mailboxwire.WordRunPassed, detail: "other-commit", noted: true, develop: true},
		"GitHub is away": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.must(os.Rename(l.far, l.far+".away"))
			return r.Nonce
		}, act: push, words: []Word{NotRead}, detail: "branches"},
		"a key that others read": {prepare: func(l *lab) string {
			r := l.feature("one", oneFile)
			l.must(os.Chmod(l.s.App.KeyFile, 0o640))
			return r.Nonce
		}, act: func(l *lab) []Outcome {
			out, err, _ := l.run(func(p *Program) error { return p.Push(context.Background(), "") })
			if err == nil {
				l.t.Fatal("no error")
			}
			return out
		}, words: []Word{Stopped}},
	} {
		for _, w := range tc.words {
			seen[string(w)] = true
		}
		t.Run(name, func(t *testing.T) {
			l := withResults(t)
			nonce := tc.prepare(l)
			l.must(l.resultsErr)
			before := l.files()
			start := stamp(l.now)
			out := tc.act(l)
			l.must(l.resultsErr)
			l.want(out, tc.words...)
			after := l.files()
			fresh := map[Word]mailboxwire.Result{}
			extra := 0
			for name := range after {
				if _, old := before[name]; !old {
					r := l.result(name)
					if r.Request != nonce {
						if tc.feature == "" || r.Word != tc.feature || r.Request != l.nonce() || r.Branch != "feature/one" || r.New != out[0].Head || !slices.Equal(r.Runs, []int64{1001}) {
							t.Fatalf("unexpected result %+v", r)
						}
						extra++
						continue
					}
					fresh[Word(r.Word)] = r
				}
			}
			if (tc.feature != "" && extra != 1) || len(fresh) != len(tc.words) || len(after) != len(before)+len(tc.words)+extra {
				t.Fatalf("%d new files for %q: %+v", len(after)-len(before), tc.words, fresh)
			}
			for _, o := range out {
				r := fresh[o.Word]
				if r.Nonce != deliveryNonce(r) {
					t.Errorf("%s: another nonce than the rule gives", o.Word)
				}
				if r.Project != l.s.Project || r.Role != l.s.Role || r.Project == "" {
					t.Errorf("%s: the result is for %s %s", o.Word, r.Project, r.Role)
				}
				if r.Request != nonce {
					t.Errorf("%s: the result is for the request %q, want %q", o.Word, r.Request, nonce)
				}
				origin := o.Origin
				if origin == noneID {
					origin = ""
				}
				detail := tc.detail
				if o.Word == Pushed || o.Word == RunStarted {
					detail = "" // it belongs to the word beside them
				}
				if r.Detail != o.Detail || r.Detail != detail || r.Branch != o.Branch || r.New != o.New || r.Origin != origin ||
					!slices.Equal(r.Failed, tc.failed) || (o.Word != Pushed && !slices.Equal(r.Runs, o.Runs)) {
					t.Errorf("result %+v of the outcome %+v", r, o)
				}
				if r.At < start || r.At > o.Time {
					t.Errorf("at is %s, the command started at %s and spoke at %s", r.At, start, o.Time)
				}
				if tc.develop != (r.Develop != "") || (r.Develop != "" && r.Develop != l.farHead("develop")) {
					t.Errorf("develop is %q", r.Develop)
				}
			}
			for name, body := range after {
				if strings.Contains(body, "ci.yml") {
					t.Errorf("%s holds a path: %s", name, body)
				}
			}

			l.later(time.Minute)
			tc.act(l)
			l.must(l.resultsErr)
			again := l.files()
			if tc.noted && !maps.Equal(again, after) {
				t.Errorf("the same outcome gave another file")
			}
			if !tc.noted && len(again) != len(after)+1 {
				t.Errorf("%d files after %d", len(again), len(after))
			}
		})
	}
	for _, w := range mailboxwire.Words() {
		if !seen[string(w)] {
			t.Errorf("no case has the word %q", w)
		}
	}
}

// TestNoResult: what is not about a request of the lead, and what the mailbox
// has no word for, gives no file, and nor does check.
func TestNoResult(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	l.want(l.push(), NoRequest)
	l.want(l.verdict(""), NoRun)
	l.want(l.again(l.develop), NoRun)
	l.ask(file{modeFile, "short.json", "x"})
	l.refused(l.push(), Malformed, "tree")
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.check(), Ready)
	unlock, err := lockFile(l.s.Journal + "/" + lockName)
	l.must(err)
	l.want(l.push(), Busy)
	unlock()
	l.must(l.resultsErr)
	if f := l.files(); len(f) != 0 {
		t.Errorf("files %q", f)
	}
}

// TestWithoutResults: without the option the outcomes are the same, and the
// journal has nothing that is for the results. A start with the option after it
// writes the results of what is noted.
func TestWithoutResults(t *testing.T) {
	t.Parallel()
	way := func(l *lab) (out []Outcome) {
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		out = append(out, l.push()...)
		l.gh.end("failure")
		return append(out, l.verdict(r.New)...)
	}
	with, without := withResults(t), newLab(t)
	if a, b := shownAs(t, way(with)), shownAs(t, way(without)); a != b {
		t.Errorf("the outcomes are\n%s, without the option\n%s", a, b)
	}
	journal := without.read(without.s.Journal + "/" + journalName)
	for _, key := range []string{`"failed"`, `"develop"`, `"develop_read_at"`} {
		if strings.Contains(journal, key) {
			t.Errorf("the journal has %s without the option: %s", key, journal)
		}
		if !strings.Contains(with.read(with.s.Journal+"/"+journalName), key) {
			t.Errorf("the journal has no %s with the option", key)
		}
	}
	without.results = without.dir + "/results"
	without.must(os.Mkdir(without.results, 0o700))
	without.want(without.push(), Pushed)
	without.must(without.resultsErr)
	files := without.files()
	without.later(time.Minute)
	without.push()
	if len(files) != 1 || !maps.Equal(files, without.files()) {
		t.Errorf("files %q, then %q", files, without.files())
	}
}

func shownAs(t *testing.T, out []Outcome) string {
	t.Helper()
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestResultsOfTwoRequests: what differs in nothing but the request has two
// results with two nonces, and each names its request.
func TestResultsOfTwoRequests(t *testing.T) {
	t.Parallel()
	o := Outcome{Word: NotRead, Detail: "branches", Branch: "develop", Time: "2026-01-02T03:04:05Z"}
	names := map[string]bool{}
	for _, nonce := range []string{strings.Repeat("a", 32), strings.Repeat("b", 32)} {
		o.Nonce = nonce
		name, body, err := o.result("demo", "lead", reading{})
		if err != nil {
			t.Fatal(err)
		}
		if r, err := mailboxwire.ParseResult(body); err != nil || r.Request != nonce || names[name] {
			t.Errorf("%s: %+v %v", name, r, err)
		}
		names[name] = true
	}
}

// TestResultNames: what a result cannot hold as it is.
func TestResultNames(t *testing.T) {
	t.Parallel()
	sixty := strings.Repeat("abcdef", 10)
	for _, tc := range []struct{ in, want []string }{
		{[]string{"suite"}, []string{"suite"}},
		{[]string{"Unit Tests (Linux)"}, []string{"unit-tests--linux-"}},
		{[]string{"a\x1b[31m\nb\x00\x7f"}, []string{"a--31m-b--"}},
		{[]string{"\u00e9t\u00e9", "\xff"}, []string{"--t--", "-"}},
		{[]string{sixty}, []string{sixty[:40]}},
		{[]string{"a b", "A-B", "a_b", "c"}, []string{"a-b", "c"}},
		{[]string{sixty + "1", sixty + "2"}, []string{sixty[:40]}},
		{[]string{"", " "}, []string{"-"}},
		{[]string{"1", "2", "3", "1", "4", "5", "6", "7", "8", "9"}, []string{"1", "2", "3", "4", "5", "6", "7", "8"}},
	} {
		if got := fitJobs(tc.in); !slices.Equal(got, tc.want) {
			t.Errorf("fitJobs(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	runs := []int64{9, 2, 11, 5, 3, 10, 4, 9, 7, 8, 6}
	if got := newestRuns(runs); !slices.Equal(got, []int64{4, 5, 6, 7, 8, 9, 10, 11}) || runs[0] != 9 {
		t.Errorf("newestRuns: %d of %d", got, runs)
	}
	nonce := strings.Repeat("a", 32)
	for _, name := range []string{"develop", "feature/" + strings.Repeat("x", mailboxwire.MaxFeatureName)} {
		if name != "develop" && featureFault(name) != "" {
			t.Errorf("a request cannot name %q", name)
		}
		_, body, err := Outcome{Word: NotRead, Nonce: nonce, Branch: name, Origin: noneID, Time: "2026-01-02T03:04:05Z"}.result("demo", "lead", reading{})
		if err != nil {
			t.Fatal(err)
		}
		if r, err := mailboxwire.ParseResult(body); err != nil || r.Branch != name || r.Origin != "" {
			t.Errorf("the branch %q: %+v %v", name, r, err)
		}
	}
}

// TestJobNames: the names of the jobs come from GitHub, and only their fitted
// form gets into a result, the journal or anything that is shown.
func TestJobNames(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("failure")
	jobs := []ghJob{job("Left Out", "skipped"), job("tags", "cancelled"), job("fine", "success", "success"),
		job("suite", "success", "success"), job("RAW \x1b[31mjob", "failure", "failure"), job("raw \u009b31mjob", "timed_out")}
	l.gh.runs[0].attempts[0].jobs = jobs
	out := l.refusedBy(l.verdict(r.New), RunFailed)
	want := []string{"raw---31mjob", "tags"}
	var got mailboxwire.Result
	for name := range l.files() {
		if f := l.result(name); f.Word == mailboxwire.WordRunFailed {
			got = f
		}
	}
	if !slices.Equal(got.Failed, want) {
		t.Errorf("failed is %q, want %q", got.Failed, want)
	}
	for where, text := range map[string]string{"the outcome": shownAs(t, []Outcome{out}), "the journal": l.read(l.s.Journal + "/" + journalName)} {
		if strings.Contains(text, "RAW") || strings.Contains(text, "31mjob\"") && where == "the outcome" || strings.Contains(text, `\u`) {
			t.Errorf("%s holds a raw name: %s", where, text)
		}
	}
}

func (l *lab) refusedBy(out []Outcome, word Word) Outcome {
	l.t.Helper()
	l.want(out, word)
	return out[0]
}

// TestResultsFolder: only a real folder of the running user that nobody else
// can open is taken.
func TestResultsFolder(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	l.write("file", "x", 0o700)
	l.must(os.Symlink("results", l.dir+"/link"))
	l.must(os.Mkdir(l.dir+"/open", 0o700))
	l.must(os.Chmod(l.dir+"/open", 0o750))
	l.must(os.Mkdir(l.dir+"/shut", 0o500))
	p, err := New(l.s, func(Outcome) error { return nil })
	l.must(err)
	for _, dir := range []string{"", ".", "results", l.dir + "/results/", l.dir + "/./results", l.dir + "/file", l.dir + "/link",
		l.dir + "/link/.", l.dir + "/open", l.dir + "/shut", l.dir + "/none", "/"} {
		if err := p.WriteResults(dir); err == nil || p.results != nil {
			t.Errorf("%q is taken", dir)
		}
	}
	l.must(p.WriteResults(l.results))
}

// lines returns the journal: what is noted of results that were written, or all
// the rest.
func (l *lab) lines(written bool) string {
	l.t.Helper()
	var b strings.Builder
	for line := range strings.Lines(l.read(l.s.Journal + "/" + journalName)) {
		if strings.Contains(line, `"event":"`+evWritten+`"`) == written {
			b.WriteString(line)
		}
	}
	return b.String()
}

// TestResultNotWritten: whatever keeps a result from being written, GitHub, the
// journal and the outcomes are as in a start that wrote it, but for the line that
// says that a result was written. Nothing that is
// there is changed, no part of a file is left, and the same command writes the
// result once that is possible.
func TestResultNotWritten(t *testing.T) {
	t.Parallel()
	push := func(l *lab) (string, string) {
		l.feature("one", map[string]string{"one.txt": "1\n"})
		out := l.push()
		l.want(out, Pushed, RunStarted)
		if l.pushes() != 1 || l.gh.starts != 1 {
			t.Errorf("%d pushes, %d starts", l.pushes(), l.gh.starts)
		}
		return shownAs(t, out), l.lines(false)
	}
	good := withResults(t)
	outcomes, journal := push(good)
	good.must(good.resultsErr)
	files := good.files()
	name := ""
	for n := range files {
		if good.result(n).Word == mailboxwire.WordPushed {
			name = n
		}
	}
	if len(files) != 2 || name == "" {
		t.Fatalf("files %q", files)
	}
	full := func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, syscall.ENOSPC
	}
	for what, tc := range map[string]struct {
		spoil func(l *lab)
		heal  func(l *lab)
		left  []string // what the folder still holds
	}{
		"a full disk": {spoil: func(l *lab) { l.resultWrite = full }, heal: func(l *lab) { l.resultWrite = nil }},
		"a short write": {spoil: func(l *lab) {
			l.resultWrite = func(f *os.File, b []byte) (int, error) { return f.Write(b[1:]) }
		}, heal: func(l *lab) { l.resultWrite = nil }},
		"the folder is opened to others meanwhile": {
			spoil: func(l *lab) {
				l.write("scan-name", "#!/bin/sh\ncat >/dev/null; chmod 755 '"+l.results+"'; echo '[]'\n", 0o755)
			},
			heal: func(l *lab) { l.must(os.Chmod(l.results, 0o700)) }},
		"the folder refuses a new file": {
			spoil: func(l *lab) {
				l.write("scan-name", "#!/bin/sh\ncat >/dev/null; chmod 500 '"+l.results+"'; echo '[]'\n", 0o755)
			},
			heal: func(l *lab) { l.must(os.Chmod(l.results, 0o700)) }},
		"another file of the name": {spoil: func(l *lab) { l.write("results/"+name, "mine\n", 0o600) },
			heal: func(l *lab) { l.must(os.Remove(l.results + "/" + name)) }, left: []string{"mine\n"}},
		"a longer file of the name": {spoil: func(l *lab) { l.write("results/"+name, files[name]+"\n", 0o600) },
			heal: func(l *lab) { l.must(os.Remove(l.results + "/" + name)) }, left: []string{files[name] + "\n"}},
		"a link of the name": {spoil: func(l *lab) {
			l.write("outside", files[name], 0o600)
			l.must(os.Symlink("../outside", l.results+"/"+name))
		}, heal: func(l *lab) { l.must(os.Remove(l.results + "/" + name)) }, left: []string{files[name]}},
		"a folder of the name": {spoil: func(l *lab) { l.must(os.Mkdir(l.results+"/"+name, 0o700)) },
			heal: func(l *lab) { l.must(os.Remove(l.results + "/" + name)) }},
	} {
		t.Run(what, func(t *testing.T) {
			l := withResults(t)
			tc.spoil(l)
			out, lines := push(l)
			if l.resultsErr == nil {
				t.Fatal("no error of the results")
			}
			if out != outcomes || lines != journal {
				t.Errorf("outcomes\n%s\nand journal\n%s, want\n%s\n%s", out, lines, outcomes, journal)
			}
			entries, err := os.ReadDir(l.results)
			l.must(err)
			for _, e := range entries {
				if e.Name() != name && files[e.Name()] == "" {
					t.Errorf("%s is left", e.Name())
				}
			}
			for _, text := range tc.left {
				if got := l.read(l.results + "/" + name); got != text {
					t.Errorf("the file that was there holds %q", got)
				}
			}
			tc.heal(l)
			l.later(time.Minute)
			l.want(l.push(), Pushed)
			l.must(l.resultsErr)
			if got := l.read(l.results + "/" + name); got != files[name] {
				t.Errorf("the result of the repeat is %q, want %q", got, files[name])
			}
		})
	}

	t.Run("what a crash left", func(t *testing.T) {
		l := withResults(t)
		l.write("results/."+name+".tmp", "half", 0o600)
		push(l)
		l.must(l.resultsErr)
		if !maps.Equal(l.files(), files) {
			t.Errorf("files %q", l.files())
		}
	})
}

// TestResultOfNotRead: after a push the token is refused. The push has its
// result, and what followed has one that says no more than it knows.
func TestResultOfNotRead(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.gh.onAny = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, "text of the other side")
		return true
	}
	l.want(l.push(), Pushed, NotRead)
	l.must(l.resultsErr)
	if n := len(l.files()); n != 2 {
		t.Errorf("%d files", n)
	}
	for name := range l.files() {
		l.result(name)
	}
}
