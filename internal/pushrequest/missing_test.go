package pushrequest

import (
	"context"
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

// fullDisk is a write that a full disk ends half way.
func fullDisk(f *os.File, b []byte) (int, error) {
	n, _ := f.Write(b[:len(b)/2])
	return n, syscall.ENOSPC
}

// take empties the folder of the results, as a delivery does.
func (l *lab) take() map[string]string {
	l.t.Helper()
	files := l.files()
	for name := range files {
		l.must(os.Remove(filepath.Join(l.results, name)))
	}
	return files
}

// started is a bench with a pushed feature whose run is at work, and with the
// results of that taken away.
func started(t *testing.T) *lab {
	l := withResults(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.push(), Pushed, RunStarted)
	l.must(l.resultsErr)
	l.take()
	return l
}

// theOne returns the only file of the folder, after a look at its word.
func (l *lab) theOne(word mailboxwire.Word) map[string]string {
	l.t.Helper()
	files := l.files()
	if len(files) != 1 {
		l.t.Fatalf("%d files %q, want one", len(files), files)
	}
	for name := range files {
		if got := l.result(name).Word; got != word {
			l.t.Errorf("the result is %s, want %s", got, word)
		}
	}
	return files
}

// TestFinalWordWrittenLater: the final word of a run is noted and its file is
// not written, or not noted as written. A later start that is not told the commit
// writes the same file, once, and never again after it was taken away.
func TestFinalWordWrittenLater(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"success", "failure"} {
		word, shown := RunPassed, mailboxwire.WordRunPassed
		if how == "failure" {
			word, shown = RunFailed, mailboxwire.WordRunFailed
		}
		good := started(t)
		good.gh.end(how)
		good.want(good.verdict(""), word)
		want := good.theOne(shown)

		for what, first := range map[string]func(l *lab){
			"a full disk": func(l *lab) {
				l.resultWrite = fullDisk
				l.want(l.verdict(""), word)
				if l.resultsErr == nil || len(l.files()) != 0 {
					l.t.Fatalf("error %v, files %q", l.resultsErr, l.files())
				}
				l.resultWrite = nil
			},
			"a crash before the file": func(l *lab) { l.crashIn("verdict-noted") },
			"a crash after the file": func(l *lab) {
				l.crashIn("result-written")
				if !maps.Equal(l.files(), want) {
					l.t.Fatalf("files %q", l.files())
				}
			},
		} {
			for next, command := range map[string]func(l *lab){
				"verdict": func(l *lab) { l.refused(l.verdict(""), NoRun, "nothing-noted") },
				"push":    func(l *lab) { l.want(l.push(), Pushed) },
			} {
				t.Run(strings.Join([]string{how, what, next}, " "), func(t *testing.T) {
					l := started(t)
					l.gh.end(how)
					first(l)
					before := l.lines(false)
					l.later(time.Hour)
					command(l)
					l.must(l.resultsErr)
					if got := l.files(); !maps.Equal(got, want) {
						t.Fatalf("files %q, want %q", got, want)
					}
					if l.lines(false) != before {
						t.Error("more than the note of the result is in the journal")
					}

					l.take()
					l.verdict("")
					l.push()
					l.verdict(l.farHead("feature/one"))
					l.must(l.resultsErr)
					if got := l.files(); len(got) != 0 {
						t.Errorf("a result came back: %q", got)
					}
				})
			}
		}
	}
}

// crashIn runs verdict and stops it at the step.
func (l *lab) crashIn(step string) {
	l.t.Helper()
	l.stop = step
	_, _, stopped := l.run(func(p *Program) error { return p.Verdict(context.Background(), "") })
	l.stop = ""
	if !stopped {
		l.t.Fatalf("verdict did not come to %s", step)
	}
}

// TestPushedWrittenLater: a push is noted, and a crash comes before its file. The
// next request is on the branch already, so nobody repeats the push.
func TestPushedWrittenLater(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.stop = "pushed-noted"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
		t.Fatal("not stopped")
	}
	l.stop = ""
	if n := len(l.files()); n != 0 {
		t.Fatalf("%d files", n)
	}
	l.later(time.Hour)
	l.verdict("")
	l.must(l.resultsErr)
	pushed := 0
	for name := range l.files() {
		if got := l.result(name); got.Word == mailboxwire.WordPushed {
			pushed++
			if got.Request != r.Nonce || got.New != r.New || got.At != "2026-01-02T03:04:05Z" {
				t.Errorf("result %+v", got)
			}
		}
	}
	if pushed != 1 {
		t.Errorf("%d results of the push", pushed)
	}
}

