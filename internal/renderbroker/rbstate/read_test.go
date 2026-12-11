package rbstate

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbrecord"
)

// receipts reads renv-a's history from sequence from.
func (e *admitEnv) receipts(t *testing.T, from int64) Answer {
	t.Helper()
	return e.b.Receipts(e.gateRequest(t, "render-receipts/1", map[string]any{"from_sequence": from}))
}

// output reads slot of attempt on renv-a.
func (e *admitEnv) output(t *testing.T, attempt, slot string) Answer {
	t.Helper()
	return e.b.Output(e.gateRequest(t, "render-output/1", map[string]any{"attempt_id": attempt, "slot": slot}))
}

// delivered launches att-1, which settles with outputPNG published in slot
// intent-1-image-1 by receipt 1.
func delivered(t *testing.T, e *admitEnv) {
	t.Helper()
	e.m.transport.script(submitted("job-1"), ready("job-1", resultURL), fetched("image/png", outputPNG))
	e.provided(t, e.send(t, "att-1", "intent-1", nil, false), 1, "", "settled", "open")
}

// history requires a history answer returning exactly the stored receipts
// returned, with next_sequence more (0 for none).
func (e *admitEnv) history(t *testing.T, a Answer, more int64, returned ...int64) {
	t.Helper()
	answers(t, a, "history", "", returned, more, envelopeState(e.entry(t)))
	if a.History == nil || len(a.History) != len(returned) {
		t.Fatalf("history %d receipts, want %d", len(a.History), len(returned))
	}
	for i, sequence := range returned {
		if !bytes.Equal(a.History[i], e.entry(t).Receipts[sequence-1]) {
			t.Fatalf("history %d is not the stored receipt %d", i, sequence)
		}
	}
}

// served requires the output of slot: the stored bytes with the publishing
// receipt's metadata.
func served(t *testing.T, a Answer, slot string, data []byte) {
	t.Helper()
	if a.Kind != "output" || a.Code != nil || len(a.Receipts)+len(a.Returned) > 0 {
		t.Fatalf("answer %s %q (%v)", a.Kind, code(a), a.Err)
	}
	var got map[string]any
	if err := json.Unmarshal(a.Output, &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"slot": slot, "media_type": "image/png", "sha256": rbjson.ByteDigest(data),
		"size": float64(len(data)), "body_b64": base64.StdEncoding.EncodeToString(data)}
	if len(got) != len(want) {
		t.Fatalf("output %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("output %s = %v, want %v", k, got[k], v)
		}
	}
}

