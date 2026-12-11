package rbstate

import (
	"fmt"
	"math"
	"testing"

	"ataniq/internal/renderbroker/rbrecord"
)

func TestBucket(t *testing.T) {
	limits := func(burst, perMinute int64) Limits {
		return Limits{DecisionBurst: burst, DecisionsPerMinute: perMinute, MaxReceiptsPerEnvelope: 100, ReceiptReserve: 10}
	}

	t.Run("refill", func(t *testing.T) {
		for _, tc := range []struct {
			tokens           int64
			from, now        string
			burst, perMinute int64
			want             int64
		}{
			{3, "2026-12-09T10:00:00Z", "2026-12-09T10:00:00Z", 10, 60, 3},
			{3, "2026-12-09T10:00:00Z", "2026-12-09T10:00:01Z", 10, 60, 4},
			{3, "2026-12-09T10:00:00Z", "2026-12-09T10:00:01Z", 10, 30, 3}, // half a token is none
			{3, "2026-12-09T10:00:00Z", "2026-12-09T10:00:02Z", 10, 30, 4},
			{0, "2026-12-09T10:00:00Z", "2026-12-09T10:00:59Z", 10, 1, 0},
			{0, "2026-12-09T10:00:00Z", "2026-12-09T10:01:00Z", 10, 1, 1},
			{0, "2026-12-09T10:00:00Z", "2026-12-09T10:02:30Z", 10, 7, 10},   // 17 tokens, capped at the burst
			{0, "2026-12-09T10:00:00Z", "2026-12-09T10:01:30Z", 20, 7, 10},   // floor(90 * 7 / 60)
			{3, "2026-12-09T10:00:05Z", "2026-12-09T10:00:00Z", 10, 60, 3},   // a later bucket time gains nothing
			{12, "2026-12-09T10:00:00Z", "2026-12-09T10:00:00Z", 10, 60, 10}, // a lowered burst caps what is held
			{0, "2000-01-01T00:00:00Z", "2099-12-31T23:59:59Z", 10, math.MaxInt64 / 2, 10},
			{0, "2000-01-01T00:00:00Z", "2099-12-31T23:59:59Z", math.MaxInt64 - 1, 1, 52_595_999},
			{0, "2026-12-09T10:00:00Z", "2026-12-10T10:00:00Z", 10, 0, 0},
		} {
			name := fmt.Sprintf("%d tokens, %s to %s, %d/min, burst %d", tc.tokens, tc.from, tc.now, tc.perMinute, tc.burst)
			got, err := refill(Bucket{Time: tc.from, Tokens: tc.tokens}, limits(tc.burst, tc.perMinute), tc.now)
			if err != nil || got != tc.want {
				t.Errorf("%s: %d (%v), want %d", name, got, err, tc.want)
			}
		}
	})

	t.Run("a decision", func(t *testing.T) {
		l := limits(10, 60)
		bk := Bucket{Time: "2026-12-09T10:00:00Z", Tokens: 1}
		next, c := decide(bk, 89, l, "2026-12-09T10:00:00Z")
		if c != "" || next != (Bucket{Time: "2026-12-09T10:00:00Z", Tokens: 0}) {
			t.Fatalf("a decision: %+v %q", next, c)
		}
		if next, c := decide(next, 0, l, "2026-12-09T10:00:00Z"); c != rbrecord.RateLimited || next.Tokens != 0 {
			t.Fatalf("an empty bucket: %+v %q", next, c)
		}
		if next, c := decide(next, 0, l, "2026-12-09T10:00:03Z"); c != "" || next != (Bucket{Time: "2026-12-09T10:00:03Z", Tokens: 2}) {
			t.Fatalf("after 3 seconds: %+v %q", next, c)
		}
		if _, c := decide(bk, 90, l, "2026-12-09T10:00:00Z"); c != rbrecord.ReceiptLimit {
			t.Fatalf("at the cap less the reserve: %q", c)
		}
		if _, c := decide(Bucket{Time: "10:00", Tokens: 5}, 0, l, "2026-12-09T10:00:00Z"); c != rbrecord.StoreStale {
			t.Fatalf("a bucket time that does not read: %q", c)
		}
	})

	t.Run("launch decisions", func(t *testing.T) {
		e := newAdmitEnv(t, func(r map[string]any) {
			r["caps"] = map[string]any{"per_call_units": 3, "aggregate_units": 40, "max_calls": 40}
		})
		bucket := func() Bucket { return e.entry(t).Bucket.Value }
		if bucket() != (Bucket{Time: "2026-12-09T10:00:00Z", Tokens: 10}) {
			t.Fatalf("registration files a full bucket as of its time: %+v", bucket())
		}
		e.tick("2026-12-09T10:00:30Z")
		for i := range 10 {
			e.admitted(t, e.send(t, fmt.Sprint("att-", i), fmt.Sprint("intent-", i), nil, true))
			if got := bucket(); got != (Bucket{Time: e.m.now, Tokens: int64(9 - i)}) {
				t.Fatalf("after %d admissions: %+v", i+1, got)
			}
		}
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-10", "intent-10", nil, true) }), "error", rbrecord.RateLimited)
		stale := func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-11", "intent-11", stale, true) }), "error", rbrecord.RateLimited)

		// A second later: answers without a receipt refill nothing.
		e.tick("2026-12-09T10:00:31Z")
		inFlight := e.unchanged(t, func() Answer {
			return e.b.Launch(e.sealedLaunch(t, "att-0", "intent-0", func(r map[string]any) { r["issued_at"] = "2026-12-09T10:00:30Z" }), true)
		})
		want(t, inFlight, "pending", rbrecord.AttemptInFlight)

		// A contradiction that stops the open envelope takes no decision.
		e.refusal(t, e.send(t, "att-12", "intent-12", func(r map[string]any) { body(r)["output_format"] = "jpeg" }, true),
			1, rbrecord.BoundFormat, "refused", -1, "stopped")
		if got := bucket(); got != (Bucket{Time: "2026-12-09T10:00:30Z", Tokens: 0}) {
			t.Fatalf("a contradiction took a decision: %+v", got)
		}
		// On the stopped envelope every refusal is a decision: the one
		// token a second refills, then none.
		e.refusal(t, e.send(t, "att-13", "intent-13", nil, true), 2, rbrecord.EnvelopeStopped, "refused", -1, "stopped")
		if got := bucket(); got != (Bucket{Time: "2026-12-09T10:00:31Z", Tokens: 0}) {
			t.Fatalf("after the stopped refusal: %+v", got)
		}
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-14", "intent-14", nil, true) }), "error", rbrecord.RateLimited)
		gap := func(r map[string]any) { r["prior_receipt"] = nil }
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-15", "intent-15", gap, true) }), "error", rbrecord.RateLimited)
	})

	t.Run("the receipt limit", func(t *testing.T) {
		e := newAdmitEnv(t, nil)
		e.configure(t, func(c *Config) { c.Limits.ReceiptReserve = c.Limits.MaxReceiptsPerEnvelope })
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-1", "intent-1", nil, true) }), "error", rbrecord.ReceiptLimit)
		stale := func(r map[string]any) { r["issued_at"] = "2026-12-09T09:00:00Z" }
		want(t, e.unchanged(t, func() Answer { return e.send(t, "att-2", "intent-2", stale, true) }), "error", rbrecord.ReceiptLimit)
		// A contradiction that stops an open envelope still goes through.
		e.refusal(t, e.send(t, "att-3", "intent-3", func(r map[string]any) { body(r)["output_format"] = "jpeg" }, true),
			1, rbrecord.BoundFormat, "refused", -1, "stopped")
	})
}
