package viewdrain

import (
	"context"
	"sync"
	"testing"
)

// TestLogConcurrentReaders runs the readers against a run, for the race detector.
func TestLogConcurrentReaders(t *testing.T) {
	l := emptyLog(t)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					l.Revoked("device-a")
					l.Pending()
					l.ReadyToListen()
				}
			}
		}()
	}
	d := drainFn(func(_ context.Context, rev Revocation, tg Target) (Receipt, error) {
		return receiptFor(rev, tg), nil
	})
	st, err := l.Begin(t.Context(), &recSink{}, revA(1, "inc-1", "inc-2", "inc-3"), stopper(nil, nil), d)
	close(stop)
	wg.Wait()
	if err != nil || !st.Complete {
		t.Fatalf("%v %v", st, err)
	}
}