// TestRefusalWrittenLater: a refusal that ends its request is noted without its
// file. The lead goes on with a new request, and still gets the answer to the old
// one.
func TestRefusalWrittenLater(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.feature("one", map[string]string{"one.txt": "SECRETMARK\n"})
	l.resultWrite = fullDisk
	l.want(l.push(), ScanRefused)
	if l.resultsErr == nil {
		t.Fatal("no error of the results")
	}
	l.resultWrite = nil
	l.uncollect("feature/one")
	l.feature("two", map[string]string{"two.txt": "2\n"})
	l.want(l.push(), Pushed, RunStarted)
	l.must(l.resultsErr)
	var got []string
	for name := range l.files() {
		if x := l.result(name); x.Request == r.Nonce {
			got = append(got, string(x.Word)+" "+x.Detail)
		}
	}
	if !slices.Equal(got, []string{"scan secret-found"}) || len(l.files()) != 3 {
		t.Errorf("results for the first request %q of %d files", got, len(l.files()))
	}
}

// TestResultsInOrder: while a result is missing, no newer one of the request is
// written, and the next start writes the missing one first.
func TestResultsInOrder(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	first := true
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		if first {
			first = false
			return fullDisk(f, b)
		}
		return f.Write(b)
	}
	l.want(l.push(), Pushed, RunStarted)
	if l.resultsErr == nil || len(l.files()) != 0 {
		t.Fatalf("error %v, files %q", l.resultsErr, l.files())
	}
	l.gh.end("success")
	var got []string
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		for _, word := range []Word{Pushed, RunPassed} {
			if strings.Contains(string(b), `"`+string(word)+`"`) {
				got = append(got, string(word))
			}
		}
		return f.Write(b)
	}
	l.want(l.verdict(r.New), RunPassed)
	l.must(l.resultsErr)
	if !slices.Equal(got, []string{string(Pushed), string(RunPassed)}) || len(l.files()) != 2 {
		t.Errorf("written %q, files %q", got, l.files())
	}
}

// TestPushedBeforeTheRest: a missing pass is checked again, which finds the failure
// of a second request for the commit. The missing pushed of that request still
// comes before its failure.
func TestPushedBeforeTheRest(t *testing.T) {
	t.Parallel()
	l := started(t)
	r := l.farHead("feature/one")
	l.gh.end("success")
	l.resultWrite = fullDisk
	l.want(l.verdict(r), RunPassed)
	l.second(Request{New: r})
	l.gh.end("failure")
	var got []Word
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		if strings.Contains(string(b), `"feature/two"`) {
			for _, word := range []Word{Pushed, RunFailed} {
				if strings.Contains(string(b), `"`+string(word)+`"`) {
					got = append(got, word)
				}
			}
		}
		return f.Write(b)
	}
	l.verdict("")
	l.must(l.resultsErr)
	if !slices.Equal(got, []Word{Pushed, RunFailed}) {
		t.Errorf("written %q", got)
	}
}

func missingMergePass(t *testing.T) (*lab, Request, *fakeRun) {
	t.Helper()
	l := withResults(t)
	r := l.tested("one")
	run := l.gh.add(eventPush, developBranch, r.New)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.resultWrite = fullDisk
	l.want(l.verdict(r.New), RunPassed)
	if l.resultsErr == nil {
		t.Fatal("no error writing the pass")
	}
	l.s.DeleteMerged = true
	return l, r, run
}

func (l *lab) traceResults() func(...Word) {
	var got []Word
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		r, err := mailboxwire.ParseResult(b)
		l.must(err)
		got = append(got, Word(r.Word))
		return f.Write(b)
	}
	return func(want ...Word) {
		l.t.Helper()
		l.must(l.resultsErr)
		if !slices.Equal(got, want) {
			l.t.Errorf("written %q, want %q", got, want)
		}
	}
}

