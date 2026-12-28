package pushrequest

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/exchange/mailboxwire"
)

func twoBranches(l *lab) (Request, Request) {
	f := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	other := f
	other.Branch = "feature/two"
	l.collect(other.Branch, f.New)
	other.Nonce = l.request(other)
	l.want(l.push(), Pushed, RunStarted)
	return f, other
}

func TestCommitWaits(t *testing.T) {
	for _, done := range []int{0, 1} {
		l := withResults(t)
		f, other := twoBranches(l)
		if done == 1 {
			f = other
		}
		l.gh.endRun(done, "success")
		l.take()
		l.want(l.verdict(f.New), RunWaits, RunWaits)
		if strings.Contains(l.lines(false), string(RunPassed)) {
			t.Fatal("early pass in journal")
		}
		for name := range l.files() {
			if l.result(name).Word == mailboxwire.WordRunPassed {
				t.Fatal("early pass")
			}
		}
		m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New)}
		l.collect(DevelopNextBranch, m.New)
		l.record(m, 0)
		l.request(m)
		l.refused(l.push(), RunWaits, "running")
		if l.farHead(developBranch) != m.Old {
			t.Fatal("develop moved")
		}
		l.gh.endRun(1-done, "success")
		l.want(l.verdict(f.New), RunPassed, RunPassed)
	}
}

func TestCommitFailureWins(t *testing.T) {
	l := newLab(t)
	first, second := twoBranches(l)
	l.gh.endRun(0, "success")
	l.gh.endRun(1, "failure")
	l.want(l.verdict(first.New), RunFailed, RunFailed)
	l.request(first)
	l.want(l.push(), Pushed, RunFailed)
	l.want(l.do(func(p *Program) error { return p.Status(second.New) }), RunFailed, RunFailed, RunFailed)
	if strings.Contains(l.lines(false), string(RunPassed)) {
		t.Fatal("failure accompanied by pass")
	}
}

func TestCommitUnreadable(t *testing.T) {
	l := newLab(t)
	first, _ := twoBranches(l)
	l.gh.endRun(0, "success")
	l.gh.onAny = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/1002") {
			w.WriteHeader(500)
			return true
		}
		return false
	}
	l.want(l.verdict(first.New), NotRead, NotRead)
	if strings.Contains(l.lines(false), string(RunPassed)) {
		t.Fatal("unreadable commit passed")
	}
}

func TestRepeatSettlesFirst(t *testing.T) {
	for _, step := range []string{"push-noted", "push-made"} {
		l := newLab(t)
		f := l.feature("one", map[string]string{"x": "x"})
		l.stop = step
		if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
			t.Fatal("no stop")
		}
		l.stop = ""
		l.request(f)
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("failure")
		l.want(l.verdict(""), RunFailed)
		l.ask(file{modeFile, f.Nonce + ".json", form(f)})
		out := l.pushNonce(f.Nonce)
		if slices.Contains(words(out), RunStarted) || l.pushes() != 1 || l.gh.starts != 1 {
			t.Fatalf("outcomes %v, starts %d", words(out), l.gh.starts)
		}
	}
}

func TestIncidentalResult(t *testing.T) {
	for _, how := range []string{"success", "failure"} {
		l := withResults(t)
		m := l.tested("one")
		l.gh.end(how)
		l.take()
		r := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: m.Head}
		l.collect(r.Branch, r.New)
		l.request(r)
		want := mailboxwire.WordRunPassed
		if how == "failure" {
			want = mailboxwire.WordRunFailed
			l.want(l.push(), RunFailed)
		} else {
			l.want(l.push(), Pushed, RunStarted)
		}
		count := 0
		for n := range l.files() {
			f := l.result(n)
			if f.Branch == m.Feature && f.Word == want && f.Request == l.nonce() {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("missing %s for original request: %v", want, l.files())
		}
	}
}

func TestMissingPassRechecked(t *testing.T) {
	l := started(t)
	l.gh.end("success")
	l.crashIn("verdict-noted")
	id := l.farHead("feature/one")
	l.gh.add(eventStart, "feature/one", id)
	l.gh.end("failure")
	l.verdict("")
	l.must(l.resultsErr)
	l.theOne(mailboxwire.WordRunFailed)
	l.want(l.verdict(id), RunFailed)
}

func TestRecoveredStartChecksFailure(t *testing.T) {
	l := newLab(t)
	first := l.feature("one", map[string]string{"x": "x"})
	l.stop = "pushed-noted"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
		t.Fatal("no stop")
	}
	l.stop = ""
	other := first
	other.Branch = "feature/two"
	l.collect(other.Branch, first.New)
	l.request(other)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("failure")
	l.ask(file{modeFile, first.Nonce + ".json", form(first)})
	l.want(l.push(), Pushed, RunFailed)
	if l.gh.starts != 1 {
		t.Fatal("failure restarted")
	}
}

