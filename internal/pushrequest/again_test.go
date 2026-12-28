package pushrequest

import (
	"context"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"ataniq/internal/exchange/mailboxwire"
)

// The same commit asked for again under a new nonce.

// repeated wants that the outcomes name the request of nonce and come from the
// journal, and that GitHub was not touched since there were so many pushes and
// starts.
func (l *lab) repeated(out []Outcome, nonce string, pushes, starts int) {
	l.t.Helper()
	for _, o := range out {
		if o.Nonce != nonce || !o.Noted {
			l.t.Errorf("outcome %+v, want a noted one for %s", o, nonce)
		}
	}
	if l.pushes() != pushes || l.gh.starts != starts {
		l.t.Errorf("%d pushes and %d starts, want %d and %d", l.pushes(), l.gh.starts, pushes, starts)
	}
}

func TestSameCommitAgain(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.push(), Pushed, RunStarted)
	calls := l.calls

	second := l.request(r)
	out := l.push()
	l.want(out, Pushed, RunStarted)
	l.repeated(out, second, 1, 1)
	if out[0].Origin != r.New || out[1].Runs[0] != 1001 {
		t.Errorf("outcomes %+v", out)
	}
	if n := strings.Count(l.read(l.s.Journal+"/"+journalName), `"nonce":"`+second+`","blob":`); n != 1 {
		t.Errorf("%d lines of the second request", n)
	}
	if !strings.Contains(l.read(l.s.Journal+"/"+journalName), `"earlier":"`+r.Nonce+`"`) {
		t.Error("the journal does not name the earlier request")
	}
	// Its nonce is done like any other.
	journal := l.read(l.s.Journal + "/" + journalName)
	out = l.push()
	l.want(out, Pushed, RunStarted)
	l.repeated(out, second, 1, 1)
	l.want(l.check(), Pushed)
	if l.read(l.s.Journal+"/"+journalName) != journal {
		t.Error("a repeat wrote the journal")
	}
	other := r
	other.Nonce, other.Old, other.New = second, r.New, l.commit(r.New, map[string]string{"x": "x\n"}, "next")
	l.ask(file{modeFile, second + ".json", form(other)})
	l.refused(l.push(), Malformed, "nonce-used")

	// Later words about the commit are for the request that asked last.
	l.gh.end("success")
	if o := l.verdict(""); len(o) != 1 || o[0].Word != RunPassed || o[0].Nonce != second {
		t.Errorf("verdict %+v", o)
	}
	// What the request says of old does not count.
	r.Old = l.develop
	third := l.request(r)
	out = l.push()
	l.want(out, Pushed, RunPassed)
	l.repeated(out, third, 1, 1)
	if out[0].Old != noneID {
		t.Errorf("old is %q", out[0].Old)
	}
	st := l.do(func(p *Program) error { return p.Status("") })
	l.want(st, RunPassed, RunPassed, RunPassed)
	if st[0].Nonce != r.Nonce || st[1].Nonce != second || st[2].Nonce != third {
		t.Errorf("status %+v", st)
	}
	if l.calls != calls {
		t.Error("git tried a second push")
	}
}

