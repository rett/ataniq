package leaddaemon

import (
	"strings"
	"testing"
)

func init() {
	cgCase("StartCardHeadDiffersFromBind", func(t *testing.T) {
		f := newStartFixture(t)
		// The planner consistently reports generation 2, including on the
		// re-read of the signed card. The registry still binds generation 1.
		planner := &f.x.desk.h.(*deskOperations).starts.planner
		plan := planner.plan
		planner.plan = func(project, role string) (StartPlan, error) {
			p, err := plan(project, role)
			p.Start.Head.Generation = "2"
			return p, err
		}
		card := f.card()
		f.approve(card)

		r := f.start(card, "different-generation")
		if n := len(f.home.calls); n != 0 {
			t.Fatalf("home received a bind for a different generation (calls = %d)", n)
		}
		if !r.OK || !strings.Contains(string(r.Result), `"result":"not-done"`) || !strings.Contains(string(r.Result), `"reason":"launch-changed"`) {
			t.Fatalf("start receipt = %s, error = %+v", r.Result, r.Error)
		}
		launches, err := f.m.reg.BoundLaunches()
		if err != nil || len(launches) != 0 {
			t.Fatalf("bound launches = %+v, error = %v", launches, err)
		}
	})
}
