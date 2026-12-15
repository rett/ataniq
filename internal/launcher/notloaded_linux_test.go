package launcher

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadunit"
)

func init() {
	// A start the manager accepted whose unit is not loaded may have run and
	// been collected, or failed a condition or a dependency: it is start-lost,
	// never OK. The go-file is removed first and no observation is written;
	// the daemon inspects and fences.
	addCase("bound", "AcceptedNotLoadedIsStartLost", func(t *testing.T) {
		notLoaded := func(st *leadunit.State) { st.Loaded = false }

		// The holder, over the wire.
		rg := newRig(t)
		rg.units.tweakStart = notLoaded
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		holder := rec.Unit.Name
		ok, ref := rg.startHolder(line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		if rg.starts() != 1 {
			t.Fatalf("%d starts", rg.starts())
		}
		kinds := rg.recordKinds()
		if !contains(kinds, "result "+holder+" "+outcomeOK) || contains(kinds, "observed "+holder) {
			t.Errorf("records %q", kinds)
		}
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		if n := rg.srv.store.st.names[holder]; n == nil || !n.sent || n.closed != "" {
			t.Errorf("holder %+v, want consumed, sent and open", n)
		}
		if rg.srv.slaves[holder] == nil {
			t.Error("the slave of a start that was sent is not held")
		}
		// Once the unit is gone, a fence closes the name and the role starts
		// again.
		rg.units.tweakStart = nil
		rg.fake.Crash(holder)
		rg.mustOK(rg.fence(line, holder))
		if n := rg.srv.store.st.names[holder]; n == nil || n.closed == "" {
			t.Errorf("holder %+v, want closed", n)
		}
		rg.startLead(2, 'b')
		if rg.starts() != 2 {
			t.Errorf("%d starts after the second launch", rg.starts())
		}

		// The workload, over the wire.
		rg = newRig(t)
		l := rg.startLead(1, 'a')
		rg.units.tweakStart = notLoaded
		ok, ref = rg.startWorkload(l.line)
		rg.mustRefuse(ok, ref, brokerwire.CodeStartLost)
		if rg.starts() != 2 {
			t.Fatalf("%d starts", rg.starts())
		}
		if g := rg.goFiles(); len(g) != 0 {
			t.Errorf("go-files %v", g)
		}
		if kinds := rg.recordKinds(); contains(kinds, "observed "+l.workload) {
			t.Errorf("records %q", kinds)
		}

		// Through the daemon's client.
		rg = newRig(t)
		rg.units.tweakStart = notLoaded
		line, rec = testRecord(t, recOpts{act: rg.actSpec})
		cl, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
		if err != nil {
			t.Fatal(err)
		}
		st, err := cl.Start(context.Background(), leadunit.Spec{Unit: rec.Unit.Name})
		if !errors.Is(err, leadunit.ErrReplyLost) || errors.Is(err, leadunit.ErrUnbound) {
			t.Fatalf("client: %v", err)
		}
		if !reflect.DeepEqual(st, leadunit.State{}) {
			t.Errorf("client: state %+v, want the zero State", st)
		}
		var r *client.Refusal
		if !errors.As(err, &r) || r.Code != brokerwire.CodeStartLost {
			t.Errorf("client: %v is not the refusal start-lost", err)
		}
		if rg.starts() != 1 {
			t.Errorf("%d starts", rg.starts())
		}
	})
}
