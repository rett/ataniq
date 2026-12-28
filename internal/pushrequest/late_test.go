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

func TestMergeAfterResultRecovery(t *testing.T) {
	for how, want := range map[string]Word{"failure": RunFailed, "running": RunWaits} {
		t.Run(how, func(t *testing.T) {
			l := withResults(t)
			m := l.tested("one")
			l.resultWrite = fullDisk
			l.want(l.verdict(m.Head), RunPassed)
			l.resultWrite = nil

			// The missing pass is recovered before the scanners. The next API
			// client is made when the files are checked after both scans.
			recovered, rerun := false, false
			out := l.do(func(p *Program) error {
				step, client := p.step, p.apiFor
				p.step = func(name string) {
					step(name)
					if name == "result-written" {
						recovered = true
					}
				}
				p.apiFor = func(a *api) {
					client(a)
					if recovered && !rerun {
						rerun = true
						r := l.gh.runs[0]
						r.attempts = append(r.attempts, fakeAttempt{status: "in_progress"})
						if how == "failure" {
							l.gh.end(how)
						}
					}
				}
				return p.Push(context.Background(), "")
			})
			if !rerun || l.farHead(developBranch) != m.Old {
				t.Fatalf("rerun %v, merge outcome %v", rerun, words(out))
			}
			l.want(out, want)
		})
	}
}

func TestJobIDs(t *testing.T) {
	for _, id := range []int{2, 0, -1} {
		l := newLab(t)
		m := l.tested("one")
		l.gh.onAny = func(w http.ResponseWriter, r *http.Request) bool {
			if !strings.HasSuffix(r.URL.Path, "/jobs") {
				return false
			}
			job := func(id int, name string) any {
				return map[string]any{"id": id, "name": name, "status": "completed", "conclusion": "success", "steps": []ghStep{{"success"}}}
			}
			jobs := []any{job(1, "suite"), job(2, "tags")}
			if r.URL.Query().Get("page") == "2" {
				jobs = []any{job(id, "tags")}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 3, "jobs": jobs})
			return true
		}
		l.refused(l.again(m.Head), NotRead, "runs")
		l.refused(l.push(), NotRead, "runs")
		if l.gh.starts != 1 || l.farHead(developBranch) != m.Old {
			t.Fatal("new start or merge")
		}
	}
}

func lateRuns(t *testing.T) (*lab, Request, Request) {
	t.Helper()
	l := newLab(t)
	a := l.feature("one", map[string]string{"x": "x"})
	l.gh.hidden = true
	l.want(l.push(), Pushed, RunWaits)
	b := Request{Kind: KindFeature, Branch: a.Branch, Old: a.New, New: l.commit(a.New, map[string]string{"y": "y"}, "more")}
	l.collect(b.Branch, b.New)
	l.request(b)
	l.want(l.push(), Pushed, RunWaits)
	l.gh.hidden = false
	l.gh.endRun(1, "success")
	l.later(time.Hour)
	return l, a, b
}

func TestLateRunAcrossCommits(t *testing.T) {
	for how, want := range map[string]Word{"failure": RunFailed, "running": RunWaits, "success": RunPassed} {
		t.Run(how, func(t *testing.T) {
			l, a, b := lateRuns(t)
			if how != "running" {
				l.gh.endRun(0, how)
			}
			out := l.verdict(a.New)
			l.want(out, want)
			if !slices.Equal(out[0].Runs, []int64{1001}) {
				t.Fatal(out)
			}
			out = l.verdict(b.New)
			l.want(out, RunPassed)
			if !slices.Equal(out[0].Runs, []int64{1002}) {
				t.Fatal(out)
			}
			c := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: a.New}
			l.collect(c.Branch, c.New)
			l.request(c)
			if want == RunFailed {
				l.want(l.push(), RunFailed)
			} else {
				l.want(l.push(), Pushed, RunStarted)
				l.gh.end("success")
			}
			m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: a.New, Feature: c.Branch, New: l.merge(l.develop, a.New)}
			l.collect(DevelopNextBranch, m.New)
			l.record(m, 0)
			l.request(m)
			if want == RunPassed {
				l.gh.add(eventPush, developBranch, m.New)
				l.want(l.push(), Pushed, RunStarted)
			} else {
				l.want(l.push(), want)
				if l.farHead(developBranch) != m.Old {
					t.Fatal("develop moved")
				}
			}
		})
	}
}

func TestLateRunBeforeSameCommitAgain(t *testing.T) {
	l, a, b := lateRuns(t)
	l.gh.endRun(0, "lost")
	l.github(a.Branch, a.New)
	l.want(l.again(a.New), RunStarted)
	l.gh.end("success")
	out := l.verdict(a.New)
	l.want(out, RunPassed)
	if !slices.Equal(out[0].Runs, []int64{1001, 1003}) {
		t.Fatal(out)
	}
	l.want(l.verdict(b.New), RunPassed)
	l.gh.endRun(0, "failure")
	l.want(l.verdict(a.New), RunFailed)
}

func TestLateRunSeenOnlyWhileCheckingNextCommit(t *testing.T) {
	l, a, b := lateRuns(t)
	l.gh.endRun(0, "failure")
	l.want(l.verdict(b.New), RunPassed)
	l.gh.hidden = true
	l.want(l.verdict(a.New), RunFailed)
}

func TestRetryRechecksKnownAttempt(t *testing.T) {
	l := newLab(t)
	m := l.tested("one")
	l.gh.end("lost")
	reads := 0
	showRuns(l.gh, func(string) (int, []ghRun) {
		reads++
		r := l.gh.runs[0]
		if reads == 2 {
			r.attempts = append(r.attempts, fakeAttempt{status: "completed", conclusion: "failure", jobs: []ghJob{job("suite", "failure", "failure")}})
		}
		return 1, []ghRun{r.ghRun}
	})
	l.refused(l.again(m.Head), RunFailed, "test")
	if l.gh.starts != 1 {
		t.Fatal("restarted despite failed attempt")
	}
}
