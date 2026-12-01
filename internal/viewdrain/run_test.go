package viewdrain

import (
	"context"
	"errors"
	"testing"
)

func TestCF01(t *testing.T) {
	t.Run("HungHolder", func(t *testing.T) {
		rev := revA(1, "inc-1", "inc-2")
		release := make(chan struct{})
		defer close(release)
		sink := &recSink{}
		l := emptyLog(t)
		d := drainFn(func(ctx context.Context, rev Revocation, tg Target) (Receipt, error) {
			if tg.Incarnation == "inc-2" {
				<-ctx.Done() // a holder that never answers
				return Receipt{}, ctx.Err()
			}
			return receiptFor(rev, tg), nil
		})
		st, err := l.Begin(t.Context(), sink, rev, stopper(nil, nil), d)
		if err != nil {
			t.Fatal(err)
		}
		if st.Complete || !st.LocalStopped {
			t.Fatalf("status %v", st)
		}
		if m := st.Missing(); len(m) != 1 || m[0].Incarnation != "inc-2" {
			t.Fatalf("missing %v", m)
		}
		if !kindsEqual(sink.kinds(), KindBegun, KindLocalStopped, KindReceipt) {
			t.Fatalf("records %v", sink.kinds())
		}
		if p := l.Pending(); len(p) != 1 || p[0].ID != idA {
			t.Fatalf("pending %v", p)
		}
		// A late receipt for an older revision is ignored.
		old := drainFn(func(_ context.Context, rev Revocation, tg Target) (Receipt, error) {
			r := receiptFor(rev, tg)
			r.Revision = rev.Revision - 1
			if rev.Revision == 1 {
				r.Revision = 7
			}
			return r, nil
		})
		sts, err := l.Redo(t.Context(), sink, stopper(nil, nil), old)
		if err != nil || len(sts) != 1 || sts[0].Complete || len(sts[0].Missing()) != 1 {
			t.Fatalf("redo with a wrong revision: %v %v", sts, err)
		}
		// A drainer that errs is pending in the same way.
		gone := drainFn(func(context.Context, Revocation, Target) (Receipt, error) {
			return Receipt{}, errors.New("no such socket")
		})
		sts, err = l.Redo(t.Context(), sink, stopper(nil, nil), gone)
		if err != nil || len(sts) != 1 || sts[0].Complete {
			t.Fatalf("redo with a missing holder: %v %v", sts, err)
		}
		if !kindsEqual(sink.kinds(), KindBegun, KindLocalStopped, KindReceipt) {
			t.Fatalf("records after the failed redos %v", sink.kinds())
		}
		// Redo with an answering drainer records the receipt and complete.
		sts, err = l.Redo(t.Context(), sink, stopper(nil, nil), answering(nil))
		if err != nil || len(sts) != 1 || !sts[0].Complete || len(sts[0].Missing()) != 0 {
			t.Fatalf("redo that answers: %v %v", sts, err)
		}
		if !kindsEqual(sink.kinds(), KindBegun, KindLocalStopped, KindReceipt, KindReceipt, KindComplete) {
			t.Fatalf("records %v", sink.kinds())
		}
		if len(l.Pending()) != 0 {
			t.Fatal("still pending")
		}
	})

	t.Run("CrashBeforeFence", func(t *testing.T) {
		rev := revA(1, "inc-1", "inc-2")
		tr := &trace{}
		sink := &recSink{tr: tr, failAt: 2}
		l := emptyLog(t)
		_, err := l.Begin(t.Context(), sink, rev, stopper(tr, nil), answering(tr))
		// The sink made begun durable and failed at its second append, the
		// local-stopped record. The stop had run, but no drain is sent after
		// the failed append: the run ends there.
		if !errors.Is(err, errSink) {
			t.Fatalf("Begin returned %v", err)
		}
		if tr.count("drain:") != 0 || tr.count("stop") != 1 {
			t.Fatalf("the sink failed after begun, yet the run went on: %v", tr.list())
		}
		durable := sink.records()
		if len(durable) != 1 || durable[0].Kind != KindBegun {
			t.Fatalf("durable records %v", durable)
		}
		// A crash: the process replays what was durable.
		l2 := replay(t, durable)
		if l2.ReadyToListen() {
			t.Fatal("ready to listen before the fence was sent again")
		}
		if !l2.Revoked("device-a") || l2.Revoked("device-b") {
			t.Fatal("tombstone wrong after replay")
		}
		if p := l2.Pending(); len(p) != 1 || p[0].LocalStopped || len(p[0].Missing()) != 2 {
			t.Fatalf("pending %v", p)
		}
		tr2 := &trace{}
		sink2 := &recSink{tr: tr2}
		sts, err := l2.Redo(t.Context(), sink2, stopper(tr2, nil), answering(tr2))
		if err != nil || len(sts) != 1 || !sts[0].Complete {
			t.Fatalf("redo: %v %v", sts, err)
		}
		if tr2.count("stop") != 1 || tr2.count("drain:") != 2 {
			t.Fatalf("redo sent %v", tr2.list())
		}
		if !kindsEqual(sink2.kinds(), KindLocalStopped, KindReceipt, KindReceipt, KindComplete) {
			t.Fatalf("redo wrote %v", sink2.kinds())
		}
		if !l2.ReadyToListen() {
			t.Fatal("not ready to listen after redo")
		}
	})

	t.Run("CrashBeforeFenceFirstAppend", func(t *testing.T) {
		// The sink failing at the begun record itself sends nothing either.
		tr := &trace{}
		sink := &recSink{tr: tr, failAt: 1}
		_, err := emptyLog(t).Begin(t.Context(), sink, revA(1, "inc-1"), stopper(tr, nil), answering(tr))
		if !errors.Is(err, errSink) || len(tr.list()) != 0 {
			t.Fatalf("err %v trace %v", err, tr.list())
		}
	})

	t.Run("OtherDeviceSurvives", func(t *testing.T) {
		a := Revocation{ID: idA, Revision: 1, Subject: "device-a", Targets: []Target{{Incarnation: "inc-1", DeskConns: []string{hashA1}}}}
		b := Revocation{ID: idB, Revision: 2, Subject: "device-b", Targets: []Target{{Incarnation: "inc-1", DeskConns: []string{hashB1}}}}
		l := emptyLog(t)
		sink := &recSink{}
		seen := make(map[string][]string)
		d := drainFn(func(_ context.Context, rev Revocation, tg Target) (Receipt, error) {
			seen[rev.ID] = append(seen[rev.ID], tg.DeskConns...)
			return receiptFor(rev, tg), nil
		})
		if st, err := l.Begin(t.Context(), sink, a, stopper(nil, nil), d); err != nil || !st.Complete {
			t.Fatalf("A: %v %v", st, err)
		}
		for _, h := range seen[idA] {
			if h == hashB1 {
				t.Fatal("a drain for A named B's connection")
			}
		}
		if l.Revoked("device-b") {
			t.Fatal("B revoked by A's revocation")
		}
		if st, err := l.Begin(t.Context(), sink, b, stopper(nil, nil), d); err != nil || !st.Complete || st.ID != idB || st.Revision != 2 {
			t.Fatalf("B: %v %v", st, err)
		}
		if len(seen[idB]) != 1 || seen[idB][0] != hashB1 || !l.Revoked("device-b") {
			t.Fatalf("B's drains %v", seen)
		}
		var receipts []Receipt
		for _, r := range sink.records() {
			if r.Kind == KindReceipt {
				receipts = append(receipts, *r.Receipt)
			}
		}
		if len(receipts) != 2 || receipts[0].RevokeID != idA || receipts[1].RevokeID != idB || receipts[1].Revision != 2 {
			t.Fatalf("receipts %v", receipts)
		}
	})
}
