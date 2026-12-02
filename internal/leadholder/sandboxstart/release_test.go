//go:build linux

package sandboxstart

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"ataniq/internal/leadsandbox/assert"
)

// fakeReleaser is a Releaser that counts its calls. It answers err, or runs fn
// when one is set; fn may block on a channel.
type fakeReleaser struct {
	mu    sync.Mutex
	calls int
	reqs  []ReleaseRequest
	err   error
	fn    func(ctx context.Context, req ReleaseRequest) error
}

func (f *fakeReleaser) Release(ctx context.Context, req ReleaseRequest) error {
	f.mu.Lock()
	f.calls++
	f.reqs = append(f.reqs, req)
	fn, err := f.fn, f.err
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return err
}

func (f *fakeReleaser) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

var _ Releaser = (*fakeReleaser)(nil)

// goodReleaseRequest is a request that passes its own check.
func goodReleaseRequest() ReleaseRequest {
	return ReleaseRequest{
		ProfileDigest: strings.Repeat("a", 64),
		SpecDigest:    strings.Repeat("b", 64),
		ReportSHA256:  strings.Repeat("c", 64),
		Results: []assert.Result{
			{Number: 1, ID: "one", Status: assert.StatusOK},
			{Number: 2, ID: "two", Status: assert.StatusOK},
		},
	}
}

