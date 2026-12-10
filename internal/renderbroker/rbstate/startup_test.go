package rbstate

import (
	"bytes"
	"errors"
	"strconv"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// The startup tests restart renv-a (admit_test.go) after one settled call
// (receipt 1, read_test.go) and judge what the startup decides from the
// witness: the generation, the clock floor, the fenced ids, the witnessed
// quarantines and steps 1 to 5 of formats.md section 7.4.

// restarted starts the process up again and requires a completed startup:
// recovered with code c ("" for none), no receipt, up and not deferred.
func (e *admitEnv) restarted(t *testing.T, c rbrecord.Code) {
	t.Helper()
	a := e.b.Restart()
	if a.Kind != "recovered" || code(a) != c || len(a.Receipts)+len(a.Returned) > 0 || e.b.Down() || e.b.Deferred() {
		t.Fatalf("startup %s %q (%v), down %v, deferred %v, want recovered %q", a.Kind, code(a), a.Err,
			e.b.Down(), e.b.Deferred(), c)
	}
}

// frozenWith requires renv-a's witnessed quarantine to be reason, with the
// store's copy equal to it, and a launch to be refused QUARANTINED.
func (e *admitEnv) frozenWith(t *testing.T, reason string) {
	t.Helper()
	s, w := e.m.docs(t)
	we := w.Envelopes["renv-a"]
	if we == nil || we.Quarantine == nil || *we.Quarantine != reason {
		t.Fatalf("witness %+v, want the quarantine %s", we, reason)
	}
	if entry := s.Envelopes["renv-a"]; entry != nil && !CopiesAgree(entry, we) {
		t.Fatalf("the store's copy %v differs from the witness", entry.Quarantined)
	}
	if a := e.send(t, "att-9", "intent-9", nil, false); code(a) != rbrecord.Quarantined {
		t.Fatalf("launch on a frozen envelope: %s %q", a.Kind, code(a))
	}
}

// storeCore is renv-a's store entry without its witness copies, canonical.
func (e *admitEnv) storeCore(t *testing.T) []byte {
	t.Helper()
	entry := *e.entry(t)
	entry.Quarantined, entry.Retired = nil, nil
	wire, err := canonical(&entry)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// settledOnce is renv-a after one settled call, the clock moved on.
func settledOnce(t *testing.T) *admitEnv {
	t.Helper()
	e := newAdmitEnv(t, nil)
	delivered(t, e)
	e.tick("2026-12-09T10:05:00Z")
	return e
}

// crashWrite rewrites renv-a's entry through the three-step write with f
// and crashes at point, so the witness holds a prepared summary.
func (e *admitEnv) crashWrite(t *testing.T, point string, f func(*Entry)) {
	t.Helper()
	e.m.crashAt = point
	crashed(t, func() {
		_ = e.b.CommitEnvelope("renv-a", e.m.now, func(s *StoreDoc, _ *WitnessDoc) error {
			f(s.Envelopes["renv-a"])
			return nil
		})
	})
	e.b.Crash()
	if _, w := e.m.docs(t); w.Envelopes["renv-a"].Current.Committed {
		t.Fatal("the summary is committed")
	}
}

func TestStartup(t *testing.T) {
	t.Run("a healthy startup takes a new generation and changes nothing else", func(t *testing.T) {
		e := settledOnce(t)
		store, witness := bytes.Clone(e.m.store), bytes.Clone(e.m.witness)
		generation := e.b.Generation()
		e.restarted(t, "")
		if e.b.Generation() != generation+1 || !bytes.Equal(e.m.store, store) {
			t.Fatalf("generation %d, store changed %v", e.b.Generation(), !bytes.Equal(e.m.store, store))
		}
		_, w := e.m.docs(t)
		w.Generation = generation
		if got, _ := w.Encode(); !bytes.Equal(got, witness) {
			t.Fatal("the startup changed the witness beyond the generation")
		}
		if h := e.b.Issue(Deferred{Envelope: "renv-a"}); h != "i"+strconv.FormatInt(generation+1, 10)+"-op1" {
			t.Fatalf("handle %s of the new process", h)
		}
	})

	t.Run("a clock behind the floor stays down until a sound startup", func(t *testing.T) {
		e := settledOnce(t)
		e.tick("2026-12-09T09:59:00Z")
		if a := e.b.Restart(); a.Kind != "error" || code(a) != rbrecord.ClockRollback || !e.b.Down() {
			t.Fatalf("startup behind the floor: %+v", a)
		}
		if a := e.send(t, "att-2", "intent-2", nil, false); code(a) != rbrecord.BrokerDown {
			t.Fatalf("a down broker answered %q", code(a))
		}
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, "")
	})

	t.Run("a stale store freezes and a restored copy never lifts the quarantine", func(t *testing.T) {
		e := settledOnce(t)
		healthy := bytes.Clone(e.m.store)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { corrupt(s.Envelopes["renv-a"]) })
		before := e.storeCore(t)
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, string(rbrecord.StoreStale))
		if !bytes.Equal(e.storeCore(t), before) {
			t.Fatal("the startup changed the frozen envelope's store beyond its copies")
		}
		// Vector 59c: the healthy copy restored, the witness keeps it frozen.
		e.m.store = bytes.Clone(healthy)
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, string(rbrecord.StoreStale))
	})

	t.Run("a damaged copy alone does not freeze", func(t *testing.T) {
		e := settledOnce(t)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
			s.Envelopes["renv-a"].Quarantined = ptr(string(rbrecord.StoreStale))
			s.Envelopes["renv-a"].Retired = &RetiredCopy{By: "renv-x"}
		})
		e.restarted(t, "")
		if entry := e.entry(t); entry.Quarantined != nil || entry.Retired != nil {
			t.Fatalf("copies %v %v not rewritten from the witness", entry.Quarantined, entry.Retired)
		}
	})

	t.Run("a prepared entry the store holds is marked committed", func(t *testing.T) {
		e := settledOnce(t)
		e.crashWrite(t, AfterStore, func(entry *Entry) { entry.EvidenceBytes++ })
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, "")
		_, w := e.m.docs(t)
		if we := w.Envelopes["renv-a"]; !we.Current.Committed || we.Previous == nil || e.entry(t).EvidenceBytes == 0 {
			t.Fatalf("witness %+v", we)
		}
	})

	t.Run("a prepared entry the store never committed rolls back", func(t *testing.T) {
		e := settledOnce(t)
		_, w := e.m.docs(t)
		committed := *w.Envelopes["renv-a"].Current
		e.crashWrite(t, AfterPrepare, func(entry *Entry) { entry.EvidenceBytes++ })
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, "")
		_, w = e.m.docs(t)
		if we := w.Envelopes["renv-a"]; we.Quarantine != nil || we.Previous != nil || !SameSummary(*we.Current, committed) ||
			!we.Current.Committed {
			t.Fatalf("witness %+v, want the committed summary back", we)
		}
	})

	t.Run("a prepared entry the store equals neither way is stale", func(t *testing.T) {
		e := settledOnce(t)
		e.crashWrite(t, AfterPrepare, func(entry *Entry) { entry.EvidenceBytes++ })
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-a"].OutputBytes++ })
		e.tick("2026-12-09T10:06:00Z")
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, string(rbrecord.StoreStale))
	})

	t.Run("a witnessed id with no store entry is fenced", func(t *testing.T) {
		e := settledOnce(t)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { delete(s.Envelopes, "renv-a") })
		e.restarted(t, rbrecord.Quarantined)
		s, w := e.m.docs(t)
		if _, ok := s.Fenced["renv-a"]; !ok || len(s.Fenced) != 1 || w.Envelopes["renv-a"].Quarantine != nil {
			t.Fatalf("fenced %v, witness %+v", s.Fenced, w.Envelopes["renv-a"])
		}
	})

	t.Run("a store entry with no witness entry is unwitnessed", func(t *testing.T) {
		e := settledOnce(t)
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) { delete(w.Envelopes, "renv-a") })
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, StoreUnwitnessed)
		if _, w := e.m.docs(t); w.Envelopes["renv-a"].Current != nil {
			t.Fatal("the startup witnessed the unwitnessed entry")
		}
	})

	t.Run("each step freezes with its reason", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			reason string
			// committed damage is written through the three-step write,
			// so the witness agrees with it.
			committed bool
			damage    func(*Entry)
		}{
			{"no store digest", BindingInvalid, false, func(entry *Entry) { entry.Digest = nil }},
			{"an envelope record that does not verify, witnessed", BindingInvalid, true, func(entry *Entry) {
				entry.Envelope = editReceipt(t, entry.Envelope, func(o map[string]any) { o["work_item"] = "work-item-2" })
			}},
			// D8, finding 8: the store's pin copy is not the witnessed one.
			{"a damaged owner_pin copy", string(rbrecord.StoreStale), false, func(entry *Entry) {
				entry.OwnerPin.KeyID = "SHA256:damaged"
			}},
			{"a damaged owner_pin, witnessed", BindingInvalid, true, func(entry *Entry) {
				entry.OwnerPin.KeyID = "SHA256:damaged"
			}},
			{"a forged receipt", string(rbrecord.LedgerBindingMismatch), true, func(entry *Entry) {
				entry.Receipts[0] = editReceipt(t, entry.Receipts[0], func(o map[string]any) { o["time"] = "2026-12-09T10:00:01Z" })
			}},
			{"a stale counter", string(rbrecord.StoreStale), false, corrupt},
			{"a dropped intent index entry, witnessed", StoreInconsistent, true, func(entry *Entry) {
				delete(entry.Intents, "intent-1")
			}},
			{"a stale counter, witnessed", StoreInconsistent, true, corrupt},
		} {
			t.Run(c.name, func(t *testing.T) {
				e := settledOnce(t)
				if c.committed {
					e.commit(t, "renv-a", c.damage)
				} else {
					e.change(t, func(s *StoreDoc, _ *WitnessDoc) { c.damage(s.Envelopes["renv-a"]) })
				}
				e.tick("2026-12-09T10:06:00Z")
				e.restarted(t, rbrecord.Quarantined)
				e.frozenWith(t, c.reason)
			})
		}
	})

	t.Run("damaged evidence of another type freezes and never panics", func(t *testing.T) {
		e := settledOnce(t)
		e.m.store = edit(t, e.m.store, func(o map[string]any) {
			at(o, "envelopes", "renv-a", "attempts", "att-1")["rev"] = "2"
		})
		e.restarted(t, rbrecord.Quarantined)
		e.frozenWith(t, string(rbrecord.StoreStale))
	})

	t.Run("a policy disagreement defers the checks to the step that restores agreement", func(t *testing.T) {
		e := settledOnce(t)
		s, _ := e.m.docs(t)
		config := s.Config
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
			corrupt(s.Envelopes["renv-a"])
			s.Config.Version = "restored-older"
		})
		if a := e.b.Restart(); a.Kind != "recovered" || code(a) != rbrecord.StoreStale || e.b.Down() || !e.b.Deferred() {
			t.Fatalf("startup %s %q (%v), deferred %v", a.Kind, code(a), a.Err, e.b.Deferred())
		}
		// Vector 70c's rule: an unwitnessed configuration never decides a
		// quarantine.
		if _, w := e.m.docs(t); w.Envelopes["renv-a"].Quarantine != nil {
			t.Fatal("a quarantine decided under a policy disagreement")
		}
		a := e.b.Operator(configChange(t, config))
		if a.Kind != "ok" || e.b.Down() || e.b.Deferred() {
			t.Fatalf("operator exit %s %q (%v)", a.Kind, code(a), a.Err)
		}
		e.frozenWith(t, string(rbrecord.StoreStale))
	})

	t.Run("a pending release waits on its row and writes nothing", func(t *testing.T) {
		e := settledOnce(t)
		state := e.stateOf(t)
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine = ptr(string(rbrecord.StoreStale))
			w.Envelopes["renv-a"].PendingRelease = &PendingRelease{OwnerRecord: "sha256:r", PlanDigest: "sha256:p",
				Final: state, Frozen: state}
		})
		e.notBuilt(t)
	})

	t.Run("an attempt to recover waits on its row and writes nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		e.tick("2026-12-09T10:05:00Z")
		e.notBuilt(t)
	})
}

// notBuilt requires a startup that stops at a later row's hook: it answers
// NotImplemented, stays down and writes nothing but the generation.
func (e *admitEnv) notBuilt(t *testing.T) {
	t.Helper()
	store := bytes.Clone(e.m.store)
	_, w := e.m.docs(t)
	a := e.b.Restart()
	if code(a) != NotImplemented || !errors.Is(a.Err, ErrNotImplemented) || !e.b.Down() {
		t.Fatalf("startup %+v, down %v", a, e.b.Down())
	}
	_, after := e.m.docs(t)
	w.Generation = after.Generation
	before, _ := w.Encode()
	if wire, _ := after.Encode(); !bytes.Equal(store, e.m.store) || !bytes.Equal(before, wire) {
		t.Fatal("an unfinished startup wrote")
	}
}
