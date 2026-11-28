//go:build linux && amd64

package harness_test

import (
	"os"
	"strings"
	"testing"

	"ataniq/internal/leadsandbox/assert"
	"ataniq/internal/leadsandbox/profile"
	"ataniq/qualification/leadsandbox/internal/harnesstest"
)

// The oracles on the plans the harness really builds, for both runtimes. The
// launcher is the fake one and the folders are the test's own: no sandbox, no
// namespace and no socket is started.

// bindWordsIn counts the words that bind a source in an argument vector,
// without any code of the harness: the second count the oracle's own is held
// against.
func bindWordsIn(argv []string) int {
	n := 0
	for _, a := range argv {
		switch a {
		case "--ro-bind", "--bind", "--ro-bind-fd", "--bind-fd":
			n++
		}
	}
	return n
}

func TestG1BindCountOfTheArgumentsEqualsTheFactsOfARealRun(t *testing.T) {
	for _, rt := range profile.Runtimes() {
		t.Run(string(rt), func(t *testing.T) {
			f := harnesstest.New(t, rt)
			approved(f)
			r := execute(t, f, okProbe(assert.StatusOK, 0, 0), nil)
			mustNoErr(t, r)
			ev := r.out.Summary.BindSources
			want := bindWordsIn(r.out.Plan.Argv)
			if want == 0 || ev.ArgvBindCount == nil || *ev.ArgvBindCount != want {
				t.Fatalf("the count of the arguments is %v, the words in the argument vector are %d", ev.ArgvBindCount, want)
			}
			if len(ev.Sources) != want {
				t.Errorf("%d facts for %d binds", len(ev.Sources), want)
			}
			if ev.FactsComplete == nil || !*ev.FactsComplete || len(ev.OmittedFacts)+len(ev.UnexpectedFacts)+len(ev.MismatchedFacts) != 0 || ev.ArgvProblem != "" {
				t.Errorf("bind_sources: %+v", ev)
			}
			if st := g1Status(t, r.out, "bind-source-facts-complete"); st != assert.StatusOK {
				t.Errorf("G1 count result is %s", st)
			}
			data, err := os.ReadFile(r.out.Dir + "/summary.json")
			if err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{`"argv_bind_count"`, `"facts_complete": true`} {
				if !strings.Contains(string(data), k) {
					t.Errorf("summary.json does not hold %s", k)
				}
			}
		})
	}
}

// A plan that was built and never checked has its count and no judgement: the
// facts are not there, and the case does not say they are complete.
func TestG1BindCountOfADryRunIsGivenAndNotJudged(t *testing.T) {
	f := harnesstest.New(t, profile.Claude)
	f.Config.NoLeadHasRun = true
	r := executeWith(t, f, newFake(nil), false, nil)
	mustNoErr(t, r)
	ev := r.out.Summary.BindSources
	if ev.ArgvBindCount == nil || *ev.ArgvBindCount != bindWordsIn(r.out.Plan.Argv) || ev.FactsComplete != nil {
		t.Errorf("bind_sources: %+v", ev)
	}
	if st := g1Status(t, r.out, "bind-source-facts-complete"); st != assert.StatusNotChecked {
		t.Errorf("G1 count result is %s", st)
	}
}
