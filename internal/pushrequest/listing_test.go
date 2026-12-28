package pushrequest

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func showRuns(g *fakeGitHub, page func(string) (int, []ghRun)) {
	g.onAny = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/ci.yml/runs") {
			return false
		}
		count, runs := page(r.URL.Query().Get("page"))
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": count, "workflow_runs": runs})
		return true
	}
}

func TestLaterCandidate(t *testing.T) {
	for _, how := range []string{"hidden first", "second page", "old id disappears", "late ambiguity", "short listing"} {
		t.Run(how, func(t *testing.T) {
			l := newLab(t)
			f := l.feature("one", map[string]string{"x": "x"})
			var first, second *fakeRun
			l.gh.onStart = func(w http.ResponseWriter, _ *http.Request, ref string) {
				first = l.gh.add(eventStart, ref, f.New)
				second = l.gh.add(eventStart, ref, f.New)
				showRuns(l.gh, func(string) (int, []ghRun) { return 1, []ghRun{second.ghRun} })
				w.WriteHeader(http.StatusNoContent)
			}
			l.want(l.push(), Pushed, RunStarted)
			l.gh.endRun(1, "success")
			l.want(l.verdict(f.New), RunPassed)
			l.later(time.Hour)
			l.gh.endRun(0, "failure")
			l.gh.onAny = nil
			want := RunFailed
			switch how {
			case "second page", "short listing":
				showRuns(l.gh, func(page string) (int, []ghRun) {
					if page == "2" {
						if how == "short listing" {
							return 2, []ghRun{}
						}
						return 2, []ghRun{first.ghRun}
					}
					return 2, []ghRun{second.ghRun}
				})
				if how == "short listing" {
					want = NotRead
				}
			case "old id disappears":
				showRuns(l.gh, func(string) (int, []ghRun) { return 1, []ghRun{first.ghRun} })
			case "late ambiguity":
				l.gh.endRun(0, "success")
				want = RunBroken
			}
			out := l.verdict(f.New)
			l.want(out, want)
			if want != NotRead && !slices.Equal(out[0].Runs, []int64{first.ID, second.ID}) {
				t.Fatal(out[0].Runs)
			}
			if want == RunBroken {
				if slices.Contains(words(l.do(func(p *Program) error { return p.Status(f.New) })), RunPassed) {
					t.Fatal("pass survived ambiguity")
				}
				l.gh.endRun(0, "failure")
				want = RunFailed
			}
			l.want(l.again(f.New), want)
			if l.gh.starts != 1 {
				t.Fatal("another start")
			}
			m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New)}
			l.collect(DevelopNextBranch, m.New)
			l.record(m, 0)
			l.request(m)
			l.want(l.push(), want)
			if l.farHead(developBranch) != l.develop {
				t.Fatal("develop moved")
			}
		})
	}
}