func TestReleaseSeam(t *testing.T) {
	t.Run("NoSeamIsNotReleased", func(t *testing.T) {
		q := &releaseAsk{}
		err := q.ask(context.Background(), goodReleaseRequest())
		if !errors.Is(err, ErrNotReleased) {
			t.Fatalf("error %v, want ErrNotReleased", err)
		}
	})

	t.Run("AskedOnce", func(t *testing.T) {
		f := &fakeReleaser{}
		q := &releaseAsk{r: f}
		if err := q.ask(context.Background(), goodReleaseRequest()); err != nil {
			t.Fatalf("first ask: %v", err)
		}
		if err := q.ask(context.Background(), goodReleaseRequest()); !errors.Is(err, ErrNotReleased) {
			t.Fatalf("second ask: %v, want ErrNotReleased", err)
		}
		if n := f.count(); n != 1 {
			t.Errorf("the seam was asked %d times, want 1", n)
		}

		g := &fakeReleaser{err: errors.New("no")}
		q = &releaseAsk{r: g}
		if err := q.ask(context.Background(), goodReleaseRequest()); !errors.Is(err, ErrNotReleased) {
			t.Fatalf("refused first ask: %v", err)
		}
		g.mu.Lock()
		g.err = nil
		g.mu.Unlock()
		if err := q.ask(context.Background(), goodReleaseRequest()); !errors.Is(err, ErrNotReleased) {
			t.Fatalf("second ask after a refusal: %v, want ErrNotReleased", err)
		}
		if n := g.count(); n != 1 {
			t.Errorf("the seam was asked %d times after a refusal, want 1", n)
		}

		// A first ask that fails its request check also uses the one ask.
		h := &fakeReleaser{}
		q = &releaseAsk{r: h}
		bad := goodReleaseRequest()
		bad.Results = nil
		if err := q.ask(context.Background(), bad); !errors.Is(err, ErrNotReleased) {
			t.Fatalf("bad request: %v", err)
		}
		if err := q.ask(context.Background(), goodReleaseRequest()); !errors.Is(err, ErrNotReleased) || h.count() != 0 {
			t.Fatalf("ask after a bad request: %v, %d calls", err, h.count())
		}
	})

	t.Run("RefusalIsNotReleased", func(t *testing.T) {
		boom := errors.New("the seam says no")
		f := &fakeReleaser{err: boom}
		q := &releaseAsk{r: f}
		err := q.ask(context.Background(), goodReleaseRequest())
		if !errors.Is(err, ErrNotReleased) || !errors.Is(err, boom) {
			t.Fatalf("error %v, want both ErrNotReleased and the seam's error", err)
		}
		if n := f.count(); n != 1 {
			t.Errorf("%d calls, want 1", n)
		}
	})

	t.Run("CancelledBeforeAskingAsksNothing", func(t *testing.T) {
		f := &fakeReleaser{}
		q := &releaseAsk{r: f}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := q.ask(ctx, goodReleaseRequest())
		if !errors.Is(err, ErrNotReleased) || !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want ErrNotReleased and context.Canceled", err)
		}
		if n := f.count(); n != 0 {
			t.Errorf("the seam was asked %d times, want 0", n)
		}
	})

	t.Run("GoAfterCancelReleasesNothing", func(t *testing.T) {
		entered := make(chan struct{})
		f := &fakeReleaser{fn: func(ctx context.Context, _ ReleaseRequest) error {
			close(entered)
			<-ctx.Done()
			return nil
		}}
		q := &releaseAsk{r: f}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- q.ask(ctx, goodReleaseRequest()) }()
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal("the seam was never asked")
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, ErrNotReleased) || !errors.Is(err, context.Canceled) {
				t.Fatalf("error %v, want ErrNotReleased and context.Canceled", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the ask did not return after the cancellation")
		}
	})

	t.Run("BadRequestAsksNothing", func(t *testing.T) {
		bads := map[string]string{
			"empty": "", "upper-case": strings.Repeat("A", 64), "63": strings.Repeat("a", 63),
			"65": strings.Repeat("a", 65), "not hex": strings.Repeat("g", 64),
		}
		type member struct {
			name string
			set  func(r *ReleaseRequest, v string)
		}
		members := []member{
			{"ProfileDigest", func(r *ReleaseRequest, v string) { r.ProfileDigest = v }},
			{"SpecDigest", func(r *ReleaseRequest, v string) { r.SpecDigest = v }},
			{"ReportSHA256", func(r *ReleaseRequest, v string) { r.ReportSHA256 = v }},
		}
		for _, m := range members {
			for what, v := range bads {
				t.Run(m.name+"/"+what, func(t *testing.T) {
					f := &fakeReleaser{}
					q := &releaseAsk{r: f}
					req := goodReleaseRequest()
					m.set(&req, v)
					if err := q.ask(context.Background(), req); !errors.Is(err, ErrNotReleased) {
						t.Fatalf("error %v, want ErrNotReleased", err)
					}
					if n := f.count(); n != 0 {
						t.Errorf("the seam was asked %d times, want 0", n)
					}
				})
			}
		}
		for what, res := range map[string][]assert.Result{"nil results": nil, "empty results": {}} {
			t.Run(what, func(t *testing.T) {
				f := &fakeReleaser{}
				q := &releaseAsk{r: f}
				req := goodReleaseRequest()
				req.Results = res
				if err := q.ask(context.Background(), req); !errors.Is(err, ErrNotReleased) {
					t.Fatalf("error %v, want ErrNotReleased", err)
				}
				if n := f.count(); n != 0 {
					t.Errorf("the seam was asked %d times, want 0", n)
				}
			})
		}
		// The control: the good request is asked.
		f := &fakeReleaser{}
		if err := (&releaseAsk{r: f}).ask(context.Background(), goodReleaseRequest()); err != nil || f.count() != 1 {
			t.Fatalf("the good request: %v, %d calls", err, f.count())
		}
	})

	t.Run("RequestIsACopy", func(t *testing.T) {
		f := &fakeReleaser{fn: func(_ context.Context, req ReleaseRequest) error {
			req.Results[0].ID = "changed"
			req.Results[0].Status = assert.StatusFailed
			return nil
		}}
		q := &releaseAsk{r: f}
		req := goodReleaseRequest()
		want := append([]assert.Result(nil), req.Results...)
		if err := q.ask(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		for i := range want {
			if req.Results[i] != want[i] {
				t.Errorf("result %d is %+v after the ask, want %+v", i, req.Results[i], want[i])
			}
		}
	})
}

