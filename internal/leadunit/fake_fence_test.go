package leadunit

import (
	"context"
	"errors"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/unitid"
)

// fenceRig is a fake with the lead launch's holder and workload specs.
type fenceRig struct {
	f      *Fake
	clock  *FakeClock
	holder Spec
	work   Spec
}

func newFenceRig(t *testing.T) *fenceRig {
	t.Helper()
	clock := NewFakeClock(epoch0)
	return &fenceRig{
		f: NewFake(clock), clock: clock,
		holder: bSpec(t, bLead(), unitid.Holder),
		work:   bSpec(t, bLead(), unitid.Workload),
	}
}

func fenceStartEntries(f *Fake, unit string) []Call {
	var out []Call
	for _, c := range f.CallsOf(MethodStart) {
		if c.Unit == unit {
			out = append(out, c)
		}
	}
	return out
}

// slowHolder scripts the holder to leave a slow second process: SIGTERM ends
// its main process at once and the other one a second later, so that it is
// deactivating, loaded and not live, in between.
func (r *fenceRig) slowHolder() {
	r.f.SetProcs(r.holder.Unit, ProcScript{}, ProcScript{Behavior: ExitOnTermAfter, Delay: time.Second})
}

// stopSlowly starts the holder and sends it SIGTERM, which leaves it
// deactivating. It returns the State of the stopped invocation.
func (r *fenceRig) stopSlowly(t *testing.T) State {
	t.Helper()
	r.slowHolder()
	st := bStart(t, r.f, r.holder)
	if err := r.f.Signal(context.Background(), st, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	got, err := r.f.Inspect(context.Background(), r.holder.Unit)
	if err != nil || !got.Loaded || got.Active != ActiveDeactivating {
		t.Fatalf("holder after SIGTERM: %+v, %v", got, err)
	}
	return st
}

func TestFakeFence(t *testing.T) {
	ctx := context.Background()

	t.Run("FencedLateStartNeverRuns", func(t *testing.T) {
		for _, fence := range []bool{true, false} {
			r := newFenceRig(t)
			bReady(t, r.f, r.holder)
			r.f.LateNextStart(r.holder.Unit)
			if _, err := r.f.Start(ctx, r.holder); !errors.Is(err, ErrReplyLost) {
				t.Fatalf("held Start = %v, want ErrReplyLost", err)
			}
			if fence {
				st, err := r.f.Fence(ctx, r.holder.Unit)
				if err != nil || st.Loaded {
					t.Fatalf("Fence = %+v, %v, want not loaded", st, err)
				}
				if r.f.GoFilePresent(r.holder.GoFile) {
					t.Fatal("the go-file is still there after Fence")
				}
			}
			st, err := r.f.LandLateStart(r.holder.Unit)
			if err != nil {
				t.Fatalf("LandLateStart: %v", err)
			}
			last := fenceStartEntries(r.f, r.holder.Unit)
			late := last[len(last)-1]
			if !late.Late {
				t.Fatalf("the landing is not logged as Late: %+v", late)
			}
			if !fence {
				if !st.Loaded || late.ConditionFailed || len(r.f.StartedSpecs()) != 1 || !r.f.Loaded(r.holder.Unit) {
					t.Errorf("control: landing without a fence did not launch: %+v, %+v", st, late)
				}
				continue
			}
			if st.Loaded || st.InvocationID != "" || late.Invocation != "" || !late.ConditionFailed || late.Err != nil {
				t.Errorf("fenced landing: %+v, entry %+v", st, late)
			}
			if len(r.f.StartedSpecs()) != 0 || len(r.f.Processes(r.holder.Unit)) != 0 || r.f.Loaded(r.holder.Unit) {
				t.Error("the fenced landing launched something")
			}
			if got, _ := r.f.Inspect(ctx, r.holder.Unit); got.Loaded {
				t.Errorf("Inspect after the fenced landing: %+v", got)
			}
		}
	})

	t.Run("LoadedBeforeFenceStaysLoaded", func(t *testing.T) {
		r := newFenceRig(t)
		started := bStart(t, r.f, r.holder)
		st, err := r.f.Fence(ctx, r.holder.Unit)
		if err != nil {
			t.Fatal(err)
		}
		if !st.Loaded || st.InvocationID == "" || st.InvocationID != started.InvocationID {
			t.Errorf("Fence of a running unit = %+v, started %+v", st, started)
		}
		if r.f.GoFilePresent(r.holder.GoFile) {
			t.Error("the go-file is still there")
		}
		if got := r.f.CallsOf(MethodSignal); len(got) != 0 {
			t.Errorf("Fence sent a signal: %+v", got)
		}
		if !r.f.Loaded(r.holder.Unit) || len(r.f.Processes(r.holder.Unit)) != 1 {
			t.Error("Fence stopped the unit")
		}
		if err := MatchBound(r.holder, st, nil); err != nil {
			t.Errorf("the fenced State no longer matches: %v", err)
		}
		if err := r.f.Signal(ctx, st, syscall.SIGTERM); err != nil {
			t.Fatalf("Signal with the fenced State: %v", err)
		}
		if r.f.Loaded(r.holder.Unit) || len(r.f.CallsOf(MethodSignal)) != 1 {
			t.Error("the signal did not stop the unit")
		}
		fenced := r.f.CallsOf(MethodFence)
		if len(fenced) != 1 || fenced[0].Unit != r.holder.Unit || fenced[0].Invocation != started.InvocationID {
			t.Errorf("Fence log: %+v", fenced)
		}
	})

	t.Run("PulledInSecondStartNeverRuns", func(t *testing.T) {
		// The fenced run: the go-file is gone as at "observed".
		r := newFenceRig(t)
		r.stopSlowly(t)
		if !r.f.RemoveGoFile(r.holder.GoFile) {
			t.Fatal("the holder's go-file was not there")
		}
		bReady(t, r.f, r.work)
		st, err := r.f.Start(ctx, r.work)
		if err != nil || st.Loaded {
			t.Fatalf("workload Start under a stopping holder = %+v, %v, want not loaded and nil", st, err)
		}
		if got := fenceStartEntries(r.f, r.work.Unit); len(got) != 1 || got[0].Err != nil || got[0].ConditionFailed {
			t.Fatalf("workload entries: %+v", got)
		}
		r.clock.Advance(2 * time.Second)
		if got, _ := r.f.Inspect(ctx, r.holder.Unit); got.Loaded {
			t.Fatalf("the holder came back: %+v", got)
		}
		holder := fenceStartEntries(r.f, r.holder.Unit)
		if len(holder) != 2 || !holder[1].PulledIn || !holder[1].ConditionFailed || holder[1].Invocation != "" || holder[1].Err != nil ||
			!holder[1].At.Equal(epoch0.Add(time.Second)) {
			t.Errorf("holder entries: %+v", holder)
		}
		if n := len(r.f.StartedSpecs()); n != 1 {
			t.Errorf("%d units were launched, want only the first holder", n)
		}
		work := fenceStartEntries(r.f, r.work.Unit)
		if len(work) != 2 || !errors.Is(work[1].Err, ErrParentNotLive) || work[1].Invocation != "" || work[1].PulledIn {
			t.Errorf("workload entries: %+v", work)
		}
		if r.f.Loaded(r.work.Unit) || len(r.f.Processes(r.work.Unit)) != 0 {
			t.Error("the workload ran")
		}

		// Control: with the go-file still present the pulled-in start runs the
		// holder again under the same name, with a new invocation.
		c := newFenceRig(t)
		firstC := c.stopSlowly(t)
		bReady(t, c.f, c.work)
		if st, err := c.f.Start(ctx, c.work); err != nil || st.Loaded {
			t.Fatalf("control: workload Start = %+v, %v", st, err)
		}
		c.clock.Advance(2 * time.Second)
		again, err := c.f.Inspect(ctx, c.holder.Unit)
		if err != nil || !again.Loaded || again.Unit != c.holder.Unit || again.InvocationID == "" || again.InvocationID == firstC.InvocationID {
			t.Fatalf("control: holder after the pulled-in start: %+v, %v (first %q)", again, err, firstC.InvocationID)
		}
		holder = fenceStartEntries(c.f, c.holder.Unit)
		if len(holder) != 2 || !holder[1].PulledIn || holder[1].ConditionFailed || holder[1].Invocation != again.InvocationID {
			t.Errorf("control: holder entries: %+v", holder)
		}
		if n := len(c.f.StartedSpecs()); n != 3 {
			t.Errorf("control: %d launches, want holder twice and the workload", n)
		}
		if !c.f.Loaded(c.work.Unit) {
			t.Error("control: the held workload did not start under the new holder")
		}
		work = fenceStartEntries(c.f, c.work.Unit)
		if len(work) != 2 || work[1].Err != nil || work[1].Invocation == "" {
			t.Errorf("control: workload entries: %+v", work)
		}
	})

	t.Run("GoFileAbsentStartNeverRuns", func(t *testing.T) {
		r := newFenceRig(t)
		st, err := r.f.Start(ctx, r.holder)
		if err != nil || st.Loaded || st.Unit != r.holder.Unit {
			t.Fatalf("Start without a go-file = %+v, %v", st, err)
		}
		calls := r.f.CallsOf(MethodStart)
		if len(calls) != 1 || !calls[0].ConditionFailed || calls[0].Err != nil || calls[0].Invocation != "" || calls[0].Late || calls[0].PulledIn {
			t.Errorf("log: %+v", calls)
		}
		if len(r.f.StartedSpecs()) != 0 || len(r.f.Processes(r.holder.Unit)) != 0 || r.f.Loaded(r.holder.Unit) {
			t.Error("something was launched")
		}
		if err := r.f.PlaceGoFile(r.holder.GoFile); err != nil {
			t.Fatal(err)
		}
		st, err = r.f.Start(ctx, r.holder)
		if err != nil || !st.Loaded || len(r.f.StartedSpecs()) != 1 {
			t.Fatalf("Start with the go-file = %+v, %v", st, err)
		}
		if calls := r.f.CallsOf(MethodStart); calls[1].ConditionFailed {
			t.Errorf("second entry: %+v", calls[1])
		}
		for _, bad := range []string{"", "run/x", "/run/../x", "/run//x", "/run/x\n", "/run/x\x00"} {
			if err := r.f.PlaceGoFile(bad); !errors.Is(err, ErrInvalidSpec) {
				t.Errorf("PlaceGoFile(%q) = %v, want ErrInvalidSpec", bad, err)
			}
		}
	})

	t.Run("FenceUnavailable", func(t *testing.T) {
		r := newFenceRig(t)
		bReady(t, r.f, r.holder)
		r.f.MakeUnavailable(MethodFence, 1)
		if _, err := r.f.Fence(ctx, r.holder.Unit); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Fence = %v, want ErrUnavailable", err)
		}
		if !r.f.GoFilePresent(r.holder.GoFile) {
			t.Fatal("an unavailable Fence removed the go-file")
		}
		if got := r.f.CallsOf(MethodFence); len(got) != 1 || !errors.Is(got[0].Err, ErrUnavailable) {
			t.Errorf("log: %+v", got)
		}
		st, err := r.f.Fence(ctx, r.holder.Unit)
		if err != nil || st.Loaded || r.f.GoFilePresent(r.holder.GoFile) {
			t.Fatalf("second Fence = %+v, %v; go-file present %v", st, err, r.f.GoFilePresent(r.holder.GoFile))
		}
		if _, err := r.f.Fence(ctx, "not a unit"); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("Fence of a bad name = %v", err)
		}
	})

	t.Run("RebootClearsGoFiles", func(t *testing.T) {
		r := newFenceRig(t)
		r.stopSlowly(t)
		bReady(t, r.f, r.work)
		if _, err := r.f.Start(ctx, r.work); err != nil {
			t.Fatal(err)
		}
		r.f.Reboot()
		for _, s := range []Spec{r.holder, r.work} {
			if r.f.GoFilePresent(s.GoFile) {
				t.Errorf("go-file of %s survived the reboot", s.Unit)
			}
		}
		// The same name comes up again and ends: the start held before the
		// reboot must not be pulled in by it.
		r.f.SetProcs(r.holder.Unit)
		bStart(t, r.f, r.holder)
		if !r.f.Crash(r.holder.Unit) {
			t.Fatal("the new holder is not loaded")
		}
		r.clock.Advance(5 * time.Second)
		if got, _ := r.f.Inspect(ctx, r.work.Unit); got.Loaded {
			t.Errorf("the held start ran after the reboot: %+v", got)
		}
		for _, c := range r.f.CallsOf(MethodStart) {
			if c.PulledIn {
				t.Errorf("a start was pulled in after the reboot: %+v", c)
			}
		}
		if got := fenceStartEntries(r.f, r.work.Unit); len(got) != 1 {
			t.Errorf("workload entries: %+v", got)
		}
	})
}
