package rbstate

import (
	"bytes"
	"encoding/json"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// The pending-release tests crash a release of renv-a (release_test.go)
// between the phases of its commit and restart the process, judging how the
// startup resolves the pending release the witness holds: completed,
// dropped or kept (formats.md section 7.4, "Startup with a pending
// release").

// crashedRelease quarantines renv-a, with one admitted attempt for the
// release to recover, and crashes its release at point. It answers the
// release record and the store as the release left it.
func crashedRelease(t *testing.T, point string) (*admitEnv, []byte, []byte) {
	t.Helper()
	e := newAdmitEnv(t, nil)
	e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
	e.quarantine(t, "STORE_STALE", corrupt)
	e.tick("2026-12-09T10:02:00Z")
	wire := sealRelease(t, e.k1, e.releaseRecord(t))
	e.m.crashAt = point
	crashed(t, func() { e.b.Release(wire) })
	e.b.Crash()
	e.pending(t)
	return e, wire, bytes.Clone(e.m.store)
}

// kept requires a startup that keeps the pending release p: the witness
// holds it as it was under the quarantine still in force, the store's copy
// follows the witness, and a release is refused RELEASE_PENDING with both
// domains unchanged.
func (e *admitEnv) kept(t *testing.T, p *PendingRelease, wire []byte) {
	t.Helper()
	e.restarted(t, rbrecord.Quarantined)
	got, we, _ := e.pendingRaw(t)
	if we.Quarantine == nil {
		t.Fatal("the quarantine is not in force")
	}
	if g, _ := canonical(got); !bytes.Equal(g, mustCanonical(t, p)) {
		t.Fatalf("the pending release changed: %+v", got)
	}
	e.frozenWith(t, string(rbrecord.StoreStale))
	e.refusedUnchanged(t, rbrecord.ReleasePending, func() Answer { return e.b.Release(wire) })
}

func mustCanonical(t *testing.T, v any) []byte {
	t.Helper()
	c, err := canonical(v)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRecoverRelease(t *testing.T) {
	t.Run("a store at the planned final state completes the witness commit", func(t *testing.T) {
		e, wire, _ := crashedRelease(t, AfterStore)
		p, final, _ := e.pending(t)
		_, w := e.m.docs(t)
		before := *w.Envelopes["renv-a"].Current
		e.restarted(t, "")
		s, w := e.m.docs(t)
		we := w.Envelopes["renv-a"]
		want := final.Summary
		want.Committed = true
		if we.Quarantine != nil || we.PendingRelease != nil || we.Retired != nil || we.Current == nil ||
			!bytes.Equal(mustCanonical(t, we.Current), mustCanonical(t, want)) || we.Previous == nil ||
			!SameSummary(*we.Previous, before) || s.Envelopes["renv-a"].Quarantined != nil {
			t.Fatalf("witness %+v after the completed release", we)
		}
		if we.Current.Plans[p.OwnerRecord] != p.PlanDigest {
			t.Fatal("the witness does not hold the plan digest")
		}
		// The identical record is now a replay of the committed release
		// (vector 59i).
		a := e.b.Release(wire)
		if a.Kind != "stored" || len(a.Returned) != 1 || a.Returned[0] != 1 {
			t.Fatalf("replay %s %q (%v) %v", a.Kind, code(a), a.Err, a.Returned)
		}
	})

	t.Run("a store at the frozen state drops the pending release", func(t *testing.T) {
		e, wire, _ := crashedRelease(t, AfterPrepare)
		_, w := e.m.docs(t)
		before := w.Envelopes["renv-a"]
		e.restarted(t, rbrecord.Quarantined)
		_, w = e.m.docs(t)
		we := w.Envelopes["renv-a"]
		if we.PendingRelease != nil || !SameSummary(*we.Current, *before.Current) ||
			w.LastTime == nil || *w.LastTime != e.m.now {
			t.Fatalf("witness %+v after the dropped release", we)
		}
		e.frozenWith(t, string(rbrecord.StoreStale))
		// The release applies again and resumes the recovery (vector 59h).
		e.released(t, e.b.Release(wire), wire, 1, "open", 2)
	})

	t.Run("a damaged store keeps it until the committed store returns", func(t *testing.T) {
		e, wire, committed := crashedRelease(t, AfterStore)
		p, _, _ := e.pending(t)
		for name, damage := range map[string]func(*Entry){
			"a counter": func(entry *Entry) { entry.Counters.Settled++ },
			"the plan truncated": func(entry *Entry) {
				plan := entry.ReleasePlans[p.OwnerRecord]
				plan.Receipts = plan.Receipts[:1]
				entry.ReleasePlans[p.OwnerRecord] = plan
			},
			"the plan removed": func(entry *Entry) { delete(entry.ReleasePlans, p.OwnerRecord) },
			"an attempt reset": func(entry *Entry) {
				a, _, _ := entry.Attempt("att-1")
				a.Phase, a.Receipts, a.Rev = PhaseAdmitted, []int64{}, 0
				entry.Attempts["att-1"] = Valid(*a)
			},
			"the recovery receipt removed": func(entry *Entry) {
				entry.Receipts = entry.Receipts[:len(entry.Receipts)-1]
			},
		} {
			t.Run(name, func(t *testing.T) {
				e.m.store = bytes.Clone(committed)
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { damage(s.Envelopes["renv-a"]) })
				e.kept(t, p, wire)
				// Kept on every startup.
				e.kept(t, p, wire)
			})
		}
		e.m.store = bytes.Clone(committed)
		e.restarted(t, "")
		if _, w := e.m.docs(t); w.Envelopes["renv-a"].PendingRelease != nil || w.Envelopes["renv-a"].Quarantine != nil {
			t.Fatal("the restored committed store did not complete the release")
		}
	})

	t.Run("a store at neither state keeps it", func(t *testing.T) {
		e, wire, frozen := crashedRelease(t, AfterPrepare)
		p, _, _ := e.pending(t)
		// A change to the frozen store that the frozen state commits: an
		// attempt's credential label (vector 59ad).
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
			a, _, _ := s.Envelopes["renv-a"].Attempt("att-1")
			a.Snapshot.KeyLabel = "flux-autotopup-test"
			s.Envelopes["renv-a"].Attempts["att-1"] = Valid(*a)
		})
		e.kept(t, p, wire)
		// The frozen store without its quarantine copy is not the frozen
		// state either; the startup then writes the copy back from the
		// witness and the next startup drops the release.
		e.m.store = bytes.Clone(frozen)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Envelopes["renv-a"].Quarantined = nil })
		e.kept(t, p, wire)
		e.restarted(t, rbrecord.Quarantined)
		if _, w := e.m.docs(t); w.Envelopes["renv-a"].PendingRelease != nil {
			t.Fatal("the frozen store with its copy restored did not drop the release")
		}
	})

	t.Run("pending evidence that does not match the store keeps it", func(t *testing.T) {
		for name, edit := range map[string]func(*PendingRelease){
			"another plan digest":  func(p *PendingRelease) { p.PlanDigest = "sha256:" + string(bytes.Repeat([]byte("0"), 64)) },
			"another owner record": func(p *PendingRelease) { p.OwnerRecord = "sha256:" + string(bytes.Repeat([]byte("0"), 64)) },
			"an unreadable final":  func(p *PendingRelease) { p.Final = json.RawMessage(`{}`) },
		} {
			t.Run(name, func(t *testing.T) {
				e, wire, _ := crashedRelease(t, AfterStore)
				e.change(t, func(_ *StoreDoc, w *WitnessDoc) { edit(w.Envelopes["renv-a"].PendingRelease) })
				p, _, _ := e.pendingRaw(t)
				e.kept(t, p, wire)
			})
		}
		e, wire, _ := crashedRelease(t, AfterPrepare)
		e.change(t, func(_ *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].PendingRelease.Frozen = json.RawMessage(`null`)
		})
		p, _, _ := e.pendingRaw(t)
		e.kept(t, p, wire)
	})
}

// pendingRaw reads the witness's pending release of renv-a without decoding
// its states, which may be damaged.
func (e *admitEnv) pendingRaw(t *testing.T) (*PendingRelease, *WitnessEntry, *WitnessDoc) {
	t.Helper()
	_, w := e.m.docs(t)
	we := w.Envelopes["renv-a"]
	if we.PendingRelease == nil {
		t.Fatal("no pending release")
	}
	return we.PendingRelease, we, w
}
