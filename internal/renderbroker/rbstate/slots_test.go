package rbstate

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

// slotEntry is a test entry whose one receipt is at sequence 1 and whose
// attempts hold slots: att-1 holds 3, att-2 holds 1 for a publication a
// refetch reserved once its result was ready at 10:00.
func slotEntry() *Entry {
	e := testEntry("renv-a")
	e.Digest = ptr("sha256:" + strings.Repeat("e", 64))
	e.Stopped = []Stop{}
	pending := testAttempt("att-2", 1)
	pending.Phase, pending.SlotsLeft, pending.PubPending = PhaseSettled, 1, ptr(true)
	pending.ReadyAt = ptr("2026-12-09T10:00:00Z")
	e.Attempts["att-2"] = Valid(pending)
	return e
}

func slotLimits(capacity int64) Config {
	c := testConfig()
	c.Limits.MaxReceiptsPerEnvelope = capacity
	return c
}

func TestSlots(t *testing.T) {
	signer := newEdSigner(5)
	b := &Broker{deps: Deps{Signer: signer}}
	now := "2026-12-09T10:05:00Z"

	t.Run("the tail", func(t *testing.T) {
		e := slotEntry()
		for _, tc := range []struct {
			terminal, owner bool
			want            int64
		}{{false, false, 2}, {false, true, 2}, {true, false, 1}, {true, true, 0}} {
			e.Terminal, e.OwnerSlotUsed = tc.terminal, tc.owner
			if got := tail(e); got != tc.want {
				t.Errorf("terminal %v, owner slot used %v: tail %d, want %d", tc.terminal, tc.owner, got, tc.want)
			}
		}
	})

	t.Run("reserved slots and an expired publication", func(t *testing.T) {
		e := slotEntry()
		lifetime := int64(600)
		for _, tc := range []struct {
			lifetime *int64
			now      string
			want     int64
		}{
			{&lifetime, "2026-12-09T10:09:59Z", 4},
			{&lifetime, "2026-12-09T10:10:00Z", 3}, // the publication expired: it counts for nothing
			{nil, "2026-12-09T11:00:00Z", 4},       // without the pack's lifetime it counts in full
		} {
			if got, err := reservedSlots(e, tc.lifetime, tc.now); err != nil || got != tc.want {
				t.Errorf("at %s: %d (%v), want %d", tc.now, got, err, tc.want)
			}
		}
		a := e.Attempts["att-2"].Value
		a.PubPending = ptr(false)
		e.Attempts["att-2"] = Valid(a)
		if got, _ := reservedSlots(e, &lifetime, "2026-12-09T11:00:00Z"); got != 4 {
			t.Errorf("a slot with no publication pending never expires: %d", got)
		}
		e.Attempts["att-3"] = Checked[Attempt]{Raw: []byte(`"damaged"`), Err: errors.New("damaged")}
		if _, err := reservedSlots(e, &lifetime, now); err == nil {
			t.Error("counted the slots of a damaged attempt")
		}
	})

	t.Run("the invariant", func(t *testing.T) {
		// One receipt, 4 reserved, the tail of 2: a general receipt
		// needs a cap of 8 and an admission's three slots a cap of 10.
		e := slotEntry()
		for _, tc := range []struct {
			capacity        int64
			general, admits bool
		}{{7, false, false}, {8, true, false}, {9, true, false}, {10, true, true}} {
			limits := slotLimits(tc.capacity).Limits
			if got := generalFree(e, limits, 4); got != tc.general {
				t.Errorf("cap %d: general slot %v, want %v", tc.capacity, got, tc.general)
			}
			if got := admissionFits(e, limits, 4); got != tc.admits {
				t.Errorf("cap %d: admission fits %v, want %v", tc.capacity, got, tc.admits)
			}
		}
		e.Terminal = true
		if generalFree(e, slotLimits(100).Limits, 4) {
			t.Error("a general slot after the terminal stop")
		}
	})

	t.Run("the terminal stop, then only the owner slot", func(t *testing.T) {
		config := slotLimits(7)
		e := slotEntry()
		stop, c, err := b.roomFor(config, now, e, 4, false)
		if err != nil || c != "" || stop == nil {
			t.Fatalf("room at a full ledger: %q %v", c, err)
		}
		r := verifiedBy[*rbrecord.Receipt](t, signer, stop)
		head, _ := ReceiptHead(e.Receipts[:1])
		if r.Kind != "stop" || r.Sequence != 2 || r.Code == nil || *r.Code != rbrecord.ReceiptCapReached ||
			r.StopDetail == nil || r.StopDetail.By != "broker" || r.PreviousSHA256 == nil ||
			string(*r.PreviousSHA256) != head.SHA256 || r.EnvelopeState != "stopped" || r.Cumulative != e.Counters ||
			r.Envelope.ID != "renv-a" || string(r.Envelope.SHA256) != *e.Digest || r.Time != rbrecord.Timestamp(now) {
			t.Fatalf("terminal stop %+v", r)
		}
		if !e.Terminal || len(e.Receipts) != 2 || !slices.Equal(e.Stopped, []Stop{{"RECEIPT_CAP_REACHED", 2, "broker"}}) {
			t.Fatalf("entry after the terminal stop: terminal %v, stops %+v", e.Terminal, e.Stopped)
		}
		if stop, c, _ := b.roomFor(config, now, e, 4, false); stop != nil || c != rbrecord.ReceiptLimit {
			t.Fatalf("a general receipt after the terminal stop: %q", c)
		}
		if stop, c, _ := b.roomFor(config, now, e, 4, true); stop != nil || c != "" || !e.OwnerSlotUsed {
			t.Fatalf("an owner record after the terminal stop: %q", c)
		}
		if _, c, _ := b.roomFor(config, now, e, 4, true); c != rbrecord.ReceiptLimit || len(e.Receipts) != 2 {
			t.Fatalf("a second owner record: %q", c)
		}
	})

	t.Run("an owner record never bypasses the terminal stop", func(t *testing.T) {
		e := slotEntry()
		stop, c, err := b.roomFor(slotLimits(7), now, e, 4, true)
		if err != nil || c != "" || stop == nil || !e.Terminal || !e.OwnerSlotUsed {
			t.Fatalf("owner record at a full ledger: %q %v", c, err)
		}
		if free, c, _ := b.roomFor(slotLimits(8), now, slotEntry(), 4, true); free != nil || c != "" {
			t.Fatalf("an owner record with a general slot: %q", c)
		}
	})

	t.Run("append", func(t *testing.T) {
		e := slotEntry()
		e.Counters = rbrecord.Counters{Calls: 2, ReservedOpen: 1, Settled: 3}
		detail := rbrecord.StopDetail{By: "qargi", AtSequence: ptr(int64(1))}
		wire, err := b.stopReceipt(slotLimits(3), now, e, rbrecord.QargiStop, detail)
		if err != nil {
			t.Fatal(err)
		}
		r := verifiedBy[*rbrecord.Receipt](t, signer, wire)
		if r.Sequence != 2 || r.StopDetail.By != "qargi" || r.StopDetail.Code != rbrecord.QargiStop ||
			r.Cumulative != e.Counters || e.Terminal || !slices.Equal(e.Stopped, []Stop{{"QARGI_STOP", 2, "qargi"}}) {
			t.Fatalf("receipt %+v, stops %+v", r, e.Stopped)
		}
		if _, err := b.stopReceipt(slotLimits(3), now, e, rbrecord.QargiStop, detail); err != nil {
			t.Fatal(err)
		}
		var limit refusal
		if _, err := b.stopReceipt(slotLimits(3), now, e, rbrecord.QargiStop, detail); !errors.As(err, &limit) ||
			rbrecord.Code(limit) != rbrecord.ReceiptLimit || len(e.Receipts) != 3 {
			t.Fatalf("append past the cap: %v", err)
		}
	})

	t.Run("launches at a full ledger", func(t *testing.T) {
		// Cap 6: one admission's three slots and the tail leave room for
		// one general receipt.
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.MaxReceiptsPerEnvelope, c.Limits.ReceiptReserve = 6, 1 })
		e.admitted(t, e.send(t, "att-1", "intent-1", nil, true))
		bucket := e.entry(t).Bucket.Value
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-2", "intent-2", nil, true) }), "error", rbrecord.ReceiptLimit)
		stale := func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }
		e.refusal(t, e.send(t, "att-3", "intent-3", stale, true), 1, rbrecord.StaleRequest, "refused", 1, "open")
		if e.entry(t).Bucket.Value.Tokens != bucket.Tokens-1 {
			t.Fatal("the refusal took no decision")
		}
		bucket = e.entry(t).Bucket.Value
		a := e.send(t, "att-4", "intent-4", stale, true)
		if a.Kind != "receipt" || code(a) != rbrecord.ReceiptCapReached || *a.EnvelopeState != "stopped" || len(a.Receipts) != 1 {
			t.Fatalf("answer %+v (%v)", a, a.Err)
		}
		entry := e.entry(t)
		if !entry.Terminal || len(entry.Receipts) != 2 || entry.Bucket.Value != bucket {
			t.Fatalf("entry after the terminal stop: terminal %v, %d receipts, bucket %+v", entry.Terminal, len(entry.Receipts), entry.Bucket.Value)
		}
		if _, ok := entry.Attempts["att-4"]; ok {
			t.Fatal("the terminal stop recorded the attempt")
		}
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-5", "intent-5", stale, true) }), "error", rbrecord.ReceiptLimit)
		replay := e.unchanged(t, func() Answer {
			return e.b.Launch(e.sealedLaunch(t, "att-3", "intent-3", func(r map[string]any) { stale(r); r["prior_receipt"] = nil }), true)
		})
		if replay.Kind != "stored" || code(replay) != rbrecord.AttemptReplay || !slices.Equal(replay.Returned, []int64{1}) {
			t.Fatalf("replay at a full ledger %+v", replay)
		}
	})
}
