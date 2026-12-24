package verify

import (
	"context"
	"os"
	"strings"
	"testing"

	"ataniq/internal/exchange/boundedexec"
)

// TestRunSaysWhetherAGateRan: NoGateRan is true only for a status other than
// 0 with no marker line on standard output.
func TestRunSaysWhetherAGateRan(t *testing.T) {
	const maxOutput = 1000 // of the runs with a fake runner
	exit := func(status int) error { return &boundedexec.ExitError{Exit: status} }
	fake := func(stdout, stderr string, err error) *fakeRunner {
		return &fakeRunner{res: boundedexec.Result{Stdout: []byte(stdout), Stderr: []byte(stderr)}, err: err}
	}
	for _, c := range []struct {
		name   string
		gate   string
		mirror func(*testing.T, mirror) // changes the mirror after the review
		runner Runner                   // nil: the real one, with the real script
		exit   int
		none   bool // NoGateRan
		passed bool
		cut    bool
	}{
		{name: "a gate that passes", gate: "true", passed: true},
		{name: "a gate that exits 3", gate: "exit 3", exit: 3},
		{name: "a gate that exits 90", gate: "exit 90", exit: ExitTipMismatch},
		{name: "a tip that moved", gate: "true", exit: ExitTipMismatch, none: true,
			mirror: func(t *testing.T, m mirror) { m.advance(t) }},
		{name: "a fetch that fails", gate: "true", exit: ExitFetchFailed, none: true,
			mirror: func(t *testing.T, m mirror) {
				if err := os.Rename(m.Path, m.Path+".away"); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "a launcher that fails", runner: fake("", "no sandbox\n", exit(1)), exit: 1, none: true},
		{name: "a launcher that writes the marker on standard error", runner: fake("", MarkerPrefix+"one\n", exit(1)), exit: 1, none: true},
		{name: "the marker inside a line", runner: fake("said "+MarkerPrefix+"one\n", "", exit(1)), exit: 1, none: true},
		{name: "a marker before the cut", runner: fake(MarkerPrefix+"one\n"+strings.Repeat("x", 2*maxOutput), "", exit(2)), exit: 2, cut: true},
		{name: "a marker after the cut", runner: fake(strings.Repeat("x", 2*maxOutput)+"\n"+MarkerPrefix+"one\n", "", exit(2)), exit: 2, cut: true},
		{name: "status 0 without a marker", runner: fake("fine\n", "", nil), passed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := newMirror(t)
			work := newWork(t)
			req := request(m, work, fakePlanner(t), ExecRunner{}, sh("one", c.gate))
			if c.runner != nil {
				req.Runner, req.Limits.MaxOutput = c.runner, maxOutput
			}
			if c.mirror != nil {
				c.mirror(t, m)
			}
			res, err := Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if res.NoGateRan != c.none || res.Exit != c.exit || res.Passed != c.passed || res.OutputCut != c.cut || res.Stopped != "" {
				t.Errorf("NoGateRan %v, exit %d, passed %v, cut %v, stopped %q; want %v, %d, %v, %v and not stopped\n%.300s",
					res.NoGateRan, res.Exit, res.Passed, res.OutputCut, res.Stopped, c.none, c.exit, c.passed, c.cut, res.Output)
			}
			requireEmpty(t, work)
		})
	}
}

// TestRunPassesTheTreeOn: the tree goes from the request into the result, and
// one that is not a full object id of the format of the tip is refused before
// anything starts.
func TestRunPassesTheTreeOn(t *testing.T) {
	m := newMirror(t)
	work := newWork(t)
	tree := git(t, m.Work, "rev-parse", "HEAD^{tree}")
	for _, want := range []string{"", tree} {
		req := request(m, work, fakePlanner(t), &fakeRunner{}, sh("one", "true"))
		req.Tree = want
		if res, err := Run(context.Background(), req); err != nil || res.Tree != want {
			t.Errorf("tree %q: result has %q, %v", want, res.Tree, err)
		}
	}
	for name, bad := range map[string]string{
		"short": tree[:12], "capitals": strings.ToUpper(strings.Repeat("ab", 20)), "a name": "HEAD^{tree}",
		"the other format": strings.Repeat("a", 64),
	} {
		runner, planner := &fakeRunner{}, fakePlanner(t)
		req := request(m, work, planner, runner, sh("one", "true"))
		req.Tree = bad
		res, err := Run(context.Background(), req)
		if err == nil || !strings.Contains(err.Error(), "tree") || !res.Started.IsZero() || runner.count() != 0 {
			t.Errorf("%s: %v, result %+v, %d runs", name, err, res, runner.count())
		}
		requireEmpty(t, work)
	}
}