// TestPassBeforeDeletion: a missing pass comes before a missing deletion of the
// same request that was made after it.
func TestPassBeforeDeletion(t *testing.T) {
	t.Parallel()
	l, _, _ := missingMergePass(t)
	l.want(l.push(), Pushed, BranchDeleted)
	written := l.traceResults()
	l.verdict("")
	written(RunPassed, BranchDeleted)
}

func TestPassBeforeInterruptedDeletion(t *testing.T) {
	t.Parallel()
	l, _, _ := missingMergePass(t)
	l.stopAt("delete-made", func(p *Program) error { return p.Push(context.Background(), "") })
	written := l.traceResults()
	l.want(l.verdict(""), BranchDeleted)
	written(RunPassed, BranchDeleted)
}

// TestHeldPassBeforeDeletion: a missing pass that a late answer holds is still
// owed, so the deletion that follows waits for it.
func TestHeldPassBeforeDeletion(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.tested("one")
	run := l.gh.add(eventPush, developBranch, r.New).ghRun
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.resultWrite = fullDisk
	l.want(l.verdict(r.New), RunPassed)
	l.take()
	l.s.DeleteMerged = true
	l.resultWrite = nil
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/runs/"+strconv.FormatInt(run.ID, 10)) {
			return false
		}
		first = false
		return answer(w, run, 1, "in_progress", "")
	}
	l.want(l.push(), Pushed, BranchDeleted)
	if l.resultsErr == nil || len(l.files()) != 0 {
		t.Fatalf("error %v, files %q", l.resultsErr, l.files())
	}
	var got []Word
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		for _, word := range []Word{RunPassed, BranchDeleted} {
			if strings.Contains(string(b), `"`+string(word)+`"`) {
				got = append(got, word)
			}
		}
		return f.Write(b)
	}
	l.verdict("")
	l.must(l.resultsErr)
	if !slices.Equal(got, []Word{RunPassed, BranchDeleted}) {
		t.Errorf("written %q", got)
	}
}

// rerunAnswers makes the next read of the run show its second attempt at work.
// Every later read shows that attempt with the conclusion.
func rerunAnswers(l *lab, run *fakeRun, conclusion string) {
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/runs/"+strconv.FormatInt(run.ID, 10)) {
			return false
		}
		first = false
		answer(w, run.ghRun, 2, "in_progress", "")
		run.attempts = append(run.attempts, fakeAttempt{status: "completed", conclusion: conclusion,
			jobs: []ghJob{job("suite", conclusion, conclusion), job("tags", "success", "success")}})
		return true
	}
}

// TestHeldPassWrittenAtOnce: a missing pass that a late answer holds is written in
// the same start when the next answer confirms it. So is the failure of a rerun.
func TestHeldPassWrittenAtOnce(t *testing.T) {
	t.Parallel()
	for _, word := range []Word{RunPassed, RunFailed} {
		l := started(t)
		r := l.farHead("feature/one")
		l.gh.end("success")
		l.resultWrite = fullDisk
		l.want(l.verdict(r), RunPassed)
		l.resultWrite = nil
		run := l.gh.runs[0]
		if word == RunFailed {
			rerunAnswers(l, run, "failure")
		} else {
			first := true
			l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
				if !first || !strings.HasSuffix(q.URL.Path, "/runs/1001") {
					return false
				}
				first = false
				return answer(w, run.ghRun, 1, "in_progress", "")
			}
		}
		l.want(l.verdict(r), word)
		l.must(l.resultsErr)
		l.theOne(mailboxwire.Word(word))
	}
}

func TestHeldPassCancelled(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"verdict", "push", "push again"} {
		t.Run(command, func(t *testing.T) {
			l := started(t)
			id := l.farHead("feature/one")
			l.gh.end("success")
			l.crashIn("verdict-noted")
			rerunAnswers(l, l.gh.runs[0], "cancelled")
			want := RunBroken
			switch command {
			case "verdict":
				l.want(l.verdict(id), RunBroken)
			case "push":
				l.want(l.push(), Pushed, RunBroken)
			case "push again":
				l.want(l.again(id), RunStarted)
				want = RunStarted
			}
			l.must(l.resultsErr)
			l.theOne(mailboxwire.Word(want))
		})
	}
}

