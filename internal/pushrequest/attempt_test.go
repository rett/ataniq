package pushrequest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestIncompleteHistory(t *testing.T) {
	for _, what := range []string{"too many attempts", "unfinished earlier attempt", "missing job count", "missing steps"} {
		t.Run(what, func(t *testing.T) {
			l := newLab(t)
			m := l.tested("one")
			r := l.gh.runs[0]
			switch what {
			case "too many attempts":
				l.gh.end("failure")
				for range maxAttempts {
					r.attempts = append(r.attempts, fakeAttempt{})
					l.gh.end("success")
				}
			case "unfinished earlier attempt":
				r.attempts[0].status = "in_progress"
				r.attempts = append(r.attempts, fakeAttempt{})
				l.gh.end("success")
			case "missing job count":
				l.gh.onAny = func(w http.ResponseWriter, q *http.Request) bool {
					if !strings.HasSuffix(q.URL.Path, "/jobs") {
						return false
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"jobs": r.attempts[0].jobs})
					return true
				}
			case "missing steps":
				r.attempts[0].jobs[0].Steps = nil
			}
			l.refused(l.again(m.Head), NotRead, "runs")
			l.refused(l.verdict(m.Head), NotRead, "runs")
			l.refused(l.push(), NotRead, "runs")
			if l.gh.starts != 1 || l.farHead(developBranch) != m.Old {
				t.Fatal("new start or merge")
			}
		})
	}
}

func TestFailedStepInAnyJob(t *testing.T) {
	for _, how := range []string{"failure", "success", "cancelled"} {
		l := newLab(t)
		m := l.tested("one")
		a := &l.gh.runs[0].attempts[0]
		a.jobs = append(a.jobs, job("extra", how, "failure"))
		l.refused(l.push(), RunFailed, "test")
		if l.farHead(developBranch) != m.Old {
			t.Fatal("merge moved")
		}
	}
}

func TestChangedBrokenVerdict(t *testing.T) {
	l := started(t)
	l.gh.end("lost")
	l.want(l.verdict(""), RunBroken)
	l.take()
	r := l.gh.runs[0]
	for _, name := range []string{"suite", "tags"} {
		l.later(time.Hour)
		r.attempts = append(r.attempts, fakeAttempt{status: "completed", conclusion: "success", jobs: []ghJob{job(name, "success", "success")}})
		l.refused(l.verdict(""), RunBroken, "job-missing")
		files := l.files()
		if len(files) != 1 {
			t.Fatalf("files %v", files)
		}
		for path := range files {
			f := l.result(path)
			if f.At != stamp(l.now) || len(f.Failed) != 1 || f.Failed[0] == name {
				t.Fatalf("stale result %+v", f)
			}
		}
		l.take()
	}
}
