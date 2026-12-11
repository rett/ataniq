package rbstate

import (
	"time"

	"ataniq/internal/renderbroker/rbrecord"
)

// The decision rate bucket and the receipt limit of step R (formats.md
// sections 6.2 and 9). Each envelope keeps a token bucket of new launch
// decisions: decisions_per_minute, up to decision_burst. Registration files
// it full as of the registration time. Only a launch decision touches it: it
// refills by the time elapsed since the bucket's time and takes one token,
// and the bucket is written as of the decision's time. Nothing else refills
// it: a poll, a read, an answer without a receipt or a refused decision
// leaves it byte-identical, so it never gains more than the elapsed time
// allows. A new decision also needs the ledger below its cap less the
// receipt reserve.

// refill is the bucket's tokens at now: its tokens plus one per elapsed
// 60/decisions_per_minute seconds, rounded down, and at most the burst. A
// bucket time after now gains nothing.
func refill(bk Bucket, limits Limits, now string) (int64, error) {
	from, err := ParseTime(bk.Time)
	if err != nil {
		return 0, err
	}
	at, err := ParseTime(now)
	if err != nil {
		return 0, err
	}
	burst, rate := limits.DecisionBurst, limits.DecisionsPerMinute
	elapsed := max(0, int64(at.Sub(from)/time.Second))
	// floor(elapsed * rate / 60), in parts that cannot overflow before the
	// burst is reached.
	minutes, seconds := elapsed/60, elapsed%60
	if rate > 0 && minutes > burst/rate+1 {
		return burst, nil
	}
	gained := minutes*rate + seconds*rate/60
	return min(burst, bk.Tokens+gained), nil
}

// decide runs step R for one new launch decision at now on a ledger of
// receipts receipts: RATE_LIMITED without a token, then RECEIPT_LIMIT at the
// cap less the receipt reserve. It answers the bucket after the decision,
// which the caller writes only with the decision itself; a refusal changes
// nothing. A bucket time that does not read is damage: STORE_STALE.
func decide(bk Bucket, receipts int64, limits Limits, now string) (Bucket, rbrecord.Code) {
	tokens, err := refill(bk, limits, now)
	switch {
	case err != nil:
		return bk, rbrecord.StoreStale
	case tokens < 1:
		return bk, rbrecord.RateLimited
	case receipts >= limits.MaxReceiptsPerEnvelope-limits.ReceiptReserve:
		return bk, rbrecord.ReceiptLimit
	}
	return Bucket{Time: now, Tokens: tokens - 1}, ""
}
