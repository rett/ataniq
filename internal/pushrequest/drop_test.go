package pushrequest

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
)

// The branch of a merged feature goes away on GitHub.

// merged is a bench whose settings want the deletion, with a tested feature, a
// request for its merge, and the run that the push to develop will start.
func merged(t *testing.T) (*lab, Request) {
	t.Helper()
	l := newLab(t)
	l.s.DeleteMerged = true
	r := l.tested("one")
	l.gh.add(eventPush, "develop", r.New)
	return l, r
}

// pushAt makes a push that calls f at the step.
func (l *lab) pushAt(step string, f func()) []Outcome {
	l.t.Helper()
	return l.do(func(p *Program) error {
		before := p.step
		p.step = func(name string) {
			before(name)
			if name == step {
				f()
			}
		}
		return p.Push(context.Background(), "")
	})
}

// kept wants that the push of the merge counts, that the branch stays for the
// reason, and that GitHub's branch stands at the commit.
func (l *lab) kept(out []Outcome, r Request, detail, at string) {
	l.t.Helper()
	l.want(out, Pushed, BranchKept, RunStarted)
	if o := out[1]; o.Detail != detail || o.Branch != r.Feature || o.New != r.Head || !o.OK() {
		l.t.Errorf("outcome %+v, want the detail %s", o, detail)
	}
	if l.farHead(r.Feature) != at {
		l.t.Errorf("the branch stands at %q, want %q", l.farHead(r.Feature), at)
	}
}

func TestMergedBranchGoes(t *testing.T) {
	t.Parallel()
	l, r := merged(t)
	l.gitIn(l.src, "push", "--quiet", l.far, r.Head+":refs/heads/feature/one-more", r.Head+":refs/tags/one")
	l.must(os.WriteFile(l.moves, nil, 0o600))
	out := l.push()
	l.want(out, Pushed, BranchDeleted, RunStarted)
	if o := out[1]; o.Nonce != r.Nonce || o.Branch != r.Feature || o.New != r.Head || o.Origin != noneID || o.Detail != "" || o.Noted {
		t.Errorf("outcome %+v", o)
	}
	refs := l.gitIn(l.far, "for-each-ref", "--format=%(refname)")
	if refs != "refs/heads/develop\nrefs/heads/feature/one-more\nrefs/tags/one" || l.farHead("develop") != r.New {
		t.Errorf("GitHub holds %q", refs)
	}
	zero := strings.Repeat("0", 40)
	if want := l.develop + " " + r.New + " refs/heads/develop\n" + r.Head + " " + zero + " refs/heads/feature/one\n"; l.read(l.moves) != want {
		t.Errorf("GitHub moved\n%swant\n%s", l.read(l.moves), want)
	}

	// It is done once. A new branch of the name is another one.
	l.github(r.Feature, r.Head)
	calls := l.calls
	out = l.push()
	l.want(out, Pushed, BranchDeleted)
	if !out[1].Noted || l.farHead(r.Feature) != r.Head || l.calls != calls {
		t.Errorf("the repeat did something: %+v", out)
	}
	st := l.do(func(p *Program) error { return p.Status(r.New) })
	l.want(st, Pushed, BranchDeleted)
	if !st[1].Noted {
		t.Errorf("status %+v", st)
	}
	l.gh.end("success")
	l.want(l.verdict(""), RunPassed)

	// The same merge under a new nonce gives the same words for that nonce.
	nonce := l.request(r)
	out = l.push()
	l.want(out, Pushed, BranchDeleted, RunPassed)
	l.repeated(out, nonce, 0, 1)
}

