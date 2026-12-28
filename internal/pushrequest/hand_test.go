package pushrequest

import (
	"net/http"
	"slices"
	"testing"
	"time"
)

// TestHandRun: a run that somebody started on GitHub's page, because the
// program could not, counts for its commit like any other.
func TestHandRun(t *testing.T) {
	refuse := func(w http.ResponseWriter, _ *http.Request, _ string) { w.WriteHeader(http.StatusForbidden) }
	hand := func(l *lab, r Request, how string) {
		l.gh.mu.Lock()
		l.gh.add(eventStart, r.Branch, r.New)
		l.gh.mu.Unlock()
		if how != "" {
			l.gh.end(how)
		}
	}
	ways := map[string]func(l *lab, r Request, how string) string{
		"refused then again": func(l *lab, r Request, how string) string {
			l.gh.onStart = refuse
			l.want(l.push(), Pushed, RunBroken)
			l.gh.onStart = nil
			hand(l, r, how)
			l.again(r.New)
			return r.Branch
		},
		"refused then another branch": func(l *lab, r Request, how string) string {
			l.gh.onStart = refuse
			l.want(l.push(), Pushed, RunBroken)
			l.gh.onStart = nil
			hand(l, r, how)
			other := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: r.New}
			l.collect(other.Branch, other.New)
			l.request(other)
			l.push()
			return other.Branch
		},
		"no start made then push repeated": func(l *lab, r Request, how string) string {
			l.gh.onAny = func(w http.ResponseWriter, _ *http.Request) bool {
				if l.farHead(r.Branch) == "" {
					return false
				}
				w.WriteHeader(http.StatusBadGateway)
				return true
			}
			l.push()
			l.gh.onAny = nil
			hand(l, r, how)
			l.push()
			return r.Branch
		},
	}
	for name, way := range ways {
		for how, words := range map[string][]Word{
			"failure": {RunFailed},
			"":        {RunWaits, RunBroken}, // broken: two runs, and one is still at work
		} {
			t.Run(name+" "+string(words[0]), func(t *testing.T) {
				l := newLab(t)
				r := l.feature("one", map[string]string{"x": "x"})
				branch := way(l, r, how)
				// Whatever the program started itself passes.
				if len(l.gh.runs) > 1 {
					l.gh.end("success")
				}
				m := Request{Kind: KindDevelop, Branch: developBranch, Old: l.develop, Head: r.New, Feature: branch, New: l.merge(l.develop, r.New)}
				l.collect(DevelopNextBranch, m.New)
				l.record(m, 0)
				l.request(m)
				out := l.push()
				if len(out) != 1 || !slices.Contains(words, out[0].Word) || l.farHead(developBranch) != m.Old {
					t.Fatalf("merge %+v", out)
				}
			})
		}
	}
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
