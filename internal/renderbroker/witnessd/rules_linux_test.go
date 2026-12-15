package witnessd

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/diskstore"
	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbstate"
)

// A peer on the broker's account forges a change that would erase witnessed
// spend or bind another live successor. Every forged change is refused, and
// the witness's journal and document stay as they were. Each case runs its
// steps in order: the steps before the last are changes rbstate makes and
// pass; the last is the forged one.
func TestWitnessRefusesForgedSummaries(t *testing.T) {
	t.Run("receipt evidence", testReceiptEvidence)
	t.Run("before genesis", func(t *testing.T) {
		dir := newState(t)
		w := openWitness(t, dir)
		refusedPrepare(t, dir, w, genesis().wire(t), rbstate.Evidence{})
	})
	// renv-a has spent: 2 calls, 1 unit reserved and 10 settled, with a stop
	// at its receipt 2, a stop notice and a release plan.
	spent := func(seq int64, committed bool) *rbstate.Summary {
		return changed(counted(summary(seq, committed), 2, 1, 10), func(s *rbstate.Summary) {
			s.Stops = []rbstate.Pair{{Sequence: 2, Value: "UNCERTAIN"}}
			s.Notices = map[string]int64{hash("notice"): 2}
			s.Plans = map[string]string{hash("owner record"): hash("plan")}
		})
	}
	committed := spent(3, true)
	base := genesis().
		with("renv-a", &rbstate.WitnessEntry{Current: committed, Previous: spent(2, true)}).
		// renv-b holds a prepared summary only: a registration not yet
		// committed.
		with("renv-b", &rbstate.WitnessEntry{Current: summary(0, false)}).
		// renv-q is quarantined with spend.
		with("renv-q", &rbstate.WitnessEntry{Current: counted(summary(1, true), 1, 0, 5), Quarantine: ptr("STORE_STALE")}).
		// renv-v is quarantined, and the owner record of pendingOf already
		// has a witnessed plan on it.
		with("renv-v", &rbstate.WitnessEntry{Current: planned(summary(1, true)), Quarantine: ptr("STORE_STALE")}).
		// renv-r is retired by renv-s, which is live: it has a receipt.
		with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-s")}).
		with("renv-s", &rbstate.WitnessEntry{Current: summary(1, true)}).
		// renv-p is retired by renv-z, which is stranded.
		with("renv-p", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-z")}).
		with("renv-z", &rbstate.WitnessEntry{Current: summary(0, true), Quarantine: ptr(rbstate.StoreMissingEnvelope)})
	// renv-x is quarantined, and renv-w is quarantined with a release
	// pending.
	base = base.
		with("renv-x", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE")}).
		with("renv-w", &rbstate.WitnessEntry{Current: counted(summary(1, true), 1, 0, 5), Quarantine: ptr("STORE_STALE"),
			PendingRelease: pendingOf(t, planned(counted(summary(2, false), 1, 0, 5)))})
	base.last = "2026-12-09T10:00:00Z"

	// released is renv-q's genuine final summary for pendingOf's release:
	// its OWNER_RELEASED receipt appended and its plan recorded.
	released := planned(counted(summary(2, false), 1, 0, 5))
	quarantinedQ := func(final *rbstate.Summary) *rbstate.WitnessEntry {
		return &rbstate.WitnessEntry{Current: counted(summary(1, true), 1, 0, 5), Quarantine: ptr("STORE_STALE"),
			PendingRelease: pendingOf(t, final)}
	}

	// prepared is a genuine next summary of renv-a: one more receipt, one
	// more call settled.
	prepared := changed(spent(4, false), func(s *rbstate.Summary) { s.Counters.Calls, s.Counters.Settled = 3, 14 })
	ev := summaryEvidence(t, "renv-a", committed.Head, prepared)
	releaseProof := releaseEvidence(t, "renv-q", base.envelopes["renv-q"].Current.Head, released)
	reset := func(s *rbstate.Summary) *rbstate.Summary { return counted(s, 0, 0, 0) }
	otherSHA := func(s *rbstate.Summary) *rbstate.Summary {
		return changed(s, func(s *rbstate.Summary) { s.Head.SHA256 = hash("forged receipt") })
	}
	entry := func(current, previous *rbstate.Summary) *rbstate.WitnessEntry {
		return &rbstate.WitnessEntry{Current: current, Previous: previous}
	}
	// successorU is renv-u, a new successor's committed entry.
	successorU := entry(summary(0, true), nil)
	retiredBy := func(we *rbstate.WitnessEntry, by string) *rbstate.WitnessEntry {
		c := *we
		c.Retired = ptr(by)
		return &c
	}
	quarantinedX := &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE")}
	type step struct {
		kind string
		next docOf
	}
	prepare := func(d docOf) step { return step{MarkPrepare, d} }
	commit := func(d docOf) step { return step{MarkCommit, d} }

	cases := []struct {
		name  string
		steps []step
		want  error
	}{
		{"same sequence, another receipt sha, committed",
			[]step{prepare(base.with("renv-a", entry(otherSHA(committed), spent(2, true))))}, ErrHistory},
		{"same sequence, another receipt sha, prepared",
			[]step{prepare(base.with("renv-a", entry(otherSHA(spent(3, false)), committed)))}, ErrHistory},
		{"settled reset at the same sequence",
			[]step{prepare(base.with("renv-a", entry(changed(committed, func(s *rbstate.Summary) { s.Counters.Settled = 0 }), spent(2, true))))}, ErrHistory},
		{"counters reset at the same sequence, prepared",
			[]step{prepare(base.with("renv-a", entry(reset(spent(3, false)), committed)))}, ErrHistory},
		{"counters reset at a higher sequence, committed",
			[]step{prepare(base.with("renv-a", entry(reset(spent(4, true)), committed)))}, ErrHistory},
		{"counters reset at a higher sequence, prepared",
			[]step{prepare(base.with("renv-a", entry(reset(spent(4, false)), committed)))}, ErrHistory},
		{"a prepare marked committed",
			[]step{prepare(base.with("renv-a", entry(changed(prepared, func(s *rbstate.Summary) { s.Committed = true }), committed)))}, ErrHistory},
		{"a new envelope's prepare marked committed",
			[]step{prepare(base.with("renv-n", entry(summary(0, true), nil)))}, ErrHistory},
		{"two steps: a forged prepared summary with a forged previous one",
			[]step{prepare(base.with("renv-a", entry(reset(spent(4, false)), reset(spent(3, true)))))}, ErrHistory},
		{"two steps: a genuine prepare, then a commit that resets",
			[]step{prepare(base.with("renv-a", entry(prepared, committed))),
				commit(base.with("renv-a", entry(reset(spent(4, true)), committed)))}, ErrNotCommit},
		{"two steps: a genuine prepare, then a prepare that commits it reset",
			[]step{prepare(base.with("renv-a", entry(prepared, committed))),
				prepare(base.with("renv-a", entry(reset(spent(4, true)), committed)))}, ErrHistory},
		{"previous forged with less spent",
			[]step{prepare(base.with("renv-a", entry(prepared, reset(spent(3, true)))))}, ErrHistory},
		{"previous forged with another entry",
			[]step{prepare(base.with("renv-a", entry(prepared, changed(committed, func(s *rbstate.Summary) { s.Entry = hash("forged entry") }))))}, ErrHistory},
		{"previous dropped under a prepared summary",
			[]step{prepare(base.with("renv-a", entry(prepared, nil)))}, ErrHistory},
		{"previous not committed under a prepared summary",
			[]step{prepare(base.with("renv-a", entry(prepared, spent(3, false))))}, ErrHistory},
		{"committed previous replaced",
			[]step{prepare(base.with("renv-a", entry(committed, spent(1, true))))}, ErrHistory},
		{"a stop lifted with no new receipt",
			[]step{prepare(base.with("renv-a", entry(changed(spent(3, false), func(s *rbstate.Summary) { s.Stops = []rbstate.Pair{} }), committed)))}, ErrHistory},
		{"a reservation released with no new receipt",
			[]step{prepare(base.with("renv-a", entry(changed(spent(3, false), func(s *rbstate.Summary) { s.Counters.ReservedOpen = 0 }), committed)))}, ErrHistory},
		{"a release plan dropped",
			[]step{prepare(base.with("renv-a", entry(changed(prepared, func(s *rbstate.Summary) { s.Plans = map[string]string{} }), committed)))}, ErrHistory},
		{"a stop notice dropped",
			[]step{prepare(base.with("renv-a", entry(changed(prepared, func(s *rbstate.Summary) { s.Notices = map[string]int64{} }), committed)))}, ErrHistory},
		{"another envelope record",
			[]step{prepare(base.with("renv-a", entry(changed(prepared, func(s *rbstate.Summary) { s.Digest = hash("other envelope") }), committed)))}, ErrHistory},
		{"a commit that follows no prepare",
			[]step{commit(base.with("renv-b", entry(summary(0, true), nil)))}, ErrNotCommit},
		{"a release pending on an envelope not quarantined",
			[]step{prepare(base.with("renv-a", &rbstate.WitnessEntry{Current: committed, Previous: spent(2, true),
				PendingRelease: pendingOf(t, prepared)}))}, ErrHistory},
		{"a release whose final summary resets the counters",
			[]step{prepare(base.with("renv-q", &rbstate.WitnessEntry{Current: counted(summary(1, true), 1, 0, 5),
				Quarantine: ptr("STORE_STALE"), PendingRelease: pendingOf(t, summary(2, false))}))}, ErrHistory},
		{"a release whose final summary has no new receipt",
			[]step{prepare(base.with("renv-q", quarantinedQ(planned(counted(summary(1, false), 1, 0, 5)))))}, ErrHistory},
		{"a release whose final summary records no plan",
			[]step{prepare(base.with("renv-q", quarantinedQ(counted(summary(2, false), 1, 0, 5))))}, ErrHistory},
		{"a release whose final summary records another plan",
			[]step{prepare(base.with("renv-q", quarantinedQ(changed(released, func(s *rbstate.Summary) {
				s.Plans[hash("owner record")] = hash("other plan")
			}))))}, ErrHistory},
		{"a release under an owner record the witness has planned",
			[]step{prepare(base.with("renv-v", &rbstate.WitnessEntry{Current: planned(summary(1, true)),
				Quarantine: ptr("STORE_STALE"), PendingRelease: pendingOf(t, planned(summary(2, false)))}))}, ErrHistory},
		{"a quarantine lifted with a committed summary that is no release's",
			[]step{prepare(base.with("renv-q", entry(counted(summary(2, true), 1, 0, 5), counted(summary(1, true), 1, 0, 5))))}, ErrHistory},
		{"a live successor replaced",
			[]step{prepare(base.
				with("renv-r", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-u")}).
				with("renv-s", &rbstate.WitnessEntry{Current: summary(1, true), Retired: ptr("renv-u")}).
				with("renv-u", entry(summary(0, true), nil)))}, ErrHistory},
		{"a stranded successor replaced but not retired",
			[]step{prepare(base.
				with("renv-p", &rbstate.WitnessEntry{Current: summary(1, true), Quarantine: ptr("STORE_STALE"), Retired: ptr("renv-u")}).
				with("renv-u", entry(summary(0, true), nil)))}, ErrHistory},
		{"a retirement of an envelope the witness does not quarantine",
			[]step{prepare(base.
				with("renv-a", retiredBy(base.envelopes["renv-a"], "renv-u")).
				with("renv-u", successorU))}, ErrHistory},
		{"a retirement of an envelope with a release pending",
			[]step{prepare(base.
				with("renv-w", retiredBy(base.envelopes["renv-w"], "renv-u")).
				with("renv-u", successorU))}, ErrHistory},
		{"a retirement that records a pending release at once",
			[]step{prepare(base.
				with("renv-q", retiredBy(quarantinedQ(released), "renv-u")).
				with("renv-u", successorU))}, ErrHistory},
		{"one successor retires two predecessors",
			[]step{prepare(base.
				with("renv-q", retiredBy(base.envelopes["renv-q"], "renv-u")).
				with("renv-x", retiredBy(quarantinedX, "renv-u")).
				with("renv-u", successorU))}, ErrHistory},
		{"one successor retires a stranded successor that is not its predecessor's",
			[]step{prepare(base.
				with("renv-q", retiredBy(base.envelopes["renv-q"], "renv-u")).
				with("renv-z", retiredBy(base.envelopes["renv-z"], "renv-u")).
				with("renv-u", successorU))}, ErrHistory},
		{"a retirement by an envelope the change does not commit",
			[]step{prepare(base.
				with("renv-a", &rbstate.WitnessEntry{Current: committed, Previous: spent(2, true), Retired: ptr("renv-u")}).
				with("renv-u", entry(summary(0, false), nil)))}, ErrHistory},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, w := seeded(t, base)
			seq := int64(2)
			for i, s := range c.steps {
				last := i == len(c.steps)-1
				journal, _ := os.ReadFile(filepath.Join(dir, JournalName))
				before, _ := w.Read(0)
				var err error
				if s.kind == MarkCommit {
					_, err = w.Commit(seq, s.next.wire(t))
				} else {
					var evidence rbstate.Evidence
					if s.next.envelopes["renv-a"].Current == prepared {
						evidence = ev
					}
					// Give each proposed binding an authentic signed successor.
					// The proposal must fail on the retirement it tries to make.
					if successor := s.next.envelopes["renv-u"]; successor != nil {
						for _, pred := range []string{"renv-r", "renv-p", "renv-q", "renv-w", "renv-a"} {
							bound := s.next.envelopes[pred].Retired
							if bound != nil && *bound == "renv-u" {
								evidence = registrationEvidence(t, "renv-u", successor.Current, pred, base.envelopes[pred].Current)
								break
							}
						}
					}
					_, err = w.Prepare(seq, s.next.wire(t), evidence)
				}
				if !last {
					if err != nil {
						t.Fatalf("step %d, a change rbstate makes: %v", i, err)
					}
					seq++
					continue
				}
				if !errors.Is(err, c.want) {
					t.Fatalf("the forged change: %v, want %v", err, c.want)
				}
				t.Logf("refused: %v", err)
				after, _ := os.ReadFile(filepath.Join(dir, JournalName))
				now, err := w.Read(0)
				if err != nil || now.Seq != seq || !bytes.Equal(now.Witness, before.Witness) || !bytes.Equal(journal, after) {
					t.Fatalf("a refused change wrote: %+v %v", now, err)
				}
			}
		})
	}

	// The witness that refused every forged change still takes the genuine
	// one: the prepare and the commit of renv-a's next summary.
	t.Run("genuine", func(t *testing.T) {
		_, w := seeded(t, base)
		if _, err := w.Prepare(2, base.with("renv-a", entry(prepared, committed)).wire(t), ev); err != nil {
			t.Fatal(err)
		}
		flipped := changed(prepared, func(s *rbstate.Summary) { s.Committed = true })
		if _, err := w.Commit(3, base.with("renv-a", entry(flipped, committed)).wire(t)); err != nil {
			t.Fatal(err)
		}
	})

	// And the two bindings commitSuccessor makes: a successor that retires
	// its quarantined predecessor, and one that replaces the predecessor's
	// stranded successor and retires both.
	t.Run("genuine successor", func(t *testing.T) {
		_, w := seeded(t, base)
		reg := registrationEvidence(t, "renv-u", successorU.Current, "renv-q", base.envelopes["renv-q"].Current)
		if _, err := w.Prepare(2, base.with("renv-q", retiredBy(base.envelopes["renv-q"], "renv-u")).
			with("renv-u", successorU).wire(t), reg); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("genuine replacement of a stranded successor", func(t *testing.T) {
		_, w := seeded(t, base)
		reg := registrationEvidence(t, "renv-u", successorU.Current, "renv-p", base.envelopes["renv-p"].Current)
		if _, err := w.Prepare(2, base.with("renv-p", retiredBy(base.envelopes["renv-p"], "renv-u")).
			with("renv-z", retiredBy(base.envelopes["renv-z"], "renv-u")).
			with("renv-u", successorU).wire(t), reg); err != nil {
			t.Fatal(err)
		}
	})

	// And a release's phase 1 on renv-q, its final summary planned.
	t.Run("genuine release", func(t *testing.T) {
		_, w := seeded(t, base)
		if _, err := w.Prepare(2, base.with("renv-q", quarantinedQ(released)).wire(t), releaseProof); err != nil {
			t.Fatal(err)
		}
	})
}

// The vector corpus specifies the signed inputs separately from the
// broker's proposed envelope and head. Keys are generated for each run.
type ownerVector struct {
	Case      string              `json:"case"`
	Signer    string              `json:"signer"`
	Envelope  rbrecord.Identifier `json:"signed_envelope"`
	Sequence  rbrecord.Positive   `json:"signed_sequence"`
	Alter     bool                `json:"alter_after_signing"`
	Reconcile string              `json:"current"`
	Release   string              `json:"pending release"`
}

// Both prepare paths start from a committed stop. Each refusal is compared
// with the state on disk before the call. The final, valid reconciliation
// shows that the same witness can still accept the signed extension.
func testReceiptEvidence(t *testing.T) {
	const id = "renv-a"
	base := counted(summary(2, true), 2, 8, 4)
	base.Stops = []rbstate.Pair{{Sequence: 2, Value: string(rbrecord.QargiStop)}}
	current := &rbstate.WitnessEntry{Current: base, Quarantine: ptr("STORE_STALE")}
	start := genesis().with(id, current).with("renv-b", &rbstate.WitnessEntry{Current: summary(0, true)})
	data, err := os.ReadFile("../rbvector/testdata/witness-owner-records.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []ownerVector
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors) != 4 {
		t.Fatalf("owner vectors: %d, %v", len(vectors), err)
	}
	cases := make(map[string]ownerVector)
	var names []string
	for _, v := range vectors {
		cases[v.Case] = v
		names = append(names, v.Case)
	}
	for _, kind := range []string{"current", "replace prepared", "pending release"} {
		t.Run(kind, func(t *testing.T) {
			current := *current
			if kind != "pending release" {
				current.Quarantine = nil
			}
			if kind == "replace prepared" {
				current.Previous = base
				current.Current = changed(base, func(s *rbstate.Summary) {
					s.Committed = false
					s.Head.Sequence++
				})
				summaryEvidence(t, id, base.Head, current.Current)
			}
			start := start.with(id, &current)
			dir, w := seeded(t, start)
			proposal := func(s *rbstate.Summary, release string) []byte {
				entry := current
				if kind == "pending release" {
					s.Plans = map[string]string{release: hash("plan")}
					entry.PendingRelease = pendingOf(t, s)
				} else {
					entry.Previous, entry.Current = base, s
				}
				return start.with(id, &entry).wire(t)
			}
			refusals := slices.Clone(names)
			if kind == "pending release" {
				refusals = append(refusals, "different signed counters", "different pending record")
			}
			for _, name := range append(refusals, "wrong accepting pin", "missing receipt", "extra receipt", "previous digest", "envelope id", "envelope digest",
				"sequence gap", "last digest", "cumulative", "stop lifted", "missing owner", "wrong owner digest", "another key",
				"altered signature", "noncanonical receipt", "broken interior link", "unchanged envelope", "unused owner", "valid extension") {
				t.Run(name, func(t *testing.T) {
					s := counted(summary(3, false), 2, 8, 4)
					s.Stops = base.Stops
					r := receiptBase(id, base.Head, s)
					signingKey := ownerKey
					expected := ""
					envelope, signedHead := r.Envelope, *wireHead(base.Head)
					v, vector := cases[name]
					if vector {
						envelope.ID, signedHead.Sequence = v.Envelope, v.Sequence
						if signedHead.Sequence != rbrecord.Positive(base.Head.Sequence) {
							signedHead.SHA256 = rbrecord.Digest(hash("later receipt"))
						}
						if v.Signer == "other" {
							signingKey = newOwnerKey()
						}
						expected = v.Reconcile
						if kind == "pending release" {
							expected = v.Release
						}
					}
					if name == "wrong accepting pin" {
						expected = "STORE_STALE"
					}
					evidence := rbrecord.Evidence{Kind: "owner-review", Reference: "test", SHA256: rbrecord.Digest(hash("review"))}
					var record rbrecord.Record
					if kind == "pending release" {
						counters := base.Counters
						if name == "different signed counters" {
							counters.ReservedOpen++
							expected = "RELEASE_COUNTERS_MISMATCH"
						}
						record = rbrecord.Release{Format: "render-release/1", Envelope: envelope, Head: &signedHead, Counters: counters, IssuedAt: r.Time, Evidence: evidence}
						r.Kind, r.Code = "release", ptr(rbrecord.OwnerReleased)
					} else {
						record = rbrecord.Reconcile{Format: "render-reconcile/1", Envelope: envelope, Head: signedHead,
							IssuedAt: r.Time, Evidence: evidence, Decision: rbrecord.Decision{ReopenStop: &rbrecord.StopRef{Code: rbrecord.QargiStop, Sequence: 2}}}
						s.Stops = []rbstate.Pair{}
						r.Kind, r.Code, r.EnvelopeState = "reconcile", ptr(rbrecord.OwnerReopened), "open"
					}
					owner := signOwner(t, record, signingKey)
					if v.Alter {
						// Alter only the authenticated content, then have the broker
						// sign its receipt over the digest of the altered record.
						owner = bytes.Replace(owner, []byte(`"reference":"test"`), []byte(`"reference":"changed"`), 1)
					}
					d, err := rbjson.RecordDigest(owner)
					if err != nil {
						t.Fatal(err)
					}
					r.OwnerRecordSHA256 = ptr(rbrecord.Digest(d))
					key := fixtureKey
					switch name {
					case "previous digest":
						r.PreviousSHA256 = ptr(rbrecord.Digest(hash("other")))
					case "envelope id":
						r.Envelope.ID = "renv-b"
					case "envelope digest":
						r.Envelope.SHA256 = rbrecord.Digest(hash("other"))
					case "sequence gap":
						r.Sequence++
					case "another key":
						key = newOwnerKey()
					}
					ev := signEvidence(t, id, s, r, key, owner)
					switch name {
					case "missing receipt":
						ev = rbstate.Evidence{}
					case "extra receipt":
						ev.Receipts[id] = append(ev.Receipts[id], ev.Receipts[id][0])
					case "last digest":
						s.Head.SHA256 = hash("wrong head")
					case "cumulative":
						s.Counters.ReservedOpen++
					case "stop lifted":
						if len(s.Stops) == 0 {
							s.Stops = base.Stops
						} else {
							s.Stops = []rbstate.Pair{}
						}
					case "missing owner":
						ev.OwnerRecords = nil
					case "wrong owner digest":
						ev.OwnerRecords[string(*r.OwnerRecordSHA256)] = json.RawMessage(`{}`)
					case "altered signature":
						var signed rbrecord.Receipt
						if err := json.Unmarshal(ev.Receipts[id][0], &signed); err != nil {
							t.Fatal(err)
						}
						signed.Signature.Value = fixtureSignatureOfOtherMessage(t)
						raw, err := rbrecord.Encode(signed)
						if err != nil {
							t.Fatal(err)
						}
						ev.Receipts[id][0] = raw
					case "broken interior link", "valid extension":
						if kind != "pending release" && name == "valid extension" {
							break
						}
						next := changed(s, func(n *rbstate.Summary) { n.Head.Sequence++ })
						suffix := summaryEvidence(t, id, s.Head, next)
						if name == "broken interior link" {
							last, record := receiptFor(t, id, s.Head, next)
							last.PreviousSHA256 = ptr(rbrecord.Digest(hash("unrelated receipt")))
							suffix = signEvidence(t, id, next, last, fixtureKey, record)
						}
						ev.Receipts[id] = append(ev.Receipts[id], suffix.Receipts[id]...)
						maps.Copy(ev.OwnerRecords, suffix.OwnerRecords)
						s = next
					case "noncanonical receipt":
						ev.Receipts[id][0] = append(ev.Receipts[id][0], ' ')
					case "unchanged envelope":
						ev.Receipts["renv-b"] = ev.Receipts[id]
					case "unused owner":
						ev.OwnerRecords[hash("{}")] = json.RawMessage(`{}`)
					}
					planRecord := string(*r.OwnerRecordSHA256)
					if name == "different pending record" {
						planRecord = hash("different release")
						expected = "OWNER_SIGNATURE"
					}
					wire := proposal(s, planRecord)
					if name == "wrong accepting pin" {
						doc, err := rbstate.ParseWitness(wire)
						if err != nil {
							t.Fatal(err)
						}
						doc.Envelopes[id].OwnerPin = pinFor(newOwnerKey())
						wire, err = doc.Encode()
						if err != nil {
							t.Fatal(err)
						}
					}
					if name == "valid extension" {
						if _, err := w.Prepare(2, wire, ev); err != nil {
							t.Fatal(err)
						}
						if err := w.Close(); err != nil {
							t.Fatal(err)
						}
						w = openWitness(t, dir)
						final := current
						final.Previous, final.Current = base, marked(s)
						if kind == "pending release" {
							final.Quarantine = nil
							_, err = w.Prepare(3, start.with(id, &final).wire(t), rbstate.Evidence{})
						} else {
							_, err = w.Commit(3, start.with(id, &final).wire(t))
						}
						if err != nil {
							t.Fatal(err)
						}
						if err := w.Close(); err != nil {
							t.Fatal(err)
						}
						w = openWitness(t, dir)
						st, err := w.Read(0)
						if err != nil || st.Seq != 4 || !bytes.Equal(st.Witness, start.with(id, &final).wire(t)) {
							t.Fatalf("reload: %v, sequence %d", err, st.Seq)
						}
						return
					}
					err = refusedPrepare(t, dir, w, wire, ev)
					if expected != "" && !strings.Contains(err.Error(), expected) {
						t.Fatalf("refused with %v, want %s", err, expected)
					}
				})
			}
		})
	}
}

func fixtureSignatureOfOtherMessage(t *testing.T) string {
	t.Helper()
	sig, err := fixtureKey.Sign([]byte("different bytes"))
	if err != nil {
		t.Fatal(err)
	}
	return sig.Value
}

func refusedPrepare(t *testing.T, dir string, w *Witness, wire []byte, ev rbstate.Evidence) error {
	t.Helper()
	read := func() ([]byte, []byte) {
		j, err := os.ReadFile(filepath.Join(dir, JournalName))
		if err != nil {
			t.Fatal(err)
		}
		doc, err := w.doc.LoadWitness()
		if err != nil && !errors.Is(err, diskstore.ErrEmpty) {
			t.Fatal(err)
		}
		return j, doc
	}
	j, before := read()
	seq := w.journal.seq()
	_, err := w.Prepare(seq, wire, ev)
	if !errors.Is(err, ErrHistory) {
		t.Fatalf("prepare: %v, want ErrHistory", err)
	}
	after, doc := read()
	if !bytes.Equal(j, after) || !bytes.Equal(before, doc) {
		t.Fatal("refused prepare changed the journal or document")
	}
	return err
}