func TestDeletionBeforeRerun(t *testing.T) {
	t.Parallel()
	for _, word := range []Word{RunBroken, RunPassed} {
		t.Run(string(word), func(t *testing.T) {
			l, r, run := missingMergePass(t)
			l.want(l.push(), Pushed, BranchDeleted)
			rerunAnswers(l, run, "cancelled")
			if word == RunPassed {
				// The listing after the cancelled attempt reveals a third
				// attempt. Its pass belongs to a new journal line.
				previous := l.gh.onAny
				l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
					if len(run.attempts) == 2 && strings.HasSuffix(q.URL.Path, "/attempts/2/jobs") {
						run.attempts = append(run.attempts, run.attempts[0])
					}
					return previous(w, q)
				}
			}
			written := l.traceResults()
			l.want(l.verdict(r.New), word)
			written(BranchDeleted, word)
		})
	}
}

func TestSharedFailureWrittenLater(t *testing.T) {
	t.Parallel()
	for _, next := range []string{"push", "verdict"} {
		t.Run(next, func(t *testing.T) {
			l := withResults(t)
			first, second := twoBranches(l)
			l.gh.endRun(0, "success")
			l.gh.endRun(1, "success")
			l.want(l.verdict(""), RunPassed, RunPassed)
			l.take()
			l.gh.runs[1].attempts = append(l.gh.runs[1].attempts, fakeAttempt{})
			l.gh.end("failure")
			var want string
			l.resultWrite = func(f *os.File, b []byte) (int, error) {
				r, err := mailboxwire.ParseResult(b)
				l.must(err)
				if r.Request == first.Nonce {
					want = string(b)
					return fullDisk(f, b)
				}
				return f.Write(b)
			}
			if next == "push" {
				l.want(l.verdict(first.New), RunFailed, RunFailed)
			} else {
				// Only the second request's failure is printed.
				l.want(l.push(), Pushed, RunFailed)
			}
			if l.resultsErr == nil || want == "" {
				t.Fatal("no failed write for the first request")
			}
			for name := range l.theOne(mailboxwire.WordRunFailed) {
				if l.result(name).Request != second.Nonce {
					t.Fatal("wrong request")
				}
			}
			l.take()
			l.resultWrite = nil
			l.later(time.Hour)
			if next == "push" {
				l.push()
			} else {
				l.verdict("")
			}
			l.must(l.resultsErr)
			for _, body := range l.theOne(mailboxwire.WordRunFailed) {
				if body != want {
					t.Errorf("got %s, want %s", body, want)
				}
			}
			l.take()
			l.verdict("")
			l.must(l.resultsErr)
			l.push()
			l.must(l.resultsErr)
			if len(l.files()) != 0 {
				t.Fatal("a delivered failure came back")
			}
		})
	}
}

// TestDeletionBeforeFailure: a deletion that waits for a held pass is older than
// the failure of a rerun, so it is written first, in the same start.
func TestDeletionBeforeFailure(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.tested("one")
	run := l.gh.add(eventPush, developBranch, r.New)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.resultWrite = fullDisk
	l.want(l.verdict(r.New), RunPassed)
	l.take()
	l.s.DeleteMerged = true
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/runs/"+strconv.FormatInt(run.ID, 10)) {
			return false
		}
		first = false
		return answer(w, run.ghRun, 1, "in_progress", "")
	}
	var got []Word
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		for _, word := range []Word{RunPassed, BranchDeleted, RunFailed} {
			if strings.Contains(string(b), `"`+string(word)+`"`) {
				got = append(got, word)
			}
		}
		return f.Write(b)
	}
	l.want(l.push(), Pushed, BranchDeleted)
	rerunAnswers(l, run, "failure")
	l.want(l.verdict(r.New), RunFailed)
	l.must(l.resultsErr)
	if !slices.Equal(got, []Word{BranchDeleted, RunFailed}) {
		t.Errorf("written %q", got)
	}
}