func TestRead(t *testing.T) {
	t.Run("history pages from a sequence", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		for _, id := range []string{"att-2", "att-3"} {
			e.m.transport.script(submitted("job-"+id), step{err: ErrWallClock})
			e.send(t, id, "intent-"+id, nil, false)
		}
		e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), 0, 1, 2, 3)
		e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 3) }), 0, 3)
		e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 4) }), 0)
		e.configure(t, func(c *Config) { c.Limits.HistoryPage = 2 })
		e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), 3, 1, 2)
	})

	t.Run("an output is served from its publishing receipt", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		for range 2 {
			served(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-1") }), "intent-1-image-1", outputPNG)
		}
		want(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-2") }), "error", rbrecord.OutputUnknown)
		want(t, e.unchanged(t, func() Answer { return e.output(t, "att-9", "intent-1-image-1") }), "error", rbrecord.OutputUnknown)
		// Stored bytes no receipt publishes are not served.
		e.commit(t, "renv-a", func(entry *Entry) {
			a, _, _ := entry.Attempt("att-1")
			a.Slots = append(a.Slots, "intent-1-image-2")
			a.Outputs["intent-1-image-2"] = a.Outputs["intent-1-image-1"]
			entry.Attempts["att-1"] = Valid(*a)
		})
		want(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-2") }), "error", rbrecord.OutputUnknown)
	})

	t.Run("a down broker serves nothing", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		status := e.gateRequest(t, "render-status/1", map[string]any{"attempt_id": "att-1", "known_head": nil})
		history := e.gateRequest(t, "render-receipts/1", map[string]any{"from_sequence": 1})
		output := e.gateRequest(t, "render-output/1", map[string]any{"attempt_id": "att-1", "slot": "intent-1-image-1"})
		stop := e.notification(t, "OUTPUT_MISMATCH", nil, nil)
		e.b.Crash()
		for _, op := range []func() Answer{
			func() Answer { return e.b.Status(status, false) }, func() Answer { return e.b.Status(status, true) },
			func() Answer { return e.b.Receipts(history) }, func() Answer { return e.b.Output(output) },
			func() Answer { return e.b.Stop(stop) },
		} {
			want(t, e.unchanged(t, op), "error", rbrecord.BrokerDown)
		}
	})

	t.Run("a wrong envelope digest is refused", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		misbound := map[string]any{"id": "renv-a", "sha256": "sha256:" + string(make64('a'))}
		for name, wire := range map[string][]byte{
			"receipts": e.gateRequest(t, "render-receipts/1", map[string]any{"from_sequence": 1, "envelope": misbound}),
			"output": e.gateRequest(t, "render-output/1", map[string]any{"attempt_id": "att-1", "slot": "intent-1-image-1",
				"envelope": misbound}),
		} {
			op := e.b.Receipts
			if name == "output" {
				op = e.b.Output
			}
			want(t, e.unchanged(t, func() Answer { return op(wire) }), "error", rbrecord.EnvelopeDigestMismatch)
		}
	})

	t.Run("reads work while the envelope is frozen", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		e.change(t, func(s *StoreDoc, w *WitnessDoc) {
			w.Envelopes["renv-a"].Quarantine = ptr("STORE_STALE")
			s.Envelopes["renv-a"].Quarantined = ptr("STORE_STALE")
		})
		e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), 0, 1)
		served(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-1") }), "intent-1-image-1", outputPNG)
	})

	t.Run("reads refuse a disagreeing policy", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		delivered(t, e)
		e.change(t, func(s *StoreDoc, _ *WitnessDoc) { s.Config.Limits.HistoryPage = 7 })
		want(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), "error", rbrecord.StoreStale)
		want(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-1") }), "error", rbrecord.StoreStale)
	})

	// Damage the reads must refuse, each applied to the store alone or
	// through the three-step write, so the witness also agrees.
	for _, c := range []struct {
		name     string
		witness  bool // committed through the three-step write
		receipts rbrecord.Code
		output   rbrecord.Code
		damage   func(t *testing.T, entry *Entry)
	}{
		{"a forged receipt", false, rbrecord.StoreStale, rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			entry.Receipts[0] = editReceipt(t, entry.Receipts[0], func(r map[string]any) {
				r["outputs"].([]any)[0].(map[string]any)["size"] = int64(24)
			})
		}},
		{"a receipt without a member", false, rbrecord.StoreStale, rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			entry.Receipts[0] = editReceipt(t, entry.Receipts[0], func(r map[string]any) { delete(r, "delivery") })
		}},
		{"an emptied chain", false, rbrecord.StoreStale, rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			entry.Receipts = []json.RawMessage{}
		}},
		{"stored bytes changed", false, "", rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			setOutput(t, entry, func(o *StoredOutput) { o.BodyB64 = base64.StdEncoding.EncodeToString([]byte("forged")) })
		}},
		{"stored bytes changed, witnessed", true, "", rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			setOutput(t, entry, func(o *StoredOutput) { o.BodyB64 = base64.StdEncoding.EncodeToString([]byte("forged")) })
		}},
		{"stored bytes not base64, witnessed", true, "", rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			setOutput(t, entry, func(o *StoredOutput) { o.BodyB64 = "**not base64**" })
		}},
		{"stored bytes missing, witnessed", true, "", rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			a, _, _ := entry.Attempt("att-1")
			delete(a.Outputs, "intent-1-image-1")
			entry.Attempts["att-1"] = Valid(*a)
		}},
		{"a link to another attempt's receipt, witnessed", true, "", rbrecord.OutputDamaged, func(t *testing.T, entry *Entry) {
			// att-2's receipt publishes a slot of the same name.
			other, _, _ := entry.Attempt("att-2")
			a, _, _ := entry.Attempt("att-1")
			a.Receipts = other.Receipts
			entry.Attempts["att-1"] = Valid(*a)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newAdmitEnv(t, nil)
			delivered(t, e)
			e.m.transport.script(submitted("job-2"), ready("job-2", resultURL), fetched("image/png", outputPNG))
			e.provided(t, e.send(t, "att-2", "intent-2", func(r map[string]any) {
				r["output_slots"] = []any{map[string]any{"slot": "intent-1-image-1", "media_types": []any{"image/png"}}}
			}, false), 2, "", "settled", "open")
			if c.witness {
				e.commit(t, "renv-a", func(entry *Entry) { c.damage(t, entry) })
			} else {
				e.change(t, func(s *StoreDoc, _ *WitnessDoc) { c.damage(t, s.Envelopes["renv-a"]) })
			}
			if c.receipts == "" {
				e.history(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), 0, 1, 2)
			} else {
				want(t, e.unchanged(t, func() Answer { return e.receipts(t, 1) }), "error", c.receipts)
			}
			want(t, e.unchanged(t, func() Answer { return e.output(t, "att-1", "intent-1-image-1") }), "error", c.output)
		})
	}
}

// editReceipt changes a stored receipt's members, keeping its signature.
func editReceipt(t *testing.T, raw json.RawMessage, f func(map[string]any)) json.RawMessage {
	t.Helper()
	r, err := rbjson.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	f(r)
	wire, err := canonical(r)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

// setOutput changes the stored output of att-1's first slot.
func setOutput(t *testing.T, entry *Entry, f func(*StoredOutput)) {
	t.Helper()
	a, _, err := entry.Attempt("att-1")
	if err != nil || a == nil {
		t.Fatalf("attempt: %v", err)
	}
	o := a.Outputs["intent-1-image-1"]
	f(&o)
	a.Outputs["intent-1-image-1"] = o
	entry.Attempts["att-1"] = Valid(*a)
}
