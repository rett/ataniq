package viewdrain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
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
}
