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

// stopAt runs a command that a crash ends at the step.
func (l *lab) stopAt(step string, f func(*Program) error) {
	l.t.Helper()
	l.stop = step
	_, _, stopped := l.run(f)
	l.stop = ""
	if !stopped {
		l.t.Fatal("did not stop at " + step)
	}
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
	for name, repeat := range map[string]bool{"a page that repeats a row": true, "a page whose total moved": false} {
		t.Run(name, func(t *testing.T) {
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
				// Without the check that the case is about, the pages would fit.
				total, runs := 3, []ghRun{l.gh.runs[1].ghRun}
				if q.URL.Query().Get("page") == "2" {
					total, runs = 2, []ghRun{l.gh.runs[0].ghRun}
					if repeat {
						total, runs = 3, []ghRun{l.gh.runs[1].ghRun, l.gh.runs[0].ghRun}
					}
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
	l.stopAt("push-noted", func(p *Program) error { return p.Push(context.Background(), "") })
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
// commit that is seen before the push is settled stays known, even when a
// second crash cuts off the reading that saw it.
func TestRunSeenBeforePushSettled(t *testing.T) {
	for _, stop := range []string{"", "runs-noted", "run-seen"} {
		t.Run("stop "+stop, func(t *testing.T) {
			l := newLab(t)
			a := l.feature("one", map[string]string{"x": "x"})
			l.want(l.push(), Pushed, RunStarted)
			l.gh.end("success")
			b := Request{Kind: KindFeature, Branch: a.Branch, Old: a.New, New: l.commit(a.New, map[string]string{"y": "y"}, "more")}
			l.collect(b.Branch, b.New)
			l.request(b)
			l.stopAt("push-made", func(p *Program) error { return p.Push(context.Background(), "") })
			l.hand(b.Branch, b.New, "failure")
			if stop == "" {
				l.verdict(a.New)
			} else {
				l.stopAt(stop, func(p *Program) error { return p.Verdict(context.Background(), a.New) })
			}
			l.gh.unlisted = func(_ bool, id int64) bool { return id == l.byHand }
			l.want(l.push(), Pushed, RunFailed)
		})
	}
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
		// A new start of the program still knows the attempt.
		l.refused(l.verdict(r.New), NotRead, "runs")
		m, out := l.mergeOf(r.New, r.Branch)
		l.refused(out, NotRead, "runs")
		if l.farHead(developBranch) != m.Old {
			t.Fatal("develop moved")
		}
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
// neither, and neither is taken for the run that was started.
func TestCandidatesInOneLine(t *testing.T) {
	for _, stop := range []string{"runs-noted", "run-seen"} {
		for _, how := range []string{"failure", "success"} {
			t.Run(stop+" "+how, func(t *testing.T) {
				l := newLab(t)
				r := l.feature("one", map[string]string{"x": "x"})
				l.gh.hidden = true
				l.want(l.push(), Pushed, RunWaits)
				l.gh.end(how)
				l.hand(r.Branch, r.New, "success")
				l.gh.hidden = false
				l.gh.unlisted = func(byCommit bool, _ int64) bool { return !byCommit }
				l.stopAt(stop, func(p *Program) error { return p.Verdict(context.Background(), r.New) })
				l.gh.unlisted = func(_ bool, id int64) bool { return id == 1001 }
				if how == "failure" {
					l.want(l.verdict(r.New), RunFailed)
				} else {
					l.refused(l.verdict(r.New), RunBroken, "more-than-one")
				}
			})
		}
	}
}

// TestStartFoundAgain: a crash came between the line that notes the run of a
// start and the one that gives it to the start. No second start is made, even
// when GitHub lists the run no longer.
func TestStartFoundAgain(t *testing.T) {
	for _, stop := range []string{"runs-noted", "run-seen"} {
		for how, word := range map[string]Word{"success": RunPassed, "": RunWaits} {
			t.Run(stop+" "+string(word), func(t *testing.T) {
				l := newLab(t)
				r := l.feature("one", map[string]string{"x": "x"})
				l.gh.hidden = true
				l.want(l.push(), Pushed, RunWaits)
				if how != "" {
					l.gh.end(how)
				}
				l.gh.hidden = false
				l.gh.unlisted = func(byCommit bool, _ int64) bool { return !byCommit }
				l.stopAt(stop, func(p *Program) error { return p.Verdict(context.Background(), r.New) })
				l.gh.hidden = true
				l.later(time.Hour)
				l.want(l.again(r.New), word)
				if n := len(l.gh.runs); n != 1 {
					t.Fatalf("%d runs were started", n)
				}
			})
		}
	}
}

// TestStartListedInPart: the first listing leaves out a field of the run that the
// program started. A complete answer, be it a listing or the run itself, makes
// up for it, and no second start is made.
func TestStartListedInPart(t *testing.T) {
	for _, field := range []string{"event", "branch"} {
		for _, listed := range []bool{true, false} {
			t.Run(field+" "+map[bool]string{true: "listed later", false: "read later"}[listed], func(t *testing.T) {
				l := newLab(t)
				r := l.feature("one", map[string]string{"x": "x"})
				l.gh.hidden = true
				l.want(l.push(), Pushed, RunWaits)
				l.gh.end("success")
				first := true
				l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
					if !first || !strings.HasSuffix(q.URL.Path, "/ci.yml/runs") {
						return false
					}
					first = false
					run := l.gh.runs[0].ghRun
					run.Attempt = 1
					if field == "event" {
						run.Event = ""
					} else {
						run.HeadBranch = ""
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "workflow_runs": []ghRun{run}})
					return true
				}
				l.refused(l.verdict(r.New), NotRead, "runs")
				l.gh.hidden = !listed
				l.later(time.Hour)
				l.want(l.again(r.New), RunPassed)
				if n := len(l.gh.runs); n != 1 {
					t.Fatalf("%d runs were started", n)
				}
			})
		}
	}
}

// TestHandRunListedInPart: a run by hand was noted without its branch before the
// start. Once the branch is known, the run still counts as older than the start.
func TestHandRunListedInPart(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.hand(r.Branch, l.commit(l.develop, map[string]string{"y": "y"}, "older"), "success")
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || q.URL.Query().Get("branch") == "" {
			return false
		}
		first = false
		run := l.gh.runs[0].ghRun
		run.Attempt, run.HeadBranch = 1, ""
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "workflow_runs": []ghRun{run}})
		return true
	}
	l.refused(l.push()[1:], NotRead, "runs")
	l.gh.unlisted = func(_ bool, id int64) bool { return id == l.byHand }
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.gh.unlisted = nil
	out := l.verdict(r.New)
	l.want(out, RunPassed)
	if !slices.Equal(out[0].Runs, []int64{1002}) {
		t.Errorf("runs %v", out[0].Runs)
	}
	l.want(l.again(r.New), RunPassed)
	if l.gh.starts != 1 {
		t.Fatalf("%d starts", l.gh.starts)
	}
}

// TestManyListedInPart: several runs that were listed once and in part are read
// in one verdict.
func TestManyListedInPart(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	for _, branch := range []string{"two", "three", "four", "five"} {
		l.hand(branch, r.New, "success")
	}
	first := true
	l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
		if !first || !strings.HasSuffix(q.URL.Path, "/ci.yml/runs") || q.URL.Query().Get("branch") != "" {
			return false
		}
		first, l.gh.hidden = false, true
		var runs []ghRun
		for _, r := range slices.Backward(l.gh.runs) {
			run := r.ghRun
			run.Attempt, run.HeadBranch = 1, ""
			runs = append(runs, run)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(runs), "workflow_runs": runs})
		return true
	}
	l.want(l.verdict(r.New), RunPassed)
}