func TestPassHeldOnRerun(t *testing.T) {
	l := started(t)
	id := l.farHead("feature/one")
	l.gh.end("success")
	l.want(l.verdict(id), RunPassed)
	l.take()
	l.gh.runs[0].attempts = append(l.gh.runs[0].attempts, fakeAttempt{status: "queued"})
	l.want(l.verdict(""), RunWaits)
	l.take()
	status := func() []Outcome { return l.do(func(p *Program) error { return p.Status(id) }) }
	l.want(status(), RunWaits)
	if len(l.files()) != 0 {
		t.Fatal("status wrote results")
	}
	l.gh.end("success")
	l.want(l.verdict(id), RunPassed)
	l.want(status(), RunPassed)
	l.gh.onAny = func(w http.ResponseWriter, _ *http.Request) bool { w.WriteHeader(500); return true }
	l.want(l.verdict(id), NotRead)
	l.want(status(), RunWaits)
}

func TestMissingRepeatAfterFailure(t *testing.T) {
	l := withResults(t)
	first := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.want(l.verdict(""), RunPassed)
	second := first
	second.Branch = "feature/two"
	l.collect(second.Branch, first.New)
	l.request(second)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("failure")
	l.want(l.verdict(first.New), RunFailed, RunFailed)
	l.take()
	nonce := l.request(first)
	l.resultWrite = fullDisk
	l.want(l.push(), Pushed, RunFailed)
	l.resultWrite = nil
	l.verdict("")
	l.must(l.resultsErr)
	got := false
	for name := range l.files() {
		f := l.result(name)
		if f.Word == mailboxwire.WordRunPassed {
			t.Error("stale pass")
		}
		if f.Request == nonce && f.Word == mailboxwire.WordRunFailed {
			got = true
		}
	}
	if !got {
		t.Fatal("failure missing for repeat")
	}
}

func TestRetryFindsFailureBeforeStart(t *testing.T) {
	l := newLab(t)
	m := l.tested("one")
	l.gh.end("lost")
	first := l.gh.runs[0]
	l.gh.add(eventStart, m.Feature, m.Head)
	l.gh.end("failure")
	reads := 0
	showRuns(l.gh, func(string) (int, []ghRun) {
		reads++
		if reads == 2 {
			return 2, []ghRun{l.gh.runs[1].ghRun, first.ghRun}
		}
		return 1, []ghRun{first.ghRun}
	})
	l.refused(l.again(m.Head), RunFailed, "test")
	if l.gh.starts != 1 {
		t.Fatal("retried despite late failure")
	}
}

func TestBareVerdictAfterMerge(t *testing.T) {
	l := newLab(t)
	m := l.tested("one")
	l.gh.add(eventPush, developBranch, m.New)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.asked = nil
	l.want(l.verdict(""), RunWaits)
	if !slices.ContainsFunc(l.gh.asked, func(path string) bool { return strings.HasSuffix(path, "/1001") }) {
		t.Fatal("stopped checking head while merge was running")
	}
	l.gh.end("success")
	l.want(l.verdict(""), RunPassed)
	l.gh.asked = nil
	l.gh.runs = nil
	l.refused(l.verdict(""), NoRun, "nothing-noted")
	if len(l.gh.asked) != 0 {
		t.Fatal(l.gh.asked)
	}
	l.refused(l.verdict(m.Head), NotRead, "runs")
	// The unreadable pass is now held, so the pair must be checked again.
	l.want(l.verdict(""), NotRead, NotRead)
	l.refused(l.verdict(m.New), NotRead, "runs")
}

func TestDeletedRunBeforeMerge(t *testing.T) {
	l := newLab(t)
	f, _ := twoBranches(l)
	l.gh.endRun(0, "cancelled")
	l.gh.endRun(1, "success")
	l.gh.runs = l.gh.runs[1:]
	l.want(l.verdict(""), NotRead, NotRead)
	l.refused(l.again(f.New), NotRead, "runs")
	if l.gh.starts != 2 {
		t.Fatal("another start")
	}
}

func TestRepeatReportsNewVerdict(t *testing.T) {
	for how, want := range map[string]Word{"success": RunPassed, "lost": RunBroken, "failure": RunFailed} {
		l := newLab(t)
		l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end(how)
		out := l.push()
		l.want(out, Pushed, want)
		if out[1].Noted {
			t.Fatal("new word reported as old")
		}
		l.want(l.push(), Pushed)
		if l.pushes() != 1 || l.gh.starts != 1 {
			t.Fatal("push or start repeated")
		}
	}
}
