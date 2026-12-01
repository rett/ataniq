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
		// At the start call the record held the activation epoch, then consumed,
		// then send, for the name.
		if len(atStart.kinds) != 3 || atStart.kinds[0] != "activation 1" || atStart.kinds[1] != "consumed" || atStart.kinds[2] != "send "+l.holder {
			t.Fatalf("the record at the start call: %q", atStart.kinds)
		}
		// Header, activation: line 2; consumed: line 3; send: line 4. Each was synced
		// before the call.
		have := map[int]bool{}
		for _, n := range atStart.syncsBefore {
			have[n] = true
		}
		if !have[2] || !have[3] || !have[4] {
			t.Errorf("syncs of the record before the start call at line counts %v", atStart.syncsBefore)
		}
		// And each came before the next.
		at := map[int]int{}
		for i, n := range atStart.syncsBefore {
			if _, ok := at[n]; !ok {
				at[n] = i
			}
		}
		if at[3] < at[2] || at[4] < at[3] {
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
