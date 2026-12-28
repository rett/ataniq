package pushrequest

import (
	"context"
	"testing"
)

func (l *lab) pushNonce(nonce string) []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error { return p.Push(context.Background(), nonce) })
}

// TestPushOfOneRequest: push with a nonce does nothing at all for a newer
// request, whatever that one is, and the same as push for its own.
func TestPushOfOneRequest(t *testing.T) {
	l := withResults(t)
	first := l.feature("one", map[string]string{"one.txt": "1\n"})
	journal := func() string { return l.read(l.s.Journal + "/" + journalName) }
	other := func(when string) {
		t.Helper()
		before, files, asked, pushes := journal(), len(l.files()), len(l.gh.asked), l.pushes()
		o := l.refused(l.pushNonce(first.Nonce), NoRequest, "other-nonce")
		if o.Nonce != first.Nonce || o.OK() || o.New != "" {
			t.Errorf("%s: outcome %+v", when, o)
		}
		l.must(l.resultsErr)
		if journal() != before || len(l.files()) != files || len(l.gh.asked) != asked || l.pushes() != pushes {
			t.Errorf("%s: something was done", when)
		}
	}
	second := l.feature("two", map[string]string{"two.txt": "2\n"})
	other("a newer request")
	l.untouched()
	l.ask(file{modeFile, otherNonce + ".json", "x"})
	other("a newer one that is not in form")
	l.ask(file{modeFile, otherNonce + ".json", `{"kind":"letter"}`})
	other("a letter")
	l.untouched()

	// A result that an earlier start could not write is not written now either.
	l.ask(file{modeFile, first.Nonce + ".json", form(first)})
	l.stop = "pushed-noted"
	if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), first.Nonce) }); !stopped {
		t.Fatal("not stopped")
	}
	l.stop = ""
	l.ask(file{modeFile, second.Nonce + ".json", form(second)})
	other("after a crash")

	// The way of the guide.
	l.want(l.verdict(first.New), NoRun)
	l.ask(file{modeFile, first.Nonce + ".json", form(first)})
	l.want(l.pushNonce(first.Nonce), Pushed, RunStarted)
	l.want(l.pushNonce(first.Nonce), Pushed)
	l.ask(file{modeFile, second.Nonce + ".json", form(second)})
	l.want(l.pushNonce(second.Nonce), Pushed, RunStarted)
	if l.pushes() != 2 || l.gh.starts != 2 {
		t.Errorf("%d pushes, %d starts", l.pushes(), l.gh.starts)
	}

	// No request at all, and one whose name shows no nonce.
	l.uncollect(RequestsBranch)
	l.refused(l.pushNonce(first.Nonce), NoRequest, "")
	l.ask(file{modeFile, "short.json", "x"})
	l.refused(l.pushNonce(first.Nonce), Malformed, "tree")
}