// TestSecondCandidateHolds: a crash came right after a run of another commit was
// noted that counts against a start with a pass. The status shows no pass.
func TestSecondCandidateHolds(t *testing.T) {
	l := newLab(t)
	r := l.feature("one", map[string]string{"x": "x"})
	l.want(l.push(), Pushed, RunStarted)
	l.gh.end("success")
	l.want(l.verdict(r.New), RunPassed)
	l.hand(r.Branch, l.commit(r.New, map[string]string{"y": "y"}, "more"), "success")
	l.stopAt("runs-noted", func(p *Program) error { return p.Verdict(context.Background(), r.New) })
	for _, o := range l.do(func(p *Program) error { return p.Status(r.New) }) {
		if o.Word == RunPassed {
			t.Errorf("status %+v", o)
		}
	}
	l.refused(l.verdict(r.New), RunBroken, "more-than-one")
}

// answer writes a run as GitHub would show it at an attempt.
func answer(w http.ResponseWriter, run ghRun, attempt int, status, conclusion string) bool {
	run.Attempt, run.Status, run.Conclusion = attempt, status, conclusion
	_ = json.NewEncoder(w).Encode(run)
	return true
}

// TestAttemptReadOnce: an attempt that only one answer about the run itself
// named is not forgotten, neither by the next reading of the same verdict nor
// after an answer that was not complete.
func TestAttemptReadOnce(t *testing.T) {
	t.Run("a hand run", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		l.hand("two", r.New, "success")
		l.hand("three", r.New, "success")
		three := l.gh.runs[2]
		three.attempts = append(three.attempts, three.attempts[0])
		reads := map[string]int{}
		l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
			id := q.URL.Path[strings.LastIndexByte(q.URL.Path, '/')+1:]
			reads[id]++
			switch {
			case id == "1002" && reads[id] == 1:
				return answer(w, l.gh.runs[1].ghRun, 2, "in_progress", "")
			case id == "1003" && reads[id] == 1:
				return answer(w, three.ghRun, 1, "completed", "success")
			}
			return false
		}
		l.refused(l.verdict(r.New), NotRead, "runs")
		l.refused(l.verdict(r.New), NotRead, "runs")
	})
	t.Run("an incomplete answer", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		first := true
		l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
			if !first || !strings.HasSuffix(q.URL.Path, "/runs/1001") {
				return false
			}
			first = false
			return answer(w, l.gh.runs[0].ghRun, 2, "completed", "")
		}
		l.refused(l.verdict(r.New), NotRead, "runs")
		l.refused(l.verdict(r.New), NotRead, "runs")
	})
	t.Run("jobs that were not read", func(t *testing.T) {
		l := newLab(t)
		r := l.feature("one", map[string]string{"x": "x"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		first := true
		l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
			switch {
			case first && strings.HasSuffix(q.URL.Path, "/runs/1001"):
				first = false
				return answer(w, l.gh.runs[0].ghRun, 2, "completed", "failure")
			case strings.HasSuffix(q.URL.Path, "/attempts/2/jobs"):
				w.WriteHeader(http.StatusBadGateway)
				return true
			}
			return false
		}
		l.refused(l.verdict(r.New), NotRead, "runs")
		l.refused(l.verdict(r.New), NotRead, "runs")
	})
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