// TestDeletionBeforeForeignFailure: the failure of another request for the commit
// rules a held pass out too. It is written after the deletion that waited.
func TestDeletionBeforeForeignFailure(t *testing.T) {
	t.Parallel()
	l := withResults(t)
	r := l.tested("one")
	run := l.gh.add(eventPush, developBranch, r.New)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.resultWrite = fullDisk
	l.want(l.verdict(r.New), RunPassed)
	l.s.DeleteMerged = true
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/runs/"+strconv.FormatInt(run.ID, 10)) {
			return false
		}
		first = false
		return answer(w, run.ghRun, 1, "in_progress", "")
	}
	l.want(l.push(), Pushed, BranchDeleted)
	l.second(Request{New: r.New})
	other := l.gh.runs[len(l.gh.runs)-1]
	first = true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/runs/"+strconv.FormatInt(other.ID, 10)) {
			return false
		}
		first = false
		answer(w, other.ghRun, 1, "in_progress", "")
		other.attempts = []fakeAttempt{{status: "completed", conclusion: "failure",
			jobs: []ghJob{job("suite", "failure", "failure"), job("tags", "success", "success")}}}
		return true
	}
	var got []Word
	l.resultWrite = func(f *os.File, b []byte) (int, error) {
		for _, word := range []Word{RunPassed, BranchDeleted, RunFailed} {
			if strings.Contains(string(b), `"`+r.Nonce+`"`) && strings.Contains(string(b), `"`+string(word)+`"`) {
				got = append(got, word)
			}
		}
		return f.Write(b)
	}
	l.verdict(r.New)
	l.must(l.resultsErr)
	l.verdict("")
	l.must(l.resultsErr)
	if !slices.Equal(got, []Word{BranchDeleted, RunFailed}) {
		t.Errorf("written %q", got)
	}
}

// TestNotAskedFor: a start without the option notes nothing about results, and a
// later one with it does not make up for a result that nobody wanted.
func TestNotAskedFor(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.push()
	l.gh.end("success")
	l.want(l.verdict(""), RunPassed)
	journal := l.read(l.s.Journal + "/" + journalName)
	if strings.Contains(journal, "result") {
		t.Errorf("journal\n%s", journal)
	}
	l.results = l.dir + "/results"
	l.must(os.Mkdir(l.results, 0o700))
	l.refused(l.verdict(""), NoRun, "nothing-noted")
	l.must(l.resultsErr)
	if got := l.files(); len(got) != 0 {
		t.Errorf("files %q", got)
	}
}

// TestMissingAndAnotherNonce: a push that is asked for another request than the
// newest writes nothing, also nothing that is missing.
func TestMissingAndAnotherNonce(t *testing.T) {
	t.Parallel()
	l := started(t)
	l.gh.end("success")
	l.crashIn("verdict-noted")
	before := l.read(l.s.Journal + "/" + journalName)
	out := l.do(func(p *Program) error { return p.Push(context.Background(), strings.Repeat("e", 32)) })
	l.refused(out, NoRequest, "other-nonce")
	l.must(l.resultsErr)
	if len(l.files()) != 0 || l.read(l.s.Journal+"/"+journalName) != before {
		t.Error("something was written")
	}
}

// TestPassedThenFailed: that a run passed was not written, and then another run of
// the commit failed. Only the word that counts is written.
func TestPassedThenFailed(t *testing.T) {
	t.Parallel()
	l := started(t)
	l.gh.end("success")
	l.crashIn("verdict-noted")
	// The same commit goes to a second name and fails there.
	r := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.farHead("feature/one")}
	l.collect(r.Branch, r.New)
	l.request(r)
	l.results = ""
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("failure")
	l.want(l.verdict(""), RunFailed)
	l.results = l.dir + "/results"
	l.verdict("")
	l.must(l.resultsErr)
	for name := range l.files() {
		if l.result(name).Word == mailboxwire.WordRunPassed {
			t.Error("the commit is said to have passed")
		}
	}
}