// TestSameCommitAgainKnown: what is known of the run is said, whatever it is.
func TestSameCommitAgainKnown(t *testing.T) {
	t.Parallel()
	for how, want := range map[string]struct {
		word   Word
		detail string
	}{"failure": {RunFailed, "test"}, "lost": {RunBroken, "no-verdict"}} {
		l := withResults(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end(how)
		l.want(l.verdict(r.New), want.word)
		before := l.files()
		nonce := l.request(r)
		l.later(time.Minute)
		out := l.push()
		l.want(out, Pushed, want.word)
		l.repeated(out, nonce, 1, 1)
		if out[1].Detail != want.detail {
			t.Errorf("%s: detail %q", how, out[1].Detail)
		}
		l.must(l.resultsErr)
		after := l.files()
		for name := range after {
			if _, old := before[name]; old {
				continue
			}
			f := l.result(name)
			if f.Request != nonce || f.New != r.New || (f.Word != mailboxwire.WordPushed && len(f.Failed) != 1) {
				t.Errorf("%s: result %+v", how, f)
			}
		}
		l.later(time.Minute)
		l.push()
		l.must(l.resultsErr)
		if len(after) != len(before)+2 || !maps.Equal(after, l.files()) {
			t.Errorf("%s: files %q, then %q", how, after, l.files())
		}
	}
}

// TestSameDevelopAgain: a merge asked for again is no merge on its way.
func TestSameDevelopAgain(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	r := l.tested("one")
	l.gh.add(eventPush, "develop", r.New)
	l.want(l.push(), Pushed, RunStarted)
	nonce := l.request(r)
	out := l.push()
	l.want(out, Pushed, RunStarted)
	l.repeated(out, nonce, 2, 1)
	next := Request{Kind: KindFeature, Branch: "feature/two", Old: noneID, New: l.commit(r.New, map[string]string{"two": "2\n"}, "two")}
	l.collect(next.Branch, next.New)
	l.request(next)
	l.want(l.push(), Pushed, RunStarted)
}

// TestNotTheSame: when anything differs the checks decide as for any request.
func TestNotTheSame(t *testing.T) {
	t.Parallel()
	l := newLab(t)
	r := l.feature("one", map[string]string{"one.txt": "1\n"})
	l.want(l.push(), Pushed, RunStarted)

	other := l.commit(r.New, map[string]string{"x": "x\n"}, "somebody else")
	l.github(r.Branch, other)
	l.request(r)
	if o := l.refused(l.push(), OriginMoved, "branch"); o.Origin != other {
		t.Errorf("origin %q", o.Origin)
	}
	// That answer is final for its nonce, also when GitHub goes back.
	l.github(r.Branch, r.New)
	l.refused(l.push(), OriginMoved, "branch")

	l.github("feature/hand", r.New)
	hand := r
	hand.Branch = "feature/hand"
	l.collect(hand.Branch, hand.New)
	l.request(hand)
	l.refused(l.push(), OriginMoved, "branch")

	// GitHub that cannot be read says nothing, and nothing is noted.
	journal := l.read(l.s.Journal + "/" + journalName)
	nonce := l.request(r)
	l.must(os.Rename(l.far, l.far+".away"))
	l.refused(l.push(), NotRead, "branches")
	l.must(os.Rename(l.far+".away", l.far))
	if l.read(l.s.Journal+"/"+journalName) != journal {
		t.Error("the journal was written")
	}
	out := l.push()
	l.want(out, Pushed, RunStarted)
	l.repeated(out, nonce, 0, 1)

	// The branch is gone: it is made again, with its lease.
	l.gitIn(l.far, "update-ref", "-d", "refs/heads/"+r.Branch)
	l.request(r)
	out = l.push()
	l.want(out, Pushed, RunStarted)
	if out[0].Noted || l.pushes() != 1 || l.gh.starts != 2 {
		t.Errorf("outcomes %+v, %d pushes, %d starts", out, l.pushes(), l.gh.starts)
	}
}

// TestSameCommitAfterACrash: the new request finishes what the earlier start
// left open, once.
func TestSameCommitAfterACrash(t *testing.T) {
	t.Parallel()
	for step, want := range map[string]Word{"pushed-noted": RunStarted, "start-made": RunStarted, "start-noted": RunWaits} {
		l := newLab(t)
		r := l.feature("one", map[string]string{"one.txt": "1\n"})
		l.stop = step
		if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
			t.Fatal("not stopped")
		}
		l.stop = ""
		nonce := l.request(r)
		out := l.push()
		l.want(out, Pushed, want)
		if out[0].Nonce != nonce || out[1].Nonce != nonce {
			t.Errorf("%s: outcomes %+v", step, out)
		}
		starts := 1
		if step == "start-noted" {
			starts = 0
		}
		if l.pushes() != 1 || l.gh.starts != starts {
			t.Errorf("%s: %d pushes, %d starts", step, l.pushes(), l.gh.starts)
		}
	}
}
