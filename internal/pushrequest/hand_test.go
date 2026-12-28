package pushrequest

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// hand is a run that somebody started on GitHub's page. An empty how leaves it
// at work.
func (l *lab) hand(branch, commit, how string) {
	l.gh.mu.Lock()
	l.byHand = l.gh.add(eventStart, branch, commit).ID
	l.gh.mu.Unlock()
	if how != "" {
		l.gh.end(how)
	}
}

// down makes GitHub's interface fail once the commit is on the branch, so that
// the program pushes and starts nothing.
func (l *lab) down(r Request) {
	l.gh.onAny = func(w http.ResponseWriter, _ *http.Request) bool {
		if l.farHead(r.Branch) != r.New {
			return false
		}
		w.WriteHeader(http.StatusBadGateway)
		return true
	}
	l.push()
	l.gh.onAny = nil
}

// second asks for the commit of r under another branch.
func (l *lab) second(r Request) string {
	other := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: r.New}
	l.collect(other.Branch, other.New)
	l.request(other)
	l.push()
	return other.Branch
}

func (l *lab) mergeOf(head, branch string) (Request, []Outcome) {
	m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: head, Feature: branch, New: l.merge(l.develop, head)}
	l.collect(DevelopNextBranch, m.New)
	l.record(m, 0)
	l.request(m)
	return m, l.push()
}

// TestHandRun: a run that somebody started by hand, wherever and whenever,
// can hold or fail its commit.
func TestHandRun(t *testing.T) {
	refuse := func(l *lab) {
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusForbidden) }
		l.want(l.push(), Pushed, RunBroken)
		l.gh.onStart = nil
	}
	ways := map[string]func(l *lab, r Request, how string) (head, branch string){
		"refused then again": func(l *lab, r Request, how string) (string, string) {
			refuse(l)
			l.hand(r.Branch, r.New, how)
			l.again(r.New)
			return r.New, r.Branch
		},
		"refused then another branch": func(l *lab, r Request, how string) (string, string) {
			refuse(l)
			l.hand(r.Branch, r.New, how)
			return r.New, l.second(r)
		},
		"no start made then push repeated": func(l *lab, r Request, how string) (string, string) {
			l.down(r)
			l.hand(r.Branch, r.New, how)
			l.push()
			return r.New, r.Branch
		},
		"no start made then another branch": func(l *lab, r Request, how string) (string, string) {
			l.down(r)
			l.hand(r.Branch, r.New, how)
			return r.New, l.second(r)
		},
		"no start made for a second commit": func(l *lab, r Request, how string) (string, string) {
			l.want(l.push(), Pushed, RunStarted)
			l.gh.end("success")
			l.want(l.verdict(r.New), RunPassed)
			next := Request{Kind: KindFeature, Branch: r.Branch, Old: r.New, New: l.commit(r.New, map[string]string{"y": "y"}, "more")}
			l.collect(next.Branch, next.New)
			l.request(next)
			l.down(next)
			l.hand(next.Branch, next.New, how)
			l.push()
			return next.New, next.Branch
		},
		"a branch the program never pushed": func(l *lab, r Request, how string) (string, string) {
			l.want(l.push(), Pushed, RunStarted)
			l.hand("elsewhere", r.New, how)
			l.gh.endRun(0, "success")
			return r.New, r.Branch
		},
	}
	for name, way := range ways {
		for how, word := range map[string]Word{"failure": RunFailed, "": RunWaits} {
			t.Run(name+" "+string(word), func(t *testing.T) {
				l := newLab(t)
				r := l.feature("one", map[string]string{"x": "x"})
				head, branch := way(l, r, how)
				// The run that the program started last, if any, passes.
				if n := len(l.gh.runs) - 1; l.gh.runs[n].ID != l.byHand && l.gh.runs[n].attempts[0].status != "completed" {
					l.gh.end("success")
				}
				m, out := l.mergeOf(head, branch)
				if len(out) != 1 || out[0].Word != word || l.farHead(developBranch) != m.Old {
					t.Fatalf("merge %+v", out)
				}
			})
		}
	}
}

// TestHandRunNoPass: a run by hand that passed is not taken for the program's
// own, which GitHub does not list yet.
func TestHandRunNoPass(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.down(r)
	l.hand(r.Branch, r.New, "success")
	l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusNoContent) }
	l.push()
	l.want(l.verdict(r.New), RunWaits)
	m, out := l.mergeOf(r.New, r.Branch)
	l.refused(out, RunWaits, "not-found")
	if l.farHead(developBranch) != m.Old {
		t.Fatal("develop moved")
	}
	l.hand(r.Branch, r.New, "success") // the program's own, listed late
	l.want(l.verdict(r.New), RunPassed)
}