// TestJournalOfResults: a line about a result that is not in form stops the
// program like every other bad line.
func TestJournalOfResults(t *testing.T) {
	t.Parallel()
	l := started(t)
	path := l.s.Journal + "/" + journalName
	good := l.read(path)
	if !strings.Contains(good, `"event":"result-written"`) {
		t.Fatal("no line about a result")
	}
	nonce := strings.Repeat("a", 32)
	for what, line := range map[string]string{
		"no result":            `{"v":1,"project":"demo","role":"lead","remote":"https://github.com/example/demo.git","time":"2026-01-02T03:04:05Z","event":"result-written","nonce":"` + l.nonce() + `"}`,
		"a bad result":         `{"v":1,"project":"demo","role":"lead","remote":"https://github.com/example/demo.git","time":"2026-01-02T03:04:05Z","event":"result-written","nonce":"` + l.nonce() + `","result":"../x"}`,
		"an unknown request":   `{"v":1,"project":"demo","role":"lead","remote":"https://github.com/example/demo.git","time":"2026-01-02T03:04:05Z","event":"result-written","nonce":"` + nonce + `","result":"` + nonce + `"}`,
		"a bad nonce to serve": `{"v":1,"project":"demo","role":"lead","remote":"https://github.com/example/demo.git","time":"2026-01-02T03:04:05Z","event":"push-unclear","nonce":"` + l.nonce() + `","result_for":"x"}`,
	} {
		t.Run(what, func(t *testing.T) {
			l.must(os.WriteFile(path, []byte(good+line+"\n"), 0o600))
			if _, err := openJournal(l.s, false, time.Now); err == nil {
				t.Error("the journal is read")
			}
		})
	}
}

// nonce returns the nonce of the first line of the journal.
func (l *lab) nonce() string {
	l.t.Helper()
	_, rest, _ := strings.Cut(l.read(l.s.Journal+"/"+journalName), `"nonce":"`)
	nonce, _, _ := strings.Cut(rest, `"`)
	return nonce
}

// fill makes the journal as long as size, with one more request in front that has
// a long name.
func (l *lab) fill(size int) {
	l.t.Helper()
	path := l.s.Journal + "/" + journalName
	data, err := os.ReadFile(path)
	if !os.IsNotExist(err) {
		l.must(err)
	}
	head := `{"v":1,"project":"demo","role":"lead","remote":"https://github.com/example/demo.git","time":"2026-01-02T03:04:05Z","event":"refused","nonce":"` + strings.Repeat("f", 32) +
		`","kind":"push-feature","word":"shape","closed":true,"feature":"`
	tail := "\"}\n"
	long := strings.Repeat("x", size-len(data)-len(head)-len(tail))
	l.must(os.WriteFile(path, []byte(head+long+tail+string(data)), 0o600))
}

// TestFullJournal: a journal without spare room stops what has an effect, with
// words that keep it. What is open can still be settled, and everything can still
// be read.
func TestFullJournal(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.stop = "push-made"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
		t.Fatal("not stopped")
	}
	l.stop = ""
	l.fill(maxJournal - spareJournal + 1)
	path := l.s.Journal + "/" + journalName
	size := func() int64 {
		fi, err := os.Stat(path)
		l.must(err)
		return fi.Size()
	}
	before, pushes := size(), l.pushes()
	for name, command := range map[string]func(p *Program) error{
		"push":       func(p *Program) error { return p.Push(context.Background(), "") },
		"push again": func(p *Program) error { return p.Again(context.Background(), r.New) },
	} {
		out, err, _ := l.run(command)
		if err == nil || err.Error() != "the journal is full; keep it, stop pushing, and settle what is open first" {
			t.Errorf("%s ended with %v", name, err)
		}
		l.want(out, Stopped)
	}
	if size() != before || l.pushes() != pushes || l.gh.starts != 0 {
		t.Error("a refused command had an effect")
	}
	l.want(l.check(), Unclear)
	l.want(l.do(func(p *Program) error { return p.Status(r.New) }), Unclear)
	l.want(l.verdict(""), Pushed, NoRun)
	l.want(l.do(func(p *Program) error { return p.Status(r.New) }), Pushed)
}

// TestJournalLimit: no line takes the journal over the length that can be read.
func TestJournalLimit(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	l.feature("one", map[string]string{"one.txt": "1\n"})
	l.push()
	nonce := l.nonce()
	l.fill(maxJournal - 10)
	j, err := openJournal(l.s, true, time.Now)
	l.must(err)
	if err := j.note(entry{Event: evUnclear, Nonce: nonce}); err == nil || !strings.Contains(err.Error(), errFull.Error()) {
		t.Errorf("the line ended with %v", err)
	}
	if _, err := openJournal(l.s, false, time.Now); err != nil {
		t.Errorf("the journal cannot be read: %v", err)
	}
}
