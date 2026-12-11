package rbstate

import (
	"bytes"
	"encoding/json"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// The job lookup tests read the job ids of renv-a's attempts (admit_test.go)
// with lookups signed by K1, the pin that accepted it.

// lookupRecord is an unsigned lookup of attempt with jobRef (nil for null).
func (e *admitEnv) lookupRecord(attempt string, jobRef *string) map[string]any {
	var ref any
	if jobRef != nil {
		ref = *jobRef
	}
	return map[string]any{"format": "render-job-lookup/1", "envelope": map[string]any{"id": "renv-a", "sha256": e.digest},
		"attempt_id": attempt, "job_ref": ref, "issued_at": e.m.now}
}

func (e *admitEnv) lookup(t *testing.T, o owner, r map[string]any) Answer {
	t.Helper()
	return e.b.JobLookup(o.sign(t, r, lookupNamespace, "sha512"))
}

// found checks a lookup answer and returns its lookup member.
func found(t *testing.T, a Answer) JobAnswer {
	t.Helper()
	if a.Kind != "lookup" || a.Code != nil || a.EnvelopeState == nil || len(a.Receipts)+len(a.Returned) != 0 {
		t.Fatalf("answer %s %q (%v)", a.Kind, code(a), a.Err)
	}
	var j JobAnswer
	d := json.NewDecoder(bytes.NewReader(a.Lookup))
	d.DisallowUnknownFields()
	if err := d.Decode(&j); err != nil {
		t.Fatal(err)
	}
	return j
}

// audited checks the audit log: its entries' sequences, and the witnessed
// audit head.
func (e *admitEnv) audited(t *testing.T, head int64, sequences ...int64) {
	t.Helper()
	s, w := e.m.docs(t)
	if w.Audit != head || len(s.Audit) != len(sequences) {
		t.Fatalf("audit head %d with %d entries, want %d with %v", w.Audit, len(s.Audit), head, sequences)
	}
	for i, raw := range s.Audit {
		var entry AuditEntry
		if err := json.Unmarshal(raw, &entry); err != nil || entry.Sequence != sequences[i] {
			t.Fatalf("audit entry %s: %v", raw, err)
		}
	}
}

func TestLookup(t *testing.T) {
	t.Run("the owner looks up a job id, audited", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.uncertainAttempt(t, "att-2", "intent-2", 2)
		ref := rbjson.ByteDigest([]byte("job-1"))
		e.tick("2026-12-09T11:00:00Z")
		wire := e.k1.sign(t, e.lookupRecord("att-1", &ref), lookupNamespace, "sha512")
		j := found(t, e.b.JobLookup(wire))
		if j.AttemptID != "att-1" || j.JobID == nil || *j.JobID != "job-1" || !j.Recorded || j.JobRef == nil ||
			*j.JobRef != ref || j.Vendor != "Black Forest Labs" || j.KeyLabel != "flux-prepaid-test" ||
			j.Terms.Source != "owner-declared" || j.AuditSequence != 1 || j.EnvelopeSHA256 != e.digest {
			t.Fatalf("lookup %+v", j)
		}
		e.audited(t, 1, 1)
		s, w := e.m.docs(t)
		var entry AuditEntry
		if err := json.Unmarshal(s.Audit[0], &entry); err != nil || entry.Time != e.m.now || entry.Kind != "job-lookup" ||
			entry.AttemptID != "att-1" || entry.By != e.k1.pin.KeyID || entry.RequestSHA256 != recordDigest(t, wire) ||
			entry.JobRef == nil || *entry.JobRef != ref || entry.EnvelopeSHA256 != e.digest {
			t.Fatalf("audit entry %+v: %v", entry, err)
		}
		if *w.LastTime != e.m.now || *s.LastTime != e.m.now {
			t.Fatal("the audit write did not raise the clock floor")
		}
		// An attempt with no job id answers recorded false.
		e.tick("2026-12-09T11:01:00Z")
		j = found(t, e.lookup(t, e.k1, e.lookupRecord("att-2", nil)))
		if j.JobID != nil || j.Recorded || j.JobRef != nil || j.AuditSequence != 2 {
			t.Fatalf("lookup %+v", j)
		}
		e.audited(t, 2, 1, 2)
	})

	t.Run("refusals write no audit entry", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		ref := rbjson.ByteDigest([]byte("job-1"))
		other := rbjson.ByteDigest([]byte("job-2"))
		good := e.lookupRecord("att-1", &ref)
		for _, c := range []struct {
			name   string
			code   rbrecord.Code
			record func() []byte
		}{
			{"not a record", rbrecord.Malformed, func() []byte { return []byte(`{}`) }},
			{"another namespace", rbrecord.OwnerNamespace, func() []byte { return e.k1.sign(t, good, reconcileNamespace, "sha512") }},
			{"another owner key", rbrecord.OwnerKey, func() []byte { return e.k2.sign(t, good, lookupNamespace, "sha512") }},
			{"another job_ref", rbrecord.JobRefMismatch, func() []byte {
				return e.k1.sign(t, e.lookupRecord("att-1", &other), lookupNamespace, "sha512")
			}},
			{"a null job_ref for a recorded job", rbrecord.JobRefMismatch, func() []byte {
				return e.k1.sign(t, e.lookupRecord("att-1", nil), lookupNamespace, "sha512")
			}},
			{"an unknown attempt", rbrecord.AttemptUnknown, func() []byte {
				return e.k1.sign(t, e.lookupRecord("att-9", nil), lookupNamespace, "sha512")
			}},
			{"another envelope digest", rbrecord.EnvelopeDigestMismatch, func() []byte {
				r := e.lookupRecord("att-1", &ref)
				r["envelope"].(map[string]any)["sha256"] = other
				return e.k1.sign(t, r, lookupNamespace, "sha512")
			}},
		} {
			e.refusedUnchanged(t, c.code, func() Answer { return e.b.JobLookup(c.record()) })
		}
		e.tick("2026-12-09T09:59:00Z")
		e.refusedUnchanged(t, rbrecord.ClockRollback, func() Answer { return e.lookup(t, e.k1, good) })
		e.audited(t, 0)
	})

	t.Run("only the witnessed job id is read", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		forged := rbjson.ByteDigest([]byte("job-forged"))
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) {
			c := s.Envelopes["renv-a"].Attempts["att-1"]
			c.Value.JobID = ptr("job-forged")
			s.Envelopes["renv-a"].Attempts["att-1"] = c
		})
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.lookup(t, e.k1, e.lookupRecord("att-1", &forged)) })

		// A receipt that does not carry this broker's signature.
		e = newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		ref := rbjson.ByteDigest([]byte("job-1"))
		e.commit(t, "renv-a", func(en *Entry) {
			en.Receipts[0] = bytes.Replace(en.Receipts[0], []byte(`"time":"2026-12-09T10:00:00Z"`), []byte(`"time":"2026-12-09T10:00:01Z"`), 1)
		})
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.lookup(t, e.k1, e.lookupRecord("att-1", &ref)) })

		// A policy disagreement refuses the read.
		e = newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Limits.HistoryPage++ })
		e.refusedUnchanged(t, rbrecord.StoreStale, func() Answer { return e.lookup(t, e.k1, e.lookupRecord("att-1", &ref)) })
	})

	t.Run("a quarantined envelope is still read", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE")
			s.Envelopes["renv-a"].Quarantined = ptr("STORE_STALE")
		})
		ref := rbjson.ByteDigest([]byte("job-1"))
		if j := found(t, e.lookup(t, e.k1, e.lookupRecord("att-1", &ref))); j.AuditSequence != 1 {
			t.Fatalf("lookup %+v", j)
		}
	})

	t.Run("a restored store never repeats an audit sequence", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		ref := rbjson.ByteDigest([]byte("job-1"))
		earlier := bytes.Clone(e.m.store)
		found(t, e.lookup(t, e.k1, e.lookupRecord("att-1", &ref)))
		e.m.store = earlier
		e.tick("2026-12-09T10:01:00Z")
		if j := found(t, e.lookup(t, e.k1, e.lookupRecord("att-1", &ref))); j.AuditSequence != 2 {
			t.Fatalf("lookup %+v", j)
		}
		e.audited(t, 2, 2)
	})

	t.Run("the accepting pin decides after a rotation", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		timedOut(t, e, "job-1")
		e.configure(t, func(c *Config) { c.OwnerPin = e.k2.pin })
		ref := rbjson.ByteDigest([]byte("job-1"))
		e.refusedUnchanged(t, rbrecord.OwnerKey, func() Answer { return e.lookup(t, e.k2, e.lookupRecord("att-1", &ref)) })
		found(t, e.lookup(t, e.k1, e.lookupRecord("att-1", &ref)))
	})
}