// TestHandRunAfterPass: a later run by hand takes a pass back, and one that
// failed stays noted when GitHub no longer lists it.
func TestHandRunAfterPass(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.want(l.verdict(r.New), RunPassed)
	l.hand("elsewhere", r.New, "")
	l.want(l.verdict(r.New), RunWaits)
	l.gh.end("failure")
	l.want(l.verdict(r.New), RunFailed)
	l.gh.mu.Lock()
	l.gh.runs = l.gh.runs[:1]
	l.gh.mu.Unlock()
	l.want(l.verdict(r.New), RunFailed)
	if _, out := l.mergeOf(r.New, r.Branch); len(out) != 1 || out[0].Word != RunFailed {
		t.Fatalf("merge %+v", out)
	}
}

// TestListingsDisagree: a listing that lacks a run hides no hand run and does not
// settle which of two runs is the program's own.
func TestListingsDisagree(t *testing.T) {
	t.Run("a hand run only by branch", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.down(r)
		l.hand(r.Branch, r.New, "failure")
		l.gh.unlisted = func(byCommit bool, _ int64) bool { return byCommit }
		l.want(l.push(), Pushed, RunFailed)
	})
	t.Run("a hand run only by commit", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.down(r)
		l.hand(r.Branch, r.New, "success")
		l.gh.unlisted = func(byCommit bool, _ int64) bool { return !byCommit }
		l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusNoContent) }
		l.want(l.push(), Pushed, RunWaits)
		l.gh.unlisted = nil
		l.want(l.verdict(r.New), RunWaits)
	})
	t.Run("a second candidate only by commit", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.gh.unlisted = func(byCommit bool, id int64) bool { return !byCommit && id == 1001 }
		l.want(l.push(), Pushed, RunWaits)
		l.gh.end("lost")
		l.hand(r.Branch, r.New, "success")
		l.refused(l.verdict(r.New), RunBroken, "more-than-one")
	})
	t.Run("a page whose total moved", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.hand("elsewhere", r.New, "")
		l.gh.hidden = true
		l.want(l.push(), Pushed, RunWaits)
		l.gh.hidden = false
		l.gh.endRun(0, "failure")
		l.gh.endRun(1, "success")
		l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
			if !strings.HasSuffix(q.URL.Path, "/ci.yml/runs") || q.URL.Query().Get("branch") != "" {
				return false
			}
			// A run came in between the pages, so the second repeats a row.
			total, runs := 2, []ghRun{l.gh.runs[1].ghRun}
			if q.URL.Query().Get("page") == "2" {
				total, runs = 3, []ghRun{l.gh.runs[1].ghRun, l.gh.runs[0].ghRun}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": total, "workflow_runs": runs})
			return true
		}
		l.refused(l.verdict(r.New), NotRead, "runs")
		l.gh.onAny = nil
		l.gh.unlisted = func(_ bool, id int64) bool { return id == l.byHand }
		l.want(l.verdict(r.New), RunFailed)
	})
}

// TestNewAttemptWhileRead: a repeat that shows only in the later listing takes
// the pass back in the same verdict.
func TestNewAttemptWhileRead(t *testing.T) {
	for how, word := range map[string]Word{"failure": RunFailed, "": RunWaits} {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		done := false
		l.gh.onAny = func(_ http.ResponseWriter, q *http.Request) bool {
			if !done && strings.HasSuffix(q.URL.Path, "/ci.yml/runs") && q.URL.Query().Get("branch") == "" {
				done = true
				a := fakeAttempt{status: "in_progress"}
				if how != "" {
					a = fakeAttempt{status: "completed", conclusion: how, jobs: []ghJob{job("suite", how, "success", how), job("tags", "success", "success")}}
				}
				l.gh.runs[0].attempts = append(l.gh.runs[0].attempts, a)
			}
			return false
		}
		l.want(l.verdict(r.New), word)
	}
}

