package enrollment

import (
	"crypto/ed25519"
	"errors"
	"os"
	"testing"
	"time"

	cp "ataniq/internal/checkpoint"
)

// zeroed reports whether the process's session key was cleared.
func zeroed(k ed25519.PrivateKey) bool {
	for _, b := range k {
		if b != 0 {
			return false
		}
	}
	return true
}

// rootFree reports whether the local writer lock can be taken: the store let go.
func (c *crashed) rootFree() bool {
	f, err := c.root.lock(nil)
	if err != nil {
		return false
	}
	check(c.t, f.close())
	return true
}

func TestCloseYields(t *testing.T) {
	// Stop issuing, then yield, then close: while the yield is on the wire the
	// store already refuses to issue, still holds its lock and its key, and the
	// witness is shown the exact state and the launch head. After it returns
	// the lock is free, the key is cleared and the next process claims at once.
	t.Run("OrderStopYieldClose", func(t *testing.T) {
		c := newCrashed(t)
		s := c.open(nil)
		before := c.state(t)
		session := s.session
		seen := false
		c.rec.onYield = func() {
			seen = true
			if !s.stopped {
				t.Error("yielded before the store stopped issuing")
			}
			if s.files == nil || c.rootFree() {
				t.Error("yielded after the store let go of its lock")
			}
			if zeroed(session) {
				t.Error("yielded after the session key was cleared")
			}
		}
		head := c.head
		head.Sequence++
		late := c.seed(t, s, "late")
		yielded, err := s.Shutdown(c.ctx, head)
		check(t, err)
		if !seen || !yielded {
			t.Fatalf("yield seen %v, reported %v; calls %v", seen, yielded, c.rec.calls)
		}
		if _, err := s.Ledger(); err == nil {
			t.Fatal("a shut down store still issues")
		}
		want(t, appendOnly(c.ctx, s, late), Closed)
		if !c.rootFree() || !zeroed(session) {
			t.Fatal("the store kept its lock or its key")
		}
		after := c.state(t)
		if after.SessionKeyID != "" || after.Fence != before.Fence+1 || after.Head != before.Head || after.Revision != before.Revision+1 {
			t.Fatalf("witness %+v, before %+v", after, before)
		}
		if info := c.status(); info.LastLaunch == nil || *info.LastLaunch != head {
			t.Fatalf("the witness recorded %+v, want %+v", info.LastLaunch, head)
		}
		// A second shutdown has nothing to do. The next process claims, without waiting, under the hold.
		again, err := s.Shutdown(c.ctx, head)
		if again || err != nil {
			t.Fatalf("second shutdown: %v %v", again, err)
		}
		c.head = head // the launch log has moved on with the home
		c.next()
		c.open(nil)
		if c.rec.count("claim") != 1 || c.rec.count("reclaim") != 0 || len(c.sleeps) != 0 || !c.status().Hold {
			t.Fatalf("calls %v, sleeps %v", c.rec.calls, c.sleeps)
		}
	})

	// A record in flight finishes its sync and its witness advance before the
	// stop takes effect; the yield follows it.
	t.Run("WaitsForInFlightAdvance", func(t *testing.T) {
		c := newCrashed(t)
		s := c.open(nil)
		entered, release := make(chan struct{}), make(chan struct{})
		c.rec.inAdvance = func() { close(entered); <-release }
		appended := make(chan error, 1)
		go func() { appended <- appendOnly(c.ctx, s, c.seed(t, s, "project")) }()
		<-entered
		type result struct {
			yielded bool
			err     error
		}
		stopped := make(chan result, 1)
		go func() {
			y, err := s.Shutdown(c.ctx, c.head)
			stopped <- result{y, err}
		}()
		select {
		case <-stopped:
			t.Fatal("the stop did not wait for the advance in flight")
		case <-time.After(100 * time.Millisecond):
		}
		close(release)
		check(t, <-appended)
		got := <-stopped
		check(t, got.err)
		if !got.yielded || c.rec.index("advance") > c.rec.index("yield") || c.state(t).Head.Sequence != 1 || c.state(t).SessionKeyID != "" {
			t.Fatalf("calls %v", c.rec.calls)
		}
	})

	// A stage pending at the stop means no yield. The home repeats the staged
	// advance in process; whatever happens it closes with the session still the
	// witness's, so that the next process resumes the stage or reclaims.
	t.Run("StagePendingNoYield", func(t *testing.T) {
		t.Run("RetrySettlesTheStage", func(t *testing.T) {
			c := newCrashed(t)
			s := c.open(nil)
			session := s.session
			c.rec.failAdvance = 1
			want(t, appendOnly(c.ctx, s, c.seed(t, s, "project")), Interrupted)
			before := c.state(t)
			yielded, err := s.Shutdown(c.ctx, c.head)
			check(t, err)
			after := c.state(t)
			if yielded || c.rec.count("yield") != 0 || after.Head.Sequence != 1 || after.SessionKeyID != before.SessionKeyID || after.Fence != before.Fence {
				t.Fatalf("yielded %v, calls %v, witness %+v", yielded, c.rec.calls, after)
			}
			if _, err := os.Stat(c.stagePath()); !errors.Is(err, os.ErrNotExist) || !c.rootFree() || !zeroed(session) {
				t.Fatal("the settled stage, the lock or the key remains", err)
			}
		})

		// The retry fails too: the stage stays, and the next process resumes it.
		t.Run("RetryFailsNextProcessResumes", func(t *testing.T) {
			c := newCrashed(t)
			c.policy(true)
			s := c.open(nil)
			c.rec.failAdvance = 2
			want(t, appendOnly(c.ctx, s, c.seed(t, s, "project")), Interrupted)
			before := c.state(t)
			yielded, err := s.Shutdown(c.ctx, c.head)
			want(t, err, Interrupted)
			if yielded || c.rec.count("yield") != 0 || c.state(t) != before || !c.rootFree() {
				t.Fatalf("yielded %v, calls %v", yielded, c.rec.calls)
			}
			if _, err := os.Stat(c.stagePath()); err != nil {
				t.Fatal("the stage did not survive", err)
			}
			c.next()
			got := c.open(nil)
			if got.Restarted().Resumed == nil || c.state(t).Head.Sequence != 1 || !c.sessionIs(pub(c.session)) {
				t.Fatalf("calls %v", c.rec.calls)
			}
		})

		// A stage written but never appended cannot be repeated; it is the next process's to inspect.
		t.Run("UnappendedStageStays", func(t *testing.T) {
			c := newCrashed(t)
			s := c.open(cut("stage.dir-synced"))
			want(t, appendOnly(c.ctx, s, c.seed(t, s, "project")), Interrupted)
			before := c.state(t)
			yielded, err := s.Shutdown(c.ctx, c.head)
			want(t, err, Interrupted)
			if yielded || c.rec.count("yield") != 0 || c.rec.count("advance") != 0 || c.state(t) != before || !c.rootFree() {
				t.Fatalf("yielded %v, calls %v", yielded, c.rec.calls)
			}
			if _, err := os.Stat(c.stagePath()); err != nil {
				t.Fatal("the stage did not survive", err)
			}
		})
	})

	// A yield the witness refuses still closes the store, and says so; the
	// session stays, and the next process falls back to the reclaim path.
	t.Run("RefusedYieldStillCloses", func(t *testing.T) {
		c := newCrashed(t)
		s := c.open(nil)
		before := c.state(t)
		behind := c.head
		behind.Sequence = 2
		yielded, err := s.Shutdown(c.ctx, behind)
		want(t, err, LaunchHeadBehind)
		if yielded || c.state(t) != before || !c.rootFree() {
			t.Fatalf("yielded %v, calls %v", yielded, c.rec.calls)
		}
	})

	t.Run("InvalidHeadSendsNothing", func(t *testing.T) {
		c := newCrashed(t)
		s := c.open(nil)
		before := c.state(t)
		bad := c.head
		bad.LogID = "log id"
		yielded, err := s.Shutdown(c.ctx, bad)
		want(t, err, InvalidRestart)
		if yielded || c.rec.count("yield") != 0 || c.state(t) != before || !c.rootFree() {
			t.Fatalf("yielded %v, calls %v", yielded, c.rec.calls)
		}
	})

	// A store that lost its fence has nothing to hand back, and says so.
	t.Run("LostFenceNoYield", func(t *testing.T) {
		c := newCrashed(t)
		s := c.open(nil)
		_, err := c.w.Administration().Release(c.ctx, cp.Mutation{ID: id(), Expected: c.state(t)})
		check(t, err)
		yielded, err := s.Shutdown(c.ctx, c.head)
		want(t, err, Occupied)
		if yielded || c.rec.count("yield") != 0 || !c.rootFree() {
			t.Fatalf("yielded %v, calls %v", yielded, c.rec.calls)
		}
	})
}
