package rbstate

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// The successor tests retire renv-a (admit_test.go: 3 units per call, 8 in
// all, 10 calls) after one settled call (receipt 1) and one uncertain call
// (receipt 2): 2 calls, 1 settled and 1 reserved unit, so 6 units and 8
// calls remain. The witness freezes renv-a with a quarantine, as a startup
// that finds its store stale does (a later row builds that startup).

const predecessorID = "renv-a"

// spentSoFar is renv-a's meter after the two calls.
var spentSoFar = rbrecord.Counters{Calls: 2, ReservedOpen: 1, Settled: 1}

// twoCalls runs the two calls, at 10:00 and 10:01, and moves the clock on.
func twoCalls(t *testing.T, e *admitEnv) {
	t.Helper()
	delivered(t, e)
	e.tick("2026-12-09T10:01:00Z")
	e.uncertainAttempt(t, "att-2", "intent-2", 2)
	e.tick("2026-12-09T10:02:00Z")
}

// freeze quarantines id in the witness and in the store's copy.
func (e *admitEnv) freeze(t *testing.T, id string) {
	t.Helper()
	e.change(t, func(s *StoreDoc, w *WitnessDoc) {
		w.Envelopes[id].Quarantine = ptr(string(rbrecord.StoreStale))
		if entry := s.Envelopes[id]; entry != nil {
			entry.Quarantined = ptr(string(rbrecord.StoreStale))
		}
	})
}

// frozenPredecessor is renv-a after the two calls, frozen.
func frozenPredecessor(t *testing.T) *admitEnv {
	t.Helper()
	e := newAdmitEnv(t, nil)
	twoCalls(t, e)
	e.freeze(t, predecessorID)
	return e
}

func counters(c rbrecord.Counters) map[string]any {
	return map[string]any{"calls": int64(c.Calls), "reserved_open": int64(c.ReservedOpen), "settled": int64(c.Settled)}
}

// successor signs an envelope id that names renv-a as its predecessor with
// spent and carries over caps of 3 units per call, 6 in all and 8 calls,
// changed by edit.
func (e *admitEnv) successor(t *testing.T, id string, spent rbrecord.Counters, edit func(map[string]any)) []byte {
	t.Helper()
	return e.sealed(t, e.k1, id, func(r map[string]any) {
		r["caps"] = map[string]any{"per_call_units": 3, "aggregate_units": 6, "max_calls": 8}
		r["predecessor"] = map[string]any{"id": predecessorID, "sha256": e.digest, "spent": counters(spent)}
		if edit != nil {
			edit(r)
		}
	})
}

// predecessorOf edits the predecessor member of a successor record.
func predecessorOf(f func(p map[string]any)) func(map[string]any) {
	return func(r map[string]any) { f(r["predecessor"].(map[string]any)) }
}

func capsOf(perCall, aggregate, calls int) func(map[string]any) {
	return func(r map[string]any) {
		r["caps"] = map[string]any{"per_call_units": perCall, "aggregate_units": aggregate, "max_calls": calls}
	}
}

// refusedPlain requires the unsigned refusal c, with no disclosure, that
// leaves both domains byte-identical.
func (e *admitEnv) refusedPlain(t *testing.T, c rbrecord.Code, record []byte) {
	t.Helper()
	before := e.domains()
	a := e.b.Register(record)
	want(t, a, "error", c)
	if a.Lookup != nil || a.Ack != nil || !bytes.Equal(before, e.domains()) {
		t.Fatalf("refused %s with lookup %s, or the domains changed", c, a.Lookup)
	}
}