func TestRunReleaseStep(t *testing.T) {
	t.Run("ScratchSkipsTheRelease", func(t *testing.T) {
		w := newWorld(t)
		st, err := w.run_()
		if err != nil {
			t.Fatal(err)
		}
		last := st.Steps[len(st.Steps)-1]
		if last.Name != StepRelease || last.Status != StepSkipped {
			t.Fatalf("the last step record is %+v, want %s skipped", last, StepRelease)
		}
		if got := w.sys.callList(); strings.Join(got, " ") != strings.Join(baseCalls, " ") {
			t.Errorf("calls = %v\nwant    %v", got, baseCalls)
		}
		if n := w.lch.launches(); n != 1 {
			t.Fatalf("%d launches, want 1", n)
		}
		if k := w.lch.kids[0]; len(k.stops) != 0 || k.closes != 0 {
			t.Errorf("the child was stopped %v / closed %d times", k.stops, k.closes)
		}
	})

	t.Run("SeamWithoutChannelRefusedBeforeAnyStep", func(t *testing.T) {
		w := newWorld(t)
		f := &fakeReleaser{}
		w.opts.Release = f
		st, err := w.run_()
		var se *StepError
		if !errors.Is(err, ErrNoReleaseChannel) || errors.As(err, &se) {
			t.Fatalf("error %v, want ErrNoReleaseChannel and no StepError", err)
		}
		if !strings.Contains(err.Error(), "before any step") {
			t.Errorf("the refusal does not say it was before any step: %v", err)
		}
		if len(st.Steps) != 0 || st.Child != nil {
			t.Errorf("Started is not empty: %+v", st)
		}
		if calls := w.sys.callList(); len(calls) != 0 {
			t.Errorf("calls %v, want none", calls)
		}
		if n := w.lch.launches(); n != 0 {
			t.Errorf("%d launches", n)
		}
		if len(w.sys.bounds) != 0 || len(w.sys.channels) != 0 || len(w.sys.canaries) != 0 {
			t.Errorf("opened %d bound folders, %d channels, %d canaries", len(w.sys.bounds), len(w.sys.channels), len(w.sys.canaries))
		}
		w.rec.mu.Lock()
		asks := len(w.rec.asks)
		w.rec.mu.Unlock()
		if asks != 0 {
			t.Errorf("the record store was asked %d times", asks)
		}
		if n := f.count(); n != 0 {
			t.Errorf("the seam was asked %d times", n)
		}
	})

	t.Run("SeamWithHookPortsOpensNothing", func(t *testing.T) {
		w := newWorld(t)
		f := &fakeReleaser{}
		h := newFakeHookPorts(w)
		w.opts.Release = f
		w.opts.HookPorts = h
		_, err := w.run_()
		var se *StepError
		if !errors.Is(err, ErrNoReleaseChannel) || errors.As(err, &se) {
			t.Fatalf("error %v, want ErrNoReleaseChannel and no StepError", err)
		}
		if calls := w.sys.callList(); len(calls) != 0 || len(h.ports) != 0 {
			t.Errorf("calls %v, ports %d", calls, len(h.ports))
		}
		if n := w.lch.launches(); n != 0 || f.count() != 0 {
			t.Errorf("%d launches, %d seam calls", n, f.count())
		}
	})

	t.Run("ReleaseIsTheLastStep", func(t *testing.T) {
		names := StepNames()
		n := len(names)
		if n < 2 || names[n-1] != "release" || names[n-2] != "cleanup" {
			t.Fatalf("the last steps are %v, want cleanup, release", names)
		}
		idx := map[string]int{}
		for i, s := range names {
			idx[s] = i
		}
		order := []string{StepLaunch, StepReadReport, StepOutside, StepTrailing, StepCleanup, StepRelease}
		for i := 1; i < len(order); i++ {
			if idx[order[i-1]] >= idx[order[i]] {
				t.Errorf("step %s (%d) does not come before %s (%d)", order[i-1], idx[order[i-1]], order[i], idx[order[i]])
			}
		}
	})

	t.Run("SkipReasonNamesNoChannel", func(t *testing.T) {
		w := newWorld(t)
		st, err := w.run_()
		if err != nil {
			t.Fatal(err)
		}
		last := st.Steps[len(st.Steps)-1]
		if last.Name != StepRelease || last.Status != StepSkipped {
			t.Fatalf("the last step record is %+v", last)
		}
		if want := assert.EscapeDetail(SkipNoRelease); last.Error != want {
			t.Errorf("the skip reason is %q, want %q", last.Error, want)
		}
		if !strings.Contains(SkipNoRelease, "no release channel") {
			t.Errorf("the skip reason does not name the missing channel: %q", SkipNoRelease)
		}
		for _, s := range []string{SkipNoRelease, ErrNotReleased.Error(), ErrNoReleaseChannel.Error()} {
			if strings.Contains(strings.ToLower(s), "waived") {
				t.Errorf("%q speaks of a waiver", s)
			}
		}
	})
}
