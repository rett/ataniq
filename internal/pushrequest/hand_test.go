package pushrequest

import (
	"net/http"
	"testing"
	"time"
)

// hand is a run that somebody started on GitHub's page. An empty how leaves it
// at work.
func (l *lab) hand(branch, commit, how string) {
	l.gh.mu.Lock()
	l.gh.add(eventStart, branch, commit)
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
				n := len(l.gh.runs)
				head, branch := way(l, r, how)
				// Whatever the program started itself passes.
				if last := l.gh.runs[len(l.gh.runs)-1]; len(l.gh.runs) > n+1 && last.HeadBranch != "elsewhere" {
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
