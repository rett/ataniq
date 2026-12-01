package viewdrain

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestViewDrain(t *testing.T) {
	t.Run("ReplayRefusesDisorder", func(t *testing.T) {
		rv := revA(1, "inc-1")
		begunA := Record{Kind: KindBegun, Revocation: &rv}
		rv2 := Revocation{ID: idB, Revision: 2, Subject: "device-b", Targets: []Target{{Incarnation: "inc-1", DeskConns: []string{hashB1}}}}
		begunB := Record{Kind: KindBegun, Revocation: &rv2}
		stopped := Record{Kind: KindLocalStopped, RevokeID: idA, Revision: 1}
		rcpt := Record{Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1"}}
		complete := Record{Kind: KindComplete, RevokeID: idA, Revision: 1}
		reuse := revA(2, "inc-1")
		low := Revocation{ID: idC, Revision: 1, Subject: "device-c", Targets: rv.Targets}
		same := Revocation{ID: idC, Revision: 2, Subject: "device-c", Targets: rv.Targets}
		for name, recs := range map[string][]Record{
			"begun reuses an ID":             {begunA, {Kind: KindBegun, Revocation: &reuse}},
			"begun does not raise":           {begunB, {Kind: KindBegun, Revocation: &low}},
			"begun at an equal revision":     {begunB, {Kind: KindBegun, Revocation: &same}},
			"local-stopped of an unknown ID": {stopped},
			"local-stopped of a revision":    {begunA, {Kind: KindLocalStopped, RevokeID: idA, Revision: 2}},
			"receipt of an unknown ID":       {rcpt},
			"receipt of a revision":          {begunA, {Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 3, Incarnation: "inc-1"}}},
			"receipt of a non-target":        {begunA, {Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-9"}}},
			"complete of an unknown ID":      {complete},
			"complete before everything":     {begunA, complete},
			"complete before the receipt":    {begunA, stopped, complete},
			"complete before the stop":       {begunA, rcpt, complete},
			"stopped after complete":         {begunA, stopped, rcpt, complete, stopped},
			"receipt after complete":         {begunA, stopped, rcpt, complete, rcpt},
			"second complete":                {begunA, stopped, rcpt, complete, complete},
			"invalid record":                 {{Kind: "other"}},
			"begun without revocation":       {{Kind: KindBegun}},
		} {
			if _, err := Replay(recs, Options{}); !errors.Is(err, ErrCorrupt) {
				t.Errorf("%s: err %v, want ErrCorrupt", name, err)
			}
		}
		if _, err := Replay([]Record{begunA, stopped, rcpt, complete, begunB}, Options{}); err != nil {
			t.Fatalf("a later revocation after a complete one: %v", err)
		}
		if _, err := Replay(nil, Options{DrainTimeout: -1}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("negative timeout: %v", err)
		}
	})

	t.Run("RepeatedReceiptTolerated", func(t *testing.T) {
		rv := revA(1, "inc-1")
		begun := Record{Kind: KindBegun, Revocation: &rv}
		stopped := Record{Kind: KindLocalStopped, RevokeID: idA, Revision: 1}
		rcpt := Record{Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1"}}
		once := replay(t, []Record{begun, stopped, rcpt})
		twice := replay(t, []Record{begun, stopped, stopped, rcpt, rcpt})
		a, b := once.Pending(), twice.Pending()
		if len(a) != 1 || len(b) != 1 || a[0].String() != b[0].String() || len(a[0].Missing()) != 0 {
			t.Fatalf("pending %v %v", a, b)
		}
		a = replay(t, []Record{begun, stopped}).Pending()
		b = replay(t, []Record{begun, stopped, stopped}).Pending()
		if len(a) != 1 || len(b) != 1 || a[0].String() != b[0].String() || len(a[0].Missing()) != 1 {
			t.Fatalf("pending %v %v", a, b)
		}
	})

	t.Run("ValidateRefusesBadValues", func(t *testing.T) {
		good := revA(1, "inc-1")
		with := func(f func(*Revocation)) Revocation {
			r := cloneRevocation(good)
			f(&r)
			return r
		}
		many := func(n int) []string {
			var out []string
			for i := 0; i < n; i++ {
				out = append(out, fmt.Sprintf("%064x", i+1))
			}
			return out
		}
		var targets []Target
		for i := 0; i <= MaxTargets; i++ {
			targets = append(targets, Target{Incarnation: "inc-" + strconv.Itoa(i), DeskConns: []string{hashA1}})
		}
		for name, r := range map[string]Revocation{
			"31 hex ID":          with(func(r *Revocation) { r.ID = idA[:31] }),
			"33 hex ID":          with(func(r *Revocation) { r.ID = idA + "1" }),
			"upper-case ID":      with(func(r *Revocation) { r.ID = strings.ToUpper(strings.Repeat("ab", 16)) }),
			"non-hex ID":         with(func(r *Revocation) { r.ID = strings.Repeat("g", 32) }),
			"all-zero ID":        with(func(r *Revocation) { r.ID = strings.Repeat("0", 32) }),
			"zero revision":      with(func(r *Revocation) { r.Revision = 0 }),
			"empty subject":      with(func(r *Revocation) { r.Subject = "" }),
			"long subject":       with(func(r *Revocation) { r.Subject = strings.Repeat("a", 257) }),
			"subject with space": with(func(r *Revocation) { r.Subject = "a b" }),
			"subject with quote": with(func(r *Revocation) { r.Subject = `a"b` }),
			"subject with slash": with(func(r *Revocation) { r.Subject = `a\b` }),
			"subject non-ASCII":  with(func(r *Revocation) { r.Subject = "café" }),
			"subject control":    with(func(r *Revocation) { r.Subject = "a\nb" }),
			"no targets":         with(func(r *Revocation) { r.Targets = nil }),
			"65 targets":         with(func(r *Revocation) { r.Targets = targets }),
			"duplicate incarnation": with(func(r *Revocation) {
				r.Targets = append(r.Targets, Target{Incarnation: "inc-1", DeskConns: []string{hashB1}})
			}),
			"empty incarnation": with(func(r *Revocation) { r.Targets[0].Incarnation = "" }),
			"bad incarnation":   with(func(r *Revocation) { r.Targets[0].Incarnation = "a b" }),
			"no desk conns":     with(func(r *Revocation) { r.Targets[0].DeskConns = nil }),
			"17 desk conns":     with(func(r *Revocation) { r.Targets[0].DeskConns = many(17) }),
			"duplicate conn":    with(func(r *Revocation) { r.Targets[0].DeskConns = []string{hashA1, hashA1} }),
			"63 hex conn":       with(func(r *Revocation) { r.Targets[0].DeskConns = []string{hashA1[:63]} }),
			"65 hex conn":       with(func(r *Revocation) { r.Targets[0].DeskConns = []string{hashA1 + "a"} }),
			"upper-case conn":   with(func(r *Revocation) { r.Targets[0].DeskConns = []string{strings.ToUpper(hashA1)} }),
			"all-zero conn":     with(func(r *Revocation) { r.Targets[0].DeskConns = []string{strings.Repeat("0", 64)} }),
			"subject is a conn": with(func(r *Revocation) { r.Subject = hashA1 }),
		} {
			if err := r.Validate(); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := good.Validate(); err != nil {
			t.Fatal(err)
		}
		if err := with(func(r *Revocation) { r.Targets[0].DeskConns = many(16) }).Validate(); err != nil {
			t.Fatalf("16 desk conns: %v", err)
		}
		if err := with(func(r *Revocation) { r.Subject = strings.Repeat("a", 256) }).Validate(); err != nil {
			t.Fatalf("256-byte subject: %v", err)
		}
		okRcpt := Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1", Viewers: 255, Tickets: 0}
		if err := okRcpt.Validate(); err != nil {
			t.Fatal(err)
		}
		for name, f := range map[string]func(*Receipt){
			"receipt ID":          func(r *Receipt) { r.RevokeID = "x" },
			"receipt revision":    func(r *Receipt) { r.Revision = 0 },
			"receipt incarnation": func(r *Receipt) { r.Incarnation = "" },
			"receipt viewers -1":  func(r *Receipt) { r.Viewers = -1 },
			"receipt viewers 256": func(r *Receipt) { r.Viewers = 256 },
			"receipt tickets -1":  func(r *Receipt) { r.Tickets = -1 },
			"receipt tickets 256": func(r *Receipt) { r.Tickets = 256 },
		} {
			r := okRcpt
			f(&r)
			if err := r.Validate(); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
		rv, rc := good, okRcpt
		for name, r := range map[string]Record{
			"begun with an ID":          {Kind: KindBegun, Revocation: &rv, RevokeID: idA},
			"begun with a receipt":      {Kind: KindBegun, Revocation: &rv, Receipt: &rc},
			"begun without":             {Kind: KindBegun},
			"stopped with a revocation": {Kind: KindLocalStopped, RevokeID: idA, Revision: 1, Revocation: &rv},
			"stopped without ID":        {Kind: KindLocalStopped, Revision: 1},
			"stopped without revision":  {Kind: KindLocalStopped, RevokeID: idA},
			"complete with a receipt":   {Kind: KindComplete, RevokeID: idA, Revision: 1, Receipt: &rc},
			"receipt without":           {Kind: KindReceipt},
			"receipt with an ID":        {Kind: KindReceipt, Receipt: &rc, RevokeID: idA},
			"receipt with a revision":   {Kind: KindReceipt, Receipt: &rc, Revision: 1},
			"unknown kind":              {Kind: "done"},
			"no kind":                   {},
		} {
			if err := r.Validate(); !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: %v", name, err)
			}
		}
	})

	t.Run("StringRedactsDeskConns", func(t *testing.T) {
		rv := revA(3, "inc-1")
		rc := receiptFor(rv, rv.Targets[0])
		st := Status{ID: idA, missing: rv.Targets}
		for _, v := range []any{rv, &rv, rv.Targets[0], rv.Targets, Record{Kind: KindBegun, Revocation: &rv}, &Record{Kind: KindBegun, Revocation: &rv},
			[]Record{{Kind: KindBegun, Revocation: &rv}}, rc, st, []Status{st}} {
			for _, f := range []string{"%v", "%+v", "%#v", "%s"} {
				out := fmt.Sprintf(f, v)
				for _, h := range []string{hashA1, hashA2, hashA1[:16], hashA2[:16]} {
					if strings.Contains(out, h) {
						t.Errorf("%s of %T prints a desk connection hash: %s", f, v, out)
					}
				}
			}
		}
		if out := fmt.Sprint(Record{Kind: KindBegun, Revocation: &rv}); !strings.Contains(out, idA) || !strings.Contains(out, "inc-1") {
			t.Errorf("the record's own fields are missing: %s", out)
		}
	})

	t.Run("ReplayedPendingIsNotReady", func(t *testing.T) {
		if !emptyLog(t).ReadyToListen() {
			t.Fatal("an empty log is not ready")
		}
		rv := revA(1, "inc-1")
		l := replay(t, []Record{{Kind: KindBegun, Revocation: &rv}})
		if l.ReadyToListen() || !l.Revoked("device-a") || l.Revoked("device-b") || len(l.Pending()) != 1 {
			t.Fatal("a replayed pending revocation must be refused, pending and not ready")
		}
		stopped := Record{Kind: KindLocalStopped, RevokeID: idA, Revision: 1}
		rcpt := Record{Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1"}}
		complete := Record{Kind: KindComplete, RevokeID: idA, Revision: 1}
		l = replay(t, []Record{{Kind: KindBegun, Revocation: &rv}, stopped, rcpt, complete})
		if !l.ReadyToListen() || len(l.Pending()) != 0 || !l.Revoked("device-a") {
			t.Fatal("a complete revocation is no pending one, and stays a tombstone")
		}
	})

	t.Run("RecordBeforeDispatch", func(t *testing.T) {
		tr := &trace{}
		sink := &recSink{tr: tr}
		st, err := emptyLog(t).Begin(t.Context(), sink, revA(1, "inc-1", "inc-2"), stopper(tr, nil), answering(tr))
		if err != nil || !st.Complete {
			t.Fatalf("%v %v", st, err)
		}
		begun, stop, ls := tr.index("append:begun"), tr.index("stop"), tr.index("append:local-stopped")
		complete := tr.index("append:complete")
		if begun != 0 || !(begun < stop && stop < ls && ls < complete) {
			t.Fatalf("order %v", tr.list())
		}
		for _, inc := range []string{"inc-1", "inc-2"} {
			d := tr.index("drain:" + inc)
			if d < ls {
				t.Fatalf("drain of %s before local-stopped: %v", inc, tr.list())
			}
			if d > complete {
				t.Fatalf("drain of %s after complete: %v", inc, tr.list())
			}
		}
		if tr.count("append:receipt") != 2 || tr.index("append:receipt") < tr.index("drain:inc-1") && tr.index("append:receipt") < tr.index("drain:inc-2") {
			t.Fatalf("a receipt before every drain: %v", tr.list())
		}
		if got := tr.list()[len(tr.list())-1]; got != "append:complete" {
			t.Fatalf("last event %q", got)
		}
	})

	t.Run("SinkErrorDispatchesNothing", func(t *testing.T) {
		tr := &trace{}
		l := emptyLog(t)
		_, err := l.Begin(t.Context(), &recSink{tr: tr, failAt: 1}, revA(1, "inc-1"), stopper(tr, nil), answering(tr))
		if !errors.Is(err, errSink) {
			t.Fatalf("err %v", err)
		}
		if len(tr.list()) != 0 || l.Revoked("device-a") || len(l.Pending()) != 0 || !l.ReadyToListen() {
			t.Fatalf("trace %v, revoked %v, pending %v", tr.list(), l.Revoked("device-a"), l.Pending())
		}
		// A sink error at each later position also stops the run there.
		for n := 2; n <= 5; n++ {
			tr := &trace{}
			sink := &recSink{tr: tr, failAt: n}
			l := emptyLog(t)
			_, err := l.Begin(t.Context(), sink, revA(1, "inc-1", "inc-2"), stopper(tr, nil), answering(tr))
			if !errors.Is(err, errSink) {
				t.Fatalf("append %d: err %v", n, err)
			}
			if n == 2 && tr.count("drain:") != 0 {
				t.Fatalf("append %d: a drain after a failed local-stopped: %v", n, tr.list())
			}
			for _, r := range sink.records() {
				if r.Kind == KindComplete {
					t.Fatalf("append %d: complete written", n)
				}
			}
			if len(l.Pending()) != 1 {
				t.Fatalf("append %d: pending %v", n, l.Pending())
			}
		}
	})

	t.Run("StopFailsNoComplete", func(t *testing.T) {
		sink := &recSink{}
		l := emptyLog(t)
		st, err := l.Begin(t.Context(), sink, revA(1, "inc-1", "inc-2"), stopper(nil, errors.New("sender stuck")), answering(nil))
		if err != nil {
			t.Fatal(err)
		}
		if st.Complete || st.LocalStopped || len(st.Missing()) != 0 {
			t.Fatalf("status %v", st)
		}
		if !kindsEqual(sink.kinds(), KindBegun, KindReceipt, KindReceipt) {
			t.Fatalf("records %v", sink.kinds())
		}
		sts, err := l.Redo(t.Context(), sink, stopper(nil, nil), answering(nil))
		if err != nil || len(sts) != 1 || !sts[0].Complete {
			t.Fatalf("redo %v %v", sts, err)
		}
		if got := sink.kinds(); got[len(got)-2] != KindLocalStopped || got[len(got)-1] != KindComplete || len(got) != 5 {
			t.Fatalf("records %v", got)
		}
	})

	t.Run("ReceiptMismatchIgnored", func(t *testing.T) {
		mut := map[string]func(*Receipt){
			"another ID":           func(r *Receipt) { r.RevokeID = idB },
			"another revision":     func(r *Receipt) { r.Revision++ },
			"not a target":         func(r *Receipt) { r.Incarnation = "inc-9" },
			"another target":       func(r *Receipt) { r.Incarnation = "inc-2" },
			"a count out of range": func(r *Receipt) { r.Viewers = 256 },
		}
		for name, f := range mut {
			sink := &recSink{}
			l := emptyLog(t)
			d := drainFn(func(_ context.Context, rev Revocation, tg Target) (Receipt, error) {
				r := receiptFor(rev, tg)
				f(&r)
				return r, nil
			})
			st, err := l.Begin(t.Context(), sink, revA(1, "inc-1"), stopper(nil, nil), d)
			if err != nil || st.Complete || len(st.Missing()) != 1 {
				t.Fatalf("%s: %v %v", name, st, err)
			}
			if !kindsEqual(sink.kinds(), KindBegun, KindLocalStopped) {
				t.Fatalf("%s: records %v", name, sink.kinds())
			}
		}
	})

	t.Run("RevisionMustRise", func(t *testing.T) {
		sink := &recSink{}
		l := emptyLog(t)
		if _, err := l.Begin(t.Context(), sink, revA(5, "inc-1"), stopper(nil, nil), answering(nil)); err != nil {
			t.Fatal(err)
		}
		n := len(sink.records())
		for name, tc := range map[string]struct {
			rev  Revocation
			want error
		}{
			"equal revision":  {Revocation{ID: idB, Revision: 5, Subject: "x", Targets: revA(5, "inc-1").Targets}, ErrRevision},
			"lower revision":  {Revocation{ID: idB, Revision: 4, Subject: "x", Targets: revA(5, "inc-1").Targets}, ErrRevision},
			"reused ID":       {revA(9, "inc-1"), ErrUsed},
			"zero revision":   {Revocation{ID: idB, Revision: 0, Subject: "x", Targets: revA(5, "inc-1").Targets}, ErrInvalid},
			"all-zero ID":     {Revocation{ID: strings.Repeat("0", 32), Revision: 9, Subject: "x", Targets: revA(5, "inc-1").Targets}, ErrInvalid},
			"no target":       {Revocation{ID: idB, Revision: 9, Subject: "x"}, ErrInvalid},
			"subject is hash": {Revocation{ID: idB, Revision: 9, Subject: hashA1, Targets: revA(5, "inc-1").Targets}, ErrInvalid},
		} {
			if _, err := l.Begin(t.Context(), sink, tc.rev, stopper(nil, nil), answering(nil)); !errors.Is(err, tc.want) {
				t.Fatalf("%s: err %v, want %v", name, err, tc.want)
			}
			if len(sink.records()) != n {
				t.Fatalf("%s: a record was appended", name)
			}
		}
		if l.Revoked("x") {
			t.Fatal("a refused revocation is a tombstone")
		}
		if _, err := l.Begin(t.Context(), sink, Revocation{ID: idB, Revision: 6, Subject: "x", Targets: revA(5, "inc-1").Targets}, stopper(nil, nil), answering(nil)); err != nil {
			t.Fatalf("a rising revision refused: %v", err)
		}
	})

	t.Run("CompleteIsFinal", func(t *testing.T) {
		tr := &trace{}
		sink := &recSink{tr: tr}
		l := emptyLog(t)
		if st, err := l.Begin(t.Context(), sink, revA(1, "inc-1"), stopper(tr, nil), answering(tr)); err != nil || !st.Complete {
			t.Fatalf("%v %v", st, err)
		}
		n := len(tr.list())
		sts, err := l.Redo(t.Context(), sink, stopper(tr, nil), answering(tr))
		if err != nil || len(sts) != 0 || len(tr.list()) != n {
			t.Fatalf("redo of a complete revocation sent %v", tr.list()[n:])
		}
		recs := sink.records()
		for _, extra := range []Record{
			{Kind: KindLocalStopped, RevokeID: idA, Revision: 1},
			{Kind: KindComplete, RevokeID: idA, Revision: 1},
			{Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1"}},
		} {
			if _, err := Replay(append(append([]Record(nil), recs...), extra), Options{}); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("record %v after complete: %v", extra, err)
			}
		}
		if !l.Revoked("device-a") {
			t.Fatal("a complete revocation is no tombstone")
		}
	})

	t.Run("ReadyToListenAfterRedo", func(t *testing.T) {
		if !emptyLog(t).ReadyToListen() {
			t.Fatal("an empty log is not ready")
		}
		rv := revA(1, "inc-1")
		recs := []Record{{Kind: KindBegun, Revocation: &rv}}
		l := replay(t, recs)
		if l.ReadyToListen() {
			t.Fatal("a replayed pending log is ready")
		}
		hung := drainFn(func(ctx context.Context, _ Revocation, _ Target) (Receipt, error) {
			<-ctx.Done()
			return Receipt{}, ctx.Err()
		})
		sts, err := l.Redo(t.Context(), &recSink{}, stopper(nil, nil), hung)
		if err != nil || len(sts) != 1 || sts[0].Complete {
			t.Fatalf("%v %v", sts, err)
		}
		if !l.ReadyToListen() || len(l.Pending()) != 1 || !l.Revoked("device-a") {
			t.Fatal("a hung target must leave it ready, pending and refused")
		}
		// A redo that dies on a canceled context sent nothing, so it is not ready.
		l = replay(t, recs)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := l.Redo(ctx, &recSink{}, stopper(nil, nil), answering(nil)); err == nil || l.ReadyToListen() {
			t.Fatalf("canceled redo: err %v ready %v", err, l.ReadyToListen())
		}
		// A sink error before the dispatch is not ready either.
		l = replay(t, recs)
		if _, err := l.Redo(t.Context(), &recSink{failAt: 1}, stopper(nil, nil), answering(nil)); !errors.Is(err, errSink) || l.ReadyToListen() {
			t.Fatalf("sink error: %v ready %v", err, l.ReadyToListen())
		}
	})

	t.Run("PendingSortedByRevision", func(t *testing.T) {
		l := emptyLog(t)
		hung := drainFn(func(ctx context.Context, _ Revocation, _ Target) (Receipt, error) {
			<-ctx.Done()
			return Receipt{}, ctx.Err()
		})
		sink := &recSink{}
		for i, id := range []string{idC, idA, idB} {
			r := Revocation{ID: id, Revision: uint64(i + 1), Subject: "s" + itoa(i), Targets: []Target{{Incarnation: "inc", DeskConns: []string{hashA1}}}}
			if _, err := l.Begin(t.Context(), sink, r, stopper(nil, nil), hung); err != nil {
				t.Fatal(err)
			}
		}
		p := l.Pending()
		if len(p) != 3 || p[0].ID != idC || p[1].ID != idA || p[2].ID != idB {
			t.Fatalf("pending %v", p)
		}
	})

	t.Run("RefusesNilCollaborators", func(t *testing.T) {
		l := emptyLog(t)
		if _, err := l.Begin(t.Context(), nil, revA(1, "inc-1"), stopper(nil, nil), answering(nil)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil sink: %v", err)
		}
		if _, err := l.Begin(t.Context(), &recSink{}, revA(1, "inc-1"), nil, answering(nil)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil stop: %v", err)
		}
		if _, err := l.Begin(t.Context(), &recSink{}, revA(1, "inc-1"), stopper(nil, nil), nil); !errors.Is(err, ErrInvalid) {
			t.Fatalf("nil drainer: %v", err)
		}
		if _, err := l.Redo(t.Context(), nil, stopper(nil, nil), answering(nil)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("redo nil sink: %v", err)
		}
	})

	t.Run("ReadersDuringRun", func(t *testing.T) {
		l := emptyLog(t)
		started, release := make(chan struct{}), make(chan struct{})
		d := drainFn(func(_ context.Context, rev Revocation, tg Target) (Receipt, error) {
			close(started)
			<-release
			return receiptFor(rev, tg), nil
		})
		done := make(chan error, 1)
		go func() {
			_, err := l.Begin(t.Context(), &recSink{}, revA(1, "inc-1"), stopper(nil, nil), d)
			done <- err
		}()
		<-started
		if !l.Revoked("device-a") || len(l.Pending()) != 1 || l.ReadyToListen() {
			t.Fatal("a reader during a run sees the wrong state")
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if len(l.Pending()) != 0 || !l.ReadyToListen() {
			t.Fatal("not complete")
		}
	})

	t.Run("StatusCopiesAreIndependent", func(t *testing.T) {
		l := emptyLog(t)
		rv := revA(1, "inc-1")
		hung := drainFn(func(ctx context.Context, _ Revocation, _ Target) (Receipt, error) {
			<-ctx.Done()
			return Receipt{}, ctx.Err()
		})
		st, err := l.Begin(t.Context(), &recSink{}, rv, stopper(nil, nil), hung)
		if err != nil {
			t.Fatal(err)
		}
		rv.Targets[0].DeskConns[0] = "changed"
		st.Missing()[0].DeskConns[0] = "changed"
		if got := l.Pending()[0].Missing()[0].DeskConns[0]; got != hashA1 {
			t.Fatalf("the log shares memory with its caller: %q", got)
		}
	})

	t.Run("DrainTimeoutBoundsEachDrain", func(t *testing.T) {
		l, err := Replay(nil, Options{DrainTimeout: 10 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		// A drainer that ignores its context cannot hold the run.
		block := make(chan struct{})
		defer close(block)
		d := drainFn(func(context.Context, Revocation, Target) (Receipt, error) {
			<-block
			return Receipt{}, nil
		})
		done := make(chan Status, 1)
		go func() {
			st, _ := l.Begin(t.Context(), &recSink{}, revA(1, "inc-1"), stopper(nil, nil), d)
			done <- st
		}()
		select {
		case st := <-done:
			if st.Complete || len(st.Missing()) != 1 {
				t.Fatalf("status %v", st)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a drainer that ignores its context held the run")
		}
	})

	t.Run("CompletesWithNothingToSend", func(t *testing.T) {
		rv := revA(1, "inc-1")
		begun := Record{Kind: KindBegun, Revocation: &rv}
		stopped := Record{Kind: KindLocalStopped, RevokeID: idA, Revision: 1}
		rcpt := Record{Kind: KindReceipt, Receipt: &Receipt{RevokeID: idA, Revision: 1, Incarnation: "inc-1"}}
		l := replay(t, []Record{begun, stopped, rcpt})
		// A log that holds every step but complete completes at the next redo, with nothing sent.
		sink := &recSink{}
		sts, err := l.Redo(t.Context(), sink, stopper(nil, errors.New("must not be called")), drainFn(func(context.Context, Revocation, Target) (Receipt, error) {
			return Receipt{}, errors.New("must not be called")
		}))
		if err != nil || len(sts) != 1 || !sts[0].Complete || !kindsEqual(sink.kinds(), KindComplete) {
			t.Fatalf("%v %v %v", sts, err, sink.kinds())
		}
	})

	t.Run("BeginRefusesBadRevocation", func(t *testing.T) {
		sink := &recSink{}
		l := emptyLog(t)
		bad := revA(1, "inc-1")
		bad.Targets[0].DeskConns = []string{hashA1[:63]}
		if _, err := l.Begin(t.Context(), sink, bad, stopper(nil, nil), answering(nil)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("a bad desk connection: %v", err)
		}
		bad = revA(1, "inc-1")
		bad.ID = strings.Repeat("0", 32)
		if _, err := l.Begin(t.Context(), sink, bad, stopper(nil, nil), answering(nil)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("an all-zero ID: %v", err)
		}
		if len(sink.records()) != 0 || l.Revoked("device-a") {
			t.Fatal("a refused revocation left a record")
		}
	})
}