// disclosed requires SUCCESSOR_MISMATCH with its disclosure, both domains
// unchanged, and returns the disclosure.
func (e *admitEnv) disclosed(t *testing.T, record []byte) Disclosure {
	t.Helper()
	before := e.domains()
	a := e.b.Register(record)
	want(t, a, "error", rbrecord.SuccessorMismatch)
	if !bytes.Equal(before, e.domains()) {
		t.Fatal("the disclosure changed the domains")
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(a.Lookup, &members); err != nil {
		t.Fatalf("lookup %s: %v", a.Lookup, err)
	}
	if got := slices.Sorted(maps.Keys(members)); !slices.Equal(got, []string{"predecessor", "spent", "witnessed"}) {
		t.Fatalf("lookup members %v", got)
	}
	var d Disclosure
	if err := json.Unmarshal(a.Lookup, &d); err != nil {
		t.Fatal(err)
	}
	if d.Predecessor != (rbrecord.EnvelopeRef{ID: predecessorID, SHA256: rbrecord.Digest(e.digest)}) || d.Witnessed.Stops == nil {
		t.Fatalf("disclosure %s", a.Lookup)
	}
	return d
}

// retires requires the acknowledgement of successor id, which the witness
// then binds to renv-a, committed, with the store following it.
func (e *admitEnv) retires(t *testing.T, id string, record []byte) {
	t.Helper()
	e.m.log = nil
	e.ackOf(t, e.b.Register(record), "open")
	if !slices.Equal(e.m.log, []string{"witness", AfterPrepare, "store"}) {
		t.Fatalf("writes %v, want the witness before the store", e.m.log)
	}
	s, w := e.m.docs(t)
	if got := w.Envelopes[predecessorID].Retired; got == nil || *got != id {
		t.Fatalf("renv-a is retired by %v, want %s", got, id)
	}
	if got := s.Envelopes[predecessorID].Retired; got == nil || got.By != id {
		t.Fatalf("the store's retirement copy is %v", got)
	}
	we := w.Envelopes[id]
	if we == nil || we.Current == nil || !we.Current.Committed || we.Previous != nil || we.Frozen() {
		t.Fatalf("the successor's witness entry %+v", we)
	}
	if err := EnvelopeAgrees(s, w, id); err != nil {
		t.Fatalf("successor: %v", err)
	}
	if *w.LastTime != e.m.now {
		t.Fatal("the clock floor did not rise")
	}
}

func TestSuccessor(t *testing.T) {
	t.Run("a successor retires its frozen predecessor", func(t *testing.T) {
		e := frozenPredecessor(t)
		e.retires(t, "renv-s", e.successor(t, "renv-s", spentSoFar, nil))
		s, w := e.m.docs(t)
		if code := Gate(s, w, "renv-s", e.m.now); code != "" {
			t.Fatalf("the successor's gate: %s", code)
		}
		if entry := s.Envelopes["renv-s"]; entry.OwnerPin != e.k1.pin || len(entry.Receipts) != 0 {
			t.Fatalf("successor entry %+v", entry)
		}
		// RETIRED takes precedence over QUARANTINED, for every operation
		// that could admit, append or reopen.
		before := e.domains()
		want(t, e.send(t, "att-9", "intent-9", nil, false), "error", rbrecord.Retired)
		want(t, e.b.Register(e.sealed(t, e.k1, predecessorID, nil)), "error", rbrecord.Retired)
		want(t, e.reconcile(t, e.k1, e.settleRecord(t, "att-2", 1, false)), "error", rbrecord.Retired)
		want(t, e.b.Import(predecessorID, e.ledger(t)), "error", rbrecord.Retired)
		if !bytes.Equal(before, e.domains()) {
			t.Fatal("an operation on the retired id changed the domains")
		}
		// History reads still work.
		e.history(t, e.receipts(t, 1), 0, 1, 2)
		// The binding holds: a second successor conflicts, and the
		// successor itself re-registers as an ordinary acknowledgement.
		e.refusedPlain(t, rbrecord.SuccessorConflict, e.successor(t, "renv-t", spentSoFar, nil))
		e.ackOf(t, e.b.Register(e.successor(t, "renv-s", spentSoFar, nil)), "open")
	})

	t.Run("the remaining budget bounds each cap", func(t *testing.T) {
		for _, c := range []struct {
			name                      string
			perCall, aggregate, calls int
			ok                        bool
		}{
			{"all at the limit", 3, 6, 8, true},
			{"one unit over", 3, 7, 8, false},
			{"one call over", 3, 6, 9, false},
			{"a larger call", 4, 6, 8, false},
			{"below every limit", 1, 1, 1, true},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := frozenPredecessor(t)
				record := e.successor(t, "renv-s", spentSoFar, capsOf(c.perCall, c.aggregate, c.calls))
				if c.ok {
					e.retires(t, "renv-s", record)
					return
				}
				e.refusedPlain(t, rbrecord.SuccessorExceedsRemaining, record)
			})
		}
	})

	t.Run("checks 1 to 9 in order", func(t *testing.T) {
		// Each break fails one check. Applied with any break of a later
		// check, the earlier one decides; nothing is retired or written.
		type brk struct {
			name  string
			check int
			code  rbrecord.Code
			env   func(*testing.T, *admitEnv)
			edit  func(map[string]any)
		}
		breaks := []brk{
			{name: "unwitnessed", check: 1, code: rbrecord.SuccessorUnverifiable,
				edit: predecessorOf(func(p map[string]any) { p["id"] = "renv-x" })},
			{name: "bound live", check: 2, code: rbrecord.SuccessorConflict, env: func(t *testing.T, e *admitEnv) {
				e.change(t, func(s *StoreDoc, w *WitnessDoc) {
					// renv-b, registered and stored, is the bound successor.
					w.Envelopes[predecessorID].Retired = ptr("renv-b")
				})
				e.ackOf(t, e.b.Register(e.sealed(t, e.k1, "renv-b", nil)), "open")
			}},
			{name: "pending release", check: 3, code: rbrecord.ReleasePending, env: func(t *testing.T, e *admitEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
					w.Envelopes[predecessorID].PendingRelease = &PendingRelease{OwnerRecord: "sha256:" + repeat("a"),
						PlanDigest: "sha256:" + repeat("b"), Final: json.RawMessage(`{}`), Frozen: json.RawMessage(`{}`)}
				})
			}},
			{name: "store entry lost", check: 4, code: rbrecord.SuccessorUnverifiable, env: func(t *testing.T, e *admitEnv) {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { delete(s.Envelopes, predecessorID) })
			}},
			{name: "misfiled", check: 4, code: rbrecord.SuccessorUnverifiable, env: func(t *testing.T, e *admitEnv) {
				stored(t, e, func(entry *Entry) { entry.Envelope = dropID(t, entry.Envelope) })
			}},
			{name: "not frozen", check: 4, code: rbrecord.SuccessorNotFrozen, env: func(t *testing.T, e *admitEnv) {
				// The store's copy alone decides nothing (vector 68b).
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) { w.Envelopes[predecessorID].Quarantine = nil })
			}},
			{name: "wrong digest", check: 5, code: rbrecord.SuccessorMismatch,
				edit: predecessorOf(func(p map[string]any) { p["sha256"] = "sha256:" + repeat("c") })},
			{name: "damaged caps", check: 6, code: rbrecord.SuccessorUnverifiable, env: func(t *testing.T, e *admitEnv) {
				stored(t, e, func(entry *Entry) {
					entry.Envelope = editReceipt(t, entry.Envelope, func(o map[string]any) {
						o["caps"].(map[string]any)["aggregate_units"] = int64(16)
					})
				})
			}},
			{name: "damaged pin", check: 6, code: rbrecord.SuccessorUnverifiable, env: func(t *testing.T, e *admitEnv) {
				stored(t, e, func(entry *Entry) { entry.OwnerPin = e.k2.pin })
			}},
			{name: "wrong spent", check: 7, code: rbrecord.SuccessorMismatch,
				edit: predecessorOf(func(p map[string]any) { p["spent"] = counters(rbrecord.Counters{Calls: 2, Settled: 1}) })},
			{name: "another work item", check: 8, code: rbrecord.SuccessorMismatch,
				edit: func(r map[string]any) { r["work_item"] = "work-item-2" }},
			{name: "over budget", check: 9, code: rbrecord.SuccessorExceedsRemaining, edit: capsOf(3, 7, 8)},
		}
		run := func(t *testing.T, applied ...brk) Answer {
			t.Helper()
			e := frozenPredecessor(t)
			for _, b := range applied {
				if b.env != nil {
					b.env(t, e)
				}
			}
			record := e.successor(t, "renv-s", spentSoFar, func(r map[string]any) {
				for _, b := range applied {
					if b.edit != nil {
						b.edit(r)
					}
				}
			})
			before := e.domains()
			a := e.b.Register(record)
			if a.Kind != "error" || len(a.Receipts)+len(a.Returned) > 0 || !bytes.Equal(before, e.domains()) {
				t.Fatalf("answer %s %q (%v) wrote or carries receipts", a.Kind, code(a), a.Err)
			}
			if disclosed := a.Lookup != nil; disclosed != (applied[0].name == "wrong spent") {
				t.Fatalf("%s: lookup %s", applied[0].name, a.Lookup)
			}
			return a
		}
		for i, first := range breaks {
			if got := code(run(t, first)); got != first.code {
				t.Errorf("%s alone: %q, want %q", first.name, got, first.code)
			}
			for _, later := range breaks[i+1:] {
				if later.check <= first.check {
					continue
				}
				if got := code(run(t, first, later)); got != first.code {
					t.Errorf("%s with %s: %q, want %q", first.name, later.name, got, first.code)
				}
			}
		}
	})

	t.Run("the spend of a verified store is recomputed from its records", func(t *testing.T) {
		e := frozenPredecessor(t)
		d := e.disclosed(t, e.successor(t, "renv-s", rbrecord.Counters{}, nil))
		head, _ := ReceiptHead(e.entry(t).Receipts)
		if d.Spent != spentSoFar || d.Witnessed.Counters != spentSoFar || !equalPtr(d.Witnessed.Head, head) ||
			len(d.Witnessed.Stops) != 0 {
			t.Fatalf("disclosure %+v", d)
		}
		e.retires(t, "renv-s", e.successor(t, "renv-s", d.Spent, nil))
	})

	t.Run("a store committed past a prepared entry counts its records", func(t *testing.T) {
		// An admission crashes after its store commit, so the witness's
		// current entry is prepared and equals the store (the state of
		// vector 69q): the store verifies, and its records decide over the
		// last committed summary, which the disclosure still names.
		e := newAdmitEnv(t, nil)
		twoCalls(t, e)
		e.m.crashAt = AfterStore
		func() {
			defer func() {
				if _, ok := recover().(crash); !ok {
					t.Fatal("no crash after the store commit")
				}
			}()
			e.send(t, "att-3", "intent-3", nil, false)
		}()
		if _, w := e.m.docs(t); w.Envelopes[predecessorID].Current.Committed {
			t.Fatal("the admission's summary is committed")
		}
		e.freeze(t, predecessorID)
		admitted := rbrecord.Counters{Calls: 3, ReservedOpen: 2, Settled: 1}
		if d := e.disclosed(t, e.successor(t, "renv-s", spentSoFar, nil)); d.Spent != admitted || d.Witnessed.Counters != spentSoFar {
			t.Fatalf("disclosure %+v", d)
		}
		e.retires(t, "renv-s", e.successor(t, "renv-s", admitted, capsOf(3, 5, 7)))
	})

	t.Run("a store that disagrees: the last committed summary decides", func(t *testing.T) {
		// Its stored counters disagree with the witness (vector 66c).
		e := frozenPredecessor(t)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes[predecessorID].Counters.Settled++ })
		if d := e.disclosed(t, e.successor(t, "renv-s", rbrecord.Counters{Calls: 2, ReservedOpen: 1, Settled: 2}, nil)); d.Spent != spentSoFar {
			t.Fatalf("spent %+v", d.Spent)
		}
		e.retires(t, "renv-s", e.successor(t, "renv-s", spentSoFar, nil))
	})

	t.Run("a snapshot restored after one uncertain call", func(t *testing.T) {
		// The restored store verifies on its own but disagrees with the
		// witness (vector 66d): the witnessed spend decides, and the
		// successor built from the disclosure is accepted.
		e := newAdmitEnv(t, nil)
		snapshot := bytes.Clone(e.m.store)
		e.uncertainAttempt(t, "att-1", "intent-1", 1)
		head, _ := ReceiptHead(e.entry(t).Receipts)
		e.tick("2026-12-09T10:01:00Z")
		e.m.store = snapshot
		e.freeze(t, predecessorID)
		d := e.disclosed(t, e.successor(t, "renv-s", rbrecord.Counters{}, nil))
		witnessed := rbrecord.Counters{Calls: 1, ReservedOpen: 1}
		if d.Spent != witnessed || d.Witnessed.Counters != witnessed || !equalPtr(d.Witnessed.Head, head) {
			t.Fatalf("disclosure %+v", d)
		}
		e.retires(t, "renv-s", e.successor(t, "renv-s", d.Spent, capsOf(3, 7, 9)))
	})

	t.Run("a prepared, never committed entry is never counted", func(t *testing.T) {
		// One call settles; the next write crashes at prepare and the
		// registration-time store is restored (vector 66l).
		e := newAdmitEnv(t, nil)
		snapshot := bytes.Clone(e.m.store)
		delivered(t, e)
		head, _ := ReceiptHead(e.entry(t).Receipts)
		e.tick("2026-12-09T10:01:00Z")
		crashAt(t, e, predecessorID, func(entry *Entry) {
			entry.Counters.Calls++
			entry.Counters.ReservedOpen++
		})
		e.m.store = snapshot
		e.freeze(t, predecessorID)
		committed := rbrecord.Counters{Calls: 1, Settled: 1}
		d := e.disclosed(t, e.successor(t, "renv-s", rbrecord.Counters{Calls: 2, ReservedOpen: 1, Settled: 1}, nil))
		if d.Spent != committed || d.Witnessed.Counters != committed || !equalPtr(d.Witnessed.Head, head) {
			t.Fatalf("disclosure %+v", d)
		}
		e.retires(t, "renv-s", e.successor(t, "renv-s", committed, capsOf(3, 7, 9)))
	})

	t.Run("no committed summary and no verified store", func(t *testing.T) {
		e := frozenPredecessor(t)
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes[predecessorID].Current.Committed = false
			w.Envelopes[predecessorID].Previous = nil
			s.Envelopes[predecessorID].Counters.Settled++
		})
		e.refusedPlain(t, rbrecord.SuccessorUnverifiable, e.successor(t, "renv-s", spentSoFar, nil))
	})

	t.Run("a stranded successor hands its binding over", func(t *testing.T) {
		// A retires renv-a; a store copy from before A is restored, so A is
		// lost unused (vector 66f). B takes over the binding and A is bound
		// as retired, for good.
		e := frozenPredecessor(t)
		snapshot := bytes.Clone(e.m.store)
		e.retires(t, "renv-s", e.successor(t, "renv-s", spentSoFar, nil))
		e.refusedPlain(t, rbrecord.SuccessorConflict, e.successor(t, "renv-t", spentSoFar, nil))
		e.tick("2026-12-09T10:03:00Z")
		e.m.store = snapshot
		e.change(t, func(s *StoreDoc, w *WitnessDoc) { RewriteCopies(s, w) })
		want(t, e.send(t, "att-9", "intent-9", nil, false), "error", rbrecord.Retired)
		e.retires(t, "renv-t", e.successor(t, "renv-t", spentSoFar, nil))
		_, w := e.m.docs(t)
		if got := w.Envelopes["renv-s"].Retired; got == nil || *got != "renv-t" {
			t.Fatalf("the stranded successor is retired by %v", got)
		}
		before := e.domains()
		want(t, e.b.Register(e.successor(t, "renv-s", spentSoFar, nil)), "error", rbrecord.Retired)
		if !bytes.Equal(before, e.domains()) {
			t.Fatal("re-registering the stranded successor wrote")
		}
	})

	t.Run("a crash between the witness and the store strands the successor", func(t *testing.T) {
		e := frozenPredecessor(t)
		e.m.crashAt = AfterPrepare
		func() {
			defer func() {
				if _, ok := recover().(crash); !ok {
					t.Fatal("no crash after the witness write")
				}
			}()
			e.b.Register(e.successor(t, "renv-s", spentSoFar, nil))
		}()
		s, w := e.m.docs(t)
		if s.Envelopes["renv-s"] != nil || w.Envelopes["renv-s"] == nil || *w.Envelopes[predecessorID].Retired != "renv-s" {
			t.Fatal("want the successor witnessed and bound, with no store entry")
		}
		e.tick("2026-12-09T10:03:00Z")
		e.retires(t, "renv-t", e.successor(t, "renv-t", spentSoFar, nil))
	})

	t.Run("a used or frozen successor is not stranded", func(t *testing.T) {
		for _, c := range []struct {
			name     string
			stranded bool
			use      func(*testing.T, *admitEnv)
		}{
			// One committed write that spends (vector 66i).
			{"used", false, func(t *testing.T, e *admitEnv) {
				e.commit(t, "renv-s", func(entry *Entry) { entry.Counters.Calls++ })
			}},
			// Its only later write was prepared, never committed (vector
			// 66m).
			{"prepared only", true, func(t *testing.T, e *admitEnv) {
				crashAt(t, e, "renv-s", func(entry *Entry) { entry.Counters.Calls++ })
			}},
			// No committed summary at all: nothing shows it unused.
			{"never committed", false, func(t *testing.T, e *admitEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
					w.Envelopes["renv-s"].Current.Committed = false
					w.Envelopes["renv-s"].Previous = nil
				})
			}},
			{"pending a release", false, func(t *testing.T, e *admitEnv) {
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
					w.Envelopes["renv-s"].PendingRelease = &PendingRelease{OwnerRecord: "sha256:" + repeat("a"),
						PlanDigest: "sha256:" + repeat("b"), Final: json.RawMessage(`{}`), Frozen: json.RawMessage(`{}`)}
				})
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := frozenPredecessor(t)
				snapshot := bytes.Clone(e.m.store)
				e.retires(t, "renv-s", e.successor(t, "renv-s", spentSoFar, nil))
				e.tick("2026-12-09T10:03:00Z")
				c.use(t, e)
				e.m.store = snapshot
				e.change(t, func(s *StoreDoc, w *WitnessDoc) { RewriteCopies(s, w) })
				record := e.successor(t, "renv-t", spentSoFar, nil)
				if c.stranded {
					e.retires(t, "renv-t", record)
					return
				}
				e.refusedPlain(t, rbrecord.SuccessorConflict, record)
			})
		}
	})
}

// crashAt writes id's entry, changed by f, through the three-step write and
// crashes at the prepare boundary: the witness holds a prepared summary and
// the store is as it was.
func crashAt(t *testing.T, e *admitEnv, id string, f func(*Entry)) {
	t.Helper()
	e.m.crashAt = AfterPrepare
	func() {
		defer func() {
			if _, ok := recover().(crash); !ok {
				t.Fatal("no crash at the prepare boundary")
			}
		}()
		_ = e.b.CommitEnvelope(id, e.m.now, func(s *StoreDoc, _ *WitnessDoc) error {
			f(s.Envelopes[id])
			return nil
		})
	}()
	if _, w := e.m.docs(t); w.Envelopes[id].Current.Committed {
		t.Fatal("the summary is committed")
	}
}

// stored edits renv-a's store entry, when there is one.
func stored(t *testing.T, e *admitEnv, f func(*Entry)) {
	t.Helper()
	e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
		if entry := s.Envelopes[predecessorID]; entry != nil {
			f(entry)
		}
	})
}

// dropID removes the id member of a stored envelope record.
func dropID(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	return editReceipt(t, raw, func(o map[string]any) { delete(o, "id") })
}

func repeat(s string) string { return string(bytes.Repeat([]byte(s), 64)) }