// TestMergedBranchStays has one case for each thing that must hold.
func TestMergedBranchStays(t *testing.T) {
	t.Parallel()
	t.Run("the settings do not want it", func(t *testing.T) {
		l, r := merged(t)
		l.s.DeleteMerged = false
		l.want(l.push(), Pushed, RunStarted)
		l.want(l.push(), Pushed)
		l.want(l.do(func(p *Program) error { return p.Status(r.New) }), Pushed)
		if l.farHead(r.Feature) != r.Head {
			t.Error("the branch is gone")
		}
	})
	t.Run("somebody pushed to it", func(t *testing.T) {
		l, r := merged(t)
		other := l.commit(r.Head, map[string]string{"x": "x\n"}, "somebody else")
		l.github(r.Feature, other)
		out := l.push()
		l.kept(out, r, "other-commit", other)
		if out[1].Origin != other {
			t.Errorf("origin %q", out[1].Origin)
		}
		// Nothing changed, so nothing new is noted.
		journal := l.read(l.s.Journal + "/" + journalName)
		l.want(l.push(), Pushed, BranchKept)
		if l.read(l.s.Journal+"/"+journalName) != journal {
			t.Error("the repeat wrote the journal")
		}
	})
	t.Run("this program pushed more to it", func(t *testing.T) {
		l, r := merged(t)
		next := Request{Kind: KindFeature, Branch: r.Feature, Old: r.Head, New: l.commit(r.Head, map[string]string{"x": "x\n"}, "more")}
		l.collect(next.Branch, next.New)
		l.request(next)
		l.want(l.push(), Pushed, RunStarted)
		// GitHub stands at head again, but the journal knows better.
		l.github(r.Feature, r.Head)
		l.request(r)
		l.kept(l.push(), r, "later-push", r.Head)
	})
	t.Run("a request for it waits", func(t *testing.T) {
		l, r := merged(t)
		next := Request{Kind: KindFeature, Branch: r.Feature, Old: r.Head,
			New: l.commit(r.Head, map[string]string{".github/workflows/ci.yml": "other\n"}, "for the owner")}
		l.collect(next.Branch, next.New)
		l.request(next)
		l.refused(l.push(), OwnerFirst, "content")
		l.request(r)
		l.kept(l.push(), r, "request-open", r.Head)
	})
	t.Run("a push to it is not clear", func(t *testing.T) {
		l, r := merged(t)
		next := Request{Kind: KindFeature, Branch: r.Feature, Old: r.Head, New: l.commit(r.Head, map[string]string{"x": "x\n"}, "more")}
		l.collect(next.Branch, next.New)
		l.request(next)
		l.write("far.git/hooks/pre-receive", "#!/bin/sh\nexit 1\n", 0o755)
		l.refused(l.push(), Unclear, "not-there")
		l.must(os.Remove(l.far + "/hooks/pre-receive"))
		l.request(r)
		l.kept(l.push(), r, "request-open", r.Head)
	})
	t.Run("develop went back", func(t *testing.T) {
		l, r := merged(t)
		l.kept(l.pushAt("pushed-noted", func() { l.github("develop", l.develop) }), r, "not-in-develop", r.Head)
	})
	t.Run("develop is gone", func(t *testing.T) {
		l, r := merged(t)
		l.kept(l.pushAt("pushed-noted", func() { l.gitIn(l.far, "update-ref", "-d", "refs/heads/develop") }), r, "not-in-develop", r.Head)
	})
	t.Run("the lease does not hold", func(t *testing.T) {
		l, r := merged(t)
		other := l.commit(r.Head, map[string]string{"x": "x\n"}, "somebody else")
		l.kept(l.pushAt("delete-noted", func() { l.github(r.Feature, other) }), r, "other-commit", other)
	})
	t.Run("GitHub refuses", func(t *testing.T) {
		l, r := merged(t)
		l.gitIn(l.far, "config", "receive.denyDeletes", "true")
		l.kept(l.push(), r, "not-made", r.Head)
		l.gitIn(l.far, "config", "receive.denyDeletes", "false")
		l.want(l.verdict(r.New), RunWaits)
		out := l.push()
		l.want(out, Pushed, BranchDeleted)
		if out[1].Noted || l.farHead(r.Feature) != "" {
			t.Errorf("outcome %+v", out[1])
		}
	})
}

// TestMergedBranchGoesToo: what must not keep the branch.
func TestMergedBranchGoesToo(t *testing.T) {
	t.Parallel()
	t.Run("develop went on", func(t *testing.T) {
		l, r := merged(t)
		on := l.commit(r.New, map[string]string{"on": "on\n"}, "went on")
		l.want(l.pushAt("pushed-noted", func() { l.github("develop", on) }), Pushed, BranchDeleted, RunStarted)
		if l.farHead(r.Feature) != "" || l.farHead("develop") != on {
			t.Error("the branch is there, or develop moved")
		}
	})
	t.Run("it was gone before", func(t *testing.T) {
		l, r := merged(t)
		l.gitIn(l.far, "update-ref", "-d", "refs/heads/"+r.Feature)
		out := l.push()
		l.want(out, Pushed, BranchDeleted, RunStarted)
		if out[1].Detail != "already-gone" || strings.Contains(l.read(l.s.Journal+"/"+journalName), evDrop) {
			t.Errorf("outcome %+v", out[1])
		}
	})
	t.Run("an old request was overtaken", func(t *testing.T) {
		l := newLab(t)
		l.s.DeleteMerged = true
		first := l.feature("one", map[string]string{".github/workflows/ci.yml": "other\n"})
		l.refused(l.push(), OwnerFirst, "content")
		f := Request{Kind: KindFeature, Branch: first.Branch, Old: noneID, New: l.commit(first.New, map[string]string{".github/workflows/ci.yml": "strong\n"}, "as it was")}
		l.collect(f.Branch, f.New)
		l.request(f)
		l.want(l.push(), Pushed, RunStarted)
		l.gh.end("success")
		r := Request{Kind: KindDevelop, Branch: "develop", Old: l.develop, Head: f.New, Feature: f.Branch, New: l.merge(l.develop, f.New)}
		l.collect(DevelopNextBranch, r.New)
		l.record(r, 0)
		l.request(r)
		l.gh.add(eventPush, "develop", r.New)
		l.want(l.push(), Pushed, BranchDeleted, RunStarted)
	})
}

