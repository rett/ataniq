package enrollment

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cp "ataniq/internal/checkpoint"
)

// advanceFlaky refuses its first fail Advance calls before the witness sees
// them, as a network that is down does, then passes every call through.
type advanceFlaky struct {
	cp.Client
	fail  int
	calls int
}

func (c *advanceFlaky) Advance(ctx context.Context, q cp.Advance) (cp.Receipt, error) {
	c.calls++
	if c.fail > 0 {
		c.fail--
		return cp.Receipt{}, cp.ErrUnavailable
	}
	return c.Client.Advance(ctx, q)
}

// once is a cut that fires on its first visit to a boundary only.
type once struct {
	point string
	done  bool
}

func (o *once) After(point string) error {
	if point != o.point || o.done {
		return nil
	}
	o.done = true
	return errCut
}

func (f *fixture) stagePath() string { return filepath.Join(f.root.Path, stageName) }

func TestLaunchLog(t *testing.T) {
	// The ledger advance of an issued record fails after the record is on
	// disk. The same process still holds the session key, so it repeats the
	// exact mutation and the witness returns the original receipt or commits it.
	t.Run("InterruptedAdvanceRetriedInProcess", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			fault     Fault
			lost      bool
			undeliver int
			calls     int
		}{
			{name: "advance not delivered", undeliver: 1, calls: 2},
			{name: "reply lost", lost: true, calls: 2},
			{name: "caller lost after commit", fault: &once{point: "advance.committed"}, calls: 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				f := enrolled(t)
				flaky := &advanceFlaky{Client: f.client, fail: tc.undeliver}
				f.client = flaky
				s := f.open(t, tc.fault)
				e := f.seed(t, s, "project")
				if tc.lost {
					f.w.LoseNextReply()
				}
				before := f.state(t)
				want(t, appendOnly(f.ctx, s, e), Interrupted)
				_, err := s.Ledger()
				want(t, err, Closed)
				if _, err := os.Stat(f.stagePath()); err != nil {
					t.Fatal("the stage must survive an interrupted advance", err)
				}

				r, err := s.RetryAdvance(f.ctx)
				check(t, err)
				if flaky.calls != tc.calls {
					t.Fatalf("witness calls %d, want %d", flaky.calls, tc.calls)
				}
				after := f.state(t)
				if after.Head.Sequence != 1 || after.Fence != before.Fence || after.Revision != before.Revision+1 {
					t.Fatalf("the exact retry moved the witness to %+v from %+v", after, before)
				}
				ack, err := cp.VerifyReceipt(pub(f.witness), r.Receipt)
				check(t, err)
				if ack.State != after || ack.ID != r.ID {
					t.Fatalf("receipt %+v is not the one advance", ack)
				}
				if last, err := s.LastReceipt(); err != nil || last == nil || last.ID != r.ID {
					t.Fatal("the retried advance is not the retained receipt", err)
				}
				if _, err := os.Stat(f.stagePath()); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("stage after a settled retry", err)
				}
				l, err := s.Ledger()
				check(t, err)
				if l.Checkpoint() != after.Head {
					t.Fatal("ledger does not show the settled advance")
				}
				// The store issues again, and a second retry has nothing to repeat.
				check(t, appendOnly(f.ctx, s, f.seed(t, s, "second")))
				if f.state(t).Head.Sequence != 2 {
					t.Fatal("a settled store did not advance again")
				}
				if _, err := s.RetryAdvance(f.ctx); err == nil {
					t.Fatal("repeated an advance that was settled")
				}
			})
		}

		t.Run("refused retry keeps the stage", func(t *testing.T) {
			f := enrolled(t)
			f.client = &advanceFlaky{Client: f.client, fail: 2}
			s := f.open(t, nil)
			want(t, appendOnly(f.ctx, s, f.seed(t, s, "project")), Interrupted)
			stage := contents(t, f.stagePath())
			_, err := s.RetryAdvance(f.ctx)
			want(t, err, Interrupted)
			_, err = s.Ledger()
			want(t, err, Closed)
			if string(contents(t, f.stagePath())) != string(stage) || f.state(t).Head.Sequence != 0 {
				t.Fatal("a refused retry changed the stage or the witness")
			}
			// The next call gets through, still as the same request.
			if _, err = s.RetryAdvance(f.ctx); err != nil {
				t.Fatal(err)
			}
			if f.state(t).Head.Sequence != 1 {
				t.Fatal("the retry did not commit")
			}
		})

		t.Run("nothing to repeat without an appended record", func(t *testing.T) {
			f := enrolled(t)
			s := f.open(t, cut("stage.created"))
			want(t, appendOnly(f.ctx, s, f.seed(t, s, "project")), Interrupted)
			_, err := s.RetryAdvance(f.ctx)
			want(t, err, Unknown)
			if f.state(t).Head.Sequence != 0 {
				t.Fatal("repeated an advance that was never appended")
			}
		})
	})

	for _, c := range launchLogCases {
		t.Run(c.name, c.run)
	}
}
