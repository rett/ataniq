package launcher

import (
	"os"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/leadunit"
)

func init() {
	addCase("consumed", "SyncedBeforeSend", func(t *testing.T) {
		rg := newRig(t)
		var syncs []int // the number of lines of the record at each sync of it
		old := syncFile
		syncFile = func(f *os.File) error {
			if f.Name() == consumedFileName {
				syncs = append(syncs, len(rg.tree.recordLines()))
			}
			return old(f)
		}
		t.Cleanup(func() { syncFile = old })
		var atStart struct {
			kinds       []string
			syncsBefore []int
		}
		rg.units.onStart = func(spec leadunit.Spec) {
			atStart.kinds = rg.recordKinds()
			atStart.syncsBefore = append([]int(nil), syncs...)
		}
		l := rg.startLead(1, 'a')
		// At the start call the record held consumed, then send, for the name.
		if len(atStart.kinds) != 2 || atStart.kinds[0] != "consumed" || atStart.kinds[1] != "send "+l.holder {
			t.Fatalf("the record at the start call: %q", atStart.kinds)
		}
		// Header, consumed: line 2; send: line 3. Each was synced before the call.
		have := map[int]bool{}
		for _, n := range atStart.syncsBefore {
			have[n] = true
		}
		if !have[2] || !have[3] {
			t.Errorf("syncs of the record before the start call at line counts %v", atStart.syncsBefore)
		}
		// And the first of them came before the second.
		first, second := -1, -1
		for i, n := range atStart.syncsBefore {
			if n == 2 && first < 0 {
				first = i
			}
			if n == 3 && second < 0 {
				second = i
			}
		}
		if first < 0 || second < first {
			t.Errorf("syncs out of order %v", atStart.syncsBefore)
		}
	})

	addCase("consumed", "CrashAfterConsumeBeforeSend", func(t *testing.T) {
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{})
		workload := mustWorkload(t, rec)
		// The launcher died after the consumed record, before the send.
		rg.seed(func(c *consumedStore) {
			r := consumedFor(t, "p/lead", 1, hexOf('a', 32), nil, bootA)
			r.Names = []string{rec.Unit.Name, workload}
			r.TupleDigest = rec.Unit.TupleDigest
			if err := c.appendRec(r, true); err != nil {
				t.Fatal(err)
			}
		})
		if deg, why := rg.srv.Degraded(); deg {
			t.Fatalf("degraded: %s", why)
		}
		for _, n := range []string{rec.Unit.Name, workload} {
			ok, ref := rg.consumed(n)
			a := rg.mustOK(ok, ref)
			if a.Consumed == nil || *a.Consumed != (brokerwire.ConsumedBody{Consumed: true, Sent: false, Closed: brokerwire.StageNeverSent}) {
				t.Errorf("%s: %+v", n, a.Consumed)
			}
		}
		kinds := rg.recordKinds()
		if len(kinds) != 3 || kinds[1] != "never-sent "+rec.Unit.Name || kinds[2] != "never-sent "+workload {
			t.Errorf("records %q", kinds)
		}
		// The names stay consumed: the same launch is refused. The role starts
		// again with a new launch.
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeNameUsed)
		rg.startLead(2, 'b')
	})
}
