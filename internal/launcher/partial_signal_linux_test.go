package launcher

import (
	"context"
	"errors"
	"syscall"
	"testing"

	"ataniq/internal/launcher/brokerwire"
	"ataniq/internal/launcher/client"
	"ataniq/internal/leadunit"
)

func init() {
	// A SIGTERM that reaches some processes of the group only crosses the
	// broker as partial-signal, and the daemon's client gives it back as
	// leadunit.ErrPartialSignal, not leadunit.ErrUnavailable. That error is
	// what the lifecycle's stop reads as a TERM that is out (it marks the TERM
	// sent and goes on to the emptiness proof instead of sending it again on
	// its next poll). End to end: the client against the launcher's server
	// over the fake manager.
	addCase("bound", "PartialSignalCrossesTheBroker", func(t *testing.T) {
		ctx := context.Background()
		rg := newRig(t)
		line, rec := testRecord(t, recOpts{act: rg.actSpec})
		holder := rec.Unit.Name
		// The holder has a second process, which the partial TERM misses.
		rg.fake.SetProcs(holder, leadunit.ProcScript{}, leadunit.ProcScript{Behavior: leadunit.IgnoreTerm})
		l, err := rg.client().LaunchWithSecret([]byte(line), rigSecret, rigDefinition())
		if err != nil {
			t.Fatal(err)
		}
		st, err := l.Start(ctx, leadunit.Spec{Unit: holder})
		if err != nil || !st.Loaded {
			t.Fatalf("start: %+v %v", st, err)
		}

		rg.fake.SignalPartly(holder, 1)
		err = l.Signal(ctx, st, syscall.SIGTERM)
		if !errors.Is(err, leadunit.ErrPartialSignal) || errors.Is(err, leadunit.ErrUnavailable) {
			t.Fatalf("a partial TERM through the broker: %v", err)
		}
		var r *client.Refusal
		if !errors.As(err, &r) || r.Code != brokerwire.CodePartialSignal {
			t.Fatalf("%v is not the refusal partial-signal", err)
		}
		if rg.signals() != 1 {
			t.Fatalf("%d signals", rg.signals())
		}
		// The TERM was delivered to the main process; the other one is left
		// to the kill, which goes through as usual.
		if n := len(rg.fake.Processes(holder)); n != 1 {
			t.Fatalf("%d processes after the partial TERM", n)
		}
		if err := l.Signal(ctx, st, syscall.SIGKILL); err != nil {
			t.Fatalf("SIGKILL: %v", err)
		}
		if empty, err := l.Empty(ctx, st); err != nil || !empty {
			t.Fatalf("empty after SIGKILL: %v %v", empty, err)
		}
	})
}