// TestMergedBranchNotRead: GitHub is away before the deletion, or after it.
func TestMergedBranchNotRead(t *testing.T) {
	t.Parallel()
	away := func(l *lab) func() { return func() { l.must(os.Rename(l.far, l.far+".away")) } }
	back := func(l *lab) { l.must(os.Rename(l.far+".away", l.far)) }

	l, r := merged(t)
	out := l.pushAt("pushed-noted", away(l))
	back(l)
	l.kept(out, r, "not-read", r.Head)
	if strings.Contains(l.read(l.s.Journal+"/"+journalName), evKept) {
		t.Error("not-read is noted")
	}
	l.want(l.push(), Pushed, BranchDeleted)

	l, r = merged(t)
	out = l.pushAt("delete-made", away(l))
	l.want(l.do(func(p *Program) error { return p.Status(r.New) }), Pushed, BranchKept)
	l.refused(l.verdictOfBranch(), BranchKept, "unclear")
	back(l)
	l.kept(out, r, "unclear", "")
	out = l.verdict("")
	l.want(out, BranchDeleted, RunWaits)
	if out[0].Nonce != r.Nonce || out[0].Detail != "" {
		t.Errorf("outcome %+v", out[0])
	}
	l.want(l.verdict(""), RunWaits)
}

// verdictOfBranch is verdict without what it says of the runs.
func (l *lab) verdictOfBranch() []Outcome {
	l.t.Helper()
	return slices.DeleteFunc(l.verdict(""), func(o Outcome) bool { return o.Word != BranchDeleted && o.Word != BranchKept })
}

// TestMergedBranchCrash ends the program at every step from recording the
// feature verdict through the merge and deletion. The next push finishes what
// is left, once, and so does verdict for a deletion that was announced.
func TestMergedBranchCrash(t *testing.T) {
	t.Parallel()
	probe, _ := merged(t)
	probe.steps = nil
	probe.want(probe.push(), Pushed, BranchDeleted, RunStarted)
	want := []string{"verdict-noted", "push-noted", "push-made", "push-read", "pushed-noted", "delete-noted", "delete-made", "delete-read", "delete-told", "runs-noted", "run-seen"}
	if !slices.Equal(probe.steps, want) {
		t.Fatalf("steps %q, want %q", probe.steps, want)
	}
	for _, step := range want {
		t.Run(step, func(t *testing.T) {
			for _, verdict := range []bool{false, true} {
				l, r := merged(t)
				l.stop = step
				if _, _, stopped := l.run(func(p *Program) error { return p.Push(context.Background(), "") }); !stopped {
					t.Fatal("the program was not stopped")
				}
				l.stop = ""
				if verdict {
					before := l.farHead(r.Feature)
					out := l.verdictOfBranch()
					if l.farHead(r.Feature) != before {
						t.Fatal("verdict deleted the branch")
					}
					switch step {
					case "delete-noted":
						l.refused(out, BranchKept, "not-made")
					case "delete-made", "delete-read":
						l.want(out, BranchDeleted)
					default:
						l.want(out)
					}
				}
				out := l.push()
				if len(out) < 2 || out[0].Word != Pushed || out[1].Word != BranchDeleted || out[1].Detail != "" {
					t.Fatalf("outcomes %+v", out)
				}
				if l.pushes() != 3 || l.farHead(r.Feature) != "" || l.farHead("develop") != r.New {
					t.Errorf("GitHub moved %d times", l.pushes())
				}
			}
		})
	}
}