// TestOlderRequestSettled: a run kept with a newer request is still known once
// an older push of the same commit turns out to have been made.
func TestOlderRequestSettled(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.stop = "push-noted"
	l.run(func(p *Program) error { return p.Push(context.Background(), "") })
	l.stop = ""
	other := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: r.New}
	l.collect(other.Branch, other.New)
	l.request(other)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.hand("elsewhere", r.New, "")
	l.request(other)
	l.want(l.push(), Pushed, RunWaits)
	l.github(r.Branch, r.New)
	l.gh.end("failure")
	l.gh.unlisted = func(_ bool, id int64) bool { return id == l.byHand }
	out := l.verdict(r.New)
	if !slices.ContainsFunc(out, func(o Outcome) bool { return o.Word == RunFailed }) {
		t.Fatalf("verdict %+v", out)
	}
}

// TestRunSeenBeforePushSettled: a crash came between a push and its line. A run of the
// commit that is seen before the push is settled stays known.
func TestRunSeenBeforePushSettled(t *testing.T) {
	l := newLab(t)
	a := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	b := Request{Kind: KindFeature, Branch: a.Branch, Old: a.New, New: l.commit(a.New, map[string]string{"y": "y"}, "more")}
	l.collect(b.Branch, b.New)
	l.request(b)
	l.stop = "push-made"
	l.run(func(p *Program) error { return p.Push(context.Background(), "") })
	l.stop = ""
	l.hand(b.Branch, b.New, "failure")
	l.verdict(a.New)
	l.gh.unlisted = func(_ bool, id int64) bool { return id == l.byHand }
	l.want(l.push(), Pushed, RunFailed)
}

// TestStaleAttempt: once a newer attempt was named, answers that know only the
// older one give no pass, in the verdict or in the status.
func TestStaleAttempt(t *testing.T) {
	for _, byCommit := range []bool{true, false} {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		l.want(l.verdict(r.New), RunPassed)
		old := l.gh.runs[0].ghRun
		old.Attempt, old.Status, old.Conclusion = 1, "completed", "success"
		l.gh.runs[0].attempts = append(l.gh.runs[0].attempts, fakeAttempt{status: "completed", conclusion: "failure",
			jobs: []ghJob{job("suite", "failure", "success", "failure"), job("tags", "success", "success")}})
		named := false
		l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
			switch {
			case strings.HasSuffix(q.URL.Path, "/runs/1001"):
				_ = json.NewEncoder(w).Encode(old)
				return true
			case strings.HasSuffix(q.URL.Path, "/ci.yml/runs"):
				if !named && (q.URL.Query().Get("branch") == "") == byCommit {
					named = true
					return false
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "workflow_runs": []ghRun{old}})
				return true
			}
			return false
		}
		l.refused(l.verdict(r.New), NotRead, "runs")
		for _, o := range l.do(func(p *Program) error { return p.Status(r.New) }) {
			if o.Word == RunPassed {
				t.Errorf("status %+v", o)
			}
		}
		l.gh.onAny = nil
		l.want(l.verdict(r.New), RunFailed)
	}
}

// TestCandidatesInOneLine: a crash after the first line about two runs loses
// neither.
func TestCandidatesInOneLine(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.gh.hidden = true
	l.want(l.push(), Pushed, RunWaits)
	l.gh.end("failure")
	l.hand(r.Branch, r.New, "success")
	l.gh.hidden = false
	l.gh.unlisted = func(byCommit bool, _ int64) bool { return !byCommit }
	l.stop = "run-seen"
	l.run(func(p *Program) error { return p.Verdict(context.Background(), r.New) })
	l.stop = ""
	l.gh.unlisted = func(_ bool, id int64) bool { return id == 1001 }
	l.want(l.verdict(r.New), RunFailed)
}

// TestMergePushedTwice: somebody set develop back, and the second push of the
// same merge finds its own run.
func TestMergePushedTwice(t *testing.T) {
	l := newLab(t)
	m := l.tested("one")
	l.gh.end("success")
	l.gh.add(eventPush, developBranch, m.New)
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.want(l.verdict(m.New), RunPassed)
	l.github(developBranch, m.Old)
	l.request(m)
	l.gh.hidden = true
	l.push()
	l.gh.hidden = false
	l.gh.add(eventPush, developBranch, m.New)
	l.gh.end("success")
	l.later(time.Hour)
	// Both pushes know both runs, and neither takes one of them for its pass.
	out := l.verdict(m.New)
	if len(out) != 2 {
		t.Fatalf("verdict %+v", out)
	}
	for _, o := range out {
		if o.Word != RunBroken || o.Detail != "more-than-one" || len(o.Runs) != 2 {
			t.Errorf("verdict %+v", o)
		}
	}
}
