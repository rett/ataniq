package homeserve

import "time"

// The global witness read budget (N1 section 2.4): the reads the daemon causes,
// across every gate connection.
const (
	// ReadBudget is the most witness reads the bucket holds.
	ReadBudget = 6
	// ReadRefill is the boot-clock time after which one read comes back.
	ReadRefill = 10 * time.Second
)

// bucket is the token bucket of the reads the daemon causes. The refresh,
// the store's own mutations, the yield and reclaims never draw on it.
type bucket struct {
	started bool
	tokens  int
	// stamp is the boot-clock instant from which the next token is counted.
	stamp uint64
}

// take draws one read at boot-clock instant now, or reports that none is left.
func (k *bucket) take(now uint64) bool {
	if !k.started {
		k.started, k.tokens, k.stamp = true, ReadBudget, now
	}
	if now < k.stamp {
		k.stamp = now
	}
	if n := (now - k.stamp) / uint64(ReadRefill); n > 0 {
		if n >= uint64(ReadBudget-k.tokens) {
			k.tokens, k.stamp = ReadBudget, now
		} else {
			k.tokens += int(n)
			k.stamp += n * uint64(ReadRefill)
		}
	}
	if k.tokens == 0 {
		return false
	}
	if k.tokens == ReadBudget {
		// A full bucket gains nothing while it waits: count from this read.
		k.stamp = now
	}
	k.tokens--
	return true
}

// takeRead draws one read from the backend's bucket. It reads the clock
// under the bucket's lock, so the instants the bucket sees never go back: a
// caller delayed after it read the clock cannot rewind the bucket behind a
// newer one and have one interval refill it twice.
func (b *Backend) takeRead() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bucket.take(b.cfg.Clock.Boottime())
}
