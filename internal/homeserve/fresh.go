package homeserve

import (
	"time"

	"ataniq/internal/assignment"
	"ataniq/internal/checkpoint"
	"ataniq/internal/enrollment"
)

// The freshness rule of the witness view (N1 section 2.4).
const (
	// F is the longest age of a view a launch may be issued on, measured on
	// CLOCK_BOOTTIME from the instant the challenge was sent.
	F = 5 * time.Minute
	// RefreshEvery is how often Run refreshes the view.
	RefreshEvery = 60 * time.Second
	// ClockSkewLimit is the largest difference between how far
	// CLOCK_REALTIME and CLOCK_BOOTTIME moved since the view was sent. A
	// larger one (a paused or resumed host, a clock set back) makes the view
	// stale.
	ClockSkewLimit = 5 * time.Second
)

// stale returns why the view is not fresh for a ledger at checkpoint at, or ""
// when it is. It reads the clock once, boot time first, and never calls the
// witness. The age comes from the instants the store took before it sent the
// challenge, never from the reply.
func (b *Backend) stale(view enrollment.WitnessRead, at assignment.Checkpoint) string {
	boot := b.cfg.Clock.Boottime()
	real := b.cfg.Clock.Realtime()
	return staleAt(view, at, boot, real)
}

func staleAt(view enrollment.WitnessRead, at assignment.Checkpoint, nowBoot, nowReal uint64) string {
	switch {
	case view.View.Current.Status != checkpoint.Active:
		return "the witness view is not active"
	case checkpoint.Compare(at, view.View.Current) != checkpoint.Equal:
		return "the witness view does not equal the ledger checkpoint"
	case view.SentBoottimeNS > nowBoot:
		return "the witness view was sent after now on the boot clock"
	}
	age := nowBoot - view.SentBoottimeNS
	if age > uint64(F) {
		return "the witness view is older than 5 minutes"
	}
	limit := uint64(ClockSkewLimit)
	var skew uint64
	if nowReal >= view.SentRealtimeNS {
		moved := nowReal - view.SentRealtimeNS
		skew = max(moved, age) - min(moved, age)
	} else {
		back := view.SentRealtimeNS - nowReal
		if back > limit {
			return "the real-time clock went back since the witness view was sent"
		}
		skew = age + back
	}
	if skew > limit {
		return "the real-time and boot clocks disagree since the witness view was sent"
	}
	return ""
}
