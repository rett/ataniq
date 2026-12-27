package pushrequest

import (
	"net/http"
	"slices"
	"testing"
)

// A start for which GitHub shows more than one run. Nobody can say which one
// this program started, so none can let the commit pass, but a failed one fails
// it.

// manyRuns pushes a feature whose start shows the runs 1001 and 1002, both at
// work, and makes its merge with a review record. The merge is not asked for
// yet.
func manyRuns(t *testing.T) (l *lab, feature, merge Request) {
	t.Helper()
	l = newLab(t)
	feature = l.feature("one", map[string]string{"one.txt": "1\n"})
	l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
		l.gh.add(eventStart, ref, feature.New)
		l.gh.add(eventStart, ref, feature.New)
		w.WriteHeader(http.StatusNoContent)
	}
	out := l.push()
	l.want(out, Pushed, RunBroken)
	if out[1].Detail != "more-than-one" {
		t.Fatalf("outcome %+v", out[1])
	}
	l.gh.onStart = nil
	merge = Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: feature.New, Feature: feature.Branch, New: l.merge(l.develop, feature.New)}
	l.collect(DevelopNextBranch, merge.New)
	l.record(merge.Old, merge.Head, 0)
	return l, feature, merge
}

// endRun ends the run number n in the order of the starts.
func (g *fakeGitHub) endRun(n int, how string) {
	all := g.runs
	g.runs = all[:n+1]
	g.end(how)
	g.runs = all
}

func TestManyRunsOneFailed(t *testing.T) {
	for name, how := range map[string][2]string{"the first": {"failure", "success"}, "the second": {"success", "failure"}} {
		t.Run(name, func(t *testing.T) {
			l, f, m := manyRuns(t)
			failed := func(out []Outcome) {
				t.Helper()
				if o := l.refused(out, RunFailed, "test"); !slices.Equal(o.Runs, []int64{1001, 1002}) {
					t.Errorf("runs %v", o.Runs)
				}
				if l.gh.starts != 1 || l.pushes() != 1 || l.farHead(developBranch) != l.develop {
					t.Fatalf("%d starts, %d pushes", l.gh.starts, l.pushes())
				}
			}
			l.gh.endRun(0, how[0])
			l.gh.endRun(1, how[1])
			failed(l.verdict(f.New))
			failed(l.again(f.New))
			failed(l.verdict(f.New))
			l.request(m)
			failed(l.check())
			failed(l.push())
			l.want(l.do(func(p *Program) error { return p.Status(f.New) }), RunFailed)
			l.request(f)
			l.want(l.push(), Pushed, RunFailed)

			// push again and the push of the merge find the failure by themselves.
			l, f, m = manyRuns(t)
			l.gh.endRun(0, how[0])
			l.gh.endRun(1, how[1])
			failed(l.again(f.New))
			l, _, m = manyRuns(t)
			l.gh.endRun(0, how[0])
			l.gh.endRun(1, how[1])
			l.request(m)
			failed(l.push())
		})
	}
}

// TestManyRunsAtWork: one run of such a start is still at work when a later
// start has passed. The commit waits for it.
func TestManyRunsAtWork(t *testing.T) {
	for how, want := range map[string]Word{"failure": RunFailed, "lost": RunPassed, "success": RunPassed} {
		t.Run(how, func(t *testing.T) {
			l, f, m := manyRuns(t)
			l.gh.endRun(1, "success")
			l.refused(l.verdict(f.New), RunBroken, "more-than-one")
			l.want(l.again(f.New), RunStarted)
			l.gh.endRun(2, "success")
			l.refused(l.verdict(f.New), RunWaits, "running")
			l.refused(l.verdict(""), RunWaits, "running")
			l.refused(l.again(f.New), RunWaits, "running")
			l.request(m)
			l.refused(l.push(), RunWaits, "running")

			l.gh.endRun(0, how)
			l.want(l.verdict(""), want)
			l.want(l.again(f.New), want)
			l.gh.add(eventPush, developBranch, m.New)
			out := l.push()
			if want == RunPassed {
				l.want(out, Pushed, RunStarted)
				return
			}
			l.want(out, RunFailed)
			if l.farHead(developBranch) != l.develop || l.gh.starts != 2 {
				t.Errorf("develop moved, or %d starts", l.gh.starts)
			}
		})
	}
}

// TestManyRunsOfOthers: a failed run of another commit says nothing about this
// one, and a start that GitHub refused hides no failure before it.
func TestManyRunsOfOthers(t *testing.T) {
	refuse := func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusUnprocessableEntity) }
	l, f, _ := manyRuns(t)
	l.gh.runs[0].HeadSHA = l.develop
	l.gh.endRun(0, "failure")
	l.gh.endRun(1, "success")
	l.refused(l.verdict(f.New), RunBroken, "more-than-one")
	l.gh.onStart = refuse
	l.refused(l.again(f.New), RunBroken, "start-refused")
	l.refused(l.verdict(f.New), RunBroken, "start-refused")
	l.gh.onStart = nil
	l.want(l.again(f.New), RunStarted)
	l.gh.end("success")
	l.want(l.verdict(f.New), RunPassed)

	l, f, _ = manyRuns(t)
	l.gh.endRun(1, "success")
	l.gh.onStart = refuse
	l.refused(l.again(f.New), RunBroken, "start-refused")
	l.gh.endRun(0, "failure")
	l.refused(l.again(f.New), RunFailed, "test")
}
